package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/ask"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	tea "github.com/charmbracelet/bubbletea"
)

type t57Term struct{ buf strings.Builder }

func (w *t57Term) Write(p []byte) (int, error) { return w.buf.Write(p) }
func (w *t57Term) Close() error                { return nil }

func t57Event1(t *testing.T) (*EventDetailScreen, *uxEnv) {
	t.Helper()
	e := newUXEnv(t)
	s := NewEventDetailScreen(testEvent)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return s, e
}

// press returns the flash the key produced, running the screen's own command.
func t57Press(t *testing.T, s *EventDetailScreen, names ...string) []tui.FlashMsg {
	t.Helper()
	var out []tui.FlashMsg
	for _, n := range names {
		_, cmd := s.Update(uxKeyMsg(t, n))
		if cmd == nil {
			continue
		}
		if f, ok := cmd().(tui.FlashMsg); ok {
			out = append(out, f)
		}
	}
	return out
}

func TestT57EventDetailCopyJSONIsHonest(t *testing.T) {
	// Native clipboard works: a success, and the JSON that was on screen.
	s, e := t57Event1(t)
	f := t57Press(t, s, "y")
	if len(f) != 1 || f[0].Severity != component.Success || !strings.Contains(f[0].Text, "Copied event JSON") {
		t.Fatalf("native copy: %+v", f)
	}
	var back map[string]any
	if len(e.Clipboard) != 1 || json.Unmarshal([]byte(e.Clipboard[0]), &back) != nil || back["event_type"] != "user_login" {
		t.Fatalf("clipboard = %v", e.Clipboard)
	}

	// Native fails, OSC52 is written: a warning, never a success.
	term := &t57Term{}
	uxSwap(t, &clipboardWriteFunc, func(string) error { return errors.New("no xclip") })
	uxSwap(t, &terminalOutput, func() (io.WriteCloser, error) { return term, nil })
	f = t57Press(t, s, "y")
	if len(f) != 1 || f[0].Severity != component.Warn || strings.Contains(f[0].Text, "Copied") {
		t.Fatalf("osc52 copy must be a warning: %+v", f)
	}
	if !strings.Contains(term.buf.String(), "\x1b]52;c;") {
		t.Errorf("no OSC52 written: %q", term.buf.String())
	}

	// Neither works: an error that says so.
	uxSwap(t, &terminalOutput, func() (io.WriteCloser, error) { return nil, errNoTerminal })
	f = t57Press(t, s, "y")
	if len(f) != 1 || f[0].Severity != component.Error || !strings.Contains(f[0].Text, "Clipboard unavailable") || !strings.Contains(f[0].Text, "no xclip") {
		t.Fatalf("total failure must be an error: %+v", f)
	}
}

func TestT57EventDetailExportReportsClipboardAndFileFailures(t *testing.T) {
	s, e := t57Event1(t)
	uxSwap(t, &clipboardWriteFunc, func(string) error { return errors.New("boom") })
	uxSwap(t, &terminalOutput, func() (io.WriteCloser, error) { return nil, errNoTerminal })
	f := t57Press(t, s, "ctrl+e", "j")
	if len(f) != 1 || f[0].Severity != component.Error || !strings.Contains(f[0].Text, "Export error") || !strings.Contains(f[0].Text, "Clipboard unavailable") {
		t.Fatalf("a failed export copy must say so: %+v", f)
	}
	if s.exporting {
		t.Error("the prompt must close after the choice")
	}

	// File export goes to the temp HOME, and the flash names the file.
	if err := os.MkdirAll(filepath.Join(e.Dir, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	f = t57Press(t, s, "ctrl+e", "J")
	if len(f) != 1 || f[0].Severity == component.Error || !strings.HasPrefix(f[0].Text, "Exported to ") {
		t.Fatalf("file export: %+v", f)
	}
	path := strings.TrimPrefix(f[0].Text, "Exported to ")
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 || strings.HasPrefix(path, "/Users/") {
		t.Fatalf("exported file %q: %v", path, err)
	}

	// A location that cannot be written is an error, not a silent success.
	uxSwap(t, &userHomeDir, func() (string, error) { return "", errors.New("no home") })
	blocker := filepath.Join(e.Dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	uxSwap(t, &getwd, func() (string, error) { return filepath.Join(blocker, "dir"), nil })
	f = t57Press(t, s, "ctrl+e", "J")
	if len(f) != 1 || f[0].Severity != component.Error {
		t.Fatalf("unwritable export must be an error: %+v", f)
	}
}

func TestT57EventDetailShowsAge(t *testing.T) {
	s := NewEventDetailScreen(testEvent)
	s.now = func() time.Time { return time.Date(2024, 1, 15, 13, 30, 0, 0, time.UTC) }
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if v := s.View(); !strings.Contains(v, "user_login / 2024-01-15T10:30:00Z (3h ago)") {
		t.Errorf("age missing:\n%s", v)
	}
	s.now = func() time.Time { return time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC) }
	if !strings.Contains(s.View(), "(in the future)") {
		t.Error("an event from the future is not flagged")
	}
	if s.age() == "" || NewEventDetailScreen(json.RawMessage(`{"event_type":"x"}`)).age() != "" {
		t.Error("an event without a timestamp must show no age")
	}
}

func t57LongEvent() json.RawMessage {
	m := map[string]any{"event_type": "user_login", "timestamp": "2024-01-15T10:30:00Z"}
	for i := 0; i < 40; i++ {
		m[fmt.Sprintf("field_%02d", i)] = strings.Repeat("value ", 30)
	}
	m["user_agent"] = strings.Repeat("Mozilla/5.0 ", 40)
	b, _ := json.Marshal(m)
	return b
}

func TestT57EventDetailBoundedAtSmallSizes(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {60, 12}, {40, 8}} {
		w, h := sz[0], sz[1]
		s := NewEventDetailScreen(t57LongEvent())
		s.Update(tea.WindowSizeMsg{Width: w, Height: h})
		s.explanation = strings.Repeat("An admin signed in from an unusual address. ", 20)
		s.viewport.SetContent(s.renderContent())
		check := func(what string) {
			t.Helper()
			f := uxAnalyze(s.View(), w, h)
			if f.Lines > h || f.Widest > w {
				t.Errorf("%dx%d %s: %d lines, %d wide\n%s", w, h, what, f.Lines, f.Widest, s.View())
			}
		}
		check("fields")
		s.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
		check("export prompt")
		if !strings.Contains(s.View(), "Export") {
			t.Errorf("%dx%d: the export prompt was cut off", w, h)
		}
		s.Update(tea.KeyMsg{Type: tea.KeyEsc})
		for i := 0; i < 50; i++ {
			s.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
		check("scrolled")
	}
}

func TestT57EventDetailSanitizesEveryTenantString(t *testing.T) {
	ev := json.RawMessage(`{"event_type":"evil\u001b]0;pwned\u0007type","timestamp":"2024-01-15T10:30:00Z\u001b[31m","k\u001b[2Jey":"v\u009b31mal\u202eue","nested":{"a":"\u001b[1m"}}`)
	s := NewEventDetailScreen(ev)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, out := range []string{s.View(), s.Title()} {
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x9b) || strings.ContainsRune(out, 0x07) || strings.ContainsRune(out, 0x202e) {
			t.Errorf("a control sequence reached the view: %q", out)
		}
	}
	// The explanation and its error stay sanitized.
	s.Update(ExplainResultMsg{Generation: s.explainGen, Err: errors.New("bad \x1b]0;x\x07 reply")})
	if strings.ContainsRune(s.View(), 0x1b) {
		t.Error("an explanation error carries an escape")
	}
}

func TestT57EventDetailExplainErrorsAreTyped(t *testing.T) {
	s, _ := t57Event1(t)
	uxSwap(t, &newAskClientFunc, func() (ask.Client, error) { return nil, errors.New("conversational mode is disabled") })
	_, cmd := s.Update(keyRune('x'))
	for _, m := range executeBatchCmd(cmd) {
		if r, ok := m.(ExplainResultMsg); ok {
			s.Update(r)
		}
	}
	if !strings.Contains(s.explainErr, "AI explain is not available: conversational mode is disabled") {
		t.Errorf("setup failure: %q", s.explainErr)
	}
	for err, want := range map[error]string{
		context.DeadlineExceeded:               "AI request timed out",
		context.Canceled:                       "AI request cancelled",
		errors.New("LLM API error (HTTP 500)"): "AI request failed: LLM API error (HTTP 500)",
	} {
		s.explainGen++
		s.Update(ExplainResultMsg{Generation: s.explainGen, Err: err})
		if !strings.Contains(s.explainErr, want) {
			t.Errorf("%v: %q lacks %q", err, s.explainErr, want)
		}
	}
}

func TestT57EventDetailExplainUnchanged(t *testing.T) {
	calls := 0
	uxSwap(t, &newAskClientFunc, func() (ask.Client, error) {
		calls++
		return &mockAskClient{result: &ask.TranslateResult{Explanation: "fine \x1b[31mred\x1b[0m"}}, nil
	})
	s := NewEventDetailScreen(testEvent)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	_, cmd := s.Update(keyRune('x'))
	if !s.Busy() || !s.SafeToLeave() {
		t.Error("explain is a read: Busy and safe to leave")
	}
	for _, m := range executeBatchCmd(cmd) {
		if r, ok := m.(ExplainResultMsg); ok {
			s.Update(r)
		}
	}
	if calls != 1 || strings.ContainsRune(s.View(), 0x1b) || !strings.Contains(s.View(), "fine red") {
		t.Errorf("calls %d\n%s", calls, s.View())
	}
	if strings.Contains(hints(s.Bindings()), "x:explain") == false {
		t.Error("x:explain not advertised once done")
	}
}

func TestT57EventDetailBindingsPerState(t *testing.T) {
	s := NewEventDetailScreen(t57LongEvent())
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	h := hints(s.Bindings())
	for _, want := range []string{"x:explain", "y:copy JSON", "ctrl+e:export", "j:scroll down"} {
		if !strings.Contains(h, want) {
			t.Errorf("browse hints lack %q: %s", want, h)
		}
	}
	if strings.Contains(h, "k:scroll up") {
		t.Errorf("scroll up offered at the top: %s", h)
	}
	s.Update(keyRune('j'))
	if !strings.Contains(hints(s.Bindings()), "k:scroll up") {
		t.Error("scroll up not offered after scrolling")
	}
	s.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	h = hints(s.Bindings())
	if !strings.Contains(h, "j:json clipboard") || !strings.Contains(h, "J:json file") || strings.Contains(h, "x:explain") {
		t.Errorf("export prompt hints: %s", h)
	}
	if !s.Confirming() {
		t.Error("the export prompt owns the next key")
	}
	s.explaining = true
	s.exporting = false
	if strings.Contains(hints(s.Bindings()), "x:explain") {
		t.Error("explain offered while one runs")
	}
}
