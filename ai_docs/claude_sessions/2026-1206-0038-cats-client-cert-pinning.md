# Session: where remote access stands, then certificate pinning for Cats Client.app

- Session id: `3e88a442-3a38-4e16-b5d5-de8c94ae6e31`
- Date: 2026-12-05 → 2026-12-06
- Branch: `main` (cats)
- Context loaded: `2026-0818-1905-remote-catalog-quick-wins-and-the-ledger`
  (via `/sess-use remote`)
- Commit: `4da93c3` Cats Client: pin the catway's TLS certificate

## The question

"A frontend on a laptop at work should reach cats on a server at home. Where are
we?" Answered from the plans, docs and code before anything was built.

**What works today, given a route to the home machine:**

- *Remote front end, home backend* (the topology asked about). `catway --tls`
  plus a password serves the whole UI; a Cats.app desk adds `server.lan_addr`
  for a second listener that is always HTTPS + password. Any browser, Cats
  Client.app (`make macapp-client`, Connect menu with presets, multi-window),
  or the phone (QR pairing + device grants, validated on the Fold 6 on
  2026-12-05).
- *Laptop catway with home shells attached.* The remote-dream work (phases 1–8):
  `tls://` hosts with token + pinned certificate, hot attach/detach, control
  relay, remote worktrees, file transfer.
- Peer sync reconciles two catways' state; it is not remote access.

**What is missing:**

- **NAT traversal.** The relay (home catway dials out to a rendezvous, yamux,
  subdomain routing) was designed on 2026-07-22
  (`ai_docs/mac-app-and-remote-relay-plan.md`, 2b + 2c) and never built: no
  `internal/relay`, no `cmd/relay`, no yamux dependency. Only `allowed_origins`
  (2a) landed. Remote-dream's Appendix A puts it last; the docs recommend
  Tailscale/WireGuard. The user did not choose to build it this session; it is
  not on the Next list.
- `/login` has no rate limiting, so port-forwarding a catway to the open
  internet is not advisable. A VPN is.
- **Cats Client.app could not open a self-signed catway at all.**
  `window_darwin.m` had no server-trust handler, so WKWebView's default
  evaluation refused catway's certificate: the phone pinned, catway pinned its
  hosts and peers, and the Mac client was the one client with no pin. The user
  chose to fix this.

## What shipped (`4da93c3`)

Each saved catway (`remoteTarget`) gained an optional `fingerprint`: the hex
SHA-256 of the leaf certificate's DER, the value `catctl pair` prints as
`Cert SHA-256`. A `webView:didReceiveAuthenticationChallenge:` handler sends
every TLS connection a window makes (the page and its WebSocket) through one
Go decision in the new `cmd/catapp/certpin.go`:

| Saved catway? | Pin | Result |
|---|---|---|
| no | — | WebKit's default, as before |
| yes | matches | accepted; the pin replaces chain + hostname checks |
| yes | differs | refused; "certificate has changed" page with both values |
| yes | none | macOS evaluation (async); passes → default; fails → "check this certificate" page with a one-click **Trust** |

Around it:

- connect form: an optional **Certificate SHA-256** field (colon or plain hex,
  validated in JS and again in Go), and a `· pinned` marker on saved rows;
- two trust pages (`trustPage` in `pages.go`), with `catsTrust(fp)` /
  `catsPick()` added to the bridge;
- `upsertPreset` now **merges** (empty fields keep the stored value) and
  returns the stored entry;
- `keepPins` carries pins through a Settings save, and `33-settings.js`
  round-trips `fingerprint` and marks pinned rows;
- both literal pages centre with `margin:auto`, so a short window scrolls
  instead of clipping the top of the card;
- docs: Mode 2's "The server certificate" section, "Certificate pinning" in
  `auth-and-tls.md`, a troubleshooting entry, and the macOS certificate path
  corrected (`os.UserConfigDir` → `~/Library/Application Support/cats`, not
  `~/.config/cats`).

## The ideas worth keeping

**The pin replaces verification; it does not waive it.** The same rule as
`gwtls.ClientConfig`: pinned means exactly that certificate and nothing else,
whatever a CA says; unpinned means ordinary CA + hostname validation. That one
rule is also what makes a LAN-minted certificate usable over a Tailscale address
that is not in its SANs.

**First contact and a changed certificate are different moments.** A first
connect has nothing to compare against, so it gets ssh's "yes" (a click, with
`catctl pair` named as the thing to compare). A *changed* pin is either a
renewal or an interceptor, and only the user can tell which, so re-pinning there
takes the new fingerprint pasted from the server and the app checks it equals
what was presented. catway re-mints its own certificate within 30 days of
expiry, so the changed page will come up legitimately.

**A trust message can only say yes.** The bridge is reachable from any page in
the window, so `trust` pins only `pendingTrust.presented`, the certificate the
server actually sent. A message cannot choose which certificate becomes
trusted.

**Pins belong to host:port, not to URL strings.** Two saved spellings of one
listener (`/` or not) share a pin, and pinning updates both.

**Ending startup before cancelling.** Building the trust page calls
`finishBoot()` *before* the challenge is cancelled, so the cancelled navigation
is not reported as a failed launch. The page is loaded on the next main-queue
turn, not inside the callback, because the refused navigation is still tearing
down there.

**Merge, don't replace.** A click on a saved row sends the URL alone. The old
replace-on-upsert already wiped that row's name (an unnoticed bug), and with pins
it would have silently turned a pinned catway back into trust-on-first-use.
Dropping a pin is forgetting the catway, the `ssh-keygen -R` shape.

**A settings page may be older than the app.** In remote mode the settings
screen is served by the remote catway, which can predate pins and send
`{url, label}` only. So the app keeps pins on its side regardless of what the JS
sends.

## What the live run found

Scratch catway (`scratch-cats.sh up`, then catway restarted with TLS) and a
scratch `catapp` binary in remote mode with its own `CATS_CONFIG` and `HOME`:

- **Pinned** (written in the colon/uppercase form): page loaded, and the boot
  log's "connecting to the session — ok (73ms)" is the page reporting its
  session over the WebSocket. So the WebSocket's TLS connection is covered too.
  WebKit either routes it through the delegate or reuses the page's acceptance;
  the result is the same.
- **Unpinned**: refused, with the fingerprint `openssl` reports.
- **Wrong pin**: refused as changed.
- Headless-Chrome renders of the three pages found the flex-centring clip
  (connect form taller than the 720×560 first-run window). Fixed, then a
  `html,body` flex rule that broke horizontal centring. Fixed too.
- **Not seen:** the shell has no Screen Recording permission (TCC), so no
  window was captured and no button was clicked. That is N-085.

**And one near miss worth the habit.** The first TLS restart of the scratch
catway used the *live desk's* certificate directory, because
`os.UserConfigDir()` on macOS ignores `XDG_CONFIG_HOME`. It only read it (files
still dated Sep 2, checked straight away), and the run moved to a scratch
`openssl` pair via `--tls-cert`/`--tls-key`. A `--tls-san` would have made it
re-mint there and break the phone's pin. That is N-087.

## Decisions taken with the user

- Build the certificate pinning now; the relay stays undecided and unbuilt.
- Committed locally on `main`; `/sw` pushes it with this doc.

## Left for the user

- N-085: the hand check in a real `Cats Client.app` (`make macapp-client`
  builds `dist/Cats Client.app` and installs nothing).

## Next

Closed: None. Declined: None. Raised: N-085, N-086, N-087, N-088, N-089.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
