package component

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestPaletteRanking(t *testing.T) {
	if PaletteScore("grp", "User Groups") < 0 || PaletteScore("google", "Google Workspace") < 0 || PaletteScore("xyz", "User Groups") >= 0 {
		t.Fatal("subsequence matching")
	}
	p := NewPalette[string]()
	p.Width, p.Height = 30, 5
	p.SetItems([]PaletteItem[string]{{Label: "Other Groups", Value: "other"}, {Label: "Groups", Value: "groups"}})
	p.SetQuery("grp")
	if v, ok := p.Selected(); !ok || v != "groups" {
		t.Fatalf("ranked selection: %q %v", v, ok)
	}
}

func TestPaletteBindingsAndBounds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := NewPalette[int]()
	p.Width, p.Height = 20, 4
	items := make([]PaletteItem[int], 100)
	for i := range items {
		items[i] = PaletteItem[int]{Label: strings.Repeat("x", 80), Value: i}
	}
	p.SetItems(items)
	for i := 0; i < 30; i++ {
		p.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if v, _ := p.Selected(); v != 30 {
		t.Fatalf("selection %d", v)
	}
	view := p.View()
	if lipgloss.Width(view) > 20 || lipgloss.Height(view) > 4 {
		t.Fatalf("unbounded view %q", view)
	}
	cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	e := cmd().(PaletteEvent[int])
	if e.Kind != PaletteSelect || e.Item != 30 {
		t.Fatalf("event %#v", e)
	}
	cmd = p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd().(PaletteEvent[int]).Kind != PaletteClose {
		t.Fatal("escape")
	}
	p.SetItems(nil)
	if !strings.Contains(p.View(), "No matches") {
		t.Fatal("empty")
	}
	p.Err = errors.New("bad\x1b[31m error")
	if strings.Contains(p.View(), "\x1b") {
		t.Fatal("unsafe error")
	}
}

func TestPaletteTieGoesToShorterOwnNameNotLongerPath(t *testing.T) {
	p := NewPalette[string]()
	p.Width, p.Height = 40, 6
	p.SetItems([]PaletteItem[string]{
		{Label: "Google EMM (Android)", Search: "Google EMM (Android) google-emm", Value: "emm"},
		{Label: "Google Workspace", Search: "Cloud Directories / Google Workspace gsuite", Value: "gw"},
	})
	p.SetQuery("google")
	if v, _ := p.Selected(); v != "gw" {
		t.Fatalf("selected %q", v)
	}
	p.SetQuery("")
	if v, _ := p.Selected(); v != "emm" {
		t.Fatalf("a blank query must keep the host's order, got %q", v)
	}
}

func TestPaletteAdvertisesOnlyKeysThatMove(t *testing.T) {
	p := NewPalette[int]()
	p.Width, p.Height = 20, 4
	p.SetItems([]PaletteItem[int]{{Label: "a"}, {Label: "b"}})
	has := func(k string) bool {
		for _, b := range p.Bindings() {
			if b.Key.Help().Key == k {
				return true
			}
		}
		return false
	}
	if has("up") || !has("down") || !has("enter") || !has("esc") {
		t.Fatal("top row")
	}
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !has("up") || has("down") {
		t.Fatal("bottom row")
	}
}
