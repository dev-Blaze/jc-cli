package screen

import (
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// WindowsMDMOMAURIFormScreen authors a JumpCloud "Custom MDM (OMA-URI)" policy
// from the browse-screen draft (KLA-462), or edits an existing one. Each drafted
// CSP setting is one row with one value: ENUM settings cycle a pick-list,
// numeric formats validate inline against the DDF range, booleans toggle.
//
// ctrl+s validates the whole draft through NormalizeAndValidateSettings (the
// same validator the CLI and MCP use), then shows the plan in the shared
// confirmation; only a lowercase y writes. The value of every row whose URI or
// catalog definition says secret is hidden everywhere: masked while typing, and
// "changed (hidden)" in the plan.
//
// Create mode keeps what is typed in the shared draft, so leaving the editor
// for the picker and coming back lands on the same draft.
type WindowsMDMOMAURIFormScreen struct {
	writeSession *session.Session
	writePlan    session.Action
	writeToken   *session.Authorization
	writeError   string
	draft        *windowsMDMDraft
	nameInput    textinput.Model
	rows         []windowsOMAURIRow
	focusIdx     int // 0 = name input, 1..len(rows) = rows[i-1]

	stage formStage

	// mode selects between create (POST /policies) and edit
	// (PUT /policies/{editPolicyID}).
	mode         formMode
	editPolicyID string
	// The edit baseline: what was loaded, for Dirty and the plan's before side.
	origName string
	origRows []windows_mdm.OMAURISetting

	// confirm is the plan (or the discard question); it owns every key while set.
	confirm    *component.Confirm
	approved   *session.Action
	discarding bool
	discarded  bool
	// normalized is the validated, alias-canonicalized settings list the plan
	// showed and the write ships. Set by submit().
	normalized []windows_mdm.OMAURISetting

	seq        int
	spinner    spinner.Model
	err        string
	createErr  string
	policyID   string
	policyName string

	width, height int
}

// windowsOMAURIRowKind picks the editor widget for one draft row.
type windowsOMAURIRowKind int

const (
	windowsRowKindText windowsOMAURIRowKind = iota
	windowsRowKindEnum
	windowsRowKindBool
)

// windowsOMAURIRow is one drafted setting plus its value-editing state.
type windowsOMAURIRow struct {
	setting windows_mdm.Setting
	kind    windowsOMAURIRowKind
	// secret: the value is hidden in the editor and in every plan.
	secret bool

	// Text-style value (chr / int / float / xml / b64).
	text textinput.Model
	// err is the live inline validation error.
	err string

	// Bool toggle state (Format == "bool").
	boolValue bool

	// ENUM pick-list.
	options     []windows_mdm.EnumValue
	selectedIdx int
}

func newWindowsTextInput(secret bool) textinput.Model {
	t := textinput.New()
	t.CharLimit = 512
	if secret {
		t.EchoMode = textinput.EchoPassword
		t.EchoCharacter = '*'
	}
	return t
}

// NewWindowsMDMOMAURIFormScreen builds the form over the shared draft. Row
// values seed from what the draft already holds, else the setting's default (or
// first enum value), matching `csp template`.
func NewWindowsMDMOMAURIFormScreen(draft *windowsMDMDraft) *WindowsMDMOMAURIFormScreen {
	name := textinput.New()
	name.Placeholder = "e.g. " + safe(suggestWindowsPolicyName(draft))
	name.CharLimit = 128
	name.SetValue(draft.name)

	rows := make([]windowsOMAURIRow, 0, len(draft.settings))
	for _, setting := range draft.settings {
		r := buildWindowsOMAURIRow(setting)
		if v, ok := draft.values[setting.URI]; ok {
			r.setValue(v)
		}
		rows = append(rows, r)
	}

	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner

	s := &WindowsMDMOMAURIFormScreen{draft: draft, nameInput: name, rows: rows, spinner: sp}
	s.refocus()
	return s
}

// setValue puts a wire value into the row's widget. A value the enum no longer
// offers leaves the seeded choice; edit mode degrades such rows to text instead.
func (r *windowsOMAURIRow) setValue(v string) {
	switch r.kind {
	case windowsRowKindEnum:
		for i, opt := range r.options {
			if opt.Value == v {
				r.selectedIdx = i
			}
		}
	case windowsRowKindBool:
		r.boolValue = strings.EqualFold(v, "true")
	default:
		r.text.SetValue(v)
	}
}

func buildWindowsOMAURIRow(setting windows_mdm.Setting) windowsOMAURIRow {
	r := windowsOMAURIRow{setting: setting, secret: windowsSettingSecret(setting)}
	seed := windows_mdm.TemplateSetting(setting).Value

	if av := setting.AllowedValues; av != nil && len(av.Enum) > 0 {
		r.kind = windowsRowKindEnum
		r.options = av.Enum
		for i, opt := range av.Enum {
			if opt.Value == seed {
				r.selectedIdx = i
				break
			}
		}
		return r
	}
	if setting.Format == "bool" {
		r.kind = windowsRowKindBool
		r.boolValue = strings.EqualFold(seed, "true")
		return r
	}
	r.kind = windowsRowKindText
	r.text = newWindowsTextInput(r.secret)
	r.text.SetValue(seed)
	return r
}

// suggestWindowsPolicyName derives a readable default from the first
// drafted setting, mirroring the Apple form's suggestPolicyName.
func suggestWindowsPolicyName(draft *windowsMDMDraft) string {
	if len(draft.settings) == 0 {
		return "Windows custom policy"
	}
	first := draft.settings[0]
	name := first.Area + " " + first.Name
	if len(draft.settings) > 1 {
		name += fmt.Sprintf(" +%d", len(draft.settings)-1)
	}
	return name
}

// NewWindowsMDMOMAURIFormScreenForEdit builds the form pre-populated from a
// decoded policy; submit routes to PUT /policies/{id}. Each decoded entry is
// rehydrated through the catalog by URI so enum pick-lists and range validation
// come back; entries whose URI isn't in the catalog (standalone CSPs,
// hand-authored paths) fall back to plain text rows, edited verbatim and never
// dropped. cat may be nil (snapshot fetch failed): everything falls back to text.
func NewWindowsMDMOMAURIFormScreenForEdit(decoded windows_mdm.DecodedPolicy, cat *windows_mdm.Catalog) *WindowsMDMOMAURIFormScreen {
	// Edit mode gets a private draft: the rows come from the decoded policy, and
	// clearing it on success must not disturb any in-flight create draft.
	draft := &windowsMDMDraft{}
	rows := make([]windowsOMAURIRow, 0, len(decoded.Settings))
	for _, entry := range decoded.Settings {
		setting, ok := windows_mdm.Setting{}, false
		if cat != nil {
			setting, ok = cat.ByURI(entry.URI)
		}
		if !ok {
			// Synthesized minimal setting: keeps the row editable with the
			// stored format even without catalog metadata.
			setting = windows_mdm.Setting{Area: "(not in catalog)", Name: entry.URI, URI: entry.URI, Format: entry.Format, Scope: "device"}
		}
		draft.settings = append(draft.settings, setting)
		row := buildWindowsOMAURIRow(setting)
		// A stored secret stays secret even when the catalog says nothing.
		row.secret = row.secret || secretText(entry.URI) || strings.EqualFold(entry.Format, "b64")
		switch row.kind {
		case windowsRowKindEnum:
			matched := false
			for i, opt := range row.options {
				if opt.Value == entry.Value {
					row.selectedIdx, matched = i, true
					break
				}
			}
			if !matched {
				// Catalog drift: landing on the default option would MUTATE the
				// policy on save, so degrade to a text row carrying the stored
				// value verbatim.
				row = windowsOMAURIRow{setting: setting, kind: windowsRowKindText, secret: row.secret}
				row.text = newWindowsTextInput(row.secret)
				row.text.SetValue(entry.Value)
			}
		case windowsRowKindBool:
			row.boolValue = strings.EqualFold(entry.Value, "true")
		default:
			if row.secret && row.text.EchoMode != textinput.EchoPassword {
				row.text = newWindowsTextInput(true)
			}
			row.text.SetValue(entry.Value)
		}
		rows = append(rows, row)
	}

	s := NewWindowsMDMOMAURIFormScreen(draft)
	s.rows = rows
	s.mode = formModeEdit
	s.editPolicyID = decoded.PolicyID
	s.nameInput.SetValue(decoded.PolicyName)
	s.policyName, s.origName = decoded.PolicyName, decoded.PolicyName
	for _, r := range rows {
		s.origRows = append(s.origRows, windows_mdm.OMAURISetting{URI: r.setting.URI, Format: r.setting.Format, Value: rowValue(r)})
	}
	s.refocus()
	return s
}

func (s *WindowsMDMOMAURIFormScreen) Title() string {
	if s.mode == formModeEdit {
		return "Edit: Windows OMA-URI policy"
	}
	return "Author: Windows OMA-URI policy"
}

func (s *WindowsMDMOMAURIFormScreen) SetSession(v *session.Session) {
	s.writeSession = v
	s.writeToken = nil
}

func (s *WindowsMDMOMAURIFormScreen) argv() []string {
	if s.mode == formModeEdit {
		return policyUpdArgv
	}
	return omaCreateArgv
}

func (s *WindowsMDMOMAURIFormScreen) writeOK() bool {
	return windowsWriteOK(s.writeSession, s.argv()...)
}

// TextInputActive: only while a text field has focus and no prompt is open.
func (s *WindowsMDMOMAURIFormScreen) TextInputActive() bool {
	if s.stage != mdmFormStageEdit || s.confirm != nil {
		return false
	}
	if s.focusIdx == 0 {
		return true
	}
	idx := s.focusIdx - 1
	return idx >= 0 && idx < len(s.rows) && s.rows[idx].kind == windowsRowKindText
}

// Confirming reports the plan or discard prompt, which owns the next key.
func (s *WindowsMDMOMAURIFormScreen) Confirming() bool { return s.confirm != nil }

// Busy is true while the write is in flight.
func (s *WindowsMDMOMAURIFormScreen) Busy() bool { return s.stage == mdmFormStageCreating }

// Dirty is true while there is authoring work that leaving would lose. A create
// form holds the shared draft (the list screen below also reports it), so the
// shell refuses home/back-by-chord; esc returns to the draft intact. An edit
// form is dirty when it differs from the policy that was loaded.
func (s *WindowsMDMOMAURIFormScreen) Dirty() bool {
	if s.stage == mdmFormStageSuccess || s.stage == mdmFormStageCreating {
		return false
	}
	if s.mode != formModeEdit {
		return len(s.draft.settings) > 0
	}
	if strings.TrimSpace(s.nameInput.Value()) != s.origName || len(s.rows) != len(s.origRows) {
		return true
	}
	for i, r := range s.rows {
		if rowValue(r) != s.origRows[i].Value {
			return true
		}
	}
	return false
}

func (s *WindowsMDMOMAURIFormScreen) Init() tea.Cmd { return textinput.Blink }

// syncDraft keeps what is typed in the shared draft (create mode), so the picker
// and the editor always agree.
func (s *WindowsMDMOMAURIFormScreen) syncDraft() {
	if s.mode == formModeEdit || s.stage != mdmFormStageEdit {
		return
	}
	s.draft.name = s.nameInput.Value()
	if s.draft.values == nil {
		s.draft.values = map[string]string{}
	}
	for _, r := range s.rows {
		s.draft.values[r.setting.URI] = rowValue(r)
	}
}

func (s *WindowsMDMOMAURIFormScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.sizeConfirm()
		return s, nil

	case spinner.TickMsg:
		if s.stage == mdmFormStageCreating {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			return s, cmd
		}
		return s, nil

	case windowsMDMCreateMsg:
		return s, s.handleResult(m)

	case tea.KeyMsg:
		if s.stage == mdmFormStageCreating {
			return s, nil
		}
		if s.confirm != nil {
			return s, s.confirmKey(m)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.stage == mdmFormStageEdit {
			cmd := s.routeFocused(m)
			s.syncDraft()
			return s, cmd
		}
	}
	return s, nil
}

// Bindings are the keys of the current state only.
func (s *WindowsMDMOMAURIFormScreen) Bindings() []binding.Binding {
	switch {
	case s.stage == mdmFormStageCreating:
		return []binding.Binding{hid(teach("Saving, wait for it to finish"), nil, "esc", "ctrl+o")}
	case s.confirm != nil:
		return windowsConfirmBindings(s.confirm, s.confirmKey)
	case s.stage == mdmFormStageSuccess:
		return []binding.Binding{adv(groupNav, 90, "esc", "done", []string{"esc", "enter"}, popCmd, nil)}
	case s.stage == mdmFormStageFailed:
		return []binding.Binding{
			adv(groupAct, 90, "enter", "back to form", []string{"enter"}, func() tea.Cmd { s.stage, s.err = mdmFormStageEdit, ""; s.refocus(); return nil }, nil),
			adv(groupNav, 50, "esc", "leave", []string{"esc"}, popCmd, nil)}
	case s.stage != mdmFormStageEdit:
		return nil
	}
	row := s.focusedRow()
	return []binding.Binding{
		adv(groupAct, 100, "ctrl+s", "submit", []string{"ctrl+s"}, s.submit, s.writeOK),
		hid(func() tea.Cmd { return writeBlockedFlash(s.writeSession, "") }, func() bool { return !s.writeOK() }, "ctrl+s"),
		adv(groupNav, 90, "tab", "next", []string{"tab", "down"}, func() tea.Cmd { s.advanceFocus(1); return nil }, nil),
		adv(groupNav, 80, "shift+tab", "prev", []string{"shift+tab", "up"}, func() tea.Cmd { s.advanceFocus(-1); return nil }, nil),
		adv(groupAct, 85, "left/right", "choose", []string{"left", "right", " ", "space"}, s.cycleEnum, func() bool { return row != nil && row.kind == windowsRowKindEnum && len(row.options) > 1 }),
		adv(groupAct, 85, "space", "toggle", []string{" ", "space", "enter"}, s.toggleBool, func() bool { return row != nil && row.kind == windowsRowKindBool }),
		adv(groupAct, 60, "ctrl+d", "remove row", []string{"ctrl+d"}, s.removeFocusedRow, func() bool { return row != nil }),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, s.leave, nil),
		hid(s.leaveChord, nil, "ctrl+o"),
	}
}

// leaveChord is ctrl+o: esc keeps a create draft for the picker, but the chord
// is the shell's "go back", so it refuses while the form holds work.
func (s *WindowsMDMOMAURIFormScreen) leaveChord() tea.Cmd {
	if s.mode != formModeEdit && s.Dirty() {
		return flashCmd("Finish work or save the draft before leaving (esc keeps the draft)", component.Warn)
	}
	return s.leave()
}

// windowsConfirmBindings are the keys of an open confirmation: only lowercase y
// confirms, and while a typed phrase is required only esc is a binding.
func windowsConfirmBindings(c *component.Confirm, press func(tea.KeyMsg) tea.Cmd) []binding.Binding {
	cancel := func() tea.Cmd { return press(tea.KeyMsg{Type: tea.KeyEsc}) }
	if c.Phase() == component.PhaseTyping {
		return []binding.Binding{adv(groupAct, 90, "esc", "cancel", []string{"esc"}, cancel, nil)}
	}
	return []binding.Binding{
		adv(groupAct, 100, "y", "confirm", []string{"y"}, func() tea.Cmd { return press(keyRune('y')) }, nil),
		adv(groupAct, 90, "n/esc", "cancel", []string{"n", "esc"}, cancel, nil),
	}
}

func (s *WindowsMDMOMAURIFormScreen) focusedRow() *windowsOMAURIRow {
	if idx := s.focusIdx - 1; idx >= 0 && idx < len(s.rows) {
		return &s.rows[idx]
	}
	return nil
}

// leave goes back. A create form returns to the picker with its draft intact; an
// edit form with changes asks first.
func (s *WindowsMDMOMAURIFormScreen) leave() tea.Cmd {
	if s.mode == formModeEdit && s.Dirty() {
		s.confirm = component.NewSimpleConfirm("Discard changes?", func() { s.discarded = true })
		s.discarding = true
		s.sizeConfirm()
		return nil
	}
	return popCmd()
}

func (s *WindowsMDMOMAURIFormScreen) cycleEnum() tea.Cmd {
	// wrapping, so the key always does something on a list of two or more
	if r := s.focusedRow(); r != nil && r.kind == windowsRowKindEnum && len(r.options) > 0 {
		r.selectedIdx = (r.selectedIdx + 1) % len(r.options)
	}
	s.syncDraft()
	return nil
}

func (s *WindowsMDMOMAURIFormScreen) toggleBool() tea.Cmd {
	if r := s.focusedRow(); r != nil && r.kind == windowsRowKindBool {
		r.boolValue = !r.boolValue
	}
	s.syncDraft()
	return nil
}

// removeFocusedRow drops the focused setting from BOTH the form and the shared
// draft, so going back to the browse screen reflects the removal.
func (s *WindowsMDMOMAURIFormScreen) removeFocusedRow() tea.Cmd {
	idx := s.focusIdx - 1
	if idx < 0 || idx >= len(s.rows) {
		return nil
	}
	uri := s.rows[idx].setting.URI
	s.rows = append(s.rows[:idx], s.rows[idx+1:]...)
	for i, drafted := range s.draft.settings {
		if drafted.URI == uri {
			s.draft.settings = append(s.draft.settings[:i], s.draft.settings[i+1:]...)
			break
		}
	}
	delete(s.draft.values, uri)
	if s.focusIdx > len(s.rows) {
		s.focusIdx = len(s.rows)
	}
	s.refocus()
	if len(s.rows) == 0 {
		// An empty form has nothing left to author: back to the browse screen.
		return popCmd()
	}
	return nil
}

func (s *WindowsMDMOMAURIFormScreen) routeFocused(msg tea.KeyMsg) tea.Cmd {
	if s.focusIdx == 0 {
		var cmd tea.Cmd
		s.nameInput, cmd = s.nameInput.Update(msg)
		return cmd
	}
	r := s.focusedRow()
	if r == nil || r.kind != windowsRowKindText {
		return nil
	}
	var cmd tea.Cmd
	r.text, cmd = r.text.Update(msg)
	r.err = validateWindowsRowInline(r)
	return cmd
}

func (s *WindowsMDMOMAURIFormScreen) advanceFocus(delta int) {
	n := len(s.rows) + 1
	s.focusIdx = (s.focusIdx + delta + n) % n
	s.refocus()
}

func (s *WindowsMDMOMAURIFormScreen) refocus() {
	s.nameInput.Blur()
	for i := range s.rows {
		if s.rows[i].kind == windowsRowKindText {
			s.rows[i].text.Blur()
		}
	}
	if s.focusIdx == 0 {
		s.nameInput.Focus()
		return
	}
	if r := s.focusedRow(); r != nil && r.kind == windowsRowKindText {
		r.text.Focus()
	}
}

// rowValue reads the current wire value for a row.
func rowValue(r windowsOMAURIRow) string {
	switch r.kind {
	case windowsRowKindEnum:
		if r.selectedIdx >= 0 && r.selectedIdx < len(r.options) {
			return r.options[r.selectedIdx].Value
		}
		return ""
	case windowsRowKindBool:
		if r.boolValue {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(r.text.Value())
	}
}

// validateWindowsRowInline gives per-keystroke feedback for text rows:
// int/float parse checks plus the DDF Range bound when declared.
func validateWindowsRowInline(r *windowsOMAURIRow) string {
	v := strings.TrimSpace(r.text.Value())
	if v == "" {
		return "" // required-check fires on submit
	}
	switch r.setting.Format {
	case "int":
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return "Not a whole number."
		}
		return windowsRangeErr(r.setting, float64(n))
	case "float":
		x, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return "Not a number."
		}
		return windowsRangeErr(r.setting, x)
	}
	return ""
}

// ddfRangePattern matches the DDF Range constraint form "[min-max]".
var ddfRangePattern = regexp.MustCompile(`^\[(-?\d+)-(-?\d+)\]$`)

func windowsRangeErr(setting windows_mdm.Setting, v float64) string {
	av := setting.AllowedValues
	if av == nil || av.Type != "Range" {
		return ""
	}
	m := ddfRangePattern.FindStringSubmatch(av.Value)
	if m == nil {
		return ""
	}
	min, _ := strconv.ParseFloat(m[1], 64)
	max, _ := strconv.ParseFloat(m[2], 64)
	if v < min {
		return fmt.Sprintf("Below minimum (%s).", m[1])
	}
	if v > max {
		return fmt.Sprintf("Above maximum (%s).", m[2])
	}
	return ""
}

// submit validates the whole draft through the shared
// NormalizeAndValidateSettings and either surfaces per-row errors or opens the
// plan. Nothing is written until the plan is confirmed.
func (s *WindowsMDMOMAURIFormScreen) submit() tea.Cmd {
	if !s.writeOK() {
		return writeBlockedFlash(s.writeSession, "")
	}
	name := strings.TrimSpace(s.nameInput.Value())
	if name == "" {
		name = suggestWindowsPolicyName(s.draft)
		s.nameInput.SetValue(name)
	}
	s.policyName = name
	s.err = ""

	// Clear stale errors, then re-run BOTH the inline pass and the aggregate
	// validator, so every problem for a row surfaces in one pass.
	for i := range s.rows {
		s.rows[i].err = ""
	}
	hasErr := false
	settings := make([]windows_mdm.OMAURISetting, len(s.rows))
	for i := range s.rows {
		r := &s.rows[i]
		if r.kind == windowsRowKindText {
			r.err = validateWindowsRowInline(r)
			if r.err != "" {
				hasErr = true
			}
		}
		settings[i] = windows_mdm.OMAURISetting{URI: r.setting.URI, Format: r.setting.Format, Value: rowValue(*r)}
	}

	normalized, err := windows_mdm.NormalizeAndValidateSettings(settings)
	if err != nil {
		// The aggregate error names rows as "setting N: ..." — map each line back
		// onto its row, accumulating with "; " so an inline numeric error stays first.
		for _, line := range strings.Split(err.Error(), "\n") {
			line = strings.TrimSpace(line)
			for i := range s.rows {
				prefix := fmt.Sprintf("setting %d:", i+1)
				if strings.HasPrefix(line, prefix) {
					if s.rows[i].err != "" {
						s.rows[i].err += "; "
					}
					s.rows[i].err += strings.TrimSpace(strings.TrimPrefix(line, prefix))
				}
			}
		}
		hasErr = true
	}
	if hasErr {
		return nil
	}
	s.normalized = normalized
	if s.mode == formModeEdit && !s.Dirty() {
		return tea.Batch(flashCmd("No changes to save", component.Info), popCmd())
	}
	s.writePlan = s.mdmAction()
	if err := s.writeSession.Check(s.writePlan); err != nil {
		s.err = "Write blocked: " + err.Error()
		return nil
	}
	s.confirm = windowsConfirm(s.writeSession, s.writePlan, s.beforeJSON(), s.policyName, s.sensitivePaths(),
		func(a session.Action) { s.approved = &a })
	s.stage = mdmFormStagePreview
	s.sizeConfirm()
	return nil
}

// secretFlags marks, per normalized row, whether its value is hidden.
func (s *WindowsMDMOMAURIFormScreen) secretFlags() []bool {
	out := make([]bool, len(s.normalized))
	for i := range s.normalized {
		if i < len(s.rows) {
			out[i] = s.rows[i].secret
		}
	}
	return out
}

// before is the previous state shown in the diff (edit only).
func (s *WindowsMDMOMAURIFormScreen) before() t52Payload {
	if s.mode != formModeEdit {
		return t52Payload{}
	}
	return omaPayload(s.origName, s.origRows, nil)
}

func (s *WindowsMDMOMAURIFormScreen) beforeJSON() []byte { return s.before().JSON }

// sensitivePaths is the union of the new and previous payload's hidden values.
func (s *WindowsMDMOMAURIFormScreen) sensitivePaths() []string {
	return union(omaPayload(s.policyName, s.normalized, s.secretFlags()).Sensitive, s.before().Sensitive)
}

// mdmAction is the reviewed action: the exact payload plus the paths whose
// values must never render.
func (s *WindowsMDMOMAURIFormScreen) mdmAction() session.Action {
	target := s.policyName
	if s.mode == formModeEdit {
		target = s.editPolicyID
	}
	p := omaPayload(s.policyName, s.normalized, s.secretFlags())
	return session.NewAction(s.argv(), []string{target}, p.JSON, s.sensitivePaths()...)
}

// authorizeMDM re-checks that the screen still holds the reviewed plan and that
// the session authorizes it. The write path itself goes through Plan.Execute and
// the single-use write command; this is the direct check the guard tests use.
func (s *WindowsMDMOMAURIFormScreen) authorizeMDM() bool {
	s.writeToken = nil
	if s.stage != mdmFormStagePreview {
		s.writeError = "Review the plan before confirming"
		return false
	}
	if s.writeSession == nil {
		s.writeError = "Writes blocked: no session attached"
		return false
	}
	action := s.mdmAction()
	if !reflect.DeepEqual(action, s.writePlan) {
		s.writeError = "Plan changed; review it again"
		return false
	}
	token, err := s.writeSession.Authorize(action)
	if err != nil {
		s.writeError = fmt.Sprintf("Profile %q blocked this write: %v", s.writeSession.Profile(), err)
		return false
	}
	s.writeError = ""
	s.writeToken = token
	return true
}

func (s *WindowsMDMOMAURIFormScreen) sizeConfirm() {
	if s.confirm == nil {
		return
	}
	w, h := windowsFormSize(s.width, s.height)
	s.confirm.SetSize(w, max(h-1, 1))
}

// confirmKey feeds a key to the open confirmation and acts on its outcome.
func (s *WindowsMDMOMAURIFormScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
	c := s.confirm
	c.Update(msg)
	switch {
	case s.approved != nil:
		a := *s.approved
		s.approved, s.confirm = nil, nil
		return s.execute(a)
	case s.discarded:
		s.discarded, s.discarding, s.confirm = false, false, nil
		return popCmd()
	case !c.Confirming():
		s.confirm, s.discarding = nil, false
		if s.stage == mdmFormStagePreview {
			s.stage = mdmFormStageEdit // back to the same draft
		}
		s.refocus()
	}
	return nil
}

// execute runs the confirmed plan, but only if the form still says what was
// reviewed: an edit after the plan was shown must not be saved unseen.
func (s *WindowsMDMOMAURIFormScreen) execute(a session.Action) tea.Cmd {
	if !s.stillReviewed() || !windowsSameAction(s.mdmAction(), a) {
		s.stage = mdmFormStageEdit
		s.err = "The form changed after the plan was shown; nothing was written. Review it again"
		return nil
	}
	s.stage = mdmFormStageCreating
	s.seq++
	name, settings := s.policyName, append([]windows_mdm.OMAURISetting(nil), s.normalized...)
	editID := ""
	if s.mode == formModeEdit {
		editID = s.editPolicyID
	}
	write := windowsWriteCmd(s.writeSession, a, s.seq, editID, windows_mdm.ResolveOMAURITemplate,
		func(t windows_mdm.CustomTemplate) map[string]any {
			return windows_mdm.BuildOMAURIPolicyBody(name, t, settings)
		})
	return tea.Batch(style.SpinTick(s.spinner), write)
}

// stillReviewed is true when the live form still validates to exactly the rows
// and name the plan showed.
func (s *WindowsMDMOMAURIFormScreen) stillReviewed() bool {
	settings := make([]windows_mdm.OMAURISetting, len(s.rows))
	for i, r := range s.rows {
		settings[i] = windows_mdm.OMAURISetting{URI: r.setting.URI, Format: r.setting.Format, Value: rowValue(r)}
	}
	now, err := windows_mdm.NormalizeAndValidateSettings(settings)
	return err == nil && reflect.DeepEqual(now, s.normalized) && strings.TrimSpace(s.nameInput.Value()) == s.policyName
}

func (s *WindowsMDMOMAURIFormScreen) handleResult(m windowsMDMCreateMsg) tea.Cmd {
	if m.seq != s.seq || s.stage != mdmFormStageCreating {
		return nil // a replayed or stale result
	}
	if m.err != nil {
		s.createErr = m.err.Error()
		s.stage = mdmFormStageFailed
		return nil
	}
	s.policyID = m.policyID
	if m.policyName != "" {
		s.policyName = m.policyName
	}
	s.stage = mdmFormStageSuccess
	// The draft shipped; clear it so the browse screen starts fresh.
	s.draft.clear()
	return nil
}

// ── Rendering ──────────────────────────────────────────────────────

func (s *WindowsMDMOMAURIFormScreen) View() string {
	w, h := windowsFormSize(s.width, s.height)
	title := style.Subtitle.Render(clipCells(safe(s.Title()), w))
	if s.confirm != nil {
		return title + "\n" + s.confirm.View()
	}
	switch s.stage {
	case mdmFormStageEdit:
		return s.viewEdit(w, h)
	case mdmFormStageCreating:
		verb := "Creating"
		if s.mode == formModeEdit {
			verb = "Updating"
		}
		return strings.Join(append([]string{title}, wrapLines(fmt.Sprintf("%s %s JumpCloud policy %q%s", s.spinner.View(), verb, safe(s.policyName), style.Glyphs().Ellipsis), w, 0, 3)...), "\n")
	case mdmFormStageSuccess:
		verb := "Policy created."
		if s.mode == formModeEdit {
			verb = "Policy updated."
		}
		out := []string{title, style.Success.Render(verb), ""}
		out = append(out, wrapLines("ID:   "+safe(s.policyID), w, 2, 2)...)
		out = append(out, wrapLines("Name: "+safe(s.policyName), w, 2, 2)...)
		out = append(out, "  Kind: Custom MDM (OMA-URI), device-scoped")
		return strings.Join(out, "\n")
	case mdmFormStageFailed:
		out := []string{title, style.Error.Render("Failed:"), ""}
		out = append(out, wrapLines(safe(s.createErr), w, 2, maxInt(h-5, 1))...)
		return strings.Join(out, "\n")
	}
	return title
}

func (s *WindowsMDMOMAURIFormScreen) viewEdit(w, h int) string {
	head := fmt.Sprintf("Custom MDM (OMA-URI) policy: %d setting(s)", len(s.rows))
	top := []string{style.Subtitle.Render(clipCells(head, w))}
	if s.err != "" {
		for _, l := range wrapLines(safe(s.err), w, 0, 2) {
			top = append(top, style.Error.Render(l))
		}
	}

	// Detail of the focused row: its whole URI, wrapped, never cut to one line.
	var bottom []string
	if r := s.focusedRow(); r != nil {
		bottom = wrapLines("URI: "+safe(r.setting.URI), w, 0, 3)
		if r.secret {
			bottom = append(bottom, style.Help.Render(clipCells("Sensitive: the value is hidden here and in the plan", w)))
		}
	}

	var lines []string
	focusLine := 0
	nameLine := windowsMarker(s.focusIdx == 0) + "Policy name: " + s.nameInput.View()
	if s.focusIdx != 0 {
		nameLine = windowsMarker(false) + "Policy name: " + safe(s.nameInput.Value())
	}
	lines = append(lines, clipCells(nameLine, w))
	labelW := min(max(w*40/100, 14), 44)
	for i := range s.rows {
		focused := s.focusIdx == i+1
		if focused {
			focusLine = len(lines)
		}
		lines = append(lines, s.rowLine(i, focused, w, labelW))
		if e := s.rows[i].err; e != "" {
			for _, l := range wrapLines(safe(e), w, 4, 2) {
				lines = append(lines, style.Error.Render(l))
			}
			if focused {
				focusLine = len(lines) - 1
			}
		}
	}
	budget := max(h-len(top)-len(bottom), 1)
	out := append(top, windowLines(lines, focusLine, budget)...)
	return strings.Join(append(out, bottom...), "\n")
}

// rowLine is one setting: its label, then its value cut to what is left.
func (s *WindowsMDMOMAURIFormScreen) rowLine(i int, focused bool, w, labelW int) string {
	r := &s.rows[i]
	label := clipCells(safe(windowsRowLabel(r.setting)), labelW)
	pad := strings.Repeat(" ", max(labelW-lipgloss.Width(label), 0))
	valueW := max(w-2-labelW-2, 4)
	if r.kind == windowsRowKindText {
		r.text.Width = max(valueW-2, 1)
	}
	line := windowsMarker(focused) + label + pad + "  " + renderWindowsRowValue(*r, focused, valueW)
	if r.setting.Scope == "user" {
		line += " (user)"
	}
	return clipCells(line, w)
}

// renderWindowsRowValue is the value cell. A secret row never shows its value
// unfocused, and a masked input shows only its echo character while focused.
func renderWindowsRowValue(r windowsOMAURIRow, focused bool, w int) string {
	switch r.kind {
	case windowsRowKindText:
		if focused {
			return r.text.View()
		}
		v := r.text.Value()
		switch {
		case v == "":
			return "(empty)"
		case r.secret:
			return "(hidden)"
		}
		return clipCells(safe(v), w)
	case windowsRowKindBool:
		if r.boolValue {
			return "[true]"
		}
		return "[false]"
	case windowsRowKindEnum:
		if r.selectedIdx < 0 || r.selectedIdx >= len(r.options) {
			return ""
		}
		o := r.options[r.selectedIdx]
		line := fmt.Sprintf("[%s] %d/%d", safe(o.Value), r.selectedIdx+1, len(r.options))
		if o.Description != "" {
			line += " " + style.Subtitle.Render(safe(o.Description))
		}
		return clipCells(line, w)
	}
	return ""
}

// windowsRowLabel names a row by its catalog name, or by the tail of its URI
// when the policy holds a node the catalog does not know.
func windowsRowLabel(s windows_mdm.Setting) string {
	if strings.HasPrefix(s.Area, "(") {
		return tailOf(s.URI, 2)
	}
	return s.Area + "/" + s.Name
}
