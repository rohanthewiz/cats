// The find bar's matching and routing (23-find.js, 23-findsession.js).
//
// Three things here are easy to get subtly wrong and hard to see wrong: which row
// of the buffer a match is on once lines wrap (a match on the wrong row scrolls the
// pane to the wrong place), which pane keeps ⌘F for itself, and whether a message
// is recognised on screen after the agent has rendered and wrapped it.

import { loadFns, eq, ok, report } from "./testutil.mjs";

const F = loadFns({
  files: ["23-find.js", "23-findsession.js"],
  names: ["findPattern", "wideAt", "textRows", "screenRows", "rowGap", "findIn", "nearestMatch", "viewTop",
    "findSource", "findLanded", "squash", "hitNeedle", "needleAt", "hitLine", "rowsMoved", "huntStep"],
  env: { isToolPane: (id) => id === 7 }, // pane 7 is a ced
});
const find = (text, cols, q, cs) => F.findIn(F.textRows(text), cols, F.findPattern(q, cs), 100);
const where = (ms) => ms.map((m) => [m.r0, m.c0, m.r1, m.c1, m.n].join(","));

// ---- the pattern ------------------------------------------------------------

eq(F.findPattern("  \t ", false), null, "a blank query is no pattern, not one that matches everywhere");
eq(where(find("a.b axb\nA.B", 80, "a.b", false)), ["0,0,0,2,0", "1,0,1,2,0"], "characters are literal, case is not");
eq(where(find("a.b A.B", 80, "A.B", true)), ["0,4,0,6,0"], "unless case is asked for");
for (const q of ["(", "[x]", "a\\b", "$1", "^", "{2}", "a|b", "c++", "-", "/"]) {
  eq(find("pre " + q + " post", 80, q, false).length, 1, `${q} is matched as itself`);
}
eq(where(find("foo   bar", 80, "foo bar", false)), ["0,0,0,8,0"], "one space matches a run of them");

// ---- rows: wrapped lines, wide text -------------------------------------------

eq(where(find("\n\nx foo foo\nfoo", 80, "foo", false)), ["2,2,2,4,0", "2,6,2,8,1", "3,0,3,2,0"],
  "rows count from the top, blank ones included, and matches are numbered along their row");
eq(where(find("0123456789abc\nneedle".replace("9abc", "9\nabc"), 10, "89ab", false)), ["0,8,1,1,0"],
  "a full row runs on into the next");
eq(where(find("012345 foo\nbar", 10, "foo bar", false)), [], "a full row was cut mid-word, not at a space");
eq(where(find("01234 foo\nbar", 10, "foo bar", false)), ["0,6,1,2,0"], "a row one short was cut at one");
eq(where(find("0123 foo\nbar", 10, "foo bar", false)), [], "a shorter row is a line of its own");
eq(where(find("0123456789\n0123456789\n01", 10, "9012345678901", false)), ["0,9,2,1,0"], "a match can span three rows");
// 漢 needs two columns and one is left, so the row is one short with no space lost.
eq(where(find("日本語日x\n漢字", 10, "x漢", false)), ["0,4,1,0,0"], "a wide character pushed to the next row is not a gap");
eq(F.textRows("日本 a\n👩\u200d👧\nabc").map((r) => r.w), [6, 4, 3], "widths are in columns");
eq(find("aaaa", 80, "a", false).length, 4, "adjacent matches are separate");
eq(F.findIn(F.textRows("aaaa"), 80, F.findPattern("a"), 3).length, 3, "and the cap holds");

// ---- the same text from the cells on screen -----------------------------------

function screen(W, lines, scroll) {
  const cells = [];
  for (const l of lines) {
    const row = [];
    for (const ch of l) { row.push({ s: ch }); if (ch > "\u2e80") row.push({ s: "" }); }
    while (row.length < W) row.push({ s: " " });
    cells.push(...row);
  }
  return { W, H: lines.length, cells, scroll: scroll || null, modes: {}, exited: null, agent: "" };
}
{
  const lines = ["日本 needle", "", "0123456789ne", "edle  x   "];
  const p = screen(12, lines);
  const rows = F.screenRows(p);
  eq(rows.map((r) => r.s), ["日本 needle", "", "0123456789ne", "edle  x"], "rows read back trimmed");
  eq(rows.map((r) => r.w), F.textRows(lines.join("\n").replace(/ +$/, "")).map((r) => r.w), "as wide as the capture says they are");
  const ms = F.findIn(rows, 12, F.findPattern("needle"), 100);
  eq(where(ms), where(find("日本 needle\n\n0123456789ne\nedle  x", 12, "needle")),
    "a match has the same row and number on screen as in the buffer, which is what ties the two together");
  eq(rows[0].x[ms[0].c0], 5, "and its column allows for the wide characters before it");
}

// ---- where a search starts, and scrolling ----------------------------------------

{
  const ms = [{ r0: 3 }, { r0: 10 }, { r0: 10 }, { r0: 40 }];
  eq(F.nearestMatch(ms, 20), 2, "the last match at or above the view");
  eq(F.nearestMatch(ms, 1), 0, "or the first below when there is none");
  eq(F.nearestMatch([], 5), -1, "or nothing");

  const at = (max, off) => ({ scroll: { max, off, rows: 20 } });
  eq(F.viewTop(at(100, 30)), 70, "the top row is measured from the top of the buffer");
  eq(F.viewTop({ scroll: null }), 0, "and is 0 with no scrollback");
  const sent = { top: 100, off: 0 };
  ok(!F.findLanded(at(105, 0), sent), "output at the live bottom is not a scroll landing");
  ok(F.findLanded(at(105, 60), sent), "leaving the bottom is");
  ok(!F.findLanded(at(120, 70), { top: 50, off: 50 }), "nor is output below a scrolled view");
  ok(F.findLanded(at(100, 0), { top: 50, off: 50 }), "returning to the bottom is");
}

eq(F.findSource({ exited: null, modes: { alt: false }, agent: "claude" }), "buffer", "an agent on the main screen has scrollback");
eq(F.findSource({ exited: null, modes: { alt: true }, agent: "claude" }), "session", "a full-screen agent has its session");
eq(F.findSource({ exited: null, modes: { alt: true }, agent: "" }), "screen", "a pager has the screen");
eq(F.findSource({ id: 7, exited: null, modes: { alt: true }, agent: "ced" }), "screen", "an editor is no agent, whatever it calls itself");
eq(F.findSource({ exited: 0, modes: { alt: false }, agent: "" }), "screen", "and so has an exited pane");

// ---- recognising a message on screen ----------------------------------------------

{
  const re = F.findPattern("device grants", false);
  const text = "Intro line.\n\nThe desk **doesn't** support [device grants](https://x.test/device/grants) yet: `catctl device-grants` fails.\n- next";
  const n = F.hitNeedle(text, re);
  const drawn = [
    "❯ something about device grants, earlier",
    "",
    "⏺ The desk doesn't support device ",
    "  grants yet: catctl device-grants",
    "  fails.",
  ];
  const at = F.needleAt(F.screenRows(screen(40, drawn)), n);
  eq([at.y, drawn[at.y].slice(at.c, at.c + 6)], [2, "device"], "found through markdown, a bullet, wrapping and indent, and not the other mention");
  eq(F.needleAt(F.screenRows(screen(40, drawn.slice(0, 2))), n), null, "not found where only the words are");
  eq(F.hitNeedle("ok", F.findPattern("ok")), null, "too little to tell a message by");
  const arrow = F.hitNeedle("the build -> deploy step", F.findPattern("->"));
  const a = F.needleAt(F.screenRows(screen(40, ["the build -> deploy step"])), arrow);
  ok(a && a.c <= 13, "a match with no letters is placed by its neighbours");
}
ok(F.hitLine("x".repeat(500) + " the\n  needle is here", F.findPattern("needle")).startsWith("…"), "a result line starts near its match");
ok(F.hitLine("x".repeat(500) + " the\n  needle is here", F.findPattern("needle")).includes("the needle is here"), "with its whitespace folded");

// ---- the wheel ---------------------------------------------------------------------

{
  const doc = Array.from({ length: 60 }, (_, i) => `line number ${i} of the text`);
  const view = (top) => doc.slice(top, top + 20);
  eq(F.rowsMoved(view(30), view(23), -1), 7, "a view that went up seven rows");
  eq(F.rowsMoved(view(10), view(16), 1), 6, "and down six");
  eq(F.rowsMoved(view(40), view(10), -1), 0, "a whole page leaves nothing to line up");
  eq(F.huntStep(10, 0, 40), 5, "which halves the step");
  eq(F.huntStep(10, 10, 40), 15, "a small move grows it, by half at most");
  eq(F.huntStep(20, 40, 40), 11, "a large one shrinks it to fit");
  eq(F.huntStep(1, 0, 40), 1, "never to nothing");
}

// ---- the pane changing under an open bar ------------------------------------------------

// A pager quits back to a shell with the bar still open. The search moves to the
// shell's scrollback, starts from its newest match, and does not scroll the pane.
{
  const sent = [];
  let reply = null;
  const f = loadFns({
    files: ["23-find.js"],
    names: ["findOutput", "findQuery", "matchBuffer", "matchScreen", "findCapture", "findCaptureSoon", "findScroll",
      "findStep", "findLanded", "findSource", "findPattern", "textRows", "wideAt", "screenRows", "rowGap", "findIn",
      "nearestMatch", "viewTop"],
    consts: ["FIND_CAP", "FIND_LOST_MS"],
    stubs: ["yieldFind", "isToolPane", "stopHunt", "dropSessionList", "renderFindCount", "scheduleDraw", "sessionQuery", "sessionOutput", "setTimeout", "clearTimeout"],
    env: { sendCmd: (n, a) => sent.push([n, a.delta]), sendCmdAwait: (_n, _a, cb) => { reply = cb; },
      requestAnimationFrame: () => 1 },
  });
  const p = Object.assign(screen(20, ["a needle", "end"]), { id: 1, modes: { alt: true } });
  p.find = { src: "screen", input: { value: "needle" }, matchCase: false, re: f.findPattern("needle"), matches: [], cur: -1,
    anchor: 1, rows: null, busySince: 0, again: false, timer: 0, cost: 0, raf: 0, want: false, sent: null, lastScroll: null, countEl: {} };
  p.modes.alt = false;
  f.findOutput(p);
  p.scroll = { max: 98, off: 0, rows: 2 };
  const buf = Array.from({ length: 100 }, (_, i) => (i === 10 || i === 60 ? "needle" : "hay"));
  reply({ ok: true, data: { text: buf.join("\n") } });
  eq(p.find.matches.map((m) => m.r0), [10, 60], "the scrollback is searched once the pager has gone");
  eq(p.find.cur, 1, "from the newest match");
  eq(sent, [], "and the pane is not moved: nobody asked");
  f.findStep(p, -1);
  eq(sent, [["scroll", 9 - 98]], "a step does move it, with the match in the middle of the view");
  f.findStep(p, -1);
  eq(sent.length, 1, "and a second step waits for the first scroll to land");
  p.scroll = { max: 98, off: 89, rows: 2 };
  f.findOutput(p);
  eq(sent[1], ["scroll", 59 - 9], "then goes on from where it really is");
}

// ---- who gets ⌘F ---------------------------------------------------------------------

// The focused pane by what is running in it: the agent label, the two terminal
// modes, and whether the rollup files it with the tools.
const PANE = {
  shell:  { agent: "", modes: { alt: false, kitty: 0 } },
  fish:   { agent: "", modes: { alt: false, kitty: 5 } },
  less:   { agent: "", modes: { alt: true, kitty: 0 } },
  nvim:   { agent: "", modes: { alt: true, kitty: 1 } },
  claude: { agent: "claude", modes: { alt: true, kitty: 7 } },
  inline: { agent: "codex", modes: { alt: false, kitty: 7 } },
  ced:    { agent: "ced", modes: { alt: true, kitty: 1 }, tool: true },
  todo:   { agent: "", modes: { alt: true, kitty: 1 }, tool: true },
  // The pane of a plugin that has quit to a shell keeps its plugin id.
  quit:   { agent: "", modes: { alt: false, kitty: 0 }, tool: true },
};
function keys(over) {
  const log = [];
  const o = Object.assign({ in: "shell", open: false, ui: false, focus: false, copy: false }, over);
  const pane = Object.assign({ id: 1, exited: null }, PANE[o.in], over && over.pane);
  pane.find = o.open ? { bar: { contains: () => o.focus } } : null;
  const f = loadFns({
    files: ["20-keys.js", "23-find.js"],
    names: ["findKey", "findNextChord", "zoomChord", "appHasFind"],
    env: {
      uiOpen: () => o.ui, findPane: o.open ? pane : null, document: { activeElement: null },
      zoomStep: (d) => log.push("zoom" + d), focusedPaneId: () => 1, panes: new Map([[1, pane]]),
      isToolPane: () => !!pane.tool, copyModePane: o.copy ? pane : null,
      openFind: (id) => log.push("open" + id), findEnter: (_p, d) => log.push("step" + d),
      sendMsg: (m) => log.push([m.t, m.code, m.key, m.mods, m.kind].join(" ")), clearStaleSelections: () => {},
    },
  });
  return (over2) => {
    const e = Object.assign({ type: "keydown", code: "KeyF", metaKey: false, ctrlKey: false, altKey: false,
      shiftKey: false, repeat: false, prevented: false }, over2);
    e.preventDefault = () => { e.prevented = true; };
    const mine = f.findKey(e);
    return [mine, e.prevented, log.splice(0).join()];
  };
}
const cmdF = { metaKey: true }, ctrlAltF = { ctrlKey: true, altKey: true };
eq(keys({})(cmdF), [true, true, "open1"], "⌘F over a shell opens the bar");
for (const w of ["fish", "less", "claude", "inline", "quit"]) {
  eq(keys({ in: w })(cmdF), [true, true, "open1"], `and over ${w}`);
  eq(keys({ in: w })(ctrlAltF), [true, true, "open1"], `Ctrl+Alt+F too, over ${w}`);
}
// Not claimed here means onKey goes on to CMD_TO_PANE, which sends ⌘F down.
for (const w of ["ced", "todo", "nvim"]) {
  eq(keys({ in: w })(cmdF), [false, false, ""], `⌘F over ${w} is the app's`);
  eq(keys({ in: w })(Object.assign({ key: "ƒ" }, ctrlAltF)), [true, true, "key KeyF f 8 d"], `and Ctrl+Alt+F reaches ${w} as ⌘F`);
}
eq(keys({ in: "ced" })(Object.assign({ type: "keyup" }, ctrlAltF)), [true, true, "key KeyF f 8 u"], "its release goes the same way");
eq(keys({ in: "ced", copy: true })(ctrlAltF), [false, false, ""], "but copy mode has the keyboard over an app as well");
eq(keys({ in: "ced", pane: { exited: 0 } })(cmdF), [true, true, "open1"], "an app that has exited leaves text to search");
eq(keys({})({ ctrlKey: true }), [false, false, ""], "Ctrl+F is the shell's");
eq(keys({})({ metaKey: true, shiftKey: true }), [false, false, ""], "⌘⇧F is not find's");
eq(keys({ ui: true })(cmdF), [false, false, ""], "nor is anything while a dialog is up");
eq(keys({ open: true })({ code: "KeyG", metaKey: true, shiftKey: true }), [true, true, "step1"], "⌘⇧G steps with the keyboard in the terminal");
eq(keys({})({ code: "KeyG", metaKey: true }), [false, false, ""], "but only while the bar is open");
eq(keys({ open: true, focus: true })({ code: "KeyA" }), [true, false, ""], "typing in the bar never reaches the pane, and is left to the field");
eq(keys({ open: true, focus: true })({ type: "keyup", code: "KeyA" }), [true, false, ""], "nor does the key coming up");
eq(keys({ open: true, focus: true })({ code: "Equal", metaKey: true }), [true, true, "zoom1"], "zoom still works from it");
eq(keys({ open: true })({ code: "KeyA" }), [false, false, ""], "typing in the terminal beside it does");

// A tool started in the pane being searched takes the bar down with it.
{
  const closed = (w, over) => {
    let n = 0;
    const p = Object.assign({ id: 1, exited: null }, PANE[w], over);
    loadFns({ files: ["23-find.js"], names: ["yieldFind", "appHasFind"],
      env: { findPane: p, isToolPane: () => !!p.tool, closeFind: () => { n++; } } }).yieldFind();
    return n;
  };
  eq(closed("ced"), 1, "ced starting closes the bar");
  eq(closed("ced", { modes: { alt: false, kitty: 0 } }), 0, "though not before it has the screen");
  eq(closed("claude"), 0, "an agent does not");
  eq(closed("claude", { agent: "" }), 0, "even in the moment before cats knows it for one");
  eq(closed("quit"), 0, "nor does a shell a plugin left behind");
}

report("find");
