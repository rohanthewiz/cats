// The brand row's connections link and dialog (43-conns.js): the link's
// count wording, the label a page gives itself, and how a census entry
// becomes a row.
import { loadFns, eq, report } from "./testutil.mjs";

const f = loadFns({
  files: ["13-agents.js", "43-conns.js"],
  names: ["fmtAgeNum", "fmtAge", "connsLinkText", "connClientLabel", "connDescribe",
    "grantName", "grantDetail", "pairCountdown", "newGrantSince", "grantsShape", "grantGone",
    "liveGrantIds"],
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

// ---- grantName / grantDetail ----
const g1 = { id: "cd433132", label: "fold", device: "cats app on Android", created: sec - 3 * 86400, last_used: sec - 120 };
const g2 = { id: "076b6637", device: "cats app on Android", created: sec - 86400 };
const g3 = { id: "aa11bb22" };
eq(f.grantName(g1), "fold", "the operator's label names the grant");
eq(f.grantName(g2), "cats app on Android", "no label: the device's own name");
eq(f.grantName(g3), "aa11bb22", "neither: the id");
eq(f.grantDetail(g1, now), "cats app on Android · paired 3d ago · used 2m ago · cd433132",
  "a labelled grant repeats the device name on its second line");
eq(f.grantDetail(g2, now), "paired 1d ago · never used · 076b6637",
  "an unlabelled grant does not say its name twice, and an unused one says so");
eq(f.grantDetail(g1, now, true), "cats app on Android · paired 3d ago · in use now · cd433132",
  "a grant with a connection open says so in place of its last-use age");

// ---- connDescribe with a device grant (N-093) ----
const byId = (id) => [g1, g2].find((g) => g.id === id) || null;
const phone = { conn: 12, workspace: "w1", viewer: true, addr: "192.168.2.22", client: "cats-mobile · Android",
  grant: "cd433132", since: sec - 34 };
d = f.connDescribe(phone, 7, names, now, byId);
eq(d.name, "fold", "a connection a grant opened is named by the grant, like its paired-devices row");
eq(d.detail, "cats-mobile · Android · 192.168.2.22 · following cats · for 34s",
  "the client's own label moves to the front of the detail line");
eq(d.grant && d.grant.id, "cd433132", "the resolved grant is returned for the row's revoke button");
d = f.connDescribe(phone, 7, names, now, () => null);
eq(d.name, "cats-mobile · Android", "a grant not in the list (not loaded yet, or just revoked) falls back to the label");
eq(d.detail, "192.168.2.22 · following cats · for 34s", "and the label is not repeated in the detail");
eq(d.grant, null, "no resolved grant, no revoke button");
d = f.connDescribe({ ...phone, client: "" }, 7, names, now, byId);
eq(d.detail, "192.168.2.22 · following cats · for 34s", "an unlabelled granted client has no label to move");
d = f.connDescribe({ ...phone, grant: undefined }, 7, names, now, byId);
eq(d.name, "cats-mobile · Android", "an older server sends no grant: the label, as before");

// ---- liveGrantIds ----
eq([...f.liveGrantIds([{ grant: "a" }, {}, { grant: "b" }, { grant: "a" }])].sort().join(","), "a,b",
  "the census's grant ids, each once; connections without one add nothing");
eq(f.liveGrantIds(null).size, 0, "no census: nothing is live");

// ---- pairCountdown ----
eq(f.pairCountdown(sec + 300, now), "5:00", "a fresh code shows five minutes");
eq(f.pairCountdown(sec + 61, now), "1:01", "seconds are zero-padded");
eq(f.pairCountdown(sec + 0.2, now), "0:01", "a part second rounds up, so 0:00 never shows");
eq(f.pairCountdown(sec, now), "", "expired is empty");
eq(f.pairCountdown(sec - 30, now), "", "long expired is empty too");

// ---- newGrantSince ----
const before = new Set(["cd433132"]);
eq(f.newGrantSince(before, [g1]), null, "nothing new while only the old grant exists");
eq(f.newGrantSince(before, [g1, g2]).id, "076b6637", "a grant absent from the baseline is the new pairing");
eq(f.newGrantSince(before, null), null, "a failed fetch finds nothing");

// ---- grantsShape ----
// The dialog rebuilds its rows only when this changes, and otherwise rewrites
// the ages in place, so a poll every two seconds cannot swap a revoke button
// out from under a click.
const shape = f.grantsShape([g1, g2]);
eq(f.grantsShape([{ ...g1, last_used: sec - 5 }, g2]) === shape, true,
  "a fresher last_used is not a new shape: the ages update in place");
eq(f.grantsShape([g1]) === shape, false, "a revoked grant changes the shape");
eq(f.grantsShape([g1, g2, g3]) === shape, false, "a newly paired grant changes the shape");
eq(f.grantsShape([g2, g1]) === shape, false, "order is part of the shape");
eq(f.grantsShape([{ ...g1, label: "phone" }, g2]) === shape, false, "a relabel changes the first line, so the shape");
eq(f.grantsShape(null), "", "no list has the empty shape");
eq(f.grantsShape([]) === "", false, "an empty list is not the same as no list");

// ---- grantGone ----
// Retracts the dialog's "✓ paired: <name>" once that grant is revoked.
eq(f.grantGone(g2, [g1, g2]), false, "a paired grant still listed is not gone");
eq(f.grantGone(g2, [g1]), true, "a paired grant missing from the list is gone (revoked)");
eq(f.grantGone(g2, []), true, "an empty list means every grant is gone");
eq(f.grantGone(g2, null), false, "a failed fetch proves nothing");
eq(f.grantGone(null, [g1]), false, "nothing paired here, nothing to retract");

report("conns");
