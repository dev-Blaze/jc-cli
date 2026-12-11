package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

func (d *DashboardScreen) Bindings() []binding.Binding {
	key := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { _, cmd := d.Update(m); return cmd } }
	return []binding.Binding{
		adv(groupAct, 90, "r", "refresh", []string{"r"}, key(keyRune('r')), nil),
		adv(groupAct, 80, ",", "settings", []string{","}, key(keyRune(',')), nil),
		hid(func() tea.Cmd {
			_, cmd := d.Update(keyRune(','))
			return tea.Batch(cmd, flashCmd("Settings moved to ,", component.Warn))
		}, nil, "c"),
		adv(groupNav, 70, "tab", "focus", []string{"tab"}, key(tea.KeyMsg{Type: tea.KeyTab}), nil),
		hid(key(tea.KeyMsg{Type: tea.KeyShiftTab}), nil, "shift+tab"),
		adv(groupNav, 60, "h", "previous card", []string{"h", "left"}, key(keyRune('h')), nil),
		adv(groupNav, 59, "l", "next card", []string{"l", "right"}, key(keyRune('l')), nil),
		adv(groupAct, 50, "enter", "open", []string{"enter"}, key(tea.KeyMsg{Type: tea.KeyEnter}), nil),
		hid(popCmd, nil, "esc"),
	}
}

func (c *DashboardConfigScreen) Bindings() []binding.Binding {
	key := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { _, cmd := c.Update(m); return cmd } }
	return []binding.Binding{
		adv(groupNav, 80, "j", "down", []string{"j", "down"}, key(keyRune('j')), nil),
		adv(groupNav, 70, "k", "up", []string{"k", "up"}, key(keyRune('k')), nil),
		adv(groupAct, 90, "space", "toggle", []string{"space"}, key(tea.KeyMsg{Type: tea.KeySpace}), nil),
		adv(groupAct, 80, "enter", "save", []string{"enter"}, key(tea.KeyMsg{Type: tea.KeyEnter}), nil),
		hid(popCmd, nil, "esc"),
	}
}

func (s *MFAOverviewScreen) Bindings() []binding.Binding {
	key := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { _, cmd := s.Update(m); return cmd } }
	return []binding.Binding{
		adv(groupAct, 90, "r", "refresh", []string{"r"}, key(keyRune('r')), func() bool { return !s.loading }),
		adv(groupNav, 80, "j", "down", []string{"j", "down"}, key(keyRune('j')), func() bool { return !s.loading }),
		adv(groupNav, 70, "k", "up", []string{"k", "up"}, key(keyRune('k')), func() bool { return !s.loading }),
		hid(popCmd, nil, "esc"),
	}
}
