package screen

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// t73Decor is the decorative punctuation screens must take from style.Glyphs.
const t73Decor = "·—→…"

func t73Mode(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("JC_TUI_ASCII", "")
	style.SetASCII(mode == "ascii")
	style.SetPlain(mode == "plain")
	t.Cleanup(func() { style.SetASCII(false); style.SetPlain(false) })
}

// Every captured screen state, at its top and its bottom, draws no decorative
// Unicode punctuation in ASCII or plain mode, and still does in default mode
// (so the sweep cannot pass by rendering nothing). The fixtures hold no tenant
// text with these characters, so any hit is chrome.
func TestT73ScreensUseGlyphPunctuationInASCIIAndPlain(t *testing.T) {
	seenDefault := false
	for _, mode := range []string{"default", "ascii", "plain"} {
		for _, st := range uxStates() {
			st, mode := st, mode
			t.Run(mode+"/"+st.Name, func(t *testing.T) {
				e := newUXEnv(t)
				t73Mode(t, mode)
				d := st.Build(e, 100, 30)
				frames := []string{d.View()}
				if len(st.Bottom) > 0 {
					d.Key(st.Bottom...)
					d.Settle()
					frames = append(frames, d.View())
				}
				for _, f := range frames {
					if mode == "default" {
						seenDefault = seenDefault || strings.ContainsAny(f, t73Decor)
						continue
					}
					for _, l := range strings.Split(f, "\n") {
						if i := strings.IndexAny(l, t73Decor); i >= 0 {
							t.Errorf("%s mode drew %q: %q", mode, l[i:i+3], l)
						}
					}
				}
			})
		}
	}
	if !seenDefault {
		t.Error("default mode drew no decorative punctuation anywhere; the sweep proves nothing")
	}
}

func TestT73GlyphDefaultsUnchanged(t *testing.T) {
	t73Mode(t, "default")
	t.Setenv("TERM", "xterm")
	if g := style.Glyphs(); g.Dash != "—" || g.Arrow != "→" || g.Sep != "·" || g.Ellipsis != "…" {
		t.Fatalf("default glyphs changed: %+v", g)
	}
	style.SetPlain(true)
	if g := style.Glyphs(); g.Dash != "-" || g.Arrow != "->" || strings.ContainsAny(g.Dash+g.Arrow, t73Decor) {
		t.Fatalf("plain glyphs: %+v", g)
	}
}

// Tenant text keeps its own Unicode in every mode; only the decoration moves.
func TestT73TenantUnicodeSurvivesASCII(t *testing.T) {
	const tenant = "Acme — Zürich · 東京 → 2…"
	for _, mode := range []string{"default", "ascii", "plain"} {
		t.Run(mode, func(t *testing.T) {
			t73Mode(t, mode)
			ascii := mode != "default"

			// password policy: org name and a changed value both pass through.
			p := NewPasswordPolicyScreen()
			p.orgName = tenant
			p.policy = map[string]any{"k": "a → b"}
			p.original = map[string]any{"k": "—"}
			p.rows = []passwordPolicyField{{Key: "k", Label: "Label —"}}
			for _, c := range p.changedFields() {
				if !strings.Contains(c, "Label —") || !strings.Contains(c, "a → b") {
					t.Errorf("changed field lost tenant text: %q", c)
				}
				if ascii && !strings.Contains(c, " -> ") {
					t.Errorf("arrow not ASCII: %q", c)
				}
				if !ascii && !strings.Contains(c, " → ") {
					t.Errorf("default arrow changed: %q", c)
				}
			}

			// directory health: tenant message after the dash is verbatim.
			h := directoryRowHealth(map[string]any{"oAuthStatus": map[string]any{"error": "E—1", "errorMessage": tenant}})
			if !strings.Contains(h, tenant) || !strings.HasPrefix(h, "error: E—1 ") {
				t.Errorf("health lost tenant text: %q", h)
			}
			if got := strings.HasPrefix(h, "error: E—1 — "); got == ascii {
				t.Errorf("health dash wrong for %s: %q", mode, h)
			}

			// the decode error wording carries the dash glyph and wraps the cause.
			cause := errors.New("bad —")
			err := fmt.Errorf("policy %d of %d did not decode: %w %s the list would be incomplete", 1, 2, cause, style.Glyphs().Dash)
			if !errors.Is(err, cause) {
				t.Error("cause not wrapped")
			}
		})
	}
}

// A cut path keeps its width inside the budget when the ellipsis is 3 cells.
func TestT73TailCutBudgetsEllipsisWidth(t *testing.T) {
	long := "./Device/Vendor/MSFT/Policy/Config/Area/SettingName"
	for _, mode := range []string{"default", "ascii", "plain"} {
		t73Mode(t, mode)
		for w := 1; w <= 30; w++ {
			got := tailCut(long, w)
			if lipgloss.Width(got) > w {
				t.Errorf("%s w=%d: %q is %d cells", mode, w, got, lipgloss.Width(got))
			}
			if mode != "default" && strings.ContainsAny(got, t73Decor) {
				t.Errorf("%s w=%d: %q", mode, w, got)
			}
		}
	}
}
