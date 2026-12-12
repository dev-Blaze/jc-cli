package screen

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// AppleMDMMultiPayloadGuardScreen is shown when the operator drills
// into a Custom MDM policy whose mobileconfig bundles more than one
// inner Apple payload (e.g. the CIS Level 1 bundles 11 payloads in
// one envelope). v1 of the TUI edit flow doesn't support editing
// individual inner payloads from a multi-payload bundle — picking
// which one to edit requires its own UX that's deferred to a v2
// ticket. Until then this screen explains what's going on and points
// the operator at the Admin Portal. It has no write path at all.
type AppleMDMMultiPayloadGuardScreen struct {
	decoded       apple_mdm.DecodedPolicy
	width, height int
}

// NewAppleMDMMultiPayloadGuardScreen builds the guard from a decoded
// policy. We keep the decoded reference so a future v2 can offer
// "pick which inner payload to edit" without re-fetching.
func NewAppleMDMMultiPayloadGuardScreen(d apple_mdm.DecodedPolicy) *AppleMDMMultiPayloadGuardScreen {
	return &AppleMDMMultiPayloadGuardScreen{decoded: d}
}

func (s *AppleMDMMultiPayloadGuardScreen) Title() string {
	return "Multi-payload profile: " + safe(s.decoded.PolicyName)
}

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMMultiPayloadGuardScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *AppleMDMMultiPayloadGuardScreen) Init() tea.Cmd { return nil }

// Bindings: read and leave. Nothing here can write.
func (s *AppleMDMMultiPayloadGuardScreen) Bindings() []binding.Binding {
	return []binding.Binding{
		adv(groupNav, 90, "esc", "back", []string{"esc"}, popCmd, nil),
		hid(popCmd, nil, "enter"),
		adv(groupAct, 40, "y", "copy id", []string{"y"}, func() tea.Cmd { return copyCLI(s.decoded.PolicyID) }, func() bool { return s.decoded.PolicyID != "" }),
	}
}

func (s *AppleMDMMultiPayloadGuardScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

func (s *AppleMDMMultiPayloadGuardScreen) View() string {
	w := s.width
	if w <= 0 {
		w = 80
	}
	var lines []string
	para := func(st func(string) string, text string) {
		for _, l := range wrapCells(text, w) {
			lines = append(lines, st(l))
		}
	}
	plain := func(s string) string { return s }
	para(func(s string) string { return style.Error.Render(s) }, "Multi-payload profile "+style.Glyphs().Dash+" editing not yet supported.")
	lines = append(lines, "")
	para(plain, "This policy bundles multiple Apple payloads in one mobileconfig. The TUI's v1 edit flow only handles single-payload profiles.")
	lines = append(lines, "")
	para(plain, "Policy ID:   "+safe(s.decoded.PolicyID))
	para(plain, "Policy name: "+safe(s.decoded.PolicyName))
	lines = append(lines, "")
	para(plain, "To edit it, use the JumpCloud Admin Portal (Policy Management, select the policy, edit the mobileconfig), or regenerate the full bundle with ProfileCreator and re-upload it there.")
	para(plain, "Multi-payload edit support is tracked as a follow-up.")
	return renderWindowed(lines, 0, s.height, 0)
}
