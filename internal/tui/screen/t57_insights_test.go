package screen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

func TestT57InsightsScopeRoundTrip(t *testing.T) {
	in := InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d", Event: "sso_auth_failed"}
	enc, err := EncodeInsightsScopeSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseInsightsScopeSpec(enc)
	if err != nil || got != in {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	// Aliases and the separator forms a producer may use.
	for raw, want := range map[string]InsightsScopeSpec{
		"username:bob":                      {User: "bob"},
		"initiated_by.username=bob":         {User: "bob"},
		"device:abc123":                     {System: "abc123"},
		"system.id:abc123\nlast:2024-01-15": {System: "abc123", Last: "2024-01-15"},
		"user:a:b":                          {User: "a:b"},
		"  ":                                {},
		"":                                  {},
	} {
		got, err := ParseInsightsScopeSpec(raw)
		if err != nil || got != want {
			t.Errorf("ParseInsightsScopeSpec(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
}

func TestT57InsightsScopeErrorsAggregate(t *testing.T) {
	_, err := ParseInsightsScopeSpec("user:\nbogus:1\nservice:nope\nlast:yesterday\nuser:x\nuser:y\njustaword")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"user has no value", "unknown scope key", "invalid service", "invalid time format", "given twice", "not key:value"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if _, err := ParseInsightsScopeSpec("service:sso,ldap"); err == nil || !strings.Contains(err.Error(), "choose one service") {
		t.Errorf("several services must be refused: %v", err)
	}
	if _, err := ParseInsightsScopeSpec("user:al\x1b[31mice"); err == nil {
		t.Error("control characters in a value must be refused")
	}
	if _, err := EncodeInsightsScopeSpec(InsightsScopeSpec{User: "a\nb"}); err == nil {
		t.Error("a value that does not survive encoding must be refused at the producer")
	}
}

func t57Dest(t *testing.T, s InsightsScopeSpec) *session.Destination {
	t.Helper()
	enc, err := EncodeInsightsScopeSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	return &session.Destination{Resource: "insights", InsightsScope: enc}
}

func t57Terms(t *testing.T, q t57Req) map[string]any {
	t.Helper()
	st, ok := q.Body["search_term"].(map[string]any)
	if !ok {
		t.Fatalf("request %d has no search_term (an unfiltered query): %v", q.N, q.Body)
	}
	got := map[string]any{}
	for _, term := range st["and"].([]any) {
		m := term.(map[string]any)
		if m["operator"] != "eq" {
			t.Errorf("operator = %v, want eq", m["operator"])
		}
		got[fmt.Sprint(m["field"])] = m["value"]
	}
	return got
}

func TestT57InsightsDestinationUserScopeRunsFiltered(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d", Event: "user_login"}))
	r.srv.add(t57Events(5, t57Base.Add(-time.Hour), time.Minute, "alice", "")...)
	r.srv.add(t57Events(5, t57Base.Add(-time.Hour), time.Minute, "mallory", "")...)

	if !r.f.runOnce {
		t.Fatal("a valid scope should run on start")
	}
	r.run(r.f.Init())

	qs := r.queries()
	if len(qs) != 1 {
		t.Fatalf("want 1 query, got %d", len(qs))
	}
	terms := t57Terms(t, qs[0])
	if terms["initiated_by.username"] != "alice" || terms["event_type"] != "user_login" || len(terms) != 2 {
		t.Errorf("search terms = %v", terms)
	}
	if got := fmt.Sprint(qs[0].Body["service"]); got != "[sso]" {
		t.Errorf("service = %s", got)
	}
	if want := t57Base.AddDate(0, 0, -7).Format("2006-01-02T15:04:05Z"); qs[0].Body["start_time"] != want {
		t.Errorf("start_time = %v, want %s", qs[0].Body["start_time"], want)
	}
	if len(r.f.table.Rows) != 5 {
		t.Fatalf("rows = %d, want only alice's 5", len(r.f.table.Rows))
	}
	v := r.view()
	for _, want := range []string{"Scope: user alice (initiated_by.username)", "Service: sso", "Event: user_login", "5 events, all that match"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "mallory") {
		t.Error("another user's events are on screen")
	}
}

func TestT57InsightsDestinationDeviceScope(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{System: "sys-42"}))
	r.srv.add(t57Events(3, t57Base.Add(-time.Hour), time.Minute, "a", "sys-42")...)
	r.srv.add(t57Events(3, t57Base.Add(-time.Hour), time.Minute, "a", "sys-99")...)
	r.run(r.f.Init())
	terms := t57Terms(t, r.queries()[0])
	if terms["system.id"] != "sys-42" || len(terms) != 1 {
		t.Errorf("search terms = %v", terms)
	}
	if len(r.f.table.Rows) != 3 || !strings.Contains(r.view(), "device sys-42 (system.id)") {
		t.Errorf("rows = %d\n%s", len(r.f.table.Rows), r.view())
	}
}

func TestT57InsightsDestinationPrefillsForm(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice", Service: "ldap", Last: "6h", Event: "ldap_bind"}))
	if api.ValidInsightsServices[r.f.serviceIdx] != "ldap" || insightsTimeRangePresets[r.f.timeRangeIdx] != "6h" || r.f.eventType.Value() != "ldap_bind" {
		t.Fatalf("not prefilled: service %d time %d event %q", r.f.serviceIdx, r.f.timeRangeIdx, r.f.eventType.Value())
	}
	r.f.submitted = false // look at the form the scope prefilled
	v := r.view()
	for _, want := range []string{"Scope: user alice (initiated_by.username) (fixed)", "< ldap >", "< 6h >", "ldap_bind"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
	// A time that is not a preset becomes a custom range, prefilled.
	r = newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice", Last: "2024-05-01"}))
	if !r.f.custom() || r.f.fromInput.Value() != "2024-05-01" {
		t.Fatalf("custom range not prefilled: idx %d from %q", r.f.timeRangeIdx, r.f.fromInput.Value())
	}
}

func TestT57InsightsBadScopeNeverRunsUnfiltered(t *testing.T) {
	r := newT57Rig(t, &session.Destination{Resource: "insights", InsightsScope: "user:alice\nservice:nope"})
	r.srv.add(t57Events(5, t57Base.Add(-time.Hour), time.Minute, "alice", "")...)
	if r.f.runOnce {
		t.Fatal("a bad scope must not run on start")
	}
	r.run(r.f.Init())
	r.key("enter")
	r.key("enter")
	if n := len(r.srv.requests()); n != 0 {
		t.Fatalf("a bad scope sent %d requests; it must send none", n)
	}
	v := r.view()
	if !strings.Contains(v, "Scope error") || !strings.Contains(v, "invalid service") || !strings.Contains(v, "not running without the requested scope") {
		t.Errorf("the refusal is not explained:\n%s", v)
	}
	if r.f.submitted {
		t.Error("must stay on the form")
	}
}

func TestT57InsightsSpecRefusesMissingObjectScope(t *testing.T) {
	// Defence in depth: a spec whose requested object is not in its filter is refused.
	spec := insightsSpec{service: "all", filter: map[string]any{}, scope: InsightsScopeSpec{User: "alice"}}
	if spec.check() == nil {
		t.Fatal("a user scope with no filter must be refused")
	}
	spec = insightsSpec{service: "all", filter: map[string]any{insightsSystemField: "x"}, scope: InsightsScopeSpec{System: "x"}}
	if err := spec.check(); err != nil {
		t.Fatal(err)
	}
	f := NewInsightsFormScreen(testInsightsEntry())
	f.SetFetcher(newUXEnv(t).Net.Fetcher())
	f.spec = insightsSpec{service: "all", filter: map[string]any{}, scope: InsightsScopeSpec{User: "alice"}}
	if f.issue(reqRun, 100, t57Base) != nil || f.err == nil {
		t.Error("issue must refuse to send an unfiltered query for a scoped spec")
	}
}

func TestT57InsightsCustomTimeRangeValidation(t *testing.T) {
	now := t57Base
	uxSwap(t, &api.InsightsNowFunc, func() time.Time { return now })
	cases := []struct {
		from, to string
		wantErrs []string
	}{
		{"", "", []string{"start time is required"}},
		{"yesterday", "nope", []string{"start time: invalid time format", "end time: invalid time format"}},
		{"2030-01-01", "", []string{"in the future"}},
		{"2024-05-02", "2024-05-01", []string{"end time must be after"}},
		{"2024-05-01", "2024-05-02T10:00:00Z", nil},
		{"6h", "", nil},
	}
	for _, c := range cases {
		w, errs := resolveInsightsWindow("", c.from, c.to, now)
		if len(c.wantErrs) == 0 {
			if len(errs) != 0 || w.start.IsZero() {
				t.Errorf("%q..%q: unexpected %v", c.from, c.to, errs)
			}
			continue
		}
		joined := strings.Join(errs, "|")
		for _, want := range c.wantErrs {
			if !strings.Contains(joined, want) {
				t.Errorf("%q..%q: errors %q lack %q", c.from, c.to, joined, want)
			}
		}
	}
}

func TestT57InsightsFormCustomRangeFlow(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Events(3, t57Base.Add(-48*time.Hour), time.Minute, "alice", "")...)
	r.key("j") // time range
	for i := 0; i < 5; i++ {
		r.key("l") // 24h -> 7d -> 30d -> custom
		if r.f.custom() {
			break
		}
	}
	if !r.f.custom() {
		t.Fatal("custom is not among the choices")
	}
	r.key("enter") // no start time yet
	if len(r.srv.requests()) != 0 || !strings.Contains(r.view(), "start time is required") {
		t.Fatalf("an invalid custom range ran:\n%s", r.view())
	}
	r.key("j") // start field
	if !r.f.TextInputActive() {
		t.Fatal("start must take text")
	}
	r.typ("2024-05-30")
	r.key("down", "down") // end, then event type
	r.typ("user_login")
	r.key("enter")
	qs := r.queries()
	if len(qs) != 1 || qs[0].Body["start_time"] != "2024-05-30T00:00:00Z" {
		t.Fatalf("queries = %v", qs)
	}
	if t57Terms(t, qs[0])["event_type"] != "user_login" {
		t.Error("event type filter missing")
	}
	if _, ok := qs[0].Body["end_time"]; ok {
		t.Error("an empty end must stay open")
	}
	if len(r.f.table.Rows) != 3 {
		t.Errorf("rows = %d", len(r.f.table.Rows))
	}
}

func TestT57InsightsEventSuggestionsAndFreeText(t *testing.T) {
	r := newT57Rig(t, nil)
	r.key("j", "j") // event type
	r.typ("user_log")
	if len(r.f.suggest) == 0 {
		t.Fatal("no suggestions for user_log")
	}
	if v := r.view(); !strings.Contains(v, r.f.suggest[0]) {
		t.Errorf("suggestion not shown:\n%s", v)
	}
	first := r.f.suggest[0]
	r.key("tab") // complete
	if r.f.eventType.Value() != first {
		t.Errorf("tab completed to %q, want %q", r.f.eventType.Value(), first)
	}
	// Free text that is in no catalog is accepted and sent as typed.
	r.f.eventType.SetValue("totally_new_event_type")
	r.f.refreshSuggest()
	r.key("enter")
	if t57Terms(t, r.queries()[0])["event_type"] != "totally_new_event_type" {
		t.Error("free text was not sent as typed")
	}
	// Suggestions follow the service.
	if got := insightsEventSuggestions("sso", "sso_auth", 10); len(got) == 0 {
		t.Error("no sso suggestions")
	}
}

func TestT57InsightsFormFitsAt80x24(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "a-very-long-username-" + strings.Repeat("x", 120) + "@example.com"}))
	r.f.submitted = false
	r.f.timeRangeIdx = len(insightsTimeRangePresets)
	r.f.focus(fEvent)
	r.typ("user_")
	r.f.formErrs = []string{"first problem " + strings.Repeat("y", 100), "second", "third"}
	f := uxAnalyze(r.view(), 80, 24)
	if len(f.Flags()) != 0 {
		t.Errorf("form overflows: %v\n%s", f.Flags(), r.view())
	}
}

func TestT57InsightsErrorSinkSanitized(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.status = func(int) int { return 500 }
	r.key("enter")
	r.f.err = fmt.Errorf("boom \x1b]0;pwned\x07 \x1b[31mred")
	v := r.view()
	if strings.ContainsRune(v, 0x1b) || strings.Contains(v, "pwned\x07") {
		t.Errorf("escape sequence reached the view: %q", v)
	}
	r.f.pageErr = fmt.Errorf("x")
	r.f.table.Rows = nil
}

var _ = tea.KeyMsg{}

func TestT57InsightsUsesSessionFetcherUnlessInjected(t *testing.T) {
	e := newUXEnv(t)
	var srv t57Server
	srv.clock = time.Now
	e.Net.On("POST", t57Path, srv.handle)
	sess := session.New(session.Options{Profile: "ops", Fetcher: e.Net.Fetcher()})
	f := NewInsightsFormScreen(testInsightsEntry())
	f.SetSession(sess)
	if f.fetcher != sess.Fetcher() {
		t.Fatal("the session's fetcher was not adopted")
	}
	f.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	_, cmd := f.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg, ok := cmd().(tea.BatchMsg); !ok || len(msg) == 0 {
		t.Fatalf("no query was issued: %T", cmd())
	}
	own := e.Net.Fetcher()
	f = NewInsightsFormScreen(testInsightsEntry())
	f.SetFetcher(own)
	f.SetSession(sess)
	if f.fetcher != own {
		t.Error("an injected fetcher was replaced by the session's")
	}
}

func TestT57InsightsResultsSanitizeTenantText(t *testing.T) {
	r := newT57Rig(t, nil)
	r.srv.add(t57Event{ID: "x", Type: "evil\x1b]0;pwned\x07type", User: "al\x1b[31mice\u202e", TS: t57Base.Add(-time.Minute)})
	r.key("enter")
	if len(r.f.table.Rows) != 1 {
		t.Fatalf("rows %d", len(r.f.table.Rows))
	}
	if v := r.view(); strings.ContainsRune(v, 0x1b) || strings.ContainsRune(v, 0x07) || strings.ContainsRune(v, 0x202e) {
		t.Errorf("a control sequence reached the table: %q", v)
	}
}

// T-5.6 emits plain "user:<name>" / "device:<id>"; that must open a scoped query.
func TestT57InsightsConsumesDetailEncoding(t *testing.T) {
	if InsightsScope("user", "alice") != "user:alice" || InsightsScope("device", "s1") != "device:s1" {
		t.Fatal("InsightsScope encoding changed")
	}
	if k, v, ok := ParseInsightsScope("device:s1\nservice:sso"); !ok || k != "device" || v != "s1" {
		t.Errorf("ParseInsightsScope = %q %q %v", k, v, ok)
	}
	for _, bad := range []string{"", "user:", "group:x", "alice"} {
		if _, _, ok := ParseInsightsScope(bad); ok {
			t.Errorf("%q must not parse", bad)
		}
	}
	enc, err := EncodeInsightsScopeSpec(InsightsScopeSpec{System: "s1", Service: "sso", Last: "7d"})
	if err != nil || !strings.HasPrefix(enc, "device:s1\n") {
		t.Fatalf("encoded %q %v", enc, err)
	}
	for scope, field := range map[string]string{"user:alice": insightsUserField, "device:sys-9": insightsSystemField} {
		r := newT57Rig(t, &session.Destination{Resource: "insights", InsightsScope: scope})
		r.srv.add(t57Events(2, t57Base.Add(-time.Minute), time.Second, "alice", "sys-9")...)
		r.run(r.f.Init())
		if _, ok := t57Terms(t, r.queries()[0])[field]; !ok || len(r.f.table.Rows) != 2 {
			t.Errorf("%s: field %s not filtered, rows %d", scope, field, len(r.f.table.Rows))
		}
	}
}
