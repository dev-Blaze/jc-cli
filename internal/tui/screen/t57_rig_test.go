package screen

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

const t57Path = "/insights/directory/v1/events"

var t57Base = time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

var t57Seq atomic.Int64

type t57Event struct {
	ID, Type, User, System string
	TS                     time.Time
}

func (e t57Event) JSON() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"id": e.ID, "timestamp": e.TS.UTC().Format(time.RFC3339Nano), "event_type": e.Type,
		"initiated_by": map[string]any{"username": e.User}, "system": map[string]any{"id": e.System},
		"client_ip": "10.0.0.1", "success": true,
	})
	return b
}

// t57Events makes n events, oldest first, step apart ending at last.
func t57Events(n int, last time.Time, step time.Duration, user, system string) []t57Event {
	out := make([]t57Event, n)
	for i := range out {
		out[i] = t57Event{ID: fmt.Sprintf("ev-%06d", t57Seq.Add(1)), Type: "user_login", User: user, System: system,
			TS: last.Add(-time.Duration(n-1-i) * step)}
	}
	return out
}

type t57Req struct {
	Body map[string]any
	N    int
	At   time.Time // the fake clock when the request arrived
}

// t57Server is a fake Directory Insights: it filters by start/end time and by
// the search_term the screen sent, sorts newest first and honours skip/limit.
type t57Server struct {
	mu     sync.Mutex
	events []t57Event
	reqs   []t57Req
	status func(n int) int // non-200 answers request n (1-based)
	clock  func() time.Time
}

func (s *t57Server) add(ev ...t57Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev...)
}

func (s *t57Server) requests() []t57Req {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]t57Req(nil), s.reqs...)
}

func t57Dig(ev json.RawMessage, dotted string) any {
	var v any
	_ = json.Unmarshal(ev, &v)
	for _, p := range strings.Split(dotted, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func (s *t57Server) handle(_ *http.Request, body []byte) (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b map[string]any
	_ = json.Unmarshal(body, &b)
	n := len(s.reqs) + 1
	s.reqs = append(s.reqs, t57Req{Body: b, N: n, At: s.clock()})
	if s.status != nil {
		if code := s.status(n); code != http.StatusOK {
			return code, `{"message":"fixture failure"}`
		}
	}
	start, _ := time.Parse(time.RFC3339, fmt.Sprint(b["start_time"]))
	var end time.Time
	if e, ok := b["end_time"].(string); ok {
		end, _ = time.Parse(time.RFC3339, e)
	}
	var terms []any
	if st, ok := b["search_term"].(map[string]any); ok {
		terms, _ = st["and"].([]any)
	}
	var match []t57Event
	for _, ev := range s.events {
		if ev.TS.Before(start) || (!end.IsZero() && ev.TS.After(end)) {
			continue
		}
		raw := ev.JSON()
		ok := true
		for _, t := range terms {
			tm := t.(map[string]any)
			if t57Dig(raw, fmt.Sprint(tm["field"])) != tm["value"] {
				ok = false
			}
		}
		if ok {
			match = append(match, ev)
		}
	}
	sort.SliceStable(match, func(i, j int) bool {
		if !match[i].TS.Equal(match[j].TS) {
			return match[i].TS.After(match[j].TS)
		}
		return match[i].ID > match[j].ID
	})
	skip, _ := b["skip"].(float64)
	limit, _ := b["limit"].(float64)
	if int(skip) > len(match) {
		match = nil
	} else {
		match = match[int(skip):]
	}
	if limit > 0 && int(limit) < len(match) {
		match = match[:int(limit)]
	}
	out := make([]json.RawMessage, len(match))
	for i, m := range match {
		out[i] = m.JSON()
	}
	res, _ := json.Marshal(out)
	return http.StatusOK, string(res)
}

// t57Rig drives an InsightsFormScreen directly with a fake clock, a fake
// Insights API and no real timers.
type t57Rig struct {
	t       *testing.T
	e       *uxEnv
	srv     *t57Server
	f       *InsightsFormScreen
	now     time.Time
	flashes []tui.FlashMsg
	pushed  []tui.Screen
	popped  int
	ticks   []insightsFollowTickMsg
	hold    bool
	held    []tea.Msg
}

func newT57Rig(t *testing.T, dest *session.Destination) *t57Rig {
	t.Helper()
	e := newUXEnv(t)
	r := &t57Rig{t: t, e: e, now: t57Base}
	r.srv = &t57Server{clock: func() time.Time { return r.now }}
	uxSwap(t, &api.InsightsNowFunc, func() time.Time { return r.now })
	uxSwap(t, &insightsTick, func(_ time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		return func() tea.Msg { return fn(r.now) }
	})
	e.Net.On("POST", t57Path, r.srv.handle)
	if dest != nil {
		r.f = NewInsightsFormScreenForDestination(testInsightsEntry(), *dest)
	} else {
		r.f = NewInsightsFormScreen(testInsightsEntry())
	}
	r.f.SetFetcher(e.Net.Fetcher())
	r.f.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return r
}

// run executes cmd (expanding batches) and feeds results back to the screen.
// Heartbeats are collected, never waited for.
func (r *t57Rig) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	r.handle(cmd())
}

func (r *t57Rig) handle(m tea.Msg) {
	switch m := m.(type) {
	case nil, spinner.TickMsg:
	case insightsFollowTickMsg:
		r.ticks = append(r.ticks, m)
	case tui.FlashMsg:
		r.flashes = append(r.flashes, m)
	case tui.PushScreenMsg:
		r.pushed = append(r.pushed, m.Screen)
	case tui.PopScreenMsg:
		r.popped++
	case fetch.InsightsResultMsg:
		if r.hold {
			r.held = append(r.held, m)
			return
		}
		_, c := r.f.Update(m)
		r.run(c)
	default:
		if v := reflect.ValueOf(m); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeOf((tea.Cmd)(nil)) {
			for i := 0; i < v.Len(); i++ {
				if c, _ := v.Index(i).Interface().(tea.Cmd); c != nil {
					r.run(c)
				}
			}
		}
	}
}

// deliverHeld feeds held results to the screen.
func (r *t57Rig) deliverHeld() {
	held := r.held
	r.held, r.hold = nil, false
	for _, m := range held {
		r.handle(m)
	}
}

func (r *t57Rig) key(names ...string) {
	r.t.Helper()
	for _, n := range names {
		_, c := r.f.Update(uxKeyMsg(r.t, n))
		r.f.View() // the program renders after every update; the table is sized there
		r.run(c)
	}
}

func (r *t57Rig) typ(s string) {
	for _, c := range s {
		r.f.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{c}}) // its cmd is the cursor blink: a timer, not data
	}
}

// advance moves the fake clock one second at a time, delivering the live
// heartbeat each second, as the program would.
func (r *t57Rig) advance(d time.Duration) {
	for ; d >= time.Second; d -= time.Second {
		r.now = r.now.Add(time.Second)
		if len(r.ticks) == 0 {
			continue
		}
		t := r.ticks[len(r.ticks)-1]
		r.ticks = nil
		_, c := r.f.Update(t)
		r.run(c)
	}
}

func (r *t57Rig) view() string { return r.f.View() }

// queries are the requests that start a query (skip 0); a query for more than
// 100 rows continues with further skip pages.
func (r *t57Rig) queries() []t57Req {
	var out []t57Req
	for _, q := range r.srv.requests() {
		if q.Body["skip"] == float64(0) {
			out = append(out, q)
		}
	}
	return out
}

func t57Flash(r *t57Rig) string {
	var s []string
	for _, f := range r.flashes {
		s = append(s, f.Text)
	}
	return strings.Join(s, "|")
}
