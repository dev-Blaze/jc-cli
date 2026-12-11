package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/filter"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	tea "github.com/charmbracelet/bubbletea"
)

// Request budget of one refresh. Nothing here reads a whole tenant without a
// bound: a result that hits a cap says so (partial) instead of passing for
// the full count.
const (
	dashConcurrency = 4     // requests in flight at once
	dashRecordCap   = 10000 // user/device rows read for the aggregations
	dashCountCap    = 2000  // rows read only to count a V2 list (no totalCount)
	dashStatusCap   = 1000  // statuses read per sampled policy
	dashAlertCap    = 1000  // open alerts read
	dashTimeout     = 60 * time.Second
)

// wkAlerts is the open-alerts fetch (Attention panel).
const wkAlerts = "dash:alerts"

// dashPageMsg is a capped, paged projection result. Generation is the key's
// request generation; a reply that is not the current one is dropped.
type dashPageMsg struct {
	Key        string
	Generation int64
	Result     fetch.PageResult
	Err        error
}

// dashRun is one refresh epoch: a context to cancel its requests and a
// semaphore that caps how many run at once.
type dashRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{}
}

func newDashRun() *dashRun {
	ctx, cancel := context.WithCancel(context.Background())
	return &dashRun{ctx: ctx, cancel: cancel, sem: make(chan struct{}, dashConcurrency)}
}

// limit runs c once a slot is free; a cancelled epoch never starts it.
func (r *dashRun) limit(c tea.Cmd) tea.Cmd {
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case r.sem <- struct{}{}:
		case <-r.ctx.Done():
			return nil
		}
		defer func() { <-r.sem }()
		if r.ctx.Err() != nil {
			return nil
		}
		return c()
	}
}

// dashNeeds is what the enabled widgets need fetched. A widget that is off
// asks for nothing.
type dashNeeds struct {
	userRecords   bool // user rows: status, MFA, locked, expiring passwords
	deviceRecords bool // device rows: OS, connectivity, offline >30d
	policySample  bool // the first policies and their statuses
	alerts        bool
	events        bool // per-service counts and the 24h total
	trend         bool // seven daily counts
}

func (d *DashboardScreen) needs() dashNeeds {
	on := IsWidgetEnabled
	return dashNeeds{
		userRecords:   on("user-status") || on("mfa") || on("attention"),
		deviceRecords: on("device-os") || on("connectivity") || on("attention"),
		policySample:  on("policy-compliance") || on("attention"),
		alerts:        on("attention"),
		events:        on("events"),
		trend:         on("sparkline"),
	}
}

func (n dashNeeds) sig() string { return fmt.Sprintf("%+v", n) }

// plannedKeys lists every fetch key one refresh issues.
func (d *DashboardScreen) plannedKeys(n dashNeeds) []string {
	var keys []string
	for _, res := range dashResources {
		keys = append(keys, res.Key)
	}
	if n.userRecords {
		keys = append(keys, wkUserList)
	} else {
		keys = append(keys, "users") // a count is all the card needs
	}
	if n.deviceRecords {
		keys = append(keys, wkDeviceList)
	} else {
		keys = append(keys, "devices")
	}
	if n.alerts {
		keys = append(keys, wkAlerts)
	}
	if n.events {
		keys = append(keys, wkEvents)
		for _, svc := range eventServices {
			keys = append(keys, wkEventService(svc))
		}
	}
	if n.trend {
		for i := 0; i < sparklineDays; i++ {
			keys = append(keys, wkEventDay(sparklineDays-1-i))
		}
	}
	return keys
}

// entry is the registry entry for a resource key.
func (d *DashboardScreen) entry(key string) (tui.ResourceEntry, bool) {
	if d.registry == nil {
		d.registry = tui.RegistryByKey()
	}
	e, ok := d.registry[key]
	return e, ok
}

func dashSource(f *fetch.Fetcher, e tui.ResourceEntry, q listQuery) pageSource {
	server := e.ListFunc == nil && e.ListEndpoint != "" && e.Schema.FilterSupport &&
		(e.ClientType == tui.ClientV1 || e.ClientType == tui.ClientV2)
	return pageSource{entry: e, q: q, server: server, fetcher: f}
}

// openAlertsQuery is the one query behind the Attention count and its drill-down.
func openAlertsQuery() listQuery {
	return listQuery{Filters: []filter.Expression{{Field: "status", Operator: "eq", Value: "ALERT_STATUS_OPEN"}}}
}

// job issues the fetch for key: it takes a new generation, marks the key
// loading, and returns the (concurrency-limited) command. refresh bypasses the
// page cache. Retries and the epoch's first pass share it.
func (d *DashboardScreen) job(key string, refresh bool) tea.Cmd {
	gen := fetch.NextGeneration()
	d.generations[key] = gen
	d.loading[key] = true
	delete(d.errors, key)
	if d.run == nil {
		d.run = newDashRun()
	}
	run := d.run
	now := d.epochNow
	if now.IsZero() {
		now = d.clock().UTC()
	}
	insights := func(svc string, start, end time.Time) tea.Cmd {
		return run.limit(d.fetcher.FetchInsightsCount(key, api.InsightsQuery{
			Service:   svc,
			StartTime: start.Format(time.RFC3339),
			EndTime:   end.Format(time.RFC3339),
		}, gen))
	}
	switch {
	case key == wkUserList:
		return d.projJob(key, "users", listQuery{}, dashRecordCap, refresh)
	case key == wkDeviceList:
		return d.projJob(key, "devices", listQuery{}, dashRecordCap, refresh)
	case key == wkAlerts:
		return d.projJob(key, "alerts", openAlertsQuery(), dashAlertCap, refresh)
	case key == "users":
		return run.limit(d.fetcher.FetchV1Count(key, "/systemusers", gen))
	case key == "devices":
		return run.limit(d.fetcher.FetchV1Count(key, "/systems", gen))
	case key == wkEvents:
		return insights("all", now.Add(-24*time.Hour), now)
	case strings.HasPrefix(key, "dash:events-day:"):
		var off int
		fmt.Sscanf(strings.TrimPrefix(key, "dash:events-day:"), "%d", &off)
		return insights("all", now.AddDate(0, 0, -(off+1)), now.AddDate(0, 0, -off))
	case strings.HasPrefix(key, "dash:events:"):
		return insights(strings.TrimPrefix(key, "dash:events:"), now.Add(-24*time.Hour), now)
	case strings.HasPrefix(key, "dash:policy-status:"):
		return d.statusJob(key, strings.TrimPrefix(key, "dash:policy-status:"), refresh)
	}
	for _, res := range dashResources {
		if res.Key != key {
			continue
		}
		if res.ClientType == tui.ClientV1 {
			return run.limit(d.fetcher.FetchV1Count(key, res.Endpoint, gen))
		}
		return d.projJob(key, key, listQuery{}, dashCountCap, refresh)
	}
	d.loading[key] = false
	return nil
}

// projJob reads the entry's list for query q, up to cap rows. The first page
// is the list screen's own cache entry (same key), so a list the user already
// opened costs nothing; the whole capped result is cached for the TTL.
func (d *DashboardScreen) projJob(key, entryKey string, q listQuery, cap int, refresh bool) tea.Cmd {
	e, ok := d.entry(entryKey)
	if !ok {
		d.loading[key] = false
		d.errors[key] = "no registry entry for " + entryKey
		return nil
	}
	src := dashSource(d.fetcher, e, q)
	pk := fetch.PageKey{Kind: "dash", Resource: e.Key, Query: q.identity(), Order: fmt.Sprintf("cap=%d", cap)}
	first, f := src.key(""), d.fetcher
	load := func(ctx context.Context) (fetch.PageResult, error) {
		return dashCollect(ctx, f, first, src.load, cap, refresh)
	}
	return d.pageJob(key, pk, load, refresh)
}

// statusJob reads one sampled policy's statuses (Link-header paging only: the
// skip contract of this endpoint is not verified).
func (d *DashboardScreen) statusJob(key, policyID string, refresh bool) tea.Cmd {
	endpoint := "/policies/" + policyID + "/policystatuses"
	pk := fetch.PageKey{Kind: "dash", Resource: "policy-status:" + policyID, Order: fmt.Sprintf("cap=%d", dashStatusCap)}
	f := d.fetcher
	next := func(ctx context.Context, t *api.PageTraversal) (fetch.PageResult, error) {
		p, err := t.Next(ctx, func(ctx context.Context, cont string) (*api.Page, error) {
			c, err := f.NewV2Client()
			if err != nil {
				return nil, err
			}
			return c.ListPage(ctx, endpoint, api.V2ListOptions{}, cont, false)
		})
		if err != nil {
			return fetch.PageResult{}, err
		}
		return fetch.PageResult{Rows: p.Rows, Total: p.Total, Continuation: p.Next, Complete: p.Complete}, nil
	}
	load := func(ctx context.Context) (fetch.PageResult, error) {
		return dashCollect(ctx, f, fetch.PageKey{}, next, dashStatusCap, refresh)
	}
	return d.pageJob(key, pk, load, refresh)
}

// pageJob runs load through the session page cache: a fresh hit is delivered
// at once with no request, a stale one is delivered and revalidated.
func (d *DashboardScreen) pageJob(key string, pk fetch.PageKey, load func(context.Context) (fetch.PageResult, error), refresh bool) tea.Cmd {
	gen := d.generations[key]
	cached, op, _ := d.fetcher.PageRequest(d.run.ctx, pk, gen, fetch.ListTTL, dashTimeout, refresh, load)
	var cmds []tea.Cmd
	if cached != nil {
		res := *cached
		cmds = append(cmds, func() tea.Msg { return dashPageMsg{Key: key, Generation: gen, Result: res} })
	}
	if op != nil {
		cmds = append(cmds, d.run.limit(func() tea.Msg {
			res, err := op()
			return dashPageMsg{Key: key, Generation: gen, Result: res, Err: err}
		}))
	}
	return tea.Batch(cmds...)
}

// dashCollect pages through load until the data runs out or cap rows are in.
// The first page may come from the list screen's cache entry (firstKey, when
// not refreshing); that is read-only sharing, the result is a copy.
func dashCollect(ctx context.Context, f *fetch.Fetcher, firstKey fetch.PageKey,
	load func(context.Context, *api.PageTraversal) (fetch.PageResult, error), cap int, refresh bool) (fetch.PageResult, error) {
	t := &api.PageTraversal{}
	var seed *fetch.PageResult
	if !refresh && firstKey != (fetch.PageKey{}) {
		if cp, stale, ok := f.CachedPage(firstKey, false); ok && !stale {
			seed = &cp
			t = replayTraversal(cp)
		}
	}
	var rows []json.RawMessage
	var total *int
	complete := false
	for {
		if err := ctx.Err(); err != nil {
			return fetch.PageResult{}, err
		}
		var res fetch.PageResult
		if seed != nil {
			res, seed = *seed, nil
		} else {
			var err error
			if res, err = load(ctx, t); err != nil {
				return fetch.PageResult{}, err
			}
		}
		rows = append(rows, res.Rows...)
		if res.Total != nil {
			total = res.Total
		}
		if res.Complete || res.Continuation == "" {
			complete = true
			break
		}
		if len(rows) >= cap {
			break
		}
	}
	if complete {
		n := len(rows)
		total = &n
	}
	return fetch.PageResult{Rows: rows, Total: total, Complete: complete}, nil
}

// fetchErrText is an error's text for display: typed errors say what kind.
func fetchErrText(err error) string {
	var fe *fetch.FetchError
	if errors.As(err, &fe) {
		switch fe.Kind {
		case fetch.ErrorRateLimit:
			return "rate limited"
		case fetch.ErrorTimeout:
			return "timed out"
		}
	}
	return err.Error()
}

// retryDelay is the backoff for the n-th retry (10s, 20s, 40s), or the
// server's Retry-After when that is longer.
func retryDelay(n int, err error) time.Duration {
	delay := time.Duration(10<<uint(n)) * time.Second
	var fe *fetch.FetchError
	if errors.As(err, &fe) && fe.RetryAfter > delay {
		delay = fe.RetryAfter
	}
	return delay
}

// cancelled reports an error that is only a superseded or stopped request.
func cancelled(err error) bool {
	var fe *fetch.FetchError
	return errors.Is(err, context.Canceled) || (errors.As(err, &fe) && fe.Kind == fetch.ErrorCancelled)
}

// retryable: a client error (not found, forbidden, bad request) will answer the
// same way again; only timeouts, rate limits, server errors and transport
// failures are worth another try.
func retryable(err error) bool {
	var ae *api.APIError
	if errors.As(err, &ae) && ae.StatusCode >= 400 && ae.StatusCode < 500 {
		return ae.StatusCode == 408 || ae.StatusCode == 429
	}
	return true
}
