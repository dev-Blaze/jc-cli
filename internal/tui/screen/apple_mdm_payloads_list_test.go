package screen

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
)

// These tests run against the real embedded catalog (the apple_mdm
// package's go:embed of Apple's Release-v26.4 schemas). The catalog
// parse is cheap and cached, so this is fast and we don't have to
// fight Catalog's unexported fields to stub it.

func applePayloadsList(t *testing.T) *AppleMDMPayloadsListScreen {
	t.Helper()
	s := NewAppleMDMPayloadsListScreen()
	s.Init()
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return s
}

func typeInto(s tea.Model, text string) {
	for _, r := range text {
		s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestAppleMDMPayloadsListScreen_LoadsRealCatalog(t *testing.T) {
	s := NewAppleMDMPayloadsListScreen()
	s.Init()
	if !s.loaded {
		t.Fatal("screen not loaded")
	}
	if s.err != "" {
		t.Fatalf("unexpected error: %s", s.err)
	}
	if len(s.all) < 100 {
		t.Errorf("expected catalog of >=100 entries (Apple Release-v26.4 ships ~125), got %d", len(s.all))
	}
	if s.release == "" {
		t.Error("release should be populated from catalog")
	}
}

func TestAppleMDMPayloadsListScreen_Filter_NarrowsByTitleAndDescription(t *testing.T) {
	s := applePayloadsList(t)
	s.Update(keyRune('/'))
	typeInto(s, "Firewall")
	got, ok := s.list.Selected()
	if !ok {
		t.Fatal("filter 'Firewall' should match com.apple.security.firewall")
	}
	if hay := got.Type + " " + got.Title + " " + got.Description; !containsCaseInsensitive(hay, "firewall") {
		t.Errorf("leak: %s doesn't contain 'firewall'", got.Type)
	}
	// No matches at all.
	s.Update(tea.KeyMsg{Type: tea.KeyEsc}) // clear text
	typeInto(s, "zzzdefinitelynotreal")
	if _, ok := s.list.Selected(); ok {
		t.Error("nonsense filter should match nothing")
	}
	// Clearing restores the full set.
	s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := s.list.Selected(); !ok || s.list.Filter() != "" {
		t.Errorf("clearing the filter should restore rows (filter=%q)", s.list.Filter())
	}
}

func TestAppleMDMPayloadsListScreen_FilterKeepsCursorInRange(t *testing.T) {
	s := applePayloadsList(t)
	s.Update(keyRune('G'))
	last, _ := s.list.Selected()
	s.Update(keyRune('/'))
	typeInto(s, "wifi")
	got, ok := s.list.Selected()
	if !ok {
		t.Fatal("wifi should match at least one payload")
	}
	if got.ID == last.ID && !containsCaseInsensitive(got.Type+got.Title+got.Description, "wifi") {
		t.Errorf("cursor stayed on an item the filter hides: %s", got.ID)
	}
}

func TestAppleMDMPayloadsListScreen_EscPopsWhenNotFiltering(t *testing.T) {
	s := applePayloadsList(t)
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected a pop cmd, got nil")
	}
	if _, ok := cmd().(tui.PopScreenMsg); !ok {
		t.Error("esc should pop the screen")
	}
}

func TestAppleMDMPayloadsListScreen_SlashEntersFilter_EscExits(t *testing.T) {
	s := applePayloadsList(t)
	s.Update(keyRune('/'))
	if !s.TextInputActive() {
		t.Error("/ should enter filter mode")
	}
	typeInto(s, "nonsense")
	s.Update(tea.KeyMsg{Type: tea.KeyEsc}) // clears the text
	if s.list.Filter() != "" || !s.TextInputActive() {
		t.Errorf("first Esc clears the text and keeps the prompt, filter=%q", s.list.Filter())
	}
	s.Update(tea.KeyMsg{Type: tea.KeyEsc}) // closes the prompt
	if s.TextInputActive() {
		t.Error("second Esc should exit filter mode")
	}
}

func TestAppleMDMPayloadsListScreen_FilterDoesNotCorruptCatalog(t *testing.T) {
	// Regression guard for Bugbot PR #52 re-review: a filter cycle must
	// never rewrite the catalog the list was built from.
	s := applePayloadsList(t)
	originalLen := len(s.all)
	if originalLen == 0 {
		t.Fatal("catalog empty — cannot exercise regression")
	}
	firstType := s.all[0].Type
	for i := 0; i < 2; i++ {
		s.Update(keyRune('/'))
		typeInto(s, "xyz_unlikely_match_string_that_filters_to_one_or_few")
		s.Update(tea.KeyMsg{Type: tea.KeyEsc})
		s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	}
	if len(s.all) != originalLen || s.all[0].Type != firstType {
		t.Errorf("catalog changed: len %d→%d first %q→%q", originalLen, len(s.all), firstType, s.all[0].Type)
	}
	if _, ok := s.list.Selected(); !ok {
		t.Error("the full list should be back after clearing the filter")
	}
}

func TestAppleMDMPayloadsListScreen_EnterOpensDetailScreen(t *testing.T) {
	s := applePayloadsList(t)
	want, ok := s.list.Selected()
	if !ok {
		t.Fatal("no payloads in catalog")
	}
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter should produce a push cmd")
	}
	push, ok := cmd().(tui.PushScreenMsg)
	if !ok {
		t.Fatalf("Enter should push, got %T", cmd())
	}
	show, ok := push.Screen.(*AppleMDMPayloadsShowScreen)
	if !ok || show.payload.ID != want.ID {
		t.Fatalf("Enter should open the selected payload %q, got %#v", want.ID, push.Screen)
	}
}

func TestAppleMDMPayloadsListScreen_ErrorStateOffersReload(t *testing.T) {
	uxSwap(t, &applePayloadCatalogLoader, func() (*apple_mdm.Catalog, error) { return nil, t51Err("catalog gone") })
	s := NewAppleMDMPayloadsListScreen()
	s.Init()
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if !strings.Contains(s.View(), "Error loading catalog") {
		t.Fatalf("view should name the failure:\n%s", s.View())
	}
	if h := hints(s.Bindings()); !strings.Contains(h, "r:reload") || !strings.Contains(h, "esc:back") {
		t.Errorf("error state hints = %q", h)
	}
}

type t51Err string

func (e t51Err) Error() string { return string(e) }

// containsCaseInsensitive reports whether s contains substr, ignoring case.
func containsCaseInsensitive(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}
