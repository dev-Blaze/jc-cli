package tui

import (
	"runtime"
	"strings"
	"sync"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/safetext"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// MouseWheelStep is how many rows one wheel notch moves a list.
const MouseWheelStep = 3

// Longest title segments, in cells. Terminals truncate long titles themselves;
// this keeps the profile and the screen both visible.
const (
	titleProfileCells = 24
	titleScreenCells  = 48
)

// SuspendSupported reports whether ctrl+z can stop the process: Bubble Tea
// ignores SuspendMsg on Windows, so nothing is installed or advertised there.
func SuspendSupported() bool { return runtime.GOOS != "windows" }

// WindowTitle is "jc · profile · screen". Both parts are untrusted terminal
// text (a profile or an object name): control sequences, bidi and newlines are
// removed so nothing can end the OSC title early (BEL, ST) or start another
// sequence, and each part is cut by cells. ASCII and plain mode use " - ".
func WindowTitle(profile, screen string) string {
	sep := " · "
	if style.Glyphs().Filled == "#" {
		sep = " - "
	}
	parts := []string{"jc"}
	for _, p := range []struct {
		text  string
		cells int
	}{{profile, titleProfileCells}, {screen, titleScreenCells}} {
		clean := strings.Join(strings.Fields(safetext.Text(p.text)), " ")
		if clean != "" {
			parts = append(parts, ansi.Truncate(clean, p.cells, style.Glyphs().Ellipsis))
		}
	}
	return strings.Join(parts, sep)
}

// inertMouse is what a pointer event the shell refuses to deliver becomes:
// off-screen motion, which no screen acts on.
var inertMouse = tea.MouseMsg{X: -1, Y: -1, Action: tea.MouseActionMotion, Button: tea.MouseButtonNone}

// TranslateMouse maps a terminal-absolute event to body-local coordinates (the
// frame a screen renders into) given the rendered header height and the body
// height. Only a left press and the wheel pass; releases, motion, other
// buttons and anything on the header or footer become inert. Pure.
func TranslateMouse(m tea.MouseMsg, headerH, bodyH int) tea.MouseMsg {
	if m.Action != tea.MouseActionPress {
		return inertMouse
	}
	switch m.Button {
	case tea.MouseButtonLeft, tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
	default:
		return inertMouse
	}
	m.Y -= headerH
	if m.X < 0 || m.Y < 0 || m.Y >= bodyH {
		return inertMouse
	}
	return m
}

// TerminalOptions configures InstallTerminal.
type TerminalOptions struct {
	// Mouse lets wheel and left-press reach the current screen. Off, every
	// pointer event is inert (the terminal normally is not even sending them).
	Mouse bool
	// Suspend installs ctrl+z; set it from SuspendSupported.
	Suspend bool
	// Send posts a message to the running program from outside its update
	// loop; nil disables the title. It is called on its own goroutine.
	Send func(tea.Msg)
	// Go runs f off the update loop. Nil means `go f()`; tests run it inline.
	Go func(f func())
}

// Terminal adapts the shell to the terminal: window title, ctrl+z, resume and
// pointer coordinates. It adds no screen or command and holds no session data.
type Terminal struct {
	app  *App
	opts TerminalOptions
	mu   sync.Mutex
	want string // latest title; goroutines send this, not a captured value, so a late one cannot undo a newer title
}

// InstallTerminal wires the adapters. Call it once per App, before the program
// runs and before the first update, then pass t.Filter to tea.WithFilter.
func (a *App) InstallTerminal(o TerminalOptions) *Terminal {
	if o.Go == nil {
		o.Go = func(f func()) { go f() }
	}
	t := &Terminal{app: a, opts: o}
	a.MouseTranslate = t.translate
	a.ObserveNavigation(func(NavEvent) { t.syncTitle() })
	if o.Suspend {
		a.InstallGlobal(binding.Binding{
			Key:      key.NewBinding(key.WithKeys("ctrl+z"), key.WithHelp("ctrl+z", "suspend")),
			Group:    "Global",
			Priority: -10, // last in the footer, where truncation drops it first
			Handler: func() tea.Cmd {
				// The process stops, not just the screen: a write's answer would be lost.
				if a.writing(a.nav.frames) {
					return flashCmdMsg("Write in progress, cannot suspend until it finishes")
				}
				return tea.Suspend
			},
		})
	}
	return t
}

// Title is the window title for the current screen and session.
func (t *Terminal) Title() string {
	profile, screen := "", ""
	if s := t.app.session; s != nil {
		profile = s.Profile()
	}
	if c := t.app.nav.Current(); c != nil {
		screen = c.Title()
	}
	return WindowTitle(profile, screen)
}

// syncTitle sends the title when it changed. Navigation observers cannot return
// a command, so the send happens off the update loop.
func (t *Terminal) syncTitle() {
	title := t.Title()
	t.mu.Lock()
	if title == t.want {
		t.mu.Unlock()
		return
	}
	t.want = title
	t.mu.Unlock()
	if t.opts.Send == nil {
		return
	}
	t.opts.Go(func() {
		t.mu.Lock()
		latest := t.want
		t.mu.Unlock()
		t.opts.Send(tea.SetWindowTitle(latest)())
	})
}

// Filter is for tea.WithFilter. It sets the title on the first message (the
// App has no start hook), follows profile changes, and on ResumeMsg re-applies
// what the suspend released: Bubble Tea turns the mouse off and the shell may
// have changed the title. The screen stack is untouched, so drafts survive.
func (t *Terminal) Filter(m tea.Model, msg tea.Msg) tea.Msg {
	if a, ok := m.(*App); !ok || a != t.app {
		return msg
	}
	if _, ok := msg.(tea.ResumeMsg); ok {
		title := t.Title()
		t.mu.Lock()
		t.want = title
		t.mu.Unlock()
		cmds := tea.BatchMsg{tea.SetWindowTitle(title)}
		if t.opts.Mouse {
			cmds = append(cmds, tea.EnableMouseCellMotion)
		}
		return cmds
	}
	t.syncTitle()
	return msg
}

// translate is App.MouseTranslate: body-local coordinates, or an inert event
// when the shell, not a screen, owns the pointer.
func (t *Terminal) translate(m tea.MouseMsg) tea.MouseMsg {
	a := t.app
	// A modal owns its own hits; so do text fields, confirmations and help.
	if !t.opts.Mouse || !a.sized || !a.browsing() || (a.nav.Depth() > 0 && a.nav.frames[a.nav.Depth()-1].help) {
		return inertMouse
	}
	header := a.headerView()
	body := BodyBounds(a.width, a.height, header, a.footerView())
	return TranslateMouse(m, renderedHeight(header), body.Height)
}
