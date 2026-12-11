package screen

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// BundleDetailScreen shows one bundle in full — metadata, the
// source/licensing attribution (first-class, per the KLA-468
// licensing gate), and every policy unit. `a` starts the apply flow,
// `s` opens the drift dashboard.
type BundleDetailScreen struct {
	bundle  *bundle.Bundle
	session *session.Session
	pg      t53Pager
}

func NewBundleDetailScreen(b *bundle.Bundle) *BundleDetailScreen {
	s := &BundleDetailScreen{bundle: b}
	s.pg.src = s.bodyLines
	return s
}

// SetSession implements session.Consumer: it decides whether apply is offered.
func (s *BundleDetailScreen) SetSession(v *session.Session) { s.session = v }

// bodyLines builds every line (headline, description, source, units); the
// pager wraps and windows them by cell width.
func (s *BundleDetailScreen) bodyLines() []string {
	bd := s.bundle
	origin := ""
	if bd.Source != nil {
		origin = bd.Source.Origin
	}
	lines := []string{style.Subtitle.Render(fmt.Sprintf("%s v%s (%s)", safe(bd.Name), safe(bd.Version), safe(origin)))}
	if bd.Description != "" {
		lines = append(lines, "", "  "+safe(bd.Description))
	}
	if bd.Source != nil {
		lines = append(lines, "", style.SectionHeader.Render("Source"))
		if bd.Source.Attribution != "" {
			lines = append(lines, "  "+safe(bd.Source.Attribution))
		}
		if bd.Source.License != "" {
			lines = append(lines, "  License: "+safe(bd.Source.License))
		}
		if bd.Source.URL != "" {
			lines = append(lines, "  "+safe(bd.Source.URL))
		}
	}
	lines = append(lines, "", style.SectionHeader.Render(fmt.Sprintf("Policy units (%d)", len(bd.Policies))))
	for i := range bd.Policies {
		u := &bd.Policies[i]
		lines = append(lines, "  "+unitSummary(u))
		if u.Description != "" {
			lines = append(lines, "    "+style.Subtitle.Render(safe(u.Description)))
		}
	}
	return lines
}

// Title: the breadcrumb carries the bundle name.
func (s *BundleDetailScreen) Title() string { return "Bundle: " + safe(s.bundle.Name) }

func (s *BundleDetailScreen) Init() tea.Cmd { return nil }

func (s *BundleDetailScreen) applyAvailable() bool {
	if s.session == nil {
		return false
	}
	return s.session.Check(session.NewAction([]string{"jc", "bundle", "apply"}, []string{"preview"}, []byte("{}"))) == nil
}

func (s *BundleDetailScreen) Bindings() []binding.Binding {
	b := s.bundle
	push := func(sc func() tui.Screen) func() tea.Cmd {
		return func() tea.Cmd { return func() tea.Msg { return tui.PushScreenMsg{Screen: sc()} } }
	}
	bs := []binding.Binding{
		adv(groupAct, 90, "a", "apply", []string{"a"}, push(func() tui.Screen { return NewBundleApplyScreen(b) }), s.applyAvailable),
		hid(func() tea.Cmd { return writeBlockedFlash(s.session, "applying a bundle writes policies") }, func() bool { return !s.applyAvailable() }, "a"),
		adv(groupAct, 80, "s", "status", []string{"s"}, push(func() tui.Screen { return NewBundleStatusScreen(b) }), nil),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil),
	}
	return append(bs, s.pg.bindings()...)
}

func (s *BundleDetailScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.pg.resize(m.Width, m.Height)
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

// unitSummary is one line per policy unit: kind + payload/setting/key
// count, plus the unit description (STIG rule IDs etc.) when present.
func unitSummary(u *bundle.PolicyUnit) string {
	var detail string
	switch u.Type {
	case bundle.UnitAppleProfile:
		detail = fmt.Sprintf("%s profile, %d payload(s)", safe(u.OS), len(u.Profile.Payloads))
	case bundle.UnitWindowsOMAURI:
		detail = fmt.Sprintf("%d OMA-URI setting(s)", len(u.Settings))
	case bundle.UnitWindowsRegistry:
		detail = fmt.Sprintf("%d registry key(s)", len(u.Keys))
	}
	return fmt.Sprintf("%s  %s", safe(u.Name), strings.TrimSpace(detail))
}

func (s *BundleDetailScreen) View() string { return s.pg.view() }
