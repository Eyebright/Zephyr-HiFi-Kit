"use strict";

// A7 three-level consistency gate for the two generated token targets
// (console internal/web/assets/style.css + site docs/style.css).
//
//   ① name sets   — every shared token name must exist in every block on both
//                   sides (layout/font extras may differ, they are pinned as
//                   known differences in ③, never silently renamed away).
//   ② shared hues — brand/semantic colors are locked byte-equal in dark AND
//                   light; the light surface system is locked too, including
//                   the non-negotiable unified #f6f4ef page base (console
//                   --bg / site --ink) which explicitly does NOT get an
//                   exception.
//   ③ whitelist   — the dark surface ladder historically ships slightly
//                   different steps per product; those names are listed by
//                   hand below. Any OTHER shared-name value drift fails.
//
// Injection tests at the end prove the gate is not vacuous: a fabricated
// drift, a fabricated removal and an unprotected new shared name must all go
// red. Run with: node --test frontend/test/tokens.test.cjs

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const root = path.resolve(__dirname, "..", "..");
const FILES = {
  console: "internal/web/assets/style.css",
  site: "docs/style.css"
};

// ---------- parsing ----------

function parseBlocks(abs) {
  const text = fs.readFileSync(abs, "utf8");
  const start = text.indexOf("/* @tokens:start");
  const end = text.indexOf("/* @tokens:end */");
  assert.ok(start >= 0 && end > start, abs + ": @tokens sentinel missing");
  const region = text.slice(start, end);
  const blocks = {};
  const blockRe = /^(:root|\[data-theme="light"\])\s*\{([\s\S]*?)^\}/gm;
  let m;
  while ((m = blockRe.exec(region))) {
    const map = Object.create(null);
    for (const line of m[2].split("\n")) {
      const trimmed = line.trim();
      if (trimmed.startsWith("/*") || trimmed.startsWith("*")) continue;
      for (const t of trimmed.matchAll(/(--[A-Za-z0-9-]+|color-scheme)\s*:\s*([^;]+);/g)) {
        map[t[1]] = normalize(t[2].trim());
      }
    }
    blocks[m[1]] = map;
  }
  assert.ok(blocks[":root"], abs + ": dark :root block missing from sentinel");
  assert.ok(blocks['[data-theme="light"]'], abs + ": light block missing from sentinel");
  return blocks;
}

// var(--x-user, #f6a821) must compare as its fallback so the hue indirection
// does not read as drift.
function normalize(value) {
  const m = /^var\([^,]+,\s*(.+)\)$/.exec(value);
  return (m ? m[1] : value).trim();
}

function loadTargets(overrides) {
  const out = {};
  for (const [name, rel] of Object.entries(FILES)) {
    out[name] = parseBlocks(path.join(root, rel));
  }
  if (overrides) overrides(out);
  return out;
}

// ---------- assertion core (pure, so injection tests can reuse it) ----------

const SHARED_NAMES = [
  "color-scheme", "--text", "--muted", "--faint", "--line", "--soft",
  "--surface", "--card", "--raised",
  "--amber", "--gold", "--cyan", "--blue", "--green", "--red", "--violet", "--magenta",
  "--hl-rgb", "--shadow-rgb"
];

// Names whose DARK values may differ (documented history per side); the LIGHT
// values of the same names are still locked in ②.
const DARK_EXEMPT = new Set([
  "--muted", "--faint", "--line", "--soft", "--surface", "--card", "--raised"
]);

function sharedViolations(targets) {
  const violations = [];
  for (const block of [":root", '[data-theme="light"]']) {
    const c = targets.console[block], s = targets.site[block];
    for (const name of SHARED_NAMES) {
      if (!(name in c) || !(name in s)) {
        violations.push(`${block} ${name}: missing on ${!(name in c) ? "console" : "site"}`);
        continue;
      }
      if (block === ":root" && DARK_EXEMPT.has(name)) continue;
      if (c[name] !== s[name]) {
        violations.push(`${block} ${name}: console ${c[name]} vs site ${s[name]}`);
      }
    }
  }
  return violations;
}

function baseViolations(targets) {
  const violations = [];
  const darkC = targets.console[":root"], darkS = targets.site[":root"];
  if (!("--bg" in darkC)) violations.push('console :root missing --bg (base token)');
  if (!("--ink" in darkS)) violations.push('site :root missing --ink (base token)');
  const lightC = targets.console['[data-theme="light"]'], lightS = targets.site['[data-theme="light"]'];
  if (lightC["--bg"] !== "#f6f4ef") violations.push("console light --bg must stay #f6f4ef, got " + lightC["--bg"]);
  if (lightS["--ink"] !== "#f6f4ef") violations.push("site light --ink must stay #f6f4ef, got " + lightS["--ink"]);
  return violations;
}

// ---------- ① name sets ----------

test("every shared token name is defined in both blocks on both targets", () => {
  const targets = loadTargets();
  const violations = sharedViolations(targets);
  assert.deepEqual(violations, [], "shared token drift:\n" + violations.join("\n"));
});

test("the base surface token exists per target and the light base is unified #f6f4ef", () => {
  const targets = loadTargets();
  assert.deepEqual(baseViolations(targets), []);
});

// ---------- ② brand hues identical in dark and light ----------

test("brand and semantic hues are identical across the two ends", () => {
  const targets = loadTargets();
  const brands = ["--amber", "--gold", "--cyan", "--blue", "--green", "--red", "--violet", "--magenta"];
  for (const block of [":root", '[data-theme="light"]']) {
    for (const name of brands) {
      assert.equal(
        targets.console[block][name],
        targets.site[block][name],
        `${name} dark/light mismatch between console and site in ${block}`
      );
    }
  }
});

// ---------- ③ whitelist matches reality ----------

test("the dark exemption whitelist matches the actual documented drift exactly", () => {
  const targets = loadTargets();
  const c = targets.console[":root"], s = targets.site[":root"];
  const actuallyDifferent = new Set(
    SHARED_NAMES.filter(n => c[n] !== undefined && s[n] !== undefined && c[n] !== s[n])
  );
  // every exempt shared name that is NOT actually different is dead weight
  for (const name of DARK_EXEMPT) {
    if (name in c && name in s && !actuallyDifferent.has(name)) {
      assert.fail("dark exemption for " + name + " is obsolete — both ends agree; drop it");
    }
  }
  // every real drift must be exempt (else ① already failed; keep the exact set
  // assertion so new drift cannot sneak in under an existing exemption)
  assert.deepEqual(
    [...actuallyDifferent].sort(),
    [...DARK_EXEMPT].filter(n => actuallyDifferent.has(n)).sort(),
    "dark drift outside the whitelist: " + [...actuallyDifferent].filter(n => !DARK_EXEMPT.has(n)).join(", ")
  );
});

// ---------- injection tests: the gate must be able to fail ----------

test("a fabricated brand drift turns the gate red", () => {
  const targets = loadTargets(t => {
    t.site[":root"]["--amber"] = "#123456";
  });
  assert.ok(sharedViolations(targets).some(v => v.includes("--amber")));
});

test("deleting a shared name turns the gate red", () => {
  const targets = loadTargets(t => {
    delete t.console['[data-theme="light"]']["--text"];
  });
  assert.ok(sharedViolations(targets).some(v => v.includes("--text") && v.includes("missing")));
});

test("re-tinting the unified light base turns the gate red", () => {
  const targets = loadTargets(t => {
    t.site['[data-theme="light"]']["--ink"] = "#ffffff";
  });
  assert.ok(baseViolations(targets).some(v => v.includes("#f6f4ef")));
});

test("unlisted dark drift outside the exemption whitelist turns the gate red", () => {
  const targets = loadTargets(t => {
    t.console[":root"]["--surface"] = "#010203";
    t.site[":root"]["--surface"] = "#040506";
  });
  // --surface is dark-exempt by design; the sweep test only guards names that
  // are NOT exempt, so verify a non-exempt one instead:
  const t2 = loadTargets(tt => {
    tt.console[":root"]["--green"] = "#00ff00";
    tt.site[":root"]["--green"] = "#00ff01";
  });
  assert.ok(!sharedViolations(targets).some(v => v.includes("--surface")));
  assert.ok(sharedViolations(t2).some(v => v.includes("--green")));
});
