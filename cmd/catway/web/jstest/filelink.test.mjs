// ⌘-click on plain-text file paths (19-messages.js filePathAt /
// fileCandidate / linkAt).
//
// What is pinned here is what the text scan hands to file.stat and then to
// the editor: the path exactly as printed (no trailing period, no line suffix
// glued on, no surrounding prose), the 1-based line and column from each
// spelling toolchains use, and the span the hover underlines. Whether the
// path is a FILE is the pane's machine's answer (file.stat), wired in
// 24-upload.js and exercised in the app; this file is the syntax half.

import { loadFns, eq, ok, report } from "./testutil.mjs";

const fns = loadFns({
  files: ["19-messages.js"],
  names: ["filePathAt", "fileCandidate", "joinedRowsAt", "plainUrlAt", "trimUrlTail", "linkAt"],
  consts: ["URL_MAX_ROWS"],
});
const { filePathAt, fileCandidate, linkAt } = fns;

// pane builds the client-side shape of a pane's grid from text rows, padded
// to width W with blank cells (as urlclick.test.mjs does).
function pane(W, rows) {
  const cells = [];
  for (const r of rows) {
    if (r.length > W) throw new Error("row wider than pane: " + r);
    for (const ch of r.padEnd(W, " ")) cells.push({ s: ch });
  }
  return { W, H: rows.length, cells, links: [] };
}

// ref is filePathAt reduced to [path, line, col] for the common assertions.
const ref = (p, x, y) => {
  const r = filePathAt(p, x, y);
  return r ? [r.file.path, r.file.line, r.file.col] : null;
};

// --- the screenshot: an agent's bullet list of findings ---
{
  const rows = [
    "• NP-01: tuple/tuple.go:441-445 (scanDecimal) rejects",
    "• NP-02: segalloc.go:245-282 has an unreachable errS",
    "• NP-08: stdlib/stdlib.go:296-306 folds all encrypti",
    "  chunks before manifest.json and trusts presence of",
  ];
  const p = pane(60, rows);
  const col = (r, s) => rows[r].indexOf(s);
  eq(ref(p, col(0, "tuple/") + 2, 0), ["tuple/tuple.go", 441, 0], "dir/file:L-M → the range's first line");
  eq(ref(p, col(0, "441") + 1, 0), ["tuple/tuple.go", 441, 0], "clicking the line number opens the same place");
  eq(ref(p, col(1, "segalloc"), 1), ["segalloc.go", 245, 0], "bare file with a line range");
  eq(ref(p, col(2, "stdlib/"), 2), ["stdlib/stdlib.go", 296, 0], "another dir/file");
  eq(ref(p, col(3, "manifest"), 3), ["manifest.json", 0, 0], "a bare filename with no line still opens");
  eq(ref(p, col(0, "scanDecimal") + 2, 0), null, "prose beside it is not a path");
  eq(ref(p, col(0, "NP-01"), 0), null, "an ID is not a path");
  const hit = filePathAt(p, col(0, "tuple/"), 0);
  eq([hit.a, hit.b], [col(0, "tuple/"), col(0, " (scanDecimal)") - 1], "underline covers path and range");
}

// --- every location spelling, 1-based out ---
{
  const cases = [
    ["./cmd/x.go:12:5: undefined: foo", ["./cmd/x.go", 12, 5], "go vet: path:line:col:"],
    ["    foo_test.go:42: want 1", ["foo_test.go", 42, 0], "go test: indented, line then colon"],
    ["/Users/me/projs/a/b.go:7 +0x1d", ["/Users/me/projs/a/b.go", 7, 0], "panic trace: absolute"],
    ["~/notes/todo.md", ["~/notes/todo.md", 0, 0], "home-relative"],
    ["../up/one.ts(12,5): error TS2304", ["../up/one.ts", 12, 5], "TypeScript (line,col)"],
    ["see docs/a.md#L30-L40 for it", ["docs/a.md", 30, 0], "#L anchor"],
    ["Makefile:12: *** missing separator", ["Makefile", 12, 0], "no extension, but a line"],
    ["cmd/catway/web/js/19-messages.js:211", ["cmd/catway/web/js/19-messages.js", 211, 0], "deep path"],
    ["x.go:441–445", ["x.go", 441, 0], "en-dash range"],
  ];
  for (const [line, want, what] of cases) {
    const p = pane(70, [line]);
    const x = line.indexOf(want[0]); // the path's first character
    eq(ref(p, x, 0), want, what);
  }
}

// --- prose around a path is not part of it ---
{
  const p = pane(60, ["Edit cmd/x.go. Then (see util/y.go) and `z.go`, done"]);
  eq(ref(p, 6, 0), ["cmd/x.go", 0, 0], "sentence period dropped");
  eq(filePathAt(p, 6, 0).b, 12, "and not underlined");
  eq(ref(p, 13, 0), null, "the period itself is not a link");
  eq(ref(p, 26, 0), ["util/y.go", 0, 0], "parenthesised");
  eq(ref(p, 41, 0), ["z.go", 0, 0], "backticked");
  eq(ref(p, 40, 0), null, "the backtick is not part of it");
}

// --- Python names the line in prose after the path ---
{
  const p = pane(60, ['  File "/srv/app/main.py", line 12, in <module>']);
  eq(ref(p, 10, 0), ["/srv/app/main.py", 12, 0], "Python traceback line");
}

// --- a path soft-wrapped across rows comes along whole ---
{
  const W = 20;
  const line = "error in internal/app/commands.go:2012";
  const p = pane(W, [line.slice(0, W), line.slice(W)]);
  eq(ref(p, 12, 0), ["internal/app/commands.go", 2012, 0], "click on the head");
  eq(ref(p, 3, 1), ["internal/app/commands.go", 2012, 0], "click on the wrapped tail");
}

// --- fileCandidate: what is worth a stat ---
ok(fileCandidate("x.go", false), "name.ext");
ok(fileCandidate(".bashrc", false), "dotfile");
ok(fileCandidate("cmd/catway", false), "a slash (a dir stats as one and is dropped there)");
ok(fileCandidate("Makefile", true), "no extension but a line");
ok(!fileCandidate("Makefile", false), "no extension, no slash, no line: a word");
ok(!fileCandidate("3.14", false), "a number");
ok(!fileCandidate("v1.2.3", false), "a version");
ok(!fileCandidate("..", false), "dots");
ok(!fileCandidate("~", false), "bare home");
ok(!fileCandidate("-", false), "a dash");

// --- linkAt: a URL beats the path-shaped text inside it ---
{
  const p = pane(60, ["docs: https://x.io/guide/a.md and local/b.md"]);
  eq(linkAt(p, 20, 0).url, "https://x.io/guide/a.md", "inside a URL, the URL wins");
  ok(!linkAt(p, 20, 0).file, "and it is not also a file link");
  eq(linkAt(p, 38, 0).file.path, "local/b.md", "outside it, the path is found");
}

report("filelink");
