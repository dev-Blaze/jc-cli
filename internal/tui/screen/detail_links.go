package screen

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/graph"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/actions"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// Links: lazy per-target counts, the traversal cache, adding a link (a), and
// invalidating both ends of a link that was added or removed.

// assocFetchCap bounds how many association traversals one detail screen has
// in flight: the active tab's and a few counts behind it.
const assocFetchCap = 3

// linkEpochs say when a link touching an object last changed. A detail screen
// that was covered while its object's links changed compares its own snapshot
// when it is revealed again, so the other end of a bind never shows old links.
var linkEpochs = struct {
	sync.Mutex
	n  int64
	by map[string]int64
}{by: map[string]int64{}}

func bumpLinkEpoch(ids ...string) {
	linkEpochs.Lock()
	defer linkEpochs.Unlock()
	for _, id := range ids {
		if id != "" {
			linkEpochs.n++
			linkEpochs.by[id] = linkEpochs.n
		}
	}
}

func linkEpoch(id string) int64 {
	linkEpochs.Lock()
	defer linkEpochs.Unlock()
	return linkEpochs.by[id]
}

// invalidateLink drops what a confirmed bind or unbind made stale at both ends:
// the shared cache (every association traversal, plus both objects' pages) and,
// through the epoch, the links other screens already hold for either object.
func (d *DetailScreen) invalidateLink(l linkRef) {
	if c := d.fetcher.Cache; c != nil {
		c.InvalidateResource(d.entry.Key)
		if k := tui.RegistryKeyForGraphType(l.target); k != "" {
			c.InvalidateResource(k)
		}
	}
	bumpLinkEpoch(d.id, l.id)
	d.assocEpoch = linkEpoch(d.id)
}

// resetAssoc forgets every traversal this screen holds; late replies are ignored.
func (d *DetailScreen) resetAssoc() {
	d.assocData = make(map[string][]json.RawMessage)
	d.assocGens, d.assocInflight, d.assocFail = map[string]int64{}, map[string]bool{}, map[string]bool{}
	d.assocGen = fetch.NextGeneration()
	d.assocLoading, d.assocErr, d.assocErrV = false, "", nil
	d.assocTable.Rows = nil
}

// syncLinks is run when the screen is revealed: links changed elsewhere while it
// was covered are read again.
func (d *DetailScreen) syncLinks() tea.Cmd {
	if linkEpoch(d.id) == d.assocEpoch {
		return nil
	}
	d.resetAssoc()
	d.assocEpoch = linkEpoch(d.id)
	if d.activeTab != 1 || len(d.assocTargets) == 0 {
		return nil
	}
	return tea.Batch(d.fetchAssocIfNeeded(), d.prefetchAssoc())
}

// traversal reads the links of one target type for this object through the
// session's page cache, so the tab, the counts and a later visit share one read.
func (d *DetailScreen) traversal(target string, gen int64, refresh bool) tea.Cmd {
	graphEP := tui.GraphEndpoint(d.entry.GraphSourceType)
	if graphEP == "" {
		return nil
	}
	var inner tea.Cmd
	switch {
	case tui.MembershipTarget(d.entry.GraphSourceType) == target:
		// Group members use dedicated membership endpoints, not graph associations.
		inner = d.fetcher.FetchMembership(d.entry.Key, tui.MembershipEndpoint(d.entry.GraphSourceType), d.id, target, gen)
	case tui.MemberOfTarget(d.entry.GraphSourceType) == target:
		// /memberof finds the parent groups; the V2 graph API has no such target types.
		inner = d.fetcher.FetchMemberOf(d.entry.Key, graphEP, d.id, target, gen)
	default:
		inner = d.fetcher.FetchAssociations(d.entry.Key, graphEP, d.id, target, gen)
	}
	key := fetch.PageKey{Kind: "association", Resource: d.entry.Key, Query: d.id + "|" + target}
	// shortcut: the read itself is not cancelled on leave (its own 15s bound applies); replies are dropped by generation.
	cached, run, _ := d.fetcher.PageRequest(context.Background(), key, gen, fetch.DetailTTL, 20*time.Second, refresh,
		func(context.Context) (fetch.PageResult, error) {
			m, _ := inner().(fetch.AssociationsResultMsg)
			if m.Err != nil {
				return fetch.PageResult{}, m.Err
			}
			return fetch.PageResult{Rows: m.Data, Complete: true}, nil
		})
	key0 := d.entry.Key
	return func() tea.Msg {
		if run == nil && cached != nil {
			return fetch.AssociationsResultMsg{ResourceKey: key0, TargetType: target, Data: cached.Rows, Generation: gen}
		}
		r, err := run()
		return fetch.AssociationsResultMsg{ResourceKey: key0, TargetType: target, Data: r.Rows, Generation: gen, Err: err}
	}
}

// startTraversal begins one traversal under its own generation. A newer start
// for the same target makes the older reply stale.
func (d *DetailScreen) startTraversal(target string, gen int64, refresh bool) tea.Cmd {
	cmd := d.traversal(target, gen, refresh)
	if cmd == nil {
		return nil
	}
	d.assocGens[target] = gen
	d.assocInflight[target] = true
	delete(d.assocFail, target)
	d.assocEpoch = linkEpoch(d.id)
	return cmd
}

// prefetchAssoc starts the traversals that count the other target types, a few
// at a time; each reply starts the next, so the tab never floods the API.
func (d *DetailScreen) prefetchAssoc() tea.Cmd { return tea.Batch(d.prefetchCmds()...) }

// prefetchCmds is prefetchAssoc as a list, so callers can batch it flat.
func (d *DetailScreen) prefetchCmds() []tea.Cmd {
	var cmds []tea.Cmd
	for _, t := range d.assocTargets {
		if len(d.assocInflight) >= assocFetchCap {
			break
		}
		if _, ok := d.assocData[t]; ok || d.assocInflight[t] || d.assocFail[t] {
			continue
		}
		if c := d.startTraversal(t, fetch.NextGeneration(), false); c != nil {
			cmds = append(cmds, c)
		}
	}
	return cmds
}

// assocCurrent reports whether target is the type the tab shows.
func (d *DetailScreen) assocCurrent(target string) bool {
	return len(d.assocTargets) > 0 && d.assocTargets[d.assocTargetIdx] == target
}

// assocReply lands one traversal reply. A reply that is not the newest start for
// its target is ignored. Only the tab's own target touches the rows shown.
func (d *DetailScreen) assocReply(msg fetch.AssociationsResultMsg) tea.Cmd {
	cur := d.assocCurrent(msg.TargetType)
	if g, ok := d.assocGens[msg.TargetType]; !(ok && g == msg.Generation) && !(cur && msg.Generation == d.assocGen) {
		return nil
	}
	delete(d.assocInflight, msg.TargetType)
	if msg.Err != nil {
		d.assocFail[msg.TargetType] = true // its count stays unknown; selecting it tries again
		if cur {
			d.assocLoading = false
			d.assocErrV, d.assocErr = msg.Err, msg.Err.Error()
		}
		return d.prefetchAssoc()
	}
	d.assocData[msg.TargetType] = msg.Data
	next := d.prefetchAssoc()
	if !cur {
		return next
	}
	d.assocLoading = false
	d.assocTable.Rows = msg.Data
	d.assocTable.Cursor, d.assocTable.Offset = 0, 0
	names := d.resolveAssocNames()
	d.namesPending = names != nil
	d.enrichAssocRows()
	return tea.Batch(names, next)
}

// --- add a link (Associations tab, a) ---

// addChoice is the action that adds a link of the shown target type: a graph
// bind, or for a user's or device's groups the add-to-group write.
func (d *DetailScreen) addChoice() (actionChoice, bool) {
	if d.data == nil || len(d.assocTargets) == 0 || d.activeTab != 1 {
		return actionChoice{}, false
	}
	target := d.assocTargets[d.assocTargetIdx]
	for _, a := range actions.For(d.session, d.entry.Key, []string{d.id}) {
		if a.Name != "bind" && a.Name != "add-to-group" {
			continue
		}
		for _, k := range a.TargetKinds {
			if _, ok := targetEntry(k); ok && graph.APITarget(k) == target {
				return actionChoice{act: a, kind: k}, true
			}
		}
	}
	return actionChoice{}, false
}

// addLink opens the list of objects the shown type can be linked to, as a
// picker. The pick starts the review; nothing is written before the plan is
// confirmed.
func (d *DetailScreen) addLink() tea.Cmd {
	c, ok := d.addChoice()
	if !ok {
		return d.addLinkBlocked()
	}
	return d.chooseAction(c)
}

// isMembershipTarget: the shown relationship is group membership, which is
// not a graph link.
func (d *DetailScreen) isMembershipTarget() bool {
	if len(d.assocTargets) == 0 {
		return false
	}
	t, src := d.assocTargets[d.assocTargetIdx], d.entry.GraphSourceType
	return t == tui.MembershipTarget(src) || t == tui.MemberOfTarget(src)
}

// addLinkBlocked says why a does nothing here. It never writes.
func (d *DetailScreen) addLinkBlocked() tea.Cmd {
	switch {
	case d.inflight() || d.actPreviewing:
		return teach(d.inflightText())()
	case !writable(d.session):
		return writeBlockedFlash(d.session, "")
	case d.isMembershipTarget() && tui.MembershipTarget(d.entry.GraphSourceType) != "":
		return teach("Add members from the user's or device's own page (Associations, a), or use jc groups add-member")()
	case d.isMembershipTarget():
		return teach("Add to group is not available for this " + strings.ToLower(d.kind()))()
	}
	return teach("Add link is not available for this relationship")()
}

// --- Insights jump (i) ---

// insightsScope is the object whose events the Insights screen is scoped to:
// the user's username or the device's system ID. ok is false when the screen
// does not have it (never an empty or unfiltered scope).
func (d *DetailScreen) insightsScope() (string, bool) {
	if d.data == nil {
		return "", false
	}
	switch d.entry.Key {
	case "users":
		if u := strings.TrimSpace(component.ExtractName(d.data, "username")); u != "" {
			return InsightsScope("user", u), true
		}
	case "devices":
		if d.id != "" {
			return InsightsScope("device", d.id), true
		}
	}
	return "", false
}

// InsightsScope is the one encoding of Destination.InsightsScope: "kind:value",
// kind "user" (value: username) or "device" (value: system ID).
func InsightsScope(kind, value string) string { return kind + ":" + value }

// ParseInsightsScope is the inverse of InsightsScope; ok is false for anything
// that is not a known kind with a non-empty value.
func ParseInsightsScope(s string) (kind, value string, ok bool) {
	kind, value, found := strings.Cut(s, ":")
	if !found || value == "" || (kind != "user" && kind != "device") {
		return "", "", false
	}
	return kind, value, true
}

// insightsDestination is where i goes: the Insights screen scoped to this object.
func (d *DetailScreen) insightsDestination() (Destination, bool) {
	scope, ok := d.insightsScope()
	if !ok {
		return Destination{}, false
	}
	return Destination{Destination: session.Destination{Resource: "insights", InsightsScope: scope}, Label: "Insights"}, true
}

// insights opens Directory Insights scoped to this object, through the destination resolver.
func (d *DetailScreen) insights() tea.Cmd {
	dest, ok := d.insightsDestination()
	if !ok {
		return teach("Insights: this " + strings.ToLower(d.kind()) + " has no username or ID to scope by")()
	}
	return NewDestinationResolver(tui.BuildRegistry()).Open(dest)
}
