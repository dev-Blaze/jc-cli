package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// t61Screen is a frame that can be busy, dirty or in text input, and records disposal.
type t61Screen struct {
	mockScreen
	busy, dirty, text, disposed bool
	scope                       FrameScope
}

func (s *t61Screen) Mount(sc FrameScope)                 { s.scope = sc }
func (s *t61Screen) Busy() bool                          { return s.busy }
func (s *t61Screen) Dirty() bool                         { return s.dirty }
func (s *t61Screen) TextInputActive() bool               { return s.text }
func (s *t61Screen) Dispose()                            { s.disposed = true }
func (s *t61Screen) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func t61Key(r string) tea.KeyMsg                         { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)} }
func t61Run(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	return cmd()
}

func t61App(t *testing.T, top *t61Screen) (*App, *t61Screen) {
	t.Helper()
	home := &t61Screen{mockScreen: mockScreen{title: "Home"}}
	app := NewApp(home, session.New(session.Options{Profile: "a", Epoch: session.NextEpoch()}))
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if top != nil {
		app.Update(PushScreenMsg{Screen: top})
	}
	return app, home
}

func flashText(t *testing.T, app *App, cmd tea.Cmd) string {
	t.Helper()
	msg := t61Run(cmd)
	if inner, _, wrapped := UnwrapMsg(msg); wrapped {
		msg = inner
	}
	m, ok := msg.(FlashMsg)
	if !ok {
		t.Fatalf("expected a flash, got %T", msg)
	}
	app.Update(m)
	return m.Text
}

func TestT61SwitchEndsSessionAndDisposesEveryFrame(t *testing.T) {
	top := &t61Screen{mockScreen: mockScreen{title: "Users"}}
	app, home := t61App(t, top)
	var quiesced string
	app.SetSwitchHooks(nil, func(p string) error { quiesced = p; return nil })
	_, cmd := app.Update(SwitchProfileMsg{Profile: "b"})
	if _, ok := t61Run(cmd).(tea.QuitMsg); !ok {
		t.Fatal("a permitted switch ends the program")
	}
	if got, ok := app.SwitchRequest(); !ok || got != "b" || quiesced != "b" {
		t.Fatalf("request = %q %v quiesced=%q", got, ok, quiesced)
	}
	if !top.disposed || !home.disposed {
		t.Fatal("every frame must be disposed before the next session starts")
	}
	// A late message from the finished session must neither mount nor start anything.
	late := &t61Screen{mockScreen: mockScreen{title: "Late"}}
	app.Update(PushScreenMsg{Screen: late})
	if app.Current() != nil || late.scope != (FrameScope{}) {
		t.Fatal("late push mounted a frame after the switch")
	}
}

func TestT61SwitchRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(top *t61Screen, app *App) error
		want  string
	}{
		{"write in flight", func(top *t61Screen, _ *App) error { top.busy = true; return nil }, "write is in progress"},
		{"unsaved draft", func(top *t61Screen, _ *App) error { top.dirty = true; return nil }, "unsaved work"},
		{"guard (lease, override)", func(_ *t61Screen, app *App) error {
			app.SetSwitchHooks(func() string { return "recipe \"x\" is still running" }, nil)
			return nil
		}, "recipe"},
		{"cannot quiesce", func(_ *t61Screen, app *App) error {
			app.SetSwitchHooks(nil, func(string) error { return errors.New("2 requests did not stop") })
			return nil
		}, "did not stop"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			top := &t61Screen{mockScreen: mockScreen{title: "Users"}}
			app, home := t61App(t, top)
			_ = c.setup(top, app)
			_, cmd := app.Update(SwitchProfileMsg{Profile: "b"})
			if text := flashText(t, app, cmd); !strings.Contains(text, c.want) || !strings.Contains(text, "not switched") {
				t.Fatalf("flash = %q, want %q", text, c.want)
			}
			if _, ok := app.SwitchRequest(); ok || top.disposed || home.disposed || app.Current() != top {
				t.Fatal("a refused switch must leave the session untouched")
			}
			if app.SwitchBlocked() == "" && c.name != "cannot quiesce" {
				t.Fatal("SwitchBlocked must explain the refusal")
			}
		})
	}
}

func TestT61QuitRefusedWithDirtyDraftButCtrlCQuits(t *testing.T) {
	top := &t61Screen{mockScreen: mockScreen{title: "Edit"}, dirty: true}
	app, _ := t61App(t, top)
	_, cmd := app.Update(t61Key("q"))
	if text := flashText(t, app, cmd); !strings.Contains(text, "ctrl+c quits now") {
		t.Fatalf("flash = %q", text)
	}
	if top.disposed || app.Current() != top {
		t.Fatal("q with a draft must not quit")
	}
	top.dirty = false
	if _, ok := t61Run(func() tea.Cmd { _, c := app.Update(t61Key("q")); return c }()).(tea.QuitMsg); !ok {
		t.Fatal("q quits once the draft is gone")
	}

	top2 := &t61Screen{mockScreen: mockScreen{title: "Edit"}, dirty: true}
	app2, _ := t61App(t, top2)
	_, cmd = app2.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := t61Run(cmd).(tea.QuitMsg); !ok || !top2.disposed {
		t.Fatal("ctrl+c stays the hard quit")
	}
}

func TestT61OneEpochPerSession(t *testing.T) {
	sess := session.New(session.Options{Profile: "a", Epoch: session.NextEpoch()})
	a := NewApp(&mockScreen{title: "Home"}, sess)
	if a.epoch != sess.Epoch() {
		t.Fatalf("app epoch %d != session epoch %d", a.epoch, sess.Epoch())
	}
	again := NewApp(&mockScreen{title: "Home"}, sess)
	if again.epoch == a.epoch {
		t.Fatal("two apps must never share frame scopes")
	}
	other := NewApp(&mockScreen{title: "Home"}, session.New(session.Options{Profile: "b", Epoch: session.NextEpoch()}))
	if other.epoch == a.epoch {
		t.Fatal("sessions must not share an epoch")
	}
}

// Late results of session A that reach session B's App change nothing.
func TestT61StaleMessagesOfAnotherSessionAreDropped(t *testing.T) {
	topA := &t61Screen{mockScreen: mockScreen{title: "A list"}}
	appA, _ := t61App(t, topA)
	scopeA := topA.scope
	topB := &t61Screen{mockScreen: mockScreen{title: "B list"}}
	appB, _ := t61App(t, topB)
	if scopeA.epoch == topB.scope.epoch {
		t.Fatal("test needs distinct epochs")
	}
	// Identical frame id, different epoch: a late A result for "its" frame.
	scopeA.id = topB.scope.id
	before := appB.View()
	appB.Update(scopeA.Wrap(FlashMsg{Text: "from A"}))
	appB.Update(scopeA.Wrap(PopScreenMsg{}))
	appB.Update(orgNameMsg{name: "A Org", epoch: appA.epoch})
	appB.Update(ClearFlashMsg{ID: appB.flashID, Epoch: appA.epoch})
	if appB.Current() != topB || appB.header.OrgName != "" || appB.View() != before || strings.Contains(appB.View(), "from A") {
		t.Fatal("a late message from session A changed session B")
	}
	// B's own results still land.
	appB.Update(orgNameMsg{name: "B Org", epoch: appB.epoch})
	if appB.header.OrgName != "B Org" {
		t.Fatal("own org name dropped")
	}
	// A flash scheduled by A must not clear B's flash.
	_, cmd := appB.Update(FlashMsg{Text: "B flash"})
	if cmd == nil {
		t.Fatal("flash schedules its clear")
	}
	appB.Update(ClearFlashMsg{ID: appB.flashID, Epoch: appA.epoch})
	if appB.statusBar.Flash != "B flash" {
		t.Fatal("A's timer cleared B's flash")
	}
}

func TestT61StartFlashShownOnInit(t *testing.T) {
	app, _ := t61App(t, nil)
	app.FlashOnStart("Switched to profile b")
	cmd := app.Init()
	found := false
	if f, ok := t61Run(cmd).(FlashMsg); ok && f.Text == "Switched to profile b" {
		found = true
		app.Update(f)
	}
	if !found || !strings.Contains(app.View(), "Switched to profile b") {
		t.Fatal("start flash not shown")
	}
}
