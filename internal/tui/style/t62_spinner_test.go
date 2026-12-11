package style

import (
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
)

func TestT62PlainSpinnerIsStaticAndNeverTicks(t *testing.T) {
	defer SetPlain(false)
	sp := spinner.New()
	sp.Spinner = PlainSpinner(spinner.Dot)

	SetPlain(false)
	if len(spinner.Dot.Frames) < 2 || SpinTick(sp) == nil || len(PlainSpinner(spinner.Dot).Frames) != len(spinner.Dot.Frames) {
		t.Fatal("styled mode must animate")
	}

	SetPlain(true)
	if got := PlainSpinner(spinner.Dot); len(got.Frames) != 1 || got.Frames[0] != "*" {
		t.Fatalf("plain frames = %q, want one static glyph", got.Frames)
	}
	if SpinTick(sp) != nil {
		t.Fatal("plain mode must not start a tick")
	}
}
