# Session: a stale Cats.app explained; "✓ paired" retracted on revoke

- Session id: `3d815671-93dc-4ed5-a42c-aabc840a281c`
- Date: 2026-12-19
- Branch: `main`
- Asks, in order:
  1. `/sl` (load the last session doc and the Next list).
  2. "After revoking a grant, the connections popup still shows the
     connection and even shows an older paired device also, which was also
     revoked." The screenshot showed cats-mobile · Android under "connected
     now", PAIRED DEVICES 0, and the pairing panel still reading
     "✓ paired: Fold".
  3. Mid-turn: "The running Cats app is the latest", with a build badge
     reading `74937a0`.
  4. `/sw`.
- Commits:
  - cats `5c2c060` Connections: retract "✓ paired" once that device's grant
    is revoked

## 1. Why the connection stayed: the app predated both fixes

The running Cats.app was launched at 17:32 (`ps` lstart and `boot.log`).
Its badge read `74937a0`, the 17:15 session-doc commit. The two fixes from
the previous session landed after that:

| Commit | Time | Effect |
|---|---|---|
| `b83aeb4` | 17:41 | the dialog's paired-devices list refreshes while open |
| `6671c47` | 17:51 | a revoke closes the device's open socket |

`make macapp` had replaced `/Applications/Cats.app/Contents/MacOS/*` at 17:56
(`go version -m` on the catway there: `vcs.revision=f3f3fbd…`, not modified).
A running process keeps its old image, so the badge showed the build that
was running, not the one on disk. Both symptoms match that build. The phone
stayed connected because revocation was checked at the door only. The
revoked device lingered because the list was fetched only on open and after
the dialog's own actions. Fix for the user: quit and reopen Cats.app.

Lesson: when the user says the app "is the latest", read the badge against
`git log` times. The binary on disk is not what is running until a relaunch.

## 2. "✓ paired: <name>" outlived its grant

This gap remained in the current code too. `paired` (the grant this dialog's
code made) was set by `onGrantList` and never cleared, so after that grant was
revoked the panel still said "✓ paired: Fold", naming a device that could no
longer connect.

**Fix** (`cmd/catway/web/js/43-conns.js`, front end only):

- New pure helper `grantGone(g, list)`: true when `g` is set and a *loaded*
  list lacks it. A null list (failed fetch) proves nothing, so it is not
  "gone".
- In `loadGrants`, after `onGrantList`: if `grantGone(paired, grants)`, clear
  `paired` **and** `pair` and repaint. The whole panel goes, not only the
  status line: the code it showed is already spent, and "pair a new device"
  mints a fresh one. `paintPair` hides `pairEl` when neither `pair` nor
  `pairErr` is set.
- It runs on every list fetch, so every revoke path is covered: the dialog's
  own button (which calls `loadGrants`), `catctl revoke-device-grant`, another
  window, and the phone's Forget, all within one `GRANTS_POLL_MS` tick.

Tests: `jstest/conns.test.mjs` gained five `grantGone` cases (still listed,
missing, empty list, null list, nothing paired). `make jstest`: conns 50
assertions pass, all suites pass.

Live (scratch catway `--auth password`, headless Chrome via `cdp.mjs`, script
in the scratchpad): log in, open the dialog, type "Fold", **pair a new
device**, redeem the code with `POST /login` (`Accept: application/json`,
`device=Fold`) as cats-mobile does, see "✓ paired: Fold" with 2 grants listed,
then `catctl revoke-device-grant <id>`. The pairing panel was hidden 938 ms
later and the list showed 1 grant (screenshot checked).

Quirk seen: the first run's wait for "✓ paired" timed out after 6 s, while
the second (with a 3 s pause first) saw it. The census row said "in
background", so the headless page probably reported `document.hidden` at
first, and `pollGrants` skips hidden ticks. Not chased: it is a property of
headless Chrome, and the poll is meant to skip hidden pages.

## Left for the user

Quit and reopen Cats.app to run `f3f3fbd` (both earlier fixes). `5c2c060`
needs another `make macapp` and relaunch. The checks with the phone are N-095.

## Next

Closed: None. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: N-095 (adds the "✓ paired" retraction, `5c2c060`, and
records that the first attempt ran on the pre-fix `74937a0` app). Full list:
`ai_docs/todo/next-list.md`.
