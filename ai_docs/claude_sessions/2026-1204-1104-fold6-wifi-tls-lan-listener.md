# 2026-12-04 11:04 — The app on a Galaxy Z Fold 6, and a LAN listener so Cats.app can pair it over Wi-Fi

Session: `bad98b6b-1707-4de5-b0ce-44416bd7d257`

Run from the cats-mobile checkout (`~/projs/go/cats-mobile`). The code change
is all in cats. cats-mobile was only built and installed.

## Requests, in order

1. "install it on my Fold 6": the cats-mobile app on a real Galaxy Z Fold 6
   (SM-F956U1).
2. "y": pair it with the live desk over the USB cable.
3. "set it up for Wi-Fi with tls".
4. Asked how (see Decisions): "Add LAN access to Cats.app".
5. Asked whether to restart the live catway: "I'll restart it myself".
6. `/sw`.

## 1. The app on the Fold 6

- No device in `adb devices` at first. `scripts/build-android.sh --apk` built
  against `.shell/grmob-v0.8.1` while the user turned on USB debugging. A
  Monitor on `adb devices` fired when the phone connected.
- `adb install -r`, then `am start -n
  com.rohanthewiz.catsmobile/com.grmob.app.MainActivity`. It launched on the
  cover screen (folded) with no errors in logcat.
- **Screenshots on a Fold need `-d <display id>`.** Without it, `screencap`
  prints a "Multiple displays" warning into stdout ahead of the PNG. The
  ids come from `dumpsys SurfaceFlinger --display-id`: on this phone, port 132
  (968×2376) is the cover screen and port 131 (1856×2160) is the inner one.
  `cmd device_state state` says CLOSED or OPENED.

## 2. Paired over USB

- Cats.app's catway listens on `127.0.0.1:8422` with `--auth none`. The
  Android shell's network security config allows cleartext only to
  `10.0.2.2` and `localhost`. So: `adb reverse tcp:8422 tcp:8422`, then the
  deep link `cats://pair?u=http%3A%2F%2Flocalhost%3A8422&t=auth-none`
  (N-026's no-auth path), then a tap on Pair.
- The user had unfolded the phone meanwhile. The inner screen showed the
  link filled in, and after Pair the unfolded layout: the roster as a sidebar
  beside the pane. The user then watched this session from the phone.

## 3. Wi-Fi with TLS: why it needed code

Three facts ruled out a configuration-only answer:

- Cats.app hard-codes its catway to `127.0.0.1:<band port>` with
  `--auth none` (`cmd/catapp/supervise.go`), and has no setting for it.
- cathost serves one client at a time ("Serial Attach is the single-writer
  guarantee", `cmd/cathost/main.go`). A second TLS catway on Cats.app's
  cathost would wait in the accept backlog, and would hold its own session
  model anyway.
- No Tailscale on the Mac, so `tailscale serve` was not an option.

The user was offered three options: a standalone Mode 3 desk with Cats.app
switched to remote mode, a separate phone-only desk, or LAN access added to
Cats.app. They chose the third.

## 4. The change: a LAN listener (`server.lan_addr`, `--lan-addr`)

A second rweb server beside the main one, serving the same route table, with
a policy that is fixed rather than configured: always HTTPS, always behind a
password.

```
Mac window ──http──▶ 127.0.0.1:8422  (--addr, --auth none)          ─┐
                                                                     ├─▶ one orch, one route table
phone      ──https─▶ :8443           (--lan-addr: TLS + password)   ─┘
```

- `cmd/catway/lan.go` (new):
  - `buildLANGuard` copies the main guard when there is one: same
    authenticator and peer grants, cookie `Secure`. Under `--auth none` it
    builds a password guard over `--password` / `CATS_PASSWORD`, or a
    generated secret that is logged, and opens the peer-grant table once.
  - `startLAN` resolves the certificate with `resolveTLS` (the cert `--tls`
    would use, so the two listeners present one pin). It runs `s.Run()` on a
    goroutine and waits on `ReadyChan` or the error, with a 5s cap.
  - `pairingTarget` makes pairing advertise the LAN listener when it is up.
- `cmd/catway/main.go`:
  - The flag, and its override of the config value.
  - `config.ValidateLANAddr` re-checked after flags. Cats.app's `--addr` comes
    from a flag and `lan_addr` from the file, so a clash can only be seen
    here. It becomes a warning and a disabled listener.
  - The LAN listener starts before the main `Run`, then
    `o.pairing.Store(buildPairing(pairingTarget(...)))`.
  - Route registration moved, comments included, into `registerRoutes(s, o,
    guard)`, so the two listeners cannot drift.
- `internal/config`:
  - `Server.LANAddr` (`lan_addr`, no omitempty, so it shows in
    `config.example.json`).
  - `ValidateLANAddr` refuses a value that is not host:port, is the same as
    `addr`, shares a port with it where either side is a wildcard, or is
    loopback.
- The failure policy: a LAN listener that cannot start is a `dlog.Warnf`, and
  the main listener carries on (the Mac window needs it). A malformed or
  loopback `lan_addr` in the file fails `config.Validate` like any bad value.
- Messages: `catctl help pair` and catway's "pairing unavailable" refusal now
  mention the LAN listener.
- Docs: `docs/subsystems/auth-and-tls.md` has a new "The LAN listener"
  section with a mermaid diagram, and the pairing and posture paragraphs are
  updated. Also updated: `docs/reference/configuration.md`,
  `docs/reference/cli.md`, `docs/architecture/standalone-mac.md`,
  `config.example.yaml`, and `config.example.json` (regenerated with
  `-update-example`).

Corrections made along the way:

- A comment first claimed rweb middleware only covers routes registered
  after it. rweb's `Use` puts middleware in one chain in front of the
  router, so it covers every route. The comment now says so.
- The docs first said `catctl config set server.lan_addr`. `config.set` only
  takes theme, copy_mode and options, so the docs now say to edit
  `config.json`.

## 5. What was checked

- Tests:
  - `TestValidateLANAddr` (12 cases, plus through `Validate`).
  - `TestBuildLANGuardSharesTheMainGuard` and
    `TestBuildLANGuardWithoutMainAuth`.
  - `TestPairingTarget`, including the Cats.app case end to end: an https
    URL, not loopback, the LAN port, and the LAN cert's pin.
  - `TestStartLANServesTLSBehindTheGuard`, over a real TLS socket on
    127.0.0.1. No credential gets a 302 to `/login`; `/ws` gets a 401; the
    password as a bearer gets 200; the cert on the wire matches
    `gwtls.Fingerprint`. The test mints its cert into a temp dir and never
    touches the user's cached pair.
  - `TestStartLANReportsABusyPort`.
- `make fmt-check build test vet` and `make test-ghostty vet-ghostty` exit 0.
  `-race` on the LAN and pair tests is clean. **mkdocs is not installed**, so
  `mkdocs build --strict` was not run; CI's docs job is the check.
- A scratch desk (`scratch-cats.sh`, its config seeded with
  `server.lan_addr: ":8543"`), with the main listener `127.0.0.1:8532
  --auth none` as in Cats.app:

  | Probe | Result |
  |---|---|
  | LAN `/`, no credential | 302 to `/login` |
  | LAN `/ws`, no credential | 401 |
  | LAN over plain http | refused |
  | loopback `/` | 200 |
  | main port on the LAN IP | refused |
  | `catctl pair` | `https://192.168.2.26:8543`, with a fingerprint |
  | grant at `POST /login` (JSON) | a session; the same grant again gives 401 |
  | `/ws` upgrade with that session | 101 (a bogus session gets 401) |
  | the served cert's DER SHA-256 | matches the pin |

  The phone was not paired to the scratch desk: the user was watching this
  session on it, and the Mac-side walk covers the same path.
- The phone pins by fingerprint only (`catsclient.PinnedTLSConfig`), and
  `gwtls` does not re-mint on an interface change. So an IP change does not
  break a pairing.

## 6. Installed, and left for the user

- `make macapp`: `/Applications/Cats.app` and `~/bin`'s catway, cathost and
  catctl, as `v0.5.0-55-ge4000fc-dirty`. That build also carries `6e20ef8`
  (pinned tabs), which the previous install (2026-12-03 12:36) lacked.
- `~/.config/cats/config.json` gained `"lan_addr": ":8443"` in `server`, a
  one-line textual insert. It was checked by loading the file with the new
  `config.Load` and `ValidateLANAddr` against `127.0.0.1:8422`. A backup was
  kept in the session scratchpad.
- **Left for the user:** the live catway (still the pre-change binary) needs
  a restart: `catctl server.stop` in a pane. Cats.app relaunches the new
  binary with the same arguments, and panes survive in cathost. Then re-pair
  the Fold 6 over Wi-Fi. A paired phone ignores pairing links (by design,
  `app/deeplink.go`), so first More → Forget, then `catctl pair`. The USB
  pairing keeps working until then. This is N-081.

## 7. After `/sw`: the restart, the Wi-Fi pairing, and a correction

- The user ran `catctl server.stop`. `daemons.log` shows catway (pid 73042)
  exiting with status 0 at 11:17:14, and catapp relaunching it 250ms later as
  pid 95004 on the same `127.0.0.1:8422`. This session's pane, and the claude
  running in it, carried on. `:8443` was listening: `/` with no credential
  gave 302, and loopback `/` gave 200, so the Mac window still needs no login.
- The phone had been unplugged. Unplugging dropped the `adb reverse`, so the
  app showed "Reconnecting…" against `localhost:8422`. When it was plugged
  back in: More → Forget this device (a confirm dialog), then `adb reverse
  --remove-all`. A grant was minted on the live desk with `catctl --json
  pair` and built into the `cats://pair` link without printing the token,
  then delivered with `am start -a VIEW`. The pair screen showed
  `https://192.168.2.26:8443`, and a tap on Pair gave "Connected
  192.168.2.26:8443", desk "direct · pin d3982aa6…3ce95055", which matches
  the served certificate. `lsof` on the Mac showed catway's `:8443`
  connections coming from the phone's Wi-Fi address, 192.168.2.22.
- The More screen has **Pair another desk** beside Forget, so a phone can
  hold more than one desk. Forget was used because the USB-only
  `localhost:8422` entry has no use without the tunnel.
- CI passed on `a281450`, including the docs job (`mkdocs build --strict`).
- **Correction.** `daemons.log` keeps warnings and errors only (catapp's
  log tap), so the LAN listener's startup line and its generated password,
  both `log.Printf`, never reach it. This session's summary, §Decisions, N-081
  and `docs/subsystems/auth-and-tls.md` had said otherwise. The doc now says
  a browser on another machine signs in with a `catctl pair` code, since
  `/login` redeems a grant wherever it takes the password, or with
  `CATS_PASSWORD` given to Cats.app via `launchctl setenv`. catapp only
  `os.Setenv`s its own process and never sets `cmd.Env`, so catway inherits
  it.

## Decisions

- **A second listener, not a reconfigured first one.** Loopback trusts this
  machine; the network trusts nothing it has not paired. Arming auth on
  Cats.app's own listener would put a login prompt in the Mac window.
- **A `server.*` config key, not a catapp flag.** catapp relaunches catway
  with the arguments it computed at its own launch (`restart.go`). A new
  catapp-side flag would need a Cats.app relaunch, which ends every pane.
  A key that catway reads is picked up by a catway-only restart. Scratch
  desks have their own `CATS_CONFIG`, so they do not inherit it. Hand-launched
  catways on the default config do, and warn and skip if 8443 is taken.
- **Under `--auth none`, a generated password for the LAN listener.** A
  paired phone holds a session, never the password, and sessions die with
  the process anyway. So a per-process secret costs the phone nothing. A
  browser on another machine signs in with a `catctl pair` code typed as the
  password, or uses `CATS_PASSWORD` if one is set. (This line first said
  `daemons.log`. That was wrong, corrected in §7: the log keeps warnings
  only.)
- **Port 8443.** Outside Cats.app's 8422–8431 band.
- **Not committed in cats-mobile.** It had no changes from this session; its
  untracked `.cats-todo/` predates it.

## Next

Closed: N-081. Declined: None. Raised: N-081, N-082.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
