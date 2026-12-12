package screen

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	tea "github.com/charmbracelet/bubbletea"
)

// policySample is the state of one policy-sample pass: the first policies of
// the list and the statuses read for each. The compliance bars are replaced
// only when every sampled policy has answered, so a refresh never shows a
// half-added total.
type policySample struct {
	epoch uint64
	want  []string // sampled policy IDs, list order
	names map[string]string
	n     *int // number of policies when the list was read to the end
	got   map[string]statusResult
	bad   map[string]string
}

// statusResult is one policy's statuses, counted.
type statusResult struct {
	applied, pending, failed, other int
	rows                            []json.RawMessage
	capped                          bool
}

// statusBucket sorts a policy status into the dashboard's four buckets.
func statusBucket(s string) string {
	switch strings.ToLower(s) {
	case "applied", "success":
		return "applied"
	case "pending":
		return "pending"
	case "failed", "error":
		return "failed"
	}
	return "other"
}

// countPolicyStatuses counts one policy's statuses and decorates each row with
// its bucket and the policy's name. A record that does not decode is an error:
// the compliance counts would read as complete.
func countPolicyStatuses(data []json.RawMessage, policyName string) (statusResult, error) {
	var out statusResult
	for i, raw := range data {
		var s struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return statusResult{}, fmt.Errorf("policy status %d of %d did not decode: %w %s compliance would be incomplete", i+1, len(data), err, style.Glyphs().Dash)
		}
		b := statusBucket(s.Status)
		switch b {
		case "applied":
			out.applied++
		case "pending":
			out.pending++
		case "failed":
			out.failed++
		default:
			out.other++
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		bb, _ := json.Marshal(b)
		nn, _ := json.Marshal(policyName)
		obj["bucket"], obj["policyName"] = bb, nn
		if row, err := json.Marshal(obj); err == nil {
			out.rows = append(out.rows, row)
		}
	}
	return out, nil
}

func (d *DashboardScreen) stamp(key string, res fetch.PageResult) {
	at := res.FetchedAt
	if at.IsZero() {
		at = d.clock()
	}
	d.updated[key] = at
}

// fail records a fetch error. The value already on screen stays (with its
// updated time); a retry is scheduled unless the budget is spent.
func (d *DashboardScreen) fail(key string, err error) tea.Cmd {
	d.loading[key] = false
	if cancelled(err) {
		return nil
	}
	text := fetchErrText(err)
	d.errors[key] = text
	if key == "policies" && d.need.policySample {
		d.loading[wkPolicies] = false
		d.errors[wkPolicies] = "policy list: " + text
	}
	d.updateViewport()
	return d.scheduleRetry(key, err)
}

func (d *DashboardScreen) ok(key string) {
	d.loading[key] = false
	delete(d.errors, key)
	delete(d.retries, key)
}

func (d *DashboardScreen) onCount(msg fetch.CountResultMsg) tea.Cmd {
	if msg.Err != nil {
		return d.fail(msg.ResourceKey, msg.Err)
	}
	d.ok(msg.ResourceKey)
	d.counts[msg.ResourceKey] = msg.Count
	d.capped[msg.ResourceKey] = false
	d.updated[msg.ResourceKey] = d.clock()
	d.updateViewport()
	return nil
}

// setCount is a count read from a list: exact when the server gave a total or
// the list ended, otherwise a lower bound.
func (d *DashboardScreen) setCount(key string, res fetch.PageResult) {
	n := len(res.Rows)
	if res.Total != nil {
		n = *res.Total
	}
	d.counts[key] = n
	d.capped[key] = !res.Complete && res.Total == nil
}

// onPage applies a list-shaped result: an aggregation, a count, a policy
// sample or one policy's statuses. On error the previous value is kept.
func (d *DashboardScreen) onPage(key string, res fetch.PageResult, err error) tea.Cmd {
	if err != nil {
		cmd := d.fail(key, err)
		if strings.HasPrefix(key, "dash:policy-status:") && !cancelled(err) {
			if id := strings.TrimPrefix(key, "dash:policy-status:"); d.inSample(id) {
				d.pol.bad[id] = fetchErrText(err)
				d.commitSample()
			}
		}
		return cmd
	}
	d.ok(key)
	var cmd tea.Cmd
	switch {
	case key == wkUserList:
		agg, aerr := aggregateUsersAt(res.Rows, d.clock().UTC())
		if aerr != nil {
			d.errors[key] = aerr.Error() // the previous aggregation stays
			break
		}
		agg.Capped, agg.ServerTotal = !res.Complete, nil
		if !res.Complete {
			agg.ServerTotal = res.Total
		}
		d.userAgg = agg
		d.stamp(key, res)
	case key == wkDeviceList:
		agg, aerr := aggregateDevices(res.Rows, d.clock().UTC())
		if aerr != nil {
			d.errors[key] = aerr.Error()
			break
		}
		agg.Capped, agg.ServerTotal = !res.Complete, nil
		if !res.Complete {
			agg.ServerTotal = res.Total
		}
		d.deviceAgg = agg
		d.stamp(key, res)
	case key == wkAlerts:
		open := 0
		for _, raw := range res.Rows {
			var a struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(raw, &a) == nil && a.Status == "ALERT_STATUS_OPEN" {
				open++
			}
		}
		d.alerts = &alertsAgg{Open: open, Capped: !res.Complete}
		d.stamp(key, res)
	case strings.HasPrefix(key, "dash:policy-status:"):
		d.onStatus(strings.TrimPrefix(key, "dash:policy-status:"), res)
	default:
		d.setCount(key, res)
		d.stamp(key, res)
		if key == "policies" && d.need.policySample {
			cmd = d.startSample(res)
		}
	}
	d.updateViewport()
	return cmd
}

func (d *DashboardScreen) inSample(id string) bool {
	if d.pol.epoch != d.epoch {
		return false
	}
	for _, w := range d.pol.want {
		if w == id {
			return true
		}
	}
	return false
}

// startSample takes the first policies of the list and asks for their statuses.
func (d *DashboardScreen) startSample(res fetch.PageResult) tea.Cmd {
	p := policySample{epoch: d.epoch, names: map[string]string{}, got: map[string]statusResult{}, bad: map[string]string{}}
	for _, raw := range res.Rows {
		if len(p.want) >= maxDashPolicies {
			break
		}
		var row struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &row) != nil || row.ID == "" {
			continue
		}
		p.want = append(p.want, row.ID)
		p.names[row.ID] = row.Name
	}
	switch {
	case res.Complete:
		n := len(res.Rows)
		p.n = &n
	case res.Total != nil:
		p.n = res.Total
	}
	d.pol = p
	d.loading[wkPolicies] = true
	delete(d.errors, wkPolicies)
	var cmds []tea.Cmd
	for _, id := range p.want {
		cmds = append(cmds, d.job(wkPolicyStatus(id), d.refreshing))
	}
	if len(p.want) == 0 {
		d.commitSample()
	}
	return tea.Batch(cmds...)
}

func (d *DashboardScreen) onStatus(id string, res fetch.PageResult) {
	if !d.inSample(id) {
		return
	}
	sr, err := countPolicyStatuses(res.Rows, d.pol.names[id])
	if err != nil {
		d.pol.bad[id] = err.Error()
		d.errors[wkPolicyStatus(id)] = err.Error()
	} else {
		sr.capped = !res.Complete
		d.pol.got[id] = sr
		delete(d.pol.bad, id)
	}
	d.commitSample()
}

// commitSample swaps the compliance bars for the new sample once every
// sampled policy has answered (or failed). With no usable answer the previous
// sample stays and the widget says why.
func (d *DashboardScreen) commitSample() {
	p := &d.pol
	if len(p.got)+len(p.bad) < len(p.want) {
		return
	}
	d.loading[wkPolicies] = false
	if len(p.want) > 0 && len(p.got) == 0 {
		why := ""
		for _, id := range p.want {
			if why = p.bad[id]; why != "" {
				break
			}
		}
		d.errors[wkPolicies] = fmt.Sprintf("all %d status reads failed: %s", len(p.want), why)
		return
	}
	delete(d.errors, wkPolicies)
	agg := &policyComplianceAgg{Sampled: len(p.want), N: p.n, At: d.clock()}
	for _, id := range p.want {
		r, ok := p.got[id]
		if !ok {
			continue
		}
		agg.Reported++
		agg.Applied += r.applied
		agg.Pending += r.pending
		agg.Failed += r.failed
		agg.Other += r.other
		agg.Capped = agg.Capped || r.capped
		agg.Rows = append(agg.Rows, r.rows...)
	}
	d.policyCompliance = agg
	d.updated[wkPolicies] = agg.At
}

func (d *DashboardScreen) onInsights(msg fetch.InsightsCountResultMsg) tea.Cmd {
	key := msg.ResourceKey
	if msg.Err != nil {
		if key == wkEvents {
			d.eventsErr = fetchErrText(msg.Err)
		}
		return d.fail(key, msg.Err)
	}
	d.ok(key)
	d.updated[key] = d.clock()
	switch {
	case key == wkEvents:
		d.eventsErr = ""
		d.eventCount = msg.Count
	case strings.HasPrefix(key, "dash:events-day:"):
		var dayOffset int
		fmt.Sscanf(strings.TrimPrefix(key, "dash:events-day:"), "%d", &dayOffset)
		if idx := sparklineDays - 1 - dayOffset; idx >= 0 && idx < sparklineDays {
			d.eventSparkline[idx] = msg.Count
			d.sparkHave[idx] = true
			d.sparklineReady = 0
			for _, h := range d.sparkHave {
				if h {
					d.sparklineReady++
				}
			}
		}
	case strings.HasPrefix(key, "dash:events:"):
		d.eventsByService[strings.TrimPrefix(key, "dash:events:")] = msg.Count
	}
	d.updateViewport()
	return nil
}

// timeText is the time of an "updated" stamp: an unambiguous UTC instant, the
// form the tables show for API timestamps.
func timeText(t time.Time) string { return t.UTC().Format(time.RFC3339) }
