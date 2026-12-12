package screen

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// t58Policies builds n patch policies spread over macOS, Windows and Linux.
func t58Policies(n int) []json.RawMessage {
	tpl := []string{"software_update_preferences_darwin", "system_updates_windows", "system_update_ubuntu_linux"}
	var rows []json.RawMessage
	for i := 0; i < n; i++ {
		rows = append(rows, uxRaw(`{"id":"p%02d","name":"Policy %02d","template":{"name":%q}}`, i, i, tpl[i%3]))
	}
	return rows
}

func t58Patch(t *testing.T, rows []json.RawMessage, w, h int) (*uxDriver, *PatchPoliciesListScreen, *uxEnv) {
	t.Helper()
	e := newUXEnv(t)
	e.Net.On("GET", "/api/v2/policies", uxArray(rows))
	s := NewPatchPoliciesListScreen()
	return t58Mount(e, s, w, h, t58Sess("org-1")), s, e
}

// Moving through a grouped list never rests on a heading, and the focused row is
// always on screen, including when a heading is the last line that fits.
func TestT58PatchGroupedFocusAcrossHeaderAtBottom(t *testing.T) {
	for _, h := range []int{24, 14, 11} {
		d, s, _ := t58Patch(t, t58Policies(30), 80, h)
		seen := map[string]bool{}
		for step := 0; step < 40; step++ {
			row, ok := s.list.Selected()
			if !ok {
				t.Fatalf("h=%d step %d: focus rests on a heading", h, step)
			}
			seen[row.Name] = true
			if v := d.View(); !strings.Contains(v, row.Name) {
				t.Fatalf("h=%d step %d: focused row %q is off screen:\n%s", h, step, row.Name, v)
			}
			t58Fits(t, d)
			d.Key("j")
		}
		if len(seen) != 30 {
			t.Errorf("h=%d: j reached %d of 30 rows", h, len(seen))
		}
		for step := 0; step < 40; step++ { // and back up across every heading
			row, ok := s.list.Selected()
			if !ok || !strings.Contains(d.View(), row.Name) {
				t.Fatalf("h=%d: up step %d lost focus (%v)", h, step, ok)
			}
			d.Key("k")
		}
		d.Key("G")
		if row, _ := s.list.Selected(); !strings.Contains(d.View(), row.Name) {
			t.Fatalf("G left the last row off screen")
		}
	}
}

func TestT58PatchStatesAndDetail(t *testing.T) {
	// empty tenant: guided, with only refresh
	d, s, _ := t58Patch(t, nil, 80, 24)
	if v := d.View(); !strings.Contains(v, "No OS-update policies") || !strings.Contains(v, "system_updates_windows") {
		t.Fatalf("empty:\n%s", v)
	}
	if h := hints(s.Bindings()); h != "r:refresh" {
		t.Errorf("empty-state hints = %q", h)
	}
	t58Fits(t, d)

	// a failed load is not an empty tenant
	e := newUXEnv(t)
	e.Net.On("GET", "/api/v2/policies", uxStatus(http.StatusNotFound, `{"message":"gone"}`))
	d = t58Mount(e, NewPatchPoliciesListScreen(), 80, 24, t58Sess("org-1"))
	if v := d.View(); !strings.Contains(v, "Not found (HTTP 404)") || strings.Contains(v, "No OS-update policies") {
		t.Fatalf("404:\n%s", v)
	}

	// Enter opens the nested detail; a long body scrolls in measured pages.
	e = newUXEnv(t)
	e.Net.On("GET", "/api/v2/policies", uxArray(t58Policies(3)))
	var vals []string
	for i := 0; i < 60; i++ {
		vals = append(vals, fmt.Sprintf(`{"configFieldName":"field_%02d","value":"value %02d"}`, i, i))
	}
	e.Net.On("GET", "/api/v2/policies/p00", uxJSON(`{"id":"p00","values":[`+strings.Join(vals, ",")+`]}`))
	d = t58Mount(e, NewPatchPoliciesListScreen(), 80, 24, t58Sess("org-1"))
	d.Key("enter")
	d.Settle()
	top := d.View()
	if !strings.Contains(top, "field_00") || strings.Contains(top, "field_59") || !strings.Contains(top, "lines 1-") {
		t.Fatalf("detail top:\n%s", top)
	}
	t58Fits(t, d)
	d.Key("pgdown")
	if d.View() == top {
		t.Fatal("pgdn did not scroll")
	}
	d.Key("G")
	end := d.View()
	if !strings.Contains(end, "field_59") || strings.Contains(end, "field_00") {
		t.Fatalf("G should show the end:\n%s", end)
	}
	t58Fits(t, d)
	d.Key("g")
	if d.View() != top {
		t.Fatalf("g should return to the top:\n%s\n---\n%s", d.View(), top)
	}
	d.Key("j")
	if d.View() == top {
		t.Fatal("j did not scroll one line")
	}
	d.Key("esc")
	d.Settle()
	if !strings.Contains(d.View(), "OS-update policies") {
		t.Fatalf("esc should return to the list:\n%s", d.View())
	}
}

func t58Dirs(t *testing.T, h uxHandler, w, ht int) (*uxDriver, *DirectoriesListScreen) {
	t.Helper()
	e := newUXEnv(t)
	e.Net.On("GET", "/api/v2/directories", h)
	s := NewDirectoriesListScreen()
	return t58Mount(e, s, w, ht, t58Sess("org-1")), s
}

// unknown (nothing reported) is neither ok nor empty; empty is a successful
// answer with no integrations; a failed read is neither.
func TestT58DirectoryHealthUnknownVsEmpty(t *testing.T) {
	d, s := t58Dirs(t, uxArray([]json.RawMessage{
		uxRaw(`{"id":"d1","name":"Corp LDAP","type":"ldap"}`),
		uxRaw(`{"id":"d2","name":"Workspace","type":"g_suite","oAuthStatus":{}}`),
		uxRaw(`{"id":"d3","name":"Broken","type":"office_365","oAuthStatus":{"error":"invalid_grant","errorMessage":"expired"}}`),
	}), 100, 24)
	v := d.View()
	for _, want := range []string{"3 integrations " + style.Glyphs().Dash + " 1 with OAuth errors, 1 health unknown", "unknown", "ok", "error: invalid_grant"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "all healthy") {
		t.Errorf("a tenant with an unknown and an error is not all healthy:\n%s", v)
	}
	s.list.Select("d1")
	d.Key("enter")
	d.Settle()
	if dv := d.View(); !strings.Contains(dv, "unknown") || strings.Contains(dv, "Health: ok") || !strings.Contains(dv, "reported no OAuth status") {
		t.Fatalf("detail must explain unknown:\n%s", dv)
	}

	// Empty: a real, successful, zero answer.
	d, _ = t58Dirs(t, uxArray(nil), 80, 24)
	if v := d.View(); !strings.Contains(v, "No directory integrations found") || strings.Contains(v, "health unknown") {
		t.Fatalf("empty:\n%s", v)
	}
	// Failed: says so, and does not claim there are none.
	d, _ = t58Dirs(t, uxStatus(http.StatusInternalServerError, `{"message":"boom"}`), 80, 24)
	if v := d.View(); strings.Contains(v, "No directory integrations") || strings.Contains(v, "0 integrations") || !strings.Contains(v, "HTTP 500") {
		t.Fatalf("failure:\n%s", v)
	}
}

func TestT58DirectoryUnconfigured404IsNamedAndRetries(t *testing.T) {
	calls := 0
	d, s := t58Dirs(t, func(*http.Request, []byte) (int, string) {
		calls++
		if calls == 1 {
			return http.StatusNotFound, `{"message":"nope"}`
		}
		return http.StatusOK, `[{"id":"d1","name":"Workspace","type":"g_suite","oAuthStatus":{}}]`
	}, 80, 24)
	if v := d.View(); !strings.Contains(v, "not configured (HTTP 404)") || !strings.Contains(v, "r retry") {
		t.Fatalf("404 must be named:\n%s", v)
	}
	if h := hints(s.Bindings()); h != "r:retry" {
		t.Errorf("hints = %q", h)
	}
	d.Key("r")
	d.Settle()
	if !strings.Contains(d.View(), "Workspace") || calls != 2 {
		t.Fatalf("retry should load (calls=%d):\n%s", calls, d.View())
	}
	// 403 reads as a permission problem
	d, _ = t58Dirs(t, uxStatus(http.StatusForbidden, `{"message":"no"}`), 80, 24)
	if v := d.View(); !strings.Contains(v, "Permission denied (HTTP 403)") {
		t.Fatalf("403:\n%s", v)
	}
}

func TestT58DirectoryFilterIsTextAndDetailScrolls(t *testing.T) {
	big := map[string]any{"id": "d1", "name": "Big", "type": "office_365"}
	for i := 0; i < 80; i++ {
		big[fmt.Sprintf("field_%02d", i)] = "value"
	}
	raw, _ := json.Marshal(big)
	d, s := t58Dirs(t, uxArray([]json.RawMessage{raw, uxRaw(`{"id":"d2","name":"Other","type":"ldap"}`)}), 80, 24)
	d.Key("/")
	d.Type("q?Hj")
	if d.Quit() || s.list.Filter() != "q?Hj" || strings.Contains(d.View(), "Keyboard Shortcuts") {
		t.Fatalf("filter text %q quit=%v", s.list.Filter(), d.Quit())
	}
	d.Key("esc", "esc")
	d.Key("enter")
	d.Settle()
	top := d.View()
	if !strings.Contains(top, "Raw fields") || !strings.Contains(top, "lines 1-") {
		t.Fatalf("detail:\n%s", top)
	}
	t58Fits(t, d)
	d.Key("G")
	if end := d.View(); !strings.Contains(end, "field_79") || end == top {
		t.Fatalf("G should reach the end:\n%s", end)
	}
	t58Fits(t, d)
	d.Key("esc")
	d.Settle()
	if !strings.Contains(d.View(), "Other") {
		t.Fatalf("esc returns to the list:\n%s", d.View())
	}
}

// Every server string is sanitized before it is drawn, and secrets are not drawn.
func TestT58SanitizedAndRedacted(t *testing.T) {
	evil := "\x1b]0;pwned\x07\x1b[31mred\x1b[0m\u202eevil"
	bad := func(t *testing.T, name, v string) {
		t.Helper()
		if strings.ContainsAny(v, "\x1b\x07\u202e") {
			t.Errorf("%s: control or bidi characters reached the screen: %q", name, v)
		}
	}
	// directories: name, type, error text, raw fields
	dirRaw, _ := json.Marshal(map[string]any{"id": "d1", "name": evil, "type": evil,
		"oAuthStatus": map[string]any{"error": evil, "errorMessage": evil}, "clientSecret": "PLANTED-DIR-SECRET", "note": evil})
	d, _ := t58Dirs(t, uxArray([]json.RawMessage{dirRaw}), 120, 40)
	bad(t, "directories", d.View())
	d.Key("enter")
	d.Settle()
	dv := d.View()
	bad(t, "directory detail", dv)
	if strings.Contains(dv, "PLANTED-DIR-SECRET") {
		t.Errorf("a secret reached the directory detail:\n%s", dv)
	}

	// patch list and detail
	e := newUXEnv(t)
	nameJSON, _ := json.Marshal(evil)
	e.Net.On("GET", "/api/v2/policies", uxArray([]json.RawMessage{uxRaw(`{"id":"p1","name":%s,"template":{"name":"system_updates_windows"}}`, nameJSON)}))
	e.Net.On("GET", "/api/v2/policies/p1", uxJSON(fmt.Sprintf(`{"values":[{"configFieldName":%s,"value":%s}]}`, nameJSON, nameJSON)))
	d = t58Mount(e, NewPatchPoliciesListScreen(), 100, 30, t58Sess("org-1"))
	bad(t, "patch list", d.View())
	d.Key("enter")
	d.Settle()
	bad(t, "patch detail", d.View())

	// device settings: an OS family from the server
	dev := &t58Device{signIn: strings.Replace(t58SignIn, "WINDOWS", evil, 1)}
	d, _, _ = t58Device1(t, dev, t58Sess("org-1"), 100, 30)
	bad(t, "device settings", d.View())
	d.Key(" ", "ctrl+s")
	bad(t, "device settings plan", d.View())

	// password policy: org name, extra key and value, group policy name
	settings := fmt.Sprintf(`{"id":"org-1","displayName":%s,"settings":{"passwordPolicy":{"minLength":8,%s:%s}}}`, nameJSON, nameJSON, nameJSON)
	o := &t58Org{list: fmt.Sprintf(`{"results":[{"id":"org-1","displayName":%s}]}`, nameJSON), orgs: map[string]string{"org-1": settings},
		groups: uxJSON(fmt.Sprintf(`{"results":[{"objectId":"g1","name":%s,"precedence":1,"groupCount":1}]}`, nameJSON))}
	d, _, _ = t58Password(t, o, t58Sess("org-1"), 100, 40)
	bad(t, "password policy", d.View())
	d.Key("down", "enter", "backspace")
	d.Type("9")
	d.Key("enter", "ctrl+s")
	bad(t, "password policy plan", d.View())
}

// The screen titles are the Home labels, so the breadcrumb agrees with the menu.
func TestT58TitlesMatchHomeLabels(t *testing.T) {
	reg := tui.RegistryByKey()
	for key, s := range map[string]tui.Screen{
		"directories":       NewDirectoriesListScreen(),
		"patch-management":  NewPatchPoliciesListScreen(),
		"device-settings":   NewDeviceSettingsScreen(),
		"password-policies": NewPasswordPolicyScreen(),
		"system-insights":   NewTablePickerScreen(reg["system-insights"], tui.SystemInsightsTables),
	} {
		if got, want := s.Title(), reg[key].DisplayName; got != want {
			t.Errorf("%s: title %q, Home label %q", key, got, want)
		}
	}
}

// Fixed 80x24: nothing overflows, in any state of the five screens.
func TestT58NoOverflowAt80x24(t *testing.T) {
	d, _, _ := t58Patch(t, t58Policies(40), 80, 24)
	t58Fits(t, d)
	d, _ = t58Dirs(t, uxArray([]json.RawMessage{uxRaw(`{"id":"d1","name":"Workspace with a rather long display name indeed","type":"g_suite","oAuthStatus":{"error":"invalid_grant","errorMessage":"a very long message that cannot possibly fit on one eighty column line"}}`)}), 80, 24)
	t58Fits(t, d)
	for _, o := range []*t58Org{{}, {groups: uxJSON(`{"results":[{"objectId":"a","name":"A","precedence":1,"groupCount":1},{"objectId":"b","name":"B","precedence":2,"groupCount":3}]}`)}} {
		d, _, _ := t58Password(t, o, t58Sess("org-1"), 80, 24)
		t58Fits(t, d)
		for i := 0; i < 30; i++ {
			d.Key("j")
		}
		t58Fits(t, d)
		d.Key("k", " ", "ctrl+s")
		t58Fits(t, d)
	}
	d, _, _ = t58Device1(t, &t58Device{}, t58Sess("org-1"), 80, 24)
	t58Fits(t, d)
	d.Key(" ", "ctrl+s")
	t58Fits(t, d)
}
