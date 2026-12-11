package screen

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// t59World is a real App (Home, session, palette) over the fake transport.
type t59World struct {
	e       *uxEnv
	d       *uxDriver
	sess    *session.Session
	entries []tui.ResourceEntry
	recents *PaletteRecents
}

func t59Session(e *uxEnv, org, role string) *session.Session {
	return session.New(session.Options{Profile: "prod", OrgID: org, Role: role, Hosts: api.ResolvedHosts{Region: "us"}, Fetcher: e.Net.Fetcher()})
}

func newT59World(t *testing.T, role string, actions ...PaletteAction) *t59World {
	t.Helper()
	e := newUXEnv(t)
	uxRoutes(e)
	e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"_id":"org-a","displayName":"Org A"}]}`))
	w := &t59World{e: e, entries: tui.BuildRegistry()}
	w.sess = t59Session(e, "org-a", role)
	w.mount(actions...)
	return w
}

func (w *t59World) mount(actions ...PaletteAction) {
	app := tui.NewApp(NewHomeScreen(w.entries), w.sess)
	app.NewHelpScreen = func() tui.Screen { return NewHelpScreen() }
	w.recents = InstallPalette(app, w.entries, w.sess, w.recents, actions...)
	w.d = &uxDriver{t: w.e.t, env: w.e, app: app}
	w.d.add(app.Init())
	w.d.Resize(80, 24)
	w.d.Settle()
}

func (w *t59World) open() {
	w.d.Key(":")
	w.d.Settle()
}
func (w *t59World) view() string { return w.d.View() }

// step runs commands and delivers everything except search replies, which stay
// held so a test decides their arrival order.
func (w *t59World) step() {
	notSearch := func(m tea.Msg) bool {
		inner, _ := uxUnwrap(m)
		_, ok := inner.(ObjectSearchMsg)
		return !ok
	}
	for i := 0; i < 8 && w.d.Pending() > 0; i++ {
		w.d.Collect()
		w.d.Deliver(notSearch)
	}
}

func (w *t59World) writes() []string {
	var out []string
	for _, l := range w.e.Log.Entries() {
		if !strings.HasPrefix(l, "net ") {
			continue
		}
		if strings.HasPrefix(l, "net GET ") || strings.HasPrefix(l, "net POST /api/search/") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func t59Fits(t *testing.T, view string, w, h int) {
	t.Helper()
	if got := lipgloss.Height(view); got > h {
		t.Fatalf("height %d > %d:\n%s", got, h, view)
	}
	for i, l := range strings.Split(view, "\n") {
		if got := lipgloss.Width(l); got > w {
			t.Fatalf("line %d width %d > %d: %q", i, got, w, l)
		}
	}
}

func TestT59E2EJumpByAbbreviation(t *testing.T) {
	for _, tc := range []struct{ query, want string }{{"grp", "User Groups"}, {"google", "Google Workspace"}} {
		t.Run(tc.query, func(t *testing.T) {
			w := newT59World(t, "")
			w.open()
			w.d.Type(tc.query)
			view := w.view()
			lines := strings.Split(view, "\n")
			var rows []string
			for _, l := range lines {
				if strings.Contains(l, tc.want) {
					rows = append(rows, l)
				}
			}
			if len(rows) == 0 {
				t.Fatalf("%q does not find %q:\n%s", tc.query, tc.want, view)
			}
			w.d.Key("enter")
			w.d.Settle()
			after := w.view()
			if strings.Contains(after, "> "+tc.query) || !strings.Contains(strings.Split(after, "\n")[0], tc.want) {
				t.Fatalf("enter did not open %q (header line %q):\n%s", tc.want, strings.Split(after, "\n")[0], after)
			}
			w.d.Key("ctrl+o")
			w.d.Settle()
			if strings.Contains(strings.Split(w.view(), "\n")[0], tc.want) {
				t.Fatalf("back did not return home:\n%s", w.view())
			}
		})
	}
}

// t59SearchWith answers the users search with h and every other searchable
// resource with no matches.
func t59SearchWith(w *t59World, h uxHandler) {
	w.e.Net.On("POST", "/api/search/systemusers", h)
	for _, e := range w.entries {
		if e.SearchEndpoint != "" && e.SearchEndpoint != "/search/systemusers" {
			w.e.Net.On("POST", "/api"+e.SearchEndpoint, uxJSON(`{"results":[],"totalCount":0}`))
		}
	}
}

// t59Search answers by search term; rows come from the term.
func t59Search(w *t59World, byTerm map[string]string) {
	t59SearchWith(w, func(_ *http.Request, body []byte) (int, string) {
		for term, out := range byTerm {
			if strings.Contains(string(body), `"searchTerm":"`+term+`"`) {
				return http.StatusOK, out
			}
		}
		return http.StatusOK, `{"results":[],"totalCount":0}`
	})
}

const t59Alices = `{"results":[{"_id":"aaaa00000000000000000001","username":"alice","email":"alice@a.example"},{"_id":"aaaa00000000000000000002","username":"alice2","email":"alice@b.example"}],"totalCount":2}`

func t59UserDetail(w *t59World, id, name string) {
	w.e.Net.On("GET", "/api/systemusers/"+id, uxJSON(fmt.Sprintf(`{"_id":%q,"username":%q,"email":"%s@x.example"}`, id, name, name)))
}

func TestT59E2EObjectSearchAmbiguousToDetailAndBack(t *testing.T) {
	for _, query := range []string{"@alice", "user alice"} {
		t.Run(query, func(t *testing.T) {
			w := newT59World(t, "")
			t59Search(w, map[string]string{"alice": t59Alices})
			t59UserDetail(w, "aaaa00000000000000000001", "alice")
			t59UserDetail(w, "aaaa00000000000000000002", "alice2")
			w.open()
			w.d.Type(query)
			w.d.Settle()
			view := w.view()
			if !strings.Contains(view, "alice2") || strings.Count(view, "Users") < 2 {
				t.Fatalf("two candidates must be listed:\n%s", view)
			}
			// Ambiguous: nothing opens until one is chosen.
			if strings.Contains(strings.Split(view, "\n")[0], "alice") {
				t.Fatalf("opened without a selection:\n%s", view)
			}
			w.d.Key("down", "enter")
			w.d.Settle()
			after := w.view()
			if !strings.Contains(strings.Split(after, "\n")[0], "alice2") {
				t.Fatalf("second candidate not opened:\n%s", after)
			}
			var gotByID bool
			for _, l := range w.e.Log.Entries() {
				gotByID = gotByID || l == "net GET /api/systemusers/aaaa00000000000000000002"
			}
			if !gotByID {
				t.Fatalf("detail was not fetched by stable ID: %v", w.e.Log.Entries())
			}
			w.d.Key("ctrl+o")
			w.d.Settle()
			if strings.Contains(strings.Split(w.view(), "\n")[0], "alice") {
				t.Fatalf("back from direct detail did not return:\n%s", w.view())
			}
			if got := w.writes(); len(got) != 0 {
				t.Fatalf("palette flow wrote: %v", got)
			}
		})
	}
}

func TestT59E2ESlowOlderSearchIsDropped(t *testing.T) {
	w := newT59World(t, "")
	t59Search(w, map[string]string{
		"a":  `{"results":[{"_id":"s1","username":"stale-a"}],"totalCount":1}`,
		"al": `{"results":[{"_id":"f1","username":"fresh-al"}],"totalCount":1}`,
	})
	w.open()
	w.d.Type("@a")
	w.step() // A is "in flight": its reply is held
	w.d.Type("l")
	w.step() // B (the newer query) answers
	isFresh := func(m tea.Msg) bool {
		inner, _ := uxUnwrap(m)
		r, ok := inner.(ObjectSearchMsg)
		return ok && len(r.Results) == 1 && r.Results[0].Destination.ID == "f1"
	}
	w.d.Deliver(isFresh)
	if v := w.view(); !strings.Contains(v, "fresh-al") {
		t.Fatalf("newer result missing:\n%s", v)
	}
	w.d.DeliverAll() // now the slow, older reply arrives
	if v := w.view(); !strings.Contains(v, "fresh-al") || strings.Contains(v, "stale-a") {
		t.Fatalf("older reply replaced the newer one:\n%s", v)
	}
}

func TestT59E2EEmptyErrorAndReadOnly(t *testing.T) {
	w := newT59World(t, "")
	t59Search(w, nil)
	w.open()
	w.d.Type("@nobody")
	w.d.Settle()
	if v := w.view(); !strings.Contains(v, "No matches") {
		t.Fatalf("empty state:\n%s", v)
	}
	w.d.Key("enter") // nothing to select; must not navigate
	if v := w.view(); !strings.Contains(v, "No matches") || !w.d.app.OverlayOpen() {
		t.Fatalf("enter on empty closed the palette:\n%s", v)
	}

	w = newT59World(t, "")
	t59SearchWith(w, uxStatus(500, `{"message":"boom\u001b[31m"}`))
	w.open()
	w.d.Type("@alice")
	w.d.Settle()
	v := w.view()
	if !strings.Contains(v, "500") && !strings.Contains(strings.ToLower(v), "error") {
		t.Fatalf("error state:\n%s", v)
	}
	if strings.Contains(v, "\x1b[31m") {
		t.Fatal("error text was not sanitized")
	}
	w.d.Key("esc")
	w.d.Settle()
	if w.d.app.OverlayOpen() {
		t.Fatal("esc must close from the error state")
	}

	// read_only: navigation is unchanged and nothing writes.
	w = newT59World(t, "read_only")
	t59Search(w, map[string]string{"alice": t59Alices})
	t59UserDetail(w, "aaaa00000000000000000001", "alice")
	w.open()
	w.d.Type("@alice")
	w.d.Settle()
	w.d.Key("enter")
	w.d.Settle()
	if !strings.Contains(strings.Split(w.view(), "\n")[0], "alice") {
		t.Fatalf("read_only cannot open a result:\n%s", w.view())
	}
	if got := w.writes(); len(got) != 0 {
		t.Fatalf("read_only wrote: %v", got)
	}
}

func TestT59E2EHomeBackstopThroughApp(t *testing.T) {
	w := newT59World(t, "")
	w.d.Send(tui.PushScreenMsg{Screen: &t59Dirty{}})
	w.d.Settle()
	w.d.Key("H")
	w.d.Settle()
	if !strings.Contains(w.view(), "Dirty draft") {
		t.Fatalf("H discarded a dirty screen:\n%s", w.view())
	}
}

type t59Dirty struct{}

func (*t59Dirty) Title() string                         { return "Dirty draft" }
func (*t59Dirty) Init() tea.Cmd                         { return nil }
func (s *t59Dirty) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func (*t59Dirty) View() string                          { return "Dirty draft" }
func (*t59Dirty) Dirty() bool                           { return true }

var _ = errors.New
var _ = config.PinScope{}
var _ = style.Glyphs
var _ = termenv.Ascii
