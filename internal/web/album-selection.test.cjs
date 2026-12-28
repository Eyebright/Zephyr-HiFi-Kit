"use strict";
// The album page offers one selection bar: the count, then the controls that decide what is
// selected, then the actions that spend that selection. 全选本页 and 取消选择 share a button so a
// page that is already ticked offers to clear it instead of offering a second way to select, and
// 加入列表 sits before 推送 / 加入队列 the same way the track rows and the library bulk bar do.
// These tests pin the rendered order, the two states of the merged button and the rule that only
// decodable tracks count towards "all of this page".
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const BAR_SELECTOR = "#album-sel-bar";

function harness() {
  const elements = new Map();
  const nodes = new Map();
  // A painted button keeps the text and the flags paintAlbumSelection writes, so a test can read
  // the live state after an action without re-rendering the whole page.
  const fakeNode = key => {
    if (!nodes.has(key)) nodes.set(key, { textContent: "", disabled: false, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] ?? null; } });
    return nodes.get(key);
  };
  const element = extra => Object.assign({ innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, setAttribute(key, value) { this.attrs[key] = value; }, getAttribute(key) { return this.attrs[key] ?? null; }, querySelector: () => null, querySelectorAll: () => [] }, extra);
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root"]) elements.set("#" + id, element());
  elements.set(BAR_SELECTOR, element({
    querySelector: selector => selector.startsWith(".") ? fakeNode(selector) : fakeNode((/\[data-act="([^"]+)"\]/.exec(selector) || [null, selector])[1]),
    querySelectorAll: list => list.split(",").map(part => (/\[data-act="([^"]+)"\]/.exec(part.trim()) || [null, part.trim()])[1]).map(fakeNode)
  }));
  const context = {
    console, URL, URLSearchParams, AbortController, Date, Math, JSON, Number, Object, Array, String, Boolean, Set, Map, Promise, Intl, RegExp, Error,
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    getComputedStyle: () => ({}),
    renderSidebarNav() {}, bootstrapExperience() {},
    document: {
      hidden: false, activeElement: null, body: { contains: () => true, classList: { toggle() {} } },
      getElementById: id => elements.get("#" + id) || null,
      querySelector: selector => elements.get(selector) || null,
      querySelectorAll: () => [],
      addEventListener() {}, createDocumentFragment: () => element()
    },
    __api: async () => ({}),
    __toast: () => {}
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  const h = { elements, nodes, run: source => vm.runInContext(source, context) };
  h.bar = () => elements.get(BAR_SELECTOR).innerHTML;
  h.html = () => elements.get("#lb-body").innerHTML;
  h.paint = () => h.run("paintAlbumSelection()");
  // Three playable tracks plus one missing file: 全选本页 must ignore the unplayable row.
  h.page = (selected, locale = "zh-CN") => h.run(`
    I18n.setPreference('${locale}');
    ALB.loaded = true; ALB.error = null; ALB.artist = "艺术家"; ALB.album = "专辑";
    ALB.tracks = [{ id: "t1", title: "曲一", decodable: true }, { id: "t2", title: "曲二", decodable: true },
      { id: "t3", title: "曲三", decodable: true }, { id: "t4", title: "曲四", decodable: false }];
    ALB.sel = new Set(${JSON.stringify(selected || [])});
    albumPageItems(document.querySelector('#lb-body'));
  `);
  h.act = name => h.run(`ACT[${JSON.stringify(name)}]()`);
  return h;
}
const order = html => ["album-sel-toggle", "album-sel-invert", "album-sel-pl", "album-sel-push"]
  .map(act => html.indexOf('data-act="' + act + '"')).filter(index => index >= 0);
const toggleState = h => ({ label: h.nodes.get("album-sel-toggle").textContent, pressed: h.nodes.get("album-sel-toggle").attrs["aria-pressed"] });

test("the selection bar runs from choosing to spending", () => {
  const h = harness();
  h.page([]);
  const html = h.html();
  assert.deepEqual(order(html), order(html).slice().sort((a, b) => a - b), "全选/取消 · 反选 · 加列表 · 推送");
  assert.match(html, /data-act="album-sel-toggle" aria-pressed="false">全选本页</);
  assert.ok(html.indexOf('data-act="album-sel-pl"') < html.indexOf('data-act="album-sel-push"'), "加入列表 precedes 推送 / 加入队列");
  assert.ok(html.indexOf("id=\"album-sel-bar\"") < html.indexOf('data-act="album-sel-toggle"'), "the count leads the controls");
  assert.match(html, /class="b-cnt">已选 0 首</);
  assert.doesNotMatch(html, /album-sel-all|album-sel-clear/, "the two buttons it replaced are gone");
  assert.equal(h.run('["album-sel-all","album-sel-clear"].every(k => !ACT[k])'), true);
});

test("the merged button flips between 全选本页 and 取消选择", () => {
  const h = harness();
  h.page(["t1"]);
  assert.match(h.html(), /data-act="album-sel-toggle" aria-pressed="false">全选本页</, "a partial selection still offers to finish");
  h.act("album-sel-toggle");
  assert.equal(h.run("[...ALB.sel].sort().join(',')"), "t1,t2,t3", "the missing row is never selected");
  assert.deepEqual(toggleState(h), { label: "取消选择", pressed: "true" });
  h.act("album-sel-toggle");
  assert.equal(h.run("ALB.sel.size"), 0);
  assert.deepEqual(toggleState(h), { label: "全选本页", pressed: "false" });
});

test("a page rendered with every playable row ticked already reads 取消选择", () => {
  const h = harness();
  h.page(["t1", "t2", "t3"]);
  assert.match(h.html(), /data-act="album-sel-toggle" aria-pressed="true">取消选择</);
  h.act("album-sel-toggle");
  assert.equal(h.run("ALB.sel.size"), 0, "one click clears instead of re-adding");
});

test("spending controls follow the selection, not the toggle", () => {
  const h = harness();
  h.page([]);
  assert.match(h.html(), /data-act="album-sel-push" disabled/);
  assert.match(h.html(), /data-act="album-sel-pl" disabled/);
  h.act("album-sel-toggle");
  assert.equal(h.nodes.get("album-sel-push").disabled, false);
  assert.equal(h.nodes.get("album-sel-pl").disabled, false);
  assert.equal(h.nodes.get(".b-cnt").textContent, "已选 3 首");
  h.act("album-sel-toggle");
  assert.equal(h.nodes.get("album-sel-push").disabled, true, "the toggle can empty the page again");
  assert.equal(h.nodes.get(".b-cnt").textContent, "已选 0 首");
});

test("an album with nothing playable still offers a select button", () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); ALB.loaded = true; ALB.error = null; ALB.artist = "艺术家"; ALB.album = "专辑";
    ALB.tracks = [{ id: "t9", title: "缺文件", decodable: false }]; ALB.sel = new Set();
    albumPageItems(document.querySelector('#lb-body'));`);
  assert.match(h.html(), /data-act="album-sel-toggle" aria-pressed="false">全选本页</);
  h.act("album-sel-toggle");
  assert.deepEqual(toggleState(h), { label: "全选本页", pressed: "false" }, "no playable row means nothing to clear");
  assert.equal(h.run("ALB.sel.size"), 0);
});

test("the bar is translated like the rest of the console", () => {
  const h = harness();
  for (const [locale, select, clear] of [["zh-CN", "全选本页", "取消选择"], ["zh-TW", "全選本頁", "取消選取"], ["en", "Select this page", "Clear selection"]]) {
    h.page([], locale);
    assert.match(h.html(), new RegExp('data-act="album-sel-toggle" aria-pressed="false">' + select + "</"), locale);
    h.page(["t1", "t2", "t3"], locale);
    assert.match(h.html(), new RegExp('data-act="album-sel-toggle" aria-pressed="true">' + clear + "</"), locale);
    h.paint();
    assert.equal(h.nodes.get("album-sel-toggle").textContent, clear, locale + " keeps the painted label translated");
  }
});
