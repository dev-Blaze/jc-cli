package screen

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
)

func t58Picker(t *testing.T, w, h int) (*uxDriver, *TablePickerScreen) {
	t.Helper()
	e := newUXEnv(t)
	s := NewTablePickerScreen(uxEntry(t, "system-insights"), []string{"apps", "battery", "os_version", "users", "quarantine", "hosts"})
	d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, t36WritableSession())
	d.Send(tui.PushScreenMsg{Screen: s})
	d.Settle()
	return d, s
}

// R3 N9: in the filter, q, H, ctrl+o and ? are text. j and k are letters too.
func TestT58TablePickerFilterTypesShellKeys(t *testing.T) {
	d, s := t58Picker(t, 80, 24)
	d.Key("/")
	d.Type("q?Hjk")
	if d.Quit() {
		t.Fatal("q quit the app while typing in the filter")
	}
	if got := s.list.Filter(); got != "q?Hjk" {
		t.Fatalf("filter = %q, want the literal text q?Hjk", got)
	}
	if strings.Contains(d.View(), "Keyboard Shortcuts") {
		t.Fatal("? opened help while typing")
	}
	d.Key("ctrl+o")
	d.Settle()
	if !s.TextInputActive() || d.Quit() {
		t.Fatalf("ctrl+o left the screen mid-filter:\n%s", d.View())
	}
	if !strings.Contains(d.View(), "q?Hjk") {
		t.Fatalf("filter text lost:\n%s", d.View())
	}
	// F1 still opens help from the text field.
	d.Key("f1")
	d.Settle()
	if !strings.Contains(d.View(), "Keyboard Shortcuts") {
		t.Fatalf("F1 did not open help:\n%s", d.View())
	}
}

// Filter letters narrow the list; once the prompt closes j/k move again and q quits.
func TestT58TablePickerFilterThenBrowse(t *testing.T) {
	d, s := t58Picker(t, 80, 24)
	d.Key("/")
	d.Type("quarantine")
	if v := d.View(); !strings.Contains(v, "quarantine") || strings.Contains(v, "battery") {
		t.Fatalf("filter did not narrow:\n%s", v)
	}
	d.Key("esc", "esc") // the first clears the text, the second closes the prompt
	if s.TextInputActive() || s.list.Filter() != "" {
		t.Fatal("esc should clear and close the filter")
	}
	d.Key("j")
	if n, _ := s.list.Selected(); n != "battery" {
		t.Fatalf("j should move once browsing again, at %q", n)
	}
	d.Key("q")
	d.Settle()
	if !d.Quit() {
		t.Fatal("q should quit outside the filter")
	}
}

func TestT58TablePickerNoMatchAndOpen(t *testing.T) {
	d, s := t58Picker(t, 80, 24)
	d.Key("/")
	d.Type("zzz")
	if !strings.Contains(d.View(), "No tables match") {
		t.Fatalf("no-match state missing:\n%s", d.View())
	}
	d.Key("esc", "esc")
	d.Key("/")
	d.Type("os_")
	cmd := s.selectTable()
	if cmd == nil {
		t.Fatal("a filtered table should open")
	}
	if p, ok := cmd().(tui.PushScreenMsg); !ok || p.Screen.(*ListScreen).entry.ListEndpoint != "/systeminsights/os_version" {
		t.Fatalf("opened the wrong table: %#v", p)
	}
}
