"use strict";
// An album group can legitimately span two music sources, and a folder can hold a
// stamped copy of a track it already has. The console has to say which of the two it is
// looking at instead of leaving a doubled count behind: the album tile names how many
// sources its group covers, the album page splits the tracks by source, and the counted
// number stays the deduplicated one even while the duplicates are on screen. These tests
// pin that markup, the request flag behind 显示副本, and the three languages.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");

function harness(responder) {
  const elements = new Map();
  const nodes = new Map();
  const fakeNode = key => {
    if (!nodes.has(key)) nodes.set(key, { textContent: "", disabled: false, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] ?? null; } });
    return nodes.get(key);
  };
  const element = extra => Object.assign({ innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, setAttribute(key, value) { this.attrs[key] = value; }, getAttribute(key) { return this.attrs[key] ?? null; }, querySelector: () => null, querySelectorAll: () => [] }, extra);
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root"]) elements.set("#" + id, element());
  elements.set("#album-sel-bar", element({
    querySelector: selector => selector.startsWith(".") ? fakeNode(selector) : fakeNode((/\[data-act="([^"]+)"\]/.exec(selector) || [null, selector])[1]),
    querySelectorAll: list => list.split(",").map(part => (/\[data-act="([^"]+)"\]/.exec(part.trim()) || [null, part.trim()])[1]).map(fakeNode)
  }));
  const routes = [];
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
    __api: async (method, route, body) => { routes.push(route); return responder ? responder(route, body) : {}; },
    __toast: () => {}
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  const h = { elements, nodes, routes, run: source => vm.runInContext(source, context) };
  h.html = () => elements.get("#lb-body").innerHTML;
  // NAS carries the release, the cloud copy is a second listing of it, and one NAS
  // file is a stamped twin. Durations differ so a duplicated row is visible in the sum.
  h.tracks = (o) => { const copies = o || {}; return h.run(`
    S.mounts = [{ id: "nas", kind: "local", host: "zephyr.local", share: "NAS 音乐" },
                { id: "cloud", kind: "local", host: "zephyr.local", share: "云端音乐" }];
    ALBUM_SOURCES.attempted = true;
    ALB.loaded = true; ALB.error = null; ALB.artist = "Sebastian Sternal Trio"; ALB.album = "Paris";
    ALB.hidden = ${copies.hidden || 0}; ALB.copies = ${copies.shown ? "true" : "false"}; ALB.sel = new Set();
    ALB.tracks = [
      { id: "t1", title: "One", source_id: "nas", decodable: true, duration_ms: 60000, track_number: 1 },
      { id: "t2", title: "Two", source_id: "nas", decodable: true, duration_ms: 60000, track_number: 2 },
      { id: "t3", title: "Three", source_id: "nas", decodable: true, duration_ms: 60000, track_number: 3 },
      { id: "c1", title: "One", source_id: "cloud", decodable: true, duration_ms: 60000, track_number: 1 },
      { id: "c2", title: "Two", source_id: "cloud", decodable: true, duration_ms: 60000, track_number: 2 },
      ${copies.shown ? '{ id: "k1", title: "One", source_id: "nas", decodable: true, duration_ms: 90000, track_number: 1, dup_of: "t1" }' : ""}
    ];
    albumPageItems(document.querySelector('#lb-body'));
  `); };
  h.act = name => h.run(`ACT[${JSON.stringify(name)}]()`);
  // albumPageLoad repaints through the library browser's own entry points; this test
  // cares about the query and the state, so painting is narrowed to the album body.
  h.load = () => h.run(`
    paintLibraryBrowserHeader = () => {};
    paintLibraryBrowserItems = () => albumPageItems(document.querySelector('#lb-body'));
    S.view = "library"; S.libTab = "albums";
    ALB.artist = "Sebastian Sternal Trio"; ALB.album = "Paris"; ALB.loaded = false;
    albumPageLoad();
  `);
  return h;
}

test("an album tile names the sources its group spans", () => {
  const h = harness();
  const card = item => String(h.run(`lbAlbumCard(${JSON.stringify(item)}, 0, "Paris")`));
  assert.match(card({ artist: "A", album: "B", track_count: 2, year: 2019, source_count: 2 }), /2 个来源/, "zh-CN");
  assert.doesNotMatch(card({ artist: "A", album: "B", track_count: 2, year: 2019, source_count: 1 }), /个来源|sources/, "one source is not worth saying");
  assert.doesNotMatch(card({ artist: "A", album: "B", track_count: 2, year: 2019 }), /个来源|sources/, "no source_count, no mention");
  for (const [locale, text] of [["zh-CN", "2 个来源"], ["zh-TW", "2 個來源"], ["en", "2 sources"]]) {
    h.run(`I18n.setPreference('${locale}')`);
    assert.match(card({ artist: "A", album: "B", track_count: 2, year: 2019, source_count: 2 }), new RegExp(text), locale);
  }
});

test("the album page splits a multi-source group by source", () => {
  const h = harness();
  h.tracks({});
  const html = h.html();
  assert.match(html, /2 个来源：NAS 音乐 3 首 · 云端音乐 2 首/, "the split leads with the bigger source");
  assert.match(html, /class="badge muted"[^>]*>NAS 音乐</, "a row says where it came from");
  assert.match(html, /class="badge muted"[^>]*>云端音乐</);
});

test("a single-source album stays quiet about sources", () => {
  const h = harness();
  h.run(`
    S.mounts = [{ id: "nas", kind: "local", host: "zephyr.local", share: "NAS 音乐" }];
    ALBUM_SOURCES.attempted = true;
    ALB.loaded = true; ALB.error = null; ALB.artist = "Trio"; ALB.album = "Paris"; ALB.hidden = 0; ALB.copies = false; ALB.sel = new Set();
    ALB.tracks = [{ id: "t1", title: "One", source_id: "nas", decodable: true, duration_ms: 60000 }];
    albumPageItems(document.querySelector('#lb-body'));
  `);
  assert.doesNotMatch(h.html(), /个来源|badge muted/, "one source needs no badge and no split line");
});

test("duplicates stay out of the counted number", () => {
  const h = harness();
  h.tracks({ hidden: 1 });
  const html = h.html();
  assert.match(html, /5 首 · 05:00/, "the header counts five listings and their length");
  assert.ok(!html.includes("6 首") && !html.includes("06:30"), "the stamped twin raises neither");
  assert.match(html, /另有 1 个时间戳副本未计入曲目数/);
  assert.match(html, /data-act="album-copies-toggle">显示副本</, "hiding them is explainable, not silent");
  assert.doesNotMatch(html, /class="badge warn"[^>]*>副本</, "the duplicate is not on screen to label");
});

test("shown duplicates are labelled and still not counted", () => {
  const h = harness();
  h.tracks({ hidden: 0, shown: true });
  const html = h.html();
  assert.match(html, /5 首 · 05:00/, "the counted number stays the deduplicated one while the row is visible");
  assert.match(html, /class="badge warn" title="[^"]+">副本</, "and the row says what it is");
  assert.match(html, /已显示 1 个时间戳副本/);
  assert.match(html, /data-act="album-copies-toggle">隐藏副本</);
});

test("an album without duplicates offers nothing to expand", () => {
  const h = harness();
  h.run(`
    S.mounts = [{ id: "nas", kind: "local", host: "h", share: "NAS 音乐" }];
    ALBUM_SOURCES.attempted = true;
    ALB.loaded = true; ALB.error = null; ALB.artist = "Trio"; ALB.album = "Paris"; ALB.hidden = 0; ALB.copies = false; ALB.sel = new Set();
    ALB.tracks = [{ id: "t1", title: "One", source_id: "nas", decodable: true, duration_ms: 60000 }];
    albumPageItems(document.querySelector('#lb-body'));
  `);
  assert.doesNotMatch(h.html(), /album-copies-toggle|副本/, "no copies, no note, no button");
});

test("the request asks for copies only after the toggle", async () => {
  const h = harness(route => {
    const q = new URLSearchParams(route.slice(route.indexOf("?") + 1));
    if (q.get("include_copies") === "1") {
      return { total: 6, hidden_copies: 0, items: [{ track: { id: "t1", title: "One", source_id: "nas", decodable: true, duration_ms: 60000 } }] };
    }
    return {
      total: 1, hidden_copies: 1,
      items: [{ track: { id: "t1", title: "One", source_id: "nas", decodable: true, duration_ms: 60000 } }]
    };
  });
  h.run("ALB.copies = false; ALB.sel = new Set(['t1']);");
  await h.load();
  assert.equal(h.routes.length, 1, "one page holds the album");
  assert.doesNotMatch(h.routes[0], /include_copies/, "the default read keeps the server's filtered counts");
  assert.match(h.routes[0], /hidden_copies|category=tracks/, "and the drill is the album query itself");
  assert.equal(h.run("ALB.hidden"), 1, "the left-out number comes from the server");
  await h.act("album-copies-toggle");
  assert.equal(h.run("ALB.copies"), true);
  assert.equal(h.run("ALB.sel.size"), 0, "a re-read drops a selection that no longer matches the rows");
  assert.equal(h.routes.length, 2);
  assert.match(h.routes[1], /include_copies=1/);
  await h.act("album-copies-toggle");
  assert.equal(h.run("ALB.copies"), false);
  assert.doesNotMatch(h.routes[2], /include_copies/);
});

test("the copy controls are translated like the rest of the console", () => {
  for (const [locale, split, hidden, shown, show, hide, badge] of [
    ["zh-CN", "2 个来源：", "另有 1 个时间戳副本未计入曲目数", "已显示 1 个时间戳副本", "显示副本", "隐藏副本", "副本"],
    ["zh-TW", "2 個來源：", "另有 1 個時間戳副本未計入曲目數", "已顯示 1 個時間戳副本", "顯示副本", "隱藏副本", "副本"],
    ["en", "Across 2 sources: ", "Plus 1 timestamped duplicates not counted", "Showing 1 timestamped duplicates", "Show duplicates", "Hide duplicates", "Duplicate"],
  ]) {
    const h = harness();
    h.run(`I18n.setPreference('${locale}')`);
    h.tracks({ hidden: 1 });
    const closed = h.html();
    assert.ok(closed.includes(split), locale + " splits the album by source");
    assert.ok(closed.includes(hidden), locale + " explains the copies it left out");
    assert.ok(closed.includes(">" + show + "<"), locale + " offers to show them");
    assert.ok(!closed.includes(">" + hide + "<"), locale + " does not offer to hide what is not on screen");
    h.tracks({ hidden: 0, shown: true });
    const open = h.html();
    assert.ok(open.includes(shown), locale + " says what it is showing");
    assert.ok(open.includes(">" + hide + "<"), locale + " offers to hide them again");
    assert.match(open, new RegExp('class="badge warn" title="[^"]+">' + badge + "<"), locale + " calls the row " + badge);
  }
});
