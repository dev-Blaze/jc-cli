package screen

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

// confirmRecipeRun drives the run screen through its explicit confirmation:
// Enter opens it, the typed phrase (when the class demands one) is entered,
// then lowercase y. It returns the command the final key produced.
func confirmRecipeRun(s *RecipeRunScreen) tea.Cmd {
	s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.confirm != nil && s.confirm.Phase() == component.PhaseTyping {
		s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s.recipe.Name)})
		s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	return cmd
}

func paramErr(s *RecipeParamFormScreen) string { return strings.Join(s.errs, "\n") }
