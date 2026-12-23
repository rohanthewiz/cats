// The pane header's recent-prompts dropdown (06-chrome.js promptsMenuItems and
// promptRowLabel): how a pane.prompts cmd_result becomes context-menu rows.
//
// The rows are the whole feature from the browser's side — the server has
// already chosen which records are prompts — so these cases pin the shaping:
// a prompt previews on one row and keeps its full text for the tooltip and the
// copy, an age is the bare figure, and every way of having nothing to show
// (a failure, an agent with no readable history, an empty one) opens as a
// sentence rather than as an empty box.

import { loadFns, eq, ok, has, report } from "./testutil.mjs";

const copied = [];
const toasts = [];
const { promptsMenuItems, promptRowLabel } = loadFns({
  files: ["06-chrome.js", "13-agents.js"],
  names: ["promptsMenuItems", "promptRowLabel", "fmtAgeNum"],
  consts: ["PROMPT_ROW_CHARS"],
  env: {
    clipWrite: (t) => { copied.push(t); return Promise.resolve(); },
    toast: (t) => toasts.push(t),
  },
});

// One row per prompt, folded onto one line and cut with a marker.
eq(promptRowLabel("fix\n\n  the   build\n"), "fix the build", "whitespace folds to single spaces");
const long = "x".repeat(200);
eq(promptRowLabel(long).length, 72, "cut to the row budget");
ok(promptRowLabel(long).endsWith("…"), "a cut row is marked");
eq(promptRowLabel(""), "", "empty");

const at = new Date(Date.now() - 2 * 60 * 1000).toISOString();
const items = promptsMenuItems({
  ok: true,
  data: { pane: 3, agent: "claude", prompts: [
    { text: "commit and push", at },
    { text: "line one\nline two" },
  ] },
});
eq(items[0], { head: "last 2 prompts" }, "a heading counts the rows");
eq(items[1].label, "commit and push", "label");
eq(items[1].hint, "2m", "the age is the bare figure");
eq(items[2].hint, "", "no time, no age");
eq(items[2].label, "line one line two", "multi-line prompt previews on one row");
has(items[2].title, "line one\nline two", "the tooltip keeps the full text");

items[2].fn();
eq(copied, ["line one\nline two"], "a click copies the full prompt, newlines and all");

eq(promptsMenuItems({ ok: true, data: { prompts: [{ text: "only" }] } })[0], { head: "last prompt" }, "singular heading");

// Nothing to show is always a sentence.
eq(promptsMenuItems({ ok: true, data: { prompts: [], note: "cats cannot read codex's prompt history" } }),
  [{ note: "cats cannot read codex's prompt history" }], "the server's note");
eq(promptsMenuItems({ ok: true, data: { prompts: [] } }), [{ note: "no prompts yet" }], "empty without a note");
eq(promptsMenuItems({ ok: false, error: "unknown pane 9" }), [{ note: "could not read prompts: unknown pane 9" }], "a failure");
eq(promptsMenuItems(null), [{ note: "could not read prompts: no answer" }], "no answer");

// ---- the control itself, on a pane's header and on an agent grid tile's ------

{
  const sent = [], opened = [];
  let answer;
  const panes = new Map();
  const { promptsSeg } = loadFns({
    files: ["06-chrome.js"],
    names: ["promptsSeg", "openPromptsMenu", "promptsMenuItems", "promptRowLabel"],
    consts: ["PROMPTS_SHOWN", "PROMPT_ROW_CHARS"],
    env: { panes, openCtx: (x, y, items) => opened.push([x, y, items]),
      sendCmdAwait: (cmd, params, cb) => { sent.push([cmd, params]); answer = cb; } },
  });
  // draw rebuilds the header the way renderChrome does: every span is new, and
  // the one before it is gone from the row.
  const draw = (left) => {
    const on = {};
    const span = { on, addEventListener: (t, fn) => { on[t] = fn; },
      getBoundingClientRect: () => ({ left, bottom: 20 }) };
    promptsSeg(7, "claude", (cls, text) => { span.cls = cls; span.text = text; return span; });
    panes.set(7, { chromeInfo: { querySelector: (sel) => (sel === "." + span.cls ? span : null) } });
    return span;
  };
  const fire = (span, type, button = 0) => { let stopped = false; span.on[type]({ button, stopPropagation: () => { stopped = true; } }); return stopped; };
  const reply = { ok: true, data: { prompts: [], note: "none" } };

  const first = draw(100);
  eq([first.text, first.title], ["prompts ▾", "recent prompts sent to claude"], "the control names its agent");
  ok(fire(first, "dblclick"), "a double-click on it is not one on the header (rename; on a tile, leave the grid)");
  fire(first, "mousedown", 2);
  eq(sent, [], "a right-click is left to the pane's menu");
  ok(fire(first, "mousedown"), "nor is a press on it one on the header (focus, drag)");
  eq(sent, [["pane.prompts", { pane: 7, limit: 5 }]], "the press alone asks for that pane's prompts: a rebuilt header gets no click");
  eq(opened, [], "and opens nothing until they arrive");

  draw(140); // another agent's state moved while the read was out
  answer(reply);
  eq(opened, [[140, 22, [{ note: "none" }]]], "the menu opens under the control as it is now, not the one pressed");

  fire(draw(100), "mousedown");
  panes.delete(7);
  answer(reply);
  eq(opened.length, 1, "a pane that left the screen meanwhile opens nothing");
}

report("prompts");
