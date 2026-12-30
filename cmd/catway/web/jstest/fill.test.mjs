// A pane that fills the window (43-fill.js, and the mode switch it shares with
// the agent grid in 43-agentgrid.js).
//
// Pinned here: that the way out is taken ahead of everything a pane or a mode of
// one could claim it with, that the page changes shape only when a layout says so,
// that a toggle reports the cells of the mode it is going to, and that a resize is
// sent exactly when the server laid out for different ones.

import { loadFns, eq, ok, has, lacks, report } from "./testutil.mjs";

// The window is 1200x640. The chrome takes 200px of it on the left and 40 on top,
// and is there or not as the stylesheet has it: by the class on <body>.
const FONT = 14, GRID = 10, FRAME = 2, SIDE = 200, TOP = 40;
const at = (px, w, h) => ({ cols: Math.floor(w / (px * 0.6)), rows: Math.floor(h / Math.ceil(px * 1.25)) });
const FULL = at(FONT, 1200, 640), CHROME = at(FONT, 1200 - SIDE, 640 - TOP);
const TILES = at(GRID, 1200 - SIDE - 2 * FRAME, 640 - TOP - 2 * FRAME);

function world(o = {}) {
  const sent = [], cmds = [], toasts = [], calls = [], classes = new Set();
  const win = { w: 1200, h: 640 };
  const env = {
    agentGrid: null, paneFill: null, workspaceArea: null, copyModePane: null, sbHidden: !!o.sbHidden,
    gridFontPx: GRID, FONT_PX: FONT, GRID_FRAME: FRAME, FAIL_TOAST_MS: 1, LINE: 1.25,
    ...CHROME, cellW: 0, cellH: 0,
    measureCtx: { set font(f) { this.px = parseInt(f, 10); }, measureText() { return { width: this.px * 0.6 }; } },
    panesEl: {
      get offsetWidth() { return win.w - (classes.has("filled") ? 0 : SIDE); },
      get offsetHeight() { return win.h - (classes.has("filled") ? 0 : TOP); },
    },
    window: {},
    document: { body: { classList: { toggle: (c, on) => { if (on) classes.add(c); else classes.delete(c); } } } },
    composedCodes: new Set(),
    uiOpen: () => !!o.uiOpen,
    sendMsg: (m) => sent.push(m),
    sendCmdAwait: (name, p, cb) => { cmds.push([name, p]); env.reply = cb; },
    toast: (t) => toasts.push(t),
    sidebarHidden: () => env.sbHidden,
    setSidebarHidden: (h) => { env.sbHidden = h; calls.push("sidebar " + (h ? "folded" : "shown")); },
    fillStarted: () => calls.push("hint"), hideFillHint: () => calls.push("no hint"),
    exitCopyMode: () => calls.push("copy mode off"),
  };
  const f = loadFns({
    files: ["01-bootstrap.js", "38-sidebar.js", "43-agentgrid.js", "43-fill.js"],
    names: ["cellSizeAt", "measure", "cellsAt", "gridSize", "termFontPx", "windowMode", "wearMode", "cellsIn",
      "syncWindowMode", "toggleAgentGrid", "toggleFill", "fillLabel", "fillKey", "toggleSidebar"],
    consts: ["WINDOW_MODES"], stubs: ["renderGridButton"],
    env, lets: ["agentGrid", "paneFill", "workspaceArea", "cols", "rows", "cellW", "cellH"],
  });
  return { f, env, win, sent, cmds, toasts, calls, classes };
}

// ---- asked for from this window ------------------------------------------------

{
  const { f, env, sent, cmds, toasts, calls, classes } = world();
  f.toggleFill();
  eq(cmds, [["pane.fill", { on: true, ...FULL }]], "asks with the cells of a window without its chrome");
  eq([...classes], [], "and changes nothing until a layout says so, measuring included");
  eq(f.fillLabel(), "fill the window", "nor does the menu");

  ok(!f.syncWindowMode({ fill: { ...FULL } }), "the layout was cut for these cells: nothing owed");
  eq([...classes], ["filled"], "the layout switches the page over");
  eq(calls, ["hint"], "which says how to get back");
  eq(sent, [], "with no second resize");
  eq(f.fillLabel(), "stop filling the window", "the menu offers the way back");
  calls.length = 0;
  f.syncWindowMode({ fill: { ...FULL } });
  eq(calls, [], "the next layout does not say it again");

  f.toggleFill(7);
  eq(cmds[1], ["pane.fill", { on: false, ...CHROME }], "off reports the workspace's cells, and names no pane");
  eq([...classes], ["filled"], "measured without showing them");
  f.syncWindowMode({});
  eq([[...classes], calls, sent], [[], ["no hint"], []], "back, the note gone, again with no second resize");

  f.toggleFill(7);
  eq(cmds[2][1].pane, 7, "from a pane's own menu it is that pane's window");
  env.reply({ ok: false, error: "pane 7 has exited" });
  eq(toasts, ["pane 7 has exited"], "a refusal is shown in the server's words");
}

// ---- asked for by the pane -----------------------------------------------------

{
  // The server cannot know how many cells the window holds, and says so with 0.
  const { f, sent, win } = world();
  ok(f.syncWindowMode({ fill: { cols: 0, rows: 0 } }), "the layout is not cut for this window, which is reported");
  eq(sent, [{ t: "resize", ...FULL }], "with one resize, in the full window's cells");
  sent.length = 0;
  ok(!f.syncWindowMode({ fill: { ...FULL } }), "the answer to it is taken as it comes");
  f.syncWindowMode({});
  eq(sent, [], "given back by the program: the workspace has the cells it had");

  f.syncWindowMode({ fill: { ...FULL } });
  win.w = 900; // the window was narrowed meanwhile
  f.syncWindowMode({});
  eq(sent, [{ t: "resize", ...at(FONT, 900 - SIDE, 640 - TOP) }], "unless the window changed, which is reported on the way out");
}

// ---- and the agent grid ----------------------------------------------------------

{
  // Straight from one to the other: each is measured from the other's page, and
  // the workspace's own cells are neither's.
  const { f, sent, cmds, classes } = world();
  f.syncWindowMode({ fill: { ...FULL } });
  f.toggleAgentGrid();
  eq(cmds[0], ["agents.grid", { on: true, ...TILES }], "⌘J over a filling pane asks with the grid's cells, chrome and all");
  f.syncWindowMode({ agent_grid: { ...TILES } });
  eq([[...classes], sent], [["agentgrid"], []], "one mode replaces the other");
  f.toggleFill();
  eq(cmds[1], ["pane.fill", { on: true, ...FULL }], "and back the same way");
  f.syncWindowMode({ fill: { ...FULL } });
  f.syncWindowMode({});
  eq([[...classes], sent], [[], []], "the workspace's cells came through both");
}

// ---- the way out -----------------------------------------------------------------

{
  const press = (w, over) => {
    const e = { type: "keydown", code: "Enter", key: "Enter", repeat: false, isComposing: false,
      metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, prevented: false, ...over };
    e.preventDefault = () => { e.prevented = true; };
    e.taken = w.f.fillKey(e);
    return e;
  };
  const w = world();
  const cmd = press(w, { metaKey: true, shiftKey: true });
  ok(cmd.taken && cmd.prevented && w.cmds.length === 1, "⌘⇧⏎ toggles");
  eq(w.env.composedCodes.size, 0, "and waits for no release: macOS reports none while ⌘ is held");
  const alt = press(w, { ctrlKey: true, altKey: true });
  ok(alt.taken && w.cmds.length === 2, "so does Ctrl+Alt+⏎");
  ok(w.env.composedCodes.has("Enter"), "whose release is kept from the pane too");
  ok(press(w, { metaKey: true, shiftKey: true, repeat: true }).taken && w.cmds.length === 2, "held down, it does not flicker, nor reach the pane");
  for (const [what, over] of [["Enter", {}], ["⇧⏎", { shiftKey: true }], ["⌘⏎", { metaKey: true }], ["Ctrl+⏎", { ctrlKey: true }],
    ["⌥⏎", { altKey: true }], ["⌘⇧K", { metaKey: true, shiftKey: true, code: "KeyK" }], ["a release", { type: "keyup", metaKey: true, shiftKey: true }]]) {
    ok(!press(w, over).taken, what + " is not it");
  }
  ok(!press(world({ uiOpen: true }), { metaKey: true, shiftKey: true }).taken, "a dialog keeps its own Enter");
}
{
  // In onKey, ahead of whatever holds the keyboard over a filling pane.
  const asked = [];
  const run = (env) => {
    const { onKey } = loadFns({ files: ["20-keys.js"], names: ["onKey", "zoomChord", "mods"],
      stubs: ["zoomStep", "clearStaleSelections"],
      env: { chatEl: { contains: () => false }, document: { activeElement: null }, composedCodes: new Set(), uiOpen: () => false,
        copyModePane: null, copyModeKey: () => asked.push("copy mode"), findKey: () => { asked.push("find bar"); return true; },
        fillKey: () => { asked.push("fill"); return true; }, sendMsg: () => asked.push("pane"), ...env } });
    onKey({ type: "keydown", code: "Enter", key: "Enter", metaKey: true, shiftKey: true, preventDefault() {} });
  };
  run({});
  run({ copyModePane: {} });
  eq(asked, ["fill", "fill"], "neither the find bar, copy mode nor the pane is asked first");
}

// ---- the note --------------------------------------------------------------------

{
  // On a touch screen the tap that brings the note up ends in a click, and by then
  // the note is what lies under the finger.
  let left = 0;
  const note = {}, canvas = {};
  const f = loadFns({ files: ["43-fill.js"], names: ["fillHintPress", "fillHintClick"], stubs: ["hideFillHint"],
    env: { fillHintEl: { contains: (t) => t === note }, fillHintPressed: false, paneFill: {}, toggleFill: () => left++ },
    lets: ["fillHintPressed"] });
  f.fillHintPress({ target: canvas });
  f.fillHintClick();
  eq(left, 0, "a tap on the terminal's top line only brings the note up");
  f.fillHintPress({ target: note });
  f.fillHintClick();
  eq(left, 1, "a tap on the note itself gives the window back");
}

// ---- ⌘B --------------------------------------------------------------------------

{
  const { f, cmds, calls } = world({ sbHidden: true });
  f.syncWindowMode({ fill: { ...FULL } });
  calls.length = 0;
  f.toggleSidebar();
  eq([calls, cmds], [["sidebar shown"], [["pane.fill", { on: false, ...CHROME }]]],
    "asking for the sidebar gives the window back, with it showing");
  f.syncWindowMode({});
  f.toggleSidebar();
  eq(calls.at(-1), "sidebar folded", "after which ⌘B folds it as ever");
}

// ---- a pane another window is filling ------------------------------------------------

{
  const inset = (fit, W, H, exited = null) => {
    const { setInset } = loadFns({ files: ["03-layout.js"], names: ["setInset", "outsizedFrame"], consts: ["MIN_INSET_SCALE"],
      env: { agentGrid: null, cellW: 10, cellH: 20, PAD_X: 6, PAD_Y: 4 } });
    const p = { W, H, exited, info: { fit } };
    setInset(p, 400, 200); // a 40x10 split
    return p;
  };
  ok(160 * 10 * inset(true, 160, 20).gs <= 400, "marked fit, the bigger terminal is scaled down whole");
  eq(inset(false, 160, 20).gs, inset(false, 40, 10).gs, "unmarked, it is a resize in flight and drawn as ever");
  ok(160 * 10 * inset(false, 160, 20, 0).gs <= 400, "but not once the program has exited: that frame is the last one");
}

{
  // The order it happens in: the layout says fit while the page still holds the
  // frame in the old size, and the big one comes after it.
  const p = { id: 1, W: 40, H: 10, exited: null, info: { fit: true } };
  const f = loadFns({ files: ["03-layout.js", "19-messages.js"], names: ["onMessage", "setInset", "outsizedFrame"],
    consts: ["MIN_INSET_SCALE"], stubs: ["findOutput", "setImages", "scheduleDraw"],
    env: { agentGrid: null, cellW: 10, cellH: 20, PAD_X: 6, PAD_Y: 4, pane: () => p } });
  f.setInset(p, 400, 200);
  const before = p.gs;
  f.onMessage({ t: "pane_frame", pane: 1, w: 160, h: 20, cells: [] });
  ok(160 * 10 * p.gs <= 400, "the bigger frame is scaled when it comes, not at the next layout");
  p.info = {};
  f.onMessage({ t: "pane_frame", pane: 1, w: 40, h: 10, cells: [] });
  eq(p.gs, before, "and one in the pane's own size is drawn at its own");
}

// ---- the menus -------------------------------------------------------------------------

{
  const menu = (paneFill) => {
    const { paneMenuItems } = loadFns({ files: ["28-ctxmenu.js", "43-fill.js"], names: ["paneMenuItems", "fillLabel"],
      env: { agentGrid: null, paneFill, panes: new Map([[1, { info: {} }]]), wsPathItems: () => [], paneWsFor: () => "w1",
        multiHost: () => false, appHasFind: () => false, branchCopyText: () => "", paneFlagFor: () => null, paneFlagTarget: () => ({}) },
      stubs: ["pasteText", "sendCmd", "enterCopyMode", "copyScrollback", "renamePane", "toggleFill", "pluginSplitMenu", "flagRowLabel", "flagMenuItems"] });
    return paneMenuItems(1, true).map((i) => i.label || "").join("|");
  };
  has(menu(null), "toggle zoom|fill the window", "the pane's menu offers it beside zoom");
  has(menu({}), "stop filling the window", "and the way back once it is on");
  lacks(menu({}), "toggle zoom", "where zoom would do nothing to be seen");
}

report("fill");
