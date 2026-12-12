package tui_test

// T-7.1 integration: source regression checks that keep the removed
// compatibility layer removed, and that no production screen builds its own
// fetcher. The App.View fit, visibility and golden suites live next to the
// fixture driver they need, in internal/tui/screen/t71_*_test.go.
//
// Everything here parses sources; nothing starts a program or touches a tenant.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// t71Sources parses every Go file under internal/tui (tests included) and the
// TUI's cmd files, returning path -> file.
func t71Sources(t *testing.T, withTests bool) map[string]*ast.File {
	t.Helper()
	roots := []string{"."}
	out := map[string]*ast.File{}
	fset := token.NewFileSet()
	add := func(p string) {
		if !strings.HasSuffix(p, ".go") || (!withTests && strings.HasSuffix(p, "_test.go")) {
			return
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		out[filepath.ToSlash(p)] = f
	}
	for _, r := range roots {
		if err := filepath.Walk(r, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				add(p)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	cmdFiles, _ := filepath.Glob("../cmd/tui*.go")
	for _, p := range cmdFiles {
		add(p)
	}
	if len(out) < 100 {
		t.Fatalf("parsed only %d files; the walk has gone blind", len(out))
	}
	return out
}

// The pre-migration key plumbing is gone: footers and the help modal come from
// Bindings, so a screen can no longer hand the shell a hint string. Matching is
// on declared and referenced identifiers, so comments and strings may still
// explain what was removed.
func TestT71LegacyProvidersStayRemoved(t *testing.T) {
	legacy := map[string]string{
		"HelpProvider":         "optional HelpKeys string interface; footers derive from Bindings()",
		"StandardKeysProvider": "optional StandardKeys string interface; footers derive from Bindings()",
		"HelpKeys":             "hand-written hint string method; the F1 modal and the footer read Bindings()",
		"StandardKeys":         "standard-key string method; declare the keys as bindings",
		"NewHelpScreen":        "App hook for a static help screen; the shell owns the contextual help modal",
		"HelpScreen":           "static pre-migration help screen",
		"GlobalKeyMap":         "legacy global keys; the shell installs its own bindings",
		"GlobalKeys":           "legacy global key set",
		"DetailKeyMap":         "legacy detail keys; screens declare bindings",
		"DetailKeys":           "legacy detail key set",
		"loadingIndicator":     "dashboard alias of loadingText",
		"renderLeftWidgets":    "dashboard text-only renderer kept for callers that no longer exist",
		"wrapTUIText":          "byte-width wrapper; use ansi.Wordwrap / wrapCells",
		"assetResources":       "unused registry table",
		"ifWritable":           "hint helper for the removed hint strings",
		"t51Head":              "unused bounded-line helper",
	}
	var bad []string
	for p, f := range t71Sources(t, true) {
		if strings.HasSuffix(p, "uxintegration_test.go") {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if why, found := legacy[id.Name]; found {
					bad = append(bad, p+": "+id.Name+" ("+why+")")
				}
			}
			return true
		})
		// The StatusBar breadcrumb shim was a struct field of that name.
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if id, ok := cl.Type.(*ast.Ident); ok && id.Name == "StatusBar" {
				for _, e := range cl.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Breadcrumbs" {
							bad = append(bad, p+": StatusBar.Breadcrumbs (shim; the Header renders the trail)")
						}
					}
				}
			}
			return true
		})
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Error("legacy symbol is back: " + b)
	}
}

// A production screen starts from fetch.NewDetachedFetcher and takes the
// session's fetcher before Init. A screen that builds fetch.NewFetcher() would
// read through the process-global profile: the wrong tenant after a profile
// switch, no shared cache, and no cancellation by the session gate. Only the
// fetch package itself (NewFetcherFor, the session's constructor) may call it;
// tests may.
func TestT71NoProductionPerScreenFetcher(t *testing.T) {
	var bad []string
	for p, f := range t71Sources(t, false) {
		if strings.HasPrefix(p, "fetch/") {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "NewFetcher" {
				bad = append(bad, p)
			}
			return true
		})
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s calls NewFetcher(): start from fetch.NewDetachedFetcher() and take the session's fetcher in SetSession", b)
	}
}

// Every screen constructor that used to default to a real fetcher now starts
// detached: a screen mounted with no session fails closed instead of reading
// through the process-global profile.
func TestT71ProductionFetcherDefaultsAreDetached(t *testing.T) {
	want := map[string]bool{
		"screen/list.go": false, "screen/detail.go": false, "screen/form.go": false,
		"screen/dashboard.go": false, "screen/mfa_overview.go": false, "screen/insights_form.go": false,
	}
	for p, f := range t71Sources(t, false) {
		if _, ok := want[p]; !ok {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewDetachedFetcher" {
				want[p] = true
			}
			return true
		})
	}
	for p, ok := range want {
		if !ok {
			t.Errorf("%s no longer starts from fetch.NewDetachedFetcher()", p)
		}
	}
}
