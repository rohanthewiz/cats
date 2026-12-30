# Terminal and input

Two packages, two directions of the same pipe.

* **`internal/terminal`** — the VT emulator: PTY bytes in, a cell-grid
  `Snapshot` out.
* **`internal/inputenc`** — the reverse: structured input events in, VT byte
  sequences out.

Both wrap **libghostty-vt**, which is why they cannot drift apart.

## The `Emulator` seam

```mermaid
flowchart LR
  IFACE["terminal.Emulator interface<br/>+ Snapshot / Cell / Cursor / InputModes<br/>pure Go, always compiles"]
  GHOST["terminal/ghostty.go<br/>-tags ghostty, CGO"]
  LIB["go-libghostty -> libghostty-vt.a<br/>vendored Zig source"]

  IFACE -.->|"implemented by"| GHOST
  GHOST --> LIB
```

The interface and value types are pure Go and **always** compile. That is what
lets `internal/app`, `internal/layout`, `internal/browserproto` and the rest be
tested with a plain `go test ./...` — no Zig, no CGO, no `PKG_CONFIG_PATH`. The
concrete implementation lives behind `-tags ghostty`.

### `Snapshot`

| Field | Notes |
|-------|-------|
| `Cols`, `Rows` | grid dimensions |
| `Cells [][]Cell` | `[row][col]`, each row exactly `Cols` long |
| `Cursor` | viewport position, visibility, DECSCUSR style |
| `DefaultFg`, `DefaultBg` | what a `nil` cell colour resolves to |
| `HasHyperlinks` | lets the frame builder skip the per-cell OSC 8 scan when there are none |
| `Scroll` | `ScrollMetrics`: offset from bottom, available history lines, viewport rows |
| `Images` | the pictures on the viewport and where each goes; see [Pictures](#pictures) |

A `Cell` is one grapheme cluster plus resolved styling; `nil` fg/bg mean "use the
terminal default", and they are resolved to concrete colours before crossing the
seam. An underlined cell also says which kind of line it has (single, double,
curly, dotted or dashed) and the line's own colour, `nil` when it takes the
text's. A concealed cell (SGR 8) keeps its text and is marked `Invisible`; the page
draws only its background, and copying or finding it works as for any other. Blinking
(SGR 5) is not carried: nothing cats draws blinks.

A row is read from the engine in one cgo call, by a loop in C
(`internal/terminal/ghostty_row.go`), and only when the engine says it changed.

### Pictures

A program can put pictures in a pane with the
[Kitty graphics protocol](https://sw.kovidgoyal.net/kitty/graphics-protocol/). Each
entry of `Snapshot.Images` is one placement, in cells: where it goes (`X`, `Y`, `W`,
`H`, fractional, and off the grid's edge when it is partly scrolled away), which part
of the picture (`SrcX` … `SrcH`, in its own pixels), its layer (`Z`) and a `Key`.
Pictures held in place by Unicode placeholder characters come out the same way, and
their cells read as blanks.

The key stands for the pixels: a hash of the picture's content, so the same picture
sent again keeps its key and a new one under the old number gets another. A snapshot
never holds pixels. `Emulator.Image(key)` gives them to whoever asks, for as long as
the picture is in the terminal.

What a pane may hold is bounded, because the bytes come from whatever runs in it:

| Limit | Value |
|-------|-------|
| decoded pictures, per screen (main and alternate) | 64 MB; past it pictures are dropped, those not on screen first, then the oldest |
| one picture as it is sent | 16 MiB |
| pictures, and placements, per screen | 1024 each |

Raw RGB and RGBA pixels (also zlib-compressed) and PNG are accepted, and only in the
escape sequence itself. The protocol's other ways of sending, by file path, temporary
file or shared memory, are off: they would have the daemon open whatever a program
names. Animation frames (`a=f`) are not supported; a program animates by sending the
next picture under the same number.

Programs size pictures by the pixels in a cell, so a pane's terminal knows them: the
page reports its cell size, and it reaches the program as `TIOCGWINSZ`'s pixel fields
and as the answers to `CSI 14 t`, `CSI 16 t` and `CSI 18 t`.

### Text extraction

`TextScope` picks what `ExtractText` reads: `TextVisible` (the current viewport)
or `TextRecent` (the last N lines of scrollback plus active area, `0` = the whole
buffer). Options select VT-encoded vs plain, and whether soft-wrapped lines are
rejoined.

This is the machinery behind `capture`, and behind the scrollback seeds that
[persistence](persistence.md) writes.

## Input modes

`InputModes` is the state that decides how a keystroke is encoded:

| Mode | Effect on encoding |
|------|--------------------|
| `AlternateScreen` | affects UI decisions more than encoding |
| `ApplicationCursor` (DECCKM) | arrow keys as `SS3` vs `CSI` |
| `BracketedPaste` | wrap pastes in `CSI 200~` / `CSI 201~` |
| `FocusReporting` | send focus in/out reports |
| `MouseMode` | off / X10 / press+release / button-motion / any-motion (modes 9, 1000, 1002, 1003) |
| `MouseEncoding` | default / UTF-8 (1005) / SGR (1006) |
| `MouseAlternateScroll` | wheel becomes arrow keys (mode 1007) |
| `SynchronizedOutput` | the program is in the middle of a redraw (mode 2026): cathost holds the pane's frame until it is done, for at most a second (see [Why frames are coalesced at 60 Hz](../architecture/request-lifecycle.md#why-frames-are-coalesced-at-60-hz)) |
| `KittyKeyboardFlags` | `0` = legacy; otherwise the kitty keyboard protocol's active flag set |
| `ModifyOtherKeys` | xterm XTMODKEYS (`CSI >4;Nm`) |

Two of these need care. `ModifyOtherKeys` is **not** surfaced by libghostty-vt, so
the emulator leaves it false and the orchestration host injects the value from its
own raw-stream scanner before reporting `pane_modes`. And `MouseAlternateScroll` is
a *policy* layered above the encoders — ghostty implements it in its Surface, not
its encoder — so `inputenc` implements it in pure Go.

## Encoding input

```mermaid
sequenceDiagram
  participant FE as front end
  participant GW as catway loop
  participant KB as keybinding interception
  participant ENC as inputenc.Encoder
  participant TH as cathost

  FE->>GW: key {code: "KeyC", key: "c", mods: CTRL}
  GW->>KB: is this a cats binding (copy mode, palette, ...)?
  alt intercepted
    KB-->>GW: handled locally, no PTY write
  else passes through
    GW->>ENC: Encode(event, pane.modes)
    Note over ENC: ghostty's own key encoder:<br/>kitty protocol, modifyOtherKeys,<br/>DECCKM, legacy — all native
    ENC-->>GW: VT bytes
    GW->>TH: input {pane_id, data}
  end
```

The pure-Go half of `inputenc` is the W3C `KeyboardEvent.code` → ghostty key-name
mapping (`"KeyA"` → `a`, `"Digit0"` → `0`, `"ArrowLeft"` → left, …) and the
alternate-scroll fallback. Everything else delegates.

Wrapping ghostty's encoders rather than reimplementing them retired the previous
pure-Go encoders **and** their known kitty bits-2/8 degradation. The full protocol
is now encoded natively: disambiguate, report-event-types, report-alternates,
report-all-keys, report-associated-text.

### Mouse modifiers

A keystroke can carry all four modifiers to a pane — under the kitty keyboard
protocol ⌘ arrives as its own "super" bit. A pointer event cannot. Every mouse
report format (X10, UTF-8, SGR) has exactly three modifier bits — shift 4, alt 8,
ctrl 16 — and ghostty's mouse encoder reads exactly those, so a super flag on a
mouse event is silently dropped and a ⌘+click would reach the pane as a plain
click. There is no mouse-side equivalent of the kitty protocol to extend it.

So `inputenc.mouseMods` **spells ⌘ on a pointer event as ctrl+alt** (bits 8+16).
That is the one combination that is both representable and free: ctrl alone and
alt alone are gestures programs already bind (a terminal editor's go-to-definition,
a multi-caret click), while ctrl+alt+click is one nobody presses on purpose. A pane
can therefore tell three modified clicks apart instead of two:

| Pressed in the browser | Button-code bits on the wire |
|------------------------|------------------------------|
| Ctrl+click | 16 |
| Alt (Option)+click | 8 |
| ⌘+click | 24 |
| ⌘⇧+click | 28 (shift is kept) |

The cost is that a genuine Ctrl+Alt+click is indistinguishable from ⌘+click. Only
the mouse path is translated; `keyMods` keeps the keyboard's real super bit. An
app that wants ⌘+click reads the ctrl+alt pair — ced's `isMetaClick` is the worked
example.

One modified wheel never reaches a pane at all: **Ctrl+wheel** (and a trackpad
pinch, which browsers deliver as a ctrl-modified wheel) is claimed by the front
end to scale the terminal font, the wheel twin of ⌘+ / ⌘-. A ⌘- or Alt-modified
wheel still scrolls, and still carries its bits.

## Finding text in a pane

⌘F (or Ctrl+Alt+F, or **find…** in the pane menu and the ⌘K palette) opens a find
bar in the pane's header. What it can search depends on what the pane is running,
because an emulator keeps scrollback only for its main screen:

| The pane shows | Searched | How |
|----------------|----------|-----|
| the main screen: a shell, an agent that prints to it | the whole scrollback | the browser fetches it with `capture` and scrolls to a match with `scroll` |
| a full-screen coding agent (Claude Code's fullscreen mode) | the whole session | [`pane.search_session`](../protocols/control-api.md#searching-an-agents-session) reads the agent's own history |
| any other full-screen program (`less`, `vim`), or an exited pane | the rows on screen | the cells the page already holds |

Enter goes to the next older match and Shift+Enter to the next newer one; the
arrows and ⌘G / ⌘⇧G do the same. Every match on screen is highlighted, and stays
right as output arrives. **Aa** matches case. Esc closes the bar and leaves the
pane where the search scrolled it.

A pane running an app is not searched. ced, cats-todo and other plugin tools get
⌘F themselves, as `super+f`, and so does any full-screen program that asked for the
kitty keyboard protocol and is not a coding agent (agents ask for it too, but bind
nothing to ⌘F). A tool that reports a state, and so has a row under AGENTS, is still
a tool here when `tools.types` names it, as it does dbc and gonotes. Ctrl+Alt+F, for keyboards without a ⌘ key, reaches the app as the
same `super+f`, and the menu and palette leave **find…** out over such a pane. A
full-screen program that did not ask for the protocol cannot be sent the chord, so
the bar opens there and searches the screen.

Over a full-screen agent the matches are a list under the bar, one row per
message in the order they were said, the selected one shown in full. Enter scrolls
the agent's own view to it. cats cannot scroll that view itself, so it turns the
mouse wheel over the pane, as you would, until the message comes up; Esc, a click
or a turn of your own wheel stops it. It never types into the agent. Tool calls
and their output are usually folded away on the agent's screen, and messages from
before a compaction may be gone from it, so those are read in the list instead.

## Per-pane goroutines on `cathost`

```mermaid
flowchart TD
  subgraph pane["one pane"]
    PTY["PTY master"]
    RP["readPump goroutine"]
    EMU["emulator (mutex-guarded)"]
    SCAN["OSC scanners:<br/>7 cwd · 8 links · 9 progress<br/>0/2 title · 52 clipboard · XTMODKEYS"]
    DIRTY["dirty flag (atomic)"]
    DP["detectPump goroutine"]
  end

  FL["shared flusher — one per daemon"]
  OUT["frames and events to catway"]

  PTY --> RP
  RP --> EMU
  RP --> SCAN
  RP --> DIRTY
  RP -.->|"detectSeq counter"| DP
  DIRTY --> FL
  EMU --> FL
  FL --> OUT
  SCAN --> OUT
  DP --> OUT
```

* The emulator is **not** concurrency-safe, so every access goes through the
  pane's `emuMu`. That mutex also guards the previous snapshot used for diffing
  and the closed flag.
* The OSC scanners are owned **exclusively** by `readPump`. They exist because
  libghostty-vt does not surface those sequences to the embedder, so cats scans
  the raw byte stream in parallel with feeding it to the emulator.
* `detectSeq` counts non-empty PTY reads. `detectPump` uses it to skip a
  redundant screen scan when an idle agent has produced no new output.
* `streamOutput`, off by default, makes `readPump` also emit each raw chunk as a
  `pane_output` event — armed only while a `pane.wait_for_output` waiter exists.

## Scrollback

Scrollback lives in the emulator, on `cathost`. Three things read it:

1. **`scroll_viewport`** moves the pane's viewport, which changes what the next
   snapshot contains — so scrolling is just another frame.
2. **`request_text`** extracts text for `capture` and `read`.
3. **The history capture sweep** periodically extracts VT-encoded scrollback per
   pane into `history.json`, so a *cold* restore can replay it into a freshly
   spawned shell via `create_pane.initial_history`. Default 2000 lines per pane,
   configurable, `0` = the whole buffer.

**How much is kept is a memory budget, 7 MB per pane**, not a number of lines
(`maxScrollbackBytes`, `internal/terminal/ghostty.go`). A row is stored at the
pane's full width however short its text, so a wide pane keeps fewer of them:

| Columns | Rows kept |
|---------|-----------|
| 80 | about 6,100 |
| 107 | about 4,600 |
| 215 | about 2,300 |

Heavy styling (many distinct colours, or a hyperlink in every cell) takes from
the same budget and leaves fewer. The memory is allocated as history builds up,
so a quiet pane does not cost 7 MB, and neither does a full-screen agent: the
alternate screen keeps no history. The budget is fixed when a pane is created. A
pane made by an older `cathost` keeps the few hundred rows it was made with, even
after `catway` is upgraded.

**A reply carries at most about 6 MiB of text**, so that it fits a seam frame
wherever it goes next. Only text with colours can reach that, when they change at
nearly every cell, as in an image drawn in half blocks. Such a reply is cut to
the newest rows that fit, and `cathost` logs it once per pane. A plain read of a
full buffer always fits (`textreply.go`).

That third one is why a pane's history survives even `cathost` dying — see
[Persistence](persistence.md).

## Building the VT engine

`third_party/libghostty-vt` is vendored Zig source. `make vt` (or
`scripts/build-libghostty-vt.sh`) downloads a pinned Zig 0.15.2 into `.tools/`
and builds a **static** `libghostty-vt.a`. Static linking is why the macOS bundle
has no dylibs to copy and no `@rpath` fixups.

See [Build and packaging](../reference/build-and-packaging.md) for the macOS 26
SDK workaround the script performs.
