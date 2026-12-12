package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// newV2ClientForDirectories is overridable for tests.
var newV2ClientForDirectories = api.NewV2Client

// DirectoriesListScreen is the unified directory-integrations view
// (KLA-479): every integration type in one list with OAuth health —
// a broken grant (expired/revoked consent) shows red here long before
// anyone notices sync failures.
type DirectoriesListScreen struct {
	session *session.Session
	rows    []directoryRow
	list    *component.PickList[directoryRow]
	loading bool
	loaded  bool  // a response arrived; rows is then the whole truth, even if empty
	loadErr error // typed, so a 403 and an unconfigured 404 read differently
	spinner spinner.Model
	frame   int

	width, height int
}

// Health is one of three states, never inferred from absence: "ok" (an OAuth
// status without an error), "error: ..." (an OAuth error) or "unknown" (no OAuth
// status reported, which is all that LDAP and Active Directory ever send).
const (
	directoryHealthOK      = "ok"
	directoryHealthUnknown = "unknown"
)

// directoryRow is one integration, with health pre-derived.
type directoryRow struct {
	ID     string
	Name   string
	Type   string
	Health string // directoryHealthOK, directoryHealthUnknown or "error: <code> — <message>"
	// Raw is the whole list entry, shown (redacted) on the detail screen.
	Raw map[string]any
}

// healthKind is "ok", "unknown" or "error". An empty Health is unknown.
func (r directoryRow) healthKind() string {
	switch {
	case r.Health == directoryHealthOK:
		return "ok"
	case strings.HasPrefix(r.Health, "error"):
		return "error"
	}
	return "unknown"
}

// loadDirectoriesMsg carries the fetch result.
type loadDirectoriesMsg struct {
	rows []directoryRow
	err  error
}

func NewDirectoriesListScreen() *DirectoriesListScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	s := &DirectoriesListScreen{spinner: sp, loading: true}
	s.list = component.NewPickList(component.PickListOptions[directoryRow]{
		ID:     directoryRow.pickID,
		Search: func(r directoryRow) string { return safe(r.Name) + " " + safe(r.Type) },
		Row: func(r directoryRow) json.RawMessage {
			b, _ := json.Marshal(map[string]string{"name": safe(r.Name), "type": safe(r.Type), "health": safe(r.healthText())})
			return b
		},
		Specs: []component.Column{
			{Key: "name", Title: "NAME", MinWidth: 12, Flex: 3},
			{Key: "type", Title: "TYPE", MinWidth: 10, Flex: 2},
			{Key: "health", Title: "HEALTH", MinWidth: 7, Flex: 3},
		},
		Noun: "directory integrations",
	})
	return s
}

func (r directoryRow) pickID() string {
	if r.ID != "" {
		return r.ID
	}
	return r.Type + "/" + r.Name
}

func (r directoryRow) healthText() string {
	if r.Health == "" {
		return directoryHealthUnknown
	}
	return r.Health
}

// Title matches the Home label so the breadcrumb and the menu agree.
func (s *DirectoriesListScreen) Title() string { return "Directory Integrations" }

func (s *DirectoriesListScreen) SetSession(v *session.Session) { s.session = v }

func (s *DirectoriesListScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *DirectoriesListScreen) loadCmd() tea.Cmd {
	newV2 := newV2ClientForDirectories // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return loadDirectoriesMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := client.ListAll(ctx, "/directories", api.V2ListOptions{})
		if err != nil {
			return loadDirectoriesMsg{err: err}
		}
		rows := make([]directoryRow, 0, len(result.Data))
		for i, raw := range result.Data {
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				return loadDirectoriesMsg{err: fmt.Errorf("directory %d of %d did not decode: %w %s the list would be incomplete", i+1, len(result.Data), err, style.Glyphs().Dash)}
			}
			name, _ := obj["name"].(string)
			id, _ := obj["id"].(string)
			typ, _ := obj["type"].(string)
			rows = append(rows, directoryRow{
				ID: id, Name: name, Type: typ,
				Health: directoryRowHealth(obj),
				Raw:    obj,
			})
		}
		return loadDirectoriesMsg{rows: rows}
	}
}

// directoryRowHealth derives health without reading absence as good news: an
// oAuthStatus object without an error is "ok"; one with an error carries it;
// no oAuthStatus at all is "unknown" (the CLI calls that "ok"; the TUI should not
// show a green verdict nothing reported).
func directoryRowHealth(obj map[string]any) string {
	status, ok := obj["oAuthStatus"].(map[string]any)
	if !ok {
		return directoryHealthUnknown
	}
	errCode, _ := status["error"].(string)
	if errCode == "" {
		return directoryHealthOK
	}
	if msg, _ := status["errorMessage"].(string); msg != "" {
		return "error: " + safe(errCode) + " " + style.Glyphs().Dash + " " + cellTrunc(safe(msg), 60)
	}
	return "error: " + safe(errCode)
}

func (s *DirectoriesListScreen) refresh() tea.Cmd {
	if s.loading {
		return nil
	}
	s.loading, s.loadErr = true, nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *DirectoriesListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		return s, nil
	case spinner.TickMsg:
		if s.loading {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			s.frame++
			return s, cmd
		}
		return s, nil
	case loadDirectoriesMsg:
		s.loading = false
		if m.err != nil {
			s.loadErr, s.loaded, s.rows = m.err, false, nil
			s.list.SetItems(nil)
			return s, nil
		}
		s.loadErr, s.loaded, s.rows = nil, true, m.rows
		s.list.SetItems(m.rows)
		return s, nil
	case tea.MouseMsg:
		if s.ready() && len(s.rows) > 0 {
			t62PickMouse(s.list, m, 1) // the summary line
		}
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		return s, s.list.Update(m)
	}
	return s, nil
}

// TextInputActive is true while the filter has focus.
func (s *DirectoriesListScreen) TextInputActive() bool { return s.ready() && s.list.Filtering() }

func (s *DirectoriesListScreen) ready() bool { return s.loaded && s.loadErr == nil && !s.loading }

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *DirectoriesListScreen) HelpKeys() string { return hints(s.Bindings()) }

// Bindings are the keys of the current state: only retry while it failed, only
// back while it loads, the list keys once there is something to list.
func (s *DirectoriesListScreen) Bindings() []binding.Binding {
	back := hid(popCmdFn, nil, "esc")
	switch {
	case s.loading:
		return []binding.Binding{back}
	case s.loadErr != nil || !s.loaded:
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.refresh, nil), back}
	case len(s.rows) == 0:
		return []binding.Binding{adv(groupAct, 90, "r", "refresh", []string{"r"}, s.refresh, nil), back}
	}
	search := func(r directoryRow) string { return safe(r.Name) + " " + safe(r.Type) }
	bs := t58PickBindings(s.list, func() int { return t58Matches(s.rows, s.list.Filter(), search) }, "detail", func(r directoryRow) tea.Cmd {
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewDirectoryDetailScreen(r)} }
	})
	return append(bs, adv(groupAct, 50, "r", "refresh", []string{"r"}, s.refresh, func() bool { return !s.list.Filtering() }))
}

func (s *DirectoriesListScreen) summary() string {
	var ok, bad, unknown int
	for _, r := range s.rows {
		switch r.healthKind() {
		case "ok":
			ok++
		case "error":
			bad++
		default:
			unknown++
		}
	}
	text := fmt.Sprintf("%d integrations", len(s.rows))
	var parts []string
	if bad > 0 {
		parts = append(parts, fmt.Sprintf("%d with OAuth errors", bad))
	}
	if unknown > 0 {
		parts = append(parts, fmt.Sprintf("%d health unknown", unknown))
	}
	if len(parts) > 0 {
		text += " " + style.Glyphs().Dash + " " + strings.Join(parts, ", ")
	} else if ok > 0 {
		text += " " + style.Glyphs().Dash + " all healthy"
	}
	return text
}

func (s *DirectoriesListScreen) View() string {
	w, h := t58Size(s.width, s.height)
	switch {
	case s.loading:
		return t58Loading(w, h, "directory integrations", s.frame)
	case s.loadErr != nil:
		p := component.ErrorPanel{Width: w, Height: h, Err: s.loadErr, Integration: "Directory", Actions: s.panelActions()}
		if s.session != nil {
			hs := s.session.Hosts()
			p.Host, p.Region = hs.V2, hs.Region
		}
		return p.View()
	case !s.loaded:
		return t58Loading(w, h, "directory integrations", s.frame)
	case len(s.rows) == 0:
		return component.Empty{Width: w, Height: h, Noun: "directory integrations",
			Actions: []key.Binding{key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh"))}}.View()
	}
	s.list.Width, s.list.Height = w, max(h-1, 0)
	return style.Subtitle.Render(cellTrunc(s.summary(), w)) + "\n" + s.list.View()
}

func (s *DirectoriesListScreen) panelActions() []key.Binding {
	return []key.Binding{key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry"))}
}

// DirectoryDetailScreen renders one integration in full — every field
// the list response carries, incl. the complete OAuth error text.
type DirectoryDetailScreen struct {
	row           directoryRow
	pager         t58Pager
	width, height int
}

func NewDirectoryDetailScreen(row directoryRow) *DirectoryDetailScreen {
	return &DirectoryDetailScreen{row: row}
}

func (s *DirectoryDetailScreen) Title() string { return "Directory: " + safe(s.row.Name) }

func (s *DirectoryDetailScreen) Init() tea.Cmd { return nil }

func (s *DirectoryDetailScreen) Bindings() []binding.Binding {
	return append(s.pager.bindings(), hid(popCmdFn, nil, "esc"))
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *DirectoryDetailScreen) HelpKeys() string { return hints(s.Bindings()) }

// layout rebuilds and measures the body; Bindings read what it decided.
func (s *DirectoryDetailScreen) layout() (w, h int) {
	w, h = t58Size(s.width, s.height)
	s.pager.set(s.bodyLines())
	s.pager.measure(max(h-1, 0))
	return w, h
}

func (s *DirectoryDetailScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.layout()
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

// bodyLines builds the detail body below the pinned title — health,
// remediation, and the (potentially large) raw-JSON dump — so the pager
// can window it and keep the footer on screen. Every server string is
// sanitized and secret-looking fields are redacted before anything is drawn.
func (s *DirectoryDetailScreen) bodyLines() []string {
	name := safe(s.row.Name)
	var lines []string
	switch s.row.healthKind() {
	case "ok":
		lines = append(lines, "  Health: "+style.Success.Render("ok"))
	case "error":
		lines = append(lines, "  Health: "+style.Error.Render(safe(s.row.Health)), "",
			"  Fix: re-authorize this integration in the Admin Portal",
			"  (Directory Integrations "+style.Glyphs().Arrow+" "+name+").")
	default:
		lines = append(lines, "  Health: "+style.Subtitle.Render("unknown"), "",
			"  This integration reported no OAuth status (LDAP and Active Directory",
			"  never do), so nothing here says whether it is healthy.")
	}
	lines = append(lines, "", style.SectionHeader.Render("Raw fields"))
	raw, _ := json.Marshal(s.row.Raw)
	if pretty, err := json.MarshalIndent(session.RedactPlan(raw), "  ", "  "); err == nil {
		for _, l := range strings.Split("  "+string(pretty), "\n") {
			lines = append(lines, safe(l))
		}
	}
	return lines
}

func (s *DirectoryDetailScreen) View() string {
	w, h := s.layout()
	head := style.Subtitle.Render(cellTrunc(fmt.Sprintf("%s (%s)", safe(s.row.Name), safe(s.row.Type)), w))
	return head + "\n" + s.pager.render(w, max(h-1, 0))
}
