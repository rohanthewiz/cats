package orchestration

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rohanthewiz/cats/internal/terminal"
)

func TestColorPacking(t *testing.T) {
	got := packRGB(terminal.Color{R: 0x12, G: 0x34, B: 0x56})
	want := uint32(0x02123456)
	if got != want {
		t.Fatalf("packRGB = %#08x, want %#08x", got, want)
	}
}

func TestModifierBits(t *testing.T) {
	c := terminal.Cell{Bold: true, Italic: true, Inverse: true}
	got := modifierBits(c)
	want := modBold | modItalic | modReversed
	if got != want {
		t.Fatalf("modifierBits = %#b, want %#b", got, want)
	}
	if modifierBits(terminal.Cell{}) != 0 {
		t.Fatal("plain cell should have no modifier bits")
	}
	// The page's own copy of these numbers is in 01-bootstrap.js, and cats-mobile's
	// in its gridview.go: a bit that moves is a style drawn as another.
	for _, tc := range []struct {
		name string
		cell terminal.Cell
		want uint16
	}{
		{"concealed", terminal.Cell{Invisible: true}, 0x80},
		{"struck through", terminal.Cell{Strikethrough: true}, 0x100},
		{"overlined", terminal.Cell{Overline: true}, 0x200},
	} {
		if got := modifierBits(tc.cell); got != tc.want {
			t.Errorf("%s = %#x, want %#x", tc.name, got, tc.want)
		}
	}
}

// The seam carries the kind and colour of an underline, spells a plain one
// exactly as it always has, and never sends either for a cell with no line.
func TestUnderlineOnTheSeam(t *testing.T) {
	blue := terminal.Color{B: 0xff}
	snap := mkSnap(1, 1, nil, terminal.Cursor{})
	for _, tc := range []struct {
		name  string
		cell  terminal.Cell
		kind  uint8
		color uint32
	}{
		{"plain", terminal.Cell{Rune: "a", Underline: true}, 0, 0},
		{"double", terminal.Cell{Rune: "a", Underline: true, UnderlineStyle: terminal.UnderlineDouble}, 2, 0},
		{"curly, coloured", terminal.Cell{Rune: "a", Underline: true, UnderlineStyle: terminal.UnderlineCurly, UnderlineColor: &blue}, 3, 0x020000ff},
		{"dotted", terminal.Cell{Rune: "a", Underline: true, UnderlineStyle: terminal.UnderlineDotted}, 4, 0},
		{"dashed", terminal.Cell{Rune: "a", Underline: true, UnderlineStyle: terminal.UnderlineDashed}, 5, 0},
		{"no line", terminal.Cell{Rune: "a", UnderlineStyle: terminal.UnderlineCurly, UnderlineColor: &blue}, 0, 0},
	} {
		c := resolveCell(snap, tc.cell)
		if c.Underline != tc.kind || c.UnderlineColor != tc.color || (c.Modifier&modUnderlined != 0) != tc.cell.Underline {
			t.Errorf("%s: %+v, want kind %d colour %#x", tc.name, c, tc.kind, tc.color)
		}
	}
	b, err := json.Marshal(resolveCell(snap, terminal.Cell{Rune: "a", Underline: true}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"symbol":"a","fg":46713032,"bg":33554432,"modifier":8}`; string(b) != want {
		t.Errorf("a plain underline changed shape on the seam:\n got %s\nwant %s", b, want)
	}
}

// A diff sends a cell whose text is the same and whose underline is not: a
// diagnostic that turns from a warning into an error changes nothing else.
func TestDiffSeesUnderlineChanges(t *testing.T) {
	red, amber := terminal.Color{R: 0xff}, terminal.Color{R: 0xff, G: 0xb0}
	at := func(s terminal.UnderlineStyle, c *terminal.Color) *terminal.Snapshot {
		return mkSnap(1, 1, [][]terminal.Cell{{{Rune: "x", Underline: true, UnderlineStyle: s, UnderlineColor: c}}}, terminal.Cursor{})
	}
	base := at(terminal.UnderlineCurly, &amber)
	if f := FrameFromSnapshot(at(terminal.UnderlineCurly, &red), base); f.Cells[0].Skip {
		t.Error("a new underline colour was skipped")
	}
	if f := FrameFromSnapshot(at(terminal.UnderlineDotted, &amber), base); f.Cells[0].Skip {
		t.Error("a new underline style was skipped")
	}
	same := amber // equal by value, not by pointer
	if f := FrameFromSnapshot(at(terminal.UnderlineCurly, &same), base); !f.Cells[0].Skip {
		t.Error("an unchanged underline was sent again")
	}
}

func mkSnap(cols, rows uint16, rows2d [][]terminal.Cell, cur terminal.Cursor) *terminal.Snapshot {
	return &terminal.Snapshot{
		Cols:      cols,
		Rows:      rows,
		Cells:     rows2d,
		Cursor:    cur,
		DefaultFg: terminal.Color{R: 200, G: 200, B: 200},
		DefaultBg: terminal.Color{R: 0, G: 0, B: 0},
	}
}

func TestFrameFromSnapshotFull(t *testing.T) {
	red := terminal.Color{R: 0xcc, G: 0x66, B: 0x66}
	cells := [][]terminal.Cell{{
		{Rune: "h", Fg: &red, Bold: true},
		{Rune: ""}, // blank ⇒ should become " "
	}}
	cur := terminal.Cursor{X: 1, Y: 0, Visible: true, Style: terminal.CursorBar}
	f := FrameFromSnapshot(mkSnap(2, 1, cells, cur), nil)

	if !f.Full {
		t.Fatal("frame from nil prev should be full")
	}
	if f.Cols != 2 || f.Rows != 1 || len(f.Cells) != 2 {
		t.Fatalf("dims/cells wrong: %dx%d, %d cells", f.Cols, f.Rows, len(f.Cells))
	}
	h := f.Cells[0]
	if h.Symbol != "h" || h.Fg != packRGB(red) || h.Modifier != modBold || h.Skip {
		t.Errorf("cell h = %+v", h)
	}
	blank := f.Cells[1]
	if blank.Symbol != " " || blank.Fg != packRGB(terminal.Color{R: 200, G: 200, B: 200}) {
		t.Errorf("blank cell should be space with default fg, got %+v", blank)
	}
	if f.Cursor == nil || f.Cursor.X != 1 || !f.Cursor.Visible || f.Cursor.Shape != 6 {
		t.Errorf("cursor = %+v, want x=1 visible shape=6(bar)", f.Cursor)
	}
}

func TestFrameFromSnapshotDiff(t *testing.T) {
	prevCells := [][]terminal.Cell{{{Rune: "a"}, {Rune: "b"}}}
	curCells := [][]terminal.Cell{{{Rune: "a"}, {Rune: "X"}}}
	cur := terminal.Cursor{Visible: true}
	prev := mkSnap(2, 1, prevCells, cur)
	f := FrameFromSnapshot(mkSnap(2, 1, curCells, cur), prev)

	if f.Full {
		t.Fatal("diff frame should not be full")
	}
	if !f.Cells[0].Skip {
		t.Error("unchanged cell 0 should be skipped")
	}
	if f.Cells[1].Skip || f.Cells[1].Symbol != "X" {
		t.Errorf("changed cell 1 should not be skipped: %+v", f.Cells[1])
	}
}

func TestFrameFromSnapshotHyperlinks(t *testing.T) {
	const url = "https://example.com/a"
	cells := [][]terminal.Cell{{
		{Rune: "l", Link: url},
		{Rune: "k", Link: url}, // same URI ⇒ deduped to one table entry
		{Rune: "x"},            // no link
	}}
	snap := mkSnap(3, 1, cells, terminal.Cursor{Visible: true})
	snap.HasHyperlinks = true
	// A prev exists with identical dims, but a link-bearing frame must still be full.
	prev := mkSnap(3, 1, [][]terminal.Cell{{{Rune: "l"}, {Rune: "k"}, {Rune: "x"}}}, terminal.Cursor{Visible: true})

	f := FrameFromSnapshot(snap, prev)

	if !f.Full {
		t.Fatal("a frame carrying hyperlinks must be sent full")
	}
	if len(f.Hyperlinks) != 1 || f.Hyperlinks[0] != url {
		t.Fatalf("hyperlinks table = %v, want one entry %q", f.Hyperlinks, url)
	}
	if f.Cells[0].Hyperlink == nil || *f.Cells[0].Hyperlink != 0 {
		t.Errorf("cell 0 should index hyperlink 0, got %v", f.Cells[0].Hyperlink)
	}
	if f.Cells[1].Hyperlink == nil || *f.Cells[1].Hyperlink != 0 {
		t.Errorf("cell 1 should share hyperlink index 0, got %v", f.Cells[1].Hyperlink)
	}
	if f.Cells[2].Hyperlink != nil {
		t.Errorf("cell 2 has no link, want nil index, got %v", f.Cells[2].Hyperlink)
	}
}

func TestFrameFromSnapshotNoHyperlinksOmitsTable(t *testing.T) {
	f := FrameFromSnapshot(mkSnap(1, 1, [][]terminal.Cell{{{Rune: "a"}}}, terminal.Cursor{}), nil)
	if f.Hyperlinks != nil {
		t.Errorf("no-link frame should have nil hyperlinks table, got %v", f.Hyperlinks)
	}
	if f.Cells[0].Hyperlink != nil {
		t.Errorf("no-link cell should have nil hyperlink index")
	}
}

func TestFrameDiffForcesFullOnResize(t *testing.T) {
	prev := mkSnap(2, 1, [][]terminal.Cell{{{Rune: "a"}, {Rune: "b"}}}, terminal.Cursor{})
	cur := mkSnap(3, 1, [][]terminal.Cell{{{Rune: "a"}, {Rune: "b"}, {Rune: "c"}}}, terminal.Cursor{})
	f := FrameFromSnapshot(cur, prev)
	if !f.Full {
		t.Fatal("dimension change should force a full frame")
	}
	for i, c := range f.Cells {
		if c.Skip {
			t.Fatalf("cell %d skipped in a full frame", i)
		}
	}
}

func TestCodecRoundTrip(t *testing.T) {
	hl := uint32(7)
	msgs := []any{
		NewHello(),
		NewHelloWithToken("s3cret"),
		NewCreatePane(42, 80, 24),
		NewInput(42, []byte{0x1b, 'h', 'i', 0x00}),
		NewResize(42, 100, 30),
		NewClosePane(42),
		NewRequestSelection(42, SelectionPoint{Row: 3, Col: 0}, SelectionPoint{Row: 1, Col: 7}, true),
		NewRequestText(42, uint8(terminal.TextRecent), 100, true, true),
		NewRequestResync(42),
		NewShutdown(),
		NewWelcome("", []uint32{1, 2, 3}),
		NewPaneExited(42, 0),
		NewError(42, "boom"),
		NewPaneSelection(42, "hello world"),
		NewPaneText(42, "scrollback"),
		NewPaneBranch(42, "feature/remote"),
		NewPaneJob(42, true, "/usr/bin/make", []string{"make", "-j8", "all", "test", "install"}),
		NewPaneModes(42, terminal.InputModes{
			BracketedPaste: true, MouseMode: terminal.MouseAnyMotion,
			MouseEncoding: terminal.MouseEncodingSGR, KittyKeyboardFlags: 5,
		}),
		NewPaneFrame(42, &Frame{
			Cols: 1, Rows: 1, Full: true,
			Cursor: &Cursor{X: 0, Y: 0, Visible: true, Shape: 2},
			Cells:  []Cell{{Symbol: "h", Fg: 0x02112233, Bg: 0x02000000, Modifier: modBold, Hyperlink: &hl}},
		}),
	}

	var buf bytes.Buffer
	for _, m := range msgs {
		if err := WriteMessage(&buf, m); err != nil {
			t.Fatalf("WriteMessage(%T): %v", m, err)
		}
	}

	wantTypes := []MessageType{
		MsgHello, MsgHello, MsgCreatePane, MsgInput, MsgResize, MsgClosePane, MsgRequestSelection, MsgRequestText,
		MsgRequestResync, MsgShutdown, MsgWelcome, MsgPaneExited, MsgError, MsgPaneSelection, MsgPaneText, MsgPaneBranch, MsgPaneJob, MsgPaneModes, MsgPaneFrame,
	}
	for i, want := range wantTypes {
		typ, payload, err := ReadMessage(&buf)
		if err != nil {
			t.Fatalf("ReadMessage[%d]: %v", i, err)
		}
		if typ != want {
			t.Fatalf("message[%d] type = %q, want %q", i, typ, want)
		}
		// spot-check a couple of payloads decode into their structs
		switch typ {
		case MsgWelcome:
			var w Welcome
			if err := json.Unmarshal(payload, &w); err != nil {
				t.Fatalf("decode welcome: %v", err)
			}
			if w.ProtocolVersion != ProtocolVersion || len(w.Panes) != 3 ||
				w.Panes[0] != 1 || w.Panes[2] != 3 {
				t.Errorf("welcome round-trip wrong: %+v", w)
			}
		case MsgRequestSelection:
			var rs RequestSelection
			if err := json.Unmarshal(payload, &rs); err != nil {
				t.Fatalf("decode request_selection: %v", err)
			}
			if rs.PaneID != 42 || rs.Anchor != (SelectionPoint{Row: 3, Col: 0}) ||
				rs.Cursor != (SelectionPoint{Row: 1, Col: 7}) || !rs.Rectangle {
				t.Errorf("request_selection round-trip wrong: %+v", rs)
			}
		case MsgPaneSelection:
			var ps PaneSelection
			if err := json.Unmarshal(payload, &ps); err != nil {
				t.Fatalf("decode pane_selection: %v", err)
			}
			if ps.PaneID != 42 || ps.Text != "hello world" {
				t.Errorf("pane_selection round-trip wrong: %+v", ps)
			}
		case MsgRequestText:
			var rt RequestText
			if err := json.Unmarshal(payload, &rt); err != nil {
				t.Fatalf("decode request_text: %v", err)
			}
			if rt.PaneID != 42 || rt.Scope != uint8(terminal.TextRecent) ||
				rt.Lines != 100 || !rt.Ansi || !rt.Unwrap {
				t.Errorf("request_text round-trip wrong: %+v", rt)
			}
		case MsgPaneText:
			var pt PaneText
			if err := json.Unmarshal(payload, &pt); err != nil {
				t.Fatalf("decode pane_text: %v", err)
			}
			if pt.PaneID != 42 || pt.Text != "scrollback" {
				t.Errorf("pane_text round-trip wrong: %+v", pt)
			}
		case MsgPaneJob:
			// argv arrives trimmed to its head: the constructor bounds it, so
			// no emitter can ship a glob-expanded command line.
			var pj PaneJob
			if err := json.Unmarshal(payload, &pj); err != nil {
				t.Fatalf("decode pane_job: %v", err)
			}
			if pj.PaneID != 42 || !pj.Busy || pj.Exe != "/usr/bin/make" ||
				!slices.Equal(pj.Argv, []string{"make", "-j8", "all", "test"}) {
				t.Errorf("pane_job round-trip wrong: %+v", pj)
			}
		case MsgPaneModes:
			var pm PaneModes
			if err := json.Unmarshal(payload, &pm); err != nil {
				t.Fatalf("decode pane_modes: %v", err)
			}
			if pm.PaneID != 42 || !pm.BracketedPaste ||
				pm.MouseMode != uint8(terminal.MouseAnyMotion) ||
				pm.MouseEncoding != uint8(terminal.MouseEncodingSGR) ||
				pm.KittyKeyboardFlags != 5 {
				t.Errorf("pane_modes round-trip wrong: %+v", pm)
			}
		case MsgInput:
			var in Input
			if err := json.Unmarshal(payload, &in); err != nil {
				t.Fatalf("decode input: %v", err)
			}
			if in.PaneID != 42 || !bytes.Equal(in.Data, []byte{0x1b, 'h', 'i', 0x00}) {
				t.Errorf("input round-trip wrong: %+v", in)
			}
		case MsgPaneFrame:
			var pf PaneFrame
			if err := json.Unmarshal(payload, &pf); err != nil {
				t.Fatalf("decode pane_frame: %v", err)
			}
			if pf.Frame == nil || len(pf.Frame.Cells) != 1 || pf.Frame.Cells[0].Symbol != "h" {
				t.Errorf("pane_frame round-trip wrong: %+v", pf.Frame)
			}
			if pf.Frame.Cells[0].Hyperlink == nil || *pf.Frame.Cells[0].Hyperlink != 7 {
				t.Errorf("hyperlink round-trip wrong: %+v", pf.Frame.Cells[0].Hyperlink)
			}
		}
	}

	if buf.Len() != 0 {
		t.Errorf("%d trailing bytes after reading all messages", buf.Len())
	}
}

// TestOutputStreamMessagesRoundTrip covers the v2 raw-output-stream additions: the
// set_output_stream command and the pane_output event, whose Data must survive the
// base64 wire encoding byte-for-byte (VT escapes and all).
func TestOutputStreamMessagesRoundTrip(t *testing.T) {
	if ProtocolVersion < 2 {
		t.Fatalf("raw output stream needs protocol >= 2, got %d", ProtocolVersion)
	}

	var buf bytes.Buffer
	raw := []byte{0x1b, '[', '3', '2', 'm', 'O', 'K', 0x1b, '[', '0', 'm', '\r', '\n', 0x00}
	if err := WriteMessage(&buf, NewSetOutputStream(42, true)); err != nil {
		t.Fatalf("write set_output_stream: %v", err)
	}
	if err := WriteMessage(&buf, NewPaneOutput(42, raw)); err != nil {
		t.Fatalf("write pane_output: %v", err)
	}

	typ, payload, err := ReadMessage(&buf)
	if err != nil {
		t.Fatalf("read set_output_stream: %v", err)
	}
	if typ != MsgSetOutputStream {
		t.Fatalf("first type = %q, want set_output_stream", typ)
	}
	var sub SetOutputStream
	if err := json.Unmarshal(payload, &sub); err != nil {
		t.Fatalf("decode set_output_stream: %v", err)
	}
	if sub.PaneID != 42 || !sub.Enabled {
		t.Fatalf("set_output_stream round-trip wrong: %+v", sub)
	}

	typ, payload, err = ReadMessage(&buf)
	if err != nil {
		t.Fatalf("read pane_output: %v", err)
	}
	if typ != MsgPaneOutput {
		t.Fatalf("second type = %q, want pane_output", typ)
	}
	var po PaneOutput
	if err := json.Unmarshal(payload, &po); err != nil {
		t.Fatalf("decode pane_output: %v", err)
	}
	if po.PaneID != 42 || !bytes.Equal(po.Data, raw) {
		t.Fatalf("pane_output round-trip wrong: pane=%d data=%v", po.PaneID, po.Data)
	}
	if buf.Len() != 0 {
		t.Errorf("%d trailing bytes after reading both messages", buf.Len())
	}
}

// The version range is the whole reason a cathost can live on a machine that is
// upgraded on its own schedule. These are the four answers that matter: the
// floor, the ceiling, and the two sides nobody speaks.
func TestNegotiateVersion(t *testing.T) {
	for peer, want := range map[int]int{
		0:                   0, // absent field: a pre-v1 client, or a truncated hello
		1:                   0, // below the floor — v1 cannot serve wait_for_output
		MinProtocolVersion:  MinProtocolVersion,
		ProtocolVersion:     ProtocolVersion,
		ProtocolVersion + 1: 0, // a peer from the future; it must not be guessed at
	} {
		if got := NegotiateVersion(peer); got != want {
			t.Errorf("NegotiateVersion(%d) = %d, want %d", peer, got, want)
		}
	}
}

// A welcome answers with the version the client asked for, not with ours. An
// orchestrator built before v3 demands equality with what it sent, so a daemon
// that always announced its own version would break every catway that had not
// been upgraded in the same breath — the exact failure the range exists to
// prevent.
func TestWelcomeReportsNegotiatedVersion(t *testing.T) {
	if got := NewWelcomeAt(MinProtocolVersion, "", nil).ProtocolVersion; got != MinProtocolVersion {
		t.Errorf("negotiated welcome reports %d, want %d", got, MinProtocolVersion)
	}
	if got := NewWelcome("", nil).ProtocolVersion; got != ProtocolVersion {
		t.Errorf("plain welcome reports %d, want this build's %d", got, ProtocolVersion)
	}
}

// The token rides an omitempty field, so a session that needs no authentication
// puts nothing extra on the wire and a v2 daemon sees the hello it always saw.
func TestHelloTokenOmittedWhenEmpty(t *testing.T) {
	b, err := json.Marshal(NewHello())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "token") {
		t.Errorf("hello without a token = %s, want no token field", b)
	}
	b, err = json.Marshal(NewHelloWithToken("s3cret"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"token":"s3cret"`) {
		t.Errorf("hello with a token = %s", b)
	}
}
