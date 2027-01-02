# Session: make vt falls back to the Command Line Tools

- Session id: `3b45897e-d404-451b-9377-95c867dd0503`
- Date: 2027-01-01
- Branch: `main`
- Previous session: `2027-0101-1020-diff-panel-closes-for-the-grid.md`
- Ask: "make macapp", then "yes, fix the build script"

## 1. What happened

`make macapp` was refused by `vt-fresh`: the library dated from 2026-12-03, and the Kitty
graphics commit (`14ed62d`, 2026-12-29) had changed its source. So the guard was right, and
`VT_STALE_OK=1` would have shipped an app with the old library.

`make vt` then failed before compiling anything:

```
xcodebuild: error: SDK "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk" cannot be located.
xcrun: error: unable to lookup item 'SDKVersion' in SDK '...'
```

| Asked with Xcode selected | Answer |
|---|---|
| `xcrun --show-sdk-path` | the Command Line Tools' `MacOSX.sdk` |
| `xcrun --show-sdk-version` | fails: Xcode does not know that SDK |
| `xcrun --sdk macosx --show-sdk-version` | 27.3, Xcode's own SDK |
| `DEVELOPER_DIR=<CLT> xcrun --show-sdk-version` | 27.2 |

## 2. What changed

Commit `2e15671`, in `scripts/build-libghostty-vt.sh`. When the version lookup fails, the
script exports `DEVELOPER_DIR=/Library/Developer/CommandLineTools` for its own run and says
so. If that cannot answer either, it stops with the install command and what `xcrun` said.
The lookup moved to the top of the macOS step, before anything is written.

Docs: a section in `docs/reference/build-and-packaging.md` and an entry in
`docs/reference/troubleshooting.md`.

## 3. Decisions

- **Export `DEVELOPER_DIR`, not just borrow the version.** The path, the version and the
  `xcrun` calls Zig makes through the shim then come from one toolchain.
- **Not `--sdk macosx`.** It answers for Xcode's SDK, while the files and the sysroot cached
  in `.tools/` are the Command Line Tools'.
- **Only when the lookup fails**, so CI and Macs with one toolchain are unaffected.
- **No `xcode-select` change.** That is the user's setting, and machine-wide.

## 4. Checked

| Run | Result |
|---|---|
| `make vt` with `DEVELOPER_DIR` set by hand, before the fix | built; `make macapp` then passed |
| Plain `make vt`, Xcode selected | falls back to SDK 27.2, succeeds |
| `make vt`, Command Line Tools preselected | no fallback message, succeeds |
| Script with a stub `xcrun` that always fails | clear error, exit 1 |
| `make vt-fresh` afterwards | passes |

The two `make vt` runs after the fix reused Zig's cache, so they tested the lookup and not a
compile from scratch. No Go code changed and no Go tests were run. `mkdocs` is not installed
here, so the docs build was not run.

**Installed:** `/Applications/Cats.app` at `v0.5.0-138-g748476b`, and `catway`, `cathost` and
`catctl` in `~/bin` from the same build. The app was not launched.

## 5. Useful later

- The build script is one of the `vt-fresh` inputs, so editing it marks the library stale
  until the next `make vt`, which is quick when cached.
- A stub `xcrun` first on `PATH` tests the script's failure path safely: it exits before it
  writes to `.tools/`.

## Left for the user

- Quit and reopen Cats.app to run the new build. The pictures in N-109 also need a restarted
  cathost, which ends the shells it holds.
- The Cats.app halves of N-109, N-117 and N-120 were waiting on this install.

## Next

Closed: None. Declined: None. Raised: N-122.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
