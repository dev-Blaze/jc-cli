package screen

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// t53Pager is a measured scroll body: it wraps by cell width, shows at most h
// lines (one of them the position line when the body overflows) and owns the
// scroll keys. src returns the logical lines; they may already be styled.
type t53Pager struct {
	off  int
	w, h int
	src  func() []string
}

func (p *t53Pager) resize(w, h int) { p.w, p.h = w, h }

// t53Flat splits lines that carry their own line breaks (a styled heading can
// render as two rows), so every entry is exactly one terminal row.
func t53Flat(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, strings.Split(l, "\n")...)
	}
	return out
}

func (p *t53Pager) wrapped() []string {
	var out []string
	for _, l := range t53Flat(p.src()) {
		if p.w <= 0 {
			out = append(out, l)
			continue
		}
		out = append(out, wrapCells(l, p.w)...)
	}
	return out
}

func (p *t53Pager) budget() int {
	if p.h > 0 {
		return p.h
	}
	return defaultWindowBudget
}

// body is the number of body lines left once the position line is accounted for.
func (p *t53Pager) body(total int) int {
	if total <= p.budget() {
		return total
	}
	return max(p.budget()-1, 1)
}

func (p *t53Pager) overflow() bool { return len(p.wrapped()) > p.budget() }

func (p *t53Pager) move(d int) {
	total := len(p.wrapped())
	p.off = max(min(p.off+d, total-p.body(total)), 0)
}

func (p *t53Pager) view() string {
	lines := p.wrapped()
	body := p.body(len(lines))
	p.off = max(min(p.off, len(lines)-body), 0)
	end := min(p.off+body, len(lines))
	out := append([]string(nil), lines[p.off:end]...)
	if len(lines) > body {
		out = append(out, style.DimRow.Render(fmt.Sprintf("[%d-%d of %d]  j/k scroll", p.off+1, end, len(lines))))
	}
	return strings.Join(out, "\n")
}

// bindings are the scroll keys: j/k is advertised, the rest are aliases. They
// are inert until the body overflows.
func (p *t53Pager) bindings() []binding.Binding {
	ov := p.overflow
	return []binding.Binding{
		adv(groupNav, 60, "j/k", "scroll", []string{"j", "down"}, func() tea.Cmd { p.move(1); return nil }, ov),
		hid(func() tea.Cmd { p.move(-1); return nil }, ov, "k", "up"),
		hid(func() tea.Cmd { p.move(p.budget()); return nil }, ov, "pgdown", " "),
		hid(func() tea.Cmd { p.move(-p.budget()); return nil }, ov, "pgup"),
		hid(func() tea.Cmd { p.off = 0; return nil }, ov, "g", "home"),
		hid(func() tea.Cmd { p.off = 1 << 30; p.move(0); return nil }, ov, "G", "end"),
	}
}

// t53Lines turns a multi-line server message into sanitized lines, keeping its
// own line structure (cleanup commands must stay one per line).
func t53Lines(prefix, msg string) []string {
	var out []string
	for _, l := range strings.Split(msg, "\n") {
		out = append(out, prefix+safe(l))
	}
	return out
}

// t53Truncate caps one captured line by cells so a pathological value cannot
// dominate the body; wrapping handles ordinary overflow.
func t53Truncate(s string, w int) string {
	if w <= 0 {
		return s
	}
	return ansi.Truncate(s, w, "")
}

// recipeLease is the single write lease for recipe runs. It is taken when a
// run that can write starts and released only when its executor has returned,
// so it outlives the run screen: a screen that leaves (Dispose, ctrl+c, a
// covered frame) cancels later steps but the step in flight still holds the
// lease until it ends, and no second run may start meanwhile.
var recipeLease struct {
	mu     sync.Mutex
	holder string
}

// RecipeRunActive reports the recipe that still holds the write lease, if any.
// The shell can poll it to refuse quitting while a step is in flight.
func RecipeRunActive() (string, bool) {
	recipeLease.mu.Lock()
	defer recipeLease.mu.Unlock()
	return recipeLease.holder, recipeLease.holder != ""
}

func acquireRecipeLease(name string) (release func(), err error) {
	recipeLease.mu.Lock()
	defer recipeLease.mu.Unlock()
	if recipeLease.holder != "" {
		return nil, fmt.Errorf("recipe %q is still running or finishing its last step; wait for it to end", safe(recipeLease.holder))
	}
	recipeLease.holder = name
	var once sync.Once
	return func() {
		once.Do(func() {
			recipeLease.mu.Lock()
			recipeLease.holder = ""
			recipeLease.mu.Unlock()
		})
	}, nil
}

// RecipeStepStarter begins one recipe step and returns a function that waits
// for its result. Start is the commit point: it must return promptly once the
// step is launched (or refused) and must not itself wait for the step. ctx is
// cancelled when the run is stopped or its screen is disposed; a starter must
// refuse to start after that and need not interrupt a step already started.
type RecipeStepStarter func(ctx context.Context, args []string) (wait func() (string, error), err error)

// RecipeStepRunner is the isolated, session-pinned starter that cmd installs.
// It is preferred over RecipeDispatcher, which stays for compatibility.
var RecipeStepRunner RecipeStepStarter

var errRecipeCancelled = fmt.Errorf("recipe cancelled")

type recipeStepOutcome struct {
	out string
	err error
}

// adaptDispatcher wraps a one-phase dispatcher. The step starts on its own
// goroutine, so an adapted dispatcher cannot give the exact no-start-after-
// Dispose guarantee a RecipeStepStarter can; it re-checks ctx just before it runs.
func adaptDispatcher(d func([]string) (string, error), before func()) RecipeStepStarter {
	return func(ctx context.Context, args []string) (func() (string, error), error) {
		ch := make(chan recipeStepOutcome, 1)
		go func() {
			if before != nil {
				before()
			}
			if ctx.Err() != nil {
				ch <- recipeStepOutcome{err: errRecipeCancelled}
				return
			}
			out, err := d(args)
			ch <- recipeStepOutcome{out, err}
		}()
		return func() (string, error) { r := <-ch; return r.out, r.err }, nil
	}
}

// t53Class is the class label shown beside a step: plain text, never color alone.
func t53Class(class string) string {
	if class == "" {
		return "unknown"
	}
	return class
}

// t53PickBindings returns pl's bindings with movement keys that cannot move
// (previous/first on the first row, next/last on the last) demoted to hidden
// aliases, so the footer never advertises a key that does nothing. items is the
// full list in display order; with a filter applied the list is left as is.
func t53PickBindings[T any](pl *component.PickList[T], id func(T) string, items []T) []binding.Binding {
	bs := pl.Bindings()
	sel, ok := pl.Selected()
	if !ok || pl.Filter() != "" || len(items) == 0 {
		return bs
	}
	first, last := id(items[0]) == id(sel), id(items[len(items)-1]) == id(sel)
	for i, b := range bs {
		switch b.Key.Help().Key {
		case "k", "g":
			if first {
				bs[i].Key = key.NewBinding(key.WithKeys(b.Key.Keys()...))
			}
		case "j", "G":
			if last {
				bs[i].Key = key.NewBinding(key.WithKeys(b.Key.Keys()...))
			}
		}
	}
	return bs
}
