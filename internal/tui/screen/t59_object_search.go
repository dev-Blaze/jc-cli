package screen

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/fetch"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	tea "github.com/charmbracelet/bubbletea"
)

// ObjectSearchResult is a selectable, stable-ID destination. Labels are sanitized.
type ObjectSearchResult struct {
	Destination   Destination
	ResourceLabel string
}

// ObjectSearchMsg must be passed to Accept before displaying its results.
type ObjectSearchMsg struct {
	Generation int64
	Results    []ObjectSearchResult
	Err        error
}

// ObjectSearch owns the lifetime of the palette's debounced object requests.
// Its methods are called on the Bubble Tea update goroutine, not concurrently.
type ObjectSearch struct {
	fetcher    *fetch.Fetcher
	entries    []tui.ResourceEntry
	generation int64
	cancel     context.CancelFunc
}

func NewObjectSearch(f *fetch.Fetcher, entries []tui.ResourceEntry) *ObjectSearch {
	var searchable []tui.ResourceEntry
	var visit func([]tui.ResourceEntry)
	visit = func(es []tui.ResourceEntry) {
		for _, e := range es {
			if e.ClientType == tui.ClientV1 && e.SearchEndpoint != "" && len(e.SearchFields) > 0 && browsable(e) {
				searchable = append(searchable, e)
			}
			visit(e.SubMenu)
		}
	}
	visit(entries)
	return &ObjectSearch{fetcher: f, entries: searchable}
}

// ParseObjectSearch recognizes @term and singular or plural resource qualifiers.
func (s *ObjectSearch) ParseObjectSearch(query string) (term, resource string, ok bool) {
	q := strings.TrimSpace(query)
	if strings.HasPrefix(q, "@") {
		return strings.TrimSpace(q[1:]), "", true
	}
	parts := strings.SplitN(q, " ", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	qualifier := strings.ToLower(parts[0])
	for _, e := range s.entries {
		key := strings.ToLower(e.Key)
		if qualifier == key || qualifier+"s" == key {
			return strings.TrimSpace(parts[1]), e.Key, true
		}
	}
	return "", "", false
}

// Cancel invalidates even an already completed reply; call on close or query change.
func (s *ObjectSearch) Cancel() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.generation = fetch.NextGeneration()
}

// Start cancels the previous request and returns a debounced command, or nil for
// a non-object/empty query. Results are bounded to 20 per searchable resource.
func (s *ObjectSearch) Start(query string) tea.Cmd {
	s.Cancel()
	term, resource, ok := s.ParseObjectSearch(query)
	if !ok || term == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	s.cancel = cancel
	generation := s.generation
	entries := append([]tui.ResourceEntry(nil), s.entries...)
	f := s.fetcher
	return func() tea.Msg {
		timer := time.NewTimer(200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ObjectSearchMsg{Generation: generation, Err: ctx.Err()}
		case <-timer.C:
		}
		msg := ObjectSearchMsg{Generation: generation}
		if f == nil || f.NewV1Client == nil {
			msg.Err = errors.New("object search unavailable")
			return msg
		}
		client, err := f.NewV1Client()
		if err != nil {
			msg.Err = err
			return msg
		}
		for _, e := range entries {
			if resource != "" && e.Key != resource {
				continue
			}
			body := map[string]any{"searchFilter": map[string]any{"searchTerm": term, "fields": e.SearchFields}}
			page, err := client.SearchPage(ctx, e.SearchEndpoint, body, api.SearchOptions{Limit: 20}, "")
			if err != nil {
				msg.Err = errors.Join(msg.Err, err)
				if ctx.Err() != nil {
					break
				}
				continue
			}
			for i, row := range page.Rows {
				if i >= 20 {
					break
				}
				var data map[string]any
				if err := json.Unmarshal(row, &data); err != nil {
					msg.Err = errors.Join(msg.Err, err)
					continue
				}
				id := objectSearchString(data, "id", "_id")
				if id == "" {
					continue
				}
				label := objectSearchString(data, "username", "displayName", "hostname", "name", "email")
				if label == "" {
					label = id
				}
				d := Destination{Destination: session.Destination{Resource: e.Key, ID: id}, Label: safe(label)}
				if d.Validate() != nil {
					continue
				}
				msg.Results = append(msg.Results, ObjectSearchResult{Destination: d, ResourceLabel: safe(e.DisplayName)})
			}
		}
		return msg
	}
}

func objectSearchString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// Accept rejects stale, cancelled, and duplicate replies.
func (s *ObjectSearch) Accept(m ObjectSearchMsg) bool {
	if m.Generation != s.generation || s.cancel == nil {
		return false
	}
	s.cancel()
	s.cancel = nil
	return true
}
