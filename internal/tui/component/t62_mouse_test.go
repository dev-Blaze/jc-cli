package component

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

func TestT62PickListWheelAndClickOnScrolledList(t *testing.T) {
	p := newPol()
	p.Width, p.Height = 40, 10
	p.SetItems(polItems(40)) // 8 headings between the rows
	p.View()
	// Wheel down far enough that the window has scrolled.
	for i := 0; i < 6; i++ {
		p.Wheel(3)
		p.View()
	}
	if p.table.Offset == 0 {
		t.Fatal("the list did not scroll")
	}
	if _, ok := p.Selected(); !ok {
		t.Fatal("wheel left the cursor on a heading")
	}
	start := sel(p)
	clicked := 0
	for y, l := range strings.Split(p.View(), "\n") {
		before := sel(p)
		ok := p.SelectAt(0, y)
		heading := strings.Contains(l, "Group ")
		chrome := y < 2 // table header and its rule
		switch {
		case (heading || chrome) && ok:
			t.Fatalf("line %d %q selected something", y, l)
		case !heading && !chrome && !ok:
			t.Fatalf("row line %d %q not selectable", y, l)
		case ok:
			clicked++
			if it, _ := p.Selected(); !strings.Contains(l, it.Name) {
				t.Fatalf("clicked %q but selected %s", l, it.Name)
			}
		case sel(p) != before:
			t.Fatalf("a miss moved the cursor on line %d", y)
		}
	}
	if clicked < 5 {
		t.Fatalf("only %d clickable lines (start %s)", clicked, start)
	}
	// Outside the list, and off its width.
	if p.SelectAt(-1, 3) || p.SelectAt(40, 3) || p.SelectAt(0, 99) {
		t.Fatal("selected outside the view")
	}
	// Wheel up from the top stays put; down from the bottom stays on the last row.
	p.Wheel(-1000)
	if sel(p) != "id000" {
		t.Fatalf("top: %s", sel(p))
	}
	p.Wheel(1000)
	if sel(p) != "id039" {
		t.Fatalf("bottom: %s", sel(p))
	}
}

func TestT62PickListMouseInertWhenNotShowingRows(t *testing.T) {
	p := newPol()
	p.SetItems(polItems(10))
	p.Loading = true
	p.View()
	if p.SelectAt(0, 3) {
		t.Fatal("selected while loading")
	}
	before := sel(p)
	p.Wheel(3)
	p.Loading = false
	if sel(p) != before {
		t.Fatal("wheel moved a loading list")
	}
	p.Err = fmt.Errorf("boom")
	if p.SelectAt(0, 3) {
		t.Fatal("selected an error panel")
	}
	p.Err = nil
	p.SetItems(nil)
	p.View()
	p.Wheel(3) // empty: no panic
	if p.SelectAt(0, 3) {
		t.Fatal("selected an empty list")
	}
}

func TestT62TableSelectAtUsesOffset(t *testing.T) {
	tb := Table{Columns: []string{"name"}, Width: 30, Height: 5}
	for i := 0; i < 20; i++ {
		tb.Rows = append(tb.Rows, json.RawMessage(fmt.Sprintf(`{"name":"row%02d"}`, i)))
	}
	tb.MoveCursor(12) // scrolls
	lines := strings.Split(tb.View(), "\n")
	for y, l := range lines {
		ok := tb.SelectAt(0, y)
		if y < 2 {
			if ok {
				t.Fatalf("header line %d selected", y)
			}
			continue
		}
		if !ok || !strings.Contains(l, fmt.Sprintf("row%02d", tb.Cursor)) {
			t.Fatalf("line %d %q selected row %d (ok=%v)", y, l, tb.Cursor, ok)
		}
	}
	if tb.SelectAt(0, 2+5) || tb.SelectAt(30, 2) {
		t.Fatal("selected below the visible rows or past the width")
	}
}

func TestT62LoadingIsStaticInPlainMode(t *testing.T) {
	style.SetPlain(true)
	t.Cleanup(func() { style.SetPlain(false) })
	a := Loading{Width: 40, Height: 6, Noun: "users", Frame: 0}.View()
	b := Loading{Width: 40, Height: 6, Noun: "users", Frame: 5}.View()
	if a != b || !strings.Contains(a, "Loading users") {
		t.Fatalf("plain loading animates or lost its text:\n%s\n---\n%s", a, b)
	}
}
