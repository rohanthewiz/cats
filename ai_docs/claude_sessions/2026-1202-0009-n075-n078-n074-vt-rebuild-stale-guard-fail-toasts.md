# Next-list run: libghostty-vt rebuilt, a stale-build guard, failure toasts held 10s

Session: `66e040ea-709b-4cfb-9505-a8139b964d72`

## Ask

`/work-next-list` with no arguments: work every Open and Validate item that
does not need the user, committing and pushing after each one.

## Triage

Doable here: N-075 (high), N-074, N-065, plus the browser or scratch-daemon
halves of N-061 and N-064. N-078 was raised during N-075 and done right after
it, since it touches the same files.

Skipped, needing the user:

- N-009 is a user action (`catctl integration install shell zsh`).
- N-010, N-066, N-067 and N-076 are the user's call.
- N-016 is contingent: nothing to do while the browser encodes mouse input as
  SGR.
- N-037: there is no Copilot CLI session tree on this machine
  (`~/.copilot/session-state` is missing; only the JetBrains plugin's
  `~/.copilot/jb` exists), so whether copilot records context usage cannot be
  checked.
- N-063 needs a `buildbadge/vX.Y.Z` module tag pushed, which is outward-facing
  and not spelled out in the item.
- The Validate items N-001, N-013, N-014, N-054 and N-068 to N-073 need the
  rebuilt Cats.app or a real IME. N-012 needs a second machine. N-056 needs a
  real claude session in a Cats pane with the hook reinstalled. N-062 means
  restarting the user's live gonotes server. N-077 needs gemini, which is not
  installed.

## N-075: libghostty-vt rebuilt

Zig 0.15.2 was already cached in `.tools/` (gitignored), so `make vt` ran
without a download. Along the way the build script printed its "shadowing
math.h (macOS 27 SDK INFINITY fix)" step. That step had not run on this
checkout's `.tools/` sysroot before. `zig-out/lib/libghostty-vt.a` went from
2026-07-19 to 2026-12-02. `make check` then passed end to end, `race-ghostty`
included, and `TestLongGraphemeCluster` passed uncached under `-race`.
`zig-out` is gitignored, so only the list changed (`6702682`).

## N-078: the Makefile refuses a stale library

Raised from N-075. `zig-out/` is gitignored, so nothing tied the library to the
source it was built from.

- `vt-fresh` (Makefile) is now a prerequisite of `build-ghostty`,
  `test-ghostty`, `race-ghostty`, `vet-ghostty` and `binaries`, so `macapp`
  gets it too. It runs `find <inputs> -type f -newer libghostty-vt.a -print
  -quit` over `src/`, `include/`, `pkg/`, `zig-pkg/`, `build.zig`,
  `build.zig.zon` and `scripts/build-libghostty-vt.sh`. On a hit it fails and
  names the file. `VT_STALE_OK=1` skips the check.
- **A trap found by measuring first:** a cached `make vt` (0.9s) leaves the
  library's mtime alone, because zig's install step rewrites only outputs whose
  bytes changed. After a checkout that rewrites a source file without changing
  what it compiles to, the guard would have stayed on for good. So the build
  script now `touch`es the library once it has verified the build.
- It fails rather than warns, because a stale library here was a heap overrun
  shipping in cathost.
- Checks: with the script edited, the guard fired, naming the script.
  `VT_STALE_OK=1` passed. A cached `make vt` cleared it. Then N-075 was
  replayed: the library was back-dated to 2026-07-19 with `touch -t`, and
  `make race-ghostty` stopped, naming `src/terminal/c/render.zig` (the file
  `9d9730f` fixed, mtime Oct 23). `make vt` cleared it and `make check`
  passed. The guard takes about 0.1s.
- CI (`ci.yml`) and `release.yml` both run `make vt` before any ghostty
  target. A restored `zig-out` cache comes back with old mtimes, and that
  `make vt` touches it fresh.
- Docs: README and getting-started no longer call `make vt` "one-time".
  `docs/reference/build-and-packaging.md` gained a "A stale build is
  refused" subsection.

Commit `dfb5d3c`.

## N-074: failure toasts held for FAIL_TOAST_MS

There are 112 `toast(` calls across 23 part files. The rule, now written
beside `FAIL_TOAST_MS` in `34-banner.js`, sorts them into two kinds:

- **Held for 10s:** any toast reporting an attempt that failed. That is a
  reply that came back `!ok`, a caught error, or the browser refusing
  (clipboard read or write, popups). It covers 47 more sites in 17 files,
  49 with the two new-workspace ones. Among them: worktree create, open and
  remove; plugin run, install, uninstall and dismiss; host attach and detach;
  peers; settings save; runbook run (a failing step); the upload failure;
  catway's `error` event; and `cmd failed:`. Also "clipboard has no text",
  the N-070 symptom.
- **Kept at 4s:** refusals made before anything is tried. These are form
  validation in an open dialog, a locked workspace, "selection is empty",
  "no git branch for this pane" and "already running". Held 10s, they would
  still be on screen beside the answer to the corrected retry ("a peer needs
  an id" next to "added peer x").
- The plugin fan-out's tally (`pluginRunActionAll`) is held only when
  `failed > 0`.

The edits were made by a small paren- and string-aware script, keyed by file
and line, rather than by hand.

**New `cmd/catway/web/jstest/failtoast.test.mjs`:** a source sweep. It finds
every `toast(` call outside comments and strings and judges the call a
failure when its argument text matches `res.error | err | error | failed |
blocked | no text | could not | scrolled out | unavailable`. It then asserts
in both directions: every failure is held, and every hold names a failure.
One exemption, an agent that "is blocked", is a state rather than a failure.
It is listed in `NOT_FAILURES` with its reason, and each exemption must match
exactly one call. A floor of 100 calls stops a broken scanner from passing on
nothing. A mutation in each direction failed the test (an unheld
`worktree:` error, a held "worktree checkout removed"). `make jstest` and the
catway Go tests pass, and the stitched bundle `(() => { …parts… })()` passes
`node --check`.

Commit `96345ba`.

## Commits

- `6702682` next-list: close N-075, raise N-078
- `dfb5d3c` Makefile: refuse a libghostty-vt build older than its source (N-078)
- `96345ba` Hold every failure toast for FAIL_TOAST_MS (N-074)

## Next

Closed: N-075, N-078, N-074. Declined: None. Raised: N-078.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
