"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const vm = require("node:vm");
function deferred() { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }
function harness() {
  const elements = new Map();
  const element = () => ({ innerHTML: "", textContent: "", value: "", dataset: {}, disabled: false, attrs: {}, classList: { toggle() {}, add() {}, remove() {} }, setAttribute(k, v) { this.attrs[k] = v; }, querySelectorAll: () => [] });
  for (const id of ["view", "pb-favorite", "pb-favorite-album", "pb-favorite-menu", "ov-greeting", "ov-favorites", "lb-header", "lb-body", "lb-pages", "lb-total", "global-search", "modal-root"]) elements.set("#" + id, element());
  const h = { elements, calls: [], messages: [], events: {}, pages: {}, states: {}, pushed: [], albumButtons: [], albumFavorites: [] };
  const context = {
    console, URL, URLSearchParams, AbortController,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    document: { querySelector: s => elements.get(s) || null, querySelectorAll: s => (s === '[data-act="album-fav"]' ? h.albumButtons : []), addEventListener: (name, cb) => { h.events[name] = cb; } },
    location: { protocol: "http:", host: "localhost" }, navigator: {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      if (route.startsWith("/favorites/state?")) return h.states[new URLSearchParams(route.split("?")[1]).get("track_id")] || { track: false, album: false, artist: "专辑艺术家", album_name: "专辑" };
      if (method !== "GET") return { saved: method === "PUT" };
      if (route === "/favorites/albums") return { items: h.albumFavorites };
      if (route.startsWith("/favorites?")) { const q = new URLSearchParams(route.split("?")[1]); return h.pages[q.get("kind")] || { items: [], total: 0, page: Number(q.get("page")), page_size: Number(q.get("page_size")) }; }
      throw new Error("Unexpected route " + route);
    },
    __toast: (...args) => h.messages.push(args), __push: value => h.pushed.push(value)
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "library-browser.js", "favorites.js", "control-player.js"]) vm.runInContext(assetSource(name), context);
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast; openPushPicker=__push; const XP={profile:{display_name:'小林'}};", context);
  h.run = source => vm.runInContext(source, context);
  return h;
}
function item(id, kind = "track") { return { kind, track_id: id, title: "歌曲 " + id, artist: "艺术家", album: "专辑", missing: false, decodable: true, track_count: 1 }; }

test("translations never rewrite or interpret music metadata", () => {
  const h = harness();
  const row = { kind: "track", track_id: "a", title: "管理员", artist: "音乐随心而动", album: "<img src=x onerror=alert(1)>", missing: false, decodable: true };
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    const html = h.run(`favoriteRow(${JSON.stringify(row)}, 0, 'library')`);
    assert.match(html, /管理员/);
    assert.match(html, /音乐随心而动/);
    assert.doesNotMatch(html, /<img src=x/);
    assert.match(html, /&lt;img/);
    assert.doesNotMatch(html, /features\.\w+/);
  }
});

test("album favorites localize various artists while track favorites keep performer metadata", () => {
  const h = harness();
  const album = { kind: "album", album: "合辑", artist: "Various Artists", track_count: 2, missing: false, decodable: true };
  h.run("I18n.setPreference('zh-CN')");
  const albumZh = h.run(`favoriteRow(${JSON.stringify(album)}, 0, 'library')`);
  assert.match(albumZh, /群星/);
  assert.doesNotMatch(albumZh, /Various Artists/);
  const trackZh = h.run("favoriteRow({kind:'track',track_id:'a',title:'曲目',artist:'Various Artists',album:'合辑',missing:false,decodable:true},0,'library')");
  assert.match(trackZh, /Various Artists/);
  assert.doesNotMatch(trackZh, /群星/);
  h.run("I18n.setPreference('en')");
  assert.match(h.run(`favoriteRow(${JSON.stringify(album)}, 0, 'library')`), /Various Artists/);
});

test("player has a distinct heart", () => {
  const h = harness(), html = h.run("playerBarShell()");
  assert.match(html, /id="pb-favorite"/);
  assert.doesNotMatch(html, /pb-favorite-menu/);
  assert.equal(h.run("new Set(NAV.map(n=>n.icon)).size===NAV.length"), true);
  assert.equal(h.run("NAV.at(-1).id"), "settings");
});
test("heart displays server state without writing or needing a cached catalog", async () => {
  const h = harness(); h.states.a = { track: true, album: false, artist: "专辑艺术家", album_name: "专辑" };
  h.run("FV.current='a'"); await h.run("refreshPlayerFavorite('a')");
  assert.equal(h.elements.get("#pb-favorite").attrs["aria-pressed"], "true");
  assert.equal(h.elements.get("#pb-favorite").disabled, false);
  assert.equal(h.elements.get("#pb-favorite-album").dataset.saved, "false");
  assert.ok(h.calls.every(c => c.method === "GET"));
});
test("click snapshots the original track even after playback changes", async () => {
  const h = harness(), pending = deferred();
  h.override = (method) => method === "PUT" ? pending.promise : undefined;
  const work = h.run("ACT['favorite-current']({id:'original',saved:'false'})");
  h.run("PB.deviceKey='b::hw:1'; FV.current='next-track'");
  pending.resolve({ saved: true }); await work;
  assert.deepEqual(h.calls.filter(c => c.method === "PUT").map(c => c.body.track_id), ["original"]);
  assert.equal(h.run("FV.current"), "next-track");
});
test("rapid duplicate clicks are coalesced and track favorites never like the album", async () => {
  const h = harness(), pending = deferred();
  h.override = method => method === "PUT" ? pending.promise : undefined;
  const first = h.run("ACT['favorite-current']({id:'a',saved:'false'})");
  await h.run("ACT['favorite-current']({id:'a',saved:'false'})");
  assert.equal(h.calls.filter(c => c.method === "PUT").length, 1);
  assert.equal(h.calls.find(c => c.method === "PUT").body.kind, "track");
  pending.resolve({ saved: true }); await first;
});
test("failed write never toggles the heart or claims success", async () => {
  const h = harness();
  h.run("FV.current='a'; FV.state={track:false,album:false,artist:'',album_name:''}; FV.stateAt=Date.now()");
  h.override = method => { if (method === "PUT") throw new Error("not saved"); };
  await h.run("ACT['favorite-current']({id:'a',saved:'false'})");
  assert.equal(h.elements.get("#pb-favorite").attrs["aria-pressed"], "false");
  assert.ok(h.messages.some(m => m[1] === "err"));
  assert.ok(h.messages.every(m => m[1] !== "ok"));
});
test("late state from a previous track cannot overwrite the current track", async () => {
  const h = harness(), pending = deferred();
  h.override = (_, route) => route.includes("track_id=old") ? pending.promise : undefined;
  h.run("FV.current='old'"); const old = h.run("refreshPlayerFavorite('old')");
  h.run("FV.current='new'"); await h.run("refreshPlayerFavorite('new')");
  pending.resolve({ track: true, album: true, artist: "old", album_name: "old" }); await old;
  assert.equal(h.run("FV.state.artist"), "专辑艺术家");
  assert.equal(h.elements.get("#pb-favorite").dataset.id, "new");
});
test("external or unavailable tracks stay disabled and titles are not guessed", async () => {
  const h = harness(); h.override = () => { const error = new Error("missing"); error.status = 404; throw error; };
  h.run("FV.current='unknown'"); await h.run("refreshPlayerFavorite('unknown')");
  assert.equal(h.elements.get("#pb-favorite").disabled, true);
  assert.match(h.elements.get("#pb-favorite").title, /不在曲库/);
  assert.ok(h.calls.every(c => c.method === "GET"));
});
test("removing a missing favorite uses its stored identity without resolving the file", async () => {
  const h = harness();
  h.run("S.view='library'; S.libTab='favorites'; FV.page={items:[{kind:'track',track_id:'gone',title:'旧曲目',missing:true}]}; refreshLibraryBrowser=async()=>{}");
  await h.run("ACT['favorite-remove']({scope:'library',index:'0'})");
  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].method, 'DELETE'); assert.equal(h.calls[0].body.track_id, 'gone');
});

test("album heart action uses effective album identity and never creates track favorites", async () => {
  const h = harness(); await h.run("ACT['album-fav']({artist:'合辑艺术家',album:'合辑',saved:'false'})");
  const body = h.calls.find(c => c.method === "PUT").body;
  assert.equal(body.kind, "album"); assert.equal(body.artist, "合辑艺术家"); assert.equal(body.album, "合辑");
  assert.equal(body.track_id, undefined);
});
test("missing favorites retain escaped metadata and cannot be played", async () => {
  const h = harness();
  const html = h.run("favoriteRow({kind:'track',track_id:'a',title:'<script>bad</script>',artist:'<b>',album:'x',missing:true,decodable:false},0,'library')");
  assert.match(html, /&lt;script&gt;/); assert.doesNotMatch(html, /<script>/); assert.match(html, /文件不可用/); assert.match(html, /favorite-play[^>]*disabled/);
  await h.run("playFavorite({kind:'track',track_id:'a',missing:true,decodable:false})"); assert.equal(h.calls.length, 0);
});
test("personalized greeting uses text, never HTML", () => {
  const h = harness(); h.run("XP.profile.display_name='<img src=x>'; paintFavoritePreview()");
  assert.match(h.elements.get("#ov-greeting").textContent, /<img src=x>/);
  assert.match(h.elements.get("#ov-favorites").innerHTML, /&lt;img src=x&gt;/);
  assert.doesNotMatch(h.elements.get("#ov-favorites").innerHTML, /<img src=x>/);
});
test("favorites are a library tab with paged server reads and no removed history entry", async () => {
  const h = harness(); h.pages.track = { items: [item("a")], total: 49, page: 2, page_size: 24 };
  h.run("S.view='library'; S.libTab='favorites'; lbFrame().query.page=2"); await h.run("refreshLibraryBrowser()");
  assert.match(h.elements.get("#lb-body").innerHTML, /id="fav-search"/);
  assert.match(h.elements.get("#lb-body").innerHTML, /data-act="favorite-library-kind"/);
  assert.doesNotMatch(h.elements.get("#lb-header").innerHTML, /最近播放/);
  assert.match(h.elements.get("#lb-pages").innerHTML, /第 2 \/ 3 页/);
  assert.ok(h.calls.some(c => c.route.includes("page=2")));
});
test("empty final page redirects to the last populated page", async () => {
  const h = harness(); h.run("S.view='library'; S.libTab='favorites'; lbFrame().query.page=2");
  h.override = (_, route) => route.startsWith("/favorites?") ? { items: [], total: 0, page: route.includes("page=2") ? 2 : 1, page_size: 24 } : undefined;
  await h.run("refreshLibraryBrowser()");
  assert.equal(h.run("lbFrame().query.page"), 1); assert.equal(h.calls.length, 2);
});
test("late preview response cannot replace a different favorite type", async () => {
  const h = harness(), pending = deferred();
  h.override = (_, route) => route.includes("kind=track") ? pending.promise : undefined;
  const old = h.run("refreshFavoritePreview()");
  await h.run("ACT['favorite-preview-kind']({kind:'album'})");
  pending.resolve({ items: [item("old")], total: 1, page: 1, page_size: 6 }); await old;
  assert.equal(h.run("FV.preview.items.length"), 0);
  assert.equal(h.run("FV.previewKind"), "album");
});
test("navigation away and back discards a pending favorite playback picker", async () => {
  const h = harness(), pending = deferred();
  h.override = () => pending.promise;
  const work = h.run("playFavorite({kind:'track',track_id:'a',title:'A',missing:false,decodable:true})");
  h.run("cleanupOverview()");
  pending.resolve({id:'a',decodable:true}); await work;
  assert.equal(h.pushed.length, 0);
});

test("late paginated response cannot repaint a different library tab", async () => {
  const h = harness(), pending = deferred(); h.override = () => pending.promise;
  h.run("S.view='library'; S.libTab='favorites'"); const work = h.run("refreshLibraryBrowser()");
  h.run("S.libTab='albums'; LB.request++"); const before = h.elements.get("#lb-body").innerHTML;
  pending.resolve({ items: [item("old")], total: 1, page: 1, page_size: 24 }); await work;
  assert.equal(h.elements.get("#lb-body").innerHTML, before);
});

test("album cards keep the heart by the artist and drop playlist entry points", () => {
  const h = harness();
  const g = { artist: "艺术家", album: "专辑", tracks: [{ id: "t1", decodable: true }] };
  const home = h.run(`ovAlbumCard(${JSON.stringify(g)})`);
  const line = home.split('class="ov-album-artist-line"')[1].split("</div>")[0];
  assert.match(line, /fav-heart/);
  assert.doesNotMatch(home.split("ov-album-foot")[1], /fav-heart/);
  const foot = home.split('class="ov-album-foot"')[1].split("</div>")[0];
  assert.match(foot, /class="hint truncate"/);
  assert.match(foot, /data-act="album-push"/);
  assert.match(foot, /data-ak=/);
  const hist = h.run(`ovAlbumCard(null, {history:true, album:"专辑", artist:"艺术家", track_count:2})`);
  assert.match(hist, /fav-heart/);
  const unknown = h.run(`ovAlbumCard(${JSON.stringify({ artist: "", album: "专辑", tracks: [{ id: "t1", decodable: true }] })})`);
  assert.match(unknown, /fav-heart/);
  const card = h.run(`lbAlbumCard({kind:"album", artist:"艺术家", album:"专辑", value:"专辑", year:2024, genre:"流行", track_count:2}, 0, "专辑")`);
  assert.doesNotMatch(card, /data-mode="playlist"/);
  assert.match(card, /fav-heart/);
  const cover = card.slice(card.indexOf('class="lb-album-cover"'), card.indexOf('<strong class="truncate">'));
  assert.match(cover, /class="al-cnt mono">2 首<\/span>/);
  assert.match(cover, /class="cover lb-art"/);
  const metaRow = card.split('class="lb-album-meta-row"')[1].split("</div></div>")[0];
  assert.match(metaRow, /2024 · 流行/);
  assert.match(metaRow, /data-mode="play"/);
  assert.equal(card.split('class="lb-album-meta-row"').length, 2);
  assert.doesNotMatch(card.split("</button></div></article>")[0].split('class="lb-album-meta-row"')[0], /data-mode="play"/);
  const playBtn = card.match(/<button[^>]*data-mode="play"[^>]*>([\s\S]*?)<\/button>/)[1];
  assert.match(playBtn, /^<svg/);
  assert.doesNotMatch(playBtn, /推送/);
  assert.equal(h.run(`["album-page-pl","track-pl"].every(k=>!ACT[k])`), true);
  assert.equal(h.run(`typeof ACT["album-sel-pl"]`), "function");
});

// The album page is a track table, so its selection bar owns the playlist action; the album cards
// above stay free of it. Unplayable rows keep no checkbox on purpose — they cannot be silently
// counted into a batch, and their badge says why.
test("the album selection bar reuses the shared playlist picker", async () => {
  const h = harness();
  h.override = (_, route) => route.startsWith("/library/related?") ? { items: [] } : undefined;
  h.run("I18n.setPreference('zh-CN')");
  h.run(`ALB.loaded = true; ALB.error = null; ALB.artist = "艺术家"; ALB.album = "专辑"; ALB.tracks = [
    { id: "t1", title: "曲一", decodable: true }, { id: "t2", title: "曲二", decodable: true }, { id: "t3", title: "曲三", decodable: false }]; ALB.sel = new Set(["t1", "t2"])`);
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  let html = h.elements.get("#lb-body").innerHTML;
  assert.match(html, /data-act="album-sel-pl"[^>]*>加列表</);
  assert.match(html, /data-act="album-sel-invert"/);
  assert.match(html, /lb-check-space/);
  h.run(`ACT["album-sel-invert"]()`);
  assert.equal(h.run("[...ALB.sel].join(',')"), "");
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  html = h.elements.get("#lb-body").innerHTML;
  assert.match(html, /data-act="album-sel-pl" disabled/);
  h.run(`ACT["album-sel-invert"]()`);
  assert.equal(h.run("[...ALB.sel].join(',')"), "t1,t2");
  h.run(`ALB.sel = new Set(["t2"])`);
  await h.run(`ACT["album-sel-pl"]()`);
  assert.equal(h.run("PLPICK.ids.join(',')"), "t2");
  assert.equal(h.calls.filter(c => c.method === "GET" && c.route === "/playlists").length, 1);
});

test("album browsing hides playlist entry points but tracks keep them", () => {
  const h = harness();
  h.run(`lbFrame().query.category='albums'; LB.sel.add('x')`);
  assert.doesNotMatch(h.run("lbBulkBar()"), /lb-bulk-playlist/);
  h.run(`lbFrame().query.category='tracks'`);
  assert.match(h.run("lbBulkBar()"), /lb-bulk-playlist/);
});

function browseTrack(id, number = 1) {
  return { id, title: "曲目 " + id, artist: "专辑艺术家", album: "专辑", decodable: true, disc_number: 1, track_number: number, duration_ms: 1000 };
}

test("the library track list and the album page build rows from one component", () => {
  const h = harness();
  h.override = (_, route) => route.startsWith("/library/related?") ? { items: [] } : undefined;
  h.run("I18n.setPreference('zh-CN')");
  const good = { id: "t1", title: "曲一", decodable: true, codec: "flac", rate: 88200, bits: 24, mqa: true, duration_ms: 61000, track_number: 7 };
  const gone = { id: "t2", title: "曲二", decodable: false, codec: "dsd", duration_ms: 0, track_number: 0 };
  const lib = h.run(`lbTrackRow({track: ${JSON.stringify(good)}}, 2)`);
  const libGone = h.run(`lbTrackRow({track: ${JSON.stringify(gone)}}, 3)`);
  assert.match(lib, /^<div class="q-row">/);
  assert.match(lib, /<span class="q-idx mono">3<\/span>/);
  assert.match(lib, /<span class="q-sub txt-faint">flac · 88\.2 kHz · 01:01<\/span>/);
  assert.doesNotMatch(lib, /24 bit/);
  assert.equal((lib.match(/<button/g) || []).length, 2);
  assert.match(libGone, /^<div class="q-row is-missing">/);
  assert.match(libGone, /class="lb-check-space"/);
  h.run(`ALB.artist='艺术家'; ALB.album='专辑'; ALB.loaded=true; ALB.error=null; ALB.sel.clear(); ALB.tracks=${JSON.stringify([good, gone])};`);
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  const html = h.elements.get("#lb-body").innerHTML;
  assert.doesNotMatch(html, /album-track-head|class="at-|class="album-track/);
  const rows = html.split(/(?=<div class="q-row)/).filter(part => part.startsWith('<div class="q-row'));
  assert.equal(rows.length, 2);
  assert.match(rows[0], /^<div class="q-row" data-act="album-track-play" data-id="t1">/);
  assert.match(rows[0], /<span class="q-idx mono">7<\/span>/);
  assert.match(rows[0], /<span class="q-sub txt-faint">flac · 88\.2 kHz · 01:01<\/span>/);
  // 曲库行有两个操作（加入播放列表 + 推送播放），专辑行必须同源，不能再少一个入口。
  assert.equal((rows[0].match(/<button/g) || []).length, (lib.match(/<button/g) || []).length, "专辑行与曲库行的操作数一致");
  assert.match(rows[0], /data-act="album-track-pl"/, "专辑行要有加入播放列表");
  assert.match(rows[0], /data-act="track-play"/, "专辑行要保留推送播放");
  assert.match(rows[1], /^<div class="q-row is-missing" data-act="album-track-play" data-id="t2">/);
  assert.match(rows[1], /class="badge warn"> · 仅识别</);
  const acts = rows[1].split("<button").slice(1);
  assert.ok(acts[0].includes('data-act="album-track-pl"') && !acts[0].includes("disabled"), "不可解码的曲目仍可加入播放列表");
  assert.ok(acts[1].includes('data-act="track-play"') && acts[1].includes("disabled"), "不可解码的曲目不能推送");
});

test("风格、年份、作曲家与目录列表并入同一行骨架", () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  const track = { id: "t1", title: "曲一", artist: "艺人", album: "专辑", decodable: true, codec: "flac", rate: 44100, duration_ms: 61000, rel_path: "Classical/Album/01.flac" };
  h.run("S.view='library'; S.libTab='tracks'");
  const wide = h.run(`lbItem({kind:"track", track: ${JSON.stringify(track)}}, 0)`);
  assert.match(wide, /^<div class="q-row">/, "曲目行走共享骨架");
  assert.match(wide, /<span class="q-extra txt-faint truncate"[^>]*>专辑 · 艺人<\/span>/, "宽屏第三列给出专辑与艺人");
  assert.equal((wide.match(/class="btn-label"/g) || []).length, 2, "窄屏收起的是文字，图标必须留在原处");
  h.run("S.libTab='folders'");
  const path = h.run(`lbItem({kind:"track", track: ${JSON.stringify({ ...track, rel_path: 'x" onmouseover=alert(1)' })}}, 0)`);
  assert.match(path, /class="q-extra txt-faint truncate"/, "目录列表的第三列是文件路径");
  assert.doesNotMatch(path, /x" onmouseover/, "路径写入属性前需转义");
  h.run("S.libTab='genres'");
  for (const [kind, item] of [
    ["genre", { kind: "genre", value: "摇滚", name: "摇滚", track_count: 12, album_count: 5 }],
    ["year", { kind: "year", value: "1998", year: 1998, track_count: 40, album_count: 18 }],
    ["composer", { kind: "composer", value: "巴赫", name: "巴赫", track_count: 7, album_count: 2 }],
    ["folder", { kind: "folder", name: "Classical", directory: "Classical", track_count: 9 }]
  ]) {
    const row = h.run(`lbItem(${JSON.stringify(item)}, 2)`);
    assert.match(row, /^<div class="q-row lb-entity">/, kind);
    assert.match(row, /<span class="lb-check-space"><\/span>/, kind + " 与曲目行对齐");
    assert.match(row, /data-act="lb-open" data-index="2"/, kind);
    assert.match(row, /<span class="q-acts">/, kind);
    assert.doesNotMatch(row, /class="q-extra/, kind + " 没有第三列内容");
    assert.equal((row.match(/class="btn-label"/g) || []).length, 2, kind);
  }
  const gone = { kind: "track", track_id: "a", title: "旧曲目", artist: "艺人", album: "专辑", missing: true, decodable: false };
  const fav = h.run(`favoriteRow(${JSON.stringify(gone)}, 1, 'library')`);
  assert.match(fav, /^<div class="q-row fav-row">/, "收藏页并入同一骨架");
  assert.match(fav, /<span class="q-title truncate">/, fav);
  assert.match(fav, /badge warn/, "缺失标记改为与其他行一致的徽章");
});

test("album artist link leaves the detail page and opens every album by that artist", async () => {
  const h = harness();
  h.run("S.view='library'; S.libTab='albums'; ALB.artist='专辑艺术家'; ALB.album='当前专辑'; ALB.tracks=[{id:'old'}]; ALB.total=1;");
  h.override = (_, route) => {
    if (route.startsWith("/library/browse?")) return { items: [], total: 0, page: 1, page_size: 28 };
    throw new Error("Unexpected route " + route);
  };
  await h.run("ACT['album-artist-open']({name:'目标艺术家'})");
  assert.equal(h.run("albumPageActive()"), false);
  assert.equal(h.run("ALB.tracks.length"), 0);
  const request = h.calls.find(c => c.route.startsWith("/library/browse?"));
  const q = new URLSearchParams(request.route.split("?")[1]);
  assert.equal(q.get("category"), "albums");
  assert.equal(q.get("artist"), "目标艺术家");
  assert.equal(q.get("artist_mode"), "album");
});

test("related album click loads the target album across every page", async () => {
  const h = harness(), pages = [];
  const tracks = Array.from({ length: 401 }, (_, i) => browseTrack("t" + (i + 1), i + 1));
  h.run("S.view='library'; S.libTab='albums'; ALB.artist='旧艺术家'; ALB.album='旧专辑';");
  h.override = (_, route) => {
    if (route.startsWith("/library/related?")) return { items: [] };
    if (!route.startsWith("/library/browse?")) throw new Error("Unexpected route " + route);
    const q = new URLSearchParams(route.split("?")[1]);
    assert.equal(q.get("artist"), "目标艺术家");
    assert.equal(q.get("album"), "目标专辑");
    const page = Number(q.get("page"));
    pages.push(page);
    const start = (page - 1) * 200;
    return { items: tracks.slice(start, start + 200).map(track => ({ kind: "track", track })), total: tracks.length, page, page_size: 200 };
  };
  await h.run("ACT['related-open']({artist:'目标艺术家',album:'目标专辑'})");
  assert.deepEqual(pages, [1, 2, 3]);
  assert.equal(h.run("ALB.artist"), "目标艺术家");
  assert.equal(h.run("ALB.album"), "目标专辑");
  assert.equal(h.run("ALB.total"), 401);
  assert.equal(h.run("ALB.tracks.length"), 401);
  assert.equal(h.run("new Set(ALB.tracks.map(t=>t.id)).size"), 401);
  assert.equal(h.run("ALB.tracks[0].id"), "t1");
  assert.equal(h.run("ALB.tracks.at(-1).id"), "t401");
  assert.equal(h.run("LB.busy"), false);
  assert.equal(h.elements.get("#lb-pages").innerHTML, "");
});

test("详情页的返回回到进入前的页面，而不是落回专辑网格", async () => {
  const h = harness();
  h.run("refreshLibraryBrowser=async()=>{}; setView=v=>{S.view=v};");
  h.run("S.view='library'; S.libTab='genres'; LB.states.genres={frames:[{label:'风格',query:{category:'genres',page:1}},{label:'摇滚',query:{category:'albums',genre:'摇滚',page:3,offset:48}}]}");
  await h.run("openAlbumPage('艺人','专辑')");
  assert.equal(h.run("albumPageActive()"), true);
  assert.equal(h.run("S.libTab"), "albums");
  await h.run("ACT['album-page-back']()");
  assert.equal(h.run("albumPageActive()"), false);
  assert.equal(h.run("S.libTab"), "genres", "返回要停进入前的分类，而不是专辑");
  assert.equal(h.run("lbState().frames.length"), 2, "下钻层级要原样恢复");
  assert.equal(h.run("lbFrame().query.genre"), "摇滚");

  h.run("S.libTab='years'; LB.states.years={frames:[{label:'年份',query:{category:'years',page:1,offset:9}}]}");
  await h.run("openAlbumPage('艺人A','专辑一')");
  await h.run("ACT['related-open']({artist:'艺人B',album:'专辑二'})");
  assert.equal(h.run("ALB.origin.libTab"), "years", "专辑跳相似专辑沿用最早的来源");
  await h.run("ACT['album-page-back']()");
  assert.equal(h.run("S.libTab"), "years");
  assert.equal(h.run("lbFrame().query.offset"), 9);

  h.run("S.view='overview'; S.libTab='albums'");
  await h.run("openAlbumPage('艺人','专辑')");
  assert.equal(h.run("S.view"), "library");
  await h.run("ACT['album-page-back']()");
  assert.equal(h.run("S.view"), "overview", "从首页进入的详情页返回首页");

  h.run("S.view='library'; S.libTab='tracks'; LB.states.tracks={frames:[{label:'曲目',query:{category:'tracks',page:2,offset:24}}]}");
  await h.run("openPlaylistPage('p1')");
  assert.equal(h.run("S.libTab"), "playlists");
  await h.run("ACT['pl-page-back']()");
  assert.equal(h.run("S.libTab"), "tracks");
  assert.equal(h.run("lbFrame().query.offset"), 24, "播放列表页同样保留来源页");

  h.run("S.libTab='albums'; ALB.album='未经打开的专辑'");
  await h.run("ACT['album-page-back']()");
  assert.equal(h.run("ALB.origin"), null);
  assert.equal(h.run("S.libTab"), "albums", "没有来源时仍留在专辑网格");
});

test("an empty album finishes loading and clears a previous error", async () => {
  const h = harness();
  h.run("S.view='library'; S.libTab='albums'; ALB.artist='艺术家'; ALB.album='空专辑'; ALB.tracks=[{id:'stale'}]; ALB.error='旧错误'; ALB.loaded=true;");
  h.override = (_, route) => {
    if (route.startsWith("/library/related?")) return { items: [] };
    return { items: [], total: 0, page: 1, page_size: 200 };
  };
  const work = h.run("albumPageLoad()");
  assert.equal(h.run("ALB.loaded"), false);
  assert.equal(h.run("ALB.error"), null);
  assert.equal(h.run("ALB.tracks.length"), 0);
  await work;
  assert.equal(h.run("ALB.loaded"), true);
  assert.equal(h.run("ALB.total"), 0);
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  assert.ok(h.elements.get("#lb-body").innerHTML.includes(h.run("appT('m128')")));
  assert.ok(!h.elements.get("#lb-body").innerHTML.includes(h.run("appT('m149')")));
});

test("a late album page cannot overwrite a newly opened album", async () => {
  const h = harness(), pending = deferred();
  h.run("S.view='library'; S.libTab='albums'; ALB.artist='艺术家 A'; ALB.album='专辑 A';");
  h.override = (_, route) => {
    if (route.startsWith("/library/related?")) return { items: [] };
    const q = new URLSearchParams(route.split("?")[1]);
    if (q.get("album") === "专辑 A") return pending.promise;
    return { items: [{ kind: "track", track: browseTrack("new") }], total: 1, page: 1, page_size: 200 };
  };
  const old = h.run("albumPageLoad()");
  h.run("ALB.artist='艺术家 B'; ALB.album='专辑 B'; ALB.tracks=[];");
  await h.run("albumPageLoad()");
  assert.equal(h.run("ALB.tracks.map(t=>t.id).join(',')"), "new");
  pending.resolve({ items: [{ kind: "track", track: browseTrack("old") }], total: 1, page: 1, page_size: 200 });
  await old;
  assert.equal(h.run("ALB.artist"), "艺术家 B");
  assert.equal(h.run("ALB.album"), "专辑 B");
  assert.equal(h.run("ALB.tracks.map(t=>t.id).join(',')"), "new");
});

function albumHeartButton(artist, album) {
  const classes = new Set();
  return {
    dataset: { artist, album }, attrs: {}, title: "",
    classList: { toggle(name, on) { if (on) classes.add(name); else classes.delete(name); }, contains: name => classes.has(name) },
    setAttribute(name, value) { this.attrs[name] = value; }
  };
}

test("library track rows show a read-only favorite mark from browse flags", () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  const track = { id: "t1", title: "曲一", decodable: true, codec: "flac" };
  const marked = h.run(`lbTrackRow(${JSON.stringify({ track, favorite: true })}, 0)`);
  assert.match(marked, /class="fav-mark fav-heart is-favorite" title="已收藏曲目" aria-label="已收藏曲目"/);
  assert.doesNotMatch(marked, /fav-mark[^>]*data-act/, "the track favorite mark is read-only");
  const plain = h.run(`lbTrackRow(${JSON.stringify({ track, favorite: false })}, 1)`);
  assert.doesNotMatch(plain, /fav-mark/);
});

test("album detail uses the stateful album heart and marks favorite track rows", () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  h.override = (_, route) => route.startsWith("/library/related?") ? { items: [] } : undefined;
  h.run(`FV.albumSet = new Set([favoriteAlbumPair('艺术家', '专辑')]);
    ALB.artist = '艺术家'; ALB.album = '专辑'; ALB.loaded = true; ALB.error = null;
    ALB.favorites = new Set(['t1']); ALB.tracks = [
      { id: 't1', title: '曲一', decodable: true, codec: 'flac', track_number: 1 },
      { id: 't2', title: '曲二', decodable: true, codec: 'flac', track_number: 2 }
    ];`);
  h.run("albumPageItems(document.querySelector('#lb-body'))");
  const html = h.elements.get("#lb-body").innerHTML;
  const heart = html.match(/<button[^>]*data-act="album-fav"[^>]*>/);
  assert.ok(heart, "the album header keeps a heart button");
  assert.match(heart[0], /data-saved="true"/);
  assert.match(heart[0], /is-favorite/);
  assert.match(heart[0], /aria-pressed="true"/);
  assert.match(heart[0], /取消收藏专辑/);
  assert.doesNotMatch(html, /data-act="favorite-album"/, "the old stateless text button is gone");
  const rows = html.split(/(?=<div class="q-row)/).filter(part => part.startsWith('<div class="q-row'));
  assert.match(rows[0], /class="fav-mark fav-heart is-favorite" title="已收藏曲目" aria-label="已收藏曲目"/);
  assert.doesNotMatch(rows[1], /fav-mark/);
  const drill = h.run("favoriteAlbumButton('艺术家', '专辑')");
  assert.match(drill, /data-act="album-fav"/);
  assert.match(drill, /is-favorite/);
  assert.match(drill, /取消收藏专辑/);
  h.run("FV.albumSet = new Set()");
  const unsaved = h.run("favoriteAlbumButton('未收藏', '专辑')");
  assert.match(unsaved, /data-act="album-fav"/);
  assert.doesNotMatch(unsaved, /is-favorite/);
  assert.match(unsaved, /data-saved="false"/);
});

test("album detail branch loads album favorites instead of skipping them", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  h.albumFavorites = [{ artist: "艺术家", album: "专辑" }];
  const button = albumHeartButton("艺术家", "专辑");
  h.albumButtons = [button];
  h.override = (_, route) => route.startsWith("/library/related?") ? { items: [] } : undefined;
  h.run(`S.view = 'library'; S.libTab = 'albums'; LB.request++; FV.albumSet = null;
    ALB.artist = '艺术家'; ALB.album = '专辑'; ALB.loaded = true; ALB.error = null;
    ALB.favorites = new Set(); ALB.tracks = [{ id: 't1', title: '曲一', decodable: true }];
    __ensured = 0; __pendingEnsure = null; __origEnsure = ensureAlbumFavorites;
    ensureAlbumFavorites = () => { __ensured++; __pendingEnsure = __origEnsure(); return __pendingEnsure; };`);
  h.run("paintLibraryBrowserItems()");
  assert.equal(h.run("__ensured"), 1, "the album page early branch must still ensure favorites");
  await h.run("__pendingEnsure");
  assert.equal(h.run("albumFavoriteState('艺术家', '专辑')"), true);
  assert.equal(button.dataset.saved, "true");
  assert.equal(button.classList.contains("is-favorite"), true);
  assert.equal(h.calls.some(c => c.route === "/favorites/albums"), true);
});

test("album page rows carry browse favorite flags", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  h.override = (_, route) => {
    if (route.startsWith("/library/related?")) return { items: [] };
    if (route.startsWith("/library/browse?")) return {
      items: [{ kind: "track", favorite: true, track: browseTrack("t1") }, { kind: "track", favorite: false, track: browseTrack("t2", 2) }],
      total: 2, page: 1, page_size: 200
    };
    return undefined;
  };
  h.run("S.view = 'library'; S.libTab = 'albums'; FV.albumSet = new Set(); ALB.artist = '艺术家'; ALB.album = '专辑';");
  await h.run("albumPageLoad()");
  assert.equal(h.run("ALB.favorites.has('t1')"), true);
  assert.equal(h.run("ALB.favorites.has('t2')"), false);
  const rows = h.elements.get("#lb-body").innerHTML.split(/(?=<div class="q-row)/).filter(part => part.startsWith('<div class="q-row'));
  assert.match(rows[0], /fav-mark fav-heart is-favorite/);
  assert.doesNotMatch(rows[1], /fav-mark/);
});

test("toggling an album heart keeps FV.albumSet and every rendered heart in sync", async () => {
  const h = harness();
  h.run("I18n.setPreference('zh-CN')");
  h.albumFavorites = [{ artist: "艺术家", album: "专辑" }];
  const detail = albumHeartButton("艺术家", "专辑");
  const card = albumHeartButton("艺术家", "专辑");
  const other = albumHeartButton("别的艺术家", "专辑");
  h.albumButtons = [detail, card, other];
  h.run("FV.albumSet = new Set([favoriteAlbumPair('艺术家', '专辑')]);");
  await h.run("ACT['album-fav']({ artist: '艺术家', album: '专辑', saved: 'true' })");
  assert.equal(h.run("albumFavoriteState('艺术家', '专辑')"), false);
  for (const button of [detail, card]) {
    assert.equal(button.dataset.saved, "false");
    assert.equal(button.classList.contains("is-favorite"), false);
    assert.equal(button.title, "收藏专辑");
  }
  assert.equal(other.dataset.saved, undefined, "another album's heart is untouched");
  assert.equal(h.calls.filter(c => c.method === "DELETE" && c.route === "/favorites").length, 1);
  await h.run("ACT['album-fav']({ artist: '艺术家', album: '专辑', saved: 'false' })");
  assert.equal(h.run("albumFavoriteState('艺术家', '专辑')"), true);
  for (const button of [detail, card]) {
    assert.equal(button.dataset.saved, "true");
    assert.equal(button.classList.contains("is-favorite"), true);
    assert.equal(button.title, "取消收藏专辑");
  }
  assert.equal(h.calls.filter(c => c.method === "PUT" && c.route === "/favorites").length, 1);
});

test("a favorite album opens the album page and 返回 comes back to the list", () => {
  const h = harness();
  h.run(`S.view="library"; S.libTab="favorites"; FV.kind="album"; LB.busy=false;
    LB.states={favorites:{frames:[{label:"我喜欢的",query:{category:"favorites",page:1,page_size:24,q:""}}]}};
    FV.page={items:[{kind:"album",artist:"维也纳爱乐",album:"金色大厅之声",track_count:12,missing:false,decodable:true}],total:1};
    refreshLibraryBrowser=async()=>{}; setView=v=>{S.view=v};`);
  h.run(`ACT["favorite-album-open"]({index:0,scope:"library"})`);
  assert.deepEqual(h.run("JSON.stringify([ALB.artist,ALB.album])"), JSON.stringify(["维也纳爱乐", "金色大厅之声"]));
  assert.equal(h.run("S.libTab"), "albums", "the album page renders, not the old drill list");
  assert.equal(h.run("ALB.origin.libTab"), "favorites", "back returns to the favorites list");
  assert.equal(h.run("albumPageActive()"), true);
  h.run("ACT['album-page-back']()");
  assert.equal(h.run("S.libTab"), "favorites");
  assert.equal(h.run("albumPageActive()"), false);
});

test("the favorites track header pushes every playable favorite", async () => {
  const h = harness();
  h.override = (method, route) => route.startsWith("/favorites/select?") ? { track_ids: ["c", "a"], total: 2 } : undefined;
  h.run(`S.view="library"; S.libTab="favorites"; FV.kind="track"; LB.busy=false;
    LB.states={favorites:{frames:[{label:"我喜欢的",query:{category:"favorites",page:1,page_size:24,q:""}}]}};
    FV.page={items:[{kind:"track",track_id:"a",title:"甲",artist:"A",album:"X",decodable:true,missing:false}],total:2};
    refreshLibraryBrowser=async()=>{}; setView=v=>{S.view=v};
    paintFavoriteLibrary();`);
  assert.match(h.elements.get("#lb-body").innerHTML, /data-act="favorite-push-all"/, "the track tab offers a bulk push");
  h.run("FV.kind='album'; paintFavoriteLibrary()");
  assert.doesNotMatch(h.elements.get("#lb-body").innerHTML, /favorite-push-all/, "album rows already push whole albums");
  h.run("FV.kind='track'; paintFavoriteLibrary()");
  h.calls.length = 0; h.pushed.length = 0;
  await h.run(`ACT["favorite-push-all"]()`);
  assert.deepEqual(h.calls.map(c => c.route), ["/favorites/select?q="]);
  assert.deepEqual(h.pushed[0].trackIDs, ["c", "a"]);
  assert.match(h.pushed[0].label, /我喜欢的 · 2 首/);
});

test("favorites tracks support multi-select bulk actions", async () => {
  const h = harness();
  h.override = (method, route) => route.startsWith("/favorites/select?") ? { track_ids: ["b", "a"], total: 2 } : undefined;
  h.run(`S.view="library"; S.libTab="favorites"; FV.kind="track"; LB.busy=false;
    LB.states={favorites:{frames:[{label:"我喜欢的",query:{category:"favorites",page:1,page_size:24,q:""}}]}};
    FV.page={items:[{kind:"track",track_id:"a",title:"甲",artist:"A",album:"X",decodable:true,missing:false},
                    {kind:"track",track_id:"b",title:"乙",artist:"B",album:"Y",decodable:true,missing:false}],total:2};
    PB.deviceKey="n1::hw:0,0"; availablePlaybackDevice=()=>true; playbackNodeID=k=>k.split("::")[0];
    refreshPlayerBar=async()=>{}; openPlPicker=ids=>{window.__pl=ids}; refreshLibraryBrowser=async()=>{}; setView=v=>{S.view=v};
    paintFavoriteLibrary();`);
  assert.doesNotMatch(h.elements.get("#lb-body").innerHTML, /class="lb-bulk"/, "no bar before anything is checked");
  assert.equal((h.elements.get("#lb-body").innerHTML.match(/data-change="favorite-sel"/g) || []).length, 2, "playable rows carry checkboxes");
  h.run(`CHG["favorite-sel"]({dataset:{id:"a"},checked:true})`);
  let body = h.elements.get("#lb-body").innerHTML;
  assert.match(body, /class="lb-bulk"/);
  assert.match(body, /已选 1 首/);
  assert.match(body, /data-act="favorite-bulk-enqueue"/);
  assert.match(body, /data-act="favorite-bulk-next"/);
  assert.ok(h.run("FV.sel.size") === 1);
  await h.run(`ACT["favorite-sel-filtered"]()`);
  assert.deepEqual([...h.run("FV.sel")], ["a", "b"], "select-all-filtered tops up from the server order");
  h.calls.length = 0;
  await h.run(`ACT["favorite-bulk-enqueue"]()`);
  const post = h.calls.find(c => c.method === "POST" && c.route === "/nodes/n1/queue/batch");
  assert.equal(JSON.stringify(post.body.track_ids), JSON.stringify(["b", "a"]), "the queue follows the favorite order, not check order");
  assert.equal(post.body.next, false);
  await h.run(`ACT["favorite-bulk-playlist"]()`);
  assert.deepEqual(h.run("window.__pl"), ["b", "a"]);
  h.run(`ACT["favorite-bulk-clear"]()`);
  assert.equal(h.run("FV.sel.size"), 0);
  assert.doesNotMatch(h.elements.get("#lb-body").innerHTML, /class="lb-bulk"/);
  h.run(`CHG["favorite-sel"]({dataset:{id:"a"},checked:true}); ACT["favorite-library-kind"]({kind:"album"})`);
  assert.equal(h.run("FV.sel.size"), 0, "switching to the album tab drops the track selection");
});

test("the favorites album tab renders library album wall cards", () => {
  const h = harness();
  h.run(`S.view="library"; S.libTab="favorites"; FV.kind="album"; LB.busy=false;
    LB.states={favorites:{frames:[{label:"我喜欢的",query:{category:"favorites",page:1,page_size:24,q:""}}]}};
    FV.page={items:[
      {kind:"album",artist:"维也纳爱乐",album:"金色大厅之声",track_count:12,cover_hash:"c1",missing:false,decodable:true},
      {kind:"album",artist:"失链乐队",album:"旧现场",track_count:3,missing:true,decodable:false}],total:2};
    refreshLibraryBrowser=async()=>{}; setView=v=>{S.view=v};
    paintFavoriteLibrary();`);
  const body = h.elements.get("#lb-body").innerHTML;
  assert.match(body, /class="lb-albums"/, "albums use the wall grid");
  assert.equal((body.match(/<article class="lb-album/g) || []).length, 2);
  assert.match(body, /data-act="favorite-album-open"/, "cards open the album page");
  assert.match(body, /金色大厅之声/);
  assert.match(body, /听过 12 首|12/, "track count badge");
  assert.match(body, /class="badge warn">文件不可用/, "missing albums stay honest");
  assert.match(body, /is-missing/, "missing card marked");
  assert.doesNotMatch(body, /data-change="favorite-sel"/, "no track checkboxes on album cards");
});
