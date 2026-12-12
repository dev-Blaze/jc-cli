package session

import (
	"strings"
	"testing"
)

// A plan names its targets as given: a name with spaces, a name that looks like
// a flag, and a name that follows one are all shown, and only secrets in a URL
// target are hidden.
func TestT71PlanTargetsAreNotArgv(t *testing.T) {
	got := SanitizeTargets([]string{
		"Offboard Contractor", "--token", "next target", "https://user:pw@example.com/x?api_key=SEKRET&a=1",
		"ev\x1b]2;PWN\x07il\u202e name",
	})
	if got[0] != "Offboard Contractor" || got[1] != "--token" || got[2] != "next target" {
		t.Fatalf("names must show as typed: %q", got)
	}
	if strings.Contains(got[3], "pw") || strings.Contains(got[3], "SEKRET") || !strings.Contains(got[3], "example.com") {
		t.Fatalf("URL target not cleaned: %q", got[3])
	}
	if strings.ContainsAny(got[4], "\x1b\x07\u202e") || !strings.Contains(got[4], "evil name") {
		t.Fatalf("control text not stripped: %q", got[4])
	}
}

func TestT71PlanDetailsShowANamedTarget(t *testing.T) {
	s := New(Options{Profile: "p", Lookup: func(string) (string, bool) { return "destructive", true }})
	a := NewAction([]string{"jc", "workflows", "delete"}, []string{"Offboard Contractor"}, []byte(`{}`))
	d := NewPlan(s, a, nil, "Offboard Contractor").Details()
	if len(d.Targets) != 1 || d.Targets[0] != "Offboard Contractor" {
		t.Fatalf("Target = %q, want the name", d.Targets)
	}
}
