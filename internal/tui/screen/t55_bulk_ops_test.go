package screen

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// Batch operations (T-5.5) against the fake tenant: exact write counts, frozen
// targets, partial failure, read_only and the leave guard.

func t55Class(path string) (string, bool) {
	switch path {
	case "jc users lock", "jc users delete":
		return "destructive", true
	}
	return "mutating", true
}

// t55Ops are Multi stand-ins with the registry's contract: one step per ID.
func t55Ops() []actions.Op {
	steps := func(p actions.Params, req func(id string) actions.Request) actions.Built {
		var b actions.Built
		for _, id := range p.IDs {
			b.Steps = append(b.Steps, actions.Step{ID: id, Req: req(id)})
		}
		return b
	}
	return []actions.Op{
		{Name: "lock", Label: "Lock account", Path: []string{"jc", "users", "lock"}, Resources: []string{"users"}, Multi: true, Done: actions.StatusApplied,
			Build: func(_ context.Context, _ actions.Reader, p actions.Params) (actions.Built, error) {
				b := steps(p, func(id string) actions.Request {
					return actions.Request{API: actions.V1, Call: actions.Update, Path: "/systemusers/" + id, Body: map[string]any{"account_locked": true}}
				})
				b.After = map[string]any{"action": "lock"}
				return b, nil
			}},
		{Name: "add-to-group", Label: "Add to group", Path: []string{"jc", "groups", "add-member"}, Resources: []string{"users"}, Multi: true,
			TargetKinds: []string{"user_group"}, Done: actions.StatusApplied,
			Build: func(_ context.Context, _ actions.Reader, p actions.Params) (actions.Built, error) {
				b := steps(p, func(id string) actions.Request {
					return actions.Request{API: actions.V2, Call: actions.Create, Path: "/usergroups/" + p.Target.ID + "/members",
						Body: map[string]any{"op": "add", "type": "user", "id": id}}
				})
				b.After = map[string]any{"action": "add", "group": p.Target.ID}
				return b, nil
			}},
	}
}

const t55Group = "6a6a6a6a6a6a6a6a6a6a6a6a"

type t55Rig struct {
	*uxEnv
	wire *t47Wire
	l    *ListScreen
	sess *session.Session
	ids  []string
	mu   sync.Mutex
	rows []json.RawMessage // what the fake tenant lists now
	fail map[string]string // user ID -> error body that every write for it gets (500)
	gets int
	gate chan struct{} // when set, the first DELETE waits for it
}

func (r *t55Rig) has(id string) bool {
	for _, row := range r.rows {
		if strings.Contains(string(row), id) {
			return true
		}
	}
	return false
}

func (r *t55Rig) write(req *http.Request, body []byte) (int, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, msg := range r.fail {
		if strings.Contains(req.URL.Path, id) || strings.Contains(string(body), id) {
			return 500, msg
		}
	}
	if req.Method == "DELETE" {
		id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		kept := r.rows[:0:0]
		for _, row := range r.rows {
			if !strings.Contains(string(row), id) {
				kept = append(kept, row)
			}
		}
		r.rows = kept
	}
	return 200, `{}`
}

func t55New(t *testing.T, role string, provider bool, n int) *t55Rig {
	t.Helper()
	e := newUXEnv(t)
	r := &t55Rig{uxEnv: e, wire: &t47Wire{}, fail: map[string]string{}, rows: uxUsers(n)}
	for _, row := range r.rows {
		r.ids = append(r.ids, tui.RowID(row, "_id"))
	}
	e.Net.On("GET", "/api/systemusers", func(*http.Request, []byte) (int, string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.gets++
		b, _ := json.Marshal(map[string]any{"results": r.rows, "totalCount": len(r.rows)})
		return 200, string(b)
	})
	for _, id := range r.ids {
		id := id
		h := func(req *http.Request, b []byte) (int, string) {
			r.wire.handler(0, "")(req, b)
			if req.Method == "DELETE" && r.gate != nil {
				<-r.gate
			}
			return r.write(req, b)
		}
		e.Net.On("DELETE", "/api/systemusers/"+id, h)
		e.Net.On("PUT", "/api/systemusers/"+id, h)
	}
	e.Net.On("POST", "/api/v2/usergroups/"+t55Group+"/members", func(req *http.Request, b []byte) (int, string) {
		r.wire.handler(0, "")(req, b)
		return r.write(req, b)
	})
	r.sess = session.New(session.Options{Profile: "ops", Role: role, Lookup: t55Class})
	if provider {
		r.sess.WithActions(actions.New(r.sess, actions.Clients{V1: e.Net.V1, V2: e.Net.V2}, t55Ops()))
	}
	r.l = NewListScreen(tui.RegistryByKey()["users"])
	r.l.SetFetcher(e.Net.Fetcher())
	r.l.SetSession(r.sess)
	r.l.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	r.l.all = append([]json.RawMessage(nil), r.rows...)
	r.l.pg.complete = true
	r.l.rebuild("", -1)
	return r
}

func (r *t55Rig) press(keys ...string) {
	r.t.Helper()
	for _, k := range keys {
		_, cmd := r.l.Update(uxKeyMsg(r.t, k))
		drive(r.l, cmd)
	}
}

func (r *t55Rig) typeText(s string) {
	for _, c := range s {
		r.press(string(c))
	}
}

// markFirst marks the first n rows.
func (r *t55Rig) markFirst(n int) {
	r.t.Helper()
	r.press("space")
	for i := 1; i < n; i++ {
		r.press("j")
	}
	r.press("V")
	if got := r.l.markCount(); got != n {
		r.t.Fatalf("marked %d rows, want %d", got, n)
	}
}

// choose opens the chooser and picks the row containing label.
func (r *t55Rig) choose(label string) {
	r.t.Helper()
	r.press("A")
	if r.l.bulk == nil || r.l.bulk.chooser == nil {
		r.t.Fatalf("A did not open the chooser:\n%s", r.l.View())
	}
	for i := 0; i < 8; i++ {
		if c, _ := r.l.bulk.chooser.Selected(); strings.Contains(c.label(), label) {
			r.press("enter")
			return
		}
		r.press("j")
	}
	r.t.Fatalf("chooser has no %q:\n%s", label, r.l.View())
}

// confirm types the phrase (when one is asked for) and answers y.
func (r *t55Rig) confirm() {
	r.t.Helper()
	if r.l.bulk == nil || r.l.bulk.phase != bulkConfirm {
		r.t.Fatalf("no plan open:\n%s", r.l.View())
	}
	if m := guardPhraseRe.FindStringSubmatch(r.l.View()); m != nil {
		r.typeText(m[1])
		r.press("enter")
	}
	r.press("y")
}

func (r *t55Rig) writes() []string { return r.wire.writes() }

func (r *t55Rig) writeIDs(method string) []string {
	var out []string
	for _, w := range r.writes() {
		if strings.HasPrefix(w, method+" ") {
			p := strings.Fields(w)[1]
			out = append(out, p[strings.LastIndex(p, "/")+1:])
		}
	}
	return out
}

func eq(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// A plain y with a phrase required writes nothing; the typed phrase plus y
// writes once per frozen row, in order; Y never confirms.
func TestT55BulkDeletePhraseGate(t *testing.T) {
	r := t55New(t, "", false, 4)
	r.markFirst(3)
	if v := r.l.View(); !strings.Contains(v, "3 marked") {
		t.Fatalf("header lacks the marked count:\n%s", v)
	}
	r.choose("Delete")
	v := r.l.View()
	for _, want := range []string{"delete 3 users", "ops", r.ids[0], r.ids[1], r.ids[2], "frozen"} {
		if !strings.Contains(v, want) {
			t.Fatalf("plan lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, r.ids[3]) {
		t.Fatalf("plan lists an unmarked row:\n%s", v)
	}
	r.press("y")
	if got := len(r.writes()); got != 0 || r.l.bulk.phase != bulkConfirm {
		t.Fatalf("plain y: %d writes, phase %v", got, r.l.bulk.phase)
	}
	r.press("backspace")
	r.typeText("delete 3 users")
	r.press("enter", "Y")
	if got := len(r.writes()); got != 0 || r.l.bulk.phase != bulkConfirm {
		t.Fatalf("Y after the phrase: %d writes, phase %v", got, r.l.bulk.phase)
	}
	r.press("y")
	if got := r.writeIDs("DELETE"); !eq(got, r.ids[:3]) || len(r.writes()) != 3 {
		t.Fatalf("writes %v, want DELETE of %v in order", r.writes(), r.ids[:3])
	}
	if r.l.Busy() {
		t.Fatal("still busy after the batch")
	}
	if r.l.bulk == nil || r.l.bulk.phase != bulkResult || !strings.Contains(r.l.View(), "#3") {
		t.Fatalf("no results view:\n%s", r.l.View())
	}
	if r.l.markCount() != 0 || r.l.table.Marks != nil && len(r.l.table.Marks) != 0 {
		t.Fatalf("marks left after full success: %v", r.l.marks)
	}
	if len(r.l.all) != 1 {
		t.Fatalf("the touched list was not refreshed: %d rows", len(r.l.all))
	}
}

func TestT55BulkCancelWritesNothing(t *testing.T) {
	for _, cancel := range []string{"esc", "n"} {
		r := t55New(t, "", false, 4)
		r.markFirst(2)
		r.choose("Delete")
		if cancel == "n" {
			r.typeText("delete 2 users")
			r.press("enter")
		}
		r.press(cancel)
		if len(r.writes()) != 0 || r.l.bulk != nil || r.l.markCount() != 2 {
			t.Fatalf("%s: writes %v, bulk %v, marks %d", cancel, r.writes(), r.l.bulk, r.l.markCount())
		}
	}
}

// Paging, reordering or re-marking after the preview must not change the targets.
func TestT55BulkTargetsFrozenAfterPreview(t *testing.T) {
	r := t55New(t, "", false, 5)
	r.markFirst(3)
	r.choose("Delete")
	// The list moves under the open plan: another page arrives, the order flips, the marks change.
	rows := append([]json.RawMessage(nil), r.l.all...)
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	r.l.all = append(rows, uxUsers(8)[7])
	r.l.rebuild("", 0)
	r.l.clearMarks()
	r.l.marks = map[string]bool{r.ids[4]: true}
	r.l.syncMarks()
	r.confirm()
	if got := r.writeIDs("DELETE"); !eq(got, r.ids[:3]) {
		t.Fatalf("deleted %v, want the frozen %v", got, r.ids[:3])
	}
}

// One of three fails: every row is tried once, never again by itself, the
// result keeps each row's original position, failed rows stay marked, and a
// retry is a new plan.
func TestT55BulkMixedSuccessAndRetryIsANewPlan(t *testing.T) {
	r := t55New(t, "", false, 4)
	r.fail[r.ids[1]] = "boom \x1b[2Jcleared\x07"
	r.markFirst(3)
	r.choose("Delete")
	r.confirm()
	if got := r.writeIDs("DELETE"); !eq(got, r.ids[:3]) {
		t.Fatalf("writes %v, want each frozen row once", got)
	}
	st := r.l.bulk
	if st == nil || st.phase != bulkResult || len(st.rows) != 3 {
		t.Fatalf("no results: %+v", st)
	}
	for i, row := range st.rows {
		if row.Index != i || row.ID != r.ids[i] || row.OK != (i != 1) {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
	v := r.l.View()
	for _, want := range []string{"#2", "FAILED", "2 ok, 1 not ok", "1 marked"} {
		if !strings.Contains(v, want) && !strings.Contains(r.l.titleLine(), want) {
			t.Fatalf("results lack %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x07") {
		t.Fatalf("an error string reached the screen raw:\n%q", v)
	}
	if !r.l.marks[r.ids[1]] || r.l.markCount() != 1 {
		t.Fatalf("failed rows must stay marked: %v", r.l.marks)
	}
	if r.gets == 0 {
		t.Fatal("touched list was not refreshed")
	}
	// Nothing runs again on its own.
	r.press("esc")
	if got := len(r.writes()); got != 3 || r.l.bulk != nil {
		t.Fatalf("after closing: %d writes, bulk %v", got, r.l.bulk)
	}
	// The retry is a new plan over the failed subset only.
	delete(r.fail, r.ids[1])
	r.choose("Delete")
	if v := r.l.View(); !strings.Contains(v, r.ids[1]) || strings.Contains(v, r.ids[0]) {
		t.Fatalf("retry plan has the wrong targets:\n%s", v)
	}
	r.confirm()
	if got := r.writeIDs("DELETE"); !eq(got, append(append([]string(nil), r.ids[:3]...), r.ids[1])) {
		t.Fatalf("writes %v", got)
	}
}

// An adapter batch: a partial failure keeps the failed row's original index.
func TestT55BulkAdapterLockPartialKeepsIndex(t *testing.T) {
	r := t55New(t, "", true, 4)
	r.fail[r.ids[2]] = "locked out"
	r.markFirst(3)
	r.choose("Lock account")
	if v := r.l.View(); !strings.Contains(v, "lock 3 targets") {
		t.Fatalf("destructive adapter batch needs the typed phrase:\n%s", v)
	}
	r.press("y")
	if len(r.writes()) != 0 {
		t.Fatal("plain y wrote")
	}
	r.press("backspace")
	r.confirm()
	if got := r.writeIDs("PUT"); !eq(got, r.ids[:3]) {
		t.Fatalf("writes %v", got)
	}
	rows := r.l.bulk.rows
	if rows[2].Index != 2 || rows[2].OK || !strings.Contains(rows[2].Outcome, "locked out") || !rows[0].OK || !rows[1].OK {
		t.Fatalf("rows %+v", rows)
	}
	if r.l.bulk.status != actions.StatusPartial {
		t.Fatalf("status %q", r.l.bulk.status)
	}
}

// Add to group asks for the group through the picker; one plan; one write per row.
func TestT55BulkAddToGroup(t *testing.T) {
	r := t55New(t, "", true, 4)
	r.markFirst(3)
	r.press("A")
	for i := 0; i < 8; i++ {
		if c, _ := r.l.bulk.chooser.Selected(); strings.Contains(c.label(), "Add to group") {
			break
		}
		r.press("j")
	}
	_, cmd := r.l.Update(uxKeyMsg(t, "enter"))
	push, ok := execCmd(cmd, time.Second).(tui.PushScreenMsg)
	if cmd == nil || !ok {
		t.Fatalf("no picker was pushed: %T", execCmd(cmd, time.Second))
	}
	picker, ok := push.Screen.(*ListScreen)
	if !ok || picker.onSelect == nil || picker.entry.Key != "user-groups" {
		t.Fatalf("picker %T", push.Screen)
	}
	if len(picker.Bindings()) == 0 || len(picker.marks) != 0 {
		t.Fatal("picker is unusable or marked")
	}
	picker.onSelect(t55Group, "Staff")
	drive(r.l, r.l.Reveal())
	if r.l.bulk == nil || r.l.bulk.phase != bulkConfirm {
		t.Fatalf("no plan after the pick:\n%s", r.l.View())
	}
	if v := r.l.View(); !strings.Contains(v, "Staff") || !strings.Contains(v, t55Group) {
		t.Fatalf("plan does not name the group:\n%s", v)
	}
	r.confirm()
	if got := r.writeIDs("POST"); len(got) != 3 || len(r.writes()) != 3 {
		t.Fatalf("writes %v", r.writes())
	}
	// Dismissing the picker without a choice drops the batch and writes nothing.
	r2 := t55New(t, "", true, 4)
	r2.markFirst(2)
	r2.press("A")
	r2.press("j")
	for i := 0; i < 8; i++ {
		if c, _ := r2.l.bulk.chooser.Selected(); strings.Contains(c.label(), "Add to group") {
			break
		}
		r2.press("j")
	}
	r2.l.Update(uxKeyMsg(t, "enter"))
	r2.l.Reveal()
	if r2.l.bulk != nil || len(r2.writes()) != 0 {
		t.Fatal("a dismissed picker left a batch behind")
	}
}

// Under read_only only copy and export are offered; nothing batch-writes.
func TestT55BulkReadOnlyOffersCopyAndExportOnly(t *testing.T) {
	r := t55New(t, "read_only", true, 4)
	r.markFirst(2)
	adv := t36BindingKeys(r.l)
	for _, k := range adv {
		if k == "A" {
			t.Fatalf("read_only advertises A: %v", adv)
		}
	}
	for _, want := range []string{"y", "ctrl+e"} {
		found := false
		for _, k := range adv {
			found = found || k == want
		}
		if !found {
			t.Fatalf("read_only lacks %q: %v", want, adv)
		}
	}
	_, cmd := r.l.Update(uxKeyMsg(t, "A"))
	if msg, _ := execCmd(cmd, time.Second).(tui.FlashMsg); !strings.Contains(msg.Text, "Write blocked") || r.l.bulk != nil {
		t.Fatalf("A under read_only: %+v, bulk %v", msg, r.l.bulk)
	}
	r.press("y")
	if len(r.Clipboard) != 1 || r.Clipboard[0] != r.ids[0]+"\n"+r.ids[1] {
		t.Fatalf("clipboard %q", r.Clipboard)
	}
	r.press("ctrl+e")
	if !strings.Contains(r.l.View(), "2 selected rows") {
		t.Fatalf("export does not say it is the selection:\n%s", r.l.View())
	}
	if len(r.writes()) != 0 {
		t.Fatal("read_only wrote")
	}
}

func TestT55BulkPickerOffersNoMarking(t *testing.T) {
	r := t55New(t, "", true, 3)
	p := NewListPickerForDestination(tui.RegistryByKey()["users"], session.Destination{Resource: "users"}, func(string, string) tea.Cmd { return nil })
	p.SetSession(r.sess)
	p.all = append([]json.RawMessage(nil), r.rows...)
	p.rebuild("", -1)
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	p.Update(uxKeyMsg(t, "space"))
	p.Update(uxKeyMsg(t, "V"))
	p.Update(uxKeyMsg(t, "A"))
	if len(p.marks) != 0 || p.bulk != nil {
		t.Fatal("picker marked rows or opened a batch")
	}
	for _, k := range t36BindingKeys(p) {
		if k == " " || k == "V" || k == "A" {
			t.Fatalf("picker advertises %q", k)
		}
	}
}

// Busy holds for the whole batch, leaving is refused, and a stray key cannot
// start or stop anything; nothing is lost when the batch lands.
func TestT55BulkBusyForTheWholeBatch(t *testing.T) {
	r := t55New(t, "", false, 4)
	r.gate = make(chan struct{})
	r.markFirst(3)
	r.choose("Delete")
	r.typeText("delete 3 users")
	r.press("enter")
	_, cmd := r.l.Update(uxKeyMsg(t, "y"))
	done := make(chan struct{})
	go func() { drive(r.l, cmd); close(done) }()
	for i := 0; i < 400 && r.wire.count("DELETE") == 0; i++ {
		time.Sleep(5 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("the batch finished while the first DELETE was held")
		default:
		}
	}
	if !r.l.Busy() || r.l.SafeToLeave() || !r.l.bulkRunning() {
		t.Fatalf("not busy during the batch: busy %v safe %v", r.l.Busy(), r.l.SafeToLeave())
	}
	for _, k := range []string{"esc", "A", "space", "q", "r"} {
		r.l.Update(uxKeyMsg(t, k))
	}
	if !r.l.bulkRunning() || r.l.markCount() != 3 {
		t.Fatal("a key changed the running batch")
	}
	close(r.gate)
	<-done
	if r.l.Busy() || !r.l.SafeToLeave() || len(r.writes()) != 3 {
		t.Fatalf("after the batch: busy %v writes %d", r.l.Busy(), len(r.writes()))
	}
}

// The marked count never grows to unloaded rows, and a refresh forgets marks
// whose rows are gone.
func TestT55MarksNeverCoverUnloadedRows(t *testing.T) {
	r := t55New(t, "", false, 4)
	r.markFirst(2)
	r.l.all = r.l.all[1:] // the first row is no longer loaded
	r.l.rebuild("", 0)
	if r.l.markCount() != 1 || len(r.l.markedIDs()) != 1 {
		t.Fatalf("marks %v", r.l.marks)
	}
	r.press("esc")
	if r.l.markCount() != 0 {
		t.Fatal("esc did not clear the marks")
	}
}
