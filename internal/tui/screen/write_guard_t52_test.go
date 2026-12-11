package screen

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// The write-guard matrix drives the create forms. These rows add the edit
// (PUT) sinks of both Windows forms and run them through the same misuse
// scenarios against the HTTP spy: a PUT must happen once, only after a plan
// and an explicit y, and never twice.
func guardWindowsEditRig(t *testing.T, kind string) *guardRig {
	spy := newGuardSpy(t)
	if kind == "oma" {
		s := NewWindowsMDMOMAURIFormScreenForEdit(decodedOMAURIPolicy(), nil)
		s.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
		r := screenRig(s, spy, 1, s.SetSession)
		guardRigModels[r] = s
		r.arm = func() { s.rows[0].text.SetValue("1") }
		r.plan = func() { s.submit() }
		r.edit = func() { s.rows[0].text.SetValue("2") }
		r.cancel = func() { guardFire(s, "esc") }
		r.confirm = func() tea.Cmd { return guardFire(s, "y") }
		return r
	}
	s := NewWindowsMDMRegistryFormScreenForEdit(windows_mdm.DecodedPolicy{PolicyID: "pol-reg", PolicyName: "Reg", Kind: windows_mdm.PolicyKindRegistry,
		Keys: []windows_mdm.RegistryKey{{Location: `SOFTWARE\Policies\X`, ValueName: "V", RegType: "DWORD", Data: "1"}}})
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	r := screenRig(s, spy, 1, s.SetSession)
	guardRigModels[r] = s
	r.arm = func() { s.rows[0].data.SetValue("2") }
	r.plan = func() { s.submit() }
	r.edit = func() { s.rows[0].data.SetValue("3") }
	r.cancel = func() { guardFire(s, "esc") }
	r.confirm = func() tea.Cmd { return guardFire(s, "y") }
	return r
}

func TestT52WriteGuardEditSinks(t *testing.T) {
	readOnly := session.New(session.Options{Profile: "reader", Role: "read_only", Lookup: func(string) (string, bool) { return "mutating", true }})
	for _, kind := range []string{"oma", "registry"} {
		run := func(name string, sess *session.Session, want int, do func(r *guardRig)) {
			t.Run(kind+"/"+name, func(t *testing.T) {
				r := guardWindowsEditRig(t, kind)
				r.setSession(sess)
				do(r)
				if got := r.writes(); got != want {
					t.Fatalf("PUTs = %d, want %d", got, want)
				}
			})
		}
		exec := func(r *guardRig) { r.run(r.confirm()) }
		run("no session", nil, 0, func(r *guardRig) { r.arm(); r.plan(); exec(r) })
		run("read only", readOnly, 0, func(r *guardRig) { r.arm(); r.plan(); exec(r) })
		run("plan only", mdmTestSession(), 0, func(r *guardRig) { r.arm(); r.plan() })
		run("no change, no plan", mdmTestSession(), 0, func(r *guardRig) { r.plan(); exec(r) })
		run("edit after plan", mdmTestSession(), 0, func(r *guardRig) { r.arm(); r.plan(); r.edit(); exec(r) })
		run("cancel", mdmTestSession(), 0, func(r *guardRig) { r.arm(); r.plan(); r.cancel(); exec(r) })
		run("confirm without plan", mdmTestSession(), 0, func(r *guardRig) { r.arm(); exec(r) })
		run("arbitrary keys", mdmTestSession(), 0, func(r *guardRig) { r.arm(); r.keys(); r.plan(); r.keys() })
		run("capital Y is not y", mdmTestSession(), 0, func(r *guardRig) { r.arm(); r.plan(); r.run(guardFire(guardRigScreen(r), "Y")) })
		run("confirmed", mdmTestSession(), 1, func(r *guardRig) { r.arm(); r.plan(); exec(r) })
		run("replay", mdmTestSession(), 1, func(r *guardRig) {
			r.arm()
			r.plan()
			c := r.confirm()
			r.run(c)
			r.run(c)
			r.run(r.confirm())
		})
	}
}

// guardRigScreen recovers the screen a rig drives from its confirm closure's owner:
// the rigs above all drive a Model through screenRig, so keep one in a side table.
var guardRigModels = map[*guardRig]tea.Model{}

func guardRigScreen(r *guardRig) tea.Model { return guardRigModels[r] }

// ---- the discard question and a failed write keep the same draft --------------

func TestT52RegistryDiscardAndFailedWrite(t *testing.T) {
	e := newUXEnv(t)
	e.Net.On("POST", "/api/v2/policies", uxStatus(500, `{"message":"boom \u001b]0;pwn\u0007"}`)) // first route wins
	t52Routes(e)
	s := NewWindowsMDMRegistryFormScreen()
	s.SetSession(mdmTestSession())
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	if !t52Popped(t52Key(s, "esc")) {
		t.Fatal("an untouched form leaves without asking")
	}
	t52Type(s, "Name")
	if !s.Dirty() {
		t.Fatal("typed work is dirty")
	}
	t52Key(s, "esc")
	if !s.Confirming() || !strings.Contains(s.View(), "Discard") {
		t.Fatalf("esc on typed work must ask:\n%s", s.View())
	}
	if t52Popped(t52Key(s, "n")) || s.Confirming() || s.nameInput.Value() != "Name" {
		t.Fatal("n keeps the form and the typed name")
	}
	t52Key(s, "esc")
	if !t52Popped(t52Key(s, "y")) {
		t.Fatal("y discards")
	}

	// A failed write returns to the same form, values intact, ready to resubmit.
	s = NewWindowsMDMRegistryFormScreen()
	s.SetSession(mdmTestSession())
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	s.nameInput.SetValue("Keep me")
	s.rows[0].location.SetValue(`SOFTWARE\Policies\X`)
	s.rows[0].name.SetValue("V")
	s.rows[0].data.SetValue("1")
	s.submit()
	t52Key(s, "y")
	if s.stage != mdmFormStageFailed || s.Busy() {
		t.Fatalf("a 500 must end in the failed stage: stage=%d busy=%v", s.stage, s.Busy())
	}
	if v := s.View(); strings.Contains(v, "\x1b]") || !strings.Contains(v, "Failed") {
		t.Fatalf("failure view: %q", v)
	}
	t52Key(s, "enter")
	if s.stage != mdmFormStageEdit || s.nameInput.Value() != "Keep me" || s.rows[0].data.Value() != "1" {
		t.Fatalf("back to the form lost the draft: stage=%d name=%q", s.stage, s.nameInput.Value())
	}
}
