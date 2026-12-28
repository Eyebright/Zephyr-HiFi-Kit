// core step (阶段 B): publishes frontend/packages/core/*.js into the served
// asset directory. The pipeline is a verbatim copy — no bundling, no
// transforms — so the served file is byte-identical to its source of truth
// and Phase D can later import the same module into Svelte shells. Adding a
// core module therefore means dropping a file into packages/core and listing
// it in index.html + sw.js STATIC_PATHS; this step needs no changes.
//
// 阶段 D2c 子轮二（方案 §5/§7）加了一份显式豁免：packages/core 里有些引擎不再以经典
// 资产出屏，而是随 /dist/islands.js 岛包携带。spectrum.js 就是第一个——它的真身仍是
// frontend/packages/core/spectrum.js（vm harness 经 internal/web/vm-assets.cjs 的
// ISLAND_SOURCES 按同名读它，index.html 与 sw.js 都已摘除），所以这里的通用枚举必须
// 认出这一类文件：既不发布，还要把上一轮留下的服务副本删掉，否则构建会把退役资产原样
// 发回磁盘——index.html 少一个标签、assets 多一个 12.7KB gz 的孤儿，首屏载荷探针也测不
// 出净收益。豁免是点名清单，不是「按目录扫不到就跳过」：api.js / realtime.js / theme.js
// 仍旧逐字节发布，新增经典引擎照旧只要丢文件 + 两处清单加名字。

import { readFileSync, writeFileSync, readdirSync, rmSync, existsSync } from "node:fs";
import path from "node:path";

const SRC_REL = "frontend/packages/core";
const DEST_REL = "internal/web/assets";

// 随岛包携带、不出服务副本的 core 引擎。名字必须与 vm-assets.cjs 的 ISLAND_SOURCES
// 映射、shells/web/islands.js 的侧挂导入三处一致（spectrum.test.cjs 钉住这条契约）。
const ISLAND_PACKAGED = new Set(["spectrum.js"]);

export function runCoreStep(root) {
  const srcDir = path.join(root, SRC_REL);
  const names = readdirSync(srcDir).filter(n => n.endsWith(".js")).sort();
  if (!names.length) throw new Error("core: no modules found in " + SRC_REL);
  const outputs = [];
  for (const name of names) {
    const src = readFileSync(path.join(srcDir, name));
    const rel = DEST_REL + "/" + name;
    const dest = path.join(root, rel);
    if (ISLAND_PACKAGED.has(name)) {
      // 源文件仍在（岛包与 harness 都读它），服务副本必须不在。
      if (existsSync(dest)) {
        rmSync(dest);
        console.log(`[core] ${name}: island-packaged, served copy retired (${rel})`);
      } else {
        console.log(`[core] ${name}: island-packaged, no served copy (carried by /dist/islands.js)`);
      }
      continue;
    }
    let current = null;
    try { current = readFileSync(dest); } catch (e) { /* first publish */ }
    if (current && current.equals(src)) {
      console.log(`[core] ${name}: already current (${rel})`);
    } else {
      writeFileSync(dest, src);
      console.log(`[core] ${name}: published (${rel})`);
    }
    outputs.push(rel);
  }
  return outputs;
}
