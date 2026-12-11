package screen

import (
	"encoding/json"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

func TestT55MarkRangeAndPicker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	l := NewListScreen(tui.RegistryByKey()["users"])
	l.all = []json.RawMessage{json.RawMessage(`{"_id":"a"}`), json.RawMessage(`{"_id":"b"}`), json.RawMessage(`{"_id":"c"}`)}
	l.rebuild("", -1)
	l.toggleMark()
	l.table.Cursor = 2
	l.markRange()
	if got := l.markedIDs(); len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("marked IDs: %v", got)
	}
	l.AsPicker(func(string, string) tea.Cmd { return nil })
	l.toggleMark()
	l.markRange()
	if len(l.marks) != 0 {
		t.Fatal("picker marked rows")
	}
}
