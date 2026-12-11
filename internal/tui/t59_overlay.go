package tui

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Overlay is a modal drawn over the current screen, inside the body area. It is
// not a navigation frame: the screen beneath keeps its state, never sees a key
// or a size change meant for the overlay, and is exactly as it was when the
// overlay closes.
//
// The App sends the overlay a tea.WindowSizeMsg with the body bounds (what
// BodyBounds leaves) on open and on every resize; View returns the box to draw
// (frame included), which the App centres, so size the contents with ModalBounds.
// While an overlay is open it receives every key except ctrl+c, and its
// Bindings (if it implements BindingProvider) are the only hints in the footer.
// An optional Dispose() is called when it closes.
//
// T-6.x hook: a profile switcher or any other modal opens by returning
// OpenOverlayMsg{Overlay: o} from a key handler installed with InstallGlobal
// (Enabled: app.BrowseMode, so it is literal in text input and a confirm), and
// closes itself by returning CloseOverlayMsg{Then: cmd}. Then runs after the
// overlay is gone, on the current screen, so navigation (push a screen, open
// another overlay) goes there. Messages an overlay's commands return reach it
// only while it is the open overlay; a closed one's late results are dropped.
// Terminal integration (window title, suspend) observes the shell through
// ObserveNavigation without importing any screen package.
type Overlay interface{ tea.Model }

// OpenOverlayMsg opens Overlay if the shell is in a browse mode (no text input,
// confirm or help). Any open overlay is replaced.
type OpenOverlayMsg struct{ Overlay Overlay }

// CloseOverlayMsg closes the open overlay and then runs Then (may be nil).
type CloseOverlayMsg struct{ Then tea.Cmd }

// NavKind says what changed in a NavEvent.
type NavKind int

const (
	NavPush NavKind = iota
	NavReplace
	NavPop
	NavOverlayOpen
	NavOverlayClose
)

// NavEvent reports a shell navigation change. Screen is the screen now on top
// (for push, replace and pop) or beneath the overlay; Overlay is set for the two
// overlay kinds. Session is the App's session, nil when it has none.
type NavEvent struct {
	Kind    NavKind
	Screen  Screen
	Overlay Overlay
	Session *session.Session
}

// ObserveNavigation registers fn for every navigation event. It runs on the
// update goroutine and must not block. Register before the program runs.
func (a *App) ObserveNavigation(fn func(NavEvent)) { a.observers = append(a.observers, fn) }

// OverlayOpen reports whether an overlay is open.
func (a *App) OverlayOpen() bool { return a.overlay != nil }

func (a *App) notify(kind NavKind, o Overlay) {
	if len(a.observers) == 0 {
		return
	}
	e := NavEvent{Kind: kind, Screen: a.nav.Current(), Overlay: o, Session: a.session}
	for _, fn := range a.observers {
		fn(e)
	}
}

func (a *App) openOverlay(o Overlay) tea.Cmd {
	if o == nil || !a.browsing() || a.nav.frames[a.nav.Depth()-1].help {
		return nil
	}
	a.closeOverlay()
	if s, ok := o.(session.Consumer); ok {
		s.SetSession(a.session)
	}
	a.nextID++
	a.overlayScope = FrameScope{epoch: a.epoch, id: a.nextID}
	a.overlay = o
	a.notify(NavOverlayOpen, o)
	return tea.Batch(a.sizeOverlay(), scopeCmd(a.overlayScope, o.Init()))
}

func (a *App) closeOverlay() {
	o := a.overlay
	if o == nil {
		return
	}
	a.overlay, a.overlayScope = nil, FrameScope{}
	if d, ok := o.(frameDisposer); ok {
		d.Dispose()
	}
	a.notify(NavOverlayClose, o)
}

func (a *App) sizeOverlay() tea.Cmd {
	if a.overlay == nil || !a.sized {
		return nil
	}
	b := BodyBounds(a.width, a.height, a.headerView(), a.footerView())
	return a.updateOverlay(tea.WindowSizeMsg{Width: b.Width, Height: b.Height}, false)
}

func (a *App) updateOverlay(msg tea.Msg, intent bool) tea.Cmd {
	updated, cmd := a.overlay.Update(msg)
	if o, ok := updated.(Overlay); ok {
		a.overlay = o
	}
	return scopeUpdateIntentCmd(a.overlayScope, cmd, intent)
}

// overlayMsg handles a message routed from the open overlay's own commands.
func (a *App) overlayMsg(msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case CloseOverlayMsg:
		a.closeOverlay()
		return m.Then
	case FlashMsg:
		return a.update(m, FrameScope{})
	}
	return a.updateOverlay(msg, false)
}

// drawOverlay centres the overlay's box over body (already clamped to b).
func (a *App) drawOverlay(body string, b Bounds) string {
	box := strings.TrimRight(a.overlay.View(), "\n")
	if box == "" {
		return body
	}
	boxLines := strings.Split(box, "\n")
	lines := []string{}
	if body != "" {
		lines = strings.Split(body, "\n")
	}
	h, w := b.Height, b.Width
	if !a.sized || h <= 0 {
		h = max(len(lines), len(boxLines))
	}
	if !a.sized || w <= 0 {
		w = lipgloss.Width(body)
		for _, l := range boxLines {
			w = max(w, lipgloss.Width(l))
		}
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	if len(boxLines) > h {
		boxLines = boxLines[:h]
	}
	bw := 0
	for i := range boxLines {
		boxLines[i] = ansi.Truncate(boxLines[i], w, "")
		bw = max(bw, lipgloss.Width(boxLines[i]))
	}
	top, left := (h-len(boxLines))/2, (w-bw)/2
	for i, bl := range boxLines {
		base := lines[top+i]
		pad := func(s string, n int) string { return s + strings.Repeat(" ", max(0, n-lipgloss.Width(s))) }
		lines[top+i] = pad(ansi.Truncate(base, left, ""), left) + resetIfStyled(pad(bl, bw)) + ansi.TruncateLeft(base, left+bw, "")
	}
	return strings.Join(lines, "\n")
}

func resetIfStyled(s string) string {
	if strings.Contains(s, "\x1b") {
		return "\x1b[0m" + s + "\x1b[0m"
	}
	return s
}

// Current is the screen on top of the stack (beneath any overlay), nil if none.
func (a *App) Current() Screen { return a.nav.Current() }
