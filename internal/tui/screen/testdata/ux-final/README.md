# ux-final: goldens of the migrated TUI

Written by T-7.1. These are **goldens**: `TestT71Golden` fails on any
difference. They are not the `ux-before` witnesses, which record the old TUI,
are never compared, and are protected by a digest (`TestT71BeforeWitnessesAreHistory`).

One file per state (`<state>.txt`), each with:

- monochrome frames (NO_COLOR, unicode glyphs) at 80x24, 100x30 and 200x50
  (`tiny` uses 20x6 and 40x10),
- ASCII-glyph frames at every size for the states marked `ASCII`
  (JC_TUI_ASCII, TERM=linux, NO_COLOR),
- a dark and light TrueColor **style signature** at 100x30. The stripped text of
  both looks must equal the monochrome frame, so colour can never change layout
  or words; the signature records the colours and attributes used, so a token
  change is visible in review. `differ: true` means dark and light use different
  colours there (the adaptive tokens reached the frame),
- the recorded fake side effects (no clipboard, editor, keychain or network
  was touched).

The frame is what `tui.App.View()` returns: header, body, footer. Every frame
also passed `t71Check` before it was compared: `lipgloss.Height <= h`, every
line's ANSI-aware cell width `<= w`, a header naming the profile, a one-row
footer, the state's own visible text (`Want`), its focus row (`Focus`), and the
screen's own View fitting the net body budget without the shell clipping it.
Clipping everything would not pass.

States: Home (grid, filter, pinned row), saved query reopened, list (focus
mid/bottom, read_only, filter typing, all fields, failed API, unconfigured 404,
two stacked lists, marked), batch delete plan and mixed results, detail (fields,
all fields, associations, read_only, failed, typed-name delete empty, partial,
full, mismatch and armed), create form and its validation, help modal, palette,
dashboard, Insights results and event detail, Apple payload form, Windows
OMA-URI plan, bundles, recipes, CSP catalog, long and no-org headers, and a
tiny terminal.

## Updating

Only after reading the diff of the rendered frames:

```bash
UX_FINAL_REVIEWED=1 go test ./internal/tui/screen -run TestT71Golden -ux-final-update
git diff internal/tui/screen/testdata/ux-final
```

Never use `-update` for this directory: that flag rewrites `ux-before`.
Deleting a state deletes its file; a golden with no state fails the test.

## Known observations recorded in the goldens (not defects of the suite)

- `detail-delete-*` and `bulk-plan-typed`: the typed-name prompt shows the phrase
  to type, then `Typed (N characters): [text]` with the typed text between
  brackets (so stray spaces show; invisible characters show as `<U+XXXX>`). A
  wrong enter adds `Input does not match. Edit it, then press enter.` until the
  next edit (`detail-delete-mismatch`). Before T-7.4 (R7 B1) the text was not
  echoed and a wrong enter changed nothing on screen.
- `windows-oma-plan`: creating an OMA-URI policy is `mutating` in production
  (`classifications.go`), so its plan shows `create-policy (mutating)`, no
  WARNING and no typed phrase; confirmation is `y`. An earlier version of the
  fixture's lookup classed it destructive; that was a fixture artifact
  (`TestT71ClassMirrorsManifest` now guards the lookup).
- `help-over-list`: the footer under an open help modal is empty by design; the
  modal's own last line names its keys.
