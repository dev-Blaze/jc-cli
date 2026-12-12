package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/pwpolicy"
	"github.com/TheJumpCloud/jc-cli/internal/schema"
	"github.com/TheJumpCloud/jc-cli/internal/text"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// newV1ClientForPasswordPolicy is overridable for tests.
var newV1ClientForPasswordPolicy = api.NewV1Client

// newV2ClientForPasswordPolicy is overridable for tests. The screen reads two
// different APIs: the org-wide default lives in V1 /organizations settings,
// while the group-bound policies are a V2 resource.
var newV2ClientForPasswordPolicy = api.NewV2Client

// passwordPolicyField describes one editable policy knob, in display
// order with group headers.
type passwordPolicyField struct {
	Key   string
	Label string
	Group string // rendered as a section header when it changes
	Bool  bool   // true = toggle, false = integer input
}

// passwordPolicyFields is the curated display order for the fields
// verified live on 2026-07-16. Unknown keys the server adds later are
// appended after these (editable when bool/number) so the screen never
// silently drops policy state on save.
var passwordPolicyFields = []passwordPolicyField{
	{Key: "enableMinLength", Label: "Enforce minimum length", Group: "Complexity", Bool: true},
	{Key: "minLength", Label: "Minimum length", Group: "Complexity"},
	{Key: "needsLowercase", Label: "Require lowercase", Group: "Complexity", Bool: true},
	{Key: "needsUppercase", Label: "Require uppercase", Group: "Complexity", Bool: true},
	{Key: "needsNumeric", Label: "Require number", Group: "Complexity", Bool: true},
	{Key: "needsSymbolic", Label: "Require symbol", Group: "Complexity", Bool: true},
	{Key: "allowUsernameSubstring", Label: "Allow username inside password", Group: "Complexity", Bool: true},
	{Key: "disallowCommonlyUsedPasswords", Label: "Block commonly used passwords", Group: "Complexity", Bool: true},
	{Key: "disallowSequentialOrRepetitiveChars", Label: "Block sequential/repetitive chars", Group: "Complexity", Bool: true},
	{Key: "displayComplexityOnResetScreen", Label: "Show complexity rules on reset screen", Group: "Complexity", Bool: true},

	{Key: "enablePasswordExpirationInDays", Label: "Enable password expiration", Group: "Expiration", Bool: true},
	{Key: "passwordExpirationInDays", Label: "Expiration (days)", Group: "Expiration"},
	{Key: "enableDaysBeforeExpirationToForceReset", Label: "Force reset before expiry", Group: "Expiration", Bool: true},
	{Key: "daysBeforeExpirationToForceReset", Label: "Days before expiry to force reset", Group: "Expiration"},
	{Key: "enableDaysAfterExpirationToSelfRecover", Label: "Allow self-recovery after expiry", Group: "Expiration", Bool: true},
	{Key: "daysAfterExpirationToSelfRecover", Label: "Days after expiry to self-recover", Group: "Expiration"},

	{Key: "enableMaxLoginAttempts", Label: "Enable max login attempts", Group: "Lockout", Bool: true},
	{Key: "maxLoginAttempts", Label: "Max login attempts", Group: "Lockout"},
	{Key: "enableLockoutTimeInSeconds", Label: "Enable lockout time", Group: "Lockout", Bool: true},
	{Key: "lockoutTimeInSeconds", Label: "Lockout time (seconds)", Group: "Lockout"},
	{Key: "enableResetLockoutCounter", Label: "Enable lockout counter reset", Group: "Lockout", Bool: true},
	{Key: "resetLockoutCounterMinutes", Label: "Reset lockout counter (minutes)", Group: "Lockout"},

	{Key: "enableMaxHistory", Label: "Enforce password history", Group: "Reuse", Bool: true},
	{Key: "maxHistory", Label: "History depth", Group: "Reuse"},
	{Key: "enableMinChangePeriodInDays", Label: "Enforce min change period", Group: "Reuse", Bool: true},
	{Key: "minChangePeriodInDays", Label: "Min change period (days)", Group: "Reuse"},

	{Key: "enableRecoveryEmail", Label: "Allow recovery email", Group: "Recovery", Bool: true},
	{Key: "allowUnenrolledMFAPasswordReset", Label: "Allow reset without MFA enrollment", Group: "Recovery", Bool: true},
}

// passwordPolicyReadOnlyKeys are server-managed values shown but never
// edited or diffed (effectiveDate updates on every save).
var passwordPolicyReadOnlyKeys = map[string]bool{"effectiveDate": true}

// ppStage tracks the screen's state machine.
type ppStage int

const (
	ppStageLoading ppStage = iota
	ppStageEdit
	ppStageEditingValue // inline int input open
	ppStageConfirm
	ppStageSaving
)

// PasswordPolicyScreen views and edits the org's password policy —
// backed by GET/PUT /organizations/{id} (KLA-480). The organization is the
// session's: a credential that can see several (an MSP key) is never resolved by
// taking the first. Saves are strict read-modify-write: the FULL settings object
// from load goes back with only the edited passwordPolicy keys changed, after the
// live settings were re-read and found equal to what the operator reviewed
// (round-trip contract verified live 2026-07-16).
type PasswordPolicyScreen struct {
	session *session.Session
	stage   ppStage
	spinner spinner.Model
	frame   int
	input   textinput.Model

	orgID    string
	orgName  string
	settings map[string]any // full settings object as loaded; never mutated
	base     []byte         // canonical settings JSON as loaded, for the stale check
	original map[string]any // pristine passwordPolicy copy for diffing
	policy   map[string]any // working passwordPolicy copy
	rows     []passwordPolicyField
	cursor   int
	loadErr  error
	loaded   bool

	// groupPolicies are the V2 /passwordpolicies entries: policies bound to
	// user groups and ordered by precedence. They are a different API from
	// the org default above, but an admin thinks of both as "password
	// policy", so both live on this screen.
	groupPolicies []pwpolicy.ListItem
	groupErr      error

	confirm    *component.Confirm
	approved   *session.Action
	discarding bool
	discarded  bool
	err        string   // a local validation message, cleared by the next key
	result     []string // what the last save did, kept until the next edit

	width, height int
	sized         bool // a WindowSizeMsg has arrived; height 0 is then real
}

// ppLoadedMsg carries the load result.
type ppLoadedMsg struct {
	orgID, orgName string
	settings       map[string]any
	base           []byte
	err            error

	groupPolicies []pwpolicy.ListItem
	// groupErr is kept separate from err: failing to read the group-bound
	// policies must not stop the org default from loading and being edited.
	groupErr error
}

// ppSavedMsg carries the save result.
type ppSavedMsg struct {
	err        error // nothing (or, with written, not everything) was saved
	written    bool  // the PUT went out
	unverified string
}

func NewPasswordPolicyScreen() *PasswordPolicyScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	ti := textinput.New()
	ti.CharLimit = 10
	return &PasswordPolicyScreen{spinner: sp, input: ti, stage: ppStageLoading}
}

func (s *PasswordPolicyScreen) Title() string { return "Password Policies" }

func (s *PasswordPolicyScreen) TextInputActive() bool { return s.stage == ppStageEditingValue }

// Confirming reports the plan or discard prompt, which owns the next key.
func (s *PasswordPolicyScreen) Confirming() bool {
	return s.confirm != nil || s.stage == ppStageConfirm
}

// Busy is true while the PUT is in flight, so the shell cannot drop the result.
func (s *PasswordPolicyScreen) Busy() bool { return s.stage == ppStageSaving }

// Dirty is true while an edit is unsaved or a number is being typed.
func (s *PasswordPolicyScreen) Dirty() bool {
	return s.stage == ppStageEditingValue || len(s.changedFields()) > 0
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *PasswordPolicyScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *PasswordPolicyScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// orgOf picks the organization to edit from the list the credential can see:
// the session's own, or the only one. Several with none named is ambiguous and
// refused, never resolved to whichever comes first.
func orgOf(list []byte, sessionOrg string) (id, name string, err error) {
	var parsed struct {
		Results []struct {
			ID          string `json:"id"`
			LegacyID    string `json:"_id"`
			DisplayName string `json:"displayName"`
		} `json:"results"`
	}
	if json.Unmarshal(list, &parsed) != nil || len(parsed.Results) == 0 {
		return "", "", fmt.Errorf("no organizations visible to this API key")
	}
	type org struct{ id, name string }
	var orgs []org
	for _, r := range parsed.Results {
		oid := r.ID
		if oid == "" {
			oid = r.LegacyID
		}
		orgs = append(orgs, org{oid, r.DisplayName})
	}
	if sessionOrg != "" {
		for _, o := range orgs {
			if o.id == sessionOrg {
				return o.id, o.name, nil
			}
		}
		return "", "", fmt.Errorf("this session's organization %s is not among the %d visible to this credential", safe(sessionOrg), len(orgs))
	}
	if len(orgs) == 1 && orgs[0].id != "" {
		return orgs[0].id, orgs[0].name, nil
	}
	return "", "", fmt.Errorf("%d organizations are visible to this credential and the session names none; set org_id for the profile so the right one is edited", len(orgs))
}

// fetchOrgSettings reads one organization's full settings object.
func fetchOrgSettings(ctx context.Context, client *api.V1Client, orgID string) (map[string]any, error) {
	detail, err := client.Get(ctx, "/organizations/"+url.PathEscape(orgID))
	if err != nil {
		return nil, fmt.Errorf("fetching organization: %w", err)
	}
	var parsed struct {
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(detail, &parsed); err != nil || parsed.Settings == nil {
		return nil, fmt.Errorf("organization response carried no settings")
	}
	return parsed.Settings, nil
}

func canonicalAny(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func (s *PasswordPolicyScreen) loadCmd() tea.Cmd {
	sessionOrg := ""
	if s.session != nil {
		sessionOrg = s.session.OrgID()
	}
	newV1, newV2 := newV1ClientForPasswordPolicy, newV2ClientForPasswordPolicy // this session's gated factories, fixed now
	return func() tea.Msg {
		client, err := newV1()
		if err != nil {
			return ppLoadedMsg{err: fmt.Errorf("building v1 client: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		raw, err := client.Get(ctx, "/organizations")
		if err != nil {
			return ppLoadedMsg{err: fmt.Errorf("listing organizations: %w", err)}
		}
		id, name, err := orgOf(raw, sessionOrg)
		if err != nil {
			return ppLoadedMsg{err: err}
		}
		settings, err := fetchOrgSettings(ctx, client, id)
		if err != nil {
			return ppLoadedMsg{err: err}
		}
		msg := ppLoadedMsg{orgID: id, orgName: name, settings: settings, base: canonicalAny(settings)}
		msg.groupPolicies, msg.groupErr = loadGroupPolicies(ctx, newV2)
		return msg
	}
}

// loadGroupPolicies reads the V2 group-bound policies. Its failure is
// reported separately so the org default stays usable on its own.
func loadGroupPolicies(ctx context.Context, newV2 v2Factory) ([]pwpolicy.ListItem, error) {
	client, err := newV2()
	if err != nil {
		return nil, fmt.Errorf("building v2 client: %w", err)
	}
	raw, err := client.Get(ctx, pwpolicy.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("reading group-bound policies: %w", err)
	}
	items, err := pwpolicy.ParseListItems(raw)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Precedence < items[j].Precedence })
	return items, nil
}

// passwordPolicyEntry synthesizes the registry entry used to drill into the
// group-bound policies. It is not a registered schema resource: the list
// projection is flat and sparse while a single read nests everything under
// "policy", so the two cannot share one field list.
func passwordPolicyEntry() tui.ResourceEntry {
	return tui.ResourceEntry{
		Key:          "password-policies-group",
		DisplayName:  "Group Password Policies",
		Category:     tui.CategorySecurity,
		ClientType:   tui.ClientV2,
		ListEndpoint: pwpolicy.Endpoint,
		ResponseKey:  "results",
		Schema: schema.ResourceSchema{
			Resource:      "password-policies-group",
			APIVersion:    "v2",
			Verbs:         []string{"list", "get"},
			DefaultFields: pwpolicy.ListDefaultFields,
			IDField:       "objectId",
			NameField:     "name",
		},
	}
}

func (s *PasswordPolicyScreen) SetSession(v *session.Session) {
	s.session = v
	s.dropPlan()
}

func (s *PasswordPolicyScreen) dropPlan() {
	if s.confirm != nil {
		s.confirm.Invalidate()
	}
	s.confirm, s.approved, s.discarding, s.discarded = nil, nil, false, false
}

// canWrite is true for a writable session on a resolved organization.
func (s *PasswordPolicyScreen) canWrite() bool {
	return writable(s.session) && s.loaded && s.orgID != ""
}

// saveAction is the whole settings object with the working policy swapped in.
func (s *PasswordPolicyScreen) saveAction() (session.Action, []byte, error) {
	settings := make(map[string]any, len(s.settings))
	for k, v := range s.settings {
		settings[k] = v
	}
	settings["passwordPolicy"] = s.policy
	plan, err := json.Marshal(map[string]any{"settings": settings})
	if err != nil {
		return session.Action{}, nil, err
	}
	before, err := json.Marshal(map[string]any{"settings": s.settings})
	return session.NewAction([]string{"jc", "org", "update"}, []string{s.orgID}, plan), before, err
}

// changedKeys are the edited passwordPolicy keys with their working values.
func (s *PasswordPolicyScreen) changedKeys() map[string]any {
	out := map[string]any{}
	for _, f := range s.rows {
		if fmt.Sprintf("%v", s.policy[f.Key]) != fmt.Sprintf("%v", s.original[f.Key]) {
			out[f.Key] = s.policy[f.Key]
		}
	}
	return out
}

// review checks the write against policy, then shows the plan.
func (s *PasswordPolicyScreen) review() tea.Cmd {
	action, before, err := s.saveAction()
	if err == nil {
		err = s.session.Check(action)
	}
	if err != nil {
		return flashCmd(fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err), component.Warn)
	}
	plan := session.NewPlan(s.session, action, before, "organization password policy")
	// The redacted diff hides every key that merely contains "password"; these are
	// bools and whole numbers of known policy fields, so they are safe to show.
	var labels []string
	for _, c := range s.changedFields() {
		labels = append(labels, "Change: "+c)
	}
	if s.orgName != "" {
		labels = append([]string{"Organization: " + safe(s.orgName)}, labels...)
	}
	plan.AlsoShow(labels...)
	s.confirm = component.NewConfirm(s.session, plan, func(a session.Action) { s.approved = &a })
	s.stage = ppStageConfirm
	s.result = nil
	s.sizeConfirm()
	return nil
}

func (s *PasswordPolicyScreen) sizeConfirm() {
	if s.confirm == nil {
		return
	}
	w, h := t58Size(s.width, s.height)
	s.confirm.SetSize(w, max(h-1, 1))
}

// confirmKey feeds a key to the open prompt and acts on its outcome.
func (s *PasswordPolicyScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
	c := s.confirm
	c.Update(msg)
	switch {
	case s.approved != nil:
		a := *s.approved
		s.approved, s.confirm = nil, nil
		return s.execute(a)
	case s.discarded:
		s.dropPlan()
		return popCmd()
	case !c.Confirming():
		asked := s.discarding
		s.dropPlan()
		s.stage = ppStageEdit
		if msg.String() == "y" && !asked {
			s.result = []string{"Write not authorized; review the changes again. Nothing was written."}
		}
	}
	return nil
}

// execute runs a confirmed plan only if the screen still says what was reviewed.
func (s *PasswordPolicyScreen) execute(a session.Action) tea.Cmd {
	now, _, err := s.saveAction()
	if err != nil || !sameAction(now, a) {
		s.stage = ppStageEdit
		s.result = []string{"The policy changed after the plan was shown. Nothing was written."}
		return nil
	}
	s.stage = ppStageSaving
	s.result = nil
	orgID, base, changed := s.orgID, s.base, s.changedKeys()
	var spent atomic.Bool
	newV1 := newV1ClientForPasswordPolicy // this session's gated factory, fixed now
	return tea.Batch(style.SpinTick(s.spinner), func() tea.Msg {
		if !spent.CompareAndSwap(false, true) {
			return ppSavedMsg{err: errors.New("write already submitted")}
		}
		return writePasswordPolicy(a, orgID, base, changed, newV1)
	})
}

// writePasswordPolicy makes the one PUT of a confirmed plan (its authorization
// was consumed by the confirmation). The live settings must still equal what the
// operator reviewed, because the PUT replaces the whole object, and the result
// is read back: a 2xx is not proof the change landed.
func writePasswordPolicy(a session.Action, orgID string, base []byte, changed map[string]any, newV1 v1Factory) ppSavedMsg {
	var body map[string]any
	if err := json.Unmarshal(a.Plan, &body); err != nil {
		return ppSavedMsg{err: err}
	}
	client, err := newV1()
	if err != nil {
		return ppSavedMsg{err: err}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	live, err := fetchOrgSettings(ctx, client, orgID)
	if err != nil {
		return ppSavedMsg{err: fmt.Errorf("re-reading the organization before writing: %w", err)}
	}
	if string(canonicalAny(live)) != string(base) {
		return ppSavedMsg{err: errors.New("the organization settings changed on the server since this screen loaded (press r to reload and review again)")}
	}
	if _, err := client.Update(ctx, "/organizations/"+url.PathEscape(orgID), body); err != nil {
		return ppSavedMsg{err: err, written: true}
	}
	msg := ppSavedMsg{written: true}
	after, err := fetchOrgSettings(ctx, client, orgID)
	if err != nil {
		msg.unverified = "the re-read failed: " + err.Error()
		return msg
	}
	policy, _ := after["passwordPolicy"].(map[string]any)
	for k, v := range changed {
		if !reflect.DeepEqual(policy[k], v) {
			msg.unverified = "the re-read does not show the new value of " + k
			return msg
		}
	}
	return msg
}

func (s *PasswordPolicyScreen) savedLines(m ppSavedMsg) []string {
	switch {
	case m.err != nil && m.written:
		return []string{"Save failed (the policy may be unchanged; press r to reload): " + safe(m.err.Error())}
	case m.err != nil:
		return []string{"Nothing was written: " + safe(m.err.Error())}
	case m.unverified != "":
		return []string{"Written, but not verified: " + safe(m.unverified)}
	}
	return []string{"Saved and verified."}
}

// buildRows composes the display order: curated fields that exist in
// the response first, then any unknown keys (alphabetical would churn
// on map order — sort for stability).
func (s *PasswordPolicyScreen) buildRows() {
	s.rows = s.rows[:0]
	seen := map[string]bool{}
	for _, f := range passwordPolicyFields {
		if _, ok := s.policy[f.Key]; ok {
			s.rows = append(s.rows, f)
			seen[f.Key] = true
		}
	}
	var extras []string
	for k := range s.policy {
		if !seen[k] && !passwordPolicyReadOnlyKeys[k] {
			extras = append(extras, k)
		}
	}
	sortStrings(extras)
	for _, k := range extras {
		_, isBool := s.policy[k].(bool)
		s.rows = append(s.rows, passwordPolicyField{Key: k, Label: k, Group: "Other", Bool: isBool})
	}
}

func sortStrings(ss []string) {
	for i := 1; i < len(ss); i++ {
		for j := i; j > 0 && ss[j] < ss[j-1]; j-- {
			ss[j], ss[j-1] = ss[j-1], ss[j]
		}
	}
}

// changedFields diffs working policy against the pristine copy. Only bools and
// numbers are ever editable, so the values are safe to show.
func (s *PasswordPolicyScreen) changedFields() []string {
	var out []string
	for _, f := range s.rows {
		if fmt.Sprintf("%v", s.policy[f.Key]) != fmt.Sprintf("%v", s.original[f.Key]) {
			out = append(out, fmt.Sprintf("%s: %s %s %s", safe(f.Label), safe(fmt.Sprint(s.original[f.Key])), style.Glyphs().Arrow, safe(fmt.Sprint(s.policy[f.Key]))))
		}
	}
	return out
}

func (s *PasswordPolicyScreen) reload() tea.Cmd {
	s.stage, s.err, s.result = ppStageLoading, "", nil
	s.loadErr, s.groupErr = nil, nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *PasswordPolicyScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height, s.sized = m.Width, m.Height, true
		s.sizeConfirm()
		return s, nil

	case spinner.TickMsg:
		if s.stage == ppStageLoading || s.stage == ppStageSaving {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			s.frame++
			return s, cmd
		}
		return s, nil

	case ppLoadedMsg:
		s.stage = ppStageEdit
		// The group-bound half is independent of the org default: keep
		// whatever loaded even if the other half failed.
		s.groupPolicies, s.groupErr = m.groupPolicies, m.groupErr
		if m.err != nil {
			s.loadErr, s.loaded = m.err, false
			return s, nil
		}
		policy, _ := m.settings["passwordPolicy"].(map[string]any)
		if policy == nil {
			s.loadErr, s.loaded = errors.New("organization settings carry no passwordPolicy block"), false
			return s, nil
		}
		s.orgID, s.orgName, s.settings, s.base = m.orgID, m.orgName, m.settings, m.base
		// Work on a deep copy so s.settings stays exactly what the server sent.
		var work map[string]any
		_ = json.Unmarshal(canonicalAny(policy), &work)
		s.policy = work
		s.original = make(map[string]any, len(work))
		for k, v := range work {
			s.original[k] = v
		}
		s.buildRows()
		s.cursor = clampScroll(s.cursor, len(s.rows))
		s.loadErr, s.loaded = nil, true
		return s, nil

	case ppSavedMsg:
		s.result = s.savedLines(m)
		text, sev := "Saved", component.Info
		if m.err != nil || m.unverified != "" {
			text, sev = "Save incomplete: see the result", component.Warn
		}
		s.stage = ppStageLoading
		// The reload does not clear s.result: what happened stays on screen.
		return s, tea.Batch(style.SpinTick(s.spinner), s.loadCmd(), flashCmd(text, sev))

	case tea.KeyMsg:
		s.err = ""
		if s.stage == ppStageSaving {
			return s, nil
		}
		if s.confirm != nil {
			return s, s.confirmKey(m)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.stage == ppStageEditingValue {
			var cmd tea.Cmd
			s.input, cmd = s.input.Update(m)
			return s, cmd
		}
	}
	return s, nil
}

func (s *PasswordPolicyScreen) rowIs(f func(passwordPolicyField) bool) bool {
	return s.cursor >= 0 && s.cursor < len(s.rows) && f(s.rows[s.cursor])
}

func (s *PasswordPolicyScreen) toggle() tea.Cmd {
	if s.cursor < len(s.rows) {
		f := s.rows[s.cursor]
		if b, ok := s.policy[f.Key].(bool); ok && f.Bool {
			s.policy[f.Key] = !b
			s.result = nil
		}
	}
	return nil
}

func (s *PasswordPolicyScreen) startEdit() tea.Cmd {
	f := s.rows[s.cursor]
	s.input.SetValue(fmt.Sprintf("%v", s.policy[f.Key]))
	s.input.Focus()
	s.stage = ppStageEditingValue
	return textinput.Blink
}

func (s *PasswordPolicyScreen) applyEdit() tea.Cmd {
	f := s.rows[s.cursor]
	n, err := strconv.Atoi(strings.TrimSpace(s.input.Value()))
	s.input.Blur()
	s.stage = ppStageEdit
	if err != nil {
		s.err = fmt.Sprintf("%s: %q is not a whole number", safe(f.Label), safe(s.input.Value()))
		return nil
	}
	// JSON numbers decode as float64; store the same type back so the diff and
	// the wire value stay consistent.
	s.policy[f.Key] = float64(n)
	s.result = nil
	return nil
}

func (s *PasswordPolicyScreen) cancelEdit() tea.Cmd {
	s.input.Blur()
	s.stage = ppStageEdit
	return nil
}

func (s *PasswordPolicyScreen) leave() tea.Cmd {
	if !s.Dirty() {
		return popCmd()
	}
	s.confirm = component.NewSimpleConfirm("Discard unsaved changes?", func() { s.discarded = true })
	s.discarding = true
	s.sizeConfirm()
	return nil
}

func (s *PasswordPolicyScreen) openGroupPolicies() tea.Cmd {
	return func() tea.Msg { return tui.PushScreenMsg{Screen: NewListScreen(passwordPolicyEntry())} }
}

// Bindings are the keys of the current state; footer, help and dispatch share
// them. Toggle is offered on a switch, Enter-to-edit on a number, and neither in
// a read-only session.
func (s *PasswordPolicyScreen) Bindings() []binding.Binding {
	back := hid(popCmdFn, nil, "esc")
	switch {
	case s.stage == ppStageSaving:
		return []binding.Binding{hid(teach("Saving, wait for it to finish"), nil, "esc")}
	case s.confirm != nil:
		cancel := func() tea.Cmd { return s.confirmKey(tea.KeyMsg{Type: tea.KeyEsc}) }
		if s.confirm.Phase() == component.PhaseTyping {
			return []binding.Binding{adv(groupAct, 90, "esc", "cancel", []string{"esc"}, cancel, nil)}
		}
		// Lowercase only: Y means "copy CLI" elsewhere and must never confirm a write.
		return []binding.Binding{
			adv(groupAct, 100, "y", "confirm", []string{"y"}, func() tea.Cmd { return s.confirmKey(keyRune('y')) }, nil),
			adv(groupAct, 90, "n/esc", "cancel", []string{"n", "esc"}, cancel, nil),
		}
	case s.stage == ppStageEditingValue:
		return []binding.Binding{
			adv(groupAct, 100, "enter", "apply", []string{"enter"}, s.applyEdit, nil),
			adv(groupAct, 90, "esc", "cancel", []string{"esc"}, s.cancelEdit, nil),
		}
	case s.stage == ppStageLoading:
		return []binding.Binding{back}
	case s.loadErr != nil || !s.loaded:
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.reload, nil), back}
	}
	isBool := func() bool { return s.rowIs(func(f passwordPolicyField) bool { return f.Bool }) }
	isNum := func() bool { return s.rowIs(func(f passwordPolicyField) bool { return !f.Bool }) }
	has := func() bool { return len(s.rows) > 0 }
	dirty := func() bool { return len(s.changedFields()) > 0 }
	canWrite := s.canWrite
	groups := func() bool { return len(s.groupPolicies) > 0 }
	return []binding.Binding{
		adv(groupAct, 100, "ctrl+s", "save", []string{"ctrl+s"}, s.review, func() bool { return canWrite() && dirty() }),
		hid(func() tea.Cmd { return flashCmd("No changes to save", component.Info) }, func() bool { return canWrite() && !dirty() }, "ctrl+s"),
		hid(func() tea.Cmd { return writeBlockedFlash(s.session, "") }, func() bool { return !canWrite() && has() }, "ctrl+s", " ", "enter", "h", "l"),
		adv(groupAct, 95, "space", "toggle", []string{" ", "enter"}, s.toggle, func() bool { return canWrite() && isBool() }),
		hid(s.toggle, func() bool { return canWrite() && isBool() }, "h", "l"),
		adv(groupAct, 94, "enter", "edit", []string{"enter"}, s.startEdit, func() bool { return canWrite() && isNum() }),
		adv(groupNav, 90, "j", "down", []string{"j", "down"}, func() tea.Cmd { s.move(1); return nil }, func() bool { return has() && s.cursor < len(s.rows)-1 }),
		adv(groupNav, 89, "k", "up", []string{"k", "up"}, func() tea.Cmd { s.move(-1); return nil }, func() bool { return s.cursor > 0 }),
		adv(groupNav, 80, "g", "group policies", []string{"g"}, s.openGroupPolicies, groups),
		adv(groupAct, 50, "r", "reload", []string{"r"}, s.reload, func() bool { return !dirty() }),
		hid(teach("Save or discard your changes (esc) before reloading"), dirty, "r"),
		hid(s.leave, nil, "esc"),
	}
}

func (s *PasswordPolicyScreen) move(d int) {
	s.cursor = max(0, min(s.cursor+d, len(s.rows)-1))
}

// ppMinBody is the fewest body rows worth windowing; a terminal shorter than the
// heading plus this draws the heading alone rather than a one-row peephole.
const ppMinBody = 3

func (s *PasswordPolicyScreen) View() string {
	w, h := t58Size(s.width, s.height)
	if s.sized {
		h = s.height
	}
	if s.confirm != nil {
		return style.Subtitle.Render(cellTrunc(s.Title(), w)) + "\n" + s.confirm.View()
	}
	switch {
	case s.stage == ppStageLoading:
		return t58Loading(w, h, "organization password policy", s.frame)
	case s.stage == ppStageSaving:
		return component.Loading{Width: w, Height: h, Noun: "organization password policy (saving)", Frame: s.frame}.View()
	case s.loadErr != nil:
		var out []string
		for _, l := range s.result { // a failed reload must not hide what the save did
			out = append(out, cellTrunc(l, w))
		}
		p := component.ErrorPanel{Width: w, Height: max(h-len(out), 1), Err: s.loadErr, Actions: []key.Binding{t58Retry()}}
		if s.session != nil {
			hs := s.session.Hosts()
			p.Host, p.Region = hs.V1, hs.Region
		}
		return strings.Join(append(out, p.View()), "\n")
	}

	header := "Organization password policy"
	if s.orgName != "" {
		header += " " + style.Glyphs().Dash + " " + safe(s.orgName)
	}
	head := []string{style.Subtitle.Render(cellTrunc(header, w))}
	if !writable(s.session) {
		head = append(head, style.Hint.Render(cellTrunc("Read-only: you can browse the policy but not change it.", w)))
	}
	if s.err != "" {
		head = append(head, style.Error.Render(cellTrunc("Error: "+s.err, w)))
	}
	for _, l := range s.result {
		head = append(head, cellTrunc(l, w))
	}
	if h-len(head) < ppMinBody {
		return strings.Join(head[:min(len(head), max(h, 0))], "\n")
	}

	// Build body lines with the cursor's line index tracked, then
	// window so the selected row is always on screen.
	var lines []string
	focusLine := 0
	lastGroup := ""
	for i, f := range s.rows {
		if f.Group != lastGroup {
			lines = append(lines, style.SectionHeader.Render(safe(f.Group)))
			lastGroup = f.Group
		}
		val := safe(fmt.Sprintf("%v", s.policy[f.Key]))
		if f.Bool {
			if s.policy[f.Key] == true {
				val = "on"
			} else {
				val = "off"
			}
		} else if fl, ok := s.policy[f.Key].(float64); ok {
			val = strconv.FormatFloat(fl, 'f', -1, 64)
		}
		changed := ""
		if fmt.Sprintf("%v", s.policy[f.Key]) != fmt.Sprintf("%v", s.original[f.Key]) {
			changed = style.Error.Render(" *")
		}
		label := padTo(safe(f.Label), min(40, max(w-14, 10)))
		line := label + " " + val + changed
		if i == s.cursor {
			if s.stage == ppStageEditingValue {
				line = label + " " + s.input.View()
			}
			lines = append(lines, style.SelectedRow.Render(cellTrunc("> "+line, w)))
			focusLine = len(lines) - 1
		} else {
			lines = append(lines, cellTrunc("  "+line, w))
		}
	}
	// A section heading may span rows; measure what is drawn.
	var phys []string
	physFocus := 0
	all := append(lines, s.groupPolicyLines(w)...)
	for i, l := range all {
		if i == focusLine {
			physFocus = len(phys)
		}
		phys = append(phys, strings.Split(l, "\n")...)
	}
	return strings.Join(append(head, windowLines(phys, physFocus, h-len(head))...), "\n")
}

// groupErrText names what went wrong reading the group-bound policies.
func groupErrText(err error) string {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			return "Permission denied (HTTP 403): your admin role cannot read group-bound password policies."
		case http.StatusNotFound:
			return "Group-bound password policies are not configured (HTTP 404) in this organization."
		}
	}
	return safe(err.Error())
}

// groupPolicyLines renders the V2 group-bound policies beneath the org
// default. They are shown rather than edited here: the two halves are
// different APIs with different shapes, and `g` opens the group-bound list
// where they can be inspected properly.
func (s *PasswordPolicyScreen) groupPolicyLines(w int) []string {
	var out []string
	out = append(out, "", style.SectionHeader.Render("Group-bound policies"))

	switch {
	case s.groupErr != nil:
		out = append(out, "  "+style.Error.Render(cellTrunc(groupErrText(s.groupErr), max(w-2, 1))))
		return out
	case len(s.groupPolicies) == 0:
		out = append(out, "  "+style.Subtitle.Render(cellTrunc(
			"none "+style.Glyphs().Dash+" every user falls under the organization default above", max(w-2, 1))))
		return out
	}

	for _, p := range s.groupPolicies {
		name := safe(p.Name)
		if name == "" {
			name = style.Subtitle.Render("(unnamed)")
		}
		marker := " "
		if p.Default {
			marker = "*"
		}
		out = append(out, cellTrunc(fmt.Sprintf("  %s %s precedence %-4d %s",
			marker, padTo(cellTrunc(name, 32), 32), p.Precedence, pluralGroups(p.GroupCount)), w))
	}
	out = append(out, "  "+style.Subtitle.Render(cellTrunc(
		"* organization default "+style.Glyphs().Sep+" lowest precedence wins", max(w-2, 1))))
	return out
}

func pluralGroups(n int) string {
	return text.Count(n, "group")
}
