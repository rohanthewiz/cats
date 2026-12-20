//go:build ghostty

package main

import (
	"log"
	"net"
	"sync"

	"github.com/rohanthewiz/cats/internal/peergrant"
)

// grantSockets cuts a revoked device off at once, open socket included.
//
// Auth is checked at the door (authGuard.middleware), and a WebSocket passes
// the door once: after the upgrade nothing on it is a request, so a revoke
// used to refuse only the device's NEXT socket while the open one ran on,
// streaming terminals, until the phone happened to background the app. The
// connections dialog made that visible: the revoked phone stayed under
// "connected now".
//
// Closing the socket needs to know which credential opened it, and the /ws
// handler is never told: rweb hands it a *WSConn, not the request. The guard
// is told, though, and the two run on one goroutine. middleware admits the
// request and calls ctx.Next(), and Next runs the /ws handler, which upgrades
// and then blocks in orch.serve for the socket's whole life. So the guard
// records the connection under the grant that admitted it before calling
// Next, and drops the record when Next returns:
//
//	authGuard.middleware (/ws, device grant G)
//	  │ hold(G, conn) ─────────────────────────▶ byGrant[G] += conn
//	  │ Live(G)? no ─▶ release, 401 (revoked between Check and hold)
//	  │ ctx.Next() ─▶ upgrade ─▶ orch.serve(ws) … blocks while the socket lives
//	  │                                   ▲
//	  │                                   │ read fails, serve's normal teardown:
//	  │                                   │ census, viewers, pane sizes
//	  │                      Store.Revoke(G) ─▶ OnRevoke ─▶ cut(G): close conn
//	  │ release() ◀── Next returns ─────────────────────────────────────────────
//
// What is closed is the connection under the WebSocket, not the WebSocket:
// the guard has only ctx.GetConn(), and writing a close frame without the
// WSConn's write lock could interleave with a frame in flight. So the phone
// sees an abnormal closure (1006), reconnects as it would after any drop, and
// is refused at the door with 401, which is the signal a revoked device
// already got on its next socket. Under TLS the raw TCP connection beneath
// the tls.Conn is closed, not the tls.Conn: tls.Conn.Close sends close_notify
// under the TLS write lock and so waits behind a write stalled on a slow
// phone, and the revoker (a catctl or dialog reply) would wait with it.
//
// Device grants only. A peer grant opens /peer/v1/* request by request, and
// each of those meets Check, so a revoked peer is already refused at its next
// call; a session or the password opened everything else here, and neither
// can be revoked one holder at a time.
//
// Race between admission and revoke: middleware checks the credential, then
// holds the connection. A revoke landing between the two would find nothing
// to cut, so after holding, middleware asks the store whether the grant is
// still Live. Revoke deletes the row before it runs its observers, so either
// the observer sees the held connection or the Live check sees the grant gone.
//
// The same record also names the grant on the connections list (N-093). The
// census row for a phone used to carry only the label the app gave itself
// ("cats-mobile · Android"), while the paired-devices list beside it named
// the grant ("Zfold"), so one phone read as two devices. orch.serve, which
// builds the census row, holds the *WSConn and not the net.Conn the guard
// recorded, so byAddr indexes the same connections by their address pair,
// which the WSConn does expose (LocalAddr/RemoteAddr read through to that
// very net.Conn):
//
//	guard: hold(G, conn) ──▶ byAddr["127.0.0.1:8443|192.168.2.22:51234"] = {conn, G}
//	serve: grantOf(ws.LocalAddr(), ws.RemoteAddr()) ──▶ G ──▶ client.grant
//
// The pair is unique among a listener's open TCP connections, and two
// listeners differ in the local half, so the lookup cannot land on another
// device's socket. It is looked up once, in serve, while the guard is still
// blocked in Next for that very socket, so the record is always present.
type grantSockets struct {
	mu      sync.Mutex
	byGrant map[string]map[net.Conn]struct{} // device grant id → connections it admitted to /ws
	byAddr  map[string]heldConn              // connAddrKey → the connection there and its grant
}

// heldConn is one byAddr entry. The connection is kept beside the grant so a
// release removes only its own entry: two connections can share a key only
// when their transport has no real addresses (net.Pipe in tests reports
// "pipe" for both ends), and then a late release must not erase the newer
// connection's record.
type heldConn struct {
	conn  net.Conn
	grant string
}

// connAddrKey is the byAddr key for a connection with these two addresses,
// or "" when either is missing, in which case the connection is not indexed
// (its row then falls back to the client's own label).
func connAddrKey(local, remote net.Addr) string {
	if local == nil || remote == nil {
		return ""
	}
	return local.String() + "|" + remote.String()
}

// newGrantSockets returns the registry for s, observing its revokes. nil for
// a nil store: then there are no device grants to cut off, and every method
// is a no-op on the nil registry.
func newGrantSockets(s *peergrant.Store) *grantSockets {
	if s == nil {
		return nil
	}
	gs := &grantSockets{byGrant: map[string]map[net.Conn]struct{}{}, byAddr: map[string]heldConn{}}
	s.OnRevoke(func(g peergrant.Grant) {
		if g.Kind != peergrant.KindDevice {
			return
		}
		if n := gs.cut(g.ID); n > 0 {
			log.Printf("catway: closed %d open socket(s) of revoked device grant %s (%s)", n, g.ID, grantWho(g))
		}
	})
	return gs
}

// hold records c as admitted by grant id and returns the function that drops
// the record. Call release exactly once, when the connection's handler has
// returned; it is safe after cut has already closed c.
func (gs *grantSockets) hold(id string, c net.Conn) (release func()) {
	if gs == nil || c == nil {
		return func() {}
	}
	gs.mu.Lock()
	set := gs.byGrant[id]
	if set == nil {
		set = map[net.Conn]struct{}{}
		gs.byGrant[id] = set
	}
	set[c] = struct{}{}
	key := connAddrKey(c.LocalAddr(), c.RemoteAddr())
	if key != "" {
		gs.byAddr[key] = heldConn{conn: c, grant: id}
	}
	gs.mu.Unlock()
	return func() {
		gs.mu.Lock()
		if set := gs.byGrant[id]; set != nil {
			delete(set, c)
			if len(set) == 0 {
				delete(gs.byGrant, id)
			}
		}
		if h, ok := gs.byAddr[key]; ok && h.conn == c {
			delete(gs.byAddr, key)
		}
		gs.mu.Unlock()
	}
}

// grantOf is the id of the device grant that admitted the open connection
// with these addresses, or "" when none did (the password, a session or the
// cookie admitted it, or there is no grant table). The census shows it, so
// the dialog can call a phone by its grant's name.
func (gs *grantSockets) grantOf(local, remote net.Addr) string {
	if gs == nil {
		return ""
	}
	key := connAddrKey(local, remote)
	if key == "" {
		return ""
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	return gs.byAddr[key].grant
}

// cut closes every connection grant id admitted and reports how many. The
// records stay until each handler's release, so a connection is never both
// forgotten and still served. Closing a connection twice (a second revoke
// path racing the first) only returns an error, which is ignored.
//
// The closes happen under mu, which is fine because closing a raw TCP
// connection does not block (rawConn says why that is the one closed), and it
// keeps hold's map from changing underneath the loop.
func (gs *grantSockets) cut(id string) int {
	if gs == nil {
		return 0
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	n := 0
	for c := range gs.byGrant[id] {
		_ = rawConn(c).Close()
		n++
	}
	return n
}

// rawConn is the transport under c: the TCP connection beneath a TLS one,
// else c itself. Closing it fails every pending read and write on c at once,
// without tls.Conn.Close's close_notify, which waits for the TLS write lock.
func rawConn(c net.Conn) net.Conn {
	if t, ok := c.(interface{ NetConn() net.Conn }); ok {
		if raw := t.NetConn(); raw != nil {
			return raw
		}
	}
	return c
}
