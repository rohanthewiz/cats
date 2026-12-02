//go:build ghostty

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/browserproto"
)

// --- Fixtures -----------------------------------------------------------------

// geminiISO is the timestamp shape gemini writes: JavaScript's toISOString(),
// UTC with milliseconds and a literal Z.
func geminiISO(at time.Time) string {
	return at.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

// geminiMsgLine is a model message as ChatRecordingService appends it, with the
// content and tool-call fields the estimator must skip over. total is written
// as tokens.total, with input/output parts that do NOT add up to it, so a test
// that reads the wrong field fails rather than passing by coincidence.
func geminiMsgLine(id string, at time.Time, total int64) string {
	return fmt.Sprintf(
		`{"id":%q,"timestamp":%q,"type":"gemini","content":"done","thoughts":[],`+
			`"tokens":{"input":1,"output":1,"cached":0,"thoughts":0,"tool":0,"total":%d},`+
			`"model":"gemini-2.5-pro"}`,
		id, geminiISO(at), total)
}

// geminiPendingLine is the first append of a model message, before its usage
// metadata has arrived: same id, tokens null.
func geminiPendingLine(id string, at time.Time) string {
	return fmt.Sprintf(
		`{"id":%q,"timestamp":%q,"type":"gemini","content":"","tokens":null,"model":"gemini-2.5-pro"}`,
		id, geminiISO(at))
}

// geminiToolUpdateLine is the same message re-appended after a tool call
// completes: tokens unchanged, toolCalls added. The tool result itself holds a
// "tokens" object, which must not be mistaken for the message's own.
func geminiToolUpdateLine(id string, at time.Time, total int64) string {
	return fmt.Sprintf(
		`{"id":%q,"timestamp":%q,"type":"gemini","content":"done",`+
			`"toolCalls":[{"id":"tc1","name":"read_file","result":{"tokens":{"total":999999}}}],`+
			`"tokens":{"input":1,"output":1,"cached":0,"thoughts":0,"tool":0,"total":%d},`+
			`"model":"gemini-2.5-pro"}`,
		id, geminiISO(at), total)
}

// geminiMetaLine is a session file's first record.
const geminiMetaLine = `{"sessionId":"1a2b3c4d-0000","projectHash":"abc","startTime":"2026-12-01T00:00:00.000Z","lastUpdated":"2026-12-01T00:00:00.000Z","kind":"main"}`

// writeGeminiFile creates root/<project>/chats/<rel> holding lines, creating
// any sub-agent directory rel names.
func writeGeminiFile(t *testing.T, root, project, rel string, lines ...string) string {
	t.Helper()
	path := filepath.Join(root, project, "chats", rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

// geminiDetail is the Detail of the named row, asserting it carries no
// percentage: nothing on disk records gemini's allowance.
func geminiDetail(t *testing.T, g browserproto.UsageGroup, name string) string {
	t.Helper()
	for _, w := range g.Windows {
		if w.Name != name {
			continue
		}
		if w.Pct != browserproto.UsagePctUnknown {
			t.Errorf("row %q has pct %v; gemini has no denominator", name, w.Pct)
		}
		return w.Detail
	}
	t.Errorf("group has no %q row", name)
	return ""
}

// geminiGroup sweeps root once and fails the test if no group comes back.
func geminiGroup(t *testing.T, e *geminiEstimator, now time.Time) browserproto.UsageGroup {
	t.Helper()
	g, ok := e.group(now)
	if !ok {
		t.Fatal("no group for a populated gemini tree")
	}
	return g
}

// --- The windows --------------------------------------------------------------

// tokens.total summed over both windows, the five-hour window a strict subset
// of the week, and a call older than the week in neither.
func TestGeminiEstimatorSumsTheTwoWindows(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		geminiMsgLine("m1", now.Add(-10*time.Minute), 400),
		geminiMsgLine("m2", now.Add(-2*time.Hour), 100),
		geminiMsgLine("m3", now.Add(-3*24*time.Hour), 500), // week only
		geminiMsgLine("m4", now.Add(-9*24*time.Hour), 999), // outside both
	)

	g := geminiGroup(t, newGeminiEstimator([]string{root}), now)
	if g.ID != "gemini" {
		t.Errorf("ID = %q, want the detect label gemini", g.ID)
	}
	if got := geminiDetail(t, g, "5 hr"); got != "500 tok" {
		t.Errorf("5 hr = %q, want 500 tok", got)
	}
	if got := geminiDetail(t, g, "Week"); got != "1K tok" {
		t.Errorf("Week = %q, want 1K tok", got)
	}
	// Only the requests row speaks for a folded group: the token windows are
	// not what gemini runs out of.
	for _, w := range g.Windows {
		if w.Headline != (w.Name == "24 hr") {
			t.Errorf("row %q headline = %v; only the 24 hr requests row is gemini's limit", w.Name, w.Headline)
		}
	}
}

// --- The requests row ---------------------------------------------------------

// Each model message with tokens is one call. The row counts calls, not tokens,
// over a rolling day: a call 23 hours ago is in, one 25 hours ago is out of the
// row while its tokens stay in the week.
func TestGeminiEstimatorCountsRequestsOverADay(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		geminiMsgLine("m1", now.Add(-time.Minute), 5000),
		geminiMsgLine("m2", now.Add(-time.Minute), 5000), // same minute, separate call
		geminiMsgLine("m3", now.Add(-23*time.Hour), 10),
		geminiMsgLine("m4", now.Add(-25*time.Hour), 10), // week only
	)
	writeGeminiFile(t, root, "proj", filepath.Join("1a2b3c4d-0000", "sub-9.jsonl"),
		geminiMetaLine, geminiMsgLine("s1", now.Add(-2*time.Hour), 10)) // a sub-agent's call counts too

	g := geminiGroup(t, newGeminiEstimator([]string{root}), now)
	if got := geminiDetail(t, g, "24 hr"); got != "4 reqs" {
		t.Errorf("24 hr = %q, want 4 reqs (m1, m2, m3, s1)", got)
	}
	if g.Windows[0].Name != "24 hr" {
		t.Errorf("first row = %q; the headline row leads the group", g.Windows[0].Name)
	}
	if got := geminiDetail(t, g, "Week"); got != "10K tok" {
		t.Errorf("Week = %q, want 10K tok (m4's tokens still in the week)", got)
	}
}

// The per-id dedup that keeps a message's tokens from counting three times
// keeps its call from counting three times too — and across sweeps, a re-append
// of an already-counted message adds no call. One call reads "1 req".
func TestGeminiEstimatorCountsARewrittenMessageAsOneRequest(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	at := now.Add(-5 * time.Minute)
	path := writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		geminiPendingLine("m1", at), // no tokens yet: not a counted call
		geminiMsgLine("m1", at, 700),
		geminiToolUpdateLine("m1", at, 700),
	)
	e := newGeminiEstimator([]string{root})
	g := geminiGroup(t, e, now)
	if got := geminiDetail(t, g, "24 hr"); got != "1 req" {
		t.Errorf("24 hr = %q, want 1 req (one message, three appends)", got)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString(geminiToolUpdateLine("m1", at, 700) + "\n" +
		geminiMsgLine("m2", now.Add(-time.Minute), 1) + "\n"); err != nil {
		t.Fatalf("append: %v", err)
	}
	f.Close()

	g = geminiGroup(t, e, now)
	if got := geminiDetail(t, g, "24 hr"); got != "2 reqs" {
		t.Errorf("24 hr = %q, want 2 reqs (m1 once, plus m2)", got)
	}
}

// A capped first read marks every row short, the requests row included: the
// cap trims bytes, so what it cut can be within the day.
func TestGeminiEstimatorMarksCappedRequestsShort(t *testing.T) {
	e := newGeminiEstimator([]string{t.TempDir()})
	e.capped = true
	g := geminiGroup(t, e, time.Now())
	if got := geminiDetail(t, g, "24 hr"); got != "0 reqs+" {
		t.Errorf("24 hr = %q, want 0 reqs+", got)
	}
	if got := geminiDetail(t, g, "5 hr"); got != "0 tok+" {
		t.Errorf("5 hr = %q, want 0 tok+", got)
	}
}

// The regression this file exists for. One message is appended three times —
// pending with tokens null, again when its usage lands, again after a tool
// call — and must count once. The tool result's nested "tokens" object must not
// count at all.
func TestGeminiEstimatorCountsARewrittenMessageOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	at := now.Add(-5 * time.Minute)
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		geminiPendingLine("m1", at),
		geminiMsgLine("m1", at, 700),
		geminiToolUpdateLine("m1", at, 700),
	)

	g := geminiGroup(t, newGeminiEstimator([]string{root}), now)
	if got := geminiDetail(t, g, "Week"); got != "700 tok" {
		t.Errorf("Week = %q, want 700 tok (one message, three appends)", got)
	}
}

// The same holds across sweeps: the tool-call re-append arriving after the
// first sweep has already folded the message must not fold it again, while a
// genuinely new message appended alongside it must.
func TestGeminiEstimatorReadsOnlyAppendedBytes(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	at := now.Add(-5 * time.Minute)
	path := writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		geminiMsgLine("m1", at, 300),
	)
	e := newGeminiEstimator([]string{root})
	geminiGroup(t, e, now)
	first := e.offsets[path]
	if first == 0 {
		t.Fatal("first sweep recorded no offset")
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString(geminiToolUpdateLine("m1", at, 300) + "\n" +
		geminiMsgLine("m2", now.Add(-time.Minute), 200) + "\n"); err != nil {
		t.Fatalf("append: %v", err)
	}
	f.Close()

	g := geminiGroup(t, e, now)
	if got := geminiDetail(t, g, "Week"); got != "500 tok" {
		t.Errorf("Week = %q, want 500 tok (m1 once, plus m2)", got)
	}
	if e.offsets[path] <= first {
		t.Errorf("offset did not advance: %d → %d", first, e.offsets[path])
	}
}

// A record with no total falls back to the parts, leaving cached out because
// promptTokenCount already includes it.
func TestGeminiTokensSpentFallsBackToParts(t *testing.T) {
	cases := []struct {
		name string
		tok  geminiTokens
		want int64
	}{
		{"total wins", geminiTokens{Input: 10, Output: 5, Total: 40}, 40},
		{"parts, cached not added", geminiTokens{Input: 100, Output: 20, Cached: 80, Thoughts: 7, Tool: 3}, 130},
		{"nothing", geminiTokens{}, 0},
	}
	for _, c := range cases {
		if got := c.tok.spent(); got != c.want {
			t.Errorf("%s: spent = %d, want %d", c.name, got, c.want)
		}
	}
}

// User turns, info/error records and metadata edits carry no spend. A user
// record with a "tokens" object (it never has one, but the gate is a byte match)
// is rejected on its type.
func TestGeminiEstimatorSkipsNoiseRecords(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	at := geminiISO(now.Add(-time.Minute))
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine,
		`{"id":"u1","timestamp":"`+at+`","type":"user","content":"hi","tokens":{"total":50}}`,
		`{"id":"i1","timestamp":"`+at+`","type":"info","content":"note"}`,
		`{"$set":{"lastUpdated":"`+at+`"}}`,
		`{"$rewindTo":"u1"}`,
		`not json at all "tokens":{`,
		geminiMsgLine("", now.Add(-time.Minute), 60), // no id to dedup on
		geminiMsgLine("m1", now.Add(-time.Minute), 25),
	)

	g := geminiGroup(t, newGeminiEstimator([]string{root}), now)
	if got := geminiDetail(t, g, "Week"); got != "25 tok" {
		t.Errorf("Week = %q, want 25 tok (only m1)", got)
	}
}

// --- Where sessions live ------------------------------------------------------

// Sub-agent sessions are nested under their parent's id and named without the
// session- prefix. Their calls are spent against the same account.
func TestGeminiEstimatorCountsSubagentSessions(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine, geminiMsgLine("m1", now.Add(-time.Minute), 100))
	writeGeminiFile(t, root, "proj", filepath.Join("1a2b3c4d-0000", "sub-9.jsonl"),
		geminiMetaLine, geminiMsgLine("s1", now.Add(-time.Minute), 40))

	g := geminiGroup(t, newGeminiEstimator([]string{root}), now)
	if got := geminiDetail(t, g, "Week"); got != "140 tok" {
		t.Errorf("Week = %q, want 140 tok (main + sub-agent)", got)
	}
}

// A legacy .json is one document. Resuming it today copies its messages into a
// .jsonl beside it, so the two share ids and must count once; a later rewrite
// of the .json adds only what is new.
func TestGeminiEstimatorReadsLegacyJSONOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	type rec = map[string]any
	msg := func(id string, at time.Time, total int64) rec {
		return rec{"id": id, "timestamp": geminiISO(at), "type": "gemini",
			"content": "x", "tokens": rec{"input": 1, "output": 1, "total": total}}
	}
	writeDoc := func(msgs ...rec) string {
		t.Helper()
		b, err := json.MarshalIndent(rec{"sessionId": "s", "projectHash": "h", "messages": msgs}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return writeGeminiFile(t, root, "0123abcd", "session-2026-11-30T09-00-aaaabbbb.json", string(b))
	}
	at := now.Add(-time.Hour)
	legacy := writeDoc(msg("m1", at, 300), rec{"id": "u1", "type": "user", "timestamp": geminiISO(at)})
	writeGeminiFile(t, root, "0123abcd", "session-2026-11-30T09-00-aaaabbbb.jsonl",
		geminiMetaLine, geminiMsgLine("m1", at, 300), geminiMsgLine("m2", now.Add(-time.Minute), 20))

	e := newGeminiEstimator([]string{root})
	g := geminiGroup(t, e, now)
	if got := geminiDetail(t, g, "Week"); got != "320 tok" {
		t.Errorf("Week = %q, want 320 tok (m1 once across .json and .jsonl, plus m2)", got)
	}
	if _, ok := e.legacy[legacy]; !ok {
		t.Error("legacy file not stamped after a successful read")
	}

	// Rewritten whole with one more message: only that one is new. The mtime is
	// pushed forward so the stamp changes even on a coarse-grained filesystem.
	writeDoc(msg("m1", at, 300), msg("m3", now.Add(-2*time.Minute), 5))
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(legacy, later, later); err != nil {
		t.Fatal(err)
	}
	g = geminiGroup(t, e, now)
	if got := geminiDetail(t, g, "Week"); got != "325 tok" {
		t.Errorf("Week = %q, want 325 tok after the rewrite", got)
	}
}

// The Seatbelt runtime dir is read beside the normal one, and a message that
// somehow appears under both counts once.
func TestGeminiEstimatorReadsEveryRoot(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	now := time.Now()
	writeGeminiFile(t, a, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine, geminiMsgLine("m1", now.Add(-time.Minute), 100))
	writeGeminiFile(t, b, "proj", "session-2026-12-01T10-00-5e6f7a8b.jsonl",
		geminiMetaLine, geminiMsgLine("m1", now.Add(-time.Minute), 100),
		geminiMsgLine("m2", now.Add(-time.Minute), 11))

	g := geminiGroup(t, newGeminiEstimator([]string{a, filepath.Join(t.TempDir(), "absent"), b}), now)
	if got := geminiDetail(t, g, "Week"); got != "111 tok" {
		t.Errorf("Week = %q, want 111 tok", got)
	}
}

// --- Presence and pruning -----------------------------------------------------

// No tmp tree anywhere → no GEMINI heading; an empty tree → a stable zero.
func TestGeminiGroupPresence(t *testing.T) {
	if _, ok := newGeminiEstimator(nil).group(time.Now()); ok {
		t.Error("group returned with no roots")
	}
	missing := filepath.Join(t.TempDir(), "nope")
	if _, ok := newGeminiEstimator([]string{"", missing}).group(time.Now()); ok {
		t.Error("group returned for a missing tree")
	}
	g, ok := newGeminiEstimator([]string{t.TempDir()}).group(time.Now())
	if !ok {
		t.Fatal("no group for an existing, empty tree")
	}
	if got := geminiDetail(t, g, "5 hr"); got != "0 tok" {
		t.Errorf("5 hr = %q, want 0 tok", got)
	}
	if got := geminiDetail(t, g, "24 hr"); got != "0 reqs" {
		t.Errorf("24 hr = %q, want 0 reqs", got)
	}
	if g.Note != geminiUsageNote {
		t.Errorf("Note = %q, want %q", g.Note, geminiUsageNote)
	}
}

// Buckets and dedup keys fall away once they leave the week, so the structure
// tracks a week of activity rather than the archive.
func TestGeminiEstimatorPrunesPastTheWeek(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine, geminiMsgLine("m1", now.Add(-6*24*time.Hour), 100))
	e := newGeminiEstimator([]string{root})
	geminiGroup(t, e, now)
	if len(e.minutes) != 1 || len(e.seen) != 1 {
		t.Fatalf("want one bucket and one key, got %d and %d", len(e.minutes), len(e.seen))
	}
	g := geminiGroup(t, e, now.Add(2*24*time.Hour))
	if len(e.minutes) != 0 || len(e.seen) != 0 {
		t.Errorf("after the week: %d buckets, %d keys; want none", len(e.minutes), len(e.seen))
	}
	if got := geminiDetail(t, g, "Week"); got != "0 tok" {
		t.Errorf("Week = %q, want 0 tok", got)
	}
}

// A deleted session forgets its offset.
func TestGeminiEstimatorForgetsDeletedSessions(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	path := writeGeminiFile(t, root, "proj", "session-2026-12-01T10-00-1a2b3c4d.jsonl",
		geminiMetaLine, geminiMsgLine("m1", now.Add(-time.Minute), 100))
	e := newGeminiEstimator([]string{root})
	geminiGroup(t, e, now)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	geminiGroup(t, e, now)
	if _, ok := e.offsets[path]; ok {
		t.Error("offset kept for a deleted session")
	}
}

// GEMINI_CLI_HOME stands in for the home directory, and .gemini is still
// appended to it — as gemini's own homedir() does.
func TestGeminiTempDirsHonoursCLIHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GEMINI_CLI_HOME", home)
	got := geminiTempDirs()
	want := []string{
		filepath.Join(home, ".gemini", "tmp"),
		filepath.Join(home, ".cache", ".gemini", "tmp"),
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("geminiTempDirs = %v, want %v", got, want)
	}
}
