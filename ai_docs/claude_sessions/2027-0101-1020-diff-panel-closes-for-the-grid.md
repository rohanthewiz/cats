# Session: claude's diff panel closes for the agent grid and comes back

- Session id: `58f892fc-30ba-45ae-9549-be706990e7cc`
- Date: 2027-01-01
- Branch: `main`
- Previous session: `2027-0101-0938-n118-branch-mark-on-the-phone.md`
- Ask: "If a session has the diff panel on, turn it off when we go to grid mode and back
  on when we go back to the individual session."

## 1. What changed

Commit `5eaf1eb`. The diff panel is Claude Code's own (`/diff`), drawn inside the pane; cats
has nothing by that name. The logic is `cmd/catway/diffpanel.go`, server side, so every way
on to the grid and off it goes through it.

| Direction | What catway does | When |
|---|---|---|
| into the grid | clicks the panel's `✕` | the tile shows the panel within 5 s of taking the tile, or of the tile changing size |
| back at the session | types `/diff` | a window shows the pane outside a grid, at 110 columns or more, with an empty prompt box on screen |

Hooks: `sizeWindowPanes` records which panes a grid sizes (`tileSized`), `syncDaemon` notes
the changes (`noteDiffTiles`), and every applied frame is a look at the screen
(`checkDiffPanel`). `sendTyped` and `drawnAt` say when a pane was last typed into and drawn.

## 2. What claude does (2.1.358)

Found with real claudes, since the docs do not say what an open panel does in a terminal
that shrinks:

- Under 110 columns it hides the panel and brings it back when there is room. At 110 and
  over it stays, so only wide tiles need anything.
- The `✕` closes it in about 20 ms: mid-turn, with a draft in the box (kept), and under a
  permission dialog (still unanswered). Nothing is added to the transcript.
- There is no button or bound key that opens it. `app:toggleReplTab` reaches only the older
  panel, with `cc-plugin-diff` disabled.
- `/diff` opens it mid-turn too, and adds "Diff panel shown" to the transcript.
- Opening and closing also save a preference for later sessions, in claude's plugin store.
- Header: `✕` on the top row, `/diff to close` under it, both at the right edge, down to
  110 columns.
- An empty prompt box may hold a suggestion: first character reversed, the rest faint.

## 3. Decisions

- **Closing and opening are different acts.** `/diff` both ways would have submitted drafts
  and answered questions on the way in.
- **Typed once, never retried.** It is a toggle, so a second one would close a slow first.
- **A draft delays the panel** until it is sent or cleared. Ctrl+S (claude's stash) was
  passed over: it would overwrite a prompt the user had already stashed.
- **A panel opened in a tile by the user stays**, through later resizes as well. So does one
  claude opens by itself on the grid, when it starts editing in a wide tile.
- **The window that sizes the pane decides**, so with a grid on one monitor and the session
  on another, the panel goes with the window used last.
- **Locked workspaces get no input**, in either direction.

## 4. Checked

- `make build test vet`, `make jstest` and the ghostty tests of `cmd/catway` pass. The new
  tests and the grid, viewer and frame ones pass under `-race`, twice.
- Eight mutants, run with `go test -overlay`, one per guard: all caught.
- **The race run found a real defect**, now fixed. The first version waited 400 ms after a
  key, and a claude slower than that to echo would have had `/diff` typed behind the
  character. It now waits 1.5 s, and for a screen drawn since the key.
- `make test-ghostty` failed once, on `TestGitSyncAnswersFromTheDaemonsFilesystem` (a 15 s
  read timeout in `internal/orchestration`), with three heavy jobs running at once. Alone,
  that test passed three times and its package once. Raised as N-121.

Live, on a scratch catway in headless Chrome at 1900 px, two claudes, one with the panel:

| Step | Seen |
|---|---|
| Three round trips with ⌘J | closed 12 to 546 ms, back 0.7 to 1.4 s; the other claude never got one |
| Left by a sidebar row | panel back |
| Back with a draft | no panel, draft intact; panel 1.9 s after it was cleared |
| Permission dialog up | closed, still asking; back at it nothing typed; panel back once answered |

Not checked: Cats.app, two windows at once, a claude on another machine, a light theme.
`mkdocs` is not installed here, so the docs build was not run.

## 5. Useful later

- **A real claude in any state, without an account.** Give it `CLAUDE_CONFIG_DIR` in the
  scratchpad, a made-up `ANTHROPIC_API_KEY` approved in that dir's `.claude.json`
  (`hasCompletedOnboarding`, `customApiKeyResponses`, the folder's `hasTrustDialogAccepted`,
  and the cached feature flags copied over), and `ANTHROPIC_BASE_URL` at a small node
  server. The server answers by words in the prompt: a slow stream, a Bash call that needs
  permission. The user's prompt is in the last message with role `user`; a `system` one
  follows it. `--permission-mode default` is needed, or auto mode answers the dialog.
- **Ask the PTY, not the browser**, when a click seems to be lost. Two clicks through a new
  Chrome profile went missing and looked like claude ignoring them; raw SGR bytes over a
  PTY closed the panel every time.
- Closing your end of a PTY before `waitpid` matters: a claude with output nobody reads does
  not exit, and the wait hangs.
- `go test -overlay` runs a mutant without touching the tree.
- In tests, `pane.focus` does not bring a pane's tab forward. `agent.focus` does.
- Never search the claude binary (340 MB) with a wildcard regex. `mmap.find` takes a second.

## Left for the user

- Rebuild and reinstall Cats.app to get this, then N-120.

## Next

Closed: None. Declined: None. Raised: N-119, N-120, N-121.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
