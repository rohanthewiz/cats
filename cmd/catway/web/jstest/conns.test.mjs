// The brand row's connections link and dialog (43-conns.js): the link's
// count wording, the label a page gives itself, and how a census entry
// becomes a row.
import { loadFns, eq, report } from "./testutil.mjs";

const f = loadFns({
  files: ["13-agents.js", "43-conns.js"],
  names: ["fmtAgeNum", "connsLinkText", "connClientLabel", "connDescribe"],
});

// ---- connsLinkText ----
eq(f.connsLinkText(0), "conns", "no census yet: the bare noun, not a count nobody vouched for");
eq(f.connsLinkText(undefined), "conns", "a missing total reads as unknown");
eq(f.connsLinkText(1), "1 conn", "one connection is singular");
eq(f.connsLinkText(3), "3 conns", "more are plural");

// ---- connClientLabel ----
const UA = {
  macChrome: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  macSafari: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
  winEdge: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
  iphone: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
  linuxFx: "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
  android: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
};
eq(f.connClientLabel(UA.macChrome, false, false), "Chrome · macOS", "Chrome on a Mac");
eq(f.connClientLabel(UA.macSafari, false, false), "Safari · macOS", "Safari is told from Chrome by the missing Chrome/ token");
eq(f.connClientLabel(UA.winEdge, false, false), "Edge · Windows", "Edge carries Chrome/ too and must win");
eq(f.connClientLabel(UA.iphone, false, true), "Safari · iPhone", "iPhone");
eq(f.connClientLabel(UA.macSafari, false, true), "Safari · iPad", "an iPad claims to be a Mac; touch gives it away");
eq(f.connClientLabel(UA.linuxFx, false, false), "Firefox · Linux", "Firefox on Linux");
eq(f.connClientLabel(UA.android, false, true), "Chrome · Android", "Android outranks its Linux token");
eq(f.connClientLabel(UA.macSafari, true, false), "Cats.app", "the Mac app's WKWebView is not Safari");
eq(f.connClientLabel("", false, false), "browser", "an empty user agent still gets a label");

// ---- connDescribe ----
const names = (id) => ({ w1: "cats", w2: "todo" }[id] || id);
const now = 1_000_000_000_000; // ms
const sec = now / 1000;

let d = f.connDescribe({ conn: 7, workspace: "w1", cols: 212, rows: 58, focused: true, primary: true,
  local: true, client: "Chrome · macOS", since: sec - 3 * 3600 }, 7, names, now);
eq(d.self, true, "the welcome's conn id marks this window");
eq(d.name, "Chrome · macOS", "a labelled client is called by its label");
eq(d.detail, "this machine · on cats · 212×58 · for 3h", "local, workspace by name, grid, age");
eq(d.tags.join(","), "this window,primary", "self and primary are both said");

d = f.connDescribe({ conn: 9, workspace: "w1", viewer: true, addr: "192.168.1.40", since: sec - 240 }, 7, names, now);
eq(d.self, false, "another connection is not this window");
eq(d.name, "viewer", "an unlabelled viewer (cats-mobile) is named by its role");
eq(d.detail, "192.168.1.40 · following cats · for 4m", "a viewer follows, and has no grid of its own");
eq(d.tags.join(","), "viewing only", "a viewer is never 'in background' — it reports no focus");

d = f.connDescribe({ conn: 3, workspace: "w2", cols: 80, rows: 24, focused: false }, 0, names, now);
eq(d.self, false, "no welcome id (older server) marks nothing as self");
eq(d.name, "window", "an unlabelled sizer is a window");
eq(d.detail, "address unknown · on todo · 80×24", "no address and no since from an older server");
eq(d.tags.join(","), "in background", "an unfocused window says so");

report("conns");
