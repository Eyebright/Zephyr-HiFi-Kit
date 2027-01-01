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
// F4: single features-namespace wrapper. terminal-center.js (tcT) and favorites.js (fvT)
// each re-implemented this exact lambda; they now share this one, which app.js defines
// because index.html loads app.js before every feature file. 阶段 D2c 起 lbT 随曲库浏览屏
// 迁进岛包（frontend/packages/library/browse.js），它仍是这一行的别名：岛包是 defer 的
// module，求值晚于本文件，读得到这个顶层 const。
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
  speakerMute: '<rect x="6" y="3" width="12" height="18" rx="2"/><circle cx="12" cy="14" r="3.5"/><path d="M10.5 5.5l3 3M13.5 5.5l-3 3"/>',
  person: '<circle cx="12" cy="8" r="3.5"/><path d="M5.5 20a6.5 6.5 0 0113 0"/>',
  edit: '<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 013 3L7 19l-4 1 1-4L16.5 3.5z"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  grip: '<circle cx="9" cy="6" r="1.1"/><circle cx="9" cy="12" r="1.1"/><circle cx="9" cy="18" r="1.1"/><circle cx="15" cy="6" r="1.1"/><circle cx="15" cy="12" r="1.1"/><circle cx="15" cy="18" r="1.1"/>',
  expand: '<path d="M4 9V4h5"/><path d="M20 9V4h-5"/><path d="M4 15v5h5"/><path d="M20 15v5h-5"/>',
  collapse: '<path d="M9 4v5H4"/><path d="M15 4v5h5"/><path d="M9 20v-5H4"/><path d="M15 20v-5h5"/>',
  database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
  eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7z"/><circle cx="12" cy="12" r="3"/>',
  eyeOff: '<path d="M3 3l18 18"/><path d="M10.5 5.2A11 11 0 0112 5c6.5 0 10 7 10 7a18 18 0 01-3.2 4.2M6.7 6.8A17.6 17.6 0 002 12s3.5 7 10 7c1.5 0 2.9-.4 4.1-1"/>',
  pin: '<path d="M9 3.5h6l-1 6.5 3 3.5H7l3-3.5-1-6.5z"/><path d="M12 13.5V21"/>',
  stop: '<rect x="6" y="6" width="12" height="12" rx="2"/>',
  folder: '<path d="M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2V7z"/>',
  heart: '<path d="M20.8 4.6a5.5 5.5 0 00-7.8 0L12 5.7l-1.1-1.1a5.5 5.5 0 00-7.8 7.8L12 21l8.8-8.6a5.5 5.5 0 000-7.8z"/>',
  pause: '<rect x="7" y="5" width="3.5" height="14" rx="1"/><rect x="13.5" y="5" width="3.5" height="14" rx="1"/>',
  modeSequence: '<path d="M4 7h10M4 12h10M4 17h6"/><path d="M17 9l3 3-3 3"/>',
  modeLoopAll: '<path d="M17 2l4 4-4 4"/><path d="M3 11V9a4 4 0 014-4h14"/><path d="M7 22l-4-4 4-4"/><path d="M21 13v2a4 4 0 01-4 4H3"/>',
  modeLoopOne: '<path d="M17 2l3 3-3 3"/><path d="M3 10V9a4 4 0 014-4h13"/><path d="M7 22l-3-3 3-3"/><path d="M21 14v1a4 4 0 01-4 4H4"/><path d="M12 11v4"/><path d="M11 12h1"/>',
  modeShuffle: '<path d="M16 3h5v5"/><path d="M4 20L21 3"/><path d="M21 16v5h-5"/><path d="M15 15l6 6"/><path d="M4 4l5 5"/>',
  radio: '<circle cx="12" cy="12" r="2"/><path d="M16.2 7.8a6 6 0 010 8.4M7.8 16.2a6 6 0 010-8.4M18.6 5.4a10 10 0 010 13.2M5.4 18.6a10 10 0 010-13.2"/>',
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

// fixed/strict 会话里 p.volume 是"实际施加增益"的诚实读数（位完美时恒 100），
// 用户的滑杆位置只活在 play_devices 库存行上；前端读数（滑杆、标签、信号路径
// 披露）统一经这里取位置值，非这两种模式或查不到行时返回 null 回落施加读数。
function storedPlayPosition(p, key) {
  if (!p || (p.volume_mode !== "fixed" && p.volume_mode !== "strict")) return null;
  const rows = Array.isArray(p.play_devices) ? p.play_devices : [];
  const row = rows.find(r => r && r.device_key === key)
    || rows.find(r => r && r.hw && key && key.indexOf("::") > 0 && key.slice(key.indexOf("::") + 2) === r.hw);
  if (!row) return null;
  const v = Number(row.volume);
  return Number.isFinite(v) ? clamp(v, 0, 100) : null;
}
// Signal-path disclosure: the badge carries the verdict, the tooltip lists the
// steps it was reached through — the track format handed to the chain, which
// stage owns the gain, whether the server rewrote frames, and the output's
// stored volume policy. Everything is read from the live play status, so the
// list can never claim a step the session did not take.
function signalPathTip(p, flags) {
  if (!p || !flags || !flags.active) return "";
  const steps = [];
  if (flags.mqaSoft) steps.push(appT("sigPathMqaCore"));
  else if (flags.mqa) steps.push(appT("sigPathMqa"));
  else if (flags.dop) steps.push(appT("sigPathDop"));
  // A converted stream is not necessarily a DSD one: a format this build has no native
  // decoder for reaches the terminal as ffmpeg PCM too, and "DAC did not accept DoP"
  // would describe a negotiation that never happened.
  else if (flags.converted) steps.push(appT(p && p.dsd_rate > 0 ? "sigPathDsdPcm" : "sigPathFormatPcm"));
  // 增益承载看位置值：fixed/strict 的施加读数恒 100，库存位置才是用户拧的杠杆。
  const pos = storedPlayPosition(p, PB.deviceKey);
  const v = clamp(Math.round(Number(pos != null ? pos : (Number(p.volume) || 0))), 0, 100);
  if (v < 100) {
    if (p.volume_fixed) steps.push(appT("sigPathFixed"));
    else if (p.hw_volume) steps.push(appT("sigPathHwVol", { v }));
    else if (!p.bit_perfect) steps.push(appT("sigPathSwVol", { v }));
  }
  if (p.dsp_applied) steps.push(appT("sigPathDsp"));
  if (p.volume_mode === "fixed") steps.push(appT("sigPathModeFixed"));
  else if (p.volume_mode === "software") steps.push(appT("sigPathModeSoftware"));
  else if (p.volume_mode === "strict") steps.push(appT("sigPathModeStrict"));
  if (!steps.length) return "";
  const verdict = p.bit_perfect ? appT("mqaBitPerfect") : appT("mqaNotBitPerfect");
  return appT("sigPathTitle") + ": " + verdict + "\n" + steps.map(s => "· " + s).join("\n");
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
// The banner is one compact line per source: spinner, name, phase and percent,
// with a hairline progress bar welded to the line's bottom edge. The walked /
// added / updated counters live behind the line — clicking toggles them in
// place (per source), and a failed source always shows its error copy expanded.
// The open set and the last payload survive repaints because the poll
// re-renders the whole banner every few seconds.
const scanBannerOpen = new Set();
let scanBannerLast = [];
function scanBannerRow(s, withName) {
  const failed = s.phase === "error";
  const pct = s.total_estimate > 0 ? clamp(Math.round(((s.walked || 0) / s.total_estimate) * 100), 0, 100) : 0;
  const open = failed || scanBannerOpen.has(s.source_id);
  const detail = failed
    ? appH("mScanFailed", { message: s.error || s.file_error || appT("m071") })
    : esc([
      s.total_estimate > 0 ? appT("scanBannerProgress", { walked: s.walked || 0, total: s.total_estimate }) : "",
      appT("scanBannerCounts", { added: s.added || 0, updated: s.updated || 0 })
    ].filter(Boolean).join(" · "));
  const name = withName ? `<b>${esc(s.name || s.source_id)}</b>` : `<b>${appH("scanBannerOne", { name: s.name || s.source_id })}</b>`;
  return `<div class="scan-banner-src${failed ? " err" : ""}">
    <button type="button" class="scan-banner-line" data-act="scan-banner-toggle" data-id="${esc(s.source_id)}" aria-expanded="${open}"${failed ? " disabled" : ""}>${icon(failed ? "alert" : "refresh", 14)}${name}<span class="scan-banner-phase">${esc(scanPhaseText(s.phase))}</span>${s.total_estimate > 0 ? `<span class="scan-banner-pct">${pct}%</span>` : ""}</button>
    <div class="scan-banner-detail"${open ? "" : " hidden"}>${detail}</div>
    <i class="scan-banner-fill${s.total_estimate > 0 ? "" : " indet"}" data-pct="${pct}"></i>
  </div>`;
}
function paintScanBanner(scans) {
  if (!Array.isArray(scans) || !scans.length) {
    scanBannerOpen.clear();
    scanBannerLast = [];
    const el = $("#scan-banner");
    if (el) { el.hidden = true; el.innerHTML = ""; }
    return;
  }
  scanBannerLast = scans;
  const el = ensureScanBanner();
  if (!el) return;
  const title = scans.length === 1 ? ""
    : `<div class="scan-banner-title">${icon("refresh", 15)}<span>${esc(appT("scanBannerMany", { count: scans.length }))}</span></div>`;
  el.innerHTML = title + scans.map(s => scanBannerRow(s, scans.length > 1)).join("");
  // Widths go through the style property, not a style="" attribute: the inline
  // style budget in style-guard counts template literals. Indeterminate fills
  // are skipped: their width comes from the animated class, not a fake percent.
  for (const fill of el.querySelectorAll(".scan-banner-fill")) {
    if (!fill.classList.contains("indet")) fill.style.width = (fill.getAttribute("data-pct") || "0") + "%";
  }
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

// 阶段 C (方案 §4.3): req/api/apiForm and the V12 single-flight readers moved
// into frontend/packages/core/api.js (served verbatim as /api.js, loaded
// before this script). The contracts are unchanged — timeout with abort,
// connection-banner reporting, error shape {status,data,code,rawMessage}, JSON
// mutations, overlapping reads joining one in-flight GET — and the core layer
// adds the play-grant admin-endpoint gate, ETag/304 reuse, and a localised
// surface injected through configure(). The admin session, license and fleet
// reads behind the shared single-flight readers, the invalidate helpers and the
// conservative per-site fallbacks all live there now; views keep only derived
// caches (S.nodes, PB.nodes, CFG.nodes) written from here.
ApiCore.configure({
  base: API_BASE,
  onConn: setConn,
  t: (key, vars) => appT(key, vars),
  message: (data, raw) => I18n.message(data, raw)
});
// req stays a rebindable name: the console test harnesses swap in a fake at
// boot, exactly as they did with the old in-file function declaration, and api
// below must keep routing through whatever req currently is.
let req = ApiCore.req;
const api = (method, path, body, opt) => req(method, path, Object.assign(method === "GET" || method === "HEAD" ? {} : { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body === undefined ? {} : body) }, opt || {}));
const apiForm = (path, fd, opt) => req("POST", path, Object.assign({ body: fd }, opt || {}));
const SHARED = ApiCore.sharedReads(path => api("GET", path));
const readSession = () => SHARED.read("session", "/settings/session");
const readLicense = () => SHARED.read("license", "/license");
const readNodes = () => SHARED.read("nodes", "/nodes");
const invalidateSessionRead = () => SHARED.invalidate("session");
const invalidateLicenseRead = () => SHARED.invalidate("license");
const invalidateNodesRead = () => SHARED.invalidate("nodes");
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
// B (方案 §4.1): poll takes an optional { event } — an event-linked key
// delegates its whole lifecycle to Realtime.watch, which keeps the old
// cadence as the fallback and goes quiet only while the SSE trunk is live.
// Entries are handles, so stopPoll works for both plain and linked timers.
const polls = new Map();
function poll(key, fn, ms, immediate = false, opts) {
  stopPoll(key);
  const run = () => {
    if (document.hidden) return;
    try { const p = fn(); if (p && p.catch) p.catch(() => {}); } catch (e) { /* tick errors are non-fatal */ }
  };
  const handle = (opts && opts.event && typeof Realtime !== "undefined")
    ? Realtime.watch(key, run, ms, opts.event)
    : { timer: setInterval(run, ms), stop() { if (this.timer !== undefined) { clearInterval(this.timer); this.timer = undefined; } } };
  polls.set(key, handle);
  // The first tick paints regardless of tab visibility; only later ticks idle
  // while hidden, so a backgrounded tab never shows a stale connecting state.
  if (immediate) { try { const p = fn(); if (p && p.catch) p.catch(() => {}); } catch (e) { /* non-fatal */ } }
}
function stopPoll(key) { const h = polls.get(key); if (h !== undefined) { h.stop(); polls.delete(key); } }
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
  upd: { server: null, policy: null, fleet: null, manifest: null, follow: null, disabled: false, busy: false }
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
/* 阶段 D2b (方案 §6): management UI leaves the boot payload. The terminal workspace's
   assets load the first time 播放设备 opens, and the settings console loads with
   the first visit to 设置 (its kernel primitives — session probe, copy translator, auth
   plumbing — stay eager in settings-kernel.js; 阶段 D2b-2b adds the console-only
   remainder of the settings dictionary ahead of it, merged trilingual so language
   switches never refetch). The manifest is the single source the loader injects and
   the shell tests pin: stylesheets precede their script, terminal-center.js precedes
   topology.js (the map reuses the workspace globals), and terminal-install.js
   precedes its ops cluster. All assets stay in the sw.js precache, so on a healthy install the "lazy"
   fetch is served from cache. */
/* 阶段 D2c (方案 §6): the two management clusters app.js used to carry inline now
   ship as their own lazy assets — admin-views.js rides the admin bundle ahead of the
   settings console (which calls shellKeys/paintLicense/refreshCatalog from it), and
   terminal-ops.js lands last in the terminal bundle because the wizard and the node
   drawers are the only producers of its buttons. */
const LAZY_BUNDLES = {
  terminal: ["/terminal-center.css", "/terminal-center.js", "/topology.css", "/topology.js", "/terminal-install.js", "/terminal-ops.js"],
  admin: ["/i18n-settings-admin.js", "/admin-views.js", "/settings.js"]
};
const lazyBundles = new Map();
const lazyDone = new Set();
function terminalBundleReady() {
  // Test harnesses evaluate terminal-center.js up front without the loader, so
  // the workspace globals count as ready too; the loader flag covers the browser.
  return lazyDone.has("terminal") || (typeof TC !== "undefined" && typeof shellNodes === "function");
}
function adminBundleReady() {
  // Same dual readiness: harnesses may load settings.js without the loader.
  return lazyDone.has("admin") || (typeof shellSettings === "function" && typeof refreshSettings === "function");
}
function bundleReady(name) { return name === "admin" ? adminBundleReady() : terminalBundleReady(); }
// 阶段 D2c: keys and audit left the boot payload too, so their shells ride the admin
// bundle; bundleReady keeps the same single gate for all three views.
function bundleForView(v) { return v === "devices" ? "terminal" : (v === "settings" || v === "keys" || v === "audit") ? "admin" : ""; }
function loadLazyAsset(url) {
  return new Promise((resolve, reject) => {
    const doc = typeof document !== "undefined" && document && typeof document.createElement === "function" && document.head && typeof document.head.appendChild === "function" ? document : null;
    if (!doc) { reject(new Error("no document to load " + url)); return; }
    const css = url.endsWith(".css");
    const node = doc.createElement(css ? "link" : "script");
    if (css) { node.rel = "stylesheet"; node.href = url; } else node.src = url;
    node.addEventListener("load", () => resolve());
    node.addEventListener("error", () => reject(new Error(url)));
    doc.head.appendChild(node);
  });
}
function lazyBundle(name) {
  if (lazyDone.has(name)) return Promise.resolve(true);
  let pending = lazyBundles.get(name);
  if (!pending) {
    pending = (async () => {
      for (const url of LAZY_BUNDLES[name]) await loadLazyAsset(url);
      lazyDone.add(name);
      return true;
    })();
    // A failed bundle must be retryable: drop the memo so the next visit re-injects.
    pending.catch(() => lazyBundles.delete(name));
    lazyBundles.set(name, pending);
  }
  return pending;
}
// The placeholder keeps the console shell alive while a bundle lands; the retry
// button exists because a dead network without the offline cache must converge on
// an actionable state instead of a permanent spinner.
function lazyShellHTML(error, bundle) {
  if (error) {
    return `<div class="card">${empty("alert", appT("m070") + ((error && error.message) || appT("m071")), `<button class="btn primary" data-act="lazy-retry">${icon("refresh", 15)} ${appH("m072")}</button>`)}</div>`;
  }
  return `<div class="card"><div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${appH(bundle === "admin" ? "loadSettings" : bundle === "library" ? "loadLibrary" : "loadAdmin")}</div></div><span class="spin">${icon("refresh", 16)}</span></div></div>`;
}
// openDevicesTab records a sub-tab chosen before the bundle lands; applying it
// after the shell exists lets tpSetMode repaint through its normal path.
function applyPendingDevicesTab() {
  if (typeof XP === "undefined" || !XP.pendingDevTab || typeof tpSetMode !== "function") return;
  const tab = XP.pendingDevTab;
  XP.pendingDevTab = "";
  tpSetMode(tab);
}
function shellFor(v) {
  if (v === "settings") return typeof shellSettings === "function" ? shellSettings() : "";
  // The 播放设备 page carries both halves: the output chooser a phone needs, and the
  // terminal workspace that manages every node and device. The topology map renders over
  // them and reuses the same data, so it must not add a third read.
  if (v === "devices") return (typeof shellTopology === "function" ? shellTopology() : "") + (typeof shellNodes === "function" ? shellNodes() : "");
  // 阶段 D2c: shellKeys/shellAudit live in the lazy admin bundle, so they are probed
  // like the console shells above — an unguarded read is a ReferenceError, not undefined.
  if (v === "keys") return typeof shellKeys === "function" ? shellKeys() : "";
  if (v === "audit") return typeof shellAudit === "function" ? shellAudit() : "";
  return ({ overview: shellOverview, library: shellLibrary }[v] || shellOverview)();
}
async function refreshFor(v, silent) {
  try {
    if (v === "overview") await refreshOverview();
    else if (v === "library") await refreshLibrary();
    else if (v === "settings") {
      if (!adminBundleReady()) return;
      await (typeof refreshSettings === "function" ? refreshSettings() : null);
    }
    // The chooser half repaints from the player-bar refresh, so this must not force a
    // second /nodes read on every poll round. Map mode folds that read into the aggregate.
    else if (v === "devices") {
      if (!terminalBundleReady()) return;
      await (typeof refreshDevicesView === "function" ? refreshDevicesView() : typeof refreshTerminalCenter === "function" ? refreshTerminalCenter() : null);
      await refreshPlayerBar();
    }
    else if (v === "keys") await (typeof refreshKeys === "function" ? refreshKeys() : null);
    else if (v === "audit") await (typeof refreshAudit === "function" ? refreshAudit() : null);
  } catch (e) { if (!silent) viewError(e); }
}
function refreshCurrent() { return refreshFor(S.view, true); }
// Every view paint claims a token; a lazy-bundle callback that no longer owns it
// (the operator navigated away meanwhile) must not touch the live view.
let viewToken = 0;
/* ---------- view URL sync (P2-2，评审《URL路由层栈先行评审-20270101》已批) ----------
   query 式、单栈：视图不占历史深度（setView 换的是栈底镜像，replaceState 只改 URL
   不改层栈），返回键语义链保持「弹层→页层→放行浏览器默认退出」。写侧三钩子：
   setView 尾、libraryGated 交棒后、view:main 轮询拍（refreshLibraryLive 兜住岛内
   换页签——tab 参数最迟 3s 收敛）。读侧只在 boot 调一次 restoreViewFromURL；
   ?pair= 深链优先（play-access.js 的既有流程，视图参数让位）。
   keys/catalog/nodes 是别名面，不落独立 URL：还原时交给 setView 自身的归一。 */
const URL_VIEWS = "overview library devices settings audit keys catalog nodes".split(" ");
function viewFromURL(search) {
  if (typeof URLSearchParams !== "function") return null;
  let q; try { q = new URLSearchParams(String(search || "")); } catch (e) { return null; }
  if (q.get("pair")) return null;
  let v = q.get("view") || "";
  if (v === "playlists" || v === "favorites") return { view: "library", tab: q.get("tab") || v };
  if (URL_VIEWS.indexOf(v) < 0) return null;
  return { view: v, tab: q.get("tab") || "" };
}
function viewURL(v, tab) {
  if (typeof URLSearchParams !== "function" || v === "playlists" || v === "favorites") return "";
  if (v !== "library" && v !== "devices" && v !== "settings" && v !== "audit") return "";
  const q = new URLSearchParams();
  q.set("view", v);
  if (v === "library" && tab && tab !== "albums") q.set("tab", tab);
  const s = q.toString();
  return s ? "?" + s : "";
}
let lastSyncedURL = null; // 差分缓存：桩与真浏览器都成立，不依赖 replaceState 回填 location
function syncViewURL() {
  if (!uiHistoryOn() || typeof location === "undefined") return;
  // P2-2 与 P0-2 的交点：?pair= 未消费前绝不抢先洗 URL——深链读码在 play-access，
  // 它自己会带着其余参数收尾；视图同步在这一页让位。
  if (/[?&]pair=/.test(String(location.search || ""))) return;
  try {
    const want = viewURL(S.view, S.libTab);
    if (lastSyncedURL === want) return;
    history.replaceState(history.state, "", (location.pathname || "/") + want);
    lastSyncedURL = want;
  } catch (e) { /* sandboxed history: the URL simply stays behind */ }
}
function restoreViewFromURL() {
  if (typeof location === "undefined") return false;
  const u = viewFromURL(location.search);
  if (!u || u.view === "overview") return false;
  if (u.view === "library") {
    const open = typeof xpLibraryTab === "function" ? xpLibraryTab : (typeof openLibraryTab === "function" ? openLibraryTab : null);
    if (open) { open(u.tab || "albums"); return true; }
  }
  setView(u.view);
  return true;
}
function setView(v) {
  if (v === "keys") { openSettings("about"); return; }
  if (v === "catalog") { openSettings("packages"); return; }
  if (v === "nodes") v = "devices";
  viewToken++;
  stopPrefix("view:");
  cleanupOverview();
  // The terminal cleanup only exists once the bundle has loaded.
  if (typeof cleanupTerminalCenter === "function") cleanupTerminalCenter();
  closeModal(); closeDrawer();
  S.view = v; S.search = ""; S.sel.clear();
  const gs = $("#global-search"); if (gs) gs.value = "";
  gsClose();
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  paintViewShell(v, viewToken);
  syncViewURL();
}
function paintViewShell(v, token) {
  const el = $("#view");
  el.dataset.view = v;
  // 阶段 island-library 切块：曲库视图的切屏门与懒包同形——先铺等待占位，岛落地后按
  // token 重画；引擎在位（classic 装载的 harness、以及本文件里所有先 await 过
  // libraryGated 的来路）双探针直接命中，照常同步铺壳。占位期间 S.view 已是 library，
  // 所以碰曲库符号的其余主干入口（refreshLibrary、paintLibTabs、paintSearch、跨屏
  // 直达们）全部带 typeof/门控，静默让位给重画，不会有人抢到 token 之前裸调。
  if (v === "library" && typeof lbState !== "function") {
    el.innerHTML = lazyShellHTML("", "library");
    const p = globalThis.islandLibraryReady && globalThis.islandLibraryReady();
    if (!p || typeof p.then !== "function") {
      el.innerHTML = lazyShellHTML(new Error(appT("m071")), "library");
      return;
    }
    p.then(() => {
      if (token !== viewToken || S.view !== v) return;
      paintViewShell(v, token);
    }).catch(e => {
      if (token !== viewToken || S.view !== v) return;
      el.innerHTML = lazyShellHTML(e, "library");
    });
    return;
  }
  const bundle = bundleForView(v);
  if (bundle && !bundleReady(bundle)) {
    el.innerHTML = lazyShellHTML("", bundle);
    lazyBundle(bundle).then(() => {
      if (token !== viewToken || S.view !== v) return;
      paintViewShell(v, token);
      if (v === "devices") applyPendingDevicesTab();
      // The settings console applies SETTINGS.pendingJump itself inside
      // refreshSettings once its shell exists.
    }).catch(e => {
      if (token !== viewToken || S.view !== v) return;
      el.innerHTML = lazyShellHTML(e, bundle);
    });
    return;
  }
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
  Object.assign(HIST, { open: false, rows: [], offset: 0, done: false, busy: false, error: "" }); HIST.sel.clear();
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
    const [nodes, newAlbums, stats, playlists, metrics, jobs, alerts, upd] = await Promise.all([
      readNodes().catch(() => null), api("GET", "/library/new-albums").catch(() => null),
      api("GET", "/library/stats").catch(() => null),
      api("GET", "/playlists").catch(() => null), rootJson("/metrics/server").catch(() => null),
      api("GET", "/jobs").catch(() => null), canManage() ? api("GET", "/alerts").catch(() => null) : Promise.resolve(null),
      // The upgrade policy is a management read: /update/status already carries the resolved
      // answer, so the settings card's policy row and the one-time ask below land without a
      // second request (the home page no longer hosts a follow card of its own).
      canManage() ? api("GET", "/update/status").catch(() => null) : Promise.resolve(null)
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
    S.upd.follow = upd && upd.follow ? upd.follow : null;
    if (Array.isArray(jobs)) S.jobs = jobs;
    if (Array.isArray(alerts) && alertSeq === alertsSeq) S.alerts = alerts;
    OV.loaded = true;
    paintBell(); paintOverview();
    followAsk();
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
  const chartCss = typeof getComputedStyle === "function" ? getComputedStyle(document.documentElement) : null;
  const chartToken = (name, fallback) => {
    const value = chartCss ? String(chartCss.getPropertyValue(name) || "").trim() : "";
    return /^[0-9a-zA-Z,()#.%s-]+$/.test(value) ? value : fallback;
  };
  const colors = [chartToken("--chart-1", "#f6a821"), chartToken("--chart-2", "#d9bd7b"), chartToken("--chart-3", "#a79062"), chartToken("--chart-4", "#817658"), chartToken("--chart-5", "#c78641"), chartToken("--chart-6", "#6b7280")];
  const chartUnknown = chartToken("--chart-unknown", "#485363");
  genres.innerHTML = gh + (total ? `<div class="ov-genre-bar" aria-label="${appH("m114")}">${segments.map((g, i) => `<span style="width:${g.ms / total * 100}%;background:${g.unknown ? chartUnknown : colors[i % colors.length]}" title="${esc(g.name)} ${appFixed(g.ms / total * 100, 1)}%"></span>`).join("")}</div><div class="ov-genre-legend">${segments.map((g, i) => `<div><i style="background:${g.unknown ? chartUnknown : colors[i % colors.length]}"></i><span class="truncate">${esc(g.name)}</span><b class="mono">${appFixed(g.ms / total * 100, 1)}%</b></div>`).join("")}</div>` : empty("disc", d.unmeasured_plays ? appT("m115") : appT("m116"), "", true));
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
// offset-paged GET /history. Rows carry the same actions as the library track
// rows (加列表 / 推送) plus a checkbox for batch pushes; pin and hide stay as
// compact icon keys. Hide is deliberately one row at a time so the listener
// tidies the list without ever touching the taste aggregations. Pin marks the
// row's track in the recent_pins shortlist; the server answers pinned-first, so
// the rendered order already carries the shortlist to the top and the front end
// never re-sorts locally. Selection is keyed by track_id: a track played twice
// is one tick, and rows that lost their file (or never had a track id) are
// neither tickable nor pushable.
const HIST = { open: false, rows: [], offset: 0, done: false, busy: false, error: "", sel: new Set() };
const HIST_PAGE = 20;
async function histLoad(reset) {
  if (HIST.busy) return;
  if (reset) { HIST.rows = []; HIST.offset = 0; HIST.done = false; HIST.error = ""; HIST.sel.clear(); }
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
function histUsableIDs() { return [...new Set(HIST.rows.filter(r => r.track_id && r.decodable).map(r => r.track_id))]; }
function histSelectedIDs() { const usable = new Set(histUsableIDs()); return [...HIST.sel].filter(id => usable.has(id)); }
// paintHistSel refreshes the drill's selection bar and row ticks in place, the
// way the album page does: a click on one checkbox must not rewrite the list.
function paintHistSel() {
  const usable = histUsableIDs();
  const selCount = histSelectedIDs().length;
  const bar = $("#ov-hist-bar");
  if (bar) {
    const cnt = bar.querySelector(".b-cnt");
    if (cnt) cnt.textContent = featT("libSelectedCount", { count: I18n.number(selCount) });
    const toggle = albumSelToggle(usable.length, selCount);
    const tb = bar.querySelector('[data-act="ov-hist-sel-toggle"]');
    if (tb) { tb.textContent = toggle.label; tb.setAttribute("aria-pressed", toggle.all ? "true" : "false"); }
    bar.querySelectorAll('[data-act="ov-hist-sel-pl"], [data-act="ov-hist-sel-push"]').forEach(b => { b.disabled = selCount === 0; });
  }
  const host = $("#ov-recent");
  if (!host || !host.querySelectorAll) return;
  host.querySelectorAll(".ov-hist-row").forEach(row => {
    const cb = row.querySelector && row.querySelector('input[data-change="ov-hist-sel"]');
    if (!cb) return;
    const on = HIST.sel.has(cb.dataset.track);
    if (cb.checked !== on) cb.checked = on;
    row.classList.toggle("selected", on);
  });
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
    const usable = !!r.track_id && !!r.decodable;
    const on = usable && HIST.sel.has(r.track_id);
    const selectLabel = esc(featT("libSelectTrack"));
    const check = usable
      ? `<label class="check" title="${selectLabel}"><input type="checkbox" data-change="ov-hist-sel" data-track="${esc(r.track_id)}" aria-label="${selectLabel}" ${on ? "checked" : ""}><span class="box"></span></label>`
      : `<span class="lb-check-space"></span>`;
    const acts = `<span class="ov-hist-acts">` +
      `<button class="btn xs ghost" data-act="ov-hist-pl" data-track="${esc(r.track_id || "")}" ${usable ? "" : "disabled"} title="${esc(featT("libAddPlaylist"))}">${icon("layers", 12)}<span class="btn-label">${esc(featT("libAddPlaylistShort"))}</span></button>` +
      `<button class="btn xs primary" data-act="ov-hist-push" data-track="${esc(r.track_id || "")}" ${usable ? "" : "disabled"} title="${esc(featT("libPush"))}">${icon("send", 12)}<span class="btn-label">${esc(featT("libPushShort"))}</span></button>` +
      `<button class="btn xs ghost" data-act="ov-hist-pin" data-track="${esc(r.track_id || "")}" aria-pressed="${r.pinned ? "true" : "false"}" title="${appH(r.pinned ? "ovHistUnpin" : "ovHistPin")}" aria-label="${appH(r.pinned ? "ovHistUnpin" : "ovHistPin")}">${icon("pin", 12)}</button>` +
      `<button class="btn xs ghost" data-act="ov-hist-hide" data-id="${esc(r.id)}" title="${appH("ovHistHide")}" aria-label="${appH("ovHistHide")}">${icon("eyeOff", 12)}</button></span>`;
    return `<div class="ov-hist-row${on ? " selected" : ""}">${check}<span class="ov-hist-name truncate">${esc(name)}${r.pinned ? `<i class="ov-hist-flag">${appH("ovHistPinned")}</i>` : ""}</span>` +
      `<span class="ov-hist-meta truncate" title="${appH("m130", { value: r.album || appT("m128") })}">${esc(meta)}</span>` +
      `<span class="hint ov-hist-ago" title="${esc(fmtTime(r.started_at))}">${ago(r.started_at)}</span>` +
      acts + `</div>`;
  }).join("");
  const selCount = histSelectedIDs().length;
  const toggle = albumSelToggle(histUsableIDs().length, selCount);
  const bar = `<div class="album-sel-bar" id="ov-hist-bar">` +
    `<span class="b-cnt">${esc(featT("libSelectedCount", { count: I18n.number(selCount) }))}</span>` +
    `<div class="spacer"></div>` +
    `<button class="btn ghost xs" data-act="ov-hist-sel-toggle" aria-pressed="${toggle.all ? "true" : "false"}">${esc(toggle.label)}</button>` +
    `<button class="btn ghost xs" data-act="ov-hist-sel-invert">${esc(featT("libSelectInvert"))}</button>` +
    `<button class="btn ghost xs" data-act="ov-hist-sel-pl" ${selCount ? "" : "disabled"}>${esc(featT("libAddPlaylistShort"))}</button>` +
    `<button class="btn xs" data-act="ov-hist-sel-push" ${selCount ? "" : "disabled"}>${appH("m839")}</button></div>`;
  const foot = HIST.busy ? `<span class="hint">${appT("m149")}</span>`
    : HIST.done ? "" : `<button class="btn xs ghost" data-act="ov-hist-more">${appH("ovHistMore")}</button>`;
  return head + note + bar + `<div class="ov-hist-list">${rows}</div><div class="ov-hist-foot">${foot}</div>`;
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
// histPushRow sends one drill row through the same push picker the library rows
// use; the track snapshot carries what the modal shows for a single play.
function histPushRow(trackID) {
  const r = HIST.rows.find(x => x.track_id === trackID && x.decodable);
  if (!r) return;
  openPushPicker({ trackIDs: [r.track_id], track: { id: r.track_id, title: r.title, artist: r.artist, album: r.album, codec: r.codec, duration_ms: r.duration_ms }, label: r.title || appT("ovHistoryTitle") });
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
      await openPlayerLazy(key);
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
// paintOvRecent renders one merged card with four views: recently listened
// (tracks and albums interleaved by last play), frequently played albums, newly
// added albums and the radio panel. 随意听 belongs in this row rather than in a card
// of its own because what it shares with the other three is the queue it reads and
// extends, not another cut of the library.
const OV_RECENT_TABS = ["recent", "top", "added", "radio"];
function ovRecentTab(value) { return OV_RECENT_TABS.includes(value) ? value : "recent"; }
function paintOvRecent() {
  const el = $("#ov-recent"); if (!el) return;
  const tab = ovRecentTab(OV.recentTab);
  if (typeof ensureAlbumFavorites === "function") ensureAlbumFavorites();
  const groups = new Map(albumGroups().map(g => [albumKey(g), g]));
  const albums = OV.data && Array.isArray(OV.data.recent_albums) ? OV.data.recent_albums.filter(g => hit(g.artist, g.album)) : [];
  const items = albums.map(a => ({ time: a.last_played_at || 0, a })).sort((x, y) => y.time - x.time);
  const addedAll = ovAddedAlbumsFromServer();
  const addedUnknown = OV.newAlbumsUnknown;
  const addedList = addedAll.filter(a => a.added && hit(a.g.artist, a.g.album));
  const tops = OV.data && Array.isArray(OV.data.top_albums) ? OV.data.top_albums.filter(g => hit(g.artist, g.album)) : [];
  const radioSt = radioPanelState();
  const chips = `<div class="ov-recent-tabs" role="tablist">${[["recent", appT("chipNow"), items.length], ["top", appT("chipFrequent"), tops.length], ["added", appT("m137"), addedList.length], ["radio", appT("foryouTitle"), radioSt.served]].map(([id, label, count]) => `<button class="chip ${tab === id ? "active" : ""}" role="tab" aria-selected="${tab === id}" data-act="ov-recent-tab" data-tab="${id}">${esc(label)}<span class="cnt">${esc(I18n.number(count))}</span></button>`).join("")}</div>`;
  if (HIST.open) { el.innerHTML = ovHistoryList(); return; }
  if (tab === "radio") {
    el.innerHTML = secHead(icon("radio", 17) + " " + esc(appT("foryouTitle")), "") + chips + ovRadioShell(radioSt);
    // 刚切到这面时开关还缺提示与禁用态，描一遍补上，别等下一趟轮询才说话。
    paintOvRadio();
    // 打开这面就自动排一批：默认形态是「先看到一批」，不是「先按一枚键」。每台每粒度只代排一次，
    // 失败不重试——顶上仍留着那枚手动键，人想再试随时能按。
    ovRadioAutoDraft(radioSt);
    return;
  }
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
  return `<details class="pop pb-mode" id="${prefix}-mode" data-disabled="1"><summary id="${prefix}-mode-btn" aria-label="${appH("queueMode")}" aria-expanded="false" title="${appH("queueMode")}">${icon("modeSequence", 18)}</summary><div class="pop-menu" role="menu">${PB_MODES.map(([m, ic, k]) => `<button class="pop-item" role="menuitemradio" aria-checked="false" data-act="pb-mode-set" data-mode="${m}">${icon(ic, 16)}<span>${appT(k)}</span><span class="pop-check">${icon("check", 13)}</span></button>`).join("")}</div></details>`;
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
// 随意听是服务端在补队列，开关有两处：队列操作条里一枚（按下开、再按下关），主页那张卡的
// 「随意听」页签里一枚。电台态与选曲理由都挂在队列轮询自带的字段上（radio / reason），所以两处
// 都不另起每秒请求，读数也共用 radioPanelState 这一份算法。
function plyRadioShell(deviceKey) {
  return `<button class="btn xs ghost ply-radio" id="ply-radio-toggle" data-act="ply-radio-toggle" data-id="${esc(deviceKey || "")}" aria-pressed="false" disabled title="${appH("radioTitle")}" aria-label="${appH("radioTitle")}">${icon("radio", 12)} ${appH("radioTitle")}</button>`;
}
// 两处开关（队列操作条与主页「随意听」页签）共用这一份判定与落色：亮灭、见底、可用与那句提示
// 都从同一份 radio 快照算出来，免得一处改了说法、另一处还按旧的写。
function paintRadioSwitch(el, deviceKey, enabled) {
  if (!el) return;
  const radio = (S.nodeQueue[deviceKey] || {}).radio || {};
  const on = !!radio.active;
  // 候选见底补不上曲目时只把键转琥珀：那句错误是服务端中文原文，直抄进界面会破多语。
  const stalled = on && !!(radio.session && radio.session.last_error);
  el.classList.toggle("active", on);
  el.classList.toggle("stale", stalled);
  el.setAttribute("aria-pressed", String(on));
  el.disabled = !enabled || PB.radioBusy === deviceKey;
  const tip = !enabled ? appT("radioNeedDevice") : stalled ? appT("radioStalledTip") : on ? appT("radioOnTip") : appT("radioOffTip");
  if (el.title !== tip) { el.title = tip; el.setAttribute("aria-label", tip); }
}
function paintRadioBtn(deviceKey, enabled) {
  paintRadioSwitch($("#ply-radio-toggle"), deviceKey, enabled);
}
async function radioToggle(deviceKey) {
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PB.radioBusy) return;
  const q = S.nodeQueue[deviceKey] || {};
  const turningOn = !(q.radio && q.radio.active);
  const prev = q.radio;
  const p = S.play[deviceKey] || {};
  // 乐观回显：按下即亮/灭，写失败滚回；行上的理由要等轮询带回服务端真态才出现。
  PB.radioBusy = deviceKey;
  if (S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].radio = turningOn ? { active: true, queue_len: (q.tracks || []).length, tail: 0 } : undefined;
  paintTransit(deviceKey);
  try {
    if (turningOn) {
      const active = p.playing || p.state === "paused";
      // 偏好随开启一起下去：第一批曲目就得按听众存的轴选，不能先宽着排几首再改口。
      const pref = radioPref();
      const r = await api("POST", `/nodes/${enc(target.id)}/radio/start`, { device_key: deviceKey, track_id: active ? p.track_id || "" : "", narrow: pref.scope, novelty: pref.novelty });
      if (r && r.queue) S.nodeQueue[deviceKey] = r.queue;
      const served = Number(r && r.radio && r.radio.served) || 0;
      // 队列跑道还长时开启一首都不塞，回执 served 为 0：这时说「播完后续排」，别报「排入 0 首」。
      toast(appT(served ? "radioStartedToast" : "radioStartedArmedToast", { count: served }), "ok");
    } else {
      await api("POST", `/nodes/${enc(target.id)}/radio/stop`, { device_key: deviceKey });
      if (S.nodeQueue[deviceKey]) delete S.nodeQueue[deviceKey].radio;
      toast(appT("radioStoppedToast"), "ok");
    }
    await refreshPlayerBar();
  } catch (e) {
    toast(e.message, "err");
    if (S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].radio = prev;
  } finally {
    PB.radioBusy = null;
    paintTransit(deviceKey);
  }
}
// 电台的两档设定（选曲范围与新曲倾向）是偏好，收在设置 → 管理员与偏好里，跟背景板与浏览器
// 语言同侧存本机；队列操作条只剩开关和一句实况。设定改的是服务端那条会话的轴名，取值由
// 种子曲当场决定——客户端手上只有曲目 id，流派与音乐源都不在本地。
const RADIO_SCOPES = [
  ["library", "globe", "radioScopeLibrary"], ["source", "server", "radioScopeSource"],
  ["artist", "person", "radioScopeArtist"], ["album", "disc", "radioScopeAlbum"],
  ["genre", "genre", "radioScopeGenre"]
];
const RADIO_NOVELTY = [[0, "radioNoveltyLow"], [5, "radioNoveltyMid"], [10, "radioNoveltyHigh"]];
// 偏好存本机一条 "axis|novelty"，读不出合法值就当没设过：隐私模式让 localStorage 抛异常时，
// 值改记在页内一份备份上——本页这一趟照样算数，只是关掉页面就忘。
const RADIO_PREF_KEY = "zephyr-radio-pref";
const RADIO_PREF_SCOPES = RADIO_SCOPES.map(([k]) => k);
const RADIO_PREF_DEFAULT = { scope: "library", novelty: 5 };
let RADIO_PREF_MEMORY = null;
function radioPref() {
  let raw = RADIO_PREF_MEMORY;
  if (raw === null) {
    try {
      raw = typeof localStorage !== "undefined" ? String(localStorage.getItem(RADIO_PREF_KEY) || "") : "";
    } catch (e) { raw = ""; }
  }
  const parts = String(raw).split("|");
  const scope = parts[0] || "";
  // 空串不当 0 档：那是一条写坏了的记录，不是"最不追新"。
  const novelty = parts[1] ? Number(parts[1]) : NaN;
  return {
    scope: RADIO_PREF_SCOPES.includes(scope) ? scope : RADIO_PREF_DEFAULT.scope,
    novelty: RADIO_NOVELTY.some(([n]) => n === novelty) ? novelty : RADIO_PREF_DEFAULT.novelty
  };
}
function radioPrefSet(patch) {
  const next = radioPref();
  if (RADIO_PREF_SCOPES.includes(patch.scope)) next.scope = patch.scope;
  if (RADIO_NOVELTY.some(([n]) => n === Number(patch.novelty))) next.novelty = Number(patch.novelty);
  const raw = next.scope + "|" + next.novelty;
  let saved = false;
  try {
    if (typeof localStorage !== "undefined") { localStorage.setItem(RADIO_PREF_KEY, raw); saved = true; }
  } catch (e) { /* 存不下的那份留在页内备份上 */ }
  RADIO_PREF_MEMORY = saved ? null : raw;
  return { pref: next, saved };
}
// 会话上的 scope 是哪个字段有值就算哪一档；服务端读回来的空串等于没收窄。
function radioScopeKey(scope) {
  const s = scope || {};
  if (s.source_id) return "source";
  if (s.artist) return "artist";
  if (s.album) return "album";
  if (s.genre) return "genre";
  return "library";
}
// 队列头这一句只播两件必须说出口的事：这一面已经走过听众点下的流派（悄悄放宽会让设置里选的
// 档位和「為什麼排這首」再度对不上），以及见底了该去哪儿放宽。触屏没有 hover，开关的 title
// 到不了这些地方，所以说明必须自己占一行，而不是挂在键上等人去指。
function plyRadioNoteShell() {
  return `<div id="ply-radio-note" class="ply-radio-note" data-shown="0" role="status"></div>`;
}
function paintRadioNote(deviceKey) {
  const box = $("#ply-radio-note");
  if (!box) return;
  const radio = (S.nodeQueue[deviceKey] || {}).radio || {};
  const sess = radio.session || {};
  // 停顿有三种（候选见底、读取失败、队列装满），只有见底是"放宽范围"解得了的，服务端把种类带回
  // 来说话，界面才好在正确那一种上指路。已在整库档时无从再宽，不劝。
  const widen = !!radio.active && sess.stall === "pool" && radioScopeKey(sess.scope) !== "library";
  const text = !radio.active ? "" : widen ? appT("radioStalledNarrowTip") : sess.hints ? appT("radioHintsTip") : "";
  box.dataset.shown = text ? "1" : "0";
  box.classList.toggle("ply-radio-stall", widen);
  if (box.textContent !== text) box.textContent = text;
}
// 改偏好当场重调正在跑的每一台，走 radio/settings 而不是「关掉再开」：重启会话会清掉已排计数
// 与理由表，队列里那些行就成了有序无名——界面在撒谎。轴名发给服务端对着锚点解析，取不到那一档
// 它自己退宽；退成了哪一轴只有它知道，等轮询带回来，界面不猜。
async function radioRetuneActive(pref) {
  let touched = 0;
  for (const deviceKey of Object.keys(S.nodeQueue)) {
    const q = S.nodeQueue[deviceKey] || {};
    const prev = q.radio && q.radio.session;
    if (!prev || PB.radioBusy) continue;
    // 会话挂在服务端，node_id 就写在会话里。设备清单暂时认不出这台（终端休眠、清单还没
    // 刷完）时也要重调——否则偏好存进了浏览器，这一路却悄悄按旧轴一直跑到下次开启。
    const node = prev.node_id || (availablePlaybackDevice(deviceKey) || {}).node_id;
    if (!node) continue;
    PB.radioBusy = deviceKey;
    // 新曲倾向是原样回显的量，可以乐观落位；范围服务端解析成了哪一轴本地无从得知，不动它。
    q.radio.session = { ...prev, novelty: pref.novelty };
    paintTransit(deviceKey);
    touched++;
    try {
      const r = await api("POST", `/nodes/${enc(node)}/radio/settings`, { device_key: deviceKey, narrow: pref.scope, novelty: pref.novelty });
      if (r && r.radio) q.radio.session = r.radio;
    } catch (e) {
      toast(e.message, "err");
      q.radio.session = prev;
    } finally {
      PB.radioBusy = null;
      paintTransit(deviceKey);
    }
  }
  if (touched) await refreshPlayerBar();
  return touched;
}
// 主页这块面板只回答三件事：这台有没有在续排、排到哪了、要不要管它。读数全取自队列轮询带回的那份
// radio 快照（同一个响应里的字段），所以这一面不另起一条每秒请求；档位仍收在设置页，这里报的是
// 服务端解析完的那一轴——本机存的选择可能比它宽，不一致时以面板为准。
function radioPanelState() {
  const key = PB.deviceKey;
  const q = (key && S.nodeQueue[key]) || {};
  const radio = q.radio || null;
  const rows = Array.isArray(q.tracks) ? q.tracks : [];
  const albums = radio && Array.isArray(radio.draft_albums) ? radio.draft_albums : [];
  return {
    key: availablePlaybackDevice(key) ? key : "",
    radio,
    sess: (radio && radio.session) || null,
    draft: radio && Array.isArray(radio.draft) ? radio.draft : [],
    albums,
    served: Number(radio && radio.session && radio.session.served) || 0,
    runway: Math.max(rows.length - (Number(q.position) || 0) - 1, 0)
  };
}
// 面板的预览清单有两档粒度：曲目一批五首，专辑一批五张整碟。勾选集与自动预览的尝试记录
// 只活在这一页上，清单本体在服务端那份草稿里（队列轮询原样带回）。粒度存本机。
const RADIO_UNIT_KEY = "zephyr-radio-unit";
const RADIOUI = { unit: "", sel: new Set(), tried: new Set() };
function radioUnit() {
  if (!RADIOUI.unit) {
    let raw = "";
    try { raw = typeof localStorage !== "undefined" ? String(localStorage.getItem(RADIO_UNIT_KEY) || "") : ""; } catch (e) { raw = ""; }
    RADIOUI.unit = raw === "album" ? "album" : "track";
  }
  return RADIOUI.unit;
}
function radioUnitSet(unit) {
  RADIOUI.unit = unit;
  try { if (typeof localStorage !== "undefined") localStorage.setItem(RADIO_UNIT_KEY, unit); } catch (e) { /* 存不下就只活在这一页 */ }
}
function ovRadioHasBatch(st) { return st.draft.length > 0 || st.albums.length > 0; }
function ovRadioAlbumKey(a) { return a.artist + "\u0001" + a.album; }
// 清单换批的判定就按这份签名：曲目批认 track_id，专辑批认藝人+碟名，服务端换了批才重写清单。
function ovRadioBatchSig(st) {
  if (st.albums.length) return st.albums.map(ovRadioAlbumKey).join(",");
  return st.draft.map(t => t.track_id).join(",");
}
// 勾选行折算成的曲目 id：曲目批直接取勾上的，专辑批把每张勾上的碟整碟展开。
function radioSelectedIDs(st) {
  if (st.albums.length) {
    const out = [];
    for (const a of st.albums) if (RADIOUI.sel.has(ovRadioAlbumKey(a))) out.push(...a.track_ids);
    return out;
  }
  return st.draft.filter(t => RADIOUI.sel.has(t.track_id)).map(t => t.track_id);
}
function ovRadioScopeLabel(sess) {
  const axis = RADIO_SCOPES.find(([id]) => id === radioScopeKey(sess && sess.scope)) || RADIO_SCOPES[0];
  return appT(axis[2]);
}
function ovRadioStats(st) {
  const unit = appT("m124").trim(), dash = "—";
  return kpi(appT("radioScopeTitle"), st.sess ? ovRadioScopeLabel(st.sess) : dash, "cyan", "layers") +
    kpi(appT("ovRadioServed"), st.sess ? st.served : dash, "gold", "radio", unit) +
    kpi(appT("ovRadioRunway"), st.runway, "amber", "music", unit);
}
// 面板那句实况只播两件必须说出口的事：没开时电台会把曲目排在哪儿（已经排好的一首都不动），以及
// 见底时该去哪儿放宽。见底与放宽的判定和队列操作条那句同源，两处不会说着不同的话。
// 面板分三种样子：没排过（开关与读数，补一枚「先排一批」）、排好一批等确认（清单加换一批/全部推送/
// 推送选中）、已经开台（读数与开关，清单在下方照旧可换可推）。判定只按服务端带回的那份 radio 快照。
function ovRadioMode(st) { return !st.key ? "none" : st.sess ? "on" : ovRadioHasBatch(st) ? "draft" : "idle"; }
// 面板那句实况只播两件必须说出口的事：预览的一批还没进队列，以及见底了该去哪儿放宽。见底与放宽的
// 判定和队列操作条那句同源，两处不会说着不同的话。
function ovRadioNote(st) {
  if (ovRadioHasBatch(st)) {
    const albumMode = !st.draft.length;
    return { text: appT(albumMode ? "ovRadioDraftNoteAlbum" : "ovRadioDraftNote", { count: albumMode ? st.albums.length : st.draft.length }), stall: false };
  }
  if (!st.radio) return { text: st.runway ? appT("ovRadioAppend") : appT("ovRadioColdStart"), stall: false };
  const sess = st.sess || {};
  const widen = sess.stall === "pool" && radioScopeKey(sess.scope) !== "library";
  return { text: widen ? appT("radioStalledNarrowTip") : sess.hints ? appT("radioHintsTip") : "", stall: widen };
}
// 预览清单的行跟队列行同一口径：勾选框、曲名、藝人 · 專輯 · 時長，再加那枚电台理由徽标。
// 确认前读到的理由和确认后队列里的理由是同一份服务端字段，所以这话不会在两处之间变。
function ovRadioSelBox(key, label) {
  return `<label class="check"><input type="checkbox" data-change="ov-radio-sel" data-key="${esc(key)}" aria-label="${esc(label)}"${RADIOUI.sel.has(key) ? " checked" : ""}><span class="box"></span></label>`;
}
function ovRadioDraftRows(rows) {
  return rows.map(t => {
    const name = t.title || appT("m128");
    const meta = [artistLabel(t.artist) || appT("m117"), t.album || ""].filter(Boolean).join(" · ");
    return `<div class="ov-radio-drow">${ovRadioSelBox(t.track_id, name)}`
      + `<span class="ov-radio-dname truncate" title="${esc(name)}">${esc(name)}</span>`
      + `<span class="ov-radio-dmeta truncate txt-faint">${esc(meta)}${t.duration_ms ? " · " + fmtDur(t.duration_ms) : ""}${radioReasonSuffix(t.reason)}</span></div>`;
  }).join("");
}
// 专辑批一行是一张碟：封面、碟名、藝人 · n首 · 总时长。行上的 id 集就是这张卡的整副曲目，
// 服务端排批时已把在队里的剔掉，所以点推送选中不必再问一次库。
function ovRadioAlbumRows(albums) {
  return albums.map(a => {
    const name = a.album || appT("m128");
    const meta = [artistLabel(a.artist) || appT("m117"), I18n.number(a.track_count) + appT("m124").trim()].filter(Boolean).join(" · ");
    return `<div class="ov-radio-drow ov-radio-alb">${ovRadioSelBox(ovRadioAlbumKey(a), name)}`
      + `<span class="ov-radio-acover">${a.cover_hash ? `<img src="${esc(coverURL(a.cover_hash, 96))}" alt="" loading="lazy">` : icon("disc", 26)}</span>`
      + `<span class="ov-radio-dname truncate" title="${esc(name)}">${esc(name)}</span>`
      + `<span class="ov-radio-dmeta truncate txt-faint">${esc(meta)}${a.duration_ms ? " · " + fmtDur(a.duration_ms) : ""}${radioReasonSuffix(a.reason)}</span></div>`;
  }).join("");
}
function ovRadioBatchRows(st) {
  return st.albums.length ? ovRadioAlbumRows(st.albums) : ovRadioDraftRows(st.draft);
}
function ovRadioNoteShell(note) {
  return `<p class="ov-note ov-radio-note${note.stall ? " ply-radio-stall" : ""}" id="ov-radio-note" data-shown="${note.text ? "1" : "0"}" role="status">${esc(note.text)}</p>`;
}
function ovRadioTopRow(st) {
  const queueBtn = `<button class="btn xs ghost" data-act="ov-radio-queue" data-id="${esc(st.key)}">${appH("ovRadioOpenQueue")} ${icon("chevR", 12)}</button>`;
  const unit = `<div class="ov-radio-unit" role="group" aria-label="${appH("ovRadioUnitAria")}">${[["track", "ovRadioUnitTracks"], ["album", "ovRadioUnitAlbums"]].map(([id, k]) =>
    `<button class="btn xs ghost" data-act="ov-radio-unit" data-id="${esc(st.key)}" data-unit="${id}" aria-pressed="${radioUnit() === id}">${appH(k)}</button>`).join("")}</div>`;
  const toggle = st.sess ? `<button class="btn xs ghost ply-radio" id="ov-radio-toggle" data-act="ov-radio-toggle" data-id="${esc(st.key)}" aria-pressed="false">${icon("radio", 12)} ${appH("radioTitle")}</button>` : "";
  return `<div class="ov-radio-top">${unit}${toggle}${queueBtn}</div>`;
}
function ovRadioStatsShell(st) {
  return `<div class="kpis ov-kpis ov-radio-stats" id="ov-radio-stats">${ovRadioStats(st)}</div>`;
}
function ovRadioInner(st) {
  if (!st.key) return empty("radio", appT("radioNeedDevice"), "", true);
  const note = ovRadioNote(st);
  if (!ovRadioHasBatch(st)) {
    const lead = `<button class="btn xs ghost" data-act="ov-radio-draft" data-id="${esc(st.key)}" title="${appH("ovRadioDraftTip")}" aria-label="${appH("ovRadioDraftTip")}">${icon("radio", 12)} ${appH("ovRadioDraftBtn")}</button>`;
    return ovRadioTopRow(st) + (st.sess ? ovRadioStatsShell(st) : "")
      + `<div class="ov-radio-top">${lead}</div>`
      + ovRadioNoteShell(note);
  }
  const acts = `<div class="ov-radio-top"><button class="btn xs ghost" data-act="ov-radio-reshuffle" data-id="${esc(st.key)}">${icon("refresh", 12)} ${appH("ovRadioReshuffle")}</button>`
    + `<button class="btn xs primary" data-act="ov-radio-commit" data-id="${esc(st.key)}">${icon("play", 12)} ${appH("ovRadioCommit")}</button>`
    + `<button class="btn xs ghost" id="ov-radio-push-sel" data-act="ov-radio-push-sel" data-id="${esc(st.key)}" disabled>${appH("ovRadioPushSel")}</button></div>`;
  return ovRadioTopRow(st) + (st.sess ? ovRadioStatsShell(st) : "")
    + `<div class="ov-radio-draft" id="ov-radio-draft" data-ids="${esc(ovRadioBatchSig(st))}">${ovRadioBatchRows(st)}</div>`
    + acts + ovRadioNoteShell(note);
}
function ovRadioShell(st) {
  return `<div class="ov-radio" id="ov-radio" data-key="${esc(st.key)}" data-mode="${ovRadioMode(st)}" data-batch="${ovRadioHasBatch(st) ? "1" : "0"}" data-unit="${esc(radioUnit())}">${ovRadioInner(st)}</div>`;
}
// 打开这面自动排一批的闸门：每台设备每档粒度只代排一次，写失败也认作已试，不留循环重试。
function ovRadioAutoDraft(st) {
  if (!st.key || ovRadioHasBatch(st)) return;
  if (PB.radioBusy === st.key) return;
  const tag = st.key + "|" + radioUnit();
  if (RADIOUI.tried.has(tag)) return;
  RADIOUI.tried.add(tag);
  radioDraftBatch(st.key);
}
// 勾选态只动这一处：推送选中键的禁用与计数。清单重写时行上的 checked 由 RADIOUI.sel 现拼。
function paintRadioSel(st) {
  const btn = $("#ov-radio-push-sel");
  if (!btn) return;
  const n = radioSelectedIDs(st).length;
  btn.disabled = !n;
  const label = appT("ovRadioPushSel") + (n ? " · " + I18n.number(n) : "");
  if (btn.dataset.label !== label) { btn.dataset.label = label; btn.innerHTML = esc(label); }
}
function paintOvRadio() {
  const box = $("#ov-radio");
  if (!box) return;
  const st = radioPanelState();
  const mode = ovRadioMode(st);
  const batch = ovRadioHasBatch(st) ? "1" : "0";
  // 换了焦点输出、预览跳到实况、清单刚落地/被确认掉，或曲目专辑两档对调（行结构不同），整块重建。
  const unit = radioUnit();
  if (box.dataset.key !== st.key || box.dataset.mode !== mode || box.dataset.batch !== batch || box.dataset.unit !== unit) {
    box.dataset.key = st.key; box.dataset.mode = mode; box.dataset.batch = batch; box.dataset.unit = unit; box.innerHTML = ovRadioInner(st);
  }
  paintRadioSwitch($("#ov-radio-toggle"), st.key, playerBarConnected());
  const stats = $("#ov-radio-stats");
  if (stats) stats.innerHTML = ovRadioStats(st);
  const list = $("#ov-radio-draft");
  // 清单只在服务端那批真的换了时重写：每趟轮询重排一次会让行在手指底下跳动。换批同时清掉旧勾选。
  if (list) {
    const ids = ovRadioBatchSig(st);
    if (list.dataset.ids !== ids) {
      list.dataset.ids = ids; list.innerHTML = ovRadioBatchRows(st);
      const keep = new Set(st.albums.length ? st.albums.map(ovRadioAlbumKey) : st.draft.map(t => t.track_id));
      RADIOUI.sel.forEach(k => { if (!keep.has(k)) RADIOUI.sel.delete(k); });
      const rows = list.querySelectorAll("input[type=checkbox]");
      rows.forEach(cb => { cb.checked = RADIOUI.sel.has(cb.dataset.key); });
    }
  }
  const note = ovRadioNote(st), el = $("#ov-radio-note");
  if (el) {
    el.dataset.shown = note.text ? "1" : "0";
    el.classList.toggle("ply-radio-stall", note.stall);
    if (el.textContent !== note.text) el.textContent = note.text;
  }
  paintRadioSel(st);
}
// 「打开队列」走的是主页那条既有路径：先确保手上有一份服务端队列快照，再交给播放器控制台。
// 电台的曲目只有排在队列里才看得见理由，所以这枚键是面板唯一的下钻口。
async function ovRadioOpenQueue(deviceKey) {
  const target = requirePlaybackDevice(deviceKey);
  if (!target) { guidePlaybackDevice(""); return; }
  const q = await api("GET", `/nodes/${enc(target.id)}/queue?device_key=${enc(target.key)}`).catch(() => null);
  if (q && Array.isArray(q.tracks)) S.nodeQueue[target.key] = q;
  await openPlayerLazy(target.key);
}
// 先排一批 / 换一批走同一个动词：服务端选人，队列一个字都不动。锚点跟开台同一口径——正在放（或暂停
// 里等续播）的那首才算锚。换一批不用客户端报排除表：服务端记得上一批预览，自己把它们连同已在队列的
// 一起排掉，界面这边只管乐观回显、写失败滚回。
async function radioDraftBatch(deviceKey) {
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PB.radioBusy) return;
  const q = S.nodeQueue[deviceKey] || null;
  const prev = q ? q.radio : undefined;
  const p = S.play[deviceKey] || {};
  const pref = radioPref();
  PB.radioBusy = deviceKey;
  paintTransit(deviceKey);
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/radio/draft`, {
      device_key: deviceKey,
      track_id: p.playing || p.state === "paused" ? p.track_id || "" : "",
      narrow: pref.scope, novelty: pref.novelty, unit: radioUnit()
    });
    const rows = r && Array.isArray(r.draft) ? r.draft : [];
    // 台开着时预览不动 active：这一批确认了是接在尾巴上，不是把台关掉重开。
    if (q) q.radio = Object.assign({}, prev, {
      draft: rows, draft_unit: (r && r.draft_unit) || "", draft_albums: (r && r.draft_albums) || []
    });
    await refreshPlayerBar();
  } catch (e) {
    toast(e.message, "err");
    if (q) q.radio = prev;
  } finally {
    PB.radioBusy = null;
    paintTransit(deviceKey);
  }
}
// 全部推送：确认过的那批才进队列。台没开时同时开台，之后的尾巴由服务端自己续排；台开着时服务端
// 把这批接在队尾、不动会话，回执同形。弹语按这两种落点分开说，别在尾推时谎称"电台开始了"。
async function radioCommitDraft(deviceKey) {
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PB.radioBusy) return;
  const q = S.nodeQueue[deviceKey] || null;
  const prev = q ? q.radio : undefined;
  const st = radioPanelState();
  const pushed = st.albums.length ? st.albums.reduce((n, a) => n + (Number(a.track_count) || 0), 0) : st.draft.length;
  PB.radioBusy = deviceKey;
  paintTransit(deviceKey);
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/radio/commit`, { device_key: deviceKey });
    if (r && r.queue) S.nodeQueue[deviceKey] = r.queue;
    if (prev && prev.active) toast(appT("ovRadioPushedToast", { count: pushed }), "ok");
    else toast(appT("radioStartedToast", { count: Number(r && r.radio && r.radio.served) || 0 }), "ok");
    RADIOUI.sel.clear();
    // 推送落地直接掀开队列：这批曲目就排在里面，停下来对一眼比回主页再点「打开队列」少一步。
    await openPlayerLazy(deviceKey);
    await refreshPlayerBar();
  } catch (e) {
    toast(e.message, "err");
    if (q) q.radio = prev;
  } finally {
    PB.radioBusy = null;
    paintTransit(deviceKey);
  }
}
// 推送选中：只把勾上的曲目（专辑模式算整碟）排到队列末尾，电台开关与播放状态都不碰。批量入队
// 的回执与队列轮询同形（服务端把电台块一并带回），所以直接落缓存再开队列，不再有半截 radio
// 盖掉轮询正主的问题。
async function radioPushSelected(deviceKey) {
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PB.radioBusy) return;
  const ids = radioSelectedIDs(radioPanelState());
  if (!ids.length) return;
  PB.radioBusy = deviceKey;
  paintTransit(deviceKey);
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/queue/batch`, { track_ids: ids, next: false, device_key: deviceKey });
    if (r && r.queue && Array.isArray(r.queue.tracks)) S.nodeQueue[deviceKey] = r.queue;
    RADIOUI.sel.clear();
    toast(appT("ovRadioPushedToast", { count: ids.length }), "ok");
    await openPlayerLazy(deviceKey);
    await refreshPlayerBar();
  } catch (e) {
    toast(e.message, "err");
  } finally {
    PB.radioBusy = null;
    paintTransit(deviceKey);
  }
}
// 服务端给的理由是打分时顺手产出的闭集 token，不是自由文案：认得的翻成词条，认不出的整段
// 丢掉——宁可不显示，也不把内部字段名播报给用户。
const RADIO_REASON_KEYS = {
  genre: "radioWhyGenre", genre2: "radioWhyGenre2", unheard: "radioWhyUnheard", artist: "radioWhyArtist",
  loved: "radioWhyLoved", fav: "radioWhyFav", away: "radioWhyAway", pace: "radioWhyPace",
  cooling: "radioWhyCooling", loose: "radioWhyLoose",
  // 派生标签的两条出处：说的是这首歌左右的行标着什么，不是它自己标着什么，所以词条里不许出现
  // 流派名（§14.5 B 档硬约束），用户能核的是同藝人、同一张碟或同一个文件夹。
  hint_artist: "radioWhyHintArtist", hint_near: "radioWhyHintNear",
  // 企划轴（§14.5-1）：词就在文件夹名里，用户打开文件夹就能核对，所以词条直接报企划名。这五条
  // 是闭合集，服务端字典里没写进来的键会整段丢掉，不会生出一句没人翻译过的话。
  plan_test_pressing: "radioWhyPlanTest", plan_live: "radioWhyPlanLive",
  plan_audiophile: "radioWhyPlanAudio", plan_instrumental: "radioWhyPlanInstr",
  plan_remaster: "radioWhyPlanRemaster"
};
function radioReasonText(reason) {
  if (!reason) return "";
  return String(reason).split("|").map(tok => RADIO_REASON_KEYS[tok]).filter(Boolean).map(k => appT(k)).join("·");
}
function radioReasonSuffix(reason) {
  const text = radioReasonText(reason);
  // 徽标先行：电台续排的行要在副信息里一眼认得出，否则队列看着像自己攒的那份。理由本身读不懂
  // 也不打紧——它是附注，认不出的 token 上面已经整段丢掉了。
  return text ? ` · <span class="q-reason">${icon("radio", 11)}<span title="${appH("radioWhyTitle")}">${esc(text)}</span></span>` : "";
}
const PB = {
  deviceKey: "", nodeId: "", device: null, chosen: false,
  nodes: [], devices: [], registry: [], loaded: false, nodesError: false, devicesError: false, nodesAt: 0, inventoryRevision: 0,
  seq: 0, busy: null, fresh: false, trackID: "", track: null, dragging: false, volDrag: false,
  seekContext: null, seekPending: 0, volPending: 0, mutePrev: {}, muteBusy: "", pendingTransport: null,
  // 批次1乐观态：transit 记每台设备在途的传输写（pause/resume/start/prev/next/stop），
  // modeBusy 是队列模式写的单飞闸；radioBusy 同理，管随意听开关那一次写。
  // 写入确认或失败前，按钮锁定、轮询不回填真实态。
  transit: {}, modeBusy: null, radioBusy: null,
  // B档：SSE playback 事件化。live 标记实时流在网（状态轮询降为 4s 安全网），
  // hintSeq 是提示序号、hintRun 是补读单飞：读途中又到达的提示合并进同一条补读链。
  live: false, hintSeq: 0, hintRun: null,
  // Last play_error toasted per device: the console toasts a new failure once,
  // and the bar keeps the hint until the server clears it at the next install.
  playErrShown: {}
};
const DEVICE_EVENTS = { last: "", timer: 0, busy: false, pending: false, bound: false };
/* ---- 批次1：传输乐观态 ----
   传输键按下即先行回显并锁住整排（在途重点击与秒级轮询都不会把按钮打回），
   写失败解锁后下一次绘制自然落回服务器真态；超时兜底防断链请求把键锁死。 */
const TRANSIT_MS = 5000;
function transitSet(key, op) { if (key) PB.transit[key] = { op, at: Date.now() }; }
function transitClear(key, op) {
  const t = PB.transit[key];
  if (t && (!op || t.op === op)) delete PB.transit[key];
}
function transitOp(key) {
  const t = key ? PB.transit[key] : null;
  if (!t) return "";
  if (Date.now() - t.at > TRANSIT_MS) { delete PB.transit[key]; return ""; }
  return t.op;
}
// 在途操作临时覆写状态快照的播放态字段，播放条与控制台两端绘制口径一致。
function transitPlay(key, p) {
  const op = transitOp(key);
  if (op === "pause") return { ...p, playing: false, state: "paused" };
  if (op === "resume") return { ...p, playing: true, state: "playing" };
  if (op === "stop") return { ...p, playing: false, state: "idle" };
  return p;
}
function paintTransit(key) {
  paintPlayerBar();
  if (key && PLY.deviceKey === key && $("#ply-body")) paintPlayerLive();
  paintOvRadio();
}
/* 批次2在途态原语：ACT 处理器拿得到触发元素（onClick 传 el），busyAct 给它挂
   .busy（CSS 负责转环+屏蔽点击），异步收尾复原；拿不到元素的老调用面直接放行，
   不改既有行为。行内按钮随后被整表重绘也没关系——finally 只会摸到游离节点。 */
async function busyAct(el, fn) {
  if (!el || !el.classList || el.classList.contains("busy")) return fn ? fn() : undefined;
  const wasDisabled = el.disabled;
  el.classList.add("busy"); el.disabled = true;
  try { return await fn(); } finally { el.classList.remove("busy"); el.disabled = wasDisabled; }
}
/* 静音回显：音量归零即整钮转琥珀（按下态同步给辅助技术），提示只教操作不播报状态。
   图标切换仍由各 paint 顺手做，这里统一 summary 侧呈现（播放条 pb 与播放控制台 ply 共用）。 */
function paintVolumeMutedState(prefix, muted) {
  const btn = $("#" + prefix + "-vol-btn");
  if (!btn) return;
  btn.setAttribute("aria-pressed", muted ? "true" : "false");
  btn.classList.toggle("muted", !!muted);
  const tip = appT("m163") + " · " + appT(muted ? "volUnmuteHint" : "volMuteHint");
  if (btn.title !== tip) { btn.title = tip; btn.setAttribute("aria-label", tip); }
}
/* 「清空」双击判定窗是否正处于第一下：浮岛渲染据此把按钮点亮成确认色。
   （PLY_CLEAR_PENDING 是脚本作用域的 let，岛里够不着，只走这个访问器。） */
function plyClearArmed(deviceKey) {
  return !!deviceKey && PLY_CLEAR_PENDING === deviceKey && !queueClearAllMode(deviceKey);
}
function invalidateDeviceInventory() {
  PB.inventoryRevision++; PB.nodesAt = 0;
  // Track windows are library snapshots: mounts, scans and node churn all
  // surface here, so the paged rows and metadata index reset with them.
  // island-player 切块后引擎可能尚未就位：没就位就没有窗口可废，typeof 跳过即正确空操作。
  if (typeof invalidateTrackWindows === "function") invalidateTrackWindows();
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
        S.view === "devices" ? (typeof refreshDevicesView === "function" ? refreshDevicesView(true) : typeof refreshTerminalCenter === "function" ? refreshTerminalCenter() : null) : null
      ]);
    }
  } finally { DEVICE_EVENTS.busy = false; }
}
// B (方案 §4.1): the socket itself lives in core/realtime (single trunk,
// visibility close, capped backoff, degraded→poll fallback). app.js only
// binds the console-side semantics once: deduped devices→inventory, and the
// access restart that must finish the session refresh before redialling.
/* ---- 批次B：播放状态事件化 ----
   服务端在传输态/会话/队列/音量真正变化时沿 SSE 推一条 playback 提示；提示到达就补
   一次真值回读（join 进行中的 PB.busy 单飞，hintSeq 兜住读途中的新提示），于是暂停、
   恢复、自动切曲这些写操作的图标收敛不再依赖 1 秒轮询的下一拍。实时流在网时把固定节拍
   降为 4 秒安全网——播放位置回锚与缓冲/欠载等次级指标仍按它刷新，不能整拍停掉；
   断流或降级即恢复 1 秒。 */
function playbackBeat() { return PB.live ? 4000 : 1000; }
function setPlaybackCadence(live) {
  if (PB.live === !!live) return;
  PB.live = !!live;
  // 播放器条未挂载（无 #player-bar）时键还不存在，注册留给 initPlayerBar。
  if (polls.has("playback")) poll("playback", refreshPlayerBar, playbackBeat(), false);
}
async function playbackHint() {
  PB.hintSeq++;
  // One runner for all hints: it re-reads until the sequence goes quiet under it, so a
  // hint landing mid-flight earns its read without a second loop racing the first.
  if (PB.hintRun) return PB.hintRun;
  PB.hintRun = (async () => {
    try {
      let last = 0;
      while (PB.hintSeq !== last) {
        last = PB.hintSeq;
        if (PB.busy) { try { await PB.busy; } catch (e) { /* 失败由下一拍或补读兜底 */ } }
        try { await refreshPlayerBar(); } catch (e) { /* 回读链自带 toast，不在这里翻车 */ }
      }
    } finally { PB.hintRun = null; }
  })();
  return PB.hintRun;
}
function bindRealtimeTrunk() {
  if (DEVICE_EVENTS.bound) return;
  DEVICE_EVENTS.bound = true;
  Realtime.on("devices", "trunk:devices", event => {
    if (!event || !event.lastEventId || event.lastEventId === DEVICE_EVENTS.last) return;
    DEVICE_EVENTS.last = event.lastEventId;
    invalidateDeviceInventory();
  });
  Realtime.on("playback", "trunk:playback", () => { playbackHint(); });
  Realtime.on("access", "trunk:access", async () => {
    Realtime.stop(); // hold the retry loop while the session reloads
    if (typeof settingsRefreshSession === "function") await settingsRefreshSession();
    invalidateDeviceInventory();
    startDeviceEvents();
  });
  // SSE churn alone must not trip the banner; only a sustained failure
  // (degraded) counts as a miss, and any live reopen clears it.
  Realtime.onStatus(status => {
    setPlaybackCadence(status === "live");
    if (status === "live") connOK();
    else if (status === "degraded") connFail();
  });
}
function startDeviceEvents(restart = false) {
  if (typeof EventSource !== "function" || typeof Realtime === "undefined") return;
  bindRealtimeTrunk();
  const url = "/api/v1/devices/events";
  if (restart) Realtime.restart(url);
  else Realtime.start(url);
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
// Focus is a per-controller choice that outlives a reload: each browser remembers
// the output its user last picked (the auto-follow-the-latest-stream model is the
// one industry deliberately avoids — anyone else starting music hijacks the bar).
// With no history yet, the first pick prefers an output that is actually playing
// over the arbitrary first row of the list.
const PB_FOCUS_KEY = "zephyr:pb:focus";
function rememberedFocus() {
  try { return (globalThis.localStorage && globalThis.localStorage.getItem(PB_FOCUS_KEY)) || ""; } catch (e) { return ""; }
}
function rememberFocus(deviceKey) {
  if (!deviceKey) return;
  try { globalThis.localStorage.setItem(PB_FOCUS_KEY, deviceKey); } catch (e) { /* storage off or full: focus simply falls back per load */ }
}
function initialPlaybackDevice(devices) {
  const saved = rememberedFocus();
  return devices.find(d => playbackDeviceKey(d) === saved) || devices.find(d => d.play_state) || devices[0];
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
  if (typeof closeSleepPopovers === "function") closeSleepPopovers();
  wrap.open = true;
}
function takePlaybackIntent(deviceKey, changed) {
  const pending = PB.pendingTransport;
  PB.pendingTransport = null;
  if (!pending || !deviceKey || !changed || Date.now() - pending.at > 60000) return "";
  return pending.act;
}
function devicePopoverHtml(prefix = "pb") {
  return `<details class="pop pb-term" id="${prefix}-term-wrap" data-disabled="1"><summary id="${prefix}-term" aria-label="${appH("m164")}" aria-expanded="false" title="${appH("m164")}">${icon("speaker", 14)}<span class="pb-term-name truncate" id="${prefix}-node-label">—</span></summary><div class="pop-menu pb-term-menu" role="menu" id="${prefix}-term-menu"></div></details>`;
}
function volumePopoverHtml(prefix = "pb") {
  return `<details class="pop pb-vol" id="${prefix}-vol-wrap"><summary id="${prefix}-vol-btn" aria-label="${appH("m163")}" aria-pressed="false" aria-expanded="false" title="${appH("m163")}"><span class="pb-vol-ic" id="${prefix}-vol-ic">${icon("speaker", 16)}</span><span class="pb-vol-val mono" id="${prefix}-volume-value">100</span></summary><div class="pop-menu pb-vol-menu"><input id="${prefix}-volume" type="range" min="0" max="100" step="1" value="100" data-change="${prefix}-volume" aria-label="${appH("m163")}" disabled></div></details>`;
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
  // Active-first so the busy output is the top row, then a per-row state badge;
  // sort is stable, so idle devices keep the server's order.
  const prio = d => d.play_state === "playing" ? 0 : d.play_state === "paused" ? 1 : 2;
  const ordered = PB.devices.slice().sort((a, b) => prio(a) - prio(b));
  const sig = JSON.stringify([ordered.map(d => [playbackDeviceKey(d), playbackDeviceLabel(d), d.play_state || ""]), currentKey, appT("m175"), appT("m176")]);
  if (menu.dataset.sig === sig) return;
  menu.dataset.sig = sig;
  menu.innerHTML = ordered.length
    ? ordered.map(d => {
        const key = playbackDeviceKey(d), sel = key === currentKey;
        const badge = d.play_state === "playing" ? `<em class="pop-state live">${esc(appT("m180"))}</em>`
          : d.play_state === "paused" ? `<em class="pop-state">${esc(appT("m181"))}</em>` : "";
        return `<button class="pop-item ${sel ? "active" : ""}" role="menuitemradio" aria-checked="${sel}" data-act="${prefix}-device-pick" data-device-key="${esc(key)}">${icon("speaker", 13)}<span class="truncate">${esc(playbackDeviceLabel(d))}</span>${badge}${sel ? icon("check", 13) : ""}</button>`;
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
// 阶段 island-player 切块先行件（2027-01-01，计划第二批）：播放器控制台引擎从岛包同步面
// 切出为 /dist/island-player.js，islands.js 求值即发起抓取并把 promise 挂在 islandPlayerReady()。
// boot 可达的开屏入口一律走 openPlayerLazy：先等引擎就位再按老名字调 openPlayer（引擎求值后
// 符号即在全局，调用面不需要改名）；加载失败给一次可见提示，不留静默死按钮。
function islandPlayerReady() {
  const p = globalThis.islandPlayerReady && globalThis.islandPlayerReady();
  return p && typeof p.then === "function" ? p : Promise.resolve();
}
function openPlayerLazy(key) {
  // 快路径：引擎已在位（岛求值后、以及 vm harness 里直接装载引擎的唯一形态）就同步开屏，
  // 切块不把主干与测试链的调用时机推后哪怕一个微任务；引擎未到才排队等 promise。
  if (typeof openPlayer === "function") return openPlayer(key);
  return islandPlayerReady().then(
    () => { if (typeof openPlayer === "function") return openPlayer(key); },
    () => { toast(appT("m896"), "err"); }
  );
}
// 阶段 island-library 切块推广轮二（2027-01-01）：曲库引擎与屏幕壳退出 islands.js，
// 成岛 /dist/island-library.js。与 player/favorites 不同，曲库 boot 不上屏，islands.js
// 只登记 islandLibraryReady()——第一次有人等它才发起抓取（失败可重试，同 lazyBundle 语义）。
// 所有会碰曲库符号的主干入口统一走 libraryGated：引擎已在位同步执行，时序与切块前逐拍
// 一致（harness 直接装载 browse 源码即此形态）；未位则等岛落地再执行，期间用户已经换屏
// 的话由各自的入口守卫消化，加载失败与 openPlayerLazy 同口径提示。
function libraryGated(fn) {
  if (typeof lbState === "function") return fn();
  const p = globalThis.islandLibraryReady && globalThis.islandLibraryReady();
  if (!p || typeof p.then !== "function") return undefined;
  return p.then(
    () => {
      if (typeof lbState !== "function") return undefined;
      const r = fn();
      // P2-2：岛交棒即换页签，URL 跟一拍；fn 自身异步时再挂一尾。
      if (r && typeof r.then === "function") return r.then(x => { syncViewURL(); return x; });
      syncViewURL();
      return r;
    },
    () => { toast(appT("m896"), "err"); }
  );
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
        ${typeof sleepPopoverHtml === "function" ? sleepPopoverHtml("pb", "") : '<span class="pb-sleep-slot"></span>'}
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
    if (PB.deviceKey) openPlayerLazy(PB.deviceKey);
  });
  new ResizeObserver(entries => {
    document.documentElement.style.setProperty("--player-bar-height", Math.ceil(entries[0].target.getBoundingClientRect().height) + "px");
  }).observe($("#player-bar"));
  startDeviceEvents();
  poll("playback", refreshPlayerBar, playbackBeat(), true);
}
function selectPlayerBar(deviceKey) {
  if (PLY.deviceKey && $("#ply-body") && PLY.deviceKey !== deviceKey) {
    if (deviceKey) return openPlayerLazy(deviceKey);
    closeModal();
  }
  PB.chosen = true;
  const changed = deviceKey !== PB.deviceKey;
  if (changed) {
    PB.deviceKey = deviceKey; PB.seq++; PB.busy = null; PB.fresh = false; PB.transit = {};
    PB.trackID = ""; PB.track = null;
    PB.dragging = PB.volDrag = false; PB.seekContext = null;
    PB.seekPending = PB.volPending = 0;
    rememberFocus(deviceKey);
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
        PB.deviceKey = playbackDeviceKey(initialPlaybackDevice(PB.devices)); PB.chosen = true;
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
    // 主页那张卡的电台读数搭同一趟轮询：radio 字段就挂在这条队列响应上，不再起第二条计时器。
    paintOvRadio();
  })().finally(() => { if (PB.busy === work) PB.busy = null; });
  PB.busy = work;
  return work;
}
function playerBarConnected() {
  return !!(PB.loaded && !PB.devicesError && PB.fresh && availablePlaybackDevice(PB.deviceKey) && (S.play[PB.deviceKey] || {}).connected);
}
function paintPlayerBar() {
  const root = $("#player-bar"); if (!root) return;
  const key = PB.deviceKey, device = availablePlaybackDevice(key), p = transitPlay(key, S.play[key] || {});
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
  // 在途写锁住整排传输键（含控制台侧），并把转环挂到触发它的那颗键上。
  const op = transitOp(key);
  const lock = !!op;
  button("#pb-prev", !connected || !tracks.length || lock);
  button("#pb-next", !connected || !tracks.length || (!wraps && pos >= tracks.length - 1) || lock);
  const pp = button("#pb-pause", !connected || (!active && !tracks.length) || lock);
  const busySel = { prev: "#pb-prev", next: "#pb-next", start: "#pb-pause", pause: "#pb-pause", resume: "#pb-pause" }[op] || "";
  for (const sel of ["#pb-prev", "#pb-next", "#pb-pause"]) { const b = $(sel); if (b) b.classList.toggle("busy", sel === busySel); }
  const ppLabel = active && p.playing ? appT("m183") : active && p.state === "paused" ? appT("m159") : appT("m868");
  if (pp && pp.title !== ppLabel) { pp.innerHTML = icon(active && p.playing ? "pause" : "play", 18); pp.title = ppLabel; pp.setAttribute("aria-label", ppLabel); }
  // 引擎未就位时浮层标记还是占位槽（playerBarShell），paintSleepPopover 无对象可画即空转；
  // island-player 落地后岛侧补挂标记，本行从下一秒起照常生效。
  if (typeof paintSleepPopover === "function") paintSleepPopover("pb", connected ? key : "", Number(p.sleep_stop_at) || 0);
  paintModePopover("pb", mode, connected);
  paintBarEq(key);
  const mqa = !!(active && p.mqa), mqaSoft = !!(active && p.mqa_degraded), dop = !!(active && p.dop), converted = !!(active && p.converted), strict = (mqa && !mqaSoft) || dop;
  const fallbackTip = active && p.output_fallback ? I18n.t("features.outputFallback", { device: p.output_fallback }) : "";
  // Which conversion ran decides what the mark may claim: p.dsd_rate is only set when the
  // source was DSD, and an MP3 that reached PCM through the format fallback has no such story.
  const dsdConv = converted && (p.dsd_rate > 0 || String((t && t.codec) || "").toLowerCase() === "dsd");
  const mqaBadge = $("#pb-mqa");
  if (mqaBadge) {
    mqaBadge.hidden = !(strict || mqaSoft || converted || fallbackTip);
    if (converted) mqaBadge.innerHTML = codecMark("pcm", dsdConv ? "DSD→PCM" : appT("formatConvertedMark"));
    else if (dop) mqaBadge.innerHTML = codecMark("dsd", "DSD");
    else if (mqa) mqaBadge.innerHTML = codecMark("mqa", "MQA");
    else if (fallbackTip) mqaBadge.innerHTML = codecMark("pcm", I18n.t("features.outputFallbackMark"), fallbackTip);
    const convTip = converted ? [dsdConv ? appT("dsdConverted") : appT("formatConverted"), typeof ratePairTip === "function" ? ratePairTip(p) : "", fallbackTip].filter(Boolean).join(" · ") : "";
    const spTip = signalPathTip(p, { active, mqa, mqaSoft, dop, converted });
    const legacyTip = convTip || fallbackTip || (dop ? (p.bit_perfect ? appT("dopBitPerfect") : appT("dopBadge"))
      : (mqaSoft ? appT("mqaDegradedBadge") : (p.bit_perfect ? appT("mqaBitPerfect") : appT("mqaBadge"))));
    mqaBadge.title = spTip ? (legacyTip ? spTip + "\n" + legacyTip : spTip) : legacyTip;
  }
  const rate = p.rate || (t && t.rate) || 0;
  const total = active ? Math.max(0, p.duration_ms || (t && t.duration_ms) || 0) : 0;
  const elapsed = active && rate && p.pts ? clamp(p.pts / rate * 1000, 0, total || Infinity) : 0;
  const seek = $("#pb-seek"), vol = $("#pb-volume");
  if (seek) {
    seek.disabled = !active || !rate || !total;
    seek.classList.toggle("pending", PB.seekPending > 0);
    if (!PB.dragging && !PB.seekPending && document.activeElement !== seek) { seek.max = String(Math.round(total)); seek.value = String(Math.round(elapsed)); set("#pb-elapsed", fmtDur(elapsed)); }
    seek.setAttribute("aria-valuetext", fmtDur(Number(seek.value)) + " / " + fmtDur(total));
    set("#pb-total", fmtDur(total));
  }
  if (vol) {
    // 位完美不再冻结滑杆：调离 100 会让本曲改走软件链（见服务端降级），徽标如实翻转。
    vol.disabled = !active;
    vol.classList.toggle("pending", PB.volPending > 0);
    vol.title = "";
    // fixed/strict 的施加读数恒 100，滑杆改跟 play_devices 库存位置，松手不回弹。
    if (!PB.volDrag && !PB.volPending && document.activeElement !== vol) {
      const pos = active ? storedPlayPosition(p, key) : null;
      vol.value = String(clamp(pos != null ? pos : (p.volume == null ? 100 : Number(p.volume)), 0, 100)); set("#pb-volume-value", appN(Number(vol.value)));
    }
    vol.setAttribute("aria-valuetext", appN(Number(vol.value) / 100, { style: "percent" }));
    // Muted means the icon says so: the same zero the slider shows becomes the speaker
    // cross, and the summary side (badge/pressed/tooltip) is handled uniformly by the mute paint helper.
    const volIc = $("#pb-vol-ic");
    if (volIc) {
      const muted = active && Number(vol.value) === 0;
      const want = icon(muted ? "speakerMute" : "speaker", 16);
      if (volIc.innerHTML !== want) volIc.innerHTML = want;
      paintVolumeMutedState("pb", muted);
    }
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
// 阶段 D2c：bulkAuth / bulkDelete 跟着 terminal-ops.js 懒加载（批量按钮只在终端表格里出现），
// deleteNodes 留在主干——配置抽屉、终端详情与向导都要复用同一条撤销删除链路。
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

/* ---------- shared tile builder ---------- */
function tile(ic, name, sub, act, color, id) {
  return `<button class="tile" style="--tc:var(--${color})" data-act="${act}" ${id ? `data-id="${esc(id)}"` : ""}><span class="t-ic">${icon(ic, 16)}</span><span class="t-name">${esc(name)}</span><span class="t-sub">${esc(sub)}</span></button>`;
}
const CMD_ZH = { get "os-check"() { return appT("m256"); }, get "os-upgrade"() { return appT("m257"); }, get netdiag() { return appT("m258"); }, get "apt-install"() { return appT("m259"); }, get "apt-source"() { return appT("m260"); }, get "agent-upgrade"() { return appT("m261"); } };

/* ---- shared server-side playback queue actions ---- */
async function queueMove(deviceKey, dir) {
  const target = requirePlaybackDevice(deviceKey); if (!target) { guidePlaybackDevice(dir); return; }
  if (transitOp(deviceKey)) return;
  transitSet(deviceKey, dir); paintTransit(deviceKey);
  try {
    await api("POST", `/nodes/${enc(target.id)}/queue/${dir}?device_key=${enc(deviceKey)}`);
    toast(dir === "next" ? appT("m263") : appT("m264"), "ok");
  } catch (e) { toast(e.message, "err"); }
  finally { transitClear(deviceKey, dir); }
  await queueAfter(deviceKey);
  await settlePlaying(deviceKey);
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
  const position = total ? Math.min(targetMS, total) : targetMS;
  // 与拖动滑杆同一乐观口径：先落位、写确认前冻结轮询回填。
  const slider = $("#pb-seek");
  PB.seekPending++;
  if (slider && !slider.disabled) { slider.value = String(position); const el = $("#pb-elapsed"); if (el) el.textContent = fmtDur(position); }
  paintPlayerBar();
  try { await api("POST", `/nodes/${enc(target.id)}/seek`, { position_ms: position, device_key: key }); }
  catch (e) { toast(e.message, "err"); if (slider) slider.blur(); }
  finally { PB.seekPending = Math.max(0, PB.seekPending - 1); }
  await refreshPlayerBar();
}
async function hotkeyVolume(delta) {
  const key = PB.deviceKey; if (!key) return;
  const slider = $("#pb-volume"), p = S.play[key] || {};
  const current = slider ? Number(slider.value) : Number(p.volume == null ? 100 : p.volume);
  const next = clamp(current + delta, 0, 100);
  if (next === current) return;
  const target = requirePlaybackDevice(key); if (!target) return;
  const vol = slider && !slider.disabled ? slider : null;
  PB.volPending++;
  if (vol) { vol.value = String(next); const lab = $("#pb-volume-value"); if (lab) lab.textContent = appN(next); }
  paintPlayerBar();
  try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: next, device_key: key }); }
  catch (e) { toast(e.message, "err"); if (vol) vol.blur(); }
  finally { PB.volPending = Math.max(0, PB.volPending - 1); }
  await refreshPlayerBar();
}
async function hotkeyMute() {
  await volumeMuteToggle("pb");
}
// 双击音量图标静音/取消静音：与拖动走同一 POST /volume 通道，M 快捷键也收敛到这里。
// 静音前的音量记在设备键上（PB.mutePrev），恢复兜底 50 与快捷键历史口径一致；
// 位完美不再冻结滑杆：静音等于把音量拉到 0，本曲改走软件链（见服务端降级），徽标如实翻转；
// 只有确无在播设备（滑杆本就 disabled）时才拒绝。点击即乐观翻转滑杆，整钮琥珀色与按下态由 paintVolumeMutedState 统一回显。
async function volumeMuteToggle(prefix) {
  const key = prefix === "ply" ? PLY.deviceKey : PB.deviceKey;
  if (!key) return;
  const slider = $("#" + prefix + "-volume");
  const p = S.play[key] || {};
  if (PB.muteBusy) return;
  if (slider && slider.disabled) { toast(appT("volMuteIdle"), "warn"); return; }
  const current = Number(slider && slider.value !== "" ? slider.value : (p.volume == null ? 100 : p.volume));
  const target = requirePlaybackDevice(key); if (!target) return;
  const next = current > 0 ? 0 : (PB.mutePrev[key] || 50);
  if (current > 0) PB.mutePrev[key] = current;
  const wrap = $("#" + prefix + "-vol-wrap");
  PB.muteBusy = prefix;
  if (wrap) wrap.classList.add("busy");
  PB.volPending++;
  if (slider) { slider.value = String(next); const lab = $("#" + prefix + "-volume-value"); if (lab) lab.textContent = appN(next); }
  if (prefix === "ply" && $("#ply-body")) paintPlayerLive(); else paintPlayerBar();
  try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: next, device_key: key }); }
  catch (e) { toast(e.message, "err"); if (slider) slider.blur(); }
  finally {
    PB.muteBusy = "";
    if (wrap) wrap.classList.remove("busy");
    PB.volPending = Math.max(0, PB.volPending - 1);
  }
  await refreshPlayerBar();
}
function onVolumeButtonDoubleClick(e) {
  const btn = e.target && e.target.closest ? e.target.closest("#pb-vol-btn, #ply-vol-btn") : null;
  if (!btn) return;
  // 双击落在 <summary> 上会先展开再收起浮层，净效果是关闭，可接受；这里只补静音判定。
  if (btn.id === "ply-vol-btn") { volumeMuteToggle("ply"); return; }
  volumeMuteToggle("pb");
}
function openHotkeys() {
  const rows = [["Space", appT("hkPlayPause")], ["← / →", appT("hkPrevNext")], ["Ctrl + ← / →", appT("hkSeek")], ["↑ / ↓", appT("hkVolume")], ["M", appT("hkMute")], ["F", appT("hkFavorite")], ["/", appT("hkSearch")], ["Ctrl + K", appT("hkSearch")], ["?", appT("hkHelp")], ["Esc", appT("hkClose")]];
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
  await settlePlaying(deviceKey);
}
async function queueRemove(deviceKey, idx) {
  const q = S.nodeQueue[deviceKey];
  if (!q) { toast(appT("queueGoneToast"), "warn"); return; }
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  const ids = (q.tracks || []).map(t => t.track_id);
  if (idx < 0 || idx >= ids.length) { toast(appT("queueRowGoneToast"), "warn"); return; }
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
  if (typeof closeSleepPopovers === "function") closeSleepPopovers();
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  const prevQueue = S.nodeQueue[deviceKey];
  const prevPlay = S.play[deviceKey];
  const count = (((prevQueue && prevQueue.tracks) || [])).length;
  if (!count) { toast(appT("m878"), "warn"); return; }
  // 整表清空不再二次弹窗：常规入口已有 260ms 判定窗（第二下即确认），
  // 「清空全部」态与菜单项本就是明确意图，点下直接执行。
  // 乐观塌陷：PUT 在途时先让队列与播放态 visibly 归零，慢链路不再「点了没反应」；
  // 回执失败且 PUT 未成则整体回滚，轮询自会纠偏残留的半程状态。
  S.nodeQueue[deviceKey] = { ...(prevQueue || {}), tracks: [], position: 0 };
  S.play[deviceKey] = { ...(prevPlay || {}), playing: false, state: "idle" };
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey && $("#ply-body")) paintPlayerLive();
  let putOk = false;
  try {
    S.nodeQueue[deviceKey] = await api("PUT", `/nodes/${enc(target.id)}/queue`, { track_ids: [], position: 0, device_key: deviceKey });
    putOk = true;
    await api("POST", `/nodes/${enc(target.id)}/stop?device_key=${enc(deviceKey)}`);
    toast(appT("plyClearDone", { count: appN(count) }), "ok");
  } catch (e) {
    if (!putOk) { S.nodeQueue[deviceKey] = prevQueue; S.play[deviceKey] = prevPlay; }
    toast(e.message, "err");
  }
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
// 队列里是否还有光标之后的未播放尾段。按钮文案与点击语义都由它分档：有尾段时
// 「清空」保持单点清尾/双击整清的原样，尾段空了就直接显示「清空全部」。
function queueHasPending(deviceKey) {
  const q = S.nodeQueue[deviceKey];
  const ids = ((q && q.tracks) || []).map(t => t.track_id);
  return ids.length > 0 && queuePosition(q) < ids.length - 1;
}
// 「清空全部」态：队列非空且已无未播放尾段，此时按钮改名、点击语义一并升档。
// 空队列不算（它没有可清之物，点了只给空提示）。
function queueClearAllMode(deviceKey) {
  const q = S.nodeQueue[deviceKey];
  return (((q && q.tracks) || []).length) > 0 && !queueHasPending(deviceKey);
}
function plyClear(deviceKey, el) {
  if (!deviceKey) return;
  const repaint = () => { if (deviceKey === PB.deviceKey) paintPlayerBar(); if (deviceKey === PLY.deviceKey && $("#ply-body")) paintPlayerLive(); };
  const q = S.nodeQueue[deviceKey];
  if (!(((q && q.tracks) || []).length)) return queueClearPending(deviceKey, el);
  if (queueClearAllMode(deviceKey)) {
    // 「清空全部」态：没有未播放尾段可丢，再挂 260ms 判定窗只会让第一下点击落空，
    // 直接整表清空（含当前曲目）。
    clearTimeout(PLY_CLEAR_TIMER);
    PLY_CLEAR_PENDING = null;
    return busyAct(el, () => queueClear(deviceKey));
  }
  if (PLY_CLEAR_PENDING === deviceKey) {
    clearTimeout(PLY_CLEAR_TIMER);
    PLY_CLEAR_PENDING = null;
    repaint();
    // 判定窗的第二下就是确认信号，直接执行。
    return busyAct(el, () => queueClear(deviceKey));
  }
  clearTimeout(PLY_CLEAR_TIMER);
  PLY_CLEAR_PENDING = deviceKey;
  // 判定窗必须让用户看得见：第一下立刻把按钮点亮成确认态并重绘，第二下才算整表清空。
  repaint();
  PLY_CLEAR_TIMER = setTimeout(() => {
    PLY_CLEAR_PENDING = null;
    repaint();
    queueClearPending(deviceKey);
  }, PLY_CLEAR_DBL_MS);
}
async function queueClearPending(deviceKey) {
  if (typeof closeSleepPopovers === "function") closeSleepPopovers();
  const q = S.nodeQueue[deviceKey];
  const ids = ((q && q.tracks) || []).map(t => t.track_id);
  if (!ids.length) { toast(appT("m878"), "warn"); return; }
  const pos = queuePosition(q);
  if (pos >= ids.length - 1) { toast(appT("plyClearPendingEmpty"), "warn"); return; }
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  const tail = ids.length - (pos + 1);
  // 乐观塌陷同 queueClear：回执前先丢掉尾段，失败再整体恢复。
  const prevQueue = q;
  S.nodeQueue[deviceKey] = { ...(q || {}), tracks: (q.tracks || []).slice(0, pos + 1), position: pos };
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey && $("#ply-body")) paintPlayerLive();
  try {
    S.nodeQueue[deviceKey] = await api("PUT", `/nodes/${enc(target.id)}/queue`, { track_ids: ids.slice(0, pos + 1), position: pos, device_key: deviceKey });
    toast(appT("plyClearPendingDone", { count: appN(tail) }), "ok");
  } catch (e) { S.nodeQueue[deviceKey] = prevQueue; toast(e.message, "err"); }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await syncPlayUI();
}

/* ================= CATALOG ================= */
// The catalog is an admin surface that now lives under 播放设备, so the terminal workspace
// session decides what gets rendered: a read-only visitor sees the same inventory without
// buttons that can only fail.
function tcManage() { return typeof TC === "undefined" || TC.admin === true; }

/* ---- job drawer (stays eager: the overview strip and the terminal both open it) ---- */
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
    await repaintJob(id); if (typeof refreshTerminalCenter === "function") refreshTerminalCenter();
  } catch (e) { toast(e.message, "err"); }
}
async function jobRbComplete(id) {
  const ok = await confirmDlg({ title: appT("m567"), message: appT("m572"), okText: appT("m573"), danger: false });
  if (!ok) return;
  try {
    await api("POST", `/jobs/${enc(id)}/rollback-complete`, { recovered: true });
    toast(appT("m574"), "ok");
    await repaintJob(id); if (typeof refreshTerminalCenter === "function") refreshTerminalCenter();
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
      // One read answers both cards: /update/status carries the resolved policy, so the
      // settings pane never shows a checkbox that disagrees with the overview.
      if (status.follow) S.upd.follow = status.follow;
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
    // The policy row states the same answer the overview card does; the switch below is the
    // legacy half of it and stays in sync because the server derives it from the policy.
    (S.upd.follow ? kvRow(appT("m1058"), `${esc(followModeLabel(S.upd.follow.mode))} ${followBadge(S.upd.follow)}` +
      (S.upd.follow.soak_hours ? ` <span class="hint">${esc(appT("m1051", { count: appN(S.upd.follow.soak_hours) }))}</span>` : "")) : "") +
    `</div>`;
  h += `<label class="switch mb12"><input type="checkbox" id="upd-auto" data-change="upd-auto" ${st.auto_apply ? "checked" : ""} ${busy ? "disabled" : ""}><span class="track"></span><span class="sw-lbl">${appH("m637")}</span></label>`;
  // 主页跟随卡撤掉后，恢复动作跟着策略行走：卡住的发布仍要有人按重试，冻结的仍要能放行。
  const fv = S.upd.follow;
  const retryBtn = fv && (fv.reason === "blocked" || fv.reason === "frozen") ? `<button class="btn cyan sm" data-act="follow-retry">${icon("undo", 14)} ${appH("m1053")}</button>` : "";
  const freezeBtn = fv && fv.decided && fv.mode !== "pinned" ? (fv.frozen
    ? `<button class="btn ghost sm" data-act="follow-unfreeze">${icon("play", 14)} ${appH("m1055")}</button>`
    : `<button class="btn ghost sm" data-act="follow-freeze">${icon("pause", 14)} ${appH("m1054")}</button>`) : "";
  h += `<div class="btn-row">
    <button class="btn cyan sm" data-act="upd-check" ${busy ? "disabled" : ""}>${icon("refresh", 14)} ${appH("m640")}</button>
    <button class="btn primary sm" data-act="upd-apply" ${canApply ? "" : "disabled"}>${icon("arrowUp", 14)} ${st.available && !st.manual_from ? appH("m638") + esc(st.latest) : appH("m1045")}</button>
    <button class="btn ghost sm" data-act="follow-choose">${icon("sliders", 14)} ${appH(S.upd.follow && S.upd.follow.decided ? "m1052" : "m1051")}</button>${retryBtn}${freezeBtn}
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
/* ---- the one-time upgrade policy ----
   The card answers one question in plain words: what is this instance allowed to do on
   its own? The server resolves the answer into a machine-readable reason token rather
   than a sentence, so the copy below stays translatable and never echoes server-side
   Chinese into a second language. */
const FOLLOW_REASON = {
  get off() { return [appT("m1077"), "muted"]; },
  get undecided() { return [appT("m1071"), "gold"]; },
  get pinned() { return [appT("m1075"), "muted"]; },
  get frozen() { return [appT("m1074"), "warn"]; },
  get blocked() { return [appT("m1073"), "err"]; },
  get unchecked() { return [appT("m1076"), "muted"]; },
  get current() { return [appT("m1092"), "ok"]; },
  get notify() { return [appT("m619"), "info"]; },
  get soak() { return [appT("m1072"), "info"]; },
  get ready() { return [appT("m1078"), "ok"]; },
  // 地板版本让路态复用签名链已有的两枚词条（需手动升级/低于基线）。
  get manual() { return [appT("m1045"), "warn"]; }
};
const FOLLOW_MODE = {
  get auto() { return appT("m1060"); }, get notify() { return appT("m1062"); }, get pinned() { return appT("m1064"); }
};
// The waiting room is the product's promise: a release is watched before it is applied.
// Hours are the unit an operator reasons in, so the choices stay coarse on purpose.
const FOLLOW_SOAKS = [0, 6, 12, 24, 48, 72, 168];
function followBadge(v) {
  const x = FOLLOW_REASON[v && v.reason];
  return badge(x ? x[0] : String((v && v.reason) || appT("m1071")), x ? x[1] : "muted");
}
function followModeLabel(mode) { return FOLLOW_MODE[mode] || mode || "—"; }
function followModeHint(mode) {
  if (mode === "auto") return appT("m1061");
  if (mode === "pinned") return appT("m1065");
  return appT("m1063");
}
// Asked once per browser, not once per paint: an operator who closes the dialog to look
// around must not be interrupted again on the next tick; the settings upgrade card keeps
// the choice reachable after that.
const FOLLOW_ASK_KEY = "zephyr-follow-policy-asked";
function followAsk() {
  const v = S.upd.follow;
  if (!v || v.decided || !v.enabled) return;
  if (typeof localStorage === "undefined") return;
  try { if (localStorage.getItem(FOLLOW_ASK_KEY)) return; localStorage.setItem(FOLLOW_ASK_KEY, "1"); } catch (e) { return; }
  openFollowPolicy();
}
function followPolicyModalHtml(v) {
  const mode = (v && v.mode) || "notify";
  const soak = v && Number.isFinite(v.soak_hours) ? v.soak_hours : 24;
  const opt = (val, lbl) => `<option value="${val}" ${soak === val ? "selected" : ""}>${esc(lbl)}</option>`;
  const pick = (val, lbl) => `<option value="${val}" ${mode === val ? "selected" : ""}>${esc(lbl)}</option>`;
  return `<div class="field"><label>${appH("m1058")}</label>
      <select id="follow-mode" class="inp" data-change="follow-mode">${pick("auto", appT("m1060"))}${pick("notify", appT("m1062"))}${pick("pinned", appT("m1064"))}</select>
      <div class="f-hint" id="follow-desc">${esc(followModeHint(mode))}</div>
    </div>
    <div class="field mt12"><label>${appH("m1066")}</label>
      <select id="follow-soak" class="inp">${FOLLOW_SOAKS.map(h => opt(h, h ? appT("m1069", { count: appN(h) }) : appT("m1068"))).join("")}</select>
      <div class="f-hint">${appH("m1067")}</div>
    </div>
    <div class="banner info mt12">${icon("shield", 15)}<span>${appH("m1059")}</span></div>`;
}
function openFollowPolicy() {
  openModal(icon("sliders", 16) + " " + appH("m1058"), followPolicyModalHtml(S.upd.follow),
    `<div class="btn-row"><button class="btn ghost sm" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary sm" data-act="follow-save">${appH("m1070")}</button></div>`,
    { narrow: true });
}
function followModeChanged(el) {
  const d = $("#follow-desc"); if (d) d.textContent = followModeHint(el.value);
}
async function followSave() {
  const body = { mode: val("follow-mode") || "notify", soak_hours: Number(val("follow-soak")) };
  const btn = $('[data-act="follow-save"]');
  if (btn) btn.disabled = true;
  try {
    const v = await api("POST", "/update/follow", body);
    S.upd.follow = v;
    toast(appT("m1086"), "ok");
    closeModal();
    if (typeof paintUpdateServer === "function") paintUpdateServer();
    // The answer decides whether the server is about to reboot, so the status read behind
    // both cards has to be taken again rather than left showing the old mirror.
    refreshUpdate().catch(() => {});
  } catch (e) {
    toast(e.message, "err");
    if (btn) btn.disabled = false;
  }
}
async function followFreeze(want) {
  try {
    const v = await api("POST", "/update/follow/freeze", { frozen: want });
    S.upd.follow = v;
    toast(want ? appT("m1088") : appT("m1089"), want ? "warn" : "ok");
  } catch (e) { toast(e.message, "err"); }
  if (typeof paintUpdateServer === "function") paintUpdateServer();
}
async function followRetry() {
  const btn = $('[data-act="follow-retry"]');
  if (btn) { btn.disabled = true; btn.innerHTML = `<span class="spin">${icon("undo", 12)}</span> ${appH("m1053")}`; }
  try {
    const r = await api("POST", "/update/follow/retry");
    if (r && r.follow) S.upd.follow = r.follow;
    const n = r && Number(r.retried_nodes) || 0;
    // A failed attempt is still an answer: the settings card repaints with the policy and
    // the server explains what stopped it.
    if (r && r.error) toast(I18n.detail(String(r.error), "app.m628"), "warn");
    else toast(n ? appT("m1087", { count: appN(n) }) : appT("m1086"), "ok");
  } catch (e) { toast(e.message, "err"); }
  finally { refreshUpdate().catch(() => {}); }
}

/* 阶段 D2c: shellKeys/refreshKeys moved into the lazy admin bundle, but the node
   authorization action is reachable from the terminal tiles and the add-node wizard,
   so it stays eager and probes the keys refresher before calling it. */
async function nodeAuth(id, revoke) {
  try {
    await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`);
    toast(revoke ? appT("m363") : appT("m712"), "ok");
    if (S.view === "keys" && typeof refreshKeys === "function") await refreshKeys();
    else await refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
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
// 阶段 island-library 切块：这几个绘制/刷新入口会从轮询、同步与岛补画等多种来路被叫到，
// 引擎未位一律静默跳过——切屏门控在岛落地后整壳重画，没什么可补的。
async function refreshLibrary() { if (typeof refreshLibraryBrowser === "function") await refreshLibraryBrowser(); }
async function refreshLibraryLive() {
  if (S.libTab === "playlists" && typeof refreshLibraryBrowser === "function") await refreshLibraryBrowser();
  syncViewURL(); // P2-2 写侧兜底：岛内换页签不经主干，3s 拍把 tab 参数追平
}
function paintLibTabs() { if (typeof paintLibraryBrowserHeader === "function") paintLibraryBrowserHeader(); }
function paintLibTab() { if (typeof paintLibraryBrowserItems === "function") paintLibraryBrowserItems(); }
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
  // 阶段 island-library 切块：专辑页直接在曲库视图里铺，函数体裸用 LB/lbState，
  // 引擎未位先等岛再从顶部重入（同步路径时序与切块前逐拍一致）。
  if (typeof lbState !== "function") return libraryGated(() => openAlbumPage(artist, album));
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
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); S.libTab = "albums";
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
  // 理由排在末位：没有 reason 的行（不含电台的队列、歌单页）与原样逐字节一致。
  return `<span class="q-sub txt-faint">${esc([t.artist, t.album].filter(Boolean).join(" · ") || "—")}${t.duration_ms ? " · " + fmtDur(t.duration_ms) : ""}${extra || ""}${radioReasonSuffix(t.reason)}</span>`;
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
    if (re) openPlayerLazy(re);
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
  // 阶段 island-library 切块：同 openAlbumPage，歌单页体裸用 LB/lbState，先等岛再重入。
  if (typeof lbState !== "function") return libraryGated(() => openPlaylistPage(id));
  if (!id) return;
  const here = navLocation();
  const drilled = playlistPageActive();
  if (!drilled) navPushPage(here);
  PLD.id = id; PLD.detail = null; PLD.origin = drilled ? PLD.origin : here;
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); S.libTab = "playlists";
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
  const items = ((PLD.detail && PLD.detail.items) || []).slice();
  const ids = items.map(t => t.track_id);
  if (i < 0 || i >= ids.length) return;
  const [gone] = ids.splice(i, 1);
  // 删条目是可撤销的小动作：乐观摘行、回执给撤销按钮，不拦确认框。
  PLD.detail = { ...PLD.detail, items: items.filter((_, j) => j !== i) };
  playlistPageRepaint();
  return (async () => {
    try {
      PLD.detail = await api("PUT", `/playlists/${enc(PLD.id)}/items`, { track_ids: ids });
      playlistPageRepaint();
      await syncPlaylists();
      toast(appT("plItemRemoved"), "ok", {
        undo: () => {
          const back = ids.slice(); back.splice(i, 0, gone);
          return plSaveItems(back).then(() => toast(appT("plItemRestored"), "ok"));
        }, undoText: appT("m060")
      });
    } catch (e) {
      PLD.detail = { ...PLD.detail, items };
      playlistPageRepaint();
      toast(e.message, "err");
    }
  })();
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
  if (transitOp(key)) return;
  transitSet(key, "stop"); paintTransit(key);
  try { await api("POST", `/nodes/${enc(id)}/stop?device_key=${enc(key)}`); toast(appT("m863"), "ok"); }
  catch (e) { toast(e.message, "err"); }
  finally { transitClear(key, "stop"); }
  await syncPlayUI();
}
async function playPause(deviceKey) {
  const target = requirePlaybackDevice(deviceKey); if (!target) { guidePlaybackDevice("play"); return; }
  if (transitOp(deviceKey)) return;
  const p = S.play[deviceKey] || {};
  const begin = op => { transitSet(deviceKey, op); paintTransit(deviceKey); };
  let settled = "";
  try {
    if (p.playing) {
      begin("pause");
      const r = await api("POST", `/nodes/${enc(target.id)}/pause?device_key=${enc(deviceKey)}`);
      settled = r && (r.state === "playing" || r.state === "paused") ? r.state : "paused";
      toast(appT("m181"), "ok");
    } else if (p.state === "paused") {
      begin("resume");
      const r = await api("POST", `/nodes/${enc(target.id)}/resume?device_key=${enc(deviceKey)}`);
      settled = r && (r.state === "playing" || r.state === "paused") ? r.state : "playing";
      toast(appT("m159"), "ok");
    } else {
      const q = S.nodeQueue[deviceKey], tracks = (q && q.tracks) || [];
      if (!p.connected || !tracks.length) return;
      begin("start");
      const pos = Math.max(0, Math.min(Number(q.position) || 0, tracks.length - 1));
      await api("POST", `/nodes/${enc(target.id)}/queue/jump?device_key=${enc(deviceKey)}`, { index: pos });
      toast(appT("m819"), "ok");
    }
  } catch (e) { toast(e.message, "err"); }
  if (!settled) { transitClear(deviceKey); await syncPlayUI(); await settlePlaying(deviceKey); return; }
  /* 传输写的 POST 本就带回服务端落定态，就地写回让图标即刻交回真值；成功路径把在途覆写
     延到新鲜回读落地再撤——合流入旧轮拿的是写前读数，早撤覆写会让图标回跳一拍才由
     补刷或下一轮询翻回来。失败与起播路径维持旧收尾，起播态仍由 settlePlaying 确认。 */
  const cur = S.play[deviceKey];
  if (cur) S.play[deviceKey] = { ...cur, state: settled, playing: settled === "playing" };
  paintTransit(deviceKey);
  await syncPlayUI(true);
  transitClear(deviceKey);
  paintTransit(deviceKey);
  await settlePlaying(deviceKey);
}
async function syncPlayUI(fresh) {
  // 传输写后的回读要先等在途那轮收尾、再起新的一轮：合流进旧轮拿到的是写前快照，
  // 图标要等补刷或下一拍才翻对，看起来就是"按了没反应"。
  if (fresh && PB.busy) await PB.busy.catch(() => null);
  await refreshPlayerBar();
  if (PLY.deviceKey && $("#ply-body")) paintPlayerLive();
}
/* 传输写后的补刷轮：服务端安装步只同步置到 Ready，SETUP 回执跑在异步尾巴上，
   紧跟的那轮 /play 往往还看不到 Playing；播放态轮询一拍 1 秒，起播图标会被拖慢近一整拍。
   这里在"确认还没播上"时短间隔补两轮（约 1 秒封顶），拿到 Playing/paused 等终态即收手。 */
async function settlePlaying(deviceKey) {
  for (const ms of [350, 650]) {
    const p = S.play[deviceKey];
    if (!p || !p.connected || p.playing || p.state === "paused" || p.state === "idle") return;
    await new Promise(r => setTimeout(r, ms));
    await refreshPlayerBar().catch(() => null);
  }
}
async function queueAfter(deviceKey) {
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  // 队列回读与播放态回读互不依赖，并行发出省一个来回；谁先回来谁先刷，
  // 两轮绘制各自的守卫都在 refreshPlayerBar/paint 内部，收敛顺序不受影响。
  const play = refreshPlayerBar();
  try { S.nodeQueue[deviceKey] = await api("GET", `/nodes/${enc(target.id)}/queue?device_key=${enc(deviceKey)}`); } catch (e) { /* keep last */ }
  if (deviceKey === PB.deviceKey) paintPlayerBar();
  if (deviceKey === PLY.deviceKey) paintPlayerLive();
  await play;
}

/* ================= PLAYER CONSOLE ================= */
// 阶段 D2c 子轮一：加轨分页窗口（ADD_PAGE_SIZE 与其说明注释）随 plyAddLoad 迁入
// frontend/packages/control/player.js。const PLY 与 newAddWindow 留在主干：PLY 被频谱
// 宿主段、EQ 面板簇与 ACT/CHG 的 pb 系键共享（设备事件流守卫），newAddWindow 在 PLY
// 初始化时顶层求值；岛侧按自由标识符引用（classic 顶层 const 是全局词法绑定）。
function newAddWindow() { return { items: [], total: 0, loaded: false, busy: false, error: false, q: "", seq: 0 }; }
const PLY = { deviceKey: "", nodeId: "", dragging: false, volDrag: false, seekPending: 0, volPending: 0, addOpen: false, addTab: "tracks", addBusy: false, addSel: new Set(), addWin: newAddWindow(), addTimer: 0, handoffOpen: false, handoffBusy: false, eqOpen: false, eq: null, eqSaveTimer: 0, eqBusy: false, eqRaf: 0, qFull: false, qRange: { from: 0, to: 0 }, qRowH: 0, qCur: "", qData: null, qRaf: 0, qHtml: "", fx: null };
/* 阶段 C (方案 §4.4)：播放器背景板的滚动瀑布引擎（由终端实时频谱驱动）住在
 * frontend/packages/core/spectrum.js。下面的别名是控制台对外的稳定表面——播放屏、
 * experience.js 与各 harness 仍旧调老名字，重绑 plyFxStart 也照样经此到达 openPlayer。
 *
 * 阶段 D2c 子轮二（方案 §5/§7）：引擎不再以 /spectrum.js 经典资产出屏，改由
 * /dist/islands.js 岛包携带（frontend/shells/web/islands.js 里那条纯副作用 import）。
 * 岛模块在全部 classic 脚本之后、DOMContentLoaded 的 boot 之前求值，因此本段不能再用
 * 「求值即绑定」的顶层 const——那会在引擎就位之前就去读 SpectrumFx，直接 ReferenceError。
 * 惰性化口径（符号名一个不动）：
 *  - 别名改成顶层 let 声明。classic 脚本的顶层 let 仍是全局词法绑定，experience.js 与
 *    各 harness 按 XP_BACKDROP / PLY_FX_* 自由标识符读取的口径不变，TDZ 也在本脚本求值
 *    结束时关闭，岛侧调 bind 时已可安全赋值；
 *  - SpectrumFx.init 的宿主注入与全部别名赋值收拢进 plyFxHostBind()，由岛侧在引擎
 *    import 之后显式调用。不变量照旧：实例只经 get/set 闭包挂在 PLY.fx 槽上，换主题走
 *    retheme 重建全部色面而瀑布历史条带存活；下面 29 个 plyFx* 转发器本来就是延迟求值
 *    （调用时才解析 SpectrumFx），不必动。
 *  - 段尾那行 typeof 兜底只为 vm harness 服务：假 DOM 里没有岛模块执行，脚本仍旧按
 *    index.html 的顺序先吃引擎再吃 app.js，所以这里补一次同样的握手；浏览器里此刻引擎
 *    尚未定义，该行恒为空转。bind 本身幂等，两侧都调到也不会多建一次实例。
 */
let PLY_FX_FRAME_MS, PLY_FX_POLL_MS, PLY_FX_BANDS, PLY_FX_TWEEN_MS, PLY_FX_TAU_UP, PLY_FX_TAU_DOWN,
    PLY_FX_GAMMA, PLY_FX_STRIP_COLS, PLY_FX_STRIP_ROWS, PLY_FX_LUT, PLY_FX_BAND_TOP, PLY_FX_BAND_H,
    PLY_FX_FADE_X, PLY_FX_STYLES, PLY_FX_STYLE_DEFAULT, PLY_FX_STYLE_KEY, XP_BACKDROP,
    PLY_FX_BAR_PITCH, PLY_FX_BAR_DUTY, PLY_FX_BAR_BASE, PLY_FX_BAR_SPAN, PLY_FX_BAR_MIN, PLY_FX_BAR_MAX,
    PLY_FX_CURVE_POINTS, PLY_FX_CURVE_BASE, PLY_FX_CURVE_SPAN, PLY_FX_CURVE_MIRROR, PLY_FX_CURVE_GLOW;
function plyFxHostBind() {
  SpectrumFx.init({
    get: () => PLY.fx,
    set: fx => { PLY.fx = fx; },
    stopPoll: key => stopPoll(key),
    q: sel => $(sel)
  });
  PLY_FX_FRAME_MS = SpectrumFx.PLY_FX_FRAME_MS;
  PLY_FX_POLL_MS = SpectrumFx.PLY_FX_POLL_MS;
  PLY_FX_BANDS = SpectrumFx.PLY_FX_BANDS;
  PLY_FX_TWEEN_MS = SpectrumFx.PLY_FX_TWEEN_MS;
  PLY_FX_TAU_UP = SpectrumFx.PLY_FX_TAU_UP;
  PLY_FX_TAU_DOWN = SpectrumFx.PLY_FX_TAU_DOWN;
  PLY_FX_GAMMA = SpectrumFx.PLY_FX_GAMMA;
  PLY_FX_STRIP_COLS = SpectrumFx.PLY_FX_STRIP_COLS;
  PLY_FX_STRIP_ROWS = SpectrumFx.PLY_FX_STRIP_ROWS;
  PLY_FX_LUT = SpectrumFx.PLY_FX_LUT;
  PLY_FX_BAND_TOP = SpectrumFx.PLY_FX_BAND_TOP;
  PLY_FX_BAND_H = SpectrumFx.PLY_FX_BAND_H;
  PLY_FX_FADE_X = SpectrumFx.PLY_FX_FADE_X;
  PLY_FX_STYLES = SpectrumFx.PLY_FX_STYLES;
  PLY_FX_STYLE_DEFAULT = SpectrumFx.PLY_FX_STYLE_DEFAULT;
  PLY_FX_STYLE_KEY = SpectrumFx.PLY_FX_STYLE_KEY;
  // The backdrop card's copy ships with the engine (experience.js reads this global).
  XP_BACKDROP = SpectrumFx.XP_BACKDROP;
  PLY_FX_BAR_PITCH = SpectrumFx.PLY_FX_BAR_PITCH;
  PLY_FX_BAR_DUTY = SpectrumFx.PLY_FX_BAR_DUTY;
  PLY_FX_BAR_BASE = SpectrumFx.PLY_FX_BAR_BASE;
  PLY_FX_BAR_SPAN = SpectrumFx.PLY_FX_BAR_SPAN;
  PLY_FX_BAR_MIN = SpectrumFx.PLY_FX_BAR_MIN;
  PLY_FX_BAR_MAX = SpectrumFx.PLY_FX_BAR_MAX;
  PLY_FX_CURVE_POINTS = SpectrumFx.PLY_FX_CURVE_POINTS;
  PLY_FX_CURVE_BASE = SpectrumFx.PLY_FX_CURVE_BASE;
  PLY_FX_CURVE_SPAN = SpectrumFx.PLY_FX_CURVE_SPAN;
  PLY_FX_CURVE_MIRROR = SpectrumFx.PLY_FX_CURVE_MIRROR;
  PLY_FX_CURVE_GLOW = SpectrumFx.PLY_FX_CURVE_GLOW;
}
// vm harness 的兜底握手（浏览器里引擎尚未就位，此行空转），口径见上方注释块。
if (typeof SpectrumFx !== "undefined") plyFxHostBind();
function plyFxStyle() { return SpectrumFx.plyFxStyle(); }
function plyFxSetStyle(style) { return SpectrumFx.plyFxSetStyle(style); }
function plyFxApplyStyle(fx, style) { return SpectrumFx.plyFxApplyStyle(fx, style); }
function plyFxNeutralBands(count) { return SpectrumFx.plyFxNeutralBands(count); }
function plyFxParseBands(data) { return SpectrumFx.plyFxParseBands(data); }
function plyFxBandAt(bands, f) { return SpectrumFx.plyFxBandAt(bands, f); }
function plyFxColumn(fx, bands) { return SpectrumFx.plyFxColumn(fx, bands); }
function plyFxScrollStrip(fx) { return SpectrumFx.plyFxScrollStrip(fx); }
function plyFxAppendColumn(fx) { return SpectrumFx.plyFxAppendColumn(fx); }
function plyFxRepaintHead(fx) { return SpectrumFx.plyFxRepaintHead(fx); }
function plyFxResetStrip(fx) { return SpectrumFx.plyFxResetStrip(fx); }
function plyFxClearSpectrum(fx) { return SpectrumFx.plyFxClearSpectrum(fx); }
function plyFxApplySpectrum(fx, data) { return SpectrumFx.plyFxApplySpectrum(fx, data); }
function plyFxMarkIdle(fx, paused) { return SpectrumFx.plyFxMarkIdle(fx, paused); }
function plyFxRgba(color, alpha) { return SpectrumFx.plyFxRgba(color, alpha); }
function plyFxPalette(cv) { return SpectrumFx.plyFxPalette(cv); }
function plyFxRgb(color) { return SpectrumFx.plyFxRgb(color); }
function plyFxColorLut(p) { return SpectrumFx.plyFxColorLut(p); }
function plyFxStrip() { return SpectrumFx.plyFxStrip(); }
function plyFxBuild(fx) { return SpectrumFx.plyFxBuild(fx); }
function plyFxDrawBars(fx) { return SpectrumFx.plyFxDrawBars(fx); }
function plyFxCurvePath(fx, w, base, span, mirror) { return SpectrumFx.plyFxCurvePath(fx, w, base, span, mirror); }
function plyFxDrawCurve(fx) { return SpectrumFx.plyFxDrawCurve(fx); }
function plyFxDraw(fx, t) { return SpectrumFx.plyFxDraw(fx, t); }
function plyFxResize(fx) { return SpectrumFx.plyFxResize(fx); }
function plyFxPause(fx) { return SpectrumFx.plyFxPause(fx); }
function plyFxPlay(fx) { return SpectrumFx.plyFxPlay(fx); }
function plyFxStop() { return SpectrumFx.plyFxStop(); }
function plyFxStart(target) { return SpectrumFx.plyFxStart(target); }
// 阶段 D2c 子轮一：openPlayer 与 playerShell 已迁入 frontend/packages/control/player.js
//（屏幕簇开屏段）。阶段 D2c 子轮二：频谱宿主接线 plyFxPollStart / refreshPlayerSpectrum
// 也跟着开屏段迁进同一个岛文件（openPlayer 是唯一的调用点）；本段只剩主干这一份稳定
// 表面——plyFxHostBind()（SpectrumFx.init 注入 + PLY_FX_* 别名）与 29 个 plyFx* 转发器，
// 引擎正文随 /dist/islands.js 携带。EQ 面板簇仍留主干，岛侧对 plyFxStart/plyFxStop/
// loadPlayerEQ/paintEqToggle 的调用按自由标识符解析回这些函数声明。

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
// 移动端原生 range 拖动期间只发 input、松手才发 change：这里即时改值并刷标签，
// 曲线用 rAF 合并重画；保存仍由 change 走 eqSetBand 兜底，桌面拖动行为不变。
function eqCurveSoon() {
  if (typeof requestAnimationFrame !== "function") { paintEqCurve(); return; }
  if (PLY.eqRaf) return;
  PLY.eqRaf = requestAnimationFrame(() => { PLY.eqRaf = 0; paintEqCurve(); });
}
function eqLiveRange(t, apply) {
  if (!PLY.eq || !eqCanManage()) return;
  apply(Number(t.value));
  eqSyncPresetCards();
  eqCurveSoon();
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
    <button class="btn xs ghost" data-act="ply-eq-reset"${lock}>${appH("eqReset")}</button>
    <button type="button" class="icon-btn ply-eq-close" data-act="ply-eq-close" aria-label="${appH("m040")}">${icon("x", 16)}</button></div>
    ${eq.bypass ? `<div class="banner warn mt8">${appH("eqBypass")}</div>` : ""}
    ${eq.dlna ? `<div class="banner warn mt8">${appH("eqDlnaNote")}</div>` : ""}
    ${manage ? "" : `<div class="banner warn mt8">${appH("eqReadOnly")}</div>`}
    <div class="eq-row">
      <label class="field"><span>${appH("eqMode")}</span><select class="inp" data-change="ply-eq-mode" aria-label="${appH("eqMode")}"${lock}><option value="graphic" ${!peq ? "selected" : ""}>${appH("eqGraphic")}</option><option value="peq" ${peq ? "selected" : ""}>${appH("eqPeq")}</option></select></label>
      <label class="field eq-preamp"><span>${appH("eqPreamp")} <span id="ply-eq-preamp-val" class="mono">${appFixed(cfg.preamp, 1)}</span> dB</span><input type="range" min="-12" max="6" step="0.5" value="${cfg.preamp}" data-change="ply-eq-preamp" aria-label="${appH("eqPreamp")}"${lock}></label>
    </div>
    ${peq ? `${eqCurveHtml()}<details class="peq-form"><summary aria-expanded="false">${appH("eqPeqForm")}</summary><div class="peq-list">${peqRows || `<div class="f-hint">${appH("eqPeqEmpty")}</div>`}</div><button class="btn xs ghost mt8" data-act="ply-peq-add"${lock}>${icon("plus", 12)} ${appH("eqPeqAdd")}</button></details>` : `${eqCurveHtml()}<div class="eq-bands">${bands}</div>`}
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
async function savePlayerEQ(prevEnabled) {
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
  } catch (e) {
    // strict 直播会话会拒绝开/关 EQ 且服务端不落库：开关路径由调用方传改动前的布尔，
    // 失败先回滚再弹错，免得复选框停在"已开"与库里不一致；频点/预放编辑不传此参，
    // 失败只弹错、不动开关。
    if (typeof prevEnabled === "boolean") eq.cfg.enabled = prevEnabled;
    if (PLY.eq === eq) { paintEqToggle(); paintBarEq(PB.deviceKey); }
    toast(e.message, "err");
  }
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
// 阶段 D2c 子轮一：播放屏私有小工具（plyTag/plyDrill/fmtKHz/plyAudioSpec/ratePairTip/
// underrunTip/bufferMeterHtml）与 paintPlayerLive、SLEEP_LABELS/sleepRemain 已迁入
// frontend/packages/control/player.js，经尾部 Object.assign(globalThis, …) 发布，
// 主干的 syncPlayUI/queueAfter/pb-mode-set/appLanguageChanged 按老名字继续调用。
// 阶段 D2c 子轮一：以下 .pop 浮层定位与外点关闭监听留在主干——播放条（pb-mode/
// pb-sleep/音量与设备浮层）与控制台共用，不属于任何一块屏幕簇的私有依赖。
// One popover per surface (player bar "pb", console "ply"), rendered like the
// play-mode menu so both open upward and close on outside interaction. The
// menu escapes clipping containers (player bar scroll row, console modal) by
// switching to fixed positioning when opened.
document.addEventListener("toggle", e => {
  const d = e.target;
  if (!d || d.tagName !== "DETAILS") return;
  // 原生 details 不向辅助技术暴露开合态，摘要钮统一同步 aria-expanded。
  const head = Array.from(d.children || []).find(el => el.tagName === "SUMMARY");
  if (head) head.setAttribute("aria-expanded", d.open ? "true" : "false");
  if (!d.classList || !d.classList.contains("pop")) return;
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
// 阶段 D2c 子轮一：sleepPopoverHtml/paintSleepPopover/closeSleepPopovers/sleepSet/
// sleepCancel（连同 SLEEP_LABELS/sleepRemain，见 paintPlayerLive 之后）已迁入
// frontend/packages/control/player.js，尾部发布回 globalThis——播放条（pb 前缀）与
// 控制台共用这套浮层，主干调用点在 1625/1780 与 ACT 留守键，行为不变。
function queuePosition(q) {
  const tracks = (q && q.tracks) || [];
  if (!tracks.length) return 0;
  const pos = Number(q && q.position);
  return Number.isInteger(pos) ? Math.max(0, Math.min(tracks.length - 1, pos)) : 0;
}
// 阶段 D2c 子轮一：queueReorderStart/playerQueueList/虚拟窗口绘制（Q_BUFFER、
// queueRowHeight、setQueueHTML、playerQueueDuration、paintQueueViewport）与点按跳播
// 簇（QD_TAP_*、queueRowJump、onQueueRowTap、onQueueDoubleClick）已迁入
// frontend/packages/control/player.js；queuePosition 被上方 queueClearPending 复用，留在主干。
/* ---- queue row drag reorder ---- */
// 阶段 D2c 子轮一：Q_HOLD_MS 等拖排调参常量随引擎迁入 frontend/packages/control/player.js；
// QD 状态对象留在主干（见下方注释），岛侧发布回 globalThis 供既有 harness 按老名字读写。
const QD = { armed: false, on: false, pointer: 0, idx: -1, at: 0, count: 0, start: 0, y: 0, anchor: 0, pitch: 0,
  touch: false, timer: 0, host: null, until: 0, ghost: null, raf: 0 };
// 阶段 D2c 子轮一：队列拖排引擎（queueDragOrder/queueDragView/queueFlip/queueIndexes/
// queueRemember/queueFlipRestore/queueGhost/queueLift/queueDragPaint/queueDragRelease/
// queueDragStart/queueDragHold/queueDragRow/onQueuePointerDown/queueDragEdge/
// onQueuePointerMove/onQueuePointerUp/onQueuePointerCancel/queueSingleMove/queueDragCommit）
// 已迁入 frontend/packages/control/player.js。const QD 留在上面主干声明：范围外的设备
// 事件流队列写回守卫直接读 QD.on/QD.until（app.js 的 selectPlayerBar 单飞段），岛侧按
// 自由标识符引用同一对象——行为等价优先，宁可收缩也不把调度层状态搬进岛包。

// 阶段 D2c 子轮一：交接面板簇（plyHandoffTargets/plyHandoffToggle/paintPlayerHandoff/
// plyHandoffPick/plyHandoffGo）已迁入 frontend/packages/control/player.js。

// 阶段 D2c 子轮一：加轨面板簇（paintPlayerAddToggle/plyAddToggle/plyAddTab/
// paintPlayerAddPanel/plyAddLoad/plyAddCnt/loadAddPlaylists/invalidateTrackWindows/
// paintPlayerAddList/paintPlayerAddPlaylists/plyAddTracks/plyAddGo/plyAddPlaylist/
// plyQueueFullToggle/plySaveQueue）已迁入 frontend/packages/control/player.js；
// push picker（openPushPicker）属后续子轮，仍留在上方的曲库/播放列表段。

/* ================= ACTION MAP ================= */
const ACT = {
  "nav": ds => setView(ds.view),
  // 阶段 D2c: the bell sits in the eager header, so the alerts drawer has to pull the
  // admin bundle in first. The direct call when the cluster is already on the page keeps
  // the click synchronous — and lets the vm harnesses, which evaluate admin-views.js
  // without the loader, reach the same handler.
  "bell": () => { if (typeof openAlerts === "function") openAlerts(); else lazyBundle("admin").then(() => openAlerts()).catch(e => toast(e.message, "err")); },
  "refresh-view": () => {
    if (S.view === "devices") { invalidateDeviceInventory(); return refreshDeviceInventory(); }
    return S.view === "overview" ? Promise.all([refreshOverview(), refreshListening(true)]) : refreshFor(S.view);
  },
  // D2b: retry a failed lazy bundle by repainting the current view under a fresh
  // token, so the earlier (rejected) callback can never race the new attempt.
  "lazy-retry": () => { viewToken++; paintViewShell(S.view, viewToken); },
  // 阶段 D2c: the wizard is in the terminal bundle; setView already opens the same
  // bundle for the view, so this only waits for it before the modal fires (and calls
  // straight through when the cluster is already on the page).
  "goto-add-node": () => { setView("nodes"); if (typeof openWizard === "function") openWizard(); else lazyBundle("terminal").then(() => openWizard()).catch(() => {}); },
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
  "node-auth": (ds, el) => busyAct(el, () => nodeAuth(ds.id, false)),
  "node-revoke": (ds, el) => busyAct(el, () => nodeAuth(ds.id, true)),
  "nd-filter": ds => { S.nodeFilter = ds.f; paintNodes(); },
  "nd-sort": ds => { const k = ds.key; if (S.nodeSort.key === k) S.nodeSort.dir *= -1; else { S.nodeSort.key = k; S.nodeSort.dir = 1; } paintNodeTable(); },
  "nd-clear-sel": () => { S.sel.clear(); paintNodes(); },
  "bulk-auth": (ds, el) => busyAct(el, () => bulkAuth(false)),
  "bulk-revoke": (ds, el) => busyAct(el, () => bulkAuth(true)),
  "bulk-delete": () => bulkDelete(),
  "wz-open": () => { if (typeof openWizard === "function") openWizard(); else lazyBundle("terminal").then(() => openWizard()).catch(() => {}); },
  "wz-back": () => {
    stopPoll("wz:job"); stopPoll("wz:token"); stopPoll("wz:cd");
    WZ.jobId = ""; WZ.job = null; WZ.sshInfo = null; WZ.sshCred = null;
    WZ.step = 1; renderWizard();
  },
  "wz-reissue": () => wzReissue(),
  "wz-ssh-probe": () => wzSshProbe(),
  "wz-ssh-reset": () => { wzSync(); WZ.sshInfo = null; WZ.sshCred = null; renderWizard(); },
  "wz-ssh-install": () => wzSshInstall(),
  "wz-ssh-retry": () => wzSshRetry(),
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
  "follow-choose": () => openFollowPolicy(),
  "follow-save": () => followSave(),
  "follow-freeze": () => followFreeze(true),
  "follow-unfreeze": () => followFreeze(false),
  "follow-retry": () => followRetry(),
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
  "audit-drawer": () => { if (typeof openAuditDrawer === "function") openAuditDrawer(); else lazyBundle("admin").then(() => openAuditDrawer()).catch(e => toast(e.message, "err")); },
  "alert-scan": () => alertScan(),
  "alert-ack-all": () => alertAckAll(),
  "alert-filter": ds => { S.alertFilter = ds.f; paintAlerts(); },
  "alert-ack": ds => alertAct(ds.id, "ack"),
  "alert-resolve": ds => alertAct(ds.id, "resolve"),
  "lib-add-submit": () => submitMountAdd(),
  "lib-refresh": () => libRefresh(),
  "lib-mount": ds => libMountAct(ds.id, "mount"),
  "lib-unmount": ds => libMountAct(ds.id, "unmount"),
  "scan-banner-toggle": ds => {
    if (scanBannerOpen.has(ds.id)) scanBannerOpen.delete(ds.id); else scanBannerOpen.add(ds.id);
    paintScanBanner(scanBannerLast);
  },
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
  "ov-recent-tab": ds => { OV.recentTab = ovRecentTab(ds.tab); OV.recentMore = false; OV.addedMore = false; HIST.open = false; paintOvRecent(); },
  "ov-radio-toggle": (ds, el) => busyAct(el, () => radioToggle(ds.id || PB.deviceKey)),
  "ov-radio-draft": (ds, el) => busyAct(el, () => radioDraftBatch(ds.id || PB.deviceKey)),
  "ov-radio-reshuffle": (ds, el) => busyAct(el, () => radioDraftBatch(ds.id || PB.deviceKey)),
  "ov-radio-commit": (ds, el) => busyAct(el, () => radioCommitDraft(ds.id || PB.deviceKey)),
  "ov-radio-queue": (ds, el) => busyAct(el, () => ovRadioOpenQueue(ds.id || PB.deviceKey)),
  // 切粒度：档位记在本地，旧勾选随旧批作废，新批立刻代排一次——不然专辑档里还晾着曲目档的清单。
  "ov-radio-unit": (ds, el) => {
    const unit = ds.unit === "album" ? "album" : "track";
    if (radioUnit() === unit) return;
    radioUnitSet(unit);
    RADIOUI.sel.clear();
    document.querySelectorAll("#ov-radio .ov-radio-unit [data-unit]").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.unit === unit)));
    return busyAct(el, () => radioDraftBatch(ds.id || PB.deviceKey));
  },
  "ov-radio-push-sel": (ds, el) => busyAct(el, () => radioPushSelected(ds.id || PB.deviceKey)),
  "ov-resume": () => ovResumePlay(),
  "ov-history-open": () => { HIST.open = true; HIST.sel.clear(); histLoad(true); },
  "ov-hist-back": () => { HIST.open = false; HIST.sel.clear(); paintOvRecent(); },
  "ov-hist-more": () => histLoad(false),
  "ov-hist-retry": () => histLoad(true),
  "ov-hist-pin": ds => histPin(ds.track),
  "ov-hist-hide": ds => histHide(ds.id),
  "ov-hist-pl": ds => { if (ds.track && histUsableIDs().includes(ds.track)) openPlPicker([ds.track]); },
  "ov-hist-push": ds => histPushRow(ds.track),
  "ov-hist-sel-toggle": () => {
    const usable = histUsableIDs();
    if (albumSelToggle(usable.length, histSelectedIDs().length).all) HIST.sel.clear();
    else usable.forEach(id => HIST.sel.add(id));
    paintHistSel();
  },
  "ov-hist-sel-invert": () => { histUsableIDs().forEach(id => { if (HIST.sel.has(id)) HIST.sel.delete(id); else HIST.sel.add(id); }); paintHistSel(); },
  "ov-hist-sel-pl": () => { const ids = histSelectedIDs(); if (ids.length) openPlPicker(ids); },
  "ov-hist-sel-push": () => { const ids = histSelectedIDs(); if (ids.length) openPushPicker({ trackIDs: ids, label: appT("ovHistoryTitle") }); },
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
    S.libTab = "folders"; albumPageReset(); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear();
    const state = lbState();
    state.crumbsOpen = false;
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
  "gs-pick": ds => gsPick(Number(ds.idx)),
  "gs-seeall": ds => gsSeeAll(ds.cat),
  "gs-history-clear": () => gsHistoryClear(),
  "pl-page-back": () => closePlaylistPage(),
  "pl-page-retry": () => playlistPageLoad(),
  "pl-page-add": () => { toast(appT("plPageAddHint"), "info"); return libraryGated(() => openLibraryTab("tracks")); },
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
  "pb-device-pick": ds => { if (typeof closeSleepPopovers === "function") closeSleepPopovers(); return selectPlayerBar(ds.deviceKey || ""); },
  // 阶段 D2c 子轮一：ply-device-pick 与 sleep-set/sleep-cancel 随设备/睡眠浮层簇迁入
  // frontend/packages/control/player.js 的 Object.assign(ACT, …)；pb-device-pick 留在主干。
  "queue-prev": ds => queueMove(ds.id, "prev"),
  "queue-next": ds => queueMove(ds.id, "next"),
  "queue-jump": (ds, el) => busyAct(el, () => queueJump(ds.id, parseInt(ds.idx, 10))),
  "queue-remove": (ds, el) => busyAct(el, () => queueRemove(ds.id, parseInt(ds.idx, 10))),
  "ply-clear": (ds, el) => plyClear(ds.id, el),
  "queue-clear-all": (ds, el) => busyAct(el, () => queueClear(ds.id)),
  "queue-clear-pending": (ds, el) => busyAct(el, () => queueClearPending(ds.id)),
  "track-enqueue-go": () => trackEnqueueGo(),
  "track-next-go": () => trackEnqueueGo(true),
  "play-pause": ds => playPause(ds.id),
  // 阶段 D2c 子轮一：ply-artist/album/genre/year-open（字段下钻）与 ply-add 系、
  // ply-handoff 系 ACT 键随屏幕簇迁入 frontend/packages/control/player.js 的
  // Object.assign(ACT, …)；pb-mode-set 服务播放条与控制台两侧，留在主干。
  "pb-mode-set": async ds => {
    const inConsole = !!$("#ply-body") && !!PLY.deviceKey;
    const deviceKey = inConsole ? PLY.deviceKey : PB.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target || !ds.mode) return;
    if (PB.modeBusy) return;
    const def = PB_MODES.find(x => x[0] === ds.mode) || PB_MODES[0];
    const wrap = $("#" + (inConsole ? "ply" : "pb") + "-mode");
    const prevMode = ((S.nodeQueue[deviceKey] || {}).mode) || "sequence";
    // 乐观回显：模式图标与勾选项先落位，写失败再滚回原模式。
    PB.modeBusy = deviceKey;
    if (wrap) wrap.classList.add("busy");
    if (prevMode !== ds.mode && S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].mode = ds.mode;
    paintPlayerBar();
    if (inConsole && PLY.deviceKey === deviceKey) paintPlayerLive();
    try {
      const r = await api("POST", `/nodes/${enc(target.id)}/queue/mode`, { mode: ds.mode, device_key: deviceKey });
      if (r && Array.isArray(r.tracks)) S.nodeQueue[deviceKey] = r;
      else if (S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].mode = ds.mode;
      if (ds.mode === "shuffle") toast(appT("plyShuffleLocked"), "ok");
      else toast(appT("queueModeChanged", { mode: appT(def[2]) }), "ok");
      if (typeof closeSleepPopovers === "function") closeSleepPopovers();
      await refreshPlayerBar();
      if (inConsole && PLY.deviceKey === deviceKey) paintPlayerLive();
    } catch (e) {
      toast(e.message, "err");
      if (S.nodeQueue[deviceKey]) S.nodeQueue[deviceKey].mode = prevMode;
      paintPlayerBar();
      if (inConsole && PLY.deviceKey === deviceKey) paintPlayerLive();
    } finally {
      PB.modeBusy = null;
      if (wrap) wrap.classList.remove("busy");
    }
  },
  // 开关只活在队列操作条，设备键随行上的 data-id 走（与 ply-clear 同口径），PLY 只是兜底。
  // 两档设定改到设置 → 管理员与偏好去了，那边的 CHG 键在 experience.js 里登记。
  "ply-radio-toggle": (ds, el) => busyAct(el, () => radioToggle(ds.id || PLY.deviceKey)),
  // 阶段 D2c 子轮一："ply-save" 随 plySaveQueue 迁入 frontend/packages/control/player.js。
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
      if (typeof refreshTerminalCenter === "function") await refreshTerminalCenter();
      if (typeof refreshPlayerBar === "function") await refreshPlayerBar();
    } catch (e) { el.checked = !el.checked; toast(e.message, "err"); }
  },
  // 阶段 D2c 子轮一：ply-seek/ply-volume/ply-add-sel 观察随屏幕簇迁入
  // frontend/packages/control/player.js 的 Object.assign(CHG, …)。
  "ver-lc": (el, ds) => verLifecycle(ds, el.value),
  "app-origin": (el, ds) => setAppOrigin(ds.id, el.value),
  "upd-auto": el => updAuto(el),
  "follow-mode": el => followModeChanged(el),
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
CHG["ov-hist-sel"] = (el, ds) => {
  if (!ds.track) return;
  if (el.checked) HIST.sel.add(ds.track); else HIST.sel.delete(ds.track);
  paintHistSel();
};
CHG["ov-radio-sel"] = (el, ds) => {
  if (!ds.key) return;
  if (el.checked) RADIOUI.sel.add(ds.key); else RADIOUI.sel.delete(ds.key);
  paintRadioSel(radioPanelState());
};
Object.assign(ACT, {
  "ply-eq-toggle": async () => {
    PLY.eqOpen = !PLY.eqOpen;
    if (PLY.eqOpen && !PLY.eq) await loadPlayerEQ(); else paintPlayerEQ(true);
  },
  "ply-eq-close": () => { PLY.eqOpen = false; paintPlayerEQ(); },
  "ply-eq-reset": async () => {
    // 复位会盖掉未保存的调音，先给可见理由再要确认，不再静默吞下点击。
    if (!PLY.eq) { toast(appT("eqResetNoEq"), "warn"); return; }
    if (!await confirmDlg({ title: appT("eqReset"), message: appT("eqResetConfirm"), okText: appT("eqReset"), danger: true })) return;
    if (!PLY.eq) { toast(appT("eqResetNoEq"), "warn"); return; }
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
    await openPlayerLazy(PB.deviceKey);
  }
});
Object.assign(CHG, {
  "ply-eq-enabled": el => { if (!PLY.eq) return; const prev = PLY.eq.cfg.enabled; PLY.eq.cfg.enabled = el.checked; savePlayerEQ(prev); },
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
  if (t.id === "global-search") { S.search = t.value; paintSearch(); gsSchedule(t.value); return; }
  if (t.id === "pb-seek" || t.id === "pb-volume") {
    playerBarBeginRange(t);
    const volume = t.id === "pb-volume", label = $(volume ? "#pb-volume-value" : "#pb-elapsed");
    if (label) label.textContent = volume ? appN(Number(t.value)) : fmtDur(Number(t.value));
    t.setAttribute("aria-valuetext", volume ? appN(Number(t.value) / 100, { style: "percent" }) : fmtDur(Number(t.value)));
    return;
  }
  if (t.id === "ply-seek") { PLY.dragging = true; const el = $("#ply-el"); if (el) el.textContent = fmtDur(Number(t.value)); return; }
  if (t.id === "ply-volume") { PLY.volDrag = true; const v = $("#ply-volume-value"); if (v) v.textContent = appN(Number(t.value)); return; }
  if (t.dataset && t.dataset.change === "ply-eq-band") {
    const i = Number(t.dataset.band);
    eqLiveRange(t, g => { if (Number.isInteger(i) && i >= 0 && i < EQ_HZ.length) { PLY.eq.cfg.bands[i] = g; PLY.eq.cfg.preset = "custom"; const lab = $(`#ply-eq-band-${i}`); if (lab) lab.textContent = appFixed(g, 1); } });
    return;
  }
  if (t.dataset && t.dataset.change === "ply-eq-preamp") {
    eqLiveRange(t, g => { PLY.eq.cfg.preamp = g; PLY.eq.cfg.preset = "custom"; const pv = $("#ply-eq-preamp-val"); if (pv) pv.textContent = appFixed(g, 1); });
    return;
  }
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
  if (e.target && e.target.id === "global-search" && gsPanel()) {
    if (e.key === "ArrowDown") { e.preventDefault(); gsMove(1); return; }
    if (e.key === "ArrowUp") { e.preventDefault(); gsMove(-1); return; }
    // 输入法候选态的 Enter 归 IME 提交词，不能当成「选中第一条」。
    if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); return gsPick(GS.active >= 0 ? GS.active : 0); }
    if (e.key === "Escape") { e.preventDefault(); gsClose(); return; }
  }
  if (e.key === "Escape") {
    if (confirmResolve) { closeConfirm(false); return; }
    const m = $("#modal-root"), d = $("#drawer-root");
    if (m && m.firstElementChild) { closeModal(); return; }
    if (d && d.firstElementChild) { closeDrawer(); return; }
    // The topology map sits in the page rather than in a layer, so it needs its own Escape arm.
    if (typeof tpCloseIfOpen === "function" && tpCloseIfOpen()) return;
    return;
  }
  // Ctrl/⌘K 是跨应用的「聚焦搜索」惯例，与「/」同效；顺手把空框的历史面板带回。
  if ((e.key === "k" || e.key === "K") && (e.ctrlKey || e.metaKey) && !(e.target.closest && e.target.closest("input, textarea"))) {
    e.preventDefault();
    const gs = $("#global-search"); if (!gs) return;
    gs.focus();
    if (!String(gs.value || "").trim()) gsPaintHistory();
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
  else if (v === "library") {
    // 阶段 island-library 切块：占位期间引擎未位，等岛落地后用当下的 S.search 补一次，
    // 用户不必重新敲字。
    if (typeof libraryBrowserSearch === "function") libraryBrowserSearch(S.search);
    else libraryGated(() => { if (S.view === "library" && typeof libraryBrowserSearch === "function") libraryBrowserSearch(S.search); });
  }
  // 阶段 D2c: the audit view keeps its own shell in the lazy admin bundle.
  else if (v === "audit" && typeof paintAudit === "function") paintAudit();
}
/* ---------- 全局搜索（顶栏） ----------
   v2：专辑/艺人/曲目三组走服务端 /library/search 单请求，命中分层（前缀>词首>包含）与
   命中总数由服务端排好带回；请求在途先铺骨架行，组标题带总数，溢出组尾「查看全部」直达
   曲库分类并把词留在框里。专辑/曲目行带封面缩略，标题命中词用 <b> 标出。播放列表与终端
   继续用内存清单。输入法合成期间不发请求，Ctrl/⌘K 与「/」同效；空框聚焦回显本机最近搜索。 */
const GS = { q: "", timer: 0, seq: 0, items: [], active: -1, composing: false };
const GS_LIMIT = 8;
const GS_HISTORY_KEY = "zephyr-gs-history";
const GS_HISTORY_MAX = 8;
function gsPanel() { const p = $("#gs-pop"); return p && p.classList.contains("on") ? p : null; }
function gsClose() {
  clearTimeout(GS.timer);
  GS.seq++; GS.q = ""; GS.items = []; GS.active = -1;
  const p = $("#gs-pop"); if (p) { p.classList.remove("on"); p.innerHTML = ""; }
}
function gsSchedule(q) {
  // 拼音逐字回传只是噪声：合成结束再查一次就够。
  if (GS.composing) return;
  clearTimeout(GS.timer); GS.timer = setTimeout(() => gsQuery(q), 250);
}
function gsHistory() {
  try {
    const a = JSON.parse((globalThis.localStorage && globalThis.localStorage.getItem(GS_HISTORY_KEY)) || "[]");
    return Array.isArray(a) ? a.filter(s => typeof s === "string" && s.trim()).slice(0, GS_HISTORY_MAX) : [];
  } catch (e) { return []; }
}
function gsHistoryPush(term) {
  if (!term) return;
  try {
    const a = [term].concat(gsHistory().filter(s => s !== term)).slice(0, GS_HISTORY_MAX);
    globalThis.localStorage.setItem(GS_HISTORY_KEY, JSON.stringify(a));
  } catch (e) { /* 禁用或写满的 storage：历史是点缀，丢掉即可 */ }
}
function gsHistoryClear() {
  try { globalThis.localStorage.removeItem(GS_HISTORY_KEY); } catch (e) {}
  gsClose();
}
function gsMark(text) {
  // 逐段 esc 之后再包 <b>：高亮片段本身也过了转义，不存在注入面。
  const s = String(text ?? "");
  const term = GS.q.toLowerCase();
  if (!term) return esc(s);
  const lc = s.toLowerCase();
  let out = "", i = 0;
  for (;;) {
    const j = lc.indexOf(term, i);
    if (j < 0) break;
    out += esc(s.slice(i, j)) + "<b>" + esc(s.slice(j, j + term.length)) + "</b>";
    i = j + term.length;
  }
  return out + esc(s.slice(i));
}
function gsPaint(groups, tail) {
  const pop = $("#gs-pop");
  if (!pop) return;
  const flat = [];
  const body = groups.length ? groups.map(g => {
    const items = g.rows.map(r => {
      const i = flat.length; flat.push(r);
      const lead = r.cover ? `<img class="gs-cover" src="${esc(r.cover)}" alt="" loading="lazy">` : icon(g.ic, 13);
      return `<button type="button" role="option" class="gs-item" data-act="gs-pick" data-idx="${i}">${lead}<span class="gs-name truncate">${gsMark(r.label)}</span>${r.sub ? `<span class="hint truncate">${esc(r.sub)}</span>` : ""}</button>`;
    }).join("");
    // 「查看全部」只在服务端分组且装不下时出现：playlist/device 本来就是全量清单的切片。
    const more = g.seeAll ? `<button type="button" class="gs-more" data-act="gs-seeall" data-cat="${g.seeAll}">${appH("gsSeeAll")}</button>` : "";
    return `<div class="gs-group"><div class="gs-gtitle">${appH(g.titleKey)}${g.count != null ? ` · ${Number(g.count) || 0}` : ""}</div>${items}${more}</div>`;
  }).join("") + (tail || "") : `<div class="gs-empty hint">${appH("gsEmpty")}</div>`;
  GS.items = flat; GS.active = -1;
  pop.innerHTML = body;
  pop.classList.add("on");
}
function gsPaintSkeleton() {
  const pop = $("#gs-pop");
  if (!pop) return;
  const one = '<div class="gs-item gs-skel"><span class="sk sk-ic"></span><span class="sk sk-name"></span><span class="sk sk-sub"></span></div>';
  pop.innerHTML = ["gsAlbums", "gsArtists", "gsTracks"].map(t => `<div class="gs-group"><div class="gs-gtitle">${appH(t)}</div>${one}${one}</div>`).join("");
  GS.items = []; GS.active = -1;
  pop.classList.add("on");
}
function gsPaintHistory() {
  const items = gsHistory();
  if (!items.length) return gsClose();
  gsPaint([{ titleKey: "gsHistory", ic: "clock", rows: items.map(t => ({ act: "history", label: t })) }],
    `<button type="button" class="gs-more" data-act="gs-history-clear">${appH("gsHistoryClear")}</button>`);
}
async function gsQuery(q) {
  q = String(q || "").trim();
  if (!q) return gsPaintHistory();
  GS.q = q;
  const seq = ++GS.seq;
  gsPaintSkeleton();
  const bundleP = api("GET", `/library/search?q=${enc(q)}&limit=${GS_LIMIT}`).catch(() => null);
  const playlistsP = (Array.isArray(S.playlists) && S.playlists.length ? Promise.resolve(S.playlists) : api("GET", "/playlists").catch(() => null));
  const [bundle, playlists] = await Promise.all([bundleP, playlistsP]);
  if (seq !== GS.seq || GS.q !== q) return;
  const low = q.toLowerCase();
  const hitQ = s => String(s ?? "").toLowerCase().includes(low);
  const groups = [];
  const push = (titleKey, ic, page, seeAll, map) => {
    const rows = (((page && page.items) || [])).map(map).filter(Boolean);
    if (rows.length) groups.push({ titleKey, ic, rows, count: page ? page.total : rows.length, seeAll: seeAll && page.total > rows.length ? seeAll : "" });
  };
  if (bundle) {
    push("gsAlbums", "disc", bundle.albums, "albums", it => (it.name || it.value) && ({
      act: "album", label: it.name || it.value, artist: it.artist || "", album: it.album ?? it.value ?? "",
      cover: it.cover_hash ? coverURL(it.cover_hash, 96) : "",
      sub: [it.year ? String(it.year) : "", it.track_count ? appT("m151", { count: it.track_count }) : ""].filter(Boolean).join(" · "),
    }));
    push("gsArtists", "person", bundle.artists, "artists", it => (it.name || it.value) && ({
      act: "artist", label: it.name || it.value, sub: it.track_count ? appT("m151", { count: it.track_count }) : "",
    }));
    push("gsTracks", "music", bundle.tracks, "tracks", it => it.track && it.track.id && ({
      act: "track", label: it.track.title || appT("gsUnknownTrack"), id: it.track.id,
      cover: it.cover_hash ? coverURL(it.cover_hash, 96) : "",
      sub: [it.track.album, it.track.artist].filter(Boolean).join(" · "),
    }));
  }
  const plRows = (Array.isArray(playlists) ? playlists : []).filter(p => hitQ(p.name)).slice(0, GS_LIMIT)
    .map(p => ({ act: "playlist", label: p.name, sub: appT("m151", { count: p.count }), id: p.id }));
  if (plRows.length) groups.push({ titleKey: "gsPlaylists", ic: "layers", rows: plRows, count: plRows.length, seeAll: "" });
  const devRows = (PB.nodes || []).filter(n => hitQ(n.alias) || hitQ(n.node_id)).slice(0, GS_LIMIT)
    .map(n => ({ act: "device", label: n.alias || shortId(n.node_id), sub: n.status || "", id: n.node_id }));
  if (devRows.length) groups.push({ titleKey: "gsDevices", ic: "server", rows: devRows, count: devRows.length, seeAll: "" });
  gsPaint(groups);
}
function gsMove(step) {
  const pop = gsPanel();
  if (!pop || !GS.items.length) return;
  GS.active = (GS.active + step + GS.items.length) % GS.items.length;
  $$("#gs-pop .gs-item").forEach((el, i) => el.classList.toggle("on", i === GS.active));
}
async function gsSeeAll(cat) {
  // 直达曲库分类并让词跟着走：库内检索条照常接手后续翻页。
  const q = GS.q;
  gsClose();
  S.search = q;
  // 阶段 island-library 切块：原先的 typeof 静默跳过会在岛未位时把「直达分类」整个吞掉，
  // 改走门控——岛落地后照常直达，词也照常接手。
  await libraryGated(() => openLibraryTab(cat));
  const box = $("#global-search"); if (box) box.value = q;
  libraryGated(() => libraryBrowserSearch(q));
}
async function gsPick(i) {
  const it = GS.items[i];
  if (!it) return;
  const q = GS.q;
  if (it.act === "history") {
    const box = $("#global-search"); if (box) box.value = it.label;
    return gsQuery(it.label);
  }
  gsHistoryPush(q);
  gsClose();
  if (it.act === "album") return openAlbumPage(it.artist, it.album);
  if (it.act === "artist") { if (typeof openArtistAlbums === "function") return openArtistAlbums(it.label); return setView("library"); }
  if (it.act === "track") return gsPlayTrack(it);
  if (it.act === "playlist") return openPlaylistPage(it.id);
  if (it.act === "device") {
    // 设备名交给设备视图自己的过滤：跳转后把词回填进框，视图内检索照常接手。
    setView("devices");
    const gs = $("#global-search"); if (gs) gs.value = q;
    S.search = q; paintSearch();
  }
}
async function gsPlayTrack(it) {
  const key = PB.deviceKey;
  const target = requirePlaybackDevice(key); if (!target) return;
  try {
    await api("POST", `/nodes/${enc(target.id)}/play`, { track_id: it.id, device_key: key });
    toast(appT("gsPlaying", { title: it.label }), "ok");
  } catch (e) { toast(e.message, "err"); }
  await refreshPlayerBar();
}
function boot() {
  renderSidebarNav();
  document.addEventListener("click", onClick);
  // 阶段 D2c 子轮一：onQueueRowTap/onQueueDoubleClick 随队列簇迁入
  // frontend/packages/control/player.js 并在岛顶层注册；onClick 与 onEq* 的顺序照旧。
  document.addEventListener("dblclick", onEqBandDoubleClick);
  document.addEventListener("click", e => {
    const wrap = $("#pb-mode");
    if (wrap && wrap.open && !wrap.contains(e.target)) wrap.open = false;
  });
  document.addEventListener("change", onChange);
  document.addEventListener("input", onInput);
  document.addEventListener("keydown", onKey);
  document.addEventListener("keydown", onHotkey);
  document.addEventListener("pointerdown", e => { if (e.target.matches("#pb-seek, #pb-volume")) playerBarBeginRange(e.target); });
  // 阶段 D2c 子轮一：队列拖排的 pointer 监听与上方点按跳播监听随屏幕簇迁入
  // frontend/packages/control/player.js，在岛顶层注册（岛先于 boot 求值，见该文件尾部说明）。
  // 参量曲线的拖点挂 document：面板重绘会换掉 canvas 节点，绑在元素上的监听随旧节点一起消失，
  // 手势就会在拖到一半时断掉。指针捕获负责把画布外的移动与抬起也送回来。
  document.addEventListener("pointerdown", onEqPointerDown);
  document.addEventListener("pointermove", onEqPointerMove);
  document.addEventListener("pointerup", onEqPointerUp);
  document.addEventListener("pointercancel", onEqPointerUp);
  document.addEventListener("wheel", onEqWheel, { passive: false });
  document.addEventListener("contextmenu", onEqContextMenu);
  document.addEventListener("dblclick", onEqCurveDoubleClick);
  document.addEventListener("dblclick", onVolumeButtonDoubleClick);
  // 候选面板静态挂在 .search-box 内，按下条目要保住输入焦点不被抢走；
  // 失焦收起留 180ms 让 click 先落地（pointerdown 已 preventDefault 时通常不会失焦）。
  document.addEventListener("pointerdown", e => { if (e.target.closest && e.target.closest("#gs-pop")) e.preventDefault(); });
  // 输入法：合成期间暂停查询与 Enter 选中，落词后再查一次。
  document.addEventListener("compositionstart", () => { GS.composing = true; clearTimeout(GS.timer); });
  document.addEventListener("compositionend", e => {
    GS.composing = false;
    if (e.target && e.target.id === "global-search") gsSchedule(e.target.value);
  });
  // 空框聚焦回显最近搜索：点开下拉不必先打字。
  document.addEventListener("focusin", e => {
    if (e.target && e.target.id === "global-search" && !String(e.target.value || "").trim()) gsPaintHistory();
  });
  document.addEventListener("focusout", e => {
    if (e.target && e.target.id === "global-search") { clearTimeout(GS.timer); GS.timer = setTimeout(gsClose, 180); }
  });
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
  // P2-2：还原先行——URL 带着视图来,bottom 的 overview 默认就不能先把参数洗掉。
  if (!restoreViewFromURL()) setView("overview");
  bootstrapExperience();
  // bootstrapExperience can skip its session read while another auth flow is in
  // flight, so the gate is also evaluated directly at boot.
  if (typeof pairEvaluate === "function") pairEvaluate();
  poll("global", globalTick, 4000, true);
  // The scan banner rides the shared poll manager; the first tick lands after
  // one interval so boot never stacks a second fetch beside the global one.
  startScanBanner();
}

// ---- A4 theme preference (阶段 D: the engine kernel lives in core/theme) ---
// Storage key zephyr-theme keeps "auto" | "light" | "dark" (naming aligned
// with zephyr-ui-language). The <head> bootstrap in index.html already
// resolved auto -> explicit data-theme before first paint; this module owns
// the topbar cycle, system following and the canvas repaints that plain CSS
// variables cannot reach (the spectrum snapshots its palette at start).
// ThemeCore (published classic script) is the single source of the cycle
// order, colour map and storage contract — the Svelte theme island drives
// the very same kernel, so the two mount points cannot drift.
const THEME_KEY = ThemeCore.THEME_KEY;
const THEME_MODES = ThemeCore.THEME_MODES;
function themePreference() { return ThemeCore.readPreference(globalThis.localStorage); }
function themeSystem() {
  return ThemeCore.systemMode(typeof matchMedia === "function" ? matchMedia(ThemeCore.LIGHT_QUERY) : null);
}
function themeApply(reason) {
  const preference = themePreference();
  try {
    const detail = ThemeCore.applyTo(
      globalThis.document?.documentElement,
      globalThis.document?.querySelector?.('meta[name="theme-color"]'),
      preference,
      themeSystem()
    );
    const btn = globalThis.document?.getElementById?.("top-theme");
    if (btn) {
      const stateKey = ThemeCore.labelKey(preference);
      const label = globalThis.I18n?.has?.("core.theme") ? globalThis.I18n.t("core.theme") + " · " + globalThis.I18n.t(stateKey) : stateKey;
      btn.setAttribute("title", label);
      btn.setAttribute("aria-label", label);
    }
    if (typeof CustomEvent === "function") document.dispatchEvent(new CustomEvent("zephyr-theme-changed", { detail: { preference: detail.preference, effective: detail.effective, reason: reason || "user" } }));
  } catch (e) {}
}
ACT["theme-cycle"] = () => { themeCycle(); };
function themeCycle() {
  const next = ThemeCore.nextPreference(themePreference());
  ThemeCore.writePreference(globalThis.localStorage, next);
  themeApply("user");
  return next;
}
// The system palette only steers the page while the preference stays on "auto".
try {
  const mqTheme = typeof matchMedia === "function" ? matchMedia(ThemeCore.LIGHT_QUERY) : null;
  if (mqTheme) {
    const onThemeMedia = () => { if (themePreference() === "auto") themeApply("system"); };
    if (typeof mqTheme.addEventListener === "function") mqTheme.addEventListener("change", onThemeMedia);
    else if (typeof mqTheme.addListener === "function") mqTheme.addListener(onThemeMedia);
  }
} catch (e) {}
// Canvases keep color snapshots, so a theme switch must rebuild them.
try {
  document.addEventListener("zephyr-theme-changed", () => {
    try {
      // 阶段 C (方案 §4.4): the engine owns its own colour surfaces — palette
      // readback, style re-resolve and the full rebuild (LUT, gradients, and
      // the waterfall history strip composited against the new table).
      SpectrumFx.retheme();
      if (PLY.eqOpen) { paintEqThumbs(); paintEqCurve(); }
    } catch (e) {}
  });
  document.addEventListener("language-changed", () => { if (globalThis.document?.documentElement?.getAttribute?.("data-theme")) themeApply("locale"); });
} catch (e) {}
// Only the real shell carries a bootstrap-resolved data-theme; node test
// harnesses evaluate this file without index.html and must not see a
// storage read during module evaluation.
if (globalThis.document?.documentElement?.getAttribute?.("data-theme")) themeApply("load");

document.addEventListener("DOMContentLoaded", boot);
