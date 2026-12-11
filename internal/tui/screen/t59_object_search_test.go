package screen

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
)

func TestT59ObjectSearch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body struct {
			SearchFilter struct {
				SearchTerm string   `json:"searchTerm"`
				Fields     []string `json:"fields"`
			} `json:"searchFilter"`
			Limit int `json:"limit"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.SearchFilter.SearchTerm != "alice" || len(body.SearchFilter.Fields) != 1 || body.Limit != 20 {
			t.Errorf("unexpected search body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"_id":"abc","username":"alice"}],"totalCount":1}`))
	}))
	defer server.Close()
	f := fetch.NewFetcher()
	f.NewV1Client = func() (*api.V1Client, error) {
		c := &api.V1Client{Client: &api.Client{BaseURL: server.URL, HTTP: server.Client()}}
		return c, nil
	}
	entries := []tui.ResourceEntry{{Key: "users", DisplayName: "Users", ClientType: tui.ClientV1, SearchEndpoint: "/search/systemusers", SearchFields: []string{"username"}}}
	s := NewObjectSearch(f, entries)
	if term, key, ok := s.ParseObjectSearch("user alice"); !ok || term != "alice" || key != "users" {
		t.Fatal(term, key, ok)
	}
	old := s.Start("@old")
	current := s.Start("@alice")
	stale := old().(ObjectSearchMsg)
	if s.Accept(stale) {
		t.Fatal("accepted stale reply")
	}
	result := current().(ObjectSearchMsg)
	if !s.Accept(result) || result.Err != nil || len(result.Results) != 1 || result.Results[0].Destination.ID != "abc" {
		t.Fatalf("bad result: %+v", result)
	}
	if s.Accept(result) || requests != 1 {
		t.Fatalf("duplicate accepted or requests=%d", requests)
	}
	if s.Start("@") != nil {
		t.Fatal("empty search started")
	}
	s.Cancel()
}
