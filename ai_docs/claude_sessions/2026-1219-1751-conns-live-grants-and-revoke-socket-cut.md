# Session: connections dialog refreshes live; revoking a device closes its socket

- Session id: `912fc01c-2bf4-4a52-aca9-d9022b91074a`
- Date: 2026-12-19
- Branch: `main`
- Asks, in order:
  1. "In the Connections popup, once I revoke a device's grant, shouldn't it
     be removed from the Paired devices list?" Clarified mid-turn: "the dialog
     doesn't refresh in real-time."
  2. "push it"
  3. "close the revoked phone's socket immediately too"
  4. "When completely done, do a /sess-wrap"
- Commits:
  - cats `b83aeb4` Connections: paired-devices list refreshes while the dialog
    is open
  - cats `6671c47` Device grants: revoking one closes the device's open socket
    at once

## 1. The dialog's paired-devices list refreshes while it is open

**What was wrong.** A revoke from the dialog's own button already removed
the row (reproduced on a scratch catway: before, armed, after `[]`). The list
was fetched only when the dialog opened, after the dialog's own actions, and
every 2s while a pairing code was out. So anything done elsewhere left the
dialog stale until it was reopened: `catctl revoke-device-grant`, a revoke in
another window's dialog, a phone's own Forget, a `catctl pair` redemption. The
"used … ago" ages froze too.

**Fix** (`cmd/catway/web/js/43-conns.js`, front end only):

- One poll for the dialog's whole life, `GRANTS_POLL_MS` (2s), started with
  the dialog and stopped in `modalCleanup`. The pairing poll's own timer is
  gone. Redemption detection runs on the same poll (`onGrantList`), gated by
  `awaitingPair`, which is set at the mint and cleared by `stopPairTimers`
  (redeemed, expired, replaced, closed). So a grant from `catctl pair` is not
  mistaken for this code's when no code is out.
- **Clicks survive a refresh.** `grantsShape(list)` (ids, labels, device names)
  decides whether the rows are rebuilt. When only `last_used` or the clock
  changed, `refreshGrantAges` rewrites each row's second line in place (rows
  carry `data-grant`). Rebuilding every 2s would replace a "revoke…" button
  between press and release. An armed "confirm revoke" survives a tick
  (checked).
- **Out-of-order replies.** `handleCredentialCmd` answers each command on its
  own goroutine, so replies can be reordered. `grantsSeq` / `grantsApplied`
  drop a reply older than one already painted, so a poll sent just before a
  revoke cannot repaint the revoked row.
- **No stacking.** A tick is skipped while the previous one is unanswered,
  unless it is older than `GRANTS_STALE_MS` (10s): a request lost to a socket
  drop never runs its callback, and without the cap it would stop the poll for
  good. Ticks also skip while `document.hidden`.
- **A poll, not a push:** grant changes have no event. A push would be a new
  wire down-message that cats-mobile's exhaustive down-type switch would have
  to learn, for a list the server answers from memory.

Tests: `jstest/conns.test.mjs` gained `grantsShape` cases (ages are not a
shape change; revoke, add, reorder and relabel are; null ≠ empty).

Live (scratch catway `--auth password`, headless Chrome via `cdp.mjs`, dialog
left open throughout):

| Action | Seen in the dialog after |
|---|---|
| `catctl pair device fold` + `/login` redeem via curl | 1.2 s |
| second device, same way | 2.0 s |
| `catctl revoke-device-grant <fold>` | 2.0 s |
| dialog revoke, armed across a poll tick, then confirmed | at once |

Screenshot: the dialog with "PAIRED DEVICES 0 / no paired devices — pair one
below" and the "revoked tab — it must pair again to reconnect" toast.

## 2. Revoking a device grant closes its open socket at once

**What was wrong.** Auth is checked at the door, and a WebSocket passes it
once. So a revoke refused only the phone's next socket. The open one kept
streaming until the app backgrounded, and the phone stayed under "connected
now". That was half of N-093. The obstacle recorded there: rweb's WebSocket
handler gets a `*WSConn`, never the request, so `orch.serve` cannot know which
credential opened its socket.

**The way round it.** The auth guard does know the credential, and it runs on
the same goroutine. `middleware` calls `ctx.Next()`, which upgrades and then
blocks in `orch.serve` for the socket's whole life. And `ctx.GetConn()` is the
very `net.Conn` the WSConn wraps. So the guard can hold the connection under
the grant for exactly the socket's lifetime:

```
authGuard.middleware (/ws, device grant G)
  │ hold(G, conn) ──────────────▶ byGrant[G] += conn
  │ Live(G)? no ─▶ release, 401   (revoked between Check and hold)
  │ ctx.Next() ─▶ upgrade ─▶ orch.serve(ws) … blocks
  │                         ▲ read fails → serve's normal teardown
  │       Store.Revoke(G) ─▶ OnRevoke ─▶ cut(G): close conn
  │ release() ◀── Next returns
```

Pieces:

- `internal/peergrant`: `Store.OnRevoke(fn)` observers, run after the row is
  deleted with no lock held (their own `hookMu`, a copy-on-write slice), so an
  observer may call back into the store. Also `Store.Live(kind, id)`. Revoke
  is split into `revoke` (table half, under `mu`) and the notify. An observer,
  not caller-side cleanup, so every revoke path is covered: catctl, the dialog,
  the holder's own unpair, and any added later.
- `cmd/catway/grantsockets.go`: `grantSockets` (device grant id → set of
  `net.Conn`), `hold` returns `release`, and `cut` is registered via
  `OnRevoke`, device kind only. It is nil-safe, so tests that build
  `authGuard{grants: …}` without it still work.
- `auth.go`: `authedBy(ctx)` returns which device grant admitted the request;
  `authed` wraps it for the other callers. `/ws` admitted by a device grant
  goes through `serveDeviceSocket` (hold → Live re-check → Next → deferred
  release). `attachGrants` sets `grants` and `sockets` together. It is used in
  `main.go` and in `lan.go`'s standalone path, and the LAN guard's struct copy
  shares the pointer.
- **The race:** a revoke between `Check` and `hold` would find nothing to cut.
  Revoke deletes before notifying, so the `Live` re-check after holding
  catches that case.
- **What is closed:** the raw TCP connection (`rawConn`: `NetConn()` beneath a
  `tls.Conn`), not the WebSocket and not the tls.Conn. The guard has no
  WSConn, so it cannot write a close frame without racing its write lock.
  `tls.Conn.Close` sends close_notify under the TLS write lock, so it would
  make the revoker (a catctl or dialog reply) wait behind a write stalled on a
  slow phone. The phone sees 1006, reconnects, and gets 401, the same signal a
  revoked device already got on its next socket.
- Device grants only: peer grants are checked per request on `/peer/v1/*`
  already, and sessions and the password have no per-holder revoke.

Tests: `TestOnRevokeAndLive` (observers run only on success, see the grant
gone, can re-enter, and nil is safe); `TestGrantSocketsCutOnRevoke` (`net.Pipe`
connections: a device revoke closes both of that grant's sockets and not
another device's, a peer revoke closes nothing, and release forgets, so a later
revoke leaves an ended socket alone); `TestGrantSocketsNil`.

Live (scratch catway, plain and `--tls`): a Node stand-in for cats-mobile
(`new WebSocket(url, {headers: {Authorization: "Bearer catsdev_…"}})`, viewer
init). Two phones held device grants. `catctl revoke-device-grant` on one
closed its socket 13 ms later with 1006 ("closed 1 open socket(s) of revoked
device grant … (fold, held by phoneA)" in the log), the other stayed open, and
the revoked one's reconnect got a non-101. Over TLS the result was identical.

Checks run: `make build test vet`, `make test-ghostty`, `-race` on
`./internal/peergrant` and the catway grant and auth tests, `make jstest`.
mkdocs is not installed here, so the docs were not built.

Docs: `docs/subsystems/auth-and-tls.md` (the "Auth is checked once" bullet is
now "Revoking cuts the open socket too", and the section names device grants as
the one exception), `docs/protocols/control-api.md` (device.revoke),
`docs/reference/cli.md` (example comment). `devicegrants.go`'s header comment
was rewritten to match.

## Left for the user

Nothing was installed: `make local` / `make macapp` were not run. The checks
with a phone are N-095.

## Next

Closed: None. Declined: None. Raised: N-095. Deferred: None. Promoted: None.
Moved: None. Updated: N-093 (the revoke half is done; grant-named connection
rows remain). Full list: `ai_docs/todo/next-list.md`.
