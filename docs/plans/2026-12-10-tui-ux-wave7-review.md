# R7 final verdict: PASS at aa4930b

The independent recheck closed B1 and N1. No new blockers were found.

- Detail and bulk confirmations showed the input and explained same-length mismatches at 80×24, 100×30 and 200×50. Editing cleared the notice. Wrong text, cancellation and uppercase Y did not authorize writes; the exact phrase followed by Enter and lowercase y produced one fake delete per target.
- The reviewer checked Unicode, invisible characters, control sequences, long input and the updated snapshots with a fake clipboard and transport. At 80×24 a target name around 1,000 characters can still crowd out the input and feedback.
- The Windows OMA snapshot now matches the production `mutating` classification.
- Integration reran the build, repository tests, ASCII and NO_COLOR suites, race tests on API/config/cmd/TUI, formatting, lint, documentation and site checks. All passed. The write-guard matrix reported 291 passes including the parent, with no skips.

## Original R7 verdict at 4611386: BLOCK

Every R7 gate is green, and I found no tenant-isolation, read_only or secret-handling failures. One defect blocks release: the typed-name delete confirmation shows nothing of what you type and says nothing when it rejects a wrong name. The fix is small. The worktree was `/tmp/jc-wt/r7` detached at 4611386, and I made no commits. It is clean again: my probe files, the Go-cache temp dir and the gate logs are deleted.

## Blocker

**B1. Typed-name delete is blind and silent on a mismatch.**

- **What happens.** Pressing Enter on a wrong name changes nothing on screen: no echo of what was typed and no "does not match" message. The prompt only counts characters: `Type user01 then enter (5 characters)`.
- **Where.**
  - `internal/tui/component/confirm.go:133` renders only `len([]rune(c.input))`.
  - `confirm.go:92` sets `c.matched = c.input == c.details.Phrase` and gives no feedback when that is false.
  - `confirm.go:104` accepts the typed runes but never renders them.
- **Repro.** Open a user detail, press `D`, type the wrong same-length text `user0X`, press Enter.
  - The view is byte-identical before and after Enter at 80×24, 100×30 and 200×50. The typed text is not echoed and no mismatch message appears.
  - Frozen in `testdata/ux-final/detail-delete-{empty,partial,full}.txt` and `bulk-plan-typed.txt`.
- **Why it matters.** The phrase is already printed on screen, so echoing the sanitized input leaks nothing. Without the echo, a user cannot see a typo, a stray space or a wrong lookalike character, and cannot tell why Enter does nothing. It fails safe, but UX-14 asked for typing the name "like GitHub". The wave 7 handoff left this decision to R7.
- **Fix.**
  1. Render the sanitized input in the prompt.
  2. Add a one-line "does not match" notice on a failed Enter.
  3. Regenerate the typed-confirm goldens after review.

## Gates

All gates used a temp HOME/XDG, `GOPROXY=off` and `-timeout=30m`.

| Gate | Result |
|---|---|
| `go build ./...`, plus `GOOS` linux/amd64, windows/amd64 and darwin/arm64 builds of `./cmd/jc` | PASS |
| `go test -count=1 ./...` | PASS |
| `go test -race -count=1 ./internal/tui/...` | PASS (screen about 10 min) |
| `go test -race -count=1 ./internal/{cmd,config,api}` | PASS |
| `go test -race` on every other package (CI runs `-race ./...`) | PASS |
| `NO_COLOR=1 go test -count=1 ./internal/tui/...` | PASS |
| `make fmt-check lint verify-site` | PASS |
| `go test ./docs/solutions ./internal/cmd -run 'Frontmatter\|Class\|TUI'` | PASS |
| `-run 'UXBindings\|UXReach\|UXContract\|UXIntegration'` on `./internal/tui/...` | PASS (the new tests exist and run) |
| `TestT71*` | PASS |
| `git diff --check 5ccf654..HEAD` | clean |
| `scripts/unreleased-check.sh` | not applicable on a feature branch; release owner runs `make check-unreleased` on release/main |
| `go.mod`/`go.sum` | no change was needed per the integration record; I did not re-run `go mod tidy` |

## Scenarios I ran (real `App` or `runTUILoop`, fake transports)

- **read_only → switch.**
  - **Read-only session:** start on read-only profile `b`. The header shows `READ-ONLY`, `D` flashes `Write blocked by profile "b" (role read_only)`, and no typed-delete plan opens.
  - **Switch and write:** `P` → `a` switches to the writable profile and shows the `Org A` header. A device delete then sent exactly one `DELETE /systems/d1`.
- **Bulk plan → cancel.** Marked 2 users, `A` → Delete, typed `delete 2 users`, Enter, then Esc. Afterwards `y`, `y` and Enter made zero `DELETE`s.
- **Typed delete.**
  - **Mismatches and `Y`:** Enter on a partial name does not arm, and `Y` never confirms.
  - **Help and literal characters:** F1 opens help mid-typing and the draft survives it, and `?` stays a literal character.
  - **Target names:** a device named `Alice's "Pro" (2024), lab #3 & co` was fully typeable and produced exactly one `DELETE`.
- **Help during loading.** At all three sizes: Help opens while the list is loading, the result arrives with Help on top, and Esc shows the rows.
- **Advertised keys on a 403 list.** At all three sizes every footer key reacted; there are no phantom hints.
- **Profile attribution.** The header showed the profile, verified org name, region and `READ-ONLY` for each session. The `t61` A→B→A switch tests and `t64` org-attribution tests passed in the full runs.
- **Secrets.**
  - **Forms:** a generic form password shows as `password: changed (hidden)` and is masked as `**********` while typing.
  - **Recipe runtime captures:** `TestW7RuntimeCaptureInHiddenSlotIsMasked` passes for short and long values. Step output is only rendered after done, once the hidden values have arrived (`recipe_run.go:615-619`, `:748`).
- **ASCII mode.** Across 13 ASCII-profile golden states (about 39 frames), the only non-ASCII characters are tenant data (CJK and emoji in one fixture row). `FoldASCII` has no remaining references.
- **Export prompt.** The export chooser line is visible at 80×24.

I read the goldens at 80×24 for home, list, detail, associations, dashboard, form validation, help, palette, insights, bulk plan and results, and the OMA plan. I read the delete states at all three sizes. Those goldens also pass the line-width and height checks in `t71Check`.

## Non-blocking findings

1. **The `windows-oma-plan` golden misstates production.**
   - `t71Class` (`t71_golden_test.go:113`) returns "destructive" for every path except `* create` and `* update`.
   - `internal/cmd/classifications.go:822-823` classes `create-policy` as `ClassMutating`.
   - With a lookup mirroring the real map, the plan shows `create-policy (mutating)`, with no WARNING and no typed phrase.
   - So the "destructive create" in the goldens README and the integration doc is a fixture artifact, not a product behaviour. Fix the lookup and re-bless the golden.
2. **The bulk delete plan shows IDs only, never names.** For example `Target: u1, u2` or 24-hex IDs. This matches the plan's "frozen IDs" wording, but it is weak for an operator who marked rows by name.
3. **The header trail is hard-cut with no ellipsis.** At 80×24 it ends `…READ-ONLY  User` (`header-no-org-long-profile.txt`).
4. **A 403 list still offers `n new`** (`n new · r refresh`). The key works, but the offer is semantically doubtful.
5. **A compatibility shim remains.** `screen.RecipeDispatcher` (`recipe_run.go:28-32`) is still set in `cmd/tui.go:193`. It is documented as a handoff, but it is not the full cleanup the brief asked for.
6. **Whitespace and lint leftovers.**
   - `git diff --check f1e0726..HEAD` reports trailing whitespace in `docs/plans/2026-12-10-tui-ux-review.md` at lines 189 and 281, which is docs only.
   - staticcheck is not part of any gate. It flags `planStepLines` (`recipe_match.go:321`), `(*RecipeRunScreen).cancelled` (`recipe_run.go:530`), and SA4006 at `session/gate.go:110`.
7. **R6 N5–N7 are still open per the integration doc.** They are `NewRootCmd()` rebind flags, `Gate.Pause(3s)` blocking the event loop, and the title not reset on exit.

## Coverage and docs

- **Migration docs.** The README, CHANGELOG and AGENTS.md describe the old-to-new keys, the changed meaning of `e`, one-release alias expiry, F1 in text, session-only profile switching, role enforcement, mouse/plain, and pins with rollback. I spot-checked their claims against the code:
  - `classifications.go:786` classes `jc tui` as destructive.
  - `doctor.go:275` surfaces `LegacyBookmarkWarnings`.
  - The "Export moved to ctrl+e" teachers exist (`list.go:643`, `event_detail.go:212`, `detail.go:728`).
- **Compatibility cleanup.** No production references remain to `HelpKeys`, `StandardKeysProvider`, `HelpProvider`, `NewHelpScreen`, `appChromeReserve` or `fetch.NewFetcher()`.
- **UX-01..33.** I read the whole matrix against the final tree and probed the rows above directly. For the remaining rows I relied on the full suites, the R1–R6 reviews and the goldens, not an independent per-row re-derivation.

## Not checked, and gaps

- **Not covered by any run:**
  - real PTY key decoding;
  - real `tea.Suspend`/SIGTSTP;
  - the native clipboard and OSC 52 on real terminals;
  - OSC 2 title behaviour across terminals;
  - Windows terminals (builds and vets, never run);
  - OAuth service-account profiles in a switch;
  - a live tenant, keychain or editor.
- **Not in the goldens:** `tui.plain` frames, dashboard partial/failed widgets and Insights follow polling.
- **Verification limits.** Org verification is a session-start snapshot. I did not verify live Insights field names.

## Disclosures

- **Network:** one `go test` invocation ran without my Go-env exports after a failed `sed` earlier in the same command. It downloaded about 103 MB of modules into the temp HOME. I deleted them and pinned `GOPROXY=off` with explicit cache env for every later run. No tenant or JumpCloud calls were made.
- **Clipboard:** my `cmd` probe pressed `y` on a list, and the `cmd` harness does not fake the clipboard. The system clipboard probably now holds `u1\nu2` or `u2`. I did not touch the keychain or an editor.
