package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// customMDMTemplateFamilyPrefix is the JumpCloud template-name
// prefix we filter on. Matches `custom_mdm_profile_darwin`,
// `custom_mdm_profile_ios`, etc. — i.e. every Custom MDM
// Configuration Profile family JumpCloud might add.
const customMDMTemplateFamilyPrefix = "custom_mdm_profile_"

// AppleMDMPoliciesListScreen lists existing JumpCloud policies whose
// template is in the Custom MDM Configuration Profile family. Drilling
// in fetches + decodes the policy and either opens the edit form
// (single-payload) or surfaces the multi-payload guard.
type AppleMDMPoliciesListScreen struct {
	session *session.Session
	list    *component.PickList[policyRow]
	all     []policyRow
	width   int
	height  int

	loading bool
	err     string
	loadGen int64

	// Drill-in decodes the policy in a side goroutine. Errors surface
	// inline; on success the edit screen pushes via PushScreenMsg. A
	// generation drops the result when the operator cancelled or left.
	drilling      bool
	drillGen      int64
	drillingError string
}

// policyRow is one entry in the list. Keep it tiny — the list call
// returns dozens of policies on a typical tenant and we don't decode
// the inner plist until the operator drills in.
type policyRow struct {
	ID       string
	Name     string
	Template string
}

// loadPoliciesMsg carries the list of custom-MDM policies back to the
// screen after the fetch goroutine returns.
type loadPoliciesMsg struct {
	policies []policyRow
	err      error
	gen      int64
}

// decodePolicyMsg carries the result of GET+decode on a single
// policy. nil err means we successfully resolved the schema and the
// caller can push the edit form.
type decodePolicyMsg struct {
	decoded apple_mdm.DecodedPolicy
	err     error
	gen     int64
}

// newV2ClientForMDMPolicies is overridable for tests. Mirrors the
// pattern used by the authoring screen.
var newV2ClientForMDMPolicies = api.NewV2Client

// NewAppleMDMPoliciesListScreen builds the screen. Initial fetch
// fires from Init so the visible delay is the first user-perceptible
// hint that this is API-backed (vs the offline payloads catalog).
func NewAppleMDMPoliciesListScreen() *AppleMDMPoliciesListScreen {
	s := &AppleMDMPoliciesListScreen{loading: true, width: 80}
	s.list = component.NewPickList(component.PickListOptions[policyRow]{
		ID:     func(p policyRow) string { return p.ID },
		Search: func(p policyRow) string { return p.Name + " " + p.Template + " " + p.ID },
		Row:    s.row,
		Specs: []component.Column{
			{Key: "name", Title: "NAME", MinWidth: 8, Flex: 3},
			{Key: "family", Title: "OS FAMILY", MinWidth: 9},
			{Key: "id", Title: "ID", MinWidth: 6},
		},
		Noun: "Custom MDM policies",
	})
	s.list.Loading = true
	return s
}

// tableChrome is what the table keeps for itself: the selection marker, the
// scrollbar and a spare cell (4) plus the gap between columns (2 each).
func tableChrome(cols int) int { return 4 + 2*(cols-1) }

// colWidths splits the row so the table never needs horizontal scrolling: the
// ID and OS family are short and fixed, the name takes the rest. Cells are cut
// by cell width here, before the table measures them.
func (s *AppleMDMPoliciesListScreen) colWidths() (nameW, famW, idW int) {
	avail := max(s.width-tableChrome(3), 24)
	idW, famW = min(24, avail/3), 9
	return max(avail-idW-famW, 8), famW, idW
}

// osFamily is the template's OS family: custom_mdm_profile_darwin is "darwin".
func osFamily(template string) string {
	if f := strings.TrimPrefix(template, customMDMTemplateFamilyPrefix); f != "" {
		return f
	}
	return template
}

func (s *AppleMDMPoliciesListScreen) row(p policyRow) json.RawMessage {
	nameW, famW, idW := s.colWidths()
	b, _ := json.Marshal(map[string]string{"name": cellTrunc(safe(p.Name), nameW), "family": cellTrunc(safe(osFamily(p.Template)), famW), "id": cellTrunc(safe(p.ID), idW)})
	return b
}

// SetSession attaches the session before Init.
func (s *AppleMDMPoliciesListScreen) SetSession(v *session.Session) { s.session = v }

// Title matches the Home label.
func (s *AppleMDMPoliciesListScreen) Title() string { return "Apple MDM Custom Policies" }

func (s *AppleMDMPoliciesListScreen) TextInputActive() bool { return s.list.Filtering() }

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMPoliciesListScreen) HelpKeys() string { return hints(s.Bindings()) }

// SafeToLeave: the only work in flight is a read, so leaving just drops it.
func (s *AppleMDMPoliciesListScreen) SafeToLeave() bool { return true }

func (s *AppleMDMPoliciesListScreen) Init() tea.Cmd { return s.reload() }

// reload starts a fresh fetch and orphans any earlier one.
func (s *AppleMDMPoliciesListScreen) reload() tea.Cmd {
	s.loadGen++
	s.loading, s.err = true, ""
	s.list.Loading, s.list.Err = true, nil
	return s.loadCmd()
}

// loadCmd issues GET /policies and filters by template-name prefix.
// JumpCloud doesn't accept a string-prefix filter against template.name
// via the v2 query API, so we list everything and prefix-filter client-
// side. Custom MDM policy counts are typically dozens, not thousands —
// this is cheap.
func (s *AppleMDMPoliciesListScreen) loadCmd() tea.Cmd {
	gen, v2 := s.loadGen, v2For(s.session, newV2ClientForMDMPolicies)
	return func() tea.Msg {
		client, err := v2()
		if err != nil {
			return loadPoliciesMsg{gen: gen, err: fmt.Errorf("building v2 client: %w", err)}
		}
		result, err := client.ListAll(context.Background(), "/policies", api.V2ListOptions{})
		if err != nil {
			return loadPoliciesMsg{gen: gen, err: err}
		}
		rows := make([]policyRow, 0, len(result.Data))
		for i, raw := range result.Data {
			var p struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Template struct {
					Name string `json:"name"`
				} `json:"template"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return loadPoliciesMsg{gen: gen, err: fmt.Errorf("policy %d of %d did not decode: %w %s the list would be incomplete", i+1, len(result.Data), err, style.Glyphs().Dash)}
			}
			if !strings.HasPrefix(p.Template.Name, customMDMTemplateFamilyPrefix) {
				continue
			}
			rows = append(rows, policyRow{
				ID: p.ID, Name: p.Name, Template: p.Template.Name,
			})
		}
		return loadPoliciesMsg{gen: gen, policies: rows}
	}
}

func (s *AppleMDMPoliciesListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width != s.width {
			s.width = m.Width
			s.list.SetItems(s.all) // cells are cut to the width
		}
		s.height = m.Height
		return s, nil

	case tui.RefreshListMsg:
		return s, s.reload()

	case loadPoliciesMsg:
		if m.gen != s.loadGen {
			return s, nil
		}
		s.loading = false
		s.list.Loading = false
		if m.err != nil {
			s.err = m.err.Error()
			s.list.Err = fmt.Errorf("Error loading policies: %w", m.err)
			return s, nil
		}
		s.all = m.policies
		s.list.SetItems(s.all)
		return s, nil

	case decodePolicyMsg:
		if m.gen != s.drillGen || !s.drilling {
			return s, nil
		}
		s.drilling = false
		if m.err != nil {
			s.drillingError = m.err.Error()
			return s, nil
		}
		// Multi-payload bundles route to the guard screen; single
		// payloads route to the edit form.
		if m.decoded.IsMulti {
			d := m.decoded
			return s, func() tea.Msg {
				return tui.PushScreenMsg{Screen: NewAppleMDMMultiPayloadGuardScreen(d)}
			}
		}
		if m.decoded.Schema.Type == "" {
			s.drillingError = fmt.Sprintf(
				"policy uses payloadtype %q which isn't in the embedded catalog (release %s). "+
					"Drop to the Admin Portal to edit.",
				m.decoded.PayloadType, apple_mdm.SchemaRelease)
			return s, nil
		}
		d := m.decoded
		return s, func() tea.Msg {
			return tui.PushScreenMsg{Screen: NewAppleMDMPayloadsFormScreenForEdit(d)}
		}

	case tea.MouseMsg:
		if !s.loading && s.err == "" && !s.drilling {
			t62PickMouse(s.list, m, len(s.banner(s.viewWidth())))
		}
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if !s.loading && s.err == "" && !s.drilling {
			return s, s.list.Update(m) // filter text
		}
	}
	return s, nil
}

// Bindings are the keys of the current state; footer, help and dispatch share them.
func (s *AppleMDMPoliciesListScreen) Bindings() []binding.Binding {
	back := adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, func() bool { return s.list.Filter() == "" })
	switch {
	case s.drilling:
		return []binding.Binding{adv(groupNav, 90, "esc", "cancel", []string{"esc"}, func() tea.Cmd {
			s.drilling = false
			s.drillGen++
			return nil
		}, nil)}
	case s.loading:
		return []binding.Binding{back}
	case s.err != "":
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.reload, nil), back}
	case s.list.Filtering():
		return t51PickBindings(s.list, "", nil)
	}
	selected := func() bool { _, ok := s.list.Selected(); return ok }
	// Without a write path the form still opens (ctrl+s is refused there), so say "view".
	open := "edit"
	if !appleWriteAvailable(s.session, true) {
		open = "view"
	}
	bs := t51PickBindings(s.list, open, s.openRow)
	return append(bs,
		adv(groupAct, 50, "r", "refresh", []string{"r"}, s.reload, nil),
		adv(groupAct, 40, "y", "copy id", []string{"y"}, func() tea.Cmd {
			if p, ok := s.list.Selected(); ok {
				return copyCLI(p.ID)
			}
			return nil
		}, selected),
		back)
}

func (s *AppleMDMPoliciesListScreen) openRow(row policyRow) tea.Cmd {
	// Ignore Enter while a decode is already in flight. Pre-fix
	// (Bugbot PR #54 review) repeated Enter presses stacked multiple
	// GET+decode goroutines, each of which would PushScreenMsg on
	// success — the operator would end up with several stacked edit
	// screens from one drill-in.
	if s.drilling {
		return nil
	}
	s.drilling = true
	s.drillingError = ""
	s.drillGen++
	return s.decodeCmd(row.ID)
}

// decodeCmd does GET /policies/{id} and runs the decoder. Bundling
// these as one command keeps the screen state simple — we get one
// terminal message per drill-in.
func (s *AppleMDMPoliciesListScreen) decodeCmd(id string) tea.Cmd {
	gen, v2 := s.drillGen, v2For(s.session, newV2ClientForMDMPolicies)
	return func() tea.Msg {
		client, err := v2()
		if err != nil {
			return decodePolicyMsg{gen: gen, err: fmt.Errorf("building v2 client: %w", err)}
		}
		raw, err := client.Get(context.Background(), "/policies/"+id)
		if err != nil {
			return decodePolicyMsg{gen: gen, err: err}
		}
		decoded, err := apple_mdm.DecodeCustomMDMPolicy(raw)
		if err != nil {
			return decodePolicyMsg{gen: gen, err: err}
		}
		return decodePolicyMsg{gen: gen, decoded: decoded}
	}
}

func (s *AppleMDMPoliciesListScreen) View() string {
	w, h := s.width, s.height
	if w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	if s.drilling {
		return component.Loading{Width: w, Height: h, Noun: "policy"}.View()
	}
	out := s.banner(w)
	t51Sized(s.list, w, h, len(out))
	return strings.Join(append(out, s.list.View()), "\n")
}

// viewWidth is the width View lays out in.
func (s *AppleMDMPoliciesListScreen) viewWidth() int {
	if s.width <= 0 || s.height <= 0 {
		return 80
	}
	return s.width
}

// banner is the open-failure lines drawn above the list.
func (s *AppleMDMPoliciesListScreen) banner(w int) []string {
	if s.drillingError == "" {
		return nil
	}
	return t51Wrapped(style.Error, "Could not open policy: "+safe(s.drillingError), w, 3)
}
