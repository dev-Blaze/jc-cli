package cmd

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"
)

// t62Screen quits itself after a short wait so a real program can run against
// a buffer: no terminal, no input.
type t62Screen struct{ title string }

func (s *t62Screen) Title() string { return s.title }
func (s *t62Screen) Init() tea.Cmd {
	return tea.Tick(300*time.Millisecond, func(time.Time) tea.Msg { return tea.Quit() })
}
func (s *t62Screen) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func (s *t62Screen) View() string                        { return "body" }

type t62Buf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *t62Buf) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *t62Buf) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func t62Env(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("JC_TUI_ASCII", "") // expected title uses the Unicode separator
	viper.Reset()
	t.Cleanup(func() { viper.Reset(); tuiTerminal.Store(nil); tuiProgram.Store(nil) })
}

func TestTUITerminalPlanFollowsConfig(t *testing.T) {
	t62Env(t)
	if p := tuiTerminalPlanFromConfig(); !p.AltScreen || p.Mouse {
		t.Fatalf("default plan %+v", p)
	}
	off := len(tuiProgramOptions())
	viper.Set("tui.mouse", true)
	if p := tuiTerminalPlanFromConfig(); !p.AltScreen || !p.Mouse {
		t.Fatalf("mouse plan %+v", p)
	}
	if on := len(tuiProgramOptions()); on != off+1 {
		t.Fatalf("mouse adds exactly one option: %d vs %d", on, off)
	}
}

func TestTUIConfigKeysRecognized(t *testing.T) {
	for _, k := range []string{"tui.mouse", "tui.plain"} {
		if !config.IsValidConfigKey(k) {
			t.Errorf("%s is not a recognized config key", k)
		}
	}
}

// runTUIWithBuffer runs the real option set (mouse per config) over an
// in-memory output and returns what the program wrote.
func runTUIWithBuffer(t *testing.T) string {
	t.Helper()
	app := tui.NewApp(&t62Screen{title: "Home"}, session.New(session.Options{Profile: "prod"}))
	installTUITerminal(app)
	out := &t62Buf{}
	opts := append(tuiProgramOptions(), tea.WithInput(nil), tea.WithOutput(out))
	p := tea.NewProgram(app, opts...)
	// A terminal reports its size at start; with no terminal the test does.
	go func() { time.Sleep(50 * time.Millisecond); p.Send(tea.WindowSizeMsg{Width: 80, Height: 24}) }()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestTUIMouseOptionWritesCapture(t *testing.T) {
	const mouseOn = "\x1b[?1002h" // cell-motion tracking
	t62Env(t)
	if out := runTUIWithBuffer(t); strings.Contains(out, mouseOn) || strings.Contains(out, "\x1b[?1003h") {
		t.Fatalf("mouse off by default but the program asked for it: %q", out)
	}
	viper.Set("tui.mouse", true)
	if out := runTUIWithBuffer(t); !strings.Contains(out, mouseOn) {
		t.Fatalf("tui.mouse=true did not enable cell-motion tracking: %q", out)
	}
}

func TestTUIWindowTitleReachesProgram(t *testing.T) {
	t62Env(t)
	out := runTUIWithBuffer(t)
	if !strings.Contains(out, "\x1b]2;jc · prod · Home\a") {
		t.Fatalf("title not written: %q", out)
	}
}

func TestTUISuspendInstalledOnlyWhereSupported(t *testing.T) {
	t62Env(t)
	app := tui.NewApp(&t62Screen{title: "Home"}, session.New(session.Options{Profile: "prod"}))
	installTUITerminal(app)
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyCtrlZ})
	if tui.SuspendSupported() {
		if cmd == nil {
			t.Fatal("ctrl+z not handled")
		}
		if _, ok := cmd().(tea.SuspendMsg); !ok {
			t.Fatalf("ctrl+z => %T", cmd())
		}
	} else if cmd != nil {
		t.Fatal("ctrl+z handled on a platform that cannot suspend")
	}
}
