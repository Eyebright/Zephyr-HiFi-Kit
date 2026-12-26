"use strict";
/* Zephyr HiFi Kit · Operations Console · vanilla ES2020, no deps */

/* ---------- tiny helpers ---------- */
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
const enc = encodeURIComponent;
const esc = s => String(s ?? "").replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const clamp = (n, a, b) => Math.min(b, Math.max(a, n));
const p2 = n => I18n.number(n, { minimumIntegerDigits: 2, useGrouping: false, maximumFractionDigits: 0 });
const val = id => { const el = document.getElementById(id); return el ? el.value : ""; };
const checked = id => { const el = document.getElementById(id); return !!(el && el.checked); };
// Translate only authored UI copy; never translate values passed to esc().
const appT = (key, params) => I18n.t("app." + key, params && Object.fromEntries(Object.entries(params).map(([name, value]) => [name,
  typeof value === "number" ? I18n.number(value, /^(id|version|status)/.test(name) ? { useGrouping: false } : undefined) : value
])));
const appH = (key, params) => esc(appT(key, params));
const appN = (value, options) => I18n.number(value, options);
const appFixed = (value, digits) => appN(value, { minimumFractionDigits: digits, maximumFractionDigits: digits });
// F4: single features-namespace wrapper. terminal-center.js (tcT), library-browser.js (lbT)
// and favorites.js (fvT) each re-implemented this exact lambda; they now share this one,
// which app.js defines because index.html loads app.js before every feature file.
const featT = (key, params) => I18n.t("features." + key, params);
const VARIOUS_ARTISTS = "Various Artists";
function trackGroupArtist(track) { return (track && (track.album_group_artist || track.album_artist || track.artist)) || ""; }
function artistLabel(name) { return name === VARIOUS_ARTISTS ? appT("variousArtists") : name || ""; }

function ts(u) {
  if (u == null || u === "") return 0;
  if (typeof u === "number") return u > 1e12 ? Math.floor(u / 1000) : Math.floor(u);
  const s = String(u).trim();
  if (/^\d+$/.test(s)) { const n = Number(s); return n > 1e12 ? Math.floor(n / 1000) : n; }
  const d = Date.parse(s);
  return isNaN(d) ? 0 : Math.floor(d / 1000);
}
function fmtTime(u) {
  const t = ts(u); if (!t) return "—";
  return I18n.date(new Date(t * 1000), { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}
function ago(u) {
  const t = ts(u); if (!t) return "—";
  const s = Math.max(0, Math.floor(Date.now() / 1000) - t);
  if (s < 5) return appT("m001");
  if (s < 60) return I18n.relative(-s, "second");
  if (s < 3600) return I18n.relative(-Math.floor(s / 60), "minute");
  if (s < 86400) return I18n.relative(-Math.floor(s / 3600), "hour");
  return I18n.relative(-Math.floor(s / 86400), "day");
}
function fmtUp(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0));
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60;
  const clock = `${p2(h)}:${p2(m)}:${p2(s)}`;
  return d ? appT("uptimeDays", { count: d, clock }) : clock;
}
function fmtBytes(n) {
  n = Number(n) || 0;
  if (n < 1024) return appN(n) + " B";
  if (n < 1048576) return appFixed(n / 1024, 1) + " KB";
  if (n < 1073741824) return appFixed(n / 1048576, 1) + " MB";
  return appFixed(n / 1073741824, 2) + " GB";
}
function shortId(s) { s = String(s ?? ""); return s.length > 16 ? s.slice(0, 12) + "…" : s; }
function badge(text, kind, title) {
  const tip = title ? ` title="${esc(title)}"` : "";
  return `<span class="badge ${kind || ""}"${tip}>${esc(text)}</span>`;
}
function splitList(s) { return String(s ?? "").split(/[,，\s]+/).map(x => x.trim()).filter(Boolean); }

/* ---------- inline SVG icons ---------- */
const ICONS = {
  gauge: '<path d="M12 14l4-4"/><path d="M3.5 15a9 9 0 1117 0"/><circle cx="12" cy="14" r="1.4"/>',
  server: '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/>',
  box: '<path d="M21 8l-9-5-9 5v8l9 5 9-5V8z"/><path d="M3 8l9 5 9-5"/><path d="M12 13v8"/>',
  send: '<path d="M22 2L11 13"/><path d="M22 2l-7 20-4-9-9-4 20-7z"/>',
  key: '<circle cx="8" cy="15" r="4"/><path d="M10.8 12.2L20 3"/><path d="M16 7l3 3"/>',
  audit: '<path d="M14 3H6a2 2 0 00-2 2v14a2 2 0 002 2h12a2 2 0 002-2V9l-6-6z"/><path d="M14 3v6h6"/><path d="M9 13h6M9 17h6"/>',
  bell: '<path d="M18 8a6 6 0 10-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.7 21a2 2 0 01-3.4 0"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="M21 21l-4.3-4.3"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  minus: '<path d="M5 12h14"/>',
  x: '<path d="M18 6L6 18M6 6l12 12"/>',
  check: '<path d="M20 6L9 17l-5-5"/>',
  alert: '<path d="M12 3l10 18H2L12 3z"/><path d="M12 10v4"/><path d="M12 17.5h.01"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><path d="M12 8h.01"/>',
  cpu: '<rect x="6" y="6" width="12" height="12" rx="2"/><rect x="10" y="10" width="4" height="4"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>',
  play: '<path d="M7 4l13 8-13 8V4z"/>',
  terminal: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M7 9l3 3-3 3"/><path d="M13 15h4"/>',
  sliders: '<path d="M4 7h16M4 12h16M4 17h16"/><circle cx="9" cy="7" r="2"/><circle cx="15" cy="12" r="2"/><circle cx="7" cy="17" r="2"/>',
  refresh: '<path d="M21 12a9 9 0 11-2.6-6.4"/><path d="M21 3v6h-6"/>',
  download: '<path d="M12 3v12"/><path d="M7 10l5 5 5-5"/><path d="M4 21h16"/>',
  upload: '<path d="M12 21V9"/><path d="M7 14l5-5 5 5"/><path d="M4 3h16"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/>',
  trash: '<path d="M3 6h18"/><path d="M8 6V4a1 1 0 011-1h6a1 1 0 011 1v2"/><path d="M19 6l-1 14a2 2 0 01-2 2H8a2 2 0 01-2-2L5 6"/><path d="M10 11v6M14 11v6"/>',
  shield: '<path d="M12 2l8 4v6c0 5-3.5 8.5-8 10-4.5-1.5-8-5-8-10V6l8-4z"/>',
  unlock: '<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 017.7-1.5"/>',
  lock: '<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 018 0v4"/>',
  chevR: '<path d="M9 6l6 6-6 6"/>',
  chevL: '<path d="M15 6l-6 6 6 6"/>',
  arrowUp: '<path d="M12 19V5"/><path d="M5 12l7-7 7 7"/>',
  arrowDown: '<path d="M12 5v14"/><path d="M19 12l-7 7-7-7"/>',
  wifi: '<path d="M2 9a15 15 0 0120 0"/><path d="M5.5 12.5a10 10 0 0113 0"/><path d="M9 16a5 5 0 016 0"/><path d="M12 19.5h.01"/>',
  activity: '<path d="M22 12h-4l-3 8-6-16-3 8H2"/>',
  layers: '<path d="M12 2l10 6-10 6L2 8l10-6z"/><path d="M2 14l10 6 10-6"/>',
  branch: '<circle cx="6" cy="5" r="2.5"/><circle cx="6" cy="19" r="2.5"/><circle cx="18" cy="9" r="2.5"/><path d="M6 7.5v9"/><path d="M18 11.5c0 4-4 4.5-9 4.5"/>',
  external: '<path d="M14 4h6v6"/><path d="M20 4L10 14"/><path d="M20 14v5a1 1 0 01-1 1H5a1 1 0 01-1-1V5a1 1 0 011-1h5"/>',
  globe: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 010 18 14 14 0 010-18z"/>',
  undo: '<path d="M9 14L4 9l5-5"/><path d="M4 9h10a6 6 0 016 6v2"/>',
  power: '<path d="M12 3v8"/><path d="M6.3 6.3a8 8 0 1011.4 0"/>',
  music: '<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>',
  disc: '<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="2.5"/>',
  speaker: '<rect x="6" y="3" width="12" height="18" rx="2"/><circle cx="12" cy="14" r="3.5"/><path d="M12 7h.01"/>',
  edit: '<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 013 3L7 19l-4 1 1-4L16.5 3.5z"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  grip: '<circle cx="9" cy="6" r="1.1"/><circle cx="9" cy="12" r="1.1"/><circle cx="9" cy="18" r="1.1"/><circle cx="15" cy="6" r="1.1"/><circle cx="15" cy="12" r="1.1"/><circle cx="15" cy="18" r="1.1"/>',
  database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
  eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7z"/><circle cx="12" cy="12" r="3"/>',
  stop: '<rect x="6" y="6" width="12" height="12" rx="2"/>',
  folder: '<path d="M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2V7z"/>',
  heart: '<path d="M20.8 4.6a5.5 5.5 0 00-7.8 0L12 5.7l-1.1-1.1a5.5 5.5 0 00-7.8 7.8L12 21l8.8-8.6a5.5 5.5 0 000-7.8z"/>',
  pause: '<rect x="7" y="5" width="3.5" height="14" rx="1"/><rect x="13.5" y="5" width="3.5" height="14" rx="1"/>',
  modeSequence: '<path d="M4 7h10M4 12h10M4 17h6"/><path d="M17 9l3 3-3 3"/>',
  modeLoopAll: '<path d="M17 2l4 4-4 4"/><path d="M3 11V9a4 4 0 014-4h14"/><path d="M7 22l-4-4 4-4"/><path d="M21 13v2a4 4 0 01-4 4H3"/>',
  modeLoopOne: '<path d="M17 2l3 3-3 3"/><path d="M3 10V9a4 4 0 014-4h13"/><path d="M7 22l-3-3 3-3"/><path d="M21 14v1a4 4 0 01-4 4H4"/><path d="M12 11v4"/><path d="M11 12h1"/>',
  modeShuffle: '<path d="M16 3h5v5"/><path d="M4 20L21 3"/><path d="M21 16v5h-5"/><path d="M15 15l6 6"/><path d="M4 4l5 5"/>',
  mqa: '<path d="M3 12h3l2-6 4 12 2-6h7"/>',
  grid: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
  listView: '<path d="M9 6h12M9 12h12M9 18h12"/><path d="M4 6h.01M4 12h.01M4 18h.01"/>',
  wave: '<path d="M4 9v6M8 5v14M12 8v8M16 4v16M20 9v6"/>'
};
function icon(name, size = 16, cls = "") {
  return `<svg class="ic ${cls}" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ICONS[name] || ICONS.info}</svg>`;
}
function codecMark(kind, label, title) {
  const name = kind === "mqa" ? "mqa" : kind === "pcm" ? "refresh" : "wave";
  return `<span class="codec-icon ${kind}" title="${esc(title || label)}">${icon(name, 12)}<b>${esc(label)}</b></span>`;
}

/* ---------- domain badges ---------- */
function statusBadge(st) {
  if (st === "online") return badge(appT("m003"), "ok");
  if (st === "offline") return badge(appT("m004"), "err");
  return badge(appT("m005"), "muted");
}
function authBadge(n) { return n && n.authorized ? badge(appT("m006"), "ok") : badge(appT("m007"), "warn"); }
const SEV_ZH = { get critical() { return appT("m008"); }, get warning() { return appT("m009"); }, get info() { return appT("m010"); } };
function sevBadge(s) { return badge(SEV_ZH[s] || s || appT("m010"), s === "critical" ? "err" : s === "warning" ? "warn" : "info"); }
const JOB_ZH = {
  get queued() { return appT("m011"); }, get precheck() { return appT("m012"); }, get resolve_deps() { return appT("m013"); }, get waiting_idle() { return appT("m014"); },
  get downloading() { return appT("m015"); }, get verifying() { return appT("m016"); }, get installing() { return appT("m017"); }, get rendering_config() { return appT("m018"); },
  get enabling_units() { return appT("m019"); }, get validating() { return appT("m020"); }, get done() { return appT("m021"); }, get rollback() { return appT("m022"); },
  get rollback_verify() { return appT("m023"); }, get failed_rolledback() { return appT("m024"); }, get failed_unrecovered() { return appT("m025"); },
  get suspended() { return appT("m026"); }, get interrupted() { return appT("m027"); }, get provision() { return appT("m028"); }, get upgrade() { return appT("m029"); }, get reconcile() { return appT("m030"); }
};
const JOB_DONE = new Set(["done", "failed_rolledback", "failed_unrecovered"]);
const jobState = j => (j && (j.state || j.status)) || "queued";
const jobActive = j => !JOB_DONE.has(jobState(j));
function jobBadge(j) {
  const s = jobState(j);
  const k = s === "done" ? "ok" : s.startsWith("failed") ? "err" : (s === "suspended" || s === "interrupted") ? "warn" : "info";
  return badge(JOB_ZH[s] || s, k);
}
function phaseBadge(st) {
  const m = { pending: [appT("m031"), "muted"], running: [appT("m032"), "info"], ok: [appT("m033"), "ok"], failed: [appT("m034"), "err"], skipped: [appT("m035"), "muted"] };
  const x = m[st] || [st || appT("m031"), "muted"]; return badge(x[0], x[1]);
}
function sigModeZh(m) { return ({ enforce: appT("m036"), strict: appT("m036"), dev: appT("m037"), permissive: appT("m038"), warn: appT("m039"), off: appT("signatureOff"), disabled: appT("signatureOff") })[m] || (m || "—"); }
function catBadge(c) {
  const m = { renderer: appT("m041"), dependency: appT("m042"), tool: appT("m043"), source: appT("m044"), core: appT("m045"), audio: appT("m046"), streamer: appT("m047") };
  return badge(m[c] || c || appT("m048"), "violet");
}
function resultBadge(r) {
  const s = String(r || "").toLowerCase();
  if (["ok", "success", "allowed", "done", "pass"].includes(s)) return badge(appT("m052"), "ok");
  if (["err", "error", "failed", "denied", "rejected", "fail"].includes(s)) return badge(appT("m034"), "err");
  return badge(r || "—", "muted");
}
function alertStatusBadge(a) {
  const s = a.status;
  if (s === "open") return badge(appT("m053"), "warn");
  if (s === "ack" || s === "acked") return badge(appT("m054"), "info");
  if (s === "resolved") return badge(appT("m055"), "ok");
  return badge(s || "—", "muted");
}
function cmdStatus(c) {
  if (!c) return "pending";
  if (c.status === "ok" || c.status === "err") return c.status;
  if (c.status === "done") return c.result_status === "err" ? "err" : "ok";
  return "pending";
}

/* ---------- API layer ---------- */
function normalizeServerBase(value) {
  if (value == null || value === "") return "";
  if (typeof value !== "string" || !/^https?:\/\//i.test(value) || /[\s\\]/.test(value)) throw new Error("Invalid server base URL");
  const url = new URL(value);
  if (url.username || url.password || url.search || url.hash) throw new Error("Server base must not contain credentials, query or fragment");
  return url.href.replace(/\/+$/, "");
}
const SERVER_BASE = normalizeServerBase(globalThis.ZEPHYR_CONFIG?.serverBase);
function serverURL(path) { return SERVER_BASE + path; }
const API_BASE = serverURL("/api/v1");
function coverURL(hash, size) { return `${API_BASE}/covers/${enc(hash)}/${size}`; }
let appConnOK = true;
function paintConn() {
  const el = $("#conn"); if (!el) return;
  const ok = appConnOK, h = ok ? S.health : null;
  el.classList.toggle("ok", ok); el.classList.toggle("bad", !ok);
  const dot = el.querySelector(".sdot");
  if (dot) { dot.classList.toggle("ok", ok); dot.classList.toggle("err", !ok); dot.classList.toggle("live", ok); }
  const t = $("#conn-text"); if (t) t.textContent = ok ? appT("m056") : appT("m057");
  const security = h ? appT("m075", { value: sigModeZh(h.signature_mode), value2: h.play_gate ? appT("m073") : appT("m074") }) : "";
  const suffix = $("#conn-security");
  if (suffix) { suffix.textContent = security ? " · " + security : ""; suffix.hidden = !security; }
  const enforced = !!h && ["enforce", "strict"].includes(h.signature_mode) && h.play_gate === true;
  el.dataset.security = h ? (enforced ? "ok" : "warn") : "";
  const detail = [ok ? appT("m056") : appT("m057"), security].filter(Boolean).join(" · ");
  el.title = detail; el.setAttribute("aria-label", detail);
}
function setConn(ok) { appConnOK = !!ok; paintConn(); }
// poll 与 SSE 共用这一条连接通道：连续 CONN_DOWN_AFTER 次 tick 失败才拉横幅，
// 单次瞬时抖动只累计、不出横幅；任何一次成功（含 SSE open）立即清零。
const CONN = { fails: 0, down: false, restored: false, timer: 0 };
const CONN_DOWN_AFTER = 2;
function paintConnBanner() {
  const el = $("#conn-banner"); if (!el) return;
  if (document.body && document.body.classList) document.body.classList.toggle("conn-down", CONN.down);
  el.classList.toggle("down", CONN.down);
  el.classList.toggle("ok", CONN.restored && !CONN.down);
  el.hidden = !CONN.down && !CONN.restored;
  el.textContent = CONN.down ? appT("connLost") : CONN.restored ? appT("connRestored") : "";
}
function setConnDown(down) {
  if (CONN.down === down) return;
  CONN.down = down;
  clearTimeout(CONN.timer);
  if (!down) {
    CONN.restored = true;
    paintConnBanner();
    CONN.timer = setTimeout(() => { CONN.restored = false; paintConnBanner(); }, 2000);
    return;
  }
  CONN.restored = false;
  paintConnBanner();
}
function connFail() {
  CONN.fails++;
  if (!CONN.down && CONN.fails >= CONN_DOWN_AFTER) { setConn(false); setConnDown(true); }
}
function connOK() {
  CONN.fails = 0;
  if (CONN.down) { setConn(true); setConnDown(false); }
}

/* ---------- global scan banner ---------- */
// Incremental scans (manual or scheduled) run in server goroutines and used to
// be visible only on the settings source card that triggered them; every other
// page just felt like a stuck server. One shared-manager poll of the play-tier
// /library/scans summary feeds a sticky banner that any page can see. The tick
// never raises its own timer: re-registering under the same "scans" key stops
// the previous interval first, so double starts cannot stack.
const SCAN_BANNER_POLL_MS = 5000;
function scanPhaseText(phase) {
  return {
    starting: appT("scanPhaseStarting"), walking: appT("scanPhaseWalking"),
    writing: appT("scanPhaseWriting"), error: appT("scanPhaseError")
  }[phase] || phase || "";
}
// The banner element is created on first paint instead of living in index.html:
// an idle server must not ship an extra sticky node above every view.
function ensureScanBanner() {
  let el = $("#scan-banner");
  if (el) return el;
  if (!document.createElement) return null;
  el = document.createElement("div");
  el.setAttribute("id", "scan-banner");
  el.setAttribute("role", "status");
  el.setAttribute("aria-live", "polite");
  el.hidden = true;
  const anchor = $("#conn-banner");
  if (anchor && anchor.parentElement) anchor.parentElement.insertBefore(el, anchor.nextSibling || null);
  else if (document.body) document.body.appendChild(el);
  return el;
}
function scanBannerRow(s, withName) {
  const failed = s.phase === "error";
  const pct = s.total_estimate > 0 ? clamp(Math.round(((s.walked || 0) / s.total_estimate) * 100), 0, 100) : 0;
  const detail = failed
    ? appH("mScanFailed", { message: s.error || s.file_error || appT("m071") })
    : esc([
      s.total_estimate > 0 ? appT("scanBannerProgress", { walked: s.walked || 0, total: s.total_estimate }) : "",
      appT("scanBannerCounts", { added: s.added || 0, updated: s.updated || 0 })
    ].filter(Boolean).join(" · "));
  return `<div class="scan-banner-src${failed ? " err" : ""}">
    <div class="scan-banner-head">${icon(failed ? "alert" : "refresh", 14)}${withName ? `<b>${esc(s.name || s.source_id)}</b>` : ""}<span>${esc(scanPhaseText(s.phase))}</span><span class="scan-banner-detail">${detail}</span></div>
    <div class="scan-banner-bar${s.total_estimate > 0 ? "" : " indet"}"><i class="scan-banner-fill" data-pct="${pct}"></i></div>
  </div>`;
}
function paintScanBanner(scans) {
  if (!Array.isArray(scans) || !scans.length) {
    const el = $("#scan-banner");
    if (el) { el.hidden = true; el.innerHTML = ""; }
    return;
  }
  const el = ensureScanBanner();
  if (!el) return;
  const title = scans.length === 1
    ? appT("scanBannerOne", { name: scans[0].name || scans[0].source_id })
    : appT("scanBannerMany", { count: scans.length });
  el.innerHTML = `<div class="scan-banner-title">${icon("refresh", 15)}<span>${esc(title)}</span></div>` +
    scans.map(s => scanBannerRow(s, scans.length > 1)).join("");
  // Widths go through the style property, not a style="" attribute: the inline
  // style budget in style-guard counts template literals.
  for (const fill of el.querySelectorAll(".scan-banner-fill")) fill.style.width = (fill.getAttribute("data-pct") || "0") + "%";
  el.hidden = false;
}
async function scanBannerTick() {
  let data;
  // Network failures belong to the connection banner; this poll stays silent so
  // a flaky tick can never raise two banners for one outage.
  try { data = await api("GET", "/library/scans"); } catch (e) { return; }
  paintScanBanner(data && Array.isArray(data.scans) ? data.scans : []);
}
function startScanBanner() { poll("scans", scanBannerTick, SCAN_BANNER_POLL_MS); }

async function req(method, path, opt) {
  const o = opt || {};
  const timeout = o.timeout === undefined ? 30000 : o.timeout;
  const ctrl = timeout > 0 && typeof AbortController !== "undefined" ? new AbortController() : null;
  const timer = ctrl ? setTimeout(() => ctrl.abort(), timeout) : null;
  let r;
  try { r = await fetch(API_BASE + path, Object.assign({ method }, o, ctrl ? { signal: ctrl.signal } : {})); }
  catch (e) {
    if (ctrl && ctrl.signal.aborted) {
      const err = new Error(appT("requestTimeout"));
      err.code = "request_timeout"; err.rawMessage = "timeout";
      throw err;
    }
    setConn(false);
    const err = new Error(appT("m058"));
    err.data = e.data; err.code = e.code; err.rawMessage = e.message;
    throw err;
  }
  finally { if (timer) clearTimeout(timer); }
  setConn(true);
  const text = await r.text();
  let data = null;
  if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
  if (!r.ok) {
    let msg = data && (data.error || data.message);
    if (msg && typeof msg === "object") msg = msg.message || JSON.stringify(msg);
    const rawMessage = (typeof msg === "string" && msg) ? msg : (text ? text.slice(0, 160) : "HTTP " + r.status);
    const err = new Error(I18n.message(data, rawMessage));
    err.status = r.status; err.data = data;
    err.code = data && (data.code || (data.error && data.error.code));
    err.rawMessage = rawMessage;
    throw err;
  }
  return data;
}
const api = (method, path, body, opt) => req(method, path, Object.assign(method === "GET" || method === "HEAD" ? {} : { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body === undefined ? {} : body) }, opt || {}));
const apiForm = (path, fd, opt) => req("POST", path, Object.assign({ body: fd }, opt || {}));
// V12 (F3): the admin session, the license answer and the terminal fleet (/nodes) back several
// console surfaces each, and those surfaces used to fetch them independently. All three reads
// now run through these shared single-flight readers: overlapping callers join one in-flight
// GET, and the slot is dropped the moment the request settles, so the next read always sees the
// server's newest answer. Rejections pass through unchanged so every call site keeps its own
// conservative fallback; an authentication flip or a license activation calls the invalidate
// helper first, which discards an in-flight pre-flip read instead of handing it to a post-flip
// caller. Views keep only their derived caches (S.nodes, PB.nodes, CFG.nodes) written from here.
const SHARED_READS = { session: null, license: null, nodes: null };
function sharedRead(kind, path) {
  if (SHARED_READS[kind]) return SHARED_READS[kind];
  const read = api("GET", path).then(value => {
    if (SHARED_READS[kind] === read) SHARED_READS[kind] = null;
    return value;
  }, error => {
    if (SHARED_READS[kind] === read) SHARED_READS[kind] = null;
    throw error;
  });
  SHARED_READS[kind] = read;
  return read;
}
const readSession = () => sharedRead("session", "/settings/session");
const readLicense = () => sharedRead("license", "/license");
const readNodes = () => sharedRead("nodes", "/nodes");
const invalidateSessionRead = () => { SHARED_READS.session = null; };
const invalidateLicenseRead = () => { SHARED_READS.license = null; };
const invalidateNodesRead = () => { SHARED_READS.nodes = null; };
async function rootJson(path) {
  const r = await fetch(serverURL(path));
  if (!r.ok) {
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* non-JSON response */ }
    const err = new Error(I18n.message(data, appT("requestFailed", { status: r.status })));
    err.status = r.status; err.data = data; err.code = data && (data.code || data.error?.code);
    err.rawMessage = data?.error?.message || data?.error || data?.message || text;
    throw err;
  }
  return r.json();
}
// Exports go through fetch so a server-side refusal surfaces as a toast instead of a
// silent navigation; the object URL is revoked once the browser has taken the blob.
async function download(path, name) {
  let url = "";
  try {
    const r = await fetch(API_BASE + path, { method: "GET" });
    if (!r.ok) throw new Error(String(r.status));
    const blob = await r.blob();
    url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = name || path.split("?")[0].split("/").filter(Boolean).pop() || "download";
    document.body.appendChild(a);
    a.click();
    a.remove();
  } catch (e) {
    toast(appT("downloadFailed"), "err");
  } finally {
    if (url && typeof URL.revokeObjectURL === "function") URL.revokeObjectURL(url);
  }
}
async function copyText(text) {
  try { await navigator.clipboard.writeText(text); return true; }
  catch (e) {
    try {
      const ta = document.createElement("textarea");
      ta.value = text; ta.style.position = "fixed"; ta.style.opacity = "0";
      document.body.appendChild(ta); ta.select();
      const ok = document.execCommand("copy"); ta.remove(); return ok;
    } catch (e2) { return false; }
  }
}
function b64utf8(s) {
  const bytes = new TextEncoder().encode(s); let bin = "";
  for (let i = 0; i < bytes.length; i += 8192) bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 8192));
  return btoa(bin);
}

/* ---------- toasts ---------- */
let toastSeq = 0;
const toastUndos = new Map();
function toast(msg, kind = "info", opts = {}) {
  const root = $("#toast-root"); if (!root) return;
  while (root.children.length >= 4) removeToast(root.firstElementChild.dataset.tid, true);
  const tid = "t" + (++toastSeq);
  const el = document.createElement("div");
  el.className = "toast " + kind; el.dataset.tid = tid;
  const ic = kind === "ok" ? "check" : kind === "err" ? "alert" : kind === "warn" ? "alert" : "info";
  el.innerHTML = `<span class="t-ic">${icon(ic, 16)}</span><div class="t-msg">${esc(msg)}</div>` +
    (opts.undo ? `<button class="t-undo" data-act="toast-undo" data-tid="${tid}">${esc(opts.undoText || appT("m060"))}</button>` : "") +
    `<button class="t-x" data-act="toast-close" data-tid="${tid}" aria-label="${appH("m040")}">${icon("x", 14)}</button>`;
  root.appendChild(el);
  if (opts.undo) toastUndos.set(tid, opts.undo);
  el._timer = setTimeout(() => removeToast(tid), opts.undo ? 9000 : 4200);
}
function removeToast(tid, instant) {
  const el = $(`#toast-root .toast[data-tid="${tid}"]`); if (!el) return;
  clearTimeout(el._timer); toastUndos.delete(tid);
  if (instant) { el.remove(); return; }
  el.classList.add("out"); setTimeout(() => el.remove(), 220);
}

/* ---------- UI layers and the browser back stack ----------
   Every drawer, modal (the player console included) and confirm layer mirrors
   itself into a history entry, so the browser back key closes exactly one
   layer. Detail pages (专辑页、歌单页) and the album→文件夹 jump take over the
   same content region instead of covering it, so they stack a "page" layer that
   carries the position to hand back — see navLocation below. The entry carries
   its stack depth; the popstate handler reconciles the open layers against that
   depth, which makes a gesture close and the resulting popstate converge without
   a second counter. Programmatic closes drop their entry with history.go(-1) up
   front, so a later back never double-closes; a pending traversal swallowed by a
   quick re-open simply never fires, and the pushed entry already carries the
   fresh depth. */
const uiLayers = [];
function uiHistoryOn() {
  return typeof history !== "undefined" && typeof history.pushState === "function" &&
    typeof history.go === "function" && typeof window !== "undefined" &&
    typeof window.addEventListener === "function";
}
function uiPushLayer(layer) {
  const entry = typeof layer === "string" ? { kind: layer } : layer;
  uiLayers.push(entry);
  if (uiHistoryOn()) {
    try { history.pushState({ ui: { kind: entry.kind, depth: uiLayers.length } }, ""); } catch (e) { /* sandboxed history: layers keep their close buttons */ }
  }
}
function uiReplaceLayer(kind) {
  if (!uiLayers.length) return uiPushLayer(kind);
  uiLayers[uiLayers.length - 1] = { kind: kind };
  if (uiHistoryOn()) {
    try { history.replaceState({ ui: { kind: kind, depth: uiLayers.length } }, ""); } catch (e) { /* same degradation as push */ }
  }
}
function uiDropLayer(kinds) {
  for (let i = uiLayers.length - 1; i >= 0; i--) {
    if (kinds.indexOf(uiLayers[i].kind) >= 0) {
      uiLayers.splice(i, 1);
      if (uiHistoryOn()) { try { history.go(-1); } catch (e) { /* stale entry: the popstate walker repairs it */ } }
      return true;
    }
  }
  return false;
}
function uiCloseLayerDom(layer) {
  const kind = layer && layer.kind;
  if (kind === "modal" || kind === "player") closeModalDom();
  else if (kind === "drawer") closeDrawerDom();
  else if (kind === "confirm") closeConfirmDom(false);
  else if (kind === "page") navApply(layer.restore);
}
if (uiHistoryOn()) window.addEventListener("popstate", ev => {
  const st = ev && ev.state && ev.state.ui;
  const depth = st && typeof st.depth === "number" ? st.depth : 0;
  if (depth > uiLayers.length) {
    // A forward walk into stale entries (a programmatic close already dropped
    // the layer): keep stepping back until the position matches the screen.
    if (uiHistoryOn()) { try { history.go(-(depth - uiLayers.length)); } catch (e) { /* best effort */ } }
    return;
  }
  while (uiLayers.length > depth) uiCloseLayerDom(uiLayers.pop());
});

/* ---------- page layers ----------
   抽屉与弹层盖在页面上，详情页却接管同一块内容区：专辑页、歌单页、「打开文件夹」
   都会把用户原来那一屏换掉。这三种跳转各压一层「page」，存下离开时的位置，于是
   浏览器返回键、侧滑手势和页面里的「返回」按钮能把那一屏原样交还——navPopPage 是
   它们唯一的出口，栈不会有两处真值。位置按值记录：下钻会把同一标签的 frames 整个
   换掉，只留一个引用的话，交还时拿到的已经是新路径。 */
function navCloneStates(src) {
  const out = {};
  for (const key of Object.keys(src || {})) {
    const state = src[key] || {};
    out[key] = Object.assign({}, state, { frames: (state.frames || []).slice() });
  }
  return out;
}
function navLocation() {
  return {
    view: S.view, libTab: S.libTab,
    frames: typeof lbState === "function" ? lbState().frames.slice() : [],
    states: navCloneStates(typeof LB === "undefined" ? null : LB.states),
    alb: { artist: ALB.artist, album: ALB.album, copies: ALB.copies, hidden: ALB.hidden, origin: ALB.origin },
    pld: { id: PLD.id, origin: PLD.origin },
  };
}
function navApply(loc) {
  if (!loc) return;
  if (typeof LB !== "undefined") LB.states = navCloneStates(loc.states);
  // 只交还身份，内容重新读：与「返回」按钮原本的代价一致，省下的是一条会各自漂移的缓存。
  ALB.artist = loc.alb.artist; ALB.album = loc.alb.album; ALB.copies = loc.alb.copies;
  ALB.hidden = loc.alb.hidden; ALB.origin = loc.alb.origin;
  ALB.tracks = []; ALB.loaded = false; ALB.error = null; ALB.sel.clear(); ALB.seq++;
  PLD.id = loc.pld.id; PLD.origin = loc.pld.origin; PLD.detail = null; PLD.seq++;
  return detailRestore(loc);
}
function navPushPage(loc) { uiPushLayer({ kind: "page", restore: loc }); }
function navPopPage() {
  for (let i = uiLayers.length - 1; i >= 0; i--) {
    if (uiLayers[i].kind !== "page") continue;
    const layer = uiLayers.splice(i, 1)[0];
    if (uiHistoryOn()) { try { history.go(-1); } catch (e) { /* stale entry: the popstate walker repairs it */ } }
    navApply(layer.restore);
    return true;
  }
  return false;
}
/* 「打开文件夹」之后，文件夹这一屏没有别的线索指向那张专辑，所以面包屑上面挂一行。
   栈里最上面那一层 page 若带着专辑身份，它就是这一屏该还回去的地方。 */
function navPageAlbum() {
  for (let i = uiLayers.length - 1; i >= 0; i--) {
    const layer = uiLayers[i];
    if (layer.kind !== "page") continue;
    const alb = layer.restore && layer.restore.alb;
    return alb && alb.album ? alb : null;
  }
  return null;
}

/* ---------- confirm dialog ---------- */
let confirmResolve = null;
function confirmDlg({ title = appT("m061"), message = "", okText = appT("m062"), danger = true } = {}) {
  return new Promise(res => {
    confirmResolve = res;
    $("#confirm-root").innerHTML = `
      <div class="confirm-backdrop" data-act="confirm-backdrop">
        <div class="confirm ${danger ? "" : "safe"}" role="dialog" aria-modal="true" aria-label="${esc(title)}">
          <div class="c-ic">${icon(danger ? "alert" : "info", 22)}</div>
          <div class="c-title">${esc(title)}</div>
          <div class="c-msg">${esc(message)}</div>
          <div class="c-btns">
            <button class="btn ghost" data-act="confirm-cancel">${appH("m063")}</button>
            <button class="btn ${danger ? "danger" : "primary"}" data-act="confirm-ok">${esc(okText)}</button>
          </div>
        </div>
      </div>`;
    uiPushLayer("confirm");
  });
}
function closeConfirmDom(v) {
  if (!confirmResolve) return;
  const r = confirmResolve; confirmResolve = null;
  $("#confirm-root").innerHTML = ""; r(v);
}
function closeConfirm(v) {
  if (!confirmResolve) return;
  uiDropLayer(["confirm"]);
  closeConfirmDom(v);
}

/* ---------- modal ---------- */
let modalOnClose = null;
let modalSeq = 0;
function openModal(title, body, foot = "", opts = {}) {
  const kind = opts.fullscreen ? "player" : "modal";
  const top = uiLayers.length ? uiLayers[uiLayers.length - 1].kind : "";
  const replace = top === "modal" || top === "player";
  closeModalDom();
  modalSeq++;
  modalOnClose = opts.onClose || null;
  $("#modal-root").innerHTML = `
    <div class="modal-backdrop${opts.fullscreen ? " fullscreen-modal" : ""}" data-act="modal-backdrop">
      <div class="modal ${opts.narrow ? "narrow" : ""}${opts.fullscreen ? " fullscreen-modal" : ""}" role="dialog" aria-modal="true">
        <div class="modal-head">
          <div class="m-title">${title}</div>
          <button class="icon-btn" data-act="modal-close" aria-label="${appH("m040")}">${icon("x", 18)}</button>
        </div>
        <div class="modal-body">${body}</div>
        ${foot ? `<div class="modal-foot">${foot}</div>` : ""}
      </div>
    </div>`;
  if (replace) uiReplaceLayer(kind); else uiPushLayer(kind);
}
function setModalBody(html) { const b = $(".modal-body"); if (!b) return; const st = b.scrollTop; b.innerHTML = html; b.scrollTop = st; }
function setModalFoot(html) {
  let f = $(".modal-foot");
  if (!f && html) { const m = $(".modal"); if (m) m.insertAdjacentHTML("beforeend", `<div class="modal-foot"></div>`); f = $(".modal-foot"); }
  if (f) f.innerHTML = html;
}
function closeModalDom() {
  const root = $("#modal-root");
  if (!root || !root.firstElementChild) { modalOnClose = null; return; }
  const cb = modalOnClose; modalOnClose = null;
  root.innerHTML = "";
  if (cb) { try { cb(); } catch (e) { /* cleanup best-effort */ } }
}
function closeModal() {
  // Bump the sequence before anything else: in-flight modal work (the upload
  // review, wizard fetches) compares against it and must drop even when the
  // root is already empty in this DOM model.
  modalSeq++;
  uiDropLayer(["modal", "player"]);
  closeModalDom();
}

/* ---------- drawer ---------- */
let drawerOnClose = null, drawerCtx = null;
function openDrawer(title, sub, body, foot = "", opts = {}) {
  const top = uiLayers.length ? uiLayers[uiLayers.length - 1].kind : "";
  const replace = top === "drawer";
  closeDrawerDom();
  drawerOnClose = opts.onClose || null;
  drawerCtx = opts.ctx || null;
  if (typeof renderSidebarNav === "function") renderSidebarNav(true);
  const back = opts.back ? `<button class="icon-btn" data-act="${esc(opts.back.act)}" data-id="${esc(opts.back.id)}" title="${appH("m064")}" aria-label="${appH("m064")}">${icon("chevL", 18)}</button>` : "";
  $("#drawer-root").innerHTML = `
    <div class="drawer-backdrop" data-act="drawer-backdrop"></div>
    <div class="drawer${opts.wide ? " drawer-wide" : ""}" role="dialog" aria-modal="true">
      <div class="drawer-head">
        ${back}
        <div class="u-flex1">
          <div class="d-title">${title}</div>
          ${sub ? `<div class="d-sub truncate">${sub}</div>` : ""}
        </div>
        <button class="icon-btn" data-act="drawer-close" aria-label="${appH("m040")}">${icon("x", 18)}</button>
      </div>
      <div class="drawer-body">${body}</div>
      ${foot ? `<div class="drawer-foot">${foot}</div>` : ""}
    </div>`;
  if (replace) uiReplaceLayer("drawer"); else uiPushLayer("drawer");
}
function setDrawerBody(html) { const b = $(".drawer-body"); if (!b) return; const st = b.scrollTop; b.innerHTML = html; b.scrollTop = st; }
function setDrawerFoot(html) {
  let f = $(".drawer-foot");
  if (!f && html) { const d = $(".drawer"); if (d) d.insertAdjacentHTML("beforeend", `<div class="drawer-foot"></div>`); f = $(".drawer-foot"); }
  if (f) f.innerHTML = html;
}
function setDrawerTitle(title, sub) {
  const t = $(".d-title"); if (t) t.innerHTML = title;
  const s = $(".d-sub"); if (s && sub !== undefined) s.innerHTML = sub;
}
function closeDrawerDom() {
  const root = $("#drawer-root");
  ["node:poll", "os:cmd", "net:cmd", "job:poll"].forEach(stopPoll);
  if (!root || !root.firstElementChild) { drawerOnClose = null; drawerCtx = null; return; }
  const cb = drawerOnClose; drawerOnClose = null; drawerCtx = null;
  root.innerHTML = "";
  if (typeof renderSidebarNav === "function") renderSidebarNav(true);
  if (cb) { try { cb(); } catch (e) { /* cleanup best-effort */ } }
}
function closeDrawer() {
  uiDropLayer(["drawer"]);
  closeDrawerDom();
}

/* ---------- poll manager (no leaked intervals) ---------- */
const polls = new Map();
function poll(key, fn, ms, immediate = false) {
  stopPoll(key);
  const run = () => {
    if (document.hidden) return;
    try { const p = fn(); if (p && p.catch) p.catch(() => {}); } catch (e) { /* tick errors are non-fatal */ }
  };
  polls.set(key, setInterval(run, ms));
  // The first tick paints regardless of tab visibility; only later ticks idle
  // while hidden, so a backgrounded tab never shows a stale connecting state.
  if (immediate) { try { const p = fn(); if (p && p.catch) p.catch(() => {}); } catch (e) { /* non-fatal */ } }
}
function stopPoll(key) { const t = polls.get(key); if (t !== undefined) { clearInterval(t); polls.delete(key); } }
function stopPrefix(pre) { for (const k of Array.from(polls.keys())) if (k.startsWith(pre)) stopPoll(k); }

/* ---------- app state ---------- */
const S = {
  view: "overview", search: "",
  health: null, metrics: null,
  nodes: [], apps: [], boms: [], pubBoms: [], jobs: [], rollouts: [], alerts: [], keys: [], license: null, audit: [],
  nodeApps: {}, nodeOs: {}, nodePlay: {}, nodeQueue: {}, nodeSvc: {}, nodeDevs: {}, nodePower: {}, nodeSystem: {},
  nodeFilter: "all", nodeSort: { key: "alias", dir: 1 }, sel: new Set(),
  alertFilter: "open", auditFilter: "all",
  mounts: [], tracks: [], tracksError: false, playlistsError: false, libMount: "", play: {},
  aptApps: [], aptSources: [],
  libTab: "albums", playlists: [], sysOpen: false,
  upd: { server: null, policy: null, fleet: null, manifest: null, disabled: false, busy: false }
};
const NAV = [
  { id: "overview", get name() { return appT("m065"); }, icon: "home" },
  { id: "library", get name() { return appT("m066"); }, icon: "library" },
  { id: "favorites", get name() { return appT("navFavorites"); }, icon: "heart" },
  { id: "playlists", get name() { return appT("navPlaylists"); }, icon: "layers" },
  { id: "settings", get name() { return appT("m069"); }, icon: "settings" }
];

/* ---------- shared builders ---------- */
function empty(ic, line, cta = "", sm = false) {
  return `<div class="empty ${sm ? "sm" : ""}"><div class="e-ic">${icon(ic, sm ? 20 : 26)}</div><div class="e-line">${esc(line)}</div>${cta}</div>`;
}
function secHead(title, right = "") { return `<div class="sec-head"><div class="sec-title">${title}</div><div class="spacer"></div>${right}</div>`; }
function meter(label, pct, valText, color = "") {
  const p = clamp(Number(pct) || 0, 0, 100);
  return `<div class="meter"><div class="m-top"><span>${esc(label)}</span><span class="m-val">${esc(valText)}</span></div><div class="m-track"><div class="m-fill ${color}" style="width:${p}%"></div></div></div>`;
}
function kvRow(k, v) { return `<div class="k">${esc(k)}</div><div class="v">${v}</div>`; }
function kpi(label, num, color, ic, sub = "", link = null) {
  const inner = `<div class="k-top">${icon(ic, 15)}<span class="k-lbl">${esc(label)}</span></div><div class="k-num">${esc(typeof num === "number" ? appN(num) : num)}${sub ? ` <small>${esc(sub)}</small>` : ""}</div>`;
  if (link) return `<button type="button" class="kpi kpi-link" data-act="${esc(link.act)}" data-tab="${esc(link.tab)}" style="--kc:var(--${color})" title="${esc(label)}">${inner}</button>`;
  return `<div class="kpi" style="--kc:var(--${color})">${inner}</div>`;
}
function hit(...fields) {
  const q = S.search.trim().toLowerCase();
  if (!q) return true;
  return fields.some(f => String(f ?? "").toLowerCase().includes(q));
}
function viewError(e) {
  // A 401 from a play-scoped endpoint means this device has no grant: the pairing
  // gate replaces the error card so every view converges on the same screen.
  if (e && e.code === "play_pairing_required" && typeof pairDenied === "function") { void pairDenied(viewErrorCard); return; }
  viewErrorCard(e);
}
function viewErrorCard(e) {
  $("#view").innerHTML = `<div class="card">${empty("alert", appT("m070") + ((e && e.message) || appT("m071")), `<button class="btn primary" data-act="refresh-view">${icon("refresh", 15)} ${appH("m072")}</button>`)}</div>`;
}

/* ---------- routing ---------- */
function shellFor(v) {
  if (v === "settings") return shellSettings();
  // The 播放设备 page carries both halves: the output chooser a phone needs, and the
  // terminal workspace that manages every node and device. The topology map renders over
  // them and reuses the same data, so it must not add a third read.
  if (v === "devices") return (typeof shellTopology === "function" ? shellTopology() : "") + shellNodes();
  return ({ overview: shellOverview, library: shellLibrary, keys: shellKeys, audit: shellAudit }[v] || shellOverview)();
}
async function refreshFor(v, silent) {
  try {
    if (v === "overview") await refreshOverview();
    else if (v === "library") await refreshLibrary();
    else if (v === "settings") await refreshSettings();
    // The chooser half repaints from the player-bar refresh, so this must not force a
    // second /nodes read on every poll round. Map mode folds that read into the aggregate.
    else if (v === "devices") { await (typeof refreshDevicesView === "function" ? refreshDevicesView() : refreshTerminalCenter()); await refreshPlayerBar(); }
    else if (v === "keys") await refreshKeys();
    else if (v === "audit") await refreshAudit();
  } catch (e) { if (!silent) viewError(e); }
}
function refreshCurrent() { return refreshFor(S.view, true); }
function setView(v) {
  if (v === "keys") { openSettings("authorization"); return; }
  if (v === "catalog") { openSettings("packages"); return; }
  if (v === "nodes") v = "devices";
  stopPrefix("view:");
  cleanupOverview();
  cleanupTerminalCenter();
  closeModal(); closeDrawer();
  S.view = v; S.search = ""; S.sel.clear();
  const gs = $("#global-search"); if (gs) gs.value = "";
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  const el = $("#view");
  el.dataset.view = v;
  el.innerHTML = shellFor(v);
  el.classList.remove("view-enter"); void el.offsetWidth; el.classList.add("view-enter");
  setTimeout(() => el.classList.remove("view-enter"), 1000);
  refreshFor(v);
  if (v === "overview") {
    paintOverview();
    refreshListening();
    poll("view:main", refreshOverview, 15000);
    poll("view:listening", refreshListening, 30000);
  }
  else if (v === "devices" && typeof startTerminalTaskPolling === "function") startTerminalTaskPolling();
  else if (v === "library") poll("view:main", () => refreshLibraryLive(), 3000);
}

/* ---------- global live tick ---------- */
// Alerts and terminal OS update state are management reads: a play session asking for
// them would only write a denial into the operation log on every poll.
function canManage() { return typeof settingsAdmin !== "function" || settingsAdmin(); }
// F9: globalTick, refreshOverview and refetchAlerts all fetch /alerts concurrently.
// Each fetch claims the next sequence number when it starts; a response only lands
// in S.alerts while it is still the newest claim, so a slow stale poll can never
// overwrite a newer ack/resolve refetch (or vice versa).
let alertsSeq = 0;
function adoptAlerts(al, seq) {
  if (seq !== alertsSeq) return false;
  S.alerts = Array.isArray(al) ? al : [];
  paintBell();
  if (drawerCtx && drawerCtx.kind === "alerts") paintAlerts();
  if (S.view === "overview") paintOverviewKpis();
  return true;
}
async function globalTick() {
  try {
    const h = await api("GET", "/health");
    S.health = h;
    const bv = $("#brand-ver"); if (bv) bv.textContent = h && h.version ? ("v" + h.version) : "v—";
    connOK();
    paintConn();
  } catch (e) {
    // HTTP 错误说明服务端还在应答，只有网络层失败才计入断线通道。
    if (e && e.status) connOK(); else connFail();
  }
  if (!canManage()) { alertsSeq++; S.alerts = []; paintBell(); return; }
  const seq = ++alertsSeq;
  try {
    adoptAlerts(await api("GET", "/alerts"), seq);
  } catch (e) { /* non-fatal */ }
}
function paintBell() {
  const open = S.alerts.filter(a => a.status === "open").length;
  const el = $("#bell-count");
  if (el) { el.textContent = open > 99 ? appN(99) + "+" : appN(open); el.classList.toggle("hidden", open === 0); }
}

/* ================= OVERVIEW ================= */
// Listening filters and playback target deliberately have separate state.
const OV = {
  days: 7, data: null, error: "", statsBusy: false, statsSeq: 0,
  epoch: 0, busy: false, loaded: false, newAlbumsError: false, playlistsError: false, nodesError: false,
  // The overview reads the lightweight new-albums/stats endpoints instead of
  // the whole /tracks dump; the library only loads when a view needs it.
  newAlbums: [], newAlbumsUnknown: 0,
  recentMore: false, addedMore: false, recentTab: "tracks",
  // The resume entry is a one-shot read of the server queue, so it needs its own
  // busy flag: a double click must not open two player consoles.
  resumeBusy: false
};
function cleanupOverview() {
  OV.epoch++; OV.statsSeq++;
  OV.busy = OV.statsBusy = OV.resumeBusy = false;
  Object.assign(HIST, { open: false, rows: [], offset: 0, done: false, busy: false, error: "" });
  OV.data = null; OV.error = ""; OV.loaded = false;
  OV.nodesError = OV.newAlbumsError = OV.playlistsError = false;
  OV.newAlbums = []; OV.newAlbumsUnknown = 0;
}
function shellOverview() {
  return `<header class="ov-head">
      <div><div class="ov-eyebrow">YOUR LISTENING ROOM</div><h1 id="ov-greeting">${appH("m065")}</h1></div>
    </header>
    <div class="kpis ov-kpis ov-lib-stats stagger" style="--i:0" id="ov-lib-stats"></div>
    <section class="card ov-section mt16 stagger" style="--i:1" id="ov-recent"></section>
    <div class="ov-filters ov-filters-below mt16"><div id="ov-stat-note" class="ov-note" role="status"></div><div class="chips" aria-label="${appH("m080")}">${[[1, appT("m076")], [7, appT("m077")], [30, appT("m078")]].map(([d, label]) => `<button class="chip ${OV.days === d ? "active" : ""}" data-act="ov-days" data-days="${d}" aria-pressed="${OV.days === d}">${esc(label)}</button>`).join("")}</div>
    </div>
    <div class="kpis ov-kpis stagger" style="--i:2" id="ov-kpis"></div>
    <div class="grid cols-2 mt16 ov-tastes">
      <section class="card stagger" style="--i:3" id="ov-genres"></section>
      <section class="card stagger" style="--i:4" id="ov-artists"></section>
    </div>
    <section class="card mt16" id="ov-favorites" aria-label="${appH("m083")}"></section>
    <section class="card mt16 ov-shortcuts" id="ov-playlists"></section>
    <section class="card mt16 ov-system" id="ov-sys"></section>`;
}
async function refreshOverview() {
  if (S.view !== "overview" || OV.busy) return;
  OV.busy = true;
  const epoch = OV.epoch;
  // F9: the alerts fetch joins the shared sequence so a globalTick response that
  // lands later cannot overwrite this newer overview snapshot (or vice versa).
  const alertSeq = canManage() ? ++alertsSeq : 0;
  try {
    // Home must not drag the whole catalog on screen: new-albums and stats are
    // precomputed server-side, /tracks loads only when a view needs it.
    const [nodes, newAlbums, stats, playlists, metrics, jobs, alerts] = await Promise.all([
      readNodes().catch(() => null), api("GET", "/library/new-albums").catch(() => null),
      api("GET", "/library/stats").catch(() => null),
      api("GET", "/playlists").catch(() => null), rootJson("/metrics/server").catch(() => null),
      api("GET", "/jobs").catch(() => null), canManage() ? api("GET", "/alerts").catch(() => null) : Promise.resolve(null)
    ]);
    OV.newAlbumsError = !newAlbums || !Array.isArray(newAlbums.items);
    OV.lib = stats && typeof stats === "object" ? stats : null;
    if (S.view !== "overview" || epoch !== OV.epoch) return;
    OV.nodesError = !Array.isArray(nodes); OV.playlistsError = !Array.isArray(playlists);
    if (Array.isArray(nodes)) S.nodes = nodes;
    if (newAlbums && Array.isArray(newAlbums.items)) {
      OV.newAlbums = newAlbums.items;
      OV.newAlbumsUnknown = Number(newAlbums.unknown_added) || 0;
    } else {
      OV.newAlbums = []; OV.newAlbumsUnknown = 0;
    }
    if (Array.isArray(playlists)) {
      S.playlists = playlists;
      if (typeof refreshSidebarPlaylists === "function") refreshSidebarPlaylists();
    }
    S.metrics = metrics;
    if (Array.isArray(jobs)) S.jobs = jobs;
    if (Array.isArray(alerts) && alertSeq === alertsSeq) S.alerts = alerts;
    OV.loaded = true;
    paintBell(); paintOverview();
    if (typeof refreshFavoritePreview === "function") refreshFavoritePreview();
    // OS update state is a management read: asking for it from a play session would
    // only add a denial to the operation log on every overview refresh. Power verbs
    // are not read here at all any more - the home page has no power control, so the
    // only pages that need them are the ones that ask for the node they concern.
    const updates = canManage() ? await Promise.all(S.nodes.filter(n => n.status === "online").map(async n =>
      [n.node_id, await api("GET", `/nodes/${enc(n.node_id)}/osupdates`).catch(() => null)])) : [];
    if (S.view !== "overview" || epoch !== OV.epoch) return;
    for (const [id, o] of updates) if (o) S.nodeOs[id] = o;
    paintSysStrip();
  } finally { if (epoch === OV.epoch) OV.busy = false; }
}
async function refreshListening(force = false) {
  if (S.view !== "overview" || (OV.statsBusy && !force)) return;
  const seq = ++OV.statsSeq, epoch = OV.epoch;
  const days = OV.days;
  OV.statsBusy = true;
  if (force) { OV.data = null; OV.error = ""; paintListening(); }
  try {
    const d = await api("GET", `/listening?days=${days}`);
    if (epoch !== OV.epoch || seq !== OV.statsSeq || S.view !== "overview") return;
    if (!d || !["listen_ms", "track_count", "album_count", "artist_count", "unmeasured_plays"].every(k => typeof d[k] === "number" && Number.isFinite(d[k]) && d[k] >= 0)
      || !["genres", "artists", "recent_albums"].every(k => Array.isArray(d[k]))) throw new Error(appT("m084"));
    OV.data = d; OV.error = "";
  } catch (e) {
    if (epoch !== OV.epoch || seq !== OV.statsSeq || S.view !== "overview") return;
    OV.data = null; OV.error = e.message || appT("m085");
  } finally {
    if (epoch === OV.epoch && seq === OV.statsSeq && S.view === "overview") { OV.statsBusy = false; paintListening(); }
  }
}
function ovSetDays(days) {
  if (![1, 7, 30].includes(days) || days === OV.days) return;
  OV.days = days; OV.recentMore = false;
  $$("[data-act='ov-days']").forEach(b => { const on = Number(b.dataset.days) === days; b.classList.toggle("active", on); b.setAttribute("aria-pressed", String(on)); });
  refreshListening(true);
}
function paintOverview() { paintLibStats(); paintListening(); paintOvPlaylists(); paintSysStrip(); if (typeof paintFavoritePreview === "function") paintFavoritePreview(); }
function paintListening() {
  paintOverviewKpis(); paintOvRecent(); paintOvTastes();
}
function fmtListen(ms) {
  const sec = Math.floor(Math.max(0, Number(ms) || 0) / 1000);
  if (sec < 60) return appT("listenSeconds", { count: sec });
  const min = Math.floor(sec / 60);
  return min < 60 ? appT("listenMinutes", { count: min }) : appT("listenHours", { hours: Math.floor(min / 60), minutes: min % 60 });
}
function ovRetry(act = "ov-retry") { return `<button class="btn xs ghost" data-act="${act}">${icon("refresh", 12)} ${appH("m072")}</button>`; }
function ovStatEmpty() { return empty(OV.error ? "alert" : "clock", OV.error ? appT("m093") : appT("m094"), OV.error ? ovRetry() : "", true); }
function paintLibStats() {
  const el = $("#ov-lib-stats"); if (!el) return;
  const L = OV.lib || {};
  const tile = (key, label, tab, ic) => kpi(label, Number.isFinite(L[key]) ? L[key] : "—", "cyan", ic, "", { act: "xp-lib-tab", tab });
  el.innerHTML = tile("tracks", appT("ovLibTracks"), "tracks", "music") +
    tile("albums", appT("ovLibAlbums"), "albums", "disc") +
    tile("artists", appT("ovLibArtists"), "artists", "music") +
    tile("genres", appT("ovLibGenres"), "genres", "layers");
}
function paintOverviewKpis() {
  const el = $("#ov-kpis"); if (!el) return;
  const d = OV.data;
  el.innerHTML = kpi(d && d.unmeasured_plays ? appT("m095") : appT("m096"), d ? (!d.listen_ms && d.unmeasured_plays ? appT("m097") : fmtListen(d.listen_ms)) : "—", "amber", "clock") +
    kpi(appT("m098"), d ? d.track_count : "—", "amber", "music") +
    kpi(appT("m099"), d ? d.album_count : "—", "amber", "disc") +
    kpi(appT("m100"), d ? d.artist_count : "—", "amber", "music");
  const note = $("#ov-stat-note");
  if (note) note.innerHTML = OV.error ? `<span class="txt-gold">${appH("m101", { message: OV.error })}</span> ${ovRetry()}` :
    d ? `${appH(OV.days === 1 ? "listeningLeadToday" : "listeningLeadDays", { count: OV.days })}${d.unmeasured_plays > 0 ? `<span class="ov-unmeasured">${appH("m104", { value: d.unmeasured_plays })}</span>` : ""}` : appH("m094");
}
// ovLibAlbumCount mirrors the server's album grouping: distinct album plus
// album artist, ignoring tracks without an album tag.
function ovLibAlbumCount(tracks) {
  const seen = new Set();
  for (const t of tracks) {
    if (t.album) seen.add(JSON.stringify([trackGroupArtist(t), t.album]));
  }
  return seen.size;
}
function paintOvTastes() {
  const genres = $("#ov-genres"), artists = $("#ov-artists"); if (!genres || !artists) return;
  const gh = secHead(icon("disc", 17) + appH("m108"), `<span class="hint">${appH("m109")}</span>`);
  const ah = secHead(icon("music", 17) + appH("m110"), `<span class="hint">${appH("m111")}</span>`);
  const d = OV.data;
  if (!d) { genres.innerHTML = gh + ovStatEmpty(); artists.innerHTML = ah + ovStatEmpty(); return; }
  const nonnegative = v => Math.max(0, Number(v) || 0);
  const sorted = d.genres.slice().sort((a, b) => nonnegative(b.listen_ms) - nonnegative(a.listen_ms));
  const known = sorted.filter(g => g.name && !["未分类", "未知"].includes(g.name));
  const unknown = sorted.filter(g => !g.name || ["未分类", "未知"].includes(g.name)).reduce((n, g) => n + nonnegative(g.listen_ms), 0);
  const total = sorted.reduce((n, g) => n + nonnegative(g.listen_ms), 0);
  const segments = known.slice(0, 5).map(g => ({ name: g.name, ms: nonnegative(g.listen_ms) }));
  const other = known.slice(5).reduce((n, g) => n + nonnegative(g.listen_ms), 0);
  if (other) segments.push({ get name() { return appT("m112"); }, ms: other });
  if (unknown) segments.push({ get name() { return appT("m113"); }, ms: unknown, unknown: true });
  const colors = ["#f6a821", "#d9bd7b", "#a79062", "#817658", "#c78641", "#6b7280"];
  genres.innerHTML = gh + (total ? `<div class="ov-genre-bar" aria-label="${appH("m114")}">${segments.map((g, i) => `<span style="width:${g.ms / total * 100}%;background:${g.unknown ? "#485363" : colors[i % colors.length]}" title="${esc(g.name)} ${appFixed(g.ms / total * 100, 1)}%"></span>`).join("")}</div><div class="ov-genre-legend">${segments.map((g, i) => `<div><i style="background:${g.unknown ? "#485363" : colors[i % colors.length]}"></i><span class="truncate">${esc(g.name)}</span><b class="mono">${appFixed(g.ms / total * 100, 1)}%</b></div>`).join("")}</div>` : empty("disc", d.unmeasured_plays ? appT("m115") : appT("m116"), "", true));
  const rank = d.artists.slice().sort((a, b) => nonnegative(b.listen_ms) - nonnegative(a.listen_ms)).filter(a => nonnegative(a.listen_ms) > 0).slice(0, 5);
  artists.innerHTML = ah + (rank.length ? `<ol class="ov-rank">${rank.map((a, i) => `<li><span class="ov-rank-num mono">${p2(i + 1)}</span><div class="ov-rank-main"><div><span class="truncate">${esc(a.name || appT("m117"))}</span><span class="ov-rank-value">${appH("m118", { value: fmtListen(a.listen_ms), count: nonnegative(a.track_count) })}</span></div><div class="ov-rank-track"><span style="width:${nonnegative(a.listen_ms) / nonnegative(rank[0].listen_ms) * 100}%"></span></div></div></li>`).join("")}</ol>` : empty("music", d.unmeasured_plays ? appT("m119") : appT("m120"), "", true));
}
/* Album grids are auto-fill, so their column count follows the container width and a fixed
   card count leaves holes at the end of the last row. The mounted grid is the only thing that
   knows the resolved count (its media queries included), so measure it and let it drive the
   slice length or the request size instead of a constant. */
const GRID_COLUMNS = {};
function gridColumnCount(el) {
  if (!el || typeof window === "undefined" || typeof window.getComputedStyle !== "function") return 0;
  let tracks = "";
  try { tracks = window.getComputedStyle(el).gridTemplateColumns || ""; } catch (e) { return 0; }
  if (!tracks || tracks === "none") return 0;
  const cols = tracks.trim().split(/\s+/).filter(w => parseFloat(w) > 0).length;
  return cols > 0 ? cols : 0;
}
// Remember the last count per grid so a request issued before its grid is mounted (the first
// expand, an album hop) still uses the width the page had when it was last on screen.
function gridColumns(key, el) {
  const cols = gridColumnCount(el);
  if (cols) GRID_COLUMNS[key] = cols;
  return GRID_COLUMNS[key] || 0;
}
// Fill whole rows, but never hide cards the library has: when the data runs short the last row
// simply stays short.
function gridAlignedCount(total, columns, base) {
  if (!(total > 0)) return 0;
  if (total <= base) return total;
  if (!(columns > 1)) return base;
  const want = Math.ceil(base / columns) * columns;
  return want <= total ? want : total;
}
// A page size has no total to stop at, so round the base up to the next whole row and keep
// inside the 1..200 range the browse and related endpoints accept.
function gridPageSize(base, columns, max) {
  const size = Number(base) > 0 ? Math.round(Number(base)) : 0;
  const cap = Number(max) > 0 ? Math.round(Number(max)) : 200;
  if (size <= 0) return 0;
  if (!(columns > 1)) return Math.min(size, cap);
  let want = Math.ceil(size / columns) * columns;
  if (want > cap) want = Math.floor(cap / columns) * columns;
  return want > 0 ? Math.min(want, cap) : Math.min(size, cap);
}
// Collapsed the row scrolls, so it shows a preview; expanded it becomes a grid whose last row
// has to be complete. limit is that expanded cap.
function ovAlbumGrid(el, head, chips, note, list, card, expanded, limit) {
  const base = expanded ? limit : OVERVIEW_ALBUM_PREVIEW;
  const mount = count => {
    el.innerHTML = head + chips + note +
      `<div class="ov-album-row ${expanded ? "expanded" : ""}">${list.slice(0, count).map(card).join("")}</div>`;
  };
  const first = gridAlignedCount(list.length, expanded ? gridColumns("ov-albums", el.querySelector(".ov-album-row")) : 0, base);
  mount(first);
  if (!expanded || list.length <= first) return;
  const want = gridAlignedCount(list.length, gridColumns("ov-albums", el.querySelector(".ov-album-row")), base);
  if (want !== first) mount(want);
}
// Column counts change with the window, so every grid on screen is re-aligned once the resize
// settles. The overview repaints here; the library grids answer in lbGridResized.
function gridResized() {
  Object.keys(GRID_COLUMNS).forEach(key => { delete GRID_COLUMNS[key]; });
  if (S.view === "overview" && $("#ov-recent")) paintOvRecent();
  if (typeof lbGridResized === "function") lbGridResized();
  if (typeof albumRelatedResized === "function") albumRelatedResized();
}
if (typeof window !== "undefined" && window.addEventListener) {
  let gridResizeTimer = 0;
  window.addEventListener("resize", () => {
    clearTimeout(gridResizeTimer);
    gridResizeTimer = setTimeout(gridResized, 200);
  });
}
// HIST is the single-track history drill inside the recent-listening card: the
// album grid is the surface view, this is the second level backed by the
// offset-paged GET /history. Hide is deliberately one row at a time so the
// listener tidies the list without ever touching the taste aggregations. Pin
// marks the row's track in the recent_pins shortlist; the server answers
// pinned-first, so the rendered order already carries the shortlist to the top
// and the front end never re-sorts locally.
const HIST = { open: false, rows: [], offset: 0, done: false, busy: false, error: "" };
const HIST_PAGE = 20;
async function histLoad(reset) {
  if (HIST.busy) return;
  if (reset) { HIST.rows = []; HIST.offset = 0; HIST.done = false; HIST.error = ""; }
  HIST.busy = true;
  const epoch = OV.epoch;
  paintOvRecent();
  try {
    const rows = await api("GET", `/history?limit=${HIST_PAGE}&offset=${HIST.offset}`);
    if (epoch !== OV.epoch || !HIST.open) return;
    if (!Array.isArray(rows)) throw new Error(appT("m084"));
    HIST.rows = HIST.rows.concat(rows);
    HIST.done = rows.length < HIST_PAGE;
    HIST.offset += rows.length;
  } catch (e) {
    if (epoch !== OV.epoch) return;
    if (reset) HIST.error = e.message || appT("m085");
  } finally {
    if (epoch === OV.epoch) { HIST.busy = false; paintOvRecent(); }
  }
}
function ovHistoryList() {
  const head = secHead(icon("clock", 17) + " " + appH("ovHistoryTitle"),
    `<button class="btn xs ghost" data-act="ov-hist-back">${icon("chevL", 12)} ${appH("ovHistBack")}</button>`);
  const note = `<p class="ov-note">${appH("ovHistNote")}</p>`;
  if (HIST.error) return head + empty("alert", HIST.error, `<button class="btn xs ghost" data-act="ov-hist-retry">${icon("refresh", 12)} ${appH("m072")}</button>`, true);
  if (!HIST.rows.length) return head + note + (HIST.busy ? empty("refresh", appT("m149"), "", true) : empty("clock", appT("ovHistEmpty"), "", true));
  const rows = HIST.rows.map(r => {
    const name = r.title || appT("m128");
    const meta = [artistLabel(r.artist) || appT("m117"), r.album || ""].filter(Boolean).join(" · ");
    return `<div class="ov-hist-row"><span class="ov-hist-name truncate">${esc(name)}${r.pinned ? `<i class="ov-hist-flag">${appH("ovHistPinned")}</i>` : ""}</span>` +
      `<span class="ov-hist-meta truncate" title="${appH("m130", { value: r.album || appT("m128") })}">${esc(meta)}</span>` +
      `<span class="hint ov-hist-ago" title="${esc(fmtTime(r.started_at))}">${ago(r.started_at)}</span>` +
      `<button class="btn xs ghost" data-act="ov-hist-pin" data-track="${esc(r.track_id || "")}" aria-pressed="${r.pinned ? "true" : "false"}">${appH(r.pinned ? "ovHistUnpin" : "ovHistPin")}</button>` +
      `<button class="btn xs ghost" data-act="ov-hist-hide" data-id="${esc(r.id)}">${appH("ovHistHide")}</button></div>`;
  }).join("");
  const foot = HIST.busy ? `<span class="hint">${appT("m149")}</span>`
    : HIST.done ? "" : `<button class="btn xs ghost" data-act="ov-hist-more">${appH("ovHistMore")}</button>`;
  return head + note + `<div class="ov-hist-list">${rows}</div><div class="ov-hist-foot">${foot}</div>`;
}
async function histHide(id) {
  if (!id || HIST.busy) return;
  try {
    await api("POST", "/history/hide", { ids: [id] });
    HIST.rows = HIST.rows.filter(r => r.id !== id);
    toast(appT("ovHistHidden"), "ok");
    paintOvRecent();
  } catch (e) {
    toast(e.message, "err");
  }
}
// histPin toggles the track behind a drill row on the recent_pins shortlist.
// The flag flips on every row of that track at once (the pin is track-scoped,
// not row-scoped), but the list order is left exactly as the server returned
// it — the pinned-first re-sort arrives with the next GET /history.
async function histPin(trackID) {
  if (!trackID || HIST.busy) return;
  const row = HIST.rows.find(r => r.track_id === trackID);
  const on = !(row && row.pinned);
  try {
    await api("POST", "/history/pin", { track_id: trackID, on });
    HIST.rows.forEach(r => { if (r.track_id === trackID) r.pinned = on; });
    toast(appT(on ? "ovHistPinnedToast" : "ovHistUnpinnedToast"), "ok");
    paintOvRecent();
  } catch (e) {
    toast(e.message, "err");
  }
}
function ovAlbumHead(title, kind, more, count, extra = "") {
  return secHead(icon(kind === "recent" ? "clock" : "disc", 17) + " " + esc(title),
    `${extra}${count > OVERVIEW_ALBUM_PREVIEW ? `<button class="btn xs ghost" data-act="ov-more" data-kind="${kind}" aria-expanded="${more}">${more ? appH("m121") : appH("m122")}</button>` : ""}`);
}
function ovAlbumCard(g, info = {}) {
  const historical = info.history === true, missing = !g;
  const album = historical ? info.album : g.album, artist = historical ? info.artist : g.artist;
  const hash = historical ? info.cover_hash : albumCoverHash(g);
  // A missing group usually just means the overview never pulled /tracks (it no
  // longer does). The album key alone opens the album page and pushes through
  // the server-side selection, so keyed cards stay live; only a keyless card
  // falls back to the unavailable state.
  const key = esc(missing ? JSON.stringify([artist || "", album || ""]) : albumKey(g));
  const openable = !missing || historical;
  const playable = missing ? openable && OV.loaded && !OV.newAlbumsError : g.tracks.some(t => t.decodable);
  const count = appT(historical ? "listenedTracks" : "m151", { count: historical ? info.track_count : g.tracks.length });
  const unavailable = !OV.loaded ? appT("m125") : OV.newAlbumsError ? appT("m126") : appT("m127");
  const favArtist = missing ? (artist || "") : albumGroupArtist(g);
  const meta = missing ? { year: 0, genres: [] } : albumGroupMeta(g);
  const metaText = [meta.year > 0 ? String(meta.year) : "", meta.genres.slice(0, 2).join(" / ")].filter(Boolean).join(" · ");
  const heart = typeof favoriteAlbumHeart !== "function" ? "" : favoriteAlbumHeart(favArtist, album || "", "ov-heart");
  const artistLine = missing
    ? `<span class="ov-album-artist truncate">${esc(artistLabel(artist) || appT("m117"))}</span>`
    : `<button class="ov-album-artist truncate" data-act="artist-albums" data-name="${esc(favArtist || artist || "")}">${esc(artistLabel(artist) || appT("m117"))}</button>`;
  return `<article class="ov-album">
    <button class="ov-album-open" ${openable ? `data-act="album-open" data-ak="${key}"` : 'disabled aria-disabled="true"'} ${openable ? "" : `title="${esc(unavailable)}"`} aria-label="${appH("m130", { value: album || appT("m128") })}">
      <span class="al-cover">${hash ? `<img class="al-img" src="${esc(coverURL(hash, 384))}" alt="" loading="lazy">` : icon("disc", 30)}<span class="al-cnt mono">${esc(count)}</span></span>
      <span class="al-name truncate">${esc(album || appT("m128"))}</span>
    </button>
    <div class="ov-album-artist-line">${artistLine}${heart}</div>
    ${metaText ? `<div class="al-meta mono truncate">${esc(metaText)}</div>` : ""}
    <div class="ov-album-foot"><span class="hint truncate" title="${esc(info.time ? fmtTime(info.time) : "")}">${info.plays ? esc(appT("ovFreqPlays", { count: info.plays })) : info.time ? ago(info.time) : ""}</span><button class="btn xs ghost" data-act="album-push" data-ak="${key}" ${playable ? "" : "disabled"} title="${playable ? appH("m129") : esc(unavailable)}" aria-label="${appH("m131", { value: album || appT("m128") })}">${icon("send", 12)}</button></div>
  </article>`;
}
// ovAddedAlbumsFromServer adapts the /library/new-albums rows to the group
// shape ovAlbumCard renders: synthetic tracks carry the cover/year/genre the
// first card needs and the decodable flags the play button checks, so the home
// page never needs the raw /tracks dump. The server list is already newest
// first and capped (200 groups), which comfortably covers the 45-card ceiling.
function ovAddedAlbumsFromServer() {
  return (Array.isArray(OV.newAlbums) ? OV.newAlbums : []).map(a => {
    const tracks = [];
    for (let i = 0; i < Math.max(1, Number(a.track_count) || 1); i++) tracks.push({ decodable: i < (Number(a.decodable_count) || 0) });
    tracks[0].cover_hash = a.cover_hash || "";
    tracks[0].year = Number(a.year) || 0;
    tracks[0].genre = a.genre || "";
    return { g: { artist: a.artist || "", album: a.album || "", tracks }, added: ts(a.added_at) || 0 };
  });
}
// ovResumeButton heads the recent-listening card. It lives on the card rather
// than on a single album because what it resumes is the terminal's queue, which
// belongs to the output, not to one record.
function ovResumeButton() {
  return `<button class="btn xs ghost" data-act="ov-resume" ${OV.resumeBusy ? "disabled" : ""} title="${appH("ovResumeHint")}">${icon("play", 12)} ${appH("ovResume")}</button>`;
}
function ovHistoryButton() {
  return `<button class="btn xs ghost" data-act="ov-history-open" title="${appH("ovHistoryTitle")}">${icon("chevR", 12)} ${appH("ovHistoryOpen")}</button>`;
}
// resumeDeviceKey names the output the last play used. play_history already
// carries device_key, so a multi-terminal home resumes on the box the listener
// walked away from; PB.deviceKey only fills in for rows written before outputs
// were recorded.
function resumeDeviceKey(entry) {
  for (const key of [entry && entry.device_key, PB.deviceKey]) {
    if (key && availablePlaybackDevice(String(key))) return String(key);
  }
  const live = (Array.isArray(PB.devices) ? PB.devices : []).find(d => availablePlaybackDevice(playbackDeviceKey(d)));
  return live ? playbackDeviceKey(live) : "";
}
// ovResumePlay hands the listener back to where they stopped: a non-empty server
// queue opens the player console on its current row, an empty one falls back to
// pushing the album of the most recent play. Both branches reuse the existing
// entry points, so the activation / offline gate stays a single copy path.
async function ovResumePlay() {
  if (OV.resumeBusy) return;
  OV.resumeBusy = true;
  paintOvRecent();
  try {
    if (!PB.loaded) await refreshPlayerBar();
    const rows = await api("GET", "/history?limit=1").catch(() => null);
    const entry = Array.isArray(rows) && rows.length ? rows[0] : null;
    const target = requirePlaybackDevice(resumeDeviceKey(entry));
    if (!target) { guidePlaybackDevice("play"); return; }
    const key = target.key;
    const q = await api("GET", `/nodes/${enc(target.id)}/queue?device_key=${enc(key)}`).catch(() => null);
    if (q && Array.isArray(q.tracks) && q.tracks.length) {
      // The server owns the queue: handing the snapshot to the player is the whole
      // job, because paintPlayerLive centres the virtual list on q.position.
      S.nodeQueue[key] = q;
      await openPlayer(key);
      return;
    }
    if (!entry || (!entry.album && !entry.artist)) { toast(appT("ovResumeNothing"), "warn"); return; }
    await albumPush(JSON.stringify([entry.artist || "", entry.album || ""]));
  } catch (e) {
    toast(e.message, "err");
  } finally {
    OV.resumeBusy = false;
    if (S.view === "overview") paintOvRecent();
  }
}
// paintOvRecent renders one merged card with two views: recently listened
// (tracks and albums interleaved by last play) and newly added albums.
function paintOvRecent() {
  const el = $("#ov-recent"); if (!el) return;
  const tab = OV.recentTab === "added" ? "added" : OV.recentTab === "top" ? "top" : "recent";
  if (typeof ensureAlbumFavorites === "function") ensureAlbumFavorites();
  const groups = new Map(albumGroups().map(g => [albumKey(g), g]));
  const albums = OV.data && Array.isArray(OV.data.recent_albums) ? OV.data.recent_albums.filter(g => hit(g.artist, g.album)) : [];
  const items = albums.map(a => ({ time: a.last_played_at || 0, a })).sort((x, y) => y.time - x.time);
  const addedAll = ovAddedAlbumsFromServer();
  const addedUnknown = OV.newAlbumsUnknown;
  const addedList = addedAll.filter(a => a.added && hit(a.g.artist, a.g.album));
  const tops = OV.data && Array.isArray(OV.data.top_albums) ? OV.data.top_albums.filter(g => hit(g.artist, g.album)) : [];
  const chips = `<div class="ov-recent-tabs" role="tablist">${[["recent", appT("chipNow"), items.length], ["top", appT("chipFrequent"), tops.length], ["added", appT("m137"), addedList.length]].map(([id, label, count]) => `<button class="chip ${tab === id ? "active" : ""}" role="tab" aria-selected="${tab === id}" data-act="ov-recent-tab" data-tab="${id}">${esc(label)}<span class="cnt">${esc(I18n.number(count))}</span></button>`).join("")}</div>`;
  if (HIST.open) { el.innerHTML = ovHistoryList(); return; }
  if (tab === "added") {
    const head = ovAlbumHead(appT("m137"), "added", OV.addedMore, addedList.length);
    if (!OV.loaded || OV.newAlbumsError) { el.innerHTML = head + chips + empty(OV.newAlbumsError ? "alert" : "disc", OV.newAlbumsError ? appT("m138") : appT("m139"), OV.newAlbumsError ? ovRetry("ov-library-retry") : "", true); return; }
    const note = addedUnknown ? `<p class="ov-note">${appH("m140", { count: addedUnknown })}</p>` : "";
    if (!addedList.length) { el.innerHTML = head + chips + note + empty("disc", S.search ? appT("m142") : addedUnknown ? appT("m143") : appT("m144"), `<button class="btn xs ghost" data-act="ov-goto" data-tab="albums">${appH("m145")}</button>`, true); return; }
    ovAlbumGrid(el, head, chips, note, addedList, a => ovAlbumCard(a.g, { time: a.added }), OV.addedMore, NEW_ALBUM_LIMIT);
    return;
  }
  if (tab === "top") {
    const head = ovAlbumHead(appT("chipFrequent"), "recent", OV.recentMore, tops.length, ovResumeButton() + ovHistoryButton());
    if (!OV.data) { el.innerHTML = head + chips + ovStatEmpty(); return; }
    if (!tops.length) { el.innerHTML = head + chips + empty("disc", S.search ? appT("m135") : appT("m136"), "", true); return; }
    ovAlbumGrid(el, head, chips, "", tops, a => ovAlbumCard(groups.get(albumKey(a)), Object.assign({}, a, { history: true, time: a.last_played_at, plays: a.plays })), OV.recentMore, RECENT_ALBUM_LIMIT);
    return;
  }
  const head = ovAlbumHead(appT("recentListened"), "recent", OV.recentMore, items.length, ovResumeButton() + ovHistoryButton());
  if (!OV.data) { el.innerHTML = head + chips + ovStatEmpty(); return; }
  const note = OV.newAlbumsError ? `<p class="ov-note">${appH("m133")} ${ovRetry("ov-library-retry")}</p>` : "";
  if (!items.length) { el.innerHTML = head + chips + note + empty("disc", S.search ? appT("m135") : appT("m136"), "", true); return; }
  ovAlbumGrid(el, head, chips, note, items, it => ovAlbumCard(groups.get(albumKey(it.a)), Object.assign({}, it.a, { history: true, time: it.a.last_played_at })), OV.recentMore, RECENT_ALBUM_LIMIT);
}
function paintOvPlaylists() {
  const el = $("#ov-playlists"); if (!el) return;
  const head = secHead(icon("layers", 16) + appH("m146"), `<button class="btn xs ghost" data-act="pl-new">${icon("plus", 12)} ${appH("m147")}</button><button class="btn xs ghost" data-act="ov-goto" data-tab="playlists">${appH("m148")} ${icon("chevR", 12)}</button>`);
  const list = S.playlists.filter(p => hit(p.name));
  el.innerHTML = head + (!OV.loaded ? `<span class="hint">${appH("m149")}</span>` : OV.playlistsError ? `<span class="hint">${appH("m150")}</span> ${ovRetry("ov-library-retry")}` :
    `<div class="ov-playlist-links">${list.length ? list.slice(0, 6).map(p => `<button class="btn ghost sm" data-act="pl-open" data-id="${esc(p.id)}">${icon("layers", 13)}<span class="truncate">${esc(p.name)}</span><span class="hint">${appH("m151", { count: p.count })}</span></button>`).join("") : `<span class="hint">${S.search ? appH("m152") : appH("m153")}</span>`}</div>`);
}
// Keep focused controls mounted while live playback fields update.
const PB_MODES = [["sequence", "modeSequence", "queueModeSequence"], ["loop_all", "modeLoopAll", "queueModeLoopAll"], ["loop_one", "modeLoopOne", "queueModeLoopOne"], ["shuffle", "modeShuffle", "queueModeShuffle"]];
function pbModeShell(prefix = "pb") {
  return `<details class="pop pb-mode" id="${prefix}-mode" data-disabled="1"><summary id="${prefix}-mode-btn" aria-label="${appH("queueMode")}" title="${appH("queueMode")}">${icon("modeSequence", 18)}</summary><div class="pop-menu" role="menu">${PB_MODES.map(([m, ic, k]) => `<button class="pop-item" role="menuitemradio" aria-checked="false" data-act="pb-mode-set" data-mode="${m}">${icon(ic, 16)}<span>${appT(k)}</span><span class="pop-check">${icon("check", 13)}</span></button>`).join("")}</div></details>`;
}
function paintModePopover(prefix, mode, enabled) {
  const modeDef = PB_MODES.find(x => x[0] === mode) || PB_MODES[0];
  const wrap = document.getElementById(`${prefix}-mode`), btn = document.getElementById(`${prefix}-mode-btn`);
  if (!wrap) return;
  wrap.dataset.disabled = enabled ? "0" : "1";
  if (!enabled) wrap.open = false;
  if (btn) {
    btn.innerHTML = icon(modeDef[1], 18);
    const label = `${appT("queueMode")}：${appT(modeDef[2])}`;
    btn.title = label;
    btn.setAttribute("aria-label", label);
  }
  wrap.querySelectorAll("[data-mode]").forEach(b => {
    const on = b.dataset.mode === mode;
    b.classList.toggle("active", on);
    b.setAttribute("aria-checked", String(on));
  });
}
const PB = {
  deviceKey: "", nodeId: "", device: null, chosen: false,
  nodes: [], devices: [], registry: [], loaded: false, nodesError: false, devicesError: false, nodesAt: 0, inventoryRevision: 0,
  seq: 0, busy: null, fresh: false, trackID: "", track: null, dragging: false, volDrag: false,
  seekContext: null, seekPending: 0, volPending: 0, mutePrev: {}, pendingTransport: null,
  // Last play_error toasted per device: the console toasts a new failure once,
  // and the bar keeps the hint until the server clears it at the next install.
  playErrShown: {}
};
const DEVICE_EVENTS = { source: null, last: "", timer: 0, busy: false, pending: false };
function invalidateDeviceInventory() {
  PB.inventoryRevision++; PB.nodesAt = 0;
  // Track windows are library snapshots: mounts, scans and node churn all
  // surface here, so the paged rows and metadata index reset with them.
  invalidateTrackWindows();
  DEVICE_EVENTS.pending = true;
  if (DEVICE_EVENTS.timer || DEVICE_EVENTS.busy) return;
  DEVICE_EVENTS.timer = setTimeout(() => { DEVICE_EVENTS.timer = 0; refreshDeviceInventory(); }, 120);
}
async function refreshDeviceInventory() {
  if (DEVICE_EVENTS.busy) return;
  DEVICE_EVENTS.busy = true;
  try {
    while (DEVICE_EVENTS.pending) {
      DEVICE_EVENTS.pending = false;
      await Promise.allSettled([PB.busy, typeof TC !== "undefined" ? TC.busy : null]);
      await Promise.allSettled([
        refreshPlayerBar(),
        S.view === "devices" ? (typeof refreshDevicesView === "function" ? refreshDevicesView(true) : refreshTerminalCenter()) : null
      ]);
    }
  } finally { DEVICE_EVENTS.busy = false; }
}
function startDeviceEvents(restart = false) {
  if (typeof EventSource !== "function") return;
  if (restart && DEVICE_EVENTS.source) { DEVICE_EVENTS.source.close(); DEVICE_EVENTS.source = null; }
  if (DEVICE_EVENTS.source?.readyState === 2) DEVICE_EVENTS.source = null;
  if (DEVICE_EVENTS.source) return;
  const source = new EventSource("/api/v1/devices/events");
  DEVICE_EVENTS.source = source;
  source.addEventListener("open", () => { if (DEVICE_EVENTS.source === source) connOK(); });
  source.addEventListener("error", () => { if (DEVICE_EVENTS.source === source) connFail(); });
  source.addEventListener("devices", event => {
    if (DEVICE_EVENTS.source !== source || !event.lastEventId || event.lastEventId === DEVICE_EVENTS.last) return;
    DEVICE_EVENTS.last = event.lastEventId;
    invalidateDeviceInventory();
  });
  source.addEventListener("access", async () => {
    if (DEVICE_EVENTS.source !== source) return;
    source.close(); DEVICE_EVENTS.source = null;
    if (typeof settingsRefreshSession === "function") await settingsRefreshSession();
    invalidateDeviceInventory();
    startDeviceEvents();
  });
}
function playbackDeviceKey(d) {
  return d && (d.device_key || (d.node_id && d.hw ? d.node_id + "::" + d.hw : "")) || "";
}
function playbackNodeID(key) {
  const value = String(key || ""), cut = value.indexOf("::");
  return cut > 0 ? value.slice(0, cut) : "";
}
function availablePlaybackDevice(key, devices = PB.devices) {
  const wanted = String(key || "");
  return (Array.isArray(devices) ? devices : []).find(d => playbackDeviceKey(d) === wanted && d.enabled !== false && d.present && d.online && d.node_id === playbackNodeID(wanted)) || null;
}
function playbackDeviceLabel(target, devices = PB.devices) {
  const key = typeof target === "string" ? target : playbackDeviceKey(target);
  if (!key) return appT("m174");
  const d = (typeof target === "string" ? availablePlaybackDevice(key, devices) : target) ||
    (PB.registry || []).find(x => playbackDeviceKey(x) === key) ||
    (PB.device && playbackDeviceKey(PB.device) === key ? PB.device : null);
  const hw = d?.hw || key.slice(playbackNodeID(key).length + 2);
  return d?.name || d?.reported_name || (hw === "default" ? appT("m262") : hw || "—");
}
function playbackTargetStatus(key) {
  const device = availablePlaybackDevice(key), p = S.play[key] || {};
  if (!PB.loaded) return appT("m172");
  if (PB.devicesError) return appT("m968");
  if (!key) return PB.devices.length || (PB.registry || []).length ? appT("m174") : appT("m175");
  if (!device) {
    const known = (PB.registry || []).find(d => playbackDeviceKey(d) === key);
    return known ? appT("m177") : appT("m176");
  }
  if (!PB.fresh) return appT("m178");
  return !p.connected ? appT("m179") : p.playing ? appT("m180") : p.state === "paused" ? appT("m181") : appT("m182");
}
function requirePlaybackDevice(key, devices = PB.devices) {
  const device = availablePlaybackDevice(key, devices);
  if (!device) {
    toast(appT("m970"), "warn");
    refreshPlayerBar();
    return null;
  }
  return { key: playbackDeviceKey(device), id: device.node_id, device };
}
// A transport key with no usable target must land on the chooser instead of a dead
// button or a bare warning; the picked device replays the intent within one gesture.
function guidePlaybackDevice(intent) {
  PB.pendingTransport = intent ? { act: intent, at: Date.now() } : null;
  const prefix = PLY.deviceKey && $("#ply-body") ? "ply" : "pb";
  const wrap = PB.loaded && !PB.devicesError && PB.devices.length ? $("#" + prefix + "-term-wrap") : null;
  if (!wrap) { setView("devices"); return; }
  closeSleepPopovers();
  wrap.open = true;
}
function takePlaybackIntent(deviceKey, changed) {
  const pending = PB.pendingTransport;
  PB.pendingTransport = null;
  if (!pending || !deviceKey || !changed || Date.now() - pending.at > 60000) return "";
  return pending.act;
}
function devicePopoverHtml(prefix = "pb") {
  return `<details class="pop pb-term" id="${prefix}-term-wrap" data-disabled="1"><summary id="${prefix}-term" aria-label="${appH("m164")}" title="${appH("m164")}">${icon("speaker", 14)}<span class="pb-term-name truncate" id="${prefix}-node-label">—</span></summary><div class="pop-menu pb-term-menu" role="menu" id="${prefix}-term-menu"></div></details>`;
}
function volumePopoverHtml(prefix = "pb") {
  return `<details class="pop pb-vol" id="${prefix}-vol-wrap"><summary id="${prefix}-vol-btn" aria-label="${appH("m163")}" title="${appH("m163")}">${icon("speaker", 16)}<span class="pb-vol-val mono" id="${prefix}-volume-value">100</span></summary><div class="pop-menu pb-vol-menu"><input id="${prefix}-volume" type="range" min="0" max="100" step="1" value="100" data-change="${prefix}-volume" aria-label="${appH("m163")}" disabled></div></details>`;
}
function paintDeviceMenu(prefix, currentKey, disabled, statusText) {
  const menu = document.getElementById(`${prefix}-term-menu`), wrap = document.getElementById(`${prefix}-term-wrap`);
  const label = document.getElementById(`${prefix}-node-label`);
  if (!menu || !wrap) return;
  const txt = playbackDeviceLabel(currentKey);
  if (label && label.textContent !== txt) label.textContent = txt;
  wrap.dataset.disabled = disabled ? "1" : "0";
  const sum = wrap.querySelector("summary");
  if (sum) {
    // The dock's status row was dropped, so the device faults live in this tooltip instead.
    const title = appT("m164") + "：" + txt + (statusText ? " · " + statusText : "");
    if (sum.title !== title) { sum.title = title; sum.setAttribute("aria-label", title); }
  }
  const sig = JSON.stringify([PB.devices.map(d => [playbackDeviceKey(d), playbackDeviceLabel(d)]), currentKey, appT("m175"), appT("m176")]);
  if (menu.dataset.sig === sig) return;
  menu.dataset.sig = sig;
  menu.innerHTML = PB.devices.length
    ? PB.devices.map(d => {
        const key = playbackDeviceKey(d), sel = key === currentKey;
        return `<button class="pop-item ${sel ? "active" : ""}" role="menuitemradio" aria-checked="${sel}" data-act="${prefix}-device-pick" data-device-key="${esc(key)}">${icon("speaker", 13)}<span class="truncate">${esc(playbackDeviceLabel(d))}</span>${sel ? icon("check", 13) : ""}</button>`;
      }).join("")
    : `<div class="pop-head">${appT("m175")}</div>`;
}
// The EQ button lights with the device's EQ switch, never with the panel, so
// the dock and the console always agree on whether EQ is active.
function eqEnabledFor(key) {
  if (!key) return false;
  const d = (PB.registry || []).find(x => playbackDeviceKey(x) === key) || (key === PB.deviceKey ? PB.device : null);
  if (d) return !!d.dsp_enabled;
  return PLY.deviceKey === key && !!PLY.eq && PLY.eq.cfg.enabled;
}
function paintEqButton(btn, on, bypass) {
  if (!btn) return;
  btn.classList.toggle("on", !!on);
  btn.setAttribute("aria-pressed", String(!!on));
  btn.disabled = !!bypass;
  const title = appT(bypass ? "eqBypass" : "eqTitle");
  if (btn.title !== title) { btn.title = title; btn.setAttribute("aria-label", title); }
}
function paintBarEq(key) {
  paintEqButton($("#pb-eq"), eqEnabledFor(key), false);
}
function playerBarShell() {
  return `<section class="player-bar" id="player-bar" aria-label="${appH("m154")}">
    <div class="pb-left">
      <div class="pb-meta-row"><div id="pb-cover"></div><div class="player-bar-text"><div class="player-bar-title truncate" id="pb-title">${appH("m155")}</div><div class="player-bar-sub truncate" id="pb-sub">${appH("m156")}</div><span id="pb-mqa" hidden></span></div></div>
    </div>
    <div class="pb-transport-block">
      <div class="player-bar-transport"><button class="btn ghost" id="pb-prev" data-act="queue-prev" aria-label="${appH("m158")}" title="${appH("m158")}" disabled>${icon("chevL", 17)}</button><button class="btn primary pc-play" id="pb-pause" data-act="play-pause" aria-label="${appH("m159")}" title="${appH("m159")}" disabled>${icon("play", 18)}</button><button class="btn ghost" id="pb-next" data-act="queue-next" aria-label="${appH("m160")}" title="${appH("m160")}" disabled>${icon("chevR", 17)}</button></div>
      <div class="player-bar-seek"><span id="pb-elapsed" class="mono">00:00</span><input id="pb-seek" type="range" min="0" max="0" step="500" value="0" data-change="pb-seek" aria-label="${appH("m162")}" disabled><span id="pb-total" class="mono">00:00</span></div>
    </div>
    <div class="pb-aux">
      ${devicePopoverHtml()}
      <div class="pb-aux-right">
        ${volumePopoverHtml()}
        <button class="pb-eq-btn" id="pb-eq" data-act="pb-eq" aria-pressed="false" title="${appH("eqTitle")}" aria-label="${appH("eqTitle")}">${icon("sliders", 15)}</button>
        ${pbModeShell()}
        ${sleepPopoverHtml("pb", "")}
      </div>
    </div>
    <div class="pb-fav">${typeof favoritePlayerShell === "function" ? favoritePlayerShell() : ""}</div>
  </section>`;
}
function initPlayerBar() {
  $("#player-bar-root").innerHTML = playerBarShell();
  const bar = $("#player-bar");
  if (bar && typeof bar.addEventListener === "function") bar.addEventListener("click", e => {
    if (e.target.closest("button,input,select,label,a,summary")) return;
    if (!availablePlaybackDevice(PB.deviceKey)) { guidePlaybackDevice(""); return; }
    if (PB.deviceKey && typeof openPlayer === "function") openPlayer(PB.deviceKey);
  });
  new ResizeObserver(entries => {
    document.documentElement.style.setProperty("--player-bar-height", Math.ceil(entries[0].target.getBoundingClientRect().height) + "px");
  }).observe($("#player-bar"));
  startDeviceEvents();
  poll("playback", refreshPlayerBar, 1000, true);
}
function selectPlayerBar(deviceKey) {
  if (PLY.deviceKey && $("#ply-body") && PLY.deviceKey !== deviceKey) {
    if (deviceKey) return openPlayer(deviceKey);
    closeModal();
  }
  PB.chosen = true;
  const changed = deviceKey !== PB.deviceKey;
  if (changed) {
    PB.deviceKey = deviceKey; PB.seq++; PB.busy = null; PB.fresh = false;
    PB.trackID = ""; PB.track = null;
    PB.dragging = PB.volDrag = false; PB.seekContext = null;
    PB.seekPending = PB.volPending = 0;
  }
  PB.nodeId = playbackNodeID(deviceKey);
  PB.device = availablePlaybackDevice(deviceKey) || (PB.device && playbackDeviceKey(PB.device) === deviceKey ? PB.device : null);
  paintPlayerBar();
  if (typeof paintTopology === "function" && typeof tpActive === "function" && tpActive()) paintTopology();
  const intent = takePlaybackIntent(deviceKey, changed);
  if (intent === "prev" || intent === "next") return queueMove(deviceKey, intent);
  if (intent === "play") return playPause(deviceKey);
  return refreshPlayerBar();
}
function refreshPlayerBar() {
  if (!$("#player-bar")) return Promise.resolve();
  if (PB.busy) return PB.busy;
  const seq = PB.seq;
  const work = (async () => {
    if (!PB.loaded || !PB.nodesAt) {
      const revision = PB.inventoryRevision;
      // The bar's inventory read belongs to one device-event generation, and a newer refresh may
      // start while an older read is still on the wire. It therefore opens a fresh read instead of
      // joining an older generation's — but the read it opens is the shared slot, so the rest of
      // the console coalesces onto it.
      invalidateNodesRead();
      const [devices, nodes] = await Promise.all([
        api("GET", "/playback/devices").catch(() => null),
        readNodes().catch(() => null)
      ]);
      if (seq !== PB.seq) return;
      PB.loaded = true; PB.devicesError = !Array.isArray(devices); PB.nodesError = !Array.isArray(nodes); PB.nodesAt = revision === PB.inventoryRevision ? Date.now() || 1 : 0;
      if (Array.isArray(nodes)) PB.nodes = nodes;
      if (Array.isArray(devices)) {
        PB.registry = devices.filter(d => {
          const key = playbackDeviceKey(d);
          return key && d.node_id === playbackNodeID(key);
        });
        PB.devices = PB.registry.filter(d => d.enabled !== false && d.present && d.online);
      }
      if (!PB.chosen && !PB.devicesError && PB.devices.length) {
        PB.deviceKey = playbackDeviceKey(PB.devices[0]); PB.chosen = true;
        PB.trackID = ""; PB.track = null;
      }
    }
    const key = PB.deviceKey, id = playbackNodeID(key), device = availablePlaybackDevice(key);
    PB.nodeId = id;
    PB.device = device || (PB.device && playbackDeviceKey(PB.device) === key ? PB.device : null);
    if (!key || !device || PB.devicesError) {
      PB.fresh = false;
    } else {
      const query = "?device_key=" + enc(key);
      const [p, q] = await Promise.all([
        api("GET", `/nodes/${enc(id)}/play${query}`).catch(() => null),
        api("GET", `/nodes/${enc(id)}/queue${query}`).catch(() => null)
      ]);
      if (seq !== PB.seq || key !== PB.deviceKey) return;
      PB.fresh = !!p;
      const previous = S.play[key];
      S.play[key] = p || (previous ? { ...previous, connected: false, playing: false } : { node_id: id, device_key: key, connected: false, playing: false });
      // The play request is answered once the session is installed, so a
      // handshake that fails afterwards (the terminal refuses SETUP, the sound
      // card vanished) reaches us only through this poll. Toast each new
      // failure once per device; a later install clears it silently.
      const playErr = (p && p.play_error) || "";
      if (playErr !== (PB.playErrShown[key] || "")) {
        PB.playErrShown[key] = playErr;
        if (playErr) toast(appT("playFailedToast", { detail: playErr }), "err");
      }
      // While a row drag owns the order, and until the write it queued is
      // certainly reflected server-side, a poll answer would flash the old order.
      if (!QD.on && !(QD.until && Date.now() < QD.until)) S.nodeQueue[key] = q;
      const trackID = p && p.track_id || "";
      if (trackID !== PB.trackID) {
        PB.trackID = trackID; PB.track = null;
        const cached = trackIndex().get(trackID);
        const track = cached || (trackID && !p.cover_hash ? await api("GET", `/tracks/${enc(trackID)}`).catch(() => null) : null);
        if (seq !== PB.seq || key !== PB.deviceKey) return;
        PB.track = track;
      }
    }
    paintPlayerBar();
    if (PLY.deviceKey === key && $("#ply-body")) paintPlayerLive();
  })().finally(() => { if (PB.busy === work) PB.busy = null; });
  PB.busy = work;
  return work;
}
function playerBarConnected() {
  return !!(PB.loaded && !PB.devicesError && PB.fresh && availablePlaybackDevice(PB.deviceKey) && (S.play[PB.deviceKey] || {}).connected);
}
function paintPlayerBar() {
  const root = $("#player-bar"); if (!root) return;
  const key = PB.deviceKey, device = availablePlaybackDevice(key), p = S.play[key] || {};
  root.dataset.needDevice = device ? "0" : "1";
  const connected = playerBarConnected(), active = connected && (p.playing || p.state === "paused");
  const t = active && p.track_id ? trackIndex().get(p.track_id) || (PB.trackID === p.track_id ? PB.track : null) : null;
  if (typeof paintPlayerFavorite === "function") paintPlayerFavorite(active ? p.track_id || "" : "");
  const title = active ? p.title || (t && t.title) || appT("m171") : appT("m155");
  const artist = active ? p.artist || (t && t.artist) || appT("m117") : "";
  const album = active ? p.album || (t && t.album) || appT("m128") : "";
  const set = (selector, text) => { const el = $(selector); if (el && el.textContent !== text) el.textContent = text; };
  set("#pb-title", title);
  // An idle bar whose last play failed by handshake carries the reason until the
  // next attempt installs; while playing, the normal subtitle owns the line.
  const barErr = active ? "" : ((S.play[key] || {}).play_error || PB.playErrShown[key] || "");
  const sub = $("#pb-sub");
  if (barErr && sub) {
    const brief = barErr.length > 42 ? barErr.slice(0, 42) + "…" : barErr;
    set("#pb-sub", appT("playFailedBar", { detail: brief }));
    if (sub.title !== barErr) sub.title = barErr;
  } else {
    set("#pb-sub", active ? artist + " · " + album : appT("m156"));
    if (sub && sub.title) sub.title = "";
  }
  root.classList.toggle("is-playing", !!(active && p.playing));
  const cover = $("#pb-cover"), hash = active ? (t && t.cover_hash) || p.cover_hash : "";
  const sig = JSON.stringify([album, artist, hash]);
  if (cover && cover.dataset.sig !== sig) { cover.innerHTML = coverArt(album, artist, "thumb", 22, hash); cover.dataset.sig = sig; }
  const q = S.nodeQueue[key], tracks = (q && q.tracks) || [], pos = (q && q.position) || 0;
  const button = (sel, disabled) => { const b = $(sel); if (b) { b.disabled = disabled; b.dataset.id = key; } return b; };
  const mode = (q && q.mode) || "sequence";
  const wraps = mode === "loop_all" || mode === "shuffle";
  button("#pb-prev", !connected || !tracks.length);
  button("#pb-next", !connected || !tracks.length || (!wraps && pos >= tracks.length - 1));
  const pp = button("#pb-pause", !connected || (!active && !tracks.length));
  const ppLabel = active && p.playing ? appT("m183") : active && p.state === "paused" ? appT("m159") : appT("m868");
  if (pp && pp.title !== ppLabel) { pp.innerHTML = icon(active && p.playing ? "pause" : "play", 18); pp.title = ppLabel; pp.setAttribute("aria-label", ppLabel); }
  paintSleepPopover("pb", connected ? key : "", Number(p.sleep_stop_at) || 0);
  paintModePopover("pb", mode, connected);
  paintBarEq(key);
  const mqa = !!(active && p.mqa), dop = !!(active && p.dop), converted = !!(active && p.converted), strict = mqa || dop;
  const fallbackTip = active && p.output_fallback ? I18n.t("features.outputFallback", { device: p.output_fallback }) : "";
  const mqaBadge = $("#pb-mqa");
  if (mqaBadge) {
    mqaBadge.hidden = !(strict || converted || fallbackTip);
    if (converted) mqaBadge.innerHTML = codecMark("pcm", "DSD→PCM");
    else if (dop) mqaBadge.innerHTML = codecMark("dsd", "DSD");
    else if (mqa) mqaBadge.innerHTML = codecMark("mqa", "MQA");
    else if (fallbackTip) mqaBadge.innerHTML = codecMark("pcm", I18n.t("features.outputFallbackMark"), fallbackTip);
    const convTip = converted ? [appT("dsdConverted"), ratePairTip(p), fallbackTip].filter(Boolean).join(" · ") : "";
    mqaBadge.title = convTip || fallbackTip || (dop ? (p.bit_perfect ? appT("dopBitPerfect") : appT("dopBadge")) : (p.bit_perfect ? appT("mqaBitPerfect") : appT("mqaBadge")));
  }
  const rate = p.rate || (t && t.rate) || 0;
  const total = active ? Math.max(0, p.duration_ms || (t && t.duration_ms) || 0) : 0;
  const elapsed = active && rate && p.pts ? clamp(p.pts / rate * 1000, 0, total || Infinity) : 0;
  const seek = $("#pb-seek"), vol = $("#pb-volume");
  if (seek) {
    seek.disabled = !active || !rate || !total;
    if (!PB.dragging && !PB.seekPending && document.activeElement !== seek) { seek.max = String(Math.round(total)); seek.value = String(Math.round(elapsed)); set("#pb-elapsed", fmtDur(elapsed)); }
    seek.setAttribute("aria-valuetext", fmtDur(Number(seek.value)) + " / " + fmtDur(total));
    set("#pb-total", fmtDur(total));
  }
  if (vol) {
    vol.disabled = !active || strict;
    vol.title = strict ? appT(dop ? "dopVolumeLocked" : "mqaVolumeLocked") : "";
    if (!PB.volDrag && !PB.volPending && document.activeElement !== vol) { vol.value = String(clamp(p.volume == null ? 100 : Number(p.volume), 0, 100)); set("#pb-volume-value", appN(Number(vol.value))); }
    vol.setAttribute("aria-valuetext", appN(Number(vol.value) / 100, { style: "percent" }));
  }
  paintDeviceMenu("pb", key, !PB.loaded || PB.devicesError || !PB.devices.length, playbackTargetStatus(key));
}
function playerBarBeginRange(el) {
  if (el.disabled) return;
  if (el.id === "pb-seek" && !PB.dragging) {
    const p = S.play[PB.deviceKey] || {};
    PB.seekContext = { deviceKey: PB.deviceKey, nodeId: PB.nodeId, track: p.track_id, session: p.session_id };
    PB.dragging = true;
  } else if (el.id === "pb-volume") PB.volDrag = true;
}
async function playerBarRangeChange(el, volume) {
  const key = PB.deviceKey, seq = PB.seq, field = volume ? "volPending" : "seekPending";
  const value = Number(el.value), p = S.play[key] || {}, context = PB.seekContext;
  if (volume) PB.volDrag = false; else { PB.dragging = false; PB.seekContext = null; }
  if (!playerBarConnected() || !(p.playing || p.state === "paused") || el.disabled) { paintPlayerBar(); return; }
  if (!volume && (!context || context.deviceKey !== key || context.nodeId !== PB.nodeId || context.track !== p.track_id || context.session !== p.session_id)) { toast(appT("m186"), "warn"); el.blur(); paintPlayerBar(); return; }
  const target = requirePlaybackDevice(key); if (!target) { paintPlayerBar(); return; }
  PB[field]++;
  paintPlayerBar();
  try {
    await api("POST", `/nodes/${enc(target.id)}/${volume ? "volume" : "seek"}`, volume ? { volume: clamp(value, 0, 100), device_key: key } : { position_ms: Math.max(0, value), device_key: key });
  } catch (e) { toast(e.message, "err"); el.blur(); }
  finally {
    if (seq === PB.seq) { PB[field] = Math.max(0, PB[field] - 1); await refreshPlayerBar(); }
  }
}
function paintSysStrip() {
  const el = $("#ov-sys"); if (!el) return;
  const m = S.metrics;
  const running = S.jobs.filter(jobActive).length;
  let pkgs = 0; S.nodes.forEach(n => { const o = S.nodeOs[n.node_id]; if (o && Array.isArray(o.packages)) pkgs += o.packages.length; });
  const cpu = m ? Number(m.cpu_percent) || 0 : null;
  const mem = m ? Number(m.mem_mb) || 0 : null;
  const disks = sysDisks(m);
  el.innerHTML = secHead(icon("cpu", 17) + appH("m188"),
    `${m ? badge("v" + (m.version || "—"), "gold") : ""}<button class="btn xs ghost" data-act="ov-sys-toggle">${S.sysOpen ? appH("m121") : appH("m189")} ${icon(S.sysOpen ? "arrowUp" : "arrowDown", 12)}</button>`) +
    `<div class="sys-strip">
      <span class="sys-item">${icon("cpu", 13)} CPU <b class="mono">${cpu != null ? appFixed(cpu, 1) + " %" : "—"}</b></span>
      <span class="sys-item">${icon("database", 13)} ${appH("m190")} <b class="mono">${mem != null ? appFixed(mem, 0) + " MB" : "—"}</b></span>
      <span class="sys-item">${icon("server", 13)} ${appH("sysDisk")} <b class="mono ${disks.length && disks[0].percent >= 85 ? "txt-gold" : ""}">${disks.length ? esc(disks[0].text) : "—"}</b></span>
      <span class="sys-item">${icon("send", 13)} ${appH("m191")} <b class="mono">${esc(typeof (running) === "number" ? appN(running) : (running))}</b></span>
      <span class="sys-item">${icon("download", 13)} ${appH("m192")} <b class="mono">${esc(typeof (pkgs) === "number" ? appN(pkgs) : (pkgs))}</b></span>
    </div>` +
    (S.sysOpen ? `<div class="divider"></div>` + sysDetail() : "");
}
// The disk rows ride the same /metrics/server snapshot as CPU and memory: the data directory
// leads, then one row per further filesystem a music source is mounted on. Colour follows the
// meters — amber once a volume is nearly full, red when the next scan may not fit.
function sysDisks(m) {
  return (m && Array.isArray(m.disks) ? m.disks : []).slice(0, 3).map(d => {
    const percent = clamp(Math.round(Number(d.percent) || 0), 0, 100);
    return {
      percent,
      label: (d.kind === "music" ? appT("diskMusic") : appT("diskData")) + sysDiskLeaf(d.path),
      color: percent >= 95 ? "red" : percent >= 85 ? "" : "green",
      text: sysDiskSpan(d.used_bytes, d.total_bytes) + " · " + appFixed(percent, 0) + " %"
    };
  });
}
// Only the tail of a mount point tells two music sources apart, and meter() escapes the label,
// so the leaf stays raw text here.
function sysDiskLeaf(path) {
  const leaf = String(path || "").split(/[\\/]+/).filter(Boolean).pop();
  return leaf ? " " + leaf : "";
}
// A filesystem is read in gigabytes with one shared unit, because a music library is never
// measured in megabytes; only a volume too small to fill a gigabyte falls back to fmtBytes so
// it does not read as 0.0 G.
function sysDiskSpan(used, total) {
  const t = Number(total) || 0, u = Number(used) || 0;
  if (t < 1073741824 || u < 1073741824) return fmtBytes(u) + " / " + fmtBytes(t);
  return appFixed(u / 1073741824, 1) + " / " + appFixed(t / 1073741824, 1) + " G";
}
function sysDetail() {
  const m = S.metrics;
  if (!m) return empty("cpu", appT("m194"), "", true);
  const cpu = Number(m.cpu_percent) || 0, mem = Number(m.mem_mb) || 0;
  const disks = sysDisks(m);
  return meter(appT("m195"), cpu, appFixed(cpu, 1) + " %", "cyan") +
    `<div class="kv mt12">` +
    kvRow(appT("m190"), `<span class="mono">${appFixed(mem, 0)} MB</span>`) +
    kvRow("Goroutines", `<span class="mono">${esc(typeof (m.goroutines ?? "—") === "number" ? appN(m.goroutines ?? "—") : (m.goroutines ?? "—"))}</span>`) +
    kvRow(appT("m196"), `<span class="mono">${fmtBytes(m.db_bytes)}</span>`) +
    kvRow(appT("m197"), `<span class="mono">${fmtUp(m.uptime_s)}</span>`) +
    kvRow(appT("m198"), esc(sigModeZh(m.signature_mode))) +
    kvRow(appT("m199"), m.play_gate ? badge(appT("m073"), "ok") : badge(appT("m074"), "muted")) +
    `</div>` +
    (disks.length ? `<div class="divider"></div>` + disks.map(d => meter(d.label, d.percent, d.text, d.color)).join("") : "");
}

/* ---- album aggregation (shared by overview & library) ---- */
const ALBUM_GROUPS_CACHE = new WeakMap();
// The current-track metadata lookups (player bar, live panel) run on every
// one-second playback tick, so they hit a Map index of the loaded library
// rows instead of scanning the array linearly. The WeakMap is keyed by the
// S.tracks identity, exactly like ALBUM_GROUPS_CACHE: replacing the array
// drops both caches at once.
const TRACK_INDEX_CACHE = new WeakMap();
function trackIndex() {
  const cached = TRACK_INDEX_CACHE.get(S.tracks);
  if (cached) return cached;
  const map = new Map();
  for (const t of S.tracks) if (t && t.id) map.set(t.id, t);
  TRACK_INDEX_CACHE.set(S.tracks, map);
  return map;
}
const NEW_ALBUM_LIMIT = 45;
// The listening summary hands back 50 albums, so both expanded rows share that ceiling.
const RECENT_ALBUM_LIMIT = 45;
// Collapsed each block is a scrolling preview row, not a grid, so it keeps a fixed length.
const OVERVIEW_ALBUM_PREVIEW = 8;
function albumGroups() {
  const cached = ALBUM_GROUPS_CACHE.get(S.tracks);
  if (cached) return cached;
  const map = new Map();
  for (const t of S.tracks) {
    const artist = trackGroupArtist(t), album = t.album || "";
    const key = JSON.stringify([artist, album]);
    let g = map.get(key);
    if (!g) { g = { artist, album, tracks: [], ms: 0 }; map.set(key, g); }
    g.tracks.push(t); g.ms += t.duration_ms || 0;
  }
  const out = [...map.values()];
  out.sort((a, b) => String(a.artist).localeCompare(String(b.artist), "zh") || String(a.album).localeCompare(String(b.album), "zh"));
  ALBUM_GROUPS_CACHE.set(S.tracks, out);
  return out;
}
function albumKey(g) { return JSON.stringify([g.artist || "", g.album || ""]); }
function albumByKey(key) { return albumGroups().find(g => albumKey(g) === key); }
function genreNames(raw) {
  const seen = new Set();
  String(raw || "").split(";").forEach(part => { const g = part.trim(); if (g) seen.add(g); });
  return [...seen];
}
function albumGroupMeta(g) {
  let year = 0; const genres = new Set();
  for (const t of g.tracks) {
    if (t.year > year) year = t.year;
    genreNames(t.genre).forEach(n => genres.add(n));
  }
  return { year, genres: [...genres] };
}
function albumGroupArtist(g) {
  return g.artist || trackGroupArtist(g.tracks[0]) || "";
}

/* ================= NODES ================= */

/* ---------- bulk operations ---------- */
async function bulkAuth(revoke) {
  const ids = Array.from(S.sel); if (!ids.length) return;
  let ok = 0, fail = 0;
  for (const id of ids) { try { await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`); ok++; } catch (e) { fail++; } }
  toast(appT("m202", { value: revoke ? appT("m060") : appT("m200"), count: ok, value2: fail ? appT("m201", { count: fail }) : "" }), fail ? "warn" : "ok");
  S.sel.clear(); await refreshCurrent();
}
async function bulkDelete() {
  const ids = Array.from(S.sel); if (!ids.length) return;
  const okc = await confirmDlg({ title: appT("m203"), message: appT("m204", { count: appN(ids.length) }), okText: appT("m205") });
  if (!okc) return;
  await deleteNodes(ids);
}
async function deleteNodes(ids) {
  const deleted = [], failed = [];
  for (const id of ids) {
    try { const r = await api("DELETE", `/nodes/${enc(id)}`); deleted.push((r && r.node) || S.nodes.find(n => n.node_id === id) || { node_id: id }); }
    catch (e) { failed.push(`${shortId(id)}：${e.message}`); }
  }
  if (failed.length) toast(appT("m206") + failed.join("；"), "err");
  if (deleted.length) {
    // F3: a deletion changes the fleet, so drop any in-flight /nodes read — the follow-up
    // refresh must not join a pre-delete GET that is still on the wire.
    invalidateNodesRead();
    toast(appT("m207", { count: appN(deleted.length) }), "ok", {
      undo: async () => {
        let ok = 0; for (const node of deleted) { try { await api("POST", "/nodes/restore", { node }); ok++; } catch (e) { /* best-effort */ } }
        toast(appT("m208", { count: ok }), ok ? "ok" : "err"); refreshCurrent();
      }, undoText: appT("m060")
    });
  }
  S.sel.clear(); closeModal(); closeDrawer(); await refreshCurrent();
}

/* ================= ADD-NODE WIZARD ================= */
const WZ = { step: 1, alias: "", group: "", arch: "amd64", ttl: 1800, note: "", token: "", expiresAt: 0, nodeId: "", node: null,
  method: "manual", sshForm: { host: "", port: "22", user: "", auth: "password" }, sshInfo: null, sshCred: null, jobId: "", job: null, serverURL: "", serverAuto: false, adv: false };
const ANDROID_APK = "https://github.com/Eyebright/Zephyr-HiFi-Kit/releases/download/v1.17/Zephyr-Connect-1.17.apk";
// The console origin is usually loopback, which a terminal cannot reach, so the
// server-derived address wins once known and the operator can still override it.
function serverBase() { return (WZ.serverURL || SERVER_BASE || location.origin).replace(/\/+$/, ""); }
// A hand-edited value is authoritative; an adopted one is refreshed by each probe.
function syncServerURL() {
  const v = (val("wz-server") || "").trim();
  if (!v || v === (SERVER_BASE || location.origin) || v === WZ.serverURL) return;
  WZ.serverURL = v; WZ.serverAuto = false;
}
function adoptServerURL(r) {
  if ((!WZ.serverURL || WZ.serverAuto) && r && r.server_url) { WZ.serverURL = r.server_url; WZ.serverAuto = true; }
}
function installCmd() {
  if (WZ.arch === "android") return appT("m209", { id: ANDROID_APK, value: serverBase(), value2: WZ.token });
  return `curl -fsSL ${serverBase()}/dl/agent-install.sh | sudo bash -s -- --server ${serverBase()} --token ${WZ.token}`;
}
function openWizard() {
  Object.assign(WZ, { step: 1, alias: "", group: "", arch: "amd64", ttl: 1800, note: "", token: "", expiresAt: 0, nodeId: "", node: null,
    method: "manual", sshForm: { host: "", port: "22", user: "", auth: "password" }, sshInfo: null, sshCred: null, jobId: "", job: null, serverURL: "", serverAuto: false, adv: false });
  renderWizard();
  prefetchServerURL();
}
// location.origin is usually loopback and a terminal cannot reach it, so ask the
// server which address its own LAN interfaces answer on and pre-fill the field.
async function prefetchServerURL() {
  try {
    const r = await api("GET", "/nodes/install-info");
    adoptServerURL(r);
    const el = $("#wz-server");
    if (el && WZ.serverURL && document.activeElement !== el) el.value = WZ.serverURL;
  } catch (e) { /* origin fallback stays, later probe/token calls correct it */ }
}
function wzStepsHtml() {
  const labels = [appT("m210"), appT("m211"), appT("m033")];
  return `<div class="wz-steps">` + labels.map((s, i) => {
    const n = i + 1, cls = WZ.step === n ? "active" : WZ.step > n ? "done" : "";
    return `<div class="wz-step ${cls}"><span class="w-dot">${WZ.step > n ? icon("check", 12) : n}</span><span class="w-lbl">${esc(s)}</span></div>` + (n < 3 ? `<div class="wz-line"></div>` : "");
  }).join("") + `</div>`;
}
function renderWizard() {
  let body = "", foot = "";
  if (WZ.step === 1) {
    body = wzStepsHtml() + wzStep1();
    const ssh = WZ.method === "ssh";
    const probed = ssh && !!WZ.sshInfo;
    const primary = probed
      ? `<button class="btn primary" data-act="wz-ssh-install">${icon("shield", 14)} ${appH("m916")}</button>`
      : ssh
        ? `<button class="btn primary" data-act="wz-ssh-probe">${icon("server", 14)} ${appH("m907")}</button>`
        : `<button class="btn primary" data-act="wz-next">${appH("m212")} ${icon("chevR", 14)}</button>`;
    const back = probed ? `<button class="btn ghost" data-act="wz-ssh-reset">${appH("m917")}</button>` : "";
    foot = `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button>${back}<div class="spacer"></div>${primary}`;
  } else if (WZ.step === 2) {
    body = wzStepsHtml() + wzStep2();
    foot = `<button class="btn ghost" data-act="wz-back">${icon("chevL", 14)} ${appH("m213")}</button><button class="btn ghost" data-act="modal-close">${appH("m063")}</button>`;
  } else {
    body = wzStepsHtml() + wzStep3();
    foot = `<button class="btn primary" data-act="modal-close">${appH("m033")}</button>`;
  }
  openModal(`${icon("plus", 18)} ${appH("m214")}`, body, foot, { narrow: true, onClose: () => { stopPoll("wz:token"); stopPoll("wz:cd"); stopPoll("wz:job"); } });
}
function wzStep1() {
  const opt = (v, l, cur) => `<option value="${v}" ${v === cur ? "selected" : ""}>${esc(l)}</option>`;
  const seg = (v, label, cur) => `<button class="btn sm ${v === cur ? "primary" : "ghost"}" data-act="wz-method" data-v="${v}">${esc(label)}</button>`;
  // The terminal reports its own architecture and distribution once it registers, and
  // group/notes stay editable in the device card, so only the name is asked for here.
  let h = `<div id="wz-err"></div>
    <div class="field"><label>${appH("m897")}</label><div class="seg-row">${seg("manual", appT("m898"), WZ.method)}${seg("ssh", appT("m899"), WZ.method)}</div></div>
    <div class="field"><label>${appH("m219")}</label><input id="wz-alias" class="inp" placeholder="${appH("m220")}" value="${esc(WZ.alias)}" maxlength="60"><div class="f-hint">${appH("m995")}</div></div>`;
  if (WZ.method === "ssh" && WZ.sshInfo) {
    const i = WZ.sshInfo, f = WZ.sshForm;
    h += `<div class="token-box col">
      <div><b>${esc(i.hostname || f.host)}</b> · ${esc(f.user)}@${esc(f.host)}:${esc(f.port)}</div>
      <div class="mono u-break12">${appH("m909")}: ${esc(i.fingerprint)}</div>
      <div class="ssh-meta">
        <span>${appH("m912")}: ${esc(i.arch || "—")}</span><span>${appH("m911")}: ${esc(i.os_release || "—")}</span>
        <span>${appH("m913")}: ${esc(appT(i.sudo === "root" ? "m1002" : i.sudo === "passwordless" ? "m914" : i.sudo === "none" ? "m1003" : "m915"))}</span>
        ${i.has_agent ? `<span class="badge ok">hifihub-agent</span>` : ""}
      </div>
      <div class="f-hint">${appH("m931")}</div>
    </div>`;
  } else if (WZ.method === "ssh") {
    const f = WZ.sshForm, key = f.auth === "key";
    h += `<div class="f-row">
      <div class="field"><label>${appH("m900")}</label><input id="wz-ssh-host" class="inp" placeholder="192.168.0.123" value="${esc(f.host)}" maxlength="253"></div>
      <div class="field w-port"><label>${appH("m930")}</label><input id="wz-ssh-port" class="inp" value="${esc(f.port)}" inputmode="numeric" maxlength="5"></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m901")}</label><input id="wz-ssh-user" class="inp" placeholder="pi" value="${esc(f.user)}" maxlength="64" autocomplete="username"></div>
      <div class="field"><label>${appH("m902")}</label><select id="wz-ssh-auth" class="inp" data-change="wz-ssh-auth">${opt("password", appT("m903"), f.auth)}${opt("key", appT("m904"), f.auth)}</select></div>
    </div>
    ${key
      ? `<div class="field"><label>${appH("m904")}</label><textarea id="wz-ssh-key" class="inp mono-note" rows="5" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"></textarea>
         <input id="wz-ssh-passphrase" class="inp mt8" placeholder="${appH("m905")}" autocomplete="off"></div>`
      : `<div class="field"><label>${appH("m903")}</label><input id="wz-ssh-pass" class="inp" type="password" autocomplete="current-password" placeholder="${appH("m903")}"></div>`}
    <div class="f-hint">${appH("m906")}</div>`;
  } else {
    h += `<div class="field"><label>${appH("m223")}</label><select id="wz-arch" class="inp">${opt("amd64", "amd64 (x86_64)", WZ.arch)}${opt("arm64", "arm64 (aarch64)", WZ.arch)}${opt("armhf", "armhf", WZ.arch)}${opt("armv7hf", "armv7hf", WZ.arch)}${opt("android", "Android (arm64)", WZ.arch)}</select></div>`;
  }
  // Collapsed by default: the fields still read back from the DOM, so hiding them
  // costs nothing unless the operator has an unusual network or schedule.
  h += `<details class="settings-advanced" id="wz-adv"${WZ.adv ? " open" : ""}><summary>${appH("m994")}</summary>
    <div class="f-row">
      <div class="field"><label>${appH("m221")}</label><input id="wz-group" class="inp" placeholder="${appH("m222")}" value="${esc(WZ.group)}" maxlength="40"></div>
      <div class="field"><label>${appH("m226")}</label><input id="wz-note" class="inp" placeholder="${appH("m227")}" value="${esc(WZ.note)}" maxlength="120"></div>
    </div>
    <div class="field"><label>${appH("m225")}</label><select id="wz-ttl" class="inp">${opt("600", appT("m215"), String(WZ.ttl))}${opt("1800", appT("m216"), String(WZ.ttl))}${opt("3600", appT("m217"), String(WZ.ttl))}${opt("86400", appT("m218"), String(WZ.ttl))}</select></div>
    <div class="field"><label>${appH("m971")}</label><input id="wz-server" class="inp" placeholder="http://192.168.0.16:8080" value="${esc(WZ.serverURL || SERVER_BASE || location.origin)}" maxlength="200" autocomplete="off"><div class="f-hint">${appH("m972")}</div></div>
  </details>
    <div class="f-hint">${appH("m228")}</div>`;
  return h;
}

function wzStep2() {
  if (WZ.method === "ssh") {
    const failed = WZ.job && WZ.job.state === "failed";
    return `<div class="field"><label>${appH("m235")}</label>
      <div class="f-hint">${appH("m237")} <span class="wz-count" id="wz-cd">--:--</span> ${appH("m238")}</div>
    </div>
    <div id="wz-prog">${sshProgressHtml()}</div>` + (failed ? "" : `<div class="waiting"><span class="w-pulse"></span><div class="u-flex1x"><div class="w-txt">${appH("m239")}</div><div class="w-sub">${appH("m240")}</div></div><span class="spin"></span></div>`);
  }
  const android = WZ.arch === "android";
  const installPanel = android
    ? `<div class="field"><label>${appH("m229")}</label>
      <div class="f-hint">${appH("m230")}</div>
      <div class="f-hint">${appH("androidNumericHint")}</div>
      <a class="btn sm block" href="${ANDROID_APK}" target="_blank" rel="noopener">${icon("download", 14)} ${appH("m231")}</a>
      <div class="cmd-box wrap"><span id="wz-cmd">${esc(installCmd())}</span></div>
      <button class="btn sm block" data-act="wz-copy-cmd">${icon("copy", 14)} ${appH("m232")}</button>
    </div>`
    : `<div class="field"><label>${appH("m233")}</label>
      <div class="cmd-box"><span class="c-prompt">$</span><span id="wz-cmd">${esc(installCmd())}</span></div>
      <button class="btn sm block" data-act="wz-copy-cmd">${icon("copy", 14)} ${appH("m234")}</button>
    </div>`;
  return `<div class="field"><label>${appH("m235")}</label>
      <div class="token-box"><span class="tok" id="wz-token">${esc(WZ.token)}</span><button class="btn xs" data-act="wz-copy-token">${icon("copy", 13)} ${appH("m236")}</button></div>
      <div class="f-hint">${appH("m237")} <span class="wz-count" id="wz-cd">--:--</span> ${appH("m238")}</div>
    </div>
    ${installPanel}
    <div class="waiting"><span class="w-pulse"></span><div class="u-flex1x"><div class="w-txt">${appH("m239")}</div><div class="w-sub">${appH("m240")}</div></div><span class="spin"></span></div>`;
}
const SSH_STAGE_LABEL = { connect: "m920", download: "m921", install: "m922", verify: "m923" };
// The install job finishes before the registration token is redeemed, so the node id may
// still be unknown here. Either way the entry is the flow the wizard already has: the
// authorize action for a known terminal, otherwise the terminal list that offers it.
function wzAuthEntry() {
  return WZ.nodeId
    ? `<button class="btn sm" data-act="wz-auth" data-id="${esc(WZ.nodeId)}">${appH("m242")}</button>`
    : `<button class="btn sm" data-act="nav" data-view="nodes">${appH("m1030")}</button>`;
}
function sshProgressHtml() {
  const names = ["connect", "download", "install", "verify"];
  const job = WZ.job;
  const steps = (job && job.steps && job.steps.length) ? job.steps : names.map(n => ({ name: n, state: "pending" }));
  let h = `<div class="ssh-steps">` + steps.map(s => {
    const mark = s.state === "done" ? icon("check", 13) : s.state === "running" ? `<span class="spin"></span>` : s.state === "failed" ? icon("alert", 13) : `<span class="sdot"></span>`;
    const color = s.state === "done" ? "var(--green)" : s.state === "failed" ? "var(--red)" : s.state === "running" ? "var(--gold)" : "var(--muted)";
    return `<div class="ssh-step" style="color:${color}"><span class="ssh-step-mark">${mark}</span><span class="ssh-step-label">${esc(appT(SSH_STAGE_LABEL[s.name] || s.name))}</span>${s.detail ? `<span class="mono ssh-step-detail">${esc(s.detail)}</span>` : ""}</div>`;
  }).join("") + `</div>`;
  if (job && job.state === "done") {
    h += `<div class="banner ok">${icon("check", 15)}<span>${appH("m927")}</span></div>`;
    // A finished install only proves the agent is on the machine. Until the operator
    // approves it, the terminal holds no seat, so it is excluded from update convergence
    // and from playback — say so here rather than let the fleet table look stuck.
    if (job.awaiting_authorization) h += `<div class="banner warn">${icon("shield", 15)}<div class="u-flex1x"><span>${appH("m1029")}</span>${wzAuthEntry()}</div></div>`;
  }
  if (job && job.state === "failed") {
    h += `<div class="banner warn">${icon("alert", 15)}<div class="u-flex1x"><b>${appH("m924")}</b><div class="mono ssh-step-error">${esc(job.error || "")}</div></div></div>
      <button class="btn sm block mt8" data-act="wz-ssh-retry">${icon("refresh", 14)} ${appH("m925")}</button>`;
  }
  return h;
}
function wzStep3() {
  const n = WZ.node || { node_id: WZ.nodeId, alias: WZ.alias };
  return `<div class="banner ok">${icon("check", 16)}<div><b>${esc(n.alias || shortId(n.node_id))}</b> ${appH("m241")}</div></div>
    <div class="tiles c2">
      <button class="tile" style="--tc:var(--green)" data-act="wz-auth" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("shield", 16)}</span><span class="t-name">${appH("m242")}</span><span class="t-sub">${appH("m243")}</span></button>
      <button class="tile" style="--tc:var(--amber)" data-act="wz-config" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("sliders", 16)}</span><span class="t-name">${appH("m244")}</span><span class="t-sub">${appH("m245")}</span></button>
      <button class="tile" style="--tc:var(--cyan)" data-act="wz-console" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("terminal", 16)}</span><span class="t-name">${appH("m246")}</span><span class="t-sub">${appH("m247")}</span></button>
      <button class="tile" style="--tc:var(--violet)" data-act="wz-detail" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("eye", 16)}</span><span class="t-name">${appH("m248")}</span><span class="t-sub">${appH("m249")}</span></button>
    </div>`;
}
async function wzNext() {
  wzSync();
  const errEl = $("#wz-err");
  const fail = m => { if (errEl) errEl.innerHTML = `<div class="f-err mb12">${esc(m)}</div>`; };
  if (!WZ.alias) return fail(appT("m250"));
  if (S.nodes.some(n => (n.alias || "").trim().toLowerCase() === WZ.alias.toLowerCase())) return fail(appT("m251"));
  try {
    const r = await api("POST", "/nodes/token", { ttl_seconds: WZ.ttl, arch: WZ.arch, digits: WZ.arch === "android" ? 8 : 0 });
    adoptServerURL(r);
    WZ.token = r.token; WZ.expiresAt = ts(r.expires_at) || (Math.floor(Date.now() / 1000) + WZ.ttl);
    WZ.step = 2; renderWizard(); startWzPolls();
  } catch (e) { fail(e.message); }
}
function startWzPolls() {
  poll("wz:cd", tickWzCountdown, 1000, true);
  poll("wz:token", wzCheckToken, 2000);
  if (WZ.jobId) poll("wz:job", wzCheckJob, 1500, true);
}
function tickWzCountdown() {
  const el = $("#wz-cd"); if (!el) return;
  const left = Math.max(0, WZ.expiresAt - Math.floor(Date.now() / 1000));
  el.textContent = `${p2(Math.floor(left / 60))}:${p2(left % 60)}`;
  el.classList.toggle("expired", left <= 0);
  if (left <= 0) {
    stopPoll("wz:token"); stopPoll("wz:cd");
    const w = $(".waiting");
    if (w) w.innerHTML = `${icon("clock", 18)}<div class="u-flex1x"><div class="w-txt txt-warn">${appH("m252")}</div><div class="w-sub">${appH("m253")}</div></div><button class="btn sm primary" data-act="wz-reissue">${appH("m254")}</button>`;
  }
}
async function wzReissue() {
  try {
    const r = await api("POST", "/nodes/token", { ttl_seconds: WZ.ttl, arch: WZ.arch, digits: WZ.arch === "android" ? 8 : 0 });
    WZ.token = r.token; WZ.expiresAt = ts(r.expires_at) || (Math.floor(Date.now() / 1000) + WZ.ttl);
    renderWizard(); startWzPolls();
  } catch (e) { toast(e.message, "err"); }
}
// Collapsed <details> children stay in the DOM, so every step-1 value can be read
// back before a re-render; without this an install-method or credential-type switch
// would silently discard what the operator already typed.
function wzSync() {
  const adv = $("#wz-adv"); if (adv) WZ.adv = adv.open;
  WZ.alias = val("wz-alias").trim(); WZ.group = val("wz-group").trim(); WZ.note = val("wz-note").trim();
  if ($("#wz-arch")) WZ.arch = val("wz-arch");
  const ttl = Number(val("wz-ttl")); if (ttl) WZ.ttl = ttl;
  syncServerURL();
}
function wzSshCreds() {
  const f = WZ.sshForm, key = f.auth === "key";
  const cred = key
    ? { key: val("wz-ssh-key"), passphrase: val("wz-ssh-passphrase") }
    : { password: val("wz-ssh-pass") };
  f.host = val("wz-ssh-host").trim(); f.port = val("wz-ssh-port").trim(); f.user = val("wz-ssh-user").trim();
  return cred;
}
async function wzSshProbe() {
  wzSync();
  const errEl = $("#wz-err");
  const fail = m => { if (errEl) errEl.innerHTML = `<div class="f-err mb12">${esc(m)}</div>`; };
  if (!WZ.alias) return fail(appT("m250"));
  if (S.nodes.some(n => (n.alias || "").trim().toLowerCase() === WZ.alias.toLowerCase())) return fail(appT("m251"));
  const cred = wzSshCreds(), f = WZ.sshForm;
  if (!f.host) return fail(appT("m900"));
  if (!f.user) return fail(appT("m901"));
  if (!cred.password && !cred.key) return fail(appT("m903"));
  const btn = $('[data-act="wz-ssh-probe"]');
  if (btn) { btn.disabled = true; btn.innerHTML = `${icon("refresh", 14)} ${appH("m908")}`; }
  try {
    const r = await api("POST", "/nodes/ssh/probe", { host: f.host, port: Number(f.port) || 22, user: f.user,
      password: cred.password || "", private_key: cred.key || "", passphrase: cred.passphrase || "" });
    WZ.sshInfo = r; WZ.sshCred = cred; adoptServerURL(r); renderWizard();
  } catch (e) {
    if (btn) { btn.disabled = false; btn.innerHTML = `${icon("server", 14)} ${appH("m907")}`; }
    fail(e.message);
  }
}
async function wzSshInstall() {
  const c = WZ.sshCred || {}, f = WZ.sshForm;
  if (!WZ.sshInfo || (!c.password && !c.key)) { WZ.sshInfo = null; renderWizard(); return; }
  wzSync();
  try {
    const tok = await api("POST", "/nodes/token", { ttl_seconds: WZ.ttl });
    adoptServerURL(tok);
    WZ.token = tok.token; WZ.expiresAt = ts(tok.expires_at) || (Math.floor(Date.now() / 1000) + WZ.ttl);
    const job = await api("POST", "/nodes/ssh/install", { host: f.host, port: Number(f.port) || 22, user: f.user,
      password: c.password || "", private_key: c.key || "", passphrase: c.passphrase || "",
      fingerprint: WZ.sshInfo.fingerprint, server_url: serverBase(), token: WZ.token });
    WZ.jobId = job.job_id; WZ.job = null; WZ.sshCred = null;
    WZ.step = 2; renderWizard(); startWzPolls();
  } catch (e) { toast(e.message, "err"); }
}
async function wzCheckJob() {
  if (!WZ.jobId) return;
  let r; try { r = await api("GET", `/nodes/ssh/jobs/${enc(WZ.jobId)}`); } catch (e) { return; }
  WZ.job = r;
  const el = $("#wz-prog"); if (el) el.innerHTML = sshProgressHtml();
  if (r.state !== "running") stopPoll("wz:job");
}
function wzSshRetry() {
  stopPoll("wz:job"); stopPoll("wz:token"); stopPoll("wz:cd");
  WZ.jobId = ""; WZ.job = null; WZ.sshInfo = null; WZ.sshCred = null; WZ.step = 1;
  renderWizard();
}
async function wzCheckToken() {
  if (!WZ.token) return;
  let r; try { r = await api("GET", `/nodes/token/${enc(WZ.token)}`); } catch (e) { return; }
  if (r && r.used) {
    stopPoll("wz:token"); stopPoll("wz:cd"); stopPoll("wz:job");
    WZ.nodeId = r.node_id || WZ.nodeId;
    try { await api("PATCH", `/nodes/${enc(WZ.nodeId)}`, { alias: WZ.alias, group: WZ.group, note: WZ.note }); } catch (e) { /* alias best-effort */ }
    try { WZ.node = await api("GET", `/nodes/${enc(WZ.nodeId)}`); } catch (e) { WZ.node = { node_id: WZ.nodeId, alias: WZ.alias }; }
    WZ.step = 3; renderWizard();
    toast(appT("m255", { name: WZ.alias || shortId(WZ.nodeId) }), "ok");
    refreshCurrent();
  }
}

/* ---------- shared tile builder ---------- */
function tile(ic, name, sub, act, color, id) {
  return `<button class="tile" style="--tc:var(--${color})" data-act="${act}" ${id ? `data-id="${esc(id)}"` : ""}><span class="t-ic">${icon(ic, 16)}</span><span class="t-name">${esc(name)}</span><span class="t-sub">${esc(sub)}</span></button>`;
}
const CMD_ZH = { get "os-check"() { return appT("m256"); }, get "os-upgrade"() { return appT("m257"); }, get netdiag() { return appT("m258"); }, get "apt-install"() { return appT("m259"); }, get "apt-source"() { return appT("m260"); }, get "agent-upgrade"() { return appT("m261"); } };

/* ---- shared server-side playback queue actions ---- */
async function queueMove(deviceKey, dir) {
  const target = requirePlaybackDevice(deviceKey); if (!target) { guidePlaybackDevice(dir); return; }
  try {
    await api("POST", `/nodes/${enc(target.id)}/queue/${dir}?device_key=${enc(deviceKey)}`);
    toast(dir === "next" ? appT("m263") : appT("m264"), "ok");
  } catch (e) { toast(e.message, "err"); }
  await queueAfter(deviceKey);
}

/* ---------- keyboard shortcuts ---------- */
function hotkeyTyping(t) {
  return !!(t && (t.isContentEditable || (t.closest && t.closest("input,textarea,select,[contenteditable=true]"))));
}
async function hotkeySeek(deltaSec) {
  const key = PB.deviceKey; if (!key) return;
  const p = S.play[key] || {};
  if (!(p.playing || p.state === "paused")) return;
  const target = requirePlaybackDevice(key); if (!target) return;
  const rate = p.rate || 0, total = p.duration_ms || 0;
  let elapsed = rate && p.pts ? p.pts / rate * 1000 : 0;
  if (total && elapsed > total) elapsed = total;
  const targetMS = Math.max(0, Math.round(elapsed + deltaSec * 1000));
  try { await api("POST", `/nodes/${enc(target.id)}/seek`, { position_ms: total ? Math.min(targetMS, total) : targetMS, device_key: key }); }
  catch (e) { toast(e.message, "err"); }
  await refreshPlayerBar();
}
async function hotkeyVolume(delta) {
  const key = PB.deviceKey; if (!key) return;
  const slider = $("#pb-volume"), p = S.play[key] || {};
  const current = slider ? Number(slider.value) : Number(p.volume == null ? 100 : p.volume);
  const next = clamp(current + delta, 0, 100);
  if (next === current) return;
  const target = requirePlaybackDevice(key); if (!target) return;
  try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: next, device_key: key }); }
  catch (e) { toast(e.message, "err"); }
  await refreshPlayerBar();
}
async function hotkeyMute() {
  const key = PB.deviceKey; if (!key) return;
  const p = S.play[key] || {};
  const current = Number(p.volume == null ? 100 : p.volume);
  if (current > 0) PB.mutePrev[key] = current;
  const target = requirePlaybackDevice(key); if (!target) return;
  try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: current > 0 ? 0 : (PB.mutePrev[key] || 50), device_key: key }); }
  catch (e) { toast(e.message, "err"); }
  await refreshPlayerBar();
}
function openHotkeys() {
  const rows = [["Space", appT("hkPlayPause")], ["← / →", appT("hkPrevNext")], ["Ctrl + ← / →", appT("hkSeek")], ["↑ / ↓", appT("hkVolume")], ["M", appT("hkMute")], ["F", appT("hkFavorite")], ["/", appT("hkSearch")], ["?", appT("hkHelp")], ["Esc", appT("hkClose")]];
  openModal(`${icon("info", 18)} ${appT("hotkeysTitle")}`, `<div class="q-list">${rows.map(([key, label]) => `<div class="q-row"><span class="hk-key mono">${esc(key)}</span><span class="q-info"><span class="q-title">${esc(label)}</span></span></div>`).join("")}</div><p class="f-hint">${appT("hkNote")}</p>`, `<button class="btn ghost" data-act="modal-close">${appH("m040")}</button>`, { narrow: true });
}
async function hotkeyMove(dir) {
  if (!PB.deviceKey) { toast(appT("m174"), "warn"); guidePlaybackDevice(dir); return; }
  await queueMove(PB.deviceKey, dir);
}
function onHotkey(e) {
  if (e.defaultPrevented || e.altKey || e.metaKey) return;
  if (hotkeyTyping(e.target)) return;
  const key = e.key;
  if (e.ctrlKey) {
    if (key === "ArrowLeft" || key === "ArrowRight") { e.preventDefault(); hotkeySeek(key === "ArrowLeft" ? -10 : 10); }
    return;
  }
  if (key === " " || key === "Spacebar") {
    if (e.target && e.target.matches && e.target.matches("button,a,summary,[role=button]")) return;
    e.preventDefault(); if (PB.deviceKey) playPause(PB.deviceKey);
    return;
  }
  if (key === "ArrowLeft") { e.preventDefault(); hotkeyMove("prev"); }
  else if (key === "ArrowRight") { e.preventDefault(); hotkeyMove("next"); }
  else if (key === "ArrowUp") { e.preventDefault(); hotkeyVolume(5); }
  else if (key === "ArrowDown") { e.preventDefault(); hotkeyVolume(-5); }
  else if (key === "m" || key === "M") hotkeyMute();
  else if (key === "f" || key === "F") { const b = $("#pb-favorite"); if (b && !b.disabled) b.click(); }
  else if (key === "?") { e.preventDefault(); openHotkeys(); }
}
async function queueJump(deviceKey, idx) {
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try { await api("POST", `/nodes/${enc(target.id)}/queue/jump?device_key=${enc(deviceKey)}`, { index: idx }); toast(appT("m265"), "ok"); }
  catch (e) { toast(e.message, "err"); }
  await queueAfter(deviceKey);
}
async function queueRemove(deviceKey, idx) {
  const q = S.nodeQueue[deviceKey]; if (!q) return;
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  const ids = (q.tracks || []).map(t => t.track_id);
  if (idx < 0 || idx >= ids.length) return;
  // Single-row verb: the server re-clamps the cursor, folds shuffle rows and
  // steps the current track itself, so the panel no longer rewrites the table.
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/queue/remove`, { index: idx, device_key: deviceKey });
    if (r && r.queue) S.nodeQueue[deviceKey] = r.queue;
    toast(appT("m266"), "ok");
  }
  catch (e) { toast(e.message, "err"); }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await syncPlayUI();
}
async function queueClear(deviceKey) {
  closeSleepPopovers();
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try {
    S.nodeQueue[deviceKey] = await api("PUT", `/nodes/${enc(target.id)}/queue`, { track_ids: [], position: 0, device_key: deviceKey });
    await api("POST", `/nodes/${enc(target.id)}/stop?device_key=${enc(deviceKey)}`);
    toast(appT("m267"), "ok");
  } catch (e) { toast(e.message, "err"); }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await syncPlayUI();
}
// The lighter verb of the same menu: rows up to and including the cursor are
// already played or currently playing, so they stay exactly where they are and
// only the unplayed suffix is dropped. Whole-table overwrite with the cursor
// unchanged keeps the queue invariant, and the device simply stops when the
// current track ends, so no stop request belongs here.
// 1.11 把「清空」拆成两选弹层，可现场真正想做的两件事一眼就能分辨：点一下丢掉后面
// 未播放的尾段，双击整表清空——弹层反而多一次展开。于是改回单按钮 + 双击判定窗：
// 第一次点击只挂 260ms 定时器，窗口内再点一次就取消定时器并清空整表。判定窗不能省：
// 若首次点击立即生效，双击的人会先收到「未播放的曲目已清空」再收到「已清空」，等于
// 替他们做了一个本不打算做的动作。
let PLY_CLEAR_PENDING = null, PLY_CLEAR_TIMER = 0;
const PLY_CLEAR_DBL_MS = 260;
function plyClear(deviceKey) {
  if (!deviceKey) return;
  if (PLY_CLEAR_PENDING === deviceKey) {
    clearTimeout(PLY_CLEAR_TIMER);
    PLY_CLEAR_PENDING = null;
    return queueClear(deviceKey);
  }
  clearTimeout(PLY_CLEAR_TIMER);
  PLY_CLEAR_PENDING = deviceKey;
  PLY_CLEAR_TIMER = setTimeout(() => {
    PLY_CLEAR_PENDING = null;
    queueClearPending(deviceKey);
  }, PLY_CLEAR_DBL_MS);
}
async function queueClearPending(deviceKey) {
  closeSleepPopovers();
  const q = S.nodeQueue[deviceKey];
  const ids = ((q && q.tracks) || []).map(t => t.track_id);
  if (!ids.length) { toast(appT("m878"), "warn"); return; }
  const pos = queuePosition(q);
  if (pos >= ids.length - 1) { toast(appT("plyClearPendingEmpty"), "warn"); return; }
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try {
    S.nodeQueue[deviceKey] = await api("PUT", `/nodes/${enc(target.id)}/queue`, { track_ids: ids.slice(0, pos + 1), position: pos, device_key: deviceKey });
    toast(appT("plyClearPendingDone"), "ok");
  } catch (e) { toast(e.message, "err"); }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await syncPlayUI();
}

/* ================= OS UPDATES ================= */
const OSC = { id: "", state: null, sel: new Set(), busy: false, cmdId: "", cmdType: "", tries: 0, log: "", err: "", result: "" };
async function openOsDrawer(id) {
  OSC.id = id; OSC.state = null; OSC.sel = new Set(); OSC.busy = false;
  OSC.cmdId = ""; OSC.cmdType = ""; OSC.tries = 0; OSC.log = ""; OSC.err = ""; OSC.result = "";
  openDrawer(appH("m268"), esc(id), empty("refresh", appT("m269"), "", true), "", { ctx: { kind: "os", id }, back: { act: "node-open", id } });
  try { OSC.state = await api("GET", `/nodes/${enc(id)}/osupdates`); }
  catch (e) { OSC.err = e.message; }
  // The copyable upgrade command rides on the system read, which the host drawer may
  // already have loaded. Without it the footer states the limit instead of guessing.
  if (isHostNode(id) && !S.nodeSystem[id]) {
    try { S.nodeSystem[id] = await api("GET", `/nodes/${enc(id)}/system`); }
    catch (e) { /* 无管理员权限时只少一个复制入口 */ }
  }
  if (drawerCtx && drawerCtx.kind === "os" && drawerCtx.id === id) repaintOs();
}
function osGuard() { return drawerCtx && drawerCtx.kind === "os" && drawerCtx.id === OSC.id; }
function repaintOs() { if (!osGuard()) return; setDrawerBody(osBody()); setDrawerFoot(osFoot()); }
function osBody() {
  const st = OSC.state || {}; const pkgs = st.packages || [];
  let h = "";
  if (OSC.err) h += `<div class="banner err">${icon("alert", 15)}<span>${esc(OSC.err)}</span></div>`;
  if (st.reboot_required) h += `<div class="banner warn">${icon("power", 15)}<span>${appH("m270")}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m271"), st.last_check ? fmtTime(st.last_check) + ` <span class="txt-faint">${ago(st.last_check)}</span>` : appH("m272")) +
    kvRow(appT("m273"), `<span class="mono">${esc(typeof (pkgs.length) === "number" ? appN(pkgs.length) : (pkgs.length))}</span>`) + `</div>`;
  if (OSC.busy) h += `<div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${appH("m275", { value: CMD_ZH[OSC.cmdType] || appT("m274") })}</div><div class="w-sub">${appH("m276")}</div></div><span class="spin">${icon("refresh", 16)}</span></div>`;
  if (!OSC.busy && OSC.result) {
    h += `<div class="banner ${OSC.result === "ok" ? "ok" : "err"}">${icon(OSC.result === "ok" ? "check" : "alert", 15)}<span>${appH("commandResult", { command: CMD_ZH[OSC.cmdType] || appT("m274"), result: appT(OSC.result === "ok" ? "m021" : "m277") })}</span></div>`;
    if (OSC.log) h += `<div class="log-box mb12">${esc(OSC.log)}</div>`;
  }
  h += `<div class="d-sec"><span class="lbl">${appH("m278")}</span>`;
  if (!pkgs.length) h += empty("check", st.last_check ? appT("m279") : appT("m280"), "", true);
  else {
    const allSel = pkgs.every(p => OSC.sel.has(p.name));
    // The host has no upgrade verb to select packages for, so its list carries no
    // checkboxes: a control with nothing to feed is worse than a shorter table.
    const host = isHostNode(OSC.id);
    const headCheck = host ? "" : `<th class="th-check"><label class="check"><input type="checkbox" data-change="os-pkg-all" ${allSel ? "checked" : ""} ${OSC.busy ? "disabled" : ""}><span class="box"></span></label></th>`;
    const rowCheck = p => host ? "" : `<td><label class="check"><input type="checkbox" data-change="os-pkg" data-name="${esc(p.name)}" ${OSC.sel.has(p.name) ? "checked" : ""} ${OSC.busy ? "disabled" : ""}><span class="box"></span></label></td>`;
    h += `<div class="tbl-wrap"><table class="tbl min0"><thead><tr>${headCheck}<th>${appH("m281")}</th><th>${appH("m282")}</th><th>${appH("m283")}</th></tr></thead><tbody>` +
      pkgs.map(p => `<tr>${rowCheck(p)}<td class="cell-mono">${esc(p.name)}</td><td class="cell-mono sub">${esc(p.current || "—")}</td><td class="cell-mono txt-ok">${esc(p.candidate || "—")}</td></tr>`).join("") +
      `</tbody></table></div>`;
  }
  h += `</div>`;
  return h;
}
function osFoot() {
  const n = OSC.sel.size;
  const check = `<button class="btn ghost" data-act="os-check" ${OSC.busy ? "disabled" : ""}>${icon("refresh", 15)} ${appH("m256")}</button><div class="spacer"></div>`;
  // On the server's own machine the upgrade is the operator's: the footer hands over the
  // command instead of a verb the server will refuse.
  if (isHostNode(OSC.id)) {
    const cmd = ((S.nodeSystem[OSC.id] || {}).packages || {}).upgrade_command || "";
    return cmd
      ? check + `<button class="btn primary" data-act="tc-copy-apt" data-id="${esc(OSC.id)}">${icon("copy", 15)} ${appH("osHostCopyCmd")}</button>`
      : check + `<div class="hint">${appH("osHostNoUpgrade")}</div>`;
  }
  return check + `<button class="btn primary" data-act="os-upgrade" ${OSC.busy || !n ? "disabled" : ""}>${icon("arrowUp", 15)} ${appH("m284", { count: n })}</button>`;
}
function isHostNode(id) { return (Array.isArray(S.nodes) ? S.nodes : []).some(n => n.node_id === id && n.local); }
async function runOsCommand(type) {
  if (OSC.busy) return;
  const packages = type === "os-upgrade" ? Array.from(OSC.sel) : [];
  if (type === "os-upgrade" && !packages.length) { toast(appT("m285"), "warn"); return; }
  if (type === "os-upgrade") {
    const ok = await confirmDlg({ title: appT("m286"), message: appT("m287", { id: OSC.id, count: appN(packages.length) }), okText: appT("m288"), danger: false });
    if (!ok) return;
  }
  OSC.busy = true; OSC.cmdType = type; OSC.result = ""; OSC.log = ""; OSC.err = ""; OSC.tries = 0; OSC.cmdId = "";
  repaintOs();
  try {
    const c = await api("POST", `/nodes/${enc(OSC.id)}/commands`, { type, params: { packages } });
    OSC.cmdId = (c && c.id) || "";
    poll("os:cmd", osPollCmd, 1500);
  } catch (e) {
    OSC.busy = false;
    OSC.err = e.status === 409 ? appT("m289") : e.message;
    repaintOs(); toast(OSC.err, "err");
  }
}
async function osPollCmd() {
  if (!osGuard() || !OSC.busy) { stopPoll("os:cmd"); return; }
  OSC.tries++;
  try {
    const cs = await api("GET", `/nodes/${enc(OSC.id)}/commands`);
    const list = Array.isArray(cs) ? cs : [];
    const c = list.find(x => x.id === OSC.cmdId) ||
      list.filter(x => x.type === OSC.cmdType).sort((a, b) => ts(b.created_at) - ts(a.created_at))[0];
    const st = cmdStatus(c);
    if (st === "ok" || st === "err") {
      stopPoll("os:cmd");
      OSC.busy = false; OSC.result = st;
      let log = (c && c.log) || "";
      if (!log && c && c.data) { try { log = JSON.stringify(typeof c.data === "string" ? JSON.parse(c.data) : c.data, null, 2); } catch (e) { log = String(c.data); } }
      OSC.log = log;
      if (st === "ok" && OSC.cmdType === "os-upgrade") OSC.sel.clear();
      try { OSC.state = await api("GET", `/nodes/${enc(OSC.id)}/osupdates`); OSC.err = ""; } catch (e) { /* 保留旧状态 */ }
      // A finished host check changes the copyable command's context too, so the block
      // beside it refreshes rather than staying on the pre-check answer.
      if (isHostNode(OSC.id)) { try { S.nodeSystem[OSC.id] = await api("GET", `/nodes/${enc(OSC.id)}/system`); } catch (e) { /* 保留旧值 */ } }
      repaintOs();
      toast(appT("commandResult", { command: CMD_ZH[OSC.cmdType] || appT("m274"), result: appT(st === "ok" ? "m033" : "m034") }), st === "ok" ? "ok" : "err");
      refreshCurrent();
    } else if (OSC.tries > 160) {
      stopPoll("os:cmd"); OSC.busy = false;
      OSC.err = appT("m290"); repaintOs();
    }
  } catch (e) { /* 瞬时错误，继续轮询 */ }
}

/* ================= NETDIAG ================= */
const NETC = { id: "", state: null, busy: false, cmdId: "", tries: 0, err: "" };
async function openNetDrawer(id) {
  NETC.id = id; NETC.state = null; NETC.busy = false; NETC.cmdId = ""; NETC.tries = 0; NETC.err = "";
  openDrawer(appH("m258"), esc(id), empty("wifi", appT("m291"), "", true), "", { ctx: { kind: "net", id }, back: { act: "node-open", id } });
  try { NETC.state = await api("GET", `/nodes/${enc(id)}/netdiag`); }
  catch (e) { NETC.err = e.message; }
  if (drawerCtx && drawerCtx.kind === "net" && drawerCtx.id === id) repaintNet();
}
function netGuard() { return drawerCtx && drawerCtx.kind === "net" && drawerCtx.id === NETC.id; }
function repaintNet() { if (!netGuard()) return; setDrawerBody(netBody()); setDrawerFoot(netFoot()); }
function netBody() {
  const st = NETC.state || {}; const rs = st.results || [];
  let h = "";
  if (NETC.err) h += `<div class="banner err">${icon("alert", 15)}<span>${esc(NETC.err)}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m292"), st.at ? fmtTime(st.at) + ` <span class="txt-faint">${ago(st.at)}</span>` : appH("m293")) +
    kvRow(appT("m294"), `<span class="mono">${esc(typeof (rs.length) === "number" ? appN(rs.length) : (rs.length))}</span>`) + `</div>`;
  if (NETC.busy) h += `<div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${appH("m295")}</div><div class="w-sub">${appH("m296")}</div></div><span class="spin">${icon("refresh", 16)}</span></div>`;
  h += `<div class="d-sec"><span class="lbl">${appH("m297")}</span>`;
  if (!rs.length) h += empty("wifi", appT("m298"), "", true);
  else {
    h += `<div class="tbl-wrap"><table class="tbl min0"><thead><tr><th>${appH("m294")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th><th>${appH("m301")}</th></tr></thead><tbody>` +
      rs.map(r => `<tr><td>${esc(r.name || "—")}</td><td>${r.ok ? badge(appT("m302"), "ok") : badge(appT("m034"), "err")}</td><td class="cell-mono">${r.ms != null ? r.ms + " ms" : "—"}</td><td class="sub">${esc(r.detail || "—")}</td></tr>`).join("") +
      `</tbody></table></div>`;
  }
  h += `</div>`;
  return h;
}
function netFoot() {
  return `<div class="hint">${appH("m303")}</div><div class="spacer"></div>` +
    `<button class="btn cyan" data-act="net-run" ${NETC.busy ? "disabled" : ""}>${icon("activity", 15)} ${appH("m304")}</button>`;
}
async function runNetdiag() {
  if (NETC.busy) return;
  NETC.busy = true; NETC.err = ""; NETC.tries = 0; NETC.cmdId = "";
  repaintNet();
  try {
    const c = await api("POST", `/nodes/${enc(NETC.id)}/commands`, { type: "netdiag", params: {} });
    NETC.cmdId = (c && c.id) || "";
    poll("net:cmd", netPollCmd, 1500);
  } catch (e) { NETC.busy = false; NETC.err = e.message; repaintNet(); toast(e.message, "err"); }
}
async function netPollCmd() {
  if (!netGuard() || !NETC.busy) { stopPoll("net:cmd"); return; }
  NETC.tries++;
  try {
    const cs = await api("GET", `/nodes/${enc(NETC.id)}/commands`);
    const list = Array.isArray(cs) ? cs : [];
    const c = list.find(x => x.id === NETC.cmdId) ||
      list.filter(x => x.type === "netdiag").sort((a, b) => ts(b.created_at) - ts(a.created_at))[0];
    const st = cmdStatus(c);
    if (st === "ok" || st === "err") {
      stopPoll("net:cmd"); NETC.busy = false;
      try {
        NETC.state = await api("GET", `/nodes/${enc(NETC.id)}/netdiag`);
        NETC.err = st === "err" ? ((c && c.log) || appT("m305")) : "";
      } catch (e) { NETC.err = e.message; }
      repaintNet();
      toast(st === "ok" ? appT("m306") : appT("m307"), st === "ok" ? "ok" : "err");
    } else if (NETC.tries > 160) {
      stopPoll("net:cmd"); NETC.busy = false; NETC.err = appT("m308"); repaintNet();
    }
  } catch (e) { /* 瞬时错误，继续轮询 */ }
}

/* ================= CONSOLE ================= */
function openConsole(id) {
  const url = esc(`${API_BASE}/nodes/${enc(id)}/console/`);
  openModal(appH("m309", { id: shortId(id) }),
    `<div class="banner info mb12">${icon("terminal", 15)}<span>${appH("m310")}</span></div>` +
    `<iframe class="console-frame" src="${url}" title="${appH("m311")}" sandbox="allow-scripts allow-same-origin allow-forms"></iframe>`,
    `<a class="btn ghost" href="${url}" target="_blank" rel="noopener">${icon("external", 15)} ${appH("m312")}</a><div class="spacer"></div>` +
    `<button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
}

/* ================= NODE CONFIG ================= */
const CFG = { id: "", node: null, boms: [], license: null, apps: [], nodes: [], offline: 45, busy: false };
async function openConfig(id) {
  Object.assign(CFG, { id, node: null, boms: [], license: null, apps: [], nodes: [], offline: 45, busy: false });
  openModal(`${icon("sliders", 18)} ${appH("m313", { id: shortId(id) })}`, empty("refresh", appT("m314"), "", true), "");
  let n;
  try { n = await api("GET", `/nodes/${enc(id)}`); } catch (e) { closeModal(); toast(e.message, "err"); return; }
  CFG.node = n; CFG.offline = clamp(Number(n.offline_after) || 45, 15, 86400);
  const [boms, lic, apps, nodes] = await Promise.all([
    api("GET", "/boms?status=published").catch(() => []),
    readLicense().catch(() => null),
    api("GET", `/nodes/${enc(id)}/apps`).catch(() => []),
    readNodes().catch(() => [])
  ]);
  CFG.boms = Array.isArray(boms) ? boms : [];
  CFG.license = lic;
  CFG.apps = Array.isArray(apps) ? apps : (apps && apps.apps) || [];
  CFG.nodes = Array.isArray(nodes) ? nodes : [];
  if (!$(".modal") || CFG.id !== id) return;
  setModalBody(cfgBody()); setModalFoot(cfgFoot());
  paintCfgDrift(); paintCfgSeat();
}
function cfgBody() {
  const n = CFG.node;
  const pub = CFG.boms.filter(b => b.status === "published");
  const cur = n.bom_id ? `${n.bom_id}@${n.bom_version || 0}` : "";
  const bomOpts = [`<option value="" ${!cur ? "selected" : ""}>${appH("m315")}</option>`]
    .concat(pub.map(b => { const v = `${b.bom_id}@${b.version}`; return `<option value="${esc(v)}" ${v === cur ? "selected" : ""}>${esc(v)} · ${esc(b.role || appT("m316"))}</option>`; }));
  if (cur && !pub.some(b => `${b.bom_id}@${b.version}` === cur)) bomOpts.push(`<option value="${esc(cur)}" selected>${appH("m317", { value: cur })}</option>`);
  return `
  <div class="m-sec"><span class="lbl">${appH("m318")}</span>
    <div class="f-row">
      <div class="field"><label>${appH("m219")}</label><input id="cfg-alias" class="inp" maxlength="60" value="${esc(n.alias || "")}"></div>
      <div class="field"><label>${appH("m221")}</label><input id="cfg-group" class="inp" maxlength="40" value="${esc(n.group || "")}"></div>
    </div>
    <div class="field"><label>${appH("m226")}</label><input id="cfg-note" class="inp" maxlength="200" value="${esc(n.note || "")}"></div>
    <div class="field"><label>${appH("m319")}</label>
      <div class="stepper">
        <button class="step-btn" data-act="cfg-off" data-d="-15">−15</button>
        <span class="inp stepper-val" id="cfg-off-val">${esc(typeof (CFG.offline) === "number" ? appN(CFG.offline) : (CFG.offline))}s</span>
        <button class="step-btn" data-act="cfg-off" data-d="15">+15</button>
      </div>
      <div class="f-hint">${appH("m320")}</div>
    </div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m321")}</span>
    <div class="field"><select id="cfg-bom" class="inp" data-change="cfg-bom">${bomOpts.join("")}</select></div>
    <div id="cfg-drift"></div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m328")}</span>
    <div class="f-row mb12">
      <label class="switch"><input type="checkbox" id="cfg-pp" ${n.play_protect ? "checked" : ""}><span class="track"></span><span class="sw-lbl">${appH("m329")}</span></label>
      <label class="switch"><input type="checkbox" id="cfg-aos" ${n.auto_os_update ? "checked" : ""}><span class="track"></span><span class="sw-lbl">${appH("m330")}</span></label>
    </div>
    <div class="field"><label>${appH("m331")}</label><input id="cfg-win" class="inp mono" placeholder="${appH("m332")}" value="${esc(n.os_window || "")}"><div class="f-hint">${appH("m333")}</div></div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m334")}</span><div id="cfg-seat"></div></div>
  <div class="m-sec"><span class="lbl lbl-danger">${appH("m335")}</span>
    <div class="banner err">${icon("alert", 15)}<span>${appH("m336")}</span></div>
    <button class="btn danger" data-act="cfg-delete" data-id="${esc(n.node_id)}">${icon("trash", 15)} ${appH("m337")}</button>
  </div>`;
}
function cfgFoot() {
  return `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div>` +
    `<button class="btn primary" data-act="cfg-save" ${CFG.busy ? "disabled" : ""}>${icon("check", 15)} ${appH("m338")}</button>`;
}
function paintCfgDrift() {
  const el = $("#cfg-drift"); if (!el) return;
  const sel = val("cfg-bom");
  if (!sel) { el.innerHTML = `<div class="f-hint">${appH("m339")}</div>`; return; }
  const at = sel.lastIndexOf("@");
  const bid = sel.slice(0, at), bver = Number(sel.slice(at + 1)) || 0;
  const bom = CFG.boms.find(b => b.bom_id === bid && b.version === bver);
  const n = CFG.node;
  let h = "";
  if (n.bom_id === bid && (n.bom_version || 0) === bver) h += `<div class="banner ok">${icon("check", 15)}<span>${appH("m340")}</span></div>`;
  else if (n.bom_id) h += `<div class="banner warn">${icon("alert", 15)}<span>${appH("m341")} <span class="mono">${esc(n.bom_id)}@${n.bom_version || 0}</span> ${appH("m342")} <span class="mono">${esc(sel)}</span>${appH("m343")}</span></div>`;
  else h += `<div class="banner info">${icon("info", 15)}<span>${appH("m344")} <span class="mono">${esc(sel)}</span>${appH("m345")}</span></div>`;
  if (bom) {
    const want = new Map((bom.apps || []).map(a => [a.app_id, a.version || ""]));
    const have = new Map(CFG.apps.map(a => [a.app_id || a.id, a.version || ""]));
    const missing = [], mismatch = [], extra = [];
    for (const [id, v] of want) {
      if (!have.has(id)) missing.push(id + (v ? "@" + v : ""));
      else if (v && have.get(id) !== v) mismatch.push(`${id} ${have.get(id)} → ${v}`);
    }
    for (const [id] of have) if (!want.has(id)) extra.push(id);
    if (!missing.length && !mismatch.length && !extra.length) h += `<div class="f-hint txt-ok">${appH("m346")}</div>`;
    else {
      h += `<div class="f-hint">${appH("m347")}</div><div class="kv mt8">`;
      if (missing.length) h += kvRow(appT("m348"), missing.map(x => `<span class="mono txt-warn">${esc(x)}</span>`).join("、"));
      if (mismatch.length) h += kvRow(appT("m349"), mismatch.map(x => `<span class="mono txt-warn">${esc(x)}</span>`).join("、"));
      if (extra.length) h += kvRow(appT("m350"), extra.map(x => `<span class="mono txt-info">${esc(x)}</span>`).join("、"));
      h += `</div>`;
    }
  }
  el.innerHTML = h;
}
function paintCfgSeat() {
  const el = $("#cfg-seat"); if (!el) return;
  const n = CFG.node, lic = CFG.license;
  const used = CFG.nodes.filter(x => x.authorized).length;
  const builtin = Number(lic && lic.builtin_seats) || 3;
  const seats = Number(lic && lic.effective_seats) || builtin;
  const licensed = lic && lic.status === "activated";
  let h = "";
  if (!lic || lic.status === "none") h += `<div class="banner info">${icon("shield", 15)}<span>${appH("m353", { count: builtin })}</span><button class="btn violet xs" data-act="goto-keys">${appH("m354")}</button></div>`;
  else if (lic.status === "expired") h += `<div class="banner warn">${icon("alert", 15)}<span>${appH("m355", { count: builtin })}</span><button class="btn violet xs" data-act="goto-keys">${appH("m356")}</button></div>`;
  const pct = clamp(used / seats * 100, 0, 100);
  h += `<div class="seats"><div class="s-top"><span>${appH("m358")}${licensed ? "" : appH("m357")}</span><span class="mono">${esc(typeof (used) === "number" ? appN(used) : (used))} / ${esc(typeof (seats) === "number" ? appN(seats) : (seats))}</span></div><div class="seat-bar"><div class="seat-fill ${used > seats ? "over" : ""}" style="width:${pct}%"></div></div></div>`;
  if (used >= seats && !n.authorized) h += `<div class="f-hint txt-warn">${appH("m360")}${licensed ? "" : appH("m359")}。</div>`;
  h += `<div class="btn-row mt8">` +
    (n.authorized
      ? `${authBadge(n)}<button class="btn ghost sm" data-act="cfg-revoke" data-id="${esc(n.node_id)}">${icon("lock", 14)} ${appH("m361")}</button>`
      : `${authBadge(n)}<button class="btn primary sm" data-act="cfg-auth" data-id="${esc(n.node_id)}">${icon("unlock", 14)} ${appH("m362")}</button>`) +
    `</div>`;
  el.innerHTML = h;
}
function cfgOffStep(d) {
  CFG.offline = clamp(CFG.offline + d, 15, 86400);
  const el = $("#cfg-off-val"); if (el) el.textContent = appN(CFG.offline) + "s";
}
async function cfgAuth(revoke) {
  const id = CFG.id;
  try {
    await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`);
    CFG.node.authorized = !revoke;
    if (!revoke) CFG.node.authorized_at = Math.floor(Date.now() / 1000);
    paintCfgSeat(); toast(revoke ? appT("m363") : appT("m364"), "ok");
    refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
}
async function cfgSave() {
  if (CFG.busy) return;
  const alias = val("cfg-alias").trim();
  if (!alias) { toast(appT("m365"), "warn"); const el = $("#cfg-alias"); if (el) el.focus(); return; }
  const sel = val("cfg-bom");
  let bom_id = "", bom_version = 0;
  if (sel) { const at = sel.lastIndexOf("@"); bom_id = sel.slice(0, at); bom_version = Number(sel.slice(at + 1)) || 0; }
  const body = {
    alias, group: val("cfg-group").trim(), note: val("cfg-note").trim(),
    offline_after: CFG.offline, bom_id, bom_version,
    play_protect: checked("cfg-pp"), auto_os_update: checked("cfg-aos"), os_window: val("cfg-win").trim()
  };
  CFG.busy = true; setModalFoot(cfgFoot());
  try {
    await api("PATCH", `/nodes/${enc(CFG.id)}`, body);
    toast(appT("m366"), "ok");
    const id = CFG.id;
    closeModal();
    if (drawerCtx && drawerCtx.kind === "node" && drawerCtx.id === id) openNodeDrawer(id);
    await refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
  finally { CFG.busy = false; if ($(".modal")) setModalFoot(cfgFoot()); }
}
async function cfgDelete() {
  const n = CFG.node; if (!n) return;
  const ok = await confirmDlg({ title: appT("m367"), message: appT("m368", { name: n.alias || n.node_id }), okText: appT("m205") });
  if (!ok) return;
  await deleteNodes([n.node_id]);
}

/* ================= CATALOG ================= */
// The catalog is an admin surface that now lives under 播放设备, so the terminal workspace
// session decides what gets rendered: a read-only visitor sees the same inventory without
// buttons that can only fail.
function tcManage() { return typeof TC === "undefined" || TC.admin === true; }
function shellCatalog() {
  const manage = tcManage();
  return `<section class="card stagger" style="--i:0">
      ${secHead(`${icon("box", 17)} ${appH("m369")}`, manage ? `<button class="btn ghost sm" data-act="apt-sources">${icon("globe", 14)} ${appH("m532")}</button><button class="btn primary sm" data-act="app-create">${icon("plus", 14)} ${appH("m370")}</button>` : "")}
      <div id="cat-apps"></div>
    </section>
    <div id="bom-report"></div>
    <details class="settings-advanced mt16 stagger" style="--i:1">
      <summary>${icon("layers", 16)} ${appH("m956")}</summary>
      <section class="card mt12">
        ${secHead(`${icon("layers", 17)} ${appH("m371")}`, manage ? `<button class="btn ghost sm" data-act="bom-import">${icon("upload", 14)} ${appH("m372")}</button><button class="btn primary sm" data-act="bom-new">${icon("plus", 14)} ${appH("m373")}</button>` : "")}
        <div id="cat-boms"></div>
      </section>
    </details>`;
}
async function refreshCatalog() {
  const apps = await api("GET", "/apps");
  S.apps = Array.isArray(apps) ? apps : [];
  const boms = await api("GET", "/boms").catch(() => []);
  S.boms = Array.isArray(boms) ? boms : [];
  const pub = await api("GET", "/boms?status=published").catch(() => []);
  S.pubBoms = Array.isArray(pub) ? pub : [];
  paintApps(); paintBoms();
}
function appOriginBadge(origin) {
  const map = { distro: ["m934", "ok"], vendor: ["m935", "info"], self: ["m936", "warn"] };
  const m = map[origin] || map.self;
  return badge(appT(m[0]), m[1]);
}
function paintApps() {
  const el = $("#cat-apps"); if (!el) return;
  const list = S.apps.filter(a => hit(a.app_id, a.name, a.category, a.upstream, a.license, a.role, a.archs, a.notes));
  if (!list.length) {
    el.innerHTML = empty("box", S.apps.length ? appT("m374") : appT("m375"),
      S.apps.length || !tcManage() ? "" : `<button class="btn primary" data-act="app-create">${icon("plus", 15)} ${appH("m370")}</button>`);
    return;
  }
  const card = (a, i) => `
    <div class="card lift app-card stagger" style="--i:${i % 9}" data-act="app-open" data-id="${esc(a.app_id)}" role="button" tabindex="0">
      <div class="app-top"><span class="app-name">${esc(a.name || a.app_id)}</span>${catBadge(a.category)}</div>
      ${a.role ? `<div class="app-meta mt8">${esc(a.role)}</div>` : ""}
      <div class="app-meta"><span class="tag-mono">${esc(a.app_id)}</span>${appOriginBadge(a.origin)}${a.self_build_required ? badge(appT("m376"), "warn") : ""}${a.maintainer_state === "inactive" ? badge(appT("m377"), "err") : ""}</div>
      ${a.archs ? `<div class="app-meta mt8">${icon("cpu", 13)} <span class="mono">${esc(a.archs)}</span></div>` : ""}
      <div class="app-meta mt8">${icon("globe", 13)} ${esc(a.upstream || "—")} · ${esc(a.license || "—")}</div>
      ${a.notes ? `<div class="app-meta mt8 txt-faint">${esc(a.notes)}</div>` : ""}
      <div class="app-meta mt8">${appH("m378")} <span class="mono">${esc(a.default_channel || "stable")}</span><div class="spacer"></div><span class="txt-faint">${appH("m379")} ${icon("chevR", 13)}</span></div>
    </div>`;
  const pub = list.filter(a => a.origin === "distro" || a.origin === "vendor");
  const self = list.filter(a => !(a.origin === "distro" || a.origin === "vendor"));
  const group = (title, hint, items) => `<div class="settings-card-head mt16"><h3>${title} <span class="txt-faint">· ${appN(items.length)}</span></h3></div>
    <div class="f-hint mb12">${hint}</div>` +
    (items.length ? `<div class="grid cols-3">${items.map(card).join("")}</div>` : empty("box", appT("m941"), "", true));
  el.innerHTML = group(appH("m932"), appH("m938"), pub) + group(appH("m933"), appH("m939"), self);
}
const APPV = { id: "", app: null, versions: [], busy: false };
async function openAppModal(id) {
  APPV.id = id; APPV.app = null; APPV.versions = []; APPV.busy = false;
  openModal(`${icon("box", 18)} ${esc(shortId(id))}`, empty("refresh", appT("m380"), "", true), "");
  try {
    const [app, vs] = await Promise.all([api("GET", `/apps/${enc(id)}`), api("GET", `/apps/${enc(id)}/versions`).catch(() => [])]);
    APPV.app = app; APPV.versions = Array.isArray(vs) ? vs : [];
  } catch (e) { closeModal(); toast(e.message, "err"); return; }
  if (!$(".modal") || APPV.id !== id) return;
  setModalBody(appModalBody());
  // A read-only visitor gets no write affordance at all: every one of these calls would
  // come back 需要管理员登录, so the footer only carries the close button for them.
  const manage = tcManage();
  setModalFoot(`${manage ? `<button class="btn ghost" data-act="app-upload" data-id="${esc(id)}">${icon("upload", 15)} ${appH("m381")}</button><button class="btn ghost" data-act="app-import-local" data-id="${esc(id)}">${icon("download", 15)} ${appH("m382")}</button>` : ""}<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
}
function lifecycleLabel(state) {
  return ({ available: appT("m049"), deprecated: appT("m050"), revoked: appT("m051") })[state] || state;
}
function appModalBody() {
  const a = APPV.app || {}, manage = tcManage();
  let h = `<div class="kv mb12">` +
    kvRow(appT("m383"), `<span class="mono">${esc(a.app_id || APPV.id)}</span>`) +
    kvRow(appT("m384"), esc(a.name || "—")) +
    kvRow(appT("m385"), catBadge(a.category)) +
    kvRow(appT("m937"), manage ? `<select class="inp sel-w150" data-change="app-origin" data-id="${esc(APPV.id)}">
      <option value="distro" ${a.origin === "distro" ? "selected" : ""}>${appH("m934")}</option>
      <option value="vendor" ${a.origin === "vendor" ? "selected" : ""}>${appH("m935")}</option>
      <option value="self" ${(a.origin || "self") === "self" ? "selected" : ""}>${appH("m936")}</option>
    </select>` : appOriginBadge(a.origin)) +
    kvRow(appT("m386"), esc(a.upstream || "—")) +
    kvRow(appT("m387"), esc(a.license || "—")) +
    kvRow(appT("m388"), `<span class="mono">${esc(a.default_channel || "stable")}</span>`) +
    kvRow(appT("m389"), a.maintainer_state === "inactive" ? badge(appT("m390"), "err") : badge(appT("m391"), "ok")) +
    `</div><div class="divider"></div><span class="lbl">${appH("m392", { count: appN(APPV.versions.length) })}</span>`;
  if (!APPV.versions.length) return h + empty("upload", appT("m393"), manage ? `<button class="btn primary sm" data-act="app-upload" data-id="${esc(APPV.id)}">${icon("upload", 14)} ${appH("m394")}</button>` : "", true);
  h += `<div class="tbl-wrap mt8"><table class="tbl"><thead><tr><th>${appH("m395")}</th><th>${appH("m223")}</th><th>${appH("m396")}</th><th>${appH("m397")}</th><th>SHA256</th><th>${appH("m398")}</th>${manage ? `<th class="u-right">${appH("m399")}</th>` : ""}</tr></thead><tbody>` +
    APPV.versions.map(v => `<tr>
      <td class="cell-mono">${esc(v.version)}<div class="sub">${esc(v.format || "")}</div></td>
      <td class="cell-mono">${esc(v.arch || "—")}</td>
      <td>${v.signed ? badge(appT("m400"), "ok") : badge(appT("m401"), "warn")}${v.banned ? " " + badge(appT("m402"), "err") : ""}</td>
      <td>${manage ? `<select class="inp sel-w104" data-change="ver-lc" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}">
        ${["available", "deprecated", "revoked"].map(s => `<option value="${s}" ${(v.lifecycle || "available") === s ? "selected" : ""}>${lifecycleLabel(s)}</option>`).join("")}
      </select>` : badge(lifecycleLabel(v.lifecycle || "available"), v.lifecycle === "revoked" ? "err" : v.lifecycle === "deprecated" ? "warn" : "ok")}</td>
      <td class="cell-mono sub" title="${esc(v.sha256 || "")}">${esc((v.sha256 || "—").slice(0, 10))}</td>
      <td class="cell-mono sub">${fmtBytes(v.size)}</td>
      ${manage ? `<td class="acts"><button class="btn ${v.banned ? "ghost" : "danger"} xs" data-act="ver-ban" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}" data-banned="${v.banned ? "0" : "1"}">${v.banned ? appH("m403") : appH("m404")}</button><button class="btn ghost xs" data-act="ver-del" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}" title="${appH("m1006")}" aria-label="${appH("m1006")}">${icon("trash", 14)}</button></td>` : ""}
    </tr>`).join("") + `</tbody></table></div>`;
  return h;
}

/* ---- local vendor package import ---- */
const IMP = { id: "", analysis: null, busy: false, seq: 0 };
function importArchOptions(selected) {
  const archs = ["", "amd64", "arm64", "armhf", "armv7hf", "all"];
  return archs.map(v => `<option value="${v}" ${v === selected ? "selected" : ""}>${v ? v : appH("m990")}</option>`).join("");
}
function importSignatureBadge(a) {
  if (a.signature_provided) return badge(appT("m980"), "info");
  if (a.signature_auto_sign) return badge(appT("m999"), "info");
  if (!a.signature_required) return badge(appT("m1000"), "info");
  return badge(appT("m981"), "warn");
}
function signatureDrawer(id, hint) {
  return `<details class="settings-advanced"><summary>${appH("m998")}</summary>` +
    `<div class="field mt8"><label>${appH("m414")}</label><input id="${id}" type="file" class="inp" accept=".asc,.sig,.gpg"><div class="f-hint">${hint}</div></div>` +
    `</details>`;
}
function importWarning(key) {
  let text;
  switch (key) {
    case "version_unrecognized": text = appT("m984"); break;
    case "arch_unrecognized": text = appT("m985"); break;
    case "archive_scan_truncated": text = appT("m986"); break;
    case "data_archive_missing": text = appT("m987"); break;
    default: text = appT("m993");
  }
  return `<div class="banner warn">${icon("alert", 15)}<span>${esc(text)}</span></div>`;
}
function importFoot(id) {
  const review = !!IMP.analysis;
  const label = IMP.busy ? appH(review ? "m991" : "m973") : appH(review ? "m975" : "m420");
  const disabled = IMP.busy ? "disabled" : "";
  return `<button class="btn ghost" data-act="app-open" data-id="${esc(id)}" ${disabled}>${icon("chevL", 14)} ${appH("m064")}</button>` +
    (review ? `<button class="btn ghost" data-act="app-import-local" data-id="${esc(id)}" ${disabled}>${appH("m976")}</button>` : "") +
    `<div class="spacer"></div><button class="btn primary" id="imp-btn" data-act="app-import-local-submit" data-id="${esc(id)}" ${disabled}>${icon(review ? "check" : "upload", 15)} ${label}</button>`;
}
function importPickerBody(error = "") {
  return `
    <div id="imp-err">${error ? `<div class="banner err">${icon("alert", 15)}<span>${esc(error)}</span></div>` : ""}</div>
    <div class="field"><label>${appH("m406")}</label><input id="imp-file" type="file" class="inp" accept=".deb,.tar.bz2,.tbz2"><div class="f-hint">${appH("m407")} ${appH("m408")}</div></div>
    ${signatureDrawer("imp-sig-file", appH("m415"))}
    <div class="banner info">${icon("shield", 15)}<span>${appH("m419")}</span></div>`;
}
function importReviewBody() {
  const a = IMP.analysis;
  const warnings = (Array.isArray(a.warnings) ? a.warnings : []).map(importWarning).join("");
  const units = Array.isArray(a.units) ? a.units.join(", ") : "";
  const deps = Array.isArray(a.deps_pkgs) ? a.deps_pkgs.join(", ") : "";
  const sigNote = a.signature_required && !a.signature_provided
    ? `<div class="banner ${a.signature_auto_sign ? "info" : "warn"} mb12">${icon(a.signature_auto_sign ? "shield" : "alert", 15)}<span>${appH(a.signature_auto_sign ? "m996" : "m982")}</span></div>`
    : "";
  return `
    <div id="imp-err"></div>
    <div class="banner info mb12">${icon("check", 15)}<span>${appH("m974")}</span></div>
    <div class="kv mb12">
      ${kvRow(appT("m977"), `<span class="mono">${esc(a.filename || "—")}</span>`)}
      ${kvRow(appT("m398"), `<span class="mono">${fmtBytes(a.size)}</span>`)}
      ${kvRow("SHA256", `<span class="mono sub">${esc(a.sha256 || "—")}</span>`)}
      ${kvRow(appT("m978"), esc(fmtTime(a.expires_at)))}
      ${kvRow(appT("m979"), importSignatureBadge(a))}
    </div>
    ${warnings}
    ${sigNote}
    <div class="divider"></div>
    <span class="lbl">${appH("m992")}</span>
    <div class="f-row mt8">
      <div class="field"><label>${appH("m409")}</label><input id="imp-ver" class="inp mono" value="${esc(a.version || "")}" placeholder="${appH("m410")}" maxlength="128"></div>
      <div class="field"><label>${appH("m411")}</label><select id="imp-arch" class="inp">${importArchOptions(a.arch)}</select></div>
    </div>
    <div class="field"><label>${appH("m412")}</label><select id="imp-fmt" class="inp" disabled><option value="tar.bz2" ${a.format === "tar.bz2" ? "selected" : ""}>tar.bz2</option><option value="deb" ${a.format === "deb" ? "selected" : ""}>${appH("m413")}</option></select></div>
    ${signatureDrawer("imp-sig-file", appH("m983"))}
    <div class="field"><label>systemd units</label><input id="imp-units" class="inp mono" value="${esc(units)}" placeholder="${appH("m416")}"></div>
    <div class="field"><label>${appH("m417")}</label><input id="imp-deps" class="inp mono" value="${esc(deps)}" placeholder="${appH("m418")}"></div>`;
}
function setImportBusy(busy) {
  IMP.busy = busy;
  setModalFoot(importFoot(IMP.id));
  const btn = $("#imp-btn");
  if (!btn) return;
  btn.disabled = busy;
  const review = !!IMP.analysis;
  btn.innerHTML = `${icon(review ? "check" : "upload", 15)} ${appH(busy ? (review ? "m991" : "m973") : (review ? "m975" : "m420"))}`;
}
function openImportLocal(id) {
  IMP.id = id; IMP.analysis = null; IMP.busy = false; IMP.seq++;
  openModal(`${icon("download", 18)} ${appH("m405", { id: shortId(id) })}`, importPickerBody(), importFoot(id), { narrow: true });
}
async function submitImportLocal(id) {
  if (IMP.busy || IMP.id !== id) return;
  const seq = IMP.seq, modal = modalSeq;
  const fail = m => { const err = $("#imp-err"); if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  if (!IMP.analysis) {
    const input = $("#imp-file"), file = input && input.files && input.files[0];
    if (!file) return fail(appT("m421"));
    if (file.size > 512 * 1024 * 1024) return fail(appT("m988"));
    const sigInput = $("#imp-sig-file"), sig = sigInput && sigInput.files && sigInput.files[0];
    if (sig && sig.size > 1024 * 1024) return fail(appT("m989"));
    const fd = new FormData();
    fd.append("artifact", file);
    if (sig) fd.append("signature", sig);
    setImportBusy(true);
    try {
      const analysis = await apiForm(`/apps/${enc(id)}/versions/import-upload`, fd, { timeout: 600000 });
      if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
      IMP.analysis = analysis;
      setModalBody(importReviewBody());
      setModalFoot(importFoot(id));
      setImportBusy(false);
    } catch (e) {
      if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
      setImportBusy(false);
      fail(e.message);
    }
    return;
  }

  const version = val("imp-ver").trim(), arch = val("imp-arch"), format = IMP.analysis.format;
  if (!version) return fail(appT("m422"));
  if (!arch) return fail(appT("m990"));
  const sigInput = $("#imp-sig-file"), sig = sigInput && sigInput.files && sigInput.files[0];
  if (sig && sig.size > 1024 * 1024) return fail(appT("m989"));
  const meta = {
    token: IMP.analysis.token, version, arch, format, lifecycle: "available", capabilities: [],
    units: splitList(val("imp-units")),
    deps_pkgs: val("imp-deps").split(/[,，]/).map(x => x.trim()).filter(Boolean),
    occupies_dac: false, airplay2_enabled: false
  };
  setImportBusy(true);
  try {
    let v;
    if (sig) {
      const fd = new FormData();
      fd.append("meta", JSON.stringify(meta));
      fd.append("signature", sig);
      v = await apiForm(`/apps/${enc(id)}/versions/import-upload/commit`, fd, { timeout: 120000 });
    } else {
      v = await api("POST", `/apps/${enc(id)}/versions/import-upload/commit`, meta, { timeout: 120000 });
    }
    if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
    toast(appT("m423", { version: v.version, value: v.arch }), "ok");
    IMP.analysis = null; IMP.busy = false;
    openAppModal(id);
  } catch (e) {
    if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
    setImportBusy(false);
    if (e.code === "import_upload_expired" || e.code === "import_upload_token_invalid") {
      IMP.analysis = null;
      setModalBody(importPickerBody(e.message));
      setModalFoot(importFoot(id));
      return;
    }
    fail(e.message);
  }
}

/* ---- app create / upload ---- */
function openCreateApp() {
  openModal(`${icon("plus", 18)} ${appH("m370")}`, `
    <div id="ap-err"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m424")}</label><input id="ap-id" class="inp mono" placeholder="${appH("m425")}" maxlength="64"><div class="f-hint">${appH("m426")}</div></div>
      <div class="field"><label>${appH("m427")}</label><input id="ap-name" class="inp" placeholder="${appH("m428")}" maxlength="80"></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m385")}</label><select id="ap-cat" class="inp"><option value="renderer">${appH("m041")}</option><option value="dependency">${appH("m042")}</option><option value="tool">${appH("m043")}</option></select></div>
      <div class="field"><label>${appH("m937")}</label><select id="ap-origin" class="inp"><option value="self">${appH("m936")}</option><option value="distro">${appH("m934")}</option><option value="vendor">${appH("m935")}</option></select></div>
      <div class="field"><label>${appH("m388")}</label><select id="ap-channel" class="inp"><option value="stable">stable</option><option value="beta">beta</option><option value="nightly">nightly</option></select></div>
    </div>
    <div class="field"><label>${appH("m429")}</label><input id="ap-up" class="inp mono" placeholder="https://…"></div>
    <div class="field"><label>${appH("m430")}</label><input id="ap-lic" class="inp" placeholder="${appH("m431")}"></div>
    <div class="field"><label>${appH("compRole")}</label><input id="ap-role" class="inp" maxlength="120" placeholder="${appH("compRole")}"></div>
    <div class="field"><label>${appH("compArchs")}</label><input id="ap-archs" class="inp mono" maxlength="120" placeholder="x86_64 / arm64 / armhf"></div>
    <div class="field"><label>${appH("compNotes")}</label><input id="ap-notes" class="inp" maxlength="200"></div>
    <div class="divider"></div>
    <div class="field"><label>${appH("m1009")}</label><input id="ap-pkg" class="inp mono" maxlength="80" placeholder="${appH("m1010")}"><div class="f-hint">${appH("m1011")}</div><div class="f-hint">${appH("m1012")}</div><div class="f-hint" id="ap-src-note">${aptDistroNote()}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="app-create-submit">${icon("check", 15)} ${appH("m432")}</button>`, { narrow: true });
  preloadAptSources();
}
// Installer sources keep their own modal, opened from the button next to 添加组件. The create form
// only borrows their codenames, so it reads the list once to make its hint true.
function aptSourceDistros() {
  const out = [];
  for (const s of S.aptSources || []) {
    for (const d of s.distros || []) {
      const v = String(d).toLowerCase();
      if (!out.includes(v)) out.push(v);
    }
  }
  return out;
}
function aptDistroNote() {
  const distros = aptSourceDistros();
  return distros.length ? appH("m1014", { list: distros.join(" · ") }) : appH("m1015");
}
async function preloadAptSources() {
  const note = () => { const el = $("#ap-src-note"); if (el) el.innerHTML = aptDistroNote(); };
  if (!tcManage()) return;
  if (Array.isArray(S.aptSources)) return note();
  try {
    const sources = await api("GET", "/apt-sources");
    if (!Array.isArray(sources)) throw new Error(appT("m534"));
    S.aptSources = sources;
  } catch (e) {
    return;
  }
  note();
}
async function submitCreateApp() {
  const err = $("#ap-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const id = val("ap-id").trim(), name = val("ap-name").trim(), pkg = val("ap-pkg").trim();
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)) return fail(appT("m433"));
  if (!name) return fail(appT("m434"));
  try {
    await api("POST", "/apps", { app_id: id, name, category: val("ap-cat"), origin: val("ap-origin"), upstream: val("ap-up").trim(), license: val("ap-lic").trim(), default_channel: val("ap-channel"), maintainer_state: "active", role: val("ap-role").trim(), archs: val("ap-archs").trim(), notes: val("ap-notes").trim() });
    toast(appT("m435", { id: id }), "ok");
    if (pkg) {
      const distros = aptSourceDistros();
      try {
        await api("POST", `/apps/${enc(id)}/versions`, {
          version: "apt", arch: "all", format: "apt", apt_package: pkg,
          distro_support: distros.length ? distros : ["bookworm", "trixie", "bullseye"], signed: true
        });
        toast(appT("m1013", { name: pkg }), "ok");
      } catch (e2) { toast(appT("m1016", { msg: e2.message }), "err"); }
    }
    await refreshCatalog(); openAppModal(id);
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
const UP = { id: "", busy: false };
function openUpload(id) {
  UP.id = id; UP.busy = false;
  openModal(`${icon("upload", 18)} ${appH("m436", { id: shortId(id) })}`, `
    <div id="up-err"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m437")}</label><input id="up-ver" class="inp mono" placeholder="${appH("m438")}" maxlength="40"></div>
      <div class="field"><label>${appH("m411")}</label><select id="up-arch" class="inp"><option>amd64</option><option>arm64</option><option>armhf</option><option>armv7hf</option></select></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m439")}</label><select id="up-format" class="inp"><option value="deb">deb</option><option value="rpm">rpm</option><option value="tar">${appH("m440")}</option><option value="binary">${appH("m441")}</option></select></div>
      <div class="field"><label>${appH("m397")}</label><select id="up-lc" class="inp"><option value="available">${appH("m049")}</option><option value="deprecated">${appH("m050")}</option></select></div>
    </div>
    <div class="field"><label>${appH("m442")}</label><input id="up-file" type="file" class="inp"></div>
    ${signatureDrawer("up-sig", appH("m1001"))}
    <div class="field"><label>${appH("m444")}</label><input id="up-caps" class="inp mono" placeholder="airplay, raop"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m445")}</label><input id="up-units" class="inp mono" placeholder="shairport-sync.service"></div>
      <div class="field"><label>${appH("m446")}</label><input id="up-deps" class="inp mono" placeholder="libasound2, avahi-daemon"></div>
    </div>
    <div class="f-row mb12">
      <label class="switch"><input type="checkbox" id="up-dac"><span class="track"></span><span class="sw-lbl">${appH("m447")}</span></label>
      <label class="switch"><input type="checkbox" id="up-ap2"><span class="track"></span><span class="sw-lbl">${appH("m448")}</span></label>
    </div>
    <div class="banner info">${icon("shield", 15)}<span>${appH("m449")}</span></div>`,
    `<button class="btn ghost" data-act="app-open" data-id="${esc(id)}">${icon("chevL", 14)} ${appH("m064")}</button><div class="spacer"></div><button class="btn primary" data-act="up-submit" id="up-btn">${icon("upload", 15)} ${appH("m450")}</button>`, { narrow: true });
}
async function submitVersion() {
  if (UP.busy) return;
  const err = $("#up-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const version = val("up-ver").trim(), arch = val("up-arch");
  const f = $("#up-file"), file = f && f.files && f.files[0];
  if (!version) return fail(appT("m451"));
  if (!file) return fail(appT("m452"));
  const meta = {
    version, arch, format: val("up-format"), lifecycle: val("up-lc") || "available",
    capabilities: splitList(val("up-caps")), units: splitList(val("up-units")), deps_pkgs: splitList(val("up-deps")),
    occupies_dac: checked("up-dac"), airplay2_enabled: checked("up-ap2")
  };
  const fd = new FormData();
  fd.append("meta", JSON.stringify(meta));
  fd.append("artifact", file, file.name);
  const sf = $("#up-sig"), sig = sf && sf.files && sf.files[0];
  if (sig) fd.append("signature", sig, sig.name);
  UP.busy = true;
  const btn = $("#up-btn"); if (btn) { btn.disabled = true; btn.innerHTML = `<span class="spin">${icon("refresh", 15)}</span> ${appH("m453")}`; }
  try {
    await apiForm(`/apps/${enc(UP.id)}/versions`, fd, { timeout: 120000 });
    toast(appT("m454", { version: version, value: arch }), "ok");
    const id = UP.id; UP.busy = false;
    await refreshCatalog(); openAppModal(id);
  } catch (e) {
    UP.busy = false; fail(e.message); toast(e.message, "err");
    if (btn) { btn.disabled = false; btn.innerHTML = `${icon("upload", 15)} ${appH("m450")}`; }
  }
}
async function verBan(ds) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch, banned = ds.banned === "1";
  if (banned) {
    const ok = await confirmDlg({ title: appT("m455"), message: appT("m456", { id: id, version: ver, value: arch }), okText: appT("m404") });
    if (!ok) return;
  }
  try {
    await api("POST", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}/ban`, { banned });
    const v = APPV.versions.find(x => x.version === ver && x.arch === arch); if (v) v.banned = banned;
    if ($(".modal") && APPV.id === id) setModalBody(appModalBody());
    toast(banned ? appT("m457") : appT("m458"), "ok");
  } catch (e) { toast(e.message, "err"); }
}
async function verDel(ds) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch;
  const ok = await confirmDlg({ title: appT("m1006", { version: ver, arch: arch }), message: appT("m1007"), okText: appT("m531") });
  if (!ok) return;
  try {
    await api("DELETE", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}`);
    APPV.versions = APPV.versions.filter(v => !(v.version === ver && v.arch === arch));
    if ($(".modal") && APPV.id === id) setModalBody(appModalBody());
    toast(appT("m1008", { version: ver, arch: arch }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}
async function verLifecycle(ds, lc) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch;
  try {
    await api("POST", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}/lifecycle`, { lifecycle: lc });
    const v = APPV.versions.find(x => x.version === ver && x.arch === arch); if (v) v.lifecycle = lc;
    toast(appT("m459", { value: ({ available: appT("m049"), deprecated: appT("m050"), revoked: appT("m051") })[lc] || lc }), "ok");
  } catch (e) { toast(e.message, "err"); if ($(".modal") && APPV.id === id) setModalBody(appModalBody()); }
}
async function setAppOrigin(id, origin) {
  if (!tcManage()) return;
  try {
    const app = await api("PATCH", `/apps/${enc(id)}`, { origin });
    if (APPV.app) APPV.app = app;
    toast(appT("m940"), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); if ($(".modal") && APPV.id === id) setModalBody(appModalBody()); }
}

/* ================= BOM ================= */
function paintBoms() {
  const el = $("#cat-boms"); if (!el) return;
  const list = S.boms.filter(b => hit(b.bom_id, b.role, b.status)).sort((a, b) => a.bom_id === b.bom_id ? b.version - a.version : String(a.bom_id).localeCompare(String(b.bom_id)));
  if (!list.length) {
    el.innerHTML = empty("layers", S.boms.length ? appT("m460") : appT("m461"),
      S.boms.length || !tcManage() ? "" : `<button class="btn primary" data-act="bom-new">${icon("plus", 15)} ${appH("m373")}</button>`);
    return;
  }
  const manage = tcManage();
  el.innerHTML = `<div class="tbl-wrap"><table class="tbl"><thead><tr><th>BOM</th><th>${appH("m462")}</th><th>${appH("m048")}</th><th>${appH("m463")}</th><th>${appH("m464")}</th>${manage ? `<th>${appH("m399")}</th>` : ""}</tr></thead><tbody>` +
    list.map(b => `<tr>
      <td class="cell-mono">${esc(b.bom_id)}<span class="txt-faint">@</span><span class="txt-info">${b.version}</span></td>
      <td>${esc(b.role || "—")}</td>
      <td class="cell-mono sub">${appH("m468", { count: appN((b.apps || []).length) })}</td>
      <td>${b.status === "published" ? badge(appT("m465"), "ok") : badge(appT("m466"), "warn")}</td>
      <td class="sub nowrap">${ago(b.updated_at || b.created_at)}</td>
      ${manage ? `<td class="acts">
        <button class="btn ghost xs" data-act="bom-edit" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${icon("edit", 12)} ${appH("m469")}</button>
        <button class="btn ghost xs" data-act="bom-validate" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m470")}</button>
        ${b.status !== "published" ? `<button class="btn primary xs" data-act="bom-publish" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m467")}</button>` : ""}
        <button class="btn ghost xs" data-act="bom-history" data-id="${esc(b.bom_id)}" title="${appH("m471")}">${icon("audit", 12)} ${appH("m472")}</button>
        <button class="btn ghost xs" data-act="bom-export" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m473")}">${icon("download", 12)}</button>
        <button class="btn ghost xs" data-act="bom-rollback" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m474")}">${icon("undo", 12)}</button>
        <button class="btn danger xs" data-act="bom-delete" data-id="${esc(b.bom_id)}" title="${appH("m1017")}" aria-label="${appH("m1017")}">${icon("trash", 12)}</button>
      </td>` : ""}</tr>`).join("") + `</tbody></table></div>`;
}
const BOMH = { id: "", versions: [] };
async function openBomHistory(id) {
  BOMH.id = id; BOMH.versions = [];
  openModal(`${icon("audit", 18)} ${appH("m475", { id: id })}`, empty("refresh", appT("m476"), "", true),
    `<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
  try {
    const vs = await api("GET", `/boms/${enc(id)}/versions`);
    BOMH.versions = Array.isArray(vs) ? vs : [];
  } catch (e) { closeModal(); toast(e.message, "err"); return; }
  if (!$(".modal") || BOMH.id !== id) return;
  setModalBody(bomHistoryHtml());
}
function bomHistoryHtml() {
  const vs = BOMH.versions;
  if (!vs.length) return empty("layers", appT("m477"));
  return `<div class="tbl-wrap"><table class="tbl"><thead><tr><th>${appH("m395")}</th><th>${appH("m463")}</th><th>${appH("m048")}</th><th>${appH("m464")}</th><th class="u-right">${appH("m399")}</th></tr></thead><tbody>` +
    vs.map(b => `<tr>
      <td class="cell-mono">v<span class="txt-info">${b.version}</span></td>
      <td>${b.status === "published" ? badge(appT("m465"), "ok") : badge(appT("m466"), "warn")}</td>
      <td class="cell-mono sub">${appH("m468", { count: appN((b.apps || []).length) })}</td>
      <td class="sub nowrap">${ago(b.updated_at || b.created_at)}</td>
      <td class="acts">
        <button class="btn ghost xs" data-act="bom-hist" data-do="edit" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${icon("edit", 12)} ${appH("m469")}</button>
        <button class="btn ghost xs" data-act="bom-hist" data-do="validate" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m470")}</button>
        ${b.status !== "published" ? `<button class="btn primary xs" data-act="bom-hist" data-do="publish" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m467")}</button>` : ""}
        <button class="btn ghost xs" data-act="bom-hist" data-do="export" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m473")}">${icon("download", 12)}</button>
        <button class="btn ghost xs" data-act="bom-hist" data-do="rollback" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m474")}">${icon("undo", 12)} ${appH("m478")}</button>
        <button class="btn danger xs" data-act="bom-ver-delete" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m1020", { version: b.version })}" aria-label="${appH("m1020", { version: b.version })}">${icon("trash", 12)}</button>
      </td></tr>`).join("") + `</tbody></table></div>`;
}
function bomHistAct(ds) {
  closeModal();
  const d = { id: ds.id, ver: ds.ver };
  if (ds.do === "edit") return openBomEditor(ds.id, ds.ver);
  if (ds.do === "validate") return bomValidate(d);
  if (ds.do === "publish") return bomPublish(d);
  if (ds.do === "export") return bomExport(d);
  if (ds.do === "rollback") return bomRollback(d);
}
function reportHtml(rep) {
  const errs = (rep && rep.errors) || [], warns = (rep && rep.warnings) || [];
  let h = `<div class="report">`;
  if (!errs.length && !warns.length) h += `<div class="line ok">${icon("check", 14)}<span>${appH("m479")}</span></div>`;
  errs.forEach(x => h += `<div class="line err">${icon("alert", 14)}<span>${esc(x)}</span></div>`);
  warns.forEach(x => h += `<div class="line warn">${icon("info", 14)}<span>${esc(x)}</span></div>`);
  return h + `</div>`;
}
function showBomReport(title, rep) {
  const el = $("#bom-report");
  if (el) el.innerHTML = `<section class="card mt16"><div class="sec-head"><div class="sec-title">${icon("shield", 16)} ${esc(title)}</div><div class="spacer"></div><button class="icon-btn" data-act="bom-report-close" aria-label="${appH("m040")}">${icon("x", 16)}</button></div>${reportHtml(rep)}</section>`;
  else openModal(`${icon("shield", 18)} ${esc(title)}`, reportHtml(rep), `<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`, { narrow: true });
}
async function bomValidate(ds) {
  try {
    const rep = await api("POST", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/validate?arch=amd64`);
    showBomReport(appT("m480", { id: ds.id, version: ds.ver }), rep);
    toast((rep && rep.errors && rep.errors.length) ? appT("m481") : appT("m482"), (rep && rep.errors && rep.errors.length) ? "warn" : "ok");
  } catch (e) { toast(e.message, "err"); }
}
async function bomPublish(ds) {
  const ok = await confirmDlg({ title: appT("m483"), message: appT("m484", { id: ds.id, version: ds.ver }), okText: appT("m467"), danger: false });
  if (!ok) return;
  try {
    const r = await api("POST", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/publish?arch=amd64`);
    toast(appT("m485", { id: ds.id, version: ds.ver }), "ok");
    showBomReport(appT("m486", { id: ds.id, version: ds.ver }), r && r.report);
    await refreshCatalog();
  } catch (e) {
    toast(e.message, "err");
    if (e.data && e.data.report) showBomReport(appT("m487", { id: ds.id, version: ds.ver }), e.data.report);
  }
}
function openBomImport() {
  openModal(`${icon("upload", 18)} ${appH("m488")}`, `
    <div id="bi-err"></div>
    <div class="field"><label>${appH("m489")}</label><input id="bi-file" type="file" class="inp" data-change="bi-file" accept=".json,application/json"></div>
    <div class="field"><label>BOM JSON *</label><textarea id="bi-json" class="inp" rows="12" placeholder='{"bom_id":"hifi-default","role":"renderer","apps":[{"app_id":"shairport-sync","version":"4.3.2"}]}'></textarea><div class="f-hint">${appH("m490")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="bom-import-submit">${icon("upload", 15)} ${appH("m372")}</button>`, { narrow: true });
}
async function submitBomImport() {
  const err = $("#bi-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  let obj;
  try { obj = JSON.parse(val("bi-json")); } catch (e) { return fail(appT("m491") + e.message); }
  const bom = obj && obj.bom && typeof obj.bom === "object" ? obj.bom : obj;
  if (!bom || !bom.bom_id) return fail(appT("m492"));
  try {
    const b = await api("POST", "/boms/import", { bom });
    toast(appT("m493", { id: b.bom_id, version: b.version }), "ok");
    closeModal(); await refreshCatalog();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
async function bomExport(ds) { await download(`/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/export`, `${ds.id}@${ds.ver}.json`); }
async function bomRollback(ds) {
  const ok = await confirmDlg({ title: appT("m495"), message: appT("m496", { id: ds.id, version: ds.ver }), okText: appT("m497"), danger: false });
  if (!ok) return;
  try {
    const b = await api("POST", `/boms/${enc(ds.id)}/rollback`, { version: Number(ds.ver) });
    toast(appT("m498", { id: ds.id, version: ds.ver, version2: b && b.version }), "ok");
    await refreshCatalog();
  } catch (e) { toast(e.message, "err"); }
}
// bomDelete removes a whole template. The server refuses while a terminal, an
// unfinished job or an open rollout still references it, and that refusal is what
// the toast reports, so nothing here tries to predict it.
async function bomDelete(ds) {
  if (!tcManage()) return;
  const ok = await confirmDlg({ title: appT("m1017"), message: appT("m1018", { id: ds.id }), okText: appT("m531"), danger: true });
  if (!ok) return;
  try {
    await api("DELETE", `/boms/${enc(ds.id)}`);
    if ($(".modal") && BOMH.id === ds.id) closeModal();
    toast(appT("m1019", { id: ds.id }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}
// bomDeleteVersion drops one entry from the history. The version the fleet is
// bound to is refused server-side, so the row simply stays when that happens.
async function bomDeleteVersion(ds) {
  if (!tcManage()) return;
  const ok = await confirmDlg({ title: appT("m1020", { version: ds.ver }), message: appT("m1021", { id: ds.id, version: ds.ver }), okText: appT("m531"), danger: true });
  if (!ok) return;
  try {
    await api("DELETE", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}`);
    if (BOMH.id === ds.id) {
      BOMH.versions = BOMH.versions.filter(v => String(v.version) !== String(ds.ver));
      if ($(".modal")) {
        if (BOMH.versions.length) setModalBody(bomHistoryHtml());
        else closeModal();
      }
    }
    toast(appT("m1022", { id: ds.id, version: ds.ver }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}

/* ---- BOM editor ---- */
const BOMD = { id: "", isNew: true, version: 0, busy: false };
async function openBomEditor(id, ver) {
  Object.assign(BOMD, { id: id || "", isNew: !id, version: 0, busy: false });
  let b = null;
  if (id) {
    openModal(`${icon("layers", 18)} ${appH("m499", { id: shortId(id) })}`, empty("refresh", appT("m500"), "", true), "");
    try { b = await api("GET", `/boms/${enc(id)}/versions/${enc(ver)}`); } catch (e) { closeModal(); toast(e.message, "err"); return; }
    if (!$(".modal")) return;
    BOMD.version = b.version;
  }
  const rows = b && (b.apps || []).length ? b.apps.map(a => ({ app_id: a.app_id || "", version: a.version || "", channel: a.channel || "" })) : [{ app_id: "", version: "", channel: "" }];
  const vars = b && b.variables ? JSON.stringify(b.variables, null, 2) : "{}";
  const units = b ? (b.units_enabled || []).join(", ") : "";
  const body = `
    <div id="bom-ed-err"></div>
    <div class="f-row">
      <div class="field"><label>BOM ID *</label><input id="b-id" class="inp mono" maxlength="64" placeholder="${appH("m503")}" value="${esc(b ? b.bom_id : "")}" ${b ? "disabled" : ""}></div>
      <div class="field"><label>${appH("m462")}</label><input id="b-role" class="inp" maxlength="40" placeholder="${appH("m504")}" value="${esc(b ? b.role || "" : "")}"></div>
    </div>
    <div class="banner violet">${icon("info", 15)}<span>${appH("m505")}${b ? appH("m501", { version: b.version, version2: b.version + 1 }) : appH("m502")}${appH("m506")}</span></div>
    <div class="m-sec"><span class="lbl">${appH("m507")}</span>
      <datalist id="app-ids">${S.apps.map(a => `<option value="${esc(a.app_id)}">${esc(a.name || "")}</option>`).join("")}</datalist>
      <div id="bom-rows">${bomRowsHtml(rows)}</div>
      <button class="btn ghost sm" data-act="bom-row-add">${icon("plus", 13)} ${appH("m508")}</button>
    </div>
    <div class="m-sec"><span class="lbl">${appH("m509")}</span>
      <div class="field"><textarea id="b-vars" class="inp" rows="5">${esc(vars)}</textarea><div class="f-hint">${appH("m510")}</div></div>
    </div>
    <div class="m-sec"><span class="lbl">${appH("m511")}</span>
      <div class="field"><input id="b-units" class="inp mono" placeholder="shairport-sync.service, upmpdcli.service" value="${esc(units)}"></div>
    </div>
    <div id="bom-ed-report"></div>`;
  const foot = `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div>` +
    `<button class="btn ghost" data-act="bom-validate-ed">${icon("shield", 14)} ${appH("m512")}</button>` +
    `<button class="btn ghost" data-act="bom-save-ed">${icon("check", 14)} ${appH("m513")}</button>` +
    `<button class="btn primary" data-act="bom-publish-ed">${icon("send", 14)} ${appH("m514")}</button>`;
  if (b) { setModalBody(body); setModalFoot(foot); }
  else openModal(`${icon("plus", 18)} ${appH("m373")}`, body, foot);
}
function bomRowsHtml(rows) {
  return rows.map((r, i) => `<div class="bom-row" data-i="${i}">
    <div class="bom-src-row">
      <input class="inp mono b-app bom-src-app" list="app-ids" placeholder="${appH("m383")}" value="${esc(r.app_id)}">
      <select class="inp b-ch bom-src-ch">
        ${["", "stable", "beta", "nightly"].map(c => `<option value="${c}" ${r.channel === c ? "selected" : ""}>${c || appH("m378")}</option>`).join("")}
      </select>
    </div>
    <input class="inp mono b-ver" placeholder="${appH("m515")}" value="${esc(r.version)}">
    <button class="row-del" data-act="bom-row-del" data-i="${i}" title="${appH("m516")}" aria-label="${appH("m516")}">${icon("x", 14)}</button>
  </div>`).join("");
}
function readBomRows() {
  return $$("#bom-rows .bom-row").map(row => ({
    app_id: ($(".b-app", row) || {}).value || "",
    version: ($(".b-ver", row) || {}).value || "",
    channel: ($(".b-ch", row) || {}).value || ""
  }));
}
function collectBomRows() {
  return readBomRows().filter(r => r.app_id.trim()).map(r => {
    const o = { app_id: r.app_id.trim() };
    if (r.version.trim()) o.version = r.version.trim();
    if (r.channel) o.channel = r.channel;
    return o;
  });
}
function bomRowAdd() { const rows = readBomRows(); rows.push({ app_id: "", version: "", channel: "" }); const el = $("#bom-rows"); if (el) el.innerHTML = bomRowsHtml(rows); }
function bomRowDel(i) { const rows = readBomRows(); rows.splice(i, 1); if (!rows.length) rows.push({ app_id: "", version: "", channel: "" }); const el = $("#bom-rows"); if (el) el.innerHTML = bomRowsHtml(rows); }
async function bomSave(silent) {
  const err = $("#bom-ed-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; throw new Error(m); };
  const id = BOMD.isNew ? val("b-id").trim() : BOMD.id;
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)) fail(appT("m517"));
  const apps = collectBomRows();
  if (!apps.length) fail(appT("m518"));
  let variables = {};
  const rawVars = val("b-vars").trim();
  if (rawVars) {
    let obj; try { obj = JSON.parse(rawVars); } catch (e) { fail(appT("m519") + e.message); }
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) fail(appT("m520"));
    for (const k of Object.keys(obj)) variables[k] = String(obj[k] ?? "");
  }
  const payload = { bom_id: id, role: val("b-role").trim(), apps, variables, units_enabled: splitList(val("b-units")) };
  const b = await api("POST", "/boms", payload);
  BOMD.id = b.bom_id; BOMD.version = b.version; BOMD.isNew = false;
  const idEl = $("#b-id"); if (idEl) { idEl.value = b.bom_id; idEl.disabled = true; }
  if (!silent) { toast(appT("m521", { id: b.bom_id, version: b.version }), "ok"); closeModal(); await refreshCatalog(); }
  return b;
}
async function bomValidateEd() {
  if (BOMD.busy) return; BOMD.busy = true;
  try {
    const b = await bomSave(true);
    const rep = await api("POST", `/boms/${enc(b.bom_id)}/versions/${b.version}/validate?arch=amd64`);
    const el = $("#bom-ed-report"); if (el) el.innerHTML = `<span class="lbl">${appH("m522", { version: b.version })}</span>` + reportHtml(rep);
    toast((rep && rep.errors && rep.errors.length) ? appT("m523", { version: b.version }) : appT("m524", { version: b.version }), (rep && rep.errors && rep.errors.length) ? "warn" : "ok");
    await refreshCatalog();
  } catch (e) { toast(e.message, "err"); }
  finally { BOMD.busy = false; }
}
async function bomPublishEd() {
  if (BOMD.busy) return; BOMD.busy = true;
  try {
    const b = await bomSave(true);
    try {
      const r = await api("POST", `/boms/${enc(b.bom_id)}/versions/${b.version}/publish?arch=amd64`);
      toast(appT("m525", { id: b.bom_id, version: b.version }), "ok");
      closeModal(); await refreshCatalog();
      showBomReport(appT("m486", { id: b.bom_id, version: b.version }), r && r.report);
    } catch (e) {
      toast(e.message, "err");
      const el = $("#bom-ed-report");
      if (el) el.innerHTML = `<span class="lbl">${appH("m526", { version: b.version })}</span>` + reportHtml(e.data && e.data.report);
      await refreshCatalog();
    }
  } catch (e) { toast(e.message, "err"); }
  finally { BOMD.busy = false; }
}

/* ================= APT SOURCE MANAGEMENT ================= */
// Sources are a sibling entry next to 添加组件, not a card of their own: they only matter when a
// component is added, so the page keeps one small button and the modal keeps the whole form.
function aptSourceRows() {
  const list = S.aptSources || [];
  if (!list.length) return empty("globe", appT("m527"), "", true);
  return list.map(s => `<div class="key-row">
    <div class="key-ic">${icon("globe", 16)}</div>
    <div class="key-info">
      <div class="key-name">${esc(s.name)} ${(s.distros || []).length ? s.distros.map(d => badge(d, "info")).join(" ") : badge(appT("m528"), "info")}</div>
      <div class="key-fp">${esc(s.url)} · ${esc(s.components || "main")}</div>
      <div class="key-meta">${s.key_url ? appH("m529") + esc(s.key_url) : appH("m530")}</div>
    </div>${tcManage() ? `<button class="row-del" data-act="apt-src-del" data-id="${esc(s.id)}" title="${appH("m531")}">${icon("trash", 15)}</button>` : ""}
  </div>`).join("");
}
async function openAptSources() {
  openModal(`${icon("globe", 18)} ${appH("m532")}`, empty("refresh", appT("m533"), "", true),
    `<button class="btn ghost" data-act="modal-close">${appH("m040")}</button>`,
    // The settings 组件与软件包 card lists the same registry inline; refresh it
    // once the editor closes so the two views never disagree.
    { onClose: () => { if (typeof settingsRefreshAptSources === "function" && typeof settingsHere === "function" && settingsHere()) void settingsRefreshAptSources(); } });
  const root = $("#modal-root .modal");
  try {
    const sources = await api("GET", "/apt-sources");
    if ($("#modal-root .modal") !== root) return;
    if (!Array.isArray(sources)) throw new Error(appT("m534"));
    S.aptSources = sources;
    const manage = tcManage();
    setModalBody(`
    <div id="apt-src-err"></div>
    <div id="apt-src-list">${aptSourceRows()}</div>
    ${manage ? `
    <div class="f-row mt12">
      <div class="field"><label>${appH("m427")}</label><input id="apt-src-name" class="inp" maxlength="80" placeholder="${appH("m535")}"></div>
      <div class="field"><label>${appH("m536")}</label><input id="apt-src-distros" class="inp mono" placeholder="${appH("m537")}"></div>
    </div>
    <div class="field"><label>${appH("m538")}</label><input id="apt-src-url" class="inp mono" placeholder="https://…/debian/"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m539")}</label><input id="apt-src-comp" class="inp mono" placeholder="${appH("m540")}"></div>
      <div class="field"><label>${appH("m541")}</label><input id="apt-src-key" class="inp mono" placeholder="${appH("m542")}"></div>
    </div>` : ""}
    <div class="banner info">${icon("info", 15)}<span>${appH("m543")}</span></div>`);
    setModalFoot(`<button class="btn ghost" data-act="modal-close">${appH("m040")}</button>${manage ? `<div class="spacer"></div><button class="btn primary" data-act="apt-src-add">${icon("plus", 15)} ${appH("m544")}</button>` : ""}`);
  } catch (e) {
    if ($("#modal-root .modal") !== root) return;
    setModalBody(empty("alert", appT("m545") + e.message, `<button class="btn" data-act="apt-sources">${appH("m546")}</button>`, true));
  }
}
async function reloadAptSources() {
  const list = $("#apt-src-list"); if (!list) return;
  const sources = await api("GET", "/apt-sources");
  if (!Array.isArray(sources)) throw new Error(appT("m534"));
  S.aptSources = sources;
  if ($("#apt-src-list") === list) list.innerHTML = aptSourceRows();
}
async function submitAptSource() {
  if (!tcManage()) return;
  const err = $("#apt-src-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const name = val("apt-src-name").trim(), url = val("apt-src-url").trim();
  if (!name) return fail(appT("m547"));
  if (!/^https?:\/\//.test(url)) return fail(appT("m548"));
  try {
    await api("POST", "/apt-sources", {
      name, url, components: val("apt-src-comp").trim(), key_url: val("apt-src-key").trim(),
      distros: splitList(val("apt-src-distros")).map(d => d.toLowerCase())
    });
    toast(appT("m549", { name: name }), "ok");
    for (const id of ["apt-src-name", "apt-src-url", "apt-src-comp", "apt-src-key", "apt-src-distros"]) {
      const el = $("#" + id); if (el) el.value = "";
    }
    await reloadAptSources();
  } catch (e) { fail(e.message); }
}
async function aptSrcDel(id) {
  if (!tcManage()) return;
  const root = $("#modal-root .modal"), list = $("#apt-src-list");
  const s = (S.aptSources || []).find(x => x.id === id);
  const ok = await confirmDlg({ title: appT("m550"), message: appT("m551", { name: s ? s.name : id }), okText: appT("m531") });
  if (!ok) return;
  try {
    await api("DELETE", `/apt-sources/${enc(id)}`);
    toast(appT("m552"), "ok");
    if ($("#modal-root .modal") !== root || $("#apt-src-list") !== list) return;
    await reloadAptSources();
  } catch (e) { toast(e.message, "err"); }
}
const jobNodes = j => (Array.isArray(j.node_ids) && j.node_ids.length) ? j.node_ids : (j.node_id ? [j.node_id] : []);
function currentPhase(j) {
  const ph = j.phases || [];
  return ph.find(p => p.state === "running") || ph.slice().reverse().find(p => p.state !== "pending") || ph[0] || { name: jobState(j), state: "" };
}
async function openJobDrawer(id) {
  openDrawer(appH("m553", { id: shortId(id) }), esc(id), empty("refresh", appT("m554"), "", true), "", {
    ctx: { kind: "job", id, loading: false }, onClose: () => stopPoll("job:poll")
  });
  poll("job:poll", () => repaintJob(id), 2000);
  await repaintJob(id);
}
async function repaintJob(id) {
  const root = $("#drawer-root .drawer"), ctx = drawerCtx;
  if (!root || !ctx || ctx.kind !== "job" || ctx.id !== id || ctx.loading) return;
  const current = () => $("#drawer-root .drawer") === root && drawerCtx === ctx;
  ctx.loading = true;
  try {
    const j = await api("GET", `/jobs/${enc(id)}`);
    if (!current()) return;
    if (!j || j.id !== id) throw new Error(appT("m555"));
    setDrawerTitle(appH("m553", { id: shortId(id) }), esc(j.bom_id || id));
    setDrawerBody(jobDrawerBody(j)); setDrawerFoot(jobDrawerFoot(j));
  } catch (e) {
    if (!current()) return;
    setDrawerBody(empty("alert", appT("m556") + e.message, "", true));
    setDrawerFoot(`<button class="btn ghost" data-act="drawer-close">${appH("m040")}</button>`);
  } finally { ctx.loading = false; }
}
function jobDrawerBody(j) {
  const st = jobState(j);
  let h = "";
  if (j.reason) h += `<div class="banner ${st.startsWith("failed") ? "err" : "warn"}">${icon("info", 15)}<span>${esc(I18n.detail(j.reason, "app.operationDetails"))}</span></div>`;
  if (st === "waiting_idle") h += `<div class="banner info">${icon("clock", 15)}<span>${appH("m557")}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m558"), `<span class="mono">${esc(j.id)}</span>`) +
    kvRow(appT("m559"), jobNodes(j).map(id => { const n = S.nodes.find(x => x.node_id === id); return `<button class="btn ghost xs" data-act="node-open" data-id="${esc(id)}">${esc(n ? (n.alias || shortId(id)) : shortId(id))}</button>`; }).join(" ") || "—") +
    kvRow(appT("m560"), `<span class="mono">${esc(j.bom_id || "—")}${j.bom_version ? "@" + j.bom_version : ""}</span>`) +
    kvRow(appT("m561"), badge(JOB_ZH[j.kind] || j.kind || appT("m028"), "violet")) +
    kvRow(appT("m463"), jobBadge(j)) +
    kvRow(appT("m562"), fmtTime(j.created_at)) +
    (j.started_at ? kvRow(appT("m563"), fmtTime(j.started_at)) : "") +
    (j.finished_at ? kvRow(appT("m564"), fmtTime(j.finished_at)) : "") +
    `</div>`;
  h += `<div class="d-sec"><span class="lbl">${appH("m565")}</span>`;
  const ph = j.phases || [];
  if (!ph.length) h += empty("clock", appT("m566"), "", true);
  else {
    h += `<div class="tl">` + ph.map(p => `<div class="tl-item">
      <span class="p-dot ${p.state === "ok" ? "ok" : p.state === "running" ? "running" : p.state === "failed" ? "failed" : p.state === "skipped" ? "skipped" : ""}"></span>
      <div class="p-body"><div class="p-name">${esc(JOB_ZH[p.name] || p.name)} ${phaseBadge(p.state)}</div>
      ${p.detail ? `<div class="p-detail">${esc(I18n.detail(p.detail, "app.operationDetails"))}</div>` : ""}
      <div class="p-time">${p.started_at ? fmtTime(p.started_at) : ""}${p.finished_at ? " → " + fmtTime(p.finished_at) : ""}</div></div>
    </div>`).join("") + `</div>`;
  }
  h += `</div>`;
  return h;
}
function jobDrawerFoot(j) {
  const st = jobState(j);
  let h = "";
  if (st === "rollback" || st === "rollback_verify") h += `<button class="btn ghost" data-act="job-rb-complete" data-id="${esc(j.id)}">${icon("undo", 15)} ${appH("m567")}</button>`;
  h += `<div class="spacer"></div>`;
  if (jobActive(j)) h += `<button class="btn primary" data-act="job-advance" data-id="${esc(j.id)}">${icon("chevR", 15)} ${st === "waiting_idle" ? appH("m568") : appH("m569")}</button>`;
  else h += `<button class="btn primary" data-act="drawer-close">${appH("m040")}</button>`;
  return h;
}
async function jobAdvance(id) {
  try {
    const j = await api("POST", `/jobs/${enc(id)}/advance`);
    const st = jobState(j);
    toast(st === "waiting_idle" ? appT("m570") : appT("m571", { value: JOB_ZH[st] || st }), st === "waiting_idle" ? "info" : "ok");
    await repaintJob(id); refreshTerminalCenter();
  } catch (e) { toast(e.message, "err"); }
}
async function jobRbComplete(id) {
  const ok = await confirmDlg({ title: appT("m567"), message: appT("m572"), okText: appT("m573"), danger: false });
  if (!ok) return;
  try {
    await api("POST", `/jobs/${enc(id)}/rollback-complete`, { recovered: true });
    toast(appT("m574"), "ok");
    await repaintJob(id); refreshTerminalCenter();
  } catch (e) { toast(e.message, "err"); }
}

/* ================= AUTO UPDATE ================= */
const updateReads = new WeakMap();
const UPD_STATE_ZH = {
  get idle() { return [appT("m610"), "muted"]; }, get checking() { return [appT("m611"), "info"]; }, get staged() { return [appT("m612"), "info"]; },
  get applying() { return [appT("m613"), "info"]; }, get restarting() { return [appT("m614"), "warn"]; }, get failed() { return [appT("m034"), "err"]; }, get offline() { return [appT("m615"), "warn"]; }
};
const FLEET_STATE_ZH = {
  get converged() { return [appT("m616"), "ok"]; }, get pending() { return [appT("m617"), "info"]; }, get upgrading() { return [appT("m613"), "info"]; },
  get waiting_idle() { return [appT("m014"), "warn"]; }, get suspended() { return [appT("m026"), "err"]; }, get unsupported() { return [appT("m618"), "muted"]; }, get offline() { return [appT("m004"), "muted"]; },
  // Android terminals are never pushed: the operator publishes an APK and the user
  // confirms it in-app, so convergence reports an await rather than an upgrade step.
  get await_confirm() { return [appT("m1027"), "gold"]; }
};
// The five agent-upgrade steps carried on NodeUpdateState.stage. Only shown while a
// command is in flight, so a converged row stays a single badge.
const FLEET_STAGE_ZH = {
  get download() { return [appT("m1023"), "info"]; }, get verify() { return [appT("m1024"), "info"]; },
  get dpkg() { return [appT("m1025"), "info"]; }, get install() { return [appT("m1025"), "info"]; },
  get restart() { return [appT("m1026"), "warn"]; }
};
function updStateBadge(st) {
  const s = st && st.state;
  if (s === "idle" && st.available) return badge(appT("m619"), "gold");
  const x = UPD_STATE_ZH[s] || [s || appT("m610"), "muted"];
  return badge(x[0], x[1]);
}
function fleetStateBadge(s) { const x = FLEET_STATE_ZH[s] || [s || appT("m617"), "muted"]; return badge(x[0], x[1]); }
function fleetStageBadge(s) { const x = FLEET_STAGE_ZH[s]; return x ? badge(x[0], x[1]) : ""; }
// The Android row has no push to show progress on, so it names the published package the
// user still has to confirm on the device instead of the server-side detail string.
function fleetAwaitLine(r) {
  return r.state === "await_confirm" && r.available_version
    ? `<div class="sub">${esc(appT("m1028", { version: r.available_version }))}</div>` : "";
}
async function refreshUpdate() {
  const root = $("#upd-body"), scope = root && root.dataset.updateScope;
  if (!root || !["server", "fleet"].includes(scope) || S.upd.busy) return;
  if (updateReads.has(root)) return updateReads.get(root);
  const current = () => $("#upd-body") === root && root.dataset.updateScope === scope;
  const read = (async () => {
    try {
      // Wait for every request, even on failure, before allowing another live tick.
      const requests = [api("GET", "/update/status")];
      if (scope === "fleet") requests.push(api("GET", "/update/fleet"));
      const results = await Promise.allSettled(requests);
      if (!current()) return;
      const failed = results.find(r => r.status === "rejected");
      if (failed) throw failed.reason;
      const status = results[0].value, fleet = scope === "fleet" ? results[1].value : null;
      if (!status || !status.server || (scope === "fleet" && (!status.policy || !fleet || !Array.isArray(fleet.nodes)))) {
        throw new Error(appT("m620"));
      }
      S.upd.disabled = false;
      S.upd.server = status.server;
      S.upd.manifest = status.manifest || null;
      if (scope === "server") root.style.display = "";
      if (scope === "server") {
        if (!$("#upd-server", root) || $("#upd-policy, #upd-fleet", root)) root.innerHTML = `<div id="upd-server"></div>`;
        paintUpdateServer();
        settingsApplyAccess();
      } else {
        S.upd.policy = status.policy; S.upd.fleet = fleet;
        if (!$("#upd-policy", root) || !$("#upd-fleet", root) || $("#upd-server", root)) {
          root.innerHTML = `<div class="upd-pane" id="upd-policy"></div><div id="upd-fleet" class="mt16"></div>`;
        }
        paintUpdatePolicy(); paintUpdateFleet();
      }
    } catch (e) {
      if (!current()) return;
      S.upd.disabled = e.status === 503;
      // Self-update is optional; hide only its region so product details remain available.
      if (scope === "server") root.style.display = S.upd.disabled ? "none" : "";
      root.innerHTML = `<div class="banner warn">${icon("info", 15)}<span>${esc(S.upd.disabled ? appT("m621") : appT("m622") + e.message)}</span></div>`;
    }
  })();
  updateReads.set(root, read);
  try { await read; } finally { updateReads.delete(root); }
}
function refreshUpdateLive() { return refreshUpdate(); }
function paintUpdateServer() {
  const el = $("#upd-server"); if (!el) return;
  const st = S.upd.server;
  if (!st) { el.innerHTML = `<div class="upd-pane-t">${icon("server", 15)} ${appH("m623")}</div>` + empty("refresh", appT("m269"), "", true); return; }
  const busy = st.state === "checking" || st.state === "applying" || st.state === "restarting";
  const canApply = st.available && !busy && !st.manual_from;
  let h = `<div class="upd-pane-t">${icon("server", 15)} ${appH("m623")} ${updStateBadge(st)}</div>`;
  h += `<div class="ver-flow">
    <div class="vf-box"><div class="vf-lbl">${appH("m624")}</div><div class="vf-ver">v${esc(st.current || "—")}</div></div>
    <div class="vf-arrow ${st.available ? "hot" : ""}">${icon("chevR", 20)}</div>
    <div class="vf-box ${st.available ? "new" : ""}"><div class="vf-lbl">${appH("m625")}</div><div class="vf-ver">${st.latest ? "v" + esc(st.latest) : "—"}</div></div>
  </div>`;
  if (st.state === "restarting") h += `<div class="banner info"><span class="spin"></span><span>${appH("m626")}</span></div>`;
  else if (st.state === "applying") h += `<div class="banner info"><span class="spin"></span><span>${esc(I18n.detail(st.detail, "app.m627"))}</span></div>`;
  else if (st.state === "failed") h += `<div class="banner err">${icon("alert", 15)}<span>${esc(I18n.detail(st.last_error || st.detail, "app.m628"))}</span></div>`;
  else if (st.state === "offline") h += `<div class="banner warn">${icon("wifi", 15)}<span>${esc(I18n.detail(st.detail, "app.m629"))}</span></div>`;
  else if (st.available) h += `<div class="banner ok">${icon("arrowUp", 15)}<span>${appH("m632", { version: st.latest })}${st.auto_apply ? appH("m630") : appH("m631")}</span></div>`;
  else if (st.detail) h += `<div class="hint mb12">${esc(st.detail)}</div>`;
  const mf = S.upd.manifest;
  // A rejected manifest is the one state an operator must notice: the instance keeps
  // running its current version on purpose, and only a person can fix the source.
  if (mf && mf.trust === "invalid" && mf.error) h += `<div class="banner err">${icon("shield", 15)}<span>${appH("m1042")} ${esc(mf.error)}</span></div>`;
  else if (mf && mf.trust === "fallback" && mf.error) h += `<div class="banner warn">${icon("wifi", 15)}<span>${appH("m1041")} ${esc(mf.error)}</span></div>`;
  if (st.manual_from) h += `<div class="banner warn">${icon("alert", 15)}<span>${appH("m1043", { version: st.manual_from })}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m633"), `<span class="mono upd-feed" title="${esc((mf && mf.url) || st.feed_url || "")}">${esc((mf && mf.url) || st.feed_url || appT("m634"))}</span>`) +
    kvRow(appT("m1031"), `<span class="mono">${esc((mf && mf.channel) || st.channel || "stable")}</span>`) +
    kvRow(appT("m1032"), updTrustBadge(mf)) +
    (mf && mf.sequence ? kvRow(appT("m1038"), `<span class="mono">${esc(appN(mf.sequence))}</span>`) : "") +
    (mf && mf.verified_at ? kvRow(appT("m1044"), fmtTime(mf.verified_at) + ` <span class="txt-faint">${ago(mf.verified_at)}</span>`) : "") +
    (mf && mf.expires_at ? kvRow(appT("m1039"), fmtTime(mf.expires_at)) : "") +
    (mf && Array.isArray(mf.key_ids) && mf.key_ids.length ? kvRow(appT("m1040"), `<span class="mono txt-faint">${esc(mf.key_ids.join("、"))}</span>`) : "") +
    kvRow(appT("m635"), st.checked_at ? ago(st.checked_at) : appH("m272")) +
    (st.staged_at ? kvRow(appT("m636"), fmtTime(st.staged_at)) : "") +
    `</div>`;
  h += `<label class="switch mb12"><input type="checkbox" id="upd-auto" data-change="upd-auto" ${st.auto_apply ? "checked" : ""} ${busy ? "disabled" : ""}><span class="track"></span><span class="sw-lbl">${appH("m637")}</span></label>`;
  h += `<div class="btn-row">
    <button class="btn cyan sm" data-act="upd-check" ${busy ? "disabled" : ""}>${icon("refresh", 14)} ${appH("m640")}</button>
    <button class="btn primary sm" data-act="upd-apply" ${canApply ? "" : "disabled"}>${icon("arrowUp", 14)} ${st.available && !st.manual_from ? appH("m638") + esc(st.latest) : appH("m1045")}</button>
  </div>`;
  el.innerHTML = h;
}
// updTrustBadge names the chain an answer came from, because "an update is
// available" means something different when a signature, a cached document or the
// legacy unsigned feed produced it.
function updTrustBadge(mf) {
  const t = (mf && mf.trust) || "none";
  if (t === "verified") return badge(appT("m1033"), "ok");
  if (t === "cached") return badge(appT("m1034"), "ok");
  if (t === "fallback") return badge(appT("m1035"), "warn");
  if (t === "invalid") return badge(appT("m1036"), "err");
  return badge(appT("m1037"), "muted");
}
function paintUpdatePolicy(force = false) {
  const el = $("#upd-policy"); if (!el) return;
  const p = S.upd.policy;
  if (!p) { el.innerHTML = `<div class="upd-pane-t">${icon("sliders", 15)} ${appH("m641")}</div>` + empty("sliders", appT("m642"), "", true); return; }
  // Skip rebuilding while the operator is interacting with a control, so a live
  // refresh never yanks an open select or steals focus mid-change.
  if (!force && TC.admin && el.contains(document.activeElement) && el.dataset.built) { syncUpdatePolicy(); return; }
  const disabled = TC.admin ? "" : "disabled";
  const opt = (v, cur, lbl) => `<option value="${v}" ${Number(cur) === v ? "selected" : ""}>${esc(lbl || appN(v))}</option>`;
  el.innerHTML = `<div class="upd-pane-t">${icon("sliders", 15)} ${appH("m641")} <span class="hint">${TC.admin ? appH("m643") : appH("m644")}</span></div>
    <label class="switch mb12"><input type="checkbox" id="upd-en" data-change="upd-policy" ${disabled} ${p.enabled ? "checked" : ""}><span class="track"></span><span class="sw-lbl">${appH("m647")}</span></label>
    <div class="f-row">
      <div class="field"><label>${appH("m648")}</label><select id="upd-mp" class="inp" data-change="upd-policy" ${disabled}>${[1, 2, 3, 4, 6, 8, 12, 16].map(v => opt(v, p.max_parallel, appT("m691", { count: v }))).join("")}</select><div class="f-hint">${appH("m649")}</div></div>
      <div class="field"><label>${appH("m650")}</label><select id="upd-ma" class="inp" data-change="upd-policy" ${disabled}>${[1, 2, 3, 4, 5, 6, 8, 10].map(v => opt(v, p.max_attempts, appT("attemptCount", { count: v }))).join("")}</select><div class="f-hint">${appH("m651")}</div></div>
    </div>
    <div class="field"><label>${appH("m652")}</label><select id="upd-rp" class="inp" data-change="upd-policy" ${disabled}>${[5, 10, 20, 25, 50, 100].map(v => opt(v, p.ring_percent, appN(v / 100, { style: "percent" }))).join("")}</select><div class="f-hint">${appH("m653")}</div></div>
    <div class="banner info">${icon("shield", 15)}<span>${appH("m654")}</span></div>
    <div class="btn-row"><button class="btn cyan sm" data-act="upd-converge">${icon("send", 14)} ${appH("m655")}</button><div class="spacer"></div><span class="hint">${appH("m656", { version: (S.upd.fleet && S.upd.fleet.target) || (S.upd.server && S.upd.server.current) || "—" })}</span></div>`;
  el.dataset.built = "1";
}
function syncUpdatePolicy() {
  const p = S.upd.policy; if (!p) return;
  const en = $("#upd-en"), mp = $("#upd-mp"), ma = $("#upd-ma"), rp = $("#upd-rp");
  if (en && document.activeElement !== en) en.checked = !!p.enabled;
  if (mp && document.activeElement !== mp) mp.value = String(p.max_parallel);
  if (ma && document.activeElement !== ma) ma.value = String(p.max_attempts);
  if (rp && document.activeElement !== rp) rp.value = String(p.ring_percent);
}
function paintUpdateFleet() {
  const el = $("#upd-fleet"); if (!el) return;
  const rep = S.upd.fleet;
  if (!rep || !Array.isArray(rep.nodes)) { el.innerHTML = ""; return; }
  const nodes = rep.nodes;
  if (!nodes.length) { el.innerHTML = empty("server", appT("m657"), `<button class="btn primary sm" data-act="goto-add-node">${icon("plus", 13)} ${appH("m214")}</button>`, true); return; }
  const c = rep.counts || {};
  const parts = nodes.filter(r => r.state !== "offline" && r.state !== "unsupported");
  const conv = parts.filter(r => r.state === "converged").length;
  const pct = parts.length ? Math.round(conv / parts.length * 100) : 100;
  const stat = (k, lbl, color) => c[k] ? `<span class="ust" style="--uc:var(--${color})"><i></i>${esc(lbl)} <b>${esc(appN(c[k]))}</b></span>` : "";
  let h = `<div class="upd-stats">
    ${stat("converged", appT("m616"), "green")}${stat("upgrading", appT("m613"), "cyan")}${stat("pending", appT("m617"), "blue")}
    ${stat("waiting_idle", appT("m014"), "amber")}${stat("suspended", appT("m026"), "red")}${stat("unsupported", appT("m618"), "faint")}${stat("offline", appT("m004"), "faint")}
    <span class="spacer"></span><span class="tag-mono">${appH("m658", { value: rep.target || "—" })}</span>${rep.target_source === "manifest" ? `<span class="tag-mono">${appH("m1046")}</span>` : ""}${rep.android_channel ? `<span class="tag-mono">${appH("m1047", { version: rep.android_channel })}</span>` : ""}
  </div>`;
  h += meter(appT("m659", { value: (rep.ring || 0) + 1, count: rep.ring_size || 1 }), pct, appT("m660", { value: conv, count: appN(parts.length) }), pct === 100 ? "green" : "cyan");
  const list = nodes.filter(r => { const n = S.nodes.find(x => x.node_id === r.node_id); return hit(n && n.alias, r.node_id, r.current, r.target, r.state, r.detail); });
  if (!list.length) { el.innerHTML = h + empty("search", appT("m661"), "", true); return; }
  h += `<div class="tbl-wrap mt12"><table class="tbl"><thead><tr><th>${appH("m559")}</th><th>${appH("m395")}</th><th>${appH("m463")}</th><th>${appH("m662")}</th><th>${appH("m663")}</th><th>${appH("m664")}</th><th class="u-right">${appH("m399")}</th></tr></thead><tbody>` +
    list.map(r => {
      const n = S.nodes.find(x => x.node_id === r.node_id);
      const alias = n ? (n.alias || shortId(r.node_id)) : shortId(r.node_id);
      const same = r.current && r.current === r.target;
      return `<tr>
        <td><button class="btn ghost xs" data-act="node-open" data-id="${esc(r.node_id)}">${esc(alias)}</button><div class="sub mono">${esc(shortId(r.node_id))}${n && n.arch ? " · " + esc(n.arch) : ""}</div></td>
        <td class="mono nowrap">${same ? `<span class="txt-ok">${esc(r.current)}</span>` : `${esc(r.current || "—")} <span class="vf-mini">→</span> <span class="txt-gold">${esc(r.target || "—")}</span>`}</td>
        <td>${fleetStateBadge(r.state)}${fleetStageBadge(r.stage)}${fleetAwaitLine(r)}</td>
        <td class="mono">${esc(typeof (r.attempts || 0) === "number" ? appN(r.attempts || 0) : (r.attempts || 0))}${r.state === "suspended" ? " / " + ((rep.policy && rep.policy.max_attempts) || 3) : ""}</td>
        <td class="sub nowrap">${r.last_attempt ? ago(r.last_attempt) : "—"}</td>
        <td class="sub upd-detail" title="${esc(r.detail || "")}">${esc(r.detail || "—")}</td>
        <td class="acts">${r.state === "suspended" ? `<button class="btn cyan xs" data-act="upd-retry" data-id="${esc(r.node_id)}">${icon("undo", 12)} ${appH("m072")}</button>` : ""}</td>
      </tr>`;
    }).join("") + `</tbody></table></div>`;
  el.innerHTML = h;
}
async function updCheck() {
  const btn = $('[data-act="upd-check"]');
  if (btn) { btn.disabled = true; btn.innerHTML = `<span class="spin">${icon("refresh", 14)}</span> ${appH("m665")}`; }
  try {
    const st = await api("POST", "/update/check");
    S.upd.server = st;
    // A check is exactly the moment the answer source can change, so read the
    // manifest status back instead of leaving the badge from an earlier poll.
    try {
      const full = await api("GET", "/update/status");
      S.upd.manifest = (full && full.manifest) || S.upd.manifest;
    } catch (_) { /* the next poll restores it */ }
    if (st.state === "offline") toast(appT("m666") + (st.detail || appT("m667")), "warn");
    else if (st.available) toast(appT("m668", { version: st.latest }), "ok");
    else toast(appT("m669", { version: st.current }), "info");
    paintUpdateServer();
  } catch (e) { toast(e.message, "err"); }
  finally { paintUpdateServer(); }
}
async function updApply() {
  const st = S.upd.server; if (!st || !st.available) return;
  const ok = await confirmDlg({
    title: appT("m670"), danger: false, okText: appT("m671"),
    message: appT("m672", { version: st.latest })
  });
  if (!ok) return;
  S.upd.busy = true;
  try {
    // The server answers 202 as soon as the gates pass and runs the upgrade
    // detached; the 4 s status poll tracks applying → restarting → new version.
    const r = await api("POST", "/update/apply", {});
    S.upd.server = r;
    toast(r && r.state === "restarting" ? appT("m673") : appT("m674"), "ok");
    paintUpdateServer();
  } catch (e) {
    if (e.status === 409) toast(appT(e.code === "update_apply_in_flight" ? "m1048" : "m675"), "warn");
    else toast(e.message, "err");
  } finally { S.upd.busy = false; }
}
async function updAuto(el) {
  const want = el.checked;
  try {
    const st = await api("POST", "/update/auto", { auto_apply: want });
    S.upd.server = st;
    toast(want ? appT("m676") : appT("m677"), "ok");
  } catch (e) { toast(e.message, "err"); }
  paintUpdateServer();
}
async function updPolicySave() {
  const body = {
    enabled: checked("upd-en"),
    max_parallel: Number(val("upd-mp")) || 2,
    max_attempts: Number(val("upd-ma")) || 3,
    ring_percent: Number(val("upd-rp")) || 20
  };
  try {
    const p = await api("POST", "/update/fleet/policy", body);
    S.upd.policy = p;
    if (S.upd.fleet) S.upd.fleet.policy = p;
    toast(appT("m678"), "ok");
    paintUpdateFleet();
  } catch (e) { toast(e.message, "err"); syncUpdatePolicy(); }
}
async function updConverge() {
  const btn = $('[data-act="upd-converge"]');
  if (btn) { btn.disabled = true; btn.innerHTML = `<span class="spin">${icon("send", 14)}</span> ${appH("m679")}`; }
  try {
    const rep = await api("POST", "/update/fleet/converge");
    S.upd.fleet = rep;
    const c = rep.counts || {};
    toast(appT("m680", { count: c.converged || 0, upgrading: c.upgrading || 0 }), "ok");
    paintUpdateFleet(); paintUpdatePolicy();
  } catch (e) { toast(e.message, "err"); }
  finally { paintUpdatePolicy(); }
}
async function updRetry(id) {
  try {
    await api("POST", `/update/fleet/${enc(id)}/retry`);
    toast(appT("m681"), "ok");
    await refreshUpdateLive();
  } catch (e) { toast(e.message, "err"); }
}

/* ================= KEYS & LICENSE ================= */
function shellKeys() {
  return `<div class="grid cols-2">
      <section class="card stagger" style="--i:0" id="lic-card"></section>
      <section class="card stagger" style="--i:1" id="gpg-card"></section>
    </div>
    <div class="banner info mt16">${icon("server", 16)}<span>${appH("m682")}</span><button class="btn ghost sm" data-act="tc-goto">${appH("m683")}</button></div>`;
}
async function refreshKeys() {
  // The seat summary rides the console-wide single-flight /nodes reader so a repaint and the
  // loader cannot send the same request twice.
  const [lic, keys, nodes] = await Promise.all([
    readLicense().catch(() => null),
    api("GET", "/keys").catch(() => []),
    readNodes().catch(() => [])
  ]);
  S.license = lic; S.keys = Array.isArray(keys) ? keys : []; S.nodes = Array.isArray(nodes) ? nodes : [];
  paintLicense(); paintKeys();
}
function seatsHtml(used, seats) {
  const pct = seats > 0 ? clamp(used / seats * 100, 0, 100) : 0;
  return `<div class="seats"><div class="s-top"><span>${appH("m358")}</span><span class="mono">${esc(typeof (used) === "number" ? appN(used) : (used))} / ${esc(typeof (seats || "∞") === "number" ? appN(seats || "∞") : (seats || "∞"))}</span></div><div class="seat-bar"><div class="seat-fill ${seats && used > seats ? "over" : ""}" style="width:${pct}%"></div></div></div>`;
}
function paintLicense() {
  const el = $("#lic-card"); if (!el) return;
  const lic = S.license;
  const used = S.nodes.filter(n => n.authorized && !n.local).length;
  const builtin = Number(lic && lic.builtin_seats) || 3;
  const activated = !!(lic && lic.status === "activated");
  const expired = !!(lic && lic.status === "expired");
  const seats = activated ? (Number(lic.effective_seats) || builtin) : builtin;
  let h = secHead(`${icon("shield", 17)} ${appH("m430")}`);
  h += `<div class="mb12">${activated ? badge(appT("m694"), "ok") : expired ? badge(appT("m695"), "err") : badge(appT("m687"), "ok")}</div>`;
  h += seatsHtml(used, seats);
  if (expired) h += `<div class="banner warn mt16">${icon("alert", 15)}<span>${appH("m702", { count: builtin })}</span></div>`;
  else if (activated) h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m957", { count: seats })}</span></div>`;
  else h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m693", { count: builtin })}</span></div>`;
  if (activated || expired) {
    h += `<div class="kv mt16">` +
      kvRow(appT("m696"), `<span class="mono">${esc(lic.key || "—")}</span>`) +
      kvRow(appT("m697"), esc(lic.account || "—")) +
      kvRow(appT("m698"), `<span class="mono">${esc(typeof (lic.seats || "∞") === "number" ? appN(lic.seats || "∞") : (lic.seats || "∞"))}</span>`) +
      kvRow(appT("m699"), fmtTime(lic.activated_at)) +
      kvRow(appT("m700"), lic.expires_at ? fmtTime(lic.expires_at) : appH("m701")) +
      `</div>`;
  }
  h += `<details class="settings-advanced mt16"><summary>${appH("m954")}</summary>
    <div class="f-hint">${appH("m955")}</div>
    <div class="acts mt8">${activated ? `<button class="btn ghost sm" data-act="lic-receipt">${icon("download", 14)} ${appH("m684")}</button>` : ""}<button class="btn violet sm" data-act="lic-open">${icon("key", 14)} ${activated ? appH("m685") : appH("m686")}</button></div>
  </details>`;
  el.innerHTML = h;
}
function paintKeys() {
  const el = $("#gpg-card"); if (!el) return;
  let h = secHead(`${icon("key", 17)} ${appH("m704")}`, `<button class="btn violet sm" data-act="key-import">${icon("upload", 14)} ${appH("m706")}</button>`);
  if (!S.keys.length) {
    h += empty("key", appT("m707"), `<button class="btn violet" data-act="key-import">${icon("upload", 15)} ${appH("m706")}</button>`);
    h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m708")}</span></div>`;
  } else {
    h += S.keys.map(k => `<div class="key-row">
      <span class="key-ic">${icon("key", 17)}</span>
      <div class="key-info">
        <div class="key-name">${esc(k.name || appT("m709"))}</div>
        <div class="key-fp">${esc(k.fingerprint || "—")}</div>
        <div class="key-meta">${esc(k.email || "—")} · ${esc(k.algo || "—")} · ${fmtTime(k.created_at)}</div>
      </div>
    </div>`).join("");
  }
  el.innerHTML = h;
}
async function nodeAuth(id, revoke) {
  try {
    await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`);
    toast(revoke ? appT("m363") : appT("m712"), "ok");
    await refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
}

/* ---- license activation & GPG ---- */
function fileToText(input, cb) {
  const f = input && input.files && input.files[0]; if (!f) return;
  const r = new FileReader();
  r.onload = () => cb(String(r.result || ""));
  r.onerror = () => toast(appT("m713"), "err");
  r.readAsText(f);
}
function openLicenseActivate() {
  openModal(`${icon("key", 18)} ${appH("m686")}`, `
    <div id="lic-err"></div>
    <div class="banner violet">${icon("shield", 15)}<span>${appH("m714")}</span></div>
    <div class="field"><label>${appH("m715")}</label><input id="lic-pfile" type="file" class="inp" data-change="lic-pfile" accept=".json,application/json"></div>
    <div class="field"><label>${appH("m716")}</label><textarea id="lic-payload" class="inp" rows="7" placeholder='{"key":"ZEP-XXXX-XXXX","account":"studio@zephyr.hk","seats":8,"expires_at":1893456000}'></textarea></div>
    <div class="field"><label>${appH("m717")}</label><input id="lic-sfile" type="file" class="inp" data-change="lic-sfile" accept=".asc,.sig,.gpg,.txt"></div>
    <div class="field"><label>${appH("m718")}</label><textarea id="lic-sig" class="inp" rows="6" placeholder="-----BEGIN PGP SIGNATURE-----&#10;…&#10;-----END PGP SIGNATURE-----"></textarea><div class="f-hint">${appH("m719")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn violet" data-act="lic-submit">${icon("check", 15)} ${appH("m720")}</button>`, { narrow: true });
}
async function licSubmit() {
  const err = $("#lic-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const payloadText = val("lic-payload").trim(), sigText = val("lic-sig").trim();
  if (!payloadText) return fail(appT("m721"));
  let p; try { p = JSON.parse(payloadText); } catch (e) { return fail(appT("m722") + e.message); }
  if (!p || !p.key) return fail(appT("m723"));
  if (!(Number(p.seats) >= 1)) return fail(appT("m724"));
  try {
    await api("POST", "/license/activate", { payload_b64: b64utf8(payloadText), sig_b64: b64utf8(sigText) });
    toast(appT("m725"), "ok");
    closeModal();
    // The activation changed the license, so the shared read must not serve the pre-activation body.
    invalidateLicenseRead();
    if (S.view === "keys") await refreshKeys(); else await refreshCurrent();
    globalTick();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
function openKeyImport() {
  openModal(`${icon("upload", 18)} ${appH("m726")}`, `
    <div id="gpg-err"></div>
    <div class="field"><label>${appH("m727")}</label><input id="gpg-file" type="file" class="inp" data-change="gpg-file" accept=".asc,.gpg,.pub,.txt"></div>
    <div class="field"><label>${appH("m728")}</label><textarea id="gpg-armored" class="inp" rows="10" placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----&#10;…&#10;-----END PGP PUBLIC KEY BLOCK-----"></textarea><div class="f-hint">${appH("m729")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn violet" data-act="key-import-submit">${icon("upload", 15)} ${appH("m372")}</button>`, { narrow: true });
}
async function keyImportSubmit() {
  const err = $("#gpg-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const armored = val("gpg-armored").trim();
  if (!armored.includes("BEGIN PGP PUBLIC KEY BLOCK")) return fail(appT("m730"));
  try {
    const r = await api("POST", "/keys/import", { armored });
    const n = r && Array.isArray(r.imported) ? r.imported.length : 0;
    toast(n ? appT("m731", { count: n }) : appT("m732"), "ok");
    closeModal(); await refreshKeys();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
async function keyTrust(id) {
  const ok = await confirmDlg({ title: appT("m711"), message: appT("m733"), okText: appT("m711"), danger: false });
  if (!ok) return;
  try {
    await api("POST", `/keys/${enc(id)}/trust-root`);
    toast(appT("m734"), "ok");
    await refreshKeys();
  } catch (e) { toast(e.message, "err"); }
}

/* ================= AUDIT ================= */
function shellAudit() {
  return `<section class="card stagger" style="--i:0">
      ${secHead(`${icon("audit", 17)} ${appH("m068")}`, `<button class="btn ghost sm" data-act="audit-export" data-fmt="csv">${icon("download", 14)} CSV</button><button class="btn ghost sm" data-act="audit-export" data-fmt="json">${icon("download", 14)} JSON</button>`)}
      <div class="chips mb12" id="au-chips"></div>
      <div id="au-table"></div>
    </section>`;
}
async function refreshAudit() {
  const rows = await api("GET", "/audit?limit=200");
  S.audit = Array.isArray(rows) ? rows : [];
  paintAudit();
}
function auditActionBadge(a) {
  const s = String(a || "");
  const k = /delete|revoke|ban|rollback|fail|deny/.test(s) ? "err" : /create|import|activate|authorize|publish|add|register|advance/.test(s) ? "ok" : /update|patch|config|set|trust/.test(s) ? "violet" : "info";
  return badge(s || "—", k);
}
function auditChipsHTML() {
  const counts = {};
  S.audit.forEach(r => { counts[r.action] = (counts[r.action] || 0) + 1; });
  const top = Object.keys(counts).sort((a, b) => counts[b] - counts[a]).slice(0, 10);
  return `<button class="chip ${S.auditFilter === "all" ? "active" : ""}" data-act="audit-filter" data-f="all">${appH("m738")} <span class="cnt">${esc(typeof (S.audit.length) === "number" ? appN(S.audit.length) : (S.audit.length))}</span></button>` +
    top.map(a => `<button class="chip ${S.auditFilter === a ? "active" : ""}" data-act="audit-filter" data-f="${esc(a)}">${esc(a)} <span class="cnt">${esc(typeof (counts[a]) === "number" ? appN(counts[a]) : (counts[a]))}</span></button>`).join("");
}
function auditTableHTML() {
  let list = S.audit.slice();
  if (S.auditFilter !== "all") list = list.filter(r => r.action === S.auditFilter);
  list = list.filter(r => hit(r.actor, r.action, r.target, r.detail, r.ip, r.result));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  if (!list.length) return empty("audit", S.audit.length ? appT("m739") : appT("m740"), "", true);
  return `<div class="tbl-wrap audit-tbl"><table class="tbl"><thead><tr><th>${appH("m741")}</th><th>${appH("m742")}</th><th>${appH("m743")}</th><th>${appH("m744")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th></tr></thead><tbody>` +
    list.map(r => `<tr>
      <td class="sub nowrap">${fmtTime(r.at)}</td>
      <td>${esc(r.actor || "—")}<div class="sub mono">${esc(r.ip || "")}</div></td>
      <td>${auditActionBadge(r.action)}</td>
      <td><span class="mono audit-target">${esc(r.target || "—")}</span>${r.detail ? `<div class="sub audit-detail">${esc(r.detail)}</div>` : ""}</td>
      <td>${resultBadge(r.result)}</td>
      <td class="cell-mono sub">${r.duration_ms != null ? r.duration_ms + " ms" : "—"}</td>
    </tr>`).join("") + `</tbody></table></div>`;
}
function paintAudit() {
  const chips = $("#au-chips"), tbl = $("#au-table");
  if (!chips || !tbl) return;
  chips.innerHTML = auditChipsHTML();
  tbl.innerHTML = auditTableHTML();
}
/* ---- the drawer's own reading of the same log ----
   The table above stores what the middleware saw: an HTTP verb and a request path.
   The drawer is the entry an operator actually opens, so it answers what was done,
   to which device, and how much machine chatter was folded out of the window. */
const AUD = { rows: [], total: 0, telemetry: 0, filter: "all", loading: false, done: false };
const AUD_PAGE = 200;
const AUD_GROUPS = {
  play: "auditGroupPlay", queue: "auditGroupQueue", device: "auditGroupDevice",
  library: "auditGroupLibrary", deploy: "auditGroupDeploy", terminal: "auditGroupTerminal",
  access: "auditGroupAccess", settings: "auditGroupSettings", auth: "auditGroupAuth", other: "auditGroupOther"
};
// First match wins, so the specific paths sit above the general ones: without this,
// a queue skip and a BOM build are both just "POST".
const AUD_OPS = [
  [/\/queue\/(next|prev)$/, "queue", "auditOpQueueSkip"],
  [/\/queue\/jump$/, "queue", "auditOpQueueJump"],
  [/\/queue\/(enqueue|batch)$/, "queue", "auditOpQueueAdd"],
  [/\/queue\/remove$/, "queue", "auditOpQueueRemove"],
  [/\/queue\/move$/, "queue", "auditOpQueueMove"],
  [/\/queue\/mode$/, "queue", "auditOpQueueSet"],
  [/\/queue$/, "queue", "auditOpQueueSet"],
  [/\/play$/, "play", "auditOpPlay"],
  [/\/(pause|resume|stop|seek)$/, "play", "auditOpPlayControl"],
  [/\/volume$/, "play", "auditOpVolume"],
  [/\/sleep$/, "play", "auditOpSleep"],
  [/\/handoff$/, "play", "auditOpHandoff"],
  [/\/devices?\/[^/]+\/(activate)$/, "device", "auditOpDeviceActivate"],
  [/\/devices?\/[^/]+\/(dsp|dsd)$/, "device", "auditOpDeviceSound"],
  [/\/devices?\//, "device", "auditGroupDevice"],
  [/\/device$/, "device", "auditOpDeviceSwitch"],
  [/\/server-endpoint$/, "device", "auditOpEndpoint"],
  [/\/apt-sources\/apply$/, "terminal", "auditOpPackage"],
  [/\/play\/pair/, "access", "auditOpPair"],
  [/\/play\/grants/, "access", "auditOpGrant"],
  [/\/upgrade$/, "deploy", "auditOpUpgrade"],
  [/\/(boms|apps|apt-apps|apt-sources|repo)\b/, "deploy", "auditOpPackage"],
  [/\/(rollouts|jobs|update)\b/, "deploy", "auditOpRollout"],
  [/\/(mounts|library|tracks|playlists|favorites|covers)\b/, "library", "auditGroupLibrary"],
  [/\/(keys|license)\b/, "settings", "auditOpKeys"],
  [/\/alerts\b/, "settings", "auditOpAlerts"],
  [/\/settings\b/, "settings", "auditGroupSettings"],
  [/\/ssh\b/, "terminal", "auditOpSSH"],
  [/\/commands\/[^/]+\/result$/, "terminal", "auditOpCommandResult"],
  [/\/(discovery|commands)\b/, "terminal", "auditOpNode"],
  [/\/nodes\/token\b/, "terminal", "auditOpToken"],
  [/\/(authorize|revoke|restore)$/, "terminal", "auditOpNode"],
  [/\/nodes\b/, "terminal", "auditOpNode"]
];
const AUD_ACTS = { node_auth: ["auth", "auditGroupAuth"], agent_claim: ["terminal", "auditOpNode"], reset: ["settings", "auditOpReset"] };
function auditPath(r) {
  const m = String(r && r.detail || "").match(/(\/api\/v\d+\/[^\s]+)/);
  return m ? m[1].replace(/^\/api\/v\d+/, "") : String(r && r.target || "");
}
function auditIsTelemetry(r) {
  const p = auditPath(r);
  return /\/(heartbeat|snapshot)$/.test(p) || /^(heartbeat|snapshot)$/.test(String(r && r.action));
}
// Rows the drawer folds by default. The server already drops heartbeats and snapshots
// out of an operations page; what is left here is a terminal retrying with a stale
// secret, which repeats thousands of times without being an operation either.
function auditFolded(r) { return AUD.filter !== "telemetry" && (auditIsTelemetry(r) || String(r && r.action) === "node_auth"); }
function auditKind(r) {
  const named = AUD_ACTS[String(r && r.action)];
  if (named) return named;
  if (auditIsTelemetry(r)) return ["other", "auditTelemetry"];
  const p = auditPath(r);
  for (const [re, g, key] of AUD_OPS) if (re.test(p)) return [g, key];
  return ["other", "auditGroupOther"];
}
function auditObject(r) {
  const t = String(r && r.target || "");
  const n = t ? S.nodes.find(x => x.node_id === t) : null;
  if (n) return n.alias || shortId(t);
  if (/^n-/.test(t) || t === "local") return t === "local" ? appT("auditLocalNode") : shortId(t);
  const segs = (t.startsWith("/") ? t : auditPath(r)).split("/").filter(Boolean);
  return segs.length ? segs[segs.length - 1] : "—";
}
function auditDrawerChipsHTML() {
  const counts = {};
  let visible = 0;
  AUD.rows.forEach(r => { if (auditFolded(r)) return; const g = auditKind(r)[0]; counts[g] = (counts[g] || 0) + 1; visible++; });
  const keys = Object.keys(counts).sort((a, b) => counts[b] - counts[a]);
  const chip = (f, label, n) => `<button class="chip ${AUD.filter === f ? "active" : ""}" data-act="audit-filter" data-f="${esc(f)}">${label}${n === undefined ? "" : ` <span class="cnt">${appN(n)}</span>`}</button>`;
  return chip("all", appH("m738"), visible) +
    keys.map(g => chip(g, appH(AUD_GROUPS[g]), counts[g])).join("") +
    chip("telemetry", appH("auditTelemetry"), AUD.telemetry);
}
function auditDrawerRow(r) {
  const [g, key] = auditKind(r);
  const tone = g === "auth" ? "warn" : /delete|remove|revoke|ban|rollback/.test(String(r.action || "") + auditPath(r)) ? "err"
    : g === "deploy" || g === "settings" || g === "access" ? "violet" : "info";
  const raw = `<details class="a-meta"><summary>${appH("auditRaw")}</summary><div>${esc(r.detail || r.action || "")}</div><div class="mono">${esc(r.actor || "—")}${r.ip ? ` · ${esc(r.ip)}` : ""}</div></details>`;
  return `<tr>
      <td class="sub nowrap">${fmtTime(r.at)}</td>
      <td>${badge(appT(key), tone)}</td>
      <td><span class="audit-target">${esc(auditObject(r))}</span>${raw}</td>
      <td>${resultBadge(r.result)}</td>
      <td class="cell-mono sub">${r.duration_ms != null ? r.duration_ms + " ms" : "—"}</td>
    </tr>`;
}
function auditDrawerTableHTML() {
  let list = AUD.rows.filter(r => !auditFolded(r));
  if (AUD.filter !== "all" && AUD.filter !== "telemetry") list = list.filter(r => auditKind(r)[0] === AUD.filter);
  if (AUD.filter === "telemetry") list = AUD.rows.filter(auditIsTelemetry);
  if (S.search.trim()) list = list.filter(r => hit(r.actor, r.action, r.target, r.detail, r.ip, r.result, appT(auditKind(r)[1]), auditObject(r)));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  let h = "";
  if (AUD.filter === "telemetry") h += `<div class="banner info">${icon("info", 15)}<span>${appH("auditTelemetryNote")}</span></div>`;
  else {
    const kept = AUD.rows.filter(r => !auditFolded(r)).length;
    h += `<div class="banner info">${icon("audit", 15)}<span>${appT("auditFolded", { count: AUD.telemetry + AUD.rows.length - kept })}</span><button class="btn ghost sm" data-act="audit-filter" data-f="telemetry">${appH("auditShowTelemetry")}</button></div>`;
  }
  if (!list.length) { h += empty("audit", AUD.rows.length ? appT("m739") : appT("m740"), "", true); return h; }
  h += `<div class="tbl-wrap audit-tbl"><table class="tbl"><thead><tr><th>${appH("m741")}</th><th>${appH("auditColAction")}</th><th>${appH("auditColObject")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th></tr></thead><tbody>` +
    list.map(auditDrawerRow).join("") + `</tbody></table></div>`;
  if (AUD.loading) h += `<div class="f-hint">${appH("auditLoading")}</div>`;
  else if (!AUD.done) h += `<div class="chips mt12"><button class="btn ghost sm" data-act="audit-more">${icon("arrowDown", 14)} ${appH("auditMore")}</button><span class="sub">${esc(appT("auditShownOf", { shown: AUD.rows.length, total: AUD.total }))}</span></div>`;
  return h;
}
function auditScope() { return AUD.filter === "telemetry" ? "telemetry" : "ops"; }
async function auditLoad(more) {
  if (AUD.loading) return;
  AUD.loading = true;
  paintAuditDrawer();
  const offset = more ? AUD.rows.length : 0;
  try {
    const r = await api("GET", `/audit?scope=${auditScope()}&limit=${AUD_PAGE}&offset=${offset}&totals=1`);
    const rows = r && Array.isArray(r.rows) ? r.rows : [];
    AUD.rows = more ? AUD.rows.concat(rows) : rows;
    AUD.total = Number(r && r.total) || AUD.rows.length;
    AUD.telemetry = Number(r && r.telemetry) || 0;
    AUD.done = rows.length < AUD_PAGE;
  } catch (e) {
    AUD.done = true;
    toast(e.message, "err");
  }
  AUD.loading = false;
  paintAuditDrawer();
}
function paintAuditDrawer() {
  if (!drawerCtx || drawerCtx.kind !== "audit") return;
  const chips = $("#au-d-chips"), tbl = $("#au-d-table");
  if (!chips || !tbl) return;
  setDrawerTitle(`${icon("audit", 18)} ${appH("m068")}`, appT("auditShownOf", { shown: AUD.rows.length, total: AUD.total }));
  chips.innerHTML = auditDrawerChipsHTML();
  tbl.innerHTML = auditDrawerTableHTML();
}
async function openAuditDrawer() {
  AUD.rows = []; AUD.total = 0; AUD.telemetry = 0; AUD.filter = "all"; AUD.done = false; AUD.loading = false;
  openDrawer(`${icon("audit", 18)} ${appH("m068")}`, appT("auditDrawerSub"), `<div class="chips mb12" id="au-d-chips"></div><div id="au-d-table"></div>`,
    `<button class="btn ghost sm" data-act="audit-export" data-fmt="csv">${icon("download", 14)} CSV</button><button class="btn ghost sm" data-act="audit-export" data-fmt="json">${icon("download", 14)} JSON</button>`,
    { ctx: { kind: "audit" }, wide: true });
  await auditLoad(false);
}
function auditMore() {
  if (AUD.done || AUD.loading) return;
  auditLoad(true);
}
async function auditExport(fmt) {
  await download(`/audit/export?format=${fmt === "json" ? "json" : "csv"}`, "audit." + (fmt === "json" ? "json" : "csv"));
}

/* ================= ALERTS ================= */
function openAlerts() {
  openDrawer(`${icon("bell", 18)} ${appH("m746")}`, appH("m747"), alertsHtml(), "", { ctx: { kind: "alerts" } });
}
function paintAlerts() {
  if (!drawerCtx || drawerCtx.kind !== "alerts") return;
  setDrawerBody(alertsHtml());
}
function alertsHtml() {
  const counts = { open: 0, ack: 0, resolved: 0 };
  S.alerts.forEach(a => { const s = a.status === "acked" ? "ack" : a.status; if (counts[s] != null) counts[s]++; });
  let h = `<div class="btn-row mb12">
      <button class="btn cyan sm" data-act="alert-scan">${icon("refresh", 14)} ${appH("m748")}</button>
      <button class="btn ghost sm" data-act="alert-ack-all" ${counts.open ? "" : "disabled"}>${icon("check", 14)} ${appH("m749")}</button>
    </div>
    <div class="chips mb12">` +
    [["open", appT("m053"), counts.open], ["ack", appT("m054"), counts.ack], ["resolved", appT("m055"), counts.resolved], ["all", appT("m738"), S.alerts.length]]
      .map(x => `<button class="chip ${S.alertFilter === x[0] ? "active" : ""}" data-act="alert-filter" data-f="${x[0]}">${esc(x[1])} <span class="cnt">${esc(appN(x[2]))}</span></button>`).join("") +
    `</div>`;
  let list = S.alerts.slice();
  if (S.alertFilter !== "all") list = list.filter(a => (a.status === "acked" ? "ack" : a.status) === S.alertFilter);
  list = list.filter(a => hit(a.message, a.kind, a.node_id, a.severity));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  if (!list.length) return h + empty("bell", S.alerts.length ? appT("m750") : appT("m751"), "", true);
  h += list.map(a => {
    const st = a.status === "acked" ? "ack" : a.status;
    return `<div class="alert-item sev-${esc(a.severity || "info")}">
      <div class="a-top">${sevBadge(a.severity)}${alertStatusBadge(a)}<span class="badge muted">${esc(a.kind || "alert")}</span><span class="spacer"></span><span class="txt-faint u-fs11">${ago(a.at)}</span></div>
      <div class="a-msg">${esc(I18n.has("app.alert_" + a.kind) ? appT("alert_" + a.kind) : a.message || "—")}</div>
      ${a.message && I18n.has("app.alert_" + a.kind) ? `<details class="a-meta"><summary>${appH("originalDiagnostic")}</summary><div>${esc(a.message)}</div></details>` : ""}
      <div class="a-meta">${a.node_id ? `<button class="btn ghost xs" data-act="node-open" data-id="${esc(a.node_id)}">${icon("server", 12)} ${esc(shortId(a.node_id))}</button>` : ""}<span class="txt-faint">${fmtTime(a.at)}</span></div>
      <div class="a-btns">
        ${st === "open" ? `<button class="btn ghost xs" data-act="alert-ack" data-id="${esc(a.id)}">${icon("eye", 12)} ${appH("m062")}</button>` : ""}
        ${st !== "resolved" ? `<button class="btn primary xs" data-act="alert-resolve" data-id="${esc(a.id)}">${icon("check", 12)} ${appH("m752")}</button>` : ""}
      </div>
    </div>`;
  }).join("");
  return h;
}
async function refetchAlerts() {
  const seq = ++alertsSeq;
  try {
    adoptAlerts(await api("GET", "/alerts"), seq);
  } catch (e) { /* 连接状态由 api 层处理 */ }
}
async function alertAct(id, act) {
  try {
    await api("POST", `/alerts/${enc(id)}/${act}`);
    toast(act === "ack" ? appT("m753") : appT("m754"), "ok");
    await refetchAlerts();
  } catch (e) { toast(e.message, "err"); }
}
async function alertAckAll() {
  try { await api("POST", "/alerts/ack-all"); toast(appT("m755"), "ok"); await refetchAlerts(); }
  catch (e) { toast(e.message, "err"); }
}
async function alertScan() {
  try { await api("POST", "/alerts/scan"); toast(appT("m756"), "ok"); await refetchAlerts(); }
  catch (e) { toast(e.message, "err"); }
}

/* ================= MUSIC LIBRARY ================= */
function fmtDur(ms) {
  const s = Math.max(0, Math.round((Number(ms) || 0) / 1000));
  const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, sec = s % 60;
  return h ? p2(h) + ":" + p2(m) + ":" + p2(sec) : p2(Math.floor(s / 60)) + ":" + p2(sec);
}
function codecBadge(c) {
  const k = String(c || "").toLowerCase();
  const lossless = ["flac", "alac", "pcm", "wav", "aiff", "dsd"];
  // A DTS disc is neither: the container says PCM 16-bit and the payload is a surround
  // bitstream, so it cannot pass through bit-perfect and it is not lossless. It gets its
  // own colour and a one-line explanation instead of the amber "unrecognised" badge,
  // because "why is my WAV playing hiss" is answered by this row.
  if (k === "dts" || k === "dca") return badge("DTS", "blue", I18n.t("features.dtsDisc"));
  const kind = !k || k === "unknown" ? "muted" : lossless.some(x => k.includes(x)) ? "ok" : "warn";
  return badge(c || appT("m005"), kind);
}
function shellLibrary() { return shellLibraryBrowser(); }
async function refreshLibrary() { await refreshLibraryBrowser(); }
async function refreshLibraryLive() {
  if (S.libTab === "playlists") await refreshLibraryBrowser();
}
function paintLibTabs() { paintLibraryBrowserHeader(); }
function paintLibTab() { paintLibraryBrowserItems(); }
function plRow(p) {
  return `<div class="q-row">
    <span class="q-idx mono">${icon("layers", 12)}</span>
    <span class="q-info">
      <span class="q-title truncate">${esc(p.name)}</span>
      <span class="q-sub txt-faint">${appH("m760", { count: p.count, time: fmtTime(p.created_at), time2: ago(p.updated_at) })}</span>
    </span>
    <span class="q-acts">
      <button class="btn xs ghost" data-act="pl-open" data-id="${esc(p.id)}" title="${appH("m761")}">${icon("eye", 12)}<span class="btn-label">${appH("m762")}</span></button>
      <button class="btn xs primary" data-act="pl-push" data-id="${esc(p.id)}" ${p.count ? "" : "disabled"} title="${appH("m763")}">${icon("send", 12)}<span class="btn-label">${appH("m764")}</span></button>
    </span>
  </div>`;
}
function albumHue(s) {
  let h = 0;
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
  return h % 360;
}
function coverArt(album, artist, cls, icSize, hash) {
  if (hash) {
    // Serve only the pixels each surface needs, at 2x for HiDPI: 22px icons use
    // 96, player/list thumbs 256, album cards 384 and large art 640.
    const c = cls || "";
    const size = /big/.test(c) ? 640 : /rel-art/.test(c) ? 96 : /lb-art/.test(c) ? 384 : 256;
    return `<img class="cover ${cls || ""}" src="${esc(coverURL(hash, size))}" alt="" loading="lazy">`;
  }
  const hue = albumHue(String(artist || "") + "/" + String(album || ""));
  return `<div class="cover ${cls || ""}" style="--h:${hue}">${icon("disc", icSize || 20)}</div>`;
}
function albumCoverHash(g) {
  const t = g.tracks.find(x => x.cover_hash);
  return t ? t.cover_hash : "";
}

/* ---- add SMB share ---- */
function openMountAdd() {
  const win = S.health && S.health.platform === "windows";
  openModal(`${icon("folder", 18)} ${appH("m765")}`, `
    <div id="mnt-err"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m771")}</label><input id="mnt-host" class="inp mono" placeholder="${appH("m772")}" maxlength="120"><div class="f-hint">${appH("m773")}</div></div>
      <div class="field"><label>${appH("m774")}</label><input id="mnt-share" class="inp mono" placeholder="${appH("m775")}" maxlength="120"><div class="f-hint">${appH("m776")}</div></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m777")}</label><input id="mnt-user" class="inp mono" placeholder="${appH("m778")}" maxlength="120"></div>
      <div class="field"><label>${appH("m779")}</label><input id="mnt-pass" type="password" class="inp mono" placeholder="${appH("m780")}" maxlength="200"></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m781")}</label><input id="mnt-domain" class="inp mono" placeholder="${appH("m782")}" maxlength="120"></div>
      ${win ? "" : `<div class="field"><label>${appH("m766")}</label><select id="mnt-ver" class="inp"><option value="3.0">${appH("m767")}</option><option value="3.1.1">3.1.1</option><option value="2.1">2.1</option><option value="2.0">2.0</option><option value="1.0">1.0</option></select></div>`}
    </div>
    ${win ? "" : `<div class="field"><label class="switch"><input id="mnt-rw" type="checkbox"><span class="track"></span><span class="sw-lbl">${appH("m768")}</span></label></div>`}
    <div class="banner info">${icon("info", 15)}<span>${win
      ? appH("m769")
      : appH("m770")}</span></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="lib-add-submit">${icon("check", 15)} ${appH("m783")}</button>`, { narrow: true });
}
async function submitMountAdd() {
  const err = $("#mnt-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const host = val("mnt-host").trim(), share = val("mnt-share").trim();
  if (!host) return fail(appT("m784"));
  if (!share) return fail(appT("m785"));
  if (/[/\\\s]/.test(host)) return fail(appT("m786"));
  if (/[/\\\s]/.test(share)) return fail(appT("m787"));
  try {
    const result = await api("POST", "/mounts", {
      host, share, username: val("mnt-user").trim(), password: val("mnt-pass"),
      domain: val("mnt-domain").trim(), version: val("mnt-ver"), writable: checked("mnt-rw")
    });
    toast(result?.reused ? appT("m788", { value: host, value2: share }) : appT("m789", { value: host, value2: share }), "ok");
    closeModal();
    await refreshCurrent();
  } catch (e) { fail(e.message); }
}
async function libMountAct(id, act) {
  const m = S.mounts.find(x => x.id === id);
  const label = m ? (m.kind === "local" ? m.target : m.host + "/" + m.share) : shortId(id);
  try {
    if (act === "scan" || act === "scan-full") {
      if (act === "scan-full" && !await confirmDlg({ title: appT("m790"), message: appT("m791"), okText: appT("m792") })) return;
      await api("POST", `/mounts/${enc(id)}/scan${act === "scan-full" ? "?mode=full" : ""}`);
      toast(appT("mScanStarted"), "ok");
      watchScan(id);
    } else {
      const r = await api("POST", `/mounts/${enc(id)}/${act}`);
      if (r && r.status === "error") {
        toast(appT("m796", { value: act === "mount" ? appT("m794") : appT("m795"), message: r.detail || appT("m071") }), "err");
      } else {
        toast(act === "mount" ? appT("m797", { value: label }) : appT("m798", { value: label }), "ok");
      }
    }
    await refreshCurrent();
  } catch (e) { toast(e.message, "err"); await refreshCurrent(); }
}
// watchScan polls the server-side scan counters until the run finishes; the
// scan itself runs in a server goroutine, so closing the page does not stop it.
async function watchScan(id) {
  if (SETTINGS.scanWatch === id) return;
  SETTINGS.scanWatch = id;
  try {
    for (;;) {
      const p = await api("GET", `/mounts/${enc(id)}/scan/progress`);
      SETTINGS.scanProgress = p;
      if (typeof settingsPaintScanProg === "function") settingsPaintScanProg(id, p);
      if (!p.running) {
        if (p.phase === "error") toast(appT("mScanFailed", { message: p.error || appT("m071") }), "err");
        else toast(appT("m793", { count: p.walked ?? 0, value: p.added ?? 0, value2: p.updated ?? 0, value3: p.unchanged ?? 0, value4: p.removed ?? 0 }), "ok");
        break;
      }
      await new Promise(r => setTimeout(r, 800));
    }
  } catch (e) { toast(e.message, "err"); }
  finally {
    SETTINGS.scanWatch = ""; SETTINGS.scanProgress = null;
    if (typeof settingsPaintScanProg === "function") settingsPaintScanProg(id, null);
    await refreshCurrent();
  }
}
async function libArchive(id) {
  const ok = await confirmDlg({ title: appT("m799"), message: appT("m800"), okText: appT("m801") });
  if (!ok) return;
  try { await api("POST", `/mounts/${enc(id)}/archive`); toast(appT("m802"), "ok"); await refreshCurrent(); }
  catch (e) { toast(e.message, "err"); }
}
async function libDelete(id) {
  const m = S.mounts.find(x => x.id === id);
  const label = m ? (m.kind === "local" ? m.target : m.host + "/" + m.share) : shortId(id);
  const ok = await confirmDlg({ title: appT("m803"), message: appT("m804", { value: label }), okText: appT("m805"), danger: true });
  if (!ok) return;
  try { await api("DELETE", `/mounts/${enc(id)}`); toast(appT("m806", { value: label }), "ok"); await refreshCurrent(); }
  catch (e) { toast(e.message, "err"); }
}
async function libRefresh() { if (typeof LB !== "undefined") { LB.artist = null; LB.artistAt = 0; } try { await refreshCurrent(); toast(appT("m807"), "ok"); } catch (e) { toast(e.message, "err"); } }

/* ---- push playback: available-device picker (single track / album / playlist) ---- */
const TP = { cur: null, trackIDs: [], track: null, label: "", playlistID: "", sel: "", picked: false, devices: [], loaded: false, error: false, busy: false, collapsed: new Set() };
async function openTrackPlay(trackID) {
  const t = await api("GET", `/tracks/${enc(trackID)}`);
  await openPushPicker({ trackIDs: [trackID], track: t, label: t.title || appT("m171") });
}
async function openPlPush(id) {
  let d;
  try { d = await api("GET", `/playlists/${enc(id)}`); } catch (e) { toast(e.message, "err"); return; }
  const ids = (d.items || []).filter(t => !t.missing).map(t => t.track_id);
  if (!ids.length) { toast(appT("m808"), "warn"); return; }
  openPushPicker({ trackIDs: ids, label: d.name, playlistID: id });
}
async function refreshPushDevices(selection = TP.cur) {
  const [devices, nodes] = await Promise.all([
    api("GET", "/playback/devices").catch(() => null),
    readNodes().catch(() => null)
  ]);
  if (!$(".modal") || TP.cur !== selection) return false;
  TP.loaded = true; TP.error = !Array.isArray(devices);
  if (Array.isArray(nodes)) S.nodes = nodes;
  TP.devices = Array.isArray(devices) ? devices.filter(d => {
    const key = playbackDeviceKey(d);
    return key && d.present && d.online && d.node_id === playbackNodeID(key);
  }) : [];
  if (!TP.sel && availablePlaybackDevice(PB.deviceKey, TP.devices)) {
    TP.sel = PB.deviceKey; TP.picked = true;
  }
  paintTrackPlay();
  return true;
}
async function openPushPicker(opts) {
  TP.cur = opts; TP.trackIDs = opts.trackIDs; TP.track = opts.track || null;
  TP.label = opts.label || ""; TP.playlistID = opts.playlistID || ""; TP.sel = ""; TP.picked = false; TP.devices = []; TP.loaded = false; TP.error = false; TP.busy = false;
  TP.collapsed.clear();
  openModal(`${icon("send", 18)} ${appH("m809")} <button type="button" class="pp-help" title="${appH("m820")}" aria-label="${appH("m820")}">?</button>`, `<div id="tp-body">${empty("refresh", appT("m172"), "", true)}</div>`,
    `<div class="spacer"></div><button class="btn" id="tp-next" data-act="track-next-go" disabled title="${appH("m810")}">${icon("chevR", 15)}<span class="btn-label">${appH("m810")}</span></button><button class="btn" id="tp-enq" data-act="track-enqueue-go" disabled title="${appH("m811")}">${icon("plus", 15)}<span class="btn-label">${appH("m811")}</span></button><button class="btn primary" id="tp-go" data-act="track-play-go" disabled title="${appH("m809")}">${icon("play", 15)}<span class="btn-label">${appH("m809")}</span></button>`, { narrow: true });
  $(".modal").classList.add("pp-modal");
  await refreshPushDevices(opts);
}
function paintTrackPlay() {
  const body = $("#tp-body"); if (!body) return;
  const active = body.contains(document.activeElement) ? document.activeElement?.closest("[data-act]") : null;
  const scroll = body.parentElement.scrollTop;
  const t = TP.track || {};
  const head = TP.track
    ? `<div class="pp-track">
      <div class="pp-title truncate">${esc(t.title || appT("m171"))}</div>
      <div class="pp-track-meta">${esc(t.artist || "—")} · ${esc(t.album || "—")} ${codecBadge(t.codec)} <span class="mono">${t.rate ? appFixed(t.rate / 1000, 1) + " kHz" : ""}${t.channels ? " · " + t.channels + " ch" : ""}${t.bits ? " · " + t.bits + " bit" : ""}</span></div>
    </div>`
    : `<div class="pp-track">
      <div class="pp-title truncate">${esc(TP.label)}</div>
      <div class="pp-track-meta">${appH("m814", { count: appN(TP.trackIDs.length) })}${TP.playlistID ? appH("m812") : appH("m813")}</div>
    </div>`;
  let h = head + `<div class="divider"></div><span class="lbl">${appH("m815", { count: appN(TP.devices.length) })}</span>`;
  if (!TP.loaded) h += empty("refresh", appT("m172"), "", true);
  else if (TP.error) h += empty("alert", appT("m968"), `<button class="btn ghost sm" data-act="pp-refresh">${icon("refresh", 14)} ${appH("m072")}</button>`, true);
  else if (!TP.devices.length) {
    h += empty("speaker", appT("m816"), `<button class="btn ghost sm" data-act="tp-goto-nodes">${icon("server", 14)} ${appH("m683")}</button>`, true);
  } else {
    const row = d => {
      const key = playbackDeviceKey(d), sel = TP.sel === key;
      const node = S.nodes.find(n => n.node_id === d.node_id) || {};
      const meta = [node.alias || shortId(d.node_id), String(d.hw || "").replace(/^hw:/, ""), node.ip].filter(Boolean).join(" · ");
      return `<button type="button" class="pp-row ${sel ? "sel" : ""}" data-act="pp-pick" data-id="${esc(key)}" aria-pressed="${sel}">
        <span class="pp-radio" aria-hidden="true"></span>
        <span class="pp-info">
          <span class="pp-name truncate">${esc(playbackDeviceLabel(d, TP.devices))}</span>
          <span class="pp-meta">${esc(meta)}</span>
        </span>
        <span class="pp-badges">${d.transport === "dlna" ? badge(appT("ppRenderer"), "info") : ""}${d.eos ? (d.eos.bit_perfect
          ? badge(appT("ppEosOk", { rate: Math.round((d.eos.out_rate || 0) / 1000), bits: (d.eos.in_bits || d.eos.out_bits) ? " · " + (d.eos.in_bits || d.eos.out_bits) + "bit" : "" }), "ok")
          : badge(appT("ppEosNo", { why: appT("ppEosWhy" + (d.eos.reason || "pending")) }), "warn")) : ""}</span>
      </button>`;
    };
    if (TP.devices.length > 12) {
      const groups = new Map();
      for (const d of TP.devices) {
        if (!groups.has(d.node_id)) groups.set(d.node_id, []);
        groups.get(d.node_id).push(d);
      }
      h += `<div class="pp-list">` + [...groups].map(([id, devices], i) => {
        const node = S.nodes.find(n => n.node_id === id) || {}, collapsed = TP.collapsed.has(id);
        return `<section class="pp-group"><button type="button" class="pp-group-head" data-act="pp-group" data-id="${esc(id)}" aria-expanded="${!collapsed}" aria-controls="pp-group-${i}">${icon(collapsed ? "chevR" : "chevD", 14)}<span class="truncate">${esc(node.alias || shortId(id))}</span><span class="hint">${appN(devices.length)}</span></button><div id="pp-group-${i}" class="pp-list" ${collapsed ? "hidden" : ""}>${devices.map(row).join("")}</div></section>`;
      }).join("") + `</div>`;
    } else h += `<div class="pp-list">${TP.devices.map(row).join("")}</div>`;
  }
  if (TP.picked && (!TP.loaded || TP.error || !availablePlaybackDevice(TP.sel, TP.devices))) h += `<div class="banner warn mt12">${icon("alert", 15)}<span>${appH("m970")}</span></div>`;
  body.innerHTML = h;
  if (active) [...body.querySelectorAll("[data-act]")].find(el => el.dataset.act === active.dataset.act && el.dataset.id === active.dataset.id)?.focus({ preventScroll: true });
  body.parentElement.scrollTop = scroll;
  const selected = !!availablePlaybackDevice(TP.sel, TP.devices);
  const go = $("#tp-go"); if (go) go.disabled = !selected || TP.busy;
  const enq = $("#tp-enq"); if (enq) enq.disabled = !selected || TP.busy;
  const next = $("#tp-next"); if (next) next.disabled = !selected || TP.busy;
}
async function trackPlayGo() {
  const deviceKey = TP.sel, selection = TP.cur; if (!deviceKey || TP.busy || !TP.trackIDs.length) return;
  const target = requirePlaybackDevice(deviceKey, TP.devices);
  if (!target) { await refreshPushDevices(selection); return; }
  if (TP.cur !== selection || TP.busy || TP.sel !== deviceKey) return;
  const nodeID = target.id, device = target.device;
  TP.busy = true;
  const go = $("#tp-go"); if (go) { go.disabled = true; go.innerHTML = `${icon("refresh", 15)} ${appH("m827")}`; }
  const label = playbackDeviceLabel(device, TP.devices);
  try {
    let r;
    if (TP.playlistID) {
      r = await api("POST", `/playlists/${enc(TP.playlistID)}/push`, { node_id: nodeID, device_key: deviceKey });
    } else {
      r = await api("POST", `/nodes/${enc(nodeID)}/play`, { track_id: TP.trackIDs[0], device_key: deviceKey });
      if (TP.trackIDs.length > 1) await api("PUT", `/nodes/${enc(nodeID)}/queue`, { track_ids: TP.trackIDs, position: 0, play_if_idle: true, device_key: deviceKey });
    }
    toast(appT("m828", { count: TP.trackIDs.length > 1 ? " " + TP.trackIDs.length + appT("m124") : "", value: label, id: r && r.session_id ? " · " + shortId(r.session_id) : "" }), "ok");
    closeModal();
    await refreshCurrent();
  } catch (e) {
    TP.busy = false;
    if (go) { go.disabled = false; go.innerHTML = `${icon("play", 15)} ${appH("m809")}`; }
    await refreshPushDevices(selection);
    toast(e.message, "err");
  }
}
async function trackEnqueueGo(next = false) {
  const deviceKey = TP.sel, selection = TP.cur; if (!deviceKey || TP.busy || !TP.trackIDs.length) return;
  const target = requirePlaybackDevice(deviceKey, TP.devices);
  if (!target) { await refreshPushDevices(selection); return; }
  if (TP.cur !== selection || TP.busy || TP.sel !== deviceKey) return;
  const nodeID = target.id, device = target.device;
  TP.busy = true;
  const enq = $("#tp-enq"); if (enq) { enq.disabled = true; enq.innerHTML = `${icon("refresh", 15)} ${appH("m829")}`; }
  const label = playbackDeviceLabel(device, TP.devices);
  try {
    const r = await api("POST", `/nodes/${enc(nodeID)}/queue/batch`, { track_ids: TP.trackIDs, next, device_key: deviceKey });
    toast(appT("m833", { value: next ? appT("m830") : appT("m831"), value2: label, count: appN(TP.trackIDs.length), id: r && r.session_id ? appT("m832") : "" }), "ok");
    closeModal();
    await refreshCurrent();
  } catch (e) {
    TP.busy = false;
    if (enq) { enq.disabled = false; enq.innerHTML = `${icon("plus", 15)} ${appH("m811")}`; }
    await refreshPushDevices(selection);
    toast(e.message, "err");
  }
}
/* ---- album detail ---- */
const ALBUM_RELATED_LIMIT = 6;
// The last requested card count, so a resize only refetches when it changes the whole rows.
const ALB_RELATED = { artist: "", album: "", limit: 0, seq: 0 };
function albumRelatedCards(list) {
  return `<div class="album-related-grid">` + list.map(a => {
    const cover = a.cover_hash
      ? `<img class="ar-cover" src="${esc(coverURL(a.cover_hash, 256))}" alt="" loading="lazy">`
      : `<span class="ar-cover ar-empty">${icon("disc", 40)}</span>`;
    const artist = artistLabel(a.artist || "");
    return `<button class="album-related-card" data-act="related-open" data-artist="${esc(a.artist || "")}" data-album="${esc(a.album || "")}" title="${esc([artist, a.album].filter(Boolean).join(" · "))}">
      ${cover}
      <span class="ar-name truncate">${esc(a.album || appT("m128"))}</span>
      <span class="ar-meta truncate">${esc([artist, a.year > 0 ? String(a.year) : ""].filter(Boolean).join(" · ") || appT("m117"))}</span>
    </button>`;
  }).join("") + `</div>`;
}
function loadAlbumRelated(artist, album, retryLimit) {
  const el = $("#album-related");
  if (!el) return;
  // Read the mounted grid before hiding it: a hidden grid reports its specified track list rather
  // than resolved columns, which would make every measurement here disagree with the last one.
  const mounted = el.querySelector(".album-related-grid");
  el.hidden = true;
  if (!artist || !album) return;
  // Related albums are a grid too: ask for whole rows, using the columns the mounted grid
  // last reported until this one can be measured.
  const limit = retryLimit > 0 ? retryLimit : gridPageSize(ALBUM_RELATED_LIMIT, gridColumns("album-related", mounted));
  const seq = ++ALB_RELATED.seq;
  ALB_RELATED.artist = artist; ALB_RELATED.album = album; ALB_RELATED.limit = limit;
  api("GET", "/library/related?artist=" + encodeURIComponent(artist) + "&album=" + encodeURIComponent(album) + "&limit=" + limit).then(r => {
    if (seq !== ALB_RELATED.seq || !document.body.contains(el)) return;
    const list = (r && r.items) || [];
    if (!list.length) { el.hidden = true; el.innerHTML = ""; return; }
    el.innerHTML = `<div class="album-related-head">${icon("disc", 14)} ${esc(typeof lbT === "function" ? lbT("relatedAlbums") : "")}</div>` + albumRelatedCards(list);
    el.hidden = false;
    // The grid is on screen now, so its columns are finally real. Carry that count into the single
    // allowed correction instead of measuring again: the section is hidden while refetching, and a
    // hidden grid cannot report a resolved track list.
    const want = gridPageSize(ALBUM_RELATED_LIMIT, gridColumns("album-related", el.querySelector(".album-related-grid")));
    if (!(retryLimit > 0) && want !== limit) loadAlbumRelated(artist, album, want);
  }).catch(() => { if (seq === ALB_RELATED.seq) el.hidden = true; });
}
// A resize changes the grid columns, so the section is refetched only when whole rows now
// mean a different card count.
function albumRelatedResized() {
  const el = $("#album-related");
  if (!el || el.hidden) return;
  const columns = gridColumnCount(el.querySelector(".album-related-grid"));
  if (columns && gridPageSize(ALBUM_RELATED_LIMIT, columns) !== ALB_RELATED.limit) loadAlbumRelated(ALB_RELATED.artist, ALB_RELATED.album);
}
async function albumPush(key) {
  const g = albumByKey(key);
  if (!g) {
    // The overview no longer loads /tracks, so most home-page pushes land here:
    // resolve the same album group server-side through the browse selection.
    let artist = "", album = "";
    try { const parts = JSON.parse(key); artist = parts[0] || ""; album = parts[1] || ""; } catch (e) { /* legacy key */ }
    if (!album && !artist) { toast(appT("m834"), "warn"); return; }
    const q = "category=albums&artist=" + enc(artist) + "&album=" + enc(album);
    const res = await api("GET", `/library/select?${q}`).catch(() => null);
    const ids = res && Array.isArray(res.track_ids) ? res.track_ids : [];
    if (!ids.length) { toast(appT(res ? "m840" : "m126"), "warn"); return; }
    openPushPicker({ trackIDs: ids, label: (album || appT("m128")) + " · " + (artistLabel(artist) || appT("m117")) });
    return;
  }
  const ids = g.tracks.filter(t => t.decodable).map(t => t.id);
  if (!ids.length) { toast(appT("m840"), "warn"); return; }
  openPushPicker({ trackIDs: ids, label: (g.album || appT("m128")) + " · " + (artistLabel(g.artist) || appT("m117")) });
}

/* ---- independent album page ---- */
const ALB = { artist: "", album: "", tracks: [], favorites: new Set(), total: 0, error: null, loaded: false, seq: 0, sel: new Set(), origin: null, hidden: 0, copies: false };
/* Detail pages take over the library view, so they remember what the user was
   looking at — home, a genre/year/composer/folder list, favorites — and hand that
   exact state back on 返回 instead of always dropping them on the album grid. */
function detailOrigin() {
  return { view: S.view, libTab: S.libTab, frames: lbState().frames.slice() };
}
function detailRestore(from) {
  if (!from) return;
  S.libTab = from.libTab;
  lbState().frames = from.frames;
  if (S.view !== from.view) return setView(from.view);
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  return refreshLibraryBrowser();
}
function albumPageActive() { return !!ALB.album || !!ALB.artist; }
function albumPageOnScreen() { return albumPageActive() && S.view === "library" && S.libTab === "albums"; }
function albumPageReset() { ALB.artist = ""; ALB.album = ""; ALB.tracks = []; ALB.favorites.clear(); ALB.total = 0; ALB.error = null; ALB.loaded = false; ALB.seq++; ALB.sel.clear(); ALB.origin = null; ALB.hidden = 0; ALB.copies = false; }
/* How many music sources the album page's tracks actually come from, with a human
   name for each. An album group spans sources on purpose — the same release indexed
   twice (NAS plus cloud) is one card, and so are two different releases that share a
   title — so the page states the split instead of leaving a doubled count behind. */
function albumPageSources(tracks) {
  const byID = new Map();
  for (const t of tracks) {
    if (!t || !t.source_id) continue;
    const row = byID.get(t.source_id) || { sourceID: t.source_id, tracks: 0 };
    row.tracks++;
    byID.set(t.source_id, row);
  }
  if (byID.size < 2) return [];
  const list = [...byID.values()];
  for (const row of list) row.label = albumSourceName(albumSourceRecord(row.sourceID), row.sourceID);
  list.sort((a, b) => b.tracks - a.tracks || String(a.label).localeCompare(String(b.label), "zh"));
  return list;
}
function albumSourceLabel(sourceID) {
  if (!sourceID) return "";
  return albumSourceName(albumSourceRecord(sourceID), sourceID);
}
function albumPageFolder(tracks) {
  const usable = (Array.isArray(tracks) ? tracks : []).filter(t => t && t.source_id && t.rel_path);
  if (!usable.length) return null;
  const sourceID = usable[0].source_id;
  const dirs = [];
  for (const t of usable) {
    if (t.source_id !== sourceID) continue;
    const rel = String(t.rel_path || "").replace(/\\/g, "/");
    const cut = rel.lastIndexOf("/");
    dirs.push((cut >= 0 ? rel.slice(0, cut) : "").split("/").filter(Boolean));
  }
  let common = dirs.length ? dirs[0].slice() : [];
  for (let i = 1; i < dirs.length; i++) {
    let n = 0;
    while (n < common.length && n < dirs[i].length && common[n] === dirs[i][n]) n++;
    common = common.slice(0, n);
  }
  // rel_path 记在网盘的账号根上，而实时浏览与面包屑说的是「源内的路径」。不剥掉源根，
  // 专辑页跳过去看到的面包屑就成了 ★★母带… / apps / HibyMusic / MUSIC / ★★母带… 这种
  // 像叠了两层的目录——服务端虽然容得下两种口径，展示层仍要把源根去掉，让用户落在
  // 专辑真正所在的那个文件夹上。本地与 SMB 源没有 remote_path，逐段比对不成立即原样保留。
  const src = albumSourceRecord(sourceID);
  const root = String((src && (src.remote_path || src.root_path)) || "").replace(/\\/g, "/").split("/").filter(Boolean);
  if (root.length && root.every((seg, i) => common[i] === seg)) common = common.slice(root.length);
  return { sourceID, directory: common.join("/") };
}
function albumSourceName(source, fallback) {
  if (!source) return fallback || "";
  return String(source.share || "").trim() || String(source.target || "").trim() || String(source.host || "").trim() || fallback || "";
}
const ALBUM_SOURCES = { attempted: false, list: null };
function albumSourceRecord(id) {
  for (const list of [Array.isArray(S.mounts) ? S.mounts : [], Array.isArray(ALBUM_SOURCES.list) ? ALBUM_SOURCES.list : []]) {
    const found = list.find(m => m && m.id === id);
    if (found) return found;
  }
  return null;
}
function albumSourceLookup(id) {
  if (ALBUM_SOURCES.attempted) return null;
  ALBUM_SOURCES.attempted = true;
  let pending;
  try { pending = api("GET", "/mounts"); } catch (e) { return null; }
  return pending.then(list => {
    if (!Array.isArray(list)) return null;
    ALBUM_SOURCES.list = list; S.mounts = list;
    return list.find(m => m && m.id === id) || null;
  }).catch(() => null);
}
function albumFolderLive(source) { return !!(source && typeof lbLiveKind === "function" && lbLiveKind(source.kind)); }
function albumFolderFrames(sourceID, sourceLabel, directory, live) {
  const blank = () => live
    ? { category: "folders", offset: 0, page_size: lbPageSize("folders"), field: "path", sort: "name", direction: "asc", artist_mode: "album", q: "", source_id: sourceID, live: "1" }
    : { category: "folders", page: 1, page_size: lbPageSize("folders"), field: "path", sort: "name", direction: "asc", artist_mode: "album", q: "", source_id: sourceID, recursive: false };
  const frames = [
    { get label() { return lbT("libFolders"); }, query: { category: "folders", page: 1, page_size: lbPageSize("folders"), field: "path", sort: "name", direction: "asc", artist_mode: "album", q: "" } },
    { label: sourceLabel || sourceID, query: { ...blank(), directory: "" } }
  ];
  let current = "";
  for (const segment of String(directory || "").split("/").filter(Boolean)) {
    current = current ? current + "/" + segment : segment;
    frames.push({ label: segment, query: { ...blank(), directory: current } });
  }
  return frames;
}
function albumFolderAdoptSource(frames, sourceID, source) {
  let liveChanged = false;
  const name = albumSourceName(source, sourceID);
  for (const frame of frames) {
    const q = frame && frame.query;
    if (!q || q.category !== "folders" || q.source_id !== sourceID) continue;
    if (!q.directory) frame.label = name;
    if (albumFolderLive(source) && !q.live) {
      q.live = "1"; q.offset = 0;
      delete q.page; delete q.recursive;
      liveChanged = true;
    }
  }
  return liveChanged;
}
async function openAlbumPage(artist, album) {
  if (!album && !artist) return;
  // Album to album through 相似专辑 keeps the origin of the first album, otherwise
  // 返回 would bounce the user into the album they just left. The page layer already
  // on the stack carries that same origin, so the drill reuses it instead of
  // stacking a second history entry for every 相似专辑 hop.
  const here = navLocation();
  const drilled = albumPageOnScreen();
  if (!drilled) navPushPage(here);
  const from = drilled ? ALB.origin : here;
  albumPageReset();
  ALB.artist = artist || ""; ALB.album = album || ""; ALB.origin = from;
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); S.libTab = "albums";
  const state = lbState();
  state.frames = [{ get label() { return lbT("albums"); }, query: lbDefaultAlbumsQuery() }];
  if (S.view === "library") { if (typeof renderSidebarNav === "function") renderSidebarNav(); return refreshLibraryBrowser(); }
  setView("library");
}
function openAlbumPageFromKey(key) {
  let artist = "", album = "";
  try { const parts = JSON.parse(key); artist = parts[0] || ""; album = parts[1] || ""; } catch (e) { /* legacy key */ }
  if (!album) return;
  const g = albumByKey(key);
  if (g) artist = albumGroupArtist(g);
  return openAlbumPage(artist, album);
}
async function albumPageLoad() {
  const artist = ALB.artist, album = ALB.album, seq = ++ALB.seq;
  ALB.error = null; ALB.loaded = false; ALB.tracks = []; ALB.favorites.clear(); ALB.total = 0; ALB.hidden = 0;
  const active = () => ALB.artist === artist && ALB.album === album && seq === ALB.seq && S.view === "library" && S.libTab === "albums";
  const pageSize = 200;
  try {
    let page = 1, total = 0;
    const tracks = [], favorites = new Set();
    for (;;) {
      const q = new URLSearchParams({ category: "tracks", artist, album, artist_mode: "album", page: String(page), page_size: String(pageSize), field: "all", sort: "name", direction: "asc", q: "" });
      // The server hides timestamped duplicates from every count. This page can show
      // them on request, tagged as duplicates, because hiding them silently would
      // just move the confusion to a folder that still holds both files.
      if (ALB.copies) q.set("include_copies", "1");
      const r = await api("GET", "/library/browse?" + q);
      if (!active()) return;
      const items = (r && Array.isArray(r.items)) ? r.items : [];
      total = Number(r && r.total) || 0;
      ALB.hidden = Number(r && r.hidden_copies) || 0;
      for (const item of items) if (item.track) { tracks.push(item.track); if (item.favorite) favorites.add(item.track.id); }
      if (items.length < pageSize || page * pageSize >= total) break;
      page++;
    }
    const byID = new Map();
    for (const track of tracks) if (track.id && !byID.has(track.id)) byID.set(track.id, track);
    ALB.total = total;
    ALB.loaded = true;
    ALB.favorites = favorites;
    ALB.tracks = [...byID.values()]
      .sort((a, b) => (a.disc_number || 0) - (b.disc_number || 0) || (a.track_number || 0) - (b.track_number || 0) || String(a.title || "").localeCompare(String(b.title || ""), "zh"));
    LB.busy = false;
    if (typeof paintLibraryBrowserHeader === "function") paintLibraryBrowserHeader();
    if (typeof paintLibraryBrowserItems === "function") paintLibraryBrowserItems();
    // Rows are labelled by source, and the mount list may not be loaded yet: fetch
    // it once and repaint, so the split reads as two source names rather than two
    // opaque source ids.
    if (albumPageSources(ALB.tracks).length > 1) {
      const pending = albumSourceLookup((ALB.tracks.find(t => t && t.source_id) || {}).source_id || "");
      if (pending) pending.then(() => { if (active() && typeof paintLibraryBrowserItems === "function") paintLibraryBrowserItems(); });
    }
    const pages = $("#lb-pages"); if (pages) pages.innerHTML = "";
  } catch (e) {
    if (!active()) return;
    LB.busy = false; ALB.error = e;
    if (typeof paintLibraryBrowserItems === "function") paintLibraryBrowserItems();
  }
}
function albumPageMeta(tracks) {
  let year = 0, ms = 0; const genres = new Set(), composers = new Set(), artists = new Set();
  let codec = "", rate = 0, bits = 0, mqa = false, dsd = false, cue = false;
  for (const t of tracks) {
    if (t.year > year) year = t.year;
    ms += t.duration_ms || 0;
    genreNames(t.genre).forEach(g => genres.add(g));
    String(t.composer || "").split(";").forEach(c => { const v = c.trim(); if (v) composers.add(v); });
    const groupArtist = trackGroupArtist(t);
    if (groupArtist) artists.add(groupArtist);
    if (!codec && t.decodable) { codec = t.codec || ""; rate = t.rate || 0; bits = t.bits || 0; }
    if (t.mqa) mqa = true;
    if (t.codec === "dsd") dsd = true;
    if (t.cue_end) cue = true;
  }
  return { year, ms, genres: [...genres], composers: [...composers], albumArtists: [...artists], codec, rate, bits, mqa, dsd, cue };
}
/* One track row for every track list: the library browser and the album page
   share this markup so their rows stay visually identical. `extra` is the
   wide-screen column (album, artist or path); it collapses away on phones. */
function trackRow(t, index, o) {
  const opts = o || {};
  const on = opts.isSelected ? !!opts.isSelected(t) : false;
  const label = esc(opts.selectLabel || "");
  const check = t.decodable
    ? `<label class="check" title="${label}"><input type="checkbox" data-change="${esc(opts.selectEvent)}" data-id="${esc(t.id)}" aria-label="${label}" ${on ? "checked" : ""}><span class="box"></span></label>`
    : `<span class="lb-check-space"></span>`;
  const sourceName = opts.sourceOf ? String(opts.sourceOf(t) || "") : "";
  const badges = [
    t.mqa ? codecMark("mqa", "MQA") : "",
    t.codec === "dsd" ? codecMark("dsd", "DSD") : "",
    t.cue_end ? badge("CUE", "gold") : "",
    // On an album that spans two music sources each row says which one it came from;
    // a stamped duplicate says it is a duplicate, and why it is usually not counted.
    sourceName ? badge(sourceName, "muted") : "",
    opts.copyLabel && t.dup_of ? badge(opts.copyLabel, "warn", opts.copyTitle || "") : "",
    !t.decodable && opts.missingLabel ? badge(opts.missingLabel, "warn") : "",
  ].filter(Boolean).join(" ");
  const sub = [t.codec || "?", t.rate ? appFixed(t.rate / 1000, 1) + " kHz" : "", t.duration_ms ? fmtDur(t.duration_ms) : ""].filter(Boolean).join(" · ");
  const seq = opts.index == null ? index + 1 : opts.index;
  const act = opts.rowAct ? ` data-act="${esc(opts.rowAct)}" data-id="${esc(t.id)}"` : "";
  const favoriteLabel = opts.favoriteLabel || (typeof featT === "function" ? featT("favTrackMarked") : "");
  const favorite = opts.favorite ? `<span class="fav-mark fav-heart is-favorite" title="${esc(favoriteLabel)}" aria-label="${esc(favoriteLabel)}">${icon("heart", 13)}</span>` : "";
  const extra = opts.extra ? `<span class="q-extra txt-faint truncate" title="${esc(opts.extra)}">${esc(opts.extra)}</span>` : "";
  return `<div class="q-row${on ? " selected" : ""}${t.decodable ? "" : " is-missing"}"${act}>${check}<span class="q-idx mono">${esc(String(seq))}</span><span class="q-info"><span class="q-title truncate">${esc(t.title || opts.unknownTitle || "—")}${badges ? " " + badges : ""}${favorite ? " " + favorite : ""}</span><span class="q-sub txt-faint">${esc(sub)}</span></span>${extra}<span class="q-acts">${opts.actions || ""}</span></div>`;
}
// F4: the playlist detail page and the player queue paint a byte-identical title span,
// so that piece lives here once. The sub span differs on purpose: the queue appends a
// shuffle hint (extra), the playlist page appends nothing. The 曲目 candidate rows
// are NOT queue rows — a checkbox picker that keys off t.id and shows the codec instead
// of the flag badges — so they keep their own markup below.
function queueTrackTitle(t) {
  return `<span class="q-title truncate">${esc(t.title || t.track_id)}${t.mqa ? " " + badge("MQA", "gold") : ""}${t.codec === "dsd" ? " " + badge("DSD", "gold") : ""}${t.cue_end ? " " + badge("CUE", "gold") : ""}${t.missing ? " " + badge(appT("m348"), "warn") : ""}</span>`;
}
function queueTrackSub(t, extra) {
  return `<span class="q-sub txt-faint">${esc([t.artist, t.album].filter(Boolean).join(" · ") || "—")}${t.duration_ms ? " · " + fmtDur(t.duration_ms) : ""}${extra || ""}</span>`;
}
// One button carries both directions of the page selection. It only offers to clear once every
// playable track on the page is ticked, so a partial selection keeps the way to finish it instead
// of throwing the ticks away. The count is the decodable one: rows without a file have no checkbox
// and can never be part of a batch.
function albumSelToggle(dec, selected) {
  const all = dec > 0 && selected >= dec;
  return { all, label: typeof lbT === "function" ? lbT(all ? "tcClearSelection" : "libSelectPage") : (all ? "Clear" : "Select all") };
}
function paintAlbumSelection() {
  document.querySelectorAll('#lb-body .q-row[data-act="album-track-play"]').forEach(row => {
    const on = ALB.sel.has(row.dataset.id);
    row.classList.toggle("selected", on);
    const cb = row.querySelector('input[data-change="album-track-sel"]');
    if (cb) cb.checked = on;
  });
  const bar = $("#album-sel-bar"); if (!bar) return;
  const cnt = bar.querySelector(".b-cnt");
  if (cnt) cnt.textContent = typeof lbT === "function" ? lbT("libSelectedCount", { count: I18n.number(ALB.sel.size) }) : String(ALB.sel.size);
  const toggle = bar.querySelector('[data-act="album-sel-toggle"]');
  const state = albumSelToggle(ALB.tracks.filter(t => t.decodable).length, ALB.sel.size);
  if (toggle) {
    toggle.textContent = state.label;
    toggle.setAttribute("aria-pressed", state.all ? "true" : "false");
  }
  bar.querySelectorAll('[data-act="album-sel-push"], [data-act="album-sel-pl"]').forEach(b => { b.disabled = ALB.sel.size === 0; });
}
function albumPageHeader(el) {
  if (!el) return;
  el.innerHTML = `<div class="lb-crumbs"><button class="btn ghost xs" data-act="album-page-back">${icon("chevL", 12)} ${esc(appT("m064"))}</button></div>`;
}
function albumPageItems(el) {
  if (!el) return;
  if (ALB.error) {
    el.innerHTML = empty("alert", appT("m070") + ((ALB.error && ALB.error.message) || appT("m071")), `<button class="btn primary" data-act="album-page-retry">${icon("refresh", 15)} ${appH("m072")}</button>`, true);
    return;
  }
  if (!ALB.tracks.length) { el.innerHTML = ALB.loaded ? empty("disc", appT("m128"), "", true) : empty("refresh", appT("m149"), "", true); return; }
  const tracks = ALB.tracks, meta = albumPageMeta(tracks);
  // Two numbers, on purpose: `shownCopies` is what the expanded listing carries and
  // `counted` is the number every other view of the library shows, so opening the
  // duplicates never silently raises the album's own track count.
  const shownCopies = tracks.filter(t => t && t.dup_of).length;
  const counted = tracks.length - shownCopies;
  const countedMS = tracks.reduce((n, t) => n + (t && t.dup_of ? 0 : (t.duration_ms || 0)), 0);
  const sources = albumPageSources(tracks);
  const sourceLine = sources.length
    ? featT("libAlbumSourcesLead", { count: I18n.number(sources.length) }) + sources.map(s => featT("libAlbumSourceItem", { source: s.label, count: I18n.number(s.tracks) })).join(" · ")
    : "";
  const copiesNote = ALB.copies
    ? (shownCopies > 0 ? featT("libCopiesShown", { count: I18n.number(shownCopies) }) : "")
    : (ALB.hidden > 0 ? featT("libCopiesHidden", { count: I18n.number(ALB.hidden) }) : "");
  const copiesLine = (copiesNote || ALB.copies)
    ? `<div class="album-hero-meta">${copiesNote ? `<span class="txt-faint">${esc(copiesNote)}</span> ` : ""}<button class="btn ghost xs" data-act="album-copies-toggle">${esc(featT(ALB.copies ? "libCopiesHide" : "libCopiesShow"))}</button></div>`
    : "";
  const hash = (tracks.find(t => t.cover_hash) || {}).cover_hash || "";
  const dec = tracks.filter(t => t.decodable).length;
  const badges = [
    meta.mqa ? badge("MQA", "gold") : "",
    meta.dsd ? badge("DSD", "gold") : "",
    meta.cue ? badge("CUE", "gold") : "",
    meta.codec ? `<span class="tag-mono">${esc(String(meta.codec).toUpperCase())}${meta.rate ? " · " + appFixed(meta.rate / 1000, 1) + " kHz" : ""}${meta.bits ? " · " + meta.bits + " bit" : ""}</span>` : ""
  ].filter(Boolean).join(" ");
  const folder = albumPageFolder(tracks);
  const folderTitle = folder ? folder.directory : "";
  const cover = hash
    ? `<img class="album-hero-cover" src="${esc(coverURL(hash, 640))}" srcset="${esc(coverURL(hash, 384))} 384w, ${esc(coverURL(hash, 640))} 640w" sizes="220px" alt="${esc(ALB.album)}" loading="eager">`
    : `<div class="album-hero-cover album-hero-empty">${icon("disc", 64)}</div>`;
  const selCount = ALB.sel.size;
  const selToggle = albumSelToggle(dec, selCount);
  const rows = tracks.map((t, i) => trackRow(t, i, {
    index: t.track_number || i + 1,
    isSelected: x => ALB.sel.has(x.id),
    selectEvent: "album-track-sel",
    selectLabel: typeof lbT === "function" ? lbT("libSelectTrack") : "Select this track",
    missingLabel: appT("m835"),
    sourceOf: sources.length > 1 ? t => albumSourceLabel(t.source_id) : null,
    copyLabel: ALB.copies ? featT("libCopyBadge") : "",
    copyTitle: ALB.copies ? featT("libCopyTitle") : "",
    rowAct: "album-track-play",
    favorite: ALB.favorites.has(t.id),
    actions: `<button class="btn xs ghost" data-act="album-track-pl" data-id="${esc(t.id)}" title="${appH("m836")}">${icon("layers", 12)}<span class="btn-label">${esc(typeof lbT === "function" ? lbT("libAddPlaylistShort") : appT("m836"))}</span></button><button class="btn xs primary" data-act="track-play" data-id="${esc(t.id)}" ${t.decodable ? "" : "disabled"} title="${appH("m763")}">${icon("send", 12)}<span class="btn-label">${esc(typeof lbT === "function" ? lbT("libPush") : appT("m763"))}</span></button>`,
  })).join("");
  el.innerHTML = `
    <div class="album-hero">
      <button class="album-hero-cover-btn" data-act="album-cover-zoom" data-hash="${esc(hash)}" title="${esc(ALB.album)}">${cover}</button>
      <div class="album-hero-info">
        <div class="album-hero-kicker">ALBUM</div>
        <h1 class="album-hero-title">${esc(ALB.album || appT("m128"))}</h1>
        <button class="album-hero-artist" data-act="album-artist-open" data-name="${esc(ALB.artist)}">${esc(artistLabel(ALB.artist) || appT("m117"))}</button>
        <div class="album-hero-meta">${[meta.year > 0 ? String(meta.year) : "", meta.genres.slice(0, 4).join(" / "), appH("m151", { count: appN(counted) }), fmtDur(countedMS)].filter(Boolean).join(" · ")}</div>
        ${sourceLine ? `<div class="album-hero-meta">${esc(sourceLine)}</div>` : ""}
        ${copiesLine}
        <div class="album-hero-badges">${badges}</div>
        <div class="album-hero-actions">
          <button class="btn primary" data-act="album-page-push" ${dec ? "" : "disabled"}>${icon("send", 15)} ${appH("m839")}</button>
          <button class="btn ghost" data-act="album-open-folder" title="${esc(folderTitle)}">${icon("folder", 15)} ${appH("m966")}</button>
          <div class="spacer"></div>
          ${typeof favoriteAlbumButton === "function" ? favoriteAlbumButton(ALB.artist, ALB.album) : ""}
        </div>
      </div>
    </div>
    <div class="album-layout">
      <section class="card album-main">
        <div class="album-sel-bar" id="album-sel-bar">
          <span class="b-cnt">${esc(typeof lbT === "function" ? lbT("libSelectedCount", { count: I18n.number(selCount) }) : String(selCount))}</span>
          <div class="spacer"></div>
          <button class="btn ghost xs" data-act="album-sel-toggle" aria-pressed="${selToggle.all ? "true" : "false"}">${esc(selToggle.label)}</button>
          <button class="btn ghost xs" data-act="album-sel-invert">${esc(typeof lbT === "function" ? lbT("libSelectInvert") : "Invert selection")}</button>
          <button class="btn ghost xs" data-act="album-sel-pl" ${selCount ? "" : "disabled"}>${esc(typeof lbT === "function" ? lbT("libAddPlaylistShort") : appT("m836"))}</button>
          <button class="btn xs" data-act="album-sel-push" ${selCount ? "" : "disabled"}>${appH("m839")}</button>
        </div>
        <div class="lb-list q-list">${rows}</div>
      </section>
    </div>
    <section id="album-related" class="card album-related-section" hidden></section>`;
  loadAlbumRelated(ALB.artist, ALB.album);
}


const PLNEW = { ids: [] };
const PLPICK = { ids: [] };
async function openPlPicker(trackIDs) {
  PLPICK.ids = trackIDs;
  openModal(`${icon("layers", 18)} ${appH("m836")}`, `<div id="pp-body">${empty("refresh", appT("m149"), "", true)}</div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="pl-pick-new">${icon("plus", 15)} ${appH("m841")}</button>`, { narrow: true });
  try { const p = await api("GET", "/playlists"); S.playlists = Array.isArray(p) ? p : []; } catch (e) { /* keep cached */ }
  if (!$(".modal")) return;
  const el = $("#pp-body"); if (!el) return;
  el.innerHTML = `<div class="f-hint mb8">${appH("m842", { count: appN(PLPICK.ids.length) })}</div>` +
    (S.playlists.length
      ? `<div class="q-list">` + S.playlists.map(p => `
        <div class="q-row">
          <span class="q-idx mono">${icon("layers", 12)}</span>
          <span class="q-info"><span class="q-title truncate">${esc(p.name)}</span><span class="q-sub txt-faint">${appH("m151", { count: p.count })}</span></span>
          <span class="q-acts"><button class="btn xs primary" data-act="pl-pick" data-id="${esc(p.id)}">${icon("plus", 12)} ${appH("m843")}</button></span>
        </div>`).join("") + `</div>`
      : empty("layers", appT("m844"), "", true));
}
async function plPick(id) {
  try {
    await api("POST", `/playlists/${enc(id)}/items`, { track_ids: PLPICK.ids });
    toast(appT("m845", { count: appN(PLPICK.ids.length) }), "ok");
    closeModal();
    await syncPlaylists();
  } catch (e) { toast(e.message, "err"); }
}
function openPlNew(ids, reopenPlayerID) {
  PLNEW.ids = ids || [];
  PLNEW.reopen = reopenPlayerID || "";
  openModal(`${icon("layers", 18)} ${appH("m846")}`, `
    <div id="pln-err"></div>
    <div class="field"><label>${appH("m427")}</label><input id="pln-name" class="inp" maxlength="80" placeholder="${appH("m848")}"></div>
    ${PLNEW.ids.length ? `<div class="f-hint">${appH("m847", { count: appN(PLNEW.ids.length) })}</div>` : ""}`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="pl-new-submit">${icon("check", 15)} ${appH("m562")}</button>`, { narrow: true });
  const i = $("#pln-name"); if (i) i.focus();
}
async function plNewSubmit() {
  const name = val("pln-name").trim();
  const err = $("#pln-err");
  if (!name) { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${appH("m547")}</span></div>`; return; }
  try {
    const p = await api("POST", "/playlists", { name });
    if (PLNEW.ids.length) await api("POST", `/playlists/${enc(p.id)}/items`, { track_ids: PLNEW.ids });
    toast(appT("m850", { name: name, count: PLNEW.ids.length ? appT("m849", { count: appN(PLNEW.ids.length) }) : "" }), "ok");
    closeModal();
    await syncPlaylists();
    const re = PLNEW.reopen; PLNEW.reopen = "";
    if (re) openPlayer(re);
  } catch (e) { toast(e.message, "err"); }
}
async function syncPlaylists() {
  try { const p = await api("GET", "/playlists"); S.playlists = Array.isArray(p) ? p : []; } catch (e) { return; }
  if (typeof refreshSidebarPlaylists === "function") refreshSidebarPlaylists();
  if (S.view === "overview") { paintOverviewKpis(); paintOvPlaylists(); }
  else if (S.view === "library") { paintLibTabs(); if (S.libTab === "playlists") paintLibTab(); }
}

/* ================= PLAYLISTS ================= */
const PLD = { id: "", detail: null, seq: 0, origin: null };
function playlistPageActive() { return !!PLD.id; }
async function openPlaylistPage(id) {
  if (!id) return;
  const here = navLocation();
  const drilled = playlistPageActive();
  if (!drilled) navPushPage(here);
  PLD.id = id; PLD.detail = null; PLD.origin = drilled ? PLD.origin : here;
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); S.libTab = "playlists";
  if (S.view === "library") { if (typeof renderSidebarNav === "function") renderSidebarNav(); return refreshLibraryBrowser(); }
  setView("library");
}
function closePlaylistPage() {
  if (navPopPage()) return;
  const from = PLD.origin;
  PLD.id = ""; PLD.detail = null; PLD.origin = null;
  if (from) return detailRestore(from);
  if (S.view === "library") { if (typeof renderSidebarNav === "function") renderSidebarNav(); return refreshLibraryBrowser(); }
  setView("library");
}
async function playlistPageLoad() {
  const id = PLD.id, seq = ++PLD.seq;
  const active = () => PLD.id === id && seq === PLD.seq && S.view === "library" && S.libTab === "playlists";
  try {
    const d = await api("GET", `/playlists/${enc(id)}`);
    if (!active()) return;
    PLD.detail = d;
    LB.busy = false;
    if (typeof paintLibraryBrowserHeader === "function") { paintLibraryBrowserHeader(); paintLibraryBrowserItems(); }
    const pages = $("#lb-pages"); if (pages) pages.innerHTML = "";
  } catch (e) {
    if (!active()) return;
    LB.busy = false;
    const body = $("#lb-body");
    if (body) body.innerHTML = empty("alert", appT("m070") + ((e && e.message) || appT("m071")), `<button class="btn primary" data-act="pl-page-retry">${icon("refresh", 15)} ${appH("m072")}</button>`);
  }
}
function playlistPageHeader(el) {
  if (!el) return;
  const d = PLD.detail, items = (d && d.items) || [];
  el.innerHTML = `<div class="lb-crumbs"><button class="btn ghost xs" data-act="pl-page-back">${icon("chevL", 12)} ${esc(appT("plPageBack"))}</button></div>
    <div class="pl-page-head">
      <div class="pl-page-title"><div class="tp-title truncate" id="pl-page-name">${esc(d ? d.name : "…")}</div><div class="tp-meta" id="pl-page-meta">${d ? esc(appH("m855", { count: appN(items.length), time: ago(d.updated_at) })) : ""}</div></div>
      <div class="pl-page-acts">
        <button class="btn ghost sm" data-act="pl-page-add">${icon("plus", 14)} ${esc(appT("plPageAdd"))}</button>
        <button class="btn ghost sm" data-act="pl-rename" data-id="${esc(PLD.id)}">${icon("edit", 14)} ${appH("m856")}</button>
        <button class="btn danger sm" data-act="pl-delete" data-id="${esc(PLD.id)}">${icon("trash", 14)} ${appH("m531")}</button>
        <div class="spacer"></div>
        <button class="btn primary sm" data-act="pl-push" data-id="${esc(PLD.id)}" ${items.some(t => !t.missing) ? "" : "disabled"}>${icon("send", 15)} ${appH("m763")}</button>
      </div>
    </div>
    <div class="f-hint lb-note">${esc(appT("plPageAddHint"))}</div>`;
}
function playlistPageItems(el) {
  if (!el) return;
  const d = PLD.detail;
  if (!d) { el.innerHTML = empty("refresh", appT("m149"), "", true); return; }
  const items = d.items || [];
  const rows = items.map((t, i) => `
    <div class="q-row">
      <span class="q-idx mono">${i + 1}</span>
      <span class="q-info">
        ${queueTrackTitle(t)}
        ${queueTrackSub(t)}
      </span>
      <span class="q-acts">
        <button class="btn xs ghost" data-act="pl-item-send" data-i="${i}" title="${appH("m763")}" ${t.missing ? "disabled" : ""}>${icon("send", 12)}</button>
        <button class="btn xs ghost" data-act="pl-item-up" data-i="${i}" ${i === 0 ? "disabled" : ""} title="${appH("m852")}">${icon("arrowUp", 12)}</button>
        <button class="btn xs ghost" data-act="pl-item-down" data-i="${i}" ${i === items.length - 1 ? "disabled" : ""} title="${appH("m853")}">${icon("arrowDown", 12)}</button>
        <button class="btn xs ghost" data-act="pl-item-del" data-i="${i}" title="${appH("m516")}">${icon("x", 12)}</button>
      </span>
    </div>`).join("");
  el.innerHTML = items.length ? `<div class="q-list">${rows}</div>` : empty("music", appT("m854"), `<button class="btn xs ghost" data-act="pl-page-add">${esc(appT("plPageAdd"))}</button>`, true);
}
function playlistPageRepaint() {
  if (!playlistPageActive() || S.view !== "library") return;
  const header = $("#lb-header"), body = $("#lb-body");
  if (header) playlistPageHeader(header);
  if (body) playlistPageItems(body);
}
function plItemSend(i) {
  const items = (PLD.detail && PLD.detail.items) || [];
  const t = items[i];
  if (!t || t.missing) return;
  openPushPicker({ trackIDs: [t.track_id], track: { id: t.track_id, title: t.title, artist: t.artist, album: t.album, codec: t.codec, mqa: t.mqa, duration_ms: t.duration_ms }, label: PLD.detail.name });
}
async function plSaveItems(ids) {
  try {
    PLD.detail = await api("PUT", `/playlists/${enc(PLD.id)}/items`, { track_ids: ids });
    playlistPageRepaint();
    await syncPlaylists();
  } catch (e) { toast(e.message, "err"); }
}
function plItemMove(i, delta) {
  const items = (PLD.detail && PLD.detail.items) || [];
  const j = i + delta;
  if (j < 0 || j >= items.length) return;
  const ids = items.map(t => t.track_id);
  const tmp = ids[i]; ids[i] = ids[j]; ids[j] = tmp;
  plSaveItems(ids);
}
function plItemDel(i) {
  const ids = ((PLD.detail && PLD.detail.items) || []).map(t => t.track_id);
  if (i < 0 || i >= ids.length) return;
  ids.splice(i, 1);
  plSaveItems(ids);
}
function openPlRename(id) {
  const p = (PLD.detail && PLD.detail.id === id) ? PLD.detail : S.playlists.find(x => x.id === id);
  openModal(`${icon("edit", 18)} ${appH("m857")}`, `
    <div id="plr-err"></div>
    <div class="field"><label>${appH("m427")}</label><input id="plr-name" class="inp" maxlength="80" value="${esc(p ? p.name : "")}"></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="pl-rename-submit" data-id="${esc(id)}">${icon("check", 15)} ${appH("m858")}</button>`, { narrow: true });
  const i = $("#plr-name"); if (i) i.focus();
}
async function plRenameSubmit(id) {
  const name = val("plr-name").trim();
  const err = $("#plr-err");
  if (!name) { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${appH("m547")}</span></div>`; return; }
  try {
    await api("PATCH", `/playlists/${enc(id)}`, { name });
    toast(appT("m859"), "ok");
    closeModal();
    if (PLD.id === id && PLD.detail) { PLD.detail.name = name; playlistPageRepaint(); }
    await syncPlaylists();
    if (typeof renderSidebarNav === "function") renderSidebarNav(true);
  } catch (e) { toast(e.message, "err"); }
}
async function plDelete(id) {
  const p = (PLD.detail && PLD.detail.id === id) ? PLD.detail : S.playlists.find(x => x.id === id);
  const name = p ? p.name : shortId(id);
  const ok = await confirmDlg({ title: appT("m860"), message: appT("m861", { name: name }), okText: appT("m531") });
  if (!ok) return;
  try {
    await api("DELETE", `/playlists/${enc(id)}`);
    toast(appT("m862", { name: name }), "ok");
    if (PLD.id === id) closePlaylistPage();
    await syncPlaylists();
    if (typeof renderSidebarNav === "function") renderSidebarNav(true);
  } catch (e) { toast(e.message, "err"); }
}

async function playStop(deviceKey) {
  const key = String(deviceKey || ""), id = playbackNodeID(key), cut = key.indexOf("::");
  if (cut <= 0 || cut + 2 >= key.length) { toast(appT("m970"), "warn"); return; }
  try { await api("POST", `/nodes/${enc(id)}/stop?device_key=${enc(key)}`); toast(appT("m863"), "ok"); }
  catch (e) { toast(e.message, "err"); }
  await syncPlayUI();
}
async function playPause(deviceKey) {
  const target = requirePlaybackDevice(deviceKey); if (!target) { guidePlaybackDevice("play"); return; }
  const p = S.play[deviceKey] || {};
  try {
    if (p.playing) { await api("POST", `/nodes/${enc(target.id)}/pause?device_key=${enc(deviceKey)}`); toast(appT("m181"), "ok"); }
    else if (p.state === "paused") { await api("POST", `/nodes/${enc(target.id)}/resume?device_key=${enc(deviceKey)}`); toast(appT("m159"), "ok"); }
    else {
      const q = S.nodeQueue[deviceKey], tracks = (q && q.tracks) || [];
      if (!p.connected || !tracks.length) return;
      const pos = Math.max(0, Math.min(Number(q.position) || 0, tracks.length - 1));
      await api("POST", `/nodes/${enc(target.id)}/queue/jump?device_key=${enc(deviceKey)}`, { index: pos });
      toast(appT("m819"), "ok");
    }
  } catch (e) { toast(e.message, "err"); }
  await syncPlayUI();
}
async function syncPlayUI() {
  await refreshPlayerBar();
  if (PLY.deviceKey && $("#ply-body")) paintPlayerLive();
}
async function queueAfter(deviceKey) {
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try { S.nodeQueue[deviceKey] = await api("GET", `/nodes/${enc(target.id)}/queue?device_key=${enc(deviceKey)}`); } catch (e) { /* keep last */ }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await refreshPlayerBar();
}

/* ================= PLAYER CONSOLE ================= */
// The 单曲 tab no longer pulls the whole /tracks dump: it walks a paged
// browse window (ADD_PAGE_SIZE rows per page) that only fills when the panel
// is opened, plus a debounced server-side search. The window state lives on
// PLY.addWin so a re-open or a library change can invalidate it wholesale.
const ADD_PAGE_SIZE = 200;
function newAddWindow() { return { items: [], total: 0, loaded: false, busy: false, error: false, q: "", seq: 0 }; }
const PLY = { deviceKey: "", nodeId: "", dragging: false, volDrag: false, addOpen: false, addTab: "tracks", addBusy: false, addSel: new Set(), addWin: newAddWindow(), addTimer: 0, handoffOpen: false, handoffBusy: false, eqOpen: false, eq: null, eqSaveTimer: 0, eqBusy: false, qRange: { from: 0, to: 0 }, qRowH: 0, qCur: "", qData: null, qRaf: 0, qHtml: "", fx: null };
// Rolling waterfall spectrum for the player console backdrop, driven by the live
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
  if (PLY.fx) plyFxApplyStyle(PLY.fx, next);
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
  // die with PLY.fx, which drops the whole graph for the collector.
  stopPoll("ply:fx");
  const fx = PLY.fx;
  if (!fx) return;
  PLY.fx = null;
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
  const cv = target || $("#ply-fx");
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
    if (PLY.fx !== fx) return;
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
  PLY.fx = fx;
  plyFxResize(fx);
  if (typeof ResizeObserver === "function") {
    try {
      fx.resizeObs = new ResizeObserver(() => { if (PLY.fx === fx) plyFxResize(fx); });
      fx.resizeObs.observe(cv);
    } catch (e) { fx.resizeObs = null; }
  }
  if (!fx.resizeObs && typeof window !== "undefined" && typeof window.addEventListener === "function") {
    fx.onResize = () => { if (PLY.fx === fx) plyFxResize(fx); };
    window.addEventListener("resize", fx.onResize);
  }
  plyFxPlay(fx);
  return fx;
}
function plyFxPollStart() {
  stopPoll("ply:fx");
  if (!PLY.fx || !PLY.deviceKey) return;
  poll("ply:fx", refreshPlayerSpectrum, PLY_FX_POLL_MS, true);
}
async function refreshPlayerSpectrum() {
  const fx = PLY.fx, deviceKey = PLY.deviceKey;
  if (!fx || !deviceKey || !$("#ply-body")) return;
  const connected = deviceKey === PB.deviceKey && playerBarConnected();
  const p = S.play[deviceKey] || {};
  if (!connected || !p.playing) {
    if (PLY.fx === fx && PLY.deviceKey === deviceKey) plyFxMarkIdle(fx, connected && p.state === "paused");
    return;
  }
  const id = PLY.nodeId || playbackNodeID(deviceKey);
  const res = await api("GET", `/nodes/${enc(id)}/spectrum?device_key=${enc(deviceKey)}`).catch(() => null);
  if (PLY.fx !== fx || PLY.deviceKey !== deviceKey || !$("#ply-body")) return;
  if (!res || res.active === false) { plyFxClearSpectrum(fx); return; }
  plyFxApplySpectrum(fx, res);
}
async function openPlayer(deviceKey) {
  PLY.dragging = false; PLY.volDrag = false; PLY.addOpen = false; PLY.addTab = "tracks"; PLY.addBusy = false; PLY.addSel = new Set(); PLY.handoffOpen = false; PLY.handoffBusy = false;
  clearTimeout(PLY.addTimer); PLY.addWin = newAddWindow();
  PLY.qRange = { from: 0, to: 0 }; PLY.qRowH = 0; PLY.qCur = ""; PLY.qData = null;
  openModal(`${icon("sliders", 18)} ${appH("m864")}`, `<div id="ply-body" class="ply-body">${empty("refresh", appT("m865"), "", true)}</div>`, "", {
    fullscreen: true,
    onClose: () => { plyFxStop(); if (PLY.deviceKey === deviceKey) { PLY.deviceKey = ""; PLY.nodeId = ""; } }
  });
  PLY.deviceKey = deviceKey; PLY.nodeId = playbackNodeID(deviceKey); PLY.eq = null;
  const root = $("#ply-body");
  await selectPlayerBar(deviceKey);
  if (!S.playlists.length) await loadAddPlaylists();
  if ($("#ply-body") !== root || PLY.deviceKey !== deviceKey) return;
  root.innerHTML = playerShell();
  plyFxStart();
  plyFxPollStart();
  PLY.qHtml = "";
  const queueHost = $("#ply-qlist");
  if (queueHost && typeof queueHost.addEventListener === "function") {
    queueHost.addEventListener("scroll", () => {
      if (PLY.deviceKey !== deviceKey) return;
      const repaint = () => {
        PLY.qRaf = 0;
        if (PLY.deviceKey !== deviceKey || !PLY.qData || !$("#ply-qlist")) return;
        paintQueueViewport(queueHost, deviceKey, PLY.qData.q, PLY.qData.connected, false, true);
      };
      if (typeof requestAnimationFrame === "function" && !PLY.qRaf) PLY.qRaf = requestAnimationFrame(repaint);
      else if (!PLY.qRaf) repaint();
    }, { passive: true });
  }
  paintPlayerLive();
  if (PLY.eqOpen) loadPlayerEQ();
}
function playerShell() {
  const deviceKey = PLY.deviceKey, id = PLY.nodeId;
  return `<div class="ply">
    <canvas id="ply-fx" class="ply-fx" aria-hidden="true"></canvas>
    <div class="ply-main">
    <section class="ply-now" aria-label="${appH("m864")}">
      <div id="ply-cover" class="ply-cover"></div>
      <div class="ply-meta">
        <div class="ply-heading">
          <div class="ply-heading-text">
            <div class="ply-title" id="ply-title">—</div>
            <div class="ply-artist truncate" id="ply-artist"></div>
          </div>
          <div class="ply-fav">${typeof favoritePlayerShell === "function" ? favoritePlayerShell("ply") : ""}</div>
        </div>
        <div class="ply-album" id="ply-album"></div>
        <div class="ply-tags" id="ply-tags"></div>
        <div class="ply-badges" id="ply-badges" role="status"></div>
        <div id="ply-buffer"></div>
      </div>
    </section>
    <section class="ply-queue-col" aria-label="${appH("m869")}">
    <div class="sec-head">
      <div class="sec-title">${icon("layers", 16)} ${appH("m869")} <span class="txt-faint" id="ply-qcnt"></span></div>
      <div class="spacer"></div>
      <button class="btn xs ghost ${PLY.addOpen ? "active" : ""}" id="ply-add-toggle" data-act="ply-add-toggle" aria-controls="ply-add" aria-expanded="${PLY.addOpen}">${icon(PLY.addOpen ? "minus" : "plus", 12)} ${appH("m870")}</button>
      <button class="btn xs ghost" id="ply-handoff-toggle" data-act="ply-handoff-toggle" aria-controls="ply-handoff" aria-expanded="false">${icon("send", 12)} ${appH("plyHandoff")}</button>
      <button class="btn xs ghost" id="ply-save" data-act="ply-save">${icon("layers", 12)} ${appH("m871")}</button>
      <button class="btn xs ghost" id="ply-clear" data-act="ply-clear" data-id="${esc(deviceKey)}" title="${appH("plyClearTitle")}" aria-label="${appH("plyClearTitle")}">${icon("trash", 12)} ${appH("m872")}</button>
    </div>
    <div id="ply-handoff" class="ply-handoff hidden"></div>
    <div id="ply-add" class="ply-add ${PLY.addOpen ? "" : "hidden"}">
      <div class="ply-add-tabs" role="tablist">
        <button type="button" id="ply-add-tab-tracks" class="btn xs ghost ${PLY.addTab === "tracks" ? "active" : ""}" data-act="ply-add-tab" data-tab="tracks" role="tab" aria-selected="${PLY.addTab === "tracks"}">${appH("plyAddTracksTab")}</button>
        <button type="button" id="ply-add-tab-playlists" class="btn xs ghost ${PLY.addTab === "playlists" ? "active" : ""}" data-act="ply-add-tab" data-tab="playlists" role="tab" aria-selected="${PLY.addTab === "playlists"}">${appH("plyAddPlaylistsTab")}</button>
      </div>
      <div id="ply-add-tracks" class="ply-add-source ${PLY.addTab === "tracks" ? "" : "hidden"}">
        <input id="ply-add-search" class="inp" data-voice placeholder="${appH("m873")}" value="" autocomplete="off">
        <div class="ply-add-list" id="ply-add-list"></div>
        <div class="acts mt8"><span class="f-hint" id="ply-add-cnt"></span><div class="spacer"></div><button class="btn primary sm" id="ply-add-go" data-act="ply-add-go" disabled>${icon("plus", 14)} ${appH("m811")}</button></div>
      </div>
      <div id="ply-add-playlists" class="ply-add-source ${PLY.addTab === "playlists" ? "" : "hidden"}"></div>
    </div>
    <div id="ply-qlist" class="ply-queue"></div>
    </section>
    </div>
    <div class="ply-dock">
      <div class="ply-dock-row">
        <div class="ply-transport">
          <button class="btn" id="ply-prev" data-act="queue-prev" data-id="${esc(deviceKey)}" title="${appH("m158")}">${icon("chevL", 18)}</button>
          <button class="btn primary ply-big" id="ply-pp" data-act="play-pause" data-id="${esc(deviceKey)}" title="${appH("m868")}">${icon("play", 20)}</button>
          <button class="btn" id="ply-next" data-act="queue-next" data-id="${esc(deviceKey)}" title="${appH("m160")}">${icon("chevR", 18)}</button>
          <button class="btn danger" id="ply-stop" data-act="play-stop" data-id="${esc(deviceKey)}" title="${appH("m390")}">${icon("stop", 16)}</button>
        </div>
        <div class="ply-seek">
          <span class="ply-time mono" id="ply-el">00:00</span>
          <input type="range" id="ply-seek" min="0" max="0" step="500" value="0" data-change="ply-seek" disabled>
          <span class="ply-time mono" id="ply-total">00:00</span>
        </div>
        <div class="ply-controls">
          <div class="ply-src">${devicePopoverHtml("ply")}</div>
          <div class="ply-aux">
            ${volumePopoverHtml("ply")}
            <button class="pb-eq-btn" id="ply-eq-toggle" data-act="ply-eq-toggle" aria-expanded="false" aria-pressed="false" title="${appH("eqTitle")}" aria-label="${appH("eqTitle")}">${icon("sliders", 15)}</button>
            ${pbModeShell("ply")}
            ${sleepPopoverHtml("ply", deviceKey)}
          </div>
        </div>
      </div>
      <div id="ply-eq" class="ply-eq hidden"></div>
    </div>
  </div>`;
}

const EQ_FREQ = ["25", "40", "63", "100", "160", "250", "400", "630", "1k", "1.6k", "2.5k", "4k", "6.3k", "10k", "16k", "20k"];
const EQ_PRESET_KEYS = {
  flat: "eqPresetFlat", bass: "eqPresetBass", vocal: "eqPresetVocal", classical: "eqPresetClassical",
  rock: "eqPresetRock", pop: "eqPresetPop", jazz: "eqPresetJazz", country: "eqPresetCountry",
  electronic: "eqPresetElectronic", loudness: "eqPresetLoudness", headphone: "eqPresetHeadphone"
};
function eqPresetName(p) {
  if (p && !p.user && EQ_PRESET_KEYS[p.id]) return appT(EQ_PRESET_KEYS[p.id]);
  return (I18n.locale === "en" ? p.name_en : p.name_zh) || p.name_zh || p.name_en || p.id;
}
// 曲线写入走 adminScope 接口：只有播放授权的会话也能打开这个面板，但每拖一格滑杆都会
// 换来一个 401。所以按会话收成只读，写入入口（预设区）干脆不渲染。
function eqCanManage() {
  const session = typeof SETTINGS !== "undefined" ? SETTINGS.session : null;
  if (session) return session.authenticated === true;
  return tcManage();
}
// 预设下拉里只有名字，看不出曲线差在哪，列表补一行摘要。
function eqCurveLabel(p) {
  if (p.mode === "peq") return appT("eqCurvePeq", { count: appN((p.peq || []).length) });
  const gains = (p.bands || []).map(Number).filter(x => Number.isFinite(x) && x !== 0);
  if (!gains.length) return appT("eqCurveFlat");
  const peak = gains.reduce((a, b) => Math.abs(b) > Math.abs(a) ? b : a, 0);
  return appT("eqCurveBands", { count: appN(gains.length), peak: appFixed(peak, 1) });
}
/* ---- composite response curve ---- */
// 曲线是终端实际滤波链的投影：频点、Q、前置增益都对齐服务端 internal/dsp/dsp.go 的口径
// （graphic 是 16 段 RBJ peaking、bandQ=2.1；peq 是至多 8 段 peaking/lowshelf/highshelf；
// preamp 线性乘算）。串联滤波器在 dB 域直接相加，所以不需要新接口，也不会出现「控制台画的」
// 和「耳朵听到的」两套曲线。
const EQ_HZ = [25, 40, 63, 100, 160, 250, 400, 630, 1000, 1600, 2500, 4000, 6300, 10000, 16000, 20000];
const EQ_BAND_Q = 2.1;            // 与 dsp.go bandQ 对齐，服务端改 Q 时这里要同步
const EQ_CURVE_HZ = [20, 20000];  // 横轴端点：最外侧两根杆两侧留出可读的余量
const EQ_CURVE_DB = 15;           // 图形档纵轴半程：杆量程 ±12 之外再给 preamp 留余量
const EQ_PEQ_DB = 24;             // 参量档纵轴半程：与服务端 gain 的合法上限一致
const EQ_PEQ_FREQ = [20, 20000];   // 拖点的频率界限，与数字表单的 min/max 同口径
const EQ_PEQ_GAIN = 24, EQ_PEQ_Q = [0.1, 10];
const EQ_CURVE_POINTS = 161;      // 对数等距采样点
const EQ_CURVE_LOG_LO = Math.log(EQ_CURVE_HZ[0]), EQ_CURVE_LOG_SPAN = Math.log(EQ_CURVE_HZ[1]) - Math.log(EQ_CURVE_HZ[0]);
// 频率↔像素只有一个映射，曲线、刻度、拖点命中才不会互相错位。
function eqCurveX(f, w) { return (Math.log(f) - EQ_CURVE_LOG_LO) / EQ_CURVE_LOG_SPAN * w; }
function eqCurveHz(x, w) { return Math.exp(EQ_CURVE_LOG_LO + EQ_CURVE_LOG_SPAN * (w > 0 ? x / w : 0)); }
function eqCurveSpan() { return PLY.eq && PLY.eq.cfg.mode === "peq" ? EQ_PEQ_DB : EQ_CURVE_DB; }
// dB 刻度只取 6 的整倍数，端点不外溢：±15 画到 ±12，±24 画到 ±24。
function eqGridDb(span) { const m = Math.floor(span / 6) * 6, out = []; for (let d = -m; d <= m; d += 6) out.push(d); return out; }
// |H(e^jw)|² 展开成 A + B·cos w + C·cos 2w，避免逐点建复数对象。
function eqBiquadDb(b0, b1, b2, a1, a2, w) {
  const c = Math.cos(w), c2 = Math.cos(2 * w);
  const num = b0 * b0 + b1 * b1 + b2 * b2 + 2 * (b0 * b1 + b1 * b2) * c + 2 * b0 * b2 * c2;
  const den = 1 + a1 * a1 + a2 * a2 + 2 * (a1 + a1 * a2) * c + 2 * a2 * c2;
  return 10 * Math.log10(Math.max(num, 1e-12) / Math.max(den, 1e-12));
}
// 单段 peaking 的系数 [b0,b1,b2,a1,a2]，与 dsp.go peaking() 同式：0 dB 或中心频点超过
// 奈奎斯特返回 null，表示这一段就是直通。
function eqPeakingCoeffs(gain, f0, rate, q) {
  if (!gain || !(f0 > 0) || f0 >= rate / 2) return null;
  const A = Math.pow(10, gain / 40);
  const w0 = 2 * Math.PI * f0 / rate;
  const alpha = Math.sin(w0) / (2 * (q || EQ_BAND_Q)), cw = Math.cos(w0), a0 = 1 + alpha / A;
  return [(1 + alpha * A) / a0, (-2 * cw) / a0, (1 - alpha * A) / a0, (-2 * cw) / a0, (1 - alpha / A) / a0];
}
// 低/高架系数同 dsp.go shelf()：sq=2√A 与 alpha 的写法照搬，保证画的是同一条链。
function eqShelfCoeffs(gain, f0, rate, q, high) {
  if (!gain || !(f0 > 0) || f0 >= rate / 2) return null;
  const A = Math.pow(10, gain / 40);
  const w0 = 2 * Math.PI * f0 / rate, cw = Math.cos(w0);
  const sq = 2 * Math.sqrt(A);
  const alpha = Math.sin(w0) / 2 * Math.sqrt(Math.max(0, (A + 1 / A) * (1 / (q || 0.707) - 1) + 2));
  let b0, b1, b2, a0, a1, a2;
  if (high) {
    b0 = A * ((A + 1) + (A - 1) * cw + sq * alpha);
    b1 = -2 * A * ((A - 1) + (A + 1) * cw);
    b2 = A * ((A + 1) + (A - 1) * cw - sq * alpha);
    a0 = (A + 1) - (A - 1) * cw + sq * alpha;
    a1 = 2 * ((A - 1) - (A + 1) * cw);
    a2 = (A + 1) - (A - 1) * cw - sq * alpha;
  } else {
    b0 = A * ((A + 1) - (A - 1) * cw + sq * alpha);
    b1 = 2 * A * ((A - 1) - (A + 1) * cw);
    b2 = A * ((A + 1) - (A - 1) * cw - sq * alpha);
    a0 = (A + 1) + (A - 1) * cw + sq * alpha;
    a1 = -2 * ((A - 1) + (A + 1) * cw);
    a2 = (A + 1) + (A - 1) * cw - sq * alpha;
  }
  return [b0 / a0, b1 / a0, b2 / a0, a1 / a0, a2 / a0];
}
// 一段 PEQ 的系数，按 type 分派，与 dsp.go design() 的 switch 一致。
function eqPeqCoeffs(band, rate) {
  const q = Math.min(Math.max(Number(band.q) || 1, EQ_PEQ_Q[0]), EQ_PEQ_Q[1]);
  if (band.type === "lowshelf") return eqShelfCoeffs(Number(band.gain) || 0, Number(band.freq) || 0, rate, q, false);
  if (band.type === "highshelf") return eqShelfCoeffs(Number(band.gain) || 0, Number(band.freq) || 0, rate, q, true);
  return eqPeakingCoeffs(Number(band.gain) || 0, Number(band.freq) || 0, rate, q);
}
// 单段在某频率上的增益（dB），只用于探针与测试；整条曲线走 eqFold。
function eqPeakingDb(gain, f0, rate, f, q) {
  const c = eqPeakingCoeffs(gain, f0, rate, q);
  return c ? eqBiquadDb(c[0], c[1], c[2], c[3], c[4], 2 * Math.PI * f / rate) : 0;
}
function eqShelfDb(gain, f0, rate, f, q, high) {
  const c = eqShelfCoeffs(gain, f0, rate, q, high);
  return c ? eqBiquadDb(c[0], c[1], c[2], c[3], c[4], 2 * Math.PI * f / rate) : 0;
}
function eqBandDb(band, rate, f) {
  const c = eqPeqCoeffs(band, rate);
  return c ? eqBiquadDb(c[0], c[1], c[2], c[3], c[4], 2 * Math.PI * f / rate) : 0;
}
// 采样率跟着当前播放流；曲线只到 20kHz，44.1k 与 48k 的差异在像素以下。
function eqCurveRate() {
  const r = Number((S.play && S.play[PLY.deviceKey] || {}).rate);
  return Number.isFinite(r) && r >= 8000 ? r : 48000;
}
// 系数在采样点循环外算一次，循环里只剩 cos 与乘加：一次重绘约 161×8 次评估。
function eqFold(coeffs, preamp, rate) {
  const out = new Array(EQ_CURVE_POINTS);
  const base = Number(preamp) || 0;
  for (let p = 0; p < EQ_CURVE_POINTS; p++) {
    const w = 2 * Math.PI * Math.exp(EQ_CURVE_LOG_LO + EQ_CURVE_LOG_SPAN * p / (EQ_CURVE_POINTS - 1)) / rate;
    let db = base;
    for (const c of coeffs) db += eqBiquadDb(c[0], c[1], c[2], c[3], c[4], w);
    out[p] = db;
  }
  return out;
}
function eqGraphicCurve(gains, preamp, rate) {
  const coeffs = [];
  (gains || []).forEach((g, i) => { const c = eqPeakingCoeffs(Number(g) || 0, EQ_HZ[i], rate); if (c) coeffs.push(c); });
  return eqFold(coeffs, preamp, rate);
}
function eqPeqCurve(bands, preamp, rate) {
  const coeffs = [];
  for (const b of bands || []) { const c = eqPeqCoeffs(b, rate); if (c) coeffs.push(c); }
  return eqFold(coeffs, preamp, rate);
}
function eqCurveSource() {
  const cfg = PLY.eq && PLY.eq.cfg;
  if (!cfg) return null;
  return cfg.mode === "peq"
    ? eqPeqCurve(cfg.peq, cfg.preamp, eqCurveRate())
    : eqGraphicCurve(cfg.bands, cfg.preamp, eqCurveRate());
}
function eqCurveColor(cv, name, fallback) {
  try {
    const styles = typeof getComputedStyle === "function" ? getComputedStyle(cv) : null;
    return String(styles && styles.getPropertyValue(name) || "").trim() || fallback;
  } catch (e) { return fallback; }
}
function eqCurveHtml() {
  const eq = PLY.eq; if (!eq) return "";
  const peq = eq.cfg.mode === "peq";
  const hint = peq ? (eqCanManage() && !PLY.eqBusy ? "eqCurveHintPeq" : "eqCurveHintPeqView") : "eqCurveHint";
  // peq 类同时是"可拖"开关：只读会话保留 crosshair 光标，也不吃掉手指的纵向滚动。
  const drag = peq && eqCanManage() && !PLY.eqBusy;
  // 画布挂 data-act：点击走既有的事件分发，窄屏时容器自己横向滚动。
  return `<div class="eq-curve-head"><span class="f-hint">${appH(hint)}</span><span class="mono" id="ply-eq-curve-peak"></span></div>
    <div class="eq-curve-wrap"><canvas id="ply-eq-curve" class="eq-curve${drag ? " peq" : ""}" data-act="ply-eq-curve" role="img" aria-label="${appH(peq ? "eqCurveAriaPeq" : "eqCurveAria")}"></canvas></div>`;
}
// 画布几何只有一处定义：绘制、命中、拖拽都从它算，曲线和圆点不会错位。
// 同一套映射也喂给预设缩略图，卡片上的小曲线和大曲线是同一个口径。
function eqGeomBox(w, h, span, top, bottom) {
  const plotH = Math.max(10, bottom - top);
  return {
    w, h, span, top, bottom, plotH,
    x: f => eqCurveX(Math.min(Math.max(f, EQ_CURVE_HZ[0]), EQ_CURVE_HZ[1]), w),
    hz: x => eqCurveHz(Math.max(0, Math.min(w, x)), w),
    y: db => top + plotH * (1 - (Math.max(-span, Math.min(span, db)) + span) / (2 * span)),
    db: y => 2 * span * (1 - (Math.max(top, Math.min(bottom, y)) - top) / plotH) - span
  };
}
// 采样点在对数轴上等距，第 p 个点是哪一个 Hz 只有一处算法。
function eqCurveFreq(p, total) { return Math.exp(EQ_CURVE_LOG_LO + EQ_CURVE_LOG_SPAN * p / (total - 1)); }
// 描一条曲线：只走 lineTo，填充与描边由调用方决定。
function eqTraceCurve(ctx, curve, geom) {
  ctx.beginPath();
  for (let p = 0; p < curve.length; p++) {
    const x = geom.x(eqCurveFreq(p, curve.length)), y = geom.y(curve[p]);
    if (p === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
  }
}
function eqBoxSize(cv) {
  let rect = null;
  try { rect = cv.getBoundingClientRect(); } catch (e) {}
  return { rect, w: Math.round(Number(rect && rect.width) || 0), h: Math.round(Number(rect && rect.height) || 0) };
}
function eqCurveGeom(cv) {
  const box = eqBoxSize(cv);
  if (!box.w || !box.h) return null;
  const geom = eqGeomBox(box.w, box.h, eqCurveSpan(), 12, box.h - 14);
  geom.rect = box.rect;
  return geom;
}
// 峰值读数先算，画不出 canvas 的环境（终端本地控制台的降级路径）也有数字可读。
function paintEqReadout(curve) {
  const el = $("#ply-eq-curve-peak"); if (!el) return;
  if (!curve) { el.textContent = ""; return; }
  const peak = curve.reduce((a, b) => Math.abs(b) > Math.abs(a) ? b : a, 0);
  el.textContent = appT("eqCurvePeak", { db: appFixed(peak, 1) });
}
// 每次重绘都从头画：canvas 随面板 innerHTML 一起重建，没有增量状态需要维护。
function paintEqCurve() {
  const curve = eqCurveSource();
  paintEqReadout(curve);
  const cv = $("#ply-eq-curve");
  if (!cv || !curve || typeof cv.getContext !== "function") return;
  const geom = eqCurveGeom(cv);
  if (!geom) return; // 面板折叠或尚未布局，下一次重绘再画。
  let ctx = null;
  try { ctx = cv.getContext("2d"); } catch (e) { return; }
  if (!ctx) return;
  const dpr = Math.min(Math.max(1, Number(window.devicePixelRatio) || 1), 2);
  if (cv.width !== Math.round(geom.w * dpr) || cv.height !== Math.round(geom.h * dpr)) {
    cv.width = Math.round(geom.w * dpr); cv.height = Math.round(geom.h * dpr);
  }
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, geom.w, geom.h);
  const cfg = PLY.eq.cfg, peq = cfg.mode === "peq", w = geom.w, h = geom.h, yAt = geom.y;
  const line = eqCurveColor(cv, "--line", "#2a3444");
  const faint = eqCurveColor(cv, "--faint", "#5f6f85");
  const muted = eqCurveColor(cv, "--muted", "#94a3b8");
  const amber = eqCurveColor(cv, "--amber", "#f6a821");
  const cyan = eqCurveColor(cv, "--cyan", "#34d3eb");
  const pad = 6;
  ctx.lineWidth = 1;
  ctx.font = "9px ui-monospace, SFMono-Regular, Menlo, monospace";
  ctx.textBaseline = "middle";
  // dB 网格：0 线最亮，其余按刻度淡出，让「抬了多少」一眼读得出。
  for (const db of eqGridDb(geom.span)) {
    const y = Math.round(yAt(db)) + .5;
    ctx.strokeStyle = db === 0 ? line : plyFxRgba(line, .55);
    ctx.beginPath(); ctx.moveTo(pad, y); ctx.lineTo(w - pad, y); ctx.stroke();
    if (db === 0) continue;
    ctx.fillStyle = faint;
    ctx.textAlign = "left";
    ctx.fillText((db > 0 ? "+" : "") + db, pad, y);
  }
  // 频率刻度只标整数档，16 根杆下方已经有很密的标签。
  ctx.textAlign = "center";
  for (const f of [25, 100, 400, 1000, 4000, 10000, 20000]) {
    const x = Math.round(geom.x(f)) + .5;
    if (x < 6 || x > w - 6) continue;
    ctx.strokeStyle = plyFxRgba(line, .45);
    ctx.beginPath(); ctx.moveTo(x, geom.top); ctx.lineTo(x, geom.bottom); ctx.stroke();
    ctx.fillStyle = faint;
    ctx.fillText(f >= 1000 ? f / 1000 + "k" : String(f), x, h - 7);
  }
  // A/B 的另一档画成虚线垫在下面：切档前就看得见"切回去会变成什么样"。
  const ref = eqABReference(curve, cfg);
  if (ref) {
    eqTraceCurve(ctx, ref.curve, geom);
    ctx.setLineDash([4, 3]);
    ctx.strokeStyle = plyFxRgba(cyan, .75);
    ctx.lineWidth = 1.5;
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.fillStyle = cyan;
    ctx.textAlign = "right";
    ctx.fillText(ref.slot, w - pad, geom.top - 4);
  }
  const flat = curve.every(db => Math.abs(db) < 0.05);
  eqTraceCurve(ctx, curve, geom);
  ctx.strokeStyle = flat ? plyFxRgba(muted, .8) : amber;
  ctx.lineWidth = flat ? 1.5 : 2;
  ctx.stroke();
  if (!flat) {
    // 填充只做体量提示：闭合到 0 dB 线，boost 与 cut 一眼分得开。
    ctx.lineTo(w, yAt(0)); ctx.lineTo(0, yAt(0)); ctx.closePath();
    ctx.fillStyle = plyFxRgba(amber, .1);
    ctx.fill();
  }
  if (peq) { paintEqHandles(ctx, geom, cfg, cyan, amber, faint); return; }
  // 杆位圆点：把对数轴上的曲线和下方等分的 16 根杆对上。
  for (let i = 0; i < EQ_HZ.length; i++) {
    const g = Number(cfg.bands && cfg.bands[i]) || 0;
    const x = geom.x(EQ_HZ[i]);
    if (x < 2 || x > w - 2) continue;
    ctx.beginPath();
    ctx.arc(x, yAt(g), Math.abs(g) > 0.05 ? 3 : 1.8, 0, Math.PI * 2);
    ctx.fillStyle = Math.abs(g) > 0.05 ? amber : plyFxRgba(faint, .8);
    ctx.fill();
  }
}
// 参量档的可拖点：外圈随 Q 变宽窄，拖拽中的点高亮并带一行读数。
function paintEqHandles(ctx, geom, cfg, cyan, amber, faint) {
  const bands = cfg.peq || [];
  ctx.lineWidth = 1.5;
  for (let i = 0; i < bands.length; i++) {
    const b = bands[i], x = geom.x(Number(b.freq) || 0), y = geom.y(Number(b.gain) || 0);
    const q = Math.min(Math.max(Number(b.q) || 1, EQ_PEQ_Q[0]), EQ_PEQ_Q[1]);
    const active = (EQ_DRAG.on && EQ_DRAG.i === i) || EQ_DRAG.pick === i;
    ctx.beginPath();
    ctx.arc(x, y, 5 + Math.min(9, 11 / q), 0, Math.PI * 2);
    ctx.strokeStyle = active ? cyan : plyFxRgba(cyan, .4);
    ctx.stroke();
    ctx.beginPath();
    ctx.arc(x, y, active ? 5.5 : 4.5, 0, Math.PI * 2);
    ctx.fillStyle = Math.abs(Number(b.gain) || 0) > 0.05 ? amber : plyFxRgba(faint, .9);
    ctx.fill();
  }
  const tip = bands[EQ_DRAG.on ? EQ_DRAG.i : EQ_DRAG.pick];
  if (!tip) return;
  ctx.textAlign = "center";
  ctx.fillStyle = cyan;
  ctx.fillText(`${appN(Math.round(Number(tip.freq) || 0))} Hz · ${appFixed(Number(tip.gain) || 0, 1)} dB · Q ${appFixed(Number(tip.q) || 1, 1)}`,
    Math.min(Math.max(geom.x(Number(tip.freq) || 0), 58), geom.w - 58), 8);
}
// 对数轴上离点击频率最近的频段，命中测试与绘制共用 EQ_HZ 一处来源。
function eqNearestBand(hz) {
  let best = 0, dist = Infinity;
  for (let i = 0; i < EQ_HZ.length; i++) {
    const d = Math.abs(Math.log(EQ_HZ[i] / hz));
    if (d < dist) { dist = d; best = i; }
  }
  return best;
}
// 点击曲线跳到最近的频段：只焦点并选中，不擅自改增益。
function eqCurveJump(ev) {
  if (PLY.eq && PLY.eq.cfg.mode === "peq") return -1; // 参量档的画布归拖拽层管，点击不改任何值。
  const cv = $("#ply-eq-curve"); if (!cv || !PLY.eq) return -1;
  const geom = eqCurveGeom(cv); if (!geom || !geom.rect) return -1;
  // 跳转只认横轴：跳到最近的频段，光标落在曲线的哪一节无所谓。
  const x = Number(ev && ev.clientX) - (Number(geom.rect.left) || 0);
  if (!Number.isFinite(x)) return -1;
  const i = eqNearestBand(geom.hz(x));
  const input = $(`#ply-eq [data-band="${i}"]`);
  if (input && typeof input.focus === "function") input.focus();
  return i;
}
/* ---- 参量曲线的可拖点 ---- */
// 点位、滚轮与长按都改同一个 PLY.eq.cfg.peq，改完只重画 canvas 和对应数字框：
// 面板整块 innerHTML 重建会把指针正在按住的画布换掉，拖拽就会断在手势中间。
const EQ_HIT_PX = 18, EQ_Q_HOLD_MS = 420, EQ_PEQ_MAX = 8, EQ_GAIN_STEP = .5, EQ_MOVE_PX = 3;
const EQ_DRAG = { on: false, i: -1, pick: -1, mode: "band", id: 0, hold: 0, x: 0, y: 0, q0: 1, y0: 0, moved: false };
function eqPeqEditable() { return !!(PLY.eq && PLY.eq.cfg.mode === "peq" && eqCanManage() && !PLY.eqBusy); }
// 事件坐标 → 画布内像素。没有可用矩形（假 DOM、隐藏面板）时返回 null 让调用方跳过。
function eqPointAt(ev, geom) {
  if (!ev || !geom || !geom.rect) return null;
  const left = Number(geom.rect.left) || 0, top = Number(geom.rect.top) || 0;
  const x = Number(ev.clientX), y = Number(ev.clientY);
  if (!Number.isFinite(x) || !Number.isFinite(y)) return null;
  return { x: x - left, y: y - top };
}
function eqHitBand(geom, x, y) {
  const bands = (PLY.eq && PLY.eq.cfg.peq) || [];
  let best = -1, dist = EQ_HIT_PX;
  for (let i = 0; i < bands.length; i++) {
    const dx = geom.x(Number(bands[i].freq) || 0) - x, dy = geom.y(Number(bands[i].gain) || 0) - y;
    const d = Math.hypot(dx, dy);
    if (d <= dist) { dist = d; best = i; }
  }
  return best;
}
function eqCurveCanvas() { return $("#ply-eq-curve"); }
// 频率取整 Hz、增益取 .5 dB 台阶：数字框与拖点共用同一套落点，拖完的值一定写得回去。
function eqClampFreq(hz) {
  const v = Number(hz);
  if (!Number.isFinite(v)) return 1000;
  return Math.min(EQ_PEQ_FREQ[1], Math.max(EQ_PEQ_FREQ[0], Math.round(v)));
}
function eqClampGain(db) {
  const v = Number(db);
  if (!Number.isFinite(v)) return 0;
  return Math.min(EQ_PEQ_GAIN, Math.max(-EQ_PEQ_GAIN, Math.round(v / EQ_GAIN_STEP) * EQ_GAIN_STEP));
}
function eqFreqAt(geom, x) { return eqClampFreq(geom.hz(x)); }
function eqGainAt(geom, y) { return eqClampGain(geom.db(y)); }
// Q 落在服务端 design() 的同一条带内，超出的输入按端点截断而不是回落到 1。
function eqClampQ(q) {
  const v = Number(q);
  if (!Number.isFinite(v) || v <= 0) return 1;
  return Math.min(EQ_PEQ_Q[1], Math.max(EQ_PEQ_Q[0], Math.round(v * 10) / 10));
}
// 拖拽中的段落只改自己那一行的数字框，避免抢走键盘焦点。
function eqSyncPeqRow(i) {
  const b = PLY.eq && PLY.eq.cfg.peq[i]; if (!b) return;
  const fields = [["freq", Math.round(Number(b.freq) || 0)], ["gain", Number(appFixed(b.gain, 1))], ["q", Number(appFixed(b.q, 1))]];
  for (const [name, value] of fields) {
    const el = $(`#ply-peq-${name}-${i}`);
    if (el && document.activeElement !== el) el.value = String(value);
  }
}
function eqPeqEdited(i) {
  PLY.eq.cfg.preset = "custom";
  eqSyncPeqRow(i);
  paintEqCurve();
  eqScheduleSave();
}
function onEqPointerDown(e) {
  if (!eqPeqEditable() || !e || !e.target || e.target !== eqCurveCanvas()) return;
  const geom = eqCurveGeom(e.target); const pt = eqPointAt(e, geom); if (!pt) return;
  const hit = eqHitBand(geom, pt.x, pt.y);
  if (hit < 0) { EQ_DRAG.pick = -1; return; }
  const band = PLY.eq.cfg.peq[hit];
  EQ_DRAG.on = true; EQ_DRAG.i = hit; EQ_DRAG.pick = hit; EQ_DRAG.mode = "band";
  EQ_DRAG.id = Number(e.pointerId) || 0;
  EQ_DRAG.x = pt.x; EQ_DRAG.y = pt.y; EQ_DRAG.y0 = pt.y; EQ_DRAG.q0 = Number(band.q) || 1; EQ_DRAG.moved = false;
  clearTimeout(EQ_DRAG.hold);
  // 手指没有滚轮：按住不动就切进 Q 档，此后上下移动改带宽而不是增益。
  if (e.pointerType === "touch") {
    EQ_DRAG.hold = setTimeout(() => { if (EQ_DRAG.on && EQ_DRAG.i === hit && !EQ_DRAG.moved) { EQ_DRAG.mode = "q"; EQ_DRAG.y0 = EQ_DRAG.y; if (typeof navigator !== "undefined" && typeof navigator.vibrate === "function") navigator.vibrate(12); } }, EQ_Q_HOLD_MS);
  }
  if (typeof e.target.setPointerCapture === "function" && e.pointerId !== undefined) {
    try { e.target.setPointerCapture(e.pointerId); } catch (err) {}
  }
  paintEqCurve();
}
function onEqPointerMove(e) {
  if (!EQ_DRAG.on || !e) return;
  if (EQ_DRAG.id && e.pointerId !== undefined && Number(e.pointerId) !== EQ_DRAG.id) return;
  const cv = eqCurveCanvas(); if (!cv) return;
  const geom = eqCurveGeom(cv); const pt = eqPointAt(e, geom); if (!pt) return;
  if (!EQ_DRAG.moved && Math.hypot(pt.x - EQ_DRAG.x, pt.y - EQ_DRAG.y) < EQ_MOVE_PX) return;
  EQ_DRAG.moved = true;
  clearTimeout(EQ_DRAG.hold);
  const band = PLY.eq && PLY.eq.cfg.peq[EQ_DRAG.i]; if (!band) { onEqPointerUp(e); return; }
  if (EQ_DRAG.mode === "q") {
    // 向上拖 = 带宽变窄（Q 变大），和音频界「往上更尖」的直觉一致。
    const drop = EQ_DRAG.y0 - pt.y;
    band.q = Math.min(EQ_PEQ_Q[1], Math.max(EQ_PEQ_Q[0], Math.round(EQ_DRAG.q0 * Math.pow(1.6, drop / 24) * 10) / 10));
  } else {
    band.freq = eqFreqAt(geom, pt.x);
    band.gain = eqGainAt(geom, pt.y);
  }
  eqPeqEdited(EQ_DRAG.i);
}
function onEqPointerUp(e) {
  if (!EQ_DRAG.on) return;
  clearTimeout(EQ_DRAG.hold);
  const wasDrag = EQ_DRAG.moved;
  EQ_DRAG.on = false; EQ_DRAG.i = -1; EQ_DRAG.moved = false; EQ_DRAG.mode = "band";
  if (wasDrag) { paintEqCurve(); eqScheduleSave(); }
  else paintEqCurve();
}
// 滚轮改 Q：光标点靠近哪个点就改哪段，没有点就退到选中段。页面滚动让给面板本体。
function onEqWheel(e) {
  if (!eqPeqEditable() || !e || !e.target || e.target !== eqCurveCanvas()) return;
  const geom = eqCurveGeom(e.target); if (!geom) return;
  const pt = eqPointAt(e, geom);
  let i = pt ? eqHitBand(geom, pt.x, pt.y) : -1;
  if (i < 0) i = EQ_DRAG.pick;
  const band = i >= 0 && PLY.eq.cfg.peq[i]; if (!band) return;
  if (typeof e.preventDefault === "function") e.preventDefault();
  const step = e.deltaY > 0 ? 0.9 : 1.1;
  band.q = Math.min(EQ_PEQ_Q[1], Math.max(EQ_PEQ_Q[0], Math.round((Number(band.q) || 1) * step * 10) / 10));
  EQ_DRAG.pick = i;
  eqPeqEdited(i);
}
function onEqContextMenu(e) {
  if (!eqPeqEditable() || !e || !e.target || e.target !== eqCurveCanvas()) return;
  const geom = eqCurveGeom(e.target); const pt = eqPointAt(e, geom); if (!pt) return;
  const i = eqHitBand(geom, pt.x, pt.y);
  if (typeof e.preventDefault === "function") e.preventDefault();
  if (i >= 0) eqPeqRemove(i);
}
function onEqCurveDoubleClick(e) {
  if (!eqPeqEditable() || !e || !e.target || e.target !== eqCurveCanvas()) return;
  if (typeof e.preventDefault === "function") e.preventDefault();
  const geom = eqCurveGeom(e.target); const pt = eqPointAt(e, geom); if (!pt) return;
  eqPeqAddAt(eqFreqAt(geom, pt.x), eqGainAt(geom, pt.y));
}
function eqPeqAddAt(freq, gain) {
  if (!PLY.eq) return;
  const cfg = PLY.eq.cfg;
  if ((cfg.peq || []).length >= EQ_PEQ_MAX) { toast(appT("eqPeqFull"), "warn"); return false; }
  cfg.peq.push({ type: "peaking", freq: eqClampFreq(freq), gain: eqClampGain(gain), q: 1 });
  cfg.preset = "custom";
  EQ_DRAG.pick = cfg.peq.length - 1;
  paintPlayerEQ(true); eqScheduleSave();
  return true;
}
function eqPeqRemove(i) {
  if (!PLY.eq) return;
  const cfg = PLY.eq.cfg;
  if (!cfg.peq[i]) return;
  cfg.peq.splice(i, 1);
  cfg.preset = "custom";
  if (EQ_DRAG.pick >= cfg.peq.length) EQ_DRAG.pick = cfg.peq.length - 1;
  paintPlayerEQ(true); eqScheduleSave();
}
// 双击杆归零：拖过头想撤回单段时，不必再把滑杆精准推回 0.0。
function eqBandResetAt(target) {
  const band = target && target.closest ? target.closest(".eq-band") : null;
  if (!band || !PLY.eq || !eqCanManage()) return false;
  const input = band.querySelector("input");
  const i = Number(input && input.dataset.band);
  if (!input || !Number.isInteger(i) || !PLY.eq.cfg.bands[i]) return false;
  eqSetBand(i, 0, input);
  return true;
}
// 双击落在滑杆、数值标签或频点标签上都算归零该段；只读会话交给 eqBandResetAt 兜。
function onEqBandDoubleClick(e) {
  if (!e || !e.target || !e.target.closest) return;
  if (e.target.closest("#ply-eq") && eqBandResetAt(e.target)) e.preventDefault();
}
function eqSetBand(i, gain, input) {
  if (!PLY.eq || !Number.isInteger(i) || i < 0 || i >= EQ_HZ.length) return;
  PLY.eq.cfg.bands[i] = gain;
  PLY.eq.cfg.preset = "custom";
  if (input) input.value = String(gain);
  const lab = $(`#ply-eq-band-${i}`); if (lab) lab.textContent = appFixed(gain, 1);
  eqSyncPresetCards();
  paintEqCurve();
  eqScheduleSave();
}
/* ---- 预设卡片与 A/B ---- */
// 预设原来只是下拉里的一行名字，看不出曲线差在哪；卡片画的就是这条曲线落到终端后的样子。
// A/B 存两档调法，切档即改设备增益链——比较听感不必来回拖杆。
const EQ_THUMB_DB = 12;           // 缩略图统一按 ±12 dB 取量程，卡片之间才可比
function eqCurveOf(snapshot, rate) {
  if (!snapshot) return null;
  return snapshot.mode === "peq"
    ? eqPeqCurve(snapshot.peq, snapshot.preamp, rate)
    : eqGraphicCurve(snapshot.bands, snapshot.preamp, rate);
}
function eqPresetCurve(preset, rate) {
  return eqCurveOf({ mode: preset.mode, peq: preset.peq, bands: preset.bands, preamp: preset.preamp }, rate);
}
// 应用预设要连均衡类型一起换：用户存的 PEQ 预设从前只会被套上增益，滤波器整段丢掉。
function eqApplyPreset(id) {
  const eq = PLY.eq; if (!eq) return;
  const p = eq.presets.find(x => x.id === id);
  if (!p) { eq.cfg.preset = id; eqSyncControls(); eqScheduleSave(); return; }
  eq.cfg.preset = p.id;
  eq.cfg.mode = p.mode === "peq" ? "peq" : "graphic";
  eq.cfg.preamp = Number(p.preamp) || 0;
  eq.cfg.bands = EQ_FREQ.map((_, i) => Number(p.bands && p.bands[i]) || 0);
  eq.cfg.peq = (Array.isArray(p.peq) ? p.peq.slice(0, EQ_PEQ_MAX) : []).map(b => ({
    type: b.type === "lowshelf" || b.type === "highshelf" ? b.type : "peaking",
    freq: eqClampFreq(b.freq), gain: eqClampGain(b.gain), q: eqClampQ(b.q)
  }));
  paintPlayerEQ(true); eqScheduleSave();
}
// A/B 跟着设备走：换终端时把两档清空，免得把 A 终端的曲线切给 B 终端。
function eqAB() {
  if (!PLY.eqAB || PLY.eqAB.device !== PLY.deviceKey) PLY.eqAB = { device: PLY.deviceKey, slot: "a", a: null, b: null };
  return PLY.eqAB;
}
function eqSnapshot() {
  const cfg = PLY.eq.cfg;
  return { mode: cfg.mode, preset: cfg.preset, preamp: cfg.preamp, bands: (cfg.bands || []).slice(), peq: (cfg.peq || []).map(b => ({ ...b })) };
}
function eqRestore(s) {
  const cfg = PLY.eq.cfg;
  cfg.mode = s.mode === "peq" ? "peq" : "graphic";
  cfg.preset = s.preset;
  cfg.preamp = Number(s.preamp) || 0;
  cfg.bands = (s.bands || []).slice();
  cfg.peq = (s.peq || []).map(b => ({ ...b }));
}
function eqABOther() { const ab = eqAB(); return ab.slot === "a" ? "b" : "a"; }
function eqABToggle() {
  if (!PLY.eq || !eqCanManage() || PLY.eqBusy) return;
  const ab = eqAB(), other = ab.slot === "a" ? "b" : "a", now = eqSnapshot();
  ab[ab.slot] = now;
  if (!ab[other]) ab[other] = eqSnapshot();   // 空档先复制一份，第一次切过去听不出差别是对的
  ab.slot = other;
  eqRestore(ab[other]);
  EQ_DRAG.pick = -1;
  paintPlayerEQ(true); eqScheduleSave();
  toast(appT("eqABSlot", { slot: other.toUpperCase() }), "ok");
}
// 只在同一均衡类型下叠参考线：图形档和参量档的纵轴量程不同，叠在一起是自欺。
function eqABReference(curve, cfg) {
  const ab = PLY.eqAB;
  if (!ab || ab.device !== PLY.deviceKey || !PLY.eq) return null;
  const other = ab.slot === "a" ? "b" : "a";
  const snap = ab[other];
  if (!snap || snap.mode !== cfg.mode) return null;
  const ref = eqCurveOf(snap, eqCurveRate());
  if (!ref || ref.length !== curve.length || ref.every((v, i) => Math.abs(v - curve[i]) < 0.05)) return null;
  return { curve: ref, slot: other.toUpperCase() };
}
function paintEqAB() {
  const chip = $("#ply-eq-ab-slot"); if (!chip || !PLY.eq) return;
  const ab = eqAB();
  chip.textContent = ab.slot.toUpperCase();
  const btn = $("#ply-eq-ab");
  if (!btn) return;
  const other = eqABOther();
  // 未占用的高亮说明"这一档已经存过东西"，第一按只是复制，不会凭空丢曲线。
  btn.title = ab[other]
    ? appT("eqABSwitch", { from: ab.slot.toUpperCase(), to: other.toUpperCase() })
    : appT("eqABFirst", { slot: other.toUpperCase() });
  btn.setAttribute("aria-pressed", String(ab.slot === "b"));
}
// 缩略图跟着面板一起重建，画完就结束：它们没有拖拽状态，不需要增量维护。
function paintEqThumbs() {
  const host = $("#ply-eq"), eq = PLY.eq;
  if (!host || !eq || !host.querySelectorAll) return;
  PLY.eqThumbOn = eq.cfg.preset;
  const rate = eqCurveRate();
  const dpr = Math.min(Math.max(1, Number(window.devicePixelRatio) || 1), 2);
  for (const cv of host.querySelectorAll(".eq-thumb")) {
    const p = eq.presets.find(x => x.id === cv.dataset.preset);
    if (!p || typeof cv.getContext !== "function") continue;
    const box = eqBoxSize(cv);
    if (!box.w || !box.h) continue;
    let ctx = null;
    try { ctx = cv.getContext("2d"); } catch (e) { continue; }
    if (!ctx) continue;
    if (cv.width !== Math.round(box.w * dpr) || cv.height !== Math.round(box.h * dpr)) {
      cv.width = Math.round(box.w * dpr); cv.height = Math.round(box.h * dpr);
    }
    const geom = eqGeomBox(box.w, box.h, EQ_THUMB_DB, 4, box.h - 4);
    eqPaintThumb(cv, ctx, geom, eqPresetCurve(p, rate), cv.classList.contains("on"), dpr);
  }
}
function eqPaintThumb(cv, ctx, geom, curve, on, dpr) {
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, geom.w, geom.h);
  const line = eqCurveColor(cv, "--line", "#2a3444");
  const faint = eqCurveColor(cv, "--faint", "#5f6f85");
  const amber = eqCurveColor(cv, "--amber", "#f6a821");
  const y0 = Math.round(geom.y(0)) + .5;
  ctx.lineWidth = 1;
  ctx.strokeStyle = plyFxRgba(line, .7);
  ctx.beginPath(); ctx.moveTo(0, y0); ctx.lineTo(geom.w, y0); ctx.stroke();
  if (!curve) return;
  eqTraceCurve(ctx, curve, geom);
  ctx.strokeStyle = on ? amber : plyFxRgba(faint, .85);
  ctx.lineWidth = on ? 1.8 : 1.4;
  ctx.stroke();
  if (!on) return;
  ctx.lineTo(geom.w, y0); ctx.lineTo(0, y0); ctx.closePath();
  ctx.fillStyle = plyFxRgba(amber, .12);
  ctx.fill();
}
// 高亮换人了才重画缩略图：一次重算是 11 张卡 × 16 段 × 161 点，拖杆时每秒都摊不起。
function eqSyncPresetCards() {
  const host = $("#ply-eq"), eq = PLY.eq;
  if (!host || !eq || !host.querySelectorAll) return;
  const active = eq.cfg.preset;
  if (PLY.eqThumbOn === active) return;
  PLY.eqThumbOn = active;
  for (const pick of host.querySelectorAll(".eq-preset-pick")) {
    const on = pick.dataset.id === active;
    pick.setAttribute("aria-pressed", on ? "true" : "false");
    const thumb = pick.querySelector(".eq-thumb");
    if (thumb) thumb.classList.toggle("on", on);
    if (pick.parentElement) pick.parentElement.classList.toggle("on", on);
  }
  paintEqThumbs();
}
function eqPresetCards() {
  const eq = PLY.eq;
  // 删除入口和命名保存同进同退：访客看到的是同一张曲线图，但拿不到写控件。
  const canWrite = eqCanManage() && !PLY.eqBusy;
  const refs = eq.presets.filter(p => !p.user), mine = eq.presets.filter(p => p.user);
  const card = p => {
    const on = eq.cfg.preset === p.id;
    return `<div class="eq-preset-card${on ? " on" : ""}">
      <button type="button" class="eq-preset-pick" data-act="ply-eq-pick" data-id="${esc(p.id)}" aria-pressed="${on ? "true" : "false"}" title="${esc(eqPresetName(p))} · ${esc(eqCurveLabel(p))}">
        <canvas class="eq-thumb${on ? " on" : ""}" data-preset="${esc(p.id)}" aria-label="${appH("eqThumbAria", { name: eqPresetName(p) })}"></canvas>
        <span class="eq-preset-name">${esc(eqPresetName(p))}</span>
        <span class="eq-preset-lab mono">${esc(eqCurveLabel(p))}</span>
      </button>${p.user && canWrite ? `<button class="btn xs ghost eq-preset-del" data-act="ply-eq-preset-del" data-id="${esc(p.id)}" title="${appH("eqPresetDelete")}">${icon("trash", 12)}</button>` : ""}
    </div>`;
  };
  const grid = list => `<div class="eq-presets">${list.map(card).join("")}</div>`;
  // 一条没对上任何卡片的曲线也要说明它在编辑态，不然高亮全灭看起来像坏了。
  const custom = eq.cfg.preset === "custom" ? `<span class="eq-preset-tag mono">${appH("eqCustom")}</span>` : "";
  return `${refs.length ? `<div class="sec-title mt8">${appH("eqPreset")}${custom}</div>${grid(refs)}` : ""}${mine.length ? `<div class="sec-title mt8">${appH("eqPresetSaved")}</div>${grid(mine)}` : ""}`;
}
function eqPanelHtml() {
  const eq = PLY.eq; if (!eq) return empty("refresh", appT("m865"), "", true);
  const cfg = eq.cfg;
  const peq = cfg.mode === "peq";
  const manage = eqCanManage() && !PLY.eqBusy;
  const lock = manage ? "" : " disabled";
  const bands = EQ_FREQ.map((freq, i) => { const g = Number(cfg.bands?.[i]) || 0; return `<label class="eq-band"><span class="eq-band-slot"><input type="range" min="-12" max="12" step="0.5" value="${g}" data-change="ply-eq-band" data-band="${i}" aria-label="${esc(freq)} Hz"${lock}></span><span class="eq-band-val mono" id="ply-eq-band-${i}">${appFixed(g, 1)}</span><span class="eq-band-freq mono">${esc(freq)}</span></label>`; }).join("");
  const peqRows = (cfg.peq || []).map((b, i) => `<div class="peq-row">
    <select class="inp xs" data-change="ply-peq-type" data-index="${i}" aria-label="${appH("eqPeqType")}"${lock}>${["peaking", "lowshelf", "highshelf"].map(t => `<option value="${t}" ${b.type === t ? "selected" : ""}>${appH(t === "peaking" ? "eqPeaking" : t === "lowshelf" ? "eqLowShelf" : "eqHighShelf")}</option>`).join("")}</select>
    <label class="peq-f"><span class="mono">${appH("eqFreq")}</span><input class="inp xs" type="number" id="ply-peq-freq-${i}" min="20" max="20000" step="1" value="${Math.round(b.freq)}" data-change="ply-peq-freq" data-index="${i}"${lock}></label>
    <label class="peq-f"><span class="mono">${appH("eqGain")}</span><input class="inp xs" type="number" id="ply-peq-gain-${i}" min="-24" max="24" step="0.5" value="${b.gain}" data-change="ply-peq-gain" data-index="${i}"${lock}></label>
    <label class="peq-f"><span class="mono">Q</span><input class="inp xs" type="number" id="ply-peq-q-${i}" min="0.1" max="10" step="0.1" value="${b.q}" data-change="ply-peq-q" data-index="${i}"${lock}></label>
    <button class="btn xs ghost" data-act="ply-peq-del" data-index="${i}" title="${appH("eqPeqDel")}"${lock}>${icon("trash", 12)}</button>
  </div>`).join("");
  return `<div class="sec-head"><div class="sec-title">${icon("sliders", 16)} ${appH("eqTitle")}</div><div class="spacer"></div>
    <label class="switch sm" title="${appH("eqEnable")}"><input type="checkbox" data-change="ply-eq-enabled" ${cfg.enabled ? "checked" : ""} ${eq.bypass || !manage ? "disabled" : ""} aria-label="${appH("eqEnable")}"><span class="track"></span></label>
    <button class="btn xs ghost" id="ply-eq-ab" data-act="ply-eq-ab"${lock}>A/B <span class="mono" id="ply-eq-ab-slot">A</span></button>
    <button class="btn xs ghost" data-act="ply-eq-reset"${lock}>${appH("eqReset")}</button></div>
    ${eq.bypass ? `<div class="banner warn mt8">${appH("eqBypass")}</div>` : ""}
    ${eq.dlna ? `<div class="banner warn mt8">${appH("eqDlnaNote")}</div>` : ""}
    ${manage ? "" : `<div class="banner warn mt8">${appH("eqReadOnly")}</div>`}
    <div class="eq-row">
      <label class="field"><span>${appH("eqMode")}</span><select class="inp" data-change="ply-eq-mode" aria-label="${appH("eqMode")}"${lock}><option value="graphic" ${!peq ? "selected" : ""}>${appH("eqGraphic")}</option><option value="peq" ${peq ? "selected" : ""}>${appH("eqPeq")}</option></select></label>
      <label class="field eq-preamp"><span>${appH("eqPreamp")} <span id="ply-eq-preamp-val" class="mono">${appFixed(cfg.preamp, 1)}</span> dB</span><input type="range" min="-12" max="6" step="0.5" value="${cfg.preamp}" data-change="ply-eq-preamp" aria-label="${appH("eqPreamp")}"${lock}></label>
    </div>
    ${peq ? `${eqCurveHtml()}<details class="peq-form"><summary>${appH("eqPeqForm")}</summary><div class="peq-list">${peqRows || `<div class="f-hint">${appH("eqPeqEmpty")}</div>`}</div><button class="btn xs ghost mt8" data-act="ply-peq-add"${lock}>${icon("plus", 12)} ${appH("eqPeqAdd")}</button></details>` : `${eqCurveHtml()}<div class="eq-bands">${bands}</div>`}
    ${eqPresetCards()}
    ${manage ? `<div class="eq-preset-foot"><label class="field"><span>${appH("eqPresetName")}</span><input class="inp" id="ply-eq-preset-name" maxlength="40" placeholder="${appH("eqPresetPlaceholder")}"></label><button class="btn xs ghost" data-act="ply-eq-preset-save">${appH("eqPresetSave")}</button></div>` : ""}`;
}
function paintPlayerEQ(structural) {
  const el = $("#ply-eq"); if (!el) return;
  if (!PLY.eqOpen) { el.classList.add("hidden"); el.innerHTML = ""; }
  // 拖点期间不重建面板：innerHTML 一换，指针按着的那块 canvas 就没了，手势当场断。
  // 结构变化（加段、删段、换模式）必须重建，调用方传 structural 强行穿透这道守卫。
  else if (EQ_DRAG.on && !structural) { el.classList.remove("hidden"); paintEqCurve(); }
  // 缩略图是一次性静态画，跟面板同生同死，不参与每秒重绘。
  else { el.classList.remove("hidden"); el.innerHTML = eqPanelHtml(); paintEqThumbs(); paintEqCurve(); paintEqAB(); }
  paintEqToggle();
}
// The console button opens and collapses the EQ panel; its lit state always
// follows the device's EQ switch, so a collapsed panel keeps showing EQ on.
function paintEqToggle() {
  const eq = PLY.eq;
  const on = eq ? eq.cfg.enabled : eqEnabledFor(PLY.deviceKey);
  const b = $("#ply-eq-toggle"); if (!b) return;
  b.setAttribute("aria-expanded", String(!!PLY.eqOpen));
  paintEqButton(b, on, !!(eq && eq.bypass));
}
async function loadPlayerEQ() {
  const deviceKey = PLY.deviceKey; if (!deviceKey) return;
  const hw = deviceKey.slice(PLY.nodeId.length + 2);
  try {
    const [presets, cfg] = await Promise.all([
      api("GET", "/dsp/presets"),
      api("GET", `/nodes/${enc(PLY.nodeId)}/devices/${enc(hw)}/dsp`)
    ]);
    if (PLY.deviceKey !== deviceKey) return;
    const known = (PB.registry || []).find(x => playbackDeviceKey(x) === deviceKey);
    // DLNA 渲染器由设备自己出声，终端的增益链不经过它，EQ 开关在服务端就是 bypass。
    PLY.eq = { presets: Array.isArray(presets) ? presets : [], cfg: { enabled: !!cfg.enabled, preset: cfg.preset || "flat", preamp: Number(cfg.preamp) || 0, bands: Array.isArray(cfg.bands) ? cfg.bands.slice(0, EQ_FREQ.length) : new Array(EQ_FREQ.length).fill(0), mode: cfg.mode === "peq" ? "peq" : "graphic", peq: Array.isArray(cfg.peq) ? cfg.peq.slice(0, 8) : [] }, bypass: !!cfg.bypass, dlna: known?.transport === "dlna" };
    while (PLY.eq.cfg.bands.length < EQ_FREQ.length) PLY.eq.cfg.bands.push(0);
    if (known) known.dsp_enabled = PLY.eq.cfg.enabled;
    paintPlayerEQ(true);
    paintBarEq(PB.deviceKey);
  } catch (e) {
    if (PLY.deviceKey === deviceKey) { PLY.eq = null; const el = $("#ply-eq"); if (el && PLY.eqOpen) el.innerHTML = `<div class="banner err">${esc(appT("eqLoadFailed"))}：${esc(e.message)}</div>`; }
  }
}
function eqScheduleSave() {
  clearTimeout(PLY.eqSaveTimer);
  PLY.eqSaveTimer = setTimeout(() => { savePlayerEQ(); }, 350);
}
async function savePlayerEQ() {
  const eq = PLY.eq, deviceKey = PLY.deviceKey; if (!eq || !deviceKey) return;
  // 面板按会话收成只读，这里再兜一道：访客的拖拽改动留在内存，不发写入请求。
  if (!eqCanManage()) return;
  const hw = deviceKey.slice(PLY.nodeId.length + 2);
  try {
    await api("PUT", `/nodes/${enc(PLY.nodeId)}/devices/${enc(hw)}/dsp`, eq.cfg);
    const known = (PB.registry || []).find(x => playbackDeviceKey(x) === deviceKey);
    if (known) known.dsp_enabled = eq.cfg.enabled;
    if (PB.device && playbackDeviceKey(PB.device) === deviceKey) PB.device.dsp_enabled = eq.cfg.enabled;
    paintEqToggle();
    paintBarEq(PB.deviceKey);
  } catch (e) { toast(e.message, "err"); }
}
async function eqPresetSave() {
  const eq = PLY.eq; if (!eq || PLY.eqBusy || !eqCanManage()) return;
  const input = $("#ply-eq-preset-name"), name = (input?.value || "").trim();
  if (!name || Array.from(name).length > 40) { toast(appT("eqPresetNameRequired"), "warn"); return; }
  const deviceKey = PLY.deviceKey;
  PLY.eqBusy = true; paintPlayerEQ(true);
  try {
    const saved = await api("POST", "/dsp/presets", { name, config: eq.cfg });
    if (!saved || !saved.id) throw new Error(appT("eqPresetSaveFailed"));
    const presets = await api("GET", "/dsp/presets");
    if (PLY.eq !== eq) return;
    eq.presets = Array.isArray(presets) ? presets : eq.presets;
    // 命名曲线同时把设备指到它，下拉框显示的名字才和实际增益一致。
    eq.cfg.preset = saved.id;
    await api("PUT", `/nodes/${enc(PLY.nodeId)}/devices/${enc(deviceKey.slice(PLY.nodeId.length + 2))}/dsp`, eq.cfg);
    if (input) input.value = "";
    toast(appT("eqPresetSavedToast", { name: eqPresetName(saved) }), "ok");
  } catch (e) { toast(e.message, "err"); }
  finally { PLY.eqBusy = false; paintPlayerEQ(true); }
}
async function eqPresetDelete(id) {
  const eq = PLY.eq; if (!eq || PLY.eqBusy || !eqCanManage()) return;
  const preset = eq.presets.find(p => p.id === id); if (!preset) return;
  const ok = await confirmDlg({ title: appT("eqPresetDeleteTitle"), message: appT("eqPresetDeleteMessage", { name: eqPresetName(preset) }), okText: appT("eqPresetDelete") });
  if (!ok) return;
  PLY.eqBusy = true; paintPlayerEQ(true);
  try {
    await api("DELETE", `/dsp/presets/${enc(id)}`);
    // 设备行保留它由哪条曲线建出的增益；服务端读回时会把失效的标签降级为自定义。
    eq.presets = eq.presets.filter(p => p.id !== id);
    if (eq.cfg.preset === id) eq.cfg.preset = "custom";
    toast(appT("eqPresetDeleted"), "ok");
  } catch (e) { toast(e.message, "err"); }
  finally { PLY.eqBusy = false; paintPlayerEQ(true); }
}
function eqSyncControls() {
  const eq = PLY.eq; if (!eq) return;
  eq.cfg.bands.forEach((g, i) => {
    const input = $(`#ply-eq [data-band="${i}"]`); if (input && document.activeElement !== input) input.value = String(g);
    const lab = $(`#ply-eq-band-${i}`); if (lab) lab.textContent = appFixed(g, 1);
  });
  const pre = $('#ply-eq [data-change="ply-eq-preamp"]'); if (pre && document.activeElement !== pre) pre.value = String(eq.cfg.preamp);
  const pv = $("#ply-eq-preamp-val"); if (pv) pv.textContent = appFixed(eq.cfg.preamp, 1);
  eqSyncPresetCards();
  // 预设是一次性换整条链，滑杆逐个同步完再重画总曲线。
  paintEqCurve();
}
function plyTag(label, value, attrs = "") {
  const body = `<span>${esc(label)}</span><b>${esc(value)}</b>`;
  return attrs
    ? `<button type="button" class="ply-tag ply-link" ${attrs}>${body}</button>`
    : `<span class="ply-tag">${body}</span>`;
}
// The console mirrors the browse filters the library already serves, so a field
// here is a shortcut into the same list rather than a new query surface.
function plyDrill(act, name) {
  return `data-act="${act}" data-name="${esc(name)}" title="${appH("plyFieldJump", { name })}"`;
}
function fmtKHz(rate) {
  return rate ? (Number.isInteger(rate / 1000) ? appN(rate / 1000) : appFixed(rate / 1000, 1)) + " kHz" : "—";
}
function plyAudioSpec(rate, bits, channels) {
  return [fmtKHz(rate), bits ? appN(bits) + " bit" : "—", channels ? appN(channels) + " ch" : "—"].join(" / ");
}
// V2/T1: the terminal reports its real output clock as output_rate and the server
// only captures it once confirmed (>0), so the source → output pair is the visible
// bit-perfect / resample evidence.
function ratePairTip(p) {
  const src = Number(p.source_rate) || 0, out = Number(p.output_rate) || 0;
  return src && out ? appT("ratePair", { value: fmtKHz(src), value2: fmtKHz(out) }) : "";
}
function underrunTip(nodeArch) {
  const base = appT("plyUnderrunTip");
  return nodeArch === "android" ? base + " · " + appT("plyUnderrunAndroidNote") : base;
}
// The console shows only the terminal's own buffer_ms on a two-second scale. The server's
// end-to-end projection (buffered_ms, queue_ms, hw_ms) stays in the status payload for
// reporting and pacing, but is deliberately not surfaced in the interface.
const PLY_BUFFER_FULL_MS = 2000;
function bufferMeterHtml(p, active) {
  // buffer_known=false means the sink cannot report a level at all — a UPnP
  // renderer takes the stream and never tells us its pipe. Drawing that as a red
  // "0 ms" reads as an underrun, so the meter stays hidden until there is a real
  // measurement (a terminal at a genuine 0 ms still shows, and still turns red).
  if (!active || !p || p.buffer_known === false) return "";
  const ms = Number(p.buffer_ms) || 0;
  const pct = Math.round(clamp(ms / PLY_BUFFER_FULL_MS * 100, 0, 100));
  const color = pct < 15 ? "red" : pct >= 50 ? "green" : "";
  return meter(appT("plyBufferMeter"), pct, appN(ms) + " ms", color);
}
function paintPlayerLive() {
  const deviceKey = PLY.deviceKey; if (!deviceKey || !$("#ply-body")) return;
  const p = S.play[deviceKey] || {};
  const q = S.nodeQueue[deviceKey] || {};
  const tracks = q.tracks || [];
  const pos = q.position || 0;
  const queueTrack = (p.track_id && tracks.find(x => x && x.track_id === p.track_id)) || tracks[pos] || null;
  const qt = queueTrack && typeof queueTrack === "object" ? queueTrack : {};
  const libraryTrack = p.track_id ? trackIndex().get(p.track_id) || (PB.trackID === p.track_id ? PB.track : null) : null;
  const t = { ...(libraryTrack || {}), ...qt };
  const connected = deviceKey === PB.deviceKey && playerBarConnected();
  const playing = connected && !!p.playing, paused = connected && p.state === "paused", active = playing || paused;
  const hasTrack = !!(p.track_id || p.title);
  const title = p.title || t.title || "";
  const artist = p.artist || t.artist || "";
  const album = p.album || t.album || "";
  const rate = p.rate || t.rate || 0;
  const total = p.duration_ms || t.duration_ms || 0;
  const genres = genreNames(t.genre || "").slice(0, 2);
  let elapsed = rate && p.pts ? p.pts / rate * 1000 : 0;
  if (total && elapsed > total) elapsed = total;
  // Several of these fields now hold buttons, and paintPlayerLive runs on the
  // one-second playback poll, so an identical rewrite would throw away the node
  // the pointer or the keyboard focus is currently on.
  const set = (sel, html) => { const el = $(sel); if (el && el.innerHTML !== html) el.innerHTML = html; };
  // The queue row is spread last into `t` and may carry cover_hash as null, which
  // would alternate the art with the placeholder disc on every other poll. Fall back
  // to the library row, then to the play status, which always knows the playing track.
  set("#ply-cover", coverArt(album, artist, "big", 56, t.cover_hash || (libraryTrack && libraryTrack.cover_hash) || p.cover_hash || ""));
  set("#ply-title", hasTrack ? esc(title || "—") : appT("m155"));
  set("#ply-artist", !hasTrack ? appT("m875")
    : artist ? `<button type="button" class="ply-link ply-artist-name truncate" ${plyDrill("ply-artist-open", artist)}>${esc(artist)}</button>`
      : esc(appT("m117")));
  set("#ply-album", !hasTrack ? "" : album
    ? `${icon("disc", 13)}<button type="button" class="ply-link ply-album-name truncate" data-act="ply-album-open" data-artist="${esc(trackGroupArtist(t))}" data-album="${esc(album)}" title="${appH("plyFieldJump", { name: album })}">${esc(album)}</button>`
    : `${icon("disc", 13)}<span class="truncate">${esc(appT("m128"))}</span>`);
  const tags = [];
  if (hasTrack && t.year > 0) tags.push(plyTag(I18n.t("features.years"), String(t.year), plyDrill("ply-year-open", String(t.year))));
  if (hasTrack) for (const genre of genres) tags.push(plyTag(I18n.t("features.genres"), genre, plyDrill("ply-genre-open", genre)));
  // Source parameters come from the probe columns; the status rate and channel
  // count describe the output stream while the decoder resamples.
  if (hasTrack) tags.push(plyTag(I18n.t("features.plyAudioSpec"), plyAudioSpec(t.rate || p.source_rate || 0, t.bits || p.source_bits || 0, t.channels || 0)));
  if (hasTrack && t.disc_number > 0) tags.push(plyTag(I18n.t("features.plyDisc"), appN(t.disc_number)));
  if (hasTrack && t.album_artist && t.album_artist !== artist) tags.push(plyTag(I18n.t("features.libAlbumArtist"), t.album_artist));
  if (hasTrack && t.composer) tags.push(plyTag(I18n.t("features.composers"), t.composer));
  set("#ply-tags", tags.join(""));
  // 连接状态、输出码率与播放状态不再单列：此处只保留格式与异常披露类徽标。
  set("#ply-badges",
    (p.mqa ? " " + codecMark("mqa", "MQA") + (p.bit_perfect ? " " + badge(appT("mqaBitPerfect"), "ok") : " " + badge(appT("mqaNotBitPerfect"), "warn")) : "") +
    (p.dop ? " " + codecMark("dsd", "DSD") + (p.bit_perfect ? " " + badge(appT("dopBitPerfect"), "ok") : " " + badge(appT("mqaNotBitPerfect"), "warn")) : "") +
    (p.converted ? " " + codecMark("pcm", "DSD→PCM", [appT("dsdConverted"), ratePairTip(p)].filter(Boolean).join(" · ")) : "") +
    // T3①: the terminal reopened the same card through ALSA's plug layer after a
    // strict hw direct-out failed — disclosed, not silently converted.
    (p.output_fallback ? " " + codecMark("pcm", I18n.t("features.outputFallbackMark"), I18n.t("features.outputFallback", { device: p.output_fallback })) : "") +
    // A DTS disc is decoded by the server into stereo PCM: not bit-perfect, not DSD, and
    // the reason the file's own "WAV" label does not describe what the DAC is receiving.
    (hasTrack && String(t.codec || (libraryTrack && libraryTrack.codec) || "").toLowerCase() === "dts" ? " " + codecMark("dts", "DTS→PCM", I18n.t("features.dtsDisc")) : "") +
    (p.seeking && playing ? " " + badge(I18n.t("features.seekingMark"), "warn") : "") +
    (p.underruns ? " " + badge(appT("plyUnderruns", { n: Number(p.underruns) }), "warn", underrunTip((S.nodes.find(n => n.node_id === PLY.nodeId) || {}).arch)) : ""));
  set("#ply-buffer", bufferMeterHtml(p, active));
  const sleepAt = Number(p.sleep_stop_at) || 0;
  paintSleepPopover("ply", connected ? deviceKey : "", sleepAt);
  const seek = $("#ply-seek");
  if (seek) {
    seek.disabled = !(connected && active && rate > 0 && total > 0);
    seek.max = String(Math.round(total));
    if (!PLY.dragging && document.activeElement !== seek) seek.value = String(Math.round(elapsed));
    if (!PLY.dragging) { const el = $("#ply-el"); if (el) el.textContent = fmtDur(elapsed); }
    const tt = $("#ply-total"); if (tt) tt.textContent = fmtDur(total);
  }
  const vol = $("#ply-volume");
  if (vol) {
    vol.disabled = !connected || !active || !!(p.mqa || p.dop);
    vol.title = (p.mqa || p.dop) ? appT(p.dop ? "dopVolumeLocked" : "mqaVolumeLocked") : "";
    const v = p.volume != null ? p.volume : 100;
    if (!PLY.volDrag && document.activeElement !== vol) {
      vol.value = String(v);
      const lv = $("#ply-volume-value"); if (lv) lv.textContent = appN(v);
    }
  }
  const pp = $("#ply-pp");
  if (pp) {
    const label = playing ? appT("m183") : paused ? appT("m159") : appT("m868");
    pp.disabled = !connected || (!active && !tracks.length);
    pp.innerHTML = icon(playing ? "pause" : "play", 20);
    pp.title = label;
    pp.setAttribute("aria-label", label);
  }
  const prev = $("#ply-prev"), next = $("#ply-next"), stop = $("#ply-stop");
  const mode = q.mode || "sequence";
  const wraps = mode === "loop_all" || mode === "shuffle";
  if (prev) prev.disabled = !connected || !tracks.length || (!wraps && pos <= 0);
  if (next) next.disabled = !connected || !tracks.length || (!wraps && pos >= tracks.length - 1);
  if (stop) stop.disabled = !hasTrack && !p.session_id;
  paintModePopover("ply", mode, connected);
  paintDeviceMenu("ply", deviceKey, !PB.loaded || PB.devicesError || !PB.devices.length);
  for (const selector of ["#ply-add-toggle", "#ply-save"]) { const el = $(selector); if (el) el.disabled = !connected; }
  paintPlayerAddToggle();
  const handoff = $("#ply-handoff-toggle");
  if (handoff) {
    handoff.disabled = !connected || PLY.handoffBusy || (!tracks.length && !p.session_id);
    handoff.setAttribute("aria-expanded", String(PLY.handoffOpen));
    handoff.innerHTML = `${icon(PLY.handoffBusy ? "refresh" : "send", 12)} ${appH(PLY.handoffBusy ? "plyHandoffBusy" : "plyHandoff")}`;
  }
  $$("#ply-handoff [data-act='ply-handoff-pick']").forEach(b => { b.disabled = PLY.handoffBusy || !availablePlaybackDevice(b.dataset.id); });
  const addGo = $("#ply-add-go"); if (addGo) addGo.disabled = !connected || PLY.addBusy || !PLY.addSel.size;
  $$("#ply-add-playlists [data-act='ply-add-playlist']").forEach(b => { b.disabled = !connected || PLY.addBusy; });
  if (typeof paintPlayerFavorite === "function") paintPlayerFavorite(hasTrack ? (p.track_id || "") : "");
  PLY.qData = { q, connected };
  const queueHost = $("#ply-qlist");
  const curKey = ((tracks[pos] && tracks[pos].track_id) || p.track_id || "") + "#" + pos;
  // Consuming the change flag while the console shell is swapped out would swallow
  // the centering the user expects when the list first appears.
  const centerQueue = !!queueHost && curKey !== PLY.qCur;
  if (queueHost) PLY.qCur = curKey;
  // While a drag owns the rows only the drag handler paints them; a poll landing in
  // between would rebuild the nodes and cut the animation mid-flight.
  if (queueHost && !QD.on) paintQueueViewport(queueHost, deviceKey, q, connected, centerQueue);
  paintEqToggle();
}
/* ---- sleep timer ---- */
const SLEEP_LABELS = { 15: "m943", 30: "m944", 60: "m945", 120: "m946" };
function sleepRemain(stopAt) {
  const left = Math.max(0, Math.round((Number(stopAt) * 1000 - Date.now()) / 1000));
  const h = Math.floor(left / 3600), m = Math.floor((left % 3600) / 60), s = left % 60;
  return h ? `${h}:${p2(m)}:${p2(s)}` : `${m}:${p2(s)}`;
}
// One popover per surface (player bar "pb", console "ply"), rendered like the
// play-mode menu so both open upward and close on outside interaction. The
// menu escapes clipping containers (player bar scroll row, console modal) by
// switching to fixed positioning when opened.
document.addEventListener("toggle", e => {
  const d = e.target;
  if (!d || !d.classList || !d.classList.contains("pop")) return;
  const menu = d.querySelector(".pop-menu"), sum = d.querySelector("summary");
  if (!menu || !sum) return;
  if (d.open) {
    const r = sum.getBoundingClientRect();
    if (typeof menu.showPopover === "function") {
      // The native popover renders in the top layer, so it cannot be clipped
      // or offset by the modal's transform/filter containing block.
      if (!menu.hasAttribute("popover")) menu.setAttribute("popover", "manual");
      try { menu.showPopover(); } catch (err) { /* fall back below */ }
      menu.style.margin = "0";
      menu.style.inset = "auto";
      const mw = menu.offsetWidth, mh = menu.offsetHeight;
      const above = r.top - mh - 8;
      const below = r.bottom + 8;
      // Prefer the roomier side so the menu never overlaps the seek row.
      const useBelow = below + mh <= window.innerHeight - 8 && (above < 8 || r.top < window.innerHeight * 0.55);
      menu.style.left = Math.max(8, Math.min(window.innerWidth - mw - 8, r.right - mw)) + "px";
      menu.style.top = Math.round(useBelow ? below : Math.max(8, above)) + "px";
      menu.style.bottom = "auto";
      menu.style.right = "auto";
    } else {
      menu.style.position = "fixed";
      menu.style.bottom = (window.innerHeight - r.top + 8) + "px";
      menu.style.right = Math.max(8, window.innerWidth - r.right) + "px";
      menu.style.left = "auto";
    }
  } else {
    if (typeof menu.hidePopover === "function" && menu.matches(":popover-open")) {
      try { menu.hidePopover(); } catch (err) { /* already closed */ }
    }
    menu.style.position = "";
    menu.style.bottom = "";
    menu.style.right = "";
    menu.style.left = "";
    menu.style.top = "";
  }
}, true);
// Clicking anywhere outside an open menu closes it.
document.addEventListener("click", e => {
  document.querySelectorAll(".pop[open]").forEach(d => {
    if (!d.contains(e.target)) d.open = false;
  });
});
function sleepPopoverHtml(prefix, deviceKey) {
  const keyAttr = deviceKey ? ` data-id="${esc(deviceKey)}"` : "";
  return `<details class="pop pb-sleep" id="${prefix}-sleep-wrap" data-disabled="1"><summary id="${prefix}-sleep" title="${appH("m942")}">${icon("clock", 14)}<span class="pb-sleep-remain mono" id="${prefix}-sleep-label" hidden></span></summary>
    <div class="pop-menu pb-sleep-menu" role="menu">
      <div class="pb-sleep-head" id="${prefix}-sleep-remain">${appH("m953")}</div>
      ${[15, 30, 60, 120].map(m => `<button class="pop-item" role="menuitem" data-act="sleep-set" data-min="${m}"${keyAttr}>${appH(SLEEP_LABELS[m])}</button>`).join("")}
      <button class="pop-item danger" role="menuitem" id="${prefix}-sleep-cancel" data-act="sleep-cancel"${keyAttr} hidden>${icon("trash", 13)} ${appH("m947")}</button>
    </div>
  </details>`;
}
function paintSleepPopover(prefix, deviceKey, stopAt) {
  const wrap = document.getElementById(`${prefix}-sleep-wrap`); if (!wrap) return;
  wrap.dataset.disabled = deviceKey ? "0" : "1";
  const title = stopAt ? appT("m948", { value: sleepRemain(stopAt) }) : appT("m942");
  const sum = wrap.querySelector("summary");
  if (sum) { if (sum.title !== title) { sum.title = title; sum.setAttribute("aria-label", title); } }
  wrap.classList.toggle("active", !!stopAt);
  const lbl = document.getElementById(`${prefix}-sleep-label`);
  if (lbl) { const txt = stopAt ? sleepRemain(stopAt) : ""; if (lbl.textContent !== txt) lbl.textContent = txt; lbl.hidden = !stopAt; }
  const rem = document.getElementById(`${prefix}-sleep-remain`);
  if (rem) rem.textContent = stopAt ? appT("m948", { value: sleepRemain(stopAt) }) : appT("m953");
  wrap.querySelectorAll('[data-act="sleep-set"], [data-act="sleep-cancel"]').forEach(button => {
    if (deviceKey) button.dataset.id = deviceKey; else delete button.dataset.id;
  });
  const cancel = document.getElementById(`${prefix}-sleep-cancel`);
  if (cancel) cancel.hidden = !stopAt;
}
function closeSleepPopovers() { document.querySelectorAll(".pop[open]").forEach(d => { d.open = false; }); }
async function sleepSet(rawKey, minutes) {
  const deviceKey = rawKey || PB.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target || !minutes) return;
  try {
    const r = await api("PUT", `/nodes/${enc(target.id)}/sleep`, { minutes, device_key: deviceKey });
    if (S.play[deviceKey]) S.play[deviceKey].sleep_stop_at = r.stop_at;
    toast(appT("m949", { value: appT(SLEEP_LABELS[minutes] || "m943") }), "ok");
    closeSleepPopovers(); refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
}
async function sleepCancel(rawKey) {
  const deviceKey = rawKey || PB.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try {
    await api("DELETE", `/nodes/${enc(target.id)}/sleep?device_key=${enc(deviceKey)}`);
    if (S.play[deviceKey]) S.play[deviceKey].sleep_stop_at = 0;
    toast(appT("m950"), "ok");
    closeSleepPopovers(); refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
}
function queuePosition(q) {
  const tracks = (q && q.tracks) || [];
  if (!tracks.length) return 0;
  const pos = Number(q && q.position);
  return Number.isInteger(pos) ? Math.max(0, Math.min(tracks.length - 1, pos)) : 0;
}
// Rows before the cursor are already played and the current row stays put; only
// the unplayed suffix can be reordered.
function queueReorderStart(q) {
  const tracks = (q && q.tracks) || [];
  return tracks.length ? queuePosition(q) + 1 : 0;
}
function playerQueueList(deviceKey, q, connected = false, from = 0, to = ((q && q.tracks) || []).length) {
  const tracks = (q && q.tracks) || [];
  if (!tracks.length) return empty("music", appT("m878"), appH("m879"), true);
  const pos = queuePosition(q);
  // A drag permutes the visible rows while the server keeps its own order, so
  // the row actions stay bound to the original index and only the painting moves.
  const src = q.dragOrder || null;
  // The shuffle badge only marks unplayed rows: the mode randomises just the
  // unplayed suffix (played rows and the current row keep their original
  // order), so only those rows can also be dragged to adjust.
  const shuffled = (q.mode || "sequence") === "shuffle";
  return `<div class="q-list">` + tracks.slice(from, to).map((t, k) => {
    const v = from + k, i = src ? src[v] : v, cur = v === pos, played = v < pos, unplayed = v > pos;
    const rowClass = ["q-row", cur ? "cur" : "", played ? "played" : "", i === QD.idx && QD.on ? "q-drag" : ""].filter(Boolean).join(" ");
    return `
    <div class="${rowClass}" data-idx="${i}" data-connected="${connected ? "1" : "0"}">
      <span class="q-idx mono">${cur ? icon("speaker", 12) : v + 1}</span>
      <span class="q-info">
        ${queueTrackTitle(t)}
        ${queueTrackSub(t, shuffled && unplayed ? " · " + esc(appT("plyQueueShuffled")) : "")}
      </span>
      <span class="q-acts">
        ${!cur ? `<button class="btn xs ghost" data-act="queue-jump" data-id="${esc(deviceKey)}" data-idx="${i}" ${connected ? "" : "disabled"} title="${appH("m880")}">${icon("play", 12)}</button>` : ""}
        <button class="btn xs ghost" data-act="queue-remove" data-id="${esc(deviceKey)}" data-idx="${i}" ${connected ? "" : "disabled"} title="${appH("m881")}">${icon("x", 12)}</button>
      </span>
      ${unplayed ? `<span class="q-grip" aria-hidden="true" title="${appH("queueDragHint")}">${icon("grip", 14)}</span>` : ""}
    </div>`; }).join("") + `</div>`;
}
const Q_BUFFER = 60, Q_ROW_FALLBACK = 57, Q_ROW_GAP = 4;
function queueRowHeight(host) {
  const first = host.querySelector(".q-row");
  if (!first || typeof first.getBoundingClientRect !== "function") return 0;
  const h = first.getBoundingClientRect().height;
  return Number.isFinite(h) && h > 0 ? h + Q_ROW_GAP : 0;
}
// The last painted window is remembered so an unchanged poll can keep the row nodes:
// rebuilding them drops the DOM identity a double click needs and restarts a drag
// animation on every second.
function setQueueHTML(host, html) {
  if (html === PLY.qHtml) return;
  PLY.qHtml = html;
  host.innerHTML = html;
}
function playerQueueDuration(tracks) {
  const ms = tracks.reduce((total, track) => total + (Number.isFinite(track?.duration_ms) ? Math.max(0, track.duration_ms) : 0), 0);
  return fmtDur(ms);
}
function paintQueueViewport(host, deviceKey, state, connected, center, scrollOnly = false) {
  if (!host) return;
  const q = queueDragView(state) || {};
  const tracks = q.tracks || [];
  const cnt = $("#ply-qcnt");
  // Set the heading before painting: its width can reflow the console height, and
  // centering must measure the viewport it will actually be shown in. A scroll-only
  // repaint keeps the text it already has.
  if (cnt && !scrollOnly) cnt.textContent = `(${playerQueueDuration(tracks)})`;
  if (!tracks.length) {
    PLY.qRange = { from: 0, to: 0 }; PLY.qRowH = 0;
    setQueueHTML(host, playerQueueList(deviceKey, q, connected));
    if (typeof host.classList.toggle === "function") host.classList.toggle("fade", false);
    return;
  }
  const len = tracks.length;
  const rowH = PLY.qRowH || queueRowHeight(host) || Q_ROW_FALLBACK;
  const view = Math.max(1, Math.ceil((host.clientHeight || len * rowH) / rowH));
  const top = Math.floor((host.scrollTop || 0) / rowH);
  const covered = PLY.qRange.to > PLY.qRange.from
    && top >= PLY.qRange.from + 8 && top + view <= PLY.qRange.to - 8;
  if (scrollOnly && covered) return;
  const keep = covered && !center;
  let from = PLY.qRange.from, to = PLY.qRange.to;
  if (!keep) {
    const pos = q.position || 0;
    const anchor = Math.max(0, (center ? pos : top) - Q_BUFFER);
    from = anchor;
    to = Math.min(len, anchor + view + 2 * Q_BUFFER);
  }
  PLY.qRange = { from, to };
  const keepTop = host.scrollTop || 0;
  setQueueHTML(host, playerQueueList(deviceKey, q, connected, from, to));
  const list = host.querySelector(".q-list");
  const paint = (pitch) => {
    if (list && typeof list.style.setProperty === "function") {
      list.style.setProperty("--q-pad-top", (from * pitch) + "px");
      list.style.setProperty("--q-pad-bottom", ((len - to) * pitch) + "px");
    }
    if (center) {
      const inner = host.clientHeight || 0;
      host.scrollTop = inner ? Math.max(0, ((q.position || 0) + 0.5) * pitch - inner / 2) : keepTop;
      const cur = host.querySelector(".q-row.cur");
      if (!inner || !cur || typeof cur.getBoundingClientRect !== "function" || typeof host.getBoundingClientRect !== "function") return;
      // The arithmetic pitch is only an estimate while the console is still
      // animating open, so trim the leftover half-row with live geometry.
      const a = cur.getBoundingClientRect(), b = host.getBoundingClientRect();
      const delta = (a.top + a.bottom) / 2 - (b.top + b.bottom) / 2;
      if (Number.isFinite(delta) && Math.abs(delta) > 1) host.scrollTop += delta;
    } else {
      host.scrollTop = keepTop;
    }
  };
  paint(rowH);
  // Rows are uniform, so a sub-pixel pitch error still drifts thousands of rows
  // down the list; re-derive the spacers from the measured pitch after painting.
  const measured = queueRowHeight(host);
  if (measured && Math.abs(measured - rowH) > 0.05) { PLY.qRowH = measured; paint(measured); }
  if (typeof host.classList.toggle === "function") {
    host.classList.toggle("fade", (host.scrollHeight || 0) > (host.clientHeight || 0) + 4);
  }
}
// 队列行跳播原先只挂在 dblclick 上，而它对鼠标并不牢靠：浏览器要求两次点击落在
// 同一个元素上才发这个事件，队列却是虚拟列表——轮询一改行内容就重建节点，第二次
// 点击落在新元素上，事件根本不来；长按拖拽的 pointer 序列同样会吃掉其中一次。现
// 在自己数：同一设备同一行 320ms 内两次点按即跳播，dblclick 保留作快路径，两条路
// 共用一个收敛点以免重复跳。失败也不再静默——过去用户看到的「没反应」多半就是守
// 卫直接 return，第一次点按仍保持安静，只有双击成立却做不了时才给原因。
const QD_TAP_MS = 320;
let QD_TAP_KEY = "", QD_TAP_IDX = -1, QD_TAP_AT = 0, QD_TAP_TIMER = 0, QD_JUMP_AT = 0;
function queueRowJump(deviceKey, idx) {
  QD_JUMP_AT = Date.now();
  clearTimeout(QD_TAP_TIMER);
  QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0;
  return queueJump(deviceKey, idx);
}
function onQueueRowTap(e) {
  const row = e.target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist")) return;
  if (e.target.closest("button, a, input, select, textarea, label")) return;
  const idx = Number(row.dataset.idx);
  if (!Number.isInteger(idx)) return;
  const now = Date.now();
  if (QD_TAP_IDX !== idx || QD_TAP_KEY !== (PLY.deviceKey || "") || now - QD_TAP_AT >= QD_TAP_MS) {
    QD_TAP_KEY = PLY.deviceKey || ""; QD_TAP_IDX = idx; QD_TAP_AT = now;
    clearTimeout(QD_TAP_TIMER);
    QD_TAP_TIMER = setTimeout(() => { QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0; }, QD_TAP_MS);
    return;
  }
  clearTimeout(QD_TAP_TIMER);
  QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0;
  if (!PLY.deviceKey) { toast(appT("plyQueueTapNoDevice"), "warn"); return; }
  if (row.dataset.connected !== "1") { toast(appT("plyQueueTapDisconnected"), "warn"); return; }
  return queueRowJump(PLY.deviceKey, idx);
}
function onQueueDoubleClick(e) {
  const row = e.target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist") || row.dataset.connected !== "1" || e.target.closest("button, a, input, select, textarea, label")) return;
  const idx = Number(row.dataset.idx);
  if (!Number.isInteger(idx) || !PLY.deviceKey) return;
  e.preventDefault();
  // 快路径与点按计数共用收敛点：刚才那两次点按已经跳过，本次不再重复。
  if (Date.now() - QD_JUMP_AT < QD_TAP_MS) return;
  return queueRowJump(PLY.deviceKey, idx);
}
/* ---- queue row drag reorder ---- */
const Q_HOLD_MS = 180, Q_MOVE_PX = 4, Q_EDGE_PX = 26, Q_EDGE_STEP = 24, Q_POLL_HOLD_MS = 2500;
const Q_FLIP_MS = 140, Q_SETTLE_MS = 160, Q_EASE = "cubic-bezier(.2,.8,.2,1)", Q_LIFT_PX = 12;
const QD = { armed: false, on: false, pointer: 0, idx: -1, at: 0, count: 0, start: 0, y: 0, anchor: 0, pitch: 0,
  touch: false, timer: 0, host: null, until: 0, ghost: null, raf: 0 };
// The permutation is kept apart from the rows so the virtual list can paint any
// window of it, and so a drag can be driven from pointer coordinates alone.
// Played and current rows keep their slots: only QD.start..count-1 permute.
function queueDragOrder() {
  const out = [];
  const start = Math.max(0, Math.min(QD.count, QD.start));
  for (let i = 0; i < start; i++) out.push(i);
  for (let i = start; i < QD.count; i++) if (i !== QD.idx) out.push(i);
  out.splice(Math.max(start, Math.min(QD.count - 1, QD.at)), 0, QD.idx);
  return out;
}
function queueDragView(q) {
  const tracks = (q && q.tracks) || [];
  if (!QD.on || QD.count !== tracks.length) return q;
  const order = queueDragOrder();
  return { ...q, tracks: order.map(i => tracks[i]), position: order.indexOf(queuePosition(q)), dragOrder: order };
}
// Flip the painted rows into `next`: the nodes stay alive, so a neighbour that changed
// slot glides instead of teleporting. Without layout the move simply happens.
function queueFlip(list, rows, next, from) {
  for (const r of rows) if (r.style) { r.style.transition = "none"; r.style.transform = ""; }
  const before = rows.map(r => Number(r.getBoundingClientRect().top));
  for (let k = next.length - 1; k >= 0; k--) list.insertBefore(next[k], list.firstElementChild);
  next.forEach((r, k) => {
    if (r.classList && r.classList.contains("cur")) return;
    const cell = typeof r.querySelector === "function" ? r.querySelector(".q-idx") : null;
    if (cell) cell.textContent = String(from + k + 1);
  });
  const moved = [];
  rows.forEach((r, k) => {
    if (r === QD.ghost || !r.style) return;
    const d = before[k] - Number(r.getBoundingClientRect().top);
    if (!Number.isFinite(d) || Math.abs(d) < 0.5) return;
    r.style.transform = `translateY(${d}px)`;
    moved.push(r);
  });
  const play = () => { QD.raf = 0; for (const r of moved) { r.style.transition = `transform ${Q_FLIP_MS}ms ${Q_EASE}, opacity .12s ease`; r.style.transform = ""; } };
  // Two moves in one frame must not leave the earlier play cancelling the newer invert.
  if (!moved.length || typeof requestAnimationFrame !== "function") play();
  else { if (QD.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(QD.raf); QD.raf = requestAnimationFrame(play); }
}
// A commit or a rebound turns the dragged permutation back into the stored order, so the
// rows are re-numbered. `order` hands back the indexes a refused write never took.
function queueIndexes(host, from, order) {
  const rows = host && typeof host.querySelectorAll === "function" ? Array.prototype.slice.call(host.querySelectorAll(".q-row")) : [];
  rows.forEach((r, k) => { if (r.dataset) r.dataset.idx = String(order ? order[from + k] : from + k); });
}
// Remember the frame the live rows now show: an unchanged poll then skips the write and the
// rows keep the identity a double click and a running animation depend on.
function queueRemember(deviceKey) {
  PLY.qHtml = playerQueueList(deviceKey, S.nodeQueue[deviceKey] || {}, true, PLY.qRange.from || 0, PLY.qRange.to || 0);
}
// Fly the rows back to the stored order after a drag that never became a write.
function queueFlipRestore(host) {
  const list = host && typeof host.querySelector === "function" ? host.querySelector(".q-list") : null;
  const rows = list && typeof list.querySelectorAll === "function" ? Array.prototype.slice.call(list.querySelectorAll(".q-row")) : [];
  if (!list || typeof list.insertBefore !== "function" || rows.length < 2) return false;
  queueFlip(list, rows, rows.slice().sort((a, b) => Number(a.dataset.idx) - Number(b.dataset.idx)), PLY.qRange.from || 0);
  queueIndexes(host, PLY.qRange.from || 0);
  queueRemember(PLY.deviceKey);
  return true;
}
// The lifted row keeps its element so its offset can follow the pointer between slots;
// a rebuild throws it away, so this always reads the live row back out of the list.
function queueGhost(host) {
  const rows = host && typeof host.querySelectorAll === "function" ? host.querySelectorAll(".q-row") : [];
  QD.ghost = Array.prototype.filter.call(rows, r => Number(r.dataset.idx) === QD.idx)[0] || null;
  if (QD.ghost && QD.ghost.classList) QD.ghost.classList.add("q-drag");
  return QD.ghost;
}
// The row already occupies the slot it reached, so the transform only has to carry the
// travel that did not fill a whole slot; that keeps pointer and row together.
function queueLift(host, y) {
  const g = queueGhost(host);
  if (!g || !g.style || !QD.pitch) return;
  const offset = y - QD.anchor - (QD.at - QD.idx) * QD.pitch - (QD.touch ? Q_LIFT_PX : 0);
  g.style.transform = `translateY(${offset}px) scale(1.02)`;
}
function queueDragPaint(host) {
  const view = queueDragView(S.nodeQueue[PLY.deviceKey] || {}) || {};
  const list = typeof host.querySelector === "function" ? host.querySelector(".q-list") : null;
  const rows = list && typeof list.querySelectorAll === "function" ? Array.prototype.slice.call(list.querySelectorAll(".q-row")) : [];
  const from = PLY.qRange.from || 0, to = PLY.qRange.to || 0;
  const html = playerQueueList(PLY.deviceKey, view, true, from, to);
  const want = (view.dragOrder || []).slice(from, to);
  const by = {};
  for (const r of rows) by[Number(r.dataset.idx)] = r;
  // Once the slot crosses the painted window there is nothing left to move, so let the
  // virtual list rebuild the window around the drag and pick the lifted row back up.
  if (!list || typeof list.insertBefore !== "function" || want.length !== rows.length || want.some(i => !by[i])) {
    paintQueueViewport(host, PLY.deviceKey, S.nodeQueue[PLY.deviceKey] || {}, true, false);
    queueGhost(host);
    return;
  }
  // The nodes already show this frame, so only the memory of it is refreshed.
  PLY.qHtml = html;
  queueGhost(host);
  queueFlip(list, rows, want.map(i => by[i]), from);
}
function queueDragRelease() {
  clearTimeout(QD.timer); QD.timer = 0;
  const host = QD.host, ghost = QD.ghost;
  QD.armed = false; QD.on = false; QD.idx = -1; QD.at = 0; QD.count = 0; QD.start = 0; QD.pointer = 0;
  QD.host = null; QD.ghost = null;
  if (ghost && ghost.style && ghost.classList) {
    // The row already sits in the slot it was dropped into, so only the leftover
    // pointer offset has to glide home.
    ghost.style.transition = `transform ${Q_SETTLE_MS}ms ${Q_EASE}`;
    ghost.style.transform = "";
    ghost.classList.remove("q-drag");
  }
  if (!host) return;
  if (host.style && typeof host.style.setProperty === "function") host.style.setProperty("touch-action", "");
  if (host.classList && typeof host.classList.toggle === "function") host.classList.toggle("dragging", false);
}
function queueDragStart() {
  if (!QD.armed || QD.on) return;
  QD.on = true; QD.anchor = QD.y;
  const host = QD.host;
  if (!host) return;
  queueGhost(host);
  // The long press is the commitment point on touch: haptic feedback plus the
  // row already floating under the finger, before any travel is required.
  if (QD.touch) {
    if (typeof navigator !== "undefined" && typeof navigator.vibrate === "function") { try { navigator.vibrate(12); } catch (e) { /* unsupported */ } }
    queueLift(host, QD.y);
  }
  // Touch gestures that were already scrolling must not steal the pointer once
  // the long press wins.
  if (host.style && typeof host.style.setProperty === "function") host.style.setProperty("touch-action", "none");
  if (host.classList && typeof host.classList.toggle === "function") host.classList.toggle("dragging", true);
}
function queueDragHold() {
  QD.timer = 0;
  queueDragStart();
}
function queueDragRow(e, target) {
  if (e.pointerType === "mouse" && e.button) return null;
  if (!target || typeof target.closest !== "function") return null;
  const row = target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist") || row.dataset.connected !== "1") return null;
  if (target.closest("button, a, input, select, textarea, label")) return null;
  const host = row.closest("#ply-qlist"), idx = Number(row.dataset.idx);
  return { row, host, idx };
}
function onQueuePointerDown(e) {
  if (!e) return;
  const hit = queueDragRow(e, e.target);
  if (!hit) return;
  const q = S.nodeQueue[PLY.deviceKey] || {};
  const tracks = q.tracks || [];
  const start = queueReorderStart(q);
  if (!Number.isInteger(hit.idx) || hit.idx < start || hit.idx >= tracks.length || tracks.length - start < 2) return;
  queueDragRelease();
  QD.armed = true; QD.idx = hit.idx; QD.at = hit.idx; QD.count = tracks.length; QD.start = start;
  QD.y = Number(e.clientY) || 0; QD.anchor = QD.y; QD.pointer = e.pointerId;
  QD.touch = e.pointerType !== "mouse"; QD.host = hit.host;
  QD.pitch = queueRowHeight(hit.host) || Q_ROW_FALLBACK;
  if (QD.touch) QD.timer = setTimeout(queueDragHold, Q_HOLD_MS);
}
function queueDragEdge(clientY) {
  const host = QD.host;
  if (!host || typeof host.getBoundingClientRect !== "function") return 0;
  const r = host.getBoundingClientRect(), h = Number(r.height) || Number(host.clientHeight) || 0;
  const top = Number(r.top), bottom = Number(r.bottom);
  if (!h || !Number.isFinite(top) || !Number.isFinite(bottom)) return 0;
  let want = 0;
  if (clientY < top + Q_EDGE_PX) want = -Math.min(Q_EDGE_STEP, Math.ceil(top + Q_EDGE_PX - clientY));
  else if (clientY > bottom - Q_EDGE_PX) want = Math.min(Q_EDGE_STEP, Math.ceil(clientY - (bottom - Q_EDGE_PX)));
  if (!want) return 0;
  const from = Number(host.scrollTop) || 0;
  const to = Math.max(0, Math.min(Math.max(0, (Number(host.scrollHeight) || 0) - h), from + want));
  const applied = to - from;
  if (!applied) return 0;
  host.scrollTop = to;
  // Rows move with the viewport, so the drag anchor travels with them.
  QD.anchor -= applied;
  return applied;
}
function onQueuePointerMove(e) {
  if (!QD.armed || !e || (e.pointerId !== undefined && QD.pointer !== e.pointerId)) return;
  const y = Number(e.clientY) || 0;
  if (!QD.on) {
    const drift = Math.abs(y - QD.y);
    if (drift < Q_MOVE_PX) { if (QD.touch) QD.y = y; return; }
    // A finger that travels before the long press wins is scrolling the list.
    if (QD.touch) { queueDragRelease(); paintPlayerLive(); return; }
    queueDragStart();
  }
  if (typeof e.preventDefault === "function") e.preventDefault();
  queueDragEdge(y);
  const at = Math.max(QD.start, Math.min(QD.count - 1, QD.idx + Math.round((y - QD.anchor) / QD.pitch)));
  if (at !== QD.at) {
    QD.at = at;
    queueDragPaint(QD.host);
  }
  queueLift(QD.host, y);
}
function onQueuePointerUp(e) {
  if (!QD.armed || (e && e.pointerId !== undefined && QD.pointer !== e.pointerId)) return;
  const order = QD.on ? queueDragOrder() : null;
  const moved = QD.idx;
  queueDragRelease();
  // A press that never travelled is a click. Repainting here would rebuild the rows and
  // the browser could no longer pair the two halves into a double click.
  if (order) queueDragCommit(order, moved);
}
function onQueuePointerCancel() {
  const wasOn = QD.on, host = QD.host;
  queueDragRelease();
  if (wasOn && !queueFlipRestore(host)) paintPlayerLive();
}
// A drag that displaced exactly one row (everything else stayed put) is a
// single-item move: the server can fold it under the queue lock and keep the
// cursor anchored, which the whole-table rewrite cannot promise for shuffle
// rows. Multi-row permutations remain a reorder of the visible list.
function queueSingleMove(order, moved) {
  let a = -1, b = -1;
  for (let i = 0; i < order.length; i++) if (order[i] !== i) { if (a < 0) a = i; b = i; }
  if (a < 0) return null;
  if (order[a] === a + 1 && order[b] === a) {
    for (let i = a; i < b; i++) if (order[i] !== i + 1) return null;
    // An adjacent swap has two equivalent descriptions; name the row the user moved.
    return moved === b ? { from: b, to: a } : { from: a, to: b };
  }
  if (order[a] === b) {
    for (let i = a + 1; i <= b; i++) if (order[i] !== i - 1) return null;
    return { from: b, to: a };
  }
  return null;
}
async function queueDragCommit(order, moved) {
  const deviceKey = PLY.deviceKey, q = S.nodeQueue[deviceKey];
  const tracks = (q && q.tracks) || [];
  const pos = queuePosition(q), start = queueReorderStart(q);
  const valid = Array.isArray(order) && order.length === tracks.length
    && order.every(i => Number.isInteger(i) && i >= 0 && i < tracks.length)
    && new Set(order).size === tracks.length
    && order.slice(0, start).every((i, v) => i === v)
    && order.slice(start).every(i => i >= start);
  if (!valid || order.every((i, v) => i === v)) { paintPlayerLive(); return; }
  const target = tracks.length === order.length && tracks.every(t => t && t.track_id) ? requirePlaybackDevice(deviceKey) : null;
  if (!target) { paintPlayerLive(); return; }
  const position = order.indexOf(pos);
  S.nodeQueue[deviceKey] = { ...q, tracks: order.map(i => tracks[i]), position };
  QD.until = Date.now() + Q_POLL_HOLD_MS;
  // The rows already sit in the committed order, so hand them the new indexes and remember
  // that frame; a repaint would rebuild them and cut the settle glide in half.
  queueIndexes($("#ply-qlist"), PLY.qRange.from || 0);
  queueRemember(deviceKey);
  paintPlayerLive();
  const mv = queueSingleMove(order, moved);
  try {
    const body = mv ? { ...mv, device_key: deviceKey }
      : { track_ids: order.map(i => tracks[i].track_id), position, device_key: deviceKey };
    const r = mv ? await api("POST", `/nodes/${enc(target.id)}/queue/move`, body)
      : await api("PUT", `/nodes/${enc(target.id)}/queue`, body);
    const next = mv && r ? r.queue : r;
    // The write answers with the stored queue, so polling may take over again.
    if (next && Array.isArray(next.tracks)) { S.nodeQueue[deviceKey] = next; QD.until = 0; }
  } catch (e) {
    toast(e.message, "err");
    S.nodeQueue[deviceKey] = q;
    QD.until = 0;
    // Hand the rows their old indexes and fly them back instead of painting over them, so
    // the refusal reads as a rebound.
    queueIndexes($("#ply-qlist"), PLY.qRange.from || 0, order);
    if (queueFlipRestore($("#ply-qlist"))) return;
  }
  if (PLY.deviceKey === deviceKey) paintPlayerLive();
}

function plyHandoffTargets() {
  const sourceKey = PLY.deviceKey;
  return PB.devices.filter(d => {
    const key = playbackDeviceKey(d);
    return key && key !== sourceKey && availablePlaybackDevice(key);
  });
}
function plyHandoffToggle() {
  if (PLY.handoffBusy) return;
  PLY.handoffOpen = !PLY.handoffOpen;
  paintPlayerHandoff();
  paintPlayerLive();
}
function paintPlayerHandoff() {
  const box = $("#ply-handoff"); if (!box) return;
  box.classList.toggle("hidden", !PLY.handoffOpen);
  if (!PLY.handoffOpen) { box.innerHTML = ""; return; }
  const targets = plyHandoffTargets();
  box.innerHTML = `<div class="ply-handoff-head">${appT("plyHandoffTitle")}</div>
    <div class="f-hint">${appT("plyHandoffHint")}</div>
    ${targets.length ? `<div class="ply-handoff-list">${targets.map(d => {
      const key = playbackDeviceKey(d), node = PB.nodes.find(n => n.node_id === d.node_id);
      return `<button type="button" class="ply-handoff-row" data-act="ply-handoff-pick" data-id="${esc(key)}" ${PLY.handoffBusy ? "disabled" : ""}>
        ${icon("speaker", 16)}<span class="q-info"><span class="q-title truncate">${esc(playbackDeviceLabel(d))}</span><span class="q-sub txt-faint truncate">${esc(node?.alias || d.node_id)} · ${esc(key)}</span></span>${icon("chevR", 14)}
      </button>`;
    }).join("")}</div>` : empty("speaker", appT("plyHandoffNone"), "", true)}`;
}
async function plyHandoffPick(rawKey) {
  const sourceKey = PLY.deviceKey, targetKey = String(rawKey || "");
  if (!sourceKey || !targetKey || targetKey === sourceKey || PLY.handoffBusy) return;
  const source = requirePlaybackDevice(sourceKey), target = requirePlaybackDevice(targetKey);
  if (!source || !target) return;
  const p = S.play[sourceKey] || {}, q = S.nodeQueue[sourceKey] || {};
  if (!p.session_id && !(q.tracks || []).length) { toast(appT("plyHandoffEmpty"), "warn"); return; }
  const name = playbackDeviceLabel(target.device);
  const ok = await confirmDlg({
    title: appT("plyHandoffConfirmTitle", { name }),
    message: appT("plyHandoffConfirmMessage", { name }),
    okText: appT("plyHandoffGo")
  });
  if (!ok || PLY.deviceKey !== sourceKey || !$("#ply-body")) return;
  await plyHandoffGo(sourceKey, targetKey);
}
async function plyHandoffGo(sourceKey, targetKey) {
  if (PLY.handoffBusy || PLY.deviceKey !== sourceKey) return;
  const source = requirePlaybackDevice(sourceKey), target = requirePlaybackDevice(targetKey);
  if (!source || !target) return;
  const p = S.play[sourceKey] || {}, q = S.nodeQueue[sourceKey] || {};
  if (!p.session_id && !(q.tracks || []).length) { toast(appT("plyHandoffEmpty"), "warn"); return; }
  PLY.handoffBusy = true; PLY.handoffOpen = false;
  paintPlayerHandoff(); paintPlayerLive();
  try {
    const r = await api("POST", "/playback/handoff", {
      source_device_key: sourceKey,
      target_device_key: targetKey,
      session_id: p.session_id || "",
      allow_replace: true
    });
    if (r && r.status) S.play[targetKey] = r.status;
    if (r && r.queue) S.nodeQueue[targetKey] = r.queue;
    toast(appT("plyHandoffDone", { name: playbackDeviceLabel(target.device) }), "ok");
    if (PLY.deviceKey === sourceKey && $("#ply-body")) await openPlayer(targetKey);
    else if (PB.deviceKey === sourceKey) await selectPlayerBar(targetKey);
  } catch (e) {
    toast(e.message, "err");
    await refreshPlayerBar();
    if (PLY.deviceKey === sourceKey) PLY.handoffOpen = true;
  } finally {
    PLY.handoffBusy = false;
    if (PLY.deviceKey === sourceKey) { paintPlayerHandoff(); paintPlayerLive(); }
  }
}

function paintPlayerAddToggle() {
  const b = $("#ply-add-toggle"); if (!b) return;
  b.classList.toggle("active", PLY.addOpen);
  b.setAttribute("aria-expanded", String(PLY.addOpen));
  b.innerHTML = `${icon(PLY.addOpen ? "minus" : "plus", 12)} ${appH("m870")}`;
}
function plyAddToggle() {
  PLY.addOpen = !PLY.addOpen;
  const box = $("#ply-add"); if (box) box.classList.toggle("hidden", !PLY.addOpen);
  paintPlayerAddToggle();
  if (PLY.addOpen) {
    // The first paged window is pulled when the panel actually opens, never
    // when the player modal does: opening the player no longer touches the
    // library at all.
    const win = PLY.addWin;
    if (PLY.addTab === "tracks" && !win.loaded && !win.busy && !win.error) plyAddLoad();
    paintPlayerAddPanel(); const s = $("#ply-add-search"); if (s && PLY.addTab === "tracks") s.focus();
  }
}
function plyAddTab(tab) {
  if (tab !== "tracks" && tab !== "playlists") return;
  PLY.addTab = tab;
  paintPlayerAddPanel();
  if (tab === "tracks") $("#ply-add-search")?.focus();
}
function paintPlayerAddPanel() {
  const playlists = PLY.addTab === "playlists";
  $("#ply-add-tracks")?.classList.toggle("hidden", playlists);
  $("#ply-add-playlists")?.classList.toggle("hidden", !playlists);
  for (const [tab, id] of [["tracks", "#ply-add-tab-tracks"], ["playlists", "#ply-add-tab-playlists"]]) {
    const b = $(id); if (!b) continue;
    const on = tab === PLY.addTab;
    b.classList.toggle("active", on); b.setAttribute("aria-selected", String(on));
  }
  if (playlists) paintPlayerAddPlaylists(); else paintPlayerAddList();
}
// Paged library window for the 单曲 tab: reuses /library/browse?category=tracks
// (page_size caps at 200, the same ceiling the old client-side slice applied).
// The search box forwards its query to the server with a 300ms debounce, so a
// 29 MB full-library dump never crosses the wire just to fill a checklist.
async function plyAddLoad(more = false) {
  const win = PLY.addWin;
  const q = win.q, seq = ++win.seq;
  if (!more) { win.items = []; win.total = 0; win.loaded = false; }
  win.busy = true; win.error = false;
  paintPlayerAddList();
  const page = more ? Math.floor(win.items.length / ADD_PAGE_SIZE) + 1 : 1;
  try {
    const r = await api("GET", "/library/browse?" + new URLSearchParams({
      category: "tracks", page: String(page), page_size: String(ADD_PAGE_SIZE),
      field: "all", sort: "name", direction: "asc", q
    }));
    if (seq !== win.seq) return;
    const items = ((r && r.items) || []).map(i => i && i.track).filter(t => t && t.id && t.decodable);
    if (more) {
      const seen = new Set(win.items.map(t => t.id));
      win.items = win.items.concat(items.filter(t => !seen.has(t.id)));
    } else {
      const seen = new Set();
      win.items = items.filter(t => !seen.has(t.id) && seen.add(t.id));
    }
    win.total = Number(r && r.total) || win.items.length;
    win.loaded = true;
  } catch (e) {
    if (seq !== win.seq) return;
    win.error = true;
  } finally {
    if (seq === win.seq) { win.busy = false; paintPlayerAddList(); }
  }
}
function plyAddCnt() {
  const win = PLY.addWin;
  const cnt = $("#ply-add-cnt");
  const left = Math.max(0, (Number(win.total) || 0) - win.items.length);
  if (cnt) cnt.textContent = appT("m883", { count: appN(PLY.addSel.size), count2: win.error || left <= 0 ? "" : appT("plyAddMoreHint", { count: appN(left) }) });
  const go = $("#ply-add-go");
  if (go) {
    go.disabled = PLY.addBusy || !PLY.addSel.size;
    go.innerHTML = `${icon(PLY.addBusy ? "refresh" : "plus", 14)} ${appH(PLY.addBusy ? "m829" : "m811")}`;
  }
}
async function loadAddPlaylists() {
  try { const pl = await api("GET", "/playlists"); S.playlists = Array.isArray(pl) ? pl : []; S.playlistsError = false; }
  catch (e) { S.playlistsError = true; }
}
// Library changes (device inventory invalidation, mount add/remove, scan
// completion surfacing through the devices stream) drop every track window:
// the paged rows and the metadata index are snapshots, not sources of truth.
function invalidateTrackWindows() {
  clearTimeout(PLY.addTimer);
  const win = PLY.addWin;
  win.seq++;
  win.items = []; win.total = 0; win.loaded = false; win.busy = false; win.error = false;
  S.tracks = []; S.tracksError = false;
  if (PLY.addOpen && PLY.addTab === "tracks" && $("#ply-add-list")) plyAddLoad();
}
function paintPlayerAddList() {
  const el = $("#ply-add-list"); if (!el) return;
  const win = PLY.addWin;
  if (win.error && !win.items.length) {
    el.innerHTML = empty("alert", appT("plyAddTracksLoadFailed"), `<button class="btn primary sm" data-act="ply-add-retry" data-tab="tracks">${icon("refresh", 14)} ${appH("m072")}</button>`, true);
    plyAddCnt();
    return;
  }
  if (!win.items.length && win.busy) {
    el.innerHTML = empty("refresh", I18n.t("features.loading"), "", true);
    plyAddCnt();
    return;
  }
  const rows = win.items.map(t => `
    <label class="ply-add-row ${PLY.addSel.has(t.id) ? "sel" : ""}">
      <input type="checkbox" data-change="ply-add-sel" data-id="${esc(t.id)}" ${PLY.addSel.has(t.id) ? "checked" : ""}>
      <span class="q-info">
        <span class="q-title truncate">${esc(t.title || t.id)}</span>
        <span class="q-sub txt-faint">${esc([t.artist, t.album].filter(Boolean).join(" · ") || "—")} · ${esc(t.codec || "?")}${t.duration_ms ? " · " + fmtDur(t.duration_ms) : ""}</span>
      </span>
    </label>`).join("");
  const more = win.total > win.items.length
    ? `<div class="acts mt4"><button type="button" class="btn xs ghost" data-act="ply-add-more" ${win.busy ? "disabled" : ""}>${icon("plus", 12)} ${appH("plyAddMore")}</button></div>` : "";
  el.innerHTML = rows || more ? rows + more : empty("search", appT("m884"), "", true);
  plyAddCnt();
}
function paintPlayerAddPlaylists() {
  const el = $("#ply-add-playlists"); if (!el) return;
  if (S.playlistsError && !S.playlists.length) {
    el.innerHTML = empty("alert", appT("plyAddPlaylistsLoadFailed"), `<button class="btn primary sm" data-act="ply-add-retry" data-tab="playlists">${icon("refresh", 14)} ${appH("m072")}</button>`, true);
    return;
  }
  el.innerHTML = S.playlists.length ? `<div class="ply-add-list">` + S.playlists.map(pl => `
    <div class="ply-add-row">
      <span class="q-info">
        <span class="q-title truncate">${esc(pl.name || pl.id)}</span>
        <span class="q-sub txt-faint">${appT("m867", { count: appN(Number(pl.count) || 0) })}</span>
      </span>
      <button type="button" class="btn xs ghost" data-act="ply-add-playlist" data-id="${esc(pl.id)}" ${PLY.addBusy ? "disabled" : ""}>${appH("m811")}</button>
    </div>`).join("") + `</div>` : empty("layers", appT("plyNoPlaylists"), "", true);
}
async function plyAddTracks(ids) {
  const deviceKey = PLY.deviceKey;
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PLY.addBusy || !ids.length) return;
  PLY.addBusy = true; paintPlayerAddList(); paintPlayerAddPlaylists();
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/queue/batch`, { track_ids: ids, next: false, device_key: deviceKey });
    toast(appT("m885", { count: appN(ids.length), value: r && r.session_id ? appT("m832") : "" }), "ok");
    if (PLY.deviceKey === deviceKey) { PLY.addSel.clear(); paintPlayerAddList(); }
    await refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
  finally {
    PLY.addBusy = false;
    if (PLY.deviceKey === deviceKey) { paintPlayerAddList(); paintPlayerAddPlaylists(); }
  }
}
async function plyAddGo() {
  await plyAddTracks(Array.from(PLY.addSel));
}
async function plyAddPlaylist(plID) {
  const deviceKey = PLY.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target || !plID || PLY.addBusy) return;
  let d;
  try { d = await api("GET", `/playlists/${enc(plID)}`); } catch (e) { toast(e.message, "err"); return; }
  if (PLY.deviceKey !== deviceKey) return;
  const ids = (d.items || []).filter(t => !t.missing && t.decodable !== false).map(t => t.track_id);
  if (!ids.length) { toast(appT("m886"), "warn"); return; }
  await plyAddTracks(ids);
}
function plySaveQueue() {
  const deviceKey = PLY.deviceKey, q = S.nodeQueue[deviceKey];
  const ids = ((q && q.tracks) || []).map(t => t.track_id);
  if (!ids.length) { toast(appT("m889"), "warn"); return; }
  openPlNew(ids, deviceKey);
}

/* ================= ACTION MAP ================= */
const ACT = {
  "nav": ds => setView(ds.view),
  "bell": () => openAlerts(),
  "refresh-view": () => {
    if (S.view === "devices") { invalidateDeviceInventory(); return refreshDeviceInventory(); }
    return S.view === "overview" ? Promise.all([refreshOverview(), refreshListening(true)]) : refreshFor(S.view);
  },
  "goto-add-node": () => { setView("nodes"); openWizard(); },
  "goto-keys": () => { closeModal(); closeDrawer(); setView("keys"); },
  "modal-close": () => closeModal(),
  "modal-backdrop": (ds, el, e) => { if (e.target === el) closeModal(); },
  "drawer-close": () => closeDrawer(),
  "drawer-backdrop": (ds, el, e) => { if (e.target === el) closeDrawer(); },
  "confirm-ok": () => closeConfirm(true),
  "confirm-cancel": () => closeConfirm(false),
  "confirm-backdrop": (ds, el, e) => { if (e.target === el) closeConfirm(false); },
  "toast-close": ds => removeToast(ds.tid),
  "toast-undo": ds => { const fn = toastUndos.get(ds.tid); removeToast(ds.tid); return fn ? fn() : undefined; },
  "node-open": ds => openNodeDrawer(ds.id),
  "node-config": ds => openConfig(ds.id),
  "node-os": ds => openOsDrawer(ds.id),
  "node-net": ds => openNetDrawer(ds.id),
  "node-console": ds => openConsole(ds.id),
  "node-auth": ds => nodeAuth(ds.id, false),
  "node-revoke": ds => nodeAuth(ds.id, true),
  "nd-filter": ds => { S.nodeFilter = ds.f; paintNodes(); },
  "nd-sort": ds => { const k = ds.key; if (S.nodeSort.key === k) S.nodeSort.dir *= -1; else { S.nodeSort.key = k; S.nodeSort.dir = 1; } paintNodeTable(); },
  "nd-clear-sel": () => { S.sel.clear(); paintNodes(); },
  "bulk-auth": () => bulkAuth(false),
  "bulk-revoke": () => bulkAuth(true),
  "bulk-delete": () => bulkDelete(),
  "wz-open": () => openWizard(),
  "wz-next": () => wzNext(),
  "wz-back": () => {
    if (WZ.method === "ssh") {
      stopPoll("wz:job"); stopPoll("wz:token"); stopPoll("wz:cd");
      WZ.jobId = ""; WZ.job = null; WZ.sshInfo = null; WZ.sshCred = null;
    }
    WZ.step = 1; renderWizard();
  },
  "wz-reissue": () => wzReissue(),
  "wz-method": ds => { wzSync(); WZ.method = ds.v; WZ.sshInfo = null; WZ.sshCred = null; renderWizard(); },
  "wz-ssh-probe": () => wzSshProbe(),
  "wz-ssh-reset": () => { wzSync(); WZ.sshInfo = null; WZ.sshCred = null; renderWizard(); },
  "wz-ssh-install": () => wzSshInstall(),
  "wz-ssh-retry": () => wzSshRetry(),
  "wz-copy-token": async () => { toast(await copyText(WZ.token) ? appT("m890") : appT("m891"), "ok"); },
  "wz-copy-cmd": async () => { const ok = await copyText(installCmd()); toast(ok ? (WZ.arch === "android" ? appT("m892") : appT("m893")) : appT("m891"), "ok"); },
  // The upgrade command is what the payload carried, so it is copied rather than retyped:
  // the drawer must never offer a command the server did not name.
  "tc-copy-apt": async ds => {
    const cmd = ((S.nodeSystem[ds.id] || {}).packages || {}).upgrade_command || "";
    if (!cmd) return toast(appT("m891"), "err");
    toast(await copyText(cmd) ? appT("m890") : appT("m891"), "ok");
  },
  "wz-auth": async ds => { try { await api("POST", `/nodes/${enc(ds.id)}/authorize`); toast(appT("m894"), "ok"); refreshCurrent(); } catch (e) { toast(e.message, "err"); } },
  "wz-config": ds => { closeModal(); openConfig(ds.id); },
  "wz-console": ds => { closeModal(); openConsole(ds.id); },
  "wz-detail": ds => { closeModal(); openNodeDrawer(ds.id); },
  "os-check": () => runOsCommand("os-check"),
  "os-upgrade": () => runOsCommand("os-upgrade"),
  "net-run": () => runNetdiag(),
  "cfg-off": ds => cfgOffStep(Number(ds.d) || 0),
  "cfg-save": () => cfgSave(),
  "cfg-delete": () => cfgDelete(),
  "cfg-auth": () => cfgAuth(false),
  "cfg-revoke": () => cfgAuth(true)
};
Object.assign(ACT, {
  "app-open": ds => openAppModal(ds.id),
  "app-create": () => openCreateApp(),
  "app-create-submit": () => submitCreateApp(),
  "app-upload": ds => openUpload(ds.id),
  "app-import-local": ds => openImportLocal(ds.id),
  "app-import-local-submit": ds => submitImportLocal(ds.id),
  "up-submit": () => submitVersion(),
  "ver-ban": ds => verBan(ds),
  "ver-del": ds => verDel(ds),
  "bom-new": () => openBomEditor(),
  "bom-edit": ds => openBomEditor(ds.id, ds.ver),
  "bom-validate": ds => bomValidate(ds),
  "bom-publish": ds => bomPublish(ds),
  "bom-export": ds => bomExport(ds),
  "bom-rollback": ds => bomRollback(ds),
  "bom-delete": ds => bomDelete(ds),
  "bom-ver-delete": ds => bomDeleteVersion(ds),
  "bom-history": ds => openBomHistory(ds.id),
  "bom-hist": ds => bomHistAct(ds),
  "bom-import": () => openBomImport(),
  "bom-import-submit": () => submitBomImport(),
  "bom-report-close": () => { const el = $("#bom-report"); if (el) el.innerHTML = ""; },
  "bom-row-add": () => bomRowAdd(),
  "bom-row-del": ds => bomRowDel(Number(ds.i)),
  "bom-save-ed": () => bomSave(false).catch(e => { const el = $("#bom-ed-err"); if (!el || !el.innerHTML) toast(e.message, "err"); }),
  "bom-validate-ed": () => bomValidateEd(),
  "bom-publish-ed": () => bomPublishEd(),
  "apt-sources": () => openAptSources(),
  "apt-src-add": () => submitAptSource(),
  "apt-src-del": ds => aptSrcDel(ds.id),
  "job-open": ds => openJobDrawer(ds.id),
  "job-advance": ds => jobAdvance(ds.id),
  "job-rb-complete": ds => jobRbComplete(ds.id),
  "upd-check": () => updCheck(),
  "upd-apply": () => updApply(),
  "upd-converge": () => updConverge(),
  "upd-retry": ds => updRetry(ds.id),
  "lic-open": () => openLicenseActivate(),
  "lic-submit": () => licSubmit(),
  "lic-receipt": () => download("/license/receipt", "license-receipt.txt"),
  "key-import": () => openKeyImport(),
  "key-import-submit": () => keyImportSubmit(),
  "key-trust": ds => keyTrust(ds.id),
  "audit-export": ds => auditExport(ds.fmt),
  "audit-filter": ds => {
    if (drawerCtx && drawerCtx.kind === "audit") {
      const wasTelemetry = AUD.filter === "telemetry";
      AUD.filter = ds.f;
      // Crossing between operations and telemetry changes which rows the server
      // selects; narrowing to one group only changes what this page renders.
      if ((ds.f === "telemetry") !== wasTelemetry) auditLoad(false); else paintAuditDrawer();
    } else { S.auditFilter = ds.f; paintAudit(); }
  },
  "audit-more": () => auditMore(),
  "audit-drawer": () => openAuditDrawer(),
  "alert-scan": () => alertScan(),
  "alert-ack-all": () => alertAckAll(),
  "alert-filter": ds => { S.alertFilter = ds.f; paintAlerts(); },
  "alert-ack": ds => alertAct(ds.id, "ack"),
  "alert-resolve": ds => alertAct(ds.id, "resolve"),
  "lib-add-submit": () => submitMountAdd(),
  "lib-refresh": () => libRefresh(),
  "lib-mount": ds => libMountAct(ds.id, "mount"),
  "lib-unmount": ds => libMountAct(ds.id, "unmount"),
  "lib-scan": ds => libMountAct(ds.id, "scan"),
  "lib-scan-full": ds => libMountAct(ds.id, "scan-full"),
  "lib-archive": ds => libArchive(ds.id),
  "lib-delete": ds => libDelete(ds.id),
  "ov-goto": ds => { S.libTab = ds.tab || "albums"; setView("library"); },
  "ov-sys-toggle": () => { S.sysOpen = !S.sysOpen; paintSysStrip(); },
  "ov-days": ds => ovSetDays(Number(ds.days)),
  "ov-retry": () => refreshListening(true),
  "ov-library-retry": () => refreshOverview(),
  "ov-more": ds => { if (ds.kind === "recent") { OV.recentMore = !OV.recentMore; } else { OV.addedMore = !OV.addedMore; } paintOvRecent(); },
  "ov-recent-tab": ds => { OV.recentTab = ds.tab === "added" ? "added" : ds.tab === "top" ? "top" : "recent"; OV.recentMore = false; OV.addedMore = false; paintOvRecent(); },
  "ov-resume": () => ovResumePlay(),
  "ov-history-open": () => { HIST.open = true; histLoad(true); },
  "ov-hist-back": () => { HIST.open = false; paintOvRecent(); },
  "ov-hist-more": () => histLoad(false),
  "ov-hist-retry": () => histLoad(true),
  "ov-hist-pin": ds => histPin(ds.track),
  "ov-hist-hide": ds => histHide(ds.id),
  "album-open": ds => openAlbumPageFromKey(ds.ak),
  "album-page-back": () => {
    // 页面层记的就是同一份来源，所以按钮和返回键必须走同一条路；没有层可退时
    // （专辑页是被别处直接点亮的）才退回来源本身。
    if (navPopPage()) return;
    const from = ALB.origin; albumPageReset(); if (from) return detailRestore(from); if (S.view === "library") { if (typeof renderSidebarNav === "function") renderSidebarNav(); return refreshLibraryBrowser(); } setView("library");
  },
  "album-page-retry": () => refreshLibraryBrowser(),
  "album-page-push": () => { const ids = ALB.tracks.filter(t => t.decodable).map(t => t.id); if (ids.length) openPushPicker({ trackIDs: ids, label: [ALB.album, artistLabel(ALB.artist)].filter(Boolean).join(" · ") }); },
  "album-artist-open": ds => { if (ds.name && typeof openArtistAlbums === "function") return openArtistAlbums(ds.name); },
  "album-cover-zoom": ds => { if (ds.hash) openModal(`${icon("disc", 18)} ${appH("m958")}`, `<img class="album-zoom-img" src="${esc(coverURL(ds.hash, 640))}" alt="">`, `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button>`); },
  "album-sel-toggle": () => {
    const playable = ALB.tracks.filter(t => t.decodable);
    if (albumSelToggle(playable.length, ALB.sel.size).all) ALB.sel.clear();
    else playable.forEach(t => ALB.sel.add(t.id));
    paintAlbumSelection();
  },
  "album-sel-invert": () => { ALB.tracks.filter(t => t.decodable).forEach(t => { if (ALB.sel.has(t.id)) ALB.sel.delete(t.id); else ALB.sel.add(t.id); }); paintAlbumSelection(); },
  "album-sel-pl": () => {
    const ids = ALB.tracks.filter(t => t.decodable && ALB.sel.has(t.id)).map(t => t.id);
    if (ids.length) return openPlPicker(ids);
  },
  "album-sel-push": () => {
    const ids = ALB.tracks.filter(t => t.decodable && ALB.sel.has(t.id)).map(t => t.id);
    if (ids.length) openPushPicker({ trackIDs: ids, label: [ALB.album, artistLabel(ALB.artist)].filter(Boolean).join(" · ") });
  },
  "album-copies-toggle": () => {
    // The album page is re-read rather than filtered in memory: the counted number in
    // the header belongs to the server, and only the server knows which rows carry a
    // stamp twin.
    ALB.copies = !ALB.copies; ALB.sel.clear();
    return albumPageLoad();
  },
  "album-open-folder": () => {
    const folder = albumPageFolder(ALB.tracks);
    if (!folder) { toast(lbT("libFolderUnavailable"), "warn"); return; }
    const sourceID = folder.sourceID;
    const source = albumSourceRecord(sourceID);
    const frames = albumFolderFrames(sourceID, albumSourceName(source, sourceID), folder.directory, albumFolderLive(source));
    // 这一跳把内容区整个交给了文件夹，先把专辑页存进返回栈，否则回去的路就断了。
    navPushPage(navLocation());
    S.libTab = "folders"; albumPageReset(); LB.sel.clear(); LB.liveSel.clear();
    const state = lbState();
    state.frames = frames;
    const sourceFrame = frames[1];
    if (!source) {
      const pending = albumSourceLookup(sourceID);
      if (pending) pending.then(found => {
        if (!found) return;
        const folders = LB.states && LB.states.folders;
        if (!folders || !Array.isArray(folders.frames) || !folders.frames.includes(sourceFrame)) return;
        const upgraded = albumFolderAdoptSource(folders.frames, sourceID, found);
        if (S.view !== "library" || S.libTab !== "folders") return;
        if (upgraded) return refreshLibraryBrowser();
        paintLibraryBrowserHeader();
      });
    }
    if (S.view === "library") { if (typeof renderSidebarNav === "function") renderSidebarNav(); return refreshLibraryBrowser(); }
    setView("library");
  },
  "album-track-play": ds => { const t = ALB.tracks.find(x => x.id === ds.id); if (t && t.decodable) openPushPicker({ trackIDs: [t.id], track: { id: t.id, title: t.title, artist: t.artist, album: t.album, codec: t.codec, mqa: t.mqa, duration_ms: t.duration_ms }, label: ALB.album }); },
  "artist-albums": ds => { if (typeof openArtistAlbums === "function") openArtistAlbums(ds.name || ""); },
  "album-push": ds => albumPush(ds.ak),
  "album-track-pl": ds => openPlPicker([ds.id]),
  "pl-new": () => openPlNew([]),
  "pl-new-submit": () => plNewSubmit(),
  "pl-pick": ds => plPick(ds.id),
  "pl-pick-new": () => openPlNew(PLPICK.ids),
  "pl-open": ds => openPlaylistPage(ds.id),
  "pl-page-back": () => closePlaylistPage(),
  "pl-page-retry": () => playlistPageLoad(),
  "pl-page-add": () => { toast(appT("plPageAddHint"), "info"); return openLibraryTab("tracks"); },
  "pl-item-send": ds => plItemSend(Number(ds.i)),
  "pl-push": ds => openPlPush(ds.id),
  "pl-item-up": ds => plItemMove(Number(ds.i), -1),
  "pl-item-down": ds => plItemMove(Number(ds.i), 1),
  "pl-item-del": ds => plItemDel(Number(ds.i)),
  "pl-rename": ds => openPlRename(ds.id),
  "pl-rename-submit": ds => plRenameSubmit(ds.id),
  "pl-delete": ds => plDelete(ds.id),
  "track-play": ds => openTrackPlay(ds.id),
  "pp-pick": ds => { if (availablePlaybackDevice(ds.id, TP.devices)) { TP.sel = ds.id; TP.picked = true; paintTrackPlay(); } },
  "pp-group": ds => { if (TP.collapsed.has(ds.id)) TP.collapsed.delete(ds.id); else TP.collapsed.add(ds.id); paintTrackPlay(); },
  "pp-refresh": () => refreshPushDevices(),
  "tp-goto-nodes": () => { closeModal(); setView("nodes"); },
  "track-play-go": () => trackPlayGo(),
  "play-stop": ds => playStop(ds.id),
  "pb-device-pick": ds => { closeSleepPopovers(); return selectPlayerBar(ds.deviceKey || ""); },
  "ply-device-pick": ds => { closeSleepPopovers(); return selectPlayerBar(ds.deviceKey || ""); },
  "sleep-set": ds => sleepSet(ds.id, Number(ds.min) || 0),
  "sleep-cancel": ds => sleepCancel(ds.id),
  "queue-prev": ds => queueMove(ds.id, "prev"),
  "queue-next": ds => queueMove(ds.id, "next"),
  "queue-jump": ds => queueJump(ds.id, parseInt(ds.idx, 10)),
  "queue-remove": ds => queueRemove(ds.id, parseInt(ds.idx, 10)),
  "ply-clear": ds => plyClear(ds.id),
  "queue-clear-all": ds => queueClear(ds.id),
  "queue-clear-pending": ds => queueClearPending(ds.id),
  "track-enqueue-go": () => trackEnqueueGo(),
  "track-next-go": () => trackEnqueueGo(true),
  "play-pause": ds => playPause(ds.id),
  "ply-artist-open": ds => openLibraryArtist(ds.name || ""),
  "ply-album-open": ds => openLibraryAlbum(ds.artist || "", ds.album || ""),
  "ply-genre-open": ds => openLibraryGenre(ds.name || ""),
  "ply-year-open": ds => openLibraryYear(ds.name || ""),
  "ply-add-toggle": () => plyAddToggle(),
  "ply-add-retry": async ds => {
    if (ds.tab === "playlists") { await loadAddPlaylists(); paintPlayerAddPlaylists(); }
    else { await plyAddLoad(); }
  },
  "ply-add-more": () => plyAddLoad(true),
  "ply-add-tab": ds => plyAddTab(ds.tab),
  "ply-add-playlist": ds => plyAddPlaylist(ds.id),
  "ply-add-go": () => plyAddGo(),
  "ply-handoff-toggle": () => plyHandoffToggle(),
  "ply-handoff-pick": ds => plyHandoffPick(ds.id),
  "pb-mode-set": async ds => {
    const inConsole = !!$("#ply-body") && !!PLY.deviceKey;
    const deviceKey = inConsole ? PLY.deviceKey : PB.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target || !ds.mode) return;
    const def = PB_MODES.find(x => x[0] === ds.mode) || PB_MODES[0];
    try {
      const r = await api("POST", `/nodes/${enc(target.id)}/queue/mode`, { mode: ds.mode, device_key: deviceKey });
      if (r && Array.isArray(r.tracks)) S.nodeQueue[deviceKey] = r;
      else if (S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].mode = ds.mode;
      if (ds.mode === "shuffle") toast(appT("plyShuffleLocked"), "ok");
      else toast(appT("queueModeChanged", { mode: appT(def[2]) }), "ok");
      closeSleepPopovers();
      await refreshPlayerBar();
      if (inConsole && PLY.deviceKey === deviceKey) paintPlayerLive();
    } catch (e) { toast(e.message, "err"); paintPlayerBar(); }
  },
  "ply-save": () => plySaveQueue()
});

/* ================= CHANGE MAP ================= */
const CHG = {
  "pb-seek": el => playerBarRangeChange(el, false),
  "pb-volume": el => playerBarRangeChange(el, true),
  "node-sel": (el, ds) => { if (el.checked) S.sel.add(ds.id); else S.sel.delete(ds.id); paintBulkBar(); paintNodeTable(); },
  "node-sel-all": el => { const list = listNodes().filter(n => !n.local); list.forEach(n => { if (el.checked) S.sel.add(n.node_id); else S.sel.delete(n.node_id); }); paintNodes(); },
  "os-pkg": (el, ds) => { if (el.checked) OSC.sel.add(ds.name); else OSC.sel.delete(ds.name); repaintOs(); },
  "os-pkg-all": el => { const pkgs = (OSC.state && OSC.state.packages) || []; pkgs.forEach(p => { if (el.checked) OSC.sel.add(p.name); else OSC.sel.delete(p.name); }); repaintOs(); },
  "cfg-bom": () => paintCfgDrift(),
  "tc-dev-act": async (el, ds) => {
    try {
      await api("POST", `/nodes/${enc(ds.id)}/devices/${enc(ds.hw)}/activate`, { enabled: el.checked });
      await refreshTerminalCenter();
      if (typeof refreshPlayerBar === "function") await refreshPlayerBar();
    } catch (e) { el.checked = !el.checked; toast(e.message, "err"); }
  },
  "ply-seek": async el => {
    PLY.dragging = false;
    const deviceKey = PLY.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target) return;
    try { await api("POST", `/nodes/${enc(target.id)}/seek`, { position_ms: Number(el.value), device_key: deviceKey }); }
    catch (e) { toast(e.message, "err"); }
    refreshPlayerBar();
  },
  "ply-volume": async el => {
    PLY.volDrag = false;
    const deviceKey = PLY.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target) return;
    try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: Number(el.value), device_key: deviceKey }); }
    catch (e) { toast(e.message, "err"); }
    refreshPlayerBar();
  },
  "ply-add-sel": (el, ds) => {
    if (el.checked) PLY.addSel.add(ds.id); else PLY.addSel.delete(ds.id);
    const row = el.closest(".ply-add-row"); if (row) row.classList.toggle("sel", el.checked);
    plyAddCnt();
  },
  "ver-lc": (el, ds) => verLifecycle(ds, el.value),
  "app-origin": (el, ds) => setAppOrigin(ds.id, el.value),
  "upd-auto": el => updAuto(el),
  "upd-policy": () => updPolicySave(),
  "lic-pfile": el => fileToText(el, txt => { const t = $("#lic-payload"); if (t) t.value = txt; }),
  "lic-sfile": el => fileToText(el, txt => { const t = $("#lic-sig"); if (t) t.value = txt; }),
  "gpg-file": el => fileToText(el, txt => { const t = $("#gpg-armored"); if (t) t.value = txt; }),
  "bi-file": el => fileToText(el, txt => { const t = $("#bi-json"); if (t) t.value = txt; }),
  "wz-ssh-auth": el => {
    wzSync();
    WZ.sshForm.host = val("wz-ssh-host").trim(); WZ.sshForm.port = val("wz-ssh-port").trim();
    WZ.sshForm.user = val("wz-ssh-user").trim(); WZ.sshForm.auth = el.value;
    renderWizard();
  }
};

/* ================= EVENTS & BOOT ================= */
// Locale changes must not replay actions or replace live playback controls.
function appLanguageChanged() {
  document.title = appT("consoleTitle");
  const text = (selector, key) => { const el = $(selector); if (el) el.textContent = appT(key); };
  const attr = (selector, name, key) => { const el = $(selector); if (el) el.setAttribute(name, appT(key)); };
  text(".brand-sub", "brandSubtitle");
  attr("#pb-term", "title", "m164"); attr("#pb-term", "aria-label", "m164");  attr("#global-search", "placeholder", "globalSearchPlaceholder");
  attr("#global-search", "aria-label", "globalSearch");
  // F4: #conn's title is owned solely by core.connection in index.html — I18n.apply()
  // re-runs on every locale change, so no app.* mirror key is needed here.
  attr("#sidebar", "aria-label", "mainNavigation"); attr("#nav", "aria-label", "mainNavigation");
  attr("#nav-backdrop", "aria-label", "closeNavigation"); attr("#mobile-nav-close", "aria-label", "closeNavigation");
  attr("#mobile-nav-toggle", "aria-label", "openNavigation");
  attr(".topbar .bell", "title", "m746"); attr(".topbar .bell", "aria-label", "m746");
  attr("#player-bar", "aria-label", "m154");
  for (const [selector, key] of [["#pb-prev", "m158"], ["#pb-next", "m160"]]) {
    attr(selector, "title", key); attr(selector, "aria-label", key);
  }
  attr("#pb-seek", "aria-label", "m162"); attr("#pb-volume", "aria-label", "m163");
  attr("#pb-vol-btn", "title", "m163"); attr("#pb-vol-btn", "aria-label", "m163");
  setConn(appConnOK); paintConnBanner(); paintBell(); paintPlayerBar();
  if (PLY.deviceKey && $("#ply-body")) {
    paintPlayerLive();
    text("#ply-add-tab-tracks", "plyAddTracksTab"); text("#ply-add-tab-playlists", "plyAddPlaylistsTab");
    if ($("#ply-add")) { paintPlayerAddList(); paintPlayerAddPlaylists(); }
    if (PLY.handoffOpen) paintPlayerHandoff();
  }
  if (S.view === "overview") {
    text("#ov-greeting", "m065");
    attr(".ov-filters .chips", "aria-label", "m080");
    attr("#ov-favorites", "aria-label", "m083");
    for (const [days, key] of [[1, "m076"], [7, "m077"], [30, "m078"]]) text(`[data-act='ov-days'][data-days='${days}']`, key);
    paintOverview();
  }
}

function onClick(e) {
  const link = e.target.closest("a[href]");
  if (link && !link.dataset.act) return;
  // Let <summary> keep its native details toggle; the modal backdrop's
  // data-act would otherwise preventDefault and block menu opening.
  if (e.target.closest("summary")) return;
  const el = e.target.closest("[data-act]");
  if (!el) return;
  if (e.target.closest("input, select, textarea, label")) return;
  const fn = ACT[el.dataset.act];
  if (!fn) return;
  e.preventDefault();
  try {
    const r = fn(el.dataset, el, e);
    if (r && typeof r.catch === "function") r.catch(err => toast((err && err.message) || appT("m896"), "err"));
  } catch (err) { toast((err && err.message) || appT("m896"), "err"); }
}
CHG["album-track-sel"] = (el, ds) => {
  if (el.checked) ALB.sel.add(ds.id); else ALB.sel.delete(ds.id);
  paintAlbumSelection();
};
Object.assign(ACT, {
  "ply-eq-toggle": async () => {
    PLY.eqOpen = !PLY.eqOpen;
    if (PLY.eqOpen && !PLY.eq) await loadPlayerEQ(); else paintPlayerEQ(true);
  },
  "ply-eq-reset": () => {
    if (!PLY.eq) return;
    PLY.eq.cfg = { enabled: PLY.eq.cfg.enabled, preset: "flat", preamp: 0, bands: new Array(EQ_FREQ.length).fill(0), mode: PLY.eq.cfg.mode, peq: PLY.eq.cfg.mode === "peq" ? [] : PLY.eq.cfg.peq };
    paintPlayerEQ(true); eqScheduleSave();
  },
  "ply-peq-add": () => eqPeqAddAt(1000, 0),
  "ply-eq-preset-save": () => eqPresetSave(),
  "ply-eq-pick": ds => { if (eqCanManage() && !PLY.eqBusy) eqApplyPreset(ds.id); },
  "ply-eq-ab": () => eqABToggle(),
  "ply-eq-curve": (ds, el, ev) => eqCurveJump(ev),
  "ply-eq-preset-del": ds => eqPresetDelete(ds.id),
  "ply-peq-del": ds => eqPeqRemove(Number(ds.index)),
  "pb-eq": async () => {
    if (!PB.deviceKey) { toast(appT("m174"), "warn"); return; }
    PLY.eqOpen = true;
    await openPlayer(PB.deviceKey);
  }
});
Object.assign(CHG, {
  "ply-eq-enabled": el => { if (!PLY.eq) return; PLY.eq.cfg.enabled = el.checked; savePlayerEQ(); },
  "ply-eq-mode": el => {
    if (!PLY.eq) return;
    PLY.eq.cfg.mode = el.value === "peq" ? "peq" : "graphic";
    paintPlayerEQ(true); eqScheduleSave();
  },
  "ply-peq-type": el => { const b = PLY.eq && PLY.eq.cfg.peq[Number(el.dataset.index)]; if (b) { b.type = el.value; eqPeqEdited(Number(el.dataset.index)); } },
  "ply-peq-freq": el => { const i = Number(el.dataset.index); const b = PLY.eq && PLY.eq.cfg.peq[i]; if (b) { b.freq = eqClampFreq(el.value); eqPeqEdited(i); } },
  "ply-peq-gain": el => { const i = Number(el.dataset.index); const b = PLY.eq && PLY.eq.cfg.peq[i]; if (b) { b.gain = eqClampGain(el.value); eqPeqEdited(i); } },
  "ply-peq-q": el => { const i = Number(el.dataset.index); const b = PLY.eq && PLY.eq.cfg.peq[i]; if (b) { b.q = eqClampQ(el.value); eqPeqEdited(i); } },
  "ply-eq-band": el => {
    if (!PLY.eq) return;
    // 数值标签、预设下拉、总曲线都归 eqSetBand 一处，双击归零走同一条路。
    eqSetBand(Number(el.dataset.band), Number(el.value), el);
  },
  "ply-eq-preamp": el => {
    if (!PLY.eq) return;
    PLY.eq.cfg.preamp = Number(el.value);
    PLY.eq.cfg.preset = "custom";
    const pv = $("#ply-eq-preamp-val"); if (pv) pv.textContent = appFixed(Number(el.value), 1);
    eqSyncPresetCards();
    paintEqCurve();
    eqScheduleSave();
  }
});
function onChange(e) {
  const el = e.target.closest("[data-change]");
  if (!el) return;
  const fn = CHG[el.dataset.change];
  if (!fn) return;
  try {
    const r = fn(el, el.dataset);
    if (r && typeof r.catch === "function") r.catch(err => toast((err && err.message) || appT("m896"), "err"));
  } catch (err) { toast((err && err.message) || appT("m896"), "err"); }
}
function onInput(e) {
  const t = e.target;
  if (t.id === "global-search") { S.search = t.value; paintSearch(); return; }
  if (t.id === "pb-seek" || t.id === "pb-volume") {
    playerBarBeginRange(t);
    const volume = t.id === "pb-volume", label = $(volume ? "#pb-volume-value" : "#pb-elapsed");
    if (label) label.textContent = volume ? appN(Number(t.value)) : fmtDur(Number(t.value));
    t.setAttribute("aria-valuetext", volume ? appN(Number(t.value) / 100, { style: "percent" }) : fmtDur(Number(t.value)));
    return;
  }
  if (t.id === "ply-seek") { PLY.dragging = true; const el = $("#ply-el"); if (el) el.textContent = fmtDur(Number(t.value)); return; }
  if (t.id === "ply-volume") { PLY.volDrag = true; const v = $("#ply-volume-value"); if (v) v.textContent = appN(Number(t.value)); return; }
  if (t.id === "ply-add-search") {
    // Debounced server-side search over the browse window, mirroring the
    // library browser; typing never filters a client-side full dump anymore.
    PLY.addWin.q = t.value;
    clearTimeout(PLY.addTimer);
    PLY.addTimer = setTimeout(() => plyAddLoad(), 300);
    paintPlayerAddList();
    return;
  }
  if (t.classList && t.classList.contains("tc-dev-input")) { if (typeof TC !== "undefined" && TC.devEdit) TC.devEdit.value = t.value; return; }
}
function onKey(e) {
  if (e.key === "Escape") {
    if (confirmResolve) { closeConfirm(false); return; }
    const m = $("#modal-root"), d = $("#drawer-root");
    if (m && m.firstElementChild) { closeModal(); return; }
    if (d && d.firstElementChild) { closeDrawer(); return; }
    // The topology map sits in the page rather than in a layer, so it needs its own Escape arm.
    if (typeof tpCloseIfOpen === "function" && tpCloseIfOpen()) return;
    return;
  }
  if (e.key === "/" && !(e.target.closest && e.target.closest("input, textarea, select"))) {
    e.preventDefault();
    const gs = $("#global-search"); if (gs) gs.focus();
    return;
  }
  if ((e.key === "Enter" || e.key === " ") && e.target.matches && e.target.matches('[role="button"][data-act]')) {
    e.preventDefault(); e.target.click();
  }
}
function paintSearch() {
  const v = S.view;
  if (v === "overview") { paintOvRecent(); paintOvPlaylists(); }
  else if (v === "devices") { if (typeof paintTopology === "function") paintTopology(); if (typeof paintTerminalSearch === "function") paintTerminalSearch(); }
  else if (v === "library") libraryBrowserSearch(S.search);
  else if (v === "audit") paintAudit();
}
function boot() {
  renderSidebarNav();
  document.addEventListener("click", onClick);
  document.addEventListener("click", onQueueRowTap);
  document.addEventListener("dblclick", onQueueDoubleClick);
  document.addEventListener("dblclick", onEqBandDoubleClick);
  document.addEventListener("click", e => {
    const wrap = $("#pb-mode");
    if (wrap && wrap.open && !wrap.contains(e.target)) wrap.open = false;
    if (e.target.closest && e.target.closest("#pb-mode summary")) {
      const fav = $("#pb-favorite-menu"); if (fav) fav.open = false;
    }
  });
  document.addEventListener("change", onChange);
  document.addEventListener("input", onInput);
  document.addEventListener("keydown", onKey);
  document.addEventListener("keydown", onHotkey);
  document.addEventListener("pointerdown", e => { if (e.target.matches("#pb-seek, #pb-volume")) playerBarBeginRange(e.target); });
  document.addEventListener("pointerdown", onQueuePointerDown);
  document.addEventListener("pointermove", onQueuePointerMove);
  document.addEventListener("pointerup", onQueuePointerUp);
  document.addEventListener("pointercancel", onQueuePointerCancel);
  // 参量曲线的拖点挂 document：面板重绘会换掉 canvas 节点，绑在元素上的监听随旧节点一起消失，
  // 手势就会在拖到一半时断掉。指针捕获负责把画布外的移动与抬起也送回来。
  document.addEventListener("pointerdown", onEqPointerDown);
  document.addEventListener("pointermove", onEqPointerMove);
  document.addEventListener("pointerup", onEqPointerUp);
  document.addEventListener("pointercancel", onEqPointerUp);
  document.addEventListener("wheel", onEqWheel, { passive: false });
  document.addEventListener("contextmenu", onEqContextMenu);
  document.addEventListener("dblclick", onEqCurveDoubleClick);
  document.addEventListener("pointerup", () => { PB.dragging = PB.volDrag = false; });
  document.addEventListener("pointercancel", e => {
    if (e.target.matches("#pb-seek, #pb-volume")) { PB.dragging = PB.volDrag = false; PB.seekContext = null; e.target.blur(); paintPlayerBar(); }
  });
  document.addEventListener("focusout", e => {
    if (e.target.matches("#pb-seek, #pb-volume")) { PB.dragging = PB.volDrag = false; PB.seekContext = null; }
  });
  // 总响应曲线按像素画，视口或侧栏收起改了宽度就要重画；面板没开时直接跳过。
  // 缩略卡片同理，它们随网格换列宽，不重画会被拉成模糊的旧位图。
  if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
    window.addEventListener("resize", () => { if (PLY.eqOpen && PLY.eq) { paintEqThumbs(); paintEqCurve(); } });
  }
  initPlayerBar();
  setView("overview");
  bootstrapExperience();
  // bootstrapExperience can skip its session read while another auth flow is in
  // flight, so the gate is also evaluated directly at boot.
  if (typeof pairEvaluate === "function") pairEvaluate();
  poll("global", globalTick, 4000, true);
  // The scan banner rides the shared poll manager; the first tick lands after
  // one interval so boot never stacks a second fetch beside the global one.
  startScanBanner();
}
document.addEventListener("DOMContentLoaded", boot);
