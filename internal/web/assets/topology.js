"use strict";

I18n.register("topology", {
  title: ["设备拓扑", "裝置拓撲", "Device topology"],
  intro: ["服务端、终端与其输出设备的连接关系。", "伺服器、終端與其輸出裝置的連線關係。", "How the server, its terminals and their outputs connect."],
  mapBtn: ["拓扑", "拓撲", "Map"],
  listBtn: ["列表", "列表", "List"],
  refresh: ["刷新", "重新整理", "Refresh"],
  addTerminal: ["添加终端", "新增終端", "Add terminal"],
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
  pendingTitle: ["待确认终端 · {count}", "待確認終端 · {count}", "Terminals pending approval · {count}"],
  pendingHint: ["局域网发现的终端，认领后进入拓扑。", "區域網發現的終端，認領後進入拓撲。", "Terminals found on the network. Claim one to bring it into the topology."],
  detailEmpty: ["选择一个终端，在这里查看详情与推流操作。", "選擇一個終端，在此檢視詳情與推流操作。", "Select a terminal to see its details and cast actions here."],
  devNone: ["无输出设备", "無輸出裝置", "No outputs"],
  devLoading: ["输出设备读取中…", "輸出裝置讀取中…", "Reading outputs…"],
  devCast: ["设为输出", "設為輸出", "Use as output"],
  actCast: ["推流", "推流", "Cast"],
  actCastHint: ["在该终端的输出上打开播放器。", "在該終端的輸出上開啟播放器。", "Open the player on this terminal's output."],
  actRename: ["改名", "改名", "Rename"],
  actAuth: ["授权", "授權", "Authorize"],
  actRevoke: ["撤销授权", "撤銷授權", "Revoke access"],
  actStop: ["断开", "斷開", "Stop"],
  actFull: ["完整详情", "完整詳情", "Full details"],
  modeAria: ["拓扑视图切换", "拓撲視圖切換", "Topology view mode"]
});
const tpT = (key, params) => I18n.t("topology." + key, params);

function tpDefaultMode() {
  try { return window.matchMedia("(max-width: 720px)").matches ? "list" : "map"; } catch (e) { return "map"; }
}
function tpMotionOK() {
  try { return !window.matchMedia("(prefers-reduced-motion: reduce)").matches; } catch (e) { return true; }
}
const TOPO = { mode: tpDefaultMode(), selected: "", device: "", offline: false, playLoaded: new Set() };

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
  return n.playing && play && play.connected !== false ? "live" : "ready";
}
function tpTerminals() {
  return filteredNodes().filter(n => !n.local);
}
function tpServerNode() {
  return S.nodes.find(n => n.local) || { node_id: "local", alias: "", local: true, status: "online" };
}
function shellTopology() {
  return `<section class="tp-root" data-tp-mode="${TOPO.mode}">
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
function tpBarMarkup() {
  return `<h1>${icon("layers", 20)} ${esc(tpT("title"))}</h1>
    <div class="tp-modes" role="group" aria-label="${esc(tpT("modeAria"))}">${[["map", "layers", tpT("mapBtn")], ["list", "listView", tpT("listBtn")]].map(([mode, glyph, name]) =>
    `<button type="button" class="btn ghost sm ${TOPO.mode === mode ? "active" : ""}" data-act="tp-mode" data-mode="${mode}" aria-pressed="${TOPO.mode === mode}">${icon(glyph, 14)} ${esc(name)}</button>`).join("")}</div>
    <span class="spacer"></span>
    <div class="tp-legend"><span>${esc(tpT("legend"))}</span>${[["online", tpT("stOnline")], ["playing", tpT("stPlaying")], ["pending", tpT("stPending")], ["offline", tpT("stOffline")]].map(([kind, name]) =>
    `<span class="tp-legend-item"><span class="tp-dot tp-dot-${kind}" aria-hidden="true"></span>${esc(name)}</span>`).join("")}</div>
    <button type="button" class="btn ghost sm" data-act="tp-refresh">${icon("refresh", 15)} ${esc(tpT("refresh"))}</button>
    <button type="button" class="btn primary sm" data-act="wz-open">${icon("plus", 14)} ${esc(tpT("addTerminal"))}</button>`;
}
function tpMapMarkup() {
  const parts = [tpServerMarkup()];
  if (TC.loading) return parts.join("") + `<p class="tp-hint">${esc(tpT("loading"))}</p>`;
  const list = tpTerminals(), online = list.filter(n => n.status === "online");
  if (!list.length) {
    return parts.join("") + `<div class="tp-empty">${icon("server", 24)}<p>${esc(tpT(S.nodes.length > 1 ? "noMatches" : "noNodes"))}</p><button type="button" class="btn primary sm" data-act="wz-open">${icon("plus", 14)} ${esc(tpT("addTerminal"))}</button></div>`;
  }
  parts.push(`<div class="tp-layer">${esc(tpT("layerTerminals"))} · ${esc(I18n.number(online.length))}</div>`);
  parts.push(online.length ? `<div class="tp-nodes">${online.map(tpNodeMarkup).join("")}</div>` : `<p class="tp-hint">${esc(tpT("noOnline"))}</p>`);
  if (TC.admin && TC.discovery.items.length) parts.push(tpPendingMarkup(TC.discovery.items));
  return parts.join("");
}
function tpServerMarkup() {
  const n = tpServerNode(), devs = S.nodeDevs[n.node_id] || [];
  const live = PB.deviceKey && playbackNodeID(PB.deviceKey) === n.node_id;
  return `<div class="tp-server" data-server="yes" data-state="${tpNodeState(n)}"${live ? ' data-live="yes"' : ""}>
    <strong>${icon("server", 16)} ${esc(n.alias || tpT("layerServer"))}</strong>${statusBadge(n.status)}
    <span class="sub">${esc(tpT("outputsCount", { count: I18n.number(devs.length) }))}</span>
    ${devs.length ? devs.map(d => tpServerChip(n, d)).join("") : `<span class="sub">${esc(tpT("devNone"))}</span>`}
  </div>`;
}
function tpServerChip(n, d) {
  const key = tpDeviceKey(n.node_id, d), state = tpDeviceState(n, d, key);
  return `<span class="tp-dev tp-chip" data-device-key="${esc(key)}" data-state="${state}"><span class="tp-dev-name">${esc(tcDeviceName(d))}</span>${tpDeviceActions(n, d, key, n.playing && (state === "live" || key === PB.deviceKey))}</span>`;
}
function tpDeviceActions(n, d, key, stoppable) {
  const pick = tpPlayable(n, d) ? `<button type="button" class="btn ${key === PB.deviceKey ? "primary" : "ghost"} xs" data-act="pb-device-pick" data-device-key="${esc(key)}" aria-pressed="${key === PB.deviceKey}">${esc(tpT("devCast"))}</button>` : "";
  const stop = stoppable ? `<button type="button" class="btn ghost xs" data-act="play-stop" data-id="${esc(key)}" title="${esc(tpT("actStop"))}">${icon("stop", 12)}</button>` : "";
  return pick || stop ? `<span class="tp-dev-acts">${stop}${pick}</span>` : "";
}
function tpNodeMarkup(n) {
  const id = n.node_id, devs = S.nodeDevs[id], live = PB.deviceKey && playbackNodeID(PB.deviceKey) === id;
  return `<article class="tp-node" data-node-id="${esc(id)}" data-state="${tpNodeState(n)}" data-auth="${n.authorized === false ? "no" : "yes"}" data-selected="${TOPO.selected === id ? "yes" : "no"}" data-link="yes"${live ? ' data-live="yes"' : ""}>
    <button type="button" class="tp-node-title" data-act="tp-select" data-id="${esc(id)}" aria-pressed="${TOPO.selected === id}">${icon("speaker", 15)}<span>${esc(n.alias || shortId(id))}</span>${statusBadge(n.status)}${tcTransportBadge(n)}${n.authorized === undefined ? "" : authBadge(n)}</button>
    <div class="tp-node-meta"><span class="mono">${esc(n.ip || tcT("tcIPNotReported"))}</span><span>${esc(tpT("heartbeat"))} · ${esc(n.last_seen ? tcAgo(n.last_seen) : tcT("notReported"))}</span>${n.group ? `<span>${esc(tpT("groupLabel"))} · ${esc(n.group)}</span>` : ""}</div>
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
function tpPendingMarkup(items) {
  return `<section class="tp-pending"><h3>${esc(tpT("pendingTitle", { count: I18n.number(items.length) }))}</h3><p class="hint">${esc(tpT("pendingHint"))}</p>${items.map(a => {
    const locked = TC.discovery.pending.has(a.id);
    return `<div class="tp-pending-row"><span class="tp-dot tp-dot-pending" aria-hidden="true"></span><span class="mono">${esc(a.ip || tcT("notReported"))}</span><span>${esc([a.arch, a.version].filter(Boolean).join(" · "))}</span><span class="spacer"></span><button type="button" class="btn primary xs" data-act="tc-discovery-claim" data-id="${esc(a.id)}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryAdd"))}</button><button type="button" class="btn ghost xs" data-act="tc-discovery-ignore" data-id="${esc(a.id)}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryIgnore"))}</button></div>`;
  }).join("")}</section>`;
}
function tpOfflineMarkup() {
  const offline = tpTerminals().filter(n => n.status !== "online");
  if (!offline.length) return "";
  return `<span class="tp-dot tp-dot-offline" aria-hidden="true"></span><span>${esc(tpT("offlineTitle", { count: I18n.number(offline.length) }))}</span>
    ${TOPO.offline ? `<div class="tp-offlist">${offline.map(tpOfflineChip).join("")}</div>` : ""}<span class="spacer"></span>
    <button type="button" class="btn ghost xs" data-act="tp-offline" aria-expanded="${TOPO.offline}">${esc(tpT(TOPO.offline ? "hideOffline" : "showOffline"))}</button>`;
}
function tpOfflineChip(n) {
  return `<button type="button" class="tp-offchip" data-act="tp-select" data-id="${esc(n.node_id)}" data-state="offline">${icon("speaker", 13)}<span>${esc(n.alias || shortId(n.node_id))}</span><span class="tp-dev-key">${esc(n.last_seen ? tcAgo(n.last_seen) : tcT("notReported"))}</span>${n.authorized === false ? authBadge(n) : ""}</button>`;
}
function tpDetailMarkup() {
  const n = S.nodes.find(x => x.node_id === TOPO.selected);
  if (!n) return `<div class="tp-empty">${icon("layers", 22)}<p>${esc(tpT("detailEmpty"))}</p></div>`;
  const id = n.node_id, devs = S.nodeDevs[id], playable = Array.isArray(devs) ? devs.filter(d => tpPlayable(n, d)) : [];
  const target = playable.map(d => tpDeviceKey(id, d)).find(key => key === PB.deviceKey) || (playable[0] ? tpDeviceKey(id, playable[0]) : "");
  // The drawer's own tab nav is hidden here, so the panel always shows the overview slice.
  TC.detailTab = "overview";
  return `<div class="tp-detail-head"><h2>${icon(n.local ? "server" : "speaker", 16)} ${esc(n.alias || shortId(id))}</h2>${statusBadge(n.status)}${!n.local && n.authorized !== undefined ? authBadge(n) : ""}</div>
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
  if (TOPO.mode !== "map") return;
  tpSetMarkup(root.querySelector(".tp-bar"), tpBarMarkup());
  tpSetMarkup(root.querySelector(".tp-map"), tpMapMarkup());
  tpSetMarkup(root.querySelector(".tp-detail"), tpDetailMarkup());
  tpSetMarkup(root.querySelector(".tp-offline"), tpOfflineMarkup());
  tpLoadPlay(TOPO.selected);
  tpScheduleLinks(root);
}
function tpSetMode(mode) {
  TOPO.mode = mode === "list" ? "list" : "map";
  const root = tpRoot();
  if (!root) return;
  root.dataset.tpMode = TOPO.mode;
  if (TOPO.mode === "map") paintTopology();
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
  if (!box.width || !box.height) { svg.innerHTML = ""; return; }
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
  }
  svg.innerHTML = paths;
}
function tpScheduleLinks(root) {
  const draw = () => { if (root.isConnected) tpDrawLinks(root); };
  if (typeof requestAnimationFrame === "function") requestAnimationFrame(draw); else draw();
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
Object.assign(ACT, {
  "tp-mode": ds => tpSetMode(ds.mode),
  "tp-refresh": () => { TOPO.playLoaded.clear(); return refreshTerminalCenter(); },
  "tp-offline": () => {
    TOPO.offline = !TOPO.offline;
    const el = $("#view .tp-root .tp-offline");
    tpSetMarkup(el, tpOfflineMarkup());
  },
  "tp-select": ds => {
    if (ds.key) { TOPO.device = ds.key; TOPO.selected = ds.id; }
    else TOPO.selected = TOPO.selected === ds.id ? "" : ds.id;
    TOPO.playLoaded.delete(TOPO.selected);
    paintTopology();
  },
  "tp-cast": ds => tpCast(ds.id)
});
