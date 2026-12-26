  // ---- Find in an agent's session ----
  //
  // The find bar over a full-screen agent (find.src "session", see 23-find.js).
  // The terminal holds one page of the conversation and the agent's history holds
  // all of it, so pane.search_session searches the history, and the results are a
  // list under the bar, in the conversation's own order: the newest at the bottom,
  // where the search starts, and up is older, as it is on screen.
  //
  //   ┌ ⌕ device grant                         1/12   Aa  ↑  ↓  ✕ ┐
  //   │ you     …install the device grant build on my phone…  2h  │
  //   │ claude  The desk doesn't support device grants yet…   2h  │
  //   │┃output  device_grants.go:41: undefined: Grant         1h ┃│
  //   │┃        …the message in full, matches marked…            ┃│
  //   └───────────────────────────────────────────────────────────┘
  //
  // Reading a result needs nothing from the terminal, since the list has its text.
  // Enter goes further and scrolls the agent's own view to it (hunt, below).
  const SESSION_LIMIT = 100;
  const SESSION_TYPING_MS = 200;    // a pause in typing long enough to search on
  const SESSION_REFRESH_MS = 3000;  // how often new output repeats the search

  // sessionQuery searches for what is in the field, once the typing pauses.
  function sessionQuery(p) {
    const f = p.find;
    const s = f.session || (f.session = {
      hits: [], total: 0, note: "", sel: -1, // hits are oldest first
      shown: null,   // the hit the agent's view was last scrolled to
      open: false, say: "", hunt: null, seq: 0, busy: false, timer: 0, el: null,
    });
    clearTimeout(s.timer); s.timer = 0;
    s.seq++; // whatever is still out answers an older question
    s.say = ""; s.shown = null;
    if (!f.re) { s.hits = []; s.total = 0; s.sel = -1; s.busy = false; renderSessionList(p); return; }
    s.busy = true;
    s.open = !f.quiet;
    s.timer = setTimeout(() => { s.timer = 0; if (p.find === f) sessionAsk(p, true); }, SESSION_TYPING_MS);
  }

  function sessionAsk(p, fresh) {
    const f = p.find, s = f.session, seq = ++s.seq;
    sendCmdAwait("pane.search_session", { pane: p.id, query: f.input.value, case: f.matchCase, limit: SESSION_LIMIT }, (res) => {
      if (p.find !== f || f.session !== s || s.seq !== seq) return;
      s.busy = false;
      const was = s.hits[s.sel];
      const data = (res.ok && res.data) || {};
      s.hits = (data.matches || []).slice().reverse();
      s.total = data.total || 0;
      s.note = res.ok ? data.note || "" : res.error || "the search failed";
      // A repeat of the same search keeps the message that was selected, wherever
      // new ones have moved it to; a new search starts from the newest.
      const same = fresh || !was ? -1 : s.hits.findIndex((h) => sameHit(h, was));
      s.sel = same >= 0 ? same : s.hits.length - 1;
      renderSessionList(p);
      renderFindCount(p);
      scheduleDraw(p);
    });
  }

  function sameHit(a, b) { return !!a && !!b && a.kind === b.kind && a.at === b.at && a.text === b.text; }

  // sessionOutput repeats the search while the agent is talking, at a pace that
  // suits reading its whole history from disk.
  function sessionOutput(p) {
    const f = p.find, s = f.session;
    if (!s || !f.re || s.timer || s.busy || s.hunt) return; // the agent is only scrolling for us
    s.timer = setTimeout(() => { s.timer = 0; if (p.find === f && f.re && !s.hunt) sessionAsk(p, false); }, SESSION_REFRESH_MS);
  }

  // sessionCount is what the bar's counter reads: numbered from the newest.
  function sessionCount(f) {
    const s = f.session;
    if (!s) return { total: 0, at: 0, busy: false };
    return { total: s.total, at: s.hits.length - s.sel, busy: s.busy };
  }

  function sessionStep(p, dir, show) {
    const f = p.find, s = f.session;
    if (!s || !s.hits.length) return;
    stopHunt(p);
    s.sel = (s.sel + dir + s.hits.length) % s.hits.length;
    s.say = "";
    if (show) { sessionShow(p); return; }
    s.open = true;
    renderSessionList(p); renderFindCount(p); scheduleDraw(p);
  }

  // sessionEnter goes to the selected result, and from one already gone to, on to
  // the next: so Enter, Enter, Enter walks back through the conversation, and
  // picking a row with the arrows first starts from that row.
  function sessionEnter(p, dir) {
    const s = p.find.session;
    if (!s || !s.hits.length) return;
    if (s.shown && sameHit(s.shown, s.hits[s.sel])) sessionStep(p, dir, true);
    else sessionShow(p);
  }

  // dropSessionList takes the list and any pending search down with the bar.
  function dropSessionList(f) {
    const s = f.session;
    if (!s) return;
    clearTimeout(s.timer);
    if (s.el) s.el.remove();
    f.session = null;
  }

  function hitWho(h, agent) {
    return h.kind === "prompt" ? "you" : h.kind === "tool" ? h.tool || "tool" : h.kind === "output" ? "output" : agent;
  }

  // hitLine is a result on one row: the text around its first match, whitespace
  // folded, starting close enough before the match that it is always in view.
  function hitLine(text, re) {
    re.lastIndex = 0;
    const m = re.exec(text);
    const fold = (s) => s.replace(new RegExp("\\s+", "g"), " ");
    if (!m) return fold(text.slice(0, 200));
    const from = Math.max(0, m.index - 28);
    return (from > 0 ? "…" : "") + fold(text.slice(from, m.index + m[0].length + 200)).trimStart();
  }

  // markText fills el with text, its matches in <mark>. Built from nodes and never
  // as HTML: this is whatever the agent read or printed.
  function markText(el, text, re) {
    let at = 0, m;
    re.lastIndex = 0;
    while ((m = re.exec(text)) !== null) {
      el.append(text.slice(at, m.index));
      const k = document.createElement("mark"); k.textContent = m[0];
      el.append(k);
      at = m.index + m[0].length;
    }
    el.append(text.slice(at));
  }

  function renderSessionList(p) {
    const f = p.find, s = f.session;
    const show = s.open && !!f.re && (s.hits.length > 0 || !!s.note);
    if (!show) { if (s.el) { s.el.remove(); s.el = null; } return; }
    if (!s.el) {
      s.el = document.createElement("div");
      s.el.className = "findlist";
      // A press in the list leaves the keyboard in the field, so the arrows go on
      // working from the row that was clicked.
      s.el.addEventListener("mousedown", (e) => e.preventDefault());
      p.el.appendChild(s.el);
    }
    const div = (cls, text) => { const d = document.createElement("div"); d.className = cls; if (text) d.textContent = text; return d; };
    s.el.style.top = p.chrome.style.height;
    s.el.replaceChildren();
    if (s.note) s.el.append(div("say", s.note + (s.hits.length ? "" : " — only what is on screen is marked")));
    if (s.total > s.hits.length) s.el.append(div("say", "the newest " + s.hits.length + " of " + s.total + " messages"));
    let selEl = null;
    const now = Date.now();
    s.hits.forEach((h, i) => {
      const row = div("hit k-" + h.kind + (i === s.sel ? " sel" : ""));
      const span = (cls, text) => { const e = document.createElement("span"); e.className = cls; e.textContent = text; row.append(e); return e; };
      span("who", hitWho(h, p.agent));
      markText(span("line", ""), hitLine(h.text, f.re), f.re);
      if (h.count > 1) span("n", "×" + h.count);
      const at = h.at ? Date.parse(h.at) : NaN;
      span("age", isNaN(at) ? "" : fmtAgeNum(now - at));
      row.addEventListener("click", () => { stopHunt(p); s.sel = i; s.say = ""; sessionShow(p); });
      s.el.append(row);
      if (i !== s.sel) return;
      selEl = row;
      const full = div("full");
      if (s.say) full.append(div("say", s.say));
      const copy = mkBtn("copy", "copy this message" + (h.text[0] === "…" || h.text.endsWith("…") ? " (the part shown)" : ""), "copy",
        () => clipWrite(h.text).then(() => toast("message copied"), () => toast("copy failed", { ms: FAIL_TOAST_MS })));
      const body = div("body");
      markText(body, h.text, f.re);
      full.append(copy, body);
      s.el.append(full);
      selEl = full;
    });
    if (!selEl) return;
    // The match can be well into a long message: bring it into its own box, then
    // the row into the list.
    const body = selEl.querySelector(".body"), mark = body.querySelector("mark");
    if (mark) body.scrollTop = Math.max(0, mark.offsetTop - body.offsetTop - body.clientHeight / 3);
    selEl.scrollIntoView({ block: "nearest" });
    selEl.previousSibling.scrollIntoView({ block: "nearest" });
  }

  // ---- Going to a result on screen ----
  //
  // A full-screen agent scrolls its own view, so §7 scroll cannot move it. What can
  // is what the user's own hand would use: the mouse wheel, which these programs
  // read as terminal mouse reports. The hunt turns the wheel a part of a page at a
  // time, looks at what came up, and stops when the message is on screen.
  //
  //   sessionShow ─┬─ on screen already ─────────────────────────▶ outlined
  //                ├─ tool traffic ──▶ the agent folds it away: the list has it
  //                └─ wheel ─▶ wait for the view to settle ─┬─ found ─▶ outlined
  //                     ▲                                   ├─ moved ──┐
  //                     └───────────────────────────────────┼──────────┘
  //                                                         └─ stuck: the end.
  //                                                            Turn round once,
  //                                                            then give up.
  //
  // Claude Code has a search of its own (ctrl+o, then /) that could be driven by
  // typing into it, and that is deliberately not done. Keys mean different things
  // in different states: with a permission prompt up, or a rebound key, the query
  // would be typed into the prompt and Enter would send it. A wheel can only
  // scroll. For the same reason the hunt needs the program to be reading the
  // mouse: without that a wheel is turned into arrow keys, which in a prompt
  // recall old messages.
  const HUNT_MS = 20000;      // give up after this long
  const HUNT_STILL_MS = 260;  // no change for this long after a wheel: the end
  const HUNT_QUIET_MS = 30;   // no further change for this long: the view settled
  const HUNT_POLL_MS = 12;

  // squash reduces text to its letters and digits, lower-cased, with at[k] the
  // offset character k came from. The agent renders markdown, wraps it to the
  // pane, indents it and draws bullets and rules around it, and all of that is
  // spacing and punctuation: what is left is the same on screen as in the history.
  function squash(text) {
    const keep = new RegExp("[\\p{L}\\p{N}]", "u");
    let t = "";
    const at = [];
    for (let i = 0; i < text.length; i++) {
      const ch = String.fromCodePoint(text.codePointAt(i));
      if (keep.test(ch)) {
        const low = ch.toLowerCase();
        for (let k = 0; k < low.length; k++) at.push(i);
        t += low;
      }
      if (ch.length > 1) i++;
    }
    return { t, at };
  }

  // hitNeedle is what to look for on screen for one result: its first match with a
  // little of the same line on either side, squashed. The surroundings are what
  // tells this message from every other one that says the same word. Within one
  // line, because the agent may put anything between two. A link's address is
  // left out, as the agent shows only its text. null when there is too little to
  // tell anything by.
  function hitNeedle(text, re) {
    re.lastIndex = 0;
    const m = re.exec(text);
    if (!m) return null;
    const end = m.index + m[0].length;
    const nl = text.indexOf("\n", end);
    const plain = (s) => squash(s.replace(new RegExp("\\]\\([^)\\s]*\\)", "g"), "]")).t;
    const before = plain(text.slice(text.lastIndexOf("\n", m.index) + 1, m.index)).slice(-24);
    const t = before + plain(m[0]) + plain(text.slice(end, nl < 0 ? text.length : nl)).slice(0, 24);
    return t.length < 3 ? null : { t, off: Math.min(before.length, t.length - 1) };
  }

  // needleAt finds a needle in the rows on screen: { y, c }, the row and code unit
  // of the match inside it, or null.
  function needleAt(rows, needle) {
    let t = "";
    const at = [];
    rows.forEach((r, y) => {
      const q = squash(r.s);
      t += q.t;
      for (const c of q.at) at.push({ y, c });
    });
    // The last one, as the search goes from the newest back.
    const i = t.lastIndexOf(needle.t);
    return i < 0 ? null : at[i + needle.off];
  }

  // sessionCurrent picks which of the matches on screen is the selected result's,
  // null when its message is not there. Asked at every paint, so the outline stays
  // with the message as the agent's view moves under it.
  function sessionCurrent(p, rows, found) {
    const s = p.find.session;
    const h = s && s.hits[s.sel];
    const needle = h && hitNeedle(h.text, p.find.re);
    const at = needle && needleAt(rows, needle);
    if (!at) return null;
    return found.find((m) => m.r1 > at.y || (m.r1 === at.y && m.c1 >= at.c)) || null;
  }

  // sessionShow goes to the selected result.
  function sessionShow(p) {
    const f = p.find, s = f.session, h = s.hits[s.sel];
    stopHunt(p);
    if (!h) return;
    const back = s.shown ? s.hits.findIndex((x) => sameHit(x, s.shown)) : -1;
    s.shown = h;
    s.say = "";
    const needle = hitNeedle(h.text, f.re);
    if (needle && needleAt(screenRows(p), needle)) s.open = false; // out of its way
    else if (h.kind === "tool" || h.kind === "output") {
      s.open = true;
      s.say = p.agent + " folds this away on screen, so here it is";
    } else if (!needle || !p.modes.mouse) s.open = true;
    else {
      s.open = false;
      // Newer than the last place gone to is below it; anything else is above,
      // which from the live bottom is everything.
      s.hunt = { needle, dir: back >= 0 && s.sel > back ? 1 : -1, turned: false,
        step: Math.max(2, Math.floor(p.H / 3)), t0: performance.now(), timer: 0 };
      f.note = "scrolling…";
      huntWheel(p);
    }
    renderSessionList(p); renderFindCount(p); scheduleDraw(p);
  }

  // stopHunt calls a hunt off where it is, and says whether there was one.
  function stopHunt(p) {
    const f = p.find, s = f && f.session;
    if (!s || !s.hunt) return false;
    clearTimeout(s.hunt.timer);
    s.hunt = null;
    f.note = "";
    renderFindCount(p);
    return true;
  }

  function huntWheel(p) {
    const h = p.find.session.hunt;
    h.from = screenRows(p).map((r) => r.s);
    h.last = h.from;
    h.sentAt = performance.now(); h.changedAt = 0;
    // Over the upper part of the view: the bottom rows are the agent's prompt.
    sendMsg({ t: "mouse", pane: p.id, x: Math.floor(p.W / 2), y: Math.floor(p.H / 3),
      btn: 3, kind: "w", mods: 0, dy: h.dir * h.step });
    h.timer = setTimeout(() => huntLook(p), HUNT_POLL_MS);
  }

  function huntLook(p) {
    const f = p.find, s = f && f.session, h = s && s.hunt;
    if (!h) return;
    const now = performance.now();
    const rows = screenRows(p), text = rows.map((r) => r.s);
    // The upper half only: a working agent's spinner and prompt never stop
    // changing at the bottom, and would pass for a view that is still moving.
    const half = Math.max(1, Math.floor(p.H / 2));
    const differs = (a, b) => { for (let y = 0; y < half; y++) if (a[y] !== b[y]) return true; return false; };
    if (differs(text, h.last)) { h.last = text; h.changedAt = now; }

    const settled = h.changedAt && now - h.changedAt >= HUNT_QUIET_MS;
    const stuck = !h.changedAt && now - h.sentAt >= HUNT_STILL_MS;
    if (!settled && !stuck) { h.timer = setTimeout(() => huntLook(p), HUNT_POLL_MS); return; }
    if (needleAt(rows, h.needle)) { stopHunt(p); scheduleDraw(p); return; }
    if ((stuck && h.turned) || now - h.t0 > HUNT_MS) {
      stopHunt(p);
      s.open = true;
      s.say = "not in " + p.agent + "'s view any more, so here it is";
      renderSessionList(p);
      return;
    }
    if (stuck) { h.turned = true; h.dir = -h.dir; }
    else h.step = huntStep(h.step, rowsMoved(h.from, text, h.dir), p.H);
    huntWheel(p);
  }

  // rowsMoved measures how far a view scrolled between two looks at it: the shift
  // that lines up the most rows. dir -1 is a view that went up, whose rows moved
  // down. 0 when nothing lines up, which is a view that moved a whole page or more.
  function rowsMoved(a, b, dir) {
    let best = 0, bestHits = 1; // two rows have to agree: one could be a repeated line
    for (let d = 1; d < a.length; d++) {
      let hits = 0;
      for (let y = 0; y + d < a.length; y++) {
        const was = dir < 0 ? a[y] : a[y + d], now = dir < 0 ? b[y + d] : b[y];
        if (was === now && was.trim().length > 7) hits++;
      }
      if (hits > bestHits) { best = d; bestHits = hits; }
    }
    return best;
  }

  // huntStep sizes the next wheel from what the last one did. Programs scroll some
  // rows per notch, and more when it turns quickly, so the figure is measured. It
  // aims for a little over half a page, so every row is on screen in two looks in a
  // row, and it grows slowly but halves at once when a page went by unseen.
  function huntStep(step, moved, H) {
    if (!moved) return Math.max(1, Math.floor(step / 2));
    return Math.max(1, Math.min(H, Math.round(step * Math.min(1.5, (H * 0.55) / moved))));
  }

