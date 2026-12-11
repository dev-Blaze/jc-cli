package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/filter"
	"github.com/TheJumpCloud/jc-cli/internal/schema"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// dashDrill is where Enter on a bar goes: a registry list with a query and
// sort applied (the destination the list's own filter prompt would produce),
// the policy status sample, or a bespoke screen.
type dashDrill struct {
	Resource string // registry key
	Query    string // EncodeDestinationQuery text
	Sort     string
	Label    string
	Sample   bool              // open the policy status sample instead of a registry list
	Screen   func() tui.Screen // a bespoke screen (MFA overview)
}

func eqQuery(field, value string) string {
	return EncodeDestinationQuery("", []filter.Expression{{Field: field, Operator: "eq", Value: value}})
}

func listDrill(resource, label, field, value string) *dashDrill {
	return &dashDrill{Resource: resource, Label: label, Query: eqQuery(field, value)}
}

// offlineDrill is devices whose last contact is more than days before asOf
// (the instant the counts were taken), oldest first.
func offlineDrill(days int, asOf time.Time) *dashDrill {
	cutoff := asOf.UTC().Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)
	return &dashDrill{
		Resource: "devices",
		Label:    fmt.Sprintf("devices offline more than %dd", days),
		Query:    EncodeDestinationQuery("", []filter.Expression{{Field: "lastContact", Operator: "lt", Value: cutoff}}),
		Sort:     "lastContact",
	}
}

func sampleDrill(bucket string) *dashDrill {
	return &dashDrill{Sample: true, Label: bucket + " policy statuses", Query: eqQuery("bucket", bucket)}
}

// barCount is how many bars a zone shows right now (0 until its data is in).
func (d *DashboardScreen) barCount(zone string) int {
	switch zone {
	case "attention":
		return len(d.attentionItems())
	case "user-status":
		if d.userAgg != nil {
			return 5
		}
	case "mfa", "sparkline":
		return 1
	case "policies":
		if pc := d.policyCompliance; pc != nil {
			if pc.Other > 0 {
				return 4
			}
			return 3
		}
	case "device-os":
		return len(d.osRows())
	case "connectivity":
		if d.deviceAgg != nil {
			return 4
		}
	case "events":
		return len(eventServices)
	}
	return 0
}

// moveZone moves focus to the next enabled widget (cards come before the first
// and after the last).
func (d *DashboardScreen) moveZone(dir int) {
	n := len(focusZones)
	i := d.focusIdx
	for step := 0; step <= n; step++ {
		i += dir
		if i >= n {
			i = -1
		} else if i < -1 {
			i = n - 1
		}
		if i == -1 || IsWidgetEnabled(zoneWidget(focusZones[i])) {
			break
		}
	}
	d.focusIdx, d.barIdx = i, 0
	d.updateViewport()
	d.ensureVisible()
}

// moveBar moves the focused bar within the zone, clamped.
func (d *DashboardScreen) moveBar(dir int) {
	if d.focusIdx < 0 {
		return
	}
	n := d.barCount(focusZones[d.focusIdx])
	d.barIdx = max(0, min(d.barIdx+dir, n-1))
	d.updateViewport()
	d.ensureVisible()
}

// ensureVisible scrolls the focused bar (and its widget's title, when both
// fit) into the viewport.
func (d *DashboardScreen) ensureVisible() {
	if !d.ready {
		return
	}
	if d.focusIdx < 0 {
		d.viewport.GotoTop()
		return
	}
	pos, ok := d.zoneAt[focusZones[d.focusIdx]]
	if !ok {
		return
	}
	line := pos.rows + d.barIdx
	if d.barCount(focusZones[d.focusIdx]) == 0 {
		line = pos.top
	}
	y, h := d.viewport.YOffset, d.viewport.Height
	switch {
	case line >= y+h:
		d.viewport.SetYOffset(line - h + 1)
	case pos.top < y:
		d.viewport.SetYOffset(pos.top)
	case line < y:
		d.viewport.SetYOffset(line)
	}
	if pos.top < d.viewport.YOffset && line-pos.top < h {
		d.viewport.SetYOffset(pos.top)
	}
}

func (d *DashboardScreen) canScroll(down bool) bool {
	if !d.ready {
		return false
	}
	if down {
		return !d.viewport.AtBottom()
	}
	return !d.viewport.AtTop()
}

// zoneName is the focused zone ("" while the stat cards have focus).
func (d *DashboardScreen) zoneName() string {
	if d.focusIdx < 0 || d.focusIdx >= len(focusZones) {
		return ""
	}
	return focusZones[d.focusIdx]
}

// drillFor is where Enter on the focused bar goes, or why it goes nowhere. A
// drill-down is offered only where the numbers behind the bar can be listed:
// no bar opens a query the count did not come from.
func (d *DashboardScreen) drillFor(zone string, bar int) (*dashDrill, string) {
	pick := func(n int, dr *dashDrill, what string) (*dashDrill, string) {
		if n <= 0 {
			return nil, "Nothing to open: " + what + " is 0"
		}
		return dr, ""
	}
	switch zone {
	case "attention":
		items := d.attentionItems()
		if bar < 0 || bar >= len(items) {
			return nil, ""
		}
		return items[bar].Drill, items[bar].NoDrill
	case "user-status":
		a := d.userAgg
		if a == nil {
			return nil, "User data is not loaded yet"
		}
		switch bar {
		case 1:
			return pick(a.Suspended, listDrill("users", "suspended users", "suspended", "true"), "Suspended")
		case 2:
			return pick(a.Locked, listDrill("users", "locked users", "account_locked", "true"), "Locked")
		case 3:
			return pick(a.Pending, listDrill("users", "pending users", "activated", "false"), "Pending")
		case 0:
			return nil, "No drill-down: Active is every user not locked, suspended or pending"
		}
		return nil, "No drill-down: these records have no activated flag to filter on"
	case "mfa":
		return &dashDrill{Label: "MFA overview", Screen: func() tui.Screen { return NewMFAOverviewScreen() }}, ""
	case "policies":
		pc := d.policyCompliance
		if pc == nil {
			return nil, "The policy sample is not loaded yet"
		}
		switch bar {
		case 0:
			return pick(pc.Applied, sampleDrill("applied"), "Applied")
		case 1:
			return pick(pc.Pending, sampleDrill("pending"), "Pending")
		case 2:
			return pick(pc.Failed, sampleDrill("failed"), "Failed")
		}
		return pick(pc.Other, sampleDrill("other"), "Other")
	case "device-os":
		rows := d.osRows()
		if bar < 0 || bar >= len(rows) {
			return nil, "Device data is not loaded yet"
		}
		if rows[bar].Label == "Unknown" {
			return nil, "No drill-down: these devices report no OS to filter on"
		}
		return listDrill("devices", rows[bar].Label+" devices", "os", rows[bar].Label), ""
	case "connectivity":
		a := d.deviceAgg
		if a == nil {
			return nil, "Device data is not loaded yet"
		}
		if bar == 3 {
			return pick(a.Offline-a.Never, offlineDrill(7, a.AsOf), "dated Offline")
		}
		return nil, "No drill-down: only Offline (>7d) has a verified last-contact filter"
	case "events":
		return nil, "No drill-down: Insights cannot be scoped to a service from here"
	case "sparkline":
		return nil, "No drill-down for the trend"
	}
	return nil, ""
}

// enter opens the focused card or bar.
func (d *DashboardScreen) enter() tea.Cmd {
	if d.focusIdx < 0 {
		return d.pushCardScreen()
	}
	dr, why := d.drillFor(focusZones[d.focusIdx], d.barIdx)
	if dr == nil {
		if why == "" {
			why = "Nothing to open here"
		}
		return flashCmd(why, component.Warn)
	}
	return d.openDrill(*dr)
}

// pushCardScreen navigates to the ListScreen for the currently selected stat card.
func (d *DashboardScreen) pushCardScreen() tea.Cmd {
	if d.gridCur < 0 || d.gridCur >= len(cardKeys) {
		return nil
	}
	entry, ok := d.entry(cardKeys[d.gridCur])
	if !ok {
		return nil
	}
	return func() tea.Msg { return tui.PushScreenMsg{Screen: NewListScreen(entry)} }
}

// openDrill pushes the destination as a list screen the way every other
// opener does (a PushScreenMsg).
func (d *DashboardScreen) openDrill(dr dashDrill) tea.Cmd {
	if dr.Screen != nil {
		s := dr.Screen()
		return func() tea.Msg { return tui.PushScreenMsg{Screen: s} }
	}
	var e tui.ResourceEntry
	if dr.Sample {
		if d.policyCompliance == nil {
			return flashCmd("The policy sample is not loaded yet", component.Warn)
		}
		e = sampleEntry(d.policyCompliance)
	} else {
		var ok bool
		if e, ok = d.entry(dr.Resource); !ok {
			return flashCmd("Cannot open: unknown destination "+safe(dr.Resource), component.Error)
		}
	}
	l := NewListScreenForDestination(e, session.Destination{Resource: e.Key, Query: dr.Query, Sort: dr.Sort})
	if l.destErr != "" {
		return flashCmd("Cannot open: "+safe(l.destErr), component.Error)
	}
	return func() tea.Msg { return tui.PushScreenMsg{Screen: l} }
}

// sampleEntry is a read-only list over the statuses the compliance bars were
// counted from (a snapshot: the rows do not change under the list).
func sampleEntry(pc *policyComplianceAgg) tui.ResourceEntry {
	rows := append([]json.RawMessage(nil), pc.Rows...)
	key := fmt.Sprintf("dash-policy-statuses-%d", pc.At.UnixNano())
	fields := []string{"policyName", "bucket", "status", "systemID", "policyID", "id", "startedAt", "endedAt"}
	var defs []schema.FieldDef
	for _, f := range fields {
		defs = append(defs, schema.FieldDef{Name: f, Type: "string", ReadOnly: true})
	}
	return tui.ResourceEntry{
		Key: key, DisplayName: "Policy Statuses (sample)", ClientType: tui.ClientV2,
		ListFunc: func(context.Context, *api.V2Client) ([]json.RawMessage, int, error) { return rows, len(rows), nil },
		Schema: schema.ResourceSchema{
			Resource: key, APIVersion: "v2", Verbs: []string{"list", "get"},
			DefaultFields: []string{"policyName", "bucket", "systemID", "endedAt"}, Fields: defs,
			IDField: "id", NameField: "policyName",
		},
	}
}
