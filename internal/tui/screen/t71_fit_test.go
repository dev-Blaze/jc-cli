package screen

// T-7.1 integration, fit and visibility half.
//
// Every assertion is made on tui.App.View(), the frame the terminal receives,
// at 80x24, 100x30 and 200x50, in four looks: monochrome, ASCII glyphs, dark
// and light TrueColor. Two kinds of check keep each other honest:
//
//   - FIT: lipgloss.Height(view) <= h and every line's ANSI-aware cell width
//     <= w. App.View clips the screen's body to the net budget, so this alone
//     would pass for a screen that renders nothing useful.
//   - VISIBILITY: the header names the profile, the footer is one row and says
//     how to get help, the screen's title and (where the case names one) its
//     focused row, target or decision line are on screen, and the screen's own
//     View fits its net body budget WITHOUT the shell cutting it.
//
// Nothing here talks to a tenant: the fixture transport is in memory, HOME is a
// temp dir, and the clipboard, editor and bookmark store are fakes.

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// t71Look is one rendering environment.
type t71Look struct {
	Name  string
	Color termenv.Profile
	Dark  bool
	ASCII bool // ASCII glyph set (JC_TUI_ASCII, TERM=linux, NO_COLOR)
}

var (
	t71Mono  = t71Look{"mono", termenv.Ascii, true, false}
	t71ASCII = t71Look{"ascii", termenv.Ascii, true, true}
	t71Dark  = t71Look{"dark", termenv.TrueColor, true, false}
	t71Light = t71Look{"light", termenv.TrueColor, false, false}

	t71Looks = []t71Look{t71Mono, t71ASCII, t71Dark, t71Light}
)

// t71Apply applies a look and returns the function that puts the previous one back.
func t71Apply(l t71Look) (restore func()) {
	prof, dark := lipgloss.ColorProfile(), lipgloss.HasDarkBackground()
	lipgloss.SetColorProfile(l.Color)
	lipgloss.SetHasDarkBackground(l.Dark)
	style.SetASCII(l.ASCII)
	return func() {
		style.SetASCII(false)
		lipgloss.SetColorProfile(prof)
		lipgloss.SetHasDarkBackground(dark)
	}
}

// t71Use applies a look for the rest of the test. Call it after newUXEnv.
func t71Use(t *testing.T, l t71Look) {
	t.Helper()
	t.Cleanup(t71Apply(l))
}

// t71Session is a session like the one `jc tui` builds, with a fetcher on the
// fake transport so the shell's own organization lookup runs.
func t71Session(e *uxEnv, role string) *session.Session {
	return session.New(session.Options{
		Profile: "ops", OrgID: "org-1", Role: role, Fetcher: e.Net.Fetcher(),
		Hosts: api.ResolvedHosts{Region: "us"},
		Lookup: func(p string) (string, bool) {
			if strings.HasSuffix(p, " create") || strings.HasSuffix(p, " update") {
				return "mutating", true
			}
			return "destructive", true
		},
	})
}

// t71Org registers the organization the header's lookup reads.
func t71Org(e *uxEnv, name string) {
	e.Net.On("GET", "/api/organizations", uxJSON(fmt.Sprintf(`{"totalCount":1,"results":[{"_id":"org-1","displayName":%q}]}`, name)))
}

// Per-check overrides, set by t71CheckState only: the profile the header must
// name, and whether the footer may be empty (a modal that owns its own keys).
var (
	t71ExpectProfile = "ops"
	t71EmptyFooterOK = false
)

var t71RuleRe = regexp.MustCompile(`^[─-]+$`)

// t71Frame is a view split the way the shell builds it: one header row, the
// body, and the footer (its rule plus the text rows under it).
type t71Frame struct {
	Lines  []string // ANSI-stripped, right-trimmed
	Header string
	Body   []string
	Foot   []string // text rows under the footer rule
	Rule   int      // index of the footer rule, -1 when there is none
}

func t71Split(view string) t71Frame {
	f := t71Frame{Rule: -1}
	for _, l := range strings.Split(view, "\n") {
		f.Lines = append(f.Lines, strings.TrimRight(ansi.Strip(l), " "))
	}
	for i := len(f.Lines) - 1; i >= 0; i-- {
		if t71RuleRe.MatchString(strings.TrimSpace(f.Lines[i])) && f.Lines[i] != "" {
			f.Rule = i
			break
		}
	}
	if len(f.Lines) > 0 {
		f.Header = f.Lines[0]
	}
	switch {
	case f.Rule > 0:
		f.Body, f.Foot = f.Lines[1:f.Rule], f.Lines[f.Rule+1:]
	case len(f.Lines) > 1:
		f.Body = f.Lines[1:]
	}
	return f
}

// t71MarkerRe is a row focus marker: the list's selected-row glyph (also
// followed by a mark star) or Home's focus arrow, at the start of a line or
// of a column. The ▸ of a sub-menu or a collapsed category is not one.
var t71MarkerRe = regexp.MustCompile(`(^|\s\s)(▌|>)\*? ?\S`)

func t71Marker(line string) bool { return t71MarkerRe.MatchString(line) }

// t71FocusLines are the body lines that carry a focus marker.
func t71FocusLines(f t71Frame) []string {
	var out []string
	for _, l := range f.Body {
		if t71Marker(l) {
			out = append(out, l)
		}
	}
	return out
}

// t71Check asserts FIT and the VISIBILITY invariants common to every state,
// then that each want string is on screen.
func t71Check(t *testing.T, what string, r *uxbRig, w, h int, want ...string) {
	t.Helper()
	view := r.d.View()
	// FIT, on the frame itself.
	if got := lipgloss.Height(view); got > h {
		t.Errorf("%s: view is %d lines in a %d-line terminal", what, got, h)
	}
	for i, l := range strings.Split(view, "\n") {
		if cw := ansi.StringWidth(l); cw > w {
			t.Errorf("%s: line %d is %d cells wide in a %d-column terminal: %q", what, i+1, cw, w, ansi.Strip(l))
		}
	}
	// ASCII glyphs: no chrome glyph survives; only fixture data (CJK, emoji) may be non-ASCII.
	if style.ASCII() {
		for _, r := range ansi.Strip(view) {
			if r > 0x7f && !strings.ContainsRune("李小龍🥋", r) {
				t.Errorf("%s: non-ASCII glyph %q (U+%04X) in an ASCII-glyph frame", what, r, r)
				break
			}
		}
	}
	f := t71Split(view)
	// VISIBILITY.
	if !strings.HasPrefix(f.Header, "jc") || !strings.Contains(f.Header, t71ExpectProfile) {
		t.Errorf("%s: header does not name the session profile: %q", what, f.Header)
	}
	if f.Rule < 0 || len(f.Foot) != 1 || (strings.TrimSpace(f.Foot[0]) == "" && !t71EmptyFooterOK) {
		t.Errorf("%s: footer is not exactly one text row under its rule (rule %d, rows %q)", what, f.Rule, f.Foot)
	}
	blank := true
	for _, l := range f.Body {
		if strings.TrimSpace(l) != "" {
			blank = false
		}
	}
	if blank {
		t.Errorf("%s: nothing but chrome is on screen:\n%s", what, view)
	}
	// The screen sized itself to the budget the shell gave it, instead of
	// leaning on the shell's clipping. The budget is the terminal minus the one
	// header row and the footer (rule plus text rows).
	if f.Rule >= 0 {
		budget := h - 1 - (len(f.Foot) + 1)
		raw := strings.Split(strings.TrimRight(r.top().View(), "\n"), "\n")
		if len(raw) > budget {
			t.Errorf("%s: the screen renders %d lines for a %d-line body: the shell clips it\n%s", what, len(raw), budget, strings.Join(raw[budget:], "\n"))
		}
		for i, l := range raw {
			if cw := ansi.StringWidth(l); cw > w {
				t.Errorf("%s: the screen's own line %d is %d cells wide in a %d-column body: %q", what, i+1, cw, w, ansi.Strip(l))
				break
			}
		}
	}
	text := strings.Join(f.Lines, "\n")
	for _, s := range want {
		if s != "" && !strings.Contains(text, s) {
			t.Errorf("%s: %q is not visible at %dx%d:\n%s", what, s, w, h, text)
		}
	}
}

// t71Title is the part of a screen title the header must keep at any width.
func t71Title(s tui.Screen) string {
	title := strings.TrimSpace(ansi.Strip(s.Title()))
	if i := strings.IndexAny(title, "(\n"); i > 0 {
		title = strings.TrimSpace(title[:i])
	}
	if style.ASCII() {
		title = style.FoldASCII(title)
	}
	return ansi.Truncate(title, 10, "")
}

// Every registered destination, children included, opened the way Home opens
// it (resolver, pushed on Home), fits and is visible at every size and look.
// Endpoints the fixture has no route for show their error state: that is a
// state too, and it must say which screen it is.
func TestT71FitEveryRegisteredDestination(t *testing.T) {
	entries := tui.BuildRegistry()
	flat := tui.FlattenEntries(entries)
	if len(flat) < 70 {
		t.Fatalf("walked %d registry entries; the walk has gone blind", len(flat))
	}
	type combo struct {
		look t71Look
		w, h int
		role string
	}
	var combos []combo
	for _, sz := range uxSizes {
		for _, l := range t71Looks {
			combos = append(combos, combo{l, sz[0], sz[1], ""})
		}
	}
	combos = append(combos, combo{t71Mono, 80, 24, "read_only"})
	for _, c := range combos {
		c := c
		name := fmt.Sprintf("%s/%dx%d", c.look.Name, c.w, c.h)
		if c.role != "" {
			name += "/" + c.role
		}
		t.Run(name, func(t *testing.T) {
			e := newUXEnv(t)
			t71Use(t, c.look)
			uxbRoutes(e)
			t71Org(e, "Acme Corp")
			res := NewDestinationResolver(entries)
			sess := t71Session(e, c.role)
			for _, en := range flat {
				s, err := res.Screen(EntryDestination(en))
				if err != nil {
					t.Errorf("%s: %v", en.Key, err)
					continue
				}
				r := uxbMountOn(e, c.w, c.h, sess, s, false)
				want := []string{t71Title(s)}
				if c.role == "read_only" {
					want = append(want, "READ-ONLY")
				}
				t71Check(t, en.Key, r, c.w, c.h, want...)
			}
		})
	}
}

// Every fixture mode of every concrete screen (nested editors, pickers,
// confirmations, typing modes, read_only variants) fits and is visible.
func TestT71FitEveryNestedScreenFixture(t *testing.T) {
	type combo struct {
		look t71Look
		w, h int
	}
	var combos []combo
	for _, sz := range uxSizes {
		combos = append(combos, combo{t71Mono, sz[0], sz[1]})
	}
	for _, l := range []t71Look{t71ASCII, t71Dark, t71Light} {
		combos = append(combos, combo{l, 80, 24}, combo{l, 200, 50})
	}
	cases := uxbCases()
	if len(cases) < 80 {
		t.Fatalf("only %d fixture cases; the inventory has gone blind", len(cases))
	}
	for _, c := range combos {
		c := c
		t.Run(fmt.Sprintf("%s/%dx%d", c.look.Name, c.w, c.h), func(t *testing.T) {
			for _, cs := range cases {
				cs := cs
				t.Run(strings.ReplaceAll(cs.Name, " ", "_"), func(t *testing.T) {
					e := newUXEnv(t)
					t71Use(t, c.look)
					r := cs.Build(e, c.w, c.h, nil)
					want := []string{t71Title(r.top())}
					t71Check(t, cs.Name, r, c.w, c.h, want...)
				})
			}
		})
	}
}

// Focus never leaves the screen: at the top and at the bottom of every kind of
// list (generic list, Home, sub-menu, pickers, catalogs) exactly one row
// carries the focus marker and it is on screen. A shell that clips the body
// would hide it when a screen budgets one row too many.
func TestT71FocusVisibleAtBothEnds(t *testing.T) {
	lists := map[string]bool{
		"HomeScreen": true, "SubMenuScreen": true, "ListScreen": true, "TablePickerScreen": true,
		"DirectoriesListScreen": true, "PatchPoliciesListScreen": true, "AppleMDMPoliciesListScreen": true,
		"AppleMDMPayloadsListScreen": true, "WindowsMDMPoliciesListScreen": true, "WindowsMDMCSPListScreen": true,
		"BundlesListScreen": true, "RecipeListScreen": true,
	}
	skip := regexp.MustCompile(`typing|filtering|export|empty|error|batch|prompt`)
	n := 0
	for _, sz := range uxSizes {
		w, h := sz[0], sz[1]
		for _, cs := range uxbCases() {
			if !lists[cs.Screen] || skip.MatchString(cs.Name) {
				continue
			}
			cs := cs
			t.Run(fmt.Sprintf("%dx%d/%s", w, h, strings.ReplaceAll(cs.Name, " ", "_")), func(t *testing.T) {
				e := newUXEnv(t)
				r := cs.Build(e, w, h, nil)
				for _, end := range []struct{ name, key string }{{"bottom", "G"}, {"top", "g"}} {
					r.d.Key(end.key)
					r.d.Settle()
					f := t71Split(r.d.View())
					if got := t71FocusLines(f); len(got) != 1 {
						t.Errorf("%s: %d focus rows on screen, want 1 (%q)\n%s", end.name, len(got), got, strings.Join(f.Lines, "\n"))
					}
					t71Check(t, cs.Name+" at "+end.name, r, w, h)
				}
			})
			n++
		}
	}
	if n < 40 {
		t.Fatalf("checked only %d list states; the walk has gone blind", n)
	}
}

// The shell before any size is known and at genuinely tiny sizes: no panic, no
// overflow, and a resize to a real size recovers the full screen.
func TestT71UnknownAndTinyInitialSizeThenResize(t *testing.T) {
	for _, tiny := range [][2]int{{20, 6}, {40, 10}, {12, 4}} {
		tiny := tiny
		t.Run(fmt.Sprintf("%dx%d", tiny[0], tiny[1]), func(t *testing.T) {
			e := newUXEnv(t)
			uxbRoutes(e)
			e.injectFetcher(nil)
			home := NewHomeScreen(tui.BuildRegistry())
			app := tui.NewApp(home, t71Session(e, ""))
			d := &uxDriver{t: t, env: e, app: app}
			d.add(app.Init())
			d.Settle() // no WindowSizeMsg yet: the size is unknown, not tiny
			// Unknown is not tiny: the shell has no width to bound a header or
			// footer by, so the screen is shown as it is, unclipped.
			if v := d.View(); !strings.Contains(ansi.Strip(v), "User Management") {
				t.Fatalf("unknown size renders nothing useful: %q", v)
			}
			d.Resize(tiny[0], tiny[1])
			d.Settle()
			v := d.View()
			if got := lipgloss.Height(v); got > tiny[1] {
				t.Errorf("tiny %dx%d: %d lines", tiny[0], tiny[1], got)
			}
			for i, l := range strings.Split(v, "\n") {
				if cw := ansi.StringWidth(l); cw > tiny[0] {
					t.Errorf("tiny %dx%d: line %d is %d cells: %q", tiny[0], tiny[1], i+1, cw, ansi.Strip(l))
				}
			}
			// Keys at a tiny size must not panic or leave the stack.
			for _, k := range []string{"down", "down", "enter", "ctrl+o"} {
				d.Key(k)
				d.Settle() // a push or pop lands before the next key
			}
			d.Resize(100, 30)
			d.Settle()
			f := t71Split(d.View())
			if len(t71FocusLines(f)) != 1 || !strings.Contains(f.Header, "Home") && !strings.Contains(f.Header, "ops") {
				t.Errorf("after resizing back to 100x30 the shell did not recover:\n%s", strings.Join(f.Lines, "\n"))
			}
			t71CheckBare(t, "recovered", d, 100, 30)
		})
	}
}

// t71CheckBare is the fit half of t71Check for a driver without a rig.
func t71CheckBare(t *testing.T, what string, d *uxDriver, w, h int) {
	t.Helper()
	v := d.View()
	if got := lipgloss.Height(v); got > h {
		t.Errorf("%s: %d lines in %d", what, got, h)
	}
	for i, l := range strings.Split(v, "\n") {
		if cw := ansi.StringWidth(l); cw > w {
			t.Errorf("%s: line %d is %d cells wide in %d", what, i+1, cw, w)
		}
	}
}

// The session is installed on every path a screen can be mounted by, before
// Init: with no fetcher injected, each screen reads through the session's
// fetcher (rows or an honest API error appear), never through the detached
// placeholder, and no request leaves the fake transport.
func TestT71SessionInstalledOnEveryMountPath(t *testing.T) {
	type path struct {
		name  string
		mount func(e *uxEnv, w, h int, sess *session.Session) *uxDriver
		want  string
	}
	app := func(e *uxEnv, root tui.Screen, sess *session.Session, w, h int) *uxDriver {
		a := tui.NewApp(root, sess)
		InstallPalette(a, tui.BuildRegistry(), sess, nil)
		d := &uxDriver{t: e.t, env: e, app: a}
		d.add(a.Init())
		d.Resize(w, h)
		d.Settle()
		return d
	}
	users := func() tui.Screen { return NewListScreen(tui.RegistryByKey()["users"]) }
	paths := []path{
		{"initial root", func(e *uxEnv, w, h int, s *session.Session) *uxDriver { return app(e, users(), s, w, h) }, "user01"},
		{"pushed", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			d.Send(tui.PushScreenMsg{Screen: users()})
			d.Settle()
			return d
		}, "user01"},
		{"replaced", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			d.Send(tui.ReplaceScreenMsg{Screen: users()})
			d.Settle()
			return d
		}, "user01"},
		{"opened from a list row", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, users(), s, w, h)
			d.Key("enter")
			d.Settle()
			return d
		}, "Identity"},
		{"create form from a list", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, users(), s, w, h)
			d.Key("n")
			d.Settle()
			return d
		}, "New user"},
		{"picker", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			d.Send(tui.PushScreenMsg{Screen: NewListScreen(tui.RegistryByKey()["users"]).AsPicker(func(string, string) tea.Cmd { return nil })})
			d.Settle()
			return d
		}, "user01"},
		{"direct jump to an object", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			scr, err := NewDestinationResolver(tui.BuildRegistry()).Screen(Destination{Resource: "users", ID: uxbUser, Label: "user01"})
			if err != nil {
				e.t.Fatal(err)
			}
			d.Send(tui.PushScreenMsg{Screen: scr})
			d.Settle()
			return d
		}, "Identity"},
		{"palette jump", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			d.Key(":")
			d.Settle()
			d.Type("Users")
			d.Key("enter")
			d.Settle()
			return d
		}, "user01"},
		{"dashboard (F2)", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			d := app(e, NewHomeScreen(tui.BuildRegistry()), s, w, h)
			d.Send(tui.PushScreenMsg{Screen: NewDashboardScreen()})
			d.Settle()
			return d
		}, "Organization Dashboard"},
		{"insights form", func(e *uxEnv, w, h int, s *session.Session) *uxDriver {
			return app(e, NewInsightsFormScreen(uxEntry(e.t, "insights")), s, w, h)
		}, "Directory Insights"},
	}
	for _, p := range paths {
		p := p
		t.Run(strings.ReplaceAll(p.name, " ", "_"), func(t *testing.T) {
			e := newUXEnv(t)
			e.NoInject = true
			uxbRoutes(e)
			d := p.mount(e, 100, 30, t71Session(e, ""))
			v := ansi.Strip(d.View())
			if strings.Contains(v, "no session attached") {
				t.Fatalf("a screen ran on the detached placeholder:\n%s", v)
			}
			if !strings.Contains(v, p.want) {
				t.Fatalf("%s: %q not on screen, so the session's fetcher did not serve it:\n%s", p.name, p.want, v)
			}
			for _, l := range e.Log.Entries() {
				if strings.Contains(l, "REFUSED") {
					t.Errorf("request left the fake transport: %s", l)
				}
			}
		})
	}
}
