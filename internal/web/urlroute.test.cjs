"use strict";
// P2-2 视图 URL 路由（query 式、单栈）的主干钉：读侧 viewFromURL/restoreViewFromURL、
// 写侧 syncViewURL 的差分与归一、?pair= 优先、别名面不落 URL。层栈语义本身仍由
// history-stack.test.cjs 全量持有——这里钉的只是「视图镜像进 URL」这一新增薄层。
// 断言走 history 桩的 entries[].url（location.search 在桩里是只读输入，不随
// replaceState 更新；真实浏览器里两者同步）。

const test = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const vm = require("node:vm");

const { assetSource } = require("./vm-assets.cjs");

function harness(search = "") {
  const elements = new Map();
  const el = () => {
    const e = {
      innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {},
      classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
      setAttribute(k, v) { this.attrs[k] = v; },
      getAttribute(k) { return this.attrs[k] ?? null; },
      querySelector: () => null, querySelectorAll: () => [], scrollTop: 0
    };
    return e;
  };
  for (const id of ["view", "modal-root", "drawer-root", "confirm-root", "player-bar-root", "toast-root", "global-search"])
    elements.set("#" + id, el());
  const historyStub = {
    entries: [{ state: null, url: "/" }], pos: 0,
    pushState(state, title, url) {
      this.entries.length = this.pos + 1;
      this.entries.push({ state, url });
      this.pos = this.entries.length - 1;
    },
    replaceState(state, title, url) {
      this.entries[this.pos] = { state, url: url === undefined ? this.entries[this.pos].url : url };
    },
    go() {}
  };
  const listeners = new Map();
  const context = {
    console, URL, URLSearchParams, AbortController, Date, Math, JSON, Number, Object, Array, String, Boolean,
    Set, Map, Promise, Intl, RegExp, Headers, Response, FormData, Blob,
    navigator: {}, location: { protocol: "http:", host: "localhost", pathname: "/", search, href: "http://localhost/" + search },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: () => 0,
    getComputedStyle: () => ({}),
    renderSidebarNav() {}, bootstrapExperience() {},
    document: {
      hidden: false, activeElement: null, body: { contains: () => true, classList: { add() {}, toggle() {}, remove() {} } },
      getElementById: id => elements.get("#" + id) || null,
      querySelector: selector => elements.get(selector) || null,
      querySelectorAll: () => [], addEventListener() {}, createDocumentFragment: () => el()
    },
    __api: async () => ({}),
    __toast: () => {},
    history: historyStub
  };
  context.window = context;
  context.addEventListener = (type, fn) => {
    if (!listeners.has(type)) listeners.set(type, []);
    listeners.get(type).push(fn);
  };
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  return { elements, run: source => vm.runInContext(source, context), history: historyStub, url: () => historyStub.entries[historyStub.pos].url };
}

test("viewFromURL parses, aliases and defers to the pair deep link", () => {
  const h = harness();
  // vm 产物与宿主 realm 原型不同，deepEqual 假失败——仓库口径走 JSON 字符串比较。
  const j = expr => h.run("JSON.stringify(" + expr + " || null)");
  assert.equal(j(`viewFromURL("?view=library&tab=artists")`), JSON.stringify({ view: "library", tab: "artists" }));
  assert.equal(j(`viewFromURL("?view=playlists")`), JSON.stringify({ view: "library", tab: "playlists" }));
  assert.equal(j(`viewFromURL("?view=favorites&tab=favorites")`), JSON.stringify({ view: "library", tab: "favorites" }));
  assert.equal(j(`viewFromURL("?view=settings")`), JSON.stringify({ view: "settings", tab: "" }));
  assert.equal(j(`viewFromURL("?view=bogus")`), "null");
  assert.equal(j(`viewFromURL("")`), "null");
  // ?pair= 优先：带 pair 的链接归 play-access.js 流程，视图参数整串让位。
  assert.equal(j(`viewFromURL("?pair=AB12&view=settings")`), "null");
});

test("viewURL normalizes: only the four real faces, library carries the tab", () => {
  const h = harness();
  assert.equal(h.run(`viewURL("overview","albums")`), "");
  assert.equal(h.run(`viewURL("library","albums")`), "?view=library");
  assert.equal(h.run(`viewURL("library","genres")`), "?view=library&tab=genres");
  assert.equal(h.run(`viewURL("devices","")`), "?view=devices");
  assert.equal(h.run(`viewURL("settings","")`), "?view=settings");
  // keys/catalog/nodes 是别名面（setView 归一后 S.view 已是目标），不直接落 URL。
  assert.equal(h.run(`viewURL("keys","")`), "");
  assert.equal(h.run(`viewURL("favorites","")`), "");
});

test("syncViewURL replaces only on drift and keeps one history entry", () => {
  const h = harness();
  h.run(`S.view="library"; S.libTab="artists"; syncViewURL();`);
  assert.equal(h.url(), "/?view=library&tab=artists");
  assert.equal(h.history.entries.length, 1, "view sync must never stack history");
  h.run("syncViewURL();");
  assert.equal(h.history.entries.length, 1, "an unchanged view re-syncs as a no-op");
  h.run(`S.view="overview"; syncViewURL();`);
  assert.equal(h.url(), "/", "overview scrubs the query back to the clean face");
});

test("restoreViewFromURL lands the boot view and skips overview/pair/bogus", () => {
  const lib = harness("?view=library&tab=artists");
  lib.run("restoreViewFromURL();");
  assert.equal(lib.run("S.view"), "library");
  const pair = harness("?pair=AB12&view=settings");
  pair.run("restoreViewFromURL();");
  assert.equal(pair.run("S.view"), "overview", "pair links keep the boot face");
  const bogus = harness("?view=nope");
  bogus.run("restoreViewFromURL();");
  assert.equal(bogus.run("S.view"), "overview", "unknown views fall back silently");
});

test("layer history entries stay URL-free on top of a restored view", () => {
  // 评审 §二的分层不变量：视图只占栈底镜像，层操作仍旧空 URL push——
  // 返回键先退层、层退尽后放行默认退出，历史深度与层栈一一对应。
  const h = harness("?view=library");
  h.run("restoreViewFromURL();");
  h.run('uiPushLayer("drawer")');
  assert.equal(h.history.entries.length, 2);
  assert.equal(h.history.entries[1].url, undefined, "layers must not rewrite the URL");
  assert.match(String(h.history.entries[1].state.ui.kind), /drawer/);
});

test("the trunk wiring points at the three write hooks and one boot hook", () => {
  const fs = require("node:fs");
  const src = fs.readFileSync(path.join(__dirname, "assets", "app.js"), "utf8");
  assert.match(src, /if \(!restoreViewFromURL\(\)\) setView\("overview"\);/, "boot must try URL restore before the overview default scrubs it");
  assert.match(src, /paintViewShell\(v, viewToken\);\s*syncViewURL\(\);/, "setView must sync the URL tail");
  assert.match(src, /syncViewURL\(\); \/\/ P2-2 写侧兜底/, "the view:main tick must keep tab param convergence");
  assert.match(src, /const r = fn\(\);\r?\n\s*\/\/ P2-2/, "the island handoff in libraryGated must sync the URL after the tab switch");
});
