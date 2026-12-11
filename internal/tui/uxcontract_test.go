package tui_test

// T-6.3 binding and reachability audit, shell half.
//
// Three things live here: (1) the shell's key contract, driven through the real
// tui.App with small fake screens so every input mode (browse, text, confirm,
// busy, dirty, overlay, help) is exercised without a tenant; (2) the contract
// key table itself (no key dispatches two actions in one context, old keys are
// only teachers); and (3) source audits that return a precise fix list for
// owners: hand-written key hints, raw colours outside style, unguarded tenant
// write dispatches and legacy help providers.
//
// Everything is in memory: no network, keychain, editor, clipboard, real HOME.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// ---------------------------------------------------------------------------
// Fake screens
// ---------------------------------------------------------------------------

// uxcScreen is a screen whose input mode is set by flags, advertising one
// binding ("g": go) that records its calls.
type uxcScreen struct {
	name                       string
	text, confirm, busy, dirty bool
	safeToLeave                bool
	calls                      int
	typed                      string
}

func (*uxcScreen) Init() tea.Cmd { return nil }
func (s *uxcScreen) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := m.(tea.KeyMsg); ok && s.text && k.Type == tea.KeyRunes {
		s.typed += string(k.Runes)
	}
	return s, nil
}
func (s *uxcScreen) View() string          { return "screen " + s.name + " typed=" + s.typed }
func (s *uxcScreen) Title() string         { return s.name }
func (s *uxcScreen) TextInputActive() bool { return s.text }
func (s *uxcScreen) Confirming() bool      { return s.confirm }
func (s *uxcScreen) Busy() bool            { return s.busy }
func (s *uxcScreen) Dirty() bool           { return s.dirty }
func (s *uxcScreen) SafeToLeave() bool     { return s.safeToLeave }
func (s *uxcScreen) Bindings() []binding.Binding {
	return []binding.Binding{{
		Key:     key.NewBinding(key.WithKeys("g"), key.WithHelp("g", "go")),
		Handler: func() tea.Cmd { s.calls++; return nil }, Group: "Actions", Priority: 50,
	}}
}

// uxcHome is a quiet root.
type uxcHome struct{}

func (uxcHome) Init() tea.Cmd                         { return nil }
func (h uxcHome) Update(tea.Msg) (tea.Model, tea.Cmd) { return h, nil }
func (uxcHome) View() string                          { return "home" }
func (uxcHome) Title() string                         { return "Home" }
func (uxcHome) Bindings() []binding.Binding           { return nil }

// uxcOverlay is a modal with one binding.
type uxcOverlay struct{ keys int }

func (*uxcOverlay) Init() tea.Cmd { return nil }
func (o *uxcOverlay) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := m.(tea.KeyMsg); ok {
		o.keys++
	}
	return o, nil
}
func (*uxcOverlay) View() string { return "overlay" }
func (o *uxcOverlay) Bindings() []binding.Binding {
	return []binding.Binding{{Key: key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "overlay-act")), Handler: func() tea.Cmd { return nil }, Group: "Overlay"}}
}

// uxcShell is a real App with the globals `jc tui` installs: palette-like
// overlay (":") and F2, both only in browse mode.
type uxcShell struct {
	t     *testing.T
	app   *tui.App
	top   *uxcScreen
	depth int
	quit  bool
	w, h  int
}

func uxcNewShell(t *testing.T, top *uxcScreen, depth int) *uxcShell {
	t.Helper()
	var root tui.Screen = uxcHome{}
	if depth == 1 && top != nil {
		root = top
	}
	app := tui.NewApp(root)
	app.InstallGlobal(binding.Binding{Key: key.NewBinding(key.WithKeys(":", "ctrl+k"), key.WithHelp(":", "palette")), Group: "Global", Priority: 25, Enabled: app.BrowseMode,
		Handler: func() tea.Cmd { return func() tea.Msg { return tui.OpenOverlayMsg{Overlay: &uxcOverlay{}} } }})
	app.InstallGlobal(binding.Binding{Key: tui.ContractKeyMap.Dashboard, Group: "Global", Priority: 12, Enabled: app.BrowseMode,
		Handler: func() tea.Cmd {
			return func() tea.Msg { return tui.PushScreenMsg{Screen: &uxcScreen{name: "Dashboard"}} }
		}})
	s := &uxcShell{t: t, app: app, top: top, w: 100, h: 30}
	s.send(tea.WindowSizeMsg{Width: s.w, Height: s.h})
	for i := 2; i < depth; i++ {
		s.send(tui.PushScreenMsg{Screen: &uxcScreen{name: fmt.Sprintf("Mid%d", i)}})
	}
	if top != nil && depth > 1 {
		s.send(tui.PushScreenMsg{Screen: top})
	}
	return s
}

// send delivers msg and runs its command chain synchronously: batches and
// sequences are expanded; timers (tea.Tick) are not waited for.
func (s *uxcShell) send(msg tea.Msg) {
	_, cmd := s.app.Update(msg)
	s.run(cmd, 0)
}

func (s *uxcShell) run(cmd tea.Cmd, depth int) {
	if cmd == nil || depth > 8 {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-timeAfter():
		return // a timer (flash clear, spinner): not data
	}
	if msg == nil {
		return
	}
	if _, ok := msg.(tea.QuitMsg); ok {
		s.quit = true
		return
	}
	if inner, _, ok := tui.UnwrapMsg(msg); ok {
		msg = inner
	}
	if rel, ok := tui.ReleaseGroupMsg(msg); ok {
		msg = rel
	}
	if kids := uxcChildren(msg); kids != nil {
		for _, k := range kids {
			s.run(k, depth+1)
		}
		return
	}
	if _, ok := msg.(tea.QuitMsg); ok {
		s.quit = true
		return
	}
	_, next := s.app.Update(msg)
	s.run(next, depth+1)
}

func (s *uxcShell) key(names ...string) {
	for _, n := range names {
		s.send(uxcKey(n))
	}
}

// topTitle is the current screen's title, "" once the app has quit and disposed.
func (s *uxcShell) topTitle() string {
	if c := s.app.Current(); c != nil {
		return c.Title()
	}
	return ""
}

func (s *uxcShell) view() string { return ansi.Strip(s.app.View()) }

func (s *uxcShell) footer() string {
	lines := strings.Split(s.view(), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" && strings.Trim(t, "─-") == "" {
			return strings.Join(lines[i+1:], " ")
		}
	}
	return ""
}

func uxcKey(n string) tea.KeyMsg {
	switch n {
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "f1":
		return tea.KeyMsg{Type: tea.KeyF1}
	case "f2":
		return tea.KeyMsg{Type: tea.KeyF2}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "ctrl+o":
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	case "ctrl+k":
		return tea.KeyMsg{Type: tea.KeyCtrlK}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(n)}
}

// ---------------------------------------------------------------------------
// Input-mode matrix
// ---------------------------------------------------------------------------

// helpRows returns the key/description rows of the F1 modal at a tall size.
func (s *uxcShell) helpRows() string {
	s.send(tea.WindowSizeMsg{Width: 120, Height: 60})
	s.key("f1")
	v := s.view()
	s.key("esc")
	s.send(tea.WindowSizeMsg{Width: s.w, Height: s.h})
	return v
}

// The shell enables each global only where it works, and the footer and the F1
// modal show exactly the enabled ones. For every mode the keys are pressed.
func TestUXContractShellModes(t *testing.T) {
	type mode struct {
		name   string
		depth  int
		screen func() *uxcScreen
		// want: globals that must be enabled (advertised and working); the rest
		// of q, ctrl+o, H, :, f2 must be absent and inert.
		want []string
	}
	all := func(extra ...string) []string { return extra }
	modes := []mode{
		{"browse at the root", 1, func() *uxcScreen { return &uxcScreen{name: "Root"} }, all("q", ":", "f2")},
		{"browse, nested", 2, func() *uxcScreen { return &uxcScreen{name: "Nested"} }, all("q", ":", "f2", "ctrl+o", "H")},
		{"text input", 2, func() *uxcScreen { return &uxcScreen{name: "Typing", text: true} }, nil},
		{"confirm prompt", 2, func() *uxcScreen { return &uxcScreen{name: "Confirm", confirm: true} }, nil},
	}
	glob := map[string]string{"q": "quit", ":": "palette", "f2": "dashboard", "ctrl+o": "back", "H": "home"}
	for _, m := range modes {
		m := m
		t.Run(m.name, func(t *testing.T) {
			s := uxcNewShell(t, m.screen(), m.depth)
			foot := s.footer()
			help := s.helpRows()
			if !strings.Contains(foot, "F1:help") {
				t.Errorf("footer lacks the F1 help hint: %q", foot)
			}
			on := map[string]bool{}
			for _, k := range m.want {
				on[k] = true
			}
			for k, desc := range glob {
				hint := k + ":" + desc
				if k == "f2" {
					hint = "f2:" + desc
				}
				inFoot := strings.Contains(foot, hint)
				inHelp := regexpFor(k, desc).MatchString(help)
				if on[k] && !inHelp {
					t.Errorf("%s is enabled but missing from the F1 modal:\n%s", k, help)
				}
				if !on[k] && (inFoot || inHelp) {
					t.Errorf("%s is disabled in this mode but shown (footer=%v help=%v): %q", k, inFoot, inHelp, foot)
				}
			}
			// F1 works in every mode; the help view is closable and restores the screen.
			before := s.view()
			s.key("f1")
			if !strings.Contains(s.view(), "Keyboard Shortcuts") {
				t.Errorf("F1 did not open help in %s", m.name)
			}
			s.key("esc")
			if got := s.view(); got != before {
				t.Errorf("closing help did not restore the screen:\n%s\n--- vs ---\n%s", before, got)
			}
			// Press every global: enabled ones act, disabled ones are inert.
			for k := range glob {
				sh := uxcNewShell(t, m.screen(), m.depth)
				startDepth := sh.topTitle()
				sh.key(k)
				switch {
				case on[k] && k == "q":
					if !sh.quit {
						t.Errorf("q did not quit in %s", m.name)
					}
				case on[k] && k == ":":
					if !sh.app.OverlayOpen() {
						t.Errorf(": did not open the palette in %s", m.name)
					}
				case on[k] && k == "f2":
					if sh.topTitle() != "Dashboard" {
						t.Errorf("f2 did not open the dashboard in %s (top %s)", m.name, sh.topTitle())
					}
				case on[k]:
					if sh.topTitle() == startDepth {
						t.Errorf("%s did not leave %s", k, startDepth)
					}
				default:
					if sh.quit || sh.app.OverlayOpen() || sh.topTitle() != startDepth {
						t.Errorf("%s acted in %s where it is disabled (quit=%v overlay=%v top=%s)", k, m.name, sh.quit, sh.app.OverlayOpen(), sh.topTitle())
					}
				}
			}
			// ctrl+c is the hard quit in every mode.
			sh := uxcNewShell(t, m.screen(), m.depth)
			sh.key("ctrl+c")
			if !sh.quit {
				t.Errorf("ctrl+c did not quit in %s", m.name)
			}
		})
	}
}

func regexpFor(k, desc string) *regexp.Regexp {
	return regexp.MustCompile(regexp.QuoteMeta(k) + `\s{2}` + regexp.QuoteMeta(desc))
}

// While text is typed, `?` is a literal character, not help; F1 is.
func TestUXContractQuestionMarkIsLiteralWhileTyping(t *testing.T) {
	top := &uxcScreen{name: "Typing", text: true}
	s := uxcNewShell(t, top, 2)
	s.key("?", "q", ":")
	if strings.Contains(s.view(), "Keyboard Shortcuts") || s.quit || s.app.OverlayOpen() || top.typed != "?q:" {
		t.Fatalf("typed=%q quit=%v overlay=%v:\n%s", top.typed, s.quit, s.app.OverlayOpen(), s.view())
	}
}

// An open overlay owns the keyboard: only its bindings are in the footer, no
// screen key reaches the screen beneath, F1 is not offered, ctrl+c still quits.
func TestUXContractOverlayOwnsKeyboard(t *testing.T) {
	top := &uxcScreen{name: "Under"}
	s := uxcNewShell(t, top, 2)
	s.key(":")
	if !s.app.OverlayOpen() {
		t.Fatal("palette stand-in did not open")
	}
	foot := s.footer()
	if !strings.Contains(foot, "o:overlay-act") || strings.Contains(foot, "g:go") || strings.Contains(foot, "q:quit") || strings.Contains(foot, "F1:help") {
		t.Errorf("overlay footer must show only its own keys: %q", foot)
	}
	s.key("g", "q", "H", "ctrl+o", "f2")
	if top.calls != 0 || s.quit || s.topTitle() != "Under" {
		t.Errorf("keys leaked past the overlay: calls=%d quit=%v top=%s", top.calls, s.quit, s.topTitle())
	}
	s.key("ctrl+c")
	if !s.quit {
		t.Error("ctrl+c did not quit over an overlay")
	}
}

// A write in flight (Busy, not safe to leave) refuses q, ctrl+o and H with an
// explanation, and ctrl+c still quits. A read in flight does not trap the user.
func TestUXContractBusyRefusesLeaving(t *testing.T) {
	for _, k := range []string{"q", "ctrl+o", "H"} {
		top := &uxcScreen{name: "Writing", busy: true}
		s := uxcNewShell(t, top, 2)
		s.key(k)
		if s.quit || s.topTitle() != "Writing" {
			t.Errorf("%s left a screen with a write in flight (quit=%v top=%s)", k, s.quit, s.topTitle())
		}
		if !strings.Contains(s.view(), "Write in progress") && !strings.Contains(s.view(), "Finish work") {
			t.Errorf("%s was refused silently:\n%s", k, s.view())
		}
		s.key("ctrl+c")
		if !s.quit {
			t.Error("ctrl+c must quit even with a write in flight")
		}
	}
	read := &uxcScreen{name: "Reading", busy: true, safeToLeave: true}
	s := uxcNewShell(t, read, 2)
	s.key("ctrl+o")
	if s.topTitle() == "Reading" {
		t.Error("a read in flight trapped the user: ctrl+o refused")
	}
}

// A dirty draft vetoes ctrl+o and H. N2 (R5): it must veto q as well; today q
// quits and drops the draft silently. This test is the T-4.4 brief's "quit/back"
// leave veto and fails until the shell is fixed (owner: T-6.1, t31_bindings.go).
func TestUXContractDirtyDraftVetoesEveryLeave(t *testing.T) {
	for _, k := range []string{"ctrl+o", "H", "q"} {
		k := k
		t.Run(k, func(t *testing.T) {
			top := &uxcScreen{name: "Draft", dirty: true}
			s := uxcNewShell(t, top, 2)
			s.key(k)
			if s.quit || s.topTitle() != "Draft" {
				t.Errorf("%s left a screen holding an unsaved draft (quit=%v top=%s)", k, s.quit, s.topTitle())
			}
		})
	}
}

// Disabled screen bindings are not advertised and do not dispatch.
func TestUXContractDisabledBindingIsInert(t *testing.T) {
	calls := 0
	disabled := binding.Binding{Key: key.NewBinding(key.WithKeys("z"), key.WithHelp("z", "zap")), Enabled: func() bool { return false }, Handler: func() tea.Cmd { calls++; return nil }}
	noHandler := binding.Binding{Key: key.NewBinding(key.WithKeys("w"), key.WithHelp("w", "warp"))}
	if disabled.Active() || noHandler.Active() {
		t.Fatal("a disabled binding or one without a handler reported active")
	}
	m := tui.BindingMap{disabled, noHandler}
	if len(m.ShortHelp()) != 0 || len(m.FullHelp()) != 0 {
		t.Error("help lists a binding that cannot dispatch")
	}
	if _, ok := m.Dispatch(uxcKey("z")); ok || calls != 0 {
		t.Error("a disabled binding dispatched")
	}
}

// ---------------------------------------------------------------------------
// Contract key table
// ---------------------------------------------------------------------------

// Keys in ContractKeyMap are unique per action; the only shared keys are the
// documented context pairs (D: delete vs remove link, y: copy ID vs copy JSON).
func TestUXContractKeyTable(t *testing.T) {
	k := tui.ContractKeyMap
	shared := map[string][]string{}
	for name, b := range map[string]key.Binding{
		"Back": k.Back, "Home": k.Home, "Help": k.Help, "Dashboard": k.Dashboard, "Delete": k.Delete, "RemoveLink": k.RemoveLink,
		"Edit": k.Edit, "Export": k.Export, "CopyID": k.CopyID, "CopyEvent": k.CopyEvent, "CopyCLI": k.CopyCLI, "Settings": k.Settings,
		"Left": k.Left, "Right": k.Right, "EventExplain": k.EventExplain,
	} {
		for _, kk := range b.Keys() {
			shared[kk] = append(shared[kk], name)
		}
	}
	allowed := map[string]string{"D": "Delete|RemoveLink", "y": "CopyEvent|CopyID"}
	for kk, names := range shared {
		if len(names) < 2 {
			continue
		}
		sort.Strings(names)
		if allowed[kk] != strings.Join(names, "|") {
			t.Errorf("key %q is bound to %v in the contract: one key, one action per context", kk, names)
		}
	}
	// The migration table: the old key of every alias is never itself a contract key,
	// a teach-only alias never invokes an action, and the contract keys are the documented ones.
	for _, a := range tui.KeyMigrationAliases {
		if _, taken := shared[a.From]; taken && a.From != "d" {
			t.Errorf("alias %q -> %q collides with a contract key", a.From, a.To)
		}
		if a.TeachOnly && a.From != "d" {
			t.Errorf("only the old delete key is teach-only, got %+v", a)
		}
		if !a.TeachOnly && a.From == "d" && a.Context != "home" {
			t.Errorf("d may execute only as the Home dashboard alias, got %+v", a)
		}
	}
	for want, b := range map[string]key.Binding{"ctrl+e": k.Export, "D": k.Delete, "e": k.Edit, "y": k.CopyID, "Y": k.CopyCLI, "f2": k.Dashboard, ",": k.Settings, "x": k.EventExplain, "ctrl+o": k.Back, "H": k.Home} {
		if len(b.Keys()) == 0 || b.Keys()[0] != want {
			t.Errorf("contract drifted: want %q, binding has %v", want, b.Keys())
		}
	}
}

// ---------------------------------------------------------------------------
// Source audits
// ---------------------------------------------------------------------------

type uxcSrc struct {
	path string
	file *ast.File
	fset *token.FileSet
	src  string
}

// uxcSources parses every production Go file under internal/tui (tests excluded).
func uxcSources(t *testing.T) []uxcSrc {
	t.Helper()
	var out []uxcSrc
	err := filepath.Walk(".", func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		b, _ := os.ReadFile(p)
		out = append(out, uxcSrc{p, f, fset, string(b)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 100 {
		t.Fatalf("parsed only %d production files; the walk has gone blind", len(out))
	}
	return out
}

// stringLits returns every string literal not passed directly to a binding
// declaration (key.WithHelp / WithKeys / adv): those are the one source.
func (s uxcSrc) stringLits() (lits []string, lines []int) {
	skip := map[*ast.BasicLit]bool{}
	ast.Inspect(s.file, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch f := c.Fun.(type) {
		case *ast.SelectorExpr:
			name = f.Sel.Name
		case *ast.Ident:
			name = f.Name
		}
		if name == "WithHelp" || name == "WithKeys" || name == "adv" || name == "hid" {
			for _, a := range c.Args {
				ast.Inspect(a, func(m ast.Node) bool {
					if b, ok := m.(*ast.BasicLit); ok {
						skip[b] = true
					}
					return true
				})
			}
		}
		return true
	})
	ast.Inspect(s.file, func(n ast.Node) bool {
		if b, ok := n.(*ast.BasicLit); ok && b.Kind == token.STRING && !skip[b] {
			v := b.Value
			if len(v) >= 2 {
				v = v[1 : len(v)-1]
			}
			lits = append(lits, v)
			lines = append(lines, s.fset.Position(b.Pos()).Line)
		}
		return true
	})
	return
}

// No raw colour may live outside internal/tui/style: no hex literals, no
// lipgloss.Color/AdaptiveColor/CompleteColor construction, no raw SGR.
func TestUXContractNoRogueColors(t *testing.T) {
	hex := regexp.MustCompile(`#[0-9a-fA-F]{3}\b|#[0-9a-fA-F]{6,8}\b`)
	sgr := regexp.MustCompile(`\\x1b\[|\\033\[|\\u001b\[`)
	var bad []string
	for _, s := range uxcSources(t) {
		if strings.HasPrefix(s.path, "style"+string(filepath.Separator)) {
			continue
		}
		lits, lines := s.stringLits()
		for i, l := range lits {
			if hex.MatchString(l) {
				bad = append(bad, fmt.Sprintf("%s:%d: hex colour literal %q", s.path, lines[i], l))
			}
			if sgr.MatchString(l) && !strings.HasSuffix(s.path, "t59_overlay.go") {
				bad = append(bad, fmt.Sprintf("%s:%d: raw SGR escape %q", s.path, lines[i], l))
			}
		}
		ast.Inspect(s.file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "lipgloss" {
					switch sel.Sel.Name {
					case "Color", "AdaptiveColor", "CompleteColor", "CompleteAdaptiveColor":
						bad = append(bad, fmt.Sprintf("%s:%d: lipgloss.%s used outside style/", s.path, s.fset.Position(sel.Pos()).Line, sel.Sel.Name))
					}
				}
			}
			return true
		})
	}
	// t59_overlay.go resets SGR around the overlay frame so the cell under it cannot bleed; it is not a colour.
	for _, b := range bad {
		t.Error(b)
	}
}

// hintTexts are prompt texts that name keys inside a modal body. Each is allowed
// because the modal's real bindings are the same keys; the screen audit
// (BODY-HINT) proves that per rendered state, so a drift fails there.
var uxcHintAllowed = map[string]string{
	"component/confirm.go":   "confirm modal's decision line; the same keys are its bindings (y/n/esc/enter)",
	"component/helpmodal.go": "the help modal's own close/scroll line",
}

// Hand-written key hints: any string literal outside a binding declaration that
// reads like "esc: back", "Esc back", "esc close", "j/k scroll" or "enter: open"
// is a second copy of the key text and drifts from the handler. Allowed ones are
// listed with a reason; the rest are returned as a fix list for their owners.
func TestUXContractNoHandWrittenKeyHints(t *testing.T) {
	re := regexp.MustCompile(`(?i)\b(esc|escape|enter|tab|ctrl\+[a-z]|[jk]/[jk]|[hl]/[hl]|q)\b\s*[:=]?\s*(to\s+)?(back|go back|cancel|close|quit|exit|open|scroll|select|next|prev|home)\b`)
	var bad []string
	for _, s := range uxcSources(t) {
		rel := filepath.ToSlash(s.path)
		if _, ok := uxcHintAllowed[rel]; ok {
			continue
		}
		lits, lines := s.stringLits()
		for i, l := range lits {
			if re.MatchString(l) {
				bad = append(bad, fmt.Sprintf("%s:%d: hand-written key hint %q", rel, lines[i], l))
			}
		}
	}
	for _, b := range bad {
		t.Error(b)
	}
}

// HelpKeys is the one remaining legacy projection; it must be derived from
// Bindings (never typed by hand), and StandardKeys must have no implementer.
func TestUXContractLegacyHelpProvidersAreDerived(t *testing.T) {
	for _, s := range uxcSources(t) {
		rel := filepath.ToSlash(s.path)
		for _, d := range s.file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil {
				continue
			}
			switch fd.Name.Name {
			case "StandardKeys":
				t.Errorf("%s: %s implements StandardKeysProvider; its footer must come from Bindings", rel, s.fset.Position(fd.Pos()))
			case "HelpKeys":
				body := s.src[s.fset.Position(fd.Body.Pos()).Offset:s.fset.Position(fd.Body.End()).Offset]
				if !regexp.MustCompile(`^\{\s*return hints\([a-z]+\.Bindings\(\)\)\s*\}$`).MatchString(strings.TrimSpace(body)) && !strings.HasSuffix(rel, "nav.go") {
					t.Errorf("%s: HelpKeys is hand-written (%s); derive it with hints(x.Bindings())", rel, strings.TrimSpace(body))
				}
			}
		}
	}
}

// uxcWriteMethods are the method names that write to a tenant when called on an
// API client. Reads (Get, List) are not here.
var uxcWriteMethods = map[string]bool{"Create": true, "Update": true, "Delete": true, "Post": true, "Put": true, "Patch": true}

// Evidence that a function holds an authorization: it checks or consumes a
// session action, or carries one as a parameter (a reviewed plan's action).
var uxcGuardEvidence = regexp.MustCompile(`\.Check\(|\.Consume\(|\.Authorize\(|writeGuard\(|mutationGuard\(|session\.Action|\*session\.Authorization|\bguards\b`)

// Every call that writes through an API client in the TUI sits in a function
// that shows guard evidence, and every fetcher mutation helper is called with
// its guard argument. New sinks are listed here only after review; the matrix of
// runtime scenarios is TestWriteGuardMatrix in screen/.
func TestUXContractEveryWriteSinkIsGuarded(t *testing.T) {
	// internal/tui/actions/wire.go adapts a previewed request to a client; the
	// only caller is Registry.perform, which refuses an action that is not the
	// previewed plan, after Registry.run consumed the authorization.
	adapter := map[string]string{"actions/wire.go": "request adapter; guarded in registry.go run/perform (checked below)"}
	sinks := 0
	var unguarded []string
	// Variadic guard position of each fetcher mutation helper.
	guardPos := map[string]int{}
	for _, s := range uxcSources(t) {
		if filepath.ToSlash(s.path) != "fetch/mutation.go" {
			continue
		}
		for _, d := range s.file.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && fd.Type.Params != nil {
				n := 0
				for _, p := range fd.Type.Params.List {
					if _, v := p.Type.(*ast.Ellipsis); v {
						guardPos[fd.Name.Name] = n
					}
					n += max(1, len(p.Names))
				}
			}
		}
	}
	if len(guardPos) < 6 {
		t.Fatalf("found %d fetcher mutation helpers with a guard parameter, want at least 6: %v", len(guardPos), guardPos)
	}
	for _, s := range uxcSources(t) {
		rel := filepath.ToSlash(s.path)
		if strings.HasPrefix(rel, "style/") || strings.HasPrefix(rel, "component/") {
			continue
		}
		if _, ok := adapter[rel]; ok {
			continue
		}
		n, bad := uxcWriteSinks(s, guardPos)
		sinks += n
		unguarded = append(unguarded, bad...)
	}
	if sinks < 12 {
		t.Fatalf("found only %d write sinks; the scan has gone blind", sinks)
	}
	t.Logf("%d write sinks scanned", sinks)
	for _, u := range unguarded {
		t.Error(u)
	}
	// The adapter is reached only through the registry's authorized path.
	for _, s := range uxcSources(t) {
		if filepath.ToSlash(s.path) != "actions/registry.go" {
			continue
		}
		for _, d := range s.file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			text := s.src[s.fset.Position(fd.Pos()).Offset:s.fset.Position(fd.End()).Offset]
			if strings.Contains(text, "clients.Do(") && fd.Name.Name != "perform" {
				t.Errorf("registry.go: %s calls clients.Do outside perform", fd.Name.Name)
			}
			if fd.Name.Name == "run" && !strings.Contains(text, "Consume") && !strings.Contains(text, "perform(") {
				t.Errorf("registry.go: run no longer consumes an authorization before perform")
			}
		}
	}
}

var _ = component.Warn

func timeAfter() <-chan time.Time { return time.After(60 * time.Millisecond) }

// uxcChildren expands tea.BatchMsg and tea.sequenceMsg (both []tea.Cmd).
func uxcChildren(m tea.Msg) []tea.Cmd {
	v := reflect.ValueOf(m)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeOf((tea.Cmd)(nil)) {
		return nil
	}
	kids := make([]tea.Cmd, 0, v.Len())
	for i := 0; i < v.Len(); i++ {
		if c, ok := v.Index(i).Interface().(tea.Cmd); ok && c != nil {
			kids = append(kids, c)
		}
	}
	return kids
}

// uxcWriteSinks counts the tenant-write call sites in one file and returns those
// whose enclosing function shows no authorization evidence.
func uxcWriteSinks(s uxcSrc, guardPos map[string]int) (sinks int, unguarded []string) {
	rel := filepath.ToSlash(s.path)
	for _, d := range s.file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		text := s.src[s.fset.Position(fd.Pos()).Offset:s.fset.Position(fd.End()).Offset]
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			where := fmt.Sprintf("%s:%d in %s", rel, s.fset.Position(c.Pos()).Line, fd.Name.Name)
			if p, helper := guardPos[sel.Sel.Name]; helper && rel != "fetch/mutation.go" {
				sinks++
				if len(c.Args) <= p {
					unguarded = append(unguarded, where+": "+sel.Sel.Name+" called without its guard argument")
				}
				return true
			}
			isClientWrite := uxcWriteMethods[sel.Sel.Name] && len(c.Args) >= 2 && rel != "fetch/mutation.go"
			isActionRun := sel.Sel.Name == "Run" && len(c.Args) == 2 && rel != "actions/registry.go"
			if !isClientWrite && !isActionRun {
				return true
			}
			sinks++
			if !uxcGuardEvidence.MatchString(text) {
				unguarded = append(unguarded, where+": "+sel.Sel.Name+" writes with no authorization evidence in the function")
			}
			return true
		})
	}
	return sinks, unguarded
}

func uxcParse(t *testing.T, name, src string) uxcSrc {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	return uxcSrc{name, f, fset, src}
}

// The scanners must see a planted defect: an unguarded client write, a call to a
// fetcher mutation helper without its guard, a hand-written hint and a raw hex.
func TestUXContractScannersCatchPlantedDefects(t *testing.T) {
	bad := uxcParse(t, "screen/planted.go", `package screen
func nuke(c client) { c.Delete(ctx, "/users/1") }
func nukeV1(f fetcher) { f.DeleteV1("users", "/systemusers", "1", 7) }
`)
	if n, u := uxcWriteSinks(bad, map[string]int{"DeleteV1": 4}); n != 2 || len(u) != 2 {
		t.Errorf("planted unguarded sinks: sinks=%d unguarded=%v, want 2 and 2", n, u)
	}
	good := uxcParse(t, "screen/planted_ok.go", `package screen
func ok(c client, s sess, a session.Action) { s.Check(a); c.Delete(ctx, "/users/1") }
func okV1(f fetcher, g func() error) { f.DeleteV1("users", "/systemusers", "1", 7, g) }
`)
	if n, u := uxcWriteSinks(good, map[string]int{"DeleteV1": 4}); n != 2 || len(u) != 0 {
		t.Errorf("guarded sinks flagged: sinks=%d unguarded=%v", n, u)
	}
	hint := uxcParse(t, "screen/planted_hint.go", "package screen\nvar a = \"esc: back\"\nvar b = key.WithHelp(\"esc\", \"back\")\nvar c = \"#ff00aa\"\n")
	lits, _ := hint.stringLits()
	if len(lits) != 2 {
		t.Errorf("binding declarations must be skipped, other literals kept: %v", lits)
	}
}
