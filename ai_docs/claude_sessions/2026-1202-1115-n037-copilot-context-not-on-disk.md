# Copilot's context figure is not on disk (N-037)

Session: `c8b9453b-55e5-41a5-a847-a635685efa80`

## Ask

The user pasted next-list item N-037:

> The context used/window segment on agent rows (`43k/1M`) is claude-only.
> Copilot's `events.jsonl` would need its own reader, if it records usage at
> all (`lastCopilotModel`, `cmd/catway/agentmodel.go`).

The item hinged on its own conditional, "if it records usage at all", so the
first job was to answer that.

## Premise check

This machine has no copilot data to measure. `~/.copilot` holds only `ide/`
and `jb/`, `session-state/` does not exist, and `copilot` is not installed.
The earlier copilot measurements (`2026-0803-*`) were taken on a tree that is
no longer here. So the schema was read from its source instead: the public
`github/copilot-sdk` repo, `nodejs/src/generated/session-events.ts`. It is
generated from the runtime's own event schema and marks each event that is
never written to the on-disk log with `ephemeral: true`. The `@github/copilot`
npm package is only a loader for a native binary, so it had no schema to read.

| event | carries | on disk? |
|---|---|---|
| `session.usage_info` | `currentTokens`, `tokenLimit`, breakdown | **no** (`ephemeral: true`) |
| `assistant.usage` | per-call input/output/cache tokens | **no** (`ephemeral: true`) |
| `assistant.message` | `outputTokens` only | yes |
| `session.usage_checkpoint` | `accountingSnapshot.lastCallInputTokens` (optional, undocumented) | yes |
| `session.truncation` | `tokenLimit`, pre/post token counts | yes, only at overflow |
| `session.compaction_start` | `currentTokens?`, `tokenLimit?` | yes, only at compaction |
| `session.shutdown` | `currentTokens?` | yes, only once the session ends |

The SDK's `docs/features/usage-and-billing.md` agrees. It gives context-window
utilization as the live `session.usage_info` event, plus an RPC to the running
process (`session.metadata.contextInfo`) for reading it on resume. A TUI in a
pane exposes neither to cats.

The denominator has a second problem. Copilot sets its own per-model prompt
budget and serves it at runtime with its model list. `docs/auth/byok.md`:
1M-window Claude and Gemini models run at **200,000** prompt tokens unless the
session selects `contextTier: "long_context"`. A copy of
`claudeContextWindows` keyed on copilot's model ids would give the wrong
window.

## Decision

Closed with no reader written. Value was already low. The only usable pair
(`lastCallInputTokens` from a checkpoint, plus a `tokenLimit` that appears
only after an overflow) rests on an undocumented field. Checkpoints were
missing from 12 of 23 sessions in the earlier measurement. There is no tree
here to check any of it against.

## Change

- `cmd/catway/agentmodel.go`: `lastCopilotModel`'s doc comment now says why a
  copilot model string has no context segment. It names the two ephemeral
  events, where the schema lives, what is persisted and why that falls short,
  and why a window table cannot fill the gap. This is so the next reader does
  not repeat the investigation.
- `ai_docs/todo/next-list.md`: N-037 moved from Open to Closed with the finding.

`gofmt` clean. `go vet -tags ghostty ./cmd/catway/` clean. The change is to a
comment only.

## Not done

- **A partial reader.** `lastCallInputTokens` (numerator) together with the
  latest `tokenLimit` from truncation/compaction (denominator) would put a
  segment on long copilot sessions after their first overflow. That is the
  point where the figure matters most, the same argument `claudeContextWindow`
  makes for its overflow correction. It needs a real session tree to confirm
  three things: the checkpoint's cadence, whether `lastCallInputTokens`
  includes cached tokens, and how often `accountingSnapshot` is present. It is
  noted in the Closed entry rather than raised as an item, given the value.

## Next

Closed: N-037. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: None. Full list: `ai_docs/todo/next-list.md`.
