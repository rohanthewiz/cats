//go:build ghostty

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/wire"
)

// imageGet asks for a picture the way a page does, without waiting for it.
func imageGet(o *orch, path string) <-chan rweb.Response {
	s := rweb.NewServer()
	registerRoutes(s, o, nil)
	out := make(chan rweb.Response, 1)
	go func() { out <- s.Request(http.MethodGet, path, nil, nil) }()
	return out
}

func imageResult(t *testing.T, ch <-chan rweb.Response) rweb.Response {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
		return nil
	}
}

func TestPaneImageComesFromThePanesHost(t *testing.T) {
	o, _, remotePane, _, pdRemote := twoHostOrch(t)
	go o.run()
	d := o.hosts[testRemoteHost]
	path := wire.PathPaneImage + itoa(int64(remotePane)) + "/00ff"

	// A daemon from before pictures is not asked for one.
	if r := imageResult(t, imageGet(o, path)); r.Status() != http.StatusBadGateway {
		t.Fatalf("an old daemon: status %d", r.Status())
	}
	d.setFeatures([]string{orchestration.FeatureImages})

	expect := func() orchestration.RequestImage {
		t.Helper()
		var req orchestration.RequestImage
		if err := json.Unmarshal(pdRemote.expect(t, orchestration.MsgRequestImage), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}
	waiting := func(n int) {
		t.Helper()
		for range 200 {
			got := 0
			syncPost(o, func() {
				for _, f := range o.imageFetches {
					got += len(f.waiters)
				}
			})
			if got == n {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never got to %d waiting", n)
	}

	// Two windows, one question, both answered, with the parts in order.
	a := imageGet(o, path)
	req := expect()
	if req.PaneID != remotePane || req.Key != "00ff" {
		t.Fatalf("request = %+v", req)
	}
	b := imageGet(o, path)
	waiting(2)
	// Not from another machine, whatever id it names.
	local := o.hosts[localHostID]
	local.dispatch(orchestration.MsgImageData, mustJSON(t, orchestration.NewImageData(req.ID, []byte("forged"), false)))
	d.dispatch(orchestration.MsgImageData, mustJSON(t, orchestration.NewImageData(req.ID, []byte("one "), true)))
	d.dispatch(orchestration.MsgImageData, mustJSON(t, orchestration.NewImageData(req.ID, []byte("two"), false)))
	for _, ch := range []<-chan rweb.Response{a, b} {
		r := imageResult(t, ch)
		if r.Status() != http.StatusOK || string(r.Body()) != "one two" {
			t.Fatalf("status %d, body %q", r.Status(), r.Body())
		}
		if r.Header("Content-Type") != "image/png" || r.Header("X-Content-Type-Options") != "nosniff" ||
			r.Header("Cache-Control") != "no-store" || r.Header("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Fatal("headers missing")
		}
	}

	// Gone by the time it was asked for.
	a = imageGet(o, path)
	d.dispatch(orchestration.MsgImageData, mustJSON(t, orchestration.NewImageError(expect().ID, orchestration.ErrImageGone)))
	if r := imageResult(t, a); r.Status() != http.StatusNotFound {
		t.Fatalf("gone: status %d", r.Status())
	}

	// The machine goes away halfway through.
	a = imageGet(o, path)
	d.dispatch(orchestration.MsgImageData, mustJSON(t, orchestration.NewImageData(expect().ID, []byte("half"), true)))
	syncPost(o, func() { o.flushPendingFor(testRemoteHost, "cathost connection lost") })
	if r := imageResult(t, a); r.Status() != http.StatusBadGateway || !strings.Contains(string(r.Body()), "connection lost") {
		t.Fatalf("host lost: status %d, %q", r.Status(), r.Body())
	}
	waiting(0)

	for _, bad := range []string{"x/00ff", itoa(int64(remotePane)) + "/..%2f", itoa(int64(remotePane)) + "/", "99999/00ff"} {
		if r := imageResult(t, imageGet(o, wire.PathPaneImage+bad)); r.Status() != http.StatusNotFound {
			t.Errorf("%s: status %d", bad, r.Status())
		}
	}
}

// A pane is told the size of a cell when a window says what it is, though its grid
// has not changed: it was very likely created before there was a window to ask.
func TestCellSizeReachesPanes(t *testing.T) {
	o, _, remotePane, _, pdRemote := twoHostOrch(t)
	go o.run()
	d := o.hosts[testRemoteHost]
	d.setFeatures([]string{orchestration.FeatureImages})

	resize := func() orchestration.Resize {
		t.Helper()
		var r orchestration.Resize
		if err := json.Unmarshal(pdRemote.expect(t, orchestration.MsgResize), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	quiet := func() (stale bool) {
		syncPost(o, func() { stale = o.cellSizeStale(o.panes[remotePane]) })
		return stale
	}
	syncPost(o, func() { o.panes[remotePane].cellW = 0 })
	if quiet() {
		t.Fatal("a pane was to be resized to a cell size nobody has reported")
	}
	syncPost(o, func() { o.noteCellSize(17, 35); o.syncDaemon() })
	if r := resize(); r.PaneID != remotePane || r.CellWidthPx != 17 || r.CellHeightPx != 35 || r.Cols == 0 {
		t.Fatalf("resize = %+v", r)
	}
	if quiet() {
		t.Fatal("still stale after being told")
	}
	// The type grew; then a report without a size, which changes nothing.
	syncPost(o, func() { o.noteCellSize(20, 40); o.syncDaemon() })
	if r := resize(); r.CellWidthPx != 20 {
		t.Fatalf("resize = %+v", r)
	}
	syncPost(o, func() { o.noteCellSize(0, 0) })
	if quiet() {
		t.Fatal("a report without a cell size was taken for one")
	}
}

// A window that comes to a pane later has to be told of its pictures, though the
// frame at hand is a diff that doesn't mention them.
func TestPicturesReachALateWindow(t *testing.T) {
	var g browserproto.Grid
	cell := orchestration.Cell{Symbol: "x", Fg: 1, Bg: 2}
	grid := func() []orchestration.Cell { return []orchestration.Cell{cell, cell, cell, cell} }
	pics := []orchestration.ImagePlacement{{ID: 3, Key: "aa", W: 1, H: 1, Src: &[4]float64{0, 0, 5, 5}, Z: -1}}

	early, late := browserproto.NewFrameTranslator(1), browserproto.NewFrameTranslator(1)
	send := func(f *orchestration.Frame) browserproto.FrameView {
		t.Helper()
		f.Cols, f.Rows, f.Cursor = 2, 2, &orchestration.Cursor{}
		v, ok := g.Apply(f)
		if !ok {
			t.Fatal("frame refused")
		}
		return v
	}
	v := send(&orchestration.Frame{Full: true, Cells: grid(), Images: &pics})
	if f := early.TranslateView(&v).(*browserproto.PaneFrame); len(f.Images) != 1 || f.Images[0].Key != "aa" ||
		f.Images[0].Src == nil || f.Images[0].Z != -1 {
		t.Fatalf("full frame: %+v", f.Images)
	}

	v = send(&orchestration.Frame{Sparse: true})
	if d := early.TranslateView(&v).(*browserproto.PaneDiff); d.Images != nil {
		t.Fatalf("a diff that left the pictures alone lists them: %+v", *d.Images)
	}
	if f := late.TranslateView(&v).(*browserproto.PaneFrame); len(f.Images) != 1 {
		t.Fatalf("the late window's first frame: %+v", f.Images)
	}

	none := []orchestration.ImagePlacement{}
	v = send(&orchestration.Frame{Sparse: true, Images: &none})
	if d := early.TranslateView(&v).(*browserproto.PaneDiff); d.Images == nil || *d.Images == nil || len(*d.Images) != 0 {
		t.Fatal("the last picture's leaving was not passed on as an empty list")
	}
	if v, _ := g.FullView(); len(v.Images) != 0 {
		t.Fatal("the grid still has it")
	}
}
