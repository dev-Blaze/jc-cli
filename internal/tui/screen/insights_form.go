package screen

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// Time range presets for the insights form; one more choice, "custom", follows.
var insightsTimeRangePresets = []string{"1h", "6h", "24h", "7d", "30d"}

const (
	// insightsPageSize is one page of results; "n" loads another, up to
	// insightsMaxRows. Beyond that the screen says more exist.
	insightsPageSize = 100
	insightsMaxRows  = 1000
)

// Form fields. The visual order is service, time, [start, end], event type.
const (
	fService = iota
	fTime
	fEvent
	fFrom
	fTo
)

type insightsReqKind uint8

const (
	reqRun    insightsReqKind = iota // a user-started query
	reqMore                          // a bigger page of the same query
	reqFollow                        // a follow-mode poll
)

// insightsReq is the one outstanding query. A result is applied only when it
// answers this request's generation and the epoch it was issued under.
type insightsReq struct {
	gen    int64
	kind   insightsReqKind
	want   int    // rows wanted; the query asks for one more to learn if more exist
	qEpoch uint64 // query epoch (changes when the result set is left or replaced)
	fEpoch uint64 // follow epoch (changes on toggle, cover, reveal and new query)
}

// InsightsFormScreen queries Directory Insights events: a form, then results.
type InsightsFormScreen struct {
	entry   tui.ResourceEntry
	session *session.Session

	// Requested scope (see InsightsScopeSpec). scopeErr set means the destination's
	// scope did not parse: the screen refuses to query rather than run unfiltered.
	scope    InsightsScopeSpec
	scopeErr string
	runOnce  bool // run the prefilled query when the screen starts

	serviceIdx   int
	timeRangeIdx int // index into presets; len(presets) is "custom"
	eventType    textinput.Model
	fromInput    textinput.Model
	toInput      textinput.Model
	focusedField int
	suggest      []string
	suggestIdx   int
	formErrs     []string

	fetcher    *fetch.Fetcher
	fetcherSet bool
	table      component.Table
	spinner    spinner.Model
	frame      int
	ticking    bool
	now        func() time.Time

	// Results.
	spec       insightsSpec
	submitted  bool
	loading    bool
	err        error // the first query's failure
	pageErr    error // a later page's failure; rows stay
	more       bool  // older events exist beyond rows
	fetchedAt  time.Time
	startedAt  time.Time
	generation int64
	req        *insightsReq
	qEpoch     uint64
	fEpoch     uint64
	seen       map[string]bool
	follow     insightsFollow

	covered, disposed bool
	width, height     int
	colsDirty         bool
	visibleCols       int
}

// NewInsightsFormScreen creates an insights query form screen.
func NewInsightsFormScreen(entry tui.ResourceEntry) *InsightsFormScreen {
	input := func(placeholder string, limit int) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.Prompt = "" // the row's own "> " marks focus; a second one would read as two focused rows
		ti.CharLimit = limit
		return ti
	}
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner

	return &InsightsFormScreen{
		entry:        entry,
		timeRangeIdx: 2, // "24h"
		eventType:    input("e.g. user_login (optional)", 128),
		fromInput:    input("6h, 2024-01-15 or RFC 3339", 40),
		toInput:      input("empty = now", 40),
		spinner:      sp,
		fetcher:      fetch.NewDetachedFetcher(),
		table:        component.Table{Columns: insightsDefaultFields, Specs: insightsSpecs()},
		now:          func() time.Time { return api.InsightsNowFunc() },
		seen:         map[string]bool{},
	}
}

// NewInsightsFormScreenForDestination opens the form with a destination's
// InsightsScope (see insights_scope.go) applied: the object (user or device) is fixed, and the service
// and time preset are prefilled. A valid scope runs at once so the
// events are on screen; one that does not parse runs nothing.
func NewInsightsFormScreenForDestination(entry tui.ResourceEntry, dest session.Destination) *InsightsFormScreen {
	f := NewInsightsFormScreen(entry)
	f.applyScope(dest.InsightsScope)
	return f
}

func (f *InsightsFormScreen) applyScope(raw string) {
	sc, err := ParseInsightsScope(raw)
	if err != nil {
		f.scopeErr = err.Error()
		return
	}
	if sc.Empty() {
		return
	}
	f.scope = sc
	f.runOnce = true
	for i, s := range api.ValidInsightsServices {
		if s == sc.Service {
			f.serviceIdx = i
		}
	}
	if sc.Last != "" {
		for i, p := range insightsTimeRangePresets {
			if p == sc.Last {
				f.timeRangeIdx = i
			}
		}
	}
}

// insightsDefaultFields are the default columns for insights results.
var insightsDefaultFields = []string{"timestamp", "event_type", "initiated_by", "client_ip", "success"}

// insightsSpecs shows who initiated an event by name, not as a JSON object.
func insightsSpecs() []component.Column {
	specs := make([]component.Column, len(insightsDefaultFields))
	for i, k := range insightsDefaultFields {
		specs[i] = component.Column{Key: k, Title: k}
	}
	specs[0].Renderer = func(raw json.RawMessage) string { // whole seconds: the detail screen has the rest
		var v string
		if json.Unmarshal(raw, &v) == nil {
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				return t.UTC().Format("2006-01-02T15:04:05Z")
			}
			return v
		}
		return string(raw)
	}
	specs[2].Renderer = func(raw json.RawMessage) string {
		var o map[string]any
		if json.Unmarshal(raw, &o) == nil {
			for _, k := range []string{"username", "email", "id"} {
				if v, ok := o[k].(string); ok && v != "" {
					return v
				}
			}
		}
		return strings.Trim(string(raw), `"`)
	}
	return specs
}

// SetFetcher allows injecting a custom fetcher (for tests).
func (f *InsightsFormScreen) SetFetcher(ft *fetch.Fetcher) {
	f.fetcher, f.fetcherSet = ft, true
}

// SetSession attaches the session; its fetcher is used unless one was injected.
func (f *InsightsFormScreen) SetSession(s *session.Session) {
	f.session = s
	if s != nil && s.Fetcher() != nil && !f.fetcherSet {
		f.fetcher = s.Fetcher()
	}
}

func (f *InsightsFormScreen) Title() string { return "Directory Insights" }

func (f *InsightsFormScreen) Init() tea.Cmd {
	if f.runOnce {
		f.runOnce = false
		return f.submitQuery()
	}
	return nil
}

// Busy lights the header while a query is in flight. Both are reads, so leaving
// only drops the answer (SafeToLeave).
func (f *InsightsFormScreen) Busy() bool {
	return f.loading || (f.req != nil && f.req.kind == reqFollow && f.req.fEpoch == f.fEpoch)
}

// SafeToLeave: nothing here is written; a leave discards the pending answer.
func (f *InsightsFormScreen) SafeToLeave() bool { return true }

// Dirty: query fields are cheap to re-enter, so they never block leaving.
func (f *InsightsFormScreen) Dirty() bool { return false }

// TextInputActive reports whether a form text field owns the keyboard.
func (f *InsightsFormScreen) TextInputActive() bool {
	return !f.submitted && f.textField(f.focusedField)
}

func (f *InsightsFormScreen) textField(id int) bool {
	return id == fEvent || id == fFrom || id == fTo
}

func (f *InsightsFormScreen) custom() bool { return f.timeRangeIdx >= len(insightsTimeRangePresets) }

func (f *InsightsFormScreen) order() []int {
	o := []int{fService, fTime}
	if f.custom() {
		o = append(o, fFrom, fTo)
	}
	return append(o, fEvent)
}

func (f *InsightsFormScreen) inputOf(id int) *textinput.Model {
	switch id {
	case fFrom:
		return &f.fromInput
	case fTo:
		return &f.toInput
	}
	return &f.eventType
}

// focus moves the form focus; only text fields take the cursor.
func (f *InsightsFormScreen) focus(id int) {
	f.eventType.Blur()
	f.fromInput.Blur()
	f.toInput.Blur()
	f.focusedField = id
	if f.textField(id) {
		f.inputOf(id).Focus()
	}
	f.refreshSuggest()
}

func (f *InsightsFormScreen) moveFocus(delta int) {
	o := f.order()
	at := 0
	for i, id := range o {
		if id == f.focusedField {
			at = i
		}
	}
	f.focus(o[(at+delta+len(o))%len(o)])
}

func (f *InsightsFormScreen) refreshSuggest() {
	f.suggest, f.suggestIdx = nil, 0
	if f.focusedField != fEvent {
		return
	}
	typed := strings.TrimSpace(f.eventType.Value())
	s := insightsEventSuggestions(api.ValidInsightsServices[f.serviceIdx], typed, 4)
	if len(s) == 1 && strings.EqualFold(s[0], typed) {
		s = nil // already typed in full
	}
	f.suggest = s
}

func (f *InsightsFormScreen) cycleField(delta int) {
	switch f.focusedField {
	case fService:
		n := len(api.ValidInsightsServices)
		f.serviceIdx = (f.serviceIdx + delta + n) % n
	case fTime:
		n := len(insightsTimeRangePresets) + 1
		f.timeRangeIdx = (f.timeRangeIdx + delta + n) % n
	}
}

func (f *InsightsFormScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		f.width, f.height = msg.Width, msg.Height
		f.table.Width = msg.Width
		f.colsDirty = true
		w := max(10, msg.Width-20)
		f.eventType.Width, f.fromInput.Width, f.toInput.Width = w, w, w
		return f, nil

	case fetch.InsightsResultMsg:
		return f, f.onResult(msg)

	case insightsFollowTickMsg:
		return f, f.onFollowTick(msg)

	case spinner.TickMsg:
		if !f.loading {
			f.ticking = false
			return f, nil
		}
		var cmd tea.Cmd
		f.spinner, cmd = f.spinner.Update(msg)
		f.frame++
		return f, cmd

	case tea.MouseMsg:
		f.mouse(msg)
		return f, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(f.Bindings()).Dispatch(msg); ok {
			return f, cmd
		}
		if !f.submitted && f.textField(f.focusedField) {
			in := f.inputOf(f.focusedField)
			var cmd tea.Cmd
			*in, cmd = in.Update(msg)
			f.refreshSuggest()
			return f, cmd
		}
	}
	return f, nil
}

// Bindings are the actions for the current mode; footer, help and dispatch
// all read this one list.
func (f *InsightsFormScreen) Bindings() []binding.Binding {
	switch {
	case f.submitted:
		return f.resultBindings()
	case f.textField(f.focusedField):
		return f.textBindings()
	}
	return f.fieldBindings()
}

func (f *InsightsFormScreen) fieldBindings() []binding.Binding {
	cycle := func(d int) func() tea.Cmd { return func() tea.Cmd { f.cycleField(d); return nil } }
	move := func(d int) func() tea.Cmd { return func() tea.Cmd { f.moveFocus(d); return nil } }
	return []binding.Binding{
		adv(groupAct, 90, "enter", "run query", []string{"enter"}, f.submitQuery, nil),
		adv(groupAct, 80, "h/l", "change", []string{"l", "right"}, cycle(1), nil),
		hid(cycle(-1), nil, "h", "left"),
		adv(groupNav, 70, "j/k", "field", []string{"j", "down", "tab"}, move(1), nil),
		hid(move(-1), nil, "k", "up", "shift+tab"),
		adv(groupNav, 60, "esc", "back", []string{"esc"}, popCmd, nil),
	}
}

func (f *InsightsFormScreen) textBindings() []binding.Binding {
	move := func(d int) func() tea.Cmd { return func() tea.Cmd { f.moveFocus(d); return nil } }
	suggesting := func() bool { return f.focusedField == fEvent && len(f.suggest) > 0 }
	pick := func(d int) func() tea.Cmd {
		return func() tea.Cmd {
			f.suggestIdx = (f.suggestIdx + d + len(f.suggest)) % len(f.suggest)
			return nil
		}
	}
	complete := func() bool {
		return suggesting() && !strings.EqualFold(f.suggest[f.suggestIdx], strings.TrimSpace(f.eventType.Value()))
	}
	return []binding.Binding{
		adv(groupAct, 90, "enter", "run query", []string{"enter"}, f.submitQuery, nil),
		adv(groupAct, 80, "esc", "done", []string{"esc"}, func() tea.Cmd { f.focus(fService); return nil }, nil),
		adv(groupAct, 75, "tab", "complete", []string{"tab"}, func() tea.Cmd {
			f.eventType.SetValue(f.suggest[f.suggestIdx])
			f.eventType.CursorEnd()
			f.refreshSuggest()
			return nil
		}, complete),
		adv(groupNav, 70, "tab", "next field", []string{"tab"}, move(1), func() bool { return !complete() }),
		adv(groupNav, 65, "down", "suggest", []string{"down"}, pick(1), suggesting),
		hid(pick(-1), suggesting, "up"),
		hid(move(1), func() bool { return !suggesting() }, "down"),
		hid(move(-1), func() bool { return !suggesting() }, "up"),
		hid(move(-1), nil, "shift+tab"),
	}
}

func (f *InsightsFormScreen) resultBindings() []binding.Binding {
	rows := func() bool { return len(f.table.Rows) > 0 }
	loadingMore := f.loading && rows()
	firstLoad := f.loading && !rows()
	idle := func() bool { return !f.loading }
	followDesc := "follow"
	if f.follow.on {
		followDesc = "stop follow"
	}
	nav := func(d int) func() tea.Cmd { return func() tea.Cmd { f.table.MoveCursor(d); return nil } }
	cols := func(d int) func() tea.Cmd {
		return func() tea.Cmd { f.table.ScrollHorizontal(d); f.colsDirty = true; return nil }
	}
	return []binding.Binding{
		adv(groupNav, 95, "esc", "cancel load", []string{"esc"}, f.cancelMore, func() bool { return loadingMore }),
		adv(groupNav, 95, "esc", "cancel", []string{"esc"}, f.leaveResults, func() bool { return firstLoad }),
		adv(groupNav, 60, "esc", "back", []string{"esc"}, f.leaveResults, idle),
		adv(groupNav, 90, "enter", "open", []string{"enter"}, f.openEvent, rows),
		adv(groupAct, 80, "f", followDesc, []string{"f"}, f.toggleFollow, func() bool { return idle() && f.err == nil }),
		adv(groupAct, 75, "n", "more", []string{"n"}, f.loadMore, func() bool { return idle() && f.more && len(f.table.Rows) < insightsMaxRows }),
		adv(groupAct, 70, "r", "re-run", []string{"r"}, f.rerun, idle),
		hid(nav(1), rows, "j", "down"), // movement keys are not advertised, as on the lists
		hid(nav(-1), rows, "k", "up"),
		hid(func() tea.Cmd { f.table.GoToTop(); return nil }, rows, "g", "home"),
		hid(func() tea.Cmd { f.table.GoToBottom(); return nil }, rows, "G", "end"),
		adv(groupNav, 40, "l", "cols", []string{"l", "right"}, cols(1), func() bool { return f.hiddenRight() > 0 }),
		adv(groupNav, 39, "h", "cols back", []string{"h", "left"}, cols(-1), func() bool { return f.table.HorizontalOffset > 0 }),
	}
}

func (f *InsightsFormScreen) hiddenRight() int {
	if f.width <= 0 || len(f.table.Rows) == 0 {
		return 0
	}
	if f.colsDirty || f.visibleCols == 0 {
		f.fitTable()
		f.visibleCols = f.table.VisibleColumns()
		f.colsDirty = false
	}
	return max(0, len(f.table.Specs)-1-f.table.HorizontalOffset-(f.visibleCols-1))
}

func (f *InsightsFormScreen) openEvent() tea.Cmd {
	if row := f.table.SelectedRow(); row != nil {
		return pushEventDetail(row)
	}
	return nil
}

// pushEventDetail returns a cmd that pushes an EventDetailScreen for the given row.
func pushEventDetail(row json.RawMessage) tea.Cmd {
	return func() tea.Msg {
		return tui.PushScreenMsg{Screen: NewEventDetailScreen(row)}
	}
}

// buildSpec validates the form and freezes it into one query. Every problem is
// reported together. A requested scope that cannot be honoured is an error.
func (f *InsightsFormScreen) buildSpec() (insightsSpec, []string) {
	if f.scopeErr != "" {
		return insightsSpec{}, []string{f.scopeErr, "nothing was queried: not running without the requested scope"}
	}
	var errs []string
	preset := ""
	if !f.custom() {
		preset = insightsTimeRangePresets[f.timeRangeIdx]
	}
	w, werrs := resolveInsightsWindow(preset, f.fromInput.Value(), f.toInput.Value(), f.now())
	errs = append(errs, werrs...)
	ev := strings.TrimSpace(f.eventType.Value())
	if safe(ev) != ev {
		errs = append(errs, "event type has control or invisible characters")
	}
	if len(errs) > 0 {
		return insightsSpec{}, errs
	}
	obj := InsightsScopeSpec{User: f.scope.User, Device: f.scope.Device}
	filter := insightsFilter(obj, ev)
	spec := insightsSpec{service: api.ValidInsightsServices[f.serviceIdx], window: w, filter: filter, scope: obj}
	if err := spec.check(); err != nil {
		return insightsSpec{}, []string{err.Error()}
	}
	return spec, nil
}

func (f *InsightsFormScreen) submitQuery() tea.Cmd {
	spec, errs := f.buildSpec()
	if len(errs) > 0 {
		f.formErrs = errs
		return nil
	}
	f.formErrs = nil
	f.spec = spec
	f.resetResults()
	f.follow = insightsFollow{}
	f.submitted = true
	return f.run(reqRun, insightsPageSize)
}

// rerun runs the same frozen query again; follow stays on if it was.
func (f *InsightsFormScreen) rerun() tea.Cmd {
	f.resetResults()
	return f.run(reqRun, insightsPageSize)
}

func (f *InsightsFormScreen) loadMore() tea.Cmd {
	f.pageErr = nil
	return f.run(reqMore, min(insightsMaxRows, len(f.table.Rows)+insightsPageSize))
}

func (f *InsightsFormScreen) resetResults() {
	f.table.Rows, f.table.Marks = nil, nil
	f.table.Cursor, f.table.Offset, f.table.HorizontalOffset = 0, 0, 0
	f.table.Revision++
	f.err, f.pageErr, f.more = nil, nil, false
	f.seen = map[string]bool{}
	f.follow.clearData()
	f.colsDirty = true
}

// run issues a user-started query (a first page or a bigger one). It asks for
// one row beyond want: that extra row is how the screen knows more exist.
func (f *InsightsFormScreen) run(kind insightsReqKind, want int) tea.Cmd {
	f.qEpoch++
	f.fEpoch++ // an in-flight poll belongs to the old result set
	f.loading = true
	f.startedAt = f.now()
	cmd := f.issue(kind, want, f.spec.window.start)
	if cmd == nil {
		f.loading = false
		return nil
	}
	return tea.Batch(f.tick(), cmd)
}

func (f *InsightsFormScreen) tick() tea.Cmd {
	if f.ticking {
		return nil
	}
	f.ticking = true
	return style.SpinTick(f.spinner)
}

// issue sends one query for the frozen spec. It is the only place a request
// leaves the screen, so the scope check runs for every page and every poll.
func (f *InsightsFormScreen) issue(kind insightsReqKind, want int, start time.Time) tea.Cmd {
	if err := f.spec.check(); err != nil {
		f.err = err
		return nil
	}
	f.generation = fetch.NextGeneration()
	f.req = &insightsReq{gen: f.generation, kind: kind, want: want, qEpoch: f.qEpoch, fEpoch: f.fEpoch}
	return f.fetcher.FetchInsightsList(f.entry.Key, f.spec.query(start), api.InsightsQueryOptions{Limit: want + 1, Sort: "-timestamp"}, f.generation)
}

func (f *InsightsFormScreen) onResult(msg fetch.InsightsResultMsg) tea.Cmd {
	req := f.req
	if req == nil || msg.Generation != req.gen {
		return nil // stale: answers a query this screen no longer waits for
	}
	f.req = nil
	if f.disposed {
		return nil
	}
	if req.kind == reqFollow {
		return f.onPoll(req, msg)
	}
	if req.qEpoch != f.qEpoch {
		return nil
	}
	f.loading = false
	if msg.Err != nil {
		if req.kind == reqMore {
			f.pageErr = msg.Err
		} else {
			f.err = msg.Err
		}
		return nil
	}
	data := msg.Data
	f.more = len(data) > req.want
	if f.more {
		data = data[:req.want]
	}
	prev := f.focusedKey()
	idx, off := f.table.Cursor, f.table.Offset
	f.table.Rows = data
	f.table.Revision++
	f.fetchedAt = f.now()
	f.seen = map[string]bool{}
	for _, r := range data {
		f.seen[insightsEventKey(r)] = true
	}
	f.follow.newKeys = nil
	f.table.Marks = nil
	if req.kind == reqMore {
		f.restoreFocus(prev, idx, off)
	} else {
		f.table.Cursor, f.table.Offset = 0, 0
	}
	f.colsDirty = true
	f.follow.afterQuery(f.now())
	return nil
}

func (f *InsightsFormScreen) cancelMore() tea.Cmd {
	f.req, f.loading = nil, false
	f.qEpoch++
	return nil
}

// leaveResults returns to the form: follow stops and the pending answer is dropped.
func (f *InsightsFormScreen) leaveResults() tea.Cmd {
	f.stopFollow("")
	f.submitted, f.loading = false, false
	f.req = nil
	f.qEpoch++
	f.resetResults()
	return nil
}

func (f *InsightsFormScreen) focusedKey() string {
	if row := f.table.SelectedRow(); row != nil {
		return insightsEventKey(row)
	}
	return ""
}

// restoreFocus keeps the focused event focused after rows changed. A viewport
// scrolled to the top stays at the top, so new rows are seen; otherwise the
// focused row stays where it was on screen.
func (f *InsightsFormScreen) restoreFocus(key string, oldIdx, oldOff int) {
	at := -1
	for i, r := range f.table.Rows {
		if key != "" && insightsEventKey(r) == key {
			at = i
			break
		}
	}
	if at < 0 {
		f.table.Cursor, f.table.Offset = min(oldIdx, max(0, len(f.table.Rows)-1)), oldOff
		f.table.MoveCursor(0)
		return
	}
	f.table.Cursor = at
	if oldOff == 0 {
		f.table.Offset = 0
	} else {
		f.table.Offset = max(0, oldOff+at-oldIdx)
	}
	f.table.MoveCursor(0)
}

// ---- rendering ----

func (f *InsightsFormScreen) View() string {
	var out string
	if f.submitted {
		out = f.viewResults()
	} else {
		out = f.viewForm()
	}
	return clampInsights(out, f.width, f.height)
}

// clampInsights bounds a view to w x h cells (0 means unknown): it must never
// be taller or wider than the body it is given.
func clampInsights(s string, w, h int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if h > 0 && len(lines) > h {
		lines = lines[:h]
	}
	if w > 0 {
		for i, l := range lines {
			lines[i] = fit(l, w)
		}
	}
	return strings.Join(lines, "\n")
}

func (f *InsightsFormScreen) viewForm() string {
	var out []string
	switch {
	case f.scopeErr != "":
		out = append(out, style.Error.Render("Scope error: "+safe(f.scopeErr)), style.Error.Render("Nothing will be queried without it."))
	case f.scope.Object():
		out = append(out, style.ResourceVerbs.Render("Scope: "+f.scope.describe()+" (fixed)"))
	}
	label := func(id int, name string) string {
		mark := "  "
		if f.focusedField == id {
			mark = "> "
		}
		return fmt.Sprintf("%s%-11s", mark, name)
	}
	choice := func(id int, name, value string) string {
		l := label(id, name)
		if f.focusedField == id {
			l = style.SelectedRow.Render(l)
		}
		return l + " " + style.FilterChip.Render("< "+value+" >")
	}
	out = append(out, choice(fService, "Service", api.ValidInsightsServices[f.serviceIdx]))
	timeValue := "custom"
	if !f.custom() {
		timeValue = insightsTimeRangePresets[f.timeRangeIdx]
	}
	out = append(out, choice(fTime, "Time Range", timeValue))
	if f.custom() {
		out = append(out, label(fFrom, "Start (UTC)")+" "+f.fromInput.View(), label(fTo, "End (UTC)")+" "+f.toInput.View())
	}
	out = append(out, label(fEvent, "Event Type")+" "+f.eventType.View())
	for i, s := range f.suggest {
		line := "    " + safe(s)
		if et, ok := eventTypeDescribe(s); ok {
			line += "  " + style.DimRow.Render(safe(et))
		}
		if i == f.suggestIdx {
			line = "  " + style.Glyphs().Selected + " " + strings.TrimPrefix(line, "    ")
		}
		out = append(out, line)
	}
	for _, e := range f.formErrs {
		out = append(out, style.Error.Render("Error: "+safe(e)))
	}
	return strings.Join(out, "\n")
}

// contextLines say what the results answer: the scope and event type first (the
// part that must not be missed), then the service and window.
func (f *InsightsFormScreen) contextLines() []string {
	var out []string
	var who []string
	if d := f.spec.scope.describe(); d != "" {
		who = append(who, "Scope: "+d)
	}
	if ev, ok := f.spec.filter["event_type"].(string); ok {
		who = append(who, "Event: "+safe(ev))
	}
	if len(who) > 0 {
		out = append(out, style.ResourceVerbs.Render(strings.Join(who, "  ")))
	}
	parts := []string{"Service: " + safe(f.spec.service), "From: " + insightsWire(f.spec.window.start)}
	if !f.spec.window.end.IsZero() {
		parts = append(parts, "To: "+insightsWire(f.spec.window.end))
	}
	return append(out, style.Help.Render(strings.Join(parts, "  ")))
}

// fitTable sizes the table below the lines above it.
func (f *InsightsFormScreen) fitTable(above ...int) {
	n := 2
	if len(above) > 0 {
		n = above[0]
	}
	h := 0
	if f.height > 0 {
		h = max(1, f.height-n-2) // 2: table header and its rule
	}
	if f.table.Height != h {
		f.table.Height = h
		f.colsDirty = true
	}
}

// resultLines are the lines drawn above the results body.
func (f *InsightsFormScreen) resultLines() []string {
	lines := append(f.contextLines(), f.statusLine())
	lines = append(lines, f.followLines()...)
	if l := f.pageErrLine(); l != "" {
		lines = append(lines, l)
	}
	return lines
}

// mouse is the wheel and left press on the results table. Like every list it
// only moves the focused row: opening an event stays on enter.
func (f *InsightsFormScreen) mouse(m tea.MouseMsg) {
	if !f.submitted || m.Action != tea.MouseActionPress || f.width <= 0 || f.height <= 0 || len(f.table.Rows) == 0 {
		return
	}
	top := len(f.resultLines())
	f.table.Width = f.width
	f.fitTable(top)
	switch m.Button {
	case tea.MouseButtonWheelUp:
		f.table.MoveCursor(-tui.MouseWheelStep)
	case tea.MouseButtonWheelDown:
		f.table.MoveCursor(tui.MouseWheelStep)
	case tea.MouseButtonLeft:
		f.table.SelectAt(m.X, m.Y-top)
	}
}

func (f *InsightsFormScreen) viewResults() string {
	lines := f.resultLines()
	w, h := f.width, f.height
	if w <= 0 || h <= 0 { // not sized yet
		return strings.Join(lines, "\n") + "\n" + f.table.View()
	}
	room := max(1, h-len(lines))
	rows := len(f.table.Rows)
	switch {
	case f.err != nil && rows == 0:
		p := component.ErrorPanel{Width: w, Height: room, Err: f.err, Actions: []key.Binding{
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		}}
		if f.session != nil {
			hs := f.session.Hosts()
			p.Host, p.Region = hs.Insights, hs.Region
		}
		return strings.Join(lines, "\n") + "\n" + p.View()
	case f.loading && rows == 0:
		return strings.Join(lines, "\n") + "\n" + component.Loading{Width: w, Height: room, Noun: "events", Started: f.startedAt, Now: f.now, Frame: f.frame,
			Actions: []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))}}.View()
	case rows == 0:
		return strings.Join(lines, "\n") + "\n" + component.Empty{Width: w, Height: room, Noun: "events",
			Actions: []key.Binding{key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "re-run")), key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back"))}}.View()
	}
	f.table.Width = w
	f.fitTable(len(lines))
	return strings.Join(lines, "\n") + "\n" + f.table.View()
}

// statusLine says how much is shown and whether that is everything. A capped
// page is never presented as complete.
func (f *InsightsFormScreen) statusLine() string {
	n := len(f.table.Rows)
	var s string
	switch {
	case f.loading && n > 0:
		s = fmt.Sprintf("%s loading more (%d shown)%s", f.spinner.View(), n, style.Glyphs().Ellipsis)
	case f.loading:
		s = "querying events" // the loading panel below carries the spinner
	case f.err != nil && n == 0:
		s = "query failed"
	case n == 0:
		s = "no events match"
	case f.more && n >= insightsMaxRows:
		s = fmt.Sprintf("newest %d events shown; older ones exist, narrow the query", n)
	case f.more:
		s = fmt.Sprintf("newest %d events shown, more exist", n)
	default:
		s = fmt.Sprintf("%d events, all that match", n)
	}
	if f.follow.newTotal > 0 {
		s += fmt.Sprintf("  * = new (%d)", f.follow.newTotal)
	}
	if !f.fetchedAt.IsZero() && !f.loading {
		s += "  updated " + ago(f.now().Sub(f.fetchedAt))
	}
	return style.ResourceVerbs.Render(s)
}

func (f *InsightsFormScreen) pageErrLine() string {
	if f.pageErr == nil {
		return ""
	}
	return style.Error.Render("Loading more failed: " + describeInsightsErr(f.pageErr).title + " (n: retry)")
}
