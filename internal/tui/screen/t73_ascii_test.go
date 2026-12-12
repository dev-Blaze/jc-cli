package screen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// R5 N4: shared helpers draw their own cut marks and rules. In ASCII and plain
// they must be ASCII, while tenant text passing through them is left alone.
func TestT73SharedHelpersAreASCII(t *testing.T) {
	const tenant = "李小龍 — Bruce🥋 · x"
	for _, mode := range []string{"ascii", "plain"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("JC_TUI_ASCII", "1")
			style.SetASCII(true)
			style.SetPlain(mode == "plain")
			t.Cleanup(func() { style.SetASCII(false); style.SetPlain(false) })

			lines := make([]string, 30)
			for i := range lines {
				lines[i] = fmt.Sprintf("row %d", i)
			}
			chrome := strings.Join(windowLines(lines, 15, 8), "\n") + "\n" +
				clipCells("a long line of plain text", 10) + "\n" +
				strings.Join(wrapLines(strings.Repeat("x", 60), 20, 0, 2), "\n") + "\n" +
				fit("a long line of plain text", 10) + "\n" +
				style.SectionHeader.Render("Section") + "\n" +
				component.Loading{Noun: "users", Plain: true}.View()
			for _, r := range chrome {
				if r > 127 {
					t.Fatalf("non-ASCII %q in helper output:\n%s", r, chrome)
				}
			}
			if got := clipCells(tenant, 80); got != tenant {
				t.Fatalf("tenant text changed: %q", got)
			}
			if w := lipgloss.Width(clipCells("a long line of plain text", 10)); w != 10 {
				t.Fatalf("cut line is %d cells, want 10", w)
			}
		})
	}
	style.SetASCII(false)
	t.Setenv("JC_TUI_ASCII", "")
	t.Setenv("TERM", "xterm")
	if got := clipCells("a long line of plain text", 10); !strings.HasSuffix(got, "…") {
		t.Fatalf("Unicode mode lost its ellipsis: %q", got)
	}
}
