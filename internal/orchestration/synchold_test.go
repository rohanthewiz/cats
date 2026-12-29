//go:build ghostty

package orchestration

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

// runSyncPane runs script in a 20×3 pane and hands every frame's rows to see
// until the program exits or see returns false.
func runSyncPane(t *testing.T, c net.Conn, script string, see func(rows []string) bool) {
	t.Helper()
	cp := NewCreatePane(1, 20, 3)
	cp.Command = "/bin/sh"
	cp.Args = []string{"-c", script}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	for {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			text := []rune(frameText(pf.Frame))
			cols := int(pf.Frame.Cols)
			var rows []string
			for y := 0; (y+1)*cols <= len(text); y++ {
				rows = append(rows, strings.TrimSpace(string(text[y*cols:(y+1)*cols])))
			}
			if !see(rows) {
				return
			}
		case MsgPaneExited:
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", payload)
		}
	}
}

// TestHostHoldsAFrameUntilItIsComplete is N-106: a program that says it is
// still drawing (mode 2026) is not sent until it says it is done, however many
// ticks pass in between.
func TestHostHoldsAFrameUntilItIsComplete(t *testing.T) {
	c := startTestHost(t)
	var whole bool
	runSyncPane(t, c, `printf '\033[?2026hHALF'; sleep 0.3; printf '\rWHOLE\033[?2026l'; sleep 0.3`,
		func(rows []string) bool {
			switch rows[0] {
			case "HALF":
				t.Error("sent a frame the program had not finished")
			case "WHOLE":
				whole = true
			}
			return true
		})
	if !whole {
		t.Error("the finished frame never arrived")
	}
}

// TestHostSendsFramesDrawnBackToBack: a program that starts its next frame the
// moment it ends one is mid-frame at nearly every tick. It must still be seen
// moving, and never torn: each frame writes one number on two rows, in two
// writes.
func TestHostSendsFramesDrawnBackToBack(t *testing.T) {
	c := startTestHost(t)
	seen := map[string]bool{}
	last := ""
	runSyncPane(t, c, `i=100; while [ $i -lt 900 ]; do
printf '\033[?2026h\033[1;1H%d' $i; printf '\033[2;1H%d\033[?2026l' $i; i=$((i+1)); done; sleep 0.2`,
		func(rows []string) bool {
			if rows[0] != rows[1] {
				t.Errorf("a torn frame: %q over %q", rows[0], rows[1])
			}
			seen[rows[0]], last = true, rows[0]
			return true
		})
	if last != "899" {
		t.Errorf("the last frame shows %q, want 899", last)
	}
	if len(seen) < 3 {
		t.Errorf("only %d different frames arrived; the pane stood still", len(seen))
	}
}

// TestHostHoldRunsOut: a program that never finishes its frame does not freeze
// its pane. What it drew is sent when the hold runs out.
func TestHostHoldRunsOut(t *testing.T) {
	const limit = 250 * time.Millisecond
	c := startTestHostWith(t, NewHello(), func(h *Host) { h.SyncHoldMax = limit })
	start := time.Now()
	var stuck bool
	runSyncPane(t, c, `printf '\033[?2026hSTUCK'; sleep 5`, func(rows []string) bool {
		stuck = rows[0] == "STUCK"
		return !stuck
	})
	if !stuck {
		t.Fatal("the pane stayed frozen until its program exited")
	}
	if took := time.Since(start); took < limit {
		t.Errorf("sent after %v, inside the %v hold", took, limit)
	}
}

// TestHoldFrame walks the hold through its states: it starts at the first
// tick that finds the program mid-frame, lasts to the limit, and after running
// out does not start again until the mode has been seen off.
func TestHoldFrame(t *testing.T) {
	p := &pane{}
	t0 := time.Now()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for _, step := range []struct {
		ms   int
		on   bool
		want bool
	}{
		{0, false, false},
		{10, true, true},     // a frame has started: hold
		{109, true, true},    // still inside the limit
		{120, false, false},  // done: send
		{130, true, true},    // the next frame gets a limit of its own
		{229, true, true},    //
		{230, true, false},   // run out: send it unfinished
		{240, true, false},   // …and do not hold the same stuck frame again
		{5000, true, false},  //
		{5010, false, false}, // the program recovered
		{5020, true, true},   // so its frames are held again
	} {
		if got := p.holdFrame(step.on, at(step.ms), 100*time.Millisecond); got != step.want {
			t.Fatalf("at %d ms, mid-frame %v: hold = %v, want %v", step.ms, step.on, got, step.want)
		}
	}
	if (&pane{}).holdFrame(true, t0, 0) {
		t.Error("a zero limit held a frame")
	}
}
