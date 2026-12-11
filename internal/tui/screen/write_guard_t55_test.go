package screen

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// The batch sinks of the list screen (T-5.5), driven through the same misuse
// scenarios as the main matrix. guardSinks has no extension hook, so these run
// in their own test with their own copy of the scenario table; each sink must
// write exactly 3 times (one per marked row) when confirmed and never otherwise.
//
// "edit after plan" tampers with the plan's frozen target list. Re-sorting or
// re-marking the list is NOT an edit (the plan keeps its IDs: see
// TestT55BulkTargetsFrozenAfterPreview), so the tamper is the only way to ask
// the callback to run on targets other than the reviewed ones.

func guardBulkRig(t *testing.T, kind string) *guardRig {
	r := t55New(t, "", false, 4)
	rig := &guardRig{want: 3, writes: func() int { return len(r.writes()) }}
	rig.setSession = func(s *session.Session) {
		if s != nil && s.Writable() {
			s = session.New(session.Options{Profile: "test", Lookup: t55Class})
			if kind != "delete" {
				s.WithActions(actions.New(s, actions.Clients{V1: r.Net.V1, V2: r.Net.V2}, t55Ops()))
			}
		}
		r.l.SetSession(s)
	}
	rig.arm = func() { r.markFirst(3) }
	rig.plan = func() {
		r.press("A")
		if r.l.bulk == nil || r.l.bulk.chooser == nil {
			return // refused (no session, read only)
		}
		label := map[string]string{"delete": "Delete", "lock": "Lock account", "group": "Add to group"}[kind]
		for i := 0; i < 8; i++ {
			if c, _ := r.l.bulk.chooser.Selected(); strings.Contains(c.label(), label) {
				break
			}
			r.press("j")
		}
		if kind != "group" {
			r.press("enter")
			return
		}
		_, cmd := r.l.Update(uxKeyMsg(t, "enter"))
		if push, ok := execCmd(cmd, time.Second).(tui.PushScreenMsg); ok {
			push.Screen.(*ListScreen).onSelect(t55Group, "Staff")
			drive(r.l, r.l.Reveal())
		}
	}
	rig.edit = func() {
		if r.l.bulk != nil {
			r.l.bulk.ids[0] = "tampered"
		}
	}
	rig.cancel = func() { r.press("esc") }
	rig.keys = func() { guardStrayKeys(r.l) }
	rig.confirm = func() tea.Cmd {
		if r.l.bulk != nil && r.l.bulk.phase == bulkConfirm {
			if m := guardPhraseRe.FindStringSubmatch(r.l.View()); m != nil {
				r.typeText(m[1])
				r.press("enter")
			}
		}
		return guardFire(r.l, "y")
	}
	rig.run = func(c tea.Cmd) { drive(r.l, c) }
	return rig
}

func guardBulkSinks() []guardSink {
	return []guardSink{
		{"bulk delete each (typed)", func(t *testing.T) *guardRig { return guardBulkRig(t, "delete") }},
		{"bulk adapter lock (typed)", func(t *testing.T) *guardRig { return guardBulkRig(t, "lock") }},
		{"bulk add to group", func(t *testing.T) *guardRig { return guardBulkRig(t, "group") }},
	}
}

func TestWriteGuardMatrixT55(t *testing.T) {
	readOnly := session.New(session.Options{Profile: "reader", Role: "read_only", Lookup: func(string) (string, bool) { return "mutating", true }})
	good := func() *session.Session { return workflowTestSession() }
	zero := func(*guardRig) int { return 0 }
	wantN := func(r *guardRig) int { return r.want }
	exec := func(r *guardRig) { r.run(r.confirm()) }
	type scenario struct {
		name string
		sess func() *session.Session
		want func(*guardRig) int
		do   func(t *testing.T, r *guardRig)
	}
	scenarios := []scenario{
		{"no session", func() *session.Session { return nil }, zero, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan); exec(r) }},
		{"read only", func() *session.Session { return readOnly }, zero, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan); exec(r) }},
		{"plan only", good, zero, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan) }},
		{"edit after plan", good, zero, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan); r.edit(); exec(r) }},
		{"cancel", good, zero, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan); r.cancel(); exec(r) }},
		{"confirm without plan", good, zero, func(t *testing.T, r *guardRig) { call(r.arm); exec(r) }},
		{"arbitrary keys", good, zero, func(t *testing.T, r *guardRig) { call(r.arm); r.keys(); call(r.plan); r.keys() }},
		{"replay of used token", good, wantN, func(t *testing.T, r *guardRig) {
			call(r.arm)
			call(r.plan)
			c := r.confirm()
			r.run(c)
			if got := r.writes(); got != r.want {
				t.Fatalf("first run wrote %d, want %d", got, r.want)
			}
			r.run(c)
			r.run(r.confirm())
		}},
		{"confirmed (positive control)", good, wantN, func(t *testing.T, r *guardRig) { call(r.arm); call(r.plan); exec(r) }},
	}
	for _, sink := range guardBulkSinks() {
		for _, sc := range scenarios {
			t.Run(sink.name+"/"+sc.name, func(t *testing.T) {
				r := sink.build(t)
				r.setSession(sc.sess())
				sc.do(t, r)
				if got := r.writes(); got != sc.want(r) {
					t.Fatalf("writes = %d, want %d", got, sc.want(r))
				}
			})
		}
	}
}
