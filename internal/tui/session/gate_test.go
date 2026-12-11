package session

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okResp() *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}
}

func gatedV1(g *Gate, rt http.RoundTripper, built *int) func() (*api.V1Client, error) {
	return g.V1(func() (*api.V1Client, error) {
		*built++
		return &api.V1Client{Client: &api.Client{HTTP: &http.Client{Transport: rt}, BaseURL: "http://fake"}}, nil
	})
}

func TestGateFactoryAndRequestsAreRefusedAfterPause(t *testing.T) {
	g, built := NewGate(), 0
	rt := rtFunc(func(*http.Request) (*http.Response, error) { return okResp(), nil })
	f := gatedV1(g, rt, &built)
	c, err := f()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.HTTP.Get("http://fake/x")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if err := g.Pause(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := f(); err != ErrGateClosed || built != 1 {
		t.Fatalf("factory ran after pause: err=%v built=%d", err, built)
	}
	if _, err := c.HTTP.Get("http://fake/x"); err == nil || !strings.Contains(err.Error(), ErrGateClosed.Error()) {
		t.Fatalf("request after pause: %v", err)
	}
	g.Resume()
	if _, err := f(); err != nil {
		t.Fatalf("resume must reopen: %v", err)
	}
}

func TestGatePauseCancelsAndJoinsInFlightRequests(t *testing.T) {
	g, built := NewGate(), 0
	started, canceled := make(chan struct{}), make(chan struct{})
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		close(canceled)
		return nil, r.Context().Err()
	})
	c, _ := gatedV1(g, rt, &built)()
	var wg sync.WaitGroup
	wg.Add(1)
	var reqErr error
	go func() {
		defer wg.Done()
		_, reqErr = c.HTTP.Get("http://fake/slow")
	}()
	<-started
	if g.Active() != 1 {
		t.Fatalf("active = %d", g.Active())
	}
	if err := g.Pause(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("pause returned before the request saw its cancellation")
	}
	wg.Wait()
	if reqErr == nil || g.Active() != 0 {
		t.Fatalf("err=%v active=%d", reqErr, g.Active())
	}
}

func TestGatePauseFailsWhenWorkIgnoresCancellation(t *testing.T) {
	g, built := NewGate(), 0
	release, started := make(chan struct{}), make(chan struct{})
	rt := rtFunc(func(*http.Request) (*http.Response, error) {
		close(started)
		<-release // ignores the context
		return okResp(), nil
	})
	c, _ := gatedV1(g, rt, &built)()
	done := make(chan struct{})
	go func() {
		if r, err := c.HTTP.Get("http://fake/stuck"); err == nil {
			_ = r.Body.Close()
		}
		close(done)
	}()
	<-started
	err := g.Pause(50 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("pause must report work it could not stop: %v", err)
	}
	close(release)
	<-done
	g.Resume()
	if g.Active() != 0 {
		t.Fatal("work leaked")
	}
}

func TestGateBodyKeepsRequestTrackedUntilClosed(t *testing.T) {
	g, built := NewGate(), 0
	rt := rtFunc(func(*http.Request) (*http.Response, error) { return okResp(), nil })
	c, _ := gatedV1(g, rt, &built)()
	resp, err := c.HTTP.Get("http://fake/x")
	if err != nil {
		t.Fatal(err)
	}
	if g.Active() != 1 {
		t.Fatal("an unread body is still work")
	}
	_ = resp.Body.Close()
	_ = resp.Body.Close() // idempotent
	if g.Active() != 0 {
		t.Fatalf("active = %d", g.Active())
	}
}

func TestNilGateIsTransparent(t *testing.T) {
	var g *Gate
	ran := false
	if err := g.Do(func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatal("nil gate must run the work")
	}
	built := 0
	f := func() (*api.V1Client, error) { built++; return &api.V1Client{}, nil }
	if _, err := g.V1(f)(); err != nil || built != 1 {
		t.Fatal("nil gate must pass the factory through")
	}
}

func TestEpochsAreUnique(t *testing.T) {
	seen := map[uint64]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := NextEpoch()
			mu.Lock()
			defer mu.Unlock()
			if seen[e] || e == 0 {
				t.Errorf("epoch %d reused", e)
			}
			seen[e] = true
		}()
	}
	wg.Wait()
}

// A plan authorized in session A is useless in session B, even for the same action.
func TestAuthorizationCannotCrossSessions(t *testing.T) {
	look := func(string) (string, bool) { return "mutating", true }
	a := New(Options{Profile: "a", Lookup: look, Epoch: NextEpoch()})
	b := New(Options{Profile: "b", Lookup: look, Epoch: NextEpoch()})
	act := NewAction([]string{"jc", "users", "lock"}, []string{"u1"}, []byte(`{"id":"u1"}`))
	tok, err := a.Authorize(act)
	if err != nil {
		t.Fatal(err)
	}
	if err := tok.Consume(b, act); err == nil {
		t.Fatal("B consumed A's authorization")
	}
	if err := tok.Consume(a, act); err == nil {
		t.Fatal("a token that failed once must be burned")
	}
}

func TestWritesBlockedDeniesWritesAndHidesWriteKeys(t *testing.T) {
	look := func(string) (string, bool) { return "destructive", true }
	s := New(Options{Profile: "b", Lookup: look, WritesBlocked: "org is ambiguous"})
	act := NewAction([]string{"jc", "users", "delete"}, []string{"u1"}, []byte(`{}`))
	if err := s.Check(act); err == nil || !strings.Contains(err.Error(), "org is ambiguous") {
		t.Fatalf("check = %v", err)
	}
	if s.Writable() {
		t.Fatal("a blocked session is not writable")
	}
	if _, err := New(Options{Profile: "b", Lookup: func(string) (string, bool) { return "read-only", true }, WritesBlocked: "x"}).Authorize(NewAction([]string{"jc", "users", "list"}, nil, nil)); err != nil {
		t.Fatalf("reads stay allowed: %v", err)
	}
}
