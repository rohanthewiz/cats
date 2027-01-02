//go:build ghostty

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/rohanthewiz/cats/internal/app"
)

// pane.search_session: find text in the conversation a pane's coding agent is
// holding, for the browser's find bar over an agent pane and for
// `catctl search-session`.
//
// Why the history and not the terminal. A search of a shell pane reads the
// emulator's scrollback, and for an agent drawing on the main screen that works
// too. Claude Code's fullscreen renderer draws on the ALTERNATE screen, which
// keeps no scrollback at all:
//
//	                    main screen             alternate screen
//	emulator holds      scrollback + screen     the rows on screen, only
//	capture returns     the whole output        one screenful
//	the conversation    is in the terminal      is in the agent's own history
//
// So the history file is the only complete copy, and it is the one pane.prompts
// and the pane's model are already read from, located the same way (hook session
// id, detected session id, newest under the cwd: claudeTranscript).
//
// It is also a better text to search than the screen would be. The screen folds
// tool output away ("Ran 3 shell commands"), wraps prose at the pane's width and
// indents it, and starts over after a compaction. The history has all of it, as
// it was written.

// searchTailBytes bounds the history read, newest end first. The largest
// transcripts on a well-used machine run to a few tens of megabytes, so in
// practice this is the whole conversation; the bound exists so a runaway file
// cannot take catway's memory with it.
const searchTailBytes = 64 << 20

// The part of a message sent back is a window around its first match: enough
// before it to see what was being talked about, and more after it, because
// reading goes that way. In runes, so a cut never splits a character.
const (
	searchContextBefore = 600
	searchContextAfter  = 2400
)

// sessionQuery is one search, compiled once and applied to every message.
type sessionQuery struct {
	re    *regexp.Regexp
	gate  string // the longest word, lower-cased: see mayMatch
	limit int
}

// newSessionQuery compiles a plain-text query. The words are matched literally
// and the whitespace between them loosely (see app.PaneSearchSessionParams).
//
// The browser marks the occurrences in the text it gets back with a pattern it
// builds by the same rule (findPattern, web/js/23-find.js). A change to what
// matches here has to be made there too, or the marks drift from the results.
func newSessionQuery(q string, matchCase bool, limit int) (*sessionQuery, error) {
	words := strings.Fields(q)
	gate := ""
	for i, w := range words {
		if len(w) > len(gate) {
			gate = w
		}
		words[i] = regexp.QuoteMeta(w)
	}
	pat := strings.Join(words, `\s+`)
	if !matchCase {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, err // QuoteMeta leaves only an over-long query to fail here
	}
	return &sessionQuery{re: re, gate: strings.ToLower(gate), limit: limit}, nil
}

// mayMatch rules a message out cheaply. Go's regexp has no fast path for a
// case-insensitive literal and walks the text rune by rune, while lower-casing
// and a substring search are both bulk operations, and nearly every message of a
// long conversation does not match.
func (q *sessionQuery) mayMatch(text string) bool {
	return strings.Contains(strings.ToLower(text), q.gate)
}

// match reports the query's occurrences in one message: how many there are, and
// the text around the first. count 0 means the message does not match.
func (q *sessionQuery) match(text string) (excerpt string, count int) {
	if !q.mayMatch(text) {
		return "", 0
	}
	at := q.re.FindAllStringIndex(text, -1)
	if len(at) == 0 {
		return "", 0
	}
	return excerptAround(text, at[0][0], at[0][1]), len(at)
}

// excerptAround is text cut down to the window around [start, end), with "…"
// marking each end that was cut. The match itself is never cut into, and
// everything before the window holds no match (start is the first one), so the
// first occurrence a reader finds in the excerpt is the one it was cut around.
func excerptAround(text string, start, end int) string {
	from, to := start, end
	for n := 0; n < searchContextBefore && from > 0; n++ {
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	for n := 0; n < searchContextAfter && to < len(text); n++ {
		_, size := utf8.DecodeRuneInString(text[to:])
		to += size
	}
	out := text[from:to]
	if from > 0 {
		out = "…" + out
	}
	if to < len(text) {
		out += "…"
	}
	return out
}

// PaneSearchSession implements app.Backend: answer pane.search_session.
//
// As in PanePrompts, a pane whose conversation cannot be read is an OK with a
// Note, and the read runs off the loop goroutine: it goes through the whole
// history, which takes long enough to notice on a large one.
func (o *orch) PaneSearchSession(r app.Responder, pane uint32, p app.PaneSearchSessionParams) {
	rt := o.panes[pane]
	if rt == nil {
		r.Fail(fmt.Sprintf("unknown pane %d", pane))
		return
	}
	agent, _ := rt.effectiveAgent()
	res := app.PaneSearchSessionResult{Pane: pane, Agent: agent, Matches: []app.SessionMatch{}}
	resolver, root := modelResolvers[agent], o.modelRoots[agent]
	if res.Note = o.historyNote(pane, agent, resolver.search != nil,
		"cats cannot search "+agent+"'s sessions"); res.Note != "" {
		r.OK(res)
		return
	}
	q, err := newSessionQuery(p.Query, p.Case, p.Limit)
	if err != nil {
		r.Fail("bad query: " + err.Error())
		return
	}

	// Copied out of rt here for the reason PanePrompts gives: rt is loop-owned.
	cwd, session, search := rt.historyCwd(agent), rt.historySession(agent), resolver.search
	go func() {
		hits, total, found := search(root, cwd, session, q)
		o.post(func() {
			if !found {
				res.Note = "no " + agent + " session was found for this pane"
			}
			if len(hits) > 0 {
				res.Matches = hits
			}
			res.Total = total
			r.OK(res)
		})
	}()
}

// --- claude (no orch state; runs off the loop goroutine) ----------------------

// claudeSearch finds q in the pane's claude transcript, newest message first.
func claudeSearch(projects, cwd, session string, q *sessionQuery) ([]app.SessionMatch, int, bool) {
	path := claudeTranscript(projects, cwd, session)
	if path == "" {
		return nil, 0, false
	}
	hits, total := searchClaudeTranscript(path, q)
	return hits, total, true
}

// searchClaudeTranscript walks a transcript backwards. It goes all the way to
// the start even once it has as many matches as were asked for, because the
// count of the rest is part of the answer.
func searchClaudeTranscript(path string, q *sessionQuery) (hits []app.SessionMatch, total int) {
	lines := tailLinesN(path, searchTailBytes)
	for i := len(lines) - 1; i >= 0; i-- {
		msgs := claudeMessages(lines[i])
		for j := len(msgs) - 1; j >= 0; j-- {
			m := msgs[j]
			excerpt, count := q.match(m.Text)
			if count == 0 {
				continue
			}
			total++
			if len(hits) < q.limit {
				m.Text, m.Count = excerpt, count
				hits = append(hits, m)
			}
		}
	}
	return hits, total
}

// claudeSearchRecord is the slice of a transcript line that searchable text is
// read from: claudeUserRecord's fields, plus the two that only matter here.
type claudeSearchRecord struct {
	claudeUserRecord
	// IsCompactSummary marks the recap claude writes to itself when a
	// conversation is compacted. It is recorded as a user turn, but nobody typed
	// it, and it repeats what the messages before it said, so a search would find
	// everything twice.
	IsCompactSummary bool `json:"isCompactSummary"`
	// Attachment is set on "attachment" records. The one kind that is
	// conversation is queued_command: a message the user sent while claude was
	// still working, which claude folds into the running turn and so never writes
	// as a user turn of its own.
	Attachment struct {
		Type        string          `json:"type"`
		CommandMode string          `json:"commandMode"`
		Prompt      json.RawMessage `json:"prompt"`
		Origin      struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
}

// claudeSearchBlock is one block of an array-shaped content, with the fields of
// every block type that carries text.
type claudeSearchBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`    // text
	Name    string          `json:"name"`    // tool_use
	Input   json.RawMessage `json:"input"`   // tool_use
	Content json.RawMessage `json:"content"` // tool_result: a string, or blocks
}

// claudeMessages is the searchable text of one transcript line, in the order it
// was written: nothing for the bookkeeping records that make up much of a
// transcript, one entry for a typed prompt, and one per block for a reply.
//
//	type "user", string or text blocks   → prompt  (claudePromptText decides what
//	                                       was really asked and what claude or its
//	                                       harness recorded as a user turn)
//	type "user", tool_result blocks      → output
//	type "assistant", text block         → reply
//	type "assistant", tool_use block     → tool    (the string values of its input)
//	type "attachment", queued_command    → prompt
//
// Thinking blocks are left out: claude does not show them, so nobody is looking
// for something they read there. Sub-agents' turns are not the pane's
// conversation, as for pane.prompts.
func claudeMessages(line []byte) []app.SessionMatch {
	// Cheap gate before the decode, on the quoted value alone for the reason
	// lastClaudePrompts gives.
	if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"assistant"`)) &&
		!bytes.Contains(line, []byte(`"queued_command"`)) {
		return nil
	}
	var rec claudeSearchRecord
	if err := json.Unmarshal(line, &rec); err != nil || rec.IsSidechain || rec.IsCompactSummary {
		return nil
	}
	one := func(kind, tool, text string) []app.SessionMatch {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []app.SessionMatch{{Kind: kind, Tool: tool, At: rec.Timestamp, Text: text}}
	}

	switch rec.Type {
	case "attachment":
		if text, ok := claudeQueuedPrompt(rec); ok {
			return one(app.SessionPrompt, "", text)
		}
		return nil

	case "user":
		if text, ok := claudePromptText(rec.claudeUserRecord); ok {
			return one(app.SessionPrompt, "", text)
		}
		var out []app.SessionMatch
		for _, b := range claudeBlocks(rec.Message.Content) {
			if b.Type != "tool_result" {
				continue
			}
			// claudeContentText reads both shapes a result comes in. Its refusal
			// of a nested tool_result cannot arise here.
			text, _ := claudeContentText(b.Content)
			out = append(out, one(app.SessionOutput, "", text)...)
		}
		return out

	case "assistant":
		var out []app.SessionMatch
		for _, b := range claudeBlocks(rec.Message.Content) {
			switch b.Type {
			case "text":
				out = append(out, one(app.SessionReply, "", b.Text)...)
			case "tool_use":
				out = append(out, one(app.SessionTool, b.Name, jsonStrings(b.Input))...)
			}
		}
		return out
	}
	return nil
}

// claudeQueuedPrompt is the message an attachment record carries when it is one
// the user sent while claude was working (see claudeSearchRecord.Attachment).
func claudeQueuedPrompt(rec claudeSearchRecord) (string, bool) {
	a := rec.Attachment
	if a.Type != "queued_command" || a.CommandMode != "prompt" ||
		(a.Origin.Kind != "" && a.Origin.Kind != "human") {
		return "", false
	}
	text, _ := claudeContentText(a.Prompt)
	return text, strings.TrimSpace(text) != ""
}

// claudeBlocks is a record's content as blocks, nil when it is a bare string.
func claudeBlocks(raw json.RawMessage) []claudeSearchBlock {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var blocks []claudeSearchBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	return blocks
}

// jsonStrings is every string VALUE in a JSON document, one per line, in the
// order written. That is what a tool call says that anyone would look for: the
// command, the path, the text written. The keys are the tool's vocabulary
// ("file_path", "old_string"), and searching them would match every call.
//
// It walks tokens rather than decoding into a map because a map loses the order,
// and an edit whose replacement is listed before the original reads backwards.
func jsonStrings(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var out []string
	// One entry per open container: whether it is an object, and if so whether
	// the next string is a key.
	type level struct{ object, key bool }
	var stack []level
	for {
		tok, err := dec.Token()
		if err != nil {
			break // the end, or a malformed tail: keep what was read
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = stack[:len(stack)-1]
			continue
		}
		// Any other token is a key or a value. Inside an object the two
		// alternate, and a value that opens a container counts as the value.
		isKey := false
		if n := len(stack); n > 0 && stack[n-1].object {
			isKey = stack[n-1].key
			stack[n-1].key = !isKey
		}
		switch v := tok.(type) {
		case json.Delim:
			stack = append(stack, level{object: v == '{', key: v == '{'})
		case string:
			if !isKey && v != "" {
				out = append(out, v)
			}
		}
	}
	return strings.Join(out, "\n")
}
