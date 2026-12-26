//go:build ghostty

package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/orchestration"
)

func mustQuery(t *testing.T, q string, matchCase bool, limit int) *sessionQuery {
	t.Helper()
	sq, err := newSessionQuery(q, matchCase, limit)
	if err != nil {
		t.Fatal(err)
	}
	return sq
}

// Every part of a conversation is searched and labelled with who it came from,
// newest first, and the records that are not the pane's conversation are not.
func TestSearchClaudeTranscriptKinds(t *testing.T) {
	path := writeTranscript(t, t.TempDir(), "-p", "s.jsonl", 0,
		userPrompt("where is the needle", "2026-10-10T10:00:00Z"),
		`{"type":"assistant","timestamp":"2026-10-10T10:00:01Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"needle thoughts"},{"type":"text","text":"I'll look for the needle."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"grep -rn needle .","needle_key":7,"description":"Search"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":"a.go:3: needle"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"t2","type":"tool_result","content":[{"type":"text","text":"block needle"},{"type":"image","source":{}}]}]}}`,
		// Not the pane's conversation, or not something anyone wrote or read.
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"a needle in a skill body"}}`,
		`{"type":"user","isSidechain":true,"message":{"role":"user","content":"a sub-agent's needle"}}`,
		`{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"a sub-agent's needle"}]}}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"the needle, summarised"}}`,
		`{"type":"queue-operation","operation":"enqueue","content":"also the needle, \"user\""}`,
		`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"task-notification","origin":{"kind":"task-notification"},"prompt":"needle done"}}`,
		// A message sent mid-turn is recorded only as an attachment.
		`{"type":"attachment","timestamp":"2026-10-10T10:00:09Z","attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":"also the needle's eye"}}`,
	)

	hits, total := searchClaudeTranscript(path, mustQuery(t, "NEEDLE", false, 50))
	want := []app.SessionMatch{
		{Kind: app.SessionPrompt, At: "2026-10-10T10:00:09Z", Text: "also the needle's eye", Count: 1},
		{Kind: app.SessionOutput, Text: "block needle\n[image]", Count: 1},
		{Kind: app.SessionOutput, Text: "a.go:3: needle", Count: 1},
		{Kind: app.SessionTool, Tool: "Bash", At: "2026-10-10T10:00:01Z", Text: "grep -rn needle .\nSearch", Count: 1},
		{Kind: app.SessionReply, At: "2026-10-10T10:00:01Z", Text: "I'll look for the needle.", Count: 1},
		{Kind: app.SessionPrompt, At: "2026-10-10T10:00:00Z", Text: "where is the needle", Count: 1},
	}
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("hits:\n%+v\nwant:\n%+v", hits, want)
	}
	if total != len(want) {
		t.Fatalf("total = %d, want %d", total, len(want))
	}

	// The limit caps what is returned and not what is counted.
	hits, total = searchClaudeTranscript(path, mustQuery(t, "needle", false, 2))
	if len(hits) != 2 || total != len(want) || hits[0].Text != "also the needle's eye" {
		t.Fatalf("limit 2: %d hits of %d, first %+v", len(hits), total, hits[0])
	}
}

// What a query matches: literal characters, any case unless asked otherwise, and
// any whitespace where it has some.
func TestSessionQueryMatch(t *testing.T) {
	cases := []struct {
		q         string
		matchCase bool
		text      string
		count     int
	}{
		{"foo.bar(", false, "call Foo.Bar(x) then foo.bar(y)", 2},
		{"foo.bar(", false, "fooxbar(", 0},
		{"Foo", true, "foo Foo", 1},
		{"the  build", false, "The\n    build", 1},
		{"  build ", false, "rebuild", 1},
		{"naïve É", false, "NAÏVE é", 1},
		{"日本", false, "日本語、日本", 2},
	}
	for _, c := range cases {
		_, n := mustQuery(t, c.q, c.matchCase, 1).match(c.text)
		if n != c.count {
			t.Errorf("%q (case %v) in %q: %d matches, want %d", c.q, c.matchCase, c.text, n, c.count)
		}
	}
}

// A long message comes back as the part around its first match, cut on character
// boundaries, with both cuts marked and every occurrence still counted.
func TestSessionQueryExcerpt(t *testing.T) {
	text := strings.Repeat("é", 5000) + "needle" + strings.Repeat("ü", 5000) + "needle"
	got, n := mustQuery(t, "needle", false, 1).match(text)
	if n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	if !utf8.ValidString(got) {
		t.Fatal("the excerpt was cut inside a character")
	}
	want := "…" + strings.Repeat("é", searchContextBefore) + "needle" + strings.Repeat("ü", searchContextAfter) + "…"
	if got != want {
		t.Fatalf("excerpt is %d runes, want %d", utf8.RuneCountInString(got), utf8.RuneCountInString(want))
	}
	if got, _ := mustQuery(t, "short", false, 1).match("a short one"); got != "a short one" {
		t.Fatalf("a short message is returned whole, got %q", got)
	}
}

func TestJSONStrings(t *testing.T) {
	got := jsonStrings([]byte(`{"file_path":"/a.go","n":3,"edits":[{"old":"x","new":"y"},"z"],"deep":{"k":"v"},"last":"w"}`))
	if want := "/a.go\nx\ny\nz\nv\nw"; got != want {
		t.Fatalf("values = %q, want %q", got, want)
	}
	if got := jsonStrings([]byte(`{"a":"kept","b":`)); got != "kept" {
		t.Fatalf("a malformed tail keeps what was read, got %q", got)
	}
	if got := jsonStrings(nil); got != "" {
		t.Fatalf("no input = %q", got)
	}
}

// searchResponder captures the one answer PaneSearchSession gives.
type searchResponder struct {
	done bool
	fail string
	res  app.PaneSearchSessionResult
}

func (r *searchResponder) WantsReply() bool { return true }
func (r *searchResponder) OK(data any) {
	r.done = true
	r.res, _ = data.(app.PaneSearchSessionResult)
}
func (r *searchResponder) Fail(msg string) { r.done, r.fail = true, msg }

// End to end through the orch, as for pane.prompts: the transcript of the pane's
// own agent is read, and "nothing matched" is told apart from "could not look".
func TestPaneSearchSession(t *testing.T) {
	o, rt, _ := hookOrch(t)
	projects := t.TempDir()
	o.modelRoots["claude"] = projects
	rt.cwd = "/Users/x/proj"
	writeTranscript(t, projects, "-Users-x-proj", "s.jsonl", 0, userPrompt("fix the flaky reaper", ""))

	ask := func(q string) *searchResponder {
		t.Helper()
		r := &searchResponder{}
		o.PaneSearchSession(r, rt.id, app.PaneSearchSessionParams{Query: q, Limit: 5})
		waitFor(t, o, func() bool { return r.done })
		if r.fail != "" {
			t.Fatalf("%q failed: %s", q, r.fail)
		}
		return r
	}

	if r := ask("flaky"); !strings.Contains(r.res.Note, "no coding agent") {
		t.Fatalf("agentless pane: %+v", r.res)
	}
	o.onPaneAgent(orchestration.PaneAgent{PaneID: rt.id, Agent: "claude", State: "idle"})
	if r := ask("flaky"); r.res.Total != 1 || r.res.Agent != "claude" || r.res.Note != "" ||
		len(r.res.Matches) != 1 || r.res.Matches[0].Text != "fix the flaky reaper" {
		t.Fatalf("a match: %+v", r.res)
	}
	if r := ask("absent"); r.res.Total != 0 || r.res.Matches == nil || r.res.Note != "" {
		t.Fatalf("no match should be an empty list with no note: %+v", r.res)
	}
	rt.cwd = "/nowhere"
	if r := ask("flaky"); !strings.Contains(r.res.Note, "no claude session") {
		t.Fatalf("no transcript should say so: %+v", r.res)
	}
	o.onPaneAgent(orchestration.PaneAgent{PaneID: rt.id, Agent: "copilot", State: "idle"})
	if r := ask("flaky"); !strings.Contains(r.res.Note, "cannot search copilot") {
		t.Fatalf("an agent with no search reader should say so: %+v", r.res)
	}

	r := &searchResponder{}
	o.PaneSearchSession(r, 9999, app.PaneSearchSessionParams{Query: "x", Limit: 5})
	if r.fail == "" {
		t.Fatal("an unknown pane should fail")
	}
}

// BenchmarkSearchClaudeTranscript times a search of a real transcript, named by
// CATS_BENCH_TRANSCRIPT. The find bar searches again as its query is typed, so
// this is the number that says whether reading the file each time holds up.
func BenchmarkSearchClaudeTranscript(b *testing.B) {
	path := os.Getenv("CATS_BENCH_TRANSCRIPT")
	if path == "" {
		b.Skip("set CATS_BENCH_TRANSCRIPT to a transcript")
	}
	q, _ := newSessionQuery("the build", false, 50)
	for b.Loop() {
		_, n := searchClaudeTranscript(path, q)
		b.ReportMetric(float64(n), "matches")
	}
}
