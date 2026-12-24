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
    toast(fvT(saved ? (identity.kind === "track" ? "favTrackSaved" : "favAlbumSaved") : "favRemoved"), "ok");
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
  root.innerHTML = `<div class="fav-heading">${favoriteTabs(FV.kind, "favorite-library-kind")}<label class="fav-query">${esc(fvT("favSearch"))}<input class="inp" type="search" id="fav-search" data-voice value="${esc(lbFrame().query.q)}" placeholder="${esc(fvT("favSearchPlaceholder"))}"></label><button class="btn sm" data-act="favorite-search">${esc(fvT("search"))}</button><span class="hint">${esc(fvT("favCount", { count: I18n.number(p.total) }))}</span>${FV.kind === "track" ? `<button class="btn sm" data-act="favorite-push-all" ${p.total ? "" : "disabled"}>${icon("send", 14)} ${esc(fvT("favPushAll"))}</button>` : ""}</div>` +
    (FV.kind === "track" ? favBulkBar() : "") +
    (p.items.length ? (FV.kind === "album" ? `<div class="lb-albums">${p.items.map((item, index) => favoriteAlbumCard(item, index)).join("")}</div>` : `<div class="fav-list">${p.items.map((item, index) => favoriteRow(item, index, "library")).join("")}</div>`) : empty("heart", fvT(lbFrame().query.q ? "favNoMatches" : "favEmpty"), "", true));
  const pages = Math.max(1, Math.ceil(p.total / p.page_size));
  $("#lb-pages").innerHTML = `<div class="lb-pagination"><span>${esc(fvT("pageItems", { page: I18n.number(p.page), pages: I18n.number(pages), count: I18n.number(p.total) }))}</span><button class="btn sm" data-act="lb-page" data-page="${p.page - 1}" ${p.page <= 1 ? "disabled" : ""}>${esc(fvT("previousPage"))}</button><button class="btn sm" data-act="lb-page" data-page="${p.page + 1}" ${p.page >= pages ? "disabled" : ""}>${esc(fvT("nextPage"))}</button></div>`;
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
