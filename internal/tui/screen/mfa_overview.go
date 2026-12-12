package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// newV1ClientForMFAOverview is overridable for tests.
var newV1ClientForMFAOverview = api.NewV1Client

// mfaFactor names one enrollment factor, in display order. Field names
// verified live on systemusers.mfaEnrollment (2026-07-16).
var mfaFactors = []struct{ Key, Label string }{
	{"totpStatus", "TOTP (authenticator app)"},
	{"webAuthnStatus", "WebAuthn (security key / passkey)"},
	{"pushStatus", "Push (JumpCloud Protect)"},
	{"jcGoStatus", "JumpCloud Go"},
	{"smsStatus", "SMS"},
}

// mfaOverviewData is the aggregated dashboard state.
type mfaOverviewData struct {
	RequireAdminMFA    bool
	AllowUnenrolledPWR bool

	TotalUsers   int
	Enrolled     int // overallStatus == ENROLLED
	Excluded     int // mfa.exclusion
	FactorCounts map[string]int
	NotEnrolled  []string // usernames, sorted
}

// MFAOverviewScreen is a read-only MFA posture dashboard (KLA-482):
// org-level knobs + per-factor enrollment aggregation + the actionable
// not-enrolled list. JumpCloud exposes no public MFA *configuration*
// endpoint — editing TOTP/WebAuthn/Push settings stays in the Admin
// Portal, and the footer says so.
type MFAOverviewScreen struct {
	loading bool
	err     string
	have    bool      // data holds a successful read (it stays on screen through a failed refresh)
	updated time.Time // when that read finished
	data    mfaOverviewData
	spinner spinner.Model
	scroll  int

	fetcher    *fetch.Fetcher // its page cache holds the dashboard's user read
	fetcherSet bool

	width, height int
}

// mfaOverviewLoadedMsg carries the aggregate.
type mfaOverviewLoadedMsg struct {
	data mfaOverviewData
	err  error
}

func NewMFAOverviewScreen() *MFAOverviewScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner
	return &MFAOverviewScreen{spinner: sp, loading: true, fetcher: fetch.NewDetachedFetcher()}
}

// SetFetcher injects a fetcher (tests).
func (s *MFAOverviewScreen) SetFetcher(f *fetch.Fetcher) { s.fetcher, s.fetcherSet = f, true }

// SetSession attaches the session; its page cache is shared with the dashboard.
func (s *MFAOverviewScreen) SetSession(v *session.Session) {
	if v != nil && v.Fetcher() != nil && !s.fetcherSet {
		s.fetcher = v.Fetcher()
	}
}

func (s *MFAOverviewScreen) Title() string { return "MFA Overview" }

func (s *MFAOverviewScreen) Init() tea.Cmd {
	if style.Plain() {
		return s.loadCmd() // no animation in plain mode
	}
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// loadCmd reads the aggregate, using a fresh cached user read if there is one.
func (s *MFAOverviewScreen) loadCmd() tea.Cmd { return s.loadOpt(false) }

// usersKey is the dashboard's whole-user read: the same query, so the page
// cache can serve one to the other.
func mfaUsersKey() fetch.PageKey {
	return fetch.PageKey{Kind: "dash", Resource: "users", Query: listQuery{}.identity(), Order: fmt.Sprintf("cap=%d", dashRecordCap)}
}

func (s *MFAOverviewScreen) loadOpt(refresh bool) tea.Cmd {
	cache := s.fetcher
	newV1 := newV1ClientForMFAOverview // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV1()
		if err != nil {
			return mfaOverviewLoadedMsg{err: fmt.Errorf("building v1 client: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		data := mfaOverviewData{FactorCounts: map[string]int{}}

		// Org-level knobs.
		orgsRaw, err := client.Get(ctx, "/organizations")
		if err != nil {
			return mfaOverviewLoadedMsg{err: fmt.Errorf("listing organizations: %w", err)}
		}
		var orgs struct {
			Results []struct {
				ID string `json:"id"`
			} `json:"results"`
		}
		if err := json.Unmarshal(orgsRaw, &orgs); err != nil || len(orgs.Results) == 0 {
			return mfaOverviewLoadedMsg{err: fmt.Errorf("no organizations visible to this API key")}
		}
		orgRaw, err := client.Get(ctx, "/organizations/"+orgs.Results[0].ID)
		if err != nil {
			return mfaOverviewLoadedMsg{err: fmt.Errorf("fetching organization: %w", err)}
		}
		var org struct {
			Settings struct {
				RequireAdminMFA bool `json:"requireAdminMFA"`
				PasswordPolicy  struct {
					AllowUnenrolledMFAPasswordReset bool `json:"allowUnenrolledMFAPasswordReset"`
				} `json:"passwordPolicy"`
			} `json:"settings"`
		}
		_ = json.Unmarshal(orgRaw, &org)
		data.RequireAdminMFA = org.Settings.RequireAdminMFA
		data.AllowUnenrolledPWR = org.Settings.PasswordPolicy.AllowUnenrolledMFAPasswordReset

		// Per-user enrollment aggregation. A complete, fresh read of the
		// same users (the dashboard's) is reused; a manual refresh bypasses it.
		var rows []json.RawMessage
		if cp, stale, ok := cache.CachedPage(mfaUsersKey(), refresh); ok && !stale && cp.Complete {
			rows = cp.Rows
		} else {
			users, err := client.ListAll(ctx, "/systemusers", api.ListOptions{})
			if err != nil {
				return mfaOverviewLoadedMsg{err: fmt.Errorf("listing users: %w", err)}
			}
			rows = users.Data
		}
		for i, raw := range rows {
			var u struct {
				Username string `json:"username"`
				MFA      struct {
					Exclusion bool `json:"exclusion"`
				} `json:"mfa"`
				MFAEnrollment map[string]any `json:"mfaEnrollment"`
			}
			if err := json.Unmarshal(raw, &u); err != nil {
				return mfaOverviewLoadedMsg{err: fmt.Errorf("user %d of %d did not decode: %w %s the list would be incomplete", i+1, len(rows), err, style.Glyphs().Dash)}
			}
			data.TotalUsers++
			if u.MFA.Exclusion {
				data.Excluded++
			}
			if u.MFAEnrollment["overallStatus"] == "ENROLLED" {
				data.Enrolled++
			} else {
				data.NotEnrolled = append(data.NotEnrolled, u.Username)
			}
			for _, f := range mfaFactors {
				if u.MFAEnrollment[f.Key] == "ENROLLED" {
					data.FactorCounts[f.Key]++
				}
			}
		}
		sort.Strings(data.NotEnrolled)
		return mfaOverviewLoadedMsg{data: data}
	}
}

func (s *MFAOverviewScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.clamp()
		return s, nil
	case spinner.TickMsg:
		if s.loading {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			return s, cmd
		}
		return s, nil
	case mfaOverviewLoadedMsg:
		s.loading = false
		if m.err != nil {
			s.err = m.err.Error() // a read already on screen stays
			return s, nil
		}
		s.data, s.err, s.have, s.updated = m.data, "", true, time.Now()
		s.clamp()
		return s, nil
	case tea.KeyMsg:
		switch m.String() {
		case "esc":
			return s, popCmd()
		case "r":
			if !s.loading {
				s.loading, s.err = true, ""
				if style.Plain() {
					return s, s.loadOpt(true)
				}
				return s, tea.Batch(style.SpinTick(s.spinner), s.loadOpt(true))
			}
		case "up", "k":
			s.scroll--
			s.clamp()
		case "down", "j":
			s.scroll++
			s.clamp()
		}
	}
	return s, nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// bodyLines builds the whole dashboard body (state line, org settings,
// enrollment aggregation, per-factor counts, the full not-enrolled list) so
// the View can window it. Windowing lets the not-enrolled list show every
// name (scrollable) rather than an arbitrary cap.
func (s *MFAOverviewScreen) bodyLines() []string {
	d := s.data
	var lines []string
	state := "updated " + timeText(s.updated)
	switch {
	case s.loading:
		state += " | refreshing"
	case s.err != "":
		state += " | refresh failed: " + safe(s.err) + " (r retry)"
	}
	lines = append(lines, style.Subtitle.Render(state), "")
	lines = append(lines, mfaHeader.Render("Org settings"),
		fmt.Sprintf("  %-42s %s", "Require MFA for administrators", onOff(d.RequireAdminMFA)),
		fmt.Sprintf("  %-42s %s", "Password reset without MFA enrollment", onOff(d.AllowUnenrolledPWR)),
		"", mfaHeader.Render("User enrollment"))
	overall := fmt.Sprintf("%d of %d users enrolled", d.Enrolled, d.TotalUsers)
	if d.Enrolled == d.TotalUsers && d.TotalUsers > 0 {
		lines = append(lines, "  "+style.Success.Render(overall))
	} else {
		lines = append(lines, "  "+style.Error.Render(overall))
	}
	if d.Excluded > 0 {
		lines = append(lines, fmt.Sprintf("  %d user(s) excluded from MFA requirements", d.Excluded))
	}
	lines = append(lines, "")
	for _, f := range mfaFactors {
		lines = append(lines, fmt.Sprintf("  %-42s %d/%d", f.Label, d.FactorCounts[f.Key], d.TotalUsers))
	}
	if len(d.NotEnrolled) > 0 {
		lines = append(lines, "", mfaHeader.Render(fmt.Sprintf("Not enrolled (%d)", len(d.NotEnrolled))))
		for _, name := range d.NotEnrolled {
			lines = append(lines, "  "+safe(name))
		}
	}
	return lines
}

// mfaHeader is a one-line section header (style.SectionHeader draws a rule and
// a margin: several lines, and box-drawing characters in plain mode).
var mfaHeader = lipgloss.NewStyle().Bold(true).Foreground(style.ColorPrimary)

func mfaNote() string {
	g := style.Glyphs()
	return "Factor configuration (TOTP/WebAuthn/Push settings) is Admin Portal-only " + g.Dash + " no public API. Duo lives under Access " + g.Arrow + " Duo Security."
}

func (s *MFAOverviewScreen) w() int {
	if s.width <= 0 {
		return 80
	}
	return s.width
}

// noteLines is the Admin-Portal note wrapped to the width.
func (s *MFAOverviewScreen) noteLines() []string {
	return strings.Split(lipgloss.NewStyle().Width(s.w()).Render(style.Subtitle.Render(mfaNote())), "\n")
}

// window is how many body lines fit above the note (one is the position
// line when the body overflows) and the largest scroll offset.
func (s *MFAOverviewScreen) window() (budget, maxOff int) {
	n := len(s.bodyLines())
	if s.height <= 0 {
		return n, 0
	}
	budget = s.height - len(s.noteLines())
	if n <= budget {
		return n, 0
	}
	budget = max(budget-1, 1)
	return budget, n - budget
}

// showing: there is a read to show (loaded, or kept through a failed refresh).
func (s *MFAOverviewScreen) showing() bool { return s.have }

func (s *MFAOverviewScreen) clamp() {
	_, maxOff := s.window()
	s.scroll = max(0, min(s.scroll, maxOff))
}

func (s *MFAOverviewScreen) View() string {
	w := s.w()
	var b strings.Builder
	switch {
	case !s.have && s.loading:
		busy := "Aggregating MFA posture (org settings + user enrollment)..."
		if !style.Plain() {
			busy = s.spinner.View() + " " + busy
		}
		fmt.Fprintln(&b, fit(busy, w))
		return b.String()
	case !s.have:
		fmt.Fprintln(&b, lipgloss.NewStyle().Width(w).Render(style.Error.Render("Error: "+safe(s.err))))
		fmt.Fprintln(&b, style.Subtitle.Render("failed: r retry"))
		return b.String()
	}
	lines := s.bodyLines()
	budget, maxOff := s.window()
	off := max(0, min(s.scroll, maxOff))
	end := min(off+budget, len(lines))
	for _, l := range lines[off:end] {
		fmt.Fprintln(&b, fit(l, w))
	}
	if maxOff > 0 {
		fmt.Fprintln(&b, style.Subtitle.Render(fit(fmt.Sprintf("lines %d-%d of %d", off+1, end, len(lines)), w)))
	}
	for _, l := range s.noteLines() {
		fmt.Fprintln(&b, l)
	}
	return b.String()
}
