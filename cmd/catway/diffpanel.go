//go:build ghostty

package main

import (
	"strings"
	"time"

	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/orchestration"
)

// Claude Code's diff panel (/diff) on the agent grid.
//
// In a workspace the panel is the right half of a wide terminal. In a tile it is
// half of a small one, and what the grid is for, seeing what each agent is doing,
// gets the other half. So a session whose panel is open has it closed on the way
// into the grid, and opened again when the user is back at that session.
//
//	workspace            agent grid                     workspace
//	┌────────┬───────┐   ┌────────┐┌────────┐           ┌────────┬───────┐
//	│ claude │ diff  │──▶│ claude ││ claude │──────────▶│ claude │ diff  │
//	└────────┴───────┘   └────────┘└────────┘           └────────┴───────┘
//	                click its ✕, note it as owed     type /diff, no longer owed
//
// claude has no interface for this, so catway does what the user would: it reads
// the pane's screen (paneRuntime.grid) and uses the mouse and the keyboard. The
// two directions are deliberately not the same act.
//
// Closing is a click on the panel's ✕. It goes to one cell, so it is right
// whatever else is going on: a half-typed prompt is kept, a permission question
// stays unanswered, a running turn is not disturbed, and nothing is added to the
// transcript. Typing /diff would have got all four wrong.
//
// Opening has no such button and has to be typed, and text typed into the wrong
// thing does damage: it joins the user's draft and submits it, or its Enter says
// yes to a permission question. So it is typed only at a prompt box that is on
// screen and empty (emptyPrompt), and not while the user is typing. Until then it
// stays owed, and every frame the pane sends is another look. A draft therefore
// delays the panel until the draft is sent or cleared.
//
// # Tiles claude handles itself
//
// Below diffPanelMinCols claude hides an open panel and brings it back when the
// terminal is wide enough, with no help. There is nothing on such a tile to
// click, so nothing is owed for it either.
//
// # Whose tile
//
// A pane counts as being on the grid when a grid is what sizes it (tileSized). An
// agent can be a tile in one window and on show in its workspace in another; its
// terminal has the shape of the window used last, and the panel goes with the
// shape. A phone's grid sizes nothing, and so never touches a panel.
//
// None of it is saved. A catway restarted under a grid has forgotten what it
// owes, and those sessions want a /diff from the user.

const (
	diffPanelAgent = "claude"
	// diffPanelHint is what the panel's header says at its right-hand end, one
	// row below the ✕. Other panes claude can draw there have a ✕ too, and this
	// is what tells the diff panel from them.
	diffPanelHint  = "/diff to close"
	diffPanelClose = "✕"
	// diffPanelMinCols is the narrowest terminal claude will open the panel in.
	// Asked in a narrower one, it says so in the transcript instead.
	diffPanelMinCols = 110
	// diffPanelArmed is how long after a pane takes a tile, or its tile changes
	// size, a panel showing in it is taken to have come along. One that appears
	// later was opened there, and is left alone.
	diffPanelArmed = 5 * time.Second
	// diffPanelRetry is how long a click is given before the panel still being
	// there means it missed: claude was between two sizes, and had drawn the ✕
	// somewhere else by the time the click arrived.
	diffPanelRetry = 500 * time.Millisecond
	// diffPanelSettle is how long a pane must have been off the grid before /diff
	// is typed: claude needs a moment to take in its new width.
	diffPanelSettle = 400 * time.Millisecond
	// diffPanelIdle is how long its user must not have typed. Much longer, because
	// catway's copy of the prompt box is behind the keyboard by however long claude
	// takes to draw: a box that looks empty may have a character on its way to it,
	// and /diff behind that character is a prompt that says "h/diff".
	diffPanelIdle = 1500 * time.Millisecond
)

// diffPanel is what catway knows about one pane's panel.
type diffPanel struct {
	// tile is the size the agent grid gives the pane, zero while it is not on
	// one. moved is when that last changed, in either direction.
	tile  [2]uint16
	moved time.Time
	// clicked is when the ✕ was last clicked on this tile.
	clicked time.Time
	// owed: catway closed the panel, so the user is to get it back.
	owed bool
	// kept: the user opened the panel in the tile itself. It stays for as long as
	// the pane is on the grid, however often the tiles are rearranged.
	kept bool
	// rechecking: a timer is running that will look again.
	rechecking bool
}

func (d *diffPanel) tiled() bool { return d.tile != [2]uint16{} }

// noteDiffTiles records which panes the agent grid sizes now. syncDaemon calls it
// once the sizes are settled, which is the one place every way on to the grid, off
// it and around it goes through.
func (o *orch) noteDiffTiles() {
	for pid, rt := range o.panes {
		d := &rt.diff
		var tile [2]uint16
		if o.tileSized[pid] {
			tile = [2]uint16{rt.cols, rt.rows}
		}
		if tile == d.tile {
			continue
		}
		d.tile, d.moved, d.clicked = tile, time.Now(), time.Time{}
		if !d.tiled() {
			d.kept = false
		}
		// The new size brings a frame, and the frame brings checkDiffPanel. This
		// is for the pane whose size happens to be the one it had.
		if d.tiled() || d.owed {
			o.recheckDiffPanel(rt, diffPanelSettle)
		}
	}
}

// recheckDiffPanel looks at the pane again after a while. One look at a time is
// enough: it finds out for itself whether it came too early.
func (o *orch) recheckDiffPanel(rt *paneRuntime, after time.Duration) {
	if rt.diff.rechecking {
		return
	}
	rt.diff.rechecking = true
	time.AfterFunc(after, func() {
		o.post(func() {
			rt.diff.rechecking = false
			if o.panes[rt.id] == rt { // else closed meanwhile
				o.checkDiffPanel(rt)
			}
		})
	})
}

// checkDiffPanel acts on what the pane's screen shows. It runs for every frame
// that is applied, so the panes this is not about leave on the first line.
func (o *orch) checkDiffPanel(rt *paneRuntime) {
	d := &rt.diff
	if !d.tiled() && !d.owed {
		return
	}
	agent, state := rt.effectiveAgent()
	if agent != diffPanelAgent || rt.exited != nil {
		return
	}
	// Locking a workspace keeps input out of it. This is input.
	if ws := o.session.PaneWorkspace(layout.PaneID(rt.id)); ws == nil || ws.Locked {
		return
	}
	// A screen from before the resize has everything in the wrong place, and a
	// scrolled one is not where the program thinks it is.
	view, ok := rt.grid.FullView()
	if !ok || view.Frame.Cols != rt.cols || view.Frame.Rows != rt.rows || rt.grid.ScrolledBack() {
		return
	}
	x, y, open := findDiffPanel(&view)
	if d.tiled() {
		if open {
			o.closeDiffPanel(rt, x, y)
		}
		return
	}
	if open {
		d.owed = false // the user got there first
		return
	}
	if state != "blocked" {
		o.reopenDiffPanel(rt, &view)
	}
}

// closeDiffPanel clicks a tile's ✕, if the panel came along with the pane.
func (o *orch) closeDiffPanel(rt *paneRuntime, x, y uint16) {
	d, now := &rt.diff, time.Now()
	if d.kept || now.Sub(d.moved) > diffPanelArmed {
		// Opened on the grid, or never closed by any click. Either way it is open
		// now, so there is nothing to give back.
		d.kept, d.owed = true, false
		return
	}
	if wait := diffPanelRetry - now.Sub(d.clicked); wait > 0 {
		o.recheckDiffPanel(rt, wait)
		return
	}
	var click []byte
	for _, kind := range []string{browserproto.MouseDown, browserproto.MouseUp} {
		b, err := rt.enc.Mouse(browserproto.Mouse{Pane: rt.id, X: x, Y: y, Btn: browserproto.BtnLeft, Kind: kind})
		if err != nil {
			dlog.Warnf("catway: diff panel: mouse encode: %v", err)
			return
		}
		click = append(click, b...)
	}
	if len(click) == 0 {
		return // the program is not listening to the mouse, so it drew no button
	}
	d.clicked, d.owed = now, true
	o.hostOf(rt).send(orchestration.NewInput(rt.id, click))
	o.recheckDiffPanel(rt, diffPanelRetry)
}

// reopenDiffPanel types /diff into a session that is owed its panel, once the
// user is back at it and there is an empty prompt to type at.
func (o *orch) reopenDiffPanel(rt *paneRuntime, view *browserproto.FrameView) {
	if rt.cols < diffPanelMinCols || !o.inWorkspaceWindow(rt.id) || !emptyPrompt(view) {
		return
	}
	// A screen older than the last key cannot say what that key did, however long
	// ago it was. The frame that can will bring us back here.
	if !rt.drawnAt.After(rt.typedAt) {
		return
	}
	if wait := max(diffPanelSettle-time.Since(rt.diff.moved), diffPanelIdle-time.Since(rt.typedAt)); wait > 0 {
		o.recheckDiffPanel(rt, wait)
		return
	}
	// Once, whatever comes of it. /diff is a toggle, so a second one sent because
	// the first was slow would close what it opened.
	rt.diff.owed = false
	if err := o.SendInput(rt.id, "/diff", true); err != nil {
		dlog.Warnf("catway: diff panel: %v", err)
	}
}

// inWorkspaceWindow reports whether some window shows the pane as part of its
// workspace, or filled with it: the user is back at the session. A window that is
// waiting for its grid to come back (gridWant) is not there to stay.
func (o *orch) inWorkspaceWindow(pid uint32) bool {
	for c := range o.conns {
		if !c.viewer && c.view.grid == nil && c.view.gridWant == nil && c.view.visible[pid] {
			return true
		}
	}
	return false
}

// --- reading the screen -----------------------------------------------------------

// findDiffPanel finds an open panel's ✕ on a claude screen. The header is at the
// terminal's top right, whatever the panel is showing:
//
//	…transcript… │                                                     ✕
//	…transcript… │1 file changed +1 -1                    /diff to close
//	…transcript… │uncommitted (vs HEAD)
//
// Both have to be at the right-hand edge. Mid-resize the emulator still holds the
// old screen, cut off or padded to the new width, and an ✕ that is not at the
// edge is one claude is about to move.
func findDiffPanel(v *browserproto.FrameView) (x, y uint16, ok bool) {
	const edge = 4 // cells; claude leaves one or two free
	cols, rows := int(v.Frame.Cols), min(int(v.Frame.Rows), 3)
	if cols < len(diffPanelHint)+edge {
		return 0, 0, false
	}
	hint := false
	for r := range rows {
		row := v.Cells[r*cols : (r+1)*cols]
		for c := cols - edge; c < cols && !ok; c++ {
			if row[c].Symbol == diffPanelClose {
				x, y, ok = uint16(c), uint16(r), true
			}
		}
		var b strings.Builder
		for _, cell := range row[cols-len(diffPanelHint)-edge:] {
			b.WriteString(cell.Symbol)
		}
		hint = hint || strings.Contains(b.String(), diffPanelHint)
	}
	return x, y, ok && hint
}

// emptyPrompt reports whether claude's prompt box is on screen with nothing in it:
//
//	───────────────────────────
//	❯
//	───────────────────────────
//
// A question claude asks replaces the box, and a menu's "❯ 1. Yes" has neither the
// rules nor the emptiness, so neither passes. A draft of several lines fails on
// the rule that should be right below.
//
// An empty box can have words in it, the example or the next prompt claude
// suggests. They are faint, which typed text never is. The cursor sits on the
// first of their characters, and a cursor the program draws itself is that
// character in reverse, not faint.
func emptyPrompt(v *browserproto.FrameView) bool {
	cols := int(v.Frame.Cols)
	rule := func(r int) bool { return v.Cells[r*cols].Symbol == "─" }
	// From the bottom: the transcript above shows earlier prompts the same way.
	for r := int(v.Frame.Rows) - 2; r > 0; r-- {
		row := v.Cells[r*cols : (r+1)*cols]
		if row[0].Symbol != "❯" || !rule(r-1) || !rule(r+1) {
			continue
		}
		faint, cursor := false, false
		for _, c := range row[1:] {
			switch {
			case strings.TrimSpace(c.Symbol) == "": // a blank, or claude's no-break space
			case c.Faint():
				faint = true
			case c.Reversed() && !faint && !cursor:
				cursor = true
			default:
				return false
			}
		}
		return faint || !cursor // one reversed character alone is a one-letter draft
	}
	return false
}
