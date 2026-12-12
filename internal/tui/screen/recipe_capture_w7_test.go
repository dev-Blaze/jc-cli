package screen

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	tea "github.com/charmbracelet/bubbletea"
)

// A value captured at run time and used in a hidden slot is masked wherever the
// result echoes it: the source step's output, the consuming step's output and
// error, and the final message. Short values too; execution argv is untouched.
func TestW7RuntimeCaptureInHiddenSlotIsMasked(t *testing.T) {
	for _, sec := range []string{w7Marker + "cap", "q9"} {
		for _, fail := range []bool{false, true} {
			rec := t53Recipe(
				recipe.Step{Name: "mint", Command: "api get /mint", Capture: "tok"},
				recipe.Step{Name: "use", Command: "api get /use --token {{ .tok }}"},
			)
			rec.OnSuccess = &recipe.Hook{Message: "done {{ .tok }}"}
			rec.OnFailure = &recipe.Hook{Message: "failed {{ .tok }}"}
			sess := matchSession("", map[string]string{"jc api get": "read-only"})

			var mu sync.Mutex
			var argv [][]string
			uxSwap(t, &RecipeStepRunner, RecipeStepStarter(func(ctx context.Context, args []string) (func() (string, error), error) {
				mu.Lock()
				argv = append(argv, append([]string(nil), args...))
				mu.Unlock()
				return func() (string, error) {
					if args[2] == "/mint" {
						return sec + "\n", nil
					}
					if fail {
						return "echo " + sec + " ordinary", errors.New("bad token " + sec)
					}
					return "echo " + sec + " ordinary", nil
				}, nil
			}))
			var sent []tea.Msg
			uxSwap(t, &teaProgramSend, func(m tea.Msg) { mu.Lock(); sent = append(sent, m); mu.Unlock() })

			s := t53Run(t, rec, nil, sess)
			confirmRecipeRun(s)
			drainRun(s)()
			mu.Lock()
			if len(argv) != 2 || argv[1][4] != sec {
				t.Fatalf("execution argv must carry the real value: %q", argv)
			}
			if len(sent) != 1 {
				t.Fatalf("sent %d messages", len(sent))
			}
			done := sent[0].(recipeDoneMsg)
			mu.Unlock()
			s.Update(done)
			s.err += " step failed: " + sec // errors are masked too
			for i := range s.steps {
				s.steps[i].status = "done"
			}
			text := w7Text(s)
			if strings.Contains(text, sec) {
				t.Fatalf("secret %q (fail=%v) leaked:\n%s", sec, fail, text)
			}
			if !strings.Contains(text, "ordinary") && !fail {
				t.Fatalf("ordinary output lost:\n%s", text)
			}
			if !strings.Contains(text, "[redacted]") {
				t.Fatalf("expected masking:\n%s", text)
			}
		}
	}
}

// A capture used in a visible slot is not a secret: built-in style recipes keep their output.
func TestW7RuntimeCaptureInVisibleSlotStaysReadable(t *testing.T) {
	rec := t53Recipe(
		recipe.Step{Name: "find", Command: "users list --limit 1", Capture: "id"},
		recipe.Step{Name: "show", Command: "users get {{ .id }}"},
	)
	sess := matchSession("", nil)
	r := &t53Runner{out: func(a []string) string { return "id-4242" }}
	installRunner(t, r)
	var sent []tea.Msg
	var mu sync.Mutex
	uxSwap(t, &teaProgramSend, func(m tea.Msg) { mu.Lock(); sent = append(sent, m); mu.Unlock() })
	s := t53Run(t, rec, nil, sess)
	confirmRecipeRun(s)
	drainRun(s)()
	mu.Lock()
	done := sent[0].(recipeDoneMsg)
	mu.Unlock()
	if len(done.secrets) != 0 {
		t.Fatalf("visible capture treated as secret: %q", done.secrets)
	}
	s.Update(done)
	if !strings.Contains(w7Text(s), "id-4242") {
		t.Fatalf("output masked:\n%s", w7Text(s))
	}
}
