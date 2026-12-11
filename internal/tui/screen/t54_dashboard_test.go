package screen

import (
	"encoding/json"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestT54UserBucketsAndMFA(t *testing.T) {
	data := []json.RawMessage{
		json.RawMessage(`{"activated":true,"mfaEnrollment":{"overallStatus":"ENROLLED"}}`),
		json.RawMessage(`{"activated":false,"totp_enabled":true}`),
		json.RawMessage(`{}`),
		json.RawMessage(`{"activated":true,"suspended":true,"account_locked":true}`),
		json.RawMessage(`{"activated":true,"suspended":true}`),
	}
	a, err := aggregateUsers(data)
	if err != nil || a.Active != 1 || a.Pending != 1 || a.Unknown != 1 || a.Locked != 1 || a.Suspended != 1 || a.MFAOn != 1 {
		t.Fatalf("aggregation: %+v, %v", a, err)
	}
}

func TestT54StaleRetryIgnored(t *testing.T) {
	d := NewDashboardScreen()
	d.generations[wkUserList] = 2
	_, cmd := d.Update(retryWidgetMsg{Key: wkUserList, generation: 1})
	if cmd != nil || d.generations[wkUserList] != 2 {
		t.Fatal("stale retry ran")
	}
}

func TestT54SettingsKey(t *testing.T) {
	d := NewDashboardScreen()
	_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{','}})
	if cmd == nil {
		t.Fatal("settings did not open")
	}
}
