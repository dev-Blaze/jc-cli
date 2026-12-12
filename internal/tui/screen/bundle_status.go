package screen

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/bundle"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// BundleStatusScreen is the drift dashboard: bundle.Status rendered
// per-unit with value-level diffs — the screen the KLA-468 plan
// deferred TUI work for.
type BundleStatusScreen struct {
	bundle  *bundle.Bundle
	spinner spinner.Model

	loading bool
	report  *bundle.StatusReport
	err     string
	pg      t53Pager

	width, height int
}

// bundleStatusMsg carries the drift report back from the fetch.
type bundleStatusMsg struct {
	report *bundle.StatusReport
	err    error
}

func NewBundleStatusScreen(b *bundle.Bundle) *BundleStatusScreen {
	sp := spinner.New()
	sp.Spinner = style.PlainSpinner(style.Glyphs().Spinner)
	sp.Style = style.Spinner
	s := &BundleStatusScreen{bundle: b, spinner: sp, loading: true}
	s.pg.src = s.bodyLines
	return s
}

func (s *BundleStatusScreen) Title() string { return "Drift: " + safe(s.bundle.Name) }

// Busy is a read in flight; SafeToLeave lets the user leave it (the late result is dropped).
func (s *BundleStatusScreen) Busy() bool        { return s.loading }
func (s *BundleStatusScreen) SafeToLeave() bool { return true }

func (s *BundleStatusScreen) Init() tea.Cmd {
	return tea.Batch(style.SpinTick(s.spinner), s.statusCmd())
}

func (s *BundleStatusScreen) statusCmd() tea.Cmd {
	b := s.bundle
	newV2 := newV2ClientForBundles // this session's gated factory, fixed now
	return func() tea.Msg {
		client, err := newV2()
		if err != nil {
			return bundleStatusMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		cat, err := apple_mdm.Default()
		if err != nil {
			return bundleStatusMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		report, err := bundle.Status(ctx, client, b, cat)
		return bundleStatusMsg{report: report, err: err}
	}
}

func (s *BundleStatusScreen) refresh() tea.Cmd {
	s.loading, s.err, s.report, s.pg.off = true, "", nil, 0
	return tea.Batch(style.SpinTick(s.spinner), s.statusCmd())
}

func (s *BundleStatusScreen) Bindings() []binding.Binding {
	bs := []binding.Binding{adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil)}
	if !s.loading {
		retry := "refresh"
		if s.err != "" {
			retry = "retry"
		}
		bs = append(bs, adv(groupAct, 80, "r", retry, []string{"r"}, s.refresh, nil))
	}
	return append(bs, s.pg.bindings()...)
}

func (s *BundleStatusScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		s.pg.resize(m.Width, m.Height)
		return s, nil
	case spinner.TickMsg:
		if s.loading {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)
			return s, cmd
		}
		return s, nil
	case bundleStatusMsg:
		s.loading = false
		s.report = m.report
		if m.err != nil {
			s.err = m.err.Error()
		}
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

// bodyLines is the whole report, verdict first so it is never scrolled away
// from the view's top.
func (s *BundleStatusScreen) bodyLines() []string {
	switch {
	case s.loading:
		return []string{s.spinner.View() + " Comparing tenant state against the bundle definition..."}
	case s.err != "":
		return append([]string{style.Error.Render("Error:")}, t53Lines("  ", s.err)...)
	case s.report == nil:
		return nil
	}
	r := s.report
	matched := "provenance marker"
	if !r.MatchedByMarker {
		matched = "group name (marker missing)"
	}
	verdict := style.Error.Render("Drift detected.")
	if r.InSync {
		verdict = style.Success.Render(fmt.Sprintf("In sync (%d units).", len(r.Units)))
	}
	lines := []string{
		style.Subtitle.Render(fmt.Sprintf("Policy group %q (matched by %s)", safe(r.PolicyGroupName), matched)),
		verdict, "",
	}
	for _, u := range r.Units {
		label := fmt.Sprintf("%-9s", safe(string(u.State)))
		switch u.State {
		case bundle.StateInSync:
			label = style.Success.Render(label)
		case bundle.StateDrifted, bundle.StateMissing:
			label = style.Error.Render(label)
		}
		lines = append(lines, fmt.Sprintf("  %s %s", label, safe(u.PolicyName)))
		for _, d := range u.Diffs {
			lines = append(lines, "            -> "+safe(d))
		}
	}
	for _, o := range r.Orphans {
		lines = append(lines, fmt.Sprintf("  %s %s (in the policy group but not in the bundle)",
			style.Error.Render(fmt.Sprintf("%-9s", "orphan")), safe(o)))
	}
	return lines
}

func (s *BundleStatusScreen) View() string { return s.pg.view() }
