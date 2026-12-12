package screen

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// AppleMDMPayloadsFormScreen replaces the $EDITOR flow for scalar
// authoring. Each Apple schema key renders as a typed input — text
// for strings, [x]/[ ] for booleans, numeric input with range
// validation for integers/reals, an h/l-cycle option row for
// rangelist enums. Complex types (dictionary, array) surface as
// disabled rows with a hint to drop into $EDITOR via ctrl+e.
//
// Scope is deliberately tight (v1, KLA-454 scalar slice): no nested
// form expansion, no array-of-dict authoring, no live `valuetype`
// regex validation. Power-user shapes route through the existing
// editor screen via ctrl+e.
//
// Create and edit both go through a plan (session.NewPlan) and the shared
// confirmation; nothing is written until a lowercase y, and the write is
// re-checked against the plan at the moment it runs.
type AppleMDMPayloadsFormScreen struct {
	sess      *session.Session
	payload   apple_mdm.Payload
	nameInput textinput.Model
	fields    []mdmFormField
	focusIdx  int // 0 = name input, 1..len(fields)+1 = fields[i-1]

	stage formStage

	// mode selects between create (POST /policies) and edit
	// (PUT /policies/{editPolicyID}). create is the default for the
	// detail-screen `n` flow; edit is set by
	// NewAppleMDMPayloadsFormScreenForEdit when an existing policy
	// is opened from the custom-MDM policy list screen.
	mode         formMode
	editPolicyID string
	// Edit-mode envelope settings preserved verbatim from the
	// decoded policy. Pre-fix (Bugbot PR #54 review) these were
	// dropped on every edit: redispatch always got rewritten to true,
	// RemovalDisallowed always got dropped from the envelope, and
	// the JumpCloud template family always resolved to darwin even
	// for iOS-family policies. Each was a silent data-loss bug.
	editRedispatch        bool
	editRemovalDisallowed bool
	editOSFamily          string
	editOriginalName      string
	// editOriginalValues snapshots the decoded inner-payload dict so
	// keys the form doesn't manage (dictionary, array, date, data —
	// the v1 mdmFieldKindUnsupported set) survive a save round-trip.
	// Pre-fix (Bugbot PR #54 re-review) submit() only carried scalar
	// form fields into the rebuilt mobileconfig; nested settings like
	// wifi's EAPClientConfiguration vanished on edit.
	editOriginalValues map[string]any

	mobileconfig []byte
	review       appleReview
	planned      appleWrite // the write the open plan describes
	baseline     string     // signature of the form as opened, for Dirty

	formErr    string // a problem with the whole form (not one field)
	createErr  string
	policyID   string
	policyName string

	width, height int
}

// formMode toggles the form between authoring a new policy and
// editing an existing one. Affects only the submit path (POST vs PUT)
// and the rendered "Creating…/Updating…" copy.
type formMode int

const (
	formModeCreate formMode = iota
	formModeEdit
)

type formStage int

const (
	mdmFormStageEdit formStage = iota
	mdmFormStagePreview
	mdmFormStageCreating
	mdmFormStageSuccess
	mdmFormStageFailed
)

// mdmFormFieldKind tells the renderer + Value() collector which underlying
// state to look at. Concrete sum type keeps the per-field logic
// readable without an interface table.
type mdmFormFieldKind int

const (
	mdmFieldKindString mdmFormFieldKind = iota
	mdmFieldKindBool
	mdmFieldKindInteger
	mdmFieldKindReal
	mdmFieldKindRangeList
	mdmFieldKindUnsupported // dictionary, array, date, data — needs editor for v1
)

// mdmFormField is one row of the form. Different kinds use different
// underlying state slots; the renderer + Update branches on Kind.
type mdmFormField struct {
	key  apple_mdm.Key
	kind mdmFormFieldKind

	// String / integer / real inputs share the textinput model.
	text textinput.Model
	// secret: derived from the schema (type data, or a name like Password,
	// SharedSecret, Challenge). Masked while typed, never shown otherwise.
	secret bool
	// Live validation error for the current text value. Updated on
	// every keystroke so the operator sees range/type failures inline.
	err string

	// Boolean toggle.
	boolValue bool

	// Rangelist enum (strings or string-renderable values).
	options     []string
	selectedIdx int
}

// NewAppleMDMPayloadsFormScreen builds the form for a payload. Field
// initial values default to the schema's declared Default when
// present so the operator can submit minimal-effort policies.
func NewAppleMDMPayloadsFormScreen(p apple_mdm.Payload) *AppleMDMPayloadsFormScreen {
	name := textinput.New()
	name.Prompt = ""
	name.Placeholder = "e.g. " + suggestPolicyName(p)
	name.CharLimit = 128

	fields := make([]mdmFormField, 0, len(p.Keys))
	for _, k := range p.Keys {
		fields = append(fields, buildMDMFormField(k))
	}

	s := &AppleMDMPayloadsFormScreen{
		payload:   p,
		nameInput: name,
		fields:    fields,
		focusIdx:  0,
		width:     80,
	}
	s.layout()
	s.refocus()
	s.baseline = s.signature()
	return s
}

func buildMDMFormField(k apple_mdm.Key) mdmFormField {
	f := mdmFormField{key: k}

	switch k.Type {
	case "string":
		if len(k.RangeList) > 0 {
			f.kind = mdmFieldKindRangeList
			f.options = make([]string, 0, len(k.RangeList))
			for _, v := range k.RangeList {
				f.options = append(f.options, fmt.Sprintf("%v", v))
			}
			if d, ok := k.Default.(string); ok {
				for i, opt := range f.options {
					if opt == d {
						f.selectedIdx = i
						break
					}
				}
			}
			return f
		}
		f.kind = mdmFieldKindString
		f.text = textinput.New()
		f.text.Prompt = ""
		f.text.CharLimit = 256
		if appleKeySecret(k) {
			// A Wi-Fi password, shared secret or SCEP challenge: masked while
			// typed and never printed back.
			f.secret = true
			f.text.EchoMode = textinput.EchoPassword
		}
		if d, ok := k.Default.(string); ok {
			f.text.SetValue(d)
		}
		return f

	case "boolean":
		f.kind = mdmFieldKindBool
		if d, ok := k.Default.(bool); ok {
			f.boolValue = d
		}
		return f

	case "integer":
		f.kind = mdmFieldKindInteger
		f.text = textinput.New()
		f.text.Prompt = ""
		f.text.CharLimit = 20
		switch d := k.Default.(type) {
		case int:
			f.text.SetValue(strconv.Itoa(d))
		case int64:
			f.text.SetValue(strconv.FormatInt(d, 10))
		case float64:
			f.text.SetValue(strconv.FormatFloat(d, 'f', -1, 64))
		}
		return f

	case "real":
		f.kind = mdmFieldKindReal
		f.text = textinput.New()
		f.text.Prompt = ""
		f.text.CharLimit = 32
		switch d := k.Default.(type) {
		case float64:
			f.text.SetValue(strconv.FormatFloat(d, 'f', -1, 64))
		case int:
			f.text.SetValue(strconv.Itoa(d))
		}
		return f

	default:
		// dictionary, array, date, data — unsupported in v1 scope.
		// The row renders disabled; submitting still works if the key
		// is optional, and Ctrl-E drops to the $EDITOR flow for the
		// power-user case.
		f.kind = mdmFieldKindUnsupported
		return f
	}
}

func (s *AppleMDMPayloadsFormScreen) Title() string {
	if s.mode == formModeEdit {
		return "Edit: " + safe(s.policyName)
	}
	return "Author: " + safe(s.payload.Type)
}

// SetSession attaches the session; it gates ctrl+s and the final write.
func (s *AppleMDMPayloadsFormScreen) SetSession(v *session.Session) {
	s.sess = v
	s.review.close()
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMPayloadsFormScreen) HelpKeys() string { return hints(s.Bindings()) }

// signature is the form's editable state as one string, for Dirty.
func (s *AppleMDMPayloadsFormScreen) signature() string {
	var b strings.Builder
	b.WriteString(s.nameInput.Value())
	for _, f := range s.fields {
		fmt.Fprintf(&b, "\x00%v|%d|%s", f.boolValue, f.selectedIdx, f.text.Value())
	}
	return b.String()
}

// Dirty reports edited values, so a clean form can be left with ctrl+o or H and
// an edited one cannot be dropped by accident.
func (s *AppleMDMPayloadsFormScreen) Dirty() bool {
	return s.stage != mdmFormStageSuccess && s.signature() != s.baseline
}

// Busy is true while the write is in flight, so nothing can quit and drop its result.
func (s *AppleMDMPayloadsFormScreen) Busy() bool { return s.stage == mdmFormStageCreating }

// Confirming reports the plan or discard prompt, which owns the next key.
func (s *AppleMDMPayloadsFormScreen) Confirming() bool { return s.review.open() }

// TextInputActive is true when any text-style field has focus, so the
// app-level Quit shortcut doesn't intercept typed characters.
func (s *AppleMDMPayloadsFormScreen) TextInputActive() bool {
	if s.stage != mdmFormStageEdit || s.review.open() {
		return false
	}
	if s.focusIdx == 0 {
		return true
	}
	idx := s.focusIdx - 1
	if idx < 0 || idx >= len(s.fields) {
		return false
	}
	switch s.fields[idx].kind {
	case mdmFieldKindString, mdmFieldKindInteger, mdmFieldKindReal:
		return true
	}
	return false
}

func (s *AppleMDMPayloadsFormScreen) Init() tea.Cmd { return textinput.Blink }

// focusedField is the field under focus, or nil on the name input.
func (s *AppleMDMPayloadsFormScreen) focusedField() *mdmFormField {
	if s.focusIdx < 1 || s.focusIdx > len(s.fields) {
		return nil
	}
	return &s.fields[s.focusIdx-1]
}

func (s *AppleMDMPayloadsFormScreen) focusKind(kinds ...mdmFormFieldKind) bool {
	f := s.focusedField()
	if f == nil {
		return false
	}
	for _, k := range kinds {
		if f.kind == k {
			return true
		}
	}
	return false
}

// Bindings are the keys of the current stage; footer, help and dispatch share
// them. Text fields own printable keys, so h, l and space are bound only while
// a toggle or an option row has focus.
func (s *AppleMDMPayloadsFormScreen) Bindings() []binding.Binding {
	switch {
	case s.review.open():
		return s.review.bindings(s.confirmKey)
	case s.stage == mdmFormStageCreating:
		return []binding.Binding{hid(teach("Saving, wait for it to finish"), nil, "esc")}
	case s.stage == mdmFormStageSuccess || s.stage == mdmFormStageFailed:
		return []binding.Binding{adv(groupNav, 90, "esc", "close", []string{"esc"}, popCmd, nil), hid(popCmd, nil, "enter")}
	case s.stage == mdmFormStagePreview: // a plan stage without its confirmation: back out
		return []binding.Binding{adv(groupNav, 90, "esc", "back to form", []string{"esc"}, func() tea.Cmd { s.stage = mdmFormStageEdit; return nil }, nil)}
	}
	update := s.mode == formModeEdit
	writeOK := func() bool { return appleWriteAvailable(s.sess, update) }
	move := func(d int) func() tea.Cmd { return func() tea.Cmd { s.advanceFocus(d); return nil } }
	option := func(d int) func() tea.Cmd { return func() tea.Cmd { s.step(d); return nil } }
	toggle := func() bool { return s.focusKind(mdmFieldKindBool) }
	options := func() bool { return s.focusKind(mdmFieldKindRangeList) }
	return []binding.Binding{
		adv(groupAct, 100, "ctrl+s", "review", []string{"ctrl+s"}, func() tea.Cmd { _, c := s.submit(); return c }, writeOK),
		hid(func() tea.Cmd {
			return writeBlockedFlash(s.sess, "no authorizable CLI path to "+map[bool]string{false: "create", true: "update"}[update]+" a policy")
		}, func() bool { return !writeOK() }, "ctrl+s"),
		adv(groupNav, 90, "tab", "next", []string{"tab", "down"}, move(1), nil),
		adv(groupNav, 80, "shift+tab", "prev", []string{"shift+tab", "up"}, move(-1), nil),
		adv(groupAct, 85, "space", "toggle", []string{" ", "enter"}, option(1), toggle),
		adv(groupAct, 85, "space", "next option", []string{" ", "right", "l"}, option(1), options),
		adv(groupAct, 84, "left", "prev option", []string{"left", "h"}, option(-1), options),
		adv(groupAct, 70, "ctrl+e", "editor", []string{"ctrl+e"}, s.toEditor, nil),
		adv(groupNav, 50, "esc", "cancel", []string{"esc"}, s.leave, nil),
		hid(s.leave, nil, "ctrl+o"),
	}
}

// step flips a toggle or cycles an option row by d (it wraps, so the key always acts).
func (s *AppleMDMPayloadsFormScreen) step(d int) {
	f := s.focusedField()
	switch {
	case f == nil:
	case f.kind == mdmFieldKindBool:
		f.boolValue = !f.boolValue
	case f.kind == mdmFieldKindRangeList:
		f.selectedIdx = (f.selectedIdx + d + len(f.options)) % len(f.options)
	}
}

// toEditor hands the same payload to the $EDITOR flow. The form values are
// not carried over (the editor scaffold is schema-derived), so an edited form
// asks first.
func (s *AppleMDMPayloadsFormScreen) toEditor() tea.Cmd {
	payload := s.payload
	to := func() tea.Cmd {
		return func() tea.Msg { return tui.ReplaceScreenMsg{Screen: NewAppleMDMPayloadsAuthoringScreen(payload)} }
	}
	if s.Dirty() {
		s.review.discard("Drop these values and open the editor?", to, s.width, s.height)
		return nil
	}
	return to()
}

// leave goes back, asking first when there are unsaved edits.
func (s *AppleMDMPayloadsFormScreen) leave() tea.Cmd {
	if !s.Dirty() {
		return popCmd()
	}
	s.review.discard("Discard changes?", popCmd, s.width, s.height)
	return nil
}

func (s *AppleMDMPayloadsFormScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.layout()
		s.review.size(m.Width, m.Height)
		return s, nil

	case applePolicyAuthorCreateMsg:
		return s.handleCreateFinished(m)

	case tea.KeyMsg:
		if s.review.open() {
			return s, s.confirmKey(m)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.stage == mdmFormStageEdit {
			return s.routeFocused(m)
		}
	}
	return s, nil
}

// confirmKey feeds a key to the open confirmation and acts on its outcome.
func (s *AppleMDMPayloadsFormScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
	then := s.review.then
	out, a := s.review.feed(msg)
	switch out {
	case reviewApproved:
		return s.execute(a)
	case reviewDiscarded:
		return then()
	case reviewRefused:
		s.stage, s.formErr = mdmFormStageEdit, "Write not authorized; review the plan again"
	case reviewDeclined:
		s.stage = mdmFormStageEdit
	}
	return nil
}

// routeFocused dispatches a key to the currently-focused text input.
func (s *AppleMDMPayloadsFormScreen) routeFocused(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	if s.focusIdx == 0 {
		s.nameInput, cmd = s.nameInput.Update(msg)
		return s, cmd
	}
	f := s.focusedField()
	if f == nil {
		return s, nil
	}
	switch f.kind {
	case mdmFieldKindString:
		f.text, cmd = f.text.Update(msg)
	case mdmFieldKindInteger, mdmFieldKindReal:
		f.text, cmd = f.text.Update(msg)
		f.err = validateMDMFieldNumeric(f)
	}
	return s, cmd
}

// advanceFocus moves between the name input and the form fields,
// skipping unsupported rows (they're disabled and have no editable
// state). Wraps around the ends.
func (s *AppleMDMPayloadsFormScreen) advanceFocus(delta int) {
	n := len(s.fields) + 1 // +1 for the name input
	for i := 0; i < n; i++ {
		s.focusIdx = (s.focusIdx + delta + n) % n
		if s.focusIdx == 0 {
			s.refocus()
			return
		}
		if s.fields[s.focusIdx-1].kind != mdmFieldKindUnsupported {
			s.refocus()
			return
		}
	}
}

// refocus updates the textinput focus state to match focusIdx. Only
// one text input is focused at a time so the cursor blink is sane.
func (s *AppleMDMPayloadsFormScreen) refocus() {
	s.nameInput.Blur()
	for i := range s.fields {
		if s.fields[i].kind == mdmFieldKindString ||
			s.fields[i].kind == mdmFieldKindInteger ||
			s.fields[i].kind == mdmFieldKindReal {
			s.fields[i].text.Blur()
		}
	}
	if s.focusIdx == 0 {
		s.nameInput.Focus()
		return
	}
	idx := s.focusIdx - 1
	if idx < 0 || idx >= len(s.fields) {
		return
	}
	switch s.fields[idx].kind {
	case mdmFieldKindString, mdmFieldKindInteger, mdmFieldKindReal:
		s.fields[idx].text.Focus()
	}
}

// labelWidth and valueWidth split a row: marker, star, label, two spaces, value.
func (s *AppleMDMPayloadsFormScreen) labelWidth() int { return max(10, min(32, s.width/3)) }
func (s *AppleMDMPayloadsFormScreen) valueWidth() int {
	return max(6, s.width-2-2-s.labelWidth()-2)
}

// layout sizes every text input to the room its row leaves, so the cursor
// scrolls inside the input instead of pushing the row past the edge.
func (s *AppleMDMPayloadsFormScreen) layout() {
	w := max(s.valueWidth()-1, 4)
	s.nameInput.Width = max(s.width-2-len("Policy name: ")-1, 8) // marker, label, cursor
	for i := range s.fields {
		s.fields[i].text.Width = w
	}
}

// typedValues turns the field state into the validated values the profile is
// built from. Problems land on the fields; ok is false when any remain.
//
// Both validation passes run regardless of which finds problems first, so the
// operator sees every error at once (Bugbot PR #53 re-review).
func (s *AppleMDMPayloadsFormScreen) typedValues() (typed map[string]any, ok bool) {
	// Clear stale inline errors from any prior attempt (Bugbot PR #53 review).
	for i := range s.fields {
		s.fields[i].err = ""
	}
	hasFieldErr := false
	for i := range s.fields {
		f := &s.fields[i]
		if f.kind == mdmFieldKindInteger || f.kind == mdmFieldKindReal {
			f.err = validateMDMFieldNumeric(f)
			hasFieldErr = hasFieldErr || f.err != ""
		}
	}

	values := s.collectValues()
	// In edit mode, merge back any unsupported-type keys from the
	// original decoded policy so they survive the round-trip. The
	// form doesn't render dictionary / array / date / data fields,
	// but the policy carried them; emitting without them would strip
	// nested settings the operator never asked to remove (Bugbot
	// PR #54 re-review).
	if s.mode == formModeEdit {
		for _, f := range s.fields {
			if f.kind != mdmFieldKindUnsupported {
				continue
			}
			if v, ok := s.editOriginalValues[f.key.Name]; ok {
				values[f.key.Name] = v
			}
		}
	}
	typed, err := apple_mdm.CoerceAndValidate(s.payload, values)
	if err != nil {
		msg := err.Error()
		for i := range s.fields {
			// Don't overwrite a more specific numeric error with the
			// catch-all schema error.
			if s.fields[i].err != "" {
				continue
			}
			if strings.Contains(msg, "key "+strconv.Quote(s.fields[i].key.Name)) {
				s.fields[i].err = "Invalid value (see schema)"
			}
		}
		hasFieldErr = true
	}
	return typed, !hasFieldErr
}

// write is the reviewed write for these values.
func (s *AppleMDMPayloadsFormScreen) write(typed map[string]any, mobileconfig []byte) appleWrite {
	w := appleWrite{
		name: s.policyName, payload: s.payload, osFamily: apple_mdm.OSFamilyDarwin, redispatch: true,
		values: typed, mobileconfig: mobileconfig,
	}
	if s.mode == formModeEdit {
		// In edit mode the OS family rides from the decoded policy's template
		// (pre-fix this always used darwin and an iOS edit got silently
		// reassigned to the macOS template). In create mode v1 only supports
		// darwin; iOS support is tracked as KLA-450.
		w.update, w.policyID, w.osFamily, w.redispatch = true, s.editPolicyID, s.editOSFamily, s.editRedispatch
		w.removalDisallowed = s.editRemovalDisallowed
		w.beforeName, w.beforeValues = s.editOriginalName, s.editOriginalValues
	}
	return w
}

// submit validates, emits the profile and opens the plan. Validation failures
// surface inline per field; nothing is written until the plan is confirmed.
func (s *AppleMDMPayloadsFormScreen) submit() (tea.Model, tea.Cmd) {
	update := s.mode == formModeEdit
	if !appleWriteAvailable(s.sess, update) {
		return s, writeBlockedFlash(s.sess, "no authorizable CLI path to save this policy")
	}
	s.formErr = ""
	name := strings.TrimSpace(s.nameInput.Value())
	if name == "" {
		name = suggestPolicyName(s.payload)
		s.nameInput.SetValue(name)
	}
	s.policyName = name

	typed, ok := s.typedValues()
	if !ok {
		s.formErr = "Fix the fields marked below"
		return s, nil
	}
	// Preserve the envelope's PayloadRemovalDisallowed in edit mode.
	// Pre-fix (Bugbot PR #54 review) the rebuilt mobileconfig omitted
	// the flag and JC silently downgraded the policy's removal lock.
	envelopeOpts := apple_mdm.EnvelopeOpts{DisplayName: s.policyName}
	if update {
		envelopeOpts.RemovalDisallowed = s.editRemovalDisallowed
	}
	var buf bytes.Buffer
	if err := apple_mdm.EmitMobileconfig(&buf, envelopeOpts,
		[]apple_mdm.PayloadInstance{{Schema: s.payload, Values: typed, DisplayName: s.policyName}}); err != nil {
		s.formErr = "Could not build the profile: " + err.Error()
		return s, nil
	}
	s.mobileconfig = buf.Bytes()
	w := s.write(typed, s.mobileconfig)
	plan, _, err := w.plan(s.sess)
	if err != nil {
		s.formErr = err.Error()
		return s, nil
	}
	s.planned = w
	s.review.plan(s.sess, plan, s.width, s.height)
	s.stage = mdmFormStagePreview
	return s, nil
}

// collectValues turns the field state into the map[string]any the
// validator expects. Empty strings and unsupported fields are
// skipped — the validator's required-key check then catches any
// required fields the operator left blank.
func (s *AppleMDMPayloadsFormScreen) collectValues() map[string]any {
	out := make(map[string]any, len(s.fields))
	for _, f := range s.fields {
		switch f.kind {
		case mdmFieldKindString:
			v := strings.TrimSpace(f.text.Value())
			if v == "" {
				continue
			}
			out[f.key.Name] = v
		case mdmFieldKindBool:
			out[f.key.Name] = f.boolValue
		case mdmFieldKindInteger:
			v := strings.TrimSpace(f.text.Value())
			if v == "" {
				continue
			}
			if n, err := strconv.Atoi(v); err == nil {
				out[f.key.Name] = n
			}
		case mdmFieldKindReal:
			v := strings.TrimSpace(f.text.Value())
			if v == "" {
				continue
			}
			if x, err := strconv.ParseFloat(v, 64); err == nil {
				out[f.key.Name] = x
			}
		case mdmFieldKindRangeList:
			if f.selectedIdx >= 0 && f.selectedIdx < len(f.options) {
				out[f.key.Name] = f.options[f.selectedIdx]
			}
		}
	}
	return out
}

// validateMDMFieldNumeric returns a short inline error for numeric
// fields that fail parse or range constraints. Used as the inline
// validation source so the operator sees feedback per keystroke.
func validateMDMFieldNumeric(f *mdmFormField) string {
	v := strings.TrimSpace(f.text.Value())
	if v == "" {
		// Empty is OK at field level; required-check fires later.
		return ""
	}
	if f.kind == mdmFieldKindInteger {
		n, err := strconv.Atoi(v)
		if err != nil {
			return "Not a whole number."
		}
		return mdmNumericRangeErr(f.key, float64(n))
	}
	if f.kind == mdmFieldKindReal {
		x, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return "Not a number."
		}
		return mdmNumericRangeErr(f.key, x)
	}
	return ""
}

func mdmNumericRangeErr(k apple_mdm.Key, v float64) string {
	if k.Range == nil {
		return ""
	}
	if min, ok := toFloatMDMForm(k.Range.Min); ok && v < min {
		return fmt.Sprintf("Below minimum (%v).", k.Range.Min)
	}
	if max, ok := toFloatMDMForm(k.Range.Max); ok && v > max {
		return fmt.Sprintf("Above maximum (%v).", k.Range.Max)
	}
	return ""
}

func toFloatMDMForm(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float32:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

// NewAppleMDMPayloadsFormScreenForEdit returns a form screen
// pre-populated from a DecodedPolicy. On submit the screen runs
// PUT /policies/{policyID} instead of POST /policies — the same form
// UX, just routed to the update endpoint.
//
// Pre-population walks Schema.Keys and looks up each field's current
// value in decoded.Values. Types are coerced through fmt.Sprintf for
// numeric fields because howett.net/plist decodes integers as uint64
// and the form holds them as textinput strings.
func NewAppleMDMPayloadsFormScreenForEdit(decoded apple_mdm.DecodedPolicy) *AppleMDMPayloadsFormScreen {
	s := NewAppleMDMPayloadsFormScreen(decoded.Schema)
	s.mode = formModeEdit
	s.editPolicyID = decoded.PolicyID
	s.editRedispatch = decoded.Redispatch
	s.editRemovalDisallowed = decoded.RemovalDisallowed
	s.editOriginalValues = decoded.Values
	s.editOSFamily = apple_mdm.OSFamilyFromTemplateName(decoded.TemplateName)
	if s.editOSFamily == "" {
		// Fall back to darwin only if the policy's template was
		// unparseable — saves the operator a hard failure on weird
		// data while still defaulting to the most common case.
		s.editOSFamily = apple_mdm.OSFamilyDarwin
	}
	s.nameInput.SetValue(decoded.PolicyName)
	s.policyName = decoded.PolicyName
	s.editOriginalName = decoded.PolicyName

	for i := range s.fields {
		f := &s.fields[i]
		v, ok := decoded.Values[f.key.Name]
		if !ok {
			continue
		}
		switch f.kind {
		case mdmFieldKindString:
			if str, ok := v.(string); ok {
				f.text.SetValue(str)
			}
		case mdmFieldKindBool:
			if b, ok := v.(bool); ok {
				f.boolValue = b
			}
		case mdmFieldKindInteger, mdmFieldKindReal:
			f.text.SetValue(fmt.Sprintf("%v", v))
		case mdmFieldKindRangeList:
			target := fmt.Sprintf("%v", v)
			for j, opt := range f.options {
				if opt == target {
					f.selectedIdx = j
					break
				}
			}
		}
	}
	s.baseline = s.signature()
	return s
}

// execute runs the confirmed plan, but only if the form still says what was
// reviewed: an edit after the plan was shown must not be saved unseen. The
// profile bytes are the ones the plan's digest names.
func (s *AppleMDMPayloadsFormScreen) execute(a session.Action) tea.Cmd {
	typed, ok := s.typedValues()
	w := s.write(typed, s.planned.mobileconfig)
	cur, err := w.action()
	if !ok || err != nil || !sameAction(cur, a) {
		s.stage, s.formErr = mdmFormStageEdit, "The form changed after the plan was shown; nothing was saved. Review it again"
		return nil
	}
	s.stage = mdmFormStageCreating
	return w.run(s.sess, v2For(s.sess, newV2ClientForAuthoring), a)
}

func (s *AppleMDMPayloadsFormScreen) handleCreateFinished(msg applePolicyAuthorCreateMsg) (tea.Model, tea.Cmd) {
	if s.stage != mdmFormStageCreating {
		return s, nil // a replayed or stale result changes nothing
	}
	if msg.err != nil {
		s.createErr = msg.err.Error()
		s.stage = mdmFormStageFailed
		return s, nil
	}
	s.policyID = msg.policyID
	s.policyName = msg.policyName
	s.stage = mdmFormStageSuccess
	return s, func() tea.Msg { return tui.RefreshListMsg{} }
}

// ── Rendering ──────────────────────────────────────────────────────

func (s *AppleMDMPayloadsFormScreen) View() string {
	w := max(s.width, 20)
	switch {
	case s.review.open():
		return s.review.confirm.View()
	case s.stage == mdmFormStageEdit:
		return s.viewEdit(w)
	case s.stage == mdmFormStageCreating:
		verb := "Creating"
		if s.mode == formModeEdit {
			verb = "Updating"
		}
		return strings.Join(wrapCells(fmt.Sprintf("%s %s JumpCloud policy %q%s", style.Glyphs().Spinner.Frames[0], verb, safe(s.policyName), style.Glyphs().Ellipsis), w), "\n")
	case s.stage == mdmFormStageSuccess:
		verb := "Policy created."
		if s.mode == formModeEdit {
			verb = "Policy updated."
		}
		lines := []string{style.Success.Render(verb), ""}
		for _, l := range []string{"ID:   " + safe(s.policyID), "Name: " + safe(s.policyName), "Type: " + safe(s.payload.Type)} {
			lines = append(lines, wrapCells("  "+l, w)...)
		}
		return strings.Join(lines, "\n")
	case s.stage == mdmFormStageFailed:
		return strings.Join(append([]string{style.Error.Render("Failed:"), ""}, wrapCells("  "+safe(s.createErr), w)...), "\n")
	}
	return ""
}

func (s *AppleMDMPayloadsFormScreen) viewEdit(w int) string {
	head := []string{style.Subtitle.Render(cellTrunc("Payload: "+safe(s.payload.Type)+titleSuffix(s.payload.Title), w))}
	if s.formErr != "" {
		head = append(head, t51Wrapped(style.Error, s.formErr, w, 2)...)
	}

	var lines []string
	focus := 0
	add := func(l string, focused bool) {
		if focused {
			focus = len(lines)
		}
		lines = append(lines, l)
	}
	add(mdmFocusMarker(s.focusIdx == 0)+cellTrunc("Policy name: "+s.nameInput.View(), w-2), s.focusIdx == 0)
	add("", false)

	// Group fields by required / optional / unsupported.
	required := s.mdmFieldIndices(func(f mdmFormField) bool {
		return strings.ToLower(f.key.Presence) == "required" && f.kind != mdmFieldKindUnsupported
	})
	optional := s.mdmFieldIndices(func(f mdmFormField) bool {
		pres := strings.ToLower(f.key.Presence)
		return (pres == "optional" || pres == "") && f.kind != mdmFieldKindUnsupported
	})
	unsupported := s.mdmFieldIndices(func(f mdmFormField) bool { return f.kind == mdmFieldKindUnsupported })

	section := func(title string, idxs []int, star func(int) bool) {
		if len(idxs) == 0 {
			return
		}
		add(style.SectionHeader.Render(cellTrunc(title, w)), false)
		for _, idx := range idxs {
			row, errLine := s.renderMDMFieldRow(idx, star(idx), w)
			add(row, s.focusIdx == idx+1)
			if errLine != "" {
				add(errLine, false)
			}
		}
		add("", false)
	}
	section("Required", required, func(int) bool { return true })
	section("Optional", optional, func(int) bool { return false })
	// Required-presence on a complex-type key must still surface the `*` marker
	// so the operator sees ctrl+e is not optional for this payload (Bugbot PR #53).
	section("Complex types: ctrl+e opens the editor to set them", unsupported, func(i int) bool {
		return strings.ToLower(s.fields[i].key.Presence) == "required"
	})
	if len(required)+len(optional) == 0 {
		add(style.Subtitle.Render(cellTrunc("No scalar fields in this payload. Press ctrl+e to use the editor.", w)), false)
	}

	budget := 0
	if s.height > 0 {
		budget = max(s.height-len(head), 1)
	}
	return strings.Join(append(head, windowLines(lines, focus, budget)...), "\n")
}

func titleSuffix(title string) string {
	if title == "" {
		return ""
	}
	return " " + style.Glyphs().Dash + " " + safe(title)
}

// mdmFieldIndices selects indices into s.fields whose entry matches pred.
// Used to bucket the form into required / optional / unsupported.
func (s *AppleMDMPayloadsFormScreen) mdmFieldIndices(pred func(mdmFormField) bool) []int {
	var out []int
	for i, f := range s.fields {
		if pred(f) {
			out = append(out, i)
		}
	}
	return out
}

// renderMDMFieldRow is one field as a row of at most w cells, plus its inline
// error line (empty when there is none).
func (s *AppleMDMPayloadsFormScreen) renderMDMFieldRow(idx int, required bool, w int) (row, errLine string) {
	f := s.fields[idx]
	focused := s.focusIdx == idx+1
	star := " "
	if required {
		star = style.Error.Render("*")
	}
	lw := s.labelWidth()
	label := cellTrunc(safe(f.key.Name), lw)
	label += strings.Repeat(" ", max(lw-lipgloss.Width(label), 0))
	row = mdmFocusMarker(focused) + star + " " + label + "  " + cellTrunc(renderMDMFormFieldValue(f, focused, s.valueWidth()), s.valueWidth())
	if f.err != "" {
		errLine = style.Error.Render(cellTrunc("    "+safe(f.err), w))
	}
	return row, errLine
}

func renderMDMFormFieldValue(f mdmFormField, focused bool, w int) string {
	switch f.kind {
	case mdmFieldKindString, mdmFieldKindInteger, mdmFieldKindReal:
		if focused {
			return f.text.View()
		}
		v := f.text.Value()
		switch {
		case v == "":
			v = "(empty)"
		case f.secret:
			v = "(set, hidden)" // never print a secret back
		}
		return safe(v)
	case mdmFieldKindBool:
		if f.boolValue {
			return "[x]"
		}
		return "[ ]"
	case mdmFieldKindRangeList:
		var parts []string
		for i, opt := range f.options {
			if i == f.selectedIdx {
				parts = append(parts, "["+safe(opt)+"]")
			} else {
				parts = append(parts, safe(opt))
			}
		}
		if all := strings.Join(parts, "  "); lipgloss.Width(all) <= w || len(f.options) == 0 {
			return all
		}
		return fmt.Sprintf("[%s] (%d/%d)", safe(f.options[f.selectedIdx]), f.selectedIdx+1, len(f.options))
	case mdmFieldKindUnsupported:
		return style.Subtitle.Render(fmt.Sprintf("(%s: complex, set via editor)", safe(f.key.Type)))
	}
	return ""
}

func mdmFocusMarker(focused bool) string {
	if focused {
		return style.Glyphs().Focus + " "
	}
	return "  "
}
