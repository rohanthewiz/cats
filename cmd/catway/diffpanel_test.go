//go:build ghostty

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/terminal"
)

// claude's diff panel on the agent grid (diffpanel.go). Everything catway sends
// here it sends unasked into somebody's session, so most of these are about when
// it must send nothing.

// claudeScreen draws the parts of a claude screen that diffpanel.go reads, laid
// out as claude 2.1 does: the panel's header at the top right, and the prompt box
// between its rules above the footer. prompt nil is a screen with no prompt box.
func claudeScreen(cols, rows int, panel bool, prompt []orchestration.Cell) *orchestration.Frame {
	f := &orchestration.Frame{Cols: uint16(cols), Rows: uint16(rows), Full: true,
		Cursor: &orchestration.Cursor{Visible: true, Shape: 2}, Cells: make([]orchestration.Cell, cols*rows)}
	for i := range f.Cells {
		f.Cells[i] = frameCell(" ")
	}
	put := func(r, c int, s string) {
		for _, ch := range s {
			f.Cells[r*cols+c] = frameCell(string(ch))
			c++
		}
	}
	if panel {
		put(0, cols-2, "✕")
		put(1, cols-len(diffPanelHint)-1, diffPanelHint)
	}
	put(rows-8, 0, "❯ an earlier prompt") // in the transcript, no rules round it
	if prompt != nil {
		put(rows-4, 0, strings.Repeat("─", cols))
		put(rows-3, 0, "❯\u00a0")
		copy(f.Cells[(rows-3)*cols+2:], prompt)
		put(rows-2, 0, strings.Repeat("─", cols))
	} else {
		put(rows-4, 0, strings.Repeat("─", cols))
		put(rows-3, 0, " Do you want to proceed?")
		put(rows-2, 0, " ❯ 1. Yes")
	}
	put(rows-1, 2, "? for shortcuts")
	return f
}

func typed(s string) []orchestration.Cell {
	cells := []orchestration.Cell{}
	for _, ch := range s {
		cells = append(cells, frameCell(string(ch)))
	}
	return cells
}

// suggested is the words claude puts in an empty box: faint, the first of them
// under the cursor it draws.
func suggested(s string) []orchestration.Cell {
	cells := typed(s)
	for i := range cells {
		cells[i].Modifier = 0b10 // faint
	}
	cells[0].Modifier = 0b100_0000 // reversed
	return cells
}

func screenView(t *testing.T, f *orchestration.Frame) *browserproto.FrameView {
	t.Helper()
	var g browserproto.Grid
	if _, ok := g.Apply(f); !ok {
		t.Fatal("test setup: the frame does not apply")
	}
	v, _ := g.FullView()
	return &v
}

func TestEmptyPrompt(t *testing.T) {
	reversed := typed("x")
	reversed[0].Modifier = 0b100_0000
	multi := claudeScreen(120, 30, false, typed("first line"))
	copy(multi.Cells[28*120:], typed("  second line         ")) // where the lower rule was
	for _, tc := range []struct {
		name string
		f    *orchestration.Frame
		want bool
	}{
		{"empty", claudeScreen(120, 30, false, typed("")), true},
		{"empty, panel open", claudeScreen(120, 30, true, typed("")), true},
		{"a suggestion", claudeScreen(120, 30, false, suggested("run the tests")), true},
		{"a draft", claudeScreen(120, 30, false, typed("fix the")), false},
		{"a one-letter draft under the cursor", claudeScreen(120, 30, false, reversed), false},
		{"a draft of two lines", multi, false},
		{"a question instead of the box", claudeScreen(120, 30, false, nil), false},
		{"nothing", &orchestration.Frame{Cols: 3, Rows: 1, Full: true, Cells: typed("   ")}, false},
	} {
		if got := emptyPrompt(screenView(t, tc.f)); got != tc.want {
			t.Errorf("%s: emptyPrompt = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFindDiffPanel(t *testing.T) {
	if x, y, ok := findDiffPanel(screenView(t, claudeScreen(190, 42, true, typed("")))); !ok || x != 188 || y != 0 {
		t.Fatalf("found at %d,%d ok=%v, want 188,0", x, y, ok)
	}
	// Another pane's ✕, with no /diff beside it.
	other := claudeScreen(190, 42, true, typed(""))
	copy(other.Cells[190:2*190], typed(strings.Repeat(" ", 190)))
	if _, _, ok := findDiffPanel(screenView(t, other)); ok {
		t.Error("took another pane for the diff panel")
	}
	// The terminal grew and claude has not redrawn: the ✕ is where it was.
	old, stale := claudeScreen(150, 42, true, typed("")), claudeScreen(190, 42, false, typed(""))
	for r := range 42 {
		copy(stale.Cells[r*190:], old.Cells[r*150:(r+1)*150])
	}
	if _, _, ok := findDiffPanel(screenView(t, stale)); ok {
		t.Error("found the panel where it was before the resize")
	}
	if _, _, ok := findDiffPanel(screenView(t, &orchestration.Frame{Cols: 5, Rows: 1, Full: true, Cells: typed("    ✕")})); ok {
		t.Error("found a panel in five columns")
	}
}

// diffRig is two claudes in workspaces of their own, one window, and the daemon's
// end of the pipe. pane is the first of them, listening to the mouse and to
// bracketed paste as claude does.
type diffRig struct {
	*testing.T
	o    *orch
	c    *client
	pd   *pipeDaemon
	pane uint32
}

func newDiffRig(t *testing.T) *diffRig {
	t.Helper()
	o, home, _, agents := gridOrch(t, 2)
	r := &diffRig{T: t, o: o, c: openWindow(o, home, 200, 60), pane: agents[0]}
	r.pd = newPipeDaemon(t, o)
	go o.run()
	r.do(func() {
		o.panes[r.pane].enc.SetModes(terminal.InputModes{MouseMode: terminal.MouseButtonMotion,
			MouseEncoding: terminal.MouseEncodingSGR, BracketedPaste: true})
	})
	return r
}

func (r *diffRig) do(fn func()) { r.Helper(); syncPost(r.o, fn) }

// grid turns the grid on, or off and then goes to the agent's pane, which is
// behind a shell's tab in a workspace the window was not on.
func (r *diffRig) grid(on bool) {
	r.Helper()
	r.do(func() { gridCmd(r.T, r.o, r.c, on) })
	if !on {
		r.do(func() {
			r.o.handleCmd(r.c, cmd(r.T, "", browserproto.CmdAgentFocus, browserproto.PaneParams{Pane: r.pane}))
		})
	}
}

// screen has the pane send a frame at the size it has.
func (r *diffRig) screen(panel bool, prompt []orchestration.Cell) {
	r.Helper()
	var cols, rows int
	r.do(func() { rt := r.o.panes[r.pane]; cols, rows = int(rt.cols), int(rt.rows) })
	dispatchFrame(r.T, r.o, r.pane, claudeScreen(cols, rows, panel, prompt))
}

// input is everything sent into the pane within d. It reads for the whole of d,
// so the quiet cases wait past the settle time rather than trusting a short look.
func (r *diffRig) input(d time.Duration) string {
	r.Helper()
	var got bytes.Buffer
	for deadline := time.After(d); ; {
		select {
		case m := <-r.pd.msgs:
			var in orchestration.Input
			if m.mt == orchestration.MsgInput && json.Unmarshal(m.payload, &in) == nil && in.PaneID == r.pane {
				got.Write(in.Data)
			}
		case <-deadline:
			return got.String()
		}
	}
}

const (
	diffTyped = "\x1b[200~/diff\x1b[201~\r"
	diffQuiet = diffPanelSettle + 200*time.Millisecond
)

// closed puts the grid up over an open panel and has claude close it.
func (r *diffRig) closed() {
	r.Helper()
	r.grid(true)
	r.screen(true, typed("half a prom"))
	var cols uint16
	r.do(func() { cols = r.o.panes[r.pane].cols })
	if got, want := r.input(100*time.Millisecond), sgrClick(int(cols)-1); got != want {
		r.Fatalf("on the way into the grid the pane got %q, want the ✕ clicked: %q", got, want)
	}
	r.screen(false, typed("half a prom"))
}

func sgrClick(col int) string {
	at := ";" + itoa(int64(col)) + ";1"
	return "\x1b[<0" + at + "M\x1b[<0" + at + "m"
}

// Into the grid and out: closed with the mouse whatever is in the prompt, opened
// once from the keyboard.
func TestDiffPanelClosesForTheGridAndComesBack(t *testing.T) {
	t.Parallel()
	r := newDiffRig(t)
	r.closed()
	r.grid(false)
	r.screen(false, typed(""))
	if got := r.input(diffQuiet); got != diffTyped {
		t.Fatalf("back at the session it got %q, want /diff", got)
	}
	r.screen(false, typed("")) // claude is slow to open it: no second /diff, which would close it
	if got := r.input(diffQuiet); got != "" {
		t.Fatalf("/diff was typed again: %q", got)
	}
}

// A session with no panel open is not given one.
func TestDiffPanelNotOpenIsLeftAlone(t *testing.T) {
	t.Parallel()
	r := newDiffRig(t)
	r.grid(true)
	r.screen(false, typed(""))
	r.grid(false)
	r.screen(false, typed(""))
	if got := r.input(diffQuiet); got != "" {
		t.Fatalf("a session without a panel got %q", got)
	}
}

// What must not have /diff typed into it, and that the panel comes once it can.
func TestDiffPanelWaitsForAnEmptyPrompt(t *testing.T) {
	t.Parallel()
	r := newDiffRig(t)
	r.closed()
	r.grid(false)
	r.screen(false, typed("half a prom"))
	if got := r.input(diffQuiet); got != "" {
		t.Fatalf("typed into a draft: %q", got)
	}
	r.screen(false, nil)
	if got := r.input(diffQuiet); got != "" {
		t.Fatalf("typed into a question: %q", got)
	}
	r.do(func() { setAgent(r.o, r.pane, "claude", "blocked") })
	r.screen(false, typed(""))
	if got := r.input(diffQuiet); got != "" {
		t.Fatalf("typed at a blocked agent: %q", got)
	}
	r.do(func() { setAgent(r.o, r.pane, "claude", "idle") })
	r.screen(false, typed(""))
	if got := r.input(diffQuiet); got != diffTyped {
		t.Fatalf("with the prompt empty it got %q, want /diff", got)
	}
}

// The user is typing: the box catway sees is still empty, the one claude has is not.
func TestDiffPanelWaitsForTheKeyboard(t *testing.T) {
	t.Parallel()
	r := newDiffRig(t)
	r.closed()
	r.grid(false)
	key := func() {
		r.do(func() {
			r.o.handleUp(r.c, &browserproto.Key{Pane: r.pane, Code: "KeyH", Key: "h", Kind: browserproto.KeyDown})
			r.o.recheckDiffPanel(r.o.panes[r.pane], 0) // a look at the screen from before the key
		})
	}
	// claude is busy and draws nothing. No length of silence makes that screen true.
	r.screen(false, typed(""))
	key()
	if got := r.input(diffPanelIdle + 200*time.Millisecond); got != "h" {
		t.Fatalf("with nothing drawn since the key the pane got %q, want the key alone", got)
	}
	// It draws, but something else: a spinner, with the key still to come.
	key()
	r.screen(false, typed(""))
	if got := r.input(diffPanelSettle); got != "h" {
		t.Fatalf("just after a key the pane got %q, want the key alone", got)
	}
	r.screen(false, typed("hh"))
	if got := r.input(diffPanelIdle + 200*time.Millisecond); got != "" {
		t.Fatalf("typed into what the user is writing: %q", got)
	}
	r.screen(false, typed("")) // sent
	if got := r.input(diffQuiet); got != diffTyped {
		t.Fatalf("with the prompt sent the pane got %q, want /diff", got)
	}
}

// Nothing is owed any more once the user opens the panel, on the grid or off it,
// or the session has gone.
func TestDiffPanelNoLongerOwed(t *testing.T) {
	t.Parallel()
	for name, settle := range map[string]func(r *diffRig){
		"opened in the tile": func(r *diffRig) {
			r.do(func() { r.o.panes[r.pane].diff.moved = time.Now().Add(-time.Minute) })
			r.screen(true, typed(""))
			if got := r.input(100 * time.Millisecond); got != "" {
				r.Fatalf("closed the panel the user opened: %q", got)
			}
			// Another agent quitting resizes the tile. The panel is still theirs.
			r.do(func() {
				rt := r.o.panes[r.pane]
				rt.diff.tile, rt.diff.moved = [2]uint16{1, 1}, time.Time{}
				r.o.syncDaemon()
			})
			r.screen(true, typed(""))
			if got := r.input(100 * time.Millisecond); got != "" {
				r.Fatalf("closed it after a resize: %q", got)
			}
			r.screen(false, typed("")) // and then closed it
			r.grid(false)
		},
		"opened in the workspace": func(r *diffRig) { r.grid(false); r.screen(true, typed("")) },
		"claude quit": func(r *diffRig) {
			r.do(func() { setAgent(r.o, r.pane, "", "") })
			r.grid(false)
			r.do(func() { setAgent(r.o, r.pane, "claude", "idle") })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDiffRig(t)
			r.closed()
			settle(r)
			r.screen(false, typed(""))
			if got := r.input(diffQuiet); got != "" {
				t.Fatalf("/diff typed for a panel nobody is owed: %q", got)
			}
		})
	}
}

// A click that missed is tried again, and a locked workspace gets no input at all.
func TestDiffPanelRetriesAndRespectsALock(t *testing.T) {
	t.Parallel()
	r := newDiffRig(t)
	r.do(func() { r.o.session.Workspaces()[1].Locked = true })
	r.grid(true)
	r.screen(true, typed(""))
	if got := r.input(100 * time.Millisecond); got != "" {
		t.Fatalf("clicked in a locked workspace: %q", got)
	}
	r.do(func() { r.o.session.Workspaces()[1].Locked = false })
	r.screen(true, typed(""))
	if got := r.input(diffPanelRetry + 300*time.Millisecond); strings.Count(got, "M") != 2 {
		t.Fatalf("with the panel still up it got %q, want two clicks", got)
	}
}
