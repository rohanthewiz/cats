package peergrant

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/btypedb"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "peer-grants.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

var t0 = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

func TestMintThenCheck(t *testing.T) {
	s, _ := openTemp(t)
	cred, g, err := s.Mint(KindPeer, "home mini", "me@laptop", t0)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if !strings.HasPrefix(cred, Prefix) {
		t.Errorf("credential %q lacks prefix %q", cred, Prefix)
	}
	if strings.Contains(g.Hash, cred) || g.Hash == "" {
		t.Errorf("grant hash %q is empty or carries the credential", g.Hash)
	}
	got, ok := s.Check(KindPeer, cred, t0.Add(time.Minute))
	if !ok || got.ID != g.ID || got.Label != "home mini" || got.Holder != "me@laptop" || got.Kind != KindPeer {
		t.Fatalf("Check = %+v, %v; want grant %s", got, ok, g.ID)
	}
	if !got.LastUsed.Equal(t0.Add(time.Minute)) {
		t.Errorf("LastUsed = %v, want %v", got.LastUsed, t0.Add(time.Minute))
	}
}

func TestCheckRejects(t *testing.T) {
	s, _ := openTemp(t)
	cred, _, err := s.Mint(KindPeer, "", "", t0)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"",
		"hunter2",                           // no prefix: the shared password path
		Prefix,                              // prefix alone
		Prefix + "AAAAAAAAAAAAAAAAAAAAAAAA", // well-formed, never issued
		cred[:len(cred)-1],                  // truncated
		cred + "x",                          // extended
	} {
		if _, ok := s.Check(KindPeer, bad, t0); ok {
			t.Errorf("Check(%q) accepted", bad)
		}
	}
	var nilStore *Store
	if _, ok := nilStore.Check(KindPeer, cred, t0); ok {
		t.Error("nil store accepted a credential")
	}
}

func TestRevoke(t *testing.T) {
	s, _ := openTemp(t)
	credA, a, _ := s.Mint(KindPeer, "a", "", t0)
	credB, b, _ := s.Mint(KindPeer, "b", "", t0.Add(time.Second))

	if _, err := s.Revoke(KindPeer, a.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, ok := s.Check(KindPeer, credA, t0); ok {
		t.Error("revoked credential still authenticates")
	}
	if _, ok := s.Check(KindPeer, credB, t0); !ok {
		t.Error("revoking one grant broke another")
	}
	if _, err := s.Revoke(KindPeer, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Revoke err = %v, want ErrNotFound", err)
	}
	if l := s.List(KindPeer); len(l) != 1 || l[0].ID != b.ID {
		t.Errorf("List after revoke = %+v, want only %s", l, b.ID)
	}
}

// OnRevoke observers run after a successful revoke, see the grant already
// gone (Live false: an observer that re-checks must not find it), may call
// back into the store, and are not told about a revoke that failed.
func TestOnRevokeAndLive(t *testing.T) {
	s, _ := openTemp(t)
	_, a, _ := s.Mint(KindDevice, "fold", "phone", t0)
	_, b, _ := s.Mint(KindPeer, "mini", "", t0)

	if !s.Live(KindDevice, a.ID) || !s.Live(KindPeer, b.ID) {
		t.Fatal("fresh grants are not Live")
	}
	if s.Live(KindPeer, a.ID) {
		t.Error("Live answered for the wrong kind")
	}

	var got []Grant
	var liveDuring []bool
	s.OnRevoke(func(g Grant) {
		got = append(got, g)
		liveDuring = append(liveDuring, s.Live(g.Kind, g.ID)) // re-entry must not deadlock
	})
	s.OnRevoke(nil) // ignored

	if _, err := s.Revoke(KindDevice, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke(KindDevice, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke err = %v", err)
	}
	if _, err := s.Revoke(KindPeer, b.ID); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != a.ID || got[0].Kind != KindDevice || got[1].ID != b.ID {
		t.Fatalf("observer saw %+v, want %s then %s (not the failed revoke)", got, a.ID, b.ID)
	}
	if liveDuring[0] || liveDuring[1] {
		t.Error("a grant was still Live while its observers ran")
	}
	if s.Live(KindDevice, a.ID) {
		t.Error("revoked grant is Live")
	}

	var nilStore *Store
	nilStore.OnRevoke(func(Grant) {}) // must not panic
	if nilStore.Live(KindDevice, a.ID) {
		t.Error("nil store reported a live grant")
	}
}

// The property the whole package exists for: a grant outlives the process
// that issued it, and so does a revocation.
func TestSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer-grants.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	keep, _, _ := s.Mint(KindPeer, "keep", "", t0)
	gone, goneG, _ := s.Mint(KindPeer, "gone", "", t0.Add(time.Second))
	if _, err := s.Revoke(KindPeer, goneG.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, ok := s2.Check(KindPeer, keep, t0); !ok {
		t.Error("grant lost across reopen")
	}
	if _, ok := s2.Check(KindPeer, gone, t0); ok {
		t.Error("revoked grant resurrected by reopen")
	}
}

func TestListOrderAndLabels(t *testing.T) {
	s, _ := openTemp(t)
	_, second, _ := s.Mint(KindPeer, "second", "", t0.Add(time.Hour))
	_, first, _ := s.Mint(KindPeer, "first", "evil\x1b[2Jhost\n", t0)
	l := s.List(KindPeer)
	if len(l) != 2 || l[0].ID != first.ID || l[1].ID != second.ID {
		t.Fatalf("List order = %+v", l)
	}
	if l[0].Holder != "evil [2Jhost" {
		t.Errorf("control characters survived in holder label: %q", l[0].Holder)
	}
	long := strings.Repeat("é", maxLabelLen+10)
	_, g, _ := s.Mint(KindPeer, long, "", t0)
	if n := len([]rune(g.Label)); n != maxLabelLen {
		t.Errorf("label length %d runes, want capped at %d", n, maxLabelLen)
	}
}

// LastUsed is written through at most once per granularity window; the
// in-memory value is always current.
func TestLastUsedThrottled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer-grants.db")
	s, _ := Open(path)
	cred, _, _ := s.Mint(KindPeer, "", "", t0)
	s.Check(KindPeer, cred, t0.Add(2*time.Hour))               // persisted: first use
	s.Check(KindPeer, cred, t0.Add(2*time.Hour+5*time.Minute)) // in memory only
	if got := s.List(KindPeer)[0].LastUsed; !got.Equal(t0.Add(2*time.Hour + 5*time.Minute)) {
		t.Errorf("in-memory LastUsed = %v", got)
	}
	_ = s.Close()

	s2, _ := Open(path)
	defer s2.Close()
	if got := s2.List(KindPeer)[0].LastUsed; !got.Equal(t0.Add(2 * time.Hour)) {
		t.Errorf("persisted LastUsed = %v, want the throttled %v", got, t0.Add(2*time.Hour))
	}
}

// The property device grants rest on: the two kinds share a table and never
// cross. A peer credential must not pass a device check (it would open /ws), a
// device credential must not pass a peer check, and neither kind's revoke or
// listing reaches the other's rows.
func TestKindsNeverCross(t *testing.T) {
	s, _ := openTemp(t)
	peerCred, peerG, err := s.Mint(KindPeer, "laptop", "me@laptop", t0)
	if err != nil {
		t.Fatal(err)
	}
	devCred, devG, err := s.Mint(KindDevice, "fold", "Pixel Fold", t0.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(devCred, DevicePrefix) || strings.HasPrefix(devCred, Prefix) {
		t.Fatalf("device credential %q has the wrong prefix", devCred)
	}
	if g, ok := s.Check(KindDevice, devCred, t0); !ok || g.ID != devG.ID || g.Kind != KindDevice || g.Holder != "Pixel Fold" {
		t.Fatalf("Check(device) = %+v, %v", g, ok)
	}
	if _, ok := s.Check(KindDevice, peerCred, t0); ok {
		t.Error("a peer credential passed the device check")
	}
	if _, ok := s.Check(KindPeer, devCred, t0); ok {
		t.Error("a device credential passed the peer check")
	}
	// The second guard in Check: a row whose kind disagrees with the prefix it
	// is presented under is refused even when the hash matches. Forge one by
	// relabelling the device row in memory as a peer row.
	s.mu.Lock()
	s.byID[devG.ID].Kind = KindPeer
	s.mu.Unlock()
	if _, ok := s.Check(KindDevice, devCred, t0); ok {
		t.Error("Check trusted the prefix over the row's kind")
	}
	s.mu.Lock()
	s.byID[devG.ID].Kind = KindDevice
	s.mu.Unlock()

	if l := s.List(KindDevice); len(l) != 1 || l[0].ID != devG.ID {
		t.Errorf("List(device) = %+v", l)
	}
	if l := s.List(KindPeer); len(l) != 1 || l[0].ID != peerG.ID {
		t.Errorf("List(peer) = %+v", l)
	}
	_, err = s.Revoke(KindPeer, devG.ID)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoking a device id as a peer: err = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "no such peer grant") {
		t.Errorf("error text %q does not name the kind", err)
	}
	if _, ok := s.Check(KindDevice, devCred, t0); !ok {
		t.Error("a wrong-kind revoke removed the device grant")
	}
	if _, err := s.Revoke(KindDevice, devG.ID); err != nil {
		t.Fatalf("Revoke(device): %v", err)
	}
	if _, ok := s.Check(KindDevice, devCred, t0); ok {
		t.Error("revoked device credential still authenticates")
	}
	if _, ok := s.Check(KindPeer, peerCred, t0); !ok {
		t.Error("revoking the device grant broke the peer grant")
	}
	if _, _, err := s.Mint(Kind("bogus"), "", "", t0); err == nil {
		t.Error("Mint accepted an unknown kind")
	}
	if _, ok := s.Check(Kind("bogus"), devCred, t0); ok {
		t.Error("Check accepted an unknown kind")
	}
}

// A table written before device grants existed has rows with no kind and the
// holder under "peer". They must load as peer grants, still authenticate on
// the peer door, and never on the device door.
func TestLegacyRowsAreRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer-grants.db")
	type legacyGrant struct {
		ID      string    `json:"id"`
		Label   string    `json:"label,omitempty"`
		Peer    string    `json:"peer,omitempty"`
		Hash    string    `json:"hash"`
		Created time.Time `json:"created"`
	}
	cred := Prefix + "legacylegacylegacylegacylegacylegacylegacyl"
	db, err := btypedb.Open(path, btypedb.StringCodec, btypedb.JSONCodec[legacyGrant]())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set("0badc0de", legacyGrant{ID: "0badc0de", Label: "old", Peer: "old@host", Hash: hashOf(cred), Created: t0}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, ok := s.Check(KindPeer, cred, t0)
	if !ok || g.Kind != KindPeer || g.Holder != "old@host" || g.Label != "old" {
		t.Fatalf("legacy row: Check(peer) = %+v, %v", g, ok)
	}
	if l := s.List(KindPeer); len(l) != 1 {
		t.Errorf("legacy row missing from List(peer): %+v", l)
	}
	if l := s.List(KindDevice); len(l) != 0 {
		t.Errorf("legacy row listed as a device: %+v", l)
	}
}
