"use strict";

const $ = (id) => document.getElementById(id);
const model = {
  identity: {},
  playback: {},
  transport: null,
  queue: null,
  queueError: "",
  stateError: "",
  stateBusy: false,
  queueBusy: false,
  controlBusy: false,
  seeking: false,
  volumeBusy: false,
  coverSrc: "",
  queueSignature: "",
  lastPosition: -1,
  lyrics: null,
  lyricsTrackID: "",
  lyricsSignature: "",
  lyricsBusy: false,
  lyricsError: "",
  lyricIndex: -1,
  lyricClock: { ms: 0, at: 0, playing: false },
  lyricFrame: 0,
  paneManual: false,
  paneAutoPending: true,
  sideRatio: 0.59,
  toastTimer: 0,
  history: null,
  historyError: "",
  historyBusy: false,
  historySignature: ""
};

// Vocabulary for the whole Android terminal console. The language set, detection
// order and placeholder style mirror the Linux console and main web console.
const CONSOLE_LANG = (() => {
  const supported = ["zh-CN", "zh-TW", "en"];
  const preset = typeof globalThis !== "undefined" ? globalThis.__zephyrUiLocale : "";
  if (supported.indexOf(preset) >= 0) return preset;
  const nav = typeof navigator !== "undefined" ? navigator : {};
  const languages = Array.isArray(nav.languages) && nav.languages.length ? nav.languages : [nav.language];
  for (const language of languages) {
    const tag = String(language || "").toLowerCase();
    if (/^en(?:-|$)/.test(tag)) return "en";
    if (/^zh(?:-|$)/.test(tag)) return /(?:^|-)(?:hant|tw|hk|mo)(?:-|$)/.test(tag) ? "zh-TW" : "zh-CN";
  }
  return "zh-CN";
})();
const STRINGS = {
  "zh-CN": {
    pageTitle: "Zephyr HiFi Kit · Android 播放终端",
    brandSubtitle: "Android 播放终端",
    connecting: "连接中", nowPlayingAria: "正在播放", albumCover: "专辑封面",
    waitingPlayback: "等待播放", waitingServerPush: "等待服务端推送音乐",
    selectTrackHint: "从服务端播放列表选择一首曲目", playbackProgress: "播放进度",
    playbackControls: "播放控制", prevTrack: "上一首", nextTrack: "下一首",
    play: "播放", pause: "暂停", resume: "继续", stop: "停止", volume: "音量",
    currentAudioOutputTitle: "当前音频输出", aaudioDefaultOutput: "AAudio 默认输出",
    playbackStatusAria: "播放状态", buffer: "缓冲", queue: "队列", server: "服务端",
    audioLink: "音频链路", checking: "检查中",
    historyLabel: "最近播放", historyHint: "最近 5 条播放记录",
    historyEmpty: "暂无播放历史。", historyFailed: "获取播放历史失败：{error}",
    historyJustNow: "刚刚", historyMinAgo: "{mins} 分钟前", historyHourAgo: "{hours} 小时前", historyDayAgo: "{days} 天前",
    resizerAria: "拖动调整歌词/播放列表宽度", resizerTitle: "拖动调整宽度",
    tabsAria: "歌词与播放列表切换", lyricsTab: "歌词", lyricsAria: "歌词", queueTab: "播放列表",
    noLyrics: "暂无歌词",
    lyricsEmptyDetail: "播放曲目后，这里会显示服务端缓存的内嵌歌词或同名 LRC 歌词",
    lyricsFooterIdle: "歌词由服务端统一缓存 · 随播放进度同步",
    queueFooterDefault: "播放列表保存在服务端 · 点击曲目可直接播放",
    queueEmpty: "播放列表为空", queueEmptyDetail: "在服务端控制台选择音乐后，这里会同步显示",
    queueFooter: "{mode} · 播放列表保存在服务端 · 点击曲目可直接播放",
    queueStoredServer: "播放列表保存在服务端", queueLoadFailed: "无法读取播放列表",
    trackMissing: "曲目已丢失", shufflePlaying: "随机播放中", queueRowAria: "播放第 {index} 首：{title}",
    statusPlaying: "正在播放", statusPaused: "已暂停", statusReady: "准备就绪",
    statusStopped: "已停止", statusError: "播放异常",
    modeSequence: "顺序播放", modeLoopAll: "循环全部", modeLoopOne: "单曲循环", modeShuffle: "随机播放",
    actualOutput: "实际输出",
    transportUnknownTitle: "尚未取到终端的传输状态。", transportEncrypted: "已加密",
    transportEncryptedTitle: "音频以 TLS 传输。校验的服务端公钥指纹：{fingerprint}",
    transportTofu: "首次握手记下（TOFU）", transportPlaintext: "明文",
    transportOffTitle: "终端已关闭 ZAT 传输加密。", transportWaiting: "待连接",
    transportWaitingTitle: "还没有到服务端的 ZAT 会话。", transportFailed: "加密失败",
    transportFailedTitle: "服务端要求 TLS，但握手未完成；音频不会退回明文。",
    transportUntracked: "尚未记录",
    transportPlainTitle: "服务端不接受 TLS 握手，音频以明文继续播放。指纹：{fingerprint}",
    localApiError: "本地接口异常", localApiErrorShort: "接口异常",
    zatConnected: "ZAT 已连接", connectedShort: "已连接",
    waitingRegistration: "等待注册", waitingRegistrationShort: "待注册",
    serverOffline: "服务端离线", offline: "离线", androidTerminal: "Android 终端",
    untitledTrack: "未命名曲目", unknownArtist: "未知艺术家",
    prevTrackWithTitle: "上一首：{title}", nextTrackWithTitle: "下一首：{title}",
    replayCurrent: "重新播放当前曲目",
    usbExclusive: "USB 独占 · {device}", aaudioDevice: "AAudio · {device}",
    volumeHwOwner: "位完美直通，增益由 DAC 硬件音量承载（当前 {volume}%）",
    volumePinned: "位完美直通，软件增益钉在 100%；此路径忽略滑杆",
    sigBitPerfect: "样本位全程不经软件处理，直通输出",
    sigDoPCarrier: "DSD 以 DoP 封装随 PCM 载波传输",
    badgeConverted: "已转换",
    sigFormatPcm: "本服务无该格式的原生解码器，已由 ffmpeg 转为 PCM 播放，非位完美",
    sigDsdPcm: "DSD 已由 ffmpeg 转为 PCM 播放（DAC 未接受 DoP），非位完美",
    lyricsReadFailedShort: "读取失败", lyricsReadFailedTitle: "无法读取歌词",
    lyricsReadFailedFooter: "歌词读取失败不影响音频播放", loading: "读取中",
    lyricsLoadingTitle: "正在读取歌词",
    lyricsLoadingDetail: "服务端正在提取内嵌歌词、同名歌词文件，或查询在线歌词库",
    lyricsPending: "歌词待补",
    lyricsPendingDetail: "在线歌词库暂未回答，服务端会自动重试；也可在音频中内嵌歌词或放置同名歌词文件",
    lyricsNoneDetail: "可在音频中内嵌歌词，或放置同名 .lrc / .ttml / .elrc 文件后重新播放",
    lyricsFooterCached: "歌词由服务端统一缓存", lyricsSynced: "LRC 同步", lyricsPlain: "纯文本",
    lyricsSourceEmbedded: "内嵌歌词 · 服务端缓存", lyricsSourceSidecar: "同名歌词文件 · 服务端缓存",
    lyricsSourceLrclib: "LRCLIB 在线歌词 · 服务端缓存", lyricsSourceCache: "服务端缓存歌词",
    errTimeout: "本地接口请求超时", errOperation: "操作失败", errSeek: "定位失败",
    errVolume: "音量设置失败", errStateUnavailable: "本地状态接口不可用",
    errServerUnavailable: "服务端暂时不可用",
    toastPaused: "已暂停", toastResumed: "继续播放", toastPrev: "已切换到上一首",
    toastNext: "已切换到下一首", toastStopped: "播放已停止", toastJump: "开始播放第 {index} 首",
  },
  "zh-TW": {
    pageTitle: "Zephyr HiFi Kit · Android 播放終端",
    brandSubtitle: "Android 播放終端",
    connecting: "連線中", nowPlayingAria: "正在播放", albumCover: "專輯封面",
    waitingPlayback: "等待播放", waitingServerPush: "等待伺服器推送音樂",
    selectTrackHint: "從伺服器播放清單選擇一首曲目", playbackProgress: "播放進度",
    playbackControls: "播放控制", prevTrack: "上一首", nextTrack: "下一首",
    play: "播放", pause: "暫停", resume: "繼續", stop: "停止", volume: "音量",
    currentAudioOutputTitle: "目前音訊輸出", aaudioDefaultOutput: "AAudio 預設輸出",
    playbackStatusAria: "播放狀態", buffer: "緩衝", queue: "佇列", server: "伺服器",
    audioLink: "音訊鏈路", checking: "檢查中",
    historyLabel: "最近播放", historyHint: "最近 5 條播放記錄",
    historyEmpty: "暫無播放歷史。", historyFailed: "取得播放歷史失敗：{error}",
    historyJustNow: "剛剛", historyMinAgo: "{mins} 分鐘前", historyHourAgo: "{hours} 小時前", historyDayAgo: "{days} 天前",
    resizerAria: "拖曳調整歌詞/播放清單寬度", resizerTitle: "拖曳調整寬度",
    tabsAria: "歌詞與播放清單切換", lyricsTab: "歌詞", lyricsAria: "歌詞", queueTab: "播放清單",
    noLyrics: "暫無歌詞",
    lyricsEmptyDetail: "播放曲目後，這裡會顯示伺服器快取的內嵌歌詞或同名 LRC 歌詞",
    lyricsFooterIdle: "歌詞由伺服器統一快取 · 隨播放進度同步",
    queueFooterDefault: "播放清單儲存在伺服器 · 點擊曲目可直接播放",
    queueEmpty: "播放清單為空", queueEmptyDetail: "在伺服器控制台選擇音樂後，這裡會同步顯示",
    queueFooter: "{mode} · 播放清單儲存在伺服器 · 點擊曲目可直接播放",
    queueStoredServer: "播放清單儲存在伺服器", queueLoadFailed: "無法讀取播放清單",
    trackMissing: "曲目已遺失", shufflePlaying: "隨機播放中", queueRowAria: "播放第 {index} 首：{title}",
    statusPlaying: "正在播放", statusPaused: "已暫停", statusReady: "準備就緒",
    statusStopped: "已停止", statusError: "播放異常",
    modeSequence: "順序播放", modeLoopAll: "循環全部", modeLoopOne: "單曲循環", modeShuffle: "隨機播放",
    actualOutput: "實際輸出",
    transportUnknownTitle: "尚未取得終端的傳輸狀態。", transportEncrypted: "已加密",
    transportEncryptedTitle: "音訊以 TLS 傳輸。校驗的伺服器公鑰指紋：{fingerprint}",
    transportTofu: "首次握手記下（TOFU）", transportPlaintext: "明文",
    transportOffTitle: "終端已關閉 ZAT 傳輸加密。", transportWaiting: "待連線",
    transportWaitingTitle: "還沒有到伺服器的 ZAT 工作階段。", transportFailed: "加密失敗",
    transportFailedTitle: "伺服器要求 TLS，但握手未完成；音訊不會退回明文。",
    transportUntracked: "尚未記錄",
    transportPlainTitle: "伺服器不接受 TLS 握手，音訊以明文繼續播放。指紋：{fingerprint}",
    localApiError: "本機介面異常", localApiErrorShort: "介面異常",
    zatConnected: "ZAT 已連線", connectedShort: "已連線",
    waitingRegistration: "等待註冊", waitingRegistrationShort: "待註冊",
    serverOffline: "伺服器離線", offline: "離線", androidTerminal: "Android 終端",
    untitledTrack: "未命名曲目", unknownArtist: "未知演出者",
    prevTrackWithTitle: "上一首：{title}", nextTrackWithTitle: "下一首：{title}",
    replayCurrent: "重新播放目前曲目",
    usbExclusive: "USB 獨佔 · {device}", aaudioDevice: "AAudio · {device}",
    volumeHwOwner: "位元完美直通，增益由 DAC 硬體音量承載（目前 {volume}%）",
    volumePinned: "位元完美直通，軟體增益釘在 100%；此路徑忽略滑桿",
    sigBitPerfect: "樣本位全程不經軟體處理，直通輸出",
    sigDoPCarrier: "DSD 以 DoP 封裝隨 PCM 載波傳輸",
    badgeConverted: "已轉換",
    sigFormatPcm: "本服務無此格式的原生解碼器，已由 ffmpeg 轉為 PCM 播放，非位完美",
    sigDsdPcm: "DSD 已由 ffmpeg 轉為 PCM 播放（DAC 未接受 DoP），非位完美",
    lyricsReadFailedShort: "讀取失敗", lyricsReadFailedTitle: "無法讀取歌詞",
    lyricsReadFailedFooter: "歌詞讀取失敗不影響音訊播放", loading: "讀取中",
    lyricsLoadingTitle: "正在讀取歌詞",
    lyricsLoadingDetail: "伺服器正在擷取內嵌歌詞、同名歌詞檔案，或查詢線上歌詞庫",
    lyricsPending: "歌詞待補",
    lyricsPendingDetail: "線上歌詞庫暫未回應，伺服器會自動重試；也可在音訊中內嵌歌詞或放置同名歌詞檔案",
    lyricsNoneDetail: "可在音訊中內嵌歌詞，或放置同名 .lrc / .ttml / .elrc 檔案後重新播放",
    lyricsFooterCached: "歌詞由伺服器統一快取", lyricsSynced: "LRC 同步", lyricsPlain: "純文字",
    lyricsSourceEmbedded: "內嵌歌詞 · 伺服器快取", lyricsSourceSidecar: "同名歌詞檔案 · 伺服器快取",
    lyricsSourceLrclib: "LRCLIB 線上歌詞 · 伺服器快取", lyricsSourceCache: "伺服器快取歌詞",
    errTimeout: "本機介面請求逾時", errOperation: "操作失敗", errSeek: "定位失敗",
    errVolume: "音量設定失敗", errStateUnavailable: "本機狀態介面不可用",
    errServerUnavailable: "伺服器暫時不可用",
    toastPaused: "已暫停", toastResumed: "繼續播放", toastPrev: "已切換到上一首",
    toastNext: "已切換到下一首", toastStopped: "播放已停止", toastJump: "開始播放第 {index} 首",
  },
  en: {
    pageTitle: "Zephyr HiFi Kit · Android Player",
    brandSubtitle: "Android player",
    connecting: "Connecting", nowPlayingAria: "Now playing", albumCover: "Album cover",
    waitingPlayback: "Waiting for playback", waitingServerPush: "Waiting for the server to push music",
    selectTrackHint: "Pick a track from the server queue", playbackProgress: "Playback progress",
    playbackControls: "Playback controls", prevTrack: "Previous", nextTrack: "Next",
    play: "Play", pause: "Pause", resume: "Resume", stop: "Stop", volume: "Volume",
    currentAudioOutputTitle: "Current audio output", aaudioDefaultOutput: "AAudio default output",
    playbackStatusAria: "Playback status", buffer: "Buffer", queue: "Queue", server: "Server",
    audioLink: "Audio link", checking: "Checking",
    historyLabel: "Recently played", historyHint: "Latest 5 finished tracks",
    historyEmpty: "No play history yet.", historyFailed: "Failed to load play history: {error}",
    historyJustNow: "just now", historyMinAgo: "{mins} min ago", historyHourAgo: "{hours} h ago", historyDayAgo: "{days} d ago",
    resizerAria: "Drag to resize lyrics and queue panes", resizerTitle: "Drag to resize",
    tabsAria: "Switch between lyrics and queue", lyricsTab: "Lyrics", lyricsAria: "Lyrics", queueTab: "Queue",
    noLyrics: "No lyrics",
    lyricsEmptyDetail: "Play a track to show server-cached embedded lyrics or a matching LRC file here",
    lyricsFooterIdle: "Lyrics are cached by the server · synced with playback",
    queueFooterDefault: "Queue is stored on the server · Select a track to play",
    queueEmpty: "Queue is empty", queueEmptyDetail: "Choose music from the server console and it will appear here",
    queueFooter: "{mode} · Queue is stored on the server · Select a track to play",
    queueStoredServer: "Queue is stored on the server", queueLoadFailed: "Failed to load the queue",
    trackMissing: "Track missing", shufflePlaying: "Shuffled", queueRowAria: "Play track {index}: {title}",
    statusPlaying: "Playing", statusPaused: "Paused", statusReady: "Ready",
    statusStopped: "Stopped", statusError: "Playback error",
    modeSequence: "Sequential", modeLoopAll: "Repeat all", modeLoopOne: "Repeat one", modeShuffle: "Shuffle",
    actualOutput: "Output",
    transportUnknownTitle: "Terminal transport status is not available yet.", transportEncrypted: "Encrypted",
    transportEncryptedTitle: "Audio is carried over TLS. Verified server public key fingerprint: {fingerprint}",
    transportTofu: "recorded on first handshake (TOFU)", transportPlaintext: "Plaintext",
    transportOffTitle: "ZAT transport encryption is disabled on this terminal.", transportWaiting: "Waiting",
    transportWaitingTitle: "No ZAT session with the server yet.", transportFailed: "Encryption failed",
    transportFailedTitle: "The server requires TLS but the handshake did not complete; audio will not fall back to plaintext.",
    transportUntracked: "not recorded",
    transportPlainTitle: "The server does not accept a TLS handshake; audio continues in plaintext. Fingerprint: {fingerprint}",
    localApiError: "Local API error", localApiErrorShort: "API error",
    zatConnected: "ZAT connected", connectedShort: "Connected",
    waitingRegistration: "Waiting for registration", waitingRegistrationShort: "Unregistered",
    serverOffline: "Server offline", offline: "Offline", androidTerminal: "Android terminal",
    untitledTrack: "Untitled track", unknownArtist: "Unknown artist",
    prevTrackWithTitle: "Previous: {title}", nextTrackWithTitle: "Next: {title}",
    replayCurrent: "Replay current track",
    usbExclusive: "USB exclusive · {device}", aaudioDevice: "AAudio · {device}",
    volumeHwOwner: "Bit-perfect passthrough; the DAC's hardware volume owns the gain (now {volume}%)",
    volumePinned: "Bit-perfect passthrough; the software gain is pinned at 100% and the slider is ignored",
    sigBitPerfect: "Sample bits pass through untouched, straight to the output",
    sigDoPCarrier: "DSD travels DoP-encapsulated on a PCM carrier",
    badgeConverted: "Converted",
    sigFormatPcm: "This build has no native decoder for the format, so ffmpeg converted it to PCM; not bit-perfect",
    sigDsdPcm: "DSD was converted to PCM by ffmpeg (the DAC did not accept DoP); not bit-perfect",
    lyricsReadFailedShort: "Read failed", lyricsReadFailedTitle: "Unable to load lyrics",
    lyricsReadFailedFooter: "Lyrics failures do not affect audio playback", loading: "Loading",
    lyricsLoadingTitle: "Loading lyrics",
    lyricsLoadingDetail: "The server is extracting embedded lyrics, a matching lyrics file, or querying the online lyrics library",
    lyricsPending: "Lyrics pending",
    lyricsPendingDetail: "The online lyrics library has not responded yet; the server will retry, or you can embed lyrics in the audio or place a matching lyrics file",
    lyricsNoneDetail: "Embed lyrics in the audio or place a matching .lrc / .ttml / .elrc file, then play again",
    lyricsFooterCached: "Lyrics are cached by the server", lyricsSynced: "LRC synced", lyricsPlain: "Plain text",
    lyricsSourceEmbedded: "Embedded lyrics · server cache", lyricsSourceSidecar: "Matching lyrics file · server cache",
    lyricsSourceLrclib: "LRCLIB online lyrics · server cache", lyricsSourceCache: "Server-cached lyrics",
    errTimeout: "Local API request timed out", errOperation: "Action failed", errSeek: "Seek failed",
    errVolume: "Failed to set volume", errStateUnavailable: "Local status API unavailable",
    errServerUnavailable: "Server temporarily unavailable",
    toastPaused: "Paused", toastResumed: "Resumed", toastPrev: "Switched to the previous track",
    toastNext: "Switched to the next track", toastStopped: "Playback stopped", toastJump: "Starting playback of track {index}",
  },
};
function t(key, vars) {
  const table = STRINGS[CONSOLE_LANG] || STRINGS["zh-CN"];
  let s = table[key] != null ? table[key] : STRINGS["zh-CN"][key];
  if (s == null) return key;
  Object.keys(vars || {}).forEach((k) => { s = s.replace("{" + k + "}", vars[k]); });
  return s;
}
function applyI18n() {
  if (typeof document === "undefined") return;
  if (document.documentElement) document.documentElement.lang = CONSOLE_LANG;
  if (document.title !== undefined) document.title = t("pageTitle");
  if (!document.querySelectorAll) return;
  for (const el of document.querySelectorAll("[data-i18n]")) el.textContent = t(el.getAttribute("data-i18n"));
  for (const attr of ["title", "placeholder", "aria-label", "aria-description", "alt"]) {
    for (const el of document.querySelectorAll("[data-i18n-" + attr + "]")) {
      el.setAttribute(attr, t(el.getAttribute("data-i18n-" + attr)));
    }
  }
}

function formatTime(ms) {
  const total = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return h ? `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}` : `${m}:${String(s).padStart(2, "0")}`;
}

function playbackLabel(state) {
  return ({ playing: t("statusPlaying"), paused: t("statusPaused"), ready: t("statusReady"), idle: t("waitingPlayback"), stopped: t("statusStopped"), error: t("statusError") })[state] || t("waitingPlayback");
}

function queueModeLabel(mode) {
  return ({ sequence: t("modeSequence"), loop_all: t("modeLoopAll"), loop_one: t("modeLoopOne"), shuffle: t("modeShuffle") })[mode] || t("modeSequence");
}

async function api(path, method = "GET", body) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 8000);
  const options = { method, cache: "no-store", signal: controller.signal };
  if (body !== undefined) {
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(body);
  }
  try {
    const response = await fetch(path, options);
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
    return data;
  } catch (error) {
    if (error.name === "AbortError") throw new Error(t("errTimeout"));
    throw error;
  } finally {
    clearTimeout(timeout);
  }
}

function toast(message, kind = "") {
  const node = $("toast");
  node.textContent = message;
  node.className = `toast show ${kind}`;
  clearTimeout(model.toastTimer);
  model.toastTimer = setTimeout(() => { node.className = "toast"; }, 3200);
}

function addBadge(parent, text, kind, title) {
  const node = document.createElement("span");
  node.className = `badge ${kind || ""}`;
  node.textContent = text;
  if (title) node.title = title;
  parent.appendChild(node);
}

// P2.2 parity: one short line per signal-path step the bit-perfect claim rests
// on, so the endpoint's own console says who touches the stream and who does not.
function bitPerfectTip(p) {
  const steps = [t("sigBitPerfect")];
  if (p.hw_volume) steps.push(t("volumeHwOwner", { volume: p.volume != null ? p.volume : 100 }));
  else if (p.mqa || p.dop) steps.push(t("volumePinned"));
  if (p.dop && p.dsd_rate) steps.push(t("sigDoPCarrier"));
  return steps.join("\n");
}

function coverURL(base, hash, size) {
  if (!base || !/^[a-f0-9]{16,128}$/i.test(String(hash || ""))) return "";
  try {
    const url = new URL(String(base), window.location.origin);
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
  const q = model.queue;
  if (!q || !Array.isArray(q.tracks) || !q.tracks.length) return null;
  const pos = Math.max(0, Math.min(Number(q.position) || 0, q.tracks.length - 1));
  return q.tracks[pos] || null;
}

// ZAT reports the active track as soon as setup arrives, but its title can lag
// behind the server queue. Use the queue only for the track it positively
// identifies, so a stale list can never replace the device's current selection.
function currentTrackInfo() {
  const p = model.playback;
  const queued = currentQueueTrack();
  const usable = !!p.connected && !!queued && (!p.track_id || queued.track_id === p.track_id);
  return {
    id: p.track_id || (usable ? queued.track_id : ""),
    title: p.title || (usable ? queued.title : ""),
    artist: p.artist || (usable ? queued.artist : ""),
    album: p.album || (usable ? queued.album : ""),
    duration: Number(p.duration_ms) || (usable ? Number(queued.duration_ms) || 0 : 0),
    codec: p.codec || (usable ? queued.codec : ""),
    rate: Number(p.source_rate) || (usable ? Number(queued.rate) || 0 : 0),
    channels: Number(p.channels) || (usable ? Number(queued.channels) || 0 : 0),
    bits: Number(p.source_bits) || (usable ? Number(queued.bits) || 0 : 0),
    bit_rate: Number(p.bit_rate) || (usable ? Number(queued.bit_rate) || 0 : 0)
  };
}

function formatAudioRate(rate) {
  const value = Number(rate) || 0;
  return value > 0 ? `${(value / 1000).toFixed(1)} kHz` : "—";
}

function formatBitRate(rate) {
  const value = Number(rate) || 0;
  if (value <= 0) return "";
  if (value >= 1000) return `${(value / 1000).toFixed(value >= 100000 ? 0 : 1)} kbps`;
  return `${Math.round(value)} bps`;
}

function dsdRateLabel(rate) {
  const multiple = Math.round((Number(rate) || 0) / 44100);
  return multiple > 0 ? `DSD${multiple}` : "DSD";
}

function formatSourceSpec(current, p) {
  const codec = String(current.codec || "").toLowerCase();
  const codecLabel = !codec ? "—" : codec === "dsd" ? "DSD" : codec.startsWith("pcm") ? "PCM" : codec.toUpperCase();
  const parts = [codecLabel];
  if (codec === "dsd") parts.push(dsdRateLabel(current.rate));
  else if (current.rate > 0) parts.push(formatAudioRate(current.rate));
  if (current.bits > 0 && codec !== "dsd") parts.push(`${current.bits} bit`);
  const bitRate = formatBitRate(current.bit_rate);
  if (bitRate) parts.push(bitRate);
  return parts.join("  ·  ");
}

function formatOutputSpec(p) {
  const parts = [t("actualOutput"), formatAudioRate(Number(p.output_rate) || Number(p.rate))];
  if (p.channels) parts.push(`${p.channels} ch`);
  if (p.dop) parts.push("DoP");
  return parts.join("  ·  ");
}

function renderArtwork() {
  const p = model.playback;
  const track = currentQueueTrack();
  const hash = p.connected && track && (!p.track_id || track.track_id === p.track_id) ? track.cover_hash : "";
  const src = coverURL(model.identity.server_url, hash, 640);
  if (src === model.coverSrc) return;
  model.coverSrc = src;
  const image = $("cover");
  image.hidden = true;
  image.onload = null;
  image.onerror = null;
  image.removeAttribute("src");
  if (!src) return;
  image.onload = () => {
    if (model.coverSrc === src) image.hidden = false;
  };
  image.onerror = () => {
    if (model.coverSrc === src) {
      image.hidden = true;
      image.removeAttribute("src");
    }
  };
  image.referrerPolicy = "no-referrer";
  image.src = src;
}

function lyricElapsed() {
  const clock = model.lyricClock;
  const total = Math.max(0, Number(model.playback.duration_ms) || 0);
  let ms = clock.ms + (clock.playing ? performance.now() - clock.at : 0);
  if (total > 0) ms = Math.min(ms, total);
  return Math.max(0, ms);
}

function syncLyricClock(elapsed, playing) {
  model.lyricClock = { ms: elapsed, at: performance.now(), playing };
}

// centerInList scrolls a list so the item sits at the vertical center of the
// visible area. Viewport-relative rects are used because offsetTop is relative
// to the nearest positioned ancestor (not the list), which previously pushed
// the highlight off-screen under the pane chrome.
function centerInList(list, item) {
  const lr = list.getBoundingClientRect();
  const ir = item.getBoundingClientRect();
  const delta = (ir.top + ir.height / 2) - (lr.top + lr.height / 2);
  const max = Math.max(0, list.scrollHeight - list.clientHeight);
  const top = Math.max(0, Math.min(max, list.scrollTop + delta));
  const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  list.scrollTo({ top, behavior: reduce ? "auto" : "smooth" });
}

function updateLyricHighlight(force) {
  const lyrics = model.lyrics;
  if (!lyrics || !lyrics.synced || !Array.isArray(lyrics.lines) || !lyrics.lines.length) return;
  const ms = lyricElapsed();
  const lines = lyrics.lines;
  let index = -1;
  for (let i = 0; i < lines.length; i++) {
    if ((Number(lines[i].time_ms) || 0) <= ms) index = i;
    else break;
  }
  const list = $("lyrics-list");
  if (index !== model.lyricIndex || force) {
    model.lyricIndex = index;
    Array.from(list.children).forEach((node, i) => {
      node.classList.toggle("active", i === index);
      node.classList.toggle("past", i < index);
      if (i !== index) node.style.removeProperty("--fill");
    });
    const cur = list.children[index];
    if (cur) centerInList(list, cur);
  }
  // Karaoke fill: sweep the active line from its start time toward the next
  // line's time, updated every animation frame while playing.
  const active = list.children[index];
  if (active) {
    const start = Number(lines[index].time_ms) || 0;
    const end = index + 1 < lines.length ? (Number(lines[index + 1].time_ms) || start + 4000) : start + 4000;
    const span = Math.max(500, end - start);
    const prog = Math.max(0, Math.min(1, (ms - start) / span));
    active.style.setProperty("--fill", (prog * 100).toFixed(1) + "%");
  }
}

function scheduleLyrics() {
  if (model.lyricFrame || document.hidden) return;
  if (model.lyrics && model.lyrics.synced && model.playback.state === "playing") {
    model.lyricFrame = requestAnimationFrame(tickLyrics);
  }
}

function tickLyrics() {
  model.lyricFrame = 0;
  if (document.hidden) return;
  updateLyricHighlight(false);
  scheduleLyrics();
}

function renderLyrics() {
  const list = $("lyrics-list");
  const empty = $("lyrics-empty");
  const status = $("lyrics-status");
  const footer = $("lyrics-footer");
  const title = $("lyrics-empty-title");
  const detail = $("lyrics-empty-detail");
  const trackID = currentTrackInfo().id;
  const lyrics = model.lyrics;
  model.lyricIndex = -1;
  if (!trackID) {
    status.textContent = t("waitingPlayback");
    title.textContent = t("noLyrics");
    detail.textContent = t("lyricsEmptyDetail");
    footer.textContent = t("lyricsFooterIdle");
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (model.lyricsError) {
    status.textContent = t("lyricsReadFailedShort");
    title.textContent = t("lyricsReadFailedTitle");
    detail.textContent = model.lyricsError;
    footer.textContent = t("lyricsReadFailedFooter");
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (model.lyricsBusy && !lyrics) {
    status.textContent = t("loading");
    title.textContent = t("lyricsLoadingTitle");
    detail.textContent = t("lyricsLoadingDetail");
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (!lyrics || lyrics.source === "none" || lyrics.source === "pending" || !Array.isArray(lyrics.lines) || !lyrics.lines.length) {
    // A pending row means the server could not ask the online library yet (rate limit or
    // outage), which is not the same statement as "this song has no lyrics".
    const pending = lyrics && lyrics.source === "pending";
    status.textContent = pending ? t("lyricsPending") : t("noLyrics");
    title.textContent = pending ? t("lyricsPending") : t("noLyrics");
    detail.textContent = pending ? t("lyricsPendingDetail") : t("lyricsNoneDetail");
    footer.textContent = t("lyricsFooterCached");
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  empty.hidden = true;
  status.textContent = lyrics.synced ? t("lyricsSynced") : t("lyricsPlain");
  footer.textContent = lyrics.source === "embedded" ? t("lyricsSourceEmbedded") : lyrics.source === "sidecar" ? t("lyricsSourceSidecar") : lyrics.source === "lrclib" ? t("lyricsSourceLrclib") : t("lyricsSourceCache");
  const signature = JSON.stringify([lyrics.track_id, lyrics.source, lyrics.synced, lyrics.lines]);
  if (signature !== model.lyricsSignature) {
    model.lyricsSignature = signature;
    list.replaceChildren();
    lyrics.lines.forEach((line, index) => {
      const node = document.createElement("div");
      node.className = "lyric-line" + (line.text ? "" : " blank");
      node.dataset.index = String(index);
      node.textContent = line.text || "♪";
      list.appendChild(node);
    });
  }
  if (lyrics.synced) updateLyricHighlight(true);
  else Array.from(list.children).forEach(node => node.classList.remove("active", "past"));
}

async function loadLyrics(trackID) {
  if (model.lyricsBusy) return;
  model.lyricsBusy = true;
  renderLyrics();
  try {
    const lyrics = await api("/api/lyrics");
    if (model.lyricsTrackID === trackID) {
      model.lyrics = lyrics;
      model.lyricsError = "";
    }
  } catch (error) {
    if (model.lyricsTrackID === trackID) model.lyricsError = error.message || t("errServerUnavailable");
  } finally {
    model.lyricsBusy = false;
    if (model.lyricsTrackID === trackID) { renderLyrics(); autoSelectPane(); }
    else if (model.lyricsTrackID) loadLyrics(model.lyricsTrackID);
  }
}

/* The audio link is what the core resolved, not what the shell asked for: "auto" over
   a plaintext socket is the designed fallback when the source refuses a handshake, so
   it reads as cleartext rather than as a fault, and only a required handshake that never
   completed is an error. */
function transportLabel(p) {
  const tr = model.transport;
  if (!tr || !tr.policy) return { text: t("checking"), cls: "", title: t("transportUnknownTitle") };
  if (tr.encrypted) {
    return {
      text: t("transportEncrypted"), cls: "link-tls",
      title: t("transportEncryptedTitle", { fingerprint: tr.spki || t("transportTofu") }),
    };
  }
  if (tr.policy === "off") return { text: t("transportPlaintext"), cls: "link-plain", title: t("transportOffTitle") };
  if (!p.connected) return { text: t("transportWaiting"), cls: "", title: t("transportWaitingTitle") };
  if (tr.policy === "require") {
    return { text: t("transportFailed"), cls: "link-failed", title: t("transportFailedTitle") };
  }
  return {
    text: t("transportPlaintext"), cls: "link-plain",
    title: t("transportPlainTitle", { fingerprint: tr.spki || t("transportUntracked") }),
  };
}

function renderConnection() {
  const p = model.playback;
  const id = model.identity;
  const node = $("connection");
  node.className = "status-pill";
  let label = t("connecting");
  let cls = "";
  let short = t("connecting");
  if (model.stateError) {
    cls = "offline"; label = t("localApiError"); short = t("localApiErrorShort");
  } else if (p.connected) {
    cls = "online"; label = t("zatConnected"); short = t("connectedShort");
  } else if (id.registered === false) {
    cls = "offline"; label = t("waitingRegistration"); short = t("waitingRegistrationShort");
  } else if (id.server_reachable === false) {
    cls = "offline"; label = t("serverOffline"); short = t("offline");
  }
  if (cls) node.classList.add(cls);
  node.querySelector("span").textContent = label;
  const chip = $("link-chip");
  chip.className = "link-chip" + (cls ? " " + cls : "");
  $("link-chip-text").textContent = short;
  $("terminal-name").textContent = id.alias || t("androidTerminal");
  $("server-state").textContent = model.stateError ? t("localApiErrorShort") : id.server_reachable ? t("connectedShort") : t("offline");
  $("server-state").title = model.stateError;
  const link = transportLabel(p);
  const linkView = $("transport-state");
  linkView.textContent = link.text;
  linkView.className = link.cls;
  linkView.title = link.title;
}

function renderPlayback() {
  const p = model.playback;
  const current = currentTrackInfo();
  const connected = !!p.connected;
  const playing = connected && p.state === "playing";
  const paused = connected && p.state === "paused";
  const active = playing || paused;
  const hasTrack = !!(current.id || current.title);
  const total = Math.max(0, current.duration);
  const rate = Number(p.rate) || 0;
  const outputRate = Number(p.output_rate) || rate;
  const elapsed = Math.min(total || Number.MAX_SAFE_INTEGER, rate ? (Number(p.pts) || 0) / rate * 1000 : 0);
  syncLyricClock(elapsed, playing);
  updateLyricHighlight(false);
  scheduleLyrics();

  renderConnection();
  $("playback-state").textContent = playbackLabel(p.state);
  $("title").textContent = hasTrack ? (current.title || t("untitledTrack")) : t("waitingServerPush");
  $("artist").textContent = hasTrack ? (current.artist || t("unknownArtist")) : t("selectTrackHint");
  $("album").textContent = hasTrack ? (current.album || "") : "";
  $("format").textContent = hasTrack ? `${formatSourceSpec(current, p)}\n${formatOutputSpec(p)}` : "";
  $("badges").replaceChildren();
  // A converted stream was rewritten before it got here, so the terminal's own clean
  // hand-off is not a bit-perfect play; the server withholds the claim, and this reads it
  // the same way against an older server that still sends both flags.
  if (p.bit_perfect && !p.converted) addBadge($("badges"), "BIT PERFECT", "green", bitPerfectTip(p));
  if (p.mqa) addBadge($("badges"), "MQA", "gold");
  if (p.dop) addBadge($("badges"), p.dsd_rate ? `DoP · ${dsdRateLabel(p.dsd_rate)}` : "DoP", "gold");
  if (p.converted) addBadge($("badges"), p.dsd_rate ? "DSD→PCM" : t("badgeConverted"), "cyan", t(p.dsd_rate ? "sigDsdPcm" : "sigFormatPcm"));
  if (!p.dop && !p.bit_perfect && current.rate > 0 && outputRate > 0 && current.rate !== outputRate) addBadge($("badges"), "SRC", "cyan");
  if (p.detail) addBadge($("badges"), p.detail, "cyan");

  const seek = $("seek");
  seek.max = String(Math.round(total));
  seek.disabled = model.controlBusy || !(connected && active && rate > 0 && total > 0);
  if (!model.seeking) {
    seek.value = String(Math.round(elapsed));
    $("elapsed").textContent = formatTime(elapsed);
  }
  $("duration").textContent = formatTime(total);

  const play = $("play-pause");
  play.disabled = model.controlBusy || !active;
  $("play-icon").setAttribute("href", playing ? "#i-pause" : "#i-play");
  $("play-label").textContent = playing ? t("pause") : t("resume");
  play.setAttribute("aria-label", playing ? t("pause") : t("resume"));
  play.title = playing ? t("pause") : t("resume");

  const q = model.queue;
  const tracks = q && Array.isArray(q.tracks) ? q.tracks : [];
  const pos = q ? Math.max(0, Number(q.position) || 0) : 0;
  const mode = q && q.mode;
  $("prev").disabled = model.controlBusy || !connected || !tracks.length;
  $("next").disabled = model.controlBusy || !connected || !tracks.length || (mode === "sequence" && pos >= tracks.length - 1);
  $("stop").disabled = model.controlBusy || !connected || (!hasTrack && !p.session_id);
  $("prev").title = pos > 0 && tracks[pos - 1] ? t("prevTrackWithTitle", { title: tracks[pos - 1].title || tracks[pos - 1].track_id }) : t("replayCurrent");
  $("next").title = pos < tracks.length - 1 && tracks[pos + 1] ? t("nextTrackWithTitle", { title: tracks[pos + 1].title || tracks[pos + 1].track_id }) : t("nextTrack");

  const volume = $("volume");
  const strictPath = !!(p.mqa || p.dop);
  // Same semantics as the web console: the slider never locks. A strict path
  // routes the position to the DAC's master volume when it owns one, and pins
  // the gain at unity when it does not — the hint says which.
  volume.disabled = !connected;
  volume.title = strictPath
    ? (p.hw_volume ? t("volumeHwOwner", { volume: p.volume != null ? p.volume : 100 }) : t("volumePinned"))
    : "";
  if (!model.volumeBusy) {
    volume.value = String(p.volume != null ? p.volume : 100);
    $("volume-value").textContent = `${p.volume != null ? p.volume : 100}%`;
  }
  $("output").textContent = p.alsa_device && p.alsa_device.startsWith("usb:")
    ? t("usbExclusive", { device: p.alsa_device.slice(4) })
    : p.alsa_device && p.alsa_device !== "default" ? t("aaudioDevice", { device: p.alsa_device }) : t("aaudioDefaultOutput");
  $("buffer").textContent = `${p.buffer_ms || 0} ms`;
  $("queue-position").textContent = tracks.length ? `${pos + 1} / ${tracks.length}` : "—";
  renderArtwork();
}

function makeQueueThumb(track) {
  const node = document.createElement("span");
  node.className = "queue-art";
  const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  icon.setAttribute("class", "icon");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", "#i-disc");
  icon.appendChild(use);
  node.appendChild(icon);
  const src = coverURL(model.identity.server_url, track.cover_hash, 96);
  if (src) {
    const image = document.createElement("img");
    image.alt = "";
    image.loading = "lazy";
    image.referrerPolicy = "no-referrer";
    image.onerror = () => { image.remove(); };
    image.src = src;
    node.appendChild(image);
  }
  return node;
}

function renderQueue() {
  const q = model.queue;
  const tracks = q && Array.isArray(q.tracks) ? q.tracks : [];
  const pos = q ? Math.max(0, Number(q.position) || 0) : 0;
  const shuffled = !!q && q.mode === "shuffle";
  const signature = JSON.stringify([q && q.updated_at, pos, q && q.mode, tracks.map(t => [t.track_id, t.title, t.cover_hash, t.missing])]);
  const list = $("queue-list");
  if (signature !== model.queueSignature) {
    model.queueSignature = signature;
    list.replaceChildren();
    tracks.forEach((track, index) => {
      const row = document.createElement("button");
      row.type = "button";
      row.className = `queue-row${index === pos ? " current" : ""}${shuffled ? " shuffled" : ""}`;
      row.disabled = !!track.missing || !model.playback.connected || model.controlBusy;
      row.setAttribute("aria-label", t("queueRowAria", { index: index + 1, title: track.title || track.track_id }));
      row.appendChild(makeQueueThumb(track));
      const number = document.createElement("span");
      number.className = "queue-index";
      number.textContent = String(index + 1);
      row.appendChild(number);
      const info = document.createElement("span");
      info.className = "queue-info";
      const title = document.createElement("span");
      title.className = "queue-title";
      title.textContent = track.title || track.track_id;
      const sub = document.createElement("span");
      sub.className = "queue-sub";
      const subParts = [track.artist, track.album].filter(Boolean);
      if (shuffled) subParts.push(t("shufflePlaying"));
      sub.textContent = subParts.join(" · ") || (track.missing ? t("trackMissing") : "—");
      info.append(title, sub);
      row.appendChild(info);
      const duration = document.createElement("span");
      duration.className = "queue-duration";
      duration.textContent = track.duration_ms ? formatTime(track.duration_ms) : "—";
      row.appendChild(duration);
      row.addEventListener("click", () => jumpTo(index));
      list.appendChild(row);
    });
  } else {
    Array.from(list.children).forEach((row, index) => { row.disabled = !!tracks[index].missing || !model.playback.connected || model.controlBusy; });
  }

  $("queue-count").textContent = q ? String(tracks.length) : "—";
  const empty = $("queue-empty");
  empty.hidden = tracks.length > 0;
  if (!tracks.length) {
    empty.querySelector("strong").textContent = model.queueError ? t("queueLoadFailed") : t("queueEmpty");
    empty.querySelector("span").textContent = model.queueError || t("queueEmptyDetail");
  }
  document.querySelector(".queue-footer").textContent = tracks.length ? t("queueFooter", { mode: queueModeLabel(q.mode) }) : t("queueStoredServer");
  if (q && pos !== model.lastPosition) {
    model.lastPosition = pos;
    const current = list.children[pos];
    if (current) centerInList(list, current);
  }
}

async function loadState() {
  if (model.stateBusy) return;
  model.stateBusy = true;
  try {
    const state = await api("/api/state");
    model.stateError = "";
    model.identity = state.identity || {};
    model.playback = state.playback || {};
    model.transport = state.transport || null;
    const trackID = currentTrackInfo().id;
    if (trackID !== model.lyricsTrackID) {
      model.lyricsTrackID = trackID;
      model.lyrics = null;
      model.lyricsSignature = "";
      model.lyricsError = "";
      model.lyricIndex = -1;
      model.paneManual = false;
      model.paneAutoPending = true;
      if (trackID) loadLyrics(trackID);
      else { renderLyrics(); autoSelectPane(); }
    }
    renderPlayback();
    renderQueue();
  } catch (error) {
    model.stateError = error.message || t("errStateUnavailable");
    renderConnection();
  } finally {
    model.stateBusy = false;
  }
}

async function loadQueue() {
  if (model.queueBusy) return;
  model.queueBusy = true;
  try {
    model.queue = await api("/api/queue");
    model.queueError = "";
  } catch (error) {
    model.queueError = error.message || t("errServerUnavailable");
  } finally {
    model.queueBusy = false;
    renderPlayback();
    renderQueue();
  }
}

async function control(path, message, body = {}) {
  if (model.controlBusy) return;
  model.controlBusy = true;
  renderPlayback();
  renderQueue();
  try {
    await api(path, "POST", body);
    if (message) toast(message);
    await Promise.all([loadState(), loadQueue()]);
  } catch (error) {
    toast(error.message || t("errOperation"), "error");
  } finally {
    model.controlBusy = false;
    renderPlayback();
    renderQueue();
  }
}

async function jumpTo(index) {
  await control("/api/jump", t("toastJump", { index: index + 1 }), { index });
}

function historyTimeLabel(unixSec) {
  const delta = Math.max(0, Math.floor(Date.now() / 1000) - (Number(unixSec) || 0));
  if (delta < 60) return t("historyJustNow");
  if (delta < 3600) return t("historyMinAgo", { mins: Math.floor(delta / 60) });
  if (delta < 86400) return t("historyHourAgo", { hours: Math.floor(delta / 3600) });
  return t("historyDayAgo", { days: Math.floor(delta / 86400) });
}

// renderHistory fills the now-playing panel's recent-5 list. Empty and failed
// reads both get their own visible line; a failure is never shown as "no
// history".
function renderHistory() {
  const list = $("history-list");
  const stateEl = $("history-state");
  const title = $("history-title");
  const hint = $("history-hint");
  if (title) title.textContent = t("historyLabel");
  if (hint) hint.textContent = t("historyHint");
  if (!list || !stateEl) return;
  if (model.historyError) {
    list.replaceChildren();
    stateEl.hidden = false;
    stateEl.textContent = t("historyFailed", { error: model.historyError });
    model.historySignature = "";
    return;
  }
  const items = Array.isArray(model.history) ? model.history.slice(0, 5) : [];
  if (!items.length) {
    list.replaceChildren();
    stateEl.hidden = false;
    stateEl.textContent = t("historyEmpty");
    model.historySignature = "";
    return;
  }
  stateEl.hidden = true;
  const signature = JSON.stringify([
    Math.floor(Date.now() / 60000),
    items.map((h) => [h.id, h.title, h.artist, h.started_at]),
  ]);
  if (signature === model.historySignature) return;
  model.historySignature = signature;
  list.replaceChildren();
  items.forEach((h) => {
    const row = document.createElement("div");
    row.className = "history-row";
    const name = document.createElement("span");
    name.className = "history-name";
    name.textContent = [h.title || h.track_id, h.artist].filter(Boolean).join(" — ");
    const when = document.createElement("span");
    when.className = "history-when";
    when.textContent = historyTimeLabel(h.started_at);
    row.append(name, when);
    list.appendChild(row);
  });
}

async function loadHistory() {
  if (model.historyBusy) return;
  model.historyBusy = true;
  try {
    model.history = await api("/api/history");
    model.historyError = "";
  } catch (error) {
    model.historyError = error.message || t("errServerUnavailable");
  } finally {
    model.historyBusy = false;
    renderHistory();
  }
}

$("play-pause").addEventListener("click", () => {
  const playing = model.playback.state === "playing";
  control("/api/pause", playing ? t("toastPaused") : t("toastResumed"));
});
$("prev").addEventListener("click", () => control("/api/prev", t("toastPrev")));
$("next").addEventListener("click", () => control("/api/next", t("toastNext")));
$("stop").addEventListener("click", () => control("/api/stop", t("toastStopped")));

$("seek").addEventListener("input", () => {
  model.seeking = true;
  $("elapsed").textContent = formatTime(Number($("seek").value));
});
$("seek").addEventListener("change", async () => {
  const rate = Number(model.playback.rate) || 0;
  const pts = rate ? Math.round(Number($("seek").value) * rate / 1000) : 0;
  model.seeking = false;
  try {
    await api("/api/seek", "POST", { pts });
    await loadState();
  } catch (error) {
    toast(error.message || t("errSeek"), "error");
    await loadState();
  }
});

$("volume").addEventListener("input", () => {
  model.volumeBusy = true;
  $("volume-value").textContent = `${$("volume").value}%`;
});
$("volume").addEventListener("change", async () => {
  const value = Number($("volume").value);
  try {
    await api("/api/volume", "POST", { volume: value });
  } catch (error) {
    toast(error.message || t("errVolume"), "error");
  } finally {
    model.volumeBusy = false;
    await loadState();
  }
});

function setPane(name) {
  const lyrics = name !== "queue";
  $("lyrics-pane").hidden = !lyrics;
  $("queue-pane").hidden = lyrics;
  $("tab-lyrics").classList.toggle("active", lyrics);
  $("tab-queue").classList.toggle("active", !lyrics);
  $("tab-lyrics").setAttribute("aria-selected", String(lyrics));
  $("tab-queue").setAttribute("aria-selected", String(!lyrics));
  try { localStorage.setItem("zat-pane", lyrics ? "lyrics" : "queue"); } catch (_) {}
  if (lyrics) updateLyricHighlight(true);
}

// hasLyrics reports whether the current track has displayable lyric lines.
function hasLyrics() {
  const l = model.lyrics;
  return !!(l && l.source !== "none" && Array.isArray(l.lines) && l.lines.length);
}

// autoSelectPane shows lyrics when the track has them, otherwise the playlist.
// It runs on track change / lyrics arrival and yields to a manual tab pick until
// the next track change.
function autoSelectPane() {
  if (model.paneManual || !model.paneAutoPending) return;
  model.paneAutoPending = false;
  setPane(hasLyrics() ? "lyrics" : "queue");
}

$("tab-lyrics").addEventListener("click", () => { model.paneManual = true; setPane("lyrics"); });
$("tab-queue").addEventListener("click", () => { model.paneManual = true; setPane("queue"); });
let savedPane = "lyrics";
try { savedPane = localStorage.getItem("zat-pane") === "queue" ? "queue" : "lyrics"; } catch (_) {}
setPane(savedPane);

// Draggable divider between the player and the side pane (landscape). The split
// ratio is persisted so the preferred width survives reloads.
function applySideRatio(r) {
  model.sideRatio = Math.max(0.3, Math.min(0.75, r));
  const con = document.querySelector(".console");
  const side = model.sideRatio;
  con.style.gridTemplateColumns = `minmax(0, ${(1 - side).toFixed(3)}fr) 14px minmax(0, ${side.toFixed(3)}fr)`;
}
try {
  const saved = parseFloat(localStorage.getItem("zat-side-ratio"));
  if (saved >= 0.3 && saved <= 0.75) model.sideRatio = saved;
} catch (_) {}
applySideRatio(model.sideRatio);
(function initResizer() {
  const handle = $("pane-resizer");
  const consoleEl = document.querySelector(".console");
  if (!handle || !consoleEl) return;
  let dragging = false;
  const move = (clientX) => {
    const rect = consoleEl.getBoundingClientRect();
    if (rect.width <= 0) return;
    applySideRatio(1 - (clientX - rect.left) / rect.width);
  };
  handle.addEventListener("pointerdown", (e) => {
    dragging = true;
    handle.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  handle.addEventListener("pointermove", (e) => { if (dragging) move(e.clientX); });
  const end = (e) => {
    if (!dragging) return;
    dragging = false;
    try { localStorage.setItem("zat-side-ratio", model.sideRatio.toFixed(3)); } catch (_) {}
  };
  handle.addEventListener("pointerup", end);
  handle.addEventListener("pointercancel", end);
})();

applyI18n();
renderPlayback();
renderQueue();
renderLyrics();
renderHistory();
Promise.all([loadState(), loadQueue()]);
loadHistory();
setInterval(loadState, 1000);
setInterval(loadQueue, 3000);
setInterval(loadHistory, 15000);
document.addEventListener("visibilitychange", () => {
  loadState();
  loadQueue();
  scheduleLyrics();
});
let lyricResizeFrame = 0;
window.addEventListener("resize", () => {
  cancelAnimationFrame(lyricResizeFrame);
  lyricResizeFrame = requestAnimationFrame(() => updateLyricHighlight(true));
});
