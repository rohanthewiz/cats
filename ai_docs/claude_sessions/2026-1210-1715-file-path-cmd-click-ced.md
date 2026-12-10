# Session: ⌘-click a printed file path to open it in ced at its line

- Session id: `e0656908-281a-4924-a3df-0399d8a79ee8`
- Date: 2026-12-10
- Branch: `main` (cats and ced)
- Ask: "When files are listed and I ⌘-click one, open the file in ced by
  default (make the editor configurable), at the starting line if possible."
  The screenshot was an agent's findings list: `tuple/tuple.go:441-445`,
  `segalloc.go:245-282`, `pgwire/conn.go:765-774`, …
- Commits:
  - cats `882a48a` Links: ⌘-click a printed file path to open it in the
    editor at its line
  - ced `f2c374f` Cats open-file: act on pane_open_file, and ced
    file:line[:col] (pushed)

## What was already there, and what was missing

cats already had most of the plumbing: `pane.open_file` (nearest editor pane
on the file's host, else spawn one in a split), the `pane_open_file` event,
the `editor` config section (`agents`, `command`, `spawn`) and its Settings
tab. So "make the editor configurable" was mostly done. Three gaps:

1. **No detection of plain-text paths.** ⌘-click followed URLs and OSC 8
   links only, and no agent or compiler prints paths as OSC 8.
2. **ced never subscribed to `pane_open_file`.** Its filter was
   `pane_notify`, `theme_changed`, `focus_changed`, so a running ced ignored
   every request. Only a cold spawn did anything.
3. **A cold spawn always dropped the line.** The argv was `command + path`,
   and ced's CLI took no line.

## cats changes

| Area | Change |
|---|---|
| `19-messages.js` | `filePathAt` scans the cells for path tokens: `:L`, `:L-M` (also en dash), `:L:C`, `#LL`, `(L,C)`, and Python's `File "x.py", line N`. `fileCandidate` keeps plain words and numbers out (needs an extension, a slash, or a line). `linkAt` tries OSC 8, then URL, then path. The row joiner moved out of `plainUrlAt` into `joinedRowsAt`, unchanged |
| `24-upload.js` | Hover underlines a path only after `file.stat` (anchored at the pane) says it is a file. That command resolves a relative path against the pane's live cwd on the pane's host and returns it absolute. Verdicts are cached per pane+path for 5 s, and a settled stat replays the hover. The click calls `openFileLink`, then `openInEditor` (`pane.open_file` + `pane.focus` on the answering editor). `file://` links now share `openInEditor`, so they focus the editor too |
| Mouse-capture rule | In a pane whose program captures the mouse (ced, vim), ⌘-click is also the app's gesture (ced: go to definition), so cats takes it only for a confirmed file. In a shell or agent pane an unconfirmed candidate is taken and stat'ed |
| `editor.command_at_line` | New config key, default `["ced", "{path}:{line}:{col}"]`: the argv for a cold start when the request names a line. `{col}` is 1 when absent. Used only while `argv[0]` matches `command[0]` by base name, so switching `command` to nvim alone degrades to "nvim, top of file" rather than starting ced. Must contain `{path}` (validated at load). `wire.EditorInfo` gained the field (additive; nothing downstream builds an `EditorInfo`) |
| Settings | editor tab gains *start at a line* (list) |
| Docs | `control-api.md` (spawn paragraph and a ⌘-click paragraph), `configuration.md` (key, plus a table for ced/hx/nvim/emacs), `config.example.yaml`, and `config.example.json` regenerated |

Why the user's existing config still gets the line: `config.json` spells the
whole `editor` section out, but without `command_at_line`, so the key keeps
its default on load (`TestParseEditorKeepsTheAtLineDefault`).

## ced changes (`f2c374f`)

- `internal/app/catsopenfile.go`: `pane_open_file` joins the subscription.
  Only the ced whose own pane id the event names acts. The handler expands
  `~`, resolves relative paths against the root, opens, reveals in the tree,
  goes to the 1-based line and column, and flashes
  `Opened x.go:42 (from cats)`. There is no project-root guard, unlike the
  remote handoff, because cats did the routing. A failed open leaves the
  current tab alone.
- `main.go`: `ced file:line[:col]`. The disk is asked first, so a file
  literally named `notes:2` still opens as itself. A directory drops the line.
- `goto.go`: exported `GoToLine` (1-based). It measures the screen itself,
  because `Run` has not yet, so the line is centered.
- The README usage block and `--help` mention `file:line`. The plan's §5
  item 6 is marked shipped.
- Not done: the line is lost on `ced --remote file:42`, because the remote
  request struct has no line field. Noted in the ced plan.

## Checked

Tests: new dispatcher cases (`TestOpenFileSpawnCarriesTheLine`,
`TestSpawnEditorArgv`), config validation and default merge, a jstest
`filelink.test.mjs` (39 assertions; `urlclick` updated to lift the new
helpers), and ced's `TestResolveArgs_LineSuffix`, `TestCatsOpenFile*`, and
`TestGoToLine_ExportedBeforeRun`. All of ced's tests pass. `make check`
passes apart from `TestLoginPATH` (`internal/shellenv`, which runs the real
login zsh) and three `cmd/catapp` supervisor timing tests. Those fail under
make's parallel load and pass when run alone, and neither package is touched.

Live, on a scratch catway started with `--hook-socket` (the scratch script's
default `--hook-socket none` would stop ced from reporting itself as an
editor), with the freshly built ced as `editor.command`. The browser was
headless Chrome via `cdp.mjs`, with real ⌘-hover and ⌘-click:

| Token (pane cwd `…/sc/proj`) | ⌘-hover cursor |
|---|---|
| `tuple/tuple.go:441-445` | pointer, underline covers path + range only |
| `segalloc.go:245-282` | pointer |
| `manifest.json` | pointer |
| `sync.Mutex`, `e.g.`, missing `nothing.go`, prose | none |
| tuple path without ⌘ | none |

| ⌘-click | Result |
|---|---|
| tuple path, no editor running | split spawned with `ced …/proj/tuple/tuple.go:441:1`, focused, ced showing 427–455 with 441 centered |
| `segalloc.go:245` with ced running | no new pane; new tab in that ced at 245, `Opened segalloc.go:245 (from cats)` |
| `manifest.json` with no hover first | opened in ced; the click outran the stat, so this was the pending-verdict path |
| missing `nothing.go` | plain click (focus moved to pane 1), nothing opened. The local stat beats CDP's press, so the slow-stat toast path was not reached |

The scratch instance was stopped afterwards, and no scratch ced was left
running.

## Left for the user

- **Order:** run `catctl plugin update` for the ced plugin (a git-clone
  install at `~/.config/cats/plugins/rohanthewiz.ced`, now able to pull
  `f2c374f`) BEFORE installing a catway built from `882a48a`. An older ced
  reads `x.go:441:1` as a new file of that name. Restart any running ced
  afterwards.
- Then the Cats.app hand check, raised as N-090.

## Next

Closed: None. Declined: None. Raised: N-090.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
