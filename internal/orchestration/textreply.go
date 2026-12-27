package orchestration

import "encoding/json"

// maxTextReply bounds the text of one pane_text, measured as JSON, the way it
// travels. It is below MaxFrameSize because the frame carrying the reply is not
// the only one the text has to fit:
//
//	cathost ──pane_text──▶ catway ──create_pane.initial_history──▶ cathost
//	                         │        a cold restore's seed: the same text next
//	                         │        to the pane's cwd, command and environment
//	                         └──control_reply──▶ cathost ──▶ a remote pane's catctl
//	                                  the same text again as base64, so 4/3 the size
//
// Three quarters of a frame is what base64 leaves room for, and the 64 KiB is for
// the envelope around it. A seed that did not fit would be the worst of the
// three: catway logs and drops a message it cannot encode, so the restored pane
// would never get a shell.
const maxTextReply = MaxFrameSize*3/4 - 64<<10

// fitTextReply runs extract and, when the text is too big for one reply, runs it
// again for fewer lines until it fits. It keeps the newest rows, which is what
// "the last N lines" means and what a restored pane needs most.
//
// extract(lines) returns the last lines rows (0 = all of them) and how many rows
// the buffer holds, or 0 rows for text that lines does not shorten.
//
// kept is the number of rows the text was cut to, or -1 when nothing was cut.
// Text that cannot be cut to fit comes back empty with kept 0: replies are
// matched to requests in order, so each request has to get one.
//
// Only text with styles is ever cut. Colours that change at every cell (an image
// drawn in half blocks, say) cost some 60 bytes a cell as VT, so 2000 rows of
// them come to 12 MB at 107 columns and 25 MB at 215. Plain text cannot get
// there: maxScrollbackBytes (internal/terminal) is chosen so that it fits.
//
// The rows are extracted again rather than cut out of the text already in hand,
// because VT text carries its state forward: a row cut loose from the ones above
// it would lose the colours they had set.
func fitTextReply(lines int, extract func(lines int) (text string, rows int, err error)) (text string, kept int, err error) {
	text, rows, err := extract(lines)
	if err != nil {
		return "", 0, err
	}
	size := encodedTextSize(text)
	if size <= maxTextReply {
		return text, -1, nil
	}
	if lines <= 0 || lines > rows {
		lines = rows
	}
	for size > maxTextReply {
		if lines <= 1 {
			return "", 0, nil // one row too big on its own, or text lines cannot shorten
		}
		// The share of the rows that would fit if they were all alike, less a
		// tenth because they are not: a second pass is then usually the last.
		// It is always fewer than before, so this ends.
		lines = max(1, int(int64(lines)*maxTextReply/int64(size)*9/10))
		if text, _, err = extract(lines); err != nil {
			return "", 0, err
		}
		size = encodedTextSize(text)
	}
	return text, lines, nil
}

// encodedTextSize is how many bytes s takes as a JSON string. JSON never makes
// text shorter and never makes a byte longer than six (ESC and "<" are sent as
// \u001b and \u003c), so text far from the limit on either side is not encoded
// just to be measured; the result is then only a lower bound, which is enough to
// tell which side it is on.
func encodedTextSize(s string) int {
	if len(s) <= maxTextReply/6-1 || len(s) > maxTextReply {
		return len(s)
	}
	b, err := json.Marshal(s)
	if err != nil { // cannot happen for a string
		return len(s)
	}
	return len(b)
}
