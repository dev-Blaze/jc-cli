package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type paletteChoice struct {
	destination Destination
	dashboard   bool
	sso         bool
}

// PaletteScreen is an ephemeral navigation overlay; it never executes writes.
type PaletteScreen struct {
	entries       []tui.ResourceEntry
	sess          *session.Session
	recents       *PaletteRecents
	resolver      *DestinationResolver
	search        *ObjectSearch
	palette       *component.Palette[paletteChoice]
	width, height int
}

func NewPaletteScreen(entries []tui.ResourceEntry, sess *session.Session, recents *PaletteRecents) *PaletteScreen {
	p := &PaletteScreen{entries: entries, sess: sess, recents: recents, resolver: NewDestinationResolver(entries), palette: component.NewPalette[paletteChoice]()}
	if sess != nil {
		p.search = NewObjectSearch(sess.Fetcher(), entries)
	} else {
		p.search = NewObjectSearch(nil, entries)
	}
	p.reset()
	return p
}
func (*PaletteScreen) Title() string                 { return "Command palette" }
func (*PaletteScreen) Init() tea.Cmd                 { return nil }
func (*PaletteScreen) TextInputActive() bool         { return true }
func (p *PaletteScreen) Bindings() []binding.Binding { return p.palette.Bindings() }
func (p *PaletteScreen) Dispose()                    { p.search.Cancel() }
func (p *PaletteScreen) reset() {
	p.palette.Unfiltered = false
	p.palette.Loading = false
	p.palette.Err = nil
	sources, _ := PaletteDestinations(p.entries, p.sess)
	items := []component.PaletteItem[paletteChoice]{{Label: "Dashboard", Value: paletteChoice{dashboard: true}}}
	if _, ok := p.resolver.Entry("insights"); ok {
		items = append(items, component.PaletteItem[paletteChoice]{Label: "SSO last 24h", Value: paletteChoice{sso: true}})
	}
	if p.recents != nil {
		for _, d := range p.recents.List(p.sess) {
			label := d.Label
			if label == "" {
				if e, ok := p.resolver.Entry(d.Resource); ok {
					label = e.DisplayName
				}
			}
			items = append(items, component.PaletteItem[paletteChoice]{Label: label, Detail: "Recent", Search: label + " " + d.Resource, Value: paletteChoice{destination: d}})
		}
	}
	for _, s := range sources {
		items = append(items, component.PaletteItem[paletteChoice]{Label: s.Label, Detail: s.Path, Search: s.Path + " " + s.Destination.Resource, Value: paletteChoice{destination: s.Destination}})
	}
	p.palette.SetItems(items)
}
func (p *PaletteScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = m.Width, m.Height
		b := tui.ModalBounds(min(m.Width, 64), min(m.Height, 18), lipgloss.NewStyle().Border(lipgloss.RoundedBorder()))
		p.palette.Width, p.palette.Height = b.Width, b.Height
		return p, nil
	case component.PaletteEvent[paletteChoice]:
		switch m.Kind {
		case component.PaletteClose:
			return p, func() tea.Msg { return tui.PopScreenMsg{} }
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
			if m.Item.dashboard {
				return p, func() tea.Msg { return tui.ReplaceScreenMsg{Screen: NewDashboardScreen()} }
			}
			if m.Item.sso {
				e, ok := p.resolver.Entry("insights")
				if !ok {
					return p, nil
				}
				f := NewInsightsFormScreen(e)
				for i, service := range api.ValidInsightsServices {
					if service == "sso" {
						f.serviceIdx = i
						break
					}
				}
				return p, func() tea.Msg { return tui.ReplaceScreenMsg{Screen: f} }
			}
			s, err := p.resolver.Screen(m.Item.destination)
			if err != nil {
				p.palette.Err = err
				return p, nil
			}
			if p.recents != nil {
				p.recents.Add(p.sess, m.Item.destination)
			}
			return p, func() tea.Msg { return tui.ReplaceScreenMsg{Screen: s} }
		}
	case ObjectSearchMsg:
		if !p.search.Accept(m) {
			return p, nil
		}
		p.palette.Loading = false
		p.palette.Err = m.Err
		items := make([]component.PaletteItem[paletteChoice], 0, len(m.Results))
		for _, r := range m.Results {
			items = append(items, component.PaletteItem[paletteChoice]{Label: r.Destination.Label, Detail: r.ResourceLabel, Value: paletteChoice{destination: r.Destination}})
		}
		p.palette.SetItems(items)
		return p, nil
	}
	return p, p.palette.Update(msg)
}
func (p *PaletteScreen) View() string {
	frame := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Render(p.palette.View())
	return lipgloss.Place(max(0, p.width), max(0, p.height), lipgloss.Center, lipgloss.Center, frame)
}
