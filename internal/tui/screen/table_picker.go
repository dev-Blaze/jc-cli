package screen

import (
	"sort"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// TablePickerScreen lets the user select a System Insights osquery table.
// The names are a PickList, so the filter is a real text input: while it has
// focus q, H, ? and j/k are letters, and the shell does not treat them as keys.
type TablePickerScreen struct {
	entry         tui.ResourceEntry
	list          *component.PickList[string]
	width, height int
}

// NewTablePickerScreen creates a table picker for system insights.
func NewTablePickerScreen(entry tui.ResourceEntry, tables []string) *TablePickerScreen {
	sorted := make([]string, len(tables))
	copy(sorted, tables)
	sort.Strings(sorted)

	pl := component.NewPickList(component.PickListOptions[string]{
		ID:     func(n string) string { return n },
		Search: func(n string) string { return n },
		Render: func(n string) string { return n },
		Noun:   "tables",
	})
	pl.SetItems(sorted)
	return &TablePickerScreen{entry: entry, list: pl}
}

func (t *TablePickerScreen) Title() string { return "System Insights" }

func (t *TablePickerScreen) Init() tea.Cmd { return nil }

// TextInputActive is true while the filter has focus, so the shell leaves every
// printable key (and ctrl+o, H, q, ?) to the text.
func (t *TablePickerScreen) TextInputActive() bool { return t.list.Filtering() }

// HelpKeys is the legacy hint string, derived from Bindings.
func (t *TablePickerScreen) HelpKeys() string { return hints(t.Bindings()) }

// Bindings are the list's own keys, with Enter opening the table (also straight
// from the filter) and esc leaving once there is no filter to clear.
func (t *TablePickerScreen) Bindings() []binding.Binding {
	open := func() tea.Cmd { return t.selectTable() }
	has := func() bool { _, ok := t.list.Selected(); return ok }
	var out []binding.Binding
	for _, b := range t.list.Bindings() {
		if len(b.Key.Keys()) > 0 && b.Key.Keys()[0] == "enter" {
			// One Enter opens the focused table, also straight from the filter.
			b.Handler, b.Key = open, adv(groupNav, 0, "enter", "open", []string{"enter"}, nil, nil).Key
			b.Enabled, b.Priority, b.Group = has, 90, groupNav
		}
		out = append(out, b)
	}
	return append(out, hid(popCmdFn, func() bool { return !t.list.Filtering() && t.list.Filter() == "" }, "esc"))
}

func (t *TablePickerScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		t.width, t.height = m.Width, m.Height
		return t, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(t.Bindings()).Dispatch(m); ok {
			return t, cmd
		}
		// Anything left is text for the filter (or ignored when it is closed).
		return t, t.list.Update(m)
	}
	return t, nil
}

func (t *TablePickerScreen) selectTable() tea.Cmd {
	tableName, ok := t.list.Selected()
	if !ok {
		return nil
	}
	entry := t.entry
	entry.ListEndpoint = "/systeminsights/" + tableName
	entry.DisplayName = "System Insights: " + tableName
	entry.Schema.DefaultFields = nil // Tables have varying columns.

	return func() tea.Msg {
		return tui.PushScreenMsg{Screen: NewListScreen(entry)}
	}
}

func (t *TablePickerScreen) View() string {
	w, h := t58Size(t.width, t.height)
	t.list.Width, t.list.Height = w, max(h-1, 0)
	head := style.Subtitle.Render(cellTrunc("Select a System Insights table", w))
	return head + "\n" + t.list.View()
}
