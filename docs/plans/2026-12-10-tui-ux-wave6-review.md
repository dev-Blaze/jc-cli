# R6 review: tenant isolation and keyboard/mouse QA

**Verdict: PASS. I found no blockers.** Seven non-blocking findings (N1–N7) are below, with file:line and repro.

I worked only in `/tmp/jc-wt/r6` at eee8791, reviewing `tui-wave5..HEAD` (33 commits, 76 files). All tests ran against fakes: loopback `httptest`, a fake terminal, temp HOME/XDG, `GOPROXY=off`, and GOMODCACHE/GOPATH/GOCACHE taken from `go env`. I made no commits and no live-API, keychain, clipboard or network calls. My probes were temporary. They are archived outside the tree in `/tmp/r6out/probes/`, deleted from the tree, and `git status --short` is empty.

## Gates

| Gate | Result |
|---|---|
| `go build ./...` | PASS |
| `go test -race -count=1 -timeout=25m ./internal/{cmd,config,tui/...}` | PASS. cmd 63s, config 1.8s, tui 7.7s, screen **633s**, others under 3s. |
| `NO_COLOR=1 go test -count=1 ./internal/tui/...` | PASS (screen 267s) |
| `go test -count=1 ./...` (whole repo, temp HOME) | PASS, EXIT 0 |
| `git diff --check tui-wave5..HEAD` | clean |
| `go vet ./...`, `make lint` (it only runs vet) | clean |
| `gofmt -l internal` | empty |
| `-run 'UXBindings\|UXReach\|UXContract'` | PASS. The new tests exist and run (7 UXReach, 5 UXContract). |
| `-run 'TUI\|Terminal\|Mouse\|Title\|Suspend'` on cmd, config, tui/... | PASS, 105 passing subtests |

**Mutation checks on the W6 tests.** I broke production code, confirmed a W6 test failed, then restored it:
- Dropping the `writing()` check from `SwitchBlocked` fails `TestT61HeldRecipeLeaseDirtyDraftAndWriteRefuseTheSwitch` and `TestT61SwitchRefusals`.
- Making the org-lookup epoch check a no-op fails `TestT61SwitchAtoBtoA…` and `TestT61StaleMessagesOfAnotherSessionAreDropped`.
- Making `Gate.wrap` a no-op fails `TestT61SwitchRefusedWhenReadsCannotQuiesce` and four `TestGate*` tests.
- Replacing the list `y` handler, then the detail `y` handler, with a no-op fails `TestUXBindings` with "PHANTOM: advertised as 'copy id' but nothing happened" on the list and detail states (including list and detail read_only).

## Probes I ran

The probes drove `runTUILoop` with the **real** `api.NewV1Client`/`NewV2Client`. Only the outermost transport rewrote the URL to loopback and recorded the headers the real auth transport had already added. Probes marked "real Bubble Tea program" ran a `tea.Program` on a fake terminal: a pipe for input and a buffer for output.

- **A→B with identical IDs, real Bubble Tea program, region eu.**
  - A's rows carried `x-api-key: keya` and B's carried `keyb`.
  - Every request went to `https://console.eu.jumpcloud.com`.
  - No request carried keya after the first keyb request, even with a read held in flight at the switch.
  - Window titles were `jc · a · Home`, `… · Users` for A, and `jc · b · Home`, `… · Users` for B. Titles show `-` instead of `·` when ASCII glyphs are on. Exit restored `active_profile` to `a`, and the config file was byte-identical.
- **Held write.**
  - A `DELETE` was held at the server. The switcher said "Switching is disabled: a write is in progress", and `enter` did not switch.
  - After I covered the detail with a second screen (palette → users list), the switch was still refused.
  - After releasing the write, the switch went through.
  - Exactly one `DELETE`, sent with keya. No `DELETE` was sent under B.
- **Open confirm.**
  - With the delete plan armed, I injected `SwitchProfileMsg` directly. The switch went through and the plan was discarded.
  - Pressing `y` and `enter` under B sent no `DELETE`.
  - Via the keyboard, `P` and `:` are not available while a confirm is open.
- **Dirty form.** Typing `Pq` into the create form entered literal `Pq` and did not open the switcher. A direct switch was refused with "unsaved work". `esc` asked about discarding.
- **RW→RO→RW.**
  - Profile `r` showed READ-ONLY, and `D` flashed `Write blocked by profile "r" (role read_only)`.
  - Switching back to `a` showed the delete plan again.
  - The `a`, `r`, `a` sessions sent keya, keyr, keya on the right requests.
- **Ambiguous and mismatched org.**
  - With the real `probeVisibleOrgs`, profile `m` (no `org_id`, key sees two orgs) was non-writable: header `jc m unknown eu READ-ONLY`, and `D` was blocked.
  - Profile `b` with `org_id` org-b whose key sees only org-z kept the configured ID in the header and stayed writable (see N3).
- **Pins and config writes.**
  - A pin made under A is scoped to `{profile:a, org:org-a, region:eu}` and is invisible under B.
  - A pin made under B is saved as profile b.
  - A pin made in a switched session and `config.SetConfigValue` in a switched session both left `active_profile: a` on disk.
- **Mouse (`tui.mouse` set via viper).**
  - Off: wheel, click, motion and release events moved nothing.
  - On: wheel moved the cursor by 3 per notch; a click selected the clicked row and made no requests.
  - Selection was correct after scrolling to rows 28–40, and with a filter chip line.
  - Clicks on the header, footer, table header, past the end, the right button, release and motion were inert.
  - The wheel and clicks did nothing in the help modal, the switcher overlay or the palette.
  - With the delete plan open, 60 clicks produced no `DELETE` and the plan stayed.
  - On Home, a click focused the row and did not navigate.
- **Title, plain mode, suspend.**
  - A hostile object name `ev\x1b]2;PWN\x07il\x1b[31m\u202e` became a title containing `evil`, with no ESC, BEL or bidi characters. The output had one OSC per legitimate title and none from data.
  - Plain mode showed no braille.
  - `ctrl+z` in a dirty text field produced `tea.SuspendMsg`. The resume filter returned `[setWindowTitle]`, or `[setWindowTitle, enableMouseCellMotion]` with mouse on. The draft text survived `ResumeMsg`.
  - Hostile and CJK profile names (a 60-cell name, an ESC/BEL/RLO name) fit: 0 overflow at 80×24, 200×50, 40×12 and 20×6, across Home, switcher, palette and help.
- **Footer keys through App.**
  - I pressed every footer-advertised key on a fresh fixture: Home, list, marked list, filter, detail, typed delete, armed delete, palette, switcher and help.
  - Each produced a view change, a request, a command message, or quit.
  - I excluded `y`, `Y`, `ctrl+e`, `b` and `ctrl+z` because they touch the clipboard, files or config.
- **Orphans.** After A→B→quit with a held read and a palette `@user` search, no goroutine with a jc-cli frame remained. Only idle `net/http` connections and one 2s flash timer were left.

## Non-blocking findings

**N1. `tuiBuild.close()` un-gates the screen-level client factories between sessions.** Low severity: the race window is tiny.
- **Where:** `internal/cmd/tui.go:146` calls `b.restore()`, which runs the loop at `internal/tui/screen/profile_switch_gate.go:59-66` and writes the ungated startup factories back.
- **When:** after `Pause` and before the next `GateClients` (`tui.go:160`).
- **Repro:** screen-package probe. `GateClients(g)`, `g.Pause`, then `newV2ClientForDirectories()` returns `ErrGateClosed`. After `restore()`, the same call builds a real client from live viper. It was not `ErrGateClosed`.
- **Impact:** a stale `tea.Cmd` that reads one of the 11 package-level factories after the program ended would build a client under B's identity. Fetcher-based paths are safe: the old gate stays paused. Writes are safe because a switch is refused while a write is in flight.
- **Fix:** keep the gated wrappers until the next `GateClients` and restore only at final exit.

**N2. The first session never runs the org check.** Low.
- **Where:** `internal/cmd/tui.go:103` calls `buildTUIApp(pins, "", "")` on the first pass, with `writesBlocked` empty.
- **Effect:** `verifyTUISwitch` (`tui.go:243`) only runs on a switch. A launch whose profile has no `org_id` and whose key sees several orgs is writable. The same profile reached by a switch, including switching back to it, is read-only. This is inconsistent but matches W2/W4 launch behaviour. It is not verified by code that anything else blocks it.

**N3. The configured `org_id` is not checked against what the key sees.** Low. W2 behaviour carried over.
- **Where:** `internal/cmd/tui.go:243` and `internal/tui/session.go:45-77`.
- **Repro:** profile `b` with `org_id: org-b` whose key sees only `org-z` kept a writable session and showed `org-b` unverified. A failed or mismatched lookup only drops the org name from the header.
- **Why it matters here:** the API client sends no org header on ordinary calls, only on `agents` (`custom_areas.go:61`). Fix in W7 or later: a mismatch should warn or block writes.

**N4. Glyph leak in plain mode.**
- **Evidence:** with `tui.plain=true` through the real Bubble Tea program, the list header rule `────…` is still drawn.
- **Cause:** `style.TableHeader`, `H2` and `Border` use `lipgloss.NormalBorder` (`style/style.go:26,37,49`).
- **Link:** this is the R5 N4 carry-over for W7. The spinner is static and no braille appeared.

**N5. Only `--region` and `--api-key` survive `NewRootCmd()` rebinding.**
- **Where:** `internal/cmd/tui.go:79` freezes just those two. `NewRootCmd()` is called once per session in `installTUIActions` (`tui_actions.go:24`) and rebinds `verbose`, `debug`, `no-cache`, `output`, `no-color` and others.
- **Effect:** the rebind already happened at TUI start in wave 5, so `jc --debug tui` and `--no-cache` lose their effect after the first build. Pins use `org` and `api_key`, which are read before the rebind, so that part is fine.

**N6. The event loop blocks for up to 3s during a switch, and the title is not reset on exit.**
- **Event loop:** `quiesceTUISession` (`tui.go:214-228`) runs `Gate.Pause(3s)` inside `App.Update`. `gate.go:32` documents that only gated clients are tracked, so reads outside the gate are not joined.
- **Title:** the terminal keeps `jc · a · <object name>` after the program exits. Nothing restores the title.

**N7. `Terminal` title sends use the global program.**
- **Where:** `internal/cmd/tui_terminal.go:48` (`sendToTUIProgram`) and `internal/tui/terminal.go:139-157`.
- **Effect:** a late title goroutine from A could land in B's program. A realistic delay would have to span the whole teardown, so I never saw it.

## Untested gaps

- **Not tested:** real PTY key decoding, real `tea.Suspend` (SIGTSTP) and OS suspend/resume, and the native clipboard. I did not press `y`, `Y`, `ctrl+e` or `b`; those are covered only by T-6.3's injected audit and my mutation checks.
- **Not tested:** a live tenant, the real keychain, and Windows (`SuspendSupported` false) or other terminals' OSC 2 handling.
- **Not tested:** the OAuth service-account path in a switch. A real token endpoint would need a loopback OAuth fake, and profile `d` in the existing tests covers only "no credential".
- **Not tested:** real `tea.ExecProcess` editors. I reasoned from Bubble Tea v1.3 that the event loop blocks while an editor runs, so `SwitchProfileMsg` cannot interleave. The dirty-draft screens refuse leaving.
- **Not tested:** the `recipe` lease with a real subprocess. I relied on the T-6.1 fake lease and the R5 reading of `t53_common.go:117-147`.
- **Not tested:** `gate.go:32` shortcut cases: AI explain requests after the client is built, and `agentsClient` reading viper after the client build. These are documented residuals.
- **Not run:** click-to-select on every picker screen. I tested the list, Home, switcher and palette independently. For the Apple, Windows, directories, patch, table-picker, recipe and bundle pickers I relied on `t62_pick_mouse_test.go`, which locates rendered rows by regex instead of fixed offsets.
- **Not run:** `scripts/unreleased-check.sh` and `make verify-site`. They are W7 items.

**Process note:** T-6.3 was "no production fixes", but its audit-fix commits (for example `29be47d` and `42404b8`) changed production files such as `apple_mdm_policies_list.go` and `detail.go` under the T-6.3 prefix. I reviewed those diffs and found no regression.

## Integration decision

The Wave 6 tag was held for N1–N3. A writable session with mismatched organization identity violates the tenant-isolation requirement.

## R6 recheck at e0ce2cd — PASS for N1–N3

The independent reviewer exercised 16 chained sessions using the real Bubble Tea program and loopback HTTP under the race detector. Organization probes and user requests used the same credentials. Startup, switching and failed-switch restoration all denied writes on ambiguous or mismatched organizations. A matched single organization remained writable unless the role forbade writes. Six stale commands and a fetcher from A made zero requests after switching, including on return to A. The saved profile and configuration were unchanged.

The reviewer also found a partial response with one row and `totalCount: 57` could enable writes. Follow-up `cb53a99` rejects invalid or inconsistent counts. The partial-page and null-count tests failed before the fix; the complete-page control and full `internal/cmd` race suite passed afterwards, as did build and lint.

Organization verification is a session-start snapshot. Multi-organization credentials remain read-only. The recheck did not exercise live tenants, physical terminals, keychain authentication or OAuth service accounts.
