"use strict";

// 构建步骤序的常驻钉子（2027-01-01，复盘 §三-6 的修复面）。
// steps-i18n 的 settings boot/admin 归类以 internal/web/assets/** 为判定语料，
// 其中包含 dist/islands.js——岛包自身就是词条引用方。若 i18n 跑在 vite 之前，
// 单次构建读到的是上一轮入库的岛产物，岛载词条的归类要到第二次构建才收敛固定点；
// --idempotent 的双跑机制只会掩盖这个耦合（两轮各自收敛后彼此一致），不会暴露它。
// 因此顺序契约是：vite 必须先于 i18n，sw 恒为最后（它哈希的全部资产都已在盘上）。

const test = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");

test("the pipeline runs vite before i18n and sw last", async () => {
  const { pathToFileURL } = require("node:url");
  const { steps } = await import(pathToFileURL(path.join(__dirname, "..", "tools", "steps.mjs")).href);
  const names = steps.map(s => s.name);
  assert.deepEqual(names, ["tokens", "core", "vite", "i18n", "sw"],
    "step order changed — i18n must stay after vite (island-corpus classification) and sw must stay last (hashes everything)");
});
