# The web UI (`cmd/catway/web/`)

The page catway serves is one self-contained document, embedded into the
binary at compile time. After any edit here: **rebuild and restart catway**.
A reload alone serves the old bytes.

## How it is assembled

- **Markup** is Go, built with `github.com/rohanthewiz/element`, in `web.go`,
  `sidebar.go`, `mainarea.go`, `chat.go`, `head.go` and `brand.go`. Use the
  element builder's class helpers where the code already does (the user's
  `/builder-use-class` skill). `web.Page()` stitches everything together.
  `renderPage` (`cmd/catway/page.go`) injects the resolved theme and the
  keybindings.
- **CSS** is `css/NN-*.css`, concatenated **in the order of `cssFiles`** in
  `assets.go`. The cascade relies on that order.
- **JS** is `js/NN-*.js`, concatenated in the order of `jsFiles` and wrapped in
  **one closure** `(() => { … })()`. Every function shares that scope. There are
  no modules and no exports, and that is deliberate (see the long note at the
  top of `assets.go`). Do not introduce `import`/`export` or a bundler.
- A new part file needs a line in `cssFiles`/`jsFiles` with a trailing comment
  saying what it holds. `TestAssetListsMatchDirectories` fails when the list
  and the directory drift apart, because an unlisted file is silently not served.
- `TestMarkupCarriesTheIdsTheFrontEndResolves` checks that every id the JS
  looks up exists in the Go markup. Add the element in Go when the JS starts
  resolving a new id.

## Where things are

| Area | JS part | CSS part |
|---|---|---|
| boot / WS connect | `01-bootstrap.js`, `44-boot.js` | |
| messages in, `sendCmd` / `sendCmdAwait` out | `19-messages.js` | |
| pane rendering (canvas) | `18-render.js`, `18-images.js` (pictures), `03-layout.js`, `04-borders.js` | `12-main.css`, `16-splits.css` |
| tab bar, workspaces sidebar | `07-workspaces.js`, `08-panelist.js` | `07-workspaces.css`, `10-panelist.css` |
| keys, ⌘-chord routing (`CMD_TO_PANE`) | `20-keys.js` | |
| mouse, URL click | `22-mouse.js` | |
| copy mode | `23-copymode.js` | |
| dialogs / modals | `25-modal.js`, `27-dialogs.js` | `17-modal.css`, `26-settings.css` |
| context menus | `28-ctxmenu.js` | `18-ctxmenu.css` |
| ⌘K palette | `31-palette.js` | `20-palette.css` |
| keybinding help | `32-help.js` | `22-help.css` |
| settings (⌘,) | `33-settings.js` | `26-settings.css` |
| toasts, banner / notifications | `34-banner.js`, `35-notify.js` | `15-toasts.css`, `23-banner.css` |
| plugins dialog | `30-plugins.js` | `21-plugins.css` |
| chat panel | `39-chat.js` | `14-chat.css` |
| runbooks / recorder | `40-record.js`, `41-runbooks.js` | `29-runbooks.css` |

`ls cmd/catway/web/js cmd/catway/web/css` shows the rest. The numeric prefix
is the load order.

## Tests: `make jstest`

`cmd/catway/web/jstest/*.test.mjs`, run by plain Node, no framework. Since
nothing is exported, `testutil.mjs` **lifts named functions out of the part
files** and evaluates them against stubs you supply:

```js
// from wsdot.test.mjs
import { loadFns, eq, report } from "./testutil.mjs";
const f = loadFns({
  files: ["07-workspaces.js"],          // part files to slice from
  names: ["gitDot", "gitSyncText"],     // top-level functions to lift
  env: { wsGit: new Map(), document: { createElement: () => ({ className: "", textContent: "", title: "" }) } },
});
eq(f.gitDot({ id: "w1", active: true }).textContent, "●", "the focused row keeps its filled dot");
report("wsdot");
```

`loadFns` also takes `stubs` (names bound to no-op functions), `consts`
(single-line consts lifted with their values) and `lets` (module state the
lifted code assigns to). Its JSDoc in `testutil.mjs` explains each one. Slicing
handles top-level `function NAME(` declarations only, and no regex literals in
a sliced body. A new test file is picked up by `make jstest` automatically.
To make logic testable, factor it into a named top-level function that takes
its inputs as arguments, as the existing tests' subjects are.

## Theme and colour

- Colours come from CSS custom properties. The source of truth is
  `internal/theme` (`builtin.go` palettes, `theme.go` derivation table).
  `css/01-theme.css`'s `:root` is only the fallback and mirrors `cats-green`.
- Never hard-code a colour in a part file. Use `var(--name, <fallback>)`.
- The canvas reads its colours back from CSS vars in `readThemeVars()`
  (`01-bootstrap.js`). Add a new canvas colour there too.
- Judge colours from a **headless** Chrome screenshot (`scripts/cdp.mjs` or
  `chrome --headless=new --screenshot`). The user's own Chrome force-darkens
  pages, so a claude-in-chrome screenshot shows inverted colours.

## UI conventions

- A trailing **`…`** on a label means a dialog, prompt or submenu comes before
  the action. Rows that act at once have none. Decide by what the click does,
  and keep the `…` when shortening a label.
- A new action usually gets three entry points: a context-menu row, a palette
  entry and a catctl verb. A browser-only action is the exception, and it
  should be one on purpose.
- Toasts: `toast(text)` is the four-second status line. A toast reporting a
  failed attempt (a `!ok` reply, a thrown error, a browser refusal) passes
  `{ ms: FAIL_TOAST_MS }` so it stays up long enough to read
  (`34-banner.js`). Validation refusals in an open dialog stay at four
  seconds.
- ⌘-chords: cats keeps most ⌘ chords for itself. `CMD_TO_PANE` in `20-keys.js`
  is the curated set handed down to kitty-protocol panes. Read the comments
  there before adding a binding.
- In Cats.app, the page runs in a WKWebView whose clipboard and link-opening
  go through the catapp bridge (`cmd/catapp`), not the browser's APIs. A
  feature touching either needs checking in both, and the app half is a hand
  check for the user.
