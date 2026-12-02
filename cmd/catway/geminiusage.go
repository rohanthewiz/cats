//go:build ghostty

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/rohanthewiz/cats/internal/browserproto"
)

// What gemini has spent on this machine, for the sidebar's GEMINI group.
//
// Like the copilot group, everything here is read off gemini's own session
// recordings — no network call and no second credential. Asking Google for the
// account's quota would mean holding, and keeping fresh, an OAuth token that
// belongs to gemini rather than to us: the same trade copilotusage.go declined
// for GitHub's.
//
// # Where gemini records a session
//
//	<runtime>/tmp/<project>/chats/session-<utc minute>-<id8>.jsonl  main session
//	<runtime>/tmp/<project>/chats/<parent id>/<id>.jsonl            sub-agent
//	<runtime>/tmp/<project>/chats/session-<utc minute>-<id8>.json   legacy
//
// <runtime> is ~/.gemini, or ~/.cache/.gemini for a gemini running under macOS
// Seatbelt (SANDBOX=sandbox-exec), which cannot write the former; GEMINI_CLI_HOME
// replaces ~ in both. <project> is a slug of the project folder's basename on a
// current gemini and a sha256 of its path on an older one — the glob does not
// care which, because the usage group is machine-wide and never maps a file back
// to a directory.
//
// # The record, and why a message is counted by id
//
// The .jsonl files are append-only. Line one is session metadata; after it, each
// line is a whole message record, or a $set / $patch / $rewindTo edit. A
// "gemini" (model) message carries a TokensSummary built from the API's usage
// metadata:
//
//	{"id":"…","timestamp":"2026-12-01T10:30:00.123Z","type":"gemini",
//	 "model":"gemini-2.5-pro",
//	 "tokens":{"input":…,"output":…,"cached":…,"thoughts":…,"tool":…,"total":…}}
//
// The same message is appended MORE THAN ONCE. It is first written when the
// reply arrives, often with "tokens": null; the usage metadata lands later and
// the whole message is appended again with tokens filled in; every later tool
// call result appends it again, tokens and all. Gemini's own reader resolves
// this by keeping the last line per id. Here the first line per id that carries
// tokens is folded and the rest are dropped — the same thing, because gemini
// attaches tokens to a message once and never changes them
// (ChatRecordingService.recordMessageTokens only fills a message whose tokens
// are still unset).
//
// A rewind ($rewindTo) drops messages from the conversation but not from this
// count: the tokens were spent whether or not the turn survived.
//
// The legacy .json form is one ConversationRecord document, rewritten whole on
// every update by gemini versions that predate the .jsonl log. Resuming such a
// session today copies it into a fresh .jsonl beside it and leaves the .json in
// place, so the two hold the same message ids — the per-id dedup is what keeps a
// migrated session from being counted twice.
//
// # Which number
//
// tokens.total is the API's totalTokenCount: prompt + candidates + thoughts +
// tool-use prompt, with cached prompt tokens already inside the prompt count.
// That is everything the model read and wrote for the call, which is the same
// quantity the claude estimate adds up (input + output + cache writes + cache
// reads), so the two groups' figures are comparable. When total is missing the
// parts are summed instead, leaving out "cached" because it is a subset of
// "input".
//
// # No denominator
//
// Gemini's allowance (requests per minute and per day, set by the account tier)
// is not on disk, so every row carries Pct = UsagePctUnknown: a figure, no bar.
// The token windows are 5 hr and Week to line up with the claude and copilot
// groups above, not because gemini meters that way — the same call copilot made
// for its monthly allowance.
//
// # Requests: the number that runs out
//
// What gemini actually stops on is a count of calls, so the group also carries
// a "24 hr" row of requests, and that row is its headline. Each model message
// that carries tokens is one API call: a turn that runs tools is several
// messages, one per round trip, each with its own usage. The count reuses the
// token fold, so it inherits the per-id dedup — a message appended three times
// is still one request.
//
// It is a floor, for two reasons. Gemini spends calls it never records as a
// message: the next-speaker check, loop detection, history compression and the
// model router all go to the API and leave nothing in the session log, and a
// call that failed (a 429 included) or was cancelled before its usage arrived
// has no tokens to be counted by. And it sums every model together, where an
// API-key tier meters each model separately; on that tier the row is the
// account's total, not any one model's remaining day.
//
// The window is a rolling 24 hours, not Google's daily reset: when the
// account's day rolls over is not on disk, and which tier and auth path the
// calls went through is not either. A rolling day errs high just after a reset
// (it still holds the hours before it) and is never short a call the account's
// own day would include.

const (
	// geminiUsageNote is the group's caption. Copilot's figure counts output
	// only and says so; this one counts what the model read as well, and says
	// that it is a local count rather than an account reading.
	geminiUsageNote = "tokens counted on this machine"
	// geminiLegacyMaxFile bounds a legacy .json session, which is read whole
	// every time it changes. Over this it is skipped. A legacy document carries
	// every message's full content, so this is a runaway guard rather than a
	// working limit, the same role copilotUsageMaxFile plays.
	geminiLegacyMaxFile = 32 << 20
	// geminiModelType is the message type that carries tokens; the others are
	// "user", "info", "error" and "warning".
	geminiModelType = "gemini"
	// geminiRequestWindow is the span of the requests row: gemini's per-day
	// limit, approximated as a rolling day (see this file's header). It must not
	// exceed usageWeek, the span prune keeps buckets for.
	geminiRequestWindow = 24 * time.Hour
)

// geminiTempDirs is every tmp/ directory gemini may record sessions under, as
// geminiusage.go's header lays out. Both runtime dirs are always listed: a
// machine can run gemini both inside and outside the sandbox, and a directory
// that does not exist costs one failed stat per poll.
//
// GEMINI_CLI_HOME stands in for the home directory, as gemini itself honours
// (packages/core/src/utils/paths.ts homedir()), so `.gemini` is still appended
// to it.
func geminiTempDirs() []string {
	home := os.Getenv("GEMINI_CLI_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		home = h
	}
	return []string{
		filepath.Join(home, ".gemini", "tmp"),
		filepath.Join(home, ".cache", ".gemini", "tmp"),
	}
}

// geminiStamp is what a legacy .json looked like when it was last read. A whole
// document has no append offset to resume from, so "has it changed?" is asked
// of its size and mtime together — a rewrite that happened to land on the same
// size still moves the mtime.
type geminiStamp struct {
	size int64
	mod  time.Time
}

// geminiEstimator sums gemini's token spend out of its session recordings,
// incrementally.
//
// The bookkeeping is usageEstimator's, for the same reason: a full re-read of a
// week of sessions every poll would be megabytes of JSON for two numbers. Each
// .jsonl is read once from where the last sweep stopped (offsets), spend is
// folded into per-minute buckets (minutes) that answer every window with a
// suffix sum, and buckets and dedup keys older than the week are pruned so the
// structure tracks one week of activity, not the archive. A bucket holds both
// of the group's measures — tokens and calls — so the requests row needs no
// second map, no second prune and no second dedup.
//
// Unlike copilot's counter, gemini's tokens are per call rather than cumulative,
// so a capped tail read on first sight is safe here: it can only miss old calls,
// never mis-credit one.
//
// Loop-goroutine-free: only runUsage touches this.
type geminiEstimator struct {
	roots   []string               // geminiTempDirs(), captured once
	offsets map[string]int64       // session .jsonl → bytes already folded
	legacy  map[string]geminiStamp // legacy session .json → stamp at last read
	minutes map[int64]geminiBucket // unix minute → calls first seen in it
	seen    map[string]int64       // message id → unix minute
	capped  bool                   // a first read hit usageFirstReadCap
}

// geminiBucket is one minute of spend: the calls whose replies began in it, and
// what they cost in tokens.
type geminiBucket struct {
	tokens int64
	calls  int64
}

func newGeminiEstimator(roots []string) *geminiEstimator {
	return &geminiEstimator{
		roots:   roots,
		offsets: map[string]int64{},
		legacy:  map[string]geminiStamp{},
		minutes: map[int64]geminiBucket{},
		seen:    map[string]int64{},
	}
}

// group sweeps and returns the GEMINI subsection, or false when this machine
// has no gemini session tree at all.
//
// Present-at-zero follows copilot's rule: once the tree exists the group stays,
// because a heading that came and went as the week emptied out would read as a
// bug, where a stable zero reads as an answer.
//
// The requests row comes first and is the Headline: it is the one that counts
// what gemini runs out of, so a folded GEMINI shows its day's calls ("42
// reqs"). The token windows follow, named to line up with the groups above.
//
//	24 hr    42 reqs   ← Headline; calls, rolling day
//	5 hr    310K tok
//	Week    2.1M tok
func (e *geminiEstimator) group(now time.Time) (browserproto.UsageGroup, bool) {
	var live []string
	for _, r := range e.roots {
		if r == "" {
			continue
		}
		if fi, err := os.Stat(r); err == nil && fi.IsDir() {
			live = append(live, r)
		}
	}
	if len(live) == 0 {
		return browserproto.UsageGroup{}, false
	}
	e.sweep(now, live)
	return browserproto.UsageGroup{
		ID:   "gemini",
		Name: "Gemini",
		Note: geminiUsageNote,
		Windows: []browserproto.UsageWindow{
			e.requests("24 hr", now, geminiRequestWindow),
			e.window("5 hr", now, usageFiveHour),
			e.window("Week", now, usageWeek),
		},
	}, true
}

// window is a token row: what the calls of the last d cost. No percentage: see
// this file's header.
func (e *geminiEstimator) window(name string, now time.Time, d time.Duration) browserproto.UsageWindow {
	return e.row(name, formatTokens(e.since(now, d).tokens))
}

// requests is the call-count row, and the group's headline.
//
// The unit rides in Detail rather than in the row's name, as "tok" does on the
// token rows: a folded group's chip quotes the headline's Detail alone, and a
// bare "42" beside GEMINI would not say what it counts. The count is exact
// rather than abbreviated like a token figure — a daily allowance is a few
// hundred to a few thousand calls, and the last few dozen of it are the ones
// worth reading precisely.
func (e *geminiEstimator) requests(name string, now time.Time, d time.Duration) browserproto.UsageWindow {
	n := e.since(now, d).calls
	unit := "reqs"
	if n == 1 {
		unit = "req"
	}
	w := e.row(name, fmt.Sprintf("%d %s", n, unit))
	w.Headline = true
	return w
}

// since sums the buckets of the last d. A bucket is kept whole or dropped
// whole, so the edge is up to a minute generous — the same rounding the claude
// estimate's windows make.
func (e *geminiEstimator) since(now time.Time, d time.Duration) geminiBucket {
	cutoff := now.Add(-d).Unix() / 60
	var sum geminiBucket
	for min, b := range e.minutes {
		if min >= cutoff {
			sum.tokens += b.tokens
			sum.calls += b.calls
		}
	}
	return sum
}

// row wraps a figure as a no-denominator row, marking it short when the first
// sweep read only the tail of at least one session: the oldest end of the week
// is missing calls then. Say so, as the claude estimate does. It applies to
// every row alike, because the cap trims by bytes, not by age — the cut-off
// part of a large, busy session can be hours old rather than days.
func (e *geminiEstimator) row(name, detail string) browserproto.UsageWindow {
	if e.capped {
		detail += "+"
	}
	return browserproto.UsageWindow{Name: name, Pct: browserproto.UsagePctUnknown, Detail: detail}
}

// sweep folds every session's new records into the buckets, then prunes. Paths
// that were not found this time are forgotten, so a deleted session neither
// pins its offset forever nor blocks a new file that reuses its name.
func (e *geminiEstimator) sweep(now time.Time, roots []string) {
	cutoff := now.Add(-usageWeek)
	found := map[string]bool{}
	for _, root := range roots {
		// Main sessions and sub-agent sessions are both counted: a sub-agent's
		// calls are spent against the same account, as claude's sidechains are.
		for _, pat := range []string{
			filepath.Join(root, "*", "chats", "session-*.jsonl"),
			filepath.Join(root, "*", "chats", "*", "*.jsonl"),
		} {
			paths, err := filepath.Glob(pat)
			if err != nil {
				continue
			}
			for _, p := range paths {
				found[p] = true
				e.sweepLog(p, cutoff)
			}
		}
		// The glob's trailing ".json" is literal, so it does not also match the
		// .jsonl files above.
		paths, err := filepath.Glob(filepath.Join(root, "*", "chats", "session-*.json"))
		if err != nil {
			continue
		}
		for _, p := range paths {
			found[p] = true
			e.sweepLegacy(p, cutoff)
		}
	}
	for p := range e.offsets {
		if !found[p] {
			delete(e.offsets, p)
		}
	}
	for p := range e.legacy {
		if !found[p] {
			delete(e.legacy, p)
		}
	}
	e.prune(now)
}

// sweepLog decides whether a .jsonl has anything new and, if so, folds it.
func (e *geminiEstimator) sweepLog(path string, cutoff time.Time) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return
	}
	// A file untouched since before the window can hold nothing that counts.
	// Its offset is left alone so a later append reads only the new bytes.
	if fi.ModTime().Before(cutoff) {
		return
	}
	if off, ok := e.offsets[path]; ok && off == fi.Size() {
		return // nothing appended
	}
	e.foldLog(path, fi.Size(), cutoff)
}

// foldLog reads path from where the last sweep stopped and adds what it finds.
// Line for line the same walk as usageEstimator.foldFile, tail cap included.
func (e *geminiEstimator) foldLog(path string, size int64, cutoff time.Time) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	off, known := e.offsets[path]
	// A recorded offset is always a record boundary, so reading resumes at it
	// exactly. Only the capped first read lands mid-record.
	partial := false
	switch {
	case !known && size > usageFirstReadCap:
		off, partial, e.capped = size-usageFirstReadCap, true, true
	case off > size:
		// Truncated or replaced under us — gemini rewrites a session whole when
		// a resume cannot reload it. Start over; the per-id dedup keeps the
		// messages already counted from counting again.
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return
	}
	r := bufio.NewReaderSize(f, 64<<10)
	if partial {
		if _, err := r.ReadBytes('\n'); err != nil { // discard the partial record
			e.offsets[path] = size
			return
		}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), usageMaxLine)
	for sc.Scan() {
		e.foldLine(sc.Bytes(), cutoff)
	}
	// The stat'ed size, not where the scanner stopped: a record still being
	// written is re-read next sweep, and the dedup keeps that from counting
	// twice. A scanner error (an over-long line) is not fatal for the same
	// reason.
	e.offsets[path] = size
}

// geminiTokenKey gates foldLine. JSON.stringify writes no space after a colon,
// and the brace excludes the "tokens":null of a message whose usage has not
// landed yet — the commonest line that mentions tokens and carries none.
var geminiTokenKey = []byte(`"tokens":{`)

// foldLine folds one .jsonl record if it is a model message with tokens.
func (e *geminiEstimator) foldLine(line []byte, cutoff time.Time) {
	// Cheap gate on the raw bytes, as copilot's is: user turns, tool output and
	// metadata edits are most of the file, and a model message line carries its
	// full content and tool results, so a string copy per line is real
	// allocation. The gate can pass a line whose only "tokens" is nested in a
	// tool result; the type and id checks after the decode reject those.
	if !bytes.Contains(line, geminiTokenKey) {
		return
	}
	var m geminiMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return
	}
	e.fold(m, cutoff)
}

// sweepLegacy re-reads a legacy .json whole when it has changed since the last
// sweep. There is no offset to resume from — gemini rewrote the document on
// every update — so the per-id dedup is what makes a re-read count only the
// messages that are new.
func (e *geminiEstimator) sweepLegacy(path string, cutoff time.Time) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return
	}
	stamp := geminiStamp{size: fi.Size(), mod: fi.ModTime()}
	if prev, ok := e.legacy[path]; ok && prev == stamp {
		return // unchanged
	}
	if fi.ModTime().Before(cutoff) {
		// Too old to hold anything in the week. Stamped so later sweeps stop at
		// the stat above until gemini touches it again.
		e.legacy[path] = stamp
		return
	}
	if fi.Size() > geminiLegacyMaxFile {
		// Skipped whole. Unlike copilot's oversize skip, nothing here depends
		// on having read a file from its start, so the stamp is recorded and the
		// file is simply not counted until it changes.
		e.legacy[path] = stamp
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	var doc struct {
		Messages []geminiMessage `json:"messages"`
	}
	// A document caught mid-rewrite fails to decode and is left unstamped, so
	// the next sweep reads it again once gemini has finished writing it.
	if err := json.NewDecoder(io.LimitReader(f, geminiLegacyMaxFile)).Decode(&doc); err != nil {
		return
	}
	for _, m := range doc.Messages {
		e.fold(m, cutoff)
	}
	e.legacy[path] = stamp
}

// geminiMessage is the slice of a MessageRecord this reads. Content, tool calls
// and thoughts are left undecoded: they are most of the bytes and none of the
// spend. Tokens is a pointer because a record that has not had its usage
// attached yet carries "tokens": null.
type geminiMessage struct {
	ID        string        `json:"id"`
	Type      string        `json:"type"`
	Timestamp string        `json:"timestamp"`
	Tokens    *geminiTokens `json:"tokens"`
}

// geminiTokens is gemini's TokensSummary, one per model call.
type geminiTokens struct {
	Input    int64 `json:"input"`    // promptTokenCount, cached included
	Output   int64 `json:"output"`   // candidatesTokenCount
	Cached   int64 `json:"cached"`   // cachedContentTokenCount, a subset of Input
	Thoughts int64 `json:"thoughts"` // thoughtsTokenCount
	Tool     int64 `json:"tool"`     // toolUsePromptTokenCount
	Total    int64 `json:"total"`    // totalTokenCount
}

// spent is what the call cost: the API's own total when it reported one, the
// parts otherwise. Cached is left out of the sum because Input already holds it;
// it is decoded only so the field's meaning is on record beside the others.
func (t geminiTokens) spent() int64 {
	if t.Total > 0 {
		return t.Total
	}
	return t.Input + t.Output + t.Thoughts + t.Tool
}

// fold adds one message — one call, and its tokens — to its minute, once per
// id.
//
// The order of the checks matters. A message is marked seen only once it has
// been folded, so the earlier line of the same id — written before its usage
// arrived, with tokens null or zero — does not shadow the later line that
// carries them.
func (e *geminiEstimator) fold(m geminiMessage, cutoff time.Time) {
	if m.Type != geminiModelType || m.ID == "" || m.Tokens == nil {
		return
	}
	n := m.Tokens.spent()
	if n <= 0 {
		return
	}
	if _, dup := e.seen[m.ID]; dup {
		return
	}
	// gemini writes toISOString() — RFC 3339 with milliseconds — which
	// time.RFC3339 parses: Parse accepts a fractional second the layout does not
	// spell out.
	at, err := time.Parse(time.RFC3339, m.Timestamp)
	if err != nil || at.Before(cutoff) {
		return
	}
	min := at.Unix() / 60
	e.seen[m.ID] = min
	// A map of struct values cannot be updated in place, so the bucket is read,
	// changed and stored back. A missing minute reads as the zero bucket.
	b := e.minutes[min]
	b.tokens += n
	b.calls++
	e.minutes[min] = b
}

// prune drops everything that has fallen out of the week. A message's tokens
// are dated by the message's own timestamp — when the reply began — rather
// than by when its usage landed, which is at most one call's duration later.
func (e *geminiEstimator) prune(now time.Time) {
	cutoff := now.Add(-usageWeek).Unix() / 60
	for min := range e.minutes {
		if min < cutoff {
			delete(e.minutes, min)
		}
	}
	for id, min := range e.seen {
		if min < cutoff {
			delete(e.seen, id)
		}
	}
}
