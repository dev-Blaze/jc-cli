package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// Follow mode polls the same frozen query on a heartbeat. The rules:
//   - never sooner than insightsFollowInterval after the previous poll was sent,
//     and never while another query is outstanding;
//   - each poll starts insightsFollowOverlap before the newest event known, and
//     events are de-duplicated by stable id, so a late-indexed event is caught
//     and a re-fetched one is not counted twice;
//   - history is bounded to insightsMaxRows;
//   - a 429 (or other failure) backs off exponentially; a 429 never ends follow,
//     other failures end it after insightsFollowMaxFailures in a row, and an
//     auth failure ends it at once;
//   - cover, leave and dispose stop the heartbeat and orphan any in-flight poll
//     (its answer is dropped); reveal restarts exactly one heartbeat.
const (
	insightsFollowInterval    = 10 * time.Second
	insightsFollowMaxDelay    = 5 * time.Minute
	insightsFollowOverlap     = 2 * time.Minute
	insightsFollowLimit       = 500
	insightsFollowMaxFailures = 5
)

// insightsTickSeq makes every heartbeat chain's generation unique for the
// process, so a tick from an old chain can never be taken for the live one.
var insightsTickSeq atomic.Uint64

// insightsFollowTickMsg is the one-second heartbeat: it drives the countdown and
// the due check. It carries the chain generation it was started under.
type insightsFollowTickMsg struct{ Gen uint64 }

type insightsFollow struct {
	on       bool
	tickGen  uint64
	nextPoll time.Time
	failures int
	err      string // typed reason of the last failed poll
	stopped  string // why follow ended by itself
	newKeys  map[string]bool
	newTotal int
	gap      bool // the last poll hit its cap: events in between were not fetched
	trimmed  bool
}

// clearData forgets what a result set accumulated; on and tickGen survive.
func (s *insightsFollow) clearData() {
	s.newKeys, s.newTotal, s.gap, s.trimmed = nil, 0, false, false
	s.err, s.stopped, s.failures = "", "", 0
}

// afterQuery restarts the poll clock when a user-started query lands.
func (s *insightsFollow) afterQuery(now time.Time) {
	if s.on {
		s.nextPoll = now.Add(insightsFollowInterval)
	}
}

// insightsTick is tea.Tick; tests replace it so no test sleeps.
var insightsTick = tea.Tick

func (f *InsightsFormScreen) heartbeat() tea.Cmd {
	g := f.follow.tickGen
	return insightsTick(time.Second, func(time.Time) tea.Msg { return insightsFollowTickMsg{Gen: g} })
}

func (f *InsightsFormScreen) toggleFollow() tea.Cmd {
	if f.follow.on {
		f.stopFollow("")
		return flashCmd("Follow stopped", component.Info)
	}
	if !f.spec.window.end.IsZero() {
		return flashCmd("Cannot follow a query with a fixed end time; clear the end time", component.Warn)
	}
	f.follow.clearData()
	f.follow.on = true
	f.follow.tickGen = insightsTickSeq.Add(1)
	f.fEpoch++
	next := f.now()
	if due := f.fetchedAt.Add(insightsFollowInterval); due.After(next) {
		next = due
	}
	f.follow.nextPoll = next
	return tea.Batch(f.maybePoll(), f.heartbeat(), flashCmd("Following: polling every 10s, new events marked *", component.Info))
}

// stopFollow ends follow; reason is shown on the follow line when not empty.
func (f *InsightsFormScreen) stopFollow(reason string) {
	f.follow.on = false
	f.follow.tickGen = insightsTickSeq.Add(1)
	f.fEpoch++
	f.follow.newKeys, f.follow.newTotal, f.follow.err, f.follow.failures = nil, 0, "", 0
	f.follow.stopped = reason
	f.table.Marks = nil
	f.table.Revision++
}

func (f *InsightsFormScreen) onFollowTick(m insightsFollowTickMsg) tea.Cmd {
	if m.Gen != f.follow.tickGen || !f.follow.on || f.covered || f.disposed || !f.submitted {
		return nil // an old chain, or follow is not running: the chain ends here
	}
	return tea.Batch(f.maybePoll(), f.heartbeat())
}

// maybePoll sends a poll only when one is due and nothing else is outstanding.
func (f *InsightsFormScreen) maybePoll() tea.Cmd {
	if !f.follow.on || f.covered || f.disposed || f.req != nil || f.loading {
		return nil
	}
	now := f.now()
	if now.Before(f.follow.nextPoll) {
		return nil
	}
	f.follow.nextPoll = now.Add(insightsFollowInterval)
	return f.issue(reqFollow, insightsFollowLimit, f.pollStart())
}

// pollStart is where the next poll's window begins: an overlap before the
// newest event known, never before the query's own start.
func (f *InsightsFormScreen) pollStart() time.Time {
	start := f.spec.window.start
	var newest time.Time
	for i, r := range f.table.Rows {
		if i >= 20 {
			break
		}
		if t, ok := insightsEventTime(r); ok && t.After(newest) {
			newest = t
		}
	}
	if !newest.IsZero() {
		if s := newest.Add(-insightsFollowOverlap).Truncate(time.Second); s.After(start) {
			start = s
		}
	}
	return start
}

func (f *InsightsFormScreen) onPoll(req *insightsReq, msg fetch.InsightsResultMsg) tea.Cmd {
	if req.fEpoch != f.fEpoch || !f.follow.on || f.covered {
		return nil // orphaned by a toggle, a cover or a new query; the overlap re-covers it
	}
	now := f.now()
	if msg.Err != nil {
		return f.pollFailed(msg.Err, now)
	}
	s := &f.follow
	s.failures, s.err = 0, ""
	s.nextPoll = now.Add(insightsFollowInterval)
	data := msg.Data
	s.gap = len(data) > req.want
	if s.gap {
		data = data[:req.want]
	}
	f.mergeFollow(data)
	f.fetchedAt = now
	return nil
}

func (f *InsightsFormScreen) pollFailed(err error, now time.Time) tea.Cmd {
	s := &f.follow
	info := describeInsightsErr(err)
	s.failures++
	s.err = info.title
	switch {
	case info.fatal:
		f.stopFollow("stopped: " + info.title)
	case !info.rateLimited && s.failures >= insightsFollowMaxFailures:
		f.stopFollow(fmt.Sprintf("stopped after %d failed polls: %s", s.failures, info.title))
	default:
		delay := insightsFollowInterval << min(s.failures, 10)
		if delay > insightsFollowMaxDelay || delay <= 0 {
			delay = insightsFollowMaxDelay
		}
		s.nextPoll = now.Add(delay)
	}
	return nil
}

// mergeFollow adds events not seen before, newest first, bounds the history and
// keeps the focused event focused. It returns how many were new.
func (f *InsightsFormScreen) mergeFollow(data []json.RawMessage) int {
	var fresh []json.RawMessage
	freshKeys := map[string]bool{}
	for _, r := range data {
		k := insightsEventKey(r)
		if f.seen[k] || freshKeys[k] {
			continue
		}
		freshKeys[k] = true
		fresh = append(fresh, r)
	}
	if len(fresh) == 0 {
		return 0
	}
	focus := f.focusedKey()
	idx, off := f.table.Cursor, f.table.Offset

	type stamped struct {
		row json.RawMessage
		ts  time.Time
	}
	all := make([]stamped, 0, len(fresh)+len(f.table.Rows))
	for _, r := range append(fresh, f.table.Rows...) {
		t, _ := insightsEventTime(r)
		all = append(all, stamped{r, t})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].ts.After(all[j].ts) })
	if len(all) > insightsMaxRows {
		all = all[:insightsMaxRows]
		f.follow.trimmed, f.more = true, true
	}
	rows := make([]json.RawMessage, len(all))
	for i, a := range all {
		rows[i] = a.row
	}
	f.table.Rows = rows
	f.table.Revision++
	for k := range freshKeys {
		f.seen[k] = true
	}
	f.follow.newKeys = freshKeys
	f.follow.newTotal += len(fresh)
	f.restoreFocus(focus, idx, off)
	f.table.Marks = map[int]bool{}
	for i, r := range rows {
		if freshKeys[insightsEventKey(r)] {
			f.table.Marks[i] = true
		}
	}
	f.colsDirty = true
	return len(fresh)
}

// followLines is the follow status: what it is doing and when it acts next,
// then any caveat about completeness.
func (f *InsightsFormScreen) followLines() []string {
	s := &f.follow
	if !s.on {
		if s.stopped != "" {
			return []string{style.Error.Render("Follow " + s.stopped + " (f: restart)")}
		}
		return nil
	}
	line := "FOLLOW on"
	switch {
	case f.req != nil && f.req.kind == reqFollow:
		line += "  polling" + style.Glyphs().Ellipsis
	case s.err != "":
		line += fmt.Sprintf("  %s, retry in %s", s.err, until(s.nextPoll.Sub(f.now())))
	default:
		line += "  next poll in " + until(s.nextPoll.Sub(f.now()))
	}
	out := []string{style.ResourceVerbs.Render(line)}
	var notes []string
	if s.gap {
		notes = append(notes, fmt.Sprintf("gap: over %d events in one poll (r: reload)", insightsFollowLimit))
	}
	if s.trimmed {
		notes = append(notes, fmt.Sprintf("oldest trimmed (max %d)", insightsMaxRows))
	}
	if len(notes) > 0 {
		out = append(out, style.Help.Render(strings.Join(notes, "  ")))
	}
	return out
}

func until(d time.Duration) string {
	if d <= 0 {
		return "now"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int((d+time.Second-1)/time.Second))
	}
	return d.Round(time.Second).String()
}

// Cover pauses follow: the heartbeat ends and an in-flight poll is orphaned.
// An already-issued first-page query may still land.
func (f *InsightsFormScreen) Cover() tea.Cmd {
	f.covered = true
	f.follow.tickGen = insightsTickSeq.Add(1)
	f.fEpoch++
	return nil
}

// Reveal resumes follow with exactly one heartbeat chain and, when due and
// nothing is outstanding, one poll.
func (f *InsightsFormScreen) Reveal() tea.Cmd {
	if f.disposed || !f.covered {
		return nil
	}
	f.covered = false
	if !f.follow.on || !f.submitted {
		return nil
	}
	f.follow.tickGen = insightsTickSeq.Add(1)
	return tea.Batch(f.maybePoll(), f.heartbeat())
}

// Dispose ends everything: no heartbeat, no poll, no answer applied.
func (f *InsightsFormScreen) Dispose() {
	f.disposed, f.covered = true, true
	f.follow.on = false
	f.follow.tickGen = insightsTickSeq.Add(1)
	f.fEpoch++
	f.qEpoch++
	f.req = nil
}

// insightsErrInfo is a typed Insights failure.
type insightsErrInfo struct {
	title       string
	rateLimited bool
	fatal       bool // retrying cannot help: credentials or permission
}

func describeInsightsErr(err error) insightsErrInfo {
	var ae *api.APIError
	var ne net.Error
	switch {
	case errors.As(err, &ae):
		switch {
		case ae.StatusCode == http.StatusTooManyRequests:
			return insightsErrInfo{title: "rate limited (HTTP 429)", rateLimited: true}
		case ae.StatusCode == http.StatusUnauthorized:
			return insightsErrInfo{title: "API key rejected (HTTP 401)", fatal: true}
		case ae.StatusCode == http.StatusForbidden:
			return insightsErrInfo{title: "permission denied (HTTP 403)", fatal: true}
		case ae.StatusCode >= 500:
			return insightsErrInfo{title: fmt.Sprintf("JumpCloud server error (HTTP %d)", ae.StatusCode)}
		}
		return insightsErrInfo{title: fmt.Sprintf("request failed (HTTP %d)", ae.StatusCode)}
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return insightsErrInfo{title: "timed out"}
	case errors.Is(err, context.Canceled):
		return insightsErrInfo{title: "cancelled"}
	}
	return insightsErrInfo{title: "request failed"}
}
