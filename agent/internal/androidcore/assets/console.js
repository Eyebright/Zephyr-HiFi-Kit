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

// P2-4: vocabulary for the recent-history panel. The console chrome is zh-CN,
// so only the strings this feature adds go through t(); the language set and
// placeholder style mirror the Linux console's UI_STRINGS tables.
const CONSOLE_LANG = (() => {
  const l = String((typeof navigator !== "undefined" && navigator.language) || "").toLowerCase();
  if (l.startsWith("zh")) return /tw|hk|hant/.test(l) ? "zh-TW" : "zh-CN";
  return l.startsWith("en") ? "en" : "zh-CN";
})();
const STRINGS = {
  "zh-CN": {
    historyLabel: "最近播放", historyHint: "最近 5 条播放记录",
    historyEmpty: "暂无播放历史。", historyFailed: "获取播放历史失败：{error}",
    historyJustNow: "刚刚", historyMinAgo: "{mins} 分钟前", historyHourAgo: "{hours} 小时前", historyDayAgo: "{days} 天前",
  },
  "zh-TW": {
    historyLabel: "最近播放", historyHint: "最近 5 條播放記錄",
    historyEmpty: "暫無播放歷史。", historyFailed: "取得播放歷史失敗：{error}",
    historyJustNow: "剛剛", historyMinAgo: "{mins} 分鐘前", historyHourAgo: "{hours} 小時前", historyDayAgo: "{days} 天前",
  },
  en: {
    historyLabel: "Recently played", historyHint: "Latest 5 finished tracks",
    historyEmpty: "No play history yet.", historyFailed: "Failed to load play history: {error}",
    historyJustNow: "just now", historyMinAgo: "{mins} min ago", historyHourAgo: "{hours} h ago", historyDayAgo: "{days} d ago",
  },
};
function t(key, vars) {
  const table = STRINGS[CONSOLE_LANG] || STRINGS["zh-CN"];
  let s = table[key] != null ? table[key] : STRINGS["zh-CN"][key];
  if (s == null) return key;
  Object.keys(vars || {}).forEach((k) => { s = s.replace("{" + k + "}", vars[k]); });
  return s;
}

function formatTime(ms) {
  const total = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return h ? `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}` : `${m}:${String(s).padStart(2, "0")}`;
}

function playbackLabel(state) {
  return ({ playing: "正在播放", paused: "已暂停", ready: "准备就绪", idle: "等待播放", stopped: "已停止", error: "播放异常" })[state] || "等待播放";
}

function queueModeLabel(mode) {
  return ({ sequence: "顺序播放", loop_all: "循环全部", loop_one: "单曲循环", shuffle: "随机播放" })[mode] || "顺序播放";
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
    if (error.name === "AbortError") throw new Error("本地接口请求超时");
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

function addBadge(parent, text, kind) {
  const node = document.createElement("span");
  node.className = `badge ${kind || ""}`;
  node.textContent = text;
  parent.appendChild(node);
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
  const parts = ["实际输出", formatAudioRate(Number(p.output_rate) || Number(p.rate))];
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
    status.textContent = "等待播放";
    title.textContent = "暂无歌词";
    detail.textContent = "播放曲目后，这里会显示服务端缓存的内嵌歌词或同名 LRC 歌词";
    footer.textContent = "歌词由服务端统一缓存 · 随播放进度同步";
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (model.lyricsError) {
    status.textContent = "读取失败";
    title.textContent = "无法读取歌词";
    detail.textContent = model.lyricsError;
    footer.textContent = "歌词读取失败不影响音频播放";
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (model.lyricsBusy && !lyrics) {
    status.textContent = "读取中";
    title.textContent = "正在读取歌词";
    detail.textContent = "服务端正在提取内嵌歌词、同名歌词文件，或查询在线歌词库";
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  if (!lyrics || lyrics.source === "none" || lyrics.source === "pending" || !Array.isArray(lyrics.lines) || !lyrics.lines.length) {
    // A pending row means the server could not ask the online library yet (rate limit or
    // outage), which is not the same statement as "this song has no lyrics".
    const pending = lyrics && lyrics.source === "pending";
    status.textContent = pending ? "歌词待补" : "暂无歌词";
    title.textContent = pending ? "歌词待补" : "暂无歌词";
    detail.textContent = pending ? "在线歌词库暂未回答，服务端会自动重试；也可在音频中内嵌歌词或放置同名歌词文件" : "可在音频中内嵌歌词，或放置同名 .lrc / .ttml / .elrc 文件后重新播放";
    footer.textContent = "歌词由服务端统一缓存";
    list.replaceChildren();
    empty.hidden = false;
    return;
  }
  empty.hidden = true;
  status.textContent = lyrics.synced ? "LRC 同步" : "纯文本";
  footer.textContent = lyrics.source === "embedded" ? "内嵌歌词 · 服务端缓存" : lyrics.source === "sidecar" ? "同名歌词文件 · 服务端缓存" : lyrics.source === "lrclib" ? "LRCLIB 在线歌词 · 服务端缓存" : "服务端缓存歌词";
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
    if (model.lyricsTrackID === trackID) model.lyricsError = error.message || "服务端暂时不可用";
  } finally {
    model.lyricsBusy = false;
    if (model.lyricsTrackID === trackID) { renderLyrics(); autoSelectPane(); }
    else if (model.lyricsTrackID) loadLyrics(model.lyricsTrackID);
  }
}

/* The audio link is what the core resolved, not what the shell asked for: "auto" over
   a plaintext socket is the designed fallback when the source refuses a handshake, so
   it reads as 明文 rather than as a fault, and only a required handshake that never
   completed is an error. */
function transportLabel(p) {
  const tr = model.transport;
  if (!tr || !tr.policy) return { text: "检查中", cls: "", title: "尚未取到终端的传输状态。" };
  if (tr.encrypted) {
    return {
      text: "已加密", cls: "link-tls",
      title: "音频以 TLS 传输。校验的服务端公钥指纹：" + (tr.spki || "首次握手记下（TOFU）"),
    };
  }
  if (tr.policy === "off") return { text: "明文", cls: "link-plain", title: "终端已关闭 ZAT 传输加密。" };
  if (!p.connected) return { text: "待连接", cls: "", title: "还没有到服务端的 ZAT 会话。" };
  if (tr.policy === "require") {
    return { text: "加密失败", cls: "link-failed", title: "服务端要求 TLS，但握手未完成；音频不会退回明文。" };
  }
  return {
    text: "明文", cls: "link-plain",
    title: "服务端不接受 TLS 握手，音频以明文继续播放。指纹：" + (tr.spki || "尚未记录"),
  };
}

function renderConnection() {
  const p = model.playback;
  const id = model.identity;
  const node = $("connection");
  node.className = "status-pill";
  let label = "连接中";
  let cls = "";
  let short = "连接中";
  if (model.stateError) {
    cls = "offline"; label = "本地接口异常"; short = "接口异常";
  } else if (p.connected) {
    cls = "online"; label = "ZAT 已连接"; short = "已连接";
  } else if (id.registered === false) {
    cls = "offline"; label = "等待注册"; short = "待注册";
  } else if (id.server_reachable === false) {
    cls = "offline"; label = "服务端离线"; short = "离线";
  }
  if (cls) node.classList.add(cls);
  node.querySelector("span").textContent = label;
  const chip = $("link-chip");
  chip.className = "link-chip" + (cls ? " " + cls : "");
  $("link-chip-text").textContent = short;
  $("terminal-name").textContent = id.alias || "Android 终端";
  $("server-state").textContent = model.stateError ? "接口异常" : id.server_reachable ? "已连接" : "离线";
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
  $("title").textContent = hasTrack ? (current.title || "未命名曲目") : "等待服务端推送音乐";
  $("artist").textContent = hasTrack ? (current.artist || "未知艺术家") : "从服务端播放列表选择一首曲目";
  $("album").textContent = hasTrack ? (current.album || "") : "";
  $("format").textContent = hasTrack ? `${formatSourceSpec(current, p)}\n${formatOutputSpec(p)}` : "";
  $("badges").replaceChildren();
  if (p.bit_perfect) addBadge($("badges"), "BIT PERFECT", "green");
  if (p.mqa) addBadge($("badges"), "MQA", "gold");
  if (p.dop) addBadge($("badges"), p.dsd_rate ? `DoP · ${dsdRateLabel(p.dsd_rate)}` : "DoP", "gold");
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
  $("play-label").textContent = playing ? "暂停" : "继续";
  play.setAttribute("aria-label", playing ? "暂停" : "继续");
  play.title = playing ? "暂停" : "继续";

  const q = model.queue;
  const tracks = q && Array.isArray(q.tracks) ? q.tracks : [];
  const pos = q ? Math.max(0, Number(q.position) || 0) : 0;
  const mode = q && q.mode;
  $("prev").disabled = model.controlBusy || !connected || !tracks.length;
  $("next").disabled = model.controlBusy || !connected || !tracks.length || (mode === "sequence" && pos >= tracks.length - 1);
  $("stop").disabled = model.controlBusy || !connected || (!hasTrack && !p.session_id);
  $("prev").title = pos > 0 && tracks[pos - 1] ? `上一首：${tracks[pos - 1].title || tracks[pos - 1].track_id}` : "重新播放当前曲目";
  $("next").title = pos < tracks.length - 1 && tracks[pos + 1] ? `下一首：${tracks[pos + 1].title || tracks[pos + 1].track_id}` : "下一首";

  const volume = $("volume");
  volume.disabled = !connected || !!(p.mqa || p.dop);
  if (!model.volumeBusy) {
    volume.value = String(p.volume != null ? p.volume : 100);
    $("volume-value").textContent = `${p.volume != null ? p.volume : 100}%`;
  }
  $("output").textContent = p.alsa_device && p.alsa_device.startsWith("usb:")
    ? `USB 独占 · ${p.alsa_device.slice(4)}`
    : p.alsa_device && p.alsa_device !== "default" ? `AAudio · ${p.alsa_device}` : "AAudio 默认输出";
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
      row.setAttribute("aria-label", `播放第 ${index + 1} 首：${track.title || track.track_id}`);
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
      if (shuffled) subParts.push("随机播放中");
      sub.textContent = subParts.join(" · ") || (track.missing ? "曲目已丢失" : "—");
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
    empty.querySelector("strong").textContent = model.queueError ? "无法读取播放列表" : "播放列表为空";
    empty.querySelector("span").textContent = model.queueError || "在服务端控制台选择音乐后，这里会同步显示";
  }
  document.querySelector(".queue-footer").textContent = tracks.length ? `${queueModeLabel(q.mode)} · 播放列表保存在服务端 · 点击曲目可直接播放` : "播放列表保存在服务端";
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
    model.stateError = error.message || "本地状态接口不可用";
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
    model.queueError = error.message || "服务端暂时不可用";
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
    toast(error.message || "操作失败", "error");
  } finally {
    model.controlBusy = false;
    renderPlayback();
    renderQueue();
  }
}

async function jumpTo(index) {
  await control("/api/jump", `开始播放第 ${index + 1} 首`, { index });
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
    model.historyError = error.message || "服务端暂时不可用";
  } finally {
    model.historyBusy = false;
    renderHistory();
  }
}

$("play-pause").addEventListener("click", () => {
  const playing = model.playback.state === "playing";
  control("/api/pause", playing ? "已暂停" : "继续播放");
});
$("prev").addEventListener("click", () => control("/api/prev", "已切换到上一首"));
$("next").addEventListener("click", () => control("/api/next", "已切换到下一首"));
$("stop").addEventListener("click", () => control("/api/stop", "播放已停止"));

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
    toast(error.message || "定位失败", "error");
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
    toast(error.message || "音量设置失败", "error");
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
