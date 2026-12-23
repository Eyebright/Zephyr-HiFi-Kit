#!/usr/bin/env node
"use strict";
// Android version-code consistency audit (blocking gate).
//
// Why this exists: the versionCode baked into the APK is computed by
// android/app/build.gradle.kts, and three other sites recompute the very same number from the
// version string — scripts/build-android.sh writes it into release/android-update.json,
// AppUpdater.kt checks that manifest before offering an update and again after installing the
// APK, and internal/api/android_update.go validates the manifest the server hands out. They are
// copies of one formula, so a drift is silent and total: the manifest code falls below the
// installed package's longVersionCode, `versionCode <= currentCode` is always true, and Android
// terminals simply never see an update. Nothing in CI notices, because the APK is built fine and
// the manifest is self-consistent within its own (wrong) formula.
//
// That is not hypothetical: gradle moved to 1000-wide slots ("0.100" era) and the other three
// stayed on the old 100-wide formula, so every android-update.json from v1.0 to v1.07 advertised
// a code below the APK it described (1.07 shipped 1700 against an installed 1007000).
//
// What it checks: each site's arithmetic is parsed out of the source text and normalised to
// [majorMultiplier, minorMultiplier, maxPart]; all four must agree, and the accepted part range
// must fit the slot width (maxPart + 1 === minorMultiplier), otherwise a legal version name
// would collide with the next slot.
//
// Usage:
//   node scripts/versioncode-audit.cjs [--root <repoRoot>]
//   Tests: node --test scripts/versioncode-audit.test.cjs
//
// Exit code: 0 when every site agrees, 1 when one of them drifted or can no longer be found.

const fs = require("node:fs");
const path = require("node:path");

// Each site is described by two anchored regexes: the sum it computes and the widest version
// part it accepts. Anchoring on the surrounding syntax (not on the digits) is deliberate: a
// rename that moves the formula must break the gate loudly instead of silently matching a
// comment that quotes the old numbers.
const SITES = [
  {
    id: "gradle",
    file: "android/app/build.gradle.kts",
    label: "APK build (releaseVersionCode)",
    formula: /val\s+releaseVersionCode\s*=\s*versionParts\[0\]\s*\*\s*([0-9_]+)\s*\+\s*versionParts\[1\]\s*\*\s*([0-9_]+)/,
    bound: /versionParts\.all\s*\{\s*it\s+in\s+0\.\.([0-9]+)\s*\}\s*\)/,
  },
  {
    id: "manifest",
    file: "scripts/build-android.sh",
    label: "update manifest (android-update.json)",
    formula: /code\s*=\s*parts\[0\]\s*\*\s*([0-9_]+)\s*\+\s*parts\[1\]\s*\*\s*([0-9_]+)\s*\+\s*\(\s*parts\[2\]/,
    bound: /p\s*<\s*0\s+or\s+p\s*>\s*([0-9]+)\s+for\s+p\s+in\s+parts/,
  },
  {
    id: "appupdater",
    file: "android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt",
    label: "terminal OTA check",
    formula: /return\s+major\s*\*\s*([0-9_]+)\s*\+\s*minor\s*\*\s*([0-9_]+)\s*\+\s*patch/,
    bound: /major\s+!in\s+0\.\.([0-9]+)\s*\|\|/,
  },
  {
    id: "server-api",
    file: "internal/api/android_update.go",
    label: "server manifest validation",
    formula: /m\.VersionCode\s*!=\s*major\s*\*\s*([0-9_]+)\s*\+\s*minor\s*\*\s*([0-9_]+)\s*\+\s*patch/,
    bound: /major\s*>\s*([0-9]+)\s*\|\|/,
  },
];

const digits = raw => Number(String(raw).replace(/_/g, ""));

// Reads one site out of `text`. Returns the parsed shape, or a problem string when either half
// of the arithmetic can no longer be located (refactor, file move, formatting change).
function readSite(root, site, text) {
  const src = text === undefined ? safeRead(path.join(root, site.file)) : text;
  if (src === null) return { problem: site.file + ": file not found" };
  const formula = site.formula.exec(src);
  const bound = site.bound.exec(src);
  if (!formula) return { problem: site.file + ": versionCode formula not found (" + site.label + ")" };
  if (!bound) return { problem: site.file + ": accepted version-part bound not found (" + site.label + ")" };
  return {
    file: site.file,
    label: site.label,
    major: digits(formula[1]),
    minor: digits(formula[2]),
    maxPart: digits(bound[1]),
  };
}

function safeRead(file) {
  try {
    return fs.readFileSync(file, "utf8");
  } catch {
    return null;
  }
}

function analyze(root) {
  const sites = [];
  const problems = [];
  for (const site of SITES) {
    const got = readSite(root, site);
    if (got.problem) {
      problems.push(got.problem);
      continue;
    }
    sites.push(got);
  }
  // Compare whatever was parsed, so one unparsable site cannot switch the rest of the gate off.
  if (sites.length > 1) {
    const [first] = sites;
    for (const s of sites.slice(1)) {
      if (s.major !== first.major || s.minor !== first.minor) {
        problems.push(
          s.file + ": formula " + s.major + "/" + s.minor + " drifts from " + first.file +
          " " + first.major + "/" + first.minor,
        );
      }
    }
  }
  for (const s of sites) {
    if (s.maxPart + 1 !== s.minor) {
      problems.push(
        s.file + ": accepts parts up to " + s.maxPart + " but the minor slot is only " + s.minor +
        " wide, so a legal version name would collide with the next slot",
      );
    }
  }
  return { sites, problems, ok: problems.length === 0 };
}

function renderReport(res) {
  const L = [];
  for (const s of res.sites) {
    L.push("  " + s.file + "  →  major*" + s.major + " + minor*" + s.minor + " + patch, parts 0.." + s.maxPart);
  }
  if (res.ok) {
    L.push("");
    L.push("version code: all " + res.sites.length + " sites agree.");
  } else {
    L.push("");
    L.push("version code: " + res.problems.length + " problem(s):");
    for (const p of res.problems) L.push("  ! " + p);
    L.push("");
    L.push("Android OTA compares the manifest code with the installed package's longVersionCode, so");
    L.push("any disagreement silently disables updates. Fix the drifting site, do not relax this gate.");
  }
  return L.join("\n");
}

function main() {
  const argv = process.argv.slice(2);
  let root = path.resolve(__dirname, "..");
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--root") root = path.resolve(argv[++i]);
  }
  const res = analyze(root);
  console.log(renderReport(res));
  if (!res.ok) process.exitCode = 1;
}

module.exports = { analyze, readSite, renderReport, SITES };

if (require.main === module) main();
