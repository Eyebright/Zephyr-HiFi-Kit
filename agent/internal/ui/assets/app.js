"use strict";

const $ = (id) => document.getElementById(id);
let catalog = [];
let services = [];
let nodeSecret = "";
let lastIdentity = null;
let gateBlockMsg = "";
let lastPlayback = null;
let lastQueue = null;
let npDevices = [];
let npCoverSrc = "";
let componentActionBusy = false;
let statusLoading = false;
let playbackLoading = false;
let queueLoading = false;

const UI_STRINGS = {
  "zh-CN": {
    pageTitle: "Zephyr HiFi Kit · 和风HiFi音乐播放套件 · 终端",
    brandEyebrow: "Zephyr HiFi Kit · 和风HiFi音乐播放套件",
    aliasDefault: "终端",
    serverUnknown: "服务端…", systemUnknown: "系统…",
    nowPlaying: "正在播放", idle: "空闲", albumCover: "专辑封面", progressAria: "播放进度",
    buffer: "缓冲", volume: "音量", currentOutput: "当前输出",
    readOnlyHint: "由服务端媒体库经 ZAT 协议推送 · 播放状态只读展示",
    // 阶段 D3：kiosk 触摸面的传输控制文案。
    transportTitle: "播放控制", transportHint: "触屏直接控制本机 ZAT 播放",
    prevTrack: "上一首", nextTrack: "下一首", playTrack: "播放", pauseTrack: "暂停", stopPlayback: "停止播放",
    volumeAria: "音量控制",
    componentsTitle: "组件管理", componentsHint: "安装、配置与监控终端音频组件", addComponent: "添加组件", addComponentTitle: "添加或配置组件",
    sysInfoTitle: "系统信息", reboot: "重启", shutdown: "关机",
    ipAddress: "IP 地址", nodeID: "节点 ID", osLabel: "操作系统", kernel: "内核",
    mem: "内存", temperature: "温度", disk: "磁盘", load: "负载", uptime: "运行",
    compatTitle: "兼容性检测", detecting: "正在检测…", recheck: "重新检测", detectingShort: "检测中",
    audioHardware: "音频硬件", audioCurrentDash: "当前输出：–", alsaDevices: "ALSA 输出设备", dacUsage: "DAC 占用",
    systemUpdate: "系统更新", checkUpdate: "检查更新", upgrade: "升级",
    osNotChecked: "尚未检查。点击「检查更新」获取可升级软件包。",
    networkDiag: "网络诊断", startDiag: "开始诊断", netDiagHint: "检测 DNS、TCP、mDNS、SSDP 与组播连通性。",
    configTitle: "配置", cancel: "取消", save: "保存",
    serverConnected: "服务端已连接", serverOffline: "服务端离线",
    systemReady: "系统控制就绪", systemUnavailable: "系统控制不可用",
    bannerAllowLocalOff: "本地控制已禁用（ALLOW_LOCAL=false）。请通过服务端控制台操作。",
    bannerPlayProtected: "播放保护已启用：终端正在播放，安装/升级/电源等操作已被拦截。请先在服务端控制台停止播放。",
    errPlayProtected: "FR-3.10：终端正在播放，请先停止播放再执行此操作。",
    errPlayProtectedUpgrade: "FR-3.10：终端正在播放，请先停止播放再升级",
    errPlayProtectedInstall: "FR-3.10：终端正在播放，请先停止播放再安装音频服务",
    errAllowLocalOff: "本地控制已禁用（ALLOW_LOCAL=false），请通过服务端控制台操作。",
    errSecretMissing: "缺少或错误的节点密钥（X-Node-Secret），无法执行本地操作。",
    errReadOnlySecret: "只读访问需要节点密钥（X-Node-Secret），请通过服务端控制台操作。",
    errSecretLoopback: "节点密钥仅对本机回环访问开放。",
    errNotConnectedZat: "未连接到服务端 ZAT",
    stNotInstalled: "未安装", stError: "异常", stRunning: "运行中", stStopped: "已停用",
    componentSummary: "{installed} 个已安装 · {running} 个运行中 · {total} 个组件",
    componentEmpty: "未获取到组件状态。",
    badgeSystem: "系统已有", badgeDependency: "依赖组件", enabled: "已启用", disabled: "未启用",
    stateRunningLabel: "运行状态", stateEnabledLabel: "开机启用", serviceUnitLabel: "服务单元", sourceLabel: "来源",
    metaDeps: "依赖 {list}", metaProcess: "进程 {list}", metaVersion: "版本 {version}", occupiesDac: "占用 DAC",
    btnInstall: "安装", btnDisable: "停用", btnEnable: "启用", btnConfig: "配置", btnUninstall: "卸载",
    disabledNoUnitTitle: "缺少 systemd 服务单元，无法启动",
    blockedPolicy: "当前策略不允许组件操作", blockedBusy: "组件操作进行中",
    dacEmpty: "当前没有进程占用 DAC。",
    outputDefault: "默认 (default)", outputNext: " · 下次 {device}",
    audioCurrent: "当前输出：{value}", audioProbeError: "ALSA 探测失败：{error}", deviceDirUnavailable: "设备目录不可用",
    alsaEmpty: "未检测到 ALSA 播放设备。", currentOutputBadge: "当前输出",
    compatPass: "通过", compatWarn: "警告", compatFail: "不通过",
    compatFlavorAudio: "音频包", compatFlavorManagement: "管理包",
    compatSummary: "{flavor} · 通过 {pass} · 警告 {warn} · 不通过 {fail} · {when}",
    notChecked: "尚未检测", compatEmpty: "暂无兼容性检测结果。", currentLabel: "当前", expectedLabel: "要求",
    compatRefreshing: "正在重新检测…", compatDone: "兼容性检测完成",
    versionLabel: "版本", latestAvailable: "最新可用", providedByServer: "由服务端应用仓库提供", noExtraConfig: "该组件无需额外配置。",
    pickerInstalled: "已安装 · {version} · {state} · {count} 个可下发版本（{arch}）",
    pickerAvailable: "{count} 个可用版本（{arch}）", localArch: "本机架构", systemBundled: "系统自带",
    pickerTitle: "添加 / 配置组件", pickerEmpty: "服务端暂无适用于本机架构的可下发制品。",
    installModalTitle: "安装 {name}", configModalTitle: "配置 {name}",
    confirmUninstall: "确认卸载 {name}？",
    toastInstalled: "{name} 安装完成", toastConfigApplied: "配置已应用", toastUninstalled: "{name} 已卸载",
    toastEnabled: "{name} 已启用", toastDisabled: "{name} 已停用",
    confirmPower: "确认{action}本终端？正在进行的播放会中断。",
    powerReboot: "重启", powerShutdown: "关机", toastPowerSent: "{action}指令已发送",
    osFailed: "操作失败：{error}", unknownError: "未知错误",
    osUpgradable: "可升级 {count} 个软件包", osRebootRequired: "需要重启", osWhen: " · {when}",
    checkingUpdates: "正在检查更新…", checkDone: "检查完成", checkFailed: "检查失败",
    upgradeScopeSelected: "选中的 {count} 个软件包", upgradeScopeAll: "全部可升级软件包",
    confirmUpgrade: "确认升级{scope}？升级期间请勿断电。", upgrading: "正在升级…",
    upgradeDone: "升级完成", upgradeFailed: "升级失败",
    netDns: "DNS 解析", netTcp: "TCP 连接", netMdns: "mDNS 发现", netSsdp: "SSDP 发现", netMulticast: "组播加入",
    diagRunning: "正在诊断…", netOk: "正常", netFail: "失败", netEmpty: "无诊断结果。", diagDone: "诊断完成",
    uptimeDHM: "{d}天 {h}时 {m}分", uptimeHM: "{h}时 {m}分",
    zatConnected: "ZAT 已连接", zatDisconnected: "ZAT 未连接", waitingPlayback: "等待播放", notConnected: "未连接",
    stereo: "立体声", channels: "{count} 声道",
    queuePosition: "第 {pos} / {total} 首 · {mode}",
    modeSequence: "顺序播放", modeLoopAll: "列表循环", modeLoopOne: "单曲循环", modeShuffle: "随机播放",
    statusPlaying: "播放中", statusPaused: "已暂停", statusReady: "就绪", statusStopped: "已停止",
    statusAuthenticated: "已连接", statusError: "异常", statusIdle: "空闲",
  },
  "zh-TW": {
    pageTitle: "Zephyr HiFi Kit · 和風HiFi音樂播放套件 · 終端",
    brandEyebrow: "Zephyr HiFi Kit · 和風HiFi音樂播放套件",
    aliasDefault: "終端",
    serverUnknown: "伺服器…", systemUnknown: "系統…",
    nowPlaying: "正在播放", idle: "閒置", albumCover: "專輯封面", progressAria: "播放進度",
    buffer: "緩衝", volume: "音量", currentOutput: "目前輸出",
    readOnlyHint: "由伺服器媒體庫經 ZAT 協定推送 · 播放狀態僅供檢視",
    transportTitle: "播放控制", transportHint: "觸控直接控制本機 ZAT 播放",
    prevTrack: "上一首", nextTrack: "下一首", playTrack: "播放", pauseTrack: "暫停", stopPlayback: "停止播放",
    volumeAria: "音量控制",
    componentsTitle: "元件管理", componentsHint: "安裝、設定與監控終端音訊元件", addComponent: "新增元件", addComponentTitle: "新增或設定元件",
    sysInfoTitle: "系統資訊", reboot: "重新啟動", shutdown: "關機",
    ipAddress: "IP 位址", nodeID: "節點 ID", osLabel: "作業系統", kernel: "核心",
    mem: "記憶體", temperature: "溫度", disk: "磁碟", load: "負載", uptime: "執行時間",
    compatTitle: "相容性偵測", detecting: "正在偵測…", recheck: "重新偵測", detectingShort: "偵測中",
    audioHardware: "音訊硬體", audioCurrentDash: "目前輸出：–", alsaDevices: "ALSA 輸出裝置", dacUsage: "DAC 佔用",
    systemUpdate: "系統更新", checkUpdate: "檢查更新", upgrade: "升級",
    osNotChecked: "尚未檢查。點擊「檢查更新」取得可升級軟體套件。",
    networkDiag: "網路診斷", startDiag: "開始診斷", netDiagHint: "偵測 DNS、TCP、mDNS、SSDP 與多播連線能力。",
    configTitle: "設定", cancel: "取消", save: "儲存",
    serverConnected: "伺服器已連線", serverOffline: "伺服器離線",
    systemReady: "系統控制就緒", systemUnavailable: "系統控制不可用",
    bannerAllowLocalOff: "本機控制已停用（ALLOW_LOCAL=false）。請透過伺服器控制台操作。",
    bannerPlayProtected: "播放保護已啟用：終端正播放，安裝/升級/電源等操作已遭攔截。請先在伺服器控制台停止播放。",
    errPlayProtected: "FR-3.10：終端正播放，請先停止播放再執行此操作。",
    errPlayProtectedUpgrade: "FR-3.10：終端正播放，請先停止播放再升級",
    errPlayProtectedInstall: "FR-3.10：終端正播放，請先停止播放再安裝音訊服務",
    errAllowLocalOff: "本機控制已停用（ALLOW_LOCAL=false），請透過伺服器控制台操作。",
    errSecretMissing: "缺少或錯誤的節點金鑰（X-Node-Secret），無法執行本機操作。",
    errReadOnlySecret: "唯讀存取需要節點金鑰（X-Node-Secret），請透過伺服器控制台操作。",
    errSecretLoopback: "節點金鑰僅對本機回環存取開放。",
    errNotConnectedZat: "未連線到伺服器 ZAT",
    stNotInstalled: "未安裝", stError: "異常", stRunning: "執行中", stStopped: "已停用",
    componentSummary: "{installed} 個已安裝 · {running} 個執行中 · {total} 個元件",
    componentEmpty: "未取得元件狀態。",
    badgeSystem: "系統內建", badgeDependency: "相依元件", enabled: "已啟用", disabled: "未啟用",
    stateRunningLabel: "執行狀態", stateEnabledLabel: "開機啟用", serviceUnitLabel: "服務單元", sourceLabel: "來源",
    metaDeps: "相依 {list}", metaProcess: "行程 {list}", metaVersion: "版本 {version}", occupiesDac: "佔用 DAC",
    btnInstall: "安裝", btnDisable: "停用", btnEnable: "啟用", btnConfig: "設定", btnUninstall: "解除安裝",
    disabledNoUnitTitle: "缺少 systemd 服務單元，無法啟動",
    blockedPolicy: "目前策略不允許元件操作", blockedBusy: "元件操作進行中",
    dacEmpty: "目前沒有行程佔用 DAC。",
    outputDefault: "預設 (default)", outputNext: " · 下次 {device}",
    audioCurrent: "目前輸出：{value}", audioProbeError: "ALSA 探測失敗：{error}", deviceDirUnavailable: "裝置目錄不可用",
    alsaEmpty: "未偵測到 ALSA 播放裝置。", currentOutputBadge: "目前輸出",
    compatPass: "通過", compatWarn: "警告", compatFail: "不通過",
    compatFlavorAudio: "音訊套件", compatFlavorManagement: "管理套件",
    compatSummary: "{flavor} · 通過 {pass} · 警告 {warn} · 不通過 {fail} · {when}",
    notChecked: "尚未偵測", compatEmpty: "暫無相容性偵測結果。", currentLabel: "目前", expectedLabel: "要求",
    compatRefreshing: "正在重新偵測…", compatDone: "相容性偵測完成",
    versionLabel: "版本", latestAvailable: "最新可用", providedByServer: "由伺服器應用程式倉庫提供", noExtraConfig: "此元件無需額外設定。",
    pickerInstalled: "已安裝 · {version} · {state} · {count} 個可派送版本（{arch}）",
    pickerAvailable: "{count} 個可用版本（{arch}）", localArch: "本機架構", systemBundled: "系統內建",
    pickerTitle: "新增 / 設定元件", pickerEmpty: "伺服器暫無適用於本機架構的可派送製品。",
    installModalTitle: "安裝 {name}", configModalTitle: "設定 {name}",
    confirmUninstall: "確認解除安裝 {name}？",
    toastInstalled: "{name} 安裝完成", toastConfigApplied: "設定已套用", toastUninstalled: "{name} 已解除安裝",
    toastEnabled: "{name} 已啟用", toastDisabled: "{name} 已停用",
    confirmPower: "確認{action}本終端？正在進行的播放會中斷。",
    powerReboot: "重新啟動", powerShutdown: "關機", toastPowerSent: "{action}指令已送出",
    osFailed: "操作失敗：{error}", unknownError: "未知錯誤",
    osUpgradable: "可升級 {count} 個軟體套件", osRebootRequired: "需要重新啟動", osWhen: " · {when}",
    checkingUpdates: "正在檢查更新…", checkDone: "檢查完成", checkFailed: "檢查失敗",
    upgradeScopeSelected: "選取的 {count} 個軟體套件", upgradeScopeAll: "全部可升級軟體套件",
    confirmUpgrade: "確認升級{scope}？升級期間請勿斷電。", upgrading: "正在升級…",
    upgradeDone: "升級完成", upgradeFailed: "升級失敗",
    netDns: "DNS 解析", netTcp: "TCP 連線", netMdns: "mDNS 探索", netSsdp: "SSDP 探索", netMulticast: "多播加入",
    diagRunning: "正在診斷…", netOk: "正常", netFail: "失敗", netEmpty: "無診斷結果。", diagDone: "診斷完成",
    uptimeDHM: "{d}天 {h}時 {m}分", uptimeHM: "{h}時 {m}分",
    zatConnected: "ZAT 已連線", zatDisconnected: "ZAT 未連線", waitingPlayback: "等待播放", notConnected: "未連線",
    stereo: "立體聲", channels: "{count} 聲道",
    queuePosition: "第 {pos} / {total} 首 · {mode}",
    modeSequence: "順序播放", modeLoopAll: "清單循環", modeLoopOne: "單曲循環", modeShuffle: "隨機播放",
    statusPlaying: "播放中", statusPaused: "已暫停", statusReady: "就緒", statusStopped: "已停止",
    statusAuthenticated: "已連線", statusError: "異常", statusIdle: "閒置",
  },
  en: {
    pageTitle: "Zephyr HiFi Kit · Music Suite · Terminal",
    brandEyebrow: "Zephyr HiFi Kit · Music Suite",
    aliasDefault: "Terminal",
    serverUnknown: "Server…", systemUnknown: "System…",
    nowPlaying: "Now playing", idle: "Idle", albumCover: "Album cover", progressAria: "Playback progress",
    buffer: "Buffer", volume: "Volume", currentOutput: "Current output",
    readOnlyHint: "Pushed from the server library over ZAT · read-only playback status",
    transportTitle: "Playback controls", transportHint: "Touch to drive this terminal's ZAT playback",
    prevTrack: "Previous track", nextTrack: "Next track", playTrack: "Play", pauseTrack: "Pause", stopPlayback: "Stop playback",
    volumeAria: "Volume",
    componentsTitle: "Components", componentsHint: "Install, configure and monitor terminal audio components", addComponent: "Add component", addComponentTitle: "Add or configure a component",
    sysInfoTitle: "System information", reboot: "Reboot", shutdown: "Shut down",
    ipAddress: "IP address", nodeID: "Node ID", osLabel: "Operating system", kernel: "Kernel",
    mem: "Memory", temperature: "Temperature", disk: "Disk", load: "Load", uptime: "Uptime",
    compatTitle: "Compatibility check", detecting: "Checking…", recheck: "Check again", detectingShort: "Checking",
    audioHardware: "Audio hardware", audioCurrentDash: "Current output: –", alsaDevices: "ALSA output devices", dacUsage: "DAC usage",
    systemUpdate: "System updates", checkUpdate: "Check for updates", upgrade: "Upgrade",
    osNotChecked: "Not checked yet. Select Check for updates to list upgradable packages.",
    networkDiag: "Network diagnostics", startDiag: "Start diagnostics", netDiagHint: "Checks DNS, TCP, mDNS, SSDP and multicast connectivity.",
    configTitle: "Configure", cancel: "Cancel", save: "Save",
    serverConnected: "Server connected", serverOffline: "Server offline",
    systemReady: "System control ready", systemUnavailable: "System control unavailable",
    bannerAllowLocalOff: "Local control is disabled (ALLOW_LOCAL=false). Use the server console instead.",
    bannerPlayProtected: "Play protection is active: the terminal is playing, so install/upgrade/power actions are blocked. Stop playback from the server console first.",
    errPlayProtected: "FR-3.10: the terminal is playing; stop playback before performing this action.",
    errPlayProtectedUpgrade: "FR-3.10: the terminal is playing; stop playback before upgrading",
    errPlayProtectedInstall: "FR-3.10: the terminal is playing; stop playback before installing audio services",
    errAllowLocalOff: "Local control is disabled (ALLOW_LOCAL=false); use the server console instead.",
    errSecretMissing: "Missing or invalid node secret (X-Node-Secret); local actions are unavailable.",
    errReadOnlySecret: "Read access requires the node secret (X-Node-Secret); use the server console instead.",
    errSecretLoopback: "The node secret is only available on loopback.",
    errNotConnectedZat: "Not connected to the server ZAT",
    stNotInstalled: "Not installed", stError: "Error", stRunning: "Running", stStopped: "Disabled",
    componentSummary: "{installed} installed · {running} running · {total} components",
    componentEmpty: "Component status unavailable.",
    badgeSystem: "System-provided", badgeDependency: "Dependency", enabled: "Enabled", disabled: "Disabled",
    stateRunningLabel: "State", stateEnabledLabel: "Start on boot", serviceUnitLabel: "Service unit", sourceLabel: "Source",
    metaDeps: "Dependencies {list}", metaProcess: "Process {list}", metaVersion: "Version {version}", occupiesDac: "Uses DAC",
    btnInstall: "Install", btnDisable: "Disable", btnEnable: "Enable", btnConfig: "Configure", btnUninstall: "Uninstall",
    disabledNoUnitTitle: "No systemd service unit; cannot start",
    blockedPolicy: "Current policy does not allow component actions", blockedBusy: "Component action in progress",
    dacEmpty: "No process is using a DAC.",
    outputDefault: "Default", outputNext: " · next {device}",
    audioCurrent: "Current output: {value}", audioProbeError: "ALSA probe failed: {error}", deviceDirUnavailable: "device directory unavailable",
    alsaEmpty: "No ALSA playback devices found.", currentOutputBadge: "Current",
    compatPass: "Pass", compatWarn: "Warning", compatFail: "Fail",
    compatFlavorAudio: "Audio package", compatFlavorManagement: "Management package",
    compatSummary: "{flavor} · pass {pass} · warning {warn} · fail {fail} · {when}",
    notChecked: "Not checked yet", compatEmpty: "No compatibility results yet.", currentLabel: "Current", expectedLabel: "Required",
    compatRefreshing: "Rechecking…", compatDone: "Compatibility check complete",
    versionLabel: "Version", latestAvailable: "Latest available", providedByServer: "Provided by the server app repository", noExtraConfig: "This component needs no extra configuration.",
    pickerInstalled: "Installed · {version} · {state} · {count} available versions ({arch})",
    pickerAvailable: "{count} available versions ({arch})", localArch: "local architecture", systemBundled: "system-provided",
    pickerTitle: "Add / configure component", pickerEmpty: "The server has no distributable packages for this architecture.",
    installModalTitle: "Install {name}", configModalTitle: "Configure {name}",
    confirmUninstall: "Uninstall {name}?",
    toastInstalled: "{name} installed", toastConfigApplied: "Configuration applied", toastUninstalled: "{name} uninstalled",
    toastEnabled: "{name} enabled", toastDisabled: "{name} disabled",
    confirmPower: "{action} this terminal? Playback will be interrupted.",
    powerReboot: "Reboot", powerShutdown: "Shut down", toastPowerSent: "{action} command sent",
    osFailed: "Action failed: {error}", unknownError: "Unknown error",
    osUpgradable: "{count} packages upgradable", osRebootRequired: "Reboot required", osWhen: " · {when}",
    checkingUpdates: "Checking for updates…", checkDone: "Check complete", checkFailed: "Check failed",
    upgradeScopeSelected: "the selected {count} packages", upgradeScopeAll: "all upgradable packages",
    confirmUpgrade: "Upgrade {scope}? Do not cut power during the upgrade.", upgrading: "Upgrading…",
    upgradeDone: "Upgrade complete", upgradeFailed: "Upgrade failed",
    netDns: "DNS resolution", netTcp: "TCP connection", netMdns: "mDNS discovery", netSsdp: "SSDP discovery", netMulticast: "Multicast join",
    diagRunning: "Running diagnostics…", netOk: "OK", netFail: "Failed", netEmpty: "No diagnostic results.", diagDone: "Diagnostics complete",
    uptimeDHM: "{d}d {h}h {m}m", uptimeHM: "{h}h {m}m",
    zatConnected: "ZAT connected", zatDisconnected: "ZAT disconnected", waitingPlayback: "Waiting for playback", notConnected: "Not connected",
    stereo: "Stereo", channels: "{count} channels",
    queuePosition: "Track {pos} / {total} · {mode}",
    modeSequence: "Sequential", modeLoopAll: "Repeat all", modeLoopOne: "Repeat one", modeShuffle: "Shuffle",
    statusPlaying: "Playing", statusPaused: "Paused", statusReady: "Ready", statusStopped: "Stopped",
    statusAuthenticated: "Connected", statusError: "Error", statusIdle: "Idle",
  },
};

function detectLang() {
  const nav = typeof navigator !== "undefined" ? navigator : {};
  const languages = Array.isArray(nav.languages) && nav.languages.length ? nav.languages : [nav.language];
  for (const item of languages) {
    const l = String(item || "").toLowerCase();
    if (/^en(?:-|$)/.test(l)) return "en";
    if (/^zh(?:-|$)/.test(l)) return /(?:^|-)(?:hant|tw|hk|mo)(?:-|$)/.test(l) ? "zh-TW" : "zh-CN";
  }
  return "zh-CN";
}
const UI_LANG = (() => {
  const preset = typeof globalThis !== "undefined" ? globalThis.__zephyrUiLocale : "";
  return UI_STRINGS[preset] ? preset : detectLang();
})();

function t(key, vars) {
  const table = UI_STRINGS[UI_LANG] || UI_STRINGS["zh-CN"];
  let s = table[key] != null ? table[key] : UI_STRINGS["zh-CN"][key];
  if (s == null) return key;
  Object.keys(vars || {}).forEach((k) => { s = s.replace("{" + k + "}", vars[k]); });
  return s;
}

function applyI18n() {
  if (typeof document === "undefined") return;
  if (document.documentElement) document.documentElement.lang = UI_LANG;
  if (document.title !== undefined) document.title = t("pageTitle");
  if (!document.querySelectorAll) return;
  for (const el of document.querySelectorAll("[data-i18n]")) el.textContent = t(el.getAttribute("data-i18n"));
  for (const attr of ["title", "placeholder", "aria-label", "aria-description", "alt"]) {
    for (const el of document.querySelectorAll("[data-i18n-" + attr + "]")) {
      el.setAttribute(attr, t(el.getAttribute("data-i18n-" + attr)));
    }
  }
}

// 阶段 D3：投放面探测。?surface=kiosk 在 <html> 上打面标记，CSS 与渲染期分支都只
// 认这个标记；无标记即默认面，行为与历史完全一致（读取一次，SPA 内不持久化）。
function readSurface(search) {
  return /(?:^|[?&])surface=kiosk(?:&|$)/.test(String(search == null ? "" : search)) ? "kiosk" : "";
}

function applySurface() {
  const surface = readSurface(typeof location !== "undefined" ? location.search : "");
  if (typeof document === "undefined" || !document.documentElement || !document.getElementById) return surface;
  if (surface) document.documentElement.dataset.surface = surface;
  // 传输面板只在 kiosk 面出现；默认面保持 hidden，不参与任何渲染与交互。
  const panel = document.getElementById("transport-panel");
  if (panel) panel.hidden = surface !== "kiosk";
  return surface;
}

const UI_SURFACE = applySurface();
function isKiosk() { return UI_SURFACE === "kiosk"; }

const BACKEND_ERRORS = {
  "FR-3.10：终端正在播放，请先停止播放再执行此操作。": "errPlayProtected",
  "FR-3.10：终端正在播放，请先停止播放再升级": "errPlayProtectedUpgrade",
  "FR-3.10：终端正在播放，请先停止播放再安装音频服务": "errPlayProtectedInstall",
  "本地控制已禁用（ALLOW_LOCAL=false），请通过服务端控制台操作。": "errAllowLocalOff",
  "缺少或错误的节点密钥（X-Node-Secret），无法执行本地操作。": "errSecretMissing",
  "只读访问需要节点密钥（X-Node-Secret），请通过服务端控制台操作。": "errReadOnlySecret",
  "节点密钥仅对本机回环访问开放。": "errSecretLoopback",
  "未连接到服务端 ZAT": "errNotConnectedZat",
};
function localizeError(message) {
  const raw = String(message == null ? "" : message);
  const key = BACKEND_ERRORS[raw];
  return key ? t(key) : raw;
}

function queueModeLabel(mode) {
  const keys = { sequence: "modeSequence", loop_all: "modeLoopAll", loop_one: "modeLoopOne", shuffle: "modeShuffle" };
  return t(keys[mode] || "modeSequence");
}

function esc(s) {
  return String(s == null ? "" : s).replace(/[&<>"']/g, (c) =>
    ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}

async function api(path, method = "GET", body) {
  const opt = { method, headers: {} };
  if (method !== "GET") {
    opt.headers["X-Local-UI"] = "1";
    if (nodeSecret) opt.headers["X-Node-Secret"] = nodeSecret;
  }
  if (body !== undefined) {
    opt.headers["Content-Type"] = "application/json";
    opt.body = JSON.stringify(body);
  }
  const res = await fetch(path, opt);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const e = new Error(data.error || ("HTTP " + res.status));
    e.status = res.status;
    throw e;
  }
  return data;
}

function mutationBlocked() {
  const id = lastIdentity || {};
  return id.allow_local === false || (!!id.playing && !!id.play_protect);
}

function renderBanner() {
  const b = $("banner");
  const id = lastIdentity || {};
  let msg = gateBlockMsg;
  if (!msg) {
    if (id.allow_local === false) {
      msg = t("bannerAllowLocalOff");
    } else if (id.playing && id.play_protect) {
      msg = t("bannerPlayProtected");
    }
  }
  if (msg) {
    b.textContent = msg;
    b.className = "banner warn";
    b.hidden = false;
  } else {
    b.hidden = true;
  }
}

function applyGates(id) {
  const blocked = id.allow_local === false || (id.playing && id.play_protect);
  ["btn-os-check", "btn-os-upgrade", "btn-netdiag", "btn-add-svc"].forEach((bid) => {
    const el = $(bid);
    if (el) el.disabled = blocked;
  });
  $("btn-reboot").disabled = !id.allow_power || blocked;
  $("btn-shutdown").disabled = !id.allow_power || blocked;
  // 阶段 D3：kiosk 传输控制只受 ALLOW_LOCAL 约束——后端 gateBase 对播放控制不看
  // 播放保护（播放中必须能停），所以这里不复用上面的 blocked，且只作用于 kiosk 面。
  if (isKiosk()) ["tp-prev", "tp-toggle", "tp-next", "tp-stop", "tp-volume"].forEach((bid) => {
    const el = $(bid);
    if (el) el.disabled = id.allow_local === false;
  });
}

function toast(msg, kind = "") {
  const el = $("toast");
  el.textContent = msg;
  el.className = "toast " + kind;
  el.hidden = false;
  clearTimeout(el._timer);
  el._timer = setTimeout(() => (el.hidden = true), 3500);
}

function fmtUptime(sec) {
  sec = Math.floor(sec || 0);
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  return d ? t("uptimeDHM", { d, h, m }) : t("uptimeHM", { h, m });
}

function setBar(id, pct, hot) {
  const el = $(id);
  el.style.width = Math.max(0, Math.min(100, pct)) + "%";
  el.className = pct >= (hot || 90) ? "hot" : "";
}

function renderIdentity(id) {
  lastIdentity = id;
  $("alias").textContent = id.alias || t("aliasDefault");
  $("arch").textContent = id.arch || "";
  $("agentver").textContent = "Agent " + (id.agent_version || "");
  const sl = $("serverlink");
  sl.textContent = id.server_reachable ? t("serverConnected") : t("serverOffline");
  sl.className = "pill " + (id.server_reachable ? "ok" : "bad");
  const sy = $("syslink");
  sy.textContent = id.system_available ? t("systemReady") : t("systemUnavailable");
  sy.className = "pill " + (id.system_available ? "ok" : "bad");
  $("si-ip").textContent = id.ip || "–";
  $("si-node").textContent = id.node_id || "–";
  $("si-node").title = id.node_id || "";
  applyGates(id);
  renderBanner();
}

function renderMetrics(m) {
  $("m-cpu").textContent = (m.cpu_percent || 0).toFixed(0) + "%";
  setBar("bar-cpu", m.cpu_percent || 0);
  $("m-mem").textContent = (m.mem_percent || 0).toFixed(0) + "%";
  setBar("bar-mem", m.mem_percent || 0);
  $("m-temp").textContent = (m.temp_c || 0).toFixed(1) + "°C";
  setBar("bar-temp", (m.temp_c || 0), 75);
  $("m-disk").textContent = (m.disk_percent || 0).toFixed(0) + "%";
  setBar("bar-disk", m.disk_percent || 0);
  $("m-load").textContent = (m.load || []).map((x) => x.toFixed(2)).join(" ");
  $("m-uptime").textContent = fmtUptime(m.uptime_sec);
  $("si-distro").textContent = m.distro || "–";
  $("si-kernel").textContent = m.kernel || "–";
}

function statusText(s) {
  if (!s.installed) return t("stNotInstalled");
  if (s.active_state === "failed") return t("stError");
  return s.running ? t("stRunning") : t("stStopped");
}

function renderServices(list) {
  const wrap = $("component-list");
  const blocked = mutationBlocked() || componentActionBusy;
  wrap.innerHTML = "";
  const installed = list.filter((s) => s.installed).length;
  const running = list.filter((s) => s.running).length;
  $("component-summary").textContent = t("componentSummary", { installed, running, total: list.length });
  if (!list.length) {
    wrap.innerHTML = '<div class="empty-state">' + esc(t("componentEmpty")) + "</div>";
    return;
  }
  list.forEach((s) => {
    const card = document.createElement("div");
    card.className = "component-row";
    card.setAttribute("role", "listitem");
    const dotClass = !s.installed ? "" : s.running ? "on" : s.active_state === "failed" ? "failed" : "off";
    const proto = s.protocol ? `<span class="badge">${esc(s.protocol.toUpperCase())}</span>` : "";
    const sysBadge = s.source === "system" ? '<span class="badge sys">' + esc(t("badgeSystem")) + "</span>" : "";
    const helperBadge = s.category === "dependency" ? '<span class="badge muted">' + esc(t("badgeDependency")) + "</span>" : "";
    const stateClass = !s.installed ? "" : s.running ? "good" : s.active_state === "failed" ? "bad" : "warn";
    const enabledText = s.enabled ? t("enabled") : t("disabled");
    const enabledClass = s.enabled ? "good" : "";
    const sourceText = s.source === "system" ? t("badgeSystem") : s.source === "server" ? t("providedByServer") : "–";
    const helpers = (s.helpers || []).length ? `<span>${esc(t("metaDeps", { list: s.helpers.join(", ") }))}</span>` : "";
    const proc = s.process
      ? `<span>${esc(t("metaProcess", { list: s.process + ((s.pids || []).length ? " · PID " + s.pids.join(", ") : "") }))}</span>`
      : "";
    const version = s.version ? `<span>${esc(t("metaVersion", { version: s.version }))}</span>` : "";
    let actions;
    if (!s.installed) {
      actions = '<button class="btn primary" data-act="install">' + esc(t("btnInstall")) + "</button>";
    } else {
      const toggle = s.running
        ? '<button class="btn warn" data-act="disable">' + esc(t("btnDisable")) + "</button>"
        : `<button class="btn good" data-act="enable"${s.unit ? "" : ' disabled title="' + esc(t("disabledNoUnitTitle")) + '"'}>${esc(t("btnEnable"))}</button>`;
      actions = s.source === "system" ? toggle : `${toggle}
        <button class="btn" data-act="config">${esc(t("btnConfig"))}</button>
        <button class="btn danger" data-act="uninstall">${esc(t("btnUninstall"))}</button>`;
    }
    card.innerHTML = `
      <div class="component-main">
        <span class="dot ${dotClass}" aria-hidden="true"></span>
        <div style="min-width:0">
          <div class="component-name"><h3>${esc(s.name)}</h3>${proto}${sysBadge}${helperBadge}</div>
          <div class="component-desc">${esc(s.description || "")}</div>
        </div>
      </div>
      <div class="component-state">
        <span>${esc(t("stateRunningLabel"))}<b class="${stateClass}">${esc(statusText(s))}</b></span>
        <span>${esc(t("stateEnabledLabel"))}<b class="${enabledClass}">${esc(enabledText)}</b></span>
        <span>${esc(t("serviceUnitLabel"))}<b title="${esc(s.unit || "")}">${esc(s.unit || "–")}</b></span>
        <span>${esc(t("sourceLabel"))}<b>${esc(sourceText)}</b></span>
      </div>
      <div class="component-actions">${actions}</div>
      <div class="component-meta">${version}${proc}${helpers}${s.occupies_dac ? "<span>" + esc(t("occupiesDac")) + "</span>" : ""}</div>`;
    card.querySelectorAll("button[data-act]").forEach((b) => {
      if (blocked) {
        b.disabled = true;
        b.title = mutationBlocked() ? t("blockedPolicy") : t("blockedBusy");
      }
      b.addEventListener("click", () => onAction(s, b.dataset.act));
    });
    wrap.appendChild(card);
  });
}

function renderDAC(holders) {
  const list = $("dac-list");
  if (!holders || !holders.length) {
    list.innerHTML = '<div class="empty-state">' + esc(t("dacEmpty")) + "</div>";
    return;
  }
  list.innerHTML = holders.map((h) =>
    `<div class="dac-item"><span><b>${esc(h.process || "?")}</b> · PID ${esc(h.pid)}</span><span>${esc(h.device)}</span></div>`
  ).join("");
}

function deviceLabel(hw) {
  const dev = npDevices.find((d) => d.hw === hw);
  return dev ? `${dev.name} · ${dev.hw}` : hw;
}

function outputReadout(p) {
  p = p || {};
  const preferred = p.device || "default";
  const active = p.alsa_device || preferred;
  let text = active === "default" ? t("outputDefault") : deviceLabel(active);
  if (p.alsa_device && preferred !== "default" && preferred !== active) text += t("outputNext", { device: preferred });
  return text;
}

function updateAudioCurrent() {
  $("audio-current").textContent = t("audioCurrent", { value: outputReadout(lastPlayback) });
}

function renderDevices(report) {
  report = report || {};
  npDevices = report.devices || [];
  const preferred = (lastPlayback && lastPlayback.device) || "default";
  if (!npDevices.length) {
    $("dev-list").innerHTML = report.available === false
      ? '<div class="empty-state error">' + esc(t("audioProbeError", { error: report.error || t("deviceDirUnavailable") })) + "</div>"
      : '<div class="empty-state">' + esc(t("alsaEmpty")) + "</div>";
  } else {
    $("dev-list").innerHTML = npDevices.map((d) => {
      const current = d.hw === preferred;
      return `<div class="device-item${current ? " current" : ""}">
        <div><div class="device-name">${esc(d.name)}</div><div class="device-hw">${esc(d.hw)}</div></div>
        ${current ? '<span class="badge">' + esc(t("currentOutputBadge")) + "</span>" : ""}
      </div>`;
    }).join("");
  }
  updateAudioCurrent();
}

const COMPAT_LABEL_KEYS = { pass: "compatPass", warn: "compatWarn", fail: "compatFail" };
function compatLabel(status) {
  const key = COMPAT_LABEL_KEYS[status];
  return key ? t(key) : status;
}
function renderCompatibility(report) {
  const checks = (report && report.checks) || [];
  const status = (report && report.status) || "warn";
  const counts = { pass: 0, warn: 0, fail: 0 };
  checks.forEach((c) => { counts[c.status] = (counts[c.status] || 0) + 1; });
  const flavor = report && report.flavor === "audio" ? t("compatFlavorAudio") : t("compatFlavorManagement");
  const when = report && report.checked_at ? new Date(report.checked_at * 1000).toLocaleString(UI_LANG) : t("notChecked");
  $("compat-summary").textContent = t("compatSummary", {
    flavor, pass: counts.pass, warn: counts.warn, fail: counts.fail, when
  });
  $("compat-status").textContent = compatLabel(status);
  $("compat-status").className = "compat-status pill " + (status === "pass" ? "ok" : status === "fail" ? "bad" : "warn");
  $("compat-checks").innerHTML = checks.length ? checks.map((c) => `
    <div class="compat-check ${esc(c.status)}">
      <div class="compat-check-head"><b>${esc(c.name)}</b><span class="compat-flag">${esc(compatLabel(c.status))}</span></div>
      <div class="compat-values">
        ${c.current ? `<span>${esc(t("currentLabel"))} <b>${esc(c.current)}</b></span>` : ""}
        ${c.expected ? `<span>${esc(t("expectedLabel"))} <b>${esc(c.expected)}</b></span>` : ""}
      </div>
      ${c.detail ? `<div class="compat-detail">${esc(c.detail)}</div>` : ""}
    </div>`).join("") : '<div class="empty-state">' + esc(t("compatEmpty")) + "</div>";
}

async function refreshCompatibility() {
  const btn = $("btn-compat-refresh");
  btn.disabled = true;
  $("compat-summary").textContent = t("compatRefreshing");
  try {
    renderCompatibility(await api("local/api/compatibility/refresh", "POST"));
    toast(t("compatDone"), "ok");
  } catch (e) {
    const msg = localizeError(e.message);
    $("compat-summary").textContent = msg;
    toast(msg, "err");
  } finally {
    btn.disabled = false;
  }
}
$("btn-compat-refresh").addEventListener("click", refreshCompatibility);

async function loadStatus() {
  if (statusLoading) return;
  statusLoading = true;
  try {
    const st = await api("local/api/status");
    renderIdentity(st.identity);
    renderMetrics(st.metrics);
    renderCompatibility(st.compatibility);
    services = st.services || [];
    renderServices(services);
    renderDAC(st.dac);
    renderDevices(st.device_status || { devices: st.devices || [], available: true });
  } catch (e) {
    // Keep the last good render during transient status failures.
  } finally {
    statusLoading = false;
  }
}

let modalOk = null;
function openModal(title, bodyHTML, onOk) {
  $("modal-title").textContent = title;
  $("modal-body").innerHTML = bodyHTML;
  modalOk = onOk;
  $("modal-ok").hidden = false;
  $("modal").hidden = false;
}
function closeModal() { $("modal").hidden = true; modalOk = null; }
$("modal-cancel").addEventListener("click", closeModal);
$("modal-ok").addEventListener("click", async () => {
  if (!modalOk) return closeModal();
  $("modal-ok").disabled = true;
  try { await modalOk(); closeModal(); }
  catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    toast(msg, "err");
  } finally { $("modal-ok").disabled = false; }
});

function fieldsHTML(svc, withVersion) {
  let html = "";
  if (withVersion) {
    const entry = catalog.find((c) => c.app_id === svc.app_id);
    const versions = (entry && entry.versions) || [];
    const opts = versions.length
      ? versions.map((v) => `<option value="${esc(v)}">${esc(v)}</option>`).join("")
      : '<option value="">' + esc(t("latestAvailable")) + "</option>";
    html += `<div class="field"><label>${esc(t("versionLabel"))}</label><select id="f-version">${opts}</select>
      <div class="help">${esc(t("providedByServer"))}</div></div>`;
  }
  (svc.config_fields || []).forEach((f) => {
    const val = (svc.config && svc.config[f.key]) || f.default || "";
    html += `<div class="field"><label>${esc(f.label)}</label>
      <input id="f-${esc(f.key)}" value="${esc(val)}" placeholder="${esc(f.placeholder || "")}">
      ${f.help ? `<div class="help">${esc(f.help)}</div>` : ""}</div>`;
  });
  return html || '<div class="help">' + esc(t("noExtraConfig")) + "</div>";
}

function collectConfig(svc) {
  const cfg = {};
  (svc.config_fields || []).forEach((f) => {
    const el = $("f-" + f.key);
    if (el) cfg[f.key] = el.value;
  });
  return cfg;
}

async function ensureCatalog() {
  try { catalog = (await api("local/api/catalog")) || []; }
  catch (e) { catalog = []; }
}

async function openSvcPicker() {
  await ensureCatalog();
  const rows = catalog.map((c) => {
    const svc = services.find((s) => s.app_id === c.app_id);
    const installed = !!(svc && svc.installed);
    const nv = (c.versions || []).length;
    const arch = (lastIdentity && lastIdentity.arch) || t("localArch");
    const sub = installed
      ? t("pickerInstalled", {
        version: svc.version || t("systemBundled"),
        state: svc.running ? t("stRunning") : t("stStopped"),
        count: nv, arch,
      })
      : t("pickerAvailable", { count: nv, arch });
    const action = installed && svc.source === "system"
      ? '<span class="badge sys">' + esc(t("badgeSystem")) + "</span>"
      : `<button class="btn ${installed ? "" : "primary"}" data-pick="${esc(c.app_id)}" data-mode="${installed ? "config" : "install"}">${esc(installed ? t("btnConfig") : t("btnInstall"))}</button>`;
    return `<div class="pick-row"><div><b>${esc(c.name)}</b><div class="sub">${esc(sub)}</div></div>${action}</div>`;
  }).join("");
  openModal(t("pickerTitle"), rows || '<div class="hint">' + esc(t("pickerEmpty")) + "</div>", null);
  $("modal-ok").hidden = true;
  $("modal-body").querySelectorAll("button[data-pick]").forEach((b) => {
    b.addEventListener("click", () => {
      const id = b.dataset.pick;
      const svc = services.find((s) => s.app_id === id) ||
        { app_id: id, name: (catalog.find((c) => c.app_id === id) || {}).name || id };
      closeModal();
      onAction(svc, b.dataset.mode);
    });
  });
}
$("btn-add-svc").addEventListener("click", openSvcPicker);

async function onAction(svc, act) {
  try {
    if (act === "install") {
      await ensureCatalog();
      openModal(t("installModalTitle", { name: svc.name }), fieldsHTML(svc, true), async () => {
        const verEl = $("f-version");
        const version = verEl ? verEl.value : "";
        await api(`local/api/services/${svc.app_id}/install`, "POST", { version, config: collectConfig(svc) });
        gateBlockMsg = "";
        toast(t("toastInstalled", { name: svc.name }), "ok");
        loadStatus();
      });
    } else if (act === "config") {
      openModal(t("configModalTitle", { name: svc.name }), fieldsHTML(svc, false), async () => {
        await api(`local/api/services/${svc.app_id}/config`, "POST", { config: collectConfig(svc) });
        gateBlockMsg = "";
        toast(t("toastConfigApplied"), "ok");
        loadStatus();
      });
    } else if (act === "uninstall") {
      if (!confirm(t("confirmUninstall", { name: svc.name }))) return;
      componentActionBusy = true;
      renderServices(services);
      await api(`local/api/services/${svc.app_id}/uninstall`, "POST");
      gateBlockMsg = "";
      toast(t("toastUninstalled", { name: svc.name }), "ok");
    } else {
      componentActionBusy = true;
      renderServices(services);
      await api(`local/api/services/${svc.app_id}/${act}`, "POST");
      gateBlockMsg = "";
      toast(t(act === "enable" ? "toastEnabled" : "toastDisabled", { name: svc.name }), "ok");
    }
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    toast(msg, "err");
  } finally {
    if (componentActionBusy) {
      componentActionBusy = false;
      loadStatus();
    }
  }
}

async function power(action) {
  const label = action === "reboot" ? t("powerReboot") : t("powerShutdown");
  if (!confirm(t("confirmPower", { action: label }))) return;
  try {
    await api("local/api/power", "POST", { action });
    gateBlockMsg = "";
    toast(t("toastPowerSent", { action: label }), "ok");
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    toast(msg, "err");
  }
}
$("btn-reboot").addEventListener("click", () => power("reboot"));
$("btn-shutdown").addEventListener("click", () => power("shutdown"));

function renderOSResult(res) {
  const log = $("os-log");
  log.textContent = res.log || "";
  log.hidden = !res.log;
  const data = res.data || {};
  const pkgs = data.packages || [];
  const summary = $("os-summary");
  if (res.status === "err" && !pkgs.length) {
    const reason = localizeError((res.log || t("unknownError")).split("\n")[0]);
    summary.textContent = t("osFailed", { error: reason });
  } else {
    const when = data.last_check ? new Date(data.last_check * 1000).toLocaleString(UI_LANG) : "";
    summary.innerHTML = t("osUpgradable", { count: "<b>" + pkgs.length + "</b>" }) +
      (data.reboot_required ? ' · <b class="warn-text">' + esc(t("osRebootRequired")) + "</b>" : "") +
      (when ? t("osWhen", { when: esc(when) }) : "");
  }
  $("os-packages").innerHTML = pkgs.map((p) =>
    `<label class="os-pkg"><input type="checkbox" data-pkg="${esc(p.name)}" checked>` +
    `<span class="os-pkg-name">${esc(p.name)}</span>` +
    `<span class="os-pkg-ver">${esc(p.current)} → <b>${esc(p.candidate)}</b></span></label>`
  ).join("");
}

async function osCheck() {
  const btn = $("btn-os-check");
  btn.disabled = true;
  $("os-summary").textContent = t("checkingUpdates");
  try {
    const res = await api("local/api/os/check", "POST");
    gateBlockMsg = "";
    renderOSResult(res);
    toast(res.status === "ok" ? t("checkDone") : t("checkFailed"), res.status === "ok" ? "ok" : "err");
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    $("os-summary").textContent = msg;
    toast(msg, "err");
  } finally {
    btn.disabled = false;
    if (lastIdentity) applyGates(lastIdentity);
    loadStatus();
  }
}

async function osUpgrade() {
  const checked = Array.from(document.querySelectorAll("#os-packages input[data-pkg]:checked"))
    .map((el) => el.dataset.pkg);
  const scope = checked.length ? t("upgradeScopeSelected", { count: checked.length }) : t("upgradeScopeAll");
  if (!confirm(t("confirmUpgrade", { scope }))) return;
  const btn = $("btn-os-upgrade");
  btn.disabled = true;
  $("os-summary").textContent = t("upgrading");
  try {
    const res = await api("local/api/os/upgrade", "POST", { packages: checked });
    gateBlockMsg = "";
    renderOSResult(res);
    toast(res.status === "ok" ? t("upgradeDone") : t("upgradeFailed"), res.status === "ok" ? "ok" : "err");
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    $("os-summary").textContent = msg;
    toast(msg, "err");
  } finally {
    btn.disabled = false;
    if (lastIdentity) applyGates(lastIdentity);
    loadStatus();
  }
}
$("btn-os-check").addEventListener("click", osCheck);
$("btn-os-upgrade").addEventListener("click", osUpgrade);

const NET_LABEL_KEYS = { dns: "netDns", tcp: "netTcp", mdns: "netMdns", ssdp: "netSsdp", multicast: "netMulticast" };
function netLabel(name) { return NET_LABEL_KEYS[name] ? t(NET_LABEL_KEYS[name]) : name; }
async function netdiag() {
  const btn = $("btn-netdiag");
  btn.disabled = true;
  $("net-results").innerHTML = '<div class="hint">' + esc(t("diagRunning")) + "</div>";
  try {
    const res = await api("local/api/netdiag", "POST");
    gateBlockMsg = "";
    const results = (res.data && res.data.results) || [];
    $("net-results").innerHTML = results.map((p) =>
      `<div class="net-item ${p.ok ? "ok" : "bad"}">` +
      `<span class="net-name">${esc(netLabel(p.name))}</span>` +
      `<span class="net-detail">${esc(p.detail)}</span>` +
      `<span class="net-ms">${p.ms}ms</span>` +
      `<span class="net-flag">${esc(p.ok ? t("netOk") : t("netFail"))}</span></div>`
    ).join("") || '<div class="hint">' + esc(t("netEmpty")) + "</div>";
    toast(t("diagDone"), "ok");
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    $("net-results").innerHTML = '<div class="hint">' + esc(msg) + "</div>";
    toast(msg, "err");
  } finally {
    btn.disabled = false;
    if (lastIdentity) applyGates(lastIdentity);
  }
}
$("btn-netdiag").addEventListener("click", netdiag);

function fmtTime(ms) {
  ms = Math.max(0, Math.floor(ms || 0));
  const s = Math.floor(ms / 1000);
  return Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
}

function npStateLabel(st) {
  switch (st) {
    case "playing": return t("statusPlaying");
    case "paused": return t("statusPaused");
    case "ready": return t("statusReady");
    case "stopped": return t("statusStopped");
    case "authenticated": return t("statusAuthenticated");
    case "error": return t("statusError");
    default: return t("statusIdle");
  }
}

function coverURL(base, hash, size) {
  if (!/^[a-f0-9]{16,128}$/i.test(String(hash || ""))) return "";
  try {
    const url = new URL(String(base || window.location.origin), window.location.origin);
    if (url.protocol !== "http:" && url.protocol !== "https:") return "";
    url.pathname = `/api/v1/covers/${encodeURIComponent(hash)}/${size}`;
    url.search = "";
    url.hash = "";
    return url.toString();
  } catch (_) {
    return "";
  }
}

function currentQueueTrack() {
  const q = lastQueue;
  if (!q || !Array.isArray(q.tracks) || !q.tracks.length) return null;
  const pos = Math.max(0, Math.min(Number(q.position) || 0, q.tracks.length - 1));
  return q.tracks[pos] || null;
}

function renderArtwork() {
  const p = lastPlayback || {};
  const track = currentQueueTrack();
  const hash = track && p.track_id && track.track_id === p.track_id ? track.cover_hash : "";
  const src = coverURL(lastIdentity && lastIdentity.server_url, hash, 640);
  if (src === npCoverSrc) return;
  npCoverSrc = src;
  const image = $("np-cover");
  image.hidden = true;
  image.onload = null;
  image.onerror = null;
  image.removeAttribute("src");
  image.parentElement.classList.remove("has-cover");
  if (!src) return;
  image.onload = () => {
    if (npCoverSrc === src) {
      image.hidden = false;
      image.parentElement.classList.add("has-cover");
    }
  };
  image.onerror = () => {
    if (npCoverSrc === src) {
      image.hidden = true;
      image.removeAttribute("src");
      image.parentElement.classList.remove("has-cover");
    }
  };
  image.referrerPolicy = "no-referrer";
  image.src = src;
}

function renderQueue() {
  const q = lastQueue;
  const tracks = q && Array.isArray(q.tracks) ? q.tracks : [];
  const pos = Math.max(0, Math.min(Number(q && q.position) || 0, Math.max(0, tracks.length - 1)));
  const mode = (q && q.mode) || "sequence";
  $("np-queue").textContent = tracks.length
    ? t("queuePosition", { pos: pos + 1, total: tracks.length, mode: queueModeLabel(mode) })
    : queueModeLabel(mode);
  renderArtwork();
}

async function loadQueue() {
  if (queueLoading) return;
  queueLoading = true;
  try { lastQueue = await api("local/api/playback/queue"); }
  catch (e) { /* Keep the last good queue during transient failures. */ }
  finally { queueLoading = false; }
  renderQueue();
}

// 阶段 D3：kiosk 触摸传输控制。路由与后端逐一对应：next/prev/play/pause/stop 为
// POST 空体，volume 为 POST {"volume":int}，均由 gateBase 把关（不看播放保护）。
const TRANSPORT_ROUTES = {
  prev: "local/api/playback/prev", next: "local/api/playback/next",
  play: "local/api/playback/play", pause: "local/api/playback/pause", stop: "local/api/playback/stop",
};
const TP_ICONS = {
  play: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5l11 7-11 7V5Z"/></svg>',
  pause: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 5v14"/><path d="M15 5v14"/></svg>',
};
let tpIconMode = "";

function renderTransport() {
  const toggle = $("tp-toggle");
  if (!toggle) return;
  const p = lastPlayback || {};
  const mode = p.playing ? "pause" : "play";
  if (mode !== tpIconMode) {
    tpIconMode = mode;
    toggle.dataset.mode = mode;
    toggle.innerHTML = TP_ICONS[mode];
    toggle.setAttribute("aria-label", t(mode === "pause" ? "pauseTrack" : "playTrack"));
  }
  const vol = clampVolume(p.volume == null ? 100 : p.volume);
  $("tp-volume-val").textContent = vol + "%";
  const slider = $("tp-volume");
  // 拖动中不回填，避免 1s 轮询把手指下的滑杆拽回去。
  if (document.activeElement !== slider) slider.value = String(vol);
}

function clampVolume(value) {
  return Math.max(0, Math.min(100, Math.round(Number(value) || 0)));
}

async function transport(action) {
  const path = TRANSPORT_ROUTES[action];
  if (!path) return;
  try {
    await api(path, "POST");
    gateBlockMsg = "";
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    toast(msg, "err");
  }
  // 操作后复用现有回灌路径：立即拉一次播放态与队列，轮询继续兜底。
  loadPlayback();
  loadQueue();
}

async function setVolume(value) {
  const vol = clampVolume(value);
  try {
    await api("local/api/playback/volume", "POST", { volume: vol });
    gateBlockMsg = "";
  } catch (e) {
    const msg = localizeError(e.message);
    if (e.status === 403) { gateBlockMsg = msg; renderBanner(); }
    toast(msg, "err");
  }
  loadPlayback();
}

// 阶段 D3：接线只属于 kiosk 面，默认面（只读控制台）不挂任何监听。
if (isKiosk()) {
  $("tp-prev").addEventListener("click", () => transport("prev"));
  $("tp-next").addEventListener("click", () => transport("next"));
  $("tp-stop").addEventListener("click", () => transport("stop"));
  $("tp-toggle").addEventListener("click", () => transport((lastPlayback || {}).playing ? "pause" : "play"));
  $("tp-volume").addEventListener("input", (ev) => {
    $("tp-volume-val").textContent = clampVolume(ev.target.value) + "%";
  });
  $("tp-volume").addEventListener("change", (ev) => setVolume(ev.target.value));
}

function renderPlayback(p) {
  lastPlayback = p;
  $("np-panel").classList.toggle("playing", !!p.playing);

  const conn = $("np-conn");
  conn.textContent = p.connected ? t("zatConnected") : t("zatDisconnected");
  conn.className = "pill " + (p.connected ? "ok" : "bad");

  const st = $("np-state");
  st.textContent = npStateLabel(p.state);
  st.className = "np-state " + (p.playing ? "on" : p.state === "paused" ? "pause" : p.state === "error" ? "error" : "");

  $("np-title").textContent = p.title || (p.connected ? t("waitingPlayback") : t("notConnected"));
  $("np-artist").textContent = p.artist || "";
  $("np-album").textContent = p.album || "";
  const fmt = [];
  if (p.codec) fmt.push(String(p.codec).toUpperCase());
  if (p.rate) fmt.push((p.rate / 1000).toFixed(1).replace(/\.0$/, "") + " kHz");
  if (p.channels) fmt.push(p.channels === 2 ? t("stereo") : t("channels", { count: p.channels }));
  $("np-format").textContent = fmt.join(" · ");

  const rate = p.rate || 44100;
  const posMS = p.pts ? (p.pts / rate) * 1000 : 0;
  const durMS = p.duration_ms || 0;
  const pct = durMS > 0 ? Math.max(0, Math.min(100, (posMS / durMS) * 100)) : 0;
  $("np-progress-fill").style.width = pct + "%";
  const progress = $("np-progress");
  if (progress) progress.setAttribute("aria-valuenow", String(Math.round(pct)));
  $("np-pos").textContent = fmtTime(posMS);
  $("np-dur").textContent = durMS > 0 ? fmtTime(durMS) : "--:--";

  $("np-buffer").style.width = Math.max(0, Math.min(100, (p.buffer_ms || 0) / 5)) + "%";
  $("np-buffer-ms").textContent = (p.buffer_ms || 0) + " ms";

  const volVal = p.volume == null ? 100 : p.volume;
  $("np-volume-val").textContent = volVal + "%";
  $("np-output-val").textContent = outputReadout(p);

  renderQueue();
  updateAudioCurrent();
  // 默认面是只读投放：传输行只在 kiosk 面参与渲染，默认面 DOM 一字不动。
  if (isKiosk()) renderTransport();
}

async function loadPlayback() {
  if (playbackLoading) return;
  playbackLoading = true;
  try { renderPlayback(await api("local/api/playback")); }
  catch (e) { /* Keep the last good playback state during transient failures. */ }
  finally { playbackLoading = false; }
}

async function loadSecret() {
  try {
    const r = await api("local/api/secret");
    nodeSecret = r.secret || "";
  } catch (e) {
    nodeSecret = "";
  }
}

applyI18n();
loadSecret();
loadStatus();
loadPlayback();
loadQueue();
setInterval(loadStatus, 3000);
setInterval(loadPlayback, 1000);
setInterval(loadQueue, 3000);
