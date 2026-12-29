// 阶段 D2c（方案 §5 packages/favorites、§7 迁移纪律）：收藏屏的绘制引擎，自
// internal/web/assets/favorites.js 原样迁入。这块屏幕没有自己的壳：它寄生在概览的
// #ov-favorites 卡片与曲库「我喜欢的」页签的 #lb-header / #lb-body / #lb-pages 上
// （后三者由 packages/library 的 zephyr-library-browser 岛铺出），所以这次只换脚本
// 来源，一个 DOM 契约都不动。
//
// 两条硬约束，改动前先读：
//  1. 本文件不得出现 import / export。internal/web 的 vm harness（favorites、
//     album-bulk、i18n 三个 .test.cjs，经 vm-assets.cjs 的 ISLAND_SOURCES 映射）
//     仍旧把源码整段 vm.runInContext 进假 DOM 里跑真引擎，模块语法会让它们全部
//     退化成桩。岛包一侧由 shells/web/islands.js 以 `import "./engine.js"` 的
//     副作用形式并入：Rollup 只把它平铺进岛包自己的模块作用域，不会额外套一层
//     函数，但也正因如此它不再是全局作用域（见下）。
//  2. 主干符号（$、esc、enc、featT、I18n、S、ACT、CHG、LB、OV、XP、PB 以及
//     api/toast/icon/empty/secHead/coverArt/artistLabel/openAlbumPage/openPushPicker/
//     openPlPicker/refreshLibraryBrowser/lbFrame/paintLibraryBrowserHeader/
//     availablePlaybackDevice/playbackNodeID/refreshPlayerBar 等）继续按自由标识符
//     调用：classic 脚本的顶层 const 是全局词法绑定，defer 的岛模块在同一个全局
//     词法环境里解析得到；function 声明本来就是 globalThis 属性。因此本文件的 body
//     与迁移前逐字相同，harness 事后重写 `api = …`、`toast = __toast` 依旧生效——
//     不要在文件顶部把它们快照成局部绑定。
//
// 词条不迁：fvT = featT 继续引用主干 app.js 的 features 词典（F4 约定，见 app.js 第
// 20 行的说明），i18n.test.cjs 的活键扫描与 scripts/i18n-deadkeys.cjs 的语料根都按
// fav* 前缀认引用，换词典只会造出假死键。
//
// 打包后模块作用域不等于全局，主干按老名字调用的一切靠文件末尾的契约发布块补回
// globalThis（与 packages/library/browse.js 的尾部同一手法）。守卫同步点在
// act-consistency（岛目录扫描 + DYNAMIC_SITES 标签）、style-guard（岛目录类名扫描）、
// i18n.test（键引用扫描）、pwa.test（岛包必须带上引擎与代表 ACT 键）、
// web_test.go 的脚本顺序表，以及 index.html 与 sw.js 的出屏清单。
// 屏幕级 DOM 契约（区域 id、类名、心形状态、分页、多选、语音入口、问候语）由
// e2e/favorites.spec.js 钉住：它先在迁移前对 classic 实现跑绿，再对岛实现跑绿。
"use strict";

// F4: shared features wrapper from app.js (featT); fvT kept as a binding for its calls.
const fvT = featT;
ICONS.heart = '<path d="M20.8 4.6a5.5 5.5 0 00-7.8 0L12 5.7l-1.1-1.1a5.5 5.5 0 00-7.8 7.8L12 21l8.8-8.6a5.5 5.5 0 000-7.8z"/>';
const FV = {
  kind: "track", previewKind: "track", preview: null, previewError: "", previewSeq: 0, sel: new Set(),
  page: null, revision: 0, pending: new Set(), current: "", state: null, stateAt: 0, stateSeq: 0, stateBusy: false, stateError: "", albumSet: null
};
function favoriteIdentity(item) {
  return item.kind === "track" ? { kind: "track", track_id: item.track_id } : { kind: "album", artist: item.artist || "", album: item.album || "" };
}
function favoriteKey(item) { return JSON.stringify(favoriteIdentity(item)); }
function favoritePlayerShell(prefix = "pb") {
  return `<div class="fav-player"><button class="btn ghost fav-heart" id="${prefix}-favorite" data-act="favorite-current" aria-label="${esc(fvT("favLikeCurrent"))}" aria-pressed="false" title="${esc(fvT("favStartPlayback"))}" disabled>${icon("heart", 19)}</button></div>`;
}
function paintPlayerFavorite(trackID) {
  if (trackID !== FV.current) {
    FV.current = trackID; FV.state = null; FV.stateAt = 0; FV.stateBusy = false; FV.stateError = ""; FV.stateSeq++;
    const menu = $("#pb-favorite-menu"); if (menu) menu.open = false;
  }
  const buttons = [$("#pb-favorite"), $("#ply-favorite")].filter(Boolean);
  const album = $("#pb-favorite-album");
  if (!buttons.length) return;
  const state = FV.state, ready = !!(trackID && state);
  const trackBusy = FV.pending.has(favoriteKey({ kind: "track", track_id: trackID }));
  const label = fvT(state?.track ? "favUnlikeCurrent" : "favLikeCurrent");
  for (const button of buttons) {
    button.disabled = !ready || trackBusy;
    button.dataset.id = trackID; button.dataset.saved = String(!!state?.track);
    button.setAttribute("aria-pressed", String(!!state?.track));
    button.classList.toggle("is-favorite", !!state?.track);
    button.setAttribute("aria-label", label);
    button.title = trackBusy ? fvT("favSaving") : !trackID ? fvT("favStartPlayback") : FV.stateError ? fvT(FV.stateError) : !state ? fvT("favReadingState") : label;
  }
  if (album) {
    const identity = { kind: "album", artist: state?.artist || "", album: state?.album_name || "" };
    album.disabled = !ready || FV.pending.has(favoriteKey(identity));
    album.dataset.id = trackID; album.dataset.artist = identity.artist; album.dataset.album = identity.album;
    album.dataset.saved = String(!!state?.album);
    album.textContent = fvT(state?.album ? "favRemoveAlbumCurrent" : "favSaveAlbumCurrent");
  }
  const summary = $("#pb-favorite-menu summary"), view = $("#pb-favorite-menu [data-act=favorites-open]");
  if (summary) { summary.setAttribute("aria-label", fvT("favAlbumOptions")); summary.title = fvT("favAlbumOptions"); }
  if (view) view.textContent = fvT("favView");
  if (trackID && !FV.stateBusy && Date.now() - FV.stateAt > 10000) refreshPlayerFavorite(trackID);
}
async function refreshPlayerFavorite(trackID) {
  const seq = ++FV.stateSeq, revision = FV.revision;
  FV.stateBusy = true; FV.stateAt = Date.now();
  try {
    const state = await api("GET", "/favorites/state?track_id=" + enc(trackID));
    if (seq !== FV.stateSeq || trackID !== FV.current || revision !== FV.revision) return;
    if (!state || typeof state.track !== "boolean" || typeof state.album !== "boolean" || typeof state.artist !== "string" || typeof state.album_name !== "string") throw new Error(fvT("favIncompleteState"));
    FV.state = state; FV.stateError = "";
  } catch (e) {
    if (seq !== FV.stateSeq || trackID !== FV.current || revision !== FV.revision) return;
    FV.state = null; FV.stateError = e.status === 404 ? "favNotInLibrary" : "favStateFailed";
  } finally {
    if (seq === FV.stateSeq) { FV.stateBusy = false; paintPlayerFavorite(FV.current); }
  }
}
async function changeFavorite(identity, saved) {
  const key = favoriteKey(identity);
  if (FV.pending.has(key)) return;
  FV.pending.add(key); paintPlayerFavorite(FV.current);
  try {
    const result = await api(saved ? "PUT" : "DELETE", "/favorites", identity);
    if (result?.saved !== saved) throw new Error(fvT("favUnconfirmed"));
    FV.revision++; FV.stateSeq++; FV.stateBusy = false; FV.stateAt = 0; FV.state = null;
    if (identity.kind === "album") {
      if (!FV.albumSet) await loadFavoriteAlbums();
      syncAlbumFavorite(identity.artist || "", identity.album || "", saved);
    }
    // 移除是可逆的：回执挂撤销按钮，点一下原样收藏回来。
    toast(fvT(saved ? (identity.kind === "track" ? "favTrackSaved" : "favAlbumSaved") : "favRemoved"), "ok",
      saved ? undefined : { undo: () => changeFavorite(identity, true), undoText: fvT("favUndo") });
    if (S.view === "overview") refreshFavoritePreview();
    if (S.view === "library" && S.libTab === "favorites") refreshLibraryBrowser();
  } catch (e) { toast(e.message || fvT("favSaveFailed"), "err"); }
  finally { FV.pending.delete(key); paintPlayerFavorite(FV.current); }
}
function favoriteAlbumButton(artist, album) {
  return favoriteAlbumHeart(artist, album, "album-hero-fav", 16, "");
}
function favoriteAlbumPair(artist, album) { return (artist || "") + "\u0000" + (album || ""); }
function syncAlbumFavorite(artist, album, saved) {
  if (!FV.albumSet) FV.albumSet = new Set();
  const key = favoriteAlbumPair(artist, album);
  if (saved) FV.albumSet.add(key); else FV.albumSet.delete(key);
  document.querySelectorAll('[data-act="album-fav"]').forEach(b => {
    if ((b.dataset.artist || "") === (artist || "") && (b.dataset.album || "") === (album || "")) applyAlbumHeart(b);
  });
}
async function loadFavoriteAlbums() {
  if (FV.albumSet) return FV.albumSet;
  try {
    const r = await api("GET", "/favorites/albums");
    FV.albumSet = new Set((r && r.items || []).map(a => favoriteAlbumPair(a.artist, a.album)));
  } catch (e) { FV.albumSet = new Set(); }
  return FV.albumSet;
}
async function ensureAlbumFavorites() {
  if (FV.albumSet) return;
  await loadFavoriteAlbums();
  document.querySelectorAll('[data-act="album-fav"]').forEach(applyAlbumHeart);
}
function albumFavoriteState(artist, album) { return !!(FV.albumSet && FV.albumSet.has(favoriteAlbumPair(artist, album))); }
function applyAlbumHeart(button) {
  const saved = albumFavoriteState(button.dataset.artist, button.dataset.album);
  button.dataset.saved = String(saved);
  button.setAttribute("aria-pressed", String(saved));
  button.classList.toggle("is-favorite", saved);
  button.title = fvT(saved ? "favRemoveAlbum" : "favSaveAlbum");
  button.setAttribute("aria-label", button.title);
}
function favoriteAlbumHeart(artist, album, extra, size = 13, variant = "xs") {
  const saved = albumFavoriteState(artist, album), label = fvT(saved ? "favRemoveAlbum" : "favSaveAlbum");
  const classes = ["btn", variant, "ghost fav-heart", saved ? "is-favorite" : "", extra || ""].filter(Boolean).join(" ");
  return `<button class="${classes}" data-act="album-fav" data-artist="${esc(artist || "")}" data-album="${esc(album || "")}" data-saved="${saved}" aria-pressed="${saved}" aria-label="${esc(label)}" title="${esc(label)}">${icon("heart", size)}</button>`;
}
async function toggleAlbumFavorite(artist, album, saved) {
  if (albumFavoriteState(artist, album) === saved) return;
  await changeFavorite({ kind: "album", artist: artist || "", album: album || "" }, saved);
}
function favoriteGreeting() {
  const name = typeof XP !== "undefined" ? XP.profile?.display_name || "" : "";
  const hour = new Date().getHours(), hello = fvT(hour < 6 ? "favLateNight" : hour < 12 ? "favMorning" : hour < 18 ? "favAfternoon" : "favEvening");
  const greeting = $("#ov-greeting"); if (greeting) greeting.textContent = name ? fvT("favGreeting", { greeting: hello, name }) : fvT("favHome");
  return name ? fvT("favNamedMusic", { name }) : fvT("favMusic");
}
function favoriteTabs(kind, action) {
  return `<div class="chips" aria-label="${esc(fvT("favTypes"))}">${[["track", fvT("tracks")], ["album", fvT("albums")]].map(([id, name]) => `<button class="chip ${id === kind ? "active" : ""}" data-act="${action}" data-kind="${id}" aria-pressed="${id === kind}">${esc(name)}</button>`).join("")}</div>`;
}
function paintFavoritePreview() {
  const title = favoriteGreeting(), root = $("#ov-favorites"); if (!root) return;
  const page = FV.preview;
  root.innerHTML = secHead(icon("heart", 17) + " " + esc(title), `<button class="btn ghost xs" data-act="favorites-open" data-kind="${FV.previewKind}">${esc(fvT("favViewAll"))} ${icon("chevR", 12)}</button>`) +
    `<div class="fav-heading">${favoriteTabs(FV.previewKind, "favorite-preview-kind")}</div>` +
    (FV.previewError ? `<div class="fav-note" role="status">${esc(fvT(FV.previewError))} <button class="btn ghost xs" data-act="favorite-preview-refresh">${esc(fvT("retry"))}</button></div>` : !page ? empty("heart", fvT("favLoading"), "", true) :
      page.items.length ? `<div class="fav-preview">${page.items.map((item, index) => favoriteRow(item, index, "preview")).join("")}</div>` : empty("heart", fvT(FV.previewKind === "track" ? "favEmptyTracks" : "favEmptyAlbums"), "", true));
}
async function refreshFavoritePreview() {
  const root = $("#ov-favorites"); if (!root || S.view !== "overview") return;
  const seq = ++FV.previewSeq, kind = FV.previewKind, revision = FV.revision;
  try {
    const page = await api("GET", `/favorites?kind=${kind}&page=1&page_size=6`);
    if (seq !== FV.previewSeq || root !== $("#ov-favorites") || S.view !== "overview" || kind !== FV.previewKind || revision !== FV.revision) return;
    if (!Array.isArray(page?.items)) throw new Error(fvT("favIncompleteResponse"));
    FV.preview = page; FV.previewError = "";
  } catch (e) {
    if (seq !== FV.previewSeq || root !== $("#ov-favorites") || S.view !== "overview" || kind !== FV.previewKind || revision !== FV.revision) return;
    FV.previewError = "favPreviewFailed";
  }
  paintFavoritePreview();
}
function favoriteRow(item, index, scope) {
  const attrs = `data-index="${index}" data-scope="${scope}"`, title = item.kind === "track" ? item.title || fvT("unknownTrack") : item.album || fvT("unknownAlbum");
  const detail = item.kind === "album" ? fvT("favAlbumDetail", { artist: artistLabel(item.artist) || fvT("unknownArtist"), count: I18n.number(item.track_count) }) : fvT("favTrackDetail", { artist: item.artist || fvT("unknownArtist"), album: item.album || fvT("unknownAlbum") });
  const note = item.missing ? `<span class="badge warn">${esc(fvT("favMissing"))}</span>` : !item.decodable ? `<span class="badge warn">${esc(fvT("favNoDecodable"))}</span>` : "";
  const name = item.kind === "album" && !item.missing ? `<button class="lb-name" data-act="favorite-album-open" ${attrs}>${esc(title)}</button>` : esc(title);
  // Track rows get the same selection checkbox the library lists use; album rows
  // already push the whole album per row.
  const check = item.kind === "track" && !item.missing && item.decodable
    ? `<label class="check" title="${esc(fvT("libSelectTrack"))}"><input type="checkbox" data-change="favorite-sel" data-id="${esc(item.track_id)}" aria-label="${esc(title)}" ${FV.sel.has(item.track_id) ? "checked" : ""}><span class="box"></span></label>`
    : `<span class="lb-check-space"></span>`;
  // Same row skeleton as the track lists; only the leading cell keeps the cover.
  return `<div class="q-row fav-row${FV.sel.has(item.track_id) ? " selected" : ""}">${check}<span class="q-idx">${coverArt(item.album, item.artist, "thumb", 20, item.cover_hash)}</span><span class="q-info"><span class="q-title truncate">${name}${note ? " " + note : ""}</span><span class="q-sub txt-faint">${esc(detail)}</span></span><span class="q-acts"><button class="btn ghost xs" data-act="favorite-play" ${attrs} ${item.missing || !item.decodable ? "disabled" : ""} aria-label="${esc(fvT("favPlayLabel", { title }))}">${icon("play", 14)}</button><button class="btn ghost xs fav-heart is-favorite" data-act="favorite-remove" ${attrs} aria-label="${esc(fvT("favRemoveLabel", { title }))}" aria-pressed="true">${icon("heart", 15)}</button></span></div>`;
}
function favoriteAlbumCard(item, index) {
  const attrs = `data-index="${index}" data-scope="library"`;
  const album = item.album || fvT("unknownAlbum");
  const count = fvT("trackCount", { count: I18n.number(item.track_count) });
  const artistName = artistLabel(item.artist || "") || fvT("unknownArtist");
  const artist = item.artist
    ? `<button class="lb-artist-link truncate" data-act="lb-artist-albums" data-name="${esc(item.artist)}" title="${esc(artistName)}">${esc(artistName)}</button>`
    : `<span class="hint truncate">${esc(artistName)}</span>`;
  const note = item.missing ? `<span class="badge warn">${esc(fvT("favMissing"))}</span>` : !item.decodable ? `<span class="badge warn">${esc(fvT("favNoDecodable"))}</span>` : "";
  // The library album wall card, with the favorite actions: open goes to the
  // album page, the heart is already lit (click removes), send pushes.
  return `<article class="lb-album${item.missing ? " is-missing" : ""}"><button class="lb-album-open" data-act="favorite-album-open" ${attrs}><span class="lb-album-cover">${coverArt(album, item.artist, "lb-art", 30, item.cover_hash)}<span class="al-cnt mono">${esc(count)}</span></span><strong class="truncate">${esc(album)}</strong></button><div class="lb-album-line">${artist}<button class="btn ghost xs fav-heart is-favorite" data-act="favorite-remove" ${attrs} aria-label="${esc(fvT("favRemoveLabel", { title: album }))}" aria-pressed="true">${icon("heart", 15)}</button></div><div class="lb-album-meta-row"><div class="lb-album-meta hint truncate">${note}</div><div class="lb-item-acts"><button class="btn xs ghost" data-act="favorite-play" ${attrs} ${item.missing || !item.decodable ? "disabled" : ""} title="${esc(fvT("favPlayLabel", { title: album }))}" aria-label="${esc(fvT("favPlayLabel", { title: album }))}">${icon("send", 12)}</button></div></div></article>`;
}
async function refreshFavoriteLibrary(seq) {
  const root = $("#lb-body"), q = { ...lbFrame().query }, kind = FV.kind;
  try {
    const page = await api("GET", "/favorites?" + new URLSearchParams({ kind, page: q.page, page_size: q.page_size, q: q.q }));
    if (seq !== LB.request || root !== $("#lb-body") || S.view !== "library" || S.libTab !== "favorites" || kind !== FV.kind) return;
    if (!Array.isArray(page?.items)) throw new Error(fvT("favIncompleteResponse"));
    const last = Math.max(1, Math.ceil(page.total / page.page_size));
    if (q.page > last) { lbFrame().query.page = last; return refreshLibraryBrowser(); }
    FV.page = page; LB.busy = false;
    paintLibraryBrowserHeader(); paintFavoriteLibrary();
  } catch (e) {
    if (seq !== LB.request || root !== $("#lb-body") || S.view !== "library" || S.libTab !== "favorites") return;
    LB.busy = false; FV.page = null;
    root.innerHTML = empty("alert", fvT("favLoadFailed", { message: e.message }), `<button class="btn ghost" data-act="lib-refresh">${esc(fvT("retry"))}</button>`, true);
  }
}
function favBulkBar() {
  const n = FV.sel.size;
  if (!n) return "";
  return `<div class="lb-bulk"><span class="b-cnt">${esc(fvT("libSelectedCount", { count: I18n.number(n) }))}</span><span class="spacer"></span><button class="btn ghost xs" data-act="favorite-sel-filtered">${esc(fvT("libSelectFiltered"))}</button><button class="btn xs" data-act="favorite-bulk-enqueue">${esc(fvT("libEnqueue"))}</button><button class="btn xs" data-act="favorite-bulk-next">${esc(fvT("libPlayNext"))}</button><button class="btn ghost xs" data-act="favorite-bulk-playlist">${esc(fvT("libAddPlaylistShort"))}</button><button class="btn ghost xs" data-act="favorite-bulk-clear">${esc(fvT("tcClearSelection"))}</button></div>`;
}
// The selection acts in list order: the server's favorite order (newest first)
// filtered by what is checked, so cross-page selections keep their place.
async function favResolveSelection() {
  const res = await api("GET", "/favorites/select?" + new URLSearchParams({ q: lbFrame().query.q || "" }));
  const all = Array.isArray(res?.track_ids) ? res.track_ids : [];
  const ordered = all.filter(id => FV.sel.has(id));
  const seen = new Set(ordered);
  FV.sel.forEach(id => { if (!seen.has(id)) ordered.push(id); });
  return ordered;
}
function favSelectedCount() { return FV.sel.size; }
async function favBulkQueue(next) {
  const deviceKey = PB && PB.deviceKey || "";
  if (!availablePlaybackDevice(deviceKey)) {
    toast(fvT(deviceKey ? "libQueueTargetUnavailable" : "libQueuePickDevice"), "warn");
    if (typeof refreshPlayerBar === "function") refreshPlayerBar();
    return;
  }
  const ids = await favResolveSelection();
  if (!ids.length) return;
  const id = playbackNodeID(deviceKey);
  try {
    await api("POST", `/nodes/${enc(id)}/queue/batch`, { track_ids: ids, next: !!next, device_key: deviceKey });
    toast(fvT(next ? "libQueuedNext" : "libQueued", { count: I18n.number(ids.length) }), "ok");
    await refreshPlayerBar();
  } catch (e) { toast(e.message || String(e), "err"); }
}
function paintFavoriteLibrary() {
  const root = $("#lb-body"), p = FV.page; if (!root || !p) return;
  root.innerHTML = `<div class="fav-heading">${favoriteTabs(FV.kind, "favorite-library-kind")}<label class="fav-query">${esc(fvT("favSearch"))}<zephyr-voice-field><input class="inp" type="search" id="fav-search" value="${esc(lbFrame().query.q)}" placeholder="${esc(fvT("favSearchPlaceholder"))}"></zephyr-voice-field></label><button class="btn sm" data-act="favorite-search">${esc(fvT("search"))}</button><span class="hint">${esc(fvT("favCount", { count: I18n.number(p.total) }))}</span>${FV.kind === "track" ? `<button class="btn sm" data-act="favorite-push-all" ${p.total ? "" : "disabled"}>${icon("send", 14)} ${esc(fvT("favPushAll"))}</button>` : ""}</div>` +
    (FV.kind === "track" ? favBulkBar() : "") +
    (p.items.length ? (FV.kind === "album" ? `<div class="lb-albums">${p.items.map((item, index) => favoriteAlbumCard(item, index)).join("")}</div>` : `<div class="fav-list">${p.items.map((item, index) => favoriteRow(item, index, "library")).join("")}</div>`) : empty("heart", fvT(lbFrame().query.q ? "favNoMatches" : "favEmpty"), "", true));
  const pages = Math.max(1, Math.ceil(p.total / p.page_size));
  $("#lb-pages").innerHTML = `<div class="lb-pagination"><span>${esc(fvT("pageItems", { page: I18n.number(p.page), pages: I18n.number(pages), count: I18n.number(p.total) }))}</span><button class="btn sm" data-act="fav-page" data-page="${p.page - 1}" ${p.page <= 1 ? "disabled" : ""}>${esc(fvT("previousPage"))}</button><button class="btn sm" data-act="fav-page" data-page="${p.page + 1}" ${p.page >= pages ? "disabled" : ""}>${esc(fvT("nextPage"))}</button></div>`;
}
function favoriteRecord(ds) {
  if (ds.scope === "library" && (S.view !== "library" || S.libTab !== "favorites" || LB.busy)) return null;
  if (ds.scope === "preview" && (S.view !== "overview" || FV.previewError)) return null;
  return (ds.scope === "preview" ? FV.preview : FV.page)?.items[Number(ds.index)] || null;
}
async function playFavorite(item) {
  if (!item || item.missing || !item.decodable) return;
  const root = $("#view"), view = S.view, tab = S.libTab, epoch = LB.request, overviewEpoch = OV.epoch;
  try {
    let track, ids;
    if (item.kind === "track") { track = await api("GET", "/tracks/" + enc(item.track_id)); ids = track.decodable ? [track.id] : []; }
    else {
      const result = await api("GET", "/library/select?" + new URLSearchParams({ category: "tracks", artist_mode: "album", artist: item.artist || "", album: item.album || "" }));
      ids = result.track_ids;
    }
    if (root !== $("#view") || view !== S.view || tab !== S.libTab || epoch !== LB.request || overviewEpoch !== OV.epoch) return;
    if (!ids?.length) { toast(fvT("favNoPlayable"), "warn"); return; }
    await openPushPicker({ trackIDs: ids, track, label: item.kind === "track" ? item.title : item.album || fvT("unknownAlbum") });
  } catch (e) { toast(e.message || fvT("favReadTrackFailed"), "err"); }
}
Object.assign(ACT, {
  "favorite-current": ds => ds.id ? changeFavorite({ kind: "track", track_id: ds.id }, ds.saved !== "true") : undefined,
  "album-fav": ds => toggleAlbumFavorite(ds.artist || "", ds.album || "", ds.saved !== "true"),
  "favorite-remove": ds => { const item = favoriteRecord(ds); if (item) return changeFavorite(favoriteIdentity(item), false); },
  "favorite-play": ds => playFavorite(favoriteRecord(ds)),
  "favorite-album-open": ds => {
    const item = favoriteRecord(ds); if (!item || item.missing) return;
    // Same destination as the album wall: the full album page. openAlbumPage
    // records the favorites tab as its origin, so 返回 lands back on the list.
    openAlbumPage(item.artist || "", item.album || "");
  },
  "favorites-open": ds => { FV.kind = ds.kind === "album" ? "album" : "track"; S.libTab = "favorites"; lbFrame().query.page = 1; setView("library"); },
  "favorite-preview-kind": ds => { if (!["track", "album"].includes(ds.kind)) return; FV.previewKind = ds.kind; FV.preview = null; FV.previewError = ""; paintFavoritePreview(); return refreshFavoritePreview(); },
  "favorite-preview-refresh": refreshFavoritePreview,
  "favorite-library-kind": ds => { if (!["track", "album"].includes(ds.kind)) return; FV.kind = ds.kind; FV.sel.clear(); lbFrame().query.page = 1; return refreshLibraryBrowser(); },
  "favorite-search": () => { lbFrame().query.q = $("#fav-search").value; lbFrame().query.page = 1; return refreshLibraryBrowser(); },
  // 勘误（阶段 D2c 顺手修复既有缺陷）：迁移前本页脚按钮借用曲库的 "lb-page" 键并传
  // data-page，但 lb-page 处理器只认 data-offset 且把 q.page 复位为 1——收藏分页器
  // 从来翻不动页（browse 与 favorites 两套分页体系错位，早于岛化存在）。收藏走
  // /favorites 的 page/page_size 真页码体系，故用本屏自有键直接推进 q.page，
  // 越界空尾页仍由 refreshFavoriteLibrary 的夹回逻辑兜底。
  "fav-page": ds => { if (LB.busy) return; const n = Math.floor(Number(ds.page)); if (!(n >= 1)) return; lbFrame().query.page = n; return refreshLibraryBrowser(); },
  "favorite-push-all": async () => {
    if (S.libTab !== "favorites" || FV.kind !== "track") return;
    const q = lbFrame().query.q || "";
    try {
      const res = await api("GET", "/favorites/select?" + new URLSearchParams({ q }));
      const ids = Array.isArray(res?.track_ids) ? res.track_ids : [];
      if (!ids.length) { toast(fvT("favPushEmpty"), "warn"); return; }
      await openPushPicker({ trackIDs: ids, label: fvT("favPushAllLabel", { count: I18n.number(ids.length) }) });
    } catch (e) { toast(e.message || fvT("favReadTrackFailed"), "err"); }
  },
  "favorite-sel-filtered": async () => {
    try {
      const res = await api("GET", "/favorites/select?" + new URLSearchParams({ q: lbFrame().query.q || "" }));
      (Array.isArray(res?.track_ids) ? res.track_ids : []).forEach(id => FV.sel.add(id));
      paintFavoriteLibrary();
    } catch (e) { toast(e.message || fvT("favReadTrackFailed"), "err"); }
  },
  "favorite-bulk-enqueue": () => favBulkQueue(false),
  "favorite-bulk-next": () => favBulkQueue(true),
  "favorite-bulk-playlist": async () => {
    const ids = await favResolveSelection();
    if (ids.length) return openPlPicker(ids);
  },
  "favorite-bulk-clear": () => { FV.sel.clear(); paintFavoriteLibrary(); }
});
Object.assign(CHG, {
  "favorite-sel": el => {
    const id = el.dataset.id; if (!id) return;
    if (el.checked) FV.sel.add(id); else FV.sel.delete(id);
    paintFavoriteLibrary();
  }
});
document.addEventListener("profile-updated", paintFavoritePreview);
document.addEventListener("keydown", e => { if (e.target.id === "fav-search" && e.key === "Enter") { e.preventDefault(); ACT["favorite-search"](); } });

/* ---------- 阶段 D2c：契约发布 ----------
   迁移前这份引擎是 index.html 直接加载的 classic 脚本，顶层名字对主干天然可见；
   并入岛包后它是模块作用域，主干仍按老名字调用的那一批符号必须挂回 globalThis
   （与 packages/library/browse.js 尾部同一手法）。名单口径 = 引擎之外还在引用它的
   地方：assets/app.js（概览绘制 refreshFavoritePreview:1024 / paintFavoritePreview:1061、
   概览专辑卡 favoriteAlbumHeart:1293、ensureAlbumFavorites:1379、播放条与播放器壳
   favoritePlayerShell:1628/3653、paintPlayerFavorite:1749/4672、专辑页封面键
   favoriteAlbumButton:3249）、packages/library/browse.js（曲目行专辑收藏键
   favoriteAlbumButton:299、页签取数 refreshFavoriteLibrary:357 与整屏重绘
   paintFavoriteLibrary:430 两处都不带 typeof 守卫、专辑墙 ensureAlbumFavorites:422/448、
   卡片心形 favoriteAlbumHeart:617）；agent/、android-remote/、zat/、cmd/ 与终端侧
   脚本对这份引擎零引用（已 grep 核实）。余下名字随表发布，理由是 vm harness
   （favorites.test.cjs 直接调用 31 个入口）与 e2e/favorites.spec.js 的桥接断言把
   整张表面当契约钉住，岛壳以后接管屏幕时也不必回头改这里。
   vm 侧不依赖这段（假 DOM 里它本就是全局绑定），classic 侧也没有同名声明，两处
   都不会互相遮蔽。新增对外符号就加进这张表。 */
Object.assign(globalThis, {
  fvT, FV, favoriteIdentity, favoriteKey, favoritePlayerShell, paintPlayerFavorite,
  refreshPlayerFavorite, changeFavorite, favoriteAlbumButton, favoriteAlbumPair,
  syncAlbumFavorite, loadFavoriteAlbums, ensureAlbumFavorites, albumFavoriteState,
  applyAlbumHeart, favoriteAlbumHeart, toggleAlbumFavorite, favoriteGreeting,
  favoriteTabs, paintFavoritePreview, refreshFavoritePreview, favoriteRow,
  favoriteAlbumCard, refreshFavoriteLibrary, favBulkBar, favResolveSelection,
  favSelectedCount, favBulkQueue, paintFavoriteLibrary, favoriteRecord, playFavorite
});
