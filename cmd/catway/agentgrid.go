//go:build ghostty

package main

import (
	"fmt"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/layout"
)

// The agent grid: one window showing up to eight running agents, from every
// workspace, tiled over its pane area as live terminals (agents.grid).
//
// It is a mode of a view, not a workspace. Nothing about it is in the session
// or on disk: the window's `grid` field is non-nil while it is on, and the four
// questions the rest of catway asks about a window change their answer.
//
//	                        grid off                      grid on
//	which panes?   viewPanes     its workspace's active tab    the tiles
//	what rects?    viewportLayoutFor   the tab's BSP tree      layout.Tiles
//	where do keys go?  focusedFor      the tab's focused pane  the focused tile
//	who sizes the PTY? desiredGrids    the workspace's area    the tile *
//
// * unless another window shows the pane and was used more recently: a PTY has
// one size, so it goes to the window in front, which is the rule areaFor has
// always applied between two windows on one workspace.
//
// Which agents are on the grid and in which tile is app.AgentSlots. The slots
// are reconciled at the head of every applyModel, and by flushAgentGrids after
// any loop turn that republished an agent.
//
// The grid's focus is a field of its own rather than the session's. Focusing a
// tile does also focus the pane in its tab, exactly as clicking its sidebar row
// would, but the reverse does not hold: a script that splits a pane in that tab
// moves the tab's focus to the new pane, and the user is still looking at, and
// typing into, the tile.
//
// # A viewer's grid
//
// A phone can have a grid too (wire.CapViewerGrid), and of the four answers it
// changes only the first: which panes it is streamed. It sizes nothing, since a
// viewer owns no geometry, and draws each terminal at the size the desk gave it.
// It moves nothing either. The workspace it follows, that workspace's tab and
// focus, and every other window are as they were, so there is nothing to put
// back when it closes:
//
//	                       a window's grid              a viewer's grid
//	focus                  always some tile             the tile it has opened, or none
//	last agent quits       closes                       stays, empty
//	workspace.focus, …     leave it                     go on underneath it
//	taken down by          the above, or agents.grid    agents.grid only
//
// Staying up when it is empty is what lets the phone treat the grid as its own
// screen: on is on until it says otherwise, across a catway restart as well.
//
// The tile a viewer opens need not have been on its grid, or run an agent at
// all (wire.CapViewerPane). Naming a pane gives it a tile, so a grid of one tile
// that names its pane is how a phone reads a pane the desk is not showing.

// agentGrid is the state of one window's grid while it is on.
type agentGrid struct {
	// area is the window's cell grid at the grid's font size, zero until the
	// client has reported one. The view's own area is left alone meanwhile, so
	// turning the grid off lays the workspace out at the size it had.
	area  layout.Rect
	slots app.AgentSlots
	// focus is the tile the window types into, 0 when there is none to offer
	// (every tile's workspace is locked) and for a viewer that has not opened
	// one.
	focus uint32
	// ws and pane are where the window was when the grid opened, which is where
	// turning it off goes back to. moved records that focusing a tile changed
	// ws's own active tab or focus, the one case in which going back means
	// putting that right too. Restoring it regardless would undo what another
	// window on ws did in the meantime.
	ws    string
	pane  layout.PaneID
	moved bool
	// recheck is armed while a tile whose agent quit is being held.
	recheck *time.Timer
}

// gridWant is a window that asked for the grid at connect time, before any
// agent was known. That is the ordinary case after a catway restart: the page
// reconnects at once, and the agents are detected again over the next moments.
type gridWant struct {
	area  layout.Rect
	max   int    // AgentSlots.Max
	pane  uint32 // the tile to focus, 0 for no preference
	until time.Time
	armed bool
}

const (
	// gridWantFor bounds how long a reconnecting window waits for an agent. Past
	// it the user has been looking at a workspace long enough that swapping it
	// for a grid would be an interruption rather than a restoration.
	gridWantFor = 15 * time.Second
	// gridSettle is the pause between the first agent turning up and the grid
	// opening. They are detected one at a time, and opening on the first would
	// resize it again for each one that follows.
	gridSettle = 750 * time.Millisecond
)

// --- the four answers -----------------------------------------------------------

// viewPanes is the panes one window shows: its grid's tiles, the pane that fills
// it, or its workspace's active tab.
func (o *orch) viewPanes(c *client) []layout.PaneID {
	if c != nil && c.view.fill != nil {
		return []layout.PaneID{layout.PaneID(c.view.fill.pane)}
	}
	if c != nil && c.view.grid != nil {
		panes := c.view.grid.slots.Panes()
		out := make([]layout.PaneID, len(panes))
		for i, pid := range panes {
			out[i] = layout.PaneID(pid)
		}
		return out
	}
	return o.session.VisiblePaneIDsIn(o.viewWS(c))
}

// focusedFor is the pane one window types into. A nil connection is the
// view-less caller and gets the primary window's answer, as viewWS does.
func (o *orch) focusedFor(c *client) (layout.PaneID, bool) {
	if c == nil {
		c = o.primaryView()
	}
	if c != nil && c.view.grid != nil {
		return layout.PaneID(c.view.grid.focus), c.view.grid.focus != 0
	}
	return o.session.FocusedPaneIn(o.viewWS(c))
}

// gridTiles lays one window's grid out. The rects are what the window draws and
// what the terminals are sized to, so both come from here.
func (o *orch) gridTiles(c *client) []layout.PaneInfo {
	g := c.view.grid
	area := g.area
	if area.Width == 0 || area.Height == 0 {
		area = o.viewArea(c)
	}
	panes := g.slots.Panes()
	out := make([]layout.PaneInfo, len(panes))
	for i, r := range layout.Tiles(len(panes), area) {
		out[i] = layout.PaneInfo{ID: layout.PaneID(panes[i]), Rect: r, InnerRect: r, IsFocused: panes[i] == g.focus}
	}
	return out
}

// gridLayout replaces a layout message's panes with the window's tiles. The
// workspaces and tabs stay as built: they describe the workspace the focused
// tile is in.
func (o *orch) gridLayout(c *client, msg *browserproto.Layout) {
	g := c.view.grid
	msg.Panes = make([]browserproto.PaneRectInfo, 0, app.AgentGridMax)
	msg.Borders = []browserproto.BorderInfo{} // nothing here can be dragged
	for _, info := range o.gridTiles(c) {
		pub, _ := o.session.PublicPaneID(info.ID)
		p := browserproto.PaneRectFrom(info, pub)
		p.FlagInfo = app.NewFlagInfo(o.session.PaneFlag(info.ID))
		msg.Panes = append(msg.Panes, p)
	}
	msg.AgentGrid = &browserproto.AgentGridInfo{
		Cols: g.area.Width, Rows: g.area.Height,
		More: g.slots.More, MoreBlocked: g.slots.MoreBlocked,
	}
}

// sizeWindowPanes overrides the workspace-derived size of every pane that is a
// tile or fills a window, in place. A pane two windows show is sized by the one
// used most recently; the other scales what it is sent to fit. No other pane is
// touched, which is what makes opening a grid, or filling a window, free for the
// rest.
//
// It also records which panes a grid came to size (tileSized): who wins a pane is
// decided here, and the diff panel goes by the same answer.
func (o *orch) sizeWindowPanes(grids map[uint32][2]uint16) {
	o.tileSized = nil // also when nothing below runs: no grid is up
	if !o.anyWindowSizes() {
		return
	}
	claimed := map[uint32]bool{}
	for _, c := range o.focusOrder { // most recently used first
		if _, ok := o.conns[c]; !ok || c.viewer {
			continue // a viewer owns no geometry
		}
		if f := c.view.fill; f != nil {
			if _, live := grids[f.pane]; live && !claimed[f.pane] {
				claimed[f.pane] = true
				// Until the window has said how many cells it holds, the pane
				// keeps the size it has. Guessing would resize it twice.
				if f.area.Width > 0 && f.area.Height > 0 {
					grids[f.pane] = [2]uint16{f.area.Width, f.area.Height} // no header row
				}
			}
			continue
		}
		if c.view.grid == nil {
			for _, id := range o.viewPanes(c) {
				claimed[uint32(id)] = true // keeps its workspace's size
			}
			continue
		}
		for _, t := range o.gridTiles(c) {
			pid := uint32(t.ID)
			if _, live := grids[pid]; !live || claimed[pid] {
				continue
			}
			claimed[pid] = true
			cols, rows := innerGrid(browserproto.Rect{0, 0, t.Rect.Width, t.Rect.Height})
			grids[pid] = [2]uint16{cols, rows}
			if o.tileSized == nil {
				o.tileSized = make(map[uint32]bool)
			}
			o.tileSized[pid] = true
		}
	}
}

func (o *orch) anyWindowSizes() bool {
	for c := range o.conns {
		if c.view.sizesPanes() {
			return true
		}
	}
	return false
}

// sizeContested reports whether a window coming forward or going back can change
// a pane's size because of a grid or a fill: some pane is on this window and on
// another one, and at least one of the two gives it a size of its own. It is
// sharedSizerWorkspace's question for those, asked for the same reason.
func (o *orch) sizeContested(c *client) bool {
	if c.viewer || !o.anyWindowSizes() {
		return false
	}
	for x := range o.conns {
		if x == c || x.viewer || (!c.view.sizesPanes() && !x.view.sizesPanes()) {
			continue
		}
		for pid := range c.view.visible {
			if x.view.visible[pid] {
				return true
			}
		}
	}
	return false
}

// paneWatched reports whether a pane is being looked at closely enough for a
// finished agent to count as seen. On screen is enough in a workspace, where the
// pane is one of the few the user chose to have there. It is not enough on a
// grid: eight agents are on screen at once precisely so that the user can
// notice which one is done, and marking it seen for being there would take that
// away. A tile is seen when it is focused.
func (o *orch) paneWatched(pid uint32) bool {
	if !o.visible[pid] {
		return false
	}
	tiled := false
	for c := range o.conns {
		switch {
		case !c.view.visible[pid]:
		case c.view.grid == nil || c.view.grid.focus == pid:
			return true
		default:
			tiled = true
		}
	}
	// On screen with no window claiming it is the headless case: the session's
	// default viewport, which counts as before.
	return !tiled
}

// --- agents in, tiles out ---------------------------------------------------------

// gridAgents is every running agent in session order. It reads the sidebar's
// own rollup, so the grid and the AGENTS section can never disagree about what
// an agent is (an editor that reports over the hook API is not one, a plugin
// that runs one is). An exited pane may still carry its agent's name for a
// moment; what is on screen there is a corpse, not a console.
func (o *orch) gridAgents() []app.GridAgent {
	items := o.agentsMsg().Items
	out := make([]app.GridAgent, 0, len(items))
	for _, it := range items {
		if rt := o.panes[it.Pane]; rt == nil || rt.exited != nil {
			continue
		}
		since := time.Duration(it.SinceMs) * time.Millisecond
		if it.SinceMs < 0 {
			since = 1<<63 - 1 // unknown sorts as the longest ago
		}
		out = append(out, app.GridAgent{Pane: it.Pane, State: it.State, Seen: it.Seen, Since: since})
	}
	return out
}

// paneTileable reports whether a pane can be on a grid at all: it is still in
// the session, in a workspace that is awake. A sleeping workspace's panes have no
// terminal behind them.
func (o *orch) paneTileable(pid uint32) bool {
	ws := o.session.PaneWorkspace(layout.PaneID(pid))
	return ws != nil && !ws.Asleep
}

// syncAgentGrid reconciles one window's grid with the running agents. tiles
// reports that the set or order of tiles changed (sizes and frames follow),
// info that only what the layout says about the rest did.
//
// The last agent leaving closes a window's grid: an empty one has nothing to
// show and nowhere to type.
func (o *orch) syncAgentGrid(c *client) (tiles, info bool) {
	g := c.view.grid
	// The tile being typed into outlives its agent, but not its shell: an exited
	// pane takes no input, so there is nobody to take it away from. A viewer has
	// its tile open to read, and the last screen of a program that exited is
	// often what it came for, so there only the pane going away ends it.
	keep := g.focus
	if rt := o.panes[keep]; !c.viewer && (rt == nil || rt.exited != nil) {
		keep = 0
	}
	more, blocked := g.slots.More, g.slots.MoreBlocked
	at := g.slots.Index(g.focus)
	tiles, wait := g.slots.Sync(o.gridAgents(), o.paneTileable, keep, time.Now())

	if g.recheck != nil {
		g.recheck.Stop()
		g.recheck = nil
	}
	if len(g.slots.Panes()) == 0 && !c.viewer {
		// Only the window goes back. The tabs are left as they are, because
		// nobody asked for this and somebody may be typing in one of them.
		o.closeAgentGrid(c, false)
		return true, true
	}
	if wait > 0 {
		g.recheck = time.AfterFunc(wait, func() {
			o.post(func() { o.gridsDirty = true }) // flushed as this turn ends
		})
	}
	switch {
	case g.slots.Index(g.focus) >= 0:
	case c.viewer:
		g.focus = 0 // it opens tiles itself; nothing is opened for it
	default:
		o.pickGridFocus(c, at)
	}
	return tiles, more != g.slots.More || blocked != g.slots.MoreBlocked
}

// pickGridFocus puts the focus on a tile nobody clicked: the one now at the lost
// tile's place, or the next one along whose workspace is not locked.
//
// The session is deliberately not told. Another window may be on that tile's
// workspace, and switching its tab because an agent exited somewhere else would
// move the pane its user is typing into.
func (o *orch) pickGridFocus(c *client, at int) {
	g := c.view.grid
	g.focus = 0
	panes := g.slots.Panes()
	at = max(at, 0)
	for i := range panes {
		pid := panes[(at+i)%len(panes)]
		ws := o.session.PaneWorkspace(layout.PaneID(pid))
		if ws == nil || ws.Locked {
			continue
		}
		g.focus = pid
		c.view.ws = ws.ID // the tabs, the census and any phone following along
		o.connsDirty = true
		return
	}
}

// flushAgentGrids runs after a loop turn that may have changed which agents are
// running or what they need. Between turns rather than where the agent state is
// published, on the flushClients pattern: re-laying a grid out runs applyModel,
// and publishAgent is called from inside loops over the panes applyModel prunes.
func (o *orch) flushAgentGrids() {
	if !o.gridsDirty {
		return
	}
	o.gridsDirty = false
	apply := false
	var relabel []*client
	for c := range o.conns {
		if c.view.gridWant != nil {
			o.armGridWant(c)
		}
		if c.view.grid == nil {
			continue
		}
		tiles, info := o.syncAgentGrid(c)
		if tiles {
			apply = true
		} else if info {
			relabel = append(relabel, c)
		}
	}
	if apply {
		o.applyModel()
		return
	}
	for _, c := range relabel {
		o.send(c, o.viewportLayoutFor(c))
	}
}

// armGridWant opens a reconnected window's grid once agents have turned up.
func (o *orch) armGridWant(c *client) {
	w := c.view.gridWant
	if time.Now().After(w.until) {
		c.view.gridWant = nil
		return
	}
	if w.armed || len(o.gridAgents()) == 0 {
		return
	}
	w.armed = true
	time.AfterFunc(gridSettle, func() {
		o.post(func() {
			// Moving the window anywhere clears the want, so a user who did not
			// wait is not interrupted.
			if _, ok := o.conns[c]; !ok || c.view.gridWant != w {
				return
			}
			c.view.gridWant = nil
			if o.openAgentGrid(c, w.area, w.max, w.pane) {
				o.applyModel()
			}
		})
	})
}

// --- on and off -------------------------------------------------------------------

// openAgentGrid puts one window's grid on, reporting false when no agent is
// running. tiles caps how many there are (AgentSlots.Max). focus is the tile to
// start on, for a window getting its grid back; otherwise it is the agent the
// window was already typing to, or the first one. A viewer's opens with no agents
// too, and on no tile unless it names a pane, which then has one. The caller
// applies the model.
func (o *orch) openAgentGrid(c *client, area layout.Rect, tiles int, focus uint32) bool {
	wsID := o.viewWS(c)
	pane, _ := o.session.FocusedPaneIn(wsID)
	g := &agentGrid{area: area, ws: wsID, pane: pane}
	g.slots.Max = tiles
	named := uint32(0)
	if c.viewer {
		named = focus // a window's focus is only a preference among the agents
	}
	g.slots.Sync(o.gridAgents(), o.paneTileable, named, time.Now())
	if c.viewer {
		g.area = layout.Rect{} // it declares no geometry, whatever it sent
		if g.slots.Index(focus) >= 0 {
			g.focus = focus
		}
		c.view.grid = g
		return true
	}
	if len(g.slots.Panes()) == 0 {
		return false
	}
	c.view.gridWant = nil
	c.view.fill = nil // the grid is the other thing a window can be given over to
	c.view.grid = g
	switch {
	case g.slots.Index(focus) >= 0:
		o.pickGridFocus(c, g.slots.Index(focus))
	case g.slots.Index(uint32(pane)) >= 0:
		g.focus = uint32(pane) // in the workspace the window is on, locked or not
	default:
		o.pickGridFocus(c, 0)
	}
	return true
}

// closeAgentGrid takes one window's grid down and returns the window to where it
// opened it from. restore also puts back the tab and focus of that workspace, if
// focusing a tile moved them. The caller applies the model.
func (o *orch) closeAgentGrid(c *client, restore bool) {
	g := c.view.grid
	o.leaveAgentGrid(c)
	if c.viewer {
		return // it never went anywhere, and "" (follow the primary) must stay ""
	}
	c.view.ws = g.ws
	if restore && g.moved {
		if wsID, err := o.session.RevealPaneView(g.pane); err == nil {
			c.view.ws = wsID
		}
	}
	o.noteViewArea(c)
	o.connsDirty = true
}

// leaveAgentGrid only takes the grid down, for a command that is about to say
// where the window goes instead.
func (o *orch) leaveAgentGrid(c *client) {
	c.view.gridWant = nil
	if g := c.view.grid; g != nil {
		if g.recheck != nil {
			g.recheck.Stop()
		}
		c.view.grid = nil
	}
}

// focusableTile refuses a tile whose workspace is locked, as its sidebar row
// does. The tile already focused is exempt: locking the workspace one is working
// in does not throw one out of it anywhere else either.
func (o *orch) focusableTile(c *client, pid uint32) error {
	ws := o.session.PaneWorkspace(layout.PaneID(pid))
	if ws != nil && ws.Locked && pid != c.view.grid.focus {
		return fmt.Errorf("%s is locked — unlock it to reach this agent", ws.DisplayName())
	}
	return nil
}

// focusGridTile is the user choosing a tile: a click, or a directional move.
func (o *orch) focusGridTile(c *client, pid uint32) error {
	g := c.view.grid
	if err := o.focusableTile(c, pid); err != nil {
		return err
	}
	wsID, err := o.session.RevealPaneView(layout.PaneID(pid))
	if err != nil {
		return err
	}
	g.focus = pid
	c.view.ws = wsID
	if wsID == g.ws {
		g.moved = true
	}
	o.connsDirty = true
	o.applyModel() // a revealed tab changes what other windows on it show
	return nil
}

// SetAgentGrid implements agents.grid for a caller with no window: the one the
// user touched last.
func (o *orch) SetAgentGrid(r app.Responder, p app.AgentGridParams) {
	o.setAgentGrid(o.primaryView(), r, p)
}

func (b viewBackend) SetAgentGrid(r app.Responder, p app.AgentGridParams) {
	b.orch.setAgentGrid(b.c, r, p)
}

func (o *orch) setAgentGrid(c *client, r app.Responder, p app.AgentGridParams) {
	if c == nil {
		r.Fail("no window is open to show the agent grid in")
		return
	}
	on := c.view.grid == nil
	if p.On != nil {
		on = *p.On
	}
	if c.viewer {
		o.setViewerGrid(c, on, p)
		r.OK(gridResult(c))
		return
	}
	area := layout.Rect{Width: p.Cols, Height: p.Rows}
	sized := area.Width > 0 && area.Height > 0
	switch {
	case !on && c.view.grid == nil:
		c.view.gridWant = nil // off is off, including one still waiting for agents
	case !on:
		if sized {
			c.view.area = area // before closing, which records it for the workspace
		}
		o.closeAgentGrid(c, true)
		o.applyModel()
	case c.view.grid == nil:
		if !o.openAgentGrid(c, area, p.Max, 0) {
			r.Fail("no agents are running")
			return
		}
		o.applyModel()
	default:
		g := c.view.grid
		resized := sized && area != g.area
		if resized {
			g.area = area
		}
		capped := p.Max > 0 && p.Max != g.slots.Max
		if capped {
			g.slots.Max = p.Max
		}
		if resized || capped {
			o.applyModel()
		}
	}
	r.OK(gridResult(c))
}

// setViewerGrid is agents.grid from a viewer. The call states the whole of what
// the phone is showing (on, how many tiles, which one is open), so a phone that
// was folded and then tapped twice in a row converges on the last of them.
//
// The pane it has open is given a tile by applyModel's sync if it has none. One
// that is not there to be shown leaves nothing open, and is not an error: the
// phone's roster is always a moment behind the session.
func (o *orch) setViewerGrid(c *client, on bool, p app.AgentGridParams) {
	g := c.view.grid
	switch {
	case !on && g == nil:
		return
	case !on:
		o.closeAgentGrid(c, false)
	case g == nil:
		o.openAgentGrid(c, layout.Rect{}, p.Max, p.Pane)
	default:
		if p.Max > 1 && g.slots.Max == 1 {
			// The phone was reading one pane and now wants the agents side by
			// side. Tiles keep their places once they have them, but a lone tile
			// never had one, so this grid opens in session order like any other
			// and not with that pane first.
			g.slots = app.AgentSlots{}
		}
		if p.Max > 0 {
			g.slots.Max = p.Max
		}
		g.focus = p.Pane
	}
	o.applyModel()
}

func gridResult(c *client) app.AgentGridResult {
	g := c.view.grid
	if g == nil {
		return app.AgentGridResult{}
	}
	return app.AgentGridResult{On: true, Tiles: len(g.slots.Panes()), More: g.slots.More}
}

// --- commands issued while the grid is on ---------------------------------------------

// AgentGridCommand implements app's optional agentGridBackend seam for a caller
// with no window (catctl, a hook, a runbook step). Those act on the session, and
// carry on doing so under a grid; only focusing a pane that is a tile is the
// grid's to answer, because the window's focus is what they mean to move.
func (o *orch) AgentGridCommand(name string, dec app.ParamDecoder, r app.Responder) bool {
	c := o.primaryView()
	if c == nil || c.view.grid == nil || (name != app.CmdPaneFocus && name != app.CmdAgentFocus) {
		return false
	}
	var p app.PaneParams
	if dec.Decode(&p) != nil || c.view.grid.slots.Index(p.Pane) < 0 {
		return false
	}
	o.answer(r, o.focusGridTile(c, p.Pane))
	return true
}

// AgentGridCommand on viewBackend is the issuing window's own grid. Without this
// shadow the embedded *orch would answer for the primary window.
func (b viewBackend) AgentGridCommand(name string, dec app.ParamDecoder, r app.Responder) bool {
	return b.orch.gridWindowCommand(b.c, name, dec, r)
}

func (o *orch) answer(r app.Responder, err error) {
	if err != nil {
		r.Fail(err.Error())
		return
	}
	r.OK(nil)
}

// gridWindowCommand is what a command means in a window whose grid is on. It
// reports whether it answered; false hands the command to the ordinary table.
//
// Three groups. Focus moves among the tiles. Asking to see something else (a
// workspace, a tab, a pane with no tile) leaves the grid and then does what was
// asked. Rearranging splits is refused, since there are none on screen: the
// split would happen in a tab the user cannot see. Everything else (close,
// rename, flag, scroll, copy) names its pane and works on a tile as on any pane.
//
// Params that do not decode are left to the table, which reports them in its own
// words.
//
// A viewer's commands are never the grid's: they mean what they mean without one.
func (o *orch) gridWindowCommand(c *client, name string, dec app.ParamDecoder, r app.Responder) bool {
	if c == nil || c.viewer {
		return false
	}
	g := c.view.grid
	switch name {
	case app.CmdWorkspaceFocus, app.CmdWorkspaceCreate, app.CmdWorktreeCreate, app.CmdWorktreeOpen:
		o.leaveAgentGrid(c) // with no grid on, this drops a pending gridWant
		return false
	case app.CmdTabFocus, app.CmdTabCreate:
		// These stay in the workspace the tab bar is showing, which is now this
		// window's to size. The others name one of their own (setViewWorkspace).
		o.leaveAgentGrid(c)
		o.noteViewArea(c)
		return false
	}
	if g == nil {
		return false
	}

	switch name {
	case app.CmdPaneFocus, app.CmdAgentFocus, app.CmdLedgerJump:
		// ledger.jump names its pane in the same field, and is a focus with a
		// scroll after it.
		var p app.PaneParams
		if dec.Decode(&p) != nil {
			return false
		}
		if g.slots.Index(p.Pane) < 0 {
			// Not on the grid: leave it and show the pane. pane.focus alone does
			// not switch tabs, because it is normally sent for a pane already on
			// screen; from here it need not be.
			if _, err := o.session.RevealPaneView(layout.PaneID(p.Pane)); err == nil {
				o.leaveAgentGrid(c)
			}
			return false
		}
		if name == app.CmdLedgerJump {
			_ = o.focusGridTile(c, p.Pane) // a locked tile still scrolls
			return false
		}
		o.answer(r, o.focusGridTile(c, p.Pane))
		return true

	case app.CmdPaneFocusDirection:
		var p app.DirParams
		if dec.Decode(&p) != nil {
			return false
		}
		nav, ok := app.NavDirection(p.Dir)
		if !ok {
			return false
		}
		tiles := o.gridTiles(c)
		if at := g.slots.Index(g.focus); at >= 0 {
			if id, ok := layout.FindInDirection(&tiles[at], nav, tiles); ok {
				o.answer(r, o.focusGridTile(c, uint32(id)))
				return true
			}
		}
		r.OK(nil) // nothing that way, as at the edge of a tab
		return true

	case app.CmdPaneCycle:
		var p app.CycleParams
		if dec.Decode(&p) != nil {
			return false
		}
		step := 1
		if !p.Next {
			step = -1
		}
		panes := g.slots.Panes()
		at := max(g.slots.Index(g.focus), 0)
		for i := 1; i < len(panes); i++ {
			pid := panes[(at+i*step+i*len(panes))%len(panes)]
			// A locked tile is stepped over rather than stopped at, or a cycle
			// could never get past it.
			if ws := o.session.PaneWorkspace(layout.PaneID(pid)); ws == nil || ws.Locked {
				continue
			}
			o.answer(r, o.focusGridTile(c, pid))
			return true
		}
		r.OK(nil)
		return true

	case app.CmdPaneZoom:
		// Zoom is "give this one the whole area", and a tile's whole area is its
		// workspace: this is how a tile is opened.
		var p app.OptPaneParams
		if err := dec.Decode(&p); err != nil && err != app.ErrNoParams {
			return false
		}
		pid := g.focus
		if p.Pane != nil {
			pid = *p.Pane
		}
		if g.slots.Index(pid) < 0 {
			r.Fail("no such tile")
			return true
		}
		if err := o.focusableTile(c, pid); err != nil {
			r.Fail(err.Error())
			return true
		}
		wsID, err := o.session.RevealPaneView(layout.PaneID(pid))
		if err != nil {
			r.Fail(err.Error())
			return true
		}
		o.setViewWorkspace(c, wsID) // leaves the grid
		o.applyModel()
		r.OK(nil)
		return true

	case app.CmdPaneClose:
		var p app.OptPaneParams
		if err := dec.Decode(&p); err != nil && err != app.ErrNoParams {
			return false
		}
		if p.Pane == nil && g.focus == 0 {
			// The table would fall back to the workspace's focused pane, which
			// is not on screen.
			r.Fail("no focused tile")
			return true
		}
		return false

	case app.CmdNavBack:
		// Back from the grid is where it was opened from.
		o.closeAgentGrid(c, true)
		o.applyModel()
		r.OK(nil)
		return true

	case app.CmdNavForward, app.CmdPaneLast:
		r.OK(nil) // nowhere to go, which these have always answered silently
		return true

	case app.CmdPaneSplit, app.CmdPaneSwap, app.CmdPaneSwapWith, app.CmdPaneResizeBorder:
		r.Fail("not on the agent grid — open the agent in its workspace first")
		return true
	}
	return false
}
