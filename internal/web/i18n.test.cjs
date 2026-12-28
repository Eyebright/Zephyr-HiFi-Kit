"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const dictionaries = ["i18n-app.js", "i18n-settings.js", "i18n-settings-admin.js", "i18n-features.js", "i18n-errors.js"];

function harness({ saved, languages = ["en-US"], brokenStorage = false } = {}) {
  const storage = new Map(saved === undefined ? [] : [["zephyr-ui-language", saved]]);
  const listeners = new Map(), events = [];
  const context = {
    navigator: { languages },
    localStorage: {
      getItem(key) { if (brokenStorage) throw new Error("blocked"); return storage.get(key) ?? null; },
      setItem(key, value) { if (brokenStorage) throw new Error("blocked"); storage.set(key, value); }
    },
    CustomEvent: class { constructor(type, options) { this.type = type; this.detail = options.detail; } },
    document: {
      documentElement: { lang: "zh-CN" }, querySelectorAll: () => [],
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      dispatchEvent(event) { events.push(event); for (const fn of listeners.get(event.type) || []) fn(event); }
    }
  };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(assets, "i18n.js"), "utf8"), context);
  return { context, storage, events, run: source => vm.runInContext(source, context) };
}

test("defaults to server Chinese and keeps explicit browser choices independent", () => {
  const h = harness();
  assert.equal(h.run("I18n.locale"), "zh-CN");
  h.run("I18n.setDefault('en')");
  assert.equal(h.run("I18n.locale"), "en");
  assert.equal(h.context.document.documentElement.lang, "en");
  assert.equal(h.run("I18n.setPreference('zh-TW')"), true);
  h.run("I18n.setDefault('zh-CN')");
  assert.equal(h.run("I18n.locale"), "zh-TW");
  assert.equal(h.storage.get("zephyr-ui-language"), "zh-TW");
  assert.equal(harness({ saved: h.storage.get("zephyr-ui-language") }).run("I18n.locale"), "zh-TW");
  h.run("I18n.setPreference('server')");
  assert.equal(h.run("I18n.locale"), "zh-CN");
});

test("browser matching handles regional Chinese, English and unsupported languages", () => {
  for (const [languages, expected] of [
    [["zh-HK"], "zh-TW"], [["zh-Hant"], "zh-TW"], [["zh-MO"], "zh-TW"],
    [["zh-Hans-SG"], "zh-CN"], [["en-GB"], "en"], [["de-DE", "en"], "en"], [["fr"], "zh-CN"]
  ]) assert.equal(harness({ saved: "browser", languages }).run("I18n.locale"), expected);
  const h = harness({ saved: "browser", languages: ["fr"] });
  h.run("I18n.setDefault('zh-TW')");
  assert.equal(h.run("I18n.locale"), "zh-TW");
});

test("storage failure preserves the current-session selection", () => {
  const h = harness({ brokenStorage: true });
  assert.equal(h.run("I18n.locale"), "zh-CN");
  assert.equal(h.run("I18n.setPreference('en')"), false);
  assert.equal(h.run("I18n.locale"), "en");
  assert.equal(h.events.length, 1);
  assert.equal(h.events[0].type, "language-changed");
});

test("invalid persisted preferences are ignored and invalid writes rejected", () => {
  const h = harness({ saved: "javascript:alert(1)" });
  assert.equal(h.run("I18n.preference"), "server");
  assert.throws(() => h.run("I18n.setDefault('fr')"), /Unsupported/);
  assert.throws(() => h.run("I18n.setPreference('__proto__')"), /Unsupported/);
  assert.equal(h.run("I18n.locale"), "zh-CN");
});

test("translation preserves untrusted parameters as text without recursively interpolating them", () => {
  const h = harness();
  h.run("I18n.register('test', { line: ['你好 {name}，{count} 首', '你好 {name}，{count} 首', 'Hello {name}, {count} tracks'] })");
  assert.equal(h.run("I18n.t('test.line', {name: '<img onerror=alert(1)>{count}', count: 0})"), "你好 <img onerror=alert(1)>{count}，0 首");
  h.run("I18n.setPreference('en')");
  assert.equal(h.run("I18n.t('test.line', {name: '音乐随心而动', count: 2})"), "Hello 音乐随心而动, 2 tracks");
  assert.equal(h.run("I18n.t('missing.key')"), "missing.key");
});

test("formatters follow locale without changing source timestamps or values", () => {
  const h = harness({ saved: "en" });
  assert.equal(h.run("I18n.number(12345.6)"), new Intl.NumberFormat("en").format(12345.6));
  assert.equal(h.run("I18n.relative(-2, 'minute')"), "2 minutes ago");
  assert.equal(h.run("I18n.date('invalid')"), "—");
  const iso = "2026-11-20T12:00:00Z", options = { year: "numeric", month: "long", day: "numeric", timeZone: "UTC" };
  assert.equal(h.run(`I18n.date(${JSON.stringify(iso)}, ${JSON.stringify(options)})`), new Intl.DateTimeFormat("en", options).format(new Date(iso)));
});

test("only marked UI elements are translated, not arbitrary user content", () => {
  const h = harness({ saved: "en" }), user = { textContent: "设置" };
  const title = { textContent: "设置", getAttribute: () => "core.settings" };
  const placeholder = { getAttribute: () => "core.search", setAttribute(name, value) { this[name] = value; } };
  h.context.document.querySelectorAll = selector => selector === "[data-i18n]" ? [title] : selector === "[data-i18n-placeholder]" ? [placeholder] : [];
  h.run("I18n.apply()");
  assert.equal(title.textContent, "Settings");
  assert.equal(placeholder.placeholder, "Global search");
  assert.equal(user.textContent, "设置");
});

test("message codes select translations while unknown diagnostics stay intact", () => {
  const h = harness({ saved: "en" });
  h.run("I18n.register('errors', { denied: ['操作被拒绝', '操作遭拒絕', 'Operation denied'] })");
  assert.equal(h.run("I18n.message({message_code:'errors.denied',error:'原始诊断'})"), "Operation denied");
  assert.match(h.run("I18n.message({error:'disk full offline'})"), /Original diagnostic: disk full offline/);
  assert.equal(h.run("I18n.detail('歌曲名称')"), "歌曲名称");
  h.run("I18n.register('errors', { bad_request: ['请求无效', '請求無效', 'Invalid request'] })");
  assert.equal(h.run("I18n.message({message_code:'errors.bad_request',error:'路径 /音乐 无效'})"), "Invalid request");
  assert.match(h.run("I18n.message({message_code:'errors.bad_request',error:'path /music invalid'})"), /Invalid request\nOriginal diagnostic: path \/music invalid/);
  assert.match(h.run("I18n.message({message_code:'errors.denied',detail:'external stderr'})"), /Operation denied\nOriginal diagnostic: external stderr/);
  h.run("I18n.setPreference('zh-TW')");
  assert.equal(h.run("I18n.message({message_code:'errors.bad_request',error:'路径 /音乐 无效'})"), "請求無效");
  assert.match(h.run("I18n.message({message_code:'errors.bad_request',error:'路徑 /音樂 無效'})"), /請求無效\n原始診斷：路徑 \/音樂 無效/);
  h.run("I18n.setPreference('zh-CN')");
  assert.match(h.run("I18n.message({message_code:'errors.bad_request',error:'路径 /音乐 无效'})"), /请求无效\n原始诊断：路径 \/音乐 无效/);
});

test("initial locale follows the server-rendered shell language without writing storage", () => {
  const storage = new Map([["zephyr-ui-language", "server"]]);
  const writes = [];
  const context = {
    navigator: { languages: ["en-US"] },
    localStorage: {
      getItem(key) { return storage.get(key) ?? null; },
      setItem(key, value) { writes.push([key, value]); storage.set(key, value); }
    },
    document: { documentElement: { lang: "en" }, querySelectorAll: () => [], addEventListener() {} }
  };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(assets, "i18n.js"), "utf8"), context);
  assert.equal(vm.runInContext("I18n.locale", context), "en");
  assert.equal(context.document.documentElement.lang, "en");
  vm.runInContext("I18n.setDefault('zh-TW')", context);
  assert.equal(vm.runInContext("I18n.locale", context), "zh-TW");
  assert.deepEqual(writes, []);
});

test("catalog sources have no duplicate keys and zh-TW has no simplified-only characters", () => {
  const simplified = /[时这为说会对发实现见动务单选择电话开关线网体数据记录设项应该从与进还过将无个么吗让给获输错视频专备间两图导内补环门问题长条头显标签认证语读写听声乐书车东马鱼龙华国爱广学觉义礼万亿币银钱价买卖费资产业术农铁钢红绿蓝复种历压边变处传断队难点热启码软构层删闭仅临优状态总览确检测试验锁凭载远连续]/;
  for (const file of dictionaries) {
    const source = assetSource(file);
    const seen = new Map();
    source.split("\n").forEach((line, index) => {
      const match = line.match(/^\s*"((?:[^"\\]|\\.)*)":\s*\[\s*"((?:[^"\\]|\\.)*)"\s*,\s*"((?:[^"\\]|\\.)*)"\s*,\s*"((?:[^"\\]|\\.)*)"/);
      if (!match) return;
      assert.ok(!seen.has(match[1]), file + ":" + (index + 1) + " duplicate key " + match[1] + " (first at line " + seen.get(match[1]) + ")");
      seen.set(match[1], index + 1);
      assert.ok(!simplified.test(match[3]), file + ":" + (index + 1) + " zh-TW contains simplified character: " + match[3]);
      assert.ok(!/[\u3400-\u9fff]/.test(match[4]), file + ":" + (index + 1) + " en contains CJK: " + match[4]);
    });
  }
});

test("request errors keep non-JSON and nested diagnostics visible", async () => {
  const h = harness({ saved: "en" });
  h.context.window = h.context;
  h.context.document.querySelector = () => null;
  for (const file of ["i18n-app.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "control-player.js"]) vm.runInContext(assetSource(file), h.context);
  for (const text of ["disk full 原始 stderr", JSON.stringify({ error: { message: "disk full 原始 stderr" } })]) {
    h.context.fetch = async () => ({ ok: false, status: 502, text: async () => text });
    await assert.rejects(h.run("req('GET','/fixture')"), error => {
      assert.equal(error.status, 502);
      assert.equal(error.rawMessage, "disk full 原始 stderr");
      assert.match(error.message, /Original diagnostic: disk full 原始 stderr/);
      return true;
    });
  }
});

test("all catalogs have three nonempty translations and identical interpolation parameters", () => {
  const all = new Map();
  const absorb = (full, variants) => {
    assert.ok(!all.has(full), "duplicate key: " + full);
    assert.equal(variants.length, 3, full);
    const placeholders = value => [...new Set([...value.matchAll(/\{(\w+)\}/g)].map(m => m[1]))].sort();
    for (const variant of variants) {
      assert.equal(typeof variant, "string", full);
      assert.ok(variant.trim(), "empty translation: " + full);
      assert.deepEqual(placeholders(variant), placeholders(variants[0]), "placeholder mismatch: " + full);
    }
    all.set(full, variants);
  };
  const context = vm.createContext({
    I18n: { register(namespace, entries) { for (const [key, variants] of Object.entries(entries)) absorb(namespace + "." + key, variants); } },
    // 阶段 D2b-2b: the lazy remainder merges through the kernel hook; stand in for
    // it so its keys face the same contract — and the duplicate assert proves the
    // boot/admin halves stay disjoint.
    settingsMergeAdminEntries(entries) { for (const [source, translations] of Object.entries(entries)) absorb("settings." + source, [source, ...translations]); }
  });
  for (const file of dictionaries) vm.runInContext(assetSource(file), context, { filename: file });
  assert.ok(all.size > 100, "catalogs must cover the whole console");
  // 阶段 D2c: the two management clusters moved out of app.js into the lazy bundles; they
  // still have to answer for every key they address.
  for (const file of ["realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "settings-kernel.js", "admin-views.js", "terminal-ops.js", "settings.js", "experience.js", "library-browser.js", "favorites.js", "control-player.js", "terminal-center.js", "terminal-install.js"]) {
    const source = assetSource(file);
    for (const match of source.matchAll(/I18n\.t\(\s*["']([^"']+)["']\s*[,)]/g)) assert.ok(all.has(match[1]) || match[1].startsWith("core."), file + " missing " + match[1]);
    for (const match of source.matchAll(/app[TH]\(\s*["']([^"']+)["']\s*[,)]/g)) assert.ok(all.has("app." + match[1]), file + " missing app." + match[1]);
    // F4: lbT/fvT/tcT are now aliases of app.js's featT — scan the shared name too so any
    // direct features call in app.js keeps being validated against i18n-features.js.
    for (const match of source.matchAll(/(?:lb|fv|tc|ti|feat)T\(\s*["']([^"']+)["']\s*[,)]/g)) assert.ok(all.has("features." + match[1]), file + " missing features." + match[1]);
  }
});

/* ---------- 阶段 D2a (方案 §6): per-language boot chunks ---------- */

const chunkLocales = ["zh-CN", "zh-TW", "en"];

test("the per-language chunks cover the trilingual boot domains exactly", () => {
  const trilingual = new Map();
  for (const [domain, file] of [["app", "i18n-app.js"], ["features", "i18n-features.js"], ["errors", "i18n-errors.js"]]) {
    const parseContext = vm.createContext({ I18n: {
      register(ns, entries) {
        assert.equal(ns, domain);
        for (const [key, variants] of Object.entries(entries)) trilingual.set(domain + "." + key, variants);
      }
    } });
    vm.runInContext(assetSource(file), parseContext, { filename: file });
  }
  assert.ok(trilingual.size > 1000, "sanity: boot domains are the bulk of the catalog");
  for (let index = 0; index < chunkLocales.length; index++) {
    const locale = chunkLocales[index];
    const seen = new Map();
    const context = vm.createContext({ I18n: { registerLocale(registered, ns, entries) {
      assert.equal(registered, locale, "a chunk must register only its own locale");
      for (const [key, value] of Object.entries(entries)) {
        assert.equal(typeof value, "string");
        seen.set(ns + "." + key, value);
      }
    } } });
    vm.runInContext(fs.readFileSync(path.join(assets, "i18n", locale + ".js"), "utf8"), context, { filename: "i18n/" + locale + ".js" });
    assert.deepEqual([...seen.keys()].sort(), [...trilingual.keys()].sort(), locale + " chunk key set");
    for (const [key, variants] of trilingual) {
      assert.equal(seen.get(key), variants[index], key + " in " + locale);
    }
  }
});

test("an unloaded locale lazy-loads its chunk, repaints on load, and arrays never downgrade", () => {
  const injected = [];
  const context = {
    console, Object, Array, Map, Set, String, Number, Boolean, RegExp, JSON, Date, Intl, Math,
    Symbol, TypeError, RangeError,
    navigator: { languages: ["en-US"] },
    localStorage: { getItem: () => null, setItem() {} },
    CustomEvent: class { constructor(type, options) { this.type = type; this.detail = options.detail; } },
    document: {
      documentElement: { lang: "zh-CN" },
      head: { appendChild(el) { injected.push(el); } },
      querySelectorAll: () => [],
      createElement: () => ({ src: "", onload: null, addEventListener(type, fn) { this["on" + type] = fn; } }),
      addEventListener() {}, dispatchEvent() {}
    }
  };
  vm.createContext(context);
  const run = source => vm.runInContext(source, context);
  run(fs.readFileSync(path.join(assets, "i18n.js"), "utf8"));
  run(fs.readFileSync(path.join(assets, "i18n", "zh-CN.js"), "utf8")); // the boot writer's equivalent
  assert.equal(run("I18n.locale"), "zh-CN");
  assert.equal(run('I18n.t("app.m065")'), "主页");
  assert.equal(run('I18n.localeReady("en")'), false);
  run('I18n.setPreference("en")');
  assert.equal(injected.length, 1, "switching injects exactly one script");
  assert.equal(injected[0].src, "/i18n/en.js");
  assert.equal(run('I18n.t("app.m065")'), "主页", "before the chunk lands the UI keeps readable text, not raw keys");
  run(fs.readFileSync(path.join(assets, "i18n", "en.js"), "utf8"));
  injected[0].onload({});
  assert.equal(run('I18n.t("app.m065")'), "Home", "the load event repaints through notify()");
  run('I18n.setPreference("server")');
  assert.equal(injected.length, 1, "returning to a loaded locale never re-injects");
  // A trilingual register must win over later per-language registrations.
  run(fs.readFileSync(path.join(assets, "i18n-app.js"), "utf8"));
  run('I18n.setPreference("zh-TW")');
  assert.equal(run('I18n.t("app.m065")'), "主頁");
});

test("the shell boots exactly one locale chunk and retired files stay off index/sw", () => {
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  const engine = index.indexOf('<script src="/i18n.js"></script>');
  const boot = index.indexOf(`document.write('<scr' + 'ipt ' + attr`);
  const settings = index.indexOf('<script src="/i18n-settings.js"></script>');
  const app = index.indexOf('<script src="/app.js"></script>');
  assert.ok(engine > -1 && engine < boot && boot < settings && settings < app,
    "order: engine, boot loader, settings dictionary, then app.js");
  for (const retired of ["/i18n-app.js", "/i18n-features.js", "/i18n-errors.js"]) {
    assert.ok(!index.includes('src="' + retired + '"'), "index must not load " + retired);
  }
  // Neither half of the injected tag may ever read as a literal asset reference.
  const writer = index.slice(boot, settings);
  assert.ok(writer.includes(`' + attr + '="/i18n/`), "the tag attribute is assembled at runtime, never spelled out");
  assert.ok(!writer.includes('ipt src="'), "no literal script-tag src spelling inside the boot writer");
  assert.ok(!/<script src="\/i18n\//.test(writer), "no full literal script tag inside the boot writer");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.match(sw, /"\/i18n\.js", "\/i18n\/zh-CN\.js", "\/i18n\/zh-TW\.js", "\/i18n\/en\.js", "\/i18n-settings\.js"/, "the precache carries all three chunks");
  for (const retired of ["i18n-app", "i18n-features", "i18n-errors"]) {
    assert.ok(!sw.includes('"/' + retired + '.js"'), "sw must drop the retired /" + retired + ".js");
  }
});

/* ---------- 阶段 D2b-2b (方案 §6): settings dictionary admin-boundary split ---------- */
test("the settings catalog partitions exactly between boot copy and the lazy remainder", () => {
  // The generator preserves the source line's own indent, so accept any depth.
  const parseKeys = file => [...assetSource(file)
    .matchAll(/^ +"((?:[^"\\]|\\.)*)":\s*\[/gm)].map(m => JSON.parse('"' + m[1] + '"'));
  const boot = new Set(parseKeys("i18n-settings.js"));
  const admin = new Set(parseKeys("i18n-settings-admin.js"));
  const source = new Set(JSON.parse(fs.readFileSync(path.join(__dirname, "..", "..", "frontend", "packages", "i18n", "settings.json"), "utf8"))
    .lines.filter(l => l.values).map(l => l.key));
  assert.deepEqual([...boot].filter(k => admin.has(k)), [], "the two halves must be disjoint");
  assert.deepEqual([...new Set([...boot, ...admin])].sort(), [...source].sort(), "boot ∪ admin must recreate the JSON source key set");
  // The eager half keeps the original registration contract; the lazy half only
  // speaks through the kernel merge hook, so it can never load before it.
  const bootSrc = fs.readFileSync(path.join(assets, "i18n-settings.js"), "utf8");
  const adminSrc = fs.readFileSync(path.join(assets, "i18n-settings-admin.js"), "utf8");
  assert.match(bootSrc, /I18n\.register\("settings", Object\.fromEntries\(Object\.entries\(SETTINGS_I18N_ENTRIES\)/);
  assert.match(adminSrc, /^settingsMergeAdminEntries\(SETTINGS_I18N_ADMIN_ENTRIES\);$/m);
  assert.ok(!adminSrc.includes("I18n.register"), "only the kernel hook may register the remainder");
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(!index.includes('="/i18n-settings-admin.js"'), "the remainder is lazy, never a synchronous tag");
  // 阶段 D2c: the generator excludes admin-views.js from the boot corpus, so the moved
  // cluster's console copy lands in the remainder half and never re-enters the boot file.
  assert.ok(!index.includes('="/admin-views.js"'), "admin-views.js is lazy, never a synchronous tag");
  assert.ok(!index.includes('="/terminal-ops.js"'), "terminal-ops.js is lazy, never a synchronous tag");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.ok(sw.includes('"/i18n-settings-admin.js"'), "the offline precache carries the remainder for the lazy admin bundle");
  assert.ok(sw.includes('"/admin-views.js"'), "the offline precache carries the moved admin views");
  assert.ok(sw.includes('"/terminal-ops.js"'), "the offline precache carries the moved terminal ops");
});
