// 阶段 D2c 子轮一（方案 §5 packages/control、§7 迁移纪律）：播放器控制台的屏幕簇，
// 自 internal/web/assets/app.js 的 PLAYER CONSOLE 段（原 3607–5492 区段）逐字迁入。
// 形态照抄收藏轮先例（packages/favorites/engine.js）：这块岛没有自己的壳——全屏 modal
// 由主干 openModal 铺出，岛包只带走开屏与绘制引擎：openPlayer/playerShell、
// paintPlayerLive、队列虚拟视口与拖排（paintQueueViewport 与 queueDrag 系）、加轨面板
// （plyAdd 系/paintPlayerAdd 系）、交接面板（plyHandoff*）、睡眠定时（sleepPopoverHtml、
// paintSleepPopover、closeSleepPopovers、sleepSet、sleepCancel）与它们私有的小工具。
//
// 两条硬约束，改动前先读：
//  1. 本文件不得出现 import / export。internal/web 的 vm harness（player-bar、
//     connection-banner、topology、terminal-center、favorites、album-bulk 等 .test.cjs，
//     经 vm-assets.cjs 的 ISLAND_SOURCES 以 "control-player.js" 之名）仍旧把源码整段
//     vm.runInContext 进假 DOM 里跑真引擎，模块语法会让它们全部退化成桩。岛包一侧自
//     island-player 切块先行件起由 shells/web/player.js 以 `import "../../packages/control/player.js"`
//     的纯副作用形式单独成岛（无壳岛，不进 ISLANDS 注册表），打成 /dist/island-player.js，
//     islands.js 求值即动态导入它；Rollup 只把它平铺进该岛自己的模块作用域。
//  2. 主干符号继续按自由标识符调用，绝不快照成本地绑定：$、$$、esc、enc、api、toast、
//     S、PB、PLY、QD、ACT、CHG 与 openModal/empty/icon/meter/badge/codecMark/fmtDur/
//     clamp/p2/appT/appH/appN/appFixed/trackIndex/genreNames/coverArt/trackGroupArtist/
//     confirmDlg/playStop 等工具，selectPlayerBar/refreshPlayerBar/paintPlayerBar/
//     playerBarConnected/playbackNodeID/playbackDeviceKey/playbackDeviceLabel/
//     availablePlaybackDevice/requirePlaybackDevice/invalidateDeviceInventory 等播放条
//     符号，devicePopoverHtml/volumePopoverHtml/pbModeShell/paintModePopover/
//     plyRadioShell/paintRadioBtn/radioToggle/plyRadioNoteShell/paintRadioNote（队列操作条
//     的随意听开关簇）、
//     paintDeviceMenu（播放条与控制台共用的 dock 浮层），poll/stopPoll 与 PLY_FX_POLL_MS
//     （主干的通用轮询调度器与频谱别名，阶段 D2c 子轮二起被 plyFxPollStart 使用），
//     plyFxStart/plyFxStop/plyFxMarkIdle/plyFxClearSpectrum/plyFxApplySpectrum/
//     loadPlayerEQ/paintPlayerEQ/paintEqToggle/eqEnabledFor（范围外的频谱别名转发器与 EQ 簇），
//     queueMove/queueJump/queueRemove/queueClear/queuePosition/newAddWindow/openPlNew/
//     openLibraryArtist/openLibraryAlbum/openLibraryGenre/openLibraryYear（主干与曲库岛
//     发布的取数入口）等。classic 脚本的顶层 const 是全局词法绑定、function 声明是
//     globalThis 属性，defer 的岛模块在同一全局环境里调用时解析得到；因此本文件 body
//     与迁移前逐字相同，harness 事后重写 `api = …`、`refreshPlayerBar = async () => {}`
//     依旧生效——不要在文件顶部把它们快照成本地绑定。
//
// 范围外（本子轮不动，去向见轮次报告）：
//  - 频谱宿主段：阶段 D2c 子轮二把 plyFxPollStart / refreshPlayerSpectrum 迁入本文件
//    （见 openPlayer 之后的迁移说明），其余部分仍留 app.js——SpectrumFx.init 与
//    PLY_FX_* 别名表现在收在主干的 plyFxHostBind() 里，由 islands.js 在引擎入包后调用；
//    29 个 plyFx* 转发器原样留主干（延迟求值，本就是控制台对外的稳定表面）。本文件对
//    plyFxStart/plyFxStop 等的调用按约束 2 走自由标识符。
//  - 引擎正文 packages/core/spectrum.js 一字未改，只是从 /spectrum.js 经典资产改由本岛包
//    携带；它同样禁止 import/export（vm harness 整段求值，见 vm-assets.cjs）。
//  - EQ 面板簇（EQ_FREQ…eqSyncControls 及其 ply-eq / ply-peq 系 ACT、CHG 键）留在 app.js。
//  - 设备事件流调度与单飞竞态守卫（PB 状态机，app.js ~1337–1837）留在主干：共享状态
//    const PLY 与 const QD 因此留在主干声明（设备事件流的队列写回守卫直接读 QD.on/
//    QD.until），本文件按引用读写同一对象；newAddWindow 被主干 PLY 初始化在顶层求值，
//    也必须留在主干。
//  - openPushPicker push picker 留在 app.js（后续子轮）。
//  - .pop 浮层的定位与外点关闭 document 监听被播放条（pb-*）与控制台共用，留在主干。
//
// 队列点按跳播/拖排的 document 监听与播放屏的 ply 系与 sleep 系 ACT 键、
// ply-seek、ply-volume、ply-add-sel CHG 键随簇一起迁到本文件尾部注册（收藏轮同一轴）。
// 词条不迁：appT/appH/I18n.t 的 m 系/ply 系/sleep 系/eq 系键仍走主干词典（F4 约定），
// scripts/i18n-deadkeys.cjs 的语料根已覆盖 frontend/packages，i18n.test.cjs 的活键
// 扫描把本文件列进清单。守卫同步点在 act-consistency（islandDirs 已含 packages/control，
// DYNAMIC_SITES 新增本文件 plyDrill 的插值站点）、style-guard（同目录类名扫描）、
// pwa.test（岛包必须带上本引擎与代表 ACT 键）、vm-assets.cjs 的 ISLAND_SOURCES，
// 以及 index.html 与 sw.js 的出屏清单（本引擎不是 classic 资产，两处都不需要动）。
// 屏幕级 DOM 契约（#ply-* 结构、队列虚拟窗口与拖排、加轨分页、交接、睡眠浮层）由
// e2e/player.spec.js 钉住：它先对 classic 实现跑绿，再对岛实现跑绿，迁包后断言零改动。
"use strict";

// The 单曲 tab no longer pulls the whole /tracks dump: it walks a paged
// browse window (ADD_PAGE_SIZE rows per page) that only fills when the panel
// is opened, plus a debounced server-side search. The window state lives on
// PLY.addWin so a re-open or a library change can invalidate it wholesale.
const ADD_PAGE_SIZE = 200;

/* 阶段 D2c 子轮一：ADD_PAGE_SIZE 与加轨分页窗口注释随 plyAddLoad 迁入本文件上方；
   newAddWindow 与 const PLY（app.js）被主干频谱宿主段、EQ 簇与 ACT/CHG 共享，留在主干，
   此处按自由标识符使用（约束 2）。 */

async function openPlayer(deviceKey) {
  PLY.dragging = false; PLY.volDrag = false; PLY.seekPending = 0; PLY.volPending = 0; PLY.addOpen = false; PLY.addTab = "tracks"; PLY.addBusy = false; PLY.addSel = new Set(); PLY.handoffOpen = false; PLY.handoffBusy = false; PLY.qFull = false;
  clearTimeout(PLY.addTimer); PLY.addWin = newAddWindow();
  PLY.qRange = { from: 0, to: 0 }; PLY.qRowH = 0; PLY.qCur = ""; PLY.qData = null;
  openModal(`${icon("sliders", 18)} ${appH("m864")}`, `<div id="ply-body" class="ply-body">${empty("refresh", appT("m865"), "", true)}</div>`, "", {
    fullscreen: true,
    onClose: () => { plyFxStop(); if (PLY.deviceKey === deviceKey) { PLY.deviceKey = ""; PLY.nodeId = ""; } }
  });
  PLY.deviceKey = deviceKey; PLY.nodeId = playbackNodeID(deviceKey); PLY.eq = null;
  const root = $("#ply-body");
  await selectPlayerBar(deviceKey);
  if (!S.playlists.length) await loadAddPlaylists();
  if ($("#ply-body") !== root || PLY.deviceKey !== deviceKey) return;
  root.innerHTML = playerShell();
  plyFxStart();
  plyFxPollStart();
  PLY.qHtml = "";
  const queueHost = $("#ply-qlist");
  if (queueHost && typeof queueHost.addEventListener === "function") {
    queueHost.addEventListener("scroll", () => {
      if (PLY.deviceKey !== deviceKey) return;
      const repaint = () => {
        PLY.qRaf = 0;
        if (PLY.deviceKey !== deviceKey || !PLY.qData || !$("#ply-qlist")) return;
        paintQueueViewport(queueHost, deviceKey, PLY.qData.q, PLY.qData.connected, false, true);
      };
      if (typeof requestAnimationFrame === "function" && !PLY.qRaf) PLY.qRaf = requestAnimationFrame(repaint);
      else if (!PLY.qRaf) repaint();
    }, { passive: true });
  }
  paintPlayerLive();
  if (PLY.eqOpen) loadPlayerEQ();
}
function playerShell() {
  const deviceKey = PLY.deviceKey, id = PLY.nodeId;
  // 未播放尾段为空时按钮直接呈现「清空全部」（含当前曲目，标红提示）；paintPlayerLive
  // 每次队列变化会重画，开屏这一下只是让首帧就是对的。
  const clearAll = queueClearAllMode(deviceKey);
  return `<div class="ply">
    <canvas id="ply-fx" class="ply-fx" aria-hidden="true"></canvas>
    <div class="ply-main">
    <section class="ply-now" aria-label="${appH("m864")}">
      <div id="ply-cover" class="ply-cover"></div>
      <div class="ply-meta">
        <div class="ply-heading">
          <div class="ply-heading-text">
            <div class="ply-title" id="ply-title">—</div>
            <div class="ply-artist truncate" id="ply-artist"></div>
          </div>
          <div class="ply-fav">${typeof favoritePlayerShell === "function" ? favoritePlayerShell("ply") : ""}</div>
        </div>
        <div class="ply-album" id="ply-album"></div>
        <div class="ply-tags" id="ply-tags"></div>
        <div class="ply-badges" id="ply-badges" role="status"></div>
        <div id="ply-buffer"></div>
      </div>
    </section>
    <section class="ply-queue-col${PLY.qFull ? " q-full" : ""}" id="ply-queue-col" aria-label="${appH("m869")}">
    <div class="sec-head">
      <button type="button" class="sec-title ply-q-toggle${PLY.qFull ? " active" : ""}" id="ply-q-title" data-act="ply-q-fullscreen" aria-expanded="${PLY.qFull}" title="${appH(PLY.qFull ? "plyQCollapse" : "plyQExpand")}">${icon("layers", 16)} ${appH("m869")} <span class="txt-faint" id="ply-qcnt"></span><span class="ply-q-exp-ic" aria-hidden="true">${icon(PLY.qFull ? "collapse" : "expand", 14)}</span></button>
      <div class="spacer"></div>
      <button class="btn xs ghost ${PLY.addOpen ? "active" : ""}" id="ply-add-toggle" data-act="ply-add-toggle" aria-controls="ply-add" aria-expanded="${PLY.addOpen}">${icon(PLY.addOpen ? "minus" : "plus", 12)} ${appH("m870")}</button>
      <button class="btn xs ghost" id="ply-handoff-toggle" data-act="ply-handoff-toggle" aria-controls="ply-handoff" aria-expanded="false">${icon("send", 12)} ${appH("plyHandoff")}</button>
      <button class="btn xs ghost" id="ply-save" data-act="ply-save">${icon("layers", 12)} ${appH("m871")}</button>
      ${plyRadioShell(deviceKey)}
      <button class="btn xs ghost${clearAll ? " danger" : ""}" id="ply-clear" data-act="ply-clear" data-id="${esc(deviceKey)}" title="${appH(clearAll ? "plyClearAllTitle" : "plyClearTitle")}" aria-label="${appH(clearAll ? "plyClearAllTitle" : "plyClearTitle")}">${icon("trash", 12)} ${appH(clearAll ? "plyClearAll" : "m872")}</button>
    </div>
    ${plyRadioNoteShell()}
    <div id="ply-handoff" class="ply-handoff hidden"></div>
    <div id="ply-add" class="ply-add ${PLY.addOpen ? "" : "hidden"}">
      <div class="ply-add-tabs" role="tablist">
        <button type="button" id="ply-add-tab-tracks" class="btn xs ghost ${PLY.addTab === "tracks" ? "active" : ""}" data-act="ply-add-tab" data-tab="tracks" role="tab" aria-selected="${PLY.addTab === "tracks"}">${appH("plyAddTracksTab")}</button>
        <button type="button" id="ply-add-tab-playlists" class="btn xs ghost ${PLY.addTab === "playlists" ? "active" : ""}" data-act="ply-add-tab" data-tab="playlists" role="tab" aria-selected="${PLY.addTab === "playlists"}">${appH("plyAddPlaylistsTab")}</button>
      </div>
      <div id="ply-add-tracks" class="ply-add-source ${PLY.addTab === "tracks" ? "" : "hidden"}">
        <zephyr-voice-field><input id="ply-add-search" class="inp" placeholder="${appH("m873")}" value="" autocomplete="off"></zephyr-voice-field>
        <div class="ply-add-list" id="ply-add-list"></div>
        <div class="acts mt8"><span class="f-hint" id="ply-add-cnt"></span><div class="spacer"></div><button class="btn primary sm" id="ply-add-go" data-act="ply-add-go" disabled>${icon("plus", 14)} ${appH("m811")}</button></div>
      </div>
      <div id="ply-add-playlists" class="ply-add-source ${PLY.addTab === "playlists" ? "" : "hidden"}"></div>
    </div>
    <div id="ply-qlist" class="ply-queue"></div>
    </section>
    </div>
    <div class="ply-dock">
      <div class="ply-dock-row">
        <div class="ply-transport">
          <button class="btn" id="ply-prev" data-act="queue-prev" data-id="${esc(deviceKey)}" title="${appH("m158")}">${icon("chevL", 18)}</button>
          <button class="btn primary ply-big" id="ply-pp" data-act="play-pause" data-id="${esc(deviceKey)}" title="${appH("m868")}">${icon("play", 20)}</button>
          <button class="btn" id="ply-next" data-act="queue-next" data-id="${esc(deviceKey)}" title="${appH("m160")}">${icon("chevR", 18)}</button>
          <button class="btn danger" id="ply-stop" data-act="play-stop" data-id="${esc(deviceKey)}" title="${appH("m390")}">${icon("stop", 16)}</button>
        </div>
        <div class="ply-seek">
          <span class="ply-time mono" id="ply-el">00:00</span>
          <input type="range" id="ply-seek" min="0" max="0" step="500" value="0" data-change="ply-seek" disabled>
          <span class="ply-time mono" id="ply-total">00:00</span>
        </div>
        <div class="ply-controls">
          <div class="ply-src">${devicePopoverHtml("ply")}</div>
          <div class="ply-aux">
            ${volumePopoverHtml("ply")}
            <button class="pb-eq-btn" id="ply-eq-toggle" data-act="ply-eq-toggle" aria-expanded="false" aria-pressed="false" title="${appH("eqTitle")}" aria-label="${appH("eqTitle")}">${icon("sliders", 15)}</button>
            ${pbModeShell("ply")}
            ${sleepPopoverHtml("ply", deviceKey)}
          </div>
        </div>
      </div>
      <div id="ply-eq" class="ply-eq hidden"></div>
    </div>
  </div>`;
}

/* 阶段 D2c 子轮二（方案 §5/§7）：频谱宿主接线 plyFxPollStart / refreshPlayerSpectrum
   自 app.js 迁入本文件——openPlayer 是 plyFxPollStart 全仓唯一的调用点，主干留着一个
   只有岛侧消费的屏幕私有函数正是本轮要清的形状。函数体逐字未动：poll/stopPoll 是主干
   的通用轮询调度器、PLY_FX_POLL_MS 是主干的频谱段别名，全部按自由标识符在调用时解析
   （约束 2）；plyFxMarkIdle / plyFxClearSpectrum / plyFxApplySpectrum 走主干那份转发器，
   转发器再落到随岛包携带的 SpectrumFx 引擎上。范围外的其余段不变：SpectrumFx.init 与
   PLY_FX_* 别名表（现在收在 plyFxHostBind() 里）、29 个 plyFx* 转发器与下面的 EQ 面板簇
   整体留在 app.js 主干，此处只按自由标识符调用。 */
function plyFxPollStart() {
  stopPoll("ply:fx");
  if (!PLY.fx || !PLY.deviceKey) return;
  poll("ply:fx", refreshPlayerSpectrum, PLY_FX_POLL_MS, true);
}
async function refreshPlayerSpectrum() {
  const fx = PLY.fx, deviceKey = PLY.deviceKey;
  if (!fx || !deviceKey || !$("#ply-body")) return;
  const connected = deviceKey === PB.deviceKey && playerBarConnected();
  const p = S.play[deviceKey] || {};
  if (!connected || !p.playing) {
    if (PLY.fx === fx && PLY.deviceKey === deviceKey) plyFxMarkIdle(fx, connected && p.state === "paused");
    return;
  }
  const id = PLY.nodeId || playbackNodeID(deviceKey);
  const res = await api("GET", `/nodes/${enc(id)}/spectrum?device_key=${enc(deviceKey)}`).catch(() => null);
  if (PLY.fx !== fx || PLY.deviceKey !== deviceKey || !$("#ply-body")) return;
  if (!res || res.active === false) { plyFxClearSpectrum(fx); return; }
  plyFxApplySpectrum(fx, res);
}

function plyTag(label, value, attrs = "") {
  const body = `<span>${esc(label)}</span><b>${esc(value)}</b>`;
  return attrs
    ? `<button type="button" class="ply-tag ply-link" ${attrs}>${body}</button>`
    : `<span class="ply-tag">${body}</span>`;
}
// The console mirrors the browse filters the library already serves, so a field
// here is a shortcut into the same list rather than a new query surface.
function plyDrill(act, name) {
  return `data-act="${act}" data-name="${esc(name)}" title="${appH("plyFieldJump", { name })}"`;
}
function fmtKHz(rate) {
  return rate ? (Number.isInteger(rate / 1000) ? appN(rate / 1000) : appFixed(rate / 1000, 1)) + " kHz" : "—";
}
function plyAudioSpec(rate, bits, channels) {
  return [fmtKHz(rate), bits ? appN(bits) + " bit" : "—", channels ? appN(channels) + " ch" : "—"].join(" / ");
}
// V2/T1: the terminal reports its real output clock as output_rate and the server
// only captures it once confirmed (>0), so the source → output pair is the visible
// bit-perfect / resample evidence.
function ratePairTip(p) {
  const src = Number(p.source_rate) || 0, out = Number(p.output_rate) || 0;
  return src && out ? appT("ratePair", { value: fmtKHz(src), value2: fmtKHz(out) }) : "";
}
function underrunTip(nodeArch) {
  const base = appT("plyUnderrunTip");
  return nodeArch === "android" ? base + " · " + appT("plyUnderrunAndroidNote") : base;
}
// The console shows only the terminal's own buffer_ms on a two-second scale. The server's
// end-to-end projection (buffered_ms, queue_ms, hw_ms) stays in the status payload for
// reporting and pacing, but is deliberately not surfaced in the interface.
const PLY_BUFFER_FULL_MS = 2000;
function bufferMeterHtml(p, active) {
  // buffer_known=false means the sink cannot report a level at all — a UPnP
  // renderer takes the stream and never tells us its pipe. Drawing that as a red
  // "0 ms" reads as an underrun, so the meter stays hidden until there is a real
  // measurement (a terminal at a genuine 0 ms still shows, and still turns red).
  if (!active || !p || p.buffer_known === false) return "";
  const ms = Number(p.buffer_ms) || 0;
  const pct = Math.round(clamp(ms / PLY_BUFFER_FULL_MS * 100, 0, 100));
  const color = pct < 15 ? "red" : pct >= 50 ? "green" : "";
  return meter(appT("plyBufferMeter"), pct, appN(ms) + " ms", color);
}
function paintPlayerLive() {
  const deviceKey = PLY.deviceKey; if (!deviceKey || !$("#ply-body")) return;
  const p = transitPlay(deviceKey, S.play[deviceKey] || {});
  const q = S.nodeQueue[deviceKey] || {};
  const tracks = q.tracks || [];
  const pos = q.position || 0;
  const queueTrack = (p.track_id && tracks.find(x => x && x.track_id === p.track_id)) || tracks[pos] || null;
  const qt = queueTrack && typeof queueTrack === "object" ? queueTrack : {};
  const libraryTrack = p.track_id ? trackIndex().get(p.track_id) || (PB.trackID === p.track_id ? PB.track : null) : null;
  const t = { ...(libraryTrack || {}), ...qt };
  const connected = deviceKey === PB.deviceKey && playerBarConnected();
  const playing = connected && !!p.playing, paused = connected && p.state === "paused", active = playing || paused;
  // 与播放条共享一套传输乐观态：在途写锁住传输排并挂转环，滑杆写未确认前冻结轮询回填。
  const tOp = transitOp(deviceKey), tLock = !!tOp;
  const hasTrack = !!(p.track_id || p.title);
  const title = p.title || t.title || "";
  const artist = p.artist || t.artist || "";
  const album = p.album || t.album || "";
  const rate = p.rate || t.rate || 0;
  const total = p.duration_ms || t.duration_ms || 0;
  const genres = genreNames(t.genre || "").slice(0, 2);
  let elapsed = rate && p.pts ? p.pts / rate * 1000 : 0;
  if (total && elapsed > total) elapsed = total;
  // Several of these fields now hold buttons, and paintPlayerLive runs on the
  // one-second playback poll, so an identical rewrite would throw away the node
  // the pointer or the keyboard focus is currently on.
  const set = (sel, html) => { const el = $(sel); if (el && el.innerHTML !== html) el.innerHTML = html; };
  // The queue row is spread last into `t` and may carry cover_hash as null, which
  // would alternate the art with the placeholder disc on every other poll. Fall back
  // to the library row, then to the play status, which always knows the playing track.
  set("#ply-cover", coverArt(album, artist, "big", 56, t.cover_hash || (libraryTrack && libraryTrack.cover_hash) || p.cover_hash || ""));
  set("#ply-title", hasTrack ? esc(title || "—") : appT("m155"));
  set("#ply-artist", !hasTrack ? appT("m875")
    : artist ? `<button type="button" class="ply-link ply-artist-name truncate" ${plyDrill("ply-artist-open", artist)}>${esc(artist)}</button>`
      : esc(appT("m117")));
  set("#ply-album", !hasTrack ? "" : album
    ? `${icon("disc", 13)}<button type="button" class="ply-link ply-album-name truncate" data-act="ply-album-open" data-artist="${esc(trackGroupArtist(t))}" data-album="${esc(album)}" title="${appH("plyFieldJump", { name: album })}">${esc(album)}</button>`
    : `${icon("disc", 13)}<span class="truncate">${esc(appT("m128"))}</span>`);
  const tags = [];
  if (hasTrack && t.year > 0) tags.push(plyTag(I18n.t("features.years"), String(t.year), plyDrill("ply-year-open", String(t.year))));
  if (hasTrack) for (const genre of genres) tags.push(plyTag(I18n.t("features.genres"), genre, plyDrill("ply-genre-open", genre)));
  // Source parameters come from the probe columns; the status rate and channel
  // count describe the output stream while the decoder resamples.
  if (hasTrack) tags.push(plyTag(I18n.t("features.plyAudioSpec"), plyAudioSpec(t.rate || p.source_rate || 0, t.bits || p.source_bits || 0, t.channels || 0)));
  if (hasTrack && t.disc_number > 0) tags.push(plyTag(I18n.t("features.plyDisc"), appN(t.disc_number)));
  if (hasTrack && t.album_artist && t.album_artist !== artist) tags.push(plyTag(I18n.t("features.libAlbumArtist"), t.album_artist));
  if (hasTrack && t.composer) tags.push(plyTag(I18n.t("features.composers"), t.composer));
  set("#ply-tags", tags.join(""));
  // 连接状态、输出码率与播放状态不再单列：此处只保留格式与异常披露类徽标。
  // A degraded MQA play (per-device software processing) keeps the MQA mark but
  // drops the bit-perfect claim — its tooltip states what was given up instead.
  // A converted stream is not necessarily a DSD one: a format with no native decoder in
  // this build (MP3, OGG, ADTS AAC, 32-bit float WAV) reaches the terminal as ffmpeg PCM
  // too, and the DSD wording would describe a negotiation that never happened.
  const dsdConv = !!p.converted && (Number(p.dsd_rate) > 0
    || String(t.codec || (libraryTrack && libraryTrack.codec) || "").toLowerCase() === "dsd");
  set("#ply-badges",
    (p.mqa ? (p.mqa_degraded
      ? " " + codecMark("mqa", "MQA", appT("mqaDegradedBadge"))
      : " " + codecMark("mqa", "MQA") + (p.bit_perfect ? " " + badge(appT("mqaBitPerfect"), "ok") : " " + badge(appT("mqaNotBitPerfect"), "warn"))) : "") +
    (p.dop ? " " + codecMark("dsd", "DSD") + (p.bit_perfect ? " " + badge(appT("dopBitPerfect"), "ok") : " " + badge(appT("mqaNotBitPerfect"), "warn")) : "") +
    (p.converted ? " " + codecMark("pcm", dsdConv ? "DSD→PCM" : appT("formatConvertedMark"), [dsdConv ? appT("dsdConverted") : appT("formatConverted"), ratePairTip(p)].filter(Boolean).join(" · ")) : "") +
    // T3①: the terminal reopened the same card through ALSA's plug layer after a
    // strict hw direct-out failed — disclosed, not silently converted.
    (p.output_fallback ? " " + codecMark("pcm", I18n.t("features.outputFallbackMark"), I18n.t("features.outputFallback", { device: p.output_fallback })) : "") +
    // A DTS disc is decoded by the server into stereo PCM: not bit-perfect, not DSD, and
    // the reason the file's own "WAV" label does not describe what the DAC is receiving.
    (hasTrack && String(t.codec || (libraryTrack && libraryTrack.codec) || "").toLowerCase() === "dts" ? " " + codecMark("dts", "DTS→PCM", I18n.t("features.dtsDisc")) : "") +
    (p.seeking && playing ? " " + badge(I18n.t("features.seekingMark"), "warn") : "") +
    (p.underruns ? " " + badge(appT("plyUnderruns", { n: Number(p.underruns) }), "warn", underrunTip((S.nodes.find(n => n.node_id === PLY.nodeId) || {}).arch)) : ""));
  set("#ply-buffer", bufferMeterHtml(p, active));
  const sleepAt = Number(p.sleep_stop_at) || 0;
  paintSleepPopover("ply", connected ? deviceKey : "", sleepAt);
  const seek = $("#ply-seek");
  if (seek) {
    seek.disabled = !(connected && active && rate > 0 && total > 0);
    seek.classList.toggle("pending", PLY.seekPending > 0);
    seek.max = String(Math.round(total));
    if (!PLY.dragging && !PLY.seekPending && document.activeElement !== seek) seek.value = String(Math.round(elapsed));
    if (!PLY.dragging) { const el = $("#ply-el"); if (el) el.textContent = fmtDur(elapsed); }
    const tt = $("#ply-total"); if (tt) tt.textContent = fmtDur(total);
  }
  const vol = $("#ply-volume");
  if (vol) {
    // No lock any more: turning a strict play's volume down (or enabling EQ)
    // takes that track onto the software chain server-side, which the badges
    // then report honestly instead of the slider being frozen at 100.
    vol.disabled = !connected || !active;
    vol.classList.toggle("pending", PLY.volPending > 0);
    vol.title = "";
    const pos = active ? storedPlayPosition(p, PLY.deviceKey) : null;
    const v = pos != null ? pos : (p.volume != null ? p.volume : 100);
    if (!PLY.volDrag && !PLY.volPending && document.activeElement !== vol) {
      vol.value = String(v);
      const lv = $("#ply-volume-value"); if (lv) lv.textContent = appN(v);
    }
    // 与播放条同一口径：音量归零即换静音图标，整钮琥珀色/按下态走统一辅助。
    const volIc = $("#ply-vol-ic");
    if (volIc) {
      const muted = active && !vol.disabled && Number(vol.value) === 0;
      const want = icon(muted ? "speakerMute" : "speaker", 16);
      if (volIc.innerHTML !== want) volIc.innerHTML = want;
      paintVolumeMutedState("ply", muted);
    }
  }
  const pp = $("#ply-pp");
  if (pp) {
    const label = playing ? appT("m183") : paused ? appT("m159") : appT("m868");
    pp.disabled = !connected || (!active && !tracks.length) || tLock;
    pp.innerHTML = icon(playing ? "pause" : "play", 20);
    pp.title = label;
    pp.setAttribute("aria-label", label);
  }
  const prev = $("#ply-prev"), next = $("#ply-next"), stop = $("#ply-stop");
  const mode = q.mode || "sequence";
  const wraps = mode === "loop_all" || mode === "shuffle";
  if (prev) prev.disabled = !connected || !tracks.length || (!wraps && pos <= 0) || tLock;
  if (next) next.disabled = !connected || !tracks.length || (!wraps && pos >= tracks.length - 1) || tLock;
  if (stop) stop.disabled = (!hasTrack && !p.session_id) || tLock;
  const busyId = { prev: "ply-prev", next: "ply-next", start: "ply-pp", pause: "ply-pp", resume: "ply-pp", stop: "ply-stop" }[tOp] || "";
  for (const b of [prev, next, stop, pp]) if (b) b.classList.toggle("busy", b.id === busyId);
  paintModePopover("ply", mode, connected);
  paintRadioBtn(deviceKey, connected);
  paintRadioNote(deviceKey);
  paintDeviceMenu("ply", deviceKey, !PB.loaded || PB.devicesError || !PB.devices.length);
  for (const selector of ["#ply-add-toggle", "#ply-save"]) { const el = $(selector); if (el) el.disabled = !connected; }
  paintPlayerAddToggle();
  const handoff = $("#ply-handoff-toggle");
  if (handoff) {
    handoff.disabled = !connected || PLY.handoffBusy || (!tracks.length && !p.session_id);
    handoff.setAttribute("aria-expanded", String(PLY.handoffOpen));
    handoff.innerHTML = `${icon(PLY.handoffBusy ? "refresh" : "send", 12)} ${appH(PLY.handoffBusy ? "plyHandoffBusy" : "plyHandoff")}`;
  }
  $$("#ply-handoff [data-act='ply-handoff-pick']").forEach(b => { b.disabled = PLY.handoffBusy || !availablePlaybackDevice(b.dataset.id); });
  const addGo = $("#ply-add-go"); if (addGo) addGo.disabled = !connected || PLY.addBusy || !PLY.addSel.size;
  $$("#ply-add-playlists [data-act='ply-add-playlist']").forEach(b => { b.disabled = !connected || PLY.addBusy; });
  if (typeof paintPlayerFavorite === "function") paintPlayerFavorite(hasTrack ? (p.track_id || "") : "");
  // The clear button mirrors the queue: while rows wait behind the cursor it offers
  // 「清空」(one click drops the tail), and once the tail is gone it becomes the red
  // 「清空全部」whose single click takes the whole queue, current track included.
  const clearBtn = $("#ply-clear");
  if (clearBtn) {
    const clearAll = queueClearAllMode(deviceKey);
    const clearArmed = plyClearArmed(deviceKey);
    const clearEmpty = !((((S.nodeQueue[deviceKey] || {}).tracks) || [])).length;
    const clearHtml = `${icon("trash", 12)} ${appH(clearArmed ? "plyClearConfirm" : clearAll ? "plyClearAll" : "m872")}`;
    if (clearBtn.innerHTML !== clearHtml) clearBtn.innerHTML = clearHtml;
    const clearTip = appH(clearEmpty ? "plyClearEmptyTip" : clearArmed ? "plyClearConfirm" : clearAll ? "plyClearAllTitle" : "plyClearTitle");
    if (clearBtn.title !== clearTip) { clearBtn.title = clearTip; clearBtn.setAttribute("aria-label", clearTip); }
    clearBtn.classList.toggle("danger", clearAll);
    // 判定窗第一下与「清空全部」态都点染成琥珀确认色；空队列直接禁点并给出原因。
    clearBtn.classList.toggle("arm", clearArmed);
    clearBtn.disabled = clearEmpty;
  }
  PLY.qData = { q, connected };
  const queueHost = $("#ply-qlist");
  const curKey = ((tracks[pos] && tracks[pos].track_id) || p.track_id || "") + "#" + pos;
  // Consuming the change flag while the console shell is swapped out would swallow
  // the centering the user expects when the list first appears.
  const centerQueue = !!queueHost && curKey !== PLY.qCur;
  if (queueHost) PLY.qCur = curKey;
  // While a drag owns the rows only the drag handler paints them; a poll landing in
  // between would rebuild the nodes and cut the animation mid-flight.
  if (queueHost && !QD.on) paintQueueViewport(queueHost, deviceKey, q, connected, centerQueue);
  paintEqToggle();
}
/* ---- sleep timer ---- */
const SLEEP_LABELS = { 15: "m943", 30: "m944", 60: "m945", 120: "m946" };
function sleepRemain(stopAt) {
  const left = Math.max(0, Math.round((Number(stopAt) * 1000 - Date.now()) / 1000));
  const h = Math.floor(left / 3600), m = Math.floor((left % 3600) / 60), s = left % 60;
  return h ? `${h}:${p2(m)}:${p2(s)}` : `${m}:${p2(s)}`;
}

/* 阶段 D2c 子轮一：sleep timer 小节头里的 SLEEP_LABELS/sleepRemain 已迁入本文件上方；
   被播放条与控制台共用的 .pop 浮层定位（document "toggle"）与外点关闭监听留在主干。
   下面 sleepPopoverHtml…sleepCancel 为睡眠定时簇本体。 */

function sleepPopoverHtml(prefix, deviceKey) {
  const keyAttr = deviceKey ? ` data-id="${esc(deviceKey)}"` : "";
  return `<details class="pop pb-sleep" id="${prefix}-sleep-wrap" data-disabled="1"><summary id="${prefix}-sleep" aria-expanded="false" title="${appH("m942")}">${icon("clock", 14)}<span class="pb-sleep-remain mono" id="${prefix}-sleep-label" hidden></span></summary>
    <div class="pop-menu pb-sleep-menu" role="menu">
      ${[15, 30, 60, 120].map(m => `<button class="pop-item" role="menuitem" data-act="sleep-set" data-min="${m}"${keyAttr}>${appH(SLEEP_LABELS[m])}</button>`).join("")}
      <button class="pop-item danger" role="menuitem" id="${prefix}-sleep-cancel" data-act="sleep-cancel"${keyAttr} hidden>${icon("trash", 13)} ${appH("m947")}</button>
    </div>
  </details>`;
}
function paintSleepPopover(prefix, deviceKey, stopAt) {
  const wrap = document.getElementById(`${prefix}-sleep-wrap`); if (!wrap) return;
  wrap.dataset.disabled = deviceKey ? "0" : "1";
  const title = stopAt ? appT("m948", { value: sleepRemain(stopAt) }) : appT("m942");
  const sum = wrap.querySelector("summary");
  if (sum) { if (sum.title !== title) { sum.title = title; sum.setAttribute("aria-label", title); } }
  wrap.classList.toggle("active", !!stopAt);
  const lbl = document.getElementById(`${prefix}-sleep-label`);
  if (lbl) { const txt = stopAt ? sleepRemain(stopAt) : ""; if (lbl.textContent !== txt) lbl.textContent = txt; lbl.hidden = !stopAt; }
  wrap.querySelectorAll('[data-act="sleep-set"], [data-act="sleep-cancel"]').forEach(button => {
    if (deviceKey) button.dataset.id = deviceKey; else delete button.dataset.id;
  });
  const cancel = document.getElementById(`${prefix}-sleep-cancel`);
  if (cancel) cancel.hidden = !stopAt;
}
function closeSleepPopovers() { document.querySelectorAll(".pop[open]").forEach(d => { d.open = false; }); }
async function sleepSet(rawKey, minutes) {
  const deviceKey = rawKey || PB.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target || !minutes) return;
  try {
    const r = await api("PUT", `/nodes/${enc(target.id)}/sleep`, { minutes, device_key: deviceKey });
    if (S.play[deviceKey]) S.play[deviceKey].sleep_stop_at = r.stop_at;
    toast(appT("m949", { value: appT(SLEEP_LABELS[minutes] || "m943") }), "ok");
    closeSleepPopovers(); refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
}
async function sleepCancel(rawKey) {
  const deviceKey = rawKey || PB.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target) return;
  try {
    await api("DELETE", `/nodes/${enc(target.id)}/sleep?device_key=${enc(deviceKey)}`);
    if (S.play[deviceKey]) S.play[deviceKey].sleep_stop_at = 0;
    toast(appT("m950"), "ok");
    closeSleepPopovers(); refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
}

/* 阶段 D2c 子轮一：queuePosition 仍被主干 queueClearPending 复用，留在主干；
   queueReorderStart 起为队列视口簇。 */

// Rows before the cursor are already played and the current row stays put; only
// the unplayed suffix can be reordered.
function queueReorderStart(q) {
  const tracks = (q && q.tracks) || [];
  return tracks.length ? queuePosition(q) + 1 : 0;
}
function playerQueueList(deviceKey, q, connected = false, from = 0, to = ((q && q.tracks) || []).length) {
  const tracks = (q && q.tracks) || [];
  if (!tracks.length) return empty("music", appT("m878"), appH("m879"), true);
  const pos = queuePosition(q);
  // A drag permutes the visible rows while the server keeps its own order, so
  // the row actions stay bound to the original index and only the painting moves.
  const src = q.dragOrder || null;
  // The shuffle badge only marks unplayed rows: the mode randomises just the
  // unplayed suffix (played rows and the current row keep their original
  // order), so only those rows can also be dragged to adjust.
  const shuffled = (q.mode || "sequence") === "shuffle";
  return `<div class="q-list">` + tracks.slice(from, to).map((t, k) => {
    const v = from + k, i = src ? src[v] : v, cur = v === pos, played = v < pos, unplayed = v > pos;
    const rowClass = ["q-row", cur ? "cur" : "", played ? "played" : "", i === QD.idx && QD.on ? "q-drag" : ""].filter(Boolean).join(" ");
    return `
    <div class="${rowClass}" data-idx="${i}" data-connected="${connected ? "1" : "0"}">
      <span class="q-idx mono">${cur ? icon("speaker", 12) : v + 1}</span>
      <span class="q-info">
        ${queueTrackTitle(t)}
        ${queueTrackSub(t, shuffled && unplayed ? " · " + esc(appT("plyQueueShuffled")) : "")}
      </span>
      <span class="q-acts">
        ${!cur ? `<button class="btn xs ghost" data-act="queue-jump" data-id="${esc(deviceKey)}" data-idx="${i}" ${connected ? "" : "disabled"} title="${appH("m880")}">${icon("play", 12)}</button>` : ""}
        <button class="btn xs ghost" data-act="queue-remove" data-id="${esc(deviceKey)}" data-idx="${i}" ${connected ? "" : "disabled"} title="${appH("m881")}">${icon("x", 12)}</button>
      </span>
      ${unplayed ? `<span class="q-grip" aria-hidden="true" title="${appH("queueDragHint")}">${icon("grip", 14)}</span>` : ""}
    </div>`; }).join("") + `</div>`;
}
const Q_BUFFER = 60, Q_ROW_FALLBACK = 57, Q_ROW_GAP = 4;
function queueRowHeight(host) {
  const first = host.querySelector(".q-row");
  if (!first || typeof first.getBoundingClientRect !== "function") return 0;
  const h = first.getBoundingClientRect().height;
  return Number.isFinite(h) && h > 0 ? h + Q_ROW_GAP : 0;
}
// The last painted window is remembered so an unchanged poll can keep the row nodes:
// rebuilding them drops the DOM identity a double click needs and restarts a drag
// animation on every second.
function setQueueHTML(host, html) {
  if (html === PLY.qHtml) return;
  PLY.qHtml = html;
  host.innerHTML = html;
}
function playerQueueDuration(tracks) {
  const ms = tracks.reduce((total, track) => total + (Number.isFinite(track?.duration_ms) ? Math.max(0, track.duration_ms) : 0), 0);
  return fmtDur(ms);
}
function paintQueueViewport(host, deviceKey, state, connected, center, scrollOnly = false) {
  if (!host) return;
  const q = queueDragView(state) || {};
  const tracks = q.tracks || [];
  const cnt = $("#ply-qcnt");
  // Set the heading before painting: its width can reflow the console height, and
  // centering must measure the viewport it will actually be shown in. A scroll-only
  // repaint keeps the text it already has.
  if (cnt && !scrollOnly) cnt.textContent = `(${playerQueueDuration(tracks)})`;
  if (!tracks.length) {
    PLY.qRange = { from: 0, to: 0 }; PLY.qRowH = 0;
    setQueueHTML(host, playerQueueList(deviceKey, q, connected));
    if (typeof host.classList.toggle === "function") host.classList.toggle("fade", false);
    return;
  }
  const len = tracks.length;
  const rowH = PLY.qRowH || queueRowHeight(host) || Q_ROW_FALLBACK;
  const view = Math.max(1, Math.ceil((host.clientHeight || len * rowH) / rowH));
  const top = Math.floor((host.scrollTop || 0) / rowH);
  const covered = PLY.qRange.to > PLY.qRange.from
    && top >= PLY.qRange.from + 8 && top + view <= PLY.qRange.to - 8;
  if (scrollOnly && covered) return;
  const keep = covered && !center;
  let from = PLY.qRange.from, to = PLY.qRange.to;
  if (!keep) {
    const pos = q.position || 0;
    const anchor = Math.max(0, (center ? pos : top) - Q_BUFFER);
    from = anchor;
    to = Math.min(len, anchor + view + 2 * Q_BUFFER);
  }
  PLY.qRange = { from, to };
  const keepTop = host.scrollTop || 0;
  setQueueHTML(host, playerQueueList(deviceKey, q, connected, from, to));
  const list = host.querySelector(".q-list");
  const paint = (pitch) => {
    if (list && typeof list.style.setProperty === "function") {
      list.style.setProperty("--q-pad-top", (from * pitch) + "px");
      list.style.setProperty("--q-pad-bottom", ((len - to) * pitch) + "px");
    }
    if (center) {
      const inner = host.clientHeight || 0;
      host.scrollTop = inner ? Math.max(0, ((q.position || 0) + 0.5) * pitch - inner / 2) : keepTop;
      const cur = host.querySelector(".q-row.cur");
      if (!inner || !cur || typeof cur.getBoundingClientRect !== "function" || typeof host.getBoundingClientRect !== "function") return;
      // The arithmetic pitch is only an estimate while the console is still
      // animating open, so trim the leftover half-row with live geometry.
      const a = cur.getBoundingClientRect(), b = host.getBoundingClientRect();
      const delta = (a.top + a.bottom) / 2 - (b.top + b.bottom) / 2;
      if (Number.isFinite(delta) && Math.abs(delta) > 1) host.scrollTop += delta;
    } else {
      host.scrollTop = keepTop;
    }
  };
  paint(rowH);
  // Rows are uniform, so a sub-pixel pitch error still drifts thousands of rows
  // down the list; re-derive the spacers from the measured pitch after painting.
  const measured = queueRowHeight(host);
  if (measured && Math.abs(measured - rowH) > 0.05) { PLY.qRowH = measured; paint(measured); }
  if (typeof host.classList.toggle === "function") {
    host.classList.toggle("fade", (host.scrollHeight || 0) > (host.clientHeight || 0) + 4);
  }
}
// 队列行跳播原先只挂在 dblclick 上，而它对鼠标并不牢靠：浏览器要求两次点击落在
// 同一个元素上才发这个事件，队列却是虚拟列表——轮询一改行内容就重建节点，第二次
// 点击落在新元素上，事件根本不来；长按拖拽的 pointer 序列同样会吃掉其中一次。现
// 在自己数：同一设备同一行 320ms 内两次点按即跳播，dblclick 保留作快路径，两条路
// 共用一个收敛点以免重复跳。失败也不再静默——过去用户看到的「没反应」多半就是守
// 卫直接 return，第一次点按仍保持安静，只有双击成立却做不了时才给原因。
const QD_TAP_MS = 320;
let QD_TAP_KEY = "", QD_TAP_IDX = -1, QD_TAP_AT = 0, QD_TAP_TIMER = 0, QD_JUMP_AT = 0;
function queueRowJump(deviceKey, idx) {
  QD_JUMP_AT = Date.now();
  clearTimeout(QD_TAP_TIMER);
  QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0;
  return queueJump(deviceKey, idx);
}
function onQueueRowTap(e) {
  const row = e.target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist")) return;
  if (e.target.closest("button, a, input, select, textarea, label")) return;
  const idx = Number(row.dataset.idx);
  if (!Number.isInteger(idx)) return;
  const now = Date.now();
  if (QD_TAP_IDX !== idx || QD_TAP_KEY !== (PLY.deviceKey || "") || now - QD_TAP_AT >= QD_TAP_MS) {
    QD_TAP_KEY = PLY.deviceKey || ""; QD_TAP_IDX = idx; QD_TAP_AT = now;
    clearTimeout(QD_TAP_TIMER);
    QD_TAP_TIMER = setTimeout(() => { QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0; }, QD_TAP_MS);
    return;
  }
  clearTimeout(QD_TAP_TIMER);
  QD_TAP_KEY = ""; QD_TAP_IDX = -1; QD_TAP_AT = 0;
  if (!PLY.deviceKey) { toast(appT("plyQueueTapNoDevice"), "warn"); return; }
  if (row.dataset.connected !== "1") { toast(appT("plyQueueTapDisconnected"), "warn"); return; }
  return queueRowJump(PLY.deviceKey, idx);
}
function onQueueDoubleClick(e) {
  const row = e.target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist") || row.dataset.connected !== "1" || e.target.closest("button, a, input, select, textarea, label")) return;
  const idx = Number(row.dataset.idx);
  if (!Number.isInteger(idx) || !PLY.deviceKey) return;
  e.preventDefault();
  // 快路径与点按计数共用收敛点：刚才那两次点按已经跳过，本次不再重复。
  if (Date.now() - QD_JUMP_AT < QD_TAP_MS) return;
  return queueRowJump(PLY.deviceKey, idx);
}
/* ---- queue row drag reorder ---- */
const Q_HOLD_MS = 180, Q_MOVE_PX = 4, Q_EDGE_PX = 26, Q_EDGE_STEP = 24, Q_POLL_HOLD_MS = 2500;
const Q_FLIP_MS = 140, Q_SETTLE_MS = 160, Q_EASE = "cubic-bezier(.2,.8,.2,1)", Q_LIFT_PX = 12;

/* 阶段 D2c 子轮一：const QD 拖排状态对象留在主干 app.js 声明——范围外的设备事件流
   队列写回守卫直接读 QD.on/QD.until（单飞竞态守卫属调度层）。此处起为拖排引擎，
   对 QD 的读写都落在主干那个同一对象上。 */

// The permutation is kept apart from the rows so the virtual list can paint any
// window of it, and so a drag can be driven from pointer coordinates alone.
// Played and current rows keep their slots: only QD.start..count-1 permute.
function queueDragOrder() {
  const out = [];
  const start = Math.max(0, Math.min(QD.count, QD.start));
  for (let i = 0; i < start; i++) out.push(i);
  for (let i = start; i < QD.count; i++) if (i !== QD.idx) out.push(i);
  out.splice(Math.max(start, Math.min(QD.count - 1, QD.at)), 0, QD.idx);
  return out;
}
function queueDragView(q) {
  const tracks = (q && q.tracks) || [];
  if (!QD.on || QD.count !== tracks.length) return q;
  const order = queueDragOrder();
  return { ...q, tracks: order.map(i => tracks[i]), position: order.indexOf(queuePosition(q)), dragOrder: order };
}
// Flip the painted rows into `next`: the nodes stay alive, so a neighbour that changed
// slot glides instead of teleporting. Without layout the move simply happens.
function queueFlip(list, rows, next, from) {
  for (const r of rows) if (r.style) { r.style.transition = "none"; r.style.transform = ""; }
  const before = rows.map(r => Number(r.getBoundingClientRect().top));
  for (let k = next.length - 1; k >= 0; k--) list.insertBefore(next[k], list.firstElementChild);
  next.forEach((r, k) => {
    if (r.classList && r.classList.contains("cur")) return;
    const cell = typeof r.querySelector === "function" ? r.querySelector(".q-idx") : null;
    if (cell) cell.textContent = String(from + k + 1);
  });
  const moved = [];
  rows.forEach((r, k) => {
    if (r === QD.ghost || !r.style) return;
    const d = before[k] - Number(r.getBoundingClientRect().top);
    if (!Number.isFinite(d) || Math.abs(d) < 0.5) return;
    r.style.transform = `translateY(${d}px)`;
    moved.push(r);
  });
  const play = () => { QD.raf = 0; for (const r of moved) { r.style.transition = `transform ${Q_FLIP_MS}ms ${Q_EASE}, opacity .12s ease`; r.style.transform = ""; } };
  // Two moves in one frame must not leave the earlier play cancelling the newer invert.
  if (!moved.length || typeof requestAnimationFrame !== "function") play();
  else { if (QD.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(QD.raf); QD.raf = requestAnimationFrame(play); }
}
// A commit or a rebound turns the dragged permutation back into the stored order, so the
// rows are re-numbered. `order` hands back the indexes a refused write never took.
function queueIndexes(host, from, order) {
  const rows = host && typeof host.querySelectorAll === "function" ? Array.prototype.slice.call(host.querySelectorAll(".q-row")) : [];
  rows.forEach((r, k) => { if (r.dataset) r.dataset.idx = String(order ? order[from + k] : from + k); });
}
// Remember the frame the live rows now show: an unchanged poll then skips the write and the
// rows keep the identity a double click and a running animation depend on.
function queueRemember(deviceKey) {
  PLY.qHtml = playerQueueList(deviceKey, S.nodeQueue[deviceKey] || {}, true, PLY.qRange.from || 0, PLY.qRange.to || 0);
}
// Fly the rows back to the stored order after a drag that never became a write.
function queueFlipRestore(host) {
  const list = host && typeof host.querySelector === "function" ? host.querySelector(".q-list") : null;
  const rows = list && typeof list.querySelectorAll === "function" ? Array.prototype.slice.call(list.querySelectorAll(".q-row")) : [];
  if (!list || typeof list.insertBefore !== "function" || rows.length < 2) return false;
  queueFlip(list, rows, rows.slice().sort((a, b) => Number(a.dataset.idx) - Number(b.dataset.idx)), PLY.qRange.from || 0);
  queueIndexes(host, PLY.qRange.from || 0);
  queueRemember(PLY.deviceKey);
  return true;
}
// The lifted row keeps its element so its offset can follow the pointer between slots;
// a rebuild throws it away, so this always reads the live row back out of the list.
function queueGhost(host) {
  const rows = host && typeof host.querySelectorAll === "function" ? host.querySelectorAll(".q-row") : [];
  QD.ghost = Array.prototype.filter.call(rows, r => Number(r.dataset.idx) === QD.idx)[0] || null;
  if (QD.ghost && QD.ghost.classList) QD.ghost.classList.add("q-drag");
  return QD.ghost;
}
// The row already occupies the slot it reached, so the transform only has to carry the
// travel that did not fill a whole slot; that keeps pointer and row together.
function queueLift(host, y) {
  const g = queueGhost(host);
  if (!g || !g.style || !QD.pitch) return;
  const offset = y - QD.anchor - (QD.at - QD.idx) * QD.pitch - (QD.touch ? Q_LIFT_PX : 0);
  g.style.transform = `translateY(${offset}px) scale(1.02)`;
}
function queueDragPaint(host) {
  const view = queueDragView(S.nodeQueue[PLY.deviceKey] || {}) || {};
  const list = typeof host.querySelector === "function" ? host.querySelector(".q-list") : null;
  const rows = list && typeof list.querySelectorAll === "function" ? Array.prototype.slice.call(list.querySelectorAll(".q-row")) : [];
  const from = PLY.qRange.from || 0, to = PLY.qRange.to || 0;
  const html = playerQueueList(PLY.deviceKey, view, true, from, to);
  const want = (view.dragOrder || []).slice(from, to);
  const by = {};
  for (const r of rows) by[Number(r.dataset.idx)] = r;
  // Once the slot crosses the painted window there is nothing left to move, so let the
  // virtual list rebuild the window around the drag and pick the lifted row back up.
  if (!list || typeof list.insertBefore !== "function" || want.length !== rows.length || want.some(i => !by[i])) {
    paintQueueViewport(host, PLY.deviceKey, S.nodeQueue[PLY.deviceKey] || {}, true, false);
    queueGhost(host);
    return;
  }
  // The nodes already show this frame, so only the memory of it is refreshed.
  PLY.qHtml = html;
  queueGhost(host);
  queueFlip(list, rows, want.map(i => by[i]), from);
}
function queueDragRelease() {
  clearTimeout(QD.timer); QD.timer = 0;
  const host = QD.host, ghost = QD.ghost;
  QD.armed = false; QD.on = false; QD.idx = -1; QD.at = 0; QD.count = 0; QD.start = 0; QD.pointer = 0;
  QD.host = null; QD.ghost = null;
  if (ghost && ghost.style && ghost.classList) {
    // The row already sits in the slot it was dropped into, so only the leftover
    // pointer offset has to glide home.
    ghost.style.transition = `transform ${Q_SETTLE_MS}ms ${Q_EASE}`;
    ghost.style.transform = "";
    ghost.classList.remove("q-drag");
  }
  if (!host) return;
  if (host.style && typeof host.style.setProperty === "function") host.style.setProperty("touch-action", "");
  if (host.classList && typeof host.classList.toggle === "function") host.classList.toggle("dragging", false);
}
function queueDragStart() {
  if (!QD.armed || QD.on) return;
  QD.on = true; QD.anchor = QD.y;
  const host = QD.host;
  if (!host) return;
  queueGhost(host);
  // The long press is the commitment point on touch: haptic feedback plus the
  // row already floating under the finger, before any travel is required.
  if (QD.touch) {
    if (typeof navigator !== "undefined" && typeof navigator.vibrate === "function") { try { navigator.vibrate(12); } catch (e) { /* unsupported */ } }
    queueLift(host, QD.y);
  }
  // Touch gestures that were already scrolling must not steal the pointer once
  // the long press wins.
  if (host.style && typeof host.style.setProperty === "function") host.style.setProperty("touch-action", "none");
  if (host.classList && typeof host.classList.toggle === "function") host.classList.toggle("dragging", true);
}
function queueDragHold() {
  QD.timer = 0;
  queueDragStart();
}
function queueDragRow(e, target) {
  if (e.pointerType === "mouse" && e.button) return null;
  if (!target || typeof target.closest !== "function") return null;
  const row = target.closest(".q-row");
  if (!row || !row.closest("#ply-qlist") || row.dataset.connected !== "1") return null;
  if (target.closest("button, a, input, select, textarea, label")) return null;
  const host = row.closest("#ply-qlist"), idx = Number(row.dataset.idx);
  return { row, host, idx };
}
function onQueuePointerDown(e) {
  if (!e) return;
  const hit = queueDragRow(e, e.target);
  if (!hit) return;
  const q = S.nodeQueue[PLY.deviceKey] || {};
  const tracks = q.tracks || [];
  const start = queueReorderStart(q);
  if (!Number.isInteger(hit.idx) || hit.idx < start || hit.idx >= tracks.length || tracks.length - start < 2) return;
  queueDragRelease();
  QD.armed = true; QD.idx = hit.idx; QD.at = hit.idx; QD.count = tracks.length; QD.start = start;
  QD.y = Number(e.clientY) || 0; QD.anchor = QD.y; QD.pointer = e.pointerId;
  QD.touch = e.pointerType !== "mouse"; QD.host = hit.host;
  QD.pitch = queueRowHeight(hit.host) || Q_ROW_FALLBACK;
  if (QD.touch) QD.timer = setTimeout(queueDragHold, Q_HOLD_MS);
}
function queueDragEdge(clientY) {
  const host = QD.host;
  if (!host || typeof host.getBoundingClientRect !== "function") return 0;
  const r = host.getBoundingClientRect(), h = Number(r.height) || Number(host.clientHeight) || 0;
  const top = Number(r.top), bottom = Number(r.bottom);
  if (!h || !Number.isFinite(top) || !Number.isFinite(bottom)) return 0;
  let want = 0;
  if (clientY < top + Q_EDGE_PX) want = -Math.min(Q_EDGE_STEP, Math.ceil(top + Q_EDGE_PX - clientY));
  else if (clientY > bottom - Q_EDGE_PX) want = Math.min(Q_EDGE_STEP, Math.ceil(clientY - (bottom - Q_EDGE_PX)));
  if (!want) return 0;
  const from = Number(host.scrollTop) || 0;
  const to = Math.max(0, Math.min(Math.max(0, (Number(host.scrollHeight) || 0) - h), from + want));
  const applied = to - from;
  if (!applied) return 0;
  host.scrollTop = to;
  // Rows move with the viewport, so the drag anchor travels with them.
  QD.anchor -= applied;
  return applied;
}
function onQueuePointerMove(e) {
  if (!QD.armed || !e || (e.pointerId !== undefined && QD.pointer !== e.pointerId)) return;
  const y = Number(e.clientY) || 0;
  if (!QD.on) {
    const drift = Math.abs(y - QD.y);
    if (drift < Q_MOVE_PX) { if (QD.touch) QD.y = y; return; }
    // A finger that travels before the long press wins is scrolling the list.
    if (QD.touch) { queueDragRelease(); paintPlayerLive(); return; }
    queueDragStart();
  }
  if (typeof e.preventDefault === "function") e.preventDefault();
  queueDragEdge(y);
  const at = Math.max(QD.start, Math.min(QD.count - 1, QD.idx + Math.round((y - QD.anchor) / QD.pitch)));
  if (at !== QD.at) {
    QD.at = at;
    queueDragPaint(QD.host);
  }
  queueLift(QD.host, y);
}
function onQueuePointerUp(e) {
  if (!QD.armed || (e && e.pointerId !== undefined && QD.pointer !== e.pointerId)) return;
  const order = QD.on ? queueDragOrder() : null;
  const moved = QD.idx;
  queueDragRelease();
  // A press that never travelled is a click. Repainting here would rebuild the rows and
  // the browser could no longer pair the two halves into a double click.
  if (order) queueDragCommit(order, moved);
}
function onQueuePointerCancel() {
  const wasOn = QD.on, host = QD.host;
  queueDragRelease();
  if (wasOn && !queueFlipRestore(host)) paintPlayerLive();
}
// A drag that displaced exactly one row (everything else stayed put) is a
// single-item move: the server can fold it under the queue lock and keep the
// cursor anchored, which the whole-table rewrite cannot promise for shuffle
// rows. Multi-row permutations remain a reorder of the visible list.
function queueSingleMove(order, moved) {
  let a = -1, b = -1;
  for (let i = 0; i < order.length; i++) if (order[i] !== i) { if (a < 0) a = i; b = i; }
  if (a < 0) return null;
  if (order[a] === a + 1 && order[b] === a) {
    for (let i = a; i < b; i++) if (order[i] !== i + 1) return null;
    // An adjacent swap has two equivalent descriptions; name the row the user moved.
    return moved === b ? { from: b, to: a } : { from: a, to: b };
  }
  if (order[a] === b) {
    for (let i = a + 1; i <= b; i++) if (order[i] !== i - 1) return null;
    return { from: b, to: a };
  }
  return null;
}
async function queueDragCommit(order, moved) {
  const deviceKey = PLY.deviceKey, q = S.nodeQueue[deviceKey];
  const tracks = (q && q.tracks) || [];
  const pos = queuePosition(q), start = queueReorderStart(q);
  const valid = Array.isArray(order) && order.length === tracks.length
    && order.every(i => Number.isInteger(i) && i >= 0 && i < tracks.length)
    && new Set(order).size === tracks.length
    && order.slice(0, start).every((i, v) => i === v)
    && order.slice(start).every(i => i >= start);
  if (!valid || order.every((i, v) => i === v)) { paintPlayerLive(); return; }
  const target = tracks.length === order.length && tracks.every(t => t && t.track_id) ? requirePlaybackDevice(deviceKey) : null;
  if (!target) { paintPlayerLive(); return; }
  const position = order.indexOf(pos);
  S.nodeQueue[deviceKey] = { ...q, tracks: order.map(i => tracks[i]), position };
  QD.until = Date.now() + Q_POLL_HOLD_MS;
  // The rows already sit in the committed order, so hand them the new indexes and remember
  // that frame; a repaint would rebuild them and cut the settle glide in half.
  queueIndexes($("#ply-qlist"), PLY.qRange.from || 0);
  queueRemember(deviceKey);
  paintPlayerLive();
  const mv = queueSingleMove(order, moved);
  try {
    const body = mv ? { ...mv, device_key: deviceKey }
      : { track_ids: order.map(i => tracks[i].track_id), position, device_key: deviceKey };
    const r = mv ? await api("POST", `/nodes/${enc(target.id)}/queue/move`, body)
      : await api("PUT", `/nodes/${enc(target.id)}/queue`, body);
    const next = mv && r ? r.queue : r;
    // The write answers with the stored queue, so polling may take over again.
    if (next && Array.isArray(next.tracks)) { S.nodeQueue[deviceKey] = next; QD.until = 0; }
  } catch (e) {
    toast(e.message, "err");
    S.nodeQueue[deviceKey] = q;
    QD.until = 0;
    // Hand the rows their old indexes and fly them back instead of painting over them, so
    // the refusal reads as a rebound.
    queueIndexes($("#ply-qlist"), PLY.qRange.from || 0, order);
    if (queueFlipRestore($("#ply-qlist"))) return;
  }
  if (PLY.deviceKey === deviceKey) paintPlayerLive();
}

function plyHandoffTargets() {
  const sourceKey = PLY.deviceKey;
  return PB.devices.filter(d => {
    const key = playbackDeviceKey(d);
    return key && key !== sourceKey && availablePlaybackDevice(key);
  });
}
function plyHandoffToggle() {
  if (PLY.handoffBusy) return;
  PLY.handoffOpen = !PLY.handoffOpen;
  paintPlayerHandoff();
  paintPlayerLive();
}
function paintPlayerHandoff() {
  const box = $("#ply-handoff"); if (!box) return;
  box.classList.toggle("hidden", !PLY.handoffOpen);
  if (!PLY.handoffOpen) { box.innerHTML = ""; return; }
  const targets = plyHandoffTargets();
  box.innerHTML = `<div class="ply-handoff-head">${appT("plyHandoffTitle")}</div>
    <div class="f-hint">${appT("plyHandoffHint")}</div>
    ${targets.length ? `<div class="ply-handoff-list">${targets.map(d => {
      const key = playbackDeviceKey(d), node = PB.nodes.find(n => n.node_id === d.node_id);
      return `<button type="button" class="ply-handoff-row" data-act="ply-handoff-pick" data-id="${esc(key)}" ${PLY.handoffBusy ? "disabled" : ""}>
        ${icon("speaker", 16)}<span class="q-info"><span class="q-title truncate">${esc(playbackDeviceLabel(d))}</span><span class="q-sub txt-faint truncate">${esc(node?.alias || d.node_id)} · ${esc(key)}</span></span>${icon("chevR", 14)}
      </button>`;
    }).join("")}</div>` : empty("speaker", appT("plyHandoffNone"), "", true)}`;
}
async function plyHandoffPick(rawKey) {
  const sourceKey = PLY.deviceKey, targetKey = String(rawKey || "");
  if (!sourceKey || !targetKey || targetKey === sourceKey || PLY.handoffBusy) return;
  const source = requirePlaybackDevice(sourceKey), target = requirePlaybackDevice(targetKey);
  if (!source || !target) return;
  const p = S.play[sourceKey] || {}, q = S.nodeQueue[sourceKey] || {};
  if (!p.session_id && !(q.tracks || []).length) { toast(appT("plyHandoffEmpty"), "warn"); return; }
  const name = playbackDeviceLabel(target.device);
  const ok = await confirmDlg({
    title: appT("plyHandoffConfirmTitle", { name }),
    message: appT("plyHandoffConfirmMessage", { name }),
    okText: appT("plyHandoffGo")
  });
  if (!ok || PLY.deviceKey !== sourceKey || !$("#ply-body")) return;
  await plyHandoffGo(sourceKey, targetKey);
}
async function plyHandoffGo(sourceKey, targetKey) {
  if (PLY.handoffBusy || PLY.deviceKey !== sourceKey) return;
  const source = requirePlaybackDevice(sourceKey), target = requirePlaybackDevice(targetKey);
  if (!source || !target) return;
  const p = S.play[sourceKey] || {}, q = S.nodeQueue[sourceKey] || {};
  if (!p.session_id && !(q.tracks || []).length) { toast(appT("plyHandoffEmpty"), "warn"); return; }
  PLY.handoffBusy = true; PLY.handoffOpen = false;
  paintPlayerHandoff(); paintPlayerLive();
  try {
    const r = await api("POST", "/playback/handoff", {
      source_device_key: sourceKey,
      target_device_key: targetKey,
      session_id: p.session_id || "",
      allow_replace: true
    });
    if (r && r.status) S.play[targetKey] = r.status;
    if (r && r.queue) S.nodeQueue[targetKey] = r.queue;
    toast(appT("plyHandoffDone", { name: playbackDeviceLabel(target.device) }), "ok");
    if (PLY.deviceKey === sourceKey && $("#ply-body")) await openPlayer(targetKey);
    else if (PB.deviceKey === sourceKey) await selectPlayerBar(targetKey);
  } catch (e) {
    toast(e.message, "err");
    await refreshPlayerBar();
    if (PLY.deviceKey === sourceKey) PLY.handoffOpen = true;
  } finally {
    PLY.handoffBusy = false;
    if (PLY.deviceKey === sourceKey) { paintPlayerHandoff(); paintPlayerLive(); }
  }
}

function paintPlayerAddToggle() {
  const b = $("#ply-add-toggle"); if (!b) return;
  b.classList.toggle("active", PLY.addOpen);
  b.setAttribute("aria-expanded", String(PLY.addOpen));
  b.innerHTML = `${icon(PLY.addOpen ? "minus" : "plus", 12)} ${appH("m870")}`;
}
function plyAddToggle() {
  PLY.addOpen = !PLY.addOpen;
  const box = $("#ply-add"); if (box) box.classList.toggle("hidden", !PLY.addOpen);
  paintPlayerAddToggle();
  if (PLY.addOpen) {
    // The first paged window is pulled when the panel actually opens, never
    // when the player modal does: opening the player no longer touches the
    // library at all.
    const win = PLY.addWin;
    if (PLY.addTab === "tracks" && !win.loaded && !win.busy && !win.error) plyAddLoad();
    paintPlayerAddPanel(); const s = $("#ply-add-search"); if (s && PLY.addTab === "tracks") s.focus();
  }
}
function plyAddTab(tab) {
  if (tab !== "tracks" && tab !== "playlists") return;
  PLY.addTab = tab;
  paintPlayerAddPanel();
  if (tab === "tracks") $("#ply-add-search")?.focus();
}
// Tapping the queue title expands the queue column to the whole viewport on phones and short
// windows (CSS class only, no history layer); the wide two-column layout has room already, so
// the tap is ignored there.
function plyQueueFullToggle() {
  if (window.matchMedia("(min-width: 900px) and (min-height: 620px)").matches) return;
  PLY.qFull = !PLY.qFull;
  const col = $("#ply-queue-col"); if (!col) return;
  col.classList.toggle("q-full", PLY.qFull);
  const btn = $("#ply-q-title");
  if (btn) {
    btn.setAttribute("aria-expanded", String(PLY.qFull));
    btn.title = appH(PLY.qFull ? "plyQCollapse" : "plyQExpand");
    const ic = btn.querySelector(".ply-q-exp-ic");
    if (ic) ic.innerHTML = icon(PLY.qFull ? "collapse" : "expand", 14);
  }
  if (PLY.qFull) $("#ply-qlist")?.querySelector(".q-row.cur")?.scrollIntoView({ block: "center" });
}
function paintPlayerAddPanel() {
  const playlists = PLY.addTab === "playlists";
  $("#ply-add-tracks")?.classList.toggle("hidden", playlists);
  $("#ply-add-playlists")?.classList.toggle("hidden", !playlists);
  for (const [tab, id] of [["tracks", "#ply-add-tab-tracks"], ["playlists", "#ply-add-tab-playlists"]]) {
    const b = $(id); if (!b) continue;
    const on = tab === PLY.addTab;
    b.classList.toggle("active", on); b.setAttribute("aria-selected", String(on));
  }
  if (playlists) paintPlayerAddPlaylists(); else paintPlayerAddList();
}
// Paged library window for the 单曲 tab: reuses /library/browse?category=tracks
// (page_size caps at 200, the same ceiling the old client-side slice applied).
// The search box forwards its query to the server with a 300ms debounce, so a
// 29 MB full-library dump never crosses the wire just to fill a checklist.
async function plyAddLoad(more = false) {
  const win = PLY.addWin;
  const q = win.q, seq = ++win.seq;
  if (!more) { win.items = []; win.total = 0; win.loaded = false; }
  win.busy = true; win.error = false;
  paintPlayerAddList();
  const page = more ? Math.floor(win.items.length / ADD_PAGE_SIZE) + 1 : 1;
  try {
    const r = await api("GET", "/library/browse?" + new URLSearchParams({
      category: "tracks", page: String(page), page_size: String(ADD_PAGE_SIZE),
      field: "all", sort: "name", direction: "asc", q
    }));
    if (seq !== win.seq) return;
    const items = ((r && r.items) || []).map(i => i && i.track).filter(t => t && t.id && t.decodable);
    if (more) {
      const seen = new Set(win.items.map(t => t.id));
      win.items = win.items.concat(items.filter(t => !seen.has(t.id)));
    } else {
      const seen = new Set();
      win.items = items.filter(t => !seen.has(t.id) && seen.add(t.id));
    }
    win.total = Number(r && r.total) || win.items.length;
    win.loaded = true;
  } catch (e) {
    if (seq !== win.seq) return;
    win.error = true;
  } finally {
    if (seq === win.seq) { win.busy = false; paintPlayerAddList(); }
  }
}
function plyAddCnt() {
  const win = PLY.addWin;
  const cnt = $("#ply-add-cnt");
  const left = Math.max(0, (Number(win.total) || 0) - win.items.length);
  if (cnt) cnt.textContent = appT("m883", { count: appN(PLY.addSel.size), count2: win.error || left <= 0 ? "" : appT("plyAddMoreHint", { count: appN(left) }) });
  const go = $("#ply-add-go");
  if (go) {
    go.disabled = PLY.addBusy || !PLY.addSel.size;
    go.innerHTML = `${icon(PLY.addBusy ? "refresh" : "plus", 14)} ${appH(PLY.addBusy ? "m829" : "m811")}`;
  }
}
async function loadAddPlaylists() {
  try { const pl = await api("GET", "/playlists"); S.playlists = Array.isArray(pl) ? pl : []; S.playlistsError = false; }
  catch (e) { S.playlistsError = true; }
}
// Library changes (device inventory invalidation, mount add/remove, scan
// completion surfacing through the devices stream) drop every track window:
// the paged rows and the metadata index are snapshots, not sources of truth.
function invalidateTrackWindows() {
  clearTimeout(PLY.addTimer);
  const win = PLY.addWin;
  win.seq++;
  win.items = []; win.total = 0; win.loaded = false; win.busy = false; win.error = false;
  S.tracks = []; S.tracksError = false;
  if (PLY.addOpen && PLY.addTab === "tracks" && $("#ply-add-list")) plyAddLoad();
}
function paintPlayerAddList() {
  const el = $("#ply-add-list"); if (!el) return;
  const win = PLY.addWin;
  if (win.error && !win.items.length) {
    el.innerHTML = empty("alert", appT("plyAddTracksLoadFailed"), `<button class="btn primary sm" data-act="ply-add-retry" data-tab="tracks">${icon("refresh", 14)} ${appH("m072")}</button>`, true);
    plyAddCnt();
    return;
  }
  if (!win.items.length && win.busy) {
    el.innerHTML = empty("refresh", I18n.t("features.loading"), "", true);
    plyAddCnt();
    return;
  }
  const rows = win.items.map(t => `
    <label class="ply-add-row ${PLY.addSel.has(t.id) ? "sel" : ""}">
      <input type="checkbox" data-change="ply-add-sel" data-id="${esc(t.id)}" ${PLY.addSel.has(t.id) ? "checked" : ""}>
      <span class="q-info">
        <span class="q-title truncate">${esc(t.title || t.id)}</span>
        <span class="q-sub txt-faint">${esc([t.artist, t.album].filter(Boolean).join(" · ") || "—")} · ${esc(t.codec || "?")}${t.duration_ms ? " · " + fmtDur(t.duration_ms) : ""}</span>
      </span>
    </label>`).join("");
  const more = win.total > win.items.length
    ? `<div class="acts mt4"><button type="button" class="btn xs ghost" data-act="ply-add-more" ${win.busy ? "disabled" : ""}>${icon("plus", 12)} ${appH("plyAddMore")}</button></div>` : "";
  el.innerHTML = rows || more ? rows + more : empty("search", appT("m884"), "", true);
  plyAddCnt();
}
function paintPlayerAddPlaylists() {
  const el = $("#ply-add-playlists"); if (!el) return;
  if (S.playlistsError && !S.playlists.length) {
    el.innerHTML = empty("alert", appT("plyAddPlaylistsLoadFailed"), `<button class="btn primary sm" data-act="ply-add-retry" data-tab="playlists">${icon("refresh", 14)} ${appH("m072")}</button>`, true);
    return;
  }
  el.innerHTML = S.playlists.length ? `<div class="ply-add-list">` + S.playlists.map(pl => `
    <div class="ply-add-row">
      <span class="q-info">
        <span class="q-title truncate">${esc(pl.name || pl.id)}</span>
        <span class="q-sub txt-faint">${appT("m867", { count: appN(Number(pl.count) || 0) })}</span>
      </span>
      <button type="button" class="btn xs ghost" data-act="ply-add-playlist" data-id="${esc(pl.id)}" ${PLY.addBusy ? "disabled" : ""}>${appH("m811")}</button>
    </div>`).join("") + `</div>` : empty("layers", appT("plyNoPlaylists"), "", true);
}
async function plyAddTracks(ids) {
  const deviceKey = PLY.deviceKey;
  const target = requirePlaybackDevice(deviceKey);
  if (!target || PLY.addBusy || !ids.length) return;
  PLY.addBusy = true; paintPlayerAddList(); paintPlayerAddPlaylists();
  try {
    const r = await api("POST", `/nodes/${enc(target.id)}/queue/batch`, { track_ids: ids, next: false, device_key: deviceKey });
    toast(appT("m885", { count: appN(ids.length), value: r && r.session_id ? appT("m832") : "" }), "ok");
    if (PLY.deviceKey === deviceKey) { PLY.addSel.clear(); paintPlayerAddList(); }
    await refreshPlayerBar();
  } catch (e) { toast(e.message, "err"); }
  finally {
    PLY.addBusy = false;
    if (PLY.deviceKey === deviceKey) { paintPlayerAddList(); paintPlayerAddPlaylists(); }
  }
}
async function plyAddGo() {
  await plyAddTracks(Array.from(PLY.addSel));
}
async function plyAddPlaylist(plID) {
  const deviceKey = PLY.deviceKey;
  const target = requirePlaybackDevice(deviceKey); if (!target || !plID || PLY.addBusy) return;
  let d;
  try { d = await api("GET", `/playlists/${enc(plID)}`); } catch (e) { toast(e.message, "err"); return; }
  if (PLY.deviceKey !== deviceKey) return;
  const ids = (d.items || []).filter(t => !t.missing && t.decodable !== false).map(t => t.track_id);
  if (!ids.length) { toast(appT("m886"), "warn"); return; }
  await plyAddTracks(ids);
}
function plySaveQueue() {
  const deviceKey = PLY.deviceKey, q = S.nodeQueue[deviceKey];
  const ids = ((q && q.tracks) || []).map(t => t.track_id);
  if (!ids.length) { toast(appT("m889"), "warn"); return; }
  openPlNew(ids, deviceKey);
}

/* ---------- 阶段 D2c 子轮一：事件接线、契约发布 ----------
   队列点按跳播与拖排的 document 监听原先由 app.js boot() 注册（click→onQueueRowTap、
   dblclick→onQueueDoubleClick、pointerdown/move/up/cancel→onQueuePointer 系）。现在随簇
   在本文件顶层注册：classic 顶层脚本先于岛模块、岛模块先于 DOMContentLoaded boot()，
   boot() 里 onClick/onEq* 的相对注册顺序与迁移前 boot 内一致；这几组监听各按自己的
   target 选择器过滤（.q-row / #pb-seek / #ply-eq-curve），互不重叠，先后不构成行为差。 */
document.addEventListener("click", onQueueRowTap);
document.addEventListener("dblclick", onQueueDoubleClick);
document.addEventListener("pointerdown", onQueuePointerDown);
document.addEventListener("pointermove", onQueuePointerMove);
document.addEventListener("pointerup", onQueuePointerUp);
document.addEventListener("pointercancel", onQueuePointerCancel);

/* 播放屏的 ACT/CHG 键自 app.js 的注册表逐字迁入（同收藏轮 browse.js/favorites 的先例）：
   ply-device-pick 与 sleep-set/sleep-cancel 服务控制台 dock 上的设备/睡眠浮层
   （sleepPopoverHtml 同时被主干播放条复用，两组键都出自本簇）；ply-*-open 是字段下钻
   （调用曲库岛发布的 openLibrary*）；ply-add 系、ply-handoff 系与 ply-save 是加轨与交接面板。
   pb-seek、pb-volume、pb-device-pick、pb-mode-set、play 系、queue-prev/next/jump/remove、
   queue-clear 系、ply-clear 与全部 ply-eq / ply-peq 系键按范围划分留在主干。 */
/* 阶段 island-library 切块：下钻目标 openLibrary* 住在曲库引擎里，而它不再随
   islands.js 出 boot——从控制台字段点下去时那座岛可能还没抓。引擎已在位直接调，
   时序与切块前逐拍一致；不在位则经主干登记的 islandLibraryReady() 等岛落地再调，
   失败与 openPlayerLazy 同口径报错。假 DOM harness 直接装载 browse 源码，走的
   就是第一行的同步路径。 */
function libraryIslandCall(name, args) {
  if (typeof globalThis[name] === "function") return globalThis[name].apply(null, args);
  const p = globalThis.islandLibraryReady && globalThis.islandLibraryReady();
  if (!p || typeof p.then !== "function") return undefined;
  return p.then(
    () => { if (typeof globalThis[name] === "function") return globalThis[name].apply(null, args); },
    () => { if (typeof toast === "function" && typeof appT === "function") toast(appT("m896"), "err"); }
  );
}
Object.assign(ACT, {
  "ply-device-pick": ds => { closeSleepPopovers(); return selectPlayerBar(ds.deviceKey || ""); },
  "sleep-set": ds => sleepSet(ds.id, Number(ds.min) || 0),
  "sleep-cancel": ds => sleepCancel(ds.id),
  "ply-artist-open": ds => libraryIslandCall("openLibraryArtist", [ds.name || ""]),
  "ply-album-open": ds => libraryIslandCall("openLibraryAlbum", [ds.artist || "", ds.album || ""]),
  "ply-genre-open": ds => libraryIslandCall("openLibraryGenre", [ds.name || ""]),
  "ply-year-open": ds => libraryIslandCall("openLibraryYear", [ds.name || ""]),
  "ply-add-toggle": () => plyAddToggle(),
  "ply-q-fullscreen": () => plyQueueFullToggle(),
  "ply-add-retry": async ds => {
    if (ds.tab === "playlists") { await loadAddPlaylists(); paintPlayerAddPlaylists(); }
    else { await plyAddLoad(); }
  },
  "ply-add-more": () => plyAddLoad(true),
  "ply-add-tab": ds => plyAddTab(ds.tab),
  "ply-add-playlist": ds => plyAddPlaylist(ds.id),
  "ply-add-go": () => plyAddGo(),
  "ply-handoff-toggle": () => plyHandoffToggle(),
  "ply-handoff-pick": ds => plyHandoffPick(ds.id),
  "ply-save": () => plySaveQueue()
});
Object.assign(CHG, {
  "ply-seek": async el => {
    PLY.dragging = false;
    const deviceKey = PLY.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target) return;
    // 与播放条滑杆同一乐观口径：写窗口内轮询不回跳，失败后下一次绘制落回真值。
    PLY.seekPending++; paintPlayerLive();
    try { await api("POST", `/nodes/${enc(target.id)}/seek`, { position_ms: Number(el.value), device_key: deviceKey }); }
    catch (e) { toast(e.message, "err"); }
    finally { PLY.seekPending = Math.max(0, PLY.seekPending - 1); }
    refreshPlayerBar();
  },
  "ply-volume": async el => {
    PLY.volDrag = false;
    const deviceKey = PLY.deviceKey;
    const target = requirePlaybackDevice(deviceKey); if (!target) return;
    PLY.volPending++; paintPlayerLive();
    try { await api("POST", `/nodes/${enc(target.id)}/volume`, { volume: Number(el.value), device_key: deviceKey }); }
    catch (e) { toast(e.message, "err"); }
    finally { PLY.volPending = Math.max(0, PLY.volPending - 1); }
    refreshPlayerBar();
  },
  "ply-add-sel": (el, ds) => {
    if (el.checked) PLY.addSel.add(ds.id); else PLY.addSel.delete(ds.id);
    const row = el.closest(".ply-add-row"); if (row) row.classList.toggle("sel", el.checked);
    plyAddCnt();
  },
});

/* 打包后模块作用域不等于全局，主干按老名字调用的一切靠这段发布块补回 globalThis
   （与 packages/favorites/engine.js 尾部同一手法）。名单口径 = 本文件之外还在引用它的
   地方：assets/app.js（播放条壳 sleepPopoverHtml:1625 / paintSleepPopover:1780、
   paintDeviceMenu 与 queueRemove/queueClearPending 的 closeSleepPopovers:1553/2090/2128、
   设备事件流与 selectPlayerBar 的 openPlayer:1362/1637/1647、播放列表保存回放的
   openPlayer:3319、syncPlayUI/queueAfter 的 paintPlayerLive:1735/2086/2098/2140/3497/3503、
   invalidateDeviceInventory 的 invalidateTrackWindows:1454、ACT 留主键的
   ply-save-queue 之外的 pb-mode-set:4783 与 appLanguageChanged:4845–4849、
   onInput 的 plyAddLoad/paintPlayerAddList:4967–4968、ACT "pb-eq":4902 的 openPlayer）、
   assets/experience.js 的 typeof closeSleepPopovers 守卫:93、assets/terminal-center.js:1342
   的 openPlayer，以及 vm harness：player-bar.test.cjs 直接调用 openPlayer/paintPlayerLive/
   onQueueRowTap、onQueueDoubleClick、onQueuePointer 系、playerShell/plyQueueFullToggle/
   plyAddToggle/plyAddPlaylist/sleepSet/sleepCancel/playerQueueDuration/queueDragHold/QD 等，
   并在背景板用例里直接 await refreshPlayerSpectrum() 走一轮取数（阶段 D2c 子轮二随接线
   一起进来），connection-banner.test.cjs 调用 openPlayer/plyAddToggle/plyAddTab 并重写
   paintPlayerLive。
   余下名字整表随发表面发布（收藏轮口径）：e2e/player.spec.js 与未来的岛壳接管都把整张
   表面当契约，新增对外符号就加进这张表。QD_TAP_* / QD_JUMP_AT 是模块内可变的点按计数
   let 标量，主干与 harness 均不读取，发布只会留下过期快照，故刻意不发。 */
Object.assign(globalThis, {
  ADD_PAGE_SIZE, openPlayer, playerShell, plyTag, plyDrill, fmtKHz, plyAudioSpec,
  ratePairTip, underrunTip, PLY_BUFFER_FULL_MS, bufferMeterHtml, paintPlayerLive,
  SLEEP_LABELS, sleepRemain, sleepPopoverHtml, paintSleepPopover, closeSleepPopovers,
  sleepSet, sleepCancel, queueReorderStart, playerQueueList, Q_BUFFER, Q_ROW_FALLBACK,
  Q_ROW_GAP, queueRowHeight, setQueueHTML, playerQueueDuration, paintQueueViewport,
  QD_TAP_MS, queueRowJump, onQueueRowTap, onQueueDoubleClick, Q_HOLD_MS, Q_MOVE_PX,
  Q_EDGE_PX, Q_EDGE_STEP, Q_POLL_HOLD_MS, Q_FLIP_MS, Q_SETTLE_MS, Q_EASE, Q_LIFT_PX,
  queueDragOrder, queueDragView, queueFlip, queueIndexes, queueRemember, queueFlipRestore,
  queueGhost, queueLift, queueDragPaint, queueDragRelease, queueDragStart, queueDragHold,
  queueDragRow, onQueuePointerDown, queueDragEdge, onQueuePointerMove, onQueuePointerUp,
  onQueuePointerCancel, queueSingleMove, queueDragCommit, plyHandoffTargets,
  plyHandoffToggle, paintPlayerHandoff, plyHandoffPick, plyHandoffGo, paintPlayerAddToggle,
  plyAddToggle, plyAddTab, plyQueueFullToggle, paintPlayerAddPanel, plyAddLoad, plyAddCnt,
  loadAddPlaylists, invalidateTrackWindows, paintPlayerAddList, paintPlayerAddPlaylists,
  plyAddTracks, plyAddGo, plyAddPlaylist, plySaveQueue,
  // 阶段 D2c 子轮二：频谱宿主接线随迁本文件，主干不再自带这两个名字，e2e 与 harness
  // 仍按老名字调用，所以补进发表面（refreshPlayerSpectrum 有直接用例，plyFxPollStart
  // 是开屏链上的一环，整表口径一起发）。
  plyFxPollStart, refreshPlayerSpectrum
});

