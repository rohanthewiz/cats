# Session: ⌘F over ced or cats-todo is the app's, and cats-todo gets a find

- Session id: `9f7f6383-b672-49ae-a37a-e2083b0dc87a`
- Date: 2026-12-29
- Branch: `main`
- Previous session: `2026-1226-1817-scrollback-seven-megabytes.md`
  (continues `2026-1226-1348-find-in-pane.md`)
- Asks: "Only search the pane when a terminal is active in the pane. If a ced or
  cats-todo instance is running pass CMD+F to the running app in the pane", then
  "commit and push here then Add a find on cats-todo so CMD+F is handled".
- Commits:
  - cats `c8a02ad` Find in a pane: ⌘F over ced or cats-todo is the app's
  - cats-todo: **written and tested, not committed** (see section 3)

## 1. The cause

The find bar already meant to leave an app's ⌘F alone, but it asked whether cats
knew the pane as an *agent*. ced reports itself over the hook socket as agent
`"ced"`, which is how `pane.open_file` finds it, so ⌘F in ced opened cats' bar and
never reached ced.

## 2. What cats does now

The server's agents rollup already splits AGENTS from PLUGINS, so the page goes by
that (`toolPanes`, `17-agentlist.js`) instead of the label.

`appHasFind(p)` (`23-find.js`) is true for a live pane on the alternate screen, with
the kitty protocol on, that is a tool pane or has no agent. Over one:

| | |
|---|---|
| ⌘F | goes down as `super+f` (the existing `CMD_TO_PANE` road) |
| Ctrl+Alt+F | sent as the same `super+f`; it used to open the bar over everything |
| **find…** / **find in pane…** | left out of the pane menu and the palette |
| a bar already open | closes when a tool starts in that pane (`yieldFind`) |

Two consequences worth knowing:

- A shell that asks for the kitty protocol at its prompt (fish) is on the main
  screen, so ⌘F searches it now.
- `less` and `vim` never ask for the protocol and cannot be sent the chord, so the
  bar still opens over them.

## 3. cats-todo's find (`~/projs/go/cats-todo`, uncommitted)

⌘F reached cats-todo and nothing on screen changed, so it needed something to
answer with. New `promptfind.go` and `promptfind_test.go`, hooks in `ui.go`,
`promptsel.go`, `promptmenu.go`, `nextlist.go`, `batches.go` and
`batchcompose.go`, a **Find** section in its README, and its dev skill's file map
and key table.

- **Prompt editor and read-only view:** a find bar. Enter / ⌘G next, Shift+Enter /
  ⇧⌘G previous, Esc closes and, in the editor, leaves the match selected.
- **Prompt list, Next List, Batches page, batch composer:** typing already filters,
  so ⌘F puts the keys in the query box and says so.
- **Without ⌘:** a **⌕ Find…** row on the editor's context menu, and `/` in the
  view. `ctrl+f` stays caret-forward in fields and freeze on the list.
- The drop, import, export and file pickers show nothing for ⌘F. Their query box
  already has the keys, and they have no message line.

Decisions:

- **The bar uses a line each screen already draws** (the "Prompt" label's line, the
  view's blank under the heading). The form's clicks are hit-tested against
  constant rows, so an added line would have moved every button.
- **Matches are found again from the text on every use.** Only the query and the
  current match's rune offset are kept, so no edit can leave a stale list behind.
- **Literal, any-case, loose whitespace**: the rule of cats' own `findPattern`, not
  the lists' fuzzy filter.
- **A key the bar has no use for closes it on the match and then does its job**, so
  ⌘S saves without an Esc first. The spellings of newline are the exception: one
  let through would have replaced the match just selected.

Bug found by its tests and fixed: after a resize the textarea scrolls against the
text as last drawn, at the old wrap, so a match could stay below the fold.
`revealPromptSpan` draws once before the final placement.

## 4. Checked

| Check | Result |
|---|---|
| cats `make jstest`, `make test-ghostty`, `make build test vet` | pass |
| cats `mkdocs build` | not run, `mkdocs` is not installed here |
| cats-todo, all 951 tests and `go vet ./...` | pass |

Live, on a scratch cathost + catway with real key input in headless Chrome:

| Pane | ⌘F and Ctrl+Alt+F |
|---|---|
| shell, `less`, a stand-in full-screen agent | cats' bar |
| ced | ced's own "Find all in file"; no cats bar, no **find…** in the menu |
| cats-todo | its find bar in the editor and the view, its note on the list |
| the same pane once cats-todo quits | cats' bar again |

Not tried live: Cats.app itself, dbc, gonotes, roman, Neovim, fish; in cats-todo,
the Next List, Batches page and composer (the Next List has a test, the other two
do not).

A trap for the next live check: copying a new build over a binary that is still
running gets the next launch killed by macOS (`zsh: killed`), because the signature
no longer matches. Copy to a new name and `mv` it into place.

## 5. Found on the way

`markFocusedAgent` compares a string with a number, so a focus move takes the
highlight off the AGENTS and PLUGINS row instead of moving it (N-105). Found by
reading, not seen on screen, and not fixed here.

## Left for the user

- cats: `make macapp`, then quit and reopen Cats.app. Quitting ends any session
  running inside it.
- cats-todo: commit and push it, tagged if it is to be a release (a new
  capability, so v0.51.0 by its own rule). The installed copy is a git clone, so
  it then needs `catctl plugin update`.
- Then N-104.

## Next

Closed: None. Declined: None. Raised: N-105. Deferred: None. Promoted: None.
Moved: None. Updated: N-104. Full list: `ai_docs/todo/next-list.md`.
