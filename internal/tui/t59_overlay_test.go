package tui

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// t59Overlay records what it receives and closes on esc.
type t59Overlay struct {
	seen     []string
	disposed bool
	width    int
	height   int
	then     tea.Cmd
}

func (o *t59Overlay) Init() tea.Cmd { return nil }
func (o *t59Overlay) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	switch m := m.(type) {
	case tea.WindowSizeMsg:
		o.width, o.height = m.Width, m.Height
	case tea.KeyMsg:
		o.seen = append(o.seen, m.String())
		if m.String() == "esc" {
			return o, func() tea.Msg { return CloseOverlayMsg{Then: o.then} }
		}
	case t59Late:
		o.seen = append(o.seen, "late")
	}
	return o, nil
}
func (o *t59Overlay) View() string { return "+------+\n| over |\n+------+" }
func (o *t59Overlay) Dispose()     { o.disposed = true }
func (o *t59Overlay) Bindings() []binding.Binding {
	return []binding.Binding{{Key: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")), Group: "Over", Priority: 1, Handler: func() tea.Cmd { return nil }}}
}

type t59Late struct{}

// t59Pump runs cmd and feeds every resulting message back until none remain.
func t59Pump(a *App, cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				t59Pump(a, c)
			}
			return
		}
		if msg == nil {
			return
		}
		if _, ok := msg.(ClearFlashMsg); ok {
			return
		}
		_, cmd = a.Update(msg)
	}
}

func t59Send(a *App, msg tea.Msg) {
	_, cmd := a.Update(msg)
	t59Pump(a, cmd)
}

func t59App(t *testing.T, s Screen) (*App, *t59Overlay) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := NewApp(&mockScreen{title: "Home"})
	o := &t59Overlay{}
	for _, k := range []string{":", "ctrl+k"} {
		a.InstallGlobal(binding.Binding{Key: key.NewBinding(key.WithKeys(k), key.WithHelp(k, "palette")), Group: "Global", Priority: 25, Enabled: a.BrowseMode, Handler: func() tea.Cmd {
			return func() tea.Msg { return OpenOverlayMsg{Overlay: o} }
		}})
	}
	if s != nil {
		a.Update(PushScreenMsg{Screen: s})
	}
	a.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	return a, o
}

func TestT59OverlayOpensClosesAndRestoresScreen(t *testing.T) {
	s := &t31Screen{}
	a, o := t59App(t, s)
	before := a.View()
	for _, open := range []tea.Msg{t31Key(":"), tea.KeyMsg{Type: tea.KeyCtrlK}} {
		t59Send(a, open)
		if !a.OverlayOpen() {
			t.Fatalf("%v did not open the overlay", open)
		}
		if !strings.Contains(a.View(), "| over |") || !strings.Contains(a.View(), "Home") {
			t.Fatalf("overlay not drawn over the screen:\n%s", a.View())
		}
		t59Send(a, t31Key("q")) // typed into the overlay, not a quit
		t59Send(a, t31Key("z"))
		t59Send(a, t31Key("esc"))
		if a.OverlayOpen() || a.View() != before {
			t.Fatalf("esc did not restore the screen:\n%s\nwant\n%s", a.View(), before)
		}
	}
	if s.fired != 0 || len(s.seen) != 0 || !o.disposed {
		t.Fatalf("underlying screen saw keys: fired=%d seen=%v disposed=%v", s.fired, s.seen, o.disposed)
	}
	if a.quitting || a.nav.Depth() != 2 || a.nav.Current() != Screen(s) {
		t.Fatal("stack changed")
	}
	if len(o.seen) != 6 || o.seen[0] != "q" {
		t.Fatalf("overlay keys: %v", o.seen)
	}
}

func TestT59OverlayKeysAreLiteralInTextAndConfirm(t *testing.T) {
	for name, s := range map[string]*t31Screen{"text input": {text: true}, "confirm": {confirm: true}} {
		t.Run(name, func(t *testing.T) {
			a, _ := t59App(t, s)
			for _, k := range []tea.Msg{t31Key(":"), tea.KeyMsg{Type: tea.KeyCtrlK}} {
				t59Send(a, k)
				if a.OverlayOpen() {
					t.Fatalf("%v opened the overlay over %s", k, name)
				}
			}
			if len(s.seen) != 2 || s.seen[0] != ":" {
				t.Fatalf("keys did not reach the screen: %v", s.seen)
			}
			// OpenOverlayMsg from anywhere obeys the same rule.
			t59Send(a, OpenOverlayMsg{Overlay: &t59Overlay{}})
			if a.OverlayOpen() {
				t.Fatal("OpenOverlayMsg opened in a non-browse mode")
			}
		})
	}
}

func TestT59OverlayFooterAndHelp(t *testing.T) {
	a, _ := t59App(t, &t31Screen{})
	if !strings.Contains(a.View(), "palette") {
		t.Fatalf("browse footer lacks the palette key:\n%s", a.View())
	}
	t59Send(a, t31Key(":"))
	view := a.View()
	if strings.Contains(view, "F1:help") || strings.Contains(view, "quit") || strings.Contains(view, "palette") || !strings.Contains(view, "esc:close") {
		t.Fatalf("footer must show only the overlay's keys:\n%s", view)
	}
	t59Send(a, tea.KeyMsg{Type: tea.KeyF1})
	if a.nav.Depth() != 2 || !a.OverlayOpen() {
		t.Fatal("F1 over an overlay must do nothing")
	}
}

func TestT59OverlayDrawsInsideBodyBounds(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {40, 12}, {20, 6}, {10, 4}} {
		a, _ := t59App(t, &t31Screen{})
		a.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		t59Send(a, t31Key(":"))
		view := a.View()
		if lipgloss.Height(view) > size[1] || lipgloss.Width(view) > size[0] {
			t.Fatalf("%v: view %dx%d overflows:\n%s", size, lipgloss.Width(view), lipgloss.Height(view), view)
		}
	}
	a, o := t59App(t, nil)
	t59Send(a, t31Key(":"))
	b := BodyBounds(40, 12, a.headerView(), a.footerView())
	if o.width != b.Width || o.height != b.Height {
		t.Fatalf("overlay sized %dx%d, body %dx%d", o.width, o.height, b.Width, b.Height)
	}
}

func TestT59OverlayThenAndStaleResults(t *testing.T) {
	a, o := t59App(t, nil)
	o.then = func() tea.Msg { return PushScreenMsg{Screen: &mockScreen{title: "Next"}} }
	t59Send(a, t31Key(":"))
	scope := a.overlayScope
	t59Send(a, t31Key("esc"))
	if a.OverlayOpen() || a.nav.Current().Title() != "Next" {
		t.Fatal("Then did not run on the current screen after close")
	}
	// A result from the closed overlay's own command must be dropped.
	o.seen = nil
	t59Send(a, scope.Wrap(t59Late{}))
	if len(o.seen) != 0 {
		t.Fatal("closed overlay received a late message")
	}
}

func TestT59OverlayClosedByNavigationUnderneath(t *testing.T) {
	a, o := t59App(t, &t31Screen{})
	t59Send(a, t31Key(":"))
	t59Send(a, PushScreenMsg{Screen: &mockScreen{title: "Async"}})
	if a.OverlayOpen() || !o.disposed {
		t.Fatal("stack change left a dangling overlay")
	}
}

func TestT59ObserveNavigation(t *testing.T) {
	a, _ := t59App(t, nil)
	var kinds []NavKind
	a.ObserveNavigation(func(e NavEvent) { kinds = append(kinds, e.Kind) })
	t59Send(a, PushScreenMsg{Screen: &mockScreen{title: "A"}})
	t59Send(a, ReplaceScreenMsg{Screen: &mockScreen{title: "B"}})
	t59Send(a, t31Key(":"))
	t59Send(a, t31Key("esc"))
	t59Send(a, PopScreenMsg{})
	want := []NavKind{NavPush, NavReplace, NavOverlayOpen, NavOverlayClose, NavPop}
	if len(kinds) != len(want) {
		t.Fatalf("events %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events %v want %v", kinds, want)
		}
	}
}
