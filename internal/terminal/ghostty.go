//go:build ghostty

// This file implements Emulator on top of go-libghostty. It only builds with
// `-tags ghostty` and requires libghostty-vt on PKG_CONFIG_PATH.
//
// go-libghostty is pinned in go.mod (v0.0.0-20260528200934-790a3ff6e9f6,
// commit 790a3ff6e9f6) and makes no API-stability promise yet, so all of its
// surface is confined to this file behind the Emulator interface.
package terminal

import (
	"fmt"

	libghostty "go.mitchellh.com/libghostty"
)

// Default cell pixel size, for a terminal whose client hasn't said. The cell
// grid we read back is independent of it; it matters for what is measured in
// pixels: Kitty graphics, and the size reports programs scale them by.
const (
	defaultCellWidthPx  = 8
	defaultCellHeightPx = 16

	// maxCellPx is the most a client may say a cell measures, far above any
	// real font. It keeps the pixel arithmetic in the engine, which is done in
	// 32 bits, away from its limits.
	maxCellPx = 512

	// maxScrollbackBytes is how much memory one pane's history may take.
	// libghostty defaults to 0 (no scrollback), so the Host must opt in for the
	// orchestrator's scrollback to work.
	//
	// BYTES, although WithMaxScrollback and vt/terminal.h both call it a number
	// of lines: the value reaches PageList.init unconverted, as its max_size.
	// This was 10000 for a long time, meant as lines, and the engine raised it to
	// the least it can run with (two pages), so a pane kept a few hundred rows.
	//
	// What the budget buys depends on the width, because a row is stored at the
	// pane's full width however short its text. Measured with coloured log lines,
	// 50 rows on screen:
	//
	//	 columns   rows kept   (at 10000)
	//	      80        6139          901
	//	     107        4655          722
	//	     215        2315          353
	//
	// Why 7 MB:
	//   - It is a memory decision, and per pane. A pane whose history is full
	//     costs about 6.5 MB of resident memory (1.3 MB before). Pages are
	//     allocated as history grows, so a quiet pane costs what it did, and a
	//     full-screen agent stays small as well: the alternate screen keeps no
	//     history. Ghostty itself ships with 10 MB (its scrollback-limit); cats
	//     keeps many more terminals open at once, so it takes less for each.
	//   - It holds the 2000 lines persistence.history_lines asks for by default
	//     in a pane up to about 240 columns wide.
	//   - It keeps a plain-text read of the whole buffer inside one reply
	//     (orchestration's maxTextReply, just under 6 MiB). 7 MB holds about
	//     500,000 cells at any width, and a cell is at most 6 bytes as JSON ("<"
	//     is sent as \u003c), so the worst case is about 2.9 MiB. Find in a pane
	//     needs that: it matches rows of the text to rows of the buffer by
	//     counting from the top, so a read cut short to fit would put every match
	//     on the wrong row. That holds up to about 14 MB; past it, find needs
	//     another way to line up. A read with colours has no such bound, and is
	//     cut to fit (orchestration/textreply.go).
	//
	// It is fixed when the terminal is created: the engine has no call to change
	// it later, so a new value reaches only panes made by a cathost built with it.
	maxScrollbackBytes = 7_000_000
)

type ghosttyEmulator struct {
	term *libghostty.Terminal

	// Reusable render-state scratch, to avoid per-snapshot allocation.
	rs *libghostty.RenderState
	ri *libghostty.RenderStateRowIterator
	rc *libghostty.RenderStateRowCells
	pi *libghostty.KittyGraphicsPlacementIterator

	// The terminal's size as last set, for size reports and for turning image
	// pixels into cells. Kept here because a report is asked for from inside a
	// Write, where calling back into the terminal for it would be reentrant.
	cols, rows   uint16
	cellW, cellH uint32

	// imageMetas is what the last snapshot found out about the images on it, by
	// generation (see imageMeta).
	imageMetas map[uint64]imageMeta

	// The rows of the last snapshot, reused for rows libghostty reports
	// clean (see Snapshot). lastLinks[y] records whether row y carries an
	// OSC 8 link, since a reused row skips the check that finds out.
	// lastRuns[y] is row y's image placeholders, kept for the same reason.
	// lastScroll and lastCols are what the cache was taken at: a viewport that
	// moved or a width that changed invalidates it outright.
	lastRows   [][]Cell
	lastLinks  []bool
	lastRuns   [][]placeholderRun
	lastCols   uint16
	lastScroll ScrollMetrics
}

// options is what New builds a terminal from: libghostty's own, and ours.
type options struct {
	term         []libghostty.TerminalOption
	cellW, cellH uint32
}

// Option configures a new Emulator.
type Option func(*options)

// WithCellPixels sets the size of a cell in pixels (see Emulator.Resize). 0
// keeps the default.
func WithCellPixels(w, h uint32) Option {
	return func(o *options) { o.cellW, o.cellH = w, h }
}

// WithWritePTY registers a callback the terminal invokes when it needs to write
// bytes back to the PTY (e.g. responses to device-attribute / cursor-position
// queries). The Host wires this to the pane's PTY master so query responses are
// handled entirely within Go.
func WithWritePTY(fn func(data []byte)) Option {
	return func(opts *options) {
		opts.term = append(opts.term, libghostty.WithWritePty(func(_ *libghostty.Terminal, data []byte) {
			// Copy: the slice is only valid for the duration of the callback.
			fn(append([]byte(nil), data...))
		}))
	}
}

// New creates a go-libghostty-backed Emulator of the given cell dimensions.
func New(cols, rows uint16, opts ...Option) (Emulator, error) {
	if err := installPNGDecoder(); err != nil {
		return nil, fmt.Errorf("terminal: png decoder: %w", err)
	}
	e := &ghosttyEmulator{cellW: defaultCellWidthPx, cellH: defaultCellHeightPx}
	o := options{term: []libghostty.TerminalOption{
		libghostty.WithSize(cols, rows),
		libghostty.WithMaxScrollback(maxScrollbackBytes),
		// CSI 14/16/18 t. A program with a picture to show asks this way when it
		// can't ask the PTY (over ssh, mostly), and gives up when nobody answers.
		libghostty.WithSizeReport(func(*libghostty.Terminal) (libghostty.SizeReportSize, bool) {
			return libghostty.SizeReportSize{Rows: e.rows, Columns: e.cols,
				CellWidth: e.cellW, CellHeight: e.cellH}, true
		}),
	}}
	for _, opt := range opts {
		opt(&o)
	}
	term, err := libghostty.NewTerminal(o.term...)
	if err != nil {
		return nil, fmt.Errorf("terminal: new: %w", err)
	}
	e.term = term
	if err := setupImages(term); err != nil {
		term.Close()
		return nil, fmt.Errorf("terminal: images: %w", err)
	}
	// The engine takes no pixel size when it is created, and with none every
	// picture would be zero cells tall.
	if err := e.Resize(cols, rows, o.cellW, o.cellH); err != nil {
		term.Close()
		return nil, err
	}

	rs, err := libghostty.NewRenderState()
	if err != nil {
		term.Close()
		return nil, fmt.Errorf("terminal: render state: %w", err)
	}
	ri, err := libghostty.NewRenderStateRowIterator()
	if err != nil {
		rs.Close()
		term.Close()
		return nil, fmt.Errorf("terminal: row iterator: %w", err)
	}
	rc, err := libghostty.NewRenderStateRowCells()
	if err != nil {
		ri.Close()
		rs.Close()
		term.Close()
		return nil, fmt.Errorf("terminal: row cells: %w", err)
	}
	pi, err := libghostty.NewKittyGraphicsPlacementIterator()
	if err != nil {
		rc.Close()
		ri.Close()
		rs.Close()
		term.Close()
		return nil, fmt.Errorf("terminal: placement iterator: %w", err)
	}

	e.rs, e.ri, e.rc, e.pi = rs, ri, rc, pi
	return e, nil
}

// Write feeds raw VT bytes through the parser. It always consumes all bytes.
//
// Scroll-lock is libghostty's native behavior: when the viewport is pinned to the
// active area (the user is at the bottom) new output follows to the live bottom;
// when the user has scrolled up into history the viewport stays pinned to that
// content as output accumulates below (its offset-from-bottom grows). Matches the
// Rust in-process path, which likewise does nothing special on the write path.
func (e *ghosttyEmulator) Write(p []byte) (int, error) {
	return e.term.Write(p)
}

// Scroll moves the viewport by delta lines: negative scrolls up into history,
// positive scrolls back down toward the live bottom. libghostty clamps to the
// scrollable range, so a large positive delta is a reliable "scroll to bottom".
func (e *ghosttyEmulator) Scroll(delta int) error {
	e.term.ScrollViewportDelta(delta)
	return nil
}

// ScrollMetrics reports the current scrollback position from libghostty's live
// scrollbar (no self-tracking), mirroring cats's Rust scroll_metrics. The
// scrollbar gives Total rows, the viewport Offset into them, and the visible Len;
// offset-from-bottom is the rows below the viewport, max is the whole history.
func (e *ghosttyEmulator) ScrollMetrics() (ScrollMetrics, error) {
	sb, err := e.term.Scrollbar()
	if err != nil {
		return ScrollMetrics{}, fmt.Errorf("terminal: scrollbar: %w", err)
	}
	return ScrollMetrics{
		OffsetFromBottom:    int(sb.Total - min(sb.Offset+sb.Len, sb.Total)),
		MaxOffsetFromBottom: int(sb.Total - min(sb.Len, sb.Total)),
		ViewportRows:        int(sb.Len),
	}, nil
}

// MarkCursor pins the cursor's current cell, in ACTIVE coordinates — the area
// the cursor can move in — which is what makes the pin land on the row the
// shell is writing on rather than on wherever the viewport happens to be
// scrolled to.
func (e *ghosttyEmulator) MarkCursor() (Mark, error) {
	x, err := e.term.CursorX()
	if err != nil {
		return nil, fmt.Errorf("terminal: cursor x: %w", err)
	}
	y, err := e.term.CursorY()
	if err != nil {
		return nil, fmt.Errorf("terminal: cursor y: %w", err)
	}
	ref, err := e.term.TrackGridRef(libghostty.Point{Tag: libghostty.PointTagActive, X: x, Y: uint32(y)})
	if err != nil {
		return nil, fmt.Errorf("terminal: track cursor: %w", err)
	}
	return &ghosttyMark{ref: ref}, nil
}

// ghosttyMark wraps libghostty's tracked grid reference. The nil check in every
// method is not defensive padding: Close is called from a pane teardown that
// may race a resolution, and a double free of a C handle is not a bug that
// reports itself.
type ghosttyMark struct{ ref *libghostty.TrackedGridRef }

func (m *ghosttyMark) Point() (uint32, uint16, bool) {
	if m == nil || m.ref == nil || !m.ref.HasValue() {
		return 0, 0, false
	}
	// Screen coordinates: measured from the top of the scrollback, which is the
	// space FormatSelection's endpoints are in.
	pt, err := m.ref.Point(libghostty.PointTagScreen)
	if err != nil {
		return 0, 0, false
	}
	return pt.Y, pt.X, true
}

func (m *ghosttyMark) Close() {
	if m == nil || m.ref == nil {
		return
	}
	m.ref.Close()
	m.ref = nil
}

// FormatSelection resolves the two screen-buffer endpoints to grid references and
// formats the bounded selection as plain text. It mirrors cats's Rust extraction
// (read_text_screen): order endpoints top-left → bottom-right, resolve each via
// PointTagScreen, then format with unwrap+trim. The grid references are borrowed
// views of terminal internals, so they are built and consumed back-to-back with no
// intervening terminal mutation (the Host holds emuMu across this call).
func (e *ghosttyEmulator) FormatSelection(anchor, cursor SelectionEndpoint, rectangle bool) (string, error) {
	start, end := anchor, cursor
	if cursor.Row < anchor.Row || (cursor.Row == anchor.Row && cursor.Col < anchor.Col) {
		start, end = cursor, anchor
	}

	startRef, err := e.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: start.Col, Y: start.Row})
	if err != nil {
		return "", fmt.Errorf("terminal: selection start ref: %w", err)
	}
	endRef, err := e.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: end.Col, Y: end.Row})
	if err != nil {
		return "", fmt.Errorf("terminal: selection end ref: %w", err)
	}

	return e.formatScreenRange(*startRef, *endRef, rectangle,
		libghostty.FormatterFormatPlain, true, true)
}

// formatScreenRange formats the grid region between two resolved screen-coordinate
// grid references. It is the shared core of FormatSelection and ExtractText: build
// refs, build a Selection, run the libghostty formatter. The refs are borrowed
// views of terminal internals, so callers resolve and pass them without an
// intervening terminal mutation (the Host holds emuMu across the call).
func (e *ghosttyEmulator) formatScreenRange(start, end libghostty.GridRef, rectangle bool, format libghostty.FormatterFormat, unwrap, trim bool) (string, error) {
	sel := libghostty.Selection{Start: start, End: end, Rectangle: rectangle}
	text, err := e.term.SelectionFormatString(
		libghostty.WithSelection(&sel),
		libghostty.WithSelectionFormat(format),
		libghostty.WithSelectionUnwrap(unwrap),
		libghostty.WithSelectionTrim(trim),
	)
	if err != nil {
		return "", fmt.Errorf("terminal: format range: %w", err)
	}
	return text, nil
}

// screenRangeRefs resolves the two screen-coordinate endpoints of a full-width row
// span [startRow, endRow] (cols 0..cols-1) to grid references.
func (e *ghosttyEmulator) screenRangeRefs(startRow, endRow uint32, cols uint16) (libghostty.GridRef, libghostty.GridRef, error) {
	var z libghostty.GridRef
	startRef, err := e.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: 0, Y: startRow})
	if err != nil {
		return z, z, fmt.Errorf("terminal: range start ref: %w", err)
	}
	endRef, err := e.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: cols - 1, Y: endRow})
	if err != nil {
		return z, z, fmt.Errorf("terminal: range end ref: %w", err)
	}
	return *startRef, *endRef, nil
}

// ExtractText formats buffer text for the given scope, mirroring cats's
// recent_*/visible_* extraction (read_text_screen / read_ansi_screen): a
// full-width screen-coordinate range formatted plain or VT, optionally unwrapped,
// trailing-trimmed.
func (e *ghosttyEmulator) ExtractText(scope TextScope, lines int, ansi, unwrap bool) (string, error) {
	cols, err := e.term.Cols()
	if err != nil {
		return "", fmt.Errorf("terminal: cols: %w", err)
	}
	total, err := e.term.TotalRows()
	if err != nil {
		return "", fmt.Errorf("terminal: total rows: %w", err)
	}
	if cols == 0 || total == 0 {
		return "", nil
	}

	var startRow, endRow uint32
	switch scope {
	case TextVisible:
		// The viewport occupies the bottom ViewportRows, offset up by the current
		// scroll position. Derive it from the live scrollbar (top = history above the
		// viewport; len = visible rows).
		sb, err := e.term.Scrollbar()
		if err != nil {
			return "", fmt.Errorf("terminal: scrollbar: %w", err)
		}
		startRow = uint32(sb.Offset)
		endRow = uint32(min(sb.Offset+sb.Len, sb.Total)) - 1
	default: // TextRecent
		endRow = uint32(total - 1)
		if lines > 0 && uint(lines) < total {
			startRow = uint32(total - uint(lines))
		}
	}

	startRef, endRef, err := e.screenRangeRefs(startRow, endRow, cols)
	if err != nil {
		return "", err
	}
	format := libghostty.FormatterFormatPlain
	if ansi {
		format = libghostty.FormatterFormatVT
	}
	return e.formatScreenRange(startRef, endRef, false, format, unwrap, true)
}

// InputModes queries libghostty for the current input-affecting DEC modes. Mouse
// tracking is a precedence ladder (any > button > normal > x10); encoding and the
// boolean modes are independent flags.
func (e *ghosttyEmulator) InputModes() (InputModes, error) {
	get := func(m libghostty.Mode) bool {
		v, err := e.term.ModeGet(m)
		return err == nil && v
	}

	var mouse MouseMode
	switch {
	case get(libghostty.ModeAnyMouse):
		mouse = MouseAnyMotion
	case get(libghostty.ModeButtonMouse):
		mouse = MouseButtonMotion
	case get(libghostty.ModeNormalMouse):
		mouse = MousePressRelease
	case get(libghostty.ModeX10Mouse):
		mouse = MouseX10
	default:
		mouse = MouseNone
	}

	var enc MouseEncoding
	switch {
	case get(libghostty.ModeSGRMouse):
		enc = MouseEncodingSGR
	case get(libghostty.ModeUTF8Mouse):
		enc = MouseEncodingUTF8
	default:
		enc = MouseEncodingDefault
	}

	alt := false
	if s, err := e.term.ActiveScreen(); err == nil {
		alt = s == libghostty.ScreenAlternate
	}

	var kitty uint16
	if f, err := e.term.KittyKeyboardFlags(); err == nil {
		kitty = uint16(f)
	}

	return InputModes{
		AlternateScreen:      alt,
		ApplicationCursor:    get(libghostty.ModeDECCKM),
		BracketedPaste:       get(libghostty.ModeBracketedPaste),
		FocusReporting:       get(libghostty.ModeFocusEvent),
		MouseMode:            mouse,
		MouseEncoding:        enc,
		MouseAlternateScroll: get(libghostty.ModeAltScroll),
		SynchronizedOutput:   get(libghostty.ModeSyncOutput),
		KittyKeyboardFlags:   kitty,
	}, nil
}

func (e *ghosttyEmulator) Resize(cols, rows uint16, cellW, cellH uint32) error {
	if cellW == 0 || cellH == 0 {
		cellW, cellH = e.cellW, e.cellH
	}
	cellW, cellH = min(cellW, maxCellPx), min(cellH, maxCellPx)
	if err := e.term.Resize(cols, rows, cellW, cellH); err != nil {
		return fmt.Errorf("terminal: resize: %w", err)
	}
	e.cols, e.rows, e.cellW, e.cellH = cols, rows, cellW, cellH
	return nil
}

func (e *ghosttyEmulator) Title() (string, error) {
	return e.term.Title()
}

func (e *ghosttyEmulator) Snapshot() (*Snapshot, error) {
	if err := e.rs.Update(e.term); err != nil {
		return nil, fmt.Errorf("terminal: render update: %w", err)
	}

	cols, err := e.rs.Cols()
	if err != nil {
		return nil, fmt.Errorf("terminal: cols: %w", err)
	}
	rows, err := e.rs.Rows()
	if err != nil {
		return nil, fmt.Errorf("terminal: rows: %w", err)
	}

	colors, err := e.rs.Colors()
	if err != nil {
		return nil, fmt.Errorf("terminal: colors: %w", err)
	}

	cur, err := e.cursor()
	if err != nil {
		return nil, err
	}

	snap := &Snapshot{
		Cols:      cols,
		Rows:      rows,
		Cursor:    cur,
		DefaultFg: toColor(colors.Foreground),
		DefaultBg: toColor(colors.Background),
		Cells:     make([][]Cell, 0, rows),
	}
	if sm, err := e.ScrollMetrics(); err == nil {
		snap.Scroll = sm
	}

	if err := e.rs.RowIterator(e.ri); err != nil {
		e.lastRows = nil
		return nil, fmt.Errorf("terminal: row iterator bind: %w", err)
	}

	// Rows libghostty reports clean since the last snapshot are taken from
	// that snapshot instead of being read again.
	//
	// Reading a row costs ~3 cgo calls per cell (next, graphemes, style) and
	// an allocation for every coloured cell; a 200×50 screen was ~1 ms and
	// 10,000 allocations per snapshot, every flush tick, for a busy pane whose
	// output typically touches a row or two. The render state tracks exactly
	// which rows changed — it is what Ghostty's own renderer redraws from —
	// and the dirty flags are cleared here after each read, so "clean" means
	// "unchanged since the snapshot this emulator last produced".
	//
	// Sharing the row slices is safe because a Snapshot is immutable: no
	// reader writes into its cells (see Snapshot's doc).
	//
	// The cache is only trusted when nothing global moved: libghostty's own
	// full-redraw signal, a resize, or a viewport that scrolled (the rows on
	// screen are then different rows of the buffer) each read every row.
	reuse := e.lastRows != nil && e.lastCols == cols && len(e.lastRows) == int(rows) &&
		snap.Scroll == e.lastScroll
	if d, err := e.rs.Dirty(); err != nil || d == libghostty.RenderStateDirtyFull {
		reuse = false
	}

	var style libghostty.RenderCellStyle
	buf := make([]byte, 0, 8)
	var linkRows []uint32 // viewport rows the iterator flags as containing OSC 8 links
	rowLinks := make([]bool, 0, rows)
	rowRuns := make([][]placeholderRun, 0, rows)
	hasRuns := false
	for e.ri.Next() {
		y := len(snap.Cells)
		if reuse && y < len(e.lastRows) {
			if dirty, err := e.ri.Dirty(); err == nil && !dirty {
				snap.Cells = append(snap.Cells, e.lastRows[y])
				rowLinks = append(rowLinks, e.lastLinks[y])
				rowRuns = append(rowRuns, e.lastRuns[y])
				hasRuns = hasRuns || len(e.lastRuns[y]) > 0
				if e.lastLinks[y] {
					snap.HasHyperlinks = true
				}
				continue
			}
		}
		if err := e.ri.Cells(e.rc); err != nil {
			e.lastRows = nil
			return nil, fmt.Errorf("terminal: cells: %w", err)
		}
		row := make([]Cell, 0, cols)
		var runs []placeholderRun
		for e.rc.Next() {
			g, err := e.rc.AppendGraphemes(buf[:0])
			if err != nil {
				e.lastRows = nil
				return nil, fmt.Errorf("terminal: graphemes: %w", err)
			}
			if err := e.rc.StyleInto(&style); err != nil {
				e.lastRows = nil
				return nil, fmt.Errorf("terminal: style: %w", err)
			}
			c := toCell(string(g), &style)
			if ph, ok := e.placeholder(c.Rune); ok {
				// A piece of a picture, not a character: no font has it, and what
				// a browser draws for it is a box. The cell keeps its background,
				// which the picture goes on top of.
				runs = appendPlaceholder(runs, len(row), ph)
				c.Rune = ""
			}
			if c.Underline {
				if err := e.underline(&c, &colors.Palette); err != nil {
					e.lastRows = nil
					return nil, err
				}
			}
			row = append(row, c)
		}
		// Cheap per-row gate: only rows flagged as having hyperlinks get the
		// (relatively expensive) per-cell URI lookup below. The flag may have
		// false positives, which the per-cell HyperlinkURI ("" = none) absorbs.
		if raw, err := e.ri.Raw(); err == nil {
			if hl, err := raw.Hyperlink(); err == nil && hl {
				linkRows = append(linkRows, uint32(y))
			}
		}
		// Read, so clean until the terminal next touches it.
		_ = e.ri.SetDirty(false)
		snap.Cells = append(snap.Cells, row)
		rowLinks = append(rowLinks, false)
		rowRuns = append(rowRuns, runs)
		hasRuns = hasRuns || len(runs) > 0
	}
	_ = e.rs.SetDirty(libghostty.RenderStateDirtyFalse)

	// Resolve OSC 8 URIs for flagged rows after the render iteration completes, so
	// GridRef (a borrowed view of terminal internals) never interleaves with the
	// render-state iterators. libghostty does not surface hyperlinks on the
	// render-cell path, only via GridRef.HyperlinkURI.
	for _, y := range linkRows {
		row := snap.Cells[y]
		for x := range row {
			ref, err := e.term.GridRef(libghostty.Point{
				Tag: libghostty.PointTagViewport,
				X:   uint16(x),
				Y:   y,
			})
			if err != nil {
				continue
			}
			uri, err := ref.HyperlinkURI()
			if err != nil || uri == "" {
				continue
			}
			row[x].Link = uri
			rowLinks[y] = true
			snap.HasHyperlinks = true
		}
	}

	e.lastRows, e.lastLinks, e.lastCols, e.lastScroll = snap.Cells, rowLinks, cols, snap.Scroll
	e.lastRuns = rowRuns
	if !hasRuns {
		rowRuns = nil
	}
	snap.Images = e.images(rowRuns)
	return snap, nil
}

// underline fills in how the current render cell's underline looks: its style
// and its own colour, if it has one.
//
// A second read, for underlined cells only. StyleInto, which every cell goes
// through, flattens the underline to a bool; the full Style has the rest but
// costs a cgo call and an allocation. Most screens have no underlined cell, so
// asking only where the bool is set leaves the common path as it was.
//
// The colour may be a palette index (SGR 58:5:n). It is resolved here, like the
// foreground and background are, so that nothing past the emulator needs the
// palette. A later OSC 4 that changes the palette marks the screen dirty in
// libghostty, so a row cached with the old colour is read again.
func (e *ghosttyEmulator) underline(c *Cell, palette *libghostty.Palette) error {
	st, err := e.rc.Style()
	if err != nil {
		return fmt.Errorf("terminal: underline style: %w", err)
	}
	c.UnderlineStyle = toUnderlineStyle(st.Underline())
	switch uc := st.UnderlineColor(); uc.Tag {
	case libghostty.StyleColorPalette:
		col := toColor(palette[uc.Palette])
		c.UnderlineColor = &col
	case libghostty.StyleColorRGB:
		col := toColor(uc.RGB)
		c.UnderlineColor = &col
	}
	return nil
}

func (e *ghosttyEmulator) cursor() (Cursor, error) {
	visible, err := e.rs.CursorVisible()
	if err != nil {
		return Cursor{}, fmt.Errorf("terminal: cursor visible: %w", err)
	}
	// When the viewport is scrolled into history the cursor lies outside it, and
	// libghostty reports its viewport position as invalid; treat that as a hidden
	// cursor rather than failing the whole snapshot.
	x, errX := e.rs.CursorViewportX()
	y, errY := e.rs.CursorViewportY()
	if errX != nil || errY != nil {
		return Cursor{Visible: false}, nil
	}
	vs, err := e.rs.CursorVisualStyle()
	if err != nil {
		return Cursor{}, fmt.Errorf("terminal: cursor style: %w", err)
	}
	return Cursor{X: x, Y: y, Visible: visible, Style: toCursorStyle(vs)}, nil
}

func (e *ghosttyEmulator) Close() error {
	e.pi.Close()
	e.rc.Close()
	e.ri.Close()
	e.rs.Close()
	e.term.Close()
	return nil
}

func toColor(c libghostty.ColorRGB) Color {
	return Color{R: c.R, G: c.G, B: c.B}
}

func toCell(rune string, s *libghostty.RenderCellStyle) Cell {
	c := Cell{
		Rune:          rune,
		Bold:          s.Bold,
		Faint:         s.Faint,
		Italic:        s.Italic,
		Underline:     s.Underline,
		Strikethrough: s.Strikethrough,
		Inverse:       s.Inverse,
	}
	if s.HasForeground {
		fg := toColor(s.Foreground)
		c.Fg = &fg
	}
	if s.HasBackground {
		bg := toColor(s.Background)
		c.Bg = &bg
	}
	return c
}

// toUnderlineStyle maps libghostty's underline constants. A style this build
// does not know is a plain line: the cell is underlined either way, and a wrong
// kind of line says more than no line.
func toUnderlineStyle(u int) UnderlineStyle {
	switch u {
	case libghostty.UnderlineDouble:
		return UnderlineDouble
	case libghostty.UnderlineCurly:
		return UnderlineCurly
	case libghostty.UnderlineDotted:
		return UnderlineDotted
	case libghostty.UnderlineDashed:
		return UnderlineDashed
	default:
		return UnderlineSingle
	}
}

func toCursorStyle(s libghostty.CursorVisualStyle) CursorStyle {
	switch s {
	case libghostty.CursorVisualStyleBar:
		return CursorBar
	case libghostty.CursorVisualStyleUnderline:
		return CursorUnderline
	case libghostty.CursorVisualStyleBlockHollow:
		return CursorBlockHollow
	default:
		return CursorBlock
	}
}
