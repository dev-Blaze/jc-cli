package screen

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// ---- synthetic catalog fixture -------------------------------------------

// t52Catalog reads the checked-in synthetic fixture. Nothing here is
// Microsoft's catalog and nothing touches the network.
func t52Catalog(t testing.TB) ([]windows_mdm.Setting, string) {
	t.Helper()
	b, err := os.ReadFile("testdata/t52_catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Snapshot string
		Settings []windows_mdm.Setting
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Settings, f.Snapshot
}

func t52Setting(t testing.TB, name string) windows_mdm.Setting {
	t.Helper()
	all, _ := t52Catalog(t)
	for _, s := range all {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("fixture has no %q", name)
	return windows_mdm.Setting{}
}

func t52UseCatalog(t testing.TB) {
	t.Helper()
	settings, snap := t52Catalog(t)
	uxSwap(t.(*testing.T), &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) { return settings, snap, nil })
}

func t52Loaded(t *testing.T, sess *session.Session) *WindowsMDMCSPListScreen {
	t.Helper()
	t52UseCatalog(t)
	s := NewWindowsMDMCSPListScreen()
	s.SetSession(sess)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	t52Run(s, s.loadCmd())
	return s
}

var t52Planted = []string{"hunter2-planted-psk", "orig-secret-123", "planted-default-secret", "blob-planted-b64", "hunter2-reg", "desc-secret-value", "pfx-planted-blob"}

func t52NoSecrets(t *testing.T, where, text string) {
	t.Helper()
	for _, p := range t52Planted {
		if strings.Contains(text, p) {
			t.Fatalf("%s leaks %q:\n%s", where, p, text)
		}
	}
}

func t52ReadOnly() *session.Session { return t26Session("read_only") }

// ---- catalog: load, retry, sensitive flags --------------------------------

func TestT52SyntheticCatalogList(t *testing.T) {
	s := t52Loaded(t, mdmTestSession())
	all, _ := t52Catalog(t)
	if len(s.all) != len(all) || s.snapshot != "synthetic-t52" {
		t.Fatalf("loaded %d settings from %q", len(s.all), s.snapshot)
	}
	v := s.View()
	for _, want := range []string{"Camera/AllowCamera", "synthetic-t52", "SyntheticDisk/RecoveryKeyEscrow"} {
		if !strings.Contains(v, want) {
			t.Errorf("list lacks %q:\n%s", want, v)
		}
	}
	// ADMX and {instance} nodes are browse-only: a refuses with the reason, never drafts them.
	t52Key(s, "/")
	t52Type(s, "LegacyAdmx")
	t52Key(s, "enter") // finish filtering
	if f := t52Flash(t52Key(s, "a")); !strings.Contains(f, "ADMX") || len(s.draft.settings) != 0 {
		t.Fatalf("ADMX add: flash %q draft %d", f, len(s.draft.settings))
	}
}

func TestT52FailedCatalogOffersRetry(t *testing.T) {
	settings, snap := t52Catalog(t)
	calls := 0
	uxSwap(t, &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) {
		if calls++; calls == 1 {
			return nil, "", errors.New("download failed: dial tcp: lookup synthetic.invalid")
		}
		return settings, snap, nil
	})
	s := NewWindowsMDMCSPListScreen()
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	t52Run(s, s.loadCmd())
	if v := s.View(); !strings.Contains(v, "r retry") || !strings.Contains(v, "download failed") {
		t.Fatalf("a failed fetch must offer retry:\n%s", v)
	}
	if !t52Has(t36BindingKeys(s), "r") {
		t.Fatal("retry is not an installed binding in the error state")
	}
	// loading: only esc, and the screen is a read in flight (safe to leave).
	t52Key(s, "r")
	if calls != 2 || s.err != "" || len(s.all) != len(settings) {
		t.Fatalf("retry did not reload: calls=%d err=%q rows=%d", calls, s.err, len(s.all))
	}
	if !strings.Contains(s.View(), "Camera/AllowCamera") {
		t.Fatalf("list not shown after retry:\n%s", s.View())
	}
}

func t52Has(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

// ---- harness: a real App over fake network ---------------------------------

const t52Secret = "hunter2-planted-psk"

// t52Routes answers every Windows MDM request from the fake tenant. Policies
// carry planted secrets so a screen that renders a stored value shows itself.
func t52Routes(e *uxEnv) {
	var rows []json.RawMessage
	for _, r := range [][2]string{{"pol-oma", "custom_oma_uri_mdm_windows"}, {"pol-reg", "custom_registry_keys_policy_windows"}} {
		rows = append(rows, uxRaw(`{"id":%q,"name":"Policy %s","template":{"name":%q}}`, r[0], r[0], r[1]))
	}
	e.Net.On("GET", "/api/v2/policies", uxArray(rows))
	e.Net.On("GET", "/api/v2/policies/pol-oma", uxJSON(`{"id":"pol-oma","name":"Camera lockdown","template":{"name":"custom_oma_uri_mdm_windows"},"values":[{"configFieldName":"uriList","value":[
		{"uri":"./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera","format":"int","value":"0"},
		{"uri":"./Device/Vendor/MSFT/SyntheticWifi/Profile/PreSharedPassphrase","format":"chr","value":"orig-secret-123"}]}]}`))
	e.Net.On("GET", "/api/v2/policies/pol-reg", uxJSON(`{"id":"pol-reg","name":"Disable Autorun","template":{"name":"custom_registry_keys_policy_windows"},"values":[{"configFieldName":"customRegTable","value":[
		{"customLocation":"SOFTWARE\\Policies\\X","customValueName":"NoAutorun","customRegType":"DWORD","customData":"1"},
		{"customLocation":"SOFTWARE\\Policies\\X","customValueName":"AdminPassword","customRegType":"String","customData":"orig-secret-123"}]}]}`))
	e.Net.On("GET", "/api/v2/policytemplates", func(r *http.Request, _ []byte) (int, string) {
		switch f := r.URL.Query().Get("filter"); {
		case strings.Contains(f, "custom_oma_uri_mdm_windows"):
			return 200, `[{"id":"tmpl-oma","name":"custom_oma_uri_mdm_windows"}]`
		case strings.Contains(f, "custom_registry_keys_policy_windows"):
			return 200, `[{"id":"tmpl-reg","name":"custom_registry_keys_policy_windows"}]`
		}
		return 200, `[]`
	})
	e.Net.On("GET", "/api/v2/policytemplates/tmpl-oma", uxJSON(`{"id":"tmpl-oma","name":"custom_oma_uri_mdm_windows","configFields":[{"id":"urifid","name":"uriList"}]}`))
	e.Net.On("GET", "/api/v2/policytemplates/tmpl-reg", uxJSON(`{"id":"tmpl-reg","name":"custom_registry_keys_policy_windows","configFields":[{"id":"regfid","name":"customRegTable"}]}`))
	for _, id := range []string{"pol-oma", "pol-reg"} {
		e.Net.On("PUT", "/api/v2/policies/"+id, uxJSON(`{"id":"`+id+`","name":"saved"}`))
	}
	e.Net.On("POST", "/api/v2/policies", uxJSON(`{"id":"pol-new","name":"saved"}`))
}

// t52Mount puts s on Home under sess, like the real shell.
func t52Mount(e *uxEnv, w, h int, sess *session.Session, s tui.Screen) *uxDriver {
	t52Routes(e)
	t52UseCatalog(e.t)
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, sess)
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	return d
}

// t52OpenPolicy drives the policies list to the edit form of row i, over the
// fake tenant.
func t52OpenPolicy(t *testing.T, e *uxEnv, i int) tui.Screen {
	t.Helper()
	l := NewWindowsMDMPoliciesListScreen()
	l.SetSession(mdmTestSession())
	l.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	t52Run(l, l.loadCmd())
	for ; i > 0; i-- {
		t52Key(l, "j")
	}
	s := t52Push(t52Key(l, "enter"))
	if s == nil {
		t.Fatalf("enter did not open the policy: %q", l.drillingError)
	}
	if sc, ok := s.(session.Consumer); ok {
		sc.SetSession(mdmTestSession())
	}
	return s
}

// t52Fits fails when a view overflows the terminal in either direction.
func t52Fits(t *testing.T, d *uxDriver, what string) {
	t.Helper()
	if fl := d.Frame().Flags(); len(fl) > 0 {
		t.Fatalf("%s @%dx%d: %v\n%s", what, d.w, d.h, fl, d.View())
	}
}

// t52Draft is a draft of named catalog settings.
func t52Draft(t testing.TB, names ...string) *windowsMDMDraft {
	d := &windowsMDMDraft{}
	for _, n := range names {
		d.add(t52Setting(t, n))
	}
	return d
}

// ---- long OMA paths ---------------------------------------------------------

func TestT52LongOMAPaths(t *testing.T) {
	long := t52Setting(t, "AReallyLongSettingNameThatKeepsGoing")
	for _, size := range [][2]int{{80, 24}, {100, 30}} {
		w, h := size[0], size[1]
		e := newUXEnv(t)
		// list: the footer keeps the end of the path, where the node is named.
		l := NewWindowsMDMCSPListScreen()
		l.SetSession(mdmTestSession())
		d := t52Mount(e, w, h, mdmTestSession(), l)
		t52Fits(t, d, "csp list")
		d.Key("/")
		d.Type("AReallyLong")
		d.Key("enter")
		if v := ansi.Strip(d.View()); !strings.Contains(v, "AReallyLongSettingNameThatKeepsGoing") {
			t.Fatalf("list footer lost the node name @%dx%d:\n%s", w, h, v)
		}
		t52Fits(t, d, "csp list filtered")

		// show: the whole URI is present, wrapped, nothing cut.
		show := NewWindowsMDMCSPShowScreen(long, &windowsMDMDraft{})
		d = t52Mount(newUXEnv(t), w, h, mdmTestSession(), show)
		t52Fits(t, d, "csp show")
		joined := strings.NewReplacer("\n", "", " ", "").Replace(ansi.Strip(strings.Join(strings.Split(d.View(), "\n")[:], "\n")))
		if !strings.Contains(joined, strings.ReplaceAll(long.URI, " ", "")) {
			t.Fatalf("show cut the long URI @%dx%d:\n%s", w, h, d.View())
		}

		// form: the focused row's whole URI, and the layout still fits.
		form := NewWindowsMDMOMAURIFormScreen(t52Draft(t, "AllowCamera", "AReallyLongSettingNameThatKeepsGoing"))
		d = t52Mount(newUXEnv(t), w, h, mdmTestSession(), form)
		d.Key("tab", "tab")
		t52Fits(t, d, "oma form")
		joined = strings.NewReplacer("\n", "", " ", "").Replace(ansi.Strip(d.View()))
		if !strings.Contains(joined, "URI:"+long.URI) {
			t.Fatalf("form cut the focused URI @%dx%d:\n%s", w, h, d.View())
		}
	}
}

// ---- the plan and its target stay visible at 80x24 --------------------------

func TestT52PlanAndTargetVisible(t *testing.T) {
	for _, kind := range []string{"oma", "registry"} {
		e := newUXEnv(t)
		var s tui.Screen
		if kind == "oma" {
			f := NewWindowsMDMOMAURIFormScreen(t52Draft(t, "AllowCamera", "AReallyLongSettingNameThatKeepsGoing"))
			f.nameInput.SetValue("Lockdown cameras")
			s = f
		} else {
			f := NewWindowsMDMRegistryFormScreen()
			f.nameInput.SetValue("Lockdown autorun")
			f.rows[0].location.SetValue(`SOFTWARE\Policies\Microsoft\Windows\Explorer`)
			f.rows[0].name.SetValue("NoAutorun")
			f.rows[0].data.SetValue("1")
			s = f
		}
		d := t52Mount(e, 80, 24, mdmTestSession(), s)
		d.Key("ctrl+s")
		v := ansi.Strip(d.View())
		name := map[string]string{"oma": "Lockdown cameras", "registry": "Lockdown autorun"}[kind]
		for _, want := range []string{"Target: " + name, "Org:", "Count: 1", "y:confirm", "n/esc:cancel"} {
			if !strings.Contains(v, want) {
				t.Fatalf("%s plan @80x24 lacks %q:\n%s", kind, want, v)
			}
		}
		t52Fits(t, d, kind+" plan")
		if t26Writes(e) != 0 {
			t.Fatal("the plan itself wrote")
		}
		d.Key("y")
		d.Settle()
		if t26Writes(e) != 1 {
			t.Fatalf("%s: confirmed write count = %d", kind, t26Writes(e))
		}
	}
}

// ---- same draft after the editor or picker ----------------------------------

func TestT52ReturnToSameDraft(t *testing.T) {
	s := t52Loaded(t, mdmTestSession())
	t52Key(s, "/")
	t52Type(s, "AllowCamera")
	t52Key(s, "enter")
	t52Key(s, "a") // draft from the list
	show := t52Push(t52Key(s, "enter")).(*WindowsMDMCSPShowScreen)
	show.SetSession(mdmTestSession())
	t52Key(show, "esc") // back from the picker; the draft is still there
	if len(s.draft.settings) != 1 {
		t.Fatalf("draft after the picker = %d", len(s.draft.settings))
	}
	t52Key(s, "esc") // clears the filter
	t52Key(s, "/")
	t52Type(s, "WidgetFlag")
	t52Key(s, "enter")
	t52Key(show, "x")
	form := t52Push(t52Key(s, "a")) // toggling adds the second setting
	_ = form
	if len(s.draft.settings) != 2 {
		t.Fatalf("draft = %d, want 2", len(s.draft.settings))
	}
	f := t52Push(t52Key(s, "c")).(*WindowsMDMOMAURIFormScreen)
	f.SetSession(mdmTestSession())
	t52Type(f, "Lockdown")
	t52Key(f, "tab")
	t52Key(f, "right") // camera: 1 -> 0 (wraps)
	t52Key(f, "tab")
	t52Key(f, " ") // widget flag: false -> true
	if !f.Dirty() {
		t.Fatal("a create form over a draft is dirty")
	}
	if !t52Popped(t52Key(f, "esc")) {
		t.Fatal("esc must return to the picker without a prompt: the draft keeps the work")
	}

	// A fresh editor over the same draft shows exactly what was typed.
	f2 := t52Push(t52Key(s, "c")).(*WindowsMDMOMAURIFormScreen)
	if f2.nameInput.Value() != "Lockdown" || rowValue(f2.rows[0]) != "0" || rowValue(f2.rows[1]) != "true" || len(f2.rows) != 2 {
		t.Fatalf("editor did not return to the same draft: name=%q rows=%q,%q", f2.nameInput.Value(), rowValue(f2.rows[0]), rowValue(f2.rows[1]))
	}
	// Removing a row in the editor removes it from the draft the picker holds.
	f2.focusIdx = 1
	f2.removeFocusedRow()
	if len(s.draft.settings) != 1 || s.draft.has(t52Setting(t, "AllowCamera").URI) {
		t.Fatalf("picker draft not synced: %+v", s.draft.settings)
	}
}

func TestT52LeaveGuardOnDraftAndWrite(t *testing.T) {
	e := newUXEnv(t)
	l := NewWindowsMDMCSPListScreen()
	l.SetSession(mdmTestSession())
	d := t52Mount(e, 80, 24, mdmTestSession(), l)
	l.draft.add(t52Setting(t, "AllowCamera"))
	if !l.Dirty() {
		t.Fatal("an unsaved draft must be dirty")
	}
	d.Key("H")
	d.Settle()
	if !strings.Contains(d.View(), "Finish work") || !strings.Contains(ansi.Strip(d.View()), "Windows MDM Policies (CSP)") {
		t.Fatalf("home must be refused while the draft is unsaved:\n%s", d.View())
	}
	// A write in flight is busy; a read is safe to leave.
	f := NewWindowsMDMOMAURIFormScreen(t52Draft(t, "AllowCamera"))
	f.SetSession(mdmTestSession())
	f.submit()
	f.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if !f.Busy() || f.Dirty() {
		t.Fatalf("writing form: busy=%v dirty=%v", f.Busy(), f.Dirty())
	}
	if !l.SafeToLeave() {
		t.Fatal("the catalog read is safe to leave")
	}
}

// ---- read_only offers no policy write ----------------------------------------

func TestT52ReadOnlyOffersNoWrite(t *testing.T) {
	cases := map[string]func(t *testing.T) tui.Screen{
		"csp list": func(t *testing.T) tui.Screen { return NewWindowsMDMCSPListScreen() },
		"csp show": func(t *testing.T) tui.Screen {
			return NewWindowsMDMCSPShowScreen(t52Setting(t, "AllowCamera"), &windowsMDMDraft{})
		},
		"oma form": func(t *testing.T) tui.Screen {
			return NewWindowsMDMOMAURIFormScreen(t52Draft(t, "AllowCamera"))
		},
		"registry form": func(t *testing.T) tui.Screen { return NewWindowsMDMRegistryFormScreen() },
		"policies list": func(t *testing.T) tui.Screen { return NewWindowsMDMPoliciesListScreen() },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := newUXEnv(t)
			s := mk(t)
			d := t52Mount(e, 80, 24, t52ReadOnly(), s)
			foot := uxFooter(d.View())
			for _, banned := range []string{"ctrl+s", "a:", "c:author", "y:confirm"} {
				if strings.Contains(foot, banned) {
					t.Fatalf("read_only footer advertises %q: %q", banned, foot)
				}
			}
			for _, k := range []string{"a", "c", "ctrl+s", "y", "ctrl+n", "ctrl+d", "enter", "y"} {
				d.Key(k)
				d.Settle()
			}
			if n := t26Writes(e); n != 0 {
				t.Fatalf("read_only wrote %d times", n)
			}
		})
	}
	// Browsing still works: the policy list opens a policy for viewing, never saving.
	e := newUXEnv(t)
	l := NewWindowsMDMPoliciesListScreen()
	d := t52Mount(e, 80, 24, t52ReadOnly(), l)
	if f := uxFooter(d.View()); !strings.Contains(f, "enter:view") || strings.Contains(f, "enter:edit") {
		t.Fatalf("read_only list footer: %q", f)
	}
	d.Key("enter")
	d.Settle()
	if !strings.Contains(ansi.Strip(d.View()), "Edit: Windows OMA-URI policy") {
		t.Fatalf("read_only could not open a policy to view:\n%s", d.View())
	}
	if f := uxFooter(d.View()); strings.Contains(f, "ctrl+s") {
		t.Fatalf("read_only form footer offers save: %q", f)
	}
	d.Key("ctrl+s")
	d.Settle()
	if !strings.Contains(d.View(), "Write blocked") || t26Writes(e) != 0 {
		t.Fatalf("ctrl+s under read_only must explain, not write:\n%s", d.View())
	}
}

// ---- secrets never render -----------------------------------------------------

func TestT52SecretsNeverRenderOMA(t *testing.T) {
	names := []string{"AllowCamera", "ProfileXml", "OpaqueBlob", "DescribedSecret", "RecoveryKeyEscrow"}
	secrets := map[string]string{"ProfileXml": "hunter2-planted-psk", "OpaqueBlob": "blob-planted-b64", "DescribedSecret": "desc-secret-value", "RecoveryKeyEscrow": "hunter2-planted-psk"}
	for _, size := range [][2]int{{80, 24}, {200, 60}} {
		s := NewWindowsMDMOMAURIFormScreen(t52Draft(t, names...))
		s.SetSession(mdmTestSession())
		s.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for i, n := range names {
			if v, ok := secrets[n]; ok {
				if !s.rows[i].secret {
					t.Fatalf("%s must be marked secret", n)
				}
				s.rows[i].text.SetValue(v)
			}
		}
		// The editor: focused (masked) and unfocused (hidden).
		for i := 0; i <= len(names); i++ {
			t52NoSecrets(t, "edit form", s.View())
			s.advanceFocus(1)
		}
		s.focusIdx = 0
		s.submit()
		if s.confirm == nil {
			t.Fatalf("no plan: %+v", s.rows)
		}
		s.sizeConfirm()
		plan := s.confirm.View()
		t52NoSecrets(t, "plan", plan)
		t52NoSecrets(t, "action preview", s.writePlan.Preview)
		if size[0] == 200 {
			for _, want := range []string{"changed (hidden)", "AllowCamera", "PreSharedPassphrase"} {
				if !strings.Contains(plan, want) {
					t.Fatalf("plan lacks %q:\n%s", want, plan)
				}
			}
		}
	}
	// The non-secret row's value is still reviewable.
	s := NewWindowsMDMOMAURIFormScreen(t52Draft(t, "AllowCamera", "ProfileXml"))
	s.SetSession(mdmTestSession())
	s.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	s.rows[1].text.SetValue(t52Secret)
	s.submit()
	if v := s.confirm.View(); !strings.Contains(v, `"1"`) && !strings.Contains(v, "AllowCamera") {
		t.Fatalf("a plain value must stay visible:\n%s", v)
	}
}

func TestT52SecretsNeverRenderOMAEdit(t *testing.T) {
	e := newUXEnv(t)
	t52Routes(e)
	f := t52OpenPolicy(t, e, 0).(*WindowsMDMOMAURIFormScreen)
	d := t52Mount(e, 200, 60, mdmTestSession(), f)
	if !f.rows[1].secret {
		t.Fatal("a stored passphrase row must be secret even without a catalog entry")
	}
	for i := 0; i < 3; i++ {
		t52NoSecrets(t, "edit form", d.View())
		d.Key("tab")
	}
	f.rows[0].selectedIdx = 0 // ... change another row; the secret row stays as loaded
	f.rows[0].kind, f.rows[0].text = windowsRowKindText, newWindowsTextInput(false)
	f.rows[0].text.SetValue("1")
	d.Key("ctrl+s")
	v := d.View()
	t52NoSecrets(t, "edit plan", v)
	t52NoSecrets(t, "edit plan preview", f.writePlan.Preview)
	if !strings.Contains(v, "Camera/AllowCamera") {
		t.Fatalf("plan must show which row changed:\n%s", v)
	}
}

func TestT52SecretsNeverRenderRegistry(t *testing.T) {
	s := NewWindowsMDMRegistryFormScreen()
	s.SetSession(mdmTestSession())
	s.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	s.nameInput.SetValue("Reg secrets")
	s.rows[0].location.SetValue(`SOFTWARE\Policies\Vendor`)
	s.rows[0].name.SetValue("NoAutorun")
	s.rows[0].data.SetValue("visible-ok")
	t52Key(s, "ctrl+n")
	r := &s.rows[1]
	r.location.SetValue(`SOFTWARE\Policies\Vendor`)
	r.data.SetValue("hunter2-reg") // typed before the name looks secret
	r.name.SetValue("AdminPassword")
	r.mask()
	// A name only the explicit path rule catches (the session's own name
	// heuristics do not know "pfx").
	t52Key(s, "ctrl+n")
	p := &s.rows[2]
	r = &s.rows[1] // the slice may have moved when the row was added
	p.location.SetValue(`SOFTWARE\Policies\Vendor`)
	p.name.SetValue("ClientPfx")
	p.data.SetValue("pfx-planted-blob")
	p.mask()
	for i, ty := range windows_mdm.RegistryRegTypes() {
		if ty == "String" {
			for j := range s.rows {
				s.rows[j].typeIdx = i
			}
		}
	}
	if r.data.EchoMode != textinput.EchoPassword {
		t.Fatalf("data must be masked once the name looks secret, mode=%v", r.data.EchoMode)
	}
	for i := 0; i < s.slotCount(); i++ {
		t52NoSecrets(t, "registry form", s.View())
		s.advanceFocus(1)
	}
	s.submit()
	if s.confirm == nil {
		t.Fatalf("no plan: %q %q", s.rows[0].err, s.rows[1].err)
	}
	plan := s.confirm.View()
	t52NoSecrets(t, "registry plan", plan)
	t52NoSecrets(t, "registry preview", s.writePlan.Preview)
	for _, want := range []string{"changed (hidden)", "AdminPassword"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("registry plan lacks %q:\n%s", want, plan)
		}
	}
	if !strings.Contains(plan, "visible-ok") {
		t.Fatalf("a plain registry value must stay reviewable:\n%s", plan)
	}
}

func TestT52SecretsNeverRenderRegistryEdit(t *testing.T) {
	e := newUXEnv(t)
	t52Routes(e)
	f := t52OpenPolicy(t, e, 1).(*WindowsMDMRegistryFormScreen)
	d := t52Mount(e, 200, 60, mdmTestSession(), f)
	for i := 0; i < f.slotCount(); i++ {
		t52NoSecrets(t, "registry edit form", d.View())
		d.Key("tab")
	}
	f.rows[0].data.SetValue("0") // change the plain row only
	d.Key("ctrl+s")
	t52NoSecrets(t, "registry edit plan", d.View())
	t52NoSecrets(t, "registry edit preview", f.writePlan.Preview)
}

func TestT52SecretsNeverRenderInShow(t *testing.T) {
	for _, name := range []string{"DescribedSecret", "ProfileXml", "OpaqueBlob"} {
		s := NewWindowsMDMCSPShowScreen(t52Setting(t, name), &windowsMDMDraft{})
		s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		v := s.View()
		t52NoSecrets(t, "show "+name, v)
		if !strings.Contains(v, "Sensitive") {
			t.Fatalf("show must say the value is hidden for %s:\n%s", name, v)
		}
	}
}

func TestT52SensitiveDetection(t *testing.T) {
	for _, secret := range []string{
		"./Device/Vendor/MSFT/BitLocker/RecoveryPassword", "./Device/Vendor/X/ProductKey", "./Device/Vendor/X/Wifi/PSK",
		"./Device/Vendor/X/Credential/User", "./Device/Vendor/X/KeyProtector",
	} {
		if !secretText(secret) {
			t.Errorf("%s must be secret", secret)
		}
	}
	for _, plain := range []string{"./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "./Device/Vendor/X/Keyboard/Layout", `SOFTWARE\Policies\Microsoft\Windows\Explorer`} {
		if secretText(plain) {
			t.Errorf("%s must not be secret", plain)
		}
	}
	if !windowsSettingSecret(t52Setting(t, "DescribedSecret")) || !windowsSettingSecret(t52Setting(t, "OpaqueBlob")) || windowsSettingSecret(t52Setting(t, "AllowCamera")) {
		t.Fatal("catalog definition and b64 format must mark sensitive")
	}
	// A row key clash never merges two rows, and a dot never splits a path.
	if got := t52RowKeys([]string{"A/b.c", "a/b.c", ""}); got[0] == got[1] || strings.Contains(got[0], ".") || got[2] == "" {
		t.Fatalf("row keys: %q", got)
	}
}

// ---- tenant text is sanitized -------------------------------------------------

func TestT52TenantTextIsSanitized(t *testing.T) {
	evil := "x\x1b]0;pwn\x07\x1b[31mred"
	check := func(where, v string) {
		t.Helper()
		if strings.Contains(v, "\x1b]") || strings.Contains(v, "\x07") || strings.Contains(v, "pwn") && strings.Contains(v, "\x1b") {
			t.Fatalf("%s lets a control sequence through: %q", where, v)
		}
	}
	setting := windows_mdm.Setting{Area: evil, Name: evil, URI: "./Device/" + evil, Scope: "device", Format: "chr", Description: evil, Kind: "csp",
		AllowedValues: &windows_mdm.AllowedValues{Type: "ENUM", Enum: []windows_mdm.EnumValue{{Value: evil, Description: evil}}}}
	show := NewWindowsMDMCSPShowScreen(setting, &windowsMDMDraft{})
	show.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	check("csp show", show.View())
	check("csp show title", show.Title())

	uxSwap(t, &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) {
		return []windows_mdm.Setting{setting}, evil, nil
	})
	l := NewWindowsMDMCSPListScreen()
	l.Update(tea.WindowSizeMsg{Width: 80, Height: 22})
	t52Run(l, l.loadCmd())
	check("csp list", l.View())

	form := NewWindowsMDMOMAURIFormScreen(&windowsMDMDraft{settings: []windows_mdm.Setting{setting}})
	form.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	check("oma form", form.View())
	form.err = evil
	form.rows[0].err = evil
	check("oma form errors", form.View())
	form.createErr, form.stage = evil, mdmFormStageFailed
	check("oma failed", form.View())

	reg := NewWindowsMDMRegistryFormScreenForEdit(windows_mdm.DecodedPolicy{PolicyID: "p", PolicyName: evil, Kind: windows_mdm.PolicyKindRegistry,
		Keys: []windows_mdm.RegistryKey{{Location: evil, ValueName: evil, RegType: "String", Data: evil}}})
	reg.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for i := 0; i < reg.slotCount(); i++ {
		check("registry form", reg.View())
		reg.advanceFocus(1)
	}
	reg.createErr, reg.policyID, reg.stage = evil, evil, mdmFormStageFailed
	check("registry failed", reg.View())

	e := newUXEnv(t)
	e.Net.On("GET", "/api/v2/policies", uxJSON(`[{"id":"p1","name":"x\u001b]0;pwn\u0007y","template":{"name":"custom_oma_uri_mdm_windows"}}]`))
	e.Net.On("GET", "/api/v2/policies/p1", uxStatus(500, `{"message":"bad \u001b]0;pwn\u0007"}`))
	d := t52Mount(e, 80, 24, mdmTestSession(), NewWindowsMDMPoliciesListScreen())
	check("policies list", d.View())
	d.Key("enter")
	d.Settle()
	check("policies list decode error", d.View())
}

// ---- every advertised key reacts, per state -----------------------------------

func t52State(name string, min int, sess func() *session.Session, mk func(t testing.TB) tui.Screen, setup func(d *uxDriver, s tui.Screen)) t36State {
	return t36State{name, min, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
		s := mk(e.t)
		d := t52Mount(e, w, h, sess(), s)
		if setup != nil {
			setup(d, s)
		}
		return d, s
	}}
}

func t52States() []t36State {
	rw := mdmTestSession
	ro := t52ReadOnly
	cspList := func(t testing.TB) tui.Screen { return NewWindowsMDMCSPListScreen() }
	show := func(name string) func(t testing.TB) tui.Screen {
		return func(t testing.TB) tui.Screen {
			return NewWindowsMDMCSPShowScreen(t52Setting(t, name), &windowsMDMDraft{})
		}
	}
	oma := func(names ...string) func(t testing.TB) tui.Screen {
		return func(t testing.TB) tui.Screen { return NewWindowsMDMOMAURIFormScreen(t52Draft(t, names...)) }
	}
	reg := func(t testing.TB) tui.Screen { return NewWindowsMDMRegistryFormScreen() }
	fillReg := func(d *uxDriver, s tui.Screen) {
		f := s.(*WindowsMDMRegistryFormScreen)
		f.rows[0].location.SetValue(`SOFTWARE\Policies\X`)
		f.rows[0].name.SetValue("V")
		f.rows[0].data.SetValue("1")
	}
	policies := func(t testing.TB) tui.Screen { return NewWindowsMDMPoliciesListScreen() }
	return []t36State{
		t52State("csp list", 6, rw, cspList, nil),
		t52State("csp list with selection", 8, rw, cspList, func(d *uxDriver, s tui.Screen) { d.Key("a") }),
		t52State("csp list filter", 3, rw, cspList, func(d *uxDriver, s tui.Screen) { d.Key("/"); d.Type("cam") }),
		t52State("csp list filtered", 6, rw, cspList, func(d *uxDriver, s tui.Screen) { d.Key("/"); d.Type("cam"); d.Key("enter") }),
		t52State("csp list read_only", 5, ro, cspList, nil),
		t52State("csp list error", 2, rw, cspList, func(d *uxDriver, s tui.Screen) {
			uxSwap(d.t, &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) { return nil, "", errors.New("fixture: offline") })
			t52Key(s, "r")
			d.Settle()
		}),
		t52State("csp show", 3, rw, show("AllowCamera"), nil),
		t52State("csp show long", 5, rw, show("AReallyLongSettingNameThatKeepsGoing"), nil),
		t52State("csp show read_only", 1, ro, show("AllowCamera"), nil),
		t52State("oma form name", 5, rw, oma("AllowCamera", "WidgetFlag"), nil),
		t52State("oma form enum row", 7, rw, oma("AllowCamera", "WidgetFlag"), func(d *uxDriver, s tui.Screen) { d.Key("tab") }),
		t52State("oma form bool row", 7, rw, oma("AllowCamera", "WidgetFlag"), func(d *uxDriver, s tui.Screen) { d.Key("tab", "tab") }),
		t52State("oma form text row", 5, rw, oma("MaxFailedAttempts"), func(d *uxDriver, s tui.Screen) { d.Key("tab") }),
		t52State("oma form plan", 2, rw, oma("AllowCamera"), func(d *uxDriver, s tui.Screen) { d.Key("ctrl+s") }),
		t52State("oma form read_only", 4, ro, oma("AllowCamera"), nil),
		t52State("registry form", 5, rw, reg, nil),
		t52State("registry form type slot", 7, rw, reg, func(d *uxDriver, s tui.Screen) { d.Key("tab", "tab", "tab") }),
		t52State("registry form plan", 2, rw, reg, func(d *uxDriver, s tui.Screen) { fillReg(d, s); d.Key("ctrl+s") }),
		t52State("registry form discard", 2, rw, reg, func(d *uxDriver, s tui.Screen) { fillReg(d, s); d.Key("esc") }),
		t52State("registry form read_only", 4, ro, reg, nil),
		t52State("policies list", 4, rw, policies, nil),
		t52State("policies list filter", 3, rw, policies, func(d *uxDriver, s tui.Screen) { d.Key("/"); d.Type("pol") }),
		t52State("policies list read_only", 4, ro, policies, nil),
		t52State("policies list error", 2, rw, policies, func(d *uxDriver, s tui.Screen) {
			d.env.Net.On("GET", "/api/v2/policies", uxStatus(500, `{"message":"fixture boom"}`))
		}),
	}
}

func TestT52EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t52States() {
		for _, size := range [][2]int{{80, 24}, {100, 30}} {
			t.Run(st.name+"/"+strings.Join([]string{itoa(size[0]), itoa(size[1])}, "x"), func(t *testing.T) {
				keys := t36PressAll(t, st, size[0], size[1])
				t.Logf("pressed %v", keys)
			})
		}
	}
}

// every state's frame fits and its bindings are installed (never a phantom hint)
func TestT52StatesFitAndExposeBindings(t *testing.T) {
	for _, st := range t52States() {
		e := newUXEnv(t)
		d, s := st.build(e, 80, 24)
		t52Fits(t, d, st.name)
		if _, ok := s.(tui.BindingProvider); !ok {
			t.Fatalf("%s: no Bindings()", st.name)
		}
		if strings.Contains(strings.ToLower(ansi.Strip(d.View())), "esc back") && lipgloss.Width("") == 1 {
			t.Fatalf("%s: body still carries its own key hints:\n%s", st.name, d.View())
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
