package cmd

import (
	"sync/atomic"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

// tuiTerminalPlan is what the TUI asks of the terminal. It is plain data so
// tests can check it without starting a program or touching a terminal.
type tuiTerminalPlan struct {
	AltScreen bool
	Mouse     bool // wheel and click selection; off by default, it takes over text selection
}

// tuiTerminalPlanFromConfig reads the recognized settings (tui.mouse).
func tuiTerminalPlanFromConfig() tuiTerminalPlan {
	return tuiTerminalPlan{AltScreen: true, Mouse: config.TUIMouse()}
}

// options turns the plan into Bubble Tea options. The last two are always
// present: one remembers the program for title updates, one is the filter that
// sets the title and restores the terminal after ctrl+z.
func (p tuiTerminalPlan) options() []tea.ProgramOption {
	var opts []tea.ProgramOption
	if p.AltScreen {
		opts = append(opts, tea.WithAltScreen())
	}
	if p.Mouse {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	return append(opts, rememberTUIProgram, tea.WithFilter(filterTUITerminal))
}

func tuiProgramOptions() []tea.ProgramOption { return tuiTerminalPlanFromConfig().options() }

var (
	tuiTerminal atomic.Pointer[tui.Terminal]
	tuiProgram  atomic.Pointer[tea.Program]
)

// rememberTUIProgram is a ProgramOption that only records the program, so the
// title can be posted back to it without another edit to the launcher.
func rememberTUIProgram(p *tea.Program) { tuiProgram.Store(p) }

func sendToTUIProgram(msg tea.Msg) {
	if p := tuiProgram.Load(); p != nil {
		p.Send(msg)
	}
}

func filterTUITerminal(m tea.Model, msg tea.Msg) tea.Msg {
	if t := tuiTerminal.Load(); t != nil {
		return t.Filter(m, msg)
	}
	return msg
}

// installTUITerminal wires window title, ctrl+z/resume and (when tui.mouse is
// on) pointer coordinates into app. Call it once per App, after the screens'
// hooks and before tea.NewProgram; a session switch that builds a new App calls
// it again for that App.
func installTUITerminal(app *tui.App) {
	tuiTerminal.Store(app.InstallTerminal(tui.TerminalOptions{
		Mouse:   config.TUIMouse(),
		Suspend: tui.SuspendSupported(),
		Send:    sendToTUIProgram,
	}))
}
