package component

import (
	"fmt"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// PlanView renders a bounded plan; Offset scrolls the details, never the target
// or decision line. Width and Height are the total available cell dimensions.
type PlanView struct {
	Details               session.Details
	Width, Height, Offset int
	Decision              string
	// Decisions replaces Decision when set: each entry is sanitized (spaces kept,
	// so typed text shows its boundaries) and wrapped by cells, never clipped.
	// When they do not all fit, the trailing entries are dropped, not the details' target.
	Decisions []string
}

func (v PlanView) View() string {
	if v.Width <= 0 || v.Height <= 0 {
		return ""
	}
	d := v.Details
	border := !style.Plain() && style.Glyphs().Focus != ">" && v.Width >= 4 && v.Height >= 4
	width, height := v.Width, v.Height
	if border {
		width -= 2
		height -= 2
	}
	// Sanitize each field, then compose: an unterminated escape in one field
	// must not swallow the trusted text beside it.
	clip := func(s string) string { return ansi.Truncate(s, width, "") }
	field := singleLine
	var pinned, lines []string
	if d.Class == "local" {
		// A local confirmation (discard, overwrite) has no target, org or count.
		pinned = []string{clip(field(d.Verb))}
	} else {
		var targets []string
		for _, t := range d.Targets {
			targets = append(targets, field(t))
		}
		joined := strings.Join(targets, ", ")
		if joined == "" {
			joined = "unknown"
		}
		pinned = []string{clip(fmt.Sprintf("Org: %s | Count: %d | Target: %s", field(d.Org), d.Count, joined))}
		if d.Class == "destructive" && height > 2 {
			pinned = append(pinned, clip("WARNING: Destructive action"))
		}
		lines = []string{fmt.Sprintf("%s (%s)", field(d.Verb), field(d.Class)), "Command: " + field(d.Command)}
		for i, id := range d.Targets {
			lines = append(lines, fmt.Sprintf("%s %d: %s", style.Glyphs().Selected, i+1, field(id)))
		}
		for _, l := range d.Diff {
			lines = append(lines, field(l))
		}
	}
	var decision []string
	if len(v.Decisions) > 0 {
		for _, l := range v.Decisions {
			decision = append(decision, strings.Split(ansi.Hardwrap(SanitizeTerminalText(l), max(width, 1), true), "\n")...)
		}
		decision = decision[:min(len(decision), max(height-len(pinned), 1))]
	} else {
		decision = []string{clip(field(v.Decision))}
	}
	budget := height - len(pinned) - len(decision)
	if budget < 0 {
		budget = 0
	}
	offset := v.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > len(lines)-budget {
		offset = len(lines) - budget
	}
	if offset < 0 {
		offset = 0
	}
	out := append([]string{}, pinned...)
	for _, line := range lines[offset:min(len(lines), offset+budget)] {
		out = append(out, clip(line))
	}
	for _, l := range decision {
		if len(out) < height {
			out = append(out, l)
		}
	}
	content := strings.Join(out, "\n")
	if border {
		color := style.ColorBorder
		if d.Class == "destructive" {
			color = style.ColorError
		}
		content = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(color).Width(width).Render(content)
	}
	return content
}
