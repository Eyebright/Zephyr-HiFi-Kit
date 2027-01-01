"use strict";

// 岛↔主干桥接契约的机械钉子（2027-01-01，复盘 §三-2 / 计划 P0-3）。
// D 段落地记录里，这条桥的反方向契约只有注释纪律在守：
//   ① 引擎名字要在 shells/web/islands.js 侧挂导入、internal/web/vm-assets.cjs 的
//      ISLAND_SOURCES、frontend/tools/steps-core.mjs 的 ISLAND_PACKAGED 三处对齐——
//      spectrum 一条由 spectrum.test.cjs 钉住，browse/favorites/player 三条没有；
//   ② 岛尾部 Object.assign(globalThis, {…}) 交还的符号，若主干任何经典脚本在顶层
//      声明了同名 const/let，全局词法绑定会静默遮蔽 globalThis 属性，岛契约失灵
//      （host.js 头注释点名过，零机械检查；player.js 的 PLY/QD 留守不发布就是绕开
//      此坑的实证）；
//   ③ 引擎文件必须保持无模块语法（vm-assets 只在 harness 装载时校验，本测试直接对
//      岛包真身校验，让破坏在 node 阶段就红而不是拖到用例装载）。
// 本测试把三条都变成断言，并把 D 各轮记录里点名的桥接符号做下限钉（数字取自落地
// 台账：browse 38 / favorites 31 / player 81+2——用下限不用等号，扩容合法、缩水即红）。

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const root = path.join(__dirname, "..", "..");
const read = rel => fs.readFileSync(path.join(root, rel), "utf8");

const islandsSrc = read("frontend/shells/web/islands.js");
const playerEntrySrc = read("frontend/shells/web/player.js");
const favoritesEntrySrc = read("frontend/shells/web/favorites.js");
const libraryEntrySrc = read("frontend/shells/web/library.js");
const vmAssets = require(path.join(root, "internal", "web", "vm-assets.cjs"));

// —— 岛包侧挂的引擎清单：以全部 vite 入口的纯副作用 import 为唯一真源 ——
// 阶段 island-player 切块（先行件 + favorites/library 推广轮）：player/favorites/library
// 引擎从 islands.js 挪进各自入口文件，扫描面必须覆盖所有入口，否则 vm-assets 的方向锁
// 会把合法搬迁误判成失踪。
const entrySources = [islandsSrc, playerEntrySrc, favoritesEntrySrc, libraryEntrySrc];
const sidecarImports = entrySources
  .flatMap(src => [...src.matchAll(/^import\s+"([^"]+\.js)"\s*;/gm)].map(m => m[1].replace(/^\.\.\/\.\.\//, "frontend/")));

function stripComments(text) {
  return text.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");
}

// 引擎尾部发布块 → 符号名集合；spectrum 是 IIFE 内 global.SpectrumFx 自注册形态。
// rel 兼容两种写法：islands.js 提取出的 "frontend/packages/…" 与本文件手写的 "packages/…"。
function publishedSymbols(rel0) {
  const rel = rel0.startsWith("frontend/") ? rel0 : path.posix.join("frontend", rel0);
  const src = stripComments(read(rel));
  const blocks = [...src.matchAll(/Object\.assign\(\s*globalThis\s*,\s*\{([\s\S]*?)\}\s*\)\s*;/g)];
  if (!blocks.length) {
    if (/^\s*global\.SpectrumFx\s*=/m.test(src)) return new Set(["SpectrumFx"]);
    throw new Error(rel + ": no trailing globalThis publish block found — the contract moved, update this guard knowingly");
  }
  const body = blocks[blocks.length - 1][1];
  const names = body.split(",").map(t => t.trim()).filter(Boolean);
  for (const n of names) {
    assert.match(n, /^[A-Za-z_$][A-Za-z0-9_$]*$/, rel + " publish list carries a non-identifier entry: " + JSON.stringify(n.slice(0, 40)));
  }
  return new Set(names);
}

test("every island-carried engine has exactly one vm-assets mapping, both directions", () => {
  const mapped = Object.entries(vmAssets.ISLAND_SOURCES);
  const mappedPaths = mapped.map(([, p]) => path.relative(root, p).replace(/\\/g, "/"));
  // islands.js → vm-assets：少一条映射，harness 就会去装载已退役的经典副本（或干脆找不到文件）。
  for (const rel of sidecarImports) {
    assert.ok(mappedPaths.includes(rel), "islands.js side-carries " + rel + " but vm-assets ISLAND_SOURCES has no entry for it");
  }
  // vm-assets → islands.js：多一条映射意味着 harness 测的引擎根本不再随岛包出屏。
  for (const [name, p] of mapped) {
    const rel = path.relative(root, p).replace(/\\/g, "/");
    assert.ok(sidecarImports.includes(rel), "ISLAND_SOURCES[" + name + "] points at " + rel + " which islands.js no longer imports");
    assert.ok(fs.existsSync(p), "ISLAND_SOURCES[" + name + "] target missing: " + rel);
  }
});

test("core engines carried by the island bundle and their ISLAND_PACKAGED exemption stay in lockstep", () => {
  const stepsCore = read("frontend/tools/steps-core.mjs");
  const list = /const ISLAND_PACKAGED = new Set\(\[([\s\S]*?)\]\)/.exec(stepsCore);
  assert.ok(list, "steps-core ISLAND_PACKAGED set not found — update this guard knowingly");
  const exempt = new Set([...list[1].matchAll(/"([^"]+)"/g)].map(m => m[1]));
  const islandCore = sidecarImports.filter(r => r.startsWith("frontend/packages/core/")).map(r => path.posix.basename(r));
  for (const name of islandCore) {
    assert.ok(exempt.has(name), "packages/core/" + name + " ships inside the island bundle but steps-core would still publish a served copy");
    assert.ok(!fs.existsSync(path.join(root, "internal/web/assets", name)), "served copy of " + name + " must not exist while the island bundle carries it");
  }
  for (const name of exempt) {
    assert.ok(islandCore.includes(name), "ISLAND_PACKAGED names " + name + " but islands.js no longer side-carries it");
  }
});

test("island engine sources stay module-syntax-free", () => {
  for (const rel of sidecarImports) {
    const src = read(rel);
    assert.doesNotMatch(src, /^\s*(?:import|export)[\s{*(]/m, rel + " grew module syntax — vm harnesses load it as a classic script (see the file header)");
  }
});

test("no trunk top-level const/let shadows a symbol the islands publish", () => {
  const published = new Set();
  for (const rel of sidecarImports) for (const n of publishedSymbols(rel)) published.add(n);
  const assetDir = path.join(root, "internal", "web", "assets");
  const walk = dir => fs.readdirSync(dir, { withFileTypes: true }).flatMap(e => e.isDirectory() ? walk(path.join(dir, e.name)) : (/\.js$/.test(e.name) ? [path.join(dir, e.name)] : []));
  const offenders = [];
  for (const file of walk(assetDir)) {
    const src = stripComments(fs.readFileSync(file, "utf8"));
    // 全局词法绑定只由「顶层」声明产生；缩进在函数体内的同名 const 遮蔽不了 globalThis。
    for (const m of src.matchAll(/^(?:const|let)\s+([^=;(\n]+)/gm)) {
      for (const raw of m[1].split(",")) {
        const name = raw.trim();
        if (/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(name) && published.has(name)) {
          offenders.push(path.relative(root, file).replace(/\\/g, "/") + " declares top-level " + name);
        }
      }
    }
  }
  assert.deepEqual(offenders, [], "island-published symbols shadowed by trunk lexical bindings — the Object.assign contract silently dead for these:\n" + offenders.join("\n"));
});

test("recorded bridge symbols stay published (D-round floors)", () => {
  const floors = {
    "packages/library/browse.js": { min: 38, must: ["lbT", "LIB_CATEGORIES", "shellLibraryBrowser", "refreshLibraryBrowser", "paintLibraryBrowserItems"] },
    "packages/favorites/engine.js": { min: 31, must: ["fvT", "FV", "refreshFavoritePreview", "paintPlayerFavorite", "changeFavorite"] },
    "packages/control/player.js": { min: 81, must: ["openPlayer", "paintPlayerLive", "sleepPopoverHtml", "invalidateTrackWindows", "plyFxPollStart", "refreshPlayerSpectrum"] }
  };
  for (const [rel, pin] of Object.entries(floors)) {
    const names = publishedSymbols(rel);
    assert.ok(names.size >= pin.min, rel + " publish list shrank to " + names.size + " (floor " + pin.min + ")");
    for (const n of pin.must) assert.ok(names.has(n), rel + " must keep publishing " + n + " — trunk and harnesses call it by the old name");
  }
});

test("the split engines ride their own island entries with a boot-kick, not bundle cargo", () => {
  // 引擎归属唯一：islands.js 不再侧挂 player/favorites/library，各自入口必须挂它们——
  // 两边同时挂会让引擎在 boot 同步面复活，两边都不挂则主干的 *Ready 等待永远落空。
  const splits = [
    [playerEntrySrc, /^import "\.\.\/\.\.\/packages\/control\/player\.js";$/m, /import "[^"]*control\/player\.js"/],
    [favoritesEntrySrc, /^import "\.\.\/\.\.\/packages\/favorites\/engine\.js";$/m, /import "[^"]*favorites\/engine\.js"/],
    [libraryEntrySrc, /^import "\.\.\/\.\.\/packages\/library\/browse\.js";$/m, /import "[^"]*library\/browse\.js"/],
  ];
  for (const [entry, carry, split] of splits) {
    assert.match(entry, carry, "shells/web entry must side-carry its engine");
    assert.doesNotMatch(islandsSrc, split, "islands.js must stay split from its engine");
  }
  // islands.js 的通用 islandLoad：模块体求值即发起抓取（boot-kick），promise 以
  // island<Slug>Ready() 交还主干；URL 保持运行期拼接，防止 Rollup 把后续产物摇回第一入口。
  assert.match(islandsSrc, /function islandLoad\b/, "islands.js lost the generic boot-kick loader");
  assert.match(islandsSrc, /import\(/, "islands.js must carry the dynamic import");
  assert.match(islandsSrc, /"\/dist\/island-" \+ slug \+ "\.js"/, "the split must keep the URL runtime-concatenated (invisible to static extractors by design)");
  assert.match(islandsSrc, /islandLoad\("player"/, "the player boot-kick must stay");
  assert.match(islandsSrc, /islandLoad\("favorites"/, "the favorites boot-kick must stay");
  // library 推广轮二：曲库 boot 不上屏，只登记按需版 islandLazy——发布函数存在、
  // boot-kick 不许有（否则 20KB 的引擎白下载）；自定义元素注册随岛迁走。
  assert.match(islandsSrc, /function islandLazy\b/, "islands.js must keep the lazy registrar");
  assert.match(islandsSrc, /islandLazy\("library"\)/, "the library island must stay registered for on-demand kicks");
  assert.doesNotMatch(islandsSrc, /islandLoad\("library"/, "the library island must not boot-kick — it is not on screen at boot");
  assert.match(libraryEntrySrc, /customElements\.define\("zephyr-library-browser"/, "the custom element must be registered by the library island");
  assert.doesNotMatch(islandsSrc, /customElements\.(?:define|get)\("zephyr-library-browser"/, "islands.js must no longer register the library shell");
  // 主干侧的等待方与 boot 守卫：开屏入口统一走 openPlayerLazy，播放条壳留两个占位；
  // 曲库侧则是切屏门控 paintViewShell + 统一入口 libraryGated。
  const appSrc = read("internal/web/assets/app.js");
  assert.match(appSrc, /function openPlayerLazy\b/, "app.js must keep the openPlayerLazy wrapper");
  assert.match(appSrc, /function libraryGated\b/, "app.js must keep the libraryGated wrapper");
  assert.match(appSrc, /v === "library" && typeof lbState !== "function"/, "paintViewShell must gate the library view behind the island");
  assert.match(appSrc, /pb-sleep-slot/, "playerBarShell must render the sleep placeholder slot the island backfills");
  assert.match(islandsSrc, /pb-sleep-slot/, "islands.js must backfill the sleep slot after the engine lands");
  assert.match(islandsSrc, /pb-fav/, "islands.js must backfill the pb-fav heart after favorites lands");
  // 静态同步面不得出现切片岛的名字（index.html 只许引 islands.js 一族）：它们只经
  // islands.js 的动态导入出网，否则切块只是换文件名而非移出关键路径。
  assert.doesNotMatch(read("internal/web/assets/index.html"), /<(?:script[^>]+src|link[^>]+href)="\/dist\/island-(?:player|favorites|library)/, "split islands must not enter the eager script chain");
});

test("the svelte islands re-publish the trunk-facing names the classic side probes", () => {
  const nav = read("frontend/packages/control/ControllerNav.svelte");
  assert.match(nav, /globalThis\.controllerT\s*=/, "experience.js guards on typeof controllerT — the nav island must publish it");
  assert.match(nav, /globalThis\.controllerNav\s*=/, "app.js renderSidebarNav calls controllerNav — the nav island must publish it");
  // 底栏是 boot 可见面，曲库两跳必须走 xpLibraryTab 门控；裸调 island-library 符号会在
  // 首点时 ReferenceError 空转（e2e nav/pwa/controller 三片红过的回归面）。
  assert.doesNotMatch(nav, /globalThis\.openLibraryTab\(/, "the bottom bar must route library taps through the gated xpLibraryTab entry");
  assert.match(nav, /xpLibraryTab/, "ControllerNav must keep the gated library handoff");
  assert.match(islandsSrc, /globalThis\.plyFxHostBind\?\.\(\)/, "islands.js is the only production call site of the deferred spectrum host bind");
  assert.match(read("internal/web/assets/app.js"), /function plyFxHostBind\b/, "app.js must keep the plyFxHostBind entry point the island calls");
});
