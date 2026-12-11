package screen

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// t58Sess is a writable session (every write path is "mutating") on orgID.
func t58Sess(orgID string) *session.Session {
	return session.New(session.Options{Profile: "ops", OrgID: orgID, Lookup: func(string) (string, bool) { return "mutating", true }})
}

// t58Mount registers nothing: routes the test needs must already be on e.Net,
// because the first registration for a path wins.
func t58Mount(e *uxEnv, s tui.Screen, w, h int, sess *session.Session) *uxDriver {
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, sess)
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	return d
}

// t58Fits fails when the frame overflows its terminal in either direction.
func t58Fits(t *testing.T, d *uxDriver) {
	t.Helper()
	if fl := d.Frame().Flags(); len(fl) > 0 {
		t.Errorf("frame problems %v at %dx%d:\n%s", fl, d.w, d.h, d.View())
	}
}

// t58Writes records every non-GET request body.
type t58Writes struct {
	mu     sync.Mutex
	bodies [][]byte
	paths  []string
}

func (w *t58Writes) add(path string, body []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bodies = append(w.bodies, body)
	w.paths = append(w.paths, path)
}

func (w *t58Writes) n() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.bodies) }

// t58Device is a stateful pair of device-settings singletons.
type t58Device struct {
	t58Writes
	signIn   string // the sign-in body the server returns
	sync     string
	failSync bool
	onRead   func() // runs before every GET (to simulate a concurrent change)
}

const t58SignIn = `{"organizationObjectId":"org-1","settings":[` +
	`{"osFamily":"WINDOWS","enabled":true,"defaultPermission":"STANDARD","futureFlag":"keep-me"},` +
	`{"osFamily":"MACOS","enabled":true,"defaultPermission":"STANDARD"}]}`

func t58DeviceRoutes(e *uxEnv, d *t58Device) {
	if d.signIn == "" {
		d.signIn = t58SignIn
	}
	if d.sync == "" {
		d.sync = `{"enabled":true}`
	}
	read := func(body *string) uxHandler {
		return func(*http.Request, []byte) (int, string) {
			if d.onRead != nil {
				d.onRead()
			}
			return http.StatusOK, *body
		}
	}
	e.Net.On("GET", "/api/v2/devices/settings/signinwithjumpcloud", read(&d.signIn))
	e.Net.On("GET", "/api/v2/devices/settings/defaultpasswordsync", read(&d.sync))
	e.Net.On("PUT", "/api/v2/devices/settings/signinwithjumpcloud", func(r *http.Request, b []byte) (int, string) {
		d.add(r.URL.Path, b)
		var in struct {
			Settings json.RawMessage `json:"settings"`
		}
		_ = json.Unmarshal(b, &in)
		d.signIn = `{"organizationObjectId":"org-1","settings":` + string(in.Settings) + `}`
		return http.StatusNoContent, ``
	})
	e.Net.On("PUT", "/api/v2/devices/settings/defaultpasswordsync", func(r *http.Request, b []byte) (int, string) {
		d.add(r.URL.Path, b)
		if d.failSync {
			return http.StatusInternalServerError, `{"message":"boom"}`
		}
		d.sync = string(b)
		return http.StatusNoContent, ``
	})
}

// t58Org is a stateful V1 organizations API.
type t58Org struct {
	t58Writes
	list    string            // GET /organizations
	orgs    map[string]string // id -> GET /organizations/{id} body
	reads   []string
	groups  uxHandler
	onRead  func()
	readsMu sync.Mutex
}

const t58OrgSettings = `{"id":"org-1","displayName":"Acme","settings":{` +
	`"newSystemUserStateDefaults":{"applicationImport":"ACTIVATED"},` +
	`"legacyBlob":"PLANTED-SECRET-VALUE",` +
	`"passwordPolicy":{"enableMinLength":true,"minLength":8,"needsLowercase":false,` +
	`"maxLoginAttempts":6,"futureKnob":5,"effectiveDate":"2023-05-03T09:23:50.046Z"}}}`

func t58OrgRoutes(e *uxEnv, o *t58Org) {
	if o.list == "" {
		o.list = `{"totalCount":1,"results":[{"id":"org-1","displayName":"Acme"}]}`
	}
	if o.orgs == nil {
		o.orgs = map[string]string{"org-1": t58OrgSettings}
	}
	e.Net.On("GET", "/api/organizations", func(*http.Request, []byte) (int, string) { return http.StatusOK, o.list })
	for id := range o.orgs {
		id := id
		e.Net.On("GET", "/api/organizations/"+id, func(*http.Request, []byte) (int, string) {
			o.readsMu.Lock()
			o.reads = append(o.reads, id)
			o.readsMu.Unlock()
			if o.onRead != nil {
				o.onRead()
			}
			return http.StatusOK, o.orgs[id]
		})
		e.Net.On("PUT", "/api/organizations/"+id, func(r *http.Request, b []byte) (int, string) {
			o.add(r.URL.Path, b)
			var in struct {
				Settings json.RawMessage `json:"settings"`
			}
			_ = json.Unmarshal(b, &in)
			o.orgs[id] = fmt.Sprintf(`{"id":%q,"displayName":"Acme","settings":%s}`, id, in.Settings)
			return http.StatusOK, string(b)
		})
	}
	if o.groups == nil {
		o.groups = uxJSON(`{"results":[]}`)
	}
	e.Net.On("GET", "/api/v2/passwordpolicies", o.groups)
}

func t58Body(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("body %q: %v", b, err)
	}
	return m
}
