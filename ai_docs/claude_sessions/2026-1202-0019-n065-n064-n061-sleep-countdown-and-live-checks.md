# "sleep in Ns" on a workspace's last pane, plus live checks of N-064 and N-061

Session: `66e040ea-709b-4cfb-9505-a8139b964d72`

The second batch of a `/work-next-list` run. The first batch (N-075, N-078,
N-074) is in `2026-1202-0009-n075-n078-n074-vt-rebuild-stale-guard-fail-toasts`,
along with this run's triage.

## N-065: the exited header says "sleep in Ns" where that is what happens

On a workspace's last pane, the auto-close countdown ends in the workspace
going to sleep (`Session.RetirePane`), but the header said "close in Ns".

- **Wire.** `wire.PaneExited` gained `AutocloseSleeps bool
  json:"autoclose_sleeps,omitempty"`. It is additive within protocol v1, so an
  old client ignores it and says "close". Nothing downstream reads the
  countdown (cats-mobile has no `AutocloseMS`), so cats-mobile and cats-todo
  keep their `go.mod` pins. Propagating an omitempty field nobody reads would
  have been two commits for nothing.
- **Model.** The new `Session.RetireSleeps(id)` (`internal/app/sleep.go`) is
  the exported form of `retireSleeps`. It says what the outcome would be, and
  `CanRetirePane` still says whether retiring is allowed at all.
- **catway.** `orch.paneExitedMsg` (`reap.go`) builds the message for both
  senders: the first exit (`daemon.go`'s pane_exited path) and a late
  joiner's chrome (`sendPaneChrome`). It reads the outcome at send time. The
  alternative was to store it when the countdown is armed, but then a window
  joining after a mid-countdown split would be told the old outcome. A window
  that drew "sleep" before such a split keeps it until its next
  pane_exited. That is harmless, because `RetirePane` decides again when the
  timer fires.
- **Browser.** `startAutoclose(p, ms, sleeps)` stores `p.autocloseSleeps`,
  cleared with the countdown so a later countdown cannot inherit it.
  `autocloseText` picks "sleep" or "close". The run carries a tooltip ("the
  workspace's last pane: the workspace goes to sleep, and a click wakes it").
- **Docs.** `configuration.md` gained a bullet, `session-model.md` a
  sentence, and `browser-protocol.md`'s `pane_exited` row the field.
- **Tests.** `TestRetireSleepsAgreesWithRetirePane` (only pane, sibling, back
  to only pane, placeholder, unknown).
  `TestAutocloseAnnouncesTheSleepOnAWorkspacesLastPane` covers the first
  exit, a late joiner and `keepPane` re-sending with neither field. It failed
  with the helper's assignment removed. The sibling test now asserts no sleep,
  and `autoclose.test.mjs` has a sleep block. `make check` passed.

Commit `e343027`.

## Live run: scratch cathost and catway

The setup was all in `scratchpad/live/` and left the user's own catway,
config and plugins alone:

- XDG dirs, `CATS_PLUGINS_DIR`, `CATS_BIN_DIR` and `CATS_CONFIG` pointed
  there, with `panes.autoclose_exited: "30s"`.
- The first start failed with `bind: invalid argument`: the scratchpad's
  absolute socket paths are longer than macOS's ~104-byte `sun_path`. Both
  daemons were restarted from inside the directory with relative socket
  paths (`-socket h.sock`, `--control-socket c.sock`), with
  `CATS_CONTROL_SOCKET=c.sock` for catctl.
- `bin/cathost -socket h.sock -persistent -idle-timeout 0
  -manifest-update=false …` and `bin/catway --addr 127.0.0.1:8532 --auth none
  --persist=false …`.
- Pane input went through `catctl send <pane> exit; catctl run <pane>`.

**N-065, seen.** `catctl new-ws n065` made w2 with one shell, and
`catctl split h 1` gave w1 a second pane. Both exited at 00:15:04. Headless
Chrome screenshots of `/?ws=w2` and `/?ws=w1`, taken through the late-joiner
chrome path, read `exited (0) — sleep in 28s` and `exited (0) — close in 24s`.

**N-064, closed.** At 00:15:34, `catctl workspaces` listed w2 with
`asleep: true`. Pane 2 was retired, and pane 4 was the sleep placeholder.
catway logged `WARN catway: workspace w2 put to sleep — its last pane (2)
exited cleanly`. After a catway restart, a fresh `n064` workspace slept the
same way (00:19:06), and the sidebar screenshot showed it under ASLEEP with ☾.
The item asked for the check in a rebuilt Cats.app, which runs this same
catway. `cmd/catapp/daemonlog.go` writes catway's stderr through
`dlog.Classify`, which keeps every `WARN` line, so the app step adds nothing
specific. Closed.

**N-061, closed.** After `make binaries` at a clean 81ab756 and a catway-only
restart (the persistent cathost stayed up), `badge-cdp.mjs` drove headless
Chrome (`--remote-debugging-port=9333`, its own user-data-dir) with Node 22's
built-in WebSocket and real `Input.dispatchMouseEvent` / `dispatchKeyEvent`
input:

| step | `#panetip` |
|---|---|
| hover +150ms | hidden |
| +598ms, after a 1px drift | shown: BUILD 81ab756 · COMMIT subject · WHEN `2026-12-02 00:17 · 1m ago` |
| leave | hidden |
| back within 800ms warm window, +60ms | shown |
| back after the window lapsed, +120ms / +570ms | hidden / shown |
| mouse press | hidden |
| Shift key | hidden; a move straight back +80ms still hidden (warm window cleared) |
| `window` blur (dispatched; headless has no second window) | hidden |

The badge is `small.build-badge.hash`, 10.35px, right after "Cats Mux". The
dirty build earlier read `f5e40d7*`. Commit `a6b7e68`.

All three scratch processes were stopped by their recorded PIDs.

## Commits

- `e343027` Exited header says "sleep in Ns" on a workspace's last pane (N-065)
- `81ab756` next-list: close N-064
- `a6b7e68` next-list: close N-061 (and the ASLEEP screenshot on N-064)

## Next

Closed: N-065, N-064, N-061. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
