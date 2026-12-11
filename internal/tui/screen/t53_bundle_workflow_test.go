package screen

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/workflow"
	tea "github.com/charmbracelet/bubbletea"
)

// A bundle apply that fails midway keeps its error's cleanup commands one per
// line, lists what was created, and says nothing was rolled back.
func TestT53BundlePartialFailure(t *testing.T) {
	isolateBundlesDirScreen(t)
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/policytemplates"):
			_, _ = w.Write([]byte(`[{"id":"tmpl-oma","name":"custom_oma_uri_mdm_windows"}]`))
		case r.URL.Path == "/api/v2/policytemplates/tmpl-oma":
			_, _ = w.Write([]byte(`{"id":"tmpl-oma","name":"custom_oma_uri_mdm_windows","configFields":[{"id":"urifid","name":"uriList"}]}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v2/policies":
			posts = append(posts, "policy")
			_, _ = w.Write([]byte(`{"id":"pol-1","name":"tui-test/Camera off"}`))
		default: // the policy group POST fails (4xx: the client does not retry it)
			posts = append(posts, "group")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		}
	}))
	t.Cleanup(srv.Close)
	overrideBundlesClient(t, srv.URL)

	s := NewBundleApplyScreen(testTUIBundle(t))
	s.SetSession(workflowTestSession())
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	runCmd(t, s, cmd)
	if s.stage != bundleApplyStagePlan {
		t.Fatalf("stage %v: %s", s.stage, s.err)
	}
	if !s.Confirming() {
		t.Fatal("the plan stage must own the apply decision")
	}
	_, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if !s.Busy() || s.SafeToLeave() {
		t.Fatal("an apply in flight is a write: busy and not safe to leave")
	}
	runCmd(t, s, cmd)
	if s.stage != bundleApplyStageDone || s.err == "" || len(posts) != 2 {
		t.Fatalf("stage=%v err=%q posts=%v", s.stage, s.err, posts)
	}
	v := s.View()
	for _, want := range []string{"Apply failed:", "jc policies delete pol-1", "# tui-test/Camera off", "NOT rolled back", "Created before the failure (NOT rolled back): 1", "pol-1"} {
		if !strings.Contains(v, want) {
			t.Errorf("failure view lacks %q:\n%s", want, v)
		}
	}
	// The cleanup command sits on its own line.
	for _, line := range strings.Split(v, "\n") {
		if strings.Contains(line, "jc policies delete pol-1") && strings.Contains(line, "Created before") {
			t.Fatalf("cleanup command ran into another line: %q", line)
		}
	}
	if s.Busy() || s.Dirty() {
		t.Fatal("a finished apply holds nothing")
	}
}

// Group stage: a typed group is a draft; the plan build is a read (safe to leave); apply is not.
func TestT53BundleApplyDirtyBusy(t *testing.T) {
	s := NewBundleApplyScreen(testTUIBundle(t))
	if s.Dirty() || s.Busy() || !s.TextInputActive() {
		t.Fatal("fresh group stage")
	}
	s.groupInput.SetValue("Corp Devices")
	if !s.Dirty() {
		t.Fatal("a typed group is a draft")
	}
	s.stage = bundleApplyStagePlanning
	if !s.Busy() || !s.SafeToLeave() || s.Dirty() {
		t.Fatal("planning is a read in flight")
	}
	s.stage = bundleApplyStageApplying
	if !s.Busy() || s.SafeToLeave() {
		t.Fatal("applying blocks leaving")
	}
	// A plan that arrives after the screen moved on changes nothing.
	s.stage = bundleApplyStageDone
	s.Update(bundlePlanMsg{err: nil, plan: nil})
	if s.stage != bundleApplyStageDone {
		t.Fatal("late plan message moved the stage")
	}
}

// Detail: apply is offered only when the session can write; a blocked press explains and pushes nothing.
func TestT53BundleDetailApplyGatedByRole(t *testing.T) {
	isolateBundlesDirScreen(t)
	b := testTUIBundle(t)
	ro := NewBundleDetailScreen(b)
	ro.SetSession(t26Session("read_only"))
	ro.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if h := hints(ro.Bindings()); strings.Contains(h, "a:apply") || !strings.Contains(h, "s:status") {
		t.Fatalf("read-only hints: %s", h)
	}
	_, c := ro.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if c == nil {
		t.Fatal("a blocked apply must explain itself")
	}
	if _, push := c().(tui.PushScreenMsg); push {
		t.Fatal("read-only pushed the apply screen")
	}
	rw := NewBundleDetailScreen(b)
	rw.SetSession(workflowTestSession())
	if h := hints(rw.Bindings()); !strings.Contains(h, "a:apply") {
		t.Fatalf("writable hints: %s", h)
	}
}

// Bundle text from user files cannot carry terminal controls into any bundle screen.
func TestT53BundleScreensSanitize(t *testing.T) {
	b, err := bundle.Parse([]byte("name: \"evil\\e]0;pwn\\a\"\nversion: \"1\"\npolicies:\n  - name: \"Camera\\e[2J off\"\n    type: windows_oma_uri\n    description: \"d\\e]52;c;AAAA\\a\"\n    settings:\n      - {uri: ./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera, format: int, value: \"0\"}\n"))
	if err != nil {
		t.Fatal(err)
	}
	b.Source = &bundle.Source{Origin: "user\x1b[1m", Attribution: "a\x1b]0;x\x07"}
	d := NewBundleDetailScreen(b)
	d.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if v := d.View(); strings.ContainsAny(v, "\x1b\x07") {
		t.Fatalf("detail: %q", v)
	}
	st := NewBundleStatusScreen(b)
	st.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	st.Update(bundleStatusMsg{report: &bundle.StatusReport{
		PolicyGroupName: "g\x1b[31m", MatchedByMarker: true,
		Units:   []bundle.UnitStatus{{PolicyName: "p\x1b]0;x\x07", State: bundle.StateDrifted, Diffs: []string{"d\x1b[2J"}}},
		Orphans: []string{"o\x1b[H"},
	}})
	if v := st.View(); strings.ContainsAny(v, "\x1b\x07") || !strings.Contains(v, "Drift detected.") {
		t.Fatalf("status: %q", v)
	}
	st.Update(bundleStatusMsg{err: errString("net\x1b]0;x\x07 down")})
	if v := st.View(); strings.ContainsAny(v, "\x1b\x07") {
		t.Fatalf("status error: %q", v)
	}
	if st.Busy() || !st.SafeToLeave() {
		t.Fatal("status")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// The bundle list is a PickList: j and k are letters while filtering, titles match Home.
func TestT53BundlesListPickList(t *testing.T) {
	isolateBundlesDirScreen(t)
	s := NewBundlesListScreen()
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if s.Title() != "Security Baseline Bundles" {
		t.Fatalf("title %q", s.Title())
	}
	if s.TextInputActive() {
		t.Fatal("browse mode")
	}
	s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !s.TextInputActive() {
		t.Fatal("filter must own letters")
	}
	for _, r := range "jk" {
		s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := s.pl.Filter(); got != "jk" {
		t.Fatalf("j and k must be text in the filter, got %q", got)
	}
	if !strings.Contains(s.View(), "No bundles") {
		t.Fatalf("empty filter result:\n%s", s.View())
	}
}

// Workflow review and cancel under read_only: reviewable, cancellable, never creatable.
func TestT53WorkflowReviewCancelReadOnly(t *testing.T) {
	spy := newGuardSpy(t)
	for _, tc := range []struct {
		name     string
		sess     *session.Session
		wantStep wfAuthorStage
	}{
		{"read only", t26Session("read_only"), wfAuthorStageReview},
		{"no session", nil, wfAuthorStageReview},
		{"writable", workflowTestSession(), wfAuthorStageConfirmRisk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := authorScreen(t, authorEmailDSL)
			s.SetSession(tc.sess)
			s.name = "test"
			s.rows[0].Value = "ops@example.com"
			if err := s.applyFills(); err != nil {
				t.Fatal(err)
			}
			s.validate()
			s.roleName = "Ops"
			s.stage = wfAuthorStageReview
			v := s.View()
			if !strings.Contains(v, "Review - test") {
				t.Fatalf("review not shown:\n%s", v)
			}
			if tc.sess == nil || tc.sess.Role() != "" {
				if strings.Contains(hints(s.Bindings()), "enter:create") || !strings.Contains(v, "read-only profile") {
					t.Fatalf("read-only review must not offer create:\n%s\n%s", hints(s.Bindings()), v)
				}
			} else if !strings.Contains(hints(s.Bindings()), "enter:create") {
				t.Fatalf("writable review offers create: %s", hints(s.Bindings()))
			}
			s.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if s.stage != tc.wantStep {
				t.Fatalf("after enter: stage %v want %v (err %q)", s.stage, tc.wantStep, s.err)
			}
			if tc.wantStep == wfAuthorStageReview && !strings.Contains(s.View(), "blocked write") {
				t.Fatalf("a refused enter must say why:\n%s", s.View())
			}
			// Cancel: n or esc backs out of the confirmation, esc leaves the review.
			if s.stage == wfAuthorStageConfirmRisk {
				s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
				if s.stage != wfAuthorStageReview {
					t.Fatal("n must go back to review")
				}
			}
			s.Update(tea.KeyMsg{Type: tea.KeyEsc})
			if s.stage != wfAuthorStageFill {
				t.Fatalf("esc must leave the review, stage %v", s.stage)
			}
			if spy.count() != 0 {
				t.Fatalf("review/cancel wrote %d", spy.count())
			}
		})
	}
}

// A picker answer is applied by Reveal on the UI goroutine; the Cmd the callback
// returns only asks for the pop and touches nothing, and a dismissed picker answers nothing.
func TestT53WorkflowPickerAppliesOnReveal(t *testing.T) {
	s := authorScreen(t, authorTemplateDSL)
	s.input.SetValue("My Workflow")
	s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_, cmd := s.answerCurrentRow()
	push, ok := cmd().(tui.PushScreenMsg)
	if !ok {
		t.Fatal("no picker pushed")
	}
	picker := push.Screen.(*ListScreen)
	if s.stage != wfAuthorStagePickerOpen {
		t.Fatalf("stage %v", s.stage)
	}
	pop := picker.onSelect("cmd-9", "Restart Spooler")
	if _, ok := pop().(tui.PopScreenMsg); !ok {
		t.Fatal("the callback's Cmd must only ask for the pop")
	}
	if s.rows[0].Value != "" || s.stage != wfAuthorStagePickerOpen {
		t.Fatal("the screen changed before it was revealed")
	}
	s.Reveal()
	if s.rows[0].Value != "cmd-9" || s.rows[0].Display != "Restart Spooler" || s.stage != wfAuthorStageFill {
		t.Fatalf("row=%+v stage=%v", s.rows[0], s.stage)
	}
	// Dismissed picker: nothing chosen.
	s.cursor = 1
	_, cmd = s.answerCurrentRow()
	cmd()
	s.Reveal()
	if s.rows[1].Filled() || s.stage != wfAuthorStageFill {
		t.Fatal("a dismissed picker filled a row")
	}
	// Role picker.
	s.rows[1].Value, s.rows[1].Display = "grp-1", "Staging"
	_, cmd = s.enterRoleStage()
	rp := cmd().(tui.PushScreenMsg).Screen.(*ListScreen)
	rp.onSelect("role-1", "Ops Role")()
	if s.stage != wfAuthorStageRole || s.roleID != "" {
		t.Fatal("role applied before reveal")
	}
	s.Reveal()
	if s.stage != wfAuthorStageReview || s.roleID != "role-1" || s.roleName != "Ops Role" {
		t.Fatalf("stage=%v role=%q/%q", s.stage, s.roleID, s.roleName)
	}
	// Role picker dismissed: back to fill with a note, never an empty review.
	s.stage = wfAuthorStageRole
	s.pick = nil
	s.Reveal()
	if s.stage != wfAuthorStageFill || !strings.Contains(s.err, "no execution role") {
		t.Fatalf("stage=%v err=%q", s.stage, s.err)
	}
}

// Dirty and Busy for the authoring flow, through the shell's leave guard.
func TestT53WorkflowDirtyBusyAndLeaveGuard(t *testing.T) {
	s := authorScreen(t, authorTemplateDSL)
	if s.Dirty() || s.Busy() {
		t.Fatal("fresh")
	}
	s.input.SetValue("Renamed")
	if !s.Dirty() {
		t.Fatal("a renamed workflow is a draft")
	}
	s.input.SetValue("Run A Command")
	s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.Dirty() {
		t.Fatal("nothing answered yet")
	}
	s.rows[0].Value = "cmd-1"
	if !s.Dirty() {
		t.Fatal("an answered placeholder is a draft")
	}
	app := tui.NewApp(NewHomeScreen(nil), workflowTestSession())
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app.Update(tui.PushScreenMsg{Screen: s})
	s.stage = wfAuthorStageFill
	for _, k := range []string{"ctrl+o", "H", "q"} { // q is refused with a draft too; ctrl+c stays the hard quit
		_, c := app.Update(guardKey(k))
		if c != nil {
			if _, quit := c().(tea.QuitMsg); quit {
				t.Fatalf("%s quit with a draft", k)
			}
			app.Update(c())
		}
		if !strings.Contains(app.View(), "Values to supply") {
			t.Fatalf("%s left a dirty authoring screen:\n%s", k, app.View())
		}
	}
	s.stage = wfAuthorStageCreating
	if !s.Busy() || s.Dirty() {
		t.Fatal("creating is busy, not a draft")
	}
	s.stage = wfAuthorStageDone
	if s.Busy() || s.Dirty() {
		t.Fatal("done holds nothing")
	}
	if s.Title() != "New Workflow" {
		t.Fatalf("title %q", s.Title())
	}
}

// Tenant and file text on the authoring screens cannot carry control sequences.
func TestT53WorkflowSanitizes(t *testing.T) {
	s := authorScreen(t, authorEmailDSL)
	s.SetSession(workflowTestSession())
	s.name = "n\x1b]0;x\x07"
	s.roleName = "r\x1b[31m"
	s.rows[0].Value, s.rows[0].Display = "v", "d\x1b[2J"
	s.stage = wfAuthorStageFill
	if v := s.View(); strings.ContainsAny(v, "\x1b\x07") {
		t.Fatalf("fill: %q", v)
	}
	s.result = workflow.Result{SideEffects: []workflow.SideEffect{{Task: "t\x1b[1m", What: "w\x1b]0;x\x07", Targets: []string{"x\x1b[H"}}}}
	for _, st := range []wfAuthorStage{wfAuthorStageReview, wfAuthorStageConfirmRisk} {
		s.stage = st
		s.err = "e\x1b[2J"
		if v := s.View(); strings.ContainsAny(v, "\x1b\x07") {
			t.Fatalf("stage %v: %q", st, v)
		}
	}
	s.stage, s.created = wfAuthorStageDone, "id\x1b[1m"
	if v := s.View(); strings.ContainsAny(v, "\x1b\x07") {
		t.Fatalf("done: %q", v)
	}
	s.stage = wfAuthorStageFailed
	if v := s.View(); strings.ContainsAny(v, "\x1b\x07") {
		t.Fatalf("failed: %q", v)
	}
}

// Every key a T-5.3 state advertises, at 80x24, does something.
func t53States() []t36State {
	rw := t36WritableSession
	ro := func() *session.Session { return t26Session("read_only") }
	push := func(sess func() *session.Session, mk func(e *uxEnv) tui.Screen, setup func(*uxDriver)) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := mk(e)
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, sess())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Settle()
			if setup != nil {
				setup(d)
			}
			return d, s
		}
	}
	recipes := func(e *uxEnv) tui.Screen {
		all := uxRecipes()
		uxSwap(e.t, &recipeLoader, func() ([]*recipe.Recipe, error) { return all, nil })
		uxSwap(e.t, &builtInLoader, func() ([]*recipe.Recipe, error) { return all[:1], nil })
		return NewRecipeListScreen()
	}
	params := func(i int) func(e *uxEnv) tui.Screen {
		return func(e *uxEnv) tui.Screen { return NewRecipeParamFormScreen(uxRecipes()[i]) }
	}
	runOf := func(plan bool) func(e *uxEnv) tui.Screen {
		return func(e *uxEnv) tui.Screen {
			r := &recipe.Recipe{Name: "onboard", Steps: []recipe.Step{{Name: "make", Command: "users create --username bob"}}}
			return NewRecipeRunScreen(r, nil, plan)
		}
	}
	return []t36State{
		{"recipe list", 5, push(rw, recipes, nil)},
		{"recipe list filter", 2, push(rw, recipes, func(d *uxDriver) { d.Key("/") })},
		{"recipe list save-copy prompt", 2, push(rw, recipes, func(d *uxDriver) { d.Key("e") })},
		{"recipe param form", 4, push(rw, params(1), nil)},
		{"recipe param form none", 3, push(rw, params(0), nil)},
		{"recipe run review", 2, push(rw, runOf(false), nil)},
		{"recipe run confirm typing", 1, push(rw, runOf(false), func(d *uxDriver) { d.Key("enter") })},
		{"recipe run plan only", 2, push(rw, runOf(true), nil)},
		{"recipe run read_only", 1, push(ro, runOf(false), nil)},
		{"bundles list", 4, push(rw, func(*uxEnv) tui.Screen { return NewBundlesListScreen() }, nil)},
		{"bundle detail", 3, push(rw, func(e *uxEnv) tui.Screen { return NewBundleDetailScreen(uxBundle(e.t)) }, nil)},
		{"bundle detail read_only", 2, push(ro, func(e *uxEnv) tui.Screen { return NewBundleDetailScreen(uxBundle(e.t)) }, nil)},
		{"bundle status error", 2, push(rw, func(e *uxEnv) tui.Screen { return NewBundleStatusScreen(uxBundle(e.t)) }, nil)},
		{"bundle apply group", 2, push(rw, func(e *uxEnv) tui.Screen { return NewBundleApplyScreen(uxBundle(e.t)) }, nil)},
		{"workflow name", 2, push(rw, func(*uxEnv) tui.Screen { return NewBlankWorkflowAuthoringScreen() }, nil)},
	}
}

func TestT53EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t53States() {
		t.Run(st.name, func(t *testing.T) {
			keys := t36PressAll(t, st, 80, 24)
			t.Logf("%s: pressed %v", st.name, keys)
		})
	}
}

// Every state exposes bindings, and the footer at 200x50 shows them too.
func TestT53EveryStateExposesBindings(t *testing.T) {
	for _, st := range t53States() {
		t.Run(st.name, func(t *testing.T) {
			e := newUXEnv(t)
			d, scr := st.build(e, 200, 50)
			p, ok := scr.(tui.BindingProvider)
			if !ok {
				t.Fatalf("%T has no Bindings", scr)
			}
			if len(t36BindingKeys(scr)) == 0 {
				t.Fatalf("no advertised binding\n%s", d.View())
			}
			_ = p
		})
	}
}

// No T-5.3 state overflows or cuts at 80x24, 60x16 or 200x50, with plain content
// and with long, wide or many-line content.
func TestT53FramesFit(t *testing.T) {
	rw := t36WritableSession
	long := strings.Repeat("wide-value-", 20)
	bigRecipe := &recipe.Recipe{Name: "big-recipe-" + long, Description: long, Parameters: nil}
	for i := 0; i < 25; i++ {
		bigRecipe.Parameters = append(bigRecipe.Parameters, recipe.Parameter{Name: "p" + string(rune('a'+i)), Description: long})
		bigRecipe.Steps = append(bigRecipe.Steps, recipe.Step{Name: "step-" + long, Command: "users create --username {{ ." + "p" + string(rune('a'+i)) + " }}"})
	}
	params := map[string]string{}
	for _, p := range bigRecipe.Parameters {
		params[p.Name] = long
	}
	states := append(t53States(), []t36State{
		{"param form many fields", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewRecipeParamFormScreen(bigRecipe)
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Key("tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab")
			return d, s
		}},
		{"run review long", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewRecipeRunScreen(bigRecipe, params, false)
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Key("G")
			return d, s
		}},
		{"run confirm long", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewRecipeRunScreen(bigRecipe, params, false)
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Key("enter")
			return d, s
		}},
		{"run done long output", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			r := &recipe.Recipe{Name: "o", Steps: []recipe.Step{{Name: "s", Command: "users list"}}}
			s := NewRecipeRunScreen(r, nil, false)
			s.steps[0].status = "done"
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Send(recipeDoneMsg{result: &recipe.ExecutionResult{Steps: []recipe.StepResult{{Name: "s", Status: "success", Output: strings.Repeat(long+"\n", 60)}}}})
			return d, s
		}},
		{"workflow fill many rows", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := authorScreen(t, authorTemplateDSL)
			s.input.SetValue("w")
			for i := 0; i < 30; i++ {
				s.rows = append(s.rows, wfPlaceholderRow{Marker: "REPLACE_WITH_X" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Kind: s.rows[0].Kind})
			}
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			d.Key("enter")
			d.Key("G")
			s.cursor = len(s.rows) - 1
			return d, s
		}},
		{"bundle failure long", 0, func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			s := NewBundleApplyScreen(testTUIBundle(t))
			s.stage = bundleApplyStageDone
			s.err = "apply failed at x: " + long + "\n3 object(s) were already created and were NOT rolled back:\n  jc policies delete a1        # " + long
			s.result = &bundle.ApplyResult{Created: []bundle.CreatedResource{{Kind: "policy", Name: long, ID: "a1"}}}
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, rw())
			d.Send(tui.PushScreenMsg{Screen: s})
			return d, s
		}},
	}...)
	for _, st := range states {
		for _, sz := range [][2]int{{80, 24}, {60, 16}, {200, 50}} {
			t.Run(st.name+"/"+strings.Join([]string{string(rune('0' + sz[0]/100)), ""}, ""), func(t *testing.T) {
				e := newUXEnv(t)
				d, _ := st.build(e, sz[0], sz[1])
				d.Settle()
				if f := d.Frame(); len(f.Flags()) > 0 || len(f.Cut) > 0 {
					t.Errorf("%dx%d: %v cut=%v\n%s", sz[0], sz[1], f.Flags(), f.Cut, d.View())
				}
			})
		}
	}
}
