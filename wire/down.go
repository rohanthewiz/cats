package wire

import (
	"encoding/json"
	"time"
)

// --- Session (§2) -------------------------------------------------------------

// Optional server capabilities, advertised in Welcome.Caps. These name
// behaviours added within a protocol version — additive changes that an older
// server silently ignores rather than rejects.
//
// A capability is only listed once the server actually honours it, because the
// whole point is to let a client tell "the server obeyed my field" from "the
// server dropped it on the floor". Guessing wrong about CapKeyPane in
// particular means keystrokes going to the wrong pane, which is worse than
// keystrokes going nowhere.
const (
	// CapViewer: Init.Viewer is honoured — a viewer neither sizes the session
	// grid nor resizes it later.
	CapViewer = "viewer"
	// CapKeyPane: Key.Pane and Paste.Pane are honoured — input can be addressed
	// to a pane instead of riding the shared focus.
	CapKeyPane = "key.pane"
	// CapClients: the server pushes the Clients census on connect/disconnect.
	CapClients = "clients"
	// CapChat: the server serves the ACP chat surface — chat.* commands are
	// routed and chat_* messages flow. Without it a client should hide its
	// chat UI rather than let chat.send vanish into an unknown-command error.
	CapChat = "chat"
	// CapWindow: Init.Workspace is honoured — a connection is a view with its
	// own workspace, so workspace.focus moves only the window that sent it and
	// a resize reshapes only the workspace that window is showing. Without it,
	// opening a second window on another workspace fights the first, which is
	// exactly the failure a client cannot detect after the fact.
	CapWindow = "window"
	// CapViewerGrid: agents.grid and Init.AgentGrid are honoured from a viewer,
	// with AgentGridParams.Max and Pane. A server without it refuses the command
	// and ignores the Init field in silence, so a phone needs to know before it
	// offers the grid at all.
	CapViewerGrid = "viewer.grid"
	// CapViewerPane: AgentGridParams.Pane from a viewer may name any pane in the
	// session, and it is given a tile if it has none. With Max 1 that is a
	// viewer reading one pane, wherever it is, with nothing changed at the desk.
	// A server without it ignores a pane that is not a tile already, and a grid
	// of one is then the neediest agent instead of the pane that was asked for.
	CapViewerPane = "viewer.pane"
)

// serverCaps is what this server advertises. Unexported so a caller cannot
// mutate the advertised set through the shared backing array.
var serverCaps = []string{CapViewer, CapKeyPane, CapClients, CapChat, CapWindow, CapViewerGrid, CapViewerPane}

// Welcome is the server's reply to Init. A version mismatch or rejection sets
// Error and the server closes the socket; otherwise the server immediately
// pushes initial full state (layout, per-visible-pane full frame + chrome,
// agents rollup, app title).
//
// Caps names the optional behaviours this server honours (Cap* above). It is
// absent on a rejection: that socket is about to close, and the only thing the
// client needs from it is the reason.
type Welcome struct {
	T     Type     `json:"t"`
	V     int      `json:"v"`
	Error string   `json:"error,omitempty"`
	Caps  []string `json:"caps,omitempty"`
	// Conn is the id the server gave this connection, the same id its own
	// entry carries in every Clients census (ClientView.Conn). The census is
	// one broadcast payload shared by every connection, so it cannot say "this
	// one is you"; this is how a client finds itself in it. Zero (absent) from
	// an older server, and on an error welcome.
	Conn uint64 `json:"conn,omitempty"`
}

func NewWelcome(errMsg string) Welcome {
	w := Welcome{T: MsgWelcome, V: ProtocolVersion, Error: errMsg}
	if errMsg == "" {
		w.Caps = serverCaps
	}
	return w
}

// Clients is the connected-client census, pushed on every connect and
// disconnect. Two questions it answers for a client that is not the only one
// looking:
//
//   - "Is anyone else here?" — Total. A phone can say "desktop connected —
//     viewing only" rather than pretending it is alone with the session.
//   - "Whose grid am I rendering?" — Sizers is how many connections declared a
//     grid (non-viewers), and Cols/Rows is the grid they settled on. Sizers == 0
//     means nobody is driving it and the layout is whatever the last sizer left
//     behind, which is worth rendering differently from a live desktop's.
//
// Views answers the third question, the one multi-window introduced: "which
// workspace is each other window on?" A sidebar can then mark a workspace
// another window already shows (so "open in new window" does not silently make
// a duplicate), and a viewer can label the primary view it is following.
// Cols/Rows keep their old meaning — the primary view's grid — so a client that
// ignores Views is unchanged.
type Clients struct {
	T      Type   `json:"t"`
	Total  int    `json:"total"`
	Sizers int    `json:"sizers"`
	Cols   uint16 `json:"cols"`
	Rows   uint16 `json:"rows"`
	// Views is one entry per connection, in no meaningful order. Additive:
	// absent from an older server, and safely ignorable.
	Views []ClientView `json:"views,omitempty"`
}

// ClientView describes one connected window: the workspace it shows, the grid
// it declared (zero for a viewer, which declares none), whether its OS window
// is in the foreground, and whether it is the primary view — the most recently
// focused sizer, which is what a view-less caller (catctl, a hook, a runbook
// step) and every viewer resolve "the focused pane" through.
type ClientView struct {
	Workspace string `json:"workspace"`
	Cols      uint16 `json:"cols,omitempty"`
	Rows      uint16 `json:"rows,omitempty"`
	Focused   bool   `json:"focused,omitempty"`
	Viewer    bool   `json:"viewer,omitempty"`
	Primary   bool   `json:"primary,omitempty"`
	// Conn identifies the connection for as long as it lives: a per-process
	// sequence number, never reused, matching Welcome.Conn on the connection
	// it describes. It is an identity for display and self-recognition only —
	// no command takes it.
	Conn uint64 `json:"conn,omitempty"`
	// Addr is the peer's IP address when it connected over the network, and
	// empty when it is on this machine (loopback, or a local socket), which
	// Local reports instead. The port is dropped: it is an ephemeral source
	// port, different on every reconnect and meaningless to a reader.
	Addr  string `json:"addr,omitempty"`
	Local bool   `json:"local,omitempty"`
	// Client is the label the connection gave itself (Init.Client), verbatim
	// and untrusted. Empty for a client that sent none.
	Client string `json:"client,omitempty"`
	// Since is when the connection was registered, in Unix seconds.
	Since int64 `json:"since,omitempty"`
	// Grant is the id of the device grant whose credential opened this
	// connection (the id the device.grants list and catctl device-grants
	// show), and empty when anything else did: the password, a browser
	// session, or a server with no grant table. Unlike Client it is not the
	// client's own claim: the server read it off the credential at the door.
	// It is what lets a connections list call a paired phone by the name it
	// was paired under, and tie its live row to its grant.
	Grant string `json:"grant,omitempty"`
}

func NewClients(total, sizers int, cols, rows uint16) Clients {
	return Clients{T: MsgClients, Total: total, Sizers: sizers, Cols: cols, Rows: rows}
}

// NewClientsWithViews is NewClients carrying the per-window breakdown.
func NewClientsWithViews(total, sizers int, cols, rows uint16, views []ClientView) Clients {
	c := NewClients(total, sizers, cols, rows)
	c.Views = views
	return c
}

// --- Layout & chrome (§3) -----------------------------------------------------

// Rect is a cell rectangle on the wire: [x, y, w, h].
type Rect [4]uint16

// Layout is a full replacement of the connection's viewport structure, sent on
// connect and on any structural/focus change (D3: computed rects, never the
// BSP tree). Built by BuildLayout.
type Layout struct {
	T          Type            `json:"t"`
	Workspaces []WorkspaceInfo `json:"workspaces"`
	Tabs       []TabInfo       `json:"tabs"`  // active workspace's tabs
	Panes      []PaneRectInfo  `json:"panes"` // active tab only
	Borders    []BorderInfo    `json:"borders"`
	// AgentGrid is present while this window's agent grid is on (agents.grid).
	// Panes are then the grid's tiles, which come from any tab of any workspace,
	// and there are no Borders. Workspaces and Tabs still describe the workspace
	// of the focused tile. A client that does not know the field draws the same
	// panes at the same rects.
	AgentGrid *AgentGridInfo `json:"agent_grid,omitempty"`
	// Fill is present while one pane fills this window (pane.fill). Panes is then
	// that pane alone, with no header row (Inner is Rect), and there are no
	// Borders. Workspaces and Tabs still describe the workspace it is in: a
	// client hides them, and has them for its palette and for when they come
	// back. Never set together with AgentGrid.
	Fill *FillInfo `json:"fill,omitempty"`
}

// FillInfo is the cell grid the filling pane was laid out for, zero when the
// server does not know it: the pane asked for the window itself, and only the
// window can say how many cells it holds without its chrome. A client whose own
// grid differs owes a resize, as with AgentGridInfo.
type FillInfo struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// AgentGridInfo is what a client needs to draw an agent grid beyond its tiles.
type AgentGridInfo struct {
	// Cols/Rows is the cell grid the tiles were cut from. The grid's font size
	// is the client's, so this is how it can tell that the server laid the tiles
	// out for a different one (the grid was turned on by catctl) and that a
	// resize is owed. Zero for a viewer, which has no cells to give: its tiles
	// keep the size their terminals have, and it draws them as it likes.
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
	// More counts the running agents that have no tile, and MoreBlocked says at
	// least one of them is waiting on the user.
	More        int  `json:"more,omitempty"`
	MoreBlocked bool `json:"more_blocked,omitempty"`
}

// WorkspaceInfo is one sidebar entry, in display order.
type WorkspaceInfo struct {
	ID           string `json:"id"` // stable public id, e.g. "w1"
	Name         string `json:"name"`
	Active       bool   `json:"active"`
	AgentSummary string `json:"agent_summary,omitempty"`
	// Path is the absolute directory the workspace stands for — its identity
	// cwd, the same field Name is derived from and the git dot reports on, so
	// all three describe one checkout. Absolute on the wire, like a pane's cwd:
	// the client shortens it for display ("~/projs/go/x") against the home
	// directory it was handed. Empty for a workspace with no identity cwd
	// (old snapshots, tests), which the client simply leaves undrawn. On a
	// remote host it is a path on THAT host's filesystem.
	Path string `json:"path,omitempty"`
	// Locked: closed to automation (workspace.lock). The sidebar draws the row
	// dimmed with a lock beside the name; the refusal itself is the server's.
	Locked bool `json:"locked,omitempty"`
	// Asleep: kept in the list with no live terminal (workspace.sleep). The
	// sidebar draws the row set aside on its own shelf, and a click on it
	// wakes it (workspace.focus wakes before it switches). Parked lists the
	// agent conversations that wake will resume, for the hover card.
	Asleep bool              `json:"asleep,omitempty"`
	Parked []ParkedAgentInfo `json:"parked,omitempty"`
	// Host is the cathost new panes in this workspace land on, resolved (never
	// the empty "means the default" form the model stores). The sidebar shows it
	// only while more than one host exists — see the hosts message.
	Host string `json:"host,omitempty"`
	// FlagInfo is the user's annotation on this workspace (workspace.flag): a
	// glyph with a meaning plus an optional note, drawn beside the name. Zero
	// when unflagged, which is the usual case.
	FlagInfo
	// WorkspaceSettings are the user's per-workspace preferences
	// (workspace.settings), carried so the settings dialog opens on the
	// current values. Zero when everything is at its default.
	WorkspaceSettings
}

// TabInfo is one tab of the active workspace.
type TabInfo struct {
	Num    int    `json:"num"` // stable public tab number
	Name   string `json:"name"`
	Active bool   `json:"active"`
	Zoomed bool   `json:"zoomed"`
	// Pinned: the tab refuses every close until unpinned (tab.pin). The tab
	// bar draws a pin and drops the tab's close affordances while it is set.
	// omitempty so the layout of a session with no pins is byte-identical.
	Pinned bool `json:"pinned,omitempty"`
}

// PaneRectInfo positions one pane of the active tab (layout.PaneInfo shape).
type PaneRectInfo struct {
	Pane      uint32 `json:"pane"`
	Pub       string `json:"pub"` // public handle, e.g. "w1:p3" — display only
	Rect      Rect   `json:"rect"`
	Inner     Rect   `json:"inner"`
	Scrollbar *Rect  `json:"scrollbar,omitempty"`
	Focused   bool   `json:"focused"`
	// Host is the id of the cathost this pane's terminal lives on, resolved
	// against the roster (so it names a host that exists, even for a pane
	// restored onto one that has since gone away). The pane header renders it as
	// a badge only while the session has more than one host — with one, the
	// answer is the same for every pane and says nothing.
	Host string `json:"host,omitempty"`
	// Fit: the pane's terminal is bigger than Inner, because another window shows
	// the same pane larger (it fills that window, or is a tile there) and was
	// used last. A terminal has one size, so this window has to draw it scaled
	// down. Without the field a client cannot tell this from a resize that is
	// still on its way, which it should not scale for.
	Fit bool `json:"fit,omitempty"`
	// FlagInfo is the user's annotation on this pane (pane.flag), drawn as a
	// chip in the pane header. It rides the layout because the header is
	// redrawn from it; the sidebar's copies of the same fact come from the
	// agents rollup and pane.list, each of which reaches panes this message
	// does not (it carries the active tab only).
	FlagInfo
}

// BorderInfo is one draggable split boundary (layout.SplitBorder shape). ID is
// the opaque server handle the browser echoes in pane.resize_border, so tree
// paths never cross the wire as structure (see BorderID).
type BorderInfo struct {
	ID    string  `json:"id"`
	Pos   uint16  `json:"pos"`
	Dir   uint8   `json:"dir"` // 0 = horizontal split (vertical divider line), 1 = vertical
	Ratio float32 `json:"ratio"`
	Area  Rect    `json:"area"`
}

// Agent states (β PaneAgent.State passthrough).
const (
	AgentIdle    = "idle"
	AgentWorking = "working"
	AgentBlocked = "blocked"
	AgentUnknown = "unknown"
)

// Agents is the full sidebar rollup across ALL workspaces (frames stream only
// for visible panes, but agent chrome is global).
//
// Two lists, deliberately not one. Items is the roster of panes running a
// detected coding agent, and everything downstream of it — the workspace
// badges, the tab-bar activity markers, the attention sweep that reopens a
// folded sidebar — reads it as exactly that. Plugins is the roster of panes a
// cats plugin's action was launched into (§ plugin host), plus editor panes
// however they were started. They travel in the same message because they are
// the other kind of long-lived thing a user starts and comes back to, and one
// rollup keeps the sidebar's two sections consistent with each other. But they
// have no agent state to contribute and must not be counted as if they had
// one. Keeping them in their own list is what makes that structural rather
// than a filter every consumer has to remember. The client splits Plugins on
// PluginPane.Type: agent-typed plugins join the AGENTS section, and the rest
// fill PLUGINS.
type Agents struct {
	T     Type        `json:"t"`
	Items []AgentItem `json:"items"`
	// Plugins is grouped by plugin id and ordered by it, so a client can draw
	// the groups by walking the list once and cutting wherever Plugin changes.
	Plugins []PluginPane `json:"plugins,omitempty"`
}

type AgentItem struct {
	Pane      uint32 `json:"pane"`
	Pub       string `json:"pub"`
	Workspace string `json:"workspace"`
	Tab       int    `json:"tab"` // owning tab's stable number (tab-bar activity markers)
	Agent     string `json:"agent"`
	State     string `json:"state"`
	// Type is set when the label is not a coding agent's but a tool's: the
	// PluginType* that tools.types gives it ("db_client" for dbc). Such a pane is
	// in this list because it reports a state, and has no conversation behind it, so
	// a client must not offer to search or list one. Omitted for an agent.
	Type string `json:"type,omitempty"`
	// Model is the LLM the agent is running under, in the same display spelling
	// PaneAgent carries ("claude-opus-5 · high") — the sidebar's agent rows name
	// the model rather than repeat the agent's own name, which every row shares.
	// Omitted when unresolved, so a row falls back to Agent.
	Model string `json:"model,omitempty"`
	Seen  bool   `json:"seen"` // false renders as "Done"
	// Blank is "new" or "cleared" while the agent's current conversation has
	// had nothing asked of it — a fresh launch, or a /clear — and is omitted
	// once it has had a turn, or when that cannot be told. An idle blank agent
	// renders with a dot of its own rather than the idle one.
	Blank string `json:"blank,omitempty"`
	// Origin is how the agent's current conversation began, in the vocabulary
	// PaneMeta.AgentSessionOrigin uses: "startup" (a fresh launch), "clear" (a
	// /clear in the running agent) or "resume" (an earlier conversation picked
	// back up). Unlike Blank it outlasts the first prompt. Omitted when it
	// cannot be told.
	//
	// OriginMs is how long ago the pane entered that conversation, as of the
	// moment the message was built — relative, like SinceMs, so the browser
	// converts it to an instant on arrival. 0 (omitted) when unknown; a known
	// age is never below 1.
	Origin   string `json:"origin,omitempty"`
	OriginMs int64  `json:"origin_ms,omitempty"`
	// SinceMs is how long the pane has held this state, as of the moment the
	// rollup was built. The rollup only goes out on a change, so the browser
	// converts it to an absolute instant on arrival and ticks the label itself.
	// -1 when the state has never been published (age unknown) — 0 is a real
	// value, since the rollup ships in the same breath as the change.
	SinceMs int64 `json:"since_ms"`
	// FlagInfo is the user's annotation on the pane this agent is running in
	// (pane.flag). Carried here as well as on the layout because this rollup is
	// the only message that spans every workspace: the AGENTS list is where a
	// "come back to this one" is most often set, and most of its rows are panes
	// the layout never mentions.
	FlagInfo
}

func NewAgents(items []AgentItem, plugins []PluginPane) Agents {
	return Agents{T: MsgAgents, Items: items, Plugins: plugins}
}

// WorkspaceGit is the sidebar's git-sync rollup: for every workspace whose
// start directory is a git checkout on THIS machine, whether its trunk branch
// is level with the remote, ahead of it, or behind it — and, when some other
// branch is checked out there, whether that one has been pushed.
//
// Its own message rather than fields on WorkspaceInfo, for the reason
// PaneBranch is its own message rather than fields on PaneCwd: the two change
// on completely different clocks. The layout goes out on every structural or
// focus change — a split, a tab switch, a window resize — while this answer
// moves on a two-minute network poll, and folding it into the layout would mean
// either re-sending the whole viewport whenever a colleague pushes, or
// re-resolving the network state on every keystroke that splits a pane.
//
// Sent whole rather than per workspace: it is a handful of rows, the sweep
// produces them together, and a client that reconnects mid-sweep gets a
// complete picture instead of whichever rows happened to change since.
//
// Added within protocol v1 — an old client ignores the type and draws the
// uncoloured dot it has always drawn.
type WorkspaceGit struct {
	T          Type               `json:"t"`
	Workspaces []WorkspaceGitInfo `json:"workspaces"`
}

// Sync values for WorkspaceGitInfo.Sync. A workspace with nothing to say — not
// a repository, no main or master, no remote, unreachable, or living on another
// host — is simply absent from the list rather than carried with an empty
// state: "we do not know" and "we have not asked yet" are the same thing to the
// client, and both draw the plain dot.
//
// The one exception is a workspace with something to say about its checked-out
// branch and nothing about its trunk: it is listed for its Head, with Sync empty.
const (
	GitSynced = "synced" // level with the remote
	GitAhead  = "ahead"  // commits here that the remote lacks
	GitBehind = "behind" // commits on the remote that we lack (diverged included)
)

// Sync values only GitHeadInfo.Sync takes, beside the three above. They are kept
// out of WorkspaceGitInfo.Sync, which older clients turn into a colour.
const (
	GitUnpublished = "unpublished" // the remote has no branch of this name
	GitDiverged    = "diverged"    // commits on both sides, as after a rebase or an amend
)

// WorkspaceGitInfo is one workspace's answer.
type WorkspaceGitInfo struct {
	Workspace string `json:"ws"` // stable public workspace id, e.g. "w1"
	// Sync is the trunk's state: one of GitSynced / GitAhead / GitBehind, or ""
	// when only Head has an answer.
	Sync string `json:"sync"`
	// Branch and Remote name the pair that was actually compared. The tooltip
	// says them out loud because neither is safe to assume: a tree that still
	// uses master, or one whose main pushes to a fork rather than to origin,
	// would otherwise report a state the user cannot account for.
	Branch string `json:"branch,omitempty"`
	Remote string `json:"remote,omitempty"`
	// Ahead is how many commits are waiting to be pushed, set only alongside
	// GitAhead. There is no matching Behind count: the poll deliberately does
	// not fetch (see internal/gitsync), so the commits on the other side are not
	// here to be counted.
	Ahead int `json:"ahead,omitempty"`
	// Head is the branch checked out in the workspace's directory, when it is
	// not the trunk above: a feature branch, usually. Absent when HEAD is
	// detached, when the trunk is what is checked out, when its remote could
	// not be asked, and from a server or cathost that predates it.
	//
	// Beside Sync rather than folded into it, because both can be news at once
	// and they ask for different things: main has moved on (pull), and this
	// branch is on no other machine (push).
	Head GitHeadInfo `json:"head,omitzero"`
}

// GitHeadInfo is how the checked-out branch stands against its own copy on the
// remote it is pushed to.
type GitHeadInfo struct {
	Sync   string `json:"sync"` // the three trunk states, GitUnpublished or GitDiverged
	Branch string `json:"branch"`
	Remote string `json:"remote"`
	// Ahead is how many commits are waiting to be pushed, with GitAhead and
	// GitDiverged. With GitUnpublished it is how many are on no remote branch
	// the checkout knows of: 0 for a branch that has only just been cut.
	Ahead int `json:"ahead,omitempty"`
}

func NewWorkspaceGit(items []WorkspaceGitInfo) WorkspaceGit {
	return WorkspaceGit{T: MsgWorkspaceGit, Workspaces: items}
}

// PluginPane is one live pane running a plugin action — a row in the sidebar's
// PLUGINS section, or in AGENTS when its Type is PluginTypeAgent. It carries no
// state and no age: a plugin is a program,
// not an agent taking turns, so there is nothing the server could report that
// would mean what "idle 5m ago" means on an agent row. What it carries instead
// is Title, which is the channel a plugin actually speaks on (cats-todo
// advertises its open count in its OSC title, "todo: cats (3)").
type PluginPane struct {
	Pane      uint32 `json:"pane"`
	Pub       string `json:"pub"`
	Workspace string `json:"workspace"`
	Tab       int    `json:"tab"`
	// Plugin is the launcher's CATS_PLUGIN_ID ("rohanthewiz.cats-todo"): the
	// row's identity and the key its group is cut on. Never a manifest name —
	// catway does not take it from a manifest's name field. A plugin typed at
	// a shell prompt has no launch id and carries the id of the installed
	// plugin its running executable lives in; an editor pane (editor.agents)
	// matched by neither carries its agent label ("ced") instead.
	Plugin string `json:"plugin"`
	// Type is the plugin's declared kind (PluginType*), which decides the
	// section the row lands in. The launch's CATS_PLUGIN_TYPE, except that an
	// editor pane (editor.agents) is always "editor", whether or not its
	// manifest says so and whether or not a plugin launched it — the config is
	// what makes it an editor to cats. "" when the manifest declares none.
	Type string `json:"type,omitempty"`
	// Title is the pane's live terminal title, the plugin's own word for what
	// it is showing; "" before the program has set one.
	Title string `json:"title,omitempty"`
	// FlagInfo rides along for the same reason it does on AgentItem: this
	// rollup is the only message that spans every workspace, and a plugin pane
	// is as flaggable as any other.
	FlagInfo
}

// Hosts is the cathost roster, pushed on connect and re-pushed whenever a host
// connects or drops. It is the client's answer to two different questions:
// "which machines is this session spread over" (the sidebar's HOSTS section)
// and "is there more than one" — the gate every host badge hangs on, since with
// a single host every pane's host is the same word and worth no pixels.
//
// It carries connectivity rather than leaving clients to infer it from error
// toasts: a host that is down still owns its panes, and a client that knows
// which ones can say so on the pane instead of blaming the whole session.
type Hosts struct {
	T     Type       `json:"t"`
	Items []HostItem `json:"items"`
}

// HostItem is one cathost in the roster.
type HostItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Connected is the live link state. AddrKind is the transport ("unix",
	// "tcp", "tls") — not the address itself, which can carry a path or a
	// hostname an operator would rather not paint into a shared screen.
	Connected bool   `json:"connected"`
	AddrKind  string `json:"addr_kind,omitempty"`
	// Default marks where panes that name no host land. Spelled "is_default" for
	// the same reason HostInfo's is: `default` is reserved in Dart, and the
	// mobile client's types are generated from these keys.
	Default bool `json:"is_default,omitempty"`
	// Local marks this catway's own machine (the synthesized "local" host). The
	// UI gates every path-shaped affordance on it — the start-path picker, the
	// worktree dialogs — because those describe the catway machine's disk and a
	// unix address is no proof of localness (an ssh -L forward has one too).
	Local bool `json:"local,omitempty"`
	Panes int  `json:"panes"` // live panes currently on this host
	// Error is the last transport-level reason this host is unreachable, when
	// one is known ("dial: connection refused"). Empty while connected.
	Error string `json:"error,omitempty"`
	// LatencyMs is the last round trip measured to this cathost, in fractional
	// milliseconds; omitted when unknown. It is the one number that tells a
	// slow session from a slow machine — the same keystroke feels the same
	// whether the box is loaded or three thousand miles away, and only this
	// separates them.
	LatencyMs float64 `json:"latency_ms,omitempty"`
	// ListsDirs reports that the start-path picker works against this host: true
	// for the local machine, and for a remote one whose cathost can list its own
	// directories. Separate from Local because the two answers used to coincide
	// and no longer do.
	ListsDirs bool `json:"lists_dirs,omitempty"`
}

func NewHosts(items []HostItem) Hosts { return Hosts{T: MsgHosts, Items: items} }

// PaneTitle reports a pane's window title (OSC 0/2); "" clears.
type PaneTitle struct {
	T     Type   `json:"t"`
	Pane  uint32 `json:"pane"`
	Title string `json:"title"`
}

func NewPaneTitle(pane uint32, title string) PaneTitle {
	return PaneTitle{T: MsgPaneTitle, Pane: pane, Title: title}
}

// PaneCwd reports a pane's working directory (OSC 7).
type PaneCwd struct {
	T    Type   `json:"t"`
	Pane uint32 `json:"pane"`
	Cwd  string `json:"cwd"`
}

func NewPaneCwd(pane uint32, cwd string) PaneCwd {
	return PaneCwd{T: MsgPaneCwd, Pane: pane, Cwd: cwd}
}

// PaneBranch reports the git branch checked out in a pane's working directory;
// "" clears it (the pane left the repo, or never was in one).
//
// It rides its own message rather than a field on PaneCwd because the two move
// independently: a checkout in a pane that never cd's changes the branch with
// no cwd event behind it, and a cd within one repo changes the path with no
// branch change. Coupling them would mean re-sending the unchanged half on
// every update of the other, and — worse — would tie the branch's refresh
// cadence to OSC 7, which only fires when the shell moves.
type PaneBranch struct {
	T      Type   `json:"t"`
	Pane   uint32 `json:"pane"`
	Branch string `json:"branch"`
}

func NewPaneBranch(pane uint32, branch string) PaneBranch {
	return PaneBranch{T: MsgPaneBranch, Pane: pane, Branch: branch}
}

// PaneAgent reports one pane's agent identity + state change (also patches the
// Agents rollup client-side). Agent is "" for a plain shell. Model is the LLM
// the agent is currently running under — display text, so it may carry the
// reasoning effort alongside it ("claude-opus-5 · high") — omitted when unknown,
// which covers both an agent whose history catway cannot read and one that has
// not answered yet (see catway's agentmodel.go for which agents are readable).
type PaneAgent struct {
	T     Type   `json:"t"`
	Pane  uint32 `json:"pane"`
	Agent string `json:"agent"`
	State string `json:"state"`
	Model string `json:"model,omitempty"`
	Seen  bool   `json:"seen"`
	Blank string `json:"blank,omitempty"` // as AgentItem.Blank: "new" | "cleared" | omitted
	// As AgentItem.Origin / OriginMs: "startup" | "clear" | "resume" | omitted,
	// and how long ago the pane entered that conversation (0 = unknown).
	Origin   string `json:"origin,omitempty"`
	OriginMs int64  `json:"origin_ms,omitempty"`
}

func NewPaneAgent(pane uint32, agent, state, model string, seen bool) PaneAgent {
	return PaneAgent{T: MsgPaneAgent, Pane: pane, Agent: agent, State: state, Model: model, Seen: seen}
}

// PaneModes is the display-relevant subset of β PaneModes: Mouse gates pointer
// capture vs native text selection, AltScreen gates the scrollbar. The full
// mode state stays server-side where the input encoder (D4) consumes it.
type PaneModes struct {
	T         Type   `json:"t"`
	Pane      uint32 `json:"pane"`
	Mouse     bool   `json:"mouse"`
	AltScreen bool   `json:"alt_screen"`

	// Kitty is the pane's live kitty-keyboard-protocol flags (0 = legacy
	// keyboard). It is here for one decision the browser cannot make
	// without it: whether to hand a ⌘ chord to the pane or leave it to
	// the browser. A pane that asked for the protocol can RECEIVE super
	// chords, so forwarding one is giving an app its own keybinding; a
	// legacy pane cannot, so the same forward would swallow the user's
	// browser shortcut and send nothing (the encoder emits no bytes for
	// a super chord in legacy mode). Sent as the raw flags rather than a
	// bool because bit 2 (report-event-types) already decides elsewhere
	// whether key RELEASES are worth sending.
	//
	// omitempty keeps the legacy case off the wire entirely, which is
	// also what an older client sees: absent → 0 → nothing forwarded,
	// i.e. exactly today's behavior.
	Kitty uint16 `json:"kitty,omitempty"`
}

// PaneExited reports a pane's child exit.
type PaneExited struct {
	T    Type   `json:"t"`
	Pane uint32 `json:"pane"`
	Code int    `json:"code"`
	// AutocloseMS is how long is LEFT on the server's auto-close countdown for
	// this pane, in milliseconds; absent (0) means no countdown is running and
	// the corpse stays until someone closes it. A client renders it as the
	// "close in 10s" run on the exited header and may cancel it with pane.keep.
	//
	// A remaining time rather than a deadline, because the two clocks involved
	// are on different machines: a wall-clock instant would need the browser's
	// clock to agree with the server's, and it need not. A duration is skewless
	// — the client starts counting when the message lands, and the worst error
	// is the network hop.
	//
	// It is also why this is re-sent rather than computed once: a late joiner's
	// chrome carries what is left at the moment it connects (see
	// sendPaneChrome), so a window opened partway through a countdown draws the
	// remainder instead of restarting it. Cancelling re-sends the same message with the
	// field absent, which is how every window learns the countdown stopped.
	AutocloseMS int64 `json:"autoclose_ms,omitempty"`
	// AutocloseSleeps says what the countdown ends in. It is true when the pane
	// is its workspace's last, where the server puts the workspace to sleep
	// rather than closing the pane (Session.RetirePane), so a client says
	// "sleep in 10s" instead of "close in 10s". It is set only alongside
	// AutocloseMS and is absent otherwise.
	//
	// It is computed by the server and not by the client, although a client
	// could count a workspace's panes itself: the rule has more to it (a
	// sleeping workspace never qualifies, and the last awake workspace is not
	// armed at all), and a second copy of it in every client would drift.
	// Added within protocol v1: an old client ignores it and keeps saying
	// "close", which is what it said before this existed.
	AutocloseSleeps bool `json:"autoclose_sleeps,omitempty"`
}

// NewPaneExited reports an exit with no auto-close running — a non-zero exit,
// or any exit when panes.autoclose_exited is off.
func NewPaneExited(pane uint32, code int) PaneExited {
	return PaneExited{T: MsgPaneExited, Pane: pane, Code: code}
}

// NewPaneExitedIn is NewPaneExited for a pane the server intends to close by
// itself once `remaining` has passed. A non-positive remaining degrades to the
// plain form rather than sending a countdown that is already over.
func NewPaneExitedIn(pane uint32, code int, remaining time.Duration) PaneExited {
	m := NewPaneExited(pane, code)
	if remaining > 0 {
		m.AutocloseMS = remaining.Milliseconds()
	}
	return m
}

// PaneRespawned reports that a dead pane has a live child again — the inverse
// of PaneExited, and the only way a client learns to take the "exited (N)" off
// a header it already drew. There is no exit code to carry: the pane is alive.
//
// It exists because a pane's death is remembered by the client, not re-derived:
// the chrome a late joiner gets simply omits pane_exited for a live pane, so an
// already-connected window needs telling.
type PaneRespawned struct {
	T    Type   `json:"t"`
	Pane uint32 `json:"pane"`
}

func NewPaneRespawned(pane uint32) PaneRespawned {
	return PaneRespawned{T: MsgPaneRespawned, Pane: pane}
}

// --- Pane content (§4) ---------------------------------------------------------

// Cursor is the viewport cursor. Shape is the DECSCUSR param: 1 and 2 are a
// block, 3 and 4 an underline, 5 and 6 a bar. catway sends the even (steady)
// ones. Treat anything else as a block, the terminal's default.
type Cursor struct {
	X     uint16 `json:"x"`
	Y     uint16 `json:"y"`
	Vis   bool   `json:"vis"`
	Shape uint8  `json:"shape"`
}

// Cell is one grid cell. F/B are packed u32 colors (0x02_RR_GG_BB, D2) and are
// 0/omitted when equal to the frame's def_fg/def_bg — the dominant case (a
// real packed color is never 0). M is the ratatui modifier bitmask (β's). H is
// a 1-based index into the frame's Links table; 0/omitted = no hyperlink.
//
// U and UC refine the underline of a cell whose M has the UNDERLINED bit (8),
// and are only ever set along with it. U is the kind of line, as SGR 4:n's n:
// 2 double, 3 curly, 4 dotted, 5 dashed; 0/omitted is a plain single line. UC
// is the line's own packed color (SGR 58); 0/omitted means it takes the text's
// color. It is never compared with def_fg: a line colored the same as the
// default text must stay that color over text that isn't. A client that knows
// neither draws a plain underline, as it always has.
type Cell struct {
	S  string `json:"s"`
	F  uint32 `json:"f,omitempty"`
	B  uint32 `json:"b,omitempty"`
	M  uint16 `json:"m,omitempty"`
	H  uint32 `json:"h,omitempty"`
	U  uint8  `json:"u,omitempty"`
	UC uint32 `json:"uc,omitempty"`
}

// Scroll is the pane's scrollback position (β ScrollInfo): Off lines up from
// the live bottom, Max history lines available, Rows visible.
type Scroll struct {
	Off  int `json:"off"`
	Max  int `json:"max"`
	Rows int `json:"rows"`
}

// PaneFrame is a full grid for one pane. Cells is row-major, len == W*H.
// Links, when present, is the frame's OSC 8 URI table (link-bearing frames are
// always full — β rule, so diffs never carry links).
type PaneFrame struct {
	T      Type     `json:"t"`
	Pane   uint32   `json:"pane"`
	W      uint16   `json:"w"`
	H      uint16   `json:"h"`
	Cur    Cursor   `json:"cur"`
	DefFg  uint32   `json:"def_fg"`
	DefBg  uint32   `json:"def_bg"`
	Links  []string `json:"links,omitempty"`
	Cells  []Cell   `json:"cells"`
	Scroll *Scroll  `json:"scroll,omitempty"`
	// Images is every picture on the grid, lowest first; absent means none.
	Images []PaneImage `json:"images,omitempty"`
}

// PaneImage is one picture, or part of one, on a pane's grid (Kitty graphics).
// It says which picture and where. The pixels are fetched separately, over HTTP,
// from PathPaneImage: they can be megabytes, and on the socket they would stand
// between the user's typing and its echo.
//
// Key names the exact pixels, so a client keeps what it has fetched and a picture
// that moves, or is drawn twice, is fetched once. ID is the program's own number
// for it. A program that animates sends each frame under one ID with a new Key, and
// a client can go on showing the last Key it has for an ID until the next loads.
//
// X, Y, W, H are in cells from the grid's top left: fractional, possibly negative
// or past the edge, and to be clipped to the grid. Src is the part to show,
// [x, y, w, h] in the picture's pixels, absent for all of it.
//
// Z is the layer. 0 and up is over the text; below 0 is under the text and over
// the cells' backgrounds; below ImageZUnderCells is under those too, over the
// pane's own background.
type PaneImage struct {
	ID  uint32      `json:"id"`
	Key string      `json:"key"`
	X   float64     `json:"x"`
	Y   float64     `json:"y"`
	W   float64     `json:"w"`
	H   float64     `json:"h"`
	Src *[4]float64 `json:"src,omitempty"`
	Z   int32       `json:"z,omitempty"`
}

// ImageZUnderCells: a PaneImage with a Z below this goes under the cells'
// backgrounds. The value is the Kitty protocol's.
const ImageZUnderCells = -1 << 30

// PathPaneImage is where a PaneImage's pixels are, as a PNG:
//
//	GET <PathPaneImage><pane>/<key>
//
// It takes the same credential as /ws. Anything but a 200 means not now. A 404 is
// the ordinary one: the picture had left the pane's screen by the time it was
// asked for, and the frame that says so is on its way.
const PathPaneImage = "/pane-image/"

// DiffCell is one changed cell: I is the row-major index into the pane grid.
type DiffCell struct {
	I int `json:"i"`
	Cell
}

// PaneDiff is a sparse-index patch (D1): only changed cells, addressed by
// row-major index. Omitted cell colors resolve against the def_fg/def_bg of
// the last full PaneFrame.
//
// Shift, when non-zero, is applied BEFORE Cells: the grid scrolled up by
// Shift rows, so row r takes row r+Shift's cells and the Shift rows vacated at
// the bottom become blank (S " ", default colors, no modifiers or link). Cells
// then patch the shifted grid. It is what turns scrolling output from a full
// frame per tick into a line or two of cells. Only sent to a client that
// listed FeaturePaneShift in Init.Features; any other client gets a full
// PaneFrame for the same update, as it always has.
type PaneDiff struct {
	T      Type       `json:"t"`
	Pane   uint32     `json:"pane"`
	Cur    *Cursor    `json:"cur,omitempty"`
	Shift  int        `json:"shift,omitempty"`
	Cells  []DiffCell `json:"cells"`
	Scroll *Scroll    `json:"scroll,omitempty"`
	// Images, when present, replaces the pane's picture list; empty clears it.
	// Absent means the list is as it was. It is the whole list and never a patch:
	// lists are short, and anything that scrolls changes every entry.
	Images *[]PaneImage `json:"images,omitempty"`
}

// --- App-level (§5) -------------------------------------------------------------

// Clipboard is an OSC 52 clipboard write from any pane (base64 on the wire).
// Data is never empty. A pane's clipboard-clear (an OSC 52 write with no
// payload) is dropped at catway rather than relayed, so a program in a pane
// cannot empty the user's clipboard. A client that somehow receives an empty
// one should treat it as a no-op, not a clear.
type Clipboard struct {
	T    Type   `json:"t"`
	Data []byte `json:"data"`
}

func NewClipboard(data []byte) Clipboard { return Clipboard{T: MsgClipboard, Data: data} }

// Notify renders a toast + (permission-gated) system notification. Kind is
// "attention" (an agent hit a blocker), "finished" (a background agent run
// completed) or "info" (anything raised through ui.notify). Pane/Pub name the
// pane so a notification click can reveal it; the front-end suppresses the
// whole thing when that pane is visible and the page is focused (the user is
// already looking at it).
//
// ID and Actions arrive together or not at all: a notification that declared
// buttons carries the id they are answered by (ui.action) alongside them. The
// toast holding the buttons is therefore self-contained — it does not have to
// look the notification up to answer it, which matters because a toast can
// outlive the reconnect that would have invalidated any client-side handle.
type Notify struct {
	T       Type           `json:"t"`
	Kind    string         `json:"kind"`
	Message string         `json:"message"`
	Body    string         `json:"body,omitempty"`
	Pane    uint32         `json:"pane,omitempty"`
	Pub     string         `json:"pub,omitempty"`
	ID      string         `json:"id,omitempty"`
	Actions []NotifyAction `json:"actions,omitempty"`
}

func NewNotify(kind, message, body string) Notify {
	return Notify{T: MsgNotify, Kind: kind, Message: message, Body: body}
}

// History is the command ledger's recent entries, pushed rather than polled.
//
// A push because a command finishing is a moment only the server knows about:
// records come from the pane's own cathost, and a client polling for them would
// either lag a command it is looking at or ask on a timer for a section most
// sessions never open. Sent on client init and again whenever a command is
// recorded, carrying the whole recent list rather than a delta — the list is
// short, and one message that is always the complete answer costs less than a
// delta protocol the client could fall out of step with.
type History struct {
	T       Type          `json:"t"`
	Entries []LedgerEntry `json:"entries"`
}

func NewHistory(entries []LedgerEntry) History {
	return History{T: MsgHistory, Entries: entries}
}

// Title sets the browser-tab title (app-level).
type Title struct {
	T     Type   `json:"t"`
	Title string `json:"title"`
}

func NewTitle(title string) Title { return Title{T: MsgTitle, Title: title} }

// Error is a non-fatal error, rendered as a toast.
type Error struct {
	T    Type   `json:"t"`
	Msg  string `json:"msg"`
	Pane uint32 `json:"pane,omitempty"`
}

func NewError(pane uint32, msg string) Error { return Error{T: MsgError, Pane: pane, Msg: msg} }

// Shutdown announces a clean server exit; the browser shows disconnected chrome.
type Shutdown struct {
	T Type `json:"t"`
}

func NewShutdown() Shutdown { return Shutdown{T: MsgShutdown} }

// Theme pushes the effective UI theme to every connected browser, so a
// config.set / theme switch / server.reload_config lands live everywhere —
// not just on the issuing page and not only at the next page load. Colors is
// the full resolved palette (CSS custom-property names without the "--"); the
// front end applies them as inline :root properties and re-reads its canvas
// colors. Name rides along for display only.
type Theme struct {
	T      Type              `json:"t"`
	Name   string            `json:"name,omitempty"`
	Colors map[string]string `json:"colors"`
	Font   string            `json:"font,omitempty"`
}

func NewTheme(name string, colors map[string]string, font string) Theme {
	return Theme{T: MsgTheme, Name: name, Colors: colors, Font: font}
}

// Usage is what the agents on this machine have spent, and against what — the
// sidebar's USAGE section, surfaced so "how much of the week have I spent?" is
// answerable without leaving the pane you are working in.
//
// Groups are the section's subsections, in the order they are drawn. One per
// provider that reports anything (claude, copilot, gemini), plus the host's own
// memory last. The message is a LIST rather than a fixed set of named windows
// because the providers do not meter alike: claude reports percentages of a
// 5-hour and a weekly allowance, copilot and gemini report counts with no
// allowance at all, and the next one will do something else again. A struct with a field per window would
// have to be widened for every provider added; a list is widened by the reader
// that produces it.
//
// ReadAt is when the server took the reading (RFC 3339). It is the message's
// own age, and it is on the wire because the receiver cannot infer it: the
// stored reading is replayed to a browser that connects between polls, so
// "when did this arrive?" and "when was this true?" are different questions.
// A front-end shows it as "n ago" — a percentage with no date beside it looks
// equally current whether it was read a minute or an hour ago.
type Usage struct {
	T      Type         `json:"t"`
	Groups []UsageGroup `json:"groups"`
	ReadAt string       `json:"read_at,omitempty"`
}

// UsageGroup is one subsection: a heading and the rows drawn beneath it.
//
// ID is a detect.IdentifyAgent label ("claude", "copilot", "gemini") for a
// provider, or the literal "host" for the one group the server synthesises
// rather than reads from a provider. That value is CLOSED, and a front-end may branch on it to
// pick a warning scale: the same percentage does not mean the same thing on a
// rate-limit window as on host memory, and only the group says which this is.
// Every other ID is opaque — nothing downstream should enumerate providers.
//
// Name is the heading text. Note is the caption under the rows, composed here
// because only the server knows why a group is showing an estimate rather than
// a reading. Note never carries a credential or a raw response body: the reader
// that fills it strips both first (see fetchAccountUsage).
//
// A group with neither Windows nor Note is never sent. An empty heading reads
// as a broken section rather than as an absent provider.
type UsageGroup struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Note    string        `json:"note,omitempty"`
	Windows []UsageWindow `json:"windows"`
}

// UsageWindow is one row. Name is its label ("5 hr", "Week · Fable"), supplied
// by the server for the same reason Groups is a list: the meters a provider
// reports are the provider's business, and the browser cannot enumerate them.
//
// Pct is the share of the window's allowance already spent (0–100), or -1 when
// there is no denominator to divide by — a local count fills Detail instead and
// leaves Pct at -1, so a missing number reads as missing rather than as zero.
// ResetsAt is when the window rolls over (RFC 3339), "" when unknown.
//
// Headline marks the one row that stands in for its whole group when the group
// is folded away. It is the server's call rather than the front-end's for the
// same reason the row names are: which of a provider's meters answers the
// question the section is scanned for — Claude's 5-hour window, not its week;
// the host's memory, not its disk — is knowledge about the provider, and the
// browser has none. At most one row per group carries it; a group that marks
// none leaves the front-end to fall back to whatever it showed before.
//
// SoonSecs is how long before ResetsAt the row's countdown deserves a warning
// colour — the point at which "when does this roll over" stops being background
// and starts being something to plan around. It scales with the window and not
// with the clock: half an hour left in a five-hour window is the last tenth of
// it, while half an hour left in a week is a rounding error nobody could act on,
// and by the time a week is worth mentioning at all there are a couple of hours
// left in it. Only the provider knows which of its rows is which, for the same
// reason it owns Name and Headline, so the number is sent rather than inferred
// from a name the browser would have to enumerate. 0 means "no opinion" and
// leaves the front-end its own default.
//
// Spark is the row's recent history, oldest first, in the same units as Pct: a
// front-end may draw it as a small chart beside the current reading. It is sent
// only for a row whose movement between polls is itself the information (host
// CPU), because a value that a two-minute poll captures faithfully — a weekly
// window, a disk — has nothing to plot that the number does not already say.
type UsageWindow struct {
	Name     string    `json:"name"`
	Pct      float64   `json:"pct"`
	ResetsAt string    `json:"resets_at,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Headline bool      `json:"headline,omitempty"`
	SoonSecs int       `json:"soon_secs,omitempty"`
	Spark    []float64 `json:"spark,omitempty"`
}

// UsagePctUnknown is UsageWindow.Pct's "no denominator" value.
const UsagePctUnknown = -1

func NewUsage(groups []UsageGroup) Usage {
	return Usage{T: MsgUsage, Groups: groups}
}

// WithReadAt stamps the reading with the instant it was taken. Chained by the
// poller rather than folded into NewUsage so that building a Usage stays
// clock-free: the readers are pure functions over an endpoint reply or a pile
// of transcripts, and only the caller that owns the poll knows what "now" is.
func (u Usage) WithReadAt(t time.Time) Usage {
	u.ReadAt = t.UTC().Format(time.RFC3339)
	return u
}

// UpdateReady announces an available self-update; chrome shows a banner.
type UpdateReady struct {
	T       Type   `json:"t"`
	Version string `json:"version"`
	Command string `json:"command"`
}

func NewUpdateReady(version, command string) UpdateReady {
	return UpdateReady{T: MsgUpdateReady, Version: version, Command: command}
}

// Record is the macro recorder's state (runbook.record): whether a recording is
// armed, and how much it has captured.
//
// It is a BROADCAST rather than each client's answer to its own status query,
// because the recorder is one piece of SESSION state. There is a single
// recording at a time and it can be armed or stopped from anywhere the command
// vocabulary reaches — this browser, a second window, `catctl record start`, a
// plugin, a relayed command from another host. A client that learned the state
// only from the commands it issued itself would show the wrong thing the moment
// anybody else touched it, and no polling interval makes that reliably right.
// Sent on every transition and once in the connect burst, so a window that
// reconnects across a stop converges instead of keeping a stale indicator lit.
//
// Steps counts the commands captured SO FAR — completed ones only, the same
// number runbook.record status reports. It is on the wire because "armed" and
// "armed and actually capturing something" are the two states a recorder can be
// in that look identical from outside, and telling them apart before the
// recording is stopped is the whole reason status exists.
type Record struct {
	T         Type `json:"t"`
	Recording bool `json:"recording"`
	Steps     int  `json:"steps"`
	// StartedAt is RFC3339 and "" when idle. The client shows it as the "since"
	// in the recorder's menu; formatting is left to the client because it is the
	// side that knows the reader's locale and time zone.
	StartedAt string `json:"started_at,omitempty"`
	// Note is the recorder's non-error condition — it hit its in-memory ceiling
	// and stopped capturing. Carried for the same reason RunbookRecordResult
	// carries it: the command that overflowed the recording was run for its own
	// sake and must not be failed, so the only way the user finds out is by
	// being told.
	Note string `json:"note,omitempty"`
}

func NewRecord(recording bool, steps int, startedAt, note string) Record {
	return Record{T: MsgRecord, Recording: recording, Steps: steps, StartedAt: startedAt, Note: note}
}

// RunbookRuns is every runbook run currently in flight, whatever started it —
// a browser click here, a click in another window, `catctl runbook deploy`, a
// plugin, or an `on:` clause firing by itself.
//
// A BROADCAST, for the reason Record is one: a run is SESSION state. There is
// one accounting of runs in flight (cmd/catway/runbooktrigger.go), every start
// goes through it and every finish releases it, so a window that learned about
// runs only from the commands it issued itself shows a session that is quieter
// than the real one. That is the worse direction to be wrong in: the runs a
// window did not start are exactly the ones the user has no other way to know
// about — a trigger firing is the session acting while nobody is looking at it.
//
// The WHOLE SET rather than start/stop deltas, for two reasons. A set is
// idempotent, so a window that reconnects converges on the next message instead
// of carrying whatever marks it had when the socket dropped; and a dropped or
// coalesced delta would leave a row lit for a run that ended, which is the one
// failure a progress mark must not have.
//
// Deliberately NOT a control-API event (internal/app/events.go), and this is
// the load-bearing half of the design. Events feed runbook triggers
// (fireRunbookTriggers), so an event per run start would hand a runbook an
// event that starting a runbook produces — a runbook triggering on it would
// trigger on itself. The browser message has no such reach: it marks a row and
// stops. `runbook_finished` already exists on the event side for automation
// that wants the outcome, and it is emitted once per run, at the end.
//
// It carries per-step progress, but it is NOT a per-step message. A runbook
// dispatches its steps as fast as the commands resolve, and a run of inline
// ones executes all of them inside a single turn of the orchestrator loop — so
// a broadcast per step would be a burst of messages describing positions that
// existed for microseconds and were never drawn. Progress is instead marked
// dirty and flushed once per loop turn (flushRunbookRuns), which collapses that
// burst to one message carrying the position that actually lasted. The edges —
// a run starting, a run ending — still send immediately, because those are
// transitions rather than progress and there are only ever two of them.
type RunbookRuns struct {
	T    Type         `json:"t"`
	Runs []RunbookRun `json:"runs"`
}

// RunbookRun is one run in flight.
type RunbookRun struct {
	// Name is the runbook's declared name, which is also the key the run is
	// accounted under — one run per runbook at a time — and therefore the only
	// thing a row has to match itself against.
	Name string `json:"name"`
	// Source is "control" (somebody asked: a browser, catctl, a plugin) or
	// "trigger" (an `on:` clause fired), the same two words RunbookFinishedEvent
	// carries. Trigger is the event name that started it, "" when a human did.
	//
	// They are on the wire because "it is running" and "it started ITSELF" are
	// different facts to a reader watching panes appear that they did not ask
	// for, and the second is the one that sends them looking at the file.
	Source  string `json:"source,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	// StartedAt is RFC3339: when the run took its concurrency slot. For a
	// triggered run that is when the trigger fired, a loop turn before the first
	// step (see startReservedRunbooks) — close enough that no reader can tell,
	// and honest about what the session actually committed to.
	StartedAt string `json:"started_at,omitempty"`
	// Step is the 1-based index of the step being executed — the same numbering
	// RunbookStepResult.Index uses, so "step 4 failed" in a result names the
	// step a row was showing. Steps is how many the document has.
	//
	// Step is 0 for a run that has taken its slot and not yet reached its first
	// step, which is a real state a triggered run passes through: the slot is
	// taken when the trigger fires and the steps start on the next loop turn.
	//
	// This is what separates "the session is running something" from "the
	// session is running something and it is getting somewhere" — the same
	// distinction Record.Steps exists for, and it matters more here, because a
	// runbook step can legitimately block for minutes on a build and a mark that
	// only blinks cannot tell that apart from a wedge.
	Step  int `json:"step,omitempty"`
	Steps int `json:"steps,omitempty"`
}

// NewRunbookRuns builds the message. A nil slice is normalised to an empty one:
// the "nothing is running" message is the one that RETRACTS marks, so it is
// sent as often as any other and should not be the odd shape on the wire.
func NewRunbookRuns(runs []RunbookRun) RunbookRuns {
	if runs == nil {
		runs = []RunbookRun{}
	}
	return RunbookRuns{T: MsgRunbookRuns, Runs: runs}
}

// PluginNotice is the plugin state a client should flag without being asked:
// today, the default plugins the first-run seed could not install
// (plugin.list's failed_defaults, by id). The browser draws it as a warning
// chip on the toolbar's plugins button, so a fresh-install user who never
// opens the plugins dialog still learns that cats-todo is missing and where
// to look for why.
//
// A broadcast rather than a field the client polls plugin.list for, because
// the moment it changes is not one any client can see coming: the seed runs
// in the background after catway starts, and on a first start it finishes
// (or fails) a clone and a build after the page has already connected. Sent
// on every change and once in the connect burst, empty included, for the
// reason Record is: a window reconnecting across a dismiss must turn its mark
// off.
//
// Only ids travel. The error and build output that explain a failure are the
// dialog's to show (plugin.list), and a chip needs only "how many" and
// "which" for its tooltip.
type PluginNotice struct {
	T              Type     `json:"t"`
	FailedDefaults []string `json:"failed_defaults"`
}

// NewPluginNotice builds the message. A nil slice is normalised to an empty
// one, as in NewRunbookRuns: the empty notice is the one that retracts the
// mark and should not be the odd shape on the wire.
func NewPluginNotice(failedDefaults []string) PluginNotice {
	if failedDefaults == nil {
		failedDefaults = []string{}
	}
	return PluginNotice{T: MsgPluginNotice, FailedDefaults: failedDefaults}
}

// UIPrefs is config.json's "ui" section as the page reads it (window.__catsUI
// at load). It is pushed once in the connect burst and again whenever a save
// or a reload changes the section, so a font size or sidebar width set in one
// browser follows the user into the others already open, as it already did
// into the next one loaded.
//
// The sizes and the two side-column zooms keep the config's "0 = unset"
// meaning, so they are omitempty: an absent size tells the page to keep whatever it has. ShowUntitledPanes is
// always sent, because its false is a value (the default) that must be able to
// turn a true back off.
//
// A page applies only the fields that differ from its own copy of the section.
// The window whose save caused the push updated its copy before sending, so
// it ignores its own echo, which also keeps a late echo from snapping back a
// sidebar that is being dragged again.
type UIPrefs struct {
	T                 Type `json:"t"`
	FontPx            int  `json:"font_px,omitempty"`
	SidebarWidth      int  `json:"sidebar_width,omitempty"`
	SidebarZoom       int  `json:"sidebar_zoom,omitempty"` // percent; 0 = unset
	ChatZoom          int  `json:"chat_zoom,omitempty"`    // percent; 0 = unset
	ShowUntitledPanes bool `json:"show_untitled_panes"`
}

// NewUIPrefs builds the message. The two side-column zooms are set on the
// result by the caller (uiPrefsMsg) rather than added here as two more
// positional ints, so existing callers keep compiling and a reader never has
// to count which int is which.
func NewUIPrefs(fontPx, sidebarWidth int, showUntitledPanes bool) UIPrefs {
	return UIPrefs{T: MsgUIPrefs, FontPx: fontPx, SidebarWidth: sidebarWidth, ShowUntitledPanes: showUntitledPanes}
}

// CmdResult is the reply to a Cmd, always sent when the command carried an id.
// Data is command-specific (e.g. ReadResult for "read").
type CmdResult struct {
	T     Type            `json:"t"`
	ID    string          `json:"id"`
	Ok    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// NewCmdResult builds a reply; data may be nil. Marshal errors surface here so
// command handlers can turn them into an error result instead.
func NewCmdResult(id string, ok bool, errMsg string, data any) (CmdResult, error) {
	r := CmdResult{T: MsgCmdResult, ID: id, Ok: ok, Error: errMsg}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return CmdResult{}, err
		}
		r.Data = raw
	}
	return r, nil
}

// --- Chat (the ACP side panel) ------------------------------------------------
//
// The chat surface streams an external ACP agent's conversation to every
// connected client. Its message design mirrors the agents rollup: broadcasts
// keep all clients converged, and a full snapshot on connect (or clear)
// replaces everything, so a client can join mid-conversation without any
// request/reply choreography.

// ChatStateInfo describes the chat engine, shared by ChatState and
// ChatSnapshot. Status is a small closed set (idle, starting, ready, turn,
// dead) — closed because clients gate the composer and stop button on it.
type ChatStateInfo struct {
	Status  string `json:"status"`
	Backend string `json:"backend"`          // display name of the agent ("Copilot")
	Model   string `json:"model,omitempty"`  // agent-reported model id, when known
	Cwd     string `json:"cwd,omitempty"`    // the session's working directory
	Detail  string `json:"detail,omitempty"` // last error or note, for the status line
}

// ChatState announces a state transition.
type ChatState struct {
	T Type `json:"t"`
	ChatStateInfo
}

func NewChatState(info ChatStateInfo) ChatState {
	return ChatState{T: MsgChatState, ChatStateInfo: info}
}

// ChatAction is an optional button on an info row: an argv the client runs in
// a fresh tab via tab.create (e.g. `copilot login`). Carrying the argv rather
// than a semantic verb keeps the client dumb — the server decides what the
// remedy is, the client only offers it.
type ChatAction struct {
	Label string   `json:"label"`
	Argv  []string `json:"argv"`
}

// ChatRow is one transcript entry. Role is an open enum — user, agent, tool,
// info today — and clients must render unknown roles as plain rows, which is
// what lets new row kinds (collapsed thoughts, say) ship without a protocol
// change.
type ChatRow struct {
	ID     int64       `json:"id"`
	Role   string      `json:"role"`
	Text   string      `json:"text"`
	Kind   string      `json:"kind,omitempty"`   // tool rows: the ACP tool kind (execute, edit, …)
	Status string      `json:"status,omitempty"` // tool rows: pending|in_progress|completed|failed
	Action *ChatAction `json:"action,omitempty"`
}

// ChatRowMsg appends a row to the transcript — or replaces it when the client
// already has the ID (tool rows update status in place this way).
type ChatRowMsg struct {
	T   Type    `json:"t"`
	Row ChatRow `json:"row"`
}

func NewChatRow(row ChatRow) ChatRowMsg {
	return ChatRowMsg{T: MsgChatRow, Row: row}
}

// ChatDelta appends streamed text to the row with ID. Deltas are coalesced
// server-side (time- and size-bounded) so a fast token stream cannot flood
// the per-connection send buffer.
type ChatDelta struct {
	T    Type   `json:"t"`
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

func NewChatDelta(id int64, text string) ChatDelta {
	return ChatDelta{T: MsgChatDelta, ID: id, Text: text}
}

// ChatPermOption is one choice of a permission request; Kind is the ACP
// option kind (allow_once, allow_always, reject_once, reject_always), which
// clients may use for styling but must not gate on.
type ChatPermOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// ChatPerm is a permission request's lifecycle, both halves: options open the
// prompt, Resolved closes it everywhere. Broadcasting the resolution matters
// because any client may answer — the others must see their buttons collapse
// into the outcome rather than sit on a stale prompt.
type ChatPerm struct {
	T        Type             `json:"t"`
	ReqID    string           `json:"req_id"`
	Title    string           `json:"title,omitempty"` // the tool call being authorised
	Kind     string           `json:"kind,omitempty"`  // the ACP tool kind
	Options  []ChatPermOption `json:"options,omitempty"`
	Resolved bool             `json:"resolved,omitempty"`
	Outcome  string           `json:"outcome,omitempty"` // display verdict: allowed|rejected|cancelled
}

func NewChatPerm(reqID, title, kind string, options []ChatPermOption) ChatPerm {
	return ChatPerm{T: MsgChatPerm, ReqID: reqID, Title: title, Kind: kind, Options: options}
}

func NewChatPermResolved(reqID, outcome string) ChatPerm {
	return ChatPerm{T: MsgChatPerm, ReqID: reqID, Resolved: true, Outcome: outcome}
}

// ChatSnapshot replaces a client's entire chat model: sent to each client on
// connect, and broadcast (empty) on chat.clear. Perms carries the still-open
// permission prompts so a client that joins mid-question can answer it.
type ChatSnapshot struct {
	T     Type          `json:"t"`
	State ChatStateInfo `json:"state"`
	Rows  []ChatRow     `json:"rows"`
	Perms []ChatPerm    `json:"perms,omitempty"`
}

func NewChatSnapshot(state ChatStateInfo, rows []ChatRow, perms []ChatPerm) ChatSnapshot {
	return ChatSnapshot{T: MsgChatSnapshot, State: state, Rows: rows, Perms: perms}
}
