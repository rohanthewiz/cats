//go:build ghostty

package main

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/acpchat"
	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/config"
	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/flags"
	"github.com/rohanthewiz/cats/internal/hostmeter"
	"github.com/rohanthewiz/cats/internal/inputenc"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/ledger"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/persist"
	"github.com/rohanthewiz/cats/internal/plugin"
	"github.com/rohanthewiz/cats/internal/push"
	"github.com/rohanthewiz/cats/internal/terminal"
	"github.com/rohanthewiz/cats/internal/workspace"
	"github.com/rohanthewiz/cats/wire"
)

// chromeRows is reserved at the top of every pane rect for browser-side pane
// decoration — the per-pane header strip (pub · title · cwd · branch · agent ·
// state, the pane-scoped mode chips, and the icon buttons). It was briefly 0 when the
// strip was dropped in the green-theme facelift; the strip is back, so the
// terminal grid gives the row up again.
const chromeRows = 1

// defaultArea is the layout area assumed until the first browser reports its
// grid via init/resize.
var defaultArea = layout.Rect{Width: 120, Height: 32}

// paneRuntime is the orchestrator's per-pane runtime state — everything about a
// pane that is NOT the domain model (which lives in app.Session): the input
// encoder, cached chrome for late-joining browsers, the desired grid, and
// whether the daemon has spawned its PTY. Keyed by pane id in orch.panes.
type paneRuntime struct {
	id uint32
	// host is the id of the cathost this pane's PTY lives on — the runtime
	// mirror of the model's PaneState.HostID, resolved once in syncDaemon so
	// every send site can pick a connection without walking the session. It is
	// always a host that exists in orch.hosts (an unknown one falls back to the
	// default), so hostOf never has to guess.
	host  string
	enc   *inputenc.Encoder
	modes terminal.InputModes
	title string
	cwd   string
	// branch is the git branch checked out in cwd (gitbranch.go), "" when the
	// pane is not in a repository or its cwd is not known yet. branchAt stamps
	// the last resolution and branchBusy marks one in flight — together they
	// throttle the HEAD reads, which happen off the loop goroutine.
	branch     string
	branchAt   time.Time
	branchBusy bool
	agent      *orchestration.PaneAgent
	cols       uint16
	rows       uint16
	// cellW and cellH are the cell size its daemon was last given for it, 0 when
	// that isn't known (cellSizeStale).
	cellW, cellH uint32
	exited       *int
	// exitedAt stamps when that exit was first observed — the reaper's clock
	// (reap.go), zero while the pane is alive. Separate from `exited` because
	// the two answer different questions: `exited` is "is this pane a corpse"
	// (chrome, input refusal, capture skip), exitedAt is "how long has it been
	// one", and only the latter is cleared when a respawn brings the pane back.
	exitedAt time.Time
	// autoclose is the live timer counting this pane's corpse down to its own
	// close (reap.go), nil when none is running — a live pane, a non-zero exit,
	// a cancelled countdown (pane.keep), or panes.autoclose_exited off.
	// autocloseAt is when it will fire, so a late-joining window can be told how
	// much is LEFT rather than restarting the countdown from ten.
	//
	// The timer's callback only posts onto the loop goroutine, so everything
	// that reads or clears these two fields — including the fire itself — runs
	// there, and a Stop() racing a fire cannot close a pane that was kept.
	autoclose   *time.Timer
	autocloseAt time.Time
	// --- hook-report ingestion (hooks.go), all loop-goroutine only ---
	// agentAt stamps when the daemon's detection last reported (hook-vs-detection
	// recency in effectiveAgent). hook is the live hook authority; agentSession
	// the resumable session identity; hookSeqs/hookSuppressed the per-source
	// idempotency and release-suppression state. pubAgent/pubState are the last
	// *published* arbitrated pair — the transition baseline for notifications.
	agentAt        time.Time
	hook           *hookAuthority
	agentSession   *agentSessionRef
	hookSeqs       map[string]uint64
	hookSuppressed map[string]hookSuppression
	pubAgent       string
	pubState       string
	// stateAt stamps when pubState last actually changed — the sidebar shows the
	// age of a settled state ("10s ago · idle"), so it must survive the repeated
	// publishes that report the same state.
	stateAt time.Time
	// agentModel is the LLM the pane's agent is currently running under, read
	// from the agent's transcript (agentmodel.go); "" when unknown or when no
	// agent whose model is resolvable is running. modelAt stamps the last
	// resolution and modelBusy marks one in flight — together they throttle the
	// reads, which happen off the loop goroutine.
	agentModel string
	modelAt    time.Time
	modelBusy  bool
	// modelDirty marks a pane whose agent identity moved while a read was in
	// flight: what that read brings back is the previous conversation's answer,
	// so it is discarded and re-read rather than published.
	modelDirty bool
	// modelLater marks a read put off until the throttle allows it (agentTurned).
	modelLater bool
	// detectedSession is the conversation the pane's agent process is in, as the
	// host resolved it from the agent's own pid-keyed registry
	// (orchestration.PaneAgentSession). It is the fallback for agentSession: the
	// hook seam is exact but only armed once the user has installed the
	// integration, while this needs nothing of the agent at all. nil when the
	// host reported none — an agent that keeps no such registry, or no agent.
	detectedSession *agentSessionRef
	// pendingSession is a hook-reported conversation that conflicted with the
	// one already held and could not yet be told from a nested session's report
	// (setSessionRef). It is adopted if the host's detection names the same id
	// (applyPaneAgentSession) — the pane's own agent process is then in it — and
	// is otherwise just superseded by the next report.
	pendingSession *agentSessionRef
	// blank is "new" or "cleared" while the pane's current conversation has
	// had nothing asked of it, "" otherwise (agentblank.go). nonBlankSession is
	// the last session id seen to have had a turn — never read for blankness
	// again — and workingAt when the published state last turned working,
	// which a blank answer read before it cannot override.
	blank           string
	nonBlankSession string
	workingAt       time.Time
	// pubOrigin is the session origin last published by historyMoved, which
	// republishes the pane's agent chrome only when it changes. Every other
	// pane_agent / agents send reads the origin fresh (paneAgentMsg, agentsMsg).
	pubOrigin originStamp
	// unseen marks an agent completion that landed while the pane was off the
	// viewport (cats's pane.seen, inverted so the zero value means seen).
	// Set by publishAgent on a finished transition, cleared when the pane
	// re-enters the viewport or the agent leaves idle; feeds the rollup's
	// attention markers ("done" tier).
	unseen bool
	// created reports whether the daemon holds this pane's PTY. reconcile
	// resets it from the daemon's surviving-pane set on every (re)connect.
	created bool
	// grid is the pane's last resolved screen, maintained from the daemon's
	// frames on the loop. It is what lets the daemon send a diff carrying only
	// the cells that changed: a connection that needs a full frame is served
	// from here (see browserproto.Grid).
	grid browserproto.Grid
	// histDirty marks output since the last history capture (WS3): the periodic
	// sweep only captures panes whose content actually changed. Set on every
	// pane_frame, cleared when a capture is issued.
	histDirty bool
	// appFocused is the focus state last delivered to (or assumed by) the
	// pane's program: "this is the session's focused pane AND some client
	// window is in the foreground". syncAppFocus forwards its transitions as
	// focus reports (CSI I/O) when the program enabled DEC mode 1004; the
	// zero value (unfocused) means a fresh pane earns an explicit focus-in
	// on the first sync rather than silently assuming it is being watched.
	appFocused bool
	// job mirrors the daemon's pane_job: the shell has a foreground process
	// group other than itself (a build, an editor). execCmd records that the
	// pane was spawned to exec a command rather than a shell — a plugin, a
	// resumed agent — which the pgid test cannot see (the child IS the job).
	// Together they are the "busy" half of PaneActivity (clean.go): a pane
	// with no agent that is nonetheless not just a prompt.
	job     bool
	execCmd bool
	// jobExe is the executable pane_job last named for the foreground job
	// ("" with no job, or from a daemon that predates the field), and jobArgv
	// the head of its argv, which names the script when the executable is an
	// interpreter. handPlugin and handPluginType are the installed plugin that
	// job is running (by the executable's location, or the script's),
	// if any — a plugin typed at a prompt rather than launched, which has no
	// recorded PluginID (handplugin.go). Runtime-only: they describe the job
	// running now and are re-learned from the daemon's replay after a
	// catway restart.
	jobExe         string
	jobArgv        []string
	handPlugin     string
	handPluginType string
	// diff is claude's diff panel while the agent grid has the pane, and until
	// the panel is given back (diffpanel.go). typedAt is when input last went to
	// the program from a keyboard, a paste or a script, and drawnAt when grid last
	// took a frame: only a screen drawn since can show what was typed.
	diff    diffPanel
	typedAt time.Time
	drawnAt time.Time
}

// orch is the WS2 orchestrator: a single event-loop actor (run) that owns all
// mutable state — the app.Session domain model, per-pane runtimes, connected
// browsers, the layout area, and the daemon link. Producers (per-connection
// readers, the daemon pump) never touch that state directly; they post closures
// onto mailbox, which run serially in the loop goroutine. So there is no lock:
// state is touched by exactly one goroutine.
type orch struct {
	session *app.Session
	panes   map[uint32]*paneRuntime
	conns   map[*client]struct{}
	// connsDirty says the Clients census is stale — a connection arrived or
	// left, or the grid it reports changed. Set anywhere; cleared only by
	// flushClients between mailbox closures (see dropConn for why).
	connsDirty bool
	// hosts is every cathost this catway attaches to, by host id, and
	// defaultHost names the one that panes with no recorded host belong to.
	// A single-host session has exactly one entry ("local"), which is why
	// nothing above this seam had to learn about hosts at all.
	//
	// The map is owned by the loop goroutine: it is built in newOrchWith and
	// re-shaped by applyHostRoster (host.attach / host.detach / a config
	// reload), both of which run there. A dial goroutine must therefore never
	// read it directly — it reaches the orch only by posting a closure, which
	// is why every host-scoped thing a daemon needs (its id, its label) is a
	// field on the daemon rather than a lookup back through here.
	hosts map[string]*daemon
	// hostOrder is the roster in configured order — the order the sidebar and
	// host.list print, which map iteration cannot supply.
	hostOrder   []string
	defaultHost string
	// cathostSocket is the local host's socket as resolved at startup, flags
	// included. Every later roster edit re-derives the effective roster from
	// o.cfg.Hosts (the file's half) plus this (the synthesized local host's
	// address), which the config file alone cannot supply — a --socket flag may
	// have overridden it.
	cathostSocket string
	// area is the PRIMARY view's grid (view.go): the Backend.Area() contract,
	// the grid the Clients census reports, and the fallback for a workspace no
	// window has ever sized. Each workspace's own area lives in wsArea.
	area  layout.Rect
	cellW uint32
	cellH uint32
	// cellKnown: a window has reported cellW and cellH; until then they are a
	// guess (noteCellSize).
	cellKnown bool
	cwd       string
	// wsArea is each workspace's layout grid, keyed by public workspace id —
	// the area of the sizer view that most recently reported while showing it
	// (decision 5: last reporter wins). This is what stops a second window's
	// 120x40 from reflowing the first window's 200x60: a resize touches only
	// the workspace its window is showing. A workspace nobody shows keeps its
	// last entry, so its panes keep their shape for the window that returns.
	wsArea map[string]layout.Rect
	// focusOrder is the connections in OS-focus recency order, most recent
	// first. primaryView reads it to answer "which window did the user touch
	// last"; see view.go for why that is the answer every view-less caller and
	// every viewer resolves through.
	focusOrder []*client
	// visible is the UNION of every view's visible pane set — "is anyone
	// looking at this pane". It gates the session-wide consumers (unseen
	// badges, branch refresh, agent chrome, output scanners) and it is what
	// decides whether a frame is worth translating at all; which *windows* a
	// pane-scoped message goes to is the per-view question sendVisible answers.
	// With no connection at all it stands in as the session default's viewport,
	// so a headless catway behaves exactly as it did before views existed.
	visible map[uint32]bool
	// watched is the part of visible that counts as somebody looking (see
	// paneWatched), as of the last refreshViewport, which diffs against it.
	watched map[uint32]bool
	// layoutsSent counts broadcastLayouts calls, so a caller can tell whether
	// the work it just ran already told the windows (handleCmd).
	layoutsSent uint64
	// gridsDirty says the agent grids may be stale: an agent started, stopped or
	// changed state. Set where that is published; cleared only by
	// flushAgentGrids between mailbox closures, like connsDirty.
	gridsDirty bool
	// tileSized is the panes an agent grid gives their size, as of the last
	// desiredGrids. nil when there are none (sizeWindowPanes).
	tileSized map[uint32]bool
	// pendingReqs holds in-flight daemon round-trip commands (read, capture,
	// directory listing, worktree) awaiting their reply, FIFO per key. The
	// pane-addressed replies carry no command id, so the kind picks the queue and
	// per-pane order does the correlation; a worktree reply carries an id, since
	// its git runs off the daemon's dispatch goroutine and finishes out of order.
	pendingReqs map[reqKey][]*pending
	// nextWorktreeReq allocates those ids. Monotonic across hosts (a reply is
	// matched on the host it came back from as well as the id), and never
	// persisted: an id means nothing beyond the life of the request.
	nextWorktreeReq uint64
	// nextGitSyncReq allocates the ids for the workspace sync sweep's round
	// trips, on the same terms: monotonic across hosts, never persisted.
	nextGitSyncReq uint64
	// waiters holds active pane.wait_for_output waiters per pane; each matches the
	// pane's live output stream (plus a one-shot seed of the current screen) and
	// resolves on a match, its own timeout, or the pane exiting. waiterCheck marks
	// the seed capture-check in flight. outAccum is the per-pane rolling cleaned-text
	// buffer fed by the β pane_output stream (enabled via set_output_stream while any
	// waiter is active); it exists only for panes with a live waiter.
	waiters     map[uint32][]*waiter
	waiterCheck map[uint32]bool
	outAccum    map[uint32]*outputScanner
	// subs holds control-API event subscribers (events.subscribe); emitEvent fans
	// a pane event out to the matching ones and drops any that can't keep up.
	subs map[*ctlSubscriber]struct{}
	// notifs / notifOrder are the answerable-notification registry (uinotify.go):
	// a ui.notify that declared buttons lives here until one of them is taken or
	// it expires. notifOrder is insertion-ordered so the bound is enforced by a
	// slice index rather than a scan over timestamps.
	notifs     map[string]*liveNotify
	notifOrder []string
	// actionTokens are the single-use credentials a phone's notification button
	// posts back with (notifyaction.go), keyed by token. pushActions /
	// pushActionBase are the config that decides whether any are minted at all.
	actionTokens   map[string]actionToken
	pushActions    bool
	pushActionBase string
	// hostLinkUp marks the hosts whose link is currently up, so the
	// host_connected / host_disconnected events strictly alternate however many
	// times the session loop re-dials. See emitHostConnected.
	hostLinkUp map[string]bool
	// runbooks is the `on:` trigger machinery (runbooktrigger.go): the indexed
	// set of runbooks that declare triggers, the per-runbook rate/concurrency
	// accounting, and the queue of runs a fired trigger reserved. Nil-safe —
	// every field is a map created on first use — because most sessions have no
	// runbooks at all and the whole subsystem should then cost one map lookup
	// per emitted event.
	runbooks runbookTriggers
	// macro is the armed macro recorder (record.go), created on first use and
	// idle until somebody runs `runbook.record start`. It is on the orch rather
	// than the dispatcher because a dispatcher is built per command — the
	// runbook executor builds one per step — and a recorder that lived there
	// would record whichever caller happened to hold the instance it was set on.
	macro *macroRecorder
	// failedDefaults is the plugin_notice state (plugins.go): ids of the
	// default plugins the first-run seed could not install, as last read off
	// disk. nil until the first read, which the end of the seed pass makes.
	failedDefaults []string
	// ledger is the command history (ledger.go), nil when disabled or when its
	// store could not be opened. openCmds holds the commands that have started
	// and not yet ended, keyed by pane — a pane runs one foreground command at a
	// time, which is what makes the pairing a map rather than a queue.
	ledger *ledger.Ledger
	// nextBlockReq allocates ids for block lookups (ledger.output / ledger.jump),
	// which are id-correlated rather than pane-FIFO — two can be in flight for
	// one pane and the daemon answers them in whichever order it resolves them.
	nextBlockReq uint64
	// nextFileReq allocates ids for file operations (file.stat / file.get /
	// file.put) on a remote host. Id-correlated for the block lookup's reason
	// and one more: a transfer is a loop of chunks, so a `catctl cp` has several
	// in flight against one machine at a time.
	nextFileReq uint64
	// imageFetches is the pictures on their way from a daemon, by request id
	// (paneimage.go).
	imageFetches map[uint64]*imageFetch
	nextImageReq uint64
	openCmds     map[uint32]*openCmd
	ledgerLogged map[string]bool
	// structPanes (pane id → public handle) and structFocus snapshot the model's
	// pane set and globally-focused pane at the last emit; emitStructuralEvents
	// diffs against them after each mutation to derive pane_added / pane_removed /
	// focus_changed. Seeded in newOrch so pre-existing panes never emit retroactively.
	structPanes map[uint32]string
	structFocus uint32
	// claudeProjects is the root claude keeps its transcripts under. It is what
	// the usage estimator sums over when no account credential is readable
	// (usage.go); "" disables that fallback.
	claudeProjects string
	// modelRoots is where each readable agent keeps its history, keyed by agent
	// label — the root half of modelResolvers, resolved once at construction
	// (agentmodel.go). A pane's current model is read from under it. An agent
	// missing here has no readable home on this machine and shows no model, which
	// is also how tests point one entry at a fixture tree.
	modelRoots map[string]string
	// chat is the ACP side panel's engine (chat.go), nil until the first
	// chat.send — the agent subprocess should not exist before anyone has
	// spoken to it.
	chat *acpchat.Manager
	// usage is the account's last-read rate-limit standing (usage.go), nil
	// until the first poll lands. Held so a browser connecting between polls is
	// sent the current numbers rather than an empty section for up to two
	// minutes.
	usage *browserproto.Usage
	// wsGit is each workspace's last-resolved git sync state, keyed by public
	// workspace id (gitsync.go). Only workspaces with something to say are in
	// it: a directory that is not a repository, has no remote, or lives on
	// another machine is simply absent, which is the same thing the client
	// draws for "not polled yet".
	//
	// Held on the orch rather than on the workspace model for the reason the
	// usage reading is: it is a cache of somebody else's state, not part of the
	// session, and it must not be persisted into a snapshot that a restart
	// would then restore as if it were still true.
	wsGit map[string]browserproto.WorkspaceGitInfo
	// wsGitSweep is the pass in flight, nil when idle. A sweep's answers arrive
	// from two places on two schedules — a batch from the local worker, one
	// message per remote workspace — so it carries the count still outstanding
	// as well as what has landed; see cmd/catway/gitsync.go.
	//
	// Non-nil also means "do not start another". With an unreachable remote one
	// pass can outlast the two-minute interval, and starting a second would
	// double the load on exactly the host that is already not answering.
	wsGitSweep *gitSweep
	// wsGitGen numbers the sweeps, so a reply from an abandoned one is dropped
	// rather than folded into its successor — the two describe different sets of
	// workspaces, and a late answer would otherwise decrement the wrong counter.
	wsGitGen uint64
	// wsGitAsk holds the generation of the latest question asked about ONE
	// workspace between sweeps (askWorkspaceGit), so that whichever of it and a
	// sweep was asked later is the one believed. wsGitPoked marks the workspaces
	// with such a question about to be asked, which is what folds a burst of
	// changes into one.
	wsGitAsk   map[string]uint64
	wsGitPoked map[string]bool
	// hostStats is each remote cathost's last reported reading of the machine
	// it runs on, keyed by host id (hoststats.go). Kept beside the poll's
	// reading rather than inside it because the two arrive on completely
	// different clocks — the poll is ours, these are pushed by other machines —
	// and usageMsg is where they are put back together.
	hostStats map[string][]hostmeter.Row
	// usageNudge asks the poller for an off-schedule reading (usage.refresh —
	// the sidebar's refresh control). Buffered by one and written to without
	// blocking: several clicks while a read is in flight collapse into the one
	// poll that follows it, which is what a caller asking for "now" wants
	// anyway. Read only by runUsage, written from the loop goroutine.
	usageNudge chan struct{}
	// usageAttention is how closely the USAGE section is being watched, as one
	// of the usageAttention* tiers. It paces the poll: the account read is a
	// request to someone else's endpoint, and its only consumer is a sidebar,
	// so the rate it happens at should follow whether that sidebar is in front
	// of anybody (see usageWait).
	//
	// The one piece of loop state read from outside the loop. runUsage is its
	// own goroutine — it has to be, the read blocks — and posting a closure to
	// ask the loop a question would mean the poller waiting on the loop while
	// the loop may be waiting on nothing at all. An int32 published on every
	// transition and read on every tick is the whole synchronisation: a tick
	// that races a transition picks up the previous tier and corrects on the
	// next one, and the nudge covers the only transition where that lag would
	// be felt.
	usageAttention atomic.Int32
	// lastUsageRead is when the stored reading was taken, kept as the floor
	// under the refocus nudge: alt-tabbing back and forth should not be able to
	// buy more readings than the poll would have taken anyway.
	lastUsageRead time.Time
	// push is the outbound notification bridge (internal/push), nil when no
	// webhook is configured — which is the default, and why every use goes
	// through the nil-safe Send. It reaches a phone whose screen is off, so it
	// deliberately does not care whether any client is connected. Wired by main
	// after construction; nil in tests unless a recorder is installed.
	push pushSink
	// lastTitle is the app-level browser-tab title last broadcast (WS8):
	// broadcastTitle dedupes against it so focus/title churn doesn't spam every
	// connection with identical title messages.
	lastTitle string
	// lastTheme is the effective appearance as the control-API event stream last
	// reported it; broadcastTheme dedupes theme_changed against it.
	//
	// The browser push is deliberately NOT deduped — it is idempotent restyling
	// and cheap. An event is different, because a subscriber ACTS on it, and
	// broadcastTheme runs after every config.set including one that only touched
	// copy-mode keys; without this a client would rebuild its palette because
	// someone rebound a key. Seeded in newOrch from the starting config, so that
	// first no-op save is silent too.
	lastTheme app.ConfigTheme
	// lastTabNames is the active workspace's derived tab names as last put on
	// the wire (viewportLayout records it). Tab auto-naming depends on pane
	// meta, so the meta ingest paths call refreshTabNames, which diffs against
	// this to rebroadcast the layout only when a visible name actually changed.
	lastTabNames string
	mailbox      chan func()
	// stop is the process-shutdown hook wired by main (server.stop). It flushes
	// pending browser writes, then exits — the persistent cathost daemon is a
	// separate process and survives. nil in tests, where stop is a no-op.
	stop func()
	// hookSocket is where the hook-report API listens (hooks.go); createPane
	// injects it into every pane's environment so installed agent hooks can
	// dial back. Wired by main before the loop starts; "" disables injection.
	hookSocket string
	// controlSocket is where the §7 control API listens (control.go); createPane
	// exports it to every pane as CATS_CONTROL_SOCKET so in-pane automation
	// (cats-todo, plugin binaries) finds the socket without relying on the
	// compiled-in default path. Wired by main before the loop starts; "" skips
	// the export.
	controlSocket string
	// control is the control-API server, nil when the control socket is
	// disabled. It is held because a second front door now reaches it: a
	// connection relayed from a cathost's own socket is served by this same
	// server (controlrelay.go), so the relayed API cannot drift from the local
	// one. Nil here therefore also turns the relay off — disabling the control
	// API should disable it everywhere, not just on this machine.
	control *ctlproto.Server
	// ctlRelays are the live relayed control connections, keyed by host and the
	// daemon-allocated id (ids are only unique within a host).
	ctlRelays map[relayKey]*relayConn
	// baseHTML is the un-injected served page; cfgPath is the config file to
	// re-read on server.reload_config; page holds the config-injected page the
	// HTTP handler serves. The handler (rweb goroutine) and ReloadConfig (loop
	// goroutine) both touch page, so it is an atomic pointer. All three are wired
	// by main after construction; nil/"" in tests.
	baseHTML []byte
	cfgPath  string
	page     atomic.Pointer[[]byte]
	// pairing is the device-pairing context (pair.go): the authenticator that
	// mints grants plus the URL and certificate pin a new device needs. Wired by
	// main after the auth guard and TLS are resolved, which is *after* the
	// control socket is already accepting — hence the atomic, like page above.
	// nil means pairing is unavailable (auth disabled, or startup incomplete).
	pairing atomic.Pointer[pairing]
	// stateDir is the resolved state directory ("" when none resolves). Peer
	// pairing keeps its files there (peergrants.go): the grantor's hashed
	// grant table and the redeemer's peer token files. Wired by main before
	// the loop starts; read-only after.
	stateDir string
	// deviceSockets is the auth guard's record of which /ws connections a
	// device grant admitted (grantsockets.go). serve asks it which grant, if
	// any, opened each connection, so the census row can carry the grant id
	// and the connections dialog can name a phone by its paired name. One
	// registry serves both listeners: the LAN guard is a copy of the main one
	// and shares it, or is the only guard and owns it. Wired by main before
	// either listener starts serving; read-only after. nil under --auth none
	// with no LAN listener (no grants exist), and in tests.
	deviceSockets *grantSockets
	// cfg is the loaded config-file state (defaults + file, not flag overrides —
	// config.set marshals it back to disk, so flag values must never leak in).
	// worktreeDir is the configured worktrees root new checkouts land under, as
	// written — a leading "~" is expanded by the machine that will hold the
	// checkout, not by this one. Both wired by main; loop-goroutine only after
	// the loop starts.
	cfg         config.Config
	worktreeDir string
	// reapAfter is how long an exited pane is kept before the sweep closes it
	// (reap.go), from panes.reap_exited; 0 disables reaping entirely. Seeded
	// with the built-in default by the constructor and overwritten by main from
	// the config file — and again by server.reload_config, since a sweep
	// parameter has nothing tying it to the process's lifetime.
	reapAfter time.Duration
	// autocloseAfter is the short countdown a CLEANLY exited pane gets before it
	// closes itself (reap.go's armAutoclose), from panes.autoclose_exited; 0
	// disables it. Wired exactly like reapAfter, and for the same reason
	// live-reloadable — but note that changing it only affects countdowns armed
	// AFTER the reload: an armed timer is already running with its old duration,
	// and re-arming every corpse on reload would move a deadline the user is
	// watching tick down.
	autocloseAfter time.Duration
	// modelSweep is the agent-pane re-read period (agentmodel.go's
	// runAgentModels), from panes.agent_refresh, in nanoseconds; 0 turns the
	// sweep off. Atomic because the sweep goroutine reads it while the loop
	// goroutine rewrites it on a config save or reload. modelSweepNudge wakes
	// the sweep when the period changes, so a shorter one takes effect at once
	// instead of after the old, longer wait runs out. Set via setModelSweep.
	modelSweep      atomic.Int64
	modelSweepNudge chan struct{}
	// --- session persistence (WS3), wired by main; zero values disable it ---
	// sessionPath/historyPath are the state files ("" ⇒ persistence off). seeds
	// and restoredCwds are loaded at startup and consumed by createPane for
	// panes the daemon no longer holds (cold start): the seed replays saved
	// scrollback via create_pane.initial_history, the cwd re-spawns the shell
	// where it was. capturedHist accumulates the latest ANSI capture per pane —
	// initialized from the loaded seeds so a partial capture sweep never wipes
	// another pane's seed from disk. saveArmed/histArmed debounce the writes.
	// histLines bounds each capture (0 = whole buffer). All loop-goroutine only.
	// restoredAgents and resumePlans carry the persisted agent-session refs
	// across a restart (resume.go): restoredAgents holds each pane's loaded
	// ref until the pane goes live (adopted by reconcile or re-spawned by
	// createPane) and is merged under live refs at save time; resumePlans is
	// the argv to exec instead of a shell for a cold-started pane, consumed
	// exactly once like seeds/restoredCwds.
	sessionPath    string
	historyPath    string
	seeds          map[uint32]string
	restoredCwds   map[uint32]string
	restoredAgents map[uint32]persist.AgentSession
	resumePlans    map[uint32][]string
	// spawnPlans carries tab.create's optional spawn override (argv/cwd/env)
	// from the dispatcher's StageSpawn to the pane's createPane — the live-
	// command sibling of resumePlans, consumed exactly once the same way.
	// Loop-goroutine only.
	spawnPlans   map[uint32]app.SpawnOverride
	capturedHist map[uint32]string
	histLines    uint32
	saveArmed    bool
	histArmed    bool
	// finalCap tracks the clean-shutdown capture sweep (nil when not shutting
	// down): Shutdown captures every live pane's scrollback, bounded by a short
	// deadline, before firing the stop hook.
	finalCap *finalCapture
}

// reqKind distinguishes the §7 commands that need a daemon round-trip: read
// (RequestSelection → pane_selection) and capture (RequestText → pane_text). A
// pane may have both in flight at once, and the daemon's replies carry no command
// id, so the reply's message type — not just per-pane order — picks the queue.
type reqKind uint8

const (
	reqSelection reqKind = iota // read → pane_selection
	reqText                     // capture → pane_text
	reqListDir                  // path.list on a remote host → dir_listing
	reqWorktree                 // worktree.* on any host → worktree_result
	reqBlock                    // ledger.output / ledger.jump → block_result
	reqFile                     // file.stat / file.get / file.put → file_result
	reqGitSync                  // the workspace sync sweep on any host → git_sync_result
)

// label names the command for user-facing errors ("<label> timed out").
func (k reqKind) label() string {
	switch k {
	case reqText:
		return "capture"
	case reqListDir:
		return "directory listing"
	case reqWorktree:
		return "worktree command"
	case reqBlock:
		return "block lookup"
	case reqFile:
		return "file transfer"
	case reqGitSync:
		return "git sync check"
	}
	return "read"
}

// timeout bounds how long the kind waits for its reply. The default exists so a
// browser's cmd never hangs when a reply is lost without the connection itself
// dropping; the worktree kind needs its own because it is the one request whose
// answer legitimately takes minutes — `git worktree add` checks out a tree, and
// failing it at five seconds would report a failure for work that then quietly
// succeeds.
func (k reqKind) timeout() time.Duration {
	switch k {
	case reqWorktree:
		return worktreeTimeout
	case reqFile:
		return fileTimeout
	case reqGitSync:
		return gitSyncTimeout
	}
	return reqTimeout
}

// reqKey identifies a FIFO queue of in-flight requests of one kind, scoped by
// whatever the daemon echoes back with the answer.
//
// Most kinds are pane-addressed: the pane is the subject, the daemon answers a
// pane's requests in the order they arrive, and that ordering is the whole
// correlation. The worktree kind cannot work that way — its git runs off the
// daemon's dispatch goroutine, so replies come back in completion order — so it
// carries an explicit request id, and names its host directly since the
// operation is addressed to a machine rather than to a pane.
type reqKey struct {
	kind reqKind
	pane uint32 // pane-correlated kinds
	id   uint64 // id-correlated kinds (worktree)
	host string // set only when the key is not pane-scoped
}

// paneKey is the key for a pane-addressed round trip.
func paneKey(pane uint32, kind reqKind) reqKey { return reqKey{kind: kind, pane: pane} }

// hostKey is the key for a host-addressed, id-correlated round trip.
func hostKey(host string, id uint64) reqKey {
	return reqKey{kind: reqWorktree, id: id, host: host}
}

// fileKey is the key for one file operation. Id-correlated rather than
// pane-FIFO because a transfer is a client-side loop of independent chunks (see
// internal/filexfer), so several are legitimately outstanding for one machine at
// once and the daemon answers each when its disk does.
func fileKey(host string, id uint64) reqKey {
	return reqKey{kind: reqFile, id: id, host: host}
}

// gitSyncKey is the key for one workspace's sync check. Id-correlated like a
// worktree request and for a stronger reason: the daemon's answer ends in a
// network round trip to a forge, so two directories asked about in one order
// routinely answer in the other — one remote is reachable and the other is not.
func gitSyncKey(host string, id uint64) reqKey {
	return reqKey{kind: reqGitSync, id: id, host: host}
}

// blockKey is the key for a block lookup. Id-correlated like a worktree request
// rather than pane-FIFO like read and capture: two can be in flight for one pane
// — the browser jumping to a block while a script copies another — and the
// daemon answers them in whichever order it resolves them.
func blockKey(host string, id uint64) reqKey {
	return reqKey{kind: reqBlock, id: id, host: host}
}

// keyHost is the host whose link a pending request depends on — the one whose
// disconnect can no longer deliver it. A pane-scoped key answers with its pane's
// host; a host-scoped key already knows.
func (o *orch) keyHost(key reqKey) string {
	if key.host != "" {
		return key.host
	}
	return o.paneHostID(key.pane)
}

// pending is one in-flight daemon round-trip (read or capture). The dispatch
// sends the β request and returns without replying; the matching daemon reply
// (resolvePending), a timeout, or a daemon disconnect (flushPending) resolves the
// caller's Responder. The daemon emits one reply per request over its single
// ordered connection, so per-(pane, kind) FIFO correlation is exact (the reply
// carries no command id).
type pending struct {
	resp  app.Responder
	timer *time.Timer
}

// reqTimeout bounds how long a read/capture waits for the daemon's reply, so a
// browser's cmd never hangs if the daemon errors or the reply is lost without the
// connection itself dropping. worktreeTimeout is the same backstop for a
// worktree command, where the wait is git's rather than a buffer read's.
const (
	reqTimeout      = 5 * time.Second
	worktreeTimeout = 5 * time.Minute
	// fileTimeout bounds one chunk of a transfer, not a transfer: the chunking
	// is the caller's loop. It is longer than the default because the read is
	// off a disk that may be a cold network mount on a machine across a link,
	// and far shorter than the worktree's because one chunk is at most
	// filexfer.MaxChunk — a request that has not been answered in half a minute
	// is a lost one, and a `catctl cp` loop is better told so than left hanging.
	fileTimeout = 30 * time.Second
	// gitSyncTimeout is the backstop for one workspace's sync check. It has to
	// clear the daemon's own budget — gitsync waits up to 30s on the network
	// before giving up, plus its local commands — or a repository behind a
	// black-holing forge would be failed here while the daemon was still going
	// to answer it. Comfortably under the two-minute sweep interval, so a lost
	// reply cannot stall the next pass.
	gitSyncTimeout = 60 * time.Second
)

// modelSpawner satisfies workspace.PaneSpawner without touching the daemon: the
// orchestrator syncs the daemon's PTYs to the model separately (syncDaemon), so
// the model must be buildable before any daemon connection exists.
type modelSpawner struct{}

func (modelSpawner) Spawn(spec workspace.SpawnSpec) (workspace.TerminalID, error) {
	return workspace.TerminalID(fmt.Sprintf("term_%d", spec.PaneID)), nil
}
func (modelSpawner) Despawn(workspace.TerminalID) {}

// newOrch builds the orchestrator with a fresh session (one workspace, one tab,
// one pane) attached to the single synthesized local host. Splits, tabs, and
// workspaces are created at runtime via commands.
func newOrch(socket, cwd string) (*orch, error) {
	return newOrchHosts(config.EffectiveHosts(socket, nil), cwd)
}

// newOrchHosts is newOrch over an explicit roster (main, from the config file).
func newOrchHosts(hosts []config.Host, cwd string) (*orch, error) {
	sess, err := app.NewSession(modelSpawner{}, cwd)
	if err != nil {
		return nil, err
	}
	return newOrchHostsWith(hosts, cwd, sess)
}

// newOrchWith builds the orchestrator around an existing session — fresh
// (newOrch) or restored from a snapshot (WS3; main falls back to fresh when
// there is nothing to restore) — on the single synthesized local host.
func newOrchWith(socket, cwd string, sess *app.Session) *orch {
	o, err := newOrchHostsWith(config.EffectiveHosts(socket, nil), cwd, sess)
	if err != nil {
		// Unreachable: the synthesized local host is a unix socket, the one
		// transport a daemon has always been able to build, and an unusable path
		// fails at dial time rather than here.
		panic("catway: local host: " + err.Error())
	}
	return o
}

// newOrchHostsWith is the real constructor: an existing session attached to an
// explicit roster. The hosts are built BEFORE the first syncDaemon, because
// that pass resolves each restored pane's host id and falls back to the default
// for any host it does not find — a roster installed afterwards would arrive
// after every pane had already been told it lives on the default machine.
func newOrchHostsWith(hosts []config.Host, cwd string, sess *app.Session) (*orch, error) {
	o := &orch{
		session: sess,
		panes:   make(map[uint32]*paneRuntime),
		conns:   make(map[*client]struct{}),
		// A typed nil, not a nil interface: (*push.Bridge).Send is nil-safe, so
		// this makes notifyAll's unconditional Send correct for every orch —
		// including the ones tests build and main's, before the bridge is wired.
		// Leaving the field zero would make that same call panic.
		push:            (*push.Bridge)(nil),
		area:            defaultArea,
		cellW:           8,
		cellH:           16,
		cwd:             cwd,
		wsArea:          make(map[string]layout.Rect),
		wsGit:           make(map[string]browserproto.WorkspaceGitInfo),
		wsGitAsk:        make(map[string]uint64),
		wsGitPoked:      make(map[string]bool),
		visible:         make(map[uint32]bool),
		pendingReqs:     make(map[reqKey][]*pending),
		waiters:         make(map[uint32][]*waiter),
		waiterCheck:     make(map[uint32]bool),
		outAccum:        make(map[uint32]*outputScanner),
		subs:            make(map[*ctlSubscriber]struct{}),
		seeds:           make(map[uint32]string),
		restoredCwds:    make(map[uint32]string),
		restoredAgents:  make(map[uint32]persist.AgentSession),
		resumePlans:     make(map[uint32][]string),
		spawnPlans:      make(map[uint32]app.SpawnOverride),
		capturedHist:    make(map[uint32]string),
		reapAfter:       defaultExitedPaneTTL,
		autocloseAfter:  defaultAutocloseTTL,
		claudeProjects:  claudeProjectsDir(),
		modelRoots:      modelRootsFor(),
		usageNudge:      make(chan struct{}, 1),
		modelSweepNudge: make(chan struct{}, 1),
		mailbox:         make(chan func(), 256),
	}
	// Seeded with the built-in period for the same reason reapAfter is: an orch
	// built without a config file (tests, an embedded caller) must still sweep,
	// and a zero here would mean "off". main overwrites it from the config.
	o.modelSweep.Store(int64(modelSweepInterval))
	if err := o.installHosts(hosts); err != nil {
		return nil, err
	}
	o.syncDaemon()      // desired sizes; no daemon/conns yet, sends are dropped
	o.refreshViewport() // seed the visible set
	o.seedStructure()   // snapshot the initial pane set/focus (no retroactive events)
	o.seedTheme()       // ditto for the appearance: no retroactive theme_changed
	return o, nil
}

// installHosts builds the daemon per configured host and names the default.
// EffectiveHosts guarantees a non-empty roster with exactly one default, so the
// only failure here is a host whose address cannot be turned into a dialer —
// which is a startup error, not something to discover on the first split.
//
// hostOrder preserves the roster's order for display; the map is what everything
// else resolves through, and Go's map iteration would otherwise reshuffle the
// sidebar on every render.
func (o *orch) installHosts(hosts []config.Host) error {
	o.hosts = make(map[string]*daemon, len(hosts))
	o.hostOrder = make([]string, 0, len(hosts))
	for _, h := range hosts {
		d, err := newDaemon(o, h)
		if err != nil {
			return err
		}
		o.hosts[h.ID] = d
		o.hostOrder = append(o.hostOrder, h.ID)
		if h.Default {
			o.defaultHost = h.ID
		}
		if h.ID == localHostID {
			o.cathostSocket = d.socket // the effective path, flags already applied
		}
	}
	if o.defaultHost == "" && len(o.hostOrder) > 0 {
		o.defaultHost = o.hostOrder[0] // EffectiveHosts marks one, but never depend on it
	}
	return nil
}

// run is the event loop: the sole owner of orch state. Every state mutation
// happens inside a closure delivered here.
func (o *orch) run() {
	for fn := range o.mailbox {
		fn()
		// Before the census, which reports the workspace each window is on: a
		// grid losing its last agent sends its window back to one.
		o.flushAgentGrids()
		// The one place the connection set is provably settled: no broadcast is
		// in progress and no map is being ranged. Coalescing here also means a
		// closure that drops three connections sends one census, not three.
		o.flushClients()
		// Runbook runs that a trigger reserved during the closure start HERE
		// rather than inside emitEvent, so a runbook's own steps never run
		// nested inside the subscriber fan-out that started them. See
		// startReservedRunbooks.
		o.startReservedRunbooks()
		// …and after them, because a run that just started here has already
		// advanced its step cursor. Progress is the one part of a run's state
		// that is coalesced to the turn rather than sent on the spot — see
		// flushRunbookRuns.
		o.flushRunbookRuns()
	}
}

// post enqueues work onto the loop. It blocks if the mailbox is momentarily
// full (backpressure); the loop is always draining, so it never deadlocks.
func (o *orch) post(fn func()) { o.mailbox <- fn }

// --- Layout / daemon reconciliation ------------------------------------------

// viewportLayout builds the browser layout message for the current viewport
// (active workspace's active tab), reserving chromeRows in each pane's inner
// rect and swapping each auto-named tab's number for its derived name
// (Session.TabDisplayName over the runtime pane meta — the same patch-after-
// BuildLayout pattern the layout's agent summary uses). The derived names are
// recorded on lastTabNames so refreshTabNames can tell when a meta change
// actually renamed something.
func (o *orch) viewportLayout() browserproto.Layout { return o.viewportLayoutFor(nil) }

// viewportLayoutFor is viewportLayout for one connection: it builds the layout
// of the workspace THAT window is showing, over that workspace's own area.
// BuildLayout already took an index and an area — it was built for this; the
// only thing missing was somebody to hand it a per-window pair.
//
// A nil connection is the view-less caller (a test, the session default), which
// gets the session's active workspace over the primary area — byte for byte
// what every client used to get.
func (o *orch) viewportLayoutFor(c *client) browserproto.Layout {
	wsID := o.viewWS(c)
	idx, area := o.workspaceIndexOf(wsID), o.areaFor(wsID)
	msg := browserproto.BuildLayout(o.session.Workspaces(), idx, area)
	filled := c != nil && c.view.fill != nil
	switch {
	case filled:
		o.fillLayout(c, &msg)
	case c != nil && c.view.grid != nil:
		o.gridLayout(c, &msg)
	}
	for i := range msg.Panes {
		cols, rows := innerGrid(msg.Panes[i].Rect)
		msg.Panes[i].Inner = browserproto.Rect{msg.Panes[i].Rect[0], msg.Panes[i].Rect[1] + chromeRows, cols, rows}
		if filled {
			msg.Panes[i].Inner = msg.Panes[i].Rect // no header, so no row for one
		}
		// The terminal has whatever size syncDaemon last gave it, which is this
		// window's only when no other one took the pane over (sizeWindowPanes).
		if rt := o.panes[msg.Panes[i].Pane]; rt != nil {
			in := msg.Panes[i].Inner
			msg.Panes[i].Fit = rt.cols > in[2] || rt.rows > in[3]
		}
		// Patched here rather than in BuildLayout for the same reason the tab
		// names are: resolving a host needs the roster, which is the runtime's
		// and not the workspace package's. The value is always the resolved id,
		// never the model's "" — a badge reading nothing helps nobody, and the
		// client decides whether to draw it from the roster's size.
		msg.Panes[i].Host = o.paneHostID(msg.Panes[i].Pane)
	}
	wss := o.session.Workspaces()
	for i := range msg.Workspaces {
		if i < len(wss) {
			msg.Workspaces[i].Host = o.workspaceHostID(wss[i])
		}
	}
	if ws := o.workspaceByID(wsID); ws != nil && len(ws.Tabs) == len(msg.Tabs) {
		for i, tab := range ws.Tabs {
			msg.Tabs[i].Name = o.session.TabDisplayName(tab, o.PaneMeta)
		}
	}
	return msg
}

// workspaceIndexOf is a workspace's position in the session, -1 when it names
// none. BuildLayout renders an out-of-range index as "no active workspace",
// which is the honest answer for a view whose workspace has been closed — but
// viewWS resolves those away before we get here, so in practice it is never -1.
func (o *orch) workspaceIndexOf(wsID string) int {
	for i, ws := range o.session.Workspaces() {
		if ws.ID == wsID {
			return i
		}
	}
	return -1
}

// workspaceByID resolves a workspace from its public id, nil for none.
func (o *orch) workspaceByID(wsID string) *workspace.Workspace {
	for _, ws := range o.session.Workspaces() {
		if ws.ID == wsID {
			return ws
		}
	}
	return nil
}

// broadcastLayouts sends every connection the layout of the workspace it is
// showing. It replaces the single broadcast of one shared viewport: with two
// windows on two workspaces there is no one layout to send, and sending either
// of them to both is the bug this whole slice exists to remove.
func (o *orch) broadcastLayouts() {
	o.layoutsSent++
	for c := range o.conns {
		o.send(c, o.viewportLayoutFor(c))
	}
	o.lastTabNames = o.viewedTabNames()
}

// activeWorkspace is the session's active workspace, nil when the index is
// somehow out of range (BuildLayout guards the same way).
func (o *orch) activeWorkspace() *workspace.Workspace {
	wss := o.session.Workspaces()
	if i := o.session.ActiveIndex(); i >= 0 && i < len(wss) {
		return wss[i]
	}
	return nil
}

// tabNamesOf flattens a layout message's tab names for change detection.
func tabNamesOf(msg browserproto.Layout) string {
	var b strings.Builder
	for _, t := range msg.Tabs {
		b.WriteString(t.Name)
		b.WriteByte(0)
	}
	return b.String()
}

// refreshTabNames rebroadcasts the viewport layout iff some visible tab's
// derived name changed. The meta ingest paths (OSC title, OSC 7 cwd, agent
// arbitration, pane.rename) call this because auto-names are computed from
// that meta, but none of those paths otherwise touches the layout; structural
// changes need no call — every layout rebroadcast re-derives the names anyway.
// Diffing against lastTabNames keeps meta churn (a busy agent retitling its
// pane every spinner tick) from spamming layouts when the derived name is
// unaffected.
func (o *orch) refreshTabNames() {
	if o.viewedTabNames() == o.lastTabNames {
		return
	}
	o.broadcastLayouts() // broadcastLayouts re-records lastTabNames
}

// viewedTabNames flattens the derived tab names of every workspace some window
// is showing (plus the session default, so a headless catway still tracks one).
// Diffing on it is what keeps meta churn — a busy agent retitling its pane every
// spinner tick — from spamming layouts when no derived name actually moved.
// Scoped to the *viewed* workspaces rather than all of them so a background
// workspace's churn stays free.
func (o *orch) viewedTabNames() string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for c := range o.conns {
		add(o.viewWS(c))
	}
	add(o.session.ActiveWorkspaceID())
	slices.Sort(ids) // map iteration order must not change the digest
	var b strings.Builder
	for _, id := range ids {
		ws := o.workspaceByID(id)
		if ws == nil {
			continue
		}
		b.WriteString(id)
		b.WriteByte(0)
		for _, tab := range ws.Tabs {
			b.WriteString(o.session.TabDisplayName(tab, o.PaneMeta))
			b.WriteByte(0)
		}
	}
	return b.String()
}

// innerGrid is a pane rect's terminal grid after reserving the chrome row.
func innerGrid(r browserproto.Rect) (cols, rows uint16) {
	cols, rows = r[2], r[3]
	if rows > chromeRows {
		rows -= chromeRows
	}
	return cols, rows
}

// desiredGrids computes the target grid for every pane in every tab/workspace —
// all are live PTYs on the daemon (§8), sized from their own tab's layout over
// the shared window area.
func (o *orch) desiredGrids() map[uint32][2]uint16 {
	grids := make(map[uint32][2]uint16)
	gridRows := func(h uint16) uint16 {
		if h > chromeRows {
			return h - chromeRows
		}
		return h
	}
	for _, ws := range o.session.Workspaces() {
		// A sleeping workspace is the one exception to "every pane is a live
		// PTY": its placeholder pane gets no grid, so syncDaemon spawns nothing
		// for it — and, on the way IN to sleep, closes whatever the workspace
		// had, since those panes are no longer in the model at all. Wake clears
		// the flag and the next sync realizes the placeholder like any pane it
		// has not created yet.
		if ws.Asleep {
			continue
		}
		// Each workspace is sized against its OWN area — the grid of the window
		// showing it — not one grid shared by the whole session. Off-screen tabs
		// of that workspace ride along, as they always have: they are live PTYs
		// that simply are not streamed, and they must already be the right shape
		// for the window that switches to them.
		area := o.areaFor(ws.ID)
		for _, tab := range ws.Tabs {
			for _, info := range tab.Layout.Panes(area) {
				grids[uint32(info.ID)] = [2]uint16{info.Rect.Width, gridRows(info.Rect.Height)}
			}
			// A zoomed tab renders its focused pane at the full area (§8, the
			// browser only sees that one), so it must be sized to fill it. The
			// hidden siblings keep their split-rect sizes above — they stay live
			// PTYs so syncDaemon won't close them, and don't stream while hidden.
			if tab.Zoomed {
				grids[uint32(tab.Layout.Focused())] = [2]uint16{area.Width, gridRows(area.Height)}
			}
		}
	}
	o.sizeWindowPanes(grids)
	return grids
}

// --- host resolution ---------------------------------------------------------
//
// Every β send is addressed to a pane, and every pane belongs to exactly one
// host, so the whole multi-host seam reduces to "which daemon does this pane
// use". These four helpers are that answer; nothing else in catway may reach
// into orch.hosts directly.

// localHostID is the id of the always-present host reached over
// server.cathost_socket. It is synthesized rather than configured (by
// config.EffectiveHosts), so a session with no hosts: block still has exactly
// one host and it is this one.
const localHostID = config.LocalHostID

// nopDaemon stands in wherever a host cannot be resolved (an unknown pane, a
// vanished host). Its sends drop and it is never connected — the same behaviour
// as a real host that is down, which is what every call site already handles.
// It deliberately has no orch back-pointer: it must never be dialed or flushed.
var nopDaemon = &daemon{id: "", label: "unknown host", kind: "none"}

// hostByID resolves a host id to its daemon, falling back to the default host
// for "" and returning nopDaemon for an id no longer configured.
func (o *orch) hostByID(id string) *daemon {
	if id == "" {
		id = o.defaultHost
	}
	if d := o.hosts[id]; d != nil {
		return d
	}
	return nopDaemon
}

// hostOf resolves the daemon for a pane runtime — the form used wherever the
// caller already has the runtime in hand (the overwhelmingly common case).
func (o *orch) hostOf(rt *paneRuntime) *daemon {
	if rt == nil {
		return nopDaemon
	}
	return o.hostByID(rt.host)
}

// hostForPane resolves the daemon for a pane id. An unknown pane yields
// nopDaemon rather than the default host: a send for a pane with no runtime has
// nowhere legitimate to go, and silently routing it to the default machine is
// exactly the bug this seam exists to prevent.
func (o *orch) hostForPane(pid uint32) *daemon {
	rt := o.panes[pid]
	if rt == nil {
		return nopDaemon
	}
	return o.hostByID(rt.host)
}

// paneHostID is the resolved host id for a pane: the runtime's when there is
// one, else the model's, normalized so the answer always names a configured
// host. A pane restored onto a host that no longer exists falls back to the
// default — a wrong-machine pane is recoverable, a permanently black one is not.
func (o *orch) paneHostID(pid uint32) string {
	if rt := o.panes[pid]; rt != nil && rt.host != "" {
		return rt.host
	}
	id := o.session.PaneHost(layout.PaneID(pid))
	if id == "" {
		return o.defaultHost
	}
	if o.hosts[id] == nil {
		dlog.Warnf("catway: pane %d names unknown host %q — using %s", pid, id, o.defaultHost)
		return o.defaultHost
	}
	return id
}

// paneIsLocal reports whether a pane's terminal runs on this catway's own
// machine. It is the gate on every feature that reads the filesystem behind a
// pane — the git branch badge, the agent-model transcript readers, the
// restore-time cwd healing — because all of those open paths with this
// process's own syscalls, and a remote pane's cwd
// names a directory in another machine's filesystem. Answering about the wrong
// disk is worse than answering nothing: a same-named directory here would give
// a confidently wrong branch or model, and worktree create would write a
// checkout on the wrong box.
//
// Localness is the host *id*, not its transport: the first real remote host is
// reached over `ssh -L` with a unix address, so a unix socket proves nothing.
// Only the synthesized local host (server.cathost_socket) is this machine.
func (o *orch) paneIsLocal(pid uint32) bool { return o.paneHostID(pid) == localHostID }

// --- host roster (the browser's HOSTS section and §7 host.list) --------------

// hostPaneCounts is how many live panes each host currently holds, resolved the
// same way every send is (so a pane whose recorded host vanished is counted on
// the default host it actually fell back to, not on the ghost).
func (o *orch) hostPaneCounts() map[string]int {
	counts := make(map[string]int, len(o.hosts))
	if o.session == nil {
		return counts // a partial harness orch: no model, so nothing is anywhere
	}
	for _, id := range o.session.AllPaneIDs() {
		counts[o.paneHostID(uint32(id))]++
	}
	return counts
}

// Hosts is the Backend seam's roster (host.list), in configured order.
// Loop-goroutine only, like every Backend method.
func (o *orch) Hosts() []app.HostInfo {
	counts := o.hostPaneCounts()
	out := make([]app.HostInfo, 0, len(o.hostOrder))
	for _, id := range o.hostOrder {
		d := o.hosts[id]
		if d == nil {
			continue
		}
		connected, lastErr := d.status()
		out = append(out, app.HostInfo{
			ID:        d.id,
			Label:     d.name(),
			Connected: connected,
			AddrKind:  d.kind,
			Default:   id == o.defaultHost,
			Local:     id == localHostID,
			Panes:     counts[id],
			Error:     lastErr,
			LatencyMs: d.latencyMs(),
			// The local machine is always listable — this process reads its own
			// disk — so it does not depend on a capability the local cathost
			// happens to advertise.
			ListsDirs: id == localHostID || d.supports(orchestration.FeatureListDir),
		})
	}
	return out
}

// hostsMsg is the same roster as a browser message. Two shapes rather than one
// because the wire structs are per-protocol by design (browserproto is the
// browser's, app's results are the command vocabulary's); the translation is
// this loop.
func (o *orch) hostsMsg() browserproto.Hosts {
	infos := o.Hosts()
	items := make([]browserproto.HostItem, 0, len(infos))
	for _, h := range infos {
		items = append(items, browserproto.HostItem{
			ID: h.ID, Label: h.Label, Connected: h.Connected,
			AddrKind: h.AddrKind, Default: h.Default, Local: h.Local,
			Panes: h.Panes, Error: h.Error, LatencyMs: h.LatencyMs,
			ListsDirs: h.ListsDirs,
		})
	}
	return browserproto.NewHosts(items)
}

// broadcastHosts pushes the roster to every client. Called on each host's
// connect and disconnect — the two moments a dot changes colour — and cheap
// enough at those rates to send unconditionally rather than diff.
func (o *orch) broadcastHosts() { o.broadcast(o.hostsMsg()) }

// workspaceHostID is a workspace's default host for new panes, resolved to a
// host that exists (the model stores "" for "the default", and may name one
// that has since left the roster).
func (o *orch) workspaceHostID(ws *workspace.Workspace) string {
	if ws == nil || ws.HostID == "" || o.hosts[ws.HostID] == nil {
		return o.defaultHost
	}
	return ws.HostID
}

// workspaceHostOwns reports whether a workspace's start directory belongs to the
// machine a pane is running on — the question paneCwd asks before handing that
// path to a cathost.
//
// It is not simply workspaceHostID(ws) == host, because that resolves an
// unknown host to the default one, and a workspace pinned to a host that has
// LEFT the roster would then match every default-host pane. That is exactly the
// state a detach produces: the workspace still says "devbox", its panes have
// been re-homed onto the local machine, and its identity cwd is a path on a
// filesystem this catway can no longer reach. A departed host owns nothing.
func (o *orch) workspaceHostOwns(ws *workspace.Workspace, hostID string) bool {
	if ws == nil {
		return false
	}
	if ws.HostID != "" && o.hosts[ws.HostID] == nil {
		return false
	}
	return o.workspaceHostID(ws) == hostID
}

// syncDaemon reconciles the daemons' PTY sets with the session: spawn panes a
// host lacks, resize panes whose grid changed, close panes dropped from the
// model, and drop their runtimes. Each pane's commands go to its own host.
func (o *orch) syncDaemon() {
	grids := o.desiredGrids()

	for pid := range grids {
		if o.panes[pid] == nil {
			enc, err := inputenc.New()
			if err != nil {
				dlog.Errorf("catway: encoder: %v", err)
				continue
			}
			o.panes[pid] = &paneRuntime{id: pid, enc: enc}
		}
		// Resolve the host on every sync, not just at creation: a runtime born
		// before its model state was restored would otherwise keep the default
		// host forever. paneHostID reads the runtime first, so this is a
		// one-time resolution per pane in practice.
		if rt := o.panes[pid]; rt != nil {
			rt.host = o.paneHostID(pid)
		}
	}
	for pid, rt := range o.panes {
		if _, ok := grids[pid]; !ok {
			if rt.created {
				o.hostOf(rt).send(orchestration.NewClosePane(pid))
			}
			// A pending auto-close outlives its runtime otherwise: the timer
			// holds this closure for the rest of its countdown, and the pane id
			// it names could belong to a NEW pane by then. fireAutoclose would
			// still refuse it (that pane is alive), but not arming the gun beats
			// relying on the safety.
			o.cancelAutoclose(rt)
			delete(o.panes, pid)
			// A never-realized spawn override dies with its pane (a plan is
			// staged live per tab.create, so unlike the restored-state maps it
			// can be cleaned eagerly).
			delete(o.spawnPlans, pid)
		}
	}
	for pid, g := range grids {
		rt := o.panes[pid]
		if rt == nil {
			continue
		}
		cols, rows := g[0], g[1]
		if cols == 0 || rows == 0 {
			continue
		}
		changed := cols != rt.cols || rows != rt.rows
		if changed {
			rt.cols, rt.rows = cols, rows
			rt.enc.SetGrid(cols, rows)
		}
		switch {
		case !rt.created:
			o.createPane(rt)
		case (changed || o.cellSizeStale(rt)) && rt.exited == nil:
			// An exited pane stays on screen (the reaper's countdown), so any
			// layout change reaches it here, but the daemon dropped its PTY
			// at EOF and would answer "no such pane". The new grid is still
			// recorded above, so a respawn (createPane) spawns at the right
			// size.
			r := orchestration.NewResize(pid, cols, rows)
			r.CellWidthPx, r.CellHeightPx = o.cellW, o.cellH
			rt.cellW, rt.cellH = o.cellW, o.cellH
			o.hostOf(rt).send(r)
		}
	}
	o.noteDiffTiles() // after the sizes, which it compares
}

// createPane spawns a pane's PTY at its desired grid and marks it created. A
// restored pane the daemon no longer holds (cold start) is re-spawned in its
// saved cwd with its saved scrollback replayed via initial_history (WS3) — or,
// when a resume plan exists (resume.go), with the agent's native resume argv
// as the pane command instead of a shell. Everything restored is consumed only
// on a connected send — a pre-connection create is dropped by daemon.send and
// retried by reconcile, which must still find it.
func (o *orch) createPane(rt *paneRuntime) {
	cp := orchestration.NewCreatePane(rt.id, rt.cols, rt.rows)
	cp.Cwd = o.paneCwd(rt.id)
	// A pane with no more specific directory starts in the workspace's start
	// directory when one is set (Settings.StartDir). Everything more specific
	// is applied below and overrides it — a restored pane's saved cwd, an
	// agent resuming where its conversation lives, a staged cwd (tab.create's
	// explicit one, or a split's inherited one) — so what reaches this
	// default is a new tab, the shell a wake starts, or a split whose source
	// directory was unknown.
	if dir := o.paneStartDir(rt.id); dir != "" {
		cp.Cwd = dir
	}
	cp.CellWidthPx, cp.CellHeightPx = o.cellW, o.cellH
	rt.cellW, rt.cellH = o.cellW, o.cellH
	// Arm the integration hooks: every pane learns the hook-report socket and
	// its own public handle (WS7's catctl installers plant hooks that read
	// exactly these variables).
	//
	// Which socket depends on where the pane is. A local pane gets this
	// process's own; a pane on another machine gets that cathost's relay, which
	// forwards what arrives to us. Injecting our path there would name a file in
	// a filesystem the pane cannot see — and on a remote box that happens to run
	// cats itself, would name a DIFFERENT server's socket and post a remote
	// agent's state onto someone else's panes.
	pub, _ := o.session.PublicPaneID(layout.PaneID(rt.id))
	cp.Env = paneEnvMap(o.hookSocketFor(rt), rt.id, pub)
	// The workspace's own environment (Settings.Env) goes UNDER cats's
	// variables: it is laid down first and the per-pane ones copied over it.
	// Reserved CATS_* names are skipped outright rather than merely
	// overwritten, because not every one of them is set on every pane (the
	// control socket can be empty, a plugin id is set only for a plugin) and
	// an unshadowed one would repoint a pane's tooling or make a shell pass
	// for a plugin. NormalizeEnv refuses them already; this is what keeps it
	// true for a session file edited by hand. A tab.create's own env, merged
	// further down, still wins over all of it — the more specific request.
	if wsEnv := o.paneWorkspaceEnv(rt.id); len(wsEnv) > 0 {
		merged := make(map[string]string, len(wsEnv)+len(cp.Env))
		for k, v := range wsEnv {
			if !workspace.ReservedEnvName(k) {
				merged[k] = v
			}
		}
		maps.Copy(merged, cp.Env)
		cp.Env = merged
	}
	// Export the control socket alongside the hook env: in-pane automation
	// (cats-todo, plugin binaries launched via tab.create) resolves the socket
	// from CATS_CONTROL_SOCKET, which must hold even when catway listens on a
	// non-default path.
	//
	// The control socket, which for a remote pane is that host's relay when the
	// operator trusts it with one and an explicit "nothing here" when they do
	// not.
	//
	// Silence is never the answer. A pane inherits the cathost's environment,
	// and a cathost launched from inside another cats session carries that
	// session's CATS_CONTROL_SOCKET — so an in-pane catctl would quietly drive
	// somebody else's terminals. (Observed, not theorised.) An unset variable
	// falls back to the conventional /tmp path, which is the same hazard by a
	// more predictable route. Both cases must be overwritten, so every branch
	// below sets the variable to something.
	ctlVal := o.controlSocket
	if !o.paneIsLocal(rt.id) {
		// The relay path is a convenience, not the permission: the gate is
		// checked again when a connection actually arrives (openControlRelay),
		// which is what makes turning the flag off effective on panes that were
		// told the path while it was on.
		if relay := o.controlRelaySocket(o.hostOf(rt)); relay != "" {
			ctlVal = relay
		} else {
			ctlVal = ctlproto.SocketNone
		}
	}
	if ctlVal != "" {
		if cp.Env == nil {
			cp.Env = make(map[string]string, 1)
		}
		cp.Env[ctlproto.SocketEnvVar] = ctlVal
	}
	if o.hostOf(rt).connected() {
		restoredCwd := false
		if cwd, ok := o.restoredCwds[rt.id]; ok {
			cp.Cwd = cwd
			restoredCwd = true
			delete(o.restoredCwds, rt.id)
		}
		if argv, ok := o.resumePlans[rt.id]; ok {
			cp.Command, cp.Args = argv[0], argv[1:]
			delete(o.resumePlans, rt.id)
			// An agent resumed by wake (no saved cwd of its own) goes back to
			// the workspace's folder, where wake has always started it — not
			// to the start directory. Several agents find a conversation by
			// the directory they run in (claude keys sessions by project
			// path), so a resume in a different directory starts a blank one.
			if !restoredCwd {
				cp.Cwd = o.paneCwd(rt.id)
			}
			// The resuming pane keeps its ref live so the next snapshot still
			// carries it (cats's set_persisted_agent_session on restore).
			if s, ok := o.restoredAgents[rt.id]; ok {
				rt.agentSession = &agentSessionRef{source: s.Source, agent: s.Agent, kind: s.Kind, value: s.Value}
				delete(o.restoredAgents, rt.id)
			}
		}
		// A live spawn override (tab.create's optional command/cwd/env) wins
		// over the defaults; like the restored state above it is consumed only
		// on a connected send, so a pre-connection create keeps the plan for
		// reconcile's retry.
		if plan, ok := o.spawnPlans[rt.id]; ok {
			if plan.Cwd != "" {
				cp.Cwd = plan.Cwd
			}
			if len(plan.Command) > 0 {
				cp.Command, cp.Args = plan.Command[0], plan.Command[1:]
			}
			if len(plan.Env) > 0 && cp.Env == nil {
				cp.Env = make(map[string]string, len(plan.Env))
			}
			for k, v := range plan.Env {
				cp.Env[k] = v
			}
			delete(o.spawnPlans, rt.id)
		}
		// Who this pane belongs to is decided here for the same reason its
		// child is: this is the only place that knows what is actually being
		// launched. A plugin launch carries CATS_PLUGIN_ID in its spawn
		// environment (the browser's pluginRunAction and `catctl plugin run`
		// both send the manifest's env through tab.create), and recording it on
		// the pane is what lets the sidebar group the plugin's panes long after
		// the launch — including across a catway restart, since the pane state
		// is durable.
		//
		// Written on every spawn, not only on a plugin one, so the value is
		// cleared as well as set: a plugin pane whose host restarted comes back
		// through here as a plain shell, and a stale id would leave the sidebar
		// claiming a program that is no longer running. The env is read rather
		// than a manifest parsed — catway stays plugin-agnostic.
		//
		// The type is recorded only alongside an id. CATS_PLUGIN_TYPE on its
		// own would be a stray variable (a user's own env, a nested launch),
		// not a claim that this pane is some plugin's.
		plugID, plugType := cp.Env[plugin.IDEnvVar], ""
		if plugID != "" {
			plugType = cp.Env[plugin.TypeEnvVar]
		}
		if o.session.SetPanePlugin(layout.PaneID(rt.id), plugID, plugType) {
			o.saveSoon()
		}
		if h, ok := o.seeds[rt.id]; ok {
			cp.InitialHistory = h
			delete(o.seeds, rt.id)
		}
	}
	o.hostOf(rt).send(cp)
	rt.created = true
	// What this pane runs is decided here and nowhere else, so this is where
	// the busy test learns whether the child is a shell. A fresh PTY has no
	// job until the daemon says so.
	//
	// The answer is also written to the pane's durable state, because the
	// runtime does not survive catway: reconcile reads it back when a restarted
	// catway adopts this pane, which never passes through here.
	rt.execCmd = cp.Command != ""
	if o.session.SetPaneExec(layout.PaneID(rt.id), rt.execCmd) {
		o.saveSoon()
	}
	rt.job = false
	// The pane is alive again, so nothing may still be treating it as a corpse.
	// This path is reached for a pane the daemon no longer holds — a cold
	// restore, a host reconnect after a cathost restart, or a pane moved to
	// another host — and every one of those ends with a fresh child on a fresh
	// PTY. Left set, the stale exit state would refuse input to the shell that
	// just started ("pane N has exited"), keep the pane out of the scrollback
	// captures, hold the header red, and — since the reaper clocks off the same
	// exit — eventually close a perfectly live pane.
	//
	// Windows already showing the pane are told, because a client REMEMBERS the
	// exit: the chrome a late joiner gets omits pane_exited for a live pane, but
	// nothing retracts one already delivered.
	if rt.exited != nil {
		rt.exited = nil
		rt.exitedAt = time.Time{}
		// …including the auto-close countdown, which would otherwise close a
		// pane that is alive again — the respawn races it by construction, since
		// a cathost reconnect inside the ten seconds is exactly when this runs.
		o.cancelAutoclose(rt)
		o.sendVisible(rt.id, browserproto.NewPaneRespawned(rt.id))
	}
}

// paneStartDir is the workspace start directory a fresh pane opens in, or ""
// when there is none to apply: no setting, or a pane that is not on the
// workspace's own host. The setting names a path on that host — the same
// ownership rule paneCwd applies to the workspace's folder, including its
// refusal to hand out a path for a host that has left the roster.
func (o *orch) paneStartDir(pid uint32) string {
	ws := o.session.PaneWorkspace(layout.PaneID(pid))
	if ws == nil {
		return ""
	}
	dir := ws.StartDir()
	if dir == "" || !o.workspaceHostOwns(ws, o.paneHostID(pid)) {
		return ""
	}
	return dir
}

// paneWorkspaceEnv is the extra environment the pane's workspace gives every
// pane it spawns (Settings.Env); nil when there is none. Unlike the start
// directory it is not host-scoped: a variable is not a path on one machine's
// disk, and a pane placed on another host is still working in this
// workspace. The map is the model's own and must only be read.
func (o *orch) paneWorkspaceEnv(pid uint32) map[string]string {
	if ws := o.session.PaneWorkspace(layout.PaneID(pid)); ws != nil {
		return ws.Settings.Env
	}
	return nil
}

// paneCwd is the directory a pane's PTY spawns in: its owning workspace's
// identity cwd (set for worktree-checkout workspaces) when present, else the
// process cwd. A restored pane's saved cwd still overrides this in createPane.
// A directory only means something on the machine it lives on, so both
// fallbacks are host-scoped: the workspace's identity cwd is used when the pane
// runs on the workspace's own host (a pane placed elsewhere — "split here on
// devbox" inside a local workspace — must not be sent a path from this
// filesystem), and the process cwd only for a local pane.
func (o *orch) paneCwd(pid uint32) string {
	host := o.paneHostID(pid)
	if ws := o.session.PaneWorkspace(layout.PaneID(pid)); ws != nil && ws.IdentityCwd != "" &&
		o.workspaceHostOwns(ws, host) {
		return ws.IdentityCwd
	}
	if host != localHostID {
		// o.cwd is where *this* process was started — a directory that need not
		// exist on the other box, and if it does is almost certainly not the
		// same project. Naming nothing lets cathost spawn the pane in its own
		// default directory, which is a working shell rather than a dead pane.
		return ""
	}
	return o.cwd
}

// refreshViewport recomputes every view's visible-pane set and the union of
// them, and reports what became newly visible — twice over, because the two
// consumers ask different questions:
//
//   - added: panes newly WATCHED by anybody (paneWatched: visible, except that
//     a tile of an agent grid counts only while it is focused). A pane that
//     comes to be watched has its completions marked seen, once, no matter how
//     many windows it entered.
//   - perClient: panes newly visible to EACH window. Only those windows need a
//     chrome resend and a reset translator; a window that was already showing
//     the pane must not be handed a redundant full frame.
//
// With no connection at all, the union stands in as the session default's
// viewport (see the o.visible field note), so a headless catway is unchanged.
func (o *orch) refreshViewport() (added []uint32, perClient map[*client][]uint32) {
	perClient = make(map[*client][]uint32)
	union := make(map[uint32]bool)
	watched := make(map[uint32]bool)
	for c := range o.conns {
		// A view whose workspace was closed out from under it falls back to the
		// primary's; write that back so the census and the next layout agree
		// with what the window is actually being sent.
		if c.view.ws != "" && o.session.WorkspaceByID(c.view.ws) == nil {
			c.view.ws = ""
			o.connsDirty = true
		}
		next := make(map[uint32]bool)
		for _, id := range o.viewPanes(c) {
			pid := uint32(id)
			next[pid] = true
			union[pid] = true
			if c.view.grid == nil || c.view.grid.focus == pid {
				watched[pid] = true
			}
			if !c.view.visible[pid] {
				perClient[c] = append(perClient[c], pid)
			}
		}
		c.view.visible = next
	}
	if len(o.conns) == 0 {
		for _, id := range o.session.VisiblePaneIDs() {
			union[uint32(id)] = true
			watched[uint32(id)] = true
		}
	}
	for pid := range watched {
		if !o.watched[pid] {
			added = append(added, pid)
		}
	}
	o.watched = watched
	slices.Sort(added) // map iteration order must not leak into the effects below
	prev := o.visible
	o.visible = union
	// Before returning to a caller that may ask for full frames: the hosts must
	// be streaming a pane again by the time that request reaches them.
	o.syncFrameGates(prev)
	return added, perClient
}

// applyModel is the standard follow-up after a model-mutating command: sync the
// daemon, recompute the viewport, broadcast the new layout + agents, refresh any
// newly-visible panes (chrome + full frame), emit any structural events, and
// arm the debounced session save.
func (o *orch) applyModel() {
	// A fill that the mutation moved the focus away from ends here, before
	// anything below asks what its window shows.
	o.dropStaleFills()
	// Agent grids first: a pane this mutation closed must not still be a tile
	// when the terminals are sized and the layouts built, and a grid that loses
	// its last tile moves its window, which everything below resolves through.
	for c := range o.conns {
		if c.view.grid != nil {
			o.syncAgentGrid(c)
		}
	}
	// The session default follows the primary view, so `active` keeps meaning
	// "where you were" for persistence and for every caller with no window.
	// First, because everything below resolves views through it.
	o.syncPrimaryActive()
	// A close that took the last awake workspace leaves the session's active
	// workspace asleep (Session.dropWorkspace prefers an awake neighbour, but
	// there was none). Every close funnels through here (workspace.close,
	// tab.close, pane.close, the worktree remove, the reaper and auto-close),
	// so this is the one place the gap is closed for all of them: wake it, as
	// clicking its row would, before syncDaemon realizes the placeholder and
	// the parked agents' panes. A no-op on every ordinary apply.
	app.NewDispatcher(o.session, o).WakeActiveIfAsleep()
	o.syncDaemon()
	added, perClient := o.refreshViewport()
	// Entering the viewport marks a pane's completions seen (cats: switching
	// to a tab sets pane.seen on everything it shows). Union-scoped: one window
	// looking at the pane is enough to have seen it.
	for _, pid := range added {
		if rt := o.panes[pid]; rt != nil {
			rt.unseen = false
		}
	}
	o.broadcastLayouts()
	o.broadcast(o.agentsMsg())
	o.resyncViews(perClient)
	o.emitStructuralEvents()
	o.broadcastTitle()
	o.saveSoon()
}

// resyncViews hands each window the chrome and a full frame for the panes it
// just gained. The chrome goes only to the windows that gained the pane; the
// daemon replay is asked for once per pane, since the frame it produces fans
// out through every connection's own translator anyway — and a window that was
// already showing the pane simply gets a delta off its unreset translator.
func (o *orch) resyncViews(perClient map[*client][]uint32) {
	replay := map[uint32]bool{}
	for c, pids := range perClient {
		for _, pid := range pids {
			o.sendPaneChrome(c, pid)
			if t := c.trans[pid]; t != nil {
				t.Reset() // this window needs a full frame, not a delta
			}
			replay[pid] = true
		}
	}
	ids := make([]uint32, 0, len(replay))
	for pid := range replay {
		ids = append(ids, pid)
	}
	slices.Sort(ids) // deterministic β traffic makes the tests readable
	for _, pid := range ids {
		o.hostForPane(pid).send(orchestration.NewRequestResync(pid))
	}
}

// resyncPane forces EVERY connection's translator for the pane to emit a full
// frame and asks the daemon to replay one. It is the session-wide form, for the
// moments when what every window holds is suspect — a daemon reconnect, where
// the PTY behind the pane is a different process than the frames so far
// described. The per-view form (a pane entering one window's viewport) is
// resyncViews.
func (o *orch) resyncPane(pid uint32) {
	for c := range o.conns {
		if t := c.trans[pid]; t != nil {
			t.Reset()
		}
	}
	o.hostForPane(pid).send(orchestration.NewRequestResync(pid))
}

// agentsMsg builds the global sidebar rollup from every pane's cached agent
// state (agent chrome is not viewport-filtered, §8).
//
// Two rosters come out of the one walk. The agent items are the panes running a
// detected coding agent, exactly as before. The plugin panes are the panes a
// plugin action was launched into (PaneState.PluginID) — the sidebar draws them
// under the agents, grouped by plugin — and they are a separate list because
// they carry no agent state: everything that counts attention off this rollup
// reads Items and must keep seeing only the things that have a state to count.
//
// A plugin typed at a prompt has no PluginID; it is matched by its foreground
// job's executable instead (paneRuntime.plugin, handplugin.go), and from there
// on is filed exactly like a launched one.
//
// A pane can only be in one of them. A plugin that runs an agent is reported as
// the agent, because the agent row is strictly the more informative of the two:
// it says what the pane is doing right now, while the plugin row could only say
// who started it.
//
// THE EDITOR IS THE EXCEPTION, and it runs the other way. An editor (ced)
// reports over the hook API for two reasons that have nothing to do with being
// a coding agent: its label is how pane.open_file finds the editor pane
// (findEditorPane matches PaneMeta.Agent against editor.agents), and a blocked
// question is how it reaches a phone. Neither needs an agent ROW — an editor
// is a tool the user drives, not something taking turns that "idle 5m ago"
// describes — so a pane whose effective agent is a configured editor is filed
// with the plugins. The agent pair is left alone everywhere else (PaneMeta, the
// pane header, pane_agent events, notifications), which is what keeps open_file
// and pushes working; only this roster's classification changes. Its plugin id
// is the launch's CATS_PLUGIN_ID when there is one ("rohanthewiz.ced") and the
// agent label otherwise, so a ced typed into a shell is still a row.
//
// A tool that reports a state of its own (dbc, gonotes) stays an agent row, for the
// state is worth a row, and carries its type so that the page knows there is no
// conversation behind it (AgentItem.Type).
//
// Every plugin pane carries its resolved type (EditorInfo.ResolvePluginType):
// "editor" for an editor however it was started, the manifest's declared type
// otherwise. The client splits the section on it — agent-typed plugins stay in
// AGENTS, everything else moves to PLUGINS — so the split is one field read,
// not a second copy of editor.agents in the browser.
func (o *orch) agentsMsg() browserproto.Agents {
	items := []browserproto.AgentItem{}
	plugins := []browserproto.PluginPane{}
	ed := o.EditorConfig()
	for _, ws := range o.session.Workspaces() {
		for _, tab := range ws.Tabs {
			for _, id := range tab.Layout.PaneIDs() {
				rt := o.panes[uint32(id)]
				if rt == nil {
					continue
				}
				agent, state := rt.effectiveAgent()
				plug, declared := rt.plugin(panePlugin(tab, id))
				typ, editor := o.resolvePluginType(ed, agent, declared)
				if agent == "" || editor {
					if plug == "" && editor {
						plug = agent
					}
					// A corpse is left out of both rosters: an exited plugin is
					// no longer running anything, and its pane is either about
					// to be reaped or sitting there with a red header that
					// already says so.
					if plug != "" && rt.exited == nil {
						pub, _ := o.session.PublicPaneID(id)
						plugins = append(plugins, browserproto.PluginPane{
							Pane: rt.id, Pub: pub, Workspace: ws.ID, Tab: tab.Number,
							Plugin: plug, Type: typ, Title: rt.title,
							FlagInfo: app.NewFlagInfo(paneFlag(tab, id)),
						})
					}
					continue
				}
				pub, _ := o.session.PublicPaneID(id)
				since := int64(-1)
				if !rt.stateAt.IsZero() {
					since = time.Since(rt.stateAt).Milliseconds()
				}
				origin := rt.originStamp(agent)
				items = append(items, browserproto.AgentItem{
					Pane: rt.id, Pub: pub, Workspace: ws.ID, Tab: tab.Number,
					Agent: agent, State: state, Model: rt.agentModel,
					// From the label and not from typ, which falls back to the
					// launching plugin's type: a todo list that starts a claude
					// in a pane does not make that claude a todo list.
					Type: o.cfg.Tools.TypeFor(agent),
					Seen: !rt.unseen, SinceMs: since, Blank: rt.blank,
					Origin: origin.origin, OriginMs: originAgeMs(origin.began),
					// The flag is the user's, not the runtime's, so it comes off
					// the session's pane state rather than off rt. The tab is
					// already in hand here, which makes it a map hit rather than
					// the cross-workspace scan Session.PaneFlag would do.
					FlagInfo: app.NewFlagInfo(paneFlag(tab, id)),
				})
			}
		}
	}
	// Grouped by plugin so the client can cut the groups by walking the list
	// once, and by id rather than by discovery order so the groups keep their
	// places between rollups — a section whose blocks reshuffle whenever a pane
	// is opened somewhere else is one nobody can point at. Ties fall back to the
	// pane id, which preserves the walk's own (workspace, tab, layout) order
	// within a group.
	slices.SortStableFunc(plugins, func(a, b browserproto.PluginPane) int {
		if c := strings.Compare(a.Plugin, b.Plugin); c != 0 {
			return c
		}
		return int(a.Pane) - int(b.Pane)
	})
	return browserproto.NewAgents(items, plugins)
}

// panePlugin reads the plugin a pane was launched to run, and that plugin's
// declared type, out of the tab holding it — the same tab-in-hand shortcut
// paneFlag takes, for the same reason: the walk above already has it, and
// Session.PanePlugin would rescan every workspace to find it again.
func panePlugin(tab *workspace.Tab, id layout.PaneID) (plugin, typ string) {
	if st := tab.Panes[id]; st != nil {
		return st.PluginID, st.PluginType
	}
	return "", ""
}

// paneFlag reads one pane's user flag out of the tab that holds it, nil when the
// tab does not know the pane (which a pane taken from the tab's own layout never
// is — the guard is there so a future caller cannot turn a stale id into a
// panic).
func paneFlag(tab *workspace.Tab, id layout.PaneID) *flags.Flag {
	if st := tab.Panes[id]; st != nil {
		return st.Flag
	}
	return nil
}

// BroadcastFlags rebroadcasts the two messages a user flag is drawn from and
// arms the save (app.Backend).
//
// Both, because a flag lands in three lists that read from two sources: the
// layout carries the workspace rows and the active tab's pane headers, and the
// agents rollup carries the global AGENTS list. The pane rows under each
// sidebar workspace are the third, and they need nothing here — the browser
// re-queries pane.list whenever a layout arrives.
//
// Deliberately not ApplyModel: nothing structural changed, so there are no PTYs
// to reconcile, no viewport to recompute, and no frames to resend.
// KeepPane implements app.Backend: cancel a pane's auto-close countdown
// (pane.keep) and tell every window watching. Loop goroutine — the dispatcher
// runs there.
func (o *orch) KeepPane(pane uint32) bool { return o.keepPane(pane) }

func (o *orch) BroadcastFlags() {
	o.broadcastLayouts()
	o.broadcast(o.agentsMsg())
	o.saveSoon()
}

// WorkspaceSettingsChanged implements app.Backend: a workspace's preferences
// changed (workspace.settings). The layout carries them, so every window's
// settings dialog opens on the new values; the save is armed because they are
// durable; and the sync dot is re-asked, since the development branch and the
// sync remote are the very pair it compares. Loop goroutine — the dispatcher
// runs there.
//
// The resweep is unconditional, even for a change to a setting the dot does
// not read (the env, say): the backend is not told which field moved, and the
// price is one extra sweep per hand edit in a dialog. The start directory and
// the env need nothing here at all — they are read at the next spawn, and a
// running shell keeps the directory and environment it was started with.
func (o *orch) WorkspaceSettingsChanged(wsID string) {
	o.broadcastLayouts()
	o.saveSoon()
	o.resweepWorkspaceGit(wsID)
}

// --- daemon round-trips: read + capture (loop goroutine only) ----------------
//
// read and capture are the only §7 commands that need a daemon round-trip: the
// dispatch sends a β request and returns without replying, then the daemon's
// reply (or a timeout / disconnect) resolves the browser's cmd_result later.
// registerPending / resolvePending / timeoutPending / flushPending are shared;
// only the request shape (startRead vs startCapture) and the reply data type
// differ per command.

// StartRead registers an in-flight read (app.Backend) and asks the daemon to
// extract the selection. The pane_selection reply completes r in resolvePending.
func (o *orch) StartRead(r app.Responder, p app.ReadParams) {
	if o.failExited(r, p.Pane) {
		return
	}
	o.registerPending(r, paneKey(p.Pane, reqSelection))
	o.hostForPane(p.Pane).send(orchestration.NewRequestSelection(p.Pane,
		orchestration.SelectionPoint{Row: p.Anchor[0], Col: uint16(p.Anchor[1])},
		orchestration.SelectionPoint{Row: p.Cursor[0], Col: uint16(p.Cursor[1])},
		p.Rect))
}

// StartCapture registers an in-flight capture (app.Backend) and asks the daemon
// to extract the pane's buffer text. The pane_text reply completes r.
func (o *orch) StartCapture(r app.Responder, p app.CaptureParams) {
	if rt := o.panes[p.Pane]; rt != nil && rt.exited != nil {
		o.captureExited(r, rt, p)
		return
	}
	o.registerPending(r, paneKey(p.Pane, reqText))
	o.hostForPane(p.Pane).send(orchestration.NewRequestText(p.Pane, p.Scope, p.Lines, p.Ansi, p.Unwrap))
}

// captureExited answers a capture of an exited pane from catway's own mirror of
// its screen. The daemon dropped the pane's emulator at PTY EOF, so it can no
// longer extract anything, but rt.grid still holds the last frame applied, and
// the last screen of a dead pane is usually what the caller wants: the crash
// message, the final test summary, the prompt the agent died at.
//
//	capture(exited pane)
//	   ├─ ansi or unwrap ─────────────────────▶ Fail("…has exited; only its last screen…")
//	   ├─ grid invalid (no frame since reset) ─▶ Fail("pane N has exited")
//	   ├─ scope visible ──────────────────────▶ OK(the screen)
//	   ├─ scope recent, view at the bottom ───▶ OK(the screen's last `lines` rows)
//	   └─ scope recent, scrolled back ────────▶ Fail("…has exited; only its last screen…")
//
// Scope recent is served too, though only the screen is left of the buffer it
// asks for, because it is what `catctl capture <pane>` sends: refusing it would
// leave the everyday verb with nothing to say about a dead pane. The screen is
// the buffer's tail as long as the view sat at the bottom, so the answer is the
// last part of what was asked for, never different text; the docs say the
// scrollback above it is gone. A view scrolled into history is not the tail,
// and neither ansi nor unwrap can be honoured, since VT styling and soft-wrap
// flags never reach catway. Those fail with a reason that names what is still
// available. The grid can be invalid when the frame gate held the pane back
// while it was off screen (framegate.go); then there is nothing to serve, and
// the plain "has exited" answer stands.
func (o *orch) captureExited(r app.Responder, rt *paneRuntime, p app.CaptureParams) {
	refuse := func() {
		r.Fail(fmt.Sprintf("pane %d has exited; only its last screen is kept, as plain text (no ansi or unwrap)", p.Pane))
	}
	if p.Ansi || p.Unwrap {
		refuse()
		return
	}
	text, ok := rt.grid.ScreenText()
	if !ok {
		r.Fail(fmt.Sprintf("pane %d has exited", p.Pane))
		return
	}
	if p.Scope != uint8(terminal.TextVisible) {
		if rt.grid.ScrolledBack() {
			refuse()
			return
		}
		// lines counts rows from the end, as the daemon's recent scope does;
		// 0 is "the whole buffer", which is now the whole screen.
		if lines := strings.Split(text, "\n"); p.Lines > 0 && int(p.Lines) < len(lines) {
			text = strings.Join(lines[len(lines)-int(p.Lines):], "\n")
		}
	}
	r.OK(app.CaptureResult{Text: text})
}

// failExited fails r at once when pane has exited, and reports whether it did.
// The daemon drops an exited pane's PTY and emulator, so a read or capture of
// it can only come back as a daemon "no such pane" error. That error names no
// request kind, so it cannot resolve the pending entry, and the caller would
// sit out the full reqTimeout for a "timed out" that hides the real reason.
func (o *orch) failExited(r app.Responder, pane uint32) bool {
	rt := o.panes[pane]
	if rt == nil || rt.exited == nil {
		return false
	}
	r.Fail(fmt.Sprintf("pane %d has exited", pane))
	return true
}

// registerPending enqueues an in-flight request under key and arms its timeout.
// The caller sends the β request separately (the request shape is per-command).
func (o *orch) registerPending(resp app.Responder, key reqKey) {
	pr := &pending{resp: resp}
	o.pendingReqs[key] = append(o.pendingReqs[key], pr)
	pr.timer = time.AfterFunc(key.kind.timeout(), func() {
		o.post(func() { o.timeoutPending(key, pr) })
	})
}

// resolvePending completes the oldest in-flight request for key with the daemon's
// reply data. Per-(pane, kind) FIFO: the daemon replies to requests in order over
// its single connection, and the reply carries no command id.
func (o *orch) resolvePending(key reqKey, data any) {
	q := o.pendingReqs[key]
	if len(q) == 0 {
		return
	}
	pr := q[0]
	o.dropPending(key, 0)
	if pr.timer != nil {
		pr.timer.Stop()
	}
	o.replyPending(pr, data, "")
}

// timeoutPending fails a still-pending request after reqTimeout. It removes the
// request by identity, not position, since a late reply may have shifted the queue.
func (o *orch) timeoutPending(key reqKey, pr *pending) {
	for i, e := range o.pendingReqs[key] {
		if e == pr {
			o.dropPending(key, i)
			o.replyPending(pr, nil, key.kind.label()+" timed out")
			return
		}
	}
}

// flushPending fails every in-flight request, whatever host it was addressed to
// (the session is going away, so no reply will arrive for any of them).
func (o *orch) flushPending(errMsg string) { o.flushPendingFor("", errMsg) }

// flushPendingFor fails the in-flight requests belonging to one host — what a
// single cathost dropping means. hostID "" flushes every host. Which host a
// request belongs to is keyHost's question: a pane's host for the pane-addressed
// kinds, and the named one for a worktree command.
func (o *orch) flushPendingFor(hostID, errMsg string) {
	o.failImagesFor(hostID, errMsg)
	for key, q := range o.pendingReqs {
		if hostID != "" && o.keyHost(key) != hostID {
			continue
		}
		for _, pr := range q {
			if pr.timer != nil {
				pr.timer.Stop()
			}
			o.replyPending(pr, nil, errMsg)
		}
		delete(o.pendingReqs, key)
	}
}

// dropPending removes the request at index i from a (pane, kind) FIFO queue.
func (o *orch) dropPending(key reqKey, i int) {
	q := append(o.pendingReqs[key][:i], o.pendingReqs[key][i+1:]...)
	if len(q) == 0 {
		delete(o.pendingReqs, key)
	} else {
		o.pendingReqs[key] = q
	}
}

// replyPending completes a pending request through its Responder — the reply
// data on success, or an error. The Responder skips a caller with no reply
// channel (e.g. a browser cmd with no id).
func (o *orch) replyPending(pr *pending, data any, errMsg string) {
	if errMsg != "" {
		pr.resp.Fail(errMsg)
		return
	}
	pr.resp.OK(data)
}

// --- pane.wait_for_output waiters (loop goroutine only) ----------------------
//
// wait_for_output rides the unary envelope but resolves only when the pane's
// output matches. Registering the first waiter for a pane turns on the daemon's
// raw-output stream (set_output_stream); each β pane_output chunk is stripped to
// plain text into a per-pane rolling buffer (outAccum) and matched against the
// pane's waiters (onPaneOutput). Because it is the *byte* stream, it catches
// fast-scrolling transient output the diffed frames coalesce away and the child's
// final pre-exit output. A one-shot capture-check at registration seeds the match
// with output already on screen (onWaiterText). A match resolves the caller
// Matched:true; the wait's own timer or the pane exiting resolves Matched:false; a
// daemon drop fails it. Removing the last waiter turns the stream back off.

// waiter is one in-flight pane.wait_for_output. match runs over the pane's cleaned
// output text, returning the matched line (for the result's context) and whether
// the pattern is present. done guards a single resolution.
type waiter struct {
	resp  app.Responder
	match func(text string) (line string, ok bool)
	lines uint32
	timer *time.Timer
	done  bool
}

// StartWaitForOutput registers a waiter (app.Backend). Registering the first
// waiter for a pane turns on the daemon's raw-output stream and starts a fresh
// accumulator, so all subsequent output is matched byte-for-byte; a one-shot
// capture-check then seeds the match with output already on screen. The dispatcher
// has validated the pattern and gated pane/daemon, so Matcher can't fail here
// (re-derived defensively).
func (o *orch) StartWaitForOutput(r app.Responder, p app.WaitForOutputParams) {
	match, err := p.Matcher()
	if err != nil {
		r.Fail(err.Error())
		return
	}
	first := len(o.waiters[p.Pane]) == 0
	w := &waiter{resp: r, match: match, lines: p.Lines}
	o.waiters[p.Pane] = append(o.waiters[p.Pane], w)
	w.timer = time.AfterFunc(app.WaitTimeout(p.TimeoutMs), func() {
		o.post(func() { o.finishWaiter(p.Pane, w, false, "") })
	})
	if first {
		o.outAccum[p.Pane] = &outputScanner{}
		o.sendStreamSub(p.Pane, true) // enable the raw stream *before* the seed
	}
	o.triggerWaiterCheck(p.Pane) // seed with output already on screen
}

// sendStreamSub toggles the daemon's raw pane_output stream for a pane. A nil or
// disconnected daemon drops the send (there is no stream to toggle); an enable is
// only issued while connected — the dispatcher gates on DaemonConnected before a
// waiter registers — and a disable on the last waiter is a best-effort cleanup.
func (o *orch) sendStreamSub(pane uint32, enabled bool) {
	o.hostForPane(pane).send(orchestration.NewSetOutputStream(pane, enabled))
}

// triggerWaiterCheck issues one capture-check for a pane's active waiters unless
// one is already in flight. The pane_text reply lands on waiterResponder, which
// matches it against each waiter; the next frame re-triggers if any remain.
func (o *orch) triggerWaiterCheck(pane uint32) {
	if len(o.waiters[pane]) == 0 || o.waiterCheck[pane] {
		return
	}
	if rt := o.panes[pane]; rt != nil && rt.exited != nil {
		return // no PTY left to capture; the check would only earn a "no such pane"
	}
	d := o.hostForPane(pane)
	if !d.connected() {
		return // nothing to capture from; a reconnect's frames re-trigger
	}
	o.waiterCheck[pane] = true
	o.registerPending(waiterResponder{o: o, pane: pane}, paneKey(pane, reqText))
	d.send(orchestration.NewRequestText(pane, uint8(terminal.TextRecent), o.waiterScanLines(pane), false, false))
}

// waiterScanLines is how many recent rows a capture-check reads: 0 (the whole
// buffer) if any waiter wants it, else the largest requested bound.
func (o *orch) waiterScanLines(pane uint32) uint32 {
	var max uint32
	for _, w := range o.waiters[pane] {
		if w.lines == 0 {
			return 0
		}
		if w.lines > max {
			max = w.lines
		}
	}
	return max
}

// waiterResponder is the app.Responder for a waiter capture-check: the pane_text
// reply (resolvePending) lands on OK and is matched against the pane's waiters; a
// failed capture (timeout / no such pane) just clears the in-flight flag so the
// next frame retries. It delivers no result to a client itself.
type waiterResponder struct {
	o    *orch
	pane uint32
}

func (waiterResponder) WantsReply() bool { return true }
func (r waiterResponder) OK(data any)    { r.o.onWaiterText(r.pane, data) }
func (r waiterResponder) Fail(string)    { r.o.waiterCheck[r.pane] = false }

// onWaiterText matches the one-shot seed capture-check (output already on screen)
// against the pane's waiters and clears the in-flight flag.
func (o *orch) onWaiterText(pane uint32, data any) {
	o.waiterCheck[pane] = false
	if cr, ok := data.(browserproto.CaptureResult); ok {
		o.matchWaiters(pane, cr.Text)
	}
}

// onPaneOutput feeds a raw β pane_output chunk into the pane's accumulator and
// matches the resulting cleaned text against its waiters. A chunk that arrives
// after the last waiter resolved (outAccum already dropped) is ignored — the
// daemon's set_output_stream(false) races the tail of the stream.
func (o *orch) onPaneOutput(pane uint32, data []byte) {
	sc := o.outAccum[pane]
	if sc == nil {
		return
	}
	o.matchWaiters(pane, sc.feed(data))
}

// matchWaiters resolves every still-pending waiter for a pane whose pattern now
// appears in text (Matched:true, with the matched line). Iterates a copy because
// finishWaiter mutates the pane's waiter slice.
func (o *orch) matchWaiters(pane uint32, text string) {
	for _, w := range append([]*waiter(nil), o.waiters[pane]...) {
		if w.done {
			continue
		}
		if line, ok := w.match(text); ok {
			o.finishWaiter(pane, w, true, line)
		}
	}
}

// finishWaiter resolves a waiter once — match (Matched:true), or timeout / pane
// exit (Matched:false) — and removes it from the pane's list. Idempotent via
// w.done, so a match racing the timeout resolves exactly once.
func (o *orch) finishWaiter(pane uint32, w *waiter, matched bool, line string) {
	if w.done {
		return
	}
	w.done = true
	if w.timer != nil {
		w.timer.Stop()
	}
	o.removeWaiter(pane, w)
	w.resp.OK(app.WaitForOutputResult{Matched: matched, Text: line})
}

// removeWaiter drops w from the pane's waiter list. When the last one goes it
// tears down the pane's waiter state and turns the raw-output stream back off, so
// a pane with no waiter stops paying the stream cost.
func (o *orch) removeWaiter(pane uint32, w *waiter) {
	q := o.waiters[pane]
	for i, e := range q {
		if e == w {
			q = append(q[:i], q[i+1:]...)
			break
		}
	}
	if len(q) == 0 {
		delete(o.waiters, pane)
		delete(o.waiterCheck, pane)
		delete(o.outAccum, pane)
		o.sendStreamSub(pane, false)
	} else {
		o.waiters[pane] = q
	}
}

// resolveWaitersOnExit fails a pane's remaining waiters when it exits: no more
// output will come, so an unmatched pattern won't appear. Output that arrived only
// in the final frame (which the post-exit capture can't reach) is the accepted edge.
func (o *orch) resolveWaitersOnExit(pane uint32) {
	for _, w := range append([]*waiter(nil), o.waiters[pane]...) {
		o.finishWaiter(pane, w, false, "")
	}
}

// flushWaiters fails every active waiter — no capture can resolve, so a wait
// can't complete. Mirrors flushPending.
func (o *orch) flushWaiters(errMsg string) { o.flushWaitersFor("", errMsg) }

// flushWaitersFor fails the waiters on one host's panes (hostID "" = all), the
// waiter half of flushPendingFor: a wait is fed by its pane's output stream and
// capture-checks, both of which die with that pane's cathost and neither of
// which is affected by another host dropping.
func (o *orch) flushWaitersFor(hostID, errMsg string) {
	for pane, q := range o.waiters {
		if hostID != "" && o.paneHostID(pane) != hostID {
			continue
		}
		for _, w := range q {
			if w.done {
				continue
			}
			w.done = true
			if w.timer != nil {
				w.timer.Stop()
			}
			w.resp.Fail(errMsg)
		}
		delete(o.waiters, pane)
		delete(o.waiterCheck, pane)
		delete(o.outAccum, pane)
	}
}

// --- control-API event subscribers (loop goroutine only) ---------------------

// emitEvent fans a pane event out to every control-API subscriber whose filter
// accepts it, dropping any sink that can't keep up (a slow/dead reader).
func (o *orch) emitEvent(name string, pane uint32, data any) {
	for s := range o.subs {
		if !s.filter.Match(name, pane) {
			continue
		}
		if !s.sub.Send(name, data) {
			delete(o.subs, s)
		}
	}
	// Runbook triggers subscribe to the same vocabulary a client does, and they
	// do it HERE rather than through a ctlSubscriber so a runbook keeps working
	// with nobody connected. The call is a map lookup on the event name when no
	// runbook triggers on it, which is the case for every event in most
	// sessions.
	o.fireRunbookTriggers(name, data)
}

// seedStructure records the current pane set + focused pane without emitting, so
// the first emitStructuralEvents diff reports only real changes — a subscriber
// that connects later never gets a retroactive pane_added for a pane that already
// existed. Called once at construction.
func (o *orch) seedStructure() {
	o.structPanes = make(map[uint32]string)
	for _, id := range o.session.AllPaneIDs() {
		h, _ := o.session.PublicPaneID(id)
		o.structPanes[uint32(id)] = h
	}
	o.structFocus = o.focusedPaneID()
}

// focusedPaneID is the session's one focused pane for the consumers that need
// exactly one: the focus_changed control event and its structFocus snapshot.
//
// It follows the PRIMARY view (view.go) — the window the user touched last. One
// event stream with one focus is what subscribers expect, and "the window in
// front" is the only reading of it that stays meaningful with several windows
// open; a non-primary window moving its focus is a window-local fact until that
// window becomes primary, at which point the event fires.
func (o *orch) focusedPaneID() uint32 {
	if id, ok := o.focusedFor(nil); ok {
		return uint32(id)
	}
	return 0
}

// emitStructuralEvents diffs the model's pane set + focused pane against the last
// snapshot and emits pane_added / pane_removed / focus_changed for any change,
// then updates the snapshot. Called at the end of every model mutation (applyModel,
// BroadcastLayout); a no-op when nothing structural changed (a browser resize, a
// rename, a re-focus of the same pane). Loop-goroutine only. The snapshot is kept
// current even with no subscribers, so a later subscriber diffs from a live base.
func (o *orch) emitStructuralEvents() {
	cur := make(map[uint32]string, len(o.structPanes))
	for _, id := range o.session.AllPaneIDs() {
		pid := uint32(id)
		h, _ := o.session.PublicPaneID(id)
		cur[pid] = h
		if _, existed := o.structPanes[pid]; !existed {
			o.emitEvent(app.EventPaneAdded, pid, app.PaneRefEvent{Pane: pid, Handle: h})
		}
	}
	for pid, h := range o.structPanes {
		if _, still := cur[pid]; !still {
			o.emitEvent(app.EventPaneRemoved, pid, app.PaneRefEvent{Pane: pid, Handle: h})
		}
	}
	o.structPanes = cur

	if focus := o.focusedPaneID(); focus != o.structFocus {
		o.structFocus = focus
		h, _ := o.session.PublicPaneID(layout.PaneID(focus))
		o.emitEvent(app.EventFocusChanged, focus, app.PaneRefEvent{Pane: focus, Handle: h})
		// The pane programs' view of focus moved with it: the old pane's
		// program is no longer being watched, the new one is (window
		// permitting). Piggybacked here because this is already the one
		// choke point every model mutation flows through.
		o.syncAppFocus()
	}
}

// anyClientFocused reports whether at least one connected window is in the
// OS foreground — the "is anyone looking" half of a pane program's focus.
func (o *orch) anyClientFocused() bool {
	for c := range o.conns {
		if c.focused {
			return true
		}
	}
	return false
}

// noteUsageAttention republishes the tier the usage poller paces itself by, and
// asks for a reading now when the section has just come back into view.
//
// The nudge is what makes gating cheap enough to do at all. A backgrounded
// window's numbers are allowed to go up to usageIdleInterval stale precisely
// because coming back to the window buys a fresh one immediately — the cost of
// the slower cadence is paid by nobody, since nobody was reading it. Without it
// the gate would be a straight downgrade: the first thing you would see on
// returning is an old number and a long wait.
//
// The floor keeps that from becoming a second, faster poll under another name.
// Alt-tabbing away and back ten times in a minute is ten rising edges, and each
// one asking for a read would beat the cadence this whole change exists to
// slow; a reading younger than one normal interval is already the answer.
//
// Loop-goroutine only, like everything that touches o.conns.
func (o *orch) noteUsageAttention() {
	want := usageAttentionDark
	if len(o.conns) > 0 {
		want = usageAttentionIdle
		if o.anyClientFocused() {
			want = usageAttentionWatched
		}
	}
	prev := o.usageAttention.Swap(int32(want))
	// Remote hosts measure themselves only while somebody is looking, so the
	// tier that paces our own poll is also what re-paces theirs — including
	// down to "not at all" when the last browser goes.
	o.syncHostStats()
	if want != usageAttentionWatched || prev == int32(usageAttentionWatched) {
		return // no rising edge into view; the tier alone is the whole update
	}
	if !o.lastUsageRead.IsZero() && time.Since(o.lastUsageRead) < usageInterval {
		return // what is on screen is no older than a poll would have left it
	}
	o.RefreshUsage()
}

// paneSeen is the focus state a pane's program should believe: some window is
// in the OS foreground AND that window has this pane focused. Both halves
// matter — a focused pane in a backgrounded app is not being watched, and
// neither is a background pane in a focused app.
//
// With views the two halves compose PER WINDOW rather than session-wide. The
// old form asked "is any window in front" and "is this the session's focused
// pane" separately, which with two windows would tell a pane in window A's
// workspace that it was focused because window B was in front. Answering it per
// connection also makes the multi-window case strictly better than the old one:
// two windows in front on two workspaces means two panes legitimately have
// focus, and each program is told the truth about itself.
func (o *orch) paneSeen(pid uint32) bool {
	for c := range o.conns {
		if !c.focused {
			continue
		}
		if id, ok := o.focusedFor(c); ok && uint32(id) == pid {
			return true
		}
	}
	return false
}

// syncAppFocus reconciles every pane program's believed focus (appFocused)
// with paneSeen, forwarding each transition as a focus report. Encoding is
// per-pane mode state (inputenc.Focus returns nil unless the program enabled
// DEC mode 1004), so panes that never asked receive nothing — but appFocused
// still tracks the truth for them, ready for the seed report the moment they
// do ask (see the pane_modes handler). This is what lets a TUI stop blinking
// its caret when the user switches away from the app: the window's blur
// arrives as a Focus up-message, and the focused pane's program hears CSI O.
func (o *orch) syncAppFocus() {
	// The usage poller asks the same question of the same two facts ("is any
	// window connected, and is any of them in front"), and every caller that
	// reaches here does so precisely because one of those may have just changed
	// — a Focus report, or a connection arriving or dying. Publishing from here
	// means a new call site cannot forget to, which is the failure that would
	// show up as a poller stuck at the wrong cadence for as long as the session
	// lasts.
	o.noteUsageAttention()
	for pid, rt := range o.panes {
		want := o.paneSeen(pid)
		if want == rt.appFocused {
			continue
		}
		rt.appFocused = want
		if rt.exited != nil {
			continue
		}
		if b := rt.enc.Focus(want); len(b) > 0 {
			o.hostOf(rt).send(orchestration.NewInput(rt.id, b))
		}
	}
}

// --- app.Backend adapters (the runtime-effect seam) --------------------------
//
// orch implements app.Backend so the protocol-neutral app.Dispatcher can drive
// it. Most are one-liners over existing orch/daemon methods; the async round-trip
// pair (StartRead/StartCapture) is above with the pending machinery. All run on
// the loop goroutine.

// Area is the primary view's grid — the answer for a caller with no window of
// its own. A browser command resolves against its own window's grid instead;
// see viewBackend in commands.go.
func (o *orch) Area() layout.Rect { return o.area }

// SetViewWorkspace moves the primary view to a workspace (app.Backend). It is
// the view-less half of workspace.focus: catctl, a hook action and a runbook
// step have no window, so "switch workspace" means the one the user last
// touched — which is what it has always meant, there being only one before.
func (o *orch) SetViewWorkspace(wsID string) { o.setViewWorkspace(nil, wsID) }

// ApplyModel reconciles the daemon and rebroadcasts the viewport after a
// model-mutating command.
func (o *orch) ApplyModel() { o.applyModel() }

// BroadcastLayout rebroadcasts just the viewport layout (focus/rename moved) and
// emits any structural event — a focus_changed for the focus commands that route
// here without touching the pane set (rename is a no-op diff). Focus and names
// are durable state, so the debounced save is armed too.
func (o *orch) BroadcastLayout() {
	if o.dropStaleFills() {
		// The focus left a pane that filled its window. It goes back to its
		// split's size, and sizes are what this function does not deal in.
		o.applyModel()
		return
	}
	o.syncPrimaryActive()
	// Moving focus can move a window's pane set even though the session's is
	// unchanged — pane.focus onto a pane in another workspace takes that window
	// with it, and focusing a different pane inside a zoomed tab changes what
	// the tab shows. Refreshing here is what keeps "the pane set did not
	// change" true of the SESSION without leaving a window streaming panes it
	// no longer displays.
	added, perClient := o.refreshViewport()
	for _, pid := range added {
		if rt := o.panes[pid]; rt != nil {
			rt.unseen = false
		}
	}
	o.broadcastLayouts()
	o.resyncViews(perClient)
	o.emitStructuralEvents()
	o.broadcastTitle()
	o.saveSoon()
}

// BroadcastPaneTitle pushes a pane's effective title if it is on screen; else it
// rides the chrome resend when the pane next becomes visible. The custom name it
// reflects (pane.rename) is durable, so the save is armed.
func (o *orch) BroadcastPaneTitle(pane uint32) {
	o.sendVisible(pane, browserproto.NewPaneTitle(pane, o.effectiveTitle(pane)))
	o.broadcastTitle()
	o.refreshTabNames() // a pane custom name is the top auto-name rung
	o.saveSoon()
}

// ScrollPane passes a scrollback delta to the pane's PTY.
func (o *orch) ScrollPane(pane uint32, delta int) error {
	rt := o.panes[pane]
	if rt == nil {
		return fmt.Errorf("unknown pane %d", pane)
	}
	// The daemon no longer holds an exited pane's emulator, so there is no
	// scrollback to move. Said here, in the words send_input uses, instead of
	// as a daemon "no such pane" the caller never sees.
	if rt.exited != nil {
		return fmt.Errorf("pane %d has exited", pane)
	}
	o.hostForPane(pane).send(orchestration.NewScrollViewport(pane, int32(delta)))
	return nil
}

// SendInput injects text into a pane's PTY (pane.send_input), addressed by pane
// id rather than riding focus like the browser Key/Paste path — an automation
// client targets panes the user isn't looking at. Text goes through the pane's
// own paste encoder, so bracketed-paste wrapping (and ghostty's control-byte
// sanitizing) tracks the foreground app's live modes; submit then synthesizes a
// real Enter press+release through the key encoder, which adapts to kitty/
// modifyOtherKeys/DECCKM state the same way a browser keystroke would. The
// release usually encodes to nothing and is skipped — it exists for apps that
// asked for release events (kitty report-event-types).
func (o *orch) SendInput(pane uint32, text string, submit bool) error {
	rt := o.panes[pane]
	if rt == nil {
		return fmt.Errorf("unknown pane %d", pane)
	}
	if rt.exited != nil {
		return fmt.Errorf("pane %d has exited", pane)
	}
	if text != "" {
		b, err := rt.enc.Paste(text)
		if err != nil {
			return fmt.Errorf("send_input: paste encode: %w", err)
		}
		if len(b) > 0 {
			o.sendTyped(rt, b)
		}
	}
	if submit {
		for _, kind := range []string{browserproto.KeyDown, browserproto.KeyUp} {
			b, err := rt.enc.Key(browserproto.Key{Code: "Enter", Key: "Enter", Kind: kind})
			if err != nil {
				return fmt.Errorf("send_input: enter encode: %w", err)
			}
			if len(b) > 0 {
				o.sendTyped(rt, b)
			}
		}
	}
	return nil
}

// sendTyped sends a pane input that belongs in whatever the user types into, as
// opposed to a mouse report or a focus report, and notes when.
func (o *orch) sendTyped(rt *paneRuntime, b []byte) {
	rt.typedAt = time.Now()
	o.hostOf(rt).send(orchestration.NewInput(rt.id, b))
}

// SendKeys presses keys in a pane (pane.send_keys), addressed by pane id like
// SendInput, but through the key encoder rather than the paste encoder: each
// stroke becomes the browser key event a person would have produced
// (inputenc.StrokeKeys), and each event is encoded as a press then a release
// under the pane's live keyboard modes. So the app reads typing — a kitty
// shift+Enter is CSI 13;2u, an "A" is shift+a — and nothing marks it a paste.
//
// Every byte is encoded before any is sent, and all of it leaves as ONE input
// message. Encoding first means a key the encoder refuses fails the call with
// nothing typed, rather than leaving half a prompt in the pane; one message
// keeps the strokes in order with nothing interleaved. Pacing is the caller's
// (wire.SendKeysParams): this runs on the loop goroutine and does not sleep.
func (o *orch) SendKeys(pane uint32, keys []app.KeyStroke) error {
	rt := o.panes[pane]
	if rt == nil {
		return fmt.Errorf("unknown pane %d", pane)
	}
	if rt.exited != nil {
		return fmt.Errorf("pane %d has exited", pane)
	}
	var out []byte
	for i, s := range keys {
		evs, ok := inputenc.StrokeKeys(s)
		if !ok {
			return fmt.Errorf("send_keys: key %d has no key event", i)
		}
		for _, ev := range evs {
			for _, kind := range []string{browserproto.KeyDown, browserproto.KeyUp} {
				ev.Kind = kind
				b, err := rt.enc.Key(ev)
				if err != nil {
					return fmt.Errorf("send_keys: key %d encode: %w", i, err)
				}
				out = append(out, b...)
			}
		}
	}
	if len(out) > 0 {
		o.sendTyped(rt, out)
	}
	return nil
}

// StageSpawn registers a one-shot spawn override for a pane the next
// applyModel will create (tab.create's optional command/cwd/env). Loop
// goroutine, and always dispatched before that applyModel — createPane is the
// sole consumer, so the plan can never be applied to an already-live pane.
func (o *orch) StageSpawn(pane uint32, ov app.SpawnOverride) {
	o.spawnPlans[pane] = ov
}

// PaneExists / DaemonConnected / PaneHostConnected gate the async round-trip
// commands. DaemonConnected reports the default host — the session-wide "is
// there a backend" answer, which is what a caller with no pane in hand (and
// every single-host session) means by it. PaneHostConnected answers for the
// machine a specific pane actually lives on, so a pane on a healthy host stays
// usable while another host is down; an unknown pane resolves to nopDaemon and
// therefore reports disconnected, which is the honest answer for it.
func (o *orch) PaneExists(pane uint32) bool { return o.panes[pane] != nil }
func (o *orch) DaemonConnected() bool       { return o.hostByID(o.defaultHost).connected() }
func (o *orch) PaneHostConnected(pane uint32) bool {
	return o.hostForPane(pane).connected()
}

// PaneMeta answers pane.list/pane.get's runtime-metadata merge from the pane's
// cached runtime state — no daemon round trip. The agent pair comes from
// effectiveAgent (the same hook-vs-detection arbitration the sidebar shows), so
// a control-API client sees exactly what the browser chrome does. An unknown
// pane returns the zero value; the dispatcher treats all-empty as a valid
// answer.
func (o *orch) PaneMeta(pane uint32) app.PaneMeta {
	rt := o.panes[pane]
	if rt == nil {
		return app.PaneMeta{}
	}
	// Host is resolved, not the raw model id: pane.list is what an automation
	// client picks a target from, and "which machine will this run on" must be
	// answerable without the client repeating catway's fallback rules.
	meta := app.PaneMeta{Title: rt.title, Cwd: rt.cwd, Host: o.paneHostID(pane)}
	agent, state := rt.effectiveAgent()
	if agent != "" {
		// The model rides the agent: it is resolved from that agent's transcript
		// (agentmodel.go), so reporting it for a pane with no agent would be
		// reporting a leftover.
		meta.Agent, meta.AgentState, meta.AgentModel = agent, state, rt.agentModel
		// The same session the history readers use (historySessionRef), so the
		// id a client sees is the one the model and prompts were read from.
		meta.AgentSession, meta.AgentSessionOrigin, _ = rt.sessionOrigin(agent)
		// The blank word the sidebar's dot is drawn from (agentblank.go), so a
		// drop picker can say "cleared" where the state alone says "idle".
		meta.AgentBlank = rt.blank
	}
	// The plugin pair is resolved the same way the sidebar resolves it
	// (agentsMsg), so pane.list and the sidebar always agree on what a pane
	// is. The agent label stays in Agent either way: pane.open_file finds the
	// editor by it. PluginType is how a client tells that editor from an
	// agent it can hand a prompt to (PaneMeta.IsDropAgent).
	var declared string
	meta.Plugin, declared = rt.plugin(o.session.PanePlugin(layout.PaneID(pane)))
	meta.PluginType, _ = o.resolvePluginType(o.EditorConfig(), agent, declared)
	return meta
}

// ReloadConfig re-reads the config file and re-renders the served page so its
// theme and copy-mode keybindings take effect on the next page load / browser
// connection. Server settings (addr, sockets, auth, tls) are fixed for the
// process's lifetime — they need a restart — so this deliberately re-applies
// only the front-end half, plus the two server-side settings that are no longer
// restart-only: hosts:, which is diffed against the running roster exactly as
// host.attach/host.detach diff it (a host added to the file is dialed, one
// removed is detached and its panes re-homed), and panes.reap_exited (and its
// siblings autoclose_exited and agent_refresh), which are nothing but numbers
// the next sweep or countdown reads. A missing config path or a
// parse/validate error leaves the current page in place and reports the failure
// to the caller. Runs on the loop goroutine; the HTTP handler reads o.page
// atomically.
func (o *orch) ReloadConfig() error {
	if o.cfgPath == "" || o.baseHTML == nil {
		log.Printf("catway: server.reload_config — no config file in use; nothing to reload")
		return nil
	}
	cfg, path, err := config.Load(o.cfgPath)
	if err != nil {
		dlog.Warnf("catway: server.reload_config failed: %v", err)
		return err
	}
	prevUI := o.cfg.UI
	o.cfg = cfg // keep config.get / config.set working from the reloaded state
	o.reapAfter = reapAfterFromConfig(cfg.Panes)
	o.autocloseAfter = autocloseAfterFromConfig(cfg.Panes)
	o.setModelSweep(agentRefreshFromConfig(cfg.Panes))
	page := renderPage(o.baseHTML, cfg)
	o.page.Store(&page)
	o.broadcastTheme() // the theme lands live everywhere; keybindings still need a reload
	o.broadcastUIPrefs(prevUI)
	// The roster is adopted after o.cfg, so a host that fails to build leaves the
	// reload otherwise applied and the previous roster running — the same
	// all-or-nothing guarantee applyHostRoster gives host.attach, scoped to the
	// hosts: section rather than to the whole file.
	if err := o.applyHostRoster(cfg.Hosts); err != nil {
		dlog.Warnf("catway: server.reload_config: hosts: %v (keeping the running roster)", err)
		return err
	}
	log.Printf("catway: reloaded config from %s — theme, ui and hosts applied live, keybindings apply to new page loads; other server settings need a restart", path)
	return nil
}

// Shutdown tells every browser we are going away, saves the session state, and
// — after a short, bounded final scrollback capture (WS3) — fires the
// process-exit hook (set by main). The persistent cathost daemon is a separate
// process and deliberately survives.
func (o *orch) Shutdown() {
	o.broadcast(browserproto.NewShutdown())
	if o.chat != nil {
		o.chat.Shutdown() // the ACP agent is ours alone; it must not outlive us
	}
	o.saveNow()
	o.beginFinalCapture(func() {
		if o.stop != nil {
			o.stop()
		}
	})
}

// --- Broadcasting ------------------------------------------------------------

func (o *orch) broadcast(m any) {
	b, err := browserproto.Marshal(m)
	if err != nil {
		dlog.Errorf("catway: marshal broadcast: %v", err)
		return
	}
	for c := range o.conns {
		o.enqueue(c, b)
	}
}

func (o *orch) send(c *client, m any) {
	b, err := browserproto.Marshal(m)
	if err != nil {
		dlog.Errorf("catway: marshal: %v", err)
		return
	}
	o.enqueue(c, b)
}

// effectiveTitle is what the browser should show for a pane: the user's custom
// name (pane.rename) when set, otherwise the terminal-reported title cached on
// the runtime.
func (o *orch) effectiveTitle(pid uint32) string {
	if name, ok := o.session.PaneCustomName(layout.PaneID(pid)); ok && name != "" {
		return name
	}
	if rt := o.panes[pid]; rt != nil {
		return rt.title
	}
	return ""
}

// appTitle is the app-level browser-tab title (WS8) for the session default —
// the primary view. Kept for the callers with no window of their own.
func (o *orch) appTitle() string { return o.titleFor(nil) }

// titleFor is the browser-tab title ONE window should show: its own focused
// pane's effective title when it has one, otherwise the workspace it is
// showing.
//
// Per window rather than broadcast, because with two windows on two projects a
// single shared title is wrong in both of them — and the browser tab strip (or
// the Mac window's title bar) is precisely where you look to tell two windows
// apart.
//
// A viewer is told the title of the window it looks through, whatever it has
// open itself. It uses this one to say which desk window that is, and the panes
// it opens each come with a title of their own.
func (o *orch) titleFor(c *client) string {
	wsID := o.viewWS(c)
	id, ok := o.focusedFor(c)
	if c != nil && c.viewer {
		id, ok = o.session.FocusedPaneIn(wsID)
	}
	if ok {
		if t := o.effectiveTitle(uint32(id)); t != "" {
			return t
		}
	}
	if ws := o.workspaceByID(wsID); ws != nil {
		return ws.DisplayName()
	}
	return ""
}

// broadcastTitle pushes the app title to every browser when it changed —
// called after anything that can move focus or retitle the focused pane.
func (o *orch) broadcastTitle() {
	for c := range o.conns {
		if t := o.titleFor(c); t != c.view.title {
			c.view.title = t
			o.send(c, browserproto.NewTitle(t))
		}
	}
	// The session-default title is tracked too, for a session with nobody
	// connected (a headless run, a test) — and so the value stays meaningful
	// for anything that asks what the session is called.
	o.lastTitle = o.appTitle()
}

// sendPaneChrome resends a pane's cached chrome to ONE connection — the window
// that just gained the pane in its viewport, or one that just registered. It is
// per connection rather than a broadcast because a viewport switch is now a
// per-window event: the other windows are showing something else and have no
// use for this pane's title, cwd or branch.
//
// A nil connection broadcasts to all, which is what the pre-view world did and
// what the daemon-reconnect path (where every window's picture is suspect)
// still wants.
func (o *orch) sendPaneChrome(c *client, pid uint32) {
	rt := o.panes[pid]
	if rt == nil {
		return
	}
	out := func(m any) {
		if c == nil {
			o.broadcast(m)
			return
		}
		o.send(c, m)
	}
	out(browserproto.PaneModes{T: browserproto.MsgPaneModes, Pane: pid,
		Mouse: rt.modes.MouseMode != terminal.MouseNone, AltScreen: rt.modes.AlternateScreen,
		Kitty: rt.modes.KittyKeyboardFlags})
	if t := o.effectiveTitle(pid); t != "" {
		out(browserproto.NewPaneTitle(pid, t))
	}
	if rt.cwd != "" {
		out(browserproto.NewPaneCwd(pid, rt.cwd))
	}
	if rt.branch != "" {
		out(browserproto.NewPaneBranch(pid, rt.branch))
	}
	if agent, state := rt.effectiveAgent(); agent != "" {
		// Seen, because the window that gained the pane is looking at it. The
		// tiles of an agent grid are the exception (paneWatched).
		seen := c == nil || c.view.grid == nil || !rt.unseen
		out(o.paneAgentMsg(rt, agent, state, seen))
	}
	if rt.exited != nil {
		// With whatever is LEFT of the auto-close countdown, not a fresh one: a
		// window that opens partway through draws the remainder, and the pane
		// still closes when the server's single timer says so. autocloseLeft is 0 for
		// every pane not counting down, which is the plain exit message.
		out(o.paneExitedMsg(pid, *rt.exited, o.autocloseLeft(rt)))
	}
}

// broadcastPaneChrome is sendPaneChrome to every connection.
func (o *orch) broadcastPaneChrome(pid uint32) { o.sendPaneChrome(nil, pid) }

// enqueue delivers bytes to a connection's writer, dropping the connection if
// it can't keep up. Loop-goroutine only.
func (o *orch) enqueue(c *client, b []byte) {
	if _, ok := o.conns[c]; !ok {
		return
	}
	select {
	case c.out <- b:
		c.queued.Add(int64(len(b)))
	default:
		dlog.Warnf("catway: dropping slow browser connection")
		o.dropConn(c)
	}
}

// dropConn removes a connection and closes its writer queue. Idempotent and
// loop-goroutine only, so the queue is closed exactly once.
func (o *orch) dropConn(c *client) {
	if _, ok := o.conns[c]; !ok {
		return
	}
	delete(o.conns, c)
	o.forgetFocusOrder(c)
	close(c.out)
	// Closing a window never mutates the session (decision 8): the workspace it
	// was showing keeps running exactly as a workspace you switched away from,
	// and its area is remembered so the next window on it opens the same shape.
	// The one session-level effect is that the primary view may have moved,
	// which syncPrimaryActive picks up on the next model touch — and here, so a
	// save landing before then records the surviving window's workspace.
	o.syncPrimaryActive()
	// Only flag it. Broadcasting the census from here would re-enter: dropConn's
	// hottest caller is enqueue, which is itself running inside a broadcast loop
	// over o.conns — so the census would iterate a map the outer range is still
	// walking, and could drop a second connection mid-flight. flushClients runs
	// it once the stack has unwound.
	o.connsDirty = true
}

// clientsMsg is the current census. Sizers counts the connections that declared
// a grid (Init without viewer): those are the ones o.area actually reflects, so
// "2 clients, 1 sizer" reads as one desktop and one phone along for the ride.
func (o *orch) clientsMsg() browserproto.Clients {
	sizers := 0
	primary := o.primaryView()
	views := make([]browserproto.ClientView, 0, len(o.conns))
	for c := range o.conns {
		if !c.viewer {
			sizers++
		}
		views = append(views, browserproto.ClientView{
			// The RESOLVED workspace, not c.view.ws: a viewer follows the
			// primary and a stale id falls back, and a client rendering "also
			// open in another window" needs the workspace actually on screen.
			Workspace: o.viewWS(c),
			Cols:      c.view.area.Width,
			Rows:      c.view.area.Height,
			Focused:   c.focused,
			Viewer:    c.viewer,
			Primary:   c == primary,
			Conn:      c.id,
			Addr:      c.addr,
			Local:     c.local,
			Client:    c.label,
			Since:     unixOrZero(c.since),
			Grant:     c.grant,
		})
	}
	// Sorted so a census is a function of the connection set and not of Go's map
	// iteration order — otherwise every flush looks like a change to a client
	// diffing the list.
	slices.SortFunc(views, func(a, b browserproto.ClientView) int {
		if a.Workspace != b.Workspace {
			return strings.Compare(a.Workspace, b.Workspace)
		}
		switch {
		case a.Primary != b.Primary:
			if a.Primary {
				return -1
			}
			return 1
		case a.Cols != b.Cols:
			return int(a.Cols) - int(b.Cols)
		case a.Rows != b.Rows:
			return int(a.Rows) - int(b.Rows)
		default:
			// Two otherwise-identical views (two phones on one workspace)
			// tie on every key above, which would leave their order to the
			// map now that the rows are told apart by Conn/Addr/Client. The
			// connection id breaks the tie, oldest first.
			return cmpU64(a.Conn, b.Conn)
		}
	})
	return browserproto.NewClientsWithViews(len(o.conns), sizers, o.area.Width, o.area.Height, views)
}

// unixOrZero is t in Unix seconds, or 0 for the zero time — a client built by
// hand in a test has no since, and 0 is what omitempty drops.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// flushClients broadcasts the census if the connection set (or the grid it
// reports) changed during the mailbox closure that just ran. Called from the
// loop between closures, which is the only place guaranteed not to be inside a
// broadcast.
//
// The loop is deliberate rather than a single send: the broadcast can itself
// drop a wedged connection (enqueue → dropConn), re-flagging mid-flush and
// leaving a census on the wire that is already wrong. Each extra pass follows a
// strict decrease in len(o.conns), so it terminates — at worst when the last
// connection is gone.
func (o *orch) flushClients() {
	dirty := o.connsDirty
	for o.connsDirty {
		o.connsDirty = false
		o.broadcast(o.clientsMsg())
	}
	// A changed connection set can change the "is anyone looking" aggregate —
	// the last focused window leaving is a blur no Focus message will ever
	// report. Deferred here with the census, and for the same reason: dropConn
	// runs mid-broadcast, where no further sends should be triggered.
	if dirty {
		o.syncAppFocus()
	}
}

// --- Browser connections -----------------------------------------------------

// WebSocket keepalive. Nothing below the application protocol notices a peer
// that stops existing without closing its socket — a phone that walks out of
// signal, a laptop that suspends, a NAT that forgets the mapping — so without
// this a dead connection stays in o.conns forever, holding its writer goroutine
// and its per-pane translators.
//
// The server pings on an interval and requires the peer to produce *something*
// within wsReadTimeout: a pong, or any up-message. Both refresh the deadline.
//
//	t= 0s  ─ping──►  ◄──pong──   read deadline pushed to t=90s
//	t=30s  ─ping──►  ◄──pong──   read deadline pushed to t=120s
//	t=60s  ─ping──►      ✗       (peer gone; nothing refreshes the deadline)
//	t=90s  ─ping──►      ✗
//	t=120s               ✗       ReadMessage fails ─► serve returns ─► dropConn
//
// Three unanswered pings before the reap, so a brief cellular stall or a tab
// that resumes quickly is not punished. wsWriteTimeout is the other half: a
// half-open socket accepts writes into the kernel buffer until it fills, then
// blocks forever, which would park the writer goroutine past any read deadline.
const (
	wsPingInterval = 30 * time.Second
	wsReadTimeout  = 90 * time.Second
	wsWriteTimeout = 10 * time.Second
)

// client is one connected browser. The writer goroutine is the only WSConn
// writer; trans (per-pane frame translators) is touched only in the loop.
//
// viewer mirrors Init.Viewer: this connection watches the session without
// owning its geometry. Written once in serve before the client is published to
// the loop, then read-only — so no synchronisation, and the writer goroutine
// never sees a half-built client.
type client struct {
	o      *orch
	ws     *rweb.WSConn
	out    chan []byte
	pong   chan []byte // ping payloads to echo back; see serve's ping handler
	viewer bool
	// shift mirrors wire.FeaturePaneShift in Init.Features: this client can
	// apply a scrolled diff (PaneDiff.Shift). Set like viewer, before the
	// client is published to the loop, and read-only after.
	shift bool
	trans map[uint32]*browserproto.FrameTranslator
	// Backpressure (backpressure.go). queued is the bytes handed to the
	// writer and not yet written — added on the loop, subtracted by the
	// writer. behind is set while frames are being held back and no catch-up
	// has been posted yet. stale is the panes whose frames were held back;
	// loop-goroutine only.
	queued atomic.Int64
	behind atomic.Bool
	stale  map[uint32]bool
	// view is what this window is looking at: its workspace, its grid, and the
	// pane set it streams (view.go). It is the per-connection half of what used
	// to be one shared viewport, and it is the reason two windows can now show
	// two projects without switching each other. Loop-goroutine only, except
	// for the initial ws/visible written in serve before publication.
	view view
	// focused is this window's OS-level focus, per its Focus reports. Starts
	// true in registerConn: a browser that just connected is in front until it
	// says otherwise, which keeps clients that never report (older pages, ctl
	// harnesses) behaving as the pre-Focus world did. Loop-goroutine only.
	focused bool
	// Identity, for the connections list (the census's per-view Conn, Addr,
	// Local, Client and Since). All of it is fixed in serve before the client
	// is published to the loop and read-only after, like viewer. None of it is
	// an authority: auth was settled at the door, and label is whatever the
	// client chose to call itself.
	id    uint64
	addr  string
	local bool
	label string
	since time.Time
	// grant is the id of the device grant that admitted this connection, or
	// "" when the password, a session or the cookie did. Unlike label it is
	// an authority-backed identity: the guard read it off the credential.
	grant string
}

// connSeq numbers connections for the census. Process-wide and never reset, so
// an id is never reused within a catway's life: a client matching its
// Welcome.Conn against a later census cannot mistake a newer connection for
// itself. Atomic because serve runs on each connection's own goroutine.
var connSeq atomic.Uint64

// peerAddr reduces a connection's remote address to what the connections list
// shows: the bare IP of a network peer, or local=true for one on this machine.
//
// "This machine" covers loopback TCP and anything that is not TCP at all (a
// unix-socket listener has no IP to show, and nothing outside the host can
// reach one). The port is dropped on purpose: it is the peer's ephemeral
// source port, a new number on every reconnect, and noise to a reader.
func peerAddr(a net.Addr) (addr string, local bool) {
	if a == nil {
		return "", true
	}
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		host, _, err := net.SplitHostPort(a.String())
		if err != nil {
			return "", true
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return "", true
		}
		tcp = &net.TCPAddr{IP: ip}
	}
	if tcp.IP.IsLoopback() {
		return "", true
	}
	// An IPv4 peer on a dual-stack listener arrives as ::ffff:a.b.c.d;
	// String() already prints the 4-byte form for those.
	return tcp.IP.String(), false
}

// clientLabelMax caps Init.Client. The label is display text echoed to every
// connected window in each census, so an unbounded one would let a client make
// every census arbitrarily large.
const clientLabelMax = 64

// cleanClientLabel trims and bounds a self-reported client label. Control
// characters are dropped rather than escaped: the label is shown in a single
// line of UI and a newline or escape there has no legitimate use.
func cleanClientLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > clientLabelMax {
		s = string(r[:clientLabelMax])
	}
	return s
}

func (c *client) translator(pid uint32) *browserproto.FrameTranslator {
	t := c.trans[pid]
	if t == nil {
		t = browserproto.NewFrameTranslator(pid)
		if c.shift {
			t.AllowShift()
		}
		c.trans[pid] = t
	}
	return t
}

// installKeepalive wires the read half of the keepalive onto the connection.
// Both handlers run on whichever goroutine is inside ReadMessage, so they must
// never touch the write side directly — hence the hop through c.pong.
//
// Call before starting the writer, and only from the reading goroutine.
func (c *client) installKeepalive() {
	// A pong never surfaces from ReadMessage — rweb dispatches control frames
	// inside its own frame loop — so an otherwise silent peer's only proof of
	// life has to refresh the deadline from here.
	c.ws.SetPongHandler(func([]byte) error {
		return c.ws.SetReadDeadline(time.Now().Add(wsReadTimeout))
	})
	// Answer the peer's pings from the writer goroutine rather than rweb's
	// default handler, which would reply inline and make the reader a second
	// writer of the socket. Browsers never ping, but a native client keeping
	// its own liveness clock will.
	c.ws.SetPingHandler(func(data []byte) error {
		// RFC 6455 §5.5.3: the pong echoes the ping's payload. Copy it — the
		// buffer belongs to rweb's reader and is reused past this call.
		select {
		case c.pong <- append([]byte(nil), data...):
		default: // pinging faster than we can answer needs no help from us
		}
		return nil
	})
}

// writer is the sole writer of this connection's socket: down-messages,
// keepalive pings, and the pongs owed for the peer's pings all funnel through
// here. Keeping them on one goroutine is what makes the per-write deadline
// safe to set — rweb applies ws.writeDeadline inside the write path without
// holding its write mutex, so setting it from a second goroutine would race.
func (c *client) writer() { c.writeLoop(wsPingInterval) }

// writeLoop is writer with the ping cadence injected, so tests need not wait
// out the production interval.
func (c *client) writeLoop(pingEvery time.Duration) {
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()

	for {
		select {
		case b, ok := <-c.out:
			if !ok { // dropConn closed the queue: a clean, deliberate goodbye
				_ = c.ws.Close(1000, "bye")
				return
			}
			// Take whatever else is already queued along with it, so a burst
			// (a frame per visible pane on the same tick, chrome behind them)
			// goes out as one write instead of one per message.
			batch, closed := c.drainQueued(b)
			sent := c.writeBatch(batch)
			n := 0
			for _, m := range batch {
				n += len(m)
			}
			c.wrote(n)
			if !sent {
				return
			}
			if closed {
				_ = c.ws.Close(1000, "bye")
				return
			}
		case data := <-c.pong:
			if !c.write(rweb.PongMessage, data) {
				return
			}
		case <-ping.C:
			// A nil payload: RFC 6455 §5.5.2 allows it, and we correlate
			// nothing — any pong at all is the liveness signal.
			if !c.write(rweb.PingMessage, nil) {
				return
			}
		}
	}
}

// Batch bounds for drainQueued: enough to cover a tick's worth of frames and
// chrome for a busy window, small enough that one batch never sits on the
// socket much longer than a single large frame would.
const (
	maxWriteBatch      = 64
	maxWriteBatchBytes = 1 << 20
)

// drainQueued returns first plus the messages already waiting behind it, up to
// the batch bounds, without blocking. closed reports that the queue was
// closed while draining — the goodbye comes after the batch.
func (c *client) drainQueued(first []byte) (batch [][]byte, closed bool) {
	batch = [][]byte{first}
	size := len(first)
	for len(batch) < maxWriteBatch && size < maxWriteBatchBytes {
		select {
		case b, ok := <-c.out:
			if !ok {
				return batch, true
			}
			batch = append(batch, b)
			size += len(b)
		default:
			return batch, false
		}
	}
	return batch, false
}

// writeBatch is write for several text messages at once: one WebSocket
// message each, one write to the socket for all of them (rweb's
// WriteMessages), under one fresh deadline.
func (c *client) writeBatch(batch [][]byte) bool {
	if len(batch) == 1 {
		return c.write(rweb.TextMessage, batch[0])
	}
	_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	if err := c.ws.WriteMessages(rweb.TextMessage, batch...); err != nil {
		c.o.post(func() { c.o.dropConn(c) })
		return false
	}
	return true
}

// write sends one frame under a fresh deadline, asking the loop to drop this
// connection if it fails. Reports whether the writer should keep running.
//
// The connection is *not* closed here. A write failure means the read side is
// doomed too, and it will notice on its own — either immediately (a real socket
// error) or at wsReadTimeout — whereupon serve's deferred Close runs on the
// goroutine that owns the read half.
func (c *client) write(mt rweb.MessageType, b []byte) bool {
	_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	if err := c.ws.WriteMessage(mt, b); err != nil {
		c.o.post(func() { c.o.dropConn(c) })
		return false
	}
	return true
}

// serve runs one browser session: the init handshake (synchronous), then the
// up-message read loop that posts each message onto the orchestrator loop.
func (o *orch) serve(ws *rweb.WSConn) error {
	defer ws.Close(1000, "bye")

	// The handshake gets a deadline of its own: a peer that completes the HTTP
	// upgrade and then says nothing owns this goroutine until the process dies.
	// Reusing wsReadTimeout rather than a tighter bound leaves room for a first
	// message crossing a slow link.
	_ = ws.SetReadDeadline(time.Now().Add(wsReadTimeout))

	first, err := ws.ReadMessage()
	if err != nil {
		return nil
	}
	up, err := browserproto.DecodeUp(first.Data)
	init, ok := up.(*browserproto.Init)
	if err != nil || !ok {
		b, _ := browserproto.Marshal(browserproto.NewWelcome("first message must be init"))
		_ = ws.WriteMessage(rweb.TextMessage, b)
		return nil
	}
	if init.V != browserproto.ProtocolVersion {
		b, _ := browserproto.Marshal(browserproto.NewWelcome(
			fmt.Sprintf("protocol version %d unsupported (server speaks %d)", init.V, browserproto.ProtocolVersion)))
		_ = ws.WriteMessage(rweb.TextMessage, b)
		return nil
	}

	c := &client{o: o, ws: ws, out: make(chan []byte, 512),
		pong:   make(chan []byte, 4),
		viewer: init.Viewer,
		shift:  slices.Contains(init.Features, wire.FeaturePaneShift),
		trans:  make(map[uint32]*browserproto.FrameTranslator),
		id:     connSeq.Add(1),
		label:  cleanClientLabel(init.Client),
		since:  time.Now()}
	c.addr, c.local = peerAddr(ws.RemoteAddr())
	// The guard that admitted this socket is still blocked in ctx.Next() under
	// it (serveDeviceSocket), so its record is present for the whole of serve.
	c.grant = o.deviceSockets.grantOf(ws.LocalAddr(), ws.RemoteAddr())
	// The view is set before the client is published to the loop, like viewer:
	// the writer goroutine must never see a half-built client. registerConn
	// fills in the grid, which only it knows to accept or ignore.
	c.view = view{ws: init.Workspace, visible: map[uint32]bool{}}

	c.installKeepalive()
	go c.writer()
	o.post(func() { o.registerConn(c, init) })

	for {
		// Refreshed per read, not just per pong, so a peer that talks but whose
		// pongs are lost stays connected.
		_ = ws.SetReadDeadline(time.Now().Add(wsReadTimeout))
		m, err := ws.ReadMessage()
		if err != nil {
			break
		}
		if m.Type != rweb.TextMessage {
			continue
		}
		up, err := browserproto.DecodeUp(m.Data)
		if err != nil {
			if !errors.Is(err, browserproto.ErrUnknownType) {
				dlog.Warnf("catway: bad up message: %v", err)
			}
			continue // spec §1: unknown types are dropped
		}
		o.post(func() { o.handleUp(c, up) })
	}
	o.post(func() { o.dropConn(c) })
	return nil
}

// registerConn adds a connection, applies its reported grid, and pushes the
// initial viewport state (welcome, layout, cached chrome, agents) plus a full
// frame per visible pane. Loop-goroutine only.
func (o *orch) registerConn(c *client, init *browserproto.Init) {
	c.focused = true // in front until its first Focus report says otherwise
	o.conns[c] = struct{}{}
	o.connsDirty = true
	if c.view.visible == nil {
		c.view.visible = map[uint32]bool{} // a test may build the client by hand
	}
	if c.view.ws == "" {
		c.view.ws = init.Workspace
	}
	// A window that just opened is the one in front, so it becomes the primary
	// view — matching c.focused above, and matching what a user means by
	// opening a window. A viewer joins the list too but can never be primary
	// (primaryView skips them); keeping it there costs nothing and means the
	// list is simply "every connection, most recently focused first".
	o.noteFocusOrder(c)
	// A viewer declares no geometry: neither the cell grid nor the cell pixel
	// metrics. Skipping the metrics matters as much as skipping the grid — they
	// ride β create_pane/resize (see syncDaemon and the split path), so a phone's
	// cell size would reach every pane's TERM even though its grid did not.
	if !c.viewer {
		if init.Cols > 0 && init.Rows > 0 {
			c.view.area = layout.Rect{Width: init.Cols, Height: init.Rows}
			// The grid lands on the workspace this window is showing, not on
			// the session: a second window opening on another project must not
			// reflow the first one's panes.
			o.noteViewArea(c)
		}
		o.noteCellSize(init.CellWPx, init.CellHPx)
	}
	// A page that lost its socket with the agent grid up asks for it back. The
	// agents may not be known yet (a catway restart), in which case the window
	// opens on its workspace and the grid follows. A viewer's opens regardless,
	// and fills as the agents turn up.
	if a := init.AgentGrid; a != nil {
		area := layout.Rect{Width: a.Cols, Height: a.Rows}
		if !o.openAgentGrid(c, area, a.Max, a.Pane) {
			c.view.gridWant = &gridWant{area: area, max: a.Max, pane: a.Pane, until: time.Now().Add(gridWantFor)}
		}
	} else if f := init.Fill; f != nil && !c.viewer {
		// Likewise a page that a pane was filling. Only if the pane is still the
		// one it types into: this restores what was on screen and moves nothing.
		c.view.fill = &paneFill{pane: f.Pane, area: layout.Rect{Width: f.Cols, Height: f.Rows}}
		if !o.fillHolds(c) {
			c.view.fill = nil
		}
	}
	o.syncPrimaryActive()
	// Seed the window's focus-location history: entry zero is "where the
	// window opened", so the first jump elsewhere has somewhere to go back to.
	o.noteNav(c, "")
	o.syncDaemon() // the new grid may resize panes
	o.refreshViewport()

	// The welcome carries this connection's census id, so the page can find
	// its own row in the connections list (wire.Welcome.Conn).
	welcome := browserproto.NewWelcome("")
	welcome.Conn = c.id
	o.send(c, welcome)
	o.send(c, o.viewportLayoutFor(c))
	// This window's panes, not the session's: a connection that opened on w2
	// gets w2's chrome and frames, and hears nothing about w1.
	for _, id := range o.viewPanes(c) {
		pid := uint32(id)
		rt := o.panes[pid]
		if rt == nil {
			continue
		}
		// Effective titles, cwd, branch, agent, exit — the same cached chrome a
		// pane entering the viewport gets, which is what sendPaneChrome is.
		o.sendPaneChrome(c, pid)
		c.translator(pid).Reset()
		o.hostOf(rt).send(orchestration.NewRequestResync(pid))
	}
	o.send(c, o.agentsMsg())
	// The git-sync rollup, when a sweep has already produced one. Gated on
	// non-empty for the reason the history is: a session with no local git
	// checkout in it never has anything to say here, and sending an empty list
	// would only make every window re-render its workspace rows on connect.
	// A window that arrives before the first sweep gets the rollup from the
	// broadcast that sweep ends with.
	if m := o.workspaceGitMsg(); len(m.Workspaces) > 0 {
		o.send(c, m)
	}
	// The roster before the first frame settles: the host badges the layout
	// already carries are only drawn once the client knows how many hosts there
	// are, so sending it later would flash them in.
	o.send(c, o.hostsMsg())
	// The command history, when there is one. Gated on non-empty so a session
	// with no shell integration installed never sends the message at all, which
	// is what keeps its sidebar section from appearing empty.
	if m, ok := o.historyMsg(); ok {
		o.send(c, m)
	}
	if m, ok := o.usageMsg(); ok {
		o.send(c, m)
	}
	// The macro recorder, always — including the idle case. This window may be
	// a RECONNECT of one that was showing an armed indicator when the socket
	// dropped, and the page it is drawing was never reloaded, so "nothing to
	// say" would leave the indicator lit over a recording that has since been
	// stopped from somewhere else.
	o.send(c, o.recordMsg())
	// The runs in flight, always, for the same reason and with the same failure
	// if it were skipped: a window reconnecting into a session that is running
	// `deploy` has no other way to learn it, and one reconnecting across the END
	// of a run would keep a row marked for a run that finished while it was away.
	o.send(c, o.runbookRunsMsg())
	// The plugin notice, always, for the same reason as the two above: a
	// window reconnecting across a dismiss (or an install) has a mark to turn
	// off.
	o.send(c, o.pluginNoticeMsg())
	// The "ui" section, always: the page baked window.__catsUI in when it
	// loaded, and a window reconnecting after a catway restart (or a dropped
	// socket) may have missed a change made elsewhere meanwhile. The page
	// applies only what differs from its copy, so for every other connect this
	// changes nothing.
	o.send(c, o.uiPrefsMsg())
	if o.chat != nil {
		// The whole chat model in one message — a client joining
		// mid-conversation (or mid-permission-prompt) starts converged.
		o.send(c, o.chat.Snapshot())
	}
	c.view.title = o.titleFor(c)
	o.send(c, browserproto.NewTitle(c.view.title))
	if !o.hostByID(o.defaultHost).connected() {
		o.send(c, browserproto.NewError(0, "cathost daemon not connected — retrying"))
	}
}

// --- Up-message handling (loop goroutine) ------------------------------------

// inputTarget resolves the pane a key or paste should reach, or nil to drop it.
//
// pane == 0 is the historical path, byte for byte: route to the session's
// focused pane. That is what every browser sends, so the desktop is untouched
// by this field existing.
//
// A non-zero pane addresses one directly — the pattern Mouse has always used —
// and clears two gates that focus-routed input has no need of:
//
//   - Visible, the same rule Mouse takes. Frames stream only for visible panes,
//     so visibility is the client's freshness proof: you may type where the
//     server recently told you it was streaming, not into a pane you last saw
//     three workspace switches ago.
//   - workspace.lock, the same rule pane.send_input takes (internal/app/
//     commands.go). Without it, a client wanting past a stated guardrail would
//     simply send key{pane:N} instead of pane.send_input — a real bypass of a
//     real safety feature, and one we would have introduced ourselves.
//
// A refusal is silent, as Mouse's is; the alternative is an error toast per
// keystroke. Nothing is left to guess at: layout.workspaces[].locked already
// names every locked workspace, and the viewport's pane set is what visibility
// means, so a client can render the refusal before it types.
func (o *orch) inputTarget(c *client, pane uint32) *paneRuntime {
	if pane == 0 {
		// The focused pane OF THE WINDOW THAT TYPED, not of the session. This
		// is the whole point of a view for input: window B's keystrokes go
		// where window B's cursor is, however window A has moved on.
		id, ok := o.focusedFor(c)
		if !ok {
			return nil
		}
		pane = uint32(id)
	} else {
		// "Visible" is now "visible in THIS window": frames stream per view, so
		// a window's freshness proof is its own viewport and not some other
		// window's. A client with no view at all (a test, an internal caller)
		// falls back to the union, which is what it used to mean.
		if !o.viewSees(c, pane) {
			return nil
		}
		if ws := o.session.PaneWorkspace(layout.PaneID(pane)); ws != nil && ws.Locked {
			return nil
		}
	}
	rt := o.panes[pane]
	if rt == nil || rt.exited != nil {
		return nil
	}
	return rt
}

func (o *orch) handleUp(c *client, up any) {
	switch m := up.(type) {
	case *browserproto.Key:
		rt := o.inputTarget(c, m.Pane)
		if rt == nil {
			return
		}
		if b, err := rt.enc.Key(*m); err != nil {
			dlog.Warnf("catway: key encode: %v", err)
		} else if len(b) > 0 {
			o.sendTyped(rt, b)
		}

	case *browserproto.Mouse:
		rt := o.panes[m.Pane]
		if rt == nil || rt.exited != nil || !o.viewSees(c, m.Pane) {
			return
		}
		// A click goes to the program as well as to the focus, so a tile that
		// refuses the focus has to refuse the click. It still scrolls.
		if c != nil && c.view.grid != nil && m.Kind != browserproto.MouseWheel && o.focusableTile(c, m.Pane) != nil {
			return
		}
		b, err := rt.enc.Mouse(*m)
		if err != nil {
			dlog.Warnf("catway: mouse encode: %v", err)
			return
		}
		switch {
		case len(b) > 0:
			o.hostOf(rt).send(orchestration.NewInput(rt.id, b))
		case m.Kind == browserproto.MouseWheel && m.DY != 0:
			o.hostOf(rt).send(orchestration.NewScrollViewport(rt.id, int32(m.DY)))
		}

	case *browserproto.Paste:
		rt := o.inputTarget(c, m.Pane)
		if rt == nil {
			return
		}
		if b, err := rt.enc.Paste(m.Data); err != nil {
			dlog.Warnf("catway: paste encode: %v", err)
		} else if len(b) > 0 {
			o.sendTyped(rt, b)
		}

	case *browserproto.Focus:
		// Viewers count: a phone in the foreground is somebody looking, even
		// if it never owns the geometry.
		if c == nil {
			return
		}
		// Coming forward makes this the most recently touched window, and
		// therefore the primary view — the one catctl, hook actions and every
		// viewer resolve "the focused pane" through. The report was already on
		// the wire for the pane-program focus below; this is bookkeeping on it,
		// not a new signal.
		//
		// Checked BEFORE the no-op guard, and against the primary rather than
		// against c.focused: a window that never reported a blur (it connected
		// while already in front, or an older page that only reports focus-in)
		// would otherwise be unable to claim the primary at all, and the whole
		// session would keep resolving through a window the user has left.
		cameForward := false
		if m.Focused {
			if o.primaryView() != c {
				cameForward = true
				o.noteFocusOrder(c)
				o.syncPrimaryActive()
				o.connsDirty = true // the census carries the primary flag
			}
			// The window in front owns its workspace's grid (areaFor), so
			// record that grid as the workspace's last-known one too. Otherwise
			// the panes snap back to some other window's size the moment this
			// one is alt-tabbed away from, which is the opposite of what
			// focused-window-wins is for.
			o.noteViewArea(c)
		}
		if c.focused == m.Focused {
			// Recency alone decides who sizes a pane that is a tile in one window
			// and a split in another (sizeWindowPanes), so a window that came
			// forward without its focus bit moving still has to be reconciled.
			if cameForward && o.sizeContested(c) {
				o.applyModel()
			}
			return
		}
		c.focused = m.Focused
		o.connsDirty = true // the census carries each view's focus
		// Focused window wins on sizing (areaFor), so coming forward or going
		// away can change the grid of a workspace TWO windows are showing.
		// Reconciled only in that case: a focus report is otherwise pure
		// bookkeeping, and reflowing every pane on every alt-tab would be a
		// resize storm for a session that has one window, which is most of them.
		if o.sharedSizerWorkspace(o.viewWS(c)) || o.sizeContested(c) {
			o.applyModel()
		}
		o.syncAppFocus()

	case *browserproto.Raw:
		id, ok := o.focusedFor(c)
		// The exited check is inputTarget's, which Key/Mouse/Paste go through
		// and Raw does not; bytes for a dead pane would come back as a daemon
		// "no such pane".
		if rt := o.panes[uint32(id)]; ok && rt != nil && rt.exited != nil {
			ok = false
		}
		if ok && len(m.Data) > 0 {
			o.hostForPane(uint32(id)).send(orchestration.NewInput(uint32(id), m.Data))
		}

	case *browserproto.Resize:
		// A viewer that rotates its phone must not reflow the desktop's panes.
		// Gating here as well as at init is the point: the declaration is made
		// once, but resize is the message that would arrive forever after.
		if c.viewer || m.Cols == 0 || m.Rows == 0 {
			return
		}
		// The resize lands on this window's view and, through it, on the
		// workspace this window is showing — not on the session. Two windows on
		// two workspaces no longer reflow each other; two windows on one still
		// do, last reporter winning, which is the documented mirroring case
		// (decision 5).
		//
		// With the agent grid on, the report is of the grid's cells: it has its
		// own font size, and the workspace underneath keeps the area it had. The
		// same goes for a pane that fills the window: these are the window's cells
		// without its chrome, and only that pane is laid out against them.
		if g := c.view.grid; g != nil {
			g.area = layout.Rect{Width: m.Cols, Height: m.Rows}
		} else if f := c.view.fill; f != nil {
			f.area = layout.Rect{Width: m.Cols, Height: m.Rows}
		} else {
			c.view.area = layout.Rect{Width: m.Cols, Height: m.Rows}
			o.noteViewArea(c)
		}
		o.noteCellSize(m.CellWPx, m.CellHPx)
		o.connsDirty = true // Clients carries the grid; it just changed
		o.applyModel()

	case *browserproto.Image:
		o.send(c, browserproto.NewError(0, "image paste is not supported by the catway spike"))

	case *browserproto.Cmd:
		o.handleCmd(c, m)
	}
}
