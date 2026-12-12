package style

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func nonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

// R5 N4 / R6 N4: bordered styles were built once with Unicode borders, so ASCII
// and plain frames still drew box glyphs. The mode is read on each render, and
// the frame keeps its height.
func TestBorderedStylesFollowGlyphMode(t *testing.T) {
	all := map[string]Bordered{"H2": H2, "Border": Border, "TableHeader": TableHeader, "FilterInput": FilterInput,
		"StatusBar": StatusBar, "SectionHeader": SectionHeader, "WidgetBox": WidgetBox}
	t.Setenv("TERM", "xterm")
	t.Setenv("JC_TUI_ASCII", "")
	uni := map[string]string{}
	for n, b := range all {
		uni[n] = b.Render("word")
		if !nonASCII(uni[n]) {
			t.Errorf("%s: Unicode mode drew no box glyph: %q", n, uni[n])
		}
	}
	for _, mode := range []string{"ascii", "env", "plain"} {
		switch mode {
		case "ascii":
			SetASCII(true)
		case "env":
			SetASCII(false)
			t.Setenv("JC_TUI_ASCII", "1")
		case "plain":
			t.Setenv("JC_TUI_ASCII", "")
			SetPlain(true)
		}
		for n, b := range all {
			got := b.Render("word")
			if nonASCII(got) {
				t.Errorf("%s/%s: non-ASCII border: %q", mode, n, got)
			}
			if lipgloss.Height(got) != lipgloss.Height(uni[n]) || lipgloss.Width(got) != lipgloss.Width(uni[n]) {
				t.Errorf("%s/%s: size changed from %dx%d to %dx%d", mode, n, lipgloss.Width(uni[n]), lipgloss.Height(uni[n]), lipgloss.Width(got), lipgloss.Height(got))
			}
		}
		SetASCII(false)
		SetPlain(false)
	}
}

func TestEllipsisAndSepFollowGlyphMode(t *testing.T) {
	t.Setenv("TERM", "xterm")
	t.Setenv("JC_TUI_ASCII", "")
	if g := Glyphs(); g.Ellipsis != "…" || g.Sep != "·" {
		t.Fatalf("%+v", g)
	}
	t.Setenv("JC_TUI_ASCII", "1")
	if g := Glyphs(); g.Ellipsis != "..." || g.Sep != "|" || strings.ContainsAny(g.Ellipsis+g.Sep, "…·") {
		t.Fatalf("%+v", g)
	}
}
