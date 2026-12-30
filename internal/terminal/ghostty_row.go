//go:build ghostty

package terminal

// Reading a row of the render state.
//
// go-libghostty reads a cell with a cgo call per question: is there a next one,
// what is its text, what is its style. The style call answers with a struct that
// leaves out what cats also draws or hides by (concealed, overlined, the kind and
// colour of an underline), and the call that has all of it allocates. Asking both
// for every cell would have made the busiest loop in cathost a third slower for
// attributes almost no cell has (N-110).
//
// So the loop over the cells is here, in C, and Go crosses over once per row:
//
//	 before   Go ─next─▶ C ─text─▶ C ─style─▶ C      × every cell
//	 now      Go ─────────── readRow ───────────▶ C  × 1
//	                         │ for each cell: text, colours, flags
//	                         ▼
//	             cells []C.cats_cell      text []byte
//	             ┌────┬────┬────┐         ┌───────────┐
//	             │end1│end5│end6│ ──────▶ │a🍏(4B)b   │   a cell's text is what
//	             └────┴────┴────┘         └───────────┘   lies up to its end
//
// Everything a cell can say is then as cheap as the first thing, so a style that is
// missing later is a line here and not another trip.
//
// This is the one place besides libghostty's own package that calls the engine's C
// API, and it calls only what vt/render.h declares. The row handle is ours, made and
// freed here; the binding fills it in through GetMulti, whose contract is to write to
// whatever the caller points it at.

/*
// Only the headers. The library itself is on the link line already, through the
// binding's own pkg-config line; asking for it here too makes ld warn about a
// duplicate on every build.
#cgo CFLAGS: -DGHOSTTY_STATIC -I${SRCDIR}/../../third_party/libghostty-vt/include
#include <stdlib.h>
#include <ghostty/vt.h>

// cats_cell is one cell, flat: no pointers, so Go may own the array.
typedef struct {
	uint32_t text_end;        // where its text ends in the row's; it starts where the last one's ends
	GhosttyColorRgb fg, bg;   // resolved through the palette; only with has_fg, has_bg
	uint32_t fg_number;       // the colour as the program gave it: palette index or 0xRRGGBB
	uint32_t underline_number;
	uint8_t underline_tag;    // GhosttyStyleColorTag: none, palette or rgb
	uint8_t underline;        // GHOSTTY_SGR_UNDERLINE_*
	bool has_fg, has_bg;
	bool bold, faint, italic, inverse, invisible, strikethrough, overline;
} cats_cell;

typedef struct {
	GhosttyResult result;
	uint16_t cells;  // how many were read
	size_t need;     // on GHOSTTY_OUT_OF_SPACE: the text buffer has to be at least this
} cats_row;

static uint32_t cats_color_number(GhosttyStyleColor c) {
	switch (c.tag) {
	case GHOSTTY_STYLE_COLOR_PALETTE:
		return c.value.palette;
	case GHOSTTY_STYLE_COLOR_RGB:
		return (uint32_t)c.value.rgb.r << 16 | (uint32_t)c.value.rgb.g << 8 | c.value.rgb.b;
	default:
		return 0;
	}
}

// cats_color reads one resolved colour. A cell without one answers INVALID_VALUE,
// which is a fact about the cell and not a failure.
static GhosttyResult cats_color(GhosttyRenderStateRowCells cells,
		GhosttyRenderStateRowCellsData which, GhosttyColorRgb *out, bool *has) {
	GhosttyResult r = ghostty_render_state_row_cells_get(cells, which, out);
	*has = r == GHOSTTY_SUCCESS;
	return r == GHOSTTY_INVALID_VALUE ? GHOSTTY_SUCCESS : r;
}

// cats_read_row reads up to cap cells of the row in *slot, and their text. It starts
// from the first cell each time, so a call that ran out of room can be repeated.
static cats_row cats_read_row(GhosttyRenderStateRowCells *slot,
		cats_cell *out, uint16_t cap, uint8_t *text, size_t text_cap) {
	GhosttyRenderStateRowCells cells = *slot;
	cats_row row = { .result = GHOSTTY_SUCCESS };
	size_t len = 0;

	// select() refuses a column past the end, which is how a row shorter than cap ends.
	for (uint16_t x = 0; x < cap && ghostty_render_state_row_cells_select(cells, x) == GHOSTTY_SUCCESS; x++) {
		cats_cell c = {0};

		GhosttyBuffer buf = { .ptr = text + len, .cap = text_cap - len, .len = 0 };
		row.result = ghostty_render_state_row_cells_get(cells,
			GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_GRAPHEMES_UTF8, &buf);
		if (row.result != GHOSTTY_SUCCESS) {
			row.need = len + buf.len;
			return row;
		}
		len += buf.len;
		c.text_end = (uint32_t)len;

		// Most cells have the default style, and nothing below but a background: one
		// erased with a colour set (\e[44m\e[K) holds it in the cell, with no style.
		bool styled = false;
		row.result = ghostty_render_state_row_cells_get(cells,
			GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_HAS_STYLING, &styled);
		if (row.result != GHOSTTY_SUCCESS) return row;
		if (styled) {
			GhosttyStyle s = GHOSTTY_INIT_SIZED(GhosttyStyle);
			row.result = ghostty_render_state_row_cells_get(cells,
				GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_STYLE, &s);
			if (row.result != GHOSTTY_SUCCESS) return row;
			c.bold = s.bold;
			c.faint = s.faint;
			c.italic = s.italic;
			c.inverse = s.inverse;
			c.invisible = s.invisible;
			c.strikethrough = s.strikethrough;
			c.overline = s.overline;
			c.underline = (uint8_t)s.underline;
			c.underline_tag = (uint8_t)s.underline_color.tag;
			c.underline_number = cats_color_number(s.underline_color);
			c.fg_number = cats_color_number(s.fg_color);
			row.result = cats_color(cells, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_FG_COLOR, &c.fg, &c.has_fg);
			if (row.result != GHOSTTY_SUCCESS) return row;
		}
		row.result = cats_color(cells, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_BG_COLOR, &c.bg, &c.has_bg);
		if (row.result != GHOSTTY_SUCCESS) return row;

		out[x] = c;
		row.cells = x + 1;
	}
	return row;
}
*/
import "C"

import (
	"fmt"
	"unsafe"

	libghostty "go.mitchellh.com/libghostty"
)

// rowReader reads rows of a render state. Its buffers are reused from row to row, so
// what readRow gives is good until the next call.
type rowReader struct {
	// slot holds the engine's handle for a row's cells. It is in C memory because
	// GetMulti hands the engine an array of the addresses to write to, and that
	// array may not hold the address of anything Go allocated.
	slot  *C.GhosttyRenderStateRowCells
	cells []C.cats_cell
	text  []byte
}

func newRowReader() (*rowReader, error) {
	slot := (*C.GhosttyRenderStateRowCells)(C.calloc(1, C.size_t(unsafe.Sizeof(C.GhosttyRenderStateRowCells(nil)))))
	if slot == nil {
		return nil, fmt.Errorf("out of memory")
	}
	if r := C.ghostty_render_state_row_cells_new(nil, slot); r != C.GHOSTTY_SUCCESS {
		C.free(unsafe.Pointer(slot))
		return nil, fmt.Errorf("libghostty result %d", int(r))
	}
	return &rowReader{slot: slot}, nil
}

func (r *rowReader) Close() {
	C.ghostty_render_state_row_cells_free(*r.slot)
	C.free(unsafe.Pointer(r.slot))
}

// rowKeys is what GetMulti is asked for: the cells of the iterator's row, into slot.
var rowKeys = []libghostty.RenderStateRowData{libghostty.RenderStateRowDataCells}

// readRow reads the row ri is on, up to cols cells.
func (r *rowReader) readRow(ri *libghostty.RenderStateRowIterator, cols uint16) error {
	if err := ri.GetMulti(rowKeys, []unsafe.Pointer{unsafe.Pointer(r.slot)}); err != nil {
		return err
	}
	if cap(r.cells) < int(cols) {
		r.cells = make([]C.cats_cell, cols)
	}
	r.cells = r.cells[:cols]
	if len(r.text) == 0 {
		// Room for a row of ASCII, and then some. Other text grows it, once.
		r.text = make([]byte, max(256, 2*int(cols)))
	}
	for cols > 0 {
		got := C.cats_read_row(r.slot, &r.cells[0], C.uint16_t(cols),
			(*C.uint8_t)(unsafe.Pointer(&r.text[0])), C.size_t(len(r.text)))
		switch {
		case got.result == C.GHOSTTY_SUCCESS:
			r.cells = r.cells[:got.cells]
			return nil
		case got.result == C.GHOSTTY_OUT_OF_SPACE && int(got.need) > len(r.text):
			// need covers the cells up to the one that didn't fit. Doubling as well
			// keeps a row of emoji from coming back here for each of them.
			r.text = make([]byte, max(int(got.need), 2*len(r.text)))
		default:
			return fmt.Errorf("libghostty result %d", int(got.result))
		}
	}
	return nil
}

// cell is cell x of the row as a Cell. The colours that are palette entries in the
// terminal are resolved here: the foreground and background by the engine, and the
// underline's (SGR 58:5:n) from palette, so that nothing past the emulator needs
// one. A later OSC 4 that changes the palette marks the screen dirty in libghostty,
// so a row cached with the old colour is read again.
//
// fgNumber and ulNumber are those two colours as the program gave them, which is
// how an image placeholder spells its picture's number (see placeholder).
func (r *rowReader) cell(x int, palette *libghostty.Palette) (c Cell, fgNumber, ulNumber uint32) {
	s := &r.cells[x]
	start := 0
	if x > 0 {
		start = int(r.cells[x-1].text_end)
	}
	c = Cell{
		Rune:          string(r.text[start:s.text_end]),
		Bold:          bool(s.bold),
		Faint:         bool(s.faint),
		Italic:        bool(s.italic),
		Inverse:       bool(s.inverse),
		Invisible:     bool(s.invisible),
		Strikethrough: bool(s.strikethrough),
		Overline:      bool(s.overline),
	}
	if s.has_fg {
		c.Fg = &Color{R: uint8(s.fg.r), G: uint8(s.fg.g), B: uint8(s.fg.b)}
	}
	if s.has_bg {
		c.Bg = &Color{R: uint8(s.bg.r), G: uint8(s.bg.g), B: uint8(s.bg.b)}
	}
	n := uint32(s.underline_number)
	if s.underline != C.GHOSTTY_SGR_UNDERLINE_NONE {
		c.Underline = true
		c.UnderlineStyle = toUnderlineStyle(int(s.underline))
		switch s.underline_tag {
		case C.GHOSTTY_STYLE_COLOR_PALETTE:
			col := toColor(palette[uint8(n)])
			c.UnderlineColor = &col
		case C.GHOSTTY_STYLE_COLOR_RGB:
			c.UnderlineColor = &Color{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n)}
		}
	}
	return c, uint32(s.fg_number), n
}
