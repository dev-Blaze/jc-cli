package screen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// recipeParamField holds the editable state for one recipe parameter.
type recipeParamField struct {
	def   recipe.Parameter
	input textinput.Model
}

// RecipeParamFormScreen is the wizard-style parameter collector for a recipe.
// On submit, it validates via recipe.ResolveParams and pushes the run screen.
type RecipeParamFormScreen struct {
	recipe   *recipe.Recipe
	fields   []recipeParamField
	focused  int
	planMode bool
	errs     []string
	width    int
	height   int
	pg       t53Pager
}

// NewRecipeParamFormScreen creates the param form for a recipe.
func NewRecipeParamFormScreen(r *recipe.Recipe) *RecipeParamFormScreen {
	s := &RecipeParamFormScreen{recipe: r}

	for _, p := range r.Parameters {
		ti := textinput.New()
		ti.CharLimit = 256
		if p.Default != "" {
			ti.SetValue(p.Default)
		}
		ti.Placeholder = p.Description
		s.fields = append(s.fields, recipeParamField{def: p, input: ti})
	}

	if len(s.fields) > 0 {
		s.fields[0].input.Focus()
	}
	s.pg.src = s.staticLines
	return s
}

func (s *RecipeParamFormScreen) Title() string {
	return "Configure: " + safe(s.recipe.Name)
}

// TextInputActive: with parameters a field has focus and letters are text; with
// none the screen is a plain review prompt and the global keys apply.
func (s *RecipeParamFormScreen) TextInputActive() bool {
	return len(s.fields) > 0
}

// Dirty is true once a value differs from its default: leaving would drop it.
func (s *RecipeParamFormScreen) Dirty() bool {
	for _, f := range s.fields {
		if f.input.Value() != f.def.Default {
			return true
		}
	}
	return false
}

// SetSession implements session.Consumer; execution is checked on the run screen.
func (s *RecipeParamFormScreen) SetSession(*session.Session) {}

func (s *RecipeParamFormScreen) Init() tea.Cmd { return nil }

// focusField sets focus on fields[i], blurring all others.
func (s *RecipeParamFormScreen) focusField(i int) {
	for j := range s.fields {
		if j == i {
			s.fields[j].input.Focus()
		} else {
			s.fields[j].input.Blur()
		}
	}
	s.focused = i
}

func (s *RecipeParamFormScreen) move(d int) tea.Cmd {
	if n := len(s.fields); n > 0 {
		s.focusField(((s.focused+d)%n + n) % n)
	}
	return nil
}

func (s *RecipeParamFormScreen) Bindings() []binding.Binding {
	many := func() bool { return len(s.fields) > 1 }
	bs := []binding.Binding{
		adv(groupNav, 90, "tab", "next", []string{"tab", "down"}, func() tea.Cmd { return s.move(1) }, many),
		adv(groupNav, 80, "shift+tab", "prev", []string{"shift+tab", "up"}, func() tea.Cmd { return s.move(-1) }, many),
		adv(groupAct, 100, "enter", "review", []string{"enter"}, s.submit, nil),
		adv(groupAct, 70, "ctrl+p", "plan only", []string{"ctrl+p"}, func() tea.Cmd { s.planMode = !s.planMode; return nil }, nil),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil),
	}
	if len(s.fields) == 0 {
		bs = append(bs, s.pg.bindings()...)
	}
	return bs
}

func (s *RecipeParamFormScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		s.pg.resize(msg.Width, msg.Height)
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(msg); ok {
			return s, cmd
		}
		// Forward to the focused text input.
		if len(s.fields) > 0 {
			var cmd tea.Cmd
			s.fields[s.focused].input, cmd = s.fields[s.focused].input.Update(msg)
			return s, cmd
		}
	}
	return s, nil
}

// validate checks every field and returns all problems at once.
func (s *RecipeParamFormScreen) validate() (map[string]string, []string) {
	params := make(map[string]string, len(s.fields))
	var errs []string
	for _, f := range s.fields {
		v := strings.TrimSpace(f.input.Value())
		if v == "" {
			continue
		}
		switch f.def.Type {
		case "int":
			if _, err := strconv.Atoi(v); err != nil {
				errs = append(errs, fmt.Sprintf("parameter %q must be an integer, got %q", f.def.Name, v))
				continue
			}
		case "bool":
			switch strings.ToLower(v) {
			case "true", "false", "1", "0", "yes", "no":
			default:
				errs = append(errs, fmt.Sprintf("parameter %q must be a boolean (true/false), got %q", f.def.Name, v))
				continue
			}
		}
		params[f.def.Name] = v
	}
	return params, errs
}

// submit validates input and pushes the run screen (or plan preview).
func (s *RecipeParamFormScreen) submit() tea.Cmd {
	params, errs := s.validate()
	if len(errs) == 0 {
		// ResolveParams applies defaults and checks required fields.
		if _, err := s.recipe.ResolveParams(params); err != nil {
			errs = append(errs, err.Error())
		} else if err := recipe.CheckNotStandIn(s.recipe.Name, s.recipe); err != nil {
			// A built-in that only stands in for the user's broken file of the same
			// name must not run (LoadAll dropped the broken file; its stderr warning
			// is hidden behind the TUI's alternate screen).
			errs = append(errs, err.Error())
		}
	}
	s.errs = errs
	if len(errs) > 0 {
		return nil
	}
	r, planMode := s.recipe, s.planMode
	return func() tea.Msg {
		return tui.PushScreenMsg{Screen: NewRecipeRunScreen(r, params, planMode)}
	}
}

// staticLines is the body of a recipe with no parameters.
func (s *RecipeParamFormScreen) staticLines() []string {
	lines := s.headLines()
	lines = append(lines, style.DimRow.Render("  (no parameters)"))
	return append(lines, s.tailLines()...)
}

func (s *RecipeParamFormScreen) headLines() []string {
	var out []string
	if d := strings.TrimSpace(s.recipe.Description); d != "" {
		out = append(out, style.DimRow.Render(safe(d)), "")
	}
	return out
}

// tailLines: step names only. Commands depend on the values, so they appear on
// the review screen, resolved, with their class.
func (s *RecipeParamFormScreen) tailLines() []string {
	var out []string
	if len(s.recipe.Steps) > 0 {
		out = append(out, "", style.Category.Render("Steps"))
		for i, st := range s.recipe.Steps {
			cond := ""
			if st.When != "" {
				cond = " (conditional)"
			}
			out = append(out, style.DimRow.Render(fmt.Sprintf("  %d. %s%s", i+1, safe(st.Name), cond)))
		}
		out = append(out, style.DimRow.Render("  Commands and classes are shown on the next screen."))
	}
	return out
}

// fixedLines are pinned below the scrolling part: plan-mode chip and errors.
func (s *RecipeParamFormScreen) fixedLines() []string {
	var out []string
	if s.planMode {
		out = append(out, style.FilterChip.Render("plan only: nothing runs"))
	}
	for _, e := range s.errs {
		for _, l := range wrapCells("  "+safe(e), max(s.width, 20)) {
			out = append(out, style.Error.Render(l))
		}
	}
	return out
}

func (s *RecipeParamFormScreen) View() string {
	if len(s.fields) == 0 {
		fixed := s.fixedLines()
		s.pg.h = max(s.height-len(fixed), 1)
		if s.height <= 0 {
			s.pg.h = 0
		}
		return strings.Join(append([]string{s.pg.view()}, fixed...), "\n")
	}
	lines := s.headLines()
	focus := 0
	for i, f := range s.fields {
		label := safe(f.def.Name)
		if f.def.Required {
			label += " *"
		}
		if f.def.Type != "" && f.def.Type != "string" {
			label += fmt.Sprintf(" (%s)", safe(f.def.Type))
		}
		labelStyle, marker := style.ResourceName, "  "
		if i == s.focused {
			// The marker is text so focus survives mono and ASCII rendering.
			labelStyle, marker = style.SelectedRow, style.Glyphs().Focus+" "
			focus = len(lines) + 1
		}
		lines = append(lines, labelStyle.Render(marker+label), "    "+f.input.View())
		if f.def.Description != "" {
			lines = append(lines, "    "+style.DimRow.Render(safe(f.def.Description)))
		}
	}
	lines = append(lines, s.tailLines()...)
	fixed := s.fixedLines()
	// Wrap each logical line to the width first so the focus line index is in
	// wrapped coordinates and the window never overflows.
	var wrapped []string
	focusW := 0
	for i, l := range lines {
		if i == focus {
			focusW = len(wrapped)
		}
		for _, row := range strings.Split(l, "\n") { // a styled heading may be two rows
			if s.width > 0 {
				wrapped = append(wrapped, wrapCells(row, s.width)...)
			} else {
				wrapped = append(wrapped, row)
			}
		}
	}
	budget := 0
	if s.height > 0 {
		budget = max(s.height-len(fixed), 1)
	}
	out := windowLines(wrapped, focusW, budget)
	return strings.Join(append(out, fixed...), "\n")
}
