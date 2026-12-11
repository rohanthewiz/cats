# Session: agy (Antigravity CLI) panes list their prompts

- Session id: `43d18f79-03ea-4831-a942-3d5b75a01910`
- Date: 2026-12-10
- Branch: `main`
- Ask: "Can we get anti-gravity (agy) prompts now?" The screenshot was an agy
  pane in `~/projs/go/bytdb` whose **prompts ▾** chip said "cats cannot read
  agy's prompt history".
- Commits:
  - cats `7b4ede6` Prompts: agy panes list their prompts, traced by the lock
    agy holds (N-055)

## What agy keeps on disk

Everything lives under `~/.gemini/antigravity-cli/` (the desktop app has a
sibling `~/.gemini/antigravity/`, never a pane agent):

| Path | What it is |
|------|------------|
| `history.jsonl` | every submitted prompt, all conversations: `{"display","timestamp" (epoch ms),"workspace","conversationId","type"?}`; `type` is `slash_command` for recognised commands |
| `conversations/<id>.db` | the conversation itself, **SQLite** |
| `brain/<id>/…` | per-conversation scratch, messages, steps, sub-agents |
| `presence/<id>.lock` | empty file; the running agy holds it open (lsof: `74u`) for its current conversation |
| `settings.json` | `model` = the last model picked in any agy (global, not per conversation) |

Observed quirks, from shape-only dumps (no prompt text printed):

- A new conversation's first prompt is written **twice**: once with no
  `conversationId` (before the conversation exists), then again with the id
  and the same timestamp. A few id-less records are commands typed before any
  conversation began (a slash command at launch).
- The conversation, and its presence lock, are created on the **first
  submit**, not at launch (live agy started 14:01:52, first prompt 14:05:21,
  lock 14:05:29).
- agy honours no state-dir override env var (none in `strings` of the
  binary), unlike `CLAUDE_CONFIG_DIR` / `COPILOT_HOME`.

## What changed

**catway reader** (`cmd/catway/agentprompts.go`): `agyPrompts` over
`history.jsonl`. With a traced session it filters on `conversationId`;
without one it pins the conversation of the newest record whose `workspace`
is the pane's cwd and reads that conversation only (matching claude and
copilot, which list one conversation, not the whole project). Id-less records
are skipped, which removes the duplicate opening prompt. Timestamps render as
RFC 3339 UTC with ms, the spelling claude uses.

**Resolver table** (`cmd/catway/agentmodel.go`): `"agy": {root: agyStateDir,
prompts: agyPrompts}`, with no `read` and no `blank`. A nil `read` is new:
`refreshAgentModel` and `chatModelResolver` (`chat.go`) now treat it as "no
model" instead of calling it. Model readout for agy was deliberately left
out: `settings.json`'s model is global, so a second agy pane would show the
wrong one.

**Host-side trace** (`internal/detect`):

- `ProcessOpenFiles(pid)`: libproc `PROC_PIDLISTFDS` + `proc_pidfdinfo
  (PROC_PIDFDVNODEPATHINFO)` on darwin, `/proc/<pid>/fd` readlinks on linux,
  nil elsewhere.
- `agySession` in `sessionProbes`: finds `…/antigravity-cli/presence/<id>.lock`
  among the pid's open files. It matches on the last two directory names
  rather than a `$HOME`-derived root, because the kernel reports paths with
  symlinks resolved. Two distinct locks → no answer rather than a guess.
  `StartedAt` stays zero (the conversation starts at the first prompt, not
  with the process), so `AgentSessionBegan` uses first-seen time.
- No orchestration protocol change: it rides the existing
  `pane_agent_session` event.

**Docs:** `control-api.md` (Agent prompt history: agy source, trace, the
fresh-agy limit, no model), `cli.md`, `agent-detection.md` (detected channel
row, agy traced but modelless), `orchestration-seam.md`
(`pane_agent_session`).

## Verified

- `make check` (fmt, vet, build, build-pinned, test, jstest, vet-ghostty,
  race-ghostty): pass.
- New tests: `TestAgySessionFromPresenceLock` (matching table),
  `TestProcessOpenFilesListsAHeldFile` and
  `TestAgentSessionIDTracesAgyByHeldLock` (darwin/linux, the test process
  holds a real lock), `TestLastAgyPromptsByCwd`,
  `TestLastAgyPromptsBySession`, `TestPanePromptsReadsAgyHistory` (orch end to
  end, incl. no nil-read panic and no model).
- Read-only against the live agy in the bytdb pane, via throwaway test files
  removed afterwards: the probe named conversation `f8656e8a…` in ~1.2 ms over
  89 open files; the reader returned that conversation's 3 prompts by session
  and by cwd. Only counts, lengths and timestamps were printed.
- Not run: `mkdocs build --strict` (mkdocs not installed here). Not seen in
  the UI: needs a rebuilt Cats.app (N-091).

## Left for the user

`make macapp`, then quit and reopen Cats.app. The relaunch also brings up a
new cathost, which is where the probe lives. Until then, a catway-only
restart would give the cwd fallback without the trace. Then run N-091.

## Next

Closed: None. Declined: None. Raised: N-091. Deferred: None. Promoted: None.
Moved: None. Updated: N-055. Full list: `ai_docs/todo/next-list.md`.
