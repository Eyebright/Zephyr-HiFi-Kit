/* core/spectrum — the player backdrop canvas engine (waterfall / bars / curve).
 *
 * Source of truth: frontend/packages/core/spectrum.js. Since 阶段 D2c 子轮二 this
 * file is the ONLY copy: it rides to the browser inside /dist/islands.js (imported
 * for its side effects by frontend/shells/web/islands.js), and the served
 * internal/web/assets/spectrum.js classic asset is retired — steps-core.mjs keeps
 * it on the ISLAND_PACKAGED exemption list and deletes any stale copy (no bundler,
 * no transforms, plain global, exactly as before).
 *
 * 阶段 C (方案 §4.4): moved out of internal/web/assets/app.js verbatim — the
 * already-validated optimisations are the reason this file exists, so they are
 * preserved, not rewritten:
 *   - 24-step energy→colour LUT (PLY_FX_LUT): quantised finer than the eye
 *     separates inside one column, far cheaper than a per-frame gradient;
 *   - offscreen 180×96 history strip: a column is one poll, a row one
 *     resampled band, independent of element size — resize only changes the
 *     compositing scale; the buffer is moved with globalCompositeOperation
 *     "copy" so history never stacks alpha, and only the leading column is
 *     ever repainted;
 *   - devicePixelRatio clamped to 2;
 *   - one fillStyle assignment per distinct LUT colour (skip-if-same),
 *     gradients/typed arrays allocated in build() only, imageSmoothingEnabled
 *     = false on the strip;
 *   - prefers-reduced-motion stops the rAF loop and paints static frames.
 *
 * Host coupling is exactly three hooks, injected via init() by app.js:
 *   get/set — the PLY.fx slot, so the console's instance guards (and its test
 *           harnesses) keep holding one visible reference;
 *   stopPoll — retiring the "ply:fx" poll registry entry;
 *   q — querying the default canvas (#ply-fx).
 *
 * Frame-cost parity (验收 频谱帧耗时 ±10%): the draw path is untouched code
 * with the same per-frame operation counts; spectrum.test.cjs pins them
 * (one composited drawImage + two destination-out fills + three grid strokes
 * per waterfall frame, 96 single-pixel ops max for the head repaint).
 */
(function (global) {
  "use strict";

  const clamp = (n, a, b) => Math.min(b, Math.max(a, n));

  var H = { get: null, set: null, stopPoll: null, q: null };
  function instance() { return H.get ? H.get() : null; }
  function setInstance(fx) { if (H.set) H.set(fx); }
  function query(sel) { return H.q ? H.q(sel) : null; }

  function init(hooks) {
    if (!hooks) return;
    if (hooks.get !== undefined) H.get = hooks.get;
    if (hooks.set !== undefined) H.set = hooks.set;
    if (hooks.stopPoll !== undefined) H.stopPoll = hooks.stopPoll;
    if (hooks.q !== undefined) H.q = hooks.q;
  }

  // Theme switches rebuild every cached colour surface: palette readback,
  // style re-resolve and the full build() (which drops and recreates the LUT,
  // gradients and — through the strip surviving by design — composites the
  // waterfall history against the new table).
  function retheme() {
    const fx = instance();
    if (!fx || !fx.canvas) return false;
    fx.palette = plyFxPalette(fx.canvas);
    fx.style = plyFxStyle();
    return plyFxBuild(fx);
  }

// spectrum of the track the server is streaming. It paints behind the controls
// in the page palette, caps its frame rate and DPR, pauses with the hidden tab,
// and leaves one static frame when reduced motion is preferred.
const PLY_FX_FRAME_MS = 33;
const PLY_FX_POLL_MS = 250;
const PLY_FX_BANDS = 48;
// Interpolation between polls: each sample re-anchors a reference that glides
// across ~1.2 poll periods, and every band chases that reference with an
// asymmetric (fast attack, slow release) time constant carrying a deterministic
// per-band spread, so the band never runs-and-freezes on the poll heartbeat nor
// moves every band in lockstep.
const PLY_FX_TWEEN_MS = 300;
const PLY_FX_TAU_UP = 140;
const PLY_FX_TAU_DOWN = 380;
// Height map gamma: above 1 keeps quiet bands low, but the waterfall reads energy
// through colour over time rather than through a peak height, so it stays mild —
// 1.35 pushed the mid-band majority into the bottom of the palette and the strip
// looked like flat mud instead of music.
const PLY_FX_GAMMA = 1.15;
// Waterfall strip — the offscreen history buffer the backdrop is painted from.
// 180 columns at the 250 ms poll pitch is about 45 s of spectrum; the 48 server
// bands are resampled to 96 rows so the frequency axis interpolates instead of
// banding, and colour is quantised into a 24 step lookup table so neighbouring
// columns of similar energy reuse one fillStyle.
const PLY_FX_STRIP_COLS = 180;
const PLY_FX_STRIP_ROWS = 96;
const PLY_FX_LUT = 24;
// Where the band sits inside the card and how far its oldest end dissolves. The
// erase masks are built from these same numbers, so the feather can never drift
// off the edge it is supposed to soften.
const PLY_FX_BAND_TOP = 0.12;
const PLY_FX_BAND_H = 0.8;
const PLY_FX_FADE_X = 0.1;
// Selectable backdrop styles. The waterfall is the shipped default; the other two
// paint the same eased spectrum as a row of thin bars or as a mirrored soft-glow
// curve. Which one the console draws is a browser preference (Settings › 偏好),
// never a server setting, and an unknown stored value falls back to the default.
const PLY_FX_STYLES = ["waterfall", "bars", "curve"];
const PLY_FX_STYLE_DEFAULT = "waterfall";
const PLY_FX_STYLE_KEY = "zephyr-player-backdrop";
// The Settings picker's choices, in the order the card lists them: label names the effect and
// desc says what its picture will do. app.js renders none of this; the copy lives beside
// PLY_FX_STYLES so an effect and its description cannot drift apart.
const XP_BACKDROP = [
  { style: "waterfall", label: "瀑布频谱", desc: "频段随时间沉积成历史色带，保留峰值余辉与网格。" },
  { style: "bars", label: "简约细柱", desc: "一排细分柱随频段高低起伏，单色淡渐变，无网格无余辉。" },
  { style: "curve", label: "镜面柔光曲线", desc: "平滑曲线下的实色渐变，加一层中线倒影与柔光描边。" }
];
// 简约细柱: one slot per PLY_FX_BAR_PITCH CSS pixels, the bar itself taking
// PLY_FX_BAR_DUTY of it, so the row stays thin and closely spaced at any width.
// Bars stand on PLY_FX_BAR_BASE and a full-energy bar reaches PLY_FX_BAR_SPAN of
// the card height; the floor keeps the row visible on a silent track.
const PLY_FX_BAR_PITCH = 9;
const PLY_FX_BAR_DUTY = 0.42;
const PLY_FX_BAR_BASE = 0.94;
const PLY_FX_BAR_SPAN = 0.62;
const PLY_FX_BAR_MIN = 1.5;
const PLY_FX_BAR_MAX = 220;
// 镜面柔光曲线: a Catmull-Rom spline over PLY_FX_CURVE_POINTS samples of the band
// array, filled below, edged with a thin highlight above, and mirrored below its
// own baseline at PLY_FX_CURVE_MIRROR of the amplitude. PLY_FX_CURVE_GLOW is the
// single shadowBlur pass — the one thing worth dropping on a weak device.
const PLY_FX_CURVE_POINTS = 72;
const PLY_FX_CURVE_BASE = 0.62;
const PLY_FX_CURVE_SPAN = 0.34;
const PLY_FX_CURVE_MIRROR = 0.34;
const PLY_FX_CURVE_GLOW = true;
function plyFxStyle() {
  try {
    const stored = typeof localStorage !== "undefined" ? String(localStorage.getItem(PLY_FX_STYLE_KEY) || "") : "";
    return PLY_FX_STYLES.indexOf(stored) >= 0 ? stored : PLY_FX_STYLE_DEFAULT;
  } catch (e) { return PLY_FX_STYLE_DEFAULT; }
}
// Persist the choice and switch a live console on the spot. A storage failure is
// reported rather than swallowed: the switch still applies for this session.
function plyFxSetStyle(style) {
  const next = PLY_FX_STYLES.indexOf(style) >= 0 ? style : PLY_FX_STYLE_DEFAULT;
  let saved = false;
  try {
    if (typeof localStorage !== "undefined") { localStorage.setItem(PLY_FX_STYLE_KEY, next); saved = true; }
  } catch (e) { /* private mode keeps it for the session */ }
  var __cur = instance();
  if (__cur) plyFxApplyStyle(__cur, next);
  return { style: next, saved };
}
function plyFxApplyStyle(fx, style) {
  if (!fx || fx.style === style) return;
  fx.style = style;
  // Every per-style resource is dropped, not reused: the strip, the palette table
  // and the gradients belong to one renderer only.
  fx.strip = null; fx.lut = []; fx.fadeX = null; fx.fadeY = null; fx.grid = "";
  fx.barFill = null; fx.curveFill = null; fx.curveLine = null; fx.curveGlow = null; fx.curveMirror = null;
  fx.curveA = null; fx.curvePts = null;
  fx.bars = 0;
  plyFxResize(fx);
}
function plyFxNeutralBands(count) {
  const n = Math.max(4, Math.floor(Number(count) || PLY_FX_BANDS));
  const out = new Array(n);
  for (let i = 0; i < n; i++) {
    const f = n > 1 ? i / (n - 1) : 0;
    out[i] = clamp(0.16 + Math.exp(-Math.pow((f - 0.42) / 0.34, 2)) * 0.16, 0, 1);
  }
  return out;
}
function plyFxParseBands(data) {
  const raw = data && Array.isArray(data.bands) ? data.bands : null;
  if (!raw || raw.length < 4) return null;
  const out = new Array(raw.length);
  for (let i = 0; i < raw.length; i++) {
    const v = Number(raw[i]);
    if (!Number.isFinite(v)) return null;
    out[i] = clamp(v, 0, 1);
  }
  return out;
}
// Cosine-interpolated band lookup over a band array at normalised frequency f, so a
// 24 band spectrum is read the same way wherever it is resampled — strip rows today,
// anything else that wants a continuous frequency tomorrow.
function plyFxBandAt(bands, f) {
  const n = bands ? bands.length : 0;
  if (!n) return 0;
  if (n === 1) return bands[0];
  const p = clamp(Number(f) || 0, 0, 1) * (n - 1);
  const i = Math.floor(p), t = p - i;
  const a = bands[i], b = bands[Math.min(i + 1, n - 1)];
  const u = (1 - Math.cos(t * Math.PI)) / 2;
  return a + (b - a) * u;
}
// One column of the strip: 96 rows, row 0 on top being the high end, so the
// waterfall reads low-freq-down like the site visualizer. Rows sample the band
// array continuously (see plyFxBandAt) and take their colour from the palette
// lookup table; the alpha baked into the table entry is what keeps quiet bands
// nearly transparent.
function plyFxColumn(fx, bands) {
  const strip = fx.strip;
  if (!strip) return;
  const ctx = strip.ctx, lut = fx.lut;
  if (!ctx || !lut || !lut.length) return;
  const rows = PLY_FX_STRIP_ROWS;
  const last = PLY_FX_STRIP_COLS - 1;
  const n = bands ? bands.length : 0;
  // Paint into a reset column. The leading column is rewritten on every frame
  // until the eased values catch up (plyFxRepaintHead), and source-over would
  // stack each of those passes onto the last one: the head alone would reach
  // full opacity within a few frames and the fresh edge would glow brighter
  // than the history it grows out of.
  ctx.clearRect(last, 0, 1, rows);
  let prev = "";
  for (let y = 0; y < rows; y++) {
    const f = (rows - 1 - y) / (rows - 1);
    let v = n ? plyFxBandAt(bands, f) : 0;
    v = Math.pow(clamp(v, 0, 1), PLY_FX_GAMMA);
    const css = lut[Math.min(lut.length - 1, Math.round(v * (lut.length - 1)))];
    if (css !== prev) { ctx.fillStyle = css; prev = css; }
    ctx.fillRect(last, y, 1, 1);
  }
}
// One column of history shift. The buffer has to be moved, not merged: drawing a
// canvas onto itself at dx = -1 with the default source-over composite paints the
// shifted copy *over* whatever is already in those pixels, so each column would
// collect the alpha of its successor on every poll and the strip would saturate to
// an opaque smear within a couple of minutes. "copy" replaces the destination,
// which additionally leaves the vacated leading column transparent for the sample.
function plyFxScrollStrip(fx) {
  const strip = fx.strip;
  if (!strip) return false;
  const ctx = strip.ctx;
  try {
    ctx.globalCompositeOperation = "copy";
    ctx.drawImage(strip.canvas, -1, 0);
    ctx.globalCompositeOperation = "source-over";
  } catch (e) {
    ctx.globalCompositeOperation = "source-over";
    return false;
  }
  return true;
}
// Called on every poll: scroll the whole history one column left and write the new
// sample at the right edge, painted from the eased values so the edge the eye
// watches glides instead of teleporting. The timestamp lets frames slide the strip
// sub-pixel rather than jumping a whole column four times a second.
function plyFxAppendColumn(fx) {
  const strip = fx.strip;
  if (!strip) return;
  if (!plyFxScrollStrip(fx)) return;
  plyFxColumn(fx, fx.shown && fx.shown.length ? fx.shown : fx.target);
  fx.colAt = fx.lastT || (typeof performance === "object" && performance.now ? performance.now() : 0);
  strip.idle = false;
  strip.cleared = false;
}
// Leading-edge touch-up. Only the last column ever changes between polls, and
// only while the eased display values are still chasing the measurement, so a
// frame costs 96 one-pixel rectangles at most rather than a full strip rebuild.
function plyFxRepaintHead(fx) {
  const strip = fx.strip;
  if (!strip || strip.idle) return;
  const shown = fx.shown;
  const target = fx.target;
  if (!Array.isArray(shown) || !Array.isArray(target) || shown.length !== target.length) return;
  let same = true;
  for (let i = 0; i < shown.length; i++) {
    if (Math.abs(shown[i] - target[i]) > 0.004) { same = false; break; }
  }
  if (same) { strip.idle = true; return; }
  plyFxColumn(fx, shown);
}
// Refilling the strip is the one time a frame paints every column: the clear
// button, a disconnected device and a stale server node must not leave a frozen
// picture of the last track. `cleared` is separate from `idle` (which only means the
// leading column has caught up) so returning to neutral is work done once, not on
// every idle poll.
function plyFxResetStrip(fx) {
  const strip = fx.strip;
  if (!strip || strip.cleared) return;
  const neutral = plyFxNeutralBands(fx.bandCount || PLY_FX_BANDS);
  try {
    strip.ctx.clearRect(0, 0, PLY_FX_STRIP_COLS, PLY_FX_STRIP_ROWS);
  } catch (e) {}
  for (let i = 0; i < PLY_FX_STRIP_COLS; i++) {
    // Rinse, do not overwrite: scrolling between writes is what carries the neutral
    // column across the whole buffer and pushes the old track out of it.
    if (!plyFxScrollStrip(fx)) break;
    plyFxColumn(fx, neutral);
  }
  fx.colAt = 0;
  strip.idle = true;
  strip.cleared = true;
}
function plyFxClearSpectrum(fx) {
  if (!fx) return;
  fx.identity = ""; fx.hasData = false; fx.playing = false; fx.paused = false;
  fx.target = null; fx.level = 0; fx.seq = 0;
  fx.targetFrom = null; fx.targetRef = null; fx.targetAt = 0;
  fx.shown = plyFxNeutralBands(fx.bandCount || PLY_FX_BANDS);
  plyFxResetStrip(fx);
  if (!fx.motion) plyFxDraw(fx, 0);
}
function plyFxApplySpectrum(fx, data) {
  if (!fx) return;
  const bands = plyFxParseBands(data);
  const session = data && data.session_id ? String(data.session_id) : "";
  const track = data && data.track_id ? String(data.track_id) : "";
  const identity = session && track ? session + ":" + track : "";
  if (!bands || !identity) { plyFxClearSpectrum(fx); return; }
  const changed = fx.identity !== identity;
  fx.identity = identity;
  fx.hasData = true;
  fx.playing = data.playing !== false && !data.paused;
  fx.paused = !!data.paused;
  fx.level = clamp(Number(data.level) || 0, 0, 1);
  fx.seq = Number(data.seq) || 0;
  fx.bandCount = bands.length;
  fx.target = bands;
  if (changed || !Array.isArray(fx.shown) || fx.shown.length !== bands.length) {
    fx.shown = bands.slice();
    fx.targetFrom = null;
  } else if (fx.motion && fx.playing) {
    // A track's ongoing samples re-anchor the moving reference on wherever the
    // curves actually are: the new poll stays the destination, but the frames
    // glide to it across the poll gap instead of chasing a teleported step.
    fx.targetFrom = fx.shown.slice();
    fx.targetAt = fx.lastT || (typeof performance === "object" && performance.now ? performance.now() : 0);
    fx.targetRef = null;
  }
  // Reduced motion skips the chase: the static frame shows the measurement itself.
  if (!fx.motion) fx.shown = bands.slice();
  // The sample enters the history exactly once per poll, as the strip's new leading
  // column, painted from the eased values. Frames never rewrite history — they
  // re-touch that one column until it has caught up (plyFxRepaintHead), which keeps
  // the poll cadence and the frame cadence independent of each other.
  plyFxAppendColumn(fx);
  if (!fx.motion) plyFxDraw(fx, 0);
}
function plyFxMarkIdle(fx, paused) {
  if (!fx) return;
  fx.playing = false;
  if (paused) {
    fx.paused = true;
    if (!fx.motion) plyFxDraw(fx, 0);
    return;
  }
  if (fx.identity || fx.hasData) plyFxClearSpectrum(fx);
  else fx.paused = false;
}
function plyFxRgba(color, alpha) {
  const raw = String(color || "").trim();
  const hex = raw.startsWith("#") ? raw.slice(1) : "";
  if (/^[0-9a-f]{3}$/i.test(hex) || /^[0-9a-f]{6}$/i.test(hex)) {
    const full = hex.length === 3 ? hex.replace(/./g, ch => ch + ch) : hex;
    const n = parseInt(full, 16);
    return `rgba(${(n >> 16) & 255},${(n >> 8) & 255},${n & 255},${alpha})`;
  }
  const rgb = raw.match(/^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/i);
  if (rgb) return `rgba(${rgb[1]},${rgb[2]},${rgb[3]},${alpha})`;
  return `rgba(246,168,33,${alpha})`;
}
function plyFxPalette(cv) {
  const read = name => {
    try {
      const styles = typeof getComputedStyle === "function" ? getComputedStyle(cv) : null;
      return styles ? String(styles.getPropertyValue(name) || "").trim() : "";
    } catch (e) { return ""; }
  };
  return {
    amber: read("--amber") || "#f6a821",
    cyan: read("--cyan") || "#34d3eb",
    magenta: read("--magenta") || "#ff5db1",
    violet: read("--violet") || "#9b8cff",
    faint: read("--faint") || "#5f6f85"
  };
}
function plyFxRgb(color) {
  const raw = String(color || "").trim();
  const hex = raw.startsWith("#") ? raw.slice(1) : "";
  if (/^[0-9a-f]{3}$/i.test(hex) || /^[0-9a-f]{6}$/i.test(hex)) {
    const full = hex.length === 3 ? hex.replace(/./g, ch => ch + ch) : hex;
    const n = parseInt(full, 16);
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
  }
  const rgb = raw.match(/^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/i);
  if (rgb) return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3])];
  return [246, 168, 33];
}
// Energy-to-colour table for the strip, in the page palette: silence is almost
// transparent slate, then faint → amber → cyan → magenta as energy climbs. The
// strip is painted row by row rather than with a gradient, so the scale has to be
// quantised — 24 steps is finer than the eye separates within a column and far
// cheaper than a per-pixel lookup. The alpha ladder is deliberately shallow at the
// bottom and reaches most of the way to opaque at the top: the element itself is
// still dimmed below, and a table that topped out at 0.78 left a backdrop nobody
// could see over the queue list.
function plyFxColorLut(p) {
  const stops = [
    [0, plyFxRgb(p.faint), 0.06],
    [0.35, plyFxRgb(p.amber), 0.42],
    [0.68, plyFxRgb(p.cyan), 0.72],
    [1, plyFxRgb(p.magenta), 0.9]
  ];
  const lut = new Array(PLY_FX_LUT);
  for (let i = 0; i < PLY_FX_LUT; i++) {
    const t = PLY_FX_LUT > 1 ? i / (PLY_FX_LUT - 1) : 0;
    let s = 0;
    while (s < stops.length - 2 && t > stops[s + 1][0]) s++;
    const a = stops[s], b = stops[s + 1];
    const u = b[0] > a[0] ? clamp((t - a[0]) / (b[0] - a[0]), 0, 1) : 0;
    const ch = k => Math.round(a[1][k] + (b[1][k] - a[1][k]) * u);
    const alpha = a[2] + (b[2] - a[2]) * u;
    lut[i] = `rgba(${ch(0)},${ch(1)},${ch(2)},${alpha.toFixed(3)})`;
  }
  return lut;
}
// The offscreen history buffer. Nothing about it depends on element size — a
// column is one poll, a row is one resampled frequency — so it survives resizes
// and only the compositing scale changes.
function plyFxStrip() {
  if (typeof document === "undefined" || typeof document.createElement !== "function") return null;
  try {
    const cv = document.createElement("canvas");
    cv.width = PLY_FX_STRIP_COLS;
    cv.height = PLY_FX_STRIP_ROWS;
    const ctx = typeof cv.getContext === "function" ? cv.getContext("2d") : null;
    if (!ctx) return null;
    // The buffer stays pixel-exact; the main canvas smooths when it scales it up.
    try { ctx.imageSmoothingEnabled = false; } catch (e) {}
    // A fresh buffer is empty rather than neutral: the history grows in from the
    // right edge, and only a reset (which needs to wash real columns out) paints a
    // full neutral strip.
    return { canvas: cv, ctx, idle: false, cleared: false };
  } catch (e) { return null; }
}
function plyFxBuild(fx) {
  const cv = fx.canvas;
  let rect;
  try { rect = cv.getBoundingClientRect(); } catch (e) { rect = null; }
  const w = Math.max(0, Number(rect && rect.width) || 0);
  const h = Math.max(0, Number(rect && rect.height) || 0);
  if (!w || !h) return false;
  const dpr = Math.min(Math.max(1, Number(window.devicePixelRatio) || 1), 2);
  const pw = Math.max(1, Math.round(w * dpr)), ph = Math.max(1, Math.round(h * dpr));
  if (cv.width !== pw) cv.width = pw;
  if (cv.height !== ph) cv.height = ph;
  fx.w = w; fx.h = h; fx.dpr = dpr;
  const ctx = fx.ctx, p = fx.palette;
  const style = PLY_FX_STYLES.indexOf(fx.style) >= 0 ? fx.style : PLY_FX_STYLE_DEFAULT;
  fx.style = style;
  // Only the waterfall needs the colour table, the erase masks and the history
  // buffer. Building them for another style would be dead weight, and leaving the
  // buffer attached would let the poll keep painting columns nobody can see, so the
  // non-waterfall branch drops them and builds just what its own renderer reads.
  if (style !== "waterfall") {
    fx.lut = []; fx.strip = null; fx.fadeX = null; fx.fadeY = null; fx.grid = "";
    const base = h * PLY_FX_BAR_BASE;
    if (style === "bars") {
      // One gradient for the whole row, spanning the tallest bar the card can show.
      // A bar's height then carries its energy and its colour comes from where that
      // height reaches on the ladder: short bars stay faint slate, tall ones climb
      // through amber into cyan. Faint -> amber -> cyan only, no magenta: the row is
      // meant to read as one quiet object, not as a spectrum to be decoded.
      const g = ctx.createLinearGradient(0, base - h * PLY_FX_BAR_SPAN, 0, base);
      g.addColorStop(0, plyFxRgba(p.cyan, 0.4));
      g.addColorStop(0.5, plyFxRgba(p.amber, 0.24));
      g.addColorStop(1, plyFxRgba(p.faint, 0.08));
      fx.barFill = g;
      fx.bars = Math.max(8, Math.min(PLY_FX_BAR_MAX, Math.round(w / PLY_FX_BAR_PITCH)));
    } else {
      const span = h * PLY_FX_CURVE_SPAN, top = h * PLY_FX_CURVE_BASE - span;
      const fill = ctx.createLinearGradient(0, top, 0, h);
      fill.addColorStop(0, plyFxRgba(p.magenta, 0.3));
      fill.addColorStop(0.28, plyFxRgba(p.cyan, 0.22));
      fill.addColorStop(0.62, plyFxRgba(p.amber, 0.12));
      fill.addColorStop(1, plyFxRgba(p.faint, 0.03));
      fx.curveFill = fill;
      const mirror = ctx.createLinearGradient(0, h * PLY_FX_CURVE_BASE, 0, h * PLY_FX_CURVE_BASE + span * PLY_FX_CURVE_MIRROR);
      mirror.addColorStop(0, plyFxRgba(p.cyan, 0.18));
      mirror.addColorStop(1, plyFxRgba(p.faint, 0));
      fx.curveMirror = mirror;
      fx.curveLine = plyFxRgba(p.cyan, 0.5);
      fx.curveGlow = plyFxRgba(p.amber, 0.34);
      // Sample amplitudes and the traced points, both reused by every pass of every
      // frame: one frame allocates nothing.
      fx.curveA = new Float64Array(PLY_FX_CURVE_POINTS);
      fx.curvePts = new Float64Array(PLY_FX_CURVE_POINTS * 2);
    }
    return true;
  }
  fx.bars = 0; fx.barFill = null;
  fx.curveFill = null; fx.curveLine = null; fx.curveGlow = null; fx.curveMirror = null;
  fx.curveA = null; fx.curvePts = null;
  fx.lut = plyFxColorLut(p);
  if (!fx.strip) fx.strip = plyFxStrip();
  // Two erase gradients, applied with destination-out over the composited strip.
  // destination-out removes exactly as much of the band as the mask paints opaque,
  // so the mask has to be the *inverse* of the visible shape: opaque where the band
  // must vanish, transparent where it must survive. The left edge is where the
  // oldest columns leave the screen, so it dissolves there and the rest of the band
  // is kept whole; top and bottom feather so the band has no hard edge. Fading the
  // band as a whole, instead of dimming each column by its age, is what keeps
  // neighbouring columns continuous — and it costs two fills per frame.
  const fadeBottom = PLY_FX_BAND_TOP + PLY_FX_BAND_H;
  const fadeX = ctx.createLinearGradient(0, 0, w, 0);
  fadeX.addColorStop(0, "rgba(0,0,0,1)");
  fadeX.addColorStop(PLY_FX_FADE_X, "rgba(0,0,0,0)");
  fadeX.addColorStop(1, "rgba(0,0,0,0)");
  fx.fadeX = fadeX;
  const fadeY = ctx.createLinearGradient(0, 0, 0, h);
  fadeY.addColorStop(0, "rgba(0,0,0,1)");
  fadeY.addColorStop(PLY_FX_BAND_TOP, "rgba(0,0,0,0)");
  fadeY.addColorStop(fadeBottom, "rgba(0,0,0,0)");
  fadeY.addColorStop(1, "rgba(0,0,0,1)");
  fx.fadeY = fadeY;
  fx.grid = plyFxRgba(p.faint, 0.16);
  return true;
}
// 简约细柱: the eased band array read as one row of thin bars. Where the waterfall
// paints a history, this paints the instant — no offscreen buffer, no grid, no peak
// trail, one fillRect per slot coloured by the shared gradient. The bars are placed on
// a fixed pitch so the row keeps an even rhythm at any width, and the whole row rides
// one global alpha that follows the track level: silence leaves a barely there comb,
// loud music fills it in.
function plyFxDrawBars(fx) {
  const ctx = fx.ctx, w = fx.w, h = fx.h;
  if (!fx.barFill || !fx.bars) return;
  const base = h * PLY_FX_BAR_BASE, span = h * PLY_FX_BAR_SPAN;
  const pitch = w / fx.bars, bw = Math.max(1, pitch * PLY_FX_BAR_DUTY);
  ctx.globalAlpha = 0.72 + 0.28 * clamp(fx.level, 0, 1);
  ctx.fillStyle = fx.barFill;
  for (let i = 0; i < fx.bars; i++) {
    const f = fx.bars > 1 ? i / (fx.bars - 1) : 0;
    const v = Math.pow(clamp(plyFxBandAt(fx.shown, f), 0, 1), PLY_FX_GAMMA);
    const bh = Math.min(span, PLY_FX_BAR_MIN + v * span);
    ctx.fillRect(i * pitch + (pitch - bw) / 2, base - bh, bw, bh);
  }
  ctx.globalAlpha = 1;
}
// Trace the curve as a Catmull-Rom spline through the sample points, expressed in the
// usual cubic Bezier segments: each handle is a sixth of the slope across its
// neighbours, so the line passes through every band and still has no corner between
// them. mirror folds the amplitude back below the baseline for the reflection pass.
function plyFxCurvePath(fx, w, base, span, mirror) {
  const ctx = fx.ctx, n = PLY_FX_CURVE_POINTS, a = fx.curveA, pts = fx.curvePts;
  for (let i = 0; i < n; i++) {
    pts[i * 2] = n > 1 ? i / (n - 1) * w : 0;
    pts[i * 2 + 1] = mirror ? base + a[i] * span * mirror : base - a[i] * span;
  }
  ctx.beginPath();
  ctx.moveTo(pts[0], pts[1]);
  for (let i = 0; i + 1 < n; i++) {
    const i0 = Math.max(0, i - 1) * 2, i1 = i * 2, i2 = (i + 1) * 2, i3 = Math.min(n - 1, i + 2) * 2;
    ctx.bezierCurveTo(
      pts[i1] + (pts[i2] - pts[i0]) / 6, pts[i1 + 1] + (pts[i2 + 1] - pts[i0 + 1]) / 6,
      pts[i2] - (pts[i3] - pts[i1]) / 6, pts[i2 + 1] - (pts[i3 + 1] - pts[i1 + 1]) / 6,
      pts[i2], pts[i2 + 1]
    );
  }
}
// 镜面柔光曲线: one smooth curve across the card, filled solid below, edged with a thin
// bright highlight, and mirrored translucently about its own baseline. Four passes total
// — body, mirror, glow stroke, highlight stroke — and the glow is the only expensive
// one: PLY_FX_CURVE_GLOW turns that pass off on its own, leaving the rest intact.
function plyFxDrawCurve(fx) {
  const ctx = fx.ctx, w = fx.w, h = fx.h;
  if (!fx.curveFill || !fx.curveA) return;
  const base = h * PLY_FX_CURVE_BASE, span = h * PLY_FX_CURVE_SPAN, a = fx.curveA;
  for (let i = 0; i < PLY_FX_CURVE_POINTS; i++) {
    const f = PLY_FX_CURVE_POINTS > 1 ? i / (PLY_FX_CURVE_POINTS - 1) : 0;
    a[i] = Math.pow(clamp(plyFxBandAt(fx.shown, f), 0, 1), PLY_FX_GAMMA);
  }
  plyFxCurvePath(fx, w, base, span, 0);
  ctx.lineTo(w, h);
  ctx.lineTo(0, h);
  ctx.closePath();
  ctx.fillStyle = fx.curveFill;
  ctx.fill();
  plyFxCurvePath(fx, w, base, span, PLY_FX_CURVE_MIRROR);
  ctx.lineTo(w, base);
  ctx.lineTo(0, base);
  ctx.closePath();
  ctx.globalAlpha = 0.6;
  ctx.fillStyle = fx.curveMirror;
  ctx.fill();
  ctx.globalAlpha = 1;
  plyFxCurvePath(fx, w, base, span, 0);
  ctx.lineJoin = "round";
  if (PLY_FX_CURVE_GLOW) {
    ctx.shadowColor = fx.curveGlow;
    ctx.shadowBlur = Math.max(6, h * 0.05);
  }
  ctx.lineWidth = 1.6;
  ctx.strokeStyle = fx.curveGlow;
  ctx.stroke();
  ctx.shadowBlur = 0;
  ctx.shadowColor = "rgba(0,0,0,0)";
  ctx.lineWidth = 1.1;
  ctx.strokeStyle = fx.curveLine;
  ctx.stroke();
}
function plyFxDraw(fx, t) {
  const ctx = fx.ctx, w = fx.w, h = fx.h;
  if (!ctx || !w || !h) return;
  const count = fx.bandCount || PLY_FX_BANDS;
  if (!Array.isArray(fx.shown) || fx.shown.length !== count) fx.shown = plyFxNeutralBands(count);
  const target = fx.hasData && Array.isArray(fx.target) && fx.target.length === fx.shown.length
    ? fx.target : plyFxNeutralBands(fx.shown.length);
  const now = Number(t) || 0;
  const dt = now && fx.lastT ? clamp(now - fx.lastT, 1, 200) : 0;
  if (dt > 0 && fx.motion && fx.playing) {
    // Chase the gliding reference, not the raw sample; with no re-anchored
    // reference yet (first painted frame) the raw target is the destination.
    let ref = target;
    if (Array.isArray(fx.targetFrom) && fx.targetFrom.length === fx.shown.length) {
      const el = clamp((now - fx.targetAt) / PLY_FX_TWEEN_MS, 0, 1);
      const u = (1 - Math.cos(el * Math.PI)) / 2;
      if (!Array.isArray(fx.targetRef) || fx.targetRef.length !== fx.shown.length) fx.targetRef = new Array(fx.shown.length);
      for (let i = 0; i < fx.shown.length; i++) fx.targetRef[i] = fx.targetFrom[i] + (target[i] - fx.targetFrom[i]) * u;
      ref = fx.targetRef;
    }
    // Asymmetric attack/release plus a deterministic per-band spread: bands
    // rise quickly and settle slowly, and none of them start or stop together.
    for (let i = 0; i < fx.shown.length; i++) {
      const diff = ref[i] - fx.shown[i];
      const spread = 0.75 + 0.5 * (((i * 7919 + 17) % 100) / 100);
      const tau = (diff >= 0 ? PLY_FX_TAU_UP : PLY_FX_TAU_DOWN) * spread;
      fx.shown[i] += diff * (1 - Math.exp(-dt / tau));
    }
  } else if (!fx.motion || !fx.playing) {
    for (let i = 0; i < fx.shown.length; i++) fx.shown[i] = target[i];
  }
  fx.lastT = now;
  ctx.setTransform(fx.dpr, 0, 0, fx.dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  const style = PLY_FX_STYLES.indexOf(fx.style) >= 0 ? fx.style : PLY_FX_STYLE_DEFAULT;
  if (style === "bars") { plyFxDrawBars(fx); return; }
  if (style === "curve") { plyFxDrawCurve(fx); return; }
  const strip = fx.strip;
  if (strip) {
    // Keep the leading column in step with the easing; history is never rewritten.
    plyFxRepaintHead(fx);
    const top = h * PLY_FX_BAND_TOP, bh = h * PLY_FX_BAND_H;
    // Sub-pixel scroll: the strip advances a whole column per poll but frames run
    // far faster, so the composite is offset by the fraction of the poll gap that
    // has elapsed. Nothing is playing, or motion is off, and the age means nothing
    // — the history sits still at the edge instead of creeping.
    const live = fx.motion && fx.playing && fx.hasData;
    const shift = live ? clamp((now - fx.colAt) / PLY_FX_POLL_MS, 0, 1) : 0;
    const colW = w / PLY_FX_STRIP_COLS;
    // Peaks brighten the band the way the main stroke used to carry them, while the
    // floor stays visible so a quiet track never blanks the console.
    ctx.globalAlpha = 0.68 + 0.32 * fx.level;
    ctx.drawImage(strip.canvas, 0, 0, PLY_FX_STRIP_COLS, PLY_FX_STRIP_ROWS,
      -shift * colW, top, w + shift * colW, bh);
    ctx.globalAlpha = 1;
    ctx.globalCompositeOperation = "destination-out";
    ctx.fillStyle = fx.fadeX;
    ctx.fillRect(0, 0, w, h);
    ctx.fillStyle = fx.fadeY;
    ctx.fillRect(0, 0, w, h);
    ctx.globalCompositeOperation = "source-over";
  }
  ctx.lineWidth = 1;
  ctx.strokeStyle = fx.grid;
  for (let i = 1; i <= 3; i++) {
    const y = Math.round(h * i / 4) + 0.5;
    ctx.beginPath(); ctx.moveTo(w * 0.04, y); ctx.lineTo(w * 0.96, y); ctx.stroke();
  }
}
function plyFxResize(fx) {
  if (!plyFxBuild(fx)) return false;
  plyFxDraw(fx, fx.last || 0);
  return true;
}
function plyFxPause(fx) {
  if (fx.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(fx.raf);
  fx.raf = 0; fx.last = 0;
  if (fx.w && fx.h) plyFxDraw(fx, 0);
}
function plyFxPlay(fx) {
  if (fx.raf || !fx.motion || typeof requestAnimationFrame !== "function") return;
  fx.last = 0;
  fx.raf = requestAnimationFrame(fx.frame);
}
function plyFxStop() {
  // No canvas release needed: the strip is an unattached element and both contexts
  // die with the engine's current reference, dropping the whole graph for the collector.
  if (H.stopPoll) H.stopPoll("ply:fx");
  const fx = instance();
  if (!fx) return;
  setInstance(null);
  if (fx.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(fx.raf);
  if (fx.resizeObs && typeof fx.resizeObs.disconnect === "function") fx.resizeObs.disconnect();
  if (fx.onResize && typeof window !== "undefined" && typeof window.removeEventListener === "function") window.removeEventListener("resize", fx.onResize);
  if (fx.mq) {
    try {
      if (typeof fx.mq.removeEventListener === "function") fx.mq.removeEventListener("change", fx.onMotion);
      else if (typeof fx.mq.removeListener === "function") fx.mq.removeListener(fx.onMotion);
    } catch (e) {}
  }
}
function plyFxStart(target) {
  plyFxStop();
  const cv = target || query("#ply-fx");
  if (!cv || typeof cv.getContext !== "function") return null;
  let ctx = null;
  try { ctx = cv.getContext("2d"); } catch (e) { ctx = null; }
  if (!ctx) return null;
  const fx = {
    canvas: cv, ctx, raf: 0, last: 0, w: 0, h: 0, dpr: 1, style: plyFxStyle(),
    palette: plyFxPalette(cv), lut: [], fadeX: null, fadeY: null, strip: null, colAt: 0, grid: "",
    bars: 0, barFill: null, curveA: null, curvePts: null,
    curveFill: null, curveLine: null, curveGlow: null, curveMirror: null,
    resizeObs: null, onResize: null, mq: null, onMotion: null, motion: true,
    bandCount: PLY_FX_BANDS, identity: "", hasData: false, playing: false, paused: false,
    level: 0, seq: 0, target: null, shown: plyFxNeutralBands(PLY_FX_BANDS), lastT: 0,
    targetFrom: null, targetRef: null, targetAt: 0
  };
  fx.frame = ts => {
    if (instance() !== fx) return;
    fx.raf = 0;
    if (fx.canvas && fx.canvas.isConnected === false) { plyFxStop(); return; }
    if (!fx.motion || typeof requestAnimationFrame !== "function") return;
    fx.raf = requestAnimationFrame(fx.frame);
    if (typeof document !== "undefined" && document.hidden) { fx.last = 0; return; }
    if (!fx.w || !fx.h) { if (!plyFxBuild(fx)) return; }
    if (!fx.last) fx.last = ts - PLY_FX_FRAME_MS;
    if (ts - fx.last < PLY_FX_FRAME_MS) return;
    fx.last = ts;
    plyFxDraw(fx, ts);
  };
  const mq = typeof window !== "undefined" && typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;
  fx.mq = mq;
  fx.motion = !(mq && mq.matches);
  fx.onMotion = () => {
    fx.motion = !(mq && mq.matches);
    if (fx.motion) plyFxPlay(fx); else plyFxPause(fx);
  };
  if (mq) {
    try {
      if (typeof mq.addEventListener === "function") mq.addEventListener("change", fx.onMotion);
      else if (typeof mq.addListener === "function") mq.addListener(fx.onMotion);
    } catch (e) {}
  }
  setInstance(fx);
  plyFxResize(fx);
  if (typeof ResizeObserver === "function") {
    try {
      fx.resizeObs = new ResizeObserver(() => { if (instance() === fx) plyFxResize(fx); });
      fx.resizeObs.observe(cv);
    } catch (e) { fx.resizeObs = null; }
  }
  if (!fx.resizeObs && typeof window !== "undefined" && typeof window.addEventListener === "function") {
    fx.onResize = () => { if (instance() === fx) plyFxResize(fx); };
    window.addEventListener("resize", fx.onResize);
  }
  plyFxPlay(fx);
  return fx;
}

  global.SpectrumFx = Object.assign({
    init: init,
    retheme: retheme,
    current: instance
  }, {
    // The Settings card copy rides with the engine it describes (see XP_BACKDROP).
    XP_BACKDROP: XP_BACKDROP,
    PLY_FX_FRAME_MS: PLY_FX_FRAME_MS,
    PLY_FX_POLL_MS: PLY_FX_POLL_MS,
    PLY_FX_BANDS: PLY_FX_BANDS,
    PLY_FX_TWEEN_MS: PLY_FX_TWEEN_MS,
    PLY_FX_TAU_UP: PLY_FX_TAU_UP,
    PLY_FX_TAU_DOWN: PLY_FX_TAU_DOWN,
    PLY_FX_GAMMA: PLY_FX_GAMMA,
    PLY_FX_STRIP_COLS: PLY_FX_STRIP_COLS,
    PLY_FX_STRIP_ROWS: PLY_FX_STRIP_ROWS,
    PLY_FX_LUT: PLY_FX_LUT,
    PLY_FX_BAND_TOP: PLY_FX_BAND_TOP,
    PLY_FX_BAND_H: PLY_FX_BAND_H,
    PLY_FX_FADE_X: PLY_FX_FADE_X,
    PLY_FX_STYLES: PLY_FX_STYLES,
    PLY_FX_STYLE_DEFAULT: PLY_FX_STYLE_DEFAULT,
    PLY_FX_STYLE_KEY: PLY_FX_STYLE_KEY,
    PLY_FX_BAR_PITCH: PLY_FX_BAR_PITCH,
    PLY_FX_BAR_DUTY: PLY_FX_BAR_DUTY,
    PLY_FX_BAR_BASE: PLY_FX_BAR_BASE,
    PLY_FX_BAR_SPAN: PLY_FX_BAR_SPAN,
    PLY_FX_BAR_MIN: PLY_FX_BAR_MIN,
    PLY_FX_BAR_MAX: PLY_FX_BAR_MAX,
    PLY_FX_CURVE_POINTS: PLY_FX_CURVE_POINTS,
    PLY_FX_CURVE_BASE: PLY_FX_CURVE_BASE,
    PLY_FX_CURVE_SPAN: PLY_FX_CURVE_SPAN,
    PLY_FX_CURVE_MIRROR: PLY_FX_CURVE_MIRROR,
    PLY_FX_CURVE_GLOW: PLY_FX_CURVE_GLOW,
    plyFxStyle: plyFxStyle,
    plyFxSetStyle: plyFxSetStyle,
    plyFxApplyStyle: plyFxApplyStyle,
    plyFxNeutralBands: plyFxNeutralBands,
    plyFxParseBands: plyFxParseBands,
    plyFxBandAt: plyFxBandAt,
    plyFxColumn: plyFxColumn,
    plyFxScrollStrip: plyFxScrollStrip,
    plyFxAppendColumn: plyFxAppendColumn,
    plyFxRepaintHead: plyFxRepaintHead,
    plyFxResetStrip: plyFxResetStrip,
    plyFxClearSpectrum: plyFxClearSpectrum,
    plyFxApplySpectrum: plyFxApplySpectrum,
    plyFxMarkIdle: plyFxMarkIdle,
    plyFxRgba: plyFxRgba,
    plyFxPalette: plyFxPalette,
    plyFxRgb: plyFxRgb,
    plyFxColorLut: plyFxColorLut,
    plyFxStrip: plyFxStrip,
    plyFxBuild: plyFxBuild,
    plyFxDrawBars: plyFxDrawBars,
    plyFxCurvePath: plyFxCurvePath,
    plyFxDrawCurve: plyFxDrawCurve,
    plyFxDraw: plyFxDraw,
    plyFxResize: plyFxResize,
    plyFxPause: plyFxPause,
    plyFxPlay: plyFxPlay,
    plyFxStop: plyFxStop,
    plyFxStart: plyFxStart
  });
})(typeof globalThis !== "undefined" ? globalThis : this);
