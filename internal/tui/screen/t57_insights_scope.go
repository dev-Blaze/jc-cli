package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// InsightsScopeSpec is what a producer asks the Insights screen to show: events
// for one user and/or one device, optionally with a service, a time range and an
// event type already chosen. It travels as session.Destination.InsightsScope.
//
// Encoding: the first line is T-5.6's "kind:value" (InsightsScope(kind, value):
// "user:<username>" or "device:<systemID>"), so a producer that only knows that
// form works unchanged. Optional extra lines, one "key:value" each, add the rest:
//
//	service:<one of api.ValidInsightsServices>
//	last:<24h | 7d | a date | an RFC 3339 start>
//	event:<event type>
//	device:<id> / user:<name>   (the other object, to scope by both)
//
// Build it with EncodeInsightsScopeSpec. A value may hold ":" or "=". A scope
// that does not parse is an error, never an unfiltered query.
type InsightsScopeSpec struct {
	User, System, Service, Last, Event string
}

var insightsScopeKeys = map[string]string{
	"user": "user", "username": "user", "initiated_by.username": "user",
	"device": "system", "system": "system", "system_id": "system", "system.id": "system",
	"service": "service",
	"last":    "last", "time": "last", "since": "last",
	"event": "event", "event_type": "event",
}

const insightsScopeValueMax = 256

// Empty reports a scope that asks for nothing.
func (s InsightsScopeSpec) Empty() bool { return s == InsightsScopeSpec{} }

// Object reports whether the scope names a user or a device. Such a scope must
// reach the wire as a filter on every query it drives.
func (s InsightsScopeSpec) Object() bool { return s.User != "" || s.System != "" }

// filter is the search-term map for the scope's object and event type. The
// shared api encoder turns it into the {and:[{field,operator,value}]} body.
func (s InsightsScopeSpec) filter() map[string]any {
	m := map[string]any{}
	if s.User != "" {
		m[insightsUserField] = s.User
	}
	if s.System != "" {
		m[insightsSystemField] = s.System
	}
	if s.Event != "" {
		m["event_type"] = s.Event
	}
	return m
}

// describe is the scope as the screen shows it: what and which field.
func (s InsightsScopeSpec) describe() string {
	var parts []string
	if s.User != "" {
		parts = append(parts, "user "+safe(s.User)+" ("+insightsUserField+")")
	}
	if s.System != "" {
		parts = append(parts, "device "+safe(s.System)+" ("+insightsSystemField+")")
	}
	return strings.Join(parts, ", ")
}

// ParseInsightsScope reads the encoding above. Every problem is reported at
// once. An empty string is the empty scope.
func ParseInsightsScopeSpec(raw string) (InsightsScopeSpec, error) {
	var s InsightsScopeSpec
	if strings.TrimSpace(raw) == "" {
		return s, nil
	}
	var errs []string
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.IndexAny(line, ":=")
		if i < 0 {
			errs = append(errs, fmt.Sprintf("%q is not key:value", safe(line)))
			continue
		}
		name := strings.ToLower(strings.TrimSpace(line[:i]))
		val := strings.TrimSpace(line[i+1:])
		key, ok := insightsScopeKeys[name]
		switch {
		case !ok:
			errs = append(errs, fmt.Sprintf("unknown scope key %q", safe(name)))
			continue
		case val == "":
			errs = append(errs, key+" has no value")
			continue
		case len(val) > insightsScopeValueMax:
			errs = append(errs, key+" value is too long")
			continue
		case safe(val) != val:
			errs = append(errs, key+" value has control or invisible characters")
			continue
		case seen[key]:
			errs = append(errs, key+" is given twice")
			continue
		}
		seen[key] = true
		switch key {
		case "user":
			s.User = val
		case "system":
			s.System = val
		case "service":
			if strings.Contains(val, ",") {
				errs = append(errs, "choose one service")
			} else if err := api.ValidateService(val); err != nil {
				errs = append(errs, safe(err.Error()))
			} else {
				s.Service = val
			}
		case "last":
			if _, err := api.ParseTimeRange(val); err != nil {
				errs = append(errs, safe(err.Error()))
			} else {
				s.Last = val
			}
		case "event":
			s.Event = val
		}
	}
	if len(errs) > 0 {
		return InsightsScopeSpec{}, errors.New("insights scope: " + strings.Join(errs, "; "))
	}
	return s, nil
}

// EncodeInsightsScope is the one way to build session.Destination.InsightsScope.
func EncodeInsightsScopeSpec(s InsightsScopeSpec) (string, error) {
	var lines []string
	for _, kv := range [][2]string{{"user", s.User}, {"device", s.System}, {"service", s.Service}, {"last", s.Last}, {"event", s.Event}} {
		if kv[1] != "" {
			lines = append(lines, kv[0]+":"+kv[1])
		}
	}
	enc := strings.Join(lines, "\n")
	// Round-trip so a value the parser would refuse is refused here, at the producer.
	got, err := ParseInsightsScopeSpec(enc)
	if err != nil {
		return "", err
	}
	if got != s {
		return "", errors.New("insights scope does not survive encoding")
	}
	return enc, nil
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
	if s.scope.System != "" && s.filter[insightsSystemField] != s.scope.System {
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

// InsightsScope is the encoding of a destination's first scope line: "kind:value",
// kind "user" (value: username) or "device" (value: system ID).
func InsightsScope(kind, value string) string { return kind + ":" + value }

// ParseInsightsScope is the inverse of InsightsScope for the first line; ok is
// false for anything that is not a known kind with a non-empty value. Extra
// lines (see InsightsScopeSpec) are ignored here and read by ParseInsightsScopeSpec.
func ParseInsightsScope(s string) (kind, value string, ok bool) {
	first, _, _ := strings.Cut(s, "\n")
	kind, value, found := strings.Cut(strings.TrimSpace(first), ":")
	if !found || value == "" || (kind != "user" && kind != "device") {
		return "", "", false
	}
	return kind, value, true
}
