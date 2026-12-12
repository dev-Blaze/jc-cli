package tui

import "github.com/charmbracelet/bubbles/key"

// NavigationKeys are used on screens with selectable lists.
type NavigationKeys struct {
	Up     key.Binding
	Down   key.Binding
	Enter  key.Binding
	Top    key.Binding
	Bottom key.Binding
}

var NavKeyMap = NavigationKeys{
	Up: key.NewBinding(
		key.WithKeys("up", "k"),
		key.WithHelp("k/up", "up"),
	),
	Down: key.NewBinding(
		key.WithKeys("down", "j"),
		key.WithHelp("j/down", "down"),
	),
	Enter: key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "open"),
	),
	Top: key.NewBinding(
		key.WithKeys("g", "home"),
		key.WithHelp("g", "top"),
	),
	Bottom: key.NewBinding(
		key.WithKeys("G", "end"),
		key.WithHelp("G", "bottom"),
	),
}

// ListKeys are the list keys still read outside a binding table: Home's filter.
type ListKeys struct {
	Filter key.Binding
}

var ListKeyMap = ListKeys{
	Filter: key.NewBinding(
		key.WithKeys("/"),
		key.WithHelp("/", "filter"),
	),
}

// ContractKeyMap is the key contract: dispatch and help both read these bindings.
var ContractKeyMap = struct {
	Back, Home, Help, Dashboard, Delete, RemoveLink, Edit, Export, CopyID, CopyEvent, CopyCLI, Settings, Left, Right, EventExplain key.Binding
}{
	Back:         key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o", "back")),
	Home:         key.NewBinding(key.WithKeys("H"), key.WithHelp("H", "home")),
	Help:         key.NewBinding(key.WithKeys("f1", "?"), key.WithHelp("f1", "help")),
	Dashboard:    key.NewBinding(key.WithKeys("f2"), key.WithHelp("f2", "dashboard")),
	Delete:       key.NewBinding(key.WithKeys("D"), key.WithHelp("D", "delete")),
	RemoveLink:   key.NewBinding(key.WithKeys("D"), key.WithHelp("D", "remove link")),
	Edit:         key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
	Export:       key.NewBinding(key.WithKeys("ctrl+e"), key.WithHelp("ctrl+e", "export")),
	CopyID:       key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy id")),
	CopyEvent:    key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy JSON")),
	CopyCLI:      key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "copy CLI")),
	Settings:     key.NewBinding(key.WithKeys(","), key.WithHelp(",", "settings")),
	Left:         key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("h/left", "left")),
	Right:        key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("l/right", "right")),
	EventExplain: key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "explain")),
}

// KeyAlias describes a temporary context-specific migration key. TeachOnly
// aliases must never invoke an action.
type KeyAlias struct {
	From, To, Context, Message string
	TeachOnly                  bool
}

var KeyMigrationAliases = []KeyAlias{
	{"c", "y", "copy ID", "Copy ID moved to y", false},
	{"E", "e", "edit", "Edit moved to e", false},
	{"d", "f2", "home", "Dashboard moved to F2", false},
	{"c", ",", "dashboard", "Settings moved to ,", false},
	{"d", "D", "delete", "Delete moved to D", true},
}
