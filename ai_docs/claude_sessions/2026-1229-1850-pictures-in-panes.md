# Session: pictures in panes

- Session id: `1f8bc129-3aa5-4392-bbc7-b11a03e47fa8`
- Date: 2026-12-29
- Branch: `main`
- Previous session: `2026-1229-1811-a-pane-that-fills-the-window.md`
- Ask: N-109, Kitty graphics in panes. Step 5 of the ced UI plan.

## 1. What there is now

A program in a pane can show pictures with the Kitty graphics protocol: over the
text, under it, or under the cells' background colours, and by Unicode placeholders
(what ced N-183 wants).

```
 program ─ESC_G─▶ engine ─▶ Snapshot.Images ─▶ Frame.images ─▶ pane_frame/diff.images
                    │        (place + key)                           │
                    │                                    page: key not in its cache?
                    └── request_image / image_data ◀── GET /pane-image/<pane>/<key>
                               (PNG, once per key)
```

| Piece | Where |
|---|---|
| placements, placeholders, keys, PNG | `internal/terminal/image.go`, `ghostty_images.go`, `diacritics.go` |
| the seam: feature `images` | `internal/orchestration/images.go`, `protocol.go` |
| the HTTP route and the cell size | `cmd/catway/paneimage.go` |
| the page's cache and drawing | `js/18-images.js`, called from `paintCells` |
| limits and fixes in the engine | `third_party/libghostty-vt`, every change marked `(cats)` |

## 2. Decisions

- **Pixels go over HTTP, not the WebSocket.** A large picture never sits in front
  of a keystroke's echo. The seam has only the one connection, so there the daemon
  sends 256 KiB pieces and waits while frames are queued.
- **The key is a hash of the pixels.** A program that sends the same picture again
  costs nothing further on. catway keeps no copy; the page does, up to 128 MB decoded.
- **The last picture stays until the next one under its number has loaded.** That
  is how programs animate, and without it every frame blinks.
- **Only pictures inside the escape sequence.** By path, temporary file or shared
  memory, the daemon would open what a program names.
- **Bounds are the engine's:** 64 MB of pixels a screen, 16 MiB a command, 1024
  pictures and 1024 placements.
- **The cell's pixel size is one for the session**, from the window that reported
  last, at the workspace's type size even while the agent grid is on. A daemon
  without `images` isn't sent a resize that changes only that.
- **Not done:** the protocol's own animation (`a=f`), which the engine refuses.

## 3. Found on the way

- **After `ESC c` no picture ever showed again.** Reset marks the cursor's pin as
  garbage and a new placement copied the mark. Found by the limit test.
- **Delete by range removed pictures outside the range** (`or` for `and`). Two of
  upstream's own tests had the wrong result written into them; I changed them to
  what the spec says.
- **A faint line across a picture, seen in a screenshot.** `drawBand` clipped at a
  row's edge, which falls between device pixels when the grid is scaled to fit. It is
  older than pictures: any coloured background had it. The band is now cut in whole
  device pixels.
- **Why the test missed it:** the fake canvas had no partly covered pixels, and the
  walk's 24×12 pane happened to scale to whole ones. With both changed, the old
  painter diverges on 220 of 300 steps and the new one on none.

## 4. Checked

| Check | Result |
|---|---|
| Every job of `make check`, the race run included | pass |
| `zig build test-lib-vt` for kitty, storage, Screen and the C API | 1104 of 1106 pass, 2 skipped |
| Scratch cats, headless Chrome, in 7 scenes: a window that painted every change against one freshly opened | the canvases are identical |
| Cell size in the pane, then after ⌘= twice | 17×36, then 19×40 |
| 43 pictures fetched in one run | all 200, none twice |

The scenes: three layers, text written over the pictures, scrolled half off, 40
frames under one number, deleted, after a reset, placeholders.

Not checked: Cats.app, a remote cathost, any real program (`kitten icat`, chafa,
timg and yazi are not installed here; a script did the drawing). Nothing was
installed or restarted. `mkdocs` is not installed here, so the docs were not built.

## 5. Useful later

- To compare painting live, hash `canvas.toDataURL()` in two windows and reload one
  first. It proves more than a screenshot, and takes seconds a scene.
- `catctl run` echoes the command line, so waiting for a marker needs one that the
  line itself doesn't contain: `echo do''ne-1`.
- An update of the vendored engine has to carry the `(cats)` changes over. Their
  tests are in `graphics_exec.zig`, after the comment that says so.

## Left for the user

- N-109 takes a rebuilt catway **and** a restarted cathost, which ends its shells.
  What to look at is in the item.
- ced N-183 can be built now if it is wanted; its text still says cats N-109 isn't.

## Next

Closed: None. Declined: None. Raised: N-111.
Deferred: None. Promoted: None. Moved: N-109 → Validate. Updated: N-109.
Full list: `ai_docs/todo/next-list.md`.
