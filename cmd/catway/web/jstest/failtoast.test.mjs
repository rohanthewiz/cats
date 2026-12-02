// Every toast that reports a failure is held for FAIL_TOAST_MS (34-banner.js),
// and no other toast is.
//
// This is a sweep over the source, not a behaviour test. There are about a
// hundred toast( call sites across the part files and nearly fifty of them are
// failures, so a test per path would be fifty harnesses guarding one keyword
// argument. What actually goes wrong is the next new call site: it copies a
// neighbouring status toast, drops the option, and its failure expires in four
// seconds while the user is looking elsewhere (the reason N-074 existed). A
// scan catches that on the day the line is written.
//
// How a call is judged a failure: its argument text names one. That is a
// reply's error (`res.error`), a caught `err`, or the words the failure
// toasts use ("failed", "blocked", "could not", …). The source is the only
// place that classification can be read from, since the strings are built at
// run time. A call that matches the words but is not a failure goes in
// NOT_FAILURES with the reason, rather than loosening the pattern for
// everyone.
//
//   part file ──calls()──▶ [{ line, args }]  (comments and strings skipped)
//                               │
//              FAILURE_WORDS ───┼──▶ names a failure?  ─┐
//              "FAIL_TOAST_MS" ─┴──▶ held?             ─┴─▶ must agree

import { readPart, parts, ok, report } from "./testutil.mjs";

// The vocabulary of the failure toasts. Kept to whole words and phrases so an
// ordinary status line ("copied 12 chars") cannot match by accident.
const FAILURE_WORDS =
  /res\.error|\berr\b|\berror\b|failed|blocked|no text|could not|scrolled out|unavailable/;

// Calls whose text matches FAILURE_WORDS but that report no failure. Keyed by a
// substring of the call's arguments, which must match exactly one call.
const NOT_FAILURES = {
  // An agent that is blocked is waiting for its user. That is a state, not a
  // request that failed, and this toast only explains why the sidebar came
  // back.
  '" is blocked"': "agent state, not a failed request",
};

// endOfString returns the index of the quote closing the one at i (backslash
// escapes honoured). The same rule as testutil's private helper.
function endOfString(src, i) {
  const q = src[i];
  for (let j = i + 1; j < src.length; j++) {
    if (src[j] === "\\") { j++; continue; }
    if (src[j] === q) return j;
  }
  throw new Error("unterminated string literal");
}

// calls returns every toast(…) call in src with its 1-based line and its raw
// argument text. Comments and string literals are skipped, so the prose about
// toast( in 34-banner.js is not a call, and neither is `function toast(`. The
// part files carry no regex literal containing a quote or a paren, which is
// what would trip a scanner this small. If one ever does, the unterminated
// string or the unbalanced call throws rather than passing.
function calls(src) {
  const out = [];
  for (let i = 0; i < src.length; i++) {
    const c = src[i], next = src[i + 1];
    if (c === "/" && next === "/") { i = src.indexOf("\n", i); if (i < 0) break; continue; }
    if (c === "/" && next === "*") { i = src.indexOf("*/", i) + 1; continue; }
    if (c === '"' || c === "'" || c === "`") { i = endOfString(src, i); continue; }
    if (!src.startsWith("toast(", i)) continue;
    if (/[\w.$]/.test(src[i - 1] || "")) continue; // foo.toast( / mytoast(
    if (/function\s+$/.test(src.slice(Math.max(0, i - 12), i))) continue;
    let depth = 0, j = i + "toast".length;
    for (; j < src.length; j++) {
      const ch = src[j];
      if (ch === '"' || ch === "'" || ch === "`") { j = endOfString(src, j); continue; }
      if (ch === "(") depth++;
      else if (ch === ")" && --depth === 0) break;
    }
    if (depth !== 0) throw new Error("unbalanced toast( call at offset " + i);
    out.push({ line: src.slice(0, i).split("\n").length, args: src.slice(i + "toast(".length, j) });
    i = j;
  }
  return out;
}

const all = [];
for (const f of parts()) for (const c of calls(readPart(f))) all.push({ file: f, ...c });

// A floor on the sweep, so a scanner broken into finding nothing cannot pass
// by having nothing to check. 112 calls when this was written.
ok(all.length >= 100, `the sweep found ${all.length} toast( calls, expected 100 or more`);

const exempt = new Map(Object.keys(NOT_FAILURES).map((k) => [k, 0]));
for (const c of all) {
  const where = `${c.file}:${c.line} toast(${c.args.replace(/\s+/g, " ").slice(0, 90)}…)`;
  const key = [...exempt.keys()].find((k) => c.args.includes(k));
  if (key) exempt.set(key, exempt.get(key) + 1);
  const failure = FAILURE_WORDS.test(c.args) && !key;
  const held = c.args.includes("FAIL_TOAST_MS");
  ok(!failure || held, `${where}\n    reports a failure but is not held for FAIL_TOAST_MS`);
  ok(!held || failure, `${where}\n    is held for FAIL_TOAST_MS but names no failure`);
}
// Each exemption must still match exactly one call: a stale key would
// otherwise sit here excusing nothing, and a broad one excusing several.
for (const [k, n] of exempt) ok(n === 1, `NOT_FAILURES key ${k} matched ${n} calls, want exactly 1`);

report("failtoast");
