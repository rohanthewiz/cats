//go:build ghostty

package main

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/peergrant"
)

// pipeClosed reports whether c's peer has been closed: a read on the far end
// of a net.Pipe fails with EOF once the near end is closed, and blocks while
// it is open (bounded here by a short deadline).
func pipeClosed(t *testing.T, far net.Conn) bool {
	t.Helper()
	_ = far.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := far.Read(make([]byte, 1))
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	t.Fatalf("unexpected read result: %v", err)
	return false
}

// A device revoke closes every socket that grant admitted and no other: not
// another device's, and not on a peer revoke. release forgets a connection,
// so a revoke after the socket ended closes nothing.
func TestGrantSocketsCutOnRevoke(t *testing.T) {
	store, err := peergrant.Open(filepath.Join(t.TempDir(), "grants.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	gs := newGrantSockets(store)
	now := time.Now()
	_, fold, _ := store.Mint(peergrant.KindDevice, "fold", "phone", now)
	_, tab, _ := store.Mint(peergrant.KindDevice, "tab", "tablet", now)
	_, mini, _ := store.Mint(peergrant.KindPeer, "mini", "", now)

	foldNear1, foldFar1 := net.Pipe()
	foldNear2, foldFar2 := net.Pipe()
	tabNear, tabFar := net.Pipe()
	defer foldFar1.Close()
	defer foldFar2.Close()
	defer tabFar.Close()
	defer tabNear.Close()
	release1 := gs.hold(fold.ID, foldNear1)
	release2 := gs.hold(fold.ID, foldNear2)
	releaseTab := gs.hold(tab.ID, tabNear)
	defer releaseTab()

	if _, err := store.Revoke(peergrant.KindPeer, mini.ID); err != nil {
		t.Fatal(err)
	}
	if pipeClosed(t, foldFar1) || pipeClosed(t, tabFar) {
		t.Fatal("a peer revoke closed a device socket")
	}

	if _, err := store.Revoke(peergrant.KindDevice, fold.ID); err != nil {
		t.Fatal(err)
	}
	if !pipeClosed(t, foldFar1) || !pipeClosed(t, foldFar2) {
		t.Fatal("the revoked device's sockets are still open")
	}
	if pipeClosed(t, tabFar) {
		t.Fatal("revoking one device closed another's socket")
	}

	// The handlers return after the cut; their releases empty the record.
	release1()
	release2()
	release1() // a second release is harmless
	gs.mu.Lock()
	_, left := gs.byGrant[fold.ID]
	gs.mu.Unlock()
	if left {
		t.Error("released connections are still recorded")
	}

	// A socket that ended before its grant was revoked is not touched.
	releaseTab()
	if _, err := store.Revoke(peergrant.KindDevice, tab.ID); err != nil {
		t.Fatal(err)
	}
	if pipeClosed(t, tabFar) {
		t.Error("a revoke closed a connection whose socket had already been released")
	}
}

// A nil registry (no grant table) accepts every call and does nothing, so the
// guard needs no nil checks of its own.
func TestGrantSocketsNil(t *testing.T) {
	if gs := newGrantSockets(nil); gs != nil {
		t.Fatalf("newGrantSockets(nil) = %v, want nil", gs)
	}
	var gs *grantSockets
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	gs.hold("x", near)()
	if n := gs.cut("x"); n != 0 {
		t.Errorf("nil cut = %d", n)
	}
}
