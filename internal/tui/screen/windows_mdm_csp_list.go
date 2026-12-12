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
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// WindowsMDMCSPListScreen browses Microsoft's Policy CSP settings catalog
// (KLA-462), the TUI face of `jc windows-mdm csp list`. The catalog is
// fetch-on-demand and never bundled: the first open may download the pinned DDF
// snapshot, so loading runs async, and a failed fetch offers a retry.
//
// Enter opens the setting; a adds it to the shared policy draft and c opens the
// draft as an OMA-URI policy form. Both draft keys are hidden when the session
// cannot write, since a draft that can never be saved is not offered.
type WindowsMDMCSPListScreen struct {
	list *component.PickList[windows_mdm.Setting]
	all  []windows_mdm.Setting

	width, height int

	loading  bool
	err      string // message; loadErr is the typed cause
	loadErr  error
	snapshot string
	spinner  spinner.Model
	frame    int
	session  *session.Session

	// draft accumulates the settings picked across screens. It is shared by
	// pointer with the show and form screens, so going back from the editor or
	// the picker lands on the same draft.
	draft *windowsMDMDraft
}

// windowsMDMDraft is the cross-screen policy draft: the settings picked while
// browsing plus what the form has typed so far, so leaving the editor and
// returning keeps both.
type windowsMDMDraft struct {
	settings []windows_mdm.Setting
	name     string            // policy name typed in the form
	values   map[string]string // typed value by URI
}

// add appends a setting unless it's already drafted (by URI).
func (d *windowsMDMDraft) add(s windows_mdm.Setting) bool {
	if d.has(s.URI) {
		return false
	}
	d.settings = append(d.settings, s)
	return true
}

func (d *windowsMDMDraft) has(uri string) bool {
	for _, existing := range d.settings {
		if existing.URI == uri {
			return true
		}
	}
	return false
}

// clear drops everything: the draft shipped.
func (d *windowsMDMDraft) clear() { d.settings, d.name, d.values = nil, "", nil }

// loadCatalogMsg carries the parsed catalog (or the fetch/parse error) back
// from the async loader.
type loadCatalogMsg struct {
	settings []windows_mdm.Setting
	snapshot string
	err      error
}

// windowsCSPCatalogLoader is overridable for tests: the default fetches/loads
// the real Microsoft snapshot via DefaultCatalog. The context is bounded so an
// unresponsive endpoint surfaces as the error/retry state instead of hanging
// the fetch goroutine after the operator left.
var windowsCSPCatalogLoader = func() ([]windows_mdm.Setting, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cat, err := windows_mdm.DefaultCatalog(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	return cat.Filter(windows_mdm.FilterOpts{}), cat.Snapshot, nil
}

// windowsWriteOK is true when this session could authorize the verb, using the
// same check execution uses. Keys that lead only to a write are hidden when it
// is false.
func windowsWriteOK(s *session.Session, argv ...string) bool {
	return s.Writable() && s.Check(session.NewAction(argv, []string{"preview"}, []byte("{}"))) == nil
}

var (
	omaCreateArgv = []string{"jc", "windows-mdm", "oma-uri", "create-policy"}
	regCreateArgv = []string{"jc", "windows-mdm", "registry", "create-policy"}
	policyUpdArgv = []string{"jc", "policies", "update"}
)

// NewWindowsMDMCSPListScreen builds the browse screen. The load fires from Init.
func NewWindowsMDMCSPListScreen() *WindowsMDMCSPListScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(spinner.Dot)
	sp.Style = style.Spinner
	s := &WindowsMDMCSPListScreen{spinner: sp, loading: true, draft: &windowsMDMDraft{}}
	s.list = component.NewPickList(component.PickListOptions[windows_mdm.Setting]{
		ID:     func(x windows_mdm.Setting) string { return x.URI },
		Search: func(x windows_mdm.Setting) string { return x.Area + "/" + x.Name + " " + x.URI + " " + x.Description },
		Row:    s.row,
		Specs: []component.Column{
			{Key: "setting", Title: "SETTING", MinWidth: 20, Flex: 1},
			{Key: "format", Title: "FORMAT", MinWidth: 6},
			{Key: "scope", Title: "SCOPE", MinWidth: 6},
		},
		Noun: "settings",
	})
	return s
}

func (s *WindowsMDMCSPListScreen) SetSession(v *session.Session) { s.session = v }

// row renders one catalog row. Every catalog string is untrusted text.
func (s *WindowsMDMCSPListScreen) row(x windows_mdm.Setting) json.RawMessage {
	mark := "  "
	if s.draft.has(x.URI) {
		mark = style.Glyphs().Selected + " "
	}
	format := x.Format
	if x.ADMXBacked {
		format += " ADMX"
	}
	b, _ := json.Marshal(map[string]string{"setting": mark + safe(x.Area+"/"+x.Name), "format": safe(format), "scope": safe(x.Scope)})
	return b
}

func (s *WindowsMDMCSPListScreen) Title() string { return "Windows MDM Policies (CSP)" }

func (s *WindowsMDMCSPListScreen) TextInputActive() bool { return s.list.Filtering() }

// Dirty is true while an unsaved draft exists: leaving would drop it.
func (s *WindowsMDMCSPListScreen) Dirty() bool { return len(s.draft.settings) > 0 }

// SafeToLeave: the only thing in flight is a read.
func (s *WindowsMDMCSPListScreen) SafeToLeave() bool { return true }
func (s *WindowsMDMCSPListScreen) Busy() bool        { return s.loading }

func (s *WindowsMDMCSPListScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

// loadCmd runs the (possibly downloading) catalog load off the UI goroutine.
func (s *WindowsMDMCSPListScreen) loadCmd() tea.Cmd {
	return func() tea.Msg {
		settings, snapshot, err := windowsCSPCatalogLoader()
		return loadCatalogMsg{settings: settings, snapshot: snapshot, err: err}
	}
}

func (s *WindowsMDMCSPListScreen) reload() tea.Cmd {
	s.loading, s.err, s.loadErr = true, "", nil
	return tea.Batch(style.SpinTick(s.spinner), s.loadCmd())
}

func (s *WindowsMDMCSPListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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

	case loadCatalogMsg:
		s.loading = false
		if m.err != nil {
			s.loadErr, s.err = m.err, m.err.Error()
			return s, nil
		}
		s.err, s.loadErr = "", nil
		s.all, s.snapshot = m.settings, m.snapshot
		s.list.SetItems(s.all)
		return s, nil

	case component.PickListEvent[windows_mdm.Setting]:
		if m.Kind == component.PickListEnter {
			return s, s.open(m.Item)
		}
		return s, nil

	case tea.MouseMsg:
		if !s.loading && s.err == "" {
			t62PickMouse(s.list, m, 1) // the count line
		}
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if !s.loading && s.err == "" {
			return s, s.list.Update(m)
		}
	}
	return s, nil
}

func (s *WindowsMDMCSPListScreen) writeOK() bool { return windowsWriteOK(s.session, omaCreateArgv...) }

func (s *WindowsMDMCSPListScreen) selected() (windows_mdm.Setting, bool) {
	if s.loading || s.err != "" {
		return windows_mdm.Setting{}, false
	}
	return s.list.Selected()
}

// Bindings are the keys of the current state only.
func (s *WindowsMDMCSPListScreen) Bindings() []binding.Binding {
	back := adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil)
	retry := adv(groupAct, 90, "r", "retry", []string{"r"}, s.reload, nil)
	switch {
	case s.loading:
		return []binding.Binding{back}
	case s.err != "":
		return []binding.Binding{retry, back}
	}
	vis, idx := s.visible(), -1
	if sel, ok := s.list.Selected(); ok {
		for i, x := range vis {
			if x.URI == sel.URI {
				idx = i
				break
			}
		}
	}
	out := windowsListBindings(s.list.Bindings(), idx, len(vis), "open")
	if s.list.Filtering() {
		return out
	}
	_, have := s.selected()
	out = append(out,
		adv(groupAct, 85, "a", "draft", []string{"a"}, s.toggleDraft, func() bool { return have && s.writeOK() }),
		adv(groupAct, 80, "c", "author", []string{"c"}, s.openDraft, func() bool { return len(s.draft.settings) > 0 && s.writeOK() }),
		hid(teach("Draft is empty: press a on a setting to add it"), func() bool { return len(s.draft.settings) == 0 && s.writeOK() }, "c"),
		hid(func() tea.Cmd { return writeBlockedFlash(s.session, "") }, func() bool { return !s.writeOK() }, "a", "c"),
		adv(groupAct, 90, "r", "refresh", []string{"r"}, s.reload, nil))
	if s.list.Filter() == "" {
		out = append(out, back)
	}
	return out
}

func (s *WindowsMDMCSPListScreen) open(setting windows_mdm.Setting) tea.Cmd {
	draft := s.draft
	return func() tea.Msg { return tui.PushScreenMsg{Screen: NewWindowsMDMCSPShowScreen(setting, draft)} }
}

// toggleDraft adds the focused setting, or removes it when already drafted.
func (s *WindowsMDMCSPListScreen) toggleDraft() tea.Cmd {
	x, ok := s.selected()
	if !ok {
		return nil
	}
	if s.draft.has(x.URI) {
		for i, d := range s.draft.settings {
			if d.URI == x.URI {
				s.draft.settings = append(s.draft.settings[:i], s.draft.settings[i+1:]...)
				break
			}
		}
		delete(s.draft.values, x.URI)
		s.list.SetItems(s.all)
		return flashCmd("Removed from draft", component.Info)
	}
	if note, refused := draftRefusal(x); refused {
		return flashCmd(note, component.Warn)
	}
	s.draft.add(x)
	s.list.SetItems(s.all)
	return flashCmd(fmt.Sprintf("Added: draft has %d setting(s)", len(s.draft.settings)), component.Info)
}

// openDraft pushes the OMA-URI form over the draft; the draft itself is shared,
// so coming back from the form shows the same one.
func (s *WindowsMDMCSPListScreen) openDraft() tea.Cmd {
	draft := s.draft
	if len(draft.settings) == 0 {
		return teach("Draft is empty: press a on a setting to add it")()
	}
	return func() tea.Msg { return tui.PushScreenMsg{Screen: NewWindowsMDMOMAURIFormScreen(draft)} }
}

// draftRefusal enforces the v1 authoring boundary: ADMX-backed values are XML
// blobs and an {instance} URI cannot be substituted in the form.
func draftRefusal(x windows_mdm.Setting) (string, bool) {
	switch {
	case x.ADMXBacked:
		return "ADMX-backed settings are browse-only here: their values are ADMX-style XML. Use `jc windows-mdm oma-uri create-policy` with an xml value.", true
	case x.RequiresInstance:
		return "This URI contains {instance}, which the form cannot substitute. Use `jc windows-mdm csp template`, edit the uri, then `oma-uri create-policy --settings-file`.", true
	}
	return "", false
}

func (s *WindowsMDMCSPListScreen) View() string {
	w, h := s.width, s.height
	if w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	switch {
	case s.loading:
		return component.Loading{Width: w, Height: h, Noun: "Policy CSP catalog", Frame: s.frame, Plain: style.Plain(),
			Actions: []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back"))}}.View()
	case s.err != "":
		panel := component.ErrorPanel{Width: w, Height: max(h-1, 1), Err: s.loadErr, Actions: []key.Binding{
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back"))}}
		return style.Error.Render("Error loading catalog") + "\n" + panel.View()
	}
	head := fmt.Sprintf("%d of %d settings (%s)", len(s.visible()), len(s.all), safe(s.snapshot))
	if n := len(s.draft.settings); n > 0 {
		head += fmt.Sprintf(" %s draft: %d", style.Glyphs().Sep, n)
	}
	out := []string{style.Subtitle.Render(ansi.Truncate(head, w, ellipsis()))}
	foot := ""
	if x, ok := s.list.Selected(); ok {
		foot = style.DimRow.Render(tailCut(safe(x.URI), w))
	}
	s.list.Width, s.list.Height = w, max(h-len(out)-1, 1)
	out = append(out, s.list.View())
	if foot != "" && h > 3 {
		out = append(out, foot)
	}
	return strings.Join(out, "\n")
}

// visible counts rows that match the filter, for the header.
func (s *WindowsMDMCSPListScreen) visible() []windows_mdm.Setting {
	q := strings.ToLower(s.list.Filter())
	if q == "" {
		return s.all
	}
	var out []windows_mdm.Setting
	for _, x := range s.all {
		if strings.Contains(strings.ToLower(x.Area+"/"+x.Name+" "+x.URI+" "+x.Description), q) {
			out = append(out, x)
		}
	}
	return out
}

// tailCut keeps the end of a long path, where the setting's own name is.
func tailCut(s string, w int) string {
	e := ellipsis()
	if w <= lipgloss.Width(e) || lipgloss.Width(s) <= w {
		return ansi.Truncate(s, max(w, 0), "")
	}
	return ansi.TruncateLeft(s, lipgloss.Width(s)-(w-lipgloss.Width(e)), e)
}
