// The agent grid (43-agentgrid.js, and its hooks in 01, 03 and 20).
//
// What is pinned is the part a mistake in would be quiet: who decides that the
// grid is on (the layout, never the key press), that a toggle reports the cells
// of the mode it is switching TO (its type size, and the frame the grid wears and
// a workspace does not), that a resize is sent exactly when the server
// laid out for a different grid than this window has, and that a terminal bigger
// than its tile is shrunk to fit rather than cut off.

import { loadFns, eq, ok, has, lacks, report } from "./testutil.mjs";

// The pane area: 1200x600 px, with a font whose cells are px*0.6 by px*1.25.
// The grid's frame takes FRAME px off each side of it, a workspace has none. At
// this width the frame costs at least a column at either type size, so leaving it
// out of the grid's cells, or taking it off a workspace's, shows up as a mismatch.
const FONT = 14, GRID = 10, FRAME = 4;
const cells = (px, edges = px === GRID ? 2 * FRAME : 0) =>
  ({ cols: Math.floor((1200 - edges) / (px * 0.6)), rows: Math.floor((600 - edges) / Math.ceil(px * 1.25)) });

function world(o = {}) {
  const sent = [], cmds = [], toasts = [], classes = new Set();
  const count = { textContent: "" }, btnClasses = new Set();
  const cls = (set) => ({ toggle: (c, on) => { if (on) set.add(c); else set.delete(c); } });
  const env = {
    agentGrid: o.agentGrid || null, paneFill: null, workspaceArea: null, copyModePane: null,
    gridFontPx: GRID, FONT_PX: FONT, GRID_FRAME: FRAME, FAIL_TOAST_MS: 1,
    cols: cells(FONT).cols, rows: cells(FONT).rows, cellW: 0, cellH: 0,
    LINE: 1.25,
    measureCtx: { set font(f) { this.px = parseInt(f, 10); }, measureText() { return { width: this.px * 0.6 }; } },
    panesEl: { offsetWidth: 1200, offsetHeight: 600 }, window: {},
    document: { body: { classList: cls(classes) } },
    gridBtnEl: { classList: cls(btnClasses), querySelector: () => count, title: "" },
    sendMsg: (m) => sent.push(m),
    sendCmd: (name, p) => cmds.push([name, p]),
    sendCmdAwait: (name, p, cb) => { cmds.push([name, p]); env.reply = cb; },
    toast: (t) => toasts.push(t),
    nOf: (n, w) => n + " " + w + (n === 1 ? "" : "s"),
    exitCopyMode: () => {},
    wsOf: (pub) => pub.split(":")[0],
    wsName: (id) => ({ w1: "cats", w2: "ced" })[id] || id,
    wsLocked: (id) => id === "w2",
  };
  const f = loadFns({
    files: ["01-bootstrap.js", "43-agentgrid.js"],
    names: ["cellSizeAt", "measure", "cellsAt", "gridSize", "termFontPx",
      "toggleAgentGrid", "syncWindowMode", "windowMode", "wearMode", "cellsIn", "renderGridButton", "focusPane"],
    consts: ["WINDOW_MODES"], stubs: ["fillStarted", "hideFillHint"],
    env, lets: ["agentGrid", "paneFill", "workspaceArea", "cols", "rows", "cellW", "cellH"],
  });
  return { f, env, sent, cmds, toasts, classes, btnClasses, count };
}

// ---- on, from this window ------------------------------------------------------

{
  const { f, env, sent, cmds, toasts, classes } = world();
  f.toggleAgentGrid();
  eq(cmds, [["agents.grid", { on: true, ...cells(GRID) }]], "⌘J asks with the grid's own cells");
  eq(f.termFontPx(), FONT, "and changes nothing until a layout says it is on");

  f.syncWindowMode({ agent_grid: { ...cells(GRID) } });
  eq(f.termFontPx(), GRID, "the layout switches the type size");
  ok(classes.has("agentgrid"), "and the page's mode");
  eq(sent, [], "the server already laid out for these cells: no second resize");

  f.toggleAgentGrid();
  eq(cmds[1], ["agents.grid", { on: false, ...cells(FONT) }], "off reports the workspace's cells");
  f.syncWindowMode({});
  eq(f.termFontPx(), FONT, "back to the workspace's size");
  ok(!classes.has("agentgrid"), "and out of the mode");
  eq(sent, [], "again with no second resize");

  env.reply({ ok: false, error: "no agents are running" });
  eq(toasts, ["no agents are running"], "a refusal is shown in the server's words");
}

// ---- the frame ----------------------------------------------------------------

{
  // Each mode is measured from the other one: a toggle and a reconnect both do.
  const { f } = world();
  const unframed = cells(GRID, 0), framed = cells(GRID);
  ok(framed.cols < unframed.cols, "the frame costs the grid at least a column here");
  eq(f.cellsAt(GRID, true), framed, "the grid's cells leave room for a frame that is not up yet");
  f.syncWindowMode({ agent_grid: { ...framed } });
  eq(f.cellsAt(GRID), framed, "and are the same once it is");
  eq(f.cellsAt(FONT, false), cells(FONT), "a workspace's cells are the whole area, even from the grid");
}

// ---- on and off from elsewhere ---------------------------------------------------

{
  // catctl does not know this window's type size, so the server laid the tiles
  // out for the workspace's cells and is owed the real ones.
  const { f, sent } = world();
  f.syncWindowMode({ agent_grid: { cols: 0, rows: 0 } });
  eq(sent, [{ t: "resize", ...cells(GRID) }], "turned on by catctl: one resize, in grid cells");
  sent.length = 0;
  f.syncWindowMode({ agent_grid: { cols: 0, rows: 0 } });
  eq(sent, [], "and only on the switch, or a stale layout would echo forever");
}
{
  // A click on a workspace row leaves the grid. Nothing was resized meanwhile, so
  // the server still has the right area for the workspace.
  const { f, env, sent } = world();
  f.syncWindowMode({ agent_grid: { ...cells(GRID) } });
  f.syncWindowMode({});
  eq(sent, [], "left without a resize in between: nothing to report");
  f.syncWindowMode({ agent_grid: { ...cells(GRID) } });
  env.panesEl.offsetWidth = 900; // the window was narrowed while the grid was up
  f.syncWindowMode({});
  eq(sent, [{ t: "resize", cols: Math.floor(900 / (FONT * 0.6)), rows: cells(FONT).rows }],
    "resized in between: the workspace's new cells are reported on the way out");
}

// ---- the toolbar item --------------------------------------------------------------

{
  const { f, count, btnClasses, env } = world();
  f.syncWindowMode({ agent_grid: { ...cells(GRID), more: 3, more_blocked: true } });
  eq(count.textContent, "+3 more", "agents without a tile are counted");
  ok(btnClasses.has("on") && btnClasses.has("blocked"), "and a blocked one among them is marked");
  has(env.gridBtnEl.title, "3 more agents without a tile", "the tooltip spells it out");
  f.syncWindowMode({ agent_grid: { ...cells(GRID) } });
  eq(count.textContent, "", "nobody left out: no count");
  ok(!btnClasses.has("blocked"), "and no mark");
}

// ---- focusing a tile ----------------------------------------------------------------

{
  const { f, cmds, toasts } = world({ agentGrid: { cols: 1, rows: 1 } });
  ok(f.focusPane({ id: 1, pub: "w1:p1", info: { focused: false } }), "an open tile takes the press");
  eq(cmds, [["pane.focus", { pane: 1 }]], "and is focused");
  ok(!f.focusPane({ id: 2, pub: "w2:p1", info: { focused: false } }), "a locked one refuses it");
  has(toasts[0], "ced is locked", "and says why");
  ok(f.focusPane({ id: 2, pub: "w2:p1", info: { focused: true } }), "unless it is where the user already is");
  eq(cmds.length, 1, "with nothing sent for either");
}
{
  const { f, cmds } = world();
  ok(f.focusPane({ id: 2, pub: "w2:p1", info: { focused: false } }), "off the grid a lock does not gate a press");
  eq(cmds.length, 1, "it focuses, as it always has");
}

// ---- a tile's header ------------------------------------------------------------------

{
  const items = [
    { pane: 1, workspace: "w1", agent: "claude", model: "opus 5", state: "idle", seen: false },
    { pane: 2, workspace: "w2", agent: "codex", model: "", state: "blocked", seen: true },
    { pane: 4, workspace: "w1", agent: "claude", model: "", state: "idle", blank: "cleared", seen: true },
  ];
  const { renderTileChrome } = loadFns({
    // branchSeg is the pane header's own (06-chrome.js), lifted rather than stubbed.
    files: ["43-agentgrid.js", "06-chrome.js"], names: ["renderTileChrome", "branchSeg"],
    env: {
      agentItems: items,
      markerState: (it) => it.state === "idle" && it.blank ? "blank" : it.state === "idle" && !it.seen ? "done" : it.state,
      stClass: (s) => "st-" + s, agentLabel: (a, m) => m ? a + " " + m : a,
      wsOf: (pub) => pub.split(":")[0], wsName: (id) => ({ w1: "cats", w2: "ced" })[id],
      wsLocked: (id) => id === "w2", paneRef: (pub) => pub, shortPath: (p) => p,
      flagOf: () => null, flagTitle: () => "", flagGlyph: () => "", FLAG_BY_KIND: new Map(),
    },
  });
  // draw keeps the spans too, for what a field carries besides its text.
  const draw = (p) => {
    const spans = [];
    p = { exited: null, title: "", cwd: "", branch: "", el: { dataset: {} }, info: {}, ...p };
    renderTileChrome(p, (c, text) => {
      if (!text) return null;
      const s = { cls: c, text, classList: { add: (n) => { s.cls += " " + n; } } };
      spans.push(s);
      return s;
    });
    return { tile: p.el.dataset.tile, spans };
  };
  const header = (p) => { const d = draw(p); return [d.tile, d.spans.map((s) => s.text).join(" · ")]; };
  eq(header({ id: 1, pub: "w1:p1", branch: "main", title: "Fix the reaper test" }),
    ["done", "● · cats · claude opus 5 · main · Fix the reaper test"],
    "workspace, agent, branch, title; the state is not spelled out");
  eq(header({ id: 2, pub: "w2:p4" }), ["blocked", "● · ced 🔒 · codex"],
    "a locked workspace is marked, and outside a repository there is no branch");
  eq(header({ id: 3, pub: "w1:p9", branch: "main", title: "zsh" })[1], "● · cats · agent gone · main · zsh", "a held tile says its agent left");
  eq(header({ id: 1, pub: "w1:p1", exited: 0 })[1], "● · cats · exited (0)", "and an exited one that it exited");

  const dot = (p) => { const s = draw(p).spans[0]; return [s.cls, s.title]; };
  eq(dot({ id: 1, pub: "w1:p1" }), ["adot st-done", "done"], "the dot is the state: its colour, and its word in the hover");
  eq(dot({ id: 4, pub: "w1:p2" }), ["adot st-blank", "cleared"], "a blank conversation's says which blank it is");

  const branch = (name) => { const s = draw({ id: 1, pub: "w1:p1", branch: name }).spans.find((x) => x.text === name); return [s.cls, s.title]; };
  eq(branch("feat/reaper"), ["branch", "feat/reaper"], "the branch is whole in its own hover, since a narrow tile cuts it short");
  eq(branch("@a1b2c3d"), ["branch detached", "@a1b2c3d"], "a detached HEAD is the warning it is on a pane's header");
}

// ---- a terminal bigger than its tile ----------------------------------------------------

{
  const inset = (agentGrid, W, H) => {
    const { setInset } = loadFns({ files: ["03-layout.js"], names: ["setInset", "outsizedFrame"], consts: ["MIN_INSET_SCALE"],
      env: { agentGrid, cellW: 10, cellH: 20, PAD_X: 6, PAD_Y: 4 } });
    const p = { W, H };
    setInset(p, 400, 200); // a 40x10 tile
    return p;
  };
  const own = inset({}, 40, 10), off = inset(null, 40, 10);
  eq([own.gs, own.ox, own.oy], [off.gs, off.ox, off.oy], "a tile's own terminal is drawn like any pane's");

  const big = inset({}, 160, 20); // another window has it at 160 columns
  ok(160 * 10 * big.gs <= 400 && 20 * 20 * big.gs <= 200, "a bigger one is scaled to fit whole");
  ok(big.ox >= 0 && big.oy > 0 && Math.abs(big.ox * 2 + 1600 * big.gs - 400) < 1e-6, "and centred");
  eq(inset(null, 160, 20).gs, off.gs, "off the grid a mismatched frame is a resize in flight, drawn as before");
}

// ---- the menu on a tile ------------------------------------------------------------------

{
  const menu = (agentGrid) => {
    const { paneMenuItems } = loadFns({ files: ["28-ctxmenu.js"], names: ["paneMenuItems"],
      env: { agentGrid, paneFill: null, fillLabel: () => "fill the window", panes: new Map([[1, { info: {} }]]), wsPathItems: () => [], paneWsFor: () => "w1",
        multiHost: () => true, hostChoices: () => [], appHasFind: () => false, branchCopyText: () => "", paneFlagFor: () => null, paneFlagTarget: () => ({ flag: null }) },
      stubs: ["pasteText", "sendCmd", "enterCopyMode", "copyScrollback", "renamePane", "openTile", "toggleFill", "pluginSplitMenu",
        "flagRowLabel", "flagMenuItems"] });
    return paneMenuItems(1, false).map((i) => i.label || "").join("|");
  };
  has(menu(null), "split left/right", "a pane can be split");
  lacks(menu({}), "split", "a tile cannot");
  lacks(menu({}), "run plugin", "nor have a plugin split in beside it");
  has(menu({}), "open in its workspace", "it is opened instead");
  has(menu({}), "close pane", "and the rest of the menu still applies");
}

// ---- ⌘J ------------------------------------------------------------------------------------

{
  let toggled = 0; const sent = [];
  const { onKey } = loadFns({ files: ["20-keys.js"], names: ["onKey", "zoomChord", "cmdGoesToPane", "mods"],
    consts: ["CMD_TO_PANE"], stubs: ["zoomStep", "clearStaleSelections", "findKey", "fillKey"],
    env: { chatEl: { contains: () => false }, document: { activeElement: null }, composedCodes: new Set(),
      uiOpen: () => false, copyModePane: null, focusedPaneKitty: () => true,
      toggleAgentGrid: () => { toggled++; }, sendMsg: (m) => sent.push(m) } });
  const press = (over) => {
    const e = { type: "keydown", code: "KeyJ", key: "j", keyCode: 74, repeat: false, isComposing: false,
      metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, prevented: false, ...over };
    e.preventDefault = () => { e.prevented = true; };
    onKey(e);
    return e;
  };
  ok(press({ metaKey: true }).prevented && toggled === 1, "⌘J toggles, even over an editor pane");
  press({ ctrlKey: true, altKey: true });
  eq(toggled, 2, "and so does Ctrl+Alt+J");
  press({ metaKey: true, repeat: true });
  eq(toggled, 2, "holding it down does not flicker the grid");
  eq(sent, [], "none of which reaches the pane");
  press({ ctrlKey: true });
  eq([toggled, sent.length], [2, 1], "Ctrl+J is a line feed and goes to the pane");
}

report("agentgrid");
