# USAGE gets a GEMINI group: token spend read off gemini's session logs

Session: `21d80694-e7d2-4bea-ab29-c50d84d1d148`

## Ask

The user said: "Add support for Gemini model usage".

This was read as the sidebar's USAGE section, the third provider group after
CLAUDE and COPILOT. `2026-0803-2159-usage-provider-subsections` left it open:
"codex and gemini both have state trees here and neither is read". The per-pane
model label for gemini panes is a different feature, and it is still N-055.

## Ground truth: gemini-cli's own source, not a local tree

Gemini CLI is not installed on this machine (`~/.gemini` does not exist,
`gemini` is not on PATH), so there was no real tree to measure, unlike the
copilot session. The format was taken from gemini-cli `main`. A subagent read
`chatRecordingService.ts`, `chatRecordingTypes.ts`, `config/storage.ts` and
`utils/paths.ts`, and the load-bearing parts were then re-read directly
(downloaded to the scratchpad and grepped):

- **Layout.** `<runtime>/tmp/<project>/chats/session-<UTC minute>-<id8>.jsonl`.
  Sub-agents go in `chats/<parent session id>/<id>.jsonl`. `<runtime>` is
  `~/.gemini`, or `~/.cache/.gemini` under macOS Seatbelt
  (`SANDBOX=sandbox-exec`). `GEMINI_CLI_HOME` stands in for `~` (gemini's
  `homedir()`), and `.gemini` is still appended to it. `<project>` is a slug
  of the basename on a current gemini (`projects.json` registry) and a sha256
  of the path on an older one. The glob covers both.
- **Append-only JSONL.** Line 1 is metadata. After it come whole
  `MessageRecord`s and `$set` / `$patch` / `$rewindTo` edits.
  `"type":"gemini"` records carry `model` and
  `tokens{input,output,cached,thoughts,tool,total}`.
- **The trap: one message, several lines.** `recordMessage` appends a reply,
  often with `tokens: null`. `recordMessageTokens` fills tokens only when
  `!lastMsg.tokens` and appends the whole message again. `recordToolCalls`
  appends it again on every tool result, tokens and all. Summing every line
  would count most turns 2-3 times.
- **Legacy `.json`.** One `ConversationRecord` document, rewritten whole by
  older gemini. Resuming it copies every message into a new `.jsonl` beside it
  and leaves the `.json` in place, so the two share message ids.

## Change: `cmd/catway/geminiusage.go` (new)

`geminiEstimator` is a sibling of `copilotEstimator`, and its bookkeeping is
`usageEstimator`'s: per-file offsets, per-minute buckets, and dedup keys
pruned to the week.

- **Count by id, first token-bearing line wins.** `fold` marks an id seen only
  after folding it, so a `tokens: null` line cannot shadow the later line that
  has the tokens. That matches gemini's own "last line per id" reader, because
  tokens are set once and never changed. The line gate is the raw bytes
  `"tokens":{`. It already drops the null lines, and the type/id checks after
  decoding reject a nested `"tokens"` inside a tool result.
- **The figure is `tokens.total`** (prompt + candidates + thoughts + tool
  prompt, with cached already inside prompt). That is the same quantity the
  claude estimate sums, so the two groups compare. When total is 0 the parts
  are summed, leaving `cached` out.
- **A tail read on first sight is safe here**, unlike copilot's cumulative
  AIU, because gemini's tokens are per call. It reuses `usageFirstReadCap` and
  the `+` suffix when capped.
- **Legacy `.json`** is re-read whole when its size+mtime stamp changes, up to
  32 MB. The per-id dedup makes a re-read and the `.json`/`.jsonl` pair
  idempotent. A document caught mid-rewrite fails to decode, stays unstamped,
  and is retried next poll.
- **Both runtime dirs are swept** (`geminiTempDirs`). A missing one costs a
  stat.
- **Presence**: the group appears when any `<runtime>/tmp` exists, and stays
  at zero once it does (copilot's rule). `ID:"gemini"` is the detect label.
  `Note:"tokens counted on this machine"`. Every row is `Pct:
  UsagePctUnknown` and no row is a headline, because neither window is what
  gemini runs out of. Its limits are per minute and per day, and are not on
  disk.
- **No network, no credential.** That is the same trade copilot made.

## Change: `readUsage` takes a list

The 2026-08-03 doc's "no provider registry" open point was that each provider
was another `readUsage` argument and another literal append. Now `runUsage`
builds `locals := []localUsage{copilot, gemini}` once, because their sweep
state has to survive between polls. `readUsage(claude, locals, cpu, back)`
loops over them. `localUsage` is just `group(now) (UsageGroup, bool)`. Claude
stays separate: it depends on the account read and the backoff, and it is
always drawn.

`wire/down.go`: comment only. `gemini` is now among the example group ids, and
"copilot and gemini report counts with no allowance". No wire change, so
cats-mobile needs no regeneration.

## Tests: `cmd/catway/geminiusage_test.go` (12, all pass)

The fixtures are gemini's real record shape: `toISOString()` timestamps,
`content`, `thoughts`, `toolCalls`. Their `input`/`output` deliberately do not
add up to `total`, so reading the wrong field fails.

- *one message, three appends* (pending null → tokens → tool update with a
  nested `"tokens"` in the result) → counted once. This is the regression
  test for the trap.
- *across sweeps*: a tool-update re-append after the first sweep adds nothing,
  a new message does, and the offset advances.
- *legacy `.json` + migrated `.jsonl`* share an id → once. A rewrite of the
  `.json` (mtime pushed forward) adds only the new message.
- Sub-agent nesting, both roots with a duplicate id across them, noise records
  (`user` with a tokens object, `$set`, `$rewindTo`, garbage, empty id),
  presence (no roots / missing / empty → `0 tok`), pruning past the week, a
  deleted session forgetting its offset, `GEMINI_CLI_HOME`, and `spent()`'s
  fallback.

`go test -race -tags ghostty ./cmd/catway` passes.

## `make check` is red, but not from this change

`race-ghostty` fails on `internal/terminal` `TestLongGraphemeCluster`
(`slice bounds out of range [:17] with capacity 8` in
`libghostty.(*RenderStateRowCells).AppendGraphemes`). It fails the same way in
a clean worktree at `266b471`. The cause is that
`third_party/libghostty-vt/zig-out` was built on 2026-07-19, before
`9d9730f`'s `var needed: usize` fix (2026-10-22). The vendored source has the
fix, but the library in this checkout was never rebuilt from it. Every earlier
`check` step (fmt, vet, build, test, jstest, vet-ghostty) passed. Raised as
N-075. Note that `make macapp` from this checkout would ship the overrun again.

Locally, the ghostty-tagged tests need
`PKG_CONFIG_PATH=$PWD/third_party/libghostty-vt/zig-out/share/pkgconfig`,
which the Makefile sets. A bare `go test -tags ghostty` cannot find
`libghostty-vt-static`.

## Not done

- No live read. There is no gemini on this machine (N-077).
- No request-count row (N-076). It was offered to the user, who has not
  chosen it.
- Per-pane gemini model, prompts and context: still N-055 and N-037. N-055 now
  notes the format is known.

## Next

Closed: None. Declined: None. Raised: N-075, N-076, N-077.
Deferred: None. Promoted: None. Moved: None.
Updated: N-055. Full list: `ai_docs/todo/next-list.md`.
