# Session: the Open list worked to empty (N-094, N-098, N-100, N-101, N-102)

- Session id: `2beb1975-fdc4-4bee-ad3b-72790ce6a29a`
- Date: 2026-12-23
- Branch: `main` in cats and cats-mobile
- Previous session: `2026-1222-1108-phone-agent-grid.md`
- Ask: `/work-next-list` with no arguments, unattended. One session doc covers
  the whole run; the skill asks for one every two or three items.
- Commits:
  - cats-mobile `bd0837d` app: edit a paired desk's address (cats N-094)
  - cats `03227e2` History: a jump moves the window it was clicked in (N-098)
  - cats `c766a35` Tests: wait for the event, not for a short delay (N-102)
  - cats `79039ef` Agent grid: a phone can read any pane, not only a tile
    (N-100)
  - cats-mobile `e0abcc1` wire: pin cats at 79039ef
  - cats-mobile `2381f16` app: an opened pane is live wherever it is (cats
    N-100)
  - cats-mobile `4933cb8` app: empty notes stay inside their side of a wide
    browser (cats N-101)
  - cats `a3624a2` Docs: fix a dead anchor that failed CI's strict build
  - cats `d4b2d47` Next list: N-101 closed

## 1. N-094: the phone can be told its desk moved

More has an **Edit address** row for the active desk. It takes `host`,
`host:port` or a URL, and reconnects with the same device grant and the same
pinned certificate, so a desk on a new IP needs no pairing. `store.MoveEndpoint`
writes in an order that leaves a working desk if the app dies part way. The
certificate-mismatch banner now gives the innocent reading first: the desk
moved, and another machine answers at its old address.

## 2. N-098: a HISTORY jump moves the window it was clicked in

`LedgerJump` had no idea which window asked, so it moved the primary one. It
goes through `viewBackend` now, like the other per-window commands, and records
a stop in that window's back/forward history. A jump to a pane that is a
tile of the window's agent grid scrolls it there and leaves the grid up.

## 3. N-102: four tests that lost races with a busy machine

"Up" meant "still running 150ms after it started", which is also true of a
script about to `exit 3`. A test script that stays up now says so in a file
named by its pid, and the tests wait for that or for the exit. The app's own
timeouts are unchanged.

The full run under load then showed one more of the same family:
`TestViewerGridLeavesTheDeskAlone` ranked agents by the millisecond each was set
up in. That is what had failed CI's race job on Intel macOS on 2026-12-22. The
fixture starts its agents together now (in `79039ef`).

## 4. N-100: an agent opened from the roster is live

The phone's own grid can be asked for one tile, naming the pane:

    {"on": true, "max": 1, "pane": 12}   →   pane 12 is streamed, nothing else

- `Pane` from a viewer used to be ignored unless it already had a tile. It is
  given one now, whether or not it runs an agent. When all are taken, it gets
  the one whose agent needs the user least (`AgentSlots.admit`, then the
  `shrink` that was already there).
- New capability `viewer.pane`. A server without it answers the same call with
  the agent it thinks is neediest, so the phone checks before asking
  (`Conn.Servable`) and an older desk behaves as before.
- A viewer's title is always its desk window's. It would otherwise have become
  the opened pane's, which the phone draws above the whole roster.
- A lone tile that grows into a grid opens in session order. It had no place to
  keep.
- The pane screen tells three cases apart (`Connection.PaneFeed`): waiting for
  the first screen, closed or asleep, and (older desk) not on screen there.

Why not a new command: it would have needed its own handshake field, layout
form and reconnect rule, all of which the viewer's grid already has.

Known and left: if the pane closes while it is open on the phone, the freed tile
goes to another agent, whose frames the phone is sent and does not draw until
the person leaves the screen.

## 5. N-101: two causes for one overflow

`emptyNote` was 100% wide with 24 of padding on the same node, which in a
browser is 48px wider than its parent. And the preview page drew the app in a
390px frame while the app laid out for the whole window, so the unfolded layout
was squeezed into a phone. The page gives the app the window now. For a phone's
layout, make the browser window phone-sized.

## 6. How it was checked

- cats: `make test`, `make race-ghostty`, `make jstest`, `make vet`,
  `make vet-ghostty` and `make fmt-check` all pass, run at the same time. New
  tests were seen to fail with their fix taken out.
- cats-mobile: `go vet`, `go test -race ./...` and the wasm build pass.
- Live, against a scratch cathost and catway with headless Chrome: N-094 over
  TLS with a real device grant; N-098 with the same clicks on the old and new
  builds; N-100 with stand-in agents in two workspaces no window showed, at 369
  and 707 wide, comparing `catctl panes`, the desk's title and its panes before
  and after; N-101 at 369, 707 and 1280 wide.
- `mkdocs build --strict` in a scratch virtualenv: passes after the anchor fix.
- Nothing ran on a phone or in a rebuilt Cats.app.
- CI had not finished on the last pushes when this was written. On cats-mobile
  `bd0837d` the iOS job failed because GitHub never found it a macOS runner; its
  Go, wasm and Android jobs passed.

The scratch daemons, the proxy and Chrome were stopped by id. The live instance
was not touched.

## 7. Traps

- This Mac's Chrome installs a managed extension into every new profile about
  five seconds in and reloads the tab. A headless check has to let that happen
  once and reuse the profile (now in the cats skill's live-checks).
- Building cats-mobile against an unpublished cats: a `go.work` outside both
  repos, named by `GOWORK`, listing cats-mobile, cats and `cats/buildbadge`.
- Agent detection goes by program name, so a small binary called `claude` that
  prints a line now and then is enough of an agent for a live check.

## Left for the user

1. Rebuild and relaunch Cats.app (`make macapp`, then quit and reopen).
   Quitting ends any session running inside it. N-098 and N-100 need the new
   catway.
2. Rebuild and install the phone app (`scripts/build-android.sh` or
   `scripts/build-ios.sh` in cats-mobile).
3. Go through N-099, which now also covers N-094 and N-100.

cats-todo and cats-git were left on their cats pins. The `wire` change only adds
a constant they have no use for.

## Next

Closed: N-094, N-098, N-100, N-101, N-102. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None. Updated: N-099. Open is empty; what
is left is in Validate. Full list: `ai_docs/todo/next-list.md`.
