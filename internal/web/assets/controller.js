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
  "controller-cast": () => controllerCast()
});
// The phone nav labels are the only controller-owned chrome left in the shell; the device
// page itself belongs to the topology view.
document.addEventListener("language-changed", () => controllerNav());
