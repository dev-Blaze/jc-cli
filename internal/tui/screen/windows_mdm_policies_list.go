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
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// WindowsMDMPoliciesListScreen lists existing JumpCloud Windows custom policies
// (Custom MDM (OMA-URI) + Custom Registry Keys), the edit counterpart to the CSP
// browse/create flow (KLA-464). Enter fetches and decodes the policy and opens
// the matching form pre-populated for a PUT; under a read_only session the same
// key only views it, since the form's save key is hidden there.
type WindowsMDMPoliciesListScreen struct {
	list *component.PickList[windowsPolicyRow]
	all  []windowsPolicyRow

	width, height int

	loading bool
	err     string // message; loadErr is the typed cause
	loadErr error
	spinner spinner.Model
	frame   int
	session *session.Session

	// drilling is a decode in flight (a read). gen drops the answer of a decode
	// the operator cancelled.
	drilling      bool
	drillingError string
	gen           int
}

// windowsPolicyRow is one list entry, kept tiny; values aren't decoded until
// the operator drills in.
type windowsPolicyRow struct {
	ID       string
	Name     string
	Template string
}

// kind is the short, readable template name.
func (r windowsPolicyRow) kind() string {
	if r.Template == windows_mdm.TemplateNameRegistry {
		return "Registry"
	}
	return "OMA-URI"
}

// loadWindowsPoliciesMsg carries the filtered policy list back from the fetch
// goroutine.
type loadWindowsPoliciesMsg struct {
	policies []windowsPolicyRow
	err      error
}

// decodeWindowsPolicyMsg carries the drill-in result: the decoded policy plus
// the (possibly nil) catalog used to rehydrate OMA-URI rows with enum/range
// metadata.
type decodeWindowsPolicyMsg struct {
	decoded windows_mdm.DecodedPolicy
	catalog *windows_mdm.Catalog
	err     error
	gen     int
}

// windowsEditCatalogLoader fetches the catalog for edit-row rehydration.
// Overridable for tests. A nil catalog is a soft failure: the form falls back
// to plain text rows rather than blocking the edit.
var windowsEditCatalogLoader = func() *windows_mdm.Catalog {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cat, err := windows_mdm.DefaultCatalog(ctx, nil)
	if err != nil {
		return nil
	}
	return cat
}

// NewWindowsMDMPoliciesListScreen builds the screen; the fetch fires from Init.
func NewWindowsMDMPoliciesListScreen() *WindowsMDMPoliciesListScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	s := &WindowsMDMPoliciesListScreen{spinner: sp, loading: true}
	s.list = component.NewPickList(component.PickListOptions[windowsPolicyRow]{
		ID:     func(r windowsPolicyRow) string { return r.ID },
		Search: func(r windowsPolicyRow) string { return r.Name + " " + r.kind() + " " + r.Template + " " + r.ID },
		Row: func(r windowsPolicyRow) json.RawMessage {
			b, _ := json.Marshal(map[string]string{"name": safe(r.Name), "kind": safe(r.kind())})
			return b
		},
		Specs: []component.Column{
			{Key: "name", Title: "NAME", MinWidth: 16, Flex: 1},
			{Key: "kind", Title: "KIND", MinWidth: 8},
		},
		Noun: "Windows custom policies",
	})
	return s
}

func (s *WindowsMDMPoliciesListScreen) SetSession(v *session.Session) { s.session = v }

func (s *WindowsMDMPoliciesListScreen) Title() string { return "Windows MDM Custom Policies" }

func (s *WindowsMDMPoliciesListScreen) TextInputActive() bool { return s.list.Filtering() }

// Busy and SafeToLeave: the list only ever reads (list and decode), so leaving
// drops a stale answer.
func (s *WindowsMDMPoliciesListScreen) Busy() bool        { return s.loading || s.drilling }
func (s *WindowsMDMPoliciesListScreen) SafeToLeave() bool { return true }

func (s *WindowsMDMPoliciesListScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// loadCmd lists /policies and keeps the two Windows custom template families.
// Client-side filtering: the v2 API has no template-name prefix filter and
// custom-policy counts are dozens, not thousands.
func (s *WindowsMDMPoliciesListScreen) loadCmd() tea.Cmd {
	newV2 := newV2ClientForWindowsMDM // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return loadWindowsPoliciesMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		result, err := client.ListAll(context.Background(), "/policies", api.V2ListOptions{})
		if err != nil {
			return loadWindowsPoliciesMsg{err: err}
		}
		rows := make([]windowsPolicyRow, 0, len(result.Data))
		for i, raw := range result.Data {
			var p struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Template struct {
					Name string `json:"name"`
				} `json:"template"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return loadWindowsPoliciesMsg{err: fmt.Errorf("policy %d of %d did not decode: %w %s the list would be incomplete", i+1, len(result.Data), err, style.Glyphs().Dash)}
			}
			if p.Template.Name != windows_mdm.TemplateNameOMAURI &&
				p.Template.Name != windows_mdm.TemplateNameRegistry {
				continue
			}
			rows = append(rows, windowsPolicyRow{ID: p.ID, Name: p.Name, Template: p.Template.Name})
		}
		return loadWindowsPoliciesMsg{policies: rows}
	}
}

func (s *WindowsMDMPoliciesListScreen) reload() tea.Cmd {
	s.loading, s.err, s.loadErr = true, "", nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *WindowsMDMPoliciesListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		return s, nil

	case spinner.TickMsg:
		if s.loading || s.drilling {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			s.frame++
			return s, cmd
		}
		return s, nil

	case loadWindowsPoliciesMsg:
		s.loading = false
		if m.err != nil {
			s.loadErr, s.err = m.err, m.err.Error()
			return s, nil
		}
		s.err, s.loadErr, s.all = "", nil, m.policies
		s.list.SetItems(s.all)
		return s, nil

	case decodeWindowsPolicyMsg:
		if m.gen != s.gen || !s.drilling {
			return s, nil // cancelled, or an older decode
		}
		s.drilling = false
		if m.err != nil {
			s.drillingError = m.err.Error()
			return s, nil
		}
		d, cat := m.decoded, m.catalog
		switch d.Kind {
		case windows_mdm.PolicyKindOMAURI:
			return s, func() tea.Msg { return tui.PushScreenMsg{Screen: NewWindowsMDMOMAURIFormScreenForEdit(d, cat)} }
		case windows_mdm.PolicyKindRegistry:
			return s, func() tea.Msg { return tui.PushScreenMsg{Screen: NewWindowsMDMRegistryFormScreenForEdit(d)} }
		}
		s.drillingError = fmt.Sprintf("unknown policy kind %q", d.Kind)
		return s, nil

	case component.PickListEvent[windowsPolicyRow]:
		if m.Kind == component.PickListEnter {
			return s, s.open(m.Item)
		}
		return s, nil

	case tea.MouseMsg:
		if !s.loading && s.err == "" && !s.drilling {
			top := 1 // the count line
			if s.drillingError != "" {
				top++
			}
			t62PickMouse(s.list, m, top)
		}
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if !s.loading && s.err == "" && !s.drilling {
			return s, s.list.Update(m)
		}
	}
	return s, nil
}

// Bindings are the keys of the current state only.
func (s *WindowsMDMPoliciesListScreen) Bindings() []binding.Binding {
	back := adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil)
	switch {
	case s.loading:
		return []binding.Binding{back}
	case s.err != "":
		return []binding.Binding{adv(groupAct, 90, "r", "retry", []string{"r"}, s.reload, nil), back}
	case s.drilling:
		return []binding.Binding{adv(groupAct, 90, "esc", "cancel", []string{"esc"}, func() tea.Cmd {
			s.drilling = false
			s.gen++
			return nil
		}, nil)}
	}
	verb := "view"
	if windowsWriteOK(s.session, policyUpdArgv...) {
		verb = "edit"
	}
	vis, idx := s.visible(), -1
	if sel, ok := s.list.Selected(); ok {
		for i, r := range vis {
			if r.ID == sel.ID {
				idx = i
				break
			}
		}
	}
	out := windowsListBindings(s.list.Bindings(), idx, len(vis), verb)
	if s.list.Filtering() {
		return out
	}
	out = append(out, adv(groupAct, 80, "r", "reload", []string{"r"}, s.reload, nil))
	if s.list.Filter() == "" {
		out = append(out, back)
	}
	return out
}

func (s *WindowsMDMPoliciesListScreen) open(row windowsPolicyRow) tea.Cmd {
	// A decode is already in flight: Enter must not stack edit screens. The
	// list has no bindings while drilling, so this guards direct callers.
	if s.drilling {
		return nil
	}
	s.drilling, s.drillingError = true, ""
	s.gen++
	return tea.Batch(style.SpinTick(s.spinner), s.decodeCmd(row.ID, s.gen))
}

// decodeCmd GETs the policy, decodes it, and (for OMA-URI policies) loads the
// catalog for row rehydration, all in one goroutine so the screen gets exactly
// one terminal message per drill-in.
func (s *WindowsMDMPoliciesListScreen) decodeCmd(id string, gen int) tea.Cmd {
	newV2 := newV2ClientForWindowsMDM // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return decodeWindowsPolicyMsg{gen: gen, err: fmt.Errorf("building v2 client: %w", err)}
		}
		raw, err := client.Get(context.Background(), "/policies/"+id)
		if err != nil {
			return decodeWindowsPolicyMsg{gen: gen, err: err}
		}
		decoded, err := windows_mdm.DecodeCustomWindowsPolicy(raw)
		if err != nil {
			return decodeWindowsPolicyMsg{gen: gen, err: err}
		}
		var cat *windows_mdm.Catalog
		if decoded.Kind == windows_mdm.PolicyKindOMAURI {
			// Soft dependency: a nil catalog just means text rows instead of
			// enum pick-lists; never block the edit on the snapshot fetch.
			cat = windowsEditCatalogLoader()
		}
		return decodeWindowsPolicyMsg{gen: gen, decoded: decoded, catalog: cat}
	}
}

func (s *WindowsMDMPoliciesListScreen) View() string {
	w, h := s.width, s.height
	if w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	switch {
	case s.loading:
		return component.Loading{Width: w, Height: h, Noun: "Windows custom policies", Frame: s.frame, Plain: style.Plain(),
			Actions: []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back"))}}.View()
	case s.err != "":
		panel := component.ErrorPanel{Width: w, Height: max(h-1, 1), Err: s.loadErr, Actions: []key.Binding{
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back"))}}
		return style.Error.Render("Error loading policies") + "\n" + panel.View()
	}
	head := fmt.Sprintf("%d Windows custom policies", len(s.all))
	var out []string
	switch {
	case s.drilling:
		head += " " + style.Glyphs().Sep + " decoding policy" + style.Glyphs().Ellipsis
	case s.drillingError != "":
		out = append(out, style.Error.Render(ansi.Truncate("Could not open policy: "+safe(s.drillingError), w, ellipsis())))
	}
	out = append([]string{style.Subtitle.Render(ansi.Truncate(head, w, ellipsis()))}, out...)
	s.list.Width, s.list.Height = w, max(h-len(out), 1)
	return strings.Join(append(out, s.list.View()), "\n")
}

// visible is the rows that match the filter, for the header and the key hints.
func (s *WindowsMDMPoliciesListScreen) visible() []windowsPolicyRow {
	q := strings.ToLower(s.list.Filter())
	if q == "" {
		return s.all
	}
	var out []windowsPolicyRow
	for _, r := range s.all {
		if strings.Contains(strings.ToLower(r.Name+" "+r.kind()+" "+r.Template+" "+r.ID), q) {
			out = append(out, r)
		}
	}
	return out
}
