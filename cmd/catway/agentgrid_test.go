//go:build ghostty

package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/orchestration"
)

// The agent grid. As with the view tests, what these guard against is the
// silent wrong: a keystroke reaching a pane that is not on screen, a terminal
// left at its tile's size, or a pane that was never a tile being resized.

// gridOrch builds a session with one workspace per agent, each holding a shell
// tab in front of the agent's tab, so an agent is never on screen by accident.
// agents[i] is the agent pane of workspaces[i]; w1 (the session's original
// workspace) has only a shell.
func gridOrch(t *testing.T, n int) (o *orch, home string, workspaces []string, agents []uint32) {
	t.Helper()
	o, err := newOrch(filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	if err != nil {
		t.Fatalf("newOrch: %v", err)
	}
	home = o.session.Workspaces()[0].ID
	for range n {
		ws, err := o.session.CreateWorkspace()
		if err != nil {
			t.Fatalf("CreateWorkspace: %v", err)
		}
		id, _ := o.session.FocusedPaneIn(ws)
		workspaces, agents = append(workspaces, ws), append(agents, uint32(id))
		if _, _, err := o.session.CreateTabIn(ws); err != nil {
			t.Fatalf("CreateTabIn: %v", err)
		}
	}
	if err := o.session.FocusWorkspace(home); err != nil {
		t.Fatal(err)
	}
	o.syncDaemon()
	o.refreshViewport()
	for _, pid := range agents {
		setAgent(o, pid, "claude", "working")
	}
	return o, home, workspaces, agents
}

func setAgent(o *orch, pid uint32, agent, state string) {
	o.onPaneAgent(orchestration.PaneAgent{PaneID: pid, Agent: agent, State: state})
	o.flushAgentGrids() // what run() does after the closure
}

// gridCmd turns the grid on or off as the page does, with the cells of the mode
// it is switching to: the grid's smaller type fits 240x80 where the workspace
// has 200x60.
func gridCmd(t *testing.T, o *orch, c *client, on bool) {
	t.Helper()
	p := browserproto.AgentGridParams{On: &on, Cols: 200, Rows: 60}
	if on {
		p.Cols, p.Rows = 240, 80
	}
	o.handleCmd(c, cmd(t, "", browserproto.CmdAgentGrid, p))
}

func layoutPanes(l *browserproto.Layout) (ids []uint32) {
	for _, p := range l.Panes {
		ids = append(ids, p.Pane)
	}
	return ids
}

func sizeOf(o *orch, pid uint32) string {
	return fmt.Sprintf("%dx%d", o.panes[pid].cols, o.panes[pid].rows)
}

func sizes(o *orch) map[uint32]string {
	out := map[uint32]string{}
	for pid := range o.panes {
		out[pid] = sizeOf(o, pid)
	}
	return out
}

// On, then off: every agent is on screen at its tile's size, nothing else is
// touched, and turning it off leaves no trace.
func TestAgentGridRoundTrip(t *testing.T) {
	o, home, _, agents := gridOrch(t, 4)
	c := openWindow(o, home, 200, 60)
	drain(c)
	before := sizes(o)

	gridCmd(t, o, c, true)
	l := lastLayout(t, c)
	if l == nil || l.AgentGrid == nil {
		t.Fatal("no grid layout after agents.grid")
	}
	if got := layoutPanes(l); !slices.Equal(got, agents) {
		t.Fatalf("tiles = %v, want %v", got, agents)
	}
	if len(l.Borders) != 0 {
		t.Fatalf("a grid has no borders to drag, got %d", len(l.Borders))
	}
	for i, p := range l.Panes {
		// The rect the window draws and the size the terminal was given must
		// agree, or the program wraps at a column nobody can see.
		if got, want := sizeOf(o, p.Pane), fmt.Sprintf("%dx%d", p.Inner[2], p.Inner[3]); got != want {
			t.Errorf("tile %d is a %s terminal drawn in %s", i, got, want)
		}
		if got := sizeOf(o, p.Pane); got != "120x39" { // 240x80 in 2×2, less the header row
			t.Errorf("tile %d is %s, want 120x39", i, got)
		}
		if !c.view.visible[p.Pane] {
			t.Errorf("tile %d is not streamed", i)
		}
	}
	for pid, was := range before {
		if !slices.Contains(agents, pid) && sizeOf(o, pid) != was {
			t.Errorf("pane %d is not a tile but went from %s to %s", pid, was, sizeOf(o, pid))
		}
	}

	gridCmd(t, o, c, false)
	l = lastLayout(t, c)
	if l.AgentGrid != nil || activeWSOf(l) != home {
		t.Fatalf("after off: grid=%v workspace=%s, want none on %s", l.AgentGrid, activeWSOf(l), home)
	}
	for pid, was := range before {
		if sizeOf(o, pid) != was {
			t.Errorf("pane %d did not get its size back: %s, was %s", pid, sizeOf(o, pid), was)
		}
	}
}

// No agents, nothing to show: the command says so and the window stays put.
func TestAgentGridNeedsAnAgent(t *testing.T) {
	o, home, _, _ := gridOrch(t, 0)
	c := openWindow(o, home, 200, 60)
	drain(c)
	o.handleCmd(c, cmd(t, "g", browserproto.CmdAgentGrid, nil))
	res, ok := recvDown(t, c).(*browserproto.CmdResult)
	if !ok || res.Ok {
		t.Fatalf("got %+v, want a refusal", res)
	}
	if c.view.grid != nil {
		t.Fatal("an empty grid opened")
	}
}

// Keys go to the focused tile, and go on doing so when something else moves the
// focus inside that tile's tab.
func TestAgentGridKeysReachTheFocusedTile(t *testing.T) {
	o, home, workspaces, agents := gridOrch(t, 3)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)

	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[1]}))
	if rt := o.inputTarget(c, 0); rt == nil || rt.id != agents[1] {
		t.Fatalf("keys go to %+v, want tile %d", rt, agents[1])
	}
	if l := lastLayout(t, c); l.AgentGrid == nil || activeWSOf(l) != workspaces[1] {
		t.Fatalf("focusing a tile left the grid or the wrong workspace is behind it: %+v", l)
	}

	// A script splits the tile's tab. SplitPane focuses the new pane there.
	target := layout.PaneID(agents[1])
	if _, err := o.session.SplitPane(&target, layout.Horizontal); err != nil {
		t.Fatal(err)
	}
	o.applyModel()
	if id, _ := o.session.FocusedPaneIn(workspaces[1]); uint32(id) == agents[1] {
		t.Fatal("test setup: the split did not take the tab's focus")
	}
	if rt := o.inputTarget(c, 0); rt == nil || rt.id != agents[1] {
		t.Fatalf("keys left the tile for %+v", rt)
	}
	// "close pane" from the palette names no pane. It means the tile.
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneClose, nil))
	if o.panes[agents[1]] != nil {
		t.Fatal("closing the focused tile closed something else")
	}
	if c.view.grid == nil || c.view.grid.focus == 0 || c.view.grid.focus == agents[1] {
		t.Fatalf("no tile took the focus: %+v", c.view.grid)
	}
}

// Asking to see something else leaves the grid; a second tile does not.
func TestAgentGridLeaving(t *testing.T) {
	o, home, workspaces, agents := gridOrch(t, 2)
	shell := uint32(o.session.Workspaces()[0].Tabs[0].Layout.Focused())
	cases := []struct {
		name   string
		cmd    string
		params any
		wantWS string // "" = still on the grid
	}{
		{"another tile", browserproto.CmdAgentFocus, browserproto.PaneParams{Pane: agents[1]}, ""},
		{"a direction", browserproto.CmdPaneFocusDirection, browserproto.DirParams{Dir: "right"}, ""},
		{"cycle", browserproto.CmdPaneCycle, browserproto.CycleParams{Next: true}, ""},
		{"a workspace", browserproto.CmdWorkspaceFocus, browserproto.WorkspaceParams{ID: workspaces[1]}, workspaces[1]},
		{"a tab", browserproto.CmdTabFocus, browserproto.TabParams{Num: 1}, workspaces[0]},
		{"a pane with no tile", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: shell}, home},
		{"opening a tile", browserproto.CmdPaneZoom, browserproto.OptPaneParams{Pane: &agents[1]}, workspaces[1]},
		{"back", browserproto.CmdNavBack, nil, home},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := openWindow(o, home, 200, 60)
			defer o.dropConn(c)
			gridCmd(t, o, c, true)
			o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[0]}))
			drain(c)

			o.handleCmd(c, cmd(t, "", tc.cmd, tc.params))
			l := lastLayout(t, c)
			if l == nil {
				t.Fatal("the window was not told")
			}
			if tc.wantWS == "" {
				if l.AgentGrid == nil || c.view.grid.focus != agents[1] {
					t.Fatalf("grid=%v focus=%d, want the grid with focus on %d", l.AgentGrid, c.view.grid.focus, agents[1])
				}
				return
			}
			if l.AgentGrid != nil || activeWSOf(l) != tc.wantWS {
				t.Fatalf("grid=%v on %s, want no grid on %s", l.AgentGrid, activeWSOf(l), tc.wantWS)
			}
		})
	}
}

// Leaving by a command that then fails must still be told to the window.
func TestAgentGridLeavingByAFailedCommand(t *testing.T) {
	o, home, _, _ := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	drain(c)
	o.handleCmd(c, cmd(t, "", browserproto.CmdWorkspaceFocus, browserproto.WorkspaceParams{ID: "w99"}))
	l := lastLayout(t, c)
	if l == nil || l.AgentGrid != nil {
		t.Fatalf("the window still draws a grid it is not on: %+v", l)
	}
}

// Turning the grid off goes back to the tab it was opened from, even when
// focusing a tile switched it.
func TestAgentGridOffRestoresTheTab(t *testing.T) {
	o, _, workspaces, agents := gridOrch(t, 2)
	c := openWindow(o, workspaces[0], 200, 60) // on the shell tab
	was, _ := o.session.FocusedPaneIn(workspaces[0])
	gridCmd(t, o, c, true)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[0]}))
	if now, _ := o.session.FocusedPaneIn(workspaces[0]); uint32(now) != agents[0] {
		t.Fatalf("focusing a tile should switch its workspace to the agent's tab, focus is %d", now)
	}
	gridCmd(t, o, c, false)
	if now, _ := o.session.FocusedPaneIn(workspaces[0]); now != was {
		t.Fatalf("focus is %d, want %d back", now, was)
	}
}

// Locked workspaces are watched, not used.
func TestAgentGridLockedTile(t *testing.T) {
	o, home, workspaces, agents := gridOrch(t, 3)
	o.session.WorkspaceByID(workspaces[0]).Locked = true
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	if got := c.view.grid.focus; got != agents[1] {
		t.Fatalf("the grid opened focused on %d, want the first unlocked tile %d", got, agents[1])
	}
	drain(c)
	o.handleCmd(c, cmd(t, "f", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[0]}))
	if res, ok := recvDown(t, c).(*browserproto.CmdResult); !ok || res.Ok {
		t.Fatalf("focusing a locked tile answered %+v, want a refusal", res)
	}
	if got := c.view.grid.focus; got != agents[1] {
		t.Fatalf("focus moved to %d", got)
	}
	// Cycling steps over it: 1 → 2 → (0 is locked) → 1.
	for _, want := range []uint32{agents[2], agents[1]} {
		o.handleCmd(c, cmd(t, "", browserproto.CmdPaneCycle, browserproto.CycleParams{Next: true}))
		if got := c.view.grid.focus; got != want {
			t.Fatalf("cycled to %d, want %d", got, want)
		}
	}
}

// Splits are not on screen, so rearranging them is refused rather than done out
// of sight.
func TestAgentGridRefusesSplits(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	drain(c)
	n := len(o.panes)
	o.handleCmd(c, cmd(t, "s", browserproto.CmdPaneSplit, browserproto.SplitParams{Direction: "h", Pane: &agents[0]}))
	if res, ok := recvDown(t, c).(*browserproto.CmdResult); !ok || res.Ok {
		t.Fatalf("split answered %+v, want a refusal", res)
	}
	if len(o.panes) != n {
		t.Fatal("a pane was split")
	}
	// A script is not looking at the grid, and its split is none of the grid's
	// business.
	raw := cmd(t, "", browserproto.CmdPaneSplit, browserproto.SplitParams{Direction: "h", Pane: &agents[0]}).Params
	app.NewDispatcher(o.session, o).Dispatch(browserproto.CmdPaneSplit, app.JSONParamDecoder{Raw: raw}, waiterResponder{o: o})
	if len(o.panes) != n+1 {
		t.Fatal("a view-less split was refused")
	}
	if c.view.grid == nil {
		t.Fatal("a view-less split took the grid down")
	}
}

// An agent on screen among seven others has not been "seen" for finishing there.
func TestAgentGridTileIsSeenWhenFocused(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[0]}))

	setAgent(o, agents[0], "claude", "idle")
	if !rollupItem(t, o, agents[0]).Seen {
		t.Fatal("the focused tile finished in front of the user but is unseen")
	}
	setAgent(o, agents[1], "claude", "idle")
	if rollupItem(t, o, agents[1]).Seen {
		t.Fatal("an unfocused tile's completion was marked seen")
	}
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: agents[1]}))
	if !rollupItem(t, o, agents[1]).Seen {
		t.Fatal("focusing the tile did not mark it seen")
	}
}

// Agents come and go while the grid is up.
func TestAgentGridFollowsTheAgents(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	drain(c)

	shell := uint32(o.session.Workspaces()[0].Tabs[0].Layout.Focused())
	setAgent(o, shell, "codex", "working")
	if l := lastLayout(t, c); l == nil || !slices.Equal(layoutPanes(l), []uint32{agents[0], agents[1], shell}) {
		t.Fatalf("a new agent did not get a tile at the end: %+v", l)
	}

	// Every agent's pane closes: the grid has nothing left and the window goes
	// back to where it was.
	for _, pid := range []uint32{agents[0], agents[1]} {
		id := layout.PaneID(pid)
		if _, err := o.session.ClosePane(&id); err != nil {
			t.Fatal(err)
		}
	}
	setAgent(o, shell, "", "unknown")
	// The agent that quit is held, so end the hold by hand.
	g := c.view.grid
	if g == nil {
		t.Fatal("the grid closed while a tile was still held")
	}
	g.focus = 0
	o.panes[shell].exited = new(int)
	g.slots = app.AgentSlots{}
	o.applyModel()
	if c.view.grid != nil {
		t.Fatal("an empty grid stayed up")
	}
	if l := lastLayout(t, c); l == nil || l.AgentGrid != nil || activeWSOf(l) != home {
		t.Fatalf("the window did not go back to %s: %+v", home, l)
	}
}

// Two windows, one agent: the PTY has one size, and the window used last sets
// it. The tiles nobody else shows are the grid's either way.
func TestAgentGridSharesPanesByRecency(t *testing.T) {
	o, home, workspaces, agents := gridOrch(t, 2)
	id := layout.PaneID(agents[0])
	if _, err := o.session.RevealPaneView(id); err != nil {
		t.Fatal(err)
	}
	work := openWindow(o, workspaces[0], 100, 50) // shows agents[0] full size
	grid := openWindow(o, home, 200, 60)          // opened last, so in front
	gridCmd(t, o, grid, true)
	const tile, full = "120x79", "100x49" // 240x80 halved; 100x50; less a header
	if a, b := sizeOf(o, agents[0]), sizeOf(o, agents[1]); a != tile || b != tile {
		t.Fatalf("with the grid in front: %s and %s, want both %s", a, b, tile)
	}

	o.handleUp(work, &browserproto.Focus{Focused: true})
	if a, b := sizeOf(o, agents[0]), sizeOf(o, agents[1]); a != full || b != tile {
		t.Fatalf("with the workspace in front: %s and %s, want %s and %s", a, b, full, tile)
	}
	o.handleUp(grid, &browserproto.Focus{Focused: true})
	if a := sizeOf(o, agents[0]); a != tile {
		t.Fatalf("grid back in front: %s, want %s", a, tile)
	}
}

// The other window is not dragged along.
func TestAgentGridIsOneWindows(t *testing.T) {
	o, home, _, _ := gridOrch(t, 2)
	a := openWindow(o, home, 200, 60)
	b := openWindow(o, home, 200, 60)
	gridCmd(t, o, b, true)
	if l := lastLayout(t, a); l.AgentGrid != nil || activeWSOf(l) != home {
		t.Fatalf("window A changed: %+v", l)
	}
	if a.view.grid != nil {
		t.Fatal("window A's grid came on")
	}
}

// The grid's cells are its own: a resize while it is on leaves the workspace's
// area alone.
func TestAgentGridResize(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	shell := uint32(o.session.Workspaces()[0].Tabs[0].Layout.Focused())
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	o.handleUp(c, &browserproto.Resize{Cols: 300, Rows: 90})
	if got := sizeOf(o, agents[0]); got != "150x89" {
		t.Errorf("tile is %s, want 150x89", got)
	}
	if got := sizeOf(o, shell); got != "200x59" {
		t.Errorf("the workspace underneath is %s, want 200x59 still", got)
	}
}

// A reconnecting page gets its grid back, at once when the agents are known.
func TestAgentGridSurvivesAReconnect(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	c := &client{o: o, out: make(chan []byte, 256), trans: map[uint32]*browserproto.FrameTranslator{},
		view: view{ws: home, visible: map[uint32]bool{}}}
	o.registerConn(c, &browserproto.Init{Cols: 200, Rows: 60, Workspace: home,
		AgentGrid: &browserproto.AgentGridArea{Cols: 240, Rows: 80, Pane: agents[1]}})
	if l := lastLayout(t, c); l == nil || l.AgentGrid == nil || !slices.Equal(layoutPanes(l), agents) {
		t.Fatalf("the grid did not come back: %+v", l)
	}
	// Whoever was typing when the socket dropped is still typing.
	if rt := o.inputTarget(c, 0); rt == nil || rt.id != agents[1] {
		t.Fatalf("keys go to %+v, want the tile that had the focus, %d", rt, agents[1])
	}

	// With none known yet it waits, and moving the window calls that off.
	o2, home2, _, _ := gridOrch(t, 0)
	c2 := &client{o: o2, out: make(chan []byte, 256), trans: map[uint32]*browserproto.FrameTranslator{},
		view: view{ws: home2, visible: map[uint32]bool{}}}
	o2.registerConn(c2, &browserproto.Init{Cols: 200, Rows: 60, AgentGrid: &browserproto.AgentGridArea{Cols: 240, Rows: 80}})
	if c2.view.grid != nil || c2.view.gridWant == nil {
		t.Fatal("want no grid yet, and one pending")
	}
	o2.handleCmd(c2, cmd(t, "", browserproto.CmdWorkspaceFocus, browserproto.WorkspaceParams{ID: home2}))
	if c2.view.gridWant != nil {
		t.Fatal("choosing a workspace left the grid pending")
	}
}

// After a catway restart the page is back before any agent has been detected. The
// grid opens once they turn up, all of them at once rather than one by one.
func TestAgentGridComesBackWhenTheAgentsDo(t *testing.T) {
	o, home, _, _ := gridOrch(t, 0)
	c := &client{o: o, out: make(chan []byte, 256), trans: map[uint32]*browserproto.FrameTranslator{},
		view: view{ws: home, visible: map[uint32]bool{}}}
	o.registerConn(c, &browserproto.Init{Cols: 200, Rows: 60, AgentGrid: &browserproto.AgentGridArea{Cols: 240, Rows: 80, Pane: 9999}})
	first := uint32(o.session.AllPaneIDs()[0])
	_, second, err := o.session.CreateTabIn(home)
	if err != nil {
		t.Fatal(err)
	}
	o.applyModel()
	setAgent(o, first, "claude", "working")
	if c.view.grid != nil {
		t.Fatal("the grid opened on the first agent, to be resized for each one after it")
	}
	setAgent(o, uint32(second), "codex", "idle")
	// The settle timer posts to the loop, which is this test. Other work (reading
	// the agents' models) may be queued ahead of it.
	for deadline := time.After(5 * time.Second); c.view.grid == nil; {
		select {
		case fn := <-o.mailbox:
			fn()
		case <-deadline:
			t.Fatal("nothing opened the grid")
		}
	}
	if g := c.view.grid; g == nil || len(g.slots.Panes()) != 2 || g.area.Width != 240 {
		t.Fatalf("grid = %+v, want both agents over the page's 240 columns", g)
	}
}

// catctl has no window; its grid is the one the user touched last. Focusing a
// tile from there keeps the grid, focusing anything else is a move.
func TestAgentGridFromAScript(t *testing.T) {
	o, home, _, agents := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	run := func(name string, params any) {
		t.Helper()
		app.NewDispatcher(o.session, o).Dispatch(name,
			app.JSONParamDecoder{Raw: cmd(t, "", name, params).Params}, waiterResponder{o: o})
	}
	run(browserproto.CmdAgentGrid, nil)
	if c.view.grid == nil {
		t.Fatal("the primary window's grid did not come on")
	}
	run(browserproto.CmdAgentFocus, browserproto.PaneParams{Pane: agents[1]})
	if c.view.grid == nil || c.view.grid.focus != agents[1] {
		t.Fatalf("want the grid still up with tile %d focused: %+v", agents[1], c.view.grid)
	}
	run(browserproto.CmdWorkspaceFocus, browserproto.WorkspaceParams{ID: home})
	if c.view.grid != nil {
		t.Fatal("moving the window to a workspace left the grid up")
	}
}
