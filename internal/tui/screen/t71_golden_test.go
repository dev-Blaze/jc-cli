package screen

// T-7.1 final golden suite.
//
// Representative states of the migrated TUI, each rendered through the real
// tui.App at 80x24, 100x30 and 200x50. Unlike testdata/ux-before (baseline
// witnesses of the OLD behaviour, never compared and never rewritten), these
// ARE goldens: the test fails on any difference.
//
// Per state file in testdata/ux-final/:
//
//   - monochrome frames at every size (NO_COLOR: unicode glyphs, no colour),
//   - ASCII-glyph frames at every size for states marked ASCII,
//   - at 100x30 a style signature for dark and light TrueColor: the stripped
//     text must equal the monochrome frame (colour never changes layout or
//     words), and the colours and attributes used are recorded so a token
//     change shows in review.
//
// Every frame is also checked, before it is compared, for FIT and VISIBILITY
// (t71Check): clipping everything would not pass. Goldens are rewritten only
// deliberately:
//
//	UX_FINAL_REVIEWED=1 go test ./internal/tui/screen -run TestT71Golden -ux-final-update
//
// The flag is not -update: that rewrites ux-before, which is history.

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var t71UpdateFlag = flag.Bool("ux-final-update", false, "rewrite internal/tui/screen/testdata/ux-final goldens (also needs UX_FINAL_REVIEWED=1)")

func t71GoldenDir() string { return filepath.Join("testdata", "ux-final") }

// t71State is one golden state.
type t71State struct {
	Name, Note string
	Sizes      [][2]int // default uxSizes
	ASCII      bool     // also capture ASCII-glyph frames
	Want       []string // visible on screen at every size
	Focus      string   // when set, exactly one row carries the focus marker and contains this
	Profile    string   // the profile the header must name (default "ops")
	NoFooter   bool     // the footer row may be empty: a modal that owns its own keys and says so in its body
	Build      func(t *testing.T, e *uxEnv, w, h int) *uxbRig
}

// t71Opts describes how a state is mounted: the session, the screen, the
// operator's keys.
type t71Opts struct {
	Role, Profile, OrgID, Org string // session identity; Org is the name the lookup returns ("" = unverified)
	Root                      bool   // the screen is the root, not pushed on Home
	Routes                    func(e *uxEnv)
	Mk                        func(t *testing.T, e *uxEnv) tui.Screen
	Setup                     func(d *uxDriver)
}

func t71Build(o t71Opts) func(t *testing.T, e *uxEnv, w, h int) *uxbRig {
	return func(t *testing.T, e *uxEnv, w, h int) *uxbRig {
		// The first route registered for a path wins: a state's own routes go first.
		if o.Routes != nil {
			o.Routes(e)
		}
		if o.Org != "" {
			t71Org(e, o.Org)
		}
		uxbRoutes(e)
		var s tui.Screen
		if o.Mk != nil {
			s = o.Mk(t, e)
		} else {
			s = NewHomeScreen(tui.BuildRegistry())
		}
		profile, org := "ops", "org-1"
		if o.Profile != "" {
			profile = o.Profile
		}
		if o.OrgID != "" {
			org = o.OrgID
		}
		sess := session.New(session.Options{
			Profile: profile, OrgID: org, Role: o.Role, Fetcher: e.Net.Fetcher(),
			Hosts: t71Session(e, "").Hosts(), Lookup: t71Class,
		})
		if o.OrgID == "-" { // no org id at all
			sess = session.New(session.Options{Profile: profile, Role: o.Role, Fetcher: e.Net.Fetcher(), Hosts: t71Session(e, "").Hosts(), Lookup: t71Class})
		}
		r := uxbMountOn(e, w, h, sess, s, o.Root)
		if o.Setup != nil {
			o.Setup(r.d)
		}
		return r
	}
}

// t71Class mirrors internal/cmd/classifications.go for the paths the goldens
// reach (screen cannot import cmd); TestT71ClassMirrorsManifest pins the
// entries that differ from the default.
func t71Class(p string) (string, bool) {
	if strings.HasSuffix(p, " create") || strings.HasSuffix(p, " update") || strings.HasSuffix(p, " create-policy") {
		return "mutating", true
	}
	return "destructive", true
}

func t71Users(t *testing.T, e *uxEnv) tui.Screen { return NewListScreen(uxEntry(t, "users")) }
func t71Detail(t *testing.T, e *uxEnv) tui.Screen {
	return NewDetailScreen(uxEntry(t, "users"), uxbUser, "user01")
}

// t71Mixed makes user02 deletable and user03 refuse, so a batch ends mixed.
func t71Mixed(e *uxEnv) {
	e.Net.On("DELETE", "/api/systemusers/5f1b2c3d4e5f6a7b8c000002", uxJSON(`{}`))
	e.Net.On("DELETE", "/api/systemusers/5f1b2c3d4e5f6a7b8c000003", uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture"}`))
}

// t71Phrase types whatever the open plan asks to be typed.
func t71Phrase(d *uxDriver) {
	if m := guardPhraseRe.FindStringSubmatch(d.View()); m != nil {
		d.Type(m[1])
	}
}

// uxbSeq runs steps in order, settling between keys.
func t71Keys(keys ...string) func(*uxDriver) { return uxbKeys(keys...) }

var t71PinScope = config.PinScope{Profile: "ops", OrgID: "org-1", Region: "us"}

func t71Pins(t *testing.T) {
	uxSwap(t, &pinLoader, func(config.PinScope) ([]config.Pin, error) {
		return []config.Pin{
			config.ResourcePin("users"),
			config.QueryPin(t71PinScope, "users", "Engineering by name", "", []config.PinFilter{{Field: "department", Op: "eq", Value: "Engineering"}}, "-username"),
		}, nil
	})
}

func t71States() []t71State {
	devices := func(t *testing.T, e *uxEnv) tui.Screen { return NewListScreen(uxEntry(t, "devices")) }
	long := "Northwind Traders International Holdings (EMEA) — Shared Services & Enterprise Directory Operations"
	return []t71State{
		{Name: "home", Note: "Home grid, verified org name, focus on the first row", ASCII: true,
			Want: []string{"Acme Corp", "Active Directory"}, Focus: "Active Directory",
			Build: t71Build(t71Opts{Root: true, Org: "Acme Corp"})},
		{Name: "home-filter", Note: "Home filter typed: single column, literal j/k/q", Want: []string{"po"},
			Build: t71Build(t71Opts{Root: true, Org: "Acme Corp", Setup: uxbSeq(uxbKeys("/"), uxbType("po"))})},
		{Name: "home-pinned", Note: "Pinned row (resource and saved query) focused", Want: []string{"Pinned", "Engineering by name"},
			Build: func(t *testing.T, e *uxEnv, w, h int) *uxbRig {
				t71Pins(t)
				return t71Build(t71Opts{Root: true, Org: "Acme Corp", Setup: uxbKeys("up", "l")})(t, e, w, h)
			}},
		{Name: "list-pinned-query", Note: "The saved query reopened from Pinned: chip, sort and rows come back", ASCII: true,
			Want: []string{"department", "Engineering", "user01"},
			Build: func(t *testing.T, e *uxEnv, w, h int) *uxbRig {
				t71Pins(t)
				return t71Build(t71Opts{Root: true, Org: "Acme Corp", Setup: uxbKeys("up", "l", "enter")})(t, e, w, h)
			}},
		{Name: "list-users", Note: "Generic list, focus on the CJK/long-email row", ASCII: true,
			Want: []string{"Users", "user01", "Acme Corp"}, Focus: "user03",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbKeys("j", "j")})},
		{Name: "list-users-bottom", Note: "Focus at the last loaded row", Want: []string{"Users"}, Focus: "user60",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbKeys("G")})},
		{Name: "list-users-read-only", Note: "READ-ONLY profile: no create, no batch actions advertised", Want: []string{"READ-ONLY", "user01"}, Focus: "user01",
			Build: t71Build(t71Opts{Role: "read_only", Org: "Acme Corp", Mk: t71Users})},
		{Name: "list-filter-typing", Note: "Filter prompt with a typed expression; keys are literal", Want: []string{"department"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbSeq(uxbKeys("/"), uxbType("department=Engineering"))})},
		{Name: "list-all-fields", Note: "All-fields toggle: columns scroll horizontally, first column stays", Want: []string{"user01"}, Focus: "user01",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbKeys("a")})},
		{Name: "list-failed-api", Note: "403 from the API: an error panel with the cause and a retry key, not an empty list", ASCII: true,
			Want: []string{"403"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Routes: func(e *uxEnv) {
				e.Net.On("GET", "/api/systemusers", uxStatus(http.StatusForbidden, `{"message":"forbidden by fixture"}`))
			}})},
		{Name: "list-unconfigured-404", Note: "A known integration that is not set up says so by name", Want: []string{"not configured"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen { return NewDirectoriesListScreen() }})},
		{Name: "list-stacked", Note: "Two stacked lists (Users, then Devices): the trail names both, the top one has focus", Want: []string{"Users", "Devices", "host-01"}, Focus: "host-01",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: func(d *uxDriver) {
				d.Send(tui.PushScreenMsg{Screen: NewListScreen(uxEntry(d.t, "devices"))})
				d.Settle()
			}})},
		{Name: "list-marked", Note: "One row marked: the mark is independent of the focus marker", Want: []string{"1 marked"}, Focus: "user01",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbKeys("space")})},
		{Name: "bulk-plan-typed", Note: "Three marked users: one aggregate delete plan; the phrase asked for is typed before enter", ASCII: true,
			Want: []string{"3 marked", "delete 3 users"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Routes: t71Mixed, Setup: func(d *uxDriver) {
				uxbKeys("space", "j", "space", "j", "space", "A", "enter")(d)
				t71Phrase(d)
			}})},
		{Name: "bulk-results-mixed", Note: "Two deleted, one refused: per-row outcomes, failed row stays marked, nothing re-runs", ASCII: true,
			Want: []string{"2 of 3 deleted", "FAILED", "user03"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Routes: t71Mixed, Setup: func(d *uxDriver) {
				uxbKeys("space", "j", "space", "j", "space", "A", "enter")(d)
				t71Phrase(d)
				uxbKeys("enter", "y")(d)
			}})},
		{Name: "detail-user", Note: "Detail, Fields tab: identity, status, security groups", ASCII: true,
			Want:  []string{"user01", "Identity", "e:edit", "D:delete"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail})},
		{Name: "detail-user-all-fields", Note: "Detail with the raw (all fields) view", Want: []string{"user01"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbKeys("a")})},
		{Name: "detail-associations", Note: "Associations tab: names first, IDs secondary, counts", Want: []string{"Associations"}, Focus: "",
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbKeys("tab")})},
		{Name: "detail-read-only", Note: "READ-ONLY detail: no edit or delete advertised", Want: []string{"READ-ONLY", "user01"},
			Build: t71Build(t71Opts{Role: "read_only", Org: "Acme Corp", Mk: t71Detail})},
		{Name: "detail-failed", Note: "Detail fetch fails (404): error panel with the object and a retry", Want: []string{"404"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Routes: func(e *uxEnv) {
				e.Net.On("GET", "/api/systemusers/"+uxbUser, uxStatus(http.StatusNotFound, `{"message":"gone by fixture"}`))
			}})},
		{Name: "detail-delete-empty", Note: "Typed-name delete: the plan, the target and the empty prompt", ASCII: true,
			Want:  []string{"Delete", "user01", "destructive"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbKeys("D")})},
		{Name: "detail-delete-partial", Note: "Name typed so far (user0): the decision stays visible and enter does not arm yet", ASCII: true,
			Want:  []string{"user01", "destructive"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbSeq(uxbKeys("D"), uxbType("user0"))})},
		{Name: "detail-delete-full", Note: "Full name typed: enter is advertised", ASCII: true,
			Want:  []string{"user01", "enter"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbSeq(uxbKeys("D"), uxbType("user01"))})},
		{Name: "detail-delete-mismatch", Note: "Wrong name of the same length, then enter: the text typed stays visible and 'does not match' is said", ASCII: true,
			Want:  []string{"Typed (6 characters): [user0X]", "does not match"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbSeq(uxbKeys("D"), uxbType("user0X"), uxbKeys("enter"))})},
		{Name: "detail-delete-armed", Note: "Name accepted: y confirms, n/esc cancels", ASCII: true,
			Want:  []string{"y: confirm"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Detail, Setup: uxbSeq(uxbKeys("D"), uxbType("user01"), uxbKeys("enter"))})},
		{Name: "form-create-user", Note: "Create form: required fields first, focus visible", Want: []string{"New user"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen { return NewFormScreen(uxEntry(t, "users"), "create", nil) }})},
		{Name: "form-validation", Note: "Submit with nothing typed: every problem listed inline at once, first error focused", ASCII: true,
			Want:  []string{"required"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen { return NewFormScreen(uxEntry(t, "users"), "create", nil) }, Setup: uxbKeys("ctrl+s")})},
		{Name: "help-over-list", Note: "F1 over a list: contextual groups first, then the shell's", Want: []string{"Help"}, NoFooter: true,
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: t71Users, Setup: uxbKeys("f1")})},
		{Name: "palette", Note: "Command palette open with a query; typed letters are literal", Want: []string{"us"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Root: true, Setup: uxbSeq(uxbKeys(":"), uxbType("us"))})},
		{Name: "dashboard", Note: "Dashboard, loaded (relative dates and weekday labels normalised)", Want: []string{"Organization Dashboard"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen { return NewDashboardScreen() }})},
		{Name: "insights-results", Note: "Directory Insights results with the shell around them", Want: []string{"Directory Insights"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				uxbEvents(e, 12)
				return NewInsightsFormScreen(uxEntry(t, "insights"))
			}, Setup: uxbKeys("enter")})},
		{Name: "event-detail", Note: "One event: bounded, scrollable, copy and explain keys", Want: []string{"sso_auth"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				return NewEventDetailScreen([]byte(`{"id":"evt1","timestamp":"2024-05-01T12:00:00Z","service":"sso","event_type":"sso_auth","success":true,"initiated_by":{"type":"user","username":"user03"}}`))
			}})},
		{Name: "apple-payload-form", Note: "Apple payload form: net-sized window, section headers count as two rows", Want: []string{"Payload"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				p, _ := uxAppleBuild(t)
				return NewAppleMDMPayloadsFormScreen(p)
			}})},
		{Name: "windows-oma-plan", Note: "Windows OMA-URI policy: the plan and its target before any write", Want: []string{"create-policy (mutating)", "Command"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				d := &windowsMDMDraft{}
				d.add(uxCSPSettings()[0])
				return NewWindowsMDMOMAURIFormScreen(d)
			}, Setup: uxbKeys("ctrl+s")})},
		{Name: "bundles-list", Note: "Baseline bundles through the shared picker", Want: []string{"Bundles"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen { return NewBundlesListScreen() }})},
		{Name: "recipe-list", Note: "Recipes with a long description cut by cells", Want: []string{"onboard-user"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				all := uxRecipes()
				uxSwap(t, &recipeLoader, func() ([]*recipe.Recipe, error) { return all, nil })
				uxSwap(t, &builtInLoader, func() ([]*recipe.Recipe, error) { return all[:1], nil })
				return NewRecipeListScreen()
			}})},
		{Name: "csp-list", Note: "CSP catalog from a checked-in synthetic snapshot", Want: []string{"Setting00"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: func(t *testing.T, e *uxEnv) tui.Screen {
				uxSwap(t, &windowsCSPCatalogLoader, func() ([]windows_mdm.Setting, string, error) { return uxCSPSettings(), "fixture", nil })
				return NewWindowsMDMCSPListScreen()
			}})},
		{Name: "header-no-org-long-profile", Note: "No org id, no lookup answer, long profile, READ-ONLY, long breadcrumb: identity wins, the trail shortens",
			ASCII: true, Want: []string{"unknown", "READ-ONLY"}, Profile: "production-emea",
			Build: t71Build(t71Opts{Role: "read_only", OrgID: "-", Profile: "production-emea-shared-services-administrators", Mk: t71Users,
				Routes: func(e *uxEnv) { e.Net.On("GET", "/api/organizations", uxStatus(http.StatusInternalServerError, `{}`)) }})},
		{Name: "header-long-org-name", Note: "A long verified organization name with CJK and punctuation", Want: []string{"Northwind"},
			Build: t71Build(t71Opts{Org: long, Mk: t71Detail})},
		{Name: "devices-stacked-detail", Note: "Devices list then a device row opened: trail and focus after a drill-down", Want: []string{"host-01"},
			Build: t71Build(t71Opts{Org: "Acme Corp", Mk: devices, Setup: uxbKeys("enter")})},
		{Name: "tiny", Note: "A genuinely tiny terminal after the app has been sized: chrome shrinks, nothing overflows", Sizes: [][2]int{{20, 6}, {40, 10}},
			Build: t71Build(t71Opts{Org: "Acme Corp", Root: true})},
	}
}

// ---------------------------------------------------------------------------
// Capture
// ---------------------------------------------------------------------------

var (
	t71SGRRe   = regexp.MustCompile("\x1b\\[([0-9;]*)m")
	t71ColorRe = regexp.MustCompile(`^(38|48);2;(\d+);(\d+);(\d+)$`)
)

// t71Palette summarises the colours and attributes a frame uses.
func t71Palette(view string) string {
	fg, bg, attrs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range t71SGRRe.FindAllStringSubmatch(view, -1) {
		p := m[1]
		if p == "" || p == "0" {
			continue
		}
		parts := strings.Split(p, ";")
		for i := 0; i < len(parts); i++ {
			if parts[i] == "38" || parts[i] == "48" {
				if i+4 < len(parts)+0 && parts[i+1] == "2" {
					c := fmt.Sprintf("#%02x%02x%02x", atoi(parts[i+2]), atoi(parts[i+3]), atoi(parts[i+4]))
					if parts[i] == "38" {
						fg[c] = true
					} else {
						bg[c] = true
					}
					i += 4
					continue
				}
				if i+2 < len(parts)+0 && parts[i+1] == "5" {
					c := "ansi256:" + parts[i+2]
					if parts[i] == "38" {
						fg[c] = true
					} else {
						bg[c] = true
					}
					i += 2
					continue
				}
			}
			switch parts[i] {
			case "1":
				attrs["bold"] = true
			case "2":
				attrs["faint"] = true
			case "3":
				attrs["italic"] = true
			case "4":
				attrs["underline"] = true
			case "7":
				attrs["reverse"] = true
			case "9":
				attrs["strike"] = true
			}
		}
	}
	keys := func(m map[string]bool) string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		if len(out) == 0 {
			return "-"
		}
		return strings.Join(out, " ")
	}
	return fmt.Sprintf("fg: %s\n    bg: %s\n    attrs: %s", keys(fg), keys(bg), keys(attrs))
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// t71With applies a look for fn only.
func t71With(l t71Look, fn func()) {
	defer t71Apply(l)()
	fn()
}

// t71Capture renders one state and returns the golden text. Semantic and fit
// failures are reported on t.
func t71Capture(t *testing.T, st t71State) (string, string) {
	t.Helper()
	e := newUXEnv(t)
	e.NormAges = true
	var b uxBuf
	b.f("# state: %s\n# witnesses: %s\n# golden: compared strictly; rewrite only with UX_FINAL_REVIEWED=1 -ux-final-update after review\n\n", st.Name, st.Note)
	sizes := st.Sizes
	if len(sizes) == 0 {
		sizes = uxSizes
	}
	mono := map[[2]int]string{} // stripped text per size, for the colour check
	var sig strings.Builder
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		t71With(t71Mono, func() {
			r := st.Build(t, e, w, h)
			t71CheckState(t, st, r, w, h)
			uxSection(&b, e, r.d, w, h, "-", "mono")
			mono[sz] = t71Plain(r.d.View())
		})
		if st.ASCII {
			t71With(t71ASCII, func() {
				r := st.Build(t, e, w, h)
				t71CheckState(t, st, r, w, h)
				uxSection(&b, e, r.d, w, h, "-", "ascii-glyphs")
			})
		}
	}
	// Dark and light TrueColor at 100x30: same words, recorded palette.
	if _, ok := mono[[2]int{100, 30}]; ok {
		pal := map[string]string{}
		for _, l := range []t71Look{t71Dark, t71Light} {
			l := l
			t71With(l, func() {
				r := st.Build(t, e, 100, 30)
				view := r.d.View()
				if got := t71Plain(view); got != mono[[2]int{100, 30}] {
					t.Errorf("%s: %s text differs from monochrome:\n%s", st.Name, l.Name, uxFirstDiff(mono[[2]int{100, 30}], got))
				}
				pal[l.Name] = t71Palette(view)
			})
		}
		fmt.Fprintf(&sig, "## style signature 100x30 (stripped text equals mono: checked)\n  dark:\n    %s\n  light:\n    %s\n  differ: %t\n\n", pal["dark"], pal["light"], pal["dark"] != pal["light"])
		b.f("%s", sig.String())
	}
	b.f("## side-effects (recorded fakes)\n")
	seen := map[string]int{}
	var order []string
	for _, s := range e.Log.Entries() {
		s = t71EffectKey(s)
		if seen[s] == 0 {
			order = append(order, s)
		}
		seen[s]++
	}
	for _, s := range order {
		b.f("%s\n", s)
	}
	return b.String(), sig.String()
}

// t71EffectKey keeps the side-effect list stable: a request is a request, however often a screen repeats it.
func t71EffectKey(s string) string { return s }

// t71Plain is the frame text with styling removed, as the terminal shows it.
func t71Plain(view string) string {
	lines := strings.Split(ansi.Strip(view), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(uxNormalise(lines[i]), " ")
	}
	return strings.Join(lines, "\n")
}

// t71CheckState is t71Check plus the state's own expectations.
func t71CheckState(t *testing.T, st t71State, r *uxbRig, w, h int) {
	t.Helper()
	if st.Profile != "" {
		t71ExpectProfile = st.Profile
		defer func() { t71ExpectProfile = "ops" }()
	}
	if st.NoFooter {
		t71EmptyFooterOK = true
		defer func() { t71EmptyFooterOK = false }()
	}
	t71Check(t, fmt.Sprintf("%s %dx%d", st.Name, w, h), r, w, h, t71WantFor(st, w)...)
	if st.Focus != "" {
		f := t71Split(r.d.View())
		got := t71FocusLines(f)
		if len(got) != 1 || !strings.Contains(got[0], st.Focus) {
			t.Errorf("%s %dx%d: focus rows %q, want exactly one containing %q", st.Name, w, h, got, st.Focus)
		}
	}
}

// t71WantFor drops expectations that cannot fit a very narrow terminal.
func t71WantFor(st t71State, w int) []string {
	if w >= 60 {
		return st.Want
	}
	return nil
}

func t71Digest(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.Base(f), len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func t71CheckGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(t71GoldenDir(), name)
	if *t71UpdateFlag {
		if os.Getenv("UX_FINAL_REVIEWED") != "1" {
			t.Fatalf("refusing to rewrite %s: set UX_FINAL_REVIEWED=1 after reviewing the rendered frames", path)
		}
		if filepath.Base(t71GoldenDir()) != "ux-final" {
			t.Fatalf("refusing to write outside testdata/ux-final: %s", path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden %s: review the frames, then UX_FINAL_REVIEWED=1 go test ./internal/tui/screen -run TestT71Golden -ux-final-update", path)
	}
	if string(want) != got {
		t.Errorf("golden %s differs from the render (review it; update only deliberately):\n%s", path, uxFirstDiff(string(want), got))
	}
}

// Every state renders deterministically (twice, byte for byte), passes FIT and
// VISIBILITY at every size, and matches its golden.
func TestT71Golden(t *testing.T) {
	// Each snapshot selects its own glyph mode, independent of the caller's shell.
	t.Setenv("JC_TUI_ASCII", "")
	states := t71States()
	if len(states) < 30 {
		t.Fatalf("only %d golden states", len(states))
	}
	seen := map[string]bool{}
	differ := 0
	for _, st := range states {
		if seen[st.Name] {
			t.Fatalf("duplicate state %q", st.Name)
		}
		seen[st.Name] = true
		st := st
		t.Run(st.Name, func(t *testing.T) {
			got, sig := t71Capture(t, st)
			again, _ := t71Capture(t, st)
			if got != again {
				t.Fatalf("state %s is not deterministic:\n%s", st.Name, uxFirstDiff(got, again))
			}
			if strings.Contains(sig, "differ: true") {
				differ++
			}
			t71CheckGolden(t, st.Name+".txt", got)
		})
	}
	if t.Failed() {
		return
	}
	// Adaptive tokens must show: dark and light differ in most states that use colour.
	if differ < len(states)/2 {
		t.Errorf("dark and light palettes differ in only %d of %d states; the adaptive tokens are not reaching the frames", differ, len(states))
	}
	// No stale golden files.
	files, _ := filepath.Glob(filepath.Join(t71GoldenDir(), "*.txt"))
	for _, f := range files {
		if base := strings.TrimSuffix(filepath.Base(f), ".txt"); !seen[base] {
			t.Errorf("stale golden %s: no such state", f)
		}
	}
}

// The ux-before witnesses are history. They are never rewritten by this
// suite; this digest turns an accidental `-update` over them into a failure.
// Change the digest only together with a reviewed, intended change to them.
const t71BeforeDigest = "4979b847e9a19cfc027c41dabf48b3826f3ad27315ec312cb558bbb1da4bdc71"

func TestT71BeforeWitnessesAreHistory(t *testing.T) {
	if got := t71Digest(filepath.Join("testdata", "ux-before")); got != t71BeforeDigest {
		t.Fatalf("testdata/ux-before changed (digest %s). Those files are the pre-migration baseline; restore them with git.", got)
	}
}

var _ = tea.KeyMsg{}

// TestT71ClassMirrorsManifest keeps the fixture's lookup honest: creating a
// Windows policy is mutating in production, so its plan has no typed phrase.
func TestT71ClassMirrorsManifest(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "cmd", "classifications.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"jc windows-mdm oma-uri create-policy", "jc users create", "jc users update"} {
		if !regexp.MustCompile(`"` + path + `":\s+ClassMutating`).Match(src) {
			t.Errorf("%q is no longer ClassMutating in classifications.go; update t71Class", path)
		}
		if c, _ := t71Class(path); c != "mutating" {
			t.Errorf("t71Class(%q) = %q", path, c)
		}
	}
	if !regexp.MustCompile(`"jc users delete":\s+ClassDestructive`).Match(src) {
		t.Error("jc users delete is no longer ClassDestructive")
	}
}
