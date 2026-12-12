package tui

import (
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// ConfirmingScreen is implemented by screens that are showing a confirmation,
// plan or format prompt. While it reports true the shell shows only static
// hints, so live status and toasts never cover the prompt.
type ConfirmingScreen interface{ Confirming() bool }

// BusyScreen reports work in progress to the shell chrome.
type BusyScreen interface{ Busy() bool }

func confirming(s Screen) bool {
	c, ok := s.(ConfirmingScreen)
	return ok && c.Confirming()
}

// App is the top-level Bubbletea model.
type App struct {
	nav            NavStack
	epoch, nextID  uint64
	pending        map[FrameScope][]tea.Msg
	statusBar      component.StatusBar
	header         component.Header
	orgLookup      bool
	sized          bool
	session        *session.Session
	flashID        uint64
	width, height  int
	quitting       bool
	globals        []binding.Binding
	overlay        Overlay
	overlayScope   FrameScope
	observers      []func(NavEvent)
	MouseTranslate func(tea.MouseMsg) tea.MouseMsg
	switchGuard    func() string
	switchQuiesce  func(profile string) error
	switchTo       string
	startFlash     string
}

func NewApp(homeScreen Screen, sessions ...*session.Session) *App {
	a := &App{pending: make(map[FrameScope][]tea.Msg)}
	if len(sessions) > 0 {
		a.session = sessions[0]
	}
	a.epoch = appEpoch(a.session)
	a.mount(homeScreen)
	a.installDefaults()
	return a
}

var claimedEpochs sync.Map

// appEpoch is the session's epoch, so frames, flashes, timers and the org
// lookup of one session share one number. An epoch an App already owns is not
// handed out twice: two Apps never share frame scopes.
func appEpoch(s *session.Session) uint64 {
	if s != nil && s.Epoch() != 0 {
		if _, taken := claimedEpochs.LoadOrStore(s.Epoch(), true); !taken {
			return s.Epoch()
		}
	}
	return session.NextEpoch()
}

func (a *App) mount(s Screen) {
	AttachSession(s, a.session)
	a.nextID++
	scope := FrameScope{epoch: a.epoch, id: a.nextID}
	a.nav.frames = append(a.nav.frames, navFrame{screen: s, scope: scope})
	if m, ok := s.(frameMounter); ok {
		m.Mount(scope)
	}
}
func (a *App) currentScope() FrameScope {
	if len(a.nav.frames) == 0 {
		return FrameScope{}
	}
	return a.nav.frames[len(a.nav.frames)-1].scope
}
func (a *App) index(scope FrameScope) int {
	for i, frame := range a.nav.frames {
		if frame.scope == scope {
			return i
		}
	}
	return -1
}
func (a *App) updateFrame(i int, msg tea.Msg) tea.Cmd {
	updated, cmd := a.nav.frames[i].screen.Update(msg)
	a.nav.frames[i].screen = updated.(Screen)
	_, intent := msg.(tea.KeyMsg)
	return scopeUpdateIntentCmd(a.nav.frames[i].scope, cmd, intent)
}
func (a *App) sizeCurrent() tea.Cmd {
	if a.nav.Depth() == 0 {
		return nil
	}
	if !a.sized {
		return nil
	}
	b := BodyBounds(a.width, a.height, a.headerView(), a.footerView())
	return tea.Batch(a.updateFrame(a.nav.Depth()-1, tea.WindowSizeMsg{Width: b.Width, Height: b.Height}), a.sizeOverlay())
}
func (a *App) unmount() {
	s := a.nav.Current()
	scope := a.currentScope()
	if d, ok := s.(frameDisposer); ok {
		d.Dispose()
	}
	delete(a.pending, scope)
	a.nav.Pop()
}
func (a *App) disposeAll() {
	for i := len(a.nav.frames) - 1; i >= 0; i-- {
		if d, ok := a.nav.frames[i].screen.(frameDisposer); ok {
			d.Dispose()
		}
	}
	a.nav.frames = nil
	clear(a.pending)
}
func (a *App) Init() tea.Cmd {
	var init, lookup, flash tea.Cmd
	if a.startFlash != "" {
		text := a.startFlash
		flash = func() tea.Msg { return FlashMsg{Text: text, Severity: component.Info} }
	}
	if s := a.nav.Current(); s != nil {
		init = scopeCmd(a.currentScope(), s.Init())
	}
	if !a.orgLookup {
		a.orgLookup = true
		lookup = lookupOrgName(a.session, a.epoch)
	}
	return tea.Batch(init, lookup, flash)
}
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return a, a.update(msg, FrameScope{})
}
func (a *App) update(msg tea.Msg, origin FrameScope) tea.Cmd {
	if a.quitting {
		// Quit or a profile switch already disposed every frame; a queued message
		// must not mount a screen or start work on a session that is ending.
		return nil
	}
	if m, ok := msg.(groupMsg); ok {
		g := m.group
		g.remaining--
		if batch, ok := m.msg.(tea.BatchMsg); ok {
			g.remaining += len(batch)
			cmds := make([]tea.Cmd, 0, len(batch))
			for _, cmd := range batch {
				cmds = append(cmds, groupCmd(g, m.scope, cmd))
			}
			return tea.Batch(cmds...)
		}
		// Sibling completion notifications survive a transition from this group.
		if a.index(m.scope) < 0 && g.transitioned {
			switch m.msg.(type) {
			case FlashMsg, RefreshListMsg:
				return a.update(m.msg, FrameScope{})
			}
		}
		before := a.index(m.scope)
		result := scopeResult(m.scope, m.msg)
		if routed, ok := result.(routedMsg); ok {
			routed.intent = g.intent
			cmd := a.update(routed, FrameScope{})
			if before >= 0 && a.index(m.scope) < 0 {
				g.transitioned = true
			}
			return cmd
		}
		if result != nil {
			return func() tea.Msg { return result }
		}
		return nil
	}
	intent := false
	if m, ok := msg.(routedMsg); ok {
		origin = m.scope
		msg = m.msg
		intent = m.intent
		if a.overlay != nil && origin == a.overlayScope {
			return a.overlayMsg(msg)
		}
		if a.index(origin) < 0 {
			return nil
		}
		if m.intent && origin != a.currentScope() {
			switch msg.(type) {
			case PushScreenMsg, PopScreenMsg, ReplaceScreenMsg, FlashMsg, helpPushMsg, homeMsg:
				return nil
			}
		}
	}
	// A key-driven pop or replace (esc, any InstallGlobal) obeys the same guard
	// as q, ctrl+o and H: it must not discard a write's result.
	switch msg.(type) {
	case PopScreenMsg, ReplaceScreenMsg:
		if intent && a.nav.Depth() > 0 && a.writing(a.nav.frames[a.nav.Depth()-1:]) {
			return a.refuseLeave(false)
		}
	}
	if origin.id != 0 {
		switch msg.(type) {
		case PushScreenMsg, PopScreenMsg, ReplaceScreenMsg, FlashMsg, ScopedEngineMsg:
			if origin != a.currentScope() {
				a.pending[origin] = append(a.pending[origin], msg)
				return nil
			}
		}
	}
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if a.sized && a.width == m.Width && a.height == m.Height {
			return nil
		}
		a.sized = true
		a.width, a.height = m.Width, m.Height
		return a.sizeCurrent()
	case SwitchProfileMsg:
		return a.switchProfile(m.Profile)
	case orgNameMsg:
		if m.epoch != 0 && m.epoch != a.epoch {
			return nil
		}
		a.header.OrgName = m.name
		return nil
	case tea.KeyMsg:
		return a.routeKey(m)
	case OpenOverlayMsg:
		if origin.id != 0 && origin != a.currentScope() {
			return nil
		}
		return a.openOverlay(m.Overlay)
	case CloseOverlayMsg:
		a.closeOverlay()
		return m.Then
	case tea.MouseMsg:
		if a.overlay != nil {
			return nil // the overlay owns the pointer; there is nothing to click in it yet
		}
		if a.MouseTranslate != nil {
			msg = a.MouseTranslate(m)
		}
	case helpPushMsg:
		cmd := a.update(PushScreenMsg{Screen: m.screen}, origin)
		a.nav.frames[a.nav.Depth()-1].help = true
		return cmd
	case homeMsg:
		if cmd := a.refuseLeave(false); cmd != nil {
			return cmd
		}
		a.closeOverlay()
		if a.nav.Depth() > 1 {
			cmd := a.update(PopScreenMsg{}, origin)
			if a.nav.Depth() > 1 {
				return tea.Sequence(cmd, func() tea.Msg { return homeMsg{} })
			}
			return cmd
		}
		return nil
	case PushScreenMsg:
		// F2 and the palette both push a Dashboard; never stack one on itself.
		if current, next := reflect.TypeOf(a.nav.Current()), reflect.TypeOf(m.Screen); current != nil && current == next && current.Kind() == reflect.Ptr && current.Elem().Name() == "DashboardScreen" {
			return nil
		}
		a.closeOverlay()
		var cover tea.Cmd
		if c, ok := a.nav.Current().(frameCoverer); ok {
			cover = scopeCmd(a.currentScope(), c.Cover())
		}
		a.mount(m.Screen)
		a.notify(NavPush, nil)
		size := a.sizeCurrent()
		init := scopeCmd(a.currentScope(), a.nav.Current().Init())
		return tea.Batch(cover, size, init)
	case PopScreenMsg:
		if a.nav.Depth() <= 1 {
			a.quitting = true
			a.disposeAll()
			return tea.Quit
		}
		a.closeOverlay()
		a.unmount()
		a.notify(NavPop, nil)
		var reveal tea.Cmd
		if r, ok := a.nav.Current().(frameRevealer); ok {
			reveal = scopeCmd(a.currentScope(), r.Reveal())
		}
		scope := a.currentScope()
		pending := a.pending[scope]
		delete(a.pending, scope)
		cmds := []tea.Cmd{a.sizeCurrent(), reveal}
		for _, p := range pending {
			p := p
			cmds = append(cmds, func() tea.Msg { return scope.Wrap(p) })
		}
		return tea.Sequence(cmds...)
	case ReplaceScreenMsg:
		s := a.nav.Current()
		old := a.currentScope()
		if d, ok := s.(frameDisposer); ok {
			d.Dispose()
		}
		delete(a.pending, old)
		a.closeOverlay()
		a.nav.frames = a.nav.frames[:a.nav.Depth()-1]
		a.mount(m.Screen)
		a.notify(NavReplace, nil)
		size := a.sizeCurrent()
		init := scopeCmd(a.currentScope(), a.nav.Current().Init())
		return tea.Batch(size, init)
	case ScopedEngineMsg:
		if m.Command == nil {
			return nil
		}
		return m.Command(origin)
	case FlashMsg:
		a.flashID++
		id := a.flashID
		a.statusBar.Flash = m.Text
		a.statusBar.Severity = m.Severity
		epoch := a.epoch
		return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return ClearFlashMsg{ID: id, Epoch: epoch} })
	case ClearFlashMsg:
		if m.ID == a.flashID && (m.Epoch == 0 || m.Epoch == a.epoch) {
			a.statusBar.Flash = ""
		}
		return nil
	case RefreshListMsg:
		var cmds []tea.Cmd
		for i := range a.nav.frames {
			cmds = append(cmds, a.updateFrame(i, m))
		}
		return tea.Batch(cmds...)
	}
	i := a.nav.Depth() - 1
	if origin.id != 0 {
		i = a.index(origin)
	}
	if i >= 0 {
		return a.updateFrame(i, msg)
	}
	return nil
}

func (a *App) View() string {
	if a.quitting {
		return ""
	}

	screen := a.nav.Current()
	if screen == nil {
		return ""
	}

	header, footer := a.headerView(), a.footerView()
	parts := make([]string, 0, 3)
	if header != "" {
		parts = append(parts, header)
	}
	content := strings.TrimRight(screen.View(), "\n")
	var b Bounds
	if a.sized && a.height > 0 {
		b = BodyBounds(a.width, a.height, header, footer)
	}
	if content != "" {
		if a.sized && a.height > 0 {
			lines := strings.Split(content, "\n")
			if len(lines) > b.Height {
				lines = lines[:b.Height]
			}
			for i := range lines {
				lines[i] = ansi.Truncate(lines[i], b.Width, "")
			}
			content = strings.Join(lines, "\n")
		}
	}
	if a.overlay != nil {
		// The overlay covers the body only; header and footer stay put.
		content = a.drawOverlay(content, b)
	}
	if content != "" {
		parts = append(parts, content)
	}
	if footer != "" {
		parts = append(parts, footer)
	}
	out := strings.Join(parts, "\n")
	if style.ASCII() {
		out = style.FoldASCII(out) // one cell for one cell: the fit above still holds
	}
	return out
}

func (a *App) headerView() string {
	h := a.header
	h.Width = a.width
	h.Breadcrumbs = a.nav.Breadcrumbs()
	if a.session != nil {
		h.Profile, h.OrgID, h.Region, h.Role = a.session.Profile(), a.session.OrgID(), a.session.Hosts().Region, a.session.Role()
	}
	if a.busy() {
		h.Activity = "Loading..."
	}
	return h.View()
}

func (a *App) busy() bool {
	b, ok := a.nav.Current().(BusyScreen)
	return a.statusBar.Loading || (ok && b.Busy())
}

func (a *App) footerView() string {
	bar := a.statusBar
	// Activity shows in the header; the footer keeps its keys so a slow screen can still be left.
	bar.Width = a.width
	bar.Confirm = confirming(a.nav.Current())
	bar.Help = a.helpText()
	if a.overlay == nil && (a.nav.Depth() == 0 || !a.nav.frames[a.nav.Depth()-1].help) {
		bar.HelpKey = "F1:help"
	}
	return bar.View()
}

func (a *App) helpText() string {
	var hints []string
	for _, b := range a.activeBindings().ShortHelp() {
		h := b.Help()
		if h.Key != "" && h.Desc != "" && h.Key != "F1" {
			hints = append(hints, h.Key+":"+h.Desc)
		}
	}
	return strings.Join(hints, "  ")
}

// SwitchProfileMsg asks the shell to end this session and start one for Profile.
// The shell refuses (flash, session unchanged) while a write, a draft or any
// guarded work could be lost, or when the quiesce hook cannot stop the work.
type SwitchProfileMsg struct{ Profile string }

// SetSwitchHooks installs the profile-switch policy owned by the caller.
// blocked returns a reason the switch must be refused ("" allows it); it is
// asked when the switcher opens and again at commit. quiesce runs at commit,
// after the shell's own checks and before anything is disposed: it must stop
// and join the session's reads or return an error, which refuses the switch.
func (a *App) SetSwitchHooks(blocked func() string, quiesce func(profile string) error) {
	a.switchGuard, a.switchQuiesce = blocked, quiesce
}

// SwitchBlocked says why a profile switch cannot happen now, or "".
func (a *App) SwitchBlocked() string {
	if a.switchGuard != nil {
		if r := a.switchGuard(); r != "" {
			return r
		}
	}
	switch {
	case a.writing(a.nav.frames):
		return "a write is in progress; wait for it to finish"
	case !a.canLeave():
		return "a screen has unsaved work; save or discard it first"
	}
	return ""
}

// SwitchRequest reports the profile a finished program asked to switch to.
func (a *App) SwitchRequest() (string, bool) { return a.switchTo, a.switchTo != "" }

// FlashOnStart shows text once the program starts; the next session uses it to
// say which identity it is now.
func (a *App) FlashOnStart(text string) { a.startFlash = text }

func (a *App) switchProfile(profile string) tea.Cmd {
	if profile == "" {
		return nil
	}
	if r := a.SwitchBlocked(); r != "" {
		return flashCmdMsg("Profile not switched: " + r)
	}
	if a.switchQuiesce != nil {
		if err := a.switchQuiesce(profile); err != nil {
			return flashCmdMsg("Profile not switched: " + err.Error())
		}
	}
	// Dispose every frame (cancels reads, timers, dispatchers), then end the
	// program: the next session is built fresh by the caller.
	a.switchTo = profile
	a.quitting = true
	a.disposeAll()
	return tea.Quit
}
