package screen

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// T-5.1 tests: Apple MDM lists, forms, editor flow and their write guards.

// t51Session is a profile session over a manifest that classes every command
// mutating; role "" is a full admin, "read_only" may not write.
func t51Session(role string) *session.Session {
	return session.New(session.Options{Profile: "test", Role: role, Lookup: func(string) (string, bool) { return "mutating", true }})
}

// t51Payload mixes every field kind the form handles plus a nested dictionary.
func t51Payload() apple_mdm.Payload {
	return apple_mdm.Payload{ID: "com.example.wifi", Type: "com.example.wifi", Title: "Example Wi-Fi",
		Keys: []apple_mdm.Key{
			{Name: "SSID_STR", Type: "string", Presence: "required"},
			{Name: "Password", Type: "string"},
			{Name: "AutoJoin", Type: "boolean", Default: true},
			{Name: "EncryptionType", Type: "string", RangeList: []any{"None", "WEP", "WPA", "Any"}, Default: "Any"},
			{Name: "Nested", Type: "dictionary", Subkeys: []apple_mdm.Key{{Name: "Inner", Type: "string"}, {Name: "InnerSecret", Type: "string"}}},
		}}
}

// t51Write is one mutation the fake tenant received.
type t51Write struct {
	Method, Path string
	Body         []byte
}

// t51Tenant routes the Custom MDM template lookups and records policy writes.
func t51Tenant(e *uxEnv) *[]t51Write {
	var writes []t51Write
	record := func(resp string) uxHandler {
		return func(r *http.Request, b []byte) (int, string) {
			writes = append(writes, t51Write{r.Method, r.URL.Path, append([]byte(nil), b...)})
			return http.StatusOK, resp
		}
	}
	e.Net.On("GET", "/api/v2/policytemplates", uxArray([]json.RawMessage{uxRaw(`{"id":"tmpl-apple","name":"custom_mdm_profile_darwin"}`)}))
	e.Net.On("GET", "/api/v2/policytemplates/tmpl-apple", uxJSON(`{"id":"tmpl-apple","name":"custom_mdm_profile_darwin","configFields":[{"id":"pf","name":"payload"},{"id":"rf","name":"redispatchPolicy"}]}`))
	e.Net.On("POST", "/api/v2/policies", record(`{"id":"new-1","name":"Created Policy"}`))
	e.Net.On("PUT", "/api/v2/policies/pol-1", record(`{"id":"pol-1","name":"Updated Policy"}`))
	return &writes
}

// t51At reports whether the screen is the one on top, by its title in the header.
func t51At(d *uxDriver, s tui.Screen) bool {
	lines := strings.Split(ansi.Strip(d.View()), "\n")
	return strings.Contains(strings.Join(lines[:min(3, len(lines))], "\n"), s.Title())
}

// t51Open mounts the screen under a real App on Home, like `jc tui`.
func t51Open(e *uxEnv, s tui.Screen, sess *session.Session, w, h int) *uxDriver {
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, sess)
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	return d
}

// t51PolicyJSON is GET /policies/{id} for a profile carrying one payload.
func t51PolicyJSON(t *testing.T, id, name string, p apple_mdm.Payload, values map[string]any, extra ...apple_mdm.PayloadInstance) string {
	t.Helper()
	var buf bytes.Buffer
	insts := append([]apple_mdm.PayloadInstance{{Schema: p, Values: values}}, extra...)
	if err := apple_mdm.EmitMobileconfig(&buf, apple_mdm.EnvelopeOpts{DisplayName: name}, insts); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"id": id, "name": name, "template": map[string]any{"name": "custom_mdm_profile_darwin"},
		"values": []any{
			map[string]any{"configFieldID": "pf", "configFieldName": "payload", "value": base64.StdEncoding.EncodeToString(buf.Bytes())},
			map[string]any{"configFieldID": "rf", "configFieldName": "redispatchPolicy", "value": true},
		}})
	return string(b)
}

// t51Plant builds a values object with a distinct marker at every sensitive path.
func t51Plant(paths []string, marker func(string) string) map[string]any {
	root := map[string]any{}
	for _, p := range paths {
		t51Set(root, strings.Split(strings.TrimPrefix(p, "values."), "."), marker(p))
	}
	return root
}

func t51Set(node map[string]any, parts []string, v string) {
	k := parts[0]
	switch {
	case len(parts) == 1:
		node[k] = v
	case parts[1] == "*" && len(parts) == 2:
		node[k] = []any{v}
	case parts[1] == "*":
		child := map[string]any{}
		node[k] = []any{child}
		t51Set(child, parts[2:], v)
	default:
		child, _ := node[k].(map[string]any)
		if child == nil {
			child = map[string]any{}
			node[k] = child
		}
		t51Set(child, parts[1:], v)
	}
}

// --- sensitive paths and secret redaction ---------------------------------

// Every secret class named in the brief has a schema-derived path, and the
// plan, its preview and the confirm view never carry a planted value.
func TestT51SecretsNeverRender(t *testing.T) {
	cat, err := apple_mdm.Default()
	if err != nil {
		t.Fatal(err)
	}
	classes := map[string]string{
		"wifi password":         "com.apple.wifi.managed",
		"pkcs12 blob+password":  "com.apple.security.pkcs12",
		"vpn shared secret":     "com.apple.vpn.managed",
		"scep challenge":        "com.apple.security.scep",
		"root certificate blob": "com.apple.security.root",
	}
	for class, typ := range classes {
		t.Run(class, func(t *testing.T) {
			p, ok := cat.ByType(typ)
			if !ok {
				t.Fatalf("%s missing from the vendored catalog", typ)
			}
			paths := appleSensitivePaths("values.", p.Keys)
			if len(paths) == 0 {
				t.Fatalf("no sensitive path derived for %s", typ)
			}
			marker := func(path string) string { return "S3CRET<" + path + ">" }
			values := t51Plant(paths, marker)
			for _, update := range []bool{false, true} {
				w := appleWrite{update: update, name: "Policy", policyID: "pol-1", payload: p, osFamily: "darwin", redispatch: true,
					values: values, mobileconfig: []byte("S3CRET-mobileconfig"),
					beforeName: "Old", beforeValues: t51Plant(paths, func(s string) string { return "S3CRET-OLD<" + s + ">" })}
				plan, a, err := w.plan(t51Session(""))
				if err != nil {
					t.Fatal(err)
				}
				c := component.NewConfirm(t51Session(""), plan, nil)
				c.SetSize(110, 60)
				d := plan.Details()
				all := strings.Join(append(append([]string{a.Preview, c.View(), d.Command}, d.Targets...), d.Diff...), "\n")
				if strings.Contains(all, "S3CRET") {
					t.Fatalf("update=%v: a planted secret rendered:\n%s", update, all)
				}
				if !strings.Contains(all, "hidden") && !strings.Contains(all, "redacted") {
					t.Fatalf("update=%v: nothing was redacted, the probe is vacuous:\n%s", update, all)
				}
			}
		})
	}
}

// Without the explicit paths a blob under a neutral name leaks: the schema
// paths, not the name heuristics, are what hide it.
func TestT51ExplicitPathsAreWhatHideBlobs(t *testing.T) {
	cat, _ := apple_mdm.Default()
	p, _ := cat.ByType("com.apple.security.pkcs12")
	w := appleWrite{name: "P", payload: p, osFamily: "darwin", values: map[string]any{"PayloadContent": "S3CRET-p12-blob"}, mobileconfig: []byte("x")}
	a, _ := w.action()
	bare := session.NewAction(a.Argv, a.Targets, a.Plan) // what a plan without paths would show
	if !strings.Contains(bare.Preview, "S3CRET-p12-blob") {
		t.Skip("name heuristics now cover PayloadContent; the explicit path is a second layer")
	}
	if strings.Contains(a.Preview, "S3CRET-p12-blob") {
		t.Fatalf("the schema-derived path did not hide the blob:\n%s", a.Preview)
	}
}

func TestT51SensitivePathShapes(t *testing.T) {
	keys := []apple_mdm.Key{
		{Name: "Plain", Type: "string"},
		{Name: "Flag", Type: "boolean"},
		{Name: "AllowPasswordSharing", Type: "boolean"}, // named like a secret, cannot hold one
		{Name: "WifiPassword", Type: "string"},
		{Name: "Blob", Type: "data"},
		{Name: "Dict", Type: "dictionary", Subkeys: []apple_mdm.Key{{Name: "SharedSecret", Type: "string"}, {Name: "Ok", Type: "string"}}},
		{Name: "List", Type: "array", Subkeys: []apple_mdm.Key{{Name: "Item", Type: "dictionary", Subkeys: []apple_mdm.Key{{Name: "Challenge", Type: "string"}}}}},
		{Name: "Blobs", Type: "array", Subkeys: []apple_mdm.Key{{Name: "BlobsItem", Type: "data"}}},
		{Name: "Free", Type: "dictionary"}, // no declared subkeys: cannot be classified
	}
	got := strings.Join(appleSensitivePaths("values.", keys), " ")
	for _, want := range []string{"values.WifiPassword", "values.Blob", "values.Dict.SharedSecret", "values.List.*.Challenge", "values.Blobs.*", "values.Free"} {
		if !strings.Contains(got+" ", want+" ") {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, not := range []string{"values.Plain", "values.Flag", "values.AllowPasswordSharing", "values.Dict.Ok", "values.Dict "} {
		if strings.Contains(got+" ", not+" ") {
			t.Errorf("%q must not be sensitive: %q", not, got)
		}
	}
}

// The payload show view never prints a schema default for a secret-bearing key.
func TestT51ShowViewHidesSecretDefaults(t *testing.T) {
	p := apple_mdm.Payload{Type: "com.example.x", Title: "X", Keys: []apple_mdm.Key{
		{Name: "Password", Type: "string", Default: "S3CRET-DEFAULT"},
		{Name: "Blob", Type: "data", Default: "S3CRET-BLOB"},
		{Name: "Name", Type: "string", Default: "visible-default"},
	}}
	s := NewAppleMDMPayloadsShowScreen(p)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	body := s.renderBody(80)
	if strings.Contains(body, "S3CRET") {
		t.Fatalf("secret default rendered:\n%s", body)
	}
	if !strings.Contains(body, "visible-default") || !strings.Contains(body, "(hidden)") {
		t.Fatalf("show view lost its content:\n%s", body)
	}
}

// A typed secret is masked in the field, absent once focus leaves, and redacted in the plan.
func TestT51FormSecretNeverRenders(t *testing.T) {
	e := newUXEnv(t)
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	d := t51Open(e, s, t51Session(""), 80, 24)
	d.Type("Corp") // policy name
	d.Key("tab")
	d.Type("Net") // SSID_STR
	d.Key("tab")  // Password
	d.Type("S3CRET-typed")
	if v := d.View(); strings.Contains(v, "S3CRET") {
		t.Fatalf("a focused secret field echoed its value:\n%s", v)
	}
	d.Key("tab")
	if v := d.View(); strings.Contains(v, "S3CRET") || !strings.Contains(v, "hidden") {
		t.Fatalf("an unfocused secret field printed its value:\n%s", v)
	}
	d.Key("ctrl+s")
	v := d.View()
	if strings.Contains(v, "S3CRET") || !strings.Contains(v, "values.Password") {
		t.Fatalf("the plan printed the secret or lost the field:\n%s", v)
	}
}

// --- create, edit, cancel -----------------------------------------------------

func t51Typed(d *uxDriver, name, ssid string) {
	d.Type(name)
	d.Key("tab")
	d.Type(ssid)
}

func TestT51FormCreateConfirmWrites(t *testing.T) {
	e := newUXEnv(t)
	writes := t51Tenant(e)
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	d := t51Open(e, s, t51Session(""), 80, 24)
	t51Typed(d, "My Policy", "Net")
	d.Key("ctrl+s")
	d.Settle()
	if len(*writes) != 0 || !s.Confirming() {
		t.Fatalf("ctrl+s must only plan (writes=%d confirming=%v)", len(*writes), s.Confirming())
	}
	for _, k := range []string{"Y", "enter", "c", "x"} { // only lowercase y confirms
		d.Key(k)
	}
	d.Settle()
	if len(*writes) != 0 {
		t.Fatalf("a key other than y wrote: %v", *writes)
	}
	d.Key("y")
	d.Settle()
	if len(*writes) != 1 || (*writes)[0].Method != "POST" {
		t.Fatalf("writes = %+v, want one POST", *writes)
	}
	if !strings.Contains(d.View(), "Policy created") {
		t.Fatalf("no success state:\n%s", d.View())
	}
	// Round trip: the body is a Custom MDM policy whose payload decodes to what was typed.
	var body struct {
		Name   string `json:"name"`
		Values []struct {
			Name  string `json:"configFieldName"`
			Value any    `json:"value"`
		} `json:"values"`
	}
	if err := json.Unmarshal((*writes)[0].Body, &body); err != nil || body.Name != "My Policy" {
		t.Fatalf("body = %s (%v)", (*writes)[0].Body, err)
	}
	policy, _ := json.Marshal(map[string]any{"id": "x", "name": body.Name, "values": body.Values})
	dec, err := apple_mdm.DecodeCustomMDMPolicy(policy)
	if err != nil || dec.PayloadType != "com.example.wifi" || dec.Values["SSID_STR"] != "Net" || dec.Values["AutoJoin"] != true || dec.Values["EncryptionType"] != "Any" {
		t.Fatalf("round trip lost values: %+v err=%v", dec, err)
	}
}

func TestT51FormCancelWritesNothing(t *testing.T) {
	e := newUXEnv(t)
	writes := t51Tenant(e)
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	d := t51Open(e, s, t51Session(""), 80, 24)
	t51Typed(d, "My Policy", "Net")
	d.Key("ctrl+s")
	d.Key("esc")
	d.Settle()
	if s.Confirming() || s.stage != mdmFormStageEdit {
		t.Fatalf("esc should close the plan and return to the form (stage %v)", s.stage)
	}
	d.Key("y") // typed into the focused field now, never a confirmation
	d.Settle()
	if len(*writes) != 0 {
		t.Fatalf("cancel then y wrote: %v", *writes)
	}
	// Re-plan, then n.
	d.Key("ctrl+s")
	d.Key("n")
	if len(*writes) != 0 || s.Confirming() {
		t.Fatalf("n should cancel the plan")
	}
}

// Esc on an edited form asks before discarding; a clean form leaves at once.
func TestT51FormDirtyDiscard(t *testing.T) {
	e := newUXEnv(t)
	t51Tenant(e)
	clean := NewAppleMDMPayloadsFormScreen(t51Payload())
	d := t51Open(e, clean, t51Session(""), 80, 24)
	if clean.Dirty() {
		t.Fatal("a fresh form is not dirty")
	}
	d.Key("esc")
	d.Settle()
	if t51At(d, clean) {
		t.Fatal("esc on a clean form should leave")
	}

	e2 := newUXEnv(t)
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	d = t51Open(e2, s, t51Session(""), 80, 24)
	d.Type("draft")
	if !s.Dirty() {
		t.Fatal("typing makes the form dirty")
	}
	d.Key("tab", "tab", "tab") // a toggle has focus: the shell's own H is live
	d.Key("H")
	d.Settle()
	if !t51At(d, s) || !strings.Contains(d.View(), "Finish work or save the draft") {
		t.Fatalf("the shell leave guard must keep a dirty form:\n%s", d.View())
	}
	d.Key("ctrl+o") // the form's own back asks before discarding
	if !s.Confirming() || !strings.Contains(d.View(), "Discard changes?") {
		t.Fatalf("ctrl+o should ask to discard:\n%s", d.View())
	}
	d.Key("esc")
	d.Key("esc")
	if !s.Confirming() || !strings.Contains(d.View(), "Discard changes?") {
		t.Fatalf("esc should ask to discard:\n%s", d.View())
	}
	d.Key("n")
	if !t51At(d, s) || s.Confirming() {
		t.Fatal("n keeps the form")
	}
	d.Key("esc", "y")
	d.Settle()
	if t51At(d, s) {
		t.Fatal("confirming the discard leaves")
	}
}

// The form is busy while the write is in flight, so the shell refuses to quit.
func TestT51FormBusyWhileWriting(t *testing.T) {
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	if s.Busy() {
		t.Fatal("idle form is not busy")
	}
	s.stage = mdmFormStageCreating
	if !s.Busy() {
		t.Fatal("a form with a write in flight must be busy")
	}
	if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(tea.KeyMsg{Type: tea.KeyEsc}); !ok || cmd == nil {
		t.Fatal("esc while writing should explain, not leave")
	} else if f, _ := cmd().(tui.FlashMsg); !strings.Contains(f.Text, "wait") {
		t.Fatalf("flash = %q", f.Text)
	}
	// A stale or replayed result must not change a screen that is not writing.
	s.stage = mdmFormStageEdit
	s.Update(applePolicyAuthorCreateMsg{policyID: "x", policyName: "y"})
	if s.stage != mdmFormStageEdit {
		t.Fatal("a result with no write in flight changed the stage")
	}
}

// An edited policy round-trips: untouched settings (incl. nested and secret
// values) survive, the edit lands in a PUT, and the plan hides every secret.
func TestT51EditedPolicyRoundTrip(t *testing.T) {
	p := t51Payload()
	values := map[string]any{"SSID_STR": "Corp", "Password": "S3CRET-OLD", "AutoJoin": true, "EncryptionType": "WPA",
		"Nested": map[string]any{"Inner": "keep", "InnerSecret": "S3CRET-NESTED"}}
	dec, err := apple_mdm.DecodeCustomMDMPolicy([]byte(t51PolicyJSON(t, "pol-1", "Corp Wi-Fi", p, values)))
	if err != nil {
		t.Fatal(err)
	}
	dec.Schema = p // the synthetic payload is not in the vendored catalog

	e := newUXEnv(t)
	writes := t51Tenant(e)
	s := NewAppleMDMPayloadsFormScreenForEdit(dec)
	d := t51Open(e, s, t51Session(""), 80, 24)
	if strings.Contains(d.View(), "S3CRET") {
		t.Fatalf("the edit form printed a stored secret:\n%s", d.View())
	}
	if s.Dirty() {
		t.Fatal("an untouched edit form is not dirty")
	}
	d.Key("ctrl+s")
	if !s.Confirming() {
		t.Fatal("an update always goes through a plan, changed or not")
	}
	d.Key("n")
	d.Key("tab") // SSID
	d.Type("2")
	d.Key("ctrl+s")
	v := d.View()
	if strings.Contains(v, "S3CRET") || !strings.Contains(v, "SSID_STR") || !strings.Contains(v, "pol-1") {
		t.Fatalf("update plan:\n%s", v)
	}
	d.Key("y")
	d.Settle()
	if len(*writes) != 1 || (*writes)[0].Method != "PUT" || (*writes)[0].Path != "/api/v2/policies/pol-1" {
		t.Fatalf("writes = %+v, want one PUT to pol-1", *writes)
	}
	var body struct {
		Values []struct {
			Name  string `json:"configFieldName"`
			Value any    `json:"value"`
		} `json:"values"`
	}
	_ = json.Unmarshal((*writes)[0].Body, &body)
	policy, _ := json.Marshal(map[string]any{"id": "pol-1", "name": "Corp Wi-Fi", "values": body.Values})
	got, err := apple_mdm.DecodeCustomMDMPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	nested, _ := got.Values["Nested"].(map[string]any)
	if got.Values["SSID_STR"] != "Corp2" || got.Values["Password"] != "S3CRET-OLD" || got.Values["EncryptionType"] != "WPA" ||
		nested["Inner"] != "keep" || nested["InnerSecret"] != "S3CRET-NESTED" || !got.RemovalDisallowed == dec.RemovalDisallowed {
		t.Fatalf("round trip lost settings: %+v", got.Values)
	}
}

// --- read_only, guard, authoring -------------------------------------------

func TestT51ReadOnlyOffersNoCreate(t *testing.T) {
	e := newUXEnv(t)
	writes := t51Tenant(e)
	ro := t51Session("read_only")

	show := NewAppleMDMPayloadsShowScreen(t51Payload())
	d := t51Open(e, show, ro, 80, 24)
	if f := uxFooter(d.View()); strings.Contains(f, "create") {
		t.Fatalf("read_only footer offers create: %q", f)
	}
	before := d.View()
	d.Key("n")
	d.Settle()
	if !t51At(d, show) || !strings.Contains(d.View(), "Write blocked") || d.View() == before {
		t.Fatalf("n under read_only must stay and explain:\n%s", d.View())
	}

	form := NewAppleMDMPayloadsFormScreen(t51Payload())
	d = t51Open(e, form, ro, 80, 24)
	if strings.Contains(uxFooter(d.View()), "ctrl+s") {
		t.Fatal("read_only form advertises save")
	}
	d.Key("ctrl+s")
	d.Settle()
	if form.Confirming() || !strings.Contains(d.View(), "Write blocked") {
		t.Fatalf("ctrl+s under read_only opened a plan:\n%s", d.View())
	}

	author := NewAppleMDMPayloadsAuthoringScreen(t51Payload())
	d = t51Open(e, author, ro, 80, 24)
	d.Key("enter")
	d.Settle()
	if author.stage != authorStageName || !strings.Contains(d.View(), "Write blocked") {
		t.Fatalf("authoring under read_only started the editor (stage %v)", author.stage)
	}
	if len(*writes) != 0 {
		t.Fatalf("read_only wrote: %v", *writes)
	}
}

// Offline round trip of the editor flow: the embedded schema scaffolds the
// file, the edited YAML validates, the plan is confirmed, and the tenant gets a
// profile that decodes back to the edited values.
func TestT51AuthoringOfflineRoundTrip(t *testing.T) {
	e := newUXEnv(t)
	writes := t51Tenant(e)
	var scaffold string
	uxSwap(t, &applePolicyAuthorEditor, func(path string) tea.Cmd {
		b, _ := os.ReadFile(path)
		scaffold = string(b)
		_ = os.WriteFile(path, []byte("EnableFirewall: true\nBlockAllIncoming: false\nLoggingOption: detail\nEnableLogging: true\n"), 0o600)
		return func() tea.Msg { return applePolicyAuthorEditorMsg{} }
	})
	cat, _ := apple_mdm.Default()
	p, _ := cat.ByType("com.apple.security.firewall")
	s := NewAppleMDMPayloadsAuthoringScreen(p)
	t.Cleanup(s.Dispose)
	d := t51Open(e, s, t51Session(""), 80, 24)
	if s.Dirty() {
		t.Fatal("authoring is clean until the editor has been used")
	}
	d.Type("FW")
	d.Key("enter")
	d.Settle()
	if !strings.Contains(scaffold, "EnableFirewall") {
		t.Fatalf("the scaffold did not come from the embedded schema:\n%s", scaffold)
	}
	if s.stage != authorStagePreview || !s.Dirty() || !s.Confirming() {
		t.Fatalf("a valid edit should reach the plan (stage %v errs %v)", s.stage, s.validateErrs)
	}
	if len(*writes) != 0 {
		t.Fatal("the plan wrote")
	}
	d.Key("ctrl+o")
	if !t51At(d, s) {
		t.Fatal("the leave guard must keep an authored draft")
	}
	d.Key("y")
	d.Settle()
	if len(*writes) != 1 || !strings.Contains(string((*writes)[0].Body), `"name":"FW"`) {
		t.Fatalf("writes = %+v", *writes)
	}
	var body struct {
		Values []struct {
			Name  string `json:"configFieldName"`
			Value any    `json:"value"`
		} `json:"values"`
	}
	_ = json.Unmarshal((*writes)[0].Body, &body)
	policy, _ := json.Marshal(map[string]any{"id": "x", "name": "FW", "values": body.Values})
	got, err := apple_mdm.DecodeCustomMDMPolicy(policy)
	if err != nil || got.PayloadType != "com.apple.security.firewall" || got.Values["EnableFirewall"] != true || got.Values["LoggingOption"] != "detail" {
		t.Fatalf("round trip: %+v err=%v", got, err)
	}
	if !strings.Contains(d.View(), "Policy created") {
		t.Fatalf("no success state:\n%s", d.View())
	}
}

func TestT51AuthoringPlanHidesSecretsAndCancels(t *testing.T) {
	e := newUXEnv(t)
	writes := t51Tenant(e)
	uxSwap(t, &applePolicyAuthorEditor, func(path string) tea.Cmd {
		_ = os.WriteFile(path, []byte("SSID_STR: Net\nPassword: S3CRET-yaml\nNested:\n  InnerSecret: S3CRET-inner\n"), 0o600)
		return func() tea.Msg { return applePolicyAuthorEditorMsg{} }
	})
	s := NewAppleMDMPayloadsAuthoringScreen(t51Payload())
	t.Cleanup(s.Dispose)
	d := t51Open(e, s, t51Session(""), 80, 24)
	d.Key("enter")
	d.Settle()
	if s.stage != authorStagePreview {
		t.Fatalf("stage %v errs %v", s.stage, s.validateErrs)
	}
	if v := d.View(); strings.Contains(v, "S3CRET") || strings.Contains(v, "base64") {
		t.Fatalf("plan leaked:\n%s", v)
	}
	d.Key("esc")
	if s.stage != authorStageDeclined || !strings.Contains(d.View(), "Nothing was written") {
		t.Fatalf("cancel should decline the plan, not leave (stage %v)", s.stage)
	}
	d.Key("y")
	d.Settle()
	if len(*writes) != 0 {
		t.Fatalf("a declined plan wrote: %v", *writes)
	}
	// e re-edits, which re-validates into a new plan.
	d.Key("e")
	d.Settle()
	if s.stage != authorStagePreview {
		t.Fatalf("re-edit should plan again, stage %v", s.stage)
	}
}

func TestT51AuthoringValidationErrorsAreReachable(t *testing.T) {
	e := newUXEnv(t)
	t51Tenant(e)
	uxSwap(t, &applePolicyAuthorEditor, func(path string) tea.Cmd {
		_ = os.WriteFile(path, []byte("bogus: : :\n"), 0o600)
		return func() tea.Msg { return applePolicyAuthorEditorMsg{} }
	})
	s := NewAppleMDMPayloadsAuthoringScreen(t51Payload())
	t.Cleanup(s.Dispose)
	d := t51Open(e, s, t51Session(""), 80, 24)
	d.Key("enter")
	d.Settle()
	if s.stage != authorStageErrors || !strings.Contains(d.View(), "Validation failed") {
		t.Fatalf("invalid YAML should reach the errors state (stage %v)", s.stage)
	}
	d.Key("esc") // authored values would be lost: asks first
	if !strings.Contains(d.View(), "Discard") || !t51At(d, s) {
		t.Fatalf("esc on unsaved authoring should ask:\n%s", d.View())
	}
	d.Key("y")
	d.Settle()
	if t51At(d, s) {
		t.Fatal("confirming the discard leaves")
	}
	if s.tmpDir != "" {
		t.Fatal("the temp dir must be removed on leave")
	}
}

// The multi-payload guard reaches no write path, whatever is pressed.
func TestT51MultiPayloadGuardNeverWrites(t *testing.T) {
	p := t51Payload()
	other := apple_mdm.Payload{Type: "com.example.other", Keys: []apple_mdm.Key{{Name: "X", Type: "string"}}}
	multi := t51PolicyJSON(t, "pol-multi", "CIS bundle", p, map[string]any{"SSID_STR": "A"}, apple_mdm.PayloadInstance{Schema: other, Values: map[string]any{"X": "1"}})

	e := newUXEnv(t)
	writes := t51Tenant(e)
	e.Net.On("GET", "/api/v2/policies", uxArray([]json.RawMessage{uxRaw(`{"id":"pol-multi","name":"CIS bundle","template":{"name":"custom_mdm_profile_darwin"}}`)}))
	e.Net.On("GET", "/api/v2/policies/pol-multi", uxJSON(multi))
	d := t51Open(e, NewAppleMDMPoliciesListScreen(), t51Session(""), 80, 24)
	d.Key("enter")
	d.Settle()
	if !strings.Contains(d.View(), "Multi-payload profile") {
		t.Fatalf("a multi-payload policy must reach the guard:\n%s", d.View())
	}
	for _, k := range []string{"y", "ctrl+s", "c", "n", "e", "D", "ctrl+e", "p", "Y"} {
		d.Key(k)
		d.Settle()
		if !strings.Contains(d.View(), "Multi-payload profile") {
			t.Fatalf("%q left the guard", k)
		}
	}
	d.Key("enter") // leaves the guard, back to the list
	if len(*writes) != 0 || t26Writes(e) != 0 {
		t.Fatalf("the guard wrote: %v", *writes)
	}
}

// --- layout, unicode, titles, sanitizing ---------------------------------------

func TestT51TitlesMatchHomeLabels(t *testing.T) {
	reg := tui.RegistryByKey()
	for key, s := range map[string]tui.Screen{
		"apple-mdm-payloads":        NewAppleMDMPayloadsListScreen(),
		"apple-mdm-custom-policies": NewAppleMDMPoliciesListScreen(),
	} {
		if s.Title() != reg[key].DisplayName {
			t.Errorf("%s: title %q, home label %q", key, s.Title(), reg[key].DisplayName)
		}
	}
}

func TestT51TruncateIsCellSafe(t *testing.T) {
	for _, tc := range []struct {
		in string
		n  int
	}{
		{"日本語のポリシー名前です", 9}, {"cafe\u0301 cafe\u0301 cafe\u0301", 7}, {"👩‍💻 laptops 👩‍💻", 8},
		{"plain ascii name", 5}, {"x", 1}, {"short", 20}, {"\x1b[31mred\x1b[0m\x07 bell", 6},
	} {
		got := truncateTUI(tc.in, tc.n)
		if w := ansi.StringWidth(got); w > tc.n {
			t.Errorf("truncateTUI(%q, %d) = %q is %d cells", tc.in, tc.n, got, w)
		}
		if strings.ContainsAny(got, "\x1b\x07") {
			t.Errorf("truncateTUI kept a control: %q", got)
		}
		if got != strings.ToValidUTF8(got, "") {
			t.Errorf("truncateTUI(%q, %d) cut inside a rune: %q", tc.in, tc.n, got)
		}
	}
}

func t51Rows(names ...string) []json.RawMessage {
	var rows []json.RawMessage
	for i, n := range names {
		b, _ := json.Marshal(map[string]any{"id": "pol-" + string(rune('a'+i)), "name": n, "template": map[string]any{"name": "custom_mdm_profile_darwin"}})
		rows = append(rows, b)
	}
	return rows
}

// A policy list at 80x24 with wide, combining and hostile names fits the frame
// and never prints a control sequence.
func TestT51PoliciesListFitsAndSanitizes(t *testing.T) {
	names := []string{"日本語のとても長いポリシー名前をここに書きます", "cafe\u0301 cafe\u0301 cafe\u0301 with a very long descriptive name indeed", "\x1b[31mred\x1b]0;pwned\x07 policy", "line\nbreak\u202eevil"}
	for i := 0; i < 30; i++ {
		names = append(names, "Apple policy with a long descriptive name")
	}
	for _, size := range [][2]int{{80, 24}, {60, 20}, {120, 40}} {
		e := newUXEnv(t)
		e.Net.On("GET", "/api/v2/policies", uxArray(t51Rows(names...)))
		d := t51Open(e, NewAppleMDMPoliciesListScreen(), t51Session(""), size[0], size[1])
		for _, keys := range [][]string{nil, {"G"}, {"/"}} {
			d.Key(keys...)
			fr := d.Frame()
			if f := fr.Flags(); len(f) != 0 {
				t.Fatalf("%dx%d after %v: %v\n%s", size[0], size[1], keys, f, d.View())
			}
		}
		d.Key("esc", "g")
		if v := d.View(); strings.ContainsAny(v, "\x07") || strings.Contains(v, "\x1b]") || strings.Contains(v, "\u202e") || strings.Contains(v, "pwned") && strings.Contains(v, "\x1b") {
			t.Fatalf("a control sequence reached the frame:\n%q", v)
		}
	}
}

// Every Apple state fits 80x24 with a one-line footer, and each advertised key reacts.
func TestT51StatesFitAt80x24(t *testing.T) {
	for _, st := range t51States() {
		t.Run(st.name, func(t *testing.T) {
			e := newUXEnv(t)
			d, _ := st.build(e, 80, 24)
			if f := d.Frame().Flags(); len(f) != 0 {
				t.Fatalf("%v\n%s", f, d.View())
			}
		})
	}
}

func TestT51EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t51States() {
		t.Run(st.name, func(t *testing.T) {
			keys := t36PressAll(t, st, 80, 24)
			t.Logf("%s: pressed %v", st.name, keys)
		})
	}
}

func t51States() []t36State {
	rw := func() *session.Session { return t51Session("") }
	ro := func() *session.Session { return t51Session("read_only") }
	p := t51Payload()
	cat, _ := apple_mdm.Default()
	wifi, _ := cat.ByType("com.apple.wifi.managed")
	policies := func(e *uxEnv) {
		t51Tenant(e)
		e.Net.On("GET", "/api/v2/policies", uxArray(t51Rows("Corp Wi-Fi", "Firewall", "日本語")))
	}
	on := func(sess func() *session.Session, mk func(*uxEnv) tui.Screen, setup func(*uxDriver)) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			t51Tenant(e)
			s := mk(e)
			d := t51Open(e, s, sess(), w, h)
			if setup != nil {
				setup(d)
			}
			return d, s
		}
	}
	form := func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsFormScreen(p) }
	return []t36State{
		{"apple policies list", 5, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			policies(e)
			return on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPoliciesListScreen() }, nil)(e, w, h)
		}},
		{"apple policies filter", 2, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			policies(e)
			return on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPoliciesListScreen() }, func(d *uxDriver) { d.Key("/"); d.Type("wi") })(e, w, h)
		}},
		{"apple policies error", 2, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			e.Net.On("GET", "/api/v2/policies", uxStatus(http.StatusForbidden, `{"message":"no"}`))
			return on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPoliciesListScreen() }, nil)(e, w, h)
		}},
		{"apple payloads list", 5, on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsListScreen() }, nil)},
		{"apple payloads filter", 2, on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsListScreen() }, func(d *uxDriver) { d.Key("/"); d.Type("wifi") })},
		{"apple payload show", 5, on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsShowScreen(wifi) }, nil)},
		{"apple payload show read_only", 4, on(ro, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsShowScreen(wifi) }, nil)},
		{"apple form", 5, on(rw, form, nil)},
		{"apple form read_only", 4, on(ro, form, nil)},
		{"apple form toggle", 6, on(rw, form, func(d *uxDriver) { d.Key("tab", "tab", "tab") })},
		{"apple form options", 7, on(rw, form, func(d *uxDriver) { d.Key("tab", "tab", "tab", "tab") })},
		{"apple form invalid", 4, on(rw, func(*uxEnv) tui.Screen {
			return NewAppleMDMPayloadsFormScreen(apple_mdm.Payload{Type: "t", Keys: []apple_mdm.Key{{Name: "N", Type: "integer", Presence: "required", Range: &apple_mdm.Range{Min: 1, Max: 3}}}})
		}, func(d *uxDriver) { d.Key("tab"); d.Type("99"); d.Key("ctrl+s") })},
		{"apple form plan", 2, on(rw, form, func(d *uxDriver) { t51Typed(d, "P", "S"); d.Key("ctrl+s") })},
		{"apple form discard", 2, on(rw, form, func(d *uxDriver) { d.Type("x"); d.Key("esc") })},
		{"apple form edit", 5, on(rw, func(*uxEnv) tui.Screen {
			return NewAppleMDMPayloadsFormScreenForEdit(apple_mdm.DecodedPolicy{PolicyID: "pol-1", PolicyName: "Corp", TemplateName: "custom_mdm_profile_darwin", Schema: p, Values: map[string]any{"SSID_STR": "Corp"}})
		}, nil)},
		{"apple form real wifi", 5, on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsFormScreen(wifi) }, func(d *uxDriver) { d.Key("tab", "tab", "tab", "tab", "tab") })},
		{"apple authoring name", 2, on(rw, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsAuthoringScreen(p) }, nil)},
		{"apple authoring errors", 3, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			uxSwap(e.t, &applePolicyAuthorEditor, func(path string) tea.Cmd {
				_ = os.WriteFile(path, []byte("bogus: : :\n"), 0o600)
				return func() tea.Msg { return applePolicyAuthorEditorMsg{} }
			})
			s := NewAppleMDMPayloadsAuthoringScreen(p)
			e.t.Cleanup(s.Dispose)
			return on(rw, func(*uxEnv) tui.Screen { return s }, func(d *uxDriver) { d.Key("enter"); d.Settle() })(e, w, h)
		}},
		{"apple authoring plan", 2, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			uxSwap(e.t, &applePolicyAuthorEditor, func(path string) tea.Cmd {
				_ = os.WriteFile(path, []byte("SSID_STR: Net\n"), 0o600)
				return func() tea.Msg { return applePolicyAuthorEditorMsg{} }
			})
			s := NewAppleMDMPayloadsAuthoringScreen(p)
			e.t.Cleanup(s.Dispose)
			return on(rw, func(*uxEnv) tui.Screen { return s }, func(d *uxDriver) { d.Key("enter"); d.Settle() })(e, w, h)
		}},
		{"apple multi-payload guard", 2, on(rw, func(*uxEnv) tui.Screen {
			return NewAppleMDMMultiPayloadGuardScreen(apple_mdm.DecodedPolicy{PolicyID: "pol-multi", PolicyName: "CIS bundle", IsMulti: true})
		}, nil)},
	}
}

// Names and IDs from the create response are tenant text: no control sequence
// may reach the success panel.
func TestT51CreateResponseIsSanitized(t *testing.T) {
	e := newUXEnv(t)
	t51Tenant(e)
	e.Net.On("POST", "/api/v2/policies", uxJSON(`{"id":"pol\u001b[31m-9","name":"evil\u001b]0;pwn\u0007 name"}`))
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	d := t51Open(e, s, t51Session(""), 80, 24)
	t51Typed(d, "P", "S")
	d.Key("ctrl+s", "y")
	d.Settle()
	v := d.View()
	if !strings.Contains(v, "Policy created") || strings.Contains(v, "\x1b[31m") || strings.Contains(v, "\x1b]") || strings.Contains(v, "\x07") {
		t.Fatalf("success panel:\n%q", v)
	}
}

// A decode that finishes after the operator cancelled or left must not push a screen.
func TestT51StaleDecodeDoesNotPush(t *testing.T) {
	s := policiesWith(t, policyRow{ID: "1", Name: "n", Template: "custom_mdm_profile_darwin"})
	s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	gen := s.drillGen
	s.Update(tea.KeyMsg{Type: tea.KeyEsc}) // cancel the decode
	if s.drilling {
		t.Fatal("esc should cancel the decode")
	}
	_, cmd := s.Update(decodePolicyMsg{gen: gen, decoded: apple_mdm.DecodedPolicy{IsMulti: true}})
	if cmd != nil {
		t.Fatal("a cancelled decode pushed a screen")
	}
}

// ctrl+e keeps its form-local meaning, and asks before dropping edited values.
func TestT51CtrlEAsksWhenDirty(t *testing.T) {
	s := NewAppleMDMPayloadsFormScreen(t51Payload())
	s.SetSession(t51Session(""))
	s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("draft")})
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if cmd != nil || !s.Confirming() {
		t.Fatal("a dirty form must ask before opening the editor")
	}
	_, cmd = s.Update(keyRune('y'))
	if cmd == nil {
		t.Fatal("confirming should open the editor")
	}
	rep, ok := cmd().(tui.ReplaceScreenMsg)
	if !ok {
		t.Fatalf("got %T, want ReplaceScreenMsg", cmd())
	}
	if _, ok := rep.Screen.(*AppleMDMPayloadsAuthoringScreen); !ok {
		t.Fatalf("ctrl+e opened %T", rep.Screen)
	}
}
