package screen

import (
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/config"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// PaletteDestination describes a navigable registry entry or typed pin.
type PaletteDestination struct {
	Label, Path, Source string
	Destination         Destination
}

// PaletteDestinations collects registry paths and pins visible to sess. Registry
// paths remain available when loading pins fails; the error is returned too.
func PaletteDestinations(entries []tui.ResourceEntry, sess *session.Session) ([]PaletteDestination, error) {
	var results []PaletteDestination
	var visit func([]tui.ResourceEntry, string)
	visit = func(entries []tui.ResourceEntry, parent string) {
		for _, e := range entries {
			path := e.DisplayName
			if parent != "" {
				path = parent + " / " + path
			}
			results = append(results, PaletteDestination{Label: e.DisplayName, Path: path, Source: "registry", Destination: EntryDestination(e)})
			visit(e.SubMenu, path)
		}
	}
	visit(entries, "")
	scope := pinScope(sess)
	pins, err := pinLoader(scope)
	if err != nil {
		return results, err
	}
	resolver := NewDestinationResolver(entries)
	seen := map[string]bool{}
	for _, p := range pins {
		if (p.Kind != config.PinResource && p.Scope != scope) || seen[p.ID] {
			continue
		}
		e, ok := resolver.Entry(p.Resource)
		if !ok {
			continue
		}
		d := PinDestination(p)
		if d.Validate() != nil {
			continue
		}
		seen[p.ID] = true
		label := p.Label
		if strings.TrimSpace(label) == "" {
			label = e.DisplayName
		}
		results = append(results, PaletteDestination{Label: label, Path: e.DisplayName, Source: "pin", Destination: d})
	}
	return results, nil
}

// PaletteRecents keeps navigation history in memory, separated by session identity.
type PaletteRecents struct {
	byScope map[config.PinScope][]Destination
}

// Add records a destination as most recent, keeping at most ten distinct places.
func (r *PaletteRecents) Add(sess *session.Session, d Destination) {
	if sess == nil || d.Validate() != nil {
		return
	}
	if r.byScope == nil {
		r.byScope = make(map[config.PinScope][]Destination)
	}
	scope := config.PinScope{Profile: sess.Profile(), OrgID: sess.OrgID(), Region: sess.Hosts().Region}
	next := []Destination{d}
	for _, old := range r.byScope[scope] {
		if old.Destination != d.Destination && len(next) < 10 {
			next = append(next, old)
		}
	}
	r.byScope[scope] = next
}

// List returns a copy, newest first, for this session only.
func (r *PaletteRecents) List(sess *session.Session) []Destination {
	if sess == nil {
		return nil
	}
	scope := config.PinScope{Profile: sess.Profile(), OrgID: sess.OrgID(), Region: sess.Hosts().Region}
	return append([]Destination(nil), r.byScope[scope]...)
}
