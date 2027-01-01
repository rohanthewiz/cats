// The workspace row's dot: one glyph carrying two facts (07-workspaces.js).
//
// The dot used to say one thing — ● here, ○ not here — and now says two, on
// two channels of the same mark:
//
//   shape    ● / ○      which workspace the keyboard is in
//   colour   class      whether this checkout is level with its remote
//
// That split is the whole design, and it is exactly the kind of thing that
// silently regresses: a future edit that colours the dot by rebuilding its
// textContent, or that drops the class on the focused row because the row's own
// accent colour "already covers it", loses one of the two channels without
// breaking anything a screenshot would catch. So both are pinned here
// independently — every combination of focus and sync state.
//
// gitSyncText is pinned alongside because it is the only place the sync state
// is turned into words, and it is read twice: by the dot's tooltip and by the
// hover card's Git row. One wording, two call sites.
//
// The checked-out branch's mark (branchMark) is here too, since what matters most
// about it is that it is separate: it must never recolour the dot, and the dot
// must never stand in for it.

import { loadFns, ok, eq, has, lacks, report } from "./testutil.mjs";

// A DOM stub the size of what gitDot actually touches: a span with a class, a
// title and text. Nothing here needs a real document.
function element() {
  return {
    className: "", textContent: "", title: "", kids: [],
    setAttribute() {},
    appendChild(k) { this.kids.push(k); },
  };
}

function world(rows) {
  const wsGit = new Map(rows.map((r) => [r.ws, r]));
  return loadFns({
    files: ["07-workspaces.js"],
    names: ["gitDot", "gitSyncText", "branchMark", "gitHeadTag", "gitHeadText"],
    env: {
      wsGit,
      document: { createElement: () => element(), createElementNS: () => element() },
      SVGNS: "",
      nOf: (n, noun) => n + " " + noun + (n === 1 ? "" : "s"),
    },
  });
}

const NONE = world([]);

// ---- the shape channel: focus, unchanged --------------------------------------

{
  const f = world([]);
  eq(f.gitDot({ id: "w1", active: true }).textContent, "●", "the focused row keeps its filled dot");
  eq(f.gitDot({ id: "w1", active: false }).textContent, "○", "an unfocused row keeps its hollow dot");
}

// ---- the colour channel: sync state -------------------------------------------

{
  const f = world([
    { ws: "w1", sync: "synced", branch: "main", remote: "origin" },
    { ws: "w2", sync: "ahead", branch: "main", remote: "origin", ahead: 3 },
    { ws: "w3", sync: "behind", branch: "master", remote: "upstream" },
  ]);
  eq(f.gitDot({ id: "w1", active: false }).className, "ws-dot git-synced", "in sync takes the synced class");
  eq(f.gitDot({ id: "w2", active: false }).className, "ws-dot git-ahead", "unpushed commits take the ahead class");
  eq(f.gitDot({ id: "w3", active: false }).className, "ws-dot git-behind", "a remote ahead of us takes the behind class");
}

// The two channels are independent: the FOCUSED row must still be coloured.
// This is the regression the CSS specificity note exists for — the focused
// row's accent colour would otherwise win, and the focused workspace is the one
// the user is most likely to be looking at.
{
  const f = world([{ ws: "w1", sync: "behind", branch: "main", remote: "origin" }]);
  const dot = f.gitDot({ id: "w1", active: true });
  eq(dot.textContent, "●", "the focused row is still marked as focused");
  eq(dot.className, "ws-dot git-behind", "...and still carries its sync colour");
}

// A workspace with no entry in the rollup gets no colour class at all, and so
// inherits the row's colour exactly as it did before any of this existed. This
// is the majority state, not an error case: not a git checkout, no remote, on
// another host, or simply not swept yet.
{
  const dot = NONE.gitDot({ id: "w9", active: false });
  eq(dot.className, "ws-dot", "an unknown workspace takes no colour class");
  eq(dot.textContent, "○", "...and still says whether it is focused");
}

// An entry that somehow arrives with no sync value is treated as unknown rather
// than producing a "git-undefined" class that matches no rule.
{
  const f = world([{ ws: "w1", branch: "main" }]);
  eq(f.gitDot({ id: "w1", active: false }).className, "ws-dot", "a sync-less entry takes no colour class");
}

// ---- the tooltip --------------------------------------------------------------

// Both meanings are said, because a user who has just noticed the dot has no
// way to know which of the two changed.
{
  const f = world([{ ws: "w1", sync: "synced", branch: "main", remote: "origin" }]);
  const t = f.gitDot({ id: "w1", active: true }).title;
  has(t, "current workspace", "the tooltip says the focus half");
  has(t, "in sync", "the tooltip says the sync half");
}
{
  const t = NONE.gitDot({ id: "w9", active: false }).title;
  eq(t, "not the current workspace", "with nothing to say about git, the tooltip says only the focus half");
}

// ---- gitSyncText: the wording -------------------------------------------------

// The pair that was actually compared is named out loud. Neither half is safe
// to assume: a tree still on master, or one whose main pushes to a fork rather
// than to origin, would otherwise report a state the user cannot account for.
{
  const f = NONE;
  has(f.gitSyncText({ sync: "behind", branch: "master", remote: "upstream" }), "master vs upstream",
    "behind names the branch and remote compared");
  has(f.gitSyncText({ sync: "behind", branch: "main", remote: "origin" }), "pull",
    "behind says what to do about it");
  has(f.gitSyncText({ sync: "ahead", branch: "main", remote: "origin", ahead: 1 }), "1 commit to push",
    "one unpushed commit is singular");
  has(f.gitSyncText({ sync: "ahead", branch: "main", remote: "origin", ahead: 4 }), "4 commits to push",
    "several unpushed commits are plural and counted");
  // Behind deliberately carries no number — the poll never fetches, so the
  // commits on the other side are not here to be counted.
  lacks(f.gitSyncText({ sync: "behind", branch: "main", remote: "origin" }), "commits to push",
    "behind does not claim a push");
  eq(f.gitSyncText(undefined), "", "no entry produces no text");
  eq(f.gitSyncText({}), "", "an entry with no sync produces no text");
  // An ahead entry with no count still says something useful rather than "0".
  has(f.gitSyncText({ sync: "ahead", branch: "main", remote: "origin" }), "commits to push",
    "an uncounted ahead still reads as work to push");
}

// The defaults keep a malformed entry readable rather than printing "undefined"
// into a tooltip.
{
  const s = NONE.gitSyncText({ sync: "synced" });
  has(s, "main vs origin", "a branch-less entry falls back to the usual pair");
  ok(!s.includes("undefined"), "no undefined leaks into the wording");
}

// ---- the checked-out branch: a mark of its own ----------------------------------

const head = (sync, ahead) => ({ sync, branch: "topic", remote: "origin", ahead });
// markOf is [tag, class] as the row would draw them, or null for no mark.
const markOf = (g) => {
  const m = NONE.branchMark(g);
  return m && [m.kids[1].textContent, m.className];
};

{
  eq(markOf({ head: head("unpublished", 1) }), ["local", "branch-mark git-ahead"], "a branch the remote does not have is local");
  eq(markOf({ head: head("unpublished") }), ["local", "branch-mark git-ahead"], "...even before it has a commit");
  eq(markOf({ head: head("ahead", 2) }), ["↑2", "branch-mark git-ahead"], "unpushed commits are counted");
  eq(markOf({ head: head("behind") }), ["↓", "branch-mark git-behind"], "a branch the remote is ahead on");
  eq(markOf({ head: head("diverged", 3) }), ["↑3↓", "branch-mark git-behind"], "commits on both sides show both");
}

// Nothing to do, nothing drawn: a mark on every row would be a mark nobody reads.
{
  eq(markOf({ head: head("synced") }), null, "a branch in sync has no mark");
  eq(markOf({ sync: "ahead", branch: "main", ahead: 1 }), null, "the trunk's state is the dot's to show");
  eq(markOf(undefined), null, "nor has a workspace with no answer");
  eq(markOf({ head: head("sideways") }), null, "nor a state from a newer server");
}

// The two are independent. An unpushed branch under a level trunk keeps the
// trunk's green, and one in a repository with no trunk colours nothing.
{
  const f = world([
    { ws: "w1", sync: "synced", branch: "main", remote: "origin", head: head("unpublished", 1) },
    { ws: "w2", sync: "", head: head("ahead", 2) },
  ]);
  eq(f.gitDot({ id: "w1" }).className, "ws-dot git-synced", "an unpushed branch does not recolour the trunk's dot");
  eq(f.gitDot({ id: "w2" }).className, "ws-dot", "a branch with no trunk leaves the dot plain");
  has(f.gitDot({ id: "w1" }).title, "main vs origin: in sync", "the dot's tooltip keeps the trunk");
  has(f.gitDot({ id: "w1" }).title, "topic is not on origin", "...and adds the branch");
}

{
  const t = (sync, n) => NONE.gitHeadText({ head: head(sync, n) });
  eq(t("unpublished", 1), "topic is not on origin — 1 commit only here", "one commit is singular");
  eq(t("unpublished"), "topic is not on origin — no commits of its own yet", "a branch just cut has nothing to lose");
  eq(t("ahead", 2), "topic vs origin: 2 commits to push", "ahead says how many");
  has(t("behind"), "pull", "behind says what to do about it");
  lacks(t("diverged", 1), "— pull", "diverged does not advise a pull, which would undo a rebase");
  eq(t("synced"), "topic vs origin: in sync", "in sync is said in words, having no mark");
  eq(NONE.gitHeadText({ sync: "synced" }), "", "no checked-out branch, no text");
}

report("workspace sync dot");
