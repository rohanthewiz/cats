  // ---- Agent grid: up to eight running agents, tiled over the pane area ----
  //
  // The server decides which agents are on it, where each tile goes and how big
  // its terminal is (cmd/catway/agentgrid.go). What reaches this page is an
  // ordinary layout message whose panes happen to be the tiles, marked by its
  // agent_grid field, so the panes are placed, painted, typed into and scrolled
  // by the same code as ever. This part holds what is different:
  //
  //   the type size     the grid has its own, so eight terminals stay readable
  //   the frame         a yellow border: this is not the workspace's own content
  //   the headers       workspace · agent · branch, the state as the dot's colour, no path
  //   the toolbar item  on/off, and how many agents have no tile
  //
  // agentGrid (01-bootstrap.js) is the last layout's agent_grid, null when off.
  // It changes only in syncWindowMode, and only when a layout says so: pressing ⌘J
  // asks, and the server's answer is what turns the grid on. That way catctl, a
  // click on a workspace row and the last agent quitting all switch the page over
  // by the one route.

  // ---- What this window is given over to ----
  //
  // The grid is one of two things a layout can hand the whole window to; the other
  // is a single pane (43-fill.js). Both change how many cells the window holds,
  // so the switching between them is one piece of code. windowMode names the mode
  // on screen by the class <body> wears for it, "" being an ordinary workspace.
  const WINDOW_MODES = ["agentgrid", "filled"];
  function windowMode() { return agentGrid ? "agentgrid" : paneFill ? "filled" : ""; }
  function wearMode(mode) {
    for (const m of WINDOW_MODES) document.body.classList.toggle(m, m === mode);
  }

  // cellsIn is the cell grid this window would hold in a mode, on screen or not.
  // How much room the pane area has with its chrome gone, or back, is for the
  // stylesheet to say, so the page puts the mode on, measures and takes it off
  // again. It all happens between two frames and is never painted.
  function cellsIn(mode) {
    wearMode(mode);
    const grid = mode === "agentgrid";
    const area = cellsAt(grid ? gridFontPx : FONT_PX, grid);
    wearMode(windowMode());
    return area;
  }

  // workspaceArea is the ordinary cell grid the server last heard from this
  // window. In the other two modes cols/rows are the mode's own, so this is what
  // tells syncWindowMode whether the window was resized in the meantime and the
  // server needs to hear about it on the way out.
  let workspaceArea = null;

  // toggleAgentGrid asks for the grid to go on or off, and sends the cells of
  // the mode it is switching to along with it. The two modes use different type
  // sizes, and the grid gives up a few pixels to its frame, so the same window is
  // a different number of cells in each; reporting them with a resize after the
  // layout came back would resize every terminal twice per press.
  function toggleAgentGrid() {
    const on = !agentGrid;
    const area = cellsIn(on ? "agentgrid" : "");
    if (!on) workspaceArea = area;
    sendCmdAwait("agents.grid", { on, cols: area.cols, rows: area.rows }, (res) => {
      if (!res.ok) toast(res.error || "the agent grid did not open", { ms: FAIL_TOAST_MS });
    });
  }

  // syncWindowMode takes a layout's word for what the window is given over to,
  // before the layout is applied: placing the panes needs the right cell size. It
  // returns true when that layout was cut for a different number of cells than
  // the window now holds, and the resize that says so has just been sent.
  function syncWindowMode(msg) {
    const was = windowMode();
    agentGrid = msg.agent_grid || null;
    paneFill = msg.fill || null;
    renderGridButton();
    const now = windowMode();
    if (was === now) return false;
    if (copyModePane) exitCopyMode(); // its pane is about to change size, or go
    wearMode(now);
    if (now === "filled") fillStarted(); else hideFillHint();
    // From one mode straight to the other, cols/rows are not the workspace's.
    if (!was) workspaceArea = { cols, rows };
    measure();
    gridSize();
    // What the server laid out against, versus what this window holds. They
    // differ when the mode came on from somewhere that does not know this
    // window's cells (catctl, or the program in the pane), or went off after the
    // window was resized.
    const theirs = agentGrid || paneFill || workspaceArea;
    if (!theirs || (theirs.cols === cols && theirs.rows === rows)) return false;
    sendMsg({ t: "resize", cols, rows });
    return true;
  }

  // setGridFontSize is setFontSize for the grid. The size is remembered by this
  // browser only: it is a fit of eight terminals to this screen, and would be the
  // wrong one to carry to another.
  function setGridFontSize(px) {
    px = Math.min(FONT_MAX, Math.max(GRID_FONT_MIN, Math.round(px)));
    if (px === gridFontPx) return;
    gridFontPx = px;
    try { localStorage.setItem(GRID_FONT_KEY, String(px)); } catch (e) { /* not persisted */ }
    measure();
    gridSize();
    sendMsg({ t: "resize", cols, rows });
    if (layoutMsg) refitLayout();
    toast(`agent grid font ${px}px`);
  }

  // focusPane focuses a pane that is on screen, for the presses that do it on
  // the way to something else. It returns false when the press should go no
  // further: a tile whose workspace is locked can be watched and scrolled but
  // not used, the same refusal its sidebar row gives.
  function focusPane(p) {
    if (!p.info || p.info.focused) return true;
    if (agentGrid && wsLocked(wsOf(p.pub))) {
      toast(wsName(wsOf(p.pub)) + " is locked — unlock it to reach this agent");
      return false;
    }
    sendCmd("pane.focus", { pane: p.id });
    return true;
  }

  // openTile leaves the grid for the agent's own workspace. The server reads
  // zoom that way for a tile: the whole area it can have is its workspace.
  function openTile(id) { sendCmd("pane.zoom", { pane: id }); }

  // renderTileChrome fills a tile's header:
  //
  //   ● cats · claude opus 5 · main · Fix the flaky reaper test
  //   │
  //   └ the state, as a colour: blocked, done, working, idle, blank
  //
  // Which workspace, who, and on what branch. The branch is there because two
  // agents in worktrees of one repository are otherwise the same tile twice.
  //
  // The state has no word of its own. The dot carries its colour, a blocked or
  // finished agent tints the whole header as well (32-agentgrid.css), and the
  // word is in the dot's hover; spelled out, it took a field's width to repeat
  // them. It comes from the agents rollup because that is where "done"
  // (finished, not yet looked at) is known; the pane's own copy of the state
  // only says idle.
  //
  // The path is left to the hover of the workspace name, and the agent's recent
  // prompts to the pane's own header: a tile is a quarter of the window wide,
  // and the title is worth more of it. The title ends the row because it is the
  // field that gives way first, so a retitle moves nothing else.
  // (32-agentgrid.css has the order in which the fields give way.)
  function renderTileChrome(p, seg) {
    const it = agentItems.find((a) => a.pane === p.id);
    const st = it ? markerState(it) : "";
    p.el.dataset.tile = st || "none"; // the header's tint, see 32-agentgrid.css
    const dot = seg("adot " + stClass(st), "●");
    if (dot) dot.title = st === "blank" ? it.blank : st; // which blank: "new" or "cleared"
    const id = wsOf(p.pub);
    const ws = seg("pub", wsName(id) + (wsLocked(id) ? " 🔒" : ""), true);
    // The title is in the hover too: it is the first field a narrow tile drops.
    if (ws) ws.title = [paneRef(p.pub, p.id), shortPath(p.cwd), p.branch, p.title].filter(Boolean).join(" · ");
    const pflag = flagOf(p.info);
    if (pflag) { const f = seg("pflag " + (FLAG_BY_KIND.has(pflag.kind) ? "fk-" + pflag.kind : "fk-custom"), flagGlyph(pflag)); f.title = flagTitle(pflag); }
    if (p.exited !== null && p.exited !== undefined) seg("exited", "exited (" + p.exited + ")");
    else if (it) seg("agent", agentLabel(it.agent, it.model));
    else seg("astate st-unknown", "agent gone"); // held for a moment, or because it is being typed into
    // Drawn whatever became of the agent: the branch is the pane's, not its.
    const br = branchSeg(p, seg);
    if (br) br.title = p.branch; // whole: a narrow tile cuts it short
    seg("ttl", p.title);
  }

  // renderTiles redraws every tile's header, for a rollup that moved a state.
  function renderTiles() {
    if (agentGrid) for (const p of panes.values()) renderChrome(p);
  }

  // renderGridButton shows the mode and, while it is on, the agents that did not
  // get a tile. Red means one of those is waiting on the user, which is the one
  // thing about them that cannot wait for a tile to free up.
  function renderGridButton() {
    const more = agentGrid ? agentGrid.more || 0 : 0;
    gridBtnEl.classList.toggle("on", !!agentGrid);
    gridBtnEl.classList.toggle("blocked", !!(agentGrid && agentGrid.more_blocked));
    gridBtnEl.querySelector(".n").textContent = more ? `+${more} more` : "";
    gridBtnEl.title = (agentGrid ? "close the agent grid" : "agent grid — up to eight running agents at once") +
      " (⌘J / Ctrl+Alt+J)" + (more ? ` — ${nOf(more, "more agent")} without a tile` +
        (agentGrid.more_blocked ? ", at least one of them blocked" : "") + "; the sidebar lists them all" : "");
  }

  gridBtnEl.addEventListener("click", toggleAgentGrid);
