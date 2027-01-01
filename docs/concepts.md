# Concepts

## The tree

cats models one session as an ordered set of **workspaces**, each holding
ordered **tabs**, each holding a BSP tree of **panes**. Exactly one pane is
focused at a time, and its tab and workspace are the *active* ones.

```mermaid
flowchart TD
  S["Session<br/>internal/app"]
  W1["Workspace w1<br/>internal/workspace"]
  W2["Workspace w2"]
  T1["Tab 1"]
  T2["Tab 2"]
  L["TileLayout (BSP)<br/>internal/layout"]
  P1["Pane 1"]
  P2["Pane 2"]
  P3["Pane 3"]
  TERM["Terminal<br/>PTY + VT on cathost"]

  S --> W1
  S --> W2
  W1 --> T1
  W1 --> T2
  T1 --> L
  L --> P1
  L --> P2
  L --> P3
  P1 -.->|"AttachedTerminalID"| TERM
```

| Level | Owns | Identity |
|-------|------|----------|
| Session | the ordered workspaces, the active index, the default cwd for new panes | — |
| Workspace | its tabs, the active tab, stable public pane/tab numbering, cached git branch | `w1`, `w2`, … `wA` |
| Tab | one BSP pane tree, per-pane viewport state, zoom flag | a stable number, never reused |
| Pane | a layout node identity plus `PaneState` (attached terminal, seen flag, custom name) | a process-global `PaneID`, plus a per-workspace *public* number |
| Terminal | a PTY, a child process and a VT emulator — lives on `cathost` | a `TerminalID` |

### Identity and numbering

Public handles use a bijective base-32 alphabet with the ambiguous letters
`I`, `L`, `O`, `U` removed (`"123456789ABCDEFGHJKMNPQRSTVWXYZ0"`), so a
workspace reads as `w1`…`w9`, `wA`, …. Numbers are **never reused** after a
close, so a handle you saw in a log or a script never silently points at a
different pane later. Public pane numbers are per-workspace; the internal
`PaneID` is process-global.

That separation matters: the *layout* tree tracks pane **identity only, never
content**. Content lives entirely on the terminal backend, reached through the
pane's `AttachedTerminalID`.

### Naming

* A pane shows its custom name (`pane.rename`) if set, otherwise the
  terminal-reported OSC 0/2 title, otherwise its cwd/agent-derived label.
* A tab shows its custom name (`tab.rename`) if set, otherwise a label derived
  from its "most interesting" pane, otherwise its number. Ties go to the tab's
  focused pane, then to the first pane in layout order, so the label is stable
  under churn elsewhere in the tab. A multi-pane tab carries a ` +N` suffix.
* A workspace shows its custom name, otherwise an identity derived from its
  panes' cwds.

### Git marks on a workspace

A workspace whose folder is a git checkout says two things about it on its
sidebar row.

The **dot** before the name is about the shared branch: `main`, or `master`, or
the workspace's `dev-branch` setting. Green is level with the remote, blue has
commits to push, magenta has commits to pull.

The **branch mark** after the name is about the branch that is checked out, when
that is another one. It is drawn only while there is something to do:

| Mark | Meaning |
|---|---|
| `local` | the remote has no branch of this name; the work is only here |
| `↑2` | two commits the remote's copy does not have |
| `↓` | the remote's copy has commits this one does not |
| `↑2↓` | both, as after a rebase or an amend |

No mark means the branch is in sync, or that the remote could not be asked. The
dot's tooltip says which, and names the branch and remote compared. The branch is
measured against the remote it is pushed to (`pushRemote`, `remote.pushDefault`,
its own remote, else `origin`), under its own name.

Both are checked every two minutes with `git ls-remote`, which writes nothing to
the repository. A checkout on the machine catway runs on is also checked within
seconds of a commit, push or checkout.

### Pinned tabs

A tab can be pinned (`tab.pin`). A pinned tab cannot be closed by any route —
directly, through its last pane, or by closing or sleeping its workspace —
until it is unpinned, and `workspace.clean` leaves it untouched. The pin guards
the tab's existence, not its layout: its panes can still be split and closed
down to one, and the tab can move to another workspace, pin included.

## BSP layout

Panes tile: every split turns one leaf into an internal node with a direction
(`h` = side-by-side, `v` = top/bottom) and a ratio. Resizing drags a border,
which changes one node's ratio. Rects are computed **on demand** from a
caller-supplied screen `Rect` — the tree stores no geometry.

```mermaid
flowchart LR
  R["split v · 0.5"]
  A["split h · 0.6"]
  P1["pane 1"]
  P2["pane 2"]
  P3["pane 3"]

  R --> A
  R --> P3
  A --> P1
  A --> P2
```

Geometry parity with the retired Rust original is load-bearing: rect splitting
matches its float rounding and saturating subtraction, and directional focus
navigation tiebreaks by *(edge distance, negative overlap, center distance,
index)* in exactly the same order.

The top row of every pane rect is reserved for browser-side chrome — the header
strip with public number, title, cwd, agent badge and mode chips — so the
terminal grid is one row shorter than the pane.

## Zoom and visibility

A tab can be **zoomed**: one pane fills the tab while the others stay live. Only
the workspace's *active* tab streams frames to the front end; every other pane
keeps running on `cathost` but produces no traffic. That is the whole visibility
policy — see [Keystroke to pixel](architecture/request-lifecycle.md).

## Windows and views

A **window** is a connection with a view: the workspace it is showing. It is not
part of the session — nothing about a window is persisted by the server, and a
window lives exactly as long as its socket.

*A window shows a workspace; windows on different workspaces are independent;
windows on the same one mirror.* Independent means own tab, own focused pane,
own zoom, own grid — a switch or a resize in one window does not touch the
other. Mirroring means what it says: one active tab and one focused pane per
workspace is the model, so two windows on one workspace show the same thing.

Closing a window never closes anything in the session. A workspace no window is
showing keeps running exactly as a background workspace does.

Callers with no window of their own — `catctl`, a hook action, a runbook step —
and viewers such as the phone resolve through the **primary view**: the desktop
window you touched last. The session's persisted "active workspace" tracks it,
so a cold start opens where you were.

### The agent grid

A window can show agents instead of a workspace. The **agent grid** (⌘J, the
toolbar's **▦ grid**, or `catctl agent-grid`) divides the pane area evenly among
up to eight running agents, whichever workspace and tab they are in. Every tile
has the same area, and no slot is left empty:

```
 3 agents            5 agents              8 agents
┌────┬────┬────┐    ┌────┬────┬────┐      ┌───┬───┬───┬───┐
│    │    │    │    │    │    │    │      │   │   │   │   │
│    │    │    │    ├────┴─┬──┴────┤      ├───┼───┼───┼───┤
│    │    │    │    │      │       │      │   │   │   │   │
└────┴────┴────┘    └──────┴───────┘      └───┴───┴───┴───┘
```

A yellow border runs round the whole grid while it is up. The sidebar and
the tab bar still show a workspace, and the border says that what is inside it is
not that workspace's own panes.

A tile is the agent's real terminal at the tile's size: click it and type. It
focuses the pane in its own workspace too, as clicking its AGENTS row does. The
header names the workspace, the agent and the git branch. The dot in front has the
colour of the agent's state, with the word in its tooltip, and the whole header
turns red for a blocked agent and blue for one that finished and has not been
looked at. On the grid that means focused, since being on screen among seven
others is not being looked at.

* **Who is on it.** Every running agent, idle ones included. Past eight, blocked
  agents come first, then finished ones, working ones and idle ones, and the
  toolbar counts the rest (`+3 more`, amber when one of them is blocked). Tiles
  do not move once placed. A tile whose agent quits stays about three seconds, so
  a restart does not resize the others, and stays for as long as it is the one
  being typed into.
* **Getting out.** ⌘J again returns the window to where it was. Double-clicking a
  tile's header, or its ⤢, opens that agent in its workspace, and choosing any
  workspace, tab or other pane in the sidebar goes there.
* **Size.** The grid has a font size of its own, 10 px to start with, and ⌘+ / ⌘-
  change it while the grid is up. A terminal has one size, so when another window
  shows the same agent, the window used last sets it and the grid draws it scaled
  to fit.
* **Locked workspaces** can be watched and scrolled but not typed into.
* **Claude's diff panel** (`/diff`) is closed on the way into the grid, where it
  would take half of a tile, and opened again when you are back at that session.
  catway clicks the panel's ✕ and later types `/diff`, which it does only at an
  empty prompt: with a draft in the box, or a question from Claude waiting, the
  panel comes back once that is dealt with. A panel you open in a tile yourself
  stays. Sessions in a locked workspace are left as they are, and a catway
  restarted while the grid is up does not remember which panels it closed.

It is a mode of one window: other windows are not affected, nothing about it is
saved, and it can stay up on a second monitor.

The phone app has a grid of its own, two tiles on a phone and four on an unfolded
foldable or a tablet. It is for looking: the desk's terminals keep their size and
its focus stays put, so opening it at the bus stop changes nothing on the screen
at home. Tap a tile to open that agent and reply to it.

### A pane that fills the window

Zoom gives a pane its tab. **Filling the window** goes one step further and takes
away what zoom leaves: the sidebar, the tab bar, the chat panel and the pane's own
header. What is left is the terminal, edge to edge.

```
 split                  zoomed                 filling the window
┌────┬───────────┐     ┌────┬───────────┐     ┌────────────────┐
│    │ tabs      │     │    │ tabs      │     │                │
│side├─────┬─────┤     │side├───────────┤     │                │
│bar │     │     │     │bar │           │     │                │
│    │     │     │     │    │           │     │                │
└────┴─────┴─────┘     └────┴───────────┘     └────────────────┘
```

* **Getting in.** ⌘⇧⏎ (Ctrl+Alt+⏎), *fill the window* in the ⌘K palette or the
  pane's right-click menu, or `catctl fill`. A program can ask as well, with
  [`pane.fill`](protocols/control-api.md#filling-the-window), so an editor's focus
  mode can have the window and not just its pane. It gets it only while a window is
  typing into it.
* **Getting out.** The same chord. The page takes it before the pane sees it, so no
  program can keep it from you. A note says so when the pane takes the window, and
  clicking the note does the same. It comes back when the pointer touches the
  window's top edge. ⌘B also gives the window back, with the sidebar showing.
* **What ends it.** The focus leaving the pane, by any route: another pane, tab or
  workspace, a split, the pane closing or its program exiting. The program can
  end it too.
* **Find and copy mode** need the header, so it lies over the top line of the
  terminal while they are on.

Like the agent grid it is a mode of one window, never saved: other windows on the
same workspace keep their sidebar, tabs and splits. A terminal has one size, so the
window used last sets it, and one that shows the pane smaller draws it scaled to
fit. Notifications still show, which is how you hear from an agent meanwhile.

## Agents

A pane is an agent pane when detection or a hook says a coding agent (claude,
codex, kimi, gemini, cursor, droid, …) is running in it. An agent pane carries:

* an **identity** — the canonical agent label,
* a **state** — `idle`, `working`, `blocked` or `unknown`,
* a **seen** flag — cleared when the agent finishes while you are looking
  elsewhere, which is what draws the "done" marker,
* optionally a **resumable session id**, reported by the agent's hook, which
  lets a cold restore relaunch the conversation.

See [Agent detection](subsystems/agent-detection.md).

## The command table

Every mutation goes through one protocol-neutral command table in
`internal/app` — `pane.split`, `tab.create`, `workspace.focus`,
`worktree.create`, `config.set`, and so on. The browser and `catctl` are two
front ends onto the *same* `app.Dispatcher`; no command has per-transport
server code.

```mermaid
flowchart LR
  B["browser<br/>WebSocket 'cmd' message"]
  C["catctl<br/>unix socket Request"]
  D["app.Dispatcher<br/>the command table"]
  S["app.Session<br/>domain state"]
  BK["Backend<br/>effects on cathost"]

  B --> D
  C --> D
  D --> S
  D --> BK
```

The full vocabulary is listed in [Control API](protocols/control-api.md).

## Single-owner event loop

There is exactly one `app.Session` per `catway` process, owned by one
goroutine — the orchestrator loop. Nothing locks it; other goroutines (the
WebSocket readers, the daemon pump, the control server, the hook server) *post
closures* onto the loop. That is why `internal/app` is pure: no I/O, no
goroutines, no daemon, so it unit-tests like the layout and workspace models it
composes.

Per-pane *runtime* state that is not domain state — the input encoder, cached
chrome for late-joining clients, the desired grid size, hook authority — lives
in `paneRuntime` maps in `cmd/catway`, also loop-goroutine only.
