//go:build ghostty

package main

import (
	"maps"
	"testing"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/layout"
)

// A pane that fills its window (pane.fill). What these guard is, again, the
// silent wrong, and it is worse here than elsewhere because there is no chrome on
// screen to give it away: a window showing one pane and typing into another, a
// terminal left at the window's size inside a split, a program taking over a
// window the user is busy in.

// fillOrch builds one workspace whose tab is split in two, and returns its panes.
// right has the focus.
func fillOrch(t *testing.T) (o *orch, ws string, left, right uint32) {
	t.Helper()
	o, ws, _, left, _ = twoWorkspaceOrch(t)
	if err := o.session.FocusWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	c := openWindow(o, ws, 200, 60)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneSplit, browserproto.SplitParams{Direction: "h"}))
	id, _ := o.session.FocusedPaneIn(ws)
	o.dropConn(c)
	if right = uint32(id); right == left {
		t.Fatal("the split did not take the focus")
	}
	return o, ws, left, right
}

// fillCmd fills the window or gives it back, as the page does: with the cells of
// the mode it is switching to. 200x60 with the chrome is 240x64 without.
func fillCmd(t *testing.T, o *orch, c *client, on bool) {
	t.Helper()
	p := browserproto.FillPaneParams{On: &on, Cols: 200, Rows: 60}
	if on {
		p.Cols, p.Rows = 240, 64
	}
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFill, p))
}

// fillReply records what a caller with no window was told.
type fillReply struct {
	res  app.FillPaneResult
	fail string
}

func (r *fillReply) WantsReply() bool { return true }
func (r *fillReply) OK(data any)      { r.res, _ = data.(app.FillPaneResult) }
func (r *fillReply) Fail(msg string)  { r.fail = msg }

// fillFromPane is pane.fill as a program sends it, over the control socket.
func fillFromPane(t *testing.T, o *orch, p browserproto.FillPaneParams) *fillReply {
	t.Helper()
	r := &fillReply{}
	app.NewDispatcher(o.session, o).Dispatch(browserproto.CmdPaneFill,
		app.JSONParamDecoder{Raw: cmd(t, "", browserproto.CmdPaneFill, p).Params}, r)
	return r
}

func turn(on bool) *bool { return &on }

// On, then off: the pane is alone on screen at the window's size, with no row
// kept for a header, and nothing else is resized either way.
func TestPaneFillRoundTrip(t *testing.T) {
	o, ws, left, right := fillOrch(t)
	c := openWindow(o, ws, 200, 60)
	drain(c)
	before := sizes(o)

	fillCmd(t, o, c, true)
	l := lastLayout(t, c)
	if l == nil || l.Fill == nil {
		t.Fatal("no layout with a fill after pane.fill")
	}
	if l.Fill.Cols != 240 || l.Fill.Rows != 64 {
		t.Errorf("laid out for %dx%d, want the cells the window sent", l.Fill.Cols, l.Fill.Rows)
	}
	want := browserproto.Rect{0, 0, 240, 64}
	if len(l.Panes) != 1 || l.Panes[0].Pane != right || l.Panes[0].Rect != want || l.Panes[0].Inner != want || !l.Panes[0].Focused {
		t.Fatalf("panes = %+v, want pane %d alone, focused, all of %v and no header row", l.Panes, right, want)
	}
	if len(l.Borders) != 0 {
		t.Errorf("%d borders to drag, want none", len(l.Borders))
	}
	if got := sizeOf(o, right); got != "240x64" {
		t.Errorf("its terminal is %s, want 240x64", got)
	}
	if got := sizeOf(o, left); got != before[left] {
		t.Errorf("the pane beside it went from %s to %s", before[left], got)
	}
	if !c.view.visible[right] || c.view.visible[left] {
		t.Errorf("streaming %v, want pane %d and nothing behind it", c.view.visible, right)
	}

	fillCmd(t, o, c, false)
	l = lastLayout(t, c)
	if l.Fill != nil || len(l.Panes) != 2 || len(l.Borders) != 1 {
		t.Fatalf("after off: fill=%v, %d panes, %d borders; want the split back", l.Fill, len(l.Panes), len(l.Borders))
	}
	if after := sizes(o); !maps.Equal(after, before) {
		t.Errorf("sizes after = %v, want %v", after, before)
	}
}

// Everything that moves the focus off the pane gives the window back, with the
// pane at its split's size again. None of these commands knows about fills.
func TestPaneFillEndsWhenTheFocusLeaves(t *testing.T) {
	for name, leave := range map[string]func(o *orch, c *client, left, right uint32){
		"another pane": func(o *orch, c *client, left, _ uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: left}))
		},
		"a direction": func(o *orch, c *client, _, _ uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFocusDirection, browserproto.DirParams{Dir: "left"}))
		},
		"a split": func(o *orch, c *client, _, _ uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdPaneSplit, browserproto.SplitParams{Direction: "v"}))
		},
		"a new tab": func(o *orch, c *client, _, _ uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdTabCreate, nil))
		},
		"another workspace": func(o *orch, c *client, _, _ uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdWorkspaceFocus, browserproto.WorkspaceParams{ID: o.session.Workspaces()[1].ID}))
		},
		"closing it": func(o *orch, c *client, _, right uint32) {
			o.handleCmd(c, cmd(t, "", browserproto.CmdPaneClose, browserproto.OptPaneParams{Pane: &right}))
		},
		"the program exiting": func(o *orch, _ *client, _, right uint32) { dispatchExit(t, o, right, 1) },
		"a script": func(o *orch, _ *client, left, _ uint32) {
			app.NewDispatcher(o.session, o).Dispatch(browserproto.CmdPaneFocus,
				app.JSONParamDecoder{Raw: cmd(t, "", browserproto.CmdPaneFocus, browserproto.PaneParams{Pane: left}).Params}, &fillReply{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			o, ws, left, right := fillOrch(t)
			c := openWindow(o, ws, 200, 60)
			fillCmd(t, o, c, true)
			if c.view.fill == nil {
				t.Fatal("the window was not filled")
			}
			drain(c)
			leave(o, c, left, right)
			if c.view.fill != nil {
				t.Fatal("still filled")
			}
			l := lastLayout(t, c)
			if l == nil || l.Fill != nil {
				t.Fatalf("the window was not told: %+v", l)
			}
			// What is drawn and what the terminal was sized to must agree again.
			for _, p := range l.Panes {
				if rt := o.panes[p.Pane]; rt.exited == nil && (rt.cols != p.Inner[2] || rt.rows != p.Inner[3]) {
					t.Errorf("pane %d is %dx%d drawn in %v", p.Pane, rt.cols, rt.rows, p.Inner)
				}
			}
			if rt := o.panes[right]; rt != nil && rt.cols == 240 {
				t.Errorf("pane %d kept the window's size", right)
			}
		})
	}
}

// Keys go to the pane on screen. This is the rule the rest rests on, asked of
// the function that routes them.
func TestPaneFillKeysReachThePane(t *testing.T) {
	o, ws, left, right := fillOrch(t)
	c := openWindow(o, ws, 200, 60)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFill, browserproto.FillPaneParams{Pane: &left, Cols: 240, Rows: 64}))
	if l := lastLayout(t, c); l.Fill == nil || l.Panes[0].Pane != left {
		t.Fatalf("filling with a pane that did not have the focus showed %+v", l.Panes)
	}
	if rt := o.inputTarget(c, 0); rt == nil || rt.id != left {
		t.Fatalf("keys go to %+v, want pane %d", rt, left)
	}
	if o.viewSees(c, right) {
		t.Error("the pane behind it can still be addressed by the mouse")
	}
}

// A program asks for the window it is being used in. The server does not know how
// many cells that window holds, so it says so and leaves the terminal alone until
// the window has answered: one resize, not two.
func TestPaneFillAskedForByThePane(t *testing.T) {
	o, ws, _, right := fillOrch(t)
	c := openWindow(o, ws, 200, 60)
	drain(c)
	was := sizeOf(o, right)

	// Cells from a caller that cannot know them are not believed.
	r := fillFromPane(t, o, browserproto.FillPaneParams{On: turn(true), Pane: &right, Cols: 5, Rows: 5})
	if r.fail != "" || !r.res.On || r.res.Pane != right {
		t.Fatalf("reply = %+v", r)
	}
	if l := lastLayout(t, c); l == nil || l.Fill == nil || l.Fill.Cols != 0 || l.Fill.Rows != 0 {
		t.Fatalf("layout = %+v, want a fill that says its cells are not known", l)
	}
	if got := sizeOf(o, right); got != was {
		t.Errorf("resized from %s to %s before the window said what it holds", was, got)
	}
	o.handleUp(c, &browserproto.Resize{Cols: 240, Rows: 64})
	if got := sizeOf(o, right); got != "240x64" {
		t.Errorf("after the window's report: %s, want 240x64", got)
	}
	if c.view.area.Width != 200 {
		t.Errorf("the workspace's own area became %v", c.view.area)
	}

	// Asking again changes nothing, and giving back works twice, which is what a
	// program that cleans up on every way out needs.
	fillFromPane(t, o, browserproto.FillPaneParams{On: turn(true), Pane: &right})
	if got := sizeOf(o, right); got != "240x64" {
		t.Errorf("asking twice resized it to %s", got)
	}
	for range 2 {
		if r := fillFromPane(t, o, browserproto.FillPaneParams{On: turn(false), Pane: &right}); r.fail != "" || r.res.On {
			t.Fatalf("giving the window back: %+v", r)
		}
	}
	if got := sizeOf(o, right); c.view.fill != nil || got != was {
		t.Errorf("after giving back: fill=%v, %s; want none and %s", c.view.fill, got, was)
	}
}

// A program nobody is typing into cannot take a window over, and takes nobody
// else's back.
func TestPaneFillRefusals(t *testing.T) {
	o, ws, left, right := fillOrch(t)
	if r := fillFromPane(t, o, browserproto.FillPaneParams{}); r.fail == "" {
		t.Error("filled a window with none open")
	}
	c := openWindow(o, ws, 200, 60)
	drain(c)
	if r := fillFromPane(t, o, browserproto.FillPaneParams{On: turn(true), Pane: &left}); r.fail == "" || c.view.fill != nil {
		t.Errorf("a pane without the focus got the window: %+v", r)
	}
	if id, _ := o.session.FocusedPaneIn(ws); uint32(id) != right {
		t.Error("and moved the focus trying")
	}
	fillCmd(t, o, c, true)
	fillFromPane(t, o, browserproto.FillPaneParams{On: turn(false), Pane: &left})
	if c.view.fill == nil {
		t.Error("one pane ended another's fill")
	}

	phone := openPhone(o, nil)
	fillCmd(t, o, phone, true)
	if phone.view.fill != nil {
		t.Error("a viewer was filled")
	}
	gone := uint32(9999)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFill, browserproto.FillPaneParams{Pane: &gone}))
	if c.view.fill == nil || c.view.fill.pane != right {
		t.Error("an unknown pane disturbed the one that was there")
	}
}

// Two windows on one workspace: the other keeps its chrome. A terminal has one
// size, the front window's, and the one behind is told when to scale it.
func TestPaneFillIsOneWindows(t *testing.T) {
	o, ws, _, right := fillOrch(t)
	other := openWindow(o, ws, 200, 60)
	front := openWindow(o, ws, 200, 60)
	split := sizeOf(o, right)
	fillCmd(t, o, front, true)

	l := lastLayout(t, other)
	if l.Fill != nil || len(l.Panes) != 2 || other.view.fill != nil {
		t.Fatalf("the other window changed: %+v", l)
	}
	for _, p := range l.Panes {
		if p.Fit != (p.Pane == right) {
			t.Errorf("pane %d: fit=%v, want it on the filling pane alone", p.Pane, p.Fit)
		}
	}
	if p := lastLayout(t, front).Panes[0]; p.Fit {
		t.Error("the window that sized the pane was told to scale it")
	}

	o.handleUp(other, &browserproto.Focus{Focused: true})
	if got := sizeOf(o, right); got != split {
		t.Errorf("with the other window in front: %s, want %s", got, split)
	}
	for _, p := range lastLayout(t, other).Panes {
		if p.Fit {
			t.Errorf("pane %d still to be scaled", p.Pane)
		}
	}
	o.handleUp(front, &browserproto.Focus{Focused: true})
	if got := sizeOf(o, right); got != "240x64" {
		t.Errorf("filled window back in front: %s, want 240x64", got)
	}
}

// Zoom is the tab's and fill the window's: neither undoes the other.
func TestPaneFillOverAZoomedTab(t *testing.T) {
	o, ws, _, right := fillOrch(t)
	c := openWindow(o, ws, 200, 60)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneZoom, browserproto.OptPaneParams{}))
	fillCmd(t, o, c, true)
	if got := sizeOf(o, right); got != "240x64" {
		t.Errorf("filled over a zoom: %s", got)
	}
	fillCmd(t, o, c, false)
	if got, l := sizeOf(o, right), lastLayout(t, c); got != "200x59" || !l.Tabs[0].Zoomed {
		t.Errorf("back out: %s, zoomed=%v; want the zoomed tab as it was", got, l.Tabs[0].Zoomed)
	}
}

// The agent grid is the other thing a window can be given over to. Each takes the
// other down, and a tile opens in its workspace on the way, as zoom does.
func TestPaneFillAndTheAgentGrid(t *testing.T) {
	o, home, workspaces, agents := gridOrch(t, 2)
	c := openWindow(o, home, 200, 60)
	gridCmd(t, o, c, true)
	o.handleCmd(c, cmd(t, "", browserproto.CmdPaneFill, browserproto.FillPaneParams{Pane: &agents[1], Cols: 240, Rows: 64}))
	l := lastLayout(t, c)
	if l.AgentGrid != nil || l.Fill == nil || l.Panes[0].Pane != agents[1] || activeWSOf(l) != workspaces[1] {
		t.Fatalf("filling with a tile: grid=%v fill=%v panes=%v on %s", l.AgentGrid, l.Fill, layoutPanes(l), activeWSOf(l))
	}

	gridCmd(t, o, c, true)
	if l := lastLayout(t, c); l.Fill != nil || l.AgentGrid == nil || len(l.Panes) != 2 {
		t.Fatalf("the grid over a fill: fill=%v grid=%v", l.Fill, l.AgentGrid)
	}
	gridCmd(t, o, c, false)
	if l := lastLayout(t, c); l.Fill != nil || l.AgentGrid != nil {
		t.Fatalf("closing the grid brought the fill back: %+v", l.Fill)
	}
}

// A dropped socket does not end it, as long as the pane is still the one being
// typed into.
func TestPaneFillSurvivesAReconnect(t *testing.T) {
	o, ws, left, right := fillOrch(t)
	reconnect := func(pane uint32) *client {
		c := &client{o: o, out: make(chan []byte, 256), trans: map[uint32]*browserproto.FrameTranslator{},
			view: view{ws: ws, visible: map[uint32]bool{}}}
		o.registerConn(c, &browserproto.Init{Cols: 200, Rows: 60, Workspace: ws,
			Fill: &browserproto.FillArea{Pane: pane, Cols: 240, Rows: 64}})
		return c
	}
	c := reconnect(right)
	if l := lastLayout(t, c); l == nil || l.Fill == nil || l.Panes[0].Pane != right || sizeOf(o, right) != "240x64" {
		t.Fatalf("the fill did not come back: %+v", l)
	}
	o.dropConn(c)

	c = reconnect(left) // the focus moved while the page was away
	if l := lastLayout(t, c); l == nil || l.Fill != nil || len(l.Panes) != 2 {
		t.Fatalf("a pane without the focus got the window back: %+v", l)
	}
	if id, _ := o.session.FocusedPaneIn(ws); id != layout.PaneID(right) {
		t.Error("and took the focus")
	}
}
