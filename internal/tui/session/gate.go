package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheJumpCloud/jc-cli/internal/api"
)

var epochCounter atomic.Uint64

// NextEpoch returns a process-unique session epoch. The shell scopes every
// frame, timer and flash with it, and session.Options.Epoch carries the same
// number, so there is one epoch per session and none is ever reused.
func NextEpoch() uint64 { return epochCounter.Add(1) }

// ErrGateClosed is returned for work that starts after the gate stopped.
var ErrGateClosed = errors.New("session is shutting down: request refused")

// Gate tracks the work of one session that reads process-global configuration:
// building an API client, and every HTTP request a gated client sends. A
// profile switch changes that configuration, so before it does the gate stops
// new work, cancels what runs and waits for it to end (Pause). If the work
// cannot be stopped, Pause fails and the switch is refused.
//
// shortcut: only gated clients and factories are tracked. A tea.Cmd that reads
// config without going through one (the AI explain request after its client is
// built, a timer) is not joined; none of them reads identity config after it
// starts. Extend Gate.Do around any new direct config read in a Cmd.
type Gate struct {
	mu      sync.Mutex
	paused  bool
	n       int
	next    uint64
	cancels map[uint64]context.CancelFunc
	idle    chan struct{}
}

func NewGate() *Gate { return &Gate{cancels: map[uint64]context.CancelFunc{}} }

// enter registers one unit of work. The returned release must be called once.
func (g *Gate) enter(ctx context.Context) (context.Context, func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		return nil, nil, ErrGateClosed
	}
	g.n++
	g.next++
	id := g.next
	ctx, cancel := context.WithCancel(ctx)
	g.cancels[id] = cancel
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			cancel()
			g.mu.Lock()
			delete(g.cancels, id)
			g.n--
			if g.n == 0 && g.idle != nil {
				close(g.idle)
				g.idle = nil
			}
			g.mu.Unlock()
		})
	}, nil
}

// Do runs fn as tracked work, or returns ErrGateClosed. A nil gate runs fn.
func (g *Gate) Do(fn func() error) error {
	if g == nil {
		return fn()
	}
	_, release, err := g.enter(context.Background())
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// Active is the number of tracked units still running.
func (g *Gate) Active() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n
}

// Pause stops new work, cancels running work and waits up to timeout for it to
// end. On error the gate stays paused; call Resume to keep using the session.
func (g *Gate) Pause(timeout time.Duration) error {
	g.mu.Lock()
	g.paused = true
	for _, cancel := range g.cancels {
		cancel()
	}
	if g.n == 0 {
		g.mu.Unlock()
		return nil
	}
	if g.idle == nil {
		g.idle = make(chan struct{})
	}
	idle, left := g.idle, g.n
	g.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-time.After(timeout):
		g.mu.Lock()
		left = g.n
		g.mu.Unlock()
		return fmt.Errorf("%d request(s) did not stop within %s", left, timeout)
	}
}

// Resume reopens a gate that Pause stopped, after a refused switch.
func (g *Gate) Resume() {
	g.mu.Lock()
	g.paused = false
	g.mu.Unlock()
}

type gateTransport struct {
	g    *Gate
	base http.RoundTripper
}

func (t *gateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, release, err := t.g.enter(req.Context())
	if err != nil {
		return nil, err
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		release()
		return nil, err
	}
	resp.Body = &gateBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

type gateBody struct {
	io.ReadCloser
	release func()
}

func (b *gateBody) Close() error { defer b.release(); return b.ReadCloser.Close() }

func (g *Gate) wrap(c *api.Client) {
	if g == nil || c == nil || c.HTTP == nil {
		return
	}
	h := *c.HTTP
	h.Transport = &gateTransport{g: g, base: h.Transport}
	c.HTTP = &h
}

// V1 returns a factory that builds the client as tracked work and tracks its requests.
func (g *Gate) V1(f func() (*api.V1Client, error)) func() (*api.V1Client, error) {
	if g == nil || f == nil {
		return f
	}
	return func() (c *api.V1Client, err error) {
		if err = g.Do(func() (e error) { c, e = f(); return }); err == nil && c != nil {
			g.wrap(c.Client)
		}
		return
	}
}

// V2 is V1 for the v2 client.
func (g *Gate) V2(f func() (*api.V2Client, error)) func() (*api.V2Client, error) {
	if g == nil || f == nil {
		return f
	}
	return func() (c *api.V2Client, err error) {
		if err = g.Do(func() (e error) { c, e = f(); return }); err == nil && c != nil {
			g.wrap(c.Client)
		}
		return
	}
}

// Insights is V1 for the Directory Insights client.
func (g *Gate) Insights(f func() (*api.InsightsClient, error)) func() (*api.InsightsClient, error) {
	if g == nil || f == nil {
		return f
	}
	return func() (c *api.InsightsClient, err error) {
		if err = g.Do(func() (e error) { c, e = f(); return }); err == nil && c != nil {
			g.wrap(c.Client)
		}
		return
	}
}
