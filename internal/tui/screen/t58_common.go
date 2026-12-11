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

func (p *t58Pager) bindings() []binding.Binding {
	over := p.overflows
	step := func(d int) func() tea.Cmd { return func() tea.Cmd { p.scroll(d); return nil } }
	return []binding.Binding{
		adv(groupNav, 60, "j/k", "scroll", []string{"j", "down"}, step(1), over),
		hid(step(-1), over, "k", "up"),
		adv(groupNav, 55, "pgdn/pgup", "page", []string{"pgdown"}, func() tea.Cmd { p.scroll(p.span() - 1); return nil }, over),
		hid(func() tea.Cmd { p.scroll(-(p.span() - 1)); return nil }, over, "pgup"),
		hid(func() tea.Cmd { p.off = 0; return nil }, over, "g", "home"),
		hid(func() tea.Cmd { p.off = len(p.lines); p.scroll(0); return nil }, over, "G", "end"),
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
// focused item (also straight from the filter prompt), and esc leaves once
// there is no filter left to clear. The list's other keys are used as they are.
func t58PickBindings[T any](pl *component.PickList[T], desc string, open func(T) tea.Cmd) []binding.Binding {
	has := func() bool { _, ok := pl.Selected(); return ok }
	var out []binding.Binding
	for _, b := range pl.Bindings() {
		if ks := b.Key.Keys(); len(ks) > 0 && ks[0] == "enter" {
			b = adv(groupNav, 90, "enter", desc, []string{"enter"}, func() tea.Cmd {
				if it, ok := pl.Selected(); ok {
					return open(it)
				}
				return nil
			}, has)
		}
		out = append(out, b)
	}
	return append(out, hid(popCmdFn, func() bool { return !pl.Filtering() && pl.Filter() == "" }, "esc"))
}
