// Pictures in panes: fetching, keeping and replacing them (18-images.js). How they
// are layered with the text is render.test.mjs's subject.

import { loadFns, ok, eq, report } from "./testutil.mjs";

// ---- a server and a clock ------------------------------------------------------

const asked = [];           // every URL fetched, in order
let answers = new Map();    // key -> the bitmap to decode to, or an HTTP status
const timers = [];
const closed = [];
const drawn = [];           // pane ids handed to scheduleDraw

// settle lets every promise the code under test is waiting on run its course.
const settle = async () => { for (let i = 0; i < 20; i++) await null; };
const tick = async () => { for (const fn of timers.splice(0)) fn(); await settle(); };

const env = {
  panes: new Map(),
  imgCache: new Map(),
  // Single-line consts with trailing comments, which sliceConst cannot lift.
  IMG_CACHE_MAX: 1000, IMG_RETRY_MS: 2000, IMG_TRIES: 4,
  fetch: (url) => {
    asked.push(url);
    const a = answers.get(url.split("/").pop());
    return Promise.resolve(typeof a === "number" || !a ? { ok: false, status: a || 404 } : { ok: true, blob: () => Promise.resolve(a) });
  },
  createImageBitmap: (a) => Promise.resolve(a),
  setTimeout: (fn) => { timers.push(fn); },
  scheduleDraw: (p) => { drawn.push(p.id); },
};
const I = loadFns({ files: ["18-images.js"], names: ["setImages", "loadImage", "trimImages", "imageFor"], env });

const bitmap = (name, w = 10, h = 5) => ({ name, width: w, height: h, close() { closed.push(name); } });
const newPane = (id) => { const p = { id, images: [], imgShown: new Map() }; env.panes.set(id, p); return p; };
const at = (id, key) => ({ id, key, x: 0, y: 0, w: 1, h: 1 });
const shows = (p) => p.images.map((im) => (I.imageFor(p, im) || { name: null }).name);
const reset = () => { env.panes.clear(); env.imgCache.clear(); for (const l of [asked, timers, closed, drawn]) l.length = 0; answers = new Map(); };

// ---- once is enough -----------------------------------------------------------
{
  answers.set("k1", bitmap("one"));
  const p = newPane(5), q = newPane(6);
  I.setImages(p, [at(1, "k1"), at(2, "k1")]);
  I.setImages(q, [at(9, "k1")]);
  eq(asked, ["/pane-image/5/k1"], "a key wanted three times is fetched once, from the pane that named it first");
  eq(shows(p), [null, null], "nothing to draw until it has loaded");
  await settle();
  eq([shows(p), shows(q)], [["one", "one"], ["one"]], "then every pane that names it has it");
  ok(drawn.includes(5) && drawn.includes(6), "…and is redrawn");
  I.setImages(p, [{ ...at(1, "k1"), y: -3 }]);
  eq(asked.length, 1, "a picture that moved is not fetched again");
  reset();
}

// ---- an animation does not blink ----------------------------------------------
{
  answers.set("f1", bitmap("f1")); answers.set("f2", bitmap("f2"));
  const p = newPane(1);
  I.setImages(p, [at(7, "f1")]); await settle();
  I.setImages(p, [at(7, "f2")]);
  eq(shows(p), ["f1"], "the last frame stays up while the next loads");
  I.setImages(p, [at(7, "f3")]);
  eq(shows(p), ["f1"], "…and through a frame that was skipped before it loaded");
  await settle();
  I.setImages(p, [at(7, "f2")]);
  eq(shows(p), ["f2"], "…and gives way to it");
  I.setImages(p, []);
  I.setImages(p, [at(7, "f3")]);
  eq(shows(p), [null], "a picture that left is not brought back by a new one with its number");
  I.setImages(p, [at(8, "f4")]);
  eq(shows(p), [null], "another picture is not a stand-in");
  reset();
}

// ---- failures -----------------------------------------------------------------
{
  const p = newPane(1);
  I.setImages(p, [at(1, "bad")]); await settle();
  I.setImages(p, [at(1, "bad")]); I.setImages(p, [at(1, "bad")]); await settle();
  eq(asked.length, 1, "frames that list a failed picture do not each ask again");
  answers.set("bad", bitmap("late"));
  await tick();
  eq([asked.length, shows(p)], [2, ["late"]], "it is tried again by the clock, and shown when that works");

  I.setImages(p, [at(1, "never")]); await settle();
  for (let i = 0; i < 10; i++) await tick();
  eq(asked.filter((u) => u.endsWith("never")).length, 4, "one that keeps failing is given up on");

  I.setImages(p, [at(1, "left")]); await settle();
  I.setImages(p, []);
  await tick();
  eq(asked.filter((u) => u.endsWith("left")).length, 1, "one that has left the screen is not tried again");
  reset();
}

// ---- the cache is bounded -----------------------------------------------------
{
  // 200 bytes each against a limit of 1000: five fit.
  const p = newPane(1), q = newPane(2);
  for (const n of [0, 1, 2, 3, 4, 5, 6, 7]) answers.set("p" + n, bitmap("p" + n));
  I.setImages(q, [at(1, "p0")]); await settle();
  for (const n of [1, 2, 3, 4]) { I.setImages(p, [at(1, "p" + n)]); await settle(); }
  eq(closed, [], "nothing is dropped while it all fits");
  I.setImages(p, [at(1, "p1")]);           // seen again, so p2 is now the oldest
  I.setImages(p, [at(1, "p5")]); await settle();
  eq(closed, ["p2"], "the one unused longest goes, not the oldest and not one on screen");
  I.setImages(p, [at(1, "p6"), at(2, "p7")]); await settle();
  eq(closed, ["p2", "p3", "p4"], "…as many as it takes");
  eq([shows(q), shows(p)], [["p0"], ["p6", "p7"]], "what is on screen is always there");
  reset();
}

report("images");
