package style

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Every glyph of the inventory has an ASCII cell, and a fold never changes a
// width: the shell can apply it to a finished frame without breaking its fit.
func TestT71FoldCoversTheInventoryOneCellEach(t *testing.T) {
	f, err := os.Open("GLYPHS.md")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	s := bufio.NewScanner(f)
	for s.Scan() {
		cols := strings.Split(s.Text(), "|")
		if len(cols) < 5 {
			continue
		}
		glyph, code := strings.TrimSpace(cols[1]), strings.TrimSpace(cols[2])
		r, _ := utf8.DecodeRuneInString(glyph)
		if utf8.RuneCountInString(glyph) != 1 || code != fmt.Sprintf("U+%04X", r) {
			continue
		}
		n++
		a, ok := asciiFold[r]
		switch {
		case !ok:
			t.Errorf("inventory glyph %q (%s) has no ASCII fold", glyph, code)
		case a >= 0x80:
			t.Errorf("fold of %q is not ASCII: %q", glyph, a)
		case ansi.StringWidth(string(r)) != ansi.StringWidth(string(a)):
			t.Errorf("fold of %q changes the cell width", glyph)
		}
	}
	if n < 40 {
		t.Fatalf("read only %d inventory glyphs", n)
	}
	for r := range asciiFold {
		if !strings.Contains(readFile(t, "GLYPHS.md"), fmt.Sprintf("U+%04X", r)) {
			t.Errorf("fold map has %q, which GLYPHS.md does not inventory", r)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestT71FoldLeavesDataAndStylingAlone(t *testing.T) {
	in := "\x1b[38;2;1;2;3m李小龍 Bruce🥋 ─ · … ▌\x1b[0m"
	want := "\x1b[38;2;1;2;3m李小龍 Bruce🥋 - | ~ >\x1b[0m"
	if got := FoldASCII(in); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
