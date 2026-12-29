# Session: what limits ced's UI, and frames that are never torn

- Session id: `55972a48-9202-4287-a515-df4c5063c118`
- Date: 2026-12-29
- Branch: `main`
- Previous session: `2026-1229-1332-focus-mark-moves.md`
- Ask: can ced take fullscreen control of its pane, as Claude Code's
  `/tui fullscreen` does, to push its UI further? Then: turn the plan into
  Next-list items and start on the first.
- Commits: cats `ce43c24` A pane is not sent halfway through a redraw (N-106);
  ced `3aad3e0` A frame sends only the cells that changed (N-179)
- ced's half has a doc of the same name in `../ced/ai_docs/claude_sessions/`.

## 1. The answer

`/tui fullscreen` moves Claude Code from the terminal's scrollback to its
alternate screen, with mouse capture and only the visible part drawn (its docs:
code.claude.com/docs/en/fullscreen). ced is a tcell program and has always run
that way. In a private PTY its modes read: alternate screen, any-motion mouse
in SGR, kitty keys, focus reports, bracketed paste. There is no such switch
left to throw. What holds ced back is elsewhere:

| Limit | Found | Item |
|---|---|---|
| Wasted redraws | about 19 KB sent per keystroke | ced N-179, built |
| Torn frames | cathost sent panes mid-redraw | cats N-106, built |
| Lost styling | underline is one bit from `terminal.Cell` on; strikethrough and the cursor's shape reach the page and are not drawn | cats N-107, ced N-180 |
| Not the full window | zoom fills the tab only; ced has no focus mode | cats N-108, ced N-181 |
| One editor view | a split is a second ced, with its own undo and unsaved text | ced N-182 |
| No images | libghostty-vt is built with kitty graphics; cats never reads a placement | cats N-109, ced N-183 |

Two things stay out of reach without a protocol of cats' own: scrolling by less
than a row, and more than one font size in a pane. Neither is on the list, nor
are HTML overlays, which could not work outside cats.

## 2. N-106: a pane is not sent halfway through a redraw

`internal/orchestration/synchold.go`. A program brackets a redraw with
`CSI ?2026h` and `CSI ?2026l`. cathost read that mode and reported it, and
`flushDirty` never looked at it.

- The flusher skips a pane whose program is mid-redraw. It asks under the same
  lock as the snapshot, because `readPump` can feed the start of a new redraw
  at any moment in between.
- The frame is sent **at the `l`**, by `readPump`, before any later byte is
  fed. Waiting for the next tick would starve a program that draws frames back
  to back: it is inside one at almost every tick.
- After a second (`Host.SyncHoldMax`, the limit Ghostty uses) the pane is sent
  as it is, and not held again until the mode has been seen to end.
- A resync is not held: a window that just opened needs something to show.

## 3. Checked

| Check | Result |
|---|---|
| `make build test vet`, `make test-ghostty` | pass, 43 and 44 packages |
| `-race` on `internal/orchestration`; `make fmt-check vet-ghostty` | pass |
| the two frame tests with the hold off | both fail |

End to end, with a real ced in a test cathost at 200×60, 400 wheel notches 6 ms
apart, reading ced's line numbers in every frame. A torn frame has a gap in
them. One run each:

| ced | hold | frames | torn |
|---|---|---|---|
| before N-179 | off | 145 | 4 |
| before N-179 | on | 165 | 0 |
| after N-179 | off | 164 | 7 |
| after N-179 | on | 164 | 0 |

Not checked: a real window. Nothing was installed or restarted.

## 4. Useful later

- To run a throwaway test against `internal/` packages without a file in the
  repo: `go test -overlay x.json`, with `{"Replace": {"<repo path>/zz_test.go":
  "<scratch path>"}}`. It also swaps a source file, which is how the tests were
  shown to fail without the fix.
- ced run from a test needs `env -i` with its own `HOME` and
  `XDG_CONFIG_HOME`, or it finds the host's sockets and the user's session.

## Left for the user

N-106 takes a rebuilt and restarted cathost, which ends the sessions running in
it. What to look at is in the item.

## Next

Closed: None. Declined: None. Raised: N-106, N-107, N-108, N-109.
Deferred: None. Promoted: None. Moved: N-106 → Validate. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
