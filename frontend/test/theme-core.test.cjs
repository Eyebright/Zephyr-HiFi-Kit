"use strict";

// 阶段 D (方案 §2/§5): core/theme — the shared appearance kernel. Both mount
// points (the console's classic app.js and the Svelte theme island) drive this
// same module, so the cycle order, storage key, colour map and event shape can
// never drift. Pure and injectable by design: everything runs in a plain vm.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "..", "..", "internal", "web", "assets");
const source = fs.readFileSync(path.join(__dirname, "..", "..", "frontend", "packages", "core", "theme.js"), "utf8");
const served = fs.readFileSync(path.join(assets, "theme.js"), "utf8");

function load() {
  const context = vm.createContext({ console, Object, Array, Math, JSON, String });
  vm.runInContext(served, context, { filename: "theme.js" });
  return context.ThemeCore;
}

const store = map => ({
  getItem: k => (map.has(k) ? map.get(k) : null),
  setItem: (k, v) => { map.set(k, String(v)); },
  throws: false
});

test("theme.js ships verbatim through the core step", () => {
  assert.equal(served, source, "the served theme.js is the byte-identical core copy");
});

test("the preference algebra matches the A4 contract exactly", () => {
  const T = load();
  assert.deepEqual([...T.THEME_MODES], ["auto", "light", "dark"]);
  assert.equal(T.THEME_KEY, "zephyr-theme");
  // auto -> light -> dark -> auto, same arithmetic as the old app.js line.
  assert.equal(T.nextPreference("auto"), "light");
  assert.equal(T.nextPreference("light"), "dark");
  assert.equal(T.nextPreference("dark"), "auto");
  assert.equal(T.nextPreference("bogus"), "light", "an out-of-set preference re-enters the cycle at auto's successor");
  assert.equal(T.resolve("auto", "light"), "light", "auto follows the system");
  assert.equal(T.resolve("dark", "light"), "dark", "an explicit choice ignores the system");
  assert.equal(T.metaColor("light"), "#f6f4ef");
  assert.equal(T.metaColor("dark"), "#080a0e");
  assert.equal(T.metaColor("weird"), "#080a0e", "unknown never leaks a bright meta on a dark fallback");
  assert.equal(T.labelKey("auto"), "core.themeAuto");
  assert.equal(T.labelKey("light"), "core.themeLight");
  assert.equal(T.labelKey("dark"), "core.themeDark");
});

test("storage is optional and hostile storage cannot throw the UI", () => {
  const T = load();
  assert.equal(T.readPreference(undefined), "auto");
  assert.equal(T.readPreference(store(new Map([["zephyr-theme", "light"]]))), "light");
  assert.equal(T.readPreference(store(new Map([["zephyr-theme", "neon"]]))), "auto", "an unknown stored value falls back");
  const hostile = { getItem() { throw new Error("private mode"); }, setItem() { throw new Error("quota"); } };
  assert.equal(T.readPreference(hostile), "auto");
  assert.equal(T.writePreference(hostile, "dark"), false, "a failed save is reported, not thrown");
  const st = store(new Map());
  assert.equal(T.writePreference(st, "dark"), true);
  assert.equal(st.getItem("zephyr-theme"), "dark");
});

test("applyTo paints both attributes plus the meta and returns the announced pair", () => {
  const T = load();
  const attrs = {};
  const metas = {};
  const root = { setAttribute: (k, v) => { attrs[k] = v; } };
  const meta = { setAttribute: (k, v) => { metas[k] = v; } };
  const d = T.applyTo(root, meta, "auto", "light");
  // Cross-realm object literals compare field-wise (vm prototypes differ).
  assert.deepEqual({ preference: d.preference, effective: d.effective }, { preference: "auto", effective: "light" });
  assert.deepEqual(attrs, { "data-theme": "light", "data-theme-pref": "auto" });
  assert.equal(metas.content, "#f6f4ef");
  // Survives missing surfaces (no meta on a bare kiosk document).
  const d2 = T.applyTo(null, null, "dark", "light");
  assert.deepEqual({ preference: d2.preference, effective: d2.effective }, { preference: "dark", effective: "dark" });
});

test("app.js and the island shell both ride the kernel — one contract", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /const THEME_KEY = ThemeCore\.THEME_KEY;/, "app.js reads constants from the kernel");
  assert.match(app, /ThemeCore\.applyTo\(/, "app.js paints through the kernel");
  assert.match(app, /ThemeCore\.nextPreference\(themePreference\(\)\)/, "the cycle order comes from the kernel");
  assert.doesNotMatch(app, /preference === "auto" \? themeSystem\(\) : preference/, "no inline resolve left to drift");
  assert.doesNotMatch(app, /THEME_MODES = \["auto"/, "the mode list lives in one place only");
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  const at = n => index.indexOf('src="/' + n + '"');
  // 阶段 D2c 子轮二：/spectrum.js 退出同步链（引擎随 /dist/islands.js 携带）。原来这句
  // 比的是「spectrum 在 theme 之前」，脚本一退役 indexOf 就返回 -1，比较会空转成永真——
  // 所以改成双向钉：链条里不许回潮，底座剩下的 realtime → api → theme → app 照旧相邻。
  assert.equal(at("spectrum.js"), -1, "the retired /spectrum.js classic copy must not come back into the load chain");
  assert.ok(at("realtime.js") > -1 && at("api.js") > at("realtime.js")
    && at("theme.js") > at("api.js") && at("theme.js") < at("app.js"),
    "theme.js loads with the core trunk, before app.js");
  assert.ok(at("app.js") < at("dist/islands.js"), "islands mount after the console they extend");
  assert.match(index, /<link rel="stylesheet" href="\/dist\/islands\.css">/, "the island styles ship as one precached sheet");
  assert.match(index, /<zephyr-theme-toggle><\/zephyr-theme-toggle>/, "the topbar button is the island's mount seam");
  assert.doesNotMatch(index, /id="top-theme"/, "the old hand-written button is retired");
});

test("the island keeps the exact DOM contract the specs and CSS expect", () => {
  const comp = fs.readFileSync(path.join(__dirname, "..", "..", "frontend", "packages", "ui", "ThemeToggle.svelte"), "utf8");
  assert.match(comp, /class="icon-btn" id="top-theme"[\s\S]*data-act="theme-cycle"/, "same id, classes and delegated action");
  for (const cls of ["theme-ic-auto", "theme-ic-light", "theme-ic-dark"]) {
    assert.ok(comp.includes(cls), "the " + cls + " icon variant is preserved for the [data-theme-pref] CSS switch");
  }
  assert.match(comp, /data-i18n-title="core\.theme"/, "the dictionary hooks stay on the element");
  assert.match(comp, /hasThemeHost\(\)/, "the island defers to the console engine when present (no double cycle)");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.match(sw, /"\/theme\.js", "\/app\.js", "\/dist\/islands\.js", "\/dist\/islands\.css"/, "the offline shell precaches the kernel and the island bundle");
});
