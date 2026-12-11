package screen

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// recipeLoader loads the set of available recipes. Overridable for tests.
var recipeLoader = func() ([]*recipe.Recipe, error) {
	return recipe.LoadAll()
}

// builtInLoader is used to distinguish user vs built-in recipes in the list.
// Overridable for tests.
var builtInLoader = func() ([]*recipe.Recipe, error) {
	return recipe.LoadBuiltIn()
}

// RecipeListScreen displays the merged built-in + user recipe catalog.
type RecipeListScreen struct {
	all         []*recipe.Recipe
	userRecipes map[string]bool // name → true for user-authored
	pl          *component.PickList[*recipe.Recipe]
	width       int
	height      int
	err         string
	loaded      bool

	// confirmPrompt is non-empty when the screen is asking the operator to
	// confirm a one-off local action (currently: "save builtin X as user copy
	// before editing?"). Lowercase y runs confirmAction; n or esc dismisses; any
	// other key is inert. It is a local file write, not a tenant write.
	confirmPrompt string
	confirmAction func() (tea.Model, tea.Cmd)
}

// NewRecipeListScreen creates a recipe list screen.
func NewRecipeListScreen() *RecipeListScreen {
	s := &RecipeListScreen{}
	s.pl = component.NewPickList(component.PickListOptions[*recipe.Recipe]{
		ID:     func(r *recipe.Recipe) string { return r.Name },
		Search: func(r *recipe.Recipe) string { return r.Name + " " + r.Description + " " + strings.Join(r.Tags, " ") },
		Row:    s.row,
		Noun:   "recipes",
		Specs: []component.Column{
			{Key: "name", Title: "Name", MinWidth: 12, Flex: 2},
			{Key: "source", Title: "Source", MinWidth: 7},
			{Key: "params", Title: "Params", MinWidth: 6, Align: component.AlignRight, Sort: component.SortNumber},
			{Key: "steps", Title: "Steps", MinWidth: 5, Align: component.AlignRight, Sort: component.SortNumber},
			{Key: "tags", Title: "Tags", MinWidth: 6, Flex: 1},
			{Key: "description", Title: "Description", MinWidth: 10, Flex: 3},
		},
	})
	s.pl.Loading = true
	return s
}

func (s *RecipeListScreen) row(r *recipe.Recipe) json.RawMessage {
	src := "builtin"
	if s.userRecipes[r.Name] {
		src = "user"
	}
	b, _ := json.Marshal(map[string]any{
		"name": safe(r.Name), "source": src, "params": len(r.Parameters), "steps": len(r.Steps),
		"tags": safe(strings.Join(r.Tags, ",")), "description": safe(r.Description),
	})
	return b
}

func (s *RecipeListScreen) Title() string { return "Recipes" }

// SetSession implements session.Consumer; local recipe editing remains available.
func (s *RecipeListScreen) SetSession(*session.Session) {}

// TextInputActive covers the filter prompt, where letters are text. The save-as-copy
// prompt is a confirmation (Confirming), not text.
func (s *RecipeListScreen) TextInputActive() bool { return s.pl.Filtering() }

// Confirming reports the save-as-copy prompt, which owns the next key.
func (s *RecipeListScreen) Confirming() bool { return s.confirmPrompt != "" }

func (s *RecipeListScreen) Init() tea.Cmd {
	s.loadRecipes()
	return nil
}

// loadRecipes pulls the full catalog and marks which entries are user-authored.
func (s *RecipeListScreen) loadRecipes() {
	s.err = ""
	s.pl.Err = nil
	all, err := recipeLoader()
	if err != nil {
		s.err = err.Error()
		s.pl.Err = err
		s.pl.Loading = false
		return
	}
	builtin, _ := builtInLoader()

	builtInNames := make(map[string]bool, len(builtin))
	for _, r := range builtin {
		builtInNames[r.Name] = true
	}

	// A recipe is user-authored when it either is not built-in, or is a
	// built-in overridden by a user file. LoadAll doesn't preserve source
	// info, so we infer: names that appear in user dir (== not-builtin OR
	// override) are treated as user. For the override case, we conservatively
	// treat overrides as user-authored to enable edit/delete semantics.
	userDir, _ := recipe.LoadFromDir(recipe.RecipesDir())
	userNames := make(map[string]bool, len(userDir))
	for _, r := range userDir {
		userNames[r.Name] = true
	}

	sorted := append([]*recipe.Recipe(nil), all...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	s.all = sorted
	s.userRecipes = make(map[string]bool, len(all))
	for _, r := range all {
		s.userRecipes[r.Name] = userNames[r.Name] || !builtInNames[r.Name]
	}
	s.pl.Loading = false
	s.pl.SetItems(sorted)
	s.loaded = true
}

func (s *RecipeListScreen) size() {
	s.pl.Width, s.pl.Height = s.width, s.height
}

// Bindings are the keys of the current mode. The PickList owns movement,
// filtering and Enter; this screen adds new, edit and reload.
func (s *RecipeListScreen) Bindings() []binding.Binding {
	if s.confirmPrompt != "" {
		return []binding.Binding{
			adv(groupAct, 100, "y", "save copy", []string{"y"}, func() tea.Cmd { return s.answer(true) }, nil),
			adv(groupAct, 90, "n/esc", "cancel", []string{"n", "esc"}, func() tea.Cmd { return s.answer(false) }, nil),
		}
	}
	bs := t53PickBindings(s.pl, func(r *recipe.Recipe) string { return r.Name }, s.all)
	if s.pl.Filtering() {
		return bs
	}
	_, ok := s.pl.Selected()
	bs = append(bs,
		adv(groupAct, 80, "n", "new", []string{"n"}, func() tea.Cmd { return s.cmd(s.startNewRecipe()) }, nil),
		adv(groupAct, 75, "e", "edit", []string{"e"}, func() tea.Cmd { return s.cmd(s.editSelected()) }, func() bool { return ok }),
		adv(groupNav, 40, "r", "reload", []string{"r"}, func() tea.Cmd {
			s.loadRecipes()
			return flashCmd("Recipes reloaded", component.Info)
		}, nil),
	)
	if !s.pl.Filtering() && s.pl.Filter() == "" {
		bs = append(bs, adv(groupNav, 30, "esc", "back", []string{"esc"}, popCmd, nil))
	}
	return bs
}

// cmd lets a handler that returns (model, cmd) serve as a binding handler.
func (s *RecipeListScreen) cmd(_ tea.Model, c tea.Cmd) tea.Cmd { return c }

func (s *RecipeListScreen) answer(yes bool) tea.Cmd {
	action := s.confirmAction
	s.confirmPrompt, s.confirmAction = "", nil
	if yes && action != nil {
		_, c := action()
		return c
	}
	return nil
}

func (s *RecipeListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		s.size()
		return s, nil

	case editorFinishedMsg:
		return s.handleEditorFinished(msg)

	case component.PickListEvent[*recipe.Recipe]:
		if msg.Kind == component.PickListEnter {
			return s.open(msg.Item)
		}
		return s, nil

	case tea.MouseMsg:
		if s.confirmPrompt == "" { // the prompt owns input until answered
			t62PickMouse(s.pl, msg, 0)
		}
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(msg); ok {
			return s, cmd
		}
		if s.confirmPrompt != "" {
			return s, nil
		}
		if s.pl.Filtering() {
			return s, s.pl.Update(msg)
		}
	}
	return s, nil
}

// handleEditorFinished re-validates the edited file, reloads the catalog so
// the list reflects the new recipe (or the now-valid edits), and surfaces
// parse/validation errors as a flash. The file is left on disk in both success
// and failure paths: the operator's work is never deleted over a typo.
func (s *RecipeListScreen) handleEditorFinished(msg editorFinishedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		return s, func() tea.Msg {
			return tui.FlashMsg{Text: safe(fmt.Sprintf("Editor exited with error: %v", msg.err)), Severity: component.Warn}
		}
	}
	flashText, sev := validateEditedFile(msg.path), component.Warn
	if flashText == "" {
		flashText, sev = fmt.Sprintf("Saved %s", filepath.Base(msg.path)), component.Success
	}
	s.loadRecipes()
	return s, func() tea.Msg { return tui.FlashMsg{Text: safe(flashText), Severity: sev} }
}

// startNewRecipe writes the starter template to RecipesDir() under a
// unique untitled-*.yaml filename and hands the file to $EDITOR. After
// the editor returns, handleEditorFinished re-parses, validates, and
// reloads the catalog so the new recipe appears in the list.
func (s *RecipeListScreen) startNewRecipe() (tea.Model, tea.Cmd) {
	path, err := writeStarterRecipe()
	if err != nil {
		return s, func() tea.Msg {
			return tui.FlashMsg{Text: safe(fmt.Sprintf("Could not create recipe: %v", err)), Severity: component.Warn}
		}
	}
	return s, execEditor(path)
}

// editSelected opens the currently-highlighted recipe in $EDITOR. For
// user-authored recipes it edits the file in place; for built-ins, we
// can't edit the embedded source, so prompt to save a user copy first
// — the operator's choice keeps the path explicit instead of silently
// shadowing a builtin.
func (s *RecipeListScreen) editSelected() (tea.Model, tea.Cmd) {
	selected, ok := s.pl.Selected()
	if !ok {
		return s, nil
	}
	if s.userRecipes[selected.Name] {
		path := userRecipeFile(selected.Name)
		if path == "" {
			return s, func() tea.Msg {
				return tui.FlashMsg{Text: safe(fmt.Sprintf("Could not locate %q in %s", selected.Name, recipe.RecipesDir())), Severity: component.Warn}
			}
		}
		return s, execEditor(path)
	}
	// Builtin: queue a save-as-copy confirmation. The deferred action
	// runs MarshalYAML → write → edit when the operator presses 'y'.
	s.confirmPrompt = fmt.Sprintf("Save %q as user copy before editing? [y/N]", safe(selected.Name))
	s.confirmAction = func() (tea.Model, tea.Cmd) {
		path, err := saveBuiltinAsUserCopy(selected)
		if err != nil {
			return s, func() tea.Msg {
				return tui.FlashMsg{Text: safe(fmt.Sprintf("Could not save user copy: %v", err)), Severity: component.Warn}
			}
		}
		return s, execEditor(path)
	}
	return s, nil
}

// open pushes the param-form screen for the chosen recipe.
func (s *RecipeListScreen) open(selected *recipe.Recipe) (tea.Model, tea.Cmd) {
	return s, func() tea.Msg {
		return tui.PushScreenMsg{Screen: NewRecipeParamFormScreen(selected)}
	}
}

func (s *RecipeListScreen) View() string {
	if s.width <= 0 || s.height <= 0 {
		// Unsized (tests, first frame): give the list a conservative size.
		s.pl.Width, s.pl.Height = 100, defaultWindowBudget
	} else {
		s.size()
	}
	view := s.pl.View()
	if s.confirmPrompt == "" {
		return view
	}
	// The prompt replaces the first line so the list below keeps its size.
	prompt := style.SectionHeader.Render(t53Truncate(safe(s.confirmPrompt), s.width))
	if i := strings.Index(view, "\n"); i >= 0 {
		return prompt + view[i:]
	}
	return prompt
}
