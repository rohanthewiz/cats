# Session: the agent grid on the phone, two live agents, four unfolded

- Session id: `063c484f-f782-4882-ae71-5bf63190825c`
- Date: 2026-12-22
- Branch: `main` in cats and cats-mobile
- Previous session: `2026-1222-0047-agent-grid.md` (the desktop grid)
- Asks, in order:
  1. "On cats-mobile show a form of the agents grid view (though only a max of
     2 would make sense on a regular phone screen and 4 on a foldable)".
  2. "Yes commit and push cats to main, then update and push cats-mobile too".
  3. `/sw`.
- Commits:
  - cats `c8c170a` Agent grid: a viewer can hold one, for the phone (N-097)
  - cats-mobile `92686c7` wire: pin cats at c8c170a
  - cats-mobile `1b66a54` app: the agent grid, two live agents on a phone and
    four unfolded

## 1. Why the server had to change

catway decides which panes a connection is streamed, and `agents.grid` refused
viewers. The phone is always a viewer, so it could only be sent the panes of
the window it follows. Several agents at once meant letting a viewer hold a
grid.

A viewer's grid chooses only what that viewer is streamed:

| | a window's grid | a viewer's grid |
|---|---|---|
| terminal sizes | sized to the tiles | untouched |
| focus | always some tile | the tile it has opened, or none |
| last agent quits | closes | stays, empty |
| `workspace.focus` and the like | leave it | go on underneath it |
| taken down by | those, or `agents.grid` | `agents.grid` only |

## 2. cats

All additive on the wire: `AgentGridParams.Max` and `.Pane`,
`AgentGridArea.Max`, and the capability `viewer.grid` (`CapViewerGrid`).

- `internal/app/agentgrid.go`: `AgentSlots.Max`. Lowering it with tiles up (a
  foldable shut) drops the tiles that need the user least. It never drops the
  tile being read, and the dropped ones are counted in `More`.
- `cmd/catway/agentgrid.go`: `setViewerGrid`. Each call states the whole grid
  (on, how many, which tile is open), so the last one sent holds.
- `Pane` is the opened tile. Its agent counts as seen when it finishes, and it
  keeps the tile if the agent quits. A window says this with `pane.focus`,
  which from a viewer would move the desk's focus.
- `closeAgentGrid` returns early for a viewer. Setting `view.ws` there would
  pin a phone that follows the primary view.
- Docs: `concepts.md`, `control-api.md`, `browser-protocol.md`.

## 3. cats-mobile

| Piece | Where |
|---|---|
| what is asked for, tiles from the layout, which rows to show | `internal/catsclient/agentgrid.go` |
| the wanted grid, one sender per socket, carried in the handshake | `app/connection.go` (`WantGrid`) |
| the screen, tile shapes, type size, the header button | `app/agentgrid.go` |
| the shell mode | `app/root.go`, `app/layout.go` |

- The grid covers the split's sidebar too, so with it up the shell draws the
  single arrangement in any window. A fold changes only the tile count.
- Tiles show a terminal's **last rows, cut in Go** (`PaneGrid.Tail`). grmob's
  `TextGrid` cannot be anchored to its bottom edge, and an overflowing Compose
  column cuts the bottom. Go is not told the system font scale, so the rows sit
  in a `Scroll` as well.
- Type is the largest that fits the terminal's width, between 8 and 11 points.
  Below that it pans sideways.
- Opening a pane that is not a tile (a notification tap) closes the grid,
  because only the tiles are being streamed.
- The header button is four drawn squares. `▦` was a smudge at that size, and
  symbol glyphs differ by phone.
- Also added: a pane whose screen is no longer streamed says "Not on screen at
  the desk now. This is the last it showed." Closing the grid leaves every
  tile's last frame behind, and it read as an agent that had stopped.

## 4. Checks

- cats: untagged build and vet, every jstest, and the race run with
  `-tags ghostty`. With three suites running at once, `cmd/catapp`
  (`TestSuperviseCathostGivesUpWhenTheBudgetIsSpent`,
  `TestSuperviseGivesUpThenRestartsOnRequest`,
  `TestStopEscalatesToSIGKILL`) and `internal/shellenv` (`TestLoginPATH`)
  failed. Both packages passed when run alone, repeatedly and with `-race`.
  Nothing in them changed. The full suites were not run again as one clean
  pass. Raised as N-102. mkdocs was not run.
- cats-mobile: vet, `go test -race ./...` and the wasm build, all against the
  published pin. Converting four busy 120x50 terminals takes 1.6 ms a pass.
- Live: a scratch catway and the wasm preview in headless Chrome, with a
  stand-in `claude` that logs every size and key it is given.

| Case | Seen |
|---|---|
| cover screen 369x905 | 2 tiles stacked, "+3 more" |
| inner screen, both ways up | 4 tiles, 2x2 |
| phone on its side 915x412 | 2 side by side |
| tabletop (two viewport segments) | the first row ends on the hinge |
| 3 agents, unfolded | two over one |
| reply from an opened tile | only that agent got the keys |
| socket dropped with a tile open | the same tile came back live |
| an agent quit | "Agent gone" for 3 s, then the grid closed up |
| terminal sizes and the desk's focus | no size event in any run; the focus did not move |

Not run on a phone or an emulator.

For next time: the preview page and catway have to share an origin, or the pair
step fails with "Failed to fetch". A small reverse proxy in front of both did
it. And cats takes 25 to 30 s to let an agent go after it exits (six missed
checks, 5 s apart), which is by design.

The scratch daemons, proxy and Chrome were stopped by id. The live instance was
not touched.

## 5. Noticed, not changed

- An agent opened from the roster still shows no output unless its tab is on
  screen at the desk. The viewer's grid could now stream it. Raised as N-100.
- Unfolded in the browser, "Pick an agent or a plugin to watch its pane here."
  runs off the right edge instead of wrapping. This session did not touch that
  code. Raised as N-101.

## Left for the user

1. Rebuild and relaunch Cats.app (`make macapp`, then quit and reopen).
   Quitting ends any session running inside it.
2. Rebuild and install the phone app (`scripts/build-android.sh` or
   `scripts/build-ios.sh` in cats-mobile).
3. Go through N-099.

## Next

Closed: None. Declined: None. Raised: N-099 (Validate), N-100, N-101, N-102
(Validate). Deferred: None. Promoted: None. Moved: None. Updated: N-097. Full
list: `ai_docs/todo/next-list.md`.
