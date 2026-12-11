package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type DashboardScreen struct{ mockScreen }

func TestT59DashboardDoesNotDuplicate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	d := &DashboardScreen{}
	a := NewApp(d)
	a.Update(PushScreenMsg{Screen: &DashboardScreen{}})
	if a.nav.Depth() != 1 || a.nav.Current() != d {
		t.Fatal("duplicate dashboard was pushed")
	}
}

func TestT59IntentLeaveBackstop(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, msg := range []tea.Msg{PopScreenMsg{}, ReplaceScreenMsg{Screen: &mockScreen{}}} {
		a := NewApp(&mockScreen{})
		s := &t31Screen{busy: true}
		a.Update(PushScreenMsg{Screen: s})
		cmd := a.update(routedMsg{scope: a.currentScope(), msg: msg, intent: true}, FrameScope{})
		if cmd == nil || a.nav.Current() != s {
			t.Fatal("intent bypassed busy guard")
		}
	}
}

func TestT59HomeLeaveBackstop(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, s := range []*t31Screen{{busy: true}, {dirty: true}} {
		a := NewApp(&mockScreen{})
		a.Update(PushScreenMsg{Screen: s})
		cmd := a.update(homeMsg{}, FrameScope{})
		if cmd == nil || a.nav.Current() != s {
			t.Fatal("home bypassed leave guard")
		}
	}
}
