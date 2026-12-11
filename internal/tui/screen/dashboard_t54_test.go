package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"
)

var t54Now = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// t54Dash is a sized dashboard whose clock is fixed and whose settings come
// from a temp HOME (never the real config).
func t54Dash(t *testing.T, w, h int) *DashboardScreen {
	t.Helper()
	newUXEnv(t) // temp HOME, no credentials, viper reset
	d := NewDashboardScreen()
	d.clockFn = func() time.Time { return t54Now }
	d.Init()
	d.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return d
}

func t54Feed(d *DashboardScreen, key string, rows []json.RawMessage, complete bool) tea.Cmd {
	res := fetch.PageResult{Rows: rows, Complete: complete, FetchedAt: t54Now}
	if complete {
		n := len(rows)
		res.Total = &n
	}
	_, cmd := d.Update(dashPageMsg{Key: key, Generation: d.generations[key], Result: res})
	return cmd
}

func t54Raw(format string, a ...any) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(format, a...))
}

// t54Users generates n users spread over every status: i%10 is 0 locked,
// 1 suspended, 2 pending, 3 no activated flag, otherwise active; every third is
// MFA-enrolled; every fifth has a password that expires in 3 days, every
// seventh one that already expired.
func t54Users(n int) []json.RawMessage {
	var rows []json.RawMessage
	for i := 0; i < n; i++ {
		f := []string{fmt.Sprintf(`"username":"u%03d"`, i)}
		switch i % 10 {
		case 0:
			f = append(f, `"activated":true`, `"account_locked":true`)
		case 1:
			f = append(f, `"activated":true`, `"suspended":true`)
		case 2:
			f = append(f, `"activated":false`)
		case 3:
		default:
			f = append(f, `"activated":true`)
		}
		if i%3 == 0 {
			f = append(f, `"mfaEnrollment":{"overallStatus":"ENROLLED"}`)
		} else {
			f = append(f, `"mfaEnrollment":{"overallStatus":"NOT_ENROLLED"}`)
		}
		switch {
		case i%5 == 0:
			f = append(f, `"password_expiration_date":"`+t54Now.AddDate(0, 0, 3).Format(time.RFC3339)+`"`)
		case i%7 == 0:
			f = append(f, `"password_expiration_date":"`+t54Now.AddDate(0, 0, -3).Format(time.RFC3339)+`"`)
		default:
			f = append(f, `"password_expiration_date":null`)
		}
		rows = append(rows, json.RawMessage("{"+strings.Join(f, ",")+"}"))
	}
	return rows
}

func t54Devices(now time.Time) []json.RawMessage {
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	return []json.RawMessage{
		t54Raw(`{"os":"Mac OS X","lastContact":%q}`, at(10*time.Minute)),
		t54Raw(`{"os":"Mac OS X","lastContact":%q}`, at(2*time.Hour)),
		t54Raw(`{"os":"Windows","lastContact":%q}`, at(3*24*time.Hour)),
		t54Raw(`{"os":"Windows","lastContact":%q}`, at(10*24*time.Hour)),
		t54Raw(`{"os":"Linux","lastContact":%q}`, at(40*24*time.Hour)),
		t54Raw(`{"os":"Linux"}`),
		t54Raw(`{"os":"Linux","lastContact":"not-a-date"}`),
	}
}

func t54Push(t *testing.T, cmd tea.Cmd) tui.Screen {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command")
	}
	m, ok := cmd().(tui.PushScreenMsg)
	if !ok {
		t.Fatalf("want PushScreenMsg, got %T", cmd())
	}
	return m.Screen
}

// --- statuses ---------------------------------------------------------------

func TestT54UserBucketsAndMFA(t *testing.T) {
	data := []json.RawMessage{
		json.RawMessage(`{"activated":true,"mfaEnrollment":{"overallStatus":"ENROLLED"}}`),
		json.RawMessage(`{"activated":false,"totp_enabled":true}`),
		json.RawMessage(`{}`),
		json.RawMessage(`{"activated":true,"suspended":true,"account_locked":true}`),
		json.RawMessage(`{"activated":true,"suspended":true}`),
	}
	a, err := aggregateUsers(data)
	if err != nil || a.Active != 1 || a.Pending != 1 || a.Unknown != 1 || a.Locked != 1 || a.Suspended != 1 || a.MFAOn != 1 {
		t.Fatalf("aggregation: %+v, %v", a, err)
	}
	if a.MFASeen != 1 {
		t.Errorf("MFASeen = %d: totp_enabled alone is not an enrollment status", a.MFASeen)
	}
}

// Every user is in exactly one status, and the generated fixture reconciles
// with the Users card, the MFA widget and the MFA overview screen.
func TestT54FixtureReconcilesWithOverview(t *testing.T) {
	d := t54Dash(t, 120, 60)
	users := t54Users(137)
	t54Feed(d, wkUserList, users, true)
	a := d.userAgg
	if sum := a.Active + a.Suspended + a.Locked + a.Pending + a.Unknown; sum != a.Total || a.Total != 137 {
		t.Fatalf("statuses %+v do not add up to the users read (137)", a)
	}
	if v := d.countValue("users"); v != "137" {
		t.Errorf("Users card = %q", v)
	}
	// Independent count of the same fixture.
	var locked, susp, enrolled int
	for _, r := range users {
		var u struct {
			L bool `json:"account_locked"`
			S bool `json:"suspended"`
			M struct {
				O string `json:"overallStatus"`
			} `json:"mfaEnrollment"`
		}
		_ = json.Unmarshal(r, &u)
		if u.L {
			locked++
		} else if u.S {
			susp++
		}
		if u.M.O == "ENROLLED" {
			enrolled++
		}
	}
	if a.Locked != locked || a.Suspended != susp || a.MFAOn != enrolled {
		t.Errorf("agg %+v vs fixture locked=%d suspended=%d enrolled=%d", a, locked, susp, enrolled)
	}
	view := d.renderContent()
	for _, want := range []string{
		fmt.Sprintf("%d of %d enrolled", enrolled, 137), "Locked users", "Passwords expiring",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}

	// The MFA overview, fed the same users, agrees.
	e := newUXEnv(t)
	body, _ := json.Marshal(map[string]any{"results": users, "totalCount": len(users)})
	e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"id":"o1"}]}`))
	e.Net.On("GET", "/api/organizations/o1", uxJSON(`{"id":"o1","settings":{}}`))
	e.Net.On("GET", "/api/systemusers", func(r *http.Request, _ []byte) (int, string) {
		if s := r.URL.Query().Get("skip"); s != "" && s != "0" {
			return 200, `{"results":[],"totalCount":137}`
		}
		return 200, string(body)
	})
	uxSwap(t, &newV1ClientForMFAOverview, e.Net.V1)
	m := NewMFAOverviewScreen()
	runCmd(t, m, m.loadCmd())
	if m.data.TotalUsers != a.Total || m.data.Enrolled != a.MFAOn {
		t.Errorf("MFA overview total=%d enrolled=%d, dashboard total=%d mfa=%d", m.data.TotalUsers, m.data.Enrolled, a.Total, a.MFAOn)
	}
}

// The MFA overview reuses the dashboard's complete, fresh user read: no
// second request for the users.
func TestT54MFAOverviewSharesUserRead(t *testing.T) {
	e := newUXEnv(t)
	f := e.Net.Fetcher()
	users := t54Users(12)
	n := len(users)
	// What the dashboard stored (LoadPage is the only writer of the cache).
	run, cancel := f.LoadPage(context.Background(), mfaUsersKey(), fetch.NextGeneration(), time.Minute, time.Second,
		func(context.Context) (fetch.PageResult, error) {
			return fetch.PageResult{Rows: users, Total: &n, Complete: true}, nil
		})
	defer cancel()
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	e.Net.On("GET", "/api/organizations", uxJSON(`{"results":[{"id":"o1"}]}`))
	e.Net.On("GET", "/api/organizations/o1", uxJSON(`{"id":"o1","settings":{}}`))
	uxSwap(t, &newV1ClientForMFAOverview, e.Net.V1)
	m := NewMFAOverviewScreen()
	m.SetFetcher(f)
	runCmd(t, m, m.loadCmd())
	if m.err != "" || m.data.TotalUsers != 12 {
		t.Fatalf("shared read not used: err=%q data=%+v", m.err, m.data)
	}
	for _, l := range e.Log.Entries() {
		if strings.Contains(l, "systemusers") {
			t.Errorf("users were requested again: %s", l)
		}
	}
}

// --- request planning --------------------------------------------------------

func TestT54PlanPerEnabledWidget(t *testing.T) {
	newUXEnv(t)
	d := NewDashboardScreen()
	has := func(keys []string, k string) bool {
		for _, x := range keys {
			if x == k {
				return true
			}
		}
		return false
	}
	// Everything on: no cheap counts, all records and the extras.
	all := d.plannedKeys(d.needs())
	for _, k := range []string{wkUserList, wkDeviceList, wkAlerts, wkEvents, wkEventService("sso"), wkEventDay(0), "policies"} {
		if !has(all, k) {
			t.Errorf("all widgets on: %q not planned", k)
		}
	}
	if has(all, "users") || has(all, "devices") {
		t.Error("with the records read, the user/device cards need no separate count")
	}

	// Only MFA: users are read in full, nothing else extra.
	viper.Set("tui.dashboard.widgets", []string{"mfa"})
	only := d.plannedKeys(d.needs())
	if !has(only, wkUserList) || has(only, wkDeviceList) || has(only, wkAlerts) || has(only, wkEvents) || has(only, wkEventDay(0)) {
		t.Errorf("only MFA on: %v", only)
	}
	if !has(only, "devices") {
		t.Error("the devices card still needs its cheap count")
	}

	// Nothing on: only the cards' own counts.
	viper.Set("tui.dashboard.widgets", []string{})
	none := d.plannedKeys(d.needs())
	for _, k := range none {
		if strings.HasPrefix(k, "dash:") {
			t.Errorf("all widgets off but %q is planned", k)
		}
	}
	if !has(none, "users") || !has(none, "devices") {
		t.Errorf("cards need counts: %v", none)
	}
}

// Requests actually made, by widget set: a disabled widget is never fetched.
func TestT54DisabledWidgetsAreNotFetched(t *testing.T) {
	type outcome struct{ systems, systemsFull, events, alerts, statuses, policies int }
	run := func(widgets []string) outcome {
		e := newUXEnv(t)
		var o outcome
		var mu sync.Mutex
		bump := func(p *int) { mu.Lock(); *p++; mu.Unlock() }
		e.Net.On("GET", "/api/systems", func(r *http.Request, _ []byte) (int, string) {
			if r.URL.Query().Get("limit") == "1" {
				bump(&o.systems)
			} else {
				bump(&o.systemsFull)
			}
			return 200, `{"results":[],"totalCount":0}`
		})
		e.Net.On("POST", "/insights/directory/v1/events/count", func(*http.Request, []byte) (int, string) {
			bump(&o.events)
			return 200, `{"count":1}`
		})
		e.Net.On("GET", "/api/v2/alerts", func(*http.Request, []byte) (int, string) { bump(&o.alerts); return 200, `{"alerts":[]}` })
		e.Net.On("GET", "/api/v2/policies", func(*http.Request, []byte) (int, string) {
			bump(&o.policies)
			return 200, `[{"id":"p1","name":"P"}]`
		})
		e.Net.On("GET", "/api/v2/policies/p1/policystatuses", func(*http.Request, []byte) (int, string) { bump(&o.statuses); return 200, `[]` })
		viper.Set("tui.dashboard.widgets", widgets)
		d := uxNested(e, 120, 40, NewDashboardScreen(), true)
		_ = d
		return o
	}
	if o := run([]string{"user-status"}); o.events != 0 || o.alerts != 0 || o.statuses != 0 || o.systemsFull != 0 || o.systems == 0 {
		t.Errorf("user-status only: %+v (devices need only the cheap count)", o)
	}
	if o := run([]string{"events"}); o.events != 1+len(eventServices) || o.alerts != 0 || o.statuses != 0 {
		t.Errorf("events only: %+v (want %d count requests, no trend)", o, 1+len(eventServices))
	}
	if o := run([]string{"sparkline"}); o.events != sparklineDays {
		t.Errorf("sparkline only: %+v", o)
	}
	if o := run([]string{"policy-compliance"}); o.statuses != 1 || o.events != 0 || o.alerts != 0 {
		t.Errorf("policy-compliance only: %+v", o)
	}
	if o := run([]string{"attention"}); o.alerts != 1 || o.systemsFull == 0 || o.events != 0 {
		t.Errorf("attention only: %+v", o)
	}
	if o := run([]string{}); o.events != 0 || o.alerts != 0 || o.statuses != 0 || o.systemsFull != 0 {
		t.Errorf("all off: %+v", o)
	}
}

// At most dashConcurrency requests run at once, however many widgets want data.
func TestT54ConcurrencyIsCapped(t *testing.T) {
	newUXEnv(t)
	var inflight, peak atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := inflight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inflight.Add(-1)
		body := `[]`
		switch {
		case strings.Contains(r.URL.Path, "/events/count"):
			body = `{"count":1}`
		case strings.HasPrefix(r.URL.Path, "/api/system") || strings.HasPrefix(r.URL.Path, "/api/commands") || strings.HasPrefix(r.URL.Path, "/api/applications"):
			body = `{"results":[],"totalCount":0}`
		case strings.HasSuffix(r.URL.Path, "/alerts"):
			body = `{"alerts":[]}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	f := fetch.NewFetcher()
	mk := func(base string) *api.Client {
		c := api.NewClientWithKey("k")
		c.HTTP = &http.Client{Transport: rt}
		c.BaseURL = base
		return c
	}
	f.NewV1Client = func() (*api.V1Client, error) { return &api.V1Client{Client: mk("https://x/api")}, nil }
	f.NewV2Client = func() (*api.V2Client, error) { return &api.V2Client{Client: mk("https://x/api/v2")}, nil }
	f.NewInsights = func() (*api.InsightsClient, error) { return &api.InsightsClient{Client: mk("https://x/insights")}, nil }
	d := NewDashboardScreen()
	d.SetFetcher(f)
	cmd := d.Init()
	var wg sync.WaitGroup
	msgs := make(chan tea.Msg, 200)
	var spawn func(c tea.Cmd)
	spawn = func(c tea.Cmd) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch m := c().(type) {
			case tea.BatchMsg:
				for _, k := range m {
					spawn(k)
				}
			case nil:
			case spinner.TickMsg:
			default:
				msgs <- m
			}
		}()
	}
	spawn(cmd)
	wg.Wait()
	if got := int(peak.Load()); got > dashConcurrency || got < 2 {
		t.Errorf("peak in-flight requests = %d, want 2..%d", got, dashConcurrency)
	}
}

// --- refresh and loading states ------------------------------------------

func TestT54NoResetToZeroOnRefresh(t *testing.T) {
	d := t54Dash(t, 120, 60)
	t54Feed(d, wkUserList, t54Users(40), true)
	d.Update(fetch.CountResultMsg{ResourceKey: "commands", Count: 15, Generation: d.generations["commands"]})
	before := d.renderContent()
	if !strings.Contains(before, "updated") {
		t.Fatal("no updated stamp")
	}

	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if d.userAgg == nil || d.userAgg.Total != 40 || d.counts["commands"] != 15 {
		t.Fatal("refresh dropped the values")
	}
	during := d.renderContent()
	for _, want := range []string{"refreshing", "updated 2026-03-10T12:00:00Z", "40"} {
		if !strings.Contains(during, want) {
			t.Errorf("while refreshing, view lacks %q:\n%s", want, during)
		}
	}
	if strings.Contains(during, "failed") {
		t.Error("a refresh in flight is not a failure")
	}

	// The refresh fails: the old values stay, and it says so.
	d.Update(dashPageMsg{Key: wkUserList, Generation: d.generations[wkUserList], Err: errors.New("boom <503>")})
	d.Update(fetch.CountResultMsg{ResourceKey: "commands", Generation: d.generations["commands"], Err: errors.New("down")})
	after := d.renderContent()
	for _, want := range []string{"refresh failed: boom", "updated 2026-03-10T12:00:00Z"} {
		if !strings.Contains(after, want) {
			t.Errorf("after a failed refresh, view lacks %q:\n%s", want, after)
		}
	}
	if d.userAgg.Total != 40 || !strings.Contains(d.countValue("commands"), "15") || !strings.Contains(d.countValue("commands"), "stale") {
		t.Errorf("values after failure: users=%d commands=%q", d.userAgg.Total, d.countValue("commands"))
	}
}

func TestT54StatesAreDistinctInWords(t *testing.T) {
	d := t54Dash(t, 140, 60)
	for _, svc := range eventServices {
		d.loading[wkEventService(svc)] = false
	}
	// sso: real zero; directory: real 7; ldap: failed (no prior); radius: loading; mdm: stale.
	d.Update(fetch.InsightsCountResultMsg{ResourceKey: wkEventService("sso"), Count: 0, Generation: d.generations[wkEventService("sso")]})
	d.Update(fetch.InsightsCountResultMsg{ResourceKey: wkEventService("directory"), Count: 7, Generation: d.generations[wkEventService("directory")]})
	d.Update(fetch.InsightsCountResultMsg{ResourceKey: wkEventService("ldap"), Err: errors.New("nope"), Generation: d.generations[wkEventService("ldap")]})
	d.loading[wkEventService("radius")] = true
	d.Update(fetch.InsightsCountResultMsg{ResourceKey: wkEventService("mdm"), Count: 9, Generation: d.generations[wkEventService("mdm")]})
	d.Update(fetch.InsightsCountResultMsg{ResourceKey: wkEventService("mdm"), Err: errors.New("later"), Generation: func() int64 { d.generations[wkEventService("mdm")]++; return d.generations[wkEventService("mdm")] }()})

	blk := strings.Join(d.eventsBlock(100).lines, "\n")
	for _, want := range []string{"0 (none)", "failed", "loading", "9 (stale)"} {
		if !strings.Contains(blk, want) {
			t.Errorf("events widget lacks %q:\n%s", want, blk)
		}
	}
	// A real zero is not the same text as a missing value.
	for _, ln := range strings.Split(blk, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "SSO") && !strings.Contains(ln, "0 (none)") {
			t.Errorf("real zero row = %q", ln)
		}
		if strings.Contains(ln, "LDAP") && strings.Contains(ln, "0 (none)") {
			t.Errorf("a failed service must not read as zero: %q", ln)
		}
	}
	// Partial: some services have no value.
	if !strings.Contains(blk, "partial: 1 of 5 services have no value yet") {
		t.Errorf("partial caption missing:\n%s", blk)
	}
}

// The plain (no-colour, ASCII) rendering says the same thing in the same words.
func TestT54StateWordsInPlainMode(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	d := t54Dash(t, 100, 50)
	d.Update(dashPageMsg{Key: wkUserList, Generation: d.generations[wkUserList], Err: errors.New("denied")})
	out := d.renderContent()
	for _, want := range []string{"loading...", "failed: denied"} {
		if !strings.Contains(out, want) {
			t.Errorf("plain view lacks %q", want)
		}
	}
}

func TestT54StaleRetryIgnored(t *testing.T) {
	d := t54Dash(t, 100, 40)
	d.generations[wkUserList] = 2
	_, cmd := d.Update(retryWidgetMsg{Key: wkUserList, generation: 1, epoch: d.epoch})
	if cmd != nil || d.generations[wkUserList] != 2 {
		t.Fatal("a retry for an older generation ran")
	}
	// Same generation, older epoch: a refresh started since.
	g := d.generations[wkUserList]
	old := d.epoch
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if _, cmd := d.Update(retryWidgetMsg{Key: wkUserList, generation: g, epoch: old}); cmd != nil {
		t.Fatal("a retry from the previous epoch ran")
	}
	// A current retry runs, and a covered dashboard pauses it.
	cur := retryWidgetMsg{Key: "commands", generation: d.generations["commands"], epoch: d.epoch}
	d.Cover()
	if _, cmd := d.Update(cur); cmd != nil {
		t.Fatal("a covered dashboard retried")
	}
	d.Reveal()
	if _, cmd := d.Update(cur); cmd == nil {
		t.Fatal("the current retry should run")
	}
}

func TestT54RetryBudgetAndPermanentErrors(t *testing.T) {
	d := t54Dash(t, 100, 40)
	// A 404 will answer the same way again: no retry.
	_, cmd := d.Update(fetch.CountResultMsg{ResourceKey: "commands", Generation: d.generations["commands"], Err: &api.APIError{StatusCode: 404, Endpoint: "/commands", Message: "x"}})
	if cmd != nil {
		t.Error("a 404 is not retried")
	}
	// A server error is, up to the budget.
	n := 0
	for i := 0; i < maxRetries+3; i++ {
		_, cmd := d.Update(fetch.CountResultMsg{ResourceKey: "apps", Generation: d.generations["apps"], Err: &api.APIError{StatusCode: 503}})
		if cmd != nil {
			n++
		}
	}
	if n != maxRetries {
		t.Errorf("retries scheduled = %d, want %d", n, maxRetries)
	}
	// The server's Retry-After wins over a shorter backoff.
	if got := retryDelay(0, &fetch.FetchError{Kind: fetch.ErrorRateLimit, Err: errors.New("x"), RetryAfter: time.Minute}); got != time.Minute {
		t.Errorf("delay = %v", got)
	}
}

// One epoch per refresh: starting one cancels the previous epoch's requests and
// issues exactly one timer.
func TestT54OneEpochPerRefresh(t *testing.T) {
	d := t54Dash(t, 100, 40)
	d.refreshInterval = time.Hour
	d.Update(autoRefreshMsg{generation: d.refreshGeneration}) // not pending: ignored
	first, e1 := d.run, d.epoch
	d.start(false)
	if d.run == first || first.ctx.Err() == nil || d.epoch != e1+1 {
		t.Fatal("a new refresh must cancel the old epoch's requests")
	}
	// The cancelled epoch's queued work never starts.
	ran := false
	if first.limit(func() tea.Msg { ran = true; return nil })() != nil || ran {
		t.Error("a cancelled epoch started a request")
	}
	// Timer: one, however many refreshes.
	cmds := 0
	for i := 0; i < 3; i++ {
		d.start(true)
		if d.refreshPending {
			cmds = 1
		}
	}
	if cmds != 1 || d.scheduleAutoRefresh() != nil {
		t.Error("more than one timer scheduled")
	}
	d.Dispose()
	if d.run.ctx.Err() == nil {
		t.Error("dispose must cancel in-flight requests")
	}
}

func TestT54RevealRefetchesWhenWidgetsChanged(t *testing.T) {
	d := t54Dash(t, 100, 40)
	d.Cover()
	if cmd := d.Reveal(); cmd != nil {
		t.Fatal("unchanged settings: reveal only resumes the timer (no timer here, so nothing)")
	}
	d.Cover()
	viper.Set("tui.dashboard.widgets", []string{"user-status"})
	if cmd := d.Reveal(); cmd == nil || d.need.events {
		t.Fatal("changed settings must re-plan on reveal")
	}
	if d.loading[wkEvents] {
		t.Error("a widget turned off must not stay loading")
	}
}

// --- policy sample -----------------------------------------------------------

func TestT54PolicySampleLabelAndRefresh(t *testing.T) {
	policies := func(n int) []json.RawMessage {
		var rows []json.RawMessage
		for i := 0; i < n; i++ {
			rows = append(rows, t54Raw(`{"id":"p%d","name":"Policy %d"}`, i, i))
		}
		return rows
	}
	statuses := []json.RawMessage{
		json.RawMessage(`{"id":"s1","status":"applied"}`), json.RawMessage(`{"id":"s2","status":"FAILED"}`),
		json.RawMessage(`{"id":"s3","status":"weird"}`), json.RawMessage(`{"id":"s4","status":"pending"}`),
	}
	feedStatuses := func(d *DashboardScreen, n int) {
		for i := 0; i < n; i++ {
			t54Feed(d, wkPolicyStatus(fmt.Sprintf("p%d", i)), statuses, true)
		}
	}

	d := t54Dash(t, 120, 60)
	t54Feed(d, "policies", policies(12), true)
	if len(d.pol.want) != maxDashPolicies || d.pol.n == nil || *d.pol.n != 12 {
		t.Fatalf("sample = %+v", d.pol)
	}
	feedStatuses(d, 5)
	pc := d.policyCompliance
	if pc.Applied != 5 || pc.Failed != 5 || pc.Pending != 5 || pc.Other != 5 {
		t.Fatalf("buckets must include an unknown status: %+v", pc)
	}
	if got := policySampleLabel(pc); got != "sample: first 5 of 12 policies" {
		t.Errorf("label = %q", got)
	}
	// A refresh does not add to the old counts.
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	t54Feed(d, "policies", policies(12), true)
	if d.policyCompliance.Applied != 5 {
		t.Fatal("the old sample must stay until the new one is complete")
	}
	feedStatuses(d, 5)
	if d.policyCompliance.Applied != 5 || d.policyCompliance.Reported != 5 {
		t.Errorf("refresh double counted: %+v", d.policyCompliance)
	}

	// Fewer than five: min(5, N) of N.
	d = t54Dash(t, 120, 60)
	t54Feed(d, "policies", policies(3), true)
	feedStatuses(d, 3)
	if got := policySampleLabel(d.policyCompliance); got != "sample: first 3 of 3 policies" {
		t.Errorf("label = %q", got)
	}

	// N unknown (the read stopped at its cap): said outright.
	d = t54Dash(t, 120, 60)
	t54Feed(d, "policies", policies(7), false)
	feedStatuses(d, 5)
	if got := policySampleLabel(d.policyCompliance); !strings.Contains(got, "first 5 of ? policies (total unknown)") {
		t.Errorf("label = %q", got)
	}
	if v := d.countValue("policies"); v != "7+" {
		t.Errorf("a capped count is a lower bound, got %q", v)
	}

	// Real zero: no policies at all.
	d = t54Dash(t, 120, 60)
	t54Feed(d, "policies", nil, true)
	if got := policySampleLabel(d.policyCompliance); got != "no policies (0)" {
		t.Errorf("label = %q", got)
	}
}

func TestT54PolicySampleFailureKeepsPreviousAndIsPartial(t *testing.T) {
	d := t54Dash(t, 120, 60)
	t54Feed(d, "policies", []json.RawMessage{json.RawMessage(`{"id":"a","name":"A"}`), json.RawMessage(`{"id":"b","name":"B"}`)}, true)
	t54Feed(d, wkPolicyStatus("a"), []json.RawMessage{json.RawMessage(`{"status":"applied"}`)}, true)
	d.Update(dashPageMsg{Key: wkPolicyStatus("b"), Generation: d.generations[wkPolicyStatus("b")], Err: errors.New("denied")})
	pc := d.policyCompliance
	if pc == nil || pc.Reported != 1 || pc.Sampled != 2 || pc.Applied != 1 {
		t.Fatalf("partial sample = %+v", pc)
	}
	if out := strings.Join(d.policyBlock(80).lines, "\n"); !strings.Contains(out, "partial: 1 of 2 sampled policies reported") {
		t.Errorf("partial not stated:\n%s", out)
	}

	// Now every status fails on the next refresh: the previous sample stays, with the cause.
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	t54Feed(d, "policies", []json.RawMessage{json.RawMessage(`{"id":"a","name":"A"}`)}, true)
	d.Update(dashPageMsg{Key: wkPolicyStatus("a"), Generation: d.generations[wkPolicyStatus("a")], Err: errors.New("bad gateway")})
	if d.policyCompliance == nil || d.policyCompliance.Applied != 1 {
		t.Fatal("previous sample lost")
	}
	if out := strings.Join(d.policyBlock(120).lines, "\n"); !strings.Contains(out, "refresh failed") || !strings.Contains(out, "bad gateway") {
		t.Errorf("failure not shown:\n%s", out)
	}
}

// --- attention -----------------------------------------------------------------

func TestT54AttentionItems(t *testing.T) {
	d := t54Dash(t, 120, 60)
	items := d.attentionItems()
	if len(items) != 5 {
		t.Fatalf("attention rows = %d", len(items))
	}
	for _, it := range items {
		if it.Known || it.Drill != nil {
			t.Errorf("%s: nothing is known yet, no drill-down: %+v", it.Label, it)
		}
	}

	users := t54Users(50)
	t54Feed(d, wkUserList, users, true)
	t54Feed(d, wkDeviceList, t54Devices(d.clock().UTC()), true)
	t54Feed(d, wkAlerts, []json.RawMessage{
		json.RawMessage(`{"objectId":"a","status":"ALERT_STATUS_OPEN"}`), json.RawMessage(`{"objectId":"b","status":"ALERT_STATUS_RESOLVED"}`),
	}, true)
	items = d.attentionItems()
	if items[0].Count != d.userAgg.Locked || items[0].Drill == nil || items[0].Drill.Query != "account_locked:eq:true" {
		t.Errorf("locked: %+v", items[0])
	}
	if items[1].Count != 1 || items[1].Drill == nil || items[1].Drill.Sort != "lastContact" || !strings.Contains(items[1].Text, "plus 1 never contacted") {
		t.Errorf("offline 30d: %+v", items[1])
	}
	if want := "lastContact:lt:" + t54Now.Add(-30*24*time.Hour).Format(time.RFC3339); items[1].Drill.Query != want {
		t.Errorf("offline query = %q, want %q", items[1].Drill.Query, want)
	}
	if items[3].Count != 1 || items[3].Drill == nil || items[3].Drill.Resource != "alerts" || items[3].Drill.Query != "status:eq:ALERT_STATUS_OPEN" {
		t.Errorf("alerts: %+v", items[3])
	}
	if items[2].Known {
		t.Error("failed policies are unknown until the sample is in")
	}
	// Expiring passwords: counted from a real field, with no drill-down (no verified filter).
	if !items[4].Known || items[4].Count != d.userAgg.PWExpiring || items[4].Drill != nil || items[4].NoDrill == "" {
		t.Errorf("expiring: %+v", items[4])
	}
	if d.userAgg.PWExpiring == 0 || d.userAgg.PWExpired == 0 {
		t.Errorf("fixture should have expiring and expired passwords: %+v", d.userAgg)
	}

	// Alerts that cannot be read say why instead of showing 0.
	d.alerts = nil
	d.Update(dashPageMsg{Key: wkAlerts, Generation: d.generations[wkAlerts], Err: errors.New("403 forbidden")})
	if it := d.attentionItems()[3]; it.Known || !strings.HasPrefix(it.Text, "unavailable: 403 forbidden") || it.Drill != nil {
		t.Errorf("alerts error: %+v", it)
	}
}

func TestT54PasswordDates(t *testing.T) {
	now := t54Now
	a, err := aggregateUsersAt([]json.RawMessage{
		t54Raw(`{"password_expiration_date":%q}`, now.AddDate(0, 0, 5).Format(time.RFC3339)),  // expiring
		t54Raw(`{"password_expiration_date":%q}`, now.AddDate(0, 0, 40).Format(time.RFC3339)), // later
		t54Raw(`{"password_expiration_date":%q}`, now.AddDate(0, 0, -1).Format(time.RFC3339)), // expired by date
		json.RawMessage(`{"password_expired":true}`),
		json.RawMessage(`{"password_expiration_date":"soon"}`), // invalid
		json.RawMessage(`{"password_expiration_date":12}`),     // invalid type
		json.RawMessage(`{"password_expiration_date":null}`),   // none
		json.RawMessage(`{}`),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if a.PWExpiring != 1 || a.PWExpired != 2 || a.PWBad != 2 || a.PWSeen != 6 {
		t.Errorf("password counts: %+v", a)
	}

	d := t54Dash(t, 120, 60)
	t54Feed(d, wkUserList, []json.RawMessage{json.RawMessage(`{"activated":true}`)}, true)
	if it := d.attentionItems()[4]; it.Known || !strings.Contains(it.Text, "unavailable: no user record reports password_expiration_date") {
		t.Errorf("no field anywhere must be unavailable with a cause, not 0: %+v", it)
	}
}

func TestT54DeviceDates(t *testing.T) {
	a, err := aggregateDevices(t54Devices(t54Now), t54Now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Offline30 != 1 || a.Never != 1 || a.BadLastContact != 1 || a.Offline != 3 || a.Total != 7 {
		t.Errorf("devices: %+v", a)
	}
	// Buckets plus the unparsable ones are every device.
	if a.Online+a.Recent+a.Stale+a.Offline+a.BadLastContact != a.Total {
		t.Errorf("connectivity does not add up: %+v", a)
	}
}

// --- drill-down: focus + Enter --------------------------------------------------

func t54Loaded(t *testing.T) *DashboardScreen {
	d := t54Dash(t, 140, 60)
	t54Feed(d, wkUserList, t54Users(50), true)
	t54Feed(d, wkDeviceList, t54Devices(t54Now), true)
	t54Feed(d, wkAlerts, []json.RawMessage{json.RawMessage(`{"status":"ALERT_STATUS_OPEN"}`)}, true)
	t54Feed(d, "policies", []json.RawMessage{json.RawMessage(`{"id":"p0","name":"Firewall <b>"}`), json.RawMessage(`{"id":"p1","name":"Disk"}`)}, true)
	t54Feed(d, wkPolicyStatus("p0"), []json.RawMessage{
		json.RawMessage(`{"id":"s1","systemID":"d1","status":"failed"}`), json.RawMessage(`{"id":"s2","systemID":"d2","status":"applied"}`)}, true)
	t54Feed(d, wkPolicyStatus("p1"), []json.RawMessage{
		json.RawMessage(`{"id":"s3","systemID":"d3","status":"error"}`), json.RawMessage(`{"id":"s4","systemID":"d4","status":"pending"}`)}, true)
	return d
}

// focus moves to zone/bar by key presses (tab, then j) as a user would.
func t54Focus(t *testing.T, d *DashboardScreen, zone string, bar int) {
	t.Helper()
	for i := 0; i < len(focusZones)+1 && d.zoneName() != zone; i++ {
		d.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
	if d.zoneName() != zone {
		t.Fatalf("tab never reached %q", zone)
	}
	d.barIdx = 0
	for i := 0; i < bar; i++ {
		d.Update(keyRune('j'))
	}
	if d.barIdx != bar {
		t.Fatalf("bar = %d, want %d", d.barIdx, bar)
	}
}

func TestT54FocusEnterLandsOnScopedQuery(t *testing.T) {
	cutoff := func(days int) string { return t54Now.Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339) }
	cases := []struct {
		name      string
		zone      string
		bar       int
		resource  string
		query     string
		sort      string
		listLabel string
	}{
		{"suspended users", "user-status", 1, "users", "suspended:eq:true", "", ""},
		{"locked users", "user-status", 2, "users", "account_locked:eq:true", "", ""},
		{"pending users", "user-status", 3, "users", "activated:eq:false", "", ""},
		{"devices offline over 7d", "connectivity", 3, "devices", "lastContact:lt:" + cutoff(7), "lastContact", ""},
		{"devices by OS", "device-os", 1, "devices", "os:eq:Windows", "", ""},
		{"attention: locked", "attention", 0, "users", "account_locked:eq:true", "", ""},
		{"attention: offline 30d", "attention", 1, "devices", "lastContact:lt:" + cutoff(30), "lastContact", ""},
		{"attention: alerts", "attention", 3, "alerts", "status:eq:ALERT_STATUS_OPEN", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := t54Loaded(t)
			t54Focus(t, d, c.zone, c.bar)
			_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
			l, ok := t54Push(t, cmd).(*ListScreen)
			if !ok {
				t.Fatal("not a list screen")
			}
			got := l.Destination()
			if got.Resource != c.resource || got.Query != c.query || got.Sort != c.sort {
				t.Errorf("landed on %+v, want resource=%q query=%q sort=%q", got, c.resource, c.query, c.sort)
			}
			// The query is the one chip encoding: it round-trips.
			if s, fs, err := ParseDestinationQuery(got.Query, nil); err != nil || s != "" || len(fs) == 0 {
				t.Errorf("query does not parse: %v", err)
			}
		})
	}
}

// Failed policy statuses open the same sample the bar counted.
func TestT54FailedPolicyStatusesDrill(t *testing.T) {
	e := newUXEnv(t)
	d := t54Loaded(t)
	t54Focus(t, d, "policies", 2)
	_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	l, ok := t54Push(t, cmd).(*ListScreen)
	if !ok {
		t.Fatal("not a list")
	}
	if g := l.Destination(); g.Query != "bucket:eq:failed" || !strings.HasPrefix(g.Resource, "dash-policy-statuses-") {
		t.Fatalf("destination = %+v", g)
	}
	// Mounted, it lists exactly the failed statuses (failed and error), no others.
	h := t36Mount(e, NewHomeScreen(tui.BuildRegistry()), 120, 30, t26Session("admin"))
	h.Send(tui.PushScreenMsg{Screen: l})
	h.Settle()
	v := h.View()
	if !strings.Contains(v, "Firewall") || !strings.Contains(v, "Disk") || strings.Contains(v, "applied") || strings.Contains(v, "pending") {
		t.Errorf("sample list:\n%s", v)
	}
	if got := d.policyCompliance.Failed; got != 2 {
		t.Errorf("bar counted %d failed", got)
	}
	// Bars with nothing behind them open nothing, and say why.
	d.policyCompliance.Other = 0
	t54Focus(t, d, "policies", 0)
	_, cmd = d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("applied bar should drill")
	}
}

func TestT54EnterWithoutDrillSaysWhy(t *testing.T) {
	d := t54Loaded(t)
	for _, c := range []struct {
		zone string
		bar  int
		why  string
	}{
		{"user-status", 0, "Active is every user"},
		{"user-status", 4, "no activated flag"},
		{"connectivity", 0, "only Offline (>7d)"},
		{"events", 0, "Insights cannot be scoped"},
		{"attention", 4, "no verified server filter"},
	} {
		d.focusIdx, d.barIdx = 0, 0
		for i, z := range focusZones {
			if z == c.zone {
				d.focusIdx = i
			}
		}
		d.barIdx = c.bar
		_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
		msg, ok := cmd().(tui.FlashMsg)
		if !ok || !strings.Contains(msg.Text, c.why) {
			t.Errorf("%s/%d: flash = %+v", c.zone, c.bar, msg)
		}
	}
	// Zero is not a drill-down.
	d.userAgg.Suspended = 0
	if dr, why := d.drillFor("user-status", 1); dr != nil || !strings.Contains(why, "Suspended is 0") {
		t.Errorf("zero bar: %v %q", dr, why)
	}
}

func TestT54MFAOpensOverview(t *testing.T) {
	d := t54Loaded(t)
	t54Focus(t, d, "mfa", 0)
	_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if _, ok := t54Push(t, cmd).(*MFAOverviewScreen); !ok {
		t.Error("MFA enter should open the MFA overview")
	}
}

func TestT54FocusReachesEveryEnabledWidgetAndBar(t *testing.T) {
	d := t54Loaded(t)
	seen := map[string]int{}
	for i := 0; i < 2*len(focusZones); i++ {
		d.Update(tea.KeyMsg{Type: tea.KeyTab})
		if z := d.zoneName(); z != "" {
			n := d.barCount(z)
			for b := 0; b < n+2; b++ { // overshoot: clamped, never out of range
				d.Update(keyRune('j'))
			}
			if n > 0 && d.barIdx != n-1 {
				t.Errorf("%s: bar %d of %d", z, d.barIdx, n)
			}
			seen[z] = n
		}
	}
	for _, z := range focusZones {
		if _, ok := seen[z]; !ok {
			t.Errorf("tab never reached %q", z)
		}
	}
	if seen["user-status"] != 5 || seen["attention"] != 5 || seen["connectivity"] != 4 || seen["events"] != len(eventServices) {
		t.Errorf("bar counts: %v", seen)
	}
	// A disabled widget is skipped by tab and shift+tab.
	viper.Set("tui.dashboard.widgets", []string{"user-status", "events"})
	d.focusIdx, d.barIdx = -1, 0
	var order []string
	for i := 0; i < 3; i++ {
		d.Update(tea.KeyMsg{Type: tea.KeyTab})
		order = append(order, d.zoneName())
	}
	if strings.Join(order, ",") != "user-status,events," {
		t.Errorf("order with two widgets: %v", order)
	}
	d.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if d.zoneName() != "events" {
		t.Errorf("shift+tab from cards = %q", d.zoneName())
	}
}

func TestT54FocusScrollsIntoView(t *testing.T) {
	d := t54Loaded(t)
	d.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	t54Focus(t, d, "events", 4)
	view := d.View()
	if !strings.Contains(view, style.Glyphs().Focus+" MDM") {
		t.Errorf("the focused bar is not visible:\n%s", view)
	}
	d.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	d.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	d.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if d.zoneName() == "events" {
		t.Fatal("focus did not move")
	}
}

// --- settings and legacy key ------------------------------------------------------

func TestT54SettingsKey(t *testing.T) {
	e := newUXEnv(t)
	uxRoutes(e)
	d := uxNested(e, 100, 40, NewDashboardScreen(), true)
	d.Key(",")
	d.Settle()
	if v := d.View(); !strings.Contains(v, "Dashboard Widget Settings") {
		t.Fatalf(", did not open settings:\n%s", v)
	}
	// The old key still works and says where settings went.
	d2 := uxNested(e, 100, 40, NewDashboardScreen(), true)
	d2.Key("c")
	d2.Settle()
	if v := d2.View(); !strings.Contains(v, "Dashboard Widget Settings") {
		t.Fatalf("c did not open settings:\n%s", v)
	}
	found := strings.Contains(d2.View(), "Settings moved to ,")
	for _, l := range e.Log.Entries() {
		found = found || strings.Contains(l, "Settings moved to ,")
	}
	if !found {
		t.Error("c opened settings without the migration flash")
	}
}

func TestT54SettingsSaveAndDirty(t *testing.T) {
	newUXEnv(t)
	c := NewDashboardConfigScreen()
	if c.Dirty() {
		t.Fatal("fresh settings are not dirty")
	}
	c.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if !c.Dirty() {
		t.Fatal("a toggle is an unsaved edit")
	}
	c.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if c.Dirty() {
		t.Fatal("toggled back: clean")
	}
	// Turn every widget off: that must stay off (an empty list is not "default").
	for i := range allWidgets {
		c.cursor = i
		c.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	}
	_, cmd := c.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if _, ok := cmd().(tui.PopScreenMsg); !ok || c.err != "" {
		t.Fatalf("save: err=%q", c.err)
	}
	if c.Dirty() || IsWidgetEnabled("events") || IsWidgetEnabled("attention") {
		t.Error("saved choice not applied")
	}
	if !strings.Contains(NewDashboardScreen().renderContent(), "Users") {
		t.Error("cards still render with every widget off")
	}
}

func TestT54SanitizesTenantText(t *testing.T) {
	d := t54Dash(t, 140, 60)
	t54Feed(d, wkDeviceList, []json.RawMessage{json.RawMessage("{\"os\":\"Evil\\u001b[31mOS\\u202e\"}")}, true)
	d.Update(dashPageMsg{Key: wkUserList, Generation: d.generations[wkUserList], Err: errors.New("bad \x1b]0;pwned\x07 news")})
	out := d.renderContent()
	if strings.ContainsAny(out, "\x1b\x07\u202e") {
		t.Errorf("tenant control text reached the view:\n%q", out)
	}
	if !strings.Contains(out, "EvilOS") && !strings.Contains(out, "Evil") {
		t.Errorf("sanitized OS name should still show:\n%s", out)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
