package screen

import (
	"fmt"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/filter"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/lipgloss"
)

// attnItem is one row of the Attention panel. Every number comes from data the
// dashboard already read with fields the CLI documents; a figure that cannot be
// had says "unavailable" and why, never a guess.
type attnItem struct {
	Label string
	Text  string     // the value, or its state in words
	Count int        // meaningful when Known
	Known bool       // a number is on screen (it may be stale or partial)
	Drill *dashDrill // nil unless the count can be listed
	// NoDrill says why Enter does nothing here.
	NoDrill string
}

// withState adds the state of the fetches behind text: a stale value after a
// failed refresh says so, a value being refreshed says so.
func (d *DashboardScreen) withState(have bool, text string, keys ...string) string {
	s := d.sourceState(keys...)
	switch {
	case !have && s.loading:
		return d.loadingText()
	case !have && s.err != "":
		return "failed: " + safe(s.err)
	case !have:
		return "-"
	case s.err != "":
		return text + " (stale: refresh failed)"
	case s.loading:
		return text + " (refreshing)"
	}
	return text
}

func countText(n int, capped bool) string {
	switch {
	case n == 0 && !capped:
		return "0 (none)"
	case capped:
		return fmt.Sprintf("%d+ (partial)", n)
	}
	return fmt.Sprintf("%d", n)
}

// attentionItems is the panel's five rows, always in this order.
func (d *DashboardScreen) attentionItems() []attnItem {
	items := make([]attnItem, 5)

	// Locked users.
	it := attnItem{Label: "Locked users"}
	if a := d.userAgg; a != nil {
		it.Count, it.Known = a.Locked, true
		it.Text = d.withState(true, countText(a.Locked, a.Capped), wkUserList)
		it.Drill, it.NoDrill = d.drillFor("user-status", 2)
	} else {
		it.Text, it.NoDrill = d.withState(false, "", wkUserList), "Locked users are not loaded yet"
	}
	items[0] = it

	// Devices offline more than 30 days.
	it = attnItem{Label: "Devices offline >30d"}
	if a := d.deviceAgg; a != nil {
		it.Count, it.Known = a.Offline30, true
		text := countText(a.Offline30, a.Capped)
		if a.Never > 0 {
			text += fmt.Sprintf(", plus %d never contacted", a.Never)
		}
		it.Text = d.withState(true, text, wkDeviceList)
		if a.Offline30 > 0 {
			it.Drill = offlineDrill(30, a.AsOf)
		} else {
			it.NoDrill = "Nothing to open: Devices offline >30d is 0"
		}
	} else {
		it.Text, it.NoDrill = d.withState(false, "", wkDeviceList), "Devices are not loaded yet"
	}
	items[1] = it

	// Failed policy results (the sample, not the tenant).
	it = attnItem{Label: "Failed policy results"}
	if pc := d.policyCompliance; pc != nil {
		it.Count, it.Known = pc.Failed, true
		text := countText(pc.Failed, false) + " in " + strings.TrimPrefix(policySampleLabel(pc), "sample: ")
		if pc.Reported < pc.Sampled {
			text += fmt.Sprintf(" (%d of %d reported)", pc.Reported, pc.Sampled)
		}
		it.Text = d.withState(true, text, wkPolicies)
		if pc.Failed > 0 {
			it.Drill = sampleDrill("failed")
		} else {
			it.NoDrill = "Nothing to open: Failed policy results is 0"
		}
	} else {
		it.Text, it.NoDrill = d.withState(false, "", wkPolicies), "The policy sample is not loaded yet"
	}
	items[2] = it

	// Active (open) alerts.
	it = attnItem{Label: "Active alerts"}
	if a := d.alerts; a != nil {
		it.Count, it.Known = a.Open, true
		it.Text = d.withState(true, countText(a.Open, a.Capped), wkAlerts)
		if a.Open > 0 {
			it.Drill = &dashDrill{Resource: "alerts", Label: "open alerts", Query: EncodeDestinationQuery("", []filter.Expression{{Field: "status", Operator: "eq", Value: "ALERT_STATUS_OPEN"}})}
		} else {
			it.NoDrill = "Nothing to open: Active alerts is 0"
		}
	} else {
		it.Text, it.NoDrill = d.withState(false, "", wkAlerts), "Alerts are not loaded yet"
		if s := d.sourceState(wkAlerts); s.err != "" {
			it.Text = "unavailable: " + safe(s.err)
		}
	}
	items[3] = it

	// Passwords expiring.
	it = attnItem{Label: fmt.Sprintf("Passwords expiring <=%dd", pwWarnDays)}
	it.NoDrill = "No drill-down: no verified server filter for password expiry dates"
	if a := d.userAgg; a != nil {
		if a.PWSeen == 0 && a.Total > 0 {
			it.Text = "unavailable: no user record reports password_expiration_date or password_expired"
		} else {
			it.Count, it.Known = a.PWExpiring, true
			text := countText(a.PWExpiring, a.Capped)
			if a.PWExpired > 0 {
				text += fmt.Sprintf(", %d already expired", a.PWExpired)
			}
			if a.PWBad > 0 {
				text += fmt.Sprintf(", %d unreadable dates", a.PWBad)
			}
			it.Text = d.withState(true, text, wkUserList)
		}
	} else {
		it.Text = d.withState(false, "", wkUserList)
	}
	items[4] = it
	return items
}

// attentionBlock renders the panel.
func (d *DashboardScreen) attentionBlock(w int) widgetBlock {
	items := d.attentionItems()
	focused := d.isZoneFocused("attention")
	b := widgetBlock{zone: "attention"}
	t := lipgloss.NewStyle().Bold(true).Foreground(style.ColorSecondary)
	if focused {
		t = t.Foreground(style.ColorHighlight)
	}
	b.lines = append(b.lines, fit(t.Render(d.focusMarker(focused)+"Attention"), w))
	b.lines = append(b.lines, style.Help.Render(fit("  counts from the data below; enter opens the focused item when its rows can be listed", w)))
	b.rowFrom = len(b.lines)
	labelW := 0
	for _, it := range items {
		labelW = max(labelW, lipgloss.Width(it.Label))
	}
	for i, it := range items {
		marker := "  "
		if focused && i == d.barIdx {
			marker = style.Glyphs().Focus + " "
		}
		text := it.Text
		if it.Known && it.Count > 0 {
			text = style.Error.Render(text)
		}
		line := marker + it.Label + strings.Repeat(" ", labelW-lipgloss.Width(it.Label)) + "  " + text
		if focused && i == d.barIdx && it.Drill != nil {
			line += "  [enter] open"
		}
		b.lines = append(b.lines, fit(line, w))
	}
	return b
}
