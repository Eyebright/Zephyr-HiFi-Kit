"use strict";
/* 阶段 D2b (方案 §6): the terminal workspace (terminal-center/topology/terminal-install)
   left the synchronous shell for a lazy bundle keyed on the first 播放设备 visit, and
   阶段 D2b-2 moved the settings console into the "admin" bundle keyed on the first 设置
   visit — settings-kernel.js stays eager so boot-facing auth/session/copy primitives work.
   阶段 D2c adds the two management clusters app.js used to carry inline: terminal-ops.js
   (bulk node actions, the SSH add-node wizard, the OS / netdiag / console / config node
   drawers) closes the terminal bundle, and admin-views.js (CATALOG, KEYS & LICENSE,
   AUDIT, ALERTS) enters the admin bundle between the console copy and the console, which
   calls shellKeys/paintLicense/refreshCatalog out of it.
   These guards pin the manifest, the load-order dependency chain, the offline
   precache membership, every router guard, the kernel/console boundary, the shared-global
   no-redeclaration contract, and the loader behaviour itself. */
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");

const BUNDLE = ["/terminal-center.css", "/terminal-center.js", "/topology.css", "/topology.js", "/terminal-install.js", "/terminal-ops.js"];
// 阶段 D2b-2b: the console-only settings copy merges before the console evaluates.
// 阶段 D2c: admin-views.js sits between them — the console reads its globals.
const ADMIN_BUNDLE = ["/i18n-settings-admin.js", "/admin-views.js", "/settings.js"];

test("index dropped both lazy bundles and app.js owns the manifest", () => {
  const html = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  for (const url of BUNDLE) assert.ok(!html.includes('="' + url + '"'), url + " must not be referenced by index.html");
  // 阶段 D2b-2: the console itself is lazy; only the kernel tag is eager. The
  // kernel's own src does not contain the literal "/settings.js" substring.
  assert.ok(!html.includes('="/settings.js"'), "/settings.js must not be referenced by index.html");
  assert.ok(!html.includes('="/i18n-settings-admin.js"'), "/i18n-settings-admin.js must not be referenced by index.html");
  // 阶段 D2c: the two new clusters are lazy too; nothing may pre-reference them in the shell.
  for (const url of ["/admin-views.js", "/terminal-ops.js"]) assert.ok(!html.includes('="' + url + '"'), url + " must not be referenced by index.html");
  assert.ok(html.includes('<script src="/settings-kernel.js"></script>'), "the admin kernel stays eager");
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  const manifest = app.match(/const LAZY_BUNDLES = \{[\s\S]*?\};/);
  assert.ok(manifest, "app.js must define the LAZY_BUNDLES manifest");
  for (const url of BUNDLE) assert.ok(manifest[0].includes('"' + url + '"'), url + " missing from LAZY_BUNDLES");
  assert.ok(manifest[0].includes('admin: ["/i18n-settings-admin.js", "/admin-views.js", "/settings.js"]'), "the admin bundle merges the console copy, then the moved view cluster, then the console");
  assert.ok(manifest[0].indexOf("/terminal-center.css") < manifest[0].indexOf("/terminal-center.js"), "workspace stylesheet lands before its script");
  assert.ok(manifest[0].indexOf("/terminal-center.js") < manifest[0].indexOf("/topology.js"), "topology loads after its host workspace");
  assert.ok(manifest[0].indexOf("/topology.css") < manifest[0].indexOf("/topology.js"), "map stylesheet lands before its script");
  assert.ok(manifest[0].indexOf("/topology.js") < manifest[0].indexOf("/terminal-install.js"), "the installer needs both of them first");
  // 阶段 D2c: both moved assets land last in their bundle — they only reach trunk globals.
  assert.ok(manifest[0].indexOf("/terminal-install.js") < manifest[0].indexOf("/terminal-ops.js"), "the ops cluster trails the installer");
  assert.ok(manifest[0].indexOf("/i18n-settings-admin.js") < manifest[0].indexOf("/admin-views.js"), "the moved cluster waits for the console copy");
  assert.ok(manifest[0].indexOf("/admin-views.js") < manifest[0].indexOf("/settings.js"), "the console needs the moved cluster first");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  for (const url of [...BUNDLE, ...ADMIN_BUNDLE, "/settings-kernel.js"]) assert.ok(sw.includes('"' + url + '"'), url + " must stay precached for the offline lazy load");
});

test("every router entry point into the lazy bundle is guarded", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /function terminalBundleReady\(\) \{/);
  assert.match(app, /if \(typeof cleanupTerminalCenter === "function"\) cleanupTerminalCenter\(\);/);
  assert.match(app, /if \(!terminalBundleReady\(\)\) return;/, "refreshFor must skip devices reads until the bundle lands");
  assert.match(app, /typeof refreshTerminalCenter === "function"/, "no bare refreshTerminalCenter call may survive");
  assert.ok(!/await repaintJob\(id\); refreshTerminalCenter\(\);/.test(app), "the job drawer must not reach the workspace bare");
  assert.match(app, /"lazy-retry": \(\) => \{ viewToken\+\+; paintViewShell\(S\.view, viewToken\); \},/);
  const xp = fs.readFileSync(path.join(assets, "experience.js"), "utf8");
  assert.match(xp, /pendingDevTab: ""/, "XP carries the deferred sub-tab intent");
  assert.match(xp, /XP\.pendingDevTab = mode;/, "openDevicesTab stashes instead of dropping an early click");
  // 阶段 D2b-2: the same three gates exist for the settings console.
  assert.match(app, /function adminBundleReady\(\) \{/);
  assert.match(app, /if \(!adminBundleReady\(\)\) return;/, "refreshFor must skip settings reads until the console lands");
  assert.match(app, /if \(v === "settings"\) return typeof shellSettings === "function" \? shellSettings\(\) : "";/, "shellFor must not call the missing console");
  // 阶段 D2c: keys and audit moved into the admin bundle, so the router gates them too and
  // every shell/refresh path probes them — a bare read is a ReferenceError, not undefined.
  assert.match(app, /function bundleForView\(v\) \{ return v === "devices" \? "terminal" : \(v === "settings" \|\| v === "keys" \|\| v === "audit"\) \? "admin" : ""; \}/, "keys and audit ride the admin bundle");
  assert.match(app, /if \(v === "keys"\) return typeof shellKeys === "function" \? shellKeys\(\) : "";/, "shellFor must not call the missing keys shell");
  assert.match(app, /if \(v === "audit"\) return typeof shellAudit === "function" \? shellAudit\(\) : "";/, "shellFor must not call the missing audit shell");
  assert.match(app, /else if \(v === "keys"\) await \(typeof refreshKeys === "function" \? refreshKeys\(\) : null\);/, "refreshFor must skip the keys read until the bundle lands");
  assert.match(app, /else if \(v === "audit"\) await \(typeof refreshAudit === "function" \? refreshAudit\(\) : null\);/, "refreshFor must skip the audit read until the bundle lands");
  // The eager entry points that reach a moved cluster open the bundle first.
  assert.match(app, /"bell": \(\) => \{ if \(typeof openAlerts === "function"\) openAlerts\(\); else lazyBundle\("admin"\)\.then\(\(\) => openAlerts\(\)\)/, "the bell pulls the admin bundle");
  assert.match(app, /"audit-drawer": \(\) => \{ if \(typeof openAuditDrawer === "function"\) openAuditDrawer\(\); else lazyBundle\("admin"\)/, "the audit drawer pulls the admin bundle");
  assert.match(app, /"goto-add-node": \(\) => \{ setView\("nodes"\); if \(typeof openWizard === "function"\) openWizard\(\); else lazyBundle\("terminal"\)/, "the add-node shortcut pulls the terminal bundle");
  assert.match(app, /else if \(v === "audit" && typeof paintAudit === "function"\) paintAudit\(\);/, "the search repaint must not reach the moved audit painter bare");
  const xpOps = fs.readFileSync(path.join(assets, "experience.js"), "utf8");
  assert.match(xpOps, /"xp-add-node": \(\) => \{ if \(settingsRequireAdmin\(\)\) \{ setView\("devices"\); if \(typeof openWizard === "function"\) openWizard\(\); else lazyBundle\("terminal"\)/, "the onboarding add-node action pulls the terminal bundle");
  assert.match(xp, /else if \(S\.view === "audit" && typeof paintAudit === "function"\)/, "the language repaint must not reach the moved painter bare");
});

/* 阶段 D2c: the classic-script global contract — a top-level const/let redeclared by a
   lazily injected asset is a fatal SyntaxError at injection time, and a function the trunk
   still declares would silently win. Every symbol the two new assets own must therefore be
   gone from app.js, and the pair must stay disjoint from the eager assets too. */
test("the moved management clusters declare nothing the trunk still owns", () => {
  const decl = src => [...src.matchAll(/^(?:async\s+)?(?:function|const|let|var)\s+([A-Za-z0-9_$]+)/gm)].map(m => m[1]);
  const read = f => fs.readFileSync(path.join(assets, f), "utf8");
  const app = read("app.js");
  const moved = { "admin-views.js": decl(read("admin-views.js")), "terminal-ops.js": decl(read("terminal-ops.js")) };
  for (const [file, names] of Object.entries(moved)) {
    assert.ok(names.length > 40, file + " must carry the moved declarations");
    for (const n of [...app.matchAll(/^(?:async\s+)?(?:function|const|let|var)\s+([A-Za-z0-9_$]+)/gm)].map(m => m[1])) {
      assert.ok(!names.includes(n), file + " redeclares " + n + " which app.js still owns");
    }
  }
  // The trunk's own copy of the moved symbols is gone, with the documented exceptions.
  for (const keep of ["tcManage", "nodeAuth", "deleteNodes", "tile", "CMD_ZH", "canManage", "fmtDur", "codecBadge", "jobNodes", "refreshUpdate"]) {
    assert.ok(new RegExp("^(?:async\\s+)?(?:function|const|let|var)\\s+" + keep + "\\b", "m").test(app), keep + " must stay in the trunk");
  }
  for (const gone of ["shellCatalog", "paintApps", "paintBoms", "aptSrcDel", "shellKeys", "paintAudit", "openAlerts", "openWizard", "openOsDrawer", "openConfig", "bulkDelete"]) {
    assert.ok(!new RegExp("^(?:async\\s+)?(?:function|const|let|var)\\s+" + gone + "\\b", "m").test(app), gone + " must leave the trunk");
  }
  // Loading the whole chain in one realm must not throw a redeclaration SyntaxError.
  const h = harness();
  for (const f of ADMIN_BUNDLE.concat("/terminal-ops.js").map(u => u.slice(1))) h.run(fs.readFileSync(path.join(assets, f), "utf8").replace(/"use strict";\n?/, ""));
  assert.equal(h.run("typeof shellCatalog + typeof openWizard"), "functionfunction");
});

test("the admin kernel owns boot primitives and the console never redeclares them", () => {
  const kernel = fs.readFileSync(path.join(assets, "settings-kernel.js"), "utf8");
  const console = fs.readFileSync(path.join(assets, "settings.js"), "utf8");
  // Boot-facing affordances (onboarding 补充管理员姓名, footer 锁定管理员) must work
  // before the console lands, so these keys live in the kernel's ACT block.
  assert.match(kernel, /Object\.assign\(ACT, \{[\s\S]*?"settings-open": ds => openSettings/, "kernel owns settings-open");
  assert.match(kernel, /"settings-logout": \(\) => settingsLogout\(\)/, "kernel owns settings-logout");
  assert.match(kernel, /addEventListener\("submit"[\s\S]*data-settings-form/, "kernel owns the settings-form submit router");
  assert.ok(!console.includes('"settings-open":'), "the console must not re-register the kernel action");
  assert.ok(!console.includes('"settings-logout":'), "the console must not re-register the kernel action");
  assert.ok(!/addEventListener\("submit"[\s\S]{0,200}data-settings-form/.test(console), "exactly one settings-form submit router may exist");
  // The kernel/console split is a shared-globals contract: any redeclaration of a
  // kernel const/let in the console is a fatal SyntaxError at injection time.
  for (const sym of ["SETTINGS", "settingsRefreshSession", "openSettings", "settingsT", "settingsButton", "settingsLogout", "settingsMergeAdminEntries"]) {
    const decl = new RegExp("^(?:async\\s+)?(?:const|let|var|function)\\s+" + sym + "\\b", "m");
    assert.ok(decl.test(kernel), sym + " must stay in the kernel");
    assert.ok(!decl.test(console), sym + " must not be redeclared by the console");
  }
  // The kernel's two console references are load-order tolerant.
  assert.match(kernel, /typeof settingsAnchorsJump === "function"/, "the anchor jump waits for the console");
  assert.match(kernel, /typeof refreshSettings === "function"/, "the authenticate tail waits for the console");
  // 阶段 D2b-2b: the lazy dictionary half may only speak through the kernel hook.
  const adminDict = fs.readFileSync(path.join(assets, "i18n-settings-admin.js"), "utf8");
  assert.match(adminDict, /^settingsMergeAdminEntries\(SETTINGS_I18N_ADMIN_ENTRIES\);$/m, "the remainder merges via the kernel hook");
  assert.match(kernel, /Object\.assign\(SETTINGS_I18N_ENTRIES, entries\)/, "the merge extends the shared registry");
  assert.match(kernel, /settingsTranslationIndex = null;/, "the merge invalidates the built reverse index");
});

function harness() {
  const injected = [];
  const elements = new Map();
  const mini = () => ({
    dataset: {}, html: "", value: "", textContent: "", offsetWidth: 0,
    classList: { add() {}, remove() {}, contains() { return false; }, toggle() {} },
    contains: () => false, matches: () => false
  });
  for (const id of ["view", "nav", "modal-root", "drawer-root", "confirm-root", "toast-root", "player-bar-root", "pair-gate-root", "conn-banner", "global-search", "brand-ver", "onboarding-root"]) elements.set("#" + id, mini());
  Object.defineProperties(elements.get("#view"), {
    innerHTML: { get() { return this.html; }, set(v) { this.html = String(v); } }
  });
  const document = {
    hidden: false,
    documentElement: { lang: "zh-CN", getAttribute: () => null, setAttribute() {}, classList: { add() {}, remove() {}, contains() { return false; } } },
    getElementById: id => elements.get("#" + id) || null,
    querySelector: s => (s.startsWith("#") ? elements.get(s) || null : null),
    querySelectorAll: () => [],
    addEventListener() {}, dispatchEvent() { return true; },
    createElement: tag => ({ tagName: tag, src: "", href: "", rel: "", onload: null, onerror: null, addEventListener(type, fn) { this["on" + type] = fn; } }),
    head: { appendChild(node) { injected.push(node); } }
  };
  const context = {
    console, URL, URLSearchParams, AbortController, JSON, Math, Number, String, Boolean, Array, Object, Date, Intl, Map, Set, RegExp, Error, TypeError, Promise, Symbol,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask: fn => Promise.resolve().then(fn),
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    CustomEvent: class { constructor(type, opts) { this.type = type; this.detail = opts && opts.detail; } },
    navigator: { languages: ["zh-CN"] }, location: { origin: "http://localhost", protocol: "http:", host: "localhost" },
    MutationObserver: class { observe() {} disconnect() {} },
    document, fetch: async () => { throw new Error("offline harness"); }
  };
  context.window = context;
  vm.createContext(context);
  // The boot chain as index.html now ships it: no terminal-center, no topology,
  // and no settings console — only settings-kernel.js is eager.
  for (const file of ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "settings-kernel.js"]) {
    vm.runInContext(assetSource(file), context, { filename: file });
  }
  const run = code => vm.runInContext(code, context);
  run('req = async () => ({}); toast = () => {}; refreshPlayerBar = async () => {}; refreshOverview = async () => {}; paintOverview = () => {}; refreshListening = async () => {};');
  return { run, injected, view: elements.get("#view"), flush: () => new Promise(resolve => setImmediate(resolve)) };
}
const assetPath = node => node.src || node.href;
const PLACEHOLDER = "正在加载终端管理组件";

async function settle(h) {
  for (let guard = 0; guard < 40; guard++) {
    const pending = h.injected.find(node => !node.__fired);
    if (!pending) return;
    pending.__fired = true;
    if (pending.onload) pending.onload({});
    await h.flush();
  }
  throw new Error("lazy chain did not drain");
}

test("the first devices visit injects the bundle once, in manifest order", async () => {
  const h = harness();
  h.run('setView("devices")');
  assert.match(h.view.innerHTML, new RegExp(PLACEHOLDER), "the placeholder keeps the view actionable");
  assert.ok(!h.view.innerHTML.includes("lazy-retry"), "a healthy load shows no retry affordance");
  assert.deepEqual(h.injected.map(assetPath), ["/terminal-center.css"], "assets stream one at a time");
  for (let i = 0; i < BUNDLE.length; i++) {
    assert.equal(h.injected.length, i + 1, "injection " + (i + 1) + " follows the manifest");
    assert.equal(assetPath(h.injected[i]), BUNDLE[i]);
    h.injected[i].__fired = true;
    h.injected[i].onload({});
    await h.flush();
  }
  assert.ok(!h.view.innerHTML.includes(PLACEHOLDER), "the live shell replaces the placeholder once the bundle lands");
  h.run('setView("overview"); setView("devices")');
  assert.equal(h.injected.length, BUNDLE.length, "re-entering the view never re-fetches the bundle");
});

test("a navigation away during the load wins: the stale answer never repaints", async () => {
  const h = harness();
  h.run('setView("devices")');
  assert.match(h.view.innerHTML, new RegExp(PLACEHOLDER));
  h.run('setView("overview")');
  assert.ok(h.view.innerHTML.includes("YOUR LISTENING ROOM"), "the live view keeps its own shell");
  await settle(h);
  assert.ok(h.view.innerHTML.includes("YOUR LISTENING ROOM"), "a settled bundle never paints over a newer view");
  assert.ok(!h.view.innerHTML.includes(PLACEHOLDER));
});

test("a failed bundle converges on retry and re-injects on demand", async () => {
  const h = harness();
  h.run('setView("devices")');
  h.injected[0].onerror({});
  await h.flush();
  assert.match(h.view.innerHTML, /data-act="lazy-retry"/, "the error state must be actionable");
  h.run('ACT["lazy-retry"]()');
  assert.equal(h.injected.length, 2, "retry starts a fresh round from the top of the manifest");
  assert.equal(assetPath(h.injected[1]), BUNDLE[0]);
  assert.ok(!h.view.innerHTML.includes("lazy-retry"), "the retry replaces the error card with the placeholder");
  await settle(h);
  assert.ok(!h.view.innerHTML.includes(PLACEHOLDER), "the retried bundle paints the workspace");
});

/* ---------- 阶段 D2b-2: the settings console rides the admin bundle ---------- */
const ADMIN_PLACEHOLDER = "正在加载设置界面";

test("the first settings visit injects the console once and re-entry never refetches", async () => {
  const h = harness();
  h.run('setView("settings")');
  assert.match(h.view.innerHTML, new RegExp(ADMIN_PLACEHOLDER), "the admin placeholder names the settings load");
  assert.ok(!h.view.innerHTML.includes(PLACEHOLDER), "the terminal placeholder never leaks into the settings view");
  assert.deepEqual(h.injected.map(assetPath), [ADMIN_BUNDLE[0]], "the dictionary merges before the console lands");
  await settle(h);
  assert.deepEqual(h.injected.map(assetPath), ADMIN_BUNDLE, "both halves stream once, in manifest order");
  assert.ok(!h.view.innerHTML.includes(ADMIN_PLACEHOLDER), "the placeholder is replaced once the bundle lands");
  h.run('setView("overview"); setView("settings")');
  assert.equal(h.injected.length, ADMIN_BUNDLE.length, "re-entering the view never re-fetches the bundle");
});

test("a failed console converges on retry and re-injects on demand", async () => {
  const h = harness();
  h.run('setView("settings")');
  h.injected[0].onerror({});
  await h.flush();
  assert.match(h.view.innerHTML, /data-act="lazy-retry"/, "the error state must be actionable");
  h.run('ACT["lazy-retry"]()');
  assert.equal(h.injected.length, 2, "retry re-opens the admin bundle");
  assert.equal(assetPath(h.injected[1]), ADMIN_BUNDLE[0]);
  await settle(h);
  assert.ok(!h.view.innerHTML.includes(ADMIN_PLACEHOLDER), "the retried console replaces the placeholder");
});

test("the kernel keeps auth actions routable before the console lands", async () => {
  const h = harness();
  // The boot-facing keys are registered by settings-kernel.js alone.
  assert.equal(h.run('typeof ACT["settings-open"]'), "function");
  assert.equal(h.run('typeof ACT["settings-logout"]'), "function");
  assert.equal(h.run('typeof openSettings'), "function", "the kernel owns the opener");
  assert.equal(h.run('typeof shellSettings'), "undefined", "the console is not loaded at boot");
});

test("the remainder copy translates only once the admin merge lands", async () => {
  const h = harness();
  const dictSrc = fs.readFileSync(path.join(assets, "i18n-settings-admin.js"), "utf8");
  const first = /^ +"((?:[^"\\]|\\.)*)":\s*(\[[^\n]*\]),?$/m.exec(dictSrc);
  assert.ok(first, "the remainder file must carry at least one entry line");
  const key = JSON.parse('"' + first[1] + '"');
  const [, en] = JSON.parse(first[2]);
  h.run('I18n.setPreference("en")');
  assert.equal(h.run(`settingsT(${JSON.stringify(key)})`), key, "boot alone renders the remainder as raw source");
  h.run(dictSrc);
  assert.equal(h.run(`settingsT(${JSON.stringify(key)})`), en, "the kernel merge rebuilds the reverse index and the catalog");
});
