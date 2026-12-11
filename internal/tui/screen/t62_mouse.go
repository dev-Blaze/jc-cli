package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

// t62PickMouse applies a pointer event to an embedded PickList. The shell has
// already made m local to this screen's View; top is the number of lines the
// View draws above pl.View(). The wheel moves the selection and a left press
// selects the row under it. It never opens, copies or runs anything, so it
// returns no command: Enter stays the only way to act. While the filter has
// focus the text owns input and the pointer is ignored. Callers must not call
// it while a modal, confirmation, loading or error state is on screen.
func t62PickMouse[T any](pl *component.PickList[T], m tea.MouseMsg, top int) {
	if m.Action != tea.MouseActionPress || pl.Filtering() {
		return
	}
	switch m.Button {
	case tea.MouseButtonWheelUp:
		pl.Wheel(-tui.MouseWheelStep)
	case tea.MouseButtonWheelDown:
		pl.Wheel(tui.MouseWheelStep)
	case tea.MouseButtonLeft:
		pl.SelectAt(m.X, m.Y-top)
	}
}
