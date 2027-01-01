"use strict";

// G1 判据 2 的常驻预算门（2027-01-01，复盘 §三-1）：首屏同步载荷只降不升。
// D 收尾时点人工测得 288.5KB，此后 1.21–1.25 的功能轮无门可挡，同口径重测已到
// 312KB+——一次性测量挡不住侵蚀，本测试把它变成每轮必跑的棘轮。
//
// 口径（与 bootsize.json 的 _note 一致）：index.html 本体 + 其全部静态同步
// <script src> / <link stylesheet>（仅 .js/.css，图标与 manifest 不计）+ boot
// 写入器以运行期拼接 src 注入的**最重一份**单语词条块。第三项必须显式补上：
// 拼接写法是 D2a 起刻意躲过 web_test.go 提取器与 pwa 预缓存扫描的，静态扫 HTML
// 永远看不见它，漏掉就等于给预算门挖掉 13% 的洞。
//
// 仿 branches.test.cjs 的三段式：防 vacuity、逐资产不多于基线、总量不多于基线。
// 合法增长（如新屏入壳）要连同基线一起显式改判——刷新基线本身就是一次评审。

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const zlib = require("node:zlib");
const path = require("node:path");

const root = path.join(__dirname, "..", "..");
const assetsDir = path.join(root, "internal", "web", "assets");
const baseline = JSON.parse(fs.readFileSync(path.join(__dirname, "bootsize.json"), "utf8"));

const gz = rel => zlib.gzipSync(fs.readFileSync(path.join(assetsDir, rel.replace(/^\//, ""))), { level: 9 }).length;

function measure() {
  const html = fs.readFileSync(path.join(assetsDir, "index.html"), "utf8");
  const refs = [...html.matchAll(/<(?:script[^>]+src|link[^>]+href)="(\/[^"?]+\.(?:js|css))"/g)].map(m => m[1]);
  const found = new Set(["/index.html", ...refs]);
  const assets = {};
  for (const rel of [...found].sort()) assets[rel] = gz(rel);
  const locale = {};
  for (const loc of ["zh-CN", "zh-TW", "en"]) {
    const rel = "/i18n/" + loc + ".js";
    if (fs.existsSync(path.join(assetsDir, "i18n", loc + ".js"))) locale[rel] = gz(rel);
  }
  const worstRel = Object.keys(locale).sort((a, b) => locale[b] - locale[a])[0];
  return { assets, locale, worstRel, total: Object.values(assets).reduce((a, b) => a + b, 0) + (locale[worstRel] || 0) };
}

test("boot payload scan is not vacuous", () => {
  const m = measure();
  // 提取器若被 index.html 的写法变化磨掉，测试会在空集上全绿——先钉住它仍看得见主干与岛包。
  assert.ok(Object.keys(m.assets).length >= 15, "expected at least 15 eager js/css assets, found " + Object.keys(m.assets).length);
  for (const must of ["/app.js", "/dist/islands.js", "/index.html"]) {
    assert.ok(must in m.assets, "eager scan lost " + must);
  }
  assert.ok(Object.keys(m.locale).length === 3, "all three single-locale chunks must be measurable");
});

test("no eager asset grew beyond its bootsize baseline", () => {
  const m = measure();
  for (const [rel, bytes] of Object.entries(m.assets)) {
    const cap = baseline.assets[rel];
    assert.ok(cap !== undefined,
      rel + " entered the synchronous boot surface unannounced (" + bytes + "B gz) — add it to bootsize.json on purpose, not by accident");
    assert.ok(bytes <= cap, rel + " grew: " + bytes + "B gz > baseline " + cap + "B — shrink it or refresh the baseline deliberately");
  }
});

test("single-locale i18n chunks stay within the boot budget", () => {
  const m = measure();
  for (const [rel, bytes] of Object.entries(m.locale)) {
    assert.ok(bytes <= baseline.localeChunks[rel], rel + " grew: " + bytes + "B gz > baseline " + baseline.localeChunks[rel] + "B");
  }
});

test("total boot payload stays at or below the baseline ratchet", () => {
  const m = measure();
  assert.ok(m.total <= baseline.totalGz,
    "boot synchronous payload " + m.total + "B gz exceeds baseline " + baseline.totalGz + "B (worst locale chunk: " + m.worstRel + ")");
});
