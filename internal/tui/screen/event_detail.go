package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/ask"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/viper"
)

// sanitizeLines makes multi-line untrusted text (an AI explanation) safe while
// keeping its line structure: each line goes through safe, so no escape
// sequence, C1 or bidi control survives, and tabs become spaces.
func sanitizeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = safe(l)
	}
	return strings.Join(lines, "\n")
}

// newAskClientFunc creates an ask.Client from config. Overridable in tests.
var newAskClientFunc = func() (ask.Client, error) {
	provider := ask.Provider(viper.GetString("ask.provider"))
	apiKey := resolveAskAPIKey()
	model := viper.GetString("ask.model")
	url := viper.GetString("ask.url")
	return ask.NewClient(provider, apiKey, model, url)
}

// resolveAskAPIKey returns the LLM API key from env or config.
func resolveAskAPIKey() string {
	if key := os.Getenv("JC_ASK_API_KEY"); key != "" {
		return key
	}
	return viper.GetString("ask.api_key")
}

// ExplainResultMsg carries the AI explanation result back to the screen.
type ExplainResultMsg struct {
	Explanation string
	Generation  int64
	Err         error
	// Setup marks an error from creating the AI client (not configured,
	// disabled, no key) as opposed to one from the request itself.
	Setup bool
}

// explainErrText types an explanation failure so the screen says what kind of
// failure it was, then keeps the original message. Sanitized by the caller.
func explainErrText(err error, setup bool) string {
	var ne net.Error
	switch {
	case setup:
		return "AI explain is not available: " + err.Error()
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "AI request timed out: " + err.Error()
	case errors.Is(err, context.Canceled):
		return "AI request cancelled: " + err.Error()
	}
	return "AI request failed: " + err.Error()
}

// EventDetailScreen shows all fields of a single insights event.
type EventDetailScreen struct {
	data     json.RawMessage
	viewport viewport.Model
	spinner  spinner.Model
	ready    bool
	width    int
	height   int

	exporting bool
	now       func() time.Time // the age of the event is measured against it

	// AI explanation state.
	explaining  bool
	explanation string
	explainErr  string
	explainGen  int64
}

// NewEventDetailScreen creates an event detail screen from raw event JSON.
func NewEventDetailScreen(data json.RawMessage) *EventDetailScreen {
	s := spinner.New()
	s.Spinner = style.PlainSpinner(spinner.Dot)
	s.Style = style.Spinner

	return &EventDetailScreen{
		data:    data,
		spinner: s,
		now:     time.Now,
	}
}

func (e *EventDetailScreen) Title() string {
	return safe(component.ExtractName(e.data, "event_type"))
}

func (e *EventDetailScreen) Init() tea.Cmd { return nil }

func (e *EventDetailScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		e.width = msg.Width
		e.height = msg.Height
		if !e.ready {
			e.viewport = viewport.New(msg.Width, e.bodyHeight())
			e.ready = true
		}
		e.viewport.Width = msg.Width
		e.viewport.Height = e.bodyHeight()
		e.viewport.SetContent(e.renderContent())
		return e, nil

	case ExplainResultMsg:
		if msg.Generation != e.explainGen {
			return e, nil
		}
		e.explaining = false
		if msg.Err != nil {
			e.explainErr = safe(explainErrText(msg.Err, msg.Setup))
		} else {
			e.explanation = sanitizeLines(msg.Explanation)
		}
		if e.ready {
			e.viewport.SetContent(e.renderContent())
			e.viewport.GotoBottom()
		}
		return e, nil

	case spinner.TickMsg:
		if e.explaining {
			var cmd tea.Cmd
			e.spinner, cmd = e.spinner.Update(msg)
			// Re-render viewport to animate the spinner.
			if e.ready {
				e.viewport.SetContent(e.renderContent())
				e.viewport.GotoBottom()
			}
			return e, cmd
		}
		return e, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(e.Bindings()).Dispatch(msg); ok {
			return e, cmd
		}
		if e.exporting {
			e.exporting = false // any other key cancels the format prompt
			return e, nil
		}
		var cmd tea.Cmd
		e.viewport, cmd = e.viewport.Update(msg)
		return e, cmd
	}

	return e, nil
}

// copyJSON copies the event as indented JSON.
func (e *EventDetailScreen) copyJSON() tui.FlashMsg {
	raw, err := json.MarshalIndent(json.RawMessage(e.data), "", "  ")
	if err != nil {
		return tui.FlashMsg{Text: "Copy error: " + safe(err.Error()), Severity: component.Error}
	}
	return CopyToClipboard(string(raw)).Flash("Copied event JSON")
}

// Busy lights the header activity indicator while the explanation is running.
func (e *EventDetailScreen) Busy() bool { return e.explaining }

// SafeToLeave: the explanation only reads; leaving drops its result.
func (e *EventDetailScreen) SafeToLeave() bool { return true }

// Confirming reports the export format prompt, which owns the next key.
func (e *EventDetailScreen) Confirming() bool { return e.exporting }

// Bindings: y copies JSON on events (not an ID), and x stays Explain.
func (e *EventDetailScreen) Bindings() []binding.Binding {
	if e.exporting {
		exp := func(r rune) func() tea.Cmd { return func() tea.Cmd { return e.handleExportKey(keyRune(r)) } }
		return []binding.Binding{
			adv(groupAct, 90, "j", "json clipboard", []string{"j"}, exp('j'), nil),
			adv(groupAct, 80, "J", "json file", []string{"J"}, exp('J'), nil),
			adv(groupAct, 70, "esc", "cancel", []string{"esc"}, func() tea.Cmd { e.exporting = false; return nil }, nil),
		}
	}
	return []binding.Binding{
		hid(popCmd, nil, "esc"),
		adv(groupNav, 80, "j", "scroll down", []string{"j", "down"}, func() tea.Cmd { e.viewport.LineDown(1); return nil }, func() bool { return e.ready && !e.viewport.AtBottom() }),
		adv(groupNav, 79, "k", "scroll up", []string{"k", "up"}, func() tea.Cmd { e.viewport.LineUp(1); return nil }, func() bool { return e.ready && !e.viewport.AtTop() }),
		adv(groupAct, 70, "x", "explain", []string{"x"}, e.triggerExplain, func() bool { return !e.explaining }),
		adv(groupAct, 60, "y", "copy JSON", []string{"y"}, func() tea.Cmd { f := e.copyJSON(); return func() tea.Msg { return f } }, nil),
		hid(func() tea.Cmd { return aliasFlash(e.copyJSON(), "Copy JSON moved to y") }, nil, "c"),
		adv(groupAct, 8, "ctrl+e", "export", []string{"ctrl+e"}, func() tea.Cmd { e.exporting = true; return nil }, nil),
		hid(teach("Export moved to ctrl+e"), nil, "e"),
	}
}

func (e *EventDetailScreen) triggerExplain() tea.Cmd {
	e.explaining = true
	e.explanation = ""
	e.explainErr = ""
	e.explainGen++
	gen := e.explainGen

	if e.ready {
		e.viewport.SetContent(e.renderContent())
		e.viewport.GotoBottom()
	}

	newAsk := newAskClientFunc // this session's gated factory, fixed now
	return tea.Batch(style.SpinTick(e.spinner), func() tea.Msg {
		client, err := newAsk()
		if err != nil {
			return ExplainResultMsg{Generation: gen, Err: err, Setup: true}
		}

		prompt := fmt.Sprintf(
			"Explain this JumpCloud security event in plain English. "+
				"What happened, who did it, and is it concerning? "+
				"Use plain text only, no markdown formatting, no headers, no bullets. "+
				"Keep the explanation concise (2-4 sentences).\n\nEvent:\n%s",
			string(e.data),
		)

		result, err := client.Translate(prompt, 1)
		if err != nil {
			return ExplainResultMsg{Generation: gen, Err: err}
		}

		// Translate() splits LLM output into Commands (first lines) and
		// Explanation (text after a blank line). Since we're asking for an
		// explanation rather than CLI commands, the response may land in
		// either field. Combine both to capture the full text.
		var parts []string
		if len(result.Commands) > 0 {
			parts = append(parts, strings.Join(result.Commands, " "))
		}
		if result.Explanation != "" {
			parts = append(parts, result.Explanation)
		}

		return ExplainResultMsg{
			Generation:  gen,
			Explanation: strings.Join(parts, "\n\n"),
		}
	})
}

func (e *EventDetailScreen) handleExportKey(msg tea.KeyMsg) tea.Cmd {
	e.exporting = false
	switch msg.String() {
	case "j":
		flash, err := exportSingleToClipboard(e.data)
		if err != nil {
			return flashCmd("Export error: "+safe(err.Error()), component.Error)
		}
		return flashCmd(safe(flash), component.Info)
	case "J":
		flash, err := exportSingleToFile(e.data, "event", "json")
		if err != nil {
			return flashCmd("Export error: "+safe(err.Error()), component.Error)
		}
		return flashCmd(safe(flash), component.Info)
	}
	return nil
}

func (e *EventDetailScreen) renderContent() string {
	var sb strings.Builder

	// Render key-value fields.
	sb.WriteString(e.renderFields())

	// Use available width for wrapping; fall back to 80 if not yet known.
	wrapWidth := e.width
	if wrapWidth <= 0 {
		wrapWidth = 80
	}

	// Render AI explanation section.
	if e.explaining {
		sb.WriteString("\n")
		sb.WriteString(style.SectionHeader.Render("AI Explanation"))
		sb.WriteString("\n")
		sb.WriteString(e.spinner.View())
		sb.WriteString(" Analyzing event...")
		sb.WriteString("\n")
	} else if e.explainErr != "" {
		sb.WriteString("\n")
		sb.WriteString(style.SectionHeader.Render("AI Explanation"))
		sb.WriteString("\n")
		sb.WriteString(style.Error.Width(wrapWidth).Render("Error: " + safe(e.explainErr)))
		sb.WriteString("\n")
	} else if e.explanation != "" {
		sb.WriteString("\n")
		sb.WriteString(style.SectionHeader.Render("AI Explanation"))
		sb.WriteString("\n")
		sb.WriteString(style.FieldValue.Width(wrapWidth).Render(e.explanation))
		sb.WriteString("\n")
	}

	return sb.String()
}

func (e *EventDetailScreen) renderFields() string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(e.data, &obj); err != nil {
		return style.Error.Render("Failed to parse event data")
	}

	var fieldNames []string
	for k := range obj {
		fieldNames = append(fieldNames, k)
	}
	sort.Strings(fieldNames)

	var sb strings.Builder
	maxKeyLen := 0
	for _, k := range fieldNames {
		maxKeyLen = max(maxKeyLen, lipgloss.Width(safe(k)))
	}

	for _, k := range fieldNames {
		v := obj[k]
		sk := safe(k)
		keyStr := style.FieldKey.Render(sk + strings.Repeat(" ", maxKeyLen-lipgloss.Width(sk)))
		val := formatDetailValue(v)
		sb.WriteString(keyStr + "  " + style.FieldValue.Render(val) + "\n")
	}

	return sb.String()
}

// bodyHeight is what the viewport may use: the body minus the title line and,
// while the export prompt is open, its line.
func (e *EventDetailScreen) bodyHeight() int {
	h := e.height - 1
	if e.exporting {
		h--
	}
	return max(1, h)
}

// age is how old the event is, or "" when its timestamp is missing or unreadable.
func (e *EventDetailScreen) age() string {
	t, ok := insightsEventTime(e.data)
	if !ok {
		return ""
	}
	d := e.now().Sub(t)
	if d < -time.Minute {
		return "in the future"
	}
	return ago(max(d, 0))
}

func (e *EventDetailScreen) title() string {
	eventType := safe(component.ExtractName(e.data, "event_type"))
	timestamp := safe(component.ExtractName(e.data, "timestamp"))
	title := "Event Detail"
	if eventType != "" {
		title = eventType
	}
	if timestamp != "" {
		title += " / " + timestamp
		if a := e.age(); a != "" {
			title += " (" + a + ")"
		}
	}
	return title
}

// View is bounded to the body it was sized for: title, scrolling fields and,
// when open, the one-line export prompt.
func (e *EventDetailScreen) View() string {
	var out []string
	title := e.title()
	if e.width > 0 {
		title = fit(title, e.width)
	}
	out = append(out, style.Subtitle.Render(title))
	if e.ready {
		e.viewport.Height = e.bodyHeight()
		out = append(out, e.viewport.View())
	} else {
		out = append(out, e.renderContent())
	}
	if e.exporting {
		prompt := "Export: [j]son clipboard  [J]son file  [esc] cancel"
		if e.width > 0 {
			prompt = fit(prompt, e.width)
		}
		out = append(out, style.Help.Render(prompt))
	}
	return strings.Join(out, "\n")
}
