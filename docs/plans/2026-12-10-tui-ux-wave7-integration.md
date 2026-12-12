# T-7.1 record: integration, golden suite and release notes

Base `tui-wave6` 5ccf654. Tip recorded below. This is the integrator's record for R7, not a
review. No push, PR or release was made; the unreleased check is not applicable here (below).

## Commits (`5ccf654..HEAD`)

| Commit | What |
|---|---|
| accb4b4 | Removed `HelpProvider`, `StandardKeysProvider`, all 18 `HelpKeys()` methods, `screen.HelpScreen`, `App.NewHelpScreen`, `GlobalKeyMap`/`DetailKeyMap` and their types, the `StatusBar.Breadcrumbs` shim and eight unused helpers. Screens now start with `fetch.NewDetachedFetcher()`. Source checks in `internal/tui/uxintegration_test.go` (legacy symbols, production `NewFetcher()`). |
| 678b1cb | `App.View` fit and visibility suite (`screen/t71_fit_test.go`): every registered destination (79 incl. children) x 3 sizes x 4 looks plus read_only, every `uxbCases()` fixture mode (87) x 7 size/look combos, focus visible at both ends of every list kind, unknown/tiny size then resize, session on every mount path. Fixed two overflows it found: Apple payload form section headers counted as one line (clipped 2 rows at 80x24 and 100x30) and the Home filter line one cell too wide. |
| cba54a5 | Golden suite `screen/t71_golden_test.go` and `testdata/ux-final/` (40 states and a README); strict compare; dark/light style signatures; ASCII frames; digest guard over `ux-before`. `style.FoldASCII` applied last in `App.View` in ASCII mode (the R5 N4 / R6 N4 glyph and border leak). `ListScreen` renders an empty status row identically in every look (it was an escape-only line in colour, dropped by the shell's trim in mono). |
| 8a1dad1 | R6 test hygiene: "Y never confirms" scenario inside `TestWriteGuardMatrix` (29 sinks); the T-5.4 c-alias flash asserted in the visible footer; source check for `appChromeReserve`. |
| fe08617 | `session.SanitizeTargets`: plan targets are names, not argv ("Offboard Contractor" no longer shows `[argument hidden]`); `windowsMDMTarget` deleted (R5 N3). |
| 2aa3698 | README, AGENTS.md, CHANGELOG.md (Unreleased), QUICKSTART, AUTH.md, solutions entry `design-patterns/tui-session-layout-and-bindings-2026-12-10.md`. |
| b453969 | Goldens independent of the date: relative ages and wall-derived timestamps masked at their width (an event "954d ago" and "created 2y ago" would have changed daily/yearly). |

`go.mod`/`go.sum`: `go mod tidy` (GOPROXY=off) produced no diff. `docs/site/`: `make verify-site`
passes, no catalog change, nothing regenerated. No OpenAPI artifact touched, so
`make verify-generated` was not run.

## Gates (temp HOME/XDG, GOPROXY=off, Go caches pinned from `go env`, `-timeout=30m`)

| Gate | Result |
|---|---|
| `go build ./...` | PASS |
| `go test -count=1 ./...` | PASS, exit 0 |
| `NO_COLOR=1 go test -count=1 ./internal/tui/...` | PASS (screen 308 s) |
| `go test -race -count=1 ./internal/tui/...` | PASS (screen 624 s) |
| `go test -race -count=1 ./internal/cmd ./internal/config ./internal/api` | PASS |
| `go test ./docs/solutions ./internal/cmd -run 'Frontmatter\|Class\|TUI'` | PASS |
| `make fmt-check lint verify-site` | PASS |
| `git diff --check 5ccf654..HEAD` | clean |
| `-count=3` on every `T71` test | PASS, no flake |
| `scripts/unreleased-check.sh` | **Not applicable on a feature branch**: needs full tags/history and an authenticated `gh` on release/main. Release owner: run `make check-unreleased` there before tagging. |

Mutation checks (production broken, a new test must fail, then restored): dropping the ASCII
fold, dropping `AttachSession`, restoring `fetch.NewFetcher()` in the list, budgeting two
extra list rows, making the confirm modal accept `Y`, and reverting the dashboard c-alias
`Sequence` to `Batch` each fail the intended test.

## What the new suites found (and what was done)

Fixed here: Apple form window, Home filter width, mono/colour layout divergence in the list,
ASCII-mode chrome glyphs on every unmigrated literal and Lip Gloss border, plan targets with spaces.

Recorded, not changed (outside T-7.1's brief or a design decision for the owner; see handoffs):
the typed-name prompt shows the phrase and the typed *length*, not the typed text (fixed in T-7.4, R7 B1); creating a
Windows OMA-URI policy is classed destructive so it asks for a typed phrase (wrong: a fixture
artifact, production classes `create-policy` mutating; corrected in T-7.4, R7 N1); the footer of a
403 list still lists `n:new`; the footer under an open help modal is empty by design.

## Not covered (explicit)

- Real PTY key decoding, real `tea.Suspend`/SIGTSTP, the native clipboard, the keychain, an
  OAuth service-account profile in a switch, a live tenant, Windows terminals, other terminals'
  OSC 2/OSC 52 behaviour. Everything ran on fakes.
- `tui.plain` frames are not in the goldens (the fit helper finds the footer by its rule, which
  plain mode removes); plain mode keeps its own T-6.2 tests.
- Dashboard partial/failed widgets and Insights follow polling states are covered by their own
  wave tests, not by goldens; the goldens have one loaded dashboard and one Insights result list.
- Goldens use ASCII frames for 13 of 40 states; the other states are checked for ASCII chrome
  leaks by the fit suite (`ascii` look), not stored.
- Integration superseded the frame-wide `FoldASCII` in cba54a5 with T-7.3's source-level decorations to preserve tenant data. Reviewed the three updated snapshots: Home, form validation and mixed bulk results now use `...` rather than `~`.
- `staticcheck` U1000 leftovers outside T-7.1's files: `planStepLines` (recipe_match.go),
  `(*RecipeRunScreen).cancelled` (recipe_run.go), `blockUntilCancelled` (cmd test) and several
  non-TUI helpers. The two recipe ones are left to the recipe-secrets owner.

## Handoffs

1. **Recipe owner.** `screen.RecipeDispatcher` is the compatibility one-phase dispatcher; production
   uses `RecipeStepRunner` (preferred when set) and `cmd/tui.go` still assigns the dispatcher for the
   tests that use it. Removing it means editing `recipe_run.go`, ten tests and `cmd/tui.go`, so it
   stayed. Still open from the R5 recheck: `?api_key=` in URL paths (R-d), a var used in both a hidden
   and a visible slot, step output and `s.err` not passed through `mask()`, bool credential-named
   flags hiding the next positional.
2. **R7.** Inspect `detail-delete-partial`, `detail-delete-full` (typed text not echoed, only its
   length: `component/confirm.go:133`) and decide whether echoing the sanitized input is wanted.
   Check `windows-oma-plan` (destructive class for a create) against `classifications.go` intent.
   Resolved in T-7.4: the typed text is echoed (B1), and the OMA plan is `mutating` as in
   `classifications.go` (N1; the "destructive create" was the golden fixture's own lookup).
3. **cmd owner (R6 N5-N7, untouched, `internal/cmd/tui*.go`).** Only `--region`/`--api-key` survive
   the per-session `NewRootCmd()` rebind (`--debug`, `--no-cache` are lost after the first build);
   the window title is not reset on exit; `Gate.Pause(3s)` blocks the event loop during a switch;
   title sends use the global program.
4. **Next release.** Remove the four one-release key aliases (`c` copy ID, `E`, Home `d`, Dashboard
   `c`; entries in `tui.KeyMigrationAliases` and the `hid(...)` handlers). Keep `d` teaching `D`.
   Copy the CHANGELOG "TUI migration" section into the release PR body (release labels generate
   the published notes).
5. **Golden updates** are deliberate: `UX_FINAL_REVIEWED=1 go test ./internal/tui/screen -run
   TestT71Golden -ux-final-update`. Never `-update` for `ux-before`; `TestT71BeforeWitnessesAreHistory`
   fails if it was rewritten.
