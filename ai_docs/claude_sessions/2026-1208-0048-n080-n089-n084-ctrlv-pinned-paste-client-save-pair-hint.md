# Session: ctrl+v reads with the locale pinned, Cats Client keeps its window layout, the pair hint names the scanner (N-080, N-089, N-084)

- Session id: `97383948-edc8-4755-84d6-91e39eb9ad78`
- Date: 2026-12-08
- Branch: `main` (cats, cats-todo)
- Context: `/work-next-list` over the whole Open section. This doc covers
  its first three items; the docs pair (N-086, N-088) follows in the next
  doc of the same run.
- Commits:
  - cats-todo `a5be74c` fix(paste): ctrl+v reads the clipboard with the
    locale pinned
  - cats `26b2475` Next list: close N-080
  - cats `1e202c3` Cats Client: a connect no longer restores the launch-time
    window layout (N-089)
  - cats `9c0218b` catctl pair: the hint names the cats app's own scanner
    (N-084)

## Triage

Doable: N-080, N-089, N-084, N-086, N-088. Everything else needs the user:

| ID | Why skipped |
|---|---|
| N-001, N-013, N-014, N-054, N-068, N-069, N-070, N-071, N-072, N-073, N-085 | hand checks in Cats.app or Cats Client.app (GUI, a real IME, quitting the app, or killing its cathost, which ends this session) |
| N-012 | needs a second machine running Linux |
| N-056 | real claude sessions in a live pane, read over the live socket |
| N-062 | restarting the user's live gonotes server, plus a UI check |
| N-077 | Gemini CLI is not installed here |

## N-080: cats-todo ctrl+v (`a5be74c`)

Every bubbles textinput and textarea binds ctrl+v (`KeyMap.Paste`) to its own
`Paste` command, which is atotto's bare `pbpaste` with the inherited
environment. With no UTF-8 locale, pbpaste answers in MacRoman. The ⌘V chord
already went through `readClipboardText` and its pinned locale; ctrl+v did not.

The catch is that ctrl+v means different things on different screens: the
prompt view on the list, an image capture in the attachment editor, and
whatever a menu or pad on top decides. So the conversion was not put up front
in `Update`. It sits at each place a stage hands a key to its field:

```
ctrl+v ─► stage handler ─► claimed? (list view, image capture, menu, pad)
               │ not claimed
               ▼
        pasteKey(msg) ─► readClipboardText (locale pinned)
               ▼
        tea.PasteMsg{text} ─► field.Update   (the bracketed-paste road)
```

- New `pastekey.go`: `newTextInput`/`newTextArea` switch the library's binding
  off, and every constructor in the package now goes through them (13 sites).
  `pasteKey` turns a ctrl+v keypress into a `tea.PasteMsg`, or drops it when
  there is nothing to paste, which is what the library did with a failed read.
- Applied in `fuzzyList.editQuery` (every picker's query, the file picker
  through it), the flag and Next-move note pads, the peer host prompt, the
  schedule, session and attachment boxes, and the batch composer's settings
  field.
- The form treats ctrl+v as one more spelling of the ⌘V chord
  (`promptPasteChord` and the case in `updateForm`). That gives it the
  selection replacement, column-mode carets and the line cap for free.
- Off macOS, `readClipboardText` now reads through atotto (xclip, xsel,
  wl-paste), the reader ctrl+v used before, so Linux keeps its ctrl+v. With
  none installed or no display, it answers "no local pasteboard", so the form
  still falls back to OSC 52. Minor decision: the ⌘V chord on Linux now tries
  the local clipboard before asking the terminal. atotto moved from indirect to
  a direct require in go.mod.
- README's copy/paste section says all of that.

Tests: `TestEveryTextFieldIsBuiltWithoutLibraryPaste` parses the package's
source and fails on a bare `textinput.New`/`textarea.New` outside the helpers
(checked by putting one back in `nextmove.go`).
`TestCtrlVPastesThroughThePinnedReader` drives ctrl+v into the form title and
prompt, the target picker's query, the host prompt and the flag pad, and wants
the text there synchronously, which the library's async command never gives
(checked by taking `pasteKey` out of `editQuery`). Also: ctrl+v on the list
still opens the view and never reads the clipboard, and an empty, failed or
unsupported read leaves a field alone. The attachment editor's text paste
isn't in the per-field test, because its ctrl+v first calls `clipboardOffer`,
an unstubbable osascript read of the real clipboard.

Live check, on a PTY driven from Python, with only `PATH`, `HOME` and `TERM`
set (no `LANG`/`LC_*`). The clipboard (empty beforehand) was loaded with
`smart “quotes” — café 🐱`. The keys were enter (add form), ctrl+v, tab, `x`
and shift+enter (save). Then the saved `todos.json` was read:

| Binary | Saved title |
|---|---|
| HEAD before the fix | `smart quotes  caf ??` (the item's exact mangling) |
| with the fix | `smart “quotes” — café 🐱` as exact UTF-8 bytes |

The clipboard was emptied again afterwards. `go test ./...` and `go vet` pass
in cats-todo. `gofmt -l` flags `listhover.go`, which this change didn't touch.

## N-089: `remoteRuntime.save` (`1e202c3`)

The premise held. `save` wrote `r.cfg` whole, including the `Windows` loaded at
launch, while `winManager.saveNow` kept the file's layout current without
touching `r.cfg`. `save` now re-reads the file and lays only `Mode`, `Remote`
and `Presets` over it, the way `applyAppSettings` lays its two fields.
`r.cfg.Windows` is deliberately not refreshed: nothing reads it after launch.
`TestRemoteSaveKeepsTheNewerWindowLayout` saves a layout, changes it on disk
behind the runtime's back, then connects (with a pin) and forgets through the
runtime. It fails on the old `save` with the launch layout back in the file.
Closed rather than moved to Validate: the bug was found by reading code, and
the test drives the real file round trip.

## N-084: `catctl pair` hint (`9c0218b`)

cats-mobile labels the button `Scan QR code` (`app/pair.go`). The hint now
reads "Scan it in the cats app (pair screen › Scan QR code) or with the phone's
camera, which opens the app. Or open this link on the device:" (a first wording
"Scan it with Scan QR code…" read badly in a rendered block and was changed).
The comment explains why the button is named exactly. `TestRenderPairing`
checks the hint carries "Scan QR code" and "camera". The same wording went into
auth-and-tls.md (Device pairing, and the LAN-listener how-to) and the
`catctl pair` entry in cli.md. The item's "around line 389" had drifted; the
matching passage is the LAN-listener how-to near line 429.

`make build test vet` passes after each cats commit. mkdocs is not installed
here, so the docs build was not run.

## Left for the user

- **Cut a cats-todo release** carrying `a5be74c`. The installed plugin is
  v0.49.0, which still has the old ctrl+v. Until then, the fix is only on
  cats-todo's main.

## Next

Closed: N-080, N-089, N-084. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
