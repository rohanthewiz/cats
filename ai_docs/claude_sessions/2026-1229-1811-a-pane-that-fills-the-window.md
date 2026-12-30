# Session: a pane that fills the window

- Session id: `e0bf09c3-60a8-460c-9b5d-8baacb887483`
- Date: 2026-12-29
- Branch: `main`
- Previous session: `2026-1229-1648-text-styles-reach-the-page.md`
- Ask: N-108, a pane that fills the window. Step 3 of the ced UI plan.

## 1. What there is now

`pane.fill` gives a pane the whole of one window: no sidebar, tab bar, chat panel
or pane header.

| | |
|---|---|
| In, by hand | ⌘⇧⏎ / Ctrl+Alt+⏎, ⌘K *fill the window*, the pane's right-click menu, `catctl fill [on\|off] [pane]` |
| In, by a program | `pane.fill {"on": true, "pane": N}`, refused unless a window is typing into that pane |
| Out | the same chord, a click on the note, ⌘B, `off` |
| Ends by itself | the focus leaving the pane, or its shell exiting |

Where it lives: `cmd/catway/panefill.go` (`view.fill`), `js/43-fill.js` (chord and
note), `css/34-fill.css`, and `syncWindowMode` in `js/43-agentgrid.js`, which now
switches the page for the grid and the fill alike. On the wire: `layout.fill`,
`init.fill`, and `fit` on a pane.

## 2. Decisions

- **State of a view, like the agent grid.** Not in the session, not saved. A
  dropped socket gets it back through `init.fill`; a reload does not.
- **One rule ends it: a filling pane is the pane its window types into.**
  `dropStaleFills` runs where a moved focus is acted on (`applyModel`,
  `BroadcastLayout`, the pane's exit). No command knows about fills, so there is
  no list of commands to keep.
- **A program gets only the window that is typing into it.** An editor entering
  its focus mode always passes that; a program in the background never does.
- **The way out is the page's.** `onKey` asks `fillKey` before the find bar, copy
  mode and the pane. The note comes back at the window's top edge, which is also
  the way out on a touch screen.
- **One resize, not two.** The page sends the cells of the mode it is going to
  (`cellsIn` puts the mode's class on, measures, takes it off). A pane that asks
  can't know them, so its size is left alone until the window has reported.
- **Find and copy mode lay the header over the top row** for as long as they last.
  The terminal is not resized for them.
- **Two windows on the pane:** the one used last sizes it (`sizeWindowPanes`, was
  `sizeGridTiles`), and the other is told `fit` and scales it down.

## 3. Found by looking

The checks passed on the second and third of these. The screenshots showed them.

- **A tap near the top edge ended the fill at once.** The note came up under the
  finger and got that tap's own click. A click now counts only if the press began
  on the note.
- **The other window cut the big terminal off.** The layout that says `fit` comes
  before the frame in the new size, and only the agent grid refitted on a frame.
  Every resized frame refits now.
- **A pane whose shell exited while filling was cut off.** Its terminal is gone, so
  no smaller frame is coming. An exited pane's last frame is now scaled to its box
  wherever it does not fit, which also changes panes that never filled anything.
- **The note covered copy mode's keys.** It sits one row lower.

## 4. Checked

| Check | Result |
|---|---|
| Every job of `make check`, the race run included | pass |
| After the last fixes (JS and CSS only): `fmt-check`, `vet`, build, `jstest`, `test-ghostty` | pass |
| Scratch cats, headless Chrome, a program with kitty keys, key releases and any-motion mouse | never sent the chord or the click on the note; one resize each way |
| The same: asked for by the pane, focus moved, ⌘B, shell exit, find, copy mode, touch, reconnect, a second window | as intended |

Not checked: Cats.app, desktop Chrome, a real touch screen, ced. Nothing was
installed or restarted. `mkdocs` is not installed here, so the docs were not built.

## 5. Useful later

- A new scratch pane's shell took over 25 s to be ready while the other checks were
  running. Run live checks on a quiet machine, and wait for the program's own first
  output rather than for a time.
- Two headless Chromes both count as focused, so a click never reports a window
  coming forward. Dispatch `blur` and `focus` on the pages' `window` instead.
- `focusField` takes the focus a frame later. A script that types at once types into
  the pane.
- To see a reconnect, wrap `WebSocket` with `Page.addScriptToEvaluateOnNewDocument`
  and close the socket from there.

## Left for the user

- N-108 takes a rebuilt catway. cathost is unchanged, so its shells can stay. What
  to look at is in the item.
- ced N-185 can be built now; its text still says cats N-108 isn't. ced sends its
  own pane both ways, and `off` when it is off already succeeds.

## Next

Closed: None. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: N-108 → Validate. Updated: N-108.
Full list: `ai_docs/todo/next-list.md`.
