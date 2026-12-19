"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");

function harness(base = "") {
  const calls = [], elements = new Map();
  const context = {
    URL, URLSearchParams, AbortController, console, ZEPHYR_CONFIG: { serverBase: base },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    location: { origin: "http://localhost", protocol: "http:", host: "localhost" }, navigator: {},
    document: { addEventListener() {}, querySelector: key => elements.get(key) || null, querySelectorAll: () => [], hidden: false },
    fetch: async (url, options = {}) => { calls.push({ url, options }); return { ok: true, text: async () => "{}", json: async () => ({}) }; }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "app.js", "controller.js"]) vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context, { filename: file });
  return { calls, elements, run: code => vm.runInContext(code, context) };
}
test("server base defaults to same origin and supports an explicit server/prefix", async () => {
  for (const [input, expected] of [["", ""], ["https://music.example:8443/kit/", "https://music.example:8443/kit"]]) {
    const h = harness(input);
    await h.run('api("GET", "/tracks"); rootJson("/metrics/server"); apiForm("/apps/import", {});');
    assert.deepEqual(h.calls.map(c => c.url), [expected + "/api/v1/tracks", expected + "/metrics/server", expected + "/api/v1/apps/import"]);
    assert.equal(h.run('coverURL("a/b?x", 384)'), expected + "/api/v1/covers/a%2Fb%3Fx/384");
    h.run('download("/keys/trust-root.asc")');
    assert.equal(h.run("window.location.href"), expected + "/api/v1/keys/trust-root.asc");
    assert.equal(h.run('serverBase()'), expected || "http://localhost");
    assert.ok(h.calls.every(c => c.options.credentials !== "include"), "URL refactoring must not silently enable cross-origin cookies");
  }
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
test("phone bottom nav leads to playlists and mirrors only the active library tab", () => {
  const h = harness();
  const root = { setAttribute() {}, contains: () => false, querySelector: () => null, innerHTML: "" };
  h.elements.set("#controller-nav", root);
  const targets = () => [...root.innerHTML.matchAll(/data-target="([^"]+)"/g)].map(m => m[1]);
  const current = () => [...root.innerHTML.matchAll(/data-target="([^"]+)"[^>]*aria-current="page"/g)].map(m => m[1]);
  h.run('S.view = "overview"; S.libTab = "albums"; controllerNav();');
  assert.deepEqual(targets(), ["overview", "library", "devices", "playlists"]);
  assert.deepEqual(current(), ["overview"]);
  h.run('S.view = "library"; S.libTab = "albums"; controllerNav();');
  assert.deepEqual(current(), ["library"]);
  h.run('S.libTab = "playlists"; controllerNav();');
  assert.deepEqual(current(), ["playlists"]);
  assert.match(root.innerHTML, /data-target="playlists"[^>]*>.*播放列表/s);
  assert.ok(!/data-target="cast"/.test(root.innerHTML), "the cast tab must be gone from the bottom nav");
  h.run('globalThis.opened = []; globalThis.toggleExperienceNav = () => {}; globalThis.openLibraryTab = t => { opened.push(t); return Promise.resolve(); };');
  h.run('ACT["controller-nav"]({ target: "playlists" });');
  h.run('ACT["controller-nav"]({ target: "library" });');
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(opened)")), ["playlists", "albums"]);
  assert.equal(h.run('typeof ACT["controller-cast"]'), "undefined");
});
