//go:build ghostty

package orchestration

import (
	"bytes"
	"time"
)

// Holding a frame while the program is still drawing it (N-106).
//
// A full-screen program wraps each redraw in synchronized output, DEC private
// mode 2026: "?2026h" says "I have started, don't show this yet", "?2026l"
// says "now". The flusher runs on its own 16 ms clock, so without this it
// would now and then photograph a pane between the two and send the page a
// screen whose top half is the new frame and whose bottom half is the old one:
//
//	PTY     ──h▒▒▒▒▒▒▒▒l────────h▒▒▒▒▒▒▒▒l──────
//	tick    ───────┆───────┆───────┆───────┆────
//	before         torn                torn
//	now            hold ─▶ sent at l   hold ─▶ sent at l
//
// Measured with ced at 200×60, wheel-scrolling: 3 or 4 frames of about 81.
//
// Two rules make a hold safe:
//
//   - It ends at the "l" itself, not at a later tick. A program drawing frames
//     back to back is inside one at almost every tick, so a flusher that only
//     looked again next time might never find the pane between frames.
//     feedChunk therefore stops the feed right after the "l" and takes the
//     frame there, before any of the next one is in the emulator.
//   - It ends anyway after syncHoldMax. A program that is killed, or stuck,
//     between the two never sends the "l", and its pane must not freeze. From
//     then on the pane is sent as it is, until the mode is seen to end: one
//     pause per accident, not one per frame.
//
// A resync is not held. A window that has just opened on the pane needs
// something to show, and the diff that follows sets it right.

// syncHoldMax is how long a pane may go unsent because its program has not
// finished a frame. Ghostty gives up after the same second (sync_reset_ms).
// It is long because the frames that need it most are the slow ones, a
// remote program's screen arriving over a thin ssh link.
const syncHoldMax = time.Second

// syncEnd is the end of a synchronized frame, in the one spelling programs
// use for it. A chunk boundary inside the sequence, or a reset that ends the
// mode some other way, is not recognised here; the next tick finds the mode
// off and sends the frame, up to 16 ms later.
var syncEnd = []byte("\x1b[?2026l")

// The states of pane.sync.
const (
	syncIdle    int32 = iota // no frame is being held
	syncHeld                 // the flusher found the pane mid-frame and skipped it
	syncExpired              // held for too long; sent as it is until the mode ends
)

// holdFrame reports whether the flusher should leave the pane for later,
// given whether its program is mid-frame (on). Called by the flusher only,
// under emuMu, so that the answer still holds when the snapshot is taken. A
// zero limit never holds.
func (p *pane) holdFrame(on bool, now time.Time, limit time.Duration) bool {
	if !on || limit <= 0 {
		p.sync.Store(syncIdle)
		return false
	}
	switch p.sync.Load() {
	case syncExpired:
		return false
	case syncIdle:
		p.syncSince = now
		p.sync.Store(syncHeld)
		return true
	}
	if now.Sub(p.syncSince) < limit {
		return true
	}
	p.sync.Store(syncExpired)
	return false
}

// feedChunk feeds one read of a pane's output to its emulator, sending a held
// frame at the moment the program completes it. readPump only.
//
// The search for the end runs only while a frame is held, which is a few
// ticks in a hundred for a busy program and never for a shell.
func (h *Host) feedChunk(p *pane, chunk []byte) {
	for len(chunk) > 0 && p.sync.Load() != syncIdle {
		i := bytes.Index(chunk, syncEnd)
		if i < 0 {
			break
		}
		end := i + len(syncEnd)
		h.feedMarked(p, chunk[:end])
		chunk = chunk[end:]
		// Only a held pane is owed a frame here; one whose hold expired has
		// been sent all along, and just goes back to normal. The dirty flag
		// stays up, so the next tick reports the modes and the activity,
		// which are the flusher's to report.
		if p.sync.Swap(syncIdle) == syncHeld {
			if _, err := h.emitFrame(p); err != nil {
				h.emit(NewError(p.id, err.Error()))
			}
		}
	}
	if len(chunk) > 0 {
		h.feedMarked(p, chunk)
	}
}

// feedMarked feeds bytes to the emulator, stopping at command marks when the
// client asked for them. The ledger scan owns the feed when it is on, because
// a block's boundaries are the cursor position AT a mark — which means feeding
// up to the mark and no further before pinning it (see scanCommandMarks). Off,
// this is the plain single feed it always was.
func (h *Host) feedMarked(p *pane, b []byte) {
	if h.commandMarksOn() {
		h.scanCommandMarks(p, b)
	} else {
		h.feed(p, b)
	}
}
