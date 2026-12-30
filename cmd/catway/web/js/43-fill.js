  // ---- A pane that fills the window (pane.fill) ----
  //
  // Zoom gives a pane its tab. This gives it the window: the sidebar, the tab bar,
  // the chat panel and the pane's own header go, and what is left is the terminal.
  // The server decides that it is on, which pane has it and how big the terminal
  // is (cmd/catway/panefill.go); it arrives as a layout with one pane in it and a
  // fill field, and syncWindowMode (43-agentgrid.js) switches the page over.
  //
  // With the chrome gone nothing on screen belongs to cats any more, and a program
  // can ask for all of this itself. So this part is mostly about the way back,
  // which has to be there whatever the program does:
  //
  //   the chord   ⌘⇧⏎ / Ctrl+Alt+⏎, taken by the page before any pane is offered it
  //   the note    says so when it starts, and is itself a button
  //   the edge    the pointer at the top of the window brings the note back, for
  //               whoever missed it, and for a touch screen, which has no chord
  //
  // ⌘K and ⌘B go on working too, neither being a pane's to take.
  //
  //   ┌─────────────────────────────────────────────────┐
  //   │         ⌘⇧⏎ or Ctrl+Alt+⏎ brings … back         │ ◀─ #fillhint
  //   │ the terminal, edge to edge                      │
  //   │                                                 │
  const fillHintEl = document.getElementById("fillhint");
  const FILL_HINT_MS = 6000;
  let fillHintTimer = null;

  // toggleFill asks for the window to be filled, or given back. id is the pane to
  // fill it with, the focused one when it is left out. As with the agent grid the
  // cells of the mode being switched to go along, so the terminal is resized once.
  function toggleFill(id) {
    const on = !paneFill;
    const area = cellsIn(on ? "filled" : "");
    if (!on) workspaceArea = area;
    const params = { on, cols: area.cols, rows: area.rows };
    if (on && id !== undefined) params.pane = id;
    sendCmdAwait("pane.fill", params, (res) => {
      if (!res.ok) toast(res.error || "the pane could not fill the window", { ms: FAIL_TOAST_MS });
    });
  }

  function fillLabel() { return paneFill ? "stop filling the window" : "fill the window"; }

  // fillKey is onKey's question to this part, and true means the key has been dealt
  // with. The chord is iTerm's for "maximize the pane".
  //
  // The release of Enter is kept from the pane as well, since it never saw the
  // press. Only for Ctrl+Alt: with ⌘ held macOS reports no release at all, and one
  // still being waited for would swallow the next Enter's instead.
  function fillKey(e) {
    if (e.type !== "keydown" || e.code !== "Enter" || e.isComposing || uiOpen()) return false;
    const cmd = e.metaKey && e.shiftKey && !e.ctrlKey && !e.altKey;
    if (!cmd && !(e.ctrlKey && e.altKey && !e.metaKey)) return false;
    e.preventDefault();
    if (!cmd) composedCodes.add(e.code);
    if (!e.repeat) toggleFill();
    return true;
  }

  // fillStarted runs as the page switches over (syncWindowMode).
  function fillStarted() {
    // The chat's composer goes off screen with its panel, and keys typed into a
    // field nobody can see would reach neither it nor the pane.
    if (chatEl.contains(document.activeElement)) document.activeElement.blur();
    // A column hidden from under the pointer reports no pointerleave, and ⌘+ would
    // go on sizing it (zoomTarget).
    zoomHover = "";
    showFillHint();
  }

  function showFillHint() {
    fillHintEl.classList.add("show");
    clearTimeout(fillHintTimer);
    fillHintTimer = setTimeout(() => {
      // Not from under a pointer that is on its way to press it.
      if (fillHintEl.matches(":hover")) showFillHint(); else hideFillHint();
    }, FILL_HINT_MS);
  }
  function hideFillHint() {
    clearTimeout(fillHintTimer);
    fillHintEl.classList.remove("show");
  }

  // atFillEdge: is the pointer at the top edge of the window? A finger is not as
  // exact as a mouse pushed against the edge, so it gets a strip.
  function atFillEdge(e) { return e.clientY < (e.pointerType === "touch" ? 28 : 3); }
  for (const ev of ["pointermove", "pointerdown"]) {
    // Capture: the pane's own mouse handling must not get to decide.
    window.addEventListener(ev, (e) => { if (paneFill && atFillEdge(e)) showFillHint(); }, true);
  }

  // The press is not to take the keyboard from the terminal.
  fillHintEl.addEventListener("mousedown", (e) => e.preventDefault());
  // A click counts only if the press began on the note. A tap at the top edge
  // brings the note up under the finger, and the browser then sends that tap's
  // click to whatever is there by now: without this, touching the first line of
  // the terminal would end the fill on the spot.
  let fillHintPressed = false;
  function fillHintPress(e) { fillHintPressed = fillHintEl.contains(e.target); }
  function fillHintClick() {
    if (!fillHintPressed) return;
    hideFillHint();
    if (paneFill) toggleFill();
  }
  window.addEventListener("pointerdown", fillHintPress, true);
  fillHintEl.addEventListener("click", fillHintClick);
