package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/devsettings"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// Organization-wide device settings (KLA-485). A virtual registry entry rather
// than a generic list: these are two singletons with no collection behind
// them, the same shape as the patch-management and mfa-overview entries.
//
// Saving is one reviewed plan that covers every PUT it will make. After the
// confirmation each PUT is authorized before the first one is sent (a refusal
// writes nothing), the live settings are re-read and must still equal what the
// operator saw, and the screen reports exactly what was applied. The sign-in PUT
// sends the whole settings array with only the edited fields changed (correct
// whether the PUT replaces or merges) and keeps every field of every entry the
// server sent, known or not.
//
// shortcut: top-level sign-in fields other than "settings" (organizationObjectId)
// are not sent back, which matches the CLI's live-verified body; revisit if the
// API ever returns settings that a PUT must round-trip.
//
// /devices/settings/ssao is deliberately absent: it returns HTTP 501 on a live
// tenant. See devsettings.SSAOEndpoint.

var newV2ClientForDeviceSettings = api.NewV2Client

type deviceSettingsStage int

const (
	dsStageLoading deviceSettingsStage = iota
	dsStageBrowse
	dsStageConfirm
	dsStageSaving
)

// dsRow is one editable setting. Sign-in contributes two rows per OS family
// (enabled, and the default permission); password sync contributes one.
type dsRow struct {
	Group string
	Label string
	// OSFamily is set for sign-in rows, empty for the password sync row.
	OSFamily string
	// Permission marks the row that cycles STANDARD/ADMIN rather than toggling.
	Permission bool
	Value      string
	Original   string
}

func (r dsRow) Changed() bool { return r.Value != r.Original }

type dsLoadedMsg struct {
	signIn  devsettings.SignInSettings
	entries []map[string]any // the sign-in settings exactly as the server sent them
	signRaw []byte           // canonical sign-in body, for the stale check
	syncRaw []byte           // canonical password-sync body, for the stale check
	sync    bool
	err     error
}

// dsResult is what one PUT did.
type dsResult struct {
	Name, Status, Detail string
}

type dsSavedMsg struct {
	results []dsResult
	err     error // nothing was written
}

// DeviceSettingsScreen shows and edits both org device-settings singletons.
type DeviceSettingsScreen struct {
	session *session.Session
	stage   deviceSettingsStage
	spinner spinner.Model
	frame   int

	signIn  devsettings.SignInSettings
	entries []map[string]any
	signRaw []byte
	syncRaw []byte
	rows    []dsRow
	cursor  int
	loadErr error
	loaded  bool

	confirm    *component.Confirm
	approved   *session.Action
	discarding bool
	discarded  bool
	result     []string // what the last save did, kept until the next edit

	width, height int
}

func NewDeviceSettingsScreen() *DeviceSettingsScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	return &DeviceSettingsScreen{spinner: sp, stage: dsStageLoading}
}

func (s *DeviceSettingsScreen) Title() string { return "Device Settings" }

// Confirming reports the plan or discard prompt, which owns the next key.
func (s *DeviceSettingsScreen) Confirming() bool {
	return s.confirm != nil || s.stage == dsStageConfirm
}

// Busy is true while the PUTs are in flight, so the shell cannot drop the result.
func (s *DeviceSettingsScreen) Busy() bool { return s.stage == dsStageSaving }

// Dirty is true while an edit has not been saved.
func (s *DeviceSettingsScreen) Dirty() bool {
	for _, r := range s.rows {
		if r.Changed() {
			return true
		}
	}
	return false
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *DeviceSettingsScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *DeviceSettingsScreen) SetSession(v *session.Session) {
	s.session = v
	s.dropPlan()
}

func (s *DeviceSettingsScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *DeviceSettingsScreen) dropPlan() {
	if s.confirm != nil {
		s.confirm.Invalidate()
	}
	s.confirm, s.approved, s.discarding, s.discarded = nil, nil, false, false
}

// canonical re-encodes JSON with sorted keys so two reads compare equal exactly
// when they say the same thing.
func canonicalJSON(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	b, _ := json.Marshal(v)
	return b
}

func (s *DeviceSettingsScreen) loadCmd() tea.Cmd {
	newV2 := newV2ClientForDeviceSettings // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return dsLoadedMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		rawSignIn, err := client.Get(ctx, devsettings.SignInEndpoint)
		if err != nil {
			return dsLoadedMsg{err: fmt.Errorf("reading sign-in settings: %w", err)}
		}
		signIn, err := devsettings.ParseSignIn(rawSignIn)
		if err != nil {
			return dsLoadedMsg{err: err}
		}
		var shape struct {
			Settings []map[string]any `json:"settings"`
		}
		if err := json.Unmarshal(rawSignIn, &shape); err != nil {
			return dsLoadedMsg{err: fmt.Errorf("decoding sign-in settings: %w", err)}
		}

		rawSync, err := client.Get(ctx, devsettings.PasswordSyncEndpoint)
		if err != nil {
			return dsLoadedMsg{err: fmt.Errorf("reading password sync setting: %w", err)}
		}
		var sync devsettings.PasswordSync
		if err := json.Unmarshal(rawSync, &sync); err != nil {
			return dsLoadedMsg{err: fmt.Errorf("decoding password sync setting: %w", err)}
		}

		return dsLoadedMsg{signIn: signIn, entries: shape.Settings, sync: sync.Enabled,
			signRaw: canonicalJSON(rawSignIn), syncRaw: canonicalJSON(rawSync)}
	}
}

// buildRows lays the two singletons out as one editable list.
func (s *DeviceSettingsScreen) buildRows(sync bool) {
	s.rows = s.rows[:0]
	for _, st := range s.signIn.Settings {
		enabled := "off"
		if st.Enabled {
			enabled = "on"
		}
		s.rows = append(s.rows,
			dsRow{Group: "Sign In with JumpCloud", Label: st.OSFamily + " enabled",
				OSFamily: st.OSFamily, Value: enabled, Original: enabled},
			dsRow{Group: "Sign In with JumpCloud", Label: st.OSFamily + " default permission",
				OSFamily: st.OSFamily, Permission: true,
				Value: st.DefaultPermission, Original: st.DefaultPermission},
		)
	}

	syncVal := "off"
	if sync {
		syncVal = "on"
	}
	s.rows = append(s.rows, dsRow{
		Group: "Password sync", Label: "New devices sync passwords by default",
		Value: syncVal, Original: syncVal,
	})
}

func (s *DeviceSettingsScreen) changed() []string {
	var out []string
	for _, r := range s.rows {
		if r.Changed() {
			out = append(out, fmt.Sprintf("%s: %s -> %s", r.Label, r.Original, r.Value))
		}
	}
	return out
}

// orgMismatch is true when the settings read belong to a different organization
// than the one this session is attached to: nothing may be written then.
func (s *DeviceSettingsScreen) orgMismatch() bool {
	id := s.signIn.OrganizationObjectID
	return s.session != nil && s.session.OrgID() != "" && id != "" && id != s.session.OrgID()
}

func (s *DeviceSettingsScreen) canWrite() bool { return writable(s.session) && !s.orgMismatch() }

// dsPart is one PUT of a write.
type dsPart struct {
	name     string
	endpoint string
	body     map[string]any
	action   session.Action
}

// dsWrite is the whole reviewed change: every PUT and the plan that covers them.
type dsWrite struct {
	parts  []dsPart
	action session.Action
	before []byte
}

// signInBody is the loaded sign-in entries with the edited fields changed and
// everything else, unknown fields included, untouched.
func (s *DeviceSettingsScreen) signInBody() map[string]any {
	merged := make([]any, len(s.entries))
	for i, e := range s.entries {
		cp := make(map[string]any, len(e))
		for k, v := range e {
			cp[k] = v
		}
		fam, _ := cp["osFamily"].(string)
		for _, r := range s.rows {
			if !r.Changed() || r.OSFamily == "" || r.OSFamily != fam {
				continue
			}
			if r.Permission {
				cp["defaultPermission"] = r.Value
			} else {
				cp["enabled"] = r.Value == "on"
			}
		}
		merged[i] = cp
	}
	return map[string]any{"settings": merged}
}

// build derives every PUT, and the single plan covering them, from the current edits.
func (s *DeviceSettingsScreen) build() (dsWrite, error) {
	var signIn, sync bool
	var syncValue bool
	for _, r := range s.rows {
		if !r.Changed() {
			continue
		}
		if r.OSFamily == "" {
			sync, syncValue = true, r.Value == "on"
		} else {
			signIn = true
		}
	}
	var w dsWrite
	display, before := map[string]any{}, map[string]any{}
	if signIn {
		body := s.signInBody()
		w.parts = append(w.parts, dsPart{name: "sign-in settings", endpoint: devsettings.SignInEndpoint, body: body,
			action: mustAction([]string{"jc", "devices", "settings", "sign-in", "set"}, devsettings.SignInEndpoint, body)})
		display["signIn"] = body
		var orig any
		_ = json.Unmarshal(s.signRaw, &orig)
		if m, ok := orig.(map[string]any); ok {
			before["signIn"] = map[string]any{"settings": m["settings"]}
		}
	}
	if sync {
		body := devsettings.PasswordSyncBody(syncValue)
		w.parts = append(w.parts, dsPart{name: "password sync", endpoint: devsettings.PasswordSyncEndpoint, body: body,
			action: mustAction([]string{"jc", "devices", "settings", "password-sync", "set"}, devsettings.PasswordSyncEndpoint, body)})
		display["passwordSync"] = body
		var orig any
		_ = json.Unmarshal(s.syncRaw, &orig)
		before["passwordSync"] = orig
	}
	if len(w.parts) == 0 {
		return w, errors.New("no changes")
	}
	plan, err := json.Marshal(display)
	if err != nil {
		return w, err
	}
	if w.before, err = json.Marshal(before); err != nil {
		return w, err
	}
	targets := make([]string, len(w.parts))
	for i, p := range w.parts {
		targets[i] = p.endpoint
	}
	w.action = session.NewAction(w.parts[0].action.Argv, targets, plan)
	return w, nil
}

func mustAction(argv []string, endpoint string, body map[string]any) session.Action {
	b, _ := json.Marshal(body)
	return session.NewAction(argv, []string{endpoint}, b)
}

// review checks the whole write against policy, then shows the plan.
func (s *DeviceSettingsScreen) review() tea.Cmd {
	w, err := s.build()
	if err != nil {
		return flashCmd("No changes to save", component.Info)
	}
	for _, p := range w.parts {
		if err := s.session.Check(p.action); err != nil {
			return flashCmd(fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err), component.Warn)
		}
	}
	if err := s.session.Check(w.action); err != nil {
		return flashCmd(fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err), component.Warn)
	}
	plan := session.NewPlan(s.session, w.action, w.before, "device settings")
	labels := []string{"Scope: every device in the organization"}
	for _, c := range s.changed() {
		labels = append(labels, "Change: "+safe(c))
	}
	plan.AlsoShow(labels...)
	s.confirm = component.NewConfirm(s.session, plan, func(a session.Action) { s.approved = &a })
	s.stage = dsStageConfirm
	s.result = nil
	s.sizeConfirm()
	return nil
}

func (s *DeviceSettingsScreen) sizeConfirm() {
	if s.confirm == nil {
		return
	}
	w, h := t58Size(s.width, s.height)
	s.confirm.SetSize(w, max(h-1, 1))
}

// confirmKey feeds a key to the open prompt and acts on its outcome.
func (s *DeviceSettingsScreen) confirmKey(msg tea.KeyMsg) tea.Cmd {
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
		s.stage = dsStageBrowse
		if msg.String() == "y" && !asked {
			s.result = []string{"Write not authorized; review the changes again. Nothing was written."}
		}
	}
	return nil
}

// execute runs a confirmed plan, but only if the screen still says what was
// reviewed: an edit after the plan was shown must not be written unseen.
func (s *DeviceSettingsScreen) execute(a session.Action) tea.Cmd {
	w, err := s.build()
	if err != nil || !sameAction(w.action, a) {
		s.stage = dsStageBrowse
		s.result = []string{"The settings changed after the plan was shown. Nothing was written."}
		return nil
	}
	s.stage = dsStageSaving
	s.result = nil
	sess, signRaw, syncRaw := s.session, s.signRaw, s.syncRaw
	var spent atomic.Bool
	newV2 := newV2ClientForDeviceSettings // this session's gated factory, fixed now
	return tea.Batch(style.SpinTick(s.spinner), func() tea.Msg {
		if !spent.CompareAndSwap(false, true) {
			return dsSavedMsg{err: errors.New("write already submitted")}
		}
		return writeDeviceSettings(sess, w.parts, signRaw, syncRaw, newV2)
	})
}

// writeDeviceSettings makes the PUTs of one confirmed plan. Every PUT is
// authorized before the first is sent and the live values must still match what
// was reviewed, so a refusal or a concurrent change writes nothing; after that a
// failed PUT stops the rest and the result says exactly what was applied.
func writeDeviceSettings(sess *session.Session, parts []dsPart, signRaw, syncRaw []byte, newV2 v2Factory) dsSavedMsg {
	auths := make([]*session.Authorization, len(parts))
	for i, p := range parts {
		a, err := sess.Authorize(p.action)
		if err != nil {
			return dsSavedMsg{err: fmt.Errorf("%s not authorized: %w", p.name, err)}
		}
		auths[i] = a
	}
	client, err := newV2()
	if err != nil {
		return dsSavedMsg{err: err}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	baseline := map[string][]byte{devsettings.SignInEndpoint: signRaw, devsettings.PasswordSyncEndpoint: syncRaw}
	for _, p := range parts {
		live, err := client.Get(ctx, p.endpoint)
		if err != nil {
			return dsSavedMsg{err: fmt.Errorf("re-reading %s before writing: %w", p.name, err)}
		}
		if string(canonicalJSON(live)) != string(baseline[p.endpoint]) {
			return dsSavedMsg{err: fmt.Errorf("%s changed on the server since this screen loaded (press r to reload and review again)", p.name)}
		}
	}

	var results []dsResult
	for i, p := range parts {
		if err := auths[i].Consume(sess, p.action); err != nil {
			results = append(results, dsResult{p.name, "failed", err.Error()})
		} else if _, err := client.Update(ctx, p.endpoint, p.body); err != nil {
			results = append(results, dsResult{p.name, "failed", err.Error()})
		} else {
			results = append(results, verifyDeviceSetting(ctx, client, p))
			continue
		}
		for _, rest := range parts[i+1:] {
			results = append(results, dsResult{rest.name, "not attempted", "an earlier write failed"})
		}
		break
	}
	return dsSavedMsg{results: results}
}

// verifyDeviceSetting re-reads a written setting: a 2xx is not proof it landed.
func verifyDeviceSetting(ctx context.Context, client *api.V2Client, p dsPart) dsResult {
	live, err := client.Get(ctx, p.endpoint)
	if err != nil {
		return dsResult{p.name, "unverified", "written, but the re-read failed: " + err.Error()}
	}
	var got any
	if json.Unmarshal(live, &got) != nil {
		return dsResult{p.name, "unverified", "written, but the re-read was not JSON"}
	}
	gm, _ := got.(map[string]any)
	if p.endpoint == devsettings.PasswordSyncEndpoint {
		if gm != nil && reflect.DeepEqual(gm["enabled"], p.body["enabled"]) {
			return dsResult{p.name, "applied", "verified"}
		}
		return dsResult{p.name, "unverified", "written, but the re-read does not show the new value"}
	}
	var want, have []map[string]any
	for _, e := range p.body["settings"].([]any) {
		want = append(want, e.(map[string]any))
	}
	if gm != nil {
		if arr, ok := gm["settings"].([]any); ok {
			for _, e := range arr {
				if m, ok := e.(map[string]any); ok {
					have = append(have, m)
				}
			}
		}
	}
	for _, w := range want {
		found := false
		for _, h := range have {
			if h["osFamily"] == w["osFamily"] && h["enabled"] == w["enabled"] && h["defaultPermission"] == w["defaultPermission"] {
				found = true
			}
		}
		if !found {
			return dsResult{p.name, "unverified", "written, but the re-read does not show the new values"}
		}
	}
	return dsResult{p.name, "applied", "verified"}
}

func (s *DeviceSettingsScreen) resultLines(msg dsSavedMsg) []string {
	if msg.err != nil {
		return []string{"Nothing was written: " + safe(msg.err.Error())}
	}
	var out []string
	for _, r := range msg.results {
		out = append(out, fmt.Sprintf("%s: %s (%s)", safe(r.Name), r.Status, safe(r.Detail)))
	}
	return out
}

func (s *DeviceSettingsScreen) reload() tea.Cmd {
	s.stage, s.result = dsStageLoading, nil
	s.loadErr = nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *DeviceSettingsScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.sizeConfirm()
		return s, nil

	case spinner.TickMsg:
		if s.stage == dsStageLoading || s.stage == dsStageSaving {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			s.frame++
			return s, cmd
		}
		return s, nil

	case dsLoadedMsg:
		s.stage = dsStageBrowse
		if m.err != nil {
			s.loadErr, s.loaded, s.rows = m.err, false, nil
			return s, nil
		}
		s.loadErr, s.loaded = nil, true
		s.signIn, s.entries, s.signRaw, s.syncRaw = m.signIn, m.entries, m.signRaw, m.syncRaw
		s.buildRows(m.sync)
		s.cursor = clampScroll(s.cursor, len(s.rows))
		return s, nil

	case dsSavedMsg:
		s.result = s.resultLines(m)
		s.stage = dsStageLoading
		failed := m.err != nil
		for _, r := range m.results {
			failed = failed || r.Status != "applied"
		}
		text, sev := "Saved", component.Info
		if failed {
			text, sev = "Save incomplete: see the result", component.Warn
		}
		// The reload does not clear s.result: what was applied stays on screen.
		return s, tea.Batch(style.SpinTick(s.spinner), s.loadCmd(), flashCmd(text, sev))

	case tea.KeyMsg:
		if s.stage == dsStageSaving {
			return s, nil
		}
		if s.confirm != nil {
			return s, s.confirmKey(m)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

func (s *DeviceSettingsScreen) toggleKey() tea.Cmd {
	s.toggleCurrent()
	s.result = nil
	return nil
}

func (s *DeviceSettingsScreen) leave() tea.Cmd {
	if !s.Dirty() {
		return popCmd()
	}
	s.confirm = component.NewSimpleConfirm("Discard unsaved changes?", func() { s.discarded = true })
	s.discarding = true
	s.sizeConfirm()
	return nil
}

func (s *DeviceSettingsScreen) blocked() tea.Cmd {
	if s.orgMismatch() {
		return writeBlockedFlash(s.session, "these settings belong to a different organization than this session")
	}
	return writeBlockedFlash(s.session, "")
}

// Bindings are the keys of the current state; footer, help and dispatch share them.
func (s *DeviceSettingsScreen) Bindings() []binding.Binding {
	back := hid(popCmdFn, nil, "esc")
	switch {
	case s.stage == dsStageSaving:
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
	case s.stage == dsStageLoading:
		return []binding.Binding{back}
	case s.loadErr != nil || !s.loaded:
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.reload, nil), back}
	}
	has := func() bool { return len(s.rows) > 0 }
	edit := func() bool { return s.canWrite() && has() }
	dirty := s.Dirty
	return []binding.Binding{
		adv(groupAct, 100, "ctrl+s", "save", []string{"ctrl+s"}, s.review, func() bool { return s.canWrite() && dirty() }),
		hid(func() tea.Cmd { return flashCmd("No changes to save", component.Info) }, func() bool { return s.canWrite() && !dirty() }, "ctrl+s"),
		hid(s.blocked, func() bool { return !s.canWrite() }, "ctrl+s", " ", "enter"),
		adv(groupAct, 95, "space", "toggle", []string{" ", "enter"}, s.toggleKey, edit),
		adv(groupNav, 90, "j", "down", []string{"j", "down"}, func() tea.Cmd { s.move(1); return nil }, func() bool { return has() && s.cursor < len(s.rows)-1 }),
		adv(groupNav, 89, "k", "up", []string{"k", "up"}, func() tea.Cmd { s.move(-1); return nil }, func() bool { return s.cursor > 0 }),
		adv(groupAct, 50, "r", "reload", []string{"r"}, s.reload, func() bool { return !dirty() }),
		hid(teach("Save or discard your changes (esc) before reloading"), dirty, "r"),
		hid(s.leave, nil, "esc"),
	}
}

func (s *DeviceSettingsScreen) move(d int) {
	s.cursor = max(0, min(s.cursor+d, len(s.rows)-1))
}

// toggleCurrent flips a boolean row or cycles a permission row.
func (s *DeviceSettingsScreen) toggleCurrent() {
	if s.cursor >= len(s.rows) {
		return
	}
	r := &s.rows[s.cursor]
	if r.Permission {
		if r.Value == "ADMIN" {
			r.Value = "STANDARD"
		} else {
			r.Value = "ADMIN"
		}
		return
	}
	if r.Value == "on" {
		r.Value = "off"
	} else {
		r.Value = "on"
	}
}

func (s *DeviceSettingsScreen) View() string {
	w, h := t58Size(s.width, s.height)
	if s.confirm != nil {
		return style.Subtitle.Render(cellTrunc(s.Title(), w)) + "\n" + s.confirm.View()
	}
	switch {
	case s.stage == dsStageLoading:
		return t58Loading(w, h, "organization device settings", s.frame)
	case s.stage == dsStageSaving:
		return component.Loading{Width: w, Height: h, Noun: "organization device settings (saving)", Frame: s.frame}.View()
	case s.loadErr != nil:
		var out []string
		for _, l := range s.result { // a failed reload must not hide what the save did
			out = append(out, cellTrunc(l, w))
		}
		p := component.ErrorPanel{Width: w, Height: max(h-len(out), 1), Err: s.loadErr, Actions: []key.Binding{t58Retry()}}
		if s.session != nil {
			hs := s.session.Hosts()
			p.Host, p.Region = hs.V2, hs.Region
		}
		return strings.Join(append(out, p.View()), "\n")
	}

	head := []string{style.Subtitle.Render(cellTrunc("Organization-wide device defaults, not per-device configuration", w))}
	switch {
	case s.orgMismatch():
		head = append(head, style.Error.Render(cellTrunc("These settings belong to organization "+safe(s.signIn.OrganizationObjectID)+", not this session's organization: read-only.", w)))
	case !writable(s.session):
		head = append(head, style.Hint.Render(cellTrunc("Read-only: you can browse these settings but not change them.", w)))
	}
	for _, l := range s.result {
		head = append(head, cellTrunc(l, w))
	}

	var lines []string
	focus, last := 0, ""
	for i, r := range s.rows {
		if r.Group != last {
			lines = append(lines, style.SectionHeader.Render(safe(r.Group)))
			last = r.Group
		}
		marker := ""
		if r.Changed() {
			marker = style.Error.Render(" *")
		}
		line := padTo(safe(r.Label), min(44, max(w-12, 10))) + " " + safe(r.Value) + marker
		if i == s.cursor {
			lines = append(lines, style.SelectedRow.Render(cellTrunc("> "+line, w)))
			focus = len(lines) - 1
		} else {
			lines = append(lines, cellTrunc("  "+line, w))
		}
	}
	// A section heading may span rows; measure what is drawn.
	var phys []string
	physFocus := 0
	for i, l := range lines {
		if i == focus {
			physFocus = len(phys)
		}
		phys = append(phys, strings.Split(l, "\n")...)
	}
	budget := max(h-len(head), 1)
	return strings.Join(append(head, windowLines(phys, physFocus, budget)...), "\n")
}
