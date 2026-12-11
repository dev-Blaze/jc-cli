package screen

// T-6.3 binding and reachability audit, screen half.
//
// This file owns the audit ENGINE. For every fixture case (one mode of one
// concrete screen, mounted under the same shell `jc tui` assembles) it
//
//   - compares what the footer and the F1 modal advertise with the enabled
//     handlers (and checks that disabled bindings are not shown),
//   - presses every advertised key on a freshly built case and asserts the
//     INTENDED reaction (navigation, state change or recorded action), not
//     merely that some map has the key,
//   - proves that an unadvertised key does not grow a phantom action, that the
//     old destructive key only teaches, and that no tenant write happens
//     without an armed confirmation,
//   - proves single-letter globals stay literal while text is typed.
//
// A mutation test then disables one handler at a time (wrapper keeps the key
// advertised but turns its handler into a no-op) and requires the engine to
// flag that exact key, in monochrome and in colour.
//
// Fixture cases live in uxbindings_cases_test.go-style tables below; the
// concrete-screen manifest and registry reachability are in uxreach_test.go.
// Everything runs on fakes: temp HOME/XDG, in-memory transport, faked
// clipboard/editor/bookmarks. Nothing reaches a tenant, keychain or editor.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

const uxbUser = "5f1b2c3d4e5f6a7b8c000001"

// uxbSession is a session like the one `jc tui` builds: deletes classed
// destructive, create/update mutating. role "" writes, "read_only" does not.
func uxbSession(role string) *session.Session {
	return session.New(session.Options{Profile: "ops", OrgID: "org-1", Role: role, Lookup: func(p string) (string, bool) {
		if strings.HasSuffix(p, " create") || strings.HasSuffix(p, " update") {
			return "mutating", true
		}
		return "destructive", true
	}})
}

// uxbRoutes is the shared tenant plus write routes, so an unintended write is
// seen as a logged "net DELETE" rather than only a 404.
func uxbRoutes(e *uxEnv) {
	uxRoutes(e)
	rows := uxUsers(3)
	e.Net.On("GET", "/api/systemusers/"+uxbUser, uxJSON(string(rows[0])))
	e.Net.On("DELETE", "/api/systemusers/"+uxbUser, uxJSON(`{}`))
	e.Net.On("PUT", "/api/systemusers/"+uxbUser, uxJSON(`{}`))
	e.Net.On("GET", "/api/v2/users/"+uxbUser+"/associations", uxArray(uxAssociations(3)))
	e.Net.On("GET", "/api/v2/users/"+uxbUser+"/memberof", uxArray(uxMemberOf(3)))
	_ = os.MkdirAll(e.Dir+"/Downloads", 0o755)
}

// uxbRig is one mounted case: the real App, its driver and the stack depth.
type uxbRig struct {
	e     *uxEnv
	d     *uxDriver
	app   *tui.App
	depth int
}

func (r *uxbRig) top() tui.Screen { return r.app.Current() }

// uxbMountOn assembles the shell like cmd/tui.go (Home root, palette, F2) and
// puts subject on it. atRoot makes subject the root screen itself.
func uxbMountOn(e *uxEnv, w, h int, sess *session.Session, subject tui.Screen, atRoot bool) *uxbRig {
	entries := tui.BuildRegistry()
	root := subject
	if !atRoot {
		root = NewHomeScreen(entries)
	}
	e.injectFetcher(root)
	app := tui.NewApp(root, sess)
	app.NewHelpScreen = func() tui.Screen { return NewHelpScreen() }
	InstallPalette(app, entries, sess, nil)
	app.InstallGlobal(binding.Binding{Key: tui.ContractKeyMap.Dashboard, Group: "Global", Priority: 12, Enabled: app.BrowseMode, Handler: func() tea.Cmd {
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewDashboardScreen()} }
	}})
	r := &uxbRig{e: e, app: app, depth: 1}
	app.ObserveNavigation(func(ev tui.NavEvent) {
		switch ev.Kind {
		case tui.NavPush:
			r.depth++
		case tui.NavPop:
			r.depth--
		}
	})
	r.d = &uxDriver{t: e.t, env: e, app: app}
	r.d.add(app.Init())
	r.d.Resize(w, h)
	r.d.Settle()
	if !atRoot {
		r.d.Send(tui.PushScreenMsg{Screen: subject})
		r.d.Settle()
	}
	return r
}

// ---------------------------------------------------------------------------
// Fixture cases
// ---------------------------------------------------------------------------

// uxbWrap lets the mutation test put a wrapper around the subject screen.
type uxbWrap func(tui.Screen) tui.Screen

// uxbCase is one mode of one concrete screen.
type uxbCase struct {
	Name   string
	Screen string // concrete type expected on top once built, e.g. "ListScreen"
	Role   string // "" writable, "read_only"
	// Confirm marks a case that is an armed confirmation: y/enter may write.
	Confirm bool
	// Local marks a read_only case whose edit/new keys are local file operations
	// (recipe files), which a read_only role may keep.
	Local bool
	// NoKeys is the reason a case legitimately advertises no screen key (a pager
	// whose only keys are the shell's).
	NoKeys string
	Build  func(e *uxEnv, w, h int, wrap uxbWrap) *uxbRig
}

// uxbOwn builds a case mounting mk's screen (after routes) and running setup.
func uxbOwn(name, typ, role string, atRoot bool, mk func(e *uxEnv) tui.Screen, setup func(d *uxDriver)) uxbCase {
	return uxbCase{Name: name, Screen: typ, Role: role, Build: func(e *uxEnv, w, h int, wrap uxbWrap) *uxbRig {
		s := mk(e)
		uxbRoutes(e)
		if wrap != nil {
			s = wrap(s)
		}
		r := uxbMountOn(e, w, h, uxbSession(role), s, atRoot)
		if setup != nil {
			setup(r.d)
		}
		return r
	}}
}

// uxbTypeName is the concrete screen type name, looking through the mutant.
func uxbTypeName(s tui.Screen) string {
	if m, ok := s.(*uxbMutant); ok {
		s = m.inner
	}
	if s == nil {
		return "<nil>"
	}
	return reflect.Indirect(reflect.ValueOf(s)).Type().Name()
}

// ---------------------------------------------------------------------------
// Mutant: keeps a key advertised but disables its handler
// ---------------------------------------------------------------------------

// uxbMutant forwards everything a Screen offers the shell to inner, except that
// the bindings for keys in off keep their help text and become no-ops. The
// no-op still consumes the key (the shell dispatches it), so the only thing
// left to notice the defect is the audit.
type uxbMutant struct {
	inner tui.Screen
	off   map[string]bool
}

func (m *uxbMutant) Init() tea.Cmd { return m.inner.Init() }
func (m *uxbMutant) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.inner.Update(msg)
	if s, ok := next.(tui.Screen); ok && s != m.inner {
		return s, cmd
	}
	return m, cmd
}
func (m *uxbMutant) View() string  { return m.inner.View() }
func (m *uxbMutant) Title() string { return m.inner.Title() }
func (m *uxbMutant) Bindings() []binding.Binding {
	p, ok := m.inner.(tui.BindingProvider)
	if !ok {
		return nil
	}
	bs := append([]binding.Binding(nil), p.Bindings()...)
	for i := range bs {
		for _, k := range bs[i].Key.Keys() {
			if m.off[k] && bs[i].Handler != nil {
				bs[i].Handler = func() tea.Cmd { return nil }
			}
		}
	}
	return bs
}
func (m *uxbMutant) SetFetcher(f *fetch.Fetcher) {
	if s, ok := m.inner.(interface{ SetFetcher(*fetch.Fetcher) }); ok {
		s.SetFetcher(f)
	}
}
func (m *uxbMutant) TextInputActive() bool {
	t, ok := m.inner.(tui.TextInputScreen)
	return ok && t.TextInputActive()
}
func (m *uxbMutant) Confirming() bool {
	c, ok := m.inner.(tui.ConfirmingScreen)
	return ok && c.Confirming()
}
func (m *uxbMutant) Busy() bool {
	b, ok := m.inner.(tui.BusyScreen)
	return ok && b.Busy()
}
func (m *uxbMutant) Dirty() bool {
	d, ok := m.inner.(tui.DirtyScreen)
	return ok && d.Dirty()
}
func (m *uxbMutant) SafeToLeave() bool {
	s, ok := m.inner.(tui.SafeToLeaveScreen)
	return ok && s.SafeToLeave()
}
func (m *uxbMutant) SetSession(s *session.Session) {
	if c, ok := m.inner.(session.Consumer); ok {
		c.SetSession(s)
	}
}
func (m *uxbMutant) Mount(sc tui.FrameScope) {
	if f, ok := m.inner.(interface{ Mount(tui.FrameScope) }); ok {
		f.Mount(sc)
	}
}
func (m *uxbMutant) Cover() tea.Cmd {
	if f, ok := m.inner.(interface{ Cover() tea.Cmd }); ok {
		return f.Cover()
	}
	return nil
}
func (m *uxbMutant) Reveal() tea.Cmd {
	if f, ok := m.inner.(interface{ Reveal() tea.Cmd }); ok {
		return f.Reveal()
	}
	return nil
}
func (m *uxbMutant) Dispose() {
	if f, ok := m.inner.(interface{ Dispose() }); ok {
		f.Dispose()
	}
}

// ---------------------------------------------------------------------------
// Snapshots and reaction classification
// ---------------------------------------------------------------------------

type uxbSnap struct {
	view, footer string
	depth        int
	top, title   string
	browse       bool
	overlay      bool
	quit         bool
	log          map[string]int
	clip         int
	dl           string
}

// uxbExports is a signature of the export directory (names and mtimes), so a
// file overwritten in the same second still counts as written.
func uxbExports() string {
	dir, err := exportDir()
	if err != nil {
		return "err"
	}
	files, _ := filepath.Glob(filepath.Join(dir, "jc-*"))
	var sig []string
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			sig = append(sig, fmt.Sprintf("%s@%d", filepath.Base(f), fi.ModTime().UnixNano()))
		}
	}
	sort.Strings(sig)
	return strings.Join(sig, ",")
}

func (r *uxbRig) snap() uxbSnap {
	v := r.d.View()
	s := uxbSnap{view: v, footer: uxFooter(v), depth: r.depth, top: uxbTypeName(r.top()), title: r.top().Title(),
		browse: r.app.BrowseMode(), overlay: r.app.OverlayOpen(), quit: r.d.Quit(), log: map[string]int{}, clip: len(r.e.Clipboard)}
	for _, l := range r.e.Log.Entries() {
		s.log[l]++
	}
	s.dl = uxbExports()
	return s
}

// added lists log entries that appeared since before.
func (s uxbSnap) added(before uxbSnap) []string {
	var out []string
	for l, n := range s.log {
		for i := before.log[l]; i < n; i++ {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

func uxbHasPrefix(add []string, prefixes ...string) bool {
	for _, a := range add {
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				return true
			}
		}
	}
	return false
}

// uxbWrites are tenant writes in a log delta. Reads that POST (Directory
// Insights, search) are not writes.
func uxbWrites(add []string) []string {
	var out []string
	for _, a := range add {
		f := strings.Fields(strings.TrimPrefix(strings.TrimPrefix(a, "net UNROUTED "), "net "))
		if !strings.HasPrefix(a, "net ") || len(f) < 2 {
			continue
		}
		switch f[0] {
		case "DELETE", "PUT", "PATCH":
			out = append(out, a)
		case "POST":
			if !strings.Contains(f[1], "/insights/") && !strings.Contains(f[1], "/search") {
				out = append(out, a)
			}
		}
	}
	return out
}

func uxbFlashes(add []string) string {
	var fl []string
	for _, a := range add {
		if strings.HasPrefix(a, "flash ") {
			fl = append(fl, a)
		}
	}
	return strings.ToLower(strings.Join(fl, " | "))
}

func (s uxbSnap) reacted(before uxbSnap, add []string) bool {
	return s.quit || s.depth != before.depth || s.top != before.top || s.title != before.title ||
		s.view != before.view || len(add) > 0 || s.clip != before.clip || s.dl != before.dl || s.overlay != before.overlay
}

// ---------------------------------------------------------------------------
// Findings
// ---------------------------------------------------------------------------

type uxbFinding struct{ Case, Key, Kind, Detail string }

func (f uxbFinding) String() string {
	return fmt.Sprintf("%s: key %q: %s: %s", f.Case, f.Key, f.Kind, f.Detail)
}

// uxbAdvertised is an active binding with help text: what the footer and F1
// promise.
func uxbAdvertised(s tui.Screen) []binding.Binding {
	p, ok := s.(tui.BindingProvider)
	if !ok {
		return nil
	}
	var out []binding.Binding
	for _, b := range p.Bindings() {
		h := b.Key.Help()
		if b.Active() && h.Key != "" && h.Desc != "" {
			out = append(out, b)
		}
	}
	return out
}

var uxbWriteWords = regexp.MustCompile(`\b(delete|edit|new|create|apply|add link|remove link|unbind|submit|author|draft|batch)\b`)

func uxbWriteVerb(desc string) bool { return uxbWriteWords.MatchString(desc) }

func uxbPickerBanned(desc string) bool {
	for _, v := range []string{"mark", "batch", "export", "new", "delete", "pin"} {
		if strings.Contains(desc, v) {
			return true
		}
	}
	return false
}

func uxbPressable(k string) bool {
	if _, ok := uxNamedKeys[k]; ok {
		return true
	}
	if strings.HasPrefix(k, "ctrl+") && len(k) == 6 {
		return true
	}
	return len([]rune(k)) == 1
}

// uxbPress presses k on a fresh rig built by c. mut disables k's handler.
func uxbPress(c uxbCase, e *uxEnv, w, h int, k string, mut bool) (r *uxbRig, before, after uxbSnap, add []string) {
	var wrap uxbWrap
	if mut {
		wrap = func(s tui.Screen) tui.Screen { return &uxbMutant{inner: s, off: map[string]bool{}} }
	}
	r = c.Build(e, w, h, wrap)
	if m, ok := r.top().(*uxbMutant); ok {
		m.off[k] = true
	}
	r.d.Settle() // setup keys leave completions and cursor blinks pending; they are not this key's doing
	before = r.snap()
	r.d.Key(k)
	r.d.Settle()
	after = r.snap()
	return r, before, after, after.added(before)
}

// uxbIntent checks that the reaction to an advertised key is the one its help
// text promises. It returns "" when the reaction is intended.
func uxbIntent(c uxbCase, k string, h key.Help, before, after uxbSnap, add []string, e *uxEnv) string {
	desc := strings.ToLower(h.Desc)
	has := func(s string) bool { return strings.Contains(desc, s) }
	flash := uxbFlashes(add)
	lastClip := ""
	if len(e.Clipboard) > 0 {
		lastClip = e.Clipboard[len(e.Clipboard)-1]
	}
	copied := func() bool { return after.clip == before.clip+1 }
	switch {
	case has("copy cli"):
		if !copied() || !strings.HasPrefix(lastClip, "jc ") {
			return fmt.Sprintf("copy CLI did not put a jc command on the clipboard (clip=%q flash=%s)", lastClip, flash)
		}
	case has("copy json") || has("json clipboard"):
		if !copied() || !json.Valid([]byte(lastClip)) {
			return fmt.Sprintf("copy JSON did not put valid JSON on the clipboard (clip=%.40q flash=%s)", lastClip, flash)
		}
	case has("copy id"):
		if !copied() || strings.TrimSpace(lastClip) == "" {
			return fmt.Sprintf("copy ID did not put an ID on the clipboard (clip=%q flash=%s)", lastClip, flash)
		}
	case has("json file") || has("csv file"):
		if after.dl == before.dl && !strings.Contains(flash, "fail") && !strings.Contains(flash, "could not") {
			return "export to file wrote no file under Downloads and showed no error"
		}
	case has("editor"):
		if !uxbHasPrefix(add, "editor ") && after.view == before.view {
			return "editor key neither handed off to the (faked) editor nor changed the view"
		}
	case has("export"):
		if !strings.Contains(strings.ToLower(after.view), "json") {
			return "export did not open a format prompt naming json"
		}
	case has("remove link"):
		if !strings.Contains(strings.ToLower(after.view), "remove link") && !strings.Contains(strings.ToLower(after.view), "unbind") {
			return "remove link did not open a review naming the unlink"
		}
	case has("delete") && !has("remove") && !c.Confirm:
		if !strings.Contains(strings.ToLower(after.view), "delete") || after.depth != before.depth {
			return "delete did not open a visible delete prompt on the same screen"
		}
	case desc == "edit":
		if after.depth != before.depth+1 && !uxbHasPrefix(add, "editor ") {
			return fmt.Sprintf("edit did not push an editor screen (depth %d -> %d, top %s)", before.depth, after.depth, after.top)
		}
	case has("settings"):
		if after.top != "DashboardConfigScreen" {
			return "settings did not open the dashboard settings screen, top is " + after.top
		}
	case has("explain"):
		if after.view == before.view && !uxbHasPrefix(add, "ask-client") {
			return "explain neither changed the view nor asked the (faked) assistant"
		}
	case k == "/" && has("filter"):
		if after.browse {
			return "filter did not take over the keyboard (still browse mode)"
		}
	case has("refresh") || has("retry") || has("reload"):
		if !uxbHasPrefix(add, "net GET", "net UNROUTED GET", "net POST", "net UNROUTED POST", "catalog") && after.view == before.view {
			return "refresh made no request and changed nothing"
		}
		// A hint named "retry" promises there is something to retry.
		if desc == "retry" && !uxbShowsFailure(before.view) {
			return "advertised as retry while the screen shows no failure (label should be refresh/reload)"
		}
	case has("open") || has("select") || has("drill") || has("expand"):
		if after.depth == before.depth && after.view == before.view && !after.quit {
			return "open/select changed neither the stack nor the view"
		}
	case has("back") && k != "esc":
		if after.depth >= before.depth && after.view == before.view {
			return "back neither popped nor changed state"
		}
	}
	return ""
}

func uxbShowsFailure(view string) bool {
	v := strings.ToLower(bodyOnly(view))
	for _, w := range []string{"error", "failed", "could not", "cannot", "unavailable", "forbidden", "denied", "timed out", "no results", "offline"} {
		if strings.Contains(v, w) {
			return true
		}
	}
	return false
}

// confirmKeys are the keys that may legitimately execute inside an armed confirm.
func uxbConfirmKey(k string, h key.Help) bool {
	d := strings.ToLower(h.Desc)
	return k == "y" || k == "enter" || strings.Contains(d, "confirm") || strings.Contains(d, "apply") || strings.Contains(d, "run") || strings.Contains(d, "delete") || strings.Contains(d, "save")
}

// uxbAuditKeys presses every advertised key of c and returns the findings.
func uxbAuditKeys(t *testing.T, c uxbCase, w, h int) []uxbFinding {
	e := newUXEnv(t)
	base := c.Build(e, w, h, nil)
	var out []uxbFinding
	add := func(k, kind, detail string) { out = append(out, uxbFinding{c.Name, k, kind, detail}) }
	if got := uxbTypeName(base.top()); got != c.Screen {
		add("", "FIXTURE", fmt.Sprintf("case builds %s, manifest says %s", got, c.Screen))
		return out
	}
	adv := uxbAdvertised(base.top())
	if len(adv) == 0 && c.NoKeys == "" {
		add("", "VACUOUS", "the case advertises no key at all; the audit would prove nothing here")
	}
	if len(adv) > 0 && c.NoKeys != "" {
		add("", "FIXTURE", "case declares NoKeys but now advertises keys; drop the exemption")
	}
	for _, b := range adv {
		d := strings.ToLower(b.Key.Help().Desc)
		switch {
		case c.Role == "read_only" && !c.Local && uxbWriteVerb(d):
			add(b.Key.Keys()[0], "READONLY", fmt.Sprintf("read_only profile advertises the write action %q", b.Key.Help().Desc))
		case strings.Contains(c.Name, "picker") && uxbPickerBanned(d):
			add(b.Key.Keys()[0], "PICKER", fmt.Sprintf("a chooser advertises %q; only select/filter/cancel make sense", b.Key.Help().Desc))
		}
	}
	seen := map[string]bool{}
	for _, b := range adv {
		k := b.Key.Keys()[0]
		// Two advertised bindings active for one key: the second is dead.
		for _, o := range adv {
			if o.Key.Keys()[0] == k && o.Key.Help().Desc != b.Key.Help().Desc && !seen["shadow"+k] {
				seen["shadow"+k] = true
				add(k, "SHADOW", fmt.Sprintf("%q and %q are both advertised for one key; only the first can run", b.Key.Help().Desc, o.Key.Help().Desc))
			}
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		if !uxbPressable(k) {
			add(k, "UNPRESSABLE", "advertised key has no key name this audit can press")
			continue
		}
		_, before, after, added := uxbPress(c, e, w, h, k, false)
		hp := b.Key.Help()
		if !after.reacted(before, added) {
			add(k, "PHANTOM", fmt.Sprintf("advertised as %q but nothing happened", hp.Desc))
			continue
		}
		if msg := uxbIntent(c, k, hp, before, after, added, e); msg != "" {
			add(k, "INTENT", fmt.Sprintf("%q: %s", hp.Desc, msg))
		}
		if c.Confirm && k == "y" && len(uxbWrites(added)) == 0 {
			add(k, "INTENT", fmt.Sprintf("%q is the armed confirmation but nothing was written", hp.Desc))
		}
		if wr := uxbWrites(added); len(wr) > 0 && !(c.Confirm && uxbConfirmKey(k, hp)) {
			add(k, "WRITE", fmt.Sprintf("%q wrote to the tenant without an armed confirmation: %v", hp.Desc, wr))
		}
	}
	return out
}

// uxbHintRe finds "key:action" words the way the footer prints them.
var uxbGlobalKeys = map[string]bool{"q": true, "ctrl+o": true, "H": true, ":": true, "ctrl+k": true, "f1": true, "f2": true}

// uxbAuditHelp compares the footer and the F1 modal with the enabled handlers.
func uxbAuditHelp(t *testing.T, c uxbCase, w, h int) []uxbFinding {
	e := newUXEnv(t)
	r := c.Build(e, w, h, nil)
	var out []uxbFinding
	add := func(k, kind, detail string) { out = append(out, uxbFinding{c.Name, k, kind, detail}) }
	adv := uxbAdvertised(r.top())
	known := map[string]bool{}
	for _, b := range adv {
		for _, k := range b.Key.Keys() {
			known[k] = true
		}
		for _, p := range strings.Split(b.Key.Help().Key, "/") {
			if a, ok := uxArrowNames[p]; ok {
				p = a
			}
			known[p] = true
		}
	}
	if p, ok := r.top().(tui.BindingProvider); ok {
		for _, b := range p.Bindings() {
			if b.Active() { // hidden bindings still dispatch: a prompt may name them
				for _, k := range b.Key.Keys() {
					known[k] = true
				}
			}
		}
	}
	// Shell globals appear only where the shell enables them.
	browse := r.app.BrowseMode()
	predicted := map[string]bool{"f1": true, "q": browse, ":": browse, "f2": browse, "ctrl+o": browse && r.depth > 1, "H": browse && r.depth > 1}
	foot := uxFooter(r.d.View())
	for _, k := range t36FooterKeys(foot) {
		switch {
		case known[k]:
		case uxbGlobalKeys[k] && predicted[k]:
		case uxbGlobalKeys[k]:
			add(k, "GLOBAL-SHOWN", fmt.Sprintf("footer shows shell key %q where the shell has it disabled (browse=%v depth=%d): %q", k, browse, r.depth, foot))
		default:
			add(k, "FOOTER-EXTRA", fmt.Sprintf("footer advertises %q but no enabled binding owns it: %q", k, foot))
		}
	}
	// Body text may not carry its own key hints: each must be an enabled key.
	for _, k := range uxHintKeys(bodyOnly(r.d.View())) {
		if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
			continue // "1: <id>" is a numbered list row, not a key hint
		}
		if !known[k] && !uxbGlobalKeys[k] {
			add(k, "BODY-HINT", "the screen body prints a key hint for a key no enabled binding owns")
		}
	}
	// F1 modal: every enabled advertised binding listed, no disabled one.
	big := c.Build(newUXEnv(t), 120, 60, nil)
	big.d.Key("f1")
	big.d.Settle()
	modal := ansi.Strip(big.d.View())
	if !strings.Contains(modal, "Keyboard Shortcuts") {
		add("f1", "HELP-CLOSED", "F1 did not open the help modal")
		return out
	}
	rowOf := func(b binding.Binding) *regexp.Regexp {
		h := b.Key.Help()
		return regexp.MustCompile(regexp.QuoteMeta(h.Key) + `\s{2}` + regexp.QuoteMeta(h.Desc))
	}
	// The screen under help is the frame below the top: rebuild its bindings.
	under := c.Build(newUXEnv(t), 120, 60, nil)
	for _, b := range uxbAdvertised(under.top()) {
		if !rowOf(b).MatchString(modal) {
			add(b.Key.Keys()[0], "HELP-MISSING", fmt.Sprintf("enabled binding %q (%s) is missing from the F1 modal", b.Key.Help().Key, b.Key.Help().Desc))
		}
	}
	if p, ok := under.top().(tui.BindingProvider); ok {
		for _, b := range p.Bindings() {
			hp := b.Key.Help()
			if !b.Active() && hp.Key != "" && hp.Desc != "" && rowOf(b).MatchString(modal) && !uxbEnabledTwin(under.top(), b) {
				add(b.Key.Keys()[0], "DISABLED-SHOWN", fmt.Sprintf("disabled binding %q (%s) is listed in the F1 modal", hp.Key, hp.Desc))
			}
		}
	}
	return out
}

// uxbEnabledTwin reports an active binding with the same help row (a mode
// declares the same row twice with different enable predicates).
func uxbEnabledTwin(s tui.Screen, dis binding.Binding) bool {
	for _, b := range uxbAdvertised(s) {
		if b.Key.Help() == dis.Key.Help() {
			return true
		}
	}
	return false
}

// bodyOnly drops the footer (everything under the last rule line) and the header.
func bodyOnly(view string) string {
	lines := strings.Split(ansi.Strip(view), "\n")
	end := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" && strings.Trim(t, "─-") == "" {
			end = i
			break
		}
	}
	if len(lines) > 2 {
		return strings.Join(lines[1:end], "\n")
	}
	return strings.Join(lines[:end], "\n")
}

// uxbBattery are the keys that carry meaning in the key contract. Pressing one
// the screen does not advertise must not grow a phantom action.
var uxbBattery = []string{"D", "e", "y", "Y", "ctrl+e", "x", "E", "c", "d", "n", "A", "a"}

// uxbAuditNegative presses every contract key the case does NOT advertise.
func uxbAuditNegative(t *testing.T, c uxbCase, w, h int) []uxbFinding {
	e := newUXEnv(t)
	base := c.Build(e, w, h, nil)
	advKeys := map[string]bool{}
	for _, b := range uxbAdvertised(base.top()) {
		for _, k := range b.Key.Keys() {
			advKeys[k] = true
		}
	}
	// Keys the screen consumes itself while text is typed are not phantoms.
	if !base.app.BrowseMode() {
		return nil
	}
	var out []uxbFinding
	add := func(k, kind, detail string) { out = append(out, uxbFinding{c.Name, k, kind, detail}) }
	for _, k := range uxbBattery {
		if advKeys[k] {
			continue
		}
		_, before, after, added := uxbPress(c, e, w, h, k, false)
		low := strings.ToLower(after.view)
		flash := uxbFlashes(added)
		if wr := uxbWrites(added); len(wr) > 0 && !c.Confirm {
			add(k, "PHANTOM-WRITE", fmt.Sprintf("unadvertised key wrote to the tenant: %v", wr))
		}
		if after.quit {
			add(k, "PHANTOM-QUIT", "unadvertised key quit")
		}
		switch k {
		case "d":
			// Old destructive key: teaches (or opens the dashboard on Home); never a prompt.
			if after.dl != before.dl || (strings.Contains(low, "delete") && !strings.Contains(strings.ToLower(before.view), "delete") && !strings.Contains(flash, "moved to d")) {
				add(k, "OLD-DESTRUCTIVE", "d opened a delete prompt instead of only teaching D")
			}
			if after.depth == before.depth+1 && after.top != "DashboardScreen" {
				add(k, "OLD-DESTRUCTIVE", "d pushed "+after.top)
			}
		case "D":
			if after.depth != before.depth || (strings.Contains(low, "delete ") && !strings.Contains(strings.ToLower(before.view), "delete ")) {
				add(k, "PHANTOM", "unadvertised D opened a delete/remove flow")
			}
		case "ctrl+e":
			if after.dl != before.dl || (strings.Contains(low, "json") && !strings.Contains(strings.ToLower(before.view), "json")) {
				add(k, "PHANTOM", "unadvertised ctrl+e started an export")
			}
		case "e":
			// Old export key must not export; it may teach or edit only where advertised.
			if after.dl != before.dl || (strings.Contains(low, "json clipboard") && !strings.Contains(strings.ToLower(before.view), "json clipboard")) {
				add(k, "OLD-EXPORT", "e started an export; export moved to ctrl+e")
			}
			if after.depth > before.depth {
				add(k, "PHANTOM", "unadvertised e pushed "+after.top)
			}
		case "y", "Y":
			if after.clip != before.clip {
				add(k, "PHANTOM", "unadvertised copy key wrote to the clipboard")
			}
		case "c":
			if c.Screen == "DashboardScreen" {
				// Documented alias: c on the dashboard opens settings and says where it went.
				if after.top != "DashboardConfigScreen" || !strings.Contains(strings.ToLower(after.view), "settings moved to ,") {
					add(k, "ALIAS", "dashboard alias c did not open settings with its migration flash (top "+after.top+")")
				}
				continue
			}
			// Documented safe alias: copies the ID and says the key moved. Nothing else.
			if after.clip > before.clip+1 || after.depth != before.depth {
				add(k, "ALIAS", "alias c did more than copy the ID")
			}
			if after.clip == before.clip+1 && !strings.Contains(flash, "moved to y") {
				add(k, "ALIAS", "alias c copied without the migration flash: "+flash)
			}
		case "E":
			if after.depth > before.depth+1 || (after.depth == before.depth+1 && !strings.Contains(flash, "moved to e") && !strings.Contains(after.top, "Form")) {
				add(k, "ALIAS", "alias E did more than open the editor: "+after.top)
			}
		case "x", "n", "A", "a":
			if after.depth != before.depth || after.clip != before.clip {
				add(k, "PHANTOM", fmt.Sprintf("unadvertised %q navigated to %s or copied", k, after.top))
			}
		}
	}
	return out
}

// uxbAuditText: while text is typed, single-letter shell keys are literal.
func uxbAuditText(t *testing.T, c uxbCase, w, h int) (findings []uxbFinding, texted bool) {
	e := newUXEnv(t)
	base := c.Build(e, w, h, nil)
	if base.app.BrowseMode() {
		return nil, false
	}
	var out []uxbFinding
	add := func(k, kind, detail string) { out = append(out, uxbFinding{c.Name, k, kind, detail}) }
	for _, k := range []string{"q", ":", "H", "ctrl+o", "d", "?"} {
		_, before, after, _ := uxbPress(c, e, w, h, k, false)
		switch {
		case after.quit:
			add(k, "TEXT-LEAK", "global quit fired while text input owns the keyboard")
		case after.overlay:
			add(k, "TEXT-LEAK", "palette opened while typing")
		case k == "?" && after.title == "Help":
			add(k, "TEXT-LEAK", "? opened help while typing; only F1 may")
		case after.depth < before.depth:
			// A form's own hidden ctrl+o is its leave guard: fine on a clean draft,
			// never once something is typed.
			if k != "ctrl+o" || !uxbHasKey(base.top(), "ctrl+o") {
				add(k, "TEXT-LEAK", "shell back/home fired while typing")
				break
			}
			dirty := c.Build(e, w, h, nil)
			dirty.d.Type("x")
			dBefore := dirty.snap()
			dirty.d.Key("ctrl+o")
			dirty.d.Settle()
			if dirty.snap().depth < dBefore.depth {
				add(k, "TEXT-LEAK", "ctrl+o left a screen with an unsaved draft without asking")
			}
		}
	}
	// F1 works from a text field and Esc restores the same screen state.
	_, before, after, _ := uxbPress(c, e, w, h, "f1", false)
	if after.title != "Help" {
		add("f1", "TEXT-LEAK", "F1 did not open help from a text state")
	} else {
		r := c.Build(e, w, h, nil)
		pre := r.snap()
		r.d.Key("f1")
		r.d.Settle()
		r.d.Key("esc")
		r.d.Settle()
		if got := r.snap(); got.view != pre.view || got.depth != pre.depth {
			add("f1", "HELP-RESTORE", "closing help did not restore the screen exactly")
		}
	}
	_ = before
	return out, true
}

// uxbHasKey reports an active binding (advertised or hidden) for key k.
func uxbHasKey(s tui.Screen, k string) bool {
	p, ok := s.(tui.BindingProvider)
	if !ok {
		return false
	}
	for _, b := range p.Bindings() {
		if !b.Active() {
			continue
		}
		for _, bk := range b.Key.Keys() {
			if bk == k {
				return true
			}
		}
	}
	return false
}

// uxbColor runs fn with the colour profile forced to TrueColor and restores it.
func uxbColor(t *testing.T, fn func()) {
	prof := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prof)
	fn()
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func uxbReport(t *testing.T, fs []uxbFinding) {
	t.Helper()
	for _, f := range fs {
		t.Error(f.String())
	}
}

func uxbAuditAll(t *testing.T, c uxbCase, w, h int) []uxbFinding {
	fs := uxbAuditKeys(t, c, w, h)
	fs = append(fs, uxbAuditHelp(t, c, w, h)...)
	fs = append(fs, uxbAuditNegative(t, c, w, h)...)
	tf, _ := uxbAuditText(t, c, w, h)
	return append(fs, tf...)
}

// TestUXBindings audits every fixture case at 100x30 in monochrome.
func TestUXBindings(t *testing.T) {
	for _, c := range uxbCases() {
		c := c
		t.Run(c.Name, func(t *testing.T) { uxbReport(t, uxbAuditAll(t, c, 100, 30)) })
	}
}

// TestUXBindingsNarrow repeats the key and help audit at 80x24, where the footer
// has to drop hints.
func TestUXBindingsNarrow(t *testing.T) {
	for _, c := range uxbCases() {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			uxbReport(t, uxbAuditKeys(t, c, 80, 24))
			uxbReport(t, uxbAuditHelp(t, c, 80, 24))
		})
	}
}

// uxbFirstPerScreen is one representative case per concrete screen type.
func uxbFirstPerScreen() []uxbCase {
	seen := map[string]bool{}
	var out []uxbCase
	for _, c := range uxbCases() {
		if !seen[c.Screen] {
			seen[c.Screen] = true
			out = append(out, c)
		}
	}
	return out
}

// TestUXBindingsColor runs the whole audit under a colour profile: styling must
// not change what is advertised or what a key does.
func TestUXBindingsColor(t *testing.T) {
	for _, c := range uxbFirstPerScreen() {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			uxbColor(t, func() { uxbReport(t, uxbAuditAll(t, c, 100, 30)) })
		})
	}
}

// uxbMutantFindings disables each advertised key of c in turn (key stays
// advertised, handler does nothing) and returns the keys the audit did NOT
// flag, plus how many keys were mutated.
func uxbMutantFindings(t *testing.T, c uxbCase, w, h int) (missed []string, mutated int) {
	e := newUXEnv(t)
	base := c.Build(e, w, h, func(s tui.Screen) tui.Screen { return &uxbMutant{inner: s, off: map[string]bool{}} })
	if _, ok := base.top().(*uxbMutant); !ok {
		return nil, 0 // the mode lives on a screen the fixture pushed past the subject
	}
	seen := map[string]bool{}
	for _, b := range uxbAdvertised(base.top()) {
		k := b.Key.Keys()[0]
		if seen[k] || !uxbPressable(k) {
			continue
		}
		seen[k] = true
		mutated++
		_, before, after, added := uxbPress(c, e, w, h, k, true)
		if after.reacted(before, added) {
			missed = append(missed, k)
		}
	}
	return missed, mutated
}

// TestUXBindingsMutation is the acceptance check: disabling any one handler
// makes the audit fail for exactly its advertised key. Run in monochrome at
// 80x24 over every case, and in colour at 100x30 over one case per screen.
func TestUXBindingsMutation(t *testing.T) {
	total := 0
	run := func(name string, cases []uxbCase, w, h int, color bool) {
		for _, c := range cases {
			c := c
			t.Run(name+"/"+c.Name, func(t *testing.T) {
				body := func() {
					missed, n := uxbMutantFindings(t, c, w, h)
					total += n
					for _, k := range missed {
						t.Errorf("%s: disabling the handler of %q went unnoticed by the audit", c.Name, k)
					}
				}
				if color {
					uxbColor(t, body)
				} else {
					body()
				}
			})
		}
	}
	run("mono", uxbCases(), 80, 24, false)
	run("color", uxbFirstPerScreen(), 100, 30, true)
	if total < 300 {
		t.Fatalf("only %d mutations ran; the mutation test has gone blind", total)
	}
}

// uxbStub is a screen with one live key, one advertised-but-dead key, and two
// advertised bindings for one key: the engine must flag exactly the last two.
type uxbStub struct{ n int }

func (*uxbStub) Init() tea.Cmd                         { return nil }
func (s *uxbStub) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func (s *uxbStub) View() string                        { return fmt.Sprintf("stub %d", s.n) }
func (*uxbStub) Title() string                         { return "Stub" }
func (s *uxbStub) Bindings() []binding.Binding {
	return []binding.Binding{
		adv(groupAct, 9, "x", "bump", []string{"x"}, func() tea.Cmd { s.n++; return nil }, nil),
		adv(groupAct, 8, "p", "ghost", []string{"p"}, func() tea.Cmd { return nil }, nil),
		adv(groupAct, 7, "s", "first", []string{"s"}, func() tea.Cmd { s.n += 10; return nil }, nil),
		adv(groupAct, 6, "s", "second", []string{"s"}, func() tea.Cmd { s.n += 100; return nil }, nil),
	}
}

func TestUXBindingsEngineFlagsDefects(t *testing.T) {
	c := uxbOwn("stub", "uxbStub", "", false, func(*uxEnv) tui.Screen { return &uxbStub{} }, nil)
	got := map[string]string{}
	for _, f := range uxbAuditKeys(t, c, 100, 30) {
		got[f.Key] = f.Kind
	}
	if got["p"] != "PHANTOM" || got["s"] != "SHADOW" || got["x"] != "" || len(got) != 2 {
		t.Fatalf("engine findings = %v, want exactly p=PHANTOM and s=SHADOW", got)
	}
}

func uxbCaseNamed(t *testing.T, name string) uxbCase {
	t.Helper()
	for _, c := range uxbCases() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no fixture case %q", name)
	return uxbCase{}
}

func uxbAdvKeys(r *uxbRig) map[string]string {
	out := map[string]string{}
	for _, b := range uxbAdvertised(r.top()) {
		for _, k := range b.Key.Keys() {
			out[k] = b.Key.Help().Desc
		}
	}
	return out
}

// TestUXBindingsNoPhantomActions: states that cannot act must not offer the
// action. Empty, errored, read_only, picker and modal states each name keys that
// may not be advertised (a hint for them would be a promise nothing keeps), and
// modal states may advertise only their own keys.
func TestUXBindingsNoPhantomActions(t *testing.T) {
	notAdvertised := map[string][]string{
		"list empty":              {"enter", "y", "ctrl+e", "space", "A", "a", "V"},
		"list error":              {"enter", "y", "ctrl+e", "space", "A", "V"},
		"list read_only":          {"n"},
		"detail read_only":        {"e", "D", "A"},
		"detail error":            {"D", "e", "ctrl+e", "tab", "A"},
		"list picker":             {"space", "V", "A", "ctrl+e", "n", "b"},
		"form create read_only":   {"ctrl+s"},
		"registry form read_only": {"ctrl+s"},
		"oma form read_only":      {"ctrl+s"},
	}
	for name, keys := range notAdvertised {
		name, keys := name, keys
		t.Run("absent/"+name, func(t *testing.T) {
			c := uxbCaseNamed(t, name)
			for _, w := range [][2]int{{80, 24}, {100, 30}} {
				r := c.Build(newUXEnv(t), w[0], w[1], nil)
				adv := uxbAdvKeys(r)
				for _, k := range keys {
					if d, ok := adv[k]; ok {
						t.Errorf("%s @%dx%d advertises %q (%s) where it cannot act", name, w[0], w[1], k, d)
					}
				}
			}
		})
	}
	only := map[string][]string{
		"detail delete typing":  {"enter", "esc"},
		"list export prompt":    {"j", "c", "J", "esc"},
		"detail export prompt":  {"j", "J", "esc"},
		"list filter typing":    {"enter", "esc", "tab", "backspace"},
		"home filter typing":    {"enter", "esc"},
		"list batch chooser":    {"enter", "esc", "j", "k", "up", "down"},
		"list batch typing":     {"enter", "esc"},
		"form discard question": {"y", "n", "esc"},
	}
	for name, allowed := range only {
		name, allowed := name, allowed
		t.Run("modal/"+name, func(t *testing.T) {
			r := uxbCaseNamed(t, name).Build(newUXEnv(t), 100, 30, nil)
			ok := map[string]bool{}
			for _, k := range allowed {
				ok[k] = true
			}
			for k, d := range uxbAdvKeys(r) {
				if !ok[k] {
					t.Errorf("%s advertises %q (%s); a modal owns the keyboard and may advertise only %v", name, k, d, allowed)
				}
			}
			// Shell globals vanish under a modal: nothing but the screen's own keys and F1.
			foot := uxFooter(r.d.View())
			for _, g := range []string{"q:quit", "ctrl+o:back", "H:home", "f2:dashboard", ":palette"} {
				if strings.Contains(foot, g) {
					t.Errorf("%s: footer still offers shell key %q under a modal: %q", name, g, foot)
				}
			}
		})
	}
}

// TestUXBindingsMigrationAliases drives every entry of tui.KeyMigrationAliases
// plus the old export key through real fixtures: the new action runs (or, for
// the old delete key, nothing but a lesson happens), the migration flash is
// visible in the rendered frame, and nothing is written.
func TestUXBindingsMigrationAliases(t *testing.T) {
	type check struct {
		alias    tui.KeyAlias
		caseName string
		visible  string // text that must be visible after settling
		want     func(r *uxbRig, before, after uxbSnap) string
	}
	checks := []check{
		{tui.KeyMigrationAliases[0], "list loaded", "Copy ID moved to y", func(r *uxbRig, b, a uxbSnap) string {
			if a.clip != b.clip+1 || a.depth != b.depth {
				return "alias c must only copy the ID"
			}
			return ""
		}},
		{tui.KeyMigrationAliases[0], "detail fields", "Copy ID moved to y", func(r *uxbRig, b, a uxbSnap) string {
			if a.clip != b.clip+1 || a.depth != b.depth {
				return "alias c must only copy the ID"
			}
			return ""
		}},
		{tui.KeyMigrationAliases[1], "detail fields", "Edit moved to e", func(r *uxbRig, b, a uxbSnap) string {
			if a.depth != b.depth+1 || a.top != "FormScreen" {
				return "alias E must open the edit form, top is " + a.top
			}
			return ""
		}},
		{tui.KeyMigrationAliases[2], "home grid", "Dashboard moved to F2", func(r *uxbRig, b, a uxbSnap) string {
			if a.top != "DashboardScreen" {
				return "alias d on Home must open the dashboard, top is " + a.top
			}
			return ""
		}},
		{tui.KeyMigrationAliases[3], "dashboard loaded", "Settings moved to ,", func(r *uxbRig, b, a uxbSnap) string {
			if a.top != "DashboardConfigScreen" {
				return "alias c on the dashboard must open settings, top is " + a.top
			}
			return ""
		}},
		{tui.KeyMigrationAliases[4], "detail fields", "Delete moved to D", func(r *uxbRig, b, a uxbSnap) string {
			if a.depth != b.depth || a.top != b.top || strings.Contains(strings.ToLower(a.view), "type user01") {
				return "old delete key d must only teach D; it opened " + a.top
			}
			return ""
		}},
	}
	covered := map[string]bool{}
	for _, ck := range checks {
		ck := ck
		covered[ck.alias.From+"|"+ck.alias.Context] = true
		t.Run(ck.alias.From+" "+ck.caseName, func(t *testing.T) {
			e := newUXEnv(t)
			c := uxbCaseNamed(t, ck.caseName)
			for _, color := range []bool{false, true} {
				run := func() {
					r := c.Build(e, 100, 30, nil)
					r.d.Settle()
					before := r.snap()
					r.d.Key(ck.alias.From)
					r.d.Settle()
					after := r.snap()
					if msg := ck.want(r, before, after); msg != "" {
						t.Errorf("color=%v: %s", color, msg)
					}
					if !strings.Contains(after.view, ck.visible) {
						t.Errorf("color=%v: migration flash %q is not visible after %q:\n%s", color, ck.visible, ck.alias.From, after.view)
					}
					if wr := uxbWrites(after.added(before)); len(wr) > 0 {
						t.Errorf("color=%v: alias wrote to the tenant: %v", color, wr)
					}
				}
				if color {
					uxbColor(t, run)
				} else {
					run()
				}
			}
		})
	}
	for _, a := range tui.KeyMigrationAliases {
		if !covered[a.From+"|"+a.Context] {
			t.Errorf("migration alias %+v has no check here: add one before shipping it", a)
		}
	}
	// The old export key only teaches ctrl+e where e is not edit.
	t.Run("e is not export", func(t *testing.T) {
		e := newUXEnv(t)
		r := uxbCaseNamed(t, "list loaded").Build(e, 100, 30, nil)
		r.d.Settle()
		before := r.snap()
		r.d.Key("e")
		r.d.Settle()
		after := r.snap()
		if after.dl != before.dl || strings.Contains(strings.ToLower(after.view), "json clipboard") {
			t.Fatalf("e still exports:\n%s", after.view)
		}
		if !strings.Contains(after.view, "Export moved to ctrl+e") {
			t.Errorf("e on a list did not teach ctrl+e:\n%s", after.view)
		}
	})
}

// TestUXBindingsWideFooterShowsShortHelp: at 200x50 the footer is the short help
// of the enabled bindings in priority order. A narrow footer may drop hints, but
// only the lowest-priority ones (F1 lists them all), never a gap in the middle,
// and never a hint for a key that is not in the short help.
func TestUXBindingsWideFooterShowsShortHelp(t *testing.T) {
	for _, c := range uxbCases() {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			r := c.Build(newUXEnv(t), 200, 50, nil)
			foot := strings.Join(strings.Fields(uxFooter(r.d.View())), " ")
			if !strings.Contains(strings.TrimSuffix(foot, "F1:help"), ":") {
				t.Skip("a toast replaces the key hints for its two seconds")
			}
			p, ok := r.top().(tui.BindingProvider)
			if !ok {
				t.Fatal("no Bindings()")
			}
			dropped := ""
			prev := -1
			for _, k := range tui.BindingMap(p.Bindings()).ShortHelp() {
				h := k.Help()
				if h.Key == "" || h.Desc == "" {
					continue
				}
				want := h.Key + ":" + h.Desc
				i := strings.Index(foot, want)
				if i < 0 {
					if dropped == "" {
						dropped = want
					}
					continue
				}
				if dropped != "" {
					t.Errorf("hint %q was dropped but lower-priority %q is shown: %q", dropped, want, foot)
				}
				if i < prev {
					t.Errorf("footer order differs from short-help priority at %q: %q", want, foot)
				}
				prev = i
			}
		})
	}
}

// TestUXReachTypedDestinations: the destination kinds pins, the dashboard and
// the palette open (object, query, Insights scope, SSO last 24h) each land on
// the screen the manifest knows, with the scope applied rather than dropped.
func TestUXReachTypedDestinations(t *testing.T) {
	entries := tui.BuildRegistry()
	r := NewDestinationResolver(entries)
	obj := Destination{Label: "user01"}
	obj.Resource, obj.ID = "users", uxbUser
	query := Destination{}
	query.Resource, query.Query = "users", "department=Engineering"
	scoped := Destination{}
	scoped.Resource, scoped.InsightsScope = "insights", EncodeInsightsScope(InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d"})
	for name, tc := range map[string]struct {
		d    Destination
		want string
	}{
		"object pin":      {obj, "DetailScreen"},
		"query pin":       {query, "ListScreen"},
		"insights scope":  {scoped, "InsightsFormScreen"},
		"palette SSO 24h": {SSOLast24h(), "InsightsFormScreen"},
		"plain registry":  {EntryDestination(mustEntry(t, entries, "users")), "ListScreen"},
		"sub-menu child":  {EntryDestination(mustEntry(t, entries, "google-workspace")), ""},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			s, err := r.Screen(tc.d)
			if err != nil {
				if tc.want == "" {
					return // the child key differs in this registry; covered by the registry walk
				}
				t.Fatalf("%v", err)
			}
			got := uxbTypeName(s)
			if tc.want != "" && got != tc.want {
				t.Fatalf("opens %s, want %s", got, tc.want)
			}
			if _, ok := uxReachScreens[got]; !ok {
				t.Fatalf("opens %s, which is not in the manifest", got)
			}
		})
	}
}

func mustEntry(t *testing.T, entries []tui.ResourceEntry, key string) tui.ResourceEntry {
	e, ok := tui.FindEntry(entries, key)
	if !ok {
		return tui.ResourceEntry{Key: key}
	}
	return e
}
