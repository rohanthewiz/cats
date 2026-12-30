//go:build ghostty

package orchestration

import (
	"bytes"
	"math"
	"time"

	"github.com/creack/pty"

	"github.com/rohanthewiz/cats/internal/terminal"
)

const (
	// imageChunk is how much of a picture goes in one message.
	imageChunk = 256 << 10
	// imageBacklog is how much may be waiting on the connection before the next
	// chunk is held back. A quarter of flushBackpressure, so a picture on its
	// own never fills the queue to where frames stop.
	imageBacklog = flushBackpressure / 4
	// imagePoll is how often a held chunk looks again. The outbox has no "drained"
	// signal, and at this rate a chunk each time is still 100 MB/s.
	imagePoll = 2 * time.Millisecond
)

// sendImage answers a RequestImage: read the pixels, encode them, and send the
// file in parts.
//
//	emuMu:  copy the pixels ─┐
//	                         └▶ encode PNG ─▶ [chunk] wait [chunk] wait [chunk]
//	frames:       ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪ ▪   ▪     ▪   ▪     ▪   ▪   ▪ ▪
//
// Three things keep a picture out of the terminal's way. The pane's lock is held
// for the copy and nothing else, so its output keeps flowing through the encode.
// Chunks wait until the connection has nearly caught up, so a keystroke's echo
// is behind one of them at most and not the entire file. And one picture is
// handled at a time: a screen of thumbnails would otherwise have a full copy of
// each in memory, and a core encoding it, all at once.
func (h *Host) sendImage(c RequestImage) {
	h.imageMu.Lock()
	defer h.imageMu.Unlock()

	// The connection that asked is the only one this is for. If another has
	// taken its place since, the ids are a different client's.
	h.connMu.Lock()
	box := h.box
	h.connMu.Unlock()
	if box == nil {
		return
	}
	current := func() bool {
		h.connMu.Lock()
		defer h.connMu.Unlock()
		return h.box == box && !box.IsClosed()
	}

	p := h.getPane(c.PaneID)
	if p == nil {
		h.emit(NewImageError(c.ID, ErrNoSuchPane))
		return
	}
	var img *terminal.Image
	ok := false
	p.emuMu.Lock()
	if !p.closed {
		img, ok = p.emu.Image(c.Key)
	}
	p.emuMu.Unlock()
	if !ok {
		h.emit(NewImageError(c.ID, ErrImageGone))
		return
	}

	var file bytes.Buffer
	if err := img.EncodePNG(&file); err != nil {
		h.emit(NewImageError(c.ID, err.Error()))
		return
	}
	img = nil // megabytes, and the sending below can take a while on a slow link

	for more := true; more; {
		for box.Queued() > imageBacklog {
			time.Sleep(imagePoll)
			if !current() {
				return
			}
		}
		if !current() {
			return
		}
		part := file.Next(imageChunk)
		more = file.Len() > 0
		h.emit(NewImageData(c.ID, part, more))
	}
}

// winsize is a pane's size as its PTY reports it (TIOCGWINSZ), pixels included.
// The pixels are how a program with a picture to show learns how big a cell is,
// and most take 0 to mean the terminal can't show one.
func winsize(cols, rows uint16, cellW, cellH uint32) *pty.Winsize {
	px := func(cells uint16, size uint32) uint16 {
		return uint16(min(uint64(cells)*uint64(size), math.MaxUint16))
	}
	return &pty.Winsize{Cols: cols, Rows: rows, X: px(cols, cellW), Y: px(rows, cellH)}
}
