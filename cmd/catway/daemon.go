//go:build ghostty

package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/config"
	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/terminal"
)

// daemon manages the orchestrator's connection to one cathost: dial +
// hello/welcome, reconciling that host's surviving panes against the model,
// then pumping events until the connection drops — and redialing. All state
// that the pump touches beyond the raw socket lives in orch and is reached by
// posting closures onto the orchestrator loop (never a lock).
//
// One orch holds a daemon per configured host (orch.hosts), each with its own
// dial loop and its own slice of the pane set. Everything host-scoped hangs off
// the daemon's id: reconcile only judges panes whose runtime says they are
// this host's, and a disconnect only fails the requests and waiters belonging
// to it, so one machine going away leaves the others streaming.
type daemon struct {
	o *orch
	// id is the stable host id used across the model, the runtimes, and (later)
	// the wire ("local" for the always-present default host). label is the
	// human-facing name that appears in log lines and error toasts; kind names
	// the transport ("unix", "tcp" or "tls").
	//
	// label is the one of the three that MOVES on a live daemon: a rename in a
	// re-read config lands without a redial (applyHostRoster), from the orch
	// loop, while this daemon's own dial goroutine is logging with it. It is
	// therefore behind mu — write with setLabel, read with name(). id and kind
	// identify the daemon and never change once it is built.
	id    string
	label string
	kind  string
	// socket is the dial target (a unix path, or host:port for tcp/tls), kept
	// for logging and for tests that build a daemon directly; dial is the
	// transport-agnostic way to open a fresh connection, which is why adding
	// tcp and tls meant adding two dialers and no branch in run().
	socket string
	dial   func() (net.Conn, error)
	// spec is the config entry this daemon was built from. It is kept whole so
	// the roster diff (applyHostRoster) can ask the only question that matters
	// when a config is re-read or edited live: is this still the same host, or
	// does it need redialing? Comparing the entry beats comparing the fields
	// pulled out of it, because a field added to config.Host later is then
	// part of the comparison automatically rather than silently ignored.
	spec config.Host
	// quit is closed by stop() to end the dial loop: a detached host must stop
	// redialing, and must do it without the disconnect toast and pending-flush
	// that a real connection loss earns — the panes it held have already been
	// dealt with by the detach itself.
	quit chan struct{}

	// token/tokenFile authenticate us to a cathost started with -token-file.
	// The file is read at each handshake rather than at startup, so rotating a
	// token takes effect on the next reconnect instead of on a catway restart —
	// which matters because the reconnect is exactly what a rotation causes.
	token     string
	tokenFile string

	mu sync.Mutex // guards conn, outbox, peerVersion, lastErr, stopped and label; never held across I/O
	// outbox is the live connection's send queue, created with it in setConn and
	// ended when that connection is replaced or stopped. Every write after the
	// handshake goes through it to one writer goroutine (writePump), so no caller
	// of send — the orchestrator loop above all — ever waits on the socket, and
	// nothing that asks about this host (the roster, connected(), the ping
	// watchdog) can queue behind a stuck write. See outbox for the cycle this
	// breaks.
	outbox *orchestration.Outbox
	// writeStall bounds each write to this host (orchestration.NewStallWriter).
	// Zero means orchestration.DefaultWriteStallTimeout; a field only so tests
	// can shorten or lengthen it.
	writeStall time.Duration
	// writeBudget is the backlog, in bytes, past which the connection is dropped.
	// Zero means orchestration.DefaultOutboxBudget; a field only so tests can shrink it.
	writeBudget int
	// peerVersion is the negotiated protocol version this cathost's welcome
	// agreed to, 0 while disconnected. It is what decides who resolves a pane's
	// git branch: a v3 daemon does it itself (the cwd is on its filesystem), a
	// v2 one cannot, and a v2 daemon is by definition the local one, so catway
	// keeps reading HEAD for it. See resolvesBranch.
	peerVersion int
	// lastErr is why this host is currently unreachable — the dial or session
	// error the retry loop last saw, cleared on a successful handshake. It is
	// what the roster shows beside a disconnected host: "not connected" alone
	// leaves the operator guessing between a stopped daemon, a wrong path and a
	// forward that died, which are three different fixes.
	lastErr string
	conn    net.Conn
	// stopped marks a detached daemon. Checked by the dial loop at both of its
	// waiting points so a detach that lands mid-dial or mid-session ends the
	// goroutine at the next boundary instead of one backoff later.
	stopped bool
	// features is what the connected cathost said it can answer beyond the base
	// protocol (orchestration.Welcome.Features), reset on every disconnect. A
	// request that is not in here is never sent: an older daemon answers an
	// unknown message type with an error event, which would reach the user as a
	// toast about a message they did not send.
	features map[string]bool
	// latency is the last round trip measured by the ping probe, 0 when unknown
	// (never measured, not connected, or a daemon that cannot answer a ping).
	// pingID/pingAt are the outstanding probe: one at a time, because the point
	// is a current reading rather than a distribution, and a single outstanding
	// request is also what makes a missed answer detectable.
	latency time.Duration
	pingID  uint64
	pingAt  time.Time
	// stalled marks a connection this end closed because the peer stopped
	// answering pings. It exists purely so the roster tells the truth: the read
	// error that follows our own Close is "use of closed network connection",
	// which reads to an operator as a bug in catway rather than as a machine
	// that went quiet. Read-and-cleared by the dial loop (takeStalled).
	stalled bool
	// pingSince is when the current run of UNANSWERED probes began, zero when
	// the last one came back. It is separate from pingAt, and the separation is
	// the whole liveness check: pingAt moves with every probe, so measuring the
	// silence from it can never exceed one interval and the timeout below could
	// never fire. (It could not, until a frozen cathost proved it.) pingAt still
	// times the latency of the probe being answered; pingSince times the gap.
	pingSince time.Time
	// statsInterval is what this host has been asked to report its own memory,
	// CPU and disk on (0 = nothing). Held across disconnects so the reconnect
	// can re-establish it without asking the orchestrator what it wanted.
	statsInterval time.Duration
	// cmdMarks is whether this host has been asked to report shell-integration
	// marks for the command ledger. Remembered across a disconnect for the same
	// reason statsInterval is: the reconnect is what applies it.
	cmdMarks bool
	// framePanes is this host's share of the viewport — the panes it should
	// take frames for (framegate.go). framePanesKnown is false until the
	// orchestrator has computed one, so a reconnect during startup does not
	// send an empty list that would mean "nobody is looking at anything".
	framePanes      []uint32
	framePanesKnown bool
	// hookSocket is the path, ON THIS HOST'S MACHINE, of the socket its cathost
	// relays agent hook reports through (Welcome.HookSocket). It is what a pane
	// created here gets as CATS_SOCKET_PATH.
	//
	// Unlike latency and features this is NOT cleared on a disconnect. The path
	// is the daemon's for its lifetime, not the connection's, and the panes
	// already running there were spawned with it in their environment — a value
	// that went away on a reconnect would leave catway unable to give a
	// respawned pane the same socket its neighbours have.
	hookSocket string
	// ctlSocket is the path, on this host's machine, of the socket its cathost
	// relays this catway's control API through. Same lifetime rules as
	// hookSocket, and kept across a disconnect for the same reason.
	//
	// Holding it says nothing about whether it may be used: that is
	// config.Host.ControlRelay, checked on every relayed open.
	ctlSocket string
}

// unixDialer builds the dial func for a unix-socket cathost — the only
// transport catway speaks today, and the one a `ssh -L` forward turns into a
// genuinely remote host with no protocol work at all.
func unixDialer(path string) func() (net.Conn, error) {
	return func() (net.Conn, error) {
		return net.DialTimeout("unix", path, dialTimeout)
	}
}

// dialTimeout bounds one connection attempt. Short, because failing fast is
// what puts the reason on the host's roster row; the retry loop is what keeps
// trying.
const dialTimeout = 3 * time.Second

// tcpDialer builds the dial func for a cleartext cathost. Cleartext is only
// ever defensible on the loopback (an agent sandbox, a container sharing the
// network namespace), so a non-loopback target is refused here as well as at
// the daemon's bind: catway is the half that would be sending the keystrokes.
func tcpDialer(target string) (func() (net.Conn, error), error) {
	if err := requireLoopbackTarget(target); err != nil {
		return nil, err
	}
	return func() (net.Conn, error) {
		return net.DialTimeout("tcp", target, dialTimeout)
	}, nil
}

// tlsDialer builds the dial func for cathost's native remote transport.
//
// With a fingerprint configured the certificate is pinned: chain verification
// is turned off and the peer's leaf must hash to exactly the value the operator
// copied from the daemon's startup log. That is *stronger* than the default for
// this shape of deployment — a personal fleet of boxes has no CA, so the
// alternative to pinning is not a verified chain, it is a skipped check — and
// it is the only reason self-signed certificates are safe here.
//
// With no fingerprint the standard chain+hostname verification applies, which
// is the right behaviour for an operator who fronted their cathost with a real
// certificate. There is no third option: an unpinned, unverified TLS session
// authenticates nobody, and would hand a shell to whatever answered the port.
func tlsDialer(target, fingerprint string) (func() (net.Conn, error), error) {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	want := normalizeFingerprint(fingerprint)
	if want != "" {
		if len(want) != sha256.Size*2 {
			return nil, fmt.Errorf("fingerprint %q: want a hex SHA-256 (%d characters, as cathost prints it)", fingerprint, sha256.Size*2)
		}
		cfg.InsecureSkipVerify = true // replaced, not waived, by the pin below
		cfg.VerifyPeerCertificate = pinnedVerifier(want)
	}
	return func() (net.Conn, error) {
		d := &net.Dialer{Timeout: dialTimeout}
		return tls.DialWithDialer(d, "tcp", target, cfg)
	}, nil
}

// pinnedVerifier checks the peer's leaf certificate against a pinned SHA-256 of
// its DER bytes — the same value gwtls.Fingerprint computes and cathost logs.
// rawCerts[0] is the leaf; nothing else in the chain is consulted, because a
// self-signed certificate *is* the chain.
func pinnedVerifier(want string) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("cathost presented no certificate")
		}
		sum := sha256.Sum256(rawCerts[0])
		got := hex.EncodeToString(sum[:])
		if got != want {
			return fmt.Errorf("cathost certificate fingerprint %s does not match the pinned %s", got, want)
		}
		return nil
	}
}

// normalizeFingerprint accepts the value in the shapes it gets pasted in:
// lower/upper hex, and the colon-separated form openssl and certificate viewers
// print. Anything else fails the length check in tlsDialer.
func normalizeFingerprint(fp string) string {
	return strings.ToLower(strings.NewReplacer(":", "", " ", "", "\n", "").Replace(strings.TrimSpace(fp)))
}

// requireLoopbackTarget mirrors cathost's own bind-time refusal, so a cleartext
// address that would leave this machine is rejected when the roster is built —
// at startup, with the reason — rather than on the first keystroke.
func requireLoopbackTarget(target string) error {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("addr tcp://%s: tcp is cleartext, so it may only reach a loopback address — use tls:// for another machine", target)
}

// dialerFor resolves one configured host's transport into a dialer.
//
// unix:// remains the workhorse — it is the local daemon, and, through an
// `ssh -L local.sock:remote.sock` forward, a genuinely remote one with no
// protocol work at all. tcp:// and tls:// are the native transports: the first
// for a loopback-only peer, the second for a cathost on another machine that
// nobody wants to keep an ssh session open for.
func dialerFor(h config.Host) (kind string, dial func() (net.Conn, error), err error) {
	scheme, target, err := h.Transport()
	if err != nil {
		return "", nil, err
	}
	switch scheme {
	case config.HostUnix:
		return scheme, unixDialer(target), nil
	case config.HostTCP:
		dial, err = tcpDialer(target)
		return scheme, dial, err
	case config.HostTLS:
		dial, err = tlsDialer(target, h.Fingerprint)
		return scheme, dial, err
	}
	return "", nil, fmt.Errorf("addr %q: unknown scheme %q", h.Addr, scheme)
}

// newDaemon builds the daemon for one configured host. The label is what error
// toasts and the roster show; for the synthesized local host of a single-host
// session it is never shown at all (see lostMessage), so a session that has no
// hosts: block reads exactly as it did before hosts existed.
func newDaemon(o *orch, h config.Host) (*daemon, error) {
	kind, dial, err := dialerFor(h)
	if err != nil {
		return nil, fmt.Errorf("host %s: %w", h.ID, err)
	}
	_, target, _ := h.Transport() // already parsed by dialerFor
	return &daemon{
		o:         o,
		id:        h.ID,
		label:     h.DisplayLabel(),
		kind:      kind,
		socket:    target,
		dial:      dial,
		spec:      h,
		quit:      make(chan struct{}),
		token:     h.Token,
		tokenFile: h.TokenFile,
	}, nil
}

func (d *daemon) connected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil
}

// send writes one command to the daemon. Disconnected sends are dropped —
// reconcile replays the model when the connection comes back. Called from the
// orchestrator loop (which owns the decision to send) and from hook-reply
// goroutines.
//
// send never touches the socket. It encodes m here, on the caller's goroutine —
// for the loop, the only goroutine that may read the model data m can share —
// and queues the frame for writePump. So it cannot block, whatever the peer is
// doing. The queue is FIFO and fed from one conn's outbox, so messages keep the
// order they were sent in.
//
// A message that cannot be encoded is logged and dropped; nothing reached the
// wire, so the connection is left alone. A backlog past the budget drops the
// connection, which the pump's failed read turns into the ordinary redial and
// reconcile.
func (d *daemon) send(m any) {
	d.mu.Lock()
	conn, box := d.conn, d.outbox
	d.mu.Unlock()
	if box == nil {
		return // disconnected: skip the encode as well as the write
	}
	frame, err := orchestration.EncodeMessage(m)
	if err != nil {
		dlog.Errorf("catway: daemon write: %v", err)
		return
	}
	if errors.Is(box.Push(frame), orchestration.ErrOutboxFull) {
		d.dropBackloggedConn(conn, box)
	}
}

// dropBackloggedConn gives up on a connection whose writer has fallen past the
// budget. The conn is closed directly, not left to writePump: the writer is
// almost certainly parked in a write, and only a close gets it out before the
// stall bound would. conn and box are the ones captured together, so a
// reconnect that has already replaced them is never touched.
func (d *daemon) dropBackloggedConn(conn net.Conn, box *orchestration.Outbox) {
	dlog.Warnf("catway: cathost %s is more than %d MiB behind on writes — closing the connection",
		d.name(), box.Budget()>>20)
	box.Close()
	_ = conn.Close()
}

// writePump is the only goroutine that writes to conn once the handshake is
// done. It takes queued frames in order and writes each through the stall
// bound. Started by setConn, one per connection.
//
// Whatever ends the pump ends the connection too (the deferred Close): a failed
// write may have left part of a frame on the wire, and an outbox that closed or
// drained means the connection is being abandoned anyway. Closing is also what
// fails the pump's read, which drives the redial.
func (d *daemon) writePump(conn net.Conn, box *orchestration.Outbox) {
	defer conn.Close()
	stall := d.writeStall
	if stall == 0 {
		stall = orchestration.DefaultWriteStallTimeout
	}
	w := orchestration.NewStallWriter(conn, stall)
	for {
		batch := box.Take()
		if batch == nil {
			return
		}
		for _, frame := range batch {
			if _, err := w.Write(frame); err != nil {
				// An outbox someone else closed means they also closed the conn
				// (setConn, stop, the watchdog, the budget): this error is the
				// echo of that, not news.
				if !box.IsClosed() {
					dlog.Warnf("catway: daemon write: %v", err)
				}
				box.Close()
				return
			}
			box.Sent(len(frame))
		}
	}
}

// setConn installs a connection (after a completed handshake) or clears it
// (after a session ended). A new connection gets a fresh outbox and its own
// writer goroutine; the previous outbox, if any, is closed, which drops what it
// still held — that connection is already dead — and ends its writer.
func (d *daemon) setConn(c net.Conn) {
	d.mu.Lock()
	old := d.outbox
	d.outbox = nil
	defer func() {
		// After mu is released: close takes the outbox's own lock, and keeping the
		// two locks unnested means no order between them ever has to be kept.
		if old != nil {
			old.Close()
		}
	}()
	d.conn = c
	if c != nil {
		d.outbox = orchestration.NewOutbox(d.writeBudget)
		go d.writePump(c, d.outbox)
	}
	if c == nil {
		d.peerVersion = 0
		// A latency reading belongs to the connection that produced it. Keeping
		// the last one across a drop would put a confident "2 ms" beside a host
		// that has been unreachable for an hour.
		d.features = nil
		d.latency = 0
		d.pingAt, d.pingSince = time.Time{}, time.Time{}
		d.stalled = false
	} else {
		d.lastErr = "" // a completed handshake retires whatever kept us out before
	}
	d.mu.Unlock()
}

// setLastErr records why this host is unreachable (dial refused, handshake
// rejected, connection dropped). Written by the dial loop, read by the roster.
func (d *daemon) setLastErr(err error) {
	d.mu.Lock()
	if err == nil {
		d.lastErr = ""
	} else {
		d.lastErr = err.Error()
	}
	d.mu.Unlock()
}

// status is the roster's view of this host: connected, and why not when it
// isn't. One lock for the pair so a caller can never report "disconnected" with
// the error of a link that has since come back.
func (d *daemon) status() (connected bool, lastErr string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil, d.lastErr
}

// stop ends this daemon for good: the dial loop exits at its next boundary and
// the live connection (if any) is closed so a blocked read returns immediately.
// Idempotent — a second call on an already-stopped daemon is a no-op, which
// matters because a roster diff may stop a host the operator is detaching at
// the same moment.
//
// It deliberately does NOT touch the panes, the pending requests or the
// waiters: the caller (detachHost) has already re-homed or failed all of them,
// and it knows things the daemon does not — chiefly whether this is a detach or
// a redial under a changed address.
func (d *daemon) stop() {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	d.stopped = true
	close(d.quit)
	conn, box := d.conn, d.outbox
	d.conn = nil
	d.outbox = nil
	d.peerVersion = 0
	d.features = nil
	d.latency = 0
	d.mu.Unlock()
	if box != nil {
		// Drained, not cut: a detach queues close_pane for this host's panes on
		// the line before calling stop, and dropping those would leave the
		// detached machine's shells running with nobody attached. The writer
		// flushes them and then closes the connection itself, which unblocks the
		// pump's read; run() then sees stopped. No wait here — this runs on the
		// loop — and the flush is bounded by the writer's stall timeout.
		box.CloseWhenDrained()
	} else if conn != nil {
		_ = conn.Close() // unblocks the pump's read; run() then sees stopped
	}
}

// takeStalled reports whether this connection was closed for going quiet, and
// clears the flag. Read once per session end by the dial loop.
func (d *daemon) takeStalled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	was := d.stalled
	d.stalled = false
	return was
}

// stopping reports whether stop has been called.
func (d *daemon) stopping() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stopped
}

// setPeerVersion records the version the connected cathost reported.
// setLabel renames a daemon in place. applyHostRoster keeps a daemon whose dial
// target is unchanged and refreshes what a re-read config moved, so a rename
// costs no reconnect — but it runs on the orch loop, and the dial loop this
// daemon is running names itself in every log line it writes. That is the race:
// two goroutines, one string, no lock. Both ends now go through mu.
func (d *daemon) setLabel(label string) {
	d.mu.Lock()
	d.label = label
	d.mu.Unlock()
}

// name is the daemon's human-facing label. Every read goes through it — including
// the ones already on the orch loop, where the direct field access happened to be
// safe. "Which goroutine am I on?" is not a question a caller should have to
// answer correctly to log a host's name.
func (d *daemon) name() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.label
}

func (d *daemon) setPeerVersion(v int) {
	d.mu.Lock()
	d.peerVersion = v
	d.mu.Unlock()
}

// setFeatures records what the connected cathost advertised it can answer.
func (d *daemon) setFeatures(list []string) {
	set := make(map[string]bool, len(list))
	for _, f := range list {
		set[f] = true
	}
	d.mu.Lock()
	d.features = set
	d.mu.Unlock()
}

// supports reports whether the connected cathost advertised a capability. False
// while disconnected, which is what every caller wants: a request cannot be
// sent down a link that is not there either.
func (d *daemon) supports(feature string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil && d.features[feature]
}

// setHookSocket records the hook-relay path this cathost advertised. An empty
// advertisement is ignored rather than stored: a daemon that failed to open its
// relay this time has not invalidated the path the panes already running there
// were given.
func (d *daemon) setHookSocket(path string) {
	if path == "" {
		return
	}
	d.mu.Lock()
	d.hookSocket = path
	d.mu.Unlock()
}

// hookRelaySocket is the path to inject into a pane created on this host, "" if
// this host has no relay.
func (d *daemon) hookRelaySocket() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hookSocket
}

// setControlSocket records the control-relay path this cathost advertised,
// ignoring an empty advertisement for the reason setHookSocket does.
func (d *daemon) setControlSocket(path string) {
	if path == "" {
		return
	}
	d.mu.Lock()
	d.ctlSocket = path
	d.mu.Unlock()
}

// controlSocket is the advertised control-relay path, "" if this host has none.
func (d *daemon) controlSocket() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ctlSocket
}

// latencyMs is the roster's round-trip figure in milliseconds, 0 for "unknown"
// — never measured, not connected, or a daemon too old to answer a ping.
//
// Rounded to two decimals rather than to whole milliseconds because the local
// host is the common case and a unix socket round trip is a fraction of one:
// whole milliseconds would report every healthy local session as "0 ms", which
// reads as broken instead of as instant.
func (d *daemon) latencyMs() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil || d.latency <= 0 {
		return 0
	}
	return math.Round(float64(d.latency.Microseconds())/10) / 100
}

const (
	// hostPingInterval paces the latency probe. The number it draws is a
	// sidebar readout, not a monitoring feed, so this is about keeping it
	// roughly current; the traffic is two ~30-byte frames per host per tick,
	// which is why it does not follow the reader the way the usage poll does.
	hostPingInterval = 20 * time.Second
	// hostPingTimeout is how long an unanswered ping is tolerated before the
	// connection is treated as dead and closed (the dial loop then reconnects).
	//
	// This is the half of the probe that earns its keep. A TCP connection to a
	// machine that slept, lost its route, or was firewalled off stays writable
	// and readable-with-nothing-on-it indefinitely: catway goes on reporting the
	// host as connected, queues keystrokes into it, and waits forever for reads
	// that will never be answered. A ping is the only traffic that is guaranteed
	// to produce a reply, so it is the only thing that can notice.
	//
	// Three intervals: long enough that a daemon busy with a burst of output is
	// not disconnected for being slow, short enough that a dead link is found
	// before a user has typed a paragraph into it. Measured from the start of
	// the unanswered run (daemon.pingSince), not from the last probe sent —
	// see there for why that distinction is the whole check.
	hostPingTimeout = 3 * hostPingInterval
)

// pingProbe measures this connection's round trip until it ends. Runs on its
// own goroutine per session (started by session, ended by its conn closing),
// and reaches the loop only to refresh the roster.
//
// It answers two questions with one message. The first is the roster's latency
// figure. The second is whether the link is alive at all — see hostPingTimeout.
func (d *daemon) pingProbe(conn net.Conn) {
	t := time.NewTicker(hostPingInterval)
	defer t.Stop()
	// The first sample is taken immediately: a host that shows no latency until
	// twenty seconds after it connected looks like a host that cannot be
	// measured, and the roster is pushed on connect precisely then.
	for {
		if !d.sendPing(conn) {
			return
		}
		select {
		case <-t.C:
		case <-d.quit:
			return
		}
	}
}

// sendPing writes one probe, first failing the connection if the previous one
// was never answered. Reports false when the probe loop should end — the
// connection has moved on, or this one has just been declared dead.
func (d *daemon) sendPing(conn net.Conn) bool {
	d.mu.Lock()
	if d.conn != conn { // reconnected (or stopped) underneath us: not our session
		d.mu.Unlock()
		return false
	}
	if !d.pingSince.IsZero() && time.Since(d.pingSince) > hostPingTimeout {
		d.stalled = true // so the roster names the silence, not our own Close
		d.mu.Unlock()
		dlog.Warnf("catway: cathost %s answered no ping in %s — closing the connection", d.name(), hostPingTimeout)
		// Close rather than mark: the pump is blocked on a read of this socket,
		// and closing is what unblocks it into the ordinary disconnect path —
		// the pending flush, the toast and the redial all happen exactly as they
		// do for a link that dropped, because as far as anything upstream is
		// concerned that is what happened.
		_ = conn.Close()
		return false
	}
	d.pingID++
	id := d.pingID
	d.pingAt = time.Now()
	if d.pingSince.IsZero() {
		d.pingSince = d.pingAt // the silence starts with the first unanswered probe
	}
	box := d.outbox
	d.mu.Unlock()

	// Queued like every other message, never written here, so a writer stuck on
	// a peer that stopped reading cannot park the probe loop: the probe goes into
	// the queue, goes unanswered, and the check above closes the connection once
	// the silence passes the tolerance — which is also what frees that writer.
	// The latency measured therefore includes the queue, which is the delay a
	// keystroke to this host actually sees.
	if box == nil {
		return false
	}
	frame, err := orchestration.EncodeMessage(orchestration.NewPing(id))
	if err != nil {
		return false
	}
	switch err := box.Push(frame); {
	case err == nil:
		return true
	case errors.Is(err, orchestration.ErrOutboxFull):
		d.dropBackloggedConn(conn, box)
	}
	return false // closed or dropped: this session's probe loop is over
}

// notePong records the round trip for a pong, ignoring one that does not match
// the outstanding probe (a late answer to a ping already given up on). Returns
// true when the roster's displayed figure should be re-pushed.
func (d *daemon) notePong(id uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id != d.pingID || d.pingAt.IsZero() {
		return false
	}
	prev := d.latency
	d.latency = time.Since(d.pingAt)
	// Any answer to the CURRENT probe ends the run, however many older ones
	// went unanswered: the question the timeout asks is whether this link is
	// still carrying traffic, not whether it dropped something earlier.
	d.pingAt, d.pingSince = time.Time{}, time.Time{}
	return latencyWorthPushing(prev, d.latency)
}

// latencyWorthPushing decides whether a new sample changes the roster enough to
// re-broadcast it. Every host pushes the whole roster to every browser, so
// pushing on every tick would redraw the sidebar three times a minute per host
// to move a number by a tenth of a millisecond.
//
// The first reading always counts. After that a change has to be both
// noticeable in absolute terms and a real proportion of what was there, which
// is what keeps a jittery 40 ms link from pushing on every sample while still
// reporting the moment it becomes a 400 ms one.
func latencyWorthPushing(prev, next time.Duration) bool {
	if prev <= 0 {
		return next > 0
	}
	delta := next - prev
	if delta < 0 {
		delta = -delta
	}
	return delta > 2*time.Millisecond && delta*5 > prev
}

// resolvesBranch reports whether this host resolves its own panes' git branches
// and reports them as pane_branch events. Only a connected v3+ daemon does; for
// anything else catway falls back to reading HEAD itself, which is correct
// precisely because anything else is the local machine's daemon.
func (d *daemon) resolvesBranch() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil && d.peerVersion >= 3
}

// authToken is the bearer token to present in the hello: the literal from the
// config, or the current contents of token_file. Read per handshake so a
// rotated file is picked up by the reconnect the rotation itself causes; a
// host with neither returns "", which is what every unix-socket daemon expects.
func (d *daemon) authToken() (string, error) {
	if d.tokenFile == "" {
		return d.token, nil
	}
	b, err := os.ReadFile(d.tokenFile)
	if err != nil {
		return "", fmt.Errorf("read token_file: %w", err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("token_file %s is empty", d.tokenFile)
	}
	return tok, nil
}

// dialOutageWarnAfter is how long a host may stay unreachable before run logs a
// warning about it. Long enough to ride out a daemon that is still starting or
// restarting (a few refused dials), short enough to be the first line in the
// kept log when a host has really gone.
const dialOutageWarnAfter = 10 * time.Second

// run dials this host forever, with backoff.
func (d *daemon) run() {
	backoff := time.Second
	// outageStart is when the current run of failed dials began (zero while
	// connected). Each retry is routine output — one refused dial is normal while
	// a daemon is still coming up — but a host that stays unreachable is worth a
	// warning, once per outage rather than once per retry, so a long outage
	// cannot flood the kept log a line every five seconds.
	var outageStart time.Time
	outageWarned := false
	for {
		if d.stopping() {
			return
		}
		conn, err := d.dial()
		if err != nil {
			log.Printf("catway: cathost dial (%s): %v (retrying in %s)", d.name(), err, backoff)
			if outageStart.IsZero() {
				outageStart = time.Now()
			} else if !outageWarned && time.Since(outageStart) >= dialOutageWarnAfter {
				dlog.Warnf("catway: cathost %s unreachable for %s: %v (still retrying)",
					d.name(), time.Since(outageStart).Round(time.Second), err)
				outageWarned = true
			}
			d.setLastErr(err)
			// The roster carries connectivity, so a host that never came up must
			// still refresh it: the failure is the only news there is about a
			// machine nobody has heard from.
			d.o.post(func() { d.o.broadcastHosts() })
			// The backoff is the loop's longest wait, so it is where a detach
			// would otherwise be felt: a host that is down and being detached
			// must not keep a goroutine (and a roster row) alive for another
			// five seconds after the operator dropped it.
			select {
			case <-time.After(backoff):
			case <-d.quit:
				return
			}
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		backoff = time.Second
		outageStart, outageWarned = time.Time{}, false
		err = d.session(conn)
		if err != nil {
			dlog.Warnf("catway: cathost session (%s): %v", d.name(), err)
		}
		_ = conn.Close()
		if d.stopping() {
			// A detached host is not a lost one. Everything below announces an
			// outage and fails the work that was in flight; the detach has
			// already re-homed the panes and said so, and repeating it here
			// would toast the user about a machine they just removed.
			return
		}
		if d.takeStalled() {
			// The read error here is the consequence of our own Close, so it
			// would put "use of closed network connection" on the roster row of
			// a machine that simply stopped answering.
			err = fmt.Errorf("stopped answering — no reply in %s", hostPingTimeout)
		}
		d.setLastErr(err) // nil (a clean end) clears it; a real error explains the gap
		d.setConn(nil)
		// Only this host's in-flight work is failed: a request or waiter on
		// another host is still perfectly answerable, and failing it here would
		// turn one machine's reboot into a session-wide outage.
		lost := err
		d.o.post(func() {
			d.o.emitHostDisconnected(d.id, d.spec, lost)
			d.o.flushPendingFor(d.id, "cathost connection lost")
			d.o.flushWaitersFor(d.id, "cathost connection lost")
			// Its meters described a machine that has stopped answering; that is
			// exactly the reading not to leave on screen as if it were current.
			d.o.dropHostStats(d.id)
			d.o.dropOpenCommands(d.id)
			// And every relayed control caller on that machine is waiting for an
			// answer that can no longer reach it.
			d.o.dropHostRelays(d.id)
			d.o.broadcast(browserproto.NewError(0, d.lostMessage()))
			d.o.broadcastHosts()
		})
	}
}

// lostMessage is the disconnect toast. With one host it is the historical
// wording verbatim (nothing to disambiguate); with several, the host's label
// leads, because "which machine went away" is then the whole content.
func (d *daemon) lostMessage() string {
	if len(d.o.hosts) <= 1 {
		return "cathost connection lost — reconnecting"
	}
	return d.name() + ": cathost connection lost — reconnecting"
}

// handshakeTimeout bounds the hello/welcome exchange.
//
// It exists because a dial can succeed against a daemon that will never answer.
// A unix or TCP connect is completed by the kernel, so a cathost that is
// stopped, wedged, or on a machine that has gone to sleep accepts the
// connection and says nothing — and without a deadline the read below blocks
// forever, leaving that host permanently "not connected" with no error and the
// dial loop parked on a socket it will never hear from. (Observed against a
// SIGSTOPped cathost.) The ping probe cannot help here: it does not start until
// the handshake completes.
//
// Generous next to dialTimeout, because the daemon has real work to do before
// it answers — it enumerates its live panes — and a slow answer is still an
// answer. The retry loop is what keeps trying.
//
// A var rather than a const only so a test can shrink it; nothing else writes it.
var handshakeTimeout = 10 * time.Second

// session runs one daemon connection: handshake, reconcile, event pump.
func (d *daemon) session(conn net.Conn) error {
	tok, err := d.authToken()
	if err != nil {
		return err
	}
	// Bounded for the handshake only, then cleared: once the session is up the
	// pump blocks on a read that is *supposed* to be idle for minutes at a
	// time, and the ping probe is what judges silence from there on.
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	// catway keeps each pane's grid (paneRuntime.grid), so it can take diff
	// frames carrying only their changed cells. A daemon too old to know the
	// feature ignores the field and keeps sending dense diffs, which the grid
	// applies just the same.
	hello := orchestration.NewHelloWithToken(tok)
	//
	// It can also scroll that grid (Grid.Apply), so it asks for shifted diffs
	// too: scrolling output then costs the new lines, not the whole grid.
	hello.Features = []string{orchestration.ClientFeatureSparseFrames, orchestration.ClientFeatureShiftFrames}
	if err := orchestration.WriteMessage(conn, hello); err != nil {
		return err
	}
	mt, payload, err := orchestration.ReadMessage(conn)
	if err != nil {
		return err
	}
	if mt != orchestration.MsgWelcome {
		return fmt.Errorf("expected welcome, got %q", mt)
	}
	var w orchestration.Welcome
	if err := json.Unmarshal(payload, &w); err != nil {
		return err
	}
	if w.Error != "" {
		return errors.New("daemon rejected hello: " + w.Error)
	}
	// A range, not equality: a cathost on another machine is upgraded on its own
	// schedule, and refusing a peer one version behind would mean an ssh session
	// per box on every release. Everything newer than MinProtocolVersion is
	// additive, so an older daemon simply doesn't do the newer things.
	if orchestration.NegotiateVersion(w.ProtocolVersion) == 0 {
		return fmt.Errorf("daemon speaks protocol %d, this build speaks %d-%d",
			w.ProtocolVersion, orchestration.MinProtocolVersion, orchestration.ProtocolVersion)
	}

	_ = conn.SetDeadline(time.Time{}) // the handshake is done; the pump may idle
	d.setConn(conn)
	d.setPeerVersion(w.ProtocolVersion)
	d.setFeatures(w.Features)
	d.setHookSocket(w.HookSocket)
	d.setControlSocket(w.ControlSocket)
	d.o.post(func() {
		d.o.broadcastHosts() // the roster's dot goes green
		// The workspaces this machine owns were skipped by every sweep it was
		// down for — nothing here could answer for a directory on its
		// filesystem — so their dots have been uncoloured. Asking now, rather
		// than waiting out the poll, is the difference between a host coming
		// back and its rows lighting up, and a host coming back and its rows
		// staying blank for up to two minutes for no visible reason.
		//
		// Free when there is nothing to do: a sweep already in flight is left
		// alone, and a session with no workspace on this host plans nothing.
		d.o.startWorkspaceGitSweep()
		// The event fires HERE, on the completed handshake, rather than in
		// HostAttach: that command answers before a packet has been sent, and
		// what a subscriber (or a runbook trigger) needs to know is when the
		// machine became usable. It therefore also fires on every reconnect,
		// which is the same fact arriving again.
		d.o.emitHostConnected(d.id, d.spec)
	})
	d.reconcile(w.Panes)
	// The probe is per-session and dies with the connection: it holds the conn
	// it was started for and stops the moment d.conn is something else, so a
	// reconnect never ends up with two.
	if d.supports(orchestration.FeaturePing) {
		go d.pingProbe(conn)
	}
	// A new connection knows nothing about the subscription the last one had, so
	// it is re-sent rather than assumed. Sent unconditionally — including a 0,
	// which is how a host that reconnects while no browser is open is told to
	// stay quiet.
	d.sendStatsRequest()
	d.sendCommandMarksRequest()
	d.sendFramePanes()

	for {
		mt, payload, err := orchestration.ReadMessage(conn)
		if err != nil {
			return err
		}
		d.dispatch(mt, payload)
	}
}

// reconcile syncs this host's surviving pane set to the model: mark survivors
// created, drop the created flag on the rest so syncDaemon respawns them, close
// this host's panes that are outside the model, then re-apply the model and
// resync the visible panes for any attached browser. Runs on the orchestrator
// loop.
//
// Every judgement here is host-scoped. alivePanes is what *this* cathost holds,
// so panes belonging to another host must not be measured against it: they are
// neither survivors to adopt (their own host's reconcile does that) nor
// strays to close. Pane ids are catway-allocated and globally unique, so the
// two hosts' id sets never collide — the only thing needed is the filter.
func (d *daemon) reconcile(alivePanes []uint32) {
	d.o.post(func() {
		o := d.o
		alive := make(map[uint32]bool, len(alivePanes))
		for _, id := range alivePanes {
			alive[id] = true
		}
		model := make(map[uint32]bool)
		for _, id := range o.session.AllPaneIDs() {
			pid := uint32(id)
			if o.paneHostID(pid) != d.id {
				continue // another host's pane; not ours to adopt or close
			}
			model[pid] = true
			rt := o.panes[pid]
			if rt == nil {
				continue // syncDaemon (in applyModel) creates missing runtimes
			}
			rt.created = alive[pid]
			// Whatever this runtime's grid holds was built from the previous
			// connection, which may have dropped frames on its way down; the
			// daemon diffs against what it last TOOK, not what arrived. The
			// welcome's replay sends every survivor a full frame, and until
			// that lands a sparse diff must not be applied to a stale base.
			rt.grid.Invalidate()
			// Nor is it known what cell size a survivor was last told: this catway
			// may not be the one that told it, or a resize may have been lost.
			rt.cellW, rt.cellH = 0, 0
			if alive[pid] {
				// An adopted survivor keeps its live PTY, real scrollback, and
				// real cwd — the restored seeds would be stale duplicates, and
				// resuming would double-launch an agent that never died. Its
				// saved session ref goes live on the runtime instead: the agent
				// is (presumably) still running that conversation, and the
				// normal lifecycle rules (detection conflict, release, exit)
				// now own clearing it.
				delete(o.seeds, pid)
				delete(o.restoredCwds, pid)
				delete(o.resumePlans, pid)
				// The child is whatever the previous catway spawned, so its
				// runtime flags come from the durable record, not from a spawn
				// that never happens here. Without this an adopted editor or
				// build reads as an idle shell (PaneActivity), and cleaning
				// idle panes closes it. job needs no restoring: the daemon
				// replays pane_job with the rest of the pane's state.
				rt.execCmd = o.session.PaneExec(layout.PaneID(pid))
				if s, ok := o.restoredAgents[pid]; ok && rt.agentSession == nil {
					rt.agentSession = &agentSessionRef{source: s.Source, agent: s.Agent, kind: s.Kind, value: s.Value}
					delete(o.restoredAgents, pid)
				}
			}
		}
		for _, id := range alivePanes {
			if !model[id] {
				d.send(orchestration.NewClosePane(id))
			}
		}
		o.applyModel()
		for _, id := range o.session.VisiblePaneIDs() {
			o.resyncPane(uint32(id))
		}
	})
}

// dispatch translates one daemon β event into browser messages and model
// updates, posted onto the orchestrator loop. Chrome is cached on the pane
// runtime regardless of visibility (§8), but only forwarded to browsers when
// the pane is in the current viewport; the agents rollup is always global.
func (d *daemon) dispatch(mt orchestration.MessageType, payload []byte) {
	o := d.o
	switch mt {
	case orchestration.MsgPong:
		// Timed off the pump goroutine, where the frames are read, so the figure
		// includes whatever queue the events are actually coming through. The
		// loop is reached only when the number moved enough to redraw.
		var ev orchestration.Pong
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		if d.notePong(ev.ID) {
			o.post(func() { o.broadcastHosts() })
		}
	case orchestration.MsgControlOpen:
		var ev orchestration.ControlOpen
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.openControlRelay(d, ev.ID) })
	case orchestration.MsgControlData:
		var ev orchestration.ControlData
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.feedControlRelay(d, ev.ID, ev.Payload) })
	case orchestration.MsgControlClose:
		var ev orchestration.ControlClose
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.closeControlRelay(d, ev.ID) })
	case orchestration.MsgHookReport:
		var ev orchestration.HookReport
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Answered on its own goroutine, not here: answerHook waits for the
		// orchestrator loop, and the pump is the goroutine every pane's output
		// arrives through. Blocking it to arbitrate one agent's state would
		// stall every terminal on this host.
		go func() {
			// Scoped to this host: a relayed report may only move the state of a
			// pane running on the machine that relayed it.
			d.send(orchestration.NewHookReply(ev.ID, o.answerHookFrom(d.id, ev.Payload)))
		}()
	case orchestration.MsgDirListing:
		var ev orchestration.DirListing
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Resolved through the same per-pane FIFO as read and capture: the
		// listing carries no request id because it does not need one — a pane's
		// picker asks one question at a time and this daemon answers in order.
		o.post(func() { o.resolvePending(paneKey(ev.PaneID, reqListDir), ev.Listing) })
	case orchestration.MsgWorktreeResult:
		var ev orchestration.WorktreeResult
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Matched on (host, id) rather than by order: this daemon runs its git
		// off its dispatch goroutine, so a listing asked for second can answer
		// first, and the id is what keeps the two answers apart.
		o.post(func() { o.resolvePending(hostKey(d.id, ev.ID), ev.Result) })
	case orchestration.MsgGitSyncResult:
		var ev orchestration.GitSyncResult
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Matched on (host, id) like a worktree result, and for the same reason
		// squared: this daemon answers sync checks off its dispatch goroutine
		// AND each answer waits on a network round trip of its own, so the order
		// they come back in says nothing at all about the order they were asked.
		o.post(func() { o.resolvePending(gitSyncKey(d.id, ev.ID), ev.Status) })
	case orchestration.MsgImageData:
		var ev orchestration.ImageData
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.noteImageData(d.id, ev) })
	case orchestration.MsgFileResult:
		var ev orchestration.FileResult
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Matched on (host, id) like a worktree result, and for a stronger
		// reason: this daemon answers file requests off its dispatch goroutine
		// and a transfer has several outstanding at once, so order says nothing
		// about which chunk came back.
		o.post(func() { o.resolvePending(fileKey(d.id, ev.ID), ev.Result) })
	case orchestration.MsgCommandStart:
		var ev orchestration.CommandStart
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.noteCommandStart(d.id, ev) })
	case orchestration.MsgCommandEnd:
		var ev orchestration.CommandEnd
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.noteCommandEnd(d.id, ev) })
	case orchestration.MsgBlockResult:
		var ev orchestration.BlockResult
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.resolvePending(blockKey(d.id, ev.ID), ev) })
	case orchestration.MsgHostStats:
		var ev orchestration.HostStats
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.noteHostStats(d.id, ev.Rows) })
	case orchestration.MsgPaneFrame:
		var ev orchestration.PaneFrame
		if err := json.Unmarshal(payload, &ev); err != nil || ev.Frame == nil {
			return
		}
		o.post(func() {
			rt := o.panes[ev.PaneID]
			if rt == nil {
				return
			}
			rt.histDirty = true // output since the last history capture (WS3)
			if !o.visible[ev.PaneID] {
				// Unapplied, so the grid no longer matches what the daemon will
				// diff against next. The pane re-entering a viewport asks for a
				// full frame (resyncViews), which makes it whole again.
				rt.grid.Invalidate()
				return
			}
			// Resolved once, against the pane's grid, and shared by every
			// connection below. A sparse diff that cannot be resolved (the grid
			// missed a frame) is dropped: the full frame that fixes it is
			// already on its way, and a delta off the wrong base would paint a
			// screen that nothing corrects.
			view, ok := rt.grid.Apply(ev.Frame)
			if !ok {
				return
			}
			rt.drawnAt = time.Now()
			// One translation per connection that is SHOWING the pane. A window
			// on another workspace neither gets the frame nor advances its
			// translator, so when it does switch to this pane it is handed a
			// full frame (resyncViews) rather than a delta off a stale base.
			//
			// Encoded through one ViewEncoder: connections whose translators
			// are in the same state share one encoding instead of each paying
			// for its own.
			enc := browserproto.NewViewEncoder(&view)
			for c := range o.conns {
				if !c.view.visible[ev.PaneID] {
					continue
				}
				// A connection that is too far behind is not handed this
				// screen: by the time it got there it would be stale. It
				// gets the current one when it drains (backpressure.go).
				if c.frameCongested() {
					c.skipFrame(ev.PaneID)
					continue
				}
				// This frame reaches it, and a pane held back earlier had
				// its translator reset, so it goes out whole: the catch-up
				// has nothing left to do for it.
				delete(c.stale, ev.PaneID)
				if b, err := enc.Encode(c.translator(ev.PaneID)); err == nil {
					o.enqueue(c, b)
				}
			}
			o.checkDiffPanel(rt) // the screen it reads is the one just applied
		})

	case orchestration.MsgPaneActivity:
		// The frame gate's stand-in for the frames of a pane nobody is
		// showing: all an off-screen frame was ever used for was marking the
		// pane's history as worth re-capturing.
		var ev orchestration.PaneActivity
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			if rt := o.panes[ev.PaneID]; rt != nil {
				rt.histDirty = true
			}
		})

	case orchestration.MsgPaneOutput:
		var ev orchestration.PaneOutput
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Raw output stream for pane.wait_for_output: matched against the pane's
		// waiters (loop goroutine). Only streamed while a waiter is active.
		o.post(func() { o.onPaneOutput(ev.PaneID, ev.Data) })

	case orchestration.MsgPaneModes:
		var ev orchestration.PaneModes
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.applyPaneModes(ev) })

	case orchestration.MsgPaneTitle:
		var ev orchestration.PaneTitle
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			rt := o.panes[ev.PaneID]
			if rt == nil {
				return
			}
			rt.title = ev.Title
			o.sendVisible(ev.PaneID, browserproto.NewPaneTitle(ev.PaneID, o.effectiveTitle(ev.PaneID)))
			o.broadcastTitle()
			o.refreshTabNames() // an auto-named tab may be riding this title
			o.emitEvent(app.EventPaneTitle, ev.PaneID, app.PaneTitleEvent{Pane: ev.PaneID, Title: ev.Title})
		})

	case orchestration.MsgPaneCwd:
		var ev orchestration.PaneCwd
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			rt := o.panes[ev.PaneID]
			if rt == nil {
				return
			}
			rt.cwd = ev.Cwd
			o.sendVisible(ev.PaneID, browserproto.NewPaneCwd(ev.PaneID, ev.Cwd))
			// The cwd is what the branch is resolved against, so a move is the
			// one moment the header's branch is knowably wrong. The sweep would
			// catch it within seconds; this makes the pair land together.
			o.refreshPaneBranch(rt)
			o.refreshTabNames() // cwd basenames feed the agent/shell auto-name rungs
			o.emitEvent(app.EventPaneCwd, ev.PaneID, app.PaneCwdEvent{Pane: ev.PaneID, Cwd: ev.Cwd})
			o.saveSoon() // pane cwds ride the session file (restore re-spawns there)
		})

	case orchestration.MsgPaneBranch:
		var ev orchestration.PaneBranch
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// The host resolved this against its own filesystem, which for a remote
		// pane is the only machine where the answer exists at all.
		o.post(func() { o.applyPaneBranch(ev.PaneID, ev.Branch) })

	case orchestration.MsgPaneAgent:
		var ev orchestration.PaneAgent
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() { o.onPaneAgent(ev) })

	case orchestration.MsgPaneJob:
		var ev orchestration.PaneJob
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// Runtime state: busy feeds PaneActivity (clean.go), and the job's
		// executable is how a plugin typed at a prompt is recognised
		// (handplugin.go) — the one part of it that is drawn.
		o.post(func() { o.applyPaneJob(ev) })

	case orchestration.MsgPaneAgentSession:
		var ev orchestration.PaneAgentSession
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// The host resolved this against its own process table and the agent's
		// own registry, both of which only exist on the machine the agent runs
		// on (agentmodel.go).
		o.post(func() { o.applyPaneAgentSession(ev) })

	case orchestration.MsgPaneClipboard:
		var ev orchestration.PaneClipboard
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// An empty write is a pane asking to CLEAR the clipboard (`ESC ] 52;c;`
		// with no payload). It stops here instead of being relayed. The clipboard
		// belongs to the user, not the pane, and a clear relayed to the mac app
		// runs pbcopy with no input, which leaves the pasteboard with nothing on
		// it and nothing on screen to explain why. The next ⌘V just says
		// "clipboard has no text". A copy that goes nowhere costs the program
		// nothing, while a clear destroys whatever the user last copied
		// anywhere on the machine, so cats takes the safer side here and gives
		// up the parity some terminals keep by honouring the clear.
		//
		// The filter lives here and not in the Host's OSC 52 parser for two
		// reasons. cathost is persistent across catway upgrades, so a parser
		// change would not take effect until that daemon happened to be
		// restarted, while this handler is in the binary the user just
		// installed. And the parser stays a faithful decoder of what the child
		// emitted, which is the job the seam gives it (PaneClipboard's doc).
		//
		// WARN rather than an informational line: it is a refused request, and
		// catapp keeps only WARN and above in its daemon log. That log is
		// where a "my clipboard vanished" report gets checked for a pane that
		// tried to clear it.
		if len(ev.Data) == 0 {
			dlog.Warnf("catway: ignored an OSC 52 clipboard clear from pane %d on %s", ev.PaneID, d.name())
			return
		}
		o.post(func() { o.broadcast(browserproto.NewClipboard(ev.Data)) })

	case orchestration.MsgPaneExited:
		var ev orchestration.PaneExited
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			rt := o.panes[ev.PaneID]
			if rt == nil {
				return
			}
			code := ev.ExitCode
			first := rt.exited == nil
			if first {
				// First exit wins the timestamp. A duplicate pane_exited (a
				// reconnect replaying it, say) must not push the reaper's
				// four-hour clock back to zero.
				rt.exitedAt = time.Now()
			}
			rt.exited = &code
			// The tidy-exit countdown (reap.go). Armed only on the first exit —
			// it hangs off the same `rt.exited == nil` question the stamp above
			// does, so a replayed pane_exited cannot restart a countdown the
			// user has already cancelled with pane.keep. `left` is 0 whenever no
			// countdown is running, which is what the plain message means.
			left := time.Duration(0)
			if first {
				left = o.armAutoclose(rt, code)
			}
			o.sendVisible(ev.PaneID, o.paneExitedMsg(ev.PaneID, ev.ExitCode, left))
			o.emitEvent(app.EventPaneExited, ev.PaneID, app.PaneExitedEvent{Pane: ev.PaneID, ExitCode: ev.ExitCode})
			o.resolveWaitersOnExit(ev.PaneID) // no more output will come
			o.clearHookOnExit(rt)             // a late hook packet must not resurrect a dead agent
			o.gridsDirty = true               // an agent grid holds a dead agent's tile only briefly
			if o.dropStaleFills() {           // the exit is reported in a header, so it has to have one
				o.applyModel()
			}
		})

	case orchestration.MsgPaneSelection:
		var ev orchestration.PaneSelection
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			o.resolvePending(paneKey(ev.PaneID, reqSelection), browserproto.ReadResult{Text: ev.Text})
		})

	case orchestration.MsgPaneText:
		var ev orchestration.PaneText
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		o.post(func() {
			o.resolvePending(paneKey(ev.PaneID, reqText), browserproto.CaptureResult{Text: ev.Text})
		})

	case orchestration.MsgError:
		var ev orchestration.Error
		if err := json.Unmarshal(payload, &ev); err != nil {
			return
		}
		// "no such pane" is informational and never toasted. The sends that
		// can target an exited pane are gated on rt.exited, so what is left is
		// the window between the daemon's read pump dropping the pane at PTY
		// EOF and its pane_exited reaching the loop: a keystroke, resize or
		// scroll sent in that window addresses a PTY that is already gone, and
		// there is nothing to do about it. As a WARN it showed up in daemons.log
		// in bursts (three in 8 days, all for one pane), and every one also
		// toasted a bare "error: no such pane" in the window. A read/capture
		// caught in the same window still fails, by its own timeout.
		if ev.Message == orchestration.ErrNoSuchPane {
			log.Printf("catway: daemon error (pane %d): %s", ev.PaneID, ev.Message)
			return
		}
		dlog.Warnf("catway: daemon error (pane %d): %s", ev.PaneID, ev.Message)
		o.post(func() { o.broadcast(browserproto.NewError(ev.PaneID, ev.Message)) })
	}
}

// applyPaneModes folds a β pane_modes event into the pane's runtime: the
// encoder's mode state, the browser mirror, and the focus-reporting seed.
// Loop-goroutine only.
func (o *orch) applyPaneModes(ev orchestration.PaneModes) {
	rt := o.panes[ev.PaneID]
	if rt == nil {
		return
	}
	wasReporting := rt.modes.FocusReporting
	rt.modes = inputModesFrom(ev)
	rt.enc.SetModes(rt.modes)
	// A program that just enabled focus reporting (DEC 1004) has heard nothing
	// yet and assumes it is focused — for a TUI launched while the window sat
	// in the background, that assumption is exactly the blinking caret the
	// mode exists to stop. Answer the enable with the current state (the way
	// tmux seeds it) so the program starts converged instead of waiting for
	// the next transition.
	if !wasReporting && rt.modes.FocusReporting && rt.exited == nil {
		rt.appFocused = o.paneSeen(ev.PaneID)
		if b := rt.enc.Focus(rt.appFocused); len(b) > 0 {
			o.hostOf(rt).send(orchestration.NewInput(rt.id, b))
		}
	}
	o.sendVisible(ev.PaneID, browserproto.ModesFrom(ev))
}

// inputModesFrom rehydrates the β pane_modes mirror into the emulator-side
// struct the input encoder consumes.
func inputModesFrom(m orchestration.PaneModes) terminal.InputModes {
	return terminal.InputModes{
		AlternateScreen:      m.AlternateScreen,
		ApplicationCursor:    m.ApplicationCursor,
		BracketedPaste:       m.BracketedPaste,
		FocusReporting:       m.FocusReporting,
		MouseMode:            terminal.MouseMode(m.MouseMode),
		MouseEncoding:        terminal.MouseEncoding(m.MouseEncoding),
		MouseAlternateScroll: m.MouseAlternateScroll,
		SynchronizedOutput:   m.SynchronizedOutput,
		KittyKeyboardFlags:   m.KittyKeyboardFlags,
		ModifyOtherKeys:      m.ModifyOtherKeys,
	}
}
