package style

import (
	"os"
	"sync/atomic"

	"github.com/charmbracelet/bubbles/spinner"
)

// Glyph inventory (Unicode / ASCII):
// tabs and focus ▸ › / >; arrows ← → ↑ ↓ / <- -> ^ v;
// chart █ ░ and spark ▁▂▃▄▅▆▇█ / # . and .:-=+*#@;
// spinner braille / -\|/; ellipsis … / ...; selected ▌ / >;
// borders ─│╭╮╰╯═║ / none; bullets • ◉ ✓ ✗ / * o + x;
// separator · / |; dash — / -; change arrow → / ->.
// Screen migrations must use these equivalents rather than literal glyphs.
type GlyphSet struct {
	Focus, Selected, Filled, Empty, Metric, LeftRight string
	Spark                                             string
	Spinner                                           spinner.Spinner
	// Ellipsis marks a cut or pending text; it is 3 cells in ASCII, so budget by
	// lipgloss.Width, never by a fixed 1.
	Ellipsis string
	// Sep separates inline items of one line (a hint row, a status line).
	Sep string
	// Dash joins a label to its explanation ("name - detail"); Arrow shows a
	// change from one value to another. Both are decoration only, never data.
	Dash, Arrow string
}

var plain atomic.Bool
var ascii atomic.Bool

// SetASCII selects ASCII glyphs at startup.
func SetASCII(v bool) { ascii.Store(v) }

// SetPlain configures plain rendering at startup, before screens are created.
func SetPlain(v bool) { plain.Store(v) }
func Plain() bool     { return plain.Load() }

// ASCII reports whether the terminal uses ASCII decorations.
func ASCII() bool {
	return Plain() || ascii.Load() || os.Getenv("TERM") == "linux" || os.Getenv("JC_TUI_ASCII") == "1"
}

// Glyphs returns the set for this terminal. Plain mode always uses ASCII.
func Glyphs() GlyphSet {
	if ASCII() {
		return GlyphSet{">", ">", "#", ".", "o", "left/right", ".:-=+*#@", spinner.Line, "...", "|", "-", "->"}
	}
	return GlyphSet{"▸", "▌", "█", "░", "◉", "←→", "▁▂▃▄▅▆▇█", spinner.Dot, "…", "·", "—", "→"}
}
