# Control API

`internal/ctlproto` — a local socket onto the **same** command table the browser
drives. **Protocol version 1.**

This is the automation surface: `catctl`, plugins, `cats-todo`, and anything you
script yourself.

## Transport

| | |
|---|---|
| Socket | `/tmp/cats-control.sock` by default; `$CATS_CONTROL_SOCKET`; `--control-socket` |
| Permissions | `0600`, owner-only — filesystem permissions **are** the auth |
| Framing | newline-delimited JSON |
| Default pattern | one `Request` in, one `Response` out, connection closes |

Path resolution is `explicit flag > CATS_CONTROL_SOCKET > /tmp/cats-control.sock`.
Server and client both call `ResolveSocket`, so they agree by default.

`catway` injects the resolved path into **every pane** as
`CATS_CONTROL_SOCKET`, alongside `CATS_PANE_ID`. That is how an in-pane script
knows which cats it lives in and which pane it is:

```bash
# inside any cats pane
catctl panes                    # finds the socket via the env var
echo "I am pane $CATS_PANE_ID"
```

If the control server fails to start, `catway` logs it and clears the path
rather than pointing panes at a socket nobody serves.

## Envelope

```json
→ {"id": "1", "method": "pane.split", "params": {"direction": "h", "pane": 2}}
← {"id": "1", "ok": true, "data": {...}}
← {"id": "1", "ok": false, "error": "pane not found"}
```

`id` is a client-chosen correlation string, echoed back; `""` is allowed.
`params` is decoded by the dispatcher via `app.JSONParamDecoder` — the same
structs the browser's params decode into, so the wire shape cannot drift between
the two front ends.

`method` is an `app.Cmd*` name, or one of the eight **transport-level** methods
below — `ping`, `pair`, `peer.grants`, `peer.revoke`, `device.grants`,
`device.revoke`, `clipboard.read` and `events.subscribe`
(`ctlproto.TransportMethods()`). Those eight are answered before
`app.Dispatcher` ever sees the name, so they are deliberately absent from
`app.CommandNames()`; a §7 command taking one of their names would be silently
unreachable from this socket, which `TestTransportMethodsDoNotShadowCommands`
exists to prevent.

### `ping`

Answered directly by the control server, with no session mutation. Its `data` is
the server's protocol version and service name, so a client can confirm what it
is talking to before issuing commands.

```bash
catctl ping
```

### `pair`

Mints a **single-use device-pairing grant** for a phone or another client. Its
`data` is a `ctlproto.PairInfo`: the URL a device should dial, a token, its
expiry, and — when serving HTTPS — the certificate fingerprint the device pins.

```bash
catctl pair            # renders a scannable QR plus the cats:// link
catctl --json pair     # the raw PairInfo, for scripting
```

```json
{
  "url": "https://192.168.1.24:8421",
  "token": "9zs1rGrrHxpb5ADqBWBVAG-9",
  "expires_at": 1785761652,
  "fingerprint": "eb69218fd414bb5b…ca1514a8"
}
```

**Why this is not a §7 command.** The §7 table is what runbooks record, the
command ledger logs and every plugin can call through the dispatcher, and a
pairing token belongs in none of those. `pair` is answered in
`orch.controlDispatch` before the dispatch is posted onto the loop.

**The browser asks for it too.** The sidebar's connections dialog sends `pair`
over its WebSocket, under the same name, and `catway` answers it outside the §7
table as here (`cmd/catway/connsdialog.go`). The browser's answer adds `uri`
(the `cats://pair` link, `ctlproto.PairURI`) and `qr` (`{size, path, quiet}`:
the code as SVG path data). It mints device codes only; `peer` is refused. These
methods were once socket-only, on the argument that a stolen session cookie
should not buy a permanent credential, but any browser session can run `catctl
pair` in a pane, so the restriction withheld convenience rather than
capability. Each browser mint and revoke is logged with the connection that
asked.

**Why a grant and not the password.** A method that returned the shared secret
would be an escalation: any local process can reach this socket — a plugin, a
`curl | sh` postinstall, one of the coding agents this machine exists to run —
and the password reaches catway from anywhere on the network, forever, with no
revocation short of a restart. Worse, `catctl pair` run *inside a cats pane* has
its output swept into `~/.local/state/cats/history.json`, writing to disk the one
secret `internal/gwauth` promises never touches it.

The grant instead:

| | Grant | Shared password |
|---|---|---|
| Lifetime | `gwauth.PairTTL`, 5 minutes | forever |
| Uses | exactly one | unlimited |
| What it buys | a device grant (or, for an old app, a session) | full access |
| Revoked by | redemption, expiry, restart | changing it and restarting |

Redemption is `POST /login` with the grant where the password would go — no new
endpoint. A native client sends `Accept: application/json` and gets the
credential in the body (a `wire.LoginReply`) rather than a cookie and a 303.
Adding the `device` form field, whose value is the device's name, asks for a
**device grant** rather than a session (N-082):

```bash
curl -sk -H 'Accept: application/json' -d "password=$TOKEN" -d "device=Pixel Fold" https://host:8421/login
# {"credential":"catsdev_6R0b…","grant_id":"8c5813c2"}

curl -sk -H 'Accept: application/json' -d "password=$TOKEN" https://host:8421/login
# {"session":"1785761652.87439135…","expires_at":1785761652}     (no device field: the old shape)
```

Either credential then rides `Authorization: Bearer …` on `/ws`, since a native
client has no cookie jar. A session there grants nothing new: the same value is
already accepted from the cookie, and `ValidSession` still bounds it by
signature and expiry. A device grant is accepted wherever a session is, and
only from that header. It survives catway restarts, lives (as a hash) in
`<state_dir>/peer-grants.db`, and ends only when revoked: by `device.revoke`
below, or by the device itself with `POST /device/v1/unpair`. See
[Auth and TLS](../subsystems/auth-and-tls.md#device-grants).

`pair` takes an optional `label` in its params (`{"label":"fold"}`, from
`catctl pair device fold`), which names the device grant the code becomes.

Under `--auth none` with no [LAN listener](../subsystems/auth-and-tls.md#the-lan-listener)
there is nothing to pair with and the method fails saying so.

**Peer grants.** `pair` takes optional params, `ctlproto.PairParams`
(`{"peer":true,"label":"laptop"}`). With `peer` set, the token is of the peer
kind: it redeems only at `POST /peer/v1/pair`, by another catway, for a durable
peer-sync grant rather than a session — see
[peer sync](../subsystems/peer-sync.md#pairing). The `PairInfo` then carries
`"kind":"peer"`. It fails up front when the grant table could not be opened
(no state directory), rather than at redemption on the other machine.

### `peer.grants` / `peer.revoke`

`peer.grants` lists the peer grants this catway has issued
(`ctlproto.PeerGrantList`: `{grants:[{id, label, peer, created, last_used}]}`,
Unix seconds, oldest first). `label` is what the operator gave `pair peer`;
`peer` is what the redeeming catway called itself. Neither the credential nor
its hash is ever returned. `peer.revoke` (`{"id":"258e3a60"}`) deletes one and
answers with it; the next request carrying that credential is refused.

```bash
catctl peer-grants
catctl revoke-peer-grant 258e3a60
```

They are transport methods for the reason `pair` is: they administer
credentials, and a browser session that could revoke grants could cut the
owner's other machines off.

### `device.grants` / `device.revoke`

The same pair of methods for **device grants**, the durable credentials paired
phones hold. `device.grants` answers a `ctlproto.DeviceGrantList`
(`{grants:[{id, label, device, created, last_used}]}`, Unix seconds, oldest
first). `label` is what the operator gave `pair device`; `device` is what the
phone called itself at `/login`. `device.revoke` (`{"id":"8c5813c2"}`) deletes
one and answers with it. From then on the device's requests, and its next
socket, are refused, and a socket it already has open is closed before the
reply goes out: the guard records which grant admitted each `/ws` connection
(see [Auth and TLS](../subsystems/auth-and-tls.md)).

```bash
catctl device-grants
catctl revoke-device-grant 8c5813c2
```

Peer and device grants share one table but never cross: each verb lists and
revokes only its own kind, so `revoke-peer-grant` given a phone's id answers
"no such peer grant".

Like `pair`, both are also answered for the browser (the connections dialog's
paired-devices list and its revoke button), outside the §7 table and under the
same names. The peer pair is not: the browser has no screen for it.

### `clipboard.read`

Returns the **host** system clipboard's text — the machine the server runs on,
read with `pbpaste` on macOS and `wl-paste` / `xclip` / `xsel` on Linux/BSD
(`internal/clipboard`). Its `data` is a `ctlproto.ClipboardData`.

```bash
catctl clipboard              # raw text on stdout, so it pipes
catctl --json clipboard       # {"text":"…","truncated":false}
```

```json
{ "text": "func main() {\n", "truncated": false }
```

An empty clipboard is `{"text":""}` and a **successful** answer — "nothing has
been copied yet" is a normal state, and reporting it as a failure would have a
consumer show an error for it. `truncated` marks a clipboard larger than
`clipboard.MaxBytes` (4 MiB): the text is the leading portion, cut on a whole-rune
boundary. A host with no reader on `PATH` fails with a message naming the tools
to install, which a client should read as "this host will never answer" rather
than as a transient error.

**Why this is not a §7 command.** The same reason as `pair`, applied to a
different asset. The §7 table is shared with the network-facing browser front
end; the clipboard is the *user's* rather than the session's — it holds whatever
they last copied in any application, which on a work machine is as likely to be a
password as a paragraph. A remote client holding a session cookie must not be
able to ask for it. Keeping the method off that table is what confines it to the
owner-only socket.

**Why there is no config flag on top of that.** A caller already holding this
socket can `pane.send_input` `pbpaste` into any shell pane and `capture` the
answer. A switch here would gate nothing it does not already have — it would only
make the honest path look more privileged than the dishonest one. The socket's
`0600` owner-only mode is the boundary; see the security note at the end.

**Why read-only, and only here.** OSC 52 already gives a program running inside a
pane a working clipboard *write* path, and it is write-only by design: a terminal
that answered clipboard reads would let anything that can print bytes exfiltrate
the clipboard. (The write path is narrower than OSC 52 allows, too. An empty
write, which is OSC 52's clear, is dropped at catway, so a pane can replace the
clipboard but not empty it.) The read path therefore stays off the terminal
stream entirely.
The browser needs none of this either — it has `navigator.clipboard`, and in the
mac app catapp's native bridge, for its own machine's clipboard.

## Two methods that do not return immediately

```mermaid
sequenceDiagram
  participant C as client
  participant S as ctlproto server
  participant L as catway loop
  participant TH as cathost

  rect rgb(240, 240, 240)
    Note over C,TH: pane.wait_for_output — unary, but delayed
    C->>S: {"method":"pane.wait_for_output", "params":{"pane":1,"pattern":"...","timeout_secs":120}}
    S->>L: register a waiter
    L->>TH: set_output_stream {pane: 1, enabled: true}
    TH-->>L: pane_output chunks (raw PTY bytes)
    L->>L: match the pattern
    L->>TH: set_output_stream {enabled: false}
    S-->>C: single Response (matched, or timed out)
  end

  rect rgb(240, 240, 240)
    Note over C,TH: events.subscribe — the one streaming method
    C->>S: {"method":"events.subscribe", "params":{"pane":1}}
    S-->>C: ack Response
    loop until the client disconnects
      L->>S: Subscriber.Send(event, data)
      S-->>C: Event frame
    end
  end
```

**`pane.wait_for_output`** keeps the unchanged envelope — one request, one
response — the server just grants it a longer backstop. Matching runs against the
**raw byte stream**, not rendered frames, because frame coalescing would swallow
fast-scrolling transient output, and because the final pre-exit output must be
caught before `pane_exited`. Streaming is armed per pane only while a waiter
exists, so a pane with no waiter never pays the cost.

**`events.subscribe`** is the only streaming method, and is routed to a separate
`StreamDispatch` rather than the unary dispatcher — which is why it is *not* an
`app.Cmd*` name and is absent from `app.CommandNames()`.

The app never touches the socket. It holds a `Subscriber` and calls `Send`, which
is **non-blocking**: when a client's buffer is full — a slow or dead reader — it
returns false and the app drops the subscriber, mirroring the browser's
slow-connection drop.

### Event names

| Event | Meaning |
|-------|---------|
| `pane_exited` | the pane's child process exited |
| `pane_agent` | detected agent identity or state changed |
| `pane_title` | the program set the pane's title (OSC 0/2) |
| `pane_cwd` | the pane's working directory changed (OSC 7) |
| `pane_notify` | a notification was raised — an agent state change (blocked, or a background run finished), or anything sent through `ui.notify` |
| `ui_action` | somebody took an action on a notification (`ui.action`, or a push action button) |
| `pane_open_file` | cats is asking the editor in this pane to open a path (`pane.open_file`) |
| `pane_added` | a pane entered the session (split / new tab / new workspace) |
| `pane_removed` | a pane left the session |
| `focus_changed` | the globally-focused pane changed |
| `theme_changed` | the effective appearance changed (`config.set` / `theme.save` / `theme.delete`) |
| `host_connected` | a cathost completed its handshake and is serving |
| `host_disconnected` | a cathost's link dropped, or it was detached |
| `runbook_finished` | one runbook run ended — see [Runbooks](#runbooks) |

The last four name no pane. They carry `pane: 0`, so a pane-scoped subscription
(`{"pane": 3}`) will not see them — a client that asked about one pane asked
about one pane. Take two streams, or one unfiltered stream, if you want both.

`host_connected` / `host_disconnected` are named for the **link**, not for
`host.attach` / `host.detach`. Those commands edit the roster and answer
immediately — `host.attach` returns before a packet has been sent, because the
dial has its own retry loop — so an event named after them would fire at a
moment that has nothing to do with them. What these report is the handshake
completing and the pump returning, which is when the machine became usable and
when it stopped being. They strictly alternate: a box that is switched off
produces one `host_disconnected`, not one per reconnection attempt, and a
`host_connected` fires again on every successful reconnect. `error` carries the
cause when the link broke by itself and is empty for a deliberate detach.

`pane_notify` carries `id` and `actions` when the notification declared buttons
(see `ui.notify` below): a subscriber that wants to answer one — a chat relay, a
status bar, a phone bridge of your own — has the id to send `ui.action` with and
the labels to draw, without a second call. `ui_action` then reports the tap,
**after** the action's own input has already been injected, along with `source`
(`control` for a `ui.action` command).

`pane_open_file` is the one event that is a **request** rather than a fact.
Everything else here reports something that happened; this one asks the editor
running in the named pane to open `path` (at `line`/`column` when given, both
1-based). An editor subscribes filtered to its own pane and needs nothing else:

```bash
catctl events.subscribe --params '{"pane":7,"events":["pane_open_file"]}'
```

Every event but `theme_changed` names a pane — `ui_action` names the
notification's pane, which is 0 for a session-level one. `theme_changed` is
**session-scoped**: it
is emitted with pane 0, so a subscription that filters on a pane will not see it.
That follows from the filter's contract — a client that asked about one pane
asked about one pane — so a client wanting both takes two streams, or one
unfiltered stream and matches panes itself.

Its payload is the fully **resolved** appearance (`app.ConfigTheme`: the named
theme with the user's per-key overrides already applied, and a concrete font), so
a subscriber restyles from the event alone with no follow-up `config.get`. It is
emitted only when the effective look actually changed — a `config.set` that only
rebound a copy-mode key is silent, even though the browser still gets its
(idempotent, cheap) theme push.

```bash
catctl events            # everything
catctl events 1          # just pane 1
catctl events.subscribe --params '{"events":["pane_notify","pane_exited"]}'
```

## Command vocabulary

Every command below is available identically from the browser (`cmd` message) and
`catctl`. `catctl commands` prints the live list.

**Which window a command acts in.** A browser connection is a *view* — it shows
one workspace — and every command that has an implicit workspace ("the active
one") resolves it against the view that issued the command. So `tab.focus` in
one window does not switch another window's tabs, and `workspace.focus` moves
only the window that sent it.

`catctl` has no window. Its commands resolve against the **primary view**: the
most recently focused desktop window. That is what "the active workspace" and
"the focused pane" have always meant, and with a single window open it is
exactly the old behaviour. The same is true of hook actions, runbook steps, and
anything else driving the session from outside a browser.

Each command's params struct, result struct, and its two dispatch properties are
also available as data — `app.CommandSpecs()`, described in
[Protocols](index.md#the-command-table-as-data) — which is what a generated
client is emitted from. The one worth knowing before writing a client: the
commands marked `ReplyRequired` there (`read`, `capture`,
`pane.wait_for_output`, `worktree.list`, `plugin.list`, `plugin.check_updates`, `path.list`,
`config.get`, `theme.list`) are **silently dropped** when sent without a reply
channel, since a result with nowhere to go is not worth producing.

### Panes

| Method | Ergonomic verb |
|--------|----------------|
| `pane.split` | `split [h\|v] [pane]` |
| `pane.close` | `close [pane]` |
| `pane.keep` | `keep [pane]` — cancel the auto-close countdown on a cleanly exited pane (`panes.autoclose_exited`), for every window watching it. A pane with no countdown running succeeds unchanged |
| `pane.focus` | `focus <pane>` |
| `pane.focus_direction` | `focus-dir <left\|right\|up\|down>` |
| `pane.cycle` | `cycle [prev]` |
| `pane.last` | `last` |
| `nav.back` | `back` |
| `nav.forward` | `forward` |
| `pane.swap` | `swap <left\|right\|up\|down>` |
| `pane.swap_with` | — (raw only) |
| `pane.zoom` | `zoom [pane]` |
| `pane.fill` | `fill [on\|off] [pane]` — see [filling the window](#filling-the-window) |
| `pane.rename` | `rename-pane <pane> <name...>` |
| `pane.flag` | `flag <pane> <kind> [note...]` / `unflag <pane>` |
| `pane.resize_border` | `resize <border> <ratio>` |
| `pane.send_input` | `send <pane> <text...>` / `run <pane> [text...]` |
| `pane.send_keys` | `type <pane> <text...>` / `keys <pane> <CODE[:mods]...>` |
| `pane.wait_for_output` | `wait <pane> <pattern> [timeout_secs]` |
| `scroll` | `scroll <pane> <delta>` |
| `read` | `read <pane> <r0> <c0> <r1> <c1>` |
| `capture` | `capture <pane> [lines]` |

`send` stages text without submitting; `run` types it and presses Enter. Both map
to `pane.send_input` — the difference is one flag.

#### Filling the window

`pane.fill` gives a pane [the whole of a window](../concepts.md#a-pane-that-fills-the-window),
without the sidebar, the tab bar or the pane's header. `{"on": true}` and
`{"on": false}` say which, and no `on` toggles. The reply is `{"on", "pane"}`.

It is for a window to do or for the program in the pane, and they mean slightly
different things:

| Sent by | `pane` | Effect |
|---------|--------|--------|
| a window | optional, the focused pane by default | that window; the pane is focused first if it has to be |
| anything else, with a `pane` | the pane to enlarge | the window that is typing into that pane, the one used last if there are two. **Refused** when there is none, so a program in the background cannot take a window over |
| anything else, without one | — | the pane being typed into in the window used last |

A program that wants the window for a mode of its own sends its own pane both ways:

```json
{"method": "pane.fill", "params": {"on": true,  "pane": 12}}
{"method": "pane.fill", "params": {"on": false, "pane": 12}}
```

Giving the window back when it does not have it succeeds and does nothing, so it
can be sent on every way out. The pane is resized once, a moment after the reply,
when the window has reported how many cells it holds. The user can leave at any
time and the program is not told, other than by the resize. It also ends when the
focus moves to another pane and when the pane's shell exits.

`cols` / `rows` are the window's cell grid in the mode being switched to, which
only a browser knows; they are ignored from anything else. A viewer is refused.
Like `agents.grid`, it is not recorded into runbooks.

`pane.send_keys` is the typed twin of `pane.send_input`. `send_input` pastes:
its text goes through the pane's paste encoder, so an app with bracketed paste on
is told it was pasted. `send_keys` presses keys: each stroke goes through the key
encoder a browser keystroke uses, under the pane's live keyboard modes, and the
app reads typing. Two things need that. Claude Code (2.1.283 on) treats pasted
text as material, not as the user's request, so a prompt an automation client
delivers by paste can be declined as "only pasted text". And an app's own pickers
want keys that have no paste form: `↓` into a list, `←`/`→` on a slider, a bare
`s` on a menu row.

Its params are `{"pane": N, "keys": [...]}`, each key either `{"text": "…"}`
(typed a rune at a time on a US layout; a rune with no key is sent as its own
text) or `{"code": "ArrowDown", "mods": 1}` (a W3C `KeyboardEvent.code` and the
browser protocol's modifier bits). Typed text holds no control characters: a
newline is `Enter` or `shift+Enter`, and which one is the caller's call, so it
is said as a named key. One call is one write to the pane. An app that guesses
pastes from the size of a burst sees a long call as exactly that, so the pacing
is the caller's: split a long text over several calls (a call over 4096 keys is
refused). The gates are `send_input`'s: unknown pane, host down, locked
workspace.

`capture` with `lines` 0 returns the whole buffer. How far back that goes is a
memory budget per pane, so it depends on the width: about 6,100 rows at 80
columns, 2,300 at 215 (see [Terminal](../subsystems/terminal.md#scrollback)).
Plain text always comes back whole. With `ansi`, a pane full of cell-by-cell
colour can hold more than one reply carries, and then only the newest rows come
back.

`capture` of an **exited** pane answers from catway's copy of the last screen
the pane showed, because cathost drops the pane's emulator, and its scrollback,
when the process exits. Either scope gets that screen (the recent scope's
`lines` keeps its last N rows), as plain text with trailing blanks trimmed.
`ansi` and `unwrap` cannot be honoured, nor can the recent scope when the pane
was scrolled into its history, so those fail with "pane N has exited; only its
last screen is kept". `read` of an exited pane still fails with "pane N has
exited".

`nav.back` / `nav.forward` walk the **focus-location history**: every place
focus lands — by click, tab or workspace switch, split, or a command — is an
entry, and back/forward step through them, revealing the pane wherever it now
lives (across tabs and workspaces). The history is per **window**, like the
view itself: each browser window walks its own trail. A view-less caller
(`catctl back`, a hook, a runbook step) walks the primary window's. Bursts of
directional focus moves within one tab coalesce into a single entry; entries
whose pane has since closed are dropped in passing; walking past either end is
a silent no-op. The browser binds ⌘[ / ⌘] and the mouse's back/forward buttons
to these.

`pane.split` returns `{"pane": N}`: the id of the pane it created, which it also
focuses. Take it rather than diffing `pane.list` around the call — that diff is
racy by construction, since another client's split can land in the same window,
and a caller that guessed wrong types into someone else's pane.

It also takes the same optional spawn params as `tab.create` — `cwd`, `command`
(an argv exec'd as the pane's process instead of a shell), and `env` — so "open a
split running X" is one round trip with no shell in the middle: no quoting, no
bracketed-paste assumption, no race against the shell's startup. Without them the
new pane inherits the split pane's live working directory. A `command` is refused
in a locked workspace, exactly as `tab.create`'s is; a bare split is the user
asking for a shell and goes through.

`host` behaves differently here than on `tab.create`, and deliberately: a split
with no `host` lands on the machine of **the pane being split**, not on the
workspace's default host. A split means "another terminal beside this one", so a
split of a guest pane stays on the guest's machine — which is also what makes the
inherited `cwd` meaningful, since it is a path on that filesystem. `tab.create`
and `workspace.create` have no neighbouring pane to ask, so they keep taking the
workspace's host.

```bash
catctl pane.split --params '{"direction":"v","command":["ced","main.go"]}'
# {"pane": 7}
```

### Tabs and workspaces

| Method | Ergonomic verb |
|--------|----------------|
| `tab.create` | `new-tab` |
| `tab.close` | `close-tab [num]` |
| `tab.focus` | `tab <num>` |
| `tab.rename` | `rename-tab <num> <name...>` |
| `tab.pin` | `pin-tab [num]` / `unpin-tab [num]` |
| `tab.move` | — |
| `tab.move_to_workspace` | — |
| `workspace.create` | `new-ws [name...]` |
| `workspace.close` | `close-ws [id]` |
| `workspace.focus` | `ws <id>` |
| `workspace.rename` | `rename-ws <id> <name...>` |
| `workspace.move` | — |
| `workspace.lock` | `lock-ws [id]` / `unlock-ws [id]` |
| `workspace.flag` | `flag-ws <id> <kind> [note...]` / `unflag-ws [id]` |
| `workspace.settings` | `set-ws <id> <setting> [value...]` |
| `workspace.clean` | `clean-ws [id] [leave \| park \| run <text...>]` |
| `workspace.sleep` | `sleep-ws [id] [leave \| park \| run <text...>]` |
| `workspace.wake` | `wake-ws <id>` |

`tab.move_to_workspace` moves a tab, with its panes and their live terminals,
into another workspace: `{"workspace":"w2","num":3}`. That is how a tab travels
between **windows** — a window is a view on one workspace — and it is the one
tab verb that crosses a workspace boundary. Tab numbers and public pane ids are
per workspace, so the tab is renumbered on arrival and the result reports its
new number; `from` names the source workspace, defaulting to the caller's own
view. Moving a workspace's last tab empties it, and an empty workspace is
dropped, as `tab.close` does.

> A moved pane's `CATS_PANE_ID` environment variable still names its old handle
> — it was set when the process spawned and cannot be rewritten. Nothing breaks
> (the `p_<raw>` form resolves in any workspace), but a script that cached the
> `w1:p3` string is holding a handle that has moved.

`tab.pin` guards a tab against closing: `{"num":2,"pinned":true}` pins it,
`"pinned":false` unpins it, and an omitted `num` means the caller's active tab.
While pinned, every path that would make the tab disappear is refused with a
message naming the tab — `tab.close`, `pane.close` on the tab's **last** pane,
`workspace.close` (and a worktree remove, checked before the checkout is
touched), `workspace.sleep`, and the exited-pane reaper and auto-close.
`workspace.clean` skips the tab entirely: none of its panes is closed, parked
or typed into, and the result counts it under `pinned`. What stays allowed is
anything the tab survives: splitting it, closing one of several panes in it,
and `tab.move_to_workspace`, which carries the pin along. The pin is durable
across restarts and appears as `pinned` in `tab.list` and the layout's tabs.

`tab.create` opens the tab in the active workspace unless it names one:
`{"workspace":"w2"}` puts the tab there instead, without moving the viewport. It
exists for fan-out — the browser's "start in all workspaces" plugin launch sends
one `tab.create` per workspace — where focusing each workspace in turn would
scroll the user through the session as a side effect and leave them wherever the
last call landed. Everything else follows the named workspace too: `title` is
applied there (tab numbers restart per workspace), the returned `pane` is the new
tab's root pane rather than whatever the viewport has focused, an omitted `cwd` is
inherited from *that* workspace's last tab, and the lock consulted is its own.
A workspace with a `start_dir` setting (see [Settings](#settings)) opens a tab
with no `cwd` there instead of beside its neighbour.

`workspace.create` takes a `repo` to open a workspace on a project that is not
on disk yet: the repository is cloned first and the workspace starts in the
checkout. `repo` is a git URL, or `owner/repo` as shorthand for
`https://github.com/owner/repo.git`. With it, `path` is the folder the clone
goes *into* — the checkout lands in `<path>/<repo name>` — and the command
answers once the clone has finished:

```bash
catctl workspace.create --params '{"repo":"rohanthewiz/cdx","path":"~/projs/go"}'
# {"id": "w4"}   — rooted at ~/projs/go/cdx
```

A destination that is already a checkout of the same repository — its `origin`
names it, over https or ssh alike — is opened as it is, with nothing cloned or
fetched, and the result carries `"reused": true`. Any other destination that
already exists fails the command (`already exists: …`) rather than being
overwritten. The clone never prompts: a private repository needs
credentials git already has (a credential helper, or an ssh key in the agent).
Without them the command fails with `not signed in to <host>: …` (https) or
`ssh access to … was refused: …` (ssh), naming the fix — for GitHub,
`gh auth login` then `gh auth setup-git` — with git's own line in parentheses.
To clone GitHub over ssh by default, say so once in git's own config
(`git config --global url."git@github.com:".insteadOf https://github.com/`).
Cloning is local-only — `repo` with a non-local `host` is refused.

`workspace.lock` sets a workspace aside for hand work: while it is locked, two
commands refuse it — `tab.create` **carrying a `command`** (the path a plugin
action and an agent launch both arrive on) and `pane.send_input` into any of its
panes. Everything else goes through, so a bare `tab.create`, a split, or typing
in the browser still works exactly as before; the point is to keep plugins and
agents out, not to freeze the workspace. The browser front end adds one courtesy
of its own on top of those two refusals: it dims a locked workspace's agents in
the AGENTS section, and declines the click that would land you in it — on the
workspace's own sidebar row and on any of those dimmed agent rows, whose
`agent.focus` reveals a pane by switching workspace. That is presentation only:
`workspace.focus` and `agent.focus` on a locked workspace are still ordinary
commands and still succeed, which is what the palette and the keyboard use.
`lock-ws`/`unlock-ws` are two verbs over
the one command, the same way `send`/`run` both reach `pane.send_input`; with no
id they act on the active workspace. The lock is durable (it survives a catway
restart) and reported by `workspace.list` as `locked`, but it is a guardrail
rather than a permission boundary — `workspace.lock` is itself an ordinary
command, so anything holding the control API can lift it.

### Settings

`workspace.settings` changes a workspace's preferences — what the row's
**settings…** dialog edits. It is a **patch**: each setting is optional, an
omitted one is left as it is, and an empty value puts it back to its default, so
two clients each setting a different field never undo one another. `id` defaults
to the active workspace, as for `workspace.lock`.

| Field | Meaning |
|---|---|
| `dev_branch` | The project's development branch — what the workspace row's sync dot compares with its remote. `""` (the default) is automatic: `main`, or `master` where that is still the name. |
| `sync_remote` | The remote the sync dot compares that branch with. `""` (the default) is automatic: the branch's own configured remote, else `origin`. Set it to `upstream` in a fork, to see when the project has moved on rather than when your fork has. |
| `idle_agents` | What `workspace.clean` / `workspace.sleep` do with an idle agent when the caller names no `agents` mode: `"leave"` (the default) or `"park"`. `"command"` is not accepted: it needs the text to type. |
| `start_dir` | Where new tabs open, instead of beside the neighbouring tab: relative to the workspace's folder (`web`, `../shared`) or absolute. `""` (the default) keeps the neighbour rule. |
| `env` | Extra environment for every pane spawned in the workspace from now on, as an object of strings. It replaces the whole set (`{}` clears it). |

```json
{"id": "w2", "dev_branch": "develop"}
{"id": "w2", "dev_branch": ""}
{"id": "w2", "sync_remote": "upstream", "idle_agents": "park"}
{"id": "w2", "start_dir": "web", "env": {"NODE_ENV": "development"}}
```

A branch name is trimmed, a leading `refs/heads/` is dropped, and anything git
would refuse as a branch name (spaces, `..`, a leading `-`, …) fails the command
without changing anything. A remote name is checked by the same rules, which
also refuse a URL: the setting names one of the checkout's remotes. Both are
taken at their word: a branch or remote the checkout does not have makes the
sync state unknown, not a silent fallback to `main` or `origin`.

A start directory is checked for shape only, since it names a directory on the
workspace's host, which may be another machine. A leading `~` is refused,
because nothing expands it. A directory that turns out not to exist is the
spawning host's to report: the shell starts in the home directory instead, with
a note in the pane. The start directory applies to panes on the workspace's own
host: a new tab with no `cwd` of its own, the shell a wake starts, and a split
whose source directory is unknown. It does not apply to a restored pane, which
goes back where it was, or to an agent that wake resumes, which starts in the
workspace's folder where its conversation was recorded. An explicit `cwd`
always wins.

Env names must be portable identifiers (`[A-Za-z_][A-Za-z0-9_]*`). `CATS_*`
names are refused, because cats sets those on every pane itself. Values are
literal: there is no `$VAR` expansion, since no shell sits between the setting
and the spawn. A value may not contain a NUL or a line break. A `tab.create`'s
own `env` wins over the workspace's. The env is saved in the session file and
shown in the settings dialog, so it is not a place for secrets.

Settings are durable, and `workspace.list` (and the layout) carry them as flat
fields beside `locked` and `flag`, omitted while at their default. A setting
change re-runs the sync check at once. The start directory and env take effect
at the next spawn; a running shell keeps what it started with.

### Clean, sleep and wake

A workspace is normally either fully alive — every pane a live PTY on its
cathost, restart or not — or gone, with its name, flag, lock and todos. These
three commands add the state in between, so a workspace can stay in the list
for quick access without a terminal running in it.

`workspace.clean` closes a workspace's **idle** panes and leaves the rest: an
exited pane, or a shell sitting at its prompt with no foreground job, closes;
a running build, an editor, a plugin, or an agent mid-turn stays. `{"id":"w2"}`
names the workspace, an omitted id means the caller's own (the
`workspace.lock` default). The result says what happened —
`{"closed":3,"kept":1,"kept_panes":["w2:p4"]}`. A **pinned** tab (`tab.pin`)
is out of reach: its panes are not examined at all, and `"pinned":1` counts the
tabs skipped; a sleep refuses outright while the workspace holds one.

`workspace.sleep` is clean's empty case made explicit: it requires that nothing
busy is left, and then keeps the workspace in the list with **no terminal at
all**. A busy pane makes it fail without closing anything, naming the panes in
the way (`cannot sleep workspace w2: 2 panes still busy (w2:p1, w2:p3)`). A
clean whose verdict is "everything goes" sleeps the workspace the same way
rather than emptying it pane by pane. The last awake workspace cannot sleep.

The layout is deliberately not kept. A sleeping workspace holds one placeholder
pane and nothing else; `workspace.wake` turns that into a fresh shell in the
workspace's directory. So is anything the panes had on screen: sleep is a tidy-
up, not a snapshot.

What sleep can keep is the one thing worth more than a layout: which agent
conversations were running. An **idle agent is not idle** by default — its
context is exactly what you would lose — so both commands leave it alone unless
told otherwise with `agents`. An omitted `agents` follows the workspace's
`idle_agents` setting, which is `"leave"` unless set to `"park"`. A caller that
means "leave" whatever the setting says sends `"leave"`, as the browser's menu
rows do:

| `agents` | an idle agent's pane |
|---|---|
| `"leave"` (built-in default) | stays; a sleep that finds one fails as for a busy pane |
| `"park"` | closes, and its session id is parked on the workspace — `wake` resumes it in a pane of its own; an agent with no known session stays |
| `"command"` | gets `command` typed into it (and Enter), and stays — `/exit` to have it shut down cleanly, `/compact` to have it tidy up first |

Under `"command"` a sleep never sleeps on the spot: it sends the command,
closes the plain idle panes, and reports `"asleep":false` with the agents it
left; sleep again once they have gone (an exited pane is idle, and closes on
its own when `panes.autoclose_exited` is on). A resumable session is one the
runtime knows through the [agent hooks](../reference/cli.md#catctl-integration) or the
daemon's own detection, and it is resumed the way a cold restart resumes a
pane: the pane execs the agent's native resume command (`claude --resume <id>`,
`codex resume <id>`, …) on the host the transcript lives on.

`workspace.wake` needs the id: the caller's own workspace is awake by
definition. `workspace.focus` on a sleeping workspace wakes it first, which is
how a click on the sidebar row brings one back. A sleeping workspace refuses
`tab.create`, a split, and a tab moved into it — none of them wake it as a side
effect, so the browser's "start in all workspaces" fan-out skips it as it skips
locked ones. Sleep is durable: a restart respawns nothing into a workspace
that was asleep, and `workspace.list` reports it as `asleep`, with `parked`
listing the agents (`[{"agent":"claude","pane":"w2:p3"}]` — the pane is where
it used to live) a wake will bring back.

What counts as busy is the runtime's call, made on the loop against live
state: the daemon reports a foreground job the moment one starts or ends
(`pane_job`, off the same `tcgetpgrp` the agent detection already runs), and
the agent state is whatever the hooks and detection currently say. A pane the
runtime cannot vouch for — its host disconnected, or its PTY not yet created —
is kept: a clean issued during an outage must not read "no answer" as "nothing
running".

### Flags

`pane.flag` and `workspace.flag` pin the user's own annotation to a pane or a
workspace: a glyph with a meaning, plus an optional note.

```bash
catctl flag 7 followup "waiting on the API review"
catctl flag-ws w2 warn "flaky tests in here"
catctl flag 7 🍕                 # a glyph of your own; the note explains it
catctl unflag 7                  # kind "" clears, as an empty name clears a title
```

The wire shape is `{"pane":7,"kind":"followup","note":"…"}` (or `{"id":"w2",…}`,
where an omitted id means the active workspace, the `workspace.lock` default).

`kind` is **either** one of six named kinds or a single glyph you invent, and the
two shapes are deliberately disjoint — a bare ASCII word must be a name we know,
so a misspelled `folloup` is refused rather than silently becoming a flag that
renders the word "folloup":

| kind | glyph | means |
|---|---|---|
| `followup` | ⚑ | come back to this |
| `question` | ? | waiting on an answer |
| `star` | ★ | worth finding again |
| `warn` | ⚠ | something is wrong here |
| `done` | ✓ | handled — nothing left to do |
| `note` | ▤ | just a note |

The glyph column is the *fallback* rendering, and the one the CLI lays out in its
columns. A client with a real icon for a named kind may draw that instead — the
browser sidebar draws `note` as a page icon — but every client must be able to
fall back to the glyph, because a custom kind has nothing else to draw.

A custom glyph is at most 8 code points (enough for a ZWJ emoji sequence) and may
contain no whitespace or control characters. The note is sanitized rather than
refused — it is prose someone typed — but it comes back single-line and capped at
500 characters. A note with no kind is dropped: every surface draws the glyph, so
an unmarked note would be a write nobody can see.

Flags are **durable**: they are in the session snapshot and survive a catway
restart, which is the whole point of pinning "come back to this" to something.

A pane's flag is stored on the pane, not on the agent running in it, even though
the browser's AGENTS list is where most of them get set. An agent has no identity
that survives a `/clear` or a crash; the pane does, so a flag set on "this agent"
is still there after the agent is restarted in place — and a plain shell can be
flagged too.

Every read carries them back: `pane.list` / `pane.get` and `workspace.list` grow
`flag`, `flag_note` and `flag_at_ms` (Unix milliseconds, when it was last set),
all omitted when unflagged. The browser draws the mark in four places — the
sidebar's WORKSPACES rows, the pane rows under them and its AGENTS rows, and the
pane header, whose chip shows the note inline and opens the flag menu on a
click.

`flag.list` is the cross-cutting read those per-scope lists cannot give you: the
flagged rows of `workspace.list` and `pane.list`, from every workspace and every
tab, in one snapshot.

```bash
catctl flags                     # everything, workspaces first then panes
catctl flags followup            # one kind (a glyph filters the same way)
catctl --json flags              # the raw payload, for scripting
```

```json
{"workspaces": [ … WorkspaceInfo rows … ], "panes": [ … PaneInfo rows … ]}
```

Params are `{"kind":"followup"}`, or none for every flag. The rows are the SAME
rows the two list commands return — same fields, same order, and the flagged
panes get the same `PaneMeta` merge — so a client that can draw a workspace row
or a pane row already knows how to draw this and there is no third row type. Both
arrays are always present, empty rather than null.

An unknown `kind` is refused with the setters' own `flags.ParseKind` error rather
than answered with an empty listing: "nothing matched" and "you misspelled it"
look identical in a list, so the listing declines to blur them.

`catctl flags` renders it as a table rather than JSON, because that verb exists
for a glance. Its first column is the argument the mutating verbs take — `w1`
for `flag-ws`/`unflag-ws`, the internal pane number for `flag`/`unflag` — so a
row can be acted on without a second lookup:

```
w1  ⚠ problem    cats                 2h ago  flaky tests in here
1   ⚑ follow-up  w1:p1 claude · idle  5m ago  waiting on the API review
3   🍕           w2:p1                1d ago  lunch build
```

### Queries (read-only, no effects)

| Method | Ergonomic verb |
|--------|----------------|
| `session.get` | `session` |
| `workspace.list` | `workspaces` |
| `tab.list` | `tabs [workspace]` |
| `pane.list` | `panes` |
| `pane.get` | `pane [pane]` |
| `host.list` | `hosts` |
| `flag.list` | `flags [kind]` |

These are answered straight from the `Session` with no backend effects.
`pane.list` / `pane.get` add one merge on top of it: each pane's runtime metadata
(`PaneMeta` — `agent`, `agent_state`, `agent_model`, `title`, `cwd`, `host`,
`plugin`, `plugin_type`) comes from the backend's per-pane cache, so a client
sees the same arbitrated agent identity and live title the browser chrome shows,
for every pane in the session rather than only the ones on screen. Every field
is omitted when empty.

`plugin` is the `CATS_PLUGIN_ID` the pane was launched with. `plugin_type` is
the [plugin type](../subsystems/plugins.md#plugin-types) and is the field to
read when deciding whether a pane is an agent that can take a prompt. An editor
reports `agent: "ced"`, because that label is how `pane.open_file` finds it,
together with `plugin_type: "editor"`. catway sets `editor` for every label in
`editor.agents`, and the mapped type for every label in `tools.types` (a
shell-started dbc reports `plugin_type: "db_client"`), so a client never needs
its own copy of either list. The rule,
which Go clients can call as `wire.PaneMeta.IsDropAgent`, is: `agent` is set,
and `plugin_type` is either empty or `agent`.
`flag.list` gets the same merge for the panes it returns — see
[Flags](#flags) — because a flag pinned to an agent is worth little in a listing
that cannot say which agent it is on.

`host.list` is the exception that proves the rule: the cathost roster is a set of
live connections, not domain state, so it is the backend that answers. Each entry
carries `id`, `label`, `connected`, `addr_kind`, `is_default`, `panes`, an
`error` explaining a host that is down, `latency_ms`, and `lists_dirs`. A session with no
`hosts:` block answers with the single synthesized `local` host — which is how a
client distinguishes "one machine here" from "the remote one is unreachable".

`latency_ms` is the last round trip measured to that cathost (see the
[orchestration seam](orchestration-seam.md#liveness)), omitted when unknown —
never measured, not connected, or a daemon too old to answer a ping. It is
fractional because a local unix socket lands well under a millisecond, and it is
the one number that separates a slow *session* from a slow *machine*: the same
keystroke feels the same whether the box is loaded or three thousand miles away.

`lists_dirs` reports that `path.list` can complete a path on that host — always
true for the local machine, and true for a remote one whose cathost speaks
`list_dir`. It is a separate flag from `local` because the two used to be the
same answer and are not any more.

`host.attach` and `host.detach` are the writers, and they edit the RUNNING
session: attach builds the daemon and starts dialing, detach stops it. Both also
rewrite the config's `hosts:` block — a roster that vanished on restart would
make the pair a toy — and both answer with the new roster, so a client repaints
from the reply. `host.attach` takes a config `Host` (`id`, `addr`, and
optionally `label`, `token`/`token_file`, `fingerprint`, `is_default`); an id
already on the roster, or an address catway cannot safely dial, is refused
before anything is written.

`host.detach` takes `{id, force}`. Without `force` a host still holding panes is
refused, because detaching abandons those terminals — the command cannot move a
running process between machines. With it, the panes are re-homed onto the
default host and respawn there as new shells (layout, names and public handles
survive; what was running does not), and the departing cathost is asked to close
the PTYs it held. The synthesized `local` host cannot be detached.

`server.reload_config` applies a hand-edit of `hosts:` the same way: the file's
roster is diffed against the running one, a new entry is dialed, a removed one is
detached and its panes re-homed. A label-only change keeps the connection; a
changed address redials and keeps that host's panes.

`pane.list`'s `host` and `workspace.list`'s `host` mean different things on
purpose: a pane's is *resolved* (which machine is holding that terminal right
now, default fallbacks applied), while a workspace's is the id it *stored* —
empty meaning "whatever the default host is" — because that field is a policy for
new panes rather than a location.

`workspace.list` also carries `cwd`: the workspace's identity directory, the
folder it was created for and the one an auto-named workspace takes its name
from. It is stored, not live — a shell that `cd`s away does not move it — so a
client can find "this project's workspace" with an exact path compare. Like a
workspace's `host`, it names a path on that workspace's machine.

### Worktrees, config, plugins, paths, server

| Method | Ergonomic verb |
|--------|----------------|
| `worktree.list` / `worktree.create` / `worktree.open` / `worktree.remove` | — |
| `config.get` / `config.set` | — |
| `host.attach` / `host.detach` | `attach-host <id> <addr> [label...]` / `detach-host <id> [force]` |
| `peer.list` / `peer.sync` | `peers` / `sync <peer> [workspaces\|todos\|plugins\|all ...] [pull\|push\|both]` |
| `peer.attach` / `peer.detach` | `attach-peer <id> <url> [token_file] [label...]` / `detach-peer <id>` |
| `theme.list` / `theme.save` / `theme.delete` | — |
| `plugin.list` / `plugin.uninstall` / `plugin.check_updates` / `plugin.dismiss_default` | — |
| `path.list` | — |
| `ui.notify` / `ui.action` | `notify <title...>` / — |
| `ledger.list` | `history [count]` |
| `ledger.output` / `ledger.jump` | `output <pane> <block>` / `jump <pane> <block>` |
| `pane.prompts` | `prompts [pane]` |
| `pane.search_session` | `search-session <pane> <text...>` |
| `pane.last_reply` | `reply [pane]` |
| `pane.open_file` | `open <path> [line]` |
| `file.stat` / `file.get` / `file.put` | `cp [-f] <src> <dst>` (a loop over all three) |
| `runbook.list` / `runbook.run` | `runbooks` / `runbook <name> [key=value ...]` |
| `runbook.record` | `record <start\|stop\|cancel\|status> [name] [overwrite]` |
| `agent.focus` | `agent <pane>` |
| `agents.grid` | `agent-grid [on\|off]` |
| `usage.refresh` | — |
| `server.reload_config` | `reload` |
| `server.stop` | `stop` |

`agents.grid` puts a **window** into its [agent grid](../concepts.md#the-agent-grid):
up to eight running agents, from every workspace, tiled over the pane area as
live terminals. `{"on": true}` / `{"on": false}` say which, and no `on` toggles.
`cols` / `rows` are optional and are the window's cell grid in the mode being
switched to; a browser sends them so that each terminal is resized once, and
anything else leaves them out. The reply is `{"on", "tiles", "more"}`, `more`
being the running agents that did not get a tile. `max` caps the tiles below
eight, for a small screen. It fails when no agent is running and when no window is
open. It is not recorded into runbooks: it changes what one screen shows, not the
session.

A **viewer** (the phone) may send it too, to a server that advertises
`viewer.grid`. Its grid only chooses which terminals it is streamed. Nothing is
resized, no focus moves, and the workspace it follows stays as it was. It is not
refused for want of agents and does not close when the last one quits: it stays
on, empty if need be, until the viewer turns it off. Each call states the whole of
it: `max`, and `pane`, the pane the viewer has opened to read (absent for none).
The opened tile is the one whose agent counts as looked at when it finishes, and
it stays while it is open even if its agent quits.

With `viewer.pane` advertised as well, `pane` may name any pane in the session,
whether or not it runs an agent, and it is given a tile if it has none. So
`{"on": true, "max": 1, "pane": 12}` streams a viewer pane 12 and nothing else,
though no window at the desk is showing it. A pane that is closed, or in a
sleeping workspace, is ignored. A server without `viewer.pane` ignores one that
is not a tile already.

While a window's grid is on, a few commands **sent by that window** mean
something else (a viewer's mean what they always do):

| Command | On the grid |
|---------|-------------|
| `pane.focus`, `agent.focus` | focus the tile, or leave the grid when the pane has none |
| `pane.focus_direction`, `pane.cycle` | move among the tiles |
| `pane.zoom` | leave the grid for that agent's workspace |
| `pane.fill` | the same, and the agent fills the window |
| `workspace.focus`, `tab.focus`, `workspace.create`, `tab.create`, `worktree.create`, `worktree.open` | leave the grid, then as usual |
| `nav.back` | close the grid |
| `pane.split`, `pane.swap`, `pane.swap_with`, `pane.resize_border` | refused |

Scripts are not affected: from `catctl`, a hook or a runbook step the same
commands act on the session as they always do, and only focusing a pane that is a
tile moves the grid's focus.

`usage.refresh` takes a rate-limit reading now instead of at the poller's next
tick (the sidebar's refresh control). It acks the *ask*, not the answer: the
reading is one network round trip away and arrives as a `usage` broadcast, so
every client sees the fresh numbers rather than only the caller.

Only the *instant* plugin verbs are commands. `install` and `update` shell out to
git and a build, whose output you want to **watch**, so the UI launches those as
`catctl plugin …` in a fresh tab rather than hiding minutes of subprocess work
behind one `cmd_result`.

`plugin.check_updates` is the read-only half of update, which is why it *is* a
command: it asks each installed plugin's git remote whether `plugin update` would
change anything (`git ls-remote`, plus a one-commit fetch to read the upstream
manifest's version and commit subject when it would) and changes nothing.
`{"ids":[…]}` narrows it, `{"force":true}` skips the server's 30-minute result
cache. Each entry carries a `status` — `available`, `current`, `skipped` (linked,
broken, or no git history) or `error` (with a `reason`) — plus short commits,
versions and `latest_subject`; `available` is the count, for badges. Treat an
unknown status like `skipped`.

`plugin.list` also carries `failed_defaults` when a default plugin (one a fresh
install seeds, such as cats-todo) failed to install and is still missing. Each
entry has the `id`, the `source` to pass to `catctl plugin install`, `attempts`,
`gave_up` (false while the next server start will retry), and the last
attempt's `error` and `output` tail. `plugin.dismiss_default {"id":…}` drops one
from the seed's state: the notice goes away and no retry follows. Dismissing an
id the server does not know succeeds.

The same ids are pushed to every browser as the `plugin_notice` message (see
the browser protocol), which puts a warning mark on the toolbar's plugins
button. A user who never opens the dialog then still learns that a default
plugin is missing.

The worktree commands act on the machine the addressed pane is on — `worktree.remove`
on the one its workspace's checkout belongs to — because git is a subprocess
acting on a filesystem. `worktree.list` reports that machine as `host`, and every
path in its answer (`repo_root`, `worktree_root`, each checkout) is a path there.
A host whose cathost predates the `worktree` capability is refused by name rather
than answered from the wrong disk, and a workspace whose host has been detached
cannot have its checkout removed at all — the directory is on a filesystem this
catway can no longer reach.

`worktree.create` (`{pane, branch, path, base}`) starts the new branch at
`base` when one is given — any revision git accepts, `"HEAD"` for the pane's
current commit. Without one it starts at the anchor pane's workspace's
development branch (its `dev_branch` setting), else `main`, else `master`, else
`HEAD`; a configured `dev_branch` the repository does not have fails the create
rather than quietly starting somewhere else. The trunk is the **local** branch,
never `origin/<trunk>`. The result's `base` names the start point actually used,
and `worktree.list`'s `base` is the one a create with no `base` would use. Both
are absent from a host whose cathost predates bases, which branches from `HEAD`.
The workspace opened on the new checkout inherits the source workspace's
settings, because it is the same repository with the same trunk.

Git work runs **off** the orchestrator loop at both ends, so a slow
`git worktree add` never stalls input on either machine.

### Peers

`peer.list` returns the configured peers (`{peers:[{id, label, url,
fingerprint, has_token}]}`) — the config's `peers:` block, nothing about
reachability. `peer.attach` (`{id, url, label, token, token_file,
fingerprint}`) and `peer.detach` (`{id}`) edit that block and the running
roster together and answer with the new list, the way the host pair does.

`peer.sync` runs one sync and answers with the whole report. Params:

```json
{"peer":"home","workspaces":true,"todos":true,"plugins":false,"direction":"both"}
```

At least one category must be set; `direction` is `both` (default: pull the
peer's state here, then push ours there), `pull` or `push`. The result:

```json
{"peer":"home","remote":"me@mini","direction":"both",
 "items":[{"side":"here","kind":"todos","name":"global","status":"synced","detail":"3 added, 1 completed, 12 unchanged"},
          {"side":"here","kind":"workspace","name":"scratch (/Users/me/tmp/scratch)","status":"skipped","detail":"no such folder on this machine"},
          {"side":"peer","kind":"plugin","name":"rohanthewiz.ced","status":"unchanged","detail":"already installed"}],
 "synced":1,"unchanged":1,"skipped":1,"failed":0,
 "lines":["sync with home (me@mini) — both, todos", "here: 1 synced, …", "…"]}
```

`side` is `here` (applied by this catway, the pull half) or `peer` (applied by
the other one, the push half — its own report, returned over the wire).
`status` is `synced`, `unchanged`, `skipped` or `failed`; `skipped` is a fact
about the machine (no equivalent folder, a linked plugin, a backlog row that
differs on both sides and was kept), `failed` is an attempt that errored.
`lines` is the same report rendered for a terminal — what `catctl sync`
prints. A sync that could not run at all (peer unreachable, credential refused)
still succeeds as a command: `error` is set, `items` is empty, because "could
not connect" is the report. See [peer sync](../subsystems/peer-sync.md).

The command is a long one — it waits on another machine, and a plugin install
is a clone plus a build — and it is Recorded: a runbook that ends with "sync
todos with home" is a reasonable runbook.

### File transfer

`file.stat`, `file.get` and `file.put` read and write files on the machine an
addressed pane runs on. `catctl cp` is the loop over them:

```bash
catctl cp devbox:/var/log/build.log .      # from a cathost
catctl cp ./patch.diff devbox:~/work/      # to one
catctl cp devbox:notes.md laptop:notes.md  # between two
catctl cp -f ./config.yaml devbox:/etc/app/config.yaml   # -f allows a replace
```

Either operand may be `host:path`, in the scp notation. A leading `/`, `.` or
`~` makes an operand local regardless of what follows, so `./weird:name` is a
path rather than a host.

**Which machine, and what a relative path means.** Both commands take `pane`
(the anchor — it picks the machine, and a relative path resolves against that
pane's live cwd *there*) and `host` (which overrides the anchor's machine, for
naming a file on a box no pane is anchored to). Paths travel **raw**: `~` is the
answering machine's user's home, and expanding it here would name a directory in
this machine's account. When `host` names a different machine than the anchor
pane's, the anchor cwd is dropped rather than used — a cwd from another
filesystem is not an anchor, it is a plausible-looking wrong answer.

**These are ranged, not streaming.** Every hop between a caller and a remote disk
is a whole-message transport with a ceiling — the orchestration seam's 8 MiB
frame, the control relay's 4 MiB line — and JSON renders bytes as base64, which
costs 4/3 of the payload on each. So the chunking is the **caller's loop** over a
stateless positional primitive: one megabyte per request, nothing held open
between chunks, a dropped link losing a chunk rather than a transfer.

| Params | Meaning |
|--------|---------|
| `path` | the file, raw (see above). Required. |
| `pane` / `host` | which machine, as above |
| `offset` / `length` | `file.get`: the slice to read. `length` is clamped to 1 MiB. |
| `data` | `file.put`: the bytes, base64 |
| `more` | `file.put`: this is **not** the last chunk. Absent means the put is the whole file. |
| `mode` | `file.put`: permissions for a file it creates (`0644` by default) |
| `overwrite` | `file.put`: allow replacing an existing file. Absent means refuse. |

`file.get` with **neither** `offset` nor `length` means "the whole file", and is
**refused by size** when the file does not fit in one chunk rather than answered
with its first megabyte. A prefix with `eof: false` is indistinguishable from a
whole file to a caller that did not check the flag, and a caller asking for a
whole file without ranging it is exactly that caller. A `file.get` result carries
`size` (the whole file) and `eof` (this slice reached the end); a transfer loop
terminates on `eof`, not on arithmetic, so a log that grew mid-copy ends where it
ends.

`file.put` writes through a **part file** and renames on the chunk that is not
`more`. So the destination name never holds a half-written file — an interrupted
transfer leaves `.name.cats-part` beside it, under a name nothing will mistake
for the real thing. Overwrite is refused on every chunk, not only the first, and
a refusal cleans up its own fragment.

Both are refused by name on a cathost too old to advertise the `file_transfer`
capability, rather than answered from the wrong disk. A file on **this** catway's
own machine is read in-process rather than round-tripped to the local cathost,
so transfer works there even against an old local daemon.

**Dragging a file onto a pane in the browser** uploads it into that pane's
working directory, on that pane's machine, through the same `file.put`. The
browser sends a bare filename and never learns the cwd — the anchor pane resolves
it — which is also why it cannot land in the wrong directory when somebody has
just `cd`'d.

**No new privilege.** Anything holding the control socket can already
`pane.send_input` a `cat` and read the pane back, and anything holding the
orchestration seam can already spawn arbitrary processes on that machine. What
changes is that neither has to any more.

### Command history

`ledger.list` is one record per command a shell ran in any pane, on any host —
newest first:

```bash
catctl history 20
catctl ledger.list --params '{"contains":"go test","failed":true}'
catctl ledger.list --params '{"host":"devbox","cwd":"/srv/app","limit":50}'
```

| Field | Meaning |
|-------|---------|
| `at` | when it started, RFC3339 with nanoseconds |
| `host` / `pane` / `handle` | where. `handle` is the public label at the time, stored rather than resolved later so a closed pane is still nameable |
| `cmd` / `cwd` | what ran, and the directory it started in |
| `exit` | **absent** when the shell reported no status — deliberately distinct from `0` |
| `duration_ms` | measured on the machine that ran it |
| `origin` | `human`, or the label of the agent holding the pane when it started |

**This is not your shell's history file.** Those record what was *typed*, per
shell and per machine, with no cwd, no status, no duration and no pane — and an
agent's commands are absent from them entirely, because an agent drives a PTY
rather than typing into a shell that writes one. `origin` is the field that
makes an agent's work reviewable.

The filters AND together. `contains` is a plain case-insensitive substring
rather than a regexp or a fuzzy match: the caller doing the interesting matching
is a palette that wants the recent list and will rank it itself, which is the
same division `path.list` draws. `failed` means *known* to have failed — a
command whose shell reported no status is not counted, since that is exactly the
case somebody is using the filter to investigate.

#### Blocks — a command's output, after the fact

Each record carries a `block`: a handle for the extent of that command's output
in its pane's scrollback.

```bash
catctl output 3 12        # print it (raw, so it pipes)
catctl jump 3 12          # scroll that pane's viewport to it
```

**A block is live terminal state, not a stored copy.** Its cathost holds it as
two *marks* that the terminal itself moves as the scrollback shifts — which is
why both verbs are round trips rather than reads of a stored row number. The
naive design (record the screen-buffer rows) is wrong in a way that only shows
up later: those rows count from the top of the scrollback, so every line evicted
when the buffer wraps shifts them by one, and a stored row would quietly address
somebody else's output. Nothing about the result would look wrong.

So a block whose rows have finally been discarded says so. `ledger.output`
answers `found: false` — a state, not a failure, because a caller walking a
history wants to know which entries are still readable rather than have the walk
stop — while `ledger.jump` refuses by name, since it has nowhere to go.

`ledger.jump` reveals the pane wherever it lives, as `agent.focus` does: the
window that asked moves to the pane's workspace and tab, and no other window
moves. From `catctl` it is the primary window. A window whose agent grid already
shows the pane keeps its grid.

`start_row` / `end_row` in the reply are screen-buffer rows **at the moment of
the answer**, which is the only moment they mean anything. An entry with no
`block` is one whose pane never pinned it, or one that outlived the pane it ran
in; it still lists, it just cannot be opened.

In the browser this is the sidebar's **History** section: a click jumps, and the
row's context menu copies the output.

It needs [shell integration](../reference/cli.md#verbs) installed
(`catctl integration install shell`): the records come from the OSC 133 marks a
shell prints around each command, which each cathost scans out of its own panes'
output. A shell with no integration produces no records — and one that prints
the marks but never the command line produces none either, since the field the
history exists for would be missing.

### Agent prompt history

`pane.prompts` is the agent's side of the same question: the last few prompts a
pane's coding agent was sent, newest first.

```bash
catctl prompts            # the focused pane's last 5
catctl prompts 3
catctl pane.prompts --params '{"pane":3,"limit":20}'
```

| Field | Meaning |
|-------|---------|
| `pane` / `agent` | the pane asked about, and the agent holding it now |
| `prompts[].text` | the prompt as the agent received it; a slash command reads as typed (`/model opus`), a `!` escape as `! git status` |
| `prompts[].at` | when the agent recorded it (RFC 3339, the agent's clock); absent when its history does not say |
| `note` | why `prompts` is empty, when it is |

`limit` defaults to 5 and is clamped to 50.

**It is read from the agent's own history, not recorded from keystrokes.** The
ledger cannot see a prompt — it is typed into the agent's TUI, not run by a
shell — and keystrokes are the wrong source anyway: they hold every edit, every
↑-recall and every line abandoned with Esc, and nothing for a prompt that
arrived by paste or by `pane.send_input`. The history holds what the agent
actually received, whoever sent it, and is there the first time anyone asks.
It is the same history the pane's model is named from, found the same way (the
session id the agent reported or the host traced, then the newest history under
the pane's cwd): claude, copilot and agy today. Tool results, sub-agent turns,
harness-injected text and slash-command output are user turns in that history
too, and are left out.

agy (the Antigravity CLI) is read from `~/.gemini/antigravity-cli/history.jsonl`,
its log of submitted prompts across every conversation. The host traces an agy
pane to its conversation by the `presence/<id>.lock` the process holds open; a
pane it cannot trace reads the newest conversation in its cwd. agy creates a
conversation on its first prompt, so a freshly started agy shows the previous
conversation in that directory until then. agy's history names no model, so an
agy pane can list its prompts but shows no model.

An agent with no reader, a pane on another host (its history is on that
machine), and an agent that has not been sent anything yet all answer with an
empty `prompts` and a `note` — states, not failures, the same stance
`ledger.output` takes on a block that has scrolled away. Only an unknown pane
fails.

In the browser this is the **prompts ▾** control at the end of an agent pane's
header: it opens the list, a row's tooltip is the full prompt, and a click
copies it.

### Searching an agent's session

`pane.search_session` finds text in the conversation a pane's coding agent is
holding: what it was asked, what it answered, the tools it ran and what they
printed.

```bash
catctl search-session 3 flaky reaper
catctl pane.search_session --params '{"pane":3,"query":"Exit code 1","case":true,"limit":200}'
```

| Field | Meaning |
|-------|---------|
| `pane` / `agent` | the pane searched, and the agent holding it now |
| `matches[].kind` | `prompt` (something the agent was asked), `reply` (its own words), `tool` (a tool call: the command, the text written) or `output` (what a tool answered) |
| `matches[].tool` | the tool's name, on a `tool` match |
| `matches[].at` | when the agent recorded it (RFC 3339, the agent's clock) |
| `matches[].text` | the message, or for a long one the part around its first match, with `…` where it was cut |
| `matches[].count` | how many times the query occurs in the whole message |
| `total` | every message that matched, including those past `limit` |
| `note` | why nothing could be searched, when it could not |

Matches are newest first, one per message. `limit` defaults to 50 and is clamped
to 200. The query is plain text. Case is ignored unless `case` is set, and a
space in it matches any run of whitespace, line breaks included. A blank query is
refused.

**It exists because the terminal does not have the text.** Claude Code's
fullscreen renderer draws on the alternate screen, which keeps no scrollback, so
`capture` returns the one page on show. The conversation is in the agent's
history, found the way `pane.prompts` finds it. Only claude's can be searched
today; every other agent, and a pane on another host, answers with a `note`.
Sub-agents' turns, thinking, text the harness injected and the summary written at
a compaction are left out.

For a pane whose text **is** in its scrollback, `capture` returns all of it and
there is nothing for a search command to add.

### An agent's last reply

`pane.last_reply` is the last answer a pane's coding agent gave, whole, in the
markdown it wrote.

```bash
catctl reply 3                  # the text itself, to read or to pipe
catctl reply 3 > answer.md
catctl --json reply 3           # with the prompt and the time
```

| Field | Meaning |
|-------|---------|
| `pane` / `agent` | the pane asked about, and the agent holding it now |
| `text` | the reply, never shortened |
| `at` | when the agent recorded it (RFC 3339, the agent's clock) |
| `prompt` | what it answers, as `pane.prompts` spells it and capped like it; absent when not found |
| `note` | why `text` is empty, when it is |

`capture` is not a substitute. A full-screen agent has only the page on show to
capture, and even with scrollback the terminal holds a rendering: prose wrapped
at the pane's width, tables drawn in box characters, code fences gone.

**It is the last finished reply.** The remarks an agent makes between tool calls
are not one, so the answer is the text after a turn's last tool call, and a pane
asked mid-turn gives the answer before. `prompt` tells the two apart. An agent
stopped with Esc had its say, so what it had written counts.

It is read from the agent's history, found the way `pane.prompts` finds it. Only
claude's replies can be read today; every other agent, a pane on another host, and
an agent that has not answered yet are answered with a `note`. Only an unknown
pane fails. `catctl reply` prints a note on stderr and exits 1.

### Opening a file in the editor

`pane.open_file` is the inverse of `ced --remote`: cats asks the session's editor
to open a path.

```bash
catctl open internal/app/commands.go 412
catctl pane.open_file --params '{"path":"~/projs/go/cats/main.go","line":9,"pane":3}'
```

**cats does not run an editor.** It works out which pane should hear the request
and emits a `pane_open_file` event on the control stream that pane's editor is
already subscribed to. Three things follow, and each is a thing cats does not
have to do: it never learns an editor's CLI (`ced --remote`'s discovery — probe
every socket, pick the instance whose root contains the file, longest root wins
— is ced's, and runs on ced's machine); an editor on **another host** works by
construction, because its subscription arrives through the control relay; and
any editor works, since the whole contract is one event name plus the agent
label that pane reports.

| Param | Meaning |
|-------|---------|
| `path` | required, and passed **verbatim** — it names a file on the editor's machine, where `~` is that user's home |
| `line` / `column` | 1-based; omit for "wherever the file opens" |
| `pane` | the **anchor** — where the request came from. Decides the host, the tab and workspace searched first, and where a spawned editor is split. Defaults to the focused pane |
| `editor` | an explicit editor pane, skipping resolution |
| `host` | overrides the anchor's machine |
| `spawn` | allow starting an editor when none is running; defaults to [`editor.spawn`](../reference/configuration.md#editor) |

**Nearest wins.** The editor in the anchor's own tab, then its workspace, then
anywhere in the session — the order a person means by "the editor". Ties inside
a rung go to the lowest pane id rather than to focus recency, so clicking two
paths in a row opens both in the same editor.

**The editor must be on the file's machine.** A path is only half an identity:
the same string on two hosts is two different files, so an editor elsewhere is
not offered, and an explicit one is refused by name.

**A spawned editor gets the path in its argv**, not as an event — an editor that
has not started cannot be subscribed to one, and an event sent into that gap is
simply lost. When the request carries a line, the argv comes from
[`editor.command_at_line`](../reference/configuration.md#editor) instead
(`["ced", "{path}:{line}:{col}"]` by default), so a cold open lands on the line
too; with no template, or one for a different program than `editor.command`, the
line is dropped and the file opens at the top. `spawned` in the result says
which of the two happened. Starting an editor is starting a process, so it
answers to the [workspace lock](../reference/cli.md#verbs) like `tab.create`.

In the browser this is what a **`file://` OSC 8 hyperlink** does when clicked: a
compiler or linter emitting one names a file on the *pane's* machine, and
rendering it as text in a browser tab is not what anybody clicking a stack trace
wanted. Every other scheme still opens in a new tab.

**⌘-click on a plain-text path** (Ctrl-click off a Mac) does the same for the
paths programs print without OSC 8 — `tuple/tuple.go:441-445`,
`./cmd/x.go:12:5:`, `/srv/app/main.py`, `src/app.ts(12,5)`, `docs/a.md#L30`, a
Python traceback's `File "x.py", line 12`. The browser scans the pane's text the
way it does for plain URLs, then asks the pane's own machine with
[`file.stat`](#file-transfer), anchored at that pane, which resolves a relative path
against the pane's **live cwd** and returns it absolute. Only a real file is
underlined while ⌘ is held, and the click sends `pane.open_file` with the
absolute path and the line and column, then focuses the editor that answered
(`pane.focus`, which follows it into another tab or workspace). A path that is
not a file there is a toast naming the pane's answer.

In a pane whose program captures the mouse (ced, vim, htop), ⌘-click is also
that program's gesture, so cats takes it only for a path already confirmed as a
file; anything else reaches the program as before.

### Notifications

`ui.notify` raises the same notification an agent state change raises — the
browser toast, the `pane_notify` event, and the phone bridge, by one path — from
anything holding this socket. A plugin, an agent hook, a runbook, `catctl` in a
script, or an editor in a pane on another machine:

```bash
catctl notify deploy finished
catctl ui.notify --params '{
  "title": "claude needs attention",
  "kind":  "attention",
  "pane":  3,
  "actions": [
    {"id": "yes", "label": "Yes",  "send": "1", "submit": true},
    {"id": "no",  "label": "No",   "send": "2", "submit": true}
  ]
}'
```

`kind` is `attention`, `finished` or `info` (the default). `info` is deliberately
**not** in the default `push.kinds`, so a plugin narrating its own progress
cannot start vibrating a phone merely by existing; an operator who wants that
adds one word to the config.

`pane` attributes the notification: it is the deep link a tap follows, the
client-side "is it already on screen" suppression, and the default target of an
action's `send`. Omit it for a session-level notification — right for "the
nightly build finished", wrong for anything a button could answer.

**An action is a declared effect, not a callback.** `send` is injected into the
pane exactly as `pane.send_input` would inject it (`submit` appends Enter). That
is not a convenience: the caller this exists for is a hook script that reported
its agent blocked and exited milliseconds before anyone saw the notification, so
an action meaning "call me back" would be dead on arrival in the case the
feature is for. An action with no `send` is announcement-only and reaches live
subscribers as `ui_action` to act on themselves.

`ui.notify` returns the `id` its actions are answered by (empty when it declared
none). `ui.action {id, action}` takes one:

```bash
catctl ui.action --params '{"id":"K2fD…","action":"yes"}'
```

**A notification is answered once.** The registry drops it on the first action
taken, so a browser toast and a lock screen showing the same buttons cannot both
land an answer, and a second attempt is refused by name. An action whose `send`
fails — the pane exited between the notification and the tap — is still spent,
so a phone retrying over a flaky link cannot land a "yes" twice because the first
attempt reported an error. Buttons expire after 30 minutes: by then the agent has
usually timed out and the shell has scrolled, and an answer would land somewhere
it was never meant for.

When [`push.actions`](../reference/configuration.md#answering-from-the-notification)
is on, an `attention` notification that declared no actions of its own gets them
derived: catway reads the blocked pane's screen, parses the agent's menu out of
it, and the phone's buttons answer the prompt. Those derived buttons are
phone-only — a browser is one click from the pane — and a notification that
declared its own actions is never second-guessed that way.

This confers no privilege a caller does not already have: anything holding this
socket can `pane.send_input` directly, and gating the honest route would only
make it look more privileged than the dishonest one — the same argument written
down for `clipboard.read`.

`path.list` is what a front-end completes a directory against — the start-path
picker in the new-workspace dialog is its only caller today:

```bash
catctl path.list --params '{"dir":"~/projs/","recents":true}'
```

`dir` is a path *as typed*: `~`, `$VAR` and relative forms all resolve (a
relative one against the addressed — or focused — pane's live cwd, reported back
as `cwd`), and a path that does not resolve answers `exists:false` with an
`error` string rather than failing the command, because that is the normal state
of a path someone is half-way through typing. The answer is one directory's
whole listing (`dirs`, sorted, hidden names included, `truncated` when a very
large directory was cut off) plus, when `recents` is set, the directories the
user works in most: [cdx](https://github.com/rohanthewiz/cdx)'s frecency memory
first, then this session's own live pane cwds, so the list is useful with or
without cdx installed.

Nothing is filtered or ranked against a query server-side, on purpose. The
caller fuzzy-matches the listing locally, which keeps completion *inside* a
directory instant for a browser that may be a long way from the server and costs
one round trip per directory walked into. The directory read runs off the
orchestrator loop, like the git and plugin work above.

`host` names the machine to list on, overriding the anchor pane's. It exists
because the new-workspace dialog picks a host *before* anything exists there:
with only a pane to go by, a path typed for `devbox` would be completed against
the local disk and every suggestion would name a directory that does not exist
where the workspace is about to be created.

**The listing is always produced by the machine that owns the paths.** For a
remote host it is taken by that cathost, over the seam — `~` is that user's
home, `.` is a directory only that kernel can resolve, and whether something is
a directory at all is not a question this side can answer about a disk it cannot
see. `cwd` is the anchor the request was made against, and it is dropped when
the anchor pane is on a different machine from the one being listed: a relative
path resolved against a directory from another filesystem is worse than no
anchor, and with none the answering machine starts at its own home.

A host whose cathost predates the `list_dir` capability answers with an `error`
naming the host rather than with this machine's directories. `host.list`'s
`lists_dirs` is how a client knows in advance, and is what the browser gates its
picker on.

### Runbooks

A runbook is a YAML file in `~/.config/cats/runbooks` (`$XDG_CONFIG_HOME/cats/runbooks`)
whose steps are §7 commands, run in order against the live session.

```bash
catctl runbooks                                  # name, description, step count, declared vars
catctl runbook morning
catctl runbook deploy branch=main
catctl runbook.run --params '{"name":"deploy","vars":{"branch":"main"}}'
```

```yaml
description: the three panes I always start with
vars:
  repo: ~/src/api
steps:
  - run: workspace.create
    params: {name: api, path: "{{ vars.repo }}"}
    id: ws
  - run: pane.send_input
    params: {pane: "{{ ws.pane }}", text: "make dev\n"}
  - run: pane.wait_for_output
    params: {pane: "{{ ws.pane }}", pattern: "listening on", timeout_ms: 60000}
    id: up
    expect: "{{ up.matched }}"
  - run: ui.notify
    params: {title: "morning runbook done"}
```

**A step is a command, not a script line.** There is no runbook verb for
sleeping, branching or shelling out, and there is no runbook-only implementation
of anything: `runbook.run` re-enters the very same dispatcher a browser `cmd` and
a `catctl` request go through, once per step. So "what can a runbook do?" is
answerable without reading its source — exactly what its caller could already do,
in one round trip instead of five. Waiting for a shell to finish is
`pane.wait_for_output`; telling somebody it finished is `ui.notify`. Automation
that genuinely needs control flow is a program, and a program can hold this
socket itself.

The one command a step may not be is `runbook.run`. Everything else is bounded by
what the table offers; a runbook running a runbook is not bounded at all, and the
recursion would surface as a wedged loop rather than as a mistake in a file.

**From the browser**, the same two commands are the sidebar's **RUNBOOKS**
section, below AGENTS and PLUGINS. One row per file: `▸` and the name, `⚡` for a runbook
with an `on:` clause, and the step count. A click runs it — through a dialog
first, because unlike every other clickable row in that column this one splits
panes and types into shells with no undo. The dialog asks for the declared vars
where there are any, and either way it **lists the steps**: `runbook.list`
carries an `outline`, one short line per step (`pane.send_input pane=1
text="make all\n"`), so the gate answers "what will this do?" rather than only
"how many things will it do?". The lines are rendered and truncated server-side
— a `file.put` step's params are a whole file, and a listing that re-reads after
every run must not be able to carry one — and capped in number, with the dialog
naming how many it is not showing. Values keep their `{{ ... }}` references
unresolved, which is the point in the vars dialog: you can see where what you
are about to type ends up. Right-click
adds *preview steps* — the same outline in a dialog with nothing to agree to,
for reading a runbook you are not about to run — plus *open in
editor* (`pane.open_file`, on the local host — the runbooks are on catway's own
disk, not the focused pane's), *copy path*, and the `catctl` spelling. A listing
without an `outline` (an older server) offers no preview entry rather than an
empty one. The row's tooltip names that entry wherever it exists — *right-click
to preview the steps*.

While that runbook is **running**, the click changes verb for the same reason
the palette entry does: the concurrency slot is per name, so a second start
comes back *already in flight* and the browser refuses it before sending, which
leaves a click whose entire outcome is a toast. A running row's click opens the
**preview** instead, and its tooltip says so — *click to preview the steps ·
right-click for more*, under the position and the origin. The right-click menu
drops its *run…* entry for the same duration and leads with *preview steps*, so
the two agree; the editor, the path and the `catctl` spelling stay. A running
row whose listing carries no `outline` has no preview to route to; its click
falls back to the refusal, which at least names who started the run, and its
tooltip promises nothing but the menu. (A row cannot drop out of the sidebar the
way the palette entry drops out of the list — the row is what is reporting the
run.)

The **command palette** reads the same outline. Its `run runbook: …` entries are
one line each, so they spend it on the first step and the total — `built:
pane.split direction="right" pane=1` beside `3 steps` — with the whole outline on
hover; Enter reaches the gate, which lists it properly. The first step rather
than the description, because that is the field that tells `deploy` from
`deploy-staging` once the names have stopped doing it, and it is searchable for
the same reason it is shown: the palette matches on what a row renders, so a
query that finds a runbook by something it *does* has the reason on screen. An
entry from a server that sends no `outline` is exactly the entry it was before —
the name alone, no step line, no count.

While a runbook is **running**, its entry changes verb. The concurrency slot is
per name, so a second start would come back *already in flight* and the browser
refuses it before sending — which from a palette means an Enter that answers
with a toast. The entry becomes `preview runbook: …` instead, pointed at the
same notice the right-click menu offers, with the position where the total
usually sits (`running 2/5`, off the run's own numbers, so a file edited mid-run
cannot produce `4/3`). The step line stays step *one*: `outline` came from the
last listing and `step` indexes the file the run started from, so on an edited
file the two disagree, and a wrong step shown as fact is worse than a right one
that is merely not the current one. A running runbook whose listing carries no
`outline` has no verb left at all and drops out of the palette for the duration,
as *start recording* does while the recorder is busy; the sidebar row still
shows the run.

The **preview** says more than the gates do, because it is the one runbook
dialog that exists to be read rather than agreed to. `runbook.list` carries
`expect_steps` and `continue_on_error_steps` — the 1-based positions of the
steps declaring an `expect:` check and of those allowed to fail — and the
preview prints them as notes under the numbered list: *expect: steps 2, 4 —
each fails unless its check holds once it has run*, *continue_on_error: step 3
— a failure there does not stop the run*. Those two fields change what a run
MEANS while changing what no step DOES, and a runbook whose step 3 may fail
otherwise looks exactly like one where a failure aborts everything after it.

Positions rather than more text in the lines. An outline line is already
clipped to fit and has room for what a step does or for how it is judged, not
both — and the surfaces that carry one line per step (the palette entry, the
row's hover) have the least room of all. The positions are also **uncapped**
where the outline is capped at 24 lines: a document is bounded at 200 steps, so
the cost is two short arrays, and they may name a step the outline never
printed, which is right — the step is in the file whether or not the list got
that far. Under-reporting an `expect:` would be a wrong claim about the run;
not printing a line is only a shorter list, and the dialog already says how
many it left out. A listing from a server that sends neither field previews
exactly as it did before they existed. The notes lead with the YAML key rather
than a paraphrase, so a reader who wants the check itself knows the word to
look for once the file is open.

Files that failed to parse list too, in red, carrying the load error and opening
in the editor rather than offering a run. The `⚡` goes amber when
`trigger_status` says the triggers are not armed, which is the one place that
state is visible at all.

The **files** are a query, not a broadcast: a runbook is a file, an editor can
rewrite one without the session knowing, and `runbook.list` re-scans the
directory per call. So the listing is re-read on connect, when a recording ends
(the one moment the UI itself writes a runbook), when any run finishes, and on
the heading's `⟳` for everything else.

The **runs** are pushed. A run is session state, not a file: there is one
accounting of runs in flight, every start goes through it and every finish
releases it, so the server broadcasts the whole set on both edges
(`runbook_runs`, and once in the connect burst). A row therefore marks itself
for a run started in another window, by `catctl runbook deploy`, by a plugin, or
by an `on:` clause firing with nobody watching — which is the case a query could
never have caught, since nothing on disk changes while a runbook runs. The
tooltip names the origin, and a trigger's own event name with it.

Each run carries its **position** — the step being executed, out of the
document's length — which the row shows where the step count normally sits
(`3/7`) and as a hairline under it. That is the distinction a blinking mark
cannot draw: a step may legitimately sit on a build for minutes, and "running"
looks identical to "running and getting somewhere" until something advances.

Whole set rather than start/stop deltas, so a reconnecting window converges
instead of keeping a mark lit for a run that ended while it was away. A browser
message rather than a control-API event, for the reason `broadcastRecord`
documents one phase earlier: events feed `fireRunbookTriggers`, so an event per
run start would hand a runbook an event that starting a runbook produces.
Automation that wants the outcome already has `runbook_finished`, once per run,
at the end.

It carries progress but is not a per-step **message**. A run of inline commands
executes every step inside a single turn of the orchestrator loop, so a
broadcast per step would be a burst describing positions that existed for
microseconds and were never drawn. Progress is marked dirty and flushed once per
loop turn, beside the client census and for the same reason; the two edges send
immediately, because those are transitions and a window that learned them a turn
late would flash a mark on and off for a run that had already ended.

#### References

A step with an `id` binds its **result** under that name for later steps.
References use the wire field names — `{{ ws.pane }}` is the field `catctl commands`
documents, not the Go one, because no runbook author has a reason to know the Go
one. A path may index a list: `{{ list.panes.0.pane }}`.

Substitution has two modes, and the distinction is what makes references usable:

| Written | Sends |
|---------|-------|
| `pane: "{{ ws.pane }}"` | the **number** `3` — the value with its type intact |
| `text: "cd {{ vars.repo }} && make"` | the string, with the value interpolated |

A value that is *exactly* one reference keeps its type, because `pane` is a
`uint32` on the wire and the string `"3"` there is a decode error. A reference
embedded in longer text is stringified, because the surrounding characters prove
the author wanted text.

`vars` are declared with their defaults in the document and overridden per run.
Declaring them is what makes `{{ vars.branch }}` checkable; passing one the
runbook never declared is **refused**, not ignored, because a silently dropped
var makes the run succeed at doing the wrong thing.

#### `expect` — succeeded is not the same as happened

`pane.wait_for_output` reports a **timeout** as a successful call returning
`matched: false`. That is right for a client, which asked a question and got an
answer. It is wrong for a sequence: "wait for the build, then deploy" has to
stop when the build never finished, and without help the run would sail into the
deploy having noticed nothing.

`expect:` is a reference that must resolve to a **truthy** value after the step
has run:

```yaml
  - run: pane.wait_for_output
    params: {pane: 3, pattern: "BUILD OK", timeout_ms: 300000}
    id: build
    expect: "{{ build.matched }}"
```

It needs an `id:` on its own step, since what it asserts on is usually that
step's own result. Falsy means `false`, `0`, `""`, an empty list or object, or
`null`; a field that does not **exist** is an error rather than a falsy value,
because asserting on a field that is not there is a mistake in the runbook.

The alternative was teaching the engine about `wait_for_output`'s result shape.
That is worse: the engine would then know one command specially, and the next
result field meaning "did not happen" — `ledger.output`'s `found` — would need
the same edit. One step-level assertion covers the class.

#### Everything checkable is checked at load

A runbook is a sequence of side effects on a live desktop — panes get split,
input gets typed — and there is no undo. A mistake found at step 4 has already
let steps 1–3 change the session. So `runbook.run` validates the whole document
before dispatching anything, and refuses on:

- a `run:` that is not a command in the table
- a command whose params are required, with none given
- **a param key the command's params struct has no field for**
- an `id` on a command that returns no data, a duplicate `id`, or the reserved
  name `vars`
- a reference to a step that has not run yet, or to an undeclared var
- an unclosed `{{`

The param-key check matters more than it looks. `encoding/json` **ignores** a key
it has no field for, so `timeout_secs` where the struct says `timeout_ms` is not
an error anywhere in the system — the command runs with the field at its zero
value and reports success. In a client that is a bug you see in the output. In a
runbook it is a step that appears to work and quietly did something else, three
steps before the one that matters:

```
step 1: pane.wait_for_output has no param "timeout_secs";
        it takes lines, pane, pattern, regex, timeout_ms
```

`runbook.list` reports files that **failed** to parse alongside the ones that
loaded, each with its error. A runbook simply missing from the list looks exactly
like one that was never written, and the two need different fixes.

#### Results

```json
{"name":"morning","steps":[
  {"index":1,"id":"ws","run":"workspace.create"},
  {"index":2,"run":"pane.send_input","error":"no pane 7"},
  {"index":3,"run":"ui.notify","skipped":true}],
 "failed":true}
```

`catctl runbook` **exits 1** when `failed` is set. A runbook that ran but whose
steps failed is a successful command with an unsuccessful result, and
`catctl runbook deploy && ./ship.sh` has to stop.

A failed step stops the run, and every step after it is reported `skipped`.
"Did not run" and "ran fine" are the two things that must not look alike to
whoever is working out what state the session was left in. `continue_on_error:
true` on a step tolerates its failure — the failure is still recorded.

Step results deliberately carry **no data**. A `capture` mid-runbook would put a
screenful of text in the reply for every client that sees it, and the value is
already where it is useful: bound under the step's id for the steps that follow.
A runbook whose product is data ends by putting it somewhere.

The directory is re-scanned on **every** call, so editing a file and immediately
running it runs the new steps. Caching would make "edit, run" execute the
previous version — a staleness bug whose symptom is a correct-looking run of the
wrong thing.

`runbook.run` is the second method after `pane.wait_for_output` that is *meant*
to be slow, so the server sizes its per-request backstop off the run's own limit
(`app.MaxRunbookRuntime`, 5 minutes) rather than off one command's. A backstop
below that would answer "command timed out" while the run carried on changing the
session.

#### Triggers (`on:`)

A runbook may declare the events that run it, and then nobody has to ask:

```yaml
name: tidy-up
on:
  - event: pane_exited
    where: {exit_code: 0}
  - event: pane_agent
    where: {state: blocked, agent: claude}
    min_interval: 30s
steps:
  - run: ui.notify
    params:
      title: "pane {{ event.pane }} is done"
      pane: "{{ event.pane }}"
```

`on:` accepts an event name, a clause, or a list of either — `on: pane_exited`
and the block above are the same kind of thing. A trigger is a **control-API
event and nothing else**, the same way a step is a command and nothing else: if
a runbook can react to it, a client subscribed to `events.subscribe` could
already have reacted to it. That keeps "what can start a runbook?" answerable
from the [event table](#event-names) rather than from the engine.

* **`where:`** filters on the event's payload by exact match; every entry must
  hold. A value written as a list is any-of, so `state: [blocked, idle]` is one
  clause. Keys are checked against the event's payload **at load** — `exit_cod:
  0` is a refusal, not a filter that silently never matches, which is the same
  failure a misspelled param would be one layer out. Fields dropped by
  `omitempty` are filled in with their zero values first, so `exit_code: 0` — the
  ordinary successful exit — matches rather than being the one value that never
  could.
* **`min_interval:`** is a throttle, not a safety device. `pane_cwd` fires on
  every `cd`, and a runbook reacting to "I moved to a new repo" wants the settled
  answer rather than one run per path component.
* **`{{ event.… }}`** is the firing event's payload, under the reserved root
  `event` (a step id may not be called that, exactly as with `vars`). Field names
  are checked at load against the union of the declared events' payloads. Running
  a triggered runbook by hand binds `event` to an **empty object**, so
  `{{ event.pane }}` then fails at the step that used it — true, and it stops the
  run, rather than resolving to something invented.

There is no `{{ }}` for *which* event fired. A runbook has no branching, so
"react differently depending on the event" is two runbooks, which is also how it
reads.

##### What stops a runaway

A runbook triggered by `pane_exited` can spawn panes that exit, and two runbooks
can trigger each other. Four rules, in the order they apply:

1. **One run per runbook**, whatever started it. A trigger firing while that
   runbook is running is **dropped, never queued** — a queue would be a backlog
   of stale side effects, since the event that queued a run described a session
   the run in front of it is still changing. A manual `runbook.run` is refused
   with the same rule, and says so.
2. **A global cap** of four runs in flight, counting manual ones. It bounds one
   event that matches many runbooks.
3. **A rate limit** of 10 trigger-started runs per minute per runbook. Tripping
   it **suspends** that runbook's triggers for 5 minutes. This is the rule that
   actually terminates a mutual-trigger loop: neither of the first two can,
   because A and B taking turns are never running at the same time. The
   suspension expires by itself, and never blocks a manual run — the one thing it
   must not do is stop somebody debugging the runbook that got suspended.
4. **Reserve, then start.** A run's steps never execute inside the `emitEvent`
   that started them; the orchestrator loop starts them on its next turn.

`runbook.list` reports `triggers` (the event names) and `trigger_status`, which
is why the triggers would not fire right now — suspended, a run in flight, the
feature switched off — and empty when they are armed. Every one of those causes
otherwise lives in daemon state nobody can see, and they all produce the same
symptom: nothing happens.

Set `runbooks.triggers: false` in the config to stop every `on:` clause at once.
It is file-only and deliberately not reachable from `config.set`, since a runbook
could then turn its own triggers back on.

##### Every run ends with an event

```json
{"pane":0,"name":"tidy-up","source":"trigger","trigger":"pane_exited",
 "steps":3,"failed":true,"failed_step":2,"error":"no pane 7"}
```

`runbook_finished` exists for the runs nobody is waiting on: a triggered run has
no caller to hand a result to, so without it a runbook that failed halfway would
leave no trace outside the log. Manual runs emit it too — a client watching the
stream should not have to know which runs it will be told about — with `source`
`"control"` and no `trigger`. It carries a summary rather than the per-step list,
because it answers "did the thing I set up actually work", not "what happened";
whoever asked for the run already has the second answer.

#### Recording one

`runbook.record` writes the file the other two read: do the thing once by hand,
then ask for it back as YAML.

```bash
catctl record start
# … split a pane, type the command, wait for it, notify …
catctl record status                 # what has been captured so far
catctl record stop deploy            # writes ~/.config/cats/runbooks/deploy.yaml
catctl record stop deploy overwrite  # …replacing one that is already there
catctl record cancel                 # throw it away
```

**From the browser**, the same four verbs are the toolbar's **● rec** item, left
of the gear. Idle it is a hollow mark; armed it fills, pulses, and carries the
captured-step count, so a recording somebody walked away from is visible rather
than merely running. Clicking it while armed offers *stop and save…* (which asks
for the name, and offers to replace on a collision) and *cancel recording…*. Its
state is a broadcast, so arming from `catctl` lights the indicator in every open
window and vice versa.

**Armed, not always on.** Nothing is captured until somebody asks, and the
recording lives in memory until it is given a name. The alternative — a durable
journal every command lands in, sliced by time afterwards — is strictly more
powerful and strictly worse to own: a permanent record of every parameter of
every command, including every chat message and every keystroke, kept by
default, on a machine somebody else may administer. `status` exists so an empty
recording is visible before it is stopped.

**What is captured** is declared per command (`CommandSpec.Recorded`), not
inferred, and the rule is "would replaying this do again what was done":

* Queries are out — a macro containing `pane.list` is noise, because the caller
  that ran it was looking at something rather than doing something.
  `pane.wait_for_output` is the exception that proves the rule: no effect at all,
  and recorded, because a replay without it races the shell it waited for.
* Answers to a live prompt are out — `ui.action`, `chat.permission`,
  `ledger.jump` each name something that existed for one moment.
* `runbook.run` is out because its **steps** are recorded as they run. Recording
  a runbook produces a runbook that does the same thing, rather than one that
  does everything twice.

The hook is in the dispatcher and nowhere else, so what is recorded is the
vocabulary rather than one client's use of it: a browser click, a `catctl` call,
a plugin, a relayed command from another host and a runbook's own step are all
the same event to it. A command that **failed** is dropped — it did not happen.

**Pane and workspace ids do not survive.** A recorded `pane.send_input
{pane: 7}` replayed tomorrow types into whatever pane 7 is then, so every handle
is rewritten:

* a pane or workspace made **inside** the recording becomes a reference to the
  step that made it (`{{ s1.pane }}`), exactly as a hand-written runbook would
  spell it;
* the pane and workspace the recording **started in** become the pane and
  workspace the runbook is *run* from, through a `pane.get` / `session.get` step
  the emitter prepends. This is what makes the common recording — do the thing in
  the pane I am already in — work at all;
* anything else is **refused**, naming the step and the fix. A runbook that loads
  and then acts on a stranger's pane is the failure mode the load checks exist to
  prevent, and no comment in a file prevents it.

Consecutive `pane.send_input` calls to one pane are merged into one step, up to
and including the keypress that submitted — a browser sends one command per key,
and a step per character is faithful and unreadable.

**Redaction is per field, not per command.** A field marked secret in the
vocabulary (today: `host.attach`'s `token`) never reaches the file; the emitted
runbook declares a var for it and asks for the value when it runs. Deliberately
narrow: `pane.send_input`'s text is the most private field in the vocabulary and
is recorded, because it is also the one a macro exists to replay — the
protection for it is that recording is armed at all.

A `stop` that is refused — a name already taken, a handle that cannot be
rewritten, nothing captured — leaves the recording **running**, so a typo does
not cost the whole session's work.

## Raw vs ergonomic

`catctl` has two layers. The ergonomic verbs build params from positional args and
reuse the `app.*Params` structs, so the shape can never drift from the server's:

```bash
catctl split h 2
```

The raw form reaches any method directly, including options the verbs deliberately
omit:

```bash
catctl pane.split --params '{"direction":"h","pane":2}'
catctl read    --params '{"pane":1,"anchor":[0,0],"cursor":[0,5],"rect":true}'
catctl capture --params '{"pane":1,"scope":1,"lines":100,"ansi":true}'
```

Exit status: `0` on success, `1` if the command failed, `2` on a usage or
transport error.

## Security note

The control socket is **owner-only and local**. It has no authentication of its
own and is never exposed over the network — including in
[Mode 2](../architecture/mac-client-linux-server.md), where it stays on the Linux
host. Anything that can open the socket can run any command, so treat it exactly
as you treat write access to your home directory.

"Local" has one deliberate exception, and it is opt-in per host. A cathost can
relay this API to panes running on **its** machine, so in-pane tooling there
works as it does here — see
[`control_relay`](../reference/configuration.md#control_relay-letting-a-host-drive-the-session).
It is off by default because it hands that machine the whole session: every
command, on every host, including the ones it cannot otherwise see. The relay is
still an owner-only unix socket, just an owner-only unix socket on somebody
else's box.

That is also the boundary `pair` is drawn against. "Anything that can open the
socket can run any command" is already true, and pairing does not widen it — but
a command that *returned the password* would, because a command's blast radius
ends when the process does, while a leaked password's does not. Hence a grant
that expires in five minutes and works once.

`clipboard.read` is drawn against the same boundary from the other side: it does
not widen it either — the socket already grants `pane.send_input` plus `capture`,
which is `pbpaste` by a longer road — so it needs no flag of its own. What it
must never become is a §7 command, because that table is reachable from the
network-facing browser front end, where none of the above is true.
