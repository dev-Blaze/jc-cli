package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/resolve"
	"github.com/TheJumpCloud/jc-cli/internal/schema"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/workflow"
)

// Authoring flow for `jc tui → Workflow Templates → <template> → n`.
//
// A workflow is a DSL document with no published schema, so it cannot be
// authored through the generic key/value form the other resources use. What it
// CAN be is filled: every shipped template marks the values only the operator
// can supply with REPLACE_WITH_*, and internal/workflow classifies each one —
// a command, a user group, a device group, a policy, or free text. A
// resolvable marker opens the corresponding list as a picker, so nobody has to
// go and find an ID by hand.
//
// The stages mirror apple_mdm_payloads_authoring.go, which solves the same
// problem for .mobileconfig: one screen with sub-stages rather than a chain of
// screens, so the operator keeps their place through the whole flow.
type wfAuthorStage int

const (
	wfAuthorStageName        wfAuthorStage = iota // name the workflow
	wfAuthorStageFill                             // one row per placeholder
	wfAuthorStagePickerOpen                       // a picker list is on top
	wfAuthorStageFreeText                         // textinput for a free-text marker
	wfAuthorStageEditing                          // $EDITOR is open on the raw DSL
	wfAuthorStageRole                             // choosing the execution role
	wfAuthorStageReview                           // validation + explain + side effects
	wfAuthorStageConfirmRisk                      // extra confirm for side effects
	wfAuthorStageCreating                         // POST in flight
	wfAuthorStageDone
	wfAuthorStageFailed
)

// newV2ClientForWorkflowAuthoring is overridable for tests.
var newV2ClientForWorkflowAuthoring = api.NewV2Client

// wfAuthorEditor is the editor exec hook, overridable so tests need not launch
// a process.
var wfAuthorEditor = func(path string) tea.Cmd {
	editor := resolveWorkflowAuthorEditor()
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		return func() tea.Msg { return wfAuthorEditorMsg{err: fmt.Errorf("no editor resolvable")} }
	}
	return func() tea.Msg {
		return tui.ScopedEngineMsg{Command: func(scope tui.FrameScope) tea.Cmd {
			cmd := exec.Command(fields[0], append(fields[1:], path)...)
			return tea.ExecProcess(cmd, func(err error) tea.Msg { return scope.Wrap(wfAuthorEditorMsg{err: err}) })
		}}
	}
}

// resolveWorkflowAuthorEditor mirrors the recipe and Apple MDM screens:
// VISUAL > EDITOR > vi. Same precedence means no surprise for an admin who has
// already set one of them.
func resolveWorkflowAuthorEditor() string {
	if v := strings.TrimSpace(os.Getenv("VISUAL")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("EDITOR")); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		return "notepad"
	}
	return "vi"
}

type wfAuthorEditorMsg struct{ err error }

type wfAuthorCreatedMsg struct {
	id   string
	name string
	err  error
}

// wfPlaceholderRow is one marker the operator has to answer.
type wfPlaceholderRow struct {
	Marker string
	Kind   workflow.PlaceholderKind
	// Value is what will be substituted: an ID for a resolved pick, or the
	// literal text for a free-text marker.
	Value string
	// Display is what the operator chose, shown instead of a raw ID.
	Display string
}

// Filled reports whether this row has an answer.
func (r wfPlaceholderRow) Filled() bool { return r.Value != "" }

// WorkflowAuthoringScreen walks the operator from a template to a created
// workflow.
type WorkflowAuthoringScreen struct {
	session       *session.Session
	action        session.Action
	authorization *session.Authorization
	stage         wfAuthorStage
	template      workflow.Template
	spinner       spinner.Model
	input         textinput.Model

	name     string
	rows     []wfPlaceholderRow
	cursor   int
	roleID   string
	roleName string

	// dsl is the working document: the template's, with fills applied and any
	// $EDITOR changes folded in.
	dsl        json.RawMessage
	editorPath string

	result  workflow.Result
	created string
	err     string

	// pick is a choice made in a picker, applied when this screen is revealed
	// again. The picker callback runs inside the picker's Update, never in a
	// Cmd goroutine, so the choice is recorded here rather than by a Cmd.
	pick *wfPick

	pg t53Pager

	width, height int
}

// wfPick is one picker answer: row >= 0 fills that placeholder row, -1 is the role.
type wfPick struct {
	row      int
	id, name string
}

// NewBlankWorkflowAuthoringScreen starts the same flow from a scaffold rather
// than a shipped template, for a workflow that no template expresses.
//
// It is the same screen: the scaffold is simply a template with nothing to
// fill in, so the flow skips straight to the role and then to review, where
// `e` opens the DSL in $EDITOR to write the real thing.
func NewBlankWorkflowAuthoringScreen() *WorkflowAuthoringScreen {
	return NewWorkflowAuthoringScreen(workflow.Template{
		Name:        "",
		Description: "",
		DSL:         workflow.ScaffoldDSL(),
	})
}

func NewWorkflowAuthoringScreen(t workflow.Template) *WorkflowAuthoringScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner

	ti := textinput.New()
	ti.CharLimit = 200
	ti.SetValue(t.Name)

	s := &WorkflowAuthoringScreen{
		stage:    wfAuthorStageName,
		template: t,
		spinner:  sp,
		input:    ti,
		dsl:      t.DSL,
		name:     t.Name,
	}
	s.pg.src = s.bodyLines
	s.buildRows()
	return s
}

// buildRows turns the template's markers into rows to answer, sorted so the
// order is stable between runs.
func (s *WorkflowAuthoringScreen) buildRows() {
	d, err := workflow.ParseDSL(s.template.DSL)
	if err != nil {
		s.err = err.Error()
		return
	}
	kinds := d.PlaceholderKinds()
	markers := make([]string, 0, len(kinds))
	for m := range kinds {
		markers = append(markers, m)
	}
	sort.Strings(markers)

	s.rows = s.rows[:0]
	for _, m := range markers {
		s.rows = append(s.rows, wfPlaceholderRow{Marker: m, Kind: kinds[m]})
	}
}

// Title matches the Home label family ("Workflow Templates" opens this).
func (s *WorkflowAuthoringScreen) Title() string { return "New Workflow" }

func (s *WorkflowAuthoringScreen) Dispose() {
	if s.editorPath != "" {
		_ = os.Remove(s.editorPath)
		s.editorPath = ""
	}
}

func (s *WorkflowAuthoringScreen) TextInputActive() bool {
	return s.stage == wfAuthorStageName || s.stage == wfAuthorStageFreeText
}

// Confirming reports the side-effect confirmation, which owns the next key.
func (s *WorkflowAuthoringScreen) Confirming() bool { return s.stage == wfAuthorStageConfirmRisk }

// Busy is the create in flight: leaving would drop its result.
func (s *WorkflowAuthoringScreen) Busy() bool { return s.stage == wfAuthorStageCreating }

// Dirty is true while the operator holds work a leave would discard: a renamed
// workflow, any answered placeholder, a raw-DSL edit or a chosen role. A finished
// or failed create holds nothing.
func (s *WorkflowAuthoringScreen) Dirty() bool {
	switch s.stage {
	case wfAuthorStageDone, wfAuthorStageFailed, wfAuthorStageCreating:
		return false
	case wfAuthorStageName:
		return strings.TrimSpace(s.input.Value()) != s.template.Name
	}
	if s.roleID != "" || string(s.dsl) != string(s.template.DSL) || s.name != s.template.Name {
		return true
	}
	for _, r := range s.rows {
		if r.Filled() {
			return true
		}
	}
	return false
}

// HelpKeys mirrors the stage footer, derived from Bindings.
func (s *WorkflowAuthoringScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *WorkflowAuthoringScreen) Init() tea.Cmd {
	s.input.Focus()
	return tea.Batch(style.SpinTick(s.spinner), textinput.Blink)
}

// Reveal applies the picker's answer (or notices that none was given) once the
// picker has been popped.
func (s *WorkflowAuthoringScreen) Reveal() tea.Cmd {
	p := s.pick
	s.pick = nil
	switch s.stage {
	case wfAuthorStagePickerOpen:
		s.stage = wfAuthorStageFill
		if p != nil && p.row >= 0 && p.row < len(s.rows) {
			s.rows[p.row].Value, s.rows[p.row].Display = p.id, p.name
			if p.name == "" {
				s.rows[p.row].Display = p.id
			}
		}
	case wfAuthorStageRole:
		if p == nil || p.row != -1 {
			// The role picker was dismissed: nothing was chosen, so go back to fill.
			s.stage = wfAuthorStageFill
			s.err = "no execution role chosen"
			return nil
		}
		s.roleID, s.roleName = p.id, p.name
		s.err = ""
		s.validate()
		s.stage = wfAuthorStageReview
		s.pg.off = 0
	}
	return nil
}

func (s *WorkflowAuthoringScreen) canCreate() bool {
	return s.result.OK() && writable(s.session)
}

func (s *WorkflowAuthoringScreen) Bindings() []binding.Binding {
	back := func() tea.Cmd { return popCmd() }
	switch s.stage {
	case wfAuthorStageName:
		return []binding.Binding{
			adv(groupAct, 100, "enter", "continue", []string{"enter"}, s.acceptName, nil),
			adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil),
		}
	case wfAuthorStageFill:
		return []binding.Binding{
			adv(groupAct, 100, "enter", "choose", []string{"enter"}, s.answer, func() bool { return len(s.rows) > 0 }),
			adv(groupAct, 90, "c", "continue", []string{"c"}, s.continueFill, nil),
			adv(groupNav, 80, "j/k", "move", []string{"j", "down"}, func() tea.Cmd { s.move(1); return nil }, func() bool { return len(s.rows) > 1 }),
			hid(func() tea.Cmd { s.move(-1); return nil }, nil, "k", "up"),
			adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil),
		}
	case wfAuthorStageFreeText:
		return []binding.Binding{
			adv(groupAct, 100, "enter", "accept", []string{"enter"}, s.acceptFreeText, nil),
			adv(groupNav, 50, "esc", "back", []string{"esc"}, func() tea.Cmd { s.input.Blur(); s.stage = wfAuthorStageFill; return nil }, nil),
		}
	case wfAuthorStageReview:
		bs := []binding.Binding{
			adv(groupAct, 100, "enter", "create", []string{"enter"}, s.reviewEnter, s.canCreate),
			// Read-only or invalid: Enter explains instead of silently doing nothing.
			hid(s.reviewEnter, func() bool { return !s.canCreate() }, "enter"),
			adv(groupAct, 80, "e", "edit raw DSL", []string{"e"}, func() tea.Cmd { _, c := s.openEditor(); return c }, nil),
			adv(groupNav, 50, "esc", "back", []string{"esc"}, func() tea.Cmd { s.stage = wfAuthorStageFill; s.pg.off = 0; return nil }, nil),
		}
		return append(bs, s.pg.bindings()...)
	case wfAuthorStageConfirmRisk:
		bs := []binding.Binding{
			adv(groupAct, 100, "y", "create anyway", []string{"y"}, s.confirmCreate, nil),
			adv(groupNav, 90, "n/esc", "back", []string{"n", "esc"}, func() tea.Cmd { s.stage = wfAuthorStageReview; s.pg.off = 0; return nil }, nil),
		}
		return append(bs, s.pg.bindings()...)
	case wfAuthorStageCreating:
		return []binding.Binding{hid(teach("Creating: wait for it to finish"), nil, "esc")}
	case wfAuthorStageDone, wfAuthorStageFailed:
		return []binding.Binding{
			adv(groupNav, 70, "enter", "back", []string{"enter"}, back, nil),
			adv(groupNav, 50, "esc", "back", []string{"esc"}, back, nil),
		}
	}
	return nil // a picker or the editor is on top
}

// pickerEntryForKind maps a placeholder kind to the registry entry whose list
// can stand in as a chooser. Free text and kinds with no listable resource
// return false, and fall back to a text prompt.
func pickerEntryForKind(kind string) (tui.ResourceEntry, bool) {
	specs := map[string]struct {
		key, display, endpoint, idField, nameField string
		fields                                     []string
	}{
		workflow.KindCommand: {"commands", "Commands", "/commands", "_id", "name",
			[]string{"_id", "name", "commandType"}},
		workflow.KindUserGroup: {"user-groups", "User Groups", "/usergroups", "id", "name",
			[]string{"id", "name", "type"}},
		workflow.KindDeviceGroup: {"device-groups", "Device Groups", "/systemgroups", "id", "name",
			[]string{"id", "name", "type"}},
		workflow.KindPolicy: {"policies", "Policies", "/policies", "id", "name",
			[]string{"id", "name", "template"}},
		workflow.KindAppleMDM: {"apple-mdm", "Apple MDM", "/applemdms", "id", "name",
			[]string{"id", "name"}},
		workflow.KindWorkflow: {"workflows", "Workflows", "/workflows", "id", "name",
			[]string{"id", "name", "status"}},
	}
	spec, ok := specs[kind]
	if !ok {
		return tui.ResourceEntry{}, false
	}

	client := tui.ClientV2
	if kind == workflow.KindCommand {
		// Commands live on V1; using the V2 client would request
		// /api/v2/commands, which does not exist.
		client = tui.ClientV1
	}
	entry := tui.ResourceEntry{
		Key:          spec.key,
		DisplayName:  spec.display,
		Category:     tui.CategoryWorkflows,
		ClientType:   client,
		ListEndpoint: spec.endpoint,
		Schema: schema.ResourceSchema{
			Resource:      spec.key,
			Verbs:         []string{"list", "get"},
			DefaultFields: spec.fields,
			IDField:       spec.idField,
			NameField:     spec.nameField,
		},
	}
	if kind == workflow.KindWorkflow {
		entry.ResponseKey = "results"
	}
	return entry, true
}

// applyFills produces the working DSL from the template plus every answered
// row. Called before validation and before create, so what is reviewed is
// exactly what is sent.
func (s *WorkflowAuthoringScreen) applyFills() error {
	d, err := workflow.ParseDSL(s.template.DSL)
	if err != nil {
		return err
	}
	values := map[string]string{}
	for _, r := range s.rows {
		if r.Filled() {
			values[r.Marker] = r.Value
		}
	}
	if len(values) == 0 {
		s.dsl = s.template.DSL
		return nil
	}
	filled, err := d.Fill(values)
	if err != nil {
		return err
	}
	s.dsl = filled
	return nil
}

func (s *WorkflowAuthoringScreen) unfilled() []string {
	var out []string
	for _, r := range s.rows {
		if !r.Filled() {
			out = append(out, strings.TrimPrefix(r.Marker, "REPLACE_WITH_"))
		}
	}
	return out
}

// validateCmd runs the same validator the CLI and MCP use.
func (s *WorkflowAuthoringScreen) validate() {
	s.result = workflow.ValidateRaw(s.dsl)
}

func (s *WorkflowAuthoringScreen) SetSession(v *session.Session) {
	s.session = v
	s.authorization = nil
}

func workflowProfile(s *session.Session) string {
	if s == nil {
		return "(no session)"
	}
	return s.Profile()
}

func (s *WorkflowAuthoringScreen) workflowAction() (session.Action, error) {
	body := workflow.CreateBody(workflow.Workflow{Name: s.name, Description: s.template.Description, DSL: s.dsl, Status: workflow.StatusInactive, ExecutionRoleID: s.roleID})
	plan, err := json.Marshal(body)
	return session.NewAction([]string{"jc", "workflows", "create"}, []string{s.name}, plan), err
}

func (s *WorkflowAuthoringScreen) createCmd() tea.Cmd {
	action, _ := s.workflowAction()
	authorization, currentSession := s.authorization, s.session
	s.authorization = nil
	newV2 := newV2ClientForWorkflowAuthoring // this session's gated factory, fixed now
	return func() tea.Msg {
		if err := authorization.Consume(currentSession, action); err != nil {
			return wfAuthorCreatedMsg{err: err}
		}
		var body map[string]any
		if err := json.Unmarshal(action.Plan, &body); err != nil {
			return wfAuthorCreatedMsg{err: err}
		}
		client, err := newV2()
		if err != nil {
			return wfAuthorCreatedMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		raw, err := client.Create(ctx, workflow.Endpoint, body)
		if err != nil {
			return wfAuthorCreatedMsg{err: err}
		}
		w, perr := workflow.ParseWorkflow(raw)
		if perr != nil {
			return wfAuthorCreatedMsg{err: perr}
		}
		return wfAuthorCreatedMsg{id: w.ID, name: w.Name}
	}
}

// roleEntry is the picker over roles for the execution role.
func roleEntry() tui.ResourceEntry {
	return tui.ResourceEntry{
		Key:          "roles",
		DisplayName:  "Roles",
		Category:     tui.CategoryAccess,
		ClientType:   tui.ClientV2,
		ListEndpoint: "/roles",
		ResponseKey:  "results",
		Schema: schema.ResourceSchema{
			Resource:      "roles",
			Verbs:         []string{"list", "get"},
			DefaultFields: []string{"id", "name", "description"},
			IDField:       resolve.RoleConfig.IDField,
			NameField:     resolve.RoleConfig.NameField,
		},
	}
}

// adminRole reports whether a role name grants broad privilege. A workflow
// runs unattended with its role's permissions, so this is worth saying out
// loud rather than leaving in a field.
func adminRole(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "administrator") || strings.Contains(n, "super admin")
}

func (s *WorkflowAuthoringScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.pg.resize(m.Width, m.Height)
		return s, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		s.spinner, cmd = s.spinner.Update(m)
		return s, cmd

	case wfAuthorEditorMsg:
		s.stage = wfAuthorStageReview
		s.pg.off = 0
		if s.editorPath != "" {
			path := s.editorPath
			s.editorPath = ""
			defer os.Remove(path)
			if m.err == nil {
				var edited []byte
				edited, m.err = os.ReadFile(path)
				if m.err == nil {
					if _, err := workflow.ParseDSL(edited); err != nil {
						m.err = fmt.Errorf("edited document is not a valid DSL: %w", err)
					} else {
						s.dsl = edited
					}
				}
			}
		}
		if m.err != nil {
			s.err = "editor: " + m.err.Error()
			return s, nil
		}
		s.err = ""
		s.validate()
		return s, nil

	case wfAuthorCreatedMsg:
		if m.err != nil {
			s.stage = wfAuthorStageFailed
			s.err = m.err.Error()
			return s, nil
		}
		s.stage = wfAuthorStageDone
		s.created = m.id
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.TextInputActive() {
			var cmd tea.Cmd
			s.input, cmd = s.input.Update(m)
			return s, cmd
		}
	}
	return s, nil
}

func (s *WorkflowAuthoringScreen) acceptName() tea.Cmd {
	name := strings.TrimSpace(s.input.Value())
	if name == "" {
		s.err = "a workflow needs a name"
		return nil
	}
	s.name, s.err = name, ""
	s.input.Blur()
	s.stage = wfAuthorStageFill
	// A template with nothing to fill goes straight to the role.
	if len(s.rows) == 0 {
		_, c := s.enterRoleStage()
		return c
	}
	return nil
}

func (s *WorkflowAuthoringScreen) acceptFreeText() tea.Cmd {
	if v := strings.TrimSpace(s.input.Value()); v != "" {
		s.rows[s.cursor].Value = v
		s.rows[s.cursor].Display = v
	}
	s.input.Blur()
	s.stage = wfAuthorStageFill
	return nil
}

func (s *WorkflowAuthoringScreen) move(d int) {
	s.cursor = max(0, min(s.cursor+d, len(s.rows)-1))
}

// continueFill goes to the role once everything is answered.
func (s *WorkflowAuthoringScreen) continueFill() tea.Cmd {
	if left := s.unfilled(); len(left) > 0 {
		s.err = "still to fill: " + strings.Join(left, ", ")
		return nil
	}
	s.err = ""
	_, c := s.enterRoleStage()
	return c
}

// reviewEnter moves to the side-effect confirmation, or says why it cannot.
// Nothing is written here: the create happens only from the confirmation.
func (s *WorkflowAuthoringScreen) reviewEnter() tea.Cmd {
	if !s.result.OK() {
		s.err = "fix the problems listed before creating"
		return nil
	}
	action, err := s.workflowAction()
	if err == nil {
		err = s.session.Check(action)
	}
	if err != nil {
		s.err = fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err)
		return nil
	}
	s.err = ""
	s.action = action
	s.stage = wfAuthorStageConfirmRisk
	s.pg.off = 0
	return nil
}

// confirmCreate is the explicit lowercase-y decision; it is the only way to a write.
func (s *WorkflowAuthoringScreen) confirmCreate() tea.Cmd {
	var err error
	s.authorization, err = s.session.Authorize(s.action)
	if err != nil {
		s.err = fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err)
		s.stage = wfAuthorStageReview
		return nil
	}
	s.stage = wfAuthorStageCreating
	return tea.Batch(style.SpinTick(s.spinner), s.createCmd())
}

// answer opens a picker for a resolvable marker, or a text prompt for free text.
func (s *WorkflowAuthoringScreen) answer() tea.Cmd {
	_, c := s.answerCurrentRow()
	return c
}

func (s *WorkflowAuthoringScreen) answerCurrentRow() (tea.Model, tea.Cmd) {
	if s.cursor >= len(s.rows) {
		return s, nil
	}
	row := s.rows[s.cursor]

	entry, ok := pickerEntryForKind(row.Kind.Kind)
	if !ok {
		s.input.SetValue(row.Value)
		s.input.Placeholder = row.Kind.Describe
		s.input.Focus()
		s.stage = wfAuthorStageFreeText
		return s, textinput.Blink
	}

	idx := s.cursor
	s.stage = wfAuthorStagePickerOpen
	s.pick = nil
	picker := NewListScreen(entry).AsPicker(func(id, name string) tea.Cmd {
		// Runs inside the picker's own Update on the UI goroutine. The answer is
		// recorded and applied by Reveal once the picker is gone; the returned
		// Cmd only asks for the pop and touches nothing.
		s.pick = &wfPick{row: idx, id: id, name: name}
		return popCmd()
	})
	return s, func() tea.Msg { return tui.PushScreenMsg{Screen: picker} }
}

// enterRoleStage opens the role picker, then moves to review.
func (s *WorkflowAuthoringScreen) enterRoleStage() (tea.Model, tea.Cmd) {
	if err := s.applyFills(); err != nil {
		s.err = err.Error()
		s.stage = wfAuthorStageFill
		return s, nil
	}
	s.stage = wfAuthorStageRole
	s.pick = nil
	picker := NewListScreen(roleEntry()).AsPicker(func(id, name string) tea.Cmd {
		s.pick = &wfPick{row: -1, id: id, name: name}
		return popCmd()
	})
	return s, func() tea.Msg { return tui.PushScreenMsg{Screen: picker} }
}

// openEditor writes the working DSL to a temp file and hands it to $EDITOR,
// for anything the template cannot express.
func (s *WorkflowAuthoringScreen) openEditor() (tea.Model, tea.Cmd) {
	pretty, err := json.MarshalIndent(json.RawMessage(s.dsl), "", "  ")
	if err != nil {
		s.err = err.Error()
		return s, nil
	}
	f, err := os.CreateTemp("", "jc-workflow-*.json")
	if err != nil {
		s.err = err.Error()
		return s, nil
	}
	path := f.Name()
	if _, err := f.Write(pretty); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		s.err = err.Error()
		return s, nil
	}
	_ = f.Close()

	s.stage = wfAuthorStageEditing
	s.editorPath = path
	return s, wfAuthorEditor(path)
}

// bodyLines is the pager body of the review and confirmation stages.
func (s *WorkflowAuthoringScreen) bodyLines() []string {
	switch s.stage {
	case wfAuthorStageReview:
		return s.reviewLines()
	case wfAuthorStageConfirmRisk:
		return s.riskLines()
	}
	return nil
}

func (s *WorkflowAuthoringScreen) View() string {
	switch s.stage {
	case wfAuthorStageName:
		lines := []string{style.SectionHeader.Render("Name this workflow"), "", "  " + s.input.View()}
		if s.err != "" {
			lines = append(lines, "", style.Error.Render(safe(s.err)))
		}
		return strings.Join(lines, "\n")

	case wfAuthorStageFreeText:
		row := s.rows[s.cursor]
		return strings.Join([]string{
			style.SectionHeader.Render(safe(strings.TrimPrefix(row.Marker, "REPLACE_WITH_"))),
			"  " + style.Subtitle.Render(safe(row.Kind.Describe)),
			"", "  " + s.input.View(),
		}, "\n")

	case wfAuthorStagePickerOpen, wfAuthorStageRole, wfAuthorStageEditing:
		// A picker or the editor is on top of this screen.
		return ""

	case wfAuthorStageCreating:
		return s.spinner.View() + " Creating workflow..."

	case wfAuthorStageDone:
		return strings.Join([]string{
			style.Success.Render("Workflow created."), "",
			"  " + safe(s.name), "  id " + safe(s.created), "",
			style.Subtitle.Render("Created inactive. Activate with `jc workflows update " + safe(s.created) + " --status active`."),
		}, "\n")

	case wfAuthorStageFailed:
		return strings.Join(append([]string{style.Error.Render("Create failed"), ""}, t53Lines("  ", s.err)...), "\n")

	case wfAuthorStageConfirmRisk, wfAuthorStageReview:
		return s.pg.view()
	}

	return s.fillView()
}

// riskLines is the side-effect confirmation body.
func (s *WorkflowAuthoringScreen) riskLines() []string {
	lines := []string{style.SectionHeader.Render("Confirm creation of inactive workflow: " + safe(s.name))}
	if len(s.result.SideEffects) > 0 {
		lines = append(lines, style.Error.Render("This workflow reaches outside JumpCloud"))
	}
	lines = append(lines, "")
	for _, se := range s.result.SideEffects {
		lines = append(lines, fmt.Sprintf("  %s - %s", safe(se.Task), safe(se.What)))
		for _, t := range se.Targets {
			lines = append(lines, "      -> "+safe(t))
		}
	}
	return lines
}

// fillView lists every marker with what it wants and what has been chosen,
// windowed so the focused row stays visible.
func (s *WorkflowAuthoringScreen) fillView() string {
	origin := "From template: " + safe(s.template.Name)
	if s.template.Name == "" {
		origin = "From a blank scaffold: press e at the review step to write the DSL"
	}
	lines := []string{style.Subtitle.Render(origin), "", style.SectionHeader.Render("Values to supply")}
	if len(s.rows) == 0 {
		lines = append(lines, "  "+style.Subtitle.Render("none: this template needs nothing filled in"))
	}
	focus := len(lines)
	for i, r := range s.rows {
		val := style.Subtitle.Render("- " + safe(r.Kind.Describe))
		if r.Filled() {
			val = safe(r.Display)
			if r.Kind.Resolvable && r.Display != r.Value {
				val += style.Subtitle.Render("  (" + safe(r.Value) + ")")
			}
		}
		line := fmt.Sprintf("%-40s %s", safe(strings.TrimPrefix(r.Marker, "REPLACE_WITH_")), val)
		if i == s.cursor {
			focus = len(lines)
			lines = append(lines, style.SelectedRow.Render("> "+line))
		} else {
			lines = append(lines, "  "+line)
		}
	}
	// Headings render as two rows: flatten so the window counts rows, and keep
	// the focus on the selected row's new index.
	flat := make([]string, 0, len(lines))
	for i, l := range lines {
		if i == focus {
			focus = len(flat)
		}
		flat = append(flat, strings.Split(l, "\n")...)
	}
	lines = flat
	var fixed []string
	if s.err != "" {
		fixed = append(fixed, style.Error.Render(safe(s.err)))
	}
	budget := 0
	if s.height > 0 {
		budget = max(s.height-len(fixed), 1)
	}
	return strings.Join(append(windowLines(lines, focus, budget), fixed...), "\n")
}

// reviewLines shows what the workflow will do before it is created.
func (s *WorkflowAuthoringScreen) reviewLines() []string {
	lines := []string{style.SectionHeader.Render("Review - " + safe(s.name))}
	if s.err != "" {
		lines = append(lines, style.Error.Render(safe(s.err)))
	}
	lines = append(lines, "  runs as role: "+safe(s.roleName))
	if adminRole(s.roleName) {
		lines = append(lines, "  "+style.Error.Render("an administrator role is a broad standing grant to an unattended workflow"))
	}
	if s.result.TriggerType != "" {
		lines = append(lines, "  trigger: "+safe(s.result.TriggerType))
	}
	lines = append(lines, "  status: inactive (activate deliberately after review)")
	if !writable(s.session) {
		lines = append(lines, "  "+style.Error.Render("read-only profile: this review cannot create the workflow"))
	}

	if d, err := workflow.ParseDSL(s.dsl); err == nil {
		lines = append(lines, "", style.SectionHeader.Render("Steps"))
		for _, t := range d.Tasks() {
			indent := "  "
			if t.Depth > 0 {
				indent = "      "
			}
			lines = append(lines, indent+safe(t.Describe()))
		}
	}

	if errs := s.result.Errors(); len(errs) > 0 {
		lines = append(lines, "", style.Error.Render(fmt.Sprintf("%d problem(s) - cannot create", len(errs))))
		for _, f := range errs {
			lines = append(lines, fmt.Sprintf("  %s: %s", safe(f.Path), safe(f.Message)))
			if f.Hint != "" {
				lines = append(lines, "      "+style.Subtitle.Render(safe(f.Hint)))
			}
		}
	}
	if len(s.result.SideEffects) > 0 {
		lines = append(lines, "", style.Error.Render("Reaches outside JumpCloud"))
		for _, se := range s.result.SideEffects {
			lines = append(lines, fmt.Sprintf("  %s - %s", safe(se.Task), safe(se.What)))
		}
	}
	return lines
}
