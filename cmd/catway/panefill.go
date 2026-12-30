//go:build ghostty

package main

import (
	"fmt"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/layout"
)

// A pane that fills its window (pane.fill): no sidebar, no tab bar, no header,
// only the terminal. It is one step past zoom, and it is a different kind of
// thing:
//
//	            zoom                          fill
//	gives       the tab's area                the window
//	hides       the tab's other panes         those, and everything round them
//	belongs to  the tab (saved, mirrored)     one window (view.fill, never saved)
//
// Like the agent grid it is a mode of a view, and it changes the same answers
// (see the table in agentgrid.go): which pane is streamed, at what rect, at what
// size. It does not change where keys go, because of the one rule it lives by:
//
//	a filling pane is the pane its window types into.
//
// The moment that stops being so the fill is over. That is what makes every way
// of going somewhere else work with no list of them anywhere: a workspace, a tab,
// another pane, a split (whose new pane takes the focus), back, closing the pane.
// Each moves the focus as it always has, and dropStaleFills, which runs wherever
// a moved focus is acted on, finds that the rule no longer holds. Without the
// rule a window could show one pane and type into another, with no chrome on
// screen to say so.
//
// # Who may ask
//
// A window, for any pane: that is the user. And a program, for the pane it is in
// or any other, but only when some window is typing into that pane already. An
// editor entering its focus mode always meets that, having just been given the
// key that asked for it; a program in the background never does.
//
// The way back is the window's and not the pane's. The page takes its key
// (⌘⇧⏎ / Ctrl+Alt+⏎) before anything is sent here, so no program can be typed
// into in its place (fillKey, 43-fill.js).

// paneFill is the state of one window while a pane fills it.
type paneFill struct {
	pane uint32
	// area is the window's cell grid without its chrome, zero until the window
	// has reported one. The view's own area is left alone meanwhile, so the
	// workspace's other panes keep their sizes and the window goes back to the
	// layout it had.
	area layout.Rect
}

// fillHolds reports whether the pane filling a window still has the right to:
// it is the one the window types into, and there is a program in it. An exited
// pane gives the window back because its header is where the exit is reported,
// along with the countdown to its closing.
func (o *orch) fillHolds(c *client) bool {
	f := c.view.fill
	id, ok := o.session.FocusedPaneIn(o.viewWS(c))
	rt := o.panes[f.pane]
	return ok && uint32(id) == f.pane && rt != nil && rt.exited == nil
}

// dropStaleFills ends every fill that no longer holds, and reports whether there
// was one. The caller applies the model: the pane goes back to its split's size.
func (o *orch) dropStaleFills() (dropped bool) {
	for c := range o.conns {
		if c.view.fill != nil && !o.fillHolds(c) {
			c.view.fill = nil
			dropped = true
		}
	}
	return dropped
}

// fillLayout replaces a layout message's panes with the one that fills the
// window. The workspaces and tabs stay as built, and viewportLayoutFor leaves the
// header's row to the terminal.
func (o *orch) fillLayout(c *client, msg *browserproto.Layout) {
	f := c.view.fill
	area := f.area
	if area.Width == 0 || area.Height == 0 {
		area = o.viewArea(c)
	}
	id := layout.PaneID(f.pane)
	pub, _ := o.session.PublicPaneID(id)
	p := browserproto.PaneRectFrom(layout.PaneInfo{ID: id, Rect: area, InnerRect: area, IsFocused: true}, pub)
	p.FlagInfo = app.NewFlagInfo(o.session.PaneFlag(id))
	msg.Panes = []browserproto.PaneRectInfo{p}
	msg.Borders = []browserproto.BorderInfo{} // nothing here can be dragged
	msg.Fill = &browserproto.FillInfo{Cols: f.area.Width, Rows: f.area.Height}
}

// --- the command ------------------------------------------------------------------

// SetPaneFill implements pane.fill for a caller with no window: a program in a
// pane, catctl, a hook, a runbook step.
func (o *orch) SetPaneFill(r app.Responder, p app.FillPaneParams) {
	p.Cols, p.Rows = 0, 0 // nobody but the window knows these
	if p.Pane == nil {
		c := o.primaryView()
		if c == nil {
			r.Fail("no window is open to fill")
			return
		}
		o.setPaneFill(c, r, p)
		return
	}

	pid := *p.Pane
	var filled []*client
	for c := range o.conns {
		if c.view.fill != nil && c.view.fill.pane == pid {
			filled = append(filled, c)
		}
	}
	on := len(filled) == 0
	if p.On != nil {
		on = *p.On
	}
	if !on {
		for _, c := range filled {
			c.view.fill = nil
		}
		if len(filled) > 0 {
			o.applyModel()
		}
		r.OK(app.FillPaneResult{})
		return
	}
	// Two windows on one workspace both type into the pane; the one used last is
	// the one its user is at.
	for _, c := range o.focusOrder {
		if _, live := o.conns[c]; !live || c.viewer {
			continue
		}
		if id, ok := o.focusedFor(c); ok && uint32(id) == pid {
			p.On = &on
			o.setPaneFill(c, r, p)
			return
		}
	}
	r.Fail(fmt.Sprintf("pane %d is not the focused pane of any window", pid))
}

func (b viewBackend) SetPaneFill(r app.Responder, p app.FillPaneParams) {
	b.orch.setPaneFill(b.c, r, p)
}

// setPaneFill is pane.fill for one window.
func (o *orch) setPaneFill(c *client, r app.Responder, p app.FillPaneParams) {
	if c.viewer {
		// It has no chrome of the server's making to hide, and sizes nothing.
		r.Fail("a viewer has no window to fill")
		return
	}
	pid := uint32(0)
	switch {
	case p.Pane != nil:
		pid = *p.Pane
	case c.view.fill != nil:
		pid = c.view.fill.pane
	default:
		id, ok := o.focusedFor(c)
		if !ok {
			r.Fail("no focused pane")
			return
		}
		pid = uint32(id)
	}
	area := layout.Rect{Width: p.Cols, Height: p.Rows}
	sized := area.Width > 0 && area.Height > 0
	filling := c.view.fill != nil && c.view.fill.pane == pid
	on := !filling
	if p.On != nil {
		on = *p.On
	}

	switch {
	case !on && filling:
		c.view.fill = nil
		if sized {
			c.view.area = area
			o.noteViewArea(c)
			o.connsDirty = true // the census carries the grid
		}
		o.applyModel()
	case !on:
		// Off is off already.
	case filling:
		if sized && area != c.view.fill.area {
			c.view.fill.area = area
			o.applyModel()
		}
	default:
		if err := o.fillWindow(c, pid, area); err != nil {
			r.Fail(err.Error())
			return
		}
		o.applyModel()
	}
	r.OK(fillResult(c))
}

// fillWindow gives one window to a pane, bringing the pane up in it first when it
// is not the one being typed into. The caller applies the model.
func (o *orch) fillWindow(c *client, pid uint32, area layout.Rect) error {
	rt := o.panes[pid]
	if rt == nil {
		// Unknown, or in a sleeping workspace, whose panes have no terminal.
		return fmt.Errorf("unknown pane %d", pid)
	}
	if rt.exited != nil {
		return fmt.Errorf("pane %d has exited", pid)
	}
	if c.view.grid != nil {
		if err := o.focusableTile(c, pid); err != nil {
			return err
		}
	}
	// Asked of the session and not of focusedFor, whose answer for a window on
	// its agent grid is a tile: that tile's own tab may be showing another pane.
	id, ok := o.session.FocusedPaneIn(o.viewWS(c))
	if c.view.grid != nil || !ok || uint32(id) != pid {
		wsID, err := o.session.RevealPaneView(layout.PaneID(pid))
		if err != nil {
			return err
		}
		o.setViewWorkspace(c, wsID) // takes an agent grid down, as zoom on a tile does
	}
	c.view.gridWant = nil // the window is spoken for
	c.view.fill = &paneFill{pane: pid, area: area}
	return nil
}

func fillResult(c *client) app.FillPaneResult {
	if c.view.fill == nil {
		return app.FillPaneResult{}
	}
	return app.FillPaneResult{On: true, Pane: c.view.fill.pane}
}
