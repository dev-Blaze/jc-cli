package screen

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/schema"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

func TestRegistryPathHiddenAndBlocked(t *testing.T) {
	e := tui.ResourceEntry{Key: "unclassified", Schema: schema.ResourceSchema{Verbs: []string{"create", "update", "delete"}}}
	s := session.New(session.Options{Profile: "p", Lookup: func(string) (string, bool) { return "", false }})
	l := NewListScreen(e)
	l.SetSession(s)
	d := NewDetailScreen(e, "id", "name")
	d.SetSession(s)
	d.data = []byte(`{"id":"id"}`)
	for _, tc := range []struct {
		key    string
		hints  string
		update func(tea.Msg) (tea.Model, tea.Cmd)
	}{{"n", hints(l.Bindings()), l.Update}, {"e", hints(d.Bindings()), d.Update}, {"E", hints(d.Bindings()), d.Update}, {"D", hints(d.Bindings()), d.Update}} {
		if strings.Contains(tc.hints, "n:new") || strings.Contains(tc.hints, "e:edit") || strings.Contains(tc.hints, "D:delete") {
			t.Fatalf("%s advertised: %s", tc.key, tc.hints)
		}
		_, cmd := tc.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.key)})
		if cmd == nil {
			t.Fatalf("%s did not explain", tc.key)
		}
		msg, ok := cmd().(tui.FlashMsg)
		if !ok || !strings.Contains(msg.Text, "no authorizable CLI path") {
			t.Fatalf("%s: %#v", tc.key, msg)
		}
	}
}

func TestSessionEmptyProfileHidesHints(t *testing.T) {
	e := tui.ResourceEntry{Key: "users", Schema: schema.ResourceSchema{Verbs: []string{"create", "update", "delete"}}}
	s := session.New(session.Options{Lookup: func(string) (string, bool) { return "mutating", true }})
	l := NewListScreen(e)
	l.SetSession(s)
	d := NewDetailScreen(e, "id", "name")
	d.SetSession(s)
	d.data = []byte(`{}`)
	if strings.Contains(hints(l.Bindings()), "n:new") || strings.Contains(hints(d.Bindings()), "e:edit") || strings.Contains(hints(d.Bindings()), "D:delete") {
		t.Fatal("write hints shown without profile")
	}
}
