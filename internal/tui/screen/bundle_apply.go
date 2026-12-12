package screen

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/resolve"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// bundleApplyStage tracks the apply flow's state machine.
type bundleApplyStage int

const (
	bundleApplyStageGroup    bundleApplyStage = iota // optional device-group input
	bundleApplyStagePlanning                         // BuildApplyPlan running (read-only)
	bundleApplyStagePlan                             // plan shown, awaiting y/esc
	bundleApplyStageApplying                         // Execute running
	bundleApplyStageDone                             // result or failure shown
)

// BundleApplyScreen drives apply as staged flow: optional device
// group → plan preview (BuildApplyPlan, read-only — validation,
// template resolution, conflict pre-flight all happen here) → explicit
// y confirm → Execute → result. Reuses the exact orchestration the
// CLI and MCP run; nothing is re-implemented.
type BundleApplyScreen struct {
	session       *session.Session
	action        session.Action
	reviewed      string // plan digest shown to the user
	authorization *session.Authorization
	bundle        *bundle.Bundle
	stage         bundleApplyStage

	groupInput textinput.Model
	spinner    spinner.Model

	plan   *bundle.ApplyPlan
	result *bundle.ApplyResult
	err    string

	// pg scrolls the plan/result body by measured height.
	pg t53Pager

	width, height int
}

// bundlePlanMsg carries BuildApplyPlan's outcome.
type bundlePlanMsg struct {
	plan *bundle.ApplyPlan
	err  error
}

// bundleApplyDoneMsg carries Execute's outcome. result may be non-nil
// even on error (partial failure: everything already created).
type bundleApplyDoneMsg struct {
	result *bundle.ApplyResult
	err    error
}

func NewBundleApplyScreen(b *bundle.Bundle) *BundleApplyScreen {
	ti := textinput.New()
	ti.Placeholder = "Device group name or ID (empty = create policies + group only)"
	ti.CharLimit = 128
	ti.Focus()

	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner

	s := &BundleApplyScreen{bundle: b, groupInput: ti, spinner: sp}
	s.pg.src = s.bodyLines
	return s
}

// doneBodyLines is the windowable body of the success stage — the
// created-resources list plus the optional device-group-bound note.
// Both the scroll clamp and the View use it so the clamp bound can
// never drift from the rendered length (Cursor Bugbot, PR #91).
func (s *BundleApplyScreen) doneBodyLines() []string {
	if s.result == nil {
		return nil
	}
	lines := make([]string, 0, len(s.result.Created)+2)
	for _, c := range s.result.Created {
		lines = append(lines, fmt.Sprintf("  %-13s %s  %s", safe(c.Kind), safe(c.Name), safe(c.ID)))
	}
	if s.result.Bound {
		lines = append(lines, "", "  Device group bound to the policy group.")
	}
	return lines
}

func (s *BundleApplyScreen) Title() string { return "Apply bundle: " + s.bundle.Name }

func (s *BundleApplyScreen) TextInputActive() bool { return s.stage == bundleApplyStageGroup }

// Confirming: at the plan stage the next key is the apply decision.
func (s *BundleApplyScreen) Confirming() bool { return s.stage == bundleApplyStagePlan }

// Busy is work in flight. The plan build only reads, so it is also SafeToLeave;
// the apply is a write and blocks leaving until it lands.
func (s *BundleApplyScreen) Busy() bool {
	return s.stage == bundleApplyStagePlanning || s.stage == bundleApplyStageApplying
}
func (s *BundleApplyScreen) SafeToLeave() bool { return s.stage == bundleApplyStagePlanning }

// Dirty: a typed device group would be lost.
func (s *BundleApplyScreen) Dirty() bool {
	return s.stage == bundleApplyStageGroup && strings.TrimSpace(s.groupInput.Value()) != ""
}

func (s *BundleApplyScreen) Init() tea.Cmd { return textinput.Blink }

// planCmd resolves the (optional) device group and builds the apply
// plan — all read-only tenant calls.
func (s *BundleApplyScreen) planCmd(group string) tea.Cmd {
	b := s.bundle
	newV2 := newV2ClientForBundles // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return bundlePlanMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		cat, err := apple_mdm.Default()
		if err != nil {
			return bundlePlanMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		opts := bundle.ApplyOptions{}
		if group != "" {
			id, err := resolve.NewV2Resolver(client).Resolve(ctx, group, resolve.DeviceGroupConfig)
			if err != nil {
				return bundlePlanMsg{err: fmt.Errorf("resolving device group %q: %w", group, err)}
			}
			opts.DeviceGroupID, opts.DeviceGroupName = id, group
		}
		p, err := bundle.BuildApplyPlan(ctx, client, b, cat, opts)
		if err != nil {
			return bundlePlanMsg{err: err}
		}
		return bundlePlanMsg{plan: p}
	}
}

func (s *BundleApplyScreen) SetSession(v *session.Session) { s.session = v; s.authorization = nil }

// planAction binds the authorization to the plan's exact canonical bytes
// (every policy body, group and target), not to a summary of it.
func planAction(b *bundle.Bundle, p *bundle.ApplyPlan) (session.Action, string, error) {
	raw, digest, err := p.Canonical()
	if err != nil {
		return session.Action{}, "", err
	}
	a := session.NewAction([]string{"jc", "bundle", "apply"}, []string{b.Name}, raw)
	// Apple policy bodies carry the whole mobileconfig as one base64 string
	// (Wi-Fi passwords, certificates), which a key-based redactor cannot see
	// into. The preview is therefore built from the step summaries only and
	// never from the bodies; the digest still binds authorization to them.
	var pv strings.Builder
	for _, st := range p.Steps {
		fmt.Fprintf(&pv, "%s %s - %s\n", st.Kind, st.Name, st.Detail)
	}
	fmt.Fprintf(&pv, "Policy bodies are not shown (SHA-256 %s)", digest)
	a.Preview = pv.String()
	return a, digest, nil
}

// executeCmd consumes the single-use authorization against the plan as it
// is now, then runs it pinned to the digest that was reviewed; a plan that
// changed in between is refused by Consume or by ExecuteReviewed.
func (s *BundleApplyScreen) executeCmd() tea.Cmd {
	authorization, currentSession := s.authorization, s.session
	plan, b, reviewed := s.plan, s.bundle, s.reviewed
	s.authorization = nil
	newV2 := newV2ClientForBundles // this session's gated factory, fixed now
	return func() tea.Msg {
		action, _, err := planAction(b, plan)
		if err != nil {
			return bundleApplyDoneMsg{err: err}
		}
		if err := authorization.Consume(currentSession, action); err != nil {
			return bundleApplyDoneMsg{err: err}
		}
		client, err := newV2()
		if err != nil {
			return bundleApplyDoneMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := plan.ExecuteReviewed(ctx, client, reviewed)
		return bundleApplyDoneMsg{result: res, err: err}
	}
}

func (s *BundleApplyScreen) startPlan() tea.Cmd {
	s.stage = bundleApplyStagePlanning
	return tea.Batch(style.SpinTick(s.spinner), s.planCmd(strings.TrimSpace(s.groupInput.Value())))
}

// apply is the explicit confirm at the plan stage. It is bound to lowercase y only.
func (s *BundleApplyScreen) apply() tea.Cmd {
	var err error
	s.authorization, err = s.session.Authorize(s.action)
	if err != nil {
		s.stage = bundleApplyStageDone
		s.err = fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err)
		return nil
	}
	s.stage = bundleApplyStageApplying
	return tea.Batch(style.SpinTick(s.spinner), s.executeCmd())
}

func (s *BundleApplyScreen) Bindings() []binding.Binding {
	back := func() tea.Cmd { return popCmd() }
	switch s.stage {
	case bundleApplyStageGroup:
		return []binding.Binding{
			adv(groupAct, 100, "enter", "preview plan", []string{"enter"}, s.startPlan, nil),
			adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil),
		}
	case bundleApplyStagePlanning:
		return []binding.Binding{adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil)}
	case bundleApplyStagePlan:
		bs := []binding.Binding{
			adv(groupAct, 100, "y", "apply", []string{"y"}, s.apply, nil),
			adv(groupNav, 50, "esc", "cancel", []string{"esc"}, back, nil),
			hid(back, nil, "n"),
		}
		return append(bs, s.pg.bindings()...)
	case bundleApplyStageApplying:
		return []binding.Binding{hid(teach("Applying: wait for it to finish (nothing is rolled back)"), nil, "esc")}
	}
	return append([]binding.Binding{
		adv(groupNav, 70, "enter", "back", []string{"enter"}, back, nil),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, back, nil),
	}, s.pg.bindings()...)
}

func (s *BundleApplyScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.pg.resize(m.Width, m.Height)
		return s, nil

	case spinner.TickMsg:
		if s.stage == bundleApplyStagePlanning || s.stage == bundleApplyStageApplying {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			return s, cmd
		}
		return s, nil

	case bundlePlanMsg:
		if s.stage != bundleApplyStagePlanning {
			return s, nil // left or cancelled meanwhile: a late plan changes nothing
		}
		if m.err != nil {
			s.stage = bundleApplyStageDone
			s.err = m.err.Error()
			return s, nil
		}
		s.plan = m.plan
		action, digest, err := planAction(s.bundle, s.plan)
		if err == nil {
			err = s.session.Check(action)
		}
		if err != nil {
			s.stage = bundleApplyStageDone
			s.err = fmt.Sprintf("Profile %q blocked write: %v", workflowProfile(s.session), err)
			return s, nil
		}
		s.action, s.reviewed = action, digest
		s.pg.off = 0
		s.stage = bundleApplyStagePlan
		return s, nil

	case bundleApplyDoneMsg:
		s.stage = bundleApplyStageDone
		s.result = m.result
		s.pg.off = 0
		if m.err != nil {
			s.err = m.err.Error()
		}
		return s, nil

	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.stage == bundleApplyStageGroup {
			var cmd tea.Cmd
			s.groupInput, cmd = s.groupInput.Update(m)
			return s, cmd
		}
	}
	return s, nil
}

// bodyLines is the windowed body of the plan and done stages.
func (s *BundleApplyScreen) bodyLines() []string {
	switch s.stage {
	case bundleApplyStagePlan:
		lines := []string{style.SectionHeader.Render(fmt.Sprintf("Plan: %d steps - nothing created yet", len(s.plan.Steps))), ""}
		for _, st := range s.plan.Steps {
			lines = append(lines, fmt.Sprintf("  %-13s %s - %s", safe(st.Kind), safe(st.Name), safe(st.Detail)))
		}
		return lines
	case bundleApplyStageDone:
		var lines []string
		if s.err != "" {
			lines = append(lines, style.Error.Render("Apply failed:"))
			// The error carries the exact cleanup commands, one per line.
			lines = append(lines, t53Lines("  ", s.err)...)
			if s.result != nil && len(s.result.Created) > 0 {
				lines = append(lines, "", style.Error.Render(fmt.Sprintf("Created before the failure (NOT rolled back): %d", len(s.result.Created))))
				lines = append(lines, s.doneBodyLines()...)
			}
			return lines
		}
		n := 0
		if s.result != nil {
			n = len(s.result.Created)
		}
		lines = append(lines, style.Success.Render(fmt.Sprintf("Applied %s v%s: %d objects created", safe(s.bundle.Name), safe(s.bundle.Version), n)), "")
		return append(lines, s.doneBodyLines()...)
	}
	return nil
}

func (s *BundleApplyScreen) View() string {
	switch s.stage {
	case bundleApplyStageGroup:
		return strings.Join([]string{
			style.Subtitle.Render(fmt.Sprintf("Apply %s v%s (%d policy units)", safe(s.bundle.Name), safe(s.bundle.Version), len(s.bundle.Policies))),
			"",
			"  Bind to a device group (optional):",
			"  " + s.groupInput.View(),
		}, "\n")
	case bundleApplyStagePlanning:
		return s.spinner.View() + " Building apply plan (validating, resolving templates, checking for name conflicts)..."
	case bundleApplyStageApplying:
		return s.spinner.View() + " Applying (create-only; a failure stops and reports, nothing is rolled back)..."
	}
	return s.pg.view()
}
