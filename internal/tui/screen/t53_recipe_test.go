package screen

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// t53Runner is a fake two-phase step starter: it records every start (the commit
// point), optionally holds each step until gate is closed, and never executes anything.
type t53Runner struct {
	mu     sync.Mutex
	starts [][]string
	gate   chan struct{}
	out    func([]string) string
}

func (r *t53Runner) start(ctx context.Context, args []string) (func() (string, error), error) {
	if ctx.Err() != nil {
		return nil, errRecipeCancelled
	}
	r.mu.Lock()
	r.starts = append(r.starts, append([]string(nil), args...))
	r.mu.Unlock()
	return func() (string, error) {
		if r.gate != nil {
			<-r.gate
		}
		if r.out != nil {
			return r.out(args), nil
		}
		return "", nil
	}, nil
}

func (r *t53Runner) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.starts) }

func installRunner(t *testing.T, r *t53Runner) {
	t.Helper()
	uxSwap(t, &RecipeStepRunner, RecipeStepStarter(func(ctx context.Context, args []string) (func() (string, error), error) { return r.start(ctx, args) }))
}

// drainRun reads the progress pipe in the background, as the shell would, and
// returns a function that waits until the executor has closed it.
func drainRun(s *RecipeRunScreen) func() {
	done := make(chan struct{})
	rd, fin := s.pipeReader, s.finished
	go func() {
		defer close(done)
		for rd != nil {
			if _, err := rd.ReadString('\n'); err != nil {
				return
			}
		}
	}()
	return func() {
		for _, c := range []chan struct{}{done, fin} {
			if c == nil {
				continue
			}
			select {
			case <-c:
			case <-time.After(5 * time.Second):
				panic("run did not finish")
			}
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func t53Recipe(steps ...recipe.Step) *recipe.Recipe {
	return &recipe.Recipe{Name: "audit", Steps: steps}
}

func t53Run(t *testing.T, rec *recipe.Recipe, params map[string]string, sess *session.Session) *RecipeRunScreen {
	t.Helper()
	s := NewRecipeRunScreen(rec, params, false)
	s.SetSession(sess)
	t.Cleanup(s.Dispose)
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	s.Init()
	return s
}

func press(s tea.Model, k string) tea.Cmd {
	_, c := s.Update(guardKey(k))
	return c
}

// Recipes with no parameters: the form is a review prompt, Enter goes to the run screen.
func TestT53RecipeNoParams(t *testing.T) {
	r := t53Recipe(recipe.Step{Name: "list", Command: "users list"})
	s := NewRecipeParamFormScreen(r)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if s.TextInputActive() || s.Dirty() {
		t.Fatal("a parameterless form owns no text and holds no draft")
	}
	if v := s.View(); !strings.Contains(v, "(no parameters)") || !strings.Contains(v, "list") {
		t.Fatalf("view:\n%s", v)
	}
	push, ok := press(s, "enter")().(tui.PushScreenMsg)
	if !ok {
		t.Fatal("enter did not push the run screen")
	}
	if run, ok := push.Screen.(*RecipeRunScreen); !ok || run.planMode {
		t.Fatalf("pushed %T", push.Screen)
	}
	press(s, "ctrl+p")
	if push, _ := press(s, "enter")().(tui.PushScreenMsg); push.Screen == nil || !push.Screen.(*RecipeRunScreen).planMode {
		t.Fatal("ctrl+p must switch to plan only")
	}
}

// Invalid overrides are all reported at once and nothing is pushed.
func TestT53InvalidOverrides(t *testing.T) {
	r := &recipe.Recipe{Name: "x", Parameters: []recipe.Parameter{
		{Name: "days", Type: "int", Default: "7"}, {Name: "dry", Type: "bool", Default: "true"}, {Name: "who", Required: true},
	}, Steps: []recipe.Step{{Name: "s", Command: "users get {{ .who }}"}}}
	s := NewRecipeParamFormScreen(r)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	s.fields[0].input.SetValue("many")
	s.fields[1].input.SetValue("maybe")
	if !s.Dirty() {
		t.Fatal("edited values are a draft")
	}
	if c := press(s, "enter"); c != nil {
		if _, ok := c().(tui.PushScreenMsg); ok {
			t.Fatal("pushed with invalid overrides")
		}
	}
	v := s.View()
	for _, want := range []string{`"days" must be an integer`, `"dry" must be a boolean`} {
		if !strings.Contains(v, want) {
			t.Errorf("both errors must show at once, missing %q:\n%s", want, v)
		}
	}
	s.fields[0].input.SetValue("3")
	s.fields[1].input.SetValue("no")
	press(s, "enter")
	if !strings.Contains(paramErr(s), "missing required") {
		t.Fatalf("required check: %q", paramErr(s))
	}
	s.fields[2].input.SetValue("bob")
	if _, ok := press(s, "enter")().(tui.PushScreenMsg); !ok {
		t.Fatal("valid overrides must push")
	}
}

// Review shows resolved steps with class and redacted vars; nothing dispatches
// before the explicit confirmation, whatever keys are pressed.
func TestT53ZeroPrematureDispatches(t *testing.T) {
	r := &t53Runner{}
	installRunner(t, r)
	rec := t53Recipe(recipe.Step{Name: "make", Command: "users create --username {{ .u }} --password {{ .pw }}"},
		recipe.Step{Name: "wipe", Command: "users delete {{ .u }} --force"})
	rec.Parameters = []recipe.Parameter{{Name: "u", Required: true}, {Name: "pw", Required: true}}
	s := t53Run(t, rec, map[string]string{"u": "bob", "pw": "Zx9-hunter2"}, matchSession("", nil))
	v := s.View()
	for _, want := range []string{"1. make", "[mutating]", "2. wipe", "[destructive]", "users delete bob --force", "--password [redacted]", "Variables", "u = bob"} {
		if !strings.Contains(v, want) {
			t.Errorf("review lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "hunter2") {
		t.Fatalf("a secret var rendered:\n%s", v)
	}
	if strings.Contains(v, "pw = Zx9") {
		t.Fatalf("var value rendered:\n%s", v)
	}
	// Stray keys, an uppercase Y and Enter alone never run anything.
	for _, k := range []string{"x", "y", "Y", "z", "7", "tab", "up", "?"} {
		press(s, k)
	}
	press(s, "enter") // opens the confirmation, still no run
	if !s.Confirming() || s.confirm.Phase() != component.PhaseTyping {
		t.Fatal("a recipe with a destructive step must ask for the typed phrase")
	}
	for _, k := range []string{"y", "Y", "enter"} { // text while typing the phrase, never a confirmation
		press(s, k)
	}
	if got := s.View(); strings.Contains(got, "hunter2") {
		t.Fatalf("confirm view leaked a secret:\n%s", got)
	}
	if r.count() != 0 || s.started {
		t.Fatalf("dispatched before confirmation: %d", r.count())
	}
}

// A wrapped destructive step shows its class, needs the typed phrase, and
// nested dispatch that would change profile or start jc tui is refused upfront.
func TestT53WrappedDestructiveAndNestedDispatch(t *testing.T) {
	r := &t53Runner{}
	installRunner(t, r)
	sess := matchSession("", map[string]string{"jc tui": "destructive", "jc multi": "destructive", "jc mcp serve": "internal", "jc config set": "internal"})
	for _, cmd := range []string{"tui", "multi --profiles a,b -- users delete bob", "mcp serve", "recipe run other", "users list --org other", "users list --profile other", "config set active_profile x"} {
		s := t53Run(t, t53Recipe(recipe.Step{Name: "s", Command: cmd}), nil, sess)
		if !s.done || s.err == "" {
			t.Errorf("%q was not refused upfront (err %q)", cmd, s.err)
		}
		confirmRecipeRun(s)
		if s.started {
			t.Errorf("%q started", cmd)
		}
	}
	if r.count() != 0 {
		t.Fatalf("nested dispatch started %d steps", r.count())
	}

	s := t53Run(t, t53Recipe(recipe.Step{Name: "wipe", Command: "users delete bob --force"}), nil, sess)
	if !strings.Contains(s.View(), "[destructive]") {
		t.Fatalf("class not shown:\n%s", s.View())
	}
	s.Update(guardKey("enter"))
	press(s, "y") // typed as text, not a confirmation
	if r.count() != 0 {
		t.Fatal("y confirmed a destructive recipe without the phrase")
	}
	press(s, "backspace")
	s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("audit")})
	press(s, "enter")
	if s.confirm.Phase() != component.PhaseArmed {
		t.Fatal("matching phrase must arm the confirmation")
	}
	press(s, "Y")
	if r.count() != 0 || s.started {
		t.Fatal("uppercase Y confirmed")
	}
	wait := func() {}
	if c := press(s, "y"); c != nil && s.pipeReader != nil {
		wait = drainRun(s)
	}
	wait()
	if r.count() != 1 || r.starts[0][1] != "delete" {
		t.Fatalf("starts = %v", r.starts)
	}
}

// Plan only never runs, however it is driven.
func TestT53PlanOnlyNeverRuns(t *testing.T) {
	r := &t53Runner{}
	installRunner(t, r)
	s := NewRecipeRunScreen(t53Recipe(recipe.Step{Name: "wipe", Command: "users delete bob"}), nil, true)
	s.SetSession(matchSession("", nil))
	s.Init()
	for _, k := range []string{"enter", "y", "Y", "x"} {
		press(s, k)
	}
	if cmd := s.begin(s.action); cmd != nil || s.started || r.count() != 0 {
		t.Fatal("plan-only started a run")
	}
	if !strings.Contains(s.View(), "Plan only: nothing runs.") {
		t.Fatalf("plan view:\n%s", s.View())
	}
}

// Secrets that live in recipe vars never render: not in review, not in the
// typed-confirmation view, not when passed under a flag the redactor knows nothing about.
func TestT53SecretVarsNeverRender(t *testing.T) {
	rec := t53Recipe(recipe.Step{Name: "make", Command: "users create --username bob --password {{ .pw }} --note {{ .note }}"})
	rec.Parameters = []recipe.Parameter{{Name: "pw", Required: true}, {Name: "note", Required: true}, {Name: "api_secret", Default: "S3cretTail9"}}
	rec.Steps[0].Command += " --extra {{ .api_secret }}"
	s := t53Run(t, rec, map[string]string{"pw": "PWVALUE123", "note": "hello"}, matchSession("", nil))
	check := func(label string) {
		v := s.View()
		for _, secret := range []string{"S3cretTail9", "PWVALUE123"} {
			if strings.Contains(v, secret) {
				t.Fatalf("%s leaked %q:\n%s", label, secret, v)
			}
		}
		if !strings.Contains(v, "hello") && label == "review" {
			t.Fatalf("an ordinary var must still show:\n%s", v)
		}
	}
	check("review")
	s.Update(guardKey("enter"))
	check("confirm")
	// A value a step passes through a redacted position is marked sensitive: the
	// var list hides it even though its name looks harmless.
	if lines := strings.Join(s.vars, "\n"); strings.Contains(lines, "S3cretTail9") || strings.Contains(lines, "PWVALUE123") {
		t.Fatalf("vars leaked: %s", lines)
	}
}

// A running screen holds the shell: Busy refuses esc and q, ctrl+c still quits,
// and the completion is delivered to the screen even while it is covered.
func TestT53RunningScreenAndShellLeaveGuard(t *testing.T) {
	r := &t53Runner{gate: make(chan struct{})}
	installRunner(t, r)
	var mu sync.Mutex
	var sent []tea.Msg
	uxSwap(t, &teaProgramSend, func(m tea.Msg) { mu.Lock(); sent = append(sent, m); mu.Unlock() })

	sess := matchSession("", nil)
	run := NewRecipeRunScreen(t53Recipe(recipe.Step{Name: "make", Command: "users create --username x"}), nil, false)
	app := tui.NewApp(NewHomeScreen(nil), sess)
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app.Update(tui.PushScreenMsg{Screen: run})
	app.Update(guardKey("enter"))
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("audit")})
	app.Update(guardKey("enter"))
	app.Update(guardKey("y"))
	if !run.Busy() || run.pipeReader == nil {
		t.Fatalf("run did not start: err=%q", run.err)
	}
	wait := drainRun(run)
	waitFor(t, "step start", func() bool { return r.count() == 1 })
	if name, held := RecipeRunActive(); !held || name != "audit" {
		t.Fatalf("lease = %q %v", name, held)
	}
	if !strings.Contains(app.View(), "x:stop after this step") {
		t.Errorf("running footer must offer stop:\n%s", app.View())
	}

	quit := func(c tea.Cmd) bool {
		if c == nil {
			return false
		}
		_, q := c().(tea.QuitMsg)
		return q
	}
	for _, k := range []string{"esc", "q", "ctrl+o", "H"} {
		_, c := app.Update(guardKey(k))
		if quit(c) {
			t.Fatalf("%s quit a running recipe", k)
		}
		if c != nil {
			app.Update(c())
		}
		if !strings.Contains(app.View(), "Run: audit") {
			t.Fatalf("%s left the running screen:\n%s", k, app.View())
		}
	}

	// Covered by another screen: the completion still reaches it.
	app.Update(tui.PushScreenMsg{Screen: t36Dash{}})
	close(r.gate)
	wait()
	waitFor(t, "completion", func() bool { mu.Lock(); defer mu.Unlock(); return len(sent) > 0 })
	mu.Lock()
	done := sent[len(sent)-1]
	mu.Unlock()
	app.Update(done)
	if !run.done || run.Busy() {
		t.Fatal("completion lost while covered")
	}
	waitFor(t, "lease release", func() bool { _, held := RecipeRunActive(); return !held })
	app.Update(tui.PopScreenMsg{})
	if _, c := app.Update(guardKey("esc")); c != nil {
		app.Update(c())
	}
	if strings.Contains(app.View(), "Run: audit") {
		t.Fatalf("a finished run must be leavable:\n%s", app.View())
	}
}

// ctrl+c is the hard quit even mid-run.
func TestT53CtrlCQuitsMidRun(t *testing.T) {
	r := &t53Runner{gate: make(chan struct{})}
	installRunner(t, r)
	run := NewRecipeRunScreen(t53Recipe(recipe.Step{Name: "make", Command: "users create --username x"}), nil, false)
	app := tui.NewApp(NewHomeScreen(nil), matchSession("", nil))
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app.Update(tui.PushScreenMsg{Screen: run})
	app.Update(guardKey("enter"))
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("audit")})
	app.Update(guardKey("enter"))
	app.Update(guardKey("y"))
	wait := drainRun(run)
	waitFor(t, "step start", func() bool { return r.count() == 1 })
	_, c := app.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if c == nil {
		t.Fatal("ctrl+c produced no command")
	}
	if _, ok := c().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c did not quit")
	}
	// The lease survives the screen: the in-flight step still holds it.
	if _, held := RecipeRunActive(); !held {
		t.Fatal("lease dropped with the screen while a step is in flight")
	}
	second := t53Run(t, t53Recipe(recipe.Step{Name: "again", Command: "users create --username y"}), nil, matchSession("", nil))
	confirmRecipeRun(second)
	if second.started || !strings.Contains(second.err, "still running") {
		t.Fatalf("a second writing run started under a held lease: err=%q", second.err)
	}
	close(r.gate)
	wait()
	waitFor(t, "lease release", func() bool { _, held := RecipeRunActive(); return !held })
	if r.count() != 1 {
		t.Fatalf("starts = %d", r.count())
	}
}

// x stops after the step in flight: no later step starts, the screen stays.
func TestT53StopAfterCurrentStep(t *testing.T) {
	r := &t53Runner{gate: make(chan struct{})}
	installRunner(t, r)
	s := t53Run(t, t53Recipe(recipe.Step{Name: "a", Command: "users create --username a"}, recipe.Step{Name: "b", Command: "users create --username b"}), nil, matchSession("", nil))
	confirmRecipeRun(s) // typing phase is part of confirmRecipeRun
	wait := drainRun(s)
	waitFor(t, "first step", func() bool { return r.count() == 1 })
	press(s, "x")
	close(r.gate)
	wait()
	if r.count() != 1 {
		t.Fatalf("a step started after stop: %v", r.starts)
	}
}

// Dispose mid-run: after it returns no further step starts. Stress under -race.
func TestT53DisposeMidRunStartsNothingFurther(t *testing.T) {
	steps := make([]recipe.Step, 30)
	for i := range steps {
		steps[i] = recipe.Step{Name: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Command: "users create --username u"}
	}
	rounds := 400
	if testing.Short() {
		rounds = 50
	}
	for i := 0; i < rounds; i++ {
		r := &t53Runner{}
		uxSwap(t, &RecipeStepRunner, RecipeStepStarter(func(ctx context.Context, args []string) (func() (string, error), error) { return r.start(ctx, args) }))
		s := NewRecipeRunScreen(&recipe.Recipe{Name: "stress", Steps: steps}, nil, false)
		s.SetSession(matchSession("", nil))
		s.Init()
		confirmRecipeRun(s)
		if s.pipeReader == nil {
			t.Fatalf("round %d: did not start: %s", i, s.err)
		}
		wait := drainRun(s)
		for spin := 0; spin < i%7; spin++ {
			runtime.Gosched()
		}
		s.Dispose()
		after := r.count()
		wait()
		waitFor(t, "lease release", func() bool { _, held := RecipeRunActive(); return !held })
		if got := r.count(); got != after {
			t.Fatalf("round %d: %d step(s) started after Dispose returned (%d -> %d)", i, got-after, after, got)
		}
	}
}

// The lease is exclusive and visible, and a read-only recipe needs none.
func TestT53LeaseExclusiveAndReadOnlyRunsFree(t *testing.T) {
	release, err := acquireRecipeLease("one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireRecipeLease("two"); err == nil {
		t.Fatal("two holders")
	}
	r := &t53Runner{}
	installRunner(t, r)
	ro := t53Run(t, t53Recipe(recipe.Step{Name: "list", Command: "users list"}), nil, matchSession("read_only", nil))
	if !ro.readOnly || !ro.SafeToLeave() {
		t.Fatal("an all-read recipe must be read-only and safe to leave")
	}
	confirmRecipeRun(ro)
	if !ro.started {
		t.Fatalf("read-only run needs no write lease: err=%q", ro.err)
	}
	wait := drainRun(ro)
	wait()
	release()
	release() // idempotent
	if _, held := RecipeRunActive(); held {
		t.Fatal("released lease still held")
	}
}

// Captured values are plain visible text: Cf, Zl and Zp are rejected like controls.
func TestT53CapturedValueHardening(t *testing.T) {
	for name, v := range map[string]string{"rlo": "bob\u202e", "zwsp": "b\u200bob", "line sep": "a\u2028b", "para sep": "a\u2029b", "zwj": "a\u200db", "bom": "\ufeffbob", "tab": "a\tb", "nul": "a\x00b"} {
		if !unsafeCaptured(v) {
			t.Errorf("%s accepted", name)
		}
	}
	for _, v := range []string{"bob", "usr_123", "name.with-dots", "user@example.com", "ünïcode"} {
		if unsafeCaptured(v) {
			t.Errorf("%q rejected", v)
		}
	}
	rec := &recipe.Recipe{Name: "bidi", Steps: []recipe.Step{
		{Name: "make", Command: "users list --ids", Capture: "id"},
		{Name: "use", Command: "users get {{ .id }} --ids"},
	}}
	r := &t53Runner{out: func([]string) string { return "bob\u202e" }}
	installRunner(t, r)
	s := t53Run(t, rec, nil, matchSession("", nil))
	confirmRecipeRun(s)
	drainRun(s)()
	if r.count() != 1 {
		t.Fatalf("a bidi-poisoned capture reached the second step: %v", r.starts)
	}
}

// scanTemplate walks parenthesized pipelines, so a capture inside one is counted and refused.
func TestT53ScanTemplatePipeNode(t *testing.T) {
	refs, slots, unsafe, err := scanTemplate("users get {{ (.id) }}", map[string]bool{"id": true})
	if err != nil || refs != 1 || slots != 0 || unsafe {
		t.Fatalf("refs=%d slots=%d unsafe=%v err=%v", refs, slots, unsafe, err)
	}
	if refs, slots, _, _ := scanTemplate("users get {{ .id }}", map[string]bool{"id": true}); refs != 1 || slots != 1 {
		t.Fatalf("bare slot: refs=%d slots=%d", refs, slots)
	}
	rec := &recipe.Recipe{Name: "p", Steps: []recipe.Step{
		{Name: "make", Command: "users list --ids", Capture: "id"},
		{Name: "use", Command: "users get {{ (.id) }}"},
	}}
	s := t53Run(t, rec, nil, matchSession("", nil))
	if !s.done || !strings.Contains(s.err, "in advance") {
		t.Fatalf("parenthesized capture not refused: %q", s.err)
	}
}

// The plan warns when a capturing step comes before a write step, in plan mode too.
func TestT53CaptureBeforeWriteWarning(t *testing.T) {
	rec := &recipe.Recipe{Name: "w", Steps: []recipe.Step{
		{Name: "make", Command: "users list --ids", Capture: "id"},
		{Name: "use", Command: "users delete {{ .id }}"},
	}}
	for _, planOnly := range []bool{true, false} {
		s := NewRecipeRunScreen(rec, nil, planOnly)
		s.SetSession(matchSession("", nil))
		s.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		s.Init()
		v := s.View()
		if !strings.Contains(v, "Warning") || !strings.Contains(v, "step 1 (make) captures output") {
			t.Fatalf("planOnly=%v: no capture warning:\n%s", planOnly, v)
		}
		s.Dispose()
	}
	// Reads only: nothing to warn about.
	ro := &recipe.Recipe{Name: "r", Steps: []recipe.Step{
		{Name: "make", Command: "users list --ids", Capture: "id"}, {Name: "use", Command: "users get {{ .id }}"}}}
	s := NewRecipeRunScreen(ro, nil, true)
	s.SetSession(matchSession("", nil))
	s.Init()
	if strings.Contains(s.View(), "Warning") {
		t.Fatalf("warned on an all-read recipe:\n%s", s.View())
	}
}

// R4: only lowercase y saves a local copy; the prompt survives other keys.
func TestT53SaveAsCopyLowercaseYOnly(t *testing.T) {
	dir := t.TempDir()
	uxSwap(t, &recipe.RecipesDir, func() string { return dir })
	all := sampleRecipes()
	withRecipeLoaders(t, all, all)
	withFakeEditor(t, nil)
	s := NewRecipeListScreen()
	s.Init()
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	press(s, "e")
	if !s.Confirming() {
		t.Fatal("no prompt")
	}
	for _, k := range []string{"Y", "x", "enter", "7"} {
		press(s, k)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 || !s.Confirming() {
		t.Fatalf("a key other than y acted: files=%d confirming=%v", len(entries), s.Confirming())
	}
	press(s, "y")
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || s.Confirming() {
		t.Fatalf("y did not save exactly one copy")
	}
	// n cancels without writing.
	press(s, "e")
	press(s, "n")
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("n wrote a file")
	}
}

// The edited file is revalidated and a stale list entry cannot run an edited recipe.
func TestT53EditedFileRevalidated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.yaml")
	if err := os.WriteFile(path, []byte("name: x\nsteps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := sampleRecipes()
	withRecipeLoaders(t, all, all)
	s := NewRecipeListScreen()
	s.Init()
	_, c := s.Update(editorFinishedMsg{path: path})
	f, ok := c().(tui.FlashMsg)
	if !ok || !strings.Contains(f.Text, "invalid") || f.Severity != component.Warn {
		t.Fatalf("flash = %+v", f)
	}
	// A recipe edited after review is refused before its first step.
	r := &t53Runner{}
	installRunner(t, r)
	rec := t53Recipe(recipe.Step{Name: "a", Command: "users create --username a"}, recipe.Step{Name: "b", Command: "users create --username b"})
	run := t53Run(t, rec, nil, matchSession("", nil))
	rec.Steps[1].Command = "users delete everyone"
	confirmRecipeRun(run)
	if run.started || r.count() != 0 || !strings.Contains(run.err, "changed after review") {
		t.Fatalf("edited recipe ran: started=%v starts=%d err=%q", run.started, r.count(), run.err)
	}
}

// Server and tenant text in the run view cannot carry terminal control sequences.
func TestT53RunOutputSanitized(t *testing.T) {
	r := &t53Runner{out: func([]string) string { return "ok\x1b]0;pwn\x07\x1b[31mred\nline2\u202eevil" }}
	installRunner(t, r)
	s := t53Run(t, t53Recipe(recipe.Step{Name: "list", Command: "users list"}), nil, matchSession("read_only", nil))
	confirmRecipeRun(s)
	drainRun(s)()
	s.Update(recipeDoneMsg{result: &recipe.ExecutionResult{Steps: []recipe.StepResult{{Name: "list", Status: "success", Output: "ok\x1b]0;pwn\x07\x1b[31mred\nline2\u202eevil"}}, Message: "m\x1b[2Jx"}})
	v := s.View()
	if strings.ContainsAny(v, "\x1b\x07\u202e") {
		t.Fatalf("control sequence reached the view: %q", v)
	}
	if !strings.Contains(v, "line2") {
		t.Fatalf("output lost:\n%s", v)
	}
}
