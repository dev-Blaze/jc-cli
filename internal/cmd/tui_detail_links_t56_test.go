package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// T-5.6: `a` on Associations over the production adapters.

// A graph target: the picker lists applications, the plan is a bind, one POST.
func TestTUIDetailAddLinkBindsAnApplication(t *testing.T) {
	a := newE2E(t, "", "users", cU, "alice")
	a.key("tab")
	a.waitFor("User Groups")
	a.key("l") // Applications
	a.waitFor("a:add link")
	a.key("a")
	a.waitFor("Slack")
	a.idle()
	if w := a.srv.writes(); len(w) != 0 {
		t.Fatalf("wrote while picking: %+v", w)
	}
	a.key("enter")
	a.waitFor("y:confirm")
	if v := a.view(); !strings.Contains(v, "Add association: Applications") || strings.Contains(v, `Delete "alice"`) {
		t.Fatalf("review:\n%s", v)
	}
	a.key("y")
	a.waitFor("Add association alice: applied")
	a.idle()
	w := a.srv.writes()
	if len(w) != 1 || w[0].Method != http.MethodPost || w[0].Path != "/users/"+cU+"/associations" {
		t.Fatalf("writes = %+v", w)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil || body["op"] != "add" || body["type"] != "application" || body["id"] != cApp {
		t.Fatalf("body %q (%v)", w[0].Body, err)
	}
}

// Membership is not a graph link: a on a user's groups is add-to-group.
func TestTUIDetailAddLinkOnMembershipAddsToGroup(t *testing.T) {
	a := newE2E(t, "", "users", cU, "alice")
	a.key("tab")
	a.waitFor("User Groups")
	a.key("a")
	a.waitFor("Engineering")
	a.key("enter")
	a.waitFor("y:confirm")
	if v := a.view(); !strings.Contains(v, "Add to group: User Groups") || !strings.Contains(v, "groups add-member") {
		t.Fatalf("review:\n%s", v)
	}
	a.key("y")
	a.waitFor("Add to group alice: applied")
	a.idle()
	w := a.srv.writes()
	if len(w) != 1 || w[0].Path != "/usergroups/"+cG+"/members" {
		t.Fatalf("writes = %+v", w)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil || body["op"] != "add" || body["type"] != "user" || body["id"] != cU {
		t.Fatalf("body %q (%v)", w[0].Body, err)
	}
}

// A group's own members have no add here: it says where to add them and writes nothing.
func TestTUIDetailAddLinkOnGroupMembersIsExplained(t *testing.T) {
	a := newE2E(t, "", "user-groups", cG, "Engineering")
	a.key("tab")
	a.waitFor("Users")
	a.key("a")
	a.waitFor("Add members from")
	a.idle()
	if w := a.srv.writes(); len(w) != 0 {
		t.Fatalf("wrote: %+v", w)
	}
}

// read_only: a never opens a picker.
func TestTUIDetailAddLinkReadOnly(t *testing.T) {
	a := newE2E(t, "read_only", "users", cU, "alice")
	a.key("tab")
	a.waitFor("User Groups")
	a.key("l", "a")
	a.idle()
	if v := a.view(); strings.Contains(v, "a:add link") || strings.Contains(v, "Slack") && strings.Contains(v, "Pick") {
		t.Fatalf("read_only offers add:\n%s", v)
	}
	if w := a.srv.writes(); len(w) != 0 {
		t.Fatalf("wrote: %+v", w)
	}
}
