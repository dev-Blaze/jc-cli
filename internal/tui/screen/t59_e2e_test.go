package screen

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// t59World is a real App (Home, session, palette) over the fake transport.
type t59World struct {
	e       *uxEnv
	d       *uxDriver
	sess    *session.Session
	entries []tui.ResourceEntry
	recents *PaletteRecents
}

func t59Session(e *uxEnv, org, role string) *session.Session {
	return session.New(session.Options{Profile: "prod", OrgID: org, Role: role, Hosts: api.ResolvedHosts{Region: "us"}, Fetcher: e.Net.Fetcher()})
}

func newT59World(t *testing.T, role string, actions ...PaletteAction) *t59World {
	t.Helper()
	e := newUXEnv(t)
	uxRoutes(e)
	w := &t59World{e: e, entries: tui.BuildRegistry()}
	w.sess = t59Session(e, "org-a", role)
	w.mount(actions...)
	return w
}

func (w *t59World) mount(actions ...PaletteAction) {
	app := tui.NewApp(NewHomeScreen(w.entries), w.sess)
	app.NewHelpScreen = func() tui.Screen { return NewHelpScreen() }
	w.recents = InstallPalette(app, w.entries, w.sess, w.recents, actions...)
	w.d = &uxDriver{t: w.e.t, env: w.e, app: app}
	w.d.add(app.Init())
	w.d.Resize(80, 24)
	w.d.Settle()
}

func (w *t59World) open() {
	w.d.Key(":")
	w.d.Settle()
}
func (w *t59World) view() string { return w.d.View() }

func (w *t59World) writes() []string {
	var out []string
	for _, l := range w.e.Log.Entries() {
		if !strings.HasPrefix(l, "net ") {
			continue
		}
		if strings.HasPrefix(l, "net GET ") || strings.HasPrefix(l, "net POST /api/search/") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func t59Fits(t *testing.T, view string, w, h int) {
	t.Helper()
	if got := lipgloss.Height(view); got > h {
		t.Fatalf("height %d > %d:\n%s", got, h, view)
	}
	for i, l := range strings.Split(view, "\n") {
		if got := lipgloss.Width(l); got > w {
			t.Fatalf("line %d width %d > %d: %q", i, got, w, l)
		}
	}
}

func TestT59E2EJumpByAbbreviation(t *testing.T) {
	for _, tc := range []struct{ query, want string }{{"grp", "User Groups"}, {"google", "Google Workspace"}} {
		t.Run(tc.query, func(t *testing.T) {
			w := newT59World(t, "")
			w.open()
			w.d.Type(tc.query)
			view := w.view()
			lines := strings.Split(view, "\n")
			var rows []string
			for _, l := range lines {
				if strings.Contains(l, tc.want) {
					rows = append(rows, l)
				}
			}
			if len(rows) == 0 {
				t.Fatalf("%q does not find %q:\n%s", tc.query, tc.want, view)
			}
			w.d.Key("enter")
			w.d.Settle()
			after := w.view()
			if strings.Contains(after, "> "+tc.query) || !strings.Contains(strings.Split(after, "\n")[0], tc.want) {
				t.Fatalf("enter did not open %q (header line %q):\n%s", tc.want, strings.Split(after, "\n")[0], after)
			}
			w.d.Key("ctrl+o")
			w.d.Settle()
			if strings.Contains(strings.Split(w.view(), "\n")[0], tc.want) {
				t.Fatalf("back did not return home:\n%s", w.view())
			}
		})
	}
}

var _ = fmt.Sprint
var _ = errors.New
var _ = http.StatusOK
var _ = config.PinScope{}
var _ = style.Glyphs
var _ = termenv.Ascii
var _ tea.Msg
