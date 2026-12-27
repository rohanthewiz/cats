package orchestration

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fakeBuffer is extract over rows held in memory, recording what was asked for.
func fakeBuffer(rows []string, asked *[]int) func(int) (string, int, error) {
	return func(lines int) (string, int, error) {
		*asked = append(*asked, lines)
		from := 0
		if lines > 0 && lines < len(rows) {
			from = len(rows) - lines
		}
		return strings.Join(rows[from:], "\r\n"), len(rows), nil
	}
}

// repeatRows builds n rows, each ending in its own number, so a test can tell
// which ones survived.
func repeatRows(n int, body string) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = body
	}
	rows[n-1] = body + "LAST"
	return rows
}

func TestFitTextReplyLeavesTextThatFitsAlone(t *testing.T) {
	var asked []int
	rows := repeatRows(5000, strings.Repeat("x", 100))
	text, kept, err := fitTextReply(0, fakeBuffer(rows, &asked))
	if err != nil {
		t.Fatal(err)
	}
	if kept != -1 || text != strings.Join(rows, "\r\n") {
		t.Errorf("kept = %d with %d bytes, want the text untouched", kept, len(text))
	}
	if len(asked) != 1 {
		t.Errorf("extracted %d times, want once", len(asked))
	}
}

// Every reply that comes back has to fit, keep the newest rows, and not throw
// away much more than it must — whether the size comes from the text itself or
// from what JSON makes of it, and whether or not the request named a bound.
func TestFitTextReplyCutsToTheNewestRowsThatFit(t *testing.T) {
	half := maxTextReply / 2
	uneven := repeatRows(4000, "short")
	for i := 3000; i < 4000; i++ { // the weight is all in the newest rows
		uneven[i] = strings.Repeat("\x1b[0m#", 4000)
	}
	uneven[3999] += "LAST"
	for name, tc := range map[string]struct {
		rows  []string
		lines int
	}{
		"long text":               {repeatRows(4000, strings.Repeat("x", 5000)), 0},
		"escapes only":            {repeatRows(4000, strings.Repeat("\x1b", 400)), 0},
		"bounded request":         {repeatRows(4000, strings.Repeat("x", 5000)), 3000},
		"bound past the buffer":   {repeatRows(4000, strings.Repeat("x", 5000)), 1 << 30},
		"heavy rows at the end":   {uneven, 0},
		"two rows, one fits":      {repeatRows(2, strings.Repeat("x", half+1000)), 0},
		"just over, all escapes ": {repeatRows(1000, strings.Repeat("<", maxTextReply/6/1000+1)), 0},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []int
			text, kept, err := fitTextReply(tc.lines, fakeBuffer(tc.rows, &asked))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(text, "LAST") {
				t.Fatalf("the newest row is missing from %d bytes (kept %d)", len(text), kept)
			}
			if got := strings.Count(text, "\r\n") + 1; got != kept {
				t.Errorf("kept = %d, but the text has %d rows", kept, got)
			}
			enc, _ := json.Marshal(text)
			if len(enc) > maxTextReply {
				t.Errorf("encoded text is %d bytes, over the limit of %d", len(enc), maxTextReply)
			}
			if len(enc) < half/2 {
				t.Errorf("encoded text is only %d bytes of a possible %d", len(enc), maxTextReply)
			}
			if len(asked) > 5 {
				t.Errorf("extracted %d times: %v", len(asked), asked)
			}
		})
	}
}

// Text that no number of rows makes small enough is answered with nothing, not
// with an error and not by trying forever.
func TestFitTextReplyGivesUpOnTextItCannotCut(t *testing.T) {
	huge := strings.Repeat("x", maxTextReply+1)
	for name, rows := range map[string]int{"one enormous row": 1, "a viewport, which lines does not shorten": 0} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			text, kept, err := fitTextReply(0, func(int) (string, int, error) {
				calls++
				return huge, rows, nil
			})
			if text != "" || kept != 0 || err != nil || calls != 1 {
				t.Errorf("got %d bytes, kept %d, err %v after %d calls; want nothing after one", len(text), kept, err, calls)
			}
		})
	}
}

func TestFitTextReplyPassesAnErrorOn(t *testing.T) {
	want := errors.New("no such row")
	if _, _, err := fitTextReply(0, func(int) (string, int, error) { return "", 0, want }); !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
}

// A reply at the limit has to fit everything it is carried in afterwards: the
// frame itself, the seed of a cold restore, and base64 for a remote pane's
// catctl.
func TestMaxTextReplyFitsWhatCarriesIt(t *testing.T) {
	text := strings.Repeat("x", maxTextReply-2) // less the quotes
	if n := encodedTextSize(text); n > maxTextReply {
		t.Fatalf("test text encodes to %d bytes, over the limit", n)
	}
	seed := NewCreatePane(1, 80, 24)
	seed.InitialHistory = text
	seed.Cwd = "/" + strings.Repeat("d", 4096)
	seed.Env = map[string]string{"CATS_PLUGIN_ENV": strings.Repeat("e", 32<<10)}
	line, err := json.Marshal(map[string]any{"id": "1", "ok": true, "data": map[string]string{"text": text}})
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]any{
		"pane_text":     NewPaneText(1, text),
		"create_pane":   seed,
		"control_reply": NewControlReply(1, line),
	} {
		if _, err := EncodeMessage(m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
