package style

import (
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// PlainSpinner is sp, or in plain mode one static frame: nothing animates or
// gets re-announced by a screen reader.
func PlainSpinner(sp spinner.Spinner) spinner.Spinner {
	if Plain() {
		return spinner.Spinner{Frames: []string{"*"}, FPS: sp.FPS}
	}
	return sp
}

// SpinTick starts m's animation, or in plain mode nothing: with no tick there
// is no TickMsg to chain, so a busy screen redraws only on real results.
func SpinTick(m spinner.Model) tea.Cmd {
	if Plain() {
		return nil
	}
	return m.Tick
}
