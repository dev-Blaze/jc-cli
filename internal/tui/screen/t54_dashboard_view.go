package screen

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/lipgloss"
)

// barRow is one bar of a dashboard chart. Text, when set, replaces the number
// (loading, failed, stale, "0 (none)"): a missing value is never drawn as 0.
type barRow struct {
	Label string
	Value int
	Text  string
	// Num: Value is real even though Text is shown ("0 (none)", "12 (stale)").
	Num   bool
	Color lipgloss.TerminalColor
}

func (r barRow) numeric() bool { return r.Text == "" || r.Num }

// widgetBlock is a rendered widget: lines, and where its first bar row is.
type widgetBlock struct {
	zone    string
	lines   []string
	rowFrom int
}

// zonePos is where a zone sits in the scrollable content.
type zonePos struct{ top, rows int }

func (d *DashboardScreen) focusMarker(on bool) string {
	if on {
		return style.Glyphs().Focus + " "
	}
	return "  "
}

// renderBars draws labelled bars within width columns. The focused bar carries
// the focus glyph, so focus does not depend on colour.
func renderBars(rows []barRow, width, focus int, zoneFocused bool) []string {
	if len(rows) == 0 {
		return nil
	}
	labelW, valW, maxVal := 0, 0, 0
	vals := make([]string, len(rows))
	for i, r := range rows {
		labelW = max(labelW, lipgloss.Width(safe(r.Label)))
		vals[i] = r.Text
		if vals[i] == "" {
			vals[i] = fmt.Sprintf("%d", r.Value)
		}
		valW = max(valW, lipgloss.Width(vals[i]))
		if r.numeric() {
			maxVal = max(maxVal, r.Value)
		}
	}
	barW := width - 2 - labelW - valW - 2
	g := style.Glyphs()
	var out []string
	for i, r := range rows {
		marker := "  "
		if zoneFocused && i == focus {
			marker = g.Focus + " "
		}
		color := r.Color
		if color == nil {
			color = style.ColorPrimary
		}
		var bar string
		if barW >= 5 {
			filled := 0
			if maxVal > 0 && r.numeric() {
				filled = r.Value * barW / maxVal
			}
			bar = " " + lipgloss.NewStyle().Foreground(color).Render(strings.Repeat(g.Filled, filled)) +
				lipgloss.NewStyle().Foreground(style.ColorBorder).Render(strings.Repeat(g.Empty, barW-filled))
		}
		label := safe(r.Label)
		pad := strings.Repeat(" ", labelW-lipgloss.Width(label))
		val := strings.Repeat(" ", valW-lipgloss.Width(vals[i])) + vals[i]
		line := marker + lipgloss.NewStyle().Foreground(style.ColorDimText).Render(label+pad) + bar + " " + val
		out = append(out, fit(line, width))
	}
	return out
}

// loadingText is the loading state in words (a spinner alone is not a state).
func (d *DashboardScreen) loadingText() string {
	if style.Plain() {
		return "loading..."
	}
	return d.spinner.View() + " loading"
}

// loadingIndicator is kept for callers that want only the indicator.
func (d *DashboardScreen) loadingIndicator() string { return d.loadingText() }

// sourceState summarises the fetch keys behind one value.
type sourceState struct {
	loading bool
	err     string
	have    bool
	oldest  time.Time
}

func (d *DashboardScreen) sourceState(keys ...string) sourceState {
	var s sourceState
	for _, k := range keys {
		s.loading = s.loading || d.loading[k]
		if e := d.errors[k]; e != "" && s.err == "" {
			s.err = e
		}
		if t, ok := d.updated[k]; ok {
			s.have = true
			if s.oldest.IsZero() || t.Before(s.oldest) {
				s.oldest = t
			}
		}
	}
	return s
}

// caption says what state the data is in, in words: loading, refreshing,
// failed, "refresh failed" (the old value is still shown) and when it was
// last updated.
func (d *DashboardScreen) caption(keys ...string) string {
	s := d.sourceState(keys...)
	var parts []string
	if s.have { // first: a long error text is cut at the end, never the stamp
		parts = append(parts, "updated "+timeText(s.oldest))
	}
	switch {
	case s.loading && !s.have:
		parts = append(parts, d.loadingText())
	case s.loading:
		parts = append(parts, "refreshing")
	}
	switch {
	case s.err != "" && s.have:
		parts = append(parts, "refresh failed: "+safe(s.err))
	case s.err != "":
		parts = append(parts, "failed: "+safe(s.err)+" (r retries)")
	}
	return strings.Join(parts, " | ")
}

// block lays out a widget: title, captions, bars, extra lines.
func (d *DashboardScreen) block(zone, title string, captions []string, rows []barRow, width int, extra ...string) widgetBlock {
	focused := d.isZoneFocused(zone)
	b := widgetBlock{zone: zone}
	t := lipgloss.NewStyle().Bold(true).Foreground(style.ColorSecondary)
	if focused {
		t = t.Foreground(style.ColorHighlight)
	}
	b.lines = append(b.lines, fit(t.Render(d.focusMarker(focused)+safe(title)), width))
	for _, c := range captions {
		if c != "" {
			b.lines = append(b.lines, style.Help.Render(fit("  "+c, width)))
		}
	}
	b.rowFrom = len(b.lines)
	b.lines = append(b.lines, renderBars(rows, width, d.barIdx, focused)...)
	for _, e := range extra {
		b.lines = append(b.lines, fit("  "+e, width))
	}
	return b
}

// joinBlocks stacks blocks with a blank line between, and records where each
// zone starts relative to base.
func (d *DashboardScreen) joinBlocks(blocks []widgetBlock, base int) string {
	var lines []string
	for _, b := range blocks {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		d.zoneAt[b.zone] = zonePos{top: base + len(lines), rows: base + len(lines) + b.rowFrom}
		lines = append(lines, b.lines...)
	}
	return strings.Join(lines, "\n")
}

// widgetWidth is the width a widget may use in the current column layout.
func (d *DashboardScreen) widgetWidth(columns int) int {
	w := d.width
	if columns > 1 {
		w = d.width/2 - 1
	}
	return max(w, 20)
}

// renderContent builds the full scrollable content for the viewport.
func (d *DashboardScreen) renderContent() string {
	d.zoneAt = make(map[string]zonePos)
	var parts []string
	line := 0
	add := func(s string) {
		if s == "" {
			return
		}
		parts = append(parts, s)
		line += strings.Count(s, "\n") + 2 // the block and the blank line after it
	}
	add(d.renderStatCards())
	columns := d.responsiveColumns()
	w := d.widgetWidth(1)
	if IsWidgetEnabled("attention") {
		b := d.attentionBlock(w)
		add(d.joinBlocks([]widgetBlock{b}, line))
	}
	left := d.leftBlocks(d.widgetWidth(columns))
	right := d.rightBlocks(d.widgetWidth(columns))
	if columns == 1 {
		add(d.joinBlocks(append(left, right...), line))
	} else {
		l := d.joinBlocks(left, line)
		r := d.joinBlocks(right, line)
		half := d.width / 2
		add(lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(half).Render(l), lipgloss.NewStyle().Width(half).Render(r)))
	}
	return strings.Join(parts, "\n\n")
}

func (d *DashboardScreen) responsiveColumns() int {
	if d.width >= 90 {
		return 2
	}
	return 1
}

// countValue is a stat card's value in words: the number (a lower bound gets a
// +, an old value after a failed refresh gets (stale)), a loading indicator
// or "failed".
func (d *DashboardScreen) countValue(key string) string {
	text, have, errKey := "", false, key
	switch key {
	case "users":
		errKey = "users"
		if a := d.userAgg; a != nil {
			have, errKey = true, wkUserList
			n := a.Total
			if a.ServerTotal != nil {
				n = *a.ServerTotal
			}
			text = fmt.Sprintf("%d", n)
			if a.Capped && a.ServerTotal == nil {
				text += "+"
			}
		} else if _, ok := d.updated["users"]; ok {
			have, text = true, fmt.Sprintf("%d", d.counts["users"])
		} else if _, ok := d.errors[wkUserList]; ok {
			errKey = wkUserList
		}
	case "devices":
		errKey = "devices"
		if a := d.deviceAgg; a != nil {
			have, errKey = true, wkDeviceList
			n := a.Total
			if a.ServerTotal != nil {
				n = *a.ServerTotal
			}
			text = fmt.Sprintf("%d", n)
			if a.Capped && a.ServerTotal == nil {
				text += "+"
			}
		} else if _, ok := d.updated["devices"]; ok {
			have, text = true, fmt.Sprintf("%d", d.counts["devices"])
		} else if _, ok := d.errors[wkDeviceList]; ok {
			errKey = wkDeviceList
		}
	default:
		if _, ok := d.updated[key]; ok {
			have, text = true, fmt.Sprintf("%d", d.counts[key])
			if d.capped[key] {
				text += "+"
			}
		}
	}
	switch {
	case have && d.errors[errKey] != "":
		return text + " (stale)"
	case have:
		return text
	case d.errors[errKey] != "":
		return "failed"
	}
	return d.loadingText()
}

// renderStatCards renders resource counts as a row of styled cards.
func (d *DashboardScreen) renderStatCards() string {
	type cardInfo struct {
		label string
		key   string
		color lipgloss.TerminalColor
	}
	cards := []cardInfo{
		{"Users", "users", style.ColorSecondary},
		{"Devices", "devices", style.ColorSuccess},
		{"User Groups", "user-groups", style.ColorPrimary},
		{"Device Groups", "device-groups", style.ColorHighlight},
		{"Commands", "commands", style.ColorWarning},
		{"Policies", "policies", style.ColorSecondary},
		{"Apps", "apps", style.ColorSuccess},
	}

	cardsPerRow := 4
	if d.responsiveColumns() == 1 {
		cardsPerRow = 3
	}
	cardWidth := 18
	if d.width > 0 {
		cardWidth = max(d.width/cardsPerRow-1, 14)
	}

	var rows, currentRow []string
	for i, c := range cards {
		card := component.StatCard{
			Label:    c.label,
			Value:    d.countValue(c.key),
			Color:    d.cardColor(c.key, c.color),
			Width:    cardWidth,
			Selected: d.focusIdx < 0 && d.gridCur == i,
		}
		currentRow = append(currentRow, card.View())
		if len(currentRow) >= cardsPerRow {
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, currentRow...))
			currentRow = nil
		}
	}
	if len(currentRow) > 0 {
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, currentRow...))
	}
	return strings.Join(rows, "\n")
}

// cardColor returns a health-coded color for a stat card based on aggregation data.
// When no data is available, the static fallback color is returned.
func (d *DashboardScreen) cardColor(key string, fallback lipgloss.TerminalColor) lipgloss.TerminalColor {
	switch key {
	case "users":
		if d.userAgg != nil && d.userAgg.Total > 0 {
			badPct := float64(d.userAgg.Suspended+d.userAgg.Locked) / float64(d.userAgg.Total) * 100
			if badPct > 25 {
				return style.ColorError
			}
			if badPct > 10 {
				return style.ColorWarning
			}
		}
	case "devices":
		// Devices with an unparsable lastContact have no connectivity bucket.
		if d.deviceAgg != nil && d.deviceAgg.Total-d.deviceAgg.BadLastContact > 0 {
			known := d.deviceAgg.Total - d.deviceAgg.BadLastContact
			offlinePct := float64(d.deviceAgg.Offline) / float64(known) * 100
			if offlinePct > 50 {
				return style.ColorError
			}
			if offlinePct > 25 {
				return style.ColorWarning
			}
		}
	}
	return fallback
}

// recordCaption is the caption of a widget fed by a record read, with the
// partial note when the read hit its cap.
func (d *DashboardScreen) recordCaption(key string, capped bool, got int, total *int, noun string) []string {
	out := []string{d.caption(key)}
	if capped {
		of := "of more"
		if total != nil {
			of = fmt.Sprintf("of %d", *total)
		}
		out = append([]string{fmt.Sprintf("partial: first %d %s %s", got, of, noun)}, out...)
	}
	return out
}

// leftBlocks: user status, MFA, policy compliance.
func (d *DashboardScreen) leftBlocks(w int) []widgetBlock {
	var out []widgetBlock
	if IsWidgetEnabled("user-status") {
		var rows []barRow
		var caps []string
		if a := d.userAgg; a != nil {
			rows = []barRow{
				{Label: "Active", Value: a.Active, Color: style.ColorSuccess},
				{Label: "Suspended", Value: a.Suspended, Color: style.ColorWarning},
				{Label: "Locked", Value: a.Locked, Color: style.ColorError},
				{Label: "Pending", Value: a.Pending, Color: style.ColorWarning},
				{Label: "Unknown", Value: a.Unknown, Color: style.ColorMuted},
			}
			caps = append(d.recordCaption(wkUserList, a.Capped, a.Total, a.ServerTotal, "users"), "each user counted once: locked, suspended, pending, active")
		} else {
			caps = []string{d.caption(wkUserList)}
		}
		out = append(out, d.block("user-status", "User Status", caps, rows, w))
	}
	if IsWidgetEnabled("mfa") {
		out = append(out, d.mfaBlock(w))
	}
	if IsWidgetEnabled("policy-compliance") {
		out = append(out, d.policyBlock(w))
	}
	return out
}

func (d *DashboardScreen) mfaBlock(w int) widgetBlock {
	var caps []string
	var extra []string
	if a := d.userAgg; a != nil {
		caps = d.recordCaption(wkUserList, a.Capped, a.Total, a.ServerTotal, "users")
		switch {
		case a.Total == 0:
			extra = []string{"0 users"}
		case a.MFASeen == 0:
			extra = []string{"unavailable: user records carry no mfaEnrollment.overallStatus"}
		default:
			pct := a.MFAOn * 100 / a.Total
			barW := max(w-20, 5)
			filled := barW * a.MFAOn / a.Total
			g := style.Glyphs()
			extra = []string{
				fmt.Sprintf("%d of %d enrolled (%d%%)", a.MFAOn, a.Total, pct),
				"[" + strings.Repeat(g.Filled, filled) + strings.Repeat(g.Empty, barW-filled) + "]",
			}
			if u := a.Total - a.MFASeen; u > 0 {
				extra = append(extra, fmt.Sprintf("%d users have no enrollment status", u))
			}
		}
	} else {
		caps = []string{d.caption(wkUserList)}
	}
	return d.block("mfa", "MFA Adoption (overall status)", caps, nil, w, extra...)
}

// policySampleLabel names the sample: first min(5,N) of N, or N unknown.
func policySampleLabel(pc *policyComplianceAgg) string {
	switch {
	case pc.N != nil && pc.Sampled == 0:
		return "no policies (0)"
	case pc.N != nil:
		return fmt.Sprintf("sample: first %d of %d policies", pc.Sampled, *pc.N)
	}
	return fmt.Sprintf("sample: first %d of ? policies (total unknown)", pc.Sampled)
}

func (d *DashboardScreen) policyBlock(w int) widgetBlock {
	pc := d.policyCompliance
	var caps []string
	var rows []barRow
	if pc != nil {
		caps = append(caps, policySampleLabel(pc))
		if pc.Reported < pc.Sampled {
			caps = append(caps, fmt.Sprintf("partial: %d of %d sampled policies reported", pc.Reported, pc.Sampled))
		}
		if pc.Capped {
			caps = append(caps, fmt.Sprintf("partial: a status list stopped at %d", dashStatusCap))
		}
		rows = []barRow{
			{Label: "Applied", Value: pc.Applied, Color: style.ColorSuccess},
			{Label: "Pending", Value: pc.Pending, Color: style.ColorWarning},
			{Label: "Failed", Value: pc.Failed, Color: style.ColorError},
		}
		if pc.Other > 0 {
			rows = append(rows, barRow{Label: "Other", Value: pc.Other, Color: style.ColorMuted})
		}
	}
	caps = append(caps, d.caption(wkPolicies))
	return d.block("policies", "Policy Compliance", caps, rows, w)
}

// rightBlocks: device OS, connectivity, events, trend.
func (d *DashboardScreen) rightBlocks(w int) []widgetBlock {
	var out []widgetBlock
	if IsWidgetEnabled("device-os") {
		var rows []barRow
		caps := []string{d.caption(wkDeviceList)}
		if a := d.deviceAgg; a != nil {
			rows = d.osRows()
			caps = d.recordCaption(wkDeviceList, a.Capped, a.Total, a.ServerTotal, "devices")
		}
		out = append(out, d.block("device-os", "Device OS Distribution", caps, rows, w))
	}
	if IsWidgetEnabled("connectivity") {
		var rows []barRow
		var extra []string
		caps := []string{d.caption(wkDeviceList)}
		if a := d.deviceAgg; a != nil {
			caps = d.recordCaption(wkDeviceList, a.Capped, a.Total, a.ServerTotal, "devices")
			rows = []barRow{
				{Label: "Online (<1h)", Value: a.Online, Color: style.ColorSuccess},
				{Label: "Recent (<24h)", Value: a.Recent, Color: style.ColorSecondary},
				{Label: "Stale (<7d)", Value: a.Stale, Color: style.ColorWarning},
				{Label: "Offline (>7d)", Value: a.Offline, Color: style.ColorError},
			}
			if a.Never > 0 {
				extra = append(extra, fmt.Sprintf("Offline includes %d never-contacted devices (the drill-down lists the dated ones)", a.Never))
			}
			if n := a.BadLastContact; n > 0 {
				extra = append(extra, fmt.Sprintf("%d of %d devices have a last-contact time that could not be parsed (not counted above)", n, a.Total))
			}
		}
		out = append(out, d.block("connectivity", "Device Connectivity", caps, rows, w, extra...))
	}
	if IsWidgetEnabled("events") {
		out = append(out, d.eventsBlock(w))
	}
	if IsWidgetEnabled("sparkline") {
		out = append(out, d.trendBlock(w))
	}
	return out
}

// osRows is the OS distribution in a fixed order: the usual systems first, the
// rest alphabetically.
func (d *DashboardScreen) osRows() []barRow {
	if d.deviceAgg == nil {
		return nil
	}
	var rows []barRow
	for _, it := range buildOSBarItems(d.deviceAgg.OSCounts) {
		rows = append(rows, barRow{Label: it.Label, Value: it.Value, Color: it.Color})
	}
	return rows
}

func (d *DashboardScreen) eventsBlock(w int) widgetBlock {
	colors := map[string]lipgloss.TerminalColor{
		"sso": style.ColorPrimary, "directory": style.ColorSecondary, "ldap": style.ColorWarning,
		"radius": style.ColorHighlight, "mdm": style.ColorSuccess,
	}
	var rows []barRow
	var keys []string
	missing := 0
	for _, svc := range eventServices {
		key := wkEventService(svc)
		keys = append(keys, key)
		v, have := d.eventsByService[svc]
		r := barRow{Label: strings.ToUpper(svc), Value: v, Color: colors[svc]}
		switch {
		case have && d.errors[key] != "":
			r.Text, r.Num = fmt.Sprintf("%d (stale)", v), true
		case have && v == 0:
			r.Text, r.Num = "0 (none)", true
		case have:
		case d.errors[key] != "":
			r.Text, missing = "failed", missing+1
		case d.loading[key]:
			r.Text = "loading"
		default:
			r.Text, missing = "-", missing+1
		}
		rows = append(rows, r)
	}
	caps := []string{d.caption(append(keys, wkEvents)...)}
	if missing > 0 {
		caps = append([]string{fmt.Sprintf("partial: %d of %d services have no value yet", missing, len(eventServices))}, caps...)
	}
	if _, ok := d.updated[wkEvents]; ok && d.eventsErr == "" {
		caps = append([]string{fmt.Sprintf("all services, 24h: %d events", d.eventCount)}, caps...)
	}
	return d.block("events", "Events by Service (24h)", caps, rows, w)
}

func (d *DashboardScreen) trendBlock(w int) widgetBlock {
	var keys []string
	for i := 0; i < sparklineDays; i++ {
		keys = append(keys, wkEventDay(sparklineDays-1-i))
	}
	caps := []string{d.caption(keys...)}
	var extra []string
	if d.sparklineReady >= sparklineDays {
		now := d.clock().UTC()
		g := style.Glyphs()
		blocks := []rune(g.Spark)
		maxV, minV := 0, d.eventSparkline[0]
		for _, v := range d.eventSparkline {
			maxV, minV = max(maxV, v), min(minV, v)
		}
		var spark, labels strings.Builder
		for i, v := range d.eventSparkline {
			idx := 0
			if maxV > 0 {
				idx = v * (len(blocks) - 1) / maxV
			}
			spark.WriteString(strings.Repeat(string(blocks[idx]), 3))
			labels.WriteString(fmt.Sprintf("%-3s", now.AddDate(0, 0, -(sparklineDays - 1 - i)).Format("Mon")[:2]))
		}
		extra = []string{spark.String(), labels.String(), fmt.Sprintf("min:%d  max:%d", minV, maxV)}
		if maxV == 0 {
			extra = append(extra, "0 events on each of the 7 days (none, not missing)")
		}
	} else if d.sparklineReady > 0 {
		caps = append([]string{fmt.Sprintf("partial: %d of %d days have a value", d.sparklineReady, sparklineDays)}, caps...)
	}
	return d.block("sparkline", "Event Trend (7 days)", caps, nil, w, extra...)
}

// renderLeftWidgets renders the left column (kept for tests and callers that
// want the text only).
func (d *DashboardScreen) renderLeftWidgets(columns int) string {
	return d.joinBlocks(d.leftBlocks(d.widgetWidth(columns)), 0)
}

// renderRightWidgets renders the right column.
func (d *DashboardScreen) renderRightWidgets(columns int) string {
	return d.joinBlocks(d.rightBlocks(d.widgetWidth(columns)), 0)
}

// titleLine is the screen's one-line header: its name and the overall state.
func (d *DashboardScreen) titleLine() string {
	t := style.Title.Render("Organization Dashboard")
	switch {
	case d.anyLoading():
		return t + "  " + style.Help.Render("refreshing")
	case len(d.errors) > 0:
		return t + "  " + style.Error.Render("some data failed (see each widget)")
	}
	return t
}

// statusLine is the one line under the content.
func (d *DashboardScreen) statusLine() string {
	var parts []string
	if d.anyLoading() {
		parts = append(parts, "Fetching data... "+d.loadingText())
	}
	if p := d.scrollIndicator(); p != "" {
		parts = append(parts, p)
	}
	if d.refreshInterval > 0 {
		parts = append(parts, fmt.Sprintf("auto:%s", d.refreshInterval))
	}
	return style.Help.Render(fit(strings.Join(parts, "  "), max(d.width, 1)))
}

// scrollIndicator returns a position label based on viewport scroll percentage.
func (d *DashboardScreen) scrollIndicator() string {
	if !d.ready {
		return ""
	}
	pct := d.viewport.ScrollPercent()
	switch {
	case pct <= 0:
		return "[Top]"
	case pct >= 1:
		return "[Bot]"
	default:
		return fmt.Sprintf("[%d%%]", int(pct*100))
	}
}

// buildOSBarItems converts an OS count map to BarItems in a fixed order: the
// usual systems first, any others alphabetically.
func buildOSBarItems(osCounts map[string]int) []component.BarItem {
	order := []string{"Mac OS X", "Windows", "Linux", "Ubuntu"}
	colors := map[string]lipgloss.TerminalColor{
		"Mac OS X": style.ColorSecondary,
		"Windows":  style.ColorPrimary,
		"Linux":    style.ColorWarning,
		"Ubuntu":   style.ColorWarning,
	}
	seen := make(map[string]bool)
	var items []component.BarItem
	for _, name := range order {
		if count, ok := osCounts[name]; ok {
			color := colors[name]
			if color == nil {
				color = style.ColorMuted
			}
			items = append(items, component.BarItem{Label: name, Value: count, Color: color})
			seen[name] = true
		}
	}
	var rest []string
	for name := range osCounts {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range rest {
		items = append(items, component.BarItem{Label: name, Value: osCounts[name], Color: style.ColorMuted})
	}
	return items
}
