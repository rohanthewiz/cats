//go:build ghostty

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/orchestration"
)

// The transcript lines a turn is made of, as claude writes them: one record per
// content block, each repeating its message's stop reason.
func replyText(text, stop, at string) string {
	return `{"type":"assistant","timestamp":"` + at + `","message":{"role":"assistant","model":"claude-opus-5-6","stop_reason":"` + stop + `","content":[{"type":"text","text":` + jsonString(text) + `}]}}`
}

// The input is empty on purpose: a call with nothing in it to search for is still
// a call, and has to end an answer like any other.
func replyToolUse() string {
	return `{"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-6","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"TaskList","input":{}}]}}`
}

func replyToolResult() string {
	return `{"type":"user","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":""}]}}`
}

// What counts as the last reply, case by case.
func TestLastClaudeReply(t *testing.T) {
	const at = "2027-01-02T10:00:00Z"
	// A finished turn that the unfinished ones below follow.
	answered := []string{
		userPrompt("first question", ""),
		replyText("First answer.", "end_turn", at),
	}
	cases := []struct {
		name   string
		lines  []string
		text   string
		prompt string
	}{
		{"remarks before a tool call are not the answer", []string{
			userPrompt("why is the build red?", ""),
			replyText("Let me look.", "tool_use", ""), replyToolUse(), replyToolResult(),
			replyText("It is red because of **X**.\n\n| a | b |\n|---|---|", "end_turn", at),
		}, "It is red because of **X**.\n\n| a | b |\n|---|---|", "why is the build red?"},

		{"one answer in several blocks is joined", []string{
			userPrompt("explain", ""), replyToolUse(), replyToolResult(),
			`{"type":"assistant","timestamp":"` + at + `","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"One."},{"type":"thinking","thinking":"hm"},{"type":"text","text":"Two."}]}}`,
			replyText("Three.", "end_turn", at),
		}, "One.\n\nTwo.\n\nThree.", "explain"},

		{"mid-turn, the answer before is given", append(answered[:2:2],
			userPrompt("second question", ""),
			replyText("Looking.", "tool_use", ""), replyToolUse(), replyToolResult(),
		), "First answer.", "first question"},

		{"a remark whose tool call is not written yet", append(answered[:2:2],
			userPrompt("second question", ""), replyText("Looking.", "tool_use", ""),
		), "First answer.", "first question"},

		// Older transcripts have a null stop reason on every record, so the
		// order of the records has to be enough.
		{"no stop reasons", []string{
			userPrompt("q", ""),
			`{"type":"assistant","message":{"stop_reason":null,"content":[{"type":"text","text":"Looking."}]}}`,
			replyToolUse(), replyToolResult(),
			`{"type":"assistant","timestamp":"` + at + `","message":{"stop_reason":null,"content":[{"type":"text","text":"Found it."}]}}`,
		}, "Found it.", "q"},

		{"asked and not answered at all", append(answered[:2:2], userPrompt("second question", "")),
			"First answer.", "first question"},

		{"stopped with Esc, what was said is kept", append(answered[:2:2],
			userPrompt("second question", ""),
			replyText("Half an ans", "", at),
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		), "Half an ans", "second question"},

		{"errors and stand-ins are not the agent's words", append(answered[:2:2],
			userPrompt("second question", ""),
			`{"type":"assistant","isApiErrorMessage":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: 529"}]}}`,
			`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`,
		), "First answer.", "first question"},

		{"a sub-agent's answer is not the pane's", append(answered[:2:2],
			`{"type":"assistant","isSidechain":true,"message":{"stop_reason":"end_turn","content":[{"type":"text","text":"sub-agent report"}]}}`,
		), "First answer.", "first question"},

		// The harness can start a turn of its own. Its reply stands alone, and
		// the prompt is the last thing the user asked.
		{"a reply to a background task stands alone", append(answered[:2:2],
			`{"type":"user","origin":{"kind":"task-notification"},"message":{"role":"user","content":"<task-notification>done</task-notification>"}}`,
			replyText("The build finished.", "end_turn", at),
		), "The build finished.", "first question"},

		{"a message sent mid-turn is the prompt", []string{
			userPrompt("first question", ""), replyToolUse(), replyToolResult(),
			`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":"and the tests?"}}`,
			replyText("Both are green.", "end_turn", at),
		}, "Both are green.", "and the tests?"},

		{"a slash command after the answer changes nothing", append(answered[:2:2],
			userPrompt("<command-name>/model</command-name><command-args>opus</command-args>", ""),
			userPrompt("<local-command-stdout>Set model</local-command-stdout>", ""),
		), "First answer.", "first question"},

		{"nothing answered yet", []string{
			userPrompt("first question", ""), replyText("Looking.", "tool_use", ""), replyToolUse(),
		}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeTranscript(t, t.TempDir(), "-p", "s.jsonl", 0, c.lines...)
			got := lastClaudeReply(path)
			if got.text != c.text || got.prompt != c.prompt {
				t.Fatalf("got %+v\nwant text %q, prompt %q", got, c.text, c.prompt)
			}
			if c.text != "" && got.at != at {
				t.Fatalf("at = %q, want %q", got.at, at)
			}
		})
	}
}

// A long answer comes back whole. Everything else that reads a history shortens
// what it returns, and this is the one that must not.
func TestLastClaudeReplyIsNotClipped(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("A line of the answer.\n", 20_000))
	path := writeTranscript(t, t.TempDir(), "-p", "s.jsonl", 0,
		userPrompt("write a lot", ""), replyText(long, "end_turn", ""))
	if got := lastClaudeReply(path).text; got != long {
		t.Fatalf("got %d bytes, want %d", len(got), len(long))
	}
}

// replyResponder captures the one answer PaneLastReply gives.
type replyResponder struct {
	done bool
	fail string
	res  app.PaneLastReplyResult
}

func (r *replyResponder) WantsReply() bool { return true }
func (r *replyResponder) OK(data any) {
	r.done = true
	r.res, _ = data.(app.PaneLastReplyResult)
}
func (r *replyResponder) Fail(msg string) { r.done, r.fail = true, msg }

// End to end through the orch, as for pane.search_session: the pane's own agent
// is read, and each way of having no reply says which one it is.
func TestPaneLastReply(t *testing.T) {
	o, rt, _ := hookOrch(t)
	projects := t.TempDir()
	o.modelRoots["claude"] = projects
	rt.cwd = "/Users/x/proj"
	path := writeTranscript(t, projects, "-Users-x-proj", "s.jsonl", 0,
		userPrompt("fix the reaper", ""), replyText("Fixed.", "end_turn", "2027-01-02T10:00:00Z"))

	ask := func() app.PaneLastReplyResult {
		t.Helper()
		r := &replyResponder{}
		o.PaneLastReply(r, rt.id)
		waitFor(t, o, func() bool { return r.done })
		if r.fail != "" {
			t.Fatalf("failed: %s", r.fail)
		}
		return r.res
	}

	if res := ask(); !strings.Contains(res.Note, "no coding agent") {
		t.Fatalf("agentless pane: %+v", res)
	}
	o.onPaneAgent(orchestration.PaneAgent{PaneID: rt.id, Agent: "claude", State: "idle"})
	want := app.PaneLastReplyResult{Pane: rt.id, Agent: "claude", Text: "Fixed.",
		At: "2027-01-02T10:00:00Z", Prompt: "fix the reaper"}
	if res := ask(); res != want {
		t.Fatalf("got %+v, want %+v", res, want)
	}
	if err := os.WriteFile(path, []byte(userPrompt("fix the reaper", "")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := ask(); res.Text != "" || !strings.Contains(res.Note, "not finished an answer") {
		t.Fatalf("an unanswered conversation should say so: %+v", res)
	}
	rt.cwd = "/nowhere"
	if res := ask(); !strings.Contains(res.Note, "no claude session") {
		t.Fatalf("no transcript should say so: %+v", res)
	}
	o.onPaneAgent(orchestration.PaneAgent{PaneID: rt.id, Agent: "copilot", State: "idle"})
	if res := ask(); !strings.Contains(res.Note, "cannot read copilot") {
		t.Fatalf("an agent with no reply reader should say so: %+v", res)
	}

	r := &replyResponder{}
	o.PaneLastReply(r, 9999)
	if r.fail == "" {
		t.Fatal("an unknown pane should fail")
	}
}
