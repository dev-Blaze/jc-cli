**Verdict: BLOCK.** Two small fixes are needed first, B1 and B2 below. Neither is on a write path: the writes are all lowercase-y, replay-once and read_only-safe. B1 is a secret-redaction gap in the recipe review. B2 is a dashboard alias flash that the routeKey-hack removal dropped.

I worked only in `/tmp/r5` at 7ce4a8b. All probes ran against fakes with a temp HOME and made no network calls. They are archived in `/tmp/r5out/probes`, removed from the tree, and `git status` is clean.

## Gates

| Gate | Result |
|---|---|
| `go build ./... && go test -count=1 ./...` | PASS |
| `NO_COLOR=1` and `JC_TUI_ASCII=1` on `./internal/tui/...` | PASS, PASS |
| `go test -race -count=1 ./internal/api/... ./internal/tui/... ./internal/cmd/...` | PASS |
| `TestWriteGuardMatrix$` PASS count | **262** (29 sinks × 9 scenarios + parent), 0 skips |
| `go vet ./...` | clean |
| `gofmt -l internal` | empty |
| `make lint` | pass |

## Blockers

**B1. Recipe review and confirm print secrets that the key-name redactor cannot see.** Medium-Low severity, small fix.
- **Where:** `screen/recipe_match.go:313` (`redactedCommand`) and `screen/recipe_run.go:234` (`redactedVars`).
- **Repro:** a recipe with these two steps and var `tok=S3CRETTOK`:
  - `api get /x --header 'Authorization: Bearer {{ .tok }}'`
  - `api post /y -d '{"config":{"wifi":"{{ .tok }}"}}'`
- **Result:** at 100×30 in NO_COLOR the review view shows `--header Authorization: Bearer S3CRETTOK`, `-d map[config:map[wifi:S3CRETTOK] name:n]` and `tok = S3CRETTOK`. The confirm modal itself hides command bodies.
- **Same bypass:** `--cookie`, `--jwt`, `--session`, `--mfa-code` and `--code=` print raw through `redactedCommand`. `-d '{"pass":"x"}'` also prints, because `secretKey` has no bare "pass" word.
- **R4 shapes:** R4 rated these Low only because no plan payload built them. Recipe step commands are exactly such a payload, so they now count.
- **Fix, T-5.3 owner:**
  - Hide the values of `--header`, `-H`, `-d` and `--data` (show keys only).
  - Add `pass`, `cookie`, `jwt`, `session`, `sig` and `code` to the flag-name check.
  - Treat a var as sensitive when it appears in any hidden slot, and hide every var whose value is not demonstrably used in a visible, non-sensitive position.

**B2. Dashboard `c` alias opens settings but its "Settings moved to ," flash is lost.** Low severity, one line. This is a regression from the integration commit that removed the routeKey hack.
- **Where:** `screen/t54_bindings.go:84`. The alias uses `tea.Batch(d.key(','), flashCmd(...))`.
- **Why:** the push runs first, so the flash comes from a now-covered frame with `intent=true`. The `app.go:177` guard drops it, and in production the order is racy.
- **Repro:** the dashboard is open and the user presses `c`. The footer shows keys, not the flash.
- **Why tests pass:** `dashboard_t54_test.go:992` accepts any "flash" log entry. The driver logs the flash on send, before the app drops it, so the assertion is vacuous.
- **Contrast:** Home's `d` alias uses `tea.Sequence(flash, push)` and works, with "Dashboard moved to F2" visible.
- **Fix, T-5.4 owner:** use `tea.Sequence(flashCmd(...), d.key(','))`. Assert the rendered footer, not the log.

## Non-blocking

- **N1 Windows OMA/registry redaction is URI/name heuristics only.** `secretText` misses `…/Auth/Pass`, `…/Pw`, `…/AccountPass`, `Pin`, `ConnectionString`, and registry `Pass` data. A planted `S3CRET…` in those rows renders in plan and `Fields:` (`TestR5OMAPlanShapes`). XML values are hidden by the `<` rule. Fix: widen `secretWords` and default `customData` for neutral names to hidden. Owner T-5.2.
- **N2 `q` quits with a dirty draft and asks nothing.** I decided this is not a blocker.
  - **Evidence:** `TestR5QuitWithDirtyDeviceSettings` and `…PasswordPolicy` show `Dirty()=true`, not in text input, and `q` returns `QuitMsg`. `H` and `ctrl+o` refuse, and `esc` asks.
  - **Why it is not a blocker:** nothing is written and no secret is involved, and `t53_bundle_workflow_test.go:327` records "q quits by design". A write in flight does refuse `q`.
  - **Why it needs fixing:** the T-4.4 brief says the veto covers "quit/back", and the loss can include editor-file drafts.
  - **Fix in W6 (`t31_bindings.go:89`):** make `refuseLeave(true)` also refuse on `!canLeave()`, with a "ctrl+c quits now" hint.
- **N3 Plan targets with spaces show `[argument hidden]`.** The cause is `SanitizeArgv` applied to `Targets` at `session/plan.go:64`.
  - **Reproduced:** a destructive recipe named "Offboard Contractor" shows `Target: [argument hidden]`.
  - **Also affected:** the same path hits workflows and any name with a space.
  - **`windowsMDMTarget` (`t52_write.go:163`):**
    - Acceptable as a stop-gap. Create/edit are mutating, so no typed phrase is involved, and `cleanPhrase` uses the real name.
    - Edit uses the policy ID. NBSP prints identically.
    - It is a symptom-only fix.
  - **Fix:** give targets their own sanitizer (safetext plus URL/userinfo stripping) instead of argv rules, then delete the workaround. Edge: a target like `--token` makes `hideNext` hide the next target.
- **N4 ASCII mode leaks non-ASCII glyphs on migrated W5 screens.**
  - Under `JC_TUI_ASCII=1`, frames still contain `─`: table header, H2 headings, status-bar rule. The cause is `lipgloss.NormalBorder` in `style/style.go:26,45,121`.
  - They also contain literal `·`, `—`, `…`, `→`. Examples: "125 payloads · release", directories "2 integrations — 2 health unknown", "password_expira…", and MFA overview `→`.
  - This confirms the known `style.TableHeader` carry-over, and it is wider than the table header. Fix centrally in `style/`.
- **N5 Insights recents are indistinguishable.** `ScreenDestination` drops the label, so recents for alice's and bob's scoped Insights both show "Directory Insights". `destination_t59.go:118`.
- **N6 The Attention widget is off for existing users with a saved widget list.**
  - **Evidence:** `IsWidgetEnabled("attention")` is false for any saved list that lacks it. Confirmed with `["user-status","mfa"]`: no Attention panel and no hint.
  - **Judgement:** acceptable, since the list is explicit, but undiscoverable. Fix: a one-time "new widget: Attention (`,` to enable)" note.
  - **Related:** a saved empty list now means no widgets, which was "all" before. The dashboard renders cards only.
- **N7 Palette SSO destination auto-runs.**
  - "SSO last 24h" opens the Insights form with service=sso and time=24h and runs the query at once (`runOnce`). It sends one read-only POST with no `search_term`, which is correct because that scope has no object. The brief said "opens a form", so this is only a wording gap.
- **N8 Smaller items:**
  - `RecipeRunActive()` is not polled by `app.go`; see Recipe runner below.
  - A stale flash ("Already on the dashboard") survives into the settings screen.
  - `bulkPreview` is Busy, so a read blocks `ctrl+o` and `H` until it ends. `esc` cancels it.

## Verified OK

- **Insights scope end to end.** All three below ran through the real App, the real `DestinationResolver` and the Insights fake.
  - **User and device detail.** `i` sends `initiated_by.username=user01` for a user and `system.id=<id>` for a device. The first page, `n` (two requests), and three follow polls (two each) all carry the filter. A poll starts 2 minutes before the newest event.
  - **Palette SSO.** It opens `service=["sso"]` with a 24h start time.
  - **Malformed scope.** Eight malformed scopes (empty value, duplicate key, bare word, user+device, bad escape, bad service, bad preset, ESC byte) made 0 requests. The screen shows "Scope error… Nothing will be queried" and the resolver flashes "Cannot open". `;;;` is the empty spec and runs unfiltered, which is correct.
  - **Both ends.** `ParseInsightsScope` is the one encoding at both ends. I did not verify the `system.id` field against a live tenant.
- **Secrets.**
  - **Apple.** Wi-Fi, PKCS12, VPN shared secret, SCEP challenge and root blob are hidden by schema paths on create and edit (existing T51 probes plus mine).
  - **Windows.** XML rows show `[embedded content hidden]`; known secret URIs are hidden.
  - **Settings and bundle.** Device-settings and password-policy plans carry no secrets. Bundle preview shows step summaries only.
  - **Recipe vars.** Vars used in a redacted slot are hidden.
- **Write paths.** The matrix covers 29 sinks × 9 scenarios:
  - Apple create (payload form, authoring), Windows OMA/registry create, device settings (sign-in, password-sync), password policy, recipe run, bundle apply, workflow.
  - Bulk delete/lock/add-to-group; detail action (mutating, destructive), add-link, remove-link, detail delete.
  - `TestT52WriteGuardEditSinks` covers Windows edit.
  - **Apple edit was in neither suite.** My probe `TestR5AppleEditGuard` runs the matrix's nine scenarios (no session, read-only, plan only, edit-after-plan, cancel, arbitrary keys, replay, confirmed) plus capital Y: 0 writes, 0 writes, 0, 0, 0, 0, 0, then 1 write and 1 on replay. Pass.
  - **Capital Y.** There is no `"Y"` confirm binding in production. `Y` is only CopyCLI on list and detail.
- **Recipe runner.**
  - **Refusals.** `jc tui`, `mcp`, `multi`, `recipe`, `auth`, `config`, `--org`, `--profile`, `--api-key`, `--region`, host flags and unknown commands are refused. Internal-class commands fall to "cannot run inside a recipe".
  - **Env.** Identity env is pinned and `JC_API_KEY` travels in the environment, never argv.
  - **Dispose.** It stops further steps and the in-flight step is not killed.
  - **Lease.** The lease is released when the executor returns, after `recipeDoneMsg` is sent.
  - **Lease outliving its screen (answer).** `App.writing()` walks every frame, so a running run screen blocks `q`, `ctrl+o` and `H` even when covered. The lease outlives its screen only on `ctrl+c`, and there the process exits while the child step finishes unobserved. So the shell cannot quit while the lease lives, except by `ctrl+c`.
- **Leave guards and palette.** `:` and `ctrl+k` open only in browse mode and are literal in text fields. Opening the palette over a dirty form only covers it. Recents isolation passes for another org, profile and region (`TestR5RecentsIsolation`).
- **Dashboard.** Partial widgets read "some data failed (see each widget)" and "unavailable: …". `,` works and F2 does not stack a second dashboard (a flash says so).
- **Frame fit.** 63 `uxStates` × {80×24, 200×50} × {default, bottom} × four modes (plain, `NO_COLOR`, `JC_TUI_ASCII`, TrueColor) gave 252 frames per mode with 0 overflow-W/H.
- **Hints.** For all 69 `uxStates`, the F1 modal contains every active binding's help text (0 missing). The state-specific `*EveryAdvertisedKeyReacts` tests in t42, t47, t51–t58 pass.

## Carry-overs for Wave 6 and 7

- **Palette session capture (W6).** `InstallPalette` and the overlay hold the session captured at install, while recents use the nav event's session. T-6.1 must rebuild or re-point both on a switch.
- **Lease and switch (W6).** `RecipeRunActive()` must gate a profile switch and drain, because the lease outlives screens. T-6.1 owns it.
- **Quit veto (W6).** Fix N2 together with the `refuseLeave` edits in T-6.1.
- **Central glyph and target sanitizer (W7).** Do N4 (ASCII borders and prose glyphs) and N3 (target sanitizer, then delete `windowsMDMTarget`).
- **Test hygiene (W7).** Make T-5.4's flash assertion visible-footer based. Add a "Y does not confirm" scenario to `TestWriteGuardMatrix` itself; today it is spread across per-screen tests.
- **Not checked:** real PTY key decoding, live Insights field names, and the Microsoft CSP catalog contents.

---

# R5 recheck (6ad82b7)

**Verdict: PASS.** B1, B2 and N1 are closed against the R5 repros, and the harness change hides nothing. I found no new blocker. B1 is a denylist, so some real `jc` flags still leak (R-a to R-d, below). I rated them follow-ups, not blockers.

### Gates
| Gate | Result |
|---|---|
| `go build ./... && go test -count=1 ./...` | PASS |
| `NO_COLOR=1` and `JC_TUI_ASCII=1` on `./internal/tui/...` | PASS, PASS |
| `go test -race -count=1 ./internal/api/... ./internal/tui/... ./internal/cmd/...` | PASS |
| `TestWriteGuardMatrix$` PASS count | 262 |
| `go vet ./...`, `gofmt -l internal`, `make lint` | clean |
| `git status` | clean (probes deleted, `t54_bindings.go` revert restored) |

### B1: closed for the R5 repro
I ran each case through the real `RecipeRunScreen` (review, then `enter` confirm), with `tok=S3CRETTOK`. The secret appears nowhere in these cases:
- `--header 'Authorization: Bearer {{.tok}}'`
- `-d '{"config":{"wifi":"{{.tok}}"}}'`
- `-d '{"pass":"…"}'`
- `--cookie`, `--jwt`, `--session`, `--mfa-code`, `--code=`
- Bypass attempts that are covered:
  - `--Header` (case)
  - `-H=…`
  - `-d=…`
  - `--data=…`
  - `-d @…`
  - a header or body slot after other flags

I also ran a 4-step run to completion with a fake dispatcher. The review and confirm views stayed clean.

**Over-redaction: no built-in recipe changed.** I rendered all 11 built-in recipes (41 step lines plus the `VARS` lines) with the old and new `recipe_match.go`, using default or dummy params. The output is byte-identical, and none of the 41 lines contains `[redacted]`. No built-in review became unreadable.

**Residual leaks (the denylist is incomplete).** I confirmed with the real binary that `jc api post` accepts `-vd BODY`, `-fd BODY` and `-dBODY`. `-H` and `--json` are not `jc` flags.

| ID | Case | Result |
|---|---|---|
| R-a | `-dVALUE`, `-vd VALUE`, `-fd VALUE` (short-flag clusters, value attached) | Value prints. `redactedCommand` only matches a lone `-d`. |
| R-b | `-d -VALUE` | Prints, because the value starts with `-` and is read as a flag name. |
| R-c | `--values Password=…` and `--values=…` (apple-mdm), `--setting uri=…,value=…` (windows-mdm), `--settings-json`, `--config` (apps), `--settings` (software), `--conditions` (auth-policies) | Print. These are body-carrying flags. |
| R-d | `--param token=…` and `/x?api_key=…` | Print. Also unchanged from before the fix. |

- **Other leaks:**
  - **Var used twice:** a var used in a hidden slot and also in a visible one (for example `/x/{{.tok}} --header 'A: {{.tok}}'`) is not marked sensitive. The check in `recipe_run.go:245` is per step and passes whenever the redacted text still contains the value. The var list then shows it.
  - **Step output:** step output (`recipe_run.go:677`) and `s.err` are never passed through `mask()`. This is unchanged from before the fix, and only matters if a command echoes the secret.
- **Over-redaction on bool flags:** a bool flag whose name matches the denylist swallows the next positional. Examples are `--sudo-nopasswd` (access-requests) and `--exit-code` (audit). It only blanks display text.
- **Suggested follow-up for Wave 6:** hide the tail and the next argument for any single-dash token longer than 2 characters. Add `values`, `setting`, `settings`, `settings-json`, `config` and `conditions` to `recipeHiddenFlag`. Longer term, move from a denylist to an allowlist of the flags built-in recipes use.

### B2: closed
- **Real App:** Home, then F2, then `c` renders `Home › Dashboard › Dashboard Settings` with the footer `Settings moved to ,  F1:help`.
- **`,`:** opens settings with no flash.
- **F2 on the dashboard:** shows "Already on the dashboard" and does not stack a second screen.
- **Revert check:** with `t54_bindings.go` back to `tea.Batch(d.key(','), flashCmd(…))`, `TestR5FixDashboardCAliasFlashIsVisible` FAILS with "flash not visible". The old `TestT54F2AndCAliasThroughBindings` still passes under that revert, so only the new test guards this.

### N1: closed
- **Synthetic catalog:** I compared the old and new `secretText` over all 11 entries in `testdata/t52_catalog.json`. No entry changed. The four hidden before are still hidden.
- **Names that must stay readable:** `PassportForWork/UsePassportForWork`, `Keyboard`, `Pinned`, `Spinner`, `Mapping`, `Shipping`, `Opinion`, `PINComplexity/MinimumPINLength` and `AllowKeyboardTextSuggestions` are all still shown.
- **Newly hidden:** `…/AllowCookies`, `UsePin`, `ConnectionStringX`, `Compass`, `Bypass` and `AllowBypass`. That is acceptable over-hiding, and none of these are in the catalog.

### Harness change: closed, nothing masked
- **List/help witness:** I regenerated the two `app-*` witnesses with the old and new `uxbaseline_test.go` and diffed them. `app-list-help-delayed.txt` is identical.
- **Dashboard witness:** `app-dashboard-config-delayed.txt` differs, and the new version is the more faithful one.
  - The old harness dropped the unexported `sequenceMsg`. The `c` step never opened settings, and the final "back on dashboard" frame was stuck on Home.
  - The new harness runs the sequence in order. Settings opens, the "Settings moved to ," flash shows, and the dashboard renders with data.
- **`-ux-check`:** both witnesses still differ from the stored files, with the "expected after T-1.1" message. That is unchanged, and the commit touches no witness files.

Not checked: real PTY key decoding and a live tenant. I did not audit every real `jc` command's flags for secret-carrying ones beyond the schema list above.

## Integrator follow-up (after recheck)

R-a..R-c closed in the next commit: short-flag clusters and attached values (`-dX`, `-vd X`, `-fd X`), dash-led values after a hidden flag (`-d -X`), and `--values`, `--setting`, `--settings`, `--settings-json`, `--config`, `--conditions`, `--param` are redacted (tests in t5fix_r5_test.go). Built-in recipe `--sort -lastContact` stays readable (test). Known edge, marked `shortcut:` in recipe_match.go: `-t -dVALUE` (cluster right after a bare flag) prints. Still open for W6/W7: R-d (`?api_key=` in URL paths), var used in both a hidden and a visible slot, step output/`s.err` not passed through mask(), bool credential-named flags over-hiding the next positional.
