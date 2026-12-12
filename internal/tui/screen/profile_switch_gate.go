package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/ask"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

type (
	v1Factory = func() (*api.V1Client, error)
	v2Factory = func() (*api.V2Client, error)
)

// The screens' own client factories, as they were at startup. They read
// process-global configuration, so a profile switch has to be able to stop them.
var (
	v1Slots = []struct {
		p    *v1Factory
		orig v1Factory
	}{
		{&newV1ClientForMFAOverview, newV1ClientForMFAOverview},
		{&newV1ClientForPasswordPolicy, newV1ClientForPasswordPolicy},
	}
	v2Slots = []struct {
		p    *v2Factory
		orig v2Factory
	}{
		{&newV2ClientForAuthoring, newV2ClientForAuthoring},
		{&newV2ClientForMDMPolicies, newV2ClientForMDMPolicies},
		{&newV2ClientForBundles, newV2ClientForBundles},
		{&newV2ClientForDeviceSettings, newV2ClientForDeviceSettings},
		{&newV2ClientForDirectories, newV2ClientForDirectories},
		{&newV2ClientForPasswordPolicy, newV2ClientForPasswordPolicy},
		{&newV2ClientForPatchPolicies, newV2ClientForPatchPolicies},
		{&newV2ClientForWindowsMDM, newV2ClientForWindowsMDM},
		{&newV2ClientForWorkflowAuthoring, newV2ClientForWorkflowAuthoring},
	}
	askOrig = newAskClientFunc
)

// GateClients routes every client factory in this package through g: building a
// client, and each request it sends, is tracked work that g can cancel and join.
// It always wraps the startup factories, never an earlier wrapper, so calling it
// once per session does not nest. The returned func restores the originals; call
// it only when the TUI exits, not between sessions, or a late command of the old
// session would read the ungated factory. A command must capture the factory it
// uses when it is created (see the screens' loadCmd), never read the variable
// when it runs: by then the variable is the next session's. Call GateClients
// before the program runs; it writes package variables.
func GateClients(g *session.Gate) (restore func()) {
	for _, s := range v1Slots {
		*s.p = g.V1(s.orig)
	}
	for _, s := range v2Slots {
		*s.p = g.V2(s.orig)
	}
	newAskClientFunc = func() (c ask.Client, err error) {
		if err = g.Do(func() (e error) { c, e = askOrig(); return }); err != nil {
			return nil, err
		}
		return c, nil
	}
	return func() {
		for _, s := range v1Slots {
			*s.p = s.orig
		}
		for _, s := range v2Slots {
			*s.p = s.orig
		}
		newAskClientFunc = askOrig
	}
}
