package screen

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/viper"
)

// widgetDef defines a toggleable dashboard widget.
type widgetDef struct {
	Key   string
	Label string
}

// allWidgets lists all available dashboard widgets in display order.
var allWidgets = []widgetDef{
	{"attention", "Attention"},
	{"user-status", "User Status"},
	{"mfa", "MFA Adoption"},
	{"policy-compliance", "Policy Compliance"},
	{"device-os", "Device OS Distribution"},
	{"connectivity", "Device Connectivity"},
	{"events", "Events by Service"},
	{"sparkline", "Event Trend (7 days)"},
}

// DashboardConfigScreen lets the user toggle which widgets are visible.
type DashboardConfigScreen struct {
	cursor  int
	enabled map[string]bool
	saved   map[string]bool // what is persisted, to know when there are unsaved edits
	err     string          // the last save failure
	width   int
	height  int
}

// NewDashboardConfigScreen creates a config screen with current widget settings.
func NewDashboardConfigScreen() *DashboardConfigScreen {
	enabled, saved := make(map[string]bool), make(map[string]bool)
	for _, w := range allWidgets {
		enabled[w.Key] = IsWidgetEnabled(w.Key)
		saved[w.Key] = enabled[w.Key]
	}
	return &DashboardConfigScreen{enabled: enabled, saved: saved}
}

// Dirty reports edits that are not saved yet.
func (c *DashboardConfigScreen) Dirty() bool {
	for k, v := range c.enabled {
		if c.saved[k] != v {
			return true
		}
	}
	return false
}

func (c *DashboardConfigScreen) Title() string { return "Dashboard Settings" }

func (c *DashboardConfigScreen) Init() tea.Cmd { return nil }

func (c *DashboardConfigScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.width = msg.Width
		c.height = msg.Height
		return c, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			return c, func() tea.Msg { return tui.PopScreenMsg{} }
		case "j", "down":
			if c.cursor < len(allWidgets)-1 {
				c.cursor++
			}
			return c, nil
		case "k", "up":
			if c.cursor > 0 {
				c.cursor--
			}
			return c, nil
		case " ":
			key := allWidgets[c.cursor].Key
			c.enabled[key] = !c.enabled[key]
			c.err = ""
			return c, nil
		case "enter":
			if err := c.save(); err != nil {
				c.err = err.Error() // stay: the choice was not stored
				return c, nil
			}
			return c, func() tea.Msg { return tui.PopScreenMsg{} }
		}
	}
	return c, nil
}

func (c *DashboardConfigScreen) View() string {
	var sb strings.Builder

	sb.WriteString(style.Title.Render("Dashboard Widget Settings"))
	sb.WriteString("\n\n")

	for i, w := range allWidgets {
		cursor := "  "
		if i == c.cursor {
			cursor = style.Glyphs().Focus + " "
		}

		check := "[ ]"
		if c.enabled[w.Key] {
			check = "[x]"
		}

		labelStyle := lipgloss.NewStyle().Foreground(style.ColorText)
		checkStyle := lipgloss.NewStyle().Foreground(style.ColorSuccess)
		if !c.enabled[w.Key] {
			checkStyle = lipgloss.NewStyle().Foreground(style.ColorMuted)
		}
		if i == c.cursor {
			labelStyle = lipgloss.NewStyle().Foreground(style.ColorHighlight).Bold(true)
		}

		sb.WriteString(cursor + checkStyle.Render(check) + " " + labelStyle.Render(w.Label) + "\n")
	}

	sb.WriteString("\n")
	if c.err != "" {
		sb.WriteString(style.Error.Render(fit("Could not save: "+safe(c.err), max(c.width, 20))) + "\n")
	} else if c.Dirty() {
		sb.WriteString(style.Help.Render("unsaved changes: enter saves, esc discards") + "\n")
	}

	return sb.String()
}

func (c *DashboardConfigScreen) save() error {
	keys := []string{}
	for _, w := range allWidgets {
		if c.enabled[w.Key] {
			keys = append(keys, w.Key)
		}
	}
	if err := config.PersistSet("tui.dashboard.widgets", keys); err != nil {
		return err
	}
	for k, v := range c.enabled {
		c.saved[k] = v
	}
	return nil
}

// IsWidgetEnabled checks if a dashboard widget is enabled in config. With no
// setting every widget is on; a saved empty list means none is.
func IsWidgetEnabled(key string) bool {
	if viper.Get("tui.dashboard.widgets") == nil {
		return true
	}
	for _, k := range viper.GetStringSlice("tui.dashboard.widgets") {
		if k == key {
			return true
		}
	}
	return false
}
