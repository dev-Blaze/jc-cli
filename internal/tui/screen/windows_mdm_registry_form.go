package screen

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// WindowsMDMRegistryFormScreen authors a JumpCloud "Advanced: Custom Registry
// Keys" policy (KLA-462), or edits one: a free-form row editor (no catalog
// behind it; registry keys are operator knowledge). Each row is location / value
// name / type / data; the type cycles through windows_mdm.RegistryRegTypes().
//
// ctrl+s validates every row through NormalizeAndValidateKeys (hive-prefix
// rejection, 32-bit DWORD range, length limits), then shows the plan in the
// shared confirmation; only a lowercase y writes. The data of every row whose
// key path or value name looks secret is masked while typing and hidden in the
// plan, decided per row from what is typed, never once per form.
type WindowsMDMRegistryFormScreen struct {
	writeSession *session.Session
	writePlan    session.Action
	writeToken   *session.Authorization
	writeError   string
	nameInput    textinput.Model
	rows         []windowsRegistryRow

	// focusIdx: 0 = policy name; then rows are 3 inputs + 1 cycle each,
	// addressed as 1 + row*4 + sub (sub: 0 location, 1 value name, 2 type, 3 data).
	focusIdx int

	stage formStage

	// mode selects between create (POST) and edit (PUT).
	mode         formMode
	editPolicyID string
	// The edit baseline: what was loaded, for Dirty and the plan's before side.
	origName string
	origRows []windows_mdm.RegistryKey

	confirm    *component.Confirm
	approved   *session.Action
	discarding bool
	discarded  bool
	normalized []windows_mdm.RegistryKey

	seq        int
	spinner    spinner.Model
	err        string
	createErr  string
	policyID   string
	policyName string

	width, height int
}

// windowsRegistryRow is one registry key row: three text inputs and a type cycle.
type windowsRegistryRow struct {
	location textinput.Model
	name     textinput.Model
	typeIdx  int
	data     textinput.Model
	err      string
}

func newWindowsRegistryRow() windowsRegistryRow {
	loc := textinput.New()
	loc.Placeholder = `SOFTWARE\Policies\...`
	loc.CharLimit = 255
	name := textinput.New()
	name.Placeholder = "ValueName"
	name.CharLimit = 99
	data := textinput.New()
	data.Placeholder = "data"
	data.CharLimit = 512
	return windowsRegistryRow{location: loc, name: name, data: data}
}

// secret decides from what is typed now whether this row's data is hidden.
func (r windowsRegistryRow) secret() bool {
	return windowsRegistrySecret(windows_mdm.RegistryKey{Location: r.location.Value(), ValueName: r.name.Value()})
}

// mask hides the data input's echo while the row is secret. It runs after every
// edit, so typing a secret-looking name masks the data typed before it too.
func (r *windowsRegistryRow) mask() {
	if r.secret() {
		r.data.EchoMode, r.data.EchoCharacter = textinput.EchoPassword, '*'
	} else {
		r.data.EchoMode = textinput.EchoNormal
	}
}

// NewWindowsMDMRegistryFormScreen starts with one empty row.
func NewWindowsMDMRegistryFormScreen() *WindowsMDMRegistryFormScreen {
	name := textinput.New()
	name.Placeholder = "e.g. Disable Autorun"
	name.CharLimit = 128

	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner

	s := &WindowsMDMRegistryFormScreen{nameInput: name, rows: []windowsRegistryRow{newWindowsRegistryRow()}, spinner: sp}
	s.refocus()
	return s
}

// NewWindowsMDMRegistryFormScreenForEdit builds the row editor pre-populated
// from a decoded Custom Registry Keys policy; submit routes to PUT /policies/{id}.
func NewWindowsMDMRegistryFormScreenForEdit(decoded windows_mdm.DecodedPolicy) *WindowsMDMRegistryFormScreen {
	s := NewWindowsMDMRegistryFormScreen()
	s.mode = formModeEdit
	s.editPolicyID = decoded.PolicyID
	s.nameInput.SetValue(decoded.PolicyName)
	s.policyName, s.origName = decoded.PolicyName, decoded.PolicyName

	types := windows_mdm.RegistryRegTypes()
	rows := make([]windowsRegistryRow, 0, len(decoded.Keys))
	for _, k := range decoded.Keys {
		r := newWindowsRegistryRow()
		r.location.SetValue(k.Location)
		r.name.SetValue(k.ValueName)
		r.data.SetValue(k.Data)
		for i, t := range types {
			if strings.EqualFold(t, k.RegType) {
				r.typeIdx = i
				break
			}
		}
		r.mask()
		rows = append(rows, r)
	}
	s.rows = rows
	s.origRows = s.collectKeys()
	s.refocus()
	return s
}

func (s *WindowsMDMRegistryFormScreen) Title() string {
	if s.mode == formModeEdit {
		return "Edit: Windows registry policy"
	}
	return "Windows Registry Policy"
}

func (s *WindowsMDMRegistryFormScreen) SetSession(v *session.Session) {
	s.writeSession = v
	s.writeToken = nil
}

func (s *WindowsMDMRegistryFormScreen) argv() []string {
	if s.mode == formModeEdit {
		return policyUpdArgv
	}
	return regCreateArgv
}

func (s *WindowsMDMRegistryFormScreen) writeOK() bool {
	return windowsWriteOK(s.writeSession, s.argv()...)
}

// slotCount is the total number of focusable slots.
func (s *WindowsMDMRegistryFormScreen) slotCount() int { return 1 + len(s.rows)*4 }

// slotFor decodes focusIdx into (row, sub); row == -1 means the name input.
func (s *WindowsMDMRegistryFormScreen) slotFor(focusIdx int) (row, sub int) {
	if focusIdx <= 0 {
		return -1, 0
	}
	return (focusIdx - 1) / 4, (focusIdx - 1) % 4
}

func (s *WindowsMDMRegistryFormScreen) TextInputActive() bool {
	if s.stage != mdmFormStageEdit || s.confirm != nil {
		return false
	}
	row, sub := s.slotFor(s.focusIdx)
	if row == -1 {
		return true
	}
	return sub != 2 // every sub-slot except the type cycle is a text input
}

// Confirming reports the plan or discard prompt, which owns the next key.
func (s *WindowsMDMRegistryFormScreen) Confirming() bool { return s.confirm != nil }

// Busy is true while the write is in flight.
func (s *WindowsMDMRegistryFormScreen) Busy() bool { return s.stage == mdmFormStageCreating }

// Dirty is true when leaving would lose typed work: anything beyond the empty
// starting form (create), or any difference from the loaded policy (edit).
func (s *WindowsMDMRegistryFormScreen) Dirty() bool {
	if s.stage == mdmFormStageSuccess || s.stage == mdmFormStageCreating {
		return false
	}
	keys := s.collectKeys()
	if s.mode != formModeEdit {
		types := windows_mdm.RegistryRegTypes()
		if strings.TrimSpace(s.nameInput.Value()) != "" || len(keys) > 1 {
			return true
		}
		k := keys[0]
		return k.Location != "" || k.ValueName != "" || k.Data != "" || k.RegType != types[0]
	}
	if strings.TrimSpace(s.nameInput.Value()) != s.origName || len(keys) != len(s.origRows) {
		return true
	}
	for i := range keys {
		if keys[i] != s.origRows[i] {
			return true
		}
	}
	return false
}

func (s *WindowsMDMRegistryFormScreen) Init() tea.Cmd { return textinput.Blink }

func (s *WindowsMDMRegistryFormScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
			return s, s.routeFocused(m)
		}
	}
	return s, nil
}

// Bindings are the keys of the current state only.
func (s *WindowsMDMRegistryFormScreen) Bindings() []binding.Binding {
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
	row, sub := s.slotFor(s.focusIdx)
	return []binding.Binding{
		adv(groupAct, 100, "ctrl+s", "submit", []string{"ctrl+s"}, s.submit, s.writeOK),
		hid(func() tea.Cmd { return writeBlockedFlash(s.writeSession, "") }, func() bool { return !s.writeOK() }, "ctrl+s"),
		adv(groupNav, 90, "tab", "next", []string{"tab", "down"}, func() tea.Cmd { s.advanceFocus(1); return nil }, nil),
		adv(groupNav, 80, "shift+tab", "prev", []string{"shift+tab", "up"}, func() tea.Cmd { s.advanceFocus(-1); return nil }, nil),
		adv(groupAct, 85, "left/right", "type", []string{"left", "right", " ", "space"}, s.cycleType, func() bool { return row >= 0 && sub == 2 }),
		adv(groupAct, 70, "ctrl+n", "add key", []string{"ctrl+n"}, s.addRow, nil),
		adv(groupAct, 60, "ctrl+d", "remove key", []string{"ctrl+d"}, s.removeFocusedRow, func() bool { return row >= 0 && len(s.rows) > 1 }),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, s.leave, nil),
		hid(s.leave, nil, "ctrl+o"),
	}
}

// leave goes back, asking first when typed work would be lost.
func (s *WindowsMDMRegistryFormScreen) leave() tea.Cmd {
	if !s.Dirty() {
		return popCmd()
	}
	s.confirm = component.NewSimpleConfirm("Discard changes?", func() { s.discarded = true })
	s.discarding = true
	s.sizeConfirm()
	return nil
}

func (s *WindowsMDMRegistryFormScreen) addRow() tea.Cmd {
	s.rows = append(s.rows, newWindowsRegistryRow())
	// Jump focus to the new row's location field.
	s.focusIdx = 1 + (len(s.rows)-1)*4
	s.refocus()
	return nil
}

func (s *WindowsMDMRegistryFormScreen) cycleType() tea.Cmd {
	// wrapping, so the key always does something
	if row, sub := s.slotFor(s.focusIdx); row >= 0 && row < len(s.rows) && sub == 2 {
		s.rows[row].typeIdx = (s.rows[row].typeIdx + 1) % len(windows_mdm.RegistryRegTypes())
	}
	return nil
}

func (s *WindowsMDMRegistryFormScreen) removeFocusedRow() tea.Cmd {
	row, _ := s.slotFor(s.focusIdx)
	if row < 0 || row >= len(s.rows) || len(s.rows) == 1 {
		// Keep at least one row: an empty policy can't be authored.
		return nil
	}
	s.rows = append(s.rows[:row], s.rows[row+1:]...)
	if s.focusIdx >= s.slotCount() {
		s.focusIdx = s.slotCount() - 1
	}
	s.refocus()
	return nil
}

func (s *WindowsMDMRegistryFormScreen) advanceFocus(delta int) {
	n := s.slotCount()
	s.focusIdx = (s.focusIdx + delta + n) % n
	s.refocus()
}

func (s *WindowsMDMRegistryFormScreen) refocus() {
	s.nameInput.Blur()
	for i := range s.rows {
		s.rows[i].location.Blur()
		s.rows[i].name.Blur()
		s.rows[i].data.Blur()
	}
	row, sub := s.slotFor(s.focusIdx)
	if row == -1 {
		s.nameInput.Focus()
		return
	}
	if row >= len(s.rows) {
		return
	}
	switch sub {
	case 0:
		s.rows[row].location.Focus()
	case 1:
		s.rows[row].name.Focus()
	case 3:
		s.rows[row].data.Focus()
	}
}

func (s *WindowsMDMRegistryFormScreen) routeFocused(msg tea.KeyMsg) tea.Cmd {
	row, sub := s.slotFor(s.focusIdx)
	if row == -1 {
		var cmd tea.Cmd
		s.nameInput, cmd = s.nameInput.Update(msg)
		return cmd
	}
	if row >= len(s.rows) {
		return nil
	}
	r := &s.rows[row]
	var cmd tea.Cmd
	switch sub {
	case 0:
		r.location, cmd = r.location.Update(msg)
	case 1:
		r.name, cmd = r.name.Update(msg)
	case 3:
		r.data, cmd = r.data.Update(msg)
	}
	r.mask()
	return cmd
}

func (s *WindowsMDMRegistryFormScreen) collectKeys() []windows_mdm.RegistryKey {
	types := windows_mdm.RegistryRegTypes()
	keys := make([]windows_mdm.RegistryKey, len(s.rows))
	for i, r := range s.rows {
		keys[i] = windows_mdm.RegistryKey{
			Location:  strings.TrimSpace(r.location.Value()),
			ValueName: strings.TrimSpace(r.name.Value()),
			RegType:   types[r.typeIdx],
			Data:      strings.TrimSpace(r.data.Value()),
		}
	}
	return keys
}

// submit validates every row and either surfaces per-row errors or opens the
// plan. Nothing is written until the plan is confirmed.
func (s *WindowsMDMRegistryFormScreen) submit() tea.Cmd {
	if !s.writeOK() {
		return writeBlockedFlash(s.writeSession, "")
	}
	name := strings.TrimSpace(s.nameInput.Value())
	if name == "" {
		name = "Windows registry policy"
		s.nameInput.SetValue(name)
	}
	s.policyName = name
	s.err = ""

	for i := range s.rows {
		s.rows[i].err = ""
	}
	normalized, err := windows_mdm.NormalizeAndValidateKeys(s.collectKeys())
	if err != nil {
		// Aggregate error lines name rows as "key N: ..." — map back.
		for _, line := range strings.Split(err.Error(), "\n") {
			line = strings.TrimSpace(line)
			for i := range s.rows {
				prefix := fmt.Sprintf("key %d:", i+1)
				if strings.HasPrefix(line, prefix) {
					if s.rows[i].err != "" {
						s.rows[i].err += "; "
					}
					s.rows[i].err += strings.TrimSpace(strings.TrimPrefix(line, prefix))
				}
			}
		}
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
	var before []byte
	if s.mode == formModeEdit {
		before = registryPayload(s.origName, s.origRows).JSON
	}
	s.confirm = windowsConfirm(s.writeSession, s.writePlan, before, s.policyName, s.sensitivePaths(),
		func(a session.Action) { s.approved = &a })
	s.stage = mdmFormStagePreview
	s.sizeConfirm()
	return nil
}

// sensitivePaths is the union of the new and previous payload's hidden data.
func (s *WindowsMDMRegistryFormScreen) sensitivePaths() []string {
	after := registryPayload(s.policyName, s.normalized).Sensitive
	if s.mode != formModeEdit {
		return after
	}
	return union(after, registryPayload(s.origName, s.origRows).Sensitive)
}

// mdmAction is the reviewed action: the exact payload plus the paths whose data
// must never render.
func (s *WindowsMDMRegistryFormScreen) mdmAction() session.Action {
	target := s.policyName
	if s.mode == formModeEdit {
		target = s.editPolicyID
	}
	return session.NewAction(s.argv(), []string{target}, registryPayload(s.policyName, s.normalized).JSON, s.sensitivePaths()...)
}

// authorizeMDM re-checks that the screen still holds the reviewed plan and that
// the session authorizes it; the direct check the guard tests use. The write
// itself goes through Plan.Execute and the single-use write command.
func (s *WindowsMDMRegistryFormScreen) authorizeMDM() bool {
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

func (s *WindowsMDMRegistryFormScreen) sizeConfirm() {
	if s.confirm == nil {
		return
	}
	w, h := windowsFormSize(s.width, s.height)
	s.confirm.SetSize(w, max(h-1, 1))
}

func (s *WindowsMDMRegistryFormScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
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
// reviewed.
func (s *WindowsMDMRegistryFormScreen) execute(a session.Action) tea.Cmd {
	if !s.stillReviewed() || !windowsSameAction(s.mdmAction(), a) {
		s.stage = mdmFormStageEdit
		s.err = "The form changed after the plan was shown; nothing was written. Review it again"
		return nil
	}
	s.stage = mdmFormStageCreating
	s.seq++
	name, keys := s.policyName, append([]windows_mdm.RegistryKey(nil), s.normalized...)
	editID := ""
	if s.mode == formModeEdit {
		editID = s.editPolicyID
	}
	write := windowsWriteCmd(s.writeSession, a, s.seq, editID, windows_mdm.ResolveRegistryTemplate,
		func(t windows_mdm.CustomTemplate) map[string]any {
			return windows_mdm.BuildRegistryPolicyBody(name, t, keys)
		})
	return tea.Batch(style.SpinTick(s.spinner), write)
}

// stillReviewed is true when the live form still validates to exactly the rows
// and name the plan showed.
func (s *WindowsMDMRegistryFormScreen) stillReviewed() bool {
	now, err := windows_mdm.NormalizeAndValidateKeys(s.collectKeys())
	return err == nil && reflect.DeepEqual(now, s.normalized) && strings.TrimSpace(s.nameInput.Value()) == s.policyName
}

func (s *WindowsMDMRegistryFormScreen) handleResult(m windowsMDMCreateMsg) tea.Cmd {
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
	return nil
}

// ── Rendering ──────────────────────────────────────────────────────

func (s *WindowsMDMRegistryFormScreen) View() string {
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
		out = append(out, "  Kind: Custom Registry Keys (HKLM), device-scoped")
		return strings.Join(out, "\n")
	case mdmFormStageFailed:
		out := []string{title, style.Error.Render("Failed:"), ""}
		out = append(out, wrapLines(safe(s.createErr), w, 2, maxInt(h-5, 1))...)
		return strings.Join(out, "\n")
	}
	return title
}

func (s *WindowsMDMRegistryFormScreen) viewEdit(w, h int) string {
	types := windows_mdm.RegistryRegTypes()
	head := fmt.Sprintf("Custom Registry Keys policy: %d key(s), all under HKLM", len(s.rows))
	top := []string{style.Subtitle.Render(clipCells(head, w))}
	if s.err != "" {
		for _, l := range wrapLines(safe(s.err), w, 0, 2) {
			top = append(top, style.Error.Render(l))
		}
	}

	// Detail of the focused row: its whole path, wrapped, never cut to one line.
	var bottom []string
	if row, _ := s.slotFor(s.focusIdx); row >= 0 && row < len(s.rows) {
		r := s.rows[row]
		bottom = wrapLines(`HKLM\`+safe(strings.TrimSpace(r.location.Value()))+`\`+safe(strings.TrimSpace(r.name.Value())), w, 0, 3)
		if r.secret() {
			bottom = append(bottom, style.Help.Render(clipCells("Sensitive: the data is hidden here and in the plan", w)))
		}
	}

	var lines []string
	focusLine := 0
	focusAt := func(slot int) {
		if s.focusIdx == slot {
			focusLine = len(lines) - 1
		}
	}
	lines = append(lines, clipCells(windowsMarker(s.focusIdx == 0)+"Policy name: "+s.nameView(), w))
	focusAt(0)
	const labelW = 12
	valueW := max(w-2-labelW, 4)
	for i := range s.rows {
		r := &s.rows[i]
		base := 1 + i*4
		lines = append(lines, style.SectionHeader.Render(clipCells(fmt.Sprintf("Key %d", i+1), w)))
		slot := func(sub int, label, value string) {
			lines = append(lines, clipCells(windowsMarker(s.focusIdx == base+sub)+fmt.Sprintf("%-*s", labelW, label)+value, w))
			focusAt(base + sub)
		}
		for _, in := range []*textinput.Model{&r.location, &r.name, &r.data} {
			in.Width = max(valueW-2, 1)
		}
		slot(0, "Location:", s.textView(r.location, s.focusIdx == base, false, valueW))
		slot(1, "Value name:", s.textView(r.name, s.focusIdx == base+1, false, valueW))
		var parts []string
		for j, t := range types {
			if j == r.typeIdx {
				parts = append(parts, "["+t+"]")
			} else {
				parts = append(parts, t)
			}
		}
		slot(2, "Type:", strings.Join(parts, " "))
		slot(3, "Data:", s.textView(r.data, s.focusIdx == base+3, r.secret(), valueW))
		if r.err != "" {
			for _, l := range wrapLines(safe(r.err), w, 2, 2) {
				lines = append(lines, style.Error.Render(l))
			}
			if s.focusIdx >= base && s.focusIdx < base+4 {
				focusLine = len(lines) - 1
			}
		}
	}
	budget := max(h-len(top)-len(bottom), 1)
	out := append(top, windowLines(lines, focusLine, budget)...)
	return strings.Join(append(out, bottom...), "\n")
}

func (s *WindowsMDMRegistryFormScreen) nameView() string {
	if s.focusIdx == 0 {
		return s.nameInput.View()
	}
	return safe(s.nameInput.Value())
}

// textView is one input cell. Unfocused text is untrusted (a loaded policy), and
// unfocused secret data is never shown.
func (s *WindowsMDMRegistryFormScreen) textView(ti textinput.Model, focused, secret bool, w int) string {
	if focused {
		return ti.View()
	}
	switch v := ti.Value(); {
	case v == "":
		return style.DimRow.Render("(empty)")
	case secret:
		return "(hidden)"
	default:
		return clipCells(safe(v), w)
	}
}
