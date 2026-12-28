// vite step (阶段 D): compiles frontend/shells/web/islands.js (Svelte 5 islands
// for packages/ui and packages/control) into internal/web/assets/dist/.
//
// Pipeline invariants this step must keep:
//   - the bundle is deterministic: fixed output names, no hashes in entry
//     names, inlineDynamicImports, no sourcemaps, es2022 target with no
//     polyfill injection (方案 §6) — build.mjs --idempotent proves it byte-wise;
//   - outputs stay tiny and enumerable: exactly islands.js + islands.css, so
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
const ENTRY_REL = "frontend/shells/web/islands.js";
const EXPECTED = ["islands.css", "islands.js"];

export async function runViteStep(root) {
  const outDir = path.join(root, OUT_REL);
  rmSync(outDir, { recursive: true, force: true });
  await build({
    configFile: false,
    root: path.join(root, "frontend"),
    logLevel: "warn",
    plugins: [svelte({ configFile: false })],
    build: {
      outDir,
      emptyOutDir: true,
      target: "es2022",
      sourcemap: false,
      cssCodeSplit: false,
      rollupOptions: {
        input: path.join(root, ENTRY_REL),
        output: {
          format: "es",
          entryFileNames: "islands.js",
          chunkFileNames: "islands.js",
          assetFileNames: "islands.[ext]",
          codeSplitting: false
        }
      }
    }
  });
  const names = readdirSync(outDir).sort();
  if (names.join(",") !== EXPECTED.join(",")) {
    throw new Error(`vite: expected exactly [${EXPECTED}] in ${OUT_REL}, found [${names}] — adjust the output naming, do not let extras leak into the precache list`);
  }
  console.log(`[vite] islands bundle: ${names.map(n => OUT_REL + "/" + n).join(", ")}`);
  return names.map(n => OUT_REL + "/" + n);
}
