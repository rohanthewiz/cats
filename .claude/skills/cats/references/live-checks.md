# Checking a change live

Unit tests prove the logic. A live check proves that the change reaches a
person: the command routes, the broadcast redraws the tab bar, and the hover
card appears after the dwell. Many Validate items in the Next list have a
browser half that can be run unattended this way. Only the Cats.app half
(WKWebView, the catapp clipboard and link bridge, relaunch) needs the user.

**Never use the live instance for this.** The session is running inside it
(see SKILL.md). Everything below runs on a scratch cathost and catway.

## 1. Start a scratch instance

```bash
SKILL=.claude/skills/cats/scripts
S=<scratchpad>/sc                       # any dir; the scratchpad is ideal
$SKILL/scratch-cats.sh up "$S" 8532     # builds into $S/bin, starts both daemons
eval "$($SKILL/scratch-cats.sh env "$S")"   # this shell's catctl → scratch
catctl panes
```

What `up` gives you:
- Binaries built from the working tree into `$S/bin`, with `-tags ghostty`.
  The repo's `bin/` is untouched. `up` refuses to run while its daemons are
  already up, so do `down`/`up` to pick up a code change. The cathost restarts
  too, since nothing in a scratch session is worth adopting.
- `cathost -persistent -idle-timeout 0 -manifest-update=false` and `catway
  --auth none --persist=false --hook-socket none` on `127.0.0.1:<port>`.
- XDG dirs, `CATS_PLUGINS_DIR`, `CATS_BIN_DIR`, `CATS_CONFIG` and worktrees,
  all inside `$S`. `CATS_NO_DEFAULT_PLUGINS=1`, so there is no background
  cats-todo clone.
- `$S/config.json` is a minimal config (catway refuses a missing one). Add keys
  to it to test config behaviour, such as `"panes": {"autoclose_exited": "30s"}`.
- Logs in `$S/cathost.log` and `$S/catway.log`. Read them when something does
  not appear.
- The bash `eval` runs in **one** shell. Each Bash tool call is a new shell,
  so chain the `eval` and the catctl calls in a single command, or repeat the
  `eval`.

Stop it with `$SKILL/scratch-cats.sh down "$S"`. That stops only the two PIDs
`up` recorded. Do this before ending the session.

## 2. Drive it from catctl

```bash
catctl new-ws demo                 # a second workspace
catctl split h 1                   # split pane 1
catctl run 1 'echo hello'          # type + Enter
catctl send 1 'exit'               # type only (staged)
catctl wait 1 'hello' 10           # block until output matches
catctl capture 1                   # prints JSON {"text": …}, not plain text
catctl workspaces                  # JSON state; check fields like asleep, pinned
catctl tab.pin --params '{"num":1,"pinned":true}'   # raw form of any §7 command
```

`catctl help [verb]` and `catctl commands` list the vocabulary.

## 3. Drive the browser with real input

`scripts/cdp.mjs` launches a private headless Chrome and returns a small page
API. Write a throwaway driver in the scratchpad:

```js
// <scratchpad>/drv/check.mjs
import { openPage } from "/abs/path/to/repo/.claude/skills/cats/scripts/cdp.mjs";
const S = "<scratchpad>/sc";
const p = await openPage("http://127.0.0.1:8532/", { dir: `${S}/chrome`, width: 1200, height: 700 });
try {
  await p.waitFor("document.querySelector('#panes canvas, #panes .pane') !== null", 15000);
  const [x, y] = await p.center("#panes");
  await p.click(x, y);                                   // focus the pane
  for (const ch of "echo cdp-ok") await p.key(ch, { text: ch, code: ch === " " ? "Space" : undefined });
  await p.key("Enter", { text: "\r" });
  await p.move(...(await p.center(".build-badge")));     // hover the build badge…
  await new Promise((r) => setTimeout(r, 700));          // …past the card's dwell
  console.log(await p.eval("getComputedStyle(document.querySelector('#panetip')).display"));
  await p.shot(`${S}/after.png`);                        // then Read the PNG
} finally { await p.close(); }
```

```bash
node <scratchpad>/drv/check.mjs
```

- `p.click(x, y, { modifiers: p.MOD.meta })` is a ⌘-click (the bits are alt 1,
  ctrl 2, meta 4, shift 8). `p.key("k", { modifiers: p.MOD.meta })` is ⌘K.
- `p.eval(expr)` returns JSON values. `p.waitFor(expr)` polls until truthy.
  Prefer either to fixed sleeps, except for a deliberate dwell or debounce
  that is itself the thing being tested.
- `p.send(method, params)` is raw CDP, for anything the helpers do not cover.
- Open a specific workspace with `/?ws=w2`.
- Confirm keyboard effects from the server side: `catctl capture <pane>` shows
  what the PTY actually received.
- Screenshots come from headless Chrome, so colours are true. The user's
  Chrome force-darkens pages. Look at the PNG with Read and describe what it
  shows, rather than asserting from the DOM alone.

Limits: CDP cannot produce macOS's Ctrl-click → right-click translation, and
nothing here exercises the WKWebView or the catapp bridge. Those are hand
checks for the user in a rebuilt Cats.app.

## 4. Recording the result

In the session doc, record what was run and what was seen: the commands, the
observed values (a small table works well for timing or state sequences), and
a screenshot description. Then move or close the Next-list item according to
its Conventions. A check that finds a defect raises a new Open item. One that
passes only the browser half stays in Validate, with the Cats.app half
spelled out for the user.

## Gotchas

- `bind: invalid argument` means the socket path is over macOS's 104-byte
  `sun_path`. `scratch-cats.sh` falls back to relative socket names for long
  dirs, and in that mode in-pane catctl only works from a pane whose cwd is
  `$S`. Use a shorter `$S` to avoid it.
- `FATAL … config file … not found` means `CATS_CONFIG` names a missing file.
- Inside scratch panes the shell is the user's own (their real `HOME` and
  rc files), so prompts and aliases look like theirs. That is expected.
- The USAGE sidebar reads the user's real agent usage files, read-only.
- A web edit needs a scratch `down`/`up`, because the page is embedded.
