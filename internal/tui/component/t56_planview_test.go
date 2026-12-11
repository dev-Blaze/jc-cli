package component

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/charmbracelet/lipgloss"
)

// Two long targets must clip only the target list: Org and Count stay visible at 100 columns.
func TestT56PlanHeaderKeepsOrgAndCountBeforeTargets(t *testing.T) {
	d := session.Details{Verb: "run", Class: "destructive", Org: "ProdOrg", Count: 1, Command: "jc commands run",
		Targets: []string{strings.Repeat("a", 60), strings.Repeat("b", 60)}}
	for _, w := range []int{100, 80, 60} {
		v := (PlanView{Details: d, Width: w, Height: 12, Decision: "y: confirm"}).View()
		first := strings.Split(v, "\n")
		var head string
		for _, l := range first {
			if strings.Contains(l, "Org:") {
				head = l
			}
		}
		if !strings.Contains(head, "Org: ProdOrg | Count: 1 | Target: ") {
			t.Errorf("width %d: Org/Count clipped or reordered: %q", w, head)
		}
		for _, l := range first {
			if lipgloss.Width(l) > w {
				t.Errorf("width %d: line is %d cells", w, lipgloss.Width(l))
			}
		}
	}
}
