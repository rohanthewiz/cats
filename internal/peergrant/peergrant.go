// Package peergrant holds the durable, revocable credentials one catway issues
// to another for peer sync.
//
// # Why a second kind of credential
//
// Peer sync used to authenticate with the peer's shared secret (its
// CATS_PASSWORD), copied by hand into a token_file on the other machine. That
// has three faults a pairing flow can fix:
//
//   - the password travels, and is written to disk somewhere it was never
//     meant to live;
//   - it grants everything — /ws, and with it every shell — when peer sync
//     needs three endpoints;
//   - there is no revoking it short of changing the password, which logs out
//     every browser and every other peer at once.
//
// A device-pairing session (gwauth's pair.go) fixes the first two for a phone,
// but not for a peer: a session dies with the process and after the session
// TTL, and a peer that silently loses its credential every day is worse than
// one holding the password. So a peer gets a grant of its own:
//
//	B: catctl pair peer ──▶ pairing token (5 min, single use, kind=peer)
//	                                   │  pasted into A as a cats://peer link
//	A: catctl attach-peer home cats://peer?u=…&t=…
//	      │
//	      └─ A's catway ── POST /peer/v1/pair {token} ──▶ B
//	                                                     │ RedeemPeerPairToken
//	                                                     │ Store.Mint
//	          token_file (0600) ◀── {credential} ────────┘
//
// The grant is long-lived (it survives restarts of either side), scoped (B
// accepts it on /peer/v1/* and nowhere else) and individually revocable
// (`catctl revoke-peer-grant <id>` on B). B stores only a SHA-256 of the
// credential, so its state directory holds nothing that authenticates anyone.
//
// # Device grants: the same table, a second kind (N-082)
//
// A paired phone had the peer's problem in a milder form: pairing bought it a
// session, and a session dies on every catway restart and after session_ttl.
// With Cats.app's LAN listener a restart is an everyday event (every app
// launch), so every launch meant re-pairing the phone. A phone now redeems its
// pairing token for a device grant instead, when it asks for one (cmd/catway's
// auth.go): a durable credential from this same table, minted, checked, listed
// and revoked exactly as a peer grant is.
//
// The two kinds differ in what they open, and that is decided by the caller,
// not here: a peer grant opens /peer/v1/* only, while a device grant stands in
// for the session it replaces and opens what a session opens (/ws above all).
// What this package guarantees is that the kinds never cross. Each has its own
// credential prefix, every lookup names the kind it wants, and a credential of
// one kind fails every check for the other, so a peer grant cannot open a
// terminal by being presented where a device grant would be accepted.
//
//	kind     prefix      redeemed at              opens
//	peer     catspeer_   POST /peer/v1/pair       /peer/v1/* (sync only)
//	device   catsdev_    POST /login (+ device)   everything a session opens
//
// One table rather than two because the auth subsystem already had one store
// and one open file to get right (single writer, shared by both listeners'
// guards); a second file would double the nil-handling and the "could not
// open" paths for no gain. The file keeps its name, peer-grants.db, because
// renaming it would orphan every grant already issued.
//
// # Storage
//
// btypedb, keyed by grant id. The dataset is a handful of rows, so all of it is
// also mirrored in an in-memory hash → id map: the auth check runs on every
// peer request (and on every device's socket upgrade), and it should be a map
// lookup, not a scan. Ids are unique across both kinds, so `revoke` needs no
// kind to find a row, only to refuse a row of the wrong kind.
package peergrant

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rohanthewiz/btypedb"
)

const (
	// Prefix marks a peer credential. It lets the auth guard skip the store
	// entirely for the password and session tokens that make up nearly all
	// traffic, and it makes a leaked credential recognisable to a secret
	// scanner or a human reading a file — "what is this string?" has an answer.
	Prefix = "catspeer_"

	// DevicePrefix marks a device credential, for the same two reasons. It
	// differs from Prefix so that the kind of a credential is readable from the
	// credential itself: Check rejects the wrong kind on a string compare,
	// before any hashing, and a human holding one knows which door it opens.
	DevicePrefix = "catsdev_"

	// credentialBytes is the entropy behind the prefix: 32 bytes, 43 base64url
	// characters. More than a session or pairing token carries, because this
	// one is long-lived — there is no expiry to cap how long a guess has.
	credentialBytes = 32

	// idBytes sizes the public grant id — 4 bytes, 8 hex characters. It is a
	// handle for `revoke-peer-grant`, not a secret, so it only has to be short
	// enough to type and unique among a handful of rows (Mint retries on the
	// astronomically unlikely collision).
	idBytes = 4

	// maxLabelLen caps a label. Labels come from the redeeming peer (its
	// hostname) as well as from the operator, so they are untrusted text bound
	// for a terminal table.
	maxLabelLen = 64

	// lastUsedGranularity is how stale the persisted LastUsed may get. A sync
	// is three or four requests in a burst; writing the log on each would
	// grow it for no reader's benefit. The in-memory value is always current,
	// and listing reads that.
	lastUsedGranularity = time.Hour
)

// Kind says what a grant was issued for, and so which door its credential
// opens. See the package comment's table.
type Kind string

const (
	// KindPeer is a peer-sync grant. It is also what a row with no kind at all
	// is read as (Open), since every row written before device grants existed
	// is one.
	KindPeer Kind = "peer"
	// KindDevice is a paired device's grant: a durable stand-in for a session.
	KindDevice Kind = "device"
)

// prefix is the credential prefix this kind mints and accepts. An unknown
// kind gets one no credential can start with ("" would match everything), so
// a caller that passes a garbage kind is refused rather than let in.
func (k Kind) prefix() string {
	switch k {
	case KindPeer:
		return Prefix
	case KindDevice:
		return DevicePrefix
	}
	return "\x00unknown-kind"
}

// ErrNotFound reports a revoke of an id with no grant of the asked-for kind.
// Errors returned by Revoke match it with errors.Is; their text names the kind
// ("no such device grant …"), which is what an operator reads.
var ErrNotFound = errors.New("no such grant")

// notFoundError is Revoke's miss: it reads as the kind-specific sentence and
// still satisfies errors.Is(err, ErrNotFound) for callers that branch on it.
type notFoundError struct {
	kind Kind
	id   string
}

func (e notFoundError) Error() string        { return fmt.Sprintf("no such %s grant %q", e.kind, e.id) }
func (e notFoundError) Is(target error) bool { return target == ErrNotFound }

// Grant is one issued credential, minus the credential. Hash is the hex
// SHA-256 of it; nothing that could authenticate is ever stored.
//
// Label is what the grantor's operator typed (`catctl pair peer <label>`,
// `catctl pair device <label>`), and Holder is what the redeemer called itself:
// the peer catway's instance name, or the name a phone reports at /login. They
// are kept apart because they are trusted differently: the first came from the
// owner of this machine, the second from whoever held the pairing token.
//
// Holder's JSON name is "peer" because that is what rows written before device
// grants call it; the tag keeps those rows readable without a migration.
type Grant struct {
	ID       string    `json:"id"`
	Kind     Kind      `json:"kind,omitempty"`
	Label    string    `json:"label,omitempty"`
	Holder   string    `json:"peer,omitempty"`
	Hash     string    `json:"hash"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"last_used,omitzero"`
}

// Store is the grant table. Safe for concurrent use: the auth guard reads it
// from rweb goroutines while the control socket mints and revokes.
type Store struct {
	db *btypedb.DB[string, Grant]

	// mu guards the in-memory mirror. btypedb is itself safe for concurrent
	// use; the mirror is not, and the two are updated together so a revoke
	// cannot leave a hash that still authenticates.
	mu     sync.Mutex
	byHash map[string]*Grant // hash → the live row (mirror of db)
	byID   map[string]*Grant // id → the same row

	// onRevoke holds the OnRevoke observers, under its own lock so an
	// observer may call back into the store (Live, List) without deadlocking
	// on mu, which Revoke has already released by the time they run.
	hookMu   sync.Mutex
	onRevoke []func(Grant)
}

// Open opens (or creates) the store at path and loads it into memory.
//
// SyncAlways (the btypedb default) rather than the ledger's SyncEverySecond:
// writes here are rare — a mint, a revoke, an hourly last-used — and each is a
// security decision. A revoke lost to a power cut would resurrect a credential
// the operator believes is dead.
func Open(path string) (*Store, error) {
	db, err := btypedb.Open(path, btypedb.StringCodec, btypedb.JSONCodec[Grant]())
	if err != nil {
		return nil, fmt.Errorf("peer grants %s: %w", path, err)
	}
	s := &Store{db: db, byHash: map[string]*Grant{}, byID: map[string]*Grant{}}
	for id, g := range db.All() {
		// A row with no kind predates device grants, so it is a peer grant.
		// Normalised in memory only: rewriting the file on open would turn a
		// read into a write for no reader's benefit, and the next LastUsed
		// write-through stores the kind anyway.
		if g.Kind == "" {
			g.Kind = KindPeer
		}
		s.byID[id] = &g
		s.byHash[g.Hash] = &g
	}
	return s, nil
}

// Close flushes and closes the store. Safe on nil and idempotent.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Mint issues a new credential of the given kind, persisting its hash under a
// fresh id. The credential is returned exactly once — here — and is
// unrecoverable after. holder is what the redeemer reported about itself (see
// Grant).
func (s *Store) Mint(kind Kind, label, holder string, now time.Time) (credential string, g Grant, err error) {
	if kind != KindPeer && kind != KindDevice {
		return "", Grant{}, fmt.Errorf("grant: unknown kind %q", kind)
	}
	raw := make([]byte, credentialBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", Grant{}, fmt.Errorf("%s grant: generate credential: %w", kind, err)
	}
	credential = kind.prefix() + base64.RawURLEncoding.EncodeToString(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.freshIDLocked()
	if err != nil {
		return "", Grant{}, err
	}
	g = Grant{
		ID:      id,
		Kind:    kind,
		Label:   cleanLabel(label),
		Holder:  cleanLabel(holder),
		Hash:    hashOf(credential),
		Created: now.UTC(),
	}
	// Persist first, mirror second: a grant that is in memory but not on disk
	// would work until the next restart and then vanish, which reads as a
	// flaky peer (or a phone that has to pair again) rather than a failed mint.
	if err := s.db.Set(id, g); err != nil {
		return "", Grant{}, fmt.Errorf("%s grant: store: %w", kind, err)
	}
	row := g
	s.byID[id] = &row
	s.byHash[row.Hash] = &row
	return credential, g, nil
}

// Check reports whether credential is a live grant of the given kind,
// returning it. A string without that kind's prefix is rejected before any
// hashing, so the guard can call this unconditionally on every bearer token.
//
// The kind is checked twice: by prefix up front, and against the row after the
// lookup. The second check cannot fail for a credential this package minted
// (the prefix and the row's kind are written together in Mint), but it is what
// makes "a peer grant never opens a terminal" a property of the table rather
// than of the prefix strings never colliding.
//
// The lookup is a map probe keyed by SHA-256 of caller input. That is safe
// where a probe keyed by the input itself would not be: timing can at most
// reveal something about the hash of a string the attacker chose, and a
// preimage-resistant hash turns that into nothing about any stored secret.
func (s *Store) Check(kind Kind, credential string, now time.Time) (Grant, bool) {
	if s == nil || !strings.HasPrefix(credential, kind.prefix()) {
		return Grant{}, false
	}
	h := hashOf(credential)

	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.byHash[h]
	if !ok || row.Kind != kind {
		return Grant{}, false
	}
	persist := now.Sub(row.LastUsed) >= lastUsedGranularity
	row.LastUsed = now.UTC()
	if persist {
		// Best effort: a failed write costs an out-of-date "last used" column,
		// and failing the request over it would turn a disk hiccup into an
		// outage of peer sync.
		_ = s.db.Set(row.ID, *row)
	}
	return *row, true
}

// List returns every grant of the given kind, oldest first. The kinds are
// listed apart because they are administered apart (`catctl peer-grants`,
// `catctl device-grants`): a phone in the peer table would invite revoking it
// with the wrong verb.
func (s *Store) List(kind Kind) []Grant {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	out := make([]Grant, 0, len(s.byID))
	for _, g := range s.byID {
		if g.Kind == kind {
			out = append(out, *g)
		}
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Revoke deletes the grant of the given kind with the given id. It takes
// effect on the next request: the mirror entry goes in the same critical
// section as the disk delete, and Check consults nothing else.
//
// An id of the other kind is refused as not found, so `revoke-peer-grant`
// handed a phone's id cannot cut the phone off by accident, and the reverse.
//
// Disk first, as in Mint, but for the opposite reason: a revoke that reached
// memory and not the disk would quietly come back on the next restart — the
// failure an operator would be least likely to notice.
//
// After the row is gone, and with no lock held, every OnRevoke observer is
// told. Check refuses the credential from then on, but a connection it
// admitted earlier is not a request and never asks again; the observers are
// how those are cut off too.
func (s *Store) Revoke(kind Kind, id string) (Grant, error) {
	g, err := s.revoke(kind, id)
	if err != nil {
		return Grant{}, err
	}
	s.hookMu.Lock()
	hooks := s.onRevoke
	s.hookMu.Unlock()
	for _, fn := range hooks {
		fn(g)
	}
	return g, nil
}

// revoke is Revoke's table half, under mu.
func (s *Store) revoke(kind Kind, id string) (Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.byID[id]
	if !ok || row.Kind != kind {
		return Grant{}, notFoundError{kind: kind, id: id}
	}
	if _, err := s.db.Delete(id); err != nil {
		return Grant{}, fmt.Errorf("%s grant: revoke %s: %w", kind, id, err)
	}
	delete(s.byID, id)
	delete(s.byHash, row.Hash)
	return *row, nil
}

// OnRevoke registers fn to run after every successful Revoke, of either kind,
// on the revoking goroutine. fn must not block: the revoke's caller (a catctl
// reply, the dialog's reply, a phone's unpair) waits for it. A nil store
// ignores the call, as it ignores every other.
//
// An observer, not a return value the callers act on, because revokes come
// from several places (the control socket, the browser, a holder's own
// unpair) and a cleanup that each of them had to remember would be skipped
// by the next one added.
func (s *Store) OnRevoke(fn func(Grant)) {
	if s == nil || fn == nil {
		return
	}
	s.hookMu.Lock()
	// A fresh slice rather than an append in place: Revoke iterates a copy of
	// the header taken under hookMu, and must never see this write.
	s.onRevoke = append(append([]func(Grant){}, s.onRevoke...), fn)
	s.hookMu.Unlock()
}

// Live reports whether the grant of the given kind with the given id still
// exists. Unlike Check it takes an id, not a credential, and records no use:
// it is for a holder of an id learned from an earlier Check that needs to
// know the grant was not revoked in between.
func (s *Store) Live(kind Kind, id string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.byID[id]
	return ok && row.Kind == kind
}

// freshIDLocked draws a random id not already in use.
func (s *Store) freshIDLocked() (string, error) {
	b := make([]byte, idBytes)
	for range 8 {
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("grant: generate id: %w", err)
		}
		id := hex.EncodeToString(b)
		if _, taken := s.byID[id]; !taken {
			return id, nil
		}
	}
	// Eight collisions in a 2^32 space with a handful of rows means the
	// random source is broken, not that the table is full.
	return "", errors.New("grant: could not draw an unused id")
}

func hashOf(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

// cleanLabel makes untrusted text safe for a one-line table cell: control
// characters (an escape sequence in a hostname would repaint the operator's
// terminal) become spaces, runs of space collapse, and the length is capped
// on a rune boundary.
func cleanLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxLabelLen {
		s = string(r[:maxLabelLen])
	}
	return s
}
