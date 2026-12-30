  // ---- Keyboard help (WS8) ----
  function helpSection(title, rows) {
    const wrap = document.createElement("div");
    const h = document.createElement("h3"); h.textContent = title; wrap.appendChild(h);
    const tbl = document.createElement("table");
    for (const [what, keys] of rows) {
      const tr = document.createElement("tr");
      const td1 = document.createElement("td"); td1.textContent = what;
      const td2 = document.createElement("td");
      for (const k of keys) { const kb = document.createElement("span"); kb.className = "key"; kb.textContent = k; td2.appendChild(kb); }
      tr.appendChild(td1); tr.appendChild(td2); tbl.appendChild(tr);
    }
    wrap.appendChild(tbl);
    return wrap;
  }

  function openHelp() {
    openOverlay((ov) => {
      const m = document.createElement("div"); m.className = "modal help";
      const h = document.createElement("header"); h.textContent = "keyboard & mouse reference"; m.appendChild(h);
      const body = document.createElement("div"); body.className = "body";
      const cols = document.createElement("div"); cols.className = "helpcols";

      const left = document.createElement("div");
      left.appendChild(helpSection("global", [
        ["command palette", ["⌘K", "Ctrl+Alt+K"]],
        ["hide / show the sidebar", ["⌘B", "Ctrl+Alt+B"]],
        // The keyboard pair yields to an editor pane, where it walks that
        // editor's own file history instead; the mouse buttons below never
        // do, so cats' history is always one gesture away.
        ["agent grid: up to eight running agents at once", ["⌘J", "Ctrl+Alt+J"]],
        ["fill the window with the pane, and back", ["⌘⇧⏎", "Ctrl+Alt+⏎"]],
        // Over an app such as ced or cats-todo both spellings are the app's ⌘F.
        ["find in a terminal: its scrollback, or an agent's whole session", ["⌘F", "Ctrl+Alt+F"]],
        ["… older / newer match", ["Enter", "Shift+Enter", "⌘G", "⌘⇧G"]],
        ["back / forward (pane & workspace history)", ["⌘[", "⌘]", "Ctrl+Alt+[ / ]"]],
        ["…over an editor pane, the editor's own back / forward", ["⌘[", "⌘]"]],
        ["paste", ["⌘V", "Ctrl+Shift+V*"]],
        ["bigger / smaller font", ["⌘+", "⌘-"]],
        ["reset font size", ["⌘0"]],
        ["this help", ["⌘K → keyboard shortcuts"]],
        // Not a cats shortcut — a statement about who gets the key, and
        // the only place a user can find out why ⌘S stopped opening the
        // browser's save dialog over an editor pane. ⌘C / ⌘Z lead because
        // they fall through to every pane (onKey's tail); the rest is
        // CMD_TO_PANE (20-keys.js), pinned both ways by cmdhelp.test.mjs,
        // so this row cannot drift from the set again. Keep it ONE line:
        // the test reads it from the source.
        ["sent to an editor pane, not the browser", ["⌘C", "⌘Z", "⌘A", "⌘X", "⌘S", "⌘P", "⌘E†", "⌘F", "⌘D", "⌘G", "⌘L", "⌘O", "⌘/", "⌘↑", "⌘↓"]],
      ]));
      left.appendChild(helpSection("start-path picker (new workspace)", [
        ["move through directories", ["↑", "↓", "Ctrl+n", "Ctrl+p"]],
        ["complete, then list inside it", ["Tab", "click"]],
        ["create in the highlighted one", ["Enter"]],
        ["make a folder that doesn't exist yet", ["type its path, Enter, confirm"]],
        ["clone a repo into the start path", ["from repo: user/repo or a git URL"]],
        ["include dotted directories", ["type a leading ."]],
      ]));
      left.appendChild(helpSection("mouse", [
        ["focus pane", ["click"]],
        ["select + copy text", ["drag"]],
        ["rectangular selection", ["Alt+drag"]],
        ["pane / tab / workspace menu", ["right-click"]],
        ["resize splits", ["drag the border"]],
        ["hide the sidebar", ["drag its gutter to the left edge"]],
        ["show it again", ["click the handle at the left edge"]],
        ["out of a pane that fills the window", ["top edge of the window, click the note"]],
        ["swap panes", ["drag a pane header or sidebar row onto a pane"]],
        // The sidebar's pane lists live under each workspace row (08-panelist.js).
        ["show / hide a workspace's panes", ["▶ at the right of its row"]],
        ["… every workspace's at once", ["Alt+click the ▶"]],
        ["reorder tabs / workspaces", ["drag"]],
        ["rename pane / tab / workspace", ["double-click its title"]],
        ["open an agent-grid tile in its workspace", ["double-click its header", "⤢"]],
        ["scrollback", ["wheel", "drag the scrollbar"]],
        ["bigger / smaller font", ["Ctrl+wheel", "pinch"]],
        // zoomTarget (01-bootstrap.js): the gesture over a side column
        // zooms that column alone, on top of the font size.
        ["zoom just the sidebar / chat", ["⌘+ / ⌘- over it", "Ctrl+wheel over it"]],
        // Unconditional, unlike the ⌘[ / ⌘] twins: an editor pane never
        // takes these, so this is the gesture that always means cats'.
        ["back / forward (pane & workspace history)", ["back / forward buttons"]],
        ["launcher menu", ["⚙ at the right of the tab row"]],
      ]));
      cols.appendChild(left);

      // Copy-mode bindings reflect the active table (config-injected or default).
      const actions = [
        ["move", ["move-left", "move-down", "move-up", "move-right"]],
        ["line start / end", ["line-start", "line-end"]],
        ["top / bottom", ["top", "bottom"]],
        ["begin selection", ["select"]],
        ["rectangle toggle", ["rect"]],
        ["yank to clipboard", ["yank"]],
        ["exit copy mode", ["exit"]],
      ];
      const table = (window.__catsKeys && window.__catsKeys.copyMode) || COPY_MODE_DEFAULT;
      const right = document.createElement("div");
      right.appendChild(helpSection("copy mode (⬚ on a pane header)",
        actions.map(([what, acts]) => [what, acts.flatMap((a) => table[a] || [])])));
      right.appendChild(helpSection("pane header buttons", [
        ["split left/right · top/bottom", ["◫", "⊟"]],
        ["zoom", ["⤢"]],
        ["copy mode · copy scrollback", ["⬚", "⧉"]],
        ["rename · close", ["✎", "✕"]],
      ]));
      cols.appendChild(right);

      body.appendChild(cols);
      const note = document.createElement("p");
      note.className = "hint";
      // The † caveat is the honest half of the row above it: a chord on the
      // allowlist still only arrives if the HOST hands it over, and Chrome
      // resolves ⌘E for a menu of its own before this page is offered the
      // keydown at all — so the row would otherwise promise something the
      // browser never lets cats deliver. The mac app has no ⌘E menu item
      // and does deliver it, which is why the entry stays. ⌘E is the only
      // row needing the mark: every other forwarded chord was hand-checked
      // in Chrome and the mac app and arrives in both.
      note.textContent = "* browser paste shortcuts vary; the ⌘V path asks for clipboard permission once. Everything else is typed straight into the focused terminal. † ⌘E reaches a pane in the mac app, but Chrome keeps it for a menu of its own and never offers it to this page.";
      body.appendChild(note);
      m.appendChild(body);
      const btns = document.createElement("div"); btns.className = "btns";
      btns.appendChild(mkModalBtn("close", "primary", closeModal));
      m.appendChild(btns);
      m.addEventListener("keydown", (e) => { e.stopPropagation(); if (e.key === "Escape") { e.preventDefault(); closeModal(); } });
      ov.appendChild(m);
    });
  }

