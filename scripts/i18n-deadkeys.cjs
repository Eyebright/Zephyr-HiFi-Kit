#!/usr/bin/env node
"use strict";
// i18n dead-key audit (report-only).
//
// Purpose: enumerate every authored i18n entry (server console namespaces,
// agent console STRINGS tables) and search the WHOLE corpus for usage
// evidence, then report dead keys, bare-Chinese literals that bypass the
// dictionaries, and keys that cannot be judged because keys are composed
// dynamically. Nothing here deletes or edits any dictionary.
//
// Corpus coverage (this is the point — manual spot checks both miss hits
// and invent them):
//   * non-i18n asset scripts (appH("m084") / appT("x") / featT("x") calls,
//     settingsT() Chinese source arguments, I18n.t("ns.key") calls);
//   * index.html and every other html (data-i18n attributes, text nodes);
//   * internal/web/*.test.cjs and agent/internal/ui/*.test.cjs assertions
//     (pinned key names and pinned Chinese copy count as usage);
//   * agent/internal/ui/assets + agent/internal/androidcore/assets js/html;
//   * Go sources (internal, cmd, agent, zat): verbatim-pinned Chinese
//     assertions/defaults (e.g. settings_autoscan_test.go) and error
//     message_code strings that address the "errors" namespace;
//   * e2e/*.js specs asserting rendered copy;
//   * 阶段 D 起：frontend/packages + frontend/shells 的 .svelte 模板与 island
//     源（t("…")），以及 frontend/test 的钉值断言。
//   Excluded: release/, node_modules/, docs/, third_party/, prototype/,
//   plugins/, dist/. Dictionary literal regions are masked out of the
//   corpus so entries cannot be evidence for each other.
//
// Usage:
//   node scripts/i18n-deadkeys.cjs [--root <repoRoot>] [--strict]
//   Tests: node --test scripts/i18n-deadkeys.test.cjs
//
// Exit code: always 0 in report mode; --strict exits 1 when dead keys > 0
// (reserved for a future release gate; not enabled in CI this round).

const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

// ---------------------------------------------------------------------------
// Dictionary specs
// ---------------------------------------------------------------------------
// mode:
//   "flat"       -> entries: key -> [zh-CN, zh-TW, en]
//   "source-key" -> entries: zh-CN source text -> [zh-TW, en]
//   "lang-table" -> { "zh-CN": {key: text}, "zh-TW": {...}, en: {...} }
// wrappers: helper functions that address this namespace with a bare key.
const DICTIONARIES = [
  { ns: "core", file: "internal/web/assets/i18n.js", mode: "flat",
    anchor: /register\(\s*["']core["']\s*,\s*/, primary: true, wrappers: [] },
  { ns: "app", file: "internal/web/assets/i18n-app.js", mode: "flat",
    anchor: /I18n\.register\(\s*["']app["']\s*,\s*/, primary: true, wrappers: ["appT", "appH"] },
  { ns: "settings", file: "internal/web/assets/i18n-settings.js", mode: "source-key",
    anchor: /const\s+SETTINGS_I18N_ENTRIES\s*=\s*/, primary: true,
    wrappers: ["settingsT", "settingsBadge", "settingsToast"] },
  // 阶段 D2b-2b: the console-only remainder of the same namespace, lazy in the
  // admin bundle. Secondary so it merges into the settings totals like the other
  // inline tables; its own file stays masked as a dictionary source either way.
  { ns: "settings", file: "internal/web/assets/i18n-settings-admin.js", mode: "source-key",
    anchor: /const\s+SETTINGS_I18N_ADMIN_ENTRIES\s*=\s*/, primary: false, wrappers: [] },
  { ns: "features", file: "internal/web/assets/i18n-features.js", mode: "flat",
    anchor: /I18n\.register\(\s*["']features["']\s*,\s*/, primary: true, wrappers: ["featT", "tcT", "tiT"] },
  { ns: "errors", file: "internal/web/assets/i18n-errors.js", mode: "flat",
    anchor: /I18n\.register\(\s*["']errors["']\s*,\s*/, primary: true, wrappers: [] },
  // 阶段 D3：controller.js 岛化成 zephyr-controller-nav，词条表随模板搬进岛文件的
  // module 语句块（const CONTROLLER_I18N_ENTRIES = {…}），锚点改成常量声明；控制器
  // 包装函数仍是 controllerT，命名空间保持 secondary（并入汇总，不单独判定主表）。
  { ns: "controller", file: "frontend/packages/control/ControllerNav.svelte", mode: "flat",
    anchor: /const\s+CONTROLLER_I18N_ENTRIES\s*=\s*/, primary: false, wrappers: ["controllerT"] },
  { ns: "topology", file: "internal/web/assets/topology.js", mode: "flat",
    anchor: /I18n\.register\(\s*["']topology["']\s*,\s*/, primary: false, wrappers: ["tpT"] },
  { ns: "pwa", file: "internal/web/assets/pwa.js", mode: "flat",
    anchor: /const\s+messages\s*=\s*/, primary: false, wrappers: [] },
  { ns: "console", file: "agent/internal/androidcore/assets/console.js", mode: "lang-table",
    anchor: /const\s+STRINGS\s*=\s*/, primary: true, wrappers: ["t"], wrapperOwnFileOnly: true },
  { ns: "agent-ui", file: "agent/internal/ui/assets/app.js", mode: "lang-table",
    anchor: /const\s+UI_STRINGS\s*=\s*/, primary: true, wrappers: ["t"], wrapperOwnFileOnly: true },
];

// Wrapper-internal concatenations inside the canonical helper definitions are
// the address scheme itself, not a dynamism risk. Anything else that builds a
// "ns." + <variable> key marks the namespace's unmatched keys as "cannot judge".
const CANONICAL_CONCAT = [
  'I18n.t("app." + key',
  'I18n.t("features." + key',
  'I18n.t("settings." + source',
  // 阶段 D3：controllerT 搬进岛里后，包装函数先取 i18nEngine() 再拼键，规范拼接式
  // 跟着改成引擎局部变量的写法（旧 I18n.t("controller." + key 随 controller.js 一起消失）。
  // 保留 I18n 那一条是因为 internal/web 的 vm harness（experience.test.cjs）仍需以经典
  // 脚本形状桥接 controllerT，那也是同一个地址方案，不是新引入的动态拼键。
  'I.t("controller." + key',
  'I18n.t("controller." + key',
  'I18n.t("topology." + key',
  'i18n.t("pwa." + key',
  '"errors." + data.code',
];

// ---------------------------------------------------------------------------
// Corpus selection
// ---------------------------------------------------------------------------
// 阶段 D 前置（方案 §7）：控制面 Svelte 化后键引用会出现在 frontend/ 的
// .svelte 模板与 island 源里——扫描面必须先扩，覆盖新语法之前不得转阻断。
// frontend 只数 packages/shells：node_modules/dist 已在 EXCLUDED_DIRS。
const CORPUS_ROOTS = ["internal", "cmd", "agent", "zat", "e2e", "frontend/packages", "frontend/shells", "frontend/test"];
// "dist": Vite island bundle (generated). "i18n": the per-language boot chunks
// under assets/i18n (阶段 D2a) are generated key *sources*, never references,
// and their localized copy must not trip the bare-Chinese bypass scan either.
const EXCLUDED_DIRS = new Set(["release", "node_modules", ".git", "dist", "i18n", "docs", "third_party", "prototype", "plugins", "test-results", "coverage"]);
const CORPUS_EXT = new Set([".js", ".cjs", ".mjs", ".html", ".htm", ".go", ".svelte"]);
// Bare-Chinese bypass detection only applies where the i18n runtime is in play.
const BYPASS_ROOTS = ["internal/web/assets", "agent/internal/ui/assets", "agent/internal/androidcore/assets"];

function listCorpusFiles(root) {
  const out = [];
  const walk = dir => {
    let entries;
    try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch { return; }
    for (const e of entries) {
      const full = path.join(dir, e.name);
      if (e.isDirectory()) { if (!EXCLUDED_DIRS.has(e.name)) walk(full); continue; }
      if (CORPUS_EXT.has(path.extname(e.name))) out.push(full);
    }
  };
  for (const r of CORPUS_ROOTS) {
    const base = path.join(root, r);
    if (fs.existsSync(base)) walk(base);
  }
  return out;
}

function isBypassFile(root, file) {
  const rel = path.relative(root, file).split(path.sep).join("/");
  return BYPASS_ROOTS.some(b => rel.startsWith(b + "/"));
}

function lineOf(text, pos) {
  let line = 1;
  for (let i = 0; i < pos; i++) if (text[i] === "\n") line++;
  return line;
}

function escapeRe(s) { return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"); }

// ---------------------------------------------------------------------------
// Static literal extraction (CRLF tolerant: offset based, \r never matters)
// ---------------------------------------------------------------------------
function findObjectLiteral(text, anchorRe) {
  const m = anchorRe.exec(text);
  if (!m) return null;
  const start = text.indexOf("{", m.index + m[0].length);
  if (start < 0) return null;
  let depth = 0;
  let state = null; // "d" | "s" | "b" | "l" (line comment) | "c" (block comment)
  let i = start;
  while (i < text.length) {
    const c = text[i], n = text[i + 1];
    if (state === "d") { if (c === "\\") i++; else if (c === '"') state = null; }
    else if (state === "s") { if (c === "\\") i++; else if (c === "'") state = null; }
    else if (state === "b") { if (c === "\\") i++; else if (c === "`") state = null; }
    else if (state === "l") { if (c === "\n") state = null; }
    else if (state === "c") { if (c === "*" && n === "/") { state = null; i++; } }
    else if (c === "/" && n === "/") state = "l";
    else if (c === "/" && n === "*") { state = "c"; i++; }
    else if (c === '"') state = "d";
    else if (c === "'") state = "s";
    else if (c === "`") state = "b";
    else if (c === "{") depth++;
    else if (c === "}") { depth--; if (depth === 0) return { start, end: i + 1 }; }
    i++;
  }
  return null;
}

function evalLiteral(text, region) {
  const src = text.slice(region.start, region.end);
  return vm.runInNewContext("(" + src + ")", Object.create(null), { timeout: 5000 });
}

function normalizeEntries(spec, obj) {
  const out = [];
  if (spec.mode === "lang-table") {
    const keys = [];
    const seen = new Set();
    for (const table of Object.values(obj)) {
      for (const k of Object.keys(table || {})) if (!seen.has(k)) { seen.add(k); keys.push(k); }
    }
    for (const key of keys) {
      const texts = [];
      for (const table of Object.values(obj)) {
        const v = table && table[key];
        if (typeof v === "string") texts.push(v);
      }
      const zh = texts.find(t => CJK.test(t)) || texts[0] || "";
      out.push({ key, zh, texts });
    }
  } else if (spec.mode === "source-key") {
    // The zh-CN source text IS the key; values are [zh-TW, en].
    for (const [key, vals] of Object.entries(obj)) {
      const list = (Array.isArray(vals) ? vals : [vals]).map(String);
      out.push({ key, zh: key, texts: [key, ...list] });
    }
  } else {
    for (const [key, vals] of Object.entries(obj)) {
      const list = (Array.isArray(vals) ? vals : [vals]).map(String);
      out.push({ key, zh: list[0] || "", texts: list });
    }
  }
  return out;
}

function loadDictionaries(root) {
  const dicts = [];
  for (const spec of DICTIONARIES) {
    const file = path.join(root, spec.file);
    if (!fs.existsSync(file)) continue;
    const text = fs.readFileSync(file, "utf8");
    const region = findObjectLiteral(text, spec.anchor);
    if (!region) continue;
    let entries;
    try { entries = normalizeEntries(spec, evalLiteral(text, region)); } catch { continue; }
    dicts.push({ spec, file, region, entries });
  }
  return dicts;
}

function maskRegion(text, region) {
  return text.slice(0, region.start) + " ".repeat(region.end - region.start) + text.slice(region.end);
}

// ---------------------------------------------------------------------------
// Analysis
// ---------------------------------------------------------------------------
const QUOTES = ['"', "'", "`"];
const CJK = /[\u3400-\u9fff]/;

function analyze(root, opts = {}) {
  const dicts = loadDictionaries(root);
  const dictPaths = new Map(dicts.map(d => [d.file, d]));
  const files = listCorpusFiles(root);

  // Masked corpus text per file; dictionary files themselves never count as
  // evidence (their tables would prove each other alive).
  const kept = new Map();
  for (const f of files) {
    let text;
    try { text = fs.readFileSync(f, "utf8"); } catch { continue; }
    const d = dictPaths.get(f);
    if (d) continue;
    kept.set(f, text);
  }
  // Agent console files mix table + code; their masked code still counts as
  // evidence for every namespace and is scanned for bare Chinese, but the
  // table region itself never proves its own keys alive.
  const ownMasked = new Map();
  for (const d of dicts) {
    const text = fs.readFileSync(d.file, "utf8");
    ownMasked.set(d.file, maskRegion(text, d.region));
  }

  const blob = [...kept.values()].join("\n") + "\n" + [...ownMasked.values()].join("\n");

  const markers = collectDynamicMarkers(dicts, kept, ownMasked);

  const namespaces = [];
  let deadTotal = 0;
  for (const { spec, entries } of dicts) {
    const used = [], dead = [], unknown = [];
    for (const e of entries) {
      const full = spec.ns + "." + e.key;
      let evidence = null;
      for (const q of QUOTES) {
        if (blob.includes(q + full + q)) { evidence = "quoted full key"; break; }
        if (blob.includes(q + e.key + q)) { evidence = "quoted bare key"; break; }
      }
      if (!evidence) {
        for (const t of e.texts) {
          if (t.length >= 4 && CJK.test(t) && blob.includes(t)) { evidence = "zh value literal"; break; }
        }
      }
      if (evidence) { used.push({ ...e, evidence }); continue; }
      const why = markers.get(spec.ns);
      if (why && why.size) unknown.push({ key: e.key, zh: e.zh, reasons: [...why].slice(0, 3) });
      else dead.push({ key: e.key, zh: e.zh });
    }
    deadTotal += dead.length;
    namespaces.push({
      ns: spec.ns, primary: Boolean(spec.primary), total: entries.length,
      used: used.length, dead, unknown,
      dynamic: Boolean(markers.get(spec.ns) && markers.get(spec.ns).size),
    });
  }

  const bypass = opts.bypass === false ? [] : collectBypass(dicts, new Map([...kept, ...ownMasked]), root);
  const byExt = {};
  for (const f of kept.keys()) { const e = path.extname(f); byExt[e] = (byExt[e] || 0) + 1; }
  return { root, namespaces, bypass, deadTotal, corpus: { files: kept.size, byExt } };
}

// ---------------------------------------------------------------------------
// Dynamic-key markers (namespaces whose misses cannot be judged dead)
// ---------------------------------------------------------------------------
function collectDynamicMarkers(dicts, kept, ownMasked) {
  const markers = new Map();
  for (const { spec } of dicts) markers.set(spec.ns, new Set());
  const byNs = new Map(dicts.map(d => [d.spec.ns, d.spec]));
  const wrapperMap = new Map(); // wrapper name -> [{ns, file, ownFileOnly}]
  for (const d of dicts) for (const w of d.spec.wrappers) {
    const list = wrapperMap.get(w) || [];
    list.push({ ns: d.spec.ns, file: d.file, ownFileOnly: Boolean(d.spec.wrapperOwnFileOnly) });
    wrapperMap.set(w, list);
  }
  const wrapperNames = [...wrapperMap.keys()].sort((a, b) => b.length - a.length).map(escapeRe);
  const wrapperReSource = "(?<![\\w$.])(" + wrapperNames.join("|") + ")\\s*\\(\\s*[A-Za-z_$][\\w$]*(?:\\.\\w+)*\\s*[,)]";

  const lineAt = (text, starts, pos) => {
    let lo = 0, hi = starts.length - 1;
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (starts[mid] <= pos) lo = mid; else hi = mid - 1; }
    const end = text.indexOf("\n", starts[lo]);
    return text.slice(starts[lo], end < 0 ? text.length : end);
  };

  const scan = (textMap, isOwn) => {
    for (const [file, text] of textMap) {
      const starts = [0];
      for (let i = 0; i < text.length; i++) if (text[i] === "\n") starts.push(i + 1);
      let m;
      const concatRe = /["'`]([A-Za-z][A-Za-z0-9_-]*)\.(?:"\s*\+|'\s*\+|`\s*\+|\.\$\{)/g;
      while ((m = concatRe.exec(text))) {
        const ns = m[1];
        if (!byNs.has(ns)) continue;
        const line = lineAt(text, starts, m.index);
        if (CANONICAL_CONCAT.some(c => line.includes(c))) continue;
        markers.get(ns).add('dynamic concat "ns." + var — ' + path.basename(file) + ":" + lineAt(text, starts, m.index).trim().slice(0, 60));
      }
      const wrapperRe = new RegExp(wrapperReSource, "g");
      while ((m = wrapperRe.exec(text))) {
        const w = m[1];
        const owners = wrapperMap.get(w) || [];
        // A generic helper name like "t" only addresses its namespace inside
        // the dictionary's own file; elsewhere it is just some t().
        const owner = owners.find(o => o.file === file) || owners.find(o => !o.ownFileOnly);
        if (!owner) continue;
        const line = lineAt(text, starts, m.index);
        if (/^\s*(?:const|let|var|function)\b/.test(line)) continue; // wrapper definition line
        markers.get(owner.ns).add("wrapper " + w + "(<variable>) — " + path.basename(file) + ":" + line.trim().slice(0, 60));
      }
      const dynAttr = /data-i18n[a-z-]*="?\$\{/g;
      while ((m = dynAttr.exec(text))) {
        if (byNs.has("core")) markers.get("core").add('data-i18n="${…}" template — ' + path.basename(file) + ":" + lineAt(text, starts, m.index));
      }
    }
  };
  scan(kept, false);
  scan(ownMasked, true);
  return markers;
}

// ---------------------------------------------------------------------------
// Bare Chinese (bypass) detection over JS string literals and HTML text nodes
// ---------------------------------------------------------------------------
const TRANSPARENT_WRAPPER = /^(?:[A-Za-z0-9_$]+T|t|settingsT|settingsBadge|settingsToast|settingsHTML)$/;

function scanJsLiterals(text) {
  const segs = [];
  let i = 0;
  const n = text.length;
  while (i < n) {
    const c = text[i], d = text[i + 1];
    if (c === "/" && d === "/") { const e = text.indexOf("\n", i); i = e < 0 ? n : e + 1; continue; }
    if (c === "/" && d === "*") { const e = text.indexOf("*/", i + 2); i = e < 0 ? n : e + 2; continue; }
    if (c === '"' || c === "'" || c === "`") {
      const q = c;
      let j = i + 1, segStart = j, buf = "";
      while (j < n) {
        const e = text[j];
        if (e === "\\") { j += 2; continue; }
        if (e === q) break;
        if (q === "`" && e === "$" && text[j + 1] === "{") {
          if (buf) segs.push({ s: buf, start: segStart });
          let depth = 1, k = j + 2;
          while (k < n && depth > 0) {
            const g = text[k];
            if (g === '"' || g === "'" || g === "`") {
              const gq = g; k++;
              while (k < n) { if (text[k] === "\\") { k += 2; continue; } if (text[k] === gq) break; k++; }
            } else if (g === "{") depth++;
            else if (g === "}") depth--;
            k++;
          }
          j = k; segStart = j + 1; buf = "";
          if (text[j] === "`") break;
          continue;
        }
        buf += e; j++;
      }
      if (buf) segs.push({ s: buf, start: segStart });
      i = Math.min(j, n) + 1;
      continue;
    }
    i++;
  }
  return segs;
}

function scanHtmlTextNodes(text) {
  const stripped = text
    .replace(/<script[\s\S]*?<\/script>/gi, m => " ".repeat(m.length))
    .replace(/<style[\s\S]*?<\/style>/gi, m => " ".repeat(m.length))
    .replace(/<!--[\s\S]*?-->/g, m => " ".repeat(m.length));
  const segs = [];
  const re = />([^<>]+)</g;
  let m;
  while ((m = re.exec(stripped))) if (m[1].trim()) segs.push({ s: m[1], start: m.index + 1 });
  return segs;
}

function collectBypass(dicts, texts, root) {
  const zhIndex = [];
  for (const { spec, entries } of dicts) {
    for (const e of entries) {
      if (e.zh && e.zh.length >= 4 && CJK.test(e.zh)) zhIndex.push([e.zh, spec.ns, e.key]);
    }
  }
  zhIndex.sort((a, b) => b[0].length - a[0].length);
  const findings = new Map(); // file:line -> finding
  const add = (file, pos, hit, text) => {
    const key = file + ":" + lineOf(texts.get(file), pos);
    const prev = findings.get(key);
    if (prev) { if (prev.keys.length < 8) prev.keys.push(hit); return; }
    findings.set(key, { file, pos, line: lineOf(texts.get(file), pos), keys: [hit], text: text.slice(0, 40), site: path.relative(root, file).split(path.sep).join("/") });
  };
  for (const [file, masked] of texts) {
    if (!isBypassFile(root, file)) continue;
    const ext = path.extname(file);
    const segs = ext === ".html" || ext === ".htm" ? scanHtmlTextNodes(masked) : scanJsLiterals(masked);
    for (const seg of segs) {
      if (!CJK.test(seg.s)) continue;
      const before = masked.slice(Math.max(0, seg.start - 160), seg.start);
      const openCall = before.match(/([A-Za-z0-9_$]+)\s*\(?\s*["'`]$/);
      if (openCall && TRANSPARENT_WRAPPER.test(openCall[1])) continue; // passed through a translator
      if (ext === ".html" && before.includes("data-i18n")) continue;
      if (before.includes("settingsHTML")) continue; // auto-translated template surface
      const trimmed = seg.s.trim();
      for (const [zh, ns, key] of zhIndex) {
        // Whole-literal equality is always a hit; substring hits only count for
        // copy long enough not to collide with generic phrases inside longer text.
        if (trimmed === zh || (zh.length >= 8 && seg.s.includes(zh))) add(file, seg.start, ns + "." + key, trimmed);
      }
    }
  }
  return [...findings.values()];
}

// ---------------------------------------------------------------------------
// Report
// ---------------------------------------------------------------------------
function clip(s, n) { s = String(s || "").replace(/\s+/g, " "); return s.length > n ? s.slice(0, n - 1) + "…" : s; }

function renderReport(res) {
  const L = [];
  L.push("i18n dead-key audit — report only (no dictionary was modified)");
  L.push("root: " + res.root);
  L.push("corpus: " + res.corpus.files + " files (" + Object.entries(res.corpus.byExt).map(([k, v]) => k + ":" + v).join(", ") + ")");
  L.push("");
  L.push("summary");
  L.push("namespace       total   used    dead    unknown");
  for (const n of res.namespaces) {
    L.push((n.ns + (n.primary ? " " : "*")).padEnd(13)
      + String(n.total).padStart(7) + String(n.used).padStart(7)
      + String(n.dead.length).padStart(7) + String(n.unknown.length).padStart(10));
  }
  L.push("* = inline dictionary, secondary scope");
  L.push("");
  for (const n of res.namespaces) {
    if (n.dead.length) {
      L.push("dead keys — " + n.ns + " (" + n.dead.length + ")");
      for (const d of n.dead) L.push("  " + d.key.padEnd(32) + clip(d.zh, 46));
      L.push("");
    }
    if (n.unknown.length) {
      L.push("cannot judge — " + n.ns + " (" + n.unknown.length + ") — dynamic key composition reachable");
      const shownReasons = new Set();
      for (const u of n.unknown) for (const r of u.reasons) shownReasons.add(r);
      for (const r of [...shownReasons].slice(0, 5)) L.push("  marker: " + r);
      for (const u of n.unknown.slice(0, 40)) L.push("  " + u.key.padEnd(32) + clip(u.zh, 36));
      if (n.unknown.length > 40) L.push("  … and " + (n.unknown.length - 40) + " more");
      L.push("");
    }
  }
  L.push("bare Chinese bypassing the dictionaries (" + res.bypass.length + ") — entry zh text written raw without a translator call");
  let shown = 0;
  for (const b of res.bypass) {
    if (shown++ >= 80) { L.push("  … and " + (res.bypass.length - shown + 1) + " more"); break; }
    L.push("  " + b.site + ":" + b.line + "  " + b.keys.slice(0, 3).map(k => clip(k, 30)).join(", ") + (b.keys.length > 3 ? " +" + (b.keys.length - 3) : "") + "  «" + clip(b.text, 36) + "»");
  }
  L.push("");
  L.push("dead total: " + res.deadTotal + (res.deadTotal ? " — review manually; nothing is auto-deleted." : ""));
  return L.join("\n");
}

function main() {
  const argv = process.argv.slice(2);
  let root = path.resolve(__dirname, "..");
  let strict = false;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--root") root = path.resolve(argv[++i]);
    else if (argv[i] === "--strict") strict = true;
  }
  const res = analyze(root);
  console.log(renderReport(res));
  if (strict && res.deadTotal > 0) process.exitCode = 1;
}

module.exports = { analyze, renderReport, findObjectLiteral, loadDictionaries, DICTIONARIES };

if (require.main === module) main();
