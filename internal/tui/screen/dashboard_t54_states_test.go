package screen

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

// t54States are the dashboard, settings and MFA states whose advertised keys
// must all react (the t36 contract: nothing is advertised that does nothing).
func t54States() []t36State {
	rw := t36WritableSession
	mount := func(e *uxEnv, s tui.Screen, w, h int, setup func(*uxDriver)) (*uxDriver, tui.Screen) {
		d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
		d.Send(tui.PushScreenMsg{Screen: s})
		d.Settle()
		if setup != nil {
			setup(d)
		}
		return d, s
	}
	dash := func(setup func(*uxDriver)) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) { return mount(e, NewDashboardScreen(), w, h, setup) }
	}
	mfa := func(setup func(*uxEnv)) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			t54MFARoutes(e)
			if setup != nil {
				setup(e)
			}
			return mount(e, NewMFAOverviewScreen(), w, h, nil)
		}
	}
	return []t36State{
		{"dashboard cards", 4, dash(nil)},
		{"dashboard cards middle", 5, dash(func(d *uxDriver) { d.Key("l", "l") })},
		{"dashboard cards last", 4, dash(func(d *uxDriver) { d.Key("l", "l", "l", "l", "l", "l") })},
		{"dashboard attention focused", 5, dash(func(d *uxDriver) { d.Key("tab") })},
		{"dashboard attention no drill", 4, dash(func(d *uxDriver) { d.Key("tab", "j", "j", "j", "j") })},
		{"dashboard user status bar", 5, dash(func(d *uxDriver) { d.Key("tab", "tab", "j", "j") })},
		{"dashboard mfa single bar", 4, dash(func(d *uxDriver) { d.Key("tab", "tab", "tab") })},
		{"dashboard events not drillable", 4, dash(func(d *uxDriver) { d.Key("shift+tab", "shift+tab") })},
		{"dashboard loading", 3, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewDashboardScreen()
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Collect() // requests run, replies stay undelivered
			return d, s
		}},
		{"dashboard all failed", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			for _, p := range []string{"/api/systemusers", "/api/systems", "/api/commands", "/api/applications", "/api/v2/usergroups", "/api/v2/systemgroups", "/api/v2/policies"} {
				e.Net.On("GET", p, uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture"}`))
			}
			return dash(nil)(e, w, h)
		}},
		{"dashboard settings", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			c := NewDashboardConfigScreen()
			d, _ := mount(e, NewDashboardScreen(), w, h, nil)
			d.Send(tui.PushScreenMsg{Screen: c})
			d.Settle()
			return d, c
		}},
		{"dashboard settings edited", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			c := NewDashboardConfigScreen()
			d, _ := mount(e, NewDashboardScreen(), w, h, nil)
			d.Send(tui.PushScreenMsg{Screen: c})
			d.Settle()
			d.Key("j", "space")
			return d, c
		}},
		{"mfa loading", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			t54MFARoutes(e)
			s := NewMFAOverviewScreen()
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Collect()
			return d, s
		}},
		{"mfa loaded", 4, mfa(nil)},
		{"mfa loaded scrolled", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			d, s := mfa(nil)(e, w, h)
			d.Key("j", "j", "j")
			return d, s
		}},
		{"mfa failed", 3, mfa(func(e *uxEnv) {
			e.Net.On("GET", "/api/organizations", uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture"}`))
		})},
	}
}

// Every key a dashboard, settings or MFA state advertises (footer and bindings),
// at 80x24 and 200x50, does something.
func TestT54EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t54States() {
		for _, size := range [][2]int{{80, 24}, {200, 50}} {
			t.Run(fmt.Sprintf("%s/%dx%d", st.name, size[0], size[1]), func(t *testing.T) {
				keys := t36PressAll(t, st, size[0], size[1])
				t.Logf("%s @%dx%d: pressed %v", st.name, size[0], size[1], keys)
			})
		}
	}
}

// What is advertised follows the state: no h on the first card, no k at the top
// of a list of bars, the retry only after a failure, scrolling only when there
// is something to scroll to.
func TestT54BindingsFollowState(t *testing.T) {
	keysOf := func(s tui.Screen) string { return strings.Join(t36BindingKeys(s), " ") }
	e := newUXEnv(t)
	dd, s := t54States()[0].build(e, 80, 24)
	_ = dd
	d := s.(*DashboardScreen)
	if k := keysOf(d); strings.Contains(k, "h") && strings.Contains(" "+k+" ", " h ") || !strings.Contains(" "+k+" ", " l ") {
		t.Errorf("first card advertises %q", k)
	}
	d.focusIdx = 1 // user-status
	if k := " " + keysOf(d) + " "; strings.Contains(k, " k ") || !strings.Contains(k, " j ") {
		t.Errorf("top bar advertises %q", k)
	}
	d.focusIdx = 5 // events (never drillable)
	if k := " " + keysOf(d) + " "; strings.Contains(k, " enter ") {
		t.Errorf("a bar with no drill-down must not advertise enter: %q", k)
	}
	// MFA: retry only once loaded or failed; nothing to scroll while loading.
	m := NewMFAOverviewScreen()
	if k := keysOf(m); k != "" {
		t.Errorf("loading MFA advertises %q", k)
	}
	// Settings reachable by "," and "c" is a hidden alias (never advertised).
	for _, b := range d.Bindings() {
		h := b.Key.Help()
		if h.Key == "c" {
			t.Error("c must be hidden")
		}
		if h.Key == "," && h.Desc != "settings" {
			t.Errorf(", is %q", h.Desc)
		}
	}
}

// F2 on the dashboard does not push a second dashboard; c reaches settings with
// its migration flash through the bindings alone (no shell special case).
func TestT54F2AndCAliasThroughBindings(t *testing.T) {
	newUXEnv(t)
	d := NewDashboardScreen()
	bm := tui.BindingMap(d.Bindings())
	cmd, ok := bm.Dispatch(tea.KeyMsg{Type: tea.KeyF2})
	if !ok {
		t.Fatal("f2 is not handled by the dashboard")
	}
	if f, isFlash := cmd().(tui.FlashMsg); !isFlash || !strings.Contains(f.Text, "Already on the dashboard") {
		t.Errorf("f2 -> %T", cmd())
	}
	cmd, ok = bm.Dispatch(keyRune('c'))
	if !ok {
		t.Fatal("c is not handled")
	}
	var pushed, flashed bool
	var walk func(c tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if kids, ok := uxChildren(msg); ok { // tea.BatchMsg or tea.sequenceMsg
			for _, k := range kids {
				walk(k)
			}
			return
		}
		switch m := msg.(type) {
		case tui.PushScreenMsg:
			_, pushed = m.Screen.(*DashboardConfigScreen)
		case tui.FlashMsg:
			flashed = strings.Contains(m.Text, "moved to ,")
		}
	}
	walk(cmd)
	if !pushed || !flashed {
		t.Errorf("c: pushed=%v flashed=%v", pushed, flashed)
	}
}
