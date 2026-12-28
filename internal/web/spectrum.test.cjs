"use strict";

// 阶段 C gate for core/spectrum (方案 §4.4): the waterfall/bars/curve canvas
// engine moved out of app.js verbatim. Two things must hold: the optimisations
// the engine exists for are byte-pinned (帧耗时 ±10% rests on the draw path
// being the same code), and a theme switch rebuilds every colour surface while
// the waterfall history strip survives (换主题重绘彻底含历史条带). Behaviour
// under a fake browser is already carried by player-bar.test.cjs, which now
// drives the engine through /spectrum.js; this file pins structure instead.
//
// 阶段 D2c 子轮二（方案 §5/§7）改了两处口径：
//  1. 引擎不再是 internal/web/assets 下的经典资产，真身随 /dist/islands.js 出屏。
//     「逐字节服务副本」的钉法因此改成「包源本体」+「经典链/预缓存里没有回潮」+
//     「岛包产物确实带着它」的双向钉，构建端 steps-core 的豁免点名也钉住。
//  2. app.js 的宿主段从「求值即绑定」改成 plyFxHostBind()（顶层 let 别名保留符号名），
//     绑定入口在生产环境是 islands.js，在 vm harness 是 app.js 段尾那行 typeof 兜底。
//     帧路径的操作计数钉一字未松——served 现在读的就是那份字节。

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { assetSource, assetFile } = require("./vm-assets.cjs");

const assets = path.join(__dirname, "assets");
const repo = path.join(__dirname, "..", "..");
const modulePath = path.join(repo, "frontend", "packages", "core", "spectrum.js");
const moduleSource = fs.readFileSync(modulePath, "utf8");
// 阶段 D2c 子轮二：副本已退役，harness 与这里的「包源」是同一份字节，映射在 vm-assets.cjs。
const served = assetSource("spectrum.js");

/* ---------- pipeline guards ---------- */

test("spectrum.js ships inside the island bundle, the classic copy stays retired", () => {
  // 包源本体：ISLAND_SOURCES 必须把这个名字指向 packages/core 的真身，且逐字节同一份。
  assert.equal(path.resolve(assetFile("spectrum.js")), path.resolve(modulePath), "the harness maps spectrum.js onto the core package source");
  assert.equal(served, moduleSource, "the island-packaged source is the single engine byte-for-byte");
  // 反向钉一：同步链、预缓存、磁盘副本三处都不许回潮。
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.equal(index.includes('src="/spectrum.js"'), false, "index.html must not load the retired /spectrum.js classic asset");
  assert.equal(fs.existsSync(path.join(assets, "spectrum.js")), false, "no served copy may come back — the shell would ship the engine twice");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.equal(sw.includes('"/spectrum.js"'), false, "/spectrum.js leaves the precache with the engine migration");
  // 反向钉二：剩下的底座经典链顺序照旧（api 与 theme 相邻即证明没有偷偷插回去）。
  assert.match(sw, /"\/realtime\.js", "\/api\.js", "\/theme\.js", "\/app\.js"/, "the shell still precaches the core trunk in load order");
  assert.ok(index.indexOf('src="/api.js"') < index.indexOf('src="/app.js"'), "api.js keeps loading before app.js");
  // 构建链豁免：核心步骤必须点名把引擎排除在逐字节发布之外，否则下一轮构建就把它发回 assets。
  const coreStep = fs.readFileSync(path.join(repo, "frontend", "tools", "steps-core.mjs"), "utf8");
  assert.match(coreStep, /ISLAND_PACKAGED = new Set\(\[[^\]]*"spectrum\.js"/, "steps-core must keep spectrum.js on the island-packaged exemption list");
  assert.match(coreStep, /rmSync\(dest\)/, "and it must retire a stale served copy instead of leaving one behind");
  // 岛包入口：纯副作用导入 + 引擎就位后立即补宿主绑定。
  const entry = fs.readFileSync(path.join(repo, "frontend", "shells", "web", "islands.js"), "utf8");
  assert.match(entry, /import "\.\.\/\.\.\/packages\/core\/spectrum\.js";/, "islands.js carries the spectrum engine as a side-effect import");
  assert.match(entry, /globalThis\.plyFxHostBind\?\.\(\);/, "and calls the console host binding right after the engine evaluated");
  // 产物探针：Rollup 按可达性裁剪，导入被当成无用行删掉时离线壳照常装完、背景板一片空白。
  // 这几个记号只在引擎正文/发布表里出现，minify 不会动字符串与属性名。
  const bundle = fs.readFileSync(path.join(assets, "dist", "islands.js"), "utf8");
  for (const needle of ["SpectrumFx", "zephyr-player-backdrop", "plyFxApplySpectrum", "XP_BACKDROP", "PLY_FX_STRIP_COLS"]) {
    assert.ok(bundle.includes(needle), `the islands bundle must carry the spectrum engine (${needle})`);
  }
});

test("app.js keeps only hooks and aliases, the engine body moved out", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  // 阶段 D2c 子轮二：注入与别名收拢在 plyFxHostBind() 里（岛侧调用），钩子形状本身不变。
  assert.match(app, /function plyFxHostBind\(\) \{\s*SpectrumFx\.init\(\{[\s\S]*get: \(\) => PLY\.fx,[\s\S]*set: fx => \{ PLY\.fx = fx; \},[\s\S]*stopPoll: key => stopPoll\(key\),[\s\S]*q: sel => \$\(sel\)/, "the console injects exactly the documented hooks, from inside the bind function");
  // 别名 census：引擎里每个 PLY_FX_* 常量都必须①在 app.js 顶层 let 名单里、②在 bind 里赋值。
  // 少声明 → 岛侧赋值 ReferenceError；少赋值 → 主干读到 undefined，两者都当场红。
  const consts = [...new Set([...moduleSource.matchAll(/^const (PLY_FX_[A-Z_]+) =/gm)].map(m => m[1]))];
  assert.ok(consts.length >= 25, "sanity: the engine constant census is not empty (" + consts.length + ")");
  const declBlock = /^let (PLY_FX_[A-Z_,\s]+?);/m.exec(app);
  const declared = new Set((declBlock ? declBlock[1] : "").split(/[,\s]+/).filter(Boolean));
  assert.ok(declBlock, "the deferred alias list exists (top-level let, not eager const)");
  for (const name of consts) {
    assert.ok(declared.has(name), name + " stays a top-level binding on the deferred-alias list");
    assert.ok(app.includes("  " + name + " = SpectrumFx." + name + ";"), "the bind function copies " + name + " off the engine");
  }
  assert.ok(declared.has("XP_BACKDROP") && app.includes("  XP_BACKDROP = SpectrumFx.XP_BACKDROP;"), "the settings card copy ships with the engine it describes");
  // 反向钉：急切顶层 const 别名（读 SpectrumFx 的那一行在岛包之前就执行）不得回潮。
  assert.doesNotMatch(app, /^const PLY_FX_[A-Z_]+ = SpectrumFx\./m, "no eager const alias may come back — the engine is not loaded when app.js evaluates");
  assert.doesNotMatch(app, /^const XP_BACKDROP = SpectrumFx\./m, "XP_BACKDROP is bound through plyFxHostBind, not eagerly");
  assert.match(app, /^\s*SpectrumFx\.init\(\{/m, "the hook injection still happens, at bind-function indentation only");
  assert.doesNotMatch(app, /^SpectrumFx\.init\(\{/m, "and never at script top level — init is only called from inside plyFxHostBind");
  // harness 兜底握手（浏览器里引擎尚未就位，此行空转），与岛侧调用点成对存在。
  assert.match(app, /if \(typeof SpectrumFx !== "undefined"\) plyFxHostBind\(\);/, "the vm harnesses get one documented bind point without a per-file call");
  // Every engine function keeps a callable alias (harnesses rebind plyFxStart
  // and the player views call the old names).
  const fns = [...new Set([...moduleSource.matchAll(/^function (plyFx[A-Za-z]+)\(/gm)].map(m => m[1]))];
  assert.ok(fns.length >= 25, "sanity: the engine census is not empty (" + fns.length + ")");
  for (const fn of fns) {
    assert.ok(app.includes("function " + fn + "("), "app.js keeps an alias for " + fn);
    assert.ok(app.includes("SpectrumFx." + fn), "the alias for " + fn + " delegates to the engine");
  }
  // 阶段 D2c 子轮二：频谱宿主接线跟着开屏簇迁进岛包，主干不再自带这两个名字。
  const island = assetSource("control-player.js");
  for (const fn of ["plyFxPollStart", "refreshPlayerSpectrum"]) {
    assert.ok(island.includes("function " + fn + "("), fn + " moved into the player console island");
    assert.doesNotMatch(app, new RegExp("function " + fn + "\\("), fn + " must not stay in the trunk");
  }
  // The body itself must not have stayed behind.
  assert.doesNotMatch(app, /const PLY_FX_LUT = 24;/, "the LUT build moved with the engine");
  assert.doesNotMatch(app, /ctx\.drawImage\(strip\.canvas, -1, 0\)/, "the copy-scroll lives in the module only");
});

test("the theme listener rebuilds through the engine, not by poking fx fields", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /document\.addEventListener\("zephyr-theme-changed", \(\) => \{[\s\S]*?SpectrumFx\.retheme\(\);/, "the listener delegates the colour rebuild to retheme()");
  assert.doesNotMatch(app, /fx\.palette = plyFxPalette\(fx\.canvas\)/, "the old inline rebuild is gone");
});

/* ---------- export surface ---------- */

function loadModule() {
  const context = vm.createContext({
    console, setTimeout, clearTimeout, Promise, Math, Number, String, Array, Object, JSON, Error, RegExp, parseInt,
    document: undefined, window: undefined, getComputedStyle: undefined, performance: undefined, localStorage: undefined
  });
  vm.runInContext(served, context, { filename: "spectrum.js" });
  return context.SpectrumFx;
}

test("the module exposes the engine surface without a browser", () => {
  const S = loadModule();
  for (const key of ["init", "retheme", "current"]) assert.equal(typeof S[key], "function", key + " is part of the contract");
  assert.equal(S.current(), null, "no instance before app.js injects hooks");
  assert.equal(S.retheme(), false, "retheme without a console instance is a no-op");
  const consts = [...new Set([...moduleSource.matchAll(/^const (PLY_FX_[A-Z_]+) =/gm)].map(m => m[1]))];
  for (const c of consts) assert.notEqual(S[c], undefined, "exported constant " + c);
  assert.equal(S.XP_BACKDROP.map(x => x.style).join(","), ["waterfall", "bars", "curve"].join(","), "the picker copy rides with the styles list");
  assert.equal(S.PLY_FX_STRIP_COLS, 180);
  assert.equal(S.PLY_FX_STRIP_ROWS, 96);
});

/* ---------- preserved-optimisation pins (帧耗时 ±10% 的结构性依据) ---------- */

test("the waterfall draw path keeps its per-frame operation counts", () => {
  // One scaled compositing drawImage, two destination-out fade fills, three grid strokes.
  assert.match(served, /const PLY_FX_LUT = 24;/, "the colour table stays 24 steps");
  assert.equal((served.match(/ctx\.globalCompositeOperation = "copy";/g) || []).length, 1, "exactly one copy-scroll site");
  assert.match(served, /ctx\.globalCompositeOperation = "copy";\s*ctx\.drawImage\(strip\.canvas, -1, 0\);\s*ctx\.globalCompositeOperation = "source-over";/, "the strip history scrolls as a replace, never an alpha stack");
  assert.match(served, /ctx\.globalCompositeOperation = "destination-out";\s*ctx\.fillStyle = fx\.fadeX;\s*ctx\.fillRect\(0, 0, w, h\);\s*ctx\.fillStyle = fx\.fadeY;\s*ctx\.fillRect\(0, 0, w, h\);/, "the fade is still two masked fills per frame");
  assert.equal((served.match(/ctx\.fillRect\(0, 0, w, h\);/g) || []).length, 2, "both erase fills, no third full-bleed paint");
  assert.match(served, /for \(let i = 1; i <= 3; i\+\+\) \{\s*const y = Math\.round\(h \* i \/ 4\) \+ 0\.5;/, "three hairline grid strokes per frame");
  // The leading-column repaint is the only per-frame strip work: ≤96 one-pixel rects,
  // clearRect once for the column, and fillStyle only when the LUT colour changes.
  assert.match(served, /ctx\.clearRect\(last, 0, 1, rows\);/, "one column clear per repaint");
  assert.match(served, /if \(css !== prev\) \{ ctx\.fillStyle = css; prev = css; \}\s*ctx\.fillRect\(last, y, 1, 1\);/, "skip-if-same fillStyle, one-pixel rows");
});

test("allocation discipline: buffers built once, not per frame", () => {
  assert.equal((served.match(/new Float64Array\(/g) || []).length, 2, "the curve reuses two preallocated arrays");
  assert.match(served, /const dpr = Math\.min\(Math\.max\(1, Number\(window\.devicePixelRatio\) \|\| 1\), 2\);/, "device pixel ratio is clamped to 2");
  assert.match(served, /ctx\.imageSmoothingEnabled = false;/, "the strip buffer stays pixel-exact");
  assert.equal((served.match(/try \{ ctx\.imageSmoothingEnabled = false; \} catch \(e\) \{\}/g) || []).length, 1);
  assert.match(served, /prefers-reduced-motion/, "reduced motion still gates the rAF loop");
  assert.match(served, /const PLY_FX_POLL_MS = 250;/, "the spectrum is sampled at 4 Hz, not per frame");
});

/* ---------- retheme behaviour: full colour rebuild, history survives ---------- */

test("retheme rebuilds palette, style and LUT while the waterfall history strip survives", () => {
  let css = { "--amber": "#f6a821", "--cyan": "#34d3eb", "--magenta": "#ff5db1", "--violet": "#9b8cff", "--faint": "#5f6f85" };
  const makeCtx = cv => ({
    canvas: cv, globalAlpha: 1, globalCompositeOperation: "source-over",
    fillStyle: "", strokeStyle: "", lineWidth: 1, imageSmoothingEnabled: true,
    createLinearGradient: () => ({ addColorStop() {} }),
    clearRect() {}, fillRect() {}, drawImage() {}, setTransform() {},
    beginPath() {}, moveTo() {}, lineTo() {}, stroke() {}, closePath() {}, fill() {}, save() {}, restore() {}
  });
  const makeCanvas = () => { const cv = { width: 0, height: 0, style: {}, getBoundingClientRect: () => ({ width: 320, height: 120 }) }; cv.getContext = () => (cv.__c || (cv.__c = makeCtx(cv))); return cv; };
  const context = vm.createContext({
    console, setTimeout, clearTimeout, Promise, Math, Number, String, Array, Object, JSON, Error, RegExp, parseInt,
    performance: { now: () => 0 },
    getComputedStyle: () => ({ getPropertyValue: name => css[name] || "" }),
    document: { createElement: makeCanvas, hidden: false, addEventListener() {} },
    window: { devicePixelRatio: 2, addEventListener() {} }
  });
  vm.runInContext(served, context, { filename: "spectrum.js" });
  const S = context.SpectrumFx;

  const canvas = makeCanvas();
  const fx = { canvas, ctx: canvas.getContext(), palette: S.plyFxPalette(canvas), style: "waterfall" };
  assert.equal(S.plyFxBuild(fx), true, "the engine builds against the stub canvas");
  const firstStrip = fx.strip;
  const firstLut = fx.lut;
  assert.ok(firstStrip, "the waterfall allocates its history buffer");
  assert.equal(firstLut.length, 24);

  // A theme switch hands the same instance to retheme through the injected hook.
  S.init({ get: () => fx, set: next => { context.__fx = next; }, stopPoll: () => {}, q: () => canvas });
  css = { "--amber": "#20a0ff", "--cyan": "#ff8020", "--magenta": "#20ff80", "--violet": "#8020ff", "--faint": "#909090" };
  assert.equal(S.retheme(), true, "retheme reports a real rebuild");
  assert.notEqual(fx.palette.amber, "#f6a821", "the palette was re-read from the (new) theme");
  assert.notEqual(fx.lut, firstLut, "the colour table was rebuilt");
  assert.notEqual(fx.lut[23], firstLut[23], "the rebuilt table actually differs from the old theme's colours");
  assert.equal(fx.strip, firstStrip, "the history strip is kept — the waterfall band columns are not lost on a theme change");
  assert.equal(S.current(), fx, "the engine follows the host's slot");

  // Style re-resolution: a stored value wins over the default.
  context.localStorage = { getItem: () => "bars", setItem() {} };
  assert.equal(S.plyFxStyle(), "bars", "plyFxStyle reads the live storage choice");
});
