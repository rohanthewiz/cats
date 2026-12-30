//go:build ghostty

package orchestration

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creack/pty"

	"github.com/rohanthewiz/cats/internal/detect"
	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/filexfer"
	"github.com/rohanthewiz/cats/internal/gitbranch"
	"github.com/rohanthewiz/cats/internal/gitsync"
	"github.com/rohanthewiz/cats/internal/pathpick"
	"github.com/rohanthewiz/cats/internal/shellenv"
	"github.com/rohanthewiz/cats/internal/terminal"
	"github.com/rohanthewiz/cats/internal/worktree"
)

// DefaultFlushInterval coalesces dirty panes into frames at ~60 Hz, mirroring
// the Phase A requestAnimationFrame coalescing.
const DefaultFlushInterval = 16 * time.Millisecond

// Branch resolution pacing (pane_branch). The daemon resolves branches because
// the pane's cwd is a path on *this* filesystem — see gitbranch.
const (
	// branchSweepInterval paces the background refresh, which is what catches a
	// `git checkout` in a pane whose directory never changes: there is no OSC
	// event for a branch change, so nothing else would notice it.
	branchSweepInterval = 10 * time.Second
	// branchRefreshInterval floors the gap between two reads for the *same*
	// directory, so a burst of sweeps costs one read. A pane that has moved is
	// exempt: a cd is precisely when the label is knowably wrong, and the user
	// expects the pair to land together.
	branchRefreshInterval = 3 * time.Second
)

// pane is one terminal: a PTY + go-libghostty emulator + child process.
type pane struct {
	id   uint32
	emu  terminal.Emulator
	ptmx *os.File
	cmd  *exec.Cmd

	dirty atomic.Bool

	// detectSeq counts non-empty PTY reads; detectPump uses it to skip a redundant
	// screen scan when an idle agent has produced no new output (Stage C content-skip).
	detectSeq atomic.Uint64

	// emuMu serializes all emulator access (the emulator is not concurrency
	// safe) and guards closed.
	emuMu  sync.Mutex
	closed bool

	// frameMu guards frames and orders the frames this pane emits. It is held
	// from the snapshot to the emit, so the frame built from a snapshot leaves
	// before the next snapshot is taken — by the flusher or by a resync. Without
	// that, a resync's full frame could overtake a diff the flusher had taken
	// against the OLD base, and the client would apply the diff on top of the
	// new one. Taken before emuMu, never inside it, and held only across the
	// snapshot and the (non-blocking) emit, so readPump's feed waits on emuMu
	// for the snapshot alone, not for the diff.
	frameMu sync.Mutex
	frames  FrameBuilder // the last frame sent, resolved, for diffing

	// sync is whether a frame is being held because the program is still
	// drawing it (synchold.go): set by the flusher, ended by whichever of the
	// flusher and readPump sees the frame complete. syncSince is when the hold
	// began, and the flusher's alone.
	sync      atomic.Int32
	syncSince time.Time

	// OSC passthrough scanners, owned exclusively by this pane's readPump goroutine
	// (libghostty-vt does not surface OSC 7 cwd, so we scan the raw byte stream).
	osc    oscScanner
	osc133 osc133Scanner // OSC 133/633 shell-integration marks, for the command ledger
	cmds   cmdTracker    // pairs those marks into commands; readPump-owned like the scanners
	// blockFields is this pane's ring of command blocks (ledger.go): two
	// terminal marks each, so a recorded command's output stays addressable as
	// the scrollback moves under it.
	blockFields
	osc52    osc52Scanner     // OSC 52 clipboard writes (also not surfaced by go-libghostty)
	osc9     osc9Scanner      // OSC 9 progress, owned by readPump; latest published to progress
	oscTitle oscTitleScanner  // OSC 0/2 window title, for the pane_title chrome event
	xtmod    xtmodkeysScanner // XTMODKEYS modifyOtherKeys (also not surfaced)

	// cols is the pane's current width, kept because the block resolver needs
	// "the end of a row" and the emulator only offers a whole snapshot to find
	// it in. Written by createPane and resizePane, read by resolveBlock.
	cols atomic.Uint32

	// textCut is set once a reply with this pane's text has had to be cut to fit
	// a frame, so the log says so once and not at every history sweep.
	textCut atomic.Bool

	// activityDue / activityAt pace pane_activity for output that produced no
	// frame — a pane outside the frame gate (framegate.go), or one whose output
	// left the screen unchanged: output not yet reported, and when the last
	// report went out. Owned by the flusher goroutine.
	activityDue bool
	activityAt  time.Time

	// modifyOtherKeys is the scanner's current state, published by readPump and
	// read by the flusher/resync when reporting pane_modes.
	modifyOtherKeys atomic.Bool

	// streamOutput, when set (via set_output_stream), makes readPump emit a
	// pane_output event carrying each raw PTY chunk it reads — the byte stream the
	// orchestrator matches pane.wait_for_output against. Off by default so a pane
	// with no waiter never streams raw bytes. Written by the dispatch goroutine,
	// read by readPump.
	streamOutput atomic.Bool

	// oscCwd records that this pane's shell has reported a cwd over OSC 7 at least
	// once, which retires detectPump's process probe for it (readPump writes,
	// detectPump reads).
	oscCwd atomic.Bool

	// metaMu guards the last-emitted "chrome" — cwd/title/agent — so a reconnecting
	// client can be resynced with the pane's current state by another goroutine.
	// readPump writes title (and cwd from OSC 7); detectPump writes the agent fields
	// (and cwd from the process probe); resyncPane reads all of them.
	metaMu         sync.Mutex
	lastPwd        string // last cwd emitted, for change detection + resync
	lastTitle      string // last OSC 0/2 title emitted, for change detection + resync
	lastAgent      string // last pane_agent identity ("" = plain shell)
	lastAgentState string // last pane_agent state (idle|working|blocked|unknown)
	lastVisBlocker bool
	lastVisWorking bool
	hasAgent       bool // a pane_agent has been emitted at least once
	// The conversation behind the detected agent, as last reported via
	// pane_agent_session: the agent it belongs to (an id only names a history
	// belonging to the agent that wrote it), the id itself, and how that
	// conversation began (detect.SessionOrigin*, "" when unknown), and when the
	// pane entered it (detect.AgentSessionBegan, zero when unknown).
	lastSessionAgent  string
	lastSessionID     string
	lastSessionOrigin string
	lastSessionBegan  time.Time
	hasSession        bool // a pane_agent_session has been emitted at least once
	// Foreground-job state, as last reported via pane_job (detectPump writes,
	// resync reads). hasJob is set once a job has ever been reported, so a
	// pane that has only ever sat at its prompt replays nothing. lastJobExe is
	// the job leader's executable and lastJobArgv the head of its argv (both
	// empty whenever lastJob is false).
	lastJob     bool
	lastJobExe  string
	lastJobArgv []string
	hasJob      bool
	// Branch state, written by the branch pump and read by resync. branchCwd is
	// the directory lastBranch was resolved for, which is what separates "we
	// already answered this" from "the pane moved" — the throttle only applies
	// to the former.
	lastBranch string
	branchCwd  string
	branchAt   time.Time
	hasBranch  bool // a pane_branch has been emitted at least once

	// lastModes is the input-mode state last reported via pane_modes; the flusher
	// re-queries after a dirty frame and emits only on change. hasModes guards the
	// first report. Owned by the single flusher goroutine (no lock needed).
	lastModes terminal.InputModes
	hasModes  bool

	// progress holds the latest OSC 9 progress payload (readPump writes, detectPump
	// reads). nil = none retained; detectPump clears it on agent change so a new
	// agent does not inherit the previous process's progress.
	progress atomic.Pointer[string]

	// ptyMu serializes resizes of the PTY master. It no longer guards writes:
	// those all go through input and are made by inputPump alone, and holding
	// a lock across a write that can block is what let one pane stall the
	// dispatch goroutine (see paneinput.go). TIOCSWINSZ is safe alongside a
	// concurrent write, so a resize never waits on a child that is not reading.
	ptyMu sync.Mutex

	// input is this pane's queue of bytes bound for the PTY — user input and
	// the emulator's query replies — drained by inputPump. Producers only ever
	// append, so neither the dispatch goroutine nor readPump (holding emuMu)
	// can block on a child that has stopped reading stdin.
	input *paneInput

	// fullReports rate-limits the error events for input this pane refuses
	// because its backlog is full (paneinput.go). The zero value is ready.
	fullReports fullReporter
}

// writePTY queues b for the PTY without blocking. Wheel and buttonless-motion
// reports may be discarded under backpressure (paneinput.go); anything else is
// lossless, and an error means the pane is gone or its lossless backlog is
// full.
func (p *pane) writePTY(b []byte) error {
	_, err := p.input.push(b)
	return err
}

// inputPump is the pane's only PTY writer: it drains input, one coalesced write
// per wake, until the pane closes. A write that blocks here blocks this pane
// alone. A failed write ends the pump — the PTY is broken, and readPump will
// observe the same failure and tear the pane down — and is reported once,
// unless the pane is already closing (then the failure is just the close).
func (h *Host) inputPump(p *pane) {
	for {
		b := p.input.take()
		if b == nil {
			return
		}
		_, err := p.ptmx.Write(b)
		p.input.sent(len(b))
		if err != nil {
			p.emuMu.Lock()
			closing := p.closed
			p.emuMu.Unlock()
			if !closing {
				h.emit(NewError(p.id, "pty write: "+err.Error()))
			}
			p.input.close()
			return
		}
	}
}

// childPid is the pane's own process — the shell whose cwd the working-directory
// probe reads. 0 when the child never started (nothing to inspect).
func (p *pane) childPid() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// setCwdMeta records a new cwd and reports whether it changed (so the caller only
// emits pane_cwd on a real change). Held under metaMu so resyncPane can read it.
func (p *pane) setCwdMeta(cwd string) (changed bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if cwd == p.lastPwd {
		return false
	}
	p.lastPwd = cwd
	return true
}

// cwdMeta reads the pane's last reported working directory. Held under metaMu
// because readPump writes it and the ledger scanner (also readPump) and
// resyncPane (dispatch goroutine) both read it.
func (p *pane) cwdMeta() string {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	return p.lastPwd
}

// setTitleMeta records a new title and reports whether it changed.
func (p *pane) setTitleMeta(title string) (changed bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if title == p.lastTitle {
		return false
	}
	p.lastTitle = title
	return true
}

// setAgentMeta records the last-emitted agent identity/state for resync. Called
// by detectPump alongside every pane_agent emission.
func (p *pane) setAgentMeta(agent, state string, visBlocker, visWorking bool) {
	p.metaMu.Lock()
	p.lastAgent, p.lastAgentState = agent, state
	p.lastVisBlocker, p.lastVisWorking = visBlocker, visWorking
	p.hasAgent = true
	p.metaMu.Unlock()
}

// setJobMeta records the foreground-job state and reports whether it changed
// what the client has been told. The starting state is "no job" and is never
// announced: the first emission is the first job, and going back to none
// after that IS news (the build finished), so it is emitted too.
//
// The executable and argv are part of the state: a job whose leader was first
// read mid-fork (still the shell's own image) and then again after its exec is
// a change worth reporting even though busy never moved. argv is compared as
// the head pane_job carries (callers trim it with jobArgvHead), so a change
// past that head is not news to anyone.
func (p *pane) setJobMeta(busy bool, exe string, argv []string) (changed bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if busy == p.lastJob && exe == p.lastJobExe && slices.Equal(argv, p.lastJobArgv) {
		return false
	}
	p.lastJob, p.lastJobExe, p.lastJobArgv = busy, exe, argv
	p.hasJob = true
	return true
}

// jobArgvHead trims a job leader's argv to the head pane_job carries
// (JobArgvMax entries). Copied rather than resliced so the pane's retained
// state does not pin the full argv's backing array — a glob-expanded command
// line can hold thousands of entries. nil stays nil (unreadable argv).
func jobArgvHead(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	return slices.Clone(argv[:min(len(argv), JobArgvMax)])
}

// setAgentSessionMeta records the last-emitted agent session for resync and
// reports whether it changed what the client has been told, so the caller emits
// pane_agent_session only on a real change.
//
// A pane that has never reported one stays silent while there is nothing to say:
// the empty answer is the state every pane starts in, and a client that never
// hears it is not missing anything. Once one has been reported, going back to
// empty IS news — it is how a client learns the agent left, or that the identity
// it was keyed on is no longer valid — so it is emitted.
//
// The origin and began time take part in the comparison although both are fixed
// for a given id: the pump only ever pairs an id with the answers it worked out
// when the id first appeared, so in practice they change exactly when the id does.
func (p *pane) setAgentSessionMeta(agent, sessionID, origin string, began time.Time) (changed bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if !p.hasSession && agent == "" && sessionID == "" {
		return false
	}
	if p.hasSession && p.lastSessionAgent == agent && p.lastSessionID == sessionID && p.lastSessionOrigin == origin &&
		p.lastSessionBegan.Equal(began) {
		return false
	}
	p.lastSessionAgent, p.lastSessionID, p.lastSessionOrigin, p.lastSessionBegan = agent, sessionID, origin, began
	p.hasSession = true
	return true
}

// branchDue reports the directory whose branch is worth resolving now, if any:
// nothing when the pane has no known cwd, and nothing when the same directory
// was resolved within branchRefreshInterval. A pane that has moved since its
// last resolution is always due.
func (p *pane) branchDue(now time.Time) (cwd string, ok bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if p.lastPwd == "" {
		return "", false
	}
	if p.hasBranch && p.branchCwd == p.lastPwd && now.Sub(p.branchAt) < branchRefreshInterval {
		return "", false
	}
	return p.lastPwd, true
}

// setBranchMeta records a resolution and reports whether it changed what the
// client has been told. The first resolution always counts as a change — even
// to "" — because that empty answer is how the orchestrator learns this daemon
// owns the pane's branch and should stop resolving it itself.
func (p *pane) setBranchMeta(cwd, branch string, now time.Time) (changed bool) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	p.branchCwd, p.branchAt = cwd, now
	if p.hasBranch && p.lastBranch == branch {
		return false
	}
	p.lastBranch, p.hasBranch = branch, true
	return true
}

// Host is the Go terminal backend: it owns panes and serves the orchestration
// protocol. In managed mode (Serve) panes are torn down when the single
// connection ends. In persistent mode the panes — PTYs, emulators, detection —
// outlive any one connection: a client can Attach, drop, and a later client can
// reconnect and resync, so live shells survive a cats restart or binary handoff.
// One client attaches at a time (single-writer); Attach is called serially.
type Host struct {
	FlushInterval time.Duration

	// SyncHoldMax bounds how long a pane goes unsent while its program is in
	// the middle of a synchronized frame (synchold.go). NewHost sets it; zero
	// never holds.
	SyncHoldMax time.Duration

	// Persistent keeps panes alive across connection drops and arms the idle
	// timeout. Managed mode (Serve) leaves it false.
	Persistent bool
	// IdleTimeout exits a persistent daemon if no client is attached for this long
	// (a crashed cats that never reconnects). Zero disables it. Only consulted in
	// persistent mode.
	IdleTimeout time.Duration

	// RequireToken, when set, is the bearer token a client's hello must carry.
	// Empty means no authentication, which is right for a unix socket (the
	// socket's file permissions are the gate) and wrong for anything reachable
	// over the network — cathost refuses to open a tcp/tls listener without one.
	RequireToken string

	// WriteStallTimeout drops an attached client that accepts no bytes for this
	// long (see DefaultWriteStallTimeout for why a write needs a bound at all).
	// NewHost sets the default; zero disables the bound.
	WriteStallTimeout time.Duration

	// branchWake nudges the branch pump out of its sweep interval when a pane's
	// cwd changes. Buffered depth 1 and sent non-blocking: the pump re-reads
	// every pane anyway, so a nudge that arrives while one is already pending is
	// already accounted for.
	branchWake chan struct{}

	mu    sync.Mutex
	panes map[uint32]*pane

	// imageMu is held by the one picture being sent (images.go).
	imageMu sync.Mutex

	// OutboxBudget is how many bytes of encoded events may wait for an attached
	// client before cathost gives up on it (see emit). Zero selects
	// DefaultOutboxBudget; a field so tests can shrink it.
	OutboxBudget int

	// connMu guards the currently-attached client's outbound sink. box is nil when
	// no client is attached (emit drops); sessDone is closed when the current
	// attachment ends.
	//
	// The sink is an Outbox, not a channel. It used to be a 256-slot channel, and
	// a send to a full channel parks the sender: the session reader (answering a
	// request) and every pane's readPump (a title, a cwd, streamed output) all
	// emit, so a client that stopped reading stopped cathost reading ptys too —
	// which is how an agent that only wanted to print ended up blocked in
	// write() on a full pty during the 2026-09-13 freeze. Push never blocks, so
	// nothing that emits can be parked by a slow client; a client that falls
	// past the budget is dropped instead, and resyncs when it reconnects.
	connMu   sync.Mutex
	box      *Outbox
	sessDone chan struct{}
	// sessCancel ends the current attachment from outside its own goroutines —
	// emit calls it when the client falls past the budget. Captured together
	// with box under connMu, so a late emit can only ever end the session whose
	// outbox it was pushing to.
	sessCancel context.CancelFunc

	closed     chan struct{} // closed by Stop; pumps/emit bail on it
	closedOnce sync.Once
	startOnce  sync.Once

	exit     chan struct{} // closed on shutdown command / idle timeout; main waits on it
	exitOnce sync.Once

	idleMu    sync.Mutex
	idleTimer *time.Timer

	// The host-stats subscription (hoststats.go): nil until a client asks, and
	// dropped again when it stops asking or the session ends.
	statsFields
	// The hook relay (hookrelay.go): a socket on this machine that carries
	// agent hook reports back to the orchestrator.
	relayFields
	// The control relay (controlrelay.go): a socket on this machine that
	// carries the orchestrator's own control API, when the orchestrator has
	// been told to trust this host with it.
	controlFields
	// The command-ledger subscription (ledger.go): off until a client asks for
	// shell-integration marks, and off again when it stops.
	ledgerFields
	// The frame gate (framegate.go): which panes the client wants frames for.
	frameGateFields

	// sparseFrames records that the attached client's hello advertised
	// ClientFeatureSparseFrames, so diff frames go out carrying only their
	// changed cells (Frame.Sparsify). Per session: set by the hello, cleared on
	// detach, so a frame taken between the next Attach and its hello is dense —
	// the next client may be an older build that cannot read a sparse one.
	sparseFrames atomic.Bool
	// shiftFrames is the same for ClientFeatureShiftFrames, and only ever set
	// together with sparseFrames (see the hello): a shift exists to keep a
	// scrolling screen's diff small, and a dense diff is never small.
	shiftFrames atomic.Bool
}

// NewHost creates an empty Host.
func NewHost() *Host {
	return &Host{
		FlushInterval:     DefaultFlushInterval,
		SyncHoldMax:       syncHoldMax,
		WriteStallTimeout: DefaultWriteStallTimeout,
		panes:             make(map[uint32]*pane),
		closed:            make(chan struct{}),
		exit:              make(chan struct{}),
		branchWake:        make(chan struct{}, 1),
	}
}

// Start launches the daemon-lifetime flusher (panes coalesce into frames whether
// or not a client is attached) and arms the idle timeout. Call once before the
// first Attach. ctx bounds the flusher; Stop tears everything down.
func (h *Host) Start(ctx context.Context) {
	h.startOnce.Do(func() {
		// Before the first welcome can be written, since the welcome advertises
		// their paths and a pane created off that welcome must find them there.
		h.startHookRelay()
		h.startControlRelay()
		h.armIdle() // exit if a persistent daemon is spawned but no client ever attaches
		go h.branchPump(ctx)
		go func() {
			ticker := time.NewTicker(h.FlushInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-h.closed:
					return
				case <-ticker.C:
					h.flushDirty()
				}
			}
		}()
	})
}

// Attach binds conn as the active client and runs the read/write loop until the
// connection closes or ctx is cancelled. It does NOT tear down panes on return —
// in persistent mode they keep running for the next client to reconnect and
// resync. Returns the read error (nil on a clean EOF).
func (h *Host) Attach(ctx context.Context, conn io.ReadWriteCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	box := NewOutbox(h.OutboxBudget)
	sessDone := make(chan struct{})
	h.connMu.Lock()
	h.box = box
	h.sessDone = sessDone
	h.sessCancel = cancel
	h.connMu.Unlock()
	h.disarmIdle()

	// Close the connection on ctx cancellation so a blocked read unblocks and the
	// session ends on daemon shutdown, not just on a client EOF. Closing the
	// outbox too releases a writer that is idle in Take rather than in a write.
	go func() {
		select {
		case <-ctx.Done():
			box.Close()
			conn.Close()
		case <-sessDone:
		}
	}()

	// writeErr is set only for a stalled write, by the writer goroutine, and read
	// only after wg.Wait — so it needs no lock.
	var writeErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // writer: drain the outbox to the connection, in order
		defer wg.Done()
		// Whatever ends the writer ends the session. Take returns nil when the
		// outbox was closed (detach, shutdown, a client past the budget) or when
		// a draining outbox has been emptied — the refused-hello path, where the
		// welcome explaining the refusal is now on the wire and the connection
		// can go. cancel closes the conn, which unblocks the reader.
		defer cancel()
		// Every write is bounded. A client that stops reading (a catway whose
		// own loop is jammed) would otherwise park this writer forever. Nobody
		// waits on the writer any more, so a parked writer no longer freezes
		// emitters — but it would still hold the session open, and with it the
		// serial accept loop that a restarted catway is queued behind.
		w := NewStallWriter(conn, h.WriteStallTimeout)
		for {
			batch := box.Take()
			if batch == nil {
				return
			}
			for _, frame := range batch {
				if _, err := w.Write(frame); err != nil {
					// Only a stall is worth reporting as the reason. A client
					// that simply hung up fails this write too, and that is an
					// ordinary disconnect, not something to log as an error.
					if errors.Is(err, os.ErrDeadlineExceeded) {
						writeErr = err
					}
					box.Close()
					return
				}
				box.Sent(len(frame))
			}
		}
	}()

	var readErr, fatalErr error
	for {
		typ, payload, err := ReadMessage(conn)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
		// A rejected handshake is the only fatal dispatch. We do not break here:
		// the rejection welcome is still queued behind the writer, and leaving
		// the loop would close sessDone and drop it — leaving the client with a
		// bare disconnect, unable to tell a bad token from a dead daemon. The
		// writer ends the session once it reaches the sentinel, and the read
		// below fails on the closed connection.
		if err := h.dispatch(typ, payload); err != nil {
			fatalErr = err
		}
	}

	// Detach: stop routing events to this connection (new emits drop), then end
	// the writer — closing the outbox drops whatever the departed client never
	// read. Panes are left running.
	h.connMu.Lock()
	h.box = nil
	h.sessDone = nil
	h.sessCancel = nil
	h.connMu.Unlock()
	h.sparseFrames.Store(false)
	h.shiftFrames.Store(false)
	box.Close()
	// The subscription belongs to the connection that asked for it. Left
	// running, a persistent daemon would go on sampling (and, on darwin, keep an
	// iostat alive) for a client that has gone.
	h.stopHostStats()
	h.stopCommandMarks()
	h.clearFrameGate()
	close(sessDone)
	cancel()
	wg.Wait()
	h.armIdle()
	if fatalErr != nil {
		return fatalErr // why we hung up beats "connection closed" as the log line
	}
	// Likewise a writer that stalled out: the reader's error is only the echo of
	// the close that followed it.
	if writeErr != nil {
		return writeErr
	}
	return readErr
}

// endSession is a writer sentinel: everything queued before it reaches the wire,
// then the session ends. It exists so a rejected handshake can *explain itself*
// before the connection goes — the welcome carrying the reason is queued like
// any other event, and a plain close would race it.
type endSession struct{}

// Stop tears down all panes and signals the flusher/pumps to exit. Idempotent.
func (h *Host) Stop() {
	h.closedOnce.Do(func() { close(h.closed) })
	h.stopHostStats()
	h.stopHookRelay()
	h.stopControlRelay()
	h.shutdownAll()
}

// Exit is closed when the daemon should stop accepting and exit — a clean-quit
// shutdown command or the idle timeout firing. The accept loop selects on it.
func (h *Host) Exit() <-chan struct{} { return h.exit }

// requestExit signals the accept loop to exit (shutdown command / idle timeout).
func (h *Host) requestExit() { h.exitOnce.Do(func() { close(h.exit) }) }

// armIdle (persistent mode only) schedules an exit if no client reconnects within
// IdleTimeout. Called when no client is attached.
func (h *Host) armIdle() {
	if !h.Persistent || h.IdleTimeout <= 0 {
		return
	}
	h.idleMu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
	}
	h.idleTimer = time.AfterFunc(h.IdleTimeout, h.requestExit)
	h.idleMu.Unlock()
}

// disarmIdle cancels a pending idle exit (a client just attached).
func (h *Host) disarmIdle() {
	h.idleMu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.idleMu.Unlock()
}

// Serve runs a single connection to completion and tears down all panes — the
// managed-mode entry (the orchestrator owns our lifecycle and we exit when it
// disconnects). Persistent reconnects use Start/Attach/Stop directly.
func (h *Host) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	h.Start(ctx)
	err := h.Attach(ctx, conn)
	h.Stop()
	return err
}

// dispatch handles one client message. It returns a non-nil error only when the
// session must end — today, a hello this daemon refuses (unsupported protocol
// version, bad token). Everything else reports failures to the client as error
// events and keeps the connection.
func (h *Host) dispatch(typ MessageType, payload []byte) error {
	switch typ {
	case MsgHello:
		return h.handleHello(payload)
	case MsgShutdown:
		h.requestExit()
	case MsgRequestResync:
		var c RequestResync
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_resync: "+err.Error()))
			return nil
		}
		if p := h.getPane(c.PaneID); p != nil {
			h.resyncPane(p)
		}
	case MsgSetOutputStream:
		var c SetOutputStream
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad set_output_stream: "+err.Error()))
			return nil
		}
		if p := h.getPane(c.PaneID); p != nil {
			p.streamOutput.Store(c.Enabled) // readPump picks it up on its next read
		}
	case MsgCreatePane:
		var c CreatePane
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad create_pane: "+err.Error()))
			return nil
		}
		if err := h.createPane(c); err != nil {
			h.emit(NewError(c.PaneID, err.Error()))
		}
	case MsgInput:
		var c Input
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad input: "+err.Error()))
			return nil
		}
		if p := h.getPane(c.PaneID); p != nil {
			err := p.writePTY(c.Data)
			switch {
			case err == nil:
				p.fullReports.accepted()
			case errors.Is(err, errPaneInputFull):
				// A full backlog refuses every message until the child reads
				// again, so report the episode, not each refusal.
				if rep := p.fullReports.refused(time.Now()); rep != nil {
					h.emit(NewError(c.PaneID, rep.Error()))
				}
			default:
				h.emit(NewError(c.PaneID, err.Error()))
			}
		} else {
			h.emit(NewError(c.PaneID, ErrNoSuchPane))
		}
	case MsgResize:
		var c Resize
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad resize: "+err.Error()))
			return nil
		}
		if err := h.resizePane(c); err != nil {
			h.emit(NewError(c.PaneID, err.Error()))
		}
	case MsgClosePane:
		var c ClosePane
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad close_pane: "+err.Error()))
			return nil
		}
		if p := h.removePane(c.PaneID); p != nil {
			h.closePane(p) // read pump observes EOF and emits pane_exited
		}
	case MsgScrollViewport:
		var c ScrollViewport
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad scroll_viewport: "+err.Error()))
			return nil
		}
		if err := h.scrollPane(c); err != nil {
			h.emit(NewError(c.PaneID, err.Error()))
		}
	case MsgRequestSelection:
		var c RequestSelection
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_selection: "+err.Error()))
			return nil
		}
		if err := h.requestSelection(c); err != nil {
			h.emit(NewError(c.PaneID, err.Error()))
		}
	case MsgRequestText:
		var c RequestText
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_text: "+err.Error()))
			return nil
		}
		if err := h.requestText(c); err != nil {
			h.emit(NewError(c.PaneID, err.Error()))
		}
	case MsgControlReply:
		var c ControlReply
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad control_reply: "+err.Error()))
			return nil
		}
		h.deliverControlReply(c)
	case MsgControlClose:
		var c ControlClose
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad control_close: "+err.Error()))
			return nil
		}
		h.closeControlConn(c)
	case MsgHookReply:
		var c HookReply
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad hook_reply: "+err.Error()))
			return nil
		}
		h.deliverHookReply(c)
	case MsgRequestListDir:
		var c RequestListDir
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_list_dir: "+err.Error()))
			return nil
		}
		// Off the dispatch goroutine: a listing of a cold network mount takes as
		// long as the mount does, and the connection's reader is what every
		// keystroke in every pane arrives through. The reply is emitted from
		// there, which is fine — emit is the queue, and a client matches replies
		// to requests per pane in order, so two listings for one pane cannot
		// overtake each other because a pane's requests arrive one at a time.
		go func() {
			h.emit(NewDirListing(c.PaneID, pathpick.List(c.Dir, c.Base, c.Recents, c.Live)))
		}()
	case MsgRequestWorktree:
		var c RequestWorktree
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_worktree: "+err.Error()))
			return nil
		}
		// Off the dispatch goroutine, and for a stronger reason than the listing
		// above: `git worktree add` checks out a whole tree, which on a large
		// repository takes seconds to minutes. The connection's reader is what
		// every keystroke in every pane arrives through, so running git here
		// would freeze the machine's terminals for the duration.
		//
		// Which is also why the reply is id-matched rather than ordered: two
		// operations started in one order finish in whichever order git
		// finishes them.
		go func() {
			h.emit(NewWorktreeResult(c.ID, worktree.Do(c.Req)))
		}()
	case MsgRequestGitSync:
		var c RequestGitSync
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_git_sync: "+err.Error()))
			return nil
		}
		// Off the dispatch goroutine, and this is the request with the strongest
		// claim to it: resolving a sync state ends in a network round trip to a
		// forge, which on an unreachable remote runs to gitsync's own timeout.
		// The connection's reader is what every keystroke in every pane arrives
		// through, so answering here would freeze this machine's terminals for
		// as long as somebody else's git server takes to not answer.
		//
		// Id-matched rather than ordered for the same reason: two directories
		// asked about in one order routinely answer in the other, since one
		// remote is reachable and the other is not.
		go func() {
			h.emit(NewGitSyncResult(c.ID, gitsync.ResolveAgainst(context.Background(), c.Dir, c.Branch, c.Remote)))
		}()
	case MsgRequestFile:
		var c RequestFile
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_file: "+err.Error()))
			return nil
		}
		// Off the dispatch goroutine, for the listing's reason rather than the
		// worktree's: a read is bounded at filexfer.MaxChunk so it cannot take
		// minutes, but the disk it comes off can be a cold network mount, and
		// the connection's reader is what every keystroke in every pane arrives
		// through.
		//
		// Id-matched rather than ordered, because a client's transfer loop has
		// several of these outstanding at once and they finish in whatever order
		// the filesystem finishes them.
		go func() {
			h.emit(NewFileResult(c.ID, filexfer.Do(c.Req)))
		}()
	case MsgRequestImage:
		var c RequestImage
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_image: "+err.Error()))
			return nil
		}
		// Off the dispatch goroutine: encoding takes a while, and sending waits
		// for the connection (images.go).
		go h.sendImage(c)
	case MsgRequestBlock:
		var c RequestBlock
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_block: "+err.Error()))
			return nil
		}
		h.resolveBlock(c)
	case MsgSetFramePanes:
		var c SetFramePanes
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad set_frame_panes: "+err.Error()))
			return nil
		}
		h.setFramePanes(c)
	case MsgRequestCommandMarks:
		var c RequestCommandMarks
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_command_marks: "+err.Error()))
			return nil
		}
		h.requestCommandMarks(c)
	case MsgRequestHostStats:
		var c RequestHostStats
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad request_host_stats: "+err.Error()))
			return nil
		}
		h.requestHostStats(c)
	case MsgPing:
		var c Ping
		if err := json.Unmarshal(payload, &c); err != nil {
			h.emit(NewError(0, "bad ping: "+err.Error()))
			return nil
		}
		// Queued like any other event rather than written straight back. That
		// is the measurement the client is asking for: a pong that overtook the
		// pane frames ahead of it would report a healthy link on a daemon whose
		// output the user is watching arrive in slow motion.
		h.emit(NewPong(c.ID))
	default:
		h.emit(NewError(0, "unknown message type: "+string(typ)))
	}
	return nil
}

// handleHello authenticates the client, then answers with a welcome listing the
// live pane IDs and replays each pane's current state (full frame + modes + cwd
// + title + agent + branch). On a fresh daemon the list is empty and nothing is
// replayed; on a reconnect the client reconciles its restored session against
// these surviving panes and adopts them instead of re-creating them.
//
// The payload was ignored entirely before v3 — which was defensible while both
// ends only ever met across a unix socket on one machine, and is not once a
// daemon listens on a port. Two things are checked now: that the peer's protocol
// version is one this build can serve, and that it presents the token when one
// is required. A refusal returns an error so the caller ends the session, after
// the welcome carrying the reason has been queued.
func (h *Host) handleHello(payload []byte) error {
	var c Hello
	if err := json.Unmarshal(payload, &c); err != nil {
		return h.rejectHello("bad hello: " + err.Error())
	}
	version := NegotiateVersion(c.ProtocolVersion)
	if version == 0 {
		return h.rejectHello(fmt.Sprintf("protocol version %d unsupported: this daemon speaks %d..%d",
			c.ProtocolVersion, MinProtocolVersion, ProtocolVersion))
	}
	if h.RequireToken != "" {
		// Constant time, because the comparison is against a secret and the
		// client controls one side of it. Unequal lengths compare false here
		// without an early return.
		if subtle.ConstantTimeCompare([]byte(c.Token), []byte(h.RequireToken)) != 1 {
			return h.rejectHello("authentication failed: bad or missing token")
		}
	}
	// Before the replay below, though it does not matter to it — the replay is
	// full frames, which are the same in both shapes. It matters to the flusher,
	// whose next diff is the first one this client could misread.
	h.sparseFrames.Store(c.HasFeature(ClientFeatureSparseFrames))
	h.shiftFrames.Store(c.HasFeature(ClientFeatureSparseFrames) && c.HasFeature(ClientFeatureShiftFrames))

	h.mu.Lock()
	ids := make([]uint32, 0, len(h.panes))
	ps := make([]*pane, 0, len(h.panes))
	for id, p := range h.panes {
		ids = append(ids, id)
		ps = append(ps, p)
	}
	h.mu.Unlock()

	// The welcome reports the *negotiated* version, not ours: an older client
	// demands equality with what it sent, so answering with a newer number is
	// how a rolled-out daemon would break every catway not yet upgraded.
	w := NewWelcomeAt(version, "", ids)
	// The path the client injects into every pane it creates here. Filled in on
	// the way out rather than by NewWelcomeAt, which knows nothing about this
	// daemon's sockets.
	w.HookSocket = h.hookSocketPath()
	w.ControlSocket = h.controlSocketPath()
	h.emit(w)
	for _, p := range ps {
		h.resyncPane(p)
	}
	return nil
}

// rejectHello queues the refusal welcome, then the sentinel that ends the
// session once it has been written, and returns the reason for the daemon's own
// log. The client is told why in the same breath: a silent close would look
// identical to a dead socket, and "check the token" is not a guess an operator
// should have to make.
func (h *Host) rejectHello(reason string) error {
	h.emit(NewWelcomeAt(ProtocolVersion, reason, nil))
	h.emit(endSession{})
	return errors.New("rejected client: " + reason)
}

// resyncPane replays a pane's current state to the freshly-attached client: a
// full frame (re-baselining the diff against what the client now holds), the
// current input modes, and the last-known cwd/title/agent. Used on reconnect so
// an adopted pane is immediately consistent without waiting for new output.
func (h *Host) resyncPane(p *pane) {
	p.frameMu.Lock()
	p.emuMu.Lock()
	if p.closed {
		p.emuMu.Unlock()
		p.frameMu.Unlock()
		return
	}
	snap, err := p.emu.Snapshot()
	var modes terminal.InputModes
	var modesErr error
	if err == nil {
		modes, modesErr = p.emu.InputModes()
	}
	p.emuMu.Unlock()
	if err != nil {
		p.frameMu.Unlock()
		return
	}
	// Full, and the new base: subsequent diffs are relative to this frame.
	h.emit(NewPaneFrame(p.id, p.frames.Full(snap)))
	p.frameMu.Unlock()
	modes.ModifyOtherKeys = p.modifyOtherKeys.Load()
	if modesErr == nil {
		// Emit current modes directly; don't touch the flusher-owned lastModes/hasModes.
		// Re-sending modes the client already has is an idempotent mirror update.
		h.emit(NewPaneModes(p.id, modes))
	}

	p.metaMu.Lock()
	cwd, title := p.lastPwd, p.lastTitle
	agent, state := p.lastAgent, p.lastAgentState
	vb, vw, hasAgent := p.lastVisBlocker, p.lastVisWorking, p.hasAgent
	branch, hasBranch := p.lastBranch, p.hasBranch
	sessAgent, sessID, sessOrigin, hasSession := p.lastSessionAgent, p.lastSessionID, p.lastSessionOrigin, p.hasSession
	sessBegan := p.lastSessionBegan
	job, jobExe, jobArgv, hasJob := p.lastJob, p.lastJobExe, p.lastJobArgv, p.hasJob
	p.metaMu.Unlock()
	if cwd != "" {
		h.emit(NewPaneCwd(p.id, cwd))
	}
	if title != "" {
		h.emit(NewPaneTitle(p.id, title))
	}
	if hasAgent {
		h.emit(NewPaneAgent(p.id, agent, state, vb, vw))
	}
	// Replayed even when empty: a reconnecting client has to learn that this
	// pane's branch is the daemon's to report, and "" is a real answer (the
	// pane is not in a repository), not a missing one.
	if hasBranch {
		h.emit(NewPaneBranch(p.id, branch))
	}
	// Replayed for the same reason: a reconnecting client has to be told which
	// conversation the pane's agent is in, since nothing else will say so until
	// the next time it changes — which for a pane sitting in one session is
	// never.
	if hasSession {
		h.emit(NewPaneAgentSession(p.id, sessAgent, sessID, sessOrigin, sessBegan))
	}
	// And whether a job holds the terminal, for the same reason: a client
	// deciding what is idle must not be left with the answer from before it
	// reconnected.
	if hasJob {
		h.emit(NewPaneJob(p.id, job, jobExe, jobArgv))
	}
}

func (h *Host) createPane(c CreatePane) error {
	// The requested cwd was chosen on the orchestrator's machine — inherited
	// from a neighbouring pane, restored from a session file, or typed into a
	// dialog — and this daemon may be on a different one, where that path
	// simply does not exist. exec would fail with chdir ENOENT and the pane
	// would be born dead, which is the worst possible answer for a directory
	// that was only ever a suggestion. Fall back to the home directory and say
	// so instead.
	cwd, cwdNote := h.resolveSpawnCwd(c.Cwd)

	name := c.Command
	env := c.Env
	if name == "" {
		name = defaultShell()
	} else {
		// An explicit command is exec'd directly, with no shell in between to
		// source the user's rc files — so both halves of "where do programs live"
		// have to be answered here. shellenv.Lookup resolves the program against
		// the login shell's PATH as well as ours (Go resolves a bare name with
		// *this process's* PATH, never with cmd.Env) and hands back the PATH the
		// child should run with.
		//
		// This is the backstop for a daemon holding a bare PATH: launchd gives a
		// GUI-launched app /usr/bin:/bin:/usr/sbin:/sbin, catapp's own hydration
		// (cmd/catapp/shellenv.go) can fail or time out, and a cathost started by
		// anything other than a shell never had a user PATH to begin with. Without
		// it, `tab.create {command: ["claude"]}` cannot find an agent installed
		// under ~/.local/bin and degrades to the shell fallback below — which
		// looks, to whatever was driving the launch, like an agent that started
		// and then ignored everything typed at it.
		resolved, envPATH := shellenv.Lookup(name)
		name = resolved
		if envPATH != "" {
			// Copied rather than mutated: c.Env belongs to the caller's message,
			// and an explicit PATH in it is the caller's decision to keep.
			merged := make(map[string]string, len(c.Env)+1)
			for k, v := range c.Env {
				merged[k] = v
			}
			if _, pinned := merged["PATH"]; !pinned {
				merged["PATH"] = envPATH
			}
			env = merged
		}
	}
	cmd := exec.Command(name, c.Args...)
	cmd.Env = buildEnv(env)
	if cwd != "" {
		cmd.Dir = cwd
	}

	size := winsize(c.Cols, c.Rows, c.CellWidthPx, c.CellHeightPx)
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil && c.Command != "" {
		// A pane with an explicit command (an agent-session resume) degrades to
		// the default shell rather than a dead pane — cats types the resume
		// command into a shell, so a missing agent binary leaves a usable shell
		// there; match that outcome.
		h.emit(NewError(c.PaneID, fmt.Sprintf("command %q: %v — falling back to shell", name, err)))
		cmd = exec.Command(defaultShell())
		cmd.Env = buildEnv(env)
		if cwd != "" {
			cmd.Dir = cwd
		}
		ptmx, err = pty.StartWithSize(cmd, size)
	}
	if err != nil {
		return fmt.Errorf("start pty: %w", err)
	}

	// input exists before the emulator does: the emulator's query replies are
	// queued through it, and the history seed below can already provoke one.
	// Queued bytes simply wait for inputPump, started with the other pumps.
	p := &pane{id: c.PaneID, ptmx: ptmx, cmd: cmd, input: newPaneInput(0)}
	// Seed the pane's cwd with the directory it spawned in, so consumers (the
	// browser tooltip, worktree anchoring, session persistence) have a pwd even
	// when the shell never reports OSC 7. A real OSC 7 later overwrites this via
	// setCwdMeta's change detection, so shells that do report stay authoritative.
	spawnDir := cwd
	if spawnDir == "" {
		// No explicit dir means the PTY inherited the daemon's process cwd.
		spawnDir, _ = os.Getwd()
	}
	p.lastPwd = spawnDir
	p.cols.Store(uint32(c.Cols))
	emu, err := terminal.New(c.Cols, c.Rows, terminal.WithWritePTY(func(d []byte) {
		_ = p.writePTY(d)
	}), terminal.WithCellPixels(c.CellWidthPx, c.CellHeightPx))
	if err != nil {
		p.input.close()
		_ = ptmx.Close()
		_ = cmd.Process.Kill()
		return fmt.Errorf("new emulator: %w", err)
	}
	p.emu = emu

	// Seed restored scrollback before the child's output starts rendering, so it
	// appears as history above the live shell. Safe to write directly: the read
	// pump isn't running yet, so nothing else touches the emulator.
	if c.InitialHistory != "" {
		_, _ = emu.Write([]byte(c.InitialHistory))
	}

	h.mu.Lock()
	h.panes[p.id] = p
	h.mu.Unlock()

	// Announce the seeded spawn cwd immediately — without this, panes whose
	// shell never emits OSC 7 would show no directory at all downstream.
	if spawnDir != "" {
		h.emit(NewPaneCwd(p.id, spawnDir))
		h.wakeBranch()
	}
	// Reported after the pane exists so the toast is attributable to it: the
	// pane is usable, it just isn't where the caller asked for.
	if cwdNote != "" {
		h.emit(NewError(p.id, cwdNote))
	}

	go h.readPump(p)
	go h.detectPump(p)
	go h.inputPump(p)
	return nil
}

// readPump copies PTY output into the emulator until the child exits, then emits
// a final frame and pane_exited.
func (h *Host) readPump(p *pane) {
	buf := make([]byte, 32*1024)
	for {
		n, err := p.ptmx.Read(buf)
		if n > 0 {
			h.feedChunk(p, buf[:n]) // stops at the end of a held frame (synchold.go)
			p.dirty.Store(true)
			p.detectSeq.Add(1) // mark new content for the detector's content-skip
			// Stream the raw chunk to a subscribed orchestrator (pane.wait_for_output).
			// Emitted here in the read loop — before the EOF break below emits
			// pane_exited — so a pattern in the child's final output is delivered for
			// matching ahead of the exit. Copy: buf is reused and emit is async.
			if p.streamOutput.Load() {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				h.emit(NewPaneOutput(p.id, chunk))
			}
			// Scan the raw stream for OSC passthrough the emulator doesn't surface.
			if cwd, ok := p.osc.scan(buf[:n]); ok {
				// A shell that reports its own cwd is authoritative from here on —
				// it can name a directory the local process probe cannot see at all
				// (an ssh session's remote path), so the probe stands down.
				p.oscCwd.Store(true)
				if p.setCwdMeta(cwd) {
					h.emit(NewPaneCwd(p.id, cwd))
					h.wakeBranch() // the branch is resolved against this cwd
				}
			}
			for _, clip := range p.osc52.scan(buf[:n]) {
				h.emit(NewPaneClipboard(p.id, clip))
			}
			if prog, ok := p.osc9.scan(buf[:n]); ok {
				p.progress.Store(&prog)
			}
			if title, ok := p.oscTitle.scan(buf[:n]); ok && p.setTitleMeta(title) {
				h.emit(NewPaneTitle(p.id, title))
			}
			if v, changed := p.xtmod.scan(buf[:n]); changed {
				p.modifyOtherKeys.Store(v)
			}
		}
		if err != nil { // EOF / EIO when the child exits or the PTY closes
			break
		}
	}

	h.removePane(p.id) // stop the flusher from touching it
	_, _ = h.emitFrame(p)
	h.closePane(p)
	h.emit(NewPaneExited(p.id, exitCode(p.cmd.Wait())))
}

// detectPump probes the pane's foreground process group for agent identity and
// runs the agent's detection manifest over the screen to classify state, emitting
// a pane_agent event whenever the debounced result changes. Identity is
// process-based; state (idle/working/blocked) comes from the manifest rules on the
// screen + OSC title.
//
// Stage C — driver parity: the raw per-tick classification is smoothed through the
// detectstate.go state machine (ported from cats) so transient flicker doesn't
// reach the wire. Concretely: a newly-acquired agent is pinned to Idle for a
// startup grace window; Working→plain-Idle drops are debounced over several fast
// rechecks; an idle agent with no new output skips the screen scan entirely; and a
// steady visible blocker is periodically re-emitted. Identity itself is throttled
// (detectthrottle.go): the expensive foreground enumeration runs only when the
// process group changed or a recheck interval elapsed, and survives transient
// misses, so an idle pane costs ~one tcgetpgrp per tick.
func (h *Host) detectPump(p *pane) {
	state := detect.StateUnknown
	var lastVIdle, lastVBlocker, lastVWorking bool
	var lastRefresh time.Time
	var hasRefresh bool

	var graceUntil time.Time
	var graceActive bool

	var lastScanSeq uint64
	var hasLastScanSeq bool

	// lastCwdSeq is the output count at the last working-directory probe; 0 makes
	// the pane's first output trigger one.
	var lastCwdSeq uint64

	var pending pendingIdle

	// Process-probe throttle state.
	var presence agentPresence
	var lastProcessCheck time.Time
	lastForegroundPgid := noPGID
	var hasProcessProbe bool
	// agentPids are the processes the current agent label was read off, and
	// lastSessionCheck paces the registry lookup that turns them into a
	// conversation id. Both survive across ticks: the process probe below is
	// throttled, so most ticks never re-read the pids.
	var agentPids []int
	var lastSessionCheck time.Time
	// lastSession is the last conversation the registry answered with (kept
	// through empty reads, so a half-written registry file between two ids does
	// not erase what the next id is compared against), lastSessionSeen the last
	// time it was still the answer, and lastSessionOrigin how it began. All three
	// feed detect.AgentSessionOrigin, which runs once per change of id.
	// lastSessionBegan is when the pane entered it (detect.AgentSessionBegan),
	// worked out on the same read.
	var lastSession detect.AgentSession
	var lastSessionSeen time.Time
	var lastSessionOrigin string
	var lastSessionBegan time.Time
	var acquisitionStartedAt time.Time
	var hasAcquisition bool
	// jobExe is the foreground job leader's executable as of the last process
	// probe ("" with no job), and jobArgv the head of its argv, read on the
	// same probe. Kept across ticks for the same reason agentPids is: the
	// probe that reads them is throttled.
	var jobExe string
	var jobArgv []string

	for {
		sleep := detectInterval
		if pending.active() {
			sleep = detectPendingIdleRecheck
		}
		timer := time.NewTimer(sleep)
		select {
		case <-h.closed:
			timer.Stop()
			return
		case <-timer.C:
		}
		if h.getPane(p.id) == nil {
			return // pane closed/removed
		}
		now := time.Now()

		// Working directory: the shell's own cwd, for the shells that never emit
		// OSC 7 (the default zsh/bash setup on both platforms). Skipped entirely
		// once a pane has reported one itself, and gated on new output since the
		// last probe — a `cd` always draws a fresh prompt, and an idle pane costs
		// nothing.
		if !p.oscCwd.Load() {
			if seq := p.detectSeq.Load(); seq != lastCwdSeq {
				lastCwdSeq = seq
				if cwd := detect.ProcessCwd(p.childPid()); cwd != "" && p.setCwdMeta(cwd) {
					h.emit(NewPaneCwd(p.id, cwd))
					h.wakeBranch()
				}
			}
		}

		// Identity: a cheap tcgetpgrp every tick gates the expensive enumeration.
		foregroundPgid := detect.ForegroundPGID(p.ptmx.Fd())
		groupChanged := foregroundGroupChanged(foregroundPgid, lastForegroundPgid)

		// The same probe answers "is a job running": the child is a session
		// leader (pty.Start sets Setsid), so its pgid is its pid, and any
		// other group holding the terminal is something the shell launched.
		// A pane that execs a command instead of a shell reports no job by
		// this test — the orchestrator knows it exec'd one and treats that as
		// busy on its own. noPGID (probe unsupported or failed) reads as no
		// job rather than as a job that never ends.
		jobRunning := foregroundPgid > 0 && foregroundPgid != p.childPid()
		// The job ending is reported on the tick it happens, without waiting
		// for the throttled probe below: the exe it carried is no longer
		// running, and "not busy" must not sit behind a probe that may be
		// seconds away.
		if !jobRunning {
			jobExe, jobArgv = "", nil
			if p.setJobMeta(false, "", nil) {
				h.emit(NewPaneJob(p.id, false, "", nil))
			}
		}

		var acquisitionAge time.Duration
		if hasAcquisition {
			acquisitionAge = now.Sub(acquisitionStartedAt)
			if acquisitionAge > processAcquisitionWindow {
				hasAcquisition = false // window elapsed; stop fast-probing
			}
		}

		agentChanged := false
		if shouldProbeForegroundJob(processProbeInput{
			currentAgentPresent: presence.currentAgent() != "",
			foregroundPgid:      foregroundPgid,
			lastForegroundPgid:  lastForegroundPgid,
			hasProcessProbe:     hasProcessProbe,
			hasAcquisition:      hasAcquisition,
			acquisitionAge:      acquisitionAge,
			elapsedSinceCheck:   now.Sub(lastProcessCheck),
		}) {
			lastProcessCheck = now
			hadProcessProbe := hasProcessProbe
			hasProcessProbe = true
			prevAgent := presence.currentAgent()
			probed, probedPids := detect.ForegroundAgentPIDs(p.ptmx.Fd())
			changed := presence.observeProcessProbe(probed)
			agentPids = probedPids
			lastForegroundPgid = foregroundPgid
			if presence.currentAgent() != "" {
				hasAcquisition = false // identified — no need to keep acquiring
			} else if hadProcessProbe && groupChanged {
				// Unidentified group change: open an acquisition window so a
				// still-starting agent is caught quickly.
				acquisitionStartedAt = now
				hasAcquisition = true
			}
			if changed {
				agentChanged = prevAgent != presence.currentAgent()
			}
			// Which program the job is, read off the group leader (its pid IS
			// the pgid). Read here, under the probe's throttle, rather than on
			// every tick: a group change always forces a probe, and a group
			// no agent was found in opens the acquisition window, whose fast
			// re-probes repeat the read for the next few seconds. That
			// repetition is what corrects a read that landed between the
			// shell's fork and the child's exec — the leader briefly still
			// runs the shell's image — without a dedicated retry.
			//
			// argv rides along for a job that is a script (the exe is then
			// its interpreter); the same mid-fork correction applies to it.
			if jobRunning {
				jobExe = detect.ProcessExe(foregroundPgid)
				jobArgv = jobArgvHead(detect.ProcessArgs(foregroundPgid))
			}
		}
		// A running job is reported after the probe, so the first report of
		// a new job already names its program when the probe could read it.
		// A job whose group changed ran the probe this tick (group changes
		// always do), so jobExe is never a previous job's.
		if jobRunning && p.setJobMeta(true, jobExe, jobArgv) {
			h.emit(NewPaneJob(p.id, true, jobExe, jobArgv))
		}

		agent := presence.currentAgent()

		// Which conversation this agent is in. Re-resolved on a cadence rather
		// than only on change, because the pid is stable across a conversation
		// boundary: `/clear` and a resume start a new session inside the running
		// process, and only a re-read of its registry entry shows that. The read
		// is one small file, and only for agents that keep such a registry — every
		// other label costs a map lookup (detect.AgentSessionID).
		//
		// An agent that has just left (agent == "") resolves to "", which retracts
		// the session so nothing downstream keeps reading a history the pane no
		// longer has.
		if agentChanged || now.Sub(lastSessionCheck) >= agentSessionInterval {
			lastSessionCheck = now
			sess := detect.AgentSessionOf(agent, agentPids)
			// How the conversation began is worked out on the read that first
			// sees its id, against the previous one: same pid → it began inside
			// the running agent (/clear or /resume), new pid → a launch. Later
			// reads of the same id reuse the answer rather than re-reading the
			// transcript every few seconds.
			switch {
			case sess.ID == "":
				// No answer this read — keep lastSession for the comparison.
			case sess.ID == lastSession.ID && sess.PID == lastSession.PID:
				lastSessionSeen = now
			default:
				lastSessionOrigin = detect.AgentSessionOrigin(agent, sess, lastSession, lastSessionSeen)
				lastSessionBegan = detect.AgentSessionBegan(sess, lastSession, now)
				lastSession, lastSessionSeen = sess, now
			}
			origin, began := "", time.Time{}
			if sess.ID != "" {
				origin, began = lastSessionOrigin, lastSessionBegan
			}
			if p.setAgentSessionMeta(agent, sess.ID, origin, began) {
				h.emit(NewPaneAgentSession(p.id, agent, sess.ID, origin, began))
			}
		}

		if agentChanged {
			pending.clear()
			hasLastScanSeq = false
			hasRefresh = false
			lastVIdle, lastVBlocker, lastVWorking = false, false, false
			p.progress.Store(nil) // don't let a new agent inherit the previous progress
			if agent != "" {
				// New agent acquired: publish Idle and hold for the startup grace
				// window so startup paint doesn't register as Working.
				graceUntil = now.Add(detectStartupGrace)
				graceActive = true
				state = detect.StateIdle
				lastVIdle = true
				p.setAgentMeta(agent, string(detect.StateIdle), false, false)
				h.emit(NewPaneAgent(p.id, agent, string(detect.StateIdle), false, false))
			} else {
				// Agent gone: report the pane back to a plain shell.
				graceActive = false
				state = detect.StateUnknown
				p.setAgentMeta("", string(detect.StateUnknown), false, false)
				h.emit(NewPaneAgent(p.id, "", string(detect.StateUnknown), false, false))
			}
			continue
		}

		if agent == "" {
			continue // plain shell: nothing to classify
		}

		// Startup grace: keep the held Idle until the window elapses.
		if graceActive {
			if now.Before(graceUntil) {
				pending.clear()
				continue
			}
			graceActive = false
			hasLastScanSeq = false
			pending.clear()
			continue
		}

		// Content-skip: while idle with no new PTY bytes, skip the screen scan.
		currentSeq := p.detectSeq.Load()
		if shouldSkipIdleScreenScan(state, true, pending.active(), false, false, currentSeq, lastScanSeq, hasLastScanSeq) {
			continue
		}

		screen, title := h.paneScreenAndTitle(p)
		lastScanSeq = currentSeq
		hasLastScanSeq = true

		progress := ""
		if pp := p.progress.Load(); pp != nil {
			progress = *pp
		}
		d := detect.Detect(agent, detect.Input{Screen: screen, OscTitle: title, OscProgress: progress})
		if d.SkipStateUpdate {
			pending.clear()
			continue // e.g. transcript viewer / model picker — keep last reported state
		}

		prev := publishState{state: state, visibleIdle: lastVIdle, visibleBlocker: lastVBlocker, visibleWorking: lastVWorking}
		next := publishState{state: d.State, visibleIdle: d.VisibleIdle, visibleBlocker: d.VisibleBlocker, visibleWorking: d.VisibleWorking}

		refreshDue := stableVisibleSignalRefreshDue(prev, next, lastRefresh, hasRefresh, now)
		if !decideDetectionTransition(prev, next, false, false, refreshDue, now, &pending) {
			continue
		}

		state = next.state
		lastVIdle, lastVBlocker, lastVWorking = next.visibleIdle, next.visibleBlocker, next.visibleWorking
		if next.visibleBlocker || next.visibleWorking {
			lastRefresh = now
			hasRefresh = true
		} else {
			hasRefresh = false
		}
		p.setAgentMeta(agent, string(next.state), next.visibleBlocker, next.visibleWorking)
		h.emit(NewPaneAgent(p.id, agent, string(next.state), next.visibleBlocker, next.visibleWorking))
	}
}

// paneScreenAndTitle snapshots the pane's screen (rows joined by '\n', trailing
// blanks trimmed) and OSC title for detection — all under emuMu.
func (h *Host) paneScreenAndTitle(p *pane) (screen, title string) {
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	if p.closed {
		return "", ""
	}
	if t, err := p.emu.Title(); err == nil {
		title = t
	}
	snap, err := p.emu.Snapshot()
	if err != nil {
		return "", title
	}
	rows := make([]string, len(snap.Cells))
	for i, row := range snap.Cells {
		var b strings.Builder
		for _, cell := range row {
			if cell.Rune == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell.Rune)
			}
		}
		rows[i] = strings.TrimRight(b.String(), " ")
	}
	return strings.Join(rows, "\n"), title
}

func (h *Host) feed(p *pane, b []byte) {
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	if p.closed {
		return
	}
	_, _ = p.emu.Write(b)
}

// emitFrame snapshots the pane, diffs it against the last frame sent, and
// emits the diff. Nothing is emitted for a closed pane, nor when the diff is
// empty (FrameBuilder.Diff); sent reports whether a frame went out.
//
// Only the snapshot happens under emuMu. The diff is built from the snapshot,
// which is an immutable copy, after the emulator is released — so readPump,
// which needs emuMu to feed the emulator the pane's output, waits for the
// snapshot and not for the diff (see frameMu for what keeps the order).
func (h *Host) emitFrame(p *pane) (sent bool, err error) {
	sent, _, err = h.emitFrameUnless(p, nil)
	return sent, err
}

// emitFrameUnless is emitFrame with a last look before the snapshot: when hold
// says so, nothing is taken and held is true. hold runs under emuMu, in the
// same critical section as the snapshot, because readPump may feed the
// emulator the start of a new frame at any moment it is not held. A nil hold
// never holds.
func (h *Host) emitFrameUnless(p *pane, hold func() bool) (sent, held bool, err error) {
	p.frameMu.Lock()
	defer p.frameMu.Unlock()
	p.emuMu.Lock()
	if p.closed {
		p.emuMu.Unlock()
		return false, false, nil
	}
	if hold != nil && hold() {
		p.emuMu.Unlock()
		return false, true, nil
	}
	snap, err := p.emu.Snapshot()
	p.emuMu.Unlock()
	if err != nil {
		return false, false, err
	}
	// A client that keeps its own grid is sent only what changed. For a
	// one-character echo on a 200×50 pane that is ~100 bytes instead of the
	// ~850 KB a dense diff spells out, cell by skipped cell. One that can also
	// scroll it is sent scrolling output as a shift, so a line of `cat` costs
	// a line, not the whole grid.
	f := p.frames.Diff(snap, h.sparseFrames.Load(), h.shiftFrames.Load())
	if f == nil {
		return false, false, nil
	}
	h.emit(NewPaneFrame(p.id, f))
	return true, false, nil
}

func (h *Host) resizePane(c Resize) error {
	p := h.getPane(c.PaneID)
	if p == nil {
		return errors.New(ErrNoSuchPane)
	}
	p.ptyMu.Lock()
	err := pty.Setsize(p.ptmx, winsize(c.Cols, c.Rows, c.CellWidthPx, c.CellHeightPx))
	p.ptyMu.Unlock()
	if err != nil {
		return fmt.Errorf("pty resize: %w", err)
	}

	p.emuMu.Lock()
	if !p.closed {
		p.cols.Store(uint32(c.Cols))
		err = p.emu.Resize(c.Cols, c.Rows, c.CellWidthPx, c.CellHeightPx)
	}
	p.emuMu.Unlock()
	if err != nil {
		return fmt.Errorf("emulator resize: %w", err)
	}
	p.dirty.Store(true) // dimensions changed ⇒ next frame is full
	return nil
}

func (h *Host) scrollPane(c ScrollViewport) error {
	p := h.getPane(c.PaneID)
	if p == nil {
		return errors.New(ErrNoSuchPane)
	}
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	if p.closed {
		return nil
	}
	if err := p.emu.Scroll(int(c.Delta)); err != nil {
		return fmt.Errorf("scroll: %w", err)
	}
	p.dirty.Store(true) // viewport moved ⇒ emit a frame at the new position
	return nil
}

// requestSelection extracts the text of the selection bounded by the request's
// endpoints and replies with a pane_selection event (always, so the caller gets a
// definite response). The emulator resolves the screen-buffer coordinates to text
// under emuMu.
func (h *Host) requestSelection(c RequestSelection) error {
	p := h.getPane(c.PaneID)
	if p == nil {
		return errors.New(ErrNoSuchPane)
	}
	anchor := terminal.SelectionEndpoint{Row: c.Anchor.Row, Col: c.Anchor.Col}
	cursor := terminal.SelectionEndpoint{Row: c.Cursor.Row, Col: c.Cursor.Col}

	p.emuMu.Lock()
	var (
		text string
		err  error
	)
	if !p.closed {
		text, err = p.emu.FormatSelection(anchor, cursor, c.Rectangle)
	}
	p.emuMu.Unlock()
	if err != nil {
		return fmt.Errorf("format selection: %w", err)
	}
	h.emit(NewPaneSelection(c.PaneID, text))
	return nil
}

// requestText extracts buffer text for a pane and replies with a pane_text event
// (always, so the caller gets a definite response). Reads under emuMu.
//
// The text is fitted to a frame first (fitTextReply): a reply too big to encode
// would cost the client its whole connection (see emit), over one pane's
// colours. The lock is taken per attempt, not around them all, so the pane's
// output waits for one extraction at a time; each attempt is complete in itself,
// so output landing between two of them does no harm.
func (h *Host) requestText(c RequestText) error {
	p := h.getPane(c.PaneID)
	if p == nil {
		return errors.New(ErrNoSuchPane)
	}
	scope := terminal.TextScope(c.Scope)
	text, kept, err := fitTextReply(int(c.Lines), func(lines int) (string, int, error) {
		p.emuMu.Lock()
		defer p.emuMu.Unlock()
		if p.closed {
			return "", 0, nil
		}
		text, err := p.emu.ExtractText(scope, lines, c.Ansi, c.Unwrap)
		if err != nil || scope == terminal.TextVisible {
			return text, 0, err // the viewport is all or nothing: lines does not apply
		}
		m, err := p.emu.ScrollMetrics()
		return text, m.MaxOffsetFromBottom + m.ViewportRows, err
	})
	if err != nil {
		return fmt.Errorf("extract text: %w", err)
	}
	// Said once per pane: the history sweep asks again every minute, and a pane
	// that does not fit now will not fit then either.
	if kept >= 0 && p.textCut.CompareAndSwap(false, true) {
		dlog.Warnf("cathost: pane %d has more styled text than fits one reply; sending its last %d rows", p.id, kept)
	}
	h.emit(NewPaneText(c.PaneID, text))
	return nil
}

func (h *Host) flushDirty() {
	// Dirty flags survive a skipped tick, so holding back loses nothing.
	if h.clientBacklogged() {
		return
	}
	h.mu.Lock()
	ps := make([]*pane, 0, len(h.panes))
	for _, p := range h.panes {
		ps = append(ps, p)
	}
	h.mu.Unlock()

	// Read once per tick: a gate that changes mid-sweep takes effect on the
	// next one, which is 16 ms away and no different from arriving then.
	gate := h.frameGate()
	now := time.Now()
	for _, p := range ps {
		if gate != nil && !gate[p.id] {
			h.flushGated(p, now)
			continue
		}
		if p.dirty.Swap(false) {
			sent, held, err := h.emitFrameUnless(p, func() bool {
				modes, err := p.emu.InputModes()
				return err == nil && p.holdFrame(modes.SynchronizedOutput, now, h.SyncHoldMax)
			})
			if err != nil {
				h.emit(NewError(p.id, err.Error()))
				continue
			}
			if held {
				// Still dirty: the frame goes out when the program completes it,
				// or when the hold runs out (synchold.go).
				p.dirty.Store(true)
				continue
			}
			if !sent {
				// Output that changed nothing on screen can still have changed
				// what is behind it (scrollback that was already full scrolls
				// identically), and a frame was all the client had to go on
				// for that. So the pane is reported active, throttled, as a
				// gated pane is.
				p.activityDue = true
			}
			// Input modes can only change as a result of program output, so a
			// pane that just produced output is exactly when to re-check them.
			h.emitModeChanges(p)
		}
		// Every tick, not only dirty ones: a report held back by the throttle
		// goes out when the interval ends, whether or not more output came.
		h.reportActivity(p, now)
	}
}

// emitModeChanges re-reads the pane's input modes and emits pane_modes if they
// changed since the last report (or on the first observation).
func (h *Host) emitModeChanges(p *pane) {
	p.emuMu.Lock()
	if p.closed {
		p.emuMu.Unlock()
		return
	}
	modes, err := p.emu.InputModes()
	p.emuMu.Unlock()
	if err != nil {
		return
	}
	modes.ModifyOtherKeys = p.modifyOtherKeys.Load()
	if p.hasModes && modes == p.lastModes {
		return
	}
	p.lastModes = modes
	p.hasModes = true
	h.emit(NewPaneModes(p.id, modes))
}

func (h *Host) closePane(p *pane) {
	p.emuMu.Lock()
	if p.closed {
		p.emuMu.Unlock()
		return
	}
	p.closed = true
	// Before the emulator goes: its Close does not free the tracked references
	// a block holds, and nothing else will.
	p.closeBlocks()
	p.emu.Close()
	p.emuMu.Unlock()

	// Queue first, then the PTY: closing the queue drops pending input and
	// releases an idle inputPump, and closing the PTY fails a write it is
	// blocked in, so the pump exits either way.
	p.input.close()
	_ = p.ptmx.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (h *Host) shutdownAll() {
	h.mu.Lock()
	ps := make([]*pane, 0, len(h.panes))
	for _, p := range h.panes {
		ps = append(ps, p)
	}
	h.panes = make(map[uint32]*pane)
	h.mu.Unlock()
	for _, p := range ps {
		h.closePane(p)
	}
}

func (h *Host) getPane(id uint32) *pane {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.panes[id]
}

func (h *Host) removePane(id uint32) *pane {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.panes[id]
	delete(h.panes, id)
	return p
}

// emit routes an event to the currently-attached client, and never blocks.
//
// When no client is attached (box == nil) the event is dropped: panes keep
// running and the next client gets a full resync, so a dropped frame/cwd/title
// costs nothing. An emit that races a detach finds the old outbox closed and is
// dropped the same way.
//
// The event is encoded here, on the emitter's goroutine, rather than on the
// writer's: the bytes are then fixed at the moment of the emit, whatever the
// emitter goes on to do with the value, and the budget can count real bytes.
//
// Two ways the client is dropped rather than served:
//   - the backlog passes the budget. A peer that far behind has stopped
//     reading; keeping its connection would only grow the queue.
//   - an event cannot be encoded (a frame over MaxFrameSize). Silently skipping
//     it would leave the client's screen diverged from the pane with nothing to
//     correct it, while a reconnect starts from a full resync.
func (h *Host) emit(ev any) {
	h.connMu.Lock()
	box, cancel := h.box, h.sessCancel
	h.connMu.Unlock()
	if box == nil {
		return
	}
	if _, end := ev.(endSession); end {
		// The refused-hello sentinel: let the writer flush what is queued (the
		// welcome that says why), and end the session when it has.
		box.CloseWhenDrained()
		return
	}
	frame, err := EncodeMessage(ev)
	if err != nil {
		dlog.Errorf("cathost: dropping the client: %v", err)
		box.Close()
		cancel()
		return
	}
	if errors.Is(box.Push(frame), ErrOutboxFull) {
		dlog.Warnf("cathost: client is more than %d MiB behind on reads — dropping it (panes preserved)",
			box.Budget()>>20)
		box.Close()
		cancel()
	}
}

// flushBackpressure is the backlog, in bytes, above which the flusher skips a
// tick instead of taking frames.
//
// Frames are the one kind of output that can wait without losing anything: a
// pane that stays dirty is simply diffed against its last-taken snapshot on the
// next tick, so ten skipped ticks cost one larger frame, not ten stale ones.
// Holding them back is what the blocking channel used to do implicitly — a slow
// but live client (a remote catway on a thin link) got fewer, fresher frames —
// and without it a slow link would queue stale screens up to the budget and be
// dropped. 1 MiB is several full-screen frames of headroom, far above anything
// a local socket accumulates, and far below the budget.
const flushBackpressure = 1 << 20

// clientBacklogged reports whether the attached client is behind enough that
// the flusher should hold frames back (see flushBackpressure).
func (h *Host) clientBacklogged() bool {
	h.connMu.Lock()
	box := h.box
	h.connMu.Unlock()
	return box != nil && box.Queued() > flushBackpressure
}

// --- working directory + branch -------------------------------------------

// resolveSpawnCwd decides where a new pane actually starts, and what to say
// when that is not what was asked for.
//
// An empty request means "wherever the daemon lives" and is left alone. A
// request that names a directory this machine does not have (or that is not a
// directory at all) degrades to $HOME rather than killing the pane: the caller
// is frequently on another machine, and a path that exists only there is a
// routine outcome of splitting a pane or restoring a session across hosts, not
// an error worth a dead terminal over. The note is the whole reason the
// fallback is safe — a pane that silently started somewhere else would leave
// the next command running in the wrong tree.
func (h *Host) resolveSpawnCwd(want string) (cwd, note string) {
	if want == "" {
		return "", ""
	}
	if fi, err := os.Stat(want); err == nil && fi.IsDir() {
		return want, ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		// No home either: fall back to the daemon's own directory (cmd.Dir
		// unset), which is always somewhere real.
		return "", fmt.Sprintf("%s is not a directory on this host — started in the daemon's working directory instead", want)
	}
	return home, fmt.Sprintf("%s is not a directory on this host — started in %s instead", want, home)
}

// wakeBranch nudges the branch pump to resolve now rather than at its next
// sweep. Non-blocking by design: the pump re-reads every pane when it runs, so
// a nudge arriving while one is already queued is redundant, and dropping it
// must never stall the read pump that sent it.
func (h *Host) wakeBranch() {
	select {
	case h.branchWake <- struct{}{}:
	default:
	}
}

// branchPump keeps every pane's branch label current: on a nudge (a pane just
// moved) and on a timer (someone ran `git checkout` in a pane that never moved,
// which emits nothing at all).
//
// It runs daemon-side because the pane's cwd is a path on *this* filesystem.
// For a pane on another machine the orchestrator cannot resolve it — at best it
// finds nothing, at worst a same-named checkout of its own sitting on a
// different branch — so the answer has to be computed where the directory is
// and shipped as an event.
func (h *Host) branchPump(ctx context.Context) {
	t := time.NewTicker(branchSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.closed:
			return
		case <-h.branchWake:
		case <-t.C:
		}
		h.sweepBranches()
	}
}

// sweepBranches resolves and emits the branch of every pane that is due. The
// reads (two syscalls per pane, no process) happen on this goroutine rather
// than a pane's read pump, so a slow filesystem — a network mount is the case
// that matters — delays a label instead of the terminal output behind it.
func (h *Host) sweepBranches() {
	h.mu.Lock()
	ps := make([]*pane, 0, len(h.panes))
	for _, p := range h.panes {
		ps = append(ps, p)
	}
	h.mu.Unlock()

	for _, p := range ps {
		now := time.Now()
		cwd, ok := p.branchDue(now)
		if !ok {
			continue
		}
		branch := gitbranch.Resolve(cwd)
		if p.setBranchMeta(cwd, branch, now) {
			h.emit(NewPaneBranch(p.id, branch))
		}
	}
}

func defaultShell() string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/sh"
}

func buildEnv(extra map[string]string) []string {
	env := append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
