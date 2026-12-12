package style

import (
	"os"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/bubbles/spinner"
)

// Glyph inventory (Unicode / ASCII):
// tabs and focus ▸ › / >; arrows ← → ↑ ↓ / <- -> ^ v;
// chart █ ░ and spark ▁▂▃▄▅▆▇█ / # . and .:-=+*#@;
// spinner braille / -\|/; ellipsis … / ...; selected ▌ / >;
// borders ─│╭╮╰╯═║ / none; bullets • ◉ ✓ ✗ / * o + x.
// Screen migrations must use these equivalents rather than literal glyphs.
type GlyphSet struct {
	Focus, Selected, Filled, Empty, Metric, LeftRight string
	Spark                                             string
	Spinner                                           spinner.Spinner
}

var plain atomic.Bool
var ascii atomic.Bool

// SetASCII selects ASCII glyphs at startup.
func SetASCII(v bool) { ascii.Store(v) }

// SetPlain configures plain rendering at startup, before screens are created.
func SetPlain(v bool) { plain.Store(v) }
func Plain() bool     { return plain.Load() }

// ASCII reports whether the ASCII glyph set is in use: plain mode, NO_COLOR
// (SetASCII), TERM=linux or JC_TUI_ASCII=1.
func ASCII() bool {
	return Plain() || ascii.Load() || os.Getenv("TERM") == "linux" || os.Getenv("JC_TUI_ASCII") == "1"
}

// Glyphs returns the set for this terminal. Plain mode always uses ASCII.
func Glyphs() GlyphSet {
	if ASCII() {
		return GlyphSet{">", ">", "#", ".", "o", "left/right", ".:-=+*#@", spinner.Line}
	}
	return GlyphSet{"▸", "▌", "█", "░", "◉", "←→", "▁▂▃▄▅▆▇█", spinner.Dot}
}

// asciiFold maps every chrome glyph of the inventory (GLYPHS.md) to one ASCII
// cell, so a fold never changes a line's width or a column's alignment.
var asciiFold = map[rune]rune{
	'·': '|', '—': '-', '•': '*', '…': '~', '›': '>', '←': '<', '→': '>', '↑': '^', '↓': 'v', '↔': '-', '↳': '>', '⊘': '-',
	'─': '-', '│': '|', '═': '=', '║': '|', '┌': '+', '┐': '+', '└': '+', '┘': '+', '├': '+', '┤': '+', '┬': '+', '┴': '+', '┼': '+',
	'╭': '+', '╮': '+', '╰': '+', '╯': '+',
	'▁': '.', '▂': ':', '▃': '-', '▄': '=', '▅': '+', '▆': '*', '▇': '#', '█': '#', '▌': '>', '░': '.', '▸': '>', '◉': 'o',
	'○': 'o', '☐': 'o', '☑': 'x', '✓': '+', '✗': 'x',
}

// FoldASCII is the shell's last step in ASCII mode: every inventory glyph that
// a screen drew from a literal or a Lip Gloss border becomes its ASCII cell. Only
// the inventory is touched, so CJK and other data pass through unchanged.
//
// shortcut: this also folds the same runes inside data (an object name with a
// middle dot shows a bar); migrate a source to Glyphs() when that matters.
func FoldASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 {
			return r
		}
		if a, ok := asciiFold[r]; ok {
			return a
		}
		return r
	}, s)
}
