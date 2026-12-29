  // ---- Find in a pane ----
  //
  //   ┌ pane header ───────────────────────────────────────────────┐
  //   │ ⌕ flaky reaper                      2/17   Aa   ↑   ↓   ✕ │
  //   ├────────────────────────────────────────────────────────────┤
  //   │ …every match on screen washed, the current one outlined…   │
  //
  // The bar takes the pane's header, as copy mode does, rather than floating over
  // the terminal: a bar laid over the text would sit on top of matches. One bar at
  // a time (findPane), its state on the pane as p.find.
  //
  // Where the text is depends on what the pane is running, because an emulator
  // only keeps scrollback for its main screen (findSource):
  //
  //   buffer   the main screen: a shell, or an agent that prints to it. The whole
  //            buffer is fetched with §7 capture and searched here, and stepping
  //            to a match scrolls the pane with §7 scroll.
  //   screen   a full-screen program (less, vim), or a pane that has exited. Only
  //            the rows on screen exist, so those are searched, straight from the
  //            cells this page already holds.
  //   session  a full-screen AGENT (Claude Code's fullscreen renderer). The screen
  //            holds one page of the conversation and the agent's own history holds
  //            all of it, so the server searches that: 23-findsession.js.
  //
  // A pane running an app with a keymap of its own (ced, cats-todo) is not searched
  // at all. ⌘F there is the app's: see appHasFind.
  //
  // The buffer is searched in the browser and not by a new server command because
  // capture already returns it, from every cathost ever deployed. Searching in
  // cathost would have needed the persistent daemon restarted, which ends the
  // shells it is keeping alive.
  //
  // The washes are not drawn from the fetched buffer. They are found again in the
  // cells on screen at every paint (drawFind), so they are right on the very frame
  // that scrolled or changed the text, however old the fetched copy is.
  let findPane = null; // the pane whose find bar is open, or null

  // FIND_CAP bounds how many matches are kept. A one-letter query over a full
  // scrollback matches tens of thousands of times, and nobody steps through those.
  const FIND_CAP = 5000;

  // ---- Matching (pure: jstest/find.test.mjs) ----

  // findPattern compiles a query, null when there is nothing in it. The words are
  // literal and the whitespace between them is loose, so a phrase is found across
  // a line break or an indent. It is the rule the server's newSessionQuery
  // (agentsearch.go) searches by, and has to stay so: the marks in a session
  // result are made with this pattern.
  function findPattern(query, matchCase) {
    const words = query.trim().split(new RegExp("\\s+")).filter(Boolean);
    if (!words.length) return null;
    const special = new RegExp("[.*+?^${}()|[\\]\\\\]", "g");
    return new RegExp(words.map((w) => w.replace(special, "\\$&")).join("\\s+"), matchCase ? "gu" : "giu");
  }

  // wideAt reports whether the character at offset i of s takes two columns. It
  // only decides whether a row reached the right edge (rowGap), so the ranges are
  // the broad ones (CJK, Hangul, fullwidth, emoji) and not Unicode's full table.
  function wideAt(s, i) {
    const c = s.codePointAt(i);
    return c >= 0x1100 && (c <= 0x115f || (c >= 0x2e80 && c <= 0xa4cf) || (c >= 0xac00 && c <= 0xd7a3) ||
      (c >= 0xf900 && c <= 0xfaff) || (c >= 0xfe30 && c <= 0xfe6f) || (c >= 0xff00 && c <= 0xff60) ||
      (c >= 0xffe0 && c <= 0xffe6) || (c >= 0x1f300 && c <= 0x1faff) || (c >= 0x20000 && c <= 0x3fffd));
  }

  // textRows splits a captured buffer into { s, w } rows: the text, and how many
  // columns it fills. Row i of the capture is row i of the buffer, counted from
  // the top of the scrollback (blank rows included), which is the space the pane's
  // scroll position is in as well.
  function textRows(text) {
    const ascii = new RegExp("^[\\x20-\\x7e]*$");
    return text.split("\n").map((s) => {
      let w = s.length;
      if (!ascii.test(s)) {
        w = 0;
        for (let i = 0; i < s.length; i++) {
          const c = s.codePointAt(i);
          // Joiners, variation selectors and combining marks add no width.
          const zero = c === 0x200d || (c >= 0xfe00 && c <= 0xfe0f) || (c >= 0x300 && c <= 0x36f);
          if (!zero) w += wideAt(s, i) ? 2 : 1;
          if (c > 0xffff) i++;
        }
      }
      return { s, w };
    });
  }

  // screenRows is the same thing for the cells on screen, plus x: x[k] is the
  // column that code unit k of the row's text came from. A wide glyph's second
  // cell holds "" and adds nothing to the text, and trailing blanks are dropped,
  // as capture drops them.
  function screenRows(p) {
    const out = [];
    for (let y = 0; y < p.H; y++) {
      let s = "", w = 0, keep = 0;
      const x = [];
      for (let cx = 0; cx < p.W; cx++) {
        const c = p.cells[y * p.W + cx];
        const g = c ? (c.s || "") : " ";
        for (let k = 0; k < g.length; k++) x.push(cx);
        s += g;
        // g === "" is the second half of the glyph before it, so a row's width
        // counts it, but only once that glyph has been counted.
        if (g !== " " && (g !== "" || w === cx)) { w = cx + 1; keep = s.length; }
      }
      out.push({ s: s.slice(0, keep), w, x });
    }
    return out;
  }

  // rowGap says how a row runs on into the next: the text that stood between them,
  // or null when the line ended there. Neither a capture nor a frame carries the
  // terminal's soft-wrap flag, but a wrapped row gives itself away by its width:
  //
  //   │…the build scr│  every column filled: the line was cut mid-word    ""
  //   │ipt failed    │
  //   │…the build    │  one column short: it was cut at the space, and    " "
  //   │failed        │  trailing blanks are not kept
  //   │…ends here    │  anything shorter: a line of its own              null
  //
  // A row one short because the next character is double-width, with no room for
  // half of it, was not cut at a space. A line that happens to be exactly this
  // long is joined to the next one too, which costs nothing: the match it could
  // add is a phrase that really is there, across a line break.
  function rowGap(row, next, cols) {
    if (row.w >= cols) return "";
    if (row.w === cols - 1 && row.w > 0) return next.s && wideAt(next.s, 0) ? "" : " ";
    return null;
  }

  // findIn finds re in rows, wrapped lines joined, as an array of
  //   { r0, c0, r1, c1, n }
  // where r0/c0 are the row and code unit a match starts at, r1/c1 those of its
  // last character, and n its position among the matches starting on that row. The
  // pair (r0, n) is what identifies one match both in the fetched buffer and in
  // the cells on screen.
  function findIn(rows, cols, re, cap) {
    const out = [];
    for (let i = 0; i < rows.length && out.length < cap;) {
      let text = rows[i].s, j = i;
      const starts = [0]; // starts[k]: where row i+k begins in text
      for (let gap; j + 1 < rows.length && (gap = rowGap(rows[j], rows[j + 1], cols)) !== null;) {
        j++;
        text += gap;
        starts.push(text.length);
        text += rows[j].s;
      }
      let k = 0, m;
      re.lastIndex = 0;
      while (out.length < cap && (m = re.exec(text)) !== null) {
        const last = m.index + m[0].length - 1;
        while (k + 1 < starts.length && starts[k + 1] <= m.index) k++;
        let e = k;
        while (e + 1 < starts.length && starts[e + 1] <= last) e++;
        const prev = out[out.length - 1];
        out.push({ r0: i + k, c0: m.index - starts[k], r1: i + e, c1: last - starts[e],
          n: prev && prev.r0 === i + k ? prev.n + 1 : 0 });
      }
      i = j + 1;
    }
    return out;
  }

  // nearestMatch picks where a search starts: the last match at or above row, which
  // is where the reader is looking, or the first one below when there is none.
  // Matches are in buffer order. -1 for no matches.
  function nearestMatch(matches, row) {
    for (let i = matches.length - 1; i >= 0; i--) if (matches[i].r0 <= row) return i;
    return matches.length ? 0 : -1;
  }

  // ---- The bar ----

  // viewTop is the buffer row at the top of the pane's viewport (see absPoint).
  function viewTop(p) { return p.scroll ? p.scroll.max - p.scroll.off : 0; }

  function findSource(p) {
    if (p.exited !== null && p.exited !== undefined) return "screen";
    // An editor has an agent label too, and no session behind it (isToolPane).
    if (p.modes && p.modes.alt) return p.agent && !isToolPane(p.id) ? "session" : "screen";
    return "buffer";
  }

  // appHasFind: is the pane showing an app that ⌘F belongs to, rather than a
  // terminal for cats to search? Three things have to hold:
  //
  //   alt screen      an app has taken the pane over. On the main screen there is
  //                   a shell and its scrollback, even when the shell itself asks
  //                   for the kitty protocol (fish does).
  //   kitty protocol  the app can be sent the chord. Without it a super chord has
  //                   no encoding, so less and vim would never hear of it; for
  //                   them the bar searches what is on screen.
  //   not an agent    coding agents pass both tests and bind nothing to ⌘F, and
  //                   theirs are the panes with the most to search.
  //
  // p.agent alone cannot make the last test: ced has a label there too, so with
  // only that to go by, ⌘F in ced opened this bar (isToolPane, 17-agentlist.js).
  function appHasFind(p) {
    if (p.exited !== null && p.exited !== undefined) return false;
    if (!p.modes || !p.modes.alt || !p.modes.kitty) return false;
    return isToolPane(p.id) || !p.agent;
  }

  // yieldFind closes the bar when a tool starts in the pane it is searching (a ced
  // typed at the prompt below it). It waits for the rollup to name the pane a tool
  // and does not act on appHasFind alone: an agent starting up is on its screen a
  // moment before cats has recognised it, and the bar should stay open for that.
  function yieldFind() {
    if (findPane && isToolPane(findPane.id) && appHasFind(findPane)) closeFind();
  }

  function openFind(id) {
    const p = panes.get(id);
    if (!p || appHasFind(p)) return;
    if (copyModePane) exitCopyMode(); // it owns the keyboard, and the header
    if (p === findPane) { focusField(p.find.input, true); return; }
    closeFind();
    // Reading a dead pane is a reason to keep it, as it is for copy mode.
    keepPane(id);

    const bar = document.createElement("div");
    bar.className = "findbar";
    // The header's own press starts a focus + swap drag, its double-click renames
    // the pane and its right-click opens the pane menu; none of those is meant for
    // a text field sitting in it.
    for (const ev of ["mousedown", "dblclick", "contextmenu"]) bar.addEventListener(ev, (e) => e.stopPropagation());
    const icon = document.createElement("span"); icon.className = "icon"; icon.textContent = "⌕";
    const input = document.createElement("input");
    input.type = "text"; input.placeholder = "find in this pane"; input.spellcheck = false;
    input.setAttribute("autocomplete", "off"); input.setAttribute("autocorrect", "off");
    input.setAttribute("autocapitalize", "off"); input.setAttribute("aria-label", "find in this pane");
    const count = document.createElement("span"); count.className = "count";
    const btn = (label, title, fn) => {
      const b = mkBtn(label, title, "", fn);
      b.addEventListener("mousedown", (e) => e.preventDefault()); // the field keeps the keyboard
      return b;
    };
    const caseBtn = btn("Aa", "match case", () => {
      p.find.matchCase = !p.find.matchCase;
      caseBtn.classList.toggle("on", p.find.matchCase);
      findQuery(p);
    });
    bar.append(icon, input, count, caseBtn,
      btn("↑", "older match (Enter)", () => findStep(p, -1)),
      btn("↓", "newer match (Shift+Enter)", () => findStep(p, 1)),
      btn("✕", "close (Esc)", () => closeFind()));
    p.chrome.insertBefore(bar, p.chrome.querySelector(".ctl"));
    p.el.classList.add("finding");

    p.find = {
      bar, input, countEl: count, matchCase: false, re: null, src: findSource(p),
      rows: null,      // the fetched buffer (textRows), null until the first fetch
      matches: [], cur: -1,
      // The buffer row the search works from: what was on screen when the bar
      // opened, then the match last stepped to. Typing another letter picks again
      // from here, so refining a query does not wander off from where it began.
      anchor: viewTop(p) + Math.max(0, p.H - 1),
      busySince: 0, again: false, timer: 0, cost: 0, raf: 0,
      want: false, sent: null, lastScroll: p.scroll, // the scroll loop, see findScroll
      quiet: false,    // see findQuery
      note: "",        // what the count shows instead of a number, "" for none
      session: null,   // 23-findsession.js
    };
    findPane = p;
    input.addEventListener("input", () => findQuery(p));
    input.addEventListener("keydown", (e) => onFindKey(p, e));
    focusField(input, true);
    renderFindCount(p);
    scheduleDraw(p);
  }

  // closeFind leaves the pane where the search scrolled it: the usual reason to
  // close the bar is that the text has been found and is about to be read.
  function closeFind() {
    const p = findPane;
    if (!p) return;
    const f = p.find;
    stopHunt(p);
    dropSessionList(f);
    clearTimeout(f.timer);
    if (f.raf) cancelAnimationFrame(f.raf);
    findPane = null; p.find = null;
    f.input.blur(); // before the removal, so focusout fires and the text sink parks
    f.bar.remove();
    p.el.classList.remove("finding");
    scheduleDraw(p);
  }

  // findQuery starts over with what is in the field. quiet is a search the user did
  // not ask for just now (the pane changed under an open bar): it finds the matches
  // and leaves the view where it is.
  function findQuery(p, quiet) {
    const f = p.find;
    stopHunt(p);
    f.quiet = !!quiet;
    f.re = findPattern(f.input.value, f.matchCase);
    f.note = "";
    if (f.src === "session") sessionQuery(p);
    else if (!f.re) { f.matches = []; f.cur = -1; }
    else if (f.src === "screen") matchScreen(p);
    else if (f.rows) matchBuffer(p, true);
    else findCapture(p); // the first letter fetches; the rest search what it brought
    renderFindCount(p);
    scheduleDraw(p);
  }

  function matchBuffer(p, picked) {
    const f = p.find;
    const was = f.matches[f.cur];
    f.matches = f.re ? findIn(f.rows, p.W, f.re, FIND_CAP) : [];
    if (picked || !was) {
      f.cur = nearestMatch(f.matches, f.anchor);
      if (picked && f.cur >= 0 && !f.quiet) { f.want = true; findScroll(p); }
    } else {
      // New output: stay on the match we were on, and do not move the pane.
      f.cur = f.matches.findIndex((m) => m.r0 === was.r0 && m.n === was.n);
      if (f.cur < 0) f.cur = nearestMatch(f.matches, was.r0);
    }
    renderFindCount(p);
    scheduleDraw(p);
  }

  function matchScreen(p) {
    const f = p.find;
    const top = viewTop(p);
    f.matches = f.re ? findIn(screenRows(p), p.W, f.re, FIND_CAP) : [];
    for (const m of f.matches) { m.r0 += top; m.r1 += top; }
    if (f.cur < 0 || f.cur >= f.matches.length) f.cur = f.matches.length - 1;
    renderFindCount(p);
    scheduleDraw(p);
  }

  // findStep moves to the next match in a direction: -1 is up the screen, older;
  // 1 is down it, newer. It wraps, because the first match a search lands on is
  // usually the newest and the ends are not places anyone means to stop.
  function findStep(p, dir) {
    const f = p.find;
    if (f.src === "session") { sessionStep(p, dir, true); return; }
    if (!f.matches.length) return;
    f.cur = (f.cur + dir + f.matches.length) % f.matches.length;
    f.anchor = f.matches[f.cur].r0;
    if (f.src === "buffer") { f.want = true; findScroll(p); }
    renderFindCount(p);
    scheduleDraw(p);
  }

  // findScroll brings the current match on screen, if it is not there already.
  //
  // §7 scroll moves by a delta, and the only thing that says where the pane is now
  // is the last frame. Two quick presses of Enter would both measure from the same
  // stale position and overshoot, so there is one scroll in flight at a time and
  // each landing (findLanded) asks again whether the match is in view:
  //
  //   step ─▶ want ─┬─ on screen ───────────────▶ done
  //                 └─ scroll, wait for its frame ─▶ ask again
  function findScroll(p) {
    const f = p.find;
    const m = f.matches[f.cur];
    if (!f.want || f.sent) return;
    const top = viewTop(p), max = p.scroll ? p.scroll.max : 0;
    if (!m || (m.r0 >= top && m.r0 < top + p.H)) { f.want = false; return; }
    const target = Math.min(max, Math.max(0, m.r0 - Math.floor(p.H / 2)));
    if (target === top) { f.want = false; return; } // already as close as it goes
    f.sent = { top, off: p.scroll ? p.scroll.off : 0 };
    sendCmd("scroll", { pane: p.id, delta: target - top });
    // A scroll that changes nothing sends no frame. Without this the loop would
    // wait for it forever and ignore every later step.
    const sent = f.sent;
    setTimeout(() => { if (p.find === f && f.sent === sent) { f.sent = null; f.want = false; } }, 1000);
  }

  // findLanded: has the scroll in flight arrived? Output also moves the numbers,
  // and is told apart by which one it moves: at the live bottom new lines push the
  // top down but the offset stays 0, and scrolled back the offset grows while the
  // top stays put. Only a scroll changes the row at the top of a scrolled view.
  function findLanded(p, sent) {
    const off = p.scroll ? p.scroll.off : 0;
    return viewTop(p) !== sent.top && !(off === 0 && sent.off === 0);
  }

  // findOutput is called for every frame of the pane being searched
  // (19-messages.js), after its cells and scroll position are in place.
  function findOutput(p) {
    yieldFind();
    const f = p.find;
    if (!f) return;
    const src = findSource(p);
    if (src !== f.src) { // the agent quit to its shell, a pager opened, the pane exited
      dropSessionList(f);
      stopHunt(p);
      f.src = src; f.rows = null; f.matches = []; f.cur = -1; f.sent = null; f.want = false;
      // Rows on one screen mean nothing on the other, and the new screen's scroll
      // position may still be on its way, so start from the end: the newest match.
      f.anchor = Infinity;
      if (f.re) findQuery(p, true);
      return;
    }
    if (f.sent && findLanded(p, f.sent)) f.sent = null;
    const was = f.lastScroll, now = p.scroll;
    f.lastScroll = now;
    if (src === "buffer") {
      findScroll(p);
      // A view that only moved over the same buffer has nothing new in it.
      const moved = was && now && was.max === now.max && was.off !== now.off;
      if (!moved && f.re) findCaptureSoon(p);
    } else if (src === "screen") {
      if (f.re && !f.raf) f.raf = requestAnimationFrame(() => { f.raf = 0; if (p.find === f) matchScreen(p); });
    } else sessionOutput(p);
  }

  // findCapture fetches the pane's whole buffer. One at a time: a request made
  // while one is out runs after it. A reply that never comes (the socket dropped)
  // must not block the ones after it, so an old request stops counting.
  const FIND_LOST_MS = 10000;
  function findCapture(p) {
    const f = p.find;
    const t0 = performance.now();
    if (f.busySince && t0 - f.busySince < FIND_LOST_MS) { f.again = true; return; }
    clearTimeout(f.timer); f.timer = 0;
    f.busySince = t0; f.again = false;
    // unwrap stays off: rows have to line up with the buffer's (textRows).
    sendCmdAwait("capture", { pane: p.id, scope: 1, lines: 0 }, (res) => {
      if (p.find !== f || f.src !== "buffer") return;
      f.busySince = 0;
      f.cost = performance.now() - t0;
      if (!res.ok) { f.note = "unavailable"; f.countEl.title = res.error || ""; renderFindCount(p); return; }
      const first = !f.rows;
      f.note = "";
      f.rows = textRows((res.data && res.data.text) || "");
      matchBuffer(p, first);
      if (f.again) findCaptureSoon(p);
    });
  }

  // findCaptureSoon refetches after new output, but never so often that a busy
  // pane with a long buffer spends its time on it: the wait grows with what the
  // last fetch cost.
  function findCaptureSoon(p) {
    const f = p.find;
    if (f.timer) return;
    f.timer = setTimeout(() => { f.timer = 0; if (p.find === f) findCapture(p); }, Math.max(300, 4 * f.cost));
  }

  // renderFindCount: "2/17", numbered from the newest, since that is where a search
  // starts and Enter goes back from there.
  function renderFindCount(p) {
    const f = p.find;
    const s = f.src === "session" ? sessionCount(f) : null;
    const total = s ? s.total : f.matches.length;
    const at = s ? s.at : f.matches.length - f.cur;
    const none = !!f.re && !total && !f.note && !(s && s.busy) && (f.src !== "buffer" || !!f.rows);
    f.countEl.textContent = f.note || (!f.re ? "" : none ? "no matches" : total
      ? at + "/" + total + (!s && total >= FIND_CAP ? "+" : "") : "…");
    f.bar.classList.toggle("none", none);
    if (!f.note) f.countEl.title = f.src === "screen" ? "only what is on screen can be searched here" : "";
  }

  // drawFind washes every match on screen and outlines the current one. It is an
  // overlay like the selection, drawn after the cells.
  function drawFind(p, ctx) {
    const f = p.find;
    if (!f || !f.re || !p.W || !p.H) return;
    const rows = screenRows(p), top = viewTop(p);
    const found = findIn(rows, p.W, f.re, FIND_CAP);
    const cur = f.src === "session" ? sessionCurrent(p, rows, found) : f.matches[f.cur];
    for (const m of found) {
      const isCur = f.src === "session" ? m === cur : !!cur && m.r0 + top === cur.r0 && m.n === cur.n;
      for (let y = m.r0; y <= m.r1; y++) {
        const r = rows[y];
        const x0 = y === m.r0 ? r.x[m.c0] : 0;
        let x1 = y === m.r1 ? r.x[m.c1] : r.w - 1;
        if (y === m.r1 && wideAt(r.s, m.c1)) x1++;
        const px = x0 * cellW, py = y * cellH, w = (x1 - x0 + 1) * cellW;
        ctx.fillStyle = FIND_FILL;
        ctx.fillRect(px, py, w, cellH);
        if (!isCur) continue;
        ctx.strokeStyle = FIND_CURRENT; ctx.lineWidth = 2;
        ctx.strokeRect(px + 1, py + 1, w - 2, cellH - 2);
      }
    }
  }

  // ---- Keys ----

  // onFindKey handles the keys the field itself has a use for. Each one is stopped
  // here: the window's listener (onKey) runs next, and once Esc has closed the bar
  // nothing would mark that press as not meant for the terminal. To an agent, Esc
  // means "stop working".
  function onFindKey(p, e) {
    const f = p.find;
    if (!f || e.isComposing || e.keyCode === 229) return; // an IME's Enter picks a candidate
    const take = () => { e.preventDefault(); e.stopPropagation(); };
    const plain = !e.metaKey && !e.ctrlKey && !e.altKey;
    if (e.key === "Escape") {
      take();
      if (stopHunt(p)) return; // the first Esc only calls off a scroll in progress
      composedCodes.add(e.code); // its keyup lands outside the bar: see onKey
      closeFind();
    } else if (e.key === "Enter" && plain) {
      take(); findEnter(p, e.shiftKey ? 1 : -1);
    } else if ((e.key === "ArrowUp" || e.key === "ArrowDown") && plain && !e.shiftKey) {
      take();
      const dir = e.key === "ArrowUp" ? -1 : 1;
      if (f.src === "session") sessionStep(p, dir, false); else findStep(p, dir);
    } else if (findNextChord(e)) {
      take(); findEnter(p, e.shiftKey ? 1 : -1);
    } else if (e.code === "KeyF" && ((e.metaKey && !e.ctrlKey) || (e.ctrlKey && e.altKey))) {
      take(); f.input.select();
    }
  }
  function findEnter(p, dir) {
    if (p.find.src === "session") sessionEnter(p, dir); else findStep(p, dir);
  }
  function findNextChord(e) { return e.code === "KeyG" && e.metaKey && !e.ctrlKey && !e.altKey; }

  // findKey is onKey's question to this part: is this key find's? True means it has
  // been dealt with and must not reach the terminal.
  //
  // ⌘F opens the bar over a terminal or a coding agent, and is the app's over an
  // app (appHasFind). Ctrl+Alt+F is the same chord for a keyboard with no ⌘, so it
  // goes to the same place:
  //
  //   pane                              ⌘F             Ctrl+Alt+F
  //   a shell; less, vim (legacy keys)  find           find
  //   a coding agent                    find           find
  //   ced, cats-todo, any kitty app     the app's ⌘F   the app's ⌘F
  //
  // ⌘F needs nothing done here to reach the app: CMD_TO_PANE hands it down. The
  // other spelling is sent as super+f, as Ctrl+Alt+[ is sent as ⌘[ (onKey), so the
  // app has one chord to bind and a Linux browser can still reach it.
  function findKey(e) {
    if (uiOpen()) return false; // a dialog or menu over the bar takes its own keys
    if (findPane && findPane.find.bar.contains(document.activeElement)) {
      const d = zoomChord(e);
      if (d !== null) { e.preventDefault(); zoomStep(d); }
      return true;
    }
    const id = focusedPaneId();
    const p = id === null ? null : panes.get(id);
    if (!p) return false;
    const down = e.type === "keydown";
    // ⌘G steps on while the keyboard is back in the terminal and the bar is open.
    if (down && p === findPane && findNextChord(e)) { e.preventDefault(); findEnter(p, e.shiftKey ? 1 : -1); return true; }
    if (e.code !== "KeyF" || e.shiftKey) return false;
    const spelled = e.ctrlKey && e.altKey && !e.metaKey;
    const cmd = e.metaKey && !e.ctrlKey && !e.altKey;
    if (!spelled && !cmd) return false;
    // Copy mode has the keyboard whatever is in the pane, so its keys are left to
    // onKey, which gives them to it.
    if (appHasFind(p)) {
      if (cmd || copyModePane) return false;
      e.preventDefault();
      if (down) clearStaleSelections();
      // key is spelled out: with Alt held, e.key is whatever Option+F types ("ƒ").
      sendMsg({ t: "key", code: "KeyF", key: "f", mods: 8, kind: down ? (e.repeat ? "r" : "d") : "u" });
      return true;
    }
    if (!down) return false;
    e.preventDefault();
    if (!e.repeat) openFind(id);
    return true;
  }

