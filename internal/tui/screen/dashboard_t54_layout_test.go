package screen

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// t54Mode sets one of the four rendering modes the fit gates cover.
func t54Mode(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("JC_TUI_ASCII", "")
	style.SetPlain(mode == "plain")
	style.SetASCII(mode == "no-color")
	t.Cleanup(func() { style.SetPlain(false); style.SetASCII(false) })
	switch mode {
	case "normal":
		t.Setenv("NO_COLOR", "")
		lipgloss.SetColorProfile(termenv.TrueColor)
	case "ascii":
		t.Setenv("JC_TUI_ASCII", "1")
	}
}

func t54MFARoutes(e *uxEnv) {
	e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"id":"o1"}]}`))
	e.Net.On("GET", "/api/organizations/o1", uxJSON(`{"id":"o1","settings":{"requireAdminMFA":true}}`))
}

// Every state of the dashboard, its settings and the MFA overview fits the
// terminal: no more lines than rows, no line wider than the columns.
func TestT54ScreensFit(t *testing.T) {
	states := []struct {
		name  string
		build func(e *uxEnv, w, h int) *uxDriver
	}{
		{"dashboard loading", func(e *uxEnv, w, h int) *uxDriver { return uxNested(e, w, h, NewDashboardScreen(), false) }},
		{"dashboard loaded", func(e *uxEnv, w, h int) *uxDriver { return uxNested(e, w, h, NewDashboardScreen(), true) }},
		{"dashboard focused", func(e *uxEnv, w, h int) *uxDriver {
			d := uxNested(e, w, h, NewDashboardScreen(), true)
			d.Key("tab", "tab", "j", "j")
			return d
		}},
		{"dashboard all errors", func(e *uxEnv, w, h int) *uxDriver {
			for _, p := range []string{"/api/systemusers", "/api/systems", "/api/commands", "/api/applications", "/api/v2/usergroups", "/api/v2/systemgroups", "/api/v2/policies"} {
				e.Net.On("GET", p, uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture with a rather long explanation that must be cut to fit"}`))
			}
			e.Net.On("POST", "/insights/directory/v1/events/count", uxStatus(http.StatusForbidden, `{"message":"no"}`))
			return uxNested(e, w, h, NewDashboardScreen(), true)
		}},
		{"settings", func(e *uxEnv, w, h int) *uxDriver {
			d := uxNested(e, w, h, NewDashboardScreen(), true)
			d.Key(",")
			d.Settle()
			d.Key("space")
			return d
		}},
		{"mfa loading", func(e *uxEnv, w, h int) *uxDriver {
			t54MFARoutes(e)
			return uxNested(e, w, h, NewMFAOverviewScreen(), false)
		}},
		{"mfa loaded", func(e *uxEnv, w, h int) *uxDriver {
			t54MFARoutes(e)
			return uxNested(e, w, h, NewMFAOverviewScreen(), true)
		}},
		{"mfa scrolled", func(e *uxEnv, w, h int) *uxDriver {
			t54MFARoutes(e)
			d := uxNested(e, w, h, NewMFAOverviewScreen(), true)
			d.Key("j", "j", "j", "j", "j")
			return d
		}},
		{"mfa error", func(e *uxEnv, w, h int) *uxDriver {
			e.Net.On("GET", "/api/organizations", uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture, and the explanation goes on and on for longer than eighty columns"}`))
			return uxNested(e, w, h, NewMFAOverviewScreen(), true)
		}},
	}
	for _, mode := range []string{"normal", "no-color", "ascii", "plain"} {
		for _, size := range [][2]int{{80, 24}, {200, 50}} {
			for _, st := range states {
				t.Run(fmt.Sprintf("%s/%dx%d/%s", mode, size[0], size[1], st.name), func(t *testing.T) {
					e := newUXEnv(t)
					t54Mode(t, mode)
					d := st.build(e, size[0], size[1])
					f := uxAnalyze(d.View(), size[0], size[1])
					if f.Lines > size[1] || f.Widest > size[0] {
						t.Errorf("%dx%d overflow: %d lines, widest %d, %v\n%s", size[0], size[1], f.Lines, f.Widest, f.Flags(), d.View())
					}
					if len(f.Cut) > 0 || len(f.Dropped) > 0 {
						t.Errorf("content cut: cut=%v dropped=%v", f.Cut, f.Dropped)
					}
					if mode == "plain" || mode == "ascii" {
						assertDashboardPlain(t, d.View())
					}
				})
			}
		}
	}
}

// The MFA overview keeps the Admin-Portal note and a position line while the
// not-enrolled list scrolls, and j/k move the window.
func TestT54MFAScrollKeepsNoteVisible(t *testing.T) {
	e := newUXEnv(t)
	t54MFARoutes(e)
	d := uxNested(e, 80, 24, NewMFAOverviewScreen(), true)
	top := d.View()
	for _, want := range []string{"Admin Portal-only", "j/k scroll", "lines 1-"} {
		if !strings.Contains(top, want) {
			t.Errorf("view lacks %q:\n%s", want, top)
		}
	}
	d.Key("G")
	for i := 0; i < 80; i++ {
		d.Key("j")
	}
	bottom := d.View()
	if bottom == top || !strings.Contains(bottom, "Admin Portal-only") || !strings.Contains(bottom, "of ") {
		t.Errorf("scrolling did not move the window:\n%s", bottom)
	}
	_ = tui.PopScreenMsg{}
}
