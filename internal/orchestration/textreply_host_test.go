//go:build ghostty

package orchestration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/terminal"
)

// TestPlainCaptureAlwaysFits is the other half of maxScrollbackBytes' bargain:
// however wide the pane, and with every cell the most expensive character JSON
// has, a plain read of a full buffer is never cut. Find in a pane counts rows
// from the top of that text, so a cut one would send it to the wrong places.
func TestPlainCaptureAlwaysFits(t *testing.T) {
	for _, cols := range []int{20, 80, 107, 215, 400} {
		t.Run(fmt.Sprintf("%d columns", cols), func(t *testing.T) {
			e, err := terminal.New(uint16(cols), 50)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			line := strings.Repeat("<", cols) + "\r\n"
			// 7 MB is at most 875,000 cells of 8 bytes, so this overfills any width.
			if _, err := e.Write([]byte(strings.Repeat(line, 900_000/cols))); err != nil {
				t.Fatal(err)
			}
			text, err := e.ExtractText(terminal.TextRecent, 0, false, false)
			if err != nil {
				t.Fatal(err)
			}
			enc, _ := json.Marshal(text)
			t.Logf("%d rows, %d KiB as JSON of %d", strings.Count(text, "\n")+1, len(enc)>>10, maxTextReply>>10)
			if len(enc) > maxTextReply {
				t.Errorf("a full buffer encodes to %d bytes, over the reply limit of %d", len(enc), maxTextReply)
			}
		})
	}
}

// TestHostCutsAnOversizeCapture: a pane full of cell-by-cell colour (an image
// drawn in half blocks) has more styled text than a frame can carry. The reply
// has to come back cut to the newest rows, on a connection that is still up. Sent
// whole it would end the connection (see emit), and catway's history sweep would
// ask for it again a minute after every reconnect.
func TestHostCutsAnOversizeCapture(t *testing.T) {
	c := startTestHost(t)

	// 3000 rows of 200 cells, no two neighbours alike: about 35 MB as VT in JSON.
	var row strings.Builder
	for x := range 200 {
		fmt.Fprintf(&row, "\x1b[38;2;%d;120;200;48;2;200;%d;130m▀", 100+x%8, 200+x%8)
	}
	art := filepath.Join(t.TempDir(), "art")
	if err := os.WriteFile(art, []byte(strings.Repeat(row.String()+"\x1b[0m\r\n", 3000)+"THE-END"), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := NewCreatePane(21, 200, 20)
	cp.Command = "/bin/sh"
	cp.Args = []string{"-c", `cat "$0"; sleep 30`, art}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	waitForText(t, c, 21, "THE-END")

	capture := func(lines uint32) string {
		t.Helper()
		if err := WriteMessage(c, NewRequestText(21, uint8(terminal.TextRecent), lines, true, false)); err != nil {
			t.Fatalf("request_text: %v", err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			typ, payload := readEvent(t, c)
			switch typ {
			case MsgPaneText:
				var pt PaneText
				if err := json.Unmarshal(payload, &pt); err != nil {
					t.Fatalf("decode pane_text: %v", err)
				}
				return pt.Text
			case MsgError:
				t.Fatalf("unexpected error event: %s", payload)
			}
		}
		t.Fatal("never received pane_text")
		return ""
	}

	// The whole buffer, then what the history sweep asks for by default. The
	// second also proves the first left the connection usable.
	for _, lines := range []uint32{0, 2000} {
		text := capture(lines)
		if !strings.Contains(text, "THE-END") {
			t.Errorf("lines %d: the newest row is missing from %d bytes", lines, len(text))
		}
		if rows := strings.Count(text, "\n"); rows < 100 || rows >= 2000 {
			t.Errorf("lines %d: got %d rows, want a good part of them but not all", lines, rows)
		}
	}
	// A request that fits is answered in full.
	if rows := strings.Count(capture(50), "\n") + 1; rows != 50 {
		t.Errorf("lines 50: got %d rows", rows)
	}
}
