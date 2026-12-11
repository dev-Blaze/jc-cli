package config

import (
	"testing"

	"github.com/spf13/viper"
)

func TestT62TUIMouseAndPlainSettings(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	setDefaults()
	if TUIMouse() || viper.GetBool("tui.plain") {
		t.Fatal("mouse capture and plain mode must default to off")
	}
	for _, k := range []string{"tui.mouse", "tui.plain"} {
		if !IsValidConfigKey(k) {
			t.Errorf("%s not recognized by `jc config set`", k)
		}
		for in, want := range map[string]bool{"true": true, "1": true, "yes": true, "false": false, "0": false, "no": false} {
			if got := coerceValue(k, in); got != want {
				t.Errorf("coerceValue(%s,%q) = %v (%T), want %v", k, in, got, got, want)
			}
		}
	}
	viper.Set("tui.mouse", true)
	viper.Set("tui.plain", true)
	if !TUIMouse() || !viper.GetBool("tui.plain") {
		t.Fatal("settings not read back")
	}
}
