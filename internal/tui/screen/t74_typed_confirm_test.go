package screen

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/charmbracelet/lipgloss"
)

// T-7.4 (R7 B1): the typed-phrase confirmation through the real App, at the
// three reference sizes, on the fake transport and the fake clipboard.

var t74Sizes = [][2]int{{80, 24}, {100, 30}, {200, 50}}

func t74Deletes(d *uxDriver) int {
	n := 0
	for _, l := range d.env.Log.Entries() {
		if strings.HasPrefix(l, "net DELETE ") {
			n++
		}
	}
	return n
}

// t74Fits fails when a frame overflows or the typed prompt is not on screen.
func t74Fits(t *testing.T, d *uxDriver, w, h int, want ...string) string {
	t.Helper()
	v := d.View()
	if lipgloss.Height(v) > h || lipgloss.Width(v) > w {
		t.Fatalf("%dx%d frame is %dx%d:\n%s", w, h, lipgloss.Width(v), lipgloss.Height(v), v)
	}
	for _, s := range want {
		if !strings.Contains(v, s) {
			t.Fatalf("%dx%d lacks %q:\n%s", w, h, s, v)
		}
	}
	return v
}

type t74Case struct {
	name  string
	open  func(t *testing.T, w, h int) *uxDriver // leaves the typed prompt open and empty
	typed string                                 // a wrong text of the phrase's length
	final func(*testing.T, *uxDriver)            // what must hold after the one confirmed write
}

func t74Cases() []t74Case {
	return []t74Case{
		{"detail", func(t *testing.T, w, h int) *uxDriver {
			e := newUXEnv(t)
			d := t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail})(t, e, w, h).d
			uxbKeys("D")(d)
			return d
		}, "user0X", func(t *testing.T, d *uxDriver) {
			if n := t74Deletes(d); n != 1 {
				t.Fatalf("want exactly one DELETE, got %d: %v", n, d.env.Log.Entries())
			}
		}},
		{"bulk", func(t *testing.T, w, h int) *uxDriver {
			e := newUXEnv(t)
			d := t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Routes: t71Mixed})(t, e, w, h).d
			uxbKeys("space", "j", "space", "j", "space", "A", "enter")(d)
			return d
		}, "delete 3 usxrs", func(t *testing.T, d *uxDriver) {
			if n := t74Deletes(d); n != 3 {
				t.Fatalf("want one DELETE per marked user (3), got %d: %v", n, d.env.Log.Entries())
			}
		}},
	}
}

func t74Phrase(t *testing.T, d *uxDriver) string {
	t.Helper()
	m := guardPhraseRe.FindStringSubmatch(d.View())
	if m == nil {
		t.Fatalf("no typed prompt:\n%s", d.View())
	}
	return m[1]
}

func TestT74WrongSameLengthThenCorrectThenY(t *testing.T) {
	for _, c := range t74Cases() {
		for _, sz := range t74Sizes {
			w, h := sz[0], sz[1]
			t.Run(c.name+"/"+itoa(w), func(t *testing.T) {
				d := c.open(t, w, h)
				phrase := t74Phrase(t, d)
				if len([]rune(phrase)) != len([]rune(c.typed)) {
					t.Fatalf("test text %q must be as long as %q", c.typed, phrase)
				}
				t74Fits(t, d, w, h, "Typed (0 characters): []")
				d.Type(c.typed)
				v := t74Fits(t, d, w, h, "["+c.typed+"]")
				if strings.Contains(v, "does not match") {
					t.Fatalf("notice before any enter:\n%s", v)
				}
				uxbKeys("enter")(d)
				t74Fits(t, d, w, h, "does not match", "["+c.typed+"]", "Type "+phrase)
				if strings.Contains(d.View(), "y: confirm") {
					t.Fatal("a wrong name armed")
				}
				// y and Y while typing are text, not decisions.
				d.Type("yY")
				v = t74Fits(t, d, w, h, "["+c.typed+"yY]")
				if strings.Contains(v, "does not match") {
					t.Fatalf("stale notice after editing:\n%s", v)
				}
				if t74Deletes(d) != 0 || len(d.env.Clipboard) != 0 {
					t.Fatalf("a write or a copy happened while typing: %v", d.env.Log.Entries())
				}
				// Rewrite the whole text to the exact phrase and check it.
				for range []rune(c.typed + "yY") {
					d.Key("backspace")
				}
				d.Type(phrase)
				uxbKeys("enter")(d)
				v = t74Fits(t, d, w, h, "y: confirm")
				if strings.Contains(v, "does not match") || strings.Contains(v, "Typed (") {
					t.Fatalf("stale typing feedback once armed:\n%s", v)
				}
				d.Type("Y")
				uxbKeys()(d)
				if t74Deletes(d) != 0 || len(d.env.Clipboard) != 0 || !strings.Contains(d.View(), "y: confirm") {
					t.Fatalf("Y must neither write nor copy nor close the prompt:\n%s", d.View())
				}
				uxbKeys("y")(d)
				d.Settle()
				c.final(t, d)
				if len(d.env.Clipboard) != 0 {
					t.Fatalf("clipboard touched: %v", d.env.Clipboard)
				}
			})
		}
	}
}

func TestT74CancelLeavesNoStaleFeedback(t *testing.T) {
	for _, c := range t74Cases() {
		for _, sz := range t74Sizes {
			w, h := sz[0], sz[1]
			for _, cancel := range []string{"esc", "n"} {
				t.Run(c.name+"/"+itoa(w)+"/"+cancel, func(t *testing.T) {
					d := c.open(t, w, h)
					phrase := t74Phrase(t, d)
					d.Type(c.typed)
					uxbKeys("enter")(d)
					t74Fits(t, d, w, h, "does not match")
					if cancel == "n" {
						// n is text while typing; arm with the exact phrase, then n cancels.
						for range []rune(c.typed) {
							d.Key("backspace")
						}
						d.Type(phrase)
						uxbKeys("enter")(d)
					}
					uxbKeys(cancel)(d)
					v := d.View()
					if strings.Contains(v, "does not match") || strings.Contains(v, "Typed (") || strings.Contains(v, "y: confirm") {
						t.Fatalf("prompt or feedback survived %s:\n%s", cancel, v)
					}
					uxbKeys("y")(d)
					if t74Deletes(d) != 0 {
						t.Fatalf("a write happened after cancel: %v", d.env.Log.Entries())
					}
					// A reopened prompt is fresh: empty draft, no notice.
					if c.name == "detail" {
						uxbKeys("D")(d)
					} else {
						uxbKeys("A", "enter")(d)
					}
					t74Fits(t, d, w, h, "Typed (0 characters): []")
					if strings.Contains(d.View(), "does not match") {
						t.Fatalf("stale notice on reopen:\n%s", d.View())
					}
				})
			}
		}
	}
}

// Spaces and long Unicode: the exact phrase still arms, a lookalike does not, and
// the prompt stays on screen at every size.
func TestT74LongUnicodeTargetThroughApp(t *testing.T) {
	name := strings.Repeat("管理者", 20) + " Zoë 👩‍💻 end"
	for _, sz := range t74Sizes {
		w, h := sz[0], sz[1]
		t.Run(itoa(w), func(t *testing.T) {
			e := newUXEnv(t)
			d := t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				return NewDetailScreen(uxEntry(t, "users"), uxbUser, name)
			}})(t, e, w, h).d
			uxbKeys("D")(d)
			t74Fits(t, d, w, h, "Typed (0 characters): []", "end then enter")
			wrong := name[:len(name)-1] + "d "
			d.Type(wrong)
			uxbKeys("enter")(d)
			t74Fits(t, d, w, h, "does not match", "Typed (", "characters): [")
			for range []rune(wrong) {
				d.Key("backspace")
			}
			d.Type(name)
			uxbKeys("enter")(d)
			t74Fits(t, d, w, h, "y: confirm")
			uxbKeys("y")(d)
			d.Settle()
			if n := t74Deletes(d); n != 1 {
				t.Fatalf("want one DELETE, got %d", n)
			}
		})
	}
}
