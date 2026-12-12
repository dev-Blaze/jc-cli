# Changelog

Release notes are generated from release-labelled pull requests; this file is where an
operator-visible migration is written down once, ahead of the release. Copy the
[TUI migration](#tui-migration) section into the release PR body.

## Unreleased

### TUI migration

The interactive TUI (`jc tui`) was reworked: one shell owns the layout, every footer and
help screen is derived from the keys that actually work in that state, every write shows a
plan first, and a session is tied to one verified organization. Some keys changed.

#### Keys: old to new

| Old key / action | New key | Notes |
|---|---|---|
| `d` delete | `D` | Old `d` only flashes "Delete moved to D" and never deletes. On the Associations tab `D` removes the link, never the object. |
| `E` edit | `e` | |
| `e` export | `ctrl+e` | See "`e` changed meaning". Apple payload forms keep `ctrl+e` for the editor. |
| `c` copy ID | `y` | On Insights events `y` copies the JSON. |
| copy equivalent CLI | `Y` | New. Only where the view maps to a real `jc` command. |
| `d` dashboard (Home) | `F2` | |
| `c` dashboard settings | `,` | |
| horizontal arrows | `h` / `l` or arrows | Outside text input. |
| `Esc` as back | `ctrl+o` back, `H` home | `Esc` closes or cancels what is in front of you; some screens keep it as their own back. |
| `?` help | `F1` (and `?` outside text) | `?` is a literal character in text fields and typed confirmations. |
| Event explain | `x` | Unchanged. `x` is not export. |

- **`e` changed meaning.** It used to export and now edits. It never does both: where a
  screen can edit, `e` edits; elsewhere `e` only flashes "Export moved to ctrl+e" and
  exports nothing. Export is `ctrl+e`.
- **Aliases expire after one release.** In this release `c` (copy ID), `E` (edit), `d` on
  Home (dashboard) and `c` on the Dashboard (settings) still work, are not advertised and
  flash the new key. **They are removed in the next release.** Old `d` as delete is not an
  alias and never executes; it keeps teaching `D`.
- **New:** `A` actions menu on a detail screen (lock, restart, reset MFA, run a command,
  bind/unbind), `space`/`V`/`A` marks and batch plans on lists, `:` / `ctrl+k` command
  palette, `P` switch profile, `f` follow in Insights results, `b` pins a query or an object.

#### Sessions, organization and roles

- The header names the profile, the verified organization, the region and `READ-ONLY`.
- **Verified organization check.** Before every session (launch, profile switch, fallback to
  the previous profile) the TUI reads `/organizations` with the active credential. Writes
  are enabled only for a credential that sees exactly one organization, with a complete
  answer, that matches the profile's `org_id` when one is set. Anything else, including a
  failed or partial lookup, makes the session read-only with a notice. **A credential that
  sees more than one organization is read-only in the TUI**, even with `org_id` set; write
  with the CLI and `--org`.
- **Switching profile is for the session only.** `P` (or the palette) never changes your saved
  `active_profile`; the starting profile is restored on exit. It starts a fresh session and
  is refused while a write, an editor, a batch, a recipe that can write or an unsaved draft
  is open, and when `--org`, `JC_PROFILE`, an API key or org override, or a host override
  fixes the identity. Region is not switched.
- A profile with `auth_profile_role: read_only` is enforced at the session for every write
  path, with or without a keypress.
- **`jc tui` is now classified `destructive`** (it was `internal`). `jc multi -- ... tui`
  therefore needs `--allow-destructive` and skips `read_only` profiles even to browse. The
  annotation is a label; the session policy is the runtime guard. See `docs/AUTH.md`.

#### Pins

- `tui.bookmarks` is read as resource pins and never rewritten. Pins live under `tui.pins`;
  object and query pins are scoped to profile, organization and region.
- **Rollback:** copy your config before upgrading. An older release ignores `tui.pins` and reads
  `tui.bookmarks` (as it was at first migration). Deleting the `tui.pins` key on this release
  makes it use the bookmarks list again. Unusable `tui.bookmarks` entries are skipped, not
  deleted, and are listed by `jc doctor`.

#### Terminal

- `tui.mouse` (default false): wheel scrolling and click-to-select; clicks never confirm.
- `tui.plain` (default false): no borders or colour, static loading text.
- ASCII glyphs with `NO_COLOR`, `TERM=linux`, `JC_TUI_ASCII=1` or plain mode. The window
  title follows the screen; `ctrl+z` suspends where supported.

#### Also changed

- Recipe runs execute each step as a child process pinned to the session; they no longer
  rewrite the TUI's own configuration.
- Plan targets with spaces in their name (workflows, recipes, Windows policies) are shown
  as typed instead of "[argument hidden]".
- Internal: the pre-migration `HelpKeys`/`StandardKeys` hint strings, the static help screen
  and several unused compatibility shims were removed; screens no longer build their own API
  client when started without a session.
