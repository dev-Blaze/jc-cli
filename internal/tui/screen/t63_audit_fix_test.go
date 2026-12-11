package screen

import (
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	tea "github.com/charmbracelet/bubbletea"
)

// A typed policy name is work: Dirty is true, and esc/ctrl+o ask before leaving.
func TestT63AppleNameOnlyDraftAsksBeforeLeaving(t *testing.T) {
	for _, k := range []string{"esc", "ctrl+o"} {
		s := NewAppleMDMPayloadsAuthoringScreen(apple_mdm.Payload{})
		if s.Dirty() {
			t.Fatal("empty name reported dirty")
		}
		s.name.SetValue("x")
		if !s.Dirty() {
			t.Fatal("typed name not dirty")
		}
		typ := tea.KeyEsc
		if k == "ctrl+o" {
			typ = tea.KeyCtrlO
		}
		s.Update(tea.KeyMsg{Type: typ})
		if !s.Confirming() {
			t.Errorf("%s left a name-only draft without asking", k)
		}
	}
}
