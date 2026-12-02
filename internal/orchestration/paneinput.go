package orchestration

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"
)

// paneInput is one pane's queue of bytes bound for its PTY master, drained by
// that pane's own writer goroutine (Host.inputPump). It is the input-side twin
// of Outbox, and it exists for the same reason: to keep a blocking write off
// every goroutine that must not stop.
//
// Before it, input was written with a blocking ptmx.Write straight from the
// session's dispatch goroutine — ONE goroutine shared by every pane — and the
// emulator's query-reply callback wrote from inside the parse, holding emuMu.
// A PTY write blocks as soon as the kernel's buffer fills, which is exactly
// what happens when the child stops reading stdin for a moment (busy painting,
// suspended, wedged). A free-spinning mouse wheel then fills that buffer in a
// fraction of a second, and from there:
//
//	dispatch ──ptmx.Write── pane A's pty buffer FULL (A is not reading)
//	    │
//	    └─▶ every later message for EVERY pane waits: keys, resizes, closes
//
//	readPump(A) ── emu.Write ── query reply ──ptmx.Write── blocked, holding emuMu
//	    │
//	    └─▶ the flusher's takeFrame(A) waits on emuMu ─▶ no frames for anyone
//
// One slow pane froze the whole workspace (2026-09-22, an MX Master
// free-spinning into ced at the end of a 4000-line file). With producers only
// ever appending here, a pane that stops reading stalls its own writer and
// nothing else.
//
// Backpressure policy — why some input may be dropped and the rest may not:
//
//   - Wheel reports and buttonless-motion reports are DROPPABLE (isDroppable).
//     They describe a continuous gesture, the child only cares about the most
//     recent ones, and a backlog of them is precisely the pathology: thousands
//     of queued notches become seconds of scrolling after the user has let go.
//     Once more than droppableBacklog bytes are waiting — which on a healthy
//     pane never happens, since the writer empties the queue as fast as the
//     child reads — a droppable chunk is discarded whole. Whole chunks only:
//     a chunk is one or more complete reports, so the byte stream is never cut
//     mid-sequence.
//   - Everything else (keys, pastes, button presses and releases, drags, and
//     the emulator's own query replies) is LOSSLESS. Dropping a keystroke or a
//     button release would put the child in a state the user never asked for.
//     It is bounded only by budget; a backlog that large means the child has
//     stopped reading for good, and the caller reports an error instead of
//     growing without limit.
//
// The writer coalesces too: each wake takes every queued chunk and hands the
// PTY one write, so a burst costs one syscall rather than one per report.
//
//	dispatch / emu callback ─push─▶ [chunk][chunk][chunk] ─take─▶ inputPump ─▶ ptmx
//	                                 droppable past droppableBacklog; lossless to budget
type paneInput struct {
	mu     sync.Mutex
	chunks [][]byte
	// queued counts bytes accepted and not yet written — the waiting chunks
	// plus the batch the writer is blocked on — so backpressure is measured
	// against the real backlog, not just the part still in the slice. A write
	// the child is not draining is exactly the case that must count.
	queued int
	budget int
	closed bool
	// dropped counts droppable chunks discarded under backpressure, for tests
	// and diagnostics.
	dropped int
	// wake holds at most one pending "chunks arrived" signal; depth 1 because
	// the writer takes everything per wake (Outbox's reasoning).
	wake chan struct{}
	done chan struct{}
}

// droppableBacklog is how much unwritten input a pane may hold before new
// wheel/motion reports are discarded. One wheel report is ~10 bytes (6 in the
// legacy X10 form), so this keeps a few hundred notches in flight — far more than any child needs
// to catch up with a gesture, and far less than the seconds of replay a
// free-spinning wheel otherwise queues.
const droppableBacklog = 4 << 10

// defaultPaneInputBudget bounds lossless input. Two maximum-size input frames,
// so any single legal message (a large paste) always fits.
const defaultPaneInputBudget = 2 * MaxFrameSize

var (
	// errPaneInputClosed means the pane is gone; the input has nowhere to go.
	errPaneInputClosed = errors.New("pane input closed")
	// errPaneInputFull means the child has stopped reading and the lossless
	// backlog is past its budget.
	errPaneInputFull = errors.New("pane is not reading its input (backlog full)")
)

// fullReportEvery is the least time between two error events for one pane's
// refused input (see fullReporter). Long enough that typing into a wedged pane
// raises one toast rather than one per key, short enough that a pane still
// wedged a while later is reported again with a count of what it refused.
const fullReportEvery = 10 * time.Second

// fullReporter rate-limits the error events for a pane whose input is being
// refused (errPaneInputFull).
//
// Without it every refused input message became its own error event, and
// catway turns each one into a WARN line in daemons.log and a toast in every
// window, so typing into a wedged pane, or a script sending to it in a loop,
// spammed both. The first refusal of an episode is still reported at once,
// because it is the news. Later ones fold into at most one event per
// fullReportEvery, and that event carries how many were folded:
//
//	refused  refused  refused … refused   accepted   refused
//	   │        ·        ·         │          │          │
//	 event   (folded) (folded)   event    episode     event
//	 t=0                        t≥10s,     ends      at once
//	                      "N more refused…"
//
// An accepted message ends the episode, so the next refusal is reported at
// once again. Refusals folded in an episode's final interval are not reported
// on their own: by then the pane has already been reported as not reading,
// and that it takes input again shows in the pane itself.
//
// Only the dispatch path's refusals go through it. The emulator's query
// replies share the pane's queue but never report (their callback drops the
// error). Counting them here could spend an episode's first report on an
// event nobody sees, and so silence the user's own refused keys for an
// interval.
//
// The mutex is for safety, not contention: input is dispatched from the one
// attached session's read loop, so the lock is uncontended in practice.
type fullReporter struct {
	mu sync.Mutex
	// refusing is true from an episode's first refusal until the next
	// accepted message.
	refusing bool
	// lastReport is when the episode's last error event was reported.
	lastReport time.Time
	// folded counts refusals since lastReport that were not reported.
	folded int
}

// refused records one refusal at now. It returns the error to report, or nil
// when the refusal is folded into a later report. A reported error always
// wraps errPaneInputFull, and is that error itself when nothing was folded.
func (r *fullReporter) refused(now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refusing && now.Sub(r.lastReport) < fullReportEvery {
		r.folded++
		return nil
	}
	folded, since := r.folded, now.Sub(r.lastReport)
	r.refusing, r.lastReport, r.folded = true, now, 0
	// folded is 0 on an episode's first refusal (accepted resets it), so only
	// a re-report within an episode can carry a count.
	if folded == 0 {
		return errPaneInputFull
	}
	return fmt.Errorf("%w; %d more refused in the last %s",
		errPaneInputFull, folded, since.Round(time.Second))
}

// accepted ends a refusal episode, if one is running. It is called for every
// accepted input message, so its common case is one uncontended lock and a
// false test.
func (r *fullReporter) accepted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refusing {
		r.refusing, r.folded = false, 0
	}
}

// newPaneInput returns an open queue. A budget ≤ 0 selects the default.
func newPaneInput(budget int) *paneInput {
	if budget <= 0 {
		budget = defaultPaneInputBudget
	}
	return &paneInput{
		budget: budget,
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
}

// push queues b without blocking. It copies b, because one of its callers (the
// emulator's write callback) hands over a buffer it will reuse. It reports
// dropped=true when b was droppable and discarded under backpressure — not an
// error: discarding it is the policy working.
func (q *paneInput) push(b []byte) (dropped bool, err error) {
	if len(b) == 0 {
		return false, nil
	}
	droppable := isDroppable(b)
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false, errPaneInputClosed
	}
	if droppable && q.queued >= droppableBacklog {
		q.dropped++
		q.mu.Unlock()
		return true, nil
	}
	if q.queued+len(b) > q.budget {
		q.mu.Unlock()
		return false, errPaneInputFull
	}
	q.chunks = append(q.chunks, append([]byte(nil), b...))
	q.queued += len(b)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default: // a wake is already pending; the writer will see this chunk too
	}
	return false, nil
}

// take waits for input and returns every queued chunk joined into one buffer,
// in order. It returns nil once the queue is closed. Writer goroutine only.
func (q *paneInput) take() []byte {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return nil
		}
		if len(q.chunks) > 0 {
			var out []byte
			if len(q.chunks) == 1 {
				out = q.chunks[0]
			} else {
				n := 0
				for _, c := range q.chunks {
					n += len(c)
				}
				out = make([]byte, 0, n)
				for _, c := range q.chunks {
					out = append(out, c...)
				}
			}
			q.chunks = nil
			q.mu.Unlock()
			return out
		}
		q.mu.Unlock()
		select {
		case <-q.wake:
		case <-q.done:
		}
	}
}

// sent releases n written bytes from the backlog. Writer goroutine only, and
// only AFTER the write returns — the in-flight batch is backlog too.
func (q *paneInput) sent(n int) {
	q.mu.Lock()
	q.queued -= n
	if q.queued < 0 {
		q.queued = 0 // close() zeroes it under a writer still finishing a batch
	}
	q.mu.Unlock()
}

// close drops whatever is queued, refuses later pushes and releases a waiting
// writer. Idempotent: closePane can be reached from readPump, close_pane and
// shutdown.
func (q *paneInput) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.chunks = nil
	q.queued = 0
	close(q.done)
}

// droppedCount reports how many droppable chunks were discarded.
func (q *paneInput) droppedCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// isDroppable reports whether b consists ONLY of mouse reports that are wheel
// events or buttonless motion: the continuous-gesture reports it is safe to
// discard under backpressure.
//
// The encoder (internal/inputenc, libghostty) writes a report in whichever
// format the child asked for, so all three that can reach a pane are
// recognised:
//
//	SGR    (mode 1006)  ESC [ < Cb ; Cx ; Cy M   decimal fields; 'm' final = release
//	UTF-8  (mode 1005)  ESC [ M cb cx cy         cb one byte; cx, cy one UTF-8 rune each
//	X10    (default)    ESC [ M cb cx cy         three raw bytes
//
// In the two legacy forms every value travels with +32 added (coordinates are
// also 1-based, so they are ≥ 33), and cb is ALWAYS one raw byte: libghostty
// writes it with writeByte even in UTF-8 mode. An app that turns on mouse
// tracking without SGR is the case this covers: older ncurses programs do, and
// a free-spinning wheel into one of them that stops reading is the same
// pathology as with SGR. urxvt (mode 1015, ESC [ Cb ; Cx ; Cy M) is not
// recognised because it is never emitted: terminal.InputModes does not mirror
// 1015, so the encoder falls back to X10 bytes for an app that asks for it.
//
// The button code is classified the same way in every format (droppableButton).
// A release is never droppable: SGR marks it with 'm', and the legacy forms code
// it as button 3 with no motion bit. Neither is anything that is not a mouse
// report (keys, alternate-scroll arrows, a paste, the emulator's query replies):
// those are indistinguishable from input that must arrive. Conservative by
// design: a wrong "no" costs nothing, a wrong "yes" loses input.
func isDroppable(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	// The legacy forms differ only in how coordinates are spelled, and the
	// bytes alone do not say which one a chunk uses: raw X10 coordinates past
	// column 94 are single bytes ≥ 0x80, which can also read as UTF-8. A chunk
	// comes from one Encode call under one mode, so the whole chunk is tried
	// under one reading, then the other. The second reading cannot turn a
	// non-droppable chunk droppable by framing it differently: a coordinate is
	// ≥ 33 and a UTF-8 continuation byte is ≥ 0x80, so neither can swallow an
	// ESC, and both readings therefore find the same reports with the same
	// button bytes. They disagree only on whether the coordinate bytes between
	// them are well formed.
	return droppableReports(b, false) || droppableReports(b, true)
}

// droppableReports reports whether b parses to the end as a run of droppable
// mouse reports, reading legacy coordinates as UTF-8 runes when utf8Coords is
// set and as raw bytes otherwise.
func droppableReports(b []byte, utf8Coords bool) bool {
	for len(b) > 0 {
		var cb int
		ok := false
		switch {
		case bytes.HasPrefix(b, sgrMousePrefix):
			cb, b, ok = parseSGRMouse(b)
		case bytes.HasPrefix(b, legacyMousePrefix):
			cb, b, ok = parseLegacyMouse(b, utf8Coords)
		}
		if !ok || !droppableButton(cb) {
			return false
		}
	}
	return true
}

var (
	sgrMousePrefix    = []byte("\x1b[<")
	legacyMousePrefix = []byte("\x1b[M")
)

// droppableButton classifies a report's button code (Cb, with the legacy
// forms' +32 already removed). Bits 0–1 are the button, 4/8/16 are
// shift/alt/ctrl, 32 marks motion and 64 marks the wheel group (64–67: up,
// down, left, right). So:
//
//   - wheel:             Cb & 64 != 0 and Cb & 128 == 0 (128 is the extended
//     buttons 8–11, which are real buttons, not a wheel)
//   - buttonless motion: Cb & 32 != 0 and the button bits are 3 ("none")
//
// A legacy release is button bits 3 WITHOUT the motion bit, so it fails both.
func droppableButton(cb int) bool {
	wheel := cb&64 != 0 && cb&128 == 0
	motionNoButton := cb&32 != 0 && cb&64 == 0 && cb&128 == 0 && cb&3 == 3
	return wheel || motionNoButton
}

// parseLegacyMouse parses one X10 or UTF-8 (mode 1005) mouse report off the
// front of b, which must start with ESC [ M, returning its button code (the
// +32 removed) and the remaining bytes. A legacy report has no final byte, so
// its length is fixed by the reading: utf8Coords decodes each coordinate as
// one UTF-8 rune, otherwise each is one raw byte.
func parseLegacyMouse(b []byte, utf8Coords bool) (cb int, rest []byte, ok bool) {
	i := len(legacyMousePrefix)
	if i >= len(b) || b[i] < 32 {
		return 0, nil, false
	}
	cb = int(b[i]) - 32
	i++
	for range 2 { // Cx, then Cy
		if i >= len(b) {
			return 0, nil, false
		}
		if !utf8Coords {
			if b[i] < 33 {
				return 0, nil, false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError || r < 33 { // RuneError: invalid or truncated
			return 0, nil, false
		}
		i += size
	}
	return cb, b[i:], true
}

// parseSGRMouse parses one SGR mouse PRESS/MOTION report ('M' final) off the
// front of b, returning its button code and the remaining bytes.
func parseSGRMouse(b []byte) (cb int, rest []byte, ok bool) {
	if len(b) < 3 || b[0] != 0x1b || b[1] != '[' || b[2] != '<' {
		return 0, nil, false
	}
	i := 3
	field := 0
	val, digits := 0, 0
	for ; i < len(b); i++ {
		c := b[i]
		switch {
		case c >= '0' && c <= '9':
			val = val*10 + int(c-'0')
			digits++
			if digits > 6 { // no legal field is this long; not a report
				return 0, nil, false
			}
		case c == ';':
			if digits == 0 || field >= 2 {
				return 0, nil, false
			}
			if field == 0 {
				cb = val
			}
			field++
			val, digits = 0, 0
		case c == 'M':
			if digits == 0 || field != 2 {
				return 0, nil, false
			}
			return cb, b[i+1:], true
		default: // 'm' (release) or anything else
			return 0, nil, false
		}
	}
	return 0, nil, false
}
