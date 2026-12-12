package component

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func t74Confirm(name string, calls *int) *Confirm {
	s := session.New(session.Options{Profile: "test", OrgID: "org", Lookup: func(string) (string, bool) { return "destructive", true }})
	a := session.NewAction([]string{"jc", "users", "delete"}, []string{"id-1"}, []byte(`{}`))
	return NewConfirm(s, session.NewPlan(s, a, nil, name), func(session.Action) { *calls++ })
}

func t74Type(c *Confirm, text string) {
	for _, r := range text {
		if r == ' ' {
			c.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		} else {
			c.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func t74Enter(c *Confirm) { c.Update(tea.KeyMsg{Type: tea.KeyEnter}) }

func TestT74EchoAndMismatchFeedback(t *testing.T) {
	calls := 0
	c := t74Confirm("user01", &calls)
	c.SetSize(80, 24)
	if v := c.View(); !strings.Contains(v, "Typed (0 characters): []") || strings.Contains(v, "does not match") {
		t.Fatalf("empty:\n%s", v)
	}
	t74Type(c, "user0X")
	if v := c.View(); !strings.Contains(v, "Typed (6 characters): [user0X]") || strings.Contains(v, "does not match") {
		t.Fatalf("typed:\n%s", v)
	}
	t74Enter(c)
	v := c.View()
	if c.Phase() != PhaseTyping || !strings.Contains(v, "does not match") || !strings.Contains(v, "Typed (6 characters): [user0X]") {
		t.Fatalf("wrong enter:\n%s", v)
	}
	// Scrolling is not editing: the notice stays. Editing clears it.
	c.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !strings.Contains(c.View(), "does not match") {
		t.Fatal("scroll cleared the notice")
	}
	c.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if v := c.View(); strings.Contains(v, "does not match") || !strings.Contains(v, "Typed (5 characters): [user0]") {
		t.Fatalf("edit should clear:\n%s", v)
	}
	t74Type(c, "1")
	t74Enter(c)
	if c.Phase() != PhaseArmed {
		t.Fatalf("exact name must arm: %v", c.Phase())
	}
	if v := c.View(); strings.Contains(v, "does not match") || !strings.Contains(v, "y: confirm") {
		t.Fatalf("stale notice after arming:\n%s", v)
	}
	// Uppercase Y never confirms; lowercase does, once.
	c.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Y")})
	if calls != 0 || c.Phase() != PhaseArmed {
		t.Fatal("Y must not confirm")
	}
	c.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if calls != 1 || c.Confirming() {
		t.Fatalf("calls %d", calls)
	}
}

func TestT74ExactComparisonAndBoundaries(t *testing.T) {
	calls := 0
	c := t74Confirm("a b", &calls)
	c.SetSize(80, 24)
	for _, typed := range []string{"a b ", " a b", "a  b", "A b", "a b\u200b"} {
		c.input = ""
		t74Type(c, typed)
		t74Enter(c)
		if c.Phase() != PhaseTyping || !strings.Contains(c.View(), "does not match") {
			t.Errorf("%q must not match", typed)
		}
	}
	c.input = ""
	t74Type(c, " a  b ")
	if v := c.View(); !strings.Contains(v, "Typed (6 characters): [ a  b ]") {
		t.Fatalf("spaces must sit inside visible boundaries:\n%s", v)
	}
	c.input = ""
	t74Type(c, "a b\u200b")
	if v := c.View(); !strings.Contains(v, "[a b<U+200B>]") {
		t.Fatalf("invisible character hidden:\n%s", v)
	}
	c.input = ""
	t74Type(c, "a b")
	t74Enter(c)
	if c.Phase() != PhaseArmed {
		t.Fatal("exact phrase must arm")
	}
}

func TestT74CancelClearsFeedbackAndInput(t *testing.T) {
	calls := 0
	c := t74Confirm("user01", &calls)
	c.SetSize(80, 24)
	t74Type(c, "nope")
	t74Enter(c)
	c.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if c.Confirming() || c.View() != "" || c.HasInput() || c.mismatch {
		t.Fatal("cancel must leave no draft or notice behind")
	}
}

func TestT74VisibleAtSizesIncludingLongUnicode(t *testing.T) {
	long := strings.Repeat("管理者グループ", 12) + " Zoë 👩‍💻 end"
	for _, ascii := range []bool{false, true} {
		style.SetASCII(ascii)
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {200, 50}} {
			for _, name := range []string{"user01", long} {
				calls := 0
				c := t74Confirm(name, &calls)
				c.SetSize(sz[0], sz[1])
				typed := name[:len(name)-1] + "X"
				t74Type(c, typed)
				t74Enter(c)
				v := c.View()
				if lipgloss.Width(v) > sz[0] || lipgloss.Height(v) > sz[1] {
					t.Fatalf("ascii=%v %dx%d %d cells wide, %d high:\n%s", ascii, sz[0], sz[1], lipgloss.Width(v), lipgloss.Height(v), v)
				}
				for _, want := range []string{"Typed (", "does not match", "characters): [", "Org:"} {
					if !strings.Contains(v, want) {
						t.Fatalf("ascii=%v %dx%d lacks %q:\n%s", ascii, sz[0], sz[1], want, v)
					}
				}
				// The end of the typed text, where the mistake is, is on screen.
				if !strings.Contains(v, "X]") && !strings.Contains(strings.ReplaceAll(v, "\n", ""), "X]") {
					t.Fatalf("typed tail not visible:\n%s", v)
				}
			}
		}
	}
	style.SetASCII(false)
}

func TestT74HugeInputKeepsTail(t *testing.T) {
	calls := 0
	c := t74Confirm("user01", &calls)
	c.SetSize(80, 24)
	t74Type(c, strings.Repeat("a", 3000)+"TAIL")
	v := c.View()
	if lipgloss.Height(v) > 24 || !strings.Contains(v, "TAIL]") || strings.Contains(v, "does not match") {
		t.Fatalf("huge input:\n%s", v)
	}
}
