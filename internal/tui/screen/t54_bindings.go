package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

// key handles one key press. The bindings below and the legacy Update path
// both come here, so the footer, help and dispatch cannot drift apart.
func (d *DashboardScreen) key(msg tea.KeyMsg) tea.Cmd {
	zone := d.zoneName()
	switch msg.String() {
	case "esc":
		return popCmd()
	case "r":
		return d.start(true)
	case ",", "c":
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewDashboardConfigScreen()} }
	case "tab":
		d.moveZone(1)
		return nil
	case "shift+tab":
		d.moveZone(-1)
		return nil
	case "left", "h":
		if zone == "" && d.gridCur > 0 {
			d.gridCur--
			d.updateViewport()
		}
		return nil
	case "right", "l":
		if zone == "" && d.gridCur < len(cardKeys)-1 {
			d.gridCur++
			d.updateViewport()
		}
		return nil
	case "up", "k", "down", "j":
		if zone != "" && d.barCount(zone) > 1 {
			dir := 1
			if s := msg.String(); s == "up" || s == "k" {
				dir = -1
			}
			d.moveBar(dir)
			return nil
		}
	case "enter":
		return d.enter()
	}
	// Anything else scrolls (pgup, pgdn, ctrl+d, ...).
	var cmd tea.Cmd
	d.viewport, cmd = d.viewport.Update(msg)
	return cmd
}

// Bindings are the dashboard's actions for its current focus: each is enabled,
// and so advertised, only where it does something.
func (d *DashboardScreen) Bindings() []binding.Binding {
	k := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { return d.key(m) } }
	on := func(ok bool) func() bool { return func() bool { return ok } }
	zone := d.zoneName()
	enter := tea.KeyMsg{Type: tea.KeyEnter}

	// Enter opens the focused card, or the focused bar when its rows can be
	// listed; on a bar that cannot be opened it says why (hidden, still reacts).
	canOpen := zone == ""
	if zone != "" {
		dr, _ := d.drillFor(zone, d.barIdx)
		canOpen = dr != nil
	}
	bs := []binding.Binding{
		adv(groupAct, 95, "enter", "open", []string{"enter"}, k(enter), on(canOpen)),
		hid(k(enter), on(!canOpen), "enter"),
		adv(groupAct, 90, "r", "refresh", []string{"r"}, k(keyRune('r')), nil),
		adv(groupNav, 85, "tab", "next widget", []string{"tab"}, k(tea.KeyMsg{Type: tea.KeyTab}), nil),
		hid(k(tea.KeyMsg{Type: tea.KeyShiftTab}), nil, "shift+tab"),
		// F2 is the global "open the dashboard": on the dashboard it would push a
		// second one and refetch everything.
		hid(func() tea.Cmd { return flashCmd("Already on the dashboard (r refreshes)", component.Info) }, nil, "f2"),
		adv(groupAct, 40, ",", "settings", []string{","}, k(keyRune(',')), nil),
		// c opened settings before ,; it still does, and says where it went.
		hid(func() tea.Cmd {
			return tea.Sequence(flashCmd("Settings moved to ,", component.Warn), d.key(keyRune(',')))
		}, nil, "c"),
	}
	if zone == "" {
		canL, canR := d.gridCur > 0, d.gridCur < len(cardKeys)-1
		left, right := k(keyRune('h')), k(keyRune('l'))
		switch {
		case canL && canR:
			bs = append(bs, adv(groupNav, 70, "h/l", "cards", []string{"l", "right"}, right, nil), hid(left, nil, "h", "left"))
		case canR:
			bs = append(bs, adv(groupNav, 70, "l", "cards", []string{"l", "right"}, right, nil))
		case canL:
			bs = append(bs, adv(groupNav, 70, "h", "cards", []string{"h", "left"}, left, nil))
		}
	}
	// j/k pick a bar inside a widget that has several, otherwise scroll.
	if zone != "" && d.barCount(zone) > 1 {
		n := d.barCount(zone)
		bs = append(bs,
			adv(groupNav, 60, "j", "next bar", []string{"j", "down"}, k(keyRune('j')), on(d.barIdx < n-1)),
			adv(groupNav, 59, "k", "previous bar", []string{"k", "up"}, k(keyRune('k')), on(d.barIdx > 0)))
	} else {
		bs = append(bs,
			adv(groupNav, 60, "j", "scroll down", []string{"j", "down"}, k(keyRune('j')), on(d.canScroll(true))),
			adv(groupNav, 59, "k", "scroll up", []string{"k", "up"}, k(keyRune('k')), on(d.canScroll(false))))
	}
	return append(bs, hid(popCmd, nil, "esc"))
}

// Bindings of the settings screen. Space toggles (the key is " "), enter
// saves, esc discards; j/k only where the cursor can move.
func (c *DashboardConfigScreen) Bindings() []binding.Binding {
	key := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { _, cmd := c.Update(m); return cmd } }
	on := func(ok bool) func() bool { return func() bool { return ok } }
	return []binding.Binding{
		adv(groupAct, 90, "space", "toggle", []string{" "}, key(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}), nil),
		adv(groupAct, 80, "enter", "save", []string{"enter"}, key(tea.KeyMsg{Type: tea.KeyEnter}), nil),
		adv(groupNav, 70, "j", "down", []string{"j", "down"}, key(keyRune('j')), on(c.cursor < len(allWidgets)-1)),
		adv(groupNav, 60, "k", "up", []string{"k", "up"}, key(keyRune('k')), on(c.cursor > 0)),
		hid(popCmd, nil, "esc"),
	}
}

// HelpKeys is the footer projection of Bindings.
func (c *DashboardConfigScreen) HelpKeys() string { return hints(c.Bindings()) }

// Bindings of the MFA overview: loading offers nothing; a failure offers the
// retry; a loaded view offers refresh and, when the body overflows, scrolling.
func (s *MFAOverviewScreen) Bindings() []binding.Binding {
	key := func(m tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { _, cmd := s.Update(m); return cmd } }
	on := func(ok bool) func() bool { return func() bool { return ok } }
	_, maxOff := s.window()
	return []binding.Binding{
		adv(groupAct, 90, "r", "refresh", []string{"r"}, key(keyRune('r')), on(!s.loading)),
		adv(groupNav, 80, "j", "down", []string{"j", "down"}, key(keyRune('j')), on(s.showing() && s.scroll < maxOff)),
		adv(groupNav, 70, "k", "up", []string{"k", "up"}, key(keyRune('k')), on(s.showing() && s.scroll > 0)),
		hid(popCmd, nil, "esc"),
	}
}

// HelpKeys is the footer projection of Bindings.
func (s *MFAOverviewScreen) HelpKeys() string { return hints(s.Bindings()) }
