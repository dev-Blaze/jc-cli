package screen

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// t51PickBindings maps a PickList's bindings to the footer's vocabulary: enter,
// "/" filter and esc are advertised; the movement keys dispatch but, as on the
// generic list, are not (k at the first row would advertise a key that cannot
// react). Enter reads the selection directly rather than waiting for the list's event. open is called with the focused
// item's enter; it is only offered where the list itself offers enter, which
// means the focused row is visible.
func t51PickBindings[T any](pl *component.PickList[T], openDesc string, open func(T) tea.Cmd) []binding.Binding {
	var out []binding.Binding
	filtering := pl.Filtering()
	for _, b := range pl.Bindings() {
		keys, h := b.Key.Keys(), b.Key.Help()
		switch {
		case filtering && keys[0] == "esc":
			out = append(out, adv(groupNav, 80, "esc", h.Desc, keys, b.Handler, nil))
		case filtering && keys[0] == "enter":
			out = append(out, adv(groupNav, 90, "enter", "done", keys, b.Handler, nil))
		case filtering && keys[0] == "down":
			out = append(out, adv(groupNav, 70, "down", "next", keys, b.Handler, func() bool { return true }))
		case filtering && keys[0] == "up":
			out = append(out, hid(b.Handler, nil, keys...))
		case keys[0] == "j", keys[0] == "k", keys[0] == "g", keys[0] == "G":
			out = append(out, hid(b.Handler, nil, keys...))
		case keys[0] == "enter":
			out = append(out, adv(groupNav, 90, "enter", openDesc, keys, func() tea.Cmd {
				if it, ok := pl.Selected(); ok {
					return open(it)
				}
				return nil
			}, nil))
		case keys[0] == "/":
			out = append(out, adv(groupNav, 60, "/", "filter", keys, b.Handler, nil))
		case keys[0] == "esc":
			out = append(out, adv(groupNav, 55, "esc", "clear filter", keys, b.Handler, nil))
		}
	}
	return out
}

// t51Sized gives a PickList the rows left after chrome lines.
func t51Sized[T any](pl *component.PickList[T], w, h, chrome int) {
	pl.Width, pl.Height = max(w, 0), max(h-chrome, 0)
}

// t51Head is one styled, cell-bounded line.
func t51Head(st lipgloss.Style, s string, w int) string {
	return st.Render(cellTrunc(safe(s), w))
}

// t51Wrapped wraps s to at most n styled lines of w cells; the last is cut with an ellipsis.
func t51Wrapped(st lipgloss.Style, s string, w, n int) []string {
	lines := wrapCells(s, w)
	if len(lines) > n {
		lines = append(lines[:n-1], cellTrunc(strings.Join(lines[n-1:], " "), w))
	}
	for i := range lines {
		lines[i] = st.Render(lines[i])
	}
	return lines
}
