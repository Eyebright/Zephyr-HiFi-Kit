"use strict";

// ui/host.js 五访问器的正负路径单测（2027-01-01，计划 P0-3 附带项）。
// 组件级行为按既定口径交给 Playwright（theme/voice/nav/library 已有 36 例屏幕契约），
// 但 host.js 这段"岛到经典主干的唯一桥"此前只有 e2e 的间接覆盖——负路径（底座缺席时
// 抛错还是退化、自由名 vs globalThis 的探测顺序）恰好是不会在 happy path e2e 里露头的
// 那半边。这里在纯 node 进程里跑：ESM 的裸标识符查找最终落到全局对象属性，
// 所以摆弄 globalThis 就能复现访问器面对的两世界形态（classic 词法绑定在生产页面里
// 同样经由「自由名先命中全局词法环境」的等价路径，探测顺序不变）。

const test = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const { pathToFileURL } = require("node:url");

async function loadHost() {
  const host = await import(pathToFileURL(path.join(__dirname, "..", "packages", "ui", "host.js")).href + "?t=" + process.pid);
  return host;
}

function withGlobals(patches, fn) {
  const keys = Object.keys(patches);
  const saved = keys.map(k => (k in globalThis ? { k, v: globalThis[k], had: true } : { k, had: false }));
  for (const k of keys) {
    if (patches[k] === undefined) delete globalThis[k];
    else globalThis[k] = patches[k];
  }
  try { return fn(); } finally {
    for (const s of saved) {
      if (s.had) globalThis[s.k] = s.v;
      else delete globalThis[s.k];
    }
  }
}

test("themeCore fails loudly when the base is not loaded", async () => {
  const host = await loadHost();
  withGlobals({ ThemeCore: undefined }, () => {
    assert.throws(() => host.themeCore(), /ThemeCore is not loaded/);
  });
  const fake = { LIGHT_QUERY: "(x)" };
  withGlobals({ ThemeCore: fake }, () => {
    assert.equal(host.themeCore(), fake);
  });
});

test("hasThemeHost tracks the console's own engine", async () => {
  const host = await loadHost();
  withGlobals({ themeCycle: undefined }, () => assert.equal(host.hasThemeHost(), false));
  withGlobals({ themeCycle: () => {} }, () => assert.equal(host.hasThemeHost(), true));
  withGlobals({ themeCycle: "not-a-function" }, () => assert.equal(host.hasThemeHost(), false));
});

test("i18nEngine resolves the dictionary and degrades to null", async () => {
  const host = await loadHost();
  withGlobals({ I18n: undefined }, () => assert.equal(host.i18nEngine(), null));
  const fake = { t: () => "x" };
  withGlobals({ I18n: fake }, () => assert.equal(host.i18nEngine(), fake));
});

test("actRegistry and appState read the trunk registries without inventing substitutes", async () => {
  const host = await loadHost();
  withGlobals({ ACT: undefined, S: undefined }, () => {
    assert.equal(host.actRegistry(), null);
    assert.equal(host.appState(), null, "shells without app.js must degrade to 'no state', never a second copy");
  });
  const ACT = { "theme-cycle": () => {} };
  const S = { view: "overview" };
  withGlobals({ ACT, S }, () => {
    assert.equal(host.actRegistry(), ACT);
    assert.equal(host.appState(), S);
  });
});

test("iconSvg falls back to empty markup and forwards the size default", async () => {
  const host = await loadHost();
  withGlobals({ icon: undefined }, () => assert.equal(host.iconSvg("music"), ""));
  const seen = [];
  withGlobals({ icon: (n, s, c) => { seen.push([n, s, c]); return "<svg/>"; } }, () => {
    assert.equal(host.iconSvg("music"), "<svg/>");
    assert.equal(host.iconSvg("music", 19, "ic"), "<svg/>");
  });
  assert.deepEqual(seen, [["music", 16, ""], ["music", 19, "ic"]]);
});
