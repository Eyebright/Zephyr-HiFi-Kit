// vite step (阶段 D): compiles frontend/shells/web/islands.js (Svelte 5 islands
// for packages/ui and packages/control) into internal/web/assets/dist/.
//
// Pipeline invariants this step must keep:
//   - the bundle is deterministic: fixed output names, no hashes in entry
//     names, inlineDynamicImports, no sourcemaps, es2022 target with no
//     polyfill injection (方案 §6) — build.mjs --idempotent proves it byte-wise;
//   - outputs stay tiny and enumerable: islands.js + islands.css + island-player.js
//     + island-favorites.js + island-library.js (阶段 island-player 切块 added the
//     second entry, the favorites rollout the third, island-library the fourth), so
//     sw.js STATIC_PATHS can list them by name (the cache version derives
//     from their content through the sw step);
//   - the core trunk is NOT bundled in: ThemeCore/ApiCore/Realtime
//     load as classic scripts before this module, and islands reach them via
//     globalThis (host.js). One engine instance per page, the canvas optimis-
//     ulations and the api play-grant ban stay singular.
//     阶段 D2c 子轮二的唯一例外是 SpectrumFx：/spectrum.js 经典资产退役，引擎改由
//     islands.js 侧挂导入（见 packages/ui/host.js 头部那份例外说明）。单实例不变量照旧
//     成立——经典副本不再出屏（steps-core.mjs 的豁免清单把它从服务目录里清出去），宿主
//     状态仍住在主干的 PLY.fx 槽上，绑定动作推迟到岛模块体调用 plyFxHostBind()。

import { build } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import { readdirSync, rmSync } from "node:fs";
import path from "node:path";

const OUT_REL = "internal/web/assets/dist";
// 阶段 island-player 切块（先行件 + favorites 推广轮）+ island-library 切块：
// boot 同步面岛 + 按需引擎岛。每趟 build 单入口单命名，避免 multi-input 与
// codeSplitting:false 的形态冲突；产物名固定无哈希，sw.js STATIC_PATHS 按名直列。
// 引擎岛无样式（LibraryBrowser.svelte 的唯一一条 :global 接缝规则已并进
// library-browser.css），islands.css 仍唯一。
const ENTRIES = [
  { input: "frontend/shells/web/islands.js", name: "islands" },
  { input: "frontend/shells/web/player.js", name: "island-player" },
  { input: "frontend/shells/web/favorites.js", name: "island-favorites" },
  { input: "frontend/shells/web/library.js", name: "island-library" }
];
const EXPECTED = [...ENTRIES.map(e => e.name + ".js"), "islands.css"].sort();

export async function runViteStep(root) {
  const outDir = path.join(root, OUT_REL);
  rmSync(outDir, { recursive: true, force: true });
  for (const entry of ENTRIES) {
    await build({
      configFile: false,
      root: path.join(root, "frontend"),
      logLevel: "warn",
      plugins: [svelte({ configFile: false })],
      build: {
        outDir,
        emptyOutDir: false,
        target: "es2022",
        sourcemap: false,
        cssCodeSplit: false,
        rollupOptions: {
          input: path.join(root, entry.input),
          output: {
            format: "es",
            entryFileNames: entry.name + ".js",
            chunkFileNames: entry.name + ".js",
            assetFileNames: entry.name + ".[ext]",
            codeSplitting: false
          }
        }
      }
    });
  }
  const names = readdirSync(outDir).sort();
  if (names.join(",") !== EXPECTED.join(",")) {
    throw new Error(`vite: expected exactly [${EXPECTED}] in ${OUT_REL}, found [${names}] — adjust the output naming, do not let extras leak into the precache list`);
  }
  console.log(`[vite] islands bundle: ${names.map(n => OUT_REL + "/" + n).join(", ")}`);
  return names.map(n => OUT_REL + "/" + n);
}
