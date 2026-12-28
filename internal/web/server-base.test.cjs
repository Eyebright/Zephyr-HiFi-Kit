"use strict";
// 阶段 D3：本文件从 internal/web/controller.test.cjs 拆出。前四项钉的是服务端基址
// （ZEPHYR_CONFIG.serverBase → api/rootJson/apiForm/coverURL/coverArt/download）与导出失败
// 提示的契约，与手机播放导航无关，只是历史上进过 controller.js 的资产装载表；手机底栏那一
// 项已随 controller.js 一起迁入 zephyr-controller-nav 岛，屏幕级契约改由 e2e/nav.spec.js 钉。
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");

function harness(base = "", status = 200) {
  const calls = [], elements = new Map();
  const anchors = [];
  const context = {
    URL, URLSearchParams, AbortController, console, ZEPHYR_CONFIG: { serverBase: base },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    location: { origin: "http://localhost", protocol: "http:", host: "localhost" }, navigator: {},
    document: {
      addEventListener() {}, querySelector: key => elements.get(key) || null, querySelectorAll: () => [], hidden: false,
      body: { appendChild() {}, removeChild() {} },
      createElement: tag => { const a = { tagName: tag, click() { a.clicked = true; }, remove() { a.removed = true; } }; anchors.push(a); return a; }
    },
    fetch: async (url, options = {}) => { calls.push({ url, options }); return {
      ok: status >= 200 && status < 300, status, headers: { get: () => "application/json" },
      text: async () => "{}", json: async () => ({}), blob: async () => ({ size: 4 })
    }; }
  };
  context.window = context;
  // The blob download path needs object URLs; the fake DOM records the anchor clicks.
  context.URL.createObjectURL = () => "blob:hifihub";
  context.URL.revokeObjectURL = () => {};
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "terminal-ops.js"]) vm.runInContext(assetSource(file), context, { filename: file });
  return { calls, elements, anchors, run: code => vm.runInContext(code, context) };
}
test("server base defaults to same origin and supports an explicit server/prefix", async () => {
  for (const [input, expected] of [["", ""], ["https://music.example:8443/kit/", "https://music.example:8443/kit"]]) {
    const h = harness(input);
    await h.run('api("GET", "/tracks"); rootJson("/metrics/server"); apiForm("/apps/import", {});');
    assert.deepEqual(h.calls.map(c => c.url), [expected + "/api/v1/tracks", expected + "/metrics/server", expected + "/api/v1/apps/import"]);
    assert.equal(h.run('coverURL("a/b?x", 384)'), expected + "/api/v1/covers/a%2Fb%3Fx/384");
    await h.run('download("/keys/trust-root.asc", "trust-root.asc")');
    assert.equal(h.calls.at(-1).url, expected + "/api/v1/keys/trust-root.asc");
    assert.equal(h.anchors.at(-1).download, "trust-root.asc", "the export keeps a real file name");
    assert.equal(h.anchors.at(-1).clicked, true, "the blob hands itself to the browser");
    assert.equal(h.anchors.at(-1).removed, true, "the anchor is taken back out");
    assert.equal(h.run("window.location.href"), undefined, "a failed export must never navigate the page");
    assert.equal(h.run('serverBase()'), expected || "http://localhost");
    assert.ok(h.calls.every(c => c.options.credentials !== "include"), "URL refactoring must not silently enable cross-origin cookies");
  }
});
test("a refused export surfaces a failure toast instead of a silent download", async () => {
  const h = harness("", 500);
  h.run('toast = (msg, kind) => { __seen.push([msg, kind]); }; __seen = [];');
  await h.run('download("/audit/export?format=csv", "audit.csv")');
  assert.equal(JSON.stringify(h.run("globalThis.__seen")), JSON.stringify([[h.run("appT('downloadFailed')"), "err"]]));
  assert.equal(h.anchors.length, 0, "nothing is handed to the browser when the server refuses");
});
test("invalid base configuration fails closed", () => {
  for (const base of ["javascript:alert(1)", "//other.example", "/prefix", "https://user:pass@music.example", "https://music.example/?token=x", "https://music.example/#x", "https://music.example\\other", "https://music.example\n", {}]) assert.throws(() => harness(base));
});
test("all cover rendering and direct downloads use the configured base", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.doesNotMatch(app, /(?:src|srcset)="\/api\//);
  // The only direct fetch left in app.js is the generic api() wrapper; it must keep the base.
  assert.match(app, /fetch\(API_BASE \+ path/);
  assert.match(fs.readFileSync(path.join(assets, "settings.js"), "utf8"), /fetch\(API_BASE \+ "\/settings\/backup"/);
  const h = harness("https://music.example");
  assert.match(h.run('coverArt("a", "b", "thumb", 22, "abc")'), /src="https:\/\/music.example\/api\/v1\/covers\/abc\//);
});