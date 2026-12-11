package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// PaletteAction is an extra palette row a later task installs (the profile
// switcher, T-6.1). Run executes after the palette has closed, on the current
// screen; it may return tui.OpenOverlayMsg. A palette without installed actions
// advertises none: nothing here knows about a profile switch.
type PaletteAction struct {
	Label, Detail string
	Run           func() tea.Cmd
}

type paletteChoice struct {
	destination Destination
	dashboard   bool
	action      *PaletteAction
	notice      bool // a non-selectable status row
}

// PaletteOverlay is the command palette: a tui.Overlay drawn over the current
// screen. It only navigates; it never executes a write (an action runs as its
// own screen and plan).
type PaletteOverlay struct {
	entries  []tui.ResourceEntry
	sess     *session.Session
	recents  *PaletteRecents
	actions  []PaletteAction
	resolver *DestinationResolver
	search   *ObjectSearch
	palette  *component.Palette[paletteChoice]
}

// NewPaletteOverlay builds the palette. recents may be nil; actions are the
// installed extras.
func NewPaletteOverlay(entries []tui.ResourceEntry, sess *session.Session, recents *PaletteRecents, actions ...PaletteAction) *PaletteOverlay {
	p := &PaletteOverlay{entries: entries, sess: sess, recents: recents, actions: actions, resolver: NewDestinationResolver(entries), palette: component.NewPalette[paletteChoice]()}
	if sess != nil {
		p.search = NewObjectSearch(sess.Fetcher(), entries)
	} else {
		p.search = NewObjectSearch(nil, entries)
	}
	p.reset()
	return p
}

// InstallPalette wires the palette into app: ":" and ctrl+k open it outside
// text input and confirm prompts, and every screen the operator navigates to is
// recorded as a recent for this session. recents is created when nil.
func InstallPalette(app *tui.App, entries []tui.ResourceEntry, sess *session.Session, recents *PaletteRecents, actions ...PaletteAction) *PaletteRecents {
	if recents == nil {
		recents = &PaletteRecents{}
	}
	app.ObserveNavigation(recents.Observe(entries))
	app.InstallGlobal(binding.Binding{Key: key.NewBinding(key.WithKeys(":", "ctrl+k"), key.WithHelp(":", "palette")), Group: "Global", Priority: 25, Enabled: app.BrowseMode, Handler: func() tea.Cmd {
		return func() tea.Msg {
			return tui.OpenOverlayMsg{Overlay: NewPaletteOverlay(entries, sess, recents, actions...)}
		}
	}})
	return recents
}

func (*PaletteOverlay) Init() tea.Cmd                 { return nil }
func (p *PaletteOverlay) Bindings() []binding.Binding { return p.palette.Bindings() }
func (p *PaletteOverlay) Dispose()                    { p.search.Cancel() }

func paletteFrame() lipgloss.Style {
	if style.Glyphs().Focus == ">" {
		return lipgloss.NewStyle().Border(lipgloss.ASCIIBorder())
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder())
}

func (p *PaletteOverlay) reset() {
	p.palette.Unfiltered = false
	p.palette.Loading = false
	p.palette.Err = nil
	sources, pinErr := PaletteDestinations(p.entries, p.sess)
	var items []component.PaletteItem[paletteChoice]
	if pinErr != nil {
		// Non-fatal: registry paths still work; pins are simply missing.
		items = append(items, component.PaletteItem[paletteChoice]{Label: "Pins could not be read: " + safe(pinErr.Error()), Detail: "Notice", Search: "pins notice", Value: paletteChoice{notice: true}})
	}
	items = append(items, component.PaletteItem[paletteChoice]{Label: "Dashboard", Value: paletteChoice{dashboard: true}})
	if _, ok := p.resolver.Entry("insights"); ok {
		d := SSOLast24h()
		items = append(items, component.PaletteItem[paletteChoice]{Label: d.Label, Search: "sso insights last 24h", Value: paletteChoice{destination: d}})
	}
	for i := range p.actions {
		a := &p.actions[i]
		items = append(items, component.PaletteItem[paletteChoice]{Label: safe(a.Label), Detail: safe(a.Detail), Value: paletteChoice{action: a}})
	}
	if p.recents != nil {
		for _, d := range p.recents.List(p.sess) {
			label := d.Label
			if label == "" {
				if e, ok := p.resolver.Entry(d.Resource); ok {
					label = e.DisplayName
				}
			}
			items = append(items, component.PaletteItem[paletteChoice]{Label: safe(label), Detail: "Recent", Search: label + " " + d.Resource, Value: paletteChoice{destination: d}})
		}
	}
	for _, s := range sources {
		items = append(items, component.PaletteItem[paletteChoice]{Label: s.Label, Detail: s.Path, Search: s.Path + " " + s.Destination.Resource, Value: paletteChoice{destination: s.Destination}})
	}
	p.palette.SetItems(items)
}

func closeThen(cmd tea.Cmd) tea.Cmd {
	return func() tea.Msg { return tui.CloseOverlayMsg{Then: cmd} }
}

func (p *PaletteOverlay) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		b := tui.ModalBounds(min(m.Width, 64), min(m.Height, 18), paletteFrame())
		p.palette.Width, p.palette.Height = b.Width, b.Height
		return p, nil
	case component.PaletteEvent[paletteChoice]:
		switch m.Kind {
		case component.PaletteClose:
			return p, closeThen(nil)
		case component.PaletteChanged:
			_, _, object := p.search.ParseObjectSearch(m.Query)
			cmd := p.search.Start(m.Query)
			if object {
				p.palette.Unfiltered = true
				p.palette.Err = nil
				p.palette.Loading = cmd != nil
				p.palette.SetItems(nil)
			} else {
				p.reset()
			}
			return p, cmd
		case component.PaletteSelect:
			return p, p.choose(m.Item)
		}
	case ObjectSearchMsg:
		if !p.search.Accept(m) {
			return p, nil
		}
		p.palette.Loading = false
		p.palette.Err = nil
		items := make([]component.PaletteItem[paletteChoice], 0, len(m.Results)+1)
		for _, r := range m.Results {
			items = append(items, component.PaletteItem[paletteChoice]{Label: r.Destination.Label, Detail: r.ResourceLabel, Value: paletteChoice{destination: r.Destination}})
		}
		if m.Err != nil {
			if len(items) == 0 {
				p.palette.Err = m.Err
			} else {
				// One resource failing must not hide the others' matches.
				items = append(items, component.PaletteItem[paletteChoice]{Label: "Some searches failed: " + safe(m.Err.Error()), Detail: "Notice", Value: paletteChoice{notice: true}})
			}
		}
		p.palette.SetItems(items)
		return p, nil
	}
	return p, p.palette.Update(msg)
}

// choose closes the palette and opens the pick, or keeps it open showing why not.
func (p *PaletteOverlay) choose(c paletteChoice) tea.Cmd {
	switch {
	case c.notice:
		return nil
	case c.action != nil:
		if c.action.Run == nil {
			return closeThen(nil)
		}
		return closeThen(c.action.Run())
	case c.dashboard:
		return closeThen(func() tea.Msg { return tui.PushScreenMsg{Screen: NewDashboardScreen()} })
	}
	s, err := p.resolver.Screen(c.destination)
	if err != nil {
		p.palette.Err = err
		return nil
	}
	return closeThen(func() tea.Msg { return tui.PushScreenMsg{Screen: s} })
}

func (p *PaletteOverlay) View() string {
	return paletteFrame().Render(p.palette.View())
}
