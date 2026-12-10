package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// A config write must not copy env credentials or global flags to disk.
func TestConfigSet_DoesNotPersistEnvOrFlags(t *testing.T) {
	setupUsersTest(t)
	t.Setenv("JC_API_KEY", "sk-LEAKTEST")
	t.Setenv("JC_ASK_API_KEY", "ask-LEAK")
	path := os.Getenv("JC_CONFIG")

	cmd := NewRootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"config", "set", "defaults.limit", "50", "--force", "--plan", "--verbose"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if strings.Contains(got, "LEAK") {
		t.Errorf("credential leaked:\n%s", got)
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	all := v.AllSettings()
	for _, k := range []string{"force", "plan", "verbose", "quiet", "api_key"} {
		if _, ok := all[k]; ok {
			t.Errorf("top-level %q persisted:\n%s", k, got)
		}
	}
	if v.GetInt("defaults.limit") != 50 {
		t.Errorf("defaults.limit not persisted:\n%s", got)
	}
	if v.GetString("profiles.default.api_key") != "test-key-1234" {
		t.Errorf("on-disk profile key lost:\n%s", got)
	}
}
