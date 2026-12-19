//go:build ghostty

package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/gwauth"
	"github.com/rohanthewiz/cats/internal/peergrant"
	"github.com/rohanthewiz/cats/wire"
)

// Device grants: a paired phone that keeps its pairing (N-082).
//
// Pairing used to buy a phone a session, and a session is signed with a key
// that lives only as long as the catway process and lapses at session_ttl. So
// every catway restart, and every day, sent the phone back to More → Forget,
// `catctl pair`, scan. With Cats.app's LAN listener that became the everyday
// case: every app launch restarts catway.
//
// Two fixes were on the table. Persisting the signing key and lengthening the
// device TTL would have kept the restarts cheap, but it writes a key that
// forges sessions for every client to disk, and a long-lived anonymous session
// still cannot be revoked short of rotating that key, which logs out
// everything at once. A grant per device has neither fault: the desk stores
// only a hash, and each phone can be cut off alone. It is the peer grant's
// model (peergrants.go), in the same table under a second kind.
//
//	phone                                   catway (this file + auth.go)
//	  │ POST /login password=<code>           │ admit: password, or spend the code
//	  │   device=<name>, Accept: json  ─────▶ │ grants.Mint(device) ─▶ peer-grants.db (hash)
//	  │ ◀── {credential, grant_id} ────────── │
//	  │ GET /ws  Bearer catsdev_…  ─────────▶ │ authed: grants.Check(device)
//	  │ POST /device/v1/unpair  ────────────▶ │ handleDeviceUnpair: revoke own grant
//	                                          │
//	catctl device-grants / revoke-device-grant <id> ─socket─▶ handleDeviceGrants / handleDeviceRevoke
//	connections dialog: device.grants / device.revoke ─ws──▶ the same two (connsdialog.go)
//
// What a device grant opens is what the session it replaces opened: it is
// accepted in authed() beside the session, so the scope question has the same
// answer it always had for a paired phone. What changes is its lifetime and
// who can end it.
//
// Revocation is checked at the door, like every credential here ("Auth is
// checked once" in docs/subsystems/auth-and-tls.md): revoking a grant refuses
// the device's next request and next socket. A socket it already has open is
// closed at once as well: the guard remembers which grant admitted each /ws
// connection and the grant table tells it of every revoke (grantsockets.go).
// Until that existed, the open socket ran on until the phone dropped it,
// because rweb's WebSocket handler is not given the request and so cannot
// know which credential opened it; the guard, which is, now keeps that.

// handleDeviceGrants answers device.grants. Like handlePeerGrants it runs off
// the loop — on the ctlproto connection goroutine, or on the goroutine
// handleCredentialCmd starts for the browser: the store is safe for
// concurrent use and has nothing to do with the session the loop owns.
func (o *orch) handleDeviceGrants(r app.Responder) {
	s := o.grants()
	if s == nil {
		r.Fail(deviceGrantsUnavailable)
		return
	}
	list := ctlproto.DeviceGrantList{Grants: []ctlproto.DeviceGrant{}}
	for _, g := range s.List(peergrant.KindDevice) {
		list.Grants = append(list.Grants, toWireDeviceGrant(g))
	}
	r.OK(list)
}

// handleDeviceRevoke answers device.revoke. The revocation is effective
// before this returns and is logged, as a peer revoke is.
func (o *orch) handleDeviceRevoke(params json.RawMessage, r app.Responder) {
	s := o.grants()
	if s == nil {
		r.Fail(deviceGrantsUnavailable)
		return
	}
	var p ctlproto.DeviceRevokeParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			r.Fail("device.revoke: " + err.Error())
			return
		}
	}
	if p.ID == "" {
		r.Fail("device.revoke: id is required (catctl device-grants lists them)")
		return
	}
	g, err := s.Revoke(peergrant.KindDevice, p.ID)
	if err != nil {
		r.Fail(err.Error())
		return
	}
	log.Printf("catway: revoked device grant %s (%s)", g.ID, grantWho(g))
	r.OK(toWireDeviceGrant(g))
}

// deviceGrantsUnavailable is peerGrantsUnavailable's wording for the device
// verbs: the same three causes, and the same file.
const deviceGrantsUnavailable = "device grants unavailable: auth is disabled (--auth none) with no LAN listener, the server is starting, or the state directory could not hold " + peerGrantsFile

func toWireDeviceGrant(g peergrant.Grant) ctlproto.DeviceGrant {
	w := ctlproto.DeviceGrant{ID: g.ID, Label: g.Label, Device: g.Holder, Created: g.Created.Unix()}
	if !g.LastUsed.IsZero() {
		w.LastUsed = g.LastUsed.Unix()
	}
	return w
}

// handleDeviceUnpair revokes the device grant the request was authenticated
// with (POST /device/v1/unpair): a phone forgetting this desk cleans up this
// end, so `catctl device-grants` does not fill with credentials nobody holds.
//
// The guard has already admitted the request, so the bearer is some valid
// credential; it is checked again here to learn WHICH grant it was, since the
// guard only answers yes or no. Anything that is not a live device grant (the
// password, a session, a cookie) has nothing to revoke and gets a 400, not a
// 401: the caller is authenticated, it just has no grant. This is
// handlePeerUnpair's shape, for the same reasons.
//
// It is a guard method rather than an orch one because the guard is what this
// listener checks credentials against; both listeners' guards share the table.
func (g *authGuard) handleDeviceUnpair(ctx rweb.Context) error {
	if g.grants == nil {
		return ctx.Status(http.StatusServiceUnavailable).WriteText(deviceGrantsUnavailable)
	}
	token, _ := gwauth.BearerToken(ctx.Request().Header("Authorization"))
	grant, ok := g.grants.Check(peergrant.KindDevice, token, time.Now())
	if !ok {
		return ctx.Status(http.StatusBadRequest).
			WriteText("unpair revokes the device grant the request is authenticated with, and this request carries none")
	}
	if _, err := g.grants.Revoke(peergrant.KindDevice, grant.ID); err != nil {
		dlog.Errorf("catway: device unpair: %v", err)
		return ctx.Status(http.StatusInternalServerError).WriteText("could not revoke the grant; see the catway log")
	}
	log.Printf("catway: revoked device grant %s (%s) at its holder's request (forget)", grant.ID, grantWho(grant))
	return ctx.WriteJSON(wire.DeviceUnpairReply{GrantID: grant.ID})
}
