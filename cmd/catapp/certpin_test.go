//go:build darwin

package main

import (
	"encoding/pem"
	"os"
	"strings"
	"testing"

	"github.com/rohanthewiz/cats/internal/gwtls"
)

// Pinning is a security decision made in Go and carried out in Objective-C, so
// the Go half is tested as the decision it is: which certificate is accepted
// where, what a trust page can and cannot pin, and that the value a user is
// shown is the value `catctl pair` prints.

const (
	pinA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pinB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// The fingerprint the client computes from WebKit's DER must be the one
// catway's pairing prints, or the trust page would ask the user to compare two
// numbers that never agree.
func TestLeafFingerprintIsWhatCatctlPairPrints(t *testing.T) {
	certPath, _, err := gwtls.EnsureSelfSigned(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := gwtls.Fingerprint(certPath)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	if got := leafFingerprint(block.Bytes); got != want {
		t.Fatalf("leafFingerprint = %s, catctl pair prints %s", got, want)
	}
	if !validFingerprint(want) {
		t.Fatalf("a real fingerprint %q fails validFingerprint", want)
	}
}

func TestValidFingerprint(t *testing.T) {
	for fp, want := range map[string]bool{
		pinA:                    true,
		pinA[:63]:               false, // one digit short
		pinA + "a":              false,
		strings.Repeat("g", 64): false, // right length, not hex
		"":                      false,
		colonise(pinA):          false, // callers normalise first; the raw colon form is not a pin
	} {
		if got := validFingerprint(fp); got != want {
			t.Errorf("validFingerprint(%q) = %v, want %v", fp, got, want)
		}
	}
}

// targetEndpoint is how a saved URL is matched to WebKit's protection space,
// which reports a bare host (no brackets) and a numeric port.
func TestTargetEndpoint(t *testing.T) {
	for _, tc := range []struct {
		url  string
		host string
		port int
		ok   bool
	}{
		{"https://home.lan:8443", "home.lan", 8443, true},
		{"https://Home.LAN/", "home.lan", 443, true},
		{"https://[fd7a:115c::1]:8443/x", "fd7a:115c::1", 8443, true},
		{"  https://100.64.0.2:8443  ", "100.64.0.2", 8443, true},
		{"http://home.lan:8421", "", 0, false}, // no certificate to pin
		{"not a url", "", 0, false},
	} {
		h, p, ok := targetEndpoint(tc.url)
		if h != tc.host || p != tc.port || ok != tc.ok {
			t.Errorf("targetEndpoint(%q) = %q %d %v, want %q %d %v", tc.url, h, p, ok, tc.host, tc.port, tc.ok)
		}
	}
}

// The decision table. A pin is about the server at host:port, so it holds for
// every saved spelling of that address, and a different port is a different
// server.
func TestJudgeServerTrust(t *testing.T) {
	cfg := appConfig{
		Remote: remoteTarget{URL: "https://home.lan:8443/"},
		Presets: []remoteTarget{
			{URL: "https://home.lan:8443/"},
			{URL: "https://home.lan:8443", Fingerprint: pinA}, // the pinned spelling
			{URL: "https://work.example"},
		},
	}
	for _, tc := range []struct {
		name      string
		host      string
		port      int
		presented string
		want      trustVerdict
	}{
		{"pinned, matching", "home.lan", 8443, pinA, trustPinned},
		{"pinned, host case from WebKit", "HOME.lan", 8443, pinA, trustPinned},
		{"pinned, changed", "home.lan", 8443, pinB, trustMismatch},
		{"saved, unpinned", "work.example", 443, pinB, trustUnpinned},
		{"another port is another server", "home.lan", 9443, pinA, trustDefault},
		{"never saved", "elsewhere.example", 443, pinA, trustDefault},
	} {
		if got := judgeServerTrust(cfg, tc.host, tc.port, tc.presented); got != tc.want {
			t.Errorf("%s: verdict %d, want %d", tc.name, got, tc.want)
		}
	}
	// A pin hand-edited into config.json in the colon form a certificate
	// viewer shows still pins.
	colons := appConfig{Remote: remoteTarget{URL: "https://h", Fingerprint: strings.ToUpper(colonise(pinA))}}
	if got := judgeServerTrust(colons, "h", 443, pinA); got != trustPinned {
		t.Errorf("colon/upper-case pin: verdict %d, want pinned", got)
	}
}

// Clicking a saved row sends its URL alone. That must reconnect WITHOUT
// unpinning it (and without losing its name), or a click would silently turn a
// pinned catway back into a trust-on-first-use one.
func TestUpsertPresetKeepsPinAndNameOnABareReconnect(t *testing.T) {
	var cfg appConfig
	cfg.upsertPreset(remoteTarget{URL: "https://h:8443", Label: "home", Fingerprint: colonise(pinA)})
	got := cfg.upsertPreset(remoteTarget{URL: "https://h:8443"})
	if got.Label != "home" || got.Fingerprint != pinA {
		t.Fatalf("bare reconnect returned %+v, want the stored name and normalised pin", got)
	}
	if cfg.Presets[0].Fingerprint != pinA {
		t.Fatalf("stored pin = %q, want it normalised and kept", cfg.Presets[0].Fingerprint)
	}
	// A pin that IS given replaces the old one: that is the re-pin path after a
	// renewed certificate.
	cfg.upsertPreset(remoteTarget{URL: "https://h:8443", Fingerprint: pinB})
	if cfg.Presets[0].Fingerprint != pinB || cfg.Presets[0].Label != "home" {
		t.Fatalf("re-pin = %+v", cfg.Presets[0])
	}
}

// A trust page can pin only the certificate the server presented. The bridge
// it calls is reachable from any page in the window, so this is the guard that
// keeps a message from choosing which certificate becomes trusted.
func TestTrustPinsOnlyThePresentedCertificate(t *testing.T) {
	isolateHome(t)
	r := &remoteRuntime{cfg: appConfig{
		Mode:   "remote",
		Remote: remoteTarget{URL: "https://home.lan:8443"},
		Presets: []remoteTarget{
			{URL: "https://home.lan:8443"},
			{URL: "https://home.lan:8443/"},
			{URL: "https://other.lan:8443"},
		},
	}}

	// Nothing pending: there is no certificate on screen to say yes to.
	r.trust(pinA)
	if pin, _ := r.cfg.pinFor("home.lan", 8443); pin != "" {
		t.Fatalf("pinned %q with no trust page showing", pin)
	}

	r.pending = &pendingTrust{host: "home.lan", port: 8443, presented: pinA}
	r.trust(pinB) // not what was presented
	if pin, _ := r.cfg.pinFor("home.lan", 8443); pin != "" {
		t.Fatalf("pinned %q, which the server never presented", pin)
	}
	if r.pending == nil {
		t.Fatal("a refused trust cleared the pending certificate")
	}

	r.trust(strings.ToUpper(colonise(pinA))) // pasted from a certificate viewer
	if r.pending != nil {
		t.Fatal("pending certificate left in place after pinning it")
	}
	if r.cfg.Remote.Fingerprint != pinA || r.cfg.Presets[0].Fingerprint != pinA || r.cfg.Presets[1].Fingerprint != pinA {
		t.Fatalf("every entry for home.lan:8443 should carry the pin: %+v %+v", r.cfg.Remote, r.cfg.Presets)
	}
	if r.cfg.Presets[2].Fingerprint != "" {
		t.Fatalf("another catway was pinned too: %+v", r.cfg.Presets[2])
	}
	// And it was saved, so the next launch is pinned from the start.
	if pin, _ := loadAppConfig().pinFor("home.lan", 8443); pin != pinA {
		t.Fatalf("pin not persisted: %q", pin)
	}
}

// The two trust pages: first use offers a one-click pin of the shown value;
// a changed certificate shows both values and takes a pasted one instead.
func TestTrustPageVariants(t *testing.T) {
	first := trustPage(`<b>home</b>`, "home.lan:8443", pinA, "")
	if !strings.Contains(first, "Trust this certificate") || !strings.Contains(first, pinA) {
		t.Fatal("first-use page is missing its fingerprint or its trust button")
	}
	if strings.Contains(first, `id="fp"`) {
		t.Fatal("first-use page asks for a pasted fingerprint")
	}
	if strings.Contains(first, "<b>home</b>") || !strings.Contains(first, "&lt;b&gt;home&lt;/b&gt;") {
		t.Fatal("the catway's name reached the page unescaped")
	}

	changed := trustPage("home", "home.lan:8443", pinB, pinA)
	if !strings.Contains(changed, pinA) || !strings.Contains(changed, pinB) {
		t.Fatal("changed page must show the pinned and the presented fingerprint")
	}
	if !strings.Contains(changed, `id="fp"`) || strings.Contains(changed, "Trust this certificate") {
		t.Fatal("changed page must take a pasted fingerprint, not a click")
	}
	for _, p := range []string{first, changed} {
		if !strings.Contains(p, "catsPick") {
			t.Fatal("a trust page has no way back to the list of catways")
		}
	}
}

func TestConnectPageMarksPinnedCatways(t *testing.T) {
	page := connectPage([]remoteTarget{
		{URL: "https://a", Label: "a", Fingerprint: pinA},
		{URL: "https://b", Label: "b"},
	}, "", false)
	if strings.Count(page, "· pinned") != 1 || !strings.Contains(page, pinA) {
		t.Fatal("exactly the pinned row should say so, with its pin in the tooltip")
	}
}

// colonise renders a fingerprint the way certificate viewers print it.
func colonise(fp string) string {
	var parts []string
	for i := 0; i < len(fp); i += 2 {
		parts = append(parts, fp[i:i+2])
	}
	return strings.Join(parts, ":")
}
