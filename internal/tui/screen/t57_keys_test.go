package screen

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// t57Env is a UX environment with a fake Directory Insights behind it.
func t57Env(t *testing.T, events int, status func(int) int) (*uxEnv, *t57Server) {
	t.Helper()
	e := newUXEnv(t)
	srv := &t57Server{clock: time.Now, status: status}
	srv.add(t57Events(events, time.Now().Add(-time.Minute), time.Second, "alice", "sys-1")...)
	e.Net.On("POST", t57Path, srv.handle)
	return e, srv
}

// t57State mounts an insights screen on Home under the real App, then runs steps.
func t57State(name string, min int, events int, status func(int) int, dest *session.Destination, steps func(*uxDriver)) t36State {
	return t36State{name, min, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
		srv := &t57Server{clock: time.Now, status: status}
		srv.add(t57Events(events, time.Now().Add(-time.Minute), time.Second, "alice", "sys-1")...)
		e.Net.On("POST", t57Path, srv.handle)
		var s *InsightsFormScreen
		if dest != nil {
			s = NewInsightsFormScreenForDestination(uxEntry(e.t, "insights"), *dest)
		} else {
			s = NewInsightsFormScreen(uxEntry(e.t, "insights"))
		}
		d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, t36WritableSession())
		d.Send(tui.PushScreenMsg{Screen: s})
		d.Settle()
		if steps != nil {
			steps(d)
		}
		return d, s
	}}
}

func t57States() []t36State {
	scoped := t57Dest2(InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d"})
	return []t36State{
		t57State("insights form", 4, 5, nil, nil, nil),
		t57State("insights form time", 4, 5, nil, nil, func(d *uxDriver) { d.Key("j") }),
		t57State("insights form custom time", 4, 5, nil, nil, func(d *uxDriver) {
			d.Key("j", "l", "l", "l") // 24h -> 7d -> 30d -> custom
		}),
		t57State("insights form event typing", 3, 5, nil, nil, func(d *uxDriver) { d.Key("j", "j"); d.Type("user_lo") }),
		t57State("insights form event free text", 2, 5, nil, nil, func(d *uxDriver) { d.Key("j", "j"); d.Type("zzz_not_in_catalog") }),
		t57State("insights form scope error", 3, 5, nil, &session.Destination{Resource: "insights", InsightsScope: "user:alice\nservice:nope"}, nil),
		t57State("insights loading", 1, 5, nil, nil, func(d *uxDriver) { d.Key("enter") }),
		t57State("insights results", 5, 250, nil, nil, func(d *uxDriver) { d.Key("enter"); d.Settle() }),
		t57State("insights results scoped", 5, 30, nil, scoped, nil),
		t57State("insights results follow", 5, 30, nil, nil, func(d *uxDriver) { d.Key("enter"); d.Settle(); d.Key("f"); d.Settle() }),
		t57State("insights results complete", 3, 20, nil, nil, func(d *uxDriver) { d.Key("enter"); d.Settle() }),
		t57State("insights results empty", 2, 0, nil, nil, func(d *uxDriver) { d.Key("enter"); d.Settle() }),
		t57State("insights results error", 2, 5, func(int) int { return http.StatusInternalServerError }, nil, func(d *uxDriver) { d.Key("enter"); d.Settle() }),
		t57State("insights results more", 5, 250, nil, nil, func(d *uxDriver) { d.Key("enter"); d.Settle(); d.Key("n"); d.Settle() }),
		{"event detail long", 4, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewEventDetailScreen(t57LongEvent())
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, t36WritableSession())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Settle()
			d.Key("j")
			return d, s
		}},
	}
}

func t57Dest2(s InsightsScopeSpec) *session.Destination {
	enc, err := EncodeInsightsScopeSpec(s)
	if err != nil {
		panic(err)
	}
	return &session.Destination{Resource: "insights", InsightsScope: enc}
}

// Every key an Insights or event state advertises must do something, at 80x24
// and at 200x50.
func TestT57EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t57States() {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			t.Run(st.name, func(t *testing.T) {
				keys := t36PressAll(t, st, sz[0], sz[1])
				t.Logf("%s %dx%d: pressed %v", st.name, sz[0], sz[1], keys)
			})
		}
	}
}

// Nothing a state shows may spill outside the body at 80x24 under the real App.
func TestT57StatesFitUnderTheApp(t *testing.T) {
	for _, st := range t57States() {
		t.Run(st.name, func(t *testing.T) {
			e := newUXEnv(t)
			d, _ := st.build(e, 80, 24)
			f := d.Frame()
			if f.Lines > 24 || f.Widest > 80 || len(f.Cut) > 0 {
				t.Errorf("%s: %d lines %d wide cut %v\n%s", st.name, f.Lines, f.Widest, f.Cut, d.View())
			}
		})
	}
}

// F1 opens help from a focused text field; the text survives, and ? and the
// global letters are plain text there.
func TestT57HelpFromFocusedField(t *testing.T) {
	e, _ := t57Env(t, 5, nil)
	s := NewInsightsFormScreen(uxEntry(t, "insights"))
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), 80, 24, t36WritableSession())
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	d.Key("j", "j")
	if !s.TextInputActive() {
		t.Fatal("the event field must own the keyboard")
	}
	d.Type("q?H")
	if d.Quit() || s.eventType.Value() != "q?H" {
		t.Fatalf("typed letters were taken as shortcuts: quit %v value %q", d.Quit(), s.eventType.Value())
	}
	d.Key("f1")
	d.Settle()
	open := d.View()
	if !strings.Contains(open, "Keyboard Shortcuts") {
		t.Fatalf("F1 did not open help from a text field:\n%s", open)
	}
	if !strings.Contains(open, "run query") {
		t.Errorf("help does not list this state's keys:\n%s", open)
	}
	d.Key("esc")
	d.Settle()
	if strings.Contains(d.View(), "Keyboard Shortcuts") || s.eventType.Value() != "q?H" || !s.TextInputActive() {
		t.Errorf("help closed badly or lost the draft: %q", s.eventType.Value())
	}
}

// A typed form never traps the user: Dirty is false and only reads are in flight.
func TestT57LeaveGuardNeverTrapsInsights(t *testing.T) {
	e, _ := t57Env(t, 5, nil)
	s := NewInsightsFormScreen(uxEntry(t, "insights"))
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), 80, 24, t36WritableSession())
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	d.Key("j", "j")
	d.Type("user_login")
	d.Key("esc") // out of the field
	d.Key("ctrl+o")
	d.Settle()
	if strings.Contains(d.View(), "Service") {
		t.Fatalf("ctrl+o was refused with a typed form:\n%s", d.View())
	}

	// And with a query running.
	s = NewInsightsFormScreen(uxEntry(t, "insights"))
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	d.Key("enter") // loading, not settled
	if !s.Busy() || !strings.Contains(d.View(), "Loading") {
		t.Fatalf("a running query must light Busy and the header:\n%s", d.View())
	}
	d.Key("ctrl+o")
	d.Settle()
	if strings.Contains(d.View(), "Service") || s.Busy() && !s.disposed {
		t.Errorf("ctrl+o while loading was refused or the screen kept running:\n%s", d.View())
	}
}

// Under the real App: covering pauses follow, revealing resumes it with one poll.
func TestT57AppCoverRevealFollow(t *testing.T) {
	e, srv := t57Env(t, 30, nil)
	clock := time.Now()
	uxSwap(t, &api.InsightsNowFunc, func() time.Time { return clock })
	srv.clock = func() time.Time { return clock }
	s := NewInsightsFormScreen(uxEntry(t, "insights"))
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), 80, 24, t36WritableSession())
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	d.Key("enter")
	d.Settle()
	d.Key("f")
	d.Settle()
	if !s.follow.on || len(queriesOf(srv)) != 1 {
		t.Fatalf("follow %v queries %d", s.follow.on, len(queriesOf(srv)))
	}
	clock = clock.Add(15 * time.Second)
	d.Send(insightsFollowTickMsg{Gen: s.follow.tickGen})
	d.Settle()
	if len(queriesOf(srv)) != 2 {
		t.Fatalf("a due tick did not poll: %d", len(queriesOf(srv)))
	}

	// Open an event: the results screen is covered.
	d.Key("enter")
	d.Settle()
	if !s.covered {
		t.Fatal("the results screen was not told it is covered")
	}
	clock = clock.Add(time.Minute)
	d.Send(insightsFollowTickMsg{Gen: s.follow.tickGen})
	d.Settle()
	if len(queriesOf(srv)) != 2 {
		t.Fatalf("polled while covered: %d", len(queriesOf(srv)))
	}
	d.Key("esc") // back to the results
	d.Settle()
	if s.covered || len(queriesOf(srv)) != 3 {
		t.Errorf("reveal: covered %v queries %d, want one resumed poll", s.covered, len(queriesOf(srv)))
	}
	d.Key("esc", "esc") // results -> form -> Home: follow is over
	d.Settle()
	if s.follow.on || s.Busy() {
		t.Error("follow survived leaving the screen")
	}
}

func queriesOf(s *t57Server) []t57Req {
	var out []t57Req
	for _, q := range s.requests() {
		if q.Body["skip"] == float64(0) {
			out = append(out, q)
		}
	}
	return out
}
