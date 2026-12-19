  // ---- Connections: the brand row's "n conns" link and its dialog ----
  //
  // The link sits in the sidebar's masthead, just inboard of the fold button,
  // and counts every live connection to this catway — this window included, so
  // a lone desktop reads "1 conn" and a phone joining makes it "2 conns". The
  // count turns accent-coloured while anyone besides this window is connected,
  // which is the thing worth noticing at a glance.
  //
  // Everything it shows comes from the `clients` census (wire.Clients), which
  // the server pushes on every connect and disconnect, so there is no request
  // to make and nothing to poll:
  //
  //   server ── welcome {conn: 7} ──────────────▶ connSelfId = 7
  //   server ── clients {views: [{conn: 7, …},  ──▶ clientsMsg (36-windows.js)
  //                              {conn: 9, …}]}       └▶ renderConns(): link text,
  //                                                       and the dialog if open
  //
  // The census is one payload broadcast to every connection, so it cannot say
  // "this row is you"; the welcome's conn id is how this window finds itself
  // in it and labels that row "this window".
  //
  // Pairing a new device is deliberately NOT a browser command. Minting a
  // pairing grant is answered only on the owner-only control socket
  // (cmd/catway/pair.go explains why: a stolen session cookie must not be able
  // to buy a permanent credential). So the dialog's button does what the user
  // would do by hand — it opens a tab running `catctl pair`, which talks to the
  // control socket the pane inherits and draws the QR code in the terminal.

  const connsBtnEl = document.getElementById("sb-conns");
  const brandEl = document.getElementById("brand");

  // connSelfId is this connection's census id (wire.Welcome.Conn), 0 until a
  // welcome carries one — an older server never sends it, and then no row is
  // marked as this window rather than the wrong one.
  let connSelfId = 0;

  // connsPaint repaints the open dialog's list, or is null when it is closed.
  // Set by openConnsDialog, cleared by the overlay's cleanup, so a census
  // arriving while the dialog is up updates it in place.
  let connsPaint = null;

  // connsLinkText is the link's label for a census total. Unknown (no census
  // yet, or disconnected) is the bare noun: a count the page cannot vouch for
  // is worse than none.
  function connsLinkText(total) {
    if (!(total > 0)) return "conns";
    return total === 1 ? "1 conn" : total + " conns";
  }

  // connClientLabel is the label this page gives itself in its init message
  // (wire.Init.Client): what the OTHER windows' connections lists call it.
  // Derived from the user agent because that is all a page knows about its
  // host, and only coarsely — browser and platform, never the version, which
  // nobody reading a connections list needs. inApp is the Mac app's WKWebView,
  // whose user agent is Safari's and would otherwise be mislabelled.
  //
  // Order matters in both tests: Edge and Opera carry "Chrome/" too, every
  // Chromium carries "Safari/", and an iPad on iPadOS 13+ claims to be a Mac.
  function connClientLabel(ua, inApp, touch) {
    if (inApp) return "Cats.app";
    ua = ua || "";
    let browser = "browser";
    if (/Edg\//.test(ua)) browser = "Edge";
    else if (/OPR\//.test(ua)) browser = "Opera";
    else if (/Firefox\/|FxiOS\//.test(ua)) browser = "Firefox";
    else if (/Chrome\/|CriOS\//.test(ua)) browser = "Chrome";
    else if (/Safari\//.test(ua)) browser = "Safari";
    let os = "";
    if (/iPhone/.test(ua)) os = "iPhone";
    else if (/iPad/.test(ua) || (/Macintosh/.test(ua) && touch)) os = "iPad";
    else if (/Android/.test(ua)) os = "Android";
    else if (/Macintosh|Mac OS X/.test(ua)) os = "macOS";
    else if (/Windows/.test(ua)) os = "Windows";
    else if (/CrOS/.test(ua)) os = "ChromeOS";
    else if (/Linux/.test(ua)) os = "Linux";
    return os ? browser + " · " + os : browser;
  }

  // myClientLabel is connClientLabel for this page. catsAppSettingsGet is a
  // binding only the Mac app installs (see loadAppSettings), which makes it
  // the cheapest reliable "am I in Cats.app" test.
  function myClientLabel() {
    return connClientLabel(navigator.userAgent,
      typeof window.catsAppSettingsGet === "function",
      (navigator.maxTouchPoints || 0) > 1);
  }

  // connDescribe turns one census entry into the two lines of its row:
  //   name    — what the client calls itself, or its role when it said nothing
  //             (cats-mobile and older pages send no label)
  //   detail  — where it is, what it is looking at, and how long it has been
  //             there, in that order of usefulness
  // wsNameOf and now are passed in so the function stays pure for jstest.
  function connDescribe(v, selfId, wsNameOf, now) {
    const self = !!(selfId && v.conn === selfId);
    const name = v.client || (v.viewer ? "viewer" : "window");
    const where = v.local ? "this machine" : (v.addr || "address unknown");
    const parts = [where];
    if (v.workspace) parts.push((v.viewer ? "following " : "on ") + wsNameOf(v.workspace));
    // A viewer declares no grid (it renders whatever the sizers settled on),
    // so a size for it would be invented.
    if (!v.viewer && v.cols && v.rows) parts.push(v.cols + "×" + v.rows);
    if (v.since) parts.push("for " + fmtAgeNum(now - v.since * 1000));
    const tags = [];
    if (self) tags.push("this window");
    if (v.primary) tags.push("primary");
    if (v.viewer) tags.push("viewing only");
    if (!v.focused && !v.viewer) tags.push("in background");
    return { self, name, detail: parts.join(" · "), tags };
  }

  // connsCensus takes a fresh census (the `clients` message, already stored in
  // clientsMsg by the message switch) as live.
  function connsCensus() {
    connsLive = true;
    renderConns();
  }

  // renderConns brings the link (and the dialog, if open) up to date with the
  // last census. Called on every census and on disconnect.
  function renderConns() {
    const total = connsLive && clientsMsg ? clientsMsg.total : 0;
    connsBtnEl.textContent = connsLinkText(total);
    connsBtnEl.classList.toggle("others", total > 1);
    connsBtnEl.title = total > 1
      ? (total - 1) + " other connection" + (total === 2 ? "" : "s") + " besides this window — click for details or to pair a device"
      : "connections — who is connected, and pairing a new device";
    // The gutter #brand reserves for the out-of-flow buttons has to track the
    // label's real width, which changes with the count ("conns" → "12
    // conns") and with --sb-scale. Measured rather than estimated, so the
    // wordmark's ellipsis always stops exactly short of the link.
    brandEl.style.setProperty("--sb-conns-w", connsBtnEl.offsetWidth + "px");
    if (connsPaint) connsPaint();
  }

  // connsDisconnected stops vouching for the census when the socket drops: the
  // counts in it describe a connection that no longer exists, and the
  // reconnect's welcome + census rebuild both. clientsMsg itself is left alone
  // — the sidebar's "open in another window" marks read it too, and they keep
  // their own behaviour across a reconnect.
  let connsLive = false;
  function connsDisconnected() {
    connSelfId = 0;
    connsLive = false;
    renderConns();
  }

  function connRow(v) {
    const d = connDescribe(v, connSelfId, wsName, Date.now());
    const row = document.createElement("div");
    row.className = "row conn" + (d.self ? " self" : "");
    const glyph = document.createElement("span"); glyph.className = "cav";
    // One glyph per kind of thing, so a list of five reads by shape: this
    // machine, a phone-shaped viewer, or some other networked window.
    glyph.textContent = v.local ? "⌂" : (v.viewer ? "▯" : "◫");
    row.appendChild(glyph);
    const main = document.createElement("div"); main.className = "main";
    const l1 = document.createElement("div"); l1.className = "l1";
    const nm = document.createElement("span"); nm.className = "nm"; nm.textContent = d.name;
    l1.appendChild(nm);
    for (const t of d.tags) {
      const tag = document.createElement("span");
      tag.className = "tag" + (t === "this window" ? " me" : "");
      tag.textContent = t;
      l1.appendChild(tag);
    }
    const l2 = document.createElement("div"); l2.className = "l2"; l2.textContent = d.detail;
    main.appendChild(l1); main.appendChild(l2);
    row.appendChild(main);
    return row;
  }

  function openConnsDialog() {
    let listEl, cntEl;
    const paint = () => {
      const views = (connsLive && clientsMsg && clientsMsg.views) || [];
      cntEl.textContent = String(views.length);
      listEl.textContent = "";
      if (!views.length) {
        const e = document.createElement("div"); e.className = "empty";
        e.textContent = connsLive ? "no connections reported" : "not connected — waiting for the server…";
        listEl.appendChild(e);
        return;
      }
      // This window first, then the server's order (sorted by workspace,
      // primary first). Finding yourself is the first thing a reader does.
      const mine = views.filter((v) => connSelfId && v.conn === connSelfId);
      const rest = views.filter((v) => !(connSelfId && v.conn === connSelfId));
      for (const v of mine.concat(rest)) listEl.appendChild(connRow(v));
    };
    openOverlay((ov) => {
      const m = document.createElement("div"); m.className = "modal pal conns";
      const h = document.createElement("header"); h.className = "conns-head";
      const title = document.createElement("span"); title.textContent = "connections";
      cntEl = document.createElement("span"); cntEl.className = "cnt";
      h.appendChild(title); h.appendChild(cntEl);
      m.appendChild(h);
      listEl = document.createElement("div"); listEl.className = "list"; m.appendChild(listEl);
      const note = document.createElement("div"); note.className = "hint conns-note";
      note.textContent = "Pairing opens a tab running `catctl pair`, which shows a single-use QR code " +
        "for the Cats mobile app. Paired devices are listed and revoked with `catctl device-grants`.";
      m.appendChild(note);
      const btns = document.createElement("div"); btns.className = "btns";
      btns.appendChild(mkModalBtn("close", "", closeModal));
      btns.appendChild(mkModalBtn("pair a new device", "primary", pairNewDevice));
      m.appendChild(btns);
      m.addEventListener("keydown", (e) => {
        e.stopPropagation();
        if (e.key === "Escape") { e.preventDefault(); closeModal(); }
      });
      ov.appendChild(m);
    });
    connsPaint = paint;
    // Any close path (button, Escape, backdrop, another overlay replacing this
    // one) runs modalCleanup, so the census stops painting into a detached list.
    modalCleanup = () => { connsPaint = null; };
    paint();
  }

  // pairNewDevice opens a tab that runs `catctl pair` and keeps the code on
  // screen until the user is done with it. Its button carries no "…": the tab
  // IS the action (the grant is minted as it opens), not a dialog before one.
  //
  // The catctl path comes from plugin.list, which already resolves the binary
  // next to catway for the plugins dialog's install tabs (catctlPath in
  // cmd/catway/plugins.go); a bare "catctl" on PATH is the fallback. The pane
  // inherits CATS_CONTROL_SOCKET like every pane, which is what lets catctl
  // reach the owner-only socket that pairing lives on.
  //
  // The shell wrapper is there because a clean exit would start the exited
  // pane's autoclose countdown (panes.autoclose_exited) and take the QR code
  // away after ten seconds, well inside the five minutes the code is valid.
  // So a successful run waits for Return; a failed one exits non-zero, and a
  // failed run's pane already stays up for its error to be read.
  function pairNewDevice() {
    closeModal();
    const launch = (catctl) => {
      const script = '"$1" pair; s=$?; if [ "$s" -eq 0 ]; then echo; ' +
        'printf "press return to close this tab "; read _; fi; exit "$s"';
      sendCmdAwait("tab.create", { title: "pair a device", command: ["/bin/sh", "-c", script, "sh", catctl] }, (res) => {
        if (!res.ok) toast("pair: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS });
      });
    };
    sendCmdAwait("plugin.list", {}, (res) => {
      launch((res.ok && res.data && res.data.catctl) || "catctl");
    });
  }

  // mousedown swallowed for #sb-fold's reason: the press must not also start a
  // gesture on whatever is behind the masthead.
  connsBtnEl.addEventListener("mousedown", (e) => e.stopPropagation());
  connsBtnEl.addEventListener("click", (e) => {
    e.stopPropagation(); e.preventDefault();
    openConnsDialog();
  });
  renderConns();
