//go:build ghostty

package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/wire"
)

// The pixels of a picture in a pane (Kitty graphics), from the daemon that has
// them to a page that is drawing it.
//
//	page                     catway                         cathost
//	 │ ◀─ pane_diff: images ── │ ◀──────── pane_frame ──────── │  where, and a key
//	 │                         │                               │
//	 │ GET /pane-image/5/<key> │                               │
//	 │ ──────────────────────▶ │ ── request_image ───────────▶ │
//	 │                         │ ◀─ image_data, more ───────── │  a PNG in parts,
//	 │                         │ ◀─ image_data, more ───────── │  between frames
//	 │ ◀──────────── 200, PNG ─│ ◀─ image_data ─────────────── │
//
// Over HTTP and not the WebSocket because that carries the terminals, in order. A
// picture of a few megabytes on a phone's link would hold up everything typed
// after it, and would look to backpressure.go like a client that can't keep up.
//
// catway keeps nothing. The daemon has the picture for as long as it is on screen
// and the page has what it fetched, so a copy here would only be a third one. What
// it does do is ask once when several windows want the same picture at the same
// moment, which is what happens each time one appears.

const (
	// imageStall is how long a daemon may go without sending any of a picture
	// before the fetch is given up. A bound on the silence and not on the total,
	// because a big picture on a slow link takes as long as it takes.
	imageStall = 20 * time.Second
	// maxImageFile is the most a picture may come to. The daemon's own limit is
	// 64 MB of pixels a screen, and a PNG of noise is slightly more than its
	// pixels, so an honest one never reaches this.
	maxImageFile = 80 << 20
)

// imageReply is how a fetch ends: the file, or an HTTP status and the reason.
type imageReply struct {
	data   []byte
	status int
	err    string
}

// imageFetch is one picture on its way.
type imageFetch struct {
	host string
	pane uint32
	key  string
	data []byte
	// waiters are the requests it will answer. Each is buffered, so answering
	// never blocks the loop on a request whose client has gone.
	waiters []chan<- imageReply
	timer   *time.Timer
}

// fetchImage starts bringing a picture over, or joins the fetch that is already
// doing so. done gets exactly one reply. Loop-goroutine only.
func (o *orch) fetchImage(pane uint32, key string, done chan<- imageReply) {
	rt := o.panes[pane]
	if rt == nil || rt.exited != nil {
		// The daemon lets go of a pane's terminal when its program ends, pictures
		// and all. A window that was open then still has them.
		done <- imageReply{status: http.StatusNotFound, err: "no such pane"}
		return
	}
	for _, f := range o.imageFetches {
		if f.pane == pane && f.key == key {
			f.waiters = append(f.waiters, done)
			return
		}
	}
	d := o.hostOf(rt)
	if !d.supports(orchestration.FeatureImages) {
		done <- imageReply{status: http.StatusBadGateway, err: "the pane's cathost is offline or too old to serve pictures"}
		return
	}
	o.nextImageReq++
	id := o.nextImageReq
	f := &imageFetch{host: d.id, pane: pane, key: key, waiters: []chan<- imageReply{done}}
	f.timer = time.AfterFunc(imageStall, func() {
		o.post(func() { o.endImage(id, imageReply{status: http.StatusGatewayTimeout, err: "timed out"}) })
	})
	if o.imageFetches == nil {
		o.imageFetches = make(map[uint64]*imageFetch)
	}
	o.imageFetches[id] = f
	d.send(orchestration.NewRequestImage(id, pane, key))
}

// noteImageData takes one part of a picture. host is where it came from: ids are
// handed out here, but a daemon could still send one that isn't its own.
// Loop-goroutine only.
func (o *orch) noteImageData(host string, ev orchestration.ImageData) {
	f := o.imageFetches[ev.ID]
	if f == nil || f.host != host {
		return // given up on already
	}
	switch {
	case ev.Error != "":
		o.endImage(ev.ID, imageReply{status: http.StatusNotFound, err: ev.Error})
	case len(f.data)+len(ev.Data) > maxImageFile:
		o.endImage(ev.ID, imageReply{status: http.StatusBadGateway, err: "the picture is too large"})
	default:
		f.data = append(f.data, ev.Data...)
		if ev.More {
			f.timer.Reset(imageStall)
			return
		}
		o.endImage(ev.ID, imageReply{status: http.StatusOK, data: f.data})
	}
}

// endImage answers everyone waiting on a fetch and forgets it. Harmless for one
// that has ended, which the timer's callback may well find. Loop-goroutine only.
func (o *orch) endImage(id uint64, r imageReply) {
	f := o.imageFetches[id]
	if f == nil {
		return
	}
	delete(o.imageFetches, id)
	f.timer.Stop()
	for _, w := range f.waiters {
		w <- r
	}
}

// failImagesFor ends the fetches a host can no longer answer; "" is every host.
// Loop-goroutine only.
func (o *orch) failImagesFor(host, reason string) {
	for id, f := range o.imageFetches {
		if host == "" || f.host == host {
			o.endImage(id, imageReply{status: http.StatusBadGateway, err: reason})
		}
	}
}

// handlePaneImage serves GET /pane-image/<pane>/<key>. It is behind the auth
// guard like every route (registerRoutes).
func (o *orch) handlePaneImage(ctx rweb.Context) error {
	paneStr, key, _ := strings.Cut(strings.TrimPrefix(ctx.Request().Path(), wire.PathPaneImage), "/")
	pane, err := strconv.ParseUint(paneStr, 10, 32)
	if err != nil || !validImageKey(key) {
		return ctx.Status(http.StatusNotFound).WriteText("no such picture")
	}
	done := make(chan imageReply, 1)
	o.post(func() { o.fetchImage(uint32(pane), key, done) })
	r := <-done
	if r.status != http.StatusOK {
		return ctx.Status(r.status).WriteText(r.err)
	}
	h := ctx.Response()
	h.SetHeader("Content-Type", "image/png")
	// The bytes are a program's, so the type above is the only thing they may be
	// taken for, and only by this page: a picture is as private as the text
	// around it, and another site must not get to embed one.
	h.SetHeader("X-Content-Type-Options", "nosniff")
	h.SetHeader("Cross-Origin-Resource-Policy", "same-origin")
	// The page keeps what it has decoded. A copy in the browser's cache as well
	// would leave what was on a terminal on disk.
	h.SetHeader("Cache-Control", "no-store")
	h.SetBody(r.data)
	return nil
}

// validImageKey: the daemon's keys are 16 hex digits. Checked loosely, since what
// they look like is the daemon's business, but enough that nothing odd from a URL
// is passed on.
func validImageKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, c := range key {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// noteCellSize records what a window says a cell measures, in device pixels. The
// panes hear of it on the next syncDaemon. Loop-goroutine only.
//
// One size for the session, the last one reported, though two windows can differ:
// a program has one terminal and it has one size. Getting it wrong costs a
// picture's sharpness and not its place, because pictures are laid out in cells.
func (o *orch) noteCellSize(w, h uint32) {
	if w > 0 && h > 0 {
		o.cellW, o.cellH, o.cellKnown = w, h, true
	}
}

// cellSizeStale reports whether a pane's program is scaling its pictures by the
// wrong size of cell. It is one that was started, or adopted, before a window
// had said what the size is, or the type has changed since.
//
// Never on a guess: until a window has reported, the size here is a default, and
// sending it would have every program in a restarted session redraw twice. Nor to
// a daemon that ignores it.
func (o *orch) cellSizeStale(rt *paneRuntime) bool {
	return o.cellKnown && (rt.cellW != o.cellW || rt.cellH != o.cellH) &&
		o.hostOf(rt).supports(orchestration.FeatureImages)
}
