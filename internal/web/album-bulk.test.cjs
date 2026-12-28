"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const vm = require("node:vm");

// The albums wall selects whole albums: cards carry checkboxes, the bulk bar
// counts 张专辑, and submitting expands each selected group through
// /library/select-albums instead of the old one-representative-track trick.
function harness() {
  const elements = new Map();
  const element = () => ({ innerHTML: "", textContent: "", value: "", dataset: {}, disabled: false, attrs: {}, classList: { toggle() {}, add() {}, remove() {} }, setAttribute(k, v) { this.attrs[k] = v; }, querySelectorAll: () => [] });
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "modal-root"]) elements.set("#" + id, element());
  const h = { elements, calls: [], messages: [], override: null };
  const context = {
    console, URL, URLSearchParams, AbortController,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    document: { querySelector: s => elements.get(s) || null, querySelectorAll: () => [], addEventListener() {} },
    location: { protocol: "http:", host: "localhost" }, navigator: {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      if (route === "/favorites/albums") return { items: [] };
      if (route.startsWith("/favorites/state?")) return { track: false, album: false, artist: "", album_name: "" };
      if (method !== "GET") return { saved: true };
      return {};
    },
    __toast: (...args) => h.messages.push(args)
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js", "favorites.js"]) vm.runInContext(assetSource(name), context);
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  h.run = source => vm.runInContext(source, context);
  h.seedAlbumWall = () => h.run(`S.view="library"; S.libTab="albums"; LB.busy=false; LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear();
    LB.states={albums:{frames:[{label:"专辑",query:{category:"albums",page:1,offset:0,page_size:24,field:"all",sort:"name",direction:"asc",artist_mode:"album",q:""}}]}};
    LB.page={category:"albums",total:2,total_tracks:5,page:1,page_size:24,offset:0,items:[
      {kind:"album",artist:"A1",album:"X",value:"X",track_count:3,year:2020,decodable:true},
      {kind:"album",artist:"A2",album:"Y",value:"Y",track_count:2,year:2021,decodable:true}]};`);
  return h;
}

test("album cards carry whole-album checkboxes and the header drops the all-results push", () => {
  const h = harness();
  h.seedAlbumWall();
  h.run("paintLibraryBrowserHeader(); paintLibraryBrowserItems()");
  const header = h.elements.get("#lb-header").innerHTML;
  assert.doesNotMatch(header, /data-act="lb-all"/, "no push-one-representative-track button on the albums wall");
  const body = h.elements.get("#lb-body").innerHTML;
  assert.equal((body.match(/data-change="lb-album-select"/g) || []).length, 2);
  assert.doesNotMatch(body, /data-act="lb-bulk-enqueue"/, "bulk actions wait for a selection");
  assert.equal((body.match(/<article class="lb-album">/g) || []).length, 2, "unselected cards keep the plain class");
});

test("checking an album card counts groups in 张专辑 and clears as one action", () => {
  const h = harness();
  h.seedAlbumWall();
  h.run("paintLibraryBrowserItems()");
  const key0 = h.run("lbAlbumKey(LB.page.items[0])");
  h.run(`CHG["lb-album-select"]({checked:true,dataset:{index:"0",key:${JSON.stringify(key0)}}})`);
  assert.equal(h.run("LB.selAlbums.size"), 1);
  let body = h.elements.get("#lb-body").innerHTML;
  assert.match(body, /<article class="lb-album selected">/, "the checked card repaints with the selected class");
  assert.match(body, /class="lb-bulk"/);
  assert.match(body, /已选 1 张专辑/);
  assert.doesNotMatch(body, /data-act="lb-bulk-playlist"/, "album bulk actions skip playlist padding");
  h.run(`CHG["lb-album-select"]({checked:false,dataset:{index:"0",key:${JSON.stringify(key0)}}})`);
  assert.equal(h.run("LB.selAlbums.size"), 0);
  assert.doesNotMatch(h.elements.get("#lb-body").innerHTML, /data-act="lb-bulk-enqueue"/);
});

test("select-page gathers album groups without any API round-trip", () => {
  const h = harness();
  h.seedAlbumWall();
  h.run("lbSelectPage()");
  assert.equal(h.run("LB.selAlbums.size"), 2);
  assert.equal(JSON.stringify(h.calls.filter(c => c.method !== "GET" || !c.route.startsWith("/favorites"))), "[]", "page selection reads the mounted cards only");
  assert.match(h.run("lbSelectedText()"), /已选 2 张专辑/);
});

test("select-filtered asks for album keys and submit expands whole albums", async () => {
  const h = harness();
  h.seedAlbumWall();
  h.override = async (method, route) => {
    if (method === "GET" && route.startsWith("/library/album-keys?")) return { albums: [{ artist: "A1", album: "X" }, { artist: "A9", album: "Z" }] };
    if (method === "POST" && route === "/library/select-albums") return { track_ids: ["x1", "x2", "z1"] };
    return undefined;
  };
  await h.run("lbSelectFiltered()");
  const keysCall = h.calls.find(c => c.method === "GET" && c.route.startsWith("/library/album-keys?"));
  assert.ok(keysCall, "the albums wall queries keys, not representative tracks");
  assert.match(keysCall.route, /category=albums/);
  assert.match(keysCall.route, /artist_mode=album/);
  assert.equal(h.run("LB.selAlbums.size"), 2, "X arrives once from the filter even though the card was not mounted");
  assert.equal(JSON.stringify(h.messages.at(-1)), JSON.stringify(["已按筛选选中 2 张专辑", "ok"]));
  const ids = await h.run("lbResolveSelection()");
  assert.equal(JSON.stringify(ids), JSON.stringify(["x1", "x2", "z1"]));
  const post = h.calls.find(c => c.method === "POST" && c.route === "/library/select-albums");
  assert.equal(JSON.stringify(post.body), JSON.stringify({ albums: [{ artist: "A1", album: "X" }, { artist: "A9", album: "Z" }], artist_mode: "album" }));
});

test("mixed selections report both units and track categories keep their all-results buttons", () => {
  const h = harness();
  h.seedAlbumWall();
  h.run("LB.sel.add('t9'); LB.selAlbums.set(lbAlbumKey(LB.page.items[0]), {album:'X',artist:'A1',mode:'album'}); paintLibraryBrowserItems()");
  assert.match(h.elements.get("#lb-body").innerHTML, /已选 1 张专辑 · 1 首曲目/);
  h.run("LB.selAlbums.clear(); lbFrame().query.category='tracks'; LB.page.category='tracks'; paintLibraryBrowserHeader();");
  assert.match(h.elements.get("#lb-header").innerHTML, /data-act="lb-all" data-mode="play"/, "the track list keeps 全部结果推送 / 排队");
});

test("switching library tabs drops the pending album selection", () => {
  const h = harness();
  h.seedAlbumWall();
  h.run("lbSelectPage(); refreshLibraryBrowser=async()=>{}; libraryBrowserTab('tracks')");
  assert.equal(h.run("LB.selAlbums.size"), 0);
});
