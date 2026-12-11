package screen

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	tea "github.com/charmbracelet/bubbletea"
)

func t57Unique(t *testing.T, r *t57Rig) {
	t.Helper()
	seen := map[string]bool{}
	for _, row := range r.f.table.Rows {
		k := insightsEventKey(row)
		if seen[k] {
			t.Fatalf("event %s is listed twice", k)
		}
		seen[k] = true
	}
}

// ---- paging ----

func TestT57InsightsPagingNeverPretendsComplete(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(250, t57Base.Add(-time.Minute), time.Second, "alice", "")...)
	r.key("enter")
	v := r.view()
	if len(r.f.table.Rows) != 100 || !r.f.more {
		t.Fatalf("rows %d more %v", len(r.f.table.Rows), r.f.more)
	}
	if !strings.Contains(v, "newest 100 events shown, more exist") || strings.Contains(v, "all that match") {
		t.Errorf("a capped page is presented as complete:\n%s", v)
	}
	if !strings.Contains(hints(r.f.Bindings()), "n:more") {
		t.Errorf("n is not offered: %s", hints(r.f.Bindings()))
	}
	r.key("n")
	if len(r.f.table.Rows) != 200 || !r.f.more {
		t.Fatalf("after n: rows %d more %v", len(r.f.table.Rows), r.f.more)
	}
	r.key("n")
	if len(r.f.table.Rows) != 250 || r.f.more {
		t.Fatalf("after n n: rows %d more %v", len(r.f.table.Rows), r.f.more)
	}
	if v := r.view(); !strings.Contains(v, "250 events, all that match") {
		t.Errorf("complete result not said so:\n%s", v)
	}
	if strings.Contains(hints(r.f.Bindings()), "n:more") {
		t.Error("n is offered with nothing more to load")
	}
	t57Unique(t, r)
}

func TestT57InsightsPagingExactPageIsComplete(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(100, t57Base.Add(-time.Minute), time.Second, "alice", "")...)
	r.key("enter")
	if r.f.more || len(r.f.table.Rows) != 100 || !strings.Contains(r.view(), "100 events, all that match") {
		t.Errorf("exactly one page is complete; more=%v\n%s", r.f.more, r.view())
	}
}

func TestT57InsightsPagingStopsAtTheCapAndSaysSo(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(1200, t57Base.Add(-time.Minute), 10*time.Millisecond, "alice", "")...)
	r.key("enter")
	for i := 0; i < 12 && r.f.more && len(r.f.table.Rows) < insightsMaxRows; i++ {
		r.key("n")
	}
	if len(r.f.table.Rows) != insightsMaxRows || !r.f.more {
		t.Fatalf("rows %d more %v", len(r.f.table.Rows), r.f.more)
	}
	v := r.view()
	if !strings.Contains(v, "older ones exist, narrow the query") {
		t.Errorf("the cap is not explained:\n%s", v)
	}
	if strings.Contains(hints(r.f.Bindings()), "n:more") {
		t.Error("n must not be offered past the cap")
	}
	before := len(r.srv.requests())
	r.key("n")
	if len(r.srv.requests()) != before {
		t.Error("n past the cap sent a request")
	}
}

func TestT57InsightsPagingKeepsFocusAndSurvivesFailure(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(250, t57Base.Add(-time.Minute), time.Second, "alice", "")...)
	r.key("enter")
	for i := 0; i < 50; i++ {
		r.key("j")
	}
	focus := r.f.focusedKey()
	fail := true
	r.srv.status = func(int) int {
		if fail {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}
	r.key("n")
	if len(r.f.table.Rows) != 100 || r.f.pageErr == nil {
		t.Fatalf("a failed page must keep the rows: rows %d err %v", len(r.f.table.Rows), r.f.pageErr)
	}
	if v := r.view(); !strings.Contains(v, "Loading more failed: JumpCloud server error (HTTP 500)") {
		t.Errorf("failure not shown:\n%s", v)
	}
	fail = false
	r.key("n")
	if r.f.pageErr != nil || len(r.f.table.Rows) != 200 {
		t.Fatalf("retry: rows %d err %v", len(r.f.table.Rows), r.f.pageErr)
	}
	if r.f.focusedKey() != focus || r.f.table.Cursor != 50 {
		t.Errorf("focus moved: cursor %d", r.f.table.Cursor)
	}
}

func TestT57InsightsResultsFitAt80x24(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice"}))
	r.srv.add(t57Events(250, t57Base.Add(-time.Minute), time.Second, "alice", "")...)
	r.run(r.f.Init())
	r.key("f")
	for _, state := range []string{"loaded", "follow", "more"} {
		if state == "more" {
			r.key("n")
		}
		if f := uxAnalyze(r.view(), 80, 24); f.Lines > 24 || f.Widest > 80 {
			t.Errorf("%s overflows: %d lines, %d wide\n%s", state, f.Lines, f.Widest, r.view())
		}
	}
}

// ---- follow ----

func t57Following(t *testing.T, dest *InsightsScopeSpec, n int) *t57Rig {
	t.Helper()
	var r *t57Rig
	user, system := "alice", ""
	if dest != nil {
		user, system = dest.User, dest.System
		r = newT57Rig(t, t57Dest(t, *dest))
	} else {
		r = newT57Rig(t, nil)
	}
	r.srv.add(t57Events(n, t57Base.Add(-5*time.Minute), time.Second, user, system)...)
	if dest != nil {
		r.run(r.f.Init())
	} else {
		r.key("enter")
	}
	r.key("f")
	if !r.f.follow.on {
		t.Fatal("f did not start follow")
	}
	return r
}

func TestT57FollowPollsNoFasterThanTenSecondsOneAtATime(t *testing.T) {
	r := t57Following(t, nil, 30)
	if len(r.queries()) != 1 {
		t.Fatalf("follow must not poll at once: %d queries", len(r.queries()))
	}
	r.advance(9 * time.Second)
	if len(r.queries()) != 1 {
		t.Fatalf("polled before 10s: %d", len(r.queries()))
	}
	r.advance(time.Second)
	if len(r.queries()) != 2 {
		t.Fatalf("no poll at 10s: %d", len(r.queries()))
	}
	// A poll that is slow: nothing else is sent while it is outstanding.
	r.advance(10*time.Second - time.Second)
	r.hold = true
	r.advance(time.Second)
	if len(r.queries()) != 3 || !r.f.Busy() {
		t.Fatalf("third poll missing or not Busy: %d busy %v", len(r.queries()), r.f.Busy())
	}
	if v := r.view(); !strings.Contains(v, "polling") {
		t.Errorf("an outstanding poll is not shown:\n%s", v)
	}
	r.advance(45 * time.Second)
	if len(r.queries()) != 3 {
		t.Fatalf("a second query was sent while one was outstanding: %d", len(r.queries()))
	}
	r.deliverHeld()
	if r.f.Busy() {
		t.Error("still Busy after the answer")
	}
	r.advance(9 * time.Second)
	if len(r.queries()) != 3 {
		t.Error("the next poll came sooner than 10s after the answer")
	}
	r.advance(time.Second)
	if len(r.queries()) != 4 {
		t.Errorf("no poll 10s after the answer: %d", len(r.queries()))
	}
	qs := r.queries()
	for i := 1; i < len(qs); i++ {
		if d := qs[i].At.Sub(qs[i-1].At); d < 10*time.Second {
			t.Errorf("queries %d and %d are only %s apart", i, i+1, d)
		}
	}
}

func TestT57FollowRepeatedPagesDedupeAndMarkNewRows(t *testing.T) {
	r := t57Following(t, nil, 30)
	r.advance(10 * time.Second) // the same 30 events come back
	if len(r.f.table.Rows) != 30 || r.f.follow.newTotal != 0 || len(r.f.table.Marks) != 0 {
		t.Fatalf("a repeated page changed the list: rows %d new %d", len(r.f.table.Rows), r.f.follow.newTotal)
	}
	fresh := t57Events(2, t57Base.Add(-2*time.Minute), time.Second, "alice", "")
	fresh[0].ID, fresh[1].ID = "fresh-1", "fresh-2"
	r.srv.add(fresh...)
	r.advance(10 * time.Second)
	if len(r.f.table.Rows) != 32 || r.f.follow.newTotal != 2 {
		t.Fatalf("rows %d new %d, want 32 and 2", len(r.f.table.Rows), r.f.follow.newTotal)
	}
	v := r.view()
	if !strings.Contains(v, "* = new (2)") {
		t.Errorf("legend missing:\n%s", v)
	}
	marked := 0
	for _, line := range strings.Split(v, "\n") {
		if rs := []rune(line); strings.Contains(line, "2024-06-01T11:5") && len(rs) > 2 && rs[1] == '*' {
			marked++
		}
	}
	if marked != 2 {
		t.Errorf("%d rows carry the text marker, want 2:\n%s", marked, v)
	}
	r.advance(10 * time.Second) // nothing new
	if len(r.f.table.Rows) != 32 {
		t.Errorf("rows = %d after a repeated page", len(r.f.table.Rows))
	}
	t57Unique(t, r)
}

func TestT57FollowSameScopeOnEveryPoll(t *testing.T) {
	for name, sc := range map[string]InsightsScopeSpec{
		"user":   {User: "alice", Service: "sso", Event: "user_login"},
		"device": {System: "sys-7"},
	} {
		t.Run(name, func(t *testing.T) {
			r := t57Following(t, &sc, 10)
			r.srv.add(t57Events(5, t57Base.Add(-4*time.Minute), time.Second, "mallory", "other")...)
			for i := 0; i < 5; i++ {
				r.advance(10 * time.Second)
			}
			qs := r.queries()
			if len(qs) < 6 {
				t.Fatalf("only %d queries", len(qs))
			}
			want := t57Terms(t, qs[0])
			for _, q := range qs {
				got := t57Terms(t, q)
				if fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("query %d searched %v, want the same as the first %v", q.N, got, want)
				}
				if fmt.Sprint(q.Body["service"]) != fmt.Sprint(qs[0].Body["service"]) {
					t.Errorf("query %d changed service", q.N)
				}
			}
			for _, row := range r.f.table.Rows {
				if strings.Contains(string(row), "mallory") {
					t.Error("an out-of-scope event was listed")
				}
			}
			// Polls overlap: they start before the newest event, not at the window start.
			last := qs[len(qs)-1].Body["start_time"].(string)
			if last <= qs[0].Body["start_time"].(string) {
				t.Errorf("poll start %s did not move up from %v", last, qs[0].Body["start_time"])
			}
		})
	}
}

func TestT57FollowKeepsFocusedRow(t *testing.T) {
	r := t57Following(t, nil, 40)
	for i := 0; i < 10; i++ {
		r.key("j")
	}
	focus := r.f.focusedKey()
	idx := r.f.table.Cursor
	fresh := t57Events(3, t57Base.Add(-time.Minute), time.Second, "alice", "")
	for i := range fresh {
		fresh[i].ID = fmt.Sprintf("fresh-%d", i)
	}
	r.srv.add(fresh...)
	r.advance(10 * time.Second)
	if r.f.focusedKey() != focus || r.f.table.Cursor != idx+3 {
		t.Fatalf("focus moved: key same %v cursor %d (was %d)", r.f.focusedKey() == focus, r.f.table.Cursor, idx)
	}
	// Scrolled away from the top: the focused row stays where it is on screen.
	for i := 0; i < 20; i++ {
		r.key("j")
	}
	focus, off, cur := r.f.focusedKey(), r.f.table.Offset, r.f.table.Cursor
	if off == 0 {
		t.Fatal("test needs a scrolled table")
	}
	more := t57Events(2, t57Base.Add(-30*time.Second), time.Second, "alice", "")
	more[0].ID, more[1].ID = "late-1", "late-2"
	r.srv.add(more...)
	r.advance(10 * time.Second)
	if r.f.focusedKey() != focus || r.f.table.Cursor != cur+2 || r.f.table.Offset != off+2 {
		t.Errorf("scrolled focus moved: cursor %d->%d offset %d->%d", cur, r.f.table.Cursor, off, r.f.table.Offset)
	}
}

func TestT57FollowHistoryBounded(t *testing.T) {
	r := t57Following(t, nil, 100)
	n := 0
	for i := 0; i < 4; i++ {
		batch := t57Events(400, t57Base.Add(time.Duration(i+1)*time.Second), time.Millisecond, "alice", "")
		for j := range batch {
			n++
			batch[j].ID = fmt.Sprintf("flood-%d", n)
		}
		r.srv.add(batch...)
		r.advance(10 * time.Second)
	}
	if got := len(r.f.table.Rows); got > insightsMaxRows || got < insightsMaxRows-1 {
		t.Fatalf("rows = %d, want bounded at %d", got, insightsMaxRows)
	}
	if !r.f.follow.trimmed || !r.f.more {
		t.Error("trimming history must be reported (older events exist)")
	}
	if v := r.view(); !strings.Contains(v, "oldest trimmed (max 1000)") {
		t.Errorf("trim not shown:\n%s", v)
	}
	t57Unique(t, r)
}

func TestT57FollowSaysWhenAPollWasCapped(t *testing.T) {
	r := t57Following(t, nil, 20)
	r.srv.add(t57Events(800, t57Base.Add(-time.Minute), 10*time.Millisecond, "alice", "")...)
	r.advance(10 * time.Second)
	if !r.f.follow.gap || !strings.Contains(r.view(), "gap: over 500 events") {
		t.Errorf("a capped poll is silent:\n%s", r.view())
	}
}

func TestT57FollowBacksOffOn429AndRecovers(t *testing.T) {
	r := t57Following(t, nil, 10)
	limited := true
	r.srv.status = func(int) int {
		if limited {
			return http.StatusTooManyRequests
		}
		return http.StatusOK
	}
	wantDelay := []time.Duration{20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 300 * time.Second, 300 * time.Second}
	r.advance(10 * time.Second)
	for i, d := range wantDelay {
		n := len(r.queries())
		if v := r.view(); !strings.Contains(v, "rate limited (HTTP 429)") || !strings.Contains(v, fmt.Sprintf("retry in %s", until(d))) {
			t.Fatalf("failure %d: backoff not shown (want %s):\n%s", i+1, d, v)
		}
		r.advance(d - time.Second)
		if len(r.queries()) != n {
			t.Fatalf("failure %d: polled %s early", i+1, time.Second)
		}
		r.advance(time.Second)
		if len(r.queries()) != n+1 {
			t.Fatalf("failure %d: no poll after %s", i+1, d)
		}
	}
	if !r.f.follow.on {
		t.Fatal("429 must never end follow")
	}
	limited = false
	r.advance(300 * time.Second)
	if v := r.view(); r.f.follow.failures != 0 || !strings.Contains(v, "next poll in 10s") {
		t.Errorf("did not recover:\n%s", v)
	}
	if len(r.f.table.Rows) != 10 {
		t.Errorf("rows lost on failure: %d", len(r.f.table.Rows))
	}
}

func TestT57FollowStopsOnRepeatedFailureAndOnAuth(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.srv.status = func(int) int { return http.StatusInternalServerError }
	for i := 0; i < 400 && r.f.follow.on; i++ {
		r.advance(time.Second)
	}
	if r.f.follow.on || !strings.Contains(r.view(), "stopped after 5 failed polls") {
		t.Fatalf("follow did not stop after repeated failures:\n%s", r.view())
	}
	n := len(r.queries())
	r.advance(10 * time.Minute)
	if len(r.queries()) != n {
		t.Error("a stopped follow kept polling")
	}

	r = t57Following(t, nil, 10)
	r.srv.status = func(int) int { return http.StatusUnauthorized }
	r.advance(10 * time.Second)
	if r.f.follow.on || !strings.Contains(r.view(), "API key rejected (HTTP 401)") {
		t.Errorf("auth failure must stop follow at once:\n%s", r.view())
	}
}

func TestT57FollowExitStopsEverythingAndDropsLateAnswer(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.advance(10 * time.Second)
	// A poll is in flight when the user leaves.
	r.srv.add(t57Events(1, t57Base.Add(-time.Second), time.Second, "alice", "")...)
	r.hold = true
	r.advance(10 * time.Second)
	if len(r.held) != 1 {
		t.Fatalf("held %d", len(r.held))
	}
	stale := insightsFollowTickMsg{Gen: r.f.follow.tickGen}
	rows := len(r.f.table.Rows)
	r.key("esc")
	if r.f.submitted || r.f.follow.on || r.f.Busy() {
		t.Fatal("esc must leave results and stop follow")
	}
	n := len(r.queries())
	r.deliverHeld()
	_, c := r.f.Update(stale)
	r.run(c)
	r.advance(5 * time.Minute)
	if len(r.queries()) != n || len(r.f.table.Rows) == rows+1 {
		t.Errorf("work continued after exit: queries %d->%d rows %d", n, len(r.queries()), len(r.f.table.Rows))
	}
	if strings.Contains(r.view(), "FOLLOW") {
		t.Errorf("follow status after exit:\n%s", r.view())
	}
	// The same screen can query again and follow again.
	r.key("enter", "f")
	if !r.f.follow.on {
		t.Error("follow cannot be restarted")
	}
}

func TestT57FollowCoverPausesRevealResumesOnce(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.advance(10 * time.Second)
	stale := insightsFollowTickMsg{Gen: r.f.follow.tickGen}
	r.srv.add(t57Events(1, t57Base.Add(-time.Second), time.Second, "alice", "")...)

	// A poll in flight when the screen is covered is dropped on arrival.
	r.hold = true
	r.advance(10 * time.Second)
	if len(r.held) != 1 {
		t.Fatalf("held %d", len(r.held))
	}
	r.f.Cover()
	rows := len(r.f.table.Rows)
	n := len(r.queries())
	r.deliverHeld()
	if len(r.f.table.Rows) != rows {
		t.Error("an answer to a poll issued before the cover was applied")
	}
	if r.f.Busy() {
		t.Error("a covered screen reports Busy")
	}
	_, c := r.f.Update(stale)
	r.run(c)
	r.advance(2 * time.Minute)
	if len(r.queries()) != n {
		t.Fatalf("polled while covered: %d -> %d", n, len(r.queries()))
	}

	// Reveal resumes with exactly one poll and one heartbeat chain.
	r.run(r.f.Reveal())
	if len(r.queries()) != n+1 {
		t.Fatalf("reveal sent %d polls, want exactly 1", len(r.queries())-n)
	}
	if len(r.f.table.Rows) != rows+1 {
		t.Errorf("the resumed poll did not catch up: rows %d", len(r.f.table.Rows))
	}
	r.run(r.f.Reveal()) // a second reveal is a no-op
	_, c = r.f.Update(stale)
	r.run(c)
	r.advance(9 * time.Second)
	if len(r.queries()) != n+1 {
		t.Errorf("duplicate heartbeat or reveal: %d queries", len(r.queries())-n)
	}
	r.advance(time.Second)
	if len(r.queries()) != n+2 {
		t.Errorf("polling did not continue: %d", len(r.queries())-n)
	}
}

func TestT57FollowCoverStopsHeartbeatChainAndDisposeEndsAll(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.f.Cover()
	_, c := r.f.Update(insightsFollowTickMsg{Gen: r.f.follow.tickGen - 1})
	if c != nil {
		t.Error("a stale heartbeat must end its chain")
	}
	r.f.Reveal()
	r.f.Dispose()
	_, c = r.f.Update(insightsFollowTickMsg{Gen: r.f.follow.tickGen})
	if c != nil || r.f.follow.on {
		t.Error("a disposed screen kept a heartbeat")
	}
	r.advance(time.Minute)
	n := len(r.queries())
	r.f.Update(fetch.InsightsResultMsg{Generation: r.f.generation, Data: nil})
	if len(r.queries()) != n {
		t.Error("dispose left work running")
	}
}

func TestT57InsightsStaleGenerationNeverApplied(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(5, t57Base.Add(-time.Minute), time.Second, "alice", "")...)
	r.hold = true
	r.key("enter")
	if !r.f.Busy() || !r.f.loading {
		t.Fatal("a running query is Busy")
	}
	gen := r.f.generation
	r.f.Update(fetch.InsightsResultMsg{Generation: gen + 7, Data: nil})
	r.f.Update(fetch.InsightsResultMsg{Generation: gen - 1, Data: nil})
	if !r.f.loading || len(r.f.table.Rows) != 0 {
		t.Fatal("a foreign generation was applied")
	}
	// Leave while loading; the old answer must not resurrect the results.
	r.key("esc")
	if r.f.submitted || r.f.loading || r.f.Busy() {
		t.Fatal("esc during load must cancel")
	}
	r.deliverHeld()
	if len(r.f.table.Rows) != 0 || r.f.submitted {
		t.Error("a cancelled query's answer was applied")
	}
	// A new query gets a new generation; a duplicate of the old one is ignored.
	r.key("enter")
	if r.f.generation == gen || len(r.f.table.Rows) != 5 {
		t.Errorf("generation reused or no rows: %d rows %d", r.f.generation, len(r.f.table.Rows))
	}
	rows := r.f.table.Rows
	r.f.Update(fetch.InsightsResultMsg{Generation: gen, Data: nil})
	if len(r.f.table.Rows) != len(rows) {
		t.Error("an old generation replaced the rows")
	}
}

func TestT57FollowRefusesFixedEnd(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(3, t57Base.Add(-48*time.Hour), time.Minute, "alice", "")...)
	r.f.timeRangeIdx = len(insightsTimeRangePresets)
	r.f.fromInput.SetValue("3d")
	r.f.toInput.SetValue("1d")
	r.key("enter")
	if !r.f.submitted || r.f.err != nil {
		t.Fatalf("custom range with an end did not run: %v\n%s", r.f.err, r.view())
	}
	r.key("f")
	if r.f.follow.on || !strings.Contains(t57Flash(r), "fixed end time") {
		t.Errorf("follow on a closed range: on=%v flash=%q", r.f.follow.on, t57Flash(r))
	}
	if !strings.Contains(r.view(), "To: ") {
		t.Errorf("the end of the range is not shown:\n%s", r.view())
	}
}

func TestT57FollowRerunKeepsFollowAndClearsMarks(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.srv.add(t57Events(1, t57Base.Add(-time.Second), time.Second, "alice", "")...)
	r.advance(10 * time.Second)
	if r.f.follow.newTotal != 1 {
		t.Fatal("setup")
	}
	r.key("r")
	if !r.f.follow.on || r.f.follow.newTotal != 0 || len(r.f.table.Marks) != 0 || len(r.f.table.Rows) != 11 {
		t.Errorf("rerun: on %v new %d rows %d", r.f.follow.on, r.f.follow.newTotal, len(r.f.table.Rows))
	}
	r.key("f")
	if r.f.follow.on || len(r.f.table.Marks) != 0 {
		t.Error("f again must stop follow")
	}
	if !strings.Contains(t57Flash(r), "Follow stopped") {
		t.Errorf("flash = %q", t57Flash(r))
	}
}

func TestT57FollowBusyIsLeaveSafe(t *testing.T) {
	r := t57Following(t, nil, 10)
	r.hold = true
	r.advance(10 * time.Second)
	if !r.f.Busy() || !r.f.SafeToLeave() || r.f.Dirty() {
		t.Errorf("busy %v safe %v dirty %v: an in-flight read must light the header and never trap the user", r.f.Busy(), r.f.SafeToLeave(), r.f.Dirty())
	}
	var _ tui.BusyScreen = r.f
	var _ tui.DirtyScreen = r.f
	var _ tui.SafeToLeaveScreen = r.f
	var _ tea.Model = r.f
}
