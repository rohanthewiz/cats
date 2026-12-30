// The terminal painter's incremental path (18-render.js).
//
// A pane_diff repaints only the rows it touched — see paint/drawBand. The
// invariant that makes that safe is simple to state and easy to break:
//
//   after any sequence of frames and diffs, the canvas must hold EXACTLY the
//   pixels a from-scratch full draw of the same state would produce.
//
// So this test runs the real painter (and the real pane_diff handler) against
// a fake 2D context that rasterizes into a pixel grid, applies a few hundred
// random diffs, and after each one compares the incrementally-maintained
// canvas with a fresh canvas that got one full draw().
//
// The raster records LAYERING, not just the top color: a translucent fill or a
// glyph composites onto what was underneath, so each pixel's value is the
// stack of paints that reached it. That is what makes the comparison strict
// enough to matter — the two ways a band repaint goes wrong in a real browser
// are a glyph drawn twice (its antialiased edges darken) and a translucent
// overlay stacked twice (the scrollbar track creeps toward white), and both
// show up here as a different stack, not as the same color.
//
// Glyph boxes overhang their cell by a pixel on every side, and background
// rects overshoot by half a cell pixel the way the real ones do, so the
// neighbour-row bookkeeping in drawBand is exercised rather than assumed.

import { loadFns, ok, eq, report } from "./testutil.mjs";

const CELL_W = 8, CELL_H = 16;

// ---- a fake canvas ----------------------------------------------------------

function fakeCanvas(w, h) {
  const canvas = { width: w, height: h };
  const px = new Array(w * h).fill("");
  const stats = { font: 0, fill: 0, text: 0 };
  let st = { fillStyle: "#000", strokeStyle: "#000", font: "", globalAlpha: 1,
    lineWidth: 1, textBaseline: "alphabetic", t: [1, 1, 0, 0], clip: null };
  const stack = [];
  let path = null, quads = [], at = [0, 0];

  // Device-space rect from user space: scale + translate only, which is all
  // the painter ever installs.
  const dev = (x, y, w2, h2) => {
    const [a, d, e, f] = st.t;
    return [x * a + e, y * d + f, (x + w2) * a + e, (y + h2) * d + f];
  };
  // How much of pixel i the span a..b covers, 0 to 1. A sliver under a thousandth
  // is rounding in the transform, not coverage.
  const cover = (i, a, b) => {
    const c = Math.min(i + 1, b) - Math.max(i, a);
    return c < 0.001 ? 0 : c > 0.999 ? 1 : c;
  };
  // A pixel the rect covers in part keeps some of what was under it, as a real
  // canvas's does, so there the paint is added to the stack with its share. That is
  // what shows a clip whose edge falls between two pixels: painting the same thing
  // through it a second time does not give the same pixel.
  function paint(r, tag) {
    let [x0, y0, x1, y1] = r;
    if (st.clip) {
      x0 = Math.max(x0, st.clip[0]); y0 = Math.max(y0, st.clip[1]);
      x1 = Math.min(x1, st.clip[2]); y1 = Math.min(y1, st.clip[3]);
    }
    const opaque = st.globalAlpha === 1 && !/^rgba/.test(tag);
    for (let y = Math.max(0, Math.floor(y0)); y < Math.min(h, Math.ceil(y1)); y++) {
      for (let x = Math.max(0, Math.floor(x0)); x < Math.min(w, Math.ceil(x1)); x++) {
        const share = cover(y, y0, y1) * cover(x, x0, x1);
        if (!share) continue;
        const i = y * w + x;
        const v = (st.globalAlpha === 1 ? tag : `${tag}@${st.globalAlpha}`) + (share < 1 ? `%${share.toFixed(2)}` : "");
        px[i] = opaque && share === 1 && !/^(glyph|img)/.test(tag) ? v : `${px[i]}+${v}`;
      }
    }
  }

  const ctx = {
    get fillStyle() { return st.fillStyle; },
    set fillStyle(v) { stats.fill++; st.fillStyle = v; },
    get font() { return st.font; },
    set font(v) { stats.font++; st.font = v; },
    get strokeStyle() { return st.strokeStyle; }, set strokeStyle(v) { st.strokeStyle = v; },
    get globalAlpha() { return st.globalAlpha; }, set globalAlpha(v) { st.globalAlpha = v; },
    get lineWidth() { return st.lineWidth; }, set lineWidth(v) { st.lineWidth = v; },
    get textBaseline() { return st.textBaseline; }, set textBaseline(v) { st.textBaseline = v; },
    setTransform(a, _b, _c, d, e, f) { st.t = [a, d, e, f]; },
    save() { stack.push({ ...st, t: [...st.t] }); },
    restore() { if (stack.length) st = stack.pop(); },
    beginPath() { path = null; quads = []; },
    // Enough of a path for the curly underline: each curve is kept as the box
    // its ink covers (a quadratic peaks at half its control point's height,
    // plus half the pen), and stroke() paints the boxes.
    moveTo(x, y) { at = [x, y]; },
    quadraticCurveTo(cx, cy, x, y) {
      const peak = at[1] + (cy - at[1]) / 2, lw = st.lineWidth / 2;
      quads.push([at[0], Math.min(at[1], peak) - lw, x, Math.max(at[1], peak) + lw]);
      at = [x, y];
    },
    stroke() {
      for (const [x0, y0, x1, y1] of quads) paint(dev(x0, y0, x1 - x0, y1 - y0), "curl:" + st.strokeStyle);
    },
    rect(x, y, w2, h2) { path = dev(x, y, w2, h2); },
    clip() {
      if (!path) return;
      st.clip = st.clip ? [Math.max(st.clip[0], path[0]), Math.max(st.clip[1], path[1]),
        Math.min(st.clip[2], path[2]), Math.min(st.clip[3], path[3])] : path;
    },
    fillRect(x, y, w2, h2) { paint(dev(x, y, w2, h2), String(st.fillStyle)); },
    // A picture may have see-through parts, so like a glyph it adds to the stack.
    drawImage(bmp, sx, sy, sw, sh, x, y, w2, h2) { paint(dev(x, y, w2, h2), `img:${bmp.name}:${sx},${sy},${sw},${sh}`); },
    strokeRect(x, y, w2, h2) { paint(dev(x, y, w2, h2), "stroke:" + st.strokeStyle); },
    fillText(ch, x, y) {
      stats.text++;
      const wide = ch.codePointAt(0) > 0x2e80 ? 2 : 1;
      // One pixel of overhang on every side: italics lean, descenders drop.
      paint(dev(x - 1, y - 2, CELL_W * wide + 2, CELL_H + 2), `glyph:${ch}:${st.font}:${st.fillStyle}`);
    },
  };
  canvas.getContext = () => ctx;
  return { canvas, ctx, px, stats };
}

// ---- the painter, lifted ----------------------------------------------------

const frames = [];
const raf = (fn) => { frames.push(fn); };
const flush = () => { while (frames.length) frames.shift()(); };

const env = {
  dpr: 1, cellW: CELL_W, cellH: CELL_H, agentGrid: null, termFontPx: () => 13,
  THEME_FG: 0xd6ddd6, THEME_BG: 0x1f2420,
  SEL_FILL: "rgba(88,204,140,0.30)", CM_CURSOR: "rgba(122,220,170,0.95)",
  SCROLL_THUMB: "rgba(122,220,170,0.6)", SCROLL_THUMB_IDLE: "rgba(255,255,255,0.25)",
  winFocused: true, requestAnimationFrame: raf,
  cellFontsPx: 0, cellFontsTab: null,
  panes: new Map(),
  // Single-line consts with trailing comments, which sliceConst cannot lift.
  SB_W: 6, PAD_X: 6, PAD_Y: 4, IMG_UNDER_CELLS: -(2 ** 30),
  // Three pictures that have loaded; images.test.mjs is about how they get here.
  imgCache: new Map(["a", "b", "c"].map((name) => [name, { bmp: { name, width: 30, height: 20 }, bytes: 2400, tries: 1 }])),
  loadImage: (_, key) => { throw new Error("tried to load " + key); },
};
let current = null; // the pane onMessage's pane() hands back
env.pane = () => current;

const R = loadFns({
  files: ["01-bootstrap.js", "02-color.js", "03-layout.js", "18-images.js", "18-render.js", "19-messages.js"],
  names: ["scheduleDraw", "markRow", "requestPaint", "paint", "cursorRow", "beginFrame", "draw",
    "drawBand", "paintCells", "paintLines", "drawUnderline", "cursorShape", "drawCursor", "blockShape", "drawBlock", "cellFonts", "drawOverlays", "hasScrollbar", "drawScrollbar",
    "drawCopyCursor", "drawSelection", "rgbOf", "css", "blend", "dimCss", "onMessage",
    "setImages", "imageFor", "drawImages", "sameScroll", "setInset", "outsizedFrame", "placePane"],
  consts: ["M_BOLD", "M_LINES", "UL_SINGLE", "BLANK_CELL", "COLOR_CACHE_MAX", "cssCache", "MIN_INSET_SCALE"],
  env,
  stubs: ["findOutput"], // the find bar's hook in onMessage; no pane here has one open
  lets: ["cellFontsPx", "cellFontsTab"],
});

// ---- a deterministic random terminal ----------------------------------------

let seed = 7;
// Math.imul keeps the LCG in 32-bit integer arithmetic; a plain multiply
// overflows a double's 53-bit mantissa and collapses into a short cycle.
const rnd = (n) => { seed = (Math.imul(seed, 1103515245) + 12345) & 0x7fffffff; return seed % n; };
const COLORS = [0, 0, 0, 0x02c04040, 0x0240c040, 0x024040c0, 0x02808080];
// ▀ ▓ ▚ are block elements, painted as rects rather than text (blockShape),
// so the band path has to reproduce them too.
const GLYPHS = ["a", "b", "x", " ", " ", "─", "│", "界", "🍏", "_", "▀", "▓", "▚"];
function randCell() {
  const s = GLYPHS[rnd(GLYPHS.length)];
  const c = { s };
  const f = COLORS[rnd(COLORS.length)], b = COLORS[rnd(COLORS.length)];
  if (f) c.f = f;
  if (b) c.b = b;
  // 0x8 underlined, 0x100 struck through, 0x200 overlined, and some of them reversed,
  // dim or hidden.
  const m = [0, 0, 0, 0x1, 0x2, 0x4, 0x5, 0x8, 0x8, 0x40, 0x48, 0x80, 0x88, 0x100, 0x10a, 0x200, 0x308][rnd(17)];
  if (m) c.m = m;
  if (m & 0x8) {
    const u = [0, 0, 2, 3, 4, 5][rnd(6)], uc = COLORS[rnd(COLORS.length)];
    if (u) c.u = u;
    if (uc) c.uc = uc;
  }
  if (!rnd(15)) c.h = 1;
  return c;
}

// randImages is up to three pictures, in every layer and hanging off every edge.
function randImages(W, H) {
  const out = [];
  for (let n = rnd(4); n > 0; n--) {
    const im = { id: n, key: "abc"[rnd(3)], x: rnd(W + 4) - 4 + rnd(4) / 4, y: rnd(H + 3) - 3 + rnd(4) / 4, w: 1 + rnd(10), h: 1 + rnd(6) };
    const z = [0, 0, 5, -1, -7, -(2 ** 30) - 1][rnd(6)];
    if (z) im.z = z;
    if (!rnd(3)) im.src = [1, 2, 10, 12];
    out.push(im);
  }
  return out.sort((a, b) => (a.z || 0) - (b.z || 0));
}

function newTestPane(W, H) {
  const { canvas, ctx, px, stats } = fakeCanvas(W * CELL_W, H * CELL_H);
  const p = { id: "p1", canvas, ctx, px, stats, W, H, cells: [], links: [],
    cur: { x: 0, y: 0, vis: true }, info: { focused: true },
    defFg: 0x02d0d0d0, defBg: 0x02101010, scroll: { off: 0, max: 40, rows: H },
    modes: { alt: false }, sel: null, cm: null, dirty: false,
    full: true, rows: new Set(), curRow: -1, curCol: -1 };
  R.setInset(p, W * CELL_W, H * CELL_H);
  for (let i = 0; i < W * H; i++) p.cells.push(randCell());
  return p;
}

// reference draws the pane's CURRENT state from scratch on a fresh canvas.
function reference(p) {
  const { canvas, ctx, px } = fakeCanvas(p.canvas.width, p.canvas.height);
  const q = { ...p, canvas, ctx, rows: new Set() };
  R.draw(q);
  return px;
}

function firstDiff(a, b, w) {
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return `pixel (${i % w},${(i / w) | 0}): ${a[i]} vs ${b[i]}`;
  return null;
}

// ---- incremental == full, over a random walk --------------------------------

{
  // A size whose inset scale puts the rows on fractions of a pixel. At 24x12 each
  // row came out exactly 15 pixels tall, and a band with a soft edge passed.
  const W = 23, H = 11;
  const p = newTestPane(W, H);
  ok((p.gs * CELL_H) % 1 > 0.01, `the walk's rows fall between pixels (${p.gs * CELL_H})`);
  current = p;
  R.scheduleDraw(p); flush();
  eq(firstDiff(p.px, reference(p), p.canvas.width), null, "the first full draw matches the reference");

  let partial = 0, pictured = 0, mismatches = 0, firstBad = null;
  for (let step = 0; step < 300; step++) {
    const cells = [];
    const kind = rnd(10);
    // Mostly small diffs on a row or two (the case being optimized), some
    // wider ones that must take the full-draw fallback, some with no cells.
    const nrows = kind < 7 ? 1 + rnd(2) : kind < 9 ? 0 : H;
    const rowsHit = new Set();
    while (rowsHit.size < nrows) rowsHit.add(rnd(H));
    for (const y of [...rowsHit].sort((a, b) => a - b)) {
      const n = 1 + rnd(W);
      const xs = new Set();
      while (xs.size < n) xs.add(rnd(W));
      for (const x of [...xs].sort((a, b) => a - b)) cells.push({ i: y * W + x, ...randCell() });
    }
    const msg = { t: "pane_diff", pane: "p1", cells };
    if (rnd(3) === 0) msg.cur = { x: rnd(W), y: rnd(H), vis: rnd(5) !== 0, shape: rnd(7) };
    // A cursor that changes shape where it stands, as an editor's does.
    else if (rnd(4) === 0 && p.cur) msg.cur = { ...p.cur, shape: rnd(7) };
    // Keep scroll mostly steady so the band path runs; move it sometimes.
    msg.scroll = rnd(12) === 0 ? { off: rnd(5), max: 40, rows: H } : p.scroll;
    // A finished selection and copy-mode come and go through scheduleDraw,
    // exactly like the real mouse/keyboard paths.
    if (rnd(25) === 0) { p.sel = p.sel ? null : { anchor: { x: 2, y: 3 }, cursor: { x: 9, y: 6 }, done: true }; R.scheduleDraw(p); }
    if (rnd(40) === 0) { p.cm = p.cm ? null : { cursor: { x: rnd(W), y: rnd(H) } }; R.scheduleDraw(p); }

    // Pictures come, move and go now and then, and stay put under the rest.
    if (rnd(10) === 0) msg.images = randImages(W, H);
    if (p.images && p.images.length && !msg.images) pictured++;

    const before = p.stats.text;
    R.onMessage(msg);
    const wasFull = p.full;
    flush();
    if (!wasFull && p.stats.text - before < W * H / 2) partial++;
    const d = firstDiff(p.px, reference(p), p.canvas.width);
    if (d) { mismatches++; if (!firstBad) firstBad = `step ${step}: ${d}`; }
  }
  eq(firstBad, null, "every incremental repaint matches a from-scratch full draw");
  eq(mismatches, 0, "no step diverged");
  ok(pictured > 100, `many of them with a picture on screen (${pictured})`);
  ok(partial > 100, `most small diffs took the band path (${partial} of 300)`);
}

// ---- a small diff paints a small amount -------------------------------------

{
  const W = 80, H = 40;
  const p = newTestPane(W, H);
  current = p;
  R.scheduleDraw(p); flush();
  const full = p.stats.text;
  const before = p.stats.text;
  R.onMessage({ t: "pane_diff", pane: "p1", cells: [{ i: 5 * W + 3, s: "z" }], scroll: p.scroll });
  flush();
  const spent = p.stats.text - before;
  ok(full > 1000, `a full draw of a busy 80x40 pane is thousands of glyphs (${full})`);
  ok(spent <= 5 * W, `a one-cell diff repaints at most five rows of glyphs (${spent})`);
}

// ---- a shifted diff scrolls the grid before its cells land -------------------

{
  const W = 10, H = 6;
  const p = newTestPane(W, H);
  current = p;
  R.scheduleDraw(p); flush();
  const before = p.cells.slice();
  // Two lines scrolled off the top, one new line printed on the first vacated
  // row, the second vacated row left blank.
  const cells = [{ i: (H - 2) * W, s: "n" }, { i: (H - 2) * W + 1, s: "w" }];
  R.onMessage({ t: "pane_diff", pane: "p1", shift: 2, cells, scroll: p.scroll });
  const want = before.slice(2 * W).concat(new Array(2 * W).fill({ s: " " }));
  want[(H - 2) * W] = cells[0]; want[(H - 2) * W + 1] = cells[1];
  let bad = null;
  for (let i = 0; i < W * H; i++) {
    const a = p.cells[i], b = want[i];
    if (a.s !== b.s || (a.f || 0) !== (b.f || 0) || (a.b || 0) !== (b.b || 0) || (a.m || 0) !== (b.m || 0)) { bad = i; break; }
  }
  eq(bad, null, "row r holds old row r+2, the vacated rows are blank, and the diff's cells land on top");
  eq(p.cells.length, W * H, "the grid keeps its size");
  ok(p.full, "a shift asks for a full repaint");
  flush();
  eq(firstDiff(p.px, reference(p), p.canvas.width), null, "…which matches a from-scratch draw");
}

// ---- underlines, strikethrough, overline and the cursor's shape ---------------
//
// The walk above proves the band path draws lines the way a full draw does.
// These prove what a line looks like.

{
  const FG = "rgb(208,208,208)", RED = "rgb(255,0,0)";
  // rowOf draws one row of cells and returns a reader for its pixels.
  const rowOf = (cells, extra = {}) => {
    const W = cells.length;
    const { canvas, ctx, px } = fakeCanvas(W * CELL_W, CELL_H);
    const p = { id: "pl", canvas, ctx, W, H: 1, cells, links: [], cur: null, info: { focused: true },
      defFg: 0x02d0d0d0, defBg: 0x02101010, scroll: null, modes: { alt: false }, sel: null, cm: null,
      gs: 1, ox: 0, oy: 0, rows: new Set(), ...extra };
    R.draw(p);
    // The topmost paint at (x, y) that covers at least half of it: what the eye
    // sees there.
    return (x, y) => px[y * canvas.width + x].split("+").filter((s) => !/%0\.[0-4]/.test(s)).pop().replace(/%.*/, "");
  };
  // inked lists the rows of pixels of column x painted in the ink.
  const inked = (at, x, ink) => { const ys = []; for (let y = 0; y < CELL_H; y++) if (at(x, y) === ink) ys.push(y); return ys; };
  // across is one row of pixels as a string: # where the ink is.
  const across = (at, y, n, ink) => { let s = ""; for (let x = 0; x < n * CELL_W; x++) s += at(x, y) === ink ? "#" : "."; return s; };
  const U = 0x8, X = 0x100, SP = (o) => ({ s: " ", ...o }), LINE = CELL_H - 2;

  let at = rowOf([SP({ m: U })]);
  eq(inked(at, 3, FG), [LINE], "a plain underline is one line, in the text's colour");
  at = rowOf([SP({ m: U, u: 2 })]);
  eq(inked(at, 3, FG), [LINE - 2, LINE], "a double one is two, with a gap between");
  at = rowOf([SP({ m: U, u: 9 })]);
  eq(inked(at, 3, FG), [LINE], "a kind this page does not know is a plain line");
  at = rowOf([SP({ m: U, u: 5 }), SP({ m: U, u: 5 })]);
  eq(across(at, LINE, 2, FG), "#####...#####...", "dashed is a dash per cell, in step across cells");
  at = rowOf([SP({ m: U, u: 4 })]);
  eq(across(at, LINE, 1, FG).match(/#+/g).length, 3, "dotted is three dots per cell");
  at = rowOf([SP({ m: U, u: 3 }), SP({ m: U, u: 3 })]);
  const curl = inked(at, 1, "curl:" + FG).concat(inked(at, 5, "curl:" + FG)).sort((a, b) => a - b);
  ok(curl.length > 2 && curl[0] >= CELL_H - 4 && curl[curl.length - 1] < CELL_H,
    `a curl swings to both sides of the line and stays in its own row (${curl})`);

  // The colour of a line.
  at = rowOf([SP({ m: U, uc: 0x02ff0000 })]);
  eq(inked(at, 3, RED), [LINE], "an underline takes its own colour when it has one");
  at = rowOf([SP({ m: U | 0x2, uc: 0x02ff0000 })]);
  eq(inked(at, 3, R.dimCss(0x02ff0000, 0x02101010)), [LINE], "…faded with its text when dim");
  at = rowOf([SP({ m: U | 0x40, f: 0x02ff0000, b: 0x020000ff })]);
  eq(inked(at, 3, "rgb(0,0,255)"), [LINE], "reversed, the line follows the text, which is now the old background");
  at = rowOf([SP({ m: U | 0x80 })]);
  eq(inked(at, 3, FG), [], "hidden text shows no line either");

  // Strikethrough. The font is 13px in a 16px cell, and its lowercase letters
  // are centred 6-7px down, above the middle of the cell.
  const STRIKE = 6;
  at = rowOf([SP({ m: X })]);
  eq(inked(at, 3, FG), [STRIKE], "strikethrough is a line through the letters");
  at = rowOf([SP({ m: X | U, uc: 0x02ff0000 })]);
  eq([inked(at, 3, FG), inked(at, 3, RED)], [[STRIKE], [LINE]], "…in the text's colour, whatever the underline's is");

  // Overline, and concealed text.
  const O = 0x200;
  at = rowOf([SP({ m: O }), SP({ m: O }), SP()]);
  eq([inked(at, 3, FG), across(at, 0, 3, FG)], [[0], "#".repeat(16) + "........"], "an overline is one line along the top of its cells");
  at = rowOf([SP({ m: O | U | X })]);
  eq(inked(at, 3, FG), [0, STRIKE, LINE], "all three lines at once");
  at = rowOf([{ s: "q", m: 0x80 | O | U | X, b: 0x02ff0000 }]);
  eq([...new Set(Array.from({ length: CELL_W * CELL_H }, (_, i) => at(i % CELL_W, Math.floor(i / CELL_W))))], [RED],
    "concealed text is its background and nothing else");

  // Runs.
  at = rowOf([{ s: "a", m: U }, SP({ m: U }), { s: "b", m: U }, SP()]);
  eq(across(at, LINE, 4, FG), "#".repeat(24) + ".".repeat(8), "a line runs on under a space and stops where the style does");
  at = rowOf([SP({ m: U, uc: 0x02ff0000 }), SP({ m: U })]);
  eq([across(at, LINE, 2, RED), across(at, LINE, 2, FG)], ["########........", "........########"],
    "two colours side by side are two runs");
  at = rowOf([{ s: "a", h: 1 }, SP({ h: 1 })]);
  eq(across(at, LINE, 2, FG), "########........", "a link's line stays under its text");
  at = rowOf([{ s: "a", h: 1, m: U, uc: 0x02ff0000 }]);
  eq(across(at, LINE, 1, RED), "########", "a link the program underlined keeps the program's line");

  // The cursor.
  const cursor = (shape) => rowOf([SP(), SP()], { cur: { x: 1, y: 0, vis: true, shape } });
  const cells = (at) => { let n = 0; for (let y = 0; y < CELL_H; y++) for (let x = 0; x < 2 * CELL_W; x++) if (at(x, y).startsWith(FG)) n++; return n; };
  for (const s of [5, 6]) {
    at = cursor(s);
    eq([across(at, 0, 2, FG), cells(at)], ["........##......", 2 * CELL_H], `shape ${s} is a bar at the cell's left edge`);
  }
  for (const s of [3, 4]) {
    at = cursor(s);
    eq([inked(at, CELL_W, FG), cells(at)], [[CELL_H - 2, CELL_H - 1], 2 * CELL_W], `shape ${s} is a line under the cell`);
  }
  for (const s of [undefined, 0, 1, 2, 7]) {
    at = cursor(s);
    eq([at(CELL_W, 0), cells(at)], [FG + "@0.7", CELL_W * CELL_H], `shape ${s} is a block that lets its character show`);
  }
}

// ---- where a picture goes in the stack ----------------------------------------
{
  const W = 4, H = 2, FG = "rgb(208,208,208)", BG = "rgb(16,16,16)", RED = "rgb(255,0,0)";
  const stackAt = (images, x, y) => {
    const { canvas, ctx, px } = fakeCanvas((W + 1) * CELL_W, H * CELL_H); // a margin of one cell on the right
    const cells = new Array(W * H).fill({ s: " " });
    cells[0] = { s: "q", b: 0x02ff0000 };
    R.draw({ id: "pi", canvas, ctx, W, H, cells, links: [], cur: { x: 0, y: 0, vis: true }, info: { focused: true },
      defFg: 0x02d0d0d0, defBg: 0x02101010, scroll: null, modes: { alt: false }, sel: null, cm: null,
      gs: 1, ox: 0, oy: 0, rows: new Set(), images });
    return px[y * canvas.width + x].split("+").map((s) => s.split(":").slice(0, 2).join(":"));
  };
  const pic = (z, o = {}) => [{ id: 1, key: "a", x: 0, y: 0, w: W, h: H, z, ...o }];
  const cursor = FG + "@0.7";
  eq(stackAt(pic(0), 3, 8), [RED, "glyph:q", "img:a", cursor], "z 0 is over the text and under the cursor");
  eq(stackAt(pic(-1), 3, 8), [RED, "img:a", "glyph:q", cursor], "z -1 is under the text and over the background");
  eq(stackAt(pic(-(2 ** 30)), 3, 8), [RED, "img:a", "glyph:q", cursor], "…down to the protocol's limit");
  // An opaque background hides what is under it, so look at both kinds of cell.
  eq(stackAt(pic(-(2 ** 30) - 1), 3, 8), [RED, "glyph:q", cursor], "past it, a cell's own background covers the picture");
  eq(stackAt(pic(-(2 ** 30) - 1), 3 * CELL_W, 8), [BG, "img:a"], "…and the pane's does not");
  eq(stackAt(pic(0, { x: 2, w: 9 }), W * CELL_W + 2, 8), [BG], "a picture wider than the grid stops at its edge");
  eq(stackAt(pic(0, { key: "zz" }), 3, 8), [RED, "glyph:q", cursor], "one that has not loaded leaves the text alone");
}

// A cursor that changes shape without moving, and with no cell changed, is
// repainted: the walk covers it at random, this says it on its own.
{
  const p = newTestPane(10, 8);
  p.cur = { x: 4, y: 3, vis: true, shape: 6 };
  current = p;
  R.scheduleDraw(p); flush();
  const text = p.stats.text;
  R.onMessage({ t: "pane_diff", pane: "p1", cells: [], cur: { x: 4, y: 3, vis: true, shape: 2 }, scroll: p.scroll });
  flush();
  ok(p.stats.text > text, "a bar that became a block is repainted");
  eq(firstDiff(p.px, reference(p), p.canvas.width), null, "…to what a full draw gives");
  const again = p.stats.text;
  R.onMessage({ t: "pane_diff", pane: "p1", cells: [], cur: { x: 4, y: 3, vis: true, shape: 2 }, scroll: p.scroll });
  flush();
  eq(p.stats.text, again, "a cursor that did not change repaints nothing");
}

// ---- canvas state is written only when it changes ---------------------------

{
  const W = 40, H = 10;
  const p = newTestPane(W, H);
  for (let i = 0; i < W * H; i++) p.cells[i] = { s: "q" }; // one font, one color, no bg
  p.cur = null; p.scroll = null;
  current = p;
  const f0 = p.stats.font, c0 = p.stats.fill;
  R.scheduleDraw(p); flush();
  eq(p.stats.font - f0, 1, "a screen of uniform text sets the font once");
  ok(p.stats.fill - c0 <= 2, `…and the fill style at most twice (margin + text): ${p.stats.fill - c0}`);
}

// ---- the color caches hand back the same string ------------------------------

{
  ok(R.css(0x02123456) === R.css(0x02123456), "css() returns the identical string for the same color");
  eq(R.css(0x02123456), "rgb(18,52,86)", "…and it is still the right string");
  eq(R.dimCss(0x02ffffff, 0x02000000), R.blend(0x02ffffff, 0x02000000, 0.5), "dimCss is blend at 0.5");
}

// ---- a relayout that does not resize leaves the backing store alone ----------

{
  let writes = 0;
  const canvas = { style: {}, _w: 0, _h: 0,
    get width() { return this._w; }, set width(v) { writes++; this._w = v; },
    get height() { return this._h; }, set height(v) { writes++; this._h = v; } };
  const p = { el: { style: {} }, chrome: { style: {} }, canvas };
  R.placePane(p, [0, 0, 40, 20], [0, 1, 40, 19]);
  eq(writes, 2, "the first placement sizes the canvas");
  R.placePane(p, [0, 0, 40, 20], [0, 1, 40, 19]);
  eq(writes, 2, "placing it again at the same size does not reallocate it");
  R.placePane(p, [0, 0, 41, 20], [0, 1, 41, 19]);
  eq(writes, 3, "a width change resizes only the width");
}

// ---- block elements are cell geometry, not font glyphs ------------------------
//
// catctl pair's QR is drawn in ▀ cells; a scanner needs the upper and lower
// module to be exactly half the cell each, with nothing between lines. Drawn
// with fillText, the font's ▀ covered less than half the line and a 1px seam
// of background ran between rows, and phones could not read the code.

{
  eq(R.blockShape("a".charCodeAt(0)), null, "ordinary text is not a block element");
  eq(R.blockShape(0x2500), null, "box-drawing (─) still goes to the font");
  eq(R.blockShape(0x2580).rects, [[0, 0, 1, 0.5]], "▀ is the upper half");
  eq(R.blockShape(0x2584).rects, [[0, 0.5, 1, 1]], "▄ is the lower half");
  eq(R.blockShape(0x2581).rects, [[0, 7 / 8, 1, 1]], "▁ is the lower eighth");
  eq(R.blockShape(0x2588).rects, [[0, 0, 1, 1]], "█ is the whole cell");
  eq(R.blockShape(0x258c).rects, [[0, 0, 0.5, 1]], "▌ is the left half");
  eq(R.blockShape(0x258f).rects, [[0, 0, 1 / 8, 1]], "▏ is the left eighth");
  eq(R.blockShape(0x2590).rects, [[0.5, 0, 1, 1]], "▐ is the right half");
  eq(R.blockShape(0x2592).shade, 0.5, "▒ is a half-and-half mix");
  eq(R.blockShape(0x2599).rects, [[0, 0, 0.5, 0.5], [0, 0.5, 0.5, 1], [0.5, 0.5, 1, 1]], "▙ is UL+LL+LR");
  eq(R.blockShape(0x259e).rects, [[0.5, 0, 1, 0.5], [0, 0.5, 0.5, 1]], "▞ is UR+LL");
  eq(R.blockShape(0x259f).rects.length, 3, "▟ is three quadrants");
  eq(R.blockShape(0x25a0), null, "the range ends at U+259F");

  // A column of ▀ cells, black on white: every cell must read as exactly
  // CELL_H/2 rows of fg over CELL_H/2 rows of bg, with no glyph drawn.
  const W = 2, H = 3;
  const { canvas, ctx, px, stats } = fakeCanvas(W * CELL_W, H * CELL_H);
  const dark = 0x02000000, light = 0x02ffffff;
  const p = { id: "pq", canvas, ctx, W, H, cells: [], links: [], cur: null, info: { focused: false },
    defFg: 0x02d0d0d0, defBg: 0x02101010, scroll: null, modes: { alt: false }, sel: null, cm: null,
    gs: 1, ox: 0, oy: 0, rows: new Set() };
  for (let i = 0; i < W * H; i++) p.cells.push({ s: "▀", f: dark, b: light });
  R.draw(p);
  eq(stats.text, 0, "no ▀ went through fillText");
  const col = [];
  for (let y = 0; y < H * CELL_H; y++) col.push(px[y * canvas.width + 3]);
  const want = [];
  for (let r = 0; r < H; r++) for (let y = 0; y < CELL_H; y++) want.push(R.css(y < CELL_H / 2 ? dark : light));
  eq(col.join("|"), want.join("|"), "each ▀ row is half fg, half bg, with no seam between lines");
}

report("render");
