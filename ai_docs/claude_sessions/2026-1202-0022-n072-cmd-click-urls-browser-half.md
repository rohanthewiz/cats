# ⌘-click on plain-text URLs: the browser half checked live (N-072)

Session: `66e040ea-709b-4cfb-9505-a8139b964d72`

The third and last batch of a `/work-next-list` run. The earlier batches, and
the run's triage, are in `2026-1202-0009-n075-n078-n074-vt-rebuild-stale-guard-fail-toasts`
and `2026-1202-0019-n065-n064-n061-sleep-countdown-and-live-checks`.

## Why N-072, and why only half

Once the open items that needed no user input were done, every remaining one
needed the user. Of the Validate items, N-072 is the one whose check is half
browser and half Cats.app, and the browser half can be run here with the
DevTools-protocol driver written for N-061. So it was run, and the item was
narrowed to what only the app can show. Nothing in the product changed.

## Setup

The same scratch layout as the previous batch (`scratchpad/live/`: own XDG
dirs, plugins and bin dirs, config, relative socket paths), run fresh with
the clean 81ab756 binaries. `cathost -persistent …`, `catway --addr
127.0.0.1:8532 --auth none --persist=false …`, and headless Chrome with
`--remote-debugging-port=9333` and its own user-data-dir.
`urlclick-cdp.mjs` drives the page with Node 22's built-in WebSocket and
real `Input.dispatchMouseEvent` / `dispatchKeyEvent` events (modifiers 4 =
⌘, 2 = Ctrl). It uses `catctl run` / `capture` (whose output is JSON
`{text}`) for the pane side.

The link target is `http://127.0.0.1:9/…`, loopback's discard port, so a
followed link opens a tab that fails locally and sends nothing anywhere.

## Results

`navigator.platform` was `MacIntel`, so ⌘ is the link modifier
(`linkModHeld`). The grid was 95×30 (`stty size` in the pane). The cell
geometry came from the `#panes canvas` rect.

| check | result |
|---|---|
| hover a wrapped 154-character URL, no ⌘ | cursor default |
| ⌘ down, pointer still (`onLinkModKey` replay) | `pointer` |
| ⌘ held, move onto the wrapped half | `pointer` |
| underline (screenshot `n072-underline.png`) | from `http` on row 0 to the final `Z` on row 1, stopping before ` now.` |
| ⌘ up | default |
| ⌘-click | exactly one new tab, URL equal to the whole URL |
| Ctrl-click | nothing opened (on a Mac Ctrl is not the link modifier) |
| vim `-u NONE -N -c 'set mouse=a ruler'`, ⌘-click a URL on line 3 | opened `…/n072vim?x=1`; ruler stayed `1,1` |
| plain click at the same cell (control) | ruler `3,12`: vim does receive clicks |

**Left for Cats.app.** ⌘-click should land in the default browser and not a
Cats window (`catsSameOrigin`). Ctrl-click should open the pane menu. macOS
makes Ctrl-click a right-click at the NSEvent level, which CDP's synthetic
input never reaches, so this cannot be tested headless. And "open in new
window" should still open a Cats window. N-072 stays in Validate with its text
updated to say so.

The three scratch processes were stopped by their recorded PIDs.

## Commits

- `e03c555` next-list: N-072's browser half checked live; Cats.app routing left

## Next

Closed: None. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-072. Full list: `ai_docs/todo/next-list.md`.
