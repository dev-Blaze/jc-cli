---
title: The TUI shell owns session, layout and keys; screens only declare them
date: 2026-12-10
category: design-patterns
module: internal/tui
tags: [tui, session, layout, bindings, routing, authorization, ascii]
applies_when:
  - "Adding or changing a TUI screen, a key, a footer hint or the help modal"
  - "A screen needs to know how big it is, who it is acting as, or whether it may write"
  - "Tempted to broadcast a message to every screen, hand-write a key hint, subtract a chrome constant, or build a client inside a screen"
  - "Changing how the TUI switches profile or reads config while it runs"
---

# The TUI shell owns session, layout and keys; screens only declare them

## Context

The first TUI let every screen decide for itself. Each screen built its own API client
from process-global config, so after a profile switch it could read or write another
tenant. Each screen guessed how many lines the header and footer took, so the same
screen overflowed in one mode and clipped in another. Each screen wrote its own hint
string, so a footer advertised keys that did nothing and hid keys that worked. Results
of slow requests were delivered to whichever screen was on top, so a list opened under
Help lost its rows. Wave 1 to 7 of the overhaul moved those four decisions into the
shell (`tui.App`, `internal/tui/session`, `fetch`, `binding`) and left screens with
declarations. This entry records the shape so the next screen does not undo it.

## Guidance

- **Session.** One immutable `session.Session` per TUI session: profile, org, role,
  hosts, a shared `fetch.Fetcher` (identity-keyed cache, gated clients) and the
  command-class lookup from `cmd`. The shell attaches it with `SetSession` before
  `Init` on every mount path (root, push, replace, picker, palette jump, overlay). A
  screen starts with `fetch.NewDetachedFetcher()`, whose clients always fail, and
  takes the session's fetcher in `SetSession`. `fetch.NewFetcher()` in a screen is a
  failing source check (`internal/tui/uxintegration_test.go`).
- **Authorization.** A tenant write is a `session.Action` (argv, targets, payload) that
  the session checks, shown as a `session.Plan` and executed once. Unknown or
  unclassified commands, a `read_only` role and `WritesBlocked` fail closed, with or
  without a keypress. `cmd` runs the organization check before every session; a
  credential that sees several organizations is read-only. A profile switch ends the
  Bubble Tea program and `runTUILoop` builds a new session; nothing writes viper while
  a program runs.
- **Layout.** The shell renders header and footer, measures their *rendered* height
  (`tui.BodyBounds`) and sends the net `tea.WindowSizeMsg`. Screens size to it, measure
  in cells, keep the focused row inside it and never subtract a chrome guess. Zero
  means unknown. The shell also clips as a last resort, so tests assert both the frame
  (`lipgloss.Height <= h`, every line `<= w`) and that the screen fits without the
  clip (`t71Check`). In ASCII mode `style.FoldASCII` maps every inventoried chrome glyph
  to one ASCII cell as the last step of `App.View`, so a fold never changes a width.
- **Keys.** A screen returns `[]binding.Binding`; each has a key with help text, group,
  priority, an `Enabled` predicate and a handler. Dispatch, the footer and the F1
  modal read the same enabled set, so a visible hint is a working key. `adv` advertises,
  `hid` handles quietly (aliases and "moved to" teachers). Input modes are reported
  with `TextInputActive`, `Confirming`, `Busy`, `Dirty`, `SafeToLeave`. The key
  contract is `tui.ContractKeyMap`: a key never dispatches two actions in one state.
- **Routing.** Each mounted frame has a never-reused `FrameScope` (session epoch plus
  id). Commands a frame returns are scoped, so a result reaches the frame that asked
  for it even while covered, and is dropped after unmount or when the session ends.
  A covered frame may update data but not navigate. Engine commands (quit, exec,
  sequence, timers) pass through unscoped.
- **Verify** with the harness in `screen/uxfixture_test.go`: `t71_fit_test.go` (every
  registered destination and fixture mode, four looks), `uxbindings_test.go` (presses
  every advertised key), `write_guard_test.go` (every write sink), and the strict
  goldens in `screen/testdata/ux-final/`.

## Alternatives considered

- **Broadcast every message to every mounted screen.** It would cure "result lost while
  covered" in one line, but two screens of the same kind (two lists) would both apply
  one list's rows, a covered screen could pop or launch an editor, and every timer
  would fan out to every frame. Scoping at the producer keeps one owner per result
  and keeps pushes and pops origin-checked.
- **Per-screen hint strings (`HelpKeys`, `StandardKeys`) kept in sync by tests.** They
  drift whenever a handler's enabled state changes (read-only, empty, picker, typing),
  and a second copy of key text is a second thing to review. One binding list drives
  dispatch, footer and help, so a disabled key cannot be advertised.
- **A global `ReadOnly` flag, or reading the profile when a write starts.** A flag can be
  forgotten on one path and a live read sees the *current* profile, not the one the
  plan was reviewed under. A session object carried by the screen and checked at the
  sink, with a single-use plan, fails closed on every path, including direct form and
  recipe entries.
- **Switching profile by `viper.Set` inside the running TUI.** Viper is not safe for a
  concurrent set, and any request already in flight, any timer and any recipe
  subprocess would silently continue under the new identity. Ending the program,
  quiescing the old gate and starting a new session makes "no old rows under the new
  org" structural.
- **Each screen sizing itself with a header/footer constant.** The constant is wrong as
  soon as the footer wraps, a toast appears or a border is added, and the error is
  invisible in one terminal size. The measured net size removes the guess; the clip
  assertion in tests catches a screen that still budgets too much.
- **Migrating every glyph literal to `Glyphs()` tokens by hand.** The inventory had
  dozens of literals across screens plus borders drawn by Lip Gloss. A one-cell fold at
  the shell's output covers all of them and the golden check proves none is left. The
  known cost: the same runes inside data are folded in ASCII mode (see the shortcut
  note in `style/glyphs.go`).
