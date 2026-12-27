"use strict";

I18n.register("topology", {
  title: ["设备拓扑", "裝置拓撲", "Device topology"],
  listTitle: ["播放设备", "播放裝置", "Playback devices"],
  mapBtn: ["拓扑", "拓撲", "Map"],
  listBtn: ["列表", "列表", "List"],
  refresh: ["刷新", "重新整理", "Refresh"],
  addTerminal: ["SSH 添加终端", "SSH 新增終端", "Add terminal via SSH"],
  layerServer: ["服务端", "伺服器", "Server"],
  layerTerminals: ["终端", "終端", "Terminals"],
  layerOutputs: ["输出设备", "輸出裝置", "Outputs"],
  legend: ["图例", "圖例", "Legend"],
  stOnline: ["在线", "在線", "Online"],
  stPlaying: ["播放中", "播放中", "Playing"],
  stOffline: ["离线", "離線", "Offline"],
  stPending: ["待确认", "待確認", "Pending"],
  heartbeat: ["最近心跳", "最近心跳", "Last heartbeat"],
  groupLabel: ["分组", "分組", "Group"],
  outputsCount: ["{count} 个输出", "{count} 個輸出", "{count} outputs"],
  loading: ["正在读取拓扑…", "正在讀取拓撲…", "Reading the topology…"],
  noNodes: ["尚无终端，先添加一个。", "尚無終端，請先新增一個。", "No terminals yet. Add one to fill in the topology."],
  noMatches: ["没有匹配的终端。", "沒有相符的終端。", "No terminals match the current filter."],
  noOnline: ["在线终端为空，离线终端收纳在下方。", "在线終端為空，離線終端收納在下方。", "No terminal is online. Offline terminals are collected below."],
  offlineTitle: ["{count} 台终端离线", "{count} 台終端離線", "{count} terminals offline"],
  showOffline: ["展开", "展開", "Show"],
  hideOffline: ["收起", "收起", "Hide"],
  pendingHint: ["局域网发现的终端，认领后进入拓扑。", "區域網發現的終端，認領後進入拓撲。", "Terminals found on the network. Claim one to bring it into the topology."],
  detailEmpty: ["选择一个终端，在这里查看详情与推流操作。", "選擇一個終端，在此檢視詳情與推流操作。", "Select a terminal to see its details and cast actions here."],
  sheetClose: ["收起详情", "收起詳情", "Close details"],
  devNone: ["无输出设备", "無輸出裝置", "No outputs"],
  devLoading: ["输出设备读取中…", "輸出裝置讀取中…", "Reading outputs…"],
  devsShow: ["展开输出", "展開輸出", "Show outputs"],
  devsHide: ["收起输出", "收起輸出", "Hide outputs"],
  devCast: ["设为输出", "設為輸出", "Use as output"],
  actCast: ["推流", "推流", "Cast"],
  actCastHint: ["在该终端的输出上打开播放器。", "在該終端的輸出上開啟播放器。", "Open the player on this terminal's output."],
  actRename: ["改名", "改名", "Rename"],
  actAuth: ["授权", "授權", "Authorize"],
  actRevoke: ["撤销授权", "撤銷授權", "Revoke access"],
  actStop: ["断开", "斷開", "Stop"],
  actFull: ["完整详情", "完整詳情", "Full details"],
  modeAria: ["拓扑视图切换", "拓撲視圖切換", "Topology view mode"],
  pendingLayer: ["待确认 · {count}", "待確認 · {count}", "Pending · {count}"],
  pendingCardHint: ["局域网发现，尚未入网。", "區域網發現，尚未入網。", "Found on the network, not claimed yet."],
  ctrlLayer: ["控制器", "控制器", "Controllers"],
  ctrlHint: ["已授权的播放控制器，可控制播放，不进入管理。", "已授權的播放控制器，可控制播放，不進入管理。", "Authorized playback controllers. They control playback but cannot administer."],
  ctrlIP: ["来源地址", "來源位址", "Source address"],
  ctrlUsed: ["最近使用", "最近使用", "Last used"],
  ctrlAdded: ["授权时间", "授權時間", "Granted"],
  ctrlNever: ["尚未使用", "尚未使用", "Not used yet"],
  actRevokeGrant: ["撤销授权", "撤銷授權", "Revoke"],
  grantRevoked: ["已撤销该控制器的播放授权。", "已撤銷該控制器的播放授權。", "That controller's playback grant was revoked."],
  netLayer: ["网络播放设备", "網路播放裝置", "Network playback devices"],
  netHint: ["只显示在线的网络输出；离线的会自动离开拓扑。启用、配对与移除在设备列表里进行。", "只顯示在線的網路輸出；離線的會自動離開拓撲。啟用、配對與移除在裝置列表裡進行。", "Only online network outputs appear; offline ones leave the topology on their own. Enabling, pairing and removal live in the device list."],
  netDisabled: ["未启用", "未啟用", "Not enabled"],
  idleBtn: ["空闲链路", "空閒鏈路", "Idle links"],
  idleHint: ["开启后为就绪但未播放的输出画一条静态细线。", "開啟後為就緒但未播放的輸出畫一條靜態細線。", "Draw a static hairline to outputs that are ready but idle."],
  aggregateFail: ["拓扑聚合读取失败：{message}", "拓撲聚合讀取失敗：{message}", "The topology read failed: {message}"]
});
const tpT = (key, params) => I18n.t("topology." + key, params);

const TP_IDLE_KEY = "zephyr-topology-idle-links", TP_MODE_KEY = "zephyr-topology-mode", TP_DEV_KEY = "zephyr-topology-server-outputs", TP_SLOW_MS = 15000;
function tpIdlePref() {
  try { return localStorage.getItem(TP_IDLE_KEY) === "1"; } catch (e) { return false; }
}
// The host's own outputs fold away by default; a user who opened them once keeps them open.
function tpServerOpenPref() {
  try { return localStorage.getItem(TP_DEV_KEY) === "1"; } catch (e) { return false; }
}
// The page keeps one header across both modes, so the choice the user last made wins over the
// width heuristic; the media query is only the first-run default.
function tpStoredMode() {
  try { const v = localStorage.getItem(TP_MODE_KEY); return v === "map" || v === "list" ? v : ""; } catch (e) { return ""; }
}
function tpNarrow() {
  try { return window.matchMedia("(max-width: 720px)").matches; } catch (e) { return false; }
}
function tpMotionOK() {
  try { return !window.matchMedia("(prefers-reduced-motion: reduce)").matches; } catch (e) { return true; }
}
// mode: what the user picked. The controller, network and discovery layers each keep their own
// slow clock, so a 4 s repaint cycle does not turn into a 4 s discovery poll.
const TOPO = {
  mode: tpStoredMode() || "map", selected: "", device: "", offline: false, playLoaded: new Set(),
  open: new Set(), serverOpen: tpServerOpenPref(),
  links: {}, idle: tpIdlePref(), controllers: null, controller: "", controllerAt: 0, controllerBlocked: false,
  network: null, networkAt: 0, networkBlocked: false,
  discoveryAt: 0, fail: "", busy: null
};

function tpActive() {
  return S.view === "devices" && TOPO.mode === "map";
}
function tpRoot() {
  return $("#view .tp-root");
}
function tpNodeState(n) {
  if (n.status !== "online") return "offline";
  return n.playing ? "playing" : "online";
}
function tpDeviceKey(id, d) {
  return playbackDeviceKey(d) || id + "::" + d.hw;
}
// A card already names its terminal, so the address under an output shows only the hardware part.
function tpDevTail(key) {
  const cut = key.indexOf("::");
  return cut > 0 ? key.slice(cut + 2) : key;
}
function tpPlayable(n, d) {
  return n.status === "online" && !!d.enabled && !!d.present && !!d.online;
}
function tpDeviceState(n, d, key) {
  if (key === PB.deviceKey) return "current";
  if (!tpPlayable(n, d)) return d.present ? "off" : "absent";
  const play = S.nodePlay[key];
  if (play) return n.playing && play.connected !== false ? "live" : "ready";
  // Before a per-output read lands for this terminal, the aggregate's link row says which
  // output carries the sound, so a playing terminal is not shown with every output lit.
  const link = TOPO.links[n.node_id];
  if (link && link.playing) return link.device_key ? (key === link.device_key ? "live" : "ready") : "live";
  return "ready";
}
function tpTerminals() {
  return filteredNodes().filter(n => !n.local);
}
// The map reads the same merged discovery list the device-list card manages, and shows only the
// registered rows that are online right now — an offline speaker leaves without a manual refresh.
function tpNetDevices() {
  return Array.isArray(TOPO.network) ? TOPO.network.filter(r => r && r.online === true && r.device_key) : [];
}
function tpServerNode() {
  return S.nodes.find(n => n.local) || { node_id: "local", alias: "", local: true, status: "online" };
}
function tpSelectedController() {
  return (TOPO.controllers || []).find(g => g.id === TOPO.controller) || null;
}
function shellTopology() {
  return `<section class="tp-root" data-tp-mode="${TOPO.mode}" data-tp-idle="${TOPO.idle ? "yes" : "no"}" data-tp-sheet="${TOPO.device ? "yes" : "no"}">
    <div class="tp-bar" data-markup="">${tpBarMarkup()}</div>
    <div class="tp-stage"><svg class="tp-links" aria-hidden="true"></svg><div class="tp-map" data-markup="">${tpMapMarkup()}</div><aside class="tp-detail" id="tp-detail" aria-live="polite" data-markup="">${tpDetailMarkup()}</aside></div>
    <div class="tp-offline" role="status" data-markup="">${tpOfflineMarkup()}</div>
  </section>`;
}
function tpSetMarkup(el, html) {
  if (!el || el.dataset.markup === html) return;
  el.innerHTML = html;
  el.dataset.markup = html;
}
// The heartbeat counter is the one thing in the map that moves on every poll, so its text stays out
// of the markup string and is written into the existing node afterwards. A refresh that changes
// nothing else then reuses the cards, which is what keeps hover, transitions and the link dashes
// from restarting under the 4 s cycle.
function tpAgoCell(value, fallback) {
  const raw = String(value || "");
  return `<span class="tp-ago" data-ago="${esc(raw)}">${raw ? "" : esc(fallback === undefined ? tcT("notReported") : fallback)}</span>`;
}
function tpPatchAgo(el) {
  if (!el || typeof el.querySelectorAll !== "function") return;
  for (const cell of el.querySelectorAll("[data-ago]")) {
    const raw = cell.dataset ? cell.dataset.ago : "";
    if (!raw) continue;
    const text = tcAgo(Number(raw));
    if (cell.textContent !== text) cell.textContent = text;
  }
}
function tpBarMarkup() {
  // The bar is the page header, so it survives the switch to the list; only the map's own
  // chrome rides along with the map. 添加终端 stays out of list mode because the workspace
  // header already carries it.
  const map = TOPO.mode === "map";
  return `<h1>${icon(map ? "layers" : "speaker", 20)} ${esc(tpT(map ? "title" : "listTitle"))}</h1>
    <div class="tp-modes" role="group" aria-label="${esc(tpT("modeAria"))}">${[["map", "layers", tpT("mapBtn")], ["list", "listView", tpT("listBtn")]].map(([mode, glyph, name]) =>
    `<button type="button" class="btn ghost sm ${TOPO.mode === mode ? "active" : ""}" data-act="tp-mode" data-mode="${mode}" aria-pressed="${TOPO.mode === mode}">${icon(glyph, 14)} ${esc(name)}</button>`).join("")}</div>
    <span class="spacer"></span>${map ? `
    <div class="tp-legend"><span>${esc(tpT("legend"))}</span>${[["online", tpT("stOnline")], ["playing", tpT("stPlaying")], ["pending", tpT("stPending")], ["offline", tpT("stOffline")]].map(([kind, name]) =>
    `<span class="tp-legend-item"><span class="tp-dot tp-dot-${kind}" aria-hidden="true"></span>${esc(name)}</span>`).join("")}</div>
    <button type="button" class="btn ghost sm ${TOPO.idle ? "active" : ""}" data-act="tp-idle" aria-pressed="${TOPO.idle}" title="${esc(tpT("idleHint"))}">${icon("activity", 14)} ${esc(tpT("idleBtn"))}</button>
    <button type="button" class="btn primary sm" data-act="wz-open">${icon("plus", 14)} ${esc(tpT("addTerminal"))}</button>` : ""}
    <button type="button" class="btn ghost sm" data-act="tp-refresh">${icon("refresh", 15)} ${esc(tpT("refresh"))}</button>`;
}
function tpMapMarkup() {
  const parts = [tpServerMarkup()];
  if (TC.loading) return parts.join("") + `<p class="tp-hint">${esc(tpT("loading"))}</p>`;
  const list = tpTerminals(), online = list.filter(n => n.status === "online");
  if (!list.length) {
    parts.push(`<div class="tp-empty">${icon("server", 24)}<p>${esc(tpT(S.nodes.length > 1 ? "noMatches" : "noNodes"))}</p><button type="button" class="btn primary sm" data-act="wz-open">${icon("plus", 14)} ${esc(tpT("addTerminal"))}</button></div>`);
  } else {
    parts.push(`<div class="tp-layer">${esc(tpT("layerTerminals"))} · ${esc(I18n.number(online.length))}</div>`);
    parts.push(online.length ? `<div class="tp-nodes">${online.map(tpNodeMarkup).join("")}</div>` : `<p class="tp-hint">${esc(tpT("noOnline"))}</p>`);
  }
  const net = tpNetMarkup();
  if (net) parts.push(net);
  if (TC.admin && TC.discovery.items.length) parts.push(tpPendingMarkup(TC.discovery.items));
  parts.push(tpControllerMarkup());
  if (TOPO.fail) parts.push(`<p class="tp-fail" role="status">${esc(tpT("aggregateFail", { message: TOPO.fail }))}</p>`);
  return parts.join("");
}
function tpServerMarkup() {
  const n = tpServerNode();
  // AirPlay speakers are host device rows, and the network layer shows the same endpoints; a
  // device that layer renders leaves the host's own output list so it appears exactly once.
  const shown = new Set(tpNetDevices().map(r => r.device_key));
  const devs = (S.nodeDevs[n.node_id] || []).filter(d => !shown.has(tpDeviceKey(n.node_id, d)));
  const live = PB.deviceKey && playbackNodeID(PB.deviceKey) === n.node_id;
  // The host opens the same detail pane as a terminal, so its card carries the node
  // identifier and the selection state; only agent-only chrome stays off it. Its outputs are
  // the same row list a terminal card uses, folded by default and staying folded while the
  // host carries the sound: four driver rows pushed every terminal below the fold, and the
  // fold that hides them must not hide the output that can still be stopped — so a collapsed
  // live host keeps showing that one row, and only that one.
  const open = TOPO.serverOpen;
  const only = open || !live ? null : devs.filter(d => tpDeviceKey(n.node_id, d) === PB.deviceKey).slice(0, 1)[0] || null;
  return `<div class="tp-server" data-server="yes" data-state="${tpNodeState(n)}" data-selected="${TOPO.selected === n.node_id ? "yes" : "no"}"${live ? ' data-live="yes"' : ""}>
    <button type="button" class="tp-node-title" data-act="tp-select" data-id="${esc(n.node_id)}" aria-pressed="${TOPO.selected === n.node_id}">${icon("server", 16)}<span>${esc(tcHostAlias(n) || tpT("layerServer"))}</span>${statusBadge(n.status)}</button>
    <span class="sub">${esc(tpT("outputsCount", { count: I18n.number(devs.length) }))}</span>${devs.length ? `
    <button type="button" class="btn ghost xs" data-act="tp-server-devs" aria-expanded="${open}">${esc(tpT(open ? "devsHide" : "devsShow"))}</button>` : ""}${devs.length && only ? `
    <div class="tp-node-devs">${tpDeviceRows(n, [only])}</div>` : ""}${devs.length && open ? `
    <div class="tp-node-devs"><span class="lbl">${esc(tpT("layerOutputs"))}</span>${tpDeviceRows(n, devs)}</div>` : ""}${devs.length ? "" : `
    <span class="sub">${esc(tpT("devNone"))}</span>`}
  </div>`;
}
function tpDeviceActions(n, d, key, stoppable) {
  const pick = tpPlayable(n, d) ? `<button type="button" class="btn ${key === PB.deviceKey ? "primary" : "ghost"} xs" data-act="pb-device-pick" data-device-key="${esc(key)}" aria-pressed="${key === PB.deviceKey}">${esc(tpT("devCast"))}</button>` : "";
  const stop = stoppable ? `<button type="button" class="btn ghost xs" data-act="play-stop" data-id="${esc(key)}" title="${esc(tpT("actStop"))}">${icon("stop", 12)}</button>` : "";
  return pick || stop ? `<span class="tp-dev-acts">${stop}${pick}</span>` : "";
}
function tpNodeMarkup(n) {
  const id = n.node_id, devs = S.nodeDevs[id], live = PB.deviceKey && playbackNodeID(PB.deviceKey) === id;
  // On a phone the card is a tree node whose outputs fold under it; wide screens always show them
  // inline, so data-open only decides what the narrow layout hides.
  const open = tpNarrow() ? TOPO.open.has(id) : true;
  return `<article class="tp-node" data-node-id="${esc(id)}" data-state="${tpNodeState(n)}" data-auth="${n.authorized === false ? "no" : "yes"}" data-selected="${TOPO.selected === id ? "yes" : "no"}" data-open="${open ? "yes" : "no"}" data-link="yes"${live ? ' data-live="yes"' : ""}>
    <button type="button" class="tp-node-title" data-act="tp-select" data-id="${esc(id)}" aria-expanded="${open}" aria-pressed="${TOPO.selected === id}">${icon("speaker", 15)}<span>${esc(n.alias || shortId(id))}</span>${statusBadge(n.status)}${tcTransportBadge(n)}${n.authorized === undefined ? "" : authBadge(n)}<span class="tp-node-fold" aria-hidden="true">${icon("chevR", 13)}</span></button>
    <div class="tp-node-meta"><span class="mono">${esc(n.ip || tcT("tcIPNotReported"))}</span><span>${esc(tpT("heartbeat"))} · ${tpAgoCell(n.last_seen)}</span>${n.group ? `<span>${esc(tpT("groupLabel"))} · ${esc(n.group)}</span>` : ""}</div>
    <div class="tp-node-devs"><span class="lbl">${esc(tpT("layerOutputs"))}</span>${tpDeviceRows(n, devs)}</div>
    <div class="tp-node-acts">${tpNodeActions(n, devs)}</div>
  </article>`;
}
function tpDeviceRows(n, devs) {
  const id = n.node_id;
  if (!Array.isArray(devs)) return `<span class="tp-hint">${esc(tpT("devLoading"))}</span>`;
  if (!devs.length) return `<span class="tp-hint">${esc(tpT("devNone"))}</span>`;
  return devs.map(d => {
    const key = tpDeviceKey(id, d), state = tpDeviceState(n, d, key), stoppable = n.playing && (state === "live" || key === PB.deviceKey);
    return `<div class="tp-dev" data-device-key="${esc(key)}" data-state="${state}" data-selected="${TOPO.device === key ? "yes" : "no"}">
      <button type="button" class="tp-dev-body" data-act="tp-select" data-id="${esc(id)}" data-key="${esc(key)}" title="${esc(key)}"><span class="tp-dev-name">${esc(tcDeviceName(d))}</span><span class="tp-dev-key">${esc(tpDevTail(key))}</span></button>
      ${tpDeviceActions(n, d, key, stoppable)}
    </div>`;
  }).join("");
}
function tpNodeActions(n, devs) {
  const id = n.node_id, playable = Array.isArray(devs) ? devs.filter(d => tpPlayable(n, d)) : [];
  const rename = n.local ? "" : `<button type="button" class="btn ghost xs" data-act="node-config" data-id="${esc(id)}">${icon("edit", 12)} ${esc(tpT("actRename"))}</button>`;
  const auth = n.local ? "" : `<button type="button" class="btn ghost xs" data-act="${n.authorized ? "node-revoke" : "node-auth"}" data-id="${esc(id)}">${esc(tpT(n.authorized ? "actRevoke" : "actAuth"))}</button>`;
  const cast = `<button type="button" class="btn ${playable.length ? "primary" : "ghost"} xs" data-act="tp-cast" data-id="${esc(id)}" ${playable.length ? "" : "disabled"} title="${esc(playable.length ? tpT("actCastHint") : tpT("devNone"))}">${icon("send", 12)} ${esc(tpT("actCast"))}</button>`;
  return rename + auth + cast;
}
// Pending terminals sit outside the ring as dashed cards: they are candidates, not part of the
// chain yet. The buttons reuse the workspace handlers so a claim stays single-sourced.
function tpPendingMarkup(items) {
  const d = TC.discovery;
  return `<div class="tp-layer">${esc(tpT("pendingLayer", { count: I18n.number(items.length) }))}</div>
    <p class="tp-hint">${esc(tpT("pendingHint"))}</p><div class="tp-pending">${items.map(a => {
    const locked = d.pending.has(a.id), fp = String(a.fingerprint || "");
    return `<article class="tp-card" data-tp-kind="pending" data-state="pending"${locked ? ' data-busy="yes"' : ""}>
      <span class="tp-dot tp-dot-pending" aria-hidden="true"></span><strong class="mono">${esc(a.ip || tcT("notReported"))}</strong>
      <span class="sub">${esc([a.arch, a.version].filter(Boolean).join(" · ") || tcT("notReported"))}</span>
      <span class="sub mono" title="${esc(tpT("pendingCardHint"))}">${esc(fp.slice(0, 12) || tcT("notReported"))}</span>${d.errors.has(a.id) ? `<span class="tp-card-err" role="status">${esc(tcT("tcDiscoveryActionFailed", { message: d.errors.get(a.id) }))}</span>` : ""}
      <span class="tp-card-acts"><button type="button" class="btn primary xs" data-act="tc-discovery-claim" data-id="${esc(a.id)}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryAdd"))}</button><button type="button" class="btn ghost xs" data-act="tc-discovery-ignore" data-id="${esc(a.id)}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryIgnore"))}</button></span>
    </article>`;
  }).join("")}</div>`;
}
function tpControllerMarkup() {
  const list = TOPO.controllers;
  if (!Array.isArray(list) || !list.length) return "";
  return `<div class="tp-layer">${esc(tpT("ctrlLayer"))} · ${esc(I18n.number(list.length))}</div>
    <p class="tp-hint">${esc(tpT("ctrlHint"))}</p><div class="tp-cards">${list.map(g => {
    const used = Number(g.last_used_at || 0);
    return `<article class="tp-card" data-tp-kind="controller" data-grant-id="${esc(g.id)}" data-selected="${TOPO.controller === g.id ? "yes" : "no"}">
      <button type="button" class="tp-card-title" data-act="tp-ctrl" data-id="${esc(g.id)}" aria-pressed="${TOPO.controller === g.id}">${icon("wifi", 14)}<span>${esc(g.label || tpT("ctrlLayer"))}</span></button>
      <span class="sub mono">${esc(g.ip || tcT("notReported"))}</span>
      <span class="sub">${tpAgoCell(used, tpT("ctrlNever"))}</span>
    </article>`;
  }).join("")}</div>`;
}
function tpNetMarkup() {
  const rows = tpNetDevices();
  if (!rows.length) return "";
  return `<div class="tp-layer">${esc(tpT("netLayer"))} · ${esc(I18n.number(rows.length))}</div>
    <p class="tp-hint">${esc(tpT("netHint"))}</p><div class="tp-cards">${rows.map(tpNetCard).join("")}</div>`;
}
// A network output card keeps the two playback controls an output row already offers — use as
// output, and stop while it is the current one. Registration and pairing stay in the list card,
// so the switch that decides what may play keeps a single home.
function tpNetCard(r) {
  const key = String(r.device_key), current = key === PB.deviceKey;
  const acts = `${current ? `<button type="button" class="btn ghost xs" data-act="play-stop" data-id="${esc(key)}" title="${esc(tpT("actStop"))}">${icon("stop", 12)}</button>` : ""}${r.enabled ? `<button type="button" class="btn ${current ? "primary" : "ghost"} xs" data-act="pb-device-pick" data-device-key="${esc(key)}" aria-pressed="${current}">${esc(tpT("devCast"))}</button>` : ""}`;
  return `<article class="tp-card" data-tp-kind="netdev" data-net-kind="${esc(String(r.kind || ""))}" data-device-key="${esc(key)}" data-enabled="${r.enabled ? "yes" : "no"}">
    <span class="tp-net-head"><span class="tp-dot tp-dot-online" aria-hidden="true"></span><strong>${esc(r.name || key)}</strong>${tcNetworkKindBadge(r.kind)}${r.enabled ? "" : badge(tpT("netDisabled"), "warn")}</span>
    <span class="sub mono">${esc(r.address || tcT("notReported"))}</span>${acts ? `
    <span class="tp-card-acts">${acts}</span>` : ""}
  </article>`;
}
function tpOfflineMarkup() {
  const offline = tpTerminals().filter(n => n.status !== "online");
  if (!offline.length) return "";
  return `<span class="tp-dot tp-dot-offline" aria-hidden="true"></span><span>${esc(tpT("offlineTitle", { count: I18n.number(offline.length) }))}</span>
    ${TOPO.offline ? `<div class="tp-offlist">${offline.map(tpOfflineChip).join("")}</div>` : ""}<span class="spacer"></span>
    <button type="button" class="btn ghost xs" data-act="tp-offline" aria-expanded="${TOPO.offline}">${esc(tpT(TOPO.offline ? "hideOffline" : "showOffline"))}</button>`;
}
function tpOfflineChip(n) {
  return `<button type="button" class="tp-offchip" data-act="tp-select" data-id="${esc(n.node_id)}" data-state="offline">${icon("speaker", 13)}<span>${esc(n.alias || shortId(n.node_id))}</span><span class="tp-dev-key">${tpAgoCell(n.last_seen)}</span>${n.authorized === false ? authBadge(n) : ""}</button>`;
}
function tpControllerDetail(g) {
  const used = Number(g.last_used_at || 0), made = Number(g.created_at || 0);
  return `<div class="tp-detail-head"><h2>${icon("wifi", 16)} ${esc(g.label || tpT("ctrlLayer"))}</h2>${badge(tpT("ctrlLayer"), "info")}</div>
    <div class="tp-detail-acts"><button type="button" class="btn danger sm" data-act="tp-grant-revoke" data-id="${esc(g.id)}">${icon("stop", 13)} ${esc(tpT("actRevokeGrant"))}</button></div>
    <dl class="tp-ctrl-info"><dt>${esc(tpT("ctrlIP"))}</dt><dd class="mono">${esc(g.ip || tcT("notReported"))}</dd>
      <dt>${esc(tpT("ctrlUsed"))}</dt><dd>${tpAgoCell(used, tpT("ctrlNever"))}</dd>
      <dt>${esc(tpT("ctrlAdded"))}</dt><dd>${tpAgoCell(made)}</dd></dl>
    <p class="tp-hint">${esc(tpT("ctrlHint"))}</p>`;
}
function tpDetailMarkup() {
  if (TOPO.controller && !tpSelectedController()) TOPO.controller = "";
  if (TOPO.controller) return tpControllerDetail(tpSelectedController());
  const n = S.nodes.find(x => x.node_id === TOPO.selected);
  if (!n) return `<div class="tp-empty">${icon("layers", 22)}<p>${esc(tpT("detailEmpty"))}</p></div>`;
  const id = n.node_id, devs = S.nodeDevs[id], playable = Array.isArray(devs) ? devs.filter(d => tpPlayable(n, d)) : [];
  const target = playable.map(d => tpDeviceKey(id, d)).find(key => key === PB.deviceKey) || (playable[0] ? tpDeviceKey(id, playable[0]) : "");
  // The drawer's own tab nav is hidden here, so the panel always shows the overview slice.
  TC.detailTab = "overview";
  return `<div class="tp-detail-head"><h2>${icon(n.local ? "server" : "speaker", 16)} ${esc(n.local ? tcHostAlias(n) || shortId(id) : n.alias || shortId(id))}</h2>${statusBadge(n.status)}${!n.local && n.authorized !== undefined ? authBadge(n) : ""}<button type="button" class="btn ghost xs tp-close" data-act="tp-close" aria-label="${esc(tpT("sheetClose"))}">${icon("x", 14)}</button></div>
    <div class="tp-detail-acts">
      ${target ? `<button type="button" class="btn primary sm" data-act="tp-cast" data-id="${esc(id)}">${icon("send", 13)} ${esc(tpT("actCast"))}</button>` : ""}
      ${target && n.playing ? `<button type="button" class="btn danger sm" data-act="play-stop" data-id="${esc(target)}">${icon("stop", 13)} ${esc(tpT("actStop"))}</button>` : ""}
      <button type="button" class="btn ghost sm" data-act="node-open" data-id="${esc(id)}">${esc(tpT("actFull"))}</button>
    </div>
    <div class="tp-node-devs"><span class="lbl">${esc(tpT("layerOutputs"))}</span>${tpDeviceRows(n, devs)}</div>
    <div class="tp-node-acts">${tpNodeActions(n, devs)}</div>${nodeDrawerBody(n, S.nodeApps[id])}`;
}
function paintTopology() {
  const root = tpRoot();
  if (!root || S.view !== "devices") return;
  root.dataset.tpMode = TOPO.mode;
  root.dataset.tpSheet = TOPO.device ? "yes" : "no";
  // The header serves both modes, so the 4 s cycle keeps it current while the map is hidden too.
  tpSetMarkup(root.querySelector(".tp-bar"), tpBarMarkup());
  if (TOPO.mode !== "map") return;
  tpSetMarkup(root.querySelector(".tp-map"), tpMapMarkup());
  tpSetMarkup(root.querySelector(".tp-detail"), tpDetailMarkup());
  tpSetMarkup(root.querySelector(".tp-offline"), tpOfflineMarkup());
  tpPatchAgo(root);
  tpLoadPlay(TOPO.selected);
  tpScheduleLinks(root);
}
// The detail pane follows TOPO.selected, the phone sheet follows TOPO.device and the grant view
// follows TOPO.controller, so a dismiss that resets one of them leaves the others holding the
// expanded state open — the header X looked dead on a wide screen. Every way out now goes here.
function tpExpanded() { return !!(TOPO.selected || TOPO.device || TOPO.controller); }
function tpClose() {
  TOPO.selected = "";
  TOPO.device = "";
  TOPO.controller = "";
  paintTopology();
}
function tpCloseIfOpen() {
  if (!tpExpanded() || !tpRoot()) return false;
  tpClose();
  return true;
}
function tpSetMode(mode) {
  TOPO.mode = mode === "list" ? "list" : "map";
  try { localStorage.setItem(TP_MODE_KEY, TOPO.mode); } catch (e) { /* private mode: the choice just does not survive */ }
  // The sidebar mirrors the two modes as sub-entries, so a mode change is also a route change.
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  if (TOPO.mode === "list") {
    // The remote controller list only renders in the list, so entering it reads the grants
    // right away instead of waiting for the next poll tick.
    if (typeof refreshPlayAuth === "function") refreshPlayAuth(true);
  }
  paintTopology();
}
async function tpCast(id) {
  const n = S.nodes.find(x => x.node_id === id);
  if (!n) return;
  const playable = (S.nodeDevs[id] || []).filter(d => tpPlayable(n, d));
  if (!playable.length) { toast(tpT("devNone"), "warn"); return; }
  TOPO.selected = id;
  const key = playable.map(d => tpDeviceKey(id, d)).find(x => x === PB.deviceKey) || tpDeviceKey(id, playable[0]);
  if (key !== PB.deviceKey && typeof selectPlayerBar === "function") await selectPlayerBar(key);
  await tcOpenTerminalPlayer(id, key);
}
async function tpLoadPlay(id) {
  const n = S.nodes.find(x => x.node_id === id);
  if (!n || TOPO.playLoaded.has(id)) return;
  const devs = S.nodeDevs[id];
  if (!Array.isArray(devs)) return;
  TOPO.playLoaded.add(id);
  const playable = devs.filter(d => tpPlayable(n, d));
  if (!playable.length) return;
  const responses = await Promise.allSettled(playable.map(d => api("GET", `/nodes/${enc(id)}/play?device_key=${enc(tpDeviceKey(id, d))}`)));
  if (!tpActive() || TOPO.selected !== id) return;
  responses.forEach((r, i) => { S.nodePlay[tpDeviceKey(id, playable[i])] = r.status === "fulfilled" ? r.value : null; });
  paintTopology();
}
function tpAnchor(el, box, side) {
  if (!el || typeof el.getBoundingClientRect !== "function") return null;
  const r = el.getBoundingClientRect();
  if (!r.width || !r.height) return null;
  return { x: Math.round(r.left - box.left + r.width / 2), y: Math.round(r.top - box.top + (side === "bottom" ? r.height : 0)) };
}
function tpCurve(a, b) {
  const bend = Math.max(16, Math.round(Math.abs(b.y - a.y) / 2));
  return `M ${a.x} ${a.y} C ${a.x} ${a.y + bend} ${b.x} ${b.y - bend} ${b.x} ${b.y}`;
}
function tpDrawLinks(root) {
  const stage = root.querySelector(".tp-stage"), svg = stage?.querySelector(".tp-links");
  if (!svg || !stage.isConnected) return;
  const box = stage.getBoundingClientRect();
  // A collapsed stage holds nothing, and the memo has to know that, or the next resize that gives
  // it real geometry would compare against the last full path list and skip the redraw.
  if (!box.width || !box.height) { svg.dataset.markup = ""; svg.innerHTML = ""; return; }
  svg.setAttribute("viewBox", `0 0 ${Math.round(box.width)} ${Math.round(box.height)}`);
  const from = tpAnchor(stage.querySelector(".tp-server"), box, "bottom"), flow = tpMotionOK() ? " tp-flow" : "";
  let paths = "";
  if (from) {
    for (const card of Array.from(stage.querySelectorAll(".tp-node[data-link]"))) {
      const to = tpAnchor(card, box, "top");
      if (!to) continue;
      const live = card.dataset.state === "playing" || card.dataset.live === "yes";
      paths += `<path class="tp-link${live ? " tp-link-live" : ""}${flow}" d="${tpCurve(from, to)}"/>`;
    }
    // The opt-in layer names the outputs that are ready to carry sound but are not doing so;
    // static and hairline so it reads as potential, never as a second audio chain.
    if (TOPO.idle) {
      for (const dev of Array.from(stage.querySelectorAll('.tp-node .tp-dev[data-state="ready"]'))) {
        const to = tpAnchor(dev, box, "top");
        if (to) paths += `<path class="tp-link tp-link-idle" d="${tpCurve(from, to)}"/>`;
      }
    }
  }
  // The 4 s cycle redraws the same geometry, and re-assigning the paths restarts the dash
  // animation, which reads as the links twitching; identical geometry is left alone.
  if (svg.dataset.markup === paths) return;
  svg.dataset.markup = paths;
  svg.innerHTML = paths;
}
function tpScheduleLinks(root) {
  const draw = () => { if (root.isConnected) tpDrawLinks(root); };
  if (typeof requestAnimationFrame === "function") requestAnimationFrame(draw); else draw();
}
function tpStripAggregate(row) {
  const out = {};
  for (const key of Object.keys(row)) if (key !== "devices" && key !== "link") out[key] = row[key];
  return out;
}
// One aggregate read for the map: the node rows go to the workspace, while the device rows and
// link states it carries land in the shared state. A session that cannot read it keeps the
// per-node path, so pairing a phone never costs the map; any other failure is shown, not hidden.
async function tpNodesRead(root, epoch) {
  let value;
  try { value = await api("GET", "/topology"); }
  catch (e) {
    if (e && (e.status === 401 || e.status === 403)) { TOPO.fail = ""; return readNodes(); }
    TOPO.fail = (e && e.message) || String(e);
    return readNodes();
  }
  if (!tcHere(root, epoch)) return [];
  const rows = Array.isArray(value && value.nodes) ? value.nodes : [];
  const links = {}, nodes = [];
  for (const row of rows) {
    if (!row || typeof row.node_id !== "string") continue;
    if ("devices" in row) S.nodeDevs[row.node_id] = Array.isArray(row.devices) ? row.devices : null;
    links[row.node_id] = row.link || null;
    // The link row is the live endpoint's own answer, so it carries the power verbs: the map
    // and the detail pane need no extra read, and a node that advertises none has no
    // power field at all.
    const power = Array.isArray(row.link && row.link.power) ? row.link.power : null;
    if (power) S.nodePower[row.node_id] = power; else delete S.nodePower[row.node_id];
    nodes.push(tpStripAggregate(row));
  }
  TOPO.fail = "";
  TOPO.links = links;
  TC.aggregated = true;
  return nodes;
}
function tpSetIdle(on) {
  TOPO.idle = !!on;
  try { localStorage.setItem(TP_IDLE_KEY, TOPO.idle ? "1" : "0"); } catch (e) { /* private mode keeps it for the session */ }
  const root = tpRoot();
  if (!root) return;
  root.dataset.tpIdle = TOPO.idle ? "yes" : "no";
  tpSetMarkup(root.querySelector(".tp-bar"), tpBarMarkup());
  tpScheduleLinks(root);
}
async function tpLoadControllers(force) {
  if (!TC.admin) { TOPO.controllers = null; TOPO.controller = ""; TOPO.controllerBlocked = false; return; }
  const now = Date.now();
  if (!force && (TOPO.controllerBlocked || now - TOPO.controllerAt < TP_SLOW_MS)) return;
  TOPO.controllerAt = now;
  try {
    const value = await api("GET", "/play/grants");
    TOPO.controllers = Array.isArray(value?.grants) ? value.grants : [];
    TOPO.controllerBlocked = false;
  } catch (e) {
    TOPO.controllers = null;
    TOPO.controller = "";
    TOPO.controllerBlocked = e?.status === 403;
  }
  if (tpActive()) paintTopology();
}
// The merged discovery list is the network layer's one read; presence writes already raise the
// device-events revision, so a speaker going quiet reaches the map through the forced path.
async function tpLoadNetwork(force) {
  if (!TC.admin) { TOPO.network = null; TOPO.networkBlocked = false; return; }
  const now = Date.now();
  if (!force && (TOPO.networkBlocked || now - TOPO.networkAt < TP_SLOW_MS)) return;
  TOPO.networkAt = now;
  try {
    const value = await api("GET", "/devices/network");
    TOPO.network = Array.isArray(value?.devices) ? value.devices : [];
    TOPO.networkBlocked = false;
  } catch (e) {
    TOPO.network = null;
    TOPO.networkBlocked = e?.status === 403;
  }
  if (tpActive()) paintTopology();
}
async function tpTickDiscovery(force) {
  if (!TC.admin) return;
  const now = Date.now();
  if (!force && now - TOPO.discoveryAt < TP_SLOW_MS) return;
  TOPO.discoveryAt = now;
  await refreshTerminalDiscovery($("#terminal-center"), TC.epoch);
}
// F9: the view poll, the device-events inventory pass and an explicit tp-refresh can all
// reach the map at once. Concurrent callers share one in-flight promise (the TC.busy merge),
// so overlapping rounds cannot race their writes into TOPO and S.
async function refreshTopology(force = false) {
  if (TOPO.busy) return TOPO.busy;
  const work = (async () => {
    await refreshTerminalCenter(true);
    await Promise.allSettled([tpTickDiscovery(force), tpLoadControllers(force), tpLoadNetwork(force)]);
    if (tpActive()) paintTopology();
  })();
  TOPO.busy = work;
  try { return await work; } finally { if (TOPO.busy === work) TOPO.busy = null; }
}
// Writes from either half of the devices page come through here: map mode re-reads the aggregate,
// list mode keeps the workspace's per-node refresh.
function refreshDevicesView(force = false) {
  if (tpActive()) return refreshTopology(force);
  // The remote controller card renders under this list, so its read belongs here; the map keeps
  // its own controller layer instead of paying for the card.
  const auth = typeof refreshPlayAuth === "function" ? refreshPlayAuth(force, true) : null;
  return Promise.all([auth, refreshTerminalCenter()]);
}
async function tpRevokeGrant(id) {
  if (!id || !await terminalRequireAdmin()) return;
  try { await api("DELETE", `/play/grants/${enc(id)}`, {}); }
  catch (e) { toast((e && e.message) || String(e), "err"); return; }
  toast(tpT("grantRevoked"), "ok");
  if (TOPO.controller === id) TOPO.controller = "";
  await tpLoadControllers(true);
}
if (typeof window !== "undefined" && window.addEventListener) {
  let tpResize = 0;
  window.addEventListener("resize", () => {
    clearTimeout(tpResize);
    tpResize = setTimeout(() => {
      const root = tpRoot();
      if (root && tpActive()) tpScheduleLinks(root);
    }, 180);
  });
}
document.addEventListener("language-changed", () => { if (tpActive()) paintTopology(); });
// A tap on the canvas between the terminals is the other way out. A tap that already reached a
// control is left to that control, so the two paths cannot undo each other inside one click.
document.addEventListener("click", e => {
  const target = e && e.target;
  if (!target || typeof target.closest !== "function" || !tpActive()) return;
  if (target.closest("[data-act]") || target.closest(".tp-detail") || !target.closest(".tp-map")) return;
  tpCloseIfOpen();
});
Object.assign(ACT, {
  "tp-mode": ds => tpSetMode(ds.mode),
  "tp-refresh": () => {
    TOPO.playLoaded.clear(); TOPO.discoveryAt = 0; TOPO.controllerAt = 0; TOPO.networkAt = 0;
    invalidateDeviceInventory();
    if (!tpActive()) return refreshDeviceInventory();
    // F9: the map rides the busy merge in refreshTopology instead of firing a bare
    // inventory round on top of the debounce it just scheduled; disarming the pending
    // flag leaves the player bar to pick up the bumped revision on its own clock.
    DEVICE_EVENTS.pending = false;
    return refreshTopology(true);
  },
  "tp-idle": () => tpSetIdle(!TOPO.idle),
  "tp-server-devs": () => {
    TOPO.serverOpen = !TOPO.serverOpen;
    try { localStorage.setItem(TP_DEV_KEY, TOPO.serverOpen ? "1" : "0"); } catch (e) { /* private mode keeps it for the session */ }
    const root = tpRoot();
    if (root) {
      tpSetMarkup(root.querySelector(".tp-map"), tpMapMarkup());
      // Opening or closing the output list changes the height of the card, so re-measure
      // the server-to-terminal links right away instead of leaving them on old geometry.
      tpScheduleLinks(root);
    }
  },
  "tp-offline": () => {
    TOPO.offline = !TOPO.offline;
    const el = $("#view .tp-root .tp-offline");
    tpSetMarkup(el, tpOfflineMarkup());
  },
  "tp-select": ds => {
    if (ds.key) {
      // Tapping the same output again is the way back down: the sheet had no other dismiss in the
      // wide layout, where its X only cleared the sheet half of the expanded state.
      const same = TOPO.device === ds.key;
      TOPO.device = same ? "" : ds.key;
      TOPO.selected = same ? "" : ds.id;
      TOPO.controller = "";
    } else {
      const was = TOPO.selected === ds.id;
      TOPO.selected = was ? "" : ds.id;
      TOPO.device = "";
      TOPO.controller = "";
      // The same tap is the tree fold on a phone; on a wide screen the row is always visible.
      if (TOPO.open.has(ds.id)) TOPO.open.delete(ds.id); else TOPO.open.add(ds.id);
    }
    TOPO.playLoaded.delete(TOPO.selected);
    paintTopology();
  },
  "tp-close": () => tpClose(),
  "tp-cast": ds => tpCast(ds.id),
  "tp-ctrl": ds => {
    TOPO.controller = TOPO.controller === ds.id ? "" : ds.id;
    if (TOPO.controller) TOPO.selected = "";
    paintTopology();
  },
  "tp-grant-revoke": ds => tpRevokeGrant(ds.id)
});
