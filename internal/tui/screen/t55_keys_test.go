package screen

import (
	"net/http"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// t55States are the batch flow's screens in the t36 pattern: every key a state
// advertises, at 80x24, must do something. The generic guarded delete is the
// provider-free path, so these states need no registry.
func t55States() []t36State {
	rw := t36WritableSession
	ro := func() *session.Session { return t26Session("read_only") }
	users := func(e *uxEnv) tui.ResourceEntry { return uxEntry(e.t, "users") }
	list := func(sess func() *session.Session, setup func(*uxDriver)) func(*uxEnv, int, int) (*uxDriver, tui.Screen) {
		return func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
			l := NewListScreen(users(e))
			d := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), w, h, sess())
			d.Send(tui.PushScreenMsg{Screen: l})
			d.Settle()
			setup(d)
			return d, l
		}
	}
	mark := func(d *uxDriver) { d.Key(" ", "j", " ", "j") } // the cursor ends on an unmarked row, so V has something to add
	chooser := func(d *uxDriver) { mark(d); d.Key("A") }
	typed := func(d *uxDriver) { chooser(d); d.Key("enter") }
	// Every delete fails, so the results view has failures to copy.
	failing := func(e *uxEnv, w, h int) (*uxDriver, tui.Screen) {
		for _, id := range []string{"5f1b2c3d4e5f6a7b8c000001", "5f1b2c3d4e5f6a7b8c000002"} {
			e.Net.On("DELETE", "/api/systemusers/"+id, uxStatus(http.StatusInternalServerError, `{"message":"nope"}`))
		}
		return list(rw, func(d *uxDriver) {
			typed(d)
			d.Type("delete 2 users")
			d.Key("enter", "y")
			d.Settle()
		})(e, w, h)
	}
	return []t36State{
		{"list marked", 8, list(rw, mark)},
		{"list marked read_only", 6, list(ro, mark)},
		{"bulk chooser", 3, list(rw, chooser)},
		{"bulk plan typing", 2, list(rw, func(d *uxDriver) { typed(d); d.Type("delete 2 users") })},
		{"bulk plan armed", 2, list(rw, func(d *uxDriver) { typed(d); d.Type("delete 2 users"); d.Key("enter") })},
		{"bulk results", 2, failing},
	}
}

func TestUXT55EveryAdvertisedKeyReacts(t *testing.T) {
	for _, st := range t55States() {
		t.Run(st.name, func(t *testing.T) {
			t.Logf("%s: pressed %v", st.name, t36PressAll(t, st, 80, 24))
		})
	}
}
