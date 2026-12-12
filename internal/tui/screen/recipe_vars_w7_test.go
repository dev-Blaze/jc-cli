package screen

import (
	"context"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
)

func w7Rec(params []recipe.Parameter, steps ...recipe.Step) *recipe.Recipe {
	r := t53Recipe(steps...)
	r.Parameters = params
	return r
}

func w7Text(s *RecipeRunScreen) string { return strings.Join(s.bodyLines(), "\n") }

// A variable used in a hidden slot and a visible one, an unused one and an
// unproven one (split by shell-style tokenizing) never print, in review, confirm or results.
func TestW7VarsAcrossHiddenVisibleUnusedAndUnprovenSlots(t *testing.T) {
	both, unused, unproven, wh := w7Marker+"BOTH", w7Marker+"UNUSED", strings.ToLower(w7Marker)+"   unprov", w7Marker+"WHEN"
	rec := w7Rec([]recipe.Parameter{
		{Name: "both"}, {Name: "unused"}, {Name: "unproven"}, {Name: "gate"},
		{Name: "days", Type: "int", Default: "7"}, {Name: "who", Default: "bob"},
	},
		recipe.Step{Name: "call", Command: "api get /x/{{ .both }} --header 'A: {{ .both }}' --note {{ .both }}"},
		recipe.Step{Name: "up", Command: "api get /y --note {{ .unproven }}"},
		recipe.Step{Name: "ok", Command: "users get {{ .who }} --limit {{ .days }}", When: "{{ eq .gate \"" + wh + "\" }}"},
	)
	params := map[string]string{"both": both, "unused": unused, "unproven": unproven, "gate": wh}
	sess := matchSession("", map[string]string{"jc api get": "read-only"})
	s := t53Run(t, rec, params, sess)
	review := w7Text(s)
	// The unproven value is not redacted in its own step (the step prints what runs),
	// but the Variables list cannot vouch for it and hides it.
	if !strings.Contains(review, "Variables") {
		t.Fatalf("no vars:\n%s", review)
	}
	vars := review[strings.Index(review, "Variables"):]
	for _, m := range []string{both, unused, unproven, wh} {
		if strings.Contains(vars, m) || (m != unproven && strings.Contains(review, m)) {
			t.Fatalf("%s in review:\n%s", m, review)
		}
	}
	if !strings.Contains(vars, "unproven = [redacted]") {
		t.Fatalf("unproven var must be hidden:\n%s", vars)
	}
	if !strings.Contains(review, "who = bob") || !strings.Contains(review, "days = 7") {
		t.Fatalf("proven-visible and int vars must stay readable:\n%s", review)
	}
	s.Update(guardKey("enter"))
	if v := s.View(); strings.Contains(v, w7Marker) {
		t.Fatalf("secret in confirm:\n%s", v)
	}
}

func TestW7ConfirmViewOfWriteRecipeHidesVars(t *testing.T) {
	rec := w7Rec([]recipe.Parameter{{Name: "tok", Required: true}},
		recipe.Step{Name: "post", Command: "api post /y?k={{ .tok }} -t -d{{ .tok }} --note {{ .tok }}"})
	sess := matchSession("", map[string]string{"jc api post": "destructive"})
	s := t53Run(t, rec, map[string]string{"tok": w7Marker}, sess)
	if v := w7Text(s); strings.Contains(v, w7Marker) {
		t.Fatalf("secret in review:\n%s", v)
	}
	s.Update(guardKey("enter"))
	if v := s.View(); strings.Contains(v, w7Marker) {
		t.Fatalf("secret in confirm:\n%s", v)
	}
}

// Step output, step errors and the final message are masked with the known secrets,
// including the JSON-escaped and URL-escaped forms tools echo back.
func TestW7ResultsMaskKnownSecrets(t *testing.T) {
	sec := "p@ss\"w7" + w7Marker
	rec := w7Rec([]recipe.Parameter{{Name: "tok", Required: true}},
		recipe.Step{Name: "call", Command: "api get /x --header 'A: {{ .tok }}'"})
	sess := matchSession("", map[string]string{"jc api get": "read-only"})
	var echoed string
	installRunner(t, &t53Runner{out: func(args []string) string {
		echoed = strings.Join(args, " ")
		return `{"echo":"` + strings.NewReplacer(`"`, `\"`).Replace(sec) + `"}` + "\nurl=/x?a=p%40ss%22w7" + w7Marker + "\nraw " + sec
	}})
	s := t53Run(t, rec, map[string]string{"tok": sec}, sess)
	confirmRecipeRun(s)
	drainRun(s)()
	if !strings.Contains(echoed, sec) {
		t.Fatalf("execution argv must be untouched, got %q", echoed)
	}
	// Results arrive through the program loop in the real app; feed the same shapes.
	s.Update(recipeDoneMsg{
		result: &recipe.ExecutionResult{Steps: []recipe.StepResult{{Name: "call", Status: "failed", Output: `{"echo":"p@ss\"w7` + w7Marker + `"}` + "\nurl=/x?a=p%40ss%22w7" + w7Marker + "\nraw " + sec, Error: sec}}, Message: "failed with " + sec},
		err:    context.DeadlineExceeded,
	})
	s.err = "step call failed: " + sec
	for i := range s.steps {
		s.steps[i].status = "failed"
	}
	if v := w7Text(s); strings.Contains(v, w7Marker) || strings.Contains(v, "p@ss") {
		t.Fatalf("secret in results:\n%s", v)
	}
}

// Execution is bound to the reviewed plan: redaction never touches argv or the authorized payload.
func TestW7RedactionDoesNotChangeAuthorizedPlanOrArgv(t *testing.T) {
	rec := w7Rec([]recipe.Parameter{{Name: "tok", Required: true}},
		recipe.Step{Name: "call", Command: "api get /x?k={{ .tok }} -t -d{{ .tok }}"})
	sess := matchSession("", map[string]string{"jc api get": "read-only"})
	r := &t53Runner{}
	installRunner(t, r)
	s := t53Run(t, rec, map[string]string{"tok": w7Marker}, sess)
	if !strings.Contains(string(s.action.Plan), w7Marker) {
		t.Fatalf("authorized plan must keep the real command: %s", s.action.Plan)
	}
	confirmRecipeRun(s)
	drainRun(s)()
	want := []string{"api", "get", "/x?k=" + w7Marker, "-t", "-d" + w7Marker}
	if len(r.starts) != 1 || strings.Join(r.starts[0], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q", r.starts)
	}
}

// No built-in recipe review turns unreadable: nothing in steps or Variables is redacted.
func TestW7BuiltinReviewsStayReadable(t *testing.T) {
	all, err := recipe.LoadBuiltIn()
	if err != nil || len(all) == 0 {
		t.Fatal(err)
	}
	for _, r := range all {
		params := map[string]string{}
		for _, p := range r.Parameters {
			if p.Required {
				params[p.Name] = "alice"
				if p.Type == "int" {
					params[p.Name] = "3"
				}
			}
		}
		s := NewRecipeRunScreen(r, params, true)
		s.Init()
		if s.err != "" {
			t.Fatalf("%s: %s", r.Name, s.err)
		}
		if v := strings.Join(s.reviewLines(), "\n"); strings.Contains(v, "[redacted]") || strings.Contains(v, "[hidden]") {
			t.Errorf("%s review is over-redacted:\n%s", r.Name, v)
		}
	}
}
