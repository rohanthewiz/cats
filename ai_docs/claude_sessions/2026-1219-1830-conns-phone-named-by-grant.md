# Session: a phone's live connection named by its device grant (N-093)

- Session id: `6212b65a-fb83-4ee8-9226-f8f6faa68d04`
- Date: 2026-12-19
- Branch: `main`
- Asks, in order:
  1. `/sl` (load the last session doc and the Next list).
  2. "I tested and the revoke is working nicely now. Now with just the desktop
     and the phone I am showing 3 devices. The Android mobile (as view only)
     is the one in question." Screenshot: CONNECTED NOW had Cats.app (this
     window, primary) and "cats-mobile · Android" (viewing only, 192.168.2.22,
     following bytdb). PAIRED DEVICES 1 had "Zfold" (cats app on Android,
     6eb95b41).
  3. "yes, go ahead with N-093".
  4. "yes, run anyway" (allowing the `git push` the auto-mode check had blocked).
  5. The user will rebuild and relaunch Cats.app by hand, since that ends the
     session. Then `/sw`.
- Commits:
  - cats `96d1028` Connections: name a phone's live row by its device grant
    (N-093)

## 1. Two devices listed as three

Two devices, three rows. "cats-mobile · Android" was the phone's open socket,
named by the label cats-mobile sends in `init.client`, and "Zfold" was the
same phone's device grant. "viewing only" just means the phone connected as a
viewer (`init.viewer`): it declares no grid and follows the desk's primary
view. The dialog had no way to tie the socket to the grant. That was the open
half of N-093.

## 2. The fix

The guard already knew the grant: `serveDeviceSocket` holds the raw
`net.Conn` under it (`grantsockets.go`, for the revoke socket cut), and stays
blocked in `ctx.Next()` while `orch.serve` runs that very socket. serve only
has the `*rweb.WSConn`. In rweb v0.1.31 that type's `LocalAddr()` and
`RemoteAddr()` read through to the same `net.Conn` that `ctx.GetConn()`
returns, so the address pair is the join key.

**Server** (`cmd/catway`, `wire`):

- `grantSockets` gained `byAddr map[string]heldConn`, keyed by
  `connAddrKey(local, remote)` = `"<local>|<remote>"` (or "" when either is
  nil, in which case the connection is not indexed). `hold` records the entry
  and `release` deletes it only if it still holds the same `net.Conn`. That
  check matters when two connections share a key: real TCP pairs are unique,
  but `net.Pipe` reports "pipe" for every end. New `grantOf(local, remote)`
  does the lookup, and a nil registry returns "".
- `orch.deviceSockets *grantSockets`. main sets it from the main guard after
  `attachGrants`, and from the LAN guard just before `startLAN`. The LAN guard
  is a copy of the main one and shares its registry, or under `--auth none` it
  is the only guard. That one-line `else` block replaced a too-clever
  `else if x = y; false {}` I first wrote.
- `client.grant` is set in serve beside `addr`/`local` and copied into the
  census.
- `wire.ClientView.Grant string \`json:"grant,omitempty"\``. It is additive,
  and the server reads it off the credential, unlike `Client`. Documented in
  `docs/protocols/browser-protocol.md`'s census field table. Downstream pins
  are not bumped: no client needs the field yet.

**Front end** (`cmd/catway/web/js/43-conns.js`):

- `connDescribe(v, selfId, wsNameOf, now, grantOf)`: when `v.grant` resolves
  against the loaded grants list, the row is named `grantName(g)` and the
  client's label moves to the front of the detail line. If it does not resolve
  (list not loaded yet, or just revoked), the label is the name, as before. It
  returns the resolved `grant`.
- `connRow(v, grantOf, actFor)` appends the grant's revoke button to the
  connection row.
- The grant row's revoke button was pulled out into `revokeBtn(g)`, which both
  rows use. Arming either one repaints both rows (`repaintAll`).
- New pure `liveGrantIds(views)`. Grant rows whose grant has a connection open
  get a "connected now" tag, and `grantDetail(g, now, live)` says "in use now"
  in place of the last-use age. A grant's last-use time is stamped when its
  socket opens, so the age goes stale while the phone stays connected.
- `paint` calls `syncLive`, which repaints the grant rows only when the set of
  connected grants changes. `loadGrants` uses `repaintAll` when the list's
  shape changes, so connection names update once the grants load.

## 3. Checks

- Go: `TestGrantSocketsGrantOfByAddress` (real loopback TCP: two grants, a
  session socket never held, a nil local address, release, the nil registry),
  `TestGrantSocketsReleaseKeepsANewerSameKeyRecord` (net.Pipe same key), and
  `TestClientsCensusCarriesTheDeviceGrant`.
- jstest: conns goes to 61 assertions. They cover naming by grant, the label
  moved into the detail line, the fallback when the grant is not in the list,
  an unlabelled granted client, an older server with no grant field, "in use
  now", and `liveGrantIds`.
- `make check` exit 0.
- Live, on a scratch catway (`scratch-cats.sh`) with headless Chrome
  (`cdp.mjs`). The phone was a Node stand-in (`scratchpad/drv/phone.mjs`): it
  POSTs `/login` with the pairing code, `device=cats app on Android` and
  `Accept: application/json`, then opens a raw `/ws` with the Bearer
  credential and sends a viewer `init` with
  `client: "cats-mobile · Android"`.
  - `--auth password` (main listener): the rows read
    `Zfold [viewing only] · cats-mobile · Android · this machine · following sc`
    with revoke…, and `Zfold [connected now] · … in use now · cceb6bbd`. The
    first click armed both buttons ("confirm revoke"). The second, on the
    connection row, dropped that row 60 ms later and both grant rows went.
    The stand-in logged its socket closed, and catway logged
    `closed 1 open socket(s) of revoked device grant cceb6bbd`. Screenshot
    checked.
  - `--auth none --lan-addr 192.168.2.24:8543` (random password, TLS minted in
    the scratch dir) is the desk's real setup. The same rows appeared, with
    address `192.168.2.24`. A loopback `--lan-addr` is refused ("other devices
    cannot reach it"), hence the Mac's own IP. The live `catway-cert.pem`
    still had its Sep 2 date afterwards.
- Scratch daemons stopped with `scratch-cats.sh down`.

## Left for the user

Rebuild and relaunch Cats.app (`make macapp`, then quit and reopen; badge
`96d1028` or later). Then, with the Fold connected, open the connections
dialog. The phone should appear once under "connected now" as "Zfold"
(viewing only, with revoke…), and its paired-devices row should say
"connected now" / "in use now". That check is folded into N-095.

## Next

Closed: N-093. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: N-095 (adds the phone-row naming check from `96d1028`).
Full list: `ai_docs/todo/next-list.md`.
