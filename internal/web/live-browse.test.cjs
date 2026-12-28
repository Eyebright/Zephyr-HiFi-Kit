"use strict";
// Step ②: cloud sources (baidu, webdav) browse their folder tree live — one
// directory per request, raw-entry cursor paging, no scan dependency. These
// tests pin the frame flagging (lbItemQuery), the live endpoint request shape
// (including the refresh bypass), the reduced header (no search/sort/bulk),
// the file rows the index has not catalogued yet, and the pager actions.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");

function harness() {
  const elements = new Map();
  const stub = () => ({ innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, disabled: false, hidden: false,
    classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
    setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] ?? null; },
    querySelector: () => null, querySelectorAll: () => [] });
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root"]) elements.set("#" + id, stub());
  const h = { elements, calls: [], messages: [], picks: [], override: null };
  const context = {
    console, URL, URLSearchParams, AbortController, Date, Math, JSON, Number, Object, Array, String, Boolean, Set, Map, WeakMap, Promise, Intl, RegExp, Error,
    document: { querySelector: s => elements.get(s) || null, querySelectorAll: () => [], addEventListener() {}, getElementById: id => elements.get("#" + id) || null,
      body: { contains: () => true, classList: { toggle() {} } }, hidden: false, activeElement: null },
    location: { protocol: "http:", host: "localhost" }, navigator: {},
    getComputedStyle: () => ({}),
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) {
        const result = await h.override(method, route, body);
        if (result !== undefined) return result;
      }
      if (method === "GET" && route.startsWith("/library/artist-index?")) return { items: [], total: 0, initials: [] };
      if (method === "GET") return [];
      return {};
    },
    __toast: (...args) => h.messages.push(args),
    __pick: value => h.picks.push(JSON.parse(JSON.stringify(value)))
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext(`req = (method, route, opts) => __api(method, route, opts?.body ? JSON.parse(opts.body) : undefined);
    toast = __toast;
    openPushPicker = async opts => __pick({ kind: "push", trackIDs: Array.from(opts.trackIDs || []), track: opts.track || null, label: opts.label || "" });
    openPlPicker = async ids => __pick({ kind: "playlist", ids: Array.from(ids) });`, context);
  h.run = source => vm.runInContext(source, context);
  h.html = id => h.elements.get("#" + id).innerHTML;
  h.liveRoute = () => h.calls.filter(c => c.route.startsWith("/library/browse/live?")).map(c => new URLSearchParams(c.route.split("?")[1]));
  return h;
}

// A realistic first window of a half-scanned baidu folder. The window echoes
// the requested offset so the cursor paging assertions see the walk advance.
function livePage(over = {}) {
  return {
    category: "folders", source_id: "src-1", directory: "sub", offset: 0, next_offset: 3,
    page_size: 24, total: -1, has_more: true, live: true, source_kind: "baidu",
    items: [
      { kind: "folder", name: "live", value: "sub/live", directory: "sub/live", source_id: "src-1", source_kind: "baidu", mtime: 1700000000 },
      { kind: "track", name: "A 曲", value: "trk-a", source_id: "src-1", directory: "sub", source_kind: "baidu",
        track: { id: "trk-a", title: "A 曲", artist: "艺人", album: "专辑", duration_ms: 1000, decodable: true, rel_path: "sub/a.flac" } },
      { kind: "file", name: "b.mp3", value: "sub/b.mp3", source_id: "src-1", directory: "sub", source_kind: "baidu", size: 2000, mtime: 1700000001 }
    ],
    ...over
  };
}
function seedLiveFrame(h, over = {}) {
  h.override = (method, route) => {
    const offset = Number(new URLSearchParams(route.split("?")[1]).get("offset") || 0);
    return livePage({ offset, next_offset: offset + 3, ...over });
  };
  h.run(`S.view = "library"; S.libTab = "folders";
    LB.states = { folders: { frames: [{ label: "文件夹", query: ${JSON.stringify({ category: "folders", field: "path", sort: "name", direction: "asc", q: "", source_id: "src-1", directory: "sub", live: "1", offset: 0 })} }] } };`);
}
// The painted strings come from the word list; match them literally, not as regex.
const literal = (h, expr) => new RegExp(h.run(expr).replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));

test("cloud sources switch folder frames to live mode, local and SMB keep the index", () => {
  const h = harness();
  h.run('S.libTab = "folders"; lbState();');
  const baidu = h.run("lbItemQuery({kind:'source', value:'src-1', source_id:'src-1', source_kind:'baidu'})");
  assert.equal(baidu.live, "1");
  assert.equal(baidu.category, "folders");
  assert.equal(baidu.source_id, "src-1");
  assert.equal("page" in baidu, false, "live frames walk a cursor, not 1-based pages");
  assert.equal("recursive" in baidu, false);
  const local = h.run("lbItemQuery({kind:'source', value:'src-2', source_id:'src-2', source_kind:'local'})");
  assert.equal("live" in local, false);
  assert.equal(local.recursive, false, "indexed sources keep the recursive switch");
  // Deeper levels inherit the frame's mode, and a source row without a kind
  // (an old snapshot written before source_kind existed) stays indexed.
  h.run('LB.states = { folders: { frames: [{ label: "f", query: { category: "folders", live: "1", source_id: "src-1", directory: "MUSIC" } }] } };');
  const child = h.run("lbItemQuery({kind:'folder', value:'MUSIC/sub', source_id:'src-1', directory:'MUSIC/sub'})");
  assert.equal(child.live, "1");
  assert.equal(child.directory, "MUSIC/sub");
  h.run('LB.states = { folders: { frames: [{ label: "f", query: { category: "folders", source_id: "src-1", directory: "MUSIC" } }] } };');
  const legacy = h.run("lbItemQuery({kind:'source', value:'src-1', source_id:'src-1'})");
  assert.equal("live" in legacy, false);
  assert.equal(h.run("lbLiveKind('webdav') && lbLiveKind('baidu') && !lbLiveKind('smb') && !lbLiveKind('local')"), true);
});

test("a Baidu live frame fetches one directory level and renders on-demand rows without index controls", async () => {
  const h = harness();
  seedLiveFrame(h);
  await h.run("refreshLibraryBrowser()");
  const live = h.liveRoute();
  assert.equal(live.length, 1);
  assert.equal(live[0].get("source_id"), "src-1");
  assert.equal(live[0].get("directory"), "sub");
  assert.equal(live[0].get("offset"), "0");
  assert.equal(live[0].get("page_size"), "24");
  assert.equal(live[0].get("refresh"), null);
  // The live window has no total: the honest counter is what was walked, and the
  // toolbar collapses to the hint (no search, sort, recursive, whole-list actions).
  const header = h.html("lb-header");
  assert.doesNotMatch(header, /lb-toolbar/);
  assert.doesNotMatch(header, /lb-recursive/);
  assert.doesNotMatch(header, /data-act="lb-all"/);
  assert.match(header, literal(h, "lbT('libLiveNote')"));
  assert.equal(h.elements.get("#lb-total").textContent, h.run("lbT('libLiveLoaded', { count: I18n.number(3) })"));
  const body = h.html("lb-body");
  // Baidu can catalogue rows on demand, so the live bulk bar and per-row
  // checkboxes are offered; the indexed-only filter shortcut stays hidden.
  assert.match(body, /lb-bulk/);
  assert.doesNotMatch(body, /lb-bulk-filtered/);
  assert.match(body, /data-act="lb-pick"/);
  assert.match(body, /data-change="lb-live-select" data-token="f:sub\/b\.mp3"/);
  assert.match(body, /data-change="lb-live-select" data-token="d:sub\/live"/);
  assert.match(body, /A 曲/);
  assert.match(body, /b\.mp3/);
  const fileRowHint = h.run("[fmtBytes(2000), lbT('libLiveUnindexedOnDemand')].join(' · ')");
  assert.ok(body.includes(fileRowHint), "file row shows size + on-demand hint");
  assert.doesNotMatch(body, /disabled/, "live actions stay enabled for on-demand indexing");
  assert.match(body, /rel-path|rel_path|sub\/a\.flac/, "indexed track row keeps its path detail");
  const pages = h.html("lb-pages");
  assert.match(pages, /data-act="lb-live-prev"[^>]*disabled/);
  assert.match(pages, /data-act="lb-live-more"(?![^>]*disabled)/);
  assert.match(pages, literal(h, "lbT('libLiveMore')"));
});

test("WebDAV live pages stay inert with no selection or on-demand indexing", async () => {
  const h = harness();
  seedLiveFrame(h, {
    source_kind: "webdav",
    items: [
      { kind: "folder", name: "live", value: "sub/live", directory: "sub/live", source_id: "src-1", source_kind: "webdav" },
      { kind: "track", name: "A 曲", value: "trk-a", source_id: "src-1", directory: "sub", source_kind: "webdav",
        track: { id: "trk-a", title: "A 曲", decodable: true, rel_path: "sub/a.flac" } },
      { kind: "file", name: "b.mp3", value: "sub/b.mp3", source_id: "src-1", directory: "sub", source_kind: "webdav", size: 2000 }
    ]
  });
  await h.run("refreshLibraryBrowser()");
  const body = h.html("lb-body");
  assert.doesNotMatch(body, /lb-bulk/);
  assert.doesNotMatch(body, /lb-live-select/);
  assert.ok(body.includes(h.run("fmtBytes(2000) + ' · ' + lbT('libLiveUnindexed')")));
  const disabledActions = (body.match(/disabled/g) || []).length;
  assert.ok(disabledActions >= 2, "WebDAV file-row actions stay disabled");
  await h.run("ACT['lb-pick']({ index: 2, mode: 'play' })");
  assert.equal(h.calls.filter(c => c.route === "/library/live/index").length, 0, "WebDAV never calls on-demand indexing");
  assert.equal(h.picks.length, 0);
});

test("Baidu live selection indexes on demand and opens the playlist picker", async () => {
  const h = harness();
  seedLiveFrame(h);
  const base = h.override;
  h.override = async (method, route, body) => {
    if (method === "POST" && route === "/library/live/index") {
      assert.equal(h.run("LB.indexing"), true, "the indexing flag stays on while the POST is in flight");
      assert.match(h.html("lb-body"), literal(h, "lbT('libLiveIndexing')"));
      return { source_id: body.source_id, items: [], track_ids: ["new-file", "new-folder"], failed: 0 };
    }
    return base(method, route, body);
  };
  await h.run("refreshLibraryBrowser()");
  const liveBefore = h.liveRoute().length;
  h.run("ACT['lb-bulk-page']()");
  assert.equal(h.run("[LB.sel.size, LB.liveSel.size].join(',')"), "1,2");
  h.run("ACT['lb-bulk-clear']()");
  assert.equal(h.run("[LB.sel.size, LB.liveSel.size].join(',')"), "0,0");
  h.run("ACT['lb-bulk-page']()");
  await h.run("ACT['lb-bulk-playlist']()");
  const indexCall = h.calls.find(c => c.method === "POST" && c.route === "/library/live/index");
  assert.equal(JSON.stringify(indexCall.body), JSON.stringify({ source_id: "src-1", paths: ["sub/b.mp3"], directories: ["sub/live"] }));
  assert.equal(h.run("LB.liveSel.size"), 0);
  assert.equal(h.run("LB.indexing"), false);
  assert.equal(h.liveRoute().length, liveBefore + 1, "a successful index reloads the live window");
  assert.equal(JSON.stringify(h.picks.at(-1)), JSON.stringify({ kind: "playlist", ids: ["trk-a", "new-file", "new-folder"] }));
});

test("Baidu live bulk queue resolves on-demand track ids before enqueueing", async () => {
  const h = harness();
  seedLiveFrame(h);
  const base = h.override;
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/library/live/index") return { source_id: "src-1", items: [], track_ids: ["new-1"], failed: 0 };
    if (method === "POST" && route.startsWith("/nodes/")) return { session_id: "sess-1" };
    return base(method, route, body);
  };
  h.run(`PB.deviceKey = "node-1::default"; PB.devices = [{ node_id: "node-1", hw: "default", device_key: "node-1::default", enabled: true, present: true, online: true, name: "客厅" }];`);
  await h.run("refreshLibraryBrowser()");
  h.run(`CHG['lb-live-select']({ dataset: { token: "f:sub/b.mp3" }, checked: true });`);
  await h.run("ACT['lb-bulk-next']()");
  const indexCall = h.calls.find(c => c.method === "POST" && c.route === "/library/live/index");
  assert.equal(JSON.stringify(indexCall.body), JSON.stringify({ source_id: "src-1", paths: ["sub/b.mp3"] }));
  const queueCall = h.calls.find(c => c.method === "POST" && c.route === "/nodes/node-1/queue/batch");
  assert.ok(queueCall, "the resolved track ids reach the existing queue batch call");
  assert.equal(JSON.stringify(queueCall.body), JSON.stringify({ track_ids: ["new-1"], next: true, device_key: "node-1::default" }));
  assert.equal(h.run("LB.sel.size"), 0);
  assert.equal(h.run("LB.liveSel.size"), 0);
  assert.ok(h.messages.some(m => m[1] === "ok"), "queue confirmation toast is shown");
});

test("a single Baidu live row indexes on demand before opening a picker", async () => {
  const h = harness();
  seedLiveFrame(h);
  const base = h.override;
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/library/live/index") return { source_id: "src-1", items: [], track_ids: ["trk-new"], failed: 0 };
    return base(method, route, body);
  };
  await h.run("refreshLibraryBrowser()");
  await h.run("ACT['lb-pick']({ index: 2, mode: 'play' })");
  let call = h.calls.find(c => c.method === "POST" && c.route === "/library/live/index");
  assert.equal(JSON.stringify(call.body), JSON.stringify({ source_id: "src-1", paths: ["sub/b.mp3"] }));
  assert.equal(h.run("LB.liveSel.size"), 0);
  assert.equal(JSON.stringify(h.picks.at(-1)), JSON.stringify({ kind: "push", trackIDs: ["trk-new"], track: null, label: "b.mp3" }));
  await h.run("ACT['lb-pick']({ index: 0, mode: 'playlist' })");
  call = h.calls.filter(c => c.method === "POST" && c.route === "/library/live/index").at(-1);
  assert.equal(JSON.stringify(call.body), JSON.stringify({ source_id: "src-1", directories: ["sub/live"] }));
  assert.equal(JSON.stringify(h.picks.at(-1)), JSON.stringify({ kind: "playlist", ids: ["trk-new"] }));
});

test("on-demand indexing reports failures, empty selections and partial batches", async () => {
  const h = harness();
  seedLiveFrame(h);
  const base = h.override;
  let reply = { source_id: "src-1", items: [{ value: "sub/b.mp3", error: "403 文件不可读" }], track_ids: [], failed: 1 };
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/library/live/index") return reply;
    return base(method, route, body);
  };
  await h.run("refreshLibraryBrowser()");
  const liveBefore = h.liveRoute().length;
  await h.run("ACT['lb-pick']({ index: 2, mode: 'play' })");
  assert.equal(h.picks.length, 0);
  assert.equal(h.messages.at(-1)[1], "err");
  assert.match(h.messages.at(-1)[0], literal(h, "lbT('libLiveIndexFailed')"));
  assert.equal(h.run("LB.liveSel.size"), 0);
  assert.equal(h.liveRoute().length, liveBefore, "a failed index does not force a live reload");
  reply = { source_id: "src-1", items: [], track_ids: [], failed: 0 };
  await h.run("ACT['lb-pick']({ index: 2, mode: 'play' })");
  assert.equal(h.picks.length, 0);
  assert.equal(h.messages.at(-1)[1], "warn");
  assert.match(h.messages.at(-1)[0], literal(h, "lbT('libLiveNoAudio')"));
  h.run(`CHG['lb-live-select']({ dataset: { token: "f:sub/b.mp3" }, checked: true })`);
  reply = { source_id: "src-1", items: [{ value: "sub/b.mp3", error: "403" }], track_ids: ["t-ok"], failed: 1 };
  await h.run("ACT['lb-bulk-playlist']()");
  assert.match(h.messages.at(-1)[0], literal(h, "lbT('libLiveIndexPartial', { ok: I18n.number(1), failed: I18n.number(1) })"));
  assert.equal(JSON.stringify(h.picks.at(-1)), JSON.stringify({ kind: "playlist", ids: ["t-ok"] }));
  h.run(`CHG['lb-live-select']({ dataset: { token: "f:sub/b.mp3" }, checked: true })`);
  reply = { source_id: "src-1", items: [], track_ids: ["t-trunc"], failed: 0, truncated: true };
  await h.run("ACT['lb-bulk-playlist']()");
  assert.match(h.messages.at(-1)[0], literal(h, "lbT('libLiveIndexTruncated', { count: I18n.number(1) })"));
  assert.equal(JSON.stringify(h.picks.at(-1)), JSON.stringify({ kind: "playlist", ids: ["t-trunc"] }));
});

test("live selection is scoped to one live directory", async () => {
  const h = harness();
  seedLiveFrame(h);
  await h.run("refreshLibraryBrowser()");
  h.run(`CHG['lb-live-select']({ dataset: { token: "f:sub/b.mp3" }, checked: true })`);
  assert.equal(h.run("LB.liveSel.size"), 1);
  h.run("paintLibraryBrowserItems()");
  assert.equal(h.run("LB.liveSel.size"), 1, "a same-scope repaint keeps the tick");
  h.run(`lbFrame().query.directory = "sub/live"; paintLibraryBrowserItems();`);
  assert.equal(h.run("LB.liveSel.size"), 0, "moving to another directory clears the live selection");
});

test("Baidu live cue sheets stay inert and are skipped by page selection", async () => {
  const h = harness();
  seedLiveFrame(h, { items: [
    { kind: "file", name: "disc.cue", value: "sub/disc.cue", source_id: "src-1", source_kind: "baidu", size: 50 },
    { kind: "file", name: "b.mp3", value: "sub/b.mp3", source_id: "src-1", source_kind: "baidu", size: 2000 }
  ] });
  await h.run("refreshLibraryBrowser()");
  const body = h.html("lb-body");
  assert.doesNotMatch(body, /data-token="f:sub\/disc\.cue"/);
  assert.match(body, /data-token="f:sub\/b\.mp3"/);
  h.run("ACT['lb-bulk-page']()");
  assert.equal(h.run("LB.liveSel.size"), 1);
  assert.equal(h.run("Array.from(LB.liveSel)[0]"), "f:sub/b.mp3");
});

test("the live pager walks next_offset forward and back", async () => {
  const h = harness();
  seedLiveFrame(h);
  await h.run("refreshLibraryBrowser()");
  await h.run("ACT['lb-live-more']()");
  const live = h.liveRoute();
  assert.equal(live.length, 2);
  assert.equal(live[1].get("offset"), "3", "load more continues at next_offset");
  assert.equal(h.run("lbFrame().query.offset"), 3);
  // Now the window has a predecessor: prev is offered with the previous start.
  const pages = h.html("lb-pages");
  assert.doesNotMatch(pages, /data-act="lb-live-prev"[^>]*disabled/);
  assert.match(pages, /data-act="lb-live-prev" data-offset="0"/);
  await h.run("ACT['lb-live-prev']({ offset: '0' })");
  assert.equal(h.run("lbFrame().query.offset"), 0);
  assert.equal(h.liveRoute()[2].get("offset"), "0");
});

test("reload on a live frame bypasses both caches once", async () => {
  const h = harness();
  seedLiveFrame(h);
  await h.run("refreshLibraryBrowser()");
  h.run("refreshCurrent = async () => {};");
  await h.run("ACT['lib-refresh']()");
  assert.equal(h.run("lbFrame().query.refresh"), "1", "the wrapper flags the frame before delegating");
  await h.run("refreshLibraryBrowser()");
  const live = h.liveRoute();
  assert.equal(live.length, 2);
  assert.equal(live[1].get("refresh"), "1");
  assert.ok(live[1].get("_"), "a nonce rides along to walk past the HTTP-level cache");
  assert.equal(h.run("lbFrame().query.refresh"), undefined, "the bypass is one-shot");
  await h.run("refreshLibraryBrowser()");
  assert.equal(h.liveRoute()[2].get("refresh"), null, "the next plain load does not hammer the source");
});

test("an empty live directory offers a retry, not the folder-settings dead end", async () => {
  const h = harness();
  seedLiveFrame(h);
  h.override = () => livePage({ items: [], has_more: false, next_offset: 0 });
  await h.run("refreshLibraryBrowser()");
  const body = h.html("lb-body");
  assert.match(body, /data-act="lib-refresh"/);
  assert.doesNotMatch(body, /data-act="settings-open"/);
  assert.match(body, literal(h, "lbT('libLiveEmpty')"));
  const pages = h.html("lb-pages");
  assert.match(pages, /data-act="lb-live-more"[^>]*disabled/);
});

test("a failed live load surfaces the retry path", async () => {
  const h = harness();
  seedLiveFrame(h);
  h.override = () => { const err = new Error("remote boom"); err.data = { message_code: "errors.remote_source_failed", error: "上游失败" }; throw err; };
  await h.run("refreshLibraryBrowser()");
  assert.ok(h.run("LB.error"), "the error is retained for the header repaint");
  const body = h.html("lb-body");
  assert.match(body, /data-act="lib-refresh"/);
  assert.match(body, /上游失败/);
});
