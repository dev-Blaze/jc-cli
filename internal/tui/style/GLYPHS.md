# TUI glyph inventory

Verified by scanning every non-test Go source under `internal/tui` (including comments and error strings). The allowlist below is enforced by `TestGlyphInventory`; locations list every source file containing each rune, not just rendered uses. Screens draw most of these from `Glyphs()`; every other use, and the Lip Gloss borders, is folded to one ASCII cell by `style.FoldASCII`, which `tui.App.View` applies last whenever `style.ASCII()` is true (the table below is the fold map: · → `|`, — → `-`, • → `*`, … → `~`, › → `>`, arrows → `< > ^ v`, borders → `- | + =`, blocks and spark steps → `. : - = + * #`, ▌ ▸ → `>`, ◉ ○ ☐ → `o`, ☑ ✗ → `x`, ✓ → `+`). Unicode box borders and spinner frames also come from Lip Gloss and Bubbles rather than source literals.

| Rune | Code point | Token / migration | Source files relative to internal/tui |
|---|---|---|---|
| · | U+00B7 | Folded to ASCII by `style.FoldASCII` | `app.go`, `screen/apple_mdm_payloads_authoring.go`, `screen/apple_mdm_payloads_form.go`, `screen/apple_mdm_payloads_list.go`, `screen/apple_mdm_payloads_show.go`, `screen/apple_mdm_policies_list.go`, `screen/bundle_apply.go`, `screen/bundle_detail.go`, `screen/bundle_status.go`, `screen/bundles_list.go`, `screen/device_settings.go`, `screen/directories_list.go`, `screen/mfa_overview.go`, `screen/password_policy.go`, `screen/patch_policies_list.go`, `screen/windows_mdm_csp_list.go`, `screen/windows_mdm_csp_show.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_policies_list.go`, `screen/windows_mdm_registry_form.go`, `screen/workflow_authoring.go` |
| — | U+2014 | Folded to ASCII by `style.FoldASCII` | `component/sparkline.go`, `component/table.go`, `fetch/fetch.go`, `nav.go`, `registry.go`, `screen/apple_mdm_multi_payload_guard.go`, `screen/apple_mdm_payloads_authoring.go`, `screen/apple_mdm_payloads_form.go`, `screen/apple_mdm_payloads_list.go`, `screen/apple_mdm_payloads_show.go`, `screen/apple_mdm_policies_list.go`, `screen/bundle_apply.go`, `screen/bundle_detail.go`, `screen/bundle_status.go`, `screen/bundles_list.go`, `screen/dashboard.go`, `screen/detail.go`, `screen/device_settings.go`, `screen/directories_list.go`, `screen/form.go`, `screen/home.go`, `screen/list.go`, `screen/mfa_overview.go`, `screen/password_policy.go`, `screen/patch_policies_list.go`, `screen/recipe_editor.go`, `screen/recipe_list.go`, `screen/scrollwindow.go`, `screen/table_picker.go`, `screen/windows_mdm_csp_list.go`, `screen/windows_mdm_csp_show.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_policies_list.go`, `screen/windows_mdm_registry_form.go`, `screen/workflow_authoring.go` |
| • | U+2022 | Folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| … | U+2026 | Folded to ASCII by `style.FoldASCII` | `screen/apple_mdm_payloads_authoring.go`, `screen/apple_mdm_payloads_form.go`, `screen/apple_mdm_payloads_list.go`, `screen/apple_mdm_payloads_show.go`, `screen/apple_mdm_policies_list.go`, `screen/directories_list.go`, `screen/patch_policies_list.go`, `screen/recipe_list.go`, `screen/scrollwindow.go`, `screen/windows_mdm_csp_list.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_policies_list.go`, `screen/windows_mdm_registry_form.go`, `style/glyphs.go` |
| › | U+203A | Folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ← | U+2190 | Glyphs().LeftRight (left/right pair); other uses folded to ASCII by `style.FoldASCII` | `screen/form.go`, `screen/help.go`, `style/glyphs.go` |
| ↑ | U+2191 | Folded to ASCII by `style.FoldASCII` | `screen/apple_mdm_payloads_form.go`, `screen/bundle_apply.go`, `screen/bundle_detail.go`, `screen/bundle_status.go`, `screen/directories_list.go`, `screen/mfa_overview.go`, `screen/patch_policies_list.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_registry_form.go`, `style/glyphs.go` |
| → | U+2192 | Glyphs().LeftRight (left/right pair); other uses folded to ASCII by `style.FoldASCII` | `fetch/fetch.go`, `registry.go`, `screen/apple_mdm_multi_payload_guard.go`, `screen/apple_mdm_payloads_authoring.go`, `screen/bundle_apply.go`, `screen/dashboard.go`, `screen/detail.go`, `screen/directories_list.go`, `screen/form.go`, `screen/help.go`, `screen/mfa_overview.go`, `screen/password_policy.go`, `screen/patch_policies_list.go`, `screen/recipe_editor.go`, `screen/recipe_list.go`, `screen/recipe_run.go`, `screen/windows_mdm_csp_show.go`, `screen/workflow_authoring.go`, `style/glyphs.go` |
| ↓ | U+2193 | Folded to ASCII by `style.FoldASCII` | `screen/apple_mdm_payloads_form.go`, `screen/bundle_apply.go`, `screen/bundle_detail.go`, `screen/bundle_status.go`, `screen/directories_list.go`, `screen/mfa_overview.go`, `screen/patch_policies_list.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_registry_form.go`, `style/glyphs.go` |
| ↔ | U+2194 | Folded to ASCII by `style.FoldASCII` | `screen/recipe_run.go` |
| ↳ | U+21B3 | Folded to ASCII by `style.FoldASCII` | `screen/bundle_status.go` |
| ⊘ | U+2298 | Folded to ASCII by `style.FoldASCII` | `screen/recipe_run.go` |
| ─ | U+2500 | Border; folded to ASCII by `style.FoldASCII` | `screen/apple_mdm_payloads_form.go`, `screen/apple_mdm_payloads_show.go`, `screen/windows_mdm_oma_uri_form.go`, `screen/windows_mdm_registry_form.go`, `style/glyphs.go` |
| │ | U+2502 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┌ | U+250C | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┐ | U+2510 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| └ | U+2514 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┘ | U+2518 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ├ | U+251C | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┤ | U+2524 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┬ | U+252C | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┴ | U+2534 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ┼ | U+253C | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ═ | U+2550 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ║ | U+2551 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ╭ | U+256D | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ╮ | U+256E | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ╯ | U+256F | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ╰ | U+2570 | Border; folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▁ | U+2581 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▂ | U+2582 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▃ | U+2583 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▄ | U+2584 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▅ | U+2585 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▆ | U+2586 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▇ | U+2587 | Glyphs().Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| █ | U+2588 | Glyphs().Filled / Spark; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▌ | U+258C | Glyphs().Selected; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ░ | U+2591 | Glyphs().Empty; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ▸ | U+25B8 | Glyphs().Focus; other uses folded to ASCII by `style.FoldASCII` | `screen/apple_mdm_payloads_form.go`, `screen/dashboard_config.go`, `style/glyphs.go` |
| ◉ | U+25C9 | Glyphs().Metric; other uses folded to ASCII by `style.FoldASCII` | `style/glyphs.go` |
| ○ | U+25CB | Folded to ASCII by `style.FoldASCII` | `screen/recipe_run.go` |
| ☐ | U+2610 | Folded to ASCII by `style.FoldASCII` | `screen/dashboard_config.go` |
| ☑ | U+2611 | Folded to ASCII by `style.FoldASCII` | `screen/dashboard_config.go` |
| ✓ | U+2713 | Folded to ASCII by `style.FoldASCII` | `screen/recipe_run.go`, `style/glyphs.go` |
| ✗ | U+2717 | Folded to ASCII by `style.FoldASCII` | `screen/recipe_run.go`, `style/glyphs.go` |

Spinner frames: Bubbles `spinner.Dot` (braille) / `spinner.Line` (ASCII), selected by `Glyphs().Spinner`; `component/loading.go` takes its frames from `Glyphs().Spinner.Frames` and its skeleton blocks from `Glyphs().Empty` (ASCII in ASCII/plain mode); plain mode uses static loading text. A screen using its own spinner is a defect: spinner frames are ASCII-only by `Glyphs().Spinner`.
