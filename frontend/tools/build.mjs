#!/usr/bin/env node
// Generated-asset build entry. Run from anywhere; paths resolve against the
// repo root (two levels above this file). Exits non-zero on any step failure.
//
//   node tools/build.mjs              run all steps once
//   node tools/build.mjs --idempotent run all steps twice and require the
//                                     declared outputs to be byte-identical
//                                     between runs (fixed chunk order, stable
//                                     key order, no timestamps in output)
import { createHash } from "node:crypto";
import { readFileSync, existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { steps } from "./steps.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
export const root = path.resolve(here, "..", "..");

function snapshot(outputs) {
  const map = new Map();
  for (const rel of outputs) {
    const abs = path.join(root, rel);
    if (!existsSync(abs)) throw new Error(`step output missing: ${rel}`);
    map.set(rel, createHash("sha256").update(readFileSync(abs)).digest("hex"));
  }
  return map;
}

async function runAll() {
  const touched = new Set();
  for (const step of steps) {
    const outs = (await step.run(root)) || [];
    for (const o of outs) touched.add(o);
    console.log(`[build] ${step.name}: ${outs.length} output(s)`);
  }
  return [...touched].sort();
}

const first = await runAll();

if (process.argv.includes("--idempotent")) {
  const again = snapshot(first);
  await runAll();
  const now = snapshot(first);
  const drift = [...again].filter(([f, h]) => now.get(f) !== h);
  if (drift.length) {
    console.error("[build] NOT idempotent, changed between runs:");
    for (const [f] of drift) console.error("  " + f);
    process.exit(1);
  }
  console.log(`[build] idempotent: ${again.size} output(s) byte-identical across runs`);
} else {
  console.log(`[build] done (${steps.length} step(s), ${first.length} file(s) touched)`);
}
