  // ---- Drag-and-drop upload ----
  //
  // Dropping a file on a pane writes it into that pane's working directory, on
  // that pane's machine. The destination is named by NOT naming it: file.put
  // resolves a relative path against the anchor pane's live cwd on the host the
  // pane runs on, so the browser sends a bare filename and never learns either.
  // A cwd read here would also be the cwd as of the last pane_cwd event, which
  // is a different directory from the one the pane is in now if somebody just
  // cd'd — and the file would land in the wrong place with no way to tell.
  //
  // The chunking is the same loop `catctl cp` runs, for the same reason (see
  // internal/filexfer): every hop to the destination disk is a whole-message
  // transport with a ceiling.
  const UPLOAD_CHUNK = 1 << 20;   // filexfer.MaxChunk; a larger chunk is refused
  const UPLOAD_TIMEOUT_MS = 60000; // one chunk, not one transfer

  // hasFiles distinguishes a file dragged in from the desktop from every
  // in-app drag (pane swaps, sidebar reordering), which carry no Files type and
  // must not light up a drop target that would try to upload them.
  function hasFiles(ev) {
    const dt = ev.dataTransfer;
    return !!dt && Array.prototype.indexOf.call(dt.types || [], "Files") >= 0;
  }

  function attachDrop(p) {
    // dragenter/dragleave fire for every child element the pointer crosses, so
    // a plain add/remove pair would flicker the highlight off the moment the
    // cursor moved from the canvas onto the chrome. Counting depth is the
    // standard fix and the only reliable one.
    let depth = 0;
    const clear = () => { depth = 0; p.el.classList.remove("filedrop"); };
    p.el.addEventListener("dragenter", (ev) => {
      if (!hasFiles(ev)) return;
      ev.preventDefault();
      if (depth++ === 0) p.el.classList.add("filedrop");
    });
    p.el.addEventListener("dragover", (ev) => {
      if (!hasFiles(ev)) return;
      ev.preventDefault();                  // without this the drop never fires
      ev.dataTransfer.dropEffect = "copy";
    });
    p.el.addEventListener("dragleave", () => { if (depth > 0 && --depth === 0) clear(); });
    p.el.addEventListener("drop", (ev) => {
      if (!hasFiles(ev)) return;
      ev.preventDefault();                  // else the browser navigates to the file
      clear();
      for (const f of ev.dataTransfer.files) uploadFile(p, f);
    });
  }

  // uploadFile sends one dropped file to the pane's cwd, a chunk at a time.
  //
  // Nothing is overwritten. A name already taken on the far side comes back as
  // a refusal from file.put and is shown as one — the alternative is a silent
  // replacement of somebody's file on a machine the person dropping may not
  // even be looking at.
  async function uploadFile(p, file) {
    // A basename, never a path. Browsers hand over the leaf name for a plain
    // file but a RELATIVE path for a directory drop, and a path here would
    // write outside the pane's cwd — including upward, given "..". Dotfiles
    // keep their dot: ".bashrc" is a name, while "." and ".." are not.
    let name = (file.name || "file").split(/[\\/]/).pop();
    if (!name || name === "." || name === "..") name = "file";
    const total = file.size;
    let offset = 0;
    try {
      do {
        const buf = new Uint8Array(await file.slice(offset, offset + UPLOAD_CHUNK).arrayBuffer());
        const more = offset + buf.length < total;
        await putChunk(p.id, name, buf, offset, more);
        offset += buf.length;
      } while (offset < total);
      toast(name + " → " + (p.pub || "pane " + p.id) + " (" + fmtBytes(total) + ")");
    } catch (err) {
      // The offset is in the message because a failed transfer leaves a
      // .name.cats-part fragment on the far side, and knowing how far it got is
      // the difference between "retry" and "go and look".
      toast("upload of " + name + " failed at " + fmtBytes(offset) + ": " + err.message, { ms: FAIL_TOAST_MS });
    }
  }

  // putChunk is one file.put as a promise. The timeout is per chunk rather than
  // per transfer, and it exists because a dropped WebSocket resolves no
  // callback at all: without it a broken link would leave the upload hanging
  // with no toast either way.
  function putChunk(pane, path, bytes, offset, more) {
    return new Promise((resolve, reject) => {
      let done = false;
      const timer = setTimeout(() => {
        if (done) return;
        done = true;
        reject(new Error("timed out"));
      }, UPLOAD_TIMEOUT_MS);
      sendCmdAwait("file.put", { pane, path, offset, more, data: b64encodeBytes(bytes) }, (msg) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        if (msg.ok) resolve(msg.data);
        else reject(new Error(msg.error || "refused"));
      });
    });
  }

  // b64encodeBytes renders a byte array as base64, which is how Go decodes a
  // []byte field. Chunked through String.fromCharCode because spreading a
  // megabyte of bytes into one call overflows the argument stack.
  function b64encodeBytes(bytes) {
    let s = "";
    const step = 0x8000;
    for (let i = 0; i < bytes.length; i += step) {
      s += String.fromCharCode.apply(null, bytes.subarray(i, i + step));
    }
    return btoa(s);
  }

  function fmtBytes(n) {
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KB";
    return (n / (1024 * 1024)).toFixed(1) + " MB";
  }

  function attachMouse(p) {
    p.canvas.addEventListener("mousedown", (ev) => {
      if (copyModePane) exitCopyMode(); // a mouse drag supersedes keyboard copy-mode
      stopHunt(p); // the user's own hand on the view ends a search's scrolling
      if (!focusPane(p)) return;
      // The scrollbar strip owns left-drags whenever it is drawn.
      if (ev.button === 0 && hasScrollbar(p)) {
        // The strip is drawn in grid space (drawScrollbar), so compare there.
        if (userX(p, ev.clientX) >= p.W * cellW - SB_W - 2) {
          ev.preventDefault();
          beginScrollDrag(p, ev);
          return;
        }
      }
      // ⌘-click (Ctrl-click off a Mac) on a link follows it, and that click
      // goes nowhere else. Checked BEFORE the mouse-capture branch on purpose:
      // in vim, htop or Claude Code a click belongs to the app, and the
      // modifier is how the user says "this one is for the terminal" — the
      // same deal iTerm2 and Ghostty make. Followed on the press rather than
      // the release: nothing was started (no p.sel, no p.pressed), so the
      // window mouseup below finds nothing to finish and the app never sees
      // a stray button-up. With no link under the pointer the click falls
      // through and behaves as it would without the modifier.
      //
      // A file-path candidate the disk has already said is NOT a file (the
      // hover's stat came back) is no link at all, so that click falls through
      // too. One whose verdict is still out depends on who owns the mouse:
      //
      //   pane's program captures the mouse (ced, vim, htop)
      //     → only a CONFIRMED file is taken. ⌘-click is that program's
      //       gesture too (ced: go to definition), and code is full of
      //       path-shaped tokens ("filepath.Join") that are not files. The
      //       hover has stat'ed by the time a person aims and clicks, so a
      //       real file still opens; an unconfirmed token goes to the app.
      //   nobody captures it (a shell, an agent's output)
      //     → taken. The click means "open this", and openFileLink reports
      //       it if the disk says it is not a file.
      if (ev.button === 0 && linkModHeld(ev)) {
        const [x, y] = cellOf(p, ev);
        let link = linkAt(p, x, y);
        if (link && link.file) {
          const verdict = fileStatVerdict(p, link.file.path);
          if (verdict === "other" || (verdict !== "file" && p.modes.mouse)) link = null;
        }
        if (link) {
          ev.preventDefault();
          setLinkHover(p, null);
          if (link.file) openFileLink(p, link.file);
          else followLink(p, link.url);
          return;
        }
      }
      if (!p.modes.mouse) {
        // No capture: left-drag originates a browser-local selection (§7 read);
        // Alt makes it a rectangular block. A plain click (no drag) is resolved on
        // mouseup — hyperlink follow, per α.
        // Middle/right press starts nothing here, but it is still swallowed:
        // left to the browser it begins a native selection of the canvas
        // element (the whole pane flashes blue) before contextmenu fires.
        // Cancelling mousedown does not cancel contextmenu, so the pane menu
        // still opens.
        ev.preventDefault();
        if (ev.button !== 0) return;
        const [x, y] = cellOf(p, ev);
        p.sel = { anchor: { x, y }, cursor: { x, y }, rect: ev.altKey, moved: false };
        scheduleDraw(p);
        return;
      }
      if (ev.button > 2) return;
      ev.preventDefault();
      p.pressed = ev.button;
      sendMouse(p, "d", ev.button, ev);
    });
    p.canvas.addEventListener("mousemove", (ev) => {
      trackLinkHover(p, ev);
      // A copied drag keeps its wash on screen (p.sel.done) until a keystroke
      // clears it — but it is finished, so the pointer must not go on extending
      // it. Requiring the button still be held also covers a mouseup we missed.
      if (p.sel && !p.sel.done && (ev.buttons & 1)) {
        const [x, y] = cellOf(p, ev);
        if (x === p.sel.cursor.x && y === p.sel.cursor.y) return; // one update per cell
        p.sel.cursor = { x, y };
        if (x !== p.sel.anchor.x || y !== p.sel.anchor.y) p.sel.moved = true;
        scheduleDraw(p);
        return;
      }
      if (!p.modes.mouse) return;
      const key = cellOf(p, ev).join(":");
      if (key === p.lastCell) return; // one report per cell
      p.lastCell = key;
      sendMouse(p, "m", p.pressed >= 0 ? p.pressed : 3, ev);
    });
    p.canvas.addEventListener("wheel", (ev) => {
      ev.preventDefault();
      stopHunt(p);
      // Ctrl+wheel scales the terminal type — ⌘+ / ⌘- on a wheel — instead
      // of reaching the pane or the browser's page zoom (which preventDefault
      // above already declines: the listener is non-passive for exactly this).
      // Ctrl alone, so a ⌘- or Alt-modified wheel still scrolls; a trackpad
      // pinch arrives as a ctrl-modified wheel too, so it zooms as well.
      if (ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        const step = fontWheelStep(p, ev.deltaY, ev.deltaMode === 1 ? cellH : 1);
        if (step) zoomFont(step);
        return;
      }
      // Horizontal wheel (a trackpad's sideways swipe, a tilt wheel, or
      // macOS's Shift+wheel, which WebKit delivers as deltaX with deltaY 0).
      // The DOMINANT axis decides rather than sending both: a vertical
      // trackpad swipe leaks a few pixels of deltaX on nearly every event,
      // and forwarding that would jog the child's view sideways while the
      // user only meant to scroll down. Only a mouse-reporting child hears
      // it — the server encodes dx as wheel buttons 6/7 (SGR 66/67); the
      // alternate-scroll arrows and catway's own scrollback have no
      // horizontal axis, so there it is simply consumed.
      if (Math.abs(ev.deltaX) > Math.abs(ev.deltaY)) {
        const cols = ev.deltaMode === 1 ? Math.round(ev.deltaX)
          : Math.sign(ev.deltaX) * Math.max(1, Math.round(Math.abs(ev.deltaX) / (cellW * (p.gs || 1))));
        if (cols && p.modes.mouse) sendMouse(p, "w", 3, ev, cols, 0);
        return;
      }
      const lines = ev.deltaMode === 1 ? Math.round(ev.deltaY)
        : Math.sign(ev.deltaY) * Math.max(1, Math.round(Math.abs(ev.deltaY) / (cellH * (p.gs || 1))));
      if (!lines) return;
      if (p.modes.mouse || p.modes.alt) sendMouse(p, "w", 3, ev, 0, lines);
      else {
        if (p.sel) { p.sel = null; scheduleDraw(p); } // scrolling invalidates the fixed-viewport wash
        sendCmd("scroll", { pane: p.id, delta: lines });
      }
    }, { passive: false });
    p.canvas.addEventListener("mouseleave", () => {
      if (linkHover.p === p) linkHover.p = null;
      setLinkHover(p, null);
    });
    // Right-click: mouse-capturing apps get the encoded button; otherwise the
    // pane menu (with paste on top) replaces the browser's default menu.
    p.canvas.addEventListener("contextmenu", (ev) => {
      ev.preventDefault();
      if (!p.modes.mouse) openCtx(ev.clientX, ev.clientY, paneMenuItems(p.id, true));
    });
  }

  // ---- ⌘-hover link affordance ----
  //
  // While the link modifier is held over a link, the pointer becomes a hand
  // and the link is underlined (drawLinkHover), so the user can see what a
  // ⌘-click would open — and, for a URL wrapped across rows, that all of it
  // was found — before committing to it.
  //
  // The modifier can change without the mouse moving (press ⌘ over a URL
  // and nothing should have to wiggle), so the last pointer position over a
  // pane is remembered here and replayed when ⌘/Ctrl goes down or up.
  //
  // The modifier state is remembered with it for the one replay that has no
  // key event of its own: a file path's stat answering (fileStatSettled),
  // which re-runs the hover with whatever was held when the pointer last moved.
  const linkHover = { p: null, x: 0, y: 0, metaKey: false, ctrlKey: false };

  // trackLinkHover recomputes the hovered link from a pointer (or replayed)
  // event. Suppressed while the left button is down: that is a drag selection
  // in progress, and a hand cursor over it would be noise.
  //
  // A file path is underlined only once its pane's machine has said it is a
  // file (verifiedFileLink): the underline is a promise about what the click
  // will do, and "sync.Mutex" or "e.g." looking path-shaped is not one.
  function trackLinkHover(p, ev) {
    linkHover.p = p; linkHover.x = ev.clientX; linkHover.y = ev.clientY;
    linkHover.metaKey = !!ev.metaKey; linkHover.ctrlKey = !!ev.ctrlKey;
    let link = null;
    if (linkModHeld(ev) && !(ev.buttons & 1)) {
      const [x, y] = cellOf(p, ev);
      link = linkAt(p, x, y);
      if (link && link.file) link = verifiedFileLink(p, link);
    }
    setLinkHover(p, link);
  }

  // setLinkHover swaps the pane's hovered link, repainting only on a change —
  // trackLinkHover runs on every mousemove, and a full redraw per pixel of
  // pointer travel would be wasted work for an unchanged span.
  function setLinkHover(p, link) {
    const prev = p.hoverLink || null;
    if (prev === link) return;
    if (prev && link && prev.a === link.a && prev.b === link.b && prev.url === link.url) return;
    p.hoverLink = link;
    if (p.canvas) p.canvas.style.cursor = link ? "pointer" : "";
    scheduleDraw(p);
  }

  // The modifier going down or up over a pane replays the last pointer
  // position with the new modifier state. Only the bare modifier key: a ⌘C
  // must not flicker the hover. The pane is re-looked-up because applyLayout
  // rebuilds panes on a tab switch and a remembered one may be gone.
  function onLinkModKey(ev) {
    if (ev.key !== "Meta" && ev.key !== "Control") return;
    const p = linkHover.p;
    if (!p || panes.get(p.id) !== p) { linkHover.p = null; return; }
    trackLinkHover(p, { clientX: linkHover.x, clientY: linkHover.y, buttons: 0,
      metaKey: ev.metaKey, ctrlKey: ev.ctrlKey });
  }
  window.addEventListener("keydown", onLinkModKey, true);
  window.addEventListener("keyup", onLinkModKey, true);

  // ---- File paths: is it a file, and open it ----
  //
  // A path printed in a pane names a file on the PANE's machine, relative to
  // the PANE's cwd — "tuple/tuple.go" from an agent working in ~/projs/bytdb
  // means ~/projs/bytdb/tuple/tuple.go, on whichever box that agent runs.
  // file.stat answers exactly that question: it resolves a relative path
  // against the anchor pane's live cwd on the anchor's own host, and returns
  // the absolute path. So one command both verifies the candidate (hover)
  // and turns it into something the editor can open from any directory
  // (click), and nothing here has to know where the pane is.
  //
  //   ⌘-hover "x.go:12" ─▶ file.stat {path:"x.go", pane} ─▶ file? underline
  //   ⌘-click           ─▶ (same verdict) ─▶ pane.open_file {abs, line, col}
  //                                         └─▶ pane.focus the editor
  //
  // Verdicts are cached per pane and path for a few seconds, because a hover
  // re-asks on every cell the pointer crosses and the answer does not change
  // that fast. Short, because it CAN change: a cd moves the base, a build
  // creates the file. The cache is cleared wholesale when it grows past its
  // cap — it only ever holds what one person pointed at with ⌘ held.
  const FILE_STAT_TTL_MS = 5000;
  const FILE_STAT_MAX = 256;
  const fileStats = new Map(); // pane id + "\u0000" + path → entry (fileStatEntry)

  // fileStatEntry returns the cache entry for path in pane p, starting a
  // file.stat when there is none or it has gone stale. An entry is
  //   { t, state: "pending" | "file" | "other", path, err, waiters }
  // where path is the RESOLVED absolute path once state is "file", err says
  // why for "other", and waiters are called once when a pending stat settles.
  function fileStatEntry(p, path) {
    const key = p.id + "\u0000" + path;
    const now = Date.now();
    const have = fileStats.get(key);
    if (have && now - have.t < FILE_STAT_TTL_MS) return have;
    if (fileStats.size >= FILE_STAT_MAX) fileStats.clear();
    const ent = { t: now, state: "pending", path: "", err: "", waiters: [] };
    fileStats.set(key, ent);
    sendCmdAwait("file.stat", { path, pane: p.id }, (msg) => {
      ent.t = Date.now();
      if (msg.ok && msg.data && !msg.data.dir) {
        ent.state = "file";
        ent.path = msg.data.path || path;
      } else {
        ent.state = "other";
        ent.err = msg.ok ? "is a directory" : (msg.error || "not found");
      }
      fileStatSettled(p, ent);
    });
    return ent;
  }

  // fileStatSettled runs a settled entry's waiters (a click that came in
  // before the verdict) and re-runs the hover, so a path the pointer is
  // still resting on gets its underline without the mouse having to move.
  function fileStatSettled(p, ent) {
    const ws = ent.waiters;
    ent.waiters = [];
    for (const w of ws) w(ent);
    if (linkHover.p === p && panes.get(p.id) === p) {
      trackLinkHover(p, { clientX: linkHover.x, clientY: linkHover.y, buttons: 0,
        metaKey: linkHover.metaKey, ctrlKey: linkHover.ctrlKey });
    }
  }

  // fileStatVerdict is the cached state for a path without starting a stat:
  // "file", "other", or "" when nothing fresh is known. The click uses it to
  // decide synchronously whether a ⌘-click is a link at all.
  function fileStatVerdict(p, path) {
    const e = fileStats.get(p.id + "\u0000" + path);
    return e && Date.now() - e.t < FILE_STAT_TTL_MS && e.state !== "pending" ? e.state : "";
  }

  // verifiedFileLink is the hover's filter: the link when its path is known
  // to be a file, null otherwise (the stat it may have just started will
  // replay the hover when it answers).
  function verifiedFileLink(p, link) {
    return fileStatEntry(p, link.file.path).state === "file" ? link : null;
  }

  // openFileLink opens a clicked path once its verdict is in — at once when
  // the hover already stat'ed it, after the stat otherwise. Not a file is a
  // toast that names the path and the pane's own answer ("no such file or
  // directory"), since the usual cause is a path relative to some other
  // directory than the pane's, and the message is how the user finds that out.
  function openFileLink(p, file) {
    const go = (ent) => {
      if (ent.state !== "file") {
        toast(file.path + ": " + (ent.err || "not a file"), { ms: FAIL_TOAST_MS });
        return;
      }
      openInEditor(p, ent.path, file.line, file.col);
    };
    const ent = fileStatEntry(p, file.path);
    if (ent.state === "pending") ent.waiters.push(go);
    else go(ent);
  }

  // openInEditor asks the session's editor to open path at line:col (1-based,
  // 0 for "not given"), anchored at pane p, and then focuses the editor that
  // answered. Shared by ⌘-clicked paths and file:// links (followLink).
  //
  // The focus is the browser's to do, not pane.open_file's: the same command
  // is how an agent or a linter asks for a file, and focus jumping to the
  // editor whenever a script opened something would take the keyboard away
  // mid-sentence. A click is the person saying "take me there". pane.focus
  // reveals a pane in another tab or workspace, so a far editor is followed.
  function openInEditor(p, path, line, col) {
    const params = { path, pane: p.id };
    if (line > 0) params.line = line;
    if (col > 0) params.column = col;
    sendCmdAwait("pane.open_file", params, (msg) => {
      if (!msg.ok) {
        toast("open " + path + ": " + (msg.error || "refused"), { ms: FAIL_TOAST_MS });
        return;
      }
      const res = msg.data || {};
      if (res.pane && res.pane !== p.id) sendCmd("pane.focus", { pane: res.pane });
    });
  }
  // ⌘-Tab away delivers ⌘'s keydown here and its keyup to another app, which
  // would leave the hand cursor stuck on. Losing focus drops the hover.
  window.addEventListener("blur", () => {
    for (const p of panes.values()) if (p.hoverLink) setLinkHover(p, null);
  });

  // Release is watched on the window, not the canvas: a drag that ends outside
  // the pane still has to finish its selection, and a mouse-capturing app still
  // has to see the button go up.
  //
  // One listener for all panes, iterating the live map. Per-pane registration
  // leaked: applyLayout tears every pane down on each tab switch (the layout
  // carries the active tab only) and an element removal does not unregister a
  // window listener, so dead panes kept firing here — and kept their cell grids
  // alive — for the life of the page.
  window.addEventListener("mouseup", (ev) => {
    for (const p of panes.values()) {
      // Without !done, a lingering copied wash would re-read and re-copy itself
      // on the next click made anywhere.
      if (p.sel && !p.sel.done) {
        const sel = p.sel;
        if (sel.moved) {
          finishSelection(p);            // a real drag → read + copy, keep the wash
        } else {
          p.sel = null;                  // a click → follow a hyperlink under it
          scheduleDraw(p);
          const c = p.cells[sel.anchor.y * p.W + sel.anchor.x];
          if (c && c.h && p.links[c.h - 1]) followLink(p, p.links[c.h - 1]);
        }
        continue;
      }
      if (p.pressed < 0 || ev.button !== p.pressed) continue;
      const btn = p.pressed;
      p.pressed = -1;
      if (p.modes.mouse) sendMouse(p, "u", btn, ev);
    }
  });

