# Orchestration seam

`internal/orchestration` — the `catway ↔ cathost` wire. **Protocol version 3**
(a v3 build serves v2 peers; see [Versioning](#versioning)).

The orchestrator owns *what the session looks like*; the terminal backend owns
*PTYs and VT emulation*. The seam is the only thing between them.

## Transport and framing

```
[u32 little-endian length][JSON payload]
```

* `MaxFrameSize` = 8 MiB. A frame is **one pane**, not a composited UI, so 8 MiB
  is generous headroom for large grids.
* Every message is a JSON object with a `"type"` discriminator, marshalled as
  the first key. `ReadMessage` reads it off the `{"type":"…"` prefix rather than
  decoding the whole payload twice, and falls back to a full decode for anything
  else.
* The `Host` API is transport-agnostic — `Host.Serve(ctx, conn io.ReadWriteCloser)`
  and `Host.Attach(ctx, conn io.ReadWriteCloser)` — and the orchestrator names the
  transport at exactly **one** dial site (`dialerFor`). Three are supported:

  | `addr` | cathost | catway |
  |--------|---------|--------|
  | `unix://path` | the default; file permissions are the access control | dials it directly. An `ssh -L` forward of a remote socket is a genuine remote host with no protocol work |
  | `tcp://host:port` | refused off the loopback, and refused without `-token-file` | refused off the loopback |
  | `tls://host:port` | self-signed by default (`-tls-dir`), fingerprint printed at startup; refused without `-token-file` | pins `hosts[].fingerprint`; with no fingerprint, ordinary chain + hostname verification |
* `protocol.go` is **pure Go** — no CGO — so the wire contract compiles and is
  testable without the libghostty toolchain. Only `host.go`, which actually runs
  panes, sits behind `-tags ghostty`.

## Handshake and reconciliation

```mermaid
sequenceDiagram
  participant GW as catway
  participant TH as cathost

  loop dial with backoff until connected
    GW->>TH: dial (unix / tcp / tls)
  end
  GW->>TH: hello {protocol_version: 3, token?}
  alt version in range and token accepted
    TH-->>GW: welcome {protocol_version: negotiated, panes: [ids],<br/>features: [...], hook_socket}
  else refused
    TH-->>GW: welcome {error: reason}, then close
  end
  GW->>GW: reconcile the model against welcome.panes
  loop for each surviving pane
    GW->>TH: request_resync {pane_id}
    TH-->>GW: pane_frame (full) + pane_modes + pane_cwd + pane_title + pane_agent
  end
  loop for each modelled pane cathost does not have
    GW->>TH: create_pane {cwd, command, env, initial_history}
  end
```

**Reconciliation is the heart of persistence.** After a `catway` restart, the
restored model is compared against the pane ids `cathost` reports in `welcome`:
ids present on both sides are *re-adopted* (their PTYs never died), ids only in
the model are *re-spawned* with their captured scrollback replayed, and ids only
on the daemon are closed.

`request_resync` exists so a reconnecting client repaints deterministically
without racing the daemon's own post-hello replay. Unknown pane ids are ignored.

## Message catalogue

### Commands — `catway` → `cathost`

| Type | Payload | Notes |
|------|---------|-------|
| `hello` | `protocol_version`, `token`, `features` | first message on every connection; `token` only when the daemon requires one (`-token-file`); `features` is what the *client* can accept — see [Client features](#client-features) |
| `create_pane` | `pane_id`, `cols`, `rows`, cell px, `cwd`, `command`, `args`, `env`, `initial_history` | empty `command` means the default shell; `initial_history` is VT-encoded scrollback seeded before the child's first output |
| `input` | `pane_id`, `data` (base64) | already-encoded VT bytes; see [inputenc](../subsystems/terminal.md) |
| `resize` | `pane_id`, `cols`, `rows`, cell px | cell pixel metrics travel too, for programs that ask |
| `close_pane` | `pane_id` | |
| `scroll_viewport` | `pane_id`, delta | |
| `request_selection` | `pane_id`, two endpoints, `rectangle` | the Host orders endpoints top-left → bottom-right; answered with `pane_selection` |
| `request_text` | `pane_id`, `scope`, `lines`, `ansi`, `unwrap` | the orchestrator holds an *unfed* local emulator, so it cannot read text itself; answered with `pane_text`. Text too big for a frame is cut to its newest rows, which only styled (`ansi`) text can need |
| `request_resync` | `pane_id` | replay one pane's full state |
| `set_output_stream` | `pane_id`, `enabled` | arms the raw-byte stream for `pane.wait_for_output` |
| `ping` | `id` | round-trip probe; answered with `pong` carrying the same `id`. Sent only to a daemon advertising the `ping` capability |
| `request_host_stats` | `interval_ms` | subscribe to the daemon's readings of its own machine, one `host_stats` per interval; `0` cancels. Capability: `host_stats` |
| `request_block` | `id`, `pane_id`, `block`, `text` | where a recorded command's output is NOW, and optionally its text; answered with `block_result` carrying the same `id`. Capability: `command_ledger` |
| `request_command_marks` | `on` | turn shell-integration scanning on or off for this connection. Capability: `command_ledger` |
| `set_frame_panes` | `panes` | the panes to take frames for — the ones some window is showing; the rest get `pane_activity` instead. Replaces the previous list; stays on for the session. Capability: `frame_gate` |
| `request_list_dir` | `pane_id`, `dir`, `base`, `recents`, `live` | list a directory **on the daemon's filesystem**; answered with `dir_listing`. Capability: `list_dir` |
| `request_worktree` | `id`, `req` (`op`, `cwd`, `path`, `branch`, `root`, `force`) | run one git-worktree operation **on the daemon's machine**; answered with `worktree_result` carrying the same `id`. Capability: `worktree` |
| `request_git_sync` | `id`, `dir` | is `dir`'s trunk branch level with its remote, and has the branch checked out there been pushed, **on the daemon's machine**; answered with `git_sync_result` carrying the same `id`. Capability: `git_sync` |
| `request_file` | `id`, `req` (`op`, `path`, `base`, `offset`, `length`, `data`, `more`, `mode`, `overwrite`) | stat, read a slice of, or write a slice of a file **on the daemon's filesystem**; answered with `file_result` carrying the same `id`. Capability: `file_transfer` |
| `request_image` | `id`, `pane_id`, `key` | the pixels of a picture that a frame of this pane named; answered with `image_data` carrying the same `id`. Capability: `images` |
| `hook_reply` | `id`, `payload` | the answer to a `hook_report`, written back to the waiting hook client verbatim |
| `control_reply` | `id`, `payload` | bytes from the orchestrator's control server, written to the relayed client verbatim |
| `shutdown` | — | ask a persistent daemon to exit and tear down all panes |

### Events — `cathost` → `catway`

| Type | Payload | Notes |
|------|---------|-------|
| `welcome` | `protocol_version`, `panes`, `features`, `hook_socket`, `control_socket` | the surviving pane ids — the input to reconciliation — the optional requests this daemon can answer, and the paths of its agent-hook and control relays |
| `pane_frame` | `Frame` (see below) | full, skip-flagged (dense) diff, or sparse diff |
| `pane_activity` | `pane_id` | a pane outside the frame gate produced output since the last report; at most one per pane per 2 s. Capability: `frame_gate` |
| `pane_output` | `pane_id`, `data` (base64) | raw PTY bytes, only while streaming is enabled. **Not** browser-facing |
| `pane_cwd` | `pane_id`, `cwd` | from OSC 7, or the process probe |
| `pane_branch` | `pane_id`, `branch` | v3. The git branch of the pane's cwd — `""` outside a repository, `@<sha>` while detached. Resolved **daemon-side**, because the cwd is a path on the daemon's filesystem |
| `pane_agent` | `pane_id`, agent label, state, visibility flags | `""` = plain shell; state is `idle` / `working` / `blocked` / `unknown` |
| `pane_agent_session` | `pane_id`, agent label, `session_id` | Which conversation the pane's agent process is in, traced from its pid to the agent's own registry of live processes (`~/.claude/sessions/<pid>.json`), or for agy to the `presence/<id>.lock` it holds open. Resolved **daemon-side** — the pids and the registry are on the machine the agent runs on. `""` = no answer; an empty agent retracts it. Additive: a peer that does not know the type ignores it |
| `pane_clipboard` | `pane_id`, `data` (base64) | reconstructed OSC 52; empty data = clear, which catway drops rather than relaying |
| `pane_title` | `pane_id`, `title` | OSC 0/2; empty = clear |
| `pane_selection` | `pane_id`, `text` | reply to `request_selection`, one per request |
| `pane_text` | `pane_id`, `text` | reply to `request_text`, one per request |
| `pane_modes` | `pane_id`, DEC mode flags | mouse tracking, bracketed paste, focus reporting, application cursor, alt-scroll, sync output, kitty keyboard, `modifyOtherKeys` |
| `pane_exited` | `pane_id`, exit status | |
| `pong` | `id` | reply to `ping`, echoing its `id`. The only event with no pane |
| `host_stats` | `rows` | one reading of the daemon's machine — memory, CPU, disk — display-ready. Only while a subscription is live |
| `command_start` | `pane_id`, `cmd`, `cwd` | a shell began running a command. Only while a `request_command_marks` subscription is on. Capability: `command_ledger` |
| `block_result` | `id`, `found`, `start_row`, `end_row`, `top_row`, `text` | reply to `request_block`. `found:false` for a block whose rows have been discarded — never a row number that now points at other output |
| `command_end` | `pane_id`, `exit`, `duration_ms` | it finished. `exit` is **absent** when the shell reported none — deliberately distinct from `0` |
| `dir_listing` | `pane_id`, `listing` | reply to `request_list_dir`, one per request. A path that does not resolve is `exists:false` with a reason, not an error event |
| `git_sync_result` | `id`, `status` | reply to `request_git_sync`, matched by `id` rather than by order — the answer ends in a network round trip to a forge, so two directories asked about in one order routinely answer in the other. `status` is a `gitsync.Status` (`state` of `synced` / `ahead` / `behind`, plus the `branch` and `remote` compared and, for `ahead`, a count), whose `head` holds the same for the checked-out branch when that is not the trunk, with `unpublished` and `diverged` as further states. There is no error field: every failure is already the zero status, which is what the sidebar draws as "nothing to say" |
| `worktree_result` | `id`, `result` | reply to `request_worktree`, matched by `id` rather than by order — git runs off the dispatch goroutine, so two operations finish in whichever order git finishes them. A git failure is `result.error` (with `result.dirty` for the escalation), not an error event |
| `file_result` | `id`, `result` | reply to `request_file`, matched by `id` rather than by order — a transfer is a loop of independent chunks, so several are outstanding at once and each finishes when its disk does. A filesystem failure is `result.error`, not an error event |
| `image_data` | `id`, `data` (base64), `more`, `error` | reply to `request_image`: a PNG file in pieces of 256 KiB, `more` on all but the last. One picture is sent at a time, and it waits while frames are queued, so a large one doesn't hold up typing. `error` ends it, usually because the picture has left the terminal since the frame that named it |
| `hook_report` | `id`, `payload` | one agent hook request that arrived on the daemon's own hook socket, forwarded **verbatim**. Capability: `hook_relay` |
| `control_open` | `id` | a connection arrived on the daemon's control relay socket. Capability: `control_relay` |
| `control_data` | `id`, `payload` | bytes from that connection, forwarded **verbatim** |
| `control_close` | `id` | the relayed connection ended. Sent by **either** side — the daemon when its client hangs up, the orchestrator when it is done |
| `error` | code, message | |

## Versioning

`ProtocolVersion` is 3 and `MinProtocolVersion` is 2: a peer anywhere in that
range is served. The exact-equality handshake that preceded v3 was affordable
while both ends shipped in one binary drop, and stopped being affordable the
moment a cathost could live on a machine that is upgraded on its own schedule.

* The daemon answers with the **negotiated** version, not its own, so a v2
  orchestrator — which demands equality with what it sent — still accepts a v3
  daemon's welcome.
* Everything v3 adds is additive: an unknown hello field and an unknown event
  type are both ignored by a v2 peer, so the older side simply does not get the
  newer behaviour.
* A refusal is a `welcome` carrying `error` (bad token, unsupported version),
  written *before* the connection closes. A bare disconnect is indistinguishable
  from a daemon that never started, which is not a diagnosis anyone should have
  to guess at.

### Capabilities

New *requests* are advertised rather than versioned. `welcome.features` lists
what this daemon can answer beyond the negotiated version's base set, and the
client sends such a request only when it appears there.

This is not belt-and-braces on top of the version ladder — it is there because
the ladder cannot carry a new request in this direction. `NegotiateVersion`
refuses a peer *newer* than the build it runs in, so a `catway` that bumped
`ProtocolVersion` to announce a new message would be rejected outright by every
already-deployed daemon one version behind: exactly the fleet the version range
was widened for. And an unknown request is not ignored the way an unknown field
is — `dispatch` answers it with an `error` event, which surfaces as a toast in
somebody's browser.

A daemon built before capabilities existed sends no `features` at all, which
reads correctly as "the base protocol only".

| Feature | Adds | Used for |
|---------|------|----------|
| `ping` | `ping` / `pong` | the roster's per-host round-trip figure, and liveness — see below |
| `host_stats` | `request_host_stats` / `host_stats` | the sidebar's per-host meters — see below |
| `list_dir` | `request_list_dir` / `dir_listing` | the start-path picker completing a path on another machine — see below |
| `worktree` | `request_worktree` / `worktree_result` | the git-worktree dialogs acting on another machine's checkouts — see below |
| `git_sync` | `request_git_sync` / `git_sync_result` | the sidebar's workspace sync dot, for a workspace whose checkout is on this machine — see below |
| `git_head` | `status.head` in `git_sync_result` | the mark for a checked-out branch that is not on its remote, or not level with it — see below |
| `hook_relay` | `hook_report` / `hook_reply`, plus `welcome.hook_socket` | agent hook reports from panes on this machine — see below |
| `control_relay` | `control_open` / `control_data` / `control_reply` / `control_close`, plus `welcome.control_socket` | the orchestrator's control API, for in-pane tooling on this machine — see below |
| `command_ledger` | `request_command_marks` / `command_start` / `command_end` | the command history, read out of this machine's panes — see below |
| `file_transfer` | `request_file` / `file_result` | `file.stat` / `file.get` / `file.put` and `catctl cp` reaching this machine's disk — see below |
| `frame_gate` | `set_frame_panes` / `pane_activity` | frames only for the panes on screen — see below |
| `images` | `request_image` / `image_data` | the pictures that frames place on the grid; also says that a `resize` that changes only the cell's pixel size is worth sending. See [Frame shape](#frame-shape) |

### Client features

The mirror image, for the one thing capabilities cannot carry: a change to what
the daemon *sends*. A daemon has to know the receiver can read a new shape
before the first byte goes out, so the client lists what it accepts in
`hello.features`. An older daemon ignores the unknown field and keeps sending
the base shapes; a client that lists nothing (every older build, tests, probes)
gets the base shapes from a newer daemon. The daemon resets it when the session
ends, so the next client starts from the base protocol until its own hello.

| Client feature | Changes | Used for |
|----------------|---------|----------|
| `sparse_frames` | diff frames carry only their changed cells (`sparse`, `runs`) | see [Frame shape](#frame-shape) |
| `shift_frames` | a diff may scroll the grid before its cells apply (`shift`); honoured only alongside `sparse_frames` | see [Frame shape](#frame-shape) |

### Frame gate

Frames are the most expensive thing a daemon produces — a snapshot of the whole
grid through cgo, a diff, an encode, a write — and before the gate every dirty
pane got one every flush tick, whether or not any window showed it. catway
dropped the off-screen ones on arrival.

With `frame_gate`, catway sends `set_frame_panes` with its viewport union split
by host, whenever a host's share changes and once after every (re)connect. The
flusher does not snapshot a pane outside the list: it consumes the dirty flag,
still re-reads the input modes (input reaches hidden panes too — `catctl send`,
plugins, runbooks — and its encoding depends on them), and sends a
rate-limited `pane_activity`, which is all catway ever used an off-screen frame
for: marking the pane's history as worth re-capturing.

Nothing is lost by the frames that are never taken, because nothing is ever
diffed against them. A pane coming back into view is sent `request_resync`,
which re-baselines the daemon's previous snapshot and replays a full frame —
and catway sends the widened list **before** that request on the same
connection, so the daemon is streaming the pane again by the time it takes the
full frame.

### Workspace git sync

`request_git_sync` is the worktree principle once more, applied to a *question*
rather than an operation. The sidebar's workspace dot says whether a checkout is
level with its remote, and a workspace pinned to another machine names a path in
that machine's filesystem — so answering it in the orchestrator would report on
whatever local directory happens to share the name. For a monorepo checked out
at the same place on both boxes that is a plausible and completely wrong answer,
which is worse than none.

So the daemon that owns the directory answers. `dir` travels as the workspace's
own start directory and is not expanded or canonicalised on the way — it is
already a path in the answering machine's terms.

The daemon runs `internal/gitsync` off its dispatch goroutine, for a stronger
reason than the worktree request: the answer ends in `git ls-remote` against a
forge, which on an unreachable remote runs to that package's own network
timeout. Answering on the reader would freeze every terminal on that machine for
as long as somebody else's git server takes to not answer.

Three properties follow from it being a poll rather than a command:

* **`id`, not order** — like the worktree request, and more so: one remote is
  reachable and the next is not, so completion order says nothing about request
  order.
* **No error field.** Not a repository, no remote, unreachable, git not
  installed — all of them are the zero `Status`, which the sidebar draws as an
  uncoloured dot. An error event would put a toast in somebody's browser every
  two minutes for a machine that is merely asleep.
* **No subscription.** The daemon holds no state; the orchestrator asks again on
  its own schedule (every two minutes, plus once when a host finishes its
  handshake, so a machine coming back lights its rows up rather than waiting out
  the poll). A sweep that is abandoned costs the daemon nothing beyond the
  answers already in flight.

A host that cannot answer — too old, or down — means its workspaces are left out
of the sweep entirely and their dots go uncoloured. That is deliberate: the
alternative is a colour that stops tracking reality the moment a link drops.

A daemon with `git_sync` but not `git_head` answers for the trunk alone. On
another machine that half is taken as it is. The local daemon is not asked at
all in that case: the orchestrator is on the same filesystem and works out the
whole answer itself, so upgrading catway is enough and the persistent cathost,
with the shells in it, can be left running.

Between polls the orchestrator asks again about one workspace when that
workspace's repository moves. For a checkout on its own machine it watches git's
ref files (`gitbranch.Fingerprint`), which shows a commit, a push or a checkout
whoever ran it. For any host, a pane's branch label changing does the same. A
push on another machine shows at the next poll.

### Liveness

`catway` pings each capable cathost every 20 seconds and closes the connection
when three intervals pass with no answer. The measurement is the visible half;
the timeout is the load-bearing one.

Nothing else in the seam can notice a link that has gone quiet. A TCP connection
to a machine that slept, lost its route, or was firewalled off stays writable
indefinitely — `catway` goes on painting the host green, queues keystrokes into
it, and waits forever for reads that will never be answered. A `ping` is the only
traffic guaranteed to produce a reply, so it is the only thing that can tell.
When it times out the connection is simply **closed**, which drops it into the
ordinary disconnect path: the pending requests fail, the toast goes out, the dial
loop reconnects.

The daemon answers a `ping` on its normal event queue rather than writing
straight back. That is deliberate — a pong that overtook the pane frames ahead of
it would report a healthy link on a daemon whose output the user is watching
arrive in slow motion.

### Host meters

`host_stats` is how a pane on another machine can say anything about the machine
it is on: the daemon measures its own memory, CPU and disk and pushes the rows,
and `catway` renders them as a `host:<id>` group in the sidebar's USAGE section
beside its own.

It is a **subscription**, not a request/reply pair, and that follows from what a
CPU reading is. Utilization is a rate — it does not exist as a value to be read,
only as a difference between two readings an interval apart — so a daemon that
started measuring when asked and answered immediately would have nothing to say.
The client subscribes, the daemon starts sampling, readings arrive on the
interval the client chose.

The corollary is the rule that keeps a cathost from being a monitoring agent:

* nothing is sampled until somebody subscribes;
* the subscription dies with the connection, or when the client sends
  `interval_ms: 0`, taking the sampler — and on macOS its `iostat` — with it;
* `catway` subscribes only while a browser is connected, and cancels when the
  last one goes. A box in the roster nobody has a sidebar open on measures
  nothing at all.

`catway` never subscribes to its **local** host: it measures that machine
directly, and in managed mode the local cathost is a child of this process on
this box, so subscribing would put two CPU samplers on one machine to draw one
row.

The rows travel display-ready (name, percentage, caption, optional history)
rather than as raw byte counts. Both halves of the section are built by the same
`internal/hostmeter` code that way; sending numbers and re-deriving the captions
on the far side is how the local and remote halves of one section start
disagreeing about what "used" means.

### Directory listing

`request_list_dir` is the same principle applied to paths: the listing is
produced by the machine that owns them. `dir` travels **unexpanded** — `~` is
the daemon's user's home, `$VAR` is its environment, `.` is a directory only its
kernel can resolve — and `base` is the anchor a relative `dir` resolves against,
`""` meaning the daemon's home directory. `live` carries the client's own
interesting directories (this session's pane cwds on that host); the daemon
merges them behind cdx's frecency ranking and stats them, since only its kernel
can say whether they are still directories.

`pane_id` is a correlation handle rather than a subject. The daemon echoes it and
the client matches replies to requests per pane, in order — the same arrangement
`request_text` and `pane_text` use, and sound for the same reason: a pane's
picker asks one question at a time over one connection.

The listing runs on its own goroutine daemon-side. A cold network mount takes as
long as the mount does, and the connection's reader is what every keystroke in
every pane arrives through.

Both halves of `path.list` — local and remote — call the same
`internal/pathpick` code. The only difference is which process runs it.

### Git worktrees

`request_worktree` is the same principle again, applied to a subprocess. git
acts on a filesystem, so a checkout behind a pane on another machine can only be
listed, created or removed by that machine — which is why the worktree commands
were local-only until this capability existed, and why the fix was not "run git
harder" but "ask the right box".

The request carries a `worktree.OpRequest`: an `op` (`list`, `create`, `remove`,
`stat`), the anchor `cwd`, an explicit `path`, the `branch` to create, the
configured worktree `root`, and `force`. Both ends call the same
`worktree.Do` with it, and paths travel **unexpanded** for the reason they do in
a listing — `~/.cats/worktrees` names the home of the account the checkout will
belong to, and the expanded value comes back in the result so a dialog can
preview the real path.

Two things differ from every other round trip in the seam:

* **`id`, not order.** git runs off the dispatch goroutine — `git worktree add`
  checks out a whole tree, and blocking the reader would freeze every terminal
  on that machine for the duration — so two operations started in one order
  finish in whichever order git finishes them. The reply echoes the request's
  `id`, and the client matches on it.
* **A failure is a result, not an event.** `result.error` carries git's stderr,
  which is the text the dialog shows, and `result.dirty` marks the one refusal
  that is an escalation rather than a fault: a checkout with uncommitted work,
  which the front end re-offers as "delete anyway".

`catway` sends this to *every* host including its own local one, so a worktree
command is the same command everywhere. The only exception is a local cathost
that cannot answer — an older build — where it runs `worktree.Do` in-process;
for any other host there is nothing to fall back to, and the command is refused
by name.

### Hook relay

Every pane is spawned with `CATS_SOCKET_PATH` so the hooks
`catctl integration install` plants can report an agent's state. For a pane on
another machine that path used to be `catway`'s own — a file in a filesystem the
pane cannot see, and on a box that runs cats itself, a *different* server's
socket.

So the daemon opens a hook socket of its own, advertises it as
`welcome.hook_socket`, and `catway` injects that into the panes it creates here.
What arrives is forwarded as `hook_report` and answered with `hook_reply`.

The payload is **bytes, verbatim**. The daemon parses none of it: the pane the
report is about belongs to the orchestrator's model, the hook API is the
orchestrator's to define, and relaying bytes keeps the daemon out of the way of
the next field added to it. The read limits (5 s, 1 MiB) are still enforced
daemon-side, because this end owns the socket — a request the orchestrator would
refuse must not get as far as occupying a frame on the seam.

`welcome.hook_socket` carries the path rather than a request/reply pair because
the client needs it *before* it creates its first pane. It is stable for the
daemon's lifetime, not the connection's: panes outlive a reconnect in persistent
mode and their environment cannot be rewritten afterwards.

See [the hook API](hook-api.md#panes-on-another-machine) for the rest.

### Control relay

The same problem one level up. A pane also carries `CATS_CONTROL_SOCKET` so
in-pane tooling — `catctl`, cats-todo, a plugin binary — can drive the session it
belongs to, and for a pane on another machine that path was equally wrong. The
daemon opens a control socket of its own, advertises it as
`welcome.control_socket`, and relays what arrives.

**It relays a connection, not a message pair.** The control protocol has a
streaming half: `events.subscribe` is one request, an ack, and then events for as
long as the caller stays connected. So the relay models a connection —
`control_open`, `control_data`/`control_reply` in either direction,
`control_close` from whichever end finishes first — and a client hanging up is
carried across as a close, because that is how a subscription is cancelled and a
streaming client says nothing else.

On the orchestrator's side those frames become a synthetic `io.ReadWriteCloser`
handed to `ctlproto.Server.ServeConn` — the same entry point a real socket goes
through. Nothing about the command table, the streaming method, the per-request
backstops or the cancellation is reimplemented, which is the point: a second
implementation would agree with the first until the day it didn't, and what it
would be disagreeing about is who may run commands against every pane in the
session.

**Advertising the socket is not permission.** The orchestrator decides, per host,
with `control_relay` in that host's config entry, default off — and it checks
that flag when a connection *arrives*, not when a pane's environment is filled
in. That placement is the whole of it: the environment variable is a convenience,
turning the flag off cannot unset it in panes already running, and the socket on
the far machine goes on existing regardless. A host without the flag has its
opens refused and logged, whatever its panes were told earlier.

Granting it is a trust decision, and a total one. The control API can create
panes, run commands in them, read any pane's contents on **any** host, rewrite
the config and attach or detach cathosts. There is deliberately no partial
version: a caller holding the socket can type `pbpaste` into a local pane with
`pane.send_input` and read the answer back with `pane.capture`, so a denylist of
the "sensitive" methods would gate nothing it does not already have by a longer
route. Enable it for a machine you trust as much as the one running `catway`.

Disabling the orchestrator's own control socket disables the relay too — one
switch, not two.

### Command ledger

A terminal receives an undifferentiated byte stream: it cannot see where one
command ends and the next begins, because "the prompt" is just more output.
[OSC 133](../reference/cli.md#the-shell-target) is the convention that fixes
that — a shell brackets its prompt (`A`, `B`), the command's output (`C`) and
its completion with a status (`D;N`) — and `OSC 633;E` carries the command line
itself, which OSC 133 has no field for. The daemon scans for both and reports
each command as a `command_start` / `command_end` pair.

**The daemon does it because the marks are in that pane's byte stream**, and
that stream is on that machine — the orchestrator seeing them at all would mean
shipping every byte twice. Pairing them here also means the duration is measured
where the command ran, on that machine's clock, rather than including a network
hop whose size varies with the wifi. The `cwd` is captured at the moment the
command starts, because by the time a record is written the pane may have `cd`'d
twice.

**It is a subscription, and off by default**, because scanning is a fifth state
machine over every byte of every pane and produces nothing at all for a shell
with no integration installed. Unlike the host-stats subscription it carries no
interval — there is nothing to pace; marks arrive when somebody runs something —
so it is a plain switch, and it belongs to the connection: a persistent daemon
that kept scanning for an orchestrator that has gone would be doing bookkeeping
for nobody. It is per connection rather than per pane because the client wants
either all of it or none; a history with a hole in it where one pane was is
worse than no history.

**A command with no command line is not reported.** That one rule drops the
empty Enter every shell emits a full `A`-`B`-`C`-`D` cycle for, guarantees a
record always has the field a history exists for, and makes the feature's
precondition one legible sentence — *your shell has to tell us what it ran* —
rather than a history quietly full of blank rows.

**A block is two marks, not two row numbers.** `command_start` / `command_end`
carry a `block` id, and the daemon holds that block as a pair of tracked
references the terminal moves as its scrollback shifts. Recording screen-buffer
rows instead would be wrong in a way that only shows up later: those rows count
from the top of the scrollback, so every evicted line shifts them by one, and a
stored row would quietly address somebody else's output. `request_block`
therefore resolves rows at the moment it is asked, and answers `found:false`
once the rows are gone.

Two consequences worth knowing when reading the code. The emulator is fed **up
to each mark and no further** before the cursor is pinned there — feed the whole
chunk first and every mark in it pins the same final position, which makes every
block empty. And a block's end is pulled back to the previous row when its mark
sits at column 0, because `133;D` comes from the shell's prompt hook, by which
time the cursor has already moved past the output.

A command whose `D` never arrives (its shell was replaced, the integration is
half-installed) is closed at the next prompt with **no** status: a record saying
"finished, status unknown" is true, and one that stays running is not.

### File transfer

`request_file` is the same principle applied to bytes: the file is on the
daemon's disk, so the daemon is the one that reads or writes it. `path` travels
**unexpanded** for the reasons `request_list_dir`'s `dir` does, and `base` is the
same anchor — the addressed pane's live cwd on that machine.

One message pair carries all three operations (`op: stat | read | write`),
because they are one primitive with a field rather than three protocols, and
because a daemon that could read but not write would be a state no build
produces and every client would then have to handle. Both ends call the same
`internal/filexfer` code; the only difference is which process runs it.

**Ranged, not streaming.** A read takes an `offset` and a `length` and a write
takes an `offset` and its `data`; nothing is held open between one request and
the next. The reason is the ceilings this protocol and the ones around it
impose: a seam frame is capped at 8 MiB, the control relay caps one client line
at 4 MiB, and JSON renders bytes as base64 at 4/3 the size. A streaming API would
have to invent its own chunking to fit inside those anyway, and would then own
half-open transfers and file descriptors held for a client that went away. So
the chunking is the caller's loop — `catctl cp` — over 1 MiB requests
(`filexfer.MaxChunk`, a constant rather than a setting, because it is what the
transports allow rather than a preference).

Two consequences worth stating:

* A read of a whole file with no `offset` or `length` is **refused by size** when
  the file will not fit in one chunk, rather than answered with its first
  megabyte. A prefix with `eof:false` is indistinguishable from a whole file to a
  caller that did not check.
* A write lands in a **part file** (`.name.cats-part`) and is renamed into place
  by the chunk that is not `more`. An interrupted transfer therefore leaves a
  visible fragment rather than a truncated file under the name something else is
  about to read — which matters here precisely because the client doing the
  chunking is on the far side of a network that can drop.

`id` correlates the reply, and unlike the pane-FIFO round trips it cannot be
replaced by order: the work runs off the dispatch goroutine (a read can land on a
cold network mount) and a transfer has several requests outstanding at once.

Advertising the capability is **not** a new privilege. A peer holding this seam
already spawns arbitrary processes on this machine — `create_pane` takes a
command and an argv — so it could already read any file by running `cat` in a
pane and asking for the pane's text. What changes is that it no longer has to.

## Why the daemon resolves cwd and branch

Both answers are about the daemon's own filesystem, and the orchestrator may be
on another machine:

* **`create_pane.cwd`** is a suggestion. It was chosen on the orchestrator's box
  — inherited from a neighbouring pane, restored from a session file, typed into
  a dialog — so a path that does not exist here would fail `chdir` and produce a
  pane born dead. The daemon falls back to `$HOME` and emits an `error` naming
  both directories, so the pane is usable and nobody is misled about where it is.
* **`pane_agent_session`** is the same argument again: the process table and the
  agent's pid-keyed registry only exist next to the agent. It is what lets the
  model readout name *this* pane's conversation instead of guessing from the
  working directory — a guess that answers two panes running one agent in one
  repository with whichever session wrote last (see
  `docs/subsystems/agent-detection.md`).
* **`pane_branch`** is resolved here for the same reason in reverse: reading
  `.git/HEAD` on the orchestrator's machine against a remote pane's path finds
  either nothing or — worse — a same-named checkout of its own, sitting on a
  different branch. `internal/gitbranch` is shared by both ends; catway only
  falls back to resolving locally when its peer is v2, which by construction is
  the daemon on its own machine.

## Why `pane_modes` matters

The orchestrator keeps its own emulator instance, but it is **unfed** — it never
sees PTY output. So it cannot know which DEC modes the running program has
requested. Without `pane_modes` mirrored across the seam, `inputenc` would encode
against stale modes and mis-send every key: wrong cursor-key form, wrong mouse
protocol, paste without bracketing.

The same mirror answers a UI question: *is this event for the program or for my
chrome?* Mouse tracking on means a drag belongs to the program; off means it is a
selection.

## Frame shape

```mermaid
flowchart LR
  SNAP["terminal.Snapshot<br/>cols x rows cells, cursor, scroll"]
  PREV["previous snapshot<br/>held per pane"]
  FF["FrameFromSnapshot"]
  FR["Frame<br/>cols, rows, full flag,<br/>cells[], cursor, scroll, links"]

  SNAP --> FF
  PREV --> FF
  FF --> FR
```

* `Frame.Full` is true when `prev` is nil or the dimensions changed. Otherwise
  it is a diff, in one of two shapes:
  * **dense** (the base protocol): every cell is still present, but unchanged
    ones carry `skip = true`.
  * **sparse** (`sparse: true`, only to a client that sent `sparse_frames`):
    `cells` is empty and `runs` lists the changed cells as
    `{"at": index, "cells": [...]}` stretches, row-major. A one-character echo on
    a 200×50 pane is ~230 bytes instead of ~550 KB.

  A dense diff is self-contained — a receiver can draw a full screen from it —
  which is why the base protocol sends one. A sparse diff is not, so catway keeps
  each pane's resolved grid (`browserproto.Grid`) and resolves the diff against
  it. A sparse diff that arrives for a grid which missed a frame (the pane was
  off every screen, the daemon reconnected, the pane moved host) is dropped until
  the full frame that makes the grid whole again.
* **shifted** (`shift: {"rows": n, "fill": cell}`, only to a client that sent
  both `sparse_frames` and `shift_frames`): the screen scrolled, and the diff
  was taken against the previous grid moved up by `n` rows. The receiver moves
  its rows up (`row r ← row r+n`), fills the `n` vacated bottom rows with
  `fill` (a blank in the terminal's default colours), and then applies the
  runs as usual. Without it, scrolling output changes every row and costs the
  whole grid per tick; with it, a line of `cat` on a 200×50 pane is ~2 KB
  instead of ~130 KB. The daemon detects the scroll by matching row hashes and
  keeps a shift only when it saves at least two rows' worth of cells over the
  plain diff, so it is never worse. Only a whole-grid scroll is detected: rows a
  program pins outside a scroll region (a status bar) arrive as changed cells.
* The first frame after links leave the screen is full as well: a diff compares
  cells without their links, so a cell that kept its text but lost its link
  would otherwise be skipped and keep the stale link.
* `modifier`, `skip` and `hyperlink` are omitted at their zero values. `modifier` is a
  bitmask: `1` bold, `2` dim, `4` italic, `8` underlined, `64` reversed, `128` concealed,
  `256` struck through, `512` overlined. The last is cats' own, the others are ratatui's.
  A receiver ignores a bit it doesn't know, so the newer ones have no feature string.
* `underline` and `underline_color` refine the line of a cell whose `modifier`
  has the underlined bit, and are omitted for a plain line in the text's colour.
  `underline` is the `n` of `SGR 4:n` (`2` double, `3` curly, `4` dotted, `5`
  dashed); `underline_color` is SGR 58, packed like `fg`, with palette entries
  already resolved. Neither needs a feature string: a daemon or a catway that
  doesn't know them is left with the plain underline it always had.
* `images` lists the pictures on the grid (Kitty graphics), each with its number
  `id`, its `key`, its place `x`, `y`, `w`, `h` in cells, `src` when only part of it
  is shown, and its layer `z`. It is always the whole list. Absent means none on a
  full frame and no change on a diff; an empty list on a diff means they have gone.
  The pixels are never in a frame: the key is a hash of them, and `request_image`
  fetches them once.
* Colours are packed into a `u32`. `nil` foreground/background are resolved
  against the snapshot defaults before they hit the wire, so the consumer always
  receives concrete colours.
* A full frame is always the whole grid, which is what makes the seam
  **stateless enough to resync**: a reconnecting orchestrator can always be
  handed a self-contained picture (`request_resync`).

## Pane lifecycle on the `cathost` side

```mermaid
stateDiagram-v2
  [*] --> Spawned : create_pane
  Spawned --> Running : PTY open, child started, history seeded
  Running --> Running : readPump feeds the emulator, marks dirty
  Running --> Flushed : flusher tick (~16 ms) snapshots and diffs
  Flushed --> Running
  Running --> Exited : child exits
  Exited --> [*] : pane_exited, then teardown
  Running --> Closed : close_pane
  Closed --> [*]
```

Each pane owns:

* a **PTY** and a child process,
* a `terminal.Emulator` (go-libghostty), serialized by a mutex because the
  emulator is not concurrency-safe,
* a **`readPump`** goroutine that reads the PTY, feeds the emulator, runs the OSC
  scanners, and sets the dirty flag,
* a **`detectPump`** that periodically probes for the running agent — skipping the
  screen scan when the pane has produced no new output since the last probe, and
  retiring the cwd probe entirely once the shell has emitted OSC 7.

One shared flusher coalesces dirty panes into frames at ~60 Hz, skipping a pane
whose program is in the middle of a synchronized redraw (mode 2026) until the
redraw is complete.

## Persistent vs managed mode

```mermaid
flowchart TD
  START["cathost starts"]
  MODE{"-persistent?"}
  PERS["persistent mode"]
  MAN["managed mode"]

  PDROP["client disconnects"]
  PKEEP["panes stay alive<br/>await the next client"]
  PIDLE{"no client for<br/>-idle-timeout?"}
  PEXIT["exit"]

  MDROP["client disconnects"]
  MCHK{"-exit-on-disconnect?"}
  MEXIT["exit, tear down panes"]
  MWAIT["keep listening"]

  START --> MODE
  MODE -->|"yes"| PERS
  MODE -->|"no"| MAN
  PERS --> PDROP --> PKEEP --> PIDLE
  PIDLE -->|"yes (default 10m, 0 disables)"| PEXIT
  PIDLE -->|"no"| PKEEP
  MAN --> MDROP --> MCHK
  MCHK -->|"yes"| MEXIT
  MCHK -->|"no"| MWAIT
```

`-persistent` overrides `-exit-on-disconnect`. Run persistent for anything you
care about: it is what lets `catway` restart, or be swapped for a new build,
without losing a shell.

The distinction between a *clean* quit and a *crash* is deliberate. A clean quit
sends `shutdown` so the daemon does not linger. A crash or a binary handoff just
drops the connection — the daemon keeps its panes alive for the next `catway` to
reconnect and resync.
