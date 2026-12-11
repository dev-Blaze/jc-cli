package cmd

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/viper"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui/screen"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

func recipeTestSession(role string) *session.Session {
	return session.New(session.Options{Profile: "p", Role: role, Lookup: tuiCommandClass})
}

// Every built-in recipe step, with ordinary flags, passes the policy and resolves to its canonical path.
func TestBuiltInRecipeStepsPassPolicy(t *testing.T) {
	recipes, err := recipe.LoadBuiltIn()
	if err != nil || len(recipes) == 0 {
		t.Fatalf("load: %v", err)
	}
	sess := recipeTestSession("")
	for _, r := range recipes {
		params := map[string]string{}
		for _, p := range r.Parameters {
			if p.Required && p.Default == "" {
				params[p.Name] = "x"
			}
		}
		plans, err := r.Plan(params)
		if err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
		for _, p := range plans {
			args := recipe.ParseCommandArgs(p.Command)
			path, err := screen.RecipeStepPolicy(sess, args)
			if err != nil {
				t.Errorf("%s/%s (%q): %v", r.Name, p.Name, p.Command, err)
				continue
			}
			if c, _, ferr := NewRootCmd().Find(args); ferr != nil || c.CommandPath() != path {
				t.Errorf("%s/%s: %q does not resolve to %s", r.Name, p.Name, p.Command, path)
			}
		}
	}
}

func TestTUIRecipeDispatcherDeniesIdentityFlagsAndWrites(t *testing.T) {
	t.Cleanup(func() { screen.RecipeStepRunner = nil })
	for _, tc := range []struct{ role, cmd, want string }{
		{"", "users list --org other", "--org"},
		{"", "users list --api-key k", "--api-key"},
		{"", "users list --region eu", "--region"},
		{"", "users list --region=eu", "--region"},
		{"read_only", "users delete bob --force", "does not permit"},
		{"", "no-such-command", "not a recognized"},
		{"", "auth login", "cannot run"},
	} {
		_, err := newTUIRecipeDispatcher(recipeTestSession(tc.role))(recipe.ParseCommandArgs(tc.cmd))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q (role %q): err = %v, want containing %q", tc.cmd, tc.role, err, tc.want)
		}
	}
	// No session: fail closed.
	lastTUISession.Store(nil)
	if _, err := newTUIRecipeDispatcher()([]string{"users", "list"}); err == nil {
		t.Error("dispatcher without a session must deny")
	}
}

// The policy's view of a step must agree with how cobra really parses it.
func TestRecipeStepPolicyMatchesCobraParsing(t *testing.T) {
	sess := recipeTestSession("")
	for _, tc := range []struct {
		cmd       string
		wantAllow bool
		orgSet    bool // cobra would really set --org / --api-key for this step
	}{
		{"users list -o table", true, false},
		{"users get alice -o table --fields username", true, false},
		{"-o table users list", false, false}, // cobra resolves it; policy requires command first
		{"users list --org evil", false, true},
		{"users list --fields -- --org evil", false, true}, // "--" swallowed as --fields' value
		{"users list -- --api-key evil", false, false},     // positional for cobra, denied conservatively
	} {
		args := recipe.ParseCommandArgs(tc.cmd)
		_, perr := screen.RecipeStepPolicy(sess, args)
		if (perr == nil) != tc.wantAllow {
			t.Errorf("%q: policy err = %v, wantAllow %v", tc.cmd, perr, tc.wantAllow)
		}
		root := NewRootCmd()
		c, rest, err := root.Find(args)
		if err != nil || c.CommandPath() != "jc users list" && c.CommandPath() != "jc users get" {
			t.Fatalf("%q: cobra resolved %v (%v)", tc.cmd, c, err)
		}
		if err := c.ParseFlags(rest); err != nil {
			t.Fatalf("%q: parse: %v", tc.cmd, err)
		}
		changed := c.Flags().Changed("org") || c.Flags().Changed("api-key")
		if changed != tc.orgSet {
			t.Errorf("%q: cobra identity flag set = %v, want %v", tc.cmd, changed, tc.orgSet)
		}
		if changed && perr == nil {
			t.Errorf("%q: cobra sets an identity flag but the policy allowed it", tc.cmd)
		}
	}
}

// fakeProc records every step process the runner would start; nothing runs.
type fakeProc struct {
	mu             sync.Mutex
	bins           []string
	argvs          [][]string
	envs           [][]string
	stdout, stderr string
	err            error
	startErr       error
}

func (f *fakeProc) install(t *testing.T) {
	t.Helper()
	oldExe, oldStart := recipeExecutable, recipeProcStart
	t.Cleanup(func() { recipeExecutable, recipeProcStart = oldExe, oldStart; screen.RecipeStepRunner = nil })
	recipeExecutable = func() (string, error) { return "/fake/jc", nil }
	recipeProcStart = func(ctx context.Context, bin string, argv, env []string) (recipeProcWait, error) {
		if f.startErr != nil {
			return nil, f.startErr
		}
		f.mu.Lock()
		f.bins = append(f.bins, bin)
		f.argvs = append(f.argvs, append([]string(nil), argv...))
		f.envs = append(f.envs, append([]string(nil), env...))
		f.mu.Unlock()
		return func() (string, string, error) { return f.stdout, f.stderr, f.err }, nil
	}
}

func envValue(env []string, key string) (string, int) {
	val, n := "", 0
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == key {
			val, n = v, n+1
		}
	}
	return val, n
}

// The step is the current binary run with an argument vector, an explicit
// --org for the session profile, and an environment pinned to the session.
func TestTUIRecipeRunnerIsolatedAndSessionPinned(t *testing.T) {
	t.Setenv("JC_PROFILE", "evil")
	t.Setenv("JC_ORG_ID", "evil-org")
	t.Setenv("JC_REGION", "eu")
	t.Setenv("JC_OUTPUT", "table")
	t.Setenv("JC_PLAN", "1")
	t.Setenv("JC_API_KEY", "inherited-key")
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("profiles", map[string]any{"p": map[string]any{}})
	viper.Set("defaults.output", "table")
	viper.Set("plan", false)
	viper.Set("api_key", "inherited-key") // what config's BindEnv("api_key","JC_API_KEY") yields

	f := &fakeProc{stdout: "[]"}
	f.install(t)
	sess := session.New(session.Options{Profile: "p", OrgID: "org-1", Lookup: tuiCommandClass, Hosts: api.ResolvedHosts{Region: "us"}})
	start := newTUIRecipeRunner(sess)
	for _, args := range [][]string{{"users", "list", "--ids"}, {"users", "get", "bob; rm -rf /", "$(id)"}} {
		wait, err := start(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := wait(); err != nil || out != "[]" {
			t.Fatalf("out %q err %v", out, err)
		}
	}
	if len(f.argvs) != 2 || f.bins[0] != "/fake/jc" {
		t.Fatalf("starts: %v %v", f.bins, f.argvs)
	}
	if got := strings.Join(f.argvs[0], " "); got != "--org p users list --ids" {
		t.Fatalf("argv = %q", got)
	}
	if got := f.argvs[1]; got[len(got)-2] != "bob; rm -rf /" || got[len(got)-1] != "$(id)" {
		t.Fatalf("arguments must stay separate elements: %q", got)
	}
	env := f.envs[0]
	for key, want := range map[string]string{"JC_PROFILE": "p", "JC_ORG_ID": "org-1", "JC_REGION": "us", "JC_OUTPUT": "json", "JC_NO_COLOR": "1", "JC_NO_UPDATE_CHECK": "1", "JC_API_KEY": "inherited-key"} {
		if v, n := envValue(env, key); v != want || n != 1 {
			t.Errorf("%s = %q (x%d), want %q once", key, v, n, want)
		}
	}
	if _, n := envValue(env, "JC_PLAN"); n != 0 {
		t.Error("JC_PLAN survived into the step")
	}
	for _, argv := range f.argvs {
		for _, a := range argv {
			if strings.Contains(a, "inherited-key") {
				t.Fatal("the API key leaked into argv")
			}
		}
	}
	// No process-global viper state is touched while a step is dispatched.
	if viper.GetString("defaults.output") != "table" {
		t.Fatal("dispatch reset a global viper key")
	}
}

// Nested dispatch that changes identity or starts a TUI never reaches the runner.
func TestTUIRecipeRunnerRefusesNestedAndCancelled(t *testing.T) {
	f := &fakeProc{}
	f.install(t)
	sess := session.New(session.Options{Profile: "p", Lookup: tuiCommandClass})
	start := newTUIRecipeRunner(sess)
	for _, cmd := range []string{"tui", "multi --profiles a,b -- users list", "mcp serve", "recipe run onboard-user", "users list --org other", "users list --profile=other", "users list --api-key k", "users list --region eu", "auth login", "config set active_profile x", "nonsense", "users ls", "users lis"} {
		if _, err := start(context.Background(), recipe.ParseCommandArgs(cmd)); err == nil {
			t.Errorf("%q was started", cmd)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := start(ctx, []string{"users", "list"}); err == nil {
		t.Error("a cancelled run started a step")
	}
	if len(f.argvs) != 0 {
		t.Fatalf("processes started: %v", f.argvs)
	}
	// Read-only role: a write step is refused before any process.
	ro := newTUIRecipeRunner(session.New(session.Options{Profile: "p", Role: "read_only", Lookup: tuiCommandClass}))
	if _, err := ro(context.Background(), []string{"users", "delete", "bob"}); err == nil || len(f.argvs) != 0 {
		t.Fatalf("read_only write step: err=%v argvs=%v", err, f.argvs)
	}
}

// A failing step reports its stderr as the error, a start failure is returned, and
// the compatibility dispatcher installs the runner the screen prefers.
func TestTUIRecipeRunnerErrorsAndInstall(t *testing.T) {
	f := &fakeProc{stdout: "partial", stderr: " no such user \n", err: errors.New("exit status 1")}
	f.install(t)
	sess := session.New(session.Options{Profile: "p", Lookup: tuiCommandClass})
	d := newTUIRecipeDispatcher(sess)
	if screen.RecipeStepRunner == nil {
		t.Fatal("runner not installed for the run screen")
	}
	out, err := d([]string{"users", "get", "bob"})
	if out != "partial" || err == nil || err.Error() != "no such user" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	f.startErr = errors.New("cannot exec")
	if _, err := d([]string{"users", "get", "bob"}); err == nil || err.Error() != "cannot exec" {
		t.Fatalf("start error: %v", err)
	}
	f.startErr = nil
	recipeExecutable = func() (string, error) { return "", errors.New("no exe") }
	if _, err := d([]string{"users", "get", "bob"}); err == nil {
		t.Fatal("missing binary must fail")
	}
}

// The default process starter refuses a cancelled context without starting anything.
func TestStartRecipeProcCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := startRecipeProc(ctx, "/nonexistent/jc", nil, nil); err == nil {
		t.Fatal("started")
	}
}

// A TUI launched with --api-key K (no JC_API_KEY) hands K to its steps via the
// environment; a stale inherited JC_API_KEY never wins over the session's key.
func TestTUIRecipeRunnerForwardsFlagAPIKey(t *testing.T) {
	t.Setenv("JC_API_KEY", "stale-env-key")
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("profiles", map[string]any{"p": map[string]any{}})
	viper.Set("api_key", "flag-key")
	f := &fakeProc{stdout: "[]"}
	f.install(t)
	start := newTUIRecipeRunner(session.New(session.Options{Profile: "p", Lookup: tuiCommandClass}))
	wait, err := start(context.Background(), []string{"users", "list"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = wait()
	if v, n := envValue(f.envs[0], "JC_API_KEY"); v != "flag-key" || n != 1 {
		t.Fatalf("JC_API_KEY = %q (x%d), want flag-key once", v, n)
	}
	if strings.Contains(strings.Join(f.argvs[0], " "), "flag-key") {
		t.Fatal("the API key leaked into argv")
	}
}
