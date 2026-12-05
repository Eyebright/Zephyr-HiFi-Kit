"use strict";

I18n.register("controller", {
  navigation: ["手机播放导航", "手機播放導覽", "Playback navigation"],
  home: ["主页", "主頁", "Home"],
  library: ["曲库", "曲庫", "Library"],
  devices: ["播放设备", "播放裝置", "Devices"],
  cast: ["投送", "投送", "Cast"],
  castHint: ["选择曲目旁的投送按钮，再选择播放设备。", "選擇曲目旁的投送按鈕，再選擇播放裝置。", "Use the cast button beside a track, then choose a playback device."],
  deviceHint: ["选择输出设备后，从曲库投送音乐；这里只控制播放，不修改终端配置。", "選擇輸出裝置後，從曲庫投送音樂；這裡只控制播放，不修改終端設定。", "Choose an output, then cast from the library. This view controls playback, not terminal configuration."],
  current: ["当前设备", "目前裝置", "Selected"],
  select: ["选择", "選擇", "Select"],
  browse: ["去曲库投送", "前往曲庫投送", "Cast from library"],
  noOutput: ["尚无可用音频输出", "尚無可用音訊輸出", "No available audio output"],
  noDevices: ["尚无播放设备，请在服务端连接终端。", "尚無播放裝置，請在伺服器連接終端。", "No playback devices. Connect a terminal on the server."],
  noMatches: ["没有匹配的设备", "沒有相符的裝置", "No matching devices"],
  unavailable: ["不可用", "無法使用", "Unavailable"],
  failed: ["无法读取设备状态，请检查连接后重试。", "無法讀取裝置狀態，請檢查連線後重試。", "Device status is unavailable. Check the connection and retry."],
  loading: ["正在读取设备…", "正在讀取裝置…", "Loading devices…"],
  refresh: ["刷新", "重新整理", "Refresh"],
  server: ["服务器", "伺服器", "Server"]
});
const controllerT = key => I18n.t("controller." + key);

function controllerNav() {
  const root = $("#controller-nav");
  if (!root) return;
  root.setAttribute("aria-label", controllerT("navigation"));
  const items = [["home", "overview", "home"], ["library", "library", "music"], ["devices", "devices", "speaker"], ["cast", "cast", "send"]];
  const focused = root.contains(document.activeElement) ? document.activeElement.dataset.target : "";
  root.innerHTML = items.map(([label, target, glyph]) => `<button type="button" data-act="controller-nav" data-target="${target}"${S.view === target ? ' aria-current="page"' : ""}>${icon(glyph, 19)}<span>${esc(controllerT(label))}</span></button>`).join("");
  if (focused) root.querySelector(`[data-target="${focused}"]`)?.focus();
}
function shellControllerDevices() {
  return `<section class="controller-devices"><div class="page-head"><h1>${icon("speaker", 20)} ${esc(controllerT("devices"))}</h1><button type="button" class="btn" data-act="controller-refresh">${icon("refresh", 16)} ${esc(controllerT("refresh"))}</button></div><p class="txt-muted">${esc(controllerT("deviceHint"))}</p><p class="controller-server">${esc(controllerT("server"))} · ${esc(SERVER_BASE || location.origin)}</p><div id="controller-devices-list" aria-live="polite"></div></section>`;
}
async function refreshControllerDevices() {
  PB.nodesAt = 0;
  await refreshPlayerBar();
  paintControllerDevices();
}
function paintControllerDevices() {
  const root = $("#controller-devices-list");
  if (!root || S.view !== "devices") return;
  const failed = PB.devicesError || PB.nodesError;
  let html = "";
  if (!PB.loaded) html = empty("refresh", controllerT("loading"));
  else if (failed) html = `<div class="banner warn" role="status">${esc(controllerT("failed"))}</div>`;
  else {
    const nodes = [...PB.nodes];
    for (const d of PB.registry) if (!nodes.some(n => n.node_id === d.node_id)) nodes.push({ node_id: d.node_id, alias: d.node_id, status: d.online ? "online" : "offline" });
    html = nodes.filter(n => hit(n.alias, n.hostname, n.node_id, ...PB.registry.filter(d => d.node_id === n.node_id).map(d => playbackDeviceLabel(d)))).map(n => {
      const devices = PB.registry.filter(d => d.node_id === n.node_id);
      return `<article class="card controller-device"><div class="controller-device-head"><h2>${esc(n.alias || n.hostname || n.node_id)}</h2>${statusBadge(n.status)}${n.authorized === undefined ? "" : authBadge(n)}</div>${devices.length ? devices.map(d => {
        const key = playbackDeviceKey(d), available = !!availablePlaybackDevice(key), selected = key === PB.deviceKey;
        return `<div class="controller-output"><div><strong>${esc(playbackDeviceLabel(d))}</strong><span>${esc(d.hw || "")} · ${esc(available ? selected ? playbackTargetStatus(key) : I18n.t("features.online") : controllerT("unavailable"))}</span></div><button type="button" class="btn ${selected ? "primary" : "ghost"}" data-act="controller-device" data-device-key="${esc(key)}" aria-pressed="${selected}"${available ? "" : " disabled"}>${esc(controllerT(selected ? "current" : "select"))}</button></div>`;
      }).join("") : `<p class="txt-muted">${esc(controllerT("noOutput"))}</p>`}</article>`;
    }).join("") || empty("speaker", controllerT(nodes.length ? "noMatches" : "noDevices"));
  }
  if (root.dataset.markup !== html) {
    const focused = root.contains(document.activeElement) ? document.activeElement.dataset.deviceKey : "";
    root.innerHTML = html; root.dataset.markup = html;
    if (focused) Array.from(root.querySelectorAll("button")).find(b => b.dataset.deviceKey === focused && !b.disabled)?.focus({ preventScroll: true });
  }
}
function controllerCast() {
  openLibraryTab("tracks");
  toast(controllerT("castHint"), "info");
}
Object.assign(ACT, {
  "controller-nav": ds => {
    toggleExperienceNav(false);
    if (ds.target === "cast") return controllerCast();
    if (ds.target === "library") return openLibraryTab("albums");
    setView(ds.target === "devices" ? "devices" : "overview");
  },
  "controller-refresh": () => refreshControllerDevices(),
  "controller-device": async ds => {
    if (!requirePlaybackDevice(ds.deviceKey)) return;
    await selectPlayerBar(ds.deviceKey);
    paintControllerDevices();
  },
  "controller-cast": () => controllerCast()
});
document.addEventListener("language-changed", () => {
  controllerNav();
  if (S.view !== "devices") return;
  const head = document.querySelector("#view .controller-devices");
  if (head) {
    const holder = document.createElement("div");
    holder.innerHTML = shellControllerDevices();
    if (holder.firstElementChild) head.replaceWith(holder.firstElementChild);
  }
  paintControllerDevices();
});
