package screen

import (
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

func t58Device1(t *testing.T, dev *t58Device, sess *session.Session, w, h int) (*uxDriver, *DeviceSettingsScreen, *uxEnv) {
	t.Helper()
	e := newUXEnv(t)
	t58DeviceRoutes(e, dev)
	s := NewDeviceSettingsScreen()
	return t58Mount(e, s, w, h, sess), s, e
}

func t58Password(t *testing.T, o *t58Org, sess *session.Session, w, h int) (*uxDriver, *PasswordPolicyScreen, *uxEnv) {
	t.Helper()
	e := newUXEnv(t)
	t58OrgRoutes(e, o)
	s := NewPasswordPolicyScreen()
	return t58Mount(e, s, w, h, sess), s, e
}

// One plan covers every PUT: both endpoints are named before anything is sent,
// both are written once it is confirmed, the result says so, and unknown fields
// of the sign-in entries survive.
func TestT58DeviceSettingsOnePlanCoversAllPuts(t *testing.T) {
	dev := &t58Device{}
	d, s, _ := t58Device1(t, dev, t58Sess("org-1"), 80, 24)
	d.Key(" ")                            // WINDOWS enabled
	d.Key("down", "down", "down", "down") // password sync row
	d.Key(" ")
	d.Key("ctrl+s")
	v := d.View()
	for _, want := range []string{"signinwithjumpcloud", "defaultpasswordsync", "every device in the organization"} {
		if !strings.Contains(v, want) {
			t.Errorf("plan lacks %q:\n%s", want, v)
		}
	}
	if dev.n() != 0 {
		t.Fatal("nothing may be written before the confirmation")
	}
	d.Key("y")
	d.Settle()
	if dev.n() != 2 {
		t.Fatalf("PUTs = %d, want 2: %v", dev.n(), dev.paths)
	}
	if got := string(dev.bodies[0]); !strings.Contains(got, `"futureFlag":"keep-me"`) {
		t.Errorf("an unknown sign-in field was dropped: %s", got)
	}
	res := strings.Join(s.result, "\n")
	for _, want := range []string{"sign-in settings: applied (verified)", "password sync: applied (verified)"} {
		if !strings.Contains(res, want) {
			t.Errorf("result lacks %q: %q", want, res)
		}
	}
	if s.Dirty() {
		t.Error("saved settings must reload clean")
	}
	t58Fits(t, d)
}

// A failed second PUT is reported as such, and says what the first did.
func TestT58DeviceSettingsPartialFailureIsReported(t *testing.T) {
	dev := &t58Device{failSync: true}
	d, s, _ := t58Device1(t, dev, t58Sess("org-1"), 80, 24)
	d.Key(" ", "down", "down", "down", "down", " ", "ctrl+s", "y")
	d.Settle()
	res := strings.Join(s.result, "\n")
	if !strings.Contains(res, "sign-in settings: applied") || !strings.Contains(res, "password sync: failed") {
		t.Fatalf("the result must name what was applied and what failed: %q", res)
	}
	if !strings.Contains(d.View(), "password sync: failed") {
		t.Errorf("the result must be on screen:\n%s", d.View())
	}
}

// A later write the policy refuses means the plan is never offered: no PUT is
// sent for the earlier one either.
func TestT58DeviceSettingsRefusedLaterPutWritesNothing(t *testing.T) {
	dev := &t58Device{}
	refuse := false
	sess := session.New(session.Options{Profile: "ops", OrgID: "org-1", Lookup: func(p string) (string, bool) {
		if refuse && strings.Contains(p, "password-sync") {
			return "", false
		}
		return "mutating", true
	}})
	d, s, _ := t58Device1(t, dev, sess, 80, 24)
	d.Key(" ", "down", "down", "down", "down", " ")
	refuse = true
	d.Key("ctrl+s")
	if s.Confirming() || dev.n() != 0 {
		t.Fatalf("a plan with a refused PUT must not be offered (confirming=%v writes=%d)", s.Confirming(), dev.n())
	}
	// Refused only after the review: the authorizations are taken before the first PUT.
	refuse = false
	d.Key("ctrl+s")
	if !s.Confirming() {
		t.Fatalf("plan expected:\n%s", d.View())
	}
	refuse = true
	d.Key("y")
	d.Settle()
	if dev.n() != 0 {
		t.Fatalf("a refused PUT must stop every PUT, wrote %d", dev.n())
	}
	if !strings.Contains(strings.Join(s.result, " "), "Nothing was written") {
		t.Errorf("result = %v", s.result)
	}
}

// What was reviewed is what is written: a concurrent change aborts the save.
func TestT58DeviceSettingsConcurrentChangeAborts(t *testing.T) {
	dev := &t58Device{}
	d, s, _ := t58Device1(t, dev, t58Sess("org-1"), 80, 24)
	d.Key(" ", "ctrl+s")
	dev.signIn = strings.Replace(t58SignIn, `"MACOS","enabled":true,"defaultPermission":"STANDARD"`, `"MACOS","enabled":true,"defaultPermission":"ADMIN"`, 1)
	d.Key("y")
	d.Settle()
	if dev.n() != 0 || !strings.Contains(strings.Join(s.result, " "), "changed on the server") {
		t.Fatalf("writes=%d result=%v", dev.n(), s.result)
	}
}

// Settings read for another organization than the session's are never written.
func TestT58DeviceSettingsOtherOrgIsReadOnly(t *testing.T) {
	dev := &t58Device{}
	d, _, _ := t58Device1(t, dev, t58Sess("some-other-org"), 80, 24)
	if v := d.View(); !strings.Contains(v, "not this session's organization") {
		t.Fatalf("the mismatch must be named:\n%s", v)
	}
	d.Key(" ", "ctrl+s", "enter")
	d.Settle()
	if dev.n() != 0 {
		t.Fatal("wrote to another organization")
	}
	if strings.Contains(hints(NewDeviceSettingsScreen().Bindings()), "ctrl+s") {
		t.Error("nothing to advertise before load")
	}
}

// read_only: local navigation works, every write key explains itself, no PUT.
func TestT58DeviceSettingsReadOnlyBrowses(t *testing.T) {
	dev := &t58Device{}
	d, s, e := t58Device1(t, dev, t26Session("read_only"), 80, 24)
	before := s.cursor
	d.Key("j")
	if s.cursor != before+1 {
		t.Fatalf("j should move in a read-only session (%d -> %d)", before, s.cursor)
	}
	h := hints(s.Bindings())
	if strings.Contains(h, "ctrl+s") || strings.Contains(h, "toggle") || !strings.Contains(h, "j:down") {
		t.Errorf("read-only hints = %q", h)
	}
	if !strings.Contains(d.View(), "Read-only") {
		t.Errorf("a read-only profile must be told:\n%s", d.View())
	}
	n := e.Log.Len()
	d.Key(" ", "enter", "ctrl+s")
	d.Settle()
	if !strings.Contains(d.View(), "Write blocked") || s.Dirty() || dev.n() != 0 {
		t.Fatalf("write keys must be refused (dirty=%v, writes=%d):\n%s", s.Dirty(), dev.n(), d.View())
	}
	_ = n
}

// Leaving with unsaved edits asks first; the shell's q, H and ctrl+o refuse.
func TestT58DeviceSettingsLeaveGuard(t *testing.T) {
	dev := &t58Device{}
	d, s, _ := t58Device1(t, dev, t58Sess("org-1"), 80, 24)
	d.Key(" ")
	if !s.Dirty() {
		t.Fatal("a toggle is an unsaved edit")
	}
	d.Key("H", "ctrl+o")
	d.Settle()
	if d.Quit() || !strings.Contains(d.View(), "Device Settings") {
		t.Fatalf("the shell left a dirty editor:\n%s", d.View())
	}
	d.Key("esc")
	if !s.Confirming() || !strings.Contains(d.View(), "Discard unsaved changes?") {
		t.Fatalf("esc must ask first:\n%s", d.View())
	}
	d.Key("n")
	if s.Confirming() || !s.Dirty() {
		t.Fatal("n keeps editing")
	}
	d.Key("esc", "y")
	d.Settle()
	if strings.Contains(d.View(), "Organization-wide device defaults") {
		t.Fatalf("discard should leave:\n%s", d.View())
	}
}

// A write in flight cannot be dropped by leaving.
func TestT58DeviceSettingsBusyBlocksLeaving(t *testing.T) {
	dev := &t58Device{}
	d, s, _ := t58Device1(t, dev, t58Sess("org-1"), 80, 24)
	d.Key(" ", "ctrl+s", "y")
	if !s.Busy() {
		t.Fatal("saving is busy")
	}
	d.Key("q", "esc")
	if d.Quit() {
		t.Fatal("q quit during a write")
	}
	d.Settle()
	if dev.n() != 1 || s.Busy() {
		t.Fatalf("writes=%d busy=%v", dev.n(), s.Busy())
	}
}

// ---- password policy -------------------------------------------------------

func TestT58PasswordPolicyEditorSubmitAndCancel(t *testing.T) {
	o := &t58Org{}
	d, s, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
	d.Key("down") // minLength
	d.Key("enter")
	if !s.TextInputActive() {
		t.Fatalf("enter on a number opens the editor:\n%s", d.View())
	}
	d.Key("backspace")
	d.Type("12")
	d.Key("enter")
	if s.TextInputActive() || s.policy["minLength"] != float64(12) || !s.Dirty() {
		t.Fatalf("submit failed: %v active=%v", s.policy["minLength"], s.TextInputActive())
	}
	// cancel leaves the value alone
	d.Key("enter", "backspace")
	d.Type("99")
	d.Key("esc")
	if s.TextInputActive() || s.policy["minLength"] != float64(12) {
		t.Fatalf("cancel changed the value: %v", s.policy["minLength"])
	}
	// shell keys are text in the editor
	d.Key("enter")
	d.Type("q?H")
	if d.Quit() || strings.Contains(d.View(), "Keyboard Shortcuts") || !s.TextInputActive() {
		t.Fatalf("shell keys leaked out of the editor:\n%s", d.View())
	}
	d.Key("enter")
	if !strings.Contains(s.err+d.View(), "not a whole number") || s.policy["minLength"] != float64(12) {
		t.Fatalf("a bad number must be named and not applied: %q", s.err)
	}
}

// space is only advertised where it works: a number row offers enter, a switch space.
func TestT58PasswordPolicyHintsFollowTheRow(t *testing.T) {
	o := &t58Org{}
	d, s, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
	if h := hints(s.Bindings()); !strings.Contains(h, "space:toggle") || strings.Contains(h, "enter:edit") {
		t.Errorf("on a switch: %q", h)
	}
	d.Key("down")
	if h := hints(s.Bindings()); strings.Contains(h, "space:toggle") || !strings.Contains(h, "enter:edit") {
		t.Errorf("on a number: %q", h)
	}
	before := d.View()
	d.Key("space")
	if d.View() != before || s.Dirty() {
		t.Error("space on a number must do nothing and must not be advertised")
	}
}

func TestT58PasswordPolicyPlanConfirmCancelAndVerifiedSave(t *testing.T) {
	o := &t58Org{}
	d, s, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
	d.Key(" ", "ctrl+s")
	v := d.View()
	for _, want := range []string{"Change: Enforce minimum length: true " + style.Glyphs().Arrow + " false", "Acme", "org-1"} {
		if !strings.Contains(v, want) {
			t.Errorf("plan lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "PLANTED-SECRET-VALUE") {
		t.Errorf("a secret reached the plan:\n%s", v)
	}
	d.Key("esc") // cancel
	d.Settle()
	if o.n() != 0 || s.Confirming() || !s.Dirty() {
		t.Fatalf("cancel must keep the edit and write nothing (writes=%d)", o.n())
	}
	d.Key("ctrl+s", "Y") // capital Y never confirms
	d.Settle()
	if o.n() != 0 {
		t.Fatal("Y confirmed a write")
	}
	d.Key("y")
	d.Settle()
	if o.n() != 1 {
		t.Fatalf("PUTs = %d", o.n())
	}
	body := t58Body(t, o.bodies[0])["settings"].(map[string]any)
	if _, ok := body["newSystemUserStateDefaults"]; !ok || body["legacyBlob"] != "PLANTED-SECRET-VALUE" {
		t.Errorf("a sibling setting was dropped: %v", body)
	}
	pp := body["passwordPolicy"].(map[string]any)
	if pp["enableMinLength"] != false || pp["futureKnob"] != float64(5) || pp["effectiveDate"] != "2023-05-03T09:23:50.046Z" {
		t.Errorf("policy not preserved: %v", pp)
	}
	if !strings.Contains(strings.Join(s.result, " "), "Saved and verified") || strings.Contains(d.View(), "PLANTED") {
		t.Errorf("result=%v\n%s", s.result, d.View())
	}
}

// An MSP credential sees several organizations: the session's is edited, and
// with none named nothing is, never the first in the list.
func TestT58PasswordPolicyOrgScope(t *testing.T) {
	two := `{"totalCount":2,"results":[{"id":"org-1","displayName":"Acme"},{"id":"org-2","displayName":"Beta"}]}`
	orgs := map[string]string{
		"org-1": t58OrgSettings,
		"org-2": strings.Replace(t58OrgSettings, `"id":"org-1","displayName":"Acme"`, `"id":"org-2","displayName":"Beta"`, 1),
	}
	o := &t58Org{list: two, orgs: orgs}
	d, s, _ := t58Password(t, o, t58Sess(""), 80, 24)
	if !strings.Contains(d.View(), "2 organizations are visible") || s.canWrite() || len(o.reads) != 0 {
		t.Fatalf("an ambiguous organization must be refused, not guessed (reads=%v):\n%s", o.reads, d.View())
	}
	d.Key(" ", "ctrl+s")
	if o.n() != 0 {
		t.Fatal("wrote without an organization")
	}

	o = &t58Org{list: two, orgs: orgs}
	d, s, _ = t58Password(t, o, t58Sess("org-2"), 80, 24)
	if s.orgID != "org-2" || !strings.Contains(d.View(), "Beta") {
		t.Fatalf("the session's organization must be loaded:\n%s", d.View())
	}
	d.Key(" ", "ctrl+s", "y")
	d.Settle()
	if o.n() != 1 || o.paths[0] != "/api/organizations/org-2" {
		t.Fatalf("wrote %v", o.paths)
	}
	for _, r := range o.reads {
		if r == "org-1" {
			t.Fatal("read the first organization of the list")
		}
	}

	_, s, _ = t58Password(t, &t58Org{list: two, orgs: orgs}, t58Sess("org-9"), 80, 24)
	if s.loadErr == nil || !strings.Contains(s.loadErr.Error(), "org-9") {
		t.Fatalf("a session organization that is not visible must be named: %v", s.loadErr)
	}
}

func TestT58PasswordPolicyConcurrentChangeAborts(t *testing.T) {
	o := &t58Org{}
	d, s, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
	d.Key(" ", "ctrl+s")
	o.orgs["org-1"] = strings.Replace(t58OrgSettings, `"maxLoginAttempts":6`, `"maxLoginAttempts":3`, 1)
	d.Key("y")
	d.Settle()
	if o.n() != 0 || !strings.Contains(strings.Join(s.result, " "), "changed on the server") {
		t.Fatalf("writes=%d result=%v", o.n(), s.result)
	}
}

func TestT58PasswordPolicyReadOnlyBrowses(t *testing.T) {
	o := &t58Org{groups: uxJSON(`{"results":[{"objectId":"pp-1","name":"Everyone","precedence":1,"default":true,"groupCount":2}]}`)}
	d, s, _ := t58Password(t, o, t26Session("read_only"), 80, 24)
	d.Key("down")
	if s.cursor != 1 {
		t.Fatalf("j/down must move: %d", s.cursor)
	}
	h := hints(s.Bindings())
	if strings.Contains(h, "ctrl+s") || strings.Contains(h, "toggle") || strings.Contains(h, "edit") || !strings.Contains(h, "g:group policies") {
		t.Errorf("read-only hints = %q", h)
	}
	d.Key(" ", "enter", "ctrl+s")
	d.Settle()
	if !strings.Contains(d.View(), "Write blocked") || s.Dirty() || o.n() != 0 || s.TextInputActive() {
		t.Fatalf("a read-only profile changed something:\n%s", d.View())
	}
	d.Key("g")
	d.Settle()
	if strings.Contains(d.View(), "Organization password policy") {
		t.Errorf("g should open the group-bound list:\n%s", d.View())
	}
}

func TestT58PasswordPolicyGroupHalfStatesAreNamed(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusNotFound:  "not configured (HTTP 404)",
		http.StatusForbidden: "Permission denied (HTTP 403)",
	} {
		o := &t58Org{groups: uxStatus(status, `{"message":"x"}`)}
		d, s, _ := t58Password(t, o, t58Sess("org-1"), 100, 40)
		if !s.loaded || !strings.Contains(d.View(), want) {
			t.Errorf("%d: want %q:\n%s", status, want, d.View())
		}
	}
}

func TestT58PasswordPolicyLeaveGuardAndErrorState(t *testing.T) {
	o := &t58Org{}
	d, s, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
	d.Key(" ", "H", "ctrl+o")
	d.Settle()
	if d.Quit() || !s.Dirty() || !strings.Contains(d.View(), "Organization password policy") {
		t.Fatalf("left a dirty editor:\n%s", d.View())
	}

	// an org read that fails is an error with a retry, not an empty editor
	e := newUXEnv(t)
	e.Net.On("GET", "/api/organizations", uxStatus(http.StatusForbidden, `{"message":"no"}`))
	d = t58Mount(e, NewPasswordPolicyScreen(), 80, 24, t58Sess("org-1"))
	if v := d.View(); !strings.Contains(v, "Permission denied (HTTP 403)") || !strings.Contains(v, "retry") {
		t.Fatalf("%s", v)
	}
}

// Both editors are bindings-driven and report unsaved work.
func TestT58SettingsScreensDeclareTheirContracts(t *testing.T) {
	var _ tui.BindingProvider = (*DeviceSettingsScreen)(nil)
	var _ tui.BindingProvider = (*PasswordPolicyScreen)(nil)
	var _ tui.DirtyScreen = (*DeviceSettingsScreen)(nil)
	var _ tui.DirtyScreen = (*PasswordPolicyScreen)(nil)
	var _ tui.BusyScreen = (*DeviceSettingsScreen)(nil)
	var _ tui.BusyScreen = (*PasswordPolicyScreen)(nil)
	var _ tui.ConfirmingScreen = (*DeviceSettingsScreen)(nil)
	var _ tui.ConfirmingScreen = (*PasswordPolicyScreen)(nil)
}
