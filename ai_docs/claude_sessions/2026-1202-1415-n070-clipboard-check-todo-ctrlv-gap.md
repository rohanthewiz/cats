# 2026-12-02 14:15 — N-070: Cats.app rebuilt, catway half passes, cats-todo Ctrl+V gap found

Session: `b3f0baad-0517-4e61-bade-15d91bf785c9`

## Request

Work N-070 (Validate). The ⌘V "clipboard has no text" fix (cats `c727a48`,
cats-todo `cfce052`) still had to be checked in a rebuilt, reinstalled
Cats.app: ⌘V of `smart “quotes” — café 🐱` into a pane, copy out of a pane
into another app, and Ctrl+V into a rebuilt cats-todo with no `�`.

## Constraint

This session runs inside the live Cats.app: claude → zsh → `cathost
-persistent` → `catapp`, from `dist/Cats.app`, built 2026-11-08 before the
fix. Quitting and relaunching the app to run the hand checks would have ended
the session. So the work was: build and install, check every part that does
not need the WKWebView, and leave the relaunch and the GUI checks to the user.

## What was done

### 1. `make macapp`, and a version-stamp defect it exposed

The first `make macapp` installed Cats.app as version
`buildbadge/v0.1.0-5-g0afce80`. `VERSION := git describe --tags --always
--dirty` picked the newest reachable tag, which is now the Go submodule tag
`buildbadge/v0.1.0` from N-063, not `v0.5.0`. Effects:

- Info.plist's `CFBundleVersion` and `CFBundleShortVersionString` named a
  module's version.
- `DIST := dist/cats_$(VERSION)_…` would have put `make dist`'s tarball in a
  `dist/cats_buildbadge/` subdirectory.
- `scripts/release-notes.sh` finds the previous tag with `git describe --tags
  --abbrev=0 "$tag^"`. The next release's notes would have compared against
  `buildbadge/v0.1.0`.

Fix (`24307d1`): both callers now pass `--match 'v[0-9]*'`. The tag-push
release trigger (`tags: ["v*"]`) never matched `buildbadge/…`, so CI was not
affected. The rebuild installed `/Applications/Cats.app` and `~/bin`'s three
daemons as `v0.5.0-52-g24307d1`. That build contains `c727a48` (N-070) and
`41c7243` (N-071). The running app is untouched until it is relaunched (see
the Makefile's note on swapping a live bundle).

### 2. catway clipboard read, live, with no locale: passed

`scratchpad/start-live.sh` starts a scratch cathost and catway from the fresh
`bin/` under `env -i` (HOME, a minimal PATH, isolated XDG/plugins/config), the
environment launchd gives an app. `ps -E` showed no `LANG`/`LC_*` on catway.
The user's clipboard text was saved byte-exact first and restored afterward,
which `cmp` confirmed.

- Control, raw `env -i pbpaste`: `smart d2 quotes d3 20 d1 caf 8e 20 3f 3f`,
  MacRoman and `??` for the emoji. The bug still reproduces at the OS level.
- `catctl clipboard` against the rebuilt catway: the exact UTF-8 bytes.

This covers `clipboard.UTF8Env` on the darwin pbpaste reader. The app bridge
(`catappClipRead`/`catappClipWrite`) needs the WKWebView, so it stays a hand
check. Its unit tests (`TestValidUTF8*`, plus `TestPasteboardRoundTrips…` and
`TestHydrateLocale…`) were rerun and pass.

### 3. cats-todo plugin updated to v0.49.0

`catctl plugin list` showed the installed plugin at v0.48.0 (2026-11-06),
which predates `cfce052` (2026-11-12). The first release with it is v0.49.0,
whose tag is pushed but has no GitHub release. `catctl plugin update
rohanthewiz.cats-todo` moved it to `347857d`, and the binary reports `0.49.0`.
The plugin checkout is shallow, so `merge-base --is-ancestor cfce052` cannot
answer there. The source has `pasteboardEnv()` on both pbcopy and pbpaste.
The other three plugins have updates waiting (ced, dbc, gonotes), but they
were left alone.

### 4. cats-todo Ctrl+V: a gap (N-080)

Reading the paste path showed Ctrl+V is not intercepted in the form's title
or prompt. The image-path input falls through on text. In both cases the key
reaches bubbles v2's `textinput`/`textarea` `KeyMap.Paste` (`ctrl+v`). Its
`Paste()` calls `atotto/clipboard.ReadAll()`, which on darwin is
`exec.Command("pbpaste")` with no `Env`. `pasteboardEnv` covers only
cats-todo's own pbcopy and `readClipboardText`, which the `super+v`/`meta+v`
chord (`pasteFormClipboard`) uses.

Measured end to end with `scratchpad/todo-paste.sh`. It runs the rebuilt
cats-todo `--global` in a scratch catway pane with `XDG_CONFIG_HOME` in
scratch, so the user's todos are untouched. It presses ctrl+a to open the add
form, then ctrl+v, then captures the pane:

| case | path | title field |
|---|---|---|
| A: no locale, Ctrl+V | bubbles → atotto → bare pbpaste | `smart quotes  caf ??` |
| B: `LANG=en_US.UTF-8`, Ctrl+V | same, inherits the locale | exact |
| C: no locale, ⌘V chord (`meta+v`) | `readClipboardText`, pinned | exact |

The bad bytes are dropped silently (no `�`), so the item's "check that no
`�` appears" would not have caught case A. Inside the rebuilt Cats.app, case
B is what panes get (N-071's `hydrateLocale`), so the hand check should pass
there, but through the pane locale, not through cats-todo's pin. Raised as
N-080 with a proposed fix: disable `KeyMap.Paste` on cats-todo's inputs, and
route ctrl+v through `readClipboardText` → `tea.PasteMsg`, as the chord
already does.

## Left for the user

Quit the running Cats.app, which ends any session running in it, this one
included. Open `/Applications/Cats.app` from Finder or the Dock, not from a
terminal. Then:

- N-070: ⌘V `smart “quotes” — café 🐱` from a browser into a pane. Copy it out
  of a pane into another app. Ctrl+V it into a cats-todo title.
- N-071 (same relaunch): `echo $LANG`, `locale charmap` → `UTF-8`, an `ls`
  that shows `café` whole, one Backspace deletes `é`, and the `locale` line in
  `~/Library/Application Support/cats/boot.log`.
- N-001's "needs a new catway" sub-checks can use this build too.

## Files

- `Makefile`: `VERSION` `--match 'v[0-9]*'`, with a comment explaining why.
- `scripts/release-notes.sh`: same for `prev`.
- `ai_docs/todo/next-list.md`: N-070 updated, N-080 raised, Next ID → N-081.

## Next

Closed: None. Declined: None. Raised: N-080. Deferred: None.
Promoted: None. Moved: None. Updated: N-070.
Full list: `ai_docs/todo/next-list.md`.
