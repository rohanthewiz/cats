//go:build ghostty

package main

import (
	"net"
	"strings"
	"testing"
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
