// Package orchestration defines the Phase B Go↔Rust seam: Rust orchestrates
// (workspace/pane tree, layout, detection, session, compositing) and Go is the
// terminal backend (PTY + VT emulation per pane). Rust sends commands
// (create/input/resize/close); Go sends events (pane frames, exit).
//
// This file is the wire contract and is pure Go (no CGO), so it compiles and is
// testable without the libghostty toolchain. The Host that actually runs panes
// lives in host.go behind the `ghostty` build tag.
//
// See ai_docs/phase-b-orchestration-seam.md for the full design.
package orchestration

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/rohanthewiz/cats/internal/filexfer"
	"github.com/rohanthewiz/cats/internal/gitsync"
	"github.com/rohanthewiz/cats/internal/hostmeter"
	"github.com/rohanthewiz/cats/internal/pathpick"
	"github.com/rohanthewiz/cats/internal/terminal"
	"github.com/rohanthewiz/cats/internal/worktree"
)

// ProtocolVersion is bumped on any breaking change to the message shapes. v2
// added the raw pane-output stream (set_output_stream command + pane_output
// event) that pane.wait_for_output matches against, so a v1 daemon can't serve a
// v2 orchestrator's waits — the handshake rejects the mismatch rather than
// silently degrading (an old daemon would ignore set_output_stream and never
// stream, so waits would miss all post-registration output).
//
// v3 is the remote-host version: an authenticating hello (Hello.Token), a cwd
// fallback so a directory that exists only on the orchestrator's machine no
// longer yields a dead pane, and host-side branch resolution (pane_branch) —
// which is the only way a pane on another machine can carry a branch at all,
// since its cwd names a directory on *that* filesystem.
const ProtocolVersion = 3

// MinProtocolVersion is the oldest peer version this build still talks to.
//
// Exact-equality handshakes were affordable while both ends shipped in the same
// binary drop; they stop being affordable the moment a cathost lives on another
// machine, where "upgrade both at once" means an ssh session per host. Every v3
// addition is additive — a v2 peer ignores an unknown hello field and an unknown
// event type — so the two versions genuinely interoperate, with the v3-only
// behaviour (host-side branches) simply not happening.
const MinProtocolVersion = 2

// NegotiateVersion picks the version a session runs at: the newest both ends
// speak, or 0 when the peer's version is outside the supported range (the
// caller rejects the handshake).
//
// The daemon answers a hello with the *negotiated* version rather than its own,
// so an older orchestrator — which demands exact equality, because that is what
// every build before v3 did — still recognises a newer daemon's welcome. Without
// that, shipping v3 would break every not-yet-upgraded catway on contact.
func NegotiateVersion(peer int) int {
	if peer < MinProtocolVersion || peer > ProtocolVersion {
		return 0
	}
	return peer
}

// MaxFrameSize caps a single length-prefixed frame. A host frame is one pane
// (smaller than a full composited UI); 8 MiB leaves headroom for large grids.
const MaxFrameSize = 8 * 1024 * 1024

// MessageType is the JSON "type" discriminator.
type MessageType string

const (
	// Rust → Go (commands).
	MsgHello            MessageType = "hello"
	MsgCreatePane       MessageType = "create_pane"
	MsgInput            MessageType = "input"
	MsgResize           MessageType = "resize"
	MsgClosePane        MessageType = "close_pane"
	MsgScrollViewport   MessageType = "scroll_viewport"
	MsgRequestSelection MessageType = "request_selection"
	MsgRequestText      MessageType = "request_text"
	MsgRequestResync    MessageType = "request_resync"
	MsgSetOutputStream  MessageType = "set_output_stream"
	MsgShutdown         MessageType = "shutdown"
	MsgPing             MessageType = "ping"
	MsgRequestHostStats MessageType = "request_host_stats"
	// MsgRequestCommandMarks turns the shell-integration scanner on or off for
	// this connection. Off by default and per connection, not per pane: the
	// scanner is one more pass over every pane's output bytes, and a session
	// that keeps no ledger should not pay for it.
	MsgRequestCommandMarks MessageType = "request_command_marks"
	// MsgRequestBlock asks for one recorded command's block: where its output
	// is now, and optionally its text.
	MsgRequestBlock    MessageType = "request_block"
	MsgRequestListDir  MessageType = "request_list_dir"
	MsgRequestWorktree MessageType = "request_worktree"
	// MsgRequestGitSync asks whether a checkout on the daemon's own machine is
	// level with its remote. Its own request rather than a field on anything
	// existing because it is addressed to a DIRECTORY, not to a pane: a
	// workspace's sync state is a fact about the project, and it has to be
	// answerable for a workspace that is asleep and has no pane at all.
	MsgRequestGitSync MessageType = "request_git_sync"
	// MsgRequestFile asks for one file operation on the daemon's own disk —
	// stat, a ranged read, a ranged write.
	MsgRequestFile MessageType = "request_file"
	// MsgRequestImage asks for the pixels of a picture a frame placed
	// (Frame.Images); see RequestImage.
	MsgRequestImage MessageType = "request_image"
	// MsgSetFramePanes names the panes the client wants frames for; see
	// FeatureFrameGate.
	MsgSetFramePanes MessageType = "set_frame_panes"
	MsgHookReply     MessageType = "hook_reply"
	MsgControlReply  MessageType = "control_reply"

	// Go → Rust (events).
	MsgWelcome    MessageType = "welcome"
	MsgPaneFrame  MessageType = "pane_frame"
	MsgPaneOutput MessageType = "pane_output"
	MsgPaneCwd    MessageType = "pane_cwd"
	MsgPaneAgent  MessageType = "pane_agent"
	// MsgPaneAgentSession names the conversation behind the detected agent.
	MsgPaneAgentSession MessageType = "pane_agent_session"
	// MsgPaneJob reports whether the pane's shell has a foreground job.
	MsgPaneJob        MessageType = "pane_job"
	MsgPaneClipboard  MessageType = "pane_clipboard"
	MsgPaneTitle      MessageType = "pane_title"
	MsgPaneSelection  MessageType = "pane_selection"
	MsgPaneText       MessageType = "pane_text"
	MsgPaneModes      MessageType = "pane_modes"
	MsgPaneBranch     MessageType = "pane_branch"
	MsgPaneExited     MessageType = "pane_exited"
	MsgPong           MessageType = "pong"
	MsgHostStats      MessageType = "host_stats"
	MsgCommandStart   MessageType = "command_start"
	MsgCommandEnd     MessageType = "command_end"
	MsgBlockResult    MessageType = "block_result"
	MsgDirListing     MessageType = "dir_listing"
	MsgWorktreeResult MessageType = "worktree_result"
	MsgGitSyncResult  MessageType = "git_sync_result"
	MsgFileResult     MessageType = "file_result"
	MsgImageData      MessageType = "image_data"
	// MsgPaneActivity says a pane outside the frame gate produced output.
	MsgPaneActivity MessageType = "pane_activity"
	MsgHookReport   MessageType = "hook_report"
	MsgControlOpen  MessageType = "control_open"
	MsgControlData  MessageType = "control_data"
	MsgControlClose MessageType = "control_close"
	MsgError        MessageType = "error"
)

// --- Capabilities ------------------------------------------------------------
//
// Feature strings are how a client learns what a daemon can do beyond the
// version it negotiated, and they exist because the version ladder cannot carry
// an additive message safely in this direction.
//
// The problem is concrete: NegotiateVersion refuses a peer NEWER than this
// build, so a catway that bumped ProtocolVersion to announce one new request
// would be rejected outright by every already-deployed daemon one version
// behind — the exact fleet the range was widened for. And a request a daemon
// does not know is not silently ignored either: dispatch answers it with an
// "unknown message type" error event, which surfaces as a toast in somebody's
// browser.
//
// So a daemon lists what it can answer in its welcome, and a client sends a
// request only when it appears there. An empty list (every daemon built before
// this) means "the base protocol only", which is exactly right.
const (
	// FeaturePing: the daemon answers MsgPing with MsgPong. Carries the roster's
	// per-host latency, and doubles as liveness — a TCP connection to a machine
	// that slept stays "connected" until something is written to it.
	FeaturePing = "ping"
	// FeatureHostStats: the daemon can measure the machine it runs on and push
	// MsgHostStats on a subscription (MsgRequestHostStats). It is the only way a
	// pane's memory and disk pressure can be shown for a machine that is not
	// this one.
	FeatureHostStats = "host_stats"
	// FeatureListDir: the daemon can list a directory on its own filesystem
	// (MsgRequestListDir → MsgDirListing). It is what lets the start-path picker
	// complete a path for a pane on another machine, instead of being switched
	// off with an apology.
	FeatureListDir = "list_dir"
	// FeatureWorktree: the daemon can run the git-worktree operations on its own
	// machine (MsgRequestWorktree → MsgWorktreeResult). git is a subprocess acting
	// on a filesystem, so a checkout behind a pane on another box can only be
	// listed, created or removed by that box.
	FeatureWorktree = "worktree"
	// FeatureGitSync: the daemon can answer "is this checkout level with its
	// remote" for a directory on its own filesystem (MsgRequestGitSync →
	// MsgGitSyncResult). It is the only way a workspace on another machine can
	// carry a sync state at all, for the reason host-side branch resolution
	// exists: the workspace's path names a directory on THAT filesystem, and a
	// monorepo checked out at the same place on both boxes would otherwise
	// produce a plausible and completely wrong answer here.
	FeatureGitSync = "git_sync"
	// FeatureGitHead: the daemon's git_sync_result also carries the state of the
	// branch that is checked out (gitsync.Status.Head), and not the trunk's
	// alone.
	//
	// The field is additive and an old daemon simply leaves it out, so nothing
	// would break without this name. What it buys is the daemon that matters
	// most, the local one: a persistent cathost outlives many catway upgrades,
	// since replacing it ends every shell it holds, and a client that can see
	// the answer will be half missing can work it out in its own process
	// instead of waiting for that restart. "No Head in the reply" could not
	// serve, because that is also what a checkout sitting on its trunk sends.
	FeatureGitHead = "git_head"
	// FeatureHookRelay: the daemon runs a hook-report socket on its own machine
	// and relays what arrives there to the client (MsgHookReport →
	// MsgHookReply). Advertised as a name AND as a path — Welcome.HookSocket is
	// what a client actually needs, since the value has to be injected into
	// every pane's environment — but the name is here so a client can reason
	// about the capability without special-casing an empty string.
	FeatureHookRelay = "hook_relay"
	// FeatureControlRelay: the daemon runs a control-API socket on its own
	// machine and relays it to the client, so in-pane tooling (catctl,
	// cats-todo, plugin binaries) on that machine can drive the session.
	//
	// Advertising it is not permission. The client decides per host whether to
	// accept anything from that socket — see config.Host.ControlRelay — because
	// the control API can drive every pane on every host, and the machine
	// offering the relay is exactly the one that should not get to make that
	// call.
	FeatureControlRelay = "control_relay"
	// FeatureCommandLedger: the daemon can read OSC 133 shell-integration marks
	// out of a pane's output and report each command as MsgCommandStart /
	// MsgCommandEnd, on a subscription (MsgRequestCommandMarks) — and can answer
	// MsgRequestBlock for where a recorded command's output is now.
	//
	// It is the daemon's job for the reason every other per-pane reading is: the
	// marks are in that pane's byte stream, which is on that machine. It also
	// means the DURATION is measured where the command ran, rather than
	// including a network hop whose size varies with the wifi.
	FeatureCommandLedger = "command_ledger"
	// FeatureFileTransfer: the daemon can stat, read and write files on its own
	// filesystem (MsgRequestFile → MsgFileResult), which is what carries
	// file.get / file.put / file.stat to a pane on another machine.
	//
	// It is one capability for all three because they are one primitive with an
	// op field (filexfer.OpRequest), and because a daemon that could read but
	// not write would be a state no build produces and every client would then
	// have to handle.
	//
	// Advertising it is not a new privilege. Anything holding this seam already
	// spawns arbitrary processes on this machine (create_pane takes a command
	// and an argv), so a peer that can read a file could already read it by
	// running cat in a pane and asking for the pane's text. What changes is that
	// it no longer has to, which is the difference between a feature and a
	// workaround — see the plan's decision 2 for the same argument one layer up.
	FeatureFileTransfer = "file_transfer"
	// FeatureFrameGate: the daemon takes frames only for the panes the client
	// names (MsgSetFramePanes) and reports the rest with a rate-limited
	// MsgPaneActivity instead.
	//
	// Without it every dirty pane is snapshotted, diffed, encoded, shipped and
	// decoded every flush tick, and the client throws the frame away when no
	// window is showing the pane — an agent streaming in a background tab cost
	// as much as one on screen. The client already asks for a full frame
	// (MsgRequestResync) when a pane comes into view, so nothing is lost by not
	// sending the ones in between.
	//
	// Opt-in per session: until the client sends the list, every pane streams,
	// which is what an older client (and a probe) expects.
	FeatureFrameGate = "frame_gate"
	// FeatureImages: the daemon draws Kitty graphics. Its frames list the
	// pictures on screen (Frame.Images), and it answers MsgRequestImage with one's
	// pixels. It also means it puts Create/Resize's cell size to use, which a
	// daemon without it accepts and ignores.
	FeatureImages = "images"
)

// --- Commands (Rust → Go) ---------------------------------------------------

type Hello struct {
	Type            MessageType `json:"type"`
	ProtocolVersion int         `json:"protocol_version"`
	// Token authenticates the orchestrator to a cathost started with
	// -token-file. Empty when the daemon requires none, which is every unix
	// socket session: filesystem permissions on the socket are the auth there,
	// and a token would add a secret to manage for no gain. A v2 daemon ignores
	// this field, so sending it costs nothing.
	Token string `json:"token,omitempty"`
	// Features lists what the CLIENT can accept beyond the base protocol — the
	// mirror of Welcome.Features, for the direction that one cannot carry: a
	// daemon changing the shape of what it SENDS has to know the receiver can
	// read it before the first byte goes out. An unknown hello field is ignored
	// by every daemon version, so an older daemon simply never hears it and
	// keeps sending the base shapes; a client that sends nothing (every build
	// before this, tests, probes) gets the base shapes from a newer daemon.
	Features []string `json:"features,omitempty"`
}

// Client features (Hello.Features).
const (
	// ClientFeatureSparseFrames: the client keeps each pane's grid and can
	// apply a diff frame that carries only the changed cells (Frame.Sparse).
	// Without it a diff frame carries the whole grid with unchanged cells
	// marked Skip — see FrameFromSnapshot for why that density was needed.
	ClientFeatureSparseFrames = "sparse_frames"
	// ClientFeatureShiftFrames: the client can apply a diff frame that first
	// scrolls its grid (Frame.Shift). Only honoured alongside
	// ClientFeatureSparseFrames: a shift is what makes a scrolling screen's
	// diff small, and a dense diff spells out the whole grid anyway.
	ClientFeatureShiftFrames = "shift_frames"
)

// HasFeature reports whether the hello advertised one client feature.
func (c Hello) HasFeature(name string) bool { return slices.Contains(c.Features, name) }

func NewHello() Hello { return Hello{Type: MsgHello, ProtocolVersion: ProtocolVersion} }

// NewHelloWithToken is NewHello for a daemon that requires a bearer token.
func NewHelloWithToken(token string) Hello {
	h := NewHello()
	h.Token = token
	return h
}

type CreatePane struct {
	Type         MessageType       `json:"type"`
	PaneID       uint32            `json:"pane_id"`
	Cols         uint16            `json:"cols"`
	Rows         uint16            `json:"rows"`
	CellWidthPx  uint32            `json:"cell_width_px"`
	CellHeightPx uint32            `json:"cell_height_px"`
	Cwd          string            `json:"cwd,omitempty"`
	Command      string            `json:"command,omitempty"` // empty ⇒ default shell
	Args         []string          `json:"args,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	// InitialHistory is VT-encoded scrollback to seed the emulator with before the
	// child's first output, so a restored session shows its prior history above the
	// freshly spawned shell (the analogue of cats's seed_history_ansi).
	InitialHistory string `json:"initial_history,omitempty"`
}

func NewCreatePane(id uint32, cols, rows uint16) CreatePane {
	return CreatePane{Type: MsgCreatePane, PaneID: id, Cols: cols, Rows: rows}
}

// Input carries raw bytes to write to a pane's PTY. Data marshals as base64.
type Input struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Data   []byte      `json:"data"`
}

func NewInput(id uint32, data []byte) Input {
	return Input{Type: MsgInput, PaneID: id, Data: data}
}

type Resize struct {
	Type         MessageType `json:"type"`
	PaneID       uint32      `json:"pane_id"`
	Cols         uint16      `json:"cols"`
	Rows         uint16      `json:"rows"`
	CellWidthPx  uint32      `json:"cell_width_px"`
	CellHeightPx uint32      `json:"cell_height_px"`
}

func NewResize(id uint32, cols, rows uint16) Resize {
	return Resize{Type: MsgResize, PaneID: id, Cols: cols, Rows: rows}
}

type ClosePane struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
}

func NewClosePane(id uint32) ClosePane { return ClosePane{Type: MsgClosePane, PaneID: id} }

// ScrollViewport scrolls a pane's viewport by Delta lines: negative scrolls up
// into scrollback history, positive scrolls back down toward the live bottom. The
// Go side clamps to the available history, so a large positive Delta is a reliable
// "scroll to bottom". The resulting position is reported back via Frame.Scroll.
type ScrollViewport struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Delta  int32       `json:"delta"`
}

func NewScrollViewport(id uint32, delta int32) ScrollViewport {
	return ScrollViewport{Type: MsgScrollViewport, PaneID: id, Delta: delta}
}

// SelectionPoint is one endpoint of a selection in screen-buffer (absolute)
// coordinates: Row counts from the top of the scrollback buffer (so it is stable
// while the pane scrolls), Col is the 0-based column. This mirrors cats's
// Selection endpoints (row, col), which it tracks in screen-buffer space.
type SelectionPoint struct {
	Row uint32 `json:"row"`
	Col uint16 `json:"col"`
}

// RequestSelection asks the Go side to extract the text of the selection bounded
// by Anchor and Cursor (in screen-buffer coordinates). The orchestrator holds
// selection state and key/mouse handling; the Go daemon owns the emulator that
// can resolve those coordinates to text, so this is a request/response: the Host
// replies with a pane_selection event carrying the formatted text. The two
// endpoints may be in any order (the Host orders them top-left → bottom-right);
// Rectangle selects a block region rather than a linear (reading-order) range.
type RequestSelection struct {
	Type      MessageType    `json:"type"`
	PaneID    uint32         `json:"pane_id"`
	Anchor    SelectionPoint `json:"anchor"`
	Cursor    SelectionPoint `json:"cursor"`
	Rectangle bool           `json:"rectangle,omitempty"`
}

func NewRequestSelection(id uint32, anchor, cursor SelectionPoint, rectangle bool) RequestSelection {
	return RequestSelection{Type: MsgRequestSelection, PaneID: id, Anchor: anchor, Cursor: cursor, Rectangle: rectangle}
}

// RequestText asks the Go side to extract buffer text from a pane (the orchestrator
// holds an unfed local emulator for cathost panes, so it can't read text itself).
// The Host replies with a pane_text event. Scope is terminal.TextScope (0 visible,
// 1 recent); Lines bounds the recent scope (0 = whole buffer); Ansi selects VT vs
// plain; Unwrap rejoins soft-wrapped lines.
type RequestText struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Scope  uint8       `json:"scope"`
	Lines  uint32      `json:"lines,omitempty"`
	Ansi   bool        `json:"ansi,omitempty"`
	Unwrap bool        `json:"unwrap,omitempty"`
}

func NewRequestText(id uint32, scope uint8, lines uint32, ansi, unwrap bool) RequestText {
	return RequestText{Type: MsgRequestText, PaneID: id, Scope: scope, Lines: lines, Ansi: ansi, Unwrap: unwrap}
}

// RequestResync asks the daemon to replay a single pane's current state (full
// frame + modes + cwd + title + agent). A reconnecting client sends this after
// adopting a surviving pane reported in welcome.panes, so the pane repaints
// deterministically regardless of when the client registered it (it doesn't have
// to race the daemon's post-hello replay). Unknown pane IDs are ignored.
type RequestResync struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
}

func NewRequestResync(id uint32) RequestResync {
	return RequestResync{Type: MsgRequestResync, PaneID: id}
}

// SetOutputStream toggles a pane's raw-output stream: while Enabled, the Host
// emits a pane_output event carrying each chunk of raw PTY bytes it reads (on top
// of the usual diffed frames). The orchestrator turns this on for a pane only
// while a pane.wait_for_output waiter is active — matching against the byte stream
// catches fast-scrolling transient output the diffed frames coalesce away, and the
// final pre-exit output (emitted before pane_exited) that a post-exit capture
// can't reach. It is off by default, so a pane with no waiter never pays the
// raw-stream cost.
type SetOutputStream struct {
	Type    MessageType `json:"type"`
	PaneID  uint32      `json:"pane_id"`
	Enabled bool        `json:"enabled"`
}

func NewSetOutputStream(id uint32, enabled bool) SetOutputStream {
	return SetOutputStream{Type: MsgSetOutputStream, PaneID: id, Enabled: enabled}
}

// Shutdown asks a persistent daemon to exit and tear down all panes. The
// orchestrator sends this on a *clean* quit so the daemon doesn't linger; a
// crash or binary handoff instead just drops the connection (the daemon keeps
// its panes alive for the next cats to reconnect and resync).
// Ping asks the daemon for a pong carrying the same ID. The ID is the client's
// to choose and means nothing to the daemon — it exists so a reply can be
// matched to the request that caused it, which is what makes the round trip a
// measurement rather than a guess.
//
// Answered on the daemon's ordinary event queue, deliberately: a pong that
// jumped the queue would measure the network and not the thing the user feels,
// which is how long a keystroke takes to come back as a frame.
type Ping struct {
	Type MessageType `json:"type"`
	ID   uint64      `json:"id"`
}

func NewPing(id uint64) Ping { return Ping{Type: MsgPing, ID: id} }

// RequestHostStats subscribes to the daemon's readings of the machine it runs
// on, one MsgHostStats every IntervalMs. IntervalMs of 0 cancels: the daemon
// stops sampling and sends nothing more.
//
// A subscription rather than a request/reply pair because the expensive part of
// a CPU reading is not the answer, it is *having been measuring* — utilization
// is a rate, so it only exists as a difference between two readings taken an
// interval apart. A daemon nobody has subscribed to therefore samples nothing
// at all, which is the point: a cathost is not a monitoring agent, and starting
// an iostat on every box in the roster for a sidebar section nobody has opened
// would be a poor trade.
//
// The interval is the client's to choose because the client knows who is
// looking. Re-sending it re-paces an existing subscription rather than adding a
// second one — there is one per connection, and the connection is the
// subscription's lifetime.
// RequestListDir asks the daemon to list a directory on ITS filesystem.
//
// Dir is what the user has typed, unexpanded: "~", "$HOME/src" and a relative
// path all have to be resolved by the machine that owns the paths, because "~"
// is the daemon's user's home and "." is a directory only its kernel can
// resolve. Base is the anchor a relative Dir resolves against — the addressed
// pane's live cwd — and "" means the daemon's home directory, which is what a
// picker opened on a host this session has no pane on should start at.
//
// Live carries the client's own set of interesting directories (this session's
// live pane cwds on this host). They are merged behind the frecency ranking
// rather than displacing it, and are stat'ed by the daemon, since only its
// kernel can say whether they are still directories.
//
// PaneID is a correlation handle rather than a subject: the daemon echoes it in
// the reply, and the client matches replies to requests per pane in order, the
// same way request_text and pane_text are matched. It names the pane the picker
// is anchored on.
type RequestListDir struct {
	Type    MessageType `json:"type"`
	PaneID  uint32      `json:"pane_id"`
	Dir     string      `json:"dir,omitempty"`
	Base    string      `json:"base,omitempty"`
	Recents bool        `json:"recents,omitempty"`
	Live    []string    `json:"live,omitempty"`
}

func NewRequestListDir(paneID uint32, dir, base string, recents bool, live []string) RequestListDir {
	return RequestListDir{Type: MsgRequestListDir, PaneID: paneID, Dir: dir, Base: base, Recents: recents, Live: live}
}

// RequestWorktree asks the daemon to run one git-worktree operation on its own
// machine, and WorktreeResult answers it. The payload is the shared
// worktree.OpRequest rather than a wire-local copy: both ends call worktree.Do
// with it, and a request shape that only one end defined would be a second
// implementation of the operation waiting to happen.
//
// ID is an explicit correlation handle, and unlike the pane-keyed round trips
// it cannot be replaced by FIFO order. Those are answered from the daemon's
// event queue in the order they arrive; a worktree op runs git off the dispatch
// goroutine and takes as long as a checkout takes, so a list issued after an
// add can — and should — come back first.
type RequestWorktree struct {
	Type MessageType        `json:"type"`
	ID   uint64             `json:"id"`
	Req  worktree.OpRequest `json:"req"`
}

func NewRequestWorktree(id uint64, req worktree.OpRequest) RequestWorktree {
	return RequestWorktree{Type: MsgRequestWorktree, ID: id, Req: req}
}

// RequestGitSync asks the daemon whether Dir's trunk branch is level with its
// remote, and how the branch checked out there stands with its own (see
// FeatureGitHead); GitSyncResult answers it. Dir is a path on the DAEMON's
// filesystem — the whole point of the round trip.
//
// ID is an explicit correlation handle, for RequestWorktree's reason and then
// some: the answer involves a network round trip from the daemon to a forge, so
// two directories asked about in one order routinely answer in the other. A
// repository whose remote is unreachable takes the full timeout while the one
// asked about after it answers in half a second.
//
// The client polls on its own schedule and sends one of these per workspace per
// sweep, so a daemon may see several at once. That is deliberate: the daemon is
// stateless here, holds no subscription, and a sweep that is abandoned costs it
// nothing beyond the answers already in flight.
//
// Branch is the workspace's configured development branch ("" = the daemon's
// automatic main/master choice; see gitsync.ResolveBranch). An additive,
// omitempty field rather than a new feature flag: a daemon from before it
// existed ignores the key and answers for main/master, and its reply names the
// branch it compared, so the tooltip still says truthfully what the dot means.
//
// Remote is the workspace's configured sync remote ("" = the branch's own
// remote, else origin; see gitsync.ResolveAgainst), additive on the same terms:
// an older daemon compares its automatic remote and its reply names that one.
// Set on the value NewRequestGitSync returns rather than passed to it, so the
// constructor keeps the shape its callers and tests already use.
type RequestGitSync struct {
	Type   MessageType `json:"type"`
	ID     uint64      `json:"id"`
	Dir    string      `json:"dir"`
	Branch string      `json:"branch,omitempty"`
	Remote string      `json:"remote,omitempty"`
}

func NewRequestGitSync(id uint64, dir, branch string) RequestGitSync {
	return RequestGitSync{Type: MsgRequestGitSync, ID: id, Dir: dir, Branch: branch}
}

// The control relay carries the client's control API to a socket on the
// daemon's machine, so in-pane tooling there can drive the session.
//
// Unlike the hook relay this is a *conversation*, not a request and an answer,
// and the difference is the streaming half of the control protocol: a
// subscription is one request followed by an ack and then events for as long as
// the caller stays connected. So the relay models a connection rather than a
// message pair — open, data in both directions, close from either end — and the
// client can then run the whole thing through its ordinary control server with
// a synthetic connection, which is what keeps the relayed API the same API.
//
// ID identifies one relayed connection for its lifetime. It is the daemon's to
// allocate, because the daemon is the side that accepts the connections.

// ControlOpen announces a new connection on the daemon's control relay socket.
// No payload: the request line follows as ControlData, because a subscription's
// later frames arrive the same way and one shape for "bytes from the client" is
// simpler than an open that carries the first line and a data frame for the
// rest.
type ControlOpen struct {
	Type MessageType `json:"type"`
	ID   uint64      `json:"id"`
}

func NewControlOpen(id uint64) ControlOpen { return ControlOpen{Type: MsgControlOpen, ID: id} }

// ControlData carries bytes from the relayed client to the orchestrator,
// verbatim. The daemon parses none of it: the control protocol is the
// orchestrator's, and relaying bytes is what lets a method added there work
// through the relay without a daemon release.
type ControlData struct {
	Type    MessageType `json:"type"`
	ID      uint64      `json:"id"`
	Payload []byte      `json:"payload"`
}

func NewControlData(id uint64, payload []byte) ControlData {
	return ControlData{Type: MsgControlData, ID: id, Payload: payload}
}

// ControlClose ends a relayed connection. Sent by the daemon when its client
// disconnects — which is how a subscription is cancelled, since a streaming
// client says nothing else — and by the orchestrator when the server side is
// done. Idempotent: whichever end speaks first, the other simply stops.
type ControlClose struct {
	Type MessageType `json:"type"`
	ID   uint64      `json:"id"`
}

func NewControlClose(id uint64) ControlClose { return ControlClose{Type: MsgControlClose, ID: id} }

// HookReply carries a hook reply back to the daemon, which writes it to the
// waiting hook client and closes. ID matches the report it answers.
type HookReply struct {
	Type    MessageType `json:"type"`
	ID      uint64      `json:"id"`
	Payload []byte      `json:"payload"`
}

func NewHookReply(id uint64, payload []byte) HookReply {
	return HookReply{Type: MsgHookReply, ID: id, Payload: payload}
}

// ControlReply carries bytes from the orchestrator's control server back to the
// relayed client — a response line, an ack, or a streamed event.
type ControlReply struct {
	Type    MessageType `json:"type"`
	ID      uint64      `json:"id"`
	Payload []byte      `json:"payload"`
}

func NewControlReply(id uint64, payload []byte) ControlReply {
	return ControlReply{Type: MsgControlReply, ID: id, Payload: payload}
}

type RequestHostStats struct {
	Type       MessageType `json:"type"`
	IntervalMs int         `json:"interval_ms"`
}

func NewRequestHostStats(interval time.Duration) RequestHostStats {
	return RequestHostStats{Type: MsgRequestHostStats, IntervalMs: int(interval.Milliseconds())}
}

type Shutdown struct {
	Type MessageType `json:"type"`
}

func NewShutdown() Shutdown { return Shutdown{Type: MsgShutdown} }

// --- Events (Go → Rust) -----------------------------------------------------

type Welcome struct {
	Type            MessageType `json:"type"`
	ProtocolVersion int         `json:"protocol_version"`
	Error           string      `json:"error,omitempty"`
	// Panes lists the pane IDs the daemon already has live when a client connects.
	// Empty on a fresh daemon; populated when a restarted/handed-off cats reconnects
	// to a persistent daemon, so it can reconcile its restored session against the
	// surviving panes (adopt the matches, expect a resync for each) instead of
	// re-creating them. The daemon replays each pane's current state (full frame +
	// modes + cwd + title + agent) right after this welcome.
	Panes []uint32 `json:"panes,omitempty"`
	// Features names the optional requests this daemon can answer beyond the
	// negotiated version's base set (see the Feature* constants). Absent from
	// every daemon built before capabilities existed, which is why the client's
	// rule is "send it only if it is listed" rather than "unless it is refused".
	Features []string `json:"features,omitempty"`
	// HookSocket is the path, ON THE DAEMON'S MACHINE, of the socket that
	// relays agent hook reports back to this client. Empty when the daemon
	// could not open one.
	//
	// It is in the welcome rather than behind a request because a client needs
	// it before it creates its first pane: the path is injected into every
	// pane's environment (CATS_SOCKET_PATH), and a pane spawned before the
	// answer arrived would have inert hooks until something respawned it.
	//
	// The path is stable for the daemon's lifetime, not the connection's. Panes
	// outlive a reconnect in persistent mode, and their environment cannot be
	// rewritten after the fact.
	HookSocket string `json:"hook_socket,omitempty"`
	// ControlSocket is the path, on the daemon's machine, of the socket that
	// relays the client's control API back to it. Same lifetime rules as
	// HookSocket, and the same reason for being in the welcome.
	//
	// Its presence says the daemon *can* relay, not that the client will let it:
	// the client refuses anything arriving on it for a host it was not told to
	// trust, so a daemon that opens the socket uninvited gains nothing by it.
	ControlSocket string `json:"control_socket,omitempty"`
}

func NewWelcome(errMsg string, panes []uint32) Welcome {
	return NewWelcomeAt(ProtocolVersion, errMsg, panes)
}

// NewWelcomeAt is NewWelcome reporting a specific (negotiated) version — what
// the daemon answers a hello with, so an older orchestrator sees the version it
// asked for rather than one it would refuse. A rejection carries this build's
// own version instead, since there is no agreed one to report.
//
// The feature list is this build's own either way: it describes what this
// process can answer, which does not shrink because the peer asked for an older
// version. A client that does not understand the field ignores it.
func NewWelcomeAt(version int, errMsg string, panes []uint32) Welcome {
	w := Welcome{Type: MsgWelcome, ProtocolVersion: version, Error: errMsg, Panes: panes}
	if errMsg == "" {
		w.Features = Features()
	}
	return w
}

// Features is what this build can answer. Returned as a fresh slice so a caller
// cannot alter the daemon's advertisement by holding onto it.
func Features() []string {
	return []string{FeaturePing, FeatureHostStats, FeatureListDir, FeatureWorktree,
		FeatureGitSync, FeatureGitHead, FeatureHookRelay, FeatureControlRelay, FeatureCommandLedger,
		FeatureFileTransfer, FeatureFrameGate, FeatureImages}
}

type PaneFrame struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Frame  *Frame      `json:"frame"`
}

func NewPaneFrame(id uint32, f *Frame) PaneFrame {
	return PaneFrame{Type: MsgPaneFrame, PaneID: id, Frame: f}
}

// PaneOutput carries a chunk of raw PTY bytes exactly as the pane's child emitted
// them (Data marshals as base64), streamed only while the pane's output stream is
// enabled (SetOutputStream). Unlike a diffed frame this is the unmodified byte
// stream — VT escapes and all — so a consumer sees every byte the program wrote,
// including transient output that never lands on a rendered frame. The
// orchestrator uses it for pane.wait_for_output pattern matching; it is not a
// browser-facing message.
type PaneOutput struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Data   []byte      `json:"data"`
}

func NewPaneOutput(id uint32, data []byte) PaneOutput {
	return PaneOutput{Type: MsgPaneOutput, PaneID: id, Data: data}
}

// PaneCwd reports a pane's working directory (OSC 7) when it changes, so the
// orchestrator can track per-pane cwd (new-pane inheritance, worktree).
type PaneCwd struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Cwd    string      `json:"cwd"`
}

func NewPaneCwd(id uint32, cwd string) PaneCwd {
	return PaneCwd{Type: MsgPaneCwd, PaneID: id, Cwd: cwd}
}

// PaneAgent reports the detected agent identity and state for a pane. The Go
// daemon owns the PTY child, so it runs detection and reports results; the
// orchestrator maps this onto its screen-detection path. Agent is "" for a plain
// shell; State is one of idle|working|blocked|unknown.
type PaneAgent struct {
	Type           MessageType `json:"type"`
	PaneID         uint32      `json:"pane_id"`
	Agent          string      `json:"agent"`
	State          string      `json:"state"`
	VisibleBlocker bool        `json:"visible_blocker"`
	VisibleWorking bool        `json:"visible_working"`
}

func NewPaneAgent(id uint32, agent, state string, visibleBlocker, visibleWorking bool) PaneAgent {
	return PaneAgent{
		Type:           MsgPaneAgent,
		PaneID:         id,
		Agent:          agent,
		State:          state,
		VisibleBlocker: visibleBlocker,
		VisibleWorking: visibleWorking,
	}
}

// PaneAgentSession reports which conversation the pane's detected agent process
// is in — claude's session id and, in time, its equivalents — as read from that
// agent's own pid-keyed registry (detect.AgentSessionID).
//
// It is the daemon's to report for the same reason the branch is: the pids and
// the registry are on the machine the agent runs on. And it is a message of its
// own rather than a field on PaneAgent because it moves on a different clock —
// pane_agent fires on every state flip, several times a turn, while the session
// changes only when a conversation starts.
//
// SessionID is "" for "no answer" (the agent keeps no readable registry, or has
// not written its entry yet); Agent is "" once the agent has left the pane, which
// retracts the session with it. A client that does not know this message ignores
// it — the orchestrator's dispatch drops unknown event types — so an older peer
// simply keeps the behaviour it had.
//
// Origin says how the conversation began — detect.SessionOriginStartup, …Clear
// or …Resume — inferred on the host because the evidence (the pid that holds the
// conversation, the transcript's first records) is on the agent's machine; see
// detect.AgentSessionOrigin. "" when unknown, which is also what an older host
// sends by leaving the field out.
//
// BeganMs is when the pane entered that conversation, in Unix milliseconds
// (detect.AgentSessionBegan): the agent's process start for a launch, the
// moment the host saw the id change for a switch inside a running agent. Taken
// on the host rather than stamped by the orchestrator on arrival because the
// host outlives an orchestrator restart and replays this message on resync — an
// arrival stamp would turn every conversation in progress into one that "began"
// when the orchestrator came back. 0 (omitted) when unknown or retracted.
type PaneAgentSession struct {
	Type      MessageType `json:"type"`
	PaneID    uint32      `json:"pane_id"`
	Agent     string      `json:"agent"`
	SessionID string      `json:"session_id"`
	Origin    string      `json:"origin,omitempty"`
	BeganMs   int64       `json:"began_ms,omitempty"`
}

// PaneJob reports whether a pane's shell currently has a foreground job — a
// process group other than the shell's own holding the terminal (a build, an
// editor, a pager). It is the one thing the orchestrator's idle test for
// workspace.clean cannot see from the outside: pane_agent only speaks for the
// agents detection recognises, and a shell running `make` is not one of them.
//
// Its own message rather than a field on PaneAgent because it moves on its
// own clock (every job start and end, agent or no agent) and is meaningful
// precisely when there is no agent to report. Emitted on change, and replayed
// on resync once it has ever been emitted; an orchestrator that does not know
// it drops it, as with every event type it has not learned.
//
// The probe is the tcgetpgrp the detect pump already runs every tick, so a
// pane at its prompt costs nothing extra. A platform without the probe
// (detect's stub) never reports one, and the orchestrator's default of "no
// job" stands — clean there trusts the agent detection alone.
//
// Exe is the executable the job's process-group leader is running (the
// program the shell exec'd for the command line, symlinks resolved), "" when
// there is no job or it could not be read. It lets the orchestrator recognise
// a plugin binary typed at a prompt — a launch it never saw, so no
// CATS_PLUGIN_ID was recorded — by matching the path against its installed
// plugin dirs. The daemon only reports the path; which plugins exist is the
// orchestrator's knowledge. omitempty, so a no-job report is byte-identical
// to the old shape and an orchestrator that predates the field ignores it.
//
// Argv is the head of the same leader's argument vector (at most
// JobArgvMax entries), for the job Exe alone cannot name: a `#!` script. The
// kernel runs one by exec'ing its interpreter with the script's path spliced
// in after it —
//
//	typed:   cats-notes list
//	exe:     /bin/sh
//	argv:    [/bin/sh /Users/x/.cats/bin/cats-notes list]
//
// — so the script is found in argv, and the orchestrator matches it there when
// Exe is nobody's plugin. Only the head is sent: the script sits at argv[1] or
// argv[2] (after a shebang's one optional argument), and a job's full argv
// can run to megabytes (a glob-expanded `grep`) that would ride every job
// start for nothing. omitempty, for the same compatibility as Exe.
type PaneJob struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Busy   bool        `json:"busy"`
	Exe    string      `json:"exe,omitempty"`
	Argv   []string    `json:"argv,omitempty"`
}

// JobArgvMax bounds PaneJob.Argv: interpreter, one shebang argument, the
// script, and one spare for an `env -S` split that adds a flag.
const JobArgvMax = 4

// NewPaneJob builds a pane_job report, trimming argv to JobArgvMax so every
// emitter sends the same bounded shape.
func NewPaneJob(id uint32, busy bool, exe string, argv []string) PaneJob {
	if len(argv) > JobArgvMax {
		argv = argv[:JobArgvMax]
	}
	return PaneJob{Type: MsgPaneJob, PaneID: id, Busy: busy, Exe: exe, Argv: argv}
}

func NewPaneAgentSession(id uint32, agent, sessionID, origin string, began time.Time) PaneAgentSession {
	m := PaneAgentSession{
		Type:      MsgPaneAgentSession,
		PaneID:    id,
		Agent:     agent,
		SessionID: sessionID,
		Origin:    origin,
	}
	if !began.IsZero() {
		m.BeganMs = began.UnixMilli()
	}
	return m
}

// PaneClipboard forwards an OSC 52 clipboard-write the pane's child emitted.
// libghostty-vt drops OSC 52, so the Host reconstructs it from the raw PTY byte
// stream (as it does OSC 7 cwd) and the orchestrator re-emits it through its own
// clipboard writer. Data is the decoded clipboard bytes (base64 on the wire); an
// empty Data is a clipboard-clear. The Host reports a clear as faithfully as any
// other write, but catway does not relay it: a pane may set the user's clipboard
// and may not empty it (see the MsgPaneClipboard case in cmd/catway/daemon.go).
// Only the "c"/default selection is forwarded; queries have no reply path and are
// dropped.
type PaneClipboard struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Data   []byte      `json:"data"`
}

func NewPaneClipboard(id uint32, data []byte) PaneClipboard {
	return PaneClipboard{Type: MsgPaneClipboard, PaneID: id, Data: data}
}

// PaneTitle reports a pane's window title (OSC 0/2) when it changes. libghostty
// surfaces the title to the emulator, but the seam otherwise carries none, so the
// orchestrator can show the running program's title on a cathost pane's border the
// way it does for in-process panes. An empty Title is a title-clear.
type PaneTitle struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Title  string      `json:"title"`
}

func NewPaneTitle(id uint32, title string) PaneTitle {
	return PaneTitle{Type: MsgPaneTitle, PaneID: id, Title: title}
}

// PaneBranch reports the git branch checked out in a pane's working directory
// ("" when it is not in a repository, "@<sha>" while detached). The daemon owns
// this because the pane's cwd is a path on the *daemon's* filesystem: resolving
// it on the orchestrator's machine answers a question about a different
// directory that merely shares a name — or, more often, about nothing at all.
// A v2 daemon never sends it and the orchestrator keeps resolving locally,
// which is correct there because a v2 daemon is always the local one.
type PaneBranch struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Branch string      `json:"branch"`
}

func NewPaneBranch(id uint32, branch string) PaneBranch {
	return PaneBranch{Type: MsgPaneBranch, PaneID: id, Branch: branch}
}

// PaneSelection is the reply to a RequestSelection: the plain text of the
// requested range, with soft-wrapped lines unwrapped and trailing whitespace
// trimmed (matching cats's own selection extraction). Text is "" when the range
// has no selectable content. The orchestrator hands this to its clipboard writer
// (AppEvent::ClipboardWrite). One pane_selection is emitted per request.
type PaneSelection struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Text   string      `json:"text"`
}

func NewPaneSelection(id uint32, text string) PaneSelection {
	return PaneSelection{Type: MsgPaneSelection, PaneID: id, Text: text}
}

// PaneText is the reply to a RequestText: the extracted buffer text (empty when the
// range has no content). One pane_text is emitted per request.
type PaneText struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Text   string      `json:"text"`
}

func NewPaneText(id uint32, text string) PaneText {
	return PaneText{Type: MsgPaneText, PaneID: id, Text: text}
}

// PaneModes reports a pane's input-affecting DEC mode state (mouse tracking,
// bracketed paste, focus reporting, application cursor, alt-scroll, sync output,
// kitty keyboard) when it changes. The Go emulator owns these; the orchestrator
// mirrors them so its key/mouse encoders and its "is this event for the program or
// for my UI" decisions match what the running program actually requested. Without
// this the orchestrator would read its own unfed emulator and mis-encode input.
type PaneModes struct {
	Type                 MessageType `json:"type"`
	PaneID               uint32      `json:"pane_id"`
	AlternateScreen      bool        `json:"alternate_screen"`
	ApplicationCursor    bool        `json:"application_cursor"`
	BracketedPaste       bool        `json:"bracketed_paste"`
	FocusReporting       bool        `json:"focus_reporting"`
	MouseMode            uint8       `json:"mouse_mode"`     // terminal.MouseMode
	MouseEncoding        uint8       `json:"mouse_encoding"` // terminal.MouseEncoding
	MouseAlternateScroll bool        `json:"mouse_alternate_scroll"`
	SynchronizedOutput   bool        `json:"synchronized_output"`
	KittyKeyboardFlags   uint16      `json:"kitty_keyboard_flags"`
	ModifyOtherKeys      bool        `json:"modify_other_keys,omitempty"`
}

func NewPaneModes(id uint32, m terminal.InputModes) PaneModes {
	return PaneModes{
		Type:                 MsgPaneModes,
		PaneID:               id,
		AlternateScreen:      m.AlternateScreen,
		ApplicationCursor:    m.ApplicationCursor,
		BracketedPaste:       m.BracketedPaste,
		FocusReporting:       m.FocusReporting,
		MouseMode:            uint8(m.MouseMode),
		MouseEncoding:        uint8(m.MouseEncoding),
		MouseAlternateScroll: m.MouseAlternateScroll,
		SynchronizedOutput:   m.SynchronizedOutput,
		KittyKeyboardFlags:   m.KittyKeyboardFlags,
		ModifyOtherKeys:      m.ModifyOtherKeys,
	}
}

type PaneExited struct {
	Type     MessageType `json:"type"`
	PaneID   uint32      `json:"pane_id"`
	ExitCode int         `json:"exit_code"`
}

func NewPaneExited(id uint32, code int) PaneExited {
	return PaneExited{Type: MsgPaneExited, PaneID: id, ExitCode: code}
}

// Pong answers a Ping with the ID it carried. It is the only event the daemon
// sends that has nothing to do with a pane.
type Pong struct {
	Type MessageType `json:"type"`
	ID   uint64      `json:"id"`
}

func NewPong(id uint64) Pong { return Pong{Type: MsgPong, ID: id} }

// HostStats is one reading of the machine the daemon runs on: the memory, CPU
// and disk rows hostmeter produces, already named and formatted.
//
// The rows travel display-ready rather than as raw byte counts because both
// ends would otherwise have to agree on how to phrase them, and the local host's
// section is built from the same hostmeter.Rows call. Sending the numbers and
// re-deriving the captions on the far side is how the local and remote halves of
// one sidebar section start disagreeing about what "used" means.
//
// An empty Rows is a real answer: a machine whose meters cannot be read says so
// by reporting nothing, and the client draws no section for it.
type HostStats struct {
	Type MessageType     `json:"type"`
	Rows []hostmeter.Row `json:"rows,omitempty"`
}

func NewHostStats(rows []hostmeter.Row) HostStats {
	return HostStats{Type: MsgHostStats, Rows: rows}
}

// RequestCommandMarks turns shell-integration scanning on or off. Unlike the
// host-stats subscription this carries no interval — there is nothing to pace,
// the marks arrive when the user runs something — so it is a plain switch.
//
// A switch rather than always-on because scanning is not free: it is a fifth
// state machine over every byte of every pane, and the answer is empty for any
// shell without an integration installed. A switch rather than per-pane because
// the client wants either all of it or none: a ledger with a hole in it where
// one pane was is worse than no ledger.
type RequestCommandMarks struct {
	Type MessageType `json:"type"`
	On   bool        `json:"on"`
}

func NewRequestCommandMarks(on bool) RequestCommandMarks {
	return RequestCommandMarks{Type: MsgRequestCommandMarks, On: on}
}

// SetFramePanes is the frame gate (FeatureFrameGate): the panes the client
// wants frames for — the ones some window is showing. It replaces the previous
// list whole; an empty list is a real answer ("nobody is looking at anything"),
// not a reset, and the gate stays on until the session ends.
type SetFramePanes struct {
	Type  MessageType `json:"type"`
	Panes []uint32    `json:"panes"`
}

func NewSetFramePanes(panes []uint32) SetFramePanes {
	if panes == nil {
		panes = []uint32{} // "none", on the wire as [] rather than null
	}
	return SetFramePanes{Type: MsgSetFramePanes, Panes: panes}
}

// PaneActivity reports that a pane outside the frame gate has produced output
// since the last report. It stands in for the frames the gate withholds, for
// the one thing a client used them for while nobody was looking: knowing the
// pane's content changed (catway's history capture only re-reads panes that
// did). Rate-limited by the daemon, so a flood of output is one event every
// few seconds, not one per tick.
type PaneActivity struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
}

func NewPaneActivity(id uint32) PaneActivity {
	return PaneActivity{Type: MsgPaneActivity, PaneID: id}
}

// CommandStart reports that a pane's shell began running Cmd. Cwd is the pane's
// working directory at that moment, resolved on the daemon's own filesystem —
// the same OSC 7 the pane already reports, captured here so a ledger row does
// not have to be joined against a cwd stream that moved on since.
//
// There is no id: a pane runs one foreground command at a time, so the pairing
// is "this pane's open command", and the daemon has already done it (see
// cmdTracker) rather than shipping raw marks for the client to re-derive.
// Block is set when the daemon could pin the command's output — see
// RequestBlock. Zero means it could not, and the command is recorded without an
// addressable block rather than with a wrong one.
type CommandStart struct {
	Type   MessageType `json:"type"`
	PaneID uint32      `json:"pane_id"`
	Cmd    string      `json:"cmd"`
	Cwd    string      `json:"cwd,omitempty"`
	Block  uint64      `json:"block,omitempty"`
}

func NewCommandStart(paneID uint32, cmd, cwd string, block uint64) CommandStart {
	return CommandStart{Type: MsgCommandStart, PaneID: paneID, Cmd: cmd, Cwd: cwd, Block: block}
}

// CommandEnd closes the pane's open command. Exit is nil when the shell reported
// no status — either it sent a bare OSC 133;D, or the command was abandoned and
// the daemon closed it at the next prompt. Nil is deliberately distinct from 0:
// "finished, status unknown" is true, and reporting success for it is not.
type CommandEnd struct {
	Type       MessageType `json:"type"`
	PaneID     uint32      `json:"pane_id"`
	Exit       *int        `json:"exit,omitempty"`
	DurationMs int64       `json:"duration_ms"`
	Block      uint64      `json:"block,omitempty"`
}

func NewCommandEnd(paneID uint32, exit *int, duration time.Duration, block uint64) CommandEnd {
	return CommandEnd{Type: MsgCommandEnd, PaneID: paneID, Exit: exit,
		DurationMs: duration.Milliseconds(), Block: block}
}

// RequestBlock asks where a recorded command's output is NOW, and optionally
// for its text.
//
// "Now" is the load-bearing word. A block is held as two marks the terminal
// itself moves as its scrollback shifts (see terminal.Mark), so its rows are
// only meaningful at the instant they are read — which is why this is a request
// rather than a pair of numbers recorded alongside the command. A block whose
// rows have been discarded answers Found false, never a row number that now
// points at somebody else's output.
//
// ID correlates the reply, because two of these can be in flight for one pane:
// the browser jumps to a block while a script copies another.
type RequestBlock struct {
	Type   MessageType `json:"type"`
	ID     uint64      `json:"id"`
	PaneID uint32      `json:"pane_id"`
	Block  uint64      `json:"block"`
	Text   bool        `json:"text,omitempty"`
}

func NewRequestBlock(id uint64, paneID uint32, block uint64, text bool) RequestBlock {
	return RequestBlock{Type: MsgRequestBlock, ID: id, PaneID: paneID, Block: block, Text: text}
}

// BlockResult answers a RequestBlock, echoing its ID.
//
// StartRow/EndRow are screen-buffer rows (from the top of the scrollback), the
// same space request_selection uses.
//
// TopRow is the row CURRENTLY at the top of that pane's viewport, which turns
// "put this block on screen" into one subtraction: scroll by StartRow - TopRow.
// It is the current top rather than the buffer's total because the viewport may
// already be scrolled, and scroll_viewport applies a delta — a client working
// from a total would compute the right answer only for a pane sitting at the
// bottom.
type BlockResult struct {
	Type     MessageType `json:"type"`
	ID       uint64      `json:"id"`
	Found    bool        `json:"found"`
	StartRow uint32      `json:"start_row,omitempty"`
	EndRow   uint32      `json:"end_row,omitempty"`
	TopRow   uint32      `json:"top_row,omitempty"`
	Text     string      `json:"text,omitempty"`
}

func NewBlockResult(id uint64, found bool, startRow, endRow, topRow uint32, text string) BlockResult {
	return BlockResult{Type: MsgBlockResult, ID: id, Found: found,
		StartRow: startRow, EndRow: endRow, TopRow: topRow, Text: text}
}

// DirListing answers a RequestListDir, echoing its PaneID so the client can
// match it to the request. A directory that could not be read is not an error
// here — the Listing carries Exists false and the reason, because a half-typed
// path is the common case and the picker keeps taking keystrokes.
type DirListing struct {
	Type    MessageType      `json:"type"`
	PaneID  uint32           `json:"pane_id"`
	Listing pathpick.Listing `json:"listing"`
}

func NewDirListing(paneID uint32, l pathpick.Listing) DirListing {
	return DirListing{Type: MsgDirListing, PaneID: paneID, Listing: l}
}

// WorktreeResult answers a RequestWorktree, echoing its ID. A git failure is
// carried inside the result rather than as an Error event: the text is the
// answer to that one command (the dialog shows it, and a dirty checkout is an
// escalation rather than a fault), where an Error event is a pane-level toast.
type WorktreeResult struct {
	Type   MessageType       `json:"type"`
	ID     uint64            `json:"id"`
	Result worktree.OpResult `json:"result"`
}

func NewWorktreeResult(id uint64, res worktree.OpResult) WorktreeResult {
	return WorktreeResult{Type: MsgWorktreeResult, ID: id, Result: res}
}

// GitSyncResult answers a RequestGitSync, echoing its ID. The payload is the
// shared gitsync.Status rather than a wire-local copy, for the reason
// RequestWorktree carries worktree.OpRequest: both ends would otherwise hold
// their own idea of what the states are, and the one that drifted would be the
// one nobody was looking at.
//
// There is no error field. Every failure — not a repository, no remote,
// unreachable, git missing — is already the zero Status, which is exactly what
// the client draws as "nothing to say". An Error event would turn a repository
// the user cannot reach into a toast in somebody's browser every two minutes.
type GitSyncResult struct {
	Type   MessageType    `json:"type"`
	ID     uint64         `json:"id"`
	Status gitsync.Status `json:"status"`
}

func NewGitSyncResult(id uint64, st gitsync.Status) GitSyncResult {
	return GitSyncResult{Type: MsgGitSyncResult, ID: id, Status: st}
}

// RequestFile asks the daemon to run one file operation on ITS filesystem, and
// FileResult answers it. The payload is the shared filexfer.OpRequest for the
// reason RequestWorktree carries worktree.OpRequest: both ends call filexfer.Do
// with it, and a wire-local copy of the request shape would be a second
// implementation of the operation waiting to happen.
//
// ID is an explicit correlation handle rather than the pane-FIFO the listing
// and text round trips use. A transfer is a client-side loop of independent
// requests — see the filexfer package doc — so several are legitimately in
// flight for one machine at once, and each runs off the dispatch goroutine and
// finishes when its disk finishes.
//
// There is no pane id anywhere in this pair, which is the point: a file is a
// property of the MACHINE. The pane a caller named only decided which machine
// to ask and what a relative path resolves against, and both of those were
// settled on the client before this message was built.
type RequestFile struct {
	Type MessageType        `json:"type"`
	ID   uint64             `json:"id"`
	Req  filexfer.OpRequest `json:"req"`
}

func NewRequestFile(id uint64, req filexfer.OpRequest) RequestFile {
	return RequestFile{Type: MsgRequestFile, ID: id, Req: req}
}

// FileResult answers a RequestFile, echoing its ID. A filesystem failure — no
// such file, a refused overwrite, a directory where a file was wanted — is
// carried INSIDE the result rather than as an Error event, exactly as a git
// failure is: it is the answer to the question that was asked, where an Error
// event is a pane-level toast about the connection.
type FileResult struct {
	Type   MessageType       `json:"type"`
	ID     uint64            `json:"id"`
	Result filexfer.OpResult `json:"result"`
}

func NewFileResult(id uint64, res filexfer.OpResult) FileResult {
	return FileResult{Type: MsgFileResult, ID: id, Result: res}
}

// RequestImage asks for the pixels behind an ImagePlacement's key. The answer is
// one or more ImageData with the same ID.
//
// Id-matched like a file request, and for the same reason: a client asks for
// every new picture on a screen at once.
type RequestImage struct {
	Type   MessageType `json:"type"`
	ID     uint64      `json:"id"`
	PaneID uint32      `json:"pane_id"`
	Key    string      `json:"key"`
}

func NewRequestImage(id uint64, pane uint32, key string) RequestImage {
	return RequestImage{Type: MsgRequestImage, ID: id, PaneID: pane, Key: key}
}

// ImageData is a piece of a picture, as a PNG file cut into parts that arrive in
// order; More is set on all but the last. In parts because one message can hold
// 8 MiB and a picture can be more, and so that frames get their turn on the
// connection in between (see Host.sendImage).
//
// Error ends the request instead. The usual one is ErrImageGone: the picture was
// on a frame, and by the time it was asked for the program had replaced it.
type ImageData struct {
	Type  MessageType `json:"type"`
	ID    uint64      `json:"id"`
	Data  []byte      `json:"data,omitempty"`
	More  bool        `json:"more,omitempty"`
	Error string      `json:"error,omitempty"`
}

func NewImageData(id uint64, data []byte, more bool) ImageData {
	return ImageData{Type: MsgImageData, ID: id, Data: data, More: more}
}

func NewImageError(id uint64, msg string) ImageData {
	return ImageData{Type: MsgImageData, ID: id, Error: msg}
}

// ErrImageGone is ImageData.Error for a key the pane no longer has.
const ErrImageGone = "the picture is no longer on the pane's screen"

// HookReport forwards one request that arrived on the daemon's hook socket,
// verbatim. The daemon does not parse it and does not act on it: the agent
// state it describes belongs to a pane the orchestrator owns, and the hook API
// is the orchestrator's to define. Relaying the bytes rather than a decoded
// shape is also what keeps the daemon out of the way of the next field added to
// that API.
//
// ID is the daemon's; it holds the hook client's connection open until the
// matching HookReply comes back.
type HookReport struct {
	Type    MessageType `json:"type"`
	ID      uint64      `json:"id"`
	Payload []byte      `json:"payload"`
}

func NewHookReport(id uint64, payload []byte) HookReport {
	return HookReport{Type: MsgHookReport, ID: id, Payload: payload}
}

type Error struct {
	Type    MessageType `json:"type"`
	PaneID  uint32      `json:"pane_id,omitempty"`
	Message string      `json:"message"`
}

func NewError(paneID uint32, msg string) Error {
	return Error{Type: MsgError, PaneID: paneID, Message: msg}
}

// ErrNoSuchPane is the error message a command addressed to a pane the daemon
// no longer holds gets back. It is a wire string, not a Go error, because the
// orchestrator matches on it: the read pump drops a pane from the map at PTY
// EOF, before its pane_exited reaches the orchestrator, so a command sent in
// that window lands here by construction and is moot rather than a fault.
const ErrNoSuchPane = "no such pane"

// --- Frame / cell wire types ------------------------------------------------
//
// Shaped to drop straight into Rust wire::FrameData / CellData compositing.

// Cell mirrors Rust wire::CellData.
//
// Modifier, Skip and Hyperlink are omitted at their zero values. That is a pure
// size change, readable by every receiver: each decode targets a fresh value
// (catway unmarshals every frame into a new PaneFrame), so an absent field
// reads back as exactly the zero that used to be spelled out. On a plain-text
// screen the three were ~40 of a cell's ~85 bytes.
//
// Underline and UnderlineColor were added after the first daemons shipped, and
// need no feature string: they only refine a line the Modifier bit already
// announces. A catway that does not know them ignores them and draws the plain
// line it always did; a daemon that does not send them reads as a plain line in
// the text's colour, which is what zero means in both.
type Cell struct {
	Symbol    string  `json:"symbol"`
	Fg        uint32  `json:"fg"`                  // packed: 0x02_RR_GG_BB
	Bg        uint32  `json:"bg"`                  // packed: 0x02_RR_GG_BB
	Modifier  uint16  `json:"modifier,omitempty"`  // ratatui Modifier bitmask
	Skip      bool    `json:"skip,omitempty"`      // true ⇒ unchanged since last frame (diff)
	Hyperlink *uint32 `json:"hyperlink,omitempty"` // OSC 8 index into Frame.Hyperlinks

	// Underline is the kind of line under an underlined cell, as SGR 4:n's n:
	// 2 double, 3 curly, 4 dotted, 5 dashed. A plain single line is 0 (omitted),
	// not 1, so the commonest underline costs nothing beyond its Modifier bit.
	Underline uint8 `json:"underline,omitempty"`
	// UnderlineColor is the line's own colour (SGR 58), packed like Fg. 0
	// (omitted) means the line takes the text's colour; a packed colour is never 0.
	UnderlineColor uint32 `json:"underline_color,omitempty"`
}

// CellRun is a contiguous stretch of changed cells in a sparse diff: Cells[k]
// is the cell at row-major index At+k. Runs rather than one index per cell,
// because changes cluster — a line of output, a status bar, a spinner — and a
// run pays for its index once.
type CellRun struct {
	At    int    `json:"at"`
	Cells []Cell `json:"cells"`
}

// Cursor mirrors Rust wire::CursorState.
type Cursor struct {
	X       uint16 `json:"x"`
	Y       uint16 `json:"y"`
	Visible bool   `json:"visible"`
	Shape   uint8  `json:"shape"` // DECSCUSR param
}

// Frame is one pane's grid, full or diffed.
//
// A diff comes in two shapes. DENSE (the base protocol): Cells holds the whole
// grid, unchanged cells marked Skip. SPARSE (Sparse set, only to a client that
// advertised ClientFeatureSparseFrames): Cells is empty and Runs holds only
// what changed. A full frame is always dense.
type Frame struct {
	Cols   uint16  `json:"cols"`
	Rows   uint16  `json:"rows"`
	Full   bool    `json:"full"`
	Cursor *Cursor `json:"cursor"`
	Cells  []Cell  `json:"cells"` // row-major, len == cols*rows (nil on a sparse diff)
	// Sparse marks a diff that carries Runs instead of Cells.
	Sparse bool      `json:"sparse,omitempty"`
	Runs   []CellRun `json:"runs,omitempty"`
	// Hyperlinks is the frame's OSC 8 URI table; a cell's Hyperlink indexes into it.
	// Only populated on frames that carry links (which are always sent full).
	Hyperlinks []string `json:"hyperlinks,omitempty"`
	// Scroll is the pane's scrollback position, present only when the pane has
	// scrollback history (so non-scrollback panes' frames are unchanged).
	Scroll *ScrollInfo `json:"scroll,omitempty"`
	// Shift, on a diff, says the grid scrolled before the changed cells were
	// taken: the receiver moves its rows up first, then applies Cells/Runs on
	// top. Only sent to a client that advertised ClientFeatureShiftFrames. See
	// Shift for the exact semantics.
	Shift *Shift `json:"shift,omitempty"`
	// Images is where the pictures on the grid are, lowest first. nil means none
	// on a full frame and "as they were" on a diff, so a pane with no pictures
	// never mentions them, and one whose picture stays put while text changes
	// around it says nothing about it. A non-nil list replaces the last one
	// outright, and an empty one is how the last picture leaves.
	//
	// Needs no client feature: a client that doesn't know the field draws the
	// text, as it always has.
	Images *[]ImagePlacement `json:"images,omitempty"`
}

// ImagePlacement is one picture, or part of one, on a frame's grid
// (terminal.ImagePlacement, where the fields are explained in full).
//
// It names the picture and doesn't carry it. Pixels are fetched by key with
// RequestImage, once, by a client that hasn't seen that key before. A frame is
// sent up to 60 times a second and a picture can be megabytes.
type ImagePlacement struct {
	ID  uint32 `json:"id"`  // the program's number for it, reused for new pixels
	Key string `json:"key"` // these exact pixels
	// Position and size in cells, from the grid's top left. May be fractional,
	// negative, or past the edge.
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
	// Src is the part to show, [x, y, w, h] in image pixels; nil for all of it.
	Src *[4]float64 `json:"src,omitempty"`
	// Z below 0 is under the text, and below terminal.ImageZUnderCells under the
	// cell backgrounds too.
	Z int32 `json:"z,omitempty"`
}

// Shift is a whole-grid scroll folded into a diff frame.
//
// Output that scrolls (cat, a build log, an agent streaming its transcript)
// moves every row up, so compared cell for cell nearly the whole grid
// "changed" even though almost nothing new is on it. Diffing against the
// PREVIOUS grid moved up by Rows instead leaves only what is really new: the
// freshly exposed bottom lines, plus whatever did not move with the rest (a
// pinned status bar or prompt box).
//
// Applying it, for a grid of R rows:
//
//	row r   ← old row r+Rows   for r < R-Rows
//	row r   ← Fill everywhere   for R-Rows ≤ r < R   (the vacated rows)
//
// and then the frame's changed cells on top, exactly as for any diff. Fill is
// a blank in the terminal's default colours, sent rather than implied because
// the receiver never learns the terminal's defaults: every cell it holds is
// already resolved to concrete colours.
type Shift struct {
	Rows int  `json:"rows"`
	Fill Cell `json:"fill"`
}

// ScrollInfo mirrors terminal.ScrollMetrics on the wire (and cats's ScrollMetrics).
type ScrollInfo struct {
	OffsetFromBottom    int `json:"offset_from_bottom"`
	MaxOffsetFromBottom int `json:"max_offset_from_bottom"`
	ViewportRows        int `json:"viewport_rows"`
}

// ratatui Modifier bits (subset we map), and one of our own above them: ratatui has
// no overline. A client that doesn't know a bit ignores it and draws the text as it
// always did, so a new one needs no feature string.
const (
	modBold       uint16 = 0b0000_0000_0001
	modDim        uint16 = 0b0000_0000_0010
	modItalic     uint16 = 0b0000_0000_0100
	modUnderlined uint16 = 0b0000_0000_1000
	modReversed   uint16 = 0b0000_0100_0000
	modHidden     uint16 = 0b0000_1000_0000
	modCrossedOut uint16 = 0b0001_0000_0000
	modOverlined  uint16 = 0b0010_0000_0000 // cats' own
)

// Faint and Reversed read the two modifiers that catway itself has a use for, when
// it looks at a screen rather than passing it on (cmd/catway/diffpanel.go).
func (c Cell) Faint() bool    { return c.Modifier&modDim != 0 }
func (c Cell) Reversed() bool { return c.Modifier&modReversed != 0 }

// packRGB encodes an RGB color like Rust wire::color_to_u32 (RGB variant).
func packRGB(c terminal.Color) uint32 {
	return 0x02000000 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
}

func modifierBits(c terminal.Cell) uint16 {
	var m uint16
	if c.Bold {
		m |= modBold
	}
	if c.Faint {
		m |= modDim
	}
	if c.Italic {
		m |= modItalic
	}
	if c.Underline {
		m |= modUnderlined
	}
	if c.Inverse {
		m |= modReversed
	}
	if c.Strikethrough {
		m |= modCrossedOut
	}
	if c.Invisible {
		m |= modHidden
	}
	if c.Overline {
		m |= modOverlined
	}
	return m
}

// underlineKind is the SGR 4:n parameter for a cell's underline, with the plain
// line as 0 (see Cell.Underline).
func underlineKind(s terminal.UnderlineStyle) uint8 {
	switch s {
	case terminal.UnderlineDouble:
		return 2
	case terminal.UnderlineCurly:
		return 3
	case terminal.UnderlineDotted:
		return 4
	case terminal.UnderlineDashed:
		return 5
	default:
		return 0
	}
}

func cursorShape(s terminal.CursorStyle) uint8 {
	switch s {
	case terminal.CursorBar:
		return 6
	case terminal.CursorUnderline:
		return 4
	default: // block / block-hollow
		return 2
	}
}

// resolveCell turns a Snapshot cell into a wire Cell (without the skip flag),
// resolving nil fg/bg to the snapshot defaults so Rust receives concrete colors.
func resolveCell(snap *terminal.Snapshot, c terminal.Cell) Cell {
	fg := snap.DefaultFg
	if c.Fg != nil {
		fg = *c.Fg
	}
	bg := snap.DefaultBg
	if c.Bg != nil {
		bg = *c.Bg
	}
	sym := c.Rune
	if sym == "" {
		sym = " "
	}
	out := Cell{
		Symbol:   sym,
		Fg:       packRGB(fg),
		Bg:       packRGB(bg),
		Modifier: modifierBits(c),
	}
	if c.Underline {
		// Only for an underlined cell: a kind or a colour with no line to apply
		// to would make two cells that look the same compare as different.
		out.Underline = underlineKind(c.UnderlineStyle)
		if c.UnderlineColor != nil {
			out.UnderlineColor = packRGB(*c.UnderlineColor)
		}
	}
	return out
}

// FrameFromSnapshot builds a Frame for cur. If prev is nil or its dimensions
// differ, the frame is full (all cells sent, skip=false). Otherwise it is a
// diff: cells unchanged from prev are marked skip=true.
func FrameFromSnapshot(cur, prev *terminal.Snapshot) *Frame {
	return frameFromSnapshot(cur, prev, false)
}

// ShiftedFrameFromSnapshot is FrameFromSnapshot for a client that can apply
// Frame.Shift: when the screen scrolled, the diff is taken against prev moved
// up by the scroll, and the frame says so. Falls back to the plain diff
// whenever no shift pays for itself (see chooseShift), so it is never worse.
func ShiftedFrameFromSnapshot(cur, prev *terminal.Snapshot) *Frame {
	return frameFromSnapshot(cur, prev, true)
}

func frameFromSnapshot(cur, prev *terminal.Snapshot, allowShift bool) *Frame {
	// A frame carrying OSC 8 links is always sent full: the per-cell hyperlink
	// index points into this frame's Hyperlinks table, and a skipped (diff) cell
	// would keep a stale index from the prior frame's table. Links are uncommon
	// and transient, so the lost diff savings while a link is on screen is fine.
	//
	// So is the first frame AFTER links leave the screen. The diff compares
	// cells without their links (a diff never carries them), so a cell that
	// kept its text but lost its link would be skipped, and the receiver would
	// go on holding a link that is no longer there. One full frame clears them.
	full := prev == nil || prev.Cols != cur.Cols || prev.Rows != cur.Rows ||
		cur.HasHyperlinks || prev.HasHyperlinks

	f := &Frame{
		Cols:   cur.Cols,
		Rows:   cur.Rows,
		Full:   full,
		Cells:  make([]Cell, 0, int(cur.Cols)*int(cur.Rows)),
		Cursor: frameCursor(cur),
		Scroll: frameScroll(cur),
	}
	if full {
		f.Images = frameImages(cur, nil)
	} else {
		f.Images = frameImages(cur, prev)
	}

	var hlIndex map[string]uint32 // URI → table index, built only when links present
	if cur.HasHyperlinks {
		hlIndex = make(map[string]uint32)
	}

	for y := uint16(0); y < cur.Rows; y++ {
		for x := uint16(0); x < cur.Cols; x++ {
			src := cur.At(x, y)
			cell := resolveCell(cur, src)
			if hlIndex != nil && src.Link != "" {
				idx, ok := hlIndex[src.Link]
				if !ok {
					idx = uint32(len(f.Hyperlinks))
					hlIndex[src.Link] = idx
					f.Hyperlinks = append(f.Hyperlinks, src.Link)
				}
				i := idx // stable address; &idx would alias the loop's reused var
				cell.Hyperlink = &i
			}
			f.Cells = append(f.Cells, cell)
		}
	}
	if !full {
		// The whole of prev is resolved up front, rather than cell by cell
		// inside the loop above, because a shift compares each new cell with
		// an OLD cell from a different row.
		base := resolveCells(prev)
		if allowShift {
			fill := Cell{Symbol: " ", Fg: packRGB(cur.DefaultFg), Bg: packRGB(cur.DefaultBg)}
			if n, shifted := chooseShift(f.Cells, base, int(cur.Cols), int(cur.Rows), fill, -1); n > 0 {
				base = shifted
				f.Shift = &Shift{Rows: n, Fill: fill}
			}
		}
		for i := range f.Cells {
			if f.Cells[i] == base[i] {
				f.Cells[i].Skip = true
			}
		}
	}
	return f
}

func frameCursor(cur *terminal.Snapshot) *Cursor {
	return &Cursor{
		X:       cur.Cursor.X,
		Y:       cur.Cursor.Y,
		Visible: cur.Cursor.Visible,
		Shape:   cursorShape(cur.Cursor.Style),
	}
}

// frameScroll carries the scrollback position only when the pane has history
// (or is scrolled), leaving non-scrollback panes' frames byte-for-byte as
// before.
func frameScroll(cur *terminal.Snapshot) *ScrollInfo {
	if cur.Scroll.MaxOffsetFromBottom == 0 && cur.Scroll.OffsetFromBottom == 0 {
		return nil
	}
	return &ScrollInfo{
		OffsetFromBottom:    cur.Scroll.OffsetFromBottom,
		MaxOffsetFromBottom: cur.Scroll.MaxOffsetFromBottom,
		ViewportRows:        cur.Scroll.ViewportRows,
	}
}

// frameImages is cur's picture list for a frame: nil if a receiver that holds
// prev's list, or none when prev is nil, has it right already.
func frameImages(cur, prev *terminal.Snapshot) *[]ImagePlacement {
	var before []terminal.ImagePlacement
	if prev != nil {
		before = prev.Images
	}
	if slices.Equal(cur.Images, before) {
		return nil
	}
	// Never a nil slice: that is null in JSON, which decodes as no list at all,
	// and the last picture would stay on screen after it had gone.
	list := make([]ImagePlacement, 0, len(cur.Images))
	for _, p := range cur.Images {
		out := ImagePlacement{ID: p.ID, Key: p.Key, X: p.X, Y: p.Y, W: p.W, H: p.H, Z: p.Z}
		if p.SrcW > 0 && p.SrcH > 0 {
			out.Src = &[4]float64{p.SrcX, p.SrcY, p.SrcW, p.SrcH}
		}
		list = append(list, out)
	}
	return &list
}

// resolveCells resolves every cell of snap, row-major, without links: it is
// only ever the base a diff compares against, and a diff never carries links.
func resolveCells(snap *terminal.Snapshot) []Cell {
	out := make([]Cell, 0, int(snap.Cols)*int(snap.Rows))
	for y := uint16(0); y < snap.Rows; y++ {
		for x := uint16(0); x < snap.Cols; x++ {
			out = append(out, resolveCell(snap, snap.At(x, y)))
		}
	}
	return out
}

// Sparsify turns a dense diff into a sparse one in place: the changed cells are
// gathered into runs and the full grid is dropped. A full frame is left alone —
// it has no unchanged cells to leave out, and a receiver rebuilds its grid from
// it. A diff with nothing changed (a cursor move, a scroll-position update)
// becomes a sparse frame with no runs.
//
// Only for a client that advertised ClientFeatureSparseFrames: an older client
// builds full browser frames out of a diff's skipped cells, and would draw a
// blank screen from one of these.
func (f *Frame) Sparsify() {
	if f.Full || f.Sparse {
		return
	}
	var runs []CellRun
	for i := 0; i < len(f.Cells); {
		if f.Cells[i].Skip {
			i++
			continue
		}
		j := i
		for j < len(f.Cells) && !f.Cells[j].Skip {
			j++
		}
		// Re-sliced, not copied: the dense slice is dropped below and nothing
		// else holds it, so the run can share its backing array.
		runs = append(runs, CellRun{At: i, Cells: f.Cells[i:j:j]})
		i = j
	}
	f.Runs = runs
	f.Cells = nil
	f.Sparse = true
}

// --- Framing codec: [u32-LE length][JSON payload] ---------------------------

// WriteMessage marshals m to JSON and writes it as a length-prefixed frame.
func WriteMessage(w io.Writer, m any) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("orchestration: marshal: %w", err)
	}
	if len(payload) > MaxFrameSize {
		return fmt.Errorf("orchestration: message %d exceeds max %d", len(payload), MaxFrameSize)
	}
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// EncodeMessage marshals m into one complete length-prefixed frame — header and
// payload in a single slice, byte-for-byte what WriteMessage puts on the wire.
//
// It exists for a writer that must not do I/O where the message is built.
// catway encodes on its orchestrator loop, the only goroutine allowed to read
// the model's maps and slices that m may share, and hands the finished bytes to
// a writer goroutine; marshalling later, on the writer, would race the loop's
// next mutation of the same data.
func EncodeMessage(m any) ([]byte, error) {
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("orchestration: marshal: %w", err)
	}
	if len(payload) > MaxFrameSize {
		return nil, fmt.Errorf("orchestration: message %d exceeds max %d", len(payload), MaxFrameSize)
	}
	frame := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	return frame, nil
}

// ReadMessage reads one frame and returns its type plus the raw JSON payload.
// Callers unmarshal the payload into the concrete message struct for that type.
func ReadMessage(r io.Reader) (MessageType, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return "", nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n > MaxFrameSize {
		return "", nil, fmt.Errorf("orchestration: frame length %d exceeds max %d", n, MaxFrameSize)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", nil, err
	}
	if typ, ok := peekType(payload); ok {
		return typ, payload, nil
	}
	var env struct {
		Type MessageType `json:"type"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return "", nil, fmt.Errorf("orchestration: decode type: %w", err)
	}
	return env.Type, payload, nil
}

// peekType reads the "type" discriminator off the front of a payload without
// decoding the rest of it.
//
// Every message is marshalled from a struct whose FIRST field is Type, so the
// payload starts `{"type":"<name>"`. ReadMessage used to json.Unmarshal the
// whole payload to learn that name and then the caller unmarshalled it again
// into the concrete struct: for a pane frame that was a full second pass over
// what can be most of a megabyte, every flush tick, per busy pane. Anything
// that does not match the exact prefix (hand-written JSON, a reordered peer, an
// escaped name) reports !ok and takes the full decode, so this can only ever be
// a shortcut, never a different answer. A malformed body behind a well-formed
// prefix is still caught: the caller's own unmarshal rejects it.
func peekType(payload []byte) (MessageType, bool) {
	const prefix = `{"type":"`
	if !bytes.HasPrefix(payload, []byte(prefix)) {
		return "", false
	}
	rest := payload[len(prefix):]
	end := bytes.IndexByte(rest, '"')
	if end <= 0 || bytes.IndexByte(rest[:end], '\\') >= 0 {
		return "", false
	}
	return MessageType(rest[:end]), true
}
