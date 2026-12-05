# 2026-12-05 08:38 — Fold 6 paired by QR from a cats pane; device grant survives a catway restart

Session: `df8c5295-198c-42d6-80b2-2d98cd930e85`

A validation session, with no code changes in either repo. It ran the hand
checks left by `2026-1204-1223-qr-half-block-render` (N-083) and
`2026-1204-1155-n082-device-grants` (N-082), on the real desk and the Galaxy
Z Fold 6.

## Requests, in order

1. `/sl` (twice).
2. "Let's try logging in my Fold 6 again with a QR code"
3. "I worked with no struggle."
4. "Pls update the phone's Cat app for me"
5. `/sw`.

## Preconditions checked

- **Desk.** The user had already rebuilt and relaunched Cats.app at 08:19–08:20
  (catapp pid 63748). `go version -m` on the bundle's catway reads
  `vcs.revision=c7409ec`, `modified=false`, which was HEAD. That build has the
  block-element renderer (N-083) and device grants (N-082). The bundle version
  is `v0.5.0-62-gc7409ec`. catway was listening on `127.0.0.1:8422` (the app's
  window, `--auth none`) and `*:8443` (the LAN listener).
- **Grants.** `catctl device-grants` printed "no device grants issued" before
  the pairing.
- **Phone app.** The phone was not on adb at first. The newest cats-mobile APK
  (`.shell/grmob-v0.8.1/.../app-debug.apk`) was built Dec 4 at 12:00:10,
  after `460375c` (the app half of N-082, 11:46).

## Pairing

The QR was put in a real pane instead of this session's Claude Code output,
because the TUI could mangle the coloured `▀` cells:

- `catctl --json new-tab` gave tab 21, pane 709. It was renamed "pair fold".
- `catctl run 709 'clear; catctl pair device fold'`, then the text was read
  back with `catctl capture`. It printed a `cats://pair` link naming
  `https://192.168.2.26:8443` with the certificate pin, a 5-minute single-use
  token, and the new "Scan with the phone's camera" hint.

The user scanned it with the Fold 6's camera and paired "with no struggle".
Afterwards:

| Check | Result |
|---|---|
| `catctl device-grants` | `23bdc9a5  fold  cats app on Android`, created and used 08:23 |
| Phone connections to `:8443` | two, from `192.168.2.22` |
| `catctl server.stop` | catway pid 64096 exited 0, and catapp relaunched it as 79441 250ms later (`daemons.log`). This session's pane survived. |
| Phone after the restart | reconnected to the new catway within the first 0.5s poll, from a new source port (`:47530`). The grant's *last used* moved to 08:24. No re-pair. |

This is N-083's check, since the QR scanned from a cats pane in the rebuilt
WKWebView app. It is also N-082's steps 1–4. The phone's own "Connected"
screen after the restart was not read back. The fresh connection and the
grant's updated last-use time are what show the reconnect.

## Phone app update

By then the Fold 6 was on USB (`SM_F956U1`, serial redacted). Nothing was
installed, because the phone already had the newest app:

- `dumpsys package` gave `lastUpdateTime=2026-12-04 12:00:13`, three seconds
  after the APK above was built.
- cats-mobile's HEAD is still `460375c`, and `git fetch` found nothing new
  upstream. The only untracked path is `.cats-todo/`.
- cats-mobile pins cats at `7ef751d`. `git log 7ef751d..HEAD -- wire/` in cats
  is empty, so no protocol change is waiting.

The user was told a rebuild would produce the same app. `scripts/build-android.sh
--install` (`adb install -r`, which keeps app data and the grant) was offered
if they wanted it anyway.

## Forget (after the first save)

Requests 6–7 came after this doc was first saved: "I did the Forget on the
phone, check the grant", then "yes, close it and push". `catctl
device-grants` no longer listed `23bdc9a5`, so the app's Forget had revoked
its own grant (`POST /device/v1/unpair`). One row remained, `076b6637`
"fold", created 08:46, with the phone connected again on `:8443`. That was the
user pairing again after the Forget. This passes N-082's last check, so it was
closed.

## Left behind

- Tab 21 "pair fold" (pane 709) is still open in the workspace. Its token was
  spent, and ↑ Enter makes a fresh code.
- The "fold" grant `076b6637` (from the re-pair) is live and in use.

## Next

Closed: N-083, N-082. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None. Full list:
`ai_docs/todo/next-list.md`.
