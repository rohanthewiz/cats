# Mode 2 — Mac client / Linux server

**`Cats Client.app`** — a thin native front end on a Mac, talking to a `catway`
that runs on a Linux host (a home mini-PC, a workstation, a VM). The Mac never
touches a PTY.

```bash
make macapp-client        # on the Mac — no Zig/ghostty toolchain needed
open "dist/Cats Client.app"
```

```bash
# on the Linux host
make vt && make binaries
cathost -socket /run/user/$UID/cats-cathost.sock -persistent &
CATS_PASSWORD=... catway --addr :8421 --tls --socket /run/user/$UID/cats-cathost.sock
```

## Topology

The network boundary sits on the **browser protocol**, not the orchestration
seam. `catway` and `cathost` stay together on the Linux host, sharing a local
unix socket.

```mermaid
flowchart LR
  subgraph macside["Mac (work / laptop)"]
    APP["catapp<br/>mode = remote"]
    WK["WKWebView"]
    CFG["~/.config/cats/config.json<br/>app section"]
    PB["pbcopy / pbpaste"]
  end

  NET(("LAN / VPN /<br/>Tailscale / relay"))

  subgraph linux["Linux host"]
    GW["catway<br/>:8421 · TLS · password auth"]
    TH["cathost -persistent"]
    SH["shells and agents"]
    ST["~/.local/state/cats<br/>session.json · history.json"]
  end

  APP --> WK
  APP <--> CFG
  WK <-->|"HTTPS + WSS"| NET
  NET <--> GW
  GW <-->|"unix socket"| TH
  TH <-->|"pty"| SH
  GW <--> ST
  WK <--> PB
```

## What the bundle contains

`scripts/build-macapp.sh client` assembles only the launcher:

```
dist/Cats Client.app/Contents/
  Info.plist            bundle id dev.cats.client
  MacOS/catapp          -ldflags "-X main.defaultMode=remote"
  Resources/AppIcon.icns
```

No backend binaries. That is the point: the common "front end at work" build
needs no Zig, no libghostty, no CGO terminal path — just plain `go build` with
cgo for WebKit.

## First-run connect flow

```mermaid
sequenceDiagram
  participant U as user
  participant APP as catapp (remote)
  participant WK as WKWebView
  participant GW as catway (Linux)

  U->>APP: open Cats Client.app
  APP->>APP: loadAppConfig() -> mode "remote", Remote.URL ""
  APP->>WK: open a window on the connect page (catsApp message handler)
  U->>WK: enter https://host:8421
  WK->>APP: catsConnect(url, label)
  APP->>APP: saveAppConfig -> config.json "app" section (0600 if new)
  APP->>WK: retitle "cats — host", navigate every window
  WK->>GW: GET /
  GW-->>WK: 302 /login
  U->>GW: POST /login with the shared password
  GW-->>WK: Set-Cookie hsess (HttpOnly, Secure, SameSite=Strict), 303 /
  WK->>GW: GET / then WebSocket /ws
  GW-->>WK: welcome, layout, pane frames
```

On every later launch the `app` section already holds the URL, so the saved windows
open straight on it — behind the same startup window Mode 1 uses
(`cmd/catapp/bootlog.go`, and the [Mode 1 startup
sequence](standalone-mac.md#startup-sequence)). There are no daemons to wait for
here, but there is the half of startup that fails most often: reaching another
machine. The steps are the page load and the session the page brings back, so a
host that is asleep, off the VPN or behind an expired cookie shows up as one of
them not finishing rather than as a window that never appears. A login page
never reports a session, so the window closes 3 s after it loads and leaves the
form in front. Reaching the connect picker at any point ends startup and takes
the window away — there is a form to fill in, and a progress log over it would
only be in the way. WKWebView persists the `hsess` cookie in a data store
shared by every window, so re-launch is one click — and one login serves all of
them — until the cookie's TTL expires, or until `catway` restarts, which
invalidates outstanding sessions because the cookie signing key is per-process.

## The server certificate

`catway --tls` serves a self-signed certificate, and WebKit refuses one by
default: no CA vouches for it. `Cats Client.app` **pins** it instead, as the
phone app does (see [certificate pinning](../subsystems/auth-and-tls.md#certificate-pinning)),
and checks every TLS connection a window makes against the pin: the page load
and the WebSocket after it.

```mermaid
flowchart TD
  C["a window connects to a saved catway"]
  P{"pinned?"}
  M{"certificate matches the pin?"}
  S{"trusted by macOS<br/>(CA + hostname)?"}
  OK["connect"]
  FIRST["certificate page<br/>shows its SHA-256<br/>Trust this certificate"]
  CHANGED["changed page<br/>pinned vs presented<br/>paste the new SHA-256"]
  C --> P
  P -->|"yes"| M
  M -->|"yes"| OK
  M -->|"no"| CHANGED
  P -->|"no"| S
  S -->|"yes"| OK
  S -->|"no"| FIRST
  FIRST -->|"trust"| OK
  CHANGED -->|"matching paste"| OK
```

There are three ways to end up connected:

* **Pin before connecting.** Run `catctl pair` on the server and paste its
  `Cert SHA-256` line into the connect form's **Certificate SHA-256** field
  (the colon form `openssl` prints works too). That catway never shows a
  certificate page. `catctl pair` also prints a one-time code, which the
  catway's login page accepts in place of the password.
* **Pin on first connect.** Leave the field empty. The window shows the
  certificate's SHA-256 where the catway would be. Compare it with
  `catctl pair` on the server, then choose **Trust this certificate**. This is
  trust on first use, like ssh's first-connect prompt, and it is only as good as
  that comparison.
* **Use a real certificate.** A catway serving one (your own `--tls-cert`, or
  `tailscale cert` for its tailnet name) passes macOS's own checks and needs no
  pin.

When a pinned catway presents a different certificate, the window refuses it
and shows both values. catway re-mints its own certificate within 30 days of
expiry and when a new `--tls-san` is added, and an interceptor presents a
different certificate too; the client cannot tell the two apart. So a click
does not re-pin. Paste the new `Cert SHA-256` from `catctl pair` into the page,
and the client pins it only if it is the certificate being presented.

A pin belongs to the address and port, so every saved URL for that listener
shares it. Clicking a saved catway keeps its pin, and a Settings save keeps it
too. To drop a pin, forget the catway (✕ on the connect page, or **forget** in
Settings) and connect again.

## Windows

The thin client opens **native windows**, the same shell as
[Mode 1](standalone-mac.md#windows): **Window → New Window** (⌘N), the sidebar
row's **open in new window**, ⌘W to close one, and ⌘+/⌘-/⌘0 on the front
window's page. Each window is a view on one workspace of the remote session, so
a window per project works across the network exactly as it does locally —
independent tab, focus, zoom and size per workspace, mirroring for two windows
on the same one.

The window layout (each window's workspace and frame) is restored from
the `app` section at launch, beside the presets. Closing a window closes nothing on the
Linux host; closing the *last* one quits the client, which the remote `catway`
sees as clients disconnecting and nothing more — the session and every pane in
it keep running.

### Host presets

The client remembers every catway it has connected to, not just the last one — a
laptop that follows its owner between a home server, a work VPN and a relay used
to mean editing the app's settings file to move between them.

Each one becomes a **preset** (the `app` section's `presets`), and they appear in two
places:

* a native **Connect** menu, one item per catway with ⌘1–⌘9 for the first nine,
  a checkmark on the one the windows are showing, and **Connect to Another…**
  (⌘K) at the bottom;
* the connect page itself, which is now reachable at any time rather than only
  on a first run — it lists the saved catways, takes a new URL and an optional
  name, and lets a row be forgotten.

Switching is a **navigation of the windows already open**, not a relaunch, so
the session cookie WKWebView holds for each host survives being away from it:
moving back to a catway you were signed into does not ask for the password
again. Every window moves together — a different catway is a different session,
and leaving one window behind would put two servers' workspaces on screen with
nothing to tell them apart.

Two rules worth stating:

* **Forgetting is not disconnecting.** Removing a row leaves the windows where
  they are. The current connection is a live session, and tidying a list is not
  a reason to end it.
* **The current URL is stored on its own**, not as an index into the list. The
  app must open on the last-used catway even if `presets` is empty or was
  hand-edited into nonsense.

The whole menu bar is rebuilt whenever the list or the current connection
changes. `NSMenu` has no cheaper way to keep a checkmark in step, and rebuilding
a handful of items costs nothing next to a marker that says you are somewhere you
are not.

The self-contained `Cats.app` gets **no** Connect menu at all rather than an
empty one: its catway is the one it started itself, so it has nothing to offer.

Note the launcher spawns **no daemons** in this mode. It still installs the
signal handler (so a clean quit behaves uniformly), the native menu, and the
clipboard bridge — the clipboard bridge matters *more* here, since the Mac
pasteboard is the only clipboard the user actually has.

### The `app` section

```json
"app": {
  "mode": "remote",
  "remote": { "url": "https://host.example:8421", "label": "home",
              "fingerprint": "9147b480872ec0aa…" },
  "presets": [
    { "url": "https://host.example:8421", "label": "home",
      "fingerprint": "9147b480872ec0aa…" },
    { "url": "https://box.lan:8421", "label": "work" }
  ]
}
```

The window layout sits beside these as `windows`, written by the windows
themselves (see [Restore](standalone-mac.md#windows)).

`remote` is where the window is pointing now; `presets` is everything the
Connect menu offers, in the order they were added. `fingerprint`, when present,
is the catway's [pinned certificate](#the-server-certificate): 64 hex digits,
the SHA-256 of the certificate's DER. Whatever the app opens on is
folded into `presets` on launch, so a client that connected once before presets
existed finds that catway in the menu rather than having to type it again.

It is the `app` section of the Mac's own `~/.config/cats/config.json`, or of
the file `CATS_CONFIG` names when that is a JSON file. That is one file for
every cats option, and in this mode it is the client's file, never the Linux
host's. A catway on the same Mac reads it too but never rewrites this section;
each process replaces only its own sections, under a lock. A new file is
created `0600`, since it names the hosts you connect to. A malformed section is
logged and ignored, falling back to the build-time `defaultMode`: the launcher
must always resolve to a usable mode and never fail to open.

Older builds kept these settings in
`~/Library/Application Support/cats/app.json`. The first launch that finds no
`app` section imports that file (`loadAppConfig`) and leaves it in place, and
it is not read after that.

## Building the Linux backend

CGO cross-compilation macOS → Linux is painful: it needs a Linux cross-toolchain
*and* libghostty built for the Linux target. Two sane options instead:

1. **Build on the Linux host**: `make vt && make binaries`. `make vt` there is a
   plain native Zig build — the macOS SDK `.tbd` patch in
   `scripts/build-libghostty-vt.sh` is macOS-only and skipped.
2. **Pull the release tarball**: a `v*` tag triggers `release.yml`, which
   attaches a per-platform Linux tarball.

On Linux, CGO links glibc dynamically, so build on the same distro family you
run on. CI already exercises the ghostty-tagged race tests on Linux.

## Running the backend as a service

Not shipped in the repo — this is the shape that works. Two units with an
ordering dependency, run as your own user so `~/.config` and `~/.local/state`
resolve normally:

```ini
# ~/.config/systemd/user/cathost.service
[Unit]
Description=cats terminal backend
[Service]
ExecStart=%h/bin/cathost -socket %t/cats-cathost.sock -persistent -idle-timeout 0
Restart=always
[Install]
WantedBy=default.target
```

```ini
# ~/.config/systemd/user/catway.service
[Unit]
Description=cats server
Requires=cathost.service
After=cathost.service
[Service]
Environment=CATS_PASSWORD=...
ExecStart=%h/bin/catway --addr :8421 --tls --socket %t/cats-cathost.sock
Restart=always
[Install]
WantedBy=default.target
```

```bash
systemctl --user enable --now cathost catway
loginctl enable-linger "$USER"     # so it survives logout
```

`-idle-timeout 0` disables `cathost`'s "exit if no client has been attached for
10 minutes" behaviour, which you want for a service that should be there
whenever you connect. Restarting `catway` alone is safe and cheap — it re-adopts
the surviving PTYs.

## Reaching the Linux host

Three ways, in increasing order of work:

```mermaid
flowchart LR
  MAC["Cats Client.app"]

  subgraph today["Works today, no code"]
    LAN["Direct LAN address<br/>https://192.168.1.20:8421"]
    VPN["Tailscale / WireGuard / VPN<br/>https://host.tailnet:8421"]
  end

  subgraph planned["Planned"]
    RELAY["Hosted relay<br/>catway dials out, relay brokers"]
  end

  MAC --> LAN
  MAC --> VPN
  MAC -.-> RELAY
```

### LAN or VPN — supported today

`catway --tls` plus a password is already remotely usable. The auto-generated
self-signed certificate deliberately includes the hostname *and every
non-loopback interface IP* in its SANs, precisely so a LAN or VPN address
validates against it. Browsers still show a first-connect trust warning because
there is no CA; supply your own PEMs with `--tls-cert` / `--tls-key` to avoid it.
`Cats Client.app` pins the certificate instead (see
[the server certificate](#the-server-certificate)). A pin skips the hostname
check, so it also works through a VPN address the certificate was never minted
for.

A VPN or Tailscale is the recommended answer: it solves NAT traversal, it
authenticates the transport, and `catway`'s own password remains a second layer.

### Relay — planned, not implemented

The design (see `ai_docs/mac-app-and-remote-relay-plan.md`) is a rendezvous
service so a home host behind NAT is reachable without port-forwarding:

```mermaid
sequenceDiagram
  participant FE as Cats Client.app
  participant R as relay (public VPS)
  participant GW as catway (behind NAT)

  GW->>R: dial WSS, authenticate with home_id + token
  GW->>R: hold a yamux session as the server end
  FE->>R: HTTPS to home-id.relay.example
  R->>GW: open a yamux stream for this connection
  GW->>GW: dial its own --addr listener
  R->>GW: splice bytes both directions
  Note over FE,GW: the catway's own password/cookie/WS auth<br/>applies unchanged over the byte tunnel
```

Two properties make it cheap: routing by **subdomain** (so
`Origin.Host == Host` and the same-origin WebSocket check passes untouched), and
splicing **raw bytes**, so the WebSocket upgrade rides through transparently and
no auth code changes.

The one piece already landed for it is the configurable WebSocket origin
allowlist — `server.allowed_origins` / `--allowed-origins` — which lets a
reverse proxy or relay serve the UI under a different host.

> **Warning — relay trust model**
>
> A relay terminates the browser's TLS, so it can see plaintext — including
> the password at login. That is the ngrok model and is acceptable for a
> **self-hosted** relay you control. App-layer end-to-end encryption is a
> possible later hardening, not part of the design's v1.

## Security posture

This is the one mode where a network boundary is unavoidable, so the defaults
tighten:

| Control | Setting |
|---------|---------|
| Auth | `--auth password` (the default). Never `none` on a routable address. |
| Secret source | `CATS_PASSWORD` or `--password` — deliberately *not* readable from `config.json`, so it never lands in a committed file |
| Transport | `--tls`, ideally with your own certificate; `Cats Client.app` pins a self-signed one |
| Cookie | `hsess`, HMAC-signed with a per-process key, `HttpOnly`, `Secure` under TLS, `SameSite=Strict`, TTL from `session_ttl` (default 24h) |
| WebSocket | strict same-origin, plus any `allowed_origins` entries |
| Control socket | unix, `0600`, owner-only — **not** exposed over the network |
| Hook socket | unix, local to the Linux host |

Note the asymmetry: `catctl` drives the *Linux* `catway` and must run on the
Linux host (or over SSH). The Mac client has no control socket of its own.

## Trade-offs

| Upside | Downside |
|--------|----------|
| Big-RAM Linux host does the work; the Mac stays cool | Requires a reachable route: LAN, VPN, or the planned relay |
| Sessions persist independently of the laptop — close the lid, reconnect later | Interactive latency is network latency |
| The thin bundle builds in seconds with no Zig toolchain | Two machines to keep in sync |
| Native window, menu, clipboard and zoom, same as Mode 1 | Password + TLS are now mandatory homework |
