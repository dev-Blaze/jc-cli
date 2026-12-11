package screen

import (
	"encoding/json"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// T-5.6: the add-link sink (a on Associations). The picked target goes through
// Reveal, the plan and the confirmation like every other write sink.
func guardLinkSinks() []guardSink {
	return []guardSink{{"detail add link (a)", guardAddLinkRig}}
}

func guardAddLinkRig(t *testing.T) *guardRig {
	spy := newGuardSpy(t)
	uxSwap(t, &DetailActions, ActionsProvider)
	d := NewDetailScreen(uxEntry(t, "users"), t36UserID, "alice")
	d.SetFetcher(spy.fetcher())
	d.data = json.RawMessage(`{"username":"alice"}`)
	d.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	r := screenRig(d, spy, 1, nil)
	r.setSession = func(s *session.Session) {
		if s != nil && s.Writable() {
			s = session.New(session.Options{Profile: "test", Lookup: t47Class})
		}
		if s != nil {
			s.WithActions(actions.New(s, actions.Clients{V1: spy.v1, V2: spy.v2}, t47Ops()))
		}
		d.SetSession(s)
	}
	r.arm = func() {
		d.activeTab = 1
		for i, tg := range d.assocTargets {
			if tg == "application" {
				d.assocTargetIdx = i
			}
		}
	}
	// The picker's pick, then the review (what the picker's callback and Reveal do).
	r.plan = func() {
		if c, ok := d.addChoice(); ok {
			d.actPick = &actionPick{choice: c, id: "2b2b2b2b2b2b2b2b2b2b2b2b", name: "Slack"}
			drive(d, d.Reveal())
		}
	}
	// Re-pointing the screen at another object after review must not redirect the write.
	r.edit = func() { d.id = "other-object" }
	r.cancel = func() { guardFire(d, "esc") }
	r.confirm = func() tea.Cmd { return guardFire(d, "y") }
	return r
}
