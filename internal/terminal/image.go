package terminal

import (
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"strings"
	"unicode/utf8"
)

// Kitty graphics: pictures a program puts on the grid.
//
// A Snapshot says WHERE pictures are and which ones, never what is in them. The
// pixels are read separately (Emulator.Image), because they are many times the
// size of the grid and change far less often than it does: a picture that
// scrolls is a new list of placements on every frame and the same pixels
// throughout.

// ImagePlacement is one picture, or part of one, as it lies on the viewport.
// Comparable on purpose: two equal lists are the same screen.
type ImagePlacement struct {
	// ID is the program's own number for the image. Pixels sent again under
	// the same number replace the old ones, so ID says "the same picture, next
	// frame" where Key says "these exact pixels".
	ID uint32
	// Key names the pixels, by content: it is what Emulator.Image takes, and a
	// picture sent twice has one key. See ghosttyEmulator.imageKey.
	Key string

	// X, Y, W, H is where it goes, in cells from the viewport's top left. Cells
	// and not pixels, because only whoever draws the grid knows how big a cell
	// is there. Fractions are normal (a picture need not end on a cell border),
	// and X and Y can be negative and W and H reach past the grid.
	X, Y, W, H float64

	// SrcX, SrcY, SrcW, SrcH is the part of the image to show there, in image
	// pixels. All zero means the whole image, the usual case.
	SrcX, SrcY, SrcW, SrcH float64

	// Z is the stacking order. Below 0 is under the text, and below
	// ImageZUnderCells is under the cells' backgrounds as well.
	Z int32
}

// ImageZUnderCells: a picture with a Z below this is drawn before the cells'
// backgrounds. The value is the protocol's.
const ImageZUnderCells = math.MinInt32 / 2

// maxImagePlacements is the most placements a snapshot lists. A screen of
// placeholder cells can hold one per cell, each to be sent, stored and drawn on
// every frame, and no real screen comes near this.
const maxImagePlacements = 1024

// ImageFormat is how an Image's pixels are laid out.
type ImageFormat uint8

const (
	ImageRGB ImageFormat = iota
	ImageRGBA
	ImageGray
	ImageGrayAlpha
)

func (f ImageFormat) bytesPerPixel() int {
	switch f {
	case ImageRGB:
		return 3
	case ImageRGBA:
		return 4
	case ImageGrayAlpha:
		return 2
	default:
		return 1
	}
}

// Image is a copy of an image's pixels, row by row with no padding. Alpha is
// straight, not premultiplied.
type Image struct {
	Width, Height int
	Format        ImageFormat
	Pix           []byte
}

// EncodePNG writes the image as a PNG, the form it travels to the browser in.
//
// Tuned for speed: the daemon and the page are usually on one machine, where
// encoding is most of the wait, and the picture is thrown away after it is
// decoded once.
func (m *Image) EncodePNG(w io.Writer) error {
	n := m.Width * m.Height
	if m.Width <= 0 || m.Height <= 0 || len(m.Pix) != n*m.Format.bytesPerPixel() {
		return fmt.Errorf("terminal: image is %dx%d but has %d bytes", m.Width, m.Height, len(m.Pix))
	}
	rect := image.Rect(0, 0, m.Width, m.Height)
	var img image.Image
	switch m.Format {
	case ImageGray:
		img = &image.Gray{Pix: m.Pix, Stride: m.Width, Rect: rect}
	case ImageRGBA:
		img = &image.NRGBA{Pix: m.Pix, Stride: m.Width * 4, Rect: rect}
	default:
		// The PNG encoder has no fast path for the other two, and drops an
		// alpha channel that is opaque throughout, so widening costs nothing in
		// the result.
		pix := make([]byte, n*4)
		for i := range n {
			d := pix[i*4 : i*4+4 : i*4+4]
			if m.Format == ImageRGB {
				s := m.Pix[i*3 : i*3+3 : i*3+3]
				d[0], d[1], d[2], d[3] = s[0], s[1], s[2], 0xff
			} else {
				g := m.Pix[i*2]
				d[0], d[1], d[2], d[3] = g, g, g, m.Pix[i*2+1]
			}
		}
		img = &image.NRGBA{Pix: pix, Stride: m.Width * 4, Rect: rect}
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return enc.Encode(w, img)
}

// ---- Unicode placeholders --------------------------------------------------
//
// The second way to put an image on the grid. Instead of asking the terminal to
// draw it at the cursor, the program makes a VIRTUAL placement, which says only
// "image 7, scaled to 10 columns by 4 rows", and then prints text: a cell
// holding U+10EEEE shows one cell's worth of that image. Which image is in the
// cell's foreground colour, which placement in its underline colour, and which
// part in combining marks after the character.
//
// It exists for programs that own the screen through a library, or run inside
// something that redraws it (an editor, tmux): the picture moves, scrolls and
// gets covered exactly as the text it is made of does.
//
//	cell:  U+10EEEE  + mark(row) + mark(col) + mark(id >> 24)
//	fg:    the image id's low 24 bits (an RGB colour, or a palette index)
//	ul:    the placement id, or none
//
// Marks may be left out, in which case the cell carries on from the one to its
// left. So cells are read left to right into runs, and runs that line up are
// stacked into blocks before they become placements:
//
//	▨▨▨▨   row 0, columns 0-3  ┐
//	▨▨▨▨   row 1, columns 0-3  ├ one block, one ImagePlacement
//	▨▨▨▨   row 2, columns 0-3  ┘
//
// One draw instead of three is not only cheaper. Neighbouring strips of a
// scaled image, each drawn on its own, have a visible seam where they meet.

// placeholderPrefix is U+10EEEE in UTF-8.
const placeholderPrefix = "\U0010EEEE"

// placeholderZ is the layer a placeholder's image is drawn in: under the text
// and over the cell backgrounds, as in Ghostty.
const placeholderZ = -1

// placeholderCell is what one cell says. A field the cell leaves out is -1, or
// 0 for the placement, where 0 means "any" to the protocol as well.
type placeholderCell struct {
	idLow     uint32
	idHigh    int
	placement uint32
	row, col  int
}

// parsePlaceholder reads a cell's text; ok is false when it isn't a
// placeholder. idLow and placement come from the cell's colours. Marks that
// aren't in the table count as left out, as they do in Kitty and Ghostty.
func parsePlaceholder(text string, idLow, placement uint32) (placeholderCell, bool) {
	marks, ok := strings.CutPrefix(text, placeholderPrefix)
	if !ok {
		return placeholderCell{}, false
	}
	c := placeholderCell{idLow: idLow, idHigh: -1, placement: placement, row: -1, col: -1}
	for i, field := range []*int{&c.row, &c.col, &c.idHigh} {
		if marks == "" {
			break
		}
		r, size := utf8.DecodeRuneInString(marks)
		marks = marks[size:]
		if n := diacriticIndex(r); n >= 0 && (i < 2 || n <= 0xff) {
			*field = n
		}
	}
	return c, true
}

// placeholderRun is a stretch of one row's cells that show consecutive columns
// of one row of an image.
type placeholderRun struct {
	cell  placeholderCell // the first cell, with row and col filled in
	x     int             // its viewport column
	width int             // in cells
}

func (r *placeholderRun) imageID() uint32 {
	return r.cell.idLow | uint32(max(r.cell.idHigh, 0))<<24
}

// appendPlaceholder adds the cell at column x to a row's runs: to the last run
// if it carries on from it, else as the start of a new one.
func appendPlaceholder(runs []placeholderRun, x int, c placeholderCell) []placeholderRun {
	if n := len(runs); n > 0 {
		last := &runs[n-1]
		if last.x+last.width == x &&
			c.idLow == last.cell.idLow && c.placement == last.cell.placement &&
			(c.row < 0 || c.row == last.cell.row) &&
			(c.col < 0 || c.col == last.cell.col+last.width) &&
			(c.idHigh < 0 || c.idHigh == last.cell.idHigh) {
			last.width++
			return runs
		}
	}
	c.row, c.col = max(c.row, 0), max(c.col, 0)
	return append(runs, placeholderRun{cell: c, x: x, width: 1})
}

// placeholderBlock is runs stacked on consecutive viewport rows that show
// consecutive rows of the same image.
type placeholderBlock struct {
	placeholderRun     // the top run
	y              int // its viewport row
	height         int // in cells
}

// stackPlaceholders joins each row's runs into blocks. rows[y] is viewport row
// y's runs, in column order.
//
// A run can only extend a block that ends on the row above and starts at the
// same column, and both lists are in column order, so one pass over the pair
// finds every match.
func stackPlaceholders(rows [][]placeholderRun) []placeholderBlock {
	var blocks []placeholderBlock
	var above, here []int // indexes into blocks, by column
	for y, runs := range rows {
		here = here[:0]
		i := 0
		for _, r := range runs {
			for i < len(above) && blocks[above[i]].x < r.x {
				i++
			}
			if i < len(above) {
				b := &blocks[above[i]]
				want := b.cell
				want.row += b.height
				// The high byte is compared as an id, since "left out" and an
				// explicit 0 are the same image.
				got := r.cell
				got.idHigh, want.idHigh = 0, 0
				if b.x == r.x && b.width == r.width && got == want && b.imageID() == r.imageID() {
					b.height++
					here = append(here, above[i])
					continue
				}
			}
			blocks = append(blocks, placeholderBlock{placeholderRun: r, y: y, height: 1})
			here = append(here, len(blocks)-1)
		}
		above, here = here, above
	}
	return blocks
}

// place works out what part of an imgW×imgH image a block shows, and where. The
// image is scaled to fit a cols×rows grid of cells, keeping its shape and
// centred in what is left over, and the block is a window onto that grid:
//
//	   the placement's grid            the block, on screen
//	┌──────────────────────┐
//	│······················│  ← no image here
//	│▒▒▒▒▒▒▒┏━━━━━━━┓▒▒▒▒▒▒│           ┏━━━━━━━┓
//	│▒▒▒▒▒▒▒┃▒▒▒▒▒▒▒┃▒▒▒▒▒▒│    ──▶    ┃▒▒▒▒▒▒▒┃
//	│·······┗━━━━━━━┛······│           ┗━━━━━━━┛  bottom row stays empty
//	└──────────────────────┘
//
// ok is false for a block that shows no part of the image. cols or rows of 0
// means as many as the image needs at its own size.
func (b *placeholderBlock) place(imgW, imgH, cols, rows, cellW, cellH uint32) (ImagePlacement, bool) {
	if imgW == 0 || imgH == 0 || cellW == 0 || cellH == 0 {
		return ImagePlacement{}, false
	}
	if cols == 0 {
		cols = (imgW + cellW - 1) / cellW
	}
	if rows == 0 {
		rows = (imgH + cellH - 1) / cellH
	}
	iw, ih, cw, ch := float64(imgW), float64(imgH), float64(cellW), float64(cellH)
	gridW, gridH := float64(cols)*cw, float64(rows)*ch
	scale := min(gridW/iw, gridH/ih)
	left, top := (gridW-iw*scale)/2, (gridH-ih*scale)/2

	// The block and the image, both in pixels of the placement's grid.
	bx, by := float64(b.cell.col)*cw, float64(b.cell.row)*ch
	x0, x1 := max(bx, left), min(bx+float64(b.width)*cw, left+iw*scale)
	y0, y1 := max(by, top), min(by+float64(b.height)*ch, top+ih*scale)
	// Less than a hundredth of a pixel is rounding, not picture.
	if x1-x0 < 0.01 || y1-y0 < 0.01 {
		return ImagePlacement{}, false
	}
	p := ImagePlacement{
		ID: b.imageID(),
		X:  round(float64(b.x) + (x0-bx)/cw), Y: round(float64(b.y) + (y0-by)/ch),
		W: round((x1 - x0) / cw), H: round((y1 - y0) / ch),
		SrcX: round((x0 - left) / scale), SrcY: round((y0 - top) / scale),
		SrcW: round((x1 - x0) / scale), SrcH: round((y1 - y0) / scale),
		Z: placeholderZ,
	}
	p.wholeSource(imgW, imgH)
	return p, true
}

// wholeSource clears a source rect that covers the entire image, so that there
// is one way to say it and the common case is the short one.
func (p *ImagePlacement) wholeSource(imgW, imgH uint32) {
	if p.SrcX == 0 && p.SrcY == 0 && p.SrcW == float64(imgW) && p.SrcH == float64(imgH) {
		p.SrcW, p.SrcH = 0, 0
	}
}

// round drops the digits past a ten-thousandth of a cell or pixel. They can't be
// seen, they are most of a float's length as JSON, and without them the same
// geometry reached two ways compares equal.
func round(v float64) float64 { return math.Round(v*1e4) / 1e4 }
