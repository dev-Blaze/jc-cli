package screen

import (
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// t51Session is a profile session over a manifest that classes every command
// mutating; role "" is a full admin, "read_only" may not write.
func t51Session(role string) *session.Session {
	return session.New(session.Options{Profile: "test", Role: role, Lookup: func(string) (string, bool) { return "mutating", true }})
}
