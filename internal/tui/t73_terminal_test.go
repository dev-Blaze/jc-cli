package tui

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// The window title cut mark follows the glyph mode; tenant text stays Unicode.
func TestT73WindowTitleEllipsisFollowsMode(t *testing.T) {
	t.Setenv("JC_TUI_ASCII", "")
	t.Setenv("TERM", "xterm")
	long := "Zürich — " + strings.Repeat("東", 60)
	if got := WindowTitle("prod", long); !strings.Contains(got, "…") || !strings.Contains(got, "Zürich — ") {
		t.Fatalf("default title: %q", got)
	}
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	got := WindowTitle("prod", long)
	if strings.ContainsAny(got, "…·") || !strings.Contains(got, "...") || !strings.Contains(got, "Zürich — ") {
		t.Fatalf("plain title: %q", got)
	}
}
