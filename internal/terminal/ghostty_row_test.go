//go:build ghostty

package terminal

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	libghostty "go.mitchellh.com/libghostty"
)

// The row reader is cats' own loop over the engine's cells. The binding has one too,
// a call at a time, and whatever is on the screen the two have to agree on it.
//
// The binding's answer is put together from its two style reads: StyleInto for the
// resolved colours, Style for what StyleInto leaves out.
func TestRowReaderMatchesTheBinding(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	e, err := New(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	g := e.(*ghosttyEmulator)
	rc, err := libghostty.NewRenderStateRowCells()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()

	texts := []string{"a", "word ", " ", "界", "🍏", "é", "e\u0301\u0302\u0323", "👨‍👩‍👧‍👦", "\r\n", "\t", "x\x1b[K", "\x1b[2J"}
	sgrs := []string{"0", "1", "2", "3", "4", "4:2", "4:3", "4:4", "4:5", "5", "7", "8", "9", "53", "22", "24", "25", "27", "28", "29", "55",
		"31", "97", "44", "103", "38;5;200", "48;5;17", "38;2;1;2;3", "48;2;4;5;6", "58:5:9", "58:2::7:8:9", "59", "39", "49"}
	seen := map[string]int{} // how many cells had each thing, so that the walk can't pass by drawing nothing
	for step := range 400 {
		for range 1 + rng.Intn(12) {
			s := fmt.Sprintf("\x1b[%sm%s", sgrs[rng.Intn(len(sgrs))], texts[rng.Intn(len(texts))])
			if rng.Intn(6) == 0 {
				s = fmt.Sprintf("\x1b[%d;%dH", 1+rng.Intn(10), 1+rng.Intn(40)) + s
			}
			if _, err := e.Write([]byte(s)); err != nil {
				t.Fatal(err)
			}
		}
		g.lastRows = nil // every row is read, not taken from the last snapshot
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}

		if err := g.rs.RowIterator(g.ri); err != nil {
			t.Fatal(err)
		}
		colors, err := g.rs.Colors()
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; g.ri.Next(); y++ {
			if err := g.ri.Cells(rc); err != nil {
				t.Fatal(err)
			}
			x := 0
			for ; rc.Next(); x++ {
				want := bindingCell(t, rc, &colors.Palette)
				got := snap.At(uint16(x), uint16(y))
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("step %d, row %d column %d:\n got %+v\nwant %+v", step, y, x, got, want)
				}
				for name, is := range map[string]bool{"invisible": got.Invisible, "overline": got.Overline,
					"underline colour": got.UnderlineColor != nil, "long cluster": len(got.Rune) > 8,
					"background only": got.Rune == "" && got.Bg != nil} {
					if is {
						seen[name]++
					}
				}
			}
			if x != len(snap.Cells[y]) {
				t.Fatalf("step %d, row %d: %d cells, the binding reads %d", step, y, len(snap.Cells[y]), x)
			}
		}
	}
	for _, name := range []string{"invisible", "overline", "underline colour", "long cluster", "background only"} {
		if seen[name] < 50 {
			t.Errorf("the walk drew only %d cells with %s", seen[name], name)
		}
	}
}

// bindingCell reads the cell rc is on through go-libghostty's own getters.
func bindingCell(t *testing.T, rc *libghostty.RenderStateRowCells, palette *libghostty.Palette) Cell {
	t.Helper()
	text, err := rc.AppendGraphemes(nil)
	if err != nil {
		t.Fatal(err)
	}
	var s libghostty.RenderCellStyle
	if err := rc.StyleInto(&s); err != nil {
		t.Fatal(err)
	}
	st, err := rc.Style()
	if err != nil {
		t.Fatal(err)
	}
	c := Cell{Rune: string(text), Bold: s.Bold, Faint: s.Faint, Italic: s.Italic, Underline: s.Underline,
		Strikethrough: s.Strikethrough, Inverse: s.Inverse, Invisible: st.Invisible(), Overline: st.Overline()}
	if s.HasForeground {
		c.Fg = &Color{s.Foreground.R, s.Foreground.G, s.Foreground.B}
	}
	if s.HasBackground {
		c.Bg = &Color{s.Background.R, s.Background.G, s.Background.B}
	}
	if s.Underline {
		c.UnderlineStyle = toUnderlineStyle(st.Underline())
		switch uc := st.UnderlineColor(); uc.Tag {
		case libghostty.StyleColorPalette:
			col := toColor(palette[uc.Palette])
			c.UnderlineColor = &col
		case libghostty.StyleColorRGB:
			col := toColor(uc.RGB)
			c.UnderlineColor = &col
		}
	}
	return c
}

// Concealed text keeps its text and says it is concealed, and a line over the text
// is its own attribute. Each ends at its own reset (SGR 28, SGR 55).
func TestInvisibleAndOverline(t *testing.T) {
	_, snap := newEmu(t, 10, 1, "\x1b[8mA\x1b[28mB\x1b[53mC\x1b[55mD\x1b[8;53;4m界")
	for x, want := range []Cell{
		{Rune: "A", Invisible: true}, {Rune: "B"}, {Rune: "C", Overline: true}, {Rune: "D"},
		{Rune: "界", Invisible: true, Overline: true, Underline: true},
		{Invisible: true, Overline: true, Underline: true}, // its spacer
	} {
		if got := snap.At(uint16(x), 0); !reflect.DeepEqual(got, want) {
			t.Errorf("column %d: %+v, want %+v", x, got, want)
		}
	}
}

// A row's text may be far longer than the row is wide. The reader's buffer starts
// at a size for plain text, so this row does not fit it, more than once over.
func TestRowReaderGrowsItsText(t *testing.T) {
	const cluster = "e\u0301\u0302\u0323\u0304\u0305\u0306\u0307\u0308" // 17 bytes, one column
	e, snap := newEmu(t, 80, 2, strings.Repeat(cluster, 80)+"after")
	for x := range uint16(80) {
		if got := snap.At(x, 0).Rune; got != cluster {
			t.Fatalf("column %d is %q, want %q", x, got, cluster)
		}
	}
	if got := rowText(snap, 1); !strings.HasPrefix(got, "after") {
		t.Errorf("the row after it reads %q", got)
	}
	if n := len(e.rr.text); n < 80*len(cluster) {
		t.Errorf("the buffer is %d bytes, so this row never tested its growth", n)
	}
}
