package cmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	tuifetch "github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/screen"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// ---- fixture: temp config, fake transport, fake terminal ---------------------

const t61Config = `active_profile: a
profiles:
  a:
    api_key: keya
    org_id: org-a
  b:
    api_key: keyb
    org_id: org-b
    auth_profile_role: read_only
  c:
    api_key: keyc
  d: {}
`

type t61Env struct {
	t    *testing.T
	path string
	orig []byte
	mu   sync.Mutex
	log  []string
	// hook may answer a request itself (ok=true). It runs after the request is logged.
	hook func(profile string, r *http.Request) (*http.Response, error, bool)
	// orgs is what /organizations returns per profile.
	orgs map[string]string
}

type t61RT func(*http.Request) (*http.Response, error)

func (f t61RT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newT61Env(t *testing.T) *t61Env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("JC_CONFIG", filepath.Join(dir, "config.yaml"))
	for _, k := range []string{"JC_PROFILE", "JC_API_KEY", "JC_ORG_ID", "JC_REGION", "JC_API_BASE_URL", "JC_API_V2_BASE_URL", "JC_INSIGHTS_BASE_URL", "JC_OAUTH_TOKEN_URL", "NO_COLOR"} {
		t.Setenv(k, "")
	}
	e := &t61Env{t: t, path: filepath.Join(dir, "config.yaml"), orgs: map[string]string{
		"a": `{"results":[{"_id":"org-a","displayName":"Org A"}]}`,
		"b": `{"results":[{"_id":"org-b","displayName":"Org B"}]}`,
		"c": `{"results":[{"_id":"x1","displayName":"X1"},{"_id":"x2","displayName":"X2"}]}`,
	}}
	if err := os.WriteFile(e.path, []byte(t61Config), 0o600); err != nil {
		t.Fatal(err)
	}
	e.orig = []byte(t61Config)
	viper.Reset()
	if err := config.Init(); err != nil {
		t.Fatal(err)
	}

	oldV1, oldV2, oldIns := tuiV1Factory, tuiV2Factory, tuiInsightsFactory
	oldAuth, oldProbe, oldTimeout, oldActive := tuiResolveAuth, tuiOrgProbe, tuiSwitchTimeout, tuiRecipeActive
	t.Cleanup(func() {
		tuiV1Factory, tuiV2Factory, tuiInsightsFactory = oldV1, oldV2, oldIns
		tuiResolveAuth, tuiOrgProbe, tuiSwitchTimeout, tuiRecipeActive = oldAuth, oldProbe, oldTimeout, oldActive
		screen.RecipeStepRunner, screen.RecipeDispatcher = nil, nil
		lastTUISession.Store(nil)
		viper.Reset()
	})
	// Clients are built while a profile is active; each remembers which one.
	client := func() *api.Client {
		profile := config.ActiveProfile()
		return &api.Client{BaseURL: "http://fake", HTTP: &http.Client{Transport: t61RT(func(r *http.Request) (*http.Response, error) { return e.serve(profile, r) })}}
	}
	tuiV1Factory = func() (*api.V1Client, error) { return &api.V1Client{Client: client()}, nil }
	tuiV2Factory = func() (*api.V2Client, error) { return &api.V2Client{Client: client()}, nil }
	tuiInsightsFactory = func() (*api.InsightsClient, error) { return &api.InsightsClient{Client: client()}, nil }
	tuiResolveAuth = func(api.Hint) api.ResolvedAuth { return api.ResolvedAuth{Source: "profile config (plaintext)"} }
	tuiOrgProbe = func() (int, error) { t.Fatal("org probe reached the network seam unexpectedly"); return 0, nil }
	tuiRecipeActive = func() (string, bool) { return "", false }
	tuiSwitchTimeout = 2 * time.Second
	return e
}

func (e *t61Env) serve(profile string, r *http.Request) (*http.Response, error) {
	e.mu.Lock()
	e.log = append(e.log, profile+" "+r.Method+" "+r.URL.Path)
	hook := e.hook
	e.mu.Unlock()
	if hook != nil {
		if resp, err, ok := hook(profile, r); ok {
			return resp, err
		}
	}
	body := `{"results":[],"totalCount":0}`
	if r.URL.Path == "/organizations" {
		body = e.orgs[profile]
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: readCloser(body)}, nil
}

func (e *t61Env) requests() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.log...)
}

func (e *t61Env) count(prefix string) int {
	n := 0
	for _, l := range e.requests() {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func (e *t61Env) assertConfigUntouched() {
	e.t.Helper()
	got, err := os.ReadFile(e.path)
	if err != nil || string(got) != string(e.orig) {
		e.t.Fatalf("the persistent config changed (err=%v):\n%s", err, got)
	}
}

type t61Body struct{ *strings.Reader }

func (t61Body) Close() error      { return nil }
func readCloser(s string) t61Body { return t61Body{strings.NewReader(s)} }

// blockUntilCancelled is a hook that holds matching requests until their context ends.
func blockUntilCancelled(method string) func(string, *http.Request) (*http.Response, error, bool) {
	return func(_ string, r *http.Request) (*http.Response, error, bool) {
		if r.Method != method {
			return nil, nil, false
		}
		<-r.Context().Done()
		return nil, r.Context().Err(), true
	}
}

// ---- a minimal event loop over one App ---------------------------------------

type t61Loop struct {
	t    *testing.T
	app  *tui.App
	quit bool
}

func newT61Loop(t *testing.T, app *tui.App) *t61Loop {
	l := &t61Loop{t: t, app: app}
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return l
}

// run executes commands the way the runtime would, feeding results back. A
// command still running after a short wait is a timer or a held request: it is
// left to finish on its own.
func (l *t61Loop) run(cmds ...tea.Cmd) {
	queue := cmds
	for i := 0; i < 400 && len(queue) > 0; i++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(200 * time.Millisecond):
			continue
		}
		queue = append(queue, l.deliver(msg)...)
	}
}

func (l *t61Loop) deliver(msg tea.Msg) []tea.Cmd {
	switch m := msg.(type) {
	case nil:
		return nil
	case tea.QuitMsg:
		l.quit = true
		return nil
	case tea.BatchMsg:
		return m
	}
	if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && reflect.TypeOf(msg).Name() == "sequenceMsg" {
		var cmds []tea.Cmd
		for i := 0; i < v.Len(); i++ {
			cmds = append(cmds, v.Index(i).Interface().(tea.Cmd))
		}
		return cmds
	}
	_, cmd := l.app.Update(msg)
	return []tea.Cmd{cmd}
}

func (l *t61Loop) key(names ...string) {
	for _, n := range names {
		var k tea.KeyMsg
		switch n {
		case "enter":
			k = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			k = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			k = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			k = tea.KeyMsg{Type: tea.KeyUp}
		default:
			k = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(n)}
		}
		_, cmd := l.app.Update(k)
		l.run(cmd)
	}
}

func (l *t61Loop) typ(s string) {
	for _, r := range s {
		l.key(string(r))
	}
}

func (l *t61Loop) view() string { return l.app.View() }

// runs drives runTUILoop with one scripted function per session.
func t61Sessions(t *testing.T, scripts ...func(l *t61Loop, sess *session.Session)) {
	t.Helper()
	n := 0
	err := runTUILoop(func(app *tui.App) error {
		if n >= len(scripts) {
			t.Fatalf("an unexpected session %d started", n+1)
		}
		l := newT61Loop(t, app)
		scripts[n](l, lastTUISession.Load())
		n++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != len(scripts) {
		t.Fatalf("%d of %d sessions ran", n, len(scripts))
	}
}

// ---- A to B to A ---------------------------------------------------------------

func TestT61SwitchAtoBtoAReassemblesEverythingAndNeverLeaksAcrossSessions(t *testing.T) {
	e := newT61Env(t)
	var (
		lateList, lateDelete tea.Msg
		lateInit             tea.Cmd
		replayDelete         tea.Cmd
		cacheA               interface{}
		epochA               uint64
		marker               int
	)
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) { // session A: read-write
			if a.Profile() != "a" || a.OrgID() != "org-a" || !a.Writable() {
				t.Fatalf("A = %s/%s writable=%v", a.Profile(), a.OrgID(), a.Writable())
			}
			epochA, cacheA = a.Epoch(), a.Fetcher().Cache
			initCmd := l.app.Init()
			l.run(initCmd)
			if !strings.Contains(l.view(), "Org A") {
				t.Fatalf("A header:\n%s", l.view())
			}
			// Warm A's cache.
			l.run(a.Fetcher().FetchV1List("users", "/systemusers", api.ListOptions{}, 1))
			if _, ok := a.Fetcher().Cache.Get("anything"); ok {
				t.Fatal("cache should be empty for unknown keys")
			}
			// Work still in flight when the switch commits: a read, an authorized delete.
			e.mu.Lock()
			e.hook = func(p string, r *http.Request) (*http.Response, error, bool) {
				if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/slow") || r.Method == http.MethodDelete {
					<-r.Context().Done()
					return nil, r.Context().Err(), true
				}
				return nil, nil, false
			}
			e.mu.Unlock()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); lateList = a.Fetcher().FetchV1List("slow", "/slow", api.ListOptions{}, 7)() }()
			replayDelete = a.Fetcher().DeleteV1("users", "/systemusers", "u1", 8, func() error { return nil })
			go func() { defer wg.Done(); lateDelete = replayDelete() }()
			for e.count("a DELETE") == 0 || e.count("a GET /slow") == 0 {
				time.Sleep(5 * time.Millisecond)
			}
			// Pending result of A's header lookup, executed only after the switch.
			lateInit = initCmd
			// P, down to b, enter.
			l.key("P")
			if !strings.Contains(l.view(), "Switch profile") || !strings.Contains(l.view(), "Org      org-a") {
				t.Fatalf("switcher not open:\n%s", l.view())
			}
			l.key("down")
			if v := l.view(); !strings.Contains(v, "Role     read-only") || !strings.Contains(v, "Org      org-b") || !strings.Contains(v, "Region   us") {
				t.Fatalf("preview of b:\n%s", v)
			}
			l.key("enter")
			wg.Wait() // the switch cancelled and joined both
			if !l.quit {
				t.Fatalf("switch did not end the program:\n%s", l.view())
			}
			marker = len(e.requests())
		},
		func(l *t61Loop, b *session.Session) { // session B: read-only, fresh everything
			if b.Profile() != "b" || b.OrgID() != "org-b" || b.Role() != "read_only" || b.Writable() {
				t.Fatalf("B = %s/%s/%s writable=%v", b.Profile(), b.OrgID(), b.Role(), b.Writable())
			}
			if b.Epoch() == epochA || b.Fetcher().Cache == cacheA || b.Fetcher().Identity().Profile != "b" {
				t.Fatal("B shares A's epoch, cache or identity")
			}
			if config.ActiveProfile() != "b" {
				t.Fatalf("active profile = %s", config.ActiveProfile())
			}
			l.run(l.app.Init())
			v := l.view()
			if !strings.Contains(v, "Org B") || !strings.Contains(v, "READ-ONLY") || strings.Contains(v, "Org A") || !strings.Contains(v, "Switched to profile b") {
				t.Fatalf("B header:\n%s", v)
			}
			// A's late results (cancelled list, cancelled delete, the header lookup) land on B and change nothing.
			before := l.view()
			for _, m := range []tea.Msg{lateList, lateDelete} {
				l.run(func() tea.Msg { return m })
			}
			l.run(lateInit)
			if got := l.view(); got != before || !strings.Contains(got, "Org B") {
				t.Fatalf("a late message of A changed B:\n%s", got)
			}
			if r, ok := lateDelete.(tuifetch.MutationResultMsg); !ok || r.Err == nil {
				t.Fatalf("A's in-flight delete was not cancelled: %#v", lateDelete)
			}
			// A's authorized delete cannot be replayed: the old session's gate is closed.
			if r, ok := replayDelete().(tuifetch.MutationResultMsg); !ok || !errors.Is(r.Err, session.ErrGateClosed) {
				t.Fatalf("replayed delete = %#v", r)
			}
			// P back to a (read-only to read-write).
			l.key("P", "up", "enter")
			if !l.quit {
				t.Fatalf("switch back did not end the program:\n%s", l.view())
			}
		},
		func(l *t61Loop, a2 *session.Session) {
			if a2.Profile() != "a" || !a2.Writable() || a2.Epoch() == epochA || a2.Fetcher().Cache == cacheA {
				t.Fatalf("A again = %s writable=%v", a2.Profile(), a2.Writable())
			}
			l.run(l.app.Init())
			if v := l.view(); !strings.Contains(v, "Org A") || strings.Contains(v, "READ-ONLY") || !strings.Contains(v, "Switched to profile a") {
				t.Fatalf("A header:\n%s", v)
			}
		},
	)
	// Nothing of A reached the network after the switch except through A's own
	// (closed) gate, and nothing of B carried A's identity.
	log := e.requests()
	for i, line := range log[marker:] {
		if strings.HasPrefix(line, "a DELETE") || strings.HasPrefix(line, "a GET /slow") {
			t.Fatalf("request %d after the switch reused A's work: %q", i, line)
		}
	}
	if e.count("b ") != 1 || e.count("b GET /organizations") != 1 {
		t.Fatalf("B sent %d requests: %v", e.count("b "), log)
	}
	for _, line := range log {
		if strings.HasPrefix(line, "b DELETE") || strings.HasPrefix(line, "b POST") {
			t.Fatalf("a write was sent as B: %q", line)
		}
	}
	e.assertConfigUntouched()
	if config.ActiveProfile() != "a" {
		t.Fatalf("exit left profile %s active", config.ActiveProfile())
	}
}

// ---- overrides, leases, drafts ---------------------------------------------------

func TestT61OverridesDisableTheSwitchWithAReason(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		set        func(*testing.T)
	}{
		{"--org", "pinned by --org", func(*testing.T) { viper.Set("org", "a") }},
		{"JC_PROFILE", "pinned by JC_PROFILE", func(t *testing.T) { t.Setenv("JC_PROFILE", "a") }},
		{"api key", "API key override", func(*testing.T) { viper.Set("api_key", "k") }},
		{"org id", "org override", func(*testing.T) { viper.Set("org_id", "o") }},
		{"v1 host", "JC_API_BASE_URL", func(t *testing.T) { t.Setenv("JC_API_BASE_URL", "http://v1.example") }},
		{"v2 host", "JC_API_V2_BASE_URL", func(t *testing.T) { t.Setenv("JC_API_V2_BASE_URL", "http://v2.example") }},
		{"insights host", "JC_INSIGHTS_BASE_URL", func(t *testing.T) { t.Setenv("JC_INSIGHTS_BASE_URL", "http://di.example") }},
		{"oauth host", "JC_OAUTH_TOKEN_URL", func(t *testing.T) { t.Setenv("JC_OAUTH_TOKEN_URL", "http://oauth.example") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newT61Env(t)
			tc.set(t)
			t61Sessions(t, func(l *t61Loop, a *session.Session) {
				l.run(l.app.Init())
				l.key("P")
				v := l.view()
				if !strings.Contains(v, "Switching is disabled") || !strings.Contains(v, tc.want) || strings.Contains(v, "enter:switch") {
					t.Fatalf("override not explained:\n%s", v)
				}
				l.key("down", "enter")
				if _, ok := l.app.SwitchRequest(); ok || l.quit {
					t.Fatal("enter switched under an override")
				}
				l.key("esc")
				// Even a message injected without the overlay is refused.
				_, cmd := l.app.Update(tui.SwitchProfileMsg{Profile: "b"})
				l.run(cmd)
				if _, ok := l.app.SwitchRequest(); ok || l.quit || !strings.Contains(l.view(), "Profile not switched") {
					t.Fatalf("direct switch not refused:\n%s", l.view())
				}
				if config.ActiveProfile() != "a" {
					t.Fatalf("active profile changed to %s", config.ActiveProfile())
				}
			})
			e.assertConfigUntouched()
		})
	}
}

func TestT61HeldRecipeLeaseDirtyDraftAndWriteRefuseTheSwitch(t *testing.T) {
	e := newT61Env(t)
	t61Sessions(t, func(l *t61Loop, a *session.Session) {
		l.run(l.app.Init())
		// A recipe lease that outlived its screen (nothing on the stack shows it).
		tuiRecipeActive = func() (string, bool) { return "Offboard", true }
		l.key("P")
		if v := l.view(); !strings.Contains(v, "Switching is disabled") || !strings.Contains(v, "Offboard") {
			t.Fatalf("lease not explained:\n%s", v)
		}
		l.key("esc")
		_, cmd := l.app.Update(tui.SwitchProfileMsg{Profile: "b"})
		l.run(cmd)
		if _, ok := l.app.SwitchRequest(); ok {
			t.Fatal("switched with a recipe lease held")
		}
		tuiRecipeActive = func() (string, bool) { return "", false }

		// A dirty draft on the stack, then a write in flight.
		draft := &t61Draft{}
		_, cmd = l.app.Update(tui.PushScreenMsg{Screen: draft})
		l.run(cmd)
		draft.dirty = true
		l.key("P")
		if !strings.Contains(l.view(), "unsaved work") {
			t.Fatalf("draft not explained:\n%s", l.view())
		}
		l.key("esc")
		draft.dirty, draft.busy = false, true
		_, cmd = l.app.Update(tui.SwitchProfileMsg{Profile: "b"})
		l.run(cmd)
		if _, ok := l.app.SwitchRequest(); ok || !strings.Contains(l.view(), "write is in progress") {
			t.Fatalf("write in flight did not refuse:\n%s", l.view())
		}
		draft.busy = false
	})
	e.assertConfigUntouched()
}

type t61Draft struct{ dirty, busy bool }

func (*t61Draft) Title() string                         { return "Draft" }
func (*t61Draft) Init() tea.Cmd                         { return nil }
func (d *t61Draft) Update(tea.Msg) (tea.Model, tea.Cmd) { return d, nil }
func (*t61Draft) View() string                          { return "draft" }
func (d *t61Draft) Dirty() bool                         { return d.dirty }
func (d *t61Draft) Busy() bool                          { return d.busy }

// A request that ignores cancellation cannot be joined: the switch is refused,
// the old identity keeps working and nothing changed.
func TestT61SwitchRefusedWhenReadsCannotQuiesce(t *testing.T) {
	e := newT61Env(t)
	tuiSwitchTimeout = 80 * time.Millisecond
	release := make(chan struct{})
	t61Sessions(t, func(l *t61Loop, a *session.Session) {
		l.run(l.app.Init())
		e.mu.Lock()
		e.hook = func(_ string, r *http.Request) (*http.Response, error, bool) {
			if strings.HasPrefix(r.URL.Path, "/stuck") {
				<-release // ignores r.Context()
				return nil, errors.New("late"), true
			}
			return nil, nil, false
		}
		e.mu.Unlock()
		done := make(chan struct{})
		go func() { a.Fetcher().FetchV1List("stuck", "/stuck", api.ListOptions{}, 1)(); close(done) }()
		for e.count("a GET /stuck") == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		l.key("P", "down", "enter")
		if _, ok := l.app.SwitchRequest(); ok || l.quit || !strings.Contains(l.view(), "did not stop") {
			t.Fatalf("an unjoinable read must refuse the switch:\n%s", l.view())
		}
		close(release)
		<-done
		// The session keeps working: its gate reopened.
		before := e.count("a ")
		l.run(a.Fetcher().FetchV1List("users", "/systemusers", api.ListOptions{}, 2))
		if e.count("a ") != before+1 {
			t.Fatal("the old session was left closed after a refused switch")
		}
		if config.ActiveProfile() != "a" || a.Profile() != "a" {
			t.Fatal("identity changed")
		}
	})
	e.assertConfigUntouched()
}

// ---- failed construction and org attribution -------------------------------------

func TestT61FailedCredentialKeepsTheOldSessionAndProfile(t *testing.T) {
	for _, source := range []string{"(unset)", "keychain (jc/c) — unavailable", "service_account (no client credentials)"} {
		t.Run(source, func(t *testing.T) {
			e := newT61Env(t)
			tuiResolveAuth = func(api.Hint) api.ResolvedAuth {
				if config.ActiveProfile() == "c" {
					return api.ResolvedAuth{Source: source}
				}
				return api.ResolvedAuth{Source: "profile config (plaintext)"}
			}
			t61Sessions(t,
				func(l *t61Loop, a *session.Session) {
					l.run(l.app.Init())
					l.key("P", "down", "down", "enter") // a -> b -> c
					if !l.quit {
						t.Fatalf("switch not committed:\n%s", l.view())
					}
				},
				func(l *t61Loop, again *session.Session) {
					if again.Profile() != "a" || config.ActiveProfile() != "a" || !again.Writable() || again.OrgID() != "org-a" {
						t.Fatalf("fallback session = %s (active %s)", again.Profile(), config.ActiveProfile())
					}
					l.run(l.app.Init())
					v := l.view()
					if !strings.Contains(v, "Profile c not switched") || !strings.Contains(v, "no usable credential") || !strings.Contains(v, "Org A") {
						t.Fatalf("failure not reported:\n%s", v)
					}
				},
			)
			if e.count("c ") != 0 {
				t.Fatal("a request was sent as the profile that failed to start")
			}
			e.assertConfigUntouched()
		})
	}
}

func TestT61AmbiguousOrgBlocksWritesNotReads(t *testing.T) {
	for _, tc := range []struct {
		name      string
		n         int
		err       error
		wantBlock string
	}{
		{"several orgs", 2, nil, "sees 2 organizations"},
		{"cannot verify", 0, errors.New("boom"), "could not be verified: boom"},
		{"exactly one", 1, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newT61Env(t)
			probes := 0
			tuiOrgProbe = func() (int, error) { probes++; return tc.n, tc.err }
			t61Sessions(t,
				func(l *t61Loop, a *session.Session) {
					l.run(l.app.Init())
					l.key("P", "down", "down", "enter") // c has no org_id
				},
				func(l *t61Loop, c *session.Session) {
					if c.Profile() != "c" || c.OrgID() != "" || probes != 1 {
						t.Fatalf("c = %s org=%q probes=%d", c.Profile(), c.OrgID(), probes)
					}
					act := session.NewAction([]string{"jc", "users", "delete"}, []string{"u1"}, []byte(`{"id":"u1"}`))
					err := c.Check(act)
					if tc.wantBlock == "" {
						if err != nil || !c.Writable() {
							t.Fatalf("single org must allow writes: %v", err)
						}
						return
					}
					if err == nil || !strings.Contains(err.Error(), tc.wantBlock) || c.Writable() {
						t.Fatalf("writes must be blocked with the reason; err=%v writable=%v", err, c.Writable())
					}
					if err := c.Check(session.NewAction([]string{"jc", "users", "list"}, nil, nil)); err != nil {
						t.Fatalf("reads must stay allowed: %v", err)
					}
					l.run(l.app.Init())
					if v := l.view(); !strings.Contains(v, "READ-ONLY") || !strings.Contains(v, "read-only") {
						t.Fatalf("the operator is not told:\n%s", v)
					}
				},
			)
			e.assertConfigUntouched()
		})
	}
	// A read-only profile and a profile with an explicit org never probe.
	e := newT61Env(t)
	tuiOrgProbe = func() (int, error) { t.Fatal("unneeded probe"); return 0, nil }
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) { l.run(l.app.Init()); l.key("P", "down", "enter") },
		func(l *t61Loop, b *session.Session) {},
	)
	e.assertConfigUntouched()
}

func TestT61SwitchToNonexistentProfileIsRefused(t *testing.T) {
	e := newT61Env(t)
	t61Sessions(t, func(l *t61Loop, a *session.Session) {
		l.run(l.app.Init())
		_, cmd := l.app.Update(tui.SwitchProfileMsg{Profile: "ghost"})
		l.run(cmd)
		if _, ok := l.app.SwitchRequest(); ok || !strings.Contains(l.view(), "does not exist") {
			t.Fatalf("ghost profile:\n%s", l.view())
		}
		_, cmd = l.app.Update(tui.SwitchProfileMsg{Profile: "d"}) // exists, no credential
		l.run(cmd)
		if _, ok := l.app.SwitchRequest(); ok || !strings.Contains(l.view(), "no credential") {
			t.Fatalf("profile without a credential:\n%s", l.view())
		}
	})
	e.assertConfigUntouched()
}

// ---- recipe runner, palette, recents, cancel ---------------------------------------

func TestT61FreshRecipeRunnerPinnedToTheNewSession(t *testing.T) {
	e := newT61Env(t)
	f := &fakeProc{stdout: "[]"}
	f.install(t)
	step := func(want string) {
		t.Helper()
		wait, err := screen.RecipeStepRunner(context.Background(), []string{"users", "list", "--ids"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wait(); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		argv, env := f.argvs[len(f.argvs)-1], f.envs[len(f.envs)-1]
		if p, _ := envValue(env, "JC_PROFILE"); p != want || argv[0] != "--org" || argv[1] != want {
			t.Fatalf("step ran as %q, argv %v", p, argv)
		}
	}
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) { step("a"); l.key("P", "down", "enter") },
		func(l *t61Loop, b *session.Session) {
			step("b")
			if org, _ := envValue(f.envs[len(f.envs)-1], "JC_ORG_ID"); org != "org-b" {
				t.Fatalf("org = %q", org)
			}
		},
	)
	e.assertConfigUntouched()
}

func TestT61PaletteOffersSwitcherAndRecentsDoNotCrossSessions(t *testing.T) {
	e := newT61Env(t)
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) {
			l.run(l.app.Init())
			// Visit Users so it becomes a recent in A.
			l.key(":")
			l.typ("users")
			l.key("enter")
			l.key("esc")
			l.key(":")
			if v := l.view(); !strings.Contains(v, "Recent") {
				t.Fatalf("A's palette lacks its own recent:\n%s", v)
			}
			l.key("esc")
			// The switcher is a palette action.
			l.key(":")
			l.typ("switch")
			if v := l.view(); !strings.Contains(v, "Switch profile") {
				t.Fatalf("palette has no switcher row:\n%s", v)
			}
			l.key("enter")
			if v := l.view(); !strings.Contains(v, "this session only") || !strings.Contains(v, "Role") {
				t.Fatalf("palette action did not open the switcher:\n%s", v)
			}
			l.key("down", "enter")
			if !l.quit {
				t.Fatal("switch from the palette did not commit")
			}
		},
		func(l *t61Loop, b *session.Session) {
			l.run(l.app.Init())
			l.key(":")
			if v := l.view(); strings.Contains(v, "Recent") {
				t.Fatalf("A's recents are visible in B:\n%s", v)
			}
		},
	)
	e.assertConfigUntouched()
}

func TestT61CancelBeforeCommitChangesNothing(t *testing.T) {
	e := newT61Env(t)
	t61Sessions(t, func(l *t61Loop, a *session.Session) {
		l.run(l.app.Init())
		l.key("P", "down", "esc")
		if _, ok := l.app.SwitchRequest(); ok || l.quit || l.app.OverlayOpen() {
			t.Fatal("cancel committed or left the switcher open")
		}
		if config.ActiveProfile() != "a" || a.Fetcher().Identity().Profile != "a" {
			t.Fatal("identity changed")
		}
		before := e.count("a ")
		l.run(a.Fetcher().FetchV1List("users", "/systemusers", api.ListOptions{}, 3))
		if e.count("a ") != before+1 {
			t.Fatal("the session stopped working after a cancelled switch")
		}
	})
	e.assertConfigUntouched()
}

func TestT61QuitWithDirtyDraftThroughTheShell(t *testing.T) {
	newT61Env(t)
	t61Sessions(t, func(l *t61Loop, a *session.Session) {
		l.run(l.app.Init())
		d := &t61Draft{dirty: true}
		_, cmd := l.app.Update(tui.PushScreenMsg{Screen: d})
		l.run(cmd)
		l.key("q")
		if l.quit || !strings.Contains(l.view(), "ctrl+c quits now") {
			t.Fatalf("q with a draft must be refused with the hint:\n%s", l.view())
		}
		_, cmd = l.app.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		l.run(cmd)
		if !l.quit {
			t.Fatal("ctrl+c is the hard quit")
		}
	})
}

// The flag-derived region and key must survive the NewRootCmd each session
// build performs, or a switched session would quietly use another region.
func TestT61RegionFlagSurvivesSessionRebuilds(t *testing.T) {
	e := newT61Env(t)
	root := NewRootCmd()
	if err := root.PersistentFlags().Set("region", "eu"); err != nil {
		t.Fatal(err)
	}
	var hosts []string
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) {
			hosts = append(hosts, a.Hosts().Region+"/"+api.CurrentHosts().Region)
			l.key("P", "down", "enter")
		},
		func(l *t61Loop, b *session.Session) {
			hosts = append(hosts, b.Hosts().Region+"/"+api.CurrentHosts().Region)
			if b.Fetcher().Identity().Region != "eu" || b.Hosts().V1 == "" {
				t.Fatalf("B identity = %+v", b.Fetcher().Identity())
			}
		},
	)
	if strings.Join(hosts, ",") != "eu/eu,eu/eu" {
		t.Fatalf("region by session (snapshot/live) = %v", hosts)
	}
	e.assertConfigUntouched()
}
