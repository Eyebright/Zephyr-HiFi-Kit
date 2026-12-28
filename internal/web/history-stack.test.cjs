"use strict";
// P0-5: drawers, modals (the fullscreen player console included) and confirms mirror
// themselves into browser history entries so the back key closes exactly one layer.
// The stack depth travels inside the pushState payload, and the popstate handler
// reconciles the open layers against it — so a gesture close plus its own trailing
// popstate never double-closes, and quick re-opens replace the entry instead of
// stacking history. The pairing deep-link scrub (P0-2) must stay scrubbed: layer
// entries carry UI state only and never rewrite the URL.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");

function harness({ history = true } = {}) {
  const elements = new Map();
  const listeners = new Map();
  const element = () => ({
    innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {},
    classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
    get firstElementChild() { return this.innerHTML ? { tagName: "div" } : null; },
    setAttribute(key, value) { this.attrs[key] = value; },
    getAttribute(key) { return this.attrs[key] ?? null; },
    querySelector: () => null, querySelectorAll: () => [], scrollTop: 0
  });
  for (const id of ["view", "modal-root", "drawer-root", "confirm-root", "player-bar-root", "toast-root", "global-search"])
    elements.set("#" + id, element());
  const historyStub = {
    entries: [{ state: null, url: "/" }], pos: 0, ops: [],
    pushState(state, title, url) {
      this.ops.push("push");
      this.entries.length = this.pos + 1;
      this.entries.push({ state, url });
      this.pos = this.entries.length - 1;
    },
    replaceState(state, title, url) {
      this.ops.push("replace");
      this.entries[this.pos] = { state, url: url === undefined ? this.entries[this.pos].url : url };
    },
    go(n) {
      this.ops.push("go" + n);
      this.pos = Math.max(0, Math.min(this.entries.length - 1, this.pos + n));
    }
  };
  const context = {
    console, URL, URLSearchParams, AbortController, Date, Math, JSON, Number, Object, Array, String, Boolean,
    Set, Map, Promise, Intl, RegExp, Error, Headers, Response, FormData, Blob,
    navigator: {}, location: { protocol: "http:", host: "localhost", search: "", href: "http://localhost/" },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: () => 0,
    getComputedStyle: () => ({}),
    renderSidebarNav() {}, bootstrapExperience() {},
    document: {
      hidden: false, activeElement: null, body: { contains: () => true, classList: { add() {}, toggle() {}, remove() {} } },
      getElementById: id => elements.get("#" + id) || null,
      querySelector: selector => elements.get(selector) || null,
      querySelectorAll: () => [],
      addEventListener() {}, createDocumentFragment: () => element()
    },
    __api: async () => ({}),
    __toast: () => {}
  };
  if (history) context.history = historyStub;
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
  const h = {
    elements, run: source => vm.runInContext(source, context),
    history: historyStub,
    // Emulate the async popstate the browser would deliver after a traversal.
    popstate() {
      const entry = historyStub.entries[historyStub.pos];
      for (const fn of listeners.get("popstate") || []) fn({ state: entry ? entry.state : null });
    },
    depth: () => h.run("uiLayers.length"),
    kinds: () => h.run("uiLayers.map(layer => layer.kind).join(',')"),
    open: id => elements.get("#" + id).innerHTML !== ""
  };
  return h;
}

test("layers add one history entry each and back closes exactly the top layer", () => {
  const h = harness();
  h.run('openDrawer("t", "s", "body")');
  assert.deepEqual([h.depth(), h.kinds()], [1, "drawer"]);
  assert.equal(h.history.pos, 1);
  assert.equal(JSON.stringify(h.history.entries[1].state), JSON.stringify({ ui: { kind: "drawer", depth: 1 } }));
  h.run('openModal("t", "body")');
  assert.deepEqual([h.depth(), h.kinds()], [2, "drawer,modal"]);
  let settled = null;
  h.run('confirmDlg({ message: "sure" }).then(v => { settled = v; });');
  assert.deepEqual([h.depth(), h.kinds()], [3, "drawer,modal,confirm"]);
  // Browser back from the confirm entry: only the confirm closes, and it resolves false.
  h.history.go(-1);
  h.popstate();
  assert.equal(h.depth(), 2, "one back closes one layer");
  assert.equal(h.kinds(), "drawer,modal");
  assert.equal(h.open("confirm-root"), false, "the confirm DOM is gone");
  assert.equal(h.open("modal-root"), true, "the modal underneath survives");
  // The promise settles on a microtask tick, never via a timer the vm lacks.
  return Promise.resolve().then(() => {
    assert.equal(h.run("settled"), false, "back answers the confirm with a cancel");
  });
});

test("gesture close drops its entry and the trailing popstate never double-closes", () => {
  const h = harness();
  h.run('openModal("t", "body")');
  h.run("closeModal()");
  assert.equal(h.depth(), 0, "the gesture close already dropped the layer");
  assert.equal(h.history.ops[h.history.ops.length - 1], "go-1", "its history entry is discarded too");
  const before = h.history.entries.map(entry => JSON.stringify(entry.state)).join("|");
  h.popstate(); // the async popstate for the initiated traversal
  assert.equal(h.depth(), 0, "the reconciliation is a no-op, not a second close");
  h.popstate(); // a stray re-delivery must not tear the page down either
  assert.equal(h.history.entries.map(entry => JSON.stringify(entry.state)).join("|"), before);
  // A second back from a fresh layer still closes once and only once.
  h.run('openDrawer("t", "s", "body")');
  h.run('openModal("t2", "body2")');
  assert.equal(h.depth(), 2);
  h.history.go(-1);
  h.popstate();
  assert.deepEqual([h.depth(), h.kinds()], [1, "drawer"]);
  assert.equal(h.open("modal-root"), false);
});

test("re-opening the same layer kind replaces its entry instead of stacking history", () => {
  const h = harness();
  h.run('openDrawer("first", "s", "body")');
  h.run('openDrawer("second", "s", "body2")');
  assert.deepEqual([h.depth(), h.history.pos], [1, 1], "the drill re-entry never stacks");
  assert.equal(JSON.stringify(h.history.entries[1].state), JSON.stringify({ ui: { kind: "drawer", depth: 1 } }));
  assert.equal(h.history.ops.includes("go-1"), false, "no traversal was queued for the swap");
  h.run('openModal("m", "body")');
  h.run('openModal("m2", "body2")');
  assert.equal(h.depth(), 2);
  assert.equal(h.history.pos, 2);
  // A fullscreen player re-open above the plain modal keeps the same depth, kind player.
  h.run('openModal("p", "body", "", { fullscreen: true })');
  assert.deepEqual([h.depth(), h.kinds()], [2, "drawer,player"]);
  assert.equal(h.history.entries[2].state.ui.depth, 2);
});

test("the pairing scrub is never undone: layer entries change no URL and back lands on the clean base", () => {
  const h = harness();
  // P0-2 scrubbed the pair parameter off the base entry with replaceState.
  h.run('history.replaceState(null, "", "/")');
  const base = h.history.entries[0];
  h.run('openDrawer("t", "s", "body")');
  h.run('openModal("t", "body")');
  for (const entry of h.history.entries) {
    assert.equal(entry.url, undefined === entry.url ? entry.url : entry.url, "sentinel");
    if (entry.url) assert.ok(!String(entry.url).includes("pair"), "a layer entry never rewrites the URL");
  }
  assert.equal(h.history.entries[1].url, undefined);
  assert.equal(h.history.entries[2].url, undefined);
  h.history.go(-2);
  h.popstate();
  assert.equal(h.history.entries[h.history.pos], base);
  assert.equal(h.run("location.search"), "");
});

/* The library browser is not loaded in this harness, so the page-layer tests hand
   app.js the few globals a detail navigation touches. The assertions are about the
   stack and its history entries, which is exactly what lives in app.js. */
function pageHarness() {
  const h = harness();
  h.run(`var LB={states:{},sel:new Set(),liveSel:new Set(),selAlbums:new Map(),searchTimer:0};
    lbState=()=>LB.states[S.libTab] || (LB.states[S.libTab]={frames:[{label:'grid',query:{category:S.libTab,page:1}}]});
    lbDefaultAlbumsQuery=()=>({category:'albums',page:1});
    refreshLibraryBrowser=async()=>{};`);
  return h;
}

test("a detail page stacks one entry and the back key hands the region back", () => {
  const h = pageHarness();
  h.run("S.view='library'; S.libTab='genres';");
  h.run("openAlbumPage('艺人','专辑')");
  assert.deepEqual([h.depth(), h.kinds()], [1, "page"]);
  assert.equal(JSON.stringify(h.history.entries[1].state), JSON.stringify({ ui: { kind: "page", depth: 1 } }));
  assert.equal(h.history.entries[1].url, undefined, "a page entry changes no URL either");
  h.run("openAlbumPage('艺人B','专辑B')");
  assert.deepEqual([h.depth(), h.history.pos], [1, 1], "相似专辑 reuses the album's entry instead of stacking");
  h.history.go(-1);
  h.popstate();
  assert.equal(h.depth(), 0, "one back closes the page layer");
  assert.equal(h.run("albumPageActive()"), false);
  assert.equal(h.run("S.libTab"), "genres", "and gives back the tab the album took over");
});

test("a playlist page stacks the same way and the album under it survives", () => {
  const h = pageHarness();
  h.run("S.view='library'; S.libTab='genres';");
  h.run("openAlbumPage('艺人','专辑')");
  h.run("openPlaylistPage('p1')");
  assert.deepEqual([h.depth(), h.kinds()], [2, "page,page"]);
  h.history.go(-1);
  h.popstate();
  assert.deepEqual([h.depth(), h.kinds()], [1, "page"], "back leaves the album page's own entry standing");
  assert.equal(h.run("albumPageActive()"), true, "the album the playlist replaced comes back");
  assert.equal(h.run("S.libTab"), "albums");
  assert.equal(h.run("ALB.origin.libTab"), "genres", "with the origin it had");
  assert.equal(h.run("PLD.id"), "");
});

test("without a history API the layers still open and close by their buttons", () => {
  const h = harness({ history: false });
  h.run('openDrawer("t", "s", "body")');
  assert.equal(h.open("drawer-root"), true);
  h.run('openModal("t", "body")');
  assert.equal(h.open("modal-root"), true);
  h.run("closeModal(); closeDrawer();");
  assert.equal(h.open("modal-root"), false);
  assert.equal(h.open("drawer-root"), false);
  assert.equal(h.run("uiLayers.length"), 0);
});
