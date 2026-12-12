package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/screen"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// T-6.4: one org-attribution check for the first launch, every switch and the
// session a failed switch falls back to; and no stale command of an ended
// session can build a client under the next profile.

func t64Delete() session.Action {
	return session.NewAction([]string{"jc", "users", "delete"}, []string{"u1"}, []byte(`{"id":"u1"}`))
}

// t64Probe counts the probe calls per active profile and answers from e.orgs,
// except where over has an answer.
type t64Probe struct {
	mu    sync.Mutex
	calls map[string]int
}

func (p *t64Probe) install(e *t61Env, over func(profile string, call int) ([]string, error, bool)) {
	p.calls = map[string]int{}
	tuiOrgProbe = func() ([]string, error) {
		profile := config.ActiveProfile()
		p.mu.Lock()
		p.calls[profile]++
		n := p.calls[profile]
		p.mu.Unlock()
		if over != nil {
			if ids, err, ok := over(profile, n); ok {
				return ids, err
			}
		}
		return parseOrgIDs([]byte(e.orgs[profile]))
	}
}

func (p *t64Probe) n(profile string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[profile]
}

func t64Blocked(t *testing.T, s *session.Session, want string) {
	t.Helper()
	err := s.Check(t64Delete())
	if err == nil || s.Writable() || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: writes must be denied with %q; err=%v writable=%v", s.Profile(), want, err, s.Writable())
	}
	if err := s.Check(session.NewAction([]string{"jc", "users", "list"}, nil, nil)); err != nil {
		t.Fatalf("%s: reads must stay allowed: %v", s.Profile(), err)
	}
}

func t64Writable(t *testing.T, s *session.Session) {
	t.Helper()
	if err := s.Check(t64Delete()); err != nil || !s.Writable() {
		t.Fatalf("%s: writes must be allowed: %v writable=%v", s.Profile(), err, s.Writable())
	}
}

// The first launch is verified like a switch: a matched org is the positive
// control, and every other outcome denies writes without touching reads, role
// or config.
func TestT64LaunchOrgAttribution(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile string // launch profile
		orgs    string // what the credential sees, "" keeps the fixture's
		err     error
		want    string // "" = writable
	}{
		{"matched positive control", "a", "", nil, ""},
		{"complete page", "a", `{"results":[{"_id":"org-a"}],"totalCount":1}`, nil, ""},
		{"partial page", "a", `{"results":[{"_id":"org-a"}],"totalCount":57}`, nil, "could not be verified"},
		{"invalid count", "a", `{"results":[{"_id":"org-a"}],"totalCount":null}`, nil, "could not be verified"},
		{"matched single org without org_id", "c", `{"results":[{"_id":"x1"}]}`, nil, ""},
		{"configured id is not what the key sees", "a", `{"results":[{"_id":"org-z"}]}`, nil, "org_id org-a is not the credential's organization org-z"},
		{"ambiguous multiple orgs, no org_id", "c", "", nil, "sees 2 organizations"},
		{"ambiguous multiple orgs, configured one among them", "a", `{"results":[{"_id":"org-a"},{"_id":"org-z"}]}`, nil, "sees 2 organizations"},
		{"failed probe", "a", "", errors.New("boom"), "could not be verified: boom"},
		{"no organization listed", "a", `{"results":[]}`, nil, "sees no organization"},
		{"organization without an id", "c", `{"results":[{"displayName":"x"}]}`, nil, "has no id"},
		{"unrecognized response", "a", `<html>`, nil, "could not be verified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newT61Env(t)
			if tc.orgs != "" {
				e.orgs[tc.profile] = tc.orgs
			}
			var p t64Probe
			p.install(e, func(string, int) ([]string, error, bool) { return nil, tc.err, tc.err != nil })
			viper.Set("active_profile", tc.profile)
			t61Sessions(t, func(l *t61Loop, s *session.Session) {
				if s.Profile() != tc.profile || p.n(tc.profile) != 1 {
					t.Fatalf("session %s, probes %v", s.Profile(), p.calls)
				}
				l.run(l.app.Init())
				if tc.want == "" {
					t64Writable(t, s)
					if v := l.view(); strings.Contains(v, "READ-ONLY") || strings.Contains(v, "Read-only") {
						t.Fatalf("a verified launch is not read-only:\n%s", v)
					}
					return
				}
				t64Blocked(t, s, tc.want)
				if v := l.view(); !strings.Contains(v, "READ-ONLY") || !strings.Contains(v, "Read-only") {
					t.Fatalf("the operator is not told:\n%s", v)
				}
			})
			e.assertConfigUntouched()
		})
	}
}

// A read-only role keeps its role whatever the lookup says, and is looked up
// too: a role is not evidence of which organization the key belongs to.
func TestT64RoleAndConfiguredIDAreNotProof(t *testing.T) {
	e := newT61Env(t)
	e.orgs["b"] = `{"results":[{"_id":"org-z"}]}` // b: role read_only, org_id org-b
	var p t64Probe
	p.install(e, nil)
	viper.Set("active_profile", "b")
	t61Sessions(t, func(l *t61Loop, s *session.Session) {
		if p.n("b") != 1 {
			t.Fatalf("the read-only profile was not looked up: %v", p.calls)
		}
		if s.Role() != config.ProfileRoleReadOnly {
			t.Fatalf("role = %q", s.Role())
		}
		t64Blocked(t, s, "org_id org-b is not") // the role keeps the session read-only either way
		if err := s.Check(session.NewAction([]string{"jc", "users", "list"}, nil, nil)); err != nil {
			t.Fatal(err)
		}
		l.run(l.app.Init())
		if v := l.view(); !strings.Contains(v, "org_id org-b is not") {
			t.Fatalf("a mismatch on a read-only profile is not reported:\n%s", v)
		}
	})
	e.assertConfigUntouched()
}

// The same check runs for every switch target, matched or not.
func TestT64SwitchesRunTheSameCheck(t *testing.T) {
	e := newT61Env(t)
	// a (rw, org-a) is verified; b is read-only but its key sees another org;
	// c has no org_id and its key sees two.
	e.orgs["b"] = `{"results":[{"_id":"org-z"}]}`
	var p t64Probe
	p.install(e, nil)
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) {
			t64Writable(t, a)
			l.run(l.app.Init())
			l.key("P", "down", "enter") // a -> b
		},
		func(l *t61Loop, b *session.Session) {
			t64Blocked(t, b, "org_id org-b is not")
			if b.Role() != config.ProfileRoleReadOnly {
				t.Fatalf("B lost its role: %q", b.Role())
			}
			l.run(l.app.Init())
			if v := l.view(); !strings.Contains(v, "Switched to profile b (read-only: the profile's org_id org-b") {
				t.Fatalf("B notice:\n%s", v)
			}
			l.key("P", "down", "enter") // b -> c
		},
		func(l *t61Loop, c *session.Session) {
			t64Blocked(t, c, "sees 2 organizations")
			l.key("P", "up", "up", "enter") // c -> a again: matched
		},
		func(l *t61Loop, a2 *session.Session) {
			t64Writable(t, a2)
			if p.n("a") != 2 || p.n("b") != 1 || p.n("c") != 1 {
				t.Fatalf("probes = %v", p.calls)
			}
		},
	)
	e.assertConfigUntouched()
}

// A failed switch falls back to the old profile through the same check: its
// earlier verification is not carried over.
func TestT64FailedSwitchRestorationIsVerifiedAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		over func(profile string, call int) ([]string, error, bool)
		want string // "" = writable again
	}{
		{"still matched", nil, ""},
		{"probe now fails", func(p string, n int) ([]string, error, bool) {
			return nil, errors.New("down"), p == "a" && n == 2
		}, "could not be verified: down"},
		{"org changed under the profile", func(p string, n int) ([]string, error, bool) {
			return []string{"org-z"}, nil, p == "a" && n == 2
		}, "org_id org-a is not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newT61Env(t)
			tuiResolveAuth = func(api.Hint) api.ResolvedAuth {
				if config.ActiveProfile() == "c" {
					return api.ResolvedAuth{Source: "(unset)"}
				}
				return api.ResolvedAuth{Source: "profile config (plaintext)"}
			}
			var p t64Probe
			p.install(e, tc.over)
			t61Sessions(t,
				func(l *t61Loop, a *session.Session) {
					t64Writable(t, a)
					l.key("P", "down", "down", "enter") // a -> c fails its credential check
				},
				func(l *t61Loop, again *session.Session) {
					if again.Profile() != "a" || config.ActiveProfile() != "a" || p.n("a") != 2 || p.n("c") != 0 {
						t.Fatalf("restored = %s, probes %v", again.Profile(), p.calls)
					}
					l.run(l.app.Init())
					v := l.view()
					if !strings.Contains(v, "Profile c not switched") {
						t.Fatalf("failure not reported:\n%s", v)
					}
					if tc.want == "" {
						t64Writable(t, again)
						return
					}
					t64Blocked(t, again, tc.want)
					if !strings.Contains(v, "READ-ONLY") {
						t.Fatalf("the restored session is not shown read-only:\n%s", v)
					}
				},
			)
			e.assertConfigUntouched()
		})
	}
}

// A restored session that was never verified at launch stays blocked.
func TestT64RestoredSessionOfAnUnverifiedLaunchStaysBlocked(t *testing.T) {
	e := newT61Env(t)
	e.orgs["a"] = `{"results":[{"_id":"org-z"}]}`
	tuiResolveAuth = func(api.Hint) api.ResolvedAuth {
		if config.ActiveProfile() == "c" {
			return api.ResolvedAuth{Source: "(unset)"}
		}
		return api.ResolvedAuth{Source: "profile config (plaintext)"}
	}
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) {
			t64Blocked(t, a, "org_id org-a is not")
			l.key("P", "down", "down", "enter")
		},
		func(l *t61Loop, again *session.Session) { t64Blocked(t, again, "org_id org-a is not") },
	)
	e.assertConfigUntouched()
}

func TestT64ProbeParsesTheOrganizationsResponse(t *testing.T) {
	e := newT61Env(t)
	// The real probe through the fake transport; nothing else is stubbed.
	tuiOrgProbe = probeVisibleOrgs
	for body, want := range map[string]string{
		`{"results":[{"_id":"o1"}]}`:              "o1",
		`{"results":[{"_id":"o1"},{"_id":"o2"}]}`: "o1,o2",
		`{"_id":"o9","displayName":"x"}`:          "o9",
		`{"results":[]}`:                          "",
	} {
		e.orgs["a"] = body
		ids, err := probeVisibleOrgs()
		if err != nil || strings.Join(ids, ",") != want {
			t.Fatalf("%s: ids=%v err=%v", body, ids, err)
		}
	}
	e.orgs["a"] = `{"nope":1}`
	if _, err := probeVisibleOrgs(); err == nil {
		t.Fatal("an unrecognized response must be an error")
	}
	if e.count("a GET /organizations") != 5 {
		t.Fatalf("requests: %v", e.requests())
	}
}

// ---- N1: a stale command of session A cannot build a client under B -----------

// t64Guard is a loopback stand-in for JumpCloud: the real v2 client factory is
// pointed at it, so a stale command that did build one is seen, not sent out.
type t64Guard struct {
	mu   sync.Mutex
	keys []string
	srv  *httptest.Server
}

func newT64Guard(t *testing.T) *t64Guard {
	g := &t64Guard{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.keys = append(g.keys, r.Header.Get("x-api-key"))
		g.mu.Unlock()
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *t64Guard) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.keys...)
}

// t64Text prints v with the error inside the unexported fields spelled out.
func t64Text(v reflect.Value) string {
	if v.Kind() != reflect.Struct {
		return fmt.Sprint(v)
	}
	p := reflect.New(v.Type()).Elem()
	p.Set(v) // addressable, so the unexported fields can be read
	var parts []string
	for i := 0; i < p.NumField(); i++ {
		f := reflect.NewAt(p.Field(i).Type(), unsafe.Pointer(p.Field(i).UnsafeAddr())).Elem()
		switch x := f.Interface().(type) {
		case error:
			parts = append(parts, "error: "+x.Error())
		case nil, time.Time:
		default:
			parts = append(parts, t64Text(reflect.ValueOf(x)))
		}
	}
	return strings.Join(parts, " ")
}

// t64Load runs cmd (usually a batch) and returns the text of every message it
// produced; a refused client build shows up as ErrGateClosed in it.
func t64Load(cmd tea.Cmd) string {
	var out []string
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch m := c().(type) {
		case tea.BatchMsg:
			for _, x := range m {
				walk(x)
			}
		case nil:
		default:
			out = append(out, t64Text(reflect.ValueOf(m)))
		}
	}
	walk(cmd)
	return strings.Join(out, "\n")
}

func TestT64StaleCommandOfEndedSessionCannotBuildUnderTheNextProfile(t *testing.T) {
	e := newT61Env(t)
	guard := newT64Guard(t)
	var (
		staleA, freshA tea.Cmd
		between        string
		p              t64Probe
	)
	// The probe runs after A has ended and before B's factories exist: the
	// handoff window. A's stale command runs there too.
	p.install(e, func(profile string, n int) ([]string, error, bool) {
		if profile == "b" && staleA != nil && between == "" {
			between = t64Load(staleA)
		}
		return nil, nil, false
	})
	t61Sessions(t,
		func(l *t61Loop, a *session.Session) {
			l.run(l.app.Init())
			// Only now: the launch pins were read before this, so the switch still works.
			t.Setenv("JC_API_V2_BASE_URL", guard.srv.URL)
			// Positive control: a command made in A reaches the (loopback) server as A.
			_, freshA = l.app.Update(tui.PushScreenMsg{Screen: screen.NewDirectoriesListScreen()})
			if got := t64Load(freshA); strings.Contains(got, session.ErrGateClosed.Error()) || len(guard.seen()) != 1 || guard.seen()[0] != "keya" {
				t.Fatalf("control: A's own command: %q, server saw %v", got, guard.seen())
			}
			// The stale command: created now, run after A has ended.
			_, staleA = l.app.Update(tui.PushScreenMsg{Screen: screen.NewDirectoriesListScreen()})
			l.key("P", "down", "enter")
		},
		func(l *t61Loop, b *session.Session) {
			if config.ActiveProfile() != "b" {
				t.Fatalf("active %s", config.ActiveProfile())
			}
			before := len(guard.seen())
			late := t64Load(staleA)
			if !strings.Contains(between, session.ErrGateClosed.Error()) || !strings.Contains(late, session.ErrGateClosed.Error()) {
				t.Fatalf("A's stale command was not refused: between=%q late=%q", between, late)
			}
			if len(guard.seen()) != before {
				t.Fatalf("A's stale command reached the server after the switch: %v", guard.seen())
			}
			// Positive control in B: the same kind of command, made in B, is
			// served and carries B's key.
			_, freshB := l.app.Update(tui.PushScreenMsg{Screen: screen.NewDirectoriesListScreen()})
			if got := t64Load(freshB); strings.Contains(got, session.ErrGateClosed.Error()) {
				t.Fatalf("B's own command was refused: %q", got)
			}
			if k := guard.seen(); len(k) != before+1 || k[len(k)-1] != "keyb" {
				t.Fatalf("B's command did not reach the server as B: %v", k)
			}
		},
	)
	e.assertConfigUntouched()
}
