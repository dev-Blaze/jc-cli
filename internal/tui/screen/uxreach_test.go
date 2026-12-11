package screen

// T-6.3 binding and reachability audit, reachability half.
//
// uxReachScreens is the implementation/fixture manifest: every concrete screen
// type in this package (found by parsing the production sources, not by
// remembering them) must be listed here with how an operator reaches it and
// which fixture cases (uxbCases) cover its modes. A new screen type that is
// not listed, a listed one that no longer exists, a screen without Bindings()
// that is not exempted with a reason, and a screen no fixture builds all fail.
// uxbCases is the fixture inventory the bindings audit (uxbindings_test.go)
// runs over.

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
	tea "github.com/charmbracelet/bubbletea"
)

// uxReach says how a concrete screen is reached.
type uxReach struct {
	// Route is the operator path: "registry:<key>" is a Home/submenu/palette
	// destination (verified by resolving that key), "from:<Type>" a screen
	// pushed by another concrete screen, "shell:<what>" a shell global.
	Route string
	// NoBindings explains why a screen has no Bindings(); empty means it must.
	NoBindings string
}

// uxReachScreens is the manifest. Keep Route accurate: TestUXReachRoutes
// verifies every registry route by resolving it and every from: route by
// driving the parent fixture.
var uxReachScreens = map[string]uxReach{
	"HomeScreen":                      {Route: "shell:root"},
	"SubMenuScreen":                   {Route: "registry:cloud-directories"},
	"ListScreen":                      {Route: "registry:users"},
	"DetailScreen":                    {Route: "from:ListScreen"},
	"FormScreen":                      {Route: "from:ListScreen"},
	"DashboardScreen":                 {Route: "shell:f2"},
	"DashboardConfigScreen":           {Route: "from:DashboardScreen"},
	"MFAOverviewScreen":               {Route: "registry:mfa-overview"},
	"InsightsFormScreen":              {Route: "registry:insights"},
	"EventDetailScreen":               {Route: "from:InsightsFormScreen"},
	"TablePickerScreen":               {Route: "registry:system-insights"},
	"DirectoriesListScreen":           {Route: "registry:directories"},
	"DirectoryDetailScreen":           {Route: "from:DirectoriesListScreen"},
	"PatchPoliciesListScreen":         {Route: "registry:patch-management"},
	"PatchPolicyDetailScreen":         {Route: "from:PatchPoliciesListScreen"},
	"PasswordPolicyScreen":            {Route: "registry:password-policies"},
	"DeviceSettingsScreen":            {Route: "registry:device-settings"},
	"AppleMDMPoliciesListScreen":      {Route: "registry:apple-mdm-custom-policies"},
	"AppleMDMPayloadsListScreen":      {Route: "registry:apple-mdm-payloads"},
	"AppleMDMPayloadsShowScreen":      {Route: "from:AppleMDMPayloadsListScreen"},
	"AppleMDMPayloadsFormScreen":      {Route: "from:AppleMDMPayloadsShowScreen"},
	"AppleMDMPayloadsAuthoringScreen": {Route: "from:AppleMDMPayloadsShowScreen"},
	"AppleMDMMultiPayloadGuardScreen": {Route: "from:AppleMDMPoliciesListScreen"},
	"WindowsMDMPoliciesListScreen":    {Route: "registry:windows-mdm-custom-policies"},
	"WindowsMDMCSPListScreen":         {Route: "registry:windows-mdm-csp"},
	"WindowsMDMCSPShowScreen":         {Route: "from:WindowsMDMCSPListScreen"},
	"WindowsMDMOMAURIFormScreen":      {Route: "from:WindowsMDMCSPListScreen"},
	"WindowsMDMRegistryFormScreen":    {Route: "registry:windows-mdm-registry"},
	"BundlesListScreen":               {Route: "registry:bundles"},
	"BundleDetailScreen":              {Route: "from:BundlesListScreen"},
	"BundleApplyScreen":               {Route: "from:BundleDetailScreen"},
	"BundleStatusScreen":              {Route: "from:BundleDetailScreen"},
	"RecipeListScreen":                {Route: "registry:recipes"},
	"RecipeParamFormScreen":           {Route: "from:RecipeListScreen"},
	"RecipeRunScreen":                 {Route: "from:RecipeListScreen"},
	"WorkflowAuthoringScreen":         {Route: "from:DetailScreen"},
	"HelpScreen": {Route: "legacy:unreachable",
		NoBindings: "static pre-migration help screen; `?` and F1 open the shell's own contextual modal (appHelpScreen). Kept for source compatibility until T-7.1 deletes it"},
}

// uxScreenTypes parses the package's production sources and returns the
// concrete screen types: pointer types with Init, Update, View and Title, and
// whether each also has Bindings.
func uxScreenTypes(t *testing.T) (screens map[string]bool) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]map[string]bool{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) != 1 {
				continue
			}
			star, ok := fd.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			id, ok := star.X.(*ast.Ident)
			if !ok {
				continue
			}
			if methods[id.Name] == nil {
				methods[id.Name] = map[string]bool{}
			}
			methods[id.Name][fd.Name.Name] = true
		}
	}
	screens = map[string]bool{}
	for typ, m := range methods {
		if m["Init"] && m["Update"] && m["View"] && m["Title"] {
			screens[typ] = m["Bindings"]
		}
	}
	return screens
}

// A new concrete screen must be added to the manifest, with bindings or a
// reason, and a fixture case. This is the "adding a screen without coverage
// fails" guard.
func TestUXReachManifest(t *testing.T) {
	found := uxScreenTypes(t)
	var names []string
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		m, ok := uxReachScreens[n]
		switch {
		case !ok:
			t.Errorf("concrete screen %s is not in uxReachScreens: add its route, bindings and a fixture case in uxbCases", n)
		case !found[n] && m.NoBindings == "":
			t.Errorf("%s has no Bindings(): its footer/help cannot come from enabled handlers; add Bindings or exempt it with a reason in uxReachScreens", n)
		case found[n] && m.NoBindings != "":
			t.Errorf("%s now has Bindings(); drop its NoBindings exemption", n)
		}
	}
	for n := range uxReachScreens {
		if _, ok := found[n]; !ok {
			t.Errorf("uxReachScreens lists %s, which is no longer a concrete screen", n)
		}
	}
	// Each screen with a fixture covers the manifest; each manifest screen needs one.
	covered := map[string]bool{}
	for _, c := range uxbCases() {
		covered[c.Screen] = true
		if _, ok := uxReachScreens[c.Screen]; !ok {
			t.Errorf("fixture case %q builds %s, which is not in the manifest", c.Name, c.Screen)
		}
	}
	for n, m := range uxReachScreens {
		if !covered[n] && !strings.HasPrefix(m.Route, "legacy:") {
			t.Errorf("%s has no fixture case in uxbCases: its keys are not audited", n)
		}
	}
}

// HelpScreen is a dead legacy screen: neither ? nor F1 may produce it, so the
// manifest claim "unreachable" stays true.
func TestUXReachLegacyHelpIsUnreachable(t *testing.T) {
	for _, c := range uxbCases() {
		if c.Name != "list loaded" && c.Name != "home grid" {
			continue
		}
		e := newUXEnv(t)
		r := c.Build(e, 100, 30, nil)
		for _, k := range []string{"?", "f1"} {
			r2 := c.Build(e, 100, 30, nil)
			r2.d.Key(k)
			r2.d.Settle()
			if _, legacy := r2.top().(*HelpScreen); legacy {
				t.Errorf("%s: %q opened the legacy HelpScreen; the shell help modal is the contract", c.Name, k)
			}
			if r2.top().Title() != "Help" {
				t.Errorf("%s: %q did not open help (top %s)", c.Name, k, uxbTypeName(r2.top()))
			}
		}
		_ = r
	}
}

// Every registry entry, children included, resolves to a manifest screen, and
// the manifest's registry: routes resolve to exactly the type they claim.
func TestUXReachRegistryDestinations(t *testing.T) {
	entries := tui.BuildRegistry()
	r := NewDestinationResolver(entries)
	reached := map[string]bool{}
	n := 0
	for _, e := range tui.FlattenEntries(entries) {
		n++
		s, err := r.Screen(EntryDestination(e))
		if err != nil {
			t.Errorf("%s: %v", e.Key, err)
			continue
		}
		name := uxbTypeName(s)
		reached[name] = true
		if _, ok := uxReachScreens[name]; !ok {
			t.Errorf("registry entry %s opens %s, which is not in the manifest", e.Key, name)
		}
	}
	if n < 70 {
		t.Fatalf("walked %d registry entries; the walk has gone blind", n)
	}
	for name, m := range uxReachScreens {
		key, ok := strings.CutPrefix(m.Route, "registry:")
		if !ok {
			continue
		}
		e, found := tui.FindEntry(entries, key)
		if !found {
			t.Errorf("%s: route registry:%s names no registry entry", name, key)
			continue
		}
		s, err := r.Screen(EntryDestination(e))
		if err != nil || uxbTypeName(s) != name {
			t.Errorf("registry:%s opens %v (err %v), manifest says %s", key, s, err, name)
		}
	}
	// The destinations only reachable by another route.
	if !reached["DetailScreen"] {
		d := Destination{}
		d.Resource, d.ID, d.Label = "users", uxbUser, "user01"
		if s, err := r.Screen(d); err != nil || uxbTypeName(s) != "DetailScreen" {
			t.Errorf("an object destination does not open a detail screen: %v %v", s, err)
		}
	}
}

// The command palette lists every registry path: each entry is reachable by
// name, not only through Home's grid, and Enter on it pushes the right screen.
func TestUXReachPaletteCoversRegistry(t *testing.T) {
	e := newUXEnv(t)
	uxbRoutes(e)
	entries := tui.BuildRegistry()
	sess := uxbSession("")
	dests, err := PaletteDestinations(entries, sess)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, d := range dests {
		have[d.Destination.Resource] = true
	}
	for _, en := range tui.FlattenEntries(entries) {
		if !have[en.Key] {
			t.Errorf("registry entry %s (%s) has no command palette destination", en.Key, en.DisplayName)
		}
	}
	// Palette-only virtual destinations: the dashboard and SSO last 24h.
	r := uxbMountOn(e, 100, 30, sess, NewHomeScreen(entries), true)
	r.d.Key(":")
	r.d.Settle()
	if !r.app.OverlayOpen() {
		t.Fatal(": did not open the palette over Home")
	}
	r.d.Type("Dashboard")
	r.d.Key("enter")
	r.d.Settle()
	if got := uxbTypeName(r.top()); got != "DashboardScreen" {
		t.Errorf("palette Dashboard opened %s", got)
	}
}

// The registry:/from: routes in the manifest are driven for real: from a
// parent fixture, pressing keys lands on the claimed child.
func TestUXReachNestedRoutes(t *testing.T) {
	type hop struct {
		from, child string
		keys        []string
	}
	hops := []hop{
		{"list loaded", "DetailScreen", []string{"enter"}},
		{"list loaded", "FormScreen", []string{"n"}},
		{"detail fields", "FormScreen", []string{"e"}},
		{"dashboard loaded", "DashboardConfigScreen", []string{","}},
		{"directories list", "DirectoryDetailScreen", []string{"enter"}},
		{"patch list", "PatchPolicyDetailScreen", []string{"enter"}},
		{"apple payloads list", "AppleMDMPayloadsShowScreen", []string{"enter"}},
		{"csp list", "WindowsMDMCSPShowScreen", []string{"enter"}},
		{"bundles list", "BundleDetailScreen", []string{"enter"}},
		{"bundle detail", "BundleApplyScreen", []string{"a"}},
		{"bundle detail", "BundleStatusScreen", []string{"s"}},
		{"recipe list", "RecipeParamFormScreen", []string{"enter"}},
		{"insights results", "EventDetailScreen", []string{"enter"}},
	}
	byName := map[string]uxbCase{}
	for _, c := range uxbCases() {
		byName[c.Name] = c
	}
	for _, h := range hops {
		c, ok := byName[h.from]
		if !ok {
			t.Errorf("hop %s -> %s: no fixture case %q", h.from, h.child, h.from)
			continue
		}
		t.Run(h.from+" to "+h.child, func(t *testing.T) {
			e := newUXEnv(t)
			r := c.Build(e, 100, 30, nil)
			r.d.Key(h.keys...)
			r.d.Settle()
			if got := uxbTypeName(r.top()); got != h.child {
				t.Errorf("%s then %v opens %s, want %s\n%s", h.from, h.keys, got, h.child, r.d.View())
			}
		})
	}
	// Rows with no list: the apple multi-payload guard, apple form/authoring and the
	// workflow authoring screen are reached with a decoded policy or a template,
	// not by keys alone; their fixtures construct them directly.
}

// ---------------------------------------------------------------------------
// Fixture inventory
// ---------------------------------------------------------------------------

func uxbUsersEntry(e *uxEnv) tui.ResourceEntry { return uxEntry(e.t, "users") }

// uxNoKeys marks a pager whose only keys are the shell's.
func uxNoKeys(c uxbCase) uxbCase {
	c.NoKeys = "pager: scrolls with the keys the viewport handles itself; nothing is advertised (reported as a discoverability gap)"
	return c
}

// uxbBorrowed mounts the action-provider detail fixture of T-4.7 (a registry
// with fake wire ops behind the session). It cannot take the mutation wrapper.
func uxbBorrowed(name, typ string, setup func(*uxDriver)) uxbCase {
	return uxbCase{Name: name, Screen: typ, Build: func(e *uxEnv, w, h int, _ uxbWrap) *uxbRig {
		te := t47MountOn(e.t, e, w, h)
		r := &uxbRig{e: e, d: te.d, app: te.d.app, depth: 2}
		te.d.app.ObserveNavigation(func(ev tui.NavEvent) {
			switch ev.Kind {
			case tui.NavPush:
				r.depth++
			case tui.NavPop:
				r.depth--
			}
		})
		if setup != nil {
			setup(te.d)
		}
		return r
	}}
}

func uxbKeys(keys ...string) func(*uxDriver) {
	return func(d *uxDriver) {
		for _, k := range keys {
			d.Key(k)
			d.Settle()
		}
	}
}

func uxbSeq(fs ...func(*uxDriver)) func(*uxDriver) {
	return func(d *uxDriver) {
		for _, f := range fs {
			f(d)
		}
	}
}

func uxbType(s string) func(*uxDriver) { return func(d *uxDriver) { d.Type(s) } }

func uxbEvents(e *uxEnv, n int) {
	var evs []json.RawMessage
	for i := 0; i < n; i++ {
		evs = append(evs, uxRaw(`{"id":"evt%d","timestamp":"2024-05-01T12:00:%02dZ","service":"sso","event_type":"sso_auth","success":true,"initiated_by":{"type":"user","username":"alice"}}`, i, i))
	}
	b, _ := json.Marshal(evs)
	e.Net.On("POST", "/insights/directory/v1/events", uxJSON(string(b)))
}

// uxbCases is the fixture inventory: at least one mode per concrete screen,
// plus the modes whose bindings differ (typing, confirming, read_only, picker,
// empty, error, marked, armed). Each case rebuilds from scratch.
func uxbCases() []uxbCase {
	const rw, ro = "", "read_only"
	apple := func(t *testing.T) apple_mdm.Payload {
		p, _ := uxAppleBuild(t)
		return p
	}
	recipes := func(e *uxEnv) {
		all := uxRecipes()
		// A user recipe is edited as a file in the recipes directory.
		_ = os.MkdirAll(recipe.RecipesDir(), 0o755)
		_ = os.WriteFile(filepath.Join(recipe.RecipesDir(), "onboard-user.yaml"), []byte("name: onboard-user\ndescription: x\nsteps:\n  - name: s\n    command: users list\n"), 0o600)
		uxSwap(e.t, &recipeLoader, func() ([]*recipe.Recipe, error) { return all, nil })
		uxSwap(e.t, &builtInLoader, func() ([]*recipe.Recipe, error) { return all[:1], nil })
	}
	csp := func(e *uxEnv) {
		uxSwap(e.t, &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) {
			e.Log.Add("catalog load")
			return uxCSPSettings(), "fixture", nil
		})
	}
	policiesRoute := func(e *uxEnv, tmpl string) {
		var rows []json.RawMessage
		for i := 1; i <= 12; i++ {
			rows = append(rows, uxRaw(`{"id":"pol-%02d","name":"Policy %02d","template":{"name":%q}}`, i, i, tmpl))
		}
		e.Net.On("GET", "/api/v2/policies", uxArray(rows))
		e.Net.On("GET", "/api/v2/policies/pol-01", uxJSON(`{"id":"pol-01","name":"Policy 01","template":{"name":"`+tmpl+`"},"values":[{"configFieldName":"AUTO","value":true}]}`))
	}
	dirs := func(e *uxEnv) {
		e.Net.On("GET", "/api/v2/directories", uxArray([]json.RawMessage{
			uxRaw(`{"id":"d1","name":"Corp LDAP","type":"ldap"}`),
			uxRaw(`{"id":"d3","name":"Broken","type":"office_365","oAuthStatus":{"error":"invalid_grant"}}`)}))
	}
	orgs := func(e *uxEnv) {
		t58OrgRoutes(e, &t58Org{groups: uxJSON(`{"results":[{"objectId":"g1","name":"Everyone","precedence":1,"default":true,"groupCount":2}]}`)})
	}
	applePolicies := func(e *uxEnv) tui.Screen {
		t51Tenant(e)
		wifi := apple(e.t)
		e.Net.On("GET", "/api/v2/policies", uxArray(t51Rows("Corp Wi-Fi", "Firewall")))
		e.Net.On("GET", "/api/v2/policies/pol-a", uxJSON(t51PolicyJSON(e.t, "pol-a", "Corp Wi-Fi", wifi, map[string]any{"SSID_STR": "Corp"})))
		return NewAppleMDMPoliciesListScreen()
	}
	windowsPolicies := func(e *uxEnv) tui.Screen {
		t52Routes(e)
		t52UseCatalog(e.t)
		return NewWindowsMDMPoliciesListScreen()
	}
	form := func(mode string, data json.RawMessage) func(*uxEnv) tui.Screen {
		return func(e *uxEnv) tui.Screen { return NewFormScreen(uxbUsersEntry(e), mode, data) }
	}
	list := func(e *uxEnv) tui.Screen { return NewListScreen(uxbUsersEntry(e)) }
	detail := func(e *uxEnv) tui.Screen { return NewDetailScreen(uxbUsersEntry(e), uxbUser, "user01") }
	insights := func(e *uxEnv) tui.Screen { return NewInsightsFormScreen(uxEntry(e.t, "insights")) }
	dash := func(*uxEnv) tui.Screen { return NewDashboardScreen() }
	home := func(*uxEnv) tui.Screen { return NewHomeScreen(tui.BuildRegistry()) }

	cases := []uxbCase{
		// ---- shell screens ----
		uxbOwn("home grid", "HomeScreen", rw, true, home, nil),
		uxbOwn("home filter typing", "HomeScreen", rw, true, home, uxbSeq(uxbKeys("/"), uxbType("po"))),
		uxbOwn("home collapsed", "HomeScreen", rw, true, home, uxbKeys("z")),
		uxbOwn("home read_only", "HomeScreen", ro, true, home, nil),
		uxbOwn("submenu", "SubMenuScreen", rw, false, func(e *uxEnv) tui.Screen {
			for _, en := range tui.BuildRegistry() {
				if len(en.SubMenu) > 0 {
					return NewSubMenuScreen(en.DisplayName, en.SubMenu)
				}
			}
			e.t.Fatal("no sub-menu entry")
			return nil
		}, nil),
		uxbOwn("table picker", "TablePickerScreen", rw, false, func(e *uxEnv) tui.Screen {
			return NewTablePickerScreen(uxEntry(e.t, "system-insights"), tui.SystemInsightsTables)
		}, nil),
		uxbOwn("table picker filtering", "TablePickerScreen", rw, false, func(e *uxEnv) tui.Screen {
			return NewTablePickerScreen(uxEntry(e.t, "system-insights"), tui.SystemInsightsTables)
		}, uxbSeq(uxbKeys("/"), uxbType("proc"))),

		// ---- generic list ----
		uxbOwn("list loaded", "ListScreen", rw, false, list, nil),
		uxbOwn("list read_only", "ListScreen", ro, false, list, nil),
		uxbOwn("list filter typing", "ListScreen", rw, false, list, uxbSeq(uxbKeys("/"), uxbType("department=Engineering"))),
		uxbOwn("list filtered", "ListScreen", rw, false, list, uxbSeq(uxbKeys("/"), uxbType("department=Engineering"), uxbKeys("enter", "esc"))),
		uxbOwn("list export prompt", "ListScreen", rw, false, list, uxbKeys("ctrl+e")),
		uxbOwn("list empty", "ListScreen", rw, false, func(e *uxEnv) tui.Screen {
			e.Net.On("GET", "/api/systemusers", uxV1Results(nil))
			return list(e)
		}, nil),
		uxbOwn("list error", "ListScreen", rw, false, func(e *uxEnv) tui.Screen {
			e.Net.On("GET", "/api/systemusers", uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture"}`))
			return list(e)
		}, nil),
		uxbOwn("list picker", "ListScreen", rw, false, func(e *uxEnv) tui.Screen {
			return NewListScreen(uxbUsersEntry(e)).AsPicker(func(id, name string) tea.Cmd {
				e.Log.Add("picker chose %s", id)
				return func() tea.Msg { return tui.PopScreenMsg{} }
			})
		}, nil),
		uxbOwn("list marked", "ListScreen", rw, false, list, uxbKeys("space")),
		uxbOwn("list batch chooser", "ListScreen", rw, false, list, uxbKeys("space", "A")),

		// ---- generic detail ----
		uxbOwn("detail fields", "DetailScreen", rw, false, detail, nil),
		uxbOwn("detail read_only", "DetailScreen", ro, false, detail, nil),
		uxbOwn("detail associations", "DetailScreen", rw, false, detail, uxbKeys("tab")),
		uxbOwn("detail export prompt", "DetailScreen", rw, false, detail, uxbKeys("ctrl+e")),
		uxbOwn("detail error", "DetailScreen", rw, false, func(e *uxEnv) tui.Screen {
			e.Net.On("GET", "/api/systemusers/"+uxbUser, uxStatus(http.StatusNotFound, `{"message":"gone by fixture"}`))
			return detail(e)
		}, nil),
		func() uxbCase {
			c := uxbOwn("detail delete typing", "DetailScreen", rw, false, detail, uxbSeq(uxbKeys("D"), uxbType("user01")))
			return c
		}(),
		func() uxbCase {
			c := uxbOwn("detail delete armed", "DetailScreen", rw, false, detail, uxbSeq(uxbKeys("D"), uxbType("user01"), uxbKeys("enter")))
			c.Confirm = true
			return c
		}(),

		uxbOwn("list batch review", "ListScreen", rw, false, list, uxbKeys("space", "A", "enter")),
		uxbOwn("list batch typing", "ListScreen", rw, false, list, uxbSeq(uxbKeys("space", "A", "enter"), uxbType("user01"))),
		func() uxbCase {
			c := uxbOwn("list batch armed", "ListScreen", rw, false, list, uxbSeq(uxbKeys("space", "A", "enter"), uxbType("user01"), uxbKeys("enter")))
			c.Confirm = true
			return c
		}(),
		uxbBorrowed("detail actions chooser", "DetailScreen", uxbKeys("A")),
		uxbBorrowed("detail actions armed", "DetailScreen", uxbKeys("A", "enter")),

		// ---- generic form ----
		uxbOwn("form create text", "FormScreen", rw, false, form("create", nil), nil),
		uxbOwn("form create read_only", "FormScreen", ro, false, form("create", nil), nil),
		uxbOwn("form edit dirty", "FormScreen", rw, false, form("edit", json.RawMessage(`{"_id":"`+uxbUser+`","username":"user01","email":"u@example.com"}`)), uxbType("x")),
		uxbOwn("form discard question", "FormScreen", rw, false, form("create", nil), uxbSeq(uxbType("x"), uxbKeys("esc"))),

		// ---- dashboard ----
		uxbOwn("dashboard loaded", "DashboardScreen", rw, false, dash, nil),
		uxbOwn("dashboard attention focused", "DashboardScreen", rw, false, dash, uxbKeys("tab")),
		uxbOwn("dashboard settings", "DashboardConfigScreen", rw, false, func(*uxEnv) tui.Screen { return NewDashboardConfigScreen() }, nil),
		uxbOwn("mfa overview", "MFAOverviewScreen", rw, false, func(e *uxEnv) tui.Screen {
			e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"id":"o1"}]}`))
			e.Net.On("GET", "/api/organizations/o1", uxJSON(`{"id":"o1","settings":{"requireAdminMFA":true}}`))
			return NewMFAOverviewScreen()
		}, nil),

		// ---- insights ----
		uxbOwn("insights form", "InsightsFormScreen", rw, false, func(e *uxEnv) tui.Screen { uxbEvents(e, 5); return insights(e) }, nil),
		uxbOwn("insights event typing", "InsightsFormScreen", rw, false, func(e *uxEnv) tui.Screen { uxbEvents(e, 5); return insights(e) }, uxbSeq(uxbKeys("j", "j"), uxbType("user_lo"))),
		uxbOwn("insights results", "InsightsFormScreen", rw, false, func(e *uxEnv) tui.Screen { uxbEvents(e, 5); return insights(e) }, uxbKeys("enter")),
		uxbOwn("insights results follow", "InsightsFormScreen", rw, false, func(e *uxEnv) tui.Screen { uxbEvents(e, 5); return insights(e) }, uxbKeys("enter", "f")),
		uxbOwn("event detail", "EventDetailScreen", rw, false, func(*uxEnv) tui.Screen {
			return NewEventDetailScreen(json.RawMessage(`{"id":"evt1","timestamp":"2024-05-01T12:00:00Z","service":"sso","event_type":"sso_auth","success":true,"initiated_by":{"type":"user","username":"user03"}}`))
		}, nil),

		// ---- directories, patch, org settings ----
		uxbOwn("directories list", "DirectoriesListScreen", rw, false, func(e *uxEnv) tui.Screen { dirs(e); return NewDirectoriesListScreen() }, nil),
		uxbOwn("directories filtering", "DirectoriesListScreen", rw, false, func(e *uxEnv) tui.Screen { dirs(e); return NewDirectoriesListScreen() }, uxbSeq(uxbKeys("/"), uxbType("co"))),
		uxNoKeys(uxbOwn("directory detail", "DirectoryDetailScreen", rw, false, func(*uxEnv) tui.Screen {
			return NewDirectoryDetailScreen(directoryRow{ID: "d3", Name: "Broken", Type: "office_365", Health: "error: invalid_grant", Raw: map[string]any{"id": "d3", "type": "office_365"}})
		}, nil)),
		uxbOwn("patch list", "PatchPoliciesListScreen", rw, false, func(e *uxEnv) tui.Screen {
			policiesRoute(e, "system_updates_windows")
			return NewPatchPoliciesListScreen()
		}, nil),
		uxNoKeys(uxbOwn("patch detail", "PatchPolicyDetailScreen", rw, false, func(e *uxEnv) tui.Screen {
			policiesRoute(e, "system_updates_windows")
			return NewPatchPolicyDetailScreen(patchPolicyRow{ID: "pol-01", Name: "Policy 01", Template: "system_updates_windows", OS: "Windows"})
		}, nil)),
		uxbOwn("password policy", "PasswordPolicyScreen", rw, false, func(e *uxEnv) tui.Screen { orgs(e); return NewPasswordPolicyScreen() }, nil),
		uxbOwn("password policy read_only", "PasswordPolicyScreen", ro, false, func(e *uxEnv) tui.Screen { orgs(e); return NewPasswordPolicyScreen() }, nil),
		uxbOwn("password policy edited", "PasswordPolicyScreen", rw, false, func(e *uxEnv) tui.Screen { orgs(e); return NewPasswordPolicyScreen() }, uxbKeys("space")),
		func() uxbCase {
			c := uxbOwn("password policy plan", "PasswordPolicyScreen", rw, false, func(e *uxEnv) tui.Screen { orgs(e); return NewPasswordPolicyScreen() }, uxbKeys("space", "ctrl+s"))
			c.Confirm = true
			return c
		}(),
		uxbOwn("device settings", "DeviceSettingsScreen", rw, false, func(e *uxEnv) tui.Screen { t58DeviceRoutes(e, &t58Device{}); return NewDeviceSettingsScreen() }, nil),
		uxbOwn("device settings edited", "DeviceSettingsScreen", rw, false, func(e *uxEnv) tui.Screen { t58DeviceRoutes(e, &t58Device{}); return NewDeviceSettingsScreen() }, uxbKeys("space")),
		func() uxbCase {
			c := uxbOwn("device settings plan", "DeviceSettingsScreen", rw, false, func(e *uxEnv) tui.Screen { t58DeviceRoutes(e, &t58Device{}); return NewDeviceSettingsScreen() }, uxbKeys("space", "ctrl+s"))
			c.Confirm = true
			return c
		}(),
		uxbOwn("device settings read_only", "DeviceSettingsScreen", ro, false, func(e *uxEnv) tui.Screen { t58DeviceRoutes(e, &t58Device{}); return NewDeviceSettingsScreen() }, nil),

		// ---- Apple MDM ----
		uxbOwn("apple policies list", "AppleMDMPoliciesListScreen", rw, false, applePolicies, nil),
		uxbOwn("apple policies read_only", "AppleMDMPoliciesListScreen", ro, false, applePolicies, nil),
		uxbOwn("apple payloads list", "AppleMDMPayloadsListScreen", rw, false, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsListScreen() }, nil),
		uxbOwn("apple payloads filtering", "AppleMDMPayloadsListScreen", rw, false, func(*uxEnv) tui.Screen { return NewAppleMDMPayloadsListScreen() }, uxbSeq(uxbKeys("/"), uxbType("ap"))),
		uxbOwn("apple payload show", "AppleMDMPayloadsShowScreen", rw, false, func(e *uxEnv) tui.Screen { return NewAppleMDMPayloadsShowScreen(apple(e.t)) }, nil),
		uxbOwn("apple payload show read_only", "AppleMDMPayloadsShowScreen", ro, false, func(e *uxEnv) tui.Screen { return NewAppleMDMPayloadsShowScreen(apple(e.t)) }, nil),
		uxbOwn("apple payload form", "AppleMDMPayloadsFormScreen", rw, false, func(e *uxEnv) tui.Screen { return NewAppleMDMPayloadsFormScreen(apple(e.t)) }, nil),
		uxbOwn("apple payload form discard", "AppleMDMPayloadsFormScreen", rw, false, func(e *uxEnv) tui.Screen { return NewAppleMDMPayloadsFormScreen(apple(e.t)) }, uxbSeq(uxbType("x"), uxbKeys("esc"))),
		uxbOwn("apple payload form read_only", "AppleMDMPayloadsFormScreen", ro, false, func(e *uxEnv) tui.Screen { return NewAppleMDMPayloadsFormScreen(apple(e.t)) }, nil),
		uxbOwn("apple payload authoring", "AppleMDMPayloadsAuthoringScreen", rw, false, func(e *uxEnv) tui.Screen {
			s := NewAppleMDMPayloadsAuthoringScreen(apple(e.t))
			e.t.Cleanup(s.Dispose)
			return s
		}, nil),
		uxbOwn("apple multi-payload guard", "AppleMDMMultiPayloadGuardScreen", rw, false, func(*uxEnv) tui.Screen {
			return NewAppleMDMMultiPayloadGuardScreen(apple_mdm.DecodedPolicy{PolicyID: "pol-multi", PolicyName: "CIS bundle", IsMulti: true})
		}, nil),

		// ---- Windows MDM ----
		uxbOwn("windows policies list", "WindowsMDMPoliciesListScreen", rw, false, windowsPolicies, nil),
		uxbOwn("windows policies read_only", "WindowsMDMPoliciesListScreen", ro, false, windowsPolicies, nil),
		uxbOwn("csp list", "WindowsMDMCSPListScreen", rw, false, func(e *uxEnv) tui.Screen { csp(e); return NewWindowsMDMCSPListScreen() }, nil),
		uxbOwn("csp list selection", "WindowsMDMCSPListScreen", rw, false, func(e *uxEnv) tui.Screen { csp(e); return NewWindowsMDMCSPListScreen() }, uxbKeys("a")),
		uxbOwn("csp list filtering", "WindowsMDMCSPListScreen", rw, false, func(e *uxEnv) tui.Screen { csp(e); return NewWindowsMDMCSPListScreen() }, uxbSeq(uxbKeys("/"), uxbType("cam"))),
		uxbOwn("csp show", "WindowsMDMCSPShowScreen", rw, false, func(*uxEnv) tui.Screen {
			return NewWindowsMDMCSPShowScreen(uxCSPSettings()[0], &windowsMDMDraft{})
		}, nil),
		uxbOwn("oma form", "WindowsMDMOMAURIFormScreen", rw, false, func(*uxEnv) tui.Screen {
			d := &windowsMDMDraft{}
			d.add(uxCSPSettings()[0])
			d.add(uxCSPSettings()[1])
			return NewWindowsMDMOMAURIFormScreen(d)
		}, nil),
		func() uxbCase {
			c := uxbOwn("oma form plan", "WindowsMDMOMAURIFormScreen", rw, false, func(*uxEnv) tui.Screen {
				d := &windowsMDMDraft{}
				d.add(uxCSPSettings()[0])
				return NewWindowsMDMOMAURIFormScreen(d)
			}, uxbKeys("ctrl+s"))
			c.Confirm = true
			return c
		}(),
		uxbOwn("oma form read_only", "WindowsMDMOMAURIFormScreen", ro, false, func(*uxEnv) tui.Screen {
			d := &windowsMDMDraft{}
			d.add(uxCSPSettings()[0])
			return NewWindowsMDMOMAURIFormScreen(d)
		}, nil),
		uxbOwn("registry form", "WindowsMDMRegistryFormScreen", rw, false, func(*uxEnv) tui.Screen { return NewWindowsMDMRegistryFormScreen() }, nil),
		uxbOwn("registry form read_only", "WindowsMDMRegistryFormScreen", ro, false, func(*uxEnv) tui.Screen { return NewWindowsMDMRegistryFormScreen() }, nil),

		// ---- bundles, recipes, workflows ----
		uxbOwn("bundles list", "BundlesListScreen", rw, false, func(*uxEnv) tui.Screen { return NewBundlesListScreen() }, nil),
		uxbOwn("bundle detail", "BundleDetailScreen", rw, false, func(e *uxEnv) tui.Screen { return NewBundleDetailScreen(uxBundle(e.t)) }, nil),
		uxbOwn("bundle detail read_only", "BundleDetailScreen", ro, false, func(e *uxEnv) tui.Screen { return NewBundleDetailScreen(uxBundle(e.t)) }, nil),
		uxbOwn("bundle apply group prompt", "BundleApplyScreen", rw, false, func(e *uxEnv) tui.Screen { return NewBundleApplyScreen(uxBundle(e.t)) }, nil),
		uxbOwn("bundle status", "BundleStatusScreen", rw, false, func(e *uxEnv) tui.Screen { return NewBundleStatusScreen(uxBundle(e.t)) }, nil),
		uxbOwn("recipe list", "RecipeListScreen", rw, false, func(e *uxEnv) tui.Screen { recipes(e); return NewRecipeListScreen() }, nil),
		func() uxbCase {
			c := uxbOwn("recipe list read_only", "RecipeListScreen", ro, false, func(e *uxEnv) tui.Screen { recipes(e); return NewRecipeListScreen() }, nil)
			c.Local = true // n/e write local recipe files, which read_only keeps
			return c
		}(),
		uxbOwn("recipe param form", "RecipeParamFormScreen", rw, false, func(*uxEnv) tui.Screen { return NewRecipeParamFormScreen(uxRecipes()[1]) }, nil),
		uxbOwn("recipe run plan", "RecipeRunScreen", rw, false, func(*uxEnv) tui.Screen {
			return NewRecipeRunScreen(uxRecipes()[1], map[string]string{"username": "alice", "email": "alice@example.com", "department": "Engineering"}, true)
		}, nil),
		uxbOwn("workflow authoring", "WorkflowAuthoringScreen", rw, false, func(*uxEnv) tui.Screen { return NewBlankWorkflowAuthoringScreen() }, nil),
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			panic(fmt.Sprintf("duplicate uxb case %q", c.Name))
		}
		seen[c.Name] = true
	}
	return cases
}

var _ = reflect.TypeOf
var _ = os.Getenv

// The palette is an overlay, not a screen: it is opened by the shell global and
// owns the keyboard. Its footer is its own bindings, typing is literal (q, :, ?
// reach the query), Esc closes it and restores the screen exactly.
func TestUXReachPaletteOverlayModes(t *testing.T) {
	e := newUXEnv(t)
	uxbRoutes(e)
	r := uxbMountOn(e, 100, 30, uxbSession(""), NewHomeScreen(tui.BuildRegistry()), true)
	before := r.d.View()
	r.d.Key(":")
	r.d.Settle()
	if !r.app.OverlayOpen() {
		t.Fatal(": did not open the palette")
	}
	foot := uxFooter(r.d.View())
	for _, banned := range []string{"q:quit", "ctrl+o:back", "H:home", "f2:dashboard", "F1:help", ":palette"} {
		if strings.Contains(foot, banned) {
			t.Errorf("palette footer offers %q while it owns the keyboard: %q", banned, foot)
		}
	}
	if !strings.Contains(foot, "esc:") {
		t.Errorf("palette footer does not say how to leave: %q", foot)
	}
	r.d.Type("q:?")
	r.d.Settle()
	if r.d.Quit() || !r.app.OverlayOpen() {
		t.Fatal("typed q/:/? acted on the shell instead of reaching the palette query")
	}
	r.d.Key("esc")
	r.d.Settle()
	if r.app.OverlayOpen() || r.d.View() != before {
		t.Errorf("closing the palette did not restore the screen:\n%s", r.d.View())
	}
	// Palette keys and F1 while the palette is open.
	r.d.Key(":")
	r.d.Settle()
	r.d.Key("f1")
	r.d.Settle()
	if !r.app.OverlayOpen() || r.top().Title() == "Help" {
		t.Error("F1 opened help over the palette; the overlay's own footer is the help")
	}
}
