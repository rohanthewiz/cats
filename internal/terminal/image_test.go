package terminal

import (
	"bytes"
	"image/png"
	"testing"
)

// marks builds a placeholder cell's text from its row, column and high id byte;
// -1 ends the list.
func marks(nums ...int) string {
	s := placeholderPrefix
	for _, n := range nums {
		if n < 0 {
			break
		}
		s += string(placeholderDiacritics[n])
	}
	return s
}

func TestParsePlaceholder(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		ok   bool
		want placeholderCell
	}{
		{"text", "x", false, placeholderCell{}},
		{"blank", "", false, placeholderCell{}},
		{"bare", marks(), true, placeholderCell{7, -1, 3, -1, -1}},
		{"row", marks(2), true, placeholderCell{7, -1, 3, 2, -1}},
		{"row and column", marks(2, 296), true, placeholderCell{7, -1, 3, 2, 296}},
		{"high byte", marks(0, 1, 42), true, placeholderCell{7, 42, 3, 0, 1}},
		{"high byte past a byte", marks(0, 1, 256), true, placeholderCell{7, -1, 3, 0, 1}},
		// U+0301 is a combining mark, but not one that counts.
		{"unknown mark keeps its place", marks() + "\u0301" + marks(5)[len(placeholderPrefix):], true,
			placeholderCell{7, -1, 3, -1, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parsePlaceholder(tc.text, 7, 3)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("got %+v %v, want %+v %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// row turns cells into a row's runs, the first at column x. "" is a cell with
// something else in it.
func placeholderRow(x int, cells ...string) []placeholderRun {
	var runs []placeholderRun
	for i, text := range cells {
		if c, ok := parsePlaceholder(text, 7, 0); ok {
			runs = appendPlaceholder(runs, x+i, c)
		}
	}
	return runs
}

func TestPlaceholdersJoinIntoBlocks(t *testing.T) {
	type block struct{ x, y, col, row, w, h int }
	for _, tc := range []struct {
		name string
		rows [][]placeholderRun
		want []block
	}{
		{"every cell marked", [][]placeholderRun{
			placeholderRow(2, marks(0, 0), marks(0, 1), marks(0, 2)),
			placeholderRow(2, marks(1, 0), marks(1, 1), marks(1, 2)),
		}, []block{{2, 0, 0, 0, 3, 2}}},
		{"only the first cell marked", [][]placeholderRun{
			placeholderRow(0, marks(0), marks(), marks()),
			placeholderRow(0, marks(1), marks(), marks()),
		}, []block{{0, 0, 0, 0, 3, 2}}},
		{"an explicit zero high byte is the same image", [][]placeholderRun{
			placeholderRow(0, marks(0, 0)),
			placeholderRow(0, marks(1, 0, 0)),
		}, []block{{0, 0, 0, 0, 1, 2}}},
		{"text in the middle splits the row", [][]placeholderRun{
			placeholderRow(0, marks(0, 0), "x", marks(0, 2)),
		}, []block{{0, 0, 0, 0, 1, 1}, {2, 0, 2, 0, 1, 1}}},
		{"a cell out of order starts again", [][]placeholderRun{
			placeholderRow(0, marks(0, 0), marks(0, 1), marks(0, 0)),
		}, []block{{0, 0, 0, 0, 2, 1}, {2, 0, 0, 0, 1, 1}}},
		{"a row repeated is not the next row", [][]placeholderRun{
			placeholderRow(0, marks(3, 0)),
			placeholderRow(0, marks(3, 0)),
		}, []block{{0, 0, 0, 3, 1, 1}, {0, 1, 0, 3, 1, 1}}},
		{"a gap between rows", [][]placeholderRun{
			placeholderRow(0, marks(0, 0)), nil, placeholderRow(0, marks(2, 0)),
		}, []block{{0, 0, 0, 0, 1, 1}, {0, 2, 0, 2, 1, 1}}},
		{"two images side by side", [][]placeholderRun{
			placeholderRow(0, marks(0, 0), marks(0, 1), "", marks(0, 0)),
			placeholderRow(0, marks(1, 0), marks(1, 1), "", marks(1, 0)),
		}, []block{{0, 0, 0, 0, 2, 2}, {3, 0, 0, 0, 1, 2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []block
			for _, b := range stackPlaceholders(tc.rows) {
				got = append(got, block{b.x, b.y, b.cell.col, b.cell.row, b.width, b.height})
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("block %d: got %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestPlaceholderBlockGeometry(t *testing.T) {
	block := func(col, row, w, h int) placeholderBlock {
		return placeholderBlock{height: h, y: 5, placeholderRun: placeholderRun{
			x: 10, width: w, cell: placeholderCell{idLow: 7, idHigh: -1, col: col, row: row}}}
	}
	// Cells of 10×20 pixels throughout.
	for _, tc := range []struct {
		name                   string
		b                      placeholderBlock
		imgW, imgH, cols, rows uint32
		want                   ImagePlacement // without ID and Z
		none                   bool
	}{
		{name: "exact fit", b: block(0, 0, 4, 2), imgW: 80, imgH: 80, cols: 4, rows: 2,
			want: ImagePlacement{X: 10, Y: 5, W: 4, H: 2}},
		{name: "one cell of it", b: block(1, 1, 1, 1), imgW: 80, imgH: 80, cols: 4, rows: 2,
			want: ImagePlacement{X: 10, Y: 5, W: 1, H: 1, SrcX: 20, SrcY: 40, SrcW: 20, SrcH: 40}},
		// 40×40 pixels of grid, an image twice as wide as tall: 40×20, with 10
		// pixels (half a row) empty above and below.
		{name: "wide image is centred down", b: block(0, 0, 4, 2), imgW: 100, imgH: 50, cols: 4, rows: 2,
			want: ImagePlacement{X: 10, Y: 5.5, W: 4, H: 1}},
		{name: "tall image is centred across", b: block(0, 0, 4, 2), imgW: 50, imgH: 100, cols: 4, rows: 2,
			want: ImagePlacement{X: 11, Y: 5, W: 2, H: 2}},
		{name: "a cell in the empty margin", b: block(0, 0, 1, 1), imgW: 50, imgH: 100, cols: 4, rows: 2, none: true},
		{name: "a cell past the grid", b: block(9, 0, 1, 1), imgW: 80, imgH: 80, cols: 4, rows: 2, none: true},
		{name: "size from the image", b: block(0, 0, 3, 1), imgW: 30, imgH: 20,
			want: ImagePlacement{X: 10, Y: 5, W: 3, H: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.b.place(tc.imgW, tc.imgH, tc.cols, tc.rows, 10, 20)
			if ok == tc.none {
				t.Fatalf("shown = %v", ok)
			}
			if tc.none {
				return
			}
			tc.want.ID, tc.want.Z = 7, placeholderZ
			if got != tc.want {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestImageEncodePNG(t *testing.T) {
	for _, tc := range []struct {
		name string
		img  Image
		want [4]uint8 // the second pixel, straight alpha
	}{
		{"rgb", Image{2, 1, ImageRGB, []byte{1, 2, 3, 40, 50, 60}}, [4]uint8{40, 50, 60, 255}},
		{"rgba", Image{2, 1, ImageRGBA, []byte{1, 2, 3, 4, 40, 50, 60, 255}}, [4]uint8{40, 50, 60, 255}},
		{"gray", Image{2, 1, ImageGray, []byte{9, 70}}, [4]uint8{70, 70, 70, 255}},
		{"gray alpha", Image{2, 1, ImageGrayAlpha, []byte{9, 0, 70, 255}}, [4]uint8{70, 70, 70, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := tc.img.EncodePNG(&b); err != nil {
				t.Fatal(err)
			}
			got, err := png.Decode(&b)
			if err != nil {
				t.Fatal(err)
			}
			r, g, bl, a := got.At(1, 0).RGBA()
			if c := [4]uint8{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), uint8(a >> 8)}; c != tc.want {
				t.Fatalf("got %v, want %v", c, tc.want)
			}
		})
	}
	bad := Image{2, 2, ImageRGB, []byte{1, 2, 3}}
	if err := bad.EncodePNG(&bytes.Buffer{}); err == nil {
		t.Fatal("encoded an image with too few pixels")
	}
}
