"use strict";
// Folder drill-down: a source or folder row opens its children keyed by the browse
// API's source_id (never the retired mount_id), the album page's 打开文件夹 lands on
// the directory chain shared by the album's tracks, and an album whose tracks carry
// no folder info says so instead of falling through to an unrelated toast.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const tick = () => new Promise(resolve => setImmediate(resolve));
function deferred() { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }

function harness() {
  const elements = new Map();
  const element = extra => Object.assign({
    innerHTML: "", textContent: "", value: "", dataset: {}, disabled: false, hidden: false, attrs: {},
    classList: { toggle() {}, add() {}, remove() {}, contains: () => false },
    setAttribute(key, value) { this.attrs[key] = value; }, getAttribute(key) { return this.attrs[key] ?? null; },
    querySelector: () => null, querySelectorAll: () => [],
    get firstElementChild() { return this.innerHTML ? { tagName: "div" } : null; }
  }, extra);
  for (const id of ["view", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root", "drawer-root"]) elements.set("#" + id, element());
  // A history stub plus a popstate registry, so a test can play the browser back key:
  // the traversal is the stub's, the delivered event is replayed by h.popstate().
  const listeners = new Map();
  const historyStub = {
    entries: [{ state: null, url: "/" }], pos: 0, ops: [],
    pushState(state) { this.entries.length = this.pos + 1; this.entries.push({ state }); this.pos = this.entries.length - 1; this.ops.push("push"); },
    replaceState(state) { this.entries[this.pos] = { state }; this.ops.push("replace"); },
    go(n) { this.ops.push("go" + n); this.pos = Math.max(0, Math.min(this.entries.length - 1, this.pos + n)); }
  };
  const h = { elements, calls: [], messages: [], mounts: [], history: historyStub,
    popstate() { const entry = historyStub.entries[historyStub.pos]; for (const fn of listeners.get("popstate") || []) fn({ state: entry ? entry.state : null }); },
    layers: () => h.run("uiLayers.map(layer => layer.kind).join(',')") };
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
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      if (route === "/mounts") return h.mounts;
      if (route.startsWith("/library/browse?")) {
        const q = new URLSearchParams(route.split("?")[1]);
        return { category: q.get("category") || "", page: 1, page_size: Number(q.get("page_size")) || 24, offset: 0, total: 0, total_tracks: 0, items: [] };
      }
      if (route.startsWith("/library/related?")) return { items: [] };
      if (route.startsWith("/library/select?")) return { track_ids: [] };
      throw new Error("Unexpected route " + route);
    },
    __toast: (...args) => h.messages.push(args)
  };
  context.window = context;
  context.history = historyStub;
  context.addEventListener = (type, fn) => {
    if (!listeners.has(type)) listeners.set(type, []);
    listeners.get(type).push(fn);
  };
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  h.run = source => vm.runInContext(source, context);
  h.header = () => elements.get("#lb-header").innerHTML;
  h.body = () => elements.get("#lb-body").innerHTML;
  h.browse = () => h.calls.filter(c => c.route.startsWith("/library/browse?")).map(c => new URLSearchParams(c.route.split("?")[1]));
  return h;
}

test("the album 打开文件夹 jump leaves the album page reachable", async () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[{id:'mnt-1',share:'音乐库'}];
    LB.states.folders={frames:[{label:'文件目录',query:{category:'folders',page:1}}]};
    ALB.artist='艺人'; ALB.album='专辑'; ALB.copies=true; ALB.loaded=true;
    ALB.origin={view:'library', libTab:'years', frames:[{label:'年份',query:{category:'years',page:1,offset:9}}]};
    ALB.tracks=[{id:'t1',title:'曲一',source_id:'mnt-1',rel_path:'中文/01.flac'}];`);
  await h.run("ACT['album-open-folder']()");
  assert.equal(h.layers(), "page", "the jump stacks exactly one page layer");
  assert.equal(h.history.pos, 1, "and mirrors itself into a history entry the back key can walk");
  assert.equal(h.history.entries[1].state.ui.kind, "page");
  assert.equal(h.run("navPageAlbum() && navPageAlbum().album"), "专辑");
  assert.ok(h.header().includes('class="btn ghost xs lb-back-album" data-act="album-page-back"'), "the folder screen points back at the album it came from");
  assert.ok(h.header().includes(" 专辑</button>"), "the crumb names the album instead of a generic 返回");
  assert.equal(h.run("LB.states.folders.frames.length"), 3, "the drill path itself is the album's directory chain");

  h.run("ACT['album-page-back']()");
  await tick();
  assert.equal(h.layers(), "", "the jump's layer is spent, not left dangling");
  assert.ok(h.history.ops.includes("go-1"), "its history entry is discarded too");
  assert.equal(h.run("S.libTab"), "albums", "back lands on the album page, not the folder root");
  assert.equal(h.run("albumPageActive()"), true);
  assert.equal(h.run("ALB.copies"), true, "the duplicate toggle the user set survives the round trip");
  assert.equal(h.run("LB.states.folders.frames.length"), 1, "the folder tab is left where the jump found it");
  assert.ok(h.browse().some(q => q.get("album") === "专辑"), "the album page re-reads its own tracks");
  assert.equal(h.run("ALB.origin.libTab"), "years", "and its own 返回 still knows the list before it");

  h.run("ACT['album-page-back']()");
  await tick();
  assert.equal(h.run("S.libTab"), "years", "a second back leaves the album page for that list");
  assert.equal(h.run("lbFrame().query.offset"), 9, "with the page it was on");
});

test("a source row opens its folders keyed by source_id", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN'); S.view='library'; S.libTab='folders';");
  const source = { kind: "source", name: "音乐", value: "mnt-1", source_id: "mnt-1", directory: "", track_count: 12, album_count: 3 };
  const folder = { kind: "folder", name: "子目录", value: "中文/子目录", source_id: "mnt-1", directory: "中文/子目录", track_count: 4 };
  const track = { id: "t1", title: "曲一", rel_path: "中文/子目录/a.flac", decodable: true, codec: "flac", rate: 44100, duration_ms: 1000 };
  h.override = (_, route) => {
    if (!route.startsWith("/library/browse?")) return undefined;
    const q = new URLSearchParams(route.split("?")[1]);
    if (!q.get("source_id")) return { category: "folders", page: 1, page_size: 24, offset: 0, total: 1, total_tracks: 12, items: [source] };
    if (q.get("directory") === "中文/子目录") return { category: "folders", page: 1, page_size: 24, offset: 0, total: 1, total_tracks: 4, items: [{ kind: "track", track }] };
    return { category: "folders", page: 1, page_size: 24, offset: 0, total: 1, total_tracks: 4, items: [folder] };
  };
  await h.run("refreshLibraryBrowser()");
  assert.equal(h.browse().length, 1);
  const root = h.browse()[0];
  assert.equal(root.get("category"), "folders");
  assert.equal(root.has("source_id"), false);
  assert.equal(h.header().includes('data-change="lb-recursive"'), false, "the recursive switch belongs to an opened source");
  assert.ok(h.body().includes('data-act="lb-open" data-index="0"'));

  await h.run("ACT['lb-open']({index:0})");
  const first = h.browse().at(-1);
  assert.equal(first.get("category"), "folders");
  assert.equal(first.get("source_id"), "mnt-1");
  assert.equal(first.get("directory"), "");
  assert.equal(first.get("recursive"), "false");
  assert.equal(first.has("mount_id"), false, "the browse handler only reads source_id");
  assert.equal(h.run("lbState().frames.length"), 2);
  assert.ok(h.header().includes('data-index="0">文件目录</button>'));
  assert.ok(h.header().includes('<span class="btn ghost xs current" aria-current="page">音乐</span>'));
  assert.ok(h.header().includes('data-change="lb-recursive"'), "opening a source reveals the subfolder search switch");
  assert.ok(!h.header().includes("lb-recursive\" checked"), "subfolder search starts off");

  await h.run("ACT['lb-open']({index:0})");
  const second = h.browse().at(-1);
  assert.equal(second.get("source_id"), "mnt-1");
  assert.equal(second.get("directory"), "中文/子目录");
  assert.equal(second.get("recursive"), "false");
  assert.equal(h.run("lbState().frames.length"), 3);
  assert.ok(h.header().includes('<span class="btn ghost xs current" aria-current="page">子目录</span>'), "the current crumb is an aria-current title, not a disabled button");
  assert.ok(h.header().includes('data-index="1">音乐</button>'), "the source crumb stays clickable");
  assert.ok(h.body().includes("曲一"));
  assert.ok(h.body().includes("中文/子目录/a.flac"), "folder track rows keep the relative path column");

  await h.run("CHG['lb-recursive']({checked:true})");
  const recursive = h.browse().at(-1);
  assert.equal(recursive.get("recursive"), "true");
  assert.equal(recursive.get("directory"), "中文/子目录");
  assert.equal(h.run("lbFrame().query.page"), 1);
  assert.equal(h.run("lbFrame().query.offset"), 0);
  assert.ok(h.header().includes('data-change="lb-recursive" checked'), "the switch reflects the active query");

  await h.run("ACT['lb-back']({index:1})");
  assert.equal(h.run("lbState().frames.length"), 2);
  const parent = h.browse().at(-1);
  assert.equal(parent.get("source_id"), "mnt-1");
  assert.equal(parent.get("directory"), "");
  assert.equal(parent.get("recursive"), "false", "returning to the source restores its own query");

  await h.run("ACT['lb-back']({index:0})");
  assert.equal(h.run("lbState().frames.length"), 1);
  assert.equal(h.browse().at(-1).has("source_id"), false, "the root crumb returns to the source list");
});

test("folder queries never fall back to mount_id", () => {
  const h = harness();
  assert.equal(h.run("lbItemQuery({kind:'source',source_id:'mnt-1',directory:''}).source_id"), "mnt-1");
  assert.equal(h.run("lbItemQuery({kind:'folder',source_id:'mnt-1',directory:'中文/子目录'}).directory"), "中文/子目录");
  assert.equal(h.run("lbItemQuery({kind:'folder',source_id:'mnt-1',directory:'A'}).recursive"), false);
  assert.equal(h.run("lbItemQuery({kind:'source',source_id:'mnt-1',mount_id:'legacy',directory:''}).source_id"), "mnt-1");
  assert.equal(h.run("'mount_id' in lbItemQuery({kind:'source',source_id:'',directory:''})"), false);
});

test("album 打开文件夹 drills the source and every directory segment", async () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[{id:'mnt-1',share:'音乐库'}];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[{id:'t1',title:'曲一',source_id:'mnt-1',rel_path:'中文/子目录/01.flac'},{id:'t2',title:'曲二',source_id:'mnt-1',rel_path:'中文/子目录/02.flac'}];`);
  await h.run("ACT['album-open-folder']()");
  assert.equal(h.run("S.libTab"), "folders");
  assert.equal(h.run("albumPageActive()"), false);
  assert.equal(h.run("ALB.tracks.length"), 0);
  assert.equal(h.run("LB.sel.size"), 0);
  const q = h.browse().at(-1);
  assert.equal(q.get("category"), "folders");
  assert.equal(q.get("source_id"), "mnt-1");
  assert.equal(q.get("directory"), "中文/子目录");
  assert.equal(q.get("recursive"), "false");
  assert.equal(q.get("field"), "path");
  assert.equal(q.get("sort"), "name");
  assert.equal(q.has("mount_id"), false);
  assert.equal(h.calls.some(c => c.route === "/mounts"), false, "a known source never asks for the source list");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(lbState().frames.map(f=>f.label))")), ["文件目录", "音乐库", "中文", "子目录"]);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(lbState().frames.map(f=>f.query.directory||''))")), ["", "", "中文", "中文/子目录"]);
  assert.equal(h.run("lbState().frames.every((f,i)=>i===0 ? !f.query.source_id : f.query.source_id==='mnt-1' && f.query.recursive===false)"), true);
  assert.ok(h.header().includes('data-index="0">文件目录</button>'));
  assert.ok(h.header().includes('data-index="1">音乐库</button>'));
  assert.ok(h.header().includes('data-index="2">中文</button>'));
  assert.ok(h.header().includes('<span class="btn ghost xs current" aria-current="page">子目录</span>'));

  await h.run("ACT['lb-back']({index:1})");
  assert.equal(h.run("lbState().frames.length"), 2);
  const parent = h.browse().at(-1);
  assert.equal(parent.get("source_id"), "mnt-1");
  assert.equal(parent.get("directory"), "");
  assert.equal(parent.get("recursive"), "false");
});

test("the source label comes from /mounts when the console has not listed sources", async () => {
  const h = harness();
  const reply = deferred();
  h.override = (_, route) => route === "/mounts" ? reply.promise : undefined;
  const seed = `I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[{id:'t1',title:'曲一',source_id:'mnt-1',rel_path:'专辑/01.flac'}];`;
  h.run(seed);
  await h.run("ACT['album-open-folder']()");
  assert.equal(h.run("lbState().frames[1].label"), "mnt-1", "the id stands in until the lookup resolves");
  assert.ok(h.header().includes('data-index="1">mnt-1</button>'));
  assert.equal(h.calls.filter(c => c.route === "/mounts").length, 1);
  reply.resolve([{ id: "mnt-1", share: "NAS 音乐" }]);
  await tick();
  assert.equal(h.run("S.mounts.length"), 1);
  assert.equal(h.run("lbState().frames[1].label"), "NAS 音乐");
  assert.ok(h.header().includes('data-index="1">NAS 音乐</button>'));

  h.run(seed);
  await h.run("ACT['album-open-folder']()");
  await tick();
  assert.equal(h.calls.filter(c => c.route === "/mounts").length, 1, "the source list is read once");
  assert.equal(h.run("lbState().frames[1].label"), "NAS 音乐");
});

test("a read-only console keeps the id label without retrying /mounts", async () => {
  const h = harness();
  let attempts = 0;
  h.override = (_, route) => { if (route === "/mounts") { attempts++; throw new Error("forbidden"); } return undefined; };
  const seed = `I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[{id:'t1',title:'曲一',source_id:'mnt-1',rel_path:'专辑/01.flac'}];`;
  h.run(seed);
  await h.run("ACT['album-open-folder']()");
  await tick();
  assert.equal(attempts, 1);
  assert.equal(h.run("lbState().frames[1].label"), "mnt-1");
  assert.ok(h.header().includes('data-index="1">mnt-1</button>'));
  const q = h.browse().at(-1);
  assert.equal(q.get("source_id"), "mnt-1");
  assert.equal(q.get("directory"), "专辑");

  h.run(seed);
  await h.run("ACT['album-open-folder']()");
  await tick();
  assert.equal(attempts, 1, "a refused lookup is not repeated on every jump");
});

test("an album without folder info explains why and stays on the album page", () => {
  const h = harness();
  h.run(`S.view='library'; S.libTab='albums'; ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true; ALB.tracks=[{id:'t1',title:'曲一'}];`);
  h.run("ACT['album-open-folder']()");
  assert.equal(h.run("S.libTab"), "albums");
  assert.equal(h.run("albumPageActive()"), true);
  assert.equal(h.calls.length, 0, "no source or browse request is made");
  assert.deepEqual(h.messages.at(-1), [h.run("lbT('libFolderUnavailable')"), "warn"]);
  assert.notEqual(h.messages.at(-1)[0], h.run("appT('m172')"), "not the playback-device loading notice");
  for (const [locale, text] of [["zh-CN", "无法定位该专辑所在的文件夹"], ["zh-TW", "無法定位該專輯所在的資料夾"], ["en", "Cannot locate the folder for this album"]]) {
    h.run(`I18n.setPreference('${locale}')`);
    h.messages.length = 0;
    h.run("ACT['album-open-folder']()");
    assert.equal(h.messages.at(-1)[0], text, locale);
  }
});

test("a multi-disc album opens the folder shared by its tracks", async () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[{id:'mnt-1',share:'音乐库'}];
    ALB.artist='艺人'; ALB.album='双碟'; ALB.loaded=true;
    ALB.tracks=[
      {id:'t1',title:'A',decodable:true,source_id:'mnt-1',rel_path:'精选/双碟/Disc 1/01.flac'},
      {id:'t2',title:'B',decodable:true,source_id:'mnt-1',rel_path:'精选/双碟/Disc 2/01.flac'},
      {id:'t3',title:'C',decodable:true,source_id:'mnt-2',rel_path:'别处/01.flac'}
    ];`);
  assert.equal(h.run("albumPageFolder(ALB.tracks).sourceID"), "mnt-1");
  assert.equal(h.run("albumPageFolder(ALB.tracks).directory"), "精选/双碟");
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  assert.ok(h.body().includes('data-act="album-open-folder" title="精选/双碟"'), "the button tooltip names the shared folder");
  await h.run("ACT['album-open-folder']()");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(lbState().frames.map(f=>f.label))")), ["文件目录", "音乐库", "精选", "双碟"]);
  const q = h.browse().at(-1);
  assert.equal(q.get("source_id"), "mnt-1");
  assert.equal(q.get("directory"), "精选/双碟");
});

test("a cloud album 打开文件夹 opens the shared folder through the live endpoint", async () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[{id:'mnt-b',share:'百度音乐',kind:'baidu'}];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[
      {id:'t1',title:'A',decodable:true,source_id:'mnt-b',rel_path:'MUSIC/专辑/Disc 1/01.flac'},
      {id:'t2',title:'B',decodable:true,source_id:'mnt-b',rel_path:'MUSIC/专辑/Disc 2/02.flac'}
    ];`);
  h.override = (_, route) => {
    if (!route.startsWith("/library/browse/live?")) return undefined;
    const q = new URLSearchParams(route.split("?")[1]);
    return { category: "folders", source_id: q.get("source_id"), directory: q.get("directory"), offset: 0, next_offset: 0, page_size: 24, total: -1, has_more: false, live: true, items: [] };
  };
  await h.run("ACT['album-open-folder']()");
  assert.equal(h.calls.some(c => c.route === "/mounts"), false, "a known cloud source needs no mount lookup");
  assert.equal(h.calls.some(c => c.route.startsWith("/library/browse?")), false, "cloud folders never use the indexed browse");
  const live = h.calls.filter(c => c.route.startsWith("/library/browse/live?")).map(c => new URLSearchParams(c.route.split("?")[1]));
  assert.equal(live.length, 1);
  assert.equal(live[0].get("source_id"), "mnt-b");
  assert.equal(live[0].get("directory"), "MUSIC/专辑");
  assert.equal(live[0].get("offset"), "0");
  assert.equal(live[0].has("recursive"), false);
  const q = h.run("lbFrame().query");
  assert.equal(q.live, "1");
  assert.equal("page" in q, false);
  assert.equal("recursive" in q, false);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(lbState().frames.map(f=>f.label))")), ["文件目录", "百度音乐", "MUSIC", "专辑"]);
  assert.ok(h.header().includes('data-index="1">百度音乐</button>'));
  assert.doesNotMatch(h.header(), /lb-toolbar/);
  assert.match(h.header(), /实时目录/);
});

test("a cloud source discovered after the jump upgrades the folder chain to live", async () => {
  const h = harness();
  const reply = deferred();
  h.override = (_, route) => {
    if (route === "/mounts") return reply.promise;
    if (route.startsWith("/library/browse/live?")) {
      const q = new URLSearchParams(route.split("?")[1]);
      return { category: "folders", source_id: q.get("source_id"), directory: q.get("directory"), offset: 0, next_offset: 0, page_size: 24, total: -1, has_more: false, live: true, items: [] };
    }
    if (route.startsWith("/library/browse?")) return { category: "folders", page: 1, page_size: 24, offset: 0, total: 0, total_tracks: 0, items: [] };
    return undefined;
  };
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[{id:'t1',title:'A',decodable:true,source_id:'mnt-w',rel_path:'Music/Album/01.flac'}];`);
  await h.run("ACT['album-open-folder']()");
  assert.equal(h.calls.filter(c => c.route === "/mounts").length, 1);
  assert.equal(h.run("lbFrame().query.live"), undefined, "the unknown source starts on the indexed frame");
  assert.equal(h.run("lbState().frames[1].label"), "mnt-w");
  reply.resolve([{ id: "mnt-w", share: "网盘音乐", kind: "webdav" }]);
  await tick();
  await tick();
  assert.equal(h.run("lbFrame().query.live"), "1");
  assert.equal(h.run("lbFrame().query.offset"), 0);
  assert.equal(h.run("lbState().frames[1].label"), "网盘音乐");
  const live = h.calls.filter(c => c.route.startsWith("/library/browse/live?")).map(c => new URLSearchParams(c.route.split("?")[1]));
  assert.equal(live.length, 1);
  assert.equal(live[0].get("source_id"), "mnt-w");
  assert.equal(live[0].get("directory"), "Music/Album");
  assert.equal(live[0].get("offset"), "0");
  assert.ok(h.header().includes('data-index="1">网盘音乐</button>'));
  assert.doesNotMatch(h.header(), /lb-toolbar/);
});

test("the breadcrumb title wraps inside the panel instead of pushing it out", () => {
  const css = fs.readFileSync(path.join(__dirname, "assets/library-browser.css"), "utf8");
  assert.match(css, /h1\.lb-title-crumbs \.btn \{[^}]*white-space:normal[^}]*overflow-wrap:anywhere/, "the current breadcrumb segment must wrap rather than overflow");
  assert.match(css, /h1\.lb-title-crumbs > nav > span \{ flex:0 0 auto; \}/, "separators keep their own width so chips wrap cleanly");
});

test("a Baidu album inside the picked folder opens that folder, not the account path", async () => {
  const h = harness();
  const root = 'apps/HibyMusic/MUSIC/★★母带 【7T-7.5万】★★';
  const sub = '母带3 640G/24bit Reggae/Rapture';
  h.run("I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums';"
    + " S.mounts=[{id:'mnt-p',share:'母带库',kind:'baidu',remote_path:'" + root + "'}];"
    + " ALB.artist='Anita Baker'; ALB.album='Rapture'; ALB.loaded=true;"
    + " ALB.tracks=[{id:'p1',title:'A',decodable:true,source_id:'mnt-p',rel_path:'" + root + "/" + sub + "/01.flac'},"
    + "{id:'p2',title:'B',decodable:true,source_id:'mnt-p',rel_path:'" + root + "/" + sub + "/02.flac'}];");
  h.override = (_, route) => {
    if (!route.startsWith('/library/browse/live?')) return undefined;
    const q = new URLSearchParams(route.split('?')[1]);
    return { category: 'folders', source_id: q.get('source_id'), directory: q.get('directory'), offset: 0, next_offset: 0, page_size: 24, total: -1, has_more: false, live: true, items: [] };
  };
  const folder = JSON.parse(h.run('JSON.stringify(albumPageFolder(ALB.tracks))'));
  assert.equal(folder.directory, sub, 'the account root is stripped from the album folder');
  await h.run("ACT['album-open-folder']()");
  const live = h.calls.filter(c => c.route.startsWith('/library/browse/live?')).map(c => new URLSearchParams(c.route.split('?')[1]));
  assert.equal(live.length, 1);
  assert.equal(live[0].get('directory'), sub, 'the live listing asks for the album folder itself');
  assert.deepEqual(JSON.parse(h.run('JSON.stringify(lbState().frames.map(f=>f.label))')), ['文件目录', '母带库', '母带3 640G', '24bit Reggae', 'Rapture'], 'the breadcrumb names the album folder under the source without repeating the account path');
});

test("the back key closes a layer above the album jump first", async () => {
  const h = harness();
  h.run(`I18n.setPreference('zh-CN'); S.view='library'; S.libTab='albums'; S.mounts=[{id:'mnt-1',share:'音乐库'}];
    ALB.artist='艺人'; ALB.album='专辑'; ALB.loaded=true;
    ALB.tracks=[{id:'t1',title:'曲一',source_id:'mnt-1',rel_path:'中文/01.flac'}];`);
  await h.run("ACT['album-open-folder']()");
  h.run('openModal("标题","内容")');
  assert.equal(h.layers(), "page,modal");
  h.history.go(-1);
  h.popstate();
  assert.equal(h.layers(), "page", "one back closes the modal, never the page underneath");
  assert.equal(h.elements.get("#modal-root").innerHTML, "");
  assert.equal(h.run("albumPageActive()"), false, "the album page stays put until its own turn");
  h.history.go(-1);
  h.popstate();
  assert.equal(h.layers(), "");
  assert.equal(h.run("albumPageActive()"), true, "the second back hands the region to the album");
  assert.equal(h.run("S.libTab"), "albums");
});

test("browsing folders without an album stacks nothing", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN'); S.view='library'; S.libTab='folders';");
  await h.run("refreshLibraryBrowser()");
  await h.run("ACT['lb-back']({index:0})");
  assert.equal(h.layers(), "", "plain drilling is what the breadcrumb is for");
  assert.equal(h.run("navPageAlbum()"), null);
  assert.equal(h.header().includes("lb-back-album"), false, "no stray return row on an unrelated folder screen");
});

test("a deep drill path collapses to head, ellipsis and tail, and expands back in place", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN'); S.view='library'; S.libTab='folders';");
  await h.run("refreshLibraryBrowser()");
  // 源 → 四层目录：frames 共 6 段（页签根 + 源 + 4 级目录），超过折叠阈值 4。
  h.run(`const st = lbState(); st.frames = st.frames.concat([
    { label: "古典", query: { category: "folders", directory: "古典" } },
    { label: "贝多芬", query: { category: "folders", directory: "古典/贝多芬" } },
    { label: "奏鸣曲全集", query: { category: "folders", directory: "古典/贝多芬/奏鸣曲全集" } },
    { label: "Disc 1", query: { category: "folders", directory: "古典/贝多芬/奏鸣曲全集/Disc 1" } },
  ]); paintLibraryBrowserHeader();`);
  let head = h.header();
  assert.ok(head.includes('data-act="lb-crumbs-toggle" aria-expanded="false"'), "the middle of the path collapses to an ellipsis control");
  assert.ok(head.includes('aria-label="展开完整路径"'), "the ellipsis names itself for assistive tech");
  assert.ok(head.includes(">文件目录</button>") || head.includes('data-index="0"'), "the first segment (the view root) stays visible");
  assert.ok(!head.includes(">古典</button>"), "middle segments hide while collapsed");
  assert.ok(head.includes(">奏鸣曲全集</button>") && head.includes('aria-current="page">Disc 1</span>'), "the tail keeps the last parent and the aria-current title");
  // 就地展开：全部段落可见，控制项翻为收起态。
  await h.run("ACT['lb-crumbs-toggle']()");
  head = h.header();
  assert.ok(head.includes(">古典</button>") && head.includes(">贝多芬</button>"), "expanding reveals every segment");
  assert.ok(head.includes('data-act="lb-crumbs-toggle" aria-expanded="true"'), "the control flips to collapse semantics");
  // 收回后回退一层会把折叠位复位，深路径下一屏又是单行口径。
  await h.run("ACT['lb-crumbs-toggle']()");
  assert.ok(!h.header().includes(">古典</button>"), "collapsing hides the middle again");
  await h.run("ACT['lb-back']({index:4})");
  assert.equal(h.run("lbState().crumbsOpen"), false, "a path edit resets the expansion flag");
});
