package screen

import (
	"fmt"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// bulkBindings are the keys of the batch flow's current phase; while it is
// open they replace the list's own keys, so nothing else can act on the rows.
func (l *ListScreen) bulkBindings() []binding.Binding {
	st := l.bulk
	switch st.phase {
	case bulkChoose:
		return l.bulkChooserBindings()
	case bulkPreview:
		return []binding.Binding{adv(groupAct, 80, "esc", "cancel", []string{"esc"}, func() tea.Cmd { l.bulk = nil; return nil }, nil)}
	case bulkConfirm:
		fwd := func(k tea.KeyMsg) func() tea.Cmd { return func() tea.Cmd { return l.bulkConfirmKey(k) } }
		esc := adv(groupAct, 80, "esc", "cancel", []string{"esc"}, fwd(tea.KeyMsg{Type: tea.KeyEsc}), nil)
		if st.confirm != nil && st.confirm.Phase() == component.PhaseTyping {
			return []binding.Binding{adv(groupAct, 90, "enter", "check phrase", []string{"enter"}, fwd(tea.KeyMsg{Type: tea.KeyEnter}), st.confirm.HasInput), esc}
		}
		return []binding.Binding{
			adv(groupAct, 90, "y", "confirm batch", []string{"y"}, fwd(keyRune('y')), nil),
			hid(fwd(keyRune('n')), nil, "n"),
			hid(fwd(tea.KeyMsg{Type: tea.KeyUp}), nil, "up"),
			hid(fwd(tea.KeyMsg{Type: tea.KeyDown}), nil, "down"),
			esc,
		}
	case bulkRun:
		wait := teach("Batch in progress, wait for it to finish (ctrl+c quits now)")
		return []binding.Binding{hid(wait, nil, "esc", "q", "enter", "y", "A", "space", "V", "r", "n", "ctrl+e")}
	case bulkResult:
		return l.bulkResultBindings()
	}
	return nil
}

func (l *ListScreen) bulkChooserBindings() []binding.Binding {
	ch := l.bulk.chooser
	h := map[string]binding.Binding{}
	for _, b := range ch.Bindings() {
		h[b.Key.Keys()[0]] = b
	}
	// j and k wrap at the ends, so they always do something on a list of two or more.
	step := func(move, wrap string) func() tea.Cmd {
		return func() tea.Cmd {
			before, _ := ch.Selected()
			h[move].Handler()
			if now, _ := ch.Selected(); now.id() == before.id() {
				h[wrap].Handler()
			}
			return nil
		}
	}
	var out []binding.Binding
	if _, ok := h["j"]; ok {
		out = append(out,
			adv(groupNav, 90, "j/k", "move", h["j"].Key.Keys(), step("j", "g"), func() bool { return len(l.bulkChoices()) > 1 }),
			hid(step("k", "G"), nil, h["k"].Key.Keys()...),
			hid(h["g"].Handler, nil, h["g"].Key.Keys()...),
			hid(h["G"].Handler, nil, h["G"].Key.Keys()...),
			adv(groupAct, 95, "enter", "choose", []string{"enter"}, func() tea.Cmd {
				if c, ok := ch.Selected(); ok {
					return l.chooseBulk(c)
				}
				return nil
			}, nil))
	}
	return append(out, adv(groupAct, 80, "esc", "cancel", []string{"esc"}, l.closeBulk, nil))
}

// resultLines is the results view body: one line per planned row.
func (l *ListScreen) resultLines() []string {
	st := l.bulk
	lines := make([]string, 0, len(st.rows))
	for _, r := range st.rows {
		who := safe(r.ID)
		if n := safe(r.Name); n != "" {
			who = n + " (" + who + ")"
		}
		lines = append(lines, fmt.Sprintf("#%d  %s  %s", r.Index+1, who, safe(r.Outcome)))
	}
	return lines
}

func (l *ListScreen) resultBudget() int { return max(l.height-6, 1) }

func (l *ListScreen) resultMax() int { return max(len(l.bulk.rows)-l.resultBudget(), 0) }

func (l *ListScreen) scrollResult(d int) func() tea.Cmd {
	return func() tea.Cmd {
		st := l.bulk
		st.scroll = min(max(st.scroll+d, 0), l.resultMax())
		return nil
	}
}

func (l *ListScreen) failedIDs() []string {
	var ids []string
	for _, r := range l.bulk.rows {
		if !r.OK {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func (l *ListScreen) bulkResultBindings() []binding.Binding {
	scrollable := func() bool { return l.resultMax() > 0 }
	page := max(l.resultBudget()-1, 1)
	return []binding.Binding{
		adv(groupNav, 90, "j/k", "scroll", []string{"j", "down"}, l.scrollResult(1), scrollable),
		hid(l.scrollResult(-1), scrollable, "k", "up"),
		hid(l.scrollResult(page), scrollable, "pgdown", "ctrl+d"),
		hid(l.scrollResult(-page), scrollable, "pgup", "ctrl+u"),
		hid(func() tea.Cmd { l.bulk.scroll = l.resultMax(); return nil }, scrollable, "G"),
		hid(func() tea.Cmd { l.bulk.scroll = 0; return nil }, scrollable, "g"),
		adv(groupAct, 70, "y", "copy failed IDs", []string{"y"}, func() tea.Cmd {
			ids := l.failedIDs()
			flash := CopyToClipboard(strings.Join(ids, "\n")).Flash(fmt.Sprintf("Copied %d failed IDs", len(ids)))
			return func() tea.Msg { return flash }
		}, func() bool { return len(l.failedIDs()) > 0 }),
		adv(groupAct, 80, "esc", "close", []string{"esc"}, l.closeBulk, nil),
	}
}

// bulkView renders the batch flow in place of the table.
func (l *ListScreen) bulkView() string {
	st := l.bulk
	w := max(l.width, 20)
	out := []string{l.titleLine()}
	n := len(st.ids)
	what := fmt.Sprintf("%d marked %s", n, l.noun())
	switch st.phase {
	case bulkChoose:
		out = append(out, style.Subtitle.Render(fit("Actions for "+what, w)))
		st.chooser.Width, st.chooser.Height = w, max(l.height-len(out), 1)
		out = append(out, st.chooser.View())
	case bulkPicking, bulkPreview:
		out = append(out, l.spinner.View()+" "+fit("Reviewing "+safe(st.label())+" for "+what+style.Glyphs().Ellipsis, w-2))
	case bulkConfirm:
		out = append(out, style.Subtitle.Render(fit(safe(st.label())+": "+what+" "+style.Glyphs().Sep+" profile "+safe(profileOf(l.session))+" "+style.Glyphs().Sep+" list order, frozen at review", w)))
		st.confirm.SetSize(w, max(l.height-len(out)-1, 6))
		out = append(out, st.confirm.View())
	case bulkRun:
		out = append(out, l.spinner.View()+" "+fit("Running "+safe(st.label())+" on "+what+style.Glyphs().Ellipsis+" do not leave (ctrl+c quits now)", w-2))
	case bulkResult:
		ok, bad := 0, 0
		for _, r := range st.rows {
			if r.OK {
				ok++
			} else {
				bad++
			}
		}
		out = append(out, style.Subtitle.Render(fit(fmt.Sprintf("%s: %d ok, %d not ok of %d (%s)", safe(st.label()), ok, bad, len(st.rows), statusWordOverall(st.status)), w)))
		if st.message != "" {
			out = append(out, style.Help.Render(fit(st.message, w)))
		}
		if bad > 0 {
			out = append(out, style.Help.Render(fit("Not-ok rows stay marked. A plans a retry as a new plan; nothing re-runs by itself.", w)))
		}
		lines := l.resultLines()
		budget := l.resultBudget()
		if l.height <= 0 {
			budget = len(lines)
		}
		end := min(st.scroll+budget, len(lines))
		for _, ln := range lines[min(st.scroll, end):end] {
			out = append(out, fit(ln, w))
		}
		if end < len(lines) || st.scroll > 0 {
			out = append(out, style.Help.Render(fit(fmt.Sprintf("rows %d-%d of %d", st.scroll+1, end, len(lines)), w)))
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func statusWordOverall(s string) string {
	switch s {
	case "partial":
		return "partly applied"
	case "failed":
		return "failed"
	}
	return statusWord(s)
}
