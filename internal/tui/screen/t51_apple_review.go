package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// appleReview owns the one open confirmation of an Apple authoring screen: the
// plan of a write, or the question of discarding unsaved edits. Both screens
// share it so they confirm the same way (lowercase y only, via the shared
// component.Confirm) and can never write without it.
type appleReview struct {
	confirm    *component.Confirm
	approved   *session.Action // set by the plan's confirmation callback
	discarded  bool            // set by the discard confirmation callback
	discarding bool            // confirm is the discard question, not a plan
	then       func() tea.Cmd  // what a confirmed discard does
}

type reviewOutcome int

const (
	reviewOpen      reviewOutcome = iota // still waiting for the user
	reviewApproved                       // the plan was confirmed and authorized
	reviewRefused                        // y was pressed but the session did not authorize
	reviewDeclined                       // the plan was cancelled
	reviewDiscarded                      // the discard was confirmed; run then
	reviewKept                           // the discard was declined
)

func (r *appleReview) open() bool { return r.confirm != nil }

// plan opens the confirmation of p, sized to the body.
func (r *appleReview) plan(s *session.Session, p *session.Plan, w, h int) {
	r.discarding = false
	r.confirm = component.NewConfirm(s, p, func(a session.Action) { r.approved = &a })
	r.size(w, h)
}

// discard asks question; confirming runs then.
func (r *appleReview) discard(question string, then func() tea.Cmd, w, h int) {
	r.discarded, r.discarding, r.then = false, true, then
	r.confirm = component.NewSimpleConfirm(question, func() { r.discarded = true })
	r.size(w, h)
}

func (r *appleReview) size(w, h int) {
	if r.confirm == nil {
		return
	}
	if w <= 0 || h <= 0 {
		w, h = 80, 20
	}
	r.confirm.SetSize(w, h)
}

// close drops an open plan without running anything.
func (r *appleReview) close() {
	if r.confirm != nil && !r.discarding {
		r.confirm.Invalidate()
	}
	r.confirm, r.approved, r.discarded, r.discarding, r.then = nil, nil, false, false, nil
}

// feed gives a key to the open confirmation and reports how it ended.
func (r *appleReview) feed(msg tea.KeyMsg) (reviewOutcome, session.Action) {
	c := r.confirm
	if c == nil {
		return reviewOpen, session.Action{}
	}
	c.Update(msg)
	switch {
	case r.approved != nil:
		a := *r.approved
		r.approved, r.confirm = nil, nil
		return reviewApproved, a
	case r.discarded:
		r.discarded, r.discarding, r.confirm = false, false, nil
		return reviewDiscarded, session.Action{}
	case !c.Confirming():
		asked := r.discarding
		r.confirm, r.discarding, r.then = nil, false, nil
		switch {
		case asked:
			return reviewKept, session.Action{}
		case msg.String() == "y":
			return reviewRefused, session.Action{}
		}
		return reviewDeclined, session.Action{}
	}
	return reviewOpen, session.Action{}
}

// bindings are the confirmation's keys. Lowercase y confirms and nothing else
// does (Y is "copy" elsewhere); while a phrase must be typed only esc is a binding.
func (r *appleReview) bindings(feed func(tea.KeyMsg) tea.Cmd) []binding.Binding {
	cancel := func() tea.Cmd { return feed(tea.KeyMsg{Type: tea.KeyEsc}) }
	if r.confirm == nil || r.confirm.Phase() == component.PhaseTyping {
		return []binding.Binding{adv(groupAct, 90, "esc", "cancel", []string{"esc"}, cancel, nil)}
	}
	return []binding.Binding{
		adv(groupAct, 100, "y", "confirm", []string{"y"}, func() tea.Cmd { return feed(keyRune('y')) }, nil),
		adv(groupAct, 90, "n/esc", "cancel", []string{"n", "esc"}, cancel, nil),
	}
}
