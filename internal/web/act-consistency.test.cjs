"use strict";

/* F6 guardrail: static ACT/CHG consistency (产品UE-UI分析与改进方案 6.4/F6, 6.5).

   Unknown data-act / data-change keys are silently ignored by the dispatchers
   (app.js onClick: `const fn = ACT[el.dataset.act]; if (!fn) return;`), so orphan
   producers and orphan handlers both accumulate unnoticed. This test statically
   parses every producer string in assets/**.js|html and every ACT/CHG
   registration site, then asserts both directions:

     A. every producer key has a registered handler;
     B. every registered handler has a producer (attribute producer, prefix
        expansion, or a quoted-literal reference outside its registry block —
        the latter covers call-site arguments of template helpers such as
        settingsBtn(action), tile(act), trackRow({rowAct}), ovRetry(act) and
        the data-legacy bridge, see below).

   Registration sites parsed (must stay in sync if new ones appear):
     ACT: app.js `const ACT = {` main literal + Object.assign(ACT,{…}) in
          app.js (2x), controller.js, experience.js, favorites.js,
          library-browser.js, play-access.js, settings.js, terminal-center.js,
          terminal-install.js, topology.js; plus direct `ACT["k"] =` assigns.
     CHG: app.js `const CHG = {` + Object.assign(CHG,{…}) in app.js,
          experience.js, library-browser.js, settings.js; plus direct
          `CHG["k"] =` assigns (app.js album-track-sel, terminal-center.js
          tc-dev-dsd / tc-task-filter).

   Legal exceptions, explicitly whitelisted:

   1. DYNAMIC_SITES — template-literal producers whose value is interpolated at
      runtime (`data-act="${action}"` etc.). The concrete keys travel as quoted
      literals in helper call sites and are matched by the reference fallback;
      ternary templates (`${n.authorized ? "node-revoke" : "node-auth"}`) have
      their embedded literals harvested as producers. The whitelist is pinned:
      a new interpolation site fails the test until it is reviewed here.

   2. PREFIX_PRODUCERS — `data-change="${prefix}-volume"` and
      `data-act="${prefix}-device-pick"` are string-concatenated, so neither the
      attribute scan nor the literal fallback sees the final keys. Verified call
      sites: volumePopoverHtml()/devicePopoverHtml()/paintDeviceMenu() are
      invoked with prefix "pb" (player bar, app.js) and "ply" (full player,
      app.js playerShell → paintPlayerLive), producing exactly the four keys
      listed below. NOTE: this is why "ply-device-pick" is NOT an orphan even
      though 方案 6.2 listed it as one — the doc's static scan missed the
      `${prefix}-` expansion.

   3. data-legacy bridge — settings.js settingsMountAction() dispatches
      `ACT[ds.legacy]` for the six mount keys produced via the settingsBtn
      `data-legacy="${esc(opts.legacy)}"` attribute. Those keys are legitimately
      consumed without a matching data-act producer; the whitelist array in
      settings.js is asserted against the ACT registry below.

   4. terminal-center.js wraps a fixed list of ACT/CHG keys with an admin/epoch
      guard (`const run = ACT[action]; ACT[action] = …`). Every wrapped key must
      exist in the registry, otherwise the wrapper installs a dispatcher that
      calls undefined.
*/

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const assets = path.join(__dirname, "assets");
const files = fs.readdirSync(assets).filter(f => /\.(js|html)$/.test(f));
const sources = new Map(files.map(f => [f, fs.readFileSync(path.join(assets, f), "utf8")]));
const lineOf = (text, idx) => text.slice(0, idx).split("\n").length;

/* ---------- attribute value parser (handles ${…} nesting and inner quotes) ---------- */
function parseAttrValue(src, start, quote) {
  let depth = 0, i = start, out = "";
  while (i < src.length) {
    const c = src[i];
    if (depth === 0 && c === quote) break;
    if (c === "$" && src[i + 1] === "{") { depth++; out += "${"; i += 2; continue; }
    if (depth > 0) {
      if (c === "{") depth++;
      else if (c === "}") { depth--; if (depth === 0) { out += "}"; i++; continue; } }
    }
    out += c; i++;
  }
  return out;
}

/* ---------- registry parsing ---------- */
function blockEnd(src, openIdx) {
  let depth = 0;
  for (let i = openIdx; i < src.length; i++) {
    const c = src[i];
    if (c === "{") depth++;
    else if (c === "}") { depth--; if (depth === 0) return i; }
    else if (c === '"' || c === "'" || c === "`") {
      const q = c; i++;
      while (i < src.length && src[i] !== q) { if (src[i] === "\\") i++; i++; }
    }
  }
  return src.length;
}
// Object-literal keys at brace depth 1 (handler bodies nested deeper are ignored).
function depth1Keys(block) {
  const keys = [];
  let depth = 0;
  for (let i = 0; i < block.length; i++) {
    const c = block[i];
    if (c === "{") { depth++; continue; }
    if (c === "}") { depth--; continue; }
    if (c === '"' || c === "'" || c === "`") {
      const q = c, start = i; i++;
      while (i < block.length && block[i] !== q) { if (block[i] === "\\") i++; i++; }
      if (q === '"' && depth === 1) {
        let j = i + 1;
        while (j < block.length && /\s/.test(block[j])) j++;
        if (block[j] === ":") keys.push(block.slice(start + 1, i));
      }
    }
  }
  return keys;
}
const registry = { ACT: new Map(), CHG: new Map() };
const registrySpans = []; // definition spans excluded from the reference fallback
for (const f of files.filter(x => x.endsWith(".js"))) {
  const src = sources.get(f);
  const blocks = [
    [/const ACT = \{/g, "ACT"], [/Object\.assign\(ACT, ?\{/g, "ACT"],
    [/const CHG = \{/g, "CHG"], [/Object\.assign\(CHG, ?\{/g, "CHG"]
  ];
  for (const [re, bucket] of blocks) {
    re.lastIndex = 0;
    let m;
    while ((m = re.exec(src))) {
      const open = m.index + m[0].length - 1, close = blockEnd(src, open);
      registrySpans.push({ file: f, from: m.index, to: close + 1 });
      for (const key of depth1Keys(src.slice(open, close + 1))) {
        if (!registry[bucket].has(key)) registry[bucket].set(key, []);
        registry[bucket].get(key).push(`${f}:${lineOf(src, m.index)}`);
      }
    }
  }
  const direct = /\b(ACT|CHG)\["([a-z0-9-]+)"\]\s*=/g;
  let m;
  while ((m = direct.exec(src))) {
    if (!registry[m[1]].has(m[2])) registry[m[1]].set(m[2], []);
    registry[m[1]].get(m[2]).push(`${f}:${lineOf(src, m.index)}(assign)`);
  }
}

/* ---------- producer parsing ---------- */
const producers = { ACT: new Map(), CHG: new Map() };
const dynamicSites = [];
function addProducer(bucket, key, where) {
  if (!producers[bucket].has(key)) producers[bucket].set(key, []);
  producers[bucket].get(key).push(where);
}
const attrRe = /data-(act|change|settings-form|experience-form)=(["'])/g;
for (const f of files) {
  const src = sources.get(f);
  attrRe.lastIndex = 0;
  let m;
  while ((m = attrRe.exec(src))) {
    const attr = m[1];
    // data-settings-form / data-experience-form are submitted through ACT
    // (settings.js settingsFormSubmitted, experience.js experienceFormSubmitted).
    const bucket = attr === "change" ? "CHG" : "ACT";
    const value = parseAttrValue(src, m.index + m[0].length, m[2]);
    const site = `${f}:${lineOf(src, m.index)}`;
    if (value.includes("${")) {
      dynamicSites.push(`${f} data-${attr}="${value}"`);
      // Ternary/select templates carry their concrete keys as inner literals.
      const lit = /"([a-z0-9][a-z0-9-]*)"/gi;
      let lm;
      while ((lm = lit.exec(value))) addProducer(bucket, lm[1], `${site}(embedded)`);
    } else if (/^[a-z0-9-]+$/i.test(value)) addProducer(bucket, value, site);
  }
  const dataset = /dataset\.(act|change)\s*=\s*"([a-z0-9-]+)"/g;
  while ((m = dataset.exec(src))) addProducer(m[1] === "change" ? "CHG" : "ACT", m[2], `${f}:${lineOf(src, m.index)}(dataset)`);
  const setAttr = /setAttribute\(\s*"data-(act|change)"\s*,\s*"([a-z0-9-]+)"/g;
  while ((m = setAttr.exec(src))) addProducer(m[1] === "change" ? "CHG" : "ACT", m[2], `${f}:${lineOf(src, m.index)}(setAttribute)`);
}

/* Whitelist 2: keys assembled as `${prefix}-…`; verified call sites listed above. */
const PREFIX_PRODUCERS = {
  CHG: ["pb-volume", "ply-volume"],          // volumePopoverHtml(prefix = "pb") ← app.js player bar + playerShell("ply")
  ACT: ["pb-device-pick", "ply-device-pick"] // paintDeviceMenu(prefix) ← app.js:1223 ("pb") + app.js:4866 ("ply")
};
for (const bucket of ["ACT", "CHG"]) {
  for (const key of PREFIX_PRODUCERS[bucket]) addProducer(bucket, key, "app.js(prefix template)");
}

/* Whitelist 1: pinned set of runtime-interpolated producer sites. */
const DYNAMIC_SITES = [
  'app.js data-act="${esc(opts.back.act)}"',       // viewError back button ← call sites pass literal act names
  'app.js data-act="${esc(link.act)}"',            // KPI link cards
  'app.js data-act="${act}"',                      // ovRetry(act = "ov-retry"), tile(act, …), queue jump row
  'app.js data-change="${prefix}-volume"',         // → PREFIX_PRODUCERS
  'app.js data-act="${prefix}-device-pick"',       // → PREFIX_PRODUCERS
  'app.js data-change="${esc(opts.selectEvent)}"', // trackRow select checkbox ← "lb-select"/"album-track-sel"
  'app.js data-act="${esc(opts.rowAct)}"',         // trackRow actions ← "album-track-play"
  'experience.js data-act="${action}"',            // xpButton helper
  'favorites.js data-act="${action}"',             // favoriteTabs helper
  'play-access.js data-act="${action}"',           // play-access button helper
  'settings.js data-act="${esc(action)}"',         // settingsBtn helper (+ data-legacy bridge, whitelist 3)
  'terminal-center.js data-act="${n.authorized ? "node-revoke" : "node-auth"}"',
  'library-browser.js data-act="${LB.searchOpen ? "lb-search" : "lb-search-toggle"}"', // phone magnifier: open, then submit
  'terminal-center.js data-act="${act}"',          // tcActionBtn helper
  'topology.js data-act="${n.authorized ? "node-revoke" : "node-auth"}"'
];

/* Reference fallback for direction B: a quoted "key" literal anywhere outside
   the registration blocks (helper call-site arguments, dispatch tables, direct
   ACT["k"]() calls, the data-legacy whitelist array). */
function referencedOutsideRegistry(key) {
  const needle = `"${key}"`;
  for (const f of files) {
    const src = sources.get(f);
    let idx = 0;
    while ((idx = src.indexOf(needle, idx)) !== -1) {
      const inRegistry = registrySpans.some(r => r.file === f && idx >= r.from && idx < r.to);
      if (!inRegistry) return `${f}:${lineOf(src, idx)}`;
      idx += needle.length;
    }
  }
  return "";
}

test("every data-act/data-change producer has a registered handler", () => {
  const missing = [];
  for (const bucket of ["ACT", "CHG"]) {
    for (const [key, sites] of producers[bucket]) {
      if (!registry[bucket].has(key)) missing.push(`${bucket} "${key}" produced at ${sites.join(", ")} has no handler`);
    }
  }
  assert.deepEqual(missing, [], "producers without handlers (typos or removed handlers):\n" + missing.join("\n"));
});

test("every registered ACT/CHG handler has a producer", () => {
  const orphans = [];
  for (const bucket of ["ACT", "CHG"]) {
    for (const [key, sites] of registry[bucket]) {
      if (producers[bucket].has(key)) continue;
      const ref = referencedOutsideRegistry(key);
      if (!ref) orphans.push(`${bucket} "${key}" registered at ${sites.join(", ")} is never produced`);
    }
  }
  assert.deepEqual(orphans, [], "orphan handlers (dead code, remove per F1):\n" + orphans.join("\n"));
});

test("interpolated producer sites match the reviewed whitelist", () => {
  const seen = new Set(dynamicSites);
  const expected = new Set(DYNAMIC_SITES);
  const unreviewed = [...seen].filter(s => !expected.has(s));
  const gone = [...expected].filter(s => !seen.has(s));
  assert.deepEqual(unreviewed, [], "new dynamic data-act/data-change site(s): review and add to DYNAMIC_SITES");
  assert.deepEqual(gone, [], "whitelisted dynamic site(s) no longer exist: prune DYNAMIC_SITES");
});

test("the data-legacy mount bridge keys stay registered in ACT", () => {
  // settings.js settingsMountAction(): `["lib-scan", …].includes(ds.legacy)` then `ACT[ds.legacy]`.
  const src = sources.get("settings.js");
  const m = src.match(/\[("lib-[a-z-]+?"(?:,\s*"lib-[a-z-]+?"?)+)\]\.includes\(ds\.legacy\)/);
  assert.ok(m, "the data-legacy whitelist array in settings.js must keep its literal form");
  const keys = m[1].split(",").map(s => s.trim().replace(/"/g, ""));
  assert.ok(keys.length >= 6, "expected the six legacy mount keys, got " + keys.join(","));
  for (const key of keys) assert.ok(registry.ACT.has(key), `legacy bridged ACT key "${key}" lost its handler`);
});

test("terminal-center guard wrappers only wrap registered keys", () => {
  const src = sources.get("terminal-center.js");
  for (const [bucket, re] of [["ACT", /for \(const action of \[([^\]]+)\]\) \{\s*const run = ACT\[action\]/], ["CHG", /for \(const change of \[([^\]]+)\]\) \{\s*const run = CHG\[change\]/]]) {
    const m = src.match(re);
    assert.ok(m, `the ${bucket} wrapper loop must keep its literal list form`);
    const keys = m[1].split(",").map(s => s.trim().replace(/^"|"$/g, "")).filter(Boolean);
    for (const key of keys) assert.ok(registry[bucket].has(key), `${bucket} wrapper list references unregistered key "${key}"`);
  }
});
