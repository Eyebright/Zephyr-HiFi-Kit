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
  assert.match(app, /fetch\(API_BASE \+ "\/keys\/trust-root.asc"\)/);
  assert.match(fs.readFileSync(path.join(assets, "settings.js"), "utf8"), /fetch\(API_BASE \+ "\/settings\/backup"/);
  const h = harness("https://music.example");
  assert.match(h.run('coverArt("a", "b", "thumb", 22, "abc")'), /src="https:\/\/music.example\/api\/v1\/covers\/abc\//);
});
test("device list escapes labels, distinguishes offline outputs and never exposes management", () => {
  const h = harness();
  const root = { dataset: {}, innerHTML: "", contains: () => false };
  h.elements.set("#controller-devices-list", root);
  h.run(`S.view="devices"; PB.loaded=true; PB.nodes=[{node_id:"n",alias:"<img onerror=alert(1)>",status:"online",authorized:true}];
    PB.registry=[{device_key:"n::default",node_id:"n",hw:"default",name:"Living room",present:true,online:true,enabled:true},
      {device_key:"n::usb",node_id:"n",hw:"usb",name:"Offline DAC",present:true,online:false,enabled:true}];
    PB.devices=[PB.registry[0]]; PB.deviceKey="n::default"; paintControllerDevices();`);
  assert.match(root.innerHTML, /&lt;img onerror=alert\(1\)&gt;/);
  assert.match(root.innerHTML, /已授权/);
  assert.doesNotMatch(root.innerHTML, /未授权/);
  h.run('PB.nodes[0].authorized=false;paintControllerDevices()');
  assert.match(root.innerHTML, /未授权/);
  assert.match(root.innerHTML, /aria-pressed="true"/);
  assert.match(root.innerHTML, /data-device-key="n::usb"[^>]+ disabled/);
  assert.doesNotMatch(root.innerHTML, /data-act="(?:settings|tc-|node-delete|authorize)/);
  h.run('S.search="nonexistent";paintControllerDevices()');
  assert.match(root.innerHTML, /没有匹配的设备/);
  h.run('PB.devicesError=true;paintControllerDevices()');
  assert.match(root.innerHTML, /无法读取设备状态/);
  assert.doesNotMatch(root.innerHTML, /data-act="controller-device"/);
});
test("empty devices and no-output terminals are honest states", () => {
  const h = harness(), root = { dataset: {}, innerHTML: "", contains: () => false };
  h.elements.set("#controller-devices-list", root);
  h.run('S.view="devices"; PB.loaded=true; paintControllerDevices()');
  assert.match(root.innerHTML, /尚无播放设备/);
  h.run('PB.nodes=[{node_id:"n",alias:"Terminal",status:"offline"}];paintControllerDevices()');
  assert.match(root.innerHTML, /尚无可用音频输出/);
});
