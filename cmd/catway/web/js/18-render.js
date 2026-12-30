  // ---- Rendering ----
  //
  // Two kinds of repaint, one rAF per pane per frame:
  //
  //   scheduleDraw(p)   FULL — every cell, the inset margin, every overlay.
  //                     What every caller outside the diff path asks for: a
  //                     new frame, a resize, a theme, a selection or copy-mode
  //                     change, focus. These are rare, so they stay simple.
  //   markRow(p, y) +   ROWS — only the bands of rows a pane_diff touched,
  //   requestPaint(p)   plus the rows the cursor left and entered.
  //
  // The diff path is the hot one — an agent streaming output, a spinner, a
  // clock in a status line — and it typically changes a handful of cells on a
  // row or two. Repainting the whole grid for that was the dominant cost of a
  // busy pane: a 200×60 pane is 12,000 cells, two passes over each, every
  // animation frame, per streaming pane. Only the changed rows are repainted
  // now, and a diff that touched more than half the rows falls back to a full
  // draw (scrolling output shifts every row anyway, and a full draw needs no
  // clip bookkeeping).
  function scheduleDraw(p) { p.full = true; requestPaint(p); }

  // markRow records one row as needing a repaint on the next frame. The set is
  // created lazily so panes built before this existed (and test doubles) work.
  function markRow(p, y) { (p.rows || (p.rows = new Set())).add(y); }

  function requestPaint(p) {
    if (p.dirty) return;
    p.dirty = true;
    requestAnimationFrame(() => { p.dirty = false; paint(p); });
  }

  // paint resolves a frame's worth of requests into one full draw or a set of
  // row bands.
  function paint(p) {
    const rows = p.rows || (p.rows = new Set());
    // While the find bar is open every frame is a full one: a match can span rows,
    // so a change on one row can add or remove a wash on another.
    if (p.full || !p.H || p.find) { p.full = false; rows.clear(); draw(p); return; }
    // The cursor is an overlay, not a cell, so a diff that only moves it
    // touches no cell: both the row it was painted on and the row it now
    // belongs on have to be repainted, or the old block would be left behind.
    // Compared on the column as well as the row: a cursor stepping along its
    // own row (typing, arrow keys) changes no row number at all.
    const cy = cursorRow(p), cx = cy >= 0 ? p.cur.x : -1;
    // The shape counts as well as the place: an editor going from insert to
    // normal mode turns its bar into a block without moving it or changing a
    // cell, so nothing else would mark the row.
    const cs = cy >= 0 ? cursorShape(p.cur) : "";
    if (cy !== p.curRow || cx !== p.curCol || cs !== p.curShape) {
      if (p.curRow >= 0) rows.add(p.curRow);
      if (cy >= 0) rows.add(cy);
    }
    if (!rows.size) return;
    if (rows.size * 2 > p.H) { rows.clear(); draw(p); return; }
    const ys = Array.from(rows).sort((a, b) => a - b);
    rows.clear();
    const ctx = p.ctx;
    beginFrame(p, ctx);
    // Nearby dirty rows are merged into one band so a multi-line update costs
    // one clip and one neighbour margin, not one per row. "Nearby" is within
    // three: each band clears a neighbour on either side, so rows three apart
    // would clear abutting ranges anyway, and one band paints fewer context
    // rows than two.
    for (let i = 0; i < ys.length;) {
      let j = i;
      while (j + 1 < ys.length && ys[j + 1] - ys[j] <= 3) j++;
      if (ys[i] < p.H) drawBand(p, ctx, ys[i], Math.min(ys[j], p.H - 1));
      i = j + 1;
    }
    p.curRow = cy; p.curCol = cx; p.curShape = cs;
  }

  // cursorRow is the row the text cursor is painted on, or -1 when none is
  // painted — the same condition drawOverlays tests.
  function cursorRow(p) {
    return (p.cur && p.cur.vis && p.info && p.info.focused) ? p.cur.y : -1;
  }

  // beginFrame installs the padded grid transform (a canvas resize clears it,
  // so it is re-installed on every paint — see setInset) and the text state
  // every glyph shares.
  function beginFrame(p, ctx) {
    const s = p.gs || 1;
    ctx.setTransform(dpr * s, 0, 0, dpr * s, (p.ox || 0) * dpr, (p.oy || 0) * dpr);
    ctx.textBaseline = "top";
  }

  function draw(p) {
    const ctx = p.ctx;
    const defFg = p.defFg || THEME_FG, defBg = p.defBg || THEME_BG;
    // Two passes over the transform: paint the whole canvas (padding included)
    // in the terminal's own background so the inset reads as terminal margin
    // rather than a hole, then switch to the inset grid space everything else
    // draws in. Re-installed every frame because a canvas resize clears it.
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.fillStyle = css(defBg);
    ctx.fillRect(0, 0, p.canvas.width / dpr, p.canvas.height / dpr);
    beginFrame(p, ctx);
    paintCells(p, ctx, 0, p.H - 1, defFg, defBg);
    drawOverlays(p, ctx, defFg);
    p.curRow = cursorRow(p);
    p.curCol = p.curRow >= 0 ? p.cur.x : -1;
    p.curShape = p.curRow >= 0 ? cursorShape(p.cur) : "";
  }

  // drawBand repaints dirty rows y0..y1 (inclusive) in place, leaving the rest
  // of the canvas untouched.
  //
  // It has to reproduce, inside what it repaints, exactly the pixels a full
  // draw would have left there — and a full draw does not keep each row inside
  // its own box: background rects overshoot by half a pixel (to close
  // antialiasing seams between same-colored cells) into the row below, and a
  // glyph can overhang its cell (box-drawing strokes reach the full line
  // height, emoji run tall). That cuts both ways:
  //
  //   - a changed row's OLD overhang sits in its neighbours, so the neighbours
  //     have to be cleared and repainted too, or the stale ink stays; and
  //   - the neighbours' neighbours overhang into the neighbours, so they are
  //     painted as well — underneath a clip that keeps their own pixels intact.
  //
  //   y0-2  ░░░░░░░░░░░░   painted, clipped away: restores its overhang into y0-1
  //   y0-1  ▒▒▒▒▒▒▒▒▒▒▒▒ ┐
  //   y0    ████████████ │ clip: cleared, then repainted (dirty rows plus one
  //   …     ████████████ │ neighbour each side, which may carry the dirty rows'
  //   y1    ████████████ │ old overhang)
  //   y1+1  ▒▒▒▒▒▒▒▒▒▒▒▒ ┘
  //   y1+2  ░░░░░░░░░░░░   painted, clipped away
  //
  // Painting is in the same bg-then-glyph order draw() uses, so the layering
  // matches. A one-row change therefore paints five rows — still a small slice
  // of a 60-row pane, and the price of never leaving a sliver of stale ink.
  //
  // Horizontally the clip spans the whole canvas, inset margin included, so
  // the last column's overshoot into the right margin is repainted too; a band
  // on the first or last row reaches the top or bottom margin for the same
  // reason. Overlays (cursor, selection, copy cursor, scrollbar) are drawn
  // whole and fall to the same clip, so each lands in the band exactly once —
  // which matters for the scrollbar's translucent track, which would darken
  // with every repaint if it were layered over pixels that were not cleared.
  //
  // The band is cut in whole device pixels. A pane's grid is scaled a little to fit
  // its margin (setInset), so the edge of a row usually falls partway into a pixel,
  // and a clip there is soft: that pixel is cleared in part, painted in part, and
  // keeps some of the old. Over plain background that comes to the same colour.
  // Across a picture or a coloured background it leaves a faint line, one for each
  // band that ever ended there. Rounding outwards takes in a sliver of the next row,
  // which is painted anyway.
  function drawBand(p, ctx, y0, y1) {
    const defFg = p.defFg || THEME_FG, defBg = p.defBg || THEME_BG;
    const s = (p.gs || 1) * dpr, oy = (p.oy || 0) * dpr; // as beginFrame sets them
    const c0 = Math.max(0, y0 - 1), c1 = Math.min(p.H - 1, y1 + 1); // the cleared rows
    const top = c0 === 0 ? 0 : Math.floor(c0 * cellH * s + oy);
    const bottom = c1 >= p.H - 1 ? p.canvas.height : Math.ceil((c1 + 1) * cellH * s + oy);
    ctx.save();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.beginPath();
    ctx.rect(0, top, p.canvas.width, bottom - top);
    ctx.clip();
    ctx.fillStyle = css(defBg);
    ctx.fillRect(0, top, p.canvas.width, bottom - top);
    beginFrame(p, ctx);
    paintCells(p, ctx, Math.max(0, c0 - 1), Math.min(p.H - 1, c1 + 1), defFg, defBg);
    drawOverlays(p, ctx, defFg);
    ctx.restore();
  }

  // paintCells draws rows y0..y1 (inclusive) of the grid, backgrounds first,
  // then glyphs, with the pane's pictures under, between and over them
  // (drawImages in 18-images).
  //
  // The grid is drawn in two passes — every background first, then every
  // glyph — because a glyph is not confined to the cell it is anchored in.
  //
  // A wide grapheme (an emoji, a CJK character) occupies two columns: the VT
  // grid stores it in the first and leaves the second a blank *spacer*, and
  // the canvas draws it at its natural advance, spilling across both. Painted
  // cell by cell, that spacer's background rect lands after the glyph and
  // erases its right half — which is what turned a 🍏 in a highlighted row
  // into a green sliver, and only in a highlighted row, since a spacer at the
  // default background paints nothing at all:
  //
  //   one pass:   [bg][🍏 →][bg over the right half]   ✗
  //   two passes: [bg][bg][🍏 → drawn over both]       ✓
  //
  // Separating the passes fixes it without the grid having to know which
  // cells are spacers, and it covers everything else that overflows a cell
  // for the same reason — italics leaning past their box, a font's ligatures,
  // box-drawing that overshoots by a hairline.
  //
  // Canvas state is written only when it changes. Assigning ctx.font makes
  // the browser parse a CSS font shorthand, and assigning fillStyle a CSS
  // color, EVEN WHEN THE VALUE IS THE SAME — so the old per-glyph
  // `ctx.font = …` / `fillStyle = css(…)` paid two string parses (and two
  // string allocations) for every character on screen. Colors and fonts come
  // from caches that hand back the same string for the same input, so a plain
  // === against the last value written is enough to skip the write; a line of
  // one-colored text now costs one fillStyle and one font for the whole run.
  function paintCells(p, ctx, y0, y1, defFg, defBg) {
    const W = p.W, cells = p.cells;
    drawImages(p, ctx, -Infinity, IMG_UNDER_CELLS);
    let fill = null; // the fillStyle string this call last wrote
    for (let y = y0; y <= y1; y++) {
      for (let x = 0; x < W; x++) {
        const c = cells[y * W + x];
        if (!c) continue;
        const m = c.m || 0;
        let fg = c.f || defFg, bg = c.b || defBg;
        if (m & M_REVERSED) { const t = fg; fg = bg; bg = t; }
        if (bg !== defBg) {
          const st = css(bg);
          if (st !== fill) ctx.fillStyle = fill = st;
          ctx.fillRect(x * cellW, y * cellH, cellW + 0.5, cellH + 0.5);
        }
      }
    }
    drawImages(p, ctx, IMG_UNDER_CELLS, 0);
    const fonts = cellFonts();
    let font = -1; // the bold/italic bits the font was last set for
    for (let y = y0; y <= y1; y++) {
      let lines = false; // does any cell of this row carry a line?
      for (let x = 0; x < W; x++) {
        const c = cells[y * W + x];
        if (!c) continue;
        const ch = c.s;
        const m = c.m || 0;
        // Noted before blanks are skipped: a line runs on under a space.
        if ((m & M_LINES) || c.h) lines = true;
        if (!ch || ch === " " || (m & M_HIDDEN)) continue;
        let fg = c.f || defFg, bg = c.b || defBg;
        if (m & M_REVERSED) { const t = fg; fg = bg; bg = t; }
        const px = x * cellW, py = y * cellH;
        const fk = m & (M_BOLD | M_ITALIC);
        if (fk !== font) { ctx.font = fonts[fk]; font = fk; }
        // Block elements are geometry, not text: see blockShape. A shade
        // (░▒▓) is a flat fg-over-bg mix rather than a dither, so it is a
        // colour like dim is, and goes through the same fill cache.
        const shape = ch.length === 1 ? blockShape(ch.charCodeAt(0)) : null;
        const ink = (m & M_DIM) ? dimCss(fg, bg) : css(fg);
        const st = shape && shape.shade ? blend(bg, fg, shape.shade) : ink;
        if (st !== fill) ctx.fillStyle = fill = st;
        if (shape) drawBlock(ctx, shape.rects, px, py);
        else ctx.fillText(ch, px, py + 1);
      }
      // After the row's glyphs, and only for a row that has one: most rows
      // don't. The lines set their own colours, so the fill cache starts over.
      if (lines) { paintLines(p, ctx, y, defFg, defBg); fill = null; }
    }
    drawImages(p, ctx, 0, Infinity);
  }

  // ---- Underlines, overline and strikethrough -------------------------------
  //
  // paintLines draws the lines of row y: SGR 4 in its five kinds, in the text's
  // colour or its own (SGR 58), SGR 9 through the letters, SGR 53 above them, and the
  // plain line an OSC 8 link gets. Concealed text (SGR 8) has none of them: what it
  // hides, its lines would give away the length of.
  //
  // By RUN rather than by cell. A run is a stretch of cells whose line is the
  // same kind and colour, and it is drawn in one go:
  //
  //	 cells   e  r  r  o  r     x  y
  //	 line    ~~~~~~red~~~~~~~  ─blue─      two runs, two draws
  //
  // because a line is one thing that crosses cell borders. cellW is a fraction of
  // a pixel off a whole number at most font sizes, so a line drawn cell by cell
  // has a faint notch at every border, and a curl would have a joint there.
  //
  // A blank cell carries its line like any other: "two words" underlined is one
  // line, not two. The exception is a link, whose line is cats' own mark for
  // "this is a link" and not something the program asked for; it stays under the
  // text, so a link padded out to a column's width doesn't rule the whole column.
  //
  // Everything stays inside the row's own box, which drawBand relies on when it
  // repaints a few rows (see there).
  function paintLines(p, ctx, y, defFg, defBg) {
    const W = p.W, cells = p.cells, top = y * cellH;
    // Through the middle of the lowercase letters, which is not the middle of
    // the cell: glyphs are drawn from 1px below its top and the line spacing is
    // all underneath them. The middle is 0.43em into the glyph's box; the line is
    // 1px thick, so it starts half a pixel above that.
    const strikeY = top + Math.round(0.5 + termFontPx() * 0.43);
    let ux = 0, kind = 0, ink = "";  // the open underline run: start, kind, colour
    let sx = 0, strike = "";         // the open strikethrough run: start, colour
    let ox = 0, over = "";           // the open overline run: start, colour
    for (let x = 0; x <= W; x++) {   // one past the end, to close what is open
      const c = x < W ? cells[y * W + x] : null;
      const m = (c && c.m) || 0;
      let k = 0, ui = "", si = "", oi = "";
      if (c && !(m & M_HIDDEN) && ((m & M_LINES) || c.h)) {
        let fg = c.f || defFg, bg = c.b || defBg;
        if (m & M_REVERSED) { const t = fg; fg = bg; bg = t; }
        // Dim fades a line with its text, whichever colour the line is.
        const paintOf = (v) => (m & M_DIM) ? dimCss(v, bg) : css(v);
        if (m & M_UNDERLINED) { k = c.u || UL_SINGLE; ui = paintOf(c.uc || fg); }
        else if (c.h && c.s && c.s !== " ") { k = UL_SINGLE; ui = paintOf(fg); }
        if (m & M_CROSSED) si = paintOf(fg);
        if (m & M_OVERLINED) oi = paintOf(fg);
      }
      if (k !== kind || ui !== ink) {
        if (kind) drawUnderline(ctx, kind, ux, x, top, ink);
        ux = x; kind = k; ink = ui;
      }
      if (si !== strike) {
        if (strike) {
          ctx.fillStyle = strike;
          ctx.fillRect(sx * cellW, strikeY, (x - sx) * cellW, 1);
        }
        sx = x; strike = si;
      }
      if (oi !== over) {
        if (over) {
          // The first line of the row's box, which is above the letters: they start
          // 1px down.
          ctx.fillStyle = over;
          ctx.fillRect(ox * cellW, top, (x - ox) * cellW, 1);
        }
        ox = x; over = oi;
      }
    }
  }

  // drawUnderline draws one run, cells x0 up to but not including x1 of the row
  // whose top is at `top`. An unknown kind is a plain line: a server newer than
  // this page may know one it doesn't, and the text is underlined either way.
  //
  // The repeating kinds are laid out on the cell grid, a whole number of
  // repeats per cell, so runs that meet (an error's curl beside a warning's)
  // stay in step whatever column they start in.
  //
  //	 single  ────────    y = cellH-2, where links and hovers draw theirs
  //	 double  ════════    that line and one 2px above it
  //	 curly   ∿∿∿∿∿∿∿∿    one wave per cell
  //	 dotted  ┄┄┄┄┄┄┄┄    three dots per cell
  //	 dashed  ╌╌╌╌╌╌╌╌    one dash per cell
  function drawUnderline(ctx, kind, x0, x1, top, ink) {
    const left = x0 * cellW, w = (x1 - x0) * cellW, y = top + cellH - 2;
    if (kind === UL_CURLY) {
      // A quadratic's peak is half as high as its control point, so ±3 gives a
      // wave 3px tall. With the pen's own width that is 4px, the bottom 4 of
      // the row.
      const mid = y;
      const q = cellW / 4;
      ctx.strokeStyle = ink; ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(left, mid);
      for (let x = x0; x < x1; x++) {
        const px = x * cellW;
        ctx.quadraticCurveTo(px + q, mid - 3, px + 2 * q, mid);
        ctx.quadraticCurveTo(px + 3 * q, mid + 3, px + 4 * q, mid);
      }
      ctx.stroke();
      return;
    }
    ctx.fillStyle = ink;
    if (kind === UL_DOTTED || kind === UL_DASHED) {
      const step = kind === UL_DOTTED ? cellW / 3 : cellW;
      const on = kind === UL_DOTTED ? step / 2 : step * 0.6;
      const n = Math.round(w / step);
      for (let i = 0; i < n; i++) ctx.fillRect(left + i * step, y, on, 1);
      return;
    }
    ctx.fillRect(left, y, w, 1);
    if (kind === UL_DOUBLE) ctx.fillRect(left, y - 2, w, 1);
  }

  // ---- Block elements (U+2580–U+259F) ---------------------------------------
  //
  // ▀ ▄ █ ▌ ▐ ░ ▒ ▓, the eighths and the quadrants are painted as rectangles
  // that cover exact fractions of the cell, not drawn with fillText. That is
  // what native terminals (ghostty, kitty, xterm.js's canvas renderer) do, and
  // for the same reason: a font draws these glyphs inside its own em box, and
  // the cell is taller than that box (cellH carries the line spacing), so the
  // font's "upper half" is not half the cell. Drawn as text, ▀ covered the top
  // 15px of a 35px line and the cell background showed through the other 20,
  // and the `py + 1` baseline nudge every glyph gets left a 1px seam of
  // background between lines.
  //
  // For prose that is invisible. For anything that uses these glyphs as
  // pixels it is not: `catctl pair` renders its QR code as ▀ cells (two
  // modules per cell, fg on top, bg below), and a scanner needs every module
  // the same height. Rows alternating 15px/20px, with a seam through every
  // dark run, put the code's timing pattern off-grid, and phones would not
  // read it from a cats pane.
  //
  //   font glyph            rects
  //   ┌──────────┐          ┌──────────┐
  //   │██████████│ 15px     │██████████│ cellH/2
  //   │          │ 20px     │          │ cellH/2
  //   └──────────┘          └──────────┘
  //
  // blockShape returns the rects in cell fractions as [x0, y0, x1, y1], plus
  // `shade` (the fg share of a flat fg/bg mix) for ░▒▓, or null for any other
  // code point. A switch rather than a table so the painter's hot loop pays a
  // range check and nothing else for ordinary text.
  function blockShape(cp) {
    if (cp < 0x2580 || cp > 0x259f) return null;
    const full = [0, 0, 1, 1];
    if (cp === 0x2580) return { rects: [[0, 0, 1, 0.5]] };                  // ▀ upper half
    if (cp <= 0x2587) return { rects: [[0, 1 - (cp - 0x2580) / 8, 1, 1]] }; // ▁…▇ lower n/8
    if (cp === 0x2588) return { rects: [full] };                            // █ full
    if (cp <= 0x258f) return { rects: [[0, 0, (0x2590 - cp) / 8, 1]] };     // ▉…▏ left n/8
    if (cp === 0x2590) return { rects: [[0.5, 0, 1, 1]] };                  // ▐ right half
    if (cp <= 0x2593) return { rects: [full], shade: (cp - 0x2590) / 4 };   // ░ ▒ ▓
    if (cp === 0x2594) return { rects: [[0, 0, 1, 1 / 8]] };                // ▔ upper 1/8
    if (cp === 0x2595) return { rects: [[7 / 8, 0, 1, 1]] };                // ▕ right 1/8
    // Quadrants, U+2596…U+259F, as a bitmask of the four cell quarters:
    // 1 upper-left, 2 upper-right, 4 lower-left, 8 lower-right. The order is
    // Unicode's, which is not a counting order, hence the list.
    const q = [4, 8, 1, 13, 9, 7, 11, 2, 6, 14][cp - 0x2596];
    const rects = [];
    if (q & 1) rects.push([0, 0, 0.5, 0.5]);
    if (q & 2) rects.push([0.5, 0, 1, 0.5]);
    if (q & 4) rects.push([0, 0.5, 0.5, 1]);
    if (q & 8) rects.push([0.5, 0.5, 1, 1]);
    return { rects };
  }

  // drawBlock fills a blockShape's rects in the current fillStyle. An edge on
  // the cell's right or bottom border overshoots by half a pixel, exactly as
  // background rects do (paintCells), so a run of █ or a column of QR modules
  // has no antialiasing seam between cells. Interior edges (the ▀ midline) are
  // left exact: they divide the cell from its own background, and a blended
  // pixel row there is a fair rendering of "half".
  function drawBlock(ctx, rects, px, py) {
    for (const r of rects) {
      const x = px + r[0] * cellW, y = py + r[1] * cellH;
      const w = (r[2] - r[0]) * cellW + (r[2] === 1 ? 0.5 : 0);
      const h = (r[3] - r[1]) * cellH + (r[3] === 1 ? 0.5 : 0);
      ctx.fillRect(x, y, w, h);
    }
  }

  // cellFonts returns the four font shorthands a cell can need, indexed by its
  // M_BOLD|M_ITALIC bits (bold is 0x1, italic 0x4, so the table is sparse at
  // 2 and 3). Rebuilt only when the font size changes.
  let cellFontsPx = 0, cellFontsTab = null;
  function cellFonts() {
    if (cellFontsPx !== termFontPx() || !cellFontsTab) {
      const f = (pre) => `${pre}${termFontPx()}px ui-monospace, Menlo, monospace`;
      cellFontsTab = [];
      cellFontsTab[0] = f("");
      cellFontsTab[M_BOLD] = f("bold ");
      cellFontsTab[M_ITALIC] = f("italic ");
      cellFontsTab[M_BOLD | M_ITALIC] = f("bold italic ");
      cellFontsPx = termFontPx();
    }
    return cellFontsTab;
  }

  // drawOverlays paints everything that sits on top of the cells.
  function drawOverlays(p, ctx, defFg) {
    if (cursorRow(p) >= 0) drawCursor(p, ctx, defFg);
    if (p.find) drawFind(p, ctx);
    if (p.sel) drawSelection(p, ctx);
    if (p.hoverLink) drawLinkHover(p, ctx, defFg);
    if (p.cm) drawCopyCursor(p, ctx);
    if (hasScrollbar(p)) drawScrollbar(p, ctx);
  }

  // cursorShape names the shape a program asked for with DECSCUSR (`CSI n SP q`),
  // whose number cur.shape is: 5 and 6 are a bar, 3 and 4 an underline. 1, 2 and
  // everything else are the block, the default. The odd ones ask for blinking,
  // which cats doesn't do.
  function cursorShape(cur) {
    const n = cur.shape || 0;
    return n === 5 || n === 6 ? "bar" : n === 3 || n === 4 ? "underline" : "block";
  }

  // drawCursor paints the text cursor: a block, or the bar or underline the
  // program asked for.
  //
  // The filled shape belongs to the window that owns the keyboard. When the
  // app itself is in the background it hollows to an outline — the classic
  // terminal idiom for "this is where typing would land, but nothing lands
  // here right now". That is the outline of the whole cell for every shape: a bar
  // or a line two pixels thick has no inside to hollow out.
  //
  // The block is translucent because it covers its character; the bar and the
  // underline sit beside it, and as thin as they are they need the full colour.
  function drawCursor(p, ctx, defFg) {
    const px = p.cur.x * cellW, py = p.cur.y * cellH;
    if (!winFocused) {
      ctx.globalAlpha = 0.7;
      ctx.strokeStyle = css(defFg); ctx.lineWidth = 1;
      ctx.strokeRect(px + 0.5, py + 0.5, cellW - 1, cellH - 1);
      ctx.globalAlpha = 1;
      return;
    }
    ctx.fillStyle = css(defFg);
    const shape = cursorShape(p.cur);
    if (shape === "bar") ctx.fillRect(px, py, 2, cellH);
    else if (shape === "underline") ctx.fillRect(px, py + cellH - 2, cellW, 2);
    else {
      ctx.globalAlpha = 0.7;
      ctx.fillRect(px, py, cellW, cellH);
      ctx.globalAlpha = 1;
    }
  }

  // ---- Scrollback scrollbar (WS8): drawn on the pane's right edge whenever
  // history exists (alt-screen panes scroll in-app, not in the buffer). The
  // thumb brightens while scrolled up; dragging it is wired in attachMouse.
  const SB_W = 6; // px
  function hasScrollbar(p) {
    return p.scroll && p.scroll.max > 0 && !(p.modes && p.modes.alt);
  }
  function drawScrollbar(p, ctx) {
    const vw = p.W * cellW, vh = p.H * cellH;
    const total = p.scroll.max + p.scroll.rows;
    const h = Math.max(20, vh * p.scroll.rows / total);
    const span = vh - h; // travel available to the thumb
    const top = total > p.scroll.rows ? span * (p.scroll.max - p.scroll.off) / p.scroll.max : 0;
    ctx.fillStyle = "rgba(255,255,255,0.07)";
    ctx.fillRect(vw - SB_W, 0, SB_W, vh);
    ctx.fillStyle = p.scroll.off ? SCROLL_THUMB : SCROLL_THUMB_IDLE;
    ctx.fillRect(vw - SB_W, top, SB_W, h);
  }

  // drawCopyCursor outlines the keyboard copy-mode cursor cell (the wash, if a
  // selection is anchored, is drawn by drawSelection via p.sel).
  function drawCopyCursor(p, ctx) {
    const { x, y } = p.cm.cursor;
    ctx.save();
    ctx.strokeStyle = CM_CURSOR; ctx.lineWidth = 2;
    ctx.strokeRect(x * cellW + 1, y * cellH + 1, cellW - 2, cellH - 2);
    ctx.restore();
  }

  // drawLinkHover underlines the link a ⌘-click would follow: every cell from
  // its first (a) to its last (b), which for a wrapped URL runs to the right
  // edge and resumes at column 0 of the next row. a and b are p.cells indexes
  // from when the hover was computed; a resize since then can leave them past
  // the grid, and that hover is simply not drawn until the pointer moves.
  function drawLinkHover(p, ctx, defFg) {
    const { a, b } = p.hoverLink;
    if (b >= p.W * p.H) return;
    ctx.fillStyle = css(defFg);
    for (let i = a; i <= b; i++) {
      const x = i % p.W, y = Math.floor(i / p.W);
      ctx.fillRect(x * cellW, y * cellH + cellH - 2, cellW, 1);
    }
  }

  // drawSelection washes the pane-local drag range (viewport cells). Linear mode
  // fills reading-order spans (first row from anchor, full middle rows, last row
  // to cursor); rect mode fills the bounding box. Endpoints are inclusive, matching
  // the server's read extraction.
  function drawSelection(p, ctx) {
    let a = p.sel.anchor, b = p.sel.cursor;
    if (b.y < a.y || (b.y === a.y && b.x < a.x)) { const t = a; a = b; b = t; }
    ctx.fillStyle = SEL_FILL;
    if (p.sel.rect) {
      const x0 = Math.min(a.x, b.x), x1 = Math.max(a.x, b.x);
      ctx.fillRect(x0 * cellW, a.y * cellH, (x1 - x0 + 1) * cellW, (b.y - a.y + 1) * cellH);
      return;
    }
    for (let y = a.y; y <= b.y; y++) {
      const sx = (y === a.y) ? a.x : 0;
      const ex = (y === b.y) ? b.x : p.W - 1;
      ctx.fillRect(sx * cellW, y * cellH, (ex - sx + 1) * cellW, cellH);
    }
  }

