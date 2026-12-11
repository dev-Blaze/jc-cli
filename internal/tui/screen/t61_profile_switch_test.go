package screen

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

type t61World struct {
	d       *uxDriver
	app     *tui.App
	blocked string
}

func t61Options() []ProfileOption {
	return []ProfileOption{
		{Name: "prod", OrgID: "org-a", Auth: "api_key", HasCredential: true, Current: true},
		{Name: "staging", Role: "read_only", Auth: "api_key", HasCredential: true},
		{Name: "nokey", HasCredential: false},
		{Name: "evil\x1b[31mname", Auth: "service_account", HasCredential: true},
	}
}

func newT61World(t *testing.T, w, h int) *t61World {
	t.Helper()
	e := newUXEnv(t)
	uxRoutes(e)
	e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"_id":"org-a","displayName":"Org A"}]}`))
	sess := t59Session(e, "org-a", "")
	app := tui.NewApp(NewHomeScreen(tui.BuildRegistry()), sess)
	world := &t61World{app: app}
	_, ok := InstallProfileSwitch(app, func() ProfileSwitchView {
		return ProfileSwitchView{Options: t61Options(), Region: "us (default)", Blocked: func() string { return world.blocked }}
	})
	if !ok {
		t.Fatal("not installed")
	}
	world.d = &uxDriver{t: t, env: e, app: app}
	world.d.add(app.Init())
	world.d.Resize(w, h)
	world.d.Settle()
	return world
}

func TestT61SwitcherPreviewCancelAndCommit(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 30}, {200, 50}} {
		w := newT61World(t, size[0], size[1])
		if !strings.Contains(w.d.View(), "P:profile") {
			t.Fatalf("%v: P must be advertised in browse mode:\n%s", size, w.d.View())
		}
		w.d.Key("P")
		w.d.Settle()
		v := w.d.View()
		for _, want := range []string{"Switch profile", "this session only", "prod", "(in use)", "Org      org-a", "Role     read-write", "Region   us (default)", "enter"} {
			if want == "enter" {
				continue // enter is disabled on the profile in use
			}
			if !strings.Contains(v, want) {
				t.Fatalf("%v: missing %q:\n%s", size, want, v)
			}
		}
		if strings.Contains(v, "enter:switch") {
			t.Fatalf("%v: enter advertised on the profile in use:\n%s", size, v)
		}
		if f := w.d.Frame(); f.Widest > size[0] || f.Lines > size[1] {
			t.Fatalf("%v: overlay overflows %dx%d:\n%s", size, f.Widest, f.Lines, v)
		}
		// Moving previews the next profile; nothing commits.
		w.d.Key("down")
		v = w.d.View()
		if !strings.Contains(v, "Role     read-only") || !strings.Contains(v, "enter:switch") {
			t.Fatalf("%v: preview of staging:\n%s", size, v)
		}
		// Esc cancels: the overlay is gone, no switch was requested, nothing quit.
		w.d.Key("esc")
		w.d.Settle()
		if _, ok := w.app.SwitchRequest(); ok || w.d.Quit() || w.app.OverlayOpen() {
			t.Fatalf("%v: cancel committed or left the overlay open", size)
		}
	}
}

func TestT61SwitcherEnterAsksShellToSwitch(t *testing.T) {
	w := newT61World(t, 100, 30)
	quiesced := ""
	w.app.SetSwitchHooks(nil, func(p string) error { quiesced = p; return nil })
	w.d.Key("P")
	w.d.Settle()
	w.d.Key("down", "enter")
	w.d.Settle()
	if got, ok := w.app.SwitchRequest(); !ok || got != "staging" || quiesced != "staging" || !w.d.Quit() {
		t.Fatalf("request=%q quiesced=%q quit=%v", got, quiesced, w.d.Quit())
	}
}

func TestT61SwitcherDisabledStates(t *testing.T) {
	w := newT61World(t, 100, 30)
	// No credential: enter is not offered and explains why.
	w.d.Key("P")
	w.d.Settle()
	w.d.Key("down", "down")
	v := w.d.View()
	if strings.Contains(v, "enter:switch") || !strings.Contains(v, "no credential is configured for nokey") {
		t.Fatalf("no-credential state:\n%s", v)
	}
	w.d.Key("enter")
	w.d.Settle()
	if _, ok := w.app.SwitchRequest(); ok {
		t.Fatal("enter switched to a profile without a credential")
	}
	// Control bytes in a profile name never reach the terminal.
	w.d.Key("down")
	if strings.Contains(w.app.View(), "\x1b[31m") {
		t.Fatal("profile name not sanitized")
	}
	// An override disables every row and says why.
	w.d.Key("esc")
	w.d.Settle()
	w.blocked = "the profile is pinned by --org. Relaunch without it to switch profiles"
	w.d.Key("P")
	w.d.Settle()
	w.d.Key("down")
	v = w.d.View()
	if !strings.Contains(v, "Switching is disabled: the profile is pinned by --org") || strings.Contains(v, "enter:switch") {
		t.Fatalf("blocked state:\n%s", v)
	}
	w.d.Key("enter")
	w.d.Settle()
	if _, ok := w.app.SwitchRequest(); ok || w.d.Quit() {
		t.Fatal("enter switched while blocked")
	}
}

func TestT61SwitchKeyIsLiteralInTextAndAbsentWithoutProvider(t *testing.T) {
	w := newT61World(t, 100, 30)
	// "/" opens Home's filter; P is then text, not the switcher.
	w.d.Key("/")
	w.d.Key("P")
	w.d.Settle()
	if w.app.OverlayOpen() || !strings.Contains(w.d.View(), "/ > P") {
		t.Fatalf("P opened the switcher while typing:\n%s", w.d.View())
	}
	// Nothing is installed (and nothing advertised) when no provider exists.
	e := newUXEnv(t)
	app := tui.NewApp(NewHomeScreen(tui.BuildRegistry()), t59Session(e, "org-a", ""))
	if _, ok := InstallProfileSwitch(app, nil); ok {
		t.Fatal("installed without a provider")
	}
	d := &uxDriver{t: t, env: e, app: app}
	d.Resize(100, 30)
	if strings.Contains(d.View(), "P:profile") {
		t.Fatal("hint advertised without a handler")
	}
}

func TestT61PaletteListsSwitcherOnlyWhenInstalled(t *testing.T) {
	w := newT61World(t, 100, 30)
	action, ok := InstallProfileSwitch(w.app, func() ProfileSwitchView { return ProfileSwitchView{Options: t61Options()} })
	if !ok || action.Label != "Switch profile" || action.Run == nil {
		t.Fatalf("action = %+v", action)
	}
	msg := action.Run()()
	if open, ok := msg.(tui.OpenOverlayMsg); !ok {
		t.Fatalf("palette action returned %T", msg)
	} else if _, ok := open.Overlay.(*ProfileSwitchOverlay); !ok {
		t.Fatalf("overlay %T", open.Overlay)
	}
}

// GateClients routes screen factories through the session's gate without nesting.
func TestT61GateClientsWrapsOnceAndRestores(t *testing.T) {
	built := 0
	orig := newV2ClientForDirectories
	newV2ClientForDirectories = func() (*api.V2Client, error) {
		built++
		return &api.V2Client{Client: &api.Client{HTTP: &http.Client{}}}, nil
	}
	v2Slots[4].orig = newV2ClientForDirectories // directories slot: the test double is the "startup" factory
	t.Cleanup(func() { newV2ClientForDirectories = orig; v2Slots[4].orig = orig })

	g := session.NewGate()
	restore := GateClients(g)
	if _, err := newV2ClientForDirectories(); err != nil || built != 1 {
		t.Fatalf("gated factory: err=%v built=%d", err, built)
	}
	restore2 := GateClients(session.NewGate()) // a second session replaces, not nests
	if _, err := newV2ClientForDirectories(); err != nil || built != 2 {
		t.Fatalf("second session: err=%v built=%d", err, built)
	}
	if err := g.Pause(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := newV2ClientForDirectories(); err != nil {
		t.Fatalf("the first session's pause must not stop the second: %v", err)
	}
	restore2()
	restore()
	if _, err := newV2ClientForDirectories(); err != nil {
		t.Fatal(err)
	}
}
