  // ---- Sidebar (WS8) ----
  function stClass(state) {
    return state === "working" ? "st-working" : state === "blocked" ? "st-blocked"
      : state === "done" ? "st-done" : state === "idle" ? "st-idle"
      : state === "blank" ? "st-blank" : "st-unknown";
  }

  // markerState folds a rollup item's flags into the display state:
  // idle+unseen renders as the "done" attention tier (cats's teal dot), and an
  // idle agent whose conversation has had nothing asked of it — a fresh launch
  // or a /clear (it.blank: "new" | "cleared") — as "blank", a light-brown dot
  // (white in AGENTS; see 11-agentlist.css).
  // Blank is checked first: a blank conversation has done no work, so an
  // unseen flag still standing from the conversation before a /clear is stale.
  function markerState(it) {
    if (it.state === "idle" && it.blank) return "blank";
    return it.state === "idle" && !it.seen ? "done" : it.state;
  }

  // originWord names how an agent's current conversation began — the server's
  // origin, "startup" | "clear" | "resume" — as a past-tense verb, so it reads
  // with an age after it: "started 2h ago", "cleared 5m ago", "resumed 1d ago".
  // "" when the origin is unknown, which drops the field wherever it is drawn.
  //
  // Not drawn while the conversation is blank (state "blank"): the blank word
  // ("new" / "cleared") already says the same thing in the state's own slot.
  // The origin is what is left of that once the first prompt has gone in.
  function originWord(origin) {
    return origin === "startup" ? "started" : origin === "clear" ? "cleared"
      : origin === "resume" ? "resumed" : "";
  }

  // originPhrase spells an origin out with its age: "cleared 5m ago", or the
  // bare verb when the instant is unknown (at = 0). Read off the clock each
  // call, so a caller that re-asks gets a current age.
  function originPhrase(word, at) {
    return word + (at ? " " + fmtAge(Date.now() - at) : "");
  }

  // paintOrigin (re)writes the pane header's origin label from its element's
  // data: data-word (originWord's verb) and data-at (the absolute instant the
  // pane entered the conversation, absent when the server could not say).
  // Re-run by the agents tick (13-agents.js), since nothing else redraws a
  // header whose only change is the passing of time. The title adds the clock
  // time, for an age that has rounded to hours or days.
  function paintOrigin(el) {
    const word = el.dataset.word || "", at = Number(el.dataset.at) || 0;
    el.textContent = originPhrase(word, at);
    el.title = "conversation " + el.textContent
      + (at ? " (" + new Date(at).toLocaleString([], { dateStyle: "medium", timeStyle: "short" }) + ")" : "");
  }

  // fillOrigin stamps an origin label's data and paints it. at is the absolute
  // instant (0 = unknown).
  function fillOrigin(el, word, at) {
    el.dataset.word = word;
    if (at) el.dataset.at = String(at);
    paintOrigin(el);
    return el;
  }

  // paneRef renders a server handle ("w1:p3") for display, swapping the opaque
  // workspace id for the workspace's name ("cats:p3"). Every pane reference the
  // user sees goes through here — the pane header, tooltip, dialog title, agents
  // rollup, palette, copy-mode bar and the pane hover card — so one form is
  // worth learning. The one exception is the pane rows in a workspace's
  // dropdown, which sit under their workspace's own name and so drop it
  // (paneLocalRef). Before the first layout arrives there is no name to
  // resolve; the id stands in, and applyLayout re-renders each header once it
  // does.
  function paneRef(pub, paneID) {
    if (!pub) return "#" + paneID;
    const i = pub.indexOf(":");
    if (i < 0) return pub;
    return wsName(pub.slice(0, i)) + pub.slice(i);
  }

  // The workspace's display name, falling back to its id until a layout arrives.
  function wsName(id) {
    const w = layoutMsg && layoutMsg.workspaces.find((x) => x.id === id);
    return (w && w.name) || id;
  }

  // Is this workspace closed to plugins and agents? The lock lives on the layout,
  // while the agents rollup is its own message keyed by workspace id, so a row in
  // AGENTS has to look the flag up rather than carry it. Unknown workspace (no
  // layout yet) reads as unlocked — the layout that answers the question also
  // re-marks the rows, so the honest "don't know" costs nothing.
  function wsLocked(id) {
    const w = layoutMsg && layoutMsg.workspaces.find((x) => x.id === id);
    return !!(w && w.locked);
  }

  // Is this workspace asleep — kept in the list with no terminal behind it
  // (workspace.sleep)? Same lookup as the lock, for the same reason: the pane
  // dropdown has to know not to list the sleeping workspace's placeholder pane.
  function wsAsleep(id) {
    const w = layoutMsg && layoutMsg.workspaces.find((x) => x.id === id);
    return !!(w && w.asleep);
  }

  // attentionRank orders marker states for aggregation (cats's
  // workspace_attention_priority): blocked > done(unseen) > working > idle.
  // Blank shares idle's tier: both are an agent at rest waiting on the user,
  // and neither is asking for anything.
  function attentionRank(st) {
    return st === "blocked" ? 4 : st === "done" ? 3 : st === "working" ? 2
      : st === "idle" || st === "blank" ? 1 : 0;
  }

  // agentStateCounts buckets the agents rollup by workspace, one pass over the
  // whole list. Split out of workspaceRollups so the hover card can ask the same
  // question for a single workspace without re-deriving it a second way — one
  // definition of "what are this workspace's agents doing", used by the row's
  // badge and by the card that spells the badge out.
  function agentStateCounts() {
    const states = new Map();
    for (const it of agentItems) {
      let c = states.get(it.workspace);
      if (!c) states.set(it.workspace, c = { blocked: 0, done: 0, working: 0, idle: 0, blank: 0 });
      const st = markerState(it);
      if (c[st] !== undefined) c[st]++;
    }
    return states;
  }

  // wsOf reads the workspace id out of a pane handle ("w1:p3" -> "w1"). A handle
  // with no colon is already a workspace id (the fallback rows wsPaneRows
  // builds before the first inventory lands).
  function wsOf(handle) {
    const i = handle.indexOf(":");
    return i < 0 ? handle : handle.slice(0, i);
  }

  // wsTodoPanes: which panes in this workspace are advertising unfinished todo
  // items, and how many each still owes — the paw print's count, itemized. Same
  // source and same exclusions as the count itself (workspaceRollups): the raw
  // pane title, with global managers left out because their backlog belongs to
  // no single workspace.
  //
  // Scanned per hover rather than bucketed with the rest of the rollups: only the
  // hovered row ever asks, and the inventory is re-fetched under a stationary
  // pointer, so a list built at render time would be the stale one.
  function wsTodoPanes(id) {
    const out = [];
    for (const pi of paneInv) {
      if (!pi.handle || isGlobalTodoTitle(pi.title)) continue;
      const n = todoOpenCount(pi.title);
      if (!n || wsOf(pi.handle) !== id) continue;
      out.push({ ref: paneRef(pi.handle, pi.pane), pane: pi.pane, n });
    }
    return out;
  }

  // gotoTodoPane is the paw print's click: reveal the workspace's first pane
  // that is advertising unfinished todos. "First" is inventory order (the order
  // pane.list walks the session — tab by tab, pane by pane), which is the order
  // the pane dropdown and the hover card's itemized list show them in, so the
  // pane a click lands on is the one listed first.
  //
  // agent.focus rather than pane.focus for the same reason the pane rows use
  // it: the manager may sit on another tab of the workspace, or the paw may be
  // on a workspace other than the one in view, and only agent.focus reveals a
  // pane across both (RevealPaneView).
  //
  // Resolved at click time rather than captured when the row was drawn: the
  // inventory is re-fetched under a stationary pointer, and a manager closed or
  // cleared since the render must not be the target. A paw whose panes all went
  // away in that window does nothing — the next render removes the paw itself.
  //
  // A locked workspace refuses the jump, as the AGENTS rows do: the reveal is a
  // workspace switch, and the row's own click already refuses that. Global
  // managers are never the target: wsTodoPanes excludes them, since their count
  // is the heading's paw, not this row's.
  function gotoTodoPane(w) {
    if (wsLocked(w.id)) {
      toast((w.name || w.id) + " is locked — unlock it to reach its todos");
      return;
    }
    const first = wsTodoPanes(w.id)[0];
    if (first) sendCmd("agent.focus", { pane: first.pane });
  }

  // gotoGlobalTodoPane is the heading paw's click: reveal a cats-todo manager
  // showing the global backlog. Unlike a workspace row's paw, which has exactly
  // one workspace's panes to pick from, the global count is the same list seen
  // from wherever a global manager happens to be open (workspaceRollups takes
  // the max, not the sum, for that reason), so any such pane is as good as any
  // other. That freedom is spent on two preferences, in order:
  //
  //   1. a manager in the workspace this window is viewing — the jump is then a
  //      focus (and at most a tab switch) rather than a workspace switch;
  //   2. otherwise the first in inventory order, as the row paws use.
  //
  // Managers in a locked workspace are passed over rather than refused
  // outright: the lock forbids switching to *that* workspace, not reaching the
  // global list, so a manager elsewhere still answers the click. Only when every
  // global manager sits behind a lock does the click toast, naming the first
  // one's workspace so the way out (unlock it) is concrete. Resolved at click
  // time from the live inventory, for the same reason gotoTodoPane is.
  function gotoGlobalTodoPane() {
    const cur = layoutMsg && layoutMsg.workspaces.find((x) => x.active);
    let pick = null, lockedWS = "";
    for (const pi of paneInv) {
      if (!pi.handle || !isGlobalTodoTitle(pi.title) || !todoOpenCount(pi.title)) continue;
      const ws = wsOf(pi.handle);
      if (wsLocked(ws)) { if (!lockedWS) lockedWS = ws; continue; }
      if (cur && ws === cur.id) { pick = pi; break; }
      if (!pick) pick = pi;
    }
    if (pick) { sendCmd("agent.focus", { pane: pick.pane }); return; }
    if (lockedWS) toast(wsName(lockedWS) + " is locked — unlock it to reach the global todos");
  }

  // wsFlaggedPanes: the flags pinned to panes *inside* this workspace. The
  // workspace row shows only its own flag, so a note left on a pane two tabs
  // away is otherwise invisible from here — which is exactly the thing a flag
  // is for. Read from the inventory, which carries every pane in the session,
  // not just the ones on screen.
  function wsFlaggedPanes(id) {
    const out = [];
    for (const pi of paneInv) {
      if (!pi.handle || wsOf(pi.handle) !== id) continue;
      const f = flagOf(pi);
      if (f) out.push({ ref: paneRef(pi.handle, pi.pane), flag: f });
    }
    return out;
  }

  // workspaceRollups buckets both of the lists a workspace row reads — the
  // agents rollup and the pane inventory — by workspace, in one pass each.
  // Asking per row instead cost O(workspaces × agents + workspaces × panes) on
  // every render, and these lists are already grouped by workspace.
  function workspaceRollups() {
    const states = agentStateCounts(), todos = new Map();
    let globalTodos = 0;
    for (const pi of paneInv) {
      if (!pi.handle) continue;
      const n = todoOpenCount(pi.title);
      if (!n) continue;
      // A manager counting the global backlog is counting the same list from
      // every workspace, so its count belongs to no workspace row. Crediting
      // it to the pane's host made the work migrate when the pane moved, and
      // two global managers in different workspaces wore the same items twice.
      // Max rather than sum for the same reason: every such pane advertises
      // one list, so two of them agreeing is not twice the work.
      if (isGlobalTodoTitle(pi.title)) {
        globalTodos = Math.max(globalTodos, n);
        continue;
      }
      const ws = wsOf(pi.handle);
      todos.set(ws, (todos.get(ws) || 0) + n);
    }
    return { states, todos, globalTodos };
  }

  // workspaceSummary compresses a workspace's detected-agent states into a
  // compact badge ("●1 ●2" colored by state), computed client-side from the
  // agents rollup — the server's per-item workspace field keys the grouping.
  function workspaceSummary(counts) {
    if (!counts) return null;
    const frag = document.createDocumentFragment();
    for (const st of ["blocked", "done", "working", "idle", "blank"]) {
      if (!counts[st]) continue;
      const s = document.createElement("span");
      s.className = stClass(st);
      s.textContent = "●" + counts[st];
      s.title = counts[st] + " " + stateCountLabel(st);
      frag.appendChild(s);
    }
    return frag.childNodes.length ? frag : null;
  }

  // todoOpenCount reads the unfinished-item count a cats-todo manager advertises
  // in its terminal title — "todo: cats (3)", "todo: global (1)", or bare "todo
  // (2)" (the plugin's model.paneTitle). A manager whose backlog is empty or all
  // done drops the suffix, so it answers 0 exactly as a pane that is not a
  // manager at all does; only the presence of work is being counted here.
  //
  // The title is the one channel every launch carries. The plugin host's
  // CATS_PLUGIN_ID reaches the process but not the pane record, a manager started
  // by hand from a shell has no plugin id to begin with, and neither would say
  // how much is left in the backlog — which is the whole question.
  function todoOpenCount(t) {
    const m = /^todo(?:: .+?)? \((\d+)\)$/.exec(t || "");
    return m ? Number(m[1]) : 0;
  }

  // isGlobalTodoTitle says whether a manager's advertised count is the global
  // backlog rather than a project's. "todo: global (N)" is a --global launch;
  // bare "todo (N)" is a launch that resolved no project, whose count falls
  // back to the global store (cats-todo's model.openCount) — the project name
  // in the title is the only thing that marks a count as project-scoped.
  function isGlobalTodoTitle(t) {
    return /^todo(?:: global)? \(/.test(t || "");
  }

  // todoMark: a cat's paw print, worn by a workspace whose cats-todo backlog
  // still has unfinished items in it — the cat has left its mark on work not
  // yet done — carrying the count of what is left as a superscript. A manager
  // sitting open on a cleared backlog earns nothing: a mark every workspace
  // wears all day is decoration.
  //
  // Counts come from the pane inventory rather than the agents rollup, which
  // never sees a todo pane (the manager is a TUI, not an agent), and from its raw
  // title rather than the pane's live one — the live title is the *effective*
  // title, so a pane.rename would otherwise blank the count.
  function todoMark(n) {
    if (!n) return null;
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "todo");
    svg.setAttribute("viewBox", "0 0 16 16");
    // Filled rather than stroked (unlike most sidebar marks): the paw's toe
    // pads are ~3px across at render size, where a stroked outline collapses
    // into a smudge — solid shapes are what keep a paw print readable.
    svg.setAttribute("fill", "currentColor");
    // Four toe pads fanned over the main pad — inner pair high, outer pair
    // low and spread — which is the whole silhouette of a paw print; claws
    // or pad lobes would dissolve at 16px.
    for (const [cx, cy, r] of [[3.0, 6.8, 1.5], [6.2, 4.6, 1.6],
                               [9.8, 4.6, 1.6], [13.0, 6.8, 1.5]]) {
      const c = document.createElementNS(SVGNS, "circle");
      c.setAttribute("cx", cx);
      c.setAttribute("cy", cy);
      c.setAttribute("r", r);
      svg.appendChild(c);
    }
    // The main pad: an oval broadened at the base, so it reads as a pad
    // rather than a fifth toe.
    const pad = document.createElementNS(SVGNS, "path");
    pad.setAttribute("d", "M8 7.8c1.4 0 2.9.9 3.6 2.2.8 1.5.3 3.2-1.2 3.8" +
      "-.8.3-1.6.5-2.4.5s-1.6-.2-2.4-.5c-1.5-.6-2-2.3-1.2-3.8C5.1 8.7 6.6 7.8 8 7.8z");
    svg.appendChild(pad);
    const wrap = document.createElement("span");
    wrap.className = "todo-mark";
    wrap.title = n === 1 ? "1 unfinished todo" : n + " unfinished todos";
    wrap.appendChild(svg);
    const sup = document.createElement("sup");
    sup.className = "todo-n";
    sup.textContent = String(n);
    wrap.appendChild(sup);
    return wrap;
  }

  // ---- User flags (workspace.flag / pane.flag) ----
  //
  // A flag is a glyph with a meaning plus an optional note, pinned by the user
  // to a workspace or a pane so it can be found again tomorrow. It shows up in
  // four places — WORKSPACES rows, the pane rows under them, AGENTS rows and the
  // pane header — all of which come through the two functions below, so the mark
  // looks and reads the same wherever it is drawn.
  //
  // FLAG_DEFS mirrors internal/flags. It is duplicated rather than fetched
  // because the browser needs the glyph and the label to *draw a menu* before
  // any flag exists, and a vocabulary round trip for six compile-time constants
  // would be a message for nothing. TestWebFlagVocabularyMatchesGo (web_test.go)
  // fails the build if the two lists ever drift.
  //
  // The kind field carries either one of these names or a literal glyph the
  // user typed, and both render through flagGlyph — a named kind resolves to
  // its glyph, and anything else already is one. That single path is the whole
  // reason the server keeps the two shapes in one string.
  const FLAG_DEFS = [
    { kind: "followup", glyph: "⚑", label: "follow-up", meaning: "come back to this" },
    { kind: "question", glyph: "?", label: "question", meaning: "waiting on an answer" },
    { kind: "star", glyph: "★", label: "important", meaning: "worth finding again" },
    { kind: "warn", glyph: "⚠", label: "problem", meaning: "something is wrong here" },
    { kind: "done", glyph: "✓", label: "done", meaning: "handled — nothing left to do" },
    { kind: "note", glyph: "▤", label: "note", meaning: "just a note" },
  ];
  const FLAG_BY_KIND = new Map(FLAG_DEFS.map((d) => [d.kind, d]));

  // flagOf normalizes the three flat wire fields into one object, from whichever
  // row carries them — a layout workspace, a layout pane, an agents rollup item
  // or a pane.list row all spell them the same way. null = unflagged.
  function flagOf(o) {
    if (!o || !o.flag) return null;
    return { kind: o.flag, note: o.flag_note || "", at: o.flag_at_ms || 0 };
  }
  function flagDef(f) { return f ? FLAG_BY_KIND.get(f.kind) || null : null; }
  function flagGlyph(f) { const d = flagDef(f); return d ? d.glyph : f.kind; }
  function flagLabel(f) { const d = flagDef(f); return d ? d.label : f.kind; }

  // flagTitle is the tooltip: what the mark means, then the note, then when it
  // was set. The note leads over the age because the note is the half the glyph
  // could not carry — the age is context for "is this still true?".
  function flagTitle(f) {
    let s = flagGlyph(f);
    const lbl = flagLabel(f);
    if (lbl !== s) s += " " + lbl;
    if (f.note) s += " — " + f.note;
    if (f.at) s += " · flagged " + fmtAge(Date.now() - f.at);
    return s;
  }

  // drawIcon builds one icon from a list of [d, attrs] paths. Every icon below
  // is a handful of filled shapes over a 16-unit grid and nothing else, so the
  // builder is a table and the entries stay readable as drawings rather than as
  // thirty lines of setAttribute each.
  function drawIcon(paths) {
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "ficon");
    svg.setAttribute("viewBox", "0 0 16 16");
    for (const [d, attrs] of paths) {
      const el = document.createElementNS(SVGNS, "path");
      el.setAttribute("d", d);
      for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
      svg.appendChild(el);
    }
    return svg;
  }

  // FLAG_ICONS: real icons for named kinds, drawn where a row has the room for
  // them. The vocabulary's glyph is documented as the *fallback* rendering (see
  // internal/flags: "a client with a real icon for the kind may use it instead"),
  // and this is the client that has one — the sidebar already draws the lock, the
  // moon and the paw print as SVGs beside the mark, so a kind whose meaning is a
  // *thing* can be that thing instead of a character approximating it.
  //
  // Every named kind has an entry, so the six read as one drawn set in the
  // sidebar. What still falls through to the text path below is every custom
  // glyph the user invents — there is no icon to look up for a character — and
  // that is the reason this is a lookup and not a branch: the two halves of the
  // vocabulary still share one code path, and a missing icon is a miss, not a
  // special case. A kind added to FLAG_DEFS without a drawing here is not
  // broken, only undrawn; it renders as its glyph until it gets one.
  //
  // Three rules every entry follows, the first two learned the expensive way on
  // the note:
  //
  //   - FILLED, not stroked. A stroked drawing at 13px turns every one of its
  //     lines into the same 1px grey, and the icon averages out to a smudge the
  //     size of a character. Solid fields are what survive being small — the
  //     same lesson the paw print's toe pads record a hundred lines up. A stroke
  //     only appears as detail drawn ON a field (the note's rules, the ? and !
  //     and ✓ marks), where it contrasts with the field rather than with the
  //     row; the one stroke drawn against the row itself is the flag's staff.
  //   - OWN COLOURS, not currentColor. Unlike the lock, the moon and the paw,
  //     these do not follow their --flag-* token or a theme that retunes it.
  //     That is the cost of a mark being a picture of a thing rather than a
  //     tinted silhouette, and every entry pays it on purpose. Each field takes
  //     the hex its kind's token resolves to in the default theme, so a kind's
  //     icon and its tinted glyph in a menu (buildCtx's icon, the pane header's
  //     chip) are still recognisably the same colour.
  //   - DETAIL IN THE FIELD'S OWN DARK SHADE, never in white or the row's ink.
  //     A light mark on a light field vanishes on a light theme's row and a
  //     dark one survives both, and a shade of the field's own hue keeps each
  //     icon one colour at a glance instead of a two-colour badge.
  //
  // Shapes are what separate the kinds, not hue: question, star and note are
  // three neighbouring yellows (#e0b64e, #f2c14e, #f2d45f), and a bubble, a
  // star and a sheet of paper are what keep them apart at 14px.
  const FLAG_ICONS = {
    // A flag on a staff, which is what the ⚑ glyph was always trying to be and
    // could not be at 12px of text weight.
    //
    // The field waves: its top and bottom edges are mirrored cubics, so the
    // cloth reads as hanging from the staff rather than as a red rectangle
    // parked beside a line. That wave is the whole reason this shape is legible
    // as a flag at 14px, where a straight-edged field is just a block.
    //
    // The staff is the one stroke in the set drawn against the row rather than
    // on top of a field. It is the thinnest element
    // here — 1.5 units, about 1.3px at render size — and it is kept because
    // without it the field alone reads as a ribbon or a banner, and because the
    // ⚑ that catctl and every menu still print has one.
    //
    //     ┃▅▅▅▅▅▀▀▀
    //     ┃████████   field, hanging from the staff
    //     ┃▀▀▅▅▅▅▅
    //     ┃
    //     ┃           staff runs the full height, so the mark has the same
    //     ┃           optical centre as the glyphs in the rows above it
    followup: () => drawIcon([
      ["M4.3 2.1v12.1", { fill: "none", stroke: "#b9c2ba", "stroke-width": "1.5",
        "stroke-linecap": "round" }],
      ["M5.3 3c2.3-1.2 4.1.9 6.4-.3v6.1c-2.3 1.2-4.1-.9-6.4.3z", { fill: "#e05c5c" }],
    ]),

    // A speech bubble with a question mark in it: "waiting on an answer" is a
    // conversation somebody has not replied to yet, and the bubble is what
    // makes the ? read as asked-of-someone rather than as an unknown.
    //
    // The bubble is the field, in --warn's amber (#e0b64e) that --flag-question
    // resolves to. It is taller than a bubble strictly needs to be, and the
    // tail drops below it rather than eating into it, because the ? inside
    // needs every unit of height: a hook, a stem and a separate dot are three
    // parts in about 8px, and the gap between stem and dot is the first thing
    // to close up if the bubble is squat.
    //
    //     ╭──────────╮
    //     │   ╭─╮    │   hook: an arc over the top, curling back to centre
    //     │     ╯    │   stem: a short tail down, stopping well above the dot
    //     │     •    │   dot:  a filled disc, not a stroke, so it stays round
    //     ╰─╮────────╯
    //       ╰          tail, bottom-left, below the body
    question: () => drawIcon([
      // Body and tail in one outline: a rounded rectangle whose bottom edge
      // detours down to a point, so there is no seam between them to alias.
      ["M4.2 1.6h7.6a2.4 2.4 0 0 1 2.4 2.4v5a2.4 2.4 0 0 1-2.4 2.4H7.8" +
        "L4.6 14.3v-2.9h-.4a2.4 2.4 0 0 1-2.4-2.4V4a2.4 2.4 0 0 1 2.4-2.4z",
        { fill: "#e0b64e" }],
      // The hook and stem, one stroke drawn on the field. Arc centre (8,5.1),
      // radius 1.6; the stem ends at y≈7.8 so its round cap clears the dot.
      ["M6.4 5.1a1.6 1.6 0 1 1 2.4 1.39c-.5.3-.8.62-.8 1.2v.1",
        { fill: "none", stroke: "#5a3f0c", "stroke-width": "1.4",
          "stroke-linecap": "round", "stroke-linejoin": "round" }],
      // The dot, as a filled disc (two half-arcs) at (8,9.85).
      ["M8 9.05a.8.8 0 1 1 0 1.6a.8.8 0 1 1 0-1.6z", { fill: "#5a3f0c" }],
    ]),

    // A five-pointed star, which is what ★ already is — the one kind whose
    // glyph was never approximating its meaning. What drawing it buys is size
    // and weight: the text ★ at 12px is a thin, font-dependent thing that sits
    // low on the baseline, and this one fills the same 14px box as its
    // neighbours and keeps its proportions in every font.
    //
    // Arms are a touch fatter than a geometric star (inner radius 0.42 of the
    // outer, not 0.38), because a thin arm at 14px antialiases to a pale spike.
    //
    // The darker half-facets bevel it: every arm is split down its axis and the
    // clockwise half takes the shade, which is the "lit from the top-left" look
    // of a medal or a rating star. Unlike the two-tone pennant that was
    // rejected for the follow-up, a merge costs nothing here — if the facets
    // blend at small size the star is simply a slightly deeper gold, and it is
    // still a star.
    //
    //          ▲
    //     ◢████▓▓◣     each arm: left half #f2c14e, right half #d49a2a,
    //      ◥██▓▓◤      meeting at the centre (8, 8.4)
    //      ◢█▓ ▓▓◣
    star: () => drawIcon([
      // The star: outer radius 6.9, inner 2.9, centred at (8, 8.4) so its
      // optical mass sits where the other icons' does — a star's arms put its
      // weight below its geometric middle.
      ["M8 1.5L9.7 6.05 14.56 6.27 10.76 9.3 12.06 13.98 8 11.3 3.94 13.98" +
        " 5.24 9.3 1.44 6.27 6.3 6.05z", { fill: "#f2c14e" }],
      // The shaded half of each arm: tip, the inner vertex clockwise of it, and
      // the centre.
      ["M8 1.5L9.7 6.05 8 8.4z M14.56 6.27L10.76 9.3 8 8.4z" +
        " M12.06 13.98L8 11.3 8 8.4z M3.94 13.98L5.24 9.3 8 8.4z" +
        " M1.44 6.27L6.3 6.05 8 8.4z", { fill: "#d49a2a" }],
    ]),

    // A warning triangle with an exclamation mark: the road sign, which is the
    // one picture of "something is wrong here" nobody has to learn.
    //
    // The field is --flag-warn's orange (#e0955e). Its corners are rounded
    // with a quadratic at each vertex rather than left sharp: a sharp apex at
    // 14px antialiases to a faint point and the triangle reads as a trapezoid.
    //
    // The ! is a bar and a disc, spaced so the gap between them survives at
    // render size — a ! whose dot touches its bar is an i or a line.
    //
    //         ╱╲
    //        ╱┃ ╲      bar:  y 5.4–9.3, round-capped
    //       ╱ ┃  ╲
    //      ╱  •   ╲    dot:  a disc at (8, 11.75)
    //     ╰────────╯
    warn: () => drawIcon([
      // Vertices (8,1.6), (14.6,13.6), (1.4,13.6); each curve starts and ends
      // 1.3 units along the two edges that meet there, with the true vertex as
      // its control point.
      ["M7.37 2.74Q8 1.6 8.63 2.74L13.97 12.46Q14.6 13.6 13.3 13.6H2.7" +
        "Q1.4 13.6 2.03 12.46z", { fill: "#e0955e" }],
      ["M8 5.4v3.9", { fill: "none", stroke: "#4a2410", "stroke-width": "1.7",
        "stroke-linecap": "round" }],
      ["M8 10.85a.9.9 0 1 1 0 1.8a.9.9 0 1 1 0-1.8z", { fill: "#4a2410" }],
    ]),

    // A tick in a disc: the "settled" badge, in --ok's green (#6ac47a) that
    // --flag-done resolves to.
    //
    // The disc is what makes it a mark rather than a glyph: a bare ✓ drawn at
    // this size is two strokes against the row, exactly the kind of drawing
    // the FILLED rule exists to avoid. It is also what separates it from the
    // follow-up, the only other kind whose outline has no corners — a disc
    // against a waving flag.
    //
    //       ╭────╮
    //     ╭╯      ╰╮
    //     │     ╱  │     short arm down-right, long arm up-right,
    //     │ ╲ ╱    │     both round-capped and round-joined
    //     ╰╮  ▾   ╭╯
    //       ╰────╯
    done: () => drawIcon([
      // The disc, as two half-arcs: centre (8,8), radius 6.4.
      ["M8 1.6a6.4 6.4 0 1 1 0 12.8a6.4 6.4 0 1 1 0-12.8z", { fill: "#6ac47a" }],
      // The tick, 1.7 units thick so it holds as a shape rather than a hairline.
      // Its elbow sits a little left of and below centre, the way a written
      // tick's does, so the long arm has the room to rise.
      ["M4.9 8.3l2.1 2.1 4.1-4.4", { fill: "none", stroke: "#1b4a26",
        "stroke-width": "1.7", "stroke-linecap": "round", "stroke-linejoin": "round" }],
    ]),

    // A sticky note: one solid field with a turned-up corner and three rules.
    //
    // The yellow sits a step warmer and deeper than the ★ important flag
    // (#f2c14e) and the todo paw (--todo #f0dfa0), which are the two things
    // nearest it in both hue and row position. Hue alone would not separate
    // them; shape does — a filled rectangle against a star and a paw print.
    //
    // It being the quiet kind is not a reason to draw it faintly. A note has no
    // urgency, so it loses every contest for attention that colour alone
    // decides; being *drawn* is how it gets noticed without claiming to outrank
    // a follow-up, which is a claim colour would have made for it.
    //
    //     ┌────────┐
    //     │ ▬▬▬▬▬▬ │   three rules, the last short, so the field
    //     │ ▬▬▬▬▬▬ │   reads as written-on rather than as a swatch
    //     │ ▬▬▬  ╱▓│
    //     └─────┘▓▓┘   corner turned up, in the shade the fold casts
    note: () => drawIcon([
      // The note itself, with the bottom-right corner cut away for the fold.
      ["M2.8 3.3a1.1 1.1 0 0 1 1.1-1.1h8.2a1.1 1.1 0 0 1 1.1 1.1v6.5" +
        "L9.1 13.9H3.9a1.1 1.1 0 0 1-1.1-1.1z", { fill: "#f2d45f" }],
      // The turned-up corner: the triangle the cut leaves, in a darker tone so
      // it reads as the back of the sheet catching shade rather than as a bite
      // taken out of the mark.
      ["M13.2 9.8H10.2a1.1 1.1 0 0 0-1.1 1.1v3z", { fill: "#cfa92f" }],
      // The writing. Dark enough to hold against the field at 14px — a lighter
      // rule would vanish into the yellow — and the last one short, which is
      // what reads as writing that stopped rather than as a hatch pattern.
      ...["M5 5.5h6", "M5 7.7h6", "M5 9.9h3.2"].map((d) =>
        [d, { fill: "none", stroke: "#9c7f22", "stroke-width": "1", "stroke-linecap": "round" }]),
    ]),
  };

  // flagMark is the mark itself: the kind's icon where there is one, its glyph
  // otherwise, in the kind's colour and carrying the note in its tooltip. The
  // text path is the one both halves of the vocabulary share — a custom glyph is
  // a character the user typed, and there is no icon to look up for it — so an
  // icon is an upgrade over the fallback, never a replacement for it. Every
  // *string* context (menus, toasts, the pane header chip, tooltips) keeps using
  // flagGlyph, which is why the glyph has to stay legible on its own.
  //
  // The class carries the kind so the CSS can colour it; an unknown kind gets
  // fk-custom, which takes the default ink rather than borrowing some named
  // kind's meaning-by-colour. An icon may ignore that colour — every one in
  // FLAG_ICONS does, being drawn artwork rather than silhouettes — but the
  // class goes on regardless, so a kind that later swaps a tinted icon in gets
  // its colour without touching this function.
  function flagMark(f) {
    if (!f) return null;
    const s = document.createElement("span");
    const named = FLAG_BY_KIND.has(f.kind);
    s.className = "flag-mark " + (named ? "fk-" + f.kind : "fk-custom");
    const icon = named && FLAG_ICONS[f.kind];
    if (icon) {
      s.classList.add("flag-icon");
      s.appendChild(icon());
    } else {
      s.textContent = flagGlyph(f);
    }
    s.title = flagTitle(f);
    return s;
  }

  // lockMark: the padlock a workspace wears while it is closed to plugins and
  // agents (workspace.lock). Two strokes — the shackle above, the body below —
  // which is all a padlock is at 12px; the body is filled so the mark still
  // reads as *shut* in a row that is otherwise dimmed out.
  function lockMark() {
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "lock");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "1.6");
    svg.setAttribute("stroke-linecap", "round");
    svg.setAttribute("stroke-linejoin", "round");
    const shackle = document.createElementNS(SVGNS, "path");
    shackle.setAttribute("d", "M5 7V4.8a3 3 0 0 1 6 0V7");
    svg.appendChild(shackle);
    const body = document.createElementNS(SVGNS, "rect");
    body.setAttribute("x", "3.2"); body.setAttribute("y", "7");
    body.setAttribute("width", "9.6"); body.setAttribute("height", "6.4");
    body.setAttribute("rx", "1.4");
    body.setAttribute("fill", "currentColor");
    svg.appendChild(body);
    const wrap = document.createElement("span");
    wrap.className = "lock-mark";
    wrap.title = "locked — no plugins or agents here, and clicking will not switch to it";
    wrap.appendChild(svg);
    return wrap;
  }

  // sleepMark: the crescent a workspace row wears while it is asleep
  // (workspace.sleep) — nothing is running in it, and it is one click from
  // running again. With agents parked on it the count rides beside the moon,
  // the way the todo mark carries its number: those are the conversations a
  // wake brings back, and the reason the workspace was slept rather than closed.
  function sleepMark(w) {
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "sleep");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("fill", "currentColor");
    const moon = document.createElementNS(SVGNS, "path");
    // A crescent: the outer arc of one circle less the inner arc of another,
    // offset up and to the right so the bite is where a moon's is.
    moon.setAttribute("d", "M9.5 2.2a6 6 0 1 0 4.3 9.6 5 5 0 0 1-4.3-9.6z");
    svg.appendChild(moon);
    const wrap = document.createElement("span");
    wrap.className = "sleep-mark";
    const n = (w.parked || []).length;
    wrap.title = "asleep — no terminal is running here; click to wake it"
      + (n ? " and resume " + nOf(n, "parked agent") : "");
    wrap.appendChild(svg);
    if (n) {
      const cnt = document.createElement("span"); cnt.className = "sleep-n"; cnt.textContent = String(n);
      wrap.appendChild(cnt);
    }
    return wrap;
  }

  // applyWorkspaceGit takes the ws_git rollup (see the Go WorkspaceGit message)
  // and repaints the sidebar. The rollup is sent whole and only when something
  // moved, so replacing the map outright is both correct and the cheapest thing
  // to do — there is nothing to merge, and a workspace that has dropped out of
  // it (its remote went away, or it was closed) must lose its colour, which a
  // merge would quietly keep.
  function applyWorkspaceGit(items) {
    wsGit = new Map(items.map((it) => [it.ws, it]));
    renderWorkspacesSoon();
  }

  // gitDot builds the circle in front of a workspace name.
  //
  // It is the row's focus marker and its git-sync indicator in one glyph, which
  // works because the two use different channels of it: the SHAPE says whether
  // the keyboard is here (● / ○, as it always has), and the COLOUR says whether
  // this checkout is level with its remote's main or master. See the CSS for
  // why the colours are the ones they are.
  //
  // The dot is nested inside the name span rather than being a sibling of it,
  // and the space between them is an ordinary text space. Both details are
  // deliberate: the row is a flex box with a 6px gap, so a sibling dot would
  // suddenly sit a gap away from the name it belongs to, and the name span
  // stays the row's first child — which is what every other reader of these
  // rows (the drag reorder, the rename, the hover card) already assumes.
  //
  // A workspace with no entry in the rollup gets no colour class and so
  // inherits the row's own colour. That is the majority state, not an error
  // case: a workspace that is not a git checkout, one whose repository has no
  // remote, one living on another host, and one the first sweep has not reached
  // yet all land here, and none of them is a fact worth a colour.
  function gitDot(w) {
    const dot = document.createElement("span");
    const g = wsGit.get(w.id);
    dot.className = "ws-dot" + (g && g.sync ? " git-" + g.sync : "");
    dot.textContent = w.active ? "●" : "○";
    const sync = gitSyncText(g);
    // Two sentences, because the dot means two things and a user who has just
    // noticed it has no way to know which one changed. The focus half is said
    // first since it is the older meaning and the one the shape carries.
    //
    // The checked-out branch follows when there is one apart from the trunk. It
    // has a mark of its own, but only while it needs pushing or pulling, so this
    // is where a plain row says that the branch was looked at and is in sync.
    const head = gitHeadText(g);
    dot.title = (w.active ? "current workspace" : "not the current workspace")
      + (sync ? " · " + sync : "") + (head ? " · " + head : "");
    return dot;
  }

  // branchMark draws the checked-out branch's own sync state after the name, or
  // nothing (null) when there is nothing to do about it.
  //
  //   ● api                    on main, or on a branch that is in sync
  //   ● api ⑂local             the branch is not on the remote at all
  //   ● api ⑂↑2                two commits the remote's copy does not have
  //   ● api ⑂↓                 the remote's copy has commits this one does not
  //   ● api ⑂↑2↓               both, as after a rebase
  //
  // It is a second mark rather than a second meaning for the dot. The dot is
  // about the shared mainline, main being level says nothing about a branch cut
  // from it, and both can be news at once. The fork glyph is what tells the two
  // apart, and it is an SVG for lockMark's reason: it has to sit in the row's
  // own ink at the row's own size.
  //
  // "local" is a word where the others are arrows because it is the state most
  // worth reading without a hover (this work is on no other machine), and no
  // arrow says it: "↑" alone would read as commits waiting to join a branch that
  // is already there.
  function branchMark(g) {
    const h = g && g.head;
    const tag = h ? gitHeadTag(h) : "";
    if (!tag) return null;
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "fork");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "1.6");
    svg.setAttribute("stroke-linecap", "round");
    // A trunk with a commit at each end, and a branch leaving it for a third.
    const d = "M5 5.5v5M5 9.5c0-2.4 6-1.2 6-4"
      + "M6.7 3.8a1.7 1.7 0 1 1-3.4 0 1.7 1.7 0 0 1 3.4 0z"
      + "M6.7 12.2a1.7 1.7 0 1 1-3.4 0 1.7 1.7 0 0 1 3.4 0z"
      + "M12.7 3.8a1.7 1.7 0 1 1-3.4 0 1.7 1.7 0 0 1 3.4 0z";
    const path = document.createElementNS(SVGNS, "path");
    path.setAttribute("d", d);
    svg.appendChild(path);
    const wrap = document.createElement("span");
    // The dot's two colours, for the dot's two meanings: something here to push,
    // something there to pull. Diverged takes the second, being the one of its
    // two halves that a plain push will not settle.
    wrap.className = "branch-mark "
      + (h.sync === "behind" || h.sync === "diverged" ? "git-behind" : "git-ahead");
    wrap.title = gitHeadText(g);
    wrap.appendChild(svg);
    const t = document.createElement("span"); t.className = "branch-n"; t.textContent = tag;
    wrap.appendChild(t);
    return wrap;
  }

  // gitHeadTag is the short form the mark wears: "" for a branch in sync, and for
  // a state this page does not know, which a newer server may send.
  function gitHeadTag(h) {
    const up = "↑" + (h.ahead || "");
    switch (h.sync) {
      case "unpublished": return "local";
      case "ahead": return up;
      case "behind": return "↓";
      case "diverged": return up + "↓";
    }
    return "";
  }

  // gitHeadText is the same state in words, for the mark's tooltip, the dot's,
  // and the hover card's Branch row. "" when there is no checked-out branch to
  // speak of apart from the trunk.
  function gitHeadText(g) {
    const h = g && g.head;
    if (!h || !h.sync || !h.branch) return "";
    const remote = h.remote || "origin", n = h.ahead || 0;
    const commits = n ? nOf(n, "commit") : "commits";
    switch (h.sync) {
      case "unpublished":
        return h.branch + " is not on " + remote
          + (n ? " — " + commits + " only here" : " — no commits of its own yet");
      case "ahead": return h.branch + " vs " + remote + ": " + commits + " to push";
      case "behind": return h.branch + " vs " + remote + ": the remote has commits you do not — pull";
      // Which of the two it wants, a merge or a force push, depends on how it
      // came about, and that is not visible from here.
      case "diverged":
        return h.branch + " vs " + remote + ": diverged — " + commits
          + " to push, and the remote has commits you do not (a rebase or an amend looks like this)";
      case "synced": return h.branch + " vs " + remote + ": in sync";
    }
    return "";
  }

  // gitSyncText spells out one rollup entry, for the dot's tooltip and for the
  // hover card's Git row — one wording, so the card cannot drift from the
  // tooltip it replaces while it is up (see muteTitles).
  function gitSyncText(g) {
    if (!g || !g.sync) return "";
    const where = (g.branch || "main") + " vs " + (g.remote || "origin");
    if (g.sync === "behind") return where + ": the remote has commits you do not — pull";
    if (g.sync === "ahead") {
      const n = g.ahead || 0;
      return where + ": " + (n ? (n === 1 ? "1 commit" : n + " commits") : "commits")
        + " to push";
    }
    return where + ": in sync";
  }

  // tabMarker: the highest-attention agent state among a tab's panes, as a
  // colored dot on the tab (cats's bell/activity markers; the rollup's tab
  // field keys the grouping — tab bar rows are the active workspace's tabs).
  //
  // tabAttention does the grouping once for the whole bar, for the same reason
  // workspaceRollups exists: per-tab scanning is O(tabs × agents) per render.
  function tabAttention() {
    const best = new Map();
    const aw = activeWorkspace();
    if (!aw) return best;
    for (const it of agentItems) {
      if (it.workspace !== aw.id) continue;
      const st = markerState(it);
      const cur = best.get(it.tab);
      if (cur === undefined || attentionRank(st) > attentionRank(cur)) best.set(it.tab, st);
    }
    return best;
  }
  // stateCountLabel spells a marker state for a count ("2 done (unseen)").
  function stateCountLabel(st) {
    return st === "done" ? "done (unseen)" : st === "blank" ? "blank (new or cleared)" : st;
  }

  // pinMark draws a pushpin for a pinned tab (tab.pin) — an SVG rather than the
  // 📌 emoji for lockMark's reason: an emoji renders in its own colours and
  // size, and this has to sit in the tab bar's muted ink beside a 12px label.
  // The head and collar are filled, the needle stroked, so it still reads as a
  // pin at the ✕'s size.
  function pinMark(title) {
    const svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("class", "pin");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "1.6");
    svg.setAttribute("stroke-linecap", "round");
    svg.setAttribute("stroke-linejoin", "round");
    const head = document.createElementNS(SVGNS, "path");
    head.setAttribute("d", "M5.5 2h5l-.8 4.2 2.3 2.6H4l2.3-2.6z");
    head.setAttribute("fill", "currentColor");
    svg.appendChild(head);
    const needle = document.createElementNS(SVGNS, "path");
    needle.setAttribute("d", "M8 9v5");
    svg.appendChild(needle);
    const wrap = document.createElement("span");
    wrap.className = "pin-mark";
    wrap.title = title;
    wrap.appendChild(svg);
    return wrap;
  }

  function tabMarker(best) {
    // Resting states earn no tab mark: blank, like idle, is an agent waiting
    // with nothing to report.
    if (!best || best === "idle" || best === "blank" || best === "unknown") return null;
    const s = document.createElement("span");
    s.className = "tmark " + stClass(best);
    s.textContent = "●";
    s.title = best === "done" ? "agent done (unseen)" : "agent " + best;
    return s;
  }

  function renderWorkspaces(msg) {
    wsListEl.innerHTML = "";
    const { states, todos, globalTodos } = workspaceRollups();
    // Every workspace's pane rows, ready for its dropdown (08-panelist.js). Built
    // once up here rather than per row, since one pass over the inventory buckets
    // the lot, and pruned against the same list so a remembered open/shut
    // choice cannot outlive its workspace.
    const paneRows = wsPaneRows();
    prunePanesOpen(msg.workspaces);
    // The global backlog's mark sits on the section heading — the one element
    // scoped to everything, which is what the global list is. Same mark as the
    // rows below so it reads as the same kind of reminder; only the tooltip
    // says whose.
    wsGlobalTodoEl.innerHTML = "";
    const gmark = todoMark(globalTodos);
    if (gmark) {
      gmark.title = (globalTodos === 1 ? "1 unfinished global todo" : globalTodos + " unfinished global todos") +
        " — click to open the todo pane";
      // Clickable like the row paws (gotoGlobalTodoPane). No propagation to
      // stop here: the heading has no press gesture of its own, and the fold
      // pair in .hctl is a sibling, not an ancestor.
      gmark.classList.add("jump");
      pressActivate(gmark, () => gotoGlobalTodoPane());
      wsGlobalTodoEl.appendChild(gmark);
    }
    // Two shelves, in the order attention runs: the workspaces still in play,
    // then the ones set aside. "Locked" is already the strongest statement a
    // workspace row makes — nothing may be launched into it, and a click won't
    // even switch to it — so it is the one split worth spending a group header
    // on, and the one set of rows worth being able to fold out of the way once a
    // session has collected a few. The active workspace keeps its accent inside
    // the open shelf rather than being lifted into a shelf of its own: it is
    // always exactly one row, and a header over a single row is noise.
    //
    // Each row remembers its index in the session's order, because grouping
    // reorders the list on screen while workspace.move still speaks in gaps in
    // the session's order — see wsDropIndex for the translation back.
    //
    // A third shelf holds the workspaces put to sleep (workspace.sleep): kept in
    // the list, nothing running. It sits below "locked" because it is the
    // quieter state — a locked workspace is still doing something, a sleeping
    // one is only a name with a place to come back to. A workspace that is both
    // is shelved as asleep: that is the fact that decides what a click does.
    const groups = [
      { id: WS_OPEN, label: "open", rows: [] },
      { id: WS_LOCKED, label: "locked", rows: [] },
      { id: WS_ASLEEP, label: "asleep", rows: [] },
    ];
    msg.workspaces.forEach((w, i) => groups[w.asleep ? 2 : w.locked ? 1 : 0].rows.push({ w, idx: i }));
    // Headers are drawn only when the split is real. With nothing locked (the
    // common case) one shelf holds everything, and a header reading "open" over
    // the whole list is a row that says nothing — the section stays the flat list
    // it has always been.
    //
    // That used to leave the heading's ⊞/⊟ with nothing to act on, so ⊟ was a
    // no-op exactly when the list was most likely to be long. A fold does not
    // actually need a header to fold *into*; it needs somewhere to put the one
    // thing the fold still has to say. So when the split is absent the pair acts
    // on WS_ALL — the whole list at once — and the count that a shelf header
    // would have carried rides the section heading instead:
    //
    //   split          WORKSPACES        ⊞ ⊟      ⊟ folds each shelf behind its
    //                    open   2 workspaces      own header, which is on screen
    //                    locked 5 workspaces      to unfold it again
    //
    //   flat, folded   WORKSPACES            7 ⊞ ⊟    the heading IS the header
    //
    // The count only appears while it is standing in for hidden rows: expanded,
    // the rows are right there to be counted, and a permanent tally on a heading
    // that already carries the global todo mark and the fold pair is clutter.
    const drawn = groups.filter((g) => g.rows.length);
    const split = drawn.length > 1;
    wsGroupIDs = split ? drawn.map((g) => g.id) : [WS_ALL];
    const flatFolded = !split && wsCollapsed.has(WS_ALL);
    // The number alone, where a shelf header spells out "3 workspaces": the noun
    // is already the heading this rides, and the sidebar goes down to 150px wide,
    // where the spelled-out form wraps the heading onto two lines. The tooltip
    // carries the words for anyone the bare digit doesn't reach.
    const n = msg.workspaces.length;
    wsCountEl.textContent = flatFolded ? String(n) : "";
    wsCountEl.title = flatFolded ? n + (n === 1 ? " workspace" : " workspaces") + " — click to show them" : "";

    wsRenderOrder = [];
    wsRenderTotal = msg.workspaces.length;
    drawn.forEach((g, gi) => {
      if (split) wsListEl.appendChild(wsGroupEl(g, gi > 0));
      if (split ? wsCollapsed.has(g.id) : flatFolded) return;
      for (const ent of g.rows) {
        const w = ent.w;
        wsRenderOrder.push(ent.idx);
        const li = document.createElement("li");
        li.className = "ws" + (w.active ? " active" : "") + (w.locked ? " locked" : "") + (w.asleep ? " asleep" : "");
        const name = document.createElement("span");
        name.appendChild(gitDot(w));
        name.appendChild(document.createTextNode(" " + w.name));
        li.appendChild(name);
        // The flag rides closest of all, ahead even of the lock: it is the one
        // mark in the row the user put there by hand, and its whole job is to
        // catch their own eye first.
        const wf = flagMark(flagOf(w));
        if (wf) li.appendChild(wf);
        // The lock rides next to it, ahead of the todo mark: it qualifies
        // the workspace itself — what may be started in it — where the todo mark
        // reports on the project inside.
        if (w.locked) li.appendChild(lockMark());
        // The moon rides where the lock does, being the same kind of statement
        // about the workspace itself; the parked-agent count rides on it, since
        // "asleep with two agents waiting" is the thing worth noticing.
        if (w.asleep) li.appendChild(sleepMark(w));
        // A workspace's host is where its NEW panes land — a property of the
        // workspace itself, like the lock, so it rides beside the name rather
        // than out at the right edge with the agent rollup. Multi-host only, for
        // the same reason the pane headers' badge is.
        if (multiHost() && w.host) {
          const hb = document.createElement("span"); hb.className = "wshost";
          hb.textContent = "@" + hostLabel(w.host);
          hb.title = "new panes in this workspace run on " + hostLabel(w.host);
          li.appendChild(hb);
        }
        // "Also open in another window" rides here for the same reason the host
        // badge does: it is a fact about the workspace, not about a pane.
        const win = otherWindowMark(windowsOnWorkspace(w.id));
        if (win) li.appendChild(win);
        // Whether the checked-out branch has been pushed: a fact about the project,
        // like the todo mark it sits beside.
        const bm = branchMark(wsGit.get(w.id));
        if (bm) li.appendChild(bm);
        // The todo mark sits with the name — it says something about the project,
        // not about a pane — while the agent counts stay pinned to the right edge.
        //
        // The paw is also a shortcut to the backlog: a click on it opens the
        // workspace's todo manager (gotoTodoPane). The press is kept from
        // reaching the row, whose own mousedown would otherwise arm the
        // switch-or-reorder gesture and send a workspace.focus alongside the
        // reveal — two commands racing for one viewport. Stopping it also
        // skips the row's hideTip, so that is called here instead. The cost is
        // that a drag starting on the paw does not reorder; the rest of the row
        // still does.
        const todo = todoMark(todos.get(w.id) || 0);
        if (todo) {
          todo.classList.add("jump");
          todo.title += " — click to open the todo pane";
          todo.addEventListener("mousedown", (e) => {
            if (e.button !== 0) return; // right-click still reaches the row's menu
            e.stopPropagation();
            hideTip();
          });
          pressActivate(todo, () => gotoTodoPane(w));
          li.appendChild(todo);
        }
        const sum = workspaceSummary(states.get(w.id));
        if (sum) {
          const s = document.createElement("span"); s.className = "sum"; s.appendChild(sum);
          li.appendChild(s);
        }
        // The pane dropdown's caret, outboard of everything: the far right edge
        // is where every fold control in this sidebar sits (the shelf headers'
        // carets, each heading's ⊞ ⊟ ▼), so the arrow is found where the eye
        // already looks for one. Drawn only when there is something to drop
        // down — a sleeping workspace has no panes worth listing (wsPaneRows),
        // and in the instant before the first inventory lands an off-screen
        // workspace has none known yet; that caret appears with the snapshot.
        const rows = paneRows.get(w.id) || [];
        const panesOpen = rows.length > 0 && wsPanesAreOpen(w);
        if (rows.length) li.appendChild(paneCaretEl(w, rows, panesOpen));
        // A locked workspace does not take a click-to-switch: the lock says "leave
        // this one alone", and the sidebar is the one place a switch happens by
        // accident (a click meant for the row's name or its lock). The toast is not
        // optional — a click that silently does nothing reads as a broken row — and
        // it names the way out, since the row's own context menu holds the unlock.
        // Deliberate ways in are left alone: the context menu, the palette and the
        // keyboard still switch, so this narrows the accident, not the workspace.
        li.addEventListener("dblclick", () => renameWorkspace(w));
        li.addEventListener("contextmenu", (e) => { e.preventDefault(); openCtx(e.clientX, e.clientY, wsMenuItems(w)); });
        // Hover card, same as the pane rows: the row's marks (flag, paw print)
        // are 12px glyphs, and the note and the itemized todos only fit here.
        // showWorkspaceTip is a no-op for a row with neither, so passing over a
        // plain list pops nothing up. Hidden on mousedown as well as mouseleave:
        // the press either switches workspace or begins a reorder drag, and a
        // card trailing the pointer through a drag hides the drop bar it is
        // being dragged against.
        //
        // While the card is up it also owns the row's tooltips: showWorkspaceTip
        // strips the title attributes off the row's marks (muteTitles) and
        // hideTip puts them back, so the flag note and the todo counts are never
        // said twice — once in the card and again in a native tooltip that opens
        // over it a second later. A row that opens no card keeps its titles.
        // Both events go through armTip, which holds the card back until the
        // pointer has actually settled on the row (see TIP_DELAY_MS): mouseenter
        // starts the wait, and mousemove is what keeps it running for a row that
        // was swapped in under a pointer already sitting on it.
        const tip = (e) => armTip(e, (ev) => showWorkspaceTip(ev, w));
        li.addEventListener("mouseenter", tip);
        li.addEventListener("mousemove", tip);
        li.addEventListener("mouseleave", hideTip);
        li.addEventListener("mousedown", hideTip);
        // The switch rides the drag helper's own mouseup rather than a "click"
        // listener on the row: this list is rebuilt on every agents rollup, and a
        // row replaced between press and release never sees its click (see
        // beginReorderDrag). Press-and-release on a row is a switch; DRAG_SLOP of
        // travel makes it a reorder instead.
        //
        // itemSel picks li.ws, so the group headers between the shelves are not
        // counted as drop positions — the gap the helper reports is an index into
        // the drawn workspace rows alone, which is exactly what wsDropIndex maps.
        li.addEventListener("mousedown", (e) => beginReorderDrag(e, {
          el: li, container: wsListEl, itemSel: "li.ws", horizontal: false,
          onDrop: (gap) => sendCmd("workspace.move", { id: w.id, index: wsDropIndex(gap) }),
          onClick: () => {
            if (w.active && !agentGrid) return; // on the agent grid it is not what is showing
            if (w.locked) { toast((w.name || w.id) + " is locked — unlock it to switch"); return; }
            // A sleeping row takes the click: workspace.focus wakes the
            // workspace before it switches, and the click is the everyday
            // way back in. The toast covers the second or so before the
            // shell (and any parked agents) are on screen.
            if (w.asleep) toast("waking " + (w.name || w.id) + (w.parked && w.parked.length ? " — resuming " + nOf(w.parked.length, "agent") : ""));
            sendCmd("workspace.focus", { id: w.id });
          },
        }));
        wsListEl.appendChild(li);
        // The open dropdown's rows follow their workspace row as siblings in
        // the same <ul>, not as a nested list inside it. The row is a single
        // flex line whose hover, focus colour and drag all assume it is one
        // line; a nested <ul> would have to opt out of every one of those. As
        // siblings they cost the reorder drag nothing either: it measures
        // only li.ws (itemSel above), so a drop between two workspaces lands
        // after the first one's panes, which is where the eye puts that gap.
        if (panesOpen) for (const row of rows) wsListEl.appendChild(paneRowEl(row));
      }
    });
    // The add row goes with the list. Folding a shelf leaves it — the section is
    // still a list of workspaces, one shelf of it just isn't showing — but folding
    // the whole list means the section is meant to be one line, and a fold that
    // leaves a row behind hasn't folded. The way in is still the context menu and
    // the palette, both of which reach newWorkspace without this row.
    //
    // When the list is split it takes the same rule the shelf headers draw between
    // shelves. Without it the row sits directly under the last shelf and, worse,
    // directly under that shelf's header whenever the shelf is folded, so
    // "+ workspace" read as an action of ASLEEP (or LOCKED) rather than of the
    // section. The rule closes off the last shelf the way each header closes off
    // the one above it. A flat list has no shelves to be mistaken for, so it
    // stays undivided.
    if (!flatFolded) {
      const add = document.createElement("li");
      add.className = "add" + (split ? " sep" : ""); add.textContent = "+ workspace"; add.title = "new workspace";
      pressActivate(add, () => newWorkspace()); // rebuilt with the rows above it
      wsListEl.appendChild(add);
    }
  }

  // Where the last render put each drawn workspace row in the session's order,
  // and how many workspaces the session holds. Module-level rather than captured
  // per render because a mid-drag rebuild replaces every row: the drop then has
  // to be read against the list on screen at release, not the one that armed the
  // drag (beginReorderDrag re-queries for the same reason).
  let wsRenderOrder = [], wsRenderTotal = 0;

  // wsDropIndex turns a drop position in the drawn list into the gap
  // workspace.move wants. The list is grouped and a shelf can be folded shut, so
  // the Nth row on screen is not the Nth workspace in the session. For a session
  // of w0..w3 where w1 and w2 are locked:
  //
  //   drawn rows   [open]  w0    w3   [locked]  w1    w2
  //   drop gap           0    1     2         2    3     4  (beginReorderDrag)
  //   wsRenderOrder      0    3     1         1    2     —  (indices of the rows)
  //   sent as            0    3     1         1    2     4  (gap 4 = past the end)
  //
  // A gap means "insert ahead of the row drawn there", so the answer is that
  // row's own session index; past the last drawn row it means the end of the
  // list. Ungrouped and fully expanded, wsRenderOrder is [0,1,2,…] and this is
  // the identity mapping the list used before it had shelves.
  //
  // Dropping at the foot of one shelf and at the head of the next are the same
  // gap, and land the row wherever that next row sits in the session order —
  // the shelves are a view, not a second ordering, so a drag cannot lock or
  // unlock a workspace by dropping it across the divider.
  function wsDropIndex(gap) {
    return gap < wsRenderOrder.length ? wsRenderOrder[gap] : wsRenderTotal;
  }

  // wsGroupEl builds one shelf's header: what it holds, how many, and the caret
  // that folds it. The count rides the header in both states — folded it stands
  // in for the rows it hides, open it saves counting them by eye.
  function wsGroupEl(g, sep) {
    const collapsed = wsCollapsed.has(g.id);
    const li = document.createElement("li");
    li.className = "wsgrp" + (sep ? " sep" : "");
    const name = document.createElement("span");
    name.textContent = g.label;
    li.appendChild(name);
    const s = document.createElement("span");
    s.className = "gsum";
    s.textContent = g.rows.length + (g.rows.length === 1 ? " workspace" : " workspaces");
    li.appendChild(s);
    const car = document.createElement("span");
    car.className = "car"; car.textContent = collapsed ? "▶" : "▼";
    li.appendChild(car);
    li.title = (collapsed ? "expand " : "collapse ") + g.label + " workspaces";
    // On the press, like the rows it folds: this list is rebuilt on every agents
    // rollup and every layout push, and a header replaced between press and
    // release never sees its click.
    pressActivate(li, () => {
      if (collapsed) wsCollapsed.delete(g.id); else wsCollapsed.add(g.id);
      saveWsCollapsed();
      if (layoutMsg) renderWorkspaces(layoutMsg);
    });
    return li;
  }

  // The Workspaces heading's controls: the same pair, in the same right-edge
  // position, that Usage carries. They fold shelves, not pane dropdowns — those
  // have their own all-at-once gesture, Alt on any caret (togglePanes). The pair
  // acts on whatever the last render said was foldable — the shelves when the
  // list is split, the list itself as WS_ALL when it isn't — so ⊟ always folds
  // something and ⊞ always has it back.
  //
  // Rewriting the whole set from wsGroupIDs is what keeps the two spellings apart:
  // ⊟ over a flat list drops any stale open/locked ids, and ⊟ over a split one
  // drops WS_ALL, so a set left over from the other shape can never fold rows
  // behind something that isn't drawn.
  //
  // The count itself is the third control, and the only one that appears exactly
  // when it does something: it is the header for a shelf that was never drawn, so
  // it unfolds on a press the way wsGroupEl's headers do. Bound once here rather
  // than per render — the span outlives every redraw, and pressActivate leaves a
  // mousedown listener behind that a redraw would stack.
  (function initWsHeadingCtl() {
    const el = document.getElementById("ws-hctl");
    pressActivate(wsCountEl, () => {
      if (!wsCollapsed.has(WS_ALL)) return; // empty chip: nothing folded to open
      wsCollapsed.delete(WS_ALL); saveWsCollapsed();
      if (layoutMsg) renderWorkspaces(layoutMsg);
    });
    el.appendChild(mkBtn("⊞", "show all workspaces", "", () => {
      wsCollapsed.clear(); saveWsCollapsed();
      if (layoutMsg) renderWorkspaces(layoutMsg);
    }));
    el.appendChild(mkBtn("⊟", "hide all workspaces", "", () => {
      wsCollapsed = new Set(wsGroupIDs); saveWsCollapsed();
      if (layoutMsg) renderWorkspaces(layoutMsg);
    }));
    initSectionFold("sec-workspaces", "ws-hctl", "workspaces");
  })();
