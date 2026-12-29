//go:build ghostty

package orchestration

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/detect"
	"github.com/rohanthewiz/cats/internal/terminal"
)

// startTestHost spins up a Host serving one end of an in-memory pipe and returns
// the client end, with the Hello/Welcome handshake already done.
func startTestHost(t *testing.T) net.Conn {
	t.Helper()
	return startTestHostHello(t, NewHello())
}

// startTestHostHello is startTestHost with a caller-chosen hello — for the
// client features, which change what the daemon sends.
func startTestHostHello(t *testing.T, hello Hello) net.Conn {
	t.Helper()
	return startTestHostWith(t, hello, func(*Host) {})
}

// startTestHostWith is startTestHostHello with a chance to set the Host's
// fields before it serves.
func startTestHostWith(t *testing.T, hello Hello, setup func(*Host)) net.Conn {
	t.Helper()
	serverEnd, clientEnd := net.Pipe()

	h := NewHost()
	h.FlushInterval = 5 * time.Millisecond
	setup(h)

	ctx, cancel := context.WithCancel(context.Background())
	go h.Serve(ctx, serverEnd)

	t.Cleanup(func() {
		cancel()
		clientEnd.Close()
	})

	// Overall safety deadline so a stuck test fails instead of hanging.
	_ = clientEnd.SetDeadline(time.Now().Add(15 * time.Second))

	if err := WriteMessage(clientEnd, hello); err != nil {
		t.Fatalf("send hello: %v", err)
	}
	typ, _ := readEvent(t, clientEnd)
	if typ != MsgWelcome {
		t.Fatalf("first event = %q, want welcome", typ)
	}
	return clientEnd
}

func readEvent(t *testing.T, c net.Conn) (MessageType, []byte) {
	t.Helper()
	typ, payload, err := ReadMessage(c)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	return typ, payload
}

func frameText(f *Frame) string {
	var b strings.Builder
	for _, c := range f.Cells {
		b.WriteString(c.Symbol)
	}
	return b.String()
}

func TestHostRunsCommandAndReportsFrames(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(1, 40, 5)
	cp.Command = "/bin/sh"
	cp.Args = []string{"-c", "printf HELLO"}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	var transcript strings.Builder
	for {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.PaneID != 1 {
				t.Fatalf("frame for pane %d, want 1", pf.PaneID)
			}
			transcript.WriteString(frameText(pf.Frame))
		case MsgPaneExited:
			var pe PaneExited
			if err := json.Unmarshal(payload, &pe); err != nil {
				t.Fatalf("decode pane_exited: %v", err)
			}
			if pe.PaneID != 1 {
				t.Fatalf("exited for pane %d, want 1", pe.PaneID)
			}
			if pe.ExitCode != 0 {
				t.Errorf("exit code = %d, want 0", pe.ExitCode)
			}
			if !strings.Contains(transcript.String(), "HELLO") {
				t.Fatalf("never saw HELLO in frames; transcript=%q", transcript.String())
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
}

func TestHostReportsPaneCwd(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(3, 40, 5)
	cp.Command = "/bin/sh"
	// Emit an OSC 7 working-directory report on stdout, then linger briefly so the
	// flusher observes the pwd change before the child exits.
	cp.Args = []string{"-c", `printf '\033]7;file://localhost/tmp\033\\'; sleep 0.3`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneCwd:
			var pc PaneCwd
			if err := json.Unmarshal(payload, &pc); err != nil {
				t.Fatalf("decode pane_cwd: %v", err)
			}
			if pc.PaneID != 3 {
				t.Fatalf("pane_cwd for pane %d, want 3", pc.PaneID)
			}
			// The first pane_cwd is the spawn-dir seed (the host announces the
			// directory the PTY started in); keep reading until the OSC 7
			// report overrides it, proving the shell's own pwd still wins.
			if pc.Cwd == "/tmp" {
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_cwd")
}

// Most default shell setups never emit OSC 7, so a pane's directory would
// otherwise be frozen at the one it spawned in. The detect pump reads the
// shell's own cwd instead, and a plain `cd` moves it.
func TestHostReportsPaneCwdWithoutOSC7(t *testing.T) {
	c := startTestHost(t)

	// The probe reports the kernel's path, which on macOS resolves /var → /private/var.
	want, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}

	cp := NewCreatePane(5, 40, 5)
	cp.Command = "/bin/sh"
	// cd with no OSC 7 report at all, then print (the probe is gated on new
	// output) and linger while the pump ticks.
	cp.Args = []string{"-c", "cd " + want + "; printf 'moved\\n'; sleep 2"}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneCwd:
			var pc PaneCwd
			if err := json.Unmarshal(payload, &pc); err != nil {
				t.Fatalf("decode pane_cwd: %v", err)
			}
			if pc.PaneID != 5 {
				t.Fatalf("pane_cwd for pane %d, want 5", pc.PaneID)
			}
			// The first report is the spawn-dir seed; keep reading until the
			// probe notices the shell moved.
			if pc.Cwd == want {
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatalf("never saw pane_cwd for %s", want)
}

func TestHostReportsAgent(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(4, 40, 5)
	// bash, not /bin/sh: `exec -a` is a bashism, and /bin/sh is dash on Linux.
	cp.Command = "/bin/bash"
	// Advertise argv[0]="codex" over a real binary so process-based detection
	// identifies the agent without needing one installed.
	cp.Args = []string{"-c", "exec -a codex sleep 3"}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneAgent:
			var pa PaneAgent
			if err := json.Unmarshal(payload, &pa); err != nil {
				t.Fatalf("decode pane_agent: %v", err)
			}
			if pa.PaneID != 4 {
				t.Fatalf("pane_agent for pane %d, want 4", pa.PaneID)
			}
			if pa.Agent == "codex" {
				return // identity reported
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_agent with agent=codex")
}

// The pane's agent is traced to the conversation it is in, off its own pid and
// the registry the agent keeps of its live processes — no hook, and nothing
// installed. That is what tells two panes running one agent in one directory
// apart; see detect.AgentSessionID.
func TestHostReportsAgentSession(t *testing.T) {
	// The host reads the registry out of its own environment, and the pane
	// inherits it, so one setting covers both ends of the fixture.
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)

	c := startTestHost(t)

	cp := NewCreatePane(9, 40, 5)
	cp.Command = "/bin/bash"
	// A foreground process advertising argv[0]="claude" that writes claude's own
	// registry entry for itself — keyed by its pid, which is the only handle the
	// terminal has on it — and then stays alive long enough to be probed.
	cp.Args = []string{"-c", `exec -a claude sh -c '` +
		`mkdir -p "$CLAUDE_CONFIG_DIR/sessions"; ` +
		`printf "{\"pid\":%d,\"sessionId\":\"sess-live\",\"startedAt\":1760000000000}" $$ > "$CLAUDE_CONFIG_DIR/sessions/$$.json"; ` +
		`sleep 20'`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneAgentSession:
			var ps PaneAgentSession
			if err := json.Unmarshal(payload, &ps); err != nil {
				t.Fatalf("decode pane_agent_session: %v", err)
			}
			if ps.PaneID != 9 {
				t.Fatalf("pane_agent_session for pane %d, want 9", ps.PaneID)
			}
			if ps.Agent == "claude" && ps.SessionID == "sess-live" {
				// The first conversation seen in a new process, with no
				// transcript behind it, is a fresh launch.
				if ps.Origin != detect.SessionOriginStartup {
					t.Fatalf("origin = %q, want %q", ps.Origin, detect.SessionOriginStartup)
				}
				// A launch entered its conversation as the process started,
				// which is the registry's startedAt (detect.AgentSessionBegan).
				if ps.BeganMs != 1760000000000 {
					t.Fatalf("began_ms = %d, want the registry's startedAt", ps.BeganMs)
				}
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_agent_session naming the running conversation")
}

func TestHostReportsAgentWorkingState(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(5, 40, 5)
	// bash, not /bin/sh: `exec -a` is a bashism, and /bin/sh is dash on Linux.
	cp.Command = "/bin/bash"
	// A foreground process named "pi" (agent) that prints the pi manifest's
	// working marker — exercises identity + manifest state classification. It must
	// outlive the Stage C startup grace window (3s), during which the screen is not
	// yet scanned, so it sleeps comfortably past it.
	cp.Args = []string{"-c", `exec -a pi sh -c 'printf "Working..."; sleep 8'`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneAgent:
			var pa PaneAgent
			if err := json.Unmarshal(payload, &pa); err != nil {
				t.Fatalf("decode pane_agent: %v", err)
			}
			if pa.Agent == "pi" && pa.State == "working" {
				if !pa.VisibleWorking {
					t.Errorf("expected visible_working for working state")
				}
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_agent with agent=pi state=working")
}

func TestHostReportsPaneClipboard(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(6, 40, 5)
	cp.Command = "/bin/sh"
	// Emit an OSC 52 clipboard write ("hello" = aGVsbG8=) on stdout, then linger
	// briefly so the read pump forwards it before the child exits.
	cp.Args = []string{"-c", `printf '\033]52;c;aGVsbG8=\033\\'; sleep 0.3`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneClipboard:
			var pc PaneClipboard
			if err := json.Unmarshal(payload, &pc); err != nil {
				t.Fatalf("decode pane_clipboard: %v", err)
			}
			if pc.PaneID != 6 {
				t.Fatalf("pane_clipboard for pane %d, want 6", pc.PaneID)
			}
			if string(pc.Data) != "hello" {
				t.Fatalf("pane_clipboard data = %q, want hello", pc.Data)
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_clipboard")
}

func TestHostReportsPaneTitle(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(7, 40, 5)
	cp.Command = "/bin/sh"
	// Emit an OSC 2 window-title report on stdout, then linger briefly so the read
	// pump forwards it before the child exits.
	cp.Args = []string{"-c", `printf '\033]2;vim - main.go\033\\'; sleep 0.3`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneTitle:
			var pt PaneTitle
			if err := json.Unmarshal(payload, &pt); err != nil {
				t.Fatalf("decode pane_title: %v", err)
			}
			if pt.PaneID != 7 {
				t.Fatalf("pane_title for pane %d, want 7", pt.PaneID)
			}
			if pt.Title != "vim - main.go" {
				t.Fatalf("pane_title = %q, want %q", pt.Title, "vim - main.go")
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_title")
}

func TestHostReportsHyperlinkFrame(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(8, 40, 5)
	cp.Command = "/bin/sh"
	// Emit an OSC 8 hyperlink ("link" wrapped in a link to example.com), then
	// linger so the flusher emits a frame carrying it before the child exits.
	cp.Args = []string{"-c", `printf '\033]8;;https://example.com\033\\link\033]8;;\033\\'; sleep 0.5`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.PaneID != 8 || pf.Frame == nil || len(pf.Frame.Hyperlinks) == 0 {
				continue // wait for the frame that carries the link table
			}
			if pf.Frame.Hyperlinks[0] != "https://example.com" {
				t.Fatalf("hyperlink table = %v, want [https://example.com]", pf.Frame.Hyperlinks)
			}
			// At least one cell must index into the table.
			for _, cell := range pf.Frame.Cells {
				if cell.Hyperlink != nil && *cell.Hyperlink == 0 {
					return // link plumbed end-to-end
				}
			}
			t.Fatal("hyperlink table present but no cell indexes it")
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received a pane_frame carrying a hyperlink")
}

func TestHostScrollbackReportsMetrics(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(9, 20, 3) // 3 rows ⇒ output quickly fills scrollback
	cp.Command = "/bin/sh"
	// Print 30 numbered lines (most scroll into history), then linger.
	cp.Args = []string{"-c", `for i in $(seq 1 30); do printf "line%d\r\n" "$i"; done; sleep 1`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	// Wait for a frame reporting scrollback history, then scroll up into it.
	deadline := time.Now().Add(10 * time.Second)
	scrolled := false
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.PaneID != 9 || pf.Frame == nil || pf.Frame.Scroll == nil {
				continue
			}
			s := pf.Frame.Scroll
			if s.ViewportRows != 3 {
				t.Fatalf("viewport_rows = %d, want 3", s.ViewportRows)
			}
			if s.MaxOffsetFromBottom == 0 {
				t.Fatalf("expected scrollback history, got max offset 0")
			}
			if !scrolled {
				// First metrics-bearing frame: we're at the bottom. Scroll up.
				if s.OffsetFromBottom != 0 {
					t.Fatalf("expected offset 0 at bottom, got %d", s.OffsetFromBottom)
				}
				scrolled = true
				if err := WriteMessage(c, NewScrollViewport(9, -5)); err != nil {
					t.Fatalf("scroll_viewport: %v", err)
				}
				continue
			}
			// After scrolling up, a frame should report a non-zero offset.
			if s.OffsetFromBottom > 0 {
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never observed a scrolled-up frame with non-zero offset")
}

func TestHostReportsPaneSelection(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(11, 40, 5)
	cp.Command = "/bin/sh"
	// Print a known line on row 0, then linger so the pane is still open when we
	// request the selection. No scrollback happens, so screen row 0 == the line.
	cp.Args = []string{"-c", `printf 'HELLO WORLD'; sleep 1`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	// Wait for a frame showing the line, then request "HELLO" (cols 0..4 inclusive).
	requested := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			if requested {
				continue
			}
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if !strings.Contains(frameText(pf.Frame), "HELLO WORLD") {
				continue
			}
			requested = true
			req := NewRequestSelection(11,
				SelectionPoint{Row: 0, Col: 0}, SelectionPoint{Row: 0, Col: 4}, false)
			if err := WriteMessage(c, req); err != nil {
				t.Fatalf("request_selection: %v", err)
			}
		case MsgPaneSelection:
			var ps PaneSelection
			if err := json.Unmarshal(payload, &ps); err != nil {
				t.Fatalf("decode pane_selection: %v", err)
			}
			if ps.PaneID != 11 {
				t.Fatalf("pane_selection for pane %d, want 11", ps.PaneID)
			}
			if ps.Text != "HELLO" {
				t.Fatalf("pane_selection text = %q, want %q", ps.Text, "HELLO")
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_selection")
}

func TestHostReportsPaneModes(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(12, 40, 5)
	cp.Command = "/bin/sh"
	// Enable bracketed paste (DEC ?2004) and SGR mouse any-motion tracking (?1003,
	// ?1006), then linger so the flusher observes the mode change.
	cp.Args = []string{"-c", `printf '\033[?2004h\033[?1003h\033[?1006h'; sleep 0.5`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneModes:
			var pm PaneModes
			if err := json.Unmarshal(payload, &pm); err != nil {
				t.Fatalf("decode pane_modes: %v", err)
			}
			if pm.PaneID != 12 {
				t.Fatalf("pane_modes for pane %d, want 12", pm.PaneID)
			}
			// Wait for the frame that carries our enabled modes (an initial all-off
			// report may arrive first).
			if !pm.BracketedPaste {
				continue
			}
			if pm.MouseMode != uint8(terminal.MouseAnyMotion) {
				t.Fatalf("mouse_mode = %d, want %d (any-motion)", pm.MouseMode, terminal.MouseAnyMotion)
			}
			if pm.MouseEncoding != uint8(terminal.MouseEncodingSGR) {
				t.Fatalf("mouse_encoding = %d, want %d (sgr)", pm.MouseEncoding, terminal.MouseEncodingSGR)
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_modes with bracketed paste enabled")
}

func TestHostReportsPaneText(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(13, 20, 3) // 3 rows ⇒ output fills scrollback
	cp.Command = "/bin/sh"
	// Print 12 numbered lines (most scroll into history), then linger.
	cp.Args = []string{"-c", `for i in $(seq 1 12); do printf "row%d\r\n" "$i"; done; sleep 1`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	// Wait for a frame showing the latest line, then request recent scrollback text.
	requested := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			if requested {
				continue
			}
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if !strings.Contains(frameText(pf.Frame), "row12") {
				continue
			}
			requested = true
			// Whole buffer (lines=0), plain, unwrapped — the snapshot_history case;
			// reaches into scrollback history.
			req := NewRequestText(13, uint8(terminal.TextRecent), 0, false, true)
			if err := WriteMessage(c, req); err != nil {
				t.Fatalf("request_text: %v", err)
			}
		case MsgPaneText:
			var pt PaneText
			if err := json.Unmarshal(payload, &pt); err != nil {
				t.Fatalf("decode pane_text: %v", err)
			}
			if pt.PaneID != 13 {
				t.Fatalf("pane_text for pane %d, want 13", pt.PaneID)
			}
			// row1 is only in scrollback (only 3 rows visible), so its presence
			// proves the Go side read history, not just the viewport.
			if !strings.Contains(pt.Text, "row1\n") || !strings.Contains(pt.Text, "row12") {
				t.Fatalf("pane_text missing scrollback rows; got %q", pt.Text)
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("never received pane_text")
}

func TestHostSeedsInitialHistory(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(14, 40, 5)
	cp.Command = "/bin/sh"
	cp.Args = []string{"-c", "sleep 1"} // quiet shell; the history is what we assert
	cp.InitialHistory = "restored-line-A\r\nrestored-line-B\r\n"
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	// The seeded history must show in a frame (it was written before the child ran).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if strings.Contains(frameText(pf.Frame), "restored-line-A") &&
				strings.Contains(frameText(pf.Frame), "restored-line-B") {
				return
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatal("seeded history never rendered")
}

func TestHostInputEchoAndClose(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(2, 40, 5)
	cp.Command = "/bin/cat" // PTY line discipline echoes input back
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}

	if err := WriteMessage(c, NewInput(2, []byte("ping\r"))); err != nil {
		t.Fatalf("input: %v", err)
	}

	// Read frames until the echoed input shows up.
	sawEcho := false
	deadline := time.Now().Add(10 * time.Second)
	for !sawEcho && time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if strings.Contains(frameText(pf.Frame), "ping") {
				sawEcho = true
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	if !sawEcho {
		t.Fatal("never saw echoed input 'ping'")
	}

	// Close the pane; expect a pane_exited for it.
	if err := WriteMessage(c, NewClosePane(2)); err != nil {
		t.Fatalf("close_pane: %v", err)
	}
	for {
		typ, payload := readEvent(t, c)
		if typ == MsgPaneExited {
			var pe PaneExited
			if err := json.Unmarshal(payload, &pe); err != nil {
				t.Fatalf("decode pane_exited: %v", err)
			}
			if pe.PaneID != 2 {
				t.Fatalf("exited for pane %d, want 2", pe.PaneID)
			}
			return
		}
	}
}

// TestHostStreamsPaneOutput verifies the v2 raw-output stream: once
// set_output_stream is enabled for a pane, the child's raw PTY bytes arrive as
// pane_output events, and the final pre-exit output is streamed *before*
// pane_exited (the edge a post-exit capture can't reach).
func TestHostStreamsPaneOutput(t *testing.T) {
	c := startTestHost(t)

	cp := NewCreatePane(21, 40, 6)
	cp.Command = "/bin/sh" // interactive: stays alive until we tell it to exit
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	// Enable the raw stream, then drive output over it. The command is sent after the
	// enable, so its bytes are guaranteed to be streamed (no create/enable race).
	if err := WriteMessage(c, NewSetOutputStream(21, true)); err != nil {
		t.Fatalf("set_output_stream: %v", err)
	}
	if err := WriteMessage(c, NewInput(21, []byte("printf STREAMMARK\n"))); err != nil {
		t.Fatalf("input: %v", err)
	}

	// Accumulate raw pane_output until the marker shows up in the byte stream.
	var stream strings.Builder
	sawMark := false
	deadline := time.Now().Add(10 * time.Second)
	for !sawMark && time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneOutput:
			var po PaneOutput
			if err := json.Unmarshal(payload, &po); err != nil {
				t.Fatalf("decode pane_output: %v", err)
			}
			if po.PaneID != 21 {
				t.Fatalf("pane_output for pane %d, want 21", po.PaneID)
			}
			stream.Write(po.Data)
			if strings.Contains(stream.String(), "STREAMMARK") {
				sawMark = true
			}
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	if !sawMark {
		t.Fatalf("never saw STREAMMARK in pane_output; stream=%q", stream.String())
	}

	// The child's final output must stream before pane_exited: print FINALMARK, then
	// exit. readPump emits the bytes (pane_output) ahead of the EOF-driven exit.
	if err := WriteMessage(c, NewInput(21, []byte("printf FINALMARK; exit\n"))); err != nil {
		t.Fatalf("input exit: %v", err)
	}
	sawFinalBeforeExit := false
	for {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneOutput:
			var po PaneOutput
			if err := json.Unmarshal(payload, &po); err != nil {
				t.Fatalf("decode pane_output: %v", err)
			}
			if strings.Contains(string(po.Data), "FINALMARK") {
				sawFinalBeforeExit = true
			}
		case MsgPaneExited:
			if !sawFinalBeforeExit {
				t.Fatal("pane_exited arrived before FINALMARK streamed — final output edge not closed")
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
}

// --- Persistence 3b: reconnect / resync ------------------------------------

// newPersistentHost starts a persistent Host (panes outlive a connection) with
// the flusher running for the test's lifetime. Idle timeout is disabled so the
// daemon doesn't exit between connections.
func newPersistentHost(t *testing.T) (*Host, context.Context) {
	t.Helper()
	h := NewHost()
	h.FlushInterval = 5 * time.Millisecond
	h.Persistent = true
	h.IdleTimeout = 0
	ctx, cancel := context.WithCancel(context.Background())
	h.Start(ctx)
	t.Cleanup(func() {
		cancel()
		h.Stop()
	})
	return h, ctx
}

// attachClient binds a fresh in-memory connection to the Host as the active
// client and returns the client end plus a detach func (closes the client, which
// ends the attachment but leaves panes running). The Hello/Welcome handshake is
// left to the caller so tests can inspect the welcome's pane list.
func attachClient(t *testing.T, h *Host, ctx context.Context) (client net.Conn, detach func()) {
	t.Helper()
	serverEnd, clientEnd := net.Pipe()
	done := make(chan struct{})
	go func() {
		_ = h.Attach(ctx, serverEnd)
		close(done)
	}()
	_ = clientEnd.SetDeadline(time.Now().Add(15 * time.Second))
	t.Cleanup(func() { clientEnd.Close() })
	return clientEnd, func() {
		clientEnd.Close()
		<-done
	}
}

// waitForText reads events until a pane's accumulated frame text contains substr.
func waitForText(t *testing.T, c net.Conn, paneID uint32, substr string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var transcript strings.Builder
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.PaneID == paneID {
				transcript.WriteString(frameText(pf.Frame))
				if strings.Contains(transcript.String(), substr) {
					return
				}
			}
		case MsgPaneExited:
			t.Fatalf("pane %d exited before %q appeared; transcript=%q", paneID, substr, transcript.String())
		case MsgError:
			t.Fatalf("unexpected error event: %s", string(payload))
		}
	}
	t.Fatalf("never saw %q in pane %d; transcript=%q", substr, paneID, transcript.String())
}

func containsU32(s []uint32, v uint32) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// TestHostPersistsPanesAcrossReconnect is the core 3b proof: a shell created on
// one connection survives the client disconnecting, and a second connection
// reconnects, is told the pane still exists (welcome.panes), is resynced its
// prior screen, and can drive the *same* live shell.
func TestHostPersistsPanesAcrossReconnect(t *testing.T) {
	h, ctx := newPersistentHost(t)

	// Connection 1: create a long-lived interactive shell and run a command.
	c1, detach1 := attachClient(t, h, ctx)
	if err := WriteMessage(c1, NewHello()); err != nil {
		t.Fatalf("hello: %v", err)
	}
	typ, _ := readEvent(t, c1)
	if typ != MsgWelcome {
		t.Fatalf("first event = %q, want welcome", typ)
	}

	cp := NewCreatePane(7, 40, 10)
	cp.Command = "/bin/sh" // interactive (reads the PTY), stays alive
	if err := WriteMessage(c1, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	if err := WriteMessage(c1, NewInput(7, []byte("printf MARK1\n"))); err != nil {
		t.Fatalf("input: %v", err)
	}
	waitForText(t, c1, 7, "MARK1")
	detach1() // client goes away; the shell must keep running

	// Connection 2: reconnect. Welcome lists the surviving pane and a resync frame
	// carries its prior screen.
	c2, detach2 := attachClient(t, h, ctx)
	defer detach2()
	if err := WriteMessage(c2, NewHello()); err != nil {
		t.Fatalf("hello 2: %v", err)
	}
	typ, payload := readEvent(t, c2)
	if typ != MsgWelcome {
		t.Fatalf("reconnect first event = %q, want welcome", typ)
	}
	var w Welcome
	if err := json.Unmarshal(payload, &w); err != nil {
		t.Fatalf("decode welcome: %v", err)
	}
	if !containsU32(w.Panes, 7) {
		t.Fatalf("welcome.panes = %v, want it to list surviving pane 7", w.Panes)
	}
	waitForText(t, c2, 7, "MARK1") // resync replayed the prior screen

	// The shell is the same live process: a new command runs in it.
	if err := WriteMessage(c2, NewInput(7, []byte("printf MARK2\n"))); err != nil {
		t.Fatalf("input 2: %v", err)
	}
	waitForText(t, c2, 7, "MARK2")
}

// TestHostRequestResync verifies request_resync forces a fresh full frame for a
// pane on demand — the deterministic repaint a reconnecting client uses after
// adopting a surviving pane, without racing the daemon's post-hello replay.
func TestHostRequestResync(t *testing.T) {
	h, ctx := newPersistentHost(t)
	c, _ := attachClient(t, h, ctx)
	if err := WriteMessage(c, NewHello()); err != nil {
		t.Fatalf("hello: %v", err)
	}
	if typ, _ := readEvent(t, c); typ != MsgWelcome {
		t.Fatalf("first event = %q, want welcome", typ)
	}
	cp := NewCreatePane(11, 40, 6)
	cp.Command = "/bin/sh"
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	if err := WriteMessage(c, NewInput(11, []byte("printf RSMARK\n"))); err != nil {
		t.Fatalf("input: %v", err)
	}
	waitForText(t, c, 11, "RSMARK")

	// On demand, request a resync and confirm a full frame replays the screen.
	if err := WriteMessage(c, NewRequestResync(11)); err != nil {
		t.Fatalf("request_resync: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		typ, payload := readEvent(t, c)
		if typ == MsgPaneFrame {
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.PaneID == 11 && pf.Frame.Full && strings.Contains(frameText(pf.Frame), "RSMARK") {
				return
			}
		}
	}
	t.Fatal("request_resync did not produce a full frame with the prior screen")
}

// TestHostShutdownCommand verifies a clean-quit shutdown triggers daemon exit.
func TestHostShutdownCommand(t *testing.T) {
	h, ctx := newPersistentHost(t)
	c, _ := attachClient(t, h, ctx)
	if err := WriteMessage(c, NewHello()); err != nil {
		t.Fatalf("hello: %v", err)
	}
	if typ, _ := readEvent(t, c); typ != MsgWelcome {
		t.Fatalf("first event = %q, want welcome", typ)
	}
	if err := WriteMessage(c, NewShutdown()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case <-h.Exit():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown command did not trigger daemon Exit")
	}
}

// TestHostIdleTimeoutExits verifies a persistent daemon with no client attached
// exits after the idle timeout (a crashed cats that never reconnects).
func TestHostIdleTimeoutExits(t *testing.T) {
	h := NewHost()
	h.FlushInterval = 5 * time.Millisecond
	h.Persistent = true
	h.IdleTimeout = 80 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		h.Stop()
	})
	h.Start(ctx) // arms the idle timer; no client ever attaches
	select {
	case <-h.Exit():
	case <-time.After(2 * time.Second):
		t.Fatal("idle timeout did not fire")
	}
}

// TestHostStuckPaneDoesNotStallOthers is the 2026-09-22 freeze: a pane whose
// child never reads stdin, flooded with wheel reports and keys, must not block
// the dispatch goroutine — so a second pane's input still echoes promptly.
// Before paneinput.go, dispatch wrote to the stuck pane's PTY itself and parked
// the moment the kernel buffer filled, taking every other pane with it.
func TestHostStuckPaneDoesNotStallOthers(t *testing.T) {
	c := startTestHost(t)

	stuck := NewCreatePane(1, 40, 5)
	// Raw mode, like any full-screen child (ced is one): a canonical-mode tty
	// discards input past its line limit instead of blocking the writer, so a
	// cooked child would never reproduce the stall. Then hold the PTY and never
	// read it. The marker says raw mode is in effect; flooding before it would
	// race the stty and land in the cooked tty that swallows it.
	stuck.Command = "/bin/sh"
	stuck.Args = []string{"-c", "stty raw -echo; printf RAWREADY; exec sleep 30"}
	if err := WriteMessage(c, stuck); err != nil {
		t.Fatalf("create stuck pane: %v", err)
	}
	live := NewCreatePane(2, 40, 5)
	live.Command = "/bin/cat"
	if err := WriteMessage(c, live); err != nil {
		t.Fatalf("create live pane: %v", err)
	}

	// Drain events concurrently: the flood must not be blocked on the test
	// failing to read, and the echo check below watches this stream.
	ready, echoed := make(chan struct{}), make(chan struct{})
	go func() {
		sawReady := false
		for {
			typ, payload, err := ReadMessage(c)
			if err != nil {
				return
			}
			if typ != MsgPaneFrame {
				continue
			}
			var pf PaneFrame
			if json.Unmarshal(payload, &pf) != nil {
				continue
			}
			text := frameText(pf.Frame)
			if pf.PaneID == 1 && !sawReady && strings.Contains(text, "RAWREADY") {
				sawReady = true
				close(ready)
			}
			if pf.PaneID == 2 && strings.Contains(text, "pong") {
				close(echoed)
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("stuck pane never reported raw mode")
	}

	// Far more than any PTY buffer holds: ~200KB of keys (lossless) and a
	// free-spinning wheel's worth of notches (droppable).
	flooded := make(chan error, 1)
	go func() {
		keys := []byte(strings.Repeat("x", 4096))
		wheel := []byte(strings.Repeat("\x1b[<65;10;3M", 8))
		for range 50 {
			if err := WriteMessage(c, NewInput(1, keys)); err != nil {
				flooded <- err
				return
			}
			for range 40 {
				if err := WriteMessage(c, NewInput(1, wheel)); err != nil {
					flooded <- err
					return
				}
			}
		}
		flooded <- WriteMessage(c, NewInput(2, []byte("pong\r")))
	}()

	select {
	case err := <-flooded:
		if err != nil {
			t.Fatalf("flood: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch stalled behind the pane that is not reading its input")
	}
	select {
	case <-echoed:
	case <-time.After(5 * time.Second):
		t.Fatal("live pane never echoed while the stuck pane was flooded")
	}
}

// TestHostRefusedInputReportsOncePerEpisode: a pane whose input backlog is
// full refuses every message, and the client hears about it once per episode
// rather than once per message (fullReporter). The pane is built by hand with
// an 8-byte budget and no writer goroutine, which is exactly a child that has
// stopped reading. An input to a pane that does not exist marks the end of
// each burst: dispatch handles messages in order, so every error the burst
// raised arrives before the marker's "no such pane".
func TestHostRefusedInputReportsOncePerEpisode(t *testing.T) {
	serverEnd, c := net.Pipe()
	h := NewHost()
	ctx, cancel := context.WithCancel(context.Background())
	go h.Attach(ctx, serverEnd)
	t.Cleanup(func() {
		cancel()
		c.Close()
	})
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	if err := WriteMessage(c, NewHello()); err != nil {
		t.Fatalf("send hello: %v", err)
	}
	if typ, _ := readEvent(t, c); typ != MsgWelcome {
		t.Fatalf("first event = %q, want welcome", typ)
	}

	// Added after the welcome, so nothing in the handshake reads its (absent)
	// emulator, and removed before teardown for the same reason.
	p := &pane{id: 1, input: newPaneInput(8)}
	h.mu.Lock()
	h.panes[1] = p
	h.mu.Unlock()
	t.Cleanup(func() { h.removePane(1) })

	// burst sends each input to pane 1, then the marker, and returns the
	// error messages raised for pane 1.
	burst := func(inputs ...string) []string {
		t.Helper()
		go func() {
			for _, in := range inputs {
				_ = WriteMessage(c, NewInput(1, []byte(in)))
			}
			_ = WriteMessage(c, NewInput(99, []byte("x")))
		}()
		var got []string
		for {
			typ, payload := readEvent(t, c)
			if typ != MsgError {
				continue
			}
			var ev Error
			if err := json.Unmarshal(payload, &ev); err != nil {
				t.Fatalf("decode error event: %v", err)
			}
			if ev.PaneID == 99 {
				return got
			}
			got = append(got, ev.Message)
		}
	}

	// Fill the budget, then refuse twenty more: one report, not twenty.
	refusals := append([]string{"12345678"}, slices.Repeat([]string{"k"}, 20)...)
	got := burst(refusals...)
	if len(got) != 1 || got[0] != errPaneInputFull.Error() {
		t.Fatalf("errors for a refused burst = %q, want one %q", got, errPaneInputFull)
	}

	// The child reads its backlog; one accepted message ends the episode, so
	// the next refusal is reported at once rather than folded.
	p.input.sent(len(p.input.take()))
	if got := burst("1234567", "89"); len(got) != 1 || got[0] != errPaneInputFull.Error() {
		t.Fatalf("errors after the pane read again = %q, want one %q", got, errPaneInputFull)
	}
}

// A client that advertises ClientFeatureSparseFrames gets diffs carrying only
// their changed cells; one that does not keeps getting dense diffs. Either way
// the first frame of a pane is full and dense — it is the receiver's base.
func TestHostSparseFramesFollowTheHello(t *testing.T) {
	run := func(t *testing.T, hello Hello) (fulls, dense, sparse int, sparseText string) {
		c := startTestHostHello(t, hello)
		cp := NewCreatePane(1, 40, 5)
		cp.Command = "/bin/sh"
		// Two bursts of output with a pause between, so the second lands in a
		// diff against a frame that already holds the first.
		cp.Args = []string{"-c", "printf AAAA; sleep 0.2; printf BBBB; sleep 0.2"}
		if err := WriteMessage(c, cp); err != nil {
			t.Fatalf("create_pane: %v", err)
		}
		for {
			typ, payload := readEvent(t, c)
			switch typ {
			case MsgPaneFrame:
				var pf PaneFrame
				if err := json.Unmarshal(payload, &pf); err != nil {
					t.Fatalf("decode pane_frame: %v", err)
				}
				f := pf.Frame
				switch {
				case f.Full:
					fulls++
					if f.Sparse || len(f.Cells) != int(f.Cols)*int(f.Rows) {
						t.Fatalf("a full frame is not dense: sparse=%v cells=%d", f.Sparse, len(f.Cells))
					}
				case f.Sparse:
					sparse++
					if len(f.Cells) != 0 {
						t.Fatalf("a sparse diff carries %d dense cells", len(f.Cells))
					}
					for _, r := range f.Runs {
						for _, cell := range r.Cells {
							sparseText += cell.Symbol
						}
					}
				default:
					dense++
				}
			case MsgPaneExited:
				return
			case MsgError:
				t.Fatalf("unexpected error event: %s", payload)
			}
		}
	}

	t.Run("advertised", func(t *testing.T) {
		hello := NewHello()
		hello.Features = []string{ClientFeatureSparseFrames}
		fulls, dense, sparse, text := run(t, hello)
		if fulls == 0 || sparse == 0 || dense != 0 {
			t.Fatalf("fulls=%d sparse=%d dense=%d, want fulls and sparse diffs only", fulls, sparse, dense)
		}
		if !strings.Contains(text, "BBBB") {
			t.Fatalf("the second burst never arrived in a sparse diff: %q", text)
		}
	})
	t.Run("not advertised", func(t *testing.T) {
		fulls, dense, sparse, _ := run(t, NewHello())
		if fulls == 0 || sparse != 0 || dense == 0 {
			t.Fatalf("fulls=%d sparse=%d dense=%d, want dense diffs only", fulls, sparse, dense)
		}
	})
}

// Shifted diffs go only to a client that asked for them (with sparse frames),
// and real scrolling output in a real emulator produces them.
func TestHostShiftFramesFollowTheHello(t *testing.T) {
	run := func(t *testing.T, features ...string) (shifts int) {
		hello := NewHello()
		hello.Features = features
		c := startTestHostHello(t, hello)
		cp := NewCreatePane(1, 30, 6)
		cp.Command = "/bin/sh"
		// A screenful of long, distinct lines, a pause so a frame holds them,
		// then two more lines: the screen scrolls by two.
		cp.Args = []string{"-c", `for c in a b c d e f g; do printf "%s\n" "$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c"; done
sleep 0.3
for c in x y; do printf "%s\n" "$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c$c"; done
sleep 0.3`}
		if err := WriteMessage(c, cp); err != nil {
			t.Fatalf("create_pane: %v", err)
		}
		for {
			typ, payload := readEvent(t, c)
			switch typ {
			case MsgPaneFrame:
				var pf PaneFrame
				if err := json.Unmarshal(payload, &pf); err != nil {
					t.Fatalf("decode pane_frame: %v", err)
				}
				if sh := pf.Frame.Shift; sh != nil {
					if !pf.Frame.Sparse || sh.Rows <= 0 || sh.Rows >= int(pf.Frame.Rows) {
						t.Fatalf("bad shifted frame: sparse=%v shift=%+v", pf.Frame.Sparse, sh)
					}
					shifts++
				}
			case MsgPaneExited:
				return shifts
			case MsgError:
				t.Fatalf("unexpected error event: %s", payload)
			}
		}
	}

	t.Run("advertised", func(t *testing.T) {
		if n := run(t, ClientFeatureSparseFrames, ClientFeatureShiftFrames); n == 0 {
			t.Fatal("scrolling output produced no shifted diff")
		}
	})
	t.Run("without sparse frames", func(t *testing.T) {
		if n := run(t, ClientFeatureShiftFrames); n != 0 {
			t.Fatalf("%d shifted diffs to a client that cannot take sparse frames", n)
		}
	})
	t.Run("not advertised", func(t *testing.T) {
		if n := run(t, ClientFeatureSparseFrames); n != 0 {
			t.Fatalf("%d shifted diffs to a client that did not ask", n)
		}
	})
}

// Output that leaves the screen exactly as it was produces no frame — only a
// pane_activity, so the client still hears that the pane was busy.
func TestHostSuppressesEmptyFrames(t *testing.T) {
	c := startTestHost(t)
	cp := NewCreatePane(1, 20, 3)
	cp.Command = "/bin/sh"
	// The same four letters, redrawn in place after a pause long enough for
	// a frame to hold the first draw: the cursor ends where it was, too.
	cp.Args = []string{"-c", `printf AAAA; sleep 0.3; printf '\rAAAA'; sleep 0.3`}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatalf("create_pane: %v", err)
	}
	framesAfterText, activity := 0, 0
	seenText := false
	for {
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			if seenText {
				framesAfterText++
			}
			if strings.Contains(string(payload), `"A"`) {
				seenText = true
			}
		case MsgPaneActivity:
			activity++
		case MsgPaneExited:
			if !seenText {
				t.Fatal("the text never arrived")
			}
			if framesAfterText != 0 {
				t.Fatalf("%d frames after the text, for a redraw that changed nothing", framesAfterText)
			}
			if activity == 0 {
				t.Fatal("the redraw was not reported as activity")
			}
			return
		case MsgError:
			t.Fatalf("unexpected error event: %s", payload)
		}
	}
}

// The frame gate: a pane outside it is never framed, only reported as active;
// let back in and resynced, it replays a full frame holding everything it
// printed while hidden.
func TestHostFrameGate(t *testing.T) {
	c := startTestHost(t)

	// Pane 1 stays in the gate; pane 2 is outside it from the start. The gate
	// is set before either pane exists, which is also the order a client that
	// is filtering from its first viewport produces.
	if err := WriteMessage(c, NewSetFramePanes([]uint32{1})); err != nil {
		t.Fatalf("set_frame_panes: %v", err)
	}
	for id, script := range map[uint32]string{
		1: "printf ONE; sleep 3",
		// Output, a pause longer than the flush tick, more output: without the
		// gate that is at least two frames.
		2: "printf TWO; sleep 0.3; printf MORE; sleep 3",
	} {
		cp := NewCreatePane(id, 40, 5)
		cp.Command = "/bin/sh"
		cp.Args = []string{"-c", script}
		if err := WriteMessage(c, cp); err != nil {
			t.Fatalf("create_pane %d: %v", id, err)
		}
	}

	var sawOne, sawActivity bool
	deadline := time.Now().Add(10 * time.Second)
	for !(sawOne && sawActivity) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: pane 1 framed=%v, pane 2 activity=%v", sawOne, sawActivity)
		}
		typ, payload := readEvent(t, c)
		switch typ {
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if pf.PaneID == 2 {
				t.Fatalf("a frame for the gated pane: %q", frameText(pf.Frame))
			}
			if strings.Contains(frameText(pf.Frame), "ONE") {
				sawOne = true
			}
		case MsgPaneActivity:
			var pa PaneActivity
			if err := json.Unmarshal(payload, &pa); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if pa.PaneID != 2 {
				t.Fatalf("pane_activity for pane %d, which is in the gate", pa.PaneID)
			}
			sawActivity = true
		}
	}

	// Let the second burst land while the pane is still hidden.
	time.Sleep(500 * time.Millisecond)

	// Back into view: the client widens the gate, then asks for the full frame.
	if err := WriteMessage(c, NewSetFramePanes([]uint32{1, 2})); err != nil {
		t.Fatalf("set_frame_panes: %v", err)
	}
	if err := WriteMessage(c, NewRequestResync(2)); err != nil {
		t.Fatalf("request_resync: %v", err)
	}
	for {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for pane 2's full frame")
		}
		typ, payload := readEvent(t, c)
		if typ != MsgPaneFrame {
			continue
		}
		var pf PaneFrame
		if err := json.Unmarshal(payload, &pf); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if pf.PaneID != 2 {
			continue
		}
		if !pf.Frame.Full {
			continue // a diff may beat the resync; the full frame is what counts
		}
		if text := frameText(pf.Frame); !strings.Contains(text, "TWOMORE") {
			t.Fatalf("resync frame lost output printed while hidden: %q", text)
		}
		return
	}
}
