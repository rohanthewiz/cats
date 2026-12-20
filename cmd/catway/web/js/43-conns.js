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
  // The dialog also pairs devices and manages the grants they hold, which
  // used to mean `catctl pair` / `catctl device-grants` in a terminal. catway
  // answers those three commands itself, outside the §7 table
  // (cmd/catway/connsdialog.go; pair.go has the reasoning for letting the
  // browser reach them at all).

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
  //   name    — the paired name of the device grant that opened it, else what
  //             the client calls itself, else its role when it said nothing
  //             (older pages send no label)
  //   detail  — where it is, what it is looking at, and how long it has been
  //             there, in that order of usefulness (fillDetail wraps it
  //             between these segments when the row is too narrow)
  // wsNameOf, now and grantOf are passed in so the function stays pure for
  // jstest. grantOf maps a grant id to its entry in the paired-devices list,
  // or null when the list is not loaded or no longer has it.
  //
  // Why the grant's name wins over the client's label: a phone's label is
  // "cats-mobile · Android", while the paired-devices list just below calls
  // the same phone "Zfold", so the dialog read as one device too many
  // (N-093). The grant id is the server's (wire.ClientView.Grant, read off
  // the credential), not the client's claim, so it is safe to name the row
  // by it. The label is kept, moved to the front of the detail line, since
  // it still says which app is connected. Until the list loads, the label
  // is the name, as before.
  function connDescribe(v, selfId, wsNameOf, now, grantOf) {
    const self = !!(selfId && v.conn === selfId);
    const grant = (v.grant && grantOf && grantOf(v.grant)) || null;
    const label = v.client || (v.viewer ? "viewer" : "window");
    const name = grant ? grantName(grant) : label;
    const where = v.local ? "this machine" : (v.addr || "address unknown");
    const parts = grant && v.client ? [v.client, where] : [where];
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
    return { self, name, detail: parts.join(" · "), tags, grant };
  }

  // liveGrantIds is the set of device grants with a connection open now, per
  // the census: the paired-devices list marks those rows "connected now", the
  // other half of tying a phone's two rows together.
  function liveGrantIds(views) {
    const ids = new Set();
    for (const v of views || []) if (v.grant) ids.add(v.grant);
    return ids;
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

  // connRow builds one row of the Connections section. grantOf resolves the census's
  // grant id (connDescribe), and actFor, given the resolved grant, returns
  // the row's action button (revoke…) or null, so a connected phone can be
  // cut off from its own row and not only from its paired-devices entry.
  function connRow(v, grantOf, actFor) {
    const d = connDescribe(v, connSelfId, wsName, Date.now(), grantOf);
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
    const l2 = document.createElement("div"); l2.className = "l2"; fillDetail(l2, d.detail);
    main.appendChild(l1); main.appendChild(l2);
    row.appendChild(main);
    const act = d.grant && actFor ? actFor(d.grant) : null;
    if (act) row.appendChild(act);
    return row;
  }

  // fillDetail writes a row's second line ("a · b · c", from connDescribe or
  // grantDetail) as one nowrap span per segment, joined by separators that
  // can break only after their dot. The line then wraps between segments and
  // never inside one:
  //
  //   cats-mobile · Android · 192.168.2.22 · following cats ·
  //   for 25m
  //
  // It used to be a single ellipsized line, which cut the last segment to a
  // stub ("following cats · for …") that said nothing: a phone row's label
  // and address leave a 560px dialog a few characters short, and a revoke…
  // button takes more. Dropping whole segments to fit would hide them
  // instead, so the row grows a line only when it has to. The text is the
  // same string as before (textContent is unchanged but for the NBSP), so
  // the pure helpers and their tests keep returning plain strings.
  function fillDetail(el, text) {
    el.textContent = "";
    String(text || "").split(" · ").forEach((seg, i) => {
      // NBSP before the dot, a plain space after: the only break opportunity
      // is after "·", so a wrapped line ends on the separator and the next
      // line starts on a word, never on a dangling dot.
      if (i) el.appendChild(document.createTextNode("\u00a0· "));
      const s = document.createElement("span"); s.className = "seg"; s.textContent = seg;
      el.appendChild(s);
    });
  }

  // ---- Paired devices and pairing: pure helpers (jstest: conns.test.mjs) ----

  // grantName is how a device grant is called in the list: the operator's
  // label when one was given at pairing, else the name the device reported
  // when it redeemed ("cats app on Android"), else its id.
  function grantName(g) {
    return g.label || g.device || g.id;
  }

  // grantDetail is the grant row's second line. The device's own name is
  // repeated only when a label took the first line, and "never used" is said
  // plainly — a grant nobody has presented is the usual leftover of a phone
  // that forgot this desk while it could not reach it. live (the grant has a
  // connection open now) says "in use now" in place of the last-use age:
  // last_used is stamped when a socket opens, so for a phone connected an
  // hour it would read "used 1h ago" while the phone is plainly in use.
  function grantDetail(g, now, live) {
    const parts = [];
    if (g.label && g.device) parts.push(g.device);
    if (g.created) parts.push("paired " + fmtAge(now - g.created * 1000));
    if (live) parts.push("in use now");
    else parts.push(g.last_used ? "used " + fmtAge(now - g.last_used * 1000) : "never used");
    parts.push(g.id);
    return parts.join(" · ");
  }

  // pairCountdown is the time left on a pairing code as m:ss, or "" once it
  // has expired. Whole seconds, rounded up, so the display reaches 0:01 and
  // then "expired" rather than sitting on 0:00 for a second.
  function pairCountdown(expiresAt, now) {
    const left = Math.ceil((expiresAt * 1000 - now) / 1000);
    if (left <= 0) return "";
    const m = Math.floor(left / 60), sec = left % 60;
    return m + ":" + (sec < 10 ? "0" : "") + sec;
  }

  // newGrantSince finds the grant a pairing produced: the first one in list
  // whose id was not in the set taken when the code was minted. Redemption
  // has no event of its own, so the dialog polls the list while a code is
  // showing and this is the test. null while nothing new has appeared.
  function newGrantSince(beforeIds, list) {
    for (const g of list || []) if (!beforeIds.has(g.id)) return g;
    return null;
  }

  // grantGone reports whether grant g (the one this dialog's code made) is
  // no longer in a loaded list: revoked here, by catctl, or by the device's
  // own Forget. The "✓ paired: <name>" outcome is then retracted, since it
  // would name a device that can no longer connect. No list (a failed fetch)
  // proves nothing, so it is not "gone".
  function grantGone(g, list) {
    if (!g || !list) return false;
    return !list.some((x) => x.id === g.id);
  }

  // grantsShape is what decides whether the paired-devices list must be
  // rebuilt: which grants exist, in what order, and the names on their first
  // line. last_used and the ages are left out on purpose. They change on
  // nearly every poll (a phone's every request stamps last_used), and the
  // dialog updates that line in place instead (refreshGrantAges), because
  // rebuilding the rows every two seconds would replace a "revoke…" button
  // between the press and the release of a click and swallow the click.
  // "" for no list (not loaded, or refused).
  function grantsShape(list) {
    if (!list) return "";
    return JSON.stringify(list.map((g) => [g.id, g.label || "", g.device || ""]));
  }

  // ---- The dialog ----
  //
  // Two sections, because "connected" and "paired" are two different states
  // of what is often the same phone: a paired phone that is open is listed in
  // both, which read as one device too many. So the census is the dialog's
  // main body and the pairing half sits below it behind a fold, shut each
  // time the dialog opens. A connected phone still carries its revoke… on its
  // connection row, so the common "cut that device off" needs no unfolding.
  //
  //   ┌ connections  2 ──────────────────────────────┐  header = the Connections
  //   │   Cats.app [this window] [primary]           │  section, census rows
  //   │   Zfold [viewing only] …          [revoke…]  │  (connRow); not foldable
  //   ├ ▶ pairing  1 ────────────────────────────────┤  fold bar; the chip counts
  //   │   (folded: nothing below the bar)            │  paired devices
  //   ├──────────────────────────────────────────────┤
  //   │                                     [close]  │
  //   └──────────────────────────────────────────────┘
  //
  //   unfolded, the pairing section holds:
  //   ├ ▼ pairing  1 ────────────────────────────────┤
  //   │   Zfold · cats app on Android …   [revoke…]  │  device.grants rows
  //   │   [name (optional)]     [pair a new device]  │  mints a code
  //   │ ┌──────┐ cats://pair?…   [copy link]         │  pairing panel, only
  //   │ │ QR   │ expires in 4:31 · single use        │  while a code is out
  //   │ └──────┘ waiting for the device…             │
  //   │   A pairing code is single-use …             │  footnote
  //
  // The two lists move on different clocks. Connections come from the census
  // the server pushes (connsPaint, on every `clients` message); grants have
  // no push, so they are fetched when the dialog opens, after every action,
  // and every GRANTS_POLL_MS for as long as the dialog stays open.
  //
  // The poll runs for the dialog's whole life, not only while a pairing code
  // is out, because most changes to the list do not start in this dialog: a
  // `catctl revoke-device-grant`, a revoke in another window's dialog, a
  // phone's own Forget (POST /device/v1/unpair), a code from `catctl pair`
  // being redeemed. Before, any of those left the dialog showing a grant
  // that no longer existed (or missing one that did) until it was reopened.
  //
  // A poll rather than a server push: grant changes have no event today, and
  // adding one means a new wire down-message that every client (cats-mobile's
  // exhaustive down-type switch among them) must learn, for a list that costs
  // the server one in-memory read to answer. The poll pauses while the page
  // is hidden, and never stacks: a tick is skipped while the last is unanswered.

  const GRANTS_POLL_MS = 2000; // how stale the list can get; also how quickly "paired ✓" appears after a scan
  const GRANTS_STALE_MS = 10000; // an unanswered poll older than this no longer holds the next one back
  const REVOKE_ARM_MS = 4000;  // how long "confirm revoke" waits for the second click

  function openConnsDialog() {
    let listEl, cntEl, grantsCntEl, grantsEl, pairEl, nameEl, pairBtn;
    // The pairing section's fold. Shut on every open rather than remembered:
    // the dialog is mostly opened to see who is connected, and a remembered
    // "open" would bring the duplicate-looking phone row straight back. The
    // section is hidden, not left unbuilt, so the grants poll keeps running
    // behind the fold; connection rows are named from that list.
    let pairOpen = false, pairBarEl, pairSecEl;
    // Grant state: null = not loaded yet; grantsErr is the server's refusal
    // (auth off with no LAN listener, or no grant store), shown in place of
    // the list because it also explains why pairing will not work.
    let grants = null, grantsErr = "";
    // Pairing state: the minted code (browserPairResult) while one is out,
    // the ids that existed when it was minted, and the grant it became.
    let pair = null, pairErr = "", beforeIds = new Set(), paired = null;
    // awaitingPair is true from a mint until the code is redeemed, expires or
    // is replaced: only then does a grant new to the list count as "the one
    // this code made" (newGrantSince). Outside that window a new grant is
    // just another device (paired by catctl, say) and is only listed.
    let awaitingPair = false, tickTimer = null;
    // The dialog-lifetime grants poll. grantsSeq numbers every device.grants
    // request and grantsApplied is the newest one painted: each request is
    // answered on its own goroutine server-side (handleCredentialCmd), so
    // replies can arrive out of order, and a poll sent just before a revoke
    // must not repaint the revoked row after the post-revoke fetch removed it.
    let grantsTimer = null, grantsSeq = 0, grantsApplied = 0, grantsInFlight = false, grantsSentAt = 0;
    // The grant whose revoke button is armed, and the timer that disarms it.
    let armedId = "", armTimer = null;
    // liveKey is the census's set of connected grant ids as painted, sorted
    // and joined: paint repaints the grant rows' "connected now" marks only
    // when it changes, not on every census.
    let liveKey = "";
    const liveGrants = () => liveGrantIds((connsLive && clientsMsg && clientsMsg.views) || []);
    // grantOf resolves a census grant id against the loaded list (connDescribe).
    const grantOf = (id) => (grants || []).find((g) => g.id === id) || null;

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
      for (const v of mine.concat(rest)) listEl.appendChild(connRow(v, grantOf, revokeBtn));
      syncLive();
    };

    // syncLive repaints the paired-devices rows when the set of connected
    // grants moved (a phone connected or dropped), so "connected now"
    // follows the census without waiting for the next grants poll.
    const syncLive = () => {
      const key = [...liveGrants()].sort().join(",");
      if (key === liveKey) return;
      liveKey = key;
      if (grantsEl) paintGrants();
    };

    // repaintAll redraws both lists: the arming of a revoke button shows on
    // the device's connection row as well as its grant row.
    const repaintAll = () => { paintGrants(); paint(); };

    const paintGrants = () => {
      grantsCntEl.textContent = grants ? String(grants.length) : "";
      grantsEl.textContent = "";
      const empty = (text, cls) => {
        const e = document.createElement("div"); e.className = cls || "empty"; e.textContent = text;
        grantsEl.appendChild(e);
      };
      if (grantsErr) { empty(grantsErr, "empty warn"); return; }
      if (!grants) { empty("loading…"); return; }
      if (!grants.length) { empty("no paired devices — pair one below"); return; }
      const live = liveGrants();
      for (const g of grants) grantsEl.appendChild(grantRow(g, live.has(g.id)));
    };

    const grantRow = (g, live) => {
      const row = document.createElement("div");
      row.className = "row conn grant" + (paired && paired.id === g.id ? " fresh" : "");
      row.dataset.grant = g.id; // refreshGrantAges finds the row by this
      const glyph = document.createElement("span"); glyph.className = "cav"; glyph.textContent = "▯";
      row.appendChild(glyph);
      const main = document.createElement("div"); main.className = "main";
      const l1 = document.createElement("div"); l1.className = "l1";
      const nm = document.createElement("span"); nm.className = "nm"; nm.textContent = grantName(g);
      l1.appendChild(nm);
      if (live) {
        const tag = document.createElement("span"); tag.className = "tag"; tag.textContent = "connected now";
        l1.appendChild(tag);
      }
      const l2 = document.createElement("div"); l2.className = "l2";
      fillDetail(l2, grantDetail(g, Date.now(), live));
      main.appendChild(l1); main.appendChild(l2);
      row.appendChild(main);
      row.appendChild(revokeBtn(g));
      return row;
    };

    // revokeBtn is a grant's revoke button, on its paired-devices row and on
    // the row of any connection it has open.
    const revokeBtn = (g) => {
      // Revoking cuts a device off until it pairs again, so it takes two
      // clicks: the first arms the button (red, "confirm revoke"), the second
      // within REVOKE_ARM_MS fires. Inline rather than a confirm dialog
      // because one overlay at a time is the modal rule, and a second dialog
      // would close this one. The "…" says a confirmation comes first.
      const armed = armedId === g.id;
      const btn = document.createElement("button");
      btn.className = "gact" + (armed ? " armed" : "");
      btn.textContent = armed ? "confirm revoke" : "revoke…";
      btn.title = armed ? "click again to revoke; the device must pair again afterwards"
                        : "revoke this device's access (asks to confirm)";
      btn.addEventListener("click", () => {
        if (!armed) {
          armedId = g.id;
          clearTimeout(armTimer);
          armTimer = setTimeout(() => { armedId = ""; repaintAll(); }, REVOKE_ARM_MS);
          repaintAll();
          return;
        }
        armedId = ""; clearTimeout(armTimer);
        btn.disabled = true;
        sendCmdAwait("device.revoke", { id: g.id }, (res) => {
          if (!res.ok) toast("revoke failed: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS });
          else toast("revoked " + grantName(g) + " — it must pair again to reconnect");
          loadGrants();
        });
      });
      return btn;
    };

    // refreshGrantAges rewrites each row's second line from the current list
    // without rebuilding the row, so the button in it (and a click on it in
    // progress) survives. Used when a poll changed nothing but last_used and
    // the clock (grantsShape's reason).
    const refreshGrantAges = () => {
      const now = Date.now(), live = liveGrants();
      for (const g of grants || []) {
        const row = grantsEl.querySelector('.grant[data-grant="' + CSS.escape(g.id) + '"] .l2');
        if (row) fillDetail(row, grantDetail(g, now, live.has(g.id)));
      }
    };

    // loadGrants fetches the list and repaints it: in full when its shape
    // changed (a grant came or went, an error appeared or cleared), else only
    // the ages. A reply older than one already painted is dropped (grantsSeq).
    // Every fresh list then goes to onGrantList, which spots a redemption of
    // this dialog's pairing code.
    const loadGrants = () => {
      const seq = ++grantsSeq;
      grantsInFlight = true; grantsSentAt = Date.now();
      sendCmdAwait("device.grants", {}, (res) => {
        if (seq === grantsSeq) grantsInFlight = false;
        if (modalEl == null || connsPaint !== paint) return; // dialog closed meanwhile
        if (seq < grantsApplied) return;                     // overtaken by a newer reply
        grantsApplied = seq;
        const wasShape = grantsShape(grants), wasErr = grantsErr;
        if (!res.ok) { grantsErr = res.error || "device grants unavailable"; grants = null; }
        else { grantsErr = ""; grants = (res.data && res.data.grants) || []; }
        // A new shape also renames connection rows: a grant that just loaded
        // (or was relabelled, or left) changes what connDescribe calls them.
        if (grantsErr !== wasErr || grantsShape(grants) !== wasShape || grants == null) repaintAll();
        else refreshGrantAges();
        if (grants) onGrantList(grants);
        // The grant this dialog's code made has been revoked: drop the whole
        // pairing panel, not only the "✓ paired" line. The code it showed is
        // already spent, so the panel has nothing left to offer, and "pair a
        // new device" brings it back with a fresh code.
        if (grantGone(paired, grants)) {
          paired = null; pair = null;
          paintPair();
        }
      });
    };

    // onGrantList closes the pairing loop: while this dialog's code is out,
    // the first grant missing from the baseline taken at the mint is the
    // device that just redeemed it.
    const onGrantList = (list) => {
      if (!awaitingPair) return;
      const g = newGrantSince(beforeIds, list);
      if (!g) return;
      paired = g;
      stopPairTimers();
      paintPair(); paintGrants();
    };

    // pollGrants is the GRANTS_POLL_MS tick. A hidden page skips it (nobody
    // is reading the list; the next visible tick catches up), and so does a
    // tick whose predecessor is still unanswered, so a slow server never
    // gets a queue of identical requests. "Unanswered" expires after
    // GRANTS_STALE_MS: a request that went out just before the socket dropped
    // is never answered (its callback simply never runs), and without the
    // limit that one lost reply would stop the poll for good.
    const pollGrants = () => {
      if (document.hidden) return;
      if (grantsInFlight && Date.now() - grantsSentAt < GRANTS_STALE_MS) return;
      loadGrants();
    };

    // stopPairTimers ends the pairing code's countdown and redemption watch.
    // The grants poll itself keeps running; it belongs to the dialog.
    const stopPairTimers = () => {
      awaitingPair = false;
      clearInterval(tickTimer); tickTimer = null;
    };

    const paintPair = () => {
      pairEl.textContent = "";
      pairEl.hidden = !(pair || pairErr);
      if (pairErr) {
        const e = document.createElement("div"); e.className = "empty warn"; e.textContent = pairErr;
        pairEl.appendChild(e);
        return;
      }
      if (!pair) return;
      const left = pairCountdown(pair.expires_at, Date.now());
      // The code is drawn only while it can still be redeemed. A spent or
      // expired code left on screen invites a second scan that can only
      // fail, so once it is either, the panel keeps just the outcome.
      if (pair.qr && left && !paired) pairEl.appendChild(qrSVG(pair.qr));
      const info = document.createElement("div"); info.className = "pinfo";
      const status = document.createElement("div"); status.className = "pstat";
      if (paired) {
        status.classList.add("ok");
        status.textContent = "✓ paired: " + grantName(paired);
      } else if (!left) {
        status.classList.add("warn");
        status.textContent = "code expired — pair again for a new one";
      } else {
        status.textContent = "waiting for the device… scan in the cats app (pair screen › Scan QR code) or with the phone's camera";
      }
      info.appendChild(status);
      if (!paired) {
        const link = document.createElement("div"); link.className = "plink"; link.textContent = pair.uri;
        info.appendChild(link);
        const meta = document.createElement("div"); meta.className = "pmeta";
        meta.textContent = pair.url + " · " + (left ? "expires in " + left : "expired") + " · single use";
        info.appendChild(meta);
        const copy = document.createElement("button"); copy.className = "gact"; copy.textContent = "copy link";
        copy.addEventListener("click", () => {
          Promise.resolve(clipWrite(pair.uri))
            .then(() => toast("pairing link copied"))
            .catch((err) => toast("copy failed: " + ((err && err.name) || err), { ms: FAIL_TOAST_MS }));
        });
        info.appendChild(copy);
      }
      pairEl.appendChild(info);
    };

    // startPairing mints a code and puts it on screen. Labelled from the name
    // field when it holds anything (the grant's label, as `catctl pair device
    // <label>` would set it). A second press while a code is out mints a
    // fresh one; the old token simply expires unused.
    const startPairing = () => {
      const label = nameEl.value.trim();
      pairBtn.disabled = true;
      stopPairTimers();
      sendCmdAwait("pair", label ? { label } : {}, (res) => {
        pairBtn.disabled = false;
        if (modalEl == null || connsPaint !== paint) return;
        paired = null;
        if (!res.ok) { pair = null; pairErr = res.error || "pairing failed"; paintPair(); return; }
        pairErr = "";
        pair = res.data;
        // The ids that exist NOW are the baseline the poll compares against.
        // Taken from the freshest list available; a grant redeemed before the
        // first poll still shows up, because it is not in this set.
        beforeIds = new Set((grants || []).map((g) => g.id));
        paintPair();
        tickTimer = setInterval(() => {
          paintPair();
          if (!pairCountdown(pair.expires_at, Date.now())) stopPairTimers();
        }, 1000);
        // Redemption is spotted by the dialog's grants poll (onGrantList),
        // which already runs every GRANTS_POLL_MS; this only opens the window
        // in which a new grant counts as this code's.
        awaitingPair = true;
      });
    };

    // setPairOpen folds or unfolds the pairing section. The bar is a real
    // button (focusable, Enter/Space toggle it) with aria-expanded, and its
    // arrow is the sidebar's fold glyph (▶ shut, ▼ open; initSectionFold).
    // Unfolding puts the caret in the name field, since pairing is the only
    // thing to do there that is not already a button on a row.
    const setPairOpen = (open) => {
      pairOpen = open;
      pairSecEl.hidden = !open;
      pairBarEl.classList.toggle("open", open);
      pairBarEl.setAttribute("aria-expanded", open ? "true" : "false");
      pairBarEl.firstChild.textContent = open ? "▼" : "▶";
      pairBarEl.title = open ? "hide pairing" : "show paired devices, and pair a new one";
      if (open) nameEl.focus();
    };

    openOverlay((ov) => {
      const m = document.createElement("div"); m.className = "modal pal conns";
      // The header doubles as the Connections section's heading: a separate
      // "connections" heading under a dialog already titled so would say it
      // twice. Its chip counts the census.
      const h = document.createElement("header"); h.className = "conns-head";
      const title = document.createElement("span"); title.textContent = "connections";
      cntEl = document.createElement("span"); cntEl.className = "cnt";
      h.appendChild(title); h.appendChild(cntEl);
      m.appendChild(h);
      listEl = document.createElement("div"); listEl.className = "list";
      m.appendChild(listEl);

      // The Pairing section: a full-width fold bar styled as a peer of the
      // header above, then everything about grants and codes.
      pairBarEl = document.createElement("button");
      pairBarEl.type = "button"; pairBarEl.className = "pair-head";
      const arrow = document.createElement("span"); arrow.className = "fold";
      const ptitle = document.createElement("span"); ptitle.textContent = "pairing";
      grantsCntEl = document.createElement("span"); grantsCntEl.className = "cnt";
      grantsCntEl.title = "paired devices";
      pairBarEl.appendChild(arrow); pairBarEl.appendChild(ptitle); pairBarEl.appendChild(grantsCntEl);
      pairBarEl.addEventListener("click", () => setPairOpen(!pairOpen));
      m.appendChild(pairBarEl);

      pairSecEl = document.createElement("div"); pairSecEl.className = "pair-sec";
      const sec = (text) => {
        const e = document.createElement("div"); e.className = "csec"; e.textContent = text;
        pairSecEl.appendChild(e);
      };
      sec("paired devices");
      grantsEl = document.createElement("div"); grantsEl.className = "grants";
      pairSecEl.appendChild(grantsEl);
      // The name field and the pair button sit right under the list they add
      // to, and the code they mint opens just below them.
      const ctl = document.createElement("div"); ctl.className = "pctl";
      nameEl = document.createElement("input");
      nameEl.type = "text"; nameEl.className = "pname"; nameEl.placeholder = "name (optional)";
      nameEl.maxLength = 64;
      nameEl.title = "a name for the device in the paired-devices list, e.g. fold";
      nameEl.addEventListener("keydown", (e) => {
        if (e.key === "Enter") { e.preventDefault(); startPairing(); }
      });
      ctl.appendChild(nameEl);
      pairBtn = mkModalBtn("pair a new device", "primary", startPairing);
      ctl.appendChild(pairBtn);
      pairSecEl.appendChild(ctl);
      pairEl = document.createElement("div"); pairEl.className = "pairbox"; pairEl.hidden = true;
      pairSecEl.appendChild(pairEl);
      const note = document.createElement("div"); note.className = "hint conns-note";
      note.textContent = "A pairing code is single-use and lasts five minutes. The device it pairs keeps " +
        "its own access, across restarts, until it is revoked here or the device forgets this desk.";
      pairSecEl.appendChild(note);
      m.appendChild(pairSecEl);

      const btns = document.createElement("div"); btns.className = "btns";
      btns.appendChild(mkModalBtn("close", "", closeModal));
      m.appendChild(btns);
      m.addEventListener("keydown", (e) => {
        e.stopPropagation();
        if (e.key === "Escape") { e.preventDefault(); closeModal(); }
      });
      ov.appendChild(m);
      setPairOpen(false);
    });
    connsPaint = paint;
    grantsTimer = setInterval(pollGrants, GRANTS_POLL_MS);
    // Any close path (button, Escape, backdrop, another overlay replacing this
    // one) runs modalCleanup: the census stops painting into a detached list,
    // and the pairing poll and countdown stop with the dialog.
    modalCleanup = () => {
      connsPaint = null;
      stopPairTimers();
      clearInterval(grantsTimer); grantsTimer = null;
      clearTimeout(armTimer);
    };
    paint();
    paintGrants();
    loadGrants();
  }

  // qrSVG draws a pairing code from the server's path data (browserQR in
  // cmd/catway/connsdialog.go). Built with createElementNS and setAttribute,
  // never innerHTML, so nothing the server sends is parsed as markup.
  //
  // The colours are fixed black on white, not theme vars, and that is the one
  // place this UI hard-codes them on purpose: phone scanners need dark modules
  // on a light ground, and a dark theme's "foreground on background" would
  // invert the code (internal/qr/render.go makes the same call for terminals).
  function qrSVG(q) {
    const NS = "http://www.w3.org/2000/svg";
    const span = q.size + 2 * q.quiet;
    const svg = document.createElementNS(NS, "svg");
    svg.setAttribute("viewBox", -q.quiet + " " + -q.quiet + " " + span + " " + span);
    svg.setAttribute("class", "pqr");
    svg.setAttribute("shape-rendering", "crispEdges");
    svg.setAttribute("role", "img");
    svg.setAttribute("aria-label", "pairing QR code");
    const bg = document.createElementNS(NS, "rect");
    bg.setAttribute("x", -q.quiet); bg.setAttribute("y", -q.quiet);
    bg.setAttribute("width", span); bg.setAttribute("height", span);
    bg.setAttribute("fill", "#fff");
    const path = document.createElementNS(NS, "path");
    path.setAttribute("d", q.path);
    path.setAttribute("fill", "#000");
    svg.appendChild(bg); svg.appendChild(path);
    return svg;
  }

  // mousedown swallowed for #sb-fold's reason: the press must not also start a
  // gesture on whatever is behind the masthead.
  connsBtnEl.addEventListener("mousedown", (e) => e.stopPropagation());
  connsBtnEl.addEventListener("click", (e) => {
    e.stopPropagation(); e.preventDefault();
    openConnsDialog();
  });
  renderConns();
