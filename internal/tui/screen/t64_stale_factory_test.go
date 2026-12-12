package screen

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/ask"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

type t64RT func(*http.Request) (*http.Response, error)

func (f t64RT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// run executes a command and every command inside its batches.
func t64Run(c tea.Cmd) {
	if c == nil {
		return
	}
	if b, ok := c().(tea.BatchMsg); ok {
		for _, x := range b {
			t64Run(x)
		}
	}
}

// T-6.4 N1: a command made under session A holds A's gated factories. Run after
// A has ended, even after session B has replaced the package factories, it must
// not build a client at all; a command made under B builds one (the control).
func TestT64StaleCommandsKeepTheirOwnSessionFactories(t *testing.T) {
	var built atomic.Int32
	fake := func() *api.Client {
		built.Add(1)
		return &api.Client{BaseURL: "http://fake", HTTP: &http.Client{Transport: t64RT(func(*http.Request) (*http.Response, error) { return nil, errors.New("fake transport") })}}
	}
	// The startup factories are fakes for the whole test; nothing reaches config or the network.
	var undo []func()
	for i := range v1Slots {
		s := &v1Slots[i]
		old := s.orig
		s.orig = func() (*api.V1Client, error) { return &api.V1Client{Client: fake()}, nil }
		undo = append(undo, func() { s.orig = old })
	}
	for i := range v2Slots {
		s := &v2Slots[i]
		old := s.orig
		s.orig = func() (*api.V2Client, error) { return &api.V2Client{Client: fake()}, nil }
		undo = append(undo, func() { s.orig = old })
	}
	oldAsk := askOrig
	askOrig = func() (ask.Client, error) { built.Add(1); return nil, errors.New("fake ask") }
	undo = append(undo, func() { askOrig = oldAsk })
	t.Cleanup(func() {
		for _, u := range undo {
			u()
		}
		newAskClientFunc = oldAsk
	})

	screens := map[string]func() tea.Cmd{
		"directories":    func() tea.Cmd { return NewDirectoriesListScreen().Init() },
		"patch list":     func() tea.Cmd { return NewPatchPoliciesListScreen().Init() },
		"patch detail":   func() tea.Cmd { return NewPatchPolicyDetailScreen(patchPolicyRow{}).Init() },
		"windows list":   func() tea.Cmd { return NewWindowsMDMPoliciesListScreen().Init() },
		"device setting": func() tea.Cmd { return NewDeviceSettingsScreen().Init() },
		"password":       func() tea.Cmd { return NewPasswordPolicyScreen().Init() },
		"mfa":            func() tea.Cmd { return NewMFAOverviewScreen().Init() },
	}
	for name, mk := range screens {
		t.Run(name, func(t *testing.T) {
			a, b := session.NewGate(), session.NewGate()
			restoreA := GateClients(a)
			stale := mk() // made in A
			if err := a.Pause(time.Second); err != nil {
				t.Fatal(err)
			}
			restoreB := GateClients(b) // B's factories are now the package's
			defer restoreB()
			defer restoreA()

			built.Store(0)
			t64Run(stale)
			if n := built.Load(); n != 0 {
				t.Fatalf("A's stale command built %d client(s) under B", n)
			}
			t64Run(mk()) // control: made in B
			if built.Load() == 0 {
				t.Fatal("control: B's own command built no client; the check proves nothing")
			}
		})
	}

	t.Run("explain (ask client)", func(t *testing.T) {
		a, b := session.NewGate(), session.NewGate()
		restoreA := GateClients(a)
		e := NewEventDetailScreen(nil)
		staleCmd := e.triggerExplain() // made in A
		if err := a.Pause(time.Second); err != nil {
			t.Fatal(err)
		}
		restoreB := GateClients(b)
		defer restoreB()
		defer restoreA()
		built.Store(0)
		t64Run(staleCmd)
		if n := built.Load(); n != 0 {
			t.Fatalf("A's stale explain built %d client(s) under B", n)
		}
		t64Run(NewEventDetailScreen(nil).triggerExplain())
		if built.Load() == 0 {
			t.Fatal("control: B's own explain built no client")
		}
	})
}
