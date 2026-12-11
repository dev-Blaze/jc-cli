package tui

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// t62Screen records the pointer events it receives.
type t62Screen struct {
	title               string
	text, confirm, busy bool
	mouse               []tea.MouseMsg
	draft               string
	keysSeen            []string
}

func (s *t62Screen) Title() string { return s.title }
func (s *t62Screen) Init() tea.Cmd { return nil }
func (s *t62Screen) View() string  { return "body " + s.draft }
func (s *t62Screen) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	switch m := m.(type) {
	case tea.MouseMsg:
		s.mouse = append(s.mouse, m)
	case tea.KeyMsg:
		s.keysSeen = append(s.keysSeen, m.String())
		if s.text && len(m.Runes) > 0 {
			s.draft += string(m.Runes)
		}
	}
	return s, nil
}
func (s *t62Screen) TextInputActive() bool { return s.text }
func (s *t62Screen) Confirming() bool      { return s.confirm }
func (s *t62Screen) Busy() bool            { return s.busy }

type t62Sent struct{ msgs []tea.Msg }

func (s *t62Sent) send(m tea.Msg) { s.msgs = append(s.msgs, m) }

func t62App(t *testing.T, scr Screen, o TerminalOptions) (*App, *Terminal, *t62Sent) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("JC_TUI_ASCII", "") // the expected titles use the Unicode separator
	sent := &t62Sent{}
	a := NewApp(scr, session.New(session.Options{Profile: "prod"}))
	o.Send, o.Go = sent.send, func(f func()) { f() }
	tm := a.InstallTerminal(o)
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return a, tm, sent
}

func press(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
}

func TestTerminalTitleInjectionStripped(t *testing.T) {
	for _, evil := range []string{
		"a\x1b]0;pwned\x07b", "a\x07b", "a\x1b\\b", "a\nb\rc", "a\u009d0;x\u009cb", "\u202eabc", "a\x1b[2Jb",
	} {
		title := WindowTitle("prof\x1b]2;x\x07", evil)
		for _, r := range title {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '\u202e' {
				t.Fatalf("title %q has control %q (input %q)", title, r, evil)
			}
		}
		if !strings.HasPrefix(title, "jc") {
			t.Fatalf("title %q", title)
		}
	}
	// Cells, not bytes: wide text is cut and keeps the profile visible.
	long := strings.Repeat("界", 100)
	if got := WindowTitle("prod", long); !strings.Contains(got, "prod") || len([]rune(got)) > 90 {
		t.Fatalf("not bounded: %q", got)
	}
	if got := WindowTitle("", "  "); got != "jc" {
		t.Fatalf("empty parts: %q", got)
	}
}

func TestTerminalTitleAsciiAndPlain(t *testing.T) {
	t.Setenv("JC_TUI_ASCII", "")
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	if got := WindowTitle("prod", "Users"); got != "jc - prod - Users" {
		t.Fatalf("plain title %q", got)
	}
	style.SetPlain(false)
	if got := WindowTitle("prod", "Users"); got != "jc · prod · Users" {
		t.Fatalf("title %q", got)
	}
}

func TestTerminalTitleFollowsNavigationAndFilter(t *testing.T) {
	home := &t62Screen{title: "Home"}
	a, tm, sent := t62App(t, home, TerminalOptions{})
	// The first message sets the title: the App has no start hook.
	if got := tm.Filter(a, tea.WindowSizeMsg{}); got == nil || len(sent.msgs) != 1 || sent.msgs[0] != tea.SetWindowTitle("jc · prod · Home")() {
		t.Fatalf("first title: %v", sent.msgs)
	}
	tm.Filter(a, tea.KeyMsg{}) // unchanged: nothing more
	if len(sent.msgs) != 1 {
		t.Fatalf("duplicate title: %v", sent.msgs)
	}
	a.Update(PushScreenMsg{Screen: &t62Screen{title: "Users\x1b]0;x\x07"}})
	if len(sent.msgs) != 2 || sent.msgs[1] != tea.SetWindowTitle("jc · prod · Users")() {
		t.Fatalf("push: %v", sent.msgs)
	}
	a.Update(PopScreenMsg{})
	if len(sent.msgs) != 3 || sent.msgs[2] != tea.SetWindowTitle("jc · prod · Home")() {
		t.Fatalf("pop: %v", sent.msgs)
	}
	a.Update(ReplaceScreenMsg{Screen: &t62Screen{title: "Devices"}})
	if sent.msgs[len(sent.msgs)-1] != tea.SetWindowTitle("jc · prod · Devices")() {
		t.Fatalf("replace: %v", sent.msgs)
	}
	// Another App's messages are not ours.
	other := NewApp(&t62Screen{title: "x"})
	n := len(sent.msgs)
	tm.Filter(other, tea.ResumeMsg{})
	if len(sent.msgs) != n {
		t.Fatal("filtered a foreign model")
	}
	// No sender (program not wired): no panic, nothing sent.
	b, tb, _ := t62App(t, &t62Screen{title: "Home"}, TerminalOptions{})
	tb.opts.Send = nil
	b.Update(PushScreenMsg{Screen: &t62Screen{title: "Users"}})
}

func TestTerminalMouseTranslation(t *testing.T) {
	m := func(btn tea.MouseButton, act tea.MouseAction, x, y int) tea.MouseMsg {
		return tea.MouseMsg{X: x, Y: y, Button: btn, Action: act}
	}
	const hdr, body = 2, 10
	inert := inertMouse
	for _, c := range []struct {
		name string
		in   tea.MouseMsg
		want tea.MouseMsg
	}{
		{"click in body", m(tea.MouseButtonLeft, tea.MouseActionPress, 5, 5), m(tea.MouseButtonLeft, tea.MouseActionPress, 5, 3)},
		{"wheel in body", m(tea.MouseButtonWheelDown, tea.MouseActionPress, 0, 2), m(tea.MouseButtonWheelDown, tea.MouseActionPress, 0, 0)},
		{"header", m(tea.MouseButtonLeft, tea.MouseActionPress, 5, 1), inert},
		{"footer", m(tea.MouseButtonLeft, tea.MouseActionPress, 5, hdr+body), inert},
		{"release", m(tea.MouseButtonLeft, tea.MouseActionRelease, 5, 5), inert},
		{"drag", m(tea.MouseButtonLeft, tea.MouseActionMotion, 5, 5), inert},
		{"right button", m(tea.MouseButtonRight, tea.MouseActionPress, 5, 5), inert},
		{"negative x", m(tea.MouseButtonLeft, tea.MouseActionPress, -1, 5), inert},
	} {
		if got := TranslateMouse(c.in, hdr, body); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestTerminalMouseReachesScreenInBodyCoordinates(t *testing.T) {
	scr := &t62Screen{title: "Users"}
	a, _, _ := t62App(t, scr, TerminalOptions{Mouse: true})
	hdr := renderedHeight(a.headerView())
	a.Update(press(7, hdr+3))
	if len(scr.mouse) != 1 || scr.mouse[0].X != 7 || scr.mouse[0].Y != 3 {
		t.Fatalf("got %+v", scr.mouse)
	}
	a.Update(press(7, 0))  // header
	a.Update(press(7, 23)) // footer
	for _, m := range scr.mouse[1:] {
		if m != inertMouse {
			t.Fatalf("chrome click reached the screen: %+v", m)
		}
	}
}

func TestTerminalMouseOffIsInert(t *testing.T) {
	scr := &t62Screen{title: "Users"}
	a, _, _ := t62App(t, scr, TerminalOptions{Mouse: false})
	a.Update(press(7, renderedHeight(a.headerView())+3))
	a.Update(tea.MouseMsg{X: 1, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	for _, m := range scr.mouse {
		if m != inertMouse {
			t.Fatalf("mouse off but the screen saw %+v", m)
		}
	}
}

func TestTerminalMouseModalOwnsHits(t *testing.T) {
	for _, c := range []struct {
		name string
		scr  *t62Screen
	}{{"text input", &t62Screen{title: "Form", text: true}}, {"confirm", &t62Screen{title: "Del", confirm: true}}} {
		a, _, _ := t62App(t, c.scr, TerminalOptions{Mouse: true})
		a.Update(press(7, renderedHeight(a.headerView())+3))
		for _, m := range c.scr.mouse {
			if m != inertMouse {
				t.Fatalf("%s: click reached the screen: %+v", c.name, m)
			}
		}
	}
	// An open overlay swallows the pointer entirely (the shell's own rule).
	scr := &t62Screen{title: "Users"}
	a, _, _ := t62App(t, scr, TerminalOptions{Mouse: true})
	a.Update(OpenOverlayMsg{Overlay: &t62Screen{title: "o"}})
	if !a.OverlayOpen() {
		t.Fatal("overlay did not open")
	}
	a.Update(press(7, renderedHeight(a.headerView())+3))
	if len(scr.mouse) != 0 {
		t.Fatalf("overlay did not own the click: %+v", scr.mouse)
	}
	// Help is a frame of its own: the screen beneath hears nothing.
	a, _, _ = t62App(t, scr, TerminalOptions{Mouse: true})
	a.Update(helpPushMsg{screen: &appHelpScreen{}})
	a.Update(press(7, renderedHeight(a.headerView())+3))
	if len(scr.mouse) != 0 {
		t.Fatalf("help frame leaked a click: %+v", scr.mouse)
	}
}

func TestTerminalSuspendKey(t *testing.T) {
	ctrlZ := tea.KeyMsg{Type: tea.KeyCtrlZ}
	run := func(a *App) tea.Msg {
		_, cmd := a.Update(ctrlZ)
		if cmd == nil {
			return nil
		}
		return cmd()
	}
	// Browse and text input (a draft in progress) both suspend.
	for _, text := range []bool{false, true} {
		a, _, _ := t62App(t, &t62Screen{title: "X", text: text}, TerminalOptions{Suspend: true})
		if _, ok := run(a).(tea.SuspendMsg); !ok {
			t.Fatalf("text=%v: ctrl+z did not suspend", text)
		}
	}
	// A write in flight refuses: the process would stop mid-request.
	a, _, _ := t62App(t, &t62Screen{title: "X", busy: true}, TerminalOptions{Suspend: true})
	if _, ok := run(a).(tea.SuspendMsg); ok {
		t.Fatal("suspended with a write in flight")
	}
	// Unsupported: not installed, not advertised, and the key reaches the screen.
	scr := &t62Screen{title: "X"}
	a, _, _ = t62App(t, scr, TerminalOptions{Suspend: false})
	if _, ok := run(a).(tea.SuspendMsg); ok || strings.Contains(a.helpText(), "ctrl+z") {
		t.Fatal("unsupported platform advertised or handled suspend")
	}
	// Supported: advertised, listed in help.
	a, _, _ = t62App(t, &t62Screen{title: "X"}, TerminalOptions{Suspend: true})
	if !strings.Contains(a.helpText(), "ctrl+z:suspend") {
		t.Fatalf("hint missing: %q", a.helpText())
	}
}

func TestTerminalResumeRestoresAndKeepsDraft(t *testing.T) {
	scr := &t62Screen{title: "Form", text: true}
	a, tm, _ := t62App(t, scr, TerminalOptions{Suspend: true, Mouse: true})
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("draft")})
	before := a.View()
	a.Update(tea.KeyMsg{Type: tea.KeyCtrlZ})
	out := tm.Filter(a, tea.ResumeMsg{})
	batch, ok := out.(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("resume => %#v", out)
	}
	if batch[0]() != tea.SetWindowTitle("jc · prod · Form")() {
		t.Fatalf("title not restored: %v", batch[0]())
	}
	if batch[1]() != tea.EnableMouseCellMotion() {
		t.Fatalf("mouse not re-enabled: %v", batch[1]())
	}
	if scr.draft != "draft" || a.View() != before || a.nav.Current() != Screen(scr) {
		t.Fatal("draft or view changed across suspend/resume")
	}
	// Mouse off: the mouse is not turned on by a resume.
	b, tb, _ := t62App(t, &t62Screen{title: "Form"}, TerminalOptions{Suspend: true})
	if got := tb.Filter(b, tea.ResumeMsg{}).(tea.BatchMsg); len(got) != 1 {
		t.Fatalf("mouse re-enabled although off: %d cmds", len(got))
	}
}
