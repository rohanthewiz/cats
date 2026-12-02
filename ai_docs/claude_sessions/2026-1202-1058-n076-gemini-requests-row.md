# GEMINI usage group gets a "24 hr" requests row, now its headline (N-076)

Session: `a3583704-65a8-4e8d-8e47-bb736db62121`

## Ask

The user pasted next-list item N-076:

> The GEMINI usage group (`cmd/catway/geminiusage.go`) shows 5 hr / Week token
> counts only because the claude and copilot groups do. Gemini's real limits
> are requests per minute and per day. A "24 hr · reqs" row, one per model
> message that carries tokens (each is one API call), would track the number
> that actually runs out. … Offered, not yet chosen.

Pasting it counted as choosing it, so it was built.

## Change: `cmd/catway/geminiusage.go`

- **One bucket, two measures.** `minutes` went from `map[int64]int64`
  (tokens) to `map[int64]geminiBucket{tokens, calls}`. `fold` now adds the
  message's tokens and one call to its minute. So the requests row reuses
  the existing per-id dedup, prune and tail-cap handling, with no second map.
  A message appended three times (pending with `tokens: null`, again when
  usage lands, again after a tool call) still counts as one request.
- **Rows.** `group` returns three rows, in this order:

  ```
  24 hr    42 reqs   ← Headline; calls, rolling day
  5 hr    310K tok
  Week    2.1M tok
  ```

  `window` (token rows) and the new `requests` both go through `since`
  (bucket suffix sum) and `row` (no-denominator row plus the `+` capped
  marker). `requests` sets `Headline = true`.
- **Headline flipped.** The group's old comment said no row is the headline
  because neither token window is what gemini runs out of. The requests row
  is, so a folded GEMINI now shows a chip ("42 reqs") where it showed none.
  The front end already handles a detail-only headline (claude's local
  estimate uses it), so `12-usage.js` is unchanged.
- **Label: "24 hr", not "24 hr · reqs".** The unit goes in Detail, as `tok`
  does on the token rows. The folded chip quotes the headline's Detail alone,
  so a bare "42" would not say what it counts, and "24 hr · reqs / 42 reqs"
  would say it twice. Singular "1 req". The count is shown exact, not
  abbreviated like a token figure: a daily allowance is hundreds to a few
  thousand calls, and the tail end is what needs reading precisely.
- **Capped `+` on every row**, the requests row included. The first-read cap
  trims by bytes, not by age, so the part it cut can fall within the day.
- **New const** `geminiRequestWindow = 24 * time.Hour`, commented that it must
  stay ≤ `usageWeek` (the span prune keeps).
- **File header** gained a "Requests: the number that runs out" section.
  - **A floor.** Gemini makes API calls it never records as a message:
    next-speaker check, loop detection, history compression and the model
    router. A failed call (429 included), or one cancelled before its usage
    arrived, has no tokens to be counted by.
  - **A sum across models.** On an API-key tier, where each model is metered
    separately, the row is the account's total, not one model's day.
  - **A rolling day.** The reset instant is not on disk. A rolling 24 hr errs
    high just after a reset, but never leaves out a call the account's own day
    would include.

## Tests: `cmd/catway/geminiusage_test.go`

- `TestGeminiEstimatorSumsTheTwoWindows`: the "no row is headline" loop now
  asserts that exactly the `24 hr` row is.
- New `TestGeminiEstimatorCountsRequestsOverADay`: two calls in the same
  minute count as 2, a call at −23h is in, a call at −25h is out of the row
  but its tokens stay in Week, a sub-agent's call counts, and the requests
  row is first.
- New `TestGeminiEstimatorCountsARewrittenMessageAsOneRequest`: pending,
  filled and tool-update lines count as `1 req`. Then a second sweep after
  another re-append plus a new message reads `2 reqs`.
- New `TestGeminiEstimatorMarksCappedRequestsShort`: `0 reqs+` / `0 tok+`.
- `TestGeminiGroupPresence` also asserts `0 reqs` on an empty tree.

`go test -tags ghostty ./cmd/catway/ ./wire/...` passes. `gofmt` clean.

## Not done

- **No live check.** Gemini CLI is still not installed here (`~/.gemini` and
  `~/.cache/.gemini` are both absent), so N-077's live check was extended to
  cover the new row rather than run.
- **No per-minute row.** Google also limits requests per minute, but the
  usage poll runs every two minutes, so a 1-minute count would mostly be noise.
- **Not split per model**, and no midnight-Pacific calendar day. Both are
  noted in the file header as the ways the row can differ from the account's
  own number. Neither was raised as an item.

## Next

Closed: N-076. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: N-077 (its live check now covers the requests row and
the folded chip). Full list: `ai_docs/todo/next-list.md`.
