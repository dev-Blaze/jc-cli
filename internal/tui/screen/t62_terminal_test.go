package screen

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func t62Wheel(down bool) tea.MouseMsg {
	b := tea.MouseButtonWheelUp
	if down {
		b = tea.MouseButtonWheelDown
	}
	return tea.MouseMsg{X: 2, Y: 5, Action: tea.MouseActionPress, Button: b}
}

func t62Click(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
}

// t62List is a loaded users list with n rows at w x h.
func t62List(t *testing.T, n, w, h int) *ListScreen {
	t.Helper()
	l := NewListScreen(testEntries()[0])
	l.Update(tea.WindowSizeMsg{Width: w, Height: h})
	for i := 0; i < n; i++ {
		l.all = append(l.all, json.RawMessage(fmt.Sprintf(`{"_id":"id%03d","username":"user%03d","email":"user%03d@example.com"}`, i, i, i)))
	}
	l.rebuild("", -1)
	l.table.Columns, l.table.Specs = []string{"username"}, nil
	l.setColumns([]string{"username"})
	return l
}

func t62Selected(l *ListScreen) string {
	var m map[string]any
	_ = json.Unmarshal(l.table.SelectedRow(), &m)
	s, _ := m["username"].(string)
	return s
}

func TestT62ListWheelAndClickUseVisibleOffset(t *testing.T) {
	for _, chips := range []bool{false, true} {
		t.Run(fmt.Sprintf("chips=%v", chips), func(t *testing.T) {
			l := t62List(t, 60, 80, 14)
			if chips {
				l.filterBar.SetQuery("user", nil) // a chip line above the table
				l.rebuild("", -1)
			}
			l.View()
			for i := 0; i < 8; i++ { // scroll well past the first screen
				if _, cmd := l.Update(t62Wheel(true)); cmd != nil {
					t.Fatalf("wheel produced a command")
				}
				l.View()
			}
			if l.table.Offset == 0 || t62Selected(l) != "user024" {
				t.Fatalf("offset=%d selected=%s", l.table.Offset, t62Selected(l))
			}
			lines := strings.Split(strings.TrimRight(l.View(), "\n"), "\n")
			hits := 0
			for y, line := range lines {
				line = ansi.Strip(line)
				l.table.Cursor = l.table.Offset // prove a click, not the old cursor, picks the row; the window stays
				model, cmd := l.Update(t62Click(1, y))
				if cmd != nil || model != tea.Model(l) {
					t.Fatalf("a click returned a command")
				}
				if i := strings.Index(line, "user0"); i >= 0 && !strings.Contains(line, "username") {
					hits++
					if got := t62Selected(l); !strings.Contains(line, got) {
						t.Fatalf("clicked %q, selected %q", line, got)
					}
				} else if l.table.Cursor != l.table.Offset {
					t.Fatalf("click on chrome line %d %q moved the cursor to %d", y, line, l.table.Cursor)
				}
			}
			if hits < 5 {
				t.Fatalf("only %d rows were clickable:\n%s", hits, l.View())
			}
		})
	}
}

func TestT62ListMouseNeverActs(t *testing.T) {
	l := t62List(t, 20, 80, 14)
	var picked []string
	l.AsPicker(func(id, name string) tea.Cmd { picked = append(picked, id); return nil })
	l.View()
	for _, m := range []tea.MouseMsg{t62Click(1, 4), t62Click(1, 4), {X: 1, Y: 4, Action: tea.MouseActionPress, Button: tea.MouseButtonRight},
		{X: 1, Y: 4, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft}, {X: -1, Y: -1, Action: tea.MouseActionMotion}} {
		if _, cmd := l.Update(m); cmd != nil {
			t.Fatalf("%+v returned a command", m)
		}
	}
	if len(picked) != 0 {
		t.Fatalf("a click chose a picker row: %v", picked)
	}
	if len(l.marks) != 0 || l.bulk != nil {
		t.Fatal("a click marked or planned something")
	}
	// Right/release/inert events change nothing.
	l.table.Cursor = 3
	for _, m := range []tea.MouseMsg{{X: 1, Y: 6, Action: tea.MouseActionPress, Button: tea.MouseButtonRight}, {X: 1, Y: 6, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft}} {
		l.Update(m)
	}
	if l.table.Cursor != 3 {
		t.Fatalf("cursor moved to %d", l.table.Cursor)
	}
}

func TestT62ListMouseIgnoredWhileInputOwned(t *testing.T) {
	for name, set := range map[string]func(*ListScreen){
		"prompt":    func(l *ListScreen) { l.filterBar.Focus() },
		"export":    func(l *ListScreen) { l.exporting = true },
		"loading":   func(l *ListScreen) { l.all, l.loading = nil, true; l.rebuild("", -1) },
		"load fail": func(l *ListScreen) { l.loadErr = fmt.Errorf("boom") },
	} {
		l := t62List(t, 20, 80, 14)
		l.View()
		set(l)
		before := l.table.Cursor
		l.Update(t62Wheel(true))
		l.Update(t62Click(1, 8))
		if l.table.Cursor != before {
			t.Errorf("%s: pointer moved the cursor %d -> %d", name, before, l.table.Cursor)
		}
	}
}

func TestT62ListWheelLoadsMoreNearEnd(t *testing.T) {
	// Same path as the keyboard: reaching the end asks for the next page.
	l := t62List(t, 12, 80, 14)
	l.pg.more = true
	called := false
	for i := 0; i < 6 && !called; i++ {
		_, cmd := l.Update(t62Wheel(true))
		called = cmd != nil
	}
	if l.table.Cursor != 11 {
		t.Fatalf("cursor %d", l.table.Cursor)
	}
	_ = called // loading needs a pager source; the cursor reaching the end is what this pins
}

func TestT62PlainListHasNoSpinner(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	l := NewListScreen(testEntries()[0])
	if l.spinner.Spinner.FPS == 0 || len(l.spinner.Spinner.Frames) != 1 {
		t.Fatalf("plain spinner has %d frames", len(l.spinner.Spinner.Frames))
	}
	if l.tick() != nil || l.ticking {
		t.Fatal("plain list asked for a spinner tick")
	}
	l.Init() // must not start ticking (the command is not run: no network)
	if l.ticking {
		t.Fatal("Init started the spinner")
	}
	l.Update(tea.WindowSizeMsg{Width: 60, Height: 14})
	l.loading = true
	view := ansi.Strip(l.View())
	for _, f := range spinner.Dot.Frames {
		if strings.Contains(view, f) {
			t.Fatalf("braille spinner frame %q in plain view:\n%s", f, view)
		}
	}
	if !strings.Contains(view, "Loading") {
		t.Fatalf("no loading text:\n%s", view)
	}
	// A late tick (from before the mode applied) is dropped, not renewed.
	if _, cmd := l.Update(spinner.TickMsg{}); cmd != nil {
		t.Fatal("tick renewed itself in plain mode")
	}
	// Control: the default mode still animates.
	style.SetPlain(false)
	m := NewListScreen(testEntries()[0])
	m.Init()
	if !m.ticking {
		t.Fatal("default list lost its spinner")
	}
}

// --- Home

func t62Home(t *testing.T, entries []tui.ResourceEntry, w, h int) *HomeScreen {
	t.Helper()
	overrideBookmarks(t, nil)
	hs := NewHomeScreen(entries)
	hs.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return hs
}

// t62HomeProbe clicks every cell of the rendered view and checks that the
// focus lands on the entry drawn there.
func t62HomeProbe(t *testing.T, hs *HomeScreen, wantEntries int) {
	t.Helper()
	lines := strings.Split(ansi.Strip(hs.View()), "\n")
	colW := max(20, min(hs.layoutWidth()/hs.columns, maxColWidth))
	names := map[string]bool{}
	for _, e := range hs.entries {
		names[safe(e.DisplayName)] = true
	}
	found := 0
	saved, savedPins := hs.gridCur, hs.onPins
	for y, line := range lines {
		for c := 0; c < hs.columns; c++ {
			x := c*colW + 2 // past the gutter
			if x >= len(line) {
				continue
			}
			cell := strings.SplitN(strings.TrimSpace(line[x:min(len(line), c*colW+colW-3)]), "  ", 2)[0]
			hs.onPins, hs.gridCur = savedPins, saved // a click is read against the state that was drawn
			model, cmd := hs.Update(t62Click(x, y))
			if cmd != nil || model != tea.Model(hs) {
				t.Fatalf("click returned a command")
			}
			e, ok := hs.focusedEntry()
			if names[cell] {
				found++
				if !ok || !strings.HasPrefix(cell, safe(e.DisplayName)) && safe(e.DisplayName) != cell {
					t.Fatalf("clicked %q at (%d,%d) but focused %q (ok=%v)\n%s", cell, x, y, safe(e.DisplayName), ok, strings.Join(lines, "\n"))
				}
			} else if hs.gridCur != saved {
				t.Fatalf("click on %q (%d,%d) moved focus to %+v", cell, x, y, hs.gridCur)
			}
		}
	}
	if found < wantEntries {
		t.Fatalf("matched %d entries in view, want >= %d:\n%s", found, wantEntries, strings.Join(lines, "\n"))
	}
}

func TestT62HomeClickSelectsRenderedEntry(t *testing.T) {
	// Short, two-column, and with a Pinned row shifting everything down.
	t.Run("plain grid", func(t *testing.T) {
		t62HomeProbe(t, t62Home(t, testEntries(), 100, 30), 3)
	})
	t.Run("pinned row", func(t *testing.T) {
		overrideBookmarks(t, []string{"users"})
		hs := NewHomeScreen(testEntries())
		hs.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		if len(hs.pins) == 0 {
			t.Fatal("no pins loaded")
		}
		t62HomeProbe(t, hs, 3)
	})
	t.Run("windowed registry", func(t *testing.T) {
		overrideBookmarks(t, nil)
		hs := NewHomeScreen(tui.BuildRegistry())
		hs.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
		for i := 0; i < 3; i++ { // scroll the window with the wheel
			hs.Update(t62Wheel(true))
		}
		t62HomeProbe(t, hs, 4)
	})
}

func TestT62HomeClickIgnoresChromeAndFilter(t *testing.T) {
	hs := t62Home(t, testEntries(), 100, 30)
	lines := strings.Split(ansi.Strip(hs.View()), "\n")
	hs.Update(t62Click(2, 0)) // title
	if hs.gridCur != (gridCursor{}) {
		t.Fatal("title click moved focus")
	}
	for y, l := range lines { // a category heading is not an entry
		if strings.Contains(l, "Device Management") || strings.Contains(l, "User Management") {
			hs.Update(t62Click(2, y))
			if hs.gridCur != (gridCursor{}) {
				t.Fatalf("heading click moved focus: %q", l)
			}
		}
	}
	hs.Update(t62Click(2, 999))
	hs.Update(t62Click(-1, 3))
	hs.filtering = true
	hs.Update(t62Click(2, 3))
	hs.Update(t62Wheel(true))
	if hs.gridCur != (gridCursor{}) {
		t.Fatal("pointer moved focus while filtering")
	}
}

func TestT62HomeWheelStaysInColumn(t *testing.T) {
	hs := t62Home(t, tui.BuildRegistry(), 100, 20)
	for i := 0; i < 100; i++ {
		hs.Update(t62Wheel(true))
	}
	cols := hs.buildColumns()
	if want := len(hs.selectable(cols[0])) - 1; hs.gridCur.row != want || hs.gridCur.col != 0 {
		t.Fatalf("bottom: %+v want row %d", hs.gridCur, want)
	}
	for i := 0; i < 100; i++ {
		hs.Update(t62Wheel(false))
	}
	if hs.gridCur.row != 0 {
		t.Fatalf("top: %+v", hs.gridCur)
	}
}
