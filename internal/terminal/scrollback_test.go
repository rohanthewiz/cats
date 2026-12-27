//go:build ghostty

package terminal

import (
	"fmt"
	"strings"
	"testing"
)

// TestScrollback drives the libghostty scroll API end to end: it builds history,
// scrolls up to reveal it, checks the reported metrics, and confirms scroll-lock —
// new output while scrolled up keeps the viewport pinned instead of snapping down.
func TestScrollback(t *testing.T) {
	e, _ := newEmu(t, 20, 3, "")

	var b strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&b, "L%d\r\n", i)
	}
	if _, err := e.Write([]byte(b.String())); err != nil {
		t.Fatalf("Write: %v", err)
	}

	m, err := e.ScrollMetrics()
	if err != nil {
		t.Fatalf("ScrollMetrics: %v", err)
	}
	if m.ViewportRows != 3 {
		t.Errorf("viewport rows = %d, want 3", m.ViewportRows)
	}
	if m.OffsetFromBottom != 0 {
		t.Errorf("offset = %d, want 0 (pinned to bottom)", m.OffsetFromBottom)
	}
	if m.MaxOffsetFromBottom == 0 {
		t.Fatalf("expected scrollback history, got max offset 0")
	}

	bottom, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot (bottom): %v", err)
	}

	// Scroll all the way up; the very first line should be at the top.
	if err := e.Scroll(-m.MaxOffsetFromBottom); err != nil {
		t.Fatalf("Scroll: %v", err)
	}
	up, err := e.ScrollMetrics()
	if err != nil {
		t.Fatalf("ScrollMetrics: %v", err)
	}
	if up.OffsetFromBottom != up.MaxOffsetFromBottom {
		t.Errorf("after scroll-to-top offset=%d, want max=%d", up.OffsetFromBottom, up.MaxOffsetFromBottom)
	}
	top, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot (top): %v", err)
	}
	t.Logf("metrics: viewport=%d max=%d; bottom row0=%q top row0=%q", m.ViewportRows, m.MaxOffsetFromBottom, rowText(bottom, 0), rowText(top, 0))
	if rowText(top, 0) == rowText(bottom, 0) {
		t.Errorf("scrolled view should differ from bottom (both row0 = %q)", rowText(top, 0))
	}
	if got := rowText(top, 0); got != "L1" {
		t.Errorf("top of scrollback row0 = %q, want L1", got)
	}

	// Scrolling back down past the bottom clamps to offset 0.
	if err := e.Scroll(up.MaxOffsetFromBottom + 5); err != nil {
		t.Fatalf("Scroll down: %v", err)
	}
	if down, _ := e.ScrollMetrics(); down.OffsetFromBottom != 0 {
		t.Errorf("after scroll-down offset = %d, want 0", down.OffsetFromBottom)
	}

	// Scroll-lock: new output while scrolled up keeps the viewport pinned to the
	// same content rather than snapping to the bottom. After scrolling to the top
	// (L1) and emitting a line, L1 must still be at the top and the offset must stay
	// non-zero (it grows by the line pushed into history).
	if err := e.Scroll(-up.MaxOffsetFromBottom); err != nil {
		t.Fatalf("Scroll up again: %v", err)
	}
	before, _ := e.ScrollMetrics()
	if _, err := e.Write([]byte("L11\r\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	after, _ := e.ScrollMetrics()
	if after.OffsetFromBottom == 0 {
		t.Errorf("after new output offset = 0 (snapped); want pinned (>0)")
	}
	if after.OffsetFromBottom != before.OffsetFromBottom+1 {
		t.Errorf("pinned offset = %d, want %d (grew by the pushed line)",
			after.OffsetFromBottom, before.OffsetFromBottom+1)
	}
	pinned, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot (pinned): %v", err)
	}
	if got := rowText(pinned, 0); got != "L1" {
		t.Errorf("pinned top row0 = %q, want L1 (viewport stayed put)", got)
	}

	// Scrolling all the way back down still snaps to the live bottom (L11 visible).
	if err := e.Scroll(after.MaxOffsetFromBottom + 5); err != nil {
		t.Fatalf("Scroll to bottom: %v", err)
	}
	if m2, _ := e.ScrollMetrics(); m2.OffsetFromBottom != 0 {
		t.Errorf("after scroll-to-bottom offset = %d, want 0", m2.OffsetFromBottom)
	}
}

// TestScrollbackDepth pins how much history a pane keeps, in rows, because the
// limit is given to libghostty in bytes while both its header and its Go binding
// call it lines. Taken at their word it held 353 rows at 215 columns, and nothing
// failed: every other test here scrolls a handful of lines.
//
// The floors are rounded down from what was measured (see maxScrollbackBytes).
// What matters is the order of magnitude, and that a pane as wide as 215 columns
// holds the 2000 lines persistence.history_lines asks for by default.
func TestScrollbackDepth(t *testing.T) {
	const printed = 12000
	for _, tc := range []struct{ cols, atLeast int }{{80, 5500}, {107, 4000}, {215, 2000}} {
		t.Run(fmt.Sprintf("%d columns", tc.cols), func(t *testing.T) {
			e, _ := newEmu(t, uint16(tc.cols), 50, "")
			var b strings.Builder
			for i := 1; i <= printed; i++ {
				fmt.Fprintf(&b, "\x1b[32mline\x1b[0m %d\r\n", i)
			}
			if _, err := e.Write([]byte(b.String())); err != nil {
				t.Fatal(err)
			}
			text, err := e.ExtractText(TextRecent, 0, false, false)
			if err != nil {
				t.Fatal(err)
			}
			rows := strings.Split(text, "\n")
			if len(rows) < tc.atLeast || len(rows) >= printed {
				t.Errorf("holds %d rows of the %d printed, want at least %d, and fewer than all of them", len(rows), printed, tc.atLeast)
			}
			if want := fmt.Sprintf("line %d", printed); rows[len(rows)-1] != want {
				t.Errorf("newest row = %q, want %q", rows[len(rows)-1], want)
			}
		})
	}
}
