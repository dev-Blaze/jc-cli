package screen

import (
	"strings"
	"testing"
)

const w7Marker = "S3CRETW7"

// W7 R5 follow-ups: nothing planted in these shapes reaches a recipe review.
func TestW7RedactedCommandHidesURLQueriesAndAttachedFlagsAfterBooleans(t *testing.T) {
	for _, toks := range [][]string{
		{"api", "get", "/x?api_key=" + w7Marker},
		{"api", "get", "/x?sig=" + w7Marker + "&limit=5"},
		{"api", "get", "/x?limit=5&zz=" + w7Marker + "#" + w7Marker},
		{"api", "get", "/x?" + w7Marker},
		{"api", "get", "/x#access_token=" + w7Marker},
		{"api", "get", "--url=https://u:" + w7Marker + "@h.example/x?q=" + w7Marker},
		{"api", "get", "https://h.example/a?b[?c=" + w7Marker},
		// attached body flags right after boolean flags
		{"api", "post", "/x", "-t", "-d" + w7Marker},
		{"api", "post", "/x", "--force", "-vd", w7Marker},
		{"api", "post", "/x", "-q", "-fd" + w7Marker, "--all"},
		{"api", "post", "/x", "--all", "-d", "-" + w7Marker},
		{"api", "post", "/x", "-t", "-dd" + w7Marker},
	} {
		if got := redactedCommand(toks); strings.Contains(got, w7Marker) {
			t.Errorf("%q -> %s", toks, got)
		}
	}
}

func TestW7RedactedCommandKeepsReadableShapes(t *testing.T) {
	for _, c := range []struct {
		toks []string
		want string
	}{
		{[]string{"devices", "list", "--sort", "-lastContact"}, "devices list --sort -lastContact"},
		{[]string{"devices", "list", "-t", "--sort", "-lastContact", "--limit", "5"}, "devices list -t --sort -lastContact --limit 5"},
		{[]string{"devices", "list", "--limit", "-1"}, "devices list --limit -1"},
		{[]string{"users", "list", "--query", "[?activated==true].{n:username}"}, "users list --query [?activated==true].{n:username}"},
		{[]string{"api", "get", "/x?limit=5"}, "api get /x?limit=[redacted]"},
		{[]string{"users", "get", "bob", "--fields", "username"}, "users get bob --fields username"},
	} {
		got := redactedCommand(c.toks)
		if got != c.want {
			t.Errorf("%q -> %q, want %q", c.toks, got, c.want)
		}
	}
}
