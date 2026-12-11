package config

import (
	"fmt"
	"os"

	"github.com/spf13/viper"
)

// TUIProfileInfo is what the TUI profile switcher shows for one profile. It is
// read from configuration only: no keychain access, no network.
type TUIProfileInfo struct {
	Name       string
	OrgID      string // the profile's configured org_id; empty when none
	Role       string // "" or ProfileRoleReadOnly
	AuthMethod string // "api_key" or "service_account"
	// HasCredential reports that a credential is configured (a keychain
	// reference counts). Whether it resolves is only known when it is used.
	HasCredential bool
	Active        bool
}

// TUIProfile describes one configured profile.
func TUIProfile(name string) (TUIProfileInfo, bool) {
	if name == "" || !ProfileExists(name) {
		return TUIProfileInfo{}, false
	}
	p := "profiles." + name + "."
	info := TUIProfileInfo{
		Name:       name,
		OrgID:      viper.GetString(p + "org_id"),
		Role:       viper.GetString(p + "auth_profile_role"),
		AuthMethod: "api_key",
		Active:     name == ActiveProfile(),
	}
	if viper.GetString(p+"auth_method") == "service_account" {
		info.AuthMethod = "service_account"
		info.HasCredential = viper.GetString(p+"client_id") != "" && viper.GetString(p+"client_secret") != ""
	}
	// An api_key also serves a service-account profile as its fallback.
	info.HasCredential = info.HasCredential || viper.GetString(p+"api_key") != ""
	return info, true
}

// TUIProfiles lists every configured profile, sorted by name.
func TUIProfiles() []TUIProfileInfo {
	var out []TUIProfileInfo
	for _, name := range ProfileNames() {
		if info, ok := TUIProfile(name); ok {
			out = append(out, info)
		}
	}
	return out
}

// TUIProfilePins lists the settings that fix the effective identity whatever
// the active profile is. While any is set, a profile switch would keep
// authenticating as the old identity under the new name, so the TUI refuses to
// switch and shows these as the reason. Host and region overrides are checked
// by the caller, which owns the host resolution.
func TUIProfilePins() []string {
	var pins []string
	if viper.GetString("org") != "" {
		pins = append(pins, "the profile is pinned by --org")
	}
	if os.Getenv("JC_PROFILE") != "" {
		pins = append(pins, "the profile is pinned by JC_PROFILE")
	}
	if viper.GetString("api_key") != "" {
		pins = append(pins, "an API key override is set (--api-key, JC_API_KEY or top-level api_key)")
	}
	if viper.GetString("org_id") != "" {
		pins = append(pins, "an org override is set (JC_ORG_ID or top-level org_id)")
	}
	return pins
}

// SwitchTUIProfile makes name the active profile for this process only. It
// never writes the config file, so the persistent default is untouched. The
// returned func puts the previous profile back (failed start, exit). Call it
// only while nothing else reads configuration: viper is not safe for a
// concurrent Set.
func SwitchTUIProfile(name string) (restore func(), err error) {
	if !ProfileExists(name) {
		return nil, fmt.Errorf("profile %q not found", name)
	}
	prev := viper.GetString("active_profile")
	viper.Set("active_profile", name)
	return func() { viper.Set("active_profile", prev) }, nil
}
