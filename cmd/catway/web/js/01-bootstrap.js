  const PV = 1, LINE = 1.25;
  // Terminal type size. ⌘+/⌘-/⌘0 rescale it (see setFontSize); it is a per-
  // browser display preference, so it lives in localStorage rather than in the
  // session the server persists.
  const FONT_DEFAULT = 14, FONT_MIN = 9, FONT_MAX = 32, FONT_KEY = "cats.font_px";
  // Ctrl+wheel travel per font step (px) — under one mouse notch, so a single
  // click of the wheel is one point, while a trackpad has to move a little.
  const FONT_WHEEL_PX = 40;
  let FONT_PX = FONT_DEFAULT;
  try {
    const stored = parseInt(localStorage.getItem(FONT_KEY), 10);
    if (stored >= FONT_MIN && stored <= FONT_MAX) FONT_PX = stored;
  } catch (e) { /* storage disabled (private mode / file://) — keep the default */ }
  // config.json's ui.font_px, when set, wins over this browser's own memory: it
  // is how the size follows the user to another browser or the Mac app. The
  // file only says anything once someone chose a size (⌘+/⌘- write it back —
  // see persistUIPref), so a fresh install still starts from localStorage.
  {
    const filePx = (window.__catsUI || {}).font_px;
    if (filePx >= FONT_MIN && filePx <= FONT_MAX) FONT_PX = filePx;
  }
  // The agent grid (43-agentgrid.js) has a type size of its own, because eight
  // terminals at the size one is comfortable at are about forty columns each.
  // agentGrid is the last layout's agent_grid, null while the grid is off, and
  // termFontPx is what everything that draws or measures terminal text asks:
  // FONT_PX itself stays the workspace's size, and with it the sidebar's zoom.
  const GRID_FONT_DEFAULT = 10, GRID_FONT_MIN = 7, GRID_FONT_KEY = "cats.grid_font_px";
  let gridFontPx = GRID_FONT_DEFAULT, agentGrid = null;
  // paneFill is the last layout's fill, null unless one pane has the whole window
  // (43-fill.js). The layout sets at most one of the two.
  let paneFill = null;
  try {
    const stored = parseInt(localStorage.getItem(GRID_FONT_KEY), 10);
    if (stored >= GRID_FONT_MIN && stored <= FONT_MAX) gridFontPx = stored;
  } catch (e) { /* storage disabled — keep the default */ }
  function termFontPx() { return agentGrid ? gridFontPx : FONT_PX; }
  // GRID_FRAME is the thickness, in px a side, of the yellow border the pane
  // area wears while the grid is on (32-agentgrid.css). It lives here and is
  // handed to the stylesheet, not the other way round, because it takes room
  // from the terminals: cellsAt has to subtract it for a grid that is not up yet.
  const GRID_FRAME = 2;
  document.documentElement.style.setProperty("--grid-frame", GRID_FRAME + "px");

  // ---- Per-aside zoom ----
  // The two side columns — the left sidebar (#sidebar) and the right chat
  // panel (#chat), both <aside> — each carry a zoom of their own, in percent.
  // It MULTIPLIES the font zoom rather than replacing it:
  //
  //   column scale = uiZoom (FONT_PX / 14)  ×  aside zoom (pct / 100)
  //                  └ ⌘+ over the panes ┘    └ ⌘+ / Ctrl+wheel over the column ┘
  //
  // so the one gesture everybody already knows still grows the whole window
  // together, and the same gesture made over a column adjusts just that
  // column against it. Keeping the font zoom as a factor (instead of letting
  // each column own an absolute size) is what keeps the previous behaviour
  // intact for anyone who never zooms a column: both factors default to 100.
  //
  // Percent ints, not ratios, because that is what config.json stores (an
  // all-int "ui" section where 0 means unset) and a 10% step is the browser's
  // own page-zoom granularity. Bounds mirror config.go's UIAsideZoomMin/Max.
  const ASIDE_ZOOM_DEFAULT = 100, ASIDE_ZOOM_MIN = 50, ASIDE_ZOOM_MAX = 250, ASIDE_ZOOM_STEP = 10;
  // One record per column. `cssVar` is the ratio the stylesheet multiplies
  // into that column's scale (01-theme.css); `key` / `pref` are where it is
  // remembered — this browser's localStorage, and config.json's ui section.
  // attachAsideZoom adds `el`, the column's element, once it is wired.
  const asideZooms = {
    sidebar: { pct: ASIDE_ZOOM_DEFAULT, key: "cats.sidebar_zoom", pref: "sidebar_zoom", cssVar: "--sb-zoom" },
    chat: { pct: ASIDE_ZOOM_DEFAULT, key: "cats.chat_zoom", pref: "chat_zoom", cssVar: "--chat-zoom" },
  };
  // Same precedence as the font size above: built-in default, then this
  // browser's memory, then the file when it says anything.
  for (const name of Object.keys(asideZooms)) {
    const z = asideZooms[name];
    try {
      const stored = parseInt(localStorage.getItem(z.key), 10);
      if (stored >= ASIDE_ZOOM_MIN && stored <= ASIDE_ZOOM_MAX) z.pct = stored;
    } catch (e) { /* storage disabled — keep the default */ }
    const filePct = (window.__catsUI || {})[z.pref];
    if (filePct >= ASIDE_ZOOM_MIN && filePct <= ASIDE_ZOOM_MAX) z.pct = filePct;
    applyAsideZoom(name);
  }
  // zoomHover names the column under the pointer ("sidebar" / "chat"), or ""
  // over anything else. Kept by pointerenter/leave (attachAsideZoom) rather
  // than looked up per keystroke, because a key event carries no pointer
  // position to look it up from. The Mac app supplies the real cursor
  // position with each chord, which takes precedence — see catsAdjustFont.
  let zoomHover = "";
  applyUIZoom();

  // uiZoom is the font zoom as a ratio of the default size — 1 at 14px, 2 at
  // 28px. The terminal font is the one zoom control cats has (⌘+ / ⌘- /
  // Ctrl+wheel; the browser's own page zoom is suppressed, see 20-keys.js), so
  // whatever else should grow with the panes reads this ratio: today the two
  // side columns, each of which multiplies its own zoom on top (asideZooms).
  function uiZoom() {
    return FONT_PX / FONT_DEFAULT;
  }

  // applyUIZoom publishes uiZoom as the --ui-zoom custom property on <html>.
  // The stylesheet derives --sb-scale (and from it the sidebar's width and
  // every type size inside it) from that one variable, so this single write
  // rescales the whole column; nothing in the sidebar has to be re-rendered.
  //
  //   FONT_PX ─▶ --ui-zoom ─▶ --sb-scale ─▶ sidebar type, icons, indents
  //                     └───▶ --sidebar-w ─▶ #app grid column ─▶ #panes width
  //
  // The last arrow is why callers that change the font must call this BEFORE
  // gridSize(): the pane grid is the space left over once the sidebar has
  // taken its column, so it has to be measured at the new sidebar width.
  function applyUIZoom() {
    document.documentElement.style.setProperty("--ui-zoom", String(uiZoom()));
  }

  const panesEl = document.getElementById("panes");
  const wsListEl = document.getElementById("ws-list");
  const wsGlobalTodoEl = document.getElementById("ws-global-todo");
  const wsCountEl = document.getElementById("ws-count");
  const agentListEl = document.getElementById("agent-list");
  const pluginSecEl = document.getElementById("sec-plugins");
  const pluginListEl = document.getElementById("plugin-list");
  const usageListEl = document.getElementById("usage-list");
  const hostSecEl = document.getElementById("sec-hosts");
  const hostListEl = document.getElementById("host-list");
  const rbSecEl = document.getElementById("sec-runbooks");
  const rbListEl = document.getElementById("rb-list");
  const histSecEl = document.getElementById("sec-history");
  const histListEl = document.getElementById("hist-list");
  const tabbarEl = document.getElementById("tabbar");
  const toastsEl = document.getElementById("toasts");
  const palHintEl = document.getElementById("palhint");
  const pluginsBtnEl = document.getElementById("pluginsbtn");
  const recBtnEl = document.getElementById("recbtn");
  const gridBtnEl = document.getElementById("gridbtn");
  const gearEl = document.getElementById("gear");
  const bannerEl = document.getElementById("banner");
  const splitterEl = document.getElementById("splitter");
  const chatEl = document.getElementById("chat");
  const chatLogEl = document.getElementById("chat-log");
  const chatTitleEl = document.getElementById("chat-title");
  const chatStatusEl = document.getElementById("chat-status");
  const chatInputEl = document.getElementById("chat-input");
  const chatBtnEl = document.getElementById("chatbtn");
  const chatStopEl = document.getElementById("chat-stop");
  const chatClearEl = document.getElementById("chat-clear");
  const dpr = window.devicePixelRatio || 1;
  const measureCtx = document.createElement("canvas").getContext("2d");

  // Canvas colors, read from the theme's CSS custom properties so they follow
  // a theme switch (readThemeVars re-reads them; the literals here are the
  // last-resort fallbacks matching the default theme).
  // THEME_FG/BG: defaults used when a packed cell color is 0 (frame defaults
  // unknown). SEL_FILL: browser-local drag-selection wash (non-mouse panes,
  // §7 read). CM_CURSOR: keyboard copy-mode cursor outline, distinct from the
  // wash. SCROLL_THUMB(_IDLE): the scrollback scrollbar's two thumb states.
  let THEME_FG = 0xd6ddd6, THEME_BG = 0x1f2420;
  let SEL_FILL = "rgba(88,204,140,0.30)";
  let CM_CURSOR = "rgba(122,220,170,0.95)";
  // FIND_FILL, FIND_CURRENT: the find bar's matches, and the outline of the one it
  // is on. Amber where the selection is the accent, so neither passes for the other.
  let FIND_FILL = "rgba(224,182,78,0.38)", FIND_CURRENT = "rgba(224,182,78,0.95)";
  let SCROLL_THUMB = "rgba(122,220,170,0.6)", SCROLL_THUMB_IDLE = "rgba(255,255,255,0.25)";

  // readThemeVars pulls the canvas-side colors out of the effective CSS custom
  // properties. Called at startup and whenever a theme lands (the injected
  // page style, a live "theme" push, the settings modal's preview).
  function readThemeVars() {
    const cs = getComputedStyle(document.documentElement);
    const v = (name) => cs.getPropertyValue(name).trim();
    const packed = (name) => {
      const m = /^#([0-9a-fA-F]{6})$/.exec(v(name));
      return m ? parseInt(m[1], 16) : null;
    };
    THEME_FG = packed("--term-fg") ?? THEME_FG;
    THEME_BG = packed("--term-bg") ?? THEME_BG;
    SEL_FILL = v("--sel-fill") || SEL_FILL;
    CM_CURSOR = v("--cm-cursor") || CM_CURSOR;
    FIND_FILL = v("--find-fill") || FIND_FILL;
    FIND_CURRENT = v("--find-current") || FIND_CURRENT;
    SCROLL_THUMB = v("--scroll-thumb") || SCROLL_THUMB;
    SCROLL_THUMB_IDLE = v("--scroll-thumb-idle") || SCROLL_THUMB_IDLE;
  }
  readThemeVars();

  // applyThemeInline paints a full resolved palette (and optionally a font)
  // as inline :root custom properties — the live-theme path shared by the
  // server's "theme" push and the settings modal's preview. Inline properties
  // sit above the page's baked <style> in the cascade, so the last theme
  // applied always wins, and the canvases re-read their colors and repaint.
  function applyThemeInline(colors, font) {
    const root = document.documentElement;
    for (const k in colors) root.style.setProperty("--" + k, colors[k]);
    if (font) { root.style.fontFamily = font; document.body.style.fontFamily = font; }
    readThemeVars();
    for (const p of panes.values()) scheduleDraw(p);
  }

  // ratatui Modifier bits (cell.m), and M_OVERLINED, which is cats' own.
  const M_BOLD = 0x1, M_DIM = 0x2, M_ITALIC = 0x4, M_UNDERLINED = 0x8, M_REVERSED = 0x40, M_HIDDEN = 0x80, M_CROSSED = 0x100, M_OVERLINED = 0x200;
  // The bits that are a line drawn over the cell (paintLines).
  const M_LINES = M_UNDERLINED | M_CROSSED | M_OVERLINED;
  // The kinds of underline (cell.u), numbered as SGR 4:n. A plain line is sent as
  // no u at all; UL_SINGLE is what the painter calls it.
  const UL_SINGLE = 1, UL_DOUBLE = 2, UL_CURLY = 3, UL_DOTTED = 4, UL_DASHED = 5;

  // everyVisible runs fn every ms while the page is visible, and once more the
  // moment it becomes visible again. For the sidebar's relabelling ticks
  // (ages, countdowns): they rewrite text nobody can see while the window is
  // hidden or minimised, and a browser does not stop a background page's
  // intervals, only slows them. The catch-up call on return is what keeps a
  // skipped tick from showing a stale "5m ago" for up to an interval.
  function everyVisible(fn, ms) {
    setInterval(() => { if (!document.hidden) fn(); }, ms);
    document.addEventListener("visibilitychange", () => { if (!document.hidden) fn(); });
  }

  // The cell a pane_diff shift leaves in the rows it vacates: a space in the
  // frame's default colours. Shared and frozen, because cells are only ever
  // replaced, never edited in place.
  const BLANK_CELL = Object.freeze({ s: " " });

  let ws = null, cellW = 9, cellH = 19, cols = 0, rows = 0;
  let layoutMsg = null;          // last layout message
  let tabZoomed = false;         // active tab zoomed (applyLayout; header ZOOM chip)
  const panes = new Map();       // pane id -> pane state
  let winFocused = document.hasFocus(); // window in OS foreground (see onWinFocus)
  let copyModePane = null;       // the pane in keyboard copy-mode, or null
  let agentItems = [];           // last agents rollup (drives sidebar + workspace summaries)
  let toolPanes = new Set();     // panes the same rollup files under PLUGINS: ced, cats-todo, … (isToolPane)
  // Last ws_git rollup, keyed by workspace id: the colour of each workspace
  // row's dot (see renderWorkspaces). A Map rather than the raw array because
  // every read is "what about THIS workspace", once per row per render, and the
  // rollup only lists the workspaces that had an answer — a missing key is the
  // uncoloured state, which is also what an old server that never sends the
  // message leaves every row in.
  let wsGit = new Map();
  // Last pane.list snapshot: every pane in the session, across all workspaces and
  // tabs (the workspace rows' pane dropdowns, see wsPaneRows). The layout message
  // can't serve it — it carries the active tab's panes alone — so this is a query
  // result held between refreshes. busy/again/wait coalesce refresh requests so a chatty
  // pane can't queue one round trip per title change (refreshPaneList).
  let paneInv = [], paneInvBusy = false, paneInvAgain = false, paneInvWait = null;
  const SVGNS = "http://www.w3.org/2000/svg"; // createElementNS: SVG isn't HTML
  // Each workspace row's pane dropdown, open or shut, by workspace id — but only
  // for the workspaces the user has actually toggled. An id that is absent means
  // "not chosen", which wsPanesAreOpen reads as "open if it is the workspace this
  // window is showing". That is why this is a map of booleans rather than a set
  // of open ids: a set cannot tell "shut on purpose" from "never touched", and
  // the default only applies to the second. Which dropdowns you keep open is a
  // per-browser display preference like the font size, so it persists in
  // localStorage rather than in the session the server owns.
  //
  // The Panes section this replaced kept two keys of its own
  // (cats.panes.collapsed, cats.panes.moreopen). Neither is carried over: they
  // recorded folds of a differently-shaped list (groups the user shut, and a
  // shelf of idle workspaces), and read as dropdown state they would open every
  // workspace on first load. They are left in storage, unread and harmless.
  //
  // A null-prototype object, not {}: lookups here are by an id the server
  // chose, and on a plain object an id that happened to spell an inherited name
  // ("constructor") would read back as a function — a truthy "open" nobody set.
  const PANESOPEN_KEY = "cats.workspaces.panesopen";
  let wsPanesOpen = Object.create(null);
  try {
    const raw = JSON.parse(localStorage.getItem(PANESOPEN_KEY));
    // Shape-checked rather than trusted: an array is an object too, and a
    // corrupt value should cost the remembered choices, not the sidebar.
    if (raw && typeof raw === "object" && !Array.isArray(raw)) {
      for (const [id, v] of Object.entries(raw)) if (typeof v === "boolean") wsPanesOpen[id] = v;
    }
  } catch (e) { /* storage disabled or corrupt — every workspace at its default */ }
  function saveWsPanesOpen() {
    try { localStorage.setItem(PANESOPEN_KEY, JSON.stringify(wsPanesOpen)); } catch (e) { /* not persisted */ }
  }
  // The Usage section's provider groups keep their own set of folded ids, apart
  // from the pane dropdowns above: the two are keyed from different namespaces
  // (provider ids vs. workspace ids), and folding CLAUDE has nothing to do with
  // which workspace's panes are showing.
  const UGRP_KEY = "cats.usage.collapsed";
  let usageCollapsed = new Set(), usageGroupIDs = [];
  try {
    const raw = JSON.parse(localStorage.getItem(UGRP_KEY));
    if (Array.isArray(raw)) usageCollapsed = new Set(raw);
  } catch (e) { /* storage disabled or corrupt — start with everything expanded */ }
  function saveUsageCollapsed() {
    try { localStorage.setItem(UGRP_KEY, JSON.stringify([...usageCollapsed])); } catch (e) { /* not persisted */ }
  }
  // And once more for the Workspaces section, whose groups are the two states a
  // workspace can be in rather than a list of ids: WS_OPEN and WS_LOCKED. Its own
  // key for the same reason as above — the namespaces don't overlap, and a folded
  // "locked" shelf says nothing about which provider you last folded or which
  // workspace's panes you left showing.
  const WGRP_KEY = "cats.workspaces.collapsed";
  const WS_OPEN = "open", WS_LOCKED = "locked", WS_ASLEEP = "asleep";
  // The third id is not a shelf. With nothing locked there is only one shelf and
  // no header is drawn for it (renderWorkspaces), so the fold pair would have
  // nothing to act on — WS_ALL is what it acts on instead: the section's own list,
  // folded behind the count that then appears on the Workspaces heading. It shares
  // the set above because it is the same question ("what is folded in this
  // section?") and because collapse-all rewrites the whole set from the ids the
  // last render drew, which keeps the two spellings from ever both being present.
  const WS_ALL = "all";
  let wsCollapsed = new Set(), wsGroupIDs = [];
  try {
    const raw = JSON.parse(localStorage.getItem(WGRP_KEY));
    if (Array.isArray(raw)) wsCollapsed = new Set(raw);
  } catch (e) { /* storage disabled or corrupt — start with everything expanded */ }
  function saveWsCollapsed() {
    try { localStorage.setItem(WGRP_KEY, JSON.stringify([...wsCollapsed])); } catch (e) { /* not persisted */ }
  }
  // And, one tier up from all three: which whole sidebar *sections* are folded
  // shut, by section element id. This one set covers all four sections rather
  // than splitting per section like the group sets above, because here the ids
  // do share a namespace — they are the sections themselves — and nothing ever
  // folds them in bulk, so there is no collapse-all to keep the spellings apart.
  // Same localStorage reasoning as the rest: which parts of the sidebar you keep
  // open is a per-browser display preference, not session state the server owns.
  const SECT_KEY = "cats.sections.collapsed";
  let sectCollapsed = new Set();
  try {
    const raw = JSON.parse(localStorage.getItem(SECT_KEY));
    if (Array.isArray(raw)) sectCollapsed = new Set(raw);
  } catch (e) { /* storage disabled or corrupt — start with every section open */ }
  function saveSectCollapsed() {
    try { localStorage.setItem(SECT_KEY, JSON.stringify([...sectCollapsed])); } catch (e) { /* not persisted */ }
  }

  function cellSizeAt(px) {
    measureCtx.font = `${px}px ui-monospace, Menlo, monospace`;
    return [Math.max(1, Math.round(measureCtx.measureText("M").width * 100) / 100), Math.ceil(px * LINE)];
  }
  function measure() { [cellW, cellH] = cellSizeAt(termFontPx()); }

  // cellsAt is the grid the pane area holds at a type size, in use or not: the
  // agent grid is asked for in its own cells before the page has switched to them.
  //
  // framed says which mode the answer is for, and defaults to the one on screen.
  // It is an argument because the grid's border narrows the area:
  //
  //   offsetWidth  ├──────────────────────────┤  the same in both modes
  //   workspace    │ cells                    │  all of it
  //   agent grid   ▌▌ cells                 ▐▐  less GRID_FRAME a side
  //
  // clientWidth would leave the border out by itself, but only the border that is
  // there now. A toggle measures for the mode it is going to, so it would come
  // out a column or a row wrong each way, and the correction would resize every
  // terminal a second time.
  function cellsAt(px, framed = !!agentGrid) {
    const [cw, ch] = cellSizeAt(px);
    const edges = framed ? 2 * GRID_FRAME : 0;
    const w = (panesEl.offsetWidth || window.innerWidth) - edges;
    const h = (panesEl.offsetHeight || window.innerHeight) - edges;
    return { cols: Math.max(20, Math.floor(w / cw)), rows: Math.max(6, Math.floor(h / ch)) };
  }

  // cellPixels is the size of a cell in device pixels, as init and resize report
  // it. Always at the workspace's own type size, the agent grid's smaller type
  // included: the panes are the same programs in both, and a size that changed
  // with the view would have each of them redraw its pictures on every toggle.
  function cellPixels() {
    const [cw, ch] = cellSizeAt(FONT_PX);
    return { cell_w_px: Math.round(cw * dpr), cell_h_px: Math.round(ch * dpr) };
  }

  // The grid is the size of the #panes container (chrome is real HTML around
  // it), so the server's layout rects map straight onto it.
  function gridSize() { ({ cols, rows } = cellsAt(termFontPx())); }

  // setFontSize rescales the terminal type. cellW/cellH are read live by both
  // the layout math and draw(), so re-measuring, re-deriving the grid, and
  // telling the server the new cols/rows is the whole job: the last layout is
  // re-applied against the new cell size to keep the frame correct until the
  // server's relayout lands (a bigger font means fewer cells, so its rects
  // change too). The size of a cell goes along with them, because programs that
  // show pictures scale them by it.
  //
  // The sidebar zooms along with the type (applyUIZoom), and it goes first:
  // a wider sidebar column narrows #panes, and gridSize has to see that.
  function setFontSize(px) {
    px = Math.min(FONT_MAX, Math.max(FONT_MIN, Math.round(px)));
    if (px === FONT_PX) return;
    FONT_PX = px;
    try { localStorage.setItem(FONT_KEY, String(px)); } catch (e) { /* not persisted */ }
    persistUIPref("font_px", px);
    applyUIZoom();
    measure();
    gridSize();
    sendMsg({ t: "resize", cols, rows, ...cellPixels() });
    if (layoutMsg) applyLayout(layoutMsg);
    toast(`font ${px}px`);
  }

  // zoomFont steps the terminal type that is on screen, the agent grid's while
  // that is on and the workspace's otherwise. 0 resets it.
  function zoomFont(delta) {
    if (agentGrid) setGridFontSize(delta ? gridFontPx + delta : GRID_FONT_DEFAULT);
    else setFontSize(delta ? FONT_PX + delta : FONT_DEFAULT);
  }

  // fontWheelStep turns a Ctrl+wheel delta into a whole font-size step, or 0
  // while the wheel has not yet travelled far enough for one. It is the wheel
  // twin of ⌘+ / ⌘-, and the ACCUMULATOR is the whole reason it is a function:
  // a mouse wheel reports one notch as ~100px, but a trackpad — and a pinch,
  // which browsers deliver as a ctrl-modified wheel — reports a stream of
  // fractional deltas, and stepping a whole point per event would race the
  // font through its range on a single gesture. Travel is summed on the
  // pane's `zoomAcc` and one step is taken per FONT_WHEEL_PX of it. A change of
  // direction resets the sum, so a reversal answers promptly rather than first
  // paying back what the other direction banked. AT MOST ONE STEP PER EVENT,
  // and the sum is cleared when it is taken: a mouse notch is ~100px, which is
  // more than a step's worth, and it must mean one point — not two, and not
  // one now and a second on the next tiny touch. `unit` is the delta's pixel
  // size (1, or the cell height when the wheel reports lines). Wheel UP is a
  // negative deltaY, and that is the direction that ENLARGES — pulling the
  // content toward you, the browser's own zoom convention.
  function fontWheelStep(p, deltaY, unit) {
    const px = deltaY * unit;
    if (!px) return 0;
    if (Math.sign(px) !== Math.sign(p.zoomAcc || 0)) p.zoomAcc = 0;
    p.zoomAcc = (p.zoomAcc || 0) + px;
    if (Math.abs(p.zoomAcc) < FONT_WHEEL_PX) return 0;
    p.zoomAcc = 0;
    return px < 0 ? 1 : -1;
  }

  // Hook for the mac app's View menu. In a WKWebView, Cocoa resolves ⌘+/⌘-/⌘0
  // as menu key equivalents before the page's keydown handler runs, so the
  // native menu items call back into Go, which Evals this. delta of 0 resets.
  // Routed through zoomStep, so the menu items zoom whatever the pointer is
  // over exactly as the in-page chord does.
  //
  // x / y are the cursor's position in the page, in CSS px, as the native
  // side read it at chord time (catsZoomKeyWindow), or -1 when the cursor is
  // outside the web view (a menu item clicked in the menu bar). A known
  // point overrides zoomHover, because the event-kept hover has a hole the
  // page cannot close on its own: pointerenter fires only on MOVEMENT, so a
  // pointer already resting on a column when the page loads (or a window
  // opens under it) is never announced, and the first ⌘+ would size the
  // terminal font instead. No DOM API reports the cursor before it moves —
  // even :hover stays unset after a reload under a still mouse — but AppKit
  // always knows where it is.
  //
  //   ⌘+ ─▶ NSMenu ─▶ Go ─▶ catsZoomKeyWindow ─(cursor x,y)─▶ catsAdjustFont
  //                                       └─▶ zoomStep(delta, asideAt(x, y))
  //
  // The point decides THIS chord only; it is not written into zoomHover.
  // Stored, it could go stale with no event to clear it: the engine never
  // thought the resting pointer was on the column, so when the mouse first
  // moves off it no pointerleave fires, and a later View-menu click (no
  // point) would zoom a column the pointer left long ago.
  //
  // An older native build calls this with delta alone; x / y are then
  // undefined, the check below fails, and zoomHover is used as before.
  window.catsAdjustFont = (delta, x, y) => {
    zoomStep(delta, x >= 0 && y >= 0 ? asideAt(x, y) : undefined);
  };

  // asideAt names the side column whose box contains the page point (x, y),
  // or "". It tests geometry rather than document.elementFromPoint because
  // things that float over a column (the zoom toast this very chord raises,
  // a popover, a context menu) would win the hit test and turn a column zoom
  // into a font zoom. A folded or closed column has an empty box, so it
  // never matches; zoomTarget checks visibility again anyway.
  function asideAt(x, y) {
    for (const name of Object.keys(asideZooms)) {
      const el = asideZooms[name].el;
      if (!el) continue;
      const r = el.getBoundingClientRect();
      if (r.width && r.height && x >= r.left && x < r.right && y >= r.top && y < r.bottom) return name;
    }
    return "";
  }

  // applyAsideZoom publishes one column's zoom as its ratio custom property
  // (--sb-zoom / --chat-zoom) on <html>. Like --ui-zoom, that one write is the
  // whole rescale: every size in the column is a calc() against it.
  function applyAsideZoom(name) {
    const z = asideZooms[name];
    document.documentElement.style.setProperty(z.cssVar, String(z.pct / 100));
  }

  // setAsideZoom is setFontSize's twin for one side column: clamp, apply,
  // remember (localStorage now, config.json debounced via persistUIPref), and
  // re-derive the pane grid. That last step is not optional — both columns
  // are #app grid tracks whose width rides their zoom (--sidebar-w,
  // --chat-w), so a zoomed column narrows or widens #panes exactly like a
  // gutter drag, and the server has to hear the new cols/rows.
  //
  // A reset persists 100 rather than 0 (unset), as ⌘0 persists 14 for the
  // font: "back to normal" is a choice that should reach the other windows,
  // and an unset value would leave each of them at whatever it last had.
  function setAsideZoom(name, pct) {
    const z = asideZooms[name];
    pct = Math.min(ASIDE_ZOOM_MAX, Math.max(ASIDE_ZOOM_MIN, Math.round(pct)));
    if (pct === z.pct) return;
    z.pct = pct;
    try { localStorage.setItem(z.key, String(pct)); } catch (e) { /* not persisted */ }
    persistUIPref(z.pref, pct);
    applyAsideZoom(name);
    sidebarResized(true);
    toast(`${name} ${pct}%`);
  }

  // zoomTarget decides what a zoom chord (⌘+ / ⌘- / ⌘0, or the Mac app's View
  // menu) applies to:
  //
  //   pointer over the sidebar ─▶ "sidebar"
  //   pointer over the chat ────▶ "chat"
  //   focus in the chat ────────▶ "chat"   (typing in the composer, pointer elsewhere)
  //   anything else ────────────▶ ""       (the terminal font, as before)
  //
  // The pointer wins over focus because it is the more deliberate signal:
  // keyboard focus lingers wherever the last click left it, while moving the
  // mouse onto a column right before ⌘+ is pointing at what should change.
  // A hover recorded on a column that has since gone away (⌘B folding the
  // sidebar, or the chat closing, under a still pointer — no pointerleave
  // fires for an element that stops rendering) is ignored rather than trusted.
  //
  // `at`, when given, is the column under a cursor position the caller knows
  // for certain (catsAdjustFont's native point; "" = over neither) and
  // stands in for zoomHover. Undefined means "no such point": use zoomHover.
  function zoomTarget(at) {
    const hover = at === undefined ? zoomHover : at;
    if (hover === "sidebar" && !sidebarHidden()) return "sidebar";
    if (hover === "chat" && chatIsOpen()) return "chat";
    if (chatIsOpen() && chatEl.contains(document.activeElement)) return "chat";
    return "";
  }

  // zoomStep applies one zoom step (+1 bigger, -1 smaller, 0 reset) to
  // whatever zoomTarget names. A font step is one px; a column step is
  // ASIDE_ZOOM_STEP percent. `at` is passed through to zoomTarget.
  function zoomStep(delta, at) {
    const t = zoomTarget(at);
    if (!t) { zoomFont(delta); return; }
    setAsideZoom(t, delta ? asideZooms[t].pct + delta * ASIDE_ZOOM_STEP : ASIDE_ZOOM_DEFAULT);
  }

  // attachAsideZoom wires one column to its zoom: hover tracking for the
  // keyboard chords (zoomTarget), and Ctrl+wheel / pinch for the wheel —
  // the column twin of the pane canvas's own Ctrl+wheel (24-upload.js), with
  // the same step accumulator so a trackpad pinch moves 10% at a time rather
  // than racing to the bound. The accumulator object is the column's own, so
  // a gesture over one column never banks travel for the other. A plain
  // wheel is left alone: it scrolls the column, as it always did.
  function attachAsideZoom(el, name) {
    asideZooms[name].el = el; // for asideAt's geometry check
    el.addEventListener("pointerenter", () => { zoomHover = name; });
    el.addEventListener("pointerleave", () => { if (zoomHover === name) zoomHover = ""; });
    const acc = {};
    el.addEventListener("wheel", (ev) => {
      if (!ev.ctrlKey || ev.metaKey || ev.altKey) return;
      // Non-passive for this: without it the browser would page-zoom the
      // whole window (and blur every pane canvas) instead.
      ev.preventDefault();
      const step = fontWheelStep(acc, ev.deltaY, ev.deltaMode === 1 ? 16 : 1);
      if (step) setAsideZoom(name, asideZooms[name].pct + step * ASIDE_ZOOM_STEP);
    }, { passive: false });
  }


  // ---- Startup reporting to the native launcher ----
  //
  // The Mac app shows a startup window listing what it is doing while it brings
  // the daemons up (cmd/catapp/bootlog.go), because everything between a
  // double-click and a window used to be invisible. The LAST steps of that
  // launch happen in here, not out there: the socket opening, the server's
  // welcome, and the first layout — the moment there is actually a workspace on
  // screen. Without these the launcher would have to guess that a page which
  // finished loading is a page that works, and a catway that serves HTML but
  // cannot reach cathost would look like a successful start.
  //
  // window.catsBoot is injected by the native shell only (window_darwin.m), so
  // in a browser every call here is a no-op: the guard is the whole
  // compatibility story, and nothing else in the page depends on it.
  let bootReported = false;
  function bootPhase(phase, detail) {
    if (!window.catsBoot) return;
    try { window.catsBoot(phase, detail || ""); } catch (e) { /* best-effort */ }
  }

  // bootReady is the phase that ends the launch and closes the startup window.
  // Only the first layout counts — every one after it is an ordinary update,
  // and a reconnect hours later is not a startup.
  function bootReady() {
    if (bootReported) return;
    bootReported = true;
    bootPhase("ready");
  }
