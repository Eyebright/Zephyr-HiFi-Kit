"use strict";
// Unit tests for scripts/versioncode-audit.cjs — run with:
//   node --test scripts/versioncode-audit.test.cjs
// Fixtures are minimal throwaway sources; they exercise the four behaviours the gate promises:
// agreeing sites pass, a narrower slot in any one of them is named, a bound that outgrows the
// slot width is caught, and a source whose formula can no longer be located fails the gate
// instead of quietly dropping out of the comparison. The last case pins the real tree, because a
// gate that cannot find the arithmetic is worthless.
// 站点从两处变三处之后（端点 gradle / 遥控 gradle / 服务端清单校验），"漂移被点名"这一例专门盯
// 遥控包：第二个 APK 一旦自改槽位，它自己那条 OTA 路径会静默失效，而其余两站仍然一致通过。
// 端点 OTA 客户端与构建脚本清单写手是同一号码的第三、第四次复算，夹具一并覆盖。

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const audit = require("./versioncode-audit.cjs");

// The shape every site must share (android-endpoint/app/build.gradle.kts is the origin: the APK
// is built with it, so every other copy has to follow it, not the other way round).
const WIDE = { major: "1_000_000", minor: "1_000", bound: "999" };
// The historical drift: 100-wide slots, which is what the retired terminal copies carried
// while gradle moved on.
const NARROW = { major: "1000", minor: "100", bound: "99" };

const norm = wide => (typeof wide === "string" ? { major: wide, minor: wide, bound: wide } : wide);

// gradle 站与 gradle-remote 站共用同一份 Kotlin DSL 形状（端点写法为源，遥控逐字照抄）。
const gradleBody = w => [
  "val versionParts = releaseVersion.split('.').map { it.toInt() }",
  `require(versionParts.size in 2..3 && versionParts.all { it in 0..${w.bound} })`,
  `val releaseVersionCode = versionParts[0] * ${w.major} + versionParts[1] * ${w.minor} + versionParts.getOrElse(2) { 0 }`,
  "",
].join("\n");

const goBody = w => [
  "\tif major > " + w.bound + " || minor > " + w.bound + " || patch > " + w.bound +
    " || m.VersionCode != major*" + w.major + "+minor*" + w.minor + "+patch {",
  "\t\treturn fmt.Errorf(\"version code mismatch\")",
  "\t}",
  "",
].join("\n");

const updaterBody = w => [
  "    private fun versionCode(version: String): Long {",
  "        val parts = version.split('.')",
  "        val major = parts[0].toLong()",
  `        if (major !in 0..${w.bound} || minor !in 0..${w.bound} || patch !in 0..${w.bound}) fail(R.string.update_invalid_metadata)`,
  `        return major * ${w.major} + minor * ${w.minor} + patch`,
  "    }",
  "",
].join("\n");

const psBody = w => [
  "$Parts = $Version.Split('.')",
  `if (@($Parts | Where-Object { $_ -notmatch '^[0-9]+$' -or [int]$_ -gt ${w.bound} }).Count) {`,
  '    throw "bad version"',
  "}",
  `$Code = [int]$Parts[0] * ${w.major} + [int]$Parts[1] * ${w.minor} + $(if ($Parts.Count -eq 3) { [int]$Parts[2] } else { 0 })`,
  "",
].join("\n");

const GRADLE = "android-endpoint/app/build.gradle.kts";
const REMOTE = "android-remote/android/app/build.gradle.kts";
const SERVER = "internal/api/android_update.go";
const UPDATER = "android-endpoint/app/src/main/java/hk/zephyr/streamendpoint/AppUpdater.kt";
const PS1 = "scripts/build-android-endpoint.ps1";

function sources(wide = WIDE) {
  const w = norm(wide);
  return {
    [GRADLE]: gradleBody(w),
    [REMOTE]: gradleBody(w),
    [SERVER]: goBody(w),
    [UPDATER]: updaterBody(w),
    [PS1]: psBody(w),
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

test("agreeing sites pass and all are reported", () => {
  const res = audit.analyze(fixture(sources()));
  assert.equal(res.ok, true, res.problems.join("; "));
  assert.equal(res.sites.length, audit.SITES.length);
  assert.deepEqual(
    res.sites.map(s => [s.major, s.minor, s.maxPart]),
    audit.SITES.map(() => [1000000, 1000, 999]),
  );
  assert.match(audit.renderReport(res), new RegExp("all " + audit.SITES.length + " sites agree"));
});

test("a narrower slot in one site is named instead of passing", () => {
  const files = sources();
  files[SERVER] = sources(NARROW)[SERVER];
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /^internal\/api\/android_update\.go: formula 1000\/100 drifts from/);
  assert.match(audit.renderReport(res), /silently disables updates/);
});

// 第二个 APK 漂移：这是接入 gradle-remote 站的全部理由。遥控包一旦改槽位，它自己那份
// 清单/覆盖安装会静默失效，而 APK 构建与其余站点依旧一致——只有点名能拦住。
test("a slot-width drift in the remote APK is blocked and named", () => {
  const files = sources();
  files[REMOTE] = gradleBody(norm(NARROW));
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /^android-remote\/android\/app\/build\.gradle\.kts: formula 1000\/100 drifts from/);
  // 点名必须带上具体文件，只报"某处不一致"等于没报。
  assert.match(audit.renderReport(res), /android-remote\/android\/app\/build\.gradle\.kts/);
  assert.match(audit.renderReport(res), /version code: 1 problem\(s\)/);
});

// 端点两条设备/发布侧复算（OTA 客户端、构建脚本清单写手）漂移同样要被点名：
// 前者让设备永远判定清单不比已装包新，后者让服务端校验直接拒单。
test("a slot-width drift in the endpoint manifest writer is blocked and named", () => {
  const files = sources();
  files[PS1] = psBody(norm(NARROW));
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /^scripts\/build-android-endpoint\.ps1: formula 1000\/100 drifts from/);
});

test("a slot-width drift in the endpoint OTA client is blocked and named", () => {
  const files = sources();
  files[UPDATER] = updaterBody(norm(NARROW));
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /AppUpdater\.kt: formula 1000\/100 drifts from/);
});

// 锚点被改写（换语言、挪文件、只是格式重排）时必须以 not found 失败，
// 不能让遥控站静默退出比较——那等于门禁被悄悄拆掉。
test("an unmoved-but-renamed remote script fails the gate", () => {
  const files = sources();
  files[REMOTE] = "android {\n    defaultConfig {\n        versionCode 1\n        versionName \"1.0\"\n    }\n}\n";
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.deepEqual(res.problems, [
    REMOTE + ": versionCode formula not found (remote APK build (releaseVersionCode))",
  ]);
  assert.equal(res.sites.length, audit.SITES.length - 1);
});

test("a bound wider than the slot width collides with the next slot", () => {
  const res = audit.analyze(fixture(sources({ ...WIDE, bound: "1000" })));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, audit.SITES.length);
  assert.match(res.problems[0], /accepts parts up to 1000 but the minor slot is only 1000 wide/);
});

test("a moved formula fails the gate instead of dropping out", () => {
  const files = sources();
  files[SERVER] = "\tif m.VersionCode != major*1_000_000+minor*1_000 {\n\t}\n";
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.equal(res.problems.length, 1, res.problems.join("; "));
  assert.match(res.problems[0], /android_update\.go: versionCode formula not found/);
  // Both gradle sites (endpoint + remote) must still have been parsed and width-checked.
  assert.equal(res.sites.length, audit.SITES.length - 1);
});

test("a missing bound check fails the gate too", () => {
  const files = sources();
  files[UPDATER] = "        return major * 1_000_000 + minor * 1_000 + patch\n";
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.deepEqual(res.problems, [
    UPDATER + ": accepted version-part bound not found (endpoint OTA check)",
  ]);
});

test("a missing file is reported", () => {
  const files = sources();
  delete files[SERVER];
  const res = audit.analyze(fixture(files));
  assert.equal(res.ok, false);
  assert.deepEqual(res.problems, ["internal/api/android_update.go: file not found"]);
});

test("the shipped tree agrees on one formula", () => {
  const res = audit.analyze(path.resolve(__dirname, ".."));
  // Every site, or the gate is blind: an anchor that stops matching is itself a failure.
  assert.equal(res.sites.length, audit.SITES.length, audit.renderReport(res));
  assert.equal(res.ok, true, audit.renderReport(res));
  assert.deepEqual(
    res.sites.map(s => [s.major, s.minor, s.maxPart]),
    audit.SITES.map(() => [1000000, 1000, 999]),
  );
  // 第三站必须真的指向仓库里的遥控工程，而不是某个只存在于夹具里的路径。
  assert.ok(res.sites.some(s => s.file === "android-remote/android/app/build.gradle.kts"));
});
