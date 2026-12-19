//go:build ghostty

package main

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/ctlproto"
)

// peerAddr feeds the connections list: a network peer shows its bare IP, and
// anything on this machine shows as local with no address at all.
func TestPeerAddr(t *testing.T) {
	for _, c := range []struct {
		name  string
		in    net.Addr
		addr  string
		local bool
	}{
		{"lan v4", &net.TCPAddr{IP: net.ParseIP("192.168.1.40"), Port: 51234}, "192.168.1.40", false},
		{"v4-mapped on a dual-stack listener", &net.TCPAddr{IP: net.ParseIP("::ffff:10.0.0.5"), Port: 1}, "10.0.0.5", false},
		{"lan v6", &net.TCPAddr{IP: net.ParseIP("fd00::12"), Port: 1}, "fd00::12", false},
		{"loopback v4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 1}, "", true},
		{"loopback v6", &net.TCPAddr{IP: net.ParseIP("::1"), Port: 1}, "", true},
		{"unix socket", &net.UnixAddr{Name: "/tmp/x.sock", Net: "unix"}, "", true},
		{"no address", nil, "", true},
	} {
		addr, local := peerAddr(c.in)
		if addr != c.addr || local != c.local {
			t.Errorf("%s: peerAddr = (%q, %v), want (%q, %v)", c.name, addr, local, c.addr, c.local)
		}
	}
}

// The client label is echoed to every window in every census, so it is
// trimmed, stripped of control characters and bounded.
func TestCleanClientLabel(t *testing.T) {
	if got := cleanClientLabel("  Chrome · macOS \n"); got != "Chrome · macOS" {
		t.Errorf("trim: got %q", got)
	}
	if got := cleanClientLabel("a\x1b[31mb\x07c"); got != "a[31mbc" {
		t.Errorf("control characters: got %q", got)
	}
	long := strings.Repeat("é", clientLabelMax+20)
	if got := []rune(cleanClientLabel(long)); len(got) != clientLabelMax {
		t.Errorf("bound: got %d runes, want %d", len(got), clientLabelMax)
	}
}

// The browser's pairing result carries the same deep link catctl prints and a
// QR code drawn from it, so a phone scanning the dialog redeems exactly what
// it would have redeemed from the terminal.
func TestBrowserPairMintsADeviceCodeWithItsQR(t *testing.T) {
	o, _ := newPairOrch(t, "pw")
	r := &pairResponder{}
	o.browserPair(json.RawMessage(`{"label":"  fold\n"}`), "conn 1, test, this machine", r)
	if !r.done || r.err != "" {
		t.Fatalf("browserPair: done=%v err=%q", r.done, r.err)
	}
	res, ok := r.data.(browserPairResult)
	if !ok {
		t.Fatalf("result is %T, want browserPairResult", r.data)
	}
	if res.Kind != "" {
		t.Errorf("kind = %q, want a device grant", res.Kind)
	}
	if res.Token == "" || res.URL != "https://192.168.1.24:8421" || res.Fingerprint != "abc123" {
		t.Errorf("PairInfo not carried through: %+v", res.PairInfo)
	}
	if res.URI != ctlproto.PairURI(res.PairInfo) || !strings.HasPrefix(res.URI, ctlproto.PairScheme+"?") {
		t.Errorf("uri = %q, want ctlproto.PairURI of the same info", res.URI)
	}
	if res.QR == nil || res.QR.Size < 21 || res.QR.Path == "" || res.QR.Quiet != 4 {
		t.Errorf("qr = %+v, want a drawable code", res.QR)
	}
	// The JSON a page receives flattens PairInfo beside the additions.
	b, _ := json.Marshal(res)
	for _, k := range []string{`"token"`, `"expires_at"`, `"uri"`, `"qr"`, `"path"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("marshalled result lacks %s: %s", k, b)
		}
	}
}

// Peer pairing stays on the control socket; the browser asking for it is
// refused rather than quietly handed a device code.
func TestBrowserPairRefusesPeer(t *testing.T) {
	o, _ := newPairOrch(t, "pw")
	r := &pairResponder{}
	o.browserPair(json.RawMessage(`{"peer":true}`), "conn 1", r)
	if !r.done || r.err == "" || r.data != nil {
		t.Fatalf("peer pairing from the browser: data=%v err=%q", r.data, r.err)
	}
}

// The three credential commands are answered by the orchestrator, off the
// loop, and never reach app.Dispatcher; everything else falls through to it.
// The reply comes back as a posted closure, because only the loop may write
// to a connection's queue.
func TestHandleCredentialCmdInterceptsOnlyItsMethods(t *testing.T) {
	o, _ := newPairOrch(t, "pw")
	o.mailbox = make(chan func(), 4)
	c := &client{id: 1, label: "test", local: true}

	if o.handleCredentialCmd(c, &browserproto.Cmd{ID: "x", Name: "pane.list"}) {
		t.Fatal("a §7 command was intercepted")
	}
	for _, name := range []string{ctlproto.MethodPair, ctlproto.MethodDeviceGrants, ctlproto.MethodDeviceRevoke} {
		if !o.handleCredentialCmd(c, &browserproto.Cmd{ID: "x", Name: name}) {
			t.Errorf("%s was not intercepted", name)
			continue
		}
		select {
		case fn := <-o.mailbox:
			if fn == nil {
				t.Errorf("%s posted a nil reply", name)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s never posted its reply to the loop", name)
		}
	}
}
