package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/workflow"
)

// Directory Insights field names for an object scope. They are the ones the
// MCP tools filter on (initiated_by.username for a user, system.id for a device).
const (
	insightsUserField   = "initiated_by.username"
	insightsSystemField = "system.id"
)

// Methods of InsightsScopeSpec (the type and its encoding are in insights_scope.go).

// Empty reports a scope that asks for nothing.
func (s InsightsScopeSpec) Empty() bool { return s == InsightsScopeSpec{} }

// Object reports whether the scope names a user or a device. Such a scope must
// reach the wire as a filter on every query it drives.
func (s InsightsScopeSpec) Object() bool { return s.User != "" || s.Device != "" }

// describe is the scope's object as the screen shows it: what and which field.
func (s InsightsScopeSpec) describe() string {
	var parts []string
	if s.User != "" {
		parts = append(parts, "user "+safe(s.User)+" ("+insightsUserField+")")
	}
	if s.Device != "" {
		parts = append(parts, "device "+safe(s.Device)+" ("+insightsSystemField+")")
	}
	return strings.Join(parts, ", ")
}

// insightsFilter is the search-term map for a scope's object and an event type.
// The shared api encoder turns it into the {and:[{field,operator,value}]} body.
func insightsFilter(s InsightsScopeSpec, event string) map[string]any {
	m := map[string]any{}
	if s.User != "" {
		m[insightsUserField] = s.User
	}
	if s.Device != "" {
		m[insightsSystemField] = s.Device
	}
	if event != "" {
		m["event_type"] = event
	}
	return m
}

// insightsEventSuggestions lists documented event types that match what is
// typed (name prefix first, then name or description substring). The catalog is
// a lower bound, so these are suggestions: free text is always accepted.
func insightsEventSuggestions(service, typed string, limit int) []string {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if typed == "" || limit <= 0 {
		return nil
	}
	var prefix, rest []string
	for name := range workflow.EventTypes(service, typed) {
		if strings.HasPrefix(strings.ToLower(name), typed) {
			prefix = append(prefix, name)
		} else {
			rest = append(rest, name)
		}
	}
	sort.Strings(prefix)
	sort.Strings(rest)
	out := append(prefix, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// insightsWindow is the resolved time range. A zero end means "until now".
type insightsWindow struct{ start, end time.Time }

// resolveInsightsWindow turns a preset ("24h") or a custom from/to into a
// window and reports every problem together. Custom times take the formats of
// `jc insights query` (6h, 7d, 2006-01-02, RFC 3339); dates are UTC.
func resolveInsightsWindow(preset, from, to string, now time.Time) (insightsWindow, []string) {
	var w insightsWindow
	var errs []string
	if preset != "" {
		t, err := api.ParseTimeRange(preset)
		if err != nil {
			return w, []string{"time range: " + safe(err.Error())}
		}
		w.start = t
		return w, nil
	}
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" {
		errs = append(errs, "start time is required (e.g. 6h, 2024-01-15 or an RFC 3339 time)")
	} else if t, err := api.ParseTimeRange(from); err != nil {
		errs = append(errs, "start time: "+safe(err.Error()))
	} else if t.After(now) {
		errs = append(errs, "start time is in the future")
	} else {
		w.start = t
	}
	if to != "" {
		if t, err := api.ParseTimeRange(to); err != nil {
			errs = append(errs, "end time: "+safe(err.Error()))
		} else {
			w.end = t
		}
	}
	if !w.start.IsZero() && !w.end.IsZero() && !w.end.After(w.start) {
		errs = append(errs, "end time must be after the start time")
	}
	return w, errs
}

// insightsSpec is one submitted query, frozen: every page, retry and follow
// poll of a result set is built from it, so the scope cannot drift or drop out.
type insightsSpec struct {
	service string
	window  insightsWindow
	filter  map[string]any
	scope   InsightsScopeSpec // what was requested; its object must be in filter
}

// check refuses a spec whose requested object scope is not in its filter.
func (s insightsSpec) check() error {
	if s.scope.User != "" && s.filter[insightsUserField] != s.scope.User {
		return errors.New("the user scope is missing from the query; not running an unfiltered query")
	}
	if s.scope.Device != "" && s.filter[insightsSystemField] != s.scope.Device {
		return errors.New("the device scope is missing from the query; not running an unfiltered query")
	}
	return nil
}

// query builds the wire query from start (the window start, or a later start
// for a follow poll). The filter map is copied so the spec stays immutable.
func (s insightsSpec) query(start time.Time) api.InsightsQuery {
	f := make(map[string]any, len(s.filter))
	for k, v := range s.filter {
		f[k] = v
	}
	q := api.InsightsQuery{Service: s.service, StartTime: insightsWire(start), Sort: "-timestamp"}
	if len(f) > 0 {
		q.SearchTermFilter = f
	}
	if !s.window.end.IsZero() {
		q.EndTime = insightsWire(s.window.end)
	}
	return q
}

func insightsWire(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// insightsEventKey is a stable identity for an event: its id, else a hash of
// its compacted JSON, so a re-fetched event is never counted twice.
func insightsEventKey(row json.RawMessage) string {
	var o struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(row, &o) == nil && o.ID != "" {
		return "id:" + o.ID
	}
	b := []byte(row)
	if c, err := compactJSON(row); err == nil {
		b = c
	}
	sum := sha256.Sum256(b)
	return "h:" + hex.EncodeToString(sum[:12])
}

func compactJSON(row json.RawMessage) ([]byte, error) {
	var v any
	if err := json.Unmarshal(row, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v) // map keys are sorted: stable across key order
}

// insightsEventTime reads an event's timestamp.
func insightsEventTime(row json.RawMessage) (time.Time, bool) {
	var o struct {
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal(row, &o) != nil || o.Timestamp == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, o.Timestamp)
	return t, err == nil
}

// eventTypeDescribe is the catalog's one-line description of an event type.
func eventTypeDescribe(name string) (string, bool) {
	e, ok := workflow.LookupEventType(name)
	return e.Describe, ok && e.Describe != ""
}
