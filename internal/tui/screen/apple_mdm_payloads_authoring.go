package screen

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"go.yaml.in/yaml/v3"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// Authoring screen for `jc tui → Apple MDM payloads → ... → n`. Walks
// the operator through:
//
//  1. Name the policy.
//  2. Edit the values YAML in $EDITOR.
//  3. Validate; show errors and offer re-edit, or preview the
//     emitted .mobileconfig.
//  4. Review the plan (session.NewPlan, shared confirmation, lowercase y)
//     and only then create the JumpCloud Custom MDM Configuration Profile
//     policy through the same primitives as
//     `jc apple-mdm payloads create-policy`.
//
// One screen with sub-stages (vs many screens with deep breadcrumbs)
// keeps the operator's mental model intact through the whole flow.
// Esc at any stage pops back to the detail screen.

// applePolicyAuthorStage tracks where the operator is in the flow.
type applePolicyAuthorStage int

const (
	authorStageName       applePolicyAuthorStage = iota // textinput for policy name
	authorStageEditing                                  // $EDITOR is open
	authorStageValidating                               // parsing + CoerceAndValidate
	authorStageErrors                                   // validation failed
	authorStagePreview                                  // viewport showing emitted XML
	authorStageCreating                                 // POST in flight
	authorStageSuccess                                  // showing new policy id
	authorStageFailed                                   // create POST failed
	authorStageDeclined                                 // the plan was cancelled; nothing was written
)

// applePolicyAuthorEditorMsg is sent when $EDITOR exits.
type applePolicyAuthorEditorMsg struct {
	err error
}

// applePolicyAuthorValidateMsg carries the result of parsing +
// validating the edited YAML. Fires from a side goroutine so the TUI
// doesn't block while CoerceAndValidate runs.
type applePolicyAuthorValidateMsg struct {
	typed       map[string]any
	mobileconfg []byte
	err         error
}

// applePolicyAuthorCreateMsg is sent when the POST /policies call
// returns. id and name come from the JC response payload.
type applePolicyAuthorCreateMsg struct {
	policyID   string
	policyName string
	err        error
}

// AppleMDMPayloadsAuthoringScreen is the multi-stage editor +
// preview + create screen. Held state survives across stages because
// each step (skeleton → edited values → validated values →
// emitted plist) builds on the previous.
type AppleMDMPayloadsAuthoringScreen struct {
	sess    *session.Session
	payload apple_mdm.Payload

	stage applePolicyAuthorStage

	// Stage 1: name input.
	name textinput.Model

	// Stage 2/3: temp file path holding the YAML scaffold.
	tmpDir  string
	tmpFile string
	editErr string

	// Stage 3 → 4/5: validated values + emitted mobileconfig.
	values       map[string]any
	mobileconfig []byte
	validateErrs []string
	errTop       int // first visible line of a long error list

	// Stage 5: the plan under review (or the discard question).
	review appleReview

	// Stage 7/8: result.
	policyID    string
	policyName  string
	createError string

	width, height int
}

// newV2ClientForAuthoring is overridable for tests. Default mirrors
// what the rest of the TUI does.
var newV2ClientForAuthoring = api.NewV2Client

// applePolicyAuthorEditor is the editor exec hook. Overridable for
// tests so they can stub the $EDITOR step without actually launching
// a process.
var applePolicyAuthorEditor = func(path string) tea.Cmd {
	editor := resolveAppleAuthorEditor()
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		return func() tea.Msg {
			return applePolicyAuthorEditorMsg{err: fmt.Errorf("no editor resolvable")}
		}
	}
	return func() tea.Msg {
		return tui.ScopedEngineMsg{Command: func(scope tui.FrameScope) tea.Cmd {
			cmd := exec.Command(fields[0], append(fields[1:], path)...)
			return tea.ExecProcess(cmd, func(err error) tea.Msg {
				return scope.Wrap(applePolicyAuthorEditorMsg{err: err})
			})
		}}
	}
}

// resolveAppleAuthorEditor mirrors recipe_editor.go's resolution:
// VISUAL > EDITOR > vi (or notepad on Windows). Picking the same
// precedence avoids surprise — admins who set $VISUAL for recipes
// get the same editor here.
func resolveAppleAuthorEditor() string {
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

// NewAppleMDMPayloadsAuthoringScreen launches the authoring flow for
// one selected payload. The operator first enters a policy name; the
// rest of the flow advances on its own.
func NewAppleMDMPayloadsAuthoringScreen(p apple_mdm.Payload) *AppleMDMPayloadsAuthoringScreen {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "e.g. " + suggestPolicyName(p)
	ti.CharLimit = 128
	ti.Width = 40
	ti.Focus()

	return &AppleMDMPayloadsAuthoringScreen{payload: p, stage: authorStageName, name: ti, width: 80}
}

// suggestPolicyName turns a payloadtype into a default human-readable
// label the operator can customize: "com.apple.security.firewall" →
// "Firewall (MDM)". Falls back to the type when there's no title.
func suggestPolicyName(p apple_mdm.Payload) string {
	if p.Title != "" {
		return p.Title + " (MDM)"
	}
	return p.Type + " (MDM)"
}

func (s *AppleMDMPayloadsAuthoringScreen) Title() string {
	return "Create policy: " + safe(s.payload.Type)
}

// SetSession attaches the session; it gates the editor hand-off and the final write.
func (s *AppleMDMPayloadsAuthoringScreen) SetSession(v *session.Session) {
	s.sess = v
	s.review.close()
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMPayloadsAuthoringScreen) HelpKeys() string { return hints(s.Bindings()) }

// TextInputActive is true while the policy-name input has focus so
// the app-level Quit key doesn't intercept typed characters.
func (s *AppleMDMPayloadsAuthoringScreen) TextInputActive() bool {
	return s.stage == authorStageName && !s.review.open()
}

// Dirty is true from the first editor hand-off until the policy is written (or
// the work is abandoned): the edited values live only in this screen's temp file.
// A typed policy name counts too.
func (s *AppleMDMPayloadsAuthoringScreen) Dirty() bool {
	switch s.stage {
	case authorStageName:
		return strings.TrimSpace(s.name.Value()) != ""
	case authorStageEditing, authorStageValidating, authorStageErrors, authorStagePreview, authorStageCreating, authorStageDeclined:
		return true
	}
	return false
}

// Busy is true while the create is in flight.
func (s *AppleMDMPayloadsAuthoringScreen) Busy() bool { return s.stage == authorStageCreating }

// Confirming reports the plan preview or the discard question, which owns the next key.
func (s *AppleMDMPayloadsAuthoringScreen) Confirming() bool {
	return s.stage == authorStagePreview || s.review.open()
}

func (s *AppleMDMPayloadsAuthoringScreen) Init() tea.Cmd { return textinput.Blink }

func (s *AppleMDMPayloadsAuthoringScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.name.Width = max(m.Width-6, 8)
		s.review.size(m.Width, m.Height)
		return s, nil

	case applePolicyAuthorEditorMsg:
		return s.handleEditorFinished(m)

	case applePolicyAuthorValidateMsg:
		return s.handleValidateFinished(m)

	case applePolicyAuthorCreateMsg:
		return s.handleCreateFinished(m)

	case tea.KeyMsg:
		if s.review.open() {
			return s, s.confirmKey(m)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.stage == authorStageName {
			var cmd tea.Cmd
			s.name, cmd = s.name.Update(m)
			return s, cmd
		}
	}
	return s, nil
}

// Bindings are the keys of the current stage; footer, help and dispatch share them.
func (s *AppleMDMPayloadsAuthoringScreen) Bindings() []binding.Binding {
	switch {
	case s.review.open():
		return s.review.bindings(s.confirmKey)
	case s.stage == authorStageCreating:
		return []binding.Binding{hid(teach("Saving, wait for it to finish"), nil, "esc")}
	case s.stage == authorStageEditing || s.stage == authorStageValidating:
		return []binding.Binding{hid(teach("Finish in the editor first"), nil, "esc")}
	case s.stage == authorStageSuccess || s.stage == authorStageFailed:
		return []binding.Binding{adv(groupNav, 90, "esc", "close", []string{"esc"}, s.cleanup, nil), hid(s.cleanup, nil, "enter")}
	case s.stage == authorStagePreview: // a plan stage without its confirmation: decline it
		return []binding.Binding{adv(groupNav, 90, "esc", "cancel", []string{"esc"}, func() tea.Cmd { s.stage = authorStageDeclined; return nil }, nil)}
	case s.stage == authorStageName:
		writeOK := func() bool { return appleWriteAvailable(s.sess, false) }
		return []binding.Binding{
			adv(groupAct, 100, "enter", "edit values", []string{"enter"}, s.startEditor, writeOK),
			hid(func() tea.Cmd { return writeBlockedFlash(s.sess, "no authorizable CLI path to create a policy") }, func() bool { return !writeOK() }, "enter"),
			adv(groupNav, 50, "esc", "cancel", []string{"esc"}, s.leave, nil),
			hid(s.leave, nil, "ctrl+o"),
		}
	}
	// Validation errors, or a declined plan: re-edit or leave.
	long := func() bool { return s.stage == authorStageErrors && len(s.errorLines(s.width)) > max(s.height-3, 1) }
	return []binding.Binding{
		adv(groupAct, 100, "e", "re-edit", []string{"e"}, s.reopenEditor, func() bool { return s.tmpFile != "" }),
		adv(groupNav, 70, "j/k", "scroll", []string{"j", "down"}, func() tea.Cmd { s.errTop = min(s.errTop+1, len(s.errorLines(s.width))-1); return nil }, long),
		hid(func() tea.Cmd { s.errTop = max(s.errTop-1, 0); return nil }, long, "k", "up"),
		adv(groupNav, 50, "esc", "leave", []string{"esc"}, s.leave, nil),
		hid(s.leave, nil, "ctrl+o"),
	}
}

// leave goes back, asking first: the authored values would be lost.
func (s *AppleMDMPayloadsAuthoringScreen) leave() tea.Cmd {
	if !s.Dirty() {
		return s.cleanup()
	}
	s.review.discard("Discard the values you authored?", s.cleanup, s.width, s.height)
	return nil
}

// cleanup removes the temp dir then pops the screen.
func (s *AppleMDMPayloadsAuthoringScreen) cleanup() tea.Cmd {
	s.Dispose()
	return popCmd()
}

// confirmKey feeds a key to the open confirmation and acts on its outcome.
func (s *AppleMDMPayloadsAuthoringScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
	then := s.review.then
	out, a := s.review.feed(msg)
	switch out {
	case reviewApproved:
		return s.execute(a)
	case reviewDiscarded:
		return then()
	case reviewRefused:
		s.fail("Write not authorized; the plan was not run")
	case reviewDeclined:
		s.stage = authorStageDeclined
	}
	return nil
}

func (s *AppleMDMPayloadsAuthoringScreen) fail(msg string) {
	s.stage, s.validateErrs, s.errTop = authorStageErrors, []string{msg}, 0
}

func (s *AppleMDMPayloadsAuthoringScreen) startEditor() tea.Cmd {
	policyName := strings.TrimSpace(s.name.Value())
	if policyName == "" {
		// Use the suggested default so the operator can just hit Enter.
		policyName = suggestPolicyName(s.payload)
		s.name.SetValue(policyName)
	}
	s.policyName = policyName

	// Write skeleton to a temp dir we can clean up on cancel.
	dir, err := os.MkdirTemp("", "jc-mdm-author-*")
	if err != nil {
		s.editErr = fmt.Sprintf("could not allocate temp dir: %v", err)
		s.fail(s.editErr)
		return nil
	}
	path := filepath.Join(dir, safeFilename(s.payload.Type)+".yaml")
	scaffold := apple_mdm.EmitValuesSkeleton(s.payload)
	if err := os.WriteFile(path, []byte(scaffold), 0o600); err != nil {
		os.RemoveAll(dir)
		s.editErr = fmt.Sprintf("could not write skeleton: %v", err)
		s.fail(s.editErr)
		return nil
	}
	s.tmpDir = dir
	s.tmpFile = path
	s.stage = authorStageEditing
	return applePolicyAuthorEditor(path)
}

// reopenEditor takes the operator back to $EDITOR with whatever they
// last had. tmpFile persists between edits so they don't lose progress.
func (s *AppleMDMPayloadsAuthoringScreen) reopenEditor() tea.Cmd {
	if s.tmpFile == "" {
		return nil
	}
	s.stage = authorStageEditing
	return applePolicyAuthorEditor(s.tmpFile)
}

func (s *AppleMDMPayloadsAuthoringScreen) handleEditorFinished(msg applePolicyAuthorEditorMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		s.editErr = msg.err.Error()
		s.fail("editor exited with error: " + msg.err.Error())
		return s, nil
	}
	s.stage = authorStageValidating
	return s, s.validateCmd()
}

func (s *AppleMDMPayloadsAuthoringScreen) validateCmd() tea.Cmd {
	path := s.tmpFile
	payload := s.payload
	return func() tea.Msg {
		raw, err := os.ReadFile(path)
		if err != nil {
			return applePolicyAuthorValidateMsg{err: fmt.Errorf("reading edited file: %w", err)}
		}
		var parsed map[string]any
		if err := yaml.Unmarshal(raw, &parsed); err != nil {
			return applePolicyAuthorValidateMsg{err: fmt.Errorf("parsing YAML: %w", err)}
		}
		if parsed == nil {
			parsed = map[string]any{}
		}
		typed, err := apple_mdm.CoerceAndValidate(payload, parsed)
		if err != nil {
			return applePolicyAuthorValidateMsg{err: err}
		}
		var buf bytes.Buffer
		err = apple_mdm.EmitMobileconfig(&buf,
			apple_mdm.EnvelopeOpts{},
			[]apple_mdm.PayloadInstance{{Schema: payload, Values: typed}})
		if err != nil {
			return applePolicyAuthorValidateMsg{err: fmt.Errorf("emitting plist: %w", err)}
		}
		return applePolicyAuthorValidateMsg{
			typed:       typed,
			mobileconfg: buf.Bytes(),
		}
	}
}

// handleValidateFinished takes the validated values; a valid profile goes
// straight to its plan. Nothing is written until that plan is confirmed.
func (s *AppleMDMPayloadsAuthoringScreen) handleValidateFinished(msg applePolicyAuthorValidateMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		s.validateErrs, s.errTop = splitErrLines(msg.err.Error()), 0
		s.stage = authorStageErrors
		return s, nil
	}
	s.values = msg.typed
	s.mobileconfig = msg.mobileconfg
	if !appleWriteAvailable(s.sess, false) {
		s.fail("This profile cannot create a policy: " + writeBlockedWhy(s.sess))
		return s, nil
	}
	s.openPlan()
	return s, nil
}

func writeBlockedWhy(s *session.Session) string {
	if s == nil {
		return "no session is attached"
	}
	return fmt.Sprintf("profile %q does not permit tenant writes", s.Profile())
}

// write is the reviewed write for the current name, values and profile.
func (s *AppleMDMPayloadsAuthoringScreen) write() appleWrite {
	return appleWrite{
		name: s.policyName, payload: s.payload, osFamily: apple_mdm.OSFamilyDarwin, redispatch: true,
		values: s.values, mobileconfig: s.mobileconfig,
	}
}

// openPlan shows the plan of the current write for confirmation.
func (s *AppleMDMPayloadsAuthoringScreen) openPlan() {
	plan, _, err := s.write().plan(s.sess)
	if err != nil {
		s.fail(err.Error())
		return
	}
	s.review.plan(s.sess, plan, s.width, s.height)
	s.errTop = 0
	s.stage = authorStagePreview
}

// execute runs the confirmed plan, but only if the screen still describes what
// was reviewed.
func (s *AppleMDMPayloadsAuthoringScreen) execute(a session.Action) tea.Cmd {
	w := s.write()
	cur, err := w.action()
	if err != nil || !sameAction(cur, a) {
		s.fail("The policy changed after the plan was shown; nothing was created. Review it again")
		return nil
	}
	s.stage = authorStageCreating
	return w.run(s.sess, v2For(s.sess, newV2ClientForAuthoring), a)
}

func (s *AppleMDMPayloadsAuthoringScreen) handleCreateFinished(msg applePolicyAuthorCreateMsg) (tea.Model, tea.Cmd) {
	if s.stage != authorStageCreating {
		return s, nil // a replayed or stale result changes nothing
	}
	if msg.err != nil {
		s.createError = msg.err.Error()
		s.stage = authorStageFailed
		return s, nil
	}
	s.policyID = msg.policyID
	s.policyName = msg.policyName
	s.stage = authorStageSuccess
	return s, func() tea.Msg { return tui.RefreshListMsg{} }
}

func (s *AppleMDMPayloadsAuthoringScreen) Dispose() {
	if s.tmpDir != "" {
		_ = os.RemoveAll(s.tmpDir)
		s.tmpDir = ""
	}
}

// errorLines are the validation errors, wrapped to w cells.
func (s *AppleMDMPayloadsAuthoringScreen) errorLines(w int) []string {
	var lines []string
	for _, l := range s.validateErrs {
		lines = append(lines, wrapCells("  "+safe(l), max(w, 20))...)
	}
	return lines
}

func (s *AppleMDMPayloadsAuthoringScreen) View() string {
	w := max(s.width, 20)
	if s.review.open() {
		return s.review.confirm.View()
	}
	switch s.stage {
	case authorStageName:
		lines := []string{style.Subtitle.Render(cellTrunc("Name your JumpCloud policy", w)),
			cellTrunc("Payload: "+safe(s.payload.Type), w)}
		if s.payload.Title != "" {
			lines = append(lines, cellTrunc("Title:   "+safe(s.payload.Title), w))
		}
		lines = append(lines, "", s.name.View())
		return renderWindowed(lines, len(lines)-1, s.height, 0)

	case authorStageEditing, authorStageValidating:
		// $EDITOR has taken the terminal; nothing meaningful to draw.
		return "Validating" + style.Glyphs().Ellipsis

	case authorStageErrors, authorStageDeclined:
		head := style.Error.Render(cellTrunc("Validation failed:", w))
		var lines []string
		if s.stage == authorStageDeclined {
			head = style.Subtitle.Render(cellTrunc("Plan cancelled. Nothing was written.", w))
		} else {
			lines = s.errorLines(w)
			lines = lines[min(s.errTop, max(len(lines)-1, 0)):]
		}
		return strings.Join(append([]string{head}, windowLines(lines, 0, max(s.height-1, 0))...), "\n")

	case authorStagePreview:
		return style.Subtitle.Render(cellTrunc("Plan unavailable", w))

	case authorStageCreating:
		return strings.Join(wrapCells(fmt.Sprintf("%s Creating JumpCloud policy %q%s", style.Glyphs().Spinner.Frames[0], safe(s.policyName), style.Glyphs().Ellipsis), w), "\n")

	case authorStageSuccess:
		lines := []string{style.Success.Render("Policy created."), ""}
		for _, l := range []string{"ID:   " + safe(s.policyID), "Name: " + safe(s.policyName), "Type: " + safe(s.payload.Type)} {
			lines = append(lines, wrapCells("  "+l, w)...)
		}
		return strings.Join(lines, "\n")

	case authorStageFailed:
		return strings.Join(append([]string{style.Error.Render("Failed to create policy:"), ""}, wrapCells("  "+safe(s.createError), w)...), "\n")
	}
	return ""
}

// safeFilename strips characters that would surprise an editor's path
// handling — Apple payload types can contain parens (com.apple.MCX(FileVault2))
// which shells and some editors treat as syntax.
func safeFilename(s string) string {
	r := strings.NewReplacer(
		"(", "_",
		")", "_",
		" ", "_",
		"/", "_",
	)
	return r.Replace(s)
}

// splitErrLines turns CoerceAndValidate's "header: \n  - a\n  - b"
// shape into a slice the View can render as bullet points.
func splitErrLines(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// extractPolicyIDName pulls .id and .name out of the create response.
// Kept tolerant: missing fields yield "" rather than an error, because
// the create itself succeeded — only the display is degraded.
func extractPolicyIDName(raw []byte) (string, string) {
	var resp struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := yaml.Unmarshal(raw, &resp); err != nil { // YAML parses JSON cleanly
		return "", ""
	}
	return resp.ID, resp.Name
}
