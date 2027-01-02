"use strict";
// Album views lay their cards out with repeat(auto-fill, minmax(...)), so the column count
// follows the container width and a fixed card count leaves holes at the end of the last row.
// These tests pin the column-driven counts for the overview expansion, both library grids and
// the related-albums strip, plus the fallbacks a DOM that reports no layout has to keep.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
// A grid can only be measured once its markup is on screen, exactly like in a browser, so each
// selector resolves against the innerHTML of the element that hosts it.
const GRID_CLASSES = {
  "#lb-body .lb-albums": ["lb-body", "lb-albums"],
  "#lb-body .lb-artist-grid": ["lb-body", "lb-artist-grid"],
  "#album-related .album-related-grid": ["album-related", "album-related-grid"]
};
async function flush() { for (let i = 0; i < 12; i++) await new Promise(resolve => setImmediate(resolve)); }

function harness({ resizable = false } = {}) {
  const elements = new Map(), listeners = new Map(), windowListeners = new Map();
  const h = { calls: [], columns: 0, elements, messages: [], timers: [], related: null, windowListeners, flip: null, flipTick: false };
  const box = measured => {
    const n = h.columns > 0 && measured ? (h.flip ? (h.flipTick = !h.flipTick, h.flip[h.flipTick ? 0 : 1]) : h.columns) : 0;
    return { style: { gridTemplateColumns: n ? Array(n).fill("150px").join(" ") : "none" } };
  };
  const mounted = (host, cls) => {
    const html = elements.get("#" + host)?.innerHTML || "";
    return html.includes(cls) ? box(!cls.startsWith("ov-album-row") || html.includes("ov-album-row expanded")) : null;
  };
  for (const host of ["lb-body", "album-related", "ov-recent"]) {
    const el = {
      innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, disabled: false, hidden: false,
      classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
      setAttribute(key, value) { this.attrs[key] = value; }, getAttribute(key) { return this.attrs[key] ?? null; },
      querySelector: () => null, querySelectorAll: () => []
    };
    // Class lookups answer from the element's own markup; the collapsed overview row lays out
    // horizontally, which is why it reports no columns at all.
    el.querySelector = selector => {
      const cls = selector.split(".").filter(Boolean)[0];
      return cls && el.innerHTML.includes(cls) ? box(!cls.startsWith("ov-album-row") || el.innerHTML.includes("ov-album-row expanded")) : null;
    };
    elements.set("#" + host, el);
  }
  for (const id of ["view", "lb-header", "lb-pages", "lb-total", "global-search"]) {
    elements.set("#" + id, { innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, disabled: false, hidden: false, querySelector: () => null, querySelectorAll: () => [] });
  }
  const document = {
    hidden: false, activeElement: null, body: { contains: () => true, classList: { toggle() {} } },
    getElementById: id => elements.get("#" + id) || null,
    querySelector(selector) {
      const grid = GRID_CLASSES[selector];
      return grid ? mounted(grid[0], grid[1]) : elements.get(selector) || null;
    },
    querySelectorAll: () => [],
    addEventListener(name, fn) { if (!listeners.has(name)) listeners.set(name, []); listeners.get(name).push(fn); },
    dispatchEvent(event) { for (const fn of listeners.get(event.type) || []) fn(event); }
  };
  const context = {
    console, URL, URLSearchParams, AbortController, document, Date, Math, JSON, Number, Object, Array, String, Boolean, Set, Map, WeakMap, Promise, Intl, RegExp, Error,
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    setTimeout: (fn, ms) => { h.timers.push({ fn, ms }); return h.timers.length; }, clearTimeout(id) { if (h.timers[id - 1]) h.timers[id - 1].cancelled = true; },
    setInterval: () => 1, clearInterval() {},
    getComputedStyle: el => el.style || {},
    renderSidebarNav() {}, bootstrapExperience() {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      if (method === "GET" && route.startsWith("/library/browse?")) {
        const q = new URLSearchParams(route.split("?")[1]), size = Number(q.get("page_size")), offset = Number(q.get("offset") || 0), category = q.get("category");
        return {
          category, page: Number(q.get("page")), page_size: size, offset, total: 500, total_tracks: 500,
          items: Array.from({ length: size }, (_, i) => category === "albums"
            ? { kind: "album", name: "专辑 " + (offset + i), value: "专辑 " + (offset + i), album: "专辑 " + (offset + i), artist: "艺人", track_count: 2, year: 2024, cover_hash: "cover-" + (offset + i) }
            : { kind: "track", name: "曲目 " + (offset + i), value: "曲目 " + (offset + i), track: { id: "t" + (offset + i), title: "曲目 " + (offset + i), artist: "艺人", album: "专辑", decodable: true, duration_ms: 1000 } })
        };
      }
      if (method === "GET" && route.startsWith("/library/related?")) {
        const limit = Number(new URLSearchParams(route.split("?")[1]).get("limit")), total = h.related ?? limit;
        return { items: Array.from({ length: Math.min(limit, total) }, (_, i) => ({ artist: "相关艺人 " + i, album: "相关专辑 " + i, year: 2020 + i, cover_hash: "rel-" + i })) };
      }
      if (method === "GET" && route.startsWith("/library/artist-index?")) return { items: [], total: 0, initials: [] };
      if (method === "GET") return [];
      return {};
    },
    __toast: (...args) => h.messages.push(args)
  };
  if (resizable) context.addEventListener = (name, fn) => { if (!windowListeners.has(name)) windowListeners.set(name, []); windowListeners.get(name).push(fn); };
  context.window = context; vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js"]) {
    vm.runInContext(assetSource(file), context, { filename: file });
  }
  vm.runInContext("req = (method, route, opts) => __api(method, route, opts?.body ? JSON.parse(opts.body) : undefined); toast = __toast;", context);
  h.run = source => vm.runInContext(source, context);
  h.cards = () => (h.elements.get("#ov-recent").innerHTML.match(/<article class="ov-album">/g) || []).length;
  h.html = id => h.elements.get("#" + id).innerHTML;
  // 60 library albums, 50 recently played ones (the listening summary stops at 50).
  h.seedOverview = () => h.run(`
    S.view = "overview"; S.search = ""; OV.loaded = true; OV.newAlbumsError = false; OV.recentTab = "recent";
    OV.recentMore = false; OV.addedMore = false;
    S.tracks = Array.from({ length: 60 }, (_, i) => ({ id: 't' + i, artist: '艺人', album: '专辑 ' + i, duration_ms: 1000, decodable: true, added_at: 100 + i }));
    OV.newAlbums = Array.from({ length: 60 }, (_, i) => ({ artist: '艺人', album: '专辑 ' + (59 - i), cover_hash: 'c' + (59 - i), track_count: 1, decodable_count: 1, year: 0, genre: '', added_at: 160 - i, mtime: 0 }));
    OV.newAlbumsUnknown = 0;
    OV.data = { listen_ms: 1000, track_count: 60, album_count: 50, artist_count: 1, unmeasured_plays: 0, genres: [], artists: [],
      recent_albums: Array.from({ length: 50 }, (_, i) => ({ artist: '艺人', album: '专辑 ' + i, last_played_at: 900 - i, cover_hash: 'c' + i, track_count: 1 })) };
  `);
  h.seedAlbumWall = async () => {
    h.run(`S.view = "library"; S.libTab = "albums";`);
    await h.run("refreshLibraryBrowser()");
    await flush();
  };
  return h;
}
const browseSizes = h => h.calls.filter(c => c.route.startsWith("/library/browse?")).map(c => new URLSearchParams(c.route.split("?")[1]).get("page_size"));
const browseOffsets = h => h.calls.filter(c => c.route.startsWith("/library/browse?")).map(c => new URLSearchParams(c.route.split("?")[1]).get("offset"));
const relatedLimits = h => h.calls.filter(c => c.route.startsWith("/library/related?")).map(c => Number(new URLSearchParams(c.route.split("?")[1]).get("limit")));

test("card counts round up to whole rows and leave short data alone", () => {
  const h = harness();
  assert.equal(h.run("gridAlignedCount(60, 6, 45)"), 48);
  assert.equal(h.run("gridAlignedCount(60, 5, 45)"), 45, "a base that is already a whole number of rows stays put");
  assert.equal(h.run("gridAlignedCount(60, 4, 45)"), 48);
  assert.equal(h.run("gridAlignedCount(20, 6, 45)"), 20, "albums the library has are never hidden");
  assert.equal(h.run("gridAlignedCount(50, 13, 45)"), 50, "a last row the data cannot complete stays short");
  assert.equal(h.run("gridAlignedCount(60, 0, 45)"), 45, "an unmeasured grid keeps the historical slice");
  assert.equal(h.run("gridAlignedCount(0, 6, 45)"), 0);
  assert.equal(h.run("gridPageSize(28, 6)"), 30);
  assert.equal(h.run("gridPageSize(28, 7)"), 28);
  assert.equal(h.run("gridPageSize(27, 5)"), 30);
  assert.equal(h.run("gridPageSize(28, 0)"), 28);
  assert.equal(h.run("gridPageSize(6, 4, 20)"), 8);
  assert.equal(h.run("gridPageSize(45, 16, 50)"), 48, "the endpoint cap rounds down to whole rows");
});

test("only a resolved track list counts as a column measurement", () => {
  const h = harness();
  assert.equal(h.run("gridColumnCount({ style: { gridTemplateColumns: '150px 150px 150px 150px' } })"), 4);
  assert.equal(h.run("gridColumnCount({ style: { gridTemplateColumns: 'none' } })"), 0, "a horizontal row has no columns to fill");
  assert.equal(h.run("gridColumnCount({ style: { gridTemplateColumns: '0px 150px 150px' } })"), 2, "collapsed tracks are not columns");
  assert.equal(h.run("gridColumnCount(null)"), 0);
  h.run("window.getComputedStyle = undefined");
  assert.equal(h.run("gridColumnCount({ style: { gridTemplateColumns: '150px 150px' } })"), 0);
});

test("the expanded overview rows end on whole rows", () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.run("paintOvRecent()");
  assert.equal(h.cards(), 8, "collapsed stays a scrolling row of eight");
  h.run("OV.recentMore = true; paintOvRecent()");
  assert.equal(h.cards(), 48, "45 cards across six columns grows to eight full rows");
  h.columns = 7;
  h.run("paintOvRecent()");
  assert.equal(h.cards(), 49);
  h.run("OV.recentMore = false; OV.addedMore = true; OV.recentTab = 'added'; paintOvRecent()");
  assert.equal(h.cards(), 49, "the newly added row aligns the same way");
  h.run("OV.addedMore = false; paintOvRecent()");
  assert.equal(h.cards(), 8, "收起 returns to the preview row");
});

test("overview rows show everything when the library is short", () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.run("OV.data.recent_albums = OV.data.recent_albums.slice(0, 20); OV.recentMore = true; paintOvRecent()");
  assert.equal(h.cards(), 20, "no album is hidden just to complete a row");
  assert.doesNotMatch(h.html("ov-recent"), /undefined|NaN/);
});

test("recent album cards group on the release artist snapshot", () => {
  const h = harness();
  h.run(`
    S.view = "overview"; S.search = ""; OV.loaded = true; OV.tracksError = false; OV.recentTab = "recent";
    OV.recentMore = false; OV.addedMore = false;
    S.tracks = [
      { id: 'x1', artist: '歌手甲', album_group_artist: '天笈乐团', album: '天笈宝鉴', duration_ms: 1000, decodable: true, added_at: 1 },
      { id: 'x2', artist: '歌手乙', album_group_artist: '天笈乐团', album: '天笈宝鉴', duration_ms: 1000, decodable: true, added_at: 2 }];
    OV.data = { listen_ms: 1000, track_count: 2, album_count: 1, artist_count: 2, unmeasured_plays: 0, genres: [], artists: [],
      recent_albums: [{ artist: '天笈乐团', album: '天笈宝鉴', last_played_at: 99, cover_hash: 'c1', track_count: 2 }] };
    paintOvRecent();
  `);
  const html = h.html("ov-recent");
  assert.equal((html.match(/<article class="ov-album">/g) || []).length, 1);
  assert.ok(html.includes("天笈乐团"), "the card shows the group artist, not one performer");
  assert.ok(h.run(`const _g = albumGroups().find(g => g.album === '天笈宝鉴'); document.getElementById("ov-recent").innerHTML.includes('data-ak="' + esc(JSON.stringify([_g.artist, _g.album])) + '"')`),
    "the card links to the library album group");
  h.run(`OV.data.recent_albums = [{ artist: '独唱丙', album: '旧专辑', last_played_at: 98, cover_hash: 'c2', track_count: 1 }]; paintOvRecent()`);
  assert.ok(h.html("ov-recent").includes("独唱丙"), "a pre-snapshot row falls back to its artist");
});

test("the radio tab sits in the same chip row and never joins the album grid", () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.run("OV.recentTab = 'radio'; paintOvRecent()");
  assert.equal(h.cards(), 0, "电台面不铺专辑砖，列数计算与它无关");
  assert.match(h.html("ov-recent"), /data-act="ov-recent-tab" data-tab="radio"/, "第四枚页签与另外三枚同行");
  assert.doesNotMatch(h.html("ov-recent"), /ov-album-row|undefined|NaN/);
});

test("the recent card offers a frequent view and a paged single-track history drill", async () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.run("OV.data.top_albums = Array.from({ length: 50 }, (_, i) => ({ artist: '艺人', album: '专辑 ' + i, last_played_at: 900 - i, cover_hash: 'c' + i, track_count: 1, plays: 50 - i }))");
  h.run("OV.recentTab = 'top'; paintOvRecent()");
  const topHtml = h.html("ov-recent");
  assert.match(topHtml, /aria-selected="true" data-act="ov-recent-tab" data-tab="top"/, "the 常听 chip selects");
  assert.match(topHtml, /50 次播放/, "frequent cards show play counts instead of recency");
  assert.match(topHtml, /data-act="ov-resume"/);
  assert.match(topHtml, /data-act="ov-history-open"/);
  h.override = (method, route) => {
    if (method !== "GET" || !route.startsWith("/history?")) return undefined;
    const offset = Number(new URLSearchParams(route.split("?")[1]).get("offset"));
    if (offset === 0) return Array.from({ length: 20 }, (_, i) => ({ id: "h" + i, title: "曲目 " + i, artist: "艺人", album: "专辑", started_at: 500 - i }));
    if (offset === 20) return [{ id: "h20", title: "曲目 20", artist: "艺人", album: "专辑", started_at: 480 }];
    return [];
  };
  await h.run("ACT['ov-history-open']()");
  await flush();
  const historyRoutes = () => h.calls.filter(c => c.route.startsWith("/history?")).map(c => c.route);
  assert.deepEqual(historyRoutes(), ["/history?limit=20&offset=0"]);
  assert.match(h.html("ov-recent"), /data-act="ov-hist-more"/, "a full page offers the next window");
  assert.match(h.html("ov-recent"), /不影响口味统计/, "the drill states clearing is cosmetic");
  await h.run("ACT['ov-hist-more']()");
  await flush();
  assert.deepEqual(historyRoutes(), ["/history?limit=20&offset=0", "/history?limit=20&offset=20"]);
  assert.doesNotMatch(h.html("ov-recent"), /data-act="ov-hist-more"/, "a short page ends the list");
  h.run("ACT['ov-hist-back']()");
  assert.match(h.html("ov-recent"), /ov-album-row/, "back returns to the album grid");
});

test("the history drill keeps server order and shows no pin or hide affordance", async () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.override = (method, route) => {
    if (method !== "GET" || !route.startsWith("/history?")) return undefined;
    // The server still answers pinned-first for older callers; the drill must
    // render whatever order arrives, untouched, with no control that acts on it.
    return [
      { id: "hp1", track_id: "pk", title: "置顶曲", artist: "艺人", album: "专辑", started_at: 500, pinned: true },
      { id: "hp2", track_id: "pu", title: "普通曲", artist: "艺人", album: "专辑", started_at: 490 }
    ];
  };
  await h.run("ACT['ov-history-open']()");
  await flush();
  const html = () => h.html("ov-recent");
  assert.ok(html().indexOf('data-track="pk"') < html().indexOf('data-track="pu"'), "the server order renders untouched");
  assert.doesNotMatch(html(), /ov-hist-pin|ov-hist-hide|ov-hist-flag/, "置顶与隐藏的按钮和徽标都不再出现");
  assert.equal(h.calls.filter(c => c.route === "/history/pin" || c.route === "/history/hide").length, 0, "打开这份清单不写服务端");
  assert.doesNotMatch(html(), /undefined|NaN/);
});

test("the history drill offers library-style actions plus a batch selection bar", async () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.override = (method, route) => {
    if (method !== "GET" || !route.startsWith("/history?")) return undefined;
    return [
      { id: "ha1", track_id: "pa", title: "可选曲", artist: "艺人", album: "专辑", started_at: 500, decodable: true },
      { id: "ha2", track_id: "pb", title: "缺文件", artist: "艺人", album: "专辑", started_at: 495, decodable: false },
      { id: "ha3", title: "已删曲", artist: "艺人", album: "专辑", started_at: 490 }
    ];
  };
  await h.run("ACT['ov-history-open']()");
  await flush();
  const html = () => h.html("ov-recent");
  assert.match(html(), /data-act="ov-hist-pl" data-track="pa"/, "行首动作与文件库一致：加列表");
  assert.match(html(), /data-act="ov-hist-push" data-track="pa"/, "再加一枚推送");
  assert.ok(html().indexOf('data-act="ov-hist-pl"') < html().indexOf('data-act="ov-hist-push"'), "加列表 sits before 推送");
  assert.match(html(), /data-change="ov-hist-sel" data-track="pa"/, "可播的行带选择框");
  assert.ok(html().indexOf('data-act="ov-hist-sel-toggle"') >= 0, "selection bar above the list");
  assert.match(html(), /data-act="ov-hist-sel-push" disabled/, "an empty batch cannot push yet");
  assert.match(html(), /class="b-cnt">已选 0 首/);
  assert.ok(html().split('class="lb-check-space"').length - 1 >= 2, "缺文件与已删曲的行不铺选择框");
  assert.match(html(), /data-act="ov-hist-push" data-track="pb" disabled/, "不可解码的行推送禁用");
  assert.doesNotMatch(html(), /ov-hist-pin|ov-hist-hide/, "行末不再挂置顶与隐藏");
  await h.run("ACT['ov-hist-sel-toggle']()");
  assert.equal(h.run("[...HIST.sel].join(',')"), "pa", "全选只收可用的行");
  h.run("paintOvRecent()");
  assert.match(html(), /data-act="ov-hist-sel-toggle" aria-pressed="true">取消选择</, "选满后合并按钮翻面");
  assert.match(html(), /<input type="checkbox"[^>]*data-track="pa"[^>]*checked/);
  assert.doesNotMatch(html(), /<input type="checkbox"[^>]*data-track="pb"/, "不可播的行永远不会被勾上");
  h.run('HIST.sel.clear(); CHG["ov-hist-sel"]({ checked: true }, { track: "pa" }); CHG["ov-hist-sel"]({ checked: false }, { track: "pa" })');
  assert.equal(h.run("HIST.sel.size"), 0, "取消勾选把行撤出批量");
  h.run("openPushPicker = o => { __push = o; }; openPlPicker = ids => { __pl = ids; };");
  h.run("ACT['ov-hist-sel-toggle']()");
  h.run("ACT['ov-hist-sel-push']()");
  assert.equal(h.run("__push ? __push.trackIDs.join(',') : ''"), "pa", "批量推送只交勾选的曲目");
  h.run("ACT['ov-hist-sel-pl']()");
  assert.equal(h.run("__pl ? __pl.join(',') : ''"), "pa", "批量加列表同样过滤");
  h.run("ACT['ov-hist-push']({ track: 'pb' }); ACT['ov-hist-push']({ track: 'pa' })");
  assert.equal(h.run("__push ? __push.trackIDs.join(',') : ''"), "pa", "单行推送对不可播的行沉默");
  assert.equal(h.run("__push && __push.track ? __push.track.title : ''"), "可选曲", "单行推送带着曲目快照");
  assert.doesNotMatch(html(), /undefined|NaN/);
});

test("library header names the view; direction is an icon; search collapses to a magnifier", () => {
  const h = harness();
  h.run(`S.view="library"; S.libTab="albums"; S.search=""; LB.searchOpen=false; paintLibraryBrowserHeader();`);
  const head = h.html("lb-header");
  assert.ok(head.includes(">专辑<"), "the h1 names the current view");
  assert.ok(!/<h1>[^]*专辑[^]*音乐库[^]*<\/h1>/.test(head) && !head.includes("icon(\"music\", 20) 音乐库") && !head.includes(" 音乐库</h1>"), "libTitle no longer titles the page");
  assert.match(head, /data-act="lb-direction"/);
  const dirBtn = (head.match(/<button[^>]*data-act="lb-direction"[^>]*>([\s\S]*?)<\/button>/) || ["", ""])[1];
  assert.match(dirBtn, /<svg/, "the direction button renders an arrow icon");
  assert.ok(!dirBtn.replace(/<svg[\s\S]*?<\/svg>/, "").includes("升序") && !dirBtn.replace(/<svg[\s\S]*?<\/svg>/, "").includes("降序"), "no words left inside the direction button");
  assert.match(head, /data-act="lb-search-toggle"[^>]*aria-expanded="false"/, "the magnifier is present and collapsed by default");
  h.run("ACT['lb-search-toggle'](); paintLibraryBrowserHeader()");
  assert.match(h.html("lb-header"), /lb-toolbar toolbar search-open/, "tapping the magnifier opens the search row");
  const openHead = h.html("lb-header");
  assert.match(openHead, /class="btn ghost lb-search-toggle" data-act="lb-search"/, "once open the magnifier submits, it does not duplicate 搜索");
  assert.match(openHead, /class="btn lb-go"/, "the text button stays for desktop");
  assert.match(openHead, /label class="lb-scope"/, "the scope picker rides the search row on phones (CSS)");
  assert.match(h.html("lb-header"), /aria-expanded="true"/);
});

test("a resize re-aligns the mounted overview row", () => {
  const h = harness();
  h.seedOverview(); h.columns = 6;
  h.run("OV.recentMore = true; paintOvRecent()");
  assert.equal(h.cards(), 48);
  h.columns = 4;
  h.run("gridResized()");
  assert.equal(h.cards(), 48, "48 already divides by four, so the row is left alone");
  h.columns = 5;
  h.run("gridResized()");
  assert.equal(h.cards(), 45, "five columns want nine whole rows");
  h.columns = 7;
  h.run("gridResized()");
  assert.equal(h.cards(), 49);
});

test("the resize handler is debounced and reaches the library grids", () => {
  const h = harness({ resizable: true });
  assert.equal(h.windowListeners.has("resize"), true, "app.js must listen for window resizes");
  h.seedOverview(); h.columns = 6;
  h.run("OV.recentMore = true; paintOvRecent()");
  assert.equal(h.cards(), 48);
  h.columns = 7;
  const fire = h.windowListeners.get("resize")[0];
  h.run("S.view = 'library'");
  h.timers.length = 0;
  fire(); fire();
  assert.equal(h.timers.filter(timer => !timer.cancelled).length, 1, "one resize burst schedules one repaint");
  assert.equal(h.timers[0].ms > 0, true);
  const pending = h.timers.filter(timer => !timer.cancelled).pop();
  h.run("S.view = 'overview'");
  h.columns = 5;
  pending.fn();
  assert.equal(h.cards(), 45);
});

test("the album wall requests whole rows and keeps its offset", async () => {
  const h = harness();
  h.columns = 6;
  h.run("lbFrame().query.offset = 56");
  await h.seedAlbumWall();
  assert.deepEqual(browseSizes(h), ["28", "30"], "the page is rebuilt once at the measured size");
  assert.deepEqual(browseOffsets(h), ["56", "56"], "the same albums stay in view");
  assert.equal((h.html("lb-body").match(/<article class="lb-album">/g) || []).length, 30);
  assert.equal(h.run("lbPageSize('albums')"), 30, "later pages ask for whole rows in a single request");
  assert.equal(h.run("lbPageSize('tracks')"), 24, "single-column lists keep their size");
  h.run("LB.page = null; LB.gridAligning = false; lbFrame().query.offset = 86;");
  await h.run("refreshLibraryBrowser()");
  await flush();
  assert.deepEqual(browseSizes(h).slice(-1), ["30"]);
  assert.equal(browseSizes(h).filter(size => size === "30").length, 2, "re-paging needs no second request");
});

test("the artists index re-slices to whole rows without new requests", () => {
  const h = harness();
  h.columns = 5;
  h.run(`S.view = "library"; S.libTab = "artists";
    LB.artist = { items: Array.from({ length: 90 }, (_, i) => ({ name: '艺人 ' + i, initial: 'A', first_char: 'A', track_count: i })), total: 90, initials: [{ key: 'A', count: 90 }] };
    LB.artistMode = lbFrame().query.artist_mode; LB.artistAt = Date.now(); LB.artistPage = 2;`);
  h.run("paintArtistIndex()");
  assert.equal((h.html("lb-body").match(/class="lb-artist-tile"/g) || []).length, 30, "page two holds six rows of five");
  assert.equal(h.run("LB.artistPage"), 2);
  assert.equal(h.run("lbPageSize('artists')"), 30);
  assert.deepEqual(h.calls.filter(call => call.route.startsWith("/library/artist-index?")).length, 0, "re-slicing stays local");
  assert.match(h.html("lb-pages"), /value="2"/, "the current page survives the re-slice");
  assert.match(h.html("lb-pages"), /31–60/, "the visible range follows the aligned page size");
});

test("the composers tab rides the artist index and the breadcrumb titles the page", async () => {
  const h = harness();
  h.columns = 5;
  h.run(`S.view = "library"; S.libTab = "composers"; S.search = ""; LB.states = {};
    LB.artist = { items: Array.from({ length: 40 }, (_, i) => ({ name: '作曲家 ' + i, initial: 'K', first_char: 'K', track_count: i })), total: 40, initials: [{ key: 'K', count: 40 }] };
    LB.artistMode = "composer"; LB.artistAt = Date.now(); LB.artistPage = 1;`);
  await h.run("refreshLibraryBrowser()");
  await flush();
  const head = h.html("lb-header");
  assert.match(head, /<h1 class="lb-title-crumbs">[\s\S]*aria-current="page">作曲家[\s\S]*<\/h1>/, "the breadcrumb sits inside the h1");
  assert.match(head, /<span class="btn ghost xs current" aria-current="page">/, "the current segment is a titled non-link, not a disabled button");
  assert.doesNotMatch(head, /data-change="lb-artist-mode"/, "the scope selector belongs to the artists tab only");
  assert.match(h.html("lb-body"), /class="lb-artist-tile"/, "composer tiles reuse the artist grid");
  assert.match(h.elements.get("#lb-total").textContent, /40 位作曲家 · 匹配 40 位/);
  assert.match(head, /按首字母瓦片检索；点击字母或作曲家图标筛选/, "the composer note replaces the artist wording");
  h.run(`ACT["lb-artist-open"]({ name: "贝多芬" });`);
  await flush();
  const q = h.run("JSON.stringify(lbFrame().query)");
  assert.match(q, /"category":"albums"/, "a composer tile drills to that composer's albums");
  assert.match(q, /"composer":"贝多芬"/);
  h.run(`S.libTab = "artists"; LB.states = {};`);
  await h.run("refreshLibraryBrowser()");
  await flush();
  assert.match(h.html("lb-header"), /data-change="lb-artist-mode"/, "the artists tab keeps the album/track scope picker");
});

test("a resize realigns the album wall once", async () => {
  const h = harness();
  h.columns = 6;
  await h.seedAlbumWall();
  assert.deepEqual(browseSizes(h), ["28", "30"]);
  h.columns = 8;
  h.run("gridResized()");
  await flush();
  assert.deepEqual(browseSizes(h), ["28", "30", "32"], "eight columns want 32 cards per page");
  assert.equal(h.run("lbFrame().query.page_size"), 32);
  h.run("gridResized()");
  await flush();
  assert.equal(browseSizes(h).length, 3, "an unchanged column count must not refetch");
});

test("related albums request whole rows in the album detail grid", async () => {
  const h = harness();
  h.columns = 4;
  h.run("loadAlbumRelated('艺人', '专辑')");
  await flush();
  assert.deepEqual(relatedLimits(h), [6, 8], "four columns want two rows of four, not six");
  assert.equal((h.html("album-related").match(/class="album-related-card"/g) || []).length, 8);
  h.run("loadAlbumRelated('艺人', '专辑')");
  await flush();
  assert.deepEqual(relatedLimits(h), [6, 8, 8], "the cached columns make the first request land aligned");
  h.columns = 6;
  h.run("albumRelatedResized()");
  await flush();
  assert.deepEqual(relatedLimits(h).slice(-1), [6], "six columns want exactly six cards");
  assert.equal((h.html("album-related").match(/class="album-related-card"/g) || []).length, 6);
  h.run("albumRelatedResized()");
  await flush();
  assert.equal(relatedLimits(h).length, 4, "an unchanged column count must not refetch");
  h.related = 3;
  h.run("loadAlbumRelated('艺人', '另一张')");
  await flush();
  assert.equal((h.html("album-related").match(/class="album-related-card"/g) || []).length, 3, "a short result keeps a short row");
  assert.deepEqual(relatedLimits(h), [6, 8, 8, 6, 6], "a short result must not loop into another request");
});

test("an unstable layout still stops after one correction", async () => {
  const h = harness();
  h.columns = 4; h.flip = [5, 7];
  h.run("loadAlbumRelated('艺人', '专辑')");
  await flush();
  assert.deepEqual(relatedLimits(h), [6, 10], "a layout that keeps disagreeing must not retry forever");
  assert.equal(h.run("ALB_RELATED.limit"), 10, "the correction carries the measured row count");
});

test("a wall that keeps disagreeing about its columns stops rebuilding", async () => {
  const h = harness();
  h.columns = 6; h.flip = [5, 7];
  h.run("lbFrame().query.offset = 56;");
  await h.seedAlbumWall();
  assert.deepEqual(browseSizes(h), ["28", "28"], "one rebuild is allowed per page and size, then the stamp holds");
  assert.deepEqual(browseOffsets(h), ["56", "56"]);
});

test("the measured selectors are the auto-fill grids in the stylesheet", () => {
  const h = harness();
  const css = ["style.css", "library-browser.css"].map(file => assetSource(file)).join("\n");
  assert.deepEqual(h.run("Object.keys(LB_GRIDS)"), ["albums", "artists"]);
  assert.deepEqual(h.run("Object.keys(LB_PAGE_SIZES)"), ["artists", "albums", "tracks"]);
  for (const cls of ["lb-albums", "lb-artist-grid", "album-related-grid"]) {
    assert.match(css, new RegExp("\\." + cls + " \\{[^}]*repeat\\(auto-fill"), cls + " must stay an auto-fill grid");
  }
  assert.match(css, /\.ov-album-row\.expanded \{[^}]*repeat\(auto-fill/);
  assert.match(css, /\.q-list \{[^}]*flex-direction: ?column/, "track lists stay single-column, so they need no alignment");
});

test("the genres tab rides the same initial index as artists", async () => {
  const h = harness();
  h.columns = 5;
  h.run(`S.view = "library"; S.libTab = "genres"; S.search = ""; LB.states = {};
    LB.artist = { items: Array.from({ length: 40 }, (_, i) => ({ name: '风格 ' + i, initial: 'F', first_char: 'F', track_count: i })), total: 40, initials: [{ key: 'F', count: 40 }] };
    LB.artistMode = "genre"; LB.artistAt = Date.now(); LB.artistPage = 1;`);
  await h.run("refreshLibraryBrowser()");
  await flush();
  assert.match(h.html("lb-header"), /按首字母瓦片检索；点击字母或风格图标筛选/, "the genre note replaces the artist wording");
  assert.match(h.html("lb-body"), /class="lb-artist-tile"/, "genre tiles reuse the artist grid");
  assert.match(h.elements.get("#lb-total").textContent, /40 个风格 · 匹配 40 个/);
  h.run(`ACT["lb-artist-open"]({ name: "爵士" });`);
  await flush();
  const q = h.run("JSON.stringify(lbFrame().query)");
  assert.match(q, /"category":"albums"/, "a genre tile drills to that genre's albums");
  assert.match(q, /"genre":"爵士"/);
});

test("pagerless playlist screens carry their own bottom clearance", () => {
  // 卡片刻意 padding-bottom:0、歌单页签与详情页都不铺分页器，末行会贴死卡底（手机上是"粘连"）。
  // 修法是把留白挂在这两处列表容器共用的类上，样式随曲库岛懒加载。
  const h = harness();
  h.run(`PLD.id = "p1"; PLD.detail = { name: "合辑", updated_at: Date.now(), items: [
    { track_id: "t1", title: "曲一", artist: "艺人", album: "专辑", duration_ms: 1000 },
    { track_id: "t2", title: "曲二", artist: "艺人", album: "专辑", duration_ms: 1000 }] };
    playlistPageItems(document.querySelector("#lb-body"));`);
  const body = h.html("lb-body");
  assert.match(body, /class="q-list pl-pagerless-list"/, "详情列表带共用容器类");
  assert.equal((body.match(/class="q-row"/g) || []).length, 2);
  assert.doesNotMatch(body, /undefined|NaN/);
  h.run(`PLD.id = ""; PLD.detail = null; S.libTab = "playlists";
    S.playlists = [{ id: "p1", name: "合辑", count: 2 }, { id: "p2", name: "另一单", count: 1 }];
    paintLibraryBrowserItems();`);
  const tab = h.html("lb-body");
  assert.match(tab, /class="q-list pl-pagerless-list"/, "页签列表带同一容器类");
  assert.equal((tab.match(/data-act="pl-open"/g) || []).length, 2);
  assert.match(assetSource("library-browser.css"), /\.pl-pagerless-list \{[^}]*padding-bottom: ?16px/, "容器自带 16px 底部留白");
  h.run(`PLD.id = "p1"; PLD.detail = { name: "空单", updated_at: Date.now(), items: [] }; playlistPageItems(document.querySelector("#lb-body"));`);
  assert.match(h.html("lb-body"), /class="empty/, "空歌单走占位盒，不铺这份列表");
});
