package screen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// RecipeDispatcher is the one-phase command dispatcher kept for compatibility.
// Prefer RecipeStepRunner (t53_common.go), which cmd installs: it is isolated,
// pinned to the session and cancellable. If both are nil when a recipe is run,
// the screen surfaces a configuration error instead of crashing.
var RecipeDispatcher recipe.CommandDispatcher

// Progress line format emitted by recipe.Execute() (see internal/recipe/recipe.go).
// Examples:
//
//	[1/3] create-user... done
//	[2/3] add-to-group... failed
//	[3/3] verify-user... skipped
var progressLineRe = regexp.MustCompile(`^\[(\d+)/(\d+)\]\s+(.+?)\.\.\.\s+(done|failed|skipped)$`)

// maxRecipeOutputLines caps the captured output shown per step.
const maxRecipeOutputLines = 500

// recipeStepState tracks the runtime status of a single step on the run screen.
type recipeStepState struct {
	name   string
	status string // "pending" | "running" | "done" | "failed" | "skipped"
}

// recipeStartMsg flips a step from pending to running.
type recipeStartMsg struct{ stepIdx int }

// recipeDoneMsg is emitted when Execute returns.
type recipeDoneMsg struct {
	result *recipe.ExecutionResult
	err    error
	// secrets are the runtime captures a step used in a hidden slot. They reach
	// the screen only through this message, so no command goroutine writes screen state.
	secrets []string
}

// hiddenCaps collects captured values used in hidden slots during one run.
type hiddenCaps struct {
	mu   sync.Mutex
	vals []string
}

func (h *hiddenCaps) add(v ...string) {
	if h != nil && len(v) > 0 {
		h.mu.Lock()
		h.vals = append(h.vals, v...)
		h.mu.Unlock()
	}
}

func (h *hiddenCaps) list() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.vals...)
}

// recipeLineMsg is emitted by the pipe-draining Cmd with one raw progress line.
type recipeLineMsg struct{ line string }

// RecipeRunScreen reviews, confirms and then shows live step-by-step execution
// of a recipe. Review lists the resolved steps with their class and the
// redacted variables; nothing runs until an explicit confirm.
type RecipeRunScreen struct {
	recipe   *recipe.Recipe
	params   map[string]string
	planMode bool

	steps   []recipeStepState
	spinner spinner.Model
	done    bool
	result  *recipe.ExecutionResult
	err     string

	// Plumbing for async execution.
	scope      tui.FrameScope
	pipeR      *io.PipeReader
	pipeW      *io.PipeWriter
	pipeReader *bufio.Reader // created once when the pipe is; prevents buffered-data loss across reads
	// mu orders "start a step" against Dispose and stop: a step is started with
	// mu held, so after either returns no further step can start.
	mu          sync.Mutex
	disposed    atomic.Bool
	stopped     bool
	ctx         context.Context
	cancelCtx   context.CancelFunc
	cancel      chan struct{} // closed by Dispose
	beforeStart func()        // test seam: widens the window of an adapted (one-phase) dispatcher
	session     *session.Session
	action      session.Action
	plans       []recipe.StepPlan
	specs       []recipeStepSpec
	vars        []string // redacted "name = value" lines
	secretVals  []string // values of vars shown redacted; masked wherever else they appear
	readOnly    bool     // every step is read-only under the session: no write gate
	started     bool
	finished    chan struct{} // closed when the executor goroutine has fully returned

	confirm    *component.Confirm
	authorized *session.Action
	confirmed  bool

	width, height int
	pg            t53Pager
}

// NewRecipeRunScreen creates the run screen. When planMode is true, the screen
// renders the plan preview and does not execute.
func NewRecipeRunScreen(r *recipe.Recipe, params map[string]string, planMode bool) *RecipeRunScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner

	s := &RecipeRunScreen{
		recipe:   r,
		params:   params,
		planMode: planMode,
		spinner:  sp,
		cancel:   make(chan struct{}),
	}
	s.ctx, s.cancelCtx = context.WithCancel(context.Background())
	s.pg.src = s.bodyLines
	s.steps = make([]recipeStepState, len(r.Steps))
	for i, st := range r.Steps {
		s.steps[i] = recipeStepState{name: st.Name, status: "pending"}
	}
	return s
}

func (s *RecipeRunScreen) Title() string {
	if s.planMode {
		return "Plan: " + safe(s.recipe.Name)
	}
	return "Run: " + safe(s.recipe.Name)
}

func (s *RecipeRunScreen) Mount(scope tui.FrameScope) { s.scope = scope }

func (s *RecipeRunScreen) SetSession(sess *session.Session) { s.session = sess }

// Busy is true while steps are executing, so the shell refuses to quit or leave.
func (s *RecipeRunScreen) Busy() bool { return s.started && !s.done }

// SafeToLeave: leaving a run of read-only steps only drops its result.
func (s *RecipeRunScreen) SafeToLeave() bool { return s.readOnly }

// Confirming reports the run confirmation, which owns the next key.
func (s *RecipeRunScreen) Confirming() bool { return s.confirm != nil && s.confirm.Confirming() }

// Dispose cancels the run: after it returns no further step starts. A step
// already started is not recalled; the write lease is held until it ends.
func (s *RecipeRunScreen) Dispose() {
	s.mu.Lock()
	if !s.disposed.Swap(true) {
		close(s.cancel)
	}
	s.cancelCtx()
	s.mu.Unlock()
	if s.confirm != nil {
		s.confirm.Invalidate()
		s.confirm = nil
	}
	if s.pipeR != nil {
		_ = s.pipeR.Close()
	}
	if s.pipeW != nil {
		_ = s.pipeW.Close()
	}
}

// prepare resolves the recipe into confirmed step specs and the exact payload
// the authorization binds. Init and the pre-run revalidation share it.
func (s *RecipeRunScreen) prepare() ([]recipeStepSpec, []recipe.StepPlan, []byte, error) {
	if err := s.recipe.Validate(); err != nil {
		return nil, nil, nil, err
	}
	plans, err := s.recipe.Plan(s.params)
	if err != nil {
		return nil, nil, nil, err
	}
	// Captured values are unknown now; confine them to slots the plan shows.
	specs, plans, err := buildRecipeSpecs(s.recipe, s.params, plans)
	if err != nil {
		return nil, nil, nil, err
	}
	payload, err := json.Marshal(plans)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("could not prepare recipe plan")
	}
	return specs, plans, payload, nil
}

func (s *RecipeRunScreen) fail(format string, a ...any) {
	s.err = fmt.Sprintf(format, a...)
	s.done = true
}

func (s *RecipeRunScreen) Init() tea.Cmd {
	specs, plans, payload, err := s.prepare()
	if err != nil {
		s.fail("%s", err.Error())
		return nil
	}
	s.plans, s.specs = plans, specs
	s.action = session.NewAction([]string{"jc", "recipe", "run"}, []string{s.recipe.Name}, payload)
	classifyRecipeSteps(s.session, s.specs)
	s.vars = s.redactedVars()
	if s.planMode {
		s.done = true
		return nil
	}
	// A recipe whose steps are all read-only needs no write gate. Any step the
	// session may not run refuses the whole run now, before the first step.
	if s.session != nil {
		readOnly, err := checkRecipePolicy(s.session, specs)
		if err != nil {
			s.fail("Recipe blocked: %v", err)
			return nil
		}
		s.readOnly = readOnly
	}
	if !s.readOnly {
		if err := writeGuard(s.session, s.action); err != nil {
			s.fail("Recipe blocked: %v", err)
		}
	}
	return nil
}

// redactedVars lists the resolved parameters. A variable is shown only when a
// step is proven to print it: every occurrence in a step's arguments survives
// redaction. One that any step hides (even when another slot in the same step
// shows it), or that no step's arguments contain (unused, used only in a when
// condition, or changed by quoting or a template function), is hidden: the
// redaction cannot vouch for where it ends up. int and bool parameters are
// validated and never secret. The plan redactor's name heuristics are a backstop.
func (s *RecipeRunScreen) redactedVars() []string {
	resolved, err := s.recipe.ResolveParams(s.params)
	if err != nil || len(resolved) == 0 {
		return nil
	}
	plain := map[string]bool{}
	for _, p := range s.recipe.Parameters {
		plain[p.Name] = p.Type == "int" || p.Type == "bool"
	}
	var sensitive []string
	unproven := map[string]bool{}
	for name, v := range resolved {
		if v == "" {
			continue
		}
		seen, hidden := false, false
		for _, sp := range s.specs {
			raw := capSentinelRe.ReplaceAllString(strings.Join(sp.toks, " "), "{$1}")
			red := strings.NewReplacer("[redacted]", "", "[hidden]", "").Replace(redactedCommand(sp.toks))
			// A longer value that contains v (a short var inside another secret) is not an occurrence of v.
			for other, u := range resolved {
				if other != name && len(u) > len(v) && strings.Contains(u, v) {
					raw, red = strings.ReplaceAll(raw, u, ""), strings.ReplaceAll(red, u, "")
				}
			}
			n := strings.Count(raw, v)
			if n == 0 {
				continue
			}
			seen = true
			if strings.Count(red, v) < n {
				hidden = true
			}
		}
		if hidden || (!seen && !plain[name]) {
			sensitive = append(sensitive, "vars."+name)
			unproven[name] = !hidden
		}
	}
	payload, _ := json.Marshal(map[string]any{"vars": resolved})
	red, _ := session.RedactPlan(payload, sensitive...).(map[string]any)
	vars, _ := red["vars"].(map[string]any)
	names := make([]string, 0, len(vars))
	for n := range vars {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, n := range names {
		shown := fmt.Sprint(vars[n])
		// The redactor changed it: it is a secret wherever it appears. A short
		// unproven value is not masked, or it would blank ordinary output.
		if shown != resolved[n] && resolved[n] != "" && !(unproven[n] && len(resolved[n]) < 4) {
			s.secretVals = append(s.secretVals, resolved[n])
		}
		out = append(out, fmt.Sprintf("%s = %v", safe(n), safe(shown)))
	}
	return out
}

// mask hides every redacted variable inside display text: the value itself and
// its JSON-escaped and URL-escaped forms, which tools echo back. One pass,
// longest form first, so a short secret never edits an earlier replacement.
func (s *RecipeRunScreen) mask(text string) string {
	var forms []string
	for _, v := range s.secretVals {
		if v == "" {
			continue
		}
		forms = append(forms, v, url.QueryEscape(v), url.PathEscape(v))
		if j, err := json.Marshal(v); err == nil && len(j) > 2 {
			forms = append(forms, string(j[1:len(j)-1]))
		}
	}
	if len(forms) == 0 {
		return text
	}
	sort.SliceStable(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	pairs := make([]string, 0, 2*len(forms))
	for _, f := range forms {
		pairs = append(pairs, f, "[redacted]")
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// openConfirm asks for the explicit confirmation. Only lowercase y confirms.
func (s *RecipeRunScreen) openConfirm() tea.Cmd {
	if s.started || s.done || s.planMode || s.confirm != nil || s.disposed.Load() {
		return nil
	}
	if s.readOnly {
		n := 0
		for _, sp := range s.specs {
			if sp.run {
				n++
			}
		}
		s.confirm = component.NewSimpleConfirm(fmt.Sprintf("Run %d read-only step(s) of recipe %s?", n, safe(s.recipe.Name)), func() { s.confirmed = true })
	} else {
		plan := session.NewPlan(s.session, s.action, nil, s.recipe.Name)
		counts := map[string]int{}
		for _, sp := range s.specs {
			if sp.run {
				counts[t53Class(sp.class)]++
			}
		}
		plan.AlsoShow(fmt.Sprintf("steps: %d read-only, %d mutating, %d destructive", counts["read-only"], counts["mutating"], counts["destructive"]))
		s.confirm = component.NewConfirm(s.session, plan, func(a session.Action) { s.authorized = &a })
	}
	s.confirm.SetSize(s.width, s.height)
	return nil
}

func (s *RecipeRunScreen) confirmKey(m tea.KeyMsg) tea.Cmd {
	c := s.confirm
	if c == nil {
		return nil
	}
	c.Update(m)
	switch {
	case s.authorized != nil:
		a := *s.authorized
		s.authorized, s.confirm = nil, nil
		return s.begin(a)
	case s.confirmed:
		s.confirmed, s.confirm = false, nil
		return s.begin(s.action)
	case !c.Confirming():
		s.confirm = nil
	}
	return nil
}

// stepStarter is the starter for this run: the isolated runner when cmd
// installed one, else the compatibility dispatcher.
func (s *RecipeRunScreen) stepStarter() RecipeStepStarter {
	if RecipeStepRunner != nil {
		return RecipeStepRunner
	}
	if RecipeDispatcher != nil {
		return s.adapt(RecipeDispatcher)
	}
	return nil
}

func (s *RecipeRunScreen) adapt(d func([]string) (string, error)) RecipeStepStarter {
	return adaptDispatcher(d, s.beforeStart)
}

// begin starts the run. It is reachable only from a confirmed plan, and it
// re-checks everything a confirm cannot: the screen is live, the authorized
// payload is the reviewed one, and the recipe still resolves to it.
func (s *RecipeRunScreen) begin(a session.Action) tea.Cmd {
	if s.started || s.done || s.planMode || s.disposed.Load() {
		return nil
	}
	if !bytes.Equal(a.Plan, s.action.Plan) {
		s.fail("Recipe blocked: the confirmed plan is not the reviewed plan")
		return nil
	}
	if _, _, payload, err := s.prepare(); err != nil || !bytes.Equal(payload, s.action.Plan) {
		s.fail("Recipe blocked: the recipe changed after review; open it again")
		return nil
	}
	start := s.stepStarter()
	if start == nil {
		s.fail("recipe dispatcher not configured (internal error)")
		return nil
	}
	release := func() {}
	if !s.readOnly {
		r, err := acquireRecipeLease(s.recipe.Name)
		if err != nil {
			s.fail("Recipe blocked: %v", err)
			return nil
		}
		release = r
	}
	s.started = true
	s.pipeR, s.pipeW = io.Pipe()
	// One bufio.Reader for the lifetime of the pipe so buffered data
	// (anything read past the \n) isn't discarded between Cmd invocations.
	s.pipeReader = bufio.NewReader(s.pipeR)

	hidden := &hiddenCaps{}
	r, params, dispatcher, pipeW, scope := s.recipe, s.params, s.stepDispatcher(start, hidden), s.pipeW, s.scope
	s.finished = make(chan struct{})
	finished := s.finished
	send := teaProgramSend // read once here: the goroutine must not race a later swap of the hook
	go func() {
		defer close(finished)
		defer release() // the lease ends with the executor, not with the screen
		result, err := r.Execute(dispatcher, params, pipeW)
		_ = pipeW.Close()
		send(scope.Wrap(recipeDoneMsg{result: result, err: err, secrets: hidden.list()}))
	}()

	return tea.Batch(
		style.SpinTick(s.spinner),
		func() tea.Msg { return recipeStartMsg{stepIdx: 0} },
		s.readNextLine(),
	)
}

// guardDispatcher adapts a one-phase dispatcher; kept for tests and callers
// that predate RecipeStepStarter.
func (s *RecipeRunScreen) guardDispatcher(dispatch recipe.CommandDispatcher) recipe.CommandDispatcher {
	return s.stepDispatcher(s.adapt(dispatch), nil)
}

// stepDispatcher enforces the confirmed plan and session policy per step and
// stops later steps once the run is stopped or its screen disposed. A step is
// started with s.mu held, the same lock Dispose takes, so there is no window
// between "not cancelled" and "started".
func (s *RecipeRunScreen) stepDispatcher(start RecipeStepStarter, hidden *hiddenCaps) recipe.CommandDispatcher {
	var cursorMu sync.Mutex
	next := 0 // index of the next step the plan says will run
	return func(args []string) (string, error) {
		// The call must be the next confirmed step, equal except in captured slots.
		cursorMu.Lock()
		for next < len(s.specs) && !s.specs[next].run {
			next++
		}
		if next >= len(s.specs) {
			cursorMu.Unlock()
			return "", fmt.Errorf("recipe step does not match the confirmed plan")
		}
		spec := s.specs[next]
		next++
		cursorMu.Unlock()
		if err := spec.match(args); err != nil {
			return "", err
		}
		hidden.add(spec.hiddenCaptures(args)...) // before start: the step's own output and errors are masked too
		path, err := RecipeStepPolicy(s.session, args)
		if err != nil {
			return "", fmt.Errorf("recipe step blocked: %w", err)
		}
		if spec.path != "" && path != spec.path {
			return "", fmt.Errorf("recipe step does not match the confirmed plan")
		}
		s.mu.Lock()
		if s.disposed.Load() || s.stopped {
			s.mu.Unlock()
			return "", errRecipeCancelled
		}
		wait, err := start(s.ctx, args)
		s.mu.Unlock()
		if err != nil {
			return "", err
		}
		return wait()
	}
}

// stop ends the run after the step in flight: no later step starts.
func (s *RecipeRunScreen) stop() tea.Cmd {
	if !s.Busy() {
		return nil
	}
	s.mu.Lock()
	s.stopped = true
	s.cancelCtx()
	s.mu.Unlock()
	return flashCmd("Stopping after the current step", component.Info)
}

// cancelled is closed by Dispose.
func (s *RecipeRunScreen) cancelled() <-chan struct{} { return s.cancel }

// readNextLine returns a Cmd that reads one line from the progress pipe.
// It emits recipeLineMsg on success; on EOF or error, it emits nothing
// (the completion signal comes from the goroutine's recipeDoneMsg).
func (s *RecipeRunScreen) readNextLine() tea.Cmd {
	reader := s.pipeReader
	return func() tea.Msg {
		if reader == nil {
			return nil
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil
		}
		return recipeLineMsg{line: strings.TrimRight(line, "\n")}
	}
}

func (s *RecipeRunScreen) Bindings() []binding.Binding {
	back := func() tea.Cmd { return popCmd() }
	switch {
	case s.confirm != nil && s.confirm.Confirming():
		cancel := func() tea.Cmd { return s.confirmKey(tea.KeyMsg{Type: tea.KeyEsc}) }
		if s.confirm.Phase() == component.PhaseTyping {
			// Printable keys are the typed phrase; only esc is a binding.
			return []binding.Binding{adv(groupAct, 90, "esc", "cancel", []string{"esc"}, cancel, nil)}
		}
		return []binding.Binding{
			adv(groupAct, 100, "y", "confirm run", []string{"y"}, func() tea.Cmd { return s.confirmKey(keyRune('y')) }, nil),
			adv(groupAct, 90, "n/esc", "cancel", []string{"n", "esc"}, cancel, nil),
		}
	case s.Busy():
		bs := []binding.Binding{adv(groupAct, 100, "x", "stop after this step", []string{"x"}, s.stop, nil)}
		if s.readOnly {
			bs = append(bs, adv(groupNav, 50, "esc", "back", []string{"esc"}, back, nil))
		} else {
			bs = append(bs, hid(teach("Run in progress: x stops after the current step"), nil, "esc"))
		}
		return append(bs, s.pg.bindings()...)
	case s.done:
		return append([]binding.Binding{
			adv(groupNav, 70, "enter", "back", []string{"enter"}, back, nil),
			adv(groupNav, 50, "esc", "back", []string{"esc"}, back, nil),
		}, s.pg.bindings()...)
	}
	return append([]binding.Binding{
		adv(groupAct, 100, "enter", "review and confirm", []string{"enter"}, s.openConfirm, nil),
		adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil),
	}, s.pg.bindings()...)
}

func (s *RecipeRunScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		s.pg.resize(msg.Width, msg.Height)
		if s.confirm != nil {
			s.confirm.SetSize(msg.Width, msg.Height)
		}
		return s, nil

	case tea.KeyMsg:
		if s.confirm != nil && s.confirm.Confirming() {
			if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(msg); ok {
				return s, cmd
			}
			return s, s.confirmKey(msg)
		}
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(msg); ok {
			return s, cmd
		}
		return s, nil

	case recipeLineMsg:
		s.applyProgressLine(msg.line)
		// Schedule another read.
		return s, s.readNextLine()

	case recipeStartMsg:
		if msg.stepIdx >= 0 && msg.stepIdx < len(s.steps) && s.steps[msg.stepIdx].status == "pending" {
			s.steps[msg.stepIdx].status = "running"
		}
		return s, nil

	case recipeDoneMsg:
		s.done = true
		s.result = msg.result
		s.secretVals = append(s.secretVals, msg.secrets...)
		if msg.err != nil {
			s.err = msg.err.Error()
		}
		if s.pipeR != nil {
			_ = s.pipeR.Close()
		}
		return s, nil

	case spinner.TickMsg:
		if s.done {
			return s, nil
		}
		var cmd tea.Cmd
		s.spinner, cmd = s.spinner.Update(msg)
		return s, cmd
	}

	return s, nil
}

// applyProgressLine parses one line of engine progress output and updates
// the corresponding step's status. It also flips the next step to "running"
// so the UI shows forward motion.
func (s *RecipeRunScreen) applyProgressLine(line string) {
	m := progressLineRe.FindStringSubmatch(line)
	if m == nil {
		return
	}
	idx, err := strconv.Atoi(m[1])
	if err != nil || idx < 1 || idx > len(s.steps) {
		return
	}
	stepIdx := idx - 1 // 1-based → 0-based
	status := m[4]

	s.steps[stepIdx].status = status

	// Advance to the next step if there is one and we didn't fail.
	if status != "failed" && stepIdx+1 < len(s.steps) && s.steps[stepIdx+1].status == "pending" {
		s.steps[stepIdx+1].status = "running"
	}
}

// teaProgramSend is set by the App when the program is running so the
// goroutine can push recipeDoneMsg back onto the update loop. Overridable
// for tests; in the real app it wraps (*tea.Program).Send.
var teaProgramSend = func(msg tea.Msg) {
	// Default is a no-op; wiring is done below via RegisterTeaProgram.
}

// RegisterTeaProgram sets the global program-send hook. Called from
// cmd/tui.go once the program is constructed. Kept as a free function to
// avoid weaving a *tea.Program pointer through every screen constructor.
func RegisterTeaProgram(p interface{ Send(tea.Msg) }) {
	teaProgramSend = p.Send
}

func (s *RecipeRunScreen) classText(sp recipeStepSpec) string {
	c := "[" + t53Class(sp.class) + "]"
	if sp.class == "destructive" {
		return style.Error.Render(c)
	}
	return style.DimRow.Render(c)
}

// reviewLines is the pre-run body: summary, the resolved steps with their
// class and redacted command, the variables, and any capture warning.
func (s *RecipeRunScreen) reviewLines() []string {
	var out []string
	if s.err != "" {
		out = append(out, t53Lines("", s.mask(s.err))...)
		out[0] = style.Error.Render(out[0])
		out = append(out, "")
	}
	head := fmt.Sprintf("%s: %s", map[bool]string{true: "Plan", false: "Run"}[s.planMode], safe(s.recipe.Name))
	if s.session != nil && s.session.Profile() != "" {
		head += "   profile " + safe(s.session.Profile())
	}
	out = append(out, style.SectionHeader.Render(head))
	if d := strings.TrimSpace(s.recipe.Description); d != "" {
		out = append(out, "  "+style.DimRow.Render(safe(d)))
	}
	if warns := captureWarnings(s.specs); len(warns) > 0 {
		out = append(out, "", style.Error.Render("Warning"))
		for _, w := range warns {
			out = append(out, "  "+safe(w))
		}
	}
	if len(s.specs) > 0 {
		out = append(out, "", style.SectionHeader.Render(fmt.Sprintf("Steps (%d)", len(s.specs))))
	}
	for i, sp := range s.specs {
		out = append(out, fmt.Sprintf("  %d. %s  %s", i+1, safe(sp.name), s.classText(sp)))
		out = append(out, "       "+safe(s.mask(redactedCommand(sp.toks))))
		if !sp.run {
			out = append(out, "       "+style.DimRow.Render("skipped: when condition is false"))
		}
	}
	if len(s.vars) > 0 {
		out = append(out, "", style.SectionHeader.Render("Variables"))
		for _, v := range s.vars {
			out = append(out, "  "+v)
		}
	}
	if s.planMode {
		out = append(out, "", style.DimRow.Render("Plan only: nothing runs."))
	}
	return out
}

// runLines is the live body: per-step status, step output, final message.
func (s *RecipeRunScreen) runLines() []string {
	var lines []string
	for i, st := range s.steps {
		marker, lineStyle := "[ ]", style.DimRow
		switch st.status {
		case "running":
			marker, lineStyle = "["+s.spinner.View()+"]", style.ResourceName
		case "done":
			marker, lineStyle = "[ok]", style.ResourceName
		case "skipped":
			marker, lineStyle = "[-]", style.DimRow
		case "failed":
			marker, lineStyle = "[x]", style.Error
		}
		lines = append(lines, lineStyle.Render(fmt.Sprintf("  %s %s  (%s)", marker, safe(st.name), st.status)))
		if s.result == nil || i >= len(s.result.Steps) || st.status == "skipped" {
			continue
		}
		out := s.mask(s.result.Steps[i].Output)
		if out == "" {
			continue
		}
		outLines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		for j, l := range outLines {
			if j == maxRecipeOutputLines {
				lines = append(lines, style.DimRow.Render(fmt.Sprintf("      ... %d more line(s)", len(outLines)-j)))
				break
			}
			lines = append(lines, "      "+safe(l))
		}
		if st.status == "done" || st.status == "failed" {
			lines = append(lines, "")
		}
	}
	if s.err != "" {
		lines = append(lines, "")
		for _, l := range t53Lines("  ", s.mask(s.err)) {
			lines = append(lines, style.Error.Render(l))
		}
	}
	if s.done && s.result != nil && s.result.Message != "" {
		lines = append(lines, "")
		lines = append(lines, style.Category.Render("  "+safe(s.mask(s.result.Message))))
	}
	return lines
}

func (s *RecipeRunScreen) bodyLines() []string {
	if s.started || s.result != nil {
		return s.runLines()
	}
	return s.reviewLines()
}

func (s *RecipeRunScreen) View() string {
	if s.confirm != nil && s.confirm.Confirming() {
		return s.confirm.View()
	}
	return s.pg.view()
}
