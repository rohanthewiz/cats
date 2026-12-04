# 2026-12-04 12:23 — Pairing QR did not scan from a cats pane: block elements drawn as rects (N-083)

Session: `00cf6950-dced-4a12-9924-d2da5c824eea`

Run from the cats checkout. Only cats changed; cats-mobile was read and left
as it was.

## Requests, in order

1. "cats-mobile doesn't properly scan the pairing code"
2. `/sw`.

## Investigation

The report named cats-mobile, so that was the first suspect.

- **cats-mobile has no scanner.** `app/pair.go` says camera scanning is
  deferred (grmob's CameraView plus gozxing is on its roadmap). The working
  path is the phone's camera app reading the QR and handing the `cats://pair`
  link to the app. The app registers that scheme (`scripts/lib.sh` stamps it
  onto the grmob shell), and `app/deeplink.go` puts the link in the Pairing
  link field without acting on it. Nothing there looked broken.
- **The encoder (`internal/qr`) is correct.** It is hand-written, so its own
  test decoder could share a misreading of the spec. To rule that out, it was
  copied into a scratch module and decoded independently with
  `github.com/makiuchi-d/gozxing`, at every payload length up to version 10.
  There were 0 failures.
- **The on-screen render was the defect.** A realistic 160-byte pairing URI
  (version 9) was printed in a scratch cats pane (`scratch-cats.sh`, port
  8532) and screenshotted with headless Chrome via `cdp.mjs`. gozxing could
  not find the code. Run lengths measured down a column of the PNG showed
  each 35px terminal line split as 15px fg and 20px bg, with a 1px light seam
  between lines (`D…:35 L…:1 D…:15 L…:20`).

### Cause

`paintCells` drew every glyph with `fillText(ch, px, py + 1)`. A font draws
`▀` inside its em box, but `cellH` includes line spacing, so the "upper half"
was 43% of the cell. The `+1` baseline nudge left a 1px strip of the cell
background above every line. The QR is drawn in `▀` cells with explicit fg
and bg (`qr.Terminal`, Color mode), so its module rows alternated between
15px and 20px with seams through the dark runs. That put the timing pattern
off the grid a scanner expects.

## What changed

- **`cmd/catway/web/js/18-render.js`**: `blockShape(cp)` maps U+2580–U+259F
  (half blocks, lower and left eighths, ▐ ▔ ▕, ░▒▓ shades, and all ten
  quadrants) to rects in cell fractions. `drawBlock` fills them, overshooting
  by 0.5px on the cell's right and bottom edges the way background rects
  already do, so runs of cells show no seams. Shades are a flat
  `blend(bg, fg, n/4)` colour through the existing fill cache. The glyph pass
  calls these in place of `fillText` for those code points. Box drawing
  (U+2500–U+257F) still goes to the font. Ordinary text pays one range check.
- **`cmd/catway/web/jstest/render.test.mjs`**: lifts the two new functions.
  The random incremental-vs-full walk now includes `▀ ▓ ▚`. New assertions pin
  the shape table, and a pixel column check shows a stack of `▀` cells paints
  exactly CELL_H/2 fg over CELL_H/2 bg with no `fillText` call.
- **`cmd/catctl/pair.go`**: the hint under the QR said "Scan with the cats
  mobile app", which sent people looking for a scan button that does not
  exist. It now reads "Scan with the phone's camera (it opens the cats app),
  or open this link on the device:".

## Checks

| Check | Result |
|---|---|
| gozxing on `internal/qr` output, every payload length up to version 10 | 0 failures |
| Scratch pane screenshot, old renderer (two runs) | DECODE FAIL both; 15/20px split, 1px seams |
| Scratch pane screenshot, fixed renderer (two runs, plus one with line numbers) | decoded the exact URI each time; modules 17–18px, 4-module quiet zone top and bottom |
| `make check` | pass (Go untagged plus every jstest; render: 34 assertions) |
| `go test ./cmd/catctl/` | pass |

The A/B was done by building the scratch instance from `HEAD`'s
`18-render.js`, then restoring the fix. One early screenshot showed only a
2-module top quiet zone. That was the first run on a fresh scratch shell,
where the top QR line had scrolled away. Reruns, including a run with every
line numbered, showed all 31 lines in place.

Scratch helpers were left in the scratchpad: `qrcheck/` (a copied encoder,
`qrprint`, `qrdecode`, a run-length meter, and a screenshot-vs-ideal
comparator) and `drv/shot.mjs`. The scratch instance was stopped.

## Left for the user

- `make macapp` and a Cats.app relaunch (this ends the panes), then
  `catctl pair` in a pane, scanned with the Fold 6's camera. That is N-083's
  check, and it is also what N-082's step 3 now depends on.
- Install was not run this session. The web UI is embedded in catway, so the
  live desk still serves the old renderer.

## Next

Closed: None. Declined: None. Raised: N-083 (in Validate). Deferred: None.
Promoted: None. Moved: None. Updated: N-082 (step 3 depends on N-083's
fix). Full list: `ai_docs/todo/next-list.md`.
