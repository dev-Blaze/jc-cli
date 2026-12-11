package screen

import (
	"reflect"
	"strings"
	"sync"

	"github.com/TheJumpCloud/jc-cli/internal/api"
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

// PaletteRecents keeps navigation history in memory, separated by session
// identity (profile, org, region), so another org's places never show.
type PaletteRecents struct {
	byScope map[config.PinScope][]Destination
}

const recentsMax = 10

func recentScope(sess *session.Session) config.PinScope {
	return config.PinScope{Profile: sess.Profile(), OrgID: sess.OrgID(), Region: sess.Hosts().Region}
}

// Add records a destination as most recent, keeping at most ten distinct places.
func (r *PaletteRecents) Add(sess *session.Session, d Destination) {
	if sess == nil || d.Validate() != nil {
		return
	}
	if r.byScope == nil {
		r.byScope = make(map[config.PinScope][]Destination)
	}
	scope := recentScope(sess)
	next := []Destination{d}
	for _, old := range r.byScope[scope] {
		if old.Destination != d.Destination && len(next) < recentsMax {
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
	return append([]Destination(nil), r.byScope[recentScope(sess)]...)
}

// Observe is the shell hook that records every screen the operator navigates
// to (Home and sub-menu opens, pins, palette picks, drill-downs, direct detail),
// not just palette picks: register it with App.ObserveNavigation. Going back
// and overlays are not navigation to a new place.
func (r *PaletteRecents) Observe(entries []tui.ResourceEntry) func(tui.NavEvent) {
	return func(e tui.NavEvent) {
		if e.Kind != tui.NavPush && e.Kind != tui.NavReplace {
			return
		}
		if d, ok := ScreenDestination(entries, e.Screen); ok {
			r.Add(e.Session, d)
		}
	}
}

// ScreenDestination is the typed destination a mounted screen stands for, or
// false for one that is not a place (help, forms opened from a list, the dashboard).
func ScreenDestination(entries []tui.ResourceEntry, s tui.Screen) (Destination, bool) {
	switch v := s.(type) {
	case *ListScreen:
		return Destination{Destination: v.Destination()}, true
	case *DetailScreen:
		return Destination{Destination: session.Destination{Resource: v.entry.Key, ID: v.id}, Label: safe(v.name)}, true
	case *InsightsFormScreen:
		d := session.Destination{Resource: "insights"}
		sc := v.scope
		if v.serviceIdx > 0 {
			sc.Service, sc.Last = api.ValidInsightsServices[v.serviceIdx], insightsTimeRangePresets[v.timeRangeIdx]
		}
		d.InsightsScope = EncodeInsightsScope(sc)
		return Destination{Destination: d}, true
	case nil:
		return Destination{}, false
	}
	if key, ok := bespokeKeyOf(s); ok {
		return Destination{Destination: session.Destination{Resource: key}}, true
	}
	// A sub-menu carries no key; its title is the registry label.
	if _, ok := s.(*SubMenuScreen); ok {
		var found Destination
		var visit func([]tui.ResourceEntry)
		visit = func(es []tui.ResourceEntry) {
			for _, e := range es {
				if len(e.SubMenu) > 0 && e.DisplayName == s.Title() && found.Resource == "" {
					found = EntryDestination(e)
				}
				visit(e.SubMenu)
			}
		}
		visit(entries)
		return found, found.Resource != ""
	}
	return Destination{}, false
}

var (
	bespokeTypesOnce sync.Once
	bespokeTypes     map[reflect.Type]string
)

// bespokeKeyOf names the registry key of a bespoke area's screen by its Go type,
// which the constructors in bespokeScreens fix; titles are not unique enough.
func bespokeKeyOf(s tui.Screen) (string, bool) {
	bespokeTypesOnce.Do(func() {
		bespokeTypes = map[reflect.Type]string{}
		for key, mk := range bespokeScreens {
			bespokeTypes[reflect.TypeOf(mk(tui.ResourceEntry{Key: key, DisplayName: key}))] = key
		}
	})
	key, ok := bespokeTypes[reflect.TypeOf(s)]
	return key, ok
}
