package screen

import (
	"encoding/json"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
)

// newV2ClientForBundles is overridable for tests (windows_mdm TUI
// precedent) — shared by the apply and status screens.
var newV2ClientForBundles = api.NewV2Client

// BundlesListScreen lists security baseline bundles (KLA-477) — the
// TUI face of `jc bundle list`. Loading is local (embedded builtins +
// ~/.config/jc/bundles/), so there is no spinner: LoadAll runs synchronously
// when the screen is built and again on r.
type BundlesListScreen struct {
	pl            *component.PickList[*bundle.Bundle]
	items         []*bundle.Bundle
	width, height int
}

func NewBundlesListScreen() *BundlesListScreen {
	s := &BundlesListScreen{}
	s.pl = component.NewPickList(component.PickListOptions[*bundle.Bundle]{
		ID:     func(b *bundle.Bundle) string { return b.Name },
		Search: func(b *bundle.Bundle) string { return b.Name + " " + strings.Join(b.Platforms(), " ") },
		Row:    bundleRow,
		Noun:   "bundles",
		Specs: []component.Column{
			{Key: "name", Title: "Name", MinWidth: 12, Flex: 2},
			{Key: "version", Title: "Version", MinWidth: 7},
			{Key: "origin", Title: "Origin", MinWidth: 7},
			{Key: "platforms", Title: "Platforms", MinWidth: 9, Flex: 1},
			{Key: "policies", Title: "Policies", MinWidth: 8, Align: component.AlignRight, Sort: component.SortNumber},
		},
	})
	s.reload()
	return s
}

func bundleRow(b *bundle.Bundle) json.RawMessage {
	origin := ""
	if b.Source != nil {
		origin = b.Source.Origin
	}
	r, _ := json.Marshal(map[string]any{
		"name": safe(b.Name), "version": safe(b.Version), "origin": safe(origin),
		"platforms": safe(strings.Join(b.Platforms(), ", ")), "policies": len(b.Policies),
	})
	return r
}

func (s *BundlesListScreen) reload() {
	bundles, err := bundle.LoadAll()
	s.pl.Err = err
	s.items = bundles
	s.pl.SetItems(bundles)
}

// Title matches the Home label.
func (s *BundlesListScreen) Title() string { return "Security Baseline Bundles" }

func (s *BundlesListScreen) Init() tea.Cmd { return nil }

// TextInputActive covers the filter prompt, where letters are text.
func (s *BundlesListScreen) TextInputActive() bool { return s.pl.Filtering() }

func (s *BundlesListScreen) Bindings() []binding.Binding {
	bs := t53PickBindings(s.pl, func(b *bundle.Bundle) string { return b.Name }, s.items)
	if s.pl.Filtering() {
		return bs
	}
	bs = append(bs, adv(groupNav, 40, "r", "reload", []string{"r"}, func() tea.Cmd { s.reload(); return flashCmd("Bundles reloaded", component.Info) }, nil))
	if s.pl.Filter() == "" {
		bs = append(bs, adv(groupNav, 30, "esc", "back", []string{"esc"}, popCmd, nil))
	}
	return bs
}

func (s *BundlesListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		return s, nil
	case component.PickListEvent[*bundle.Bundle]:
		if m.Kind == component.PickListEnter {
			b := m.Item
			return s, func() tea.Msg { return tui.PushScreenMsg{Screen: NewBundleDetailScreen(b)} }
		}
	case tea.MouseMsg:
		t62PickMouse(s.pl, m, 0)
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.pl.Filtering() {
			return s, s.pl.Update(m)
		}
	}
	return s, nil
}

func (s *BundlesListScreen) View() string {
	s.pl.Width, s.pl.Height = s.width, s.height
	if s.width <= 0 || s.height <= 0 {
		s.pl.Width, s.pl.Height = 100, defaultWindowBudget
	}
	return s.pl.View()
}
