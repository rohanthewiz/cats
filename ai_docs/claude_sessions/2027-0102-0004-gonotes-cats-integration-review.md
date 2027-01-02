# Session: GoNotes inside cats, reviewed; old builds replaced; `pane.last_reply`

- Session id: `80ec6615-5ec3-4852-a8af-55bd3d093a98`
- Date: 2027-01-02 (the review began the evening before)
- Repos: gonotes (`master`), cats (`main`)
- The same doc is saved in both repos under this stem, because both Next lists
  cite it.

## 1. The asks

1. "Where are we with GoNotes integration into cats, and what opportunities are
   we missing there?"
2. "Create a plan as Next list items then start on the apps replacements and
   adding the last-reply command in cats."

## 2. The review

What exists: all nine phases of `ai_docs/cats-gonotes-intg.md` (August),
plus two ways in added since: cats-todo's "Send to notes" (the `cats-note v1`
paste envelope, gonotes `tui/intake.go`) and ced's "Send to GoNotes" (HTTP, its
`internal/gonotes`).

What the review found, with how each was established:

| Finding | How |
|---|---|
| `ctrl+g` gets one screen of a fullscreen Claude | six live panes each returned 62 lines for 200 lines and for the whole buffer; a shell pane returned all 159 |
| The picker's rows look alike, and it offers ced and dbc | `cats.PaneInfo` decodes `title` and `cwd` and nothing draws them; `plugin_type` is not mirrored |
| `~/bin/gonotes` and `GoNotes.app` were 101 commits old, on a bytdb with no file lock | `go version -m`; `which -a gonotes` puts `~/bin` before `~/.cats/bin` |
| Only `$EDITOR` sessions are reported to cats | `cs.working` has one caller, `askingNow` has none |
| `PaneSendInput` and `ChatSend` have no caller | grep; comments describe an outbound half that isn't there |
| cats does nothing with a `notes_mgr` pane but classify it | grep for `PluginTypeNotesMgr` |
| The gonotes skill is only in the gonotes repo | nothing in `~/.claude/skills` |
| GoNotes was not in use here | no pane of it among 79, no server, database files last written 2026-10-11 |

Settled along the way: the plan's open question, whether Bubble Tea's kitty
*set* form registers with cats, is answered yes. cats' N-113 check had ⌘F reach
gonotes, and cats forwards ⌘ only to a pane that registered.

Left out on purpose: notes in cats peer sync (GoNotes has its own sync), and
saving every agent reply automatically (it would bury the chosen ones).

## 3. What changed

| Item | Where | Commit |
|---|---|---|
| The plan: 12 items in gonotes, 4 here | both `ai_docs/todo/next-list.md` | with this doc |
| gonotes N-095: old builds replaced | this machine only | none |
| cats N-123: `pane.last_reply`, `catctl reply [pane]` | `cmd/catway/agentreply.go`, `wire/vocab.go`, dispatcher, catctl, docs | cats `f5f4d05` |

### The builds

`GoNotes.app` came from `mac-install.sh`. `~/bin/gonotes` was built from a clean
clone with `scripts/stamp.sh` and put in place by rename. Both are `a013929` on
bytdb v0.21.2. Each served empty scratch data and refused a second open of it.
The real notes were not opened.

### What counts as the last reply

Claude records each content block on its own line, so an answer has to be picked
out of a turn:

    user       prompt
    assistant  text         a remark ("Let me look")
    assistant  tool_use
    user       tool_result
    assistant  text         ◀── the answer: text after the last tool call

- Read backwards. A turn whose newest record is a tool call has no answer yet, so
  the turn before is used. `prompt` in the result says which question it was.
- Order decides, not `stop_reason`, which older transcripts leave null. A
  `stop_reason` of `tool_use` only adds the case where the call is not written yet.
- Any user record that is not a tool result ends a reply, so an answer to a
  background task is not joined to the one before it.
- Skipped: API errors, `<synthetic>` messages, sub-agents. Kept: what was written
  before an Esc.
- Never shortened, unlike the other history commands. `prompt` is capped.
- The obvious weakness is an answer followed by one more tool call and "Done.".
  Measured rather than assumed: 0 of 508 finished turns.

## 4. Checked

| Check | Result |
|---|---|
| `make fmt-check vet build-pinned test jstest` in cats | pass |
| `make vet-ghostty race-ghostty` with `VT_STALE_OK=1` | 44 packages pass |
| The reader over 153 real transcripts (counts only) | 149 answers, all with prompt and time; the other 4 hold no assistant text; slowest 0.12 s |
| Scratch cats, this conversation mid-turn | the previous answer, whole, by session id and by folder |

Not checked: Cats.app itself, and a real fullscreen Claude running in a pane that
has the new command. The scratch pane was told it held claude over the hook socket.

## 5. Useful later

- `catctl` prints JSON, so counting lines of `catctl capture` counts the wrapper.
  Use `catctl --json … | jq -r .data.text`.
- Over the hook socket, only an agent's official source (`cats:claude`) can name a
  session. Any other source's id is dropped and the reply is still `ok`.
- The `vt-fresh` guard has stopped every ghostty make target since cats `2e15671`
  touched the vt build script. `make vt` clears it.

## Left for the user

- Cats.app needs a rebuild and restart before it has `pane.last_reply`.
- `~/bin/gonotes` is a copy, so it will fall behind the plugin's build again. A
  link to `~/.cats/bin/gonotes` would end that.
- gonotes N-103 needs a decision: it reverses N-036.

## Next

Closed: N-123. Declined: None. Raised: N-123, N-124, N-125, N-126.
Deferred: None (N-126 was raised straight into Roadmap). Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
(gonotes: closed N-095, raised N-095 to N-106, in its own list.)
