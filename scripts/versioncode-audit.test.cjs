"use strict";
// Unit tests for scripts/versioncode-audit.cjs — run with:
//   node --test scripts/versioncode-audit.test.cjs
// Fixtures are minimal throwaway sources; they exercise the four behaviours the gate promises:
// agreeing sites pass, a narrower slot in any one of them is named, a bound that outgrows the
// slot width is caught, and a source whose formula can no longer be located fails the gate
// instead of quietly dropping out of the comparison. The last case pins the real tree, because a
// gate that cannot find the arithmetic is worthless.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const audit = require("./versioncode-audit.cjs");

// The shape all four sites must share (android/app/build.gradle.kts is the origin: the APK is
// built with it, so every other copy has to follow it, not the other way round).
const WIDE = { major: "1_000_000", minor: "1_000", bound: "999" };
// The historical drift: 100-wide slots, which is what three sites carried while gradle moved on.
const NARROW = { major: "1000", minor: "100", bound: "99" };

function sources(wide = WIDE) {
  const w = typeof wide === "string" ? { major: wide, minor: wide, bound: wide } : wide;
  return {
    "android/app/build.gradle.kts": [
      "val versionParts = releaseVersion.split('.').map { it.toInt() }",
      `require(versionParts.size in 2..3 && versionParts.all { it in 0..${w.bound} })`,
      `val releaseVersionCode = versionParts[0] * ${w.major} + versionParts[1] * ${w.minor} + versionParts.getOrElse(2) { 0 }`,
      "",
    ].join("\n"),
    "scripts/build-android.sh": [
      "parts = [int(p) for p in version.split(\".\")]",
      `if len(parts) not in (2, 3) or any(p < 0 or p > ${w.bound} for p in parts):`,
      '    raise SystemExit("bad version")',
      `code = parts[0] * ${w.major} + parts[1] * ${w.minor} + (parts[2] if len(parts) == 3 else 0)`,
      "",
    ].join("\n"),
    "android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt": [
      "    private fun versionCode(version: String): Long {",
      "        val parts = version.split('.')",
      "        val major = parts[0].toLong()",
      `        if (major !in 0..${w.bound} || minor !in 0..${w.bound} || patch !in 0..${w.bound}) fail(R.string.update_invalid_metadata)`,
      `        return major * ${w.major} + minor * ${w.minor} + patch`,
      "    }",
      "",
    ].join("\n"),
    "internal/api/android_update.go": [
      "\tif major > " + w.bound + " || minor > " + w.bound + " || patch > " + w.bound +
        " || m.VersionCode != major*" + w.major + "+minor*" + w.minor + "+patch {",
      "\t\treturn fmt.Errorf(\"version code mismatch\")",
      "\t}",
      "",
    ].join("\n"),
  };
}

function fixture(files) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "versioncode-audit-"));
  for (const [rel, body] of Object.entries(files)) {
    const full = path.join(root, rel);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, body, "utf8");
  }
  return root;
}

test("agreeing sites pass and all four are reported", () => {
  const res = audit.analyze(fixture(sources()));
  assert.equal(res.ok, true, res.problems.join("; "));
  assert.equal(res.sites.length, 4);
  assert.deepEqual(
    res.sites.map(s => [s.major, s.minor, s.maxPart]),
    [[1000000, 1000, 999], [1000000, 1000, 999], [1000000, 1000, 999], [1000000, 1000, 999]],
  );
  assert.match(audit.renderReport(res), /all 4 sites agree/);
});

test("a narrower slot in one site is named instead of passing", () => {
  const files = sources();
  files["internal/api/android_update.go"] = sources(NARROW)["internal/api/android_update.go"];
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /^internal\/api\/android_update\.go: formula 1000\/100 drifts from/);
  assert.match(audit.renderReport(res), /silently disables updates/);
});

test("every site is compared, not just the first pair", () => {
  const files = sources();
  files["scripts/build-android.sh"] = sources(NARROW)["scripts/build-android.sh"];
  files["android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt"] =
    sources(NARROW)["android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt"];
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.deepEqual(
    res.problems.map(p => p.split(":")[0]).sort(),
    [
      "android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt",
      "scripts/build-android.sh",
    ].sort(),
  );
});

test("a bound wider than the slot width collides with the next slot", () => {
  const res = audit.analyze(fixture(sources({ ...WIDE, bound: "1000" })));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 4);
  assert.match(res.problems[0], /accepts parts up to 1000 but the minor slot is only 1000 wide/);
});

test("a moved formula fails the gate instead of dropping out", () => {
  const files = sources();
  files["scripts/build-android.sh"] = "code = parts[0] * 1_000_000 + parts[1] * 1_000\n";
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /build-android\.sh: versionCode formula not found/);
  // The remaining three must still have been compared with each other.
  assert.equal(res.sites.length, 3);
});

test("a missing bound check fails the gate too", () => {
  const files = sources();
  files["android/app/src/main/java/hk/zephyr/terminal/AppUpdater.kt"] =
    "        return major * 1_000_000 + minor * 1_000 + patch\n";
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /AppUpdater\.kt: accepted version-part bound not found/);
});

test("a missing file is reported", () => {
  const files = sources();
  delete files["internal/api/android_update.go"];
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.deepEqual(res.problems, ["internal/api/android_update.go: file not found"]);
});

test("the shipped tree agrees on one formula", () => {
  const res = audit.analyze(path.resolve(__dirname, ".."));
  // Four sites, or the gate is blind: an anchor that stops matching is itself a failure.
  assert.equal(res.sites.length, 4, audit.renderReport(res));
  assert.equal(res.ok, true, audit.renderReport(res));
  assert.deepEqual(
    res.sites.map(s => [s.major, s.minor, s.maxPart]),
    [[1000000, 1000, 999], [1000000, 1000, 999], [1000000, 1000, 999], [1000000, 1000, 999]],
  );
});
