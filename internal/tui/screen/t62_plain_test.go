package screen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// t62Spinners returns every spinner.Model held by a screen, including unexported fields.
func t62Spinners(v any) []spinner.Model {
	var out []spinner.Model
	rv := reflect.ValueOf(v).Elem()
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		if f.Type() == reflect.TypeOf(spinner.Model{}) {
			p := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr()))
			out = append(out, p.Elem().Interface().(spinner.Model))
		}
	}
	return out
}

// In plain mode every screen is built with a one-frame spinner.
func TestT62PlainModeScreensHaveStaticSpinners(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	isolateBundlesDirScreen(t)
	entry := testEntries()[0]
	screens := map[string]any{
		"list":             NewListScreen(entry),
		"detail":           NewDetailScreen(entry, "id1", "name"),
		"form":             NewFormScreen(entry, "create", nil),
		"event detail":     NewEventDetailScreen([]byte(`{"id":"1"}`)),
		"insights":         NewInsightsFormScreen(testInsightsEntry()),
		"dashboard":        NewDashboardScreen(),
		"password policy":  NewPasswordPolicyScreen(),
		"device settings":  NewDeviceSettingsScreen(),
		"mfa":              NewMFAOverviewScreen(),
		"directories":      NewDirectoriesListScreen(),
		"patch":            NewPatchPoliciesListScreen(),
		"patch detail":     NewPatchPolicyDetailScreen(patchPolicyRow{ID: "p"}),
		"windows policies": NewWindowsMDMPoliciesListScreen(),
		"windows csp":      NewWindowsMDMCSPListScreen(),
		"windows oma":      NewWindowsMDMOMAURIFormScreen(&windowsMDMDraft{}),
		"windows registry": NewWindowsMDMRegistryFormScreen(),
		"recipe run":       NewRecipeRunScreen(&recipe.Recipe{Name: "r"}, nil, true),
	}
	for name, s := range screens {
		sps := t62Spinners(s)
		if len(sps) == 0 {
			t.Errorf("%s: no spinner found (field renamed?)", name)
		}
		for _, sp := range sps {
			if len(sp.Spinner.Frames) != 1 {
				t.Errorf("%s: plain spinner has %d frames, want 1 static", name, len(sp.Spinner.Frames))
			}
		}
	}
}

// The ticks themselves are gated, not just the glyphs.
func TestT62PlainModeStartsNoTicks(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	f := NewInsightsFormScreen(testInsightsEntry())
	if f.tick() != nil {
		t.Fatal("insights tick started in plain mode")
	}
	l := NewListScreen(testEntries()[0])
	if l.tick() != nil {
		t.Fatal("list tick started in plain mode")
	}
}

// Source guard: every spinner in a screen goes through style.PlainSpinner and
// style.SpinTick, so no screen can animate in plain mode by forgetting.
func TestT62ScreensNeverBypassPlainSpinnerHelpers(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr: // <something>.spinner.Tick
				if inner, ok := x.X.(*ast.SelectorExpr); ok && x.Sel.Name == "Tick" && inner.Sel.Name == "spinner" {
					t.Errorf("%s: use style.SpinTick, not .spinner.Tick", fset.Position(x.Pos()))
				}
			case *ast.AssignStmt: // <model>.Spinner = <glyphs>
				for i, l := range x.Lhs {
					sel, ok := l.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Spinner" || len(x.Lhs) != len(x.Rhs) {
						continue
					}
					var fn *ast.SelectorExpr
					if call, ok := x.Rhs[i].(*ast.CallExpr); ok {
						fn, _ = call.Fun.(*ast.SelectorExpr)
					}
					if fn == nil || fn.Sel.Name != "PlainSpinner" {
						t.Errorf("%s: wrap the spinner in style.PlainSpinner", fset.Position(x.Pos()))
					}
				}
			}
			return true
		})
	}
}

// A busy screen draws the same text on every frame in plain mode and no
// braille spinner glyph.
func TestT62PlainModeBusyViewsDoNotAnimate(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	entry := testEntries()[0]
	screens := map[string]tea.Model{
		"detail":           NewDetailScreen(entry, "id1", "name"),
		"dashboard":        NewDashboardScreen(),
		"password policy":  NewPasswordPolicyScreen(),
		"device settings":  NewDeviceSettingsScreen(),
		"mfa":              NewMFAOverviewScreen(),
		"directories":      NewDirectoriesListScreen(),
		"patch":            NewPatchPoliciesListScreen(),
		"windows policies": NewWindowsMDMPoliciesListScreen(),
		"windows csp":      NewWindowsMDMCSPListScreen(),
	}
	for name, s := range screens {
		s.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
		a := ansi.Strip(s.View())
		// Screens that draw spinner.View() have no frame counter: their spinner
		// is static by construction (the test above).
		if fr := reflect.ValueOf(s).Elem().FieldByName("frame"); fr.IsValid() {
			fr = reflect.NewAt(fr.Type(), unsafe.Pointer(fr.UnsafeAddr())).Elem()
			fr.SetInt(7)
			if b := ansi.Strip(s.View()); a != b {
				t.Errorf("%s: view changes with the frame in plain mode:\n%s\n---\n%s", name, a, b)
			}
		}
		for _, r := range a {
			if r >= 0x2800 && r <= 0x28FF {
				t.Errorf("%s: braille spinner glyph %q in plain mode", name, r)
				break
			}
		}
	}
}
