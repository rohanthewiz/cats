//go:build ghostty

package terminal

import (
	"strings"
	"testing"
)

// newEmu builds an emulator, writes the given VT input, and returns a snapshot.
func newEmu(t *testing.T, cols, rows uint16, input string) (*ghosttyEmulator, *Snapshot) {
	t.Helper()
	e, err := New(cols, rows)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	if input != "" {
		if _, err := e.Write([]byte(input)); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return e.(*ghosttyEmulator), snap
}

func rowText(s *Snapshot, row uint16) string {
	out := ""
	for _, c := range s.Cells[row] {
		if c.Rune == "" {
			out += " "
		} else {
			out += c.Rune
		}
	}
	// trim trailing blanks
	i := len(out)
	for i > 0 && out[i-1] == ' ' {
		i--
	}
	return out[:i]
}

func TestSnapshotDimensions(t *testing.T) {
	_, snap := newEmu(t, 80, 24, "")
	if snap.Cols != 80 || snap.Rows != 24 {
		t.Fatalf("dims = %dx%d, want 80x24", snap.Cols, snap.Rows)
	}
	if len(snap.Cells) != 24 {
		t.Fatalf("rows = %d, want 24", len(snap.Cells))
	}
	if len(snap.Cells[0]) != 80 {
		t.Fatalf("cols in row 0 = %d, want 80", len(snap.Cells[0]))
	}
}

func TestContent(t *testing.T) {
	_, snap := newEmu(t, 20, 3, "hello\r\nworld")
	if got := rowText(snap, 0); got != "hello" {
		t.Errorf("row 0 = %q, want %q", got, "hello")
	}
	if got := rowText(snap, 1); got != "world" {
		t.Errorf("row 1 = %q, want %q", got, "world")
	}
	if snap.At(0, 0).Rune != "h" {
		t.Errorf("cell(0,0) = %q, want h", snap.At(0, 0).Rune)
	}
}

// A grapheme cluster longer than Snapshot's 8-byte scratch buffer must come
// back whole. libghostty-vt used to size the cluster in a u3 that wrapped at
// 8 bytes, report success, and write past the Go buffer — cathost then
// panicked in AppendGraphemes ("slice bounds out of range [:18] with
// capacity 8") on an 18-byte ZWJ emoji, after already corrupting the heap.
func TestLongGraphemeCluster(t *testing.T) {
	// Stacked combining marks attach without grapheme-cluster mode, so this
	// does not depend on mode 2027's default. 1 + 8×2 = 17 bytes.
	cluster := "a" + strings.Repeat("́", 8)
	_, snap := newEmu(t, 10, 2, cluster+"b")
	if got := snap.At(0, 0).Rune; got != cluster {
		t.Fatalf("cell(0,0) = %q (%d bytes), want %q (%d bytes)", got, len(got), cluster, len(cluster))
	}
	if got := snap.At(1, 0).Rune; got != "b" {
		t.Errorf("cell(0,1) = %q, want b", got)
	}
}

func TestForegroundColor(t *testing.T) {
	// SGR 31 = red foreground.
	_, snap := newEmu(t, 10, 1, "\x1b[31mR\x1b[0mP")
	red := snap.At(0, 0)
	if red.Rune != "R" {
		t.Fatalf("cell(0,0) rune = %q, want R", red.Rune)
	}
	if red.Fg == nil {
		t.Fatal("red cell has nil Fg, want a resolved color")
	}
	plain := snap.At(1, 0)
	if plain.Fg != nil {
		t.Errorf("plain cell Fg = %+v, want nil (default)", *plain.Fg)
	}
}

func TestBackgroundColor(t *testing.T) {
	// SGR 44 = blue background.
	_, snap := newEmu(t, 10, 1, "\x1b[44mB")
	bcell := snap.At(0, 0)
	if bcell.Bg == nil {
		t.Fatal("cell has nil Bg, want a resolved color")
	}
}

func TestStyleFlags(t *testing.T) {
	// bold, italic, underline, inverse each on its own column.
	_, snap := newEmu(t, 10, 1, "\x1b[1mA\x1b[0m\x1b[3mB\x1b[0m\x1b[4mC\x1b[0m\x1b[7mD\x1b[0m")
	if !snap.At(0, 0).Bold {
		t.Error("cell A: Bold not set")
	}
	if !snap.At(1, 0).Italic {
		t.Error("cell B: Italic not set")
	}
	if !snap.At(2, 0).Underline {
		t.Error("cell C: Underline not set")
	}
	if !snap.At(3, 0).Inverse {
		t.Error("cell D: Inverse not set")
	}
}

// Every SGR 4:n arrives as its own style, and SGR 58 as a resolved colour in
// each of the forms a program can send it. Underline stays the "is there a
// line" bit for all of them.
func TestUnderlineStyles(t *testing.T) {
	_, snap := newEmu(t, 20, 1, ""+
		"\x1b[4mA\x1b[4:1mB\x1b[4:2mC\x1b[4:3mD\x1b[4:4mE\x1b[4:5mF"+ // kinds, one per column
		"\x1b[4:3;58:2::10:20:30mG"+ // rgb, colon form
		"\x1b[58;2;40;50;60mH"+ // rgb, semicolon form
		"\x1b[59mI"+ // colour reset, still curly
		"\x1b[24mJ"+ // no line
		"\x1b[58:2::1:2:3mK") // a colour with no line to apply to
	for i, want := range []UnderlineStyle{UnderlineSingle, UnderlineSingle, UnderlineDouble,
		UnderlineCurly, UnderlineDotted, UnderlineDashed, UnderlineCurly, UnderlineCurly, UnderlineCurly} {
		c := snap.At(uint16(i), 0)
		if !c.Underline || c.UnderlineStyle != want {
			t.Errorf("cell %s: underline %v style %d, want true, %d", c.Rune, c.Underline, c.UnderlineStyle, want)
		}
	}
	for x, want := range map[uint16]*Color{0: nil, 3: nil, 6: {10, 20, 30}, 7: {40, 50, 60}, 8: nil} {
		got := snap.At(x, 0).UnderlineColor
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("cell %s: underline colour %v, want %v", snap.At(x, 0).Rune, got, want)
		}
	}
	for _, x := range []uint16{9, 10} {
		if c := snap.At(x, 0); c.Underline || c.UnderlineStyle != 0 || c.UnderlineColor != nil {
			t.Errorf("cell %s has no underline, got %+v", c.Rune, c)
		}
	}
}

// A palette underline colour is resolved in the emulator, so it has to follow
// the palette: rows are cached between snapshots, and an OSC 4 touches no cell.
func TestUnderlinePaletteColor(t *testing.T) {
	e, snap := newEmu(t, 10, 2, "\x1b]4;5;#112233\x1b\\\x1b[4:3;58:5:5mX\x1b[0m\r\nplain")
	if got := snap.At(0, 0).UnderlineColor; got == nil || *got != (Color{0x11, 0x22, 0x33}) {
		t.Fatalf("underline colour = %v, want palette entry 5 (#112233)", got)
	}
	if _, err := e.Write([]byte("\x1b]4;5;#445566\x1b\\")); err != nil {
		t.Fatal(err)
	}
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.At(0, 0).UnderlineColor; got == nil || *got != (Color{0x44, 0x55, 0x66}) {
		t.Errorf("after OSC 4 the underline colour = %v, want #445566", got)
	}
}

// A decoration runs under blanks and under both halves of a wide character.
// The page draws it cell by cell, so each of those cells has to carry it.
func TestDecorationOnBlankAndWideCells(t *testing.T) {
	_, snap := newEmu(t, 10, 1, "\x1b[4:3;9ma b界c")
	for x := uint16(0); x < 6; x++ { // a, space, b, 界, its spacer, c
		if c := snap.At(x, 0); !c.Underline || c.UnderlineStyle != UnderlineCurly || !c.Strikethrough {
			t.Errorf("column %d (%q): %+v, want curly and struck through", x, c.Rune, c)
		}
	}
}

// DECSCUSR reaches the snapshot, for each shape and back to the default.
func TestCursorStyle(t *testing.T) {
	e, _ := newEmu(t, 10, 1, "")
	for _, tc := range []struct {
		seq  string
		want CursorStyle
	}{{"\x1b[5 q", CursorBar}, {"\x1b[6 q", CursorBar}, {"\x1b[3 q", CursorUnderline},
		{"\x1b[4 q", CursorUnderline}, {"\x1b[2 q", CursorBlock}, {"\x1b[6 q\x1b[0 q", CursorBlock}} {
		if _, err := e.Write([]byte(tc.seq)); err != nil {
			t.Fatal(err)
		}
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if snap.Cursor.Style != tc.want {
			t.Errorf("after %q the cursor style is %d, want %d", tc.seq, snap.Cursor.Style, tc.want)
		}
	}
}

func TestCursorPosition(t *testing.T) {
	_, snap := newEmu(t, 80, 24, "abc")
	if !snap.Cursor.Visible {
		t.Error("cursor not visible, want visible")
	}
	if snap.Cursor.X != 3 || snap.Cursor.Y != 0 {
		t.Errorf("cursor at (%d,%d), want (3,0)", snap.Cursor.X, snap.Cursor.Y)
	}
}

func TestResize(t *testing.T) {
	e, _ := newEmu(t, 80, 24, "hello")
	if err := e.Resize(40, 10, 0, 0); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot after resize: %v", err)
	}
	if snap.Cols != 40 || snap.Rows != 10 {
		t.Fatalf("after resize dims = %dx%d, want 40x10", snap.Cols, snap.Rows)
	}
	// Content survives a widen-compatible resize.
	if got := rowText(snap, 0); got != "hello" {
		t.Errorf("row 0 after resize = %q, want %q", got, "hello")
	}
}
