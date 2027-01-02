//go:build ghostty

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/rohanthewiz/cats/internal/app"
)

// pane.last_reply: the last answer a pane's coding agent gave, for a program
// that wants to keep it (GoNotes' capture-to-note) and for `catctl reply`.
//
// It reads the agent's history rather than the terminal for the reason
// agentsearch.go gives, and the file is found the same way. What this adds is
// deciding which of the many things an agent writes in a turn is its answer.
//
// # What counts as the answer
//
// A turn is a prompt, then any number of tool calls with remarks between them,
// then the text that ends it. Claude records each block on a line of its own:
//
//	user       prompt          "why is the build red?"   ◀── Prompt
//	assistant  text            "Let me look at the log."      a remark
//	assistant  tool_use        Bash
//	user       tool_result
//	assistant  text            "The build is red because…" ◀─ the answer
//	                                                          (end of turn)
//
// The answer is the text after the turn's last tool call. The file is read from
// its end, so the rule becomes: collect text until something that is not text,
// and discard a turn whose newest record is a tool call, because that turn has
// not been answered (claude is still working, or was stopped). Reading on from
// there reaches the turn before, whose answer is the one to give.
//
// An agent that writes its answer, calls one more tool and then says "Done."
// yields "Done.". No rule on structure can tell that from a remark followed by
// an answer, and it is rare: of 508 finished turns in real transcripts
// (2027-01-02), none ended in under 200 characters after more than 1,000.

// agentReply is one finished answer, and the prompt it answers.
type agentReply struct {
	text   string
	at     string // RFC 3339, the agent's clock; "" when not recorded
	prompt string // "" when the prompt was not found
}

// PaneLastReply implements app.Backend: answer pane.last_reply.
//
// As in PanePrompts, everything that stops the read is an OK with a Note, and
// the read itself runs off the loop goroutine.
func (o *orch) PaneLastReply(r app.Responder, pane uint32) {
	rt := o.panes[pane]
	if rt == nil {
		r.Fail(fmt.Sprintf("unknown pane %d", pane))
		return
	}
	agent, _ := rt.effectiveAgent()
	res := app.PaneLastReplyResult{Pane: pane, Agent: agent}
	resolver, root := modelResolvers[agent], o.modelRoots[agent]
	if res.Note = o.historyNote(pane, agent, resolver.reply != nil,
		"cats cannot read "+agent+"'s replies"); res.Note != "" {
		r.OK(res)
		return
	}

	// Copied out of rt here for the reason PanePrompts gives: rt is loop-owned.
	cwd, session, read := rt.historyCwd(agent), rt.historySession(agent), resolver.reply
	go func() {
		reply, found := read(root, cwd, session)
		o.post(func() {
			switch {
			case !found:
				res.Note = "no " + agent + " session was found for this pane"
			case reply.text == "":
				res.Note = agent + " has not finished an answer in this conversation yet"
			}
			res.Text, res.At, res.Prompt = reply.text, reply.at, reply.prompt
			r.OK(res)
		})
	}()
}

// --- claude (no orch state; runs off the loop goroutine) ----------------------

// claudeReply is the last finished answer in the pane's claude transcript.
func claudeReply(projects, cwd, session string) (agentReply, bool) {
	path := claudeTranscript(projects, cwd, session)
	if path == "" {
		return agentReply{}, false
	}
	return lastClaudeReply(path), true
}

// claudeReplyRecord is a transcript line as the reply reader needs it: what the
// search reads, plus the fields that tell an answer from other assistant text.
type claudeReplyRecord struct {
	claudeSearchRecord
	// IsAPIErrorMessage marks "API Error: 529 …", which claude records as
	// though the model had said it.
	IsAPIErrorMessage bool `json:"isApiErrorMessage"`
	// Message repeats the embedded record's field, which it shadows, to read
	// two more keys of the same object.
	Message struct {
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

// lastClaudeReply walks the transcript backwards to the last finished answer,
// then on to the prompt it answers. The state is one of:
//
//	seeking     nothing collected yet
//	collecting  parts holds text, newest first, and the answer may go on
//	closed      the answer is whole, and only its prompt is still wanted
//
// with unanswered set while seeking through a turn that ended on a tool call.
func lastClaudeReply(path string) agentReply {
	var (
		out        agentReply
		parts      []string
		closed     bool
		unanswered bool
	)
	// finish assembles what was collected. The parts are separate text blocks
	// of one answer, which claude shows as separate paragraphs.
	finish := func() agentReply {
		slices.Reverse(parts)
		out.text = strings.Join(parts, "\n\n")
		return out
	}
	// toolBoundary is a tool call or its result: text before it is a remark,
	// so it ends an answer being collected, and without one it says that this
	// turn has none.
	toolBoundary := func() {
		if len(parts) > 0 {
			closed = true
		} else {
			unanswered = true
		}
	}

	lines := tailLinesN(path, searchTailBytes)
	for i := len(lines) - 1; i >= 0; i-- {
		// Cheap gate before the decode, as in claudeMessages.
		if !bytes.Contains(lines[i], []byte(`"user"`)) && !bytes.Contains(lines[i], []byte(`"assistant"`)) &&
			!bytes.Contains(lines[i], []byte(`"queued_command"`)) {
			continue
		}
		var rec claudeReplyRecord
		if err := json.Unmarshal(lines[i], &rec); err != nil || rec.IsSidechain {
			continue
		}

		switch rec.Type {
		case "assistant":
			// "<synthetic>" is text claude wrote in the model's place ("No
			// response requested."), not an answer either.
			if closed || rec.IsAPIErrorMessage || rec.Message.Model == "<synthetic>" {
				continue
			}
			blocks := claudeBlocks(rec.Message.Content)
			for j := len(blocks) - 1; j >= 0 && !closed; j-- {
				switch b := blocks[j]; b.Type {
				case "tool_use":
					toolBoundary()
				case "text":
					text := strings.TrimSpace(b.Text)
					if text == "" || unanswered {
						continue
					}
					// A message that stopped to use a tool says so on each of
					// its records. That catches a remark whose tool call has
					// not been written to the file yet.
					if len(parts) == 0 && rec.Message.StopReason == "tool_use" {
						unanswered = true
						continue
					}
					if len(parts) == 0 {
						out.at = rec.Timestamp
					}
					parts = append(parts, text)
				}
			}

		case "user", "attachment":
			if prompt, ok := claudeRecordPrompt(rec); ok {
				if len(parts) > 0 {
					out.prompt = clipPrompt(prompt)
					return finish()
				}
				unanswered = false // the turn before this one is next
				continue
			}
			if rec.Type == "attachment" {
				continue // bookkeeping: claude writes these anywhere in a turn
			}
			if claudeIsToolResult(rec.Message.Content) {
				toolBoundary()
				continue
			}
			// Any other user record is something the harness put in: a hook's
			// feedback, a background task finishing, the recap at a compaction.
			// Claude answers those too, so what follows one is a reply of its
			// own and what precedes it is not part of that reply.
			if len(parts) > 0 {
				closed = true
			} else {
				unanswered = false
			}
		}
	}
	return finish()
}

// claudeRecordPrompt is the prompt a record carries, if it carries one: a typed
// user turn, or a message sent while claude was working, which is recorded only
// as an attachment (see claudeSearchRecord.Attachment).
func claudeRecordPrompt(rec claudeReplyRecord) (string, bool) {
	if rec.IsCompactSummary {
		return "", false
	}
	if rec.Type == "attachment" {
		return claudeQueuedPrompt(rec.claudeSearchRecord)
	}
	u := rec.claudeUserRecord
	u.Message.Content = rec.Message.Content // shadowed, so never decoded there
	return claudePromptText(u)
}

// claudeIsToolResult reports whether a user record answers a tool call.
func claudeIsToolResult(content json.RawMessage) bool {
	return slices.ContainsFunc(claudeBlocks(content), func(b claudeSearchBlock) bool {
		return b.Type == "tool_result"
	})
}
