  // ---- Chrome: per-pane header (styled HTML, WS8) ----
  // The identity line — pane id · title · path · branch · agent · agent effort —
  // followed by the flexible gap the CSS opens, and then the pane toolbar at the
  // right edge. Every field is its own span with its own class, so the row can
  // colour them apart and decide which ones give up width (see the .info rules).
  //
  // Plus the pane-scoped mode chips: keyboard copy-mode replaces the identity
  // while active — its hints need the room, and the mode is what you need to
  // know about the pane just then — and a zoomed pane carries a clickable ZOOM
  // chip.
  function renderChrome(p) {
    p.chromeInfo.innerHTML = "";
    p.el.classList.toggle("dead", p.exited !== null && p.exited !== undefined);
    p.el.classList.toggle("copying", !!p.cm); // shows the header of a pane that fills the window
    const add = (cls, text) => {
      const s = document.createElement("span");
      if (cls) s.className = cls;
      s.textContent = text;
      p.chromeInfo.appendChild(s);
      return s;
    };
    // seg() owns the separators so no field has to know its own position: the
    // dot is emitted between two fields that are actually present, which is what
    // keeps a pane with no title (or no repo, or no agent) from showing a run of
    // orphaned dots. Empty text drops the field and its separator together.
    let placed = 0;
    const seg = (cls, text, joined) => {
      if (!text) return null;
      if (placed++ && !joined) add("sep", "·"); // joined: continues the field before it
      return add(cls, text);
    };
    const open = p.chrome.querySelector(".openbtn");
    if (open) open.title = agentGrid ? "open in its workspace" : "toggle zoom";
    if (agentGrid && !p.cm) {
      // The ZOOM chip belongs to a zoomed tab, and a pane can come here from one.
      const z = p.chrome.querySelector(".zoom");
      if (z) z.remove();
      renderTileChrome(p, seg);
      return;
    }
    delete p.el.dataset.tile;
    seg("pub", paneRef(p.pub, p.id));
    // The user's flag, immediately after the handle and before anything the
    // terminal reports. It is the one field in this row nobody but the user put
    // there, and it is the reason they are looking at this pane rather than
    // another. It survives copy mode as well, for the same reason: a "come back
    // to this" that vanishes while you are selecting the thing you came back for
    // is a reminder that hides exactly when it is being acted on.
    //
    // Unlike the sidebar's marks this one carries the note inline — the header
    // has the width, and this is the pane you are actually looking at, so the
    // note is worth reading without a hover. The CSS truncates it.
    const pflag = flagOf(p.info);
    if (pflag) {
      const fs = seg("pflag " + (FLAG_BY_KIND.has(pflag.kind) ? "fk-" + pflag.kind : "fk-custom"),
        flagGlyph(pflag) + (pflag.note ? " " + pflag.note : ""));
      if (fs) {
        fs.title = flagTitle(pflag) + " — click to change or clear";
        // stopPropagation on the mousedown so the header's own press handler
        // (focus + swap drag) does not start a drag out from under the menu.
        fs.addEventListener("mousedown", (e) => e.stopPropagation());
        fs.addEventListener("click", (e) => {
          e.stopPropagation();
          openCtx(e.clientX, e.clientY, flagMenuItems(paneFlagTarget(p.id)));
        });
      }
    }
    if (p.cm) {
      seg("mode", "COPY");
      seg("hint", "hjkl/arrows move · v select · r rect · y copy · Esc exit");
    } else {
      // Which machine, before what is on it: the host is the outermost
      // coordinate of the identity, and the path below is only meaningful once
      // you know whose filesystem it names. Drawn only in a multi-host session,
      // and turned red while its host is disconnected — that is the header's
      // whole explanation for a pane that has stopped moving. Copy mode's branch
      // above deliberately omits it: the hints need that room, and the machine
      // is not what you are deciding about while selecting text.
      if (multiHost() && p.info && p.info.host) {
        const hs = seg("host", "@" + hostLabel(p.info.host));
        if (hs && !hostUp(p.info.host)) {
          hs.classList.add("off");
          hs.title = hostLabel(p.info.host) + " is not connected";
        }
      }
      seg("ttl", p.title);
      // Path then branch, reading outside-in: the path says which tree, the
      // branch says where in it — the same order a prompt puts them in, and the
      // order that keeps the two panes-in-sibling-worktrees case legible, since
      // the differing path segment and the branch end up side by side.
      seg("cwd", shortPath(p.cwd));
      branchSeg(p, seg);
      // Agent and state are separate fields now rather than "claude opus 5:idle":
      // the state is the half that changes minute to minute, and as its own span
      // it can carry the same colour the sidebar gives that state. Both hang off
      // the agent — a model without an agent to run it is a leftover, not a
      // fact about the pane.
      if (p.agent) {
        seg("agent", agentLabel(p.agent, p.agentModel));
        // The header names the agent's reasoning effort ("high") where it used
        // to name its state ("working"). The state word was the one field here
        // the sidebar already says — its dot, the tab mark and the workspace
        // badge all carry it — while the effort was only reachable through the
        // hover card. The state is not dropped outright: the effort word keeps
        // the state's colour class, so working/blocked/idle/blank still read
        // at a glance, and the word itself is in the tooltip.
        //
        // An idle agent with a blank conversation keeps the blank colour, and
        // its tooltip says which blank it is ("new" / "cleared").
        const blank = p.agentState === "idle" && p.agentBlank;
        const stWord = blank ? p.agentBlank : p.agentState;
        const es = seg("astate " + stClass(blank ? "blank" : p.agentState), modelEffort(p.agentModel));
        if (es) es.title = "effort " + es.textContent + (stWord ? " — " + stWord : "");
        // How the conversation began and when ("cleared 5m ago"), once it is
        // past its first prompt. Placed through seg so it gets its separator;
        // the age itself is kept current by the agents tick (13-agents.js).
        const ow = blank ? "" : originWord(p.agentOrigin);
        const os = seg("aorigin", ow);
        if (os) fillOrigin(os, ow, p.agentOriginAt);
        promptsSeg(p.id, p.agent, seg);
      }
      if (p.exited !== null) {
        seg("exited", "exited (" + p.exited + ")");
        drawAutoclose(p, add);
      }
    }
    const zoom = p.chrome.querySelector(".zoom");
    if (tabZoomed && p.info && p.info.focused) {
      if (!zoom) {
        const z = document.createElement("span");
        z.className = "zoom"; z.textContent = "ZOOM ⤢"; z.title = "zoomed — click to unzoom";
        z.addEventListener("mousedown", (e) => e.stopPropagation());
        z.addEventListener("click", (e) => { e.stopPropagation(); sendCmd("pane.zoom", { pane: p.id }); });
        p.chrome.insertBefore(z, p.chrome.querySelector(".ctl"));
      }
    } else if (zoom) {
      zoom.remove();
    }
  }

  // branchSeg places the checked-out branch in a header, and returns its span
  // (null outside a repository). Both headers draw it through here, a pane's own
  // (renderChrome) and an agent grid tile's (renderTileChrome, 43-agentgrid.js),
  // so a detached HEAD is the same warning in either.
  //
  // "@a1b2c3d" is gitBranch's spelling for a detached HEAD (see the server's
  // gitbranch.go); the leading @ is the only thing that can't be a branch
  // name's first character in what it sends, so it doubles as the flag.
  function branchSeg(p, seg) {
    const br = seg("branch", p.branch);
    if (br && p.branch[0] === "@") br.classList.add("detached");
    return br;
  }

  // ---- Recent prompts: the header's "prompts ▾" dropdown ----
  //
  //   pane 3 · ~/src/app · main · claude opus 5 · idle · prompts ▾
  //                                                      ┌──────────────────────────┐
  //                                                      │ LAST 3 PROMPTS           │
  //                                                      │ commit and push      2m  │
  //                                                      │ /model opus         14m  │
  //                                                      │ fix the flaky test… 1h   │
  //                                                      └──────────────────────────┘
  //
  // The rows come from pane.prompts, which reads the agent's own history on the
  // server — so they are what the agent actually received, including prompts a
  // plugin sent with pane.send_input, and they are fetched when the menu is
  // opened rather than kept up to date in the background. Nothing is cached
  // here: a prompt sent a second ago must be in the list the next time it is
  // opened, and the read is a local file tail, fast enough to wait for.
  //
  // It is the context menu rather than a bespoke popover because the menu
  // already does everything this needs — positioning clamped to the viewport,
  // dismissal on an outside press, Esc and blur, and closing the hover card —
  // and a row is a one-line preview: the full prompt is the row's tooltip, and
  // a click copies it, which is the thing you do with an old prompt (send it
  // again, or adapt it).
  const PROMPTS_SHOWN = 5;
  const PROMPT_ROW_CHARS = 72;

  // promptsSeg places the control in a pane's header; seg is the caller's, which
  // is what puts the separator in front of it. An agent grid tile's header does
  // not have it: a tile is too narrow for a control beside what tells it apart
  // from the other seven (renderTileChrome, 43-agentgrid.js).
  //
  // It is drawn for every agent rather than only for the agents the server can
  // read, because which agents those are is the server's table (modelResolvers)
  // — an agent it cannot read answers with a note saying so, which is more use
  // than a control that silently isn't there.
  function promptsSeg(id, agent, seg) {
    const ps = seg("prompts", "prompts ▾");
    if (!ps) return;
    ps.title = "recent prompts sent to " + agent;
    // It opens on the press, as a native dropdown does, and not on the click.
    // A working agent retitles itself all the time and each title rebuilds the
    // header; when that falls between press and release, the span that took the
    // press is gone and the browser sends no click at all:
    //
    //   mousedown ──── header rebuilt ──── mouseup      (no click: a dead press)
    //
    // A press is a tenth of a second, so that is one in ten on an agent that
    // retitles every second.
    //
    // As with the flag, the press stops here: the header's own mousedown starts
    // a focus + swap drag, which must not begin under an opening menu. The
    // double-click is held back too, or a quick second press would also mean what
    // it means on the header: rename the pane.
    ps.addEventListener("mousedown", (e) => {
      e.stopPropagation();
      if (e.button === 0) openPromptsMenu(id); // the right button has its own menu
    });
    ps.addEventListener("dblclick", (e) => e.stopPropagation());
  }

  function openPromptsMenu(id) {
    sendCmdAwait("pane.prompts", { pane: id, limit: PROMPTS_SHOWN }, (res) => {
      // The answer is asynchronous, so the control is looked up now rather than
      // held on to from the press. A header is rebuilt whole by every title or
      // state change: a held span is often detached by the time the read is
      // back, and the menu would then not open, for no visible reason. No
      // control to be found means the pane closed, left the screen, or became
      // an agent grid tile, and there is nowhere to open at.
      const p = panes.get(id);
      const anchor = p && p.chromeInfo.querySelector(".prompts");
      if (!anchor) return;
      const r = anchor.getBoundingClientRect();
      openCtx(r.left, r.bottom + 2, promptsMenuItems(res));
    });
  }

  // promptsMenuItems shapes a pane.prompts cmd_result into menu rows. Split
  // out from openPromptsMenu so the shaping is testable without a DOM.
  function promptsMenuItems(res) {
    if (!res || !res.ok) {
      return [{ note: "could not read prompts: " + ((res && res.error) || "no answer") }];
    }
    const data = res.data || {};
    const prompts = data.prompts || [];
    if (!prompts.length) return [{ note: data.note || "no prompts yet" }];
    const now = Date.now();
    const items = [{ head: prompts.length === 1 ? "last prompt" : "last " + prompts.length + " prompts" }];
    for (const pr of prompts) {
      const at = pr.at ? Date.parse(pr.at) : NaN;
      items.push({
        label: promptRowLabel(pr.text),
        // The bare figure, not "2m ago": the column is all ages, and the word
        // repeated down it is noise (the agents rows make the same call).
        hint: isNaN(at) ? "" : fmtAgeNum(now - at),
        title: pr.text + "\n\nclick to copy",
        fn: () => clipWrite(pr.text).then(() => toast("prompt copied"), () => toast("copy failed", { ms: FAIL_TOAST_MS })),
      });
    }
    return items;
  }

  // promptRowLabel folds a prompt onto one row: whitespace runs (newlines
  // included) collapse to a space, so a multi-paragraph prompt previews as its
  // opening words rather than as its first line alone, which for a pasted spec
  // is often a bare heading. Cut at PROMPT_ROW_CHARS, marked with "…".
  function promptRowLabel(text) {
    const one = String(text || "").replace(/\s+/g, " ").trim();
    return one.length > PROMPT_ROW_CHARS ? one.slice(0, PROMPT_ROW_CHARS - 1) + "…" : one;
  }

  // ---- The auto-close countdown on an exited header ----
  //
  //   pane 3 · build · ~/src · exited (0) — close in 7s ✕
  //   pane 9 · zsh · ~/src · exited (0) — sleep in 7s ✕
  //
  // A cleanly exited pane closes itself after a few seconds (panes.autoclose_
  // exited). When it is its workspace's last pane, the countdown ends in the
  // workspace going to sleep instead (Session.RetirePane): it stays in the
  // list under Asleep, and a click wakes it to a fresh shell. The header says
  // which, because "close" over a workspace's only pane reads as "this
  // workspace is about to disappear", which is not what happens. The countdown is the server's — this only DISPLAYS it, from the
  // remaining time pane_exited carried — so what is drawn here is what is
  // actually going to happen, and every window watching agrees.
  //
  // ✕ sends pane.keep rather than clearing a local timer: the countdown being
  // shared is the whole point, so cancelling has to be shared too. The server
  // answers by re-sending pane_exited with no countdown, which is what takes
  // this run off every header.
  // `add` is renderChrome's own span-appender, passed in rather than
  // reimplemented so this run lands in the same info row as every other field.
  function drawAutoclose(p, add) {
    if (!p.autocloseAt) return;
    const s = add("autoclose", autocloseText(p));
    if (p.autocloseSleeps) s.title = "the workspace's last pane: the workspace goes to sleep, and a click wakes it";
    const x = document.createElement("button");
    x.className = "keep";
    x.textContent = "✕";
    x.title = "keep this pane open";
    // The header's own mousedown starts a focus + swap drag; without this the
    // press that cancels a countdown would also try to drag the pane.
    x.addEventListener("mousedown", (e) => e.stopPropagation());
    x.addEventListener("click", (e) => {
      e.stopPropagation(); e.preventDefault();
      keepPane(p.id);
    });
    s.appendChild(x);
  }

  function autocloseText(p) {
    return (p.autocloseSleeps ? "— sleep in " : "— close in ") + Math.max(0, Math.ceil((p.autocloseAt - Date.now()) / 1000)) + "s ";
  }

  // updateAutoclose moves a drawn countdown to the current second in place.
  // The ticker runs twice a second per counting pane, and rebuilding the whole
  // header for it (every span, the flag's listeners, the keep button) was
  // almost all of what an exited pane cost; only the number changes, and only
  // once a second. A header with no countdown drawn yet gets the full render.
  function updateAutoclose(p) {
    const s = p.chromeInfo && p.chromeInfo.querySelector(".autoclose");
    if (!s || !s.firstChild) { renderChrome(p); return; }
    const t = autocloseText(p);
    if (s.firstChild.nodeValue !== t) s.firstChild.nodeValue = t;
  }

  // keepPane cancels a pane's countdown. The local clear is optimistic — the
  // server's re-broadcast is what makes it true — because the click and the
  // round trip are far enough apart to show one more tick, and a countdown
  // that keeps counting after you told it to stop reads as a click that missed.
  function keepPane(id) {
    const p = panes.get(id);
    if (!p || !p.autocloseAt) return;
    p.autocloseAt = 0;
    sendCmd("pane.keep", { pane: id });
    renderChrome(p);
  }

  // One interval for every counting pane rather than a timer each: the ticker
  // exists only to redraw a number once a second, and it stops itself as soon
  // as no pane is counting, so an idle session runs nothing.
  //
  // It also expires deadlines that have passed. The pane_removed that follows
  // the server's close is the real end of the story, but it arrives a network
  // hop later, and "close in 0s" sitting on a header is a countdown that looks
  // stuck.
  // A box rather than a bare `let` so the ticker handle is reachable from a
  // unit test, which lifts these functions out of the bundle one at a time and
  // can bind a const but not a mutable free variable (web/jstest/testutil.mjs).
  const autocloseTick = { timer: null };
  function tickAutoclose() {
    let live = 0;
    const now = Date.now();
    for (const p of panes.values()) {
      if (!p.autocloseAt) continue;
      // Expiry changes the header's shape (the countdown and its button go),
      // so that one takes the full render; a tick only moves the number.
      if (p.autocloseAt <= now) { p.autocloseAt = 0; renderChrome(p); continue; }
      live++;
      updateAutoclose(p);
    }
    if (!live && autocloseTick.timer) { clearInterval(autocloseTick.timer); autocloseTick.timer = null; }
  }

  // startAutoclose is what pane_exited calls with the remaining milliseconds the
  // server reported; 0 (or an absent field) stops the pane counting, which is
  // how a cancel from another window lands here. `sleeps` is what the
  // countdown ends in (autoclose_sleeps). It is only meaningful while
  // counting, so it is cleared with the countdown.
  function startAutoclose(p, ms, sleeps) {
    p.autocloseAt = ms > 0 ? Date.now() + ms : 0;
    p.autocloseSleeps = !!(p.autocloseAt && sleeps);
    if (p.autocloseAt && !autocloseTick.timer) autocloseTick.timer = setInterval(tickAutoclose, 500);
  }
