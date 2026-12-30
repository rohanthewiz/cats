  // ---- Keyboard (D4: structured, never pre-encoded) ----
  function mods(e) {
    return (e.shiftKey ? 1 : 0) | (e.altKey ? 2 : 0) | (e.ctrlKey ? 4 : 0) | (e.metaKey ? 8 : 0);
  }

  // CMD_TO_PANE is the curated set of ⌘ chords cats hands DOWN to a pane
  // instead of leaving them to the browser — the accelerators a terminal
  // app wants and a browser can spare, matched on e.code so a non-QWERTY
  // layout still gets the physical key (same rule as ⌘K / ⌘B above).
  //
  // Chosen by what the browser loses. ⌘W ⌘T ⌘R ⌘N ⌘Q are the window's
  // own and are deliberately absent: swallowing "close the tab" to give a
  // pane a shortcut is a bad trade, and a user who cannot close a tab
  // blames cats, correctly. The set below costs a page that draws its
  // panes into a CANVAS almost nothing — ⌘F's find bar cannot see canvas
  // text, ⌘P would print a screenshot of a terminal, ⌘S would save this
  // page's HTML, ⌘D bookmarks a URL that is already the only one — while
  // on the other side of the wire they are save, find, print-free
  // navigation and duplicate-line in an editor. Note ⌘P also takes ⌘⇧P
  // with it (e.code ignores Shift), which is Firefox's private-window
  // chord; that is the one real cost, and it is paid only while a
  // kitty-protocol pane has focus.
  //
  // Shift is NOT part of the key: the pane receives the modifiers and
  // decides, so ⌘F and ⌘⇧F are one entry here and two chords there.
  //
  // ⌘E was added after the fact, on the same test: Safari and Chrome spend
  // it on "use selection for find", which asks a CANVAS for a text
  // selection it cannot have, so the browser gives up nothing at all —
  // while on the other side it is the editor's recent-files switcher.
  //
  // Confirmed by hand 2026-08-14, and it corrects the test above: in
  // CHROME ⌘E never reaches this page. The chord is a native menu item,
  // resolved before the keydown is dispatched, so there is no event to
  // preventDefault and this set has no say in the matter. The entry stays
  // because the MAC APP — which has no ⌘E menu item, so the chord falls
  // through the responder chain to the WebView — does deliver it, and the
  // mac app is where this is actually used.
  //
  // ⌘E is the ONLY one, and the rest of the set was checked the same day
  // to establish that: ⌘S ⌘P ⌘F ⌘D ⌘G all reach an editor pane in Chrome
  // AND in the mac app. Each of those is a Chrome menu item too (Save
  // Page As, Print, Find, Bookmark, Find Next), so a menu binding is not
  // by itself disqualifying — Chrome dispatches the keydown first and
  // honours preventDefault, which is the same courtesy that lets any web
  // editor claim ⌘S. ⌘E is the exception to that rule, not an example of
  // it. ⌘/ has no menu binding anywhere and was never in doubt.
  //
  // The lesson is narrow, then, but keep it in mind when adding a chord:
  // this set was curated by what the browser LOSES, which is a proxy for
  // the question that actually decides delivery — will the host HAND IT
  // OVER. The proxy holds for every chord here but one. Test a new entry
  // in a real browser rather than reasoning it in; the failure is benign
  // (a chord the host keeps is inert here, never a chord that does the
  // wrong thing) but silent, and silent is how ⌘E sat wrong for a day.
  //
  // ⌘A joined later still, for the editor's select-all, and its cost was
  // checked on the pane side first, since select-all is the one chord a
  // shell user might reach for. A shell loses nothing: a legacy pane fails
  // the kitty gate below and keeps the browser's ⌘A, which on this page
  // never did what it sounds like anyway. The terminal text is canvas
  // pixels, so select-all can only reach the DOM, and with a pane focused
  // that means the empty text sink (42-textsink.js). The only pane that
  // loses the browser's ⌘A is one that asked for the kitty protocol, and
  // that pane now gets super+a, which it can bind or ignore. In the
  // browser, ⌘A lives with ⌘S ⌘P ⌘F under the rule above: a menu item
  // (Edit ▸ Select All) that is dispatched to the page first, the same
  // route that lets web editors claim it. In the MAC APP it is the Edit
  // menu's selectAll:, a nil-target item exactly like the ⌘C / ⌘Z pair
  // that already falls through to the pane (see the tail of onKey). Per
  // the lesson above, confirm it by hand in both hosts.
  //
  // ⌘X joined for the editor's cut (cats-todo's prompt editor cuts a
  // selection on super+x), and it passes ⌘A's test the same way. The
  // browser's cut has nothing to act on with a pane focused: the text is
  // canvas pixels and the DOM focus is the empty text sink, so a shell
  // loses nothing, and a legacy pane fails the kitty gate and keeps the
  // browser's chord anyway. In Chrome it is Edit ▸ Cut, a menu item
  // dispatched to the page first, like ⌘A. In the MAC APP it is the Edit
  // menu's cut:, the same nil-target kind as ⌘A and the ⌘C / ⌘Z pair.
  // It is gated rather than added to the ⌘C / ⌘Z fall-through, because
  // only an app that asked for the kitty protocol has a cut to run. Per
  // the lesson above, confirm it by hand in both hosts.
  //
  // ⌘↑ / ⌘↓ joined for the editor's top / end of file — the macOS
  // document-motion pair, with ⌘⇧↑ / ⌘⇧↓ selecting there (Shift rides in
  // the modifiers like every entry here). They are handed down VERBATIM
  // as super+arrow, unlike ⌘← / ⌘→, which are translated to Home / End
  // for every pane (see that branch in onKey): there is no bare key that
  // means "top of document" to every terminal app, so a legacy pane keeps
  // the browser's ⌘↑ through the kitty gate instead of getting a guess.
  // The browser loses nothing over a kitty pane: its ⌘↑ / ⌘↓ scroll the
  // page, and this page does not scroll — the panes are a fixed canvas
  // grid. Neither is a menu item in Chrome or in the mac app, so both
  // hosts dispatch the keydown to the page (the ⌘E trap does not apply).
  // Per the lesson above, confirm it by hand in both hosts.
  //
  // ⌘L joined for the editor's Go to line (the GoLand keycap), and it is
  // the one entry here that DOES cost the browser something: ⌘L was on
  // the window's-own list above, as "focus the address bar". The trade
  // was made deliberately (2026-10-25) because the cost is narrow — only
  // while a kitty-protocol pane has focus; a shell pane fails the gate
  // and keeps the browser's ⌘L, and clicking the address bar always works
  // — while the editor's alternative keycap (⌘G) was wanted for its git
  // panel. The page cannot tell Chrome from the mac app, so it is handed
  // down in both. In the MAC APP nothing is lost at all: catapp's menus
  // claim no ⌘L (menu_darwin.m), so the chord falls through to the
  // WebView. In Chrome, Open Location is a menu item; whether Chrome
  // offers the keydown to the page first (as for ⌘S ⌘P ⌘F) or resolves it
  // natively (the ⌘E trap) is the by-hand check this needs.
  //
  // ⌘O joined for the editor's Open file… (a typed path anywhere on disk).
  // It costs the browser File ▸ Open File, and only while a kitty-protocol
  // pane has focus — a shell pane fails the gate and keeps it. That is the
  // same narrow trade ⌘L made, and a cheaper one: opening a local file IN
  // the tab that hosts a terminal is something nobody does on purpose, and
  // the menu item stays a click away. In the MAC APP nothing is lost:
  // catapp's menus claim no ⌘O (menu_darwin.m), so the chord falls through
  // to the WebView. In Chrome, Open File is a menu item, so ⌘O is in the
  // same doubt as ⌘L — offered to the page first like ⌘S, or resolved
  // natively like ⌘E. Per the lesson above, confirm it by hand in both
  // hosts; if Chrome keeps it, it gets ⌘E's † in the help row.
  //
  // ⌘F and ⌘G are the two entries another part can claim first: ⌘F opens the
  // find bar over a coding agent, which asks for the kitty protocol but binds
  // nothing to the chord, and ⌘G steps through matches while that bar is open
  // (findKey, 23-find.js). An app (ced, cats-todo) still gets both.
  //
  // Every entry here is listed in the help overlay's "sent to an editor
  // pane" row (32-help.js); cmdhelp.test.mjs fails when one is missing, so
  // a chord added here must be added there too.
  const CMD_TO_PANE = new Set(["KeyS", "KeyP", "KeyE", "KeyF", "KeyD", "KeyG", "KeyA", "KeyX", "KeyL", "KeyO", "Slash", "ArrowUp", "ArrowDown"]);

  // cmdGoesToPane answers "does the focused pane want this ⌘ chord?" —
  // and the answer is no unless that pane ASKED for the kitty keyboard
  // protocol. That gate is what keeps this from being a regression for
  // shells: a legacy pane cannot receive a super chord at all (the input
  // encoder emits no bytes for one, same as Ghostty), so forwarding it
  // there would eat the user's browser shortcut and send nothing in its
  // place. An app that turned the protocol on is an app with its own
  // keymap, which is exactly who this is for.
  // focusedPaneKitty is that gate on its own, split out because ⌘[ / ⌘]
  // ask the same question without belonging in the set above: those two
  // are not handed down as typed, they are TRANSLATED, so they need the
  // gate and not the set. See the bracket branch in onKey.
  function focusedPaneKitty() {
    const id = focusedPaneId();
    if (id === null) return false;
    const p = panes.get(id);
    return !!(p && p.modes && p.modes.kitty);
  }

  // ⌘⇧← / ⌘⇧→ (select to line start / end) are the second way in, and they
  // are tested here rather than listed in CMD_TO_PANE on purpose. The bare
  // ⌘← / ⌘→ never get this far — onKey translates them to Home / End for
  // every pane — and that branch skips Shift, so before this the Shift
  // chords fell to the browser and an editor never saw them. The fix is
  // the ⌘↑ / ⌘⇧↑ rule: hand them down VERBATIM (super+shift+arrow, mods 9)
  // to a kitty-protocol pane, whose editor reads that as "extend to the
  // end of the line". Not translated to ⇧Home / ⇧End, because a legacy
  // shell would print the unbound CSI 1;2H as junk; a legacy pane keeps
  // the browser's chord via the same kitty gate as everything else.
  // The test is Shift-only (no Alt, no Ctrl) so ⌘⌥← / ⌘⌥→, Chrome's
  // previous / next tab, stay with the browser — putting the arrows in
  // the set would have swept those down too, and would have put them in
  // the help row's "sent to an editor pane" list, where the bare ⌘← / ⌘→
  // (a Home / End for EVERY pane) would read wrong.
  function cmdGoesToPane(e) {
    const shiftLineArrow = e.shiftKey && !e.altKey && !e.ctrlKey &&
      (e.code === "ArrowLeft" || e.code === "ArrowRight");
    return (CMD_TO_PANE.has(e.code) || shiftLineArrow) && focusedPaneKitty();
  }

  // composedCodes are the physical keys (e.code) whose current keydown went to
  // a host composition instead of the pane; onKey swallows their keyup.
  const composedCodes = new Set();

  // zoomChord reads a keydown as a zoom step: +1 for ⌘+ (⌘= / ⌘⇧+ / numpad
  // +), -1 for ⌘-, 0 for ⌘0, and null for anything else — keyups included,
  // so a held chord steps once per autorepeat keydown and never twice.
  // Matched on e.code so ⌘= and ⌘⇧+ are the same key, numpad included.
  function zoomChord(e) {
    if (e.type !== "keydown" || !e.metaKey || e.ctrlKey) return null;
    switch (e.code) {
      case "Equal": case "NumpadAdd": return 1;
      case "Minus": case "NumpadSubtract": return -1;
      case "Digit0": case "Numpad0": return 0;
    }
    return null;
  }

  function onKey(e) {
    // The chat panel owns the keyboard while focus is inside it: composed
    // text must never reach a PTY, and terminal shortcuts (⌘V paste-to-pane,
    // font sizing) must not fire mid-composition.
    //
    // The zoom chords are the one exception. Without it ⌘+ in the composer
    // would fall to the browser's page zoom, the one zoom cats suppresses
    // everywhere else; with it, ⌘+ while typing in the chat sizes the chat
    // (zoomTarget prefers a focused chat when the pointer is on no column).
    if (chatEl.contains(document.activeElement)) {
      const d = zoomChord(e);
      if (d !== null) { e.preventDefault(); zoomStep(d); }
      return;
    }
    // The way out of a pane that fills the window, and in (43-fill.js). Ahead of
    // everything that can hold the keyboard with such a pane on screen: the find
    // bar, copy mode and the pane itself.
    if (fillKey(e)) return;
    // The find bar: its own keys while it holds the focus, and the chords that
    // open it (23-find.js). Ahead of the composition branch, since a composition
    // in the bar's field is no business of the text sink's.
    if (findKey(e)) return;
    // A key pressed while the host is composing text (an IME picking a
    // candidate, dictation's marked text) belongs to the composition, not to
    // the pane: forwarding it would type the raw key into the PTY AND the
    // preventDefault below would break the composition it was steering. The
    // committed result arrives through the text sink instead (42-textsink.js).
    // keyCode 229 is the legacy spelling of the same fact, still the only
    // signal WebKit gives on the keydown that STARTS a composition.
    //
    // A dead key (⌥e, ⌥u, ⌥` on a US Mac layout; ´ ` ^ ¨ on many European
    // ones) is the same case one step earlier (N-014). Its keydown reports
    // key "Dead", and on hosts that do not route dead keys through the IME it
    // does NOT carry keyCode 229, so it used to reach the preventDefault at
    // the bottom of this function. That cancelled the host's accent
    // composition, and ⌥e then e typed a bare "e". Let through, the host
    // composes into the text sink and the committed "é" arrives as text
    // (flushTextSink), like any other composed character:
    //
    //   ⌥e  keydown key "Dead" ─▶ return, no preventDefault ─▶ composition starts in the sink
    //   e   keydown isComposing ─▶ return                     ─▶ compositionend "é" ─▶ {t:"paste"}
    //   e   keyup (after the composition ended) ─▶ swallowed: its keydown never reached the pane
    //
    // That last line is composedCodes: the keyup of a key whose keydown went
    // to a composition can arrive with isComposing already false (Chrome ends
    // the composition on the keydown), and forwarding it would hand a
    // kitty-protocol app a release for a press it never saw.
    if (e.isComposing || e.keyCode === 229 || e.key === "Dead") {
      if (e.type === "keydown") composedCodes.add(e.code);
      else composedCodes.delete(e.code);
      return;
    }
    if (e.type === "keyup" && composedCodes.delete(e.code)) return;
    // An open dialog/menu/palette owns the keyboard: its own listeners handle
    // Enter/arrows, Escape falls through to here, and nothing reaches the PTY.
    if (uiOpen()) {
      if (e.type === "keydown" && e.key === "Escape") { e.preventDefault(); closeCtx(); closeModal(); }
      return;
    }
    // Copy-mode captures the keyboard entirely — motions/yank, nothing to the PTY.
    if (copyModePane) {
      e.preventDefault();
      if (e.type === "keydown") copyModeKey(copyModePane, e);
      return;
    }
    // ⌘K (mac) / Ctrl+Alt+K opens the command palette / navigator.
    if (e.type === "keydown" && e.code === "KeyK" &&
        ((e.metaKey && !e.ctrlKey) || (e.ctrlKey && e.altKey))) {
      e.preventDefault(); openPalette(); return;
    }
    // ⌘, (mac) / Ctrl+, opens settings — the platform's own "preferences"
    // chord. In the Mac app Cocoa takes ⌘, for the Cats › Settings… menu item
    // before the page sees it, and that item Evals window.catsOpenSettings,
    // so both routes land on the same screen. A desktop browser may keep ⌘,
    // for its own preferences; Ctrl+, and the gear menu still work there.
    if (e.type === "keydown" && e.code === "Comma" && !e.altKey && !e.shiftKey &&
        (e.metaKey !== e.ctrlKey)) {
      e.preventDefault(); openSettings(); return;
    }
    // ⌘B (mac) / Ctrl+Alt+B folds the left column away and back. Same modifier
    // pair as the palette above, so the window-chrome toggles are learned once;
    // matched on e.code so a non-QWERTY layout still gets the physical key.
    if (e.type === "keydown" && e.code === "KeyB" &&
        ((e.metaKey && !e.ctrlKey) || (e.ctrlKey && e.altKey))) {
      e.preventDefault(); toggleSidebar(); return;
    }
    // ⌘J (or Ctrl+Alt+J) turns the agent grid on and off. No pane can want it:
    // it is not in CMD_TO_PANE, so no program has ever been sent it.
    if (e.type === "keydown" && e.code === "KeyJ" && !e.repeat &&
        ((e.metaKey && !e.ctrlKey) || (e.ctrlKey && e.altKey))) {
      e.preventDefault(); toggleAgentGrid(); return;
    }
    // ⌘[ / ⌘] (mac) — Ctrl+Alt+[ / ] elsewhere: cats-level back/forward
    // through this window's focus-location history (nav.back / nav.forward),
    // reaching across panes, tabs and workspaces. The server owns the stack;
    // the page only names the direction. Shift is excluded so ⌘⇧[ / ⌘⇧]
    // (browser tab prev/next) stay with the browser.
    //
    // UNLESS the focused pane asked for the kitty keyboard protocol, in
    // which case the chord is the PANE's. "Go back" is a question about
    // whatever you are reading, and inside an editor the nearer answer is
    // the file position you came from, not the pane you came from — an
    // app with its own keymap is exactly who the CMD_TO_PANE gate exists
    // for. Nothing is lost: cats' own history is still on the mouse's
    // back/forward buttons (below), which are deliberately NOT handed
    // down, so both histories stay reachable without leaving the keyboard
    // ambiguous. A legacy pane keeps the old behaviour whole.
    //
    // Forwarded as SUPER on BOTH spellings (mods 8, not mods(e)) — the
    // ⌘←/⌘→ translation's rule one branch down. The pane is promised one
    // spelling of the chord, so Ctrl+Alt+[ on Linux reaches the binding
    // ⌘[ reaches on a Mac rather than a ctrl+alt chord nothing has bound.
    // That is also why these two are not in CMD_TO_PANE: that set is for
    // chords handed down verbatim, and the tail below sends mods(e).
    if (!e.shiftKey &&
        (e.code === "BracketLeft" || e.code === "BracketRight") &&
        ((e.metaKey && !e.ctrlKey) || (e.ctrlKey && e.altKey))) {
      e.preventDefault();
      if (focusedPaneKitty()) {
        if (e.type === "keydown") clearStaleSelections();
        sendMsg({ t: "key", code: e.code,
                  key: e.code === "BracketLeft" ? "[" : "]", mods: 8,
                  kind: e.type === "keyup" ? "u" : (e.repeat ? "r" : "d") });
        return;
      }
      if (e.type === "keydown") {
        sendCmd(e.code === "BracketLeft" ? "nav.back" : "nav.forward", {});
      }
      return;
    }
    const isV = e.key === "v" || e.key === "V";
    if (e.type === "keydown" && e.metaKey && !e.ctrlKey && isV) { e.preventDefault(); pasteText(); return; }
    // ⌘+ / ⌘- / ⌘0 size the terminal type instead of zooming the browser (page
    // zoom would blur the canvas and leave the grid math on the old cell size)
    // — or, with the pointer over the sidebar or the chat panel, just that
    // column (zoomStep / zoomTarget in 01-bootstrap.js).
    {
      const d = zoomChord(e);
      if (d !== null) { e.preventDefault(); zoomStep(d); return; }
    }
    // ⌘← / ⌘→ — the macOS line-start / line-end convention — delivered to
    // the pane as Home / End. The chord itself cannot be forwarded: on a
    // legacy pane the encoder emits no bytes for a super chord (see
    // CMD_TO_PANE below), so the pane would receive nothing — while
    // Home/End is something every pane can act on: readline and zsh bind
    // them to beginning/end-of-line out of the box, and full-screen apps
    // read them as the motions they already are. The preventDefault
    // matters as much as the translation: without it the browser spends
    // ⌘←/⌘→ on history navigation, which tears down the WebSocket.
    // Shift is excluded so ⌘⇧←/→ are not a phantom ⇧Home a shell never
    // asked for: they fall to cmdGoesToPane below, which hands them down
    // verbatim (select to line start / end) only to a kitty-protocol pane.
    if (!e.shiftKey && e.metaKey && !e.ctrlKey && !e.altKey &&
        (e.code === "ArrowLeft" || e.code === "ArrowRight")) {
      e.preventDefault();
      if (e.type === "keydown") clearStaleSelections();
      const code = e.code === "ArrowLeft" ? "Home" : "End";
      // mods 0, not mods(e): the pane must see a bare Home/End, not
      // super+Home (which a kitty-protocol app would treat as a different,
      // unbound chord).
      sendMsg({ t: "key", code, key: code, mods: 0,
                kind: e.type === "keyup" ? "u" : (e.repeat ? "r" : "d") });
      return;
    }
    // ⌘C and ⌘Z/⌘⇧Z fall through to the pane below: apps speaking the kitty
    // keyboard protocol (editors like rd) receive super+c / super+z and run
    // their own copy/undo; for legacy panes the server's encoder emits
    // nothing, same as Ghostty. cats' own copy paths (drag, copy-mode)
    // already copied by the time ⌘C could be pressed, so nothing here
    // competes with them.
    //
    // Everything else with Meta is decided by CMD_TO_PANE + the focused
    // pane's keyboard mode (see the table above): an editor that asked for
    // the kitty protocol gets its accelerator, a shell does not and keeps
    // the browser's.
    if (e.metaKey && !e.ctrlKey && e.code !== "KeyC" && e.code !== "KeyZ" && !cmdGoesToPane(e)) return;
    if (e.code === "F12") return;         // devtools
    e.preventDefault();
    // Typing to the terminal dismisses a lingering (stale) copy wash.
    if (e.type === "keydown") clearStaleSelections();
    const kind = e.type === "keyup" ? "u" : (e.repeat ? "r" : "d");
    sendMsg({ t: "key", code: e.code, key: e.key, mods: mods(e), kind });
  }
  window.addEventListener("keydown", onKey);
  window.addEventListener("keyup", onKey);

  // The mouse's back/forward buttons (4/5, ev.button 3/4) are cats-level
  // navigation, wherever on the page they are pressed — and they are now
  // the UNCONDITIONAL half of that pair: ⌘[ / ⌘] yield to a kitty-protocol
  // pane (see the bracket branch in onKey), these never do. That is what
  // keeps both histories reachable while an editor holds the keyboard,
  // and it costs nothing to give up, because these buttons could not be
  // handed down even if we wanted to: the wire has no encoding for a
  // button above 2 (wire/up.go's BtnLeft/Middle/Right) and the terminal
  // side would not decode one — an SGR report for X11 button 8 collapses
  // into a plain left click in the decoders that read it.
  //
  // Capture phase + preventDefault on mousedown is what stops the browser
  // from driving its own history instead (which would tear down the
  // WebSocket); the auxclick suppressor covers browsers that navigate on
  // that event. The pane mouse path never sees these buttons (attachMouse
  // drops >2).
  window.addEventListener("mousedown", (ev) => {
    if (ev.button !== 3 && ev.button !== 4) return;
    ev.preventDefault(); ev.stopPropagation();
    sendCmd(ev.button === 3 ? "nav.back" : "nav.forward", {});
  }, true);
  window.addEventListener("auxclick", (ev) => {
    if (ev.button === 3 || ev.button === 4) ev.preventDefault();
  }, true);

