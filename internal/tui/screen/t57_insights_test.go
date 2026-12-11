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

func TestT57InsightsScopeTable(t *testing.T) {
	ok := map[string]InsightsScopeSpec{
		"":                               {},
		"  ":                             {},
		"user=alice":                     {User: "alice"},
		"device=5f00abc":                 {Device: "5f00abc"},
		"service=sso;last=24h":           {Service: "sso", Last: "24h"},
		"last=7d;user=alice;service=all": {User: "alice", Service: "all", Last: "7d"},
		"user=a%40b.com":                 {User: "a@b.com"},
		"user=a%3Bb%3Dc%25;last=1h":      {User: "a;b=c%", Last: "1h"},
		"user=al+ice":                    {User: "al ice"},
		"user=alice;":                    {User: "alice"},
	}
	for raw, want := range ok {
		got, err := ParseInsightsScope(raw)
		if err != nil || got != want {
			t.Errorf("ParseInsightsScope(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	bad := map[string]string{
		"bogus=1":                          "unknown scope key",
		"user":                             "not key=value",
		"user=":                            "user has no value",
		"user=a;user=b":                    "given twice",
		"user=a;device=b":                  "choose user or device",
		"service=nope":                     "invalid service",
		"service=sso,ldap":                 "invalid service",
		"last=3h":                          "invalid time preset",
		"last=2024-05-01":                  "invalid time preset",
		"user=a%ZZ":                        "not valid URL escaping",
		"user=a%1Bb":                       "control or invisible",
		"user=%E2%80%AEx":                  "control or invisible",
		"user=" + strings.Repeat("x", 300): "too long",
	}
	for raw, want := range bad {
		if got, err := ParseInsightsScope(raw); err == nil || !strings.Contains(err.Error(), want) || !got.Empty() {
			t.Errorf("ParseInsightsScope(%q) = %+v, %v; want error containing %q", raw, got, err, want)
		}
	}
	// Every problem is reported at once.
	_, err := ParseInsightsScope("bogus=1;service=nope;last=3h;user=a;device=b")
	for _, want := range []string{"unknown scope key", "invalid service", "invalid time preset", "choose user or device"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("aggregate error lacks %q: %v", want, err)
		}
	}
	// Encode round-trips, escapes, and is stable.
	for _, in := range []InsightsScopeSpec{{}, {User: "a;b=c d%é"}, {Device: "x", Service: "sso", Last: "30d"}, {User: "u", Service: "ldap", Last: "6h"}} {
		enc := EncodeInsightsScope(in)
		if strings.Contains(strings.SplitN(enc, "=", 2)[0], ";") {
			t.Errorf("bad encoding %q", enc)
		}
		if got, err := ParseInsightsScope(enc); err != nil || got != in {
			t.Errorf("round trip %+v -> %q -> %+v, %v", in, enc, got, err)
		}
	}
	if got := EncodeInsightsScope(InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d"}); got != "user=alice;service=sso;last=7d" {
		t.Errorf("encoding = %q", got)
	}
}

func t57Dest(t *testing.T, s InsightsScopeSpec) *session.Destination {
	t.Helper()
	return &session.Destination{Resource: "insights", InsightsScope: EncodeInsightsScope(s)}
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
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice", Service: "sso", Last: "7d"}))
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
	if terms["initiated_by.username"] != "alice" || len(terms) != 1 {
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
	for _, want := range []string{"Scope: user alice (initiated_by.username)", "Service: sso", "5 events, all that match"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "mallory") {
		t.Error("another user's events are on screen")
	}
}

func TestT57InsightsDestinationDeviceScope(t *testing.T) {
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{Device: "sys-42"}))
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
	r := newT57Rig(t, t57Dest(t, InsightsScopeSpec{User: "alice", Service: "ldap", Last: "6h"}))
	if api.ValidInsightsServices[r.f.serviceIdx] != "ldap" || insightsTimeRangePresets[r.f.timeRangeIdx] != "6h" {
		t.Fatalf("not prefilled: service %d time %d", r.f.serviceIdx, r.f.timeRangeIdx)
	}
	r.f.submitted = false // look at the form the scope prefilled
	v := r.view()
	for _, want := range []string{"Scope: user alice (initiated_by.username) (fixed)", "< ldap >", "< 6h >"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
}

func TestT57InsightsBadScopeNeverRunsUnfiltered(t *testing.T) {
	r := newT57Rig(t, &session.Destination{Resource: "insights", InsightsScope: "user=alice;service=nope"})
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
	spec = insightsSpec{service: "all", filter: map[string]any{insightsSystemField: "x"}, scope: InsightsScopeSpec{Device: "x"}}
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

func TestT57InsightsDestinationScopesFilterTheWire(t *testing.T) {
	for scope, field := range map[string]string{"user=alice": insightsUserField, "device=sys-9": insightsSystemField} {
		r := newT57Rig(t, &session.Destination{Resource: "insights", InsightsScope: scope})
		r.srv.add(t57Events(2, t57Base.Add(-time.Minute), time.Second, "alice", "sys-9")...)
		r.srv.add(t57Events(2, t57Base.Add(-time.Minute), time.Second, "bob", "sys-1")...)
		r.run(r.f.Init())
		if _, ok := t57Terms(t, r.queries()[0])[field]; !ok || len(r.f.table.Rows) != 2 {
			t.Errorf("%s: field %s not filtered, rows %d", scope, field, len(r.f.table.Rows))
		}
	}
}
