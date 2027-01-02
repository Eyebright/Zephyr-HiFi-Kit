// 阶段 D2c（方案 §5 packages/library、§7 迁移纪律）：曲库浏览屏的浏览/绘制引擎，
// 自 internal/web/assets/library-browser.js 原样迁入。屏幕壳（.card.lb-browser 与
// #lb-header / #lb-body / #lb-pages 三个区域）搬进了同目录的 LibraryBrowser.svelte，
// 由 zephyr-library-browser 岛在挂载时铺出来；这里只留行为——状态帧栈、分页、云端
// 实时目录、专辑墙多选、绘制函数与 ACT/CHG 注册点，逐条对齐迁移前的实现。
//
// 两条硬约束，改动前先读：
//  1. 本文件不得出现 import / export。internal/web 的 vm harness（album-bulk、
//     album-selection、album-sources、favorites、folder-drill、grid-alignment、
//     live-browse、player-bar、experience 九个 .test.cjs，经 vm-assets.cjs 的
//     ISLAND_SOURCES 映射）仍把源码整段 vm.runInContext 进假 DOM 里跑真引擎，
//     模块语法会让它们全部退化成桩。岛包一侧自阶段 island-library 切块起由
//     shells/web/library.js 以 `import "./browse.js"` 的副作用形式单独打成
//     /dist/island-library.js（此前随 islands.js 出 boot）：Rollup 只把它平铺进岛包
//     自己的模块作用域，不会额外套一层函数，但也正因如此它不再是全局作用域（见下）。
//  2. 主干符号（$、esc、enc、featT、I18n、S、ACT、CHG、ALB、PB 与 api/toast/
//     icon/albumPage* 等）继续按自由标识符调用：classic 脚本的顶层 const 是全局
//     词法绑定，defer 的岛模块在同一个全局词法环境里解析得到；function 声明本来
//     就是 globalThis 属性。因此本文件的 body 与迁移前逐字相同，harness 事后重写
//     `toast = __toast`、`openPushPicker = …` 依旧生效——不要在文件顶部把它们
//     快照成局部绑定。
//
// 打包后模块作用域不等于全局，主干按老名字调用的一切靠文件末尾的契约发布块补回
// globalThis（与 D3 岛里 globalThis.controllerT = … 同一手法）。新增/删除对外符号
// 时同步那块名单：internal/web/assets/{app,favorites,experience}.js 与上述 harness
// 都从那里取符号；守卫同步点在 act-consistency（岛目录扫描 + DYNAMIC_SITES 标签）、
// style-guard（岛目录类名扫描）、i18n.test（键引用扫描）、album-cover-bleed（绘制
// 结构钉值）、copies_contract_test.go、web_test.go、index.html 与 sw.js 的出屏清单。
// 屏幕级 DOM 契约（区域 id、类名、工具栏、分页、多选、钻取栈、语音入口）由
// e2e/library.spec.js 钉住；它先在迁移前对 classic 实现跑绿，再对岛实现跑绿。
"use strict";

// F4: the identical features wrapper now lives once in app.js (featT); lbT is a binding
// so its call sites and app.js's `typeof lbT === "function"` guards keep working.
const lbT = featT;
const LIB_CATEGORIES = [["artists", "artists"], ["albums", "albums"], ["tracks", "tracks"], ["genres", "genres"], ["years", "years"], ["composers", "composers"], ["folders", "libFolders"]].map(([id, key]) => Object.defineProperty([id], 1, { get: () => lbT(key), enumerable: true }));
const LB = { states: {}, page: null, error: null, busy: false, request: 0, searchTimer: null, sel: new Set(),
  liveSel: new Set(), selAlbums: new Map(), liveScope: "", indexing: false,
  artist: null, artistMode: "", artistAt: 0, artistPage: 1, artistLoading: false, artistError: null,
  gridAligning: false, gridAligned: "", restoreAnchor: null, searchOpen: false };
const LB_PAGE_SIZES = { artists: 27, albums: 28, tracks: 24 };
// Only these two tabs lay their cards out in an auto-fill grid; every other category is a
// single-column list where a page cannot leave holes.
const LB_GRIDS = { albums: "#lb-body .lb-albums", artists: "#lb-body .lb-artist-grid" };
const LB_SORTS = {
  albums: [["added", "libAdded"], ["name", "libName"], ["artist", "libArtist"], ["year", "years"], ["plays", "libPlays"], ["random", "libRandom"], ["duration", "libDuration"]],
  tracks: [["name", "libName"], ["artist", "libArtist"], ["year", "years"], ["added", "libAdded"], ["plays", "libPlays"], ["random", "libRandom"], ["duration", "libDuration"]],
  artists: [["name", "libName"]],
  genres: [["name", "libName"], ["plays", "libPlays"], ["random", "libRandom"]],
  composers: [["name", "libName"], ["plays", "libPlays"], ["random", "libRandom"]],
  years: [["year", "years"], ["added", "libAdded"], ["duration", "libDuration"], ["plays", "libPlays"]],
  folders: [["name", "libName"], ["added", "libAdded"], ["duration", "libDuration"], ["plays", "libPlays"]]
};
function lbSortOptions(category) {
  return (LB_SORTS[category] || LB_SORTS.albums).map(([id, key]) => [id, lbT(key)]);
}
// Mirrors normalizeBrowse so the toolbar shows the order the server applies
// before the first request of a category.
function lbDefaultDirection(category, sort) { return sort === "plays" || (category === "albums" && sort === "added") ? "desc" : "asc"; }
function lbSeed() {
  const raw = typeof crypto !== "undefined" && crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + Math.random();
  return raw.replace(/[^0-9a-zA-Z_-]/g, "").slice(0, 20);
}
// Cloud sources browse the folder tree live (one directory per request, straight
// from the source), so an unscanned or half-scanned drive is still walkable.
// Local and SMB sources keep the index-backed aggregation untouched.
function lbLiveKind(kind) { return kind === "baidu" || kind === "webdav"; }
// lbLiveParams maps the frame query onto the live endpoint: raw-entry cursor
// paging, no search/sort state, and a one-shot refresh bypass for the reload
// button (the nonce also walks past the short HTTP-level cache).
function lbLiveParams(q) {
  const p = { source_id: q.source_id || "", directory: q.directory || "", offset: String(q.offset || 0), page_size: String(q.page_size || 24) };
  if (q.refresh) { p.refresh = "1"; p._ = String(Date.now()); delete q.refresh; }
  return p;
}
// On-demand indexing is a Baidu Netdisk feature: files and folders a live
// window lists without an indexed row can be probed and committed one item at
// a time, while WebDAV keeps its inert rows until a scan reaches them.
function lbLiveIndexable(item) {
  if (!lbFrame().query.live) return false;
  const page = LB.page || {};
  const kind = page.source_kind || (item && item.source_kind) || "";
  if (kind !== "baidu") return false;
  return !(item && item.kind === "file" && /\.cue$/i.test(String(item.name || item.value || "")));
}
function lbLivePageIndexable() {
  const page = LB.page || {};
  if (!page.live) return false;
  if (page.source_kind) return page.source_kind === "baidu";
  return (page.items || []).some(it => it && it.source_kind === "baidu");
}
function lbLiveScopeKey() {
  const q = lbFrame().query;
  return q.live ? JSON.stringify([q.source_id || "", q.directory || ""]) : "";
}
function lbSyncLiveScope() {
  const scope = lbLiveScopeKey();
  if (scope === LB.liveScope) return;
  LB.liveScope = scope;
  LB.liveSel.clear();
}
function lbSelectionCount() {
  return LB.sel.size + LB.selAlbums.size + (lbFrame().query.live && lbLivePageIndexable() ? LB.liveSel.size : 0);
}
// An album card is selected as a whole group, keyed by the same artist+album
// pair the drill page queries with. JSON keeps titles containing separators
// from colliding, and the artist mode rides along so the server-side expansion
// matches the grouping the card was clicked under.
function lbAlbumKey(item) {
  return JSON.stringify([item.album ?? item.value ?? "", item.artist || ""]);
}
// The bulk counter says 首 for tracks, 张专辑 for whole albums, and both when a
// stale track selection rides into an album grid (and back).
function lbSelectedText() {
  const albums = LB.selAlbums.size, others = lbSelectionCount() - albums;
  if (albums && others) return lbT("libSelectedAlbumsTracks", { albums: I18n.number(albums), tracks: I18n.number(others) });
  if (albums) return lbT("libSelectedAlbums", { count: I18n.number(albums) });
  return lbT("libSelectedCount", { count: I18n.number(others) });
}
function lbLiveCheckbox(token, label) {
  const on = LB.liveSel.has(token);
  return `<label class="check" title="${esc(label)}"><input type="checkbox" data-change="lb-live-select" data-token="${esc(token)}" aria-label="${esc(label)}"${on ? " checked" : ""}${LB.indexing ? " disabled" : ""}><span class="box"></span></label>`;
}
async function lbIndexLive(sourceID, paths, directories) {
  if (LB.indexing) return null;
  if (!sourceID) { toast(lbT("libLiveIndexFailed"), "err"); return null; }
  const body = { source_id: sourceID };
  if (paths && paths.length) body.paths = paths;
  if (directories && directories.length) body.directories = directories;
  const scope = lbLiveScopeKey();
  LB.indexing = true;
  paintLibraryBrowserItems();
  try {
    const reply = (await api("POST", "/library/live/index", body, { timeout: 300000 })) || {};
    const ids = Array.isArray(reply.track_ids) ? reply.track_ids.filter(Boolean) : [];
    const failed = Number(reply.failed) || 0;
    LB.liveSel.clear();
    if (reply.truncated) toast(lbT("libLiveIndexTruncated", { count: I18n.number(ids.length) }), "warn");
    else if (failed > 0) {
      if (ids.length) toast(lbT("libLiveIndexPartial", { ok: I18n.number(ids.length), failed: I18n.number(failed) }), "warn");
      else toast(lbT("libLiveIndexFailed"), "err");
    } else if (!ids.length) toast(lbT("libLiveNoAudio"), "warn");
    if (ids.length && lbLiveScopeKey() === scope) {
      try { await refreshLibraryBrowser(); } catch (e) { /* the caller still owns the indexed ids */ }
    }
    return reply;
  } catch (e) {
    toast(e.message, "err");
    return null;
  } finally {
    LB.indexing = false;
    if (LB.page && $("#lb-body")) paintLibraryBrowserItems();
  }
}
async function lbResolveSelection() {
  const ids = [], seen = new Set();
  const add = id => { if (id && !seen.has(id)) { seen.add(id); ids.push(id); } };
  Array.from(LB.sel).forEach(add);
  if (LB.selAlbums.size) {
    // Album selections expand whole-album on the server; cards clicked under
    // different artist modes are sent per mode so each group matches the
    // grouping it was seen in.
    const byMode = new Map();
    LB.selAlbums.forEach(g => {
      const mode = g.mode || "";
      if (!byMode.has(mode)) byMode.set(mode, []);
      byMode.get(mode).push({ artist: g.artist, album: g.album });
    });
    for (const [mode, albums] of byMode) {
      try {
        const reply = await api("POST", "/library/select-albums", { albums, artist_mode: mode });
        (reply.track_ids || []).forEach(add);
      } catch (e) { toast(e.message, "err"); return null; }
    }
  }
  const q = lbFrame().query;
  if (q.live && lbLivePageIndexable() && LB.liveSel.size) {
    const paths = [], dirs = [];
    LB.liveSel.forEach(token => {
      if (token.startsWith("f:")) paths.push(token.slice(2));
      else if (token.startsWith("d:")) dirs.push(token.slice(2));
    });
    const sourceID = q.source_id || (LB.page && LB.page.source_id) || "";
    const reply = await lbIndexLive(sourceID, paths, dirs);
    if (!reply) return null;
    (reply.track_ids || []).forEach(add);
  }
  return ids;
}
const LB_RELATED = { drillKey: "", drillGroups: null, drillSeq: 0 };
// Grid tabs fill whole rows, so their page size follows the columns the mounted grid resolves
// to; list tabs keep the fixed size.
function lbPageSize(category) {
  const base = LB_PAGE_SIZES[category] || 24;
  return LB_GRIDS[category] ? gridPageSize(base, gridColumns(category, $(LB_GRIDS[category]))) : base;
}
/* A page is requested before its grid exists, so the count can be one row short or long. Once
   the grid is mounted its columns are known: rebuild the page once at that size. The flag keeps
   a window that is being dragged from firing a request per measured value. */
function lbAlignGrid(usedSize, rebuild) {
  const q = lbFrame().query, selector = LB_GRIDS[q.category];
  if (!selector || LB.gridAligning) return;
  // Without a real measurement (first paint, a DOM that hides computed styles) the base size
  // stays, so nothing is refetched on a guess.
  const columns = gridColumnCount($(selector));
  const size = gridPageSize(LB_PAGE_SIZES[q.category] || 24, columns);
  if (!columns || size === usedSize) return;
  // One rebuild per page and size: when the measurement still disagrees afterwards the layout is
  // unstable, and asking again would ping-pong requests against the server.
  const stamp = q.category + ":" + (q.offset || 0) + ":" + size;
  if (LB.gridAligned === stamp) return;
  LB.gridAligned = stamp;
  LB.gridAligning = true;
  Promise.resolve(rebuild(size)).finally(() => { LB.gridAligning = false; });
}
// Resize entry from app.js: the artists index re-slices locally, the album wall keeps its
// offset (the same albums stay in view) and only the page size changes.
function lbGridResized() {
  const q = lbFrame().query, selector = LB_GRIDS[q.category];
  if (!selector) return;
  const grid = $(selector);
  if (!grid) return;
  if (q.category === "artists" || q.category === "composers" || q.category === "genres") return paintArtistIndex();
  const size = gridPageSize(LB_PAGE_SIZES.albums, gridColumnCount(grid));
  if (size && size !== q.page_size) refreshLibraryBrowser();
}
const LB_ARTIST_TTL = 5 * 60 * 1000;
function lbIndexKey(composerKey, genreKey, artistKey) {
  return lbT(LB.artistMode === "composer" ? composerKey : LB.artistMode === "genre" ? genreKey : artistKey);
}
function lbState() {
  const category = S.libTab || "albums";
  if (!LB.states[category]) LB.states[category] = { frames: [{ get label() { return String((LIB_CATEGORIES.find(c => c[0] === category) || [category, category])[1]); }, query: category === "albums" ? lbDefaultAlbumsQuery() : { category, page: 1, page_size: 24, field: "all", sort: "name", direction: "asc", artist_mode: "album", q: "" } }] };
  return LB.states[category];
}
function lbFrame() { return lbState().frames.at(-1); }
// 面包屑折叠：段数超过 4 且未就地展开时，收起道路中段为「…」按钮（Fluent/Atlassian
// 同一口径：单行优先，从第二段起折叠），保留首段（所在视图/音乐源）与尾二段加当前段，
// 点「…」全量铺开、再点收回。纯计数判定，不做宽度测量——旧 WebView 一样准。
// 当前段是非按钮的 aria-current 文本（W3C APG 口径），不再用 disabled 按钮占位。
// 展开位记在分类状态上（每页签一份，快照往返自洽），路径增删时复位。
function lbCrumbsHtml(frames) {
  const open = !!lbState().crumbsOpen;
  const sep = '<span aria-hidden="true">/</span>';
  const last = frames.length - 1;
  const current = `<span class="btn ghost xs current" aria-current="page">${esc(frames[last].label)}</span>`;
  const seg = (f, i) => `<button class="btn ghost xs" data-act="lb-back" data-index="${i}">${esc(f.label)}</button>`;
  const more = (expanded, tip) => `<button class="btn ghost xs lb-crumbs-more" data-act="lb-crumbs-toggle" aria-expanded="${expanded}" title="${esc(lbT(tip))}" aria-label="${esc(lbT(tip))}">…</button>`;
  const body = frames.length > 4 && !open
    ? [seg(frames[0], 0), more(false, "libCrumbsExpand"), seg(frames[last - 2], last - 2), seg(frames[last - 1], last - 1), current].join(sep)
    : frames.map((f, i) => i === last ? current : seg(f, i)).join(sep)
      + (frames.length > 4 ? sep + more(true, "libCrumbsCollapse") : "");
  return `<nav class="lb-crumbs" aria-label="${esc(lbT("libBrowsePath"))}">${body}</nav>`;
}
// 阶段 D2c：屏幕壳的标记住在 packages/library/LibraryBrowser.svelte，主干按老名字
// 拿到的只是岛的宿主标签。<div> 换成自定义元素后布局不变——岛包的 :global 规则把
// 宿主设成 display:contents，.card.lb-browser 仍是 #view 的直接布局盒子。
// id="lb-island" 是 vm 侧的挂载接缝句柄：假 DOM 跑不了编译后的组件，
// experience.test.cjs 靠它把组件模板的等价物铺进宿主。
function shellLibraryBrowser() {
  return `<zephyr-library-browser id="lb-island"></zephyr-library-browser>`;
}
function lbOptions(options, value) {
  return options.map(([id, label]) => `<option value="${esc(id)}" ${String(value) === String(id) ? "selected" : ""}>${esc(label)}</option>`).join("");
}
function paintLibraryBrowserHeader() {
  const el = $("#lb-header"); if (!el) return;
  if (S.libTab === "playlists" && typeof playlistPageActive === "function" && playlistPageActive()) { playlistPageHeader(el); return; }
  if (S.libTab === "albums" && typeof albumPageActive === "function" && albumPageActive()) { albumPageHeader(el); return; }
  const frame = lbFrame(), q = frame.query, auxiliary = S.libTab === "playlists" || S.libTab === "favorites";
  // Live frames answer the source, not the index: search, sort, the recursive
  // switch and whole-list actions all describe indexed aggregates, so the
  // toolbar becomes a single hint instead of controls that would be ignored.
  const live = q.category === "folders" && !!q.live;
  const fields = {
    artists: [["all", lbT("libNameAlbums")], ["artist", lbT("libArtistName")]],
    albums: [["all", lbT("libAlbumArtist")], ["album", lbT("libAlbumName")], ["artist", lbT("artists")]],
    tracks: [["all", lbT("libAllMetadata")], ["title", lbT("libTrackName")], ["artist", lbT("artists")], ["album", lbT("albums")], ["genre", lbT("genres")], ["composer", lbT("composers")], ["year", lbT("years")], ["path", lbT("libFilePath")]],
    genres: [["genre", lbT("libGenreName")]], years: [["year", lbT("libDecadeYear")]], composers: [["composer", lbT("libComposerName")]], folders: [["path", lbT("libFolderPath")], ["title", lbT("libTrackName")]]
  };
  const categoryFields = fields[q.category] || [];
  if (!auxiliary && !categoryFields.some(([key]) => key === q.field)) q.field = categoryFields[0][0];
  const categorySorts = lbSortOptions(q.category);
  if (!auxiliary && !categorySorts.some(([key]) => key === q.sort)) {
    q.sort = categorySorts[0][0];
    q.direction = lbDefaultDirection(q.category, q.sort);
  }
  // The breadcrumb IS the title row: the first segment names the current view at
  // heading size, later segments are the drill path back to it. Auxiliary tabs
  // have no path to show and keep a plain title. On phones the toolbar collapses
  // further (CSS).
  const tabTitles = { albums: "libTabAlbums", artists: "libTabArtists", tracks: "libTabTracks", genres: "libTabGenres", years: "libTabYears", composers: "libTabComposers", folders: "libTabFolders" };
  const titleKey = S.libTab === "favorites" ? "libTabFavorites" : S.libTab === "playlists" ? "libTabPlaylists" : tabTitles[S.libTab] || "libTitle";
  const refreshBtn = `<div class="ph-actions"><button class="btn ghost sm" data-act="lib-refresh">${icon("refresh", 14)} ${esc(lbT("refresh"))}</button></div>`;
  const frames = lbState().frames;
  // 「打开文件夹」之后这一屏说的是目录，回到那张专辑得有个看得见的地方。按钮调
  // album-page-back，和浏览器返回键退的是同一层页面层，两条路不会各自漂移。
  const albumBack = S.libTab === "folders" && typeof navPageAlbum === "function" ? navPageAlbum() : null;
  const backRow = albumBack ? `<div class="lb-crumbs"><button class="btn ghost xs lb-back-album" data-act="album-page-back">${icon("chevL", 12)} ${esc(albumBack.album)}</button></div>` : "";
  const head = auxiliary
    ? `<div class="page-head"><div><h1>${icon("music", 20)} ${esc(lbT(titleKey))}</h1></div>${refreshBtn}</div>`
    : `<div class="page-head"><h1 class="lb-title-crumbs">${lbCrumbsHtml(frames)}</h1>${refreshBtn}</div>`;
  el.innerHTML = backRow + head
    + `${auxiliary ? `<div class="f-hint lb-note">${esc(lbT(S.libTab === "favorites" ? "libFavoritesNote" : "libPlaylistsNote"))}</div>` : `
    ${live ? `<div class="f-hint lb-note">${esc(lbT("libLiveNote"))}</div>` : `
    <div class="lb-toolbar toolbar${LB.searchOpen ? " search-open" : ""}">
      <label class="lb-scope">${esc(lbT("libSearchScope"))}<select class="inp" data-change="lb-field" aria-label="${esc(lbT("libSearchScope"))}">${lbOptions(categoryFields, q.field)}</select></label>
      <label class="lb-query">${esc(lbT("search"))}<zephyr-voice-field><input class="inp" type="search" id="lb-search" value="${esc(q.q)}" placeholder="${esc(lbT(q.category === "years" ? "libYearPlaceholder" : "libSearchPlaceholder"))}" aria-label="${esc(lbT("libSearch"))}"></zephyr-voice-field></label>
      <button class="btn lb-go" data-act="lb-search">${esc(lbT("search"))}</button>
      <button class="btn ghost lb-search-toggle" data-act="${LB.searchOpen ? "lb-search" : "lb-search-toggle"}" aria-expanded="${LB.searchOpen}" aria-label="${esc(lbT(LB.searchOpen ? "search" : "libSearchToggle"))}" title="${esc(lbT(LB.searchOpen ? "search" : "libSearchToggle"))}">${icon("search", 15)}</button>
      <label>${esc(lbT("libSort"))}<select class="inp" data-change="lb-sort" aria-label="${esc(lbT("libSortLabel"))}">${lbOptions(categorySorts, q.sort)}</select></label>
      ${q.sort === "random" ? `<button class="btn ghost" data-act="lb-reshuffle" aria-label="${esc(lbT("libReshuffle"))}">${icon("modeShuffle", 14)} ${esc(lbT("libReshuffle"))}</button>` : `<button class="btn ghost lb-direction" data-act="lb-direction" aria-label="${esc(lbT(q.direction === "asc" ? "libAscending" : "libDescending"))}" title="${esc(lbT(q.direction === "asc" ? "libAscending" : "libDescending"))}">${icon(q.direction === "asc" ? "arrowUp" : "arrowDown", 15)}</button>`}
      ${S.libTab === "artists" ? `<label>${esc(lbT("libArtistMode"))}<select class="inp" data-change="lb-artist-mode" aria-label="${esc(lbT("libArtistMode"))}">${lbOptions([["album", lbT("libAlbumArtistMode")], ["track", lbT("libTrackArtistMode")]], q.artist_mode)}</select></label>` : ""}
      ${q.category === "folders" && q.source_id && !live ? `<label class="lb-recursive"><input type="checkbox" data-change="lb-recursive" ${q.recursive ? "checked" : ""}>${esc(lbT("libRecursive"))}</label>` : ""}
    </div>`}
    ${(q.category === "artists" || q.category === "composers" || q.category === "genres") && frames.length === 1 ? lbArtistInitials(q) : ""}
    ${q.category === "years" ? `<div class="f-hint lb-note">${esc(lbT("libYearsNote"))}</div>` : ""}
    ${q.category === "tracks" && Object.prototype.hasOwnProperty.call(q, "album") && q.artist_mode === "album" && typeof favoriteAlbumButton === "function" ? `<div class="lb-note">${favoriteAlbumButton(q.artist, q.album)}</div>` : ""}
    <div class="lb-summary"><span id="lb-total" class="txt-faint"></span><div class="spacer"></div>${live || lbFrame().query.category === "albums" ? "" : `<button class="btn sm" data-act="lb-all" data-mode="playlist" ${LB.busy ? "disabled" : ""}>${esc(lbT("libAllToPlaylist"))}</button>`}${live || lbFrame().query.category === "albums" ? "" : `<button class="btn primary sm" data-act="lb-all" data-mode="play" ${LB.busy ? "disabled" : ""}>${esc(lbT("libAllPush"))}</button>`}</div>`}`;
}
function lbArtistInitials(q) {
  const counts = new Map(((LB.artist && LB.artist.initials) || []).map(x => [x.key, x.count]));
  const keys = ["", ..."ABCDEFGHIJKLMNOPQRSTUVWXYZ", "0-9", "#"];
  return `<div class="lb-initials lb-index-tiles" aria-label="${esc(lbT("libInitials"))}">${keys.map(initial => {
    const count = initial ? counts.get(initial) : 0;
    return `<button class="lb-index-tile ${String(q.initial || "") === initial ? "active" : ""}" data-act="lb-initial" data-initial="${initial}" aria-pressed="${String(q.initial || "") === initial}"><b>${initial || esc(lbT("all"))}</b>${count ? `<span>${I18n.number(count)}</span>` : ""}</button>`;
  }).join("")}</div><div class="f-hint lb-note">${esc(lbIndexKey("libComposerIndexNote", "libGenreIndexNote", "libArtistIndexNote"))}</div>`;
}
function lbArtistFiltered() {
  const q = lbFrame().query, initial = q.initial || "", text = String(q.q || "").trim().toLowerCase();
  return ((LB.artist && LB.artist.items) || []).filter(a => {
    if (initial && a.initial !== initial) return false;
    if (!text) return true;
    return String(a.name || "").toLowerCase().includes(text) || String(a.sort_key || "").includes(text);
  });
}
function lbArtistTile(a) {
  const name = a.name || lbT("unknownArtist");
  const mono = a.first_char && a.first_char !== "#" ? a.first_char : (a.initial || "?");
  return `<button class="lb-artist-tile" data-act="lb-artist-open" data-name="${esc(a.name)}"><span class="lb-artist-mono" aria-hidden="true">${esc(mono)}</span><strong class="truncate">${esc(name)}</strong><span class="hint">${esc(lbT("trackCount", { count: I18n.number(a.track_count) }))}</span></button>`;
}
function lbRestoreAnchor() {
  if (LB.restoreAnchor == null || !LB.page) return;
  const q = lbFrame().query, idx = LB.restoreAnchor - (q.offset || 0);
  LB.restoreAnchor = null;
  const items = document.querySelectorAll("#lb-body .lb-album, #lb-body .q-row");
  const el = items[idx]; if (el && el.scrollIntoView) el.scrollIntoView({ block: "nearest" });
}
async function refreshLibraryBrowser() {
  if (!$("#lb-header")) return;
  clearTimeout(LB.searchTimer);
  const seq = ++LB.request, tab = S.libTab;
  LB.busy = true; LB.page = null; LB.error = null;
  paintLibraryBrowserHeader();
  const q = lbFrame().query;
  q.page_size = lbPageSize(q.category);
  $("#global-search").value = q.q || "";
  S.search = q.q || "";
  if (tab === "playlists" && typeof playlistPageActive === "function" && playlistPageActive()) {
    LB.busy = true; LB.page = null; LB.error = null;
    paintLibraryBrowserHeader();
    $("#lb-body").innerHTML = empty("refresh", lbT("loading"), "", true);
    $("#lb-pages").innerHTML = "";
    return playlistPageLoad();
  }
  if (tab === "albums" && typeof albumPageActive === "function" && albumPageActive()) {
    LB.busy = true; LB.page = null; LB.error = null;
    paintLibraryBrowserHeader();
    $("#lb-body").innerHTML = empty("refresh", lbT("loading"), "", true);
    $("#lb-pages").innerHTML = "";
    return albumPageLoad();
  }
  $("#lb-body").innerHTML = empty("refresh", lbT("loading"), "", true);
  $("#lb-pages").innerHTML = "";
  if ((tab === "artists" || tab === "composers" || tab === "genres") && lbFrame().query.category === tab) return refreshArtistIndex(seq);
  if (tab === "favorites") {
    if (typeof refreshFavoriteLibrary === "function") return refreshFavoriteLibrary(seq);
    // favorites 切块后的 boot-kick 窗口：铺加载占位，收藏岛就位后重进本函数。
    // islandFavoritesReady 缺席属异常环境（岛包没加载成功），占位留着即可。
    $("#lb-body").innerHTML = empty("refresh", lbT("loading"), "", true);
    if (typeof islandFavoritesReady === "function") {
      islandFavoritesReady().then(() => { if (typeof refreshFavoriteLibrary === "function") return refreshFavoriteLibrary(seq); }, () => {});
    }
    return;
  }
  try {
    let result;
    if (tab === "playlists") result = await api("GET", "/playlists");
    else if (q.live) result = await api("GET", "/library/browse/live?" + new URLSearchParams(lbLiveParams(q)));
    else result = await api("GET", "/library/browse?" + new URLSearchParams(q));
    if (seq !== LB.request || S.view !== "library" || S.libTab !== tab) return;
    if (tab === "playlists") S.playlists = result || [];
    else {
      LB.page = result;
      // A live window has no total to clamp against: has_more answers paging.
      if (!result.live) {
        const last = Math.max(1, Math.ceil(result.total / result.page_size));
        if ((q.offset || 0) >= result.total && result.total > 0) {
          q.offset = (last - 1) * result.page_size; q.page = 1;
          return refreshLibraryBrowser();
        }
      }
    }
    LB.busy = false;
    paintLibraryBrowserHeader(); paintLibraryBrowserItems();
    const fq = lbFrame().query;
    if (fq.category === "tracks" && Object.prototype.hasOwnProperty.call(fq, "album") && fq.artist && fq.album) loadDrillRelated(fq.artist, fq.album);
  } catch (e) {
    if (seq !== LB.request || S.view !== "library") return;
    LB.busy = false; LB.error = e;
    libraryBrowserLanguageChanged();
  }
}
async function refreshArtistIndex(seq) {
  // The 作曲家 tab reuses the same index machinery against the composer build;
  // the 艺术家 tab follows its scope selector (album artist by default).
  const mode = S.libTab === "composers" ? "composer" : S.libTab === "genres" ? "genre" : (lbFrame().query.artist_mode || "album");
  if (LB.artist && LB.artistMode === mode && Date.now() - LB.artistAt < LB_ARTIST_TTL) {
    LB.busy = false; LB.artistPage = 1;
    paintLibraryBrowserHeader(); paintLibraryBrowserItems();
    return;
  }
  LB.artistLoading = true; LB.artistError = null;
  try {
    const data = await api("GET", "/library/artist-index?artist_mode=" + encodeURIComponent(mode));
    if (seq !== LB.request || S.view !== "library" || !["artists", "composers", "genres"].includes(S.libTab)) return;
    if (!data || !Array.isArray(data.items)) throw new Error("invalid artist index");
    LB.artist = data; LB.artistMode = mode; LB.artistAt = Date.now(); LB.artistPage = 1;
    LB.artistLoading = false; LB.busy = false;
    paintLibraryBrowserHeader(); paintLibraryBrowserItems();
  } catch (e) {
    if (seq !== LB.request || S.view !== "library") return;
    LB.artistLoading = false; LB.busy = false; LB.artistError = e;
    libraryBrowserLanguageChanged();
  }
}

function libraryBrowserLanguageChanged() {
  paintLibraryBrowserHeader();
  paintLibraryBrowserItems();
  const body = $("#lb-body");
  if (body && LB.busy) body.innerHTML = empty("refresh", lbT("loading"), "", true);
  else if (body && LB.error) body.innerHTML = empty("alert", lbT("loadFailed", { message: I18n.message(LB.error.data, LB.error.rawMessage || LB.error.message) }), `<button class="btn" data-act="lib-refresh">${esc(lbT("retry"))}</button>`, true);
}
function paintLibraryBrowserItems() {
  const body = $("#lb-body"); if (!body) return;
  if (S.libTab === "playlists" && typeof playlistPageActive === "function" && playlistPageActive()) { playlistPageItems(body); return; }
  if (S.libTab === "albums" && typeof albumPageActive === "function" && albumPageActive()) {
    albumPageItems(body);
    if (typeof ensureAlbumFavorites === "function") ensureAlbumFavorites();
    return;
  }
  if (S.libTab === "playlists") {
    const list = S.playlists.filter(p => hit(p.name));
    body.innerHTML = `<div class="acts mb8"><button class="btn primary sm" data-act="pl-new">${esc(lbT("libNewPlaylist"))}</button></div>` + (list.length ? `<div class="q-list pl-pagerless-list">${list.map(plRow).join("")}</div>` : empty("layers", lbT("libNoPlaylists"), "", true));
    return;
  }
  if (S.libTab === "favorites") {
    if (typeof paintFavoriteLibrary === "function") paintFavoriteLibrary();
    else if (typeof islandFavoritesReady === "function") {
      islandFavoritesReady().then(() => { if (S.libTab === "favorites" && typeof paintFavoriteLibrary === "function") paintFavoriteLibrary(); }, () => {});
    }
    return;
  }
  if ((S.libTab === "artists" || S.libTab === "composers" || S.libTab === "genres") && lbFrame().query.category === S.libTab) { paintArtistIndex(); return; }
  if (!LB.page) return;
  const p = LB.page;
  const live = !!p.live;
  lbSyncLiveScope();
  // A live window has no whole-library total; the count it can honestly show is
  // the raw entries already walked.
  $("#lb-total").textContent = live ? lbT("libLiveLoaded", { count: I18n.number(p.next_offset || 0) }) : lbT("libTotal", { count: I18n.number(p.total), tracks: I18n.number(p.total_tracks) });
  const q = lbFrame().query, cat = q.category;
  const albumDrill = cat === "tracks" && Object.prototype.hasOwnProperty.call(q, "album");
  const container = cat === "albums" ? "lb-albums" : "lb-list q-list";
  const items = p.items.map(lbItem).join("");
  const drillRelated = albumDrill && q.artist && q.album ? `<div id="lb-drill-related" class="lb-drill-related"></div>` : "";
  // The bulk bar drives indexed selections and Baidu live selections; WebDAV
  // live pages stay per-row inert until a scan reaches their files.
  const liveIndexable = live && lbLivePageIndexable();
  body.innerHTML = `${live && !liveIndexable ? "" : lbBulkBar()}` + drillRelated + (p.items.length ? `<div class="${container}">${items}</div>` : empty(live ? "folder" : "music", lbT(live ? "libLiveEmpty" : "libNoMusic"), live ? `<button class="btn ghost sm" data-act="lib-refresh">${esc(lbT("retry"))}</button>` : `<button class="btn ghost sm" data-act="settings-open" data-section="folders">${esc(lbT("libFolderSettings"))}</button>`, true));
  if (typeof ensureAlbumFavorites === "function") ensureAlbumFavorites();
  if (albumDrill && q.artist && q.album) paintDrillRelatedSlots(q.artist, q.album);
  $("#lb-pages").innerHTML = live ? lbLivePager(p) : lbServerPager(p);
  lbRestoreAnchor();
  lbAlignGrid(q.page_size, () => refreshLibraryBrowser());
}
function paintArtistIndex() {
  const body = $("#lb-body"); if (!body) return;
  if (LB.artistLoading) { body.innerHTML = empty("refresh", lbT("loading"), "", true); $("#lb-pages").innerHTML = ""; return; }
  if (LB.artistError) { body.innerHTML = empty("alert", lbT("loadFailed", { message: I18n.message(LB.artistError.data, LB.artistError.rawMessage || LB.artistError.message) }), `<button class="btn" data-act="lib-refresh">${esc(lbT("retry"))}</button>`, true); $("#lb-pages").innerHTML = ""; return; }
  if (!LB.artist) return;
  const items = lbArtistFiltered();
  const size = lbPageSize("artists");
  const pages = Math.max(1, Math.ceil(items.length / size));
  if (LB.artistPage > pages) LB.artistPage = pages;
  const start = (LB.artistPage - 1) * size, slice = items.slice(start, start + size);
  const composer = LB.artistMode === "composer", genre = LB.artistMode === "genre";
  $("#lb-total").textContent = lbT(composer ? "libComposerTotal" : genre ? "libGenreTotal" : "libArtistTotal", { count: I18n.number(LB.artist.total), matched: I18n.number(items.length) });
  body.innerHTML = slice.length ? `<div class="lb-artist-grid">${slice.map(lbArtistTile).join("")}</div>` : empty("music", lbT(composer ? "libNoComposers" : genre ? "libNoGenres" : "libNoArtists"), "", true);
  $("#lb-pages").innerHTML = lbArtistPager(LB.artistPage, pages, items.length, size);
  lbAlignGrid(size, () => paintArtistIndex());
}

function lbServerPager(p) {
  const size = p.page_size, pages = Math.max(1, Math.ceil(p.total / size));
  const offset = p.offset || (p.page - 1) * size, page = Math.floor(offset / size) + 1;
  const from = p.total ? offset + 1 : 0, to = Math.min(offset + size, p.total);
  const prev = Math.max(0, offset - size), next = Math.min((pages - 1) * size, offset + size);
  return `<div class="lb-pagination"><span class="lb-range">${esc(lbT("libPageRange", { from: I18n.number(from), to: I18n.number(to), total: I18n.number(p.total) }))}</span><div class="spacer"></div><button class="btn sm" data-act="lb-page" data-offset="0" ${page <= 1 ? "disabled" : ""}>${esc(lbT("firstPage"))}</button><button class="btn sm" data-act="lb-page" data-offset="${prev}" ${page <= 1 ? "disabled" : ""}>${esc(lbT("previousPage"))}</button><span class="lb-jump">${esc(lbT("pageNumber"))} <input class="inp" id="lb-page-num" type="number" min="1" max="${pages}" value="${page}" aria-label="${esc(lbT("jumpToPage"))}"> <span>${esc(lbT("pageOf", { pages: I18n.number(pages) }))}</span></span><button class="btn sm" data-act="lb-page-jump">${esc(lbT("jumpToPage"))}</button><button class="btn sm" data-act="lb-page" data-offset="${next}" ${page >= pages ? "disabled" : ""}>${esc(lbT("nextPage"))}</button><button class="btn sm" data-act="lb-page" data-offset="${(pages - 1) * size}" ${page >= pages ? "disabled" : ""}>${esc(lbT("lastPage"))}</button></div>`;
}
// lbLivePager walks raw-entry cursors: the previous step returns to the window
// before this one, "load more" continues at next_offset while has_more holds.
// Jumping to an arbitrary page is impossible without a total, and pretending
// otherwise would strand the reader in holes the cloud listing shifted into.
function lbLivePager(p) {
  const from = p.offset || 0, prev = Math.max(0, from - (p.page_size || 0));
  return `<div class="lb-pagination"><span class="lb-range">${esc(lbT("libLiveRange", { from: I18n.number(from + 1), to: I18n.number(p.next_offset || from) }))}</span><div class="spacer"></div><button class="btn sm" data-act="lb-live-prev" data-offset="${prev}" ${from <= 0 ? "disabled" : ""}>${esc(lbT("previousPage"))}</button><button class="btn sm" data-act="lb-live-more" ${p.has_more ? "" : "disabled"}>${esc(lbT("libLiveMore"))}</button></div>`;
}
function lbArtistPager(page, pages, total, size) {
  const from = total ? (page - 1) * size + 1 : 0, to = Math.min(page * size, total);
  return `<div class="lb-pagination"><span class="lb-range">${esc(lbT("libPageRange", { from: I18n.number(from), to: I18n.number(to), total: I18n.number(total) }))}</span><div class="spacer"></div><button class="btn sm" data-act="lb-artist-page" data-page="1" ${page <= 1 ? "disabled" : ""}>${esc(lbT("firstPage"))}</button><button class="btn sm" data-act="lb-artist-page" data-page="${page - 1}" ${page <= 1 ? "disabled" : ""}>${esc(lbT("previousPage"))}</button><span class="lb-jump">${esc(lbT("pageNumber"))} <input class="inp" id="lb-artist-page-num" type="number" min="1" max="${pages}" value="${page}" aria-label="${esc(lbT("jumpToPage"))}"> <span>${esc(lbT("pageOf", { pages: I18n.number(pages) }))}</span></span><button class="btn sm" data-act="lb-artist-jump">${esc(lbT("jumpToPage"))}</button><button class="btn sm" data-act="lb-artist-page" data-page="${page + 1}" ${page >= pages ? "disabled" : ""}>${esc(lbT("nextPage"))}</button><button class="btn sm" data-act="lb-artist-page" data-page="${pages}" ${page >= pages ? "disabled" : ""}>${esc(lbT("lastPage"))}</button></div>`;
}
function lbTrackRow(item, index) {
  const t = item.track;
  if (!t) return "";
  // Album + artist fill the wide-screen column; inside an album drill the album is
  // already the page header, and in a folder listing the path is what identifies a file.
  const q = lbFrame().query;
  const extra = q.category === "folders" ? (t.rel_path || "") : [q.album ? "" : t.album, t.artist].filter(Boolean).join(" · ");
  const actions = `<button class="btn xs ghost" data-act="lb-pick" data-index="${index}" data-mode="playlist" title="${esc(lbT("libAddPlaylist"))}">${icon("layers", 12)}<span class="btn-label">${esc(lbT("libAddPlaylistShort"))}</span></button><button class="btn xs primary" data-act="lb-pick" data-index="${index}" data-mode="play" ${t.decodable ? "" : "disabled"} title="${esc(lbT("libPush"))}">${icon("send", 12)}<span class="btn-label">${esc(lbT("libPushShort"))}</span></button>`;
  return trackRow(t, index, { isSelected: x => LB.sel.has(x.id), selectEvent: "lb-select", selectLabel: lbT("libSelectTrack"), unknownTitle: lbT("unknownTrack"), extra, actions, favorite: item.favorite === true });
}

function lbBulkBar() {
  const live = !!lbFrame().query.live, liveBa = live && lbLivePageIndexable();
  const n = lbSelectionCount(), deviceKey = PB && PB.deviceKey || "", available = !!availablePlaybackDevice(deviceKey),
    target = available ? playbackDeviceLabel(deviceKey) : "",
    hint = LB.indexing ? lbT("libLiveIndexing") : target ? lbT("libQueueTarget", { target }) : lbT(deviceKey ? "libQueueTargetUnavailable" : "libQueuePickDevice"),
    busy = LB.indexing ? " disabled" : "", disabled = available && !LB.indexing ? "" : " disabled";
  return `<div class="lb-bulk"><span class="b-cnt">${esc(lbSelectedText())}</span><span class="hint${target || LB.indexing ? "" : " warn"}">${esc(hint)}</span><span class="spacer"></span><button class="btn ghost xs" data-act="lb-bulk-page"${busy}>${esc(lbT("libSelectPage"))}</button>${live ? "" : `<button class="btn ghost xs" data-act="lb-bulk-filtered"${busy}>${esc(lbT("libSelectFiltered"))}</button>`}${n ? `<button class="btn xs" data-act="lb-bulk-enqueue"${disabled}>${esc(lbT("libEnqueue"))}</button><button class="btn xs" data-act="lb-bulk-next"${disabled}>${esc(lbT("libPlayNext"))}</button><button class="btn ghost xs" data-act="lb-bulk-replace"${disabled}>${esc(lbT("libReplaceQueue"))}</button>${lbFrame().query.category === "albums" ? "" : `<button class="btn ghost xs" data-act="lb-bulk-playlist"${busy}>${esc(lbT("libAddPlaylistShort"))}</button>`}<button class="btn ghost xs" data-act="lb-bulk-clear"${busy}>${esc(lbT("tcClearSelection"))}</button>` : ""}</div>`;
}
function lbBulkTarget() {
  const deviceKey = PB && PB.deviceKey || "";
  if (!availablePlaybackDevice(deviceKey)) {
    toast(lbT(deviceKey ? "libQueueTargetUnavailable" : "libQueuePickDevice"), "warn");
    if (typeof refreshPlayerBar === "function") refreshPlayerBar();
    return "";
  }
  return deviceKey;
}
async function lbBulkQueue(next, replace) {
  if (LB.indexing) return;
  const deviceKey = lbBulkTarget(); if (!deviceKey || !lbSelectionCount()) return;
  const ids = await lbResolveSelection(); if (!ids || !ids.length) return;
  const id = playbackNodeID(deviceKey);
  try {
    if (replace) await api("PUT", `/nodes/${enc(id)}/queue`, { track_ids: ids, position: 0, play_if_idle: true, device_key: deviceKey });
    else await api("POST", `/nodes/${enc(id)}/queue/batch`, { track_ids: ids, next: !!next, device_key: deviceKey });
    toast(lbT(replace ? "libQueueReplaced" : next ? "libQueuedNext" : "libQueued", { count: I18n.number(ids.length) }), "ok");
    await refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
}
function lbSelectPage() {
  if (LB.indexing) return;
  const q = lbFrame().query;
  if (q.category === "albums") {
    (LB.page?.items || []).forEach(item => {
      if (item.kind === "album") LB.selAlbums.set(lbAlbumKey(item), { album: item.album ?? item.value ?? "", artist: item.artist || "", mode: q.artist_mode || "" });
    });
    paintLibraryBrowserItems();
    return;
  }
  const liveBa = q.live && lbLivePageIndexable();
  (LB.page?.items || []).forEach(item => {
    if (item.track && item.track.decodable) LB.sel.add(item.track.id);
    else if (liveBa && item.kind === "file" && lbLiveIndexable(item)) LB.liveSel.add("f:" + item.value);
    else if (liveBa && item.kind === "folder" && lbLiveIndexable(item)) LB.liveSel.add("d:" + item.value);
  });
  paintLibraryBrowserItems();
}
async function lbSelectFiltered() {
  try {
    const q = { ...lbFrame().query };
    if (q.category === "albums") {
      const result = await api("GET", "/library/album-keys?" + new URLSearchParams(q));
      const groups = Array.isArray(result.albums) ? result.albums : [];
      groups.forEach(g => LB.selAlbums.set(JSON.stringify([g.album || "", g.artist || ""]), { album: g.album || "", artist: g.artist || "", mode: q.artist_mode || "" }));
      toast(lbT("libAlbumsSelectedFiltered", { count: I18n.number(LB.selAlbums.size) }), "ok");
      paintLibraryBrowserItems();
      return;
    }
    if (q.category === "folders") q.recursive = true;
    const result = await api("GET", "/library/select?" + new URLSearchParams(q));
    (result.track_ids || []).forEach(id => LB.sel.add(id));
    toast(lbT("libSelectedFiltered", { count: I18n.number(LB.sel.size) }), "ok");
    paintLibraryBrowserItems();
  } catch (e) { toast(e.message, "err"); }
}
function lbItemName(item) {
  const key = { artist: "unknownArtist", album: "unknownAlbum", genre: "unknownGenre", composer: "unknownComposer", year: "unknownYear", track: "unknownTrack" }[item.kind];
  // Empty entity values identify server-generated placeholders, not user metadata.
  const missing = item.kind === "year" ? item.year === 0 : item.kind === "track" ? item.track && !item.track.title : item.value === "";
  return missing && key ? lbT(key) : item.name || lbT(key || "unnamed");
}
function lbItem(item, index) {
  if (item.track) return lbTrackRow(item, index);
  if (item.kind === "album") return lbAlbumCard(item, index, lbItemName(item));
  if (item.kind === "file") return lbLiveFileRow(item, index);
  return lbEntityRow(item, index, lbItemName(item));
}
// lbLiveFileRow shows a file the cloud lists but the index has not catalogued
// yet. Baidu rows can be catalogued on demand (individually or from the bulk
// bar) so their actions stay live; WebDAV rows stay honest but inert until a
// scan reaches them.
function lbLiveFileRow(item, index) {
  const indexable = lbLiveIndexable(item);
  const hint = [item.size ? fmtBytes(item.size) : "", lbT(indexable ? "libLiveUnindexedOnDemand" : "libLiveUnindexed")].filter(Boolean).join(" · ");
  if (!indexable) {
    const title = esc(lbT("libLiveUnindexed"));
    const actions = `<button class="btn xs ghost" disabled title="${title}">${icon("layers", 12)}<span class="btn-label">${esc(lbT("libAddPlaylistShort"))}</span></button><button class="btn xs primary" disabled title="${title}">${icon("send", 12)}<span class="btn-label">${esc(lbT("libPushShort"))}</span></button>`;
    return `<div class="q-row lb-entity"><span class="lb-check-space"></span><span class="q-idx lb-entity-mark">${icon("music", 17)}</span><span class="q-info"><span class="q-title">${esc(item.name)}</span><span class="q-sub txt-faint">${esc(hint)}</span></span><span class="q-acts">${actions}</span></div>`;
  }
  const token = "f:" + item.value, on = LB.liveSel.has(token), disabled = LB.indexing ? " disabled" : "";
  const actions = `<button class="btn xs ghost" data-act="lb-pick" data-index="${index}" data-mode="playlist"${disabled} title="${esc(lbT("libAddPlaylist"))}">${icon("layers", 12)}<span class="btn-label">${esc(lbT("libAddPlaylistShort"))}</span></button><button class="btn xs primary" data-act="lb-pick" data-index="${index}" data-mode="play"${disabled} title="${esc(lbT("libPush"))}">${icon("send", 12)}<span class="btn-label">${esc(lbT("libPushShort"))}</span></button>`;
  return `<div class="q-row lb-entity${on ? " selected" : ""}">${lbLiveCheckbox(token, lbT("libSelectTrack"))}<span class="q-idx lb-entity-mark">${icon("music", 17)}</span><span class="q-info"><span class="q-title"><button class="lb-name" data-act="lb-pick" data-index="${index}" data-mode="play"${disabled}>${esc(item.name)}</button></span><span class="q-sub txt-faint">${esc(hint)}</span></span><span class="q-acts">${actions}</span></div>`;
}
/* Genre, year, composer, folder and source rows share the track row skeleton, so
   a mixed list (a folder of files and sub-directories) lines up in one grid. */
function lbEntityRow(item, index, name) {
  // In a live listing the counts and years indexed rows show do not exist yet;
  // the directory itself is the only truthful detail line.
  const live = !!lbFrame().query.live;
  const detail = live ? "" : [item.artist, lbT("trackCount", { count: I18n.number(item.track_count) }), item.album_count ? lbT("albumCount", { count: I18n.number(item.album_count) }) : "", item.kind === "year" ? "" : item.year || ""].filter(Boolean).join(" · ");
  const mark = item.initial ? esc(item.initial) : icon(item.kind === "folder" || item.kind === "source" ? "folder" : "music", 17);
  const liveFolder = live && item.kind === "folder" && lbLiveIndexable(item);
  const token = liveFolder ? "d:" + item.value : "", on = liveFolder && LB.liveSel.has(token);
  const disabled = liveFolder && LB.indexing ? " disabled" : "";
  const check = liveFolder ? lbLiveCheckbox(token, lbT("libSelectFolder")) : `<span class="lb-check-space"></span>`;
  const actions = `<button class="btn xs ghost" data-act="lb-pick" data-index="${index}" data-mode="playlist"${disabled} title="${esc(lbT("libAddPlaylist"))}">${icon("layers", 12)}<span class="btn-label">${esc(lbT("libAddPlaylistShort"))}</span></button><button class="btn xs primary" data-act="lb-pick" data-index="${index}" data-mode="play"${disabled} title="${esc(lbT("libPush"))}">${icon("send", 12)}<span class="btn-label">${esc(lbT("libPushShort"))}</span></button>`;
  return `<div class="q-row lb-entity${on ? " selected" : ""}">${check}<span class="q-idx lb-entity-mark">${mark}</span><span class="q-info"><span class="q-title"><button class="lb-name" data-act="lb-open" data-index="${index}">${esc(name)}</button></span><span class="q-sub txt-faint">${esc(detail)}</span></span><span class="q-acts">${actions}</span></div>`;
}
function lbGenreText(genre) {
  const names = typeof genreNames === "function" ? genreNames(genre) : String(genre || "").split(";").map(s => s.trim()).filter(Boolean);
  return [...new Set(names)].join(" / ");
}
function lbAlbumCard(item, index, name) {
  const album = item.album ?? item.value ?? "";
  const meta = [item.year > 0 ? String(item.year) : "", lbGenreText(item.genre), item.play_count > 0 ? lbT("libPlaysCount", { count: I18n.number(item.play_count) }) : "", item.source_count > 1 ? lbT("libAlbumSourcesCount", { count: I18n.number(item.source_count) }) : ""].filter(Boolean).join(" · ");
  const count = lbT("trackCount", { count: I18n.number(item.track_count) });
  const heart = typeof favoriteAlbumHeart === "function" ? favoriteAlbumHeart(item.artist, album, "lb-heart") : "";
  const artistName = artistLabel(item.artist || "");
  const artist = item.artist
    ? `<button class="lb-artist-link truncate" data-act="lb-artist-albums" data-name="${esc(item.artist)}" title="${esc(artistName)}">${esc(artistName)}</button>`
    : `<span class="hint truncate">${esc(lbT("unknownArtist"))}</span>`;
  const selKey = lbAlbumKey(item), selOn = LB.selAlbums.has(selKey);
  const selectLabel = esc(lbT("libSelectAlbum"));
  const check = `<label class="check lb-album-check" title="${selectLabel}"><input type="checkbox" data-change="lb-album-select" data-index="${index}" data-key="${esc(selKey)}" aria-label="${selectLabel}"${selOn ? " checked" : ""}${LB.indexing ? " disabled" : ""}><span class="box"></span></label>`;
  return `<article class="lb-album${selOn ? " selected" : ""}"><button class="lb-album-open" data-act="lb-open" data-index="${index}" data-album="${esc(name)}"><span class="lb-album-cover">${coverArt(name, item.artist, "lb-art", 30, item.cover_hash)}<span class="al-cnt mono">${esc(count)}</span></span><strong class="truncate">${esc(name)}</strong></button><div class="lb-album-line">${check}${artist}${heart}</div><div class="lb-album-meta-row"><div class="lb-album-meta hint truncate">${esc(meta)}</div><div class="lb-item-acts"><button class="btn xs ghost" data-act="lb-pick" data-index="${index}" data-mode="play" title="${esc(lbT("libPush"))}" aria-label="${esc(lbT("libPush"))}">${icon("send", 12)}</button></div></div></article>`;
}
function lbItemQuery(item) {
  const q = { ...lbFrame().query, category: "tracks", page: 1, offset: 0, q: "", initial: "", field: "all" };
  switch (item.kind) {
    case "artist": q.artist = item.value; q.category = "albums"; break;
    case "album": q.artist = item.artist || ""; q.album = item.album ?? item.value; break;
    case "genre": q.genre = item.value; q.category = "albums"; break;
    case "year":
      if (item.year_from) {
        q.year_from = item.year_from; q.year_to = item.year_to;
      } else {
        q.year = 0;
      }
      q.category = "albums";
      break;
    case "composer": q.composer = item.value; q.category = "albums"; break;
    case "source": case "folder":
      q.category = "folders"; q.source_id = item.source_id; q.directory = item.directory || ""; q.recursive = false;
      // A cloud source switches to the live listing; the flag rides the frame so
      // deeper levels stay live too. Live pages walk a raw cursor, not 1-based
      // pages, so the page counter and the recursive switch drop out.
      if (item.kind === "source" ? lbLiveKind(item.source_kind) : q.live) { q.live = "1"; delete q.page; delete q.recursive; } else delete q.live;
      break;
  }
  return q;
}
function lbDefaultAlbumsQuery() {
  return { category: "albums", page: 1, page_size: lbPageSize("albums"), field: "all", sort: "added", direction: lbDefaultDirection("albums", "added"), artist_mode: "album", q: "" };
}
async function openArtistAlbums(name) {
  if (!name) return;
  if (typeof albumPageReset === "function") albumPageReset();
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); S.libTab = "albums";
  const state = lbState();
  state.crumbsOpen = false; state.frames = [
    { get label() { return lbT("albums"); }, query: lbDefaultAlbumsQuery() },
    { label: name, query: { ...lbDefaultAlbumsQuery(), artist: name } },
  ];
  if (S.view === "library") return refreshLibraryBrowser();
  setView("library");
}
async function openLibraryAlbum(artist, album) {
  if (!album) return;
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); S.libTab = "albums";
  const state = lbState();
  state.crumbsOpen = false; state.frames = [
    { get label() { return lbT("albums"); }, query: lbDefaultAlbumsQuery() },
    { get label() { return album; }, query: { ...lbDefaultAlbumsQuery(), category: "tracks", artist: artist || "", album } },
  ];
  if (S.view === "library") return refreshLibraryBrowser();
  setView("library");
}
// The console's now-playing fields reuse the browse filters the library already
// serves, so a jump lands on the same album list a library drill would build.
function openAlbumDrill(label, extra) {
  if (typeof albumPageReset === "function") albumPageReset();
  clearTimeout(LB.searchTimer); LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); S.libTab = "albums";
  const state = lbState();
  state.crumbsOpen = false; state.frames = [
    { get label() { return lbT("albums"); }, query: lbDefaultAlbumsQuery() },
    { label, query: { ...lbDefaultAlbumsQuery(), ...extra } },
  ];
  if (S.view === "library") return refreshLibraryBrowser();
  setView("library");
}
function openLibraryArtist(name) {
  if (!name) return;
  // The console shows the track artist, so match on that column rather than the
  // album-level grouping the artists tab defaults to.
  openAlbumDrill(name, { artist: name, artist_mode: "track" });
}
function openLibraryGenre(name) { if (name) openAlbumDrill(name, { genre: name }); }
function openLibraryYear(value) {
  const year = Number(value);
  if (!Number.isInteger(year) || year < 1) return;
  openAlbumDrill(String(year), { year });
}
// relatedStripHTML renders mini album cards; the album modal reuses it.
function relatedStripHTML(list) {
  return `<div class="lb-related-row">` + list.map(a => {
    const artist = artistLabel(a.artist || "");
    return `<button class="lb-related-item" data-act="related-open" data-artist="${esc(a.artist)}" data-album="${esc(a.album)}" title="${esc([artist, a.album].filter(Boolean).join(" · "))}">${coverArt(a.album, a.artist, "rel-art", 14, a.cover_hash)}<span class="truncate">${esc(a.album)}</span></button>`;
  }).join("") + `</div>`;
}
function paintDrillRelatedSlots(artist, album) {
  const el = $("#lb-drill-related"); if (!el) return;
  const key = JSON.stringify([artist, album]);
  if (!LB_RELATED.drillGroups || LB_RELATED.drillKey !== key) return;
  const list = LB_RELATED.drillGroups;
  el.innerHTML = list.length ? `<span class="lb-related-label">${esc(lbT("relatedAlbums"))}</span>` + relatedStripHTML(list) : "";
}
async function loadDrillRelated(artist, album) {
  const key = JSON.stringify([artist, album]);
  if (LB_RELATED.drillKey === key && LB_RELATED.drillGroups) return paintDrillRelatedSlots(artist, album);
  const seq = ++LB_RELATED.drillSeq;
  let list;
  try { list = (await api("GET", "/library/related?artist=" + encodeURIComponent(artist) + "&album=" + encodeURIComponent(album) + "&limit=6")).items || []; }
  catch (e) { return; }
  if (seq !== LB_RELATED.drillSeq) return;
  LB_RELATED.drillKey = key; LB_RELATED.drillGroups = list;
  paintDrillRelatedSlots(artist, album);
}
async function libraryBrowserTab(tab) {
  if (!LIB_CATEGORIES.some(c => c[0] === tab) && !["playlists", "favorites"].includes(tab)) return;
  clearTimeout(LB.searchTimer); S.libTab = tab; LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear();
  if (typeof renderSidebarNav === "function") renderSidebarNav(true);
  await refreshLibraryBrowser();
}
// openLibraryTab is the sidebar entry for library categories and the two
// auxiliary tabs (favorites/playlists); it reuses the last in-page frame state.
async function openLibraryTab(tab) {
  if (!LIB_CATEGORIES.some(c => c[0] === tab) && !["playlists", "favorites"].includes(tab)) tab = "albums";
  if (typeof PLD !== "undefined") PLD.id = "";
  if (typeof albumPageReset === "function") albumPageReset();
  if (S.view === "library") return libraryBrowserTab(tab);
  S.libTab = tab;
  setView("library");
}
function libraryBrowserSearch(text) {
  lbFrame().query.q = text; lbFrame().query.page = 1;
  if (S.libTab === "playlists") { paintLibraryBrowserItems(); return; }
  if (S.libTab === "artists" && lbFrame().query.category === "artists" && LB.artist) { LB.artistPage = 1; paintLibraryBrowserItems(); return; }
  clearTimeout(LB.searchTimer);
  LB.searchTimer = setTimeout(() => refreshLibraryBrowser(), 300);
}
async function lbPick(item, mode) {
  if (LB.indexing) return;
  let ids = [];
  const label = item ? lbItemName(item) : lbT("libAllResults");
  if (item && item.track) ids = [item.track.id];
  else if (item && lbFrame().query.live && lbLiveIndexable(item)) {
    const q = lbFrame().query;
    const sourceID = item.source_id || q.source_id || (LB.page && LB.page.source_id) || "";
    const paths = item.kind === "file" ? [item.value] : [];
    const directories = item.kind === "folder" ? [item.value] : [];
    if (!paths.length && !directories.length) return;
    const reply = await lbIndexLive(sourceID, paths, directories);
    if (!reply) return;
    ids = (reply.track_ids || []).filter(Boolean);
    if (!ids.length) return;
  } else {
    const q = item ? lbItemQuery(item) : { ...lbFrame().query };
    if (q.category === "folders") q.recursive = true;
    const result = await api("GET", "/library/select?" + new URLSearchParams(q));
    ids = result.track_ids || [];
  }
  if (!ids.length) { toast(lbT("libNoDecodable"), "warn"); return; }
  if (mode === "playlist") await openPlPicker(ids);
  else await openPushPicker({ trackIDs: ids, track: item && item.track, label });
}
Object.assign(ACT, {
  "lb-open": ds => {
    if (LB.busy) return;
    const item = LB.page.items[Number(ds.index)];
    if (!item || item.track) return;
    if (item.kind === "album" && typeof openAlbumPage === "function") return openAlbumPage(item.artist || "", item.album ?? item.value ?? "");
    lbState().frames.push({ get label() { return lbItemName(item); }, query: lbItemQuery(item) });
    lbState().crumbsOpen = false;
    return refreshLibraryBrowser();
  },
  "lb-back": ds => { const st = lbState(); st.frames.splice(Number(ds.index) + 1); st.crumbsOpen = false; return refreshLibraryBrowser(); },
  "lb-crumbs-toggle": () => { const st = lbState(); st.crumbsOpen = !st.crumbsOpen; paintLibraryBrowserHeader(); },
  "lb-page": ds => { if (LB.busy) return; const q = lbFrame().query; q.offset = Math.max(0, Number(ds.offset) || 0); q.page = 1; LB.restoreAnchor = q.offset; return refreshLibraryBrowser(); },
  "lb-direction": () => { const q = lbFrame().query; q.direction = q.direction === "asc" ? "desc" : "asc"; q.page = 1; q.offset = 0; return refreshLibraryBrowser(); },
  "lb-search-toggle": () => {
    LB.searchOpen = true;
    paintLibraryBrowserHeader();
    $("#lb-search")?.focus();
  },
  "lb-reshuffle": () => { const q = lbFrame().query; q.seed = lbSeed(); q.page = 1; q.offset = 0; return refreshLibraryBrowser(); },
  "lb-initial": ds => {
    const q = lbFrame().query; q.initial = ds.initial; q.page = 1; q.offset = 0;
    if (S.libTab === "artists" && q.category === "artists" && LB.artist) { LB.artistPage = 1; paintLibraryBrowserHeader(); paintLibraryBrowserItems(); return; }
    return refreshLibraryBrowser();
  },
  "lb-artist-page": ds => { LB.artistPage = Math.max(1, Number(ds.page) || 1); paintLibraryBrowserItems(); },
  "lb-artist-jump": () => {
    const items = lbArtistFiltered(), pages = Math.max(1, Math.ceil(items.length / lbPageSize("artists")));
    const n = Math.max(1, Math.min(pages, Number($("#lb-artist-page-num")?.value) || 1));
    LB.artistPage = n; paintLibraryBrowserItems();
  },
  "lb-page-jump": () => {
    if (!LB.page) return;
    const pages = Math.max(1, Math.ceil(LB.page.total / LB.page.page_size));
    const n = Math.max(1, Math.min(pages, Number($("#lb-page-num")?.value) || 1));
    const q = lbFrame().query; q.offset = (n - 1) * LB.page.page_size; q.page = 1; LB.restoreAnchor = q.offset;
    refreshLibraryBrowser();
  },
  "lb-artist-open": ds => {
    const kind = LB.artistMode === "composer" ? "composer" : LB.artistMode === "genre" ? "genre" : "artist";
    const q = lbItemQuery({ kind, value: ds.name || "" });
    lbState().frames.push({ label: ds.name || lbT(kind === "composer" ? "unknownComposer" : kind === "genre" ? "unknownGenre" : "unknownArtist"), query: q });
    lbState().crumbsOpen = false;
    return refreshLibraryBrowser();
  },
  "lb-artist-albums": ds => openArtistAlbums(ds.name || ""),
  "related-open": ds => typeof openAlbumPage === "function" ? openAlbumPage(ds.artist || "", ds.album || "") : openLibraryAlbum(ds.artist || "", ds.album || ""),
  "lb-search": () => {
    lbFrame().query.q = $("#lb-search").value; lbFrame().query.page = 1; lbFrame().query.offset = 0;
    if (S.libTab === "artists" && lbFrame().query.category === "artists" && LB.artist) { LB.artistPage = 1; paintLibraryBrowserItems(); return; }
    return refreshLibraryBrowser();
  },
  "lb-pick": ds => { if (!LB.busy && !LB.indexing) return lbPick(LB.page.items[Number(ds.index)], ds.mode); },
  "lb-all": ds => { if (!LB.busy && LB.page) return lbPick(null, ds.mode); },
  "lb-bulk-page": () => { if (!LB.busy && !LB.indexing) lbSelectPage(); },
  "lb-bulk-filtered": () => { if (!LB.busy) return lbSelectFiltered(); },
  "lb-bulk-enqueue": () => lbBulkQueue(false, false),
  "lb-bulk-next": () => lbBulkQueue(true, false),
  "lb-bulk-replace": () => lbBulkQueue(false, true),
  "lb-bulk-playlist": async () => {
    if (LB.busy || LB.indexing || !lbSelectionCount()) return;
    const ids = await lbResolveSelection();
    if (ids && ids.length) return openPlPicker(ids);
  },
  "lb-bulk-clear": () => { if (LB.indexing) return; LB.sel.clear(); LB.liveSel.clear(); LB.selAlbums.clear(); paintLibraryBrowserItems(); },
  "lb-live-more": () => { if (LB.busy || !LB.page) return; lbFrame().query.offset = Number(LB.page.next_offset) || 0; return refreshLibraryBrowser(); },
  "lb-live-prev": ds => { if (LB.busy) return; lbFrame().query.offset = Math.max(0, Number(ds.offset) || 0); return refreshLibraryBrowser(); }
});
// The reload button on a live frame means "ask the source again", so it bypasses
// the short directory window on the way to app.js's shared libRefresh handler.
const lbLibRefresh = ACT["lib-refresh"];
ACT["lib-refresh"] = () => { const fq = lbFrame().query; if (fq.live) fq.refresh = "1"; return lbLibRefresh(); };
Object.assign(CHG, {
  "lb-select": el => { const id = el.dataset.id; if (!id) return; if (el.checked) LB.sel.add(id); else LB.sel.delete(id); paintLibraryBrowserItems(); },
  "lb-live-select": el => {
    if (LB.indexing) return;
    const token = el.dataset.token; if (!token) return;
    if (el.checked) LB.liveSel.add(token); else LB.liveSel.delete(token);
    paintLibraryBrowserItems();
  },
  "lb-album-select": el => {
    if (LB.indexing) return;
    const key = el.dataset.key; if (!key) return;
    if (el.checked) {
      const item = LB.page && LB.page.items && LB.page.items[Number(el.dataset.index)];
      LB.selAlbums.set(key, { album: item ? item.album ?? item.value ?? "" : "", artist: item && item.artist || "", mode: lbFrame().query.artist_mode || "" });
    } else LB.selAlbums.delete(key);
    paintLibraryBrowserItems();
  },
  "lb-field": el => { lbFrame().query.field = el.value; lbFrame().query.page = 1; lbFrame().query.offset = 0; return refreshLibraryBrowser(); },
  "lb-sort": el => {
    const q = lbFrame().query, sort = el.value;
    if (sort !== q.sort) q.direction = lbDefaultDirection(q.category, sort);
    q.sort = sort;
    if (sort === "random" && !q.seed) q.seed = lbSeed();
    q.page = 1; q.offset = 0;
    return refreshLibraryBrowser();
  },

  "lb-recursive": el => { lbFrame().query.recursive = el.checked; lbFrame().query.page = 1; lbFrame().query.offset = 0; return refreshLibraryBrowser(); },
  "lb-artist-mode": el => { const state = lbState(); state.frames.splice(1); state.frames[0].query.artist_mode = el.value; state.frames[0].query.page = 1; state.frames[0].query.offset = 0; LB.artistAt = 0; LB.artistPage = 1; return refreshLibraryBrowser(); },
  "lb-artist-mode": el => { const state = lbState(); state.frames.splice(1); state.frames[0].query.artist_mode = el.value; state.frames[0].query.page = 1; state.frames[0].query.offset = 0; LB.artistAt = 0; LB.artistPage = 1; return refreshLibraryBrowser(); }
});
document.addEventListener("keydown", e => {
  if (e.target.id === "lb-search" && e.key === "Enter") { e.preventDefault(); ACT["lb-search"](); }
  if (e.target.id === "lb-page-num" && e.key === "Enter") { e.preventDefault(); ACT["lb-page-jump"](); }
  if (e.target.id === "lb-artist-page-num" && e.key === "Enter") { e.preventDefault(); ACT["lb-artist-jump"](); }
});
document.addEventListener("input", e => { if (e.target.id === "lb-search") lbFrame().query.q = e.target.value; });

/* ---------- 阶段 D2c：契约发布 ----------
   迁移前这份引擎是 index.html 直接加载的 classic 脚本，顶层名字对主干天然可见；
   并入岛包后它是模块作用域，主干仍按老名字调用的那一批符号必须挂回 globalThis
   （与 D3 岛里 globalThis.controllerT = … 同一手法，见 host.js 的反向说明）。
   名单口径 = 引擎之外还在引用它的地方：assets/app.js（视图渲染、播放条、专辑页）、
   packages/favorites/engine.js（同包内的收藏引擎）、assets/experience.js（换语言重绘），
   以及 internal/web 的
   vm harness 与跨层契约里钉住的名字。vm 侧不依赖这段（假 DOM 里它本就是全局绑定），
   classic 侧也没有任何同名声明，两处都不会互相遮蔽。
   新增对外符号就加进这张表；漏掉的名字会立刻在 e2e/library.spec.js 的屏级断言
   和 internal/web 的 harness 里报出来。 */
Object.assign(globalThis, {
  lbT, LIB_CATEGORIES, LB, LB_PAGE_SIZES, LB_GRIDS, lbDefaultDirection, lbLiveKind,
  lbAlbumKey, lbSelectedText, lbResolveSelection, lbPageSize, lbAlignGrid, lbGridResized,
  lbState, lbFrame, shellLibraryBrowser, paintLibraryBrowserHeader, refreshLibraryBrowser,
  libraryBrowserLanguageChanged, paintLibraryBrowserItems, paintArtistIndex, lbTrackRow,
  lbBulkBar, lbSelectPage, lbSelectFiltered, lbItem, lbAlbumCard, lbItemQuery,
  lbDefaultAlbumsQuery, openArtistAlbums, openLibraryAlbum, openLibraryArtist,
  openLibraryGenre, openLibraryYear, libraryBrowserTab, openLibraryTab,
  libraryBrowserSearch, lbPick
});
