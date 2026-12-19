//go:build ghostty

package main

import (
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/config"
)

// The LAN listener (--lan-addr / server.lan_addr): a second door into the same
// catway, for devices that are not this machine.
//
//	Mac window ──http──▶ 127.0.0.1:8422   (--addr, as configured: Cats.app runs it --auth none) ─┐
//	                                                                                                ├─▶ one orch,
//	phone      ──https─▶ :8443            (--lan-addr: always TLS, always a password)            ─┘   one route table
//
// Why a second listener rather than reconfiguring the first. Cats.app's catway
// serves its own window on loopback with --auth none (cmd/catapp/supervise.go):
// a login prompt in the Mac's own window is friction, and on loopback nothing
// else can reach it. Opening that listener to the network would mean either
// arming auth for the window too or exposing an unauthenticated terminal to
// the LAN. A second listener keeps each door's policy fixed by what it faces:
// loopback trusts this machine, the network trusts nothing it has not paired.
//
// Why not a second catway on the same cathost. cathost serves one client at a
// time (Serial Attach in cmd/cathost/main.go), so a second catway would wait in
// its accept backlog. It would also hold a separate session model, so it could
// never show the panes the Mac window shows.
//
// What the LAN listener serves is exactly what the main one serves (registerRoutes),
// behind a guard that is always armed:
//
//   - The secret is the main guard's when there is one (--auth password), so a
//     browser on the LAN signs in with the same password and a session minted
//     on either listener is good on both. Under --auth none there is no secret,
//     so one is generated and logged, the same as a password catway started
//     without one. That costs nothing a phone notices: a paired device holds a
//     device grant (devicegrants.go), never the password, and the grant lives
//     in the state directory, so it outlives the generated password.
//   - TLS always. Over the network the session token would otherwise travel in
//     clear, and the self-signed certificate's fingerprint is what pairing pins.
//     The certificate is the one --tls would use (resolveTLS), so with both on
//     the two listeners present the same pin.
//
// Pairing (`catctl pair`) advertises this listener when it is up: it is the
// only one a phone could dial when the main listener is on loopback, and the
// one a phone should dial when the main one is plain HTTP.
//
// A LAN listener that fails to come up is a warning, not a fatal error. The
// main listener is the one the Mac window needs, and a port another program
// happens to hold must not turn into a Cats.app that will not open. The same
// rule already covers the control and hook sockets.

// lanStartTimeout bounds the wait for the LAN listener to bind. tls.Listen
// either binds or fails at once, so this only guards against rweb changing
// shape under us; a catway that hung at startup would be the worse failure.
const lanStartTimeout = 5 * time.Second

// lanListener is a LAN listener that came up: what pairing needs to advertise
// it and mint grants for it.
type lanListener struct {
	guard *authGuard
	// addr is the configured listen address (":8443"), which advertiseURL turns
	// into a dialable URL. Not the bound address: for a wildcard bind, rweb
	// reports "[::]:8443", which carries no more information.
	addr     string
	certPath string
}

// buildLANGuard returns the guard for the LAN listener: the main guard's
// credentials with the cookie marked Secure, or, when the main listener runs
// without auth, a fresh guard over a resolved (or generated) secret.
//
// The main guard is copied, not shared, because secure differs: the main
// listener may be plain HTTP, where a Secure cookie would never be sent back.
// Everything that decides who gets in (the authenticator, which holds the
// secret, the signing key and the pairing tokens, and the grant table of peers
// and devices) is the same pointer, so both listeners agree on every credential.
//
// stateDir is for the grant table when this guard is the only one. Opening
// it only here, and never a second time beside the main guard's, matters:
// the store is a single-writer file.
func buildLANGuard(main *authGuard, password string, ttl time.Duration, allowedOrigins []string, stateDir string) (*authGuard, error) {
	if main != nil {
		g := *main
		g.secure = true
		return &g, nil
	}
	// addr "" only selects buildGuard's log wording for the "none" mode, which
	// this call never takes.
	g, err := buildGuard("password", password, ttl, true, allowedOrigins, "")
	if err != nil {
		return nil, err
	}
	g.attachGrants(openPeerGrants(stateDir))
	return g, nil
}

// startLAN binds the LAN listener at addr and serves the route table on it
// behind g. It returns once the listener is accepting, or with the reason it
// could not.
//
// rweb.Server.Run binds and then blocks until SIGINT/SIGTERM, so it runs on its
// own goroutine. ReadyChan is how the bind is observed: Run signals it after
// the listener exists, and returns an error instead when it cannot bind. errc
// is buffered so that the goroutine can finish without a reader, which happens
// at shutdown, when Run returns nil long after startLAN has returned.
//
// tlsDir is --tls-dir, passed through to resolveTLS so that both listeners
// read (and, if they must, mint) the same pair: the same pin on each.
func startLAN(o *orch, addr string, tlsCfg config.TLS, tlsDir string, g *authGuard) (*lanListener, error) {
	certPath, keyPath, err := resolveTLS(tlsCfg.Cert, tlsCfg.Key, tlsCfg.SANs, tlsDir)
	if err != nil {
		return nil, fmt.Errorf("tls: %w", err)
	}
	ready := make(chan struct{}, 1)
	s := rweb.NewServer(rweb.ServerOptions{
		Address:   addr,
		TLS:       rweb.TLSCfg{UseTLS: true, TLSAddr: addr, CertFile: certPath, KeyFile: keyPath},
		Verbose:   true,
		ReadyChan: ready,
	})
	registerRoutes(s, o, g)

	errc := make(chan error, 1)
	go func() { errc <- s.Run() }()
	select {
	case <-ready:
	case err := <-errc:
		if err == nil {
			err = errors.New("stopped before it accepted connections")
		}
		return nil, err
	case <-time.After(lanStartTimeout):
		return nil, fmt.Errorf("did not start within %s", lanStartTimeout)
	}
	log.Printf("catway: LAN listener at %s (password required; pair a device with `catctl pair`)",
		advertiseURL("https", addr))
	return &lanListener{guard: g, addr: addr, certPath: certPath}, nil
}

// pairingTarget picks the listener a paired device should dial: the LAN
// listener when one is up, else the main one, exactly as before LAN listeners
// existed. A nil guard on the chosen side still means "nothing to pair with"
// (buildPairing returns nil for it).
func pairingTarget(mainGuard *authGuard, mainAddr, mainCert string, lan *lanListener) (*authGuard, string, string) {
	if lan != nil {
		return lan.guard, lan.addr, lan.certPath
	}
	return mainGuard, mainAddr, mainCert
}
