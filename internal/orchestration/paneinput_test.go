package orchestration

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

// sgrWheelDown is one SGR wheel-down report at (10,5) — what the browser
// encoder emits per notch while the child has mouse reporting on.
const sgrWheelDown = "\x1b[<65;10;5M"

// TestIsDroppable pins which input may be discarded under backpressure: only
// chunks made ENTIRELY of wheel or buttonless-motion reports, in any of the
// three formats the encoder writes (SGR, UTF-8 1005, X10 bytes). A single
// non-droppable byte anywhere makes the whole chunk lossless, because dropping
// it would lose that byte too.
//
// Legacy reports carry every value +32, so 'a' is button code 65 (wheel down),
// '`' 64 (wheel up), 'C' 35 (buttonless motion), ' ' 0 (left press), '#' 3 (a
// release) and '@' 32 (left drag); '!' is coordinate 1.
func TestIsDroppable(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"wheel down", sgrWheelDown, true},
		{"wheel up", "\x1b[<64;1;1M", true},
		{"wheel right with ctrl", "\x1b[<83;3;4M", true}, // 67+16
		{"many wheel reports", strings.Repeat(sgrWheelDown, 20), true},
		{"buttonless motion", "\x1b[<35;12;7M", true},
		{"buttonless motion with shift", "\x1b[<39;12;7M", true},
		{"left press", "\x1b[<0;1;1M", false},
		{"left drag (motion with button)", "\x1b[<32;4;4M", false},
		{"release", "\x1b[<0;1;1m", false},
		{"wheel-coded release", "\x1b[<65;1;1m", false},
		{"extended button 8", "\x1b[<128;1;1M", false},
		{"wheel then a key", sgrWheelDown + "a", false},
		{"key", "a", false},
		{"arrow (alternate scroll)", "\x1b[B", false},
		{"X10 wheel down", "\x1b[Ma!!", true},
		{"X10 wheel up", "\x1b[M`!!", true},
		{"X10 wheel right with ctrl", "\x1b[Ms!!", true}, // 67+16+32
		{"X10 many wheel reports", strings.Repeat("\x1b[Ma%)", 20), true},
		{"X10 buttonless motion", "\x1b[MC%)", true},
		// Raw coordinate bytes past column 94 are ≥ 0x80 and happen to read
		// as one UTF-8 rune (é); the raw reading must still win.
		{"X10 wheel at a wide column", strings.Repeat("\x1b[Ma\xc3\xa9", 3), true},
		{"X10 left press", "\x1b[M !!", false},
		{"X10 left drag", "\x1b[M@!!", false},
		{"X10 release", "\x1b[M#!!", false},
		{"X10 wheel then a release", "\x1b[Ma!!\x1b[M#!!", false},
		{"X10 extended button 8", "\x1b[M\xa0!!", false}, // 128+32
		{"X10 coordinate below 1", "\x1b[Ma !", false},
		{"X10 truncated", "\x1b[Ma!", false},
		{"bare legacy prefix", "\x1b[M", false},
		// UTF-8 (1005): column 200 is rune 232 (é, two bytes), so this only
		// parses when the coordinates are read as runes.
		{"UTF-8 wheel at a wide column", "\x1b[Ma\xc3\xa8!", true},
		{"UTF-8 many wheel reports", strings.Repeat("\x1b[Ma\xc3\xa8!", 5), true},
		{"UTF-8 left press", "\x1b[M \xc3\xa8!", false},
		{"UTF-8 wheel then a release", "\x1b[Ma\xc3\xa8!\x1b[M#\xc3\xa8!", false},
		// Neither reading can stretch a coordinate over the next report's ESC.
		{"wide wheel then a release", "\x1b[Ma\xc3\xa8\x1b[M#!!", false},
		{"fits neither reading", "\x1b[Ma\xc3\xa8\xa8", false},
		{"urxvt is not recognised", "\x1b[97;1;1M", false},
		{"truncated report", "\x1b[<65;10;5", false},
		{"missing field", "\x1b[<65;10M", false},
		{"empty", "", false},
	}
	for _, c := range cases {
		if got := isDroppable([]byte(c.in)); got != c.want {
			t.Errorf("%s: isDroppable(%q) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}

// TestPaneInputCoalescesInOrder: the writer gets every queued chunk as ONE
// buffer, in push order — a burst costs one PTY write, and bytes never reorder.
func TestPaneInputCoalescesInOrder(t *testing.T) {
	q := newPaneInput(0)
	for _, s := range []string{"ab", sgrWheelDown, "cd"} {
		if _, err := q.push([]byte(s)); err != nil {
			t.Fatalf("push %q: %v", s, err)
		}
	}
	got := q.take()
	if want := "ab" + sgrWheelDown + "cd"; string(got) != want {
		t.Fatalf("take = %q, want %q", got, want)
	}
}

// TestPaneInputCopiesPushedBytes: the emulator's write callback reuses its
// buffer, so a queue that kept the caller's slice would write whatever the
// buffer held later instead of the reply.
func TestPaneInputCopiesPushedBytes(t *testing.T) {
	q := newPaneInput(0)
	buf := []byte("reply")
	if _, err := q.push(buf); err != nil {
		t.Fatal(err)
	}
	copy(buf, "XXXXX")
	if got := q.take(); string(got) != "reply" {
		t.Fatalf("take = %q, want the bytes as pushed", got)
	}
}

// TestPaneInputDropsWheelUnderBackpressure is the core policy: once the
// backlog passes droppableBacklog (a child that is not reading), wheel reports
// are discarded, while keys queued after them still arrive — in order, after
// the wheel reports that WERE accepted.
func TestPaneInputDropsWheelUnderBackpressure(t *testing.T) {
	q := newPaneInput(0)
	accepted := 0
	for range 5000 { // ~55KB of notches, far past the backlog
		dropped, err := q.push([]byte(sgrWheelDown))
		if err != nil {
			t.Fatalf("push wheel: %v", err)
		}
		if !dropped {
			accepted++
		}
	}
	if q.droppedCount() == 0 {
		t.Fatal("no wheel reports dropped under backpressure")
	}
	if maxAccepted := droppableBacklog/len(sgrWheelDown) + 1; accepted > maxAccepted {
		t.Fatalf("accepted %d wheel reports, want at most %d", accepted, maxAccepted)
	}
	if dropped, err := q.push([]byte("q")); dropped || err != nil {
		t.Fatalf("key under backpressure: dropped=%v err=%v, want it queued", dropped, err)
	}
	got := q.take()
	if !bytes.HasSuffix(got, []byte("q")) {
		t.Fatalf("key missing from the tail of the batch: %q", got[max(0, len(got)-20):])
	}
	if n := bytes.Count(got, []byte(sgrWheelDown)); n != accepted {
		t.Fatalf("batch holds %d wheel reports, want the %d accepted", n, accepted)
	}
}

// TestPaneInputInFlightBatchCountsAsBacklog: a batch the writer has taken but
// whose write has not returned is the stuck-child case itself, so wheel
// reports must keep dropping until sent() says the bytes actually left.
func TestPaneInputInFlightBatchCountsAsBacklog(t *testing.T) {
	q := newPaneInput(0)
	big := bytes.Repeat([]byte("k"), droppableBacklog)
	if _, err := q.push(big); err != nil {
		t.Fatal(err)
	}
	batch := q.take() // the writer is now "blocked" writing this
	if dropped, _ := q.push([]byte(sgrWheelDown)); !dropped {
		t.Fatal("wheel accepted while a full backlog was still in flight")
	}
	q.sent(len(batch))
	if dropped, _ := q.push([]byte(sgrWheelDown)); dropped {
		t.Fatal("wheel dropped after the backlog was written")
	}
}

// TestPaneInputBudgetRefusesLossless: lossless input is never dropped, so the
// only bound on a child that never reads is an error to the caller.
func TestPaneInputBudgetRefusesLossless(t *testing.T) {
	q := newPaneInput(8)
	if _, err := q.push([]byte("12345678")); err != nil {
		t.Fatalf("push within budget: %v", err)
	}
	if _, err := q.push([]byte("9")); err != errPaneInputFull {
		t.Fatalf("push past budget: err=%v, want errPaneInputFull", err)
	}
}

// TestPaneInputCloseReleasesWriter: closing must wake a writer waiting for
// input (or inputPump leaks one goroutine per closed pane) and refuse later
// pushes; a second close is harmless.
func TestPaneInputCloseReleasesWriter(t *testing.T) {
	q := newPaneInput(0)
	done := make(chan []byte, 1)
	go func() { done <- q.take() }()
	time.Sleep(10 * time.Millisecond) // let take park
	q.close()
	select {
	case b := <-done:
		if b != nil {
			t.Fatalf("take after close = %q, want nil", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("take did not return after close")
	}
	if _, err := q.push([]byte("x")); err != errPaneInputClosed {
		t.Fatalf("push after close: err=%v, want errPaneInputClosed", err)
	}
	q.close()
	q.sent(5) // a writer finishing a batch after close must not drive queued negative
}

// TestFullReporterRateLimits: an episode's first refusal is reported at once,
// later ones fold into at most one report per fullReportEvery carrying their
// count, and an accepted message ends the episode so the next refusal is
// reported at once again.
func TestFullReporterRateLimits(t *testing.T) {
	var r fullReporter
	t0 := time.Unix(1_700_000_000, 0)
	at := func(d time.Duration) time.Time { return t0.Add(d) }

	if err := r.refused(at(0)); err != errPaneInputFull {
		t.Fatalf("first refusal = %v, want the bare errPaneInputFull", err)
	}
	for _, d := range []time.Duration{time.Second, 5 * time.Second, fullReportEvery - time.Millisecond} {
		if err := r.refused(at(d)); err != nil {
			t.Fatalf("refusal at +%s = %v, want it folded", d, err)
		}
	}
	err := r.refused(at(fullReportEvery))
	if !errors.Is(err, errPaneInputFull) || !strings.Contains(err.Error(), "3 more refused in the last 10s") {
		t.Fatalf("re-report = %v, want errPaneInputFull with \"3 more refused in the last 10s\"", err)
	}
	if err := r.refused(at(fullReportEvery + time.Second)); err != nil {
		t.Fatalf("refusal just after the re-report = %v, want it folded", err)
	}

	// One folded refusal is still counted; an interval with none folded
	// re-reports the bare error.
	if err := r.refused(at(3 * fullReportEvery)); !errors.Is(err, errPaneInputFull) ||
		!strings.Contains(err.Error(), "1 more refused") {
		t.Fatalf("re-report after one folded = %v, want \"1 more refused\"", err)
	}
	if err := r.refused(at(5 * fullReportEvery)); err != errPaneInputFull {
		t.Fatalf("re-report with nothing folded = %v, want the bare errPaneInputFull", err)
	}

	// Accepted input ends the episode: the next refusal, however soon, is news.
	r.refused(at(5*fullReportEvery + time.Second)) // folded, then dropped by accepted
	r.accepted()
	if err := r.refused(at(5*fullReportEvery + 2*time.Second)); err != errPaneInputFull {
		t.Fatalf("first refusal of a new episode = %v, want the bare errPaneInputFull", err)
	}
}
