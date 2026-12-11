---
title: The TUI runs recipe steps as isolated child processes pinned to the session
date: 2026-12-10
category: design-patterns
module: internal/tui/screen
tags: [tui, recipes, viper, authorization, concurrency, write-lease]
applies_when:
  - "Changing how the TUI executes recipe steps or any other nested `jc` command"
  - "Tempted to call NewRootCmd(), viper.Set or viper.Reset while the TUI is running"
  - "Adding a screen that starts a write which must outlive the screen"
---

# The TUI runs recipe steps as isolated child processes pinned to the session

## Context

The recipe run screen used to dispatch each step in-process through a fresh
`NewRootCmd()`. Every `NewRootCmd()` rebinds the process-global viper flag
bindings (`org`, `region`, `api_key`, ...) and the old per-step reset called
`viper.Set` while the TUI kept reading the same keys. A step could therefore
change the TUI's own profile, region or output format, and nothing could cancel
a step at the moment the screen was disposed.

## Decision

- `screen.RecipeStepRunner` (installed by `cmd.newTUIRecipeDispatcher`) starts
  one step as a child process of the current binary: an argument vector (never a
  shell string), an explicit `--org <session profile>`, and an environment with
  every identity-changing variable removed and re-set from the session
  (`JC_PROFILE`, `JC_ORG_ID`, `JC_REGION`, `JC_OUTPUT=json`, ...). No cobra tree is
  built and no viper key is written while the TUI runs. Tests inject
  `recipeProcStart`; nothing in CI executes a binary.
- The step contract is two-phase (`RecipeStepStarter`): `start` is the commit
  point and the run screen calls it with its mutex held, the same mutex `Dispose`
  and stop take. After `Dispose` returns, no further step has started. A step
  already started is not killed; it is bounded by a 5 minute timeout.
- A write lease (`recipeLease`) is taken when a run that can write starts and is
  released when the executor returns, not when the screen leaves. `Busy()` makes the
  shell refuse esc, q, ctrl+o and H while it runs (ctrl+c stays the hard quit);
  `RecipeRunActive()` reports a lease that outlived its screen.
- Nested dispatch that would start a TUI, fan out over profiles or run another
  recipe is refused by `RecipeStepPolicy` whatever the command's class.

## Consequences

`RecipeDispatcher` (one-phase) stays for compatibility; it cannot give the
exact no-start-after-Dispose guarantee. A TUI launched with `--api-key` runs its
steps with whatever `JC_API_KEY`/profile key the child resolves, not the flag.
