"use strict";
// Unit tests for scripts/i18n-deadkeys.cjs — run with:
//   node --test scripts/i18n-deadkeys.test.cjs
// Fixtures are minimal throwaway repos in a temp directory; they exercise the
// three behaviours the audit promises: a key pinned only inside a *.test.cjs
// assertion counts as used, bare Chinese that bypasses a translator call is
// reported, and a namespace whose keys can be composed dynamically puts its
// unmatched keys into the "cannot judge" bucket instead of the dead list.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const audit = require("./i18n-deadkeys.cjs");

function fixture(files) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "i18n-deadkeys-"));
  for (const [rel, body] of Object.entries(files)) {
    const full = path.join(root, rel);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, body, "utf8");
  }
  return root;
}

const appDict = entries =>
  '"use strict";\r\nI18n.register("app", ' + entries + ");\r\n";

test("key pinned inside a cjs test assertion is not dead; CRLF dictionaries parse", () => {
  const root = fixture({
    "internal/web/assets/i18n-app.js": appDict(`{
      alpha: ["阿尔法完整文案", "阿爾法", "Alpha copy"],
      beta: ["贝塔完整文案", "貝塔", "Beta copy"]
    }`),
    "internal/web/assets/app.js": 'const title = "静态标题文字内容";\n',
    "internal/web/some.test.cjs": 'assert.match(rendered, /alpha/); // the console pins "alpha" by key\n',
  });
  const res = audit.analyze(root, { bypass: false });
  const app = res.namespaces.find(n => n.ns === "app");
  assert.ok(app, "app namespace parsed from a CRLF dictionary");
  assert.equal(app.total, 2);
  assert.deepEqual(app.dead.map(d => d.key), ["beta"]);
  fs.rmSync(root, { recursive: true, force: true });
});

test("bare Chinese equal to an entry value outside a translator call is reported", () => {
  const root = fixture({
    "internal/web/assets/i18n-app.js": appDict(`{
      gamma: ["正在预览完整文本内容", "預覽", "Preview"],
      delta: ["刷新完整状态", "重新整理", "Refresh"]
    }`),
    "internal/web/assets/app.js": [
      'const banner = "<span>正在预览完整文本内容</span>";',
      'function render() { return esc(appH("delta")); }',
    ].join("\n") + "\n",
  });
  const res = audit.analyze(root);
  const bypassed = res.bypass.flatMap(b => b.keys);
  assert.ok(bypassed.includes("app.gamma"), "raw Chinese copy in a template is flagged");
  assert.ok(!bypassed.includes("app.delta"), "text reached through appH() is not flagged");
  const app = res.namespaces.find(n => n.ns === "app");
  assert.deepEqual(app.dead, [], "the bypassed copy still counts as usage evidence");
  fs.rmSync(root, { recursive: true, force: true });
});

test("dynamically composed keys land in the cannot-judge bucket, never in dead", () => {
  const root = fixture({
    "internal/web/assets/i18n-app.js": appDict(`{
      epsilon: ["某些完整动态文案", "動態", "Dynamic copy"],
      zeta: ["另一个完整文案", "另一個", "Other copy"]
    }`),
    // app.js:14-style wrapper definition is canonical and must not mark…
    "internal/web/assets/app.js": [
      'const appT = (key, params) => I18n.t("app." + key, params);',
      'items.forEach(k => appT(k, {}));', // …but this pass-through does
      'render(appT("zeta"));',
    ].join("\n") + "\n",
  });
  const res = audit.analyze(root, { bypass: false });
  const app = res.namespaces.find(n => n.ns === "app");
  assert.equal(app.dead.length, 0, "no dead verdict while keys can be composed at runtime");
  assert.deepEqual(app.unknown.map(u => u.key), ["epsilon"]);
  assert.ok(app.unknown[0].reasons.some(r => r.includes("appT")));
  fs.rmSync(root, { recursive: true, force: true });
});
