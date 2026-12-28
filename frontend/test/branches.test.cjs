"use strict";

// 关口 G1 判据 3 的常驻守卫（方案 §3/§246）：平台分支数不多于阶段 D 前锁定的
// 基线（branches.json）。扫描规则与基线生成时完全一致：只有 *决策点*（if/三元/
// 逻辑短路/switch-case/相等比较/.includes/.test/.match）里引用 UA/平台信号的行
// 才计数；注释、纯字符串文案、CSS 的 -webkit- 前缀都不算。归零不是目标——方案
// 明确保留 iOS/安卓 WebView 的必要兼容，一刀切归零会把兼容代码当违规。

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const root = path.join(__dirname, "..", "..");
const baseline = JSON.parse(fs.readFileSync(path.join(__dirname, "branches.json"), "utf8"));

const SIGNAL = /navigator\.userAgent|navigator\.platform|navigator\.maxTouchPoints|\buserAgent\b|\/iPhone|\/iPad|\/iPod|\/Android|\bMicroMessenger\b|Windows NT|Macintosh|MacIntel|Linux (?:arm|aarch)|webos| CriOS |wkWebView|\bWebView\b|LOAD_NO_CACHE|isIOS|isAndroid|isMobile\b|touchOnly/;
const DECIDE = /\bif\s*\(|\?|\|\||&&|===|!==|\.includes\(|\.test\(|\.match\(|\bcase\b|switch\s*\(/;

function jsFiles(dir) {
  const out = [];
  const abs = path.join(root, dir);
  if (!fs.existsSync(abs)) return out;
  for (const f of fs.readdirSync(abs, { withFileTypes: true })) {
    const p = path.join(abs, f.name);
    if (f.isDirectory()) out.push(...jsFiles(dir + "/" + f.name));
    else if (/\.(js|mjs)$/.test(f.name)) out.push(p);
  }
  return out;
}

function scan() {
  const hits = [];
  for (const dir of baseline.scanned.dirs) {
    for (const file of jsFiles(dir)) {
      const rel = path.relative(root, file).replace(/\\/g, "/");
      const lines = fs.readFileSync(file, "utf8").split("\n");
      lines.forEach((l, i) => {
        if (!SIGNAL.test(l)) return;
        const code = l.replace(/\/\/.*$/, "").replace(/\/\*[\s\S]*?\*\//g, "");
        if (!SIGNAL.test(code) || !DECIDE.test(code)) return;
        hits.push({ file: rel, line: i + 1 });
      });
    }
  }
  return hits;
}

test("platform-branch scan is not vacuous", () => {
  // The scan must still find the known baseline branches; a silent regex break
  // would otherwise turn the guard green for free.
  const hits = scan();
  assert.ok(baseline.gatedDecisions >= 1, "baseline records at least one branch");
  assert.ok(hits.some(h => h.file === "internal/web/assets/pwa.js"), "the pwa.js install-guidance branches are still visible to the scan");
});

test("no platform branch beyond the pre-D baseline", () => {
  const hits = scan();
  const byFile = new Map();
  for (const h of hits) byFile.set(h.file, (byFile.get(h.file) || 0) + 1);
  const baseByFile = new Map();
  for (const h of baseline.hits) baseByFile.set(h.file, (baseByFile.get(h.file) || 0) + 1);
  assert.ok(hits.length <= baseline.gatedDecisions,
    "UA/platform decision points grew: " + hits.length + " > baseline " + baseline.gatedDecisions + " — " + JSON.stringify(hits));
  for (const [file, n] of byFile) {
    assert.ok((baseByFile.get(file) || 0) >= n,
      file + " carries " + n + " gated branch lines, baseline allows " + (baseByFile.get(file) || 0));
  }
});

test("the unified core modules carry zero platform branches", () => {
  // 阶段 A–C 的下沉承诺：底座四件套是四端同一份，不得混入端别判定。
  // 阶段 D2c 子轮二：spectrum.js 的经典服务副本已退役（引擎随 /dist/islands.js 携带），
  // 这里改读它的真身 frontend/packages/core/spectrum.js——扫描对象仍是同一份字节。
  for (const mod of ["internal/web/assets/realtime.js", "internal/web/assets/api.js", "frontend/packages/core/spectrum.js", "internal/web/assets/theme.js", "internal/web/assets/i18n.js"]) {
    const src = fs.readFileSync(path.join(root, mod), "utf8");
    const code = src.split("\n").map(l => l.replace(/\/\/.*$/, "").replace(/\/\*[\s\S]*?\*\//g, "")).join("\n");
    assert.doesNotMatch(code, SIGNAL, mod + " must stay platform-agnostic");
  }
});
