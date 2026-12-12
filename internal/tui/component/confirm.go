package component

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Confirm owns all keys while active. Call Invalidate on leave, edit or switch.
// A plan confirmation executes only through the session bound to the plan.
type Confirm struct {
	plan                  *session.Plan
	session               *session.Session
	details               session.Details
	callback              func(session.Action)
	simple                func()
	active, matched       bool
	mismatch              bool // the last enter did not match; cleared by the next edit
	input                 string
	offset, width, height int
}

func NewConfirm(s *session.Session, p *session.Plan, affirmative func(session.Action)) *Confirm {
	c := &Confirm{session: s, plan: p, callback: affirmative, active: p != nil}
	if p != nil {
		c.details = p.Details()
	}
	return c
}

// NewSimpleConfirm is for local operations such as discard or overwrite only.
// It has no target, org or count, so none is rendered.
func NewSimpleConfirm(question string, affirmative func()) *Confirm {
	return &Confirm{details: session.Details{Verb: question, Class: "local"}, simple: affirmative, active: true}
}

// Phase is where a confirmation stands.
type Phase int

const (
	PhaseDone   Phase = iota // closed: confirmed, cancelled or invalidated
	PhaseTyping              // the typed phrase is still required; printable keys are text
	PhaseArmed               // y confirms, n or esc cancels
)

// Phase reports the confirmation's state, so callers never read the view text.
func (c *Confirm) Phase() Phase {
	switch {
	case !c.active:
		return PhaseDone
	case c.details.Phrase != "" && !c.matched:
		return PhaseTyping
	}
	return PhaseArmed
}

// HasInput reports typed phrase text, so enter is only worth offering once there is something to check.
func (c *Confirm) HasInput() bool { return c.input != "" }

func (c *Confirm) Confirming() bool          { return c.active }
func (c *Confirm) SetSize(width, height int) { c.width = width; c.height = height }
func (c *Confirm) Invalidate() {
	if c.plan != nil {
		c.plan.Invalidate()
	}
	c.active = false
	c.input = ""
	c.mismatch = false
}

// Update consumes every key, including keys that have no effect.
func (c *Confirm) Update(msg tea.KeyMsg) {
	if !c.active {
		return
	}
	switch msg.String() {
	case "esc":
		c.Invalidate()
		return
	case "up", "pgup":
		if c.offset > 0 {
			c.offset--
		}
		return
	case "down", "pgdown":
		c.offset++
		return
	}
	if c.Phase() == PhaseTyping {
		switch msg.String() {
		case "enter":
			c.matched = c.input == c.details.Phrase
			c.mismatch = !c.matched
		case "backspace", "ctrl+h":
			c.mismatch = false
			r := []rune(c.input)
			if len(r) > 0 {
				c.input = string(r[:len(r)-1])
			}
		default:
			// Terminals send space as KeySpace, not KeyRunes.
			if msg.Type == tea.KeySpace {
				c.input += " "
				c.mismatch = false
			} else if msg.Type == tea.KeyRunes {
				c.mismatch = false
				for _, r := range msg.Runes {
					if !unicode.IsControl(r) && len(c.input) < 4096 {
						c.input += string(r)
					}
				}
			}
		}
		return
	}
	// Only a lowercase y confirms: Y is a different key elsewhere (copy CLI) and
	// must never arm a write. N cancels in either case.
	switch msg.String() {
	case "n", "N":
		c.Invalidate()
	case "y":
		c.active = false
		if c.plan != nil {
			_ = c.plan.Execute(c.session, c.callback)
		} else if c.simple != nil {
			c.simple()
		}
	}
}

func (c *Confirm) View() string {
	if !c.active {
		return ""
	}
	pv := PlanView{Details: c.details, Width: c.width, Height: c.height, Offset: c.offset, Decision: "y: confirm | n/esc: cancel"}
	if c.Phase() == PhaseTyping {
		pv.Decision = ""
		pv.Decisions = []string{
			fmt.Sprintf("Type %s then enter | esc: cancel", singleLine(c.details.Phrase)),
			fmt.Sprintf("Typed (%d characters): [%s]", len([]rune(c.input)), c.echo()),
		}
		if c.mismatch {
			pv.Decisions = append(pv.Decisions, "Input does not match. Edit it, then press enter.")
		}
	}
	return pv.View()
}

// echo is the typed text made printable with every rune kept, so a stray
// space, a lookalike or an invisible character is visible between the
// brackets. Invisible characters that sanitizing would drop show as <U+XXXX>.
// A very long input shows its tail, which is where the typing is happening.
func (c *Confirm) echo() string {
	var b strings.Builder
	for _, r := range c.input {
		if s := SanitizeTerminalText(string(r)); s != "" {
			b.WriteString(s)
		} else {
			fmt.Fprintf(&b, "<U+%04X>", r)
		}
	}
	out := b.String()
	if limit := 3 * max(c.width-4, 10); ansi.StringWidth(out) > limit {
		ell := style.Glyphs().Ellipsis
		out = ansi.TruncateLeft(out, ansi.StringWidth(out)-limit+ansi.StringWidth(ell), ell)
	}
	return out
}
