//go:build ghostty

package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/config"
	"github.com/rohanthewiz/cats/internal/gwauth"
	"github.com/rohanthewiz/cats/internal/gwtls"
)

// With a main guard (--auth password) the LAN guard is the same credentials
// with a Secure cookie: one password, and a session minted on either listener
// good on both. The copy must not flip the main guard's own flag, which may be
// serving plain HTTP where a Secure cookie would never come back.
func TestBuildLANGuardSharesTheMainGuard(t *testing.T) {
	a, err := gwauth.New("pw", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	main := &authGuard{a: a, secure: false, allowedOrigins: []string{"relay.example"}}
	g, err := buildLANGuard(main, "", time.Hour, nil, t.TempDir())
	if err != nil {
		t.Fatalf("buildLANGuard: %v", err)
	}
	if g == main {
		t.Fatal("buildLANGuard returned the main guard itself, not a copy")
	}
	if g.a != a {
		t.Error("LAN guard has its own authenticator; sessions would not carry across listeners")
	}
	if !g.secure {
		t.Error("LAN guard cookie is not Secure, but the LAN listener is always TLS")
	}
	if main.secure {
		t.Error("building the LAN guard changed the main guard's Secure flag")
	}
	if len(g.allowedOrigins) != 1 || g.allowedOrigins[0] != "relay.example" {
		t.Errorf("allowedOrigins = %v, want the main guard's", g.allowedOrigins)
	}
}

// Under --auth none there is no main guard, and the LAN guard must still be
// armed: the LAN listener exists to be reached from the network.
func TestBuildLANGuardWithoutMainAuth(t *testing.T) {
	g, err := buildLANGuard(nil, "s3cret", time.Hour, nil, t.TempDir())
	if err != nil {
		t.Fatalf("buildLANGuard: %v", err)
	}
	if g == nil || g.a == nil {
		t.Fatal("no LAN guard under --auth none: the network listener would be open")
	}
	if !g.a.CheckSecret("s3cret") {
		t.Error("LAN guard does not accept the configured password")
	}
	if !g.secure {
		t.Error("LAN guard cookie is not Secure")
	}
	if g.grants == nil {
		t.Error("LAN guard has no grant table, so `catctl pair peer` would be refused and phones would get sessions")
	}
}

// Pairing advertises the LAN listener whenever one is up, and is otherwise
// exactly what it was before LAN listeners existed.
func TestPairingTarget(t *testing.T) {
	mainGuard := &authGuard{}
	lanGuard := &authGuard{}

	g, addr, cert := pairingTarget(mainGuard, "127.0.0.1:8422", "", nil)
	if g != mainGuard || addr != "127.0.0.1:8422" || cert != "" {
		t.Errorf("no LAN listener: got (%p, %q, %q), want the main listener", g, addr, cert)
	}

	lan := &lanListener{guard: lanGuard, addr: ":8443", certPath: "/x/cert.pem"}
	g, addr, cert = pairingTarget(nil, "127.0.0.1:8422", "", lan)
	if g != lanGuard || addr != ":8443" || cert != "/x/cert.pem" {
		t.Errorf("LAN listener up: got (%p, %q, %q), want the LAN listener", g, addr, cert)
	}
	// The Cats.app case end to end: no main guard, yet pairing is available,
	// advertises an https URL that is not loopback, and carries the LAN
	// certificate's pin. The listener is built the way startLAN builds it,
	// with a real certificate path, since that is what makes the URL https.
	certPath, _, err := gwtls.EnsureSelfSigned(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := gwtls.Fingerprint(certPath)
	if err != nil {
		t.Fatal(err)
	}
	p := buildPairing(pairingTarget(nil, "127.0.0.1:8422", "",
		&lanListener{guard: &authGuard{a: mustAuth(t)}, addr: ":8443", certPath: certPath}))
	if p == nil {
		t.Fatal("pairing unavailable under --auth none with a LAN listener up")
	}
	if !strings.HasPrefix(p.baseURL, "https://") || strings.Contains(p.baseURL, "127.0.0.1") {
		t.Errorf("pairing advertises %q, want an https URL another device can dial", p.baseURL)
	}
	if !strings.HasSuffix(p.baseURL, ":8443") {
		t.Errorf("pairing advertises %q, want the LAN listener's port", p.baseURL)
	}
	if p.fingerprint != want {
		t.Errorf("pairing pin = %q, want the LAN certificate's %q", p.fingerprint, want)
	}
}

// The property the whole feature rests on, checked over a real socket: a LAN
// listener started beside an --auth none main listener serves TLS with the
// certificate pairing will pin, and refuses a request that carries no
// credential.
//
// The certificate is minted into a temp dir and passed as operator PEMs, so the
// test never touches the user's cached self-signed pair under the config dir.
// The listener binds 127.0.0.1:0, which ValidateLANAddr would refuse; startLAN
// does not validate, by design, so a test can bind somewhere harmless.
func TestStartLANServesTLSBehindTheGuard(t *testing.T) {
	certPath, keyPath, err := gwtls.EnsureSelfSigned(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("mint test certificate: %v", err)
	}
	o := &orch{}
	page := []byte("<html>cats</html>")
	o.page.Store(&page)

	g, err := buildLANGuard(nil, "s3cret", time.Hour, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A known free port rather than ":0": startLAN reports the configured
	// address (it is what pairing advertises), so with ":0" the test would have
	// no port to dial.
	addr := freeLoopbackAddr(t)
	lan, err := startLAN(o, addr, config.TLS{Cert: certPath, Key: keyPath}, "", g)
	if err != nil {
		t.Fatalf("startLAN on %s: %v", addr, err)
	}
	if lan.certPath != certPath || lan.addr != addr || lan.guard != g {
		t.Errorf("lanListener = %+v, want addr %q, cert %q and the guard it was given", lan, addr, certPath)
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // a self-signed test cert; the pin is checked by hand below
		}},
		// See the guard's redirect rather than following it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// No credential: bounced to /login, never served the page.
	resp, err := client.Get("https://" + addr + "/")
	if err != nil {
		t.Fatalf("GET / over TLS: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Errorf("unauthenticated GET / = %d (Location %q), want 302 to /login", resp.StatusCode, resp.Header.Get("Location"))
	}
	if strings.Contains(string(body), "cats</html>") {
		t.Error("unauthenticated GET / was served the app page")
	}

	// The certificate on the wire is the one pairing will pin.
	want, err := gwtls.Fingerprint(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		t.Fatal("response carries no TLS state")
	}
	sum := sha256.Sum256(resp.TLS.PeerCertificates[0].Raw)
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Errorf("served certificate %s, pairing would pin %s", got, want)
	}

	// The password as a bearer token: served.
	req, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("authenticated GET /: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "cats</html>") {
		t.Errorf("authenticated GET / = %d %q, want 200 and the page", resp.StatusCode, body)
	}

	// /ws without a credential is a 401, not a redirect: a native client must
	// fail fast rather than receive an HTML login page.
	resp, err = client.Get("https://" + addr + "/ws")
	if err != nil {
		t.Fatalf("GET /ws: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated /ws = %d, want 401", resp.StatusCode)
	}
}

// A port another program holds is a reported error, not a hang or a panic:
// main turns it into a warning and keeps the Mac window's listener running.
func TestStartLANReportsABusyPort(t *testing.T) {
	certPath, keyPath, err := gwtls.EnsureSelfSigned(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	o := &orch{}
	page := []byte("x")
	o.page.Store(&page)
	g, err := buildLANGuard(nil, "pw", time.Hour, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addr := freeLoopbackAddr(t)
	if _, err := startLAN(o, addr, config.TLS{Cert: certPath, Key: keyPath}, "", g); err != nil {
		t.Fatalf("first startLAN: %v", err)
	}
	if _, err := startLAN(o, addr, config.TLS{Cert: certPath, Key: keyPath}, "", g); err == nil {
		t.Fatal("second startLAN on a held port reported success")
	}
}

// freeLoopbackAddr returns a 127.0.0.1 address with a port that was free a
// moment ago. The listener is closed before returning, so another process could
// take the port in between; on a test machine that window is not worth more
// machinery than this.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func mustAuth(t *testing.T) *gwauth.Authenticator {
	t.Helper()
	a, err := gwauth.New("pw", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
