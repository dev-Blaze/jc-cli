package screen

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// t62Rig is one picker screen with 40 rows at 90x12, so it must scroll.
type t62Rig struct {
	name  string
	s     tea.Model
	sel   func() string  // identity of the focused row, "" when none
	row   *regexp.Regexp // matches a data row line, never a heading or header
	pre   func()         // puts the screen in a state where it ignores the pointer
	reset func()         // undoes pre
}

func t62Names(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%03d", prefix, i)
	}
	return out
}

func t62Rigs(t *testing.T) []t62Rig {
	t.Helper()
	var rigs []t62Rig

	// Apple payload catalog (embedded, local).
	ap := NewAppleMDMPayloadsListScreen()
	ap.Init()
	rigs = append(rigs, t62Rig{name: "apple payloads", s: ap, row: regexp.MustCompile(`com\.apple\.`),
		sel: func() string { p, _ := ap.list.Selected(); return p.Type }})

	// Apple policies.
	apl := NewAppleMDMPoliciesListScreen()
	var arows []policyRow
	for i, n := range t62Names("apol", 40) {
		arows = append(arows, policyRow{ID: fmt.Sprintf("a%d", i), Name: n, Template: "custom_configuration_profile_mac"})
	}
	apl.Update(loadPoliciesMsg{gen: apl.loadGen, policies: arows})
	rigs = append(rigs, t62Rig{name: "apple policies", s: apl, row: regexp.MustCompile(`apol\d{3}`),
		sel: func() string { p, _ := apl.list.Selected(); return p.Name },
		pre: func() { apl.drilling = true }, reset: func() { apl.drilling = false }})

	// Windows policies.
	wp := NewWindowsMDMPoliciesListScreen()
	var wrows []windowsPolicyRow
	for i, n := range t62Names("wpol", 40) {
		wrows = append(wrows, windowsPolicyRow{ID: fmt.Sprintf("w%d", i), Name: n, Template: windows_mdm.TemplateNameRegistry})
	}
	wp.Update(loadWindowsPoliciesMsg{policies: wrows})
	rigs = append(rigs, t62Rig{name: "windows policies", s: wp, row: regexp.MustCompile(`wpol\d{3}`),
		sel: func() string { p, _ := wp.list.Selected(); return p.Name },
		pre: func() { wp.drilling = true }, reset: func() { wp.drilling = false }})

	// Windows CSP catalog.
	csp := NewWindowsMDMCSPListScreen()
	var settings []windows_mdm.Setting
	for _, n := range t62Names("Setting", 40) {
		settings = append(settings, windows_mdm.Setting{Area: "Area", Name: n, URI: "./Device/Vendor/MSFT/Policy/Config/Area/" + n, Scope: "device", Format: "int"})
	}
	csp.Update(loadCatalogMsg{settings: settings, snapshot: "test"})
	rigs = append(rigs, t62Rig{name: "windows csp", s: csp, row: regexp.MustCompile(`^[^A-Za-z]*Area/Setting\d{3}`),
		sel: func() string { x, _ := csp.list.Selected(); return x.Name },
		pre: func() { csp.loading = true }, reset: func() { csp.loading = false }})

	// Directories.
	dir := NewDirectoriesListScreen()
	var drows []directoryRow
	for i, n := range t62Names("dir", 40) {
		drows = append(drows, directoryRow{ID: fmt.Sprintf("d%d", i), Name: n, Type: "g_suite", Health: directoryHealthOK})
	}
	dir.Update(loadDirectoriesMsg{rows: drows})
	rigs = append(rigs, t62Rig{name: "directories", s: dir, row: regexp.MustCompile(`dir\d{3}`),
		sel: func() string { r, _ := dir.list.Selected(); return r.Name },
		pre: func() { dir.loading = true }, reset: func() { dir.loading = false }})

	// Patch policies, grouped under OS headings.
	pp := NewPatchPoliciesListScreen()
	var prows []patchPolicyRow
	for i, n := range t62Names("patch", 40) {
		prows = append(prows, patchPolicyRow{ID: fmt.Sprintf("p%d", i), Name: n, Template: "t", OS: []string{"macOS", "Windows", "iOS", "Linux"}[i/10]})
	}
	pp.Update(loadPatchPoliciesMsg{rows: prows})
	rigs = append(rigs, t62Rig{name: "patch grouped", s: pp, row: regexp.MustCompile(`patch\d{3}`),
		sel: func() string { r, _ := pp.list.Selected(); return r.Name },
		pre: func() { pp.loading = true }, reset: func() { pp.loading = false }})

	// System Insights table picker.
	tp := NewTablePickerScreen(tui.ResourceEntry{}, t62Names("table_", 40))
	rigs = append(rigs, t62Rig{name: "table picker", s: tp, row: regexp.MustCompile(`table_\d{3}`),
		sel: func() string { n, _ := tp.list.Selected(); return n }})

	// Recipes.
	var recs []*recipe.Recipe
	for _, n := range t62Names("recipe-", 40) {
		recs = append(recs, &recipe.Recipe{Name: n, Steps: []recipe.Step{{Name: "s", Command: "users list"}}})
	}
	withRecipeLoaders(t, recs, recs)
	rl := NewRecipeListScreen()
	rl.loadRecipes()
	rigs = append(rigs, t62Rig{name: "recipes", s: rl, row: regexp.MustCompile(`recipe-\d{3}`),
		sel: func() string { r, _ := rl.pl.Selected(); return r.Name },
		pre: func() { rl.confirmPrompt = "Save a copy? [y/N]" }, reset: func() { rl.confirmPrompt = "" }})

	// Bundles: the builtins, plus enough fakes to scroll.
	isolateBundlesDirScreen(t)
	bl := NewBundlesListScreen()
	var bs []*bundle.Bundle
	for _, n := range t62Names("bundle-", 40) {
		bs = append(bs, &bundle.Bundle{Name: n, Version: "1"})
	}
	bl.items = bs
	bl.pl.SetItems(bs)
	rigs = append(rigs, t62Rig{name: "bundles", s: bl, row: regexp.MustCompile(`bundle-\d{3}`),
		sel: func() string { b, _ := bl.pl.Selected(); return b.Name }})
	return rigs
}

func t62Lines(s tea.Model) []string {
	return strings.Split(strings.TrimRight(ansi.Strip(s.View()), "\n"), "\n")
}

func TestT62PickerScreensWheelAndClickScrolledOffsets(t *testing.T) {
	for _, r := range t62Rigs(t) {
		t.Run(r.name, func(t *testing.T) {
			r.s.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
			r.s.View()
			first := r.sel()
			if first == "" {
				t.Fatal("nothing focused")
			}
			for i := 0; i < 8; i++ {
				m, cmd := r.s.Update(t62Wheel(true))
				if cmd != nil || m != r.s {
					t.Fatalf("wheel returned a command or another model")
				}
				r.s.View()
			}
			scrolled := r.sel()
			if scrolled == first || strings.Contains(strings.Join(t62Lines(r.s), "\n"), first) {
				t.Fatalf("did not scroll: first %s still shown or selection %s unchanged", first, scrolled)
			}
			r.s.Update(t62Wheel(false))
			if r.sel() == scrolled {
				t.Fatal("wheel up did not move")
			}
			r.s.View()

			clicked := 0
			for y, line := range t62Lines(r.s) {
				before := r.sel()
				m, cmd := r.s.Update(t62Click(3, y))
				if cmd != nil || m != r.s {
					t.Fatalf("click on line %d returned a command", y)
				}
				got := r.sel()
				if r.row.MatchString(line) {
					clicked++
					if !strings.Contains(line, got) {
						t.Fatalf("clicked %q but focused %q", line, got)
					}
				} else if got != before {
					t.Fatalf("clicked non-row %q and moved %q -> %q", line, before, got)
				}
				r.s.View()
			}
			if clicked < 5 {
				t.Fatalf("only %d rows were clickable", clicked)
			}
			// Outside the view: negative and off-width coordinates do nothing.
			before := r.sel()
			r.s.Update(t62Click(-1, 4))
			r.s.Update(t62Click(500, 4))
			r.s.Update(t62Click(3, 500))
			if r.sel() != before {
				t.Fatal("an off-view click moved the selection")
			}
		})
	}
}

func TestT62PickerScreensIgnoreMouseWhenNotInteractive(t *testing.T) {
	for _, r := range t62Rigs(t) {
		if r.pre == nil {
			continue
		}
		t.Run(r.name, func(t *testing.T) {
			r.s.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
			r.s.View()
			before := r.sel()
			r.pre()
			for _, m := range []tea.MouseMsg{t62Wheel(true), t62Click(3, 6), t62Click(3, 4)} {
				if model, cmd := r.s.Update(m); cmd != nil || model != r.s {
					t.Fatalf("returned a command for %v", m)
				}
			}
			r.reset()
			if r.sel() != before {
				t.Fatalf("pointer moved selection while blocked: %q -> %q", before, r.sel())
			}
		})
	}
}

func TestT62PickerScreensIgnoreMouseWhileFiltering(t *testing.T) {
	for _, r := range t62Rigs(t) {
		t.Run(r.name, func(t *testing.T) {
			r.s.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
			r.s.View()
			r.s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
			if f, ok := r.s.(interface{ TextInputActive() bool }); ok && !f.TextInputActive() {
				t.Skip("no filter prompt here")
			}
			before := r.sel()
			r.s.Update(t62Wheel(true))
			r.s.Update(t62Click(3, 7))
			if r.sel() != before {
				t.Fatalf("pointer moved selection under a focused filter")
			}
		})
	}
}

// Wheel and click never open a screen: Enter is the only way to act. (Opening
// returns a command; the click test above already requires nil for each hit,
// this sweeps every line, including the header and chrome.)
func TestT62PickerScreensMouseNeverOpens(t *testing.T) {
	for _, r := range t62Rigs(t) {
		t.Run(r.name, func(t *testing.T) {
			r.s.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
			r.s.View()
			for y := 0; y < 12; y++ {
				if _, cmd := r.s.Update(t62Click(3, y)); cmd != nil {
					t.Fatalf("click on line %d returned a command", y)
				}
			}
		})
	}
}

func t62Insights(t *testing.T) *InsightsFormScreen {
	t.Helper()
	f := NewInsightsFormScreen(testInsightsEntry())
	f.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	f.Update(tea.KeyMsg{Type: tea.KeyEnter})
	var data []json.RawMessage
	for i := 0; i < 40; i++ {
		data = append(data, json.RawMessage(fmt.Sprintf(`{"id":"evt%03d","timestamp":"2024-06-01T12:%02d:00Z","event_type":"user_login","service":"sso"}`, i, i)))
	}
	f.Update(fetch.InsightsResultMsg{ResourceKey: "insights", Data: data, Generation: f.generation})
	if !f.submitted {
		t.Fatal("not showing results")
	}
	return f
}

func t62InsightsSel(f *InsightsFormScreen) string {
	var m map[string]any
	_ = json.Unmarshal(f.table.SelectedRow(), &m)
	s, _ := m["timestamp"].(string) // the id column is not shown; the minute is unique per row
	return s
}

func TestT62InsightsResultsWheelAndClickUseVisibleOffset(t *testing.T) {
	f := t62Insights(t)
	f.View()
	for i := 0; i < 8; i++ {
		if _, cmd := f.Update(t62Wheel(true)); cmd != nil {
			t.Fatal("wheel returned a command")
		}
		f.View()
	}
	if f.table.Offset == 0 {
		t.Fatalf("did not scroll: offset %d", f.table.Offset)
	}
	clicked := 0
	for y, line := range t62Lines(f) {
		before := t62InsightsSel(f)
		if _, cmd := f.Update(t62Click(1, y)); cmd != nil {
			t.Fatalf("click on %d returned a command", y)
		}
		f.View()
		got := t62InsightsSel(f)
		if strings.Contains(line, "user_login") {
			clicked++
			if !strings.Contains(line, got) {
				t.Fatalf("clicked %q, focused %q", line, got)
			}
		} else if got != before {
			t.Fatalf("clicked chrome %q and moved %q -> %q", line, before, got)
		}
	}
	if clicked < 4 {
		t.Fatalf("only %d clickable rows", clicked)
	}
}

func TestT62InsightsFormStageIgnoresMouse(t *testing.T) {
	f := NewInsightsFormScreen(testInsightsEntry())
	f.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	focus := f.focusedField
	for _, m := range []tea.MouseMsg{t62Wheel(true), t62Click(3, 3)} {
		if _, cmd := f.Update(m); cmd != nil {
			t.Fatal("returned a command")
		}
	}
	if f.focusedField != focus || f.submitted {
		t.Fatal("the pointer changed the form")
	}
}
