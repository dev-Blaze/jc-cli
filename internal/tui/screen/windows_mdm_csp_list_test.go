package screen

import (
	"errors"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// testCSPSettings is a tiny in-memory catalog slice — screen tests
// never touch the fetch-on-demand snapshot pipeline.
func testCSPSettings() []windows_mdm.Setting {
	return []windows_mdm.Setting{
		{
			Area: "Camera", Name: "AllowCamera",
			URI:   "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera",
			Scope: "device", Format: "int",
			Description:  "Disables or enables the camera.",
			DefaultValue: "1",
			AllowedValues: &windows_mdm.AllowedValues{
				Type: "ENUM",
				Enum: []windows_mdm.EnumValue{
					{Value: "0", Description: "Not allowed."},
					{Value: "1", Description: "Allowed."},
				},
			},
		},
		{
			Area: "DeviceLock", Name: "MaxDevicePasswordFailedAttempts",
			URI:   "./Device/Vendor/MSFT/Policy/Config/DeviceLock/MaxDevicePasswordFailedAttempts",
			Scope: "device", Format: "int",
			Description:   "Number of authentication failures before wipe.",
			DefaultValue:  "0",
			AllowedValues: &windows_mdm.AllowedValues{Type: "Range", Value: "[0-999]"},
		},
		{
			Area: "ADMX_Sample", Name: "LegacyThing",
			URI:   "./Device/Vendor/MSFT/Policy/Config/ADMX_Sample/LegacyThing",
			Scope: "device", Format: "chr",
			Description:   "An ADMX-backed sample.",
			ADMXBacked:    true,
			AllowedValues: &windows_mdm.AllowedValues{Type: "ADMX"},
		},
		{
			Area: "Sample", Name: "UserThing",
			URI:   "./User/Vendor/MSFT/Policy/Config/Sample/UserThing",
			Scope: "user", Format: "chr",
			Description: "A user-scoped sample.",
		},
	}
}

// stubCatalogLoader swaps the catalog loader for the test's lifetime.
func stubCatalogLoader(t *testing.T, settings []windows_mdm.Setting, err error) {
	t.Helper()
	orig := windowsCSPCatalogLoader
	windowsCSPCatalogLoader = func() ([]windows_mdm.Setting, string, error) {
		return settings, "TestSnapshot", err
	}
	t.Cleanup(func() { windowsCSPCatalogLoader = orig })
}

// loadedCSPList builds the list screen and drives the async load to
// completion.
func loadedCSPList(t *testing.T) *WindowsMDMCSPListScreen {
	t.Helper()
	stubCatalogLoader(t, testCSPSettings(), nil)
	s := NewWindowsMDMCSPListScreen()
	cmd := s.loadCmd()
	model, _ := s.Update(cmd())
	return model.(*WindowsMDMCSPListScreen)
}

func TestWindowsCSPList_LoadsAsync(t *testing.T) {
	s := loadedCSPList(t)
	if s.loading {
		t.Error("loading should clear after loadCatalogMsg")
	}
	if len(s.all) != 4 || len(s.visible()) != 4 {
		t.Errorf("expected 4 settings, got all=%d visible=%d", len(s.all), len(s.visible()))
	}
	if s.snapshot != "TestSnapshot" {
		t.Errorf("snapshot = %q", s.snapshot)
	}
	view := s.View()
	for _, want := range []string{"Camera/AllowCamera", "ADMX_Sample/LegacyThing", "ADMX"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
}

func TestWindowsCSPList_LoadErrorRendersRetryHint(t *testing.T) {
	stubCatalogLoader(t, nil, errors.New("download failed: dial tcp"))
	s := NewWindowsMDMCSPListScreen()
	model, _ := s.Update(s.loadCmd()())
	s = model.(*WindowsMDMCSPListScreen)
	view := s.View()
	if !strings.Contains(view, "download failed") || !strings.Contains(view, "r retry") {
		t.Errorf("error view should carry the error + retry hint:\n%s", view)
	}
}

func TestWindowsCSPList_FilterNarrowsAndResets(t *testing.T) {
	s := loadedCSPList(t)

	t52Key(s, "/")
	t52Type(s, "camera")
	if v := s.visible(); len(v) != 1 || v[0].Name != "AllowCamera" {
		t.Errorf("filter wrong: %+v", v)
	}
	// Description text matches too.
	t52Key(s, "esc") // clears the text, stays in the prompt
	t52Type(s, "authentication failures")
	if v := s.visible(); len(v) != 1 || v[0].Area != "DeviceLock" {
		t.Errorf("description filter wrong: %+v", v)
	}
	t52Key(s, "esc")
	t52Key(s, "esc")
	if len(s.visible()) != 4 || s.list.Filtering() {
		t.Fatalf("reset filter wrong: %d filtering=%v", len(s.visible()), s.list.Filtering())
	}
}

func TestWindowsCSPList_NoFilterModeOnErrorScreen(t *testing.T) {
	// The error view renders instead of the list; `/` must not start typing
	// into a hidden filter box.
	stubCatalogLoader(t, nil, errors.New("boom"))
	s := NewWindowsMDMCSPListScreen()
	model, _ := s.Update(s.loadCmd()())
	s = model.(*WindowsMDMCSPListScreen)
	t52Key(s, "/")
	if s.list.Filtering() || s.TextInputActive() {
		t.Error("filter mode must not activate while the error view is shown")
	}
}

func TestWindowsCSPList_EnterPushesDetail(t *testing.T) {
	s := loadedCSPList(t)
	msgs := t52Key(s, "enter")
	if _, ok := t52Push(msgs).(*WindowsMDMCSPShowScreen); !ok {
		t.Fatalf("enter should push the show screen, got %T", t52Push(msgs))
	}
}

func TestWindowsCSPList_EmptyDraftFlashesOnAuthor(t *testing.T) {
	s := loadedCSPList(t)
	s.SetSession(mdmTestSession())
	if f := t52Flash(t52Key(s, "c")); !strings.Contains(f, "Draft is empty") {
		t.Fatalf("c on empty draft should flash a hint, got %q", f)
	}
	// With a drafted setting it pushes the form instead.
	s.draft.add(testCSPSettings()[0])
	if _, ok := t52Push(t52Key(s, "c")).(*WindowsMDMOMAURIFormScreen); !ok {
		t.Fatal("c with a draft should push the form")
	}
}

func TestWindowsMDMDraft_AddDedupesByURI(t *testing.T) {
	d := &windowsMDMDraft{}
	s := testCSPSettings()[0]
	if !d.add(s) {
		t.Fatal("first add should succeed")
	}
	if d.add(s) {
		t.Fatal("duplicate add should be refused")
	}
	if len(d.settings) != 1 {
		t.Errorf("draft should hold exactly 1, got %d", len(d.settings))
	}
}
