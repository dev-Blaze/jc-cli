package screen

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"
)

// dashResource defines a resource to show on the dashboard.
type dashResource struct {
	Key        string
	Label      string
	ClientType tui.ClientType
	Endpoint   string
}

// dashResources lists the resources displayed on the dashboard.
// Note: "users" and "devices" counts are derived from the full-list
// aggregation fetches (wkUserList/wkDeviceList) when a widget needs the
// records, and from a cheap count otherwise, so they are excluded here.
var dashResources = []dashResource{
	{"user-groups", "User Groups", tui.ClientV2, "/usergroups"},
	{"device-groups", "Device Groups", tui.ClientV2, "/systemgroups"},
	{"commands", "Commands", tui.ClientV1, "/commands"},
	{"policies", "Policies", tui.ClientV2, "/policies"},
	{"apps", "Applications", tui.ClientV1, "/applications"},
}

// Widget data keys for aggregation fetches.
const (
	wkUserList   = "dash:users-list"
	wkDeviceList = "dash:devices-list"
	wkEvents     = "dash:events"
	// wkPolicies is the policy sample widget's own state (loading until every
	// sampled policy's statuses answered); the policy list itself is "policies".
	wkPolicies = "dash:policies"
)

// wkPolicyStatus returns the widget key for a policy's status fetch.
func wkPolicyStatus(policyID string) string {
	return "dash:policy-status:" + policyID
}

// wkEventDay returns the widget key for a daily event count.
func wkEventDay(dayOffset int) string {
	return fmt.Sprintf("dash:events-day:%d", dayOffset)
}

// sparklineDays is the number of days shown in the events sparkline.
const sparklineDays = 7

// maxDashPolicies is the policy sample size: the first policies, not all.
const maxDashPolicies = 5

// eventServices lists the Insights services shown in the events breakdown chart.
var eventServices = []string{"sso", "directory", "ldap", "radius", "mdm"}

// wkEventService returns the widget key for a per-service event count.
func wkEventService(service string) string {
	return "dash:events:" + service
}

// retryWidgetMsg triggers a retry for a specific widget. A retry that belongs
// to an older request generation or refresh epoch is ignored.
type retryWidgetMsg struct {
	Key        string
	generation int64
	epoch      uint64
}

// autoRefreshMsg triggers a full dashboard refresh on a timer.
type autoRefreshMsg struct{ generation uint64 }

// maxRetries is the maximum number of retry attempts per widget per refresh.
const maxRetries = 3

// cardKeys maps stat card index to resource key for navigation.
var cardKeys = []string{
	"users", "devices", "user-groups", "device-groups",
	"commands", "policies", "apps",
}

// focusZones lists the widget zones available for Tab navigation, in the order
// they appear on screen. Index -1 = stat cards (uses gridCur), 0+ = these zones.
var focusZones = []string{
	"attention", "user-status", "mfa", "policies", "device-os", "connectivity", "events", "sparkline",
}

// zoneWidget maps a focus zone to its settings key.
func zoneWidget(zone string) string {
	if zone == "policies" {
		return "policy-compliance"
	}
	return zone
}

// userAggregation holds client-side bucketed user data. Every user is in
// exactly one of Active, Pending, Suspended, Locked, Unknown (checked in that
// precedence: locked, suspended, then the activated flag).
type userAggregation struct {
	Active    int
	Pending   int // activated is false
	Unknown   int // the record has no activated flag
	Suspended int
	Locked    int
	MFAOn     int // mfaEnrollment.overallStatus == ENROLLED
	Total     int // records read
	// MFASeen counts records that carry an overallStatus at all; with none,
	// MFA is unknown, not 0%.
	MFASeen int
	// Password expiry (password_expiration_date / password_expired).
	PWSeen     int // records that carry either field
	PWExpiring int // expires within pwWarnDays
	PWExpired  int
	PWBad      int // a date that does not parse
	// Capped is set when the read stopped at the row cap; ServerTotal is the
	// server's count when it gave one.
	Capped      bool
	ServerTotal *int
	AsOf        time.Time
}

// pwWarnDays is how soon a password expiry counts as "expiring".
const pwWarnDays = 14

// deviceAggregation holds client-side bucketed device data.
type deviceAggregation struct {
	OSCounts map[string]int // os name → count
	Online   int            // lastContact < 1h
	Recent   int            // lastContact < 24h
	Stale    int            // lastContact < 7d
	Offline  int            // lastContact >= 7d, or never contacted
	Total    int
	// Never counts devices with no lastContact (included in Offline).
	Never int
	// Offline30 counts devices whose lastContact is 30 days or more old.
	Offline30 int
	// BadLastContact counts devices whose lastContact is present but does
	// not parse; they are left out of the connectivity buckets rather than
	// called Offline.
	BadLastContact int
	Capped         bool
	ServerTotal    *int
	AsOf           time.Time
}

// policyComplianceAgg holds aggregated policy compliance status counts for the
// policy sample (the first policies, not the tenant).
type policyComplianceAgg struct {
	Applied int
	Pending int
	Failed  int
	Other   int // a status the dashboard does not recognise
	// Sampled policies were asked for; Reported answered.
	Sampled  int
	Reported int
	// N is the number of policies when it is known (the list was read to the
	// end), nil otherwise.
	N *int
	// Capped: a status list stopped at its cap.
	Capped bool
	// Rows are the sampled statuses with "bucket" and "policyName" added: the
	// same sample every bar's drill-down opens.
	Rows []json.RawMessage
	At   time.Time
}

// alertsAgg is the count of open alerts read.
type alertsAgg struct {
	Open   int
	Capped bool
}

// DashboardScreen shows an org overview with resource counts and widgets.
type DashboardScreen struct {
	fetcher    *fetch.Fetcher
	fetcherSet bool
	session    *session.Session
	registry   map[string]tui.ResourceEntry
	clockFn    func() time.Time

	counts      map[string]int
	capped      map[string]bool // count is a lower bound (the read hit its cap)
	loading     map[string]bool
	errors      map[string]string
	updated     map[string]time.Time // last success per fetch key
	generations map[string]int64

	userAgg         *userAggregation
	deviceAgg       *deviceAggregation
	alerts          *alertsAgg
	eventCount      int
	eventsErr       string
	eventsByService map[string]int

	policyCompliance *policyComplianceAgg // aggregated policy compliance data
	pol              policySample
	eventSparkline   [sparklineDays]int // daily event counts for sparkline (index 0 = oldest)
	sparkHave        [sparklineDays]bool
	sparklineReady   int // days with a value

	retries map[string]int // retry count per widget key

	// One epoch per refresh: its context cancels the previous epoch's
	// requests, its semaphore caps concurrency.
	epoch      uint64
	run        *dashRun
	epochNow   time.Time
	need       dashNeeds
	planned    string
	refreshing bool

	refreshInterval   time.Duration // auto-refresh interval (0 = disabled)
	refreshGeneration uint64
	refreshPending    bool
	refreshCancel     chan struct{}
	covered           bool
	disposed          bool

	gridCur  int // selected stat card index
	focusIdx int // focused widget zone index (-1 = stat cards)
	barIdx   int // focused bar within the zone
	zoneAt   map[string]zonePos

	spinner  spinner.Model
	viewport viewport.Model
	ready    bool
	width    int
	height   int
}

// NewDashboardScreen creates a new dashboard screen.
func NewDashboardScreen() *DashboardScreen {
	s := spinner.New()
	s.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	s.Style = style.Spinner

	return &DashboardScreen{
		fetcher:         fetch.NewFetcher(),
		counts:          make(map[string]int),
		capped:          make(map[string]bool),
		loading:         make(map[string]bool),
		errors:          make(map[string]string),
		updated:         make(map[string]time.Time),
		generations:     make(map[string]int64),
		eventsByService: make(map[string]int),
		retries:         make(map[string]int),
		zoneAt:          make(map[string]zonePos),
		refreshInterval: refreshIntervalFromConfig(),
		gridCur:         0,
		focusIdx:        -1, // start with cards focused
		spinner:         s,
	}
}

// SetFetcher allows injecting a custom fetcher (for tests).
func (d *DashboardScreen) SetFetcher(f *fetch.Fetcher) {
	d.fetcher, d.fetcherSet = f, true
}

// SetSession attaches the session; its fetcher (and page cache, shared with
// the lists) is used unless one was injected.
func (d *DashboardScreen) SetSession(s *session.Session) {
	d.session = s
	if s != nil && s.Fetcher() != nil && !d.fetcherSet {
		d.fetcher = s.Fetcher()
	}
}

func (d *DashboardScreen) clock() time.Time {
	if d.clockFn != nil {
		return d.clockFn()
	}
	return time.Now()
}

func (d *DashboardScreen) Title() string { return "Dashboard" }

func (d *DashboardScreen) Cover() tea.Cmd {
	d.covered = true
	d.refreshGeneration++
	d.refreshPending = false
	if d.refreshCancel != nil {
		close(d.refreshCancel)
		d.refreshCancel = nil
	}
	return nil
}

// Reveal resumes the timer. If the widget settings changed while the dashboard
// was covered, the new plan is fetched (widgets that were off have no data).
func (d *DashboardScreen) Reveal() tea.Cmd {
	if d.disposed {
		return nil
	}
	d.covered = false
	if d.planned != "" && d.needs().sig() != d.planned {
		return d.start(false)
	}
	d.updateViewport() // widgets may have been toggled
	return d.scheduleAutoRefresh()
}

func (d *DashboardScreen) Dispose() {
	d.Cover()
	d.disposed = true
	if d.run != nil {
		d.run.cancel()
	}
}

func (d *DashboardScreen) scheduleAutoRefresh() tea.Cmd {
	if d.covered || d.disposed || d.refreshPending || d.refreshInterval <= 0 {
		return nil
	}
	d.refreshGeneration++
	d.refreshPending = true
	generation := d.refreshGeneration
	cancel := make(chan struct{})
	d.refreshCancel = cancel
	interval := d.refreshInterval
	return func() tea.Msg {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		select {
		case <-cancel:
			return nil
		case <-timer.C:
			return autoRefreshMsg{generation: generation}
		}
	}
}

// begin opens a new refresh epoch: the previous one's requests are cancelled,
// its retries die with it, and what the enabled widgets need is re-planned.
// Values already on screen stay until their replacement arrives.
func (d *DashboardScreen) begin(refresh bool) []string {
	d.epoch++
	if d.run != nil {
		d.run.cancel()
	}
	d.run = newDashRun()
	d.epochNow = d.clock().UTC()
	d.retries = make(map[string]int)
	d.need = d.needs()
	d.planned = d.need.sig()
	d.refreshing = refresh
	// A sample's status fetches belong to the epoch that started them.
	for k := range d.loading {
		if strings.HasPrefix(k, "dash:policy-status:") {
			delete(d.loading, k)
			delete(d.generations, k)
			delete(d.errors, k)
		}
	}
	keys := d.plannedKeys(d.need)
	in := map[string]bool{}
	for _, k := range keys {
		in[k] = true
	}
	for k := range d.loading {
		if !in[k] { // a widget that is off, or a request that was just cancelled
			d.loading[k] = false
		}
	}
	d.loading[wkPolicies] = d.need.policySample
	if d.need.policySample {
		delete(d.errors, wkPolicies)
	}
	return keys
}

// start runs one refresh epoch. refresh bypasses the page cache.
func (d *DashboardScreen) start(refresh bool) tea.Cmd {
	cmds := []tea.Cmd{style.SpinTick(d.spinner)}
	for _, key := range d.begin(refresh) {
		cmds = append(cmds, d.job(key, refresh))
	}
	cmds = append(cmds, d.scheduleAutoRefresh())
	d.updateViewport() // show the loading states now, not at the first result
	return tea.Batch(cmds...)
}

func (d *DashboardScreen) Init() tea.Cmd { return d.start(false) }

func (d *DashboardScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		d.width = msg.Width
		d.height = msg.Height
		vpHeight := msg.Height - 2 // title line + status line
		if vpHeight < 1 {
			vpHeight = 1
		}
		if !d.ready {
			d.viewport = viewport.New(msg.Width, vpHeight)
			d.ready = true
		} else {
			d.viewport.Width = msg.Width
			d.viewport.Height = vpHeight
		}
		d.viewport.SetContent(d.renderContent())
		return d, nil

	case fetch.CountResultMsg:
		if !d.current(msg.ResourceKey, msg.Generation) {
			return d, nil
		}
		return d, d.onCount(msg)

	case fetch.ListResultMsg:
		if !d.current(msg.ResourceKey, msg.Generation) {
			return d, nil
		}
		total := msg.TotalCount
		if msg.Err != nil {
			return d, d.onPage(msg.ResourceKey, fetch.PageResult{}, msg.Err)
		}
		return d, d.onPage(msg.ResourceKey, fetch.PageResult{Rows: msg.Data, Total: &total, Complete: true}, nil)

	case dashPageMsg:
		if !d.current(msg.Key, msg.Generation) {
			return d, nil
		}
		return d, d.onPage(msg.Key, msg.Result, msg.Err)

	case fetch.InsightsCountResultMsg:
		if !d.current(msg.ResourceKey, msg.Generation) {
			return d, nil
		}
		return d, d.onInsights(msg)

	case retryWidgetMsg:
		if d.covered || d.disposed || d.generations[msg.Key] != msg.generation || msg.epoch != d.epoch {
			return d, nil
		}
		return d, d.job(msg.Key, true)

	case autoRefreshMsg:
		if d.covered || d.disposed || !d.refreshPending || msg.generation != d.refreshGeneration {
			return d, nil
		}
		d.refreshPending = false
		d.refreshCancel = nil
		return d, d.start(true)

	case spinner.TickMsg:
		if d.anyLoading() && !style.Plain() {
			var cmd tea.Cmd
			d.spinner, cmd = d.spinner.Update(msg)
			d.updateViewport()
			return d, cmd
		}
		return d, nil

	case tea.KeyMsg:
		return d, d.key(msg)
	}

	return d, nil
}

// isZoneFocused returns true if the given focus zone name is currently focused.
func (d *DashboardScreen) isZoneFocused(zone string) bool { return d.zoneName() == zone }

// current reports whether a reply answers the newest request for key.
func (d *DashboardScreen) current(key string, gen int64) bool {
	g, ok := d.generations[key]
	return ok && g == gen
}

func (d *DashboardScreen) updateViewport() {
	if d.ready {
		d.viewport.SetContent(d.renderContent())
	}
}

func (d *DashboardScreen) anyLoading() bool {
	for _, v := range d.loading {
		if v {
			return true
		}
	}
	return false
}

// scheduleRetry schedules a retry for a failed widget with exponential
// backoff, bound to the key's current generation and the epoch. Returns nil if
// max retries exceeded.
func (d *DashboardScreen) scheduleRetry(key string, err error) tea.Cmd {
	count := d.retries[key]
	if count >= maxRetries || !retryable(err) {
		return nil
	}
	d.retries[key] = count + 1
	generation, epoch := d.generations[key], d.epoch
	return tea.Tick(retryDelay(count, err), func(time.Time) tea.Msg {
		return retryWidgetMsg{Key: key, generation: generation, epoch: epoch}
	})
}

// refreshIntervalFromConfig reads the auto-refresh interval from config.
func refreshIntervalFromConfig() time.Duration {
	secs := viper.GetInt("tui.refresh_interval")
	if secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// HelpKeys is the footer projection of Bindings ("key:action" pairs).
func (d *DashboardScreen) HelpKeys() string { return hints(d.Bindings()) }

func (d *DashboardScreen) View() string {
	var out []string
	out = append(out, d.titleLine())
	if d.ready {
		out = append(out, d.viewport.View())
	}
	out = append(out, d.statusLine())
	return strings.Join(out, "\n") + "\n"
}

// --- Data Aggregation ---

// aggregateUsers computes user status and MFA counts from raw user JSON.
func aggregateUsers(data []json.RawMessage) (*userAggregation, error) {
	return aggregateUsersAt(data, time.Now())
}

// aggregateUsersAt is aggregateUsers with the clock injected. A record that
// does not decode is an error: counts from fewer records would read as complete.
func aggregateUsersAt(data []json.RawMessage, now time.Time) (*userAggregation, error) {
	agg := &userAggregation{AsOf: now}
	for i, raw := range data {
		var u struct {
			Activated     *bool `json:"activated"`
			Suspended     bool  `json:"suspended"`
			AccountLocked bool  `json:"account_locked"`
			MFAEnrollment struct {
				OverallStatus string `json:"overallStatus"`
			} `json:"mfaEnrollment"`
			PasswordExpirationDate json.RawMessage `json:"password_expiration_date"`
			PasswordExpired        json.RawMessage `json:"password_expired"`
		}
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, fmt.Errorf("user %d of %d did not decode: %w %s counts would be incomplete", i+1, len(data), err, style.Glyphs().Dash)
		}
		agg.Total++
		switch {
		case u.AccountLocked:
			agg.Locked++
		case u.Suspended:
			agg.Suspended++
		case u.Activated == nil:
			agg.Unknown++
		case !*u.Activated:
			agg.Pending++
		default:
			agg.Active++
		}
		if u.MFAEnrollment.OverallStatus != "" {
			agg.MFASeen++
		}
		if u.MFAEnrollment.OverallStatus == "ENROLLED" {
			agg.MFAOn++
		}
		agg.addPasswordExpiry(u.PasswordExpirationDate, u.PasswordExpired, now)
	}
	return agg, nil
}

func present(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != `""`
}

// addPasswordExpiry counts one record's password expiry. A missing date is
// normal (no expiry); a date that does not parse is counted apart, never as
// expiring or expired.
func (a *userAggregation) addPasswordExpiry(date, expired json.RawMessage, now time.Time) {
	hasDate, isExpired := present(date), string(expired) == "true"
	if hasDate || present(expired) {
		a.PWSeen++
	}
	if isExpired {
		a.PWExpired++
		return
	}
	if !hasDate {
		return
	}
	var s string
	if json.Unmarshal(date, &s) != nil {
		a.PWBad++
		return
	}
	t, err := time.Parse(time.RFC3339, s)
	switch {
	case err != nil:
		a.PWBad++
	case t.Before(now):
		a.PWExpired++
	case t.Before(now.AddDate(0, 0, pwWarnDays)):
		a.PWExpiring++
	}
}

// aggregateDevices computes OS distribution and connectivity buckets from raw device JSON.
// The now parameter enables deterministic testing of time-based connectivity bucketing.
func aggregateDevices(data []json.RawMessage, now time.Time) (*deviceAggregation, error) {
	agg := &deviceAggregation{
		OSCounts: make(map[string]int),
		AsOf:     now,
	}
	for i, raw := range data {
		var dev struct {
			OS          string `json:"os"`
			LastContact string `json:"lastContact"`
		}
		if err := json.Unmarshal(raw, &dev); err != nil {
			return nil, fmt.Errorf("device %d of %d did not decode: %w %s counts would be incomplete", i+1, len(data), err, style.Glyphs().Dash)
		}
		agg.Total++

		// OS distribution.
		osName := dev.OS
		if osName == "" {
			osName = "Unknown"
		}
		agg.OSCounts[osName]++

		// Connectivity bucketing based on lastContact.
		if dev.LastContact != "" {
			if t, err := time.Parse(time.RFC3339, dev.LastContact); err == nil {
				age := now.Sub(t)
				switch {
				case age < time.Hour:
					agg.Online++
				case age < 24*time.Hour:
					agg.Recent++
				case age < 7*24*time.Hour:
					agg.Stale++
				default:
					agg.Offline++
				}
				if age >= 30*24*time.Hour {
					agg.Offline30++
				}
				continue
			}
		}
		if dev.LastContact == "" {
			agg.Offline++ // never contacted
			agg.Never++
		} else {
			// Present but unparsable is drift: count it, don't call it Offline.
			agg.BadLastContact++
		}
	}
	return agg, nil
}
