// sw step: keeps internal/web/assets/sw.js CACHE_VERSION in lockstep with the
// shell payload (A6). The old workflow relied on a human remembering to bump
// the constant; here it is derived from the concatenated SHA-256 of exactly
// the files STATIC_PATHS promises to cache. Same bytes in -> same version out
// (idempotent), any asset change -> a new cache name -> immutable snapshot
// per release, which is what the install/activate logic already assumes.
//
// Only the single `const CACHE_VERSION = "v<digits>"` line is rewritten; the
// version is pure digits because three tests assert /CACHE_VERSION = "v(\d+)"/
// with numeric lower bounds (v98/v99 gates).

import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const SW_REL = "internal/web/assets/sw.js";
const VERSION_RE = /const CACHE_VERSION = "v(\d+)";/;
const STATIC_RE = /const STATIC_PATHS = Object\.freeze\(\[([\s\S]*?)\]\);/;

export function runSwStep(root) {
  const abs = path.join(root, SW_REL);
  const text = readFileSync(abs, "utf8");
  const version = VERSION_RE.exec(text);
  if (!version) throw new Error("sw: CACHE_VERSION constant not found — refusing to write");
  const list = STATIC_RE.exec(text);
  if (!list) throw new Error("sw: STATIC_PATHS list not found — refusing to write");

  const paths = [...list[1].matchAll(/"([^"]+)"/g)]
    .map(m => m[1])
    .filter(p => !p.includes("${"));
  // SHELL is "/index.html" resolved from the const; keep the substitution
  // explicit so the extraction below stays byte-predictable.
  const shell = /const SHELL = "([^"]+)";/.exec(text);
  if (!shell) throw new Error("sw: SHELL constant not found");
  // the list references SHELL by identifier, so add it back explicitly
  if (!paths.includes(shell[1])) paths.unshift(shell[1]);

  const hash = createHash("sha256");
  for (const rel of paths) {
    const file = rel === shell[1] ? "index.html" : rel.replace(/^\//, "");
    const asset = path.join(root, "internal/web/assets", file);
    try {
      hash.update(readFileSync(asset));
    } catch (e) {
      throw new Error(`sw: STATIC_PATHS entry missing on disk: ${rel} (${e.code})`);
    }
    hash.update("\0" + rel + "\0");
  }
  // 32-bit digits read naturally in logs and satisfy the v\d+ test gates.
  const next = "v" + (parseInt(hash.digest("hex").slice(0, 8), 16) % 4000000000);
  if (next === "v" + version[1]) {
    console.log(`[sw] cache version current (${next})`);
  } else {
    writeFileSync(abs, text.replace(VERSION_RE, `const CACHE_VERSION = "${next}";`));
    console.log(`[sw] bumped cache version v${version[1]} -> ${next.replace("v", "")}`);
  }
  return [SW_REL];
}
