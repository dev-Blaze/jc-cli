package tui

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

// Screen is a navigable TUI view.
type Screen interface {
	tea.Model
	Title() string
}

// NavStack manages a stack of screens with browser-like navigation.
type navFrame struct {
	screen Screen
	scope  FrameScope
	help   bool
}

type NavStack struct {
	frames []navFrame
}

// Push adds a new screen to the stack.
func (n *NavStack) Push(s Screen) {
	n.frames = append(n.frames, navFrame{screen: s})
}

// Pop removes the top screen and returns it. Returns nil if only one screen remains.
func (n *NavStack) Pop() Screen {
	if len(n.frames) <= 1 {
		return nil
	}
	top := n.frames[len(n.frames)-1].screen
	n.frames = n.frames[:len(n.frames)-1]
	return top
}

// Current returns the active screen, or nil if the stack is empty.
func (n *NavStack) Current() Screen {
	if len(n.frames) == 0 {
		return nil
	}
	return n.frames[len(n.frames)-1].screen
}

// Replace replaces the current screen with a new one.
func (n *NavStack) Replace(s Screen) {
	if len(n.frames) == 0 {
		n.Push(s)
		return
	}
	n.frames[len(n.frames)-1] = navFrame{screen: s}
}

// Breadcrumbs returns the title trail from the stack.
func (n *NavStack) Breadcrumbs() []string {
	titles := make([]string, len(n.frames))
	for i, frame := range n.frames {
		titles[i] = frame.screen.Title()
	}
	return titles
}

// Depth returns the number of screens on the stack.
func (n *NavStack) Depth() int {
	return len(n.frames)
}

// TextInputScreen is an optional interface for screens with text input.
// When TextInputActive returns true, the app skips single-key shortcuts
// (q to quit, ? for help) so they can be typed into form fields.
type TextInputScreen interface {
	TextInputActive() bool
}

// Navigation messages for the app to handle.

type helpPushMsg struct{ screen Screen }

// PushScreenMsg tells the app to push a new screen.
type PushScreenMsg struct {
	Screen Screen
}

// PopScreenMsg tells the app to go back.
type PopScreenMsg struct{}

// ReplaceScreenMsg tells the app to replace the current screen.
type ReplaceScreenMsg struct {
	Screen Screen
}

// FlashMsg shows a transient message in the status bar.
type FlashMsg struct {
	Text     string
	Severity component.Severity
}

// ClearFlashMsg clears the flash message. Epoch, when set, is the session epoch
// that scheduled the clear; another session's clear is ignored.
type ClearFlashMsg struct{ ID, Epoch uint64 }

// RefreshListMsg tells a list screen to re-fetch its data after a mutation.
type RefreshListMsg struct{}
