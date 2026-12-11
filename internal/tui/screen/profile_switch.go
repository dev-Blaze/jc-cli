package screen

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// ProfileOption is one configured profile as the switcher shows it. It comes
// from configuration only; nothing here resolves a credential.
type ProfileOption struct {
	Name, OrgID, Role, Auth string
	HasCredential, Current  bool
}

// ProfileSwitchView is everything the switcher shows, read when it opens.
// Blocked is asked again on every key, so a write that starts while the
// switcher is open disables it.
type ProfileSwitchView struct {
	Options []ProfileOption
	// Region describes where requests go, for example "us (default)". It is
	// the same for every profile: it is not a per-profile setting.
	Region string
	// Blocked returns why switching is disabled (a pinned profile, an
	// override, a write in flight), or "".
	Blocked func() string
}

func (v ProfileSwitchView) blocked() string {
	if v.Blocked == nil {
		return ""
	}
	return v.Blocked()
}

// ProfileSwitchOverlay previews a profile and, on enter, asks the shell to end
// this session and start one for it. Esc cancels; nothing changes until enter.
type ProfileSwitchOverlay struct {
	view          ProfileSwitchView
	cursor        int
	width, height int
}

// NewProfileSwitchOverlay opens with the cursor on the profile in use.
func NewProfileSwitchOverlay(v ProfileSwitchView) *ProfileSwitchOverlay {
	o := &ProfileSwitchOverlay{view: v}
	for i, p := range v.Options {
		if p.Current {
			o.cursor = i
		}
	}
	return o
}

// InstallProfileSwitch adds P (browse modes only: it is literal in text input
// and confirmations) and returns the palette action for the same switcher.
// Nothing is installed when view is nil, so no hint advertises a switch that
// cannot happen.
func InstallProfileSwitch(app *tui.App, view func() ProfileSwitchView) (PaletteAction, bool) {
	if view == nil {
		return PaletteAction{}, false
	}
	open := func() tea.Cmd {
		return func() tea.Msg { return tui.OpenOverlayMsg{Overlay: NewProfileSwitchOverlay(view())} }
	}
	app.InstallGlobal(binding.Binding{Key: key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "profile")), Group: "Global", Priority: 21, Enabled: app.BrowseMode, Handler: open})
	return PaletteAction{Label: "Switch profile", Detail: "this session only", Run: open}, true
}

func (*ProfileSwitchOverlay) Init() tea.Cmd { return nil }

func (o *ProfileSwitchOverlay) selected() (ProfileOption, bool) {
	if o.cursor < 0 || o.cursor >= len(o.view.Options) {
		return ProfileOption{}, false
	}
	return o.view.Options[o.cursor], true
}

// refusal is why enter would do nothing now, or "".
func (o *ProfileSwitchOverlay) refusal() string {
	if r := o.view.blocked(); r != "" {
		return r
	}
	p, ok := o.selected()
	switch {
	case !ok:
		return "no profile selected"
	case p.Current:
		return "this is the profile in use"
	case !p.HasCredential:
		return "no credential is configured for " + safe(p.Name)
	}
	return ""
}

func (o *ProfileSwitchOverlay) Bindings() []binding.Binding {
	mk := func(k, label string, enabled func() bool, fn func() tea.Cmd) binding.Binding {
		return binding.Binding{Key: key.NewBinding(key.WithKeys(k), key.WithHelp(k, label)), Group: "Switch profile", Enabled: enabled, Handler: fn}
	}
	return []binding.Binding{
		mk("esc", "cancel", nil, func() tea.Cmd { return closeThen(nil) }),
		mk("up", "previous", func() bool { return o.cursor > 0 }, func() tea.Cmd { o.cursor--; return nil }),
		mk("down", "next", func() bool { return o.cursor < len(o.view.Options)-1 }, func() tea.Cmd { o.cursor++; return nil }),
		mk("enter", "switch", func() bool { return o.refusal() == "" }, func() tea.Cmd {
			p, _ := o.selected()
			return closeThen(func() tea.Msg { return tui.SwitchProfileMsg{Profile: p.Name} })
		}),
	}
}

func (o *ProfileSwitchOverlay) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		b := tui.ModalBounds(min(m.Width, 64), min(m.Height, 18), paletteFrame())
		o.width, o.height = b.Width, b.Height
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(o.Bindings()).Dispatch(m); ok {
			return o, cmd
		}
	}
	return o, nil
}

// wrap breaks s at spaces so a long reason stays readable inside the frame.
func (o *ProfileSwitchOverlay) wrap(s string) []string {
	return strings.Split(ansi.Wrap(s, o.width, ""), "\n")
}

func profileAuthText(p ProfileOption) string {
	switch {
	case !p.HasCredential:
		return "no credential configured"
	case p.Auth == "service_account":
		return "service account"
	}
	return "API key"
}

func (o *ProfileSwitchOverlay) View() string {
	if o.width <= 0 || o.height <= 0 {
		return ""
	}
	g := style.Glyphs()
	lines := []string{style.Focus.Render("Switch profile") + style.Hint.Render(" (this session only)")}
	blocked := o.view.blocked()
	if blocked != "" {
		lines = append(lines, o.wrap("Switching is disabled: "+safe(blocked))...)
	}
	var preview []string
	if p, ok := o.selected(); ok {
		org, role := "not set; checked against the API after switching", "read-write"
		if p.OrgID != "" {
			org = safe(p.OrgID)
		}
		if p.Role != "" {
			role = "read-only (writes are blocked)"
		}
		preview = []string{"", "Profile  " + safe(p.Name), "Org      " + org, "Role     " + role, "Auth     " + profileAuthText(p), "Region   " + safe(o.view.Region)}
		if r := o.refusal(); r != "" && blocked == "" {
			preview = append(preview, o.wrap("Cannot switch: "+r)...)
		}
	} else {
		preview = []string{"", "No profiles are configured."}
	}
	rows := max(1, min(len(o.view.Options), o.height-len(lines)-len(preview)))
	start := max(0, min(o.cursor-rows+1, len(o.view.Options)-rows))
	for i := start; i < len(o.view.Options) && i < start+rows; i++ {
		p := o.view.Options[i]
		line := safe(p.Name)
		if p.Current {
			line += "  (in use)"
		}
		if p.Role != "" {
			line += "  read-only"
		}
		if i == o.cursor {
			line = style.Selected.Render(ansi.Truncate(g.Selected+" "+line, o.width, ""))
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	lines = append(lines, preview...)
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], o.width, "")
	}
	if len(lines) > o.height {
		lines = lines[:o.height]
	}
	return paletteFrame().Render(strings.Join(lines, "\n"))
}

// Dispose lets the shell release this overlay like any other; it holds nothing.
func (*ProfileSwitchOverlay) Dispose() {}
