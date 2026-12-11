package screen

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	t56AppA   = "5f1b2c3d4e5f6a7b8c0000a1"
	t56AppB   = "5f1b2c3d4e5f6a7b8c0000a2"
	t56Group1 = "1a1a1a1a1a1a1a1a1a1a1a1a"
)

// t56Net is the fake tenant for the association tests: it counts requests per
// route and per association target, and remembers how many were ever in flight at once.
type t56Net struct {
	mu        sync.Mutex
	hits      map[string]int
	apps      []string // application IDs linked to the user
	failApps  atomic.Bool
	failNames atomic.Bool
	cur, max  atomic.Int32
}

func (n *t56Net) hit(k string) int { n.mu.Lock(); defer n.mu.Unlock(); return n.hits[k] }

func (n *t56Net) assocRows(ids []string, typ string) string {
	var rows []string
	for _, id := range ids {
		rows = append(rows, `{"to":{"type":"`+typ+`","id":"`+id+`"}}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

// install registers the routes; call it before the shared routes (first registration wins).
func (n *t56Net) install(e *uxEnv) {
	n.hits = map[string]int{}
	n.apps = []string{t56AppA}
	user := "/api/v2/users/" + t36UserID
	e.Net.On("GET", user+"/associations", func(r *http.Request, _ []byte) (int, string) {
		t := r.URL.Query().Get("targets")
		c := n.cur.Add(1)
		defer n.cur.Add(-1)
		for {
			m := n.max.Load()
			if c <= m || n.max.CompareAndSwap(m, c) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond) // let parallel reads overlap
		n.mu.Lock()
		n.hits["assoc:"+t]++
		apps := append([]string(nil), n.apps...)
		n.mu.Unlock()
		switch t {
		case "application":
			if n.failApps.Load() {
				return 500, `{"message":"boom"}`
			}
			return 200, n.assocRows(apps, "application")
		case "system":
			return 200, n.assocRows([]string{"5f1b2c3d4e5f6a7b8c0000d1"}, "system")
		}
		return 200, `[]`
	})
	e.Net.On("GET", user+"/memberof", func(*http.Request, []byte) (int, string) {
		n.mu.Lock()
		n.hits["memberof"]++
		n.mu.Unlock()
		return 200, `[{"id":"` + t56Group1 + `","type":"user_group"}]`
	})
	for _, id := range []string{t56AppA, t56AppB} {
		id := id
		e.Net.On("GET", "/api/applications/"+id, func(*http.Request, []byte) (int, string) {
			n.mu.Lock()
			n.hits["name:"+id]++
			n.mu.Unlock()
			if n.failNames.Load() {
				return 500, `{"message":"names down"}`
			}
			return 200, `{"_id":"` + id + `","name":"slack ` + id[len(id)-2:] + `"}`
		})
	}
	e.Net.On("GET", "/api/applications", uxV1Results([]json.RawMessage{
		uxRaw(`{"_id":"%s","name":"slack a1"}`, t56AppA),
		uxRaw(`{"_id":"%s","name":"zoom a2"}`, t56AppB)}))
	e.Net.On("POST", user+"/associations", func(r *http.Request, b []byte) (int, string) {
		var body struct{ Op, Type, ID string }
		_ = json.Unmarshal(b, &body)
		n.mu.Lock()
		n.hits["post:"+body.Op]++
		switch {
		case body.Op == "add" && body.Type == "application":
			n.apps = append(n.apps, body.ID)
		case body.Op == "remove":
			var keep []string
			for _, a := range n.apps {
				if a != body.ID {
					keep = append(keep, a)
				}
			}
			n.apps = keep
		}
		n.mu.Unlock()
		return 204, ``
	})
}

// t56Ops is the real registry's shape for a user: graph bind/unbind to
// applications and device groups, and add-to-group for user groups (membership
// is not a graph link). Requests are the ones the real adapters send.
func t56Ops() []actions.Op {
	post := func(id, op, typ, target string) actions.Request {
		return actions.Request{API: actions.V2, Call: actions.Create, Path: "/users/" + id + "/associations",
			Body: map[string]any{"op": op, "type": typ, "id": target}}
	}
	graphOp := func(n, op string) actions.Op {
		return actions.Op{Name: n, Label: "Link " + op, Path: []string{"jc", "graph", n}, Resources: []string{"users"}, Done: actions.StatusApplied,
			TargetKinds: []string{"application", "system", "system_group"},
			Build: func(_ context.Context, _ actions.Reader, p actions.Params) (actions.Built, error) {
				b := actions.Built{Name: n + " user01 " + p.Target.ID, After: map[string]any{"op": op, "type": p.Target.Kind, "id": p.Target.ID}}
				b.Steps = []actions.Step{{ID: p.IDs[0], Req: post(p.IDs[0], op, p.Target.Kind, p.Target.ID)}}
				return b, nil
			}}
	}
	return []actions.Op{
		graphOp("bind", "add"),
		graphOp("unbind", "remove"),
		{Name: "add-to-group", Label: "Add to group", Path: []string{"jc", "groups", "add-member"}, Resources: []string{"users"}, Done: actions.StatusApplied,
			TargetKinds: []string{"user_group"},
			Build: func(_ context.Context, _ actions.Reader, p actions.Params) (actions.Built, error) {
				return actions.Built{After: map[string]any{"op": "add", "group": p.Target.ID}, Steps: []actions.Step{{ID: p.IDs[0],
					Req: actions.Request{API: actions.V2, Call: actions.Create, Path: "/usergroups/" + p.Target.ID + "/members",
						Body: map[string]string{"op": "add", "type": "user", "id": p.IDs[0]}}}}}, nil
			}},
	}
}

type t56Env struct {
	*uxEnv
	net  *t56Net
	sess *session.Session
	det  *DetailScreen
	d    *uxDriver
}

// t56Mount mounts the user detail under the real App with t56Ops installed.
func t56Mount(t *testing.T, role string, setup func(*t56Env)) *t56Env {
	t.Helper()
	return t56MountOn(t, newUXEnv(t), role, 100, 30, setup)
}

// t56MountOn is t56Mount on a caller-supplied env and size.
func t56MountOn(t *testing.T, e *uxEnv, role string, w, h int, setup func(*t56Env)) *t56Env {
	t.Helper()
	te := &t56Env{uxEnv: e, net: &t56Net{}}
	uxSwap(t, &DetailActions, ActionsProvider)
	te.sess = session.New(session.Options{Profile: "ops", Role: role, Lookup: t47Class})
	te.sess.WithActions(actions.New(te.sess, actions.Clients{V1: e.Net.V1, V2: e.Net.V2}, t56Ops()))
	te.net.install(e)
	if setup != nil {
		setup(te)
	}
	t36Routes(e)
	e.Net.On("GET", "/api/systemusers/"+t36UserID, uxJSON(string(uxUsers(3)[0])))
	e.Net.On("POST", "/api/v2/usergroups/"+t56Group1+"/members", uxStatus(204, ``))
	entry := t26Users(e)
	te.det = NewDetailScreen(entry, t36UserID, "user01")
	te.d = t26Mount(e, NewListScreen(entry), w, h, te.sess)
	te.d.Send(tui.PushScreenMsg{Screen: te.det})
	te.d.Settle()
	if te.det.data == nil {
		t.Fatal("detail did not load")
	}
	return te
}

// onDetail reports that the user detail is the screen showing.
func (te *t56Env) onDetail() bool { return strings.Contains(te.d.View(), "user01 (user)") }

func (te *t56Env) writes() int { return t26Writes(te.uxEnv) }

func (te *t56Env) assocTab(target string) {
	te.t.Helper()
	te.d.Key("tab")
	te.d.Settle()
	for i := 0; i < 8 && !strings.Contains(te.d.View(), "["+target); i++ {
		te.d.Key("l")
		te.d.Settle()
	}
	if !strings.Contains(te.d.View(), "["+target) {
		te.t.Fatalf("no %s tab:\n%s", target, te.d.View())
	}
}

func (te *t56Env) assocReads() int {
	n := te.net.hit("memberof")
	for _, t := range []string{"application", "system", "system_group", "radius_server", "ldap_server", "active_directory"} {
		n += te.net.hit("assoc:" + t)
	}
	return n
}

// --- lazy counts ---

// Counts are unknown until read, are read in parallel under a small cap, and a
// reply fills both the chip and the rows: nothing is read twice.
func TestT56LazyCountsAreCappedCachedAndReused(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.d.Key("tab")
	if v := te.d.View(); !strings.Contains(v, "(unknown)") || strings.Contains(v, "Applications (") && !strings.Contains(v, "Applications (unknown)") {
		t.Fatalf("counts must read unknown before they are known:\n%s", v)
	}
	te.d.Settle()
	v := te.d.View()
	if strings.Contains(v, "(unknown)") {
		t.Fatalf("a count is still unknown after every read finished:\n%s", v)
	}
	for _, want := range []string{"User Groups (1)", "Applications (1)", "Devices (1)"} {
		if !strings.Contains(v, want) {
			t.Errorf("tab lacks %q:\n%s", want, v)
		}
	}
	if m := te.net.max.Load(); m < 2 || m > assocFetchCap {
		t.Errorf("max concurrent association reads = %d, want 2..%d", m, assocFetchCap)
	}
	if n := te.assocReads(); n != len(te.det.assocTargets) {
		t.Errorf("%d reads for %d target types", n, len(te.det.assocTargets))
	}
	// Selecting each target reuses its traversal: no new request.
	reads := te.assocReads()
	for range te.det.assocTargets {
		te.d.Key("l")
		te.d.Settle()
	}
	te.d.Key("tab", "tab")
	te.d.Settle()
	if n := te.assocReads(); n != reads {
		t.Errorf("cycling and re-entering the tab read again: %d -> %d", reads, n)
	}
}

// A failed count stays unknown (never 0); selecting it shows the error, and a retry lands.
func TestT56FailedCountStaysUnknownAndRetries(t *testing.T) {
	te := t56Mount(t, "", func(te *t56Env) { te.net.failApps.Store(true) })
	te.d.Key("tab")
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "Applications (unknown)") || strings.Contains(v, "Applications (0)") {
		t.Fatalf("failed count:\n%s", v)
	}
	te.d.Key("l") // Applications
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "boom") && !strings.Contains(v, "500") {
		t.Fatalf("no error shown for the failed target:\n%s", v)
	}
	te.net.failApps.Store(false)
	te.d.Key("r")
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "Applications (1)") {
		t.Fatalf("retry did not land:\n%s", v)
	}
}

// Names patch in when they arrive; a name that cannot be resolved leaves the ID
// and the row still opens its detail.
func TestT56NamesPatchAndDrillDownSurvivesFailure(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.assocTab("Applications")
	if v := te.d.View(); !strings.Contains(v, "slack a1") || !strings.Contains(v, t56AppA) {
		t.Fatalf("name first, ID kept:\n%s", v)
	}

	// Unit level: names arrive late and partly.
	d := t43Detail(t, "users", t36UserID, "alice", `{"username":"alice"}`, 100, 30)
	d.assocTargetIdx = 1 // Applications
	d.activeTab = 1
	d.assocGen = fetch.NextGeneration()
	d.assocGens[d.assocTargets[1]] = d.assocGen
	d.Update(fetch.AssociationsResultMsg{ResourceKey: "users", TargetType: d.assocTargets[1], Generation: d.assocGen,
		Data: []json.RawMessage{json.RawMessage(`{"type":"application","id":"` + t56AppA + `"}`), json.RawMessage(`{"type":"application","id":"` + t56AppB + `"}`)}})
	d.namesPending = true
	d.enrichAssocRows()
	if v := d.View(); !strings.Contains(v, "(resolving name)") {
		t.Fatalf("pending names not marked:\n%s", v)
	}
	d.Update(fetch.AssocNamesResolvedMsg{Names: map[string]string{t56AppA: "Slack"}, Generation: d.assocGen})
	v := d.View()
	if !strings.Contains(v, "Slack") || !strings.Contains(v, "(name unavailable)") || !strings.Contains(v, t56AppA) || !strings.Contains(v, t56AppB) {
		t.Fatalf("patched view:\n%s", v)
	}
	d.assocTable.MoveCursor(1) // the unnamed one
	m, ok := d.openAssocDetail()().(tui.PushScreenMsg)
	if !ok {
		t.Fatal("an unnamed association did not open")
	}
	if got := m.Screen.(*DetailScreen); got.id != t56AppB || got.entry.Key != "apps" {
		t.Errorf("drill-down opened %s %s", got.entry.Key, got.id)
	}
}

// The whole run with a name service that is down: IDs shown, enter drills down.
func TestT56NameFailureKeepsIDsAndDrillDown(t *testing.T) {
	te := t56Mount(t, "", func(te *t56Env) { te.net.failNames.Store(true) })
	te.assocTab("Applications")
	v := te.d.View()
	if !strings.Contains(v, "(name unavailable)") || !strings.Contains(v, t56AppA) {
		t.Fatalf("failed name lookup:\n%s", v)
	}
	te.d.Key("enter")
	te.d.Settle()
	if !strings.Contains(te.d.View(), "Application: "+t56AppA) {
		t.Fatalf("drill-down did not open the application:\n%s", te.d.View())
	}
}

// --- a: add a link ---

// menu -> picker -> plan -> write -> back, counting every request.
func TestT56AddLinkFromAssociationsRunsPickerPlanWriteRefresh(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.assocTab("Applications")
	if f := t47Foot(te.d); !strings.Contains(f, "a:add link") || !strings.Contains(f, "D:remove link") {
		t.Fatalf("footer %q", f)
	}
	reads, apps := te.assocReads(), te.net.hit("assoc:application")
	te.d.Key("a")
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "zoom a2") {
		t.Fatalf("no application picker:\n%s", v)
	}
	if te.writes() != 0 {
		t.Fatal("wrote while choosing a target")
	}
	te.d.Key("j", "enter") // Zoom
	te.d.Settle()
	v := te.d.View()
	if !strings.Contains(v, "Link add: Applications (zoom a2)") || !strings.Contains(v, "y:confirm") {
		t.Fatalf("no review:\n%s", v)
	}
	if te.writes() != 0 {
		t.Fatal("wrote before confirm")
	}
	te.d.Key("y")
	te.d.Settle()
	if te.writes() != 1 || te.net.hit("post:add") != 1 || te.net.hit("post:remove") != 0 {
		t.Fatalf("writes = %d (add %d)", te.writes(), te.net.hit("post:add"))
	}
	// Exactly one extra read of the changed target, and the new count shows.
	if got := te.net.hit("assoc:application") - apps; got != 1 {
		t.Errorf("application links read %d times after the write, want 1", got)
	}
	if got := te.assocReads() - reads; got != 1 {
		t.Errorf("%d association reads after the write, want 1 (other counts stay)", got)
	}
	if v := te.d.View(); !strings.Contains(v, "Applications (2)") || !strings.Contains(v, "slack a2") || !strings.Contains(v, "Link add") {
		t.Fatalf("result:\n%s", v)
	}
	if te.net.hit("name:"+t56AppB) == 0 {
		t.Error("the new link's name was never resolved")
	}
}

// The same write through the A menu, then back out of the screen.
func TestT56MenuPickerPlanWriteBack(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.d.Key("A")
	te.d.Settle()
	for i := 0; i < 12 && !strings.Contains(t47Focus(te.d.View()), "Link add: Applications"); i++ {
		te.d.Key("j")
	}
	te.d.Key("enter")
	te.d.Settle()
	te.d.Key("j", "enter")
	te.d.Settle()
	te.d.Key("y")
	te.d.Settle()
	if te.writes() != 1 || te.net.hit("post:add") != 1 {
		t.Fatalf("writes = %d", te.writes())
	}
	te.d.Key("esc")
	te.d.Settle()
	if te.det.Confirming() || te.writes() != 1 {
		t.Fatalf("back left state or wrote again (%d)", te.writes())
	}
}

// Membership: a user's groups are added with add-to-group, never as a graph link.
func TestT56AddLinkOnMembershipUsesAddToGroup(t *testing.T) {
	te := t56Mount(t, "", func(te *t56Env) {
		te.Net.On("GET", "/api/v2/usergroups", uxArray([]json.RawMessage{uxRaw(`{"id":"%s","name":"Group 01","type":"user_group"}`, t56Group1)}))
	})
	te.assocTab("User Groups")
	te.d.Key("a")
	te.d.Settle()
	te.d.Key("enter")
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "Add to group: User Groups (Group 01)") {
		t.Fatalf("no add-to-group review:\n%s", v)
	}
	te.d.Key("y")
	te.d.Settle()
	if te.writes() != 1 || te.net.hit("post:add") != 0 {
		t.Fatalf("expected one group-member write and no graph write, got %d writes (graph %d)", te.writes(), te.net.hit("post:add"))
	}
	if te.net.hit("memberof") != 2 {
		t.Errorf("memberof read %d times, want 2 (once, then once after the write)", te.net.hit("memberof"))
	}
}

// Removing a group membership is explained, never done, and D never deletes the user.
func TestT56DNeverDeletesOnAssociationsAndMembershipIsExplained(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.d.Key("tab")
	te.d.Settle()
	for range te.det.assocTargets {
		te.d.Key("D")
		te.d.Settle()
		v := te.d.View()
		if te.det.Confirming() && !strings.Contains(v, "Remove link") {
			t.Fatalf("D opened something other than remove link on %s:\n%s", te.det.assocTargets[te.det.assocTargetIdx], v)
		}
		if strings.Contains(v, `Delete "user01"`) {
			t.Fatalf("D offered to delete the user:\n%s", v)
		}
		if te.det.Confirming() {
			te.d.Key("esc")
		}
		te.d.Key("l")
		te.d.Settle()
	}
	if te.net.hit("post:remove") != 0 || te.writes() != 0 {
		t.Fatalf("wrote without confirming: %d", te.writes())
	}
	// User Groups (membership): the explanation.
	if !strings.Contains(te.d.View(), "[User Groups") {
		t.Fatalf("not back on User Groups:\n%s", te.d.View())
	}
	te.d.Key("D")
	te.d.Settle()
	if v := te.d.View(); !strings.Contains(v, "Group membership is not removed here") {
		t.Fatalf("no explanation:\n%s", v)
	}
}

// Remove link of a real association is one unbind, typed, then the links refresh.
func TestT56RemoveLinkRefreshesAndInvalidates(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.assocTab("Applications")
	apps := te.net.hit("assoc:application")
	te.d.Key("D")
	te.d.Settle()
	te.typeAndConfirm("unbind user01 " + t56AppA)
	if te.writes() != 1 || te.net.hit("post:remove") != 1 {
		t.Fatalf("writes = %d\n%s", te.writes(), te.d.View())
	}
	if got := te.net.hit("assoc:application") - apps; got != 1 {
		t.Errorf("%d reads of the changed target after the write, want 1", got)
	}
	if v := te.d.View(); !strings.Contains(v, "Applications (0)") {
		t.Fatalf("count did not update:\n%s", v)
	}
}

func (te *t56Env) typeAndConfirm(phrase string) {
	te.d.Type(phrase)
	te.d.Key("enter", "y")
	te.d.Settle()
}

// Wrong type or malformed target: the review fails and nothing is written.
func TestT56WrongTargetOrTypeWritesNothing(t *testing.T) {
	te := t56Mount(t, "", nil)
	var bind actions.Action
	for _, a := range actions.For(te.sess, "users", []string{t36UserID}) {
		if a.Name == "bind" {
			bind = a
		}
	}
	if bind.Name != "bind" {
		t.Fatal("no bind action offered")
	}
	for name, tg := range map[string]actions.Target{
		"kind the source cannot link":  {Kind: "policy", ID: t56AppA},
		"user group is not a graph id": {Kind: "user_group", ID: t56AppA},
		"not an id":                    {Kind: "application", ID: "../../systems/x"},
		"empty id":                     {Kind: "application"},
	} {
		te.det.actPick = &actionPick{choice: actionChoice{act: bind, kind: tg.Kind}, id: tg.ID}
		te.d.add(te.det.Reveal())
		te.d.Settle()
		if te.det.confirming || te.writes() != 0 {
			t.Errorf("%s: opened a review or wrote (%d)", name, te.writes())
		}
	}
	// Control: the same path with a valid target does open the review (still no write).
	te.det.actPick = &actionPick{choice: actionChoice{act: bind, kind: "application"}, id: t56AppB}
	te.d.add(te.det.Reveal())
	te.d.Settle()
	if !te.det.confirming || te.writes() != 0 {
		t.Fatalf("control: no review for a valid target:\n%s", te.d.View())
	}
}

// Replies for an older generation change nothing.
func TestT56OldGenerationIsIgnored(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.assocTab("Applications")
	d := te.det
	rows := len(d.assocTable.Rows)
	old := d.assocGens["application"] - 1
	d.Update(fetch.AssociationsResultMsg{ResourceKey: "users", TargetType: "application", Generation: old,
		Data: []json.RawMessage{json.RawMessage(`{"type":"application","id":"x"}`), json.RawMessage(`{"type":"application","id":"y"}`)}})
	if len(d.assocTable.Rows) != rows || len(d.assocData["application"]) != rows {
		t.Fatal("a stale traversal reply replaced the rows")
	}
	// A refresh starts a newer one: the first reply is then stale.
	first := d.assocGens["application"]
	d.fetchAssoc(true)
	d.Update(fetch.AssociationsResultMsg{ResourceKey: "users", TargetType: "application", Generation: first,
		Data: []json.RawMessage{json.RawMessage(`{"type":"application","id":"x"}`)}})
	if len(d.assocData["application"]) != rows {
		t.Fatal("the superseded reply landed")
	}
	// A stale action result does not touch the screen; a stale review is invalidated.
	d.actRunning, d.actGen = true, fetch.NextGeneration()
	_, cmd := d.Update(detailActionResultMsg{gen: d.actGen - 1, what: "x", res: actions.Result{Status: actions.StatusApplied}})
	if cmd != nil || !d.actRunning {
		t.Fatal("a stale action result was applied")
	}
}

// --- read_only and modal keys ---

func TestT56ReadOnlyHasNoAddNoActionsNoRemove(t *testing.T) {
	te := t56Mount(t, "read_only", nil)
	te.assocTab("Applications")
	f := t47Foot(te.d)
	for _, bad := range []string{"a:add link", "A:actions", "D:remove link"} {
		if strings.Contains(f, bad) {
			t.Errorf("read_only advertises %q: %q", bad, f)
		}
	}
	for _, k := range []string{"a", "A", ".", "D"} {
		te.d.Key(k)
		te.d.Settle()
		if te.det.Confirming() || te.det.actPreviewing || te.writes() != 0 || strings.Contains(te.d.View(), "zoom a2") {
			t.Fatalf("read_only %q did something:\n%s", k, te.d.View())
		}
	}
}

// While a plan, the chooser or a typed phrase is open, the screen's other keys do nothing.
func TestT56ModalKeysOwnTheKeyboard(t *testing.T) {
	te := t56Mount(t, "", nil)
	te.assocTab("Applications")
	te.d.Key("D") // typed unbind review
	te.d.Settle()
	if !te.det.Confirming() {
		t.Fatal("no review")
	}
	for _, k := range []string{"a", "A", "i", "tab", "l", "r", "e", "q"} {
		te.d.Key(k)
		te.d.Settle()
		if !te.det.Confirming() || !te.onDetail() || te.writes() != 0 {
			t.Fatalf("key %q escaped the review (writes %d)", k, te.writes())
		}
	}
	te.d.Key("esc")
	te.d.Settle()
	if te.det.Confirming() {
		t.Fatal("esc did not close the review")
	}
	te.d.Key("A") // chooser
	te.d.Settle()
	if te.det.chooser == nil {
		t.Fatalf("no chooser:\n%s", te.d.View())
	}
	for _, k := range []string{"a", "i", "D", "tab"} {
		te.d.Key(k)
		te.d.Settle()
		if te.det.chooser == nil || !te.onDetail() || te.writes() != 0 {
			t.Fatalf("key %q escaped the chooser", k)
		}
	}
}

// --- i: scoped Insights ---

func TestT56InsightsDestinationIsScopedAndOpensInsights(t *testing.T) {
	user := t43Detail(t, "users", t36UserID, "Display Name", `{"_id":"`+t36UserID+`","username":"alice","displayname":"Display Name"}`, 100, 30)
	dest, ok := user.insightsDestination()
	if !ok || dest.Resource != "insights" || dest.InsightsScope != "user:alice" || dest.ID != "" || dest.Query != "" {
		t.Fatalf("user destination = %+v ok=%v", dest, ok)
	}
	dev := t43Detail(t, "devices", "5f1b2c3d4e5f6a7b8c0000d1", "JDOE-MBP", `{"_id":"5f1b2c3d4e5f6a7b8c0000d1","hostname":"JDOE-MBP"}`, 100, 30)
	if dest, ok = dev.insightsDestination(); !ok || dest.InsightsScope != "device:5f1b2c3d4e5f6a7b8c0000d1" {
		t.Fatalf("device destination = %+v", dest)
	}
	for _, s := range []string{dest.InsightsScope, "user:a:b"} {
		if k, v, ok := ParseInsightsScope(s); !ok || InsightsScope(k, v) != s {
			t.Errorf("scope %q does not round trip", s)
		}
	}
	for _, s := range []string{"", "user:", "device", "group:x", ":x"} {
		if _, _, ok := ParseInsightsScope(s); ok {
			t.Errorf("scope %q parsed", s)
		}
	}
	// Never empty or unfiltered: without a username there is no scope and no screen.
	for name, d := range map[string]*DetailScreen{
		"no username":    t43Detail(t, "users", t36UserID, "x", `{"_id":"`+t36UserID+`"}`, 100, 30),
		"blank username": t43Detail(t, "users", t36UserID, "x", `{"username":"  "}`, 100, 30),
		"a group":        t43Detail(t, "user-groups", "grp001", "Devs", `{"name":"Devs"}`, 100, 30),
	} {
		if _, ok := d.insightsDestination(); ok {
			t.Errorf("%s: got a scope", name)
		}
		if f := hints(d.Bindings()); strings.Contains(f, "i:insights") {
			t.Errorf("%s advertises insights: %q", name, f)
		}
	}
	// Through the resolver, to the Insights screen.
	scr := t47Pushed(t, user.insights())
	if _, ok := scr.(*InsightsFormScreen); !ok {
		t.Fatalf("i opened %T", scr)
	}
}

// i works in the App, for a read_only profile too (it reads only).
func TestT56InsightsKeyInApp(t *testing.T) {
	for _, role := range []string{"", "read_only"} {
		te := t56Mount(t, role, nil)
		if h := hints(te.det.Bindings()); !strings.Contains(h, "i:insights") {
			t.Fatalf("role %q: i is not advertised: %q", role, h)
		}
		te.d.Key("i")
		te.d.Settle()
		if te.onDetail() || te.writes() != 0 || !strings.Contains(te.d.View(), "Insights") {
			t.Fatalf("role %q: i did not open Insights:\n%s", role, te.d.View())
		}
	}
}

// --- chooser markers ---

func TestT56ChooserShowsTargetClassAndDestructiveMarker(t *testing.T) {
	cases := []struct {
		c    actionChoice
		want string
	}{
		{actionChoice{act: actions.Action{Label: "Lock account", Class: "destructive", Destructive: true}}, "! Lock account  [destructive]"},
		{actionChoice{act: actions.Action{Label: "Reset MFA", Class: "mutating"}}, "Reset MFA  [mutating]"},
		{actionChoice{act: actions.Action{Label: "Link add", Class: "mutating"}, kind: "application"}, "Link add: Applications  [mutating]"},
		{actionChoice{act: actions.Action{Label: "Run command", Class: "destructive", Destructive: true}, kind: "device_group"}, "! Run command: Device Groups  [destructive]"},
	}
	for _, c := range cases {
		if got := c.c.label(); got != c.want {
			t.Errorf("label %q, want %q", got, c.want)
		}
	}
	te := t56Mount(t, "", nil)
	te.d.Key("A")
	te.d.Settle()
	v := te.d.View()
	for _, want := range []string{"Actions for user user01", "Link add: Applications  [mutating]", "Add to group: User Groups  [mutating]"} {
		if !strings.Contains(strings.Join(strings.Fields(v), " "), strings.Join(strings.Fields(want), " ")) {
			t.Errorf("chooser lacks %q:\n%s", want, v)
		}
	}
}

// --- both ends are invalidated ---

func TestT56BindInvalidatesBothEnds(t *testing.T) {
	e := newUXEnv(t)
	f := e.Net.Fetcher()
	user := NewDetailScreen(uxEntry(t, "users"), t36UserID, "user01")
	app := NewDetailScreen(uxEntry(t, "apps"), t56AppA, "Slack")
	user.SetFetcher(f)
	app.SetFetcher(f)
	keyOf := func(d *DetailScreen, target string) fetch.PageKey {
		return fetch.PageKey{Kind: "association", Resource: d.entry.Key, Query: d.id + "|" + target}
	}
	put := func(d *DetailScreen, target string) {
		_, run, _ := f.PageRequest(context.Background(), keyOf(d, target), fetch.NextGeneration(), time.Minute, time.Second, true,
			func(context.Context) (fetch.PageResult, error) {
				return fetch.PageResult{Rows: []json.RawMessage{json.RawMessage(`{}`)}, Complete: true}, nil
			})
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		d.assocData[target] = []json.RawMessage{json.RawMessage(`{}`)}
		d.assocEpoch = linkEpoch(d.id)
	}
	put(user, "application")
	put(app, "user")
	for _, k := range []fetch.PageKey{keyOf(user, "application"), keyOf(app, "user")} {
		if _, _, ok := f.CachedPage(k, false); !ok {
			t.Fatalf("setup: %v not cached", k)
		}
	}
	user.invalidateLink(linkRef{target: "application", id: t56AppA})
	for _, k := range []fetch.PageKey{keyOf(user, "application"), keyOf(app, "user")} {
		if _, _, ok := f.CachedPage(k, false); ok {
			t.Errorf("%v still cached after the link changed", k)
		}
	}
	// The other end, covered meanwhile, rereads when it is revealed.
	app.activeTab = 1
	app.assocTargetIdx = 0
	cmd := app.Reveal()
	if len(app.assocData) != 0 || cmd == nil {
		t.Errorf("other end kept its links (%d targets) or did not reload", len(app.assocData))
	}
	if cmd2 := app.Reveal(); cmd2 != nil && len(app.assocInflight) == 0 {
		t.Error("an unchanged screen reloaded")
	}
}

var _ = tea.Batch

// Every key the T-5.6 states advertise does something: add link, insights, the
// membership explanation, the chooser with class markers, and read_only.
func TestT56EveryAdvertisedKeyReacts(t *testing.T) {
	mk := func(role string, setup func(*t56Env)) func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			te := t56MountOn(t, e, role, w, h, nil)
			if setup != nil {
				setup(te)
			}
			return te.d, te.det
		}
	}
	toApps := func(te *t56Env) { te.assocTab("Applications") }
	states := []t36State{
		{"associations applications", 6, mk("", toApps)},
		{"associations membership", 5, mk("", func(te *t56Env) { te.d.Key("tab"); te.d.Settle() })},
		{"associations counts pending", 4, mk("", func(te *t56Env) { te.d.Key("tab") })},
		{"associations read_only", 3, mk("read_only", toApps)},
		{"chooser with class markers", 3, mk("", func(te *t56Env) { te.d.Key("A") })},
		{"review of an added link", 2, mk("", func(te *t56Env) {
			toApps(te)
			te.d.Key("a")
			te.d.Settle()
			te.d.Key("enter")
			te.d.Settle()
		})},
	}
	for _, st := range states {
		t.Run(st.name, func(t *testing.T) {
			t36PressAll(t, st, 100, 30)
			t36PressAll(t, st, 80, 24)
		})
	}
}

// Unknown counts never push the tab past the screen.
func TestT56UnknownCountsFit(t *testing.T) {
	for _, sz := range [][2]int{{100, 30}, {80, 24}, {50, 14}, {30, 10}} {
		d := t43Detail(t, "users", t36UserID, "alice", `{"username":"alice"}`, sz[0], sz[1])
		d.activeTab = 1
		d.assocLoading = true
		v := d.View()
		if !strings.Contains(v, "(unknown)") {
			t.Fatalf("%v: no unknown chip:\n%s", sz, v)
		}
		t43Fits(t, v, sz[0], sz[1])
	}
}
