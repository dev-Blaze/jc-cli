package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// windowsMDMCreateMsg carries the POST/PUT result back to whichever Windows
// form started it (OMA-URI or registry). seq ties it to that one submission.
type windowsMDMCreateMsg struct {
	policyID   string
	policyName string
	err        error
	seq        int
}

// newV2ClientForWindowsMDM is overridable for tests.
var newV2ClientForWindowsMDM = api.NewV2Client

// windowsSameAction is true when two actions carry the same command, targets
// and execution payload: the form still says what was reviewed.
func windowsSameAction(a, b session.Action) bool {
	return slices.Equal(a.Argv, b.Argv) && slices.Equal(a.Targets, b.Targets) && bytes.Equal(a.Plan, b.Plan)
}

// windowsConfirm opens the shared confirmation for one reviewed action. The
// sensitive paths are passed here and to NewAction, never guessed later.
func windowsConfirm(sess *session.Session, a session.Action, before []byte, name string, sensitive []string, approve func(session.Action)) *component.Confirm {
	return component.NewConfirm(sess, session.NewPlan(sess, a, before, safe(name), sensitive...), approve)
}

// windowsWriteCmd is the one place a Windows policy is written. It is
// single-use (a replayed command writes nothing) and re-checks policy after the
// template lookup, immediately before the POST/PUT.
func windowsWriteCmd(sess *session.Session, a session.Action, seq int, editID string,
	resolve func(context.Context, *api.V2Client) (windows_mdm.CustomTemplate, error),
	body func(windows_mdm.CustomTemplate) map[string]any) tea.Cmd {
	var spent atomic.Bool
	newV2 := newV2ClientForWindowsMDM // this session's gated factory, fixed now
	return func() tea.Msg {
		if !spent.CompareAndSwap(false, true) {
			return windowsMDMCreateMsg{seq: seq, err: errors.New("write already submitted")}
		}
		if err := sess.Check(a); err != nil {
			return windowsMDMCreateMsg{seq: seq, err: err}
		}
		client, err := newV2()
		if err != nil {
			return windowsMDMCreateMsg{seq: seq, err: fmt.Errorf("building v2 client: %w", err)}
		}
		ctx := context.Background()
		tmpl, err := resolve(ctx, client)
		if err != nil {
			return windowsMDMCreateMsg{seq: seq, err: fmt.Errorf("resolving template: %w", err)}
		}
		if err := sess.Check(a); err != nil {
			return windowsMDMCreateMsg{seq: seq, err: err}
		}
		var raw []byte
		if editID != "" {
			raw, err = client.Update(ctx, "/policies/"+editID, body(tmpl))
		} else {
			raw, err = client.Create(ctx, "/policies", body(tmpl))
		}
		if err != nil {
			return windowsMDMCreateMsg{seq: seq, err: err}
		}
		var resp struct{ ID, Name string }
		_ = json.Unmarshal(raw, &resp)
		return windowsMDMCreateMsg{seq: seq, policyID: resp.ID, policyName: resp.Name}
	}
}

// windowsMarker is the focus marker, in cells and without colour.
func windowsMarker(focused bool) string {
	if focused {
		return style.Glyphs().Focus + " "
	}
	return strings.Repeat(" ", lipgloss.Width(style.Glyphs().Focus)+1)
}

// wrapLines wraps text to w cells, hard-breaking an unbroken path, and indents
// continuation lines. It returns at most max lines; the last one ends in an
// ellipsis when more were cut, so a very long path is never silently dropped.
func wrapLines(text string, w, indent, max int) []string {
	w = maxInt(w-indent, 8)
	pad := strings.Repeat(" ", indent)
	all := strings.Split(ansi.Hardwrap(ansi.Wordwrap(text, w, ""), w, true), "\n")
	if max > 0 && len(all) > max {
		all = append(all[:max-1], ansi.Truncate(all[max-1], w-1, "")+"…")
	}
	for i := range all {
		all[i] = pad + all[i]
	}
	return all
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// clipCells cuts a styled line to w cells.
func clipCells(s string, w int) string { return ansi.Truncate(s, w, "…") }

// windowsFormSize is the content size, with the unsized fallback.
func windowsFormSize(w, h int) (int, int) {
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 24
	}
	return w, h
}

// windowsListBindings adapts a PickList's bindings to a footer that never
// advertises a key that cannot move: next and previous are advertised only when
// the focused row (idx of n visible rows) has somewhere to go, and first/last
// keep working unadvertised. enterDesc names what Enter does on this screen.
func windowsListBindings(in []binding.Binding, idx, n int, enterDesc string) []binding.Binding {
	canDown, canUp := idx >= 0 && idx < n-1, idx > 0
	var out []binding.Binding
	for _, b := range in {
		keys, help := b.Key.Keys(), b.Key.Help()
		switch {
		case keys[0] == "enter" && help.Desc == "select":
			b = adv(groupNav, 95, "enter", enterDesc, keys, b.Handler, nil)
		case keys[0] == "j", keys[0] == "down" && len(keys) == 1: // the prompt has arrows only
			b = adv(groupNav, 70, keys[0], "next", keys, b.Handler, func() bool { return canDown })
		case keys[0] == "k", keys[0] == "up" && len(keys) == 1:
			b = adv(groupNav, 65, keys[0], "prev", keys, b.Handler, func() bool { return canUp })
		case keys[0] == "g", keys[0] == "G":
			b = hid(b.Handler, nil, keys...)
		}
		out = append(out, b)
	}
	return out
}

// windowsMDMTarget is the plan target of a policy that has no ID yet: its name
// with plain spaces swapped for no-break spaces. SanitizeArgv hides any target
// holding a plain space, which would leave the plan naming no target; the
// no-break space prints as a space and is not one to that rule.
func windowsMDMTarget(name string) string {
	return strings.Join(strings.Fields(name), "\u00a0")
}
