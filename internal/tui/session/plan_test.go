package session

import (
	"strings"
	"testing"
)

func TestPlanExecutionAndInvalidation(t *testing.T) {
	lookup := func(string) (string, bool) { return "destructive", true }
	s := New(Options{Profile: "p", OrgID: "org", Lookup: lookup})
	other := New(Options{Profile: "p", Lookup: lookup})
	a := NewAction([]string{"jc", "users", "delete"}, []string{"id"}, []byte(`{"foo":"bar"}`))
	calls := 0
	run := func(Action) { calls++ }
	p := NewPlan(s, a, nil, "Alice")
	if p.Details().Phrase != "Alice" {
		t.Fatal(p.Details())
	}
	if p.Execute(other, run) == nil || p.Execute(s, run) == nil || calls != 0 {
		t.Fatal("mismatch/replay wrote")
	}
	p = NewPlan(s, a, nil, "Alice")
	p.Invalidate()
	if p.Execute(s, run) == nil || calls != 0 {
		t.Fatal("invalid plan wrote")
	}
	p = NewPlan(s, a, nil, "Alice")
	if err := p.Execute(s, run); err != nil {
		t.Fatal(err)
	}
	if p.Execute(s, run) == nil || calls != 1 {
		t.Fatal("replay")
	}
}

func TestPlanDiffAndBulk(t *testing.T) {
	s := New(Options{Profile: "p", Lookup: func(string) (string, bool) { return "destructive", true }})
	a := NewAction([]string{"jc", "users", "delete"}, []string{"id1", "id2"}, []byte(`[{"name":"wifi","value":"after"},{"name":"password","value":"secret"}]`))
	d := NewPlan(s, a, []byte(`[{"name":"wifi","value":"before"},{"name":"password","value":"oldsecret"}]`), "").Details()
	joined := strings.Join(d.Diff, "\n")
	if d.Phrase != "delete 2 users" || !strings.Contains(joined, "before") || !strings.Contains(joined, "after") || !strings.Contains(joined, "changed (hidden)") || strings.Contains(joined, "oldsecret") || strings.Contains(joined, `"secret"`) {
		t.Fatal(d.Phrase, joined)
	}
}

func TestPlanTargetsShowMultiwordNamesExactly(t *testing.T) {
	lookup := func(string) (string, bool) { return "destructive", true }
	s := New(Options{Profile: "p", OrgID: "org", Lookup: lookup})
	for _, name := range []string{"Offboard Contractor", "Zoë  Müller – 東京", "a, b"} {
		a := NewAction([]string{"jc", "recipe", "run"}, []string{name}, []byte(`{"x":1}`))
		d := NewPlan(s, a, nil, name).Details()
		if len(d.Targets) != 1 || d.Targets[0] != name || !strings.Contains(a.Preview, "Targets: "+name+"\n") {
			t.Fatalf("%q shown as %q / %s", name, d.Targets, a.Preview)
		}
		if want := strings.Join(strings.Fields(name), " "); d.Phrase != want {
			t.Fatalf("phrase %q, want %q", d.Phrase, want)
		}
	}
}

func TestSanitizeTargetsKeepsProtections(t *testing.T) {
	got := SanitizeTargets([]string{
		"--token", "next one",
		"Deploy password=S3CR3T now",
		"see https://u:S3CR3T@host/x?otp=S3CR3T ok",
		"bad https://u:S3C R3T@host/ ok",
		"--password S3CR3T tail",
		"esc \x1b]0;pwn\x07\x1b[31mred\x1b[0m line\nbreak",
	})
	joined := strings.Join(got, "|")
	if strings.Contains(joined, "S3CR3T") || strings.Contains(joined, "R3T") || strings.ContainsAny(joined, "\x1b\x07\n") || strings.Contains(joined, "pwn") {
		t.Fatal(got)
	}
	if got[0] != "--token" || got[1] != "next one" || got[5] != "--password [redacted] tail" {
		t.Fatal(got)
	}
}
