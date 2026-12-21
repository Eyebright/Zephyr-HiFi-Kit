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

function harness() {
  const elements = new Map();
  const stub = () => ({ innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, disabled: false, hidden: false,
    classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
    setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] ?? null; },
    querySelector: () => null, querySelectorAll: () => [] });
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root"]) elements.set("#" + id, stub());
  const h = { elements, calls: [], messages: [], override: null };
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
    __toast: (...args) => h.messages.push(args)
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "app.js", "library-browser.js"]) {
    vm.runInContext(fs.readFileSync(path.join(assets, name), "utf8"), context, { filename: name });
  }
  vm.runInContext("req = (method, route, opts) => __api(method, route, opts?.body ? JSON.parse(opts.body) : undefined); toast = __toast;", context);
  h.run = source => vm.runInContext(source, context);
  h.html = id => h.elements.get("#" + id).innerHTML;
  h.liveRoute = () => h.calls.filter(c => c.route.startsWith("/library/browse/live?")).map(c => new URLSearchParams(c.route.split("?")[1]));
  return h;
}

// A realistic first window of a half-scanned baidu folder. The window echoes
// the requested offset so the cursor paging assertions see the walk advance.
function livePage(over = {}) {
  return {
    category: "folders", source_id: "src-1", directory: "MUSIC/sub", offset: 0, next_offset: 3,
    page_size: 24, total: -1, has_more: true, live: true,
    items: [
      { kind: "folder", name: "live", value: "MUSIC/sub/live", directory: "MUSIC/sub/live", source_id: "src-1", source_kind: "baidu", mtime: 1700000000 },
      { kind: "track", name: "A 曲", value: "trk-a", source_id: "src-1", directory: "MUSIC/sub", source_kind: "baidu",
        track: { id: "trk-a", title: "A 曲", artist: "艺人", album: "专辑", duration_ms: 1000, decodable: true, rel_path: "MUSIC/sub/a.flac" } },
      { kind: "file", name: "b.mp3", value: "MUSIC/sub/b.mp3", source_id: "src-1", directory: "MUSIC/sub", source_kind: "baidu", size: 2000, mtime: 1700000001 }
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
    LB.states = { folders: { frames: [{ label: "文件夹", query: ${JSON.stringify({ category: "folders", field: "path", sort: "name", direction: "asc", q: "", source_id: "src-1", directory: "MUSIC/sub", live: "1", offset: 0 })} }] } };`);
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

test("a live frame fetches one directory level and renders it without index controls", async () => {
  const h = harness();
  seedLiveFrame(h);
  await h.run("refreshLibraryBrowser()");
  const live = h.liveRoute();
  assert.equal(live.length, 1);
  assert.equal(live[0].get("source_id"), "src-1");
  assert.equal(live[0].get("directory"), "MUSIC/sub");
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
  assert.doesNotMatch(body, /lb-bulk/, "a live page selects per row, not via the bulk bar");
  // Indexed track renders playable; the un-indexed file is honest but inert.
  assert.match(body, /data-act="lb-pick"/);
  assert.match(body, /A 曲/);
  assert.match(body, /b\.mp3/);
  const fileRowHint = h.run("[fmtBytes(2000), lbT('libLiveUnindexed')].join(' · ')");
  assert.ok(body.includes(fileRowHint), "file row shows size + unindexed hint");
  const disabledPair = (body.match(/disabled/g) || []).length;
  assert.ok(disabledPair >= 2, "both file-row actions are disabled");
  assert.match(body, /rel-path|rel_path|MUSIC\/sub\/a\.flac/, "indexed track row keeps its path detail");
  const pages = h.html("lb-pages");
  assert.match(pages, /data-act="lb-live-prev"[^>]*disabled/);
  assert.match(pages, /data-act="lb-live-more"(?![^>]*disabled)/);
  assert.match(pages, literal(h, "lbT('libLiveMore')"));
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
