package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

func profileFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JC_CONFIG", filepath.Join(dir, "config.yaml"))
	t.Setenv("JC_PROFILE", "")
	t.Setenv("JC_API_KEY", "")
	t.Setenv("JC_ORG_ID", "")
	viper.Reset()
	t.Cleanup(viper.Reset)
	body := "active_profile: a\nprofiles:\n  a:\n    api_key: keya\n    org_id: oa\n  b:\n    api_key: keychain://jc/b\n    auth_profile_role: read_only\n  sa:\n    auth_method: service_account\n    client_id: cid\n  empty: {}\n"
	if err := os.WriteFile(ConfigPath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	return ConfigPath()
}

func TestTUIProfileInfo(t *testing.T) {
	profileFixture(t)
	a, ok := TUIProfile("a")
	if !ok || !a.Active || a.OrgID != "oa" || a.Role != "" || !a.HasCredential {
		t.Fatalf("a = %+v", a)
	}
	b, _ := TUIProfile("b")
	if b.Active || b.Role != ProfileRoleReadOnly || !b.HasCredential {
		t.Fatalf("b = %+v", b)
	}
	if sa, _ := TUIProfile("sa"); sa.AuthMethod != "service_account" || sa.HasCredential {
		t.Fatalf("sa without secret must not claim a credential: %+v", sa)
	}
	if e, _ := TUIProfile("empty"); e.HasCredential {
		t.Fatalf("empty = %+v", e)
	}
	if _, ok := TUIProfile("nope"); ok {
		t.Fatal("unknown profile found")
	}
	if len(TUIProfiles()) != 4 {
		t.Fatalf("profiles = %v", TUIProfiles())
	}
}

func TestTUIProfilePins(t *testing.T) {
	profileFixture(t)
	if p := TUIProfilePins(); len(p) != 0 {
		t.Fatalf("clean config pinned: %v", p)
	}
	viper.Set("org", "a")
	viper.Set("api_key", "k")
	viper.Set("org_id", "o")
	t.Setenv("JC_PROFILE", "a")
	if p := TUIProfilePins(); len(p) != 4 {
		t.Fatalf("pins = %v", p)
	}
}

func TestSwitchTUIProfileIsSessionOnly(t *testing.T) {
	path := profileFixture(t)
	restore, err := SwitchTUIProfile("b")
	if err != nil || ActiveProfile() != "b" {
		t.Fatalf("switch: %v active=%s", err, ActiveProfile())
	}
	// An unrelated persisted write must not carry the session override to disk.
	if err := PersistSet("tui.bookmarks", []string{"users"}); err != nil {
		t.Fatal(err)
	}
	disk := viper.New()
	disk.SetConfigFile(path)
	if err := disk.ReadInConfig(); err != nil || disk.GetString("active_profile") != "a" {
		t.Fatalf("persistent default changed: %v %q", err, disk.GetString("active_profile"))
	}
	restore()
	if ActiveProfile() != "a" {
		t.Fatalf("restore: %s", ActiveProfile())
	}
	if _, err := SwitchTUIProfile("missing"); err == nil || ActiveProfile() != "a" {
		t.Fatal("unknown profile must fail without changing anything")
	}
}
