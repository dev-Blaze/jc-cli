package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/safetext"
	"github.com/TheJumpCloud/jc-cli/internal/tui/screen"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

func newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Launch the interactive TUI browser",
		Long:  "Launch an interactive terminal UI for browsing JumpCloud resources. Press F1 for contextual help.",
		RunE: func(cmd *cobra.Command, args []string) error {
			configureTUIAppearance()
			// Resolve terminal capabilities before Bubble Tea starts reading stdin.
			_ = lipgloss.ColorProfile()
			_ = lipgloss.HasDarkBackground()
			return runTUILoop(runTUIProgram)
		},
	}
}

// runTUIProgram runs one Bubble Tea program for app until it quits.
func runTUIProgram(app *tui.App) error {
	p := tea.NewProgram(app, tuiProgramOptions()...)
	// Register the program so the recipe-run goroutine can post completion
	// messages back onto the update loop.
	screen.RegisterTeaProgram(p)
	_, err := p.Run()
	return err
}

// tuiSwitchTimeout bounds how long a profile switch waits for the old
// session's requests to stop.
var tuiSwitchTimeout = 3 * time.Second

// Seams for the switch checks, replaced in tests so none reaches the keychain
// or the network.
var (
	tuiResolveAuth = api.ResolveActiveAuth
	tuiOrgProbe    = probeVisibleOrgs // the ids of the organizations the active credential sees
	// tuiRecipeActive reports a recipe whose write lease is still held. The lease
	// outlives the run screen, so the shell cannot see it on the stack.
	tuiRecipeActive = screen.RecipeRunActive
)

// tuiLaunchPins is why this launch cannot change profile: settings that fix the
// identity whatever the active profile is. They are read once, before the first
// NewRootCmd (which rebinds the flags they come from).
func tuiLaunchPins() []string {
	pins := config.TUIProfilePins()
	if over := api.CurrentHosts().Overridden; len(over) > 0 {
		pins = append(pins, "host overrides are set ("+strings.Join(over, ", ")+")")
	}
	return pins
}

// freezeTUIFlagSettings keeps --region and --api-key in effect for the whole
// run. Every NewRootCmd (installTUIActions builds one per session) rebinds the
// flags in viper, and a rebound flag that was not passed reads as empty, so the
// values would silently fall back to config or default after the first build.
// viper.Set outranks the flag binding and is in-process only.
func freezeTUIFlagSettings() {
	for _, k := range []string{"region", "api_key"} {
		if v := viper.GetString(k); v != "" {
			viper.Set(k, v)
		}
	}
}

// runTUILoop runs sessions until the user quits. A profile switch ends one
// session and starts the next from scratch: fresh session, caches, registry,
// palette, recents and recipe runner. Nothing of the old session is reused, and
// no viper key is written while a program is running: the switch happens
// between programs, after the old session's work has been stopped.
//
// Every session, the first one and the one a failed switch falls back to
// included, starts only after verifyTUIOrg has attributed the credential to the
// organization the profile names; writes stay blocked until it has.
func runTUILoop(run func(*tui.App) error) error {
	pins := tuiLaunchPins()
	freezeTUIFlagSettings()
	var undo func()    // puts back the profile the TUI was launched with
	var last *tuiBuild // its screen hooks are put back only when the TUI exits
	defer func() {
		if last != nil {
			last.restore()
		}
		if undo != nil {
			undo()
		}
	}()
	notice := ""
	for {
		blocked := verifyTUIOrg()
		switch {
		case blocked == "":
		case notice == "":
			notice = "Read-only: " + safetext.Text(blocked)
		default:
			notice += " (read-only: " + safetext.Text(blocked) + ")"
		}
		b := buildTUIApp(pins, notice, blocked)
		last = b
		err := run(b.app)
		b.close()
		target, switching := b.app.SwitchRequest()
		if err != nil || !switching {
			return err
		}
		restore, err := config.SwitchTUIProfile(target)
		if err != nil {
			notice = "Profile not switched: " + safetext.Text(err.Error())
			continue
		}
		if err := verifyTUICredential(); err != nil {
			restore()
			notice = fmt.Sprintf("Profile %s not switched: %s", safetext.Text(target), safetext.Text(err.Error()))
			continue
		}
		if undo == nil {
			undo = restore
		}
		notice = "Switched to profile " + safetext.Text(target)
	}
}

// tuiBuild is one session's assembled shell.
type tuiBuild struct {
	app     *tui.App
	session *session.Session
	restore func() // screen-package hooks back to their startup values; the loop calls it once, at exit
}

// close ends the session: no more of its requests start, and the program-send
// hook no longer reaches the finished program. The gate stays paused and the
// screen factories stay the paused gate's wrappers until the next session
// replaces them: putting the startup factories back here would let a late
// command of this session build a client under the next profile.
func (b *tuiBuild) close() {
	if g := b.session.Gate(); g != nil {
		_ = g.Pause(tuiSwitchTimeout)
	}
	screen.RegisterTeaProgram(discardProgram{})
}

type discardProgram struct{}

func (discardProgram) Send(tea.Msg) {}

// buildTUIApp assembles a fresh session and App for the current configuration.
func buildTUIApp(pins []string, notice, writesBlocked string) *tuiBuild {
	sess := newTUISession(withWritesBlocked(writesBlocked))
	// Supported writes for the detail screens; without this no action is offered.
	installTUIActions(sess)
	// ... and the detail screen's A chooser reads them through this hook.
	screen.DetailActions = screen.ActionsProvider
	restore := screen.GateClients(sess.Gate())
	entries := tui.BuildRegistry()
	home := screen.NewHomeScreen(entries)
	app := tui.NewApp(home, sess)

	app.SetSwitchHooks(tuiSwitchGuard(pins), func(profile string) error { return quiesceTUISession(sess, profile) })
	switchAction, hasSwitch := screen.InstallProfileSwitch(app, func() screen.ProfileSwitchView { return tuiSwitchView(app, sess) })
	var actions []screen.PaletteAction
	if hasSwitch {
		actions = append(actions, switchAction)
	}
	// :/ctrl+k palette overlay and session-scoped recents of every navigation.
	screen.InstallPalette(app, entries, sess, nil, actions...)
	app.InstallGlobal(binding.Binding{Key: tui.ContractKeyMap.Dashboard, Group: "Global", Priority: 12, Enabled: app.BrowseMode, Handler: func() tea.Cmd {
		return func() tea.Msg { return tui.PushScreenMsg{Screen: screen.NewDashboardScreen()} }
	}})

	// Wire the recipe dispatcher so the Recipes screen can execute steps. Each
	// step is a child process pinned to this session, never a viper change.
	screen.RecipeDispatcher = newTUIRecipeDispatcher(sess)

	installTUITerminal(app)
	if notice != "" {
		app.FlashOnStart(notice)
	}
	return &tuiBuild{app: app, session: sess, restore: restore}
}

// tuiSwitchGuard is why a switch cannot happen now beyond the shell's own
// checks: a pinned identity, or a recipe whose write lease is still held (it
// outlives its screen, so the shell cannot see it on the stack).
func tuiSwitchGuard(pins []string) func() string {
	return func() string {
		if len(pins) > 0 {
			return strings.Join(pins, "; ") + ". Relaunch without it to switch profiles"
		}
		if name, ok := tuiRecipeActive(); ok {
			return fmt.Sprintf("recipe %q is still running; wait for it to finish", safetext.Text(name))
		}
		return ""
	}
}

func tuiSwitchView(app *tui.App, sess *session.Session) screen.ProfileSwitchView {
	v := screen.ProfileSwitchView{Region: sess.Hosts().Region + " (" + sess.Hosts().Source + "); the same for every profile", Blocked: app.SwitchBlocked}
	for _, p := range config.TUIProfiles() {
		v.Options = append(v.Options, screen.ProfileOption{Name: p.Name, OrgID: p.OrgID, Role: p.Role, Auth: p.AuthMethod, HasCredential: p.HasCredential, Current: p.Name == sess.Profile()})
	}
	return v
}

// quiesceTUISession runs at commit: it validates the target and then stops and
// joins the session's tracked work. If that cannot be done the gate reopens and
// the switch is refused, so the old identity keeps working.
func quiesceTUISession(sess *session.Session, profile string) error {
	info, ok := config.TUIProfile(profile)
	switch {
	case !ok:
		return fmt.Errorf("profile %q does not exist", safetext.Text(profile))
	case !info.HasCredential:
		return fmt.Errorf("profile %q has no credential configured", safetext.Text(profile))
	}
	g := sess.Gate()
	if g == nil {
		return nil
	}
	if err := g.Pause(tuiSwitchTimeout); err != nil {
		g.Resume()
		return fmt.Errorf("running requests did not stop (%v); try again", err)
	}
	return nil
}

// verifyTUICredential checks the already-selected profile before a session
// starts on it: it must have a usable credential.
func verifyTUICredential() error {
	r := tuiResolveAuth(api.Hint{})
	if r.Source == "(unset)" || strings.Contains(r.Source, "unavailable") || strings.Contains(r.Source, "no client credentials") {
		return fmt.Errorf("no usable credential (%s)", r.Source)
	}
	return nil
}

// verifyTUIOrg is the one org-attribution check, run for the active profile
// before every session. Ordinary requests carry no org header, so the
// organization a write lands in is the one the credential belongs to. It
// returns "" only when the credential sees exactly one organization and, if the
// profile names an org_id, that is the one. Anything else, a failed lookup
// included, is a reason to block every tenant write. Neither a role nor a
// configured org_id is taken as proof, so none of them skips the lookup.
func verifyTUIOrg() string {
	ids, err := tuiOrgProbe()
	want := config.OrgID()
	switch {
	case err != nil:
		return "the organization could not be verified: " + safetext.Text(err.Error())
	case len(ids) == 0:
		return "the credential sees no organization, so it cannot be verified"
	case len(ids) > 1:
		return fmt.Sprintf("the credential sees %d organizations and requests name none of them", len(ids))
	case ids[0] == "":
		return "the organization could not be verified: it has no id"
	case want != "" && ids[0] != want:
		return fmt.Sprintf("the profile's org_id %s is not the credential's organization %s", safetext.Text(want), safetext.Text(ids[0]))
	}
	return ""
}

// probeVisibleOrgs lists the ids of the organizations the active credential can see.
func probeVisibleOrgs() ([]string, error) {
	c, err := tuiV1Factory()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	data, err := c.Get(ctx, "/organizations")
	if err != nil {
		return nil, err
	}
	return parseOrgIDs(data)
}

func parseOrgIDs(data []byte) ([]string, error) {
	var w struct {
		Results    []api.Organization `json:"results"`
		TotalCount json.RawMessage    `json:"totalCount"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("unrecognized /organizations response")
	}
	// A single row on a partial page does not establish a single tenant.
	if w.TotalCount != nil {
		var count *int
		if json.Unmarshal(w.TotalCount, &count) != nil || count == nil || w.Results == nil || *count != len(w.Results) {
			return nil, fmt.Errorf("invalid or incomplete /organizations response")
		}
	}
	if w.Results != nil {
		ids := make([]string, len(w.Results))
		for i, o := range w.Results {
			ids[i] = o.ID
		}
		return ids, nil
	}
	var one api.Organization
	if json.Unmarshal(data, &one) == nil && one.ID != "" {
		return []string{one.ID}, nil
	}
	return nil, fmt.Errorf("unrecognized /organizations response")
}
