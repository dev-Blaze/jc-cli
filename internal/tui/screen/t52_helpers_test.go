package screen

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
)

// t52KeyMsg builds a key message from a bubbletea key name, including the ctrl
// chords the Windows forms use.
func t52KeyMsg(s string) tea.KeyMsg {
	named := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
		"backspace": tea.KeyBackspace, "ctrl+s": tea.KeyCtrlS, "ctrl+d": tea.KeyCtrlD,
		"ctrl+n": tea.KeyCtrlN, "ctrl+o": tea.KeyCtrlO, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp,
		" ": tea.KeySpace,
	}
	if s == " " {
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}} // a terminal sends the rune too
	}
	if k, ok := named[s]; ok {
		return tea.KeyMsg{Type: k}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// t52Run executes a command chain, feeds every answer back into m, and returns
// everything the screen emitted (navigation, flashes, results). Ticks and
// cursor blinks are dropped: following them loops forever.
func t52Run(m tea.Model, c tea.Cmd) []tea.Msg {
	var seen []tea.Msg
	queue := []tea.Cmd{c}
	for steps := 0; len(queue) > 0 && steps < 80; steps++ {
		next := queue[0]
		queue = queue[1:]
		msg := execCmd(next, 300*time.Millisecond)
		if t := fmt.Sprintf("%T", msg); strings.HasPrefix(t, "cursor.") || strings.HasPrefix(t, "textinput.") || strings.HasPrefix(t, "spinner.") {
			continue
		}
		switch msg := msg.(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			seen = append(seen, msg)
			switch msg.(type) {
			case tui.PushScreenMsg, tui.PopScreenMsg, tui.FlashMsg:
				continue // navigation is the shell's; the screen has no use for it
			}
			_, nc := m.Update(msg)
			queue = append(queue, nc)
		}
	}
	return seen
}

func t52Key(m tea.Model, k string) []tea.Msg {
	_, c := m.Update(t52KeyMsg(k))
	return t52Run(m, c)
}

func t52Type(m tea.Model, text string) {
	for _, r := range text {
		t52Key(m, string(r))
	}
}

// t52Push is the screen a key asked the shell to push, or nil.
func t52Push(msgs []tea.Msg) tui.Screen {
	for _, m := range msgs {
		if p, ok := m.(tui.PushScreenMsg); ok {
			return p.Screen
		}
	}
	return nil
}

func t52Popped(msgs []tea.Msg) bool {
	for _, m := range msgs {
		if _, ok := m.(tui.PopScreenMsg); ok {
			return true
		}
	}
	return false
}

// t52Flash is the text of the first flash, or "".
func t52Flash(msgs []tea.Msg) string {
	for _, m := range msgs {
		if f, ok := m.(tui.FlashMsg); ok {
			return f.Text
		}
	}
	return ""
}
