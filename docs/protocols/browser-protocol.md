# Browser protocol

`internal/browserproto` — the one versioned contract between `catway` and a
front end. **Protocol version 1.** Full spec: `ai_docs/phase-c-ws9-protocol.md`.

## Transport and envelope

* WebSocket at `GET /ws`, authenticated **pre-upgrade** by the global HTTP
  middleware (cookie or `Authorization: Bearer`), with a same-origin check plus
  any `allowed_origins` entries.
* One JSON message per **text** frame, shaped `{"t": "<type>", …}`.
* Binary frames are reserved for a future packed cell encoding behind a version
  bump.
* Unknown `t` values **must** be ignored by both ends. `DecodeUp` / `DecodeDown`
  report them as `ErrUnknownType` so callers can drop the message instead of
  failing the session.

## Session lifecycle

```mermaid
sequenceDiagram
  participant B as front end
  participant GW as catway

  B->>GW: WebSocket upgrade (auth already checked)
  GW-->>B: welcome {v: 1, error?}
  B->>GW: init {v, cols, rows, dpr, cell_width_px, cell_height_px}
  Note over GW: the browser measures its own font —<br/>the server never guesses cell metrics
  GW->>GW: relayout for the reported grid
  GW-->>B: layout
  GW-->>B: pane_frame (full) per visible pane
  GW-->>B: pane_title / pane_cwd / pane_agent / pane_modes per pane
  loop steady state
    B->>GW: key / mouse / paste / image / resize / cmd
    GW-->>B: pane_diff / pane_frame / chrome / cmd_result
  end
```

`init` is required and must be first. Until the browser reports its grid, the
server assumes a default 120×32 area.

## Down — server to front end

### Layout and chrome (§3)

| `t` | Purpose |
|-----|---------|
| `welcome` | protocol version, plus an `error` string if the connection is being refused, and `conn`: this connection's id in the `clients` census |
| `layout` | **full replacement** of the viewport structure: workspaces (sidebar), the active workspace's tabs, the active tab's pane rects, and border handles. Computed rects only — the BSP tree never crosses the wire. While the window's [agent grid](../concepts.md#the-agent-grid) is on, the panes are its tiles, there are no borders, and `agent_grid` carries the cell grid they were cut from (zero for a viewer, whose rects only give the order) plus the count of agents without a tile. While [a pane fills the window](../concepts.md#a-pane-that-fills-the-window), `panes` is that pane alone with `inner` equal to `rect` (no header row), there are no borders, and `fill` carries the cell grid it was laid out for, zero when the pane asked for it and the window has yet to say how many cells it holds: a client whose own grid differs owes a `resize`. A pane marked `fit` has a terminal bigger than its `inner`, because another window shows it larger and was used last; draw it scaled down |
| `agents` | the cross-session agent roster for the sidebar, plus the panes plugin actions are running in |
| `ws_git` | the sidebar's git-sync rollup: for each workspace whose start directory is a git checkout on the catway machine, whether its trunk branch (`main`, else `master`) is `synced` with, `ahead` of, or `behind` its remote, plus the `branch` and `remote` actually compared and, for `ahead`, how many commits are waiting. When another branch is checked out there, `head` says the same of that one (`sync`, `branch`, `remote`, `ahead`), against the remote it is pushed to, with two more states: `unpublished` (the remote has no branch of that name; `ahead` is then how many commits are on no remote branch) and `diverged` (commits on both sides, as after a rebase). Either half can come without the other: a repository with no local `main` or `master` is listed with an empty `sync` and a `head`. Its own message rather than fields on `layout` because the two move on completely different clocks — `layout` goes out on every split and focus change, this on a two-minute poll, and within seconds of a commit, push or checkout in a checkout on the catway machine. Sent whole, only when something changed, and only listing the workspaces that HAVE an answer: not a repository, no remote, or unreachable are all simply absent, and a client draws those the way it draws "not polled yet". A workspace whose checkout lives on another cathost is answered by that cathost (`request_git_sync`, see the orchestration seam), so it carries a state like any other — until its host goes down, at which point it drops out of the rollup rather than keeping a colour nothing can still vouch for |
| `hosts` | the cathost roster: one item per configured host with `id`, `label`, `connected`, `addr_kind`, `is_default`, `panes`, an `error` explaining a host that is down, `latency_ms` (the last measured round trip, fractional, omitted when unknown), and `lists_dirs` (the start-path picker works against this host — always so for the local machine, and for a remote one whose cathost can list its own directories). Sent on connect, whenever a host connects or drops, and when a host's latency moves enough to change what is drawn — not on every sample, since every host pushes the whole roster to every client. A single-item roster is the normal single-machine session, which is how a client knows to draw no host UI at all |
| `pane_title` | OSC 0/2 title for a pane |
| `pane_cwd` | working directory for a pane |
| `pane_branch` | the git branch checked out in that working directory (`""` when the pane is not in a repository); sent separately from `pane_cwd` because a checkout moves the branch without moving the pane |
| `pane_agent` | agent identity + arbitrated state for a pane |
| `pane_modes` | the pane's DEC mode state, so the UI knows whether a drag belongs to the program or to selection |
| `pane_exited` | the pane's child exited. `autoclose_ms` is what remains of the server's tidy-exit countdown (`panes.autoclose_exited`) — a clean exit closes its own pane after a few seconds (sleeping its workspace instead when it is the workspace's last pane) — and is absent when no countdown is running: a non-zero exit, the knob off, the session's last pane, the last pane of the only awake workspace, or a countdown cancelled with `pane.keep`. It is a REMAINING time rather than a deadline, so no clock agreement is needed, and it is re-sent (chrome to a late joiner, and again on a cancel) so every window shows the same number and stops counting together. `autoclose_sleeps` rides with it: true when the countdown ends in the workspace going to sleep rather than the pane closing, so the header says "sleep in Ns". Absent with no countdown, and ignored by an older client, which says "close" |
| `pane_respawned` | the pane has a live child again (a cathost restart or a host move re-spawned its PTY) — the retraction of a `pane_exited`, since a client remembers the exit and the chrome sent to a late joiner simply omits `pane_exited` for a live pane |

A `Rect` on the wire is a compact `[x, y, w, h]` array of cell coordinates.

Each pane rect and each workspace in `layout` also carries `host`, the id of the
cathost it lives on (for a workspace: where its new panes will land). It is
always a resolved id naming a host in the `hosts` roster, never the empty "the
default one" form the session file stores. Clients should render it only when the
roster holds more than one host — with one, every pane's answer is the same.

### Pane content (§4)

| `t` | Purpose |
|-----|---------|
| `pane_frame` | a full grid: `w`, `h`, cursor, `def_fg`, `def_bg`, the link table, all cells, scroll metrics |
| `pane_diff` | a sparse patch: only changed cells, each addressed by row-major index `i`. Omitted colours resolve against the last full frame's `def_fg` / `def_bg`. With `shift: n` (only to a client whose `init.features` lists `pane_shift`) the grid first scrolls up `n` rows — `row r ← row r+n`, the vacated bottom rows become blanks (`s: " "`, default colours) — and the cells then patch the shifted grid. A client without the feature gets a full `pane_frame` for the same update |

A cell is `s` (its text) plus whatever differs from plain: `f` and `b` (packed
colours, omitted when equal to `def_fg` / `def_bg`), `m` (modifier bits: 1 bold,
2 dim, 4 italic, 8 underlined, 64 reversed, 128 concealed, 256 struck through, 512
overlined), `h` (1-based index into the link table), and for an underlined cell `u`
and `uc`. A concealed cell still has its text: a client draws only its background, and
can copy it.

| Field | Meaning | Omitted |
|-------|---------|---------|
| `u` | the kind of line, as in `SGR 4:n`: `2` double, `3` curly, `4` dotted, `5` dashed | a plain single line |
| `uc` | the line's own packed colour (SGR 58) | the line takes the text's colour |

The cursor's `shape` is the DECSCUSR number: `2` a block, `4` an underline, `6` a
bar. The page draws the shape while its window has the keyboard, and the outline
of a block when it doesn't.

`images`, on either message, lists the pictures a program has put on the grid with
the Kitty graphics protocol. It is always the whole list. On a `pane_diff` it is there
only when it changed (empty: they have gone); on a `pane_frame` its absence means there
are none. Each picture is:

| Field | Meaning | Omitted |
|-------|---------|---------|
| `id` | the picture's number, which stays the same when a program replaces it | |
| `key` | names the pixels: the same key is the same picture, in any pane | |
| `x`, `y`, `w`, `h` | where it goes, in cells. May be fractional and may hang off any edge | |
| `src` | `[x, y, w, h]`, the part of the picture to show, in its own pixels | all of it |
| `z` | the layer: 0 and up over the text, below 0 under it, and below -2^30 under the cells' background colours too. The list is in drawing order | 0 |

The pixels come over HTTP, not this socket, so a large picture never holds up a
frame: `GET /pane-image/<pane>/<key>`, with the same authentication as the page,
answers a PNG. A client keeps what it has fetched by key. A 404 means the picture has
left the pane since; a new frame will say so. A client that ignores `images` shows the
text around them, as it did before.

See [Keystroke to pixel](../architecture/request-lifecycle.md#two-layers-of-diffing)
for when the server picks which.

### App level (§5)

| `t` | Purpose |
|-----|---------|
| `clipboard` | an OSC 52 write from any pane (base64); never empty, since catway drops a pane's clipboard-clear (a client should treat an empty one as a no-op) |
| `history` | the command ledger's recent entries — the sidebar's History section. Pushed on client init and again whenever a command is recorded, carrying the whole recent list rather than a delta: a command finishing is a moment only the server knows about, and the list is short enough that one message which is always the complete answer beats a delta protocol the client could fall out of step with. Absent entirely for a session with no recorded commands, which is what keeps the section from drawing empty |
| `notify` | a toast plus a permission-gated system notification. Kind is `attention` (an agent hit a blocker), `finished` (a background run completed) or `info` (anything raised through `ui.notify`). Carries the pane id and public number so a click can reveal it; the front end suppresses it entirely when that pane is already visible — **unless** it carries `actions`, since a button is not redundant with a pane you are looking at. `id` + `actions` arrive together: the toast draws a button per action and answers with a `ui.action` command, which is why it needs no server round trip to know how |
| `title` | the browser tab title |
| `error` | a server-side error to surface |
| `shutdown` | the server is going away |
| `update_ready` | a newer build is available |
| `theme` | the full resolved UI palette (+ font), pushed on any theme change so every client restyles live |
| `cmd_result` | the reply to a `cmd`, correlated by the client-chosen `id` |
| `record` | the macro recorder's state (`runbook.record`): `recording`, the `steps` captured so far, `started_at`, and the `note` it carries when it hits its in-memory ceiling. Pushed on every transition, on every captured step, and once on client init — including when idle, since a client that reconnects across a stop has an indicator to turn **off**. It is a broadcast rather than a reply because there is one recorder per session and four ways to reach it (this window, another window, `catctl record start`, a plugin or a relayed command), so a client that tracked only its own commands would be wrong the moment it was not the only one clicking |
| `runbook_runs` | every runbook run in flight — `name`, `source` (`control` or `trigger`), the `trigger` event name where there is one, `started_at`, and the position: `step` (1-based, the step being executed, 0 before the run reaches its first) out of `steps`. Pushed when a run takes its concurrency slot and again when it releases it, plus once on client init, including when the set is empty — a client that reconnects across the end of a run has a mark to turn **off**. The whole set rather than start/stop deltas, so a dropped or coalesced message converges on the next one instead of leaving a row lit for a run that ended. A broadcast for the reason `record` is one, and a browser message rather than a control-API event for a second: events feed the runbook triggers, so an event per run start would hand a runbook an event that starting a runbook produces. `runbook_finished` is the event-side report, once per run, at the end. It carries per-step progress but is **not** a per-step message: a run of inline commands executes every step inside one turn of the orchestrator loop, so progress is coalesced and flushed once per turn while the two edges send immediately |
| `plugin_notice` | plugin state worth flagging unasked: `failed_defaults`, the ids of default plugins the first-run seed could not install and that are still missing (always a list, `[]` when none). The browser draws it as a warning mark on the toolbar's plugins button; the reasons are in `plugin.list`. Pushed when the list changes and once on client init, empty included, so a window reconnecting across a dismiss turns its mark off. A broadcast rather than something the page polls for because the seed runs in the background and on a first start fails minutes after the page connected. The server re-reads the list at the end of the seed pass and on `plugin.list`, `plugin.dismiss_default`, `plugin.uninstall` and `plugin.check_updates`; the last is the page's background cadence, which is what notices a `catctl plugin install` run in a tab |
| `ui_prefs` | config.json's `ui` section: `font_px`, `sidebar_width`, `sidebar_zoom` and `chat_zoom` (absent when unset) and `show_untitled_panes` (always present). Sent once on client init and again whenever `config.set` or `server.reload_config` changes the section, so a font size or sidebar width set in one window reaches the windows already open. The page applies only the fields that differ from its own copy, so the window that made the change ignores the echo; a size that became unset is forgotten but left on screen |

## Up — front end to server

### Input (§6)

Input is **structured**; the browser never pre-encodes VT bytes.

| `t` | Payload |
|-----|---------|
| `init` | protocol version, grid size, device pixel ratio, cell pixel metrics, `features`: what this client can accept beyond the base protocol (`pane_shift`), `client`: an optional display label for this connection, echoed back in the census, and `agent_grid`: the cell grid, focused pane and tile cap (`max`) of an agent grid the page had up when it lost its socket, to have it back. A viewer may ask for one too, without the cells, when the server advertises `viewer.grid`, and with `viewer.pane` its `pane` may be any pane in the session. `fill` is the same for a pane that filled the window: its `pane`, and the `cols` / `rows` of the window without its chrome. It is ignored if that pane no longer has the focus |
| `key` | W3C `KeyboardEvent.code` plus `.key`, a modifier bitmask, and the event kind. The server runs keybinding interception, then encodes from the pane's live modes |
| `mouse` | kind, button, cell coordinates within a pane, modifier bitmask, and wheel deltas in lines. The browser converts pixels → cells with its own metrics; the server applies the pane's reported mouse encoding. The bitmask carries ⌘ like a key does, but the mouse wire has no bit for it, so the server spells a ⌘-modified pointer event as **ctrl+alt** (see [Mouse modifiers](../subsystems/terminal.md#mouse-modifiers)) |
| `paste` | plain text. The server applies bracketed-paste wrapping per the focused pane's mode |
| `image` | a clipboard image paste (base64) |
| `resize` | the new grid, and optionally the cell's size in device pixels (`cell_w_px`, `cell_h_px`) when that changed too, which programs that show pictures scale them by. The server relayouts, sends a fresh `layout`, and resizes panes over the seam. While the window's agent grid is on this is the grid's own cells (it has its own font size), and the workspace underneath keeps the size it had. Likewise while a pane fills the window: the cells are the window's without its chrome |
| `raw` | pre-encoded bytes. **Deprecated** — a transition escape hatch from the pre-Phase-C protocol |

Why the server encodes: it owns the pane's live mode state and it uses ghostty's
own encoders, so encoder and emulator can never drift. This retired the old
JavaScript key table and SGR mouse encoding entirely, along with their known
kitty-protocol degradations.

### Commands (§7)

```json
{ "t": "cmd", "id": "c17", "name": "pane.split", "params": { "direction": "h", "pane": 2 } }
```

`name` uses the control-API vocabulary — the same `app.Cmd*` names `catctl`
sends. `id` is client-chosen and echoed in `cmd_result`; `""` means no reply is
wanted. The full vocabulary is in [Control API](control-api.md#command-vocabulary).

## Visibility filtering

```mermaid
flowchart TD
  D["cathost streams everything<br/>over the seam — detection needs it"]
  F{"is the pane in this connection's<br/>active workspace + tab?"}
  Y["send pane_frame / pane_diff,<br/>plus that pane's chrome:<br/>pane_title / pane_cwd / pane_branch /<br/>pane_agent / pane_modes / pane_exited"]
  N["drop both; the pane keeps running"]
  C["agents rollup: always sent,<br/>covering every pane in the session"]

  D --> F
  F -->|"yes"| Y
  F -->|"no"| N
  D --> C
```

Filtering happens at the **server → front end** hop, not at the seam, and it is
**per connection**: each connection is a *view* with its own workspace, so the
question above is asked once per window. On `tab.focus` or `workspace.focus`,
the server sends *that connection* the new viewport's `layout` followed by a
**full** frame per newly-visible pane, then that pane's cached chrome — which is
why per-pane chrome can follow visibility without the front end losing anything
it is showing. A window showing another workspace hears none of it.

The `agents` rollup is the deliberate exception: it covers every pane in the
session, so the sidebar roster and the notification path have state for panes you
are not looking at. That is what makes "an agent finished in another workspace" a
thing you can be told about.

`ws_git` is session-wide for the same reason and with more force: the workspace
whose repository has gone stale is, almost by definition, the one nobody is
currently looking at.

It carries two lists, not one. `items` is the panes running a detected coding
agent, and everything computed from the rollup — the workspace badges, the
tab-bar activity markers, the attention sweep that reopens a folded sidebar —
reads that one. `plugins` is the panes a plugin action was launched into
(`CATS_PLUGIN_ID`, recorded on the pane at spawn), ordered and grouped by plugin
id so a client can cut the groups by walking the list once. They are separate
because a plugin pane has no agent state to contribute and must not be counted as
though it had one; a pane that is both — a plugin that started an agent — is
reported once, as the agent.

Anything else a front end wants about an off-screen pane it asks for, rather than
waiting to be told. `pane.list` reports every pane in the session with its live
title, cwd and agent merged in (`PaneMeta`), which is how the pane dropdown under
each of catway's sidebar workspaces lists every tab's panes, for every workspace,
while the `layout` message it renders viewport state from carries only the
active tab.

## Multiple connections

Several front ends can be attached at once, all viewing one `app.Session`. A
connection is a **view**: a lens on the session that lives exactly as long as
its WebSocket. Per-connection state is small and explicit:

* one `FrameTranslator` per pane per connection (because `def_fg`/`def_bg` are
  per-connection),
* the connection's viewport — **which workspace it is showing**, and through
  that workspace its active tab, focused pane and zoom,
* its reported grid.

`Init.workspace` picks the workspace a connection opens on; omitted (or naming a
workspace that no longer exists) means "whatever the primary view is showing",
which is what a single window has always got. Server capability: `window`.

`workspace.focus` **with no id** is the inverse: it clears the connection's pin,
so it follows the primary view again. Without it the only way back to "follow
whatever the desktop is doing" would be a reconnect — which is the round trip a
viewer needs once it picks a window to watch, and what a window opened on a
bookmarked `?ws=` needs to rejoin the front window. It is not capability-gated:
a server too old to know it answers `ok: false` with `unknown workspace`, and
unlike a dropped `Init` field that is a detectable no. From a caller with no view
of its own (`catctl`, a hook, a runbook step) it does nothing — there is no pin
to clear, and clearing the primary window's would move a window on behalf of a
caller that never had one.

**Independence is per workspace.** Two connections on *different* workspaces are
fully independent — own tab, own focus, own zoom, own grid; `workspace.focus`
moves only the connection that sent it. Two connections on the *same* workspace
**mirror**: one active tab and one focused pane per workspace is the model, so
they see the same thing, and the last one to `resize` sets that workspace's pane
sizes (a resize never reaches a workspace the sender is not showing).

**The primary view** is the most recently OS-focused non-viewer connection, per
the `focus` up-message every connection already sends. It is what resolves:

* a caller with no window at all — `catctl`, a hook action, a runbook step,
  a `ui.notify` click-through: "the focused pane" is the primary view's,
* a **viewer** (`Init.viewer`, e.g. the phone), which declares no workspace and
  follows the primary — whichever desktop window the user touched last,
* the session's persisted active workspace, so a cold start opens where you
  were,
* the `focus_changed` control event: one event stream with one focus. A
  non-primary window moving its focus is a window-local fact until that window
  becomes primary.

Closing a connection **never mutates the session**. The workspace it was showing
keeps running exactly as a workspace you switched away from, and keeps its last
area so its panes hold their shape for the next window that opens on it. The
only session-level effect is that the primary view may move.

`clients` carries a `views` array — one entry per connection with its workspace,
grid, focus and primary flag — so a front end can mark a workspace another
window already has open, and a viewer can label the view it is following.

Each view also says who the connection is, for the sidebar's connections list
(the "n conns" link beside the fold button):

| field | meaning |
|-------|---------|
| `conn` | a per-process connection id, never reused. The connection's own `welcome` carries the same number as `welcome.conn`, which is how a window finds itself in a census that is broadcast identically to everyone |
| `addr` / `local` | the peer's bare IP (no port) for a network connection; `local: true` and no `addr` for one on this machine (loopback or a local socket) |
| `client` | the label the connection gave itself in `init.client` ("Chrome · macOS", "Cats.app"), trimmed, stripped of control characters and capped at 64 characters. Display text only, and untrusted: any client can claim any label |
| `since` | when the connection was registered, in Unix seconds |
| `grant` | the id of the device grant whose credential opened the connection (as `device.grants` lists it), absent when the password, a browser session or the cookie did. Read off the credential by the server, unlike `client`, so a connections list can name a paired phone by the name it was paired under, mark its grant "connected now", and offer its revoke on the connection's own row |

All of them are additive and `omitempty`: an older server sends none, and the
list then names connections by role (window or viewer) and marks none as self.

The same dialog pairs devices and manages their grants with three commands
that `catway` answers itself, outside the §7 table: `pair` (device codes only;
the result adds `uri` and `qr` to `PairInfo`), `device.grants` and
`device.revoke`. They share their names and payloads with the control socket;
see [`pair`](control-api.md#pair) and
[Device pairing](../subsystems/auth-and-tls.md#device-pairing).

## Testing it headlessly

`catctl probe` is a stdlib-only WebSocket client that speaks this protocol
directly, authenticating with `Authorization: Bearer <secret>`. It has a small op
script language for driving a session and asserting on what comes back — the way
the browser path gets exercised in CI without a browser.

## Deferred for v1

Binary cell encoding (same semantics, WebSocket binary frames) and client-side
layout computation. Both are version-bump territory, not
compatible additions.
