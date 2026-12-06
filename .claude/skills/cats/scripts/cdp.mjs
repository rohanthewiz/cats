// cdp.mjs — drive a headless Chrome over the DevTools protocol with REAL input
// (mouse moves with modifiers, key presses, hover dwell), for browser-side
// checks against a scratch catway (see scratch-cats.sh).
//
// Why this and not claude-in-chrome or `chrome --screenshot`:
//   - The user's own Chrome force-darkens pages, so its screenshots lie about
//     colour; headless Chrome does not.
//   - `--screenshot` captures one frame with no input at all. Hover cards,
//     ⌘-click, drag and key chords need Input.dispatch*Event, which reaches the
//     page as trusted events, exactly like a person's.
//   - Node 22 has fetch and WebSocket built in, so this needs no npm install.
//
// CDP cannot produce macOS's Ctrl-click → contextmenu translation; that stays
// a hand check.
//
// Usage, from a throwaway driver script:
//
//   import { openPage } from "<repo>/.claude/skills/cats/scripts/cdp.mjs";
//   const p = await openPage("http://127.0.0.1:8532/", { dir: "<scratch>/chrome" });
//   await p.waitFor("document.querySelector('#main') !== null");
//   const [x, y] = await p.center(".tab.active");
//   await p.click(x, y, { modifiers: p.MOD.meta });
//   await p.key("Enter");
//   console.log(await p.eval("document.title"));
//   await p.shot("<scratch>/after.png");   // then Read the PNG
//   await p.close();
//
// Modifier bits are CDP's: alt 1, ctrl 2, meta(⌘) 4, shift 8.

import { spawn } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync, existsSync, rmSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const MOD = { alt: 1, ctrl: 2, meta: 4, shift: 8 };

// chromePath picks the browser binary: $CHROME wins, then the usual macOS and
// Linux install locations.
function chromePath() {
  if (process.env.CHROME) return process.env.CHROME;
  for (const p of [
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/usr/bin/google-chrome",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
  ]) if (existsSync(p)) return p;
  throw new Error("cdp: no Chrome found; set $CHROME");
}

/**
 * openPage launches a private headless Chrome (its own user-data-dir, so no
 * profile, cookies or extensions of the user's leak in) and opens url.
 *
 * --remote-debugging-port=0 lets Chrome choose a free port and write it to
 * <dir>/DevToolsActivePort, so two checks never collide on a fixed port.
 *
 * args are extra Chrome flags, appended before the start URL. The case they
 * exist for is a scratch catway under --tls: its certificate is self-signed,
 * and a private profile has nowhere to remember a click-through, so the page
 * needs ["--ignore-certificate-errors"] to load at all.
 */
export async function openPage(url, { dir, width = 1400, height = 900, scale = 2, args = [] } = {}) {
  if (!dir) throw new Error("cdp: openPage needs { dir } for Chrome's user-data-dir");
  mkdirSync(dir, { recursive: true });
  const portFile = join(dir, "DevToolsActivePort");
  rmSync(portFile, { force: true });

  const chrome = spawn(chromePath(), [
    "--headless=new", "--hide-scrollbars", "--no-first-run", "--no-default-browser-check",
    `--user-data-dir=${dir}`, "--remote-debugging-port=0",
    `--window-size=${width},${height}`, `--force-device-scale-factor=${scale}`,
    ...args,
    "about:blank",
  ], { stdio: "ignore" });

  let port;
  for (let i = 0; i < 100 && !port; i++) {
    await sleep(100);
    if (existsSync(portFile)) port = readFileSync(portFile, "utf8").split("\n")[0].trim();
  }
  if (!port) { chrome.kill(); throw new Error("cdp: Chrome did not report a debugging port"); }

  // The about:blank tab is the page target; drive it rather than opening a
  // second one, so /json/list stays one entry plus whatever the page opens.
  const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
  const target = targets.find((t) => t.type === "page");
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((ok, fail) => { ws.onopen = ok; ws.onerror = fail; });

  // One id counter, one map of pending replies: CDP answers each request with
  // its id, and events (no id) are ignored here — poll with waitFor instead.
  let seq = 0;
  const pending = new Map();
  ws.onmessage = (ev) => {
    const msg = JSON.parse(ev.data);
    const cb = msg.id && pending.get(msg.id);
    if (!cb) return;
    pending.delete(msg.id);
    msg.error ? cb.fail(new Error(`${cb.method}: ${msg.error.message}`)) : cb.ok(msg.result);
  };
  const send = (method, params = {}) => new Promise((ok, fail) => {
    const id = ++seq;
    pending.set(id, { ok, fail, method });
    ws.send(JSON.stringify({ id, method, params }));
  });

  await send("Page.enable");
  await send("Page.navigate", { url });

  // Mouse state carried between calls so a press/release lands where the
  // last move left the pointer, as a real mouse does.
  let mx = 0, my = 0;

  const page = {
    MOD, send, port, chrome,

    /** eval runs an expression in the page and returns its JSON value. */
    async eval(expr) {
      const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
      if (r.exceptionDetails) throw new Error(`eval: ${r.exceptionDetails.exception?.description ?? r.exceptionDetails.text}`);
      return r.result.value;
    },

    /** waitFor polls a page expression until it is truthy. */
    async waitFor(expr, timeoutMs = 10000) {
      const until = Date.now() + timeoutMs;
      while (Date.now() < until) {
        try { if (await page.eval(expr)) return; } catch { /* page still loading */ }
        await sleep(50);
      }
      throw new Error(`waitFor timed out: ${expr}`);
    },

    /** center returns the CSS-pixel centre of the first element matching sel. */
    async center(sel) {
      const r = await page.eval(`(() => { const e = document.querySelector(${JSON.stringify(sel)});
        if (!e) return null; const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })()`);
      if (!r) throw new Error(`center: no element ${sel}`);
      return r;
    },

    /** move sends a real mousemove (hover cards key off these). */
    async move(x, y, { modifiers = 0 } = {}) {
      mx = x; my = y;
      await send("Input.dispatchMouseEvent", { type: "mouseMoved", x, y, modifiers });
    },

    /** click: move, press, release. clickCount 2 for a double-click. */
    async click(x, y, { modifiers = 0, button = "left", clickCount = 1 } = {}) {
      await page.move(x, y, { modifiers });
      for (const type of ["mousePressed", "mouseReleased"]) {
        await send("Input.dispatchMouseEvent", { type, x: mx, y: my, modifiers, button, clickCount });
      }
    },

    /**
     * key presses and releases one key. key is the DOM KeyboardEvent.key;
     * code defaults from it for letters and digits. text is what a printable
     * key inserts (omit for chords and non-printing keys).
     */
    async key(key, { code, modifiers = 0, text } = {}) {
      code ??= /^[a-z]$/i.test(key) ? `Key${key.toUpperCase()}` : /^\d$/.test(key) ? `Digit${key}` : key;
      const base = { key, code, modifiers, windowsVirtualKeyCode: key.length === 1 ? key.toUpperCase().charCodeAt(0) : 0 };
      await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", ...base, text });
      await send("Input.dispatchKeyEvent", { type: "keyUp", ...base });
    },

    /** type inserts text as an IME commit would: fast, but no per-key events. */
    async type(text) { await send("Input.insertText", { text }); },

    /** shot writes a PNG of the viewport. */
    async shot(path) {
      const { data } = await send("Page.captureScreenshot", { format: "png" });
      writeFileSync(path, Buffer.from(data, "base64"));
      return path;
    },

    /** close shuts this Chrome down. Only the child this module spawned. */
    async close() {
      try { ws.close(); } catch { /* already closed */ }
      chrome.kill();
    },
  };
  return page;
}
