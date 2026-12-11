package screen

import (
	"fmt"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

func TestT59PaletteDestinations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	entries := []tui.ResourceEntry{{Key: "parent", DisplayName: "Cloud", SubMenu: []tui.ResourceEntry{{Key: "child", DisplayName: "Google Workspace"}}}}
	old := pinLoader
	t.Cleanup(func() { pinLoader = old })
	pinLoader = func(scope config.PinScope) ([]config.Pin, error) {
		return []config.Pin{config.ResourcePin("child")}, nil
	}
	got, err := PaletteDestinations(entries, nil)
	if err != nil || len(got) != 3 || got[1].Path != "Cloud / Google Workspace" || got[2].Destination.Resource != "child" {
		t.Fatalf("destinations: %#v, %v", got, err)
	}
}

func TestT59RecentIsolationAndBound(t *testing.T) {
	a := session.New(session.Options{Profile: "a", OrgID: "one"})
	b := session.New(session.Options{Profile: "a", OrgID: "two"})
	var r PaletteRecents
	for i := 0; i < 12; i++ {
		r.Add(a, Destination{Destination: session.Destination{Resource: fmt.Sprint(i)}})
	}
	r.Add(a, Destination{Destination: session.Destination{Resource: "5"}, Label: "renamed"})
	got := r.List(a)
	if len(got) != 10 || got[0].Resource != "5" || len(r.List(b)) != 0 {
		t.Fatalf("recents: %#v, other %#v", got, r.List(b))
	}
	got[0].Resource = "changed"
	if r.List(a)[0].Resource != "5" {
		t.Fatal("List leaked backing slice")
	}
}

// Every registry entry's screen maps back to its own destination, so recents
// cover bespoke areas and sub-menus too.
func TestT59ScreenDestinationCoversEveryRegistryEntry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	entries := tui.BuildRegistry()
	r := NewDestinationResolver(entries)
	var visit func([]tui.ResourceEntry)
	visit = func(es []tui.ResourceEntry) {
		for _, e := range es {
			d, ok := ScreenDestination(entries, r.EntryScreen(e))
			if !ok || d.Resource != e.Key {
				t.Errorf("%s (%s): screen maps to %#v, %v", e.Key, e.DisplayName, d, ok)
			}
			visit(e.SubMenu)
		}
	}
	visit(entries)
}
