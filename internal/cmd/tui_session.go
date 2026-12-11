package cmd

import (
	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/config"
	tuifetch "github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"sync/atomic"
)

// lastTUISession is the session most recently built by newTUISession. It lets
// newTUIRecipeDispatcher() default to it until cmd/tui.go passes the session
// explicitly (that file is outside this task's ownership).
var lastTUISession atomic.Pointer[session.Session]

// The client constructors every TUI session is built from. Tests replace them
// so no switch test reaches the network.
var (
	tuiV1Factory       = api.NewV1Client
	tuiV2Factory       = api.NewV2Client
	tuiInsightsFactory = api.NewInsightsClient
)

func tuiCommandClass(path string) (string, bool) { c, ok := commandClass[path]; return c, ok }

// tuiSessionOption adjusts the snapshot newTUISession takes.
type tuiSessionOption func(*session.Options)

// withWritesBlocked makes the session read-only for the given reason.
func withWritesBlocked(reason string) tuiSessionOption {
	return func(o *session.Options) {
		if reason != "" {
			o.WritesBlocked = reason
			if o.Role == "" {
				o.Role = config.ProfileRoleReadOnly
			}
		}
	}
}

// newTUISession snapshots the effective identity. Its fetcher builds clients
// through the session's gate, so a profile switch can cancel and join them.
func newTUISession(opts ...tuiSessionOption) *session.Session {
	profile := config.ActiveProfile()
	hosts := api.CurrentHosts()
	gate := session.NewGate()
	// Key the session cache by effective identity so tenants never share entries.
	fetcher := tuifetch.NewFetcherFor(tuifetch.Identity{Profile: profile, Org: config.OrgID(), Region: hosts.Region, V1Host: hosts.V1, V2Host: hosts.V2, InsightsHost: hosts.Insights})
	fetcher.NewV1Client, fetcher.NewV2Client, fetcher.NewInsights = gate.V1(tuiV1Factory), gate.V2(tuiV2Factory), gate.Insights(tuiInsightsFactory)
	o := session.Options{Profile: profile, OrgID: config.OrgID(), Role: config.ProfileRole(profile), Hosts: hosts, Fetcher: fetcher, Epoch: session.NextEpoch(), Lookup: tuiCommandClass, Gate: gate}
	for _, opt := range opts {
		opt(&o)
	}
	s := session.New(o)
	lastTUISession.Store(s)
	return s
}
