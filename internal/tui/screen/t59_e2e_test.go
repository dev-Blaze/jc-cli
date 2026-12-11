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
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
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
	return session.New(session.Options{Profile: "prod", OrgID: org, Role: role, Hosts: api.ResolvedHosts{Region: "us"}, Fetcher: e.Net.Fetcher(), Lookup: func(p string) (string, bool) {
		if strings.HasSuffix(p, " create") || strings.HasSuffix(p, " update") {
			return "mutating", true
		}
		return "destructive", true
	}})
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

// --- ":" and ctrl+k are literal where text is being typed ---

func t59LiteralColon(t *testing.T, w *t59World, typed func() string) {
	t.Helper()
	for _, k := range []string{":", "ctrl+k"} {
		w.d.Key(k)
		w.d.Settle()
		if w.d.app.OverlayOpen() {
			t.Fatalf("%s opened the palette over text input", k)
		}
	}
	if got := typed(); !strings.Contains(got, ":") {
		t.Fatalf("':' was not typed literally: %q", got)
	}
}

func TestT59E2EPaletteKeysAreLiteralWhileTyping(t *testing.T) {
	t.Run("list filter", func(t *testing.T) {
		w := newT59World(t, "")
		l := NewListScreen(uxEntry(t, "users"))
		w.d.Send(tui.PushScreenMsg{Screen: l})
		w.d.Settle()
		w.d.Key("/")
		if !l.TextInputActive() {
			t.Fatal("filter did not open")
		}
		before := w.view()
		t59LiteralColon(t, w, func() string { return w.view() })
		if !l.TextInputActive() || w.view() == before {
			t.Fatal("the filter did not take the key")
		}
	})
	t.Run("form field", func(t *testing.T) {
		w := newT59World(t, "")
		f := NewFormScreen(testIPListEntry(), "create", nil)
		w.d.Send(tui.PushScreenMsg{Screen: f})
		w.d.Settle()
		if !f.TextInputActive() {
			t.Fatal("form has no active text field")
		}
		t59LiteralColon(t, w, func() string { return w.view() })
	})
	t.Run("confirm typing phase", func(t *testing.T) {
		w := newT59World(t, "")
		e := uxEntry(t, "users")
		w.e.Net.On("GET", "/api/systemusers/"+t36UserID, uxJSON(`{"_id":"`+t36UserID+`","username":"user01"}`))
		d := NewDetailScreen(e, t36UserID, "user01")
		w.d.Send(tui.PushScreenMsg{Screen: d})
		w.d.Settle()
		w.d.Key("D")
		if d.confirm == nil || d.confirm.Phase() != component.PhaseTyping {
			t.Fatalf("no typing confirm:\n%s", w.view())
		}
		for _, k := range []string{":", "ctrl+k"} {
			w.d.Key(k)
			w.d.Settle()
			if w.d.app.OverlayOpen() {
				t.Fatalf("%s opened the palette over a confirm", k)
			}
		}
		if d.confirm == nil || d.confirm.Phase() != component.PhaseTyping {
			t.Fatal("the confirm was disturbed")
		}
		if got := w.writes(); len(got) != 0 {
			t.Fatalf("wrote: %v", got)
		}
	})
}

func TestT59E2EOverlayRestoresUnderlyingStateExactly(t *testing.T) {
	w := newT59World(t, "")
	l := NewListScreen(uxEntry(t, "users"))
	w.d.Send(tui.PushScreenMsg{Screen: l})
	w.d.Settle()
	w.d.Key("down", "down", "down", "G")
	before := w.view()
	cursor := l.table.Cursor
	w.open()
	w.d.Type("grp")
	w.d.Key("down", "esc")
	w.d.Settle()
	if w.d.app.OverlayOpen() || w.view() != before || l.table.Cursor != cursor {
		t.Fatalf("underlying list changed across the overlay:\n%s\nwant\n%s", w.view(), before)
	}
}

// --- recents ---

func TestT59E2ERecentsRecordEveryNavigationAndStayInTheirOrg(t *testing.T) {
	w := newT59World(t, "")
	t59UserDetail(w, "aaaa00000000000000000001", "alice")
	// Home opens Users; the list opens a detail (drill-down).
	w.d.Key("down", "down", "down", "down", "enter") // Users
	w.d.Settle()
	w.d.Key("enter")
	w.d.Settle()
	// A resolver open of a typed, direct detail.
	w.d.Send(tui.PushScreenMsg{Screen: mustScreen(t, w.entries, Destination{Destination: session.Destination{Resource: "users", ID: "aaaa00000000000000000001"}, Label: "alice"})})
	w.d.Settle()
	got := w.recents.List(w.sess)
	if len(got) < 2 {
		t.Fatalf("recents: %#v", got)
	}
	var kinds []string
	for _, d := range got {
		kinds = append(kinds, d.Resource+"/"+d.ID)
	}
	if got[0].ID != "aaaa00000000000000000001" || got[0].Label != "alice" {
		t.Fatalf("newest recent is not the direct detail: %v", kinds)
	}
	var sawList, sawDrill bool
	for _, d := range got {
		sawList = sawList || (d.Resource == "users" && d.ID == "")
		sawDrill = sawDrill || (d.Resource == "users" && d.ID != "" && d.ID != "aaaa00000000000000000001")
	}
	if !sawList || !sawDrill {
		t.Fatalf("home open or drill-down not recorded: %v", kinds)
	}
	// The palette lists them for this org...
	w.open()
	if v := w.view(); !strings.Contains(v, "Recent") {
		t.Fatalf("palette shows no recents:\n%s", v)
	}
	w.d.Key("esc")
	w.d.Settle()
	// ...and another org on the same recents store sees none.
	other := t59Session(w.e, "org-b", "")
	if len(w.recents.List(other)) != 0 {
		t.Fatal("recents leaked across orgs")
	}
	w.sess = other
	w.mount()
	w.open()
	if v := w.view(); strings.Contains(v, "Recent") {
		t.Fatalf("another org's recents are visible:\n%s", v)
	}
}

func mustScreen(t *testing.T, entries []tui.ResourceEntry, d Destination) tui.Screen {
	t.Helper()
	s, err := NewDestinationResolver(entries).Screen(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestT59E2EBackDoesNotRecordAndCapIsTen(t *testing.T) {
	w := newT59World(t, "")
	for i := 0; i < 12; i++ {
		d := Destination{Destination: session.Destination{Resource: "users", ID: fmt.Sprintf("id%02d", i)}}
		w.d.Send(tui.PushScreenMsg{Screen: mustScreen(t, w.entries, d)})
		w.d.Settle()
		w.d.Key("ctrl+o")
		w.d.Settle()
	}
	if got := w.recents.List(w.sess); len(got) != 10 || got[0].ID != "id11" {
		t.Fatalf("recents: %#v", got)
	}
}

// --- SSO last 24h, profile switch, pins ---

func TestT59E2ESSOLast24hIsATypedInsightsDestination(t *testing.T) {
	d := SSOLast24h()
	if d.Resource != "insights" || d.InsightsScope != InsightsScopeSSO24h || d.Validate() != nil {
		t.Fatalf("%#v", d)
	}
	svc, last, err := ParseInsightsScope(d.InsightsScope)
	if err != nil || svc != "sso" || last != "24h" {
		t.Fatal(svc, last, err)
	}
	for _, bad := range []string{"service=nope;last=24h", "service=sso;last=2y", "service=sso", "x", "service=sso;last=24h;a=b"} {
		if _, _, err := ParseInsightsScope(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if (Destination{Destination: session.Destination{Resource: "users", InsightsScope: InsightsScopeSSO24h}}).Validate() == nil {
		t.Fatal("scope on a non-insights destination accepted")
	}

	w := newT59World(t, "")
	w.open()
	w.d.Type("sso")
	if v := w.view(); !strings.Contains(v, "SSO last 24h") {
		t.Fatalf("action missing:\n%s", v)
	}
	w.d.Key("enter")
	w.d.Settle()
	form, ok := w.d.app.Current().(*InsightsFormScreen)
	if !ok || api.ValidInsightsServices[form.serviceIdx] != "sso" || insightsTimeRangePresets[form.timeRangeIdx] != "24h" {
		t.Fatalf("insights form not scoped to sso/24h: %T", w.d.app.Current())
	}
	if got := w.recents.List(w.sess); len(got) == 0 || got[0].InsightsScope != InsightsScopeSSO24h {
		t.Fatalf("recent lost the scope: %#v", got)
	}
}

func TestT59E2EProfileSwitchOnlyWhenInstalled(t *testing.T) {
	w := newT59World(t, "")
	w.open()
	w.d.Type("profile")
	if v := w.view(); strings.Contains(strings.ToLower(v), "switch") || !strings.Contains(v, "No matches") {
		t.Fatalf("profile switch advertised without being installed:\n%s", v)
	}
	var ran bool
	w = newT59World(t, "", PaletteAction{Label: "Switch profile", Detail: "Session", Run: func() tea.Cmd {
		ran = true
		return func() tea.Msg { return tui.FlashMsg{Text: "switcher"} }
	}})
	w.open()
	w.d.Type("profile")
	if v := w.view(); !strings.Contains(v, "Switch profile") {
		t.Fatalf("installed action missing:\n%s", v)
	}
	w.d.Key("enter")
	w.d.Settle()
	if !ran || w.d.app.OverlayOpen() {
		t.Fatal("installed action did not run after closing")
	}
}

func TestT59E2EPinLoadErrorIsANonFatalSanitizedRow(t *testing.T) {
	w := newT59World(t, "")
	uxSwap(t, &pinLoader, func(config.PinScope) ([]config.Pin, error) {
		return nil, errors.New("bad \x1b[31mpins\x1b]0;x\a file")
	})
	w.open()
	v := w.view()
	if !strings.Contains(v, "Pins could not be read") || strings.Contains(v, "\x1b") || strings.Contains(v, "\a") {
		t.Fatalf("pin error row:\n%q", v)
	}
	// Registry paths still work, and the notice row never navigates.
	w.d.Key("enter")
	if !w.d.app.OverlayOpen() {
		t.Fatal("enter on the notice row closed the palette")
	}
	w.d.Type("grp")
	w.d.Key("enter")
	w.d.Settle()
	if !strings.Contains(strings.Split(w.view(), "\n")[0], "User Groups") {
		t.Fatalf("registry navigation broke after a pin error:\n%s", w.view())
	}
}

// --- fit, advertised keys, writes ---

func TestT59E2ELongResultsFitAt80x24InEveryRendering(t *testing.T) {
	long := strings.Repeat("longname-", 40)
	var rows []string
	for i := 0; i < 60; i++ {
		rows = append(rows, fmt.Sprintf(`{"_id":"id%03d","username":"%s%d\u001b[31m"}`, i, long, i))
	}
	for name, setup := range map[string]func(t *testing.T){
		"normal": func(t *testing.T) {
			prof := lipgloss.ColorProfile()
			lipgloss.SetColorProfile(termenv.ANSI256)
			t.Cleanup(func() { lipgloss.SetColorProfile(prof) })
		},
		"no_color": func(t *testing.T) { t.Setenv("NO_COLOR", "1") },
		"ascii": func(t *testing.T) {
			t.Setenv("JC_TUI_ASCII", "1")
			style.SetASCII(true)
			t.Cleanup(func() { style.SetASCII(false) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newT59World(t, "")
			setup(t)
			t59Search(w, map[string]string{"long": `{"results":[` + strings.Join(rows, ",") + `],"totalCount":60}`})
			w.d.Resize(80, 24)
			w.open()
			w.d.Type("@long")
			w.d.Settle()
			v := w.view()
			t59Fits(t, v, 80, 24)
			if !strings.Contains(v, "longname") {
				t.Fatalf("results not visible:\n%s", v)
			}
			w.d.Key("down", "down", "down")
			t59Fits(t, w.view(), 80, 24)
			if name == "ascii" && strings.ContainsAny(strings.SplitN(v, "\n", 3)[1], "╭╮╰╯│─") {
				t.Fatalf("ASCII mode drew box glyphs:\n%s", v)
			}
			// Tiny terminals still fit.
			for _, sz := range [][2]int{{40, 12}, {20, 6}} {
				w.d.Resize(sz[0], sz[1])
				t59Fits(t, w.view(), sz[0], sz[1])
			}
		})
	}
}

func TestT59E2EEveryAdvertisedPaletteKeyReacts(t *testing.T) {
	w := newT59World(t, "")
	w.open()
	press := func(want string) {
		t.Helper()
		before := w.view()
		w.d.Key(want)
		w.d.Settle()
		if w.view() == before && w.d.app.OverlayOpen() {
			t.Fatalf("advertised %q did nothing:\n%s", want, before)
		}
	}
	footer := func() string { f := strings.Split(w.view(), "\n"); return f[len(f)-1] }
	if f := footer(); strings.Contains(f, "up") || !strings.Contains(f, "down:next") || !strings.Contains(f, "enter:select") || !strings.Contains(f, "esc:close") || strings.Contains(f, "quit") || strings.Contains(f, "F1") {
		t.Fatalf("footer at the top row: %q", f)
	}
	press("down")
	if f := footer(); !strings.Contains(f, "up:previous") {
		t.Fatalf("up not advertised once movable: %q", f)
	}
	press("up")
	// While typing, keys that are text stay text: ? and q are not help or quit.
	w.d.Type("?q")
	if !w.d.app.OverlayOpen() || w.d.Quit() || strings.Contains(w.view(), "Help") {
		t.Fatal("? or q escaped the palette's text field")
	}
	if f := footer(); strings.Contains(f, "?") {
		t.Fatalf("footer claims ?: %q", f)
	}
	w.d.Key("esc")
	w.d.Settle()
	if w.d.app.OverlayOpen() {
		t.Fatal("esc did not close")
	}
}

func TestT59E2EPaletteNeverWritesWithoutThePlanPath(t *testing.T) {
	w := newT59World(t, "")
	t59Search(w, map[string]string{"alice": t59Alices})
	t59UserDetail(w, "aaaa00000000000000000001", "alice")
	w.open()
	w.d.Type("@alice")
	w.d.Settle()
	w.d.Key("enter") // opens the detail: a read
	w.d.Settle()
	w.d.Key("D") // the detail's delete goes through its own plan and typed confirm
	if got := w.writes(); len(got) != 0 {
		t.Fatalf("a write left without confirmation: %v", got)
	}
	if v := w.view(); !strings.Contains(v, "Delete") {
		t.Fatalf("delete did not stop at its confirm:\n%s", v)
	}
}

func TestT59E2EOverlayDoesNotDuplicateDashboard(t *testing.T) {
	w := newT59World(t, "")
	w.open()
	w.d.Type("dashboard")
	w.d.Key("enter")
	w.d.Settle()
	w.open()
	w.d.Type("dashboard")
	w.d.Key("enter")
	w.d.Settle()
	if n := strings.Count(strings.Split(w.view(), "\n")[0], "Dashboard"); n != 1 {
		t.Fatalf("dashboard stacked: %q", strings.Split(w.view(), "\n")[0])
	}
}

var _ = errors.New
