# Auth and TLS

`internal/gwauth` and `internal/gwtls`. The model is deliberately minimal because
cats is **single-user**: one secret, no user table, no accounts.

## The request path

```mermaid
flowchart TD
  REQ["incoming request"]
  PUB{"path is /login or /favicon.ico?"}
  PASS["pass through"]
  WSP{"path is /ws?"}
  ORIG{"OriginOK?"}
  F403["403 forbidden: cross-origin websocket"]
  AUTH{"authenticated?<br/>Bearer token or valid hsess cookie"}
  ISWS{"path is /ws?"}
  F401["401 unauthorized"]
  RED["302 to /login"]
  NEXT["handler"]

  REQ --> PUB
  PUB -->|"yes"| PASS
  PUB -->|"no"| WSP
  WSP -->|"yes"| ORIG
  ORIG -->|"no"| F403
  ORIG -->|"yes"| AUTH
  WSP -->|"no"| AUTH
  AUTH -->|"yes"| NEXT
  AUTH -->|"no"| ISWS
  ISWS -->|"yes"| F401
  ISWS -->|"no"| RED
```

A browser navigation without credentials is **redirected**; an API or WebSocket
call gets a **401** so it fails fast instead of receiving an HTML login page it
cannot use.

With `--auth none` the guard is `nil` and **no middleware is installed at all**.

## The shared secret

Resolution order:

1. `--password <secret>`
2. `CATS_PASSWORD` environment variable
3. a freshly **generated** secret, logged for you to read

The secret is deliberately **not** readable from `config.json`, so it can never
land in a committed file. Comparison is constant-time (`subtle.ConstantTimeCompare`).

The generated fallback is fine for a quick local run and useless for a service —
if you are running `catway` under systemd or launchd, set the secret explicitly.

## Three credential forms

```mermaid
flowchart LR
  subgraph browsers["Browsers and the Mac app"]
    B["POST /login with the password"]
    C["Set-Cookie: hsess=exp.mac"]
    D["subsequent requests carry the cookie"]
  end

  subgraph headless["Headless clients"]
    H["Authorization: Bearer SECRET<br/>on every request"]
  end

  subgraph paired["Paired devices (a phone)"]
    P["catctl pair mints a code"]
    Q["POST /login with the code<br/>+ device=NAME, Accept: application/json"]
    R["Authorization: Bearer catsdev_…<br/>(a device grant)"]
  end

  B --> C --> D
  P --> Q --> R
```

### The `hsess` cookie

```
hsess = <expiryUnix> "." <hex(HMAC-SHA256(signKey, expiryUnix))>
```

* It carries **no identity** — only proof the server minted it and when it lapses.
  That is all a single-user system needs.
* The signing key is 32 random bytes generated **per process**. So restarting
  `catway` invalidates every outstanding session, and **no secret is ever written
  to disk**.
* Validation checks well-formedness, then the MAC in constant time, then the
  expiry. A bad signature and a correctly-signed-but-expired cookie are both
  rejected.

Cookie attributes: `Path=/`, `MaxAge` from `session_ttl` (default 24 h),
`HttpOnly`, `SameSite=Strict`, and `Secure` **when the server is serving TLS**.

### Bearer tokens

`Authorization: Bearer <secret>` — the secret directly, no cookie exchange. This
is how `catctl probe` and any script drive `/ws` headlessly.

A **session value** is also accepted in that header, which is what a paired
device presents: it has no cookie jar, and the session is the credential it
holds. This grants nothing new — the same value is already accepted from the
cookie, and `ValidSession` still bounds it by signature and expiry.

So is a **device grant** (`catsdev_…`, [below](#device-grants)), which is what a
current phone app holds instead of a session. It is accepted wherever a session
is, and only from this header, never from a cookie.

### Device pairing

`catctl pair` puts a **single-use, five-minute grant** on screen as a QR code so a
phone can join without anyone typing the password into it. The cats app scans it
itself (**Scan QR code** on its pair screen); the phone's camera works too, by
handing the `cats://` link to the app.

```
catctl pair ──socket──▶ IssuePairToken ──▶ token (5 min, single use)
                                            │
              QR / cats:// URI ──▶ phone ───┘
                                     │
                                     ▼
          POST /login password=<token> ──▶ RedeemPairToken ──▶ session
```

In the web UI, the sidebar's **n conns** link (top right of the masthead) opens
the connections dialog. It lists who is connected now, and a connected phone's
row carries its own **revoke…**. Below that is a **pairing** section, folded
each time the dialog opens, since a connected phone is also a paired one and
would otherwise be listed twice. Unfolded, it lists the paired devices (each
revocable, with a second click to confirm), and **pair a new device** (with an
optional name) shows the same code on the page, with its link, a countdown,
and "✓ paired" once the phone redeems it.

```
catctl pair ──socket──┐
                      ├─▶ mintPair ──▶ token (5 min, single use)
dialog ──ws cmd pair──┘
```

The grant is minted by the orchestrator, never by `app.Dispatcher` (see
[Control API](../protocols/control-api.md#pair)): the §7 table is recorded into
runbooks and logged in the ledger, and a token belongs in neither. Both front
ends reach it. It used to be socket-only, to keep a stolen browser session from
buying a permanent credential, but a browser session can run `catctl pair` in a
pane, so that boundary did not hold. Browser mints and revokes are logged with
the connection that asked. What the device ends up holding is a
[device grant](#device-grants): durable, and revocable one device at a time.
That revocability is the entire reason pairing is not a method that returns the
password — a leaked password has none.

The payload also carries the served certificate's **SHA-256 fingerprint** (over
the DER, not the SPKI — `gwtls` mints a fresh key on every regeneration, so SPKI
pinning would survive nothing DER pinning does not), so a device learns the pin
out of band at the moment it first learns the address rather than trusting
whatever it is handed on a later connection.

One honest limit: the code is printed into a terminal whose scrollback may
reach disk. That is acceptable precisely because it is worth minutes and one
use, which the password would not be.

Under `--auth none` there is nothing to pair with, and `catctl pair` says so,
unless a [LAN listener](#the-lan-listener) is up: it always has a password, so
pairing goes through it.

### Device grants

Until N-082, pairing bought a phone a session, and a session ends at
`session_ttl` and on every catway restart, because the signing key lives only
in the process. With a [LAN listener](#the-lan-listener) under Cats.app, a
restart happens at every app launch, so the phone had to be paired again each
time: More → Forget, `catctl pair`, scan.

So a phone that asks gets a **device grant** instead. It asks by adding a
`device` field (its name) to its JSON login:

```
POST /login   password=<code>  device=Pixel Fold 6   Accept: application/json
  ◀── {"credential":"catsdev_…","grant_id":"8c5813c2"}
GET  /ws      Authorization: Bearer catsdev_…
```

| | Session | Device grant |
|---|---|---|
| Ends | at `session_ttl`, and on any catway restart | when revoked, never by time |
| Stored on the desk | nothing (HMAC-signed) | a SHA-256 of it, in `<state_dir>/peer-grants.db` |
| Revoked by | restart, for every client at once | `catctl revoke-device-grant <id>`, the connections dialog, or the device's own Forget, for that device alone |
| Opens | everything | everything a session opens |
| Who gets one | browsers; an app too old to ask | a native client that sends `device` |

It is a [peer grant](#peer-grants) of a second kind: the same table and the same
mint, check, list and revoke, with its own prefix (`catsdev_` against
`catspeer_`). The kinds never cross. A peer grant presented at `/ws` fails the
device check by kind, so sync access can never open a terminal, and each set of
verbs lists and revokes only its own kind.

```bash
catctl pair device fold                # name the grant before it exists
catctl device-grants                   # id, label, device, created, last used
catctl revoke-device-grant 8c5813c2    # its open socket closes; refused from then on
```

**Forget this device** in the app calls `POST /device/v1/unpair` with the grant
as its bearer, which revokes exactly that grant. It is best effort: a phone that
forgets a desk it cannot reach still forgets it, and the grant stays listed for
the operator to revoke by hand (from the connections dialog, or `catctl`).

The alternative was to persist the session signing key and give devices a
longer TTL. It was rejected because that key forges a session for anyone,
so it would be a far worse file to leak than a table of hashes, and because a
long-lived anonymous session still cannot be revoked short of rotating the key,
which logs out every client at once.

Things that stay as they were:

* **Browsers keep sessions.** A browser's WebSocket upgrade can carry only a
  cookie, and a durable cookie would be an unrevocable-per-device credential of a
  third kind. `/login`'s cookie path ignores the `device` field.
* **Old apps keep sessions.** An app that sends no `device` field gets the
  `{"session","expires_at"}` reply it always parsed, and a new app talking to an
  older catway gets the same (the field is ignored there). The reply shape,
  `wire.LoginReply`, says which one came back.
* **No table, no grant.** If the grant table cannot be opened (no state
  directory), a device that asks gets a session instead of a refusal. By then
  the pairing code is spent, and refusing would cost the operator a new one for
  a failure that is not the device's.
* **Revoking cuts the open socket too.** Revoking a grant refuses the device's
  next request and next socket, and closes any socket it already has open. The
  guard records which grant admitted each `/ws` connection, and the grant table
  tells it of every revoke, whichever path made it (catctl, the connections
  dialog, the device's own Forget). The phone sees an abnormal closure (1006),
  reconnects as after any drop, and gets 401. This is the one exception to
  [Auth is checked once](#auth-is-checked-once); see `cmd/catway/grantsockets.go`.
* **The password still logs a device in,** and with `device` set it gets a grant
  too: the password already reaches everything, and a revocable credential on the
  phone beats one that sends its owner back to typing the password each restart.

### Peer grants

A second catway syncing with this one (see [peer sync](peer-sync.md#pairing))
would be poorly served by a session — it would lose it every day and on every
restart — so `catctl pair peer` mints a token of a different **kind**, redeemable
only at `POST /peer/v1/pair`, for a **peer grant**: a random
`catspeer_…` credential whose SHA-256 is kept in `<state_dir>/peer-grants.db`
(`internal/peergrant`). The guard checks it only on `/peer/v1/*`; on `/ws`, `/`
or anything else it is not a credential at all. Unlike sessions, grants are
durable and **individually revocable** (`catctl peer-grants`,
`catctl revoke-peer-grant <id>`), which is what a long-lived credential needs.
`/peer/v1/pair` joins `/login` among the public paths — the pairing token in its
body is what it checks. [Device grants](#device-grants) live in the same table,
under a kind of their own.

## WebSocket origin checking

`OriginOK(origin, host, allowed)`:

| Case | Result |
|------|--------|
| `Origin` header absent | **allowed** — a non-browser client. Auth is still enforced separately |
| `Origin` unparseable, or has no host | denied |
| `Origin.Host == Host` | allowed — the same-origin case |
| `Origin.Host` matches an `allowed_origins` entry | allowed |
| otherwise | denied |

Allowlist entries may be full origins (`https://relay.example`) or bare
authorities (`relay.example:8443`). A malformed entry yields an empty authority so
it can never accidentally match.

```yaml
server:
  allowed_origins: ["https://home.relay.example"]
```

Flag: `--allowed-origins a,b,c`.

> **Warning — no `X-Forwarded-*` trust**
>
> `catway` does not interpret forwarded headers. Behind a reverse proxy it
> compares the `Origin` header against the `Host` header it actually received.
> Subdomain-style routing keeps those equal; path-prefix routing does not, which
> is why the allowlist exists.

## Auth is checked once

The guard runs **pre-upgrade**, as HTTP middleware. Once a WebSocket is
established there is no mid-session re-check, so a long-lived connection outlives
its cookie's TTL. Closing the tab and reconnecting is what forces a re-auth.

This is a deliberate simplification, and the honest limitation of the model: TTL
bounds how long a *stolen cookie* is useful for starting new sessions, not how
long an *already-open* session lasts.

The exception is a **device grant**: revoking one closes the sockets it opened
at once, since revocation, unlike expiry, is someone deciding a device is cut
off now. Sessions and the password have no per-holder revoke, so their sockets
still run until they drop.

## TLS

```mermaid
flowchart TD
  START["--tls, --tls-cert/--tls-key, --tls-san, or tls.enabled"]
  BYO{"operator PEMs given?"}
  USE["use them — cert and key must both be set"]
  CACHE{"cached cert in the config dir?"}
  EXP{"within 30 days of expiry?"}
  SAN{"covers every --tls-san?"}
  MINT["mint a self-signed ECDSA cert<br/>825-day validity<br/>SANs: hostname + every non-loopback<br/>interface IP + every --tls-san"]
  REUSE["reuse it"]
  SERVE["rweb serves HTTPS"]

  START --> BYO
  BYO -->|"yes"| USE --> SERVE
  BYO -->|"no"| CACHE
  CACHE -->|"no"| MINT
  CACHE -->|"yes"| EXP
  EXP -->|"yes"| MINT
  EXP -->|"no"| SAN
  SAN -->|"no"| MINT
  SAN -->|"yes"| REUSE
  MINT --> SERVE
  REUSE --> SERVE
```

Files: `catway-cert.pem` and `catway-key.pem` in the platform's user config
directory (Go's `os.UserConfigDir`): `~/.config/cats` on Linux, and
`~/Library/Application Support/cats` on macOS, the directory Cats.app's own state
lives in. The key is written `0600` in a `0700` directory. `--tls-dir DIR` keeps
the pair in `DIR` instead.

On macOS that directory does not follow `XDG_CONFIG_HOME`, unlike the config
file and the rest of `~/.config/cats`. It is left that way on purpose: every
client has pinned the pair where it already is, and a catway that moved it would
mint a new one. So a second catway on the same machine, a test or scratch
instance for example, shares the desk's pair unless it is given its own
`--tls-dir`. With a `--tls-san` the pair lacks, it would mint over the desk's
pair and break every pin. The repo's scratch-instance script
(`.claude/skills/cats/scripts/scratch-cats.sh`) always passes `--tls-dir` for
this reason. `cathost -tls-dir` does the same job for a `tls://` cathost, whose
pair is kept in `cathost-tls/` under the same directory.

The certificate must be written to disk because rweb loads certificates from
files (`tls.LoadX509KeyPair`) — that is the entire reason `internal/gwtls`
exists rather than generating an in-memory `tls.Certificate`.

The SANs deliberately include **every non-loopback interface IP**, so a LAN or VPN
address validates against the auto-generated cert. Browsers still warn on first
connect: there is no CA for a self-hosted tool. Supply your own PEMs to avoid the
warning entirely.

### Certificate pinning

The cats clients do not need a CA, because they **pin** the certificate instead.
A pin is the hex SHA-256 of the leaf certificate's DER: the value `catctl pair`
prints as `Cert SHA-256`, and that `openssl x509 -noout -fingerprint -sha256`
prints in colon form. Every client accepts either form.

| Client | Where its pin comes from |
|---|---|
| the cats phone app | the `f` parameter of the `catctl pair` link it scans |
| Cats Client.app | the connect form's **Certificate SHA-256** field, or the certificate page it shows on first connect ([Mode 2](../architecture/mac-client-linux-server.md#the-servers-certificate)) |
| a peer catway | `fingerprint` on the peer, or the `cats://peer` link |
| catway dialling a `tls://` cathost | `fingerprint` on the host |

A pin **replaces** the chain and hostname checks rather than waiving them: the
pinned certificate is accepted, and no other, whatever a CA would say. That is
also why a certificate minted for the LAN still works through a VPN address that
is not one of its SANs. With no pin, each client applies ordinary CA and
hostname validation, which is right for a catway with a real certificate.

A pin outlives the certificate it names. The auto-minted certificate is minted
again within 30 days of expiry and whenever a new `--tls-san` is added, and
every pinned client then refuses the new one until it is pinned again. Cats
Client.app says so and asks for the new `Cert SHA-256` (see
[Troubleshooting](../reference/troubleshooting.md#cats-client-says-the-certificate-has-changed)).

`--tls-san` adds names the host cannot work out for itself — a LAN DNS name, or
the hostname a relay will front:

```
catway --tls-san cats.lan,10.0.0.7        # or server.tls.sans in the config
```

Each entry is an IP literal or a bare DNS name, validated at startup so a typo
fails loudly instead of surfacing months later as an unexplained trust warning.
They are ignored (with a log line) when operator PEMs are supplied — those are
whatever they are.

**Adding a SAN re-mints the certificate.** It has to: a cached cert is good for
825 days, so a name that did not invalidate the cache would do nothing until the
next expiry. The check runs only against the *requested* names, never the
auto-discovered ones — those follow the machine, and re-minting whenever a laptop
changed Wi-Fi networks would churn the fingerprint a client pinned. Removing a
SAN or reordering the list changes nothing, and neither does case or a trailing
dot.

`--tls-cert`, `--tls-key`, or `--tls-san` alone implies `--tls`; cert and key must
be set together.

## The LAN listener

`server.lan_addr` (`--lan-addr`) opens a second listener beside `addr`, for
devices that are not this machine. It serves the same routes, from one route
table, but its policy is fixed rather than configured. It is **always HTTPS and
always behind a password**, whatever `auth` and `tls` say, because those settings
describe `addr`.

```mermaid
flowchart LR
  WIN["Mac window"] -->|"http, no login"| MAIN["addr<br/>127.0.0.1:8422<br/>--auth none"]
  PHONE["phone, tablet,<br/>browser on the LAN"] -->|"https + password<br/>or paired session"| LAN["lan_addr<br/>:8443"]
  MAIN --> ORCH["one catway:<br/>same session, same panes"]
  LAN --> ORCH
```

It exists for [Mode 1](../architecture/standalone-mac.md). Cats.app runs its
catway on loopback with `--auth none`, because a login prompt in the Mac's own
window is friction, and that listener cannot be opened to the network without
either arming auth for the window or exposing an unauthenticated terminal. A
second catway on the same cathost is no way round it: cathost serves one client
at a time, and a second catway would hold a separate session model anyway.

What it uses:

* **The secret** is the main guard's when `auth` is `password`, so one password
  and one set of sessions cover both listeners. Under `auth: none` one is
  generated at start and printed to catway's stderr, like any password catway
  started without one. Under Cats.app that line is not kept: `daemons.log`
  records warnings and errors only. Nobody needs it, though. A paired phone
  holds a [device grant](#device-grants), not the password, and the grant
  outlives the generated password. A browser on another machine can sign in
  with a `catctl pair` code typed into the login form, because `/login` takes
  a pairing grant wherever it takes the password. For a password that lasts,
  give Cats.app `CATS_PASSWORD` with `launchctl setenv`. It takes a full
  relaunch of Cats.app, which ends its panes: a catway-only restart keeps
  the environment catapp started with.
* **The certificate** is the one `--tls` would use: operator PEMs, or the cached
  self-signed pair. With both listeners on TLS they present the same pin.
* **Pairing** advertises it whenever it is up. `catctl pair` names its `https`
  URL, with the LAN address substituted for a wildcard bind, and its
  fingerprint.

A LAN listener that cannot start (a port another program holds, or a
`lan_addr` that clashes with `--addr`) is logged as a warning and left off. The
main listener carries on, because it is the one the Mac window needs. A
`lan_addr` that is malformed or loopback fails config validation like any other
bad value.

To reach Cats.app from a phone, set the key in `~/.config/cats/config.json`:

```json
"server": { "lan_addr": ":8443" }
```

Then restart catway. Cats.app relaunches it with the same arguments, the new
one reads the key, and the panes survive, because they live in cathost. Run
`catctl pair` in a pane and scan the code with the cats app (**Scan QR code**
on its pair screen), or with the phone's camera, which opens the app.

Pick a port outside Cats.app's own `8422`–`8431` band.

## The local sockets

Neither local socket has authentication of its own, by design.

| Socket | Protection |
|--------|-----------|
| control socket | unix, `0600` — filesystem permissions **are** the auth |
| hook socket | unix, `0600` — the hooks run as the same user, so the **path is the capability** |

Neither is ever exposed over the network. Anything that can open the control
socket can run any command, so treat it exactly as you treat write access to your
home directory.

In [Mode 1](../architecture/standalone-mac.md) both move under `$TMPDIR` — a
per-user `0700` directory on macOS — keyed by the launcher's pid, which is
strictly better than the world-visible `/tmp` defaults.

## Posture by run mode

| | Mode 1 Standalone Mac | Mode 2 Mac client / Linux server | Mode 3 Web client / Mac server |
|---|---|---|---|
| Auth | `none` | `password`, mandatory | `password`, default |
| Bind | `127.0.0.1:<ephemeral>` | `:8421` | `:8421`, or narrow it |
| TLS | none | required | recommended on a LAN |
| Cookie `Secure` | n/a | yes | yes under TLS |
| Sockets | `$TMPDIR`, pid-keyed | `/tmp` or `/run/user/$UID` | `/tmp` defaults |
| Exposure | none | the network | the LAN |

`--auth none` is safe on `127.0.0.1` and **only** there. Never combine it with a
routable bind address. To reach a Mode 1 desk from another device, add a
[LAN listener](#the-lan-listener) instead: it brings its own password and TLS,
and leaves the loopback listener as it is.

## What is not in the model

Named to be explicit about the boundaries: no multi-user accounts, no per-user
permissions, no OAuth or SSO, no rate limiting on `/login`, no audit log, and
no mid-session revocation. Per-device revocation exists for paired native
clients ([device grants](#device-grants)); a browser holds an anonymous session
like everyone else, revoked only by a restart. If you need any of those, put
cats behind something that provides them and use `allowed_origins` to let the
WebSocket through.

For the symptoms this subsystem produces — a WebSocket that
[connects then immediately fails](../reference/troubleshooting.md#websocket-connects-then-immediately-fails),
or [having to log in again after every restart](../reference/troubleshooting.md#i-have-to-log-in-again-after-every-restart)
— see [Troubleshooting](../reference/troubleshooting.md).
