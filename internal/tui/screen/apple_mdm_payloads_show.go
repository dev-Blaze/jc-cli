package screen

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// AppleMDMPayloadsShowScreen renders the schema for one payload in a
// scrollable viewport. Required keys appear first so the operator can
// see at a glance what must be supplied; optional keys follow with
// declared defaults and constraints. Keys that can hold a secret never
// show a default.
type AppleMDMPayloadsShowScreen struct {
	session  *session.Session
	payload  apple_mdm.Payload
	viewport viewport.Model
	ready    bool
	width    int
	height   int
}

// NewAppleMDMPayloadsShowScreen wraps a parsed Payload in a viewport.
func NewAppleMDMPayloadsShowScreen(p apple_mdm.Payload) *AppleMDMPayloadsShowScreen {
	return &AppleMDMPayloadsShowScreen{payload: p}
}

// SetSession attaches the session; it decides whether `n` offers to create a policy.
func (s *AppleMDMPayloadsShowScreen) SetSession(v *session.Session) { s.session = v }

func (s *AppleMDMPayloadsShowScreen) Title() string {
	if s.payload.Title != "" {
		return safe(s.payload.Title) + " " + style.Glyphs().Dash + " " + safe(s.payload.Type)
	}
	return safe(s.payload.Type)
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMPayloadsShowScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *AppleMDMPayloadsShowScreen) Init() tea.Cmd { return nil }

func (s *AppleMDMPayloadsShowScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		if !s.ready {
			s.viewport = viewport.New(m.Width, max(m.Height-1, 1)) // one line left for the position
			s.ready = true
		}
		s.viewport.Width, s.viewport.Height = m.Width, max(m.Height-1, 1)
		s.viewport.SetContent(s.renderBody(m.Width))
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		var cmd tea.Cmd
		s.viewport, cmd = s.viewport.Update(msg) // page keys
		return s, cmd
	}
	return s, nil
}

// Bindings are the keys of this screen. n is offered only where a policy can
// really be created, and explains itself where it cannot.
func (s *AppleMDMPayloadsShowScreen) Bindings() []binding.Binding {
	create := func() tea.Cmd {
		payload := s.payload
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewAppleMDMPayloadsFormScreen(payload)} }
	}
	ok := func() bool { return appleWriteAvailable(s.session, false) }
	return []binding.Binding{
		adv(groupNav, 90, "j", "scroll", []string{"j", "down"}, func() tea.Cmd { s.viewport.LineDown(1); return nil }, nil),
		hid(func() tea.Cmd { s.viewport.LineUp(1); return nil }, nil, "k", "up"),
		hid(func() tea.Cmd { s.viewport.GotoTop(); return nil }, nil, "g", "home"),
		hid(func() tea.Cmd { s.viewport.GotoBottom(); return nil }, nil, "G", "end"),
		// Form-based authoring (KLA-454 v1): scalar keys; complex types drop to $EDITOR with ctrl+e.
		adv(groupAct, 80, "n", "create policy", []string{"n"}, create, ok),
		hid(func() tea.Cmd { return writeBlockedFlash(s.session, "no authorizable path to create a policy") }, func() bool { return !ok() }, "n"),
		adv(groupAct, 40, "y", "copy type", []string{"y"}, func() tea.Cmd { return copyCLI(s.payload.Type) }, nil),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil),
	}
}

// renderBody assembles the detail block as one string the viewport scrolls
// over. Every line fits w cells: keys are stacked blocks, not a wide table, so
// nothing needs horizontal scrolling.
func (s *AppleMDMPayloadsShowScreen) renderBody(w int) string {
	var b []string
	add := func(lines ...string) { b = append(b, lines...) }
	fit := func(indent int, text string, st func(string) string) {
		for _, l := range wrapCells(text, max(w-indent, 8)) {
			add(strings.Repeat(" ", indent) + st(l))
		}
	}
	plain := func(s string) string { return s }

	add(style.ResourceName.Render(cellTrunc(safe(s.payload.Type), w)))
	if s.payload.Title != "" {
		fit(2, safe(s.payload.Title), plain)
	}
	if s.payload.Description != "" {
		add("")
		fit(0, safe(s.payload.Description), plain)
	}

	add("", style.SectionHeader.Render("Supported platforms"))
	if len(s.payload.SupportedOS) == 0 {
		add("  (none declared)")
	}
	for _, plat := range appleListPlatforms {
		sup, ok := s.payload.SupportedOS[plat]
		if !ok {
			continue
		}
		var flags []string
		for _, f := range []struct {
			on   bool
			name string
		}{{sup.Multiple, "multiple"}, {sup.DeviceChannel, "device channel"}, {sup.UserChannel, "user channel"}, {sup.Supervised, "supervised"}, {sup.RequiresDEP, "requires DEP"}} {
			if f.on {
				flags = append(flags, f.name)
			}
		}
		line := fmt.Sprintf("  %-9s %-8s %s", plat, defaultStrTUI(safe(sup.Introduced), t51Dash()), strings.Join(flags, ", "))
		add(cellTrunc(strings.TrimRight(line, " "), w))
	}

	required, optional, other := groupKeysByPresenceTUI(s.payload.Keys)
	for _, g := range []struct {
		title string
		keys  []apple_mdm.Key
	}{{"Required keys", required}, {"Optional keys", optional}, {"Other keys", other}} {
		if len(g.keys) == 0 {
			continue
		}
		add("", style.SectionHeader.Render(g.title))
		for _, k := range g.keys {
			writeKeyBlock(&b, k, w)
		}
	}
	return strings.Join(b, "\n")
}

// writeKeyBlock is one key as a stacked block: name and type, then what
// constrains it, then the first line of its description.
func writeKeyBlock(b *[]string, k apple_mdm.Key, w int) {
	*b = append(*b, style.ResourceName.Render(cellTrunc(fmt.Sprintf("  %s  (%s)", safe(k.Name), defaultStrTUI(safe(k.Type), t51Dash())), w)))
	def := formatDefaultTUI(k.Default)
	if appleKeySecret(k) && k.Default != nil {
		def = "(hidden)" // a schema default for a secret field is never shown
	}
	detail := "default " + safe(def)
	if c := formatConstraintsTUI(k); c != t51Dash() {
		detail += " " + style.Glyphs().Sep + " " + safe(c)
	}
	for _, l := range wrapCells(detail, max(w-4, 8)) {
		*b = append(*b, "    "+l)
	}
	if d := firstLineTUI(k.Content); d != t51Dash() {
		*b = append(*b, style.DimRow.Render("    "+cellTrunc(safe(d), max(w-4, 4))))
	}
}

func (s *AppleMDMPayloadsShowScreen) View() string {
	if !s.ready {
		return component.Loading{Width: 80, Height: 24, Noun: "payload"}.View()
	}
	pos := fmt.Sprintf("%d%%", int(s.viewport.ScrollPercent()*100))
	if s.viewport.AtTop() && s.viewport.AtBottom() {
		pos = "all"
	}
	return s.viewport.View() + "\n" + style.Help.Render(cellTrunc(pos, s.width))
}

// ── Small helpers (mirror the CLI's version in internal/cmd/apple_mdm_payloads.go).
// Duplicated rather than imported to keep the TUI package free of cmd-package deps.

func groupKeysByPresenceTUI(keys []apple_mdm.Key) (required, optional, other []apple_mdm.Key) {
	for _, k := range keys {
		switch strings.ToLower(k.Presence) {
		case "required":
			required = append(required, k)
		case "optional", "":
			optional = append(optional, k)
		default:
			other = append(other, k)
		}
	}
	return
}

func defaultStrTUI(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func formatDefaultTUI(v any) string {
	if v == nil {
		return t51Dash()
	}
	switch x := v.(type) {
	case string:
		if x == "" {
			return `""`
		}
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", v)
	}
}

func formatConstraintsTUI(k apple_mdm.Key) string {
	var parts []string
	if k.ValueType != "" {
		parts = append(parts, k.ValueType)
	}
	if k.Range != nil {
		parts = append(parts, fmt.Sprintf("range [%v..%v]", k.Range.Min, k.Range.Max))
	}
	if len(k.RangeList) > 0 {
		vals := make([]string, 0, len(k.RangeList))
		for _, v := range k.RangeList {
			vals = append(vals, fmt.Sprintf("%v", v))
		}
		parts = append(parts, "enum{"+strings.Join(vals, ",")+"}")
	}
	if len(k.Subkeys) > 0 {
		parts = append(parts, fmt.Sprintf("nested(%d)", len(k.Subkeys)))
	}
	if len(parts) == 0 {
		return t51Dash()
	}
	return strings.Join(parts, " "+style.Glyphs().Sep+" ")
}

func firstLineTUI(s string) string {
	if s == "" {
		return t51Dash()
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
