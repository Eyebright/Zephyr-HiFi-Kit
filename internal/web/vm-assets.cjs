"use strict";

// 阶段 D2c（方案 §7）：vm harness 的脚本来源解析。
//
// internal/web 的假 DOM 测试按 index.html 的加载顺序把资产脚本逐个
// vm.runInContext 进同一个 context，因此它们引用的「文件名」是行为契约的一部分。
// 屏岛化之后，个别引擎不再是 internal/web/assets 下的 classic 资产，而是
// frontend/packages 里的岛源码（没有 import/export，仍旧可以当经典脚本求值）。
// 这层映射把这些名字集中在一处：一个屏幕迁进岛包，只需要在这里改一行，
// 九个 harness 仍然加载真源码，而不是退化成桩。

const fs = require("node:fs");
const path = require("node:path");

const assets = path.join(__dirname, "assets");
const ISLAND_SOURCES = {
  // 曲库浏览屏引擎：packages/library/browse.js（zephyr-library-browser 岛；阶段
  // island-library 切块推广轮二起随 shells/web/library.js 单独打成 /dist/island-library.js，
  // boot 不上屏、主干门控按需抓取；harness 仍按此映射装载源码走同步直调形态）。
  "library-browser.js": path.join(__dirname, "..", "..", "frontend", "packages", "library", "browse.js"),
  // 收藏屏引擎：packages/favorites/engine.js（无壳岛，只画主干铺好的 #ov-favorites
  // 与「我喜欢的」页签区域；island-favorites 切块推广起随 shells/web/favorites.js 单独
  // 打成 /dist/island-favorites.js，classic 资产已退役）。
  "favorites.js": path.join(__dirname, "..", "..", "frontend", "packages", "favorites", "engine.js"),
  // 播放器控制台屏幕簇引擎：packages/control/player.js（无壳岛，阶段 D2c 子轮一；
  // island-player 切块先行件起随 shells/web/player.js 单独打成 /dist/island-player.js）。
  // 开屏/绘制/睡眠/队列视口与拖排/加轨/交接簇随第二岛发布，主干调用与 harness
  // 里的老名字（openPlayer、paintPlayerLive、onQueueRowTap 等）都由它尾部
  // Object.assign(globalThis, …) 交还；PLY、QD 与频谱/EQ 段留在 app.js 主干。
  "control-player.js": path.join(__dirname, "..", "..", "frontend", "packages", "control", "player.js"),
  // 频谱画布引擎：packages/core/spectrum.js（阶段 D2c 子轮二，原 /spectrum.js 经典资产）。
  // 它现在随 /dist/islands.js 出屏，服务副本被 steps-core 的豁免清单清掉，但 harness 仍旧
  // 按 index.html 的老名字装载真源码——引擎是纯 IIFE、无模块语法，整段求值即发布
  // globalThis.SpectrumFx。绑定时机：岛模块在浏览器里 import 完引擎就调 plyFxHostBind()，
  // 假 DOM 里没有岛模块执行，所以 app.js 频谱段尾留了一行 typeof 兜底，谁后到谁握手（bind
  // 幂等），harness 因此不需要逐份加调用点。
  "spectrum.js": path.join(__dirname, "..", "..", "frontend", "packages", "core", "spectrum.js")
};

function assetFile(name) {
  return ISLAND_SOURCES[name] || path.join(assets, name);
}

function assetSource(name) {
  const text = fs.readFileSync(assetFile(name), "utf8");
  // 岛源码必须保持「无模块语法」，否则 vm.runInContext 直接 SyntaxError，
  // 九个 harness 会整片红掉。与其让报错停在假 DOM 里，不如在这里点名契约。
  if (ISLAND_SOURCES[name] && /^\s*(?:import|export)[\s{*(]/m.test(text)) {
    throw new Error(`${name}: island engine sources must stay module-syntax-free so the vm harnesses can evaluate them as classic scripts (see the file header)`);
  }
  return text;
}

module.exports = { assets, ISLAND_SOURCES, assetFile, assetSource };
