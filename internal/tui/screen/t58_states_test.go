package screen

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// t58States are the states of the five screens, for the "every advertised key
// reacts" probe. min guards against a probe that presses nothing.
func t58States() []t36State {
	rw := func() *session.Session { return t58Sess("org-1") }
	ro := func() *session.Session { return t26Session("read_only") }
	push := func(setup func(e *uxEnv), mk func() tui.Screen, sess func() *session.Session, keys ...string) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			if setup != nil {
				setup(e)
			}
			s := mk()
			d := t58Mount(e, s, w, h, sess())
			for _, k := range keys {
				d.Key(k)
				d.Settle()
			}
			return d, s
		}
	}
	dirs := func(e *uxEnv) {
		e.Net.On("GET", "/api/v2/directories", uxArray([]json.RawMessage{
			uxRaw(`{"id":"d1","name":"Corp LDAP","type":"ldap"}`),
			uxRaw(`{"id":"d3","name":"Broken","type":"office_365","oAuthStatus":{"error":"invalid_grant"}}`)}))
	}
	patch := func(e *uxEnv) {
		e.Net.On("GET", "/api/v2/policies", uxArray(t58Policies(12)))
		var vals []string
		for i := 0; i < 40; i++ {
			vals = append(vals, fmt.Sprintf(`{"configFieldName":"field_%02d","value":"value %02d"}`, i, i))
		}
		e.Net.On("GET", "/api/v2/policies/p00", uxJSON(`{"values":[`+strings.Join(vals, ",")+`]}`))
	}
	device := func(e *uxEnv) { t58DeviceRoutes(e, &t58Device{}) }
	org := func(groups uxHandler) func(e *uxEnv) {
		return func(e *uxEnv) { t58OrgRoutes(e, &t58Org{groups: groups}) }
	}
	grp := uxJSON(`{"results":[{"objectId":"g1","name":"Everyone","precedence":1,"default":true,"groupCount":2}]}`)
	tables := func() tui.Screen {
		return NewTablePickerScreen(tui.RegistryByKey()["system-insights"], tui.SystemInsightsTables)
	}
	return []t36State{
		{"t58 tables", 5, push(nil, tables, rw)},
		{"t58 tables filtering", 3, push(nil, tables, rw, "/")},
		{"t58 tables filter typed", 4, push(nil, tables, rw, "/", "a", "l")},
		{"t58 tables filter one match", 3, push(nil, tables, rw, "/", "b", "a", "t", "t")},
		{"t58 directories", 4, push(dirs, func() tui.Screen { return NewDirectoriesListScreen() }, rw)},
		{"t58 directories filtering", 2, push(dirs, func() tui.Screen { return NewDirectoriesListScreen() }, rw, "/")},
		{"t58 tables no match", 2, push(nil, tables, rw, "/", "z", "z", "z")},
		{"t58 directories no match", 2, push(dirs, func() tui.Screen { return NewDirectoriesListScreen() }, rw, "/", "z", "z", "z")},
		{"t58 patch no match", 2, push(patch, func() tui.Screen { return NewPatchPoliciesListScreen() }, rw, "/", "z", "z", "z")},
		{"t58 directories error", 1, push(func(e *uxEnv) { e.Net.On("GET", "/api/v2/directories", uxStatus(http.StatusNotFound, `{}`)) }, func() tui.Screen { return NewDirectoriesListScreen() }, rw)},
		{"t58 directories empty", 1, push(func(e *uxEnv) { e.Net.On("GET", "/api/v2/directories", uxArray(nil)) }, func() tui.Screen { return NewDirectoriesListScreen() }, rw)},
		{"t58 directory detail", 2, push(dirs, func() tui.Screen {
			return NewDirectoryDetailScreen(directoryRow{ID: "d3", Name: "Broken", Type: "office_365", Health: "error: invalid_grant", Raw: map[string]any{"id": "d3", "type": "office_365"}})
		}, rw)},
		{"t58 directory detail long", 4, push(nil, func() tui.Screen {
			raw := map[string]any{}
			for i := 0; i < 60; i++ {
				raw[fmt.Sprintf("field_%02d", i)] = "value"
			}
			return NewDirectoryDetailScreen(directoryRow{ID: "d1", Name: "Big", Type: "ldap", Health: directoryHealthUnknown, Raw: raw})
		}, rw)},
		{"t58 patch", 4, push(patch, func() tui.Screen { return NewPatchPoliciesListScreen() }, rw)},
		{"t58 patch empty", 1, push(func(e *uxEnv) { e.Net.On("GET", "/api/v2/policies", uxArray(nil)) }, func() tui.Screen { return NewPatchPoliciesListScreen() }, rw)},
		{"t58 patch error", 1, push(func(e *uxEnv) { e.Net.On("GET", "/api/v2/policies", uxStatus(http.StatusForbidden, `{}`)) }, func() tui.Screen { return NewPatchPoliciesListScreen() }, rw)},
		{"t58 patch detail", 2, push(patch, func() tui.Screen {
			return NewPatchPolicyDetailScreen(patchPolicyRow{ID: "p00", Name: "Policy 00", Template: "system_update_darwin", OS: "macOS"})
		}, rw)},
		{"t58 device", 5, push(device, func() tui.Screen { return NewDeviceSettingsScreen() }, rw)},
		{"t58 device edited", 5, push(device, func() tui.Screen { return NewDeviceSettingsScreen() }, rw, " ")},
		{"t58 device plan", 2, push(device, func() tui.Screen { return NewDeviceSettingsScreen() }, rw, " ", "ctrl+s")},
		{"t58 device discard", 2, push(device, func() tui.Screen { return NewDeviceSettingsScreen() }, rw, " ", "esc")},
		{"t58 device read_only", 3, push(device, func() tui.Screen { return NewDeviceSettingsScreen() }, ro)},
		{"t58 device error", 1, push(nil, func() tui.Screen { return NewDeviceSettingsScreen() }, rw)},
		{"t58 password", 6, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, rw)},
		{"t58 password number row", 6, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, rw, "down")},
		{"t58 password editing", 2, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, rw, "down", "enter")},
		{"t58 password edited", 6, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, rw, " ")},
		{"t58 password plan", 2, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, rw, " ", "ctrl+s")},
		{"t58 password read_only", 4, push(org(grp), func() tui.Screen { return NewPasswordPolicyScreen() }, ro)},
		{"t58 password error", 1, push(func(e *uxEnv) { e.Net.On("GET", "/api/organizations", uxStatus(http.StatusForbidden, `{}`)) }, func() tui.Screen { return NewPasswordPolicyScreen() }, rw)},
	}
}

// Every key one of these states advertises, in the footer or in its bindings,
// does something at 80x24 and at a roomier size.
func TestT58EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t58States() {
		for _, size := range [][2]int{{80, 24}, {100, 30}} {
			t.Run(fmt.Sprintf("%s/%dx%d", st.name, size[0], size[1]), func(t *testing.T) {
				keys := t36PressAll(t, st, size[0], size[1])
				t.Logf("pressed %v", keys)
			})
		}
	}
}
