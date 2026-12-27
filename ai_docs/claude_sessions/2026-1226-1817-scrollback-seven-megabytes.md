# Session: a pane's scrollback is 7 MB, not 10,000 "lines"

- Session id: `d0127311-21ef-40b0-8b6d-4683404989fb`
- Date: 2026-12-26
- Branch: `main`
- Previous session: `2026-1226-1348-find-in-pane.md`
- Ask: Next-list item N-103, then "let's make it 7MB per pane so as not to use
  too much memory".
- Commits:
  - `7a54d26` Scrollback: 7 MB a pane, where 10000 "lines" were bytes (N-103)

## 1. The limit

`maxScrollbackBytes` in `internal/terminal/ghostty.go` (was
`defaultMaxScrollback = 10000`). libghostty takes bytes, though
`vt/terminal.h` and the Go binding both document lines. Rows kept, with coloured
log lines and 50 rows on screen:

| Columns | At 10000 (before) | At 10 MB | At 7 MB (shipped) |
|---------|-------------------|----------|-------------------|
| 80 | 901 | 9049 | 6139 |
| 107 | 722 | 6840 | 4655 |
| 215 | 353 | 3405 | 2315 |
| resident memory, full pane | 1.3 MB | 9.4 MB | 6.5 MB |

At 7 MB, 300 columns keep 1609 rows and 400 keep 1219. Reading the whole buffer
takes 2 to 5 ms and a reflow about the same.

## 2. Why it was not one number

The item said "the fix is one number". Alone, that number would have shipped a
reconnect loop:

```
history sweep (every 60 s) ─▶ pane_text over 8 MiB ─▶ cathost cannot encode it
        ▲                                                       │
        └── capture failed, pane still dirty ◀── client dropped ┘
```

2000 rows (the default `history_lines`) of cell-by-cell colour, such as an image
drawn in half blocks, encode to 12 MB at 107 columns and 25 MB at 215. The short
scrollback had held that to about 4 MB, so it could not happen before.

So `requestText` now fits its reply (`internal/orchestration/textreply.go`):
too big, and it extracts fewer of the newest rows until it fits, logging once
per pane. No protocol change.

## 3. Decisions

- **The user chose 7 MB** over the 10 MB first proposed (Ghostty's own default),
  to spend less memory.
- **A byte budget, not lines converted to bytes.** The engine fixes the limit
  when a terminal is created, and panes are resized afterwards, so a line count
  would be wrong after the first resize.
- **There is a ceiling of about 14 MB**, set by find. It matches rows of a plain
  capture to rows of the buffer by counting from the top, so that capture must
  never be cut. A cell is at most 6 bytes as JSON, which puts the worst case at
  2.8 MiB of the 6 MiB a reply may carry. A test holds this at five widths.
- **A reply is capped below the frame** (`maxTextReply`, just under 6 MiB)
  because the same text travels again as a cold restore's `initial_history` and
  as base64 to a remote pane's catctl. A `create_pane` that does not encode is
  only logged, which would leave the restored pane without a shell.
- **Re-extracted, not sliced.** VT text carries its colours forward, so rows cut
  out of it would lose the ones set above.
- **Nothing tells the caller a styled capture was cut**, apart from the docs and
  cathost's log. A flag would have been a `wire` change for a case only image-like
  output reaches.
- **`history_lines: 0` left as it is**, with its cost documented: up to about
  1 MB on disk for each full pane. Saving 30 such panes took 71 ms on the loop at
  the 10 MB limit, 32 ms at 2000 lines, at most once a minute.

## 4. Checked

- Each half fails without the other: the old limit fails `TestScrollbackDepth`;
  the new limit (at 10 MB) without the cut fails `TestHostCutsAnOversizeCapture`
  with `dropping the client: … message 36047397 exceeds max 8388608`.
- Live on a scratch cathost and catway, at 10 MB: ⌘F reached row 137 of 5000; a
  4000-row half-block pane went through a history sweep with no disconnect; a cold
  restore gave both panes 2000 rows and a working shell.
- Live again at 7 MB, depth only: 12,000 lines printed, the newest 4201 kept, no
  warnings. The sweep and cold restore were not repeated at 7 MB; the tests cover
  the cut at that size.
- All of `make check` passes at 7 MB. `mkdocs` is not installed here, so the docs
  build is CI's to check.

`make check` splits into independent lanes that run together in about half a
minute: `vet-ghostty race-ghostty`, `fmt-check vet build build-pinned test`, and
`jstest`, with `GOFLAGS=-p=3` on the two Go lanes so timing-sensitive tests are
not starved.

## Left for the user

- `make macapp`, then quit and reopen Cats.app. Quitting ends the sessions inside
  it. Only panes created afterwards have the new limit.
- Scratch cathost and catway processes from sessions about 116 days ago are still
  running (catway ports 8498, 8499, 8520 and 8421). Not touched.

## Next

Closed: N-103. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: None. Full list: `ai_docs/todo/next-list.md`.
