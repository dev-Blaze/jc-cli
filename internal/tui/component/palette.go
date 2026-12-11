package component

import (
	"sort"
	"strings"
	"unicode"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// PaletteScore ranks a case-insensitive subsequence. A negative score means no match.
func PaletteScore(query, text string) int {
	raw := paletteMatch(query, text)
	if raw < 0 {
		return -1
	}
	return raw*100 - min(len([]rune(text)), 99)
}

// paletteMatch scores match quality alone: 10 per character, plus runs and word starts.
func paletteMatch(query, text string) int {
	q := []rune(strings.ToLower(strings.TrimSpace(query)))
	t := []rune(strings.ToLower(text))
	if len(q) == 0 {
		return 0
	}
	score, pos, last := 0, 0, -2
	for _, c := range q {
		for pos < len(t) && t[pos] != c {
			pos++
		}
		if pos == len(t) {
			return -1
		}
		score += 10
		if pos == last+1 {
			score += 5
		}
		if pos == 0 || !unicode.IsLetter(t[pos-1]) && !unicode.IsDigit(t[pos-1]) {
			score += 4
		}
		last = pos
		pos++
	}
	return score
}

// PaletteItem is a display row; Value is owned by the host and never rendered.
type PaletteItem[T any] struct {
	Label, Detail, Search string
	Value                 T
}

// PaletteEvent reports a selection, query change, or dismissal to the host.
type PaletteEvent[T any] struct {
	Kind, Query string
	Item        T
}

const (
	PaletteSelect  = "select"
	PaletteChanged = "changed"
	PaletteClose   = "close"
)

// Palette owns text input and a bounded, scrollable selection. The host owns
// data fetching and can disable local ranking for server-side object results.
type Palette[T any] struct {
	Width, Height  int
	Loading        bool
	Err            error
	Unfiltered     bool
	input          textinput.Model
	items          []PaletteItem[T]
	visible        []int
	cursor, offset int
}

func NewPalette[T any]() *Palette[T] {
	p := &Palette[T]{}
	p.input = textinput.New()
	p.input.CharLimit = 200
	p.input.Focus()
	return p
}
func (p *Palette[T]) Query() string     { return p.input.Value() }
func (p *Palette[T]) SetQuery(s string) { p.input.SetValue(s); p.rebuild() }
func (p *Palette[T]) SetItems(items []PaletteItem[T]) {
	p.items = append([]PaletteItem[T](nil), items...)
	p.rebuild()
}
func (p *Palette[T]) rebuild() {
	type match struct{ index, score int }
	var matches []match
	for i, item := range p.items {
		search := item.Search
		if search == "" {
			search = item.Label + " " + item.Detail
		}
		// Quality comes from the whole search text (path, keywords); a tie goes to
		// the shorter own name, so "Google Workspace" beats "Google EMM (Android)"
		// however deep it is nested.
		raw := paletteMatch(p.Query(), search)
		score := raw*100 - min(len([]rune(item.Label)), 99)
		if p.Unfiltered || raw >= 0 {
			matches = append(matches, match{i, score})
		}
	}
	if !p.Unfiltered && strings.TrimSpace(p.Query()) != "" { // a blank query keeps the host's order
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	}
	p.visible = p.visible[:0]
	for _, m := range matches {
		p.visible = append(p.visible, m.index)
	}
	p.cursor, p.offset = 0, 0
}
func (p *Palette[T]) Selected() (T, bool) {
	var zero T
	if p.cursor < 0 || p.cursor >= len(p.visible) {
		return zero, false
	}
	return p.items[p.visible[p.cursor]].Value, true
}
func (p *Palette[T]) event(kind string, item T) tea.Cmd {
	e := PaletteEvent[T]{Kind: kind, Query: p.Query(), Item: item}
	return func() tea.Msg { return e }
}
func (p *Palette[T]) Bindings() []binding.Binding {
	makeBinding := func(k, label string, fn func() tea.Cmd) binding.Binding {
		return binding.Binding{Key: key.NewBinding(key.WithKeys(k), key.WithHelp(k, label)), Group: "Palette", Handler: fn}
	}
	var zero T
	bs := []binding.Binding{makeBinding("esc", "close", func() tea.Cmd { return p.event(PaletteClose, zero) })}
	if len(p.visible) > 0 && !p.Loading && p.Err == nil && p.Height > 1 && p.Width > 0 {
		// A key is advertised only where it does something.
		if p.cursor > 0 {
			bs = append(bs, makeBinding("up", "previous", func() tea.Cmd { p.cursor--; return nil }))
		}
		if p.cursor < len(p.visible)-1 {
			bs = append(bs, makeBinding("down", "next", func() tea.Cmd { p.cursor++; return nil }))
		}
		bs = append(bs, makeBinding("enter", "select", func() tea.Cmd {
			item, ok := p.Selected()
			if !ok {
				return nil
			}
			return p.event(PaletteSelect, item)
		}))
	}
	return bs
}

// Update dispatches bindings and forwards other keys to the focused input.
func (p *Palette[T]) Update(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyMsg); ok {
		for _, b := range p.Bindings() {
			if b.Active() && key.Matches(k, b.Key) {
				return b.Handler()
			}
		}
		before := p.Query()
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		if before != p.Query() {
			p.rebuild()
			var zero T
			return tea.Batch(cmd, p.event(PaletteChanged, zero))
		}
		return cmd
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	return cmd
}

// View fits within Width by Height; the host positions it using ModalBounds.
func (p *Palette[T]) View() string {
	if p.Width <= 0 || p.Height <= 0 {
		return ""
	}
	lines := []string{ansi.Truncate(style.Glyphs().Focus+" "+SanitizeTerminalText(p.Query()), p.Width, "")}
	body := p.Height - 1
	if body == 0 {
		return lines[0]
	}
	switch {
	case p.Loading:
		lines = append(lines, "Loading...")
	case p.Err != nil:
		lines = append(lines, SanitizeTerminalText(p.Err.Error()))
	case len(p.visible) == 0:
		lines = append(lines, "No matches")
	default:
		if p.cursor < p.offset {
			p.offset = p.cursor
		}
		if p.cursor >= p.offset+body {
			p.offset = p.cursor - body + 1
		}
		for i := p.offset; i < len(p.visible) && i < p.offset+body; i++ {
			item := p.items[p.visible[i]]
			prefix := "  "
			if i == p.cursor {
				prefix = style.Glyphs().Selected + " "
			}
			line := prefix + SanitizeTerminalText(item.Label)
			if item.Detail != "" {
				line += "  " + SanitizeTerminalText(item.Detail)
			}
			if i == p.cursor {
				line = style.Selected.Render(ansi.Truncate(line, p.Width, ""))
			}
			lines = append(lines, line)
		}
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], p.Width, "")
	}
	return strings.Join(lines, "\n")
}
