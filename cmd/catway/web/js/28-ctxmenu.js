  // ---- Context menus (WS8): pane / tab / workspace ----
  //
  // An item is {label, fn, danger?} or {label, sub:[items]} for a submenu — the
  // shape the host pickers need, where one row would otherwise become one row
  // per host and bury the ordinary actions. A submenu is a second menu element
  // built by the same function, so nesting costs nothing and every item type
  // (separators, danger rows) works at any depth. sub may also be a loader
  // function for rows that need a server round trip (see buildCtx).
  //
  // An item may also carry {icon: {text, cls}}: a leading glyph in its own span,
  // so it can take a colour the label does not. The flag menu is what wants it —
  // the colour is half of what a flag mark means, and a menu that teaches only
  // the shape leaves the reader to learn the palette from the sidebar by
  // induction. Everything else omits it and renders exactly as before.
  //
  // Finally, {head: "Workspace"} is an inert section heading. A menu whose rows
  // address two different subjects (the workspace and its worktrees) otherwise
  // has to carry the subject in every label — "new workspace…", "new worktree…"
  // — which is the same word repeated down the column with the verb, the part
  // that actually differs, pushed to the right. Naming the subject once at the
  // top of its group buys the labels back: under a heading, "new…" is not
  // ambiguous.
  //
  // Three optional extras serve menus whose rows are data rather than verbs —
  // the header's recent-prompts list is the first: {title} is the row's
  // tooltip (the full text behind a truncated label), {hint} a muted figure
  // pushed to the row's right edge (an age), and {note: "…"} an inert, muted
  // sentence in place of rows, for a list that came back empty and should say
  // why rather than open as a bare box.
  //
  // And {path: "/abs/dir"} is the line every right-click menu opens on (a click
  // on it copies the absolute path):
  // the directory of the workspace the menu is about, drawn the way a shell
  // prompt draws it ("~/projs/go/x"). See wsPathItems for where it comes from.
  function openCtx(x, y, items) {
    closeCtx();
    // The hover card is the other floating surface over this page, and a menu
    // opens exactly where the pointer already is — so an open menu and a card
    // are two boxes stacked on the same cell, one of them answering a question
    // the press has already moved past. Menus reached by keyboard, and
    // right-clicks on rows with no press teardown of their own, are the ways in
    // that no pointer event would have cleared.
    dropTip();
    ctxEl = buildCtx(x, y, items);
    // Only the root menu dims what is under it; buildCtx recurses for submenus
    // and must not, or opening one would re-dim an already-dimmed dialog.
    setCtxDim(true);
  }

  // buildCtx mounts one menu and returns it. Its child submenu, when one is
  // open, hangs off el._sub so closeCtx can tear the whole chain down — a
  // detached submenu left behind after the parent closes is the one failure
  // mode of hover-opened menus.
  function buildCtx(x, y, items) {
    const m = document.createElement("div");
    m.id = "ctxmenu";
    const closeSub = () => { if (m._sub) { m._sub.remove(); m._sub = null; } };
    for (const it of items) {
      if (it === "-") {
        const s = document.createElement("div"); s.className = "sep"; m.appendChild(s);
        continue;
      }
      // A heading is a label, not a target: no hover, no click, and — unlike an
      // ordinary row — it does not close an open sibling submenu, so sliding the
      // pointer past one on the way out of a submenu leaves that submenu up.
      if (it.head) {
        const h = document.createElement("div");
        h.className = "head"; h.textContent = it.head;
        m.appendChild(h);
        continue;
      }
      if (it.note) {
        const n = document.createElement("div");
        n.className = "note"; n.textContent = it.note;
        m.appendChild(n);
        continue;
      }
      // Not styled as a heading: a heading is uppercased, and a path is case-
      // sensitive data that must read exactly as it is on disk. The tooltip
      // keeps the absolute form, which is what "~" stands in for.
      //
      // A click copies that absolute form to the clipboard. The line already
      // sits in every right-click menu, on the exact directory the menu is
      // about, so making it the copy target answers "what is this path?" and
      // "give me this path" in one place — a separate "copy path" row would
      // repeat the value one line further down. It still binds no mouseenter,
      // so, like a heading, crossing it leaves an open submenu alone; only a
      // deliberate click acts. The copy is the absolute path, never the "~"
      // form, since "~" does not expand in every place it might be pasted
      // (quoted shell args, config files, other apps).
      if (it.path) {
        const pe = document.createElement("div");
        pe.className = "path";
        pe.textContent = shortPath(it.path);
        pe.title = it.path + "\nclick to copy";
        const ph = document.createElement("span");
        ph.className = "hint"; ph.textContent = "copy";
        pe.appendChild(ph);
        const abs = it.path;
        pe.addEventListener("click", () => {
          closeCtx();
          clipWrite(abs).then(
            () => toast("copied " + abs),
            () => toast("clipboard write blocked", { ms: FAIL_TOAST_MS }));
        });
        m.appendChild(pe);
        continue;
      }
      const el = document.createElement("div");
      el.className = "item" + (it.danger ? " danger" : "") + (it.sub ? " sub" : "");
      if (it.icon) {
        const ic = document.createElement("span");
        ic.className = "ctxicon " + (it.icon.cls || "");
        ic.textContent = it.icon.text;
        el.appendChild(ic);
      }
      el.appendChild(document.createTextNode(it.label));
      if (it.title) el.title = it.title;
      if (it.hint) {
        const hn = document.createElement("span");
        hn.className = "hint"; hn.textContent = it.hint;
        el.appendChild(hn);
      }
      if (it.sub) {
        // Hover opens it (and closes any sibling's), which is what a pointer
        // expects; click does the same so a tap reaches it too. The child is
        // placed at the row's right edge and clamped by buildCtx itself.
        //
        // sub may also be a loader, (done) => …, for rows that need a server
        // round trip — the "run plugin…" roster is plugin.list, which the
        // browser deliberately does not cache (a stale list offers argv that no
        // longer resolve). The submenu opens at once on a "loading…" note so
        // the hover has visible effect, and done(items) swaps the real rows in
        // at the same spot. The swap is guarded: by the time the answer lands
        // the pointer may have moved to a sibling row (which closed this
        // submenu and maybe opened another) or the whole menu may be gone, and
        // a late answer must not resurrect a submenu nobody is looking at.
        const open = () => {
          closeSub();
          const r = el.getBoundingClientRect();
          const x = r.right - 2, y = r.top - 4;
          if (typeof it.sub !== "function") {
            m._sub = buildCtx(x, y, it.sub);
            return;
          }
          const pending = buildCtx(x, y, [{ note: "loading…" }]);
          m._sub = pending;
          it.sub((items) => {
            if (!m.isConnected || m._sub !== pending) return;
            pending.remove();
            m._sub = buildCtx(x, y, items && items.length ? items : [{ note: "nothing to show" }]);
          });
        };
        el.addEventListener("mouseenter", open);
        el.addEventListener("click", open);
      } else {
        el.addEventListener("mouseenter", closeSub);
        el.addEventListener("click", () => { closeCtx(); it.fn(); });
      }
      m.appendChild(el);
    }
    document.body.appendChild(m);
    // Clamp into the viewport after measuring.
    const r = m.getBoundingClientRect();
    m.style.left = Math.min(x, window.innerWidth - r.width - 4) + "px";
    m.style.top = Math.min(y, window.innerHeight - r.height - 4) + "px";
    return m;
  }
  window.addEventListener("mousedown", (e) => {
    if (ctxEl && !ctxChainHas(ctxEl, e.target)) closeCtx();
  }, true);
  window.addEventListener("blur", () => closeCtx());

  // ---- The workspace path line ----
  //
  // Every right-click menu opens on the directory of the workspace it is
  // about. The sidebar lists panes and agents from every workspace, so the
  // menu on a row can act in a project other than the one on screen; the path
  // line says which one before any row is chosen. Which workspace is decided
  // by the menu's subject, not by where the click landed:
  //
  //   menu                          path shown
  //   ───────────────────────────   ─────────────────────────────────────────
  //   workspace row                 that workspace
  //   pane (canvas, header,         the pane's OWN workspace, which is not
  //     sidebar dropdown, agents)     always the one this window shows
  //   tab                           this window's (the tab strip is its own)
  //   history row                   the workspace of the pane the command ran in
  //   runbook / host row            this window's — where a run or a new pane
  //                                   would land
  //
  // Menus opened by a left-click on a button (the flag chip, prompts ▾, the
  // plugin, record and boot buttons) are dropdowns rather than context menus
  // and stay as they were: each already sits on the thing it is about.
  //
  // The line and its separator are left out entirely when there is no path to
  // show — a workspace with no identity cwd, or the instant before the first
  // layout — so a menu never opens on an empty row.
  function wsPathItems(wsID) {
    const w = layoutMsg && layoutMsg.workspaces.find((x) => x.id === wsID);
    return w && w.path ? [{ path: w.path }, "-"] : [];
  }

  // paneWsFor names the workspace a pane belongs to, by the fallback chain
  // paneRefFor uses and for the same reason: the layout only carries the
  // panes on screen, so an off-screen pane's workspace has to be read from the
  // agents rollup or the pane inventory. "" when nobody knows the pane yet,
  // which wsPathItems turns into no path line.
  function paneWsFor(id) {
    const p = panes.get(id);
    if (p && p.pub) return wsOf(p.pub);
    const a = agentItems.find((x) => x.pane === id);
    if (a) return a.workspace;
    const pi = paneInv.find((x) => x.pane === id);
    return pi && pi.handle ? wsOf(pi.handle) : "";
  }

  // The sidebar lists panes from every workspace, so this menu also opens on panes
  // that are not on screen. Those get the workspace-resolved actions — split,
  // capture, rename, close — plus a reveal; zoom and copy mode are left out, being
  // scoped to the active tab and to a rendered pane respectively.
  function paneMenuItems(id, onCanvas) {
    const p = panes.get(id);
    const onScreen = !!(p && p.info);
    const items = wsPathItems(paneWsFor(id));
    if (onCanvas) items.push({ label: "paste", fn: pasteText }, "-");
    if (!onScreen) items.push({ label: "reveal pane", fn: () => sendCmd("agent.focus", { pane: id }) }, "-");
    // With the agent grid on there is no split on screen to add to, for a tile or
    // for a sidebar row: the server refuses, so the menu does not offer it.
    if (agentGrid) {
      if (onScreen) items.push({ label: "open in its workspace", fn: () => openTile(id) });
    } else items.push(
      { label: "split left/right", fn: () => sendCmd("pane.split", { pane: id, direction: "h" }) },
      { label: "split top/bottom", fn: () => sendCmd("pane.split", { pane: id, direction: "v" }) },
    );
    // Where the pane lands is a second question, and only worth asking when the
    // session actually spans machines — so it is a submenu rather than two more
    // top-level rows, and it is absent entirely in the single-host case.
    if (multiHost() && !agentGrid) {
      items.push(
        { label: "split left/right on…", sub: hostChoices((h) => sendCmd("pane.split", { pane: id, direction: "h", host: h })) },
        { label: "split top/bottom on…", sub: hostChoices((h) => sendCmd("pane.split", { pane: id, direction: "v", host: h })) },
      );
    }
    // A plugin started beside this pane rather than in a new tab: a companion
    // panel (a todo list feeding the agent here, a git view of its checkout)
    // is only useful while both are on screen. It sits with the splits because
    // that is what it is — a split whose new pane runs the plugin. One row with
    // a loaded submenu rather than a "right"/"below" pair: the roster needs a
    // plugin.list round trip either way, and two rows would add a second
    // always-visible line to a menu that most right-clicks use for paste.
    if (!agentGrid) items.push({ label: "run plugin…", sub: (done) => pluginSplitMenu(id, done) });
    // Zoom under a pane that fills the window would change nothing anyone can see.
    if (onScreen && !agentGrid && !paneFill) items.push({ label: "toggle zoom", fn: () => sendCmd("pane.zoom", { pane: id }) });
    if (onScreen) items.push({ label: fillLabel(), fn: () => toggleFill(id) });
    items.push("-");
    // Not over an app such as ced: its text is its own to search (appHasFind).
    if (onScreen && !appHasFind(p)) items.push({ label: "find…", fn: () => openFind(id) });
    if (onScreen) items.push({ label: "copy mode", fn: () => enterCopyMode(id) });
    items.push({ label: "copy scrollback", fn: () => copyScrollback(id) });
    // Only offered when there is a branch to copy: the header already shows it
    // (or shows nothing, outside a repo), so a row that could only toast "no
    // branch" would be noise. branchCopyText also gates on a live header, which
    // keeps sidebar rows for off-screen panes from copying a stale value.
    if (branchCopyText(id)) items.push({ label: branchCopyLabel(id), fn: () => copyBranch(id) });
    items.push(
      "-",
      { label: "rename pane…", fn: () => renamePane(id) },
      { label: flagRowLabel(paneFlagFor(id)), sub: flagMenuItems(paneFlagTarget(id)) },
      { label: "close pane", danger: true, fn: () => sendCmd("pane.close", { pane: id }) },
    );
    return items;
  }
  function tabMenuItems(t, count) {
    const items = [
      ...wsPathItems(activeWorkspaceID()),
      { label: "new tab", fn: () => sendCmd("tab.create", {}) },
    ];
    if (multiHost()) {
      items.push({ label: "new tab on…", sub: hostChoices((h) => sendCmd("tab.create", { host: h })) });
    }
    items.push({ label: "rename tab…", fn: () => renameTab(t) });
    // Move the tab, with its panes and their live terminals, to another
    // workspace — which is how a tab travels between WINDOWS, a window being a
    // view on one workspace. Offered only when there is somewhere to send it.
    const elsewhere = otherWorkspaces();
    if (elsewhere.length) {
      items.push({ label: "move tab to…", sub: elsewhere.map((w) => ({
        label: w.name + (windowsOnWorkspace(w.id) ? " (open in another window)" : ""),
        fn: () => sendCmd("tab.move_to_workspace", { workspace: w.id, num: t.num }),
      })) });
    }
    // Pin sits right above close because it is close's guard: a pinned tab
    // drops the close row altogether (the server would refuse it anyway), and
    // the "unpin tab" row standing in its place is the way back.
    items.push({ label: t.pinned ? "unpin tab" : "pin tab", fn: () => setTabPinned(t, !t.pinned) });
    if (count > 1 && !t.pinned) items.push({ label: "close tab", danger: true, fn: () => sendCmd("tab.close", { num: t.num }) });
    return items;
  }

  // flagRowLabel names the submenu by what it will do: "flag…" when there is
  // nothing there yet, and the flag itself once there is, so the menu reports the
  // current state without a second row to say so.
  function flagRowLabel(f) {
    return f ? "flag: " + flagGlyph(f) + " " + flagLabel(f) + "…" : "flag…";
  }

  // otherWorkspaces is every workspace except the one this window is showing —
  // the destinations a tab can be moved to.
  function otherWorkspaces() {
    if (!layoutMsg) return [];
    return layoutMsg.workspaces.filter((w) => !w.active);
  }

  // hostChoices turns the roster into submenu rows, one per host, calling fn
  // with the host id. A host that is down is still offered — the pane is created
  // in the model either way and the daemon's reconnect reconciles it, which is
  // the same contract a pane already has when its host drops mid-session — but
  // it is marked, so choosing one is a decision rather than a surprise.
  function hostChoices(fn) {
    return hostItems.map((h) => ({
      label: (h.label || h.id) + (h.connected ? "" : " (offline)"),
      fn: () => fn(h.id),
    }));
  }
  // ---- Flags: one menu, three subjects ----
  //
  // A flag target is everything the menu needs to act without knowing whether it
  // is looking at a workspace or a pane: which command to send, the params that
  // address the subject, a name for the toasts, and whatever flag is on it now
  // (so "edit note…" starts from the current note rather than blank). Building
  // it at the call site rather than passing a bare id is what lets the sidebar,
  // the pane header, the pane toolbar and the palette all share one menu.
  function paneFlagTarget(id) {
    return { cmd: "pane.flag", params: { pane: id }, label: paneRefFor(id), flag: paneFlagFor(id) };
  }
  function wsFlagTarget(w) {
    return { cmd: "workspace.flag", params: { id: w.id }, label: w.name || w.id, flag: flagOf(w) };
  }

  // paneFlagFor finds a pane's current flag wherever this window happens to know
  // it. Three sources, most-live first: the layout (pushed the moment the flag
  // changes, but only for the active tab), then the agents rollup (global, but
  // only agent panes), then the pane.list snapshot (global, one round trip
  // behind). A pane in another workspace running no agent is exactly why the
  // third one is here.
  function paneFlagFor(id) {
    const p = panes.get(id);
    if (p && p.info) { const f = flagOf(p.info); if (f) return f; }
    const a = agentItems.find((x) => x.pane === id);
    if (a) { const f = flagOf(a); if (f) return f; }
    const pi = paneInv.find((x) => x.pane === id);
    return pi ? flagOf(pi) : null;
  }

  // paneRefFor names a pane for a toast, from whichever list knows its handle —
  // the same fallback chain, since a pane the layout does not carry still has a
  // handle in the rollup or the inventory.
  function paneRefFor(id) {
    const p = panes.get(id);
    if (p && p.pub) return paneRef(p.pub, id);
    const a = agentItems.find((x) => x.pane === id);
    if (a) return paneRef(a.pub, id);
    const pi = paneInv.find((x) => x.pane === id);
    return paneRef(pi && pi.handle, id);
  }

  // flagMenuItems is the whole flag vocabulary as a menu: one row per named
  // kind, then the two rows that only make sense once something is flagged.
  //
  // Picking a kind is one click and keeps whatever note is already there — the
  // common motion is "mark this, I'll come back", and making that cost a dialog
  // would mean it doesn't get used.
  //
  // The "note" kind is the exception: a note flag with no note is a sticky note
  // with nothing written on it, so its row opens the full flag dialog (preset to
  // the note kind) instead of flagging blind. That row is also the one way in to
  // the dialog from this menu — it took over from a separate "flag with a
  // note…" row, which asked the same question from a second place. The dialog
  // still offers every kind and the custom glyph, so nothing that row reached is
  // lost. The row keeps the note kind's own icon so it reads as one of the
  // vocabulary, with the ellipsis saying that a dialog follows.
  function flagMenuItems(target) {
    const cur = target.flag;
    const items = FLAG_DEFS.map((d) => {
      const asDialog = d.kind === "note";
      return {
        icon: { text: d.glyph, cls: "fk-" + d.kind },
        label: d.label + (asDialog ? "…" : "") + (cur && cur.kind === d.kind ? "  (current)" : ""),
        fn: asDialog
          ? () => openFlagDialog(target, d.kind)
          : () => sendFlag(target, d.kind, cur ? cur.note : ""),
      };
    });
    // A separator only when something follows it.
    if (cur) {
      items.push("-");
      items.push({ label: "edit note…", fn: () => editFlagNote(target) });
      items.push({ label: "clear flag", fn: () => sendFlag(target, "", "") });
    }
    return items;
  }

  // The workspace menu speaks about two subjects: the workspace this row is, and
  // the git worktrees it can be pointed at. Each gets its own heading, with a
  // separator between the groups, which is what lets the labels drop the subject
  // word and read as a plain list of verbs.
  function wsMenuItems(w) {
    return [
      // Above the first heading rather than under "Workspace": the path names
      // the row the menu was opened on, which is the context for both groups.
      ...wsPathItems(w.id),
      { head: "Workspace" },
      // The rows that address the workspace ITSELF come first — make one, name
      // one, mark one (bare or with a note) — since those are reached most often
      // and are what a reader scans for. Everything below changes its state.
      { label: "new…", fn: newWorkspace },
      { label: "rename…", fn: () => renameWorkspace(w) },
      // Annotating a flag lives inside this submenu, on its "note…" row (see
      // flagMenuItems), rather than as a sibling "flag with a note…" row here.
      { label: flagRowLabel(flagOf(w)), sub: flagMenuItems(wsFlagTarget(w)) },
      // A second window on this workspace, leaving the current one where it is.
      // Two windows on ONE workspace mirror each other; the useful shape is one
      // window per project, which is why this sits on the row rather than on
      // the section heading.
      { label: "open in new window", fn: () => openWindow(w.id) },
      { label: w.locked ? "unlock" : "lock", fn: () => toggleWorkspaceLock(w) },
      // Preferences about the project behind the workspace (its development
      // branch, for now) — one dialog for all of them, so a new setting is a
      // new field there rather than another row here.
      { label: "settings…", fn: () => openWorkspaceSettings(w) },
      // The winding-down rows, in the order they escalate: clean drops idle
      // panes, sleep parks the whole thing, close ends it. Clean is a submenu
      // for the one decision it needs — what to do with idle agents: the plain
      // entry leaves them, the second parks them. Sleep is a single row: it has
      // the same decision, but it already opens a dialog on the way through, so
      // the question is asked there instead of splitting the row in two. A
      // sleeping workspace offers the way back instead.
      ...(w.asleep ? [{ label: "wake", fn: () => wakeWorkspace(w) }] : [
        { label: "clean", sub: [
          { label: "close idle panes", fn: () => cleanWorkspace(w, "leave") },
          { label: "close idle panes, park idle agents", fn: () => cleanWorkspace(w, "park") },
        ] },
        { label: "sleep…", fn: () => sleepWorkspace(w) },
      ]),
      { label: "close…", danger: true, fn: () => confirmCloseWorkspace(w) },
      "-",
      { head: "Worktree" },
      { label: "new…", fn: openNewWorktreeDialog },
      { label: "open…", fn: openWorktreeOpenDialog },
      { label: "delete checkout…", danger: true, fn: () => removeWorktreeFor(w) },
    ];
  }

