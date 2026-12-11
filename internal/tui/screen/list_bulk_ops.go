package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/graph"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// Batch operations on marked rows (T-5.5).
//
// Flow: A opens a chooser of what may run on exactly the marked rows (nothing
// the session cannot authorize, nothing without an installed adapter), a group
// add asks for the group through a picker, then ONE aggregate plan lists the
// frozen, ordered IDs and the profile. The plan needs the typed phrase when it
// is destructive and a lowercase y either way; paging, sorting or re-marking
// afterwards cannot change what it targets because the IDs live in the plan.
// The writes run once, Busy() holds for the whole batch, and the results view
// records every row's outcome by its position in the plan. A failure is never
// retried: failed rows stay marked, and A starts a new plan for them.

type bulkPhase int

const (
	bulkChoose  bulkPhase = iota + 1 // choosing the operation
	bulkPicking                      // the group picker is on top of this list
	bulkPreview                      // reading current state to build the plan
	bulkConfirm                      // the aggregate plan is open
	bulkRun                          // the batch is writing
	bulkResult                       // per-row outcomes
)

// bulkChoice is one thing the marked rows can be sent through.
type bulkChoice struct {
	act     actions.Action
	kind    string // group kind for an add-to-group
	generic bool   // the guarded per-ID delete, not an adapter
}

func (c bulkChoice) id() string {
	if c.generic {
		return "delete-each"
	}
	return c.act.Name + ":" + c.kind
}

func (c bulkChoice) label() string {
	l := safe(c.act.Label)
	if c.generic {
		l = "Delete"
	}
	if c.kind != "" {
		l += ": " + tui.AssocTargetLabel(graph.APITarget(c.kind))
	}
	if c.act.Destructive || c.generic {
		l += "  [destructive]"
	}
	return l
}

// bulkRow is one planned row's outcome. Index is its 0-based position in the
// frozen plan, which is the position it had in the list when the plan was made.
type bulkRow struct {
	Index   int
	ID      string
	Name    string
	Outcome string
	OK      bool
}

type bulkState struct {
	phase   bulkPhase
	chooser *component.PickList[bulkChoice]
	choice  bulkChoice
	act     actions.Action // the chosen adapter, bound to its target
	ids     []string       // frozen, in list order
	names   map[string]string
	target  string // display name of the picked group
	gen     int64
	confirm *component.Confirm
	pending tea.Cmd
	ran     bool
	pick    *struct{ id, name string }
	rows    []bulkRow
	status  string
	message string
	scroll  int
}

// bulkMemo caches what may run on the current marks, so Bindings (called every
// frame) never re-reads the rows.
type bulkMemo struct {
	rev, built int
	sess       *session.Session
	ids        []string
	names      map[string]string
	choices    []bulkChoice
}

type bulkPreviewMsg struct {
	gen  int64
	plan *session.Plan
	err  error
}

type bulkResultMsg struct {
	gen int64
	res actions.Result
	err error
}

func (l *ListScreen) bulkBusy() bool {
	return l.bulk != nil && (l.bulk.phase == bulkPreview || l.bulk.phase == bulkRun)
}

func (l *ListScreen) bulkRunning() bool { return l.bulk != nil && l.bulk.phase == bulkRun }

// bulkAllowed is the batch verbs the chooser may offer.
var bulkAllowed = []string{"delete", "lock", "add-to-group"}

// bulkChoices are the operations available for exactly the marked rows.
func (l *ListScreen) bulkChoices() []bulkChoice {
	m := &l.memo
	if m.built == m.rev && m.built != 0 && m.sess == l.session {
		return m.choices
	}
	m.built, m.sess, m.ids, m.names, m.choices = m.rev, l.session, nil, nil, nil
	if l.onSelect != nil || !writable(l.session) || len(l.marks) == 0 {
		return nil
	}
	m.names = map[string]string{}
	for _, row := range l.markedRows() {
		id := tui.RowID(row, l.entry.Schema.IDField)
		m.ids = append(m.ids, id)
		m.names[id] = component.ExtractName(row, l.entry.Schema.NameField)
	}
	var lock, add, del []bulkChoice
	for _, a := range actions.For(l.session, l.entry.Key, m.ids) {
		switch {
		case !slices.Contains(bulkAllowed, a.Name):
		case a.Name == "lock":
			lock = append(lock, bulkChoice{act: a})
		case a.Name == "delete":
			del = append(del, bulkChoice{act: a})
		case len(a.TargetKinds) == 0:
		default:
			for _, k := range a.TargetKinds {
				if _, ok := targetEntry(k); ok {
					add = append(add, bulkChoice{act: a, kind: k})
				}
			}
		}
	}
	e := l.entry
	if len(del) == 0 && hasVerb(e.Schema.Verbs, "delete") && e.PivotTargetKey == "" && e.ListEndpoint != "" &&
		(e.ClientType == tui.ClientV1 || e.ClientType == tui.ClientV2) && registryWriteAvailable(l.session, e, "delete") {
		del = append(del, bulkChoice{generic: true, act: actions.Action{Name: "delete", Label: "Delete", Destructive: true}})
	}
	m.choices = append(append(lock, add...), del...)
	return m.choices
}

// openBulk starts the chooser for the marked rows.
func (l *ListScreen) openBulk() tea.Cmd {
	if l.bulk != nil || l.onSelect != nil || l.filterBar.Focused() || len(l.marks) == 0 {
		return nil
	}
	if !writable(l.session) {
		return writeBlockedFlash(l.session, "")
	}
	choices := l.bulkChoices()
	if len(choices) == 0 {
		return teach("No batch action is available for these rows")()
	}
	pl := component.NewPickList(component.PickListOptions[bulkChoice]{
		ID: bulkChoice.id, Search: bulkChoice.label, Render: bulkChoice.label, Noun: "actions",
	})
	pl.SetItems(choices)
	l.bulk = &bulkState{phase: bulkChoose, chooser: pl, ids: slices.Clone(l.memo.ids), names: l.memo.names}
	return nil
}

func (l *ListScreen) closeBulk() tea.Cmd { l.bulk = nil; return nil }

// chooseBulk runs when Enter is pressed in the chooser.
func (l *ListScreen) chooseBulk(c bulkChoice) tea.Cmd {
	st := l.bulk
	st.chooser, st.choice, st.act = nil, c, c.act
	switch {
	case c.generic:
		return l.previewEach()
	case c.kind != "":
		e, ok := targetEntry(c.kind)
		if !ok {
			l.bulk = nil
			return flashCmd("No list to choose a "+safe(c.kind)+" from", component.Warn)
		}
		st.phase = bulkPicking
		picker := NewListPickerForDestination(e, session.Destination{Resource: e.Key}, func(id, name string) tea.Cmd {
			if l.bulk == st {
				st.pick = &struct{ id, name string }{id, name}
			}
			return popCmd()
		})
		return func() tea.Msg { return tui.PushScreenMsg{Screen: picker} }
	}
	return l.startBulkPreview(st.act)
}

// Reveal runs when the group picker goes away: review the add if a group was
// chosen, otherwise drop the batch.
func (l *ListScreen) Reveal() tea.Cmd {
	st := l.bulk
	if st == nil || st.phase != bulkPicking {
		return nil
	}
	if st.pick == nil {
		l.bulk = nil
		return nil
	}
	p := st.pick
	st.pick = nil
	st.target = safe(p.name)
	if st.target == "" {
		st.target = safe(p.id)
	}
	st.act = st.choice.act.WithTarget(actions.Target{Kind: st.choice.kind, ID: p.id})
	return l.startBulkPreview(st.act)
}

// startBulkPreview reads what the adapter needs and builds its aggregate plan.
// It writes nothing.
func (l *ListScreen) startBulkPreview(act actions.Action) tea.Cmd {
	st := l.bulk
	if act.Preview == nil {
		l.bulk = nil
		return writeBlockedFlash(l.session, "this action has no review step")
	}
	st.phase, st.gen = bulkPreview, fetch.NextGeneration()
	gen := st.gen
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	return tea.Batch(l.tick(), func() tea.Msg {
		defer cancel()
		plan, err := act.Preview(ctx)
		return bulkPreviewMsg{gen: gen, plan: plan, err: err}
	})
}

func (l *ListScreen) bulkPreviewed(m bulkPreviewMsg) tea.Cmd {
	st := l.bulk
	if st == nil || st.phase != bulkPreview || m.gen != st.gen {
		if m.plan != nil {
			m.plan.Invalidate()
		}
		return nil
	}
	err := m.err
	if err == nil && (m.plan == nil || m.plan.Details().Count != len(st.ids)) {
		err = fmt.Errorf("the plan does not cover exactly the %d marked rows", len(st.ids))
	}
	if err != nil {
		if m.plan != nil {
			m.plan.Invalidate()
		}
		l.bulk = nil
		return flashCmd("Review failed: "+safe(err.Error()), component.Error)
	}
	return l.openBulkConfirm(m.plan, l.runBulkAction)
}

func (l *ListScreen) openBulkConfirm(plan *session.Plan, cb func(session.Action)) tea.Cmd {
	st := l.bulk
	st.confirm = component.NewConfirm(l.session, plan, cb)
	st.confirm.SetSize(max(l.width, 40), max(l.height-3, 8))
	st.phase = bulkConfirm
	return nil
}

// previewEach builds the aggregate plan for the guarded per-ID delete. All
// validation happens here, before anything can run.
func (l *ListScreen) previewEach() tea.Cmd {
	st, e := l.bulk, l.entry
	if st.ids == nil || e.ListEndpoint == "" || (e.ClientType != tui.ClientV1 && e.ClientType != tui.ClientV2) {
		l.bulk = nil
		return writeBlockedFlash(l.session, "this resource has no delete endpoint")
	}
	for _, id := range st.ids {
		if strings.TrimSpace(id) == "" {
			l.bulk = nil
			return flashCmd("A marked row has no ID; nothing was planned", component.Error)
		}
	}
	payload, _ := json.Marshal(map[string]any{"operation": "delete", "count": len(st.ids)})
	a := session.NewAction(e.WritePath("delete"), st.ids, payload)
	if err := l.session.Check(a); err != nil {
		l.bulk = nil
		return writeBlockedFlash(l.session, safe(err.Error()))
	}
	name := ""
	if len(st.ids) == 1 {
		name = st.names[st.ids[0]]
	}
	// before is only the count: no row content can reach the plan.
	before, _ := json.Marshal(map[string]any{"count": len(st.ids)})
	return l.openBulkConfirm(session.NewPlan(l.session, a, before, name), l.runBulkEach)
}

// runBulkAction is the confirmation callback for an adapter: it runs only
// after the plan authorized exactly the reviewed action.
func (l *ListScreen) runBulkAction(a session.Action) {
	st := l.bulk
	st.ran = true
	if !slices.Equal(a.Targets, st.ids) {
		st.pending = flashCmd("The targets changed after review; plan again", component.Error)
		return
	}
	st.phase, st.gen = bulkRun, fetch.NextGeneration()
	gen, act := st.gen, st.act
	st.pending = tea.Batch(l.tick(), func() tea.Msg {
		res, err := act.Run(context.Background(), a)
		return bulkResultMsg{gen: gen, res: res, err: err}
	})
}

// runBulkEach deletes the frozen IDs one by one through the existing guarded
// fetcher delete, under the single authorization of the aggregate plan.
func (l *ListScreen) runBulkEach(a session.Action) {
	st := l.bulk
	st.ran = true
	if !slices.Equal(a.Targets, st.ids) {
		st.pending = flashCmd("The targets changed after review; plan again", component.Error)
		return
	}
	s, f, e := l.session, l.fetcher, l.entry
	auth, err := s.Authorize(a)
	if err != nil {
		st.pending = writeBlockedFlash(s, safe(err.Error()))
		return
	}
	st.phase, st.gen = bulkRun, fetch.NextGeneration()
	gen := st.gen
	// The one authorization is burned when the batch starts, so replaying this
	// command writes nothing; each delete then rechecks policy through its guard.
	guard := func() error { return s.Check(a) }
	st.pending = tea.Batch(l.tick(), func() tea.Msg {
		var res actions.Result
		if err := auth.Consume(s, a); err != nil {
			return bulkResultMsg{gen: gen, res: actions.Result{Status: actions.StatusFailed}, err: err}
		}
		for _, id := range a.Targets {
			var cmd tea.Cmd
			if e.ClientType == tui.ClientV1 {
				cmd = f.DeleteV1(e.Key, e.ListEndpoint, id, gen, guard)
			} else {
				cmd = f.DeleteV2(e.Key, e.ListEndpoint, id, gen, guard)
			}
			if m, ok := cmd().(fetch.MutationResultMsg); !ok || m.Err != nil {
				msg := "no result"
				if ok {
					msg = m.Err.Error()
				}
				res.Failed = append(res.Failed, actions.Failure{ID: id, Error: msg})
			} else {
				res.Done = append(res.Done, id)
			}
		}
		res.Status = actions.StatusApplied
		switch {
		case len(res.Done) == 0:
			res.Status = actions.StatusFailed
		case len(res.Failed) > 0:
			res.Status = actions.StatusPartial
		}
		res.Message = fmt.Sprintf("%d of %d deleted", len(res.Done), len(a.Targets))
		return bulkResultMsg{gen: gen, res: res}
	})
}

// bulkConfirmKey hands a key to the open plan and collects what it started.
func (l *ListScreen) bulkConfirmKey(msg tea.KeyMsg) tea.Cmd {
	st := l.bulk
	if st == nil || st.phase != bulkConfirm || st.confirm == nil {
		return nil // every other phase ignores keys it has no binding for
	}
	st.ran = false
	st.confirm.Update(msg)
	if st.confirm.Confirming() {
		return nil
	}
	cmd := st.pending
	st.pending = nil
	if st.phase == bulkRun {
		return cmd
	}
	l.bulk = nil
	if !st.ran && msg.String() == "y" {
		return writeBlockedFlash(l.session, "the reviewed plan could not be authorized")
	}
	return cmd
}

// statusWord says what JumpCloud acknowledged for a row, never more.
func statusWord(status string) string {
	switch status {
	case actions.StatusApplied:
		return "done"
	case actions.StatusAccepted:
		return "accepted, not verified"
	case actions.StatusQueued:
		return "queued, not yet run"
	case actions.StatusUnverified:
		return "not confirmed"
	}
	return "done"
}

// bulkRows records every planned row's outcome by its original position.
func bulkRows(st *bulkState, res actions.Result, err error) []bulkRow {
	done := map[string]bool{}
	for _, id := range res.Done {
		done[id] = true
	}
	failed := map[string]string{}
	for _, f := range res.Failed {
		failed[f.ID] = f.Error
	}
	rows := make([]bulkRow, len(st.ids))
	for i, id := range st.ids {
		r := bulkRow{Index: i, ID: id, Name: st.names[id]}
		switch msg, bad := failed[id]; {
		case bad:
			r.Outcome = "FAILED: " + msg
		case done[id]:
			r.OK, r.Outcome = res.Status != actions.StatusUnverified, statusWord(res.Status)
		case err != nil:
			r.Outcome = "NOT ATTEMPTED: " + err.Error()
		default:
			r.Outcome = "NO RESULT"
		}
		rows[i] = r
	}
	return rows
}

// bulkDone records the result. Failed rows stay marked so A can plan a retry;
// nothing re-runs by itself.
func (l *ListScreen) bulkDone(m bulkResultMsg) tea.Cmd {
	st := l.bulk
	if st == nil || st.phase != bulkRun || m.gen != st.gen {
		return nil
	}
	st.phase, st.status = bulkResult, m.res.Status
	if st.status == "" {
		st.status = actions.StatusFailed
	}
	st.rows = bulkRows(st, m.res, m.err)
	st.message = safe(m.res.Message)
	if st.message == "" && m.err != nil {
		st.message = safe(m.err.Error())
	}
	ok, bad := 0, 0
	l.marks = map[string]bool{}
	for _, r := range st.rows {
		if r.OK {
			ok++
		} else {
			bad++
			l.marks[r.ID] = true
		}
	}
	l.anchor = ""
	sev := component.Error
	switch st.status {
	case actions.StatusApplied:
		sev = component.Success
	case actions.StatusAccepted, actions.StatusQueued:
		sev = component.Info
	case actions.StatusPartial, actions.StatusUnverified:
		sev = component.Warn
	}
	text := fmt.Sprintf("%s: %d ok, %d not ok of %d", safe(st.label()), ok, bad, len(st.rows))
	if l.fetcher != nil && l.fetcher.Cache != nil {
		for _, k := range st.touched(l.entry.Key) {
			l.fetcher.Cache.InvalidateResource(k)
		}
	}
	return tea.Batch(flashCmd(text, sev), l.refresh())
}

// label is the batch in one phrase.
func (st *bulkState) label() string {
	l := strings.TrimSuffix(st.choice.label(), "  [destructive]")
	if st.target != "" {
		l += " (" + st.target + ")"
	}
	return l
}

// touched are the resources whose cached lists the batch made stale.
func (st *bulkState) touched(own string) []string {
	out := []string{own}
	if st.choice.kind != "" {
		if e, ok := targetEntry(st.choice.kind); ok {
			out = append(out, e.Key)
		}
	}
	return out
}
