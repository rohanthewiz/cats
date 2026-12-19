//go:build ghostty

package main

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/qr"
)

// The browser half of device pairing and device-grant management: what the
// sidebar's connections dialog (js/43-conns.js) calls instead of opening a
// terminal for `catctl pair` / `catctl device-grants` / `catctl
// revoke-device-grant`. pair.go's header explains why the browser may now do
// this at all, and why it is still answered here rather than by the §7 table.
//
//	connections dialog                         catway
//	  "pair a new device"  ── cmd pair ──────▶ mintPair ──▶ PairInfo
//	                       ◀── + uri, qr path ─┘           (same as catctl pair)
//	  paired-devices list  ── cmd device.grants ▶ handleDeviceGrants
//	  "revoke…" (confirm)  ── cmd device.revoke ▶ handleDeviceRevoke
//
// The command names are the control socket's own (ctlproto.MethodPair,
// MethodDeviceGrants, MethodDeviceRevoke), so one name means one thing on
// either front end, and the grant handlers are the very functions the socket
// calls. Only pair gets a browser-specific result, because a page cannot
// render the terminal QR code catctl prints.

// browserPairResult is MethodPair's answer to a browser: the control socket's
// PairInfo plus what catctl would otherwise compute client-side — the deep link
// and the QR code drawn from it.
type browserPairResult struct {
	ctlproto.PairInfo
	// URI is the cats:// link the code encodes (ctlproto.PairURI), shown under
	// the code for a device that cannot scan, and copyable.
	URI string `json:"uri"`
	// QR is the code as SVG path data, or nil when the link is too long to
	// encode (the link alone still pairs; catctl falls back the same way).
	QR *browserQR `json:"qr,omitempty"`
}

// browserQR is a QR symbol as the page draws it: Size modules a side, Path the
// dark modules (qr.Code.SVGPath), Quiet the margin the page must leave.
type browserQR struct {
	Size  int    `json:"size"`
	Path  string `json:"path"`
	Quiet int    `json:"quiet"`
}

// handleCredentialCmd answers the browser's credential commands and reports
// whether m was one; handleCmd sends everything else on to app.Dispatcher.
// Loop goroutine (it is called from handleCmd).
//
// The work runs on its own goroutine and only the reply is posted back to the
// loop. Revoking writes the grant store to disk, and the loop is what every
// pane's frames go through, so a slow disk would otherwise freeze every
// terminal for the length of an fsync. The grant handlers already run off the
// loop when catctl calls them (on the ctlproto connection goroutine), so this
// is the placement they were written for.
func (o *orch) handleCredentialCmd(c *client, m *browserproto.Cmd) bool {
	switch m.Name {
	case ctlproto.MethodPair, ctlproto.MethodDeviceGrants, ctlproto.MethodDeviceRevoke:
	default:
		return false
	}
	r := loopResponder{o: o, inner: browserResponder{o: o, c: c, id: m.ID}}
	who := c.describe()
	params := m.Params
	name := m.Name
	go func() {
		switch name {
		case ctlproto.MethodPair:
			o.browserPair(params, who, r)
		case ctlproto.MethodDeviceGrants:
			o.handleDeviceGrants(r)
		case ctlproto.MethodDeviceRevoke:
			// handleDeviceRevoke logs the revocation itself; this line adds
			// which window asked, which the socket path has no need for (the
			// socket is the owner by construction).
			log.Printf("catway: device grant revoke requested from the browser by %s", who)
			o.handleDeviceRevoke(params, r)
		}
	}()
	return true
}

// browserPair mints a DEVICE pairing token for the connections dialog. A peer
// grant is refused rather than honoured: the dialog never asks for one, and
// peer pairing stays a control-socket verb (pair.go). Label is passed through,
// so the dialog's optional name becomes the grant's label exactly as
// `catctl pair device <label>` would make it.
func (o *orch) browserPair(params json.RawMessage, who string, r app.Responder) {
	var pp ctlproto.PairParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &pp); err != nil {
			r.Fail("pair: " + err.Error())
			return
		}
	}
	if pp.Peer {
		r.Fail("pair: peer pairing is not offered to the browser; run `catctl pair peer` on this machine")
		return
	}
	pp.Label = cleanClientLabel(pp.Label) // same bound and hygiene as a client label
	info, err := o.mintPair(pp, "the browser ("+who+")")
	if err != nil {
		r.Fail(err.Error())
		return
	}
	r.OK(newBrowserPairResult(info))
}

// newBrowserPairResult adds the link and its code to a minted PairInfo.
func newBrowserPairResult(info ctlproto.PairInfo) browserPairResult {
	res := browserPairResult{PairInfo: info, URI: ctlproto.PairURI(info)}
	if code, err := qr.Encode(res.URI); err == nil {
		res.QR = &browserQR{Size: code.Size, Path: code.SVGPath(), Quiet: qr.QuietZone}
	}
	return res
}

// loopResponder carries a reply made off the loop back onto it. A
// browserResponder writes to the connection's queue, which only the loop may
// touch (enqueue reads o.conns), so the goroutine posts the reply rather than
// sending it. A connection that closed meanwhile is simply skipped by enqueue.
type loopResponder struct {
	o     *orch
	inner browserResponder
}

func (r loopResponder) WantsReply() bool { return r.inner.WantsReply() }
func (r loopResponder) OK(data any)      { r.o.post(func() { r.inner.OK(data) }) }
func (r loopResponder) Fail(msg string)  { r.o.post(func() { r.inner.Fail(msg) }) }

// describe names a connection for a log line: its census id, its label, and
// where it connected from. Fixed fields only (set in serve before the client
// was published), so it is safe to call from any goroutine.
func (c *client) describe() string {
	where := c.addr
	if c.local {
		where = "this machine"
	}
	label := c.label
	if label == "" {
		label = "unlabelled client"
	}
	return fmt.Sprintf("conn %d, %s, %s", c.id, label, where)
}
