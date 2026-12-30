  // ---- Pictures in panes (Kitty graphics) -------------------------------------
  //
  // A frame says which pictures are on the grid and where, by key (wire.PaneImage).
  // This keeps the pixels: each key is fetched once, decoded once, and drawn from
  // then on by every frame and every pane that names it.
  //
  //	 pane_frame / pane_diff ──▶ setImages ──▶ p.images (what to draw)
  //	                               │
  //	                               └─ a key not in imgCache ─▶ loadImage ─▶ GET
  //	                                                               │
  //	             drawImages ◀── scheduleDraw ◀── every pane with it ┘
  //
  // Text never waits for a picture. Until it has loaded its cells show what they
  // hold, which for most programs is nothing.
  const IMG_CACHE_MAX = 128 * 1024 * 1024; // bytes of decoded pixels kept, at 4 a pixel
  const IMG_RETRY_MS = 2000;               // between tries at a picture that failed
  const IMG_TRIES = 4;                     // and how many it gets
  const IMG_UNDER_CELLS = -(2 ** 30);      // z below this is under the cell backgrounds (wire.ImageZUnderCells)
  // key -> { bmp, bytes, tries }: bmp is null while it loads and after it failed.
  // In order of last use, oldest first, which is a Map's own order when an entry
  // is deleted and set again.
  const imgCache = new Map();

  // setImages takes a pane's new picture list, starts loading what is new on it,
  // and forgets the pictures that have left.
  function setImages(p, list) {
    p.images = list;
    const shown = new Map();
    for (const im of list) {
      const e = imgCache.get(im.key);
      if (e) { imgCache.delete(im.key); imgCache.set(im.key, e); } // used just now
      if (e && e.bmp) shown.set(im.id, im.key);
      else {
        // Not here yet. A picture sent again under its old number is the next
        // frame of an animation, so the last frame that did load stands in for it
        // (imageFor). Without that every frame would blink.
        const last = p.imgShown && p.imgShown.get(im.id);
        if (last && !shown.has(im.id)) shown.set(im.id, last);
        if (!e) loadImage(p.id, im.key, 0);
      }
    }
    p.imgShown = shown;
  }

  // loadImage fetches and decodes one picture. A failure is tried again a few
  // times, slowly, for as long as some pane still shows it: a host whose link
  // dropped comes back, and a pane that is standing still sends no frame that
  // would bring it up again. Most failures are pictures that have left the screen,
  // and those are simply dropped.
  function loadImage(paneId, key, tries) {
    const e = { bmp: null, bytes: 0, tries: tries + 1 };
    imgCache.set(key, e);
    fetch("/pane-image/" + paneId + "/" + key)
      .then((r) => { if (!r.ok) throw new Error("HTTP " + r.status); return r.blob(); })
      .then((b) => createImageBitmap(b))
      .then((bmp) => {
        e.bmp = bmp; e.bytes = bmp.width * bmp.height * 4;
        for (const p of panes.values()) {
          for (const im of p.images || []) {
            if (im.key !== key) continue;
            p.imgShown.set(im.id, key);
            scheduleDraw(p);
          }
        }
        trimImages();
      })
      .catch(() => {
        const again = () => {
          if (imgCache.get(key) !== e) return;
          imgCache.delete(key);
          for (const p of panes.values()) {
            if ((p.images || []).some((im) => im.key === key)) { loadImage(p.id, key, e.tries); return; }
          }
        };
        if (e.tries < IMG_TRIES) setTimeout(again, IMG_RETRY_MS);
        // Out of tries it stays in the cache as a failure, or every frame that
        // lists it would ask again. It leaves with the rest (trimImages).
      });
  }

  // trimImages drops the pictures used longest ago until the rest fit, sparing any
  // that a pane is showing.
  function trimImages() {
    let total = 0;
    for (const e of imgCache.values()) total += e.bytes;
    if (total <= IMG_CACHE_MAX && imgCache.size < 4096) return;
    const live = new Set();
    for (const p of panes.values()) {
      for (const im of p.images || []) live.add(im.key);
      if (p.imgShown) for (const key of p.imgShown.values()) live.add(key);
    }
    for (const [key, e] of imgCache) {
      if (total <= IMG_CACHE_MAX && imgCache.size < 4096) return;
      if (live.has(key)) continue;
      imgCache.delete(key);
      total -= e.bytes;
      if (e.bmp) e.bmp.close(); // now, not whenever the collector gets to it
    }
  }

  // imageFor is the bitmap to draw for a placement: its own, or the last one its
  // number had, or null.
  function imageFor(p, im) {
    const e = imgCache.get(im.key);
    if (e && e.bmp) return e.bmp;
    const last = p.imgShown && imgCache.get(p.imgShown.get(im.id));
    return (last && last.bmp) || null;
  }

  // drawImages draws the pane's pictures with lo <= z < hi. paintCells calls it once
  // for each layer, in between its own passes:
  //
  //	 z < IMG_UNDER_CELLS │ cell backgrounds │ z < 0 │ text │ z >= 0 │ cursor, selection
  //
  // Whole, whichever rows are being painted: a band repaint has set a clip to
  // exactly the pixels it cleared (drawBand), so each picture lands there once. The
  // clip here is the grid's, since a picture can hang off any edge of it and the
  // margin around it is not the program's.
  function drawImages(p, ctx, lo, hi) {
    if (!p.images || !p.images.length) return;
    let open = false;
    for (const im of p.images) {
      const z = im.z || 0;
      if (z < lo || z >= hi) continue;
      const bmp = imageFor(p, im);
      if (!bmp) continue;
      if (!open) {
        open = true;
        ctx.save();
        ctx.beginPath();
        ctx.rect(0, 0, p.W * cellW, p.H * cellH);
        ctx.clip();
        // The default is made for speed, and turns a photo shown much smaller than
        // it is into speckle.
        ctx.imageSmoothingQuality = "high";
      }
      const s = im.src || [0, 0, bmp.width, bmp.height];
      ctx.drawImage(bmp, s[0], s[1], s[2], s[3], im.x * cellW, im.y * cellH, im.w * cellW, im.h * cellH);
    }
    if (open) ctx.restore();
  }
