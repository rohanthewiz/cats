# Session: underline styles, strikethrough and the cursor's shape reach the page

- Session id: `260bf7c7-3fb7-4b80-be3b-81ec6aaa7d44`
- Date: 2026-12-29
- Branch: `main`
- Previous session: `2026-1229-1556-ced-ui-beyond-fullscreen.md`
- Ask: N-107, text styles that are lost on the way to the page. Step 2 of the
  ced UI plan.

## 1. What was lost, and where

| Style | Lost at | Now |
|---|---|---|
| Kind of underline (SGR 4:n) | the binding's `RenderCellStyle`, a bool | `terminal.Cell.UnderlineStyle` → seam `underline` → wire `u` |
| Underline colour (SGR 58) | the same place | `UnderlineColor` → `underline_color` → `uc` |
| Strikethrough | the page had no bit for it | `M_CROSSED`, drawn |
| Cursor shape | the page drew a block for all | `cursorShape` / `drawCursor` in `18-render.js` |

## 2. Decisions

- **The new fields only refine the underlined bit**, so they need no feature
  string. An old catway or client ignores them and draws a plain line; an old
  cathost sends none, which reads as a plain line. A plain underline is the
  same bytes as before.
- **The full style is read for underlined cells only.** It is a second cgo call
  and an allocation, and most screens have no such cell.
- **Palette colours are resolved in the emulator**, like fg and bg. A row cached
  with the old colour is read again after an OSC 4; a test covers it.
- **Lines are drawn by run, not by cell.** `cellW` is fractional, so a line drawn
  cell by cell has a notch at every border.
- **A line runs on under blanks.** Before, underlined spaces had none. A link's
  line is cats' own mark and stays under the text.
- **The cursor's shape counts as a change.** A bar that becomes a block in place
  changes no cell and does not move, so the row was not repainted without it
  (`curShape`).
- An unfocused window keeps the hollow block for every shape. No blinking.

## 3. Found on the way

- **The frame-builder walk hardly tested scrolling.**
  `TestFrameBuilderMatchesTheReference` compares random traffic against the
  reference. Its `Scroll` op could park the viewport in the history, where it
  stays pinned while output piles up below, and the rest of the walk compared a
  still screen. It passed on 5 shifted diffs with a floor of 5, and other seeds
  failed the floor. It now goes back to the bottom now and then: 19 to 54 over
  eight seeds, against 0 to 13. More steps did not help.
- **The strike was too low at first.** Half the cell is not the middle of the
  letters, because the line spacing is all below them. It is placed from the
  font size. Only the screenshot showed it.
- **Concealed text (SGR 8) is shown**, lost in the same struct. Raised as N-110.

## 4. Checked

| Check | Result |
|---|---|
| `make fmt-check vet build-pinned test jstest vet-ghostty race-ghostty` | pass, 43 packages untagged and 44 tagged |
| Scratch cats, headless Chrome: five kinds, own colours, wide characters, wrapped text, reversed, links, 26px font | as intended |
| The same: bar, underline, block, changed with the cursor standing still | each repaints |
| `BenchmarkTakeFrameOneCellChanged`, before and after | 49 → 53 µs |
| `BenchmarkSnapshotOneCellChanged`, before and after | 32 → 33 µs |

Not checked: Cats.app, ced, a light theme. Nothing was installed or restarted.
`mkdocs` is not installed here, so the docs were not built.

## 5. Useful later

- A scratch pane's shell reads the user's rc files and can take seconds to be
  ready. `catctl run 1 "exec /bin/sh"` and `catctl wait` on some output beat a
  sleep before a screenshot.
- To benchmark against the last commit without a second checkout: `go test
  -overlay` with the changed files mapped to `git show HEAD:<file>`.

## Left for the user

- N-107 and N-106 both take a rebuilt catway and a restarted cathost, which ends
  the sessions running in it. What to look at is in the items.
- cats-mobile still draws every underline plain and in the text's colour. It
  needs a new cats pin and support for `u` and `uc` in `app/gridview.go`. Not
  raised in its own list.

## Next

Closed: None. Declined: None. Raised: N-110.
Deferred: None. Promoted: None. Moved: N-107 → Validate. Updated: N-107.
Full list: `ai_docs/todo/next-list.md`.
