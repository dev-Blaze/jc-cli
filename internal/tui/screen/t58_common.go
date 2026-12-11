package screen

import (
	"fmt"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// Shared pieces of the T-5.8 screens (settings editors and domain browsers).

// t58Size is the content size, or a conventional terminal before the first
// WindowSizeMsg arrives.
func t58Size(w, h int) (int, int) {
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 24
	}
	return w, h
}

// t58Retry is the retry action the state panels advertise.
func t58Retry() key.Binding { return key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry")) }

// t58Pager is a measured scroll body: it draws exactly the rows it is given
// and keeps one line for its own position when the body overflows.
type t58Pager struct {
	lines []string
	off   int
	rows  int // body rows of the last render (0 before the first)
}

// set replaces the body. A styled heading may span rows, so entries are split
// into their physical lines: the pager measures what it draws.
func (p *t58Pager) set(lines []string) {
	p.lines = p.lines[:0:0]
	for _, l := range lines {
		p.lines = append(p.lines, strings.Split(l, "\n")...)
	}
	p.scroll(0)
}

func (p *t58Pager) span() int { return max(p.rows, 1) }

func (p *t58Pager) overflows() bool { return len(p.lines) > p.rows }

func (p *t58Pager) scroll(d int) {
	limit := len(p.lines) - 1
	if p.rows > 0 {
		limit = len(p.lines) - p.rows
	}
	p.off = max(0, min(p.off+d, max(limit, 0)))
}

// measure fixes how many body rows fit in h lines, keeping one for the
// position line when the body overflows. Call it whenever lines or h change,
// before Bindings are read, so the footer never advertises scrolling for a
// body that fits.
func (p *t58Pager) measure(h int) (foot int) {
	p.rows = max(h, 0)
	if len(p.lines) > h && h > 1 {
		foot, p.rows = 1, h-1
	}
	p.scroll(0)
	return foot
}

// render draws up to h lines at most w cells wide.
func (p *t58Pager) render(w, h int) string {
	if h <= 0 || w <= 0 {
		return ""
	}
	foot := p.measure(h)
	end := min(p.off+p.rows, len(p.lines))
	out := make([]string, 0, h)
	for _, l := range p.lines[p.off:end] {
		out = append(out, cellTrunc(l, w))
	}
	if foot == 1 {
		out = append(out, style.DimRow.Render(cellTrunc(fmt.Sprintf("lines %d-%d of %d", p.off+1, end, len(p.lines)), w)))
	}
	return strings.Join(out, "\n")
}

// bindings offer each direction only where it can move, so the footer never
// advertises a key that would do nothing (j at the end, k at the top).
func (p *t58Pager) bindings() []binding.Binding {
	more := func() bool { return p.overflows() && p.off < len(p.lines)-p.rows }
	less := func() bool { return p.overflows() && p.off > 0 }
	step := func(d int) func() tea.Cmd { return func() tea.Cmd { p.scroll(d); return nil } }
	return []binding.Binding{
		adv(groupNav, 60, "j", "down", []string{"j", "down"}, step(1), more),
		adv(groupNav, 59, "k", "up", []string{"k", "up"}, step(-1), less),
		adv(groupNav, 55, "pgdn", "page", []string{"pgdown"}, func() tea.Cmd { p.scroll(p.span() - 1); return nil }, more),
		adv(groupNav, 54, "pgup", "page up", []string{"pgup"}, func() tea.Cmd { p.scroll(-(p.span() - 1)); return nil }, less),
		hid(func() tea.Cmd { p.off = 0; return nil }, less, "g", "home"),
		hid(func() tea.Cmd { p.off = len(p.lines); p.scroll(0); return nil }, more, "G", "end"),
	}
}

// t58Wrapped lays "label" over an indented, cell-wrapped value.
func t58Wrapped(label, value string, w int) []string {
	out := []string{"  " + style.Subtitle.Render(cellTrunc(safe(label), max(w-2, 1)))}
	for _, l := range wrapCells(safe(value), max(w-4, 1)) {
		out = append(out, "    "+l)
	}
	return out
}

// t58Frame is the loading frame counter shared by the screens.
func t58Loading(w, h int, noun string, frame int) string {
	return component.Loading{Width: w, Height: h, Noun: noun, Frame: frame}.View()
}

// t58PickBindings adapts a PickList's keys for a host screen: Enter opens the
// focused item (also straight from the filter prompt), esc leaves once there is
// no filter left to clear, and movement is advertised once ("j/k", or "up/down"
// in the filter prompt where letters are text). Movement wraps at the ends, so
// the advertised pair always does something on a list of two or more; the
// list's other movement keys stay as unadvertised aliases.
func t58PickBindings[T any](pl *component.PickList[T], visible func() int, desc string, open func(T) tea.Cmd) []binding.Binding {
	has := func() bool { _, ok := pl.Selected(); return ok }
	handlers := map[string]func() tea.Cmd{}
	var out []binding.Binding
	for _, b := range pl.Bindings() {
		ks := b.Key.Keys()
		if len(ks) == 0 {
			continue
		}
		switch ks[0] {
		case "enter":
			out = append(out, adv(groupNav, 90, "enter", desc, []string{"enter"}, func() tea.Cmd {
				if it, ok := pl.Selected(); ok {
					return open(it)
				}
				return nil
			}, has))
		case "j", "k", "down", "up":
			handlers[ks[0]] = b.Handler
		case "g", "G":
			out = append(out, hid(b.Handler, nil, ks...)) // first, last: unadvertised aliases
		default:
			out = append(out, b)
		}
	}
	id := func() string { it, _ := pl.Selected(); return fmt.Sprintf("%v", it) }
	// step moves once and, when that went nowhere, wraps to the other end.
	step := func(move, back string) func() tea.Cmd {
		return func() tea.Cmd {
			before := id()
			cmd := handlers[move]()
			if id() == before {
				for i := 1; i < visible(); i++ {
					handlers[back]()
				}
			}
			return cmd
		}
	}
	more := func() bool { return visible() > 1 }
	if _, ok := handlers["j"]; ok {
		out = append(out,
			adv(groupNav, 80, "j/k", "move", []string{"j", "down"}, step("j", "k"), more),
			hid(step("k", "j"), more, "k", "up"))
	} else if _, ok := handlers["down"]; ok { // the filter prompt: j and k are letters
		out = append(out,
			adv(groupNav, 80, "up/down", "move", []string{"down"}, step("down", "up"), more),
			hid(step("up", "down"), more, "up"))
	}
	return append(out, hid(popCmdFn, func() bool { return !pl.Filtering() && pl.Filter() == "" }, "esc"))
}

// t58Matches counts the items a PickList filter leaves visible, using the same
// case-insensitive substring rule as the list itself.
func t58Matches[T any](items []T, filter string, search func(T) string) int {
	n := 0
	for _, it := range items {
		if strings.Contains(strings.ToLower(search(it)), strings.ToLower(filter)) {
			n++
		}
	}
	return n
}
