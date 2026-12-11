package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui/screen"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// recipeStepTimeout bounds one step process. It is independent of the run's
// context on purpose: stopping a run never kills a write already in flight.
const recipeStepTimeout = 5 * time.Minute

var (
	// recipeExecutable names the binary a step runs in; tests inject a fake.
	recipeExecutable = os.Executable
	// recipeProcStart launches one step process and returns once it has
	// started. Tests inject a fake so no real binary is ever executed.
	recipeProcStart = startRecipeProc
)

// recipeProcWait returns the step's stdout, stderr and exit error.
type recipeProcWait func() (stdout, stderr string, err error)

func startRecipeProc(ctx context.Context, bin string, argv, env []string) (recipeProcWait, error) {
	if ctx.Err() != nil {
		return nil, errors.New("recipe cancelled")
	}
	stepCtx, cancel := context.WithTimeout(context.Background(), recipeStepTimeout)
	c := exec.CommandContext(stepCtx, bin, argv...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr, c.Env = &out, &errb, env
	if err := c.Start(); err != nil {
		cancel()
		return nil, err
	}
	return func() (string, string, error) {
		defer cancel()
		err := c.Wait()
		return out.String(), errb.String(), err
	}, nil
}

// recipeIdentityEnv is every variable that can redirect a step to another
// profile, org, region or output format. They are removed from the inherited
// environment and re-set from the session, so a step cannot see a different
// tenant than the screen that confirmed it. JC_API_KEY and JC_CONFIG stay as
// inherited: they are what the TUI itself authenticated with.
var recipeIdentityEnv = []string{
	"JC_PROFILE", "JC_ORG_ID", "JC_REGION", "JC_OUTPUT", "JC_DEFAULTS_OUTPUT",
	"JC_PLAN", "JC_NO_COLOR", "JC_NO_UPDATE_CHECK",
}

// recipeStepEnv pins environ to the session identity and a capture-friendly
// output format (json, no color, no update notice).
func recipeStepEnv(environ []string, sess *session.Session) []string {
	drop := map[string]bool{}
	for _, k := range recipeIdentityEnv {
		drop[k] = true
	}
	out := make([]string, 0, len(environ)+6)
	for _, kv := range environ {
		if k, _, _ := strings.Cut(kv, "="); !drop[k] {
			out = append(out, kv)
		}
	}
	out = append(out, "JC_PROFILE="+sess.Profile(), "JC_OUTPUT=json", "JC_NO_COLOR=1", "JC_NO_UPDATE_CHECK=1")
	if id := sess.OrgID(); id != "" {
		out = append(out, "JC_ORG_ID="+id)
	}
	if region := sess.Hosts().Region; region != "" {
		out = append(out, "JC_REGION="+region)
	}
	return out
}

// newTUIRecipeRunner builds the isolated step starter for sess. Each step is a
// child process of the current binary, run with an argument vector (never a
// shell string), an explicit --org for the session profile and a pinned
// environment. Nothing here reads or writes process-global viper state while
// the TUI runs: the command tree used to canonicalize a step is built once,
// here, before the program starts, and the identity inputs are read once.
func newTUIRecipeRunner(sess *session.Session) screen.RecipeStepStarter {
	if sess == nil { // fail closed: the policy has nothing to authorize against
		return func(_ context.Context, args []string) (func() (string, error), error) {
			if _, err := screen.RecipeStepPolicy(nil, args); err != nil {
				return nil, err
			}
			return nil, errors.New("recipe steps blocked: no session")
		}
	}
	root := NewRootCmd()
	var findMu sync.Mutex // cobra's Find merges flag sets, so it is not safe to share
	var pin []string
	if p := sess.Profile(); p != "" && config.ProfileExists(p) {
		pin = []string{"--org", p}
	}
	env := recipeStepEnv(os.Environ(), sess)
	return func(ctx context.Context, args []string) (func() (string, error), error) {
		if ctx.Err() != nil {
			return nil, errors.New("recipe cancelled")
		}
		path, err := screen.RecipeStepPolicy(sess, args)
		if err != nil {
			return nil, err
		}
		findMu.Lock()
		c, _, ferr := root.Find(args)
		resolved := ""
		if ferr == nil && c != nil {
			resolved = c.CommandPath()
		}
		findMu.Unlock()
		if resolved != path {
			return nil, fmt.Errorf("recipe step does not resolve to %s", path)
		}
		if sess.Profile() == "" {
			return nil, errors.New("recipe steps blocked: no profile is attached to this session")
		}
		bin, err := recipeExecutable()
		if err != nil {
			return nil, fmt.Errorf("cannot locate the jc binary: %w", err)
		}
		wait, err := recipeProcStart(ctx, bin, append(append([]string(nil), pin...), args...), env)
		if err != nil {
			return nil, err
		}
		return func() (string, error) {
			stdout, stderr, err := wait()
			if err != nil {
				msg := err.Error()
				if s := strings.TrimSpace(stderr); s != "" {
					msg = s
				}
				return stdout, errors.New(msg)
			}
			return stdout, nil
		}, nil
	}
}

// newTUIRecipeDispatcher returns the one-phase view of the isolated runner for
// callers that still assign screen.RecipeDispatcher (cmd/tui.go), and installs
// the runner as screen.RecipeStepRunner, which the run screen prefers because
// it can start a step atomically with respect to Dispose. With no argument it
// binds the session newTUISession built last; with none built the policy has
// no session and denies every step.
func newTUIRecipeDispatcher(explicit ...*session.Session) recipe.CommandDispatcher {
	sess := lastTUISession.Load()
	if len(explicit) > 0 {
		sess = explicit[0]
	}
	start := newTUIRecipeRunner(sess)
	screen.RecipeStepRunner = start
	return func(args []string) (string, error) {
		wait, err := start(context.Background(), args)
		if err != nil {
			return "", err
		}
		return wait()
	}
}
