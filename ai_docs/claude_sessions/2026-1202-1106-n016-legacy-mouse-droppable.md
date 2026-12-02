# Legacy X10 / UTF-8 mouse reports become droppable under backpressure (N-016)

Session: `8f2a6632-871a-4b66-b875-7a11c86be2d1`

## Ask

The user pasted next-list item N-016:

> Legacy X10 / urxvt mouse encodings are never droppable (the conservative
> choice). Fine while the browser encoder emits SGR.

Pasting it counted as choosing it, so it was built.

## Premise check

The premise "the browser encoder emits SGR" no longer holds as written. Mouse
input is encoded server-side by `internal/inputenc` (libghostty), and the
encoder writes **whichever format the app requested**:

- SGR (1006) when the app enables it.
- UTF-8 (1005) when it enables that without SGR.
- Raw X10 bytes (`ESC [ M cb cx cy`) when it turns on tracking
  (1000/1002/1003) and nothing else. Older ncurses programs do this.

`Encoder.wheel` emits one report per line, so one wheel event is a chunk of
several reports. A legacy-format app that stops reading could hit the exact
2026-09-22 pathology (seconds of queued scrolling), because none of those
chunks were droppable.

urxvt (1015) cannot reach a pane: `terminal.InputModes` mirrors only
SGR/UTF-8/default, so for an app that asks for 1015 the encoder falls back to
X10 bytes. That half of the item was moot.

## Change: `internal/orchestration/paneinput.go`

- **`isDroppable` recognises three formats.** It now loops through
  `droppableReports`, which parses each report by prefix: `ESC [ <` goes to
  `parseSGRMouse` (unchanged), and `ESC [ M` goes to the new
  `parseLegacyMouse`.
- **`droppableButton(cb)`** is the old wheel/buttonless-motion bit test,
  pulled out so every format classifies the same way. A legacy release is
  button bits 3 with no motion bit, so it fails both tests, just as SGR's
  `m` final does.
- **Two coordinate readings.** The legacy forms differ only in how
  coordinates are spelled:
  - X10: one raw byte each, `32 + col + 1`, so bytes `0x80+` past column 94.
  - UTF-8: one rune each, `col + 33`.

  The bytes alone do not say which one a chunk uses (raw `0xC3 0xA9` also
  reads as `é`). A chunk comes from one Encode call under one mode, so the
  whole chunk is tried raw, then as UTF-8.
- **Why the second reading is safe.** A coordinate is ≥ 33, and a UTF-8
  continuation byte is ≥ 0x80, so neither reading can swallow an ESC. Both
  readings therefore find the same reports with the same button bytes. They
  differ only in whether the coordinate bytes between reports are well
  formed. Re-framing cannot turn a chunk that holds a press or release into a
  droppable one.
- **`cb` is always one raw byte.** libghostty writes it with `writeByte` even
  in 1005 mode (`mouse_encode.zig`), so `parseLegacyMouse` never decodes it
  as UTF-8.
- Comment updates: the `isDroppable` doc has a format table, and the
  `droppableBacklog` comment notes that a legacy report is 6 bytes.

## Tests

- `paneinput_test.go`: `TestIsDroppable` gains about 20 cases covering:
  - X10 wheel up, down, and right with ctrl; many reports in one chunk;
    buttonless motion.
  - An X10 wheel at a wide column, whose raw bytes also read as UTF-8.
  - Press, drag, release, wheel-then-release, extended button 8, a
    coordinate below 1, truncated reports, and a bare prefix.
  - UTF-8 wide-column wheels (single and repeated), press, and
    wheel-then-release.
  - Bytes that fit neither reading, and a wide coordinate followed by a
    release's ESC.
  - urxvt bytes, which are not recognised.

  The old `"legacy X10 mouse" → false` case is now `X10 wheel down → true`.
- New `export_test.go` exposes `IsDroppable` to the external test package.
  An in-package test cannot import `inputenc`, because `inputenc` reaches
  `orchestration` through `browserproto`.
- New `paneinput_encoder_test.go` (`//go:build ghostty`, package
  `orchestration_test`), `TestEncoderReportsClassifyAsDroppable`. It runs the
  **real encoder's** output through the classifier: 3 formats × 9 events
  (wheel incl. multi-line and column 200, buttonless move, press, drag,
  release), under any-motion tracking. Against the old classifier, every
  X10/UTF-8 droppable case fails, so the test pins the change.

`go test ./internal/orchestration/` passes. `go test -tags ghostty
./internal/orchestration/ ./internal/inputenc/ ./cmd/catway/` passes. `gofmt`
and `go vet` (both tag sets) are clean.

## Not done

- **No live check** with a legacy-format app (e.g. one that enables 1000
  without 1006) and a free-spinning wheel. The classifier is pinned against
  the encoder's real bytes, and the queue policy is unchanged. Not raised as
  an item: value too low.
- **urxvt (1015) parsing** was deliberately not added. It would be
  unreachable code until `InputModes` mirrors 1015.

## Next

Closed: N-016. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: None. Full list: `ai_docs/todo/next-list.md`.
