//go:build darwin

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unsafe"

	"github.com/rohanthewiz/cats/internal/gwtls"
)

// Certificate pinning for the thin client.
//
// catway's --tls certificate is self-signed: there is no CA in a personal
// fleet, so WebKit's default evaluation refuses it and a thin client pointed
// at one used to open a blank window. Every other cats client already answers
// this the same way — the phone pins the fingerprint from its pairing link,
// catway pins a tls:// cathost and a peer (gwtls.ClientConfig) — and this file
// is the Mac client's half of the same rule:
//
//   - a catway with a PIN (remoteTarget.Fingerprint) is accepted when its leaf
//     certificate hashes to exactly that value, and refused otherwise, whatever
//     a CA thinks. The pin replaces the chain and hostname checks rather than
//     waiving them, so a certificate minted for the LAN still validates when it
//     is reached by a Tailscale address that is not in its SANs.
//   - a catway with NO pin gets WebKit's ordinary evaluation. A real
//     certificate (your own, or `tailscale cert`) passes it and nothing here
//     changes. One that fails it is not a dead end: the window shows the
//     certificate's fingerprint and offers to pin it — trust on first use, as
//     ssh does, with `catctl pair` on the server as the thing to compare with.
//   - a pinned catway whose certificate CHANGED is refused with both values on
//     screen. Re-pinning there takes the new fingerprint pasted in from the
//     server, not a click, because "someone is in the middle" and "I renewed
//     the certificate" look identical from here, and only the user can tell
//     them apart.
//
// WebKit asks on every TLS connection a window opens — the page, and the
// WebSocket it then dials (window_darwin.m, didReceiveAuthenticationChallenge):
//
//	leaf DER ──► catappServerTrust(host, port, der)
//	               │
//	   ┌───────────┼──────────────────┬────────────────────────┐
//	not a saved  pinned,           pinned,                 saved, no pin
//	catway       leaf matches      leaf differs                 │
//	   │           │                  │               system trust (CA + name),
//	WebKit's     accept this       refuse; the           evaluated off-thread
//	default      certificate       "changed" page          ok │        │ fails
//	                                                          │        │
//	                                                     WebKit's   refuse; the
//	                                                     default    "check this
//	                                                                certificate" page
//
// Pins belong to host:port, not to a URL string: two saved URLs that reach the
// same listener (a trailing slash, a path) are one server with one
// certificate, so a pin on either applies to both, and pinning updates both.

// trustVerdict is catappServerTrust's answer. The values cross into
// window_darwin.m as plain ints, where an enum restates them — keep the two in
// step.
type trustVerdict int

const (
	// trustDefault: not a catway this client knows, so not ours to judge.
	// WebKit's own evaluation decides, exactly as before pinning existed.
	trustDefault trustVerdict = 0
	// trustPinned: the presented leaf is the pinned one. Accept it.
	trustPinned trustVerdict = 1
	// trustMismatch: a pin exists and this is not it. Refuse, and show why.
	trustMismatch trustVerdict = 2
	// trustUnpinned: a saved catway with no pin. The system's evaluation
	// decides; if it fails, the window offers to pin what was presented.
	trustUnpinned trustVerdict = 3
)

// leafFingerprint is the pin of a certificate: the hex SHA-256 of its DER. The
// same formula as gwtls.Fingerprint and the "Cert SHA-256" line `catctl pair`
// prints, so the value on the trust page can be compared with either by eye.
func leafFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// validFingerprint reports whether fp (already normalised) is a hex SHA-256.
// Anything else can never match a certificate, and a pin that can never match
// is a catway that can never be reached.
func validFingerprint(fp string) bool {
	if len(fp) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(fp)
	return err == nil
}

// targetEndpoint is the host and port a target URL's TLS connection goes to:
// the host lower-cased and without IPv6 brackets (the form WebKit's protection
// space reports), the port defaulted from the scheme. ok is false for anything
// that is not an https URL — plain http has no certificate to pin.
func targetEndpoint(rawURL string) (host string, port int, ok bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return "", 0, false
	}
	port = 443
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return "", 0, false
		}
		port = n
	}
	return strings.ToLower(u.Hostname()), port, true
}

// sameEndpoint compares a target with a protection space's host and port.
func sameEndpoint(rawURL, host string, port int) bool {
	h, p, ok := targetEndpoint(rawURL)
	return ok && p == port && h == strings.ToLower(strings.Trim(host, "[]"))
}

// targets is every catway the config names, the current one first — so when
// two entries reach one endpoint, the one the windows are on is the one whose
// name a trust page shows.
func (c appConfig) targets() []remoteTarget {
	return append([]remoteTarget{c.Remote}, c.Presets...)
}

// pinFor finds the pin for an endpoint. known reports whether any saved catway
// connects there at all; a pin on any of them counts, because a pin is a
// statement about the server, and one entry without it is not a vote to stop
// checking.
func (c appConfig) pinFor(host string, port int) (pin string, known bool) {
	for _, t := range c.targets() {
		if !sameEndpoint(t.URL, host, port) {
			continue
		}
		known = true
		if fp := gwtls.NormalizeFingerprint(t.Fingerprint); fp != "" {
			return fp, true
		}
	}
	return "", known
}

// endpointName is what a trust page calls the catway at an endpoint: the name
// of the first entry that reaches it, else the bare host:port.
func (c appConfig) endpointName(host string, port int) string {
	for _, t := range c.targets() {
		if sameEndpoint(t.URL, host, port) {
			return t.name()
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// setPin pins fp on every entry — the current target and each preset — that
// reaches the endpoint, so the two copies of one catway cannot disagree about
// its certificate. Returns how many entries changed hands.
func (c *appConfig) setPin(host string, port int, fp string) int {
	n := 0
	if sameEndpoint(c.Remote.URL, host, port) {
		c.Remote.Fingerprint = fp
		n++
	}
	for i := range c.Presets {
		if sameEndpoint(c.Presets[i].URL, host, port) {
			c.Presets[i].Fingerprint = fp
			n++
		}
	}
	return n
}

// judgeServerTrust is the whole decision, without WebKit: what to do with the
// certificate presented (as its fingerprint) at host:port, given the config.
func judgeServerTrust(c appConfig, host string, port int, presented string) trustVerdict {
	pin, known := c.pinFor(host, port)
	switch {
	case !known:
		return trustDefault
	case pin == "":
		return trustUnpinned
	case pin == presented:
		return trustPinned
	default:
		return trustMismatch
	}
}

// pendingTrust is the certificate a trust page is showing. A page's "trust"
// can only pin THIS value: the bridge it calls is reachable from any page in
// the window, so pinning whatever fingerprint a message carried would let a
// message choose which certificate is trusted. Requiring it to equal what the
// server actually presented leaves the message one choice: yes.
type pendingTrust struct {
	host      string
	port      int
	presented string
}

// --- cgo exports (called from window_darwin.m) ---------------------------------

// catappServerTrust is asked for every server-trust challenge with the leaf
// certificate's DER. Runs on the main thread, as every WebKit delegate call
// does, which is also where the remote runtime's config is touched.
//
//export catappServerTrust
func catappServerTrust(cHost *C.char, port C.int, der unsafe.Pointer, n C.int) C.int {
	r := activeRemote
	if r == nil || der == nil || n <= 0 {
		// Local mode loads http://127.0.0.1 and never sees a certificate; a
		// challenge there is not a catway this client chose.
		return C.int(trustDefault)
	}
	host := C.GoString(cHost)
	presented := leafFingerprint(C.GoBytes(der, n))
	return C.int(judgeServerTrust(r.cfg, host, int(port), presented))
}

// catappTrustPage is called when a certificate has just been refused, and
// returns the page that says why (the caller frees it). It also records the
// certificate as pending — the one value the page can pin — and ends startup:
// a page to read is in front of the user now, and a progress log over it would
// only be in the way (the same rule as reaching the connect page).
//
//export catappTrustPage
func catappTrustPage(cHost *C.char, port C.int, der unsafe.Pointer, n C.int) *C.char {
	host := C.GoString(cHost)
	presented := ""
	if der != nil && n > 0 {
		presented = leafFingerprint(C.GoBytes(der, n))
	}
	finishBoot()
	r := activeRemote
	if r == nil {
		return C.CString(trustPage(host, net.JoinHostPort(host, strconv.Itoa(int(port))), presented, ""))
	}
	pin, _ := r.cfg.pinFor(host, int(port))
	r.pending = &pendingTrust{host: host, port: int(port), presented: presented}
	where := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if pin != "" {
		log.Printf("refused %s: its certificate %s is not the pinned %s", where, presented, pin)
	} else {
		log.Printf("refused %s: its certificate %s is not trusted by this Mac and is not pinned", where, presented)
	}
	return C.CString(trustPage(r.cfg.endpointName(host, int(port)), where, presented, pin))
}
