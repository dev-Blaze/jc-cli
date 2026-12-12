package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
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

// newV2ClientForPatchPolicies is overridable for tests.
var newV2ClientForPatchPolicies = api.NewV2Client

// patchPolicyTemplates pins the OS-update template family → OS label.
// JumpCloud patch management is entirely policy-template-based; these
// 12 names were verified on the live tenant during the KLA-481 recon
// (2026-07-16). A JumpCloud template rename makes the pinned-constant
// test fail rather than silently emptying the screen.
var patchPolicyTemplates = map[string]string{
	"system_updates_windows":                          "Windows",
	"system_updates_osp_windows":                      "Windows",
	"system_update_darwin":                            "macOS",
	"automatic_macOS_updates_darwin":                  "macOS",
	"automatic_macOS_updates_darwin_ddm":              "macOS",
	"software_update_enforcement_specific_darwin_ddm": "macOS",
	"software_update_preferences_darwin":              "macOS",
	"delay_software_updates_darwin":                   "macOS",
	"automatic_ios_updates_ios_ddm":                   "iOS",
	"software_update_enforcement_specific_ios_ddm":    "iOS",
	"system_update_ubuntu_linux":                      "Linux",
	"system_update_policy_android":                    "Android",
}

// patchOSOrder fixes the group display order.
var patchOSOrder = []string{"macOS", "iOS", "Windows", "Linux", "Android"}

// PatchPoliciesListScreen lists the tenant's OS-update policies
// grouped by platform (KLA-481) — the TUI face of JumpCloud patch
// management, which has no dedicated API: it IS these policies.
type PatchPoliciesListScreen struct {
	session *session.Session
	rows    []patchPolicyRow
	list    *component.PickList[patchPolicyRow]
	loading bool
	loaded  bool
	loadErr error
	spinner spinner.Model
	frame   int

	width, height int
}

// patchPolicyRow is one OS-update policy.
type patchPolicyRow struct {
	ID       string
	Name     string
	Template string
	OS       string
}

// loadPatchPoliciesMsg carries the filtered list.
type loadPatchPoliciesMsg struct {
	rows []patchPolicyRow
	err  error
}

func NewPatchPoliciesListScreen() *PatchPoliciesListScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	s := &PatchPoliciesListScreen{spinner: sp, loading: true}
	s.list = component.NewPickList(component.PickListOptions[patchPolicyRow]{
		ID:      func(r patchPolicyRow) string { return r.ID },
		Search:  func(r patchPolicyRow) string { return safe(r.Name) + " " + r.Template + " " + r.OS },
		Section: func(r patchPolicyRow) string { return r.OS },
		Row: func(r patchPolicyRow) json.RawMessage {
			b, _ := json.Marshal(map[string]string{"name": safe(r.Name), "template": safe(r.Template)})
			return b
		},
		Specs: []component.Column{
			{Key: "name", Title: "POLICY", MinWidth: 14, Flex: 3},
			{Key: "template", Title: "TEMPLATE", MinWidth: 12, Flex: 2},
		},
		Noun: "OS-update policies",
	})
	return s
}

func (s *PatchPoliciesListScreen) Title() string { return "Patch Management" }

func (s *PatchPoliciesListScreen) SetSession(v *session.Session) { s.session = v }

func (s *PatchPoliciesListScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// loadCmd lists /policies and keeps the OS-update template family.
// Client-side filtering — same rationale as the MDM policy lists: no
// template-name filter server-side, and policy counts are small.
func (s *PatchPoliciesListScreen) loadCmd() tea.Cmd {
	newV2 := newV2ClientForPatchPolicies // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return loadPatchPoliciesMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := client.ListAll(ctx, "/policies", api.V2ListOptions{})
		if err != nil {
			return loadPatchPoliciesMsg{err: err}
		}
		var rows []patchPolicyRow
		for i, raw := range result.Data {
			var p struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Template struct {
					Name string `json:"name"`
				} `json:"template"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return loadPatchPoliciesMsg{err: fmt.Errorf("policy %d of %d did not decode: %w %s the list would be incomplete", i+1, len(result.Data), err, style.Glyphs().Dash)}
			}
			os, ok := patchPolicyTemplates[p.Template.Name]
			if !ok {
				continue
			}
			rows = append(rows, patchPolicyRow{ID: p.ID, Name: p.Name, Template: p.Template.Name, OS: os})
		}
		// Group by OS (fixed order), name within group.
		osRank := map[string]int{}
		for i, os := range patchOSOrder {
			osRank[os] = i
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].OS != rows[j].OS {
				return osRank[rows[i].OS] < osRank[rows[j].OS]
			}
			return rows[i].Name < rows[j].Name
		})
		return loadPatchPoliciesMsg{rows: rows}
	}
}

func (s *PatchPoliciesListScreen) refresh() tea.Cmd {
	if s.loading {
		return nil
	}
	s.loading, s.loadErr = true, nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *PatchPoliciesListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
	case loadPatchPoliciesMsg:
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
			t62PickMouse(s.list, m, 1) // the count line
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

func (s *PatchPoliciesListScreen) ready() bool { return s.loaded && s.loadErr == nil && !s.loading }

// TextInputActive is true while the filter has focus.
func (s *PatchPoliciesListScreen) TextInputActive() bool { return s.ready() && s.list.Filtering() }

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *PatchPoliciesListScreen) HelpKeys() string { return hints(s.Bindings()) }

// Bindings are the keys of the current state: loading and the empty or failed
// tenant offer only what works there.
func (s *PatchPoliciesListScreen) Bindings() []binding.Binding {
	back := hid(popCmdFn, nil, "esc")
	switch {
	case s.loading:
		return []binding.Binding{back}
	case s.loadErr != nil || !s.loaded:
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.refresh, nil), back}
	case len(s.rows) == 0:
		return []binding.Binding{adv(groupAct, 90, "r", "refresh", []string{"r"}, s.refresh, nil), back}
	}
	search := func(r patchPolicyRow) string { return safe(r.Name) + " " + r.Template + " " + r.OS }
	bs := t58PickBindings(s.list, func() int { return t58Matches(s.rows, s.list.Filter(), search) }, "detail", func(r patchPolicyRow) tea.Cmd {
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewPatchPolicyDetailScreen(r)} }
	})
	return append(bs, adv(groupAct, 50, "r", "refresh", []string{"r"}, s.refresh, func() bool { return !s.list.Filtering() }))
}

func (s *PatchPoliciesListScreen) View() string {
	w, h := t58Size(s.width, s.height)
	switch {
	case s.loading || !s.loaded && s.loadErr == nil:
		return t58Loading(w, h, "OS-update policies", s.frame)
	case s.loadErr != nil:
		p := component.ErrorPanel{Width: w, Height: h, Err: s.loadErr, Actions: []key.Binding{t58Retry()}}
		if s.session != nil {
			hs := s.session.Hosts()
			p.Host, p.Region = hs.V2, hs.Region
		}
		return p.View()
	case len(s.rows) == 0:
		guide := []string{
			"Create them in the Admin Portal (Policy Management) or with",
			"`jc policies create` using an OS-update template, for example",
			"system_updates_windows or automatic_macOS_updates_darwin_ddm.",
		}
		room := max(h-len(guide)-1, 0)
		out := component.Empty{Width: w, Height: room, Noun: "OS-update policies"}.View()
		for _, g := range guide[:min(len(guide), max(h-room, 0))] {
			out += "\n" + style.DimRow.Render(cellTrunc(g, w))
		}
		return strings.TrimLeft(out, "\n")
	}
	s.list.Width, s.list.Height = w, max(h-1, 0)
	return style.Subtitle.Render(cellTrunc(fmt.Sprintf("%d OS-update policies", len(s.rows)), w)) + "\n" + s.list.View()
}

// PatchPolicyDetailScreen fetches one policy and renders its
// configured values generically — patch templates carry flat
// configFields (no base64 payloads to decode).
type PatchPolicyDetailScreen struct {
	session *session.Session
	row     patchPolicyRow
	loading bool
	loadErr error
	values  []patchPolicyValue
	spinner spinner.Model
	frame   int
	pager   t58Pager

	width, height int
}

type patchPolicyValue struct {
	Name  string
	Value string
}

// loadPatchPolicyDetailMsg carries the decoded values.
type loadPatchPolicyDetailMsg struct {
	values []patchPolicyValue
	err    error
}

func NewPatchPolicyDetailScreen(row patchPolicyRow) *PatchPolicyDetailScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	return &PatchPolicyDetailScreen{row: row, spinner: sp, loading: true}
}

func (s *PatchPolicyDetailScreen) Title() string { return "Patch policy: " + safe(s.row.Name) }

func (s *PatchPolicyDetailScreen) SetSession(v *session.Session) { s.session = v }

func (s *PatchPolicyDetailScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *PatchPolicyDetailScreen) loadCmd() tea.Cmd {
	id := s.row.ID
	newV2 := newV2ClientForPatchPolicies // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return loadPatchPolicyDetailMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		raw, err := client.Get(ctx, "/policies/"+url.PathEscape(id))
		if err != nil {
			return loadPatchPolicyDetailMsg{err: err}
		}
		var p struct {
			Values []struct {
				ConfigFieldName string `json:"configFieldName"`
				Value           any    `json:"value"`
			} `json:"values"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return loadPatchPolicyDetailMsg{err: err}
		}
		values := make([]patchPolicyValue, 0, len(p.Values))
		for _, v := range p.Values {
			rendered := fmt.Sprintf("%v", v.Value)
			if data, err := json.Marshal(v.Value); err == nil && (strings.HasPrefix(string(data), "{") || strings.HasPrefix(string(data), "[")) {
				rendered = string(data)
			}
			values = append(values, patchPolicyValue{Name: v.ConfigFieldName, Value: rendered})
		}
		return loadPatchPolicyDetailMsg{values: values}
	}
}

func (s *PatchPolicyDetailScreen) retry() tea.Cmd {
	if s.loading {
		return nil
	}
	s.loading, s.loadErr = true, nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// Bindings: scrolling only when the body overflows, retry only after a failure.
func (s *PatchPolicyDetailScreen) Bindings() []binding.Binding {
	bs := []binding.Binding{hid(popCmdFn, nil, "esc")}
	if s.loadErr != nil && !s.loading {
		return append(bs, adv(groupAct, 90, "r", "retry", []string{"r"}, s.retry, nil))
	}
	return append(s.pager.bindings(), bs...)
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *PatchPolicyDetailScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *PatchPolicyDetailScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.layout()
		return s, nil
	case spinner.TickMsg:
		if s.loading {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			s.frame++
			return s, cmd
		}
		return s, nil
	case loadPatchPolicyDetailMsg:
		s.loading = false
		s.values, s.loadErr = m.values, m.err
		s.layout()
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

// layout rebuilds and measures the body; Bindings read what it decided.
func (s *PatchPolicyDetailScreen) layout() (w, h int) {
	w, h = t58Size(s.width, s.height)
	lines := []string{style.SectionHeader.Render("Configured values")}
	for _, v := range s.values {
		lines = append(lines, t58Wrapped(v.Name, v.Value, w)...)
	}
	s.pager.set(lines)
	s.pager.measure(max(h-1, 0))
	return w, h
}

func (s *PatchPolicyDetailScreen) View() string {
	w, h := s.layout()
	head := style.Subtitle.Render(cellTrunc(fmt.Sprintf("%s %s %s (%s)", safe(s.row.Name), style.Glyphs().Dash, safe(s.row.OS), safe(s.row.Template)), w))
	body := max(h-1, 0)
	switch {
	case s.loading:
		return head + "\n" + t58Loading(w, body, "policy values", s.frame)
	case s.loadErr != nil:
		p := component.ErrorPanel{Width: w, Height: body, Err: s.loadErr, Actions: []key.Binding{t58Retry()}}
		if s.session != nil {
			hs := s.session.Hosts()
			p.Host, p.Region = hs.V2, hs.Region
		}
		return head + "\n" + p.View()
	case len(s.values) == 0:
		return head + "\n" + style.DimRow.Render(cellTrunc("  No configured values (template defaults apply).", w))
	}
	return head + "\n" + s.pager.render(w, body)
}
