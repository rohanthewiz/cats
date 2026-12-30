  // ---- Session ----
  function connect() {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    // Reported to the native launcher's startup window: a socket that never
    // opens, or one that opens and closes in a loop, is the shape of a catway
    // that is up but cannot serve a session. See bootPhase in 01-bootstrap.js.
    bootPhase("ws-connecting", location.host);
    ws = new WebSocket(`${proto}://${location.host}/ws`);
    ws.onopen = () => {
      bootPhase("ws-open");
      // A pane.list still in flight when the socket died never gets its callback,
      // which would leave the single-flight guard latched and freeze the pane
      // dropdowns for the rest of the session. The reconnect's layout re-queries.
      clearTimeout(paneInvWait); paneInvWait = null;
      paneInvBusy = false; paneInvAgain = false;
      // ?ws=<id> is what makes this window a window: the server treats each
      // connection as a view on one workspace, so a second tab opened on
      // "?ws=w2" shows w2 with its own tab, focus and size while this one stays
      // where it is. Omitted (the plain URL) means "whatever the primary window
      // is showing", which is the single-window behaviour. Re-read per connect
      // so a reconnect lands back on the same workspace.
      // features: what this page can apply beyond the base protocol.
      // pane_shift is a pane_diff that scrolls the grid before its cells land
      // (see the pane_diff handler), which is what keeps scrolling output
      // from costing a full frame per tick.
      // A page that had the agent grid up asks for it back, since the server
      // forgets a view with its socket, and so does one that a pane was filling.
      // cols/rows/cell_* are the workspace's either way; the mode's own cells go
      // beside them.
      const area = windowMode() ? cellsIn("") : { cols, rows };
      const [cw, ch] = cellSizeAt(FONT_PX);
      workspaceArea = area;
      sendMsg({ t: "init", v: PV, cols: area.cols, rows: area.rows, dpr,
        cell_w_px: Math.round(cw * dpr), cell_h_px: Math.round(ch * dpr),
        agent_grid: agentGrid ? { cols, rows, pane: focusedPaneId() || 0 } : undefined,
        fill: paneFill ? { cols, rows, pane: focusedPaneId() || 0 } : undefined,
        workspace: urlWorkspace(), features: ["pane_shift"],
        // How the other windows' connections lists name this one (43-conns.js).
        client: myClientLabel() });
      // The server assumes a fresh connection is in front; correct it straight
      // away if this window actually reconnected while in the background.
      if (!winFocused) sendMsg({ t: "focus", focused: false });
      // Plugin update checks ride the connection: the first one waits for the
      // connect burst to settle, then hourly (30-plugins.js). Restarted per
      // open so a reconnect never stacks a second timer chain.
      schedulePluginUpdateChecks();
    };
    ws.onmessage = (ev) => onMessage(JSON.parse(ev.data));
    ws.onclose = () => {
      bootPhase("ws-closed");
      connsDisconnected();
      setStatus("disconnected — retrying…", true);
      setTimeout(connect, 1500);
    };
    ws.onerror = () => ws.close();
  }

  let resizeTimer = null;
  window.addEventListener("resize", () => {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(() => {
      // A window narrowed since the last drag can leave the stored sidebar
      // width past its 60% ceiling. That clamp used to be re-applied here by
      // rewriting the stored width; it now lives in --sidebar-w itself
      // (min(…, 60vw), see sidebarWidthCSS), which the browser re-evaluates
      // on its own — and which hands the column its full width back when the
      // window widens again, where a rewrite would have lost it for good.
      gridSize();
      // Same reason as the fold: the window has already been repainted at its
      // new size, and the panes are still wearing the old one until the server
      // answers. Dragging a window edge is the case where that lasts longest.
      refitLayout();
      sendMsg({ t: "resize", cols, rows });
      // (No status refresh here any more — the window grid size is reported by
      // the pane hover card, which reads cols/rows live when it opens.)
    }, 120);
  });

  // ---- Window focus ----
  // The window's own focus (app-level, not pane-level), tracked for two jobs:
  // the focused pane's cursor hollows out so the eye can tell at a glance the
  // app is in the background (draw), and the state is reported up so pane
  // programs that enabled focus reporting — Claude Code, bubbletea TUIs — stop
  // blinking their own carets while nobody is watching. Without the report,
  // the app-drawn blink keeps arriving as cell updates and no amount of
  // client-side cursor styling can still it.
  function onWinFocus(f) {
    if (f === winFocused) return;
    winFocused = f;
    sendMsg({ t: "focus", focused: f });
    // Restyle the drawn cursor now rather than on the next frame diff — a
    // backgrounded app may not produce one for minutes.
    for (const p of panes.values()) {
      if (p.info && p.info.focused) scheduleDraw(p);
    }
  }
  window.addEventListener("focus", () => onWinFocus(true));
  window.addEventListener("blur", () => onWinFocus(false));

