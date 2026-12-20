"use strict";

const $ = (id) => document.getElementById(id);
let catalog = [];
let services = [];
let nodeSecret = "";
let lastIdentity = null;
let gateBlockMsg = "";
let lastPlayback = null;
let lastQueue = null;
let lastHistory = null;
let historyError = "";
let historyLoading = false;
let npHistorySig = "";
let npDevices = [];
let npSeeking = false;
let npVoluming = false;
let npDevSig = "";
let npQueueSig = "";
let npCoverSrc = "";
let npActionBusy = false;
let componentActionBusy = false;
let statusLoading = false;
let playbackLoading = false;
let queueLoading = false;
let sleepLoading = false;
let lastSleep = null;

// Console i18n for the features added in this batch (T15 sleep timer + queue
// jump), matching the server console language set zh-CN / zh-TW / en.
const UI_STRINGS = {
  "zh-CN": {
    modeSequence: "顺序播放", modeLoopAll: "列表循环", modeLoopOne: "单曲循环", modeShuffle: "随机播放",
    sleepLabel: "定时睡眠", sleepSet: "设置", sleepCancel: "取消",
    sleepOff: "未设置睡眠定时", sleepAt: "{time} 后停止播放", sleepLeft: "剩 {mins} 分钟",
    sleepLocal: "本地", sleepServer: "服务端",
    sleepHint: "本地设置即覆盖服务端定时；服务端不可达时，本地睡眠仍然生效。",
    jump: "播放", jumpTitle: "从该曲目开始播放", jumped: "已跳转到所选曲目",
    sleepArmed: "睡眠定时已设置（{mins} 分钟）", sleepCancelled: "睡眠定时已取消",
    historyLabel: "最近播放", historyHint: "最近 5 条播放记录",
    historyEmpty: "暂无播放历史。", historyFailed: "获取播放历史失败：{error}",
    historyJustNow: "刚刚", historyMinAgo: "{mins} 分钟前", historyHourAgo: "{hours} 小时前", historyDayAgo: "{days} 天前",
  },
  "zh-TW": {
    modeSequence: "順序播放", modeLoopAll: "清單循環", modeLoopOne: "單曲循環", modeShuffle: "隨機播放",
    sleepLabel: "定時睡眠", sleepSet: "設定", sleepCancel: "取消",
    sleepOff: "未設定睡眠定時", sleepAt: "{time} 後停止播放", sleepLeft: "剩 {mins} 分鐘",
    sleepLocal: "本機", sleepServer: "伺服器",
    sleepHint: "本機設定即覆蓋伺服器定時；伺服器不可達時，本機睡眠仍然生效。",
    jump: "播放", jumpTitle: "從該曲目開始播放", jumped: "已跳轉至所選曲目",
    sleepArmed: "睡眠定時已設定（{mins} 分鐘）", sleepCancelled: "睡眠定時已取消",
    historyLabel: "最近播放", historyHint: "最近 5 條播放記錄",
    historyEmpty: "暫無播放歷史。", historyFailed: "取得播放歷史失敗：{error}",
    historyJustNow: "剛剛", historyMinAgo: "{mins} 分鐘前", historyHourAgo: "{hours} 小時前", historyDayAgo: "{days} 天前",
  },
  en: {
    modeSequence: "Sequential", modeLoopAll: "Repeat all", modeLoopOne: "Repeat one", modeShuffle: "Shuffle",
    sleepLabel: "Sleep timer", sleepSet: "Set", sleepCancel: "Cancel",
    sleepOff: "No sleep timer", sleepAt: "stops at {time}", sleepLeft: "{mins} min left",
    sleepLocal: "local", sleepServer: "server",
    sleepHint: "A local timer overrides the server's; the local sleep still fires when the server is unreachable.",
    jump: "Play", jumpTitle: "Start the queue from this track", jumped: "Jumped to the selected track",
    sleepArmed: "Sleep timer armed ({mins} min)", sleepCancelled: "Sleep timer cancelled",
    historyLabel: "Recently played", historyHint: "Latest 5 finished tracks",
    historyEmpty: "No play history yet.", historyFailed: "Failed to load play history: {error}",
    historyJustNow: "just now", historyMinAgo: "{mins} min ago", historyHourAgo: "{hours} h ago", historyDayAgo: "{days} d ago",
  },
};
const UI_LANG = (() => {
  const l = String((typeof navigator !== "undefined" && navigator.language) || "").toLowerCase();
  if (l.startsWith("zh")) return /tw|hk|hant/.test(l) ? "zh-TW" : "zh-CN";
  return l.startsWith("en") ? "en" : "zh-CN";
})();
function t(key, vars) {
  const table = UI_STRINGS[UI_LANG] || UI_STRINGS["zh-CN"];
  let s = table[key] != null ? table[key] : UI_STRINGS["zh-CN"][key];
  if (s == null) return key;
  Object.keys(vars || {}).forEach((k) => { s = s.replace("{" + k + "}", vars[k]); });
  return s;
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

function playbackBlocked() {
  return !!(lastIdentity && lastIdentity.allow_local === false);
}

function renderBanner() {
  const b = $("banner");
  const id = lastIdentity || {};
  let msg = gateBlockMsg;
  if (!msg) {
    if (id.allow_local === false) {
      msg = "本地控制已禁用（ALLOW_LOCAL=false）。请通过服务端控制台操作。";
    } else if (id.playing && id.play_protect) {
      msg = "播放保护已启用：终端正在播放，安装/升级/电源等操作已被拦截。请先在「正在播放」中停止。";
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
}

function toast(msg, kind = "") {
  const t = $("toast");
  t.textContent = msg;
  t.className = "toast " + kind;
  t.hidden = false;
  clearTimeout(t._timer);
  t._timer = setTimeout(() => (t.hidden = true), 3500);
}

function fmtUptime(sec) {
  sec = Math.floor(sec || 0);
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  return (d ? d + "天 " : "") + h + "时 " + m + "分";
}

function setBar(id, pct, hot) {
  const el = $(id);
  el.style.width = Math.max(0, Math.min(100, pct)) + "%";
  el.className = pct >= (hot || 90) ? "hot" : "";
}

function renderIdentity(id) {
  lastIdentity = id;
  $("alias").textContent = id.alias || "终端";
  $("arch").textContent = id.arch || "";
  $("agentver").textContent = "Agent " + (id.agent_version || "");
  const sl = $("serverlink");
  sl.textContent = id.server_reachable ? "服务端已连接" : "服务端离线";
  sl.className = "pill " + (id.server_reachable ? "ok" : "bad");
  const sy = $("syslink");
  sy.textContent = id.system_available ? "系统控制就绪" : "系统控制不可用";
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
  if (!s.installed) return "未安装";
  if (s.active_state === "failed") return "异常";
  return s.running ? "运行中" : "已停用";
}

function renderServices(list) {
  const wrap = $("component-list");
  const blocked = mutationBlocked() || componentActionBusy;
  wrap.innerHTML = "";
  const installed = list.filter((s) => s.installed).length;
  const running = list.filter((s) => s.running).length;
  $("component-summary").textContent = `${installed} 个已安装 · ${running} 个运行中 · ${list.length} 个组件`;
  if (!list.length) {
    wrap.innerHTML = '<div class="empty-state">未获取到组件状态。</div>';
    return;
  }
  list.forEach((s) => {
    const card = document.createElement("div");
    card.className = "component-row";
    card.setAttribute("role", "listitem");
    const dotClass = !s.installed ? "" : s.running ? "on" : s.active_state === "failed" ? "failed" : "off";
    const proto = s.protocol ? `<span class="badge">${esc(s.protocol.toUpperCase())}</span>` : "";
    const sysBadge = s.source === "system" ? '<span class="badge sys">系统已有</span>' : "";
    const helperBadge = s.category === "dependency" ? '<span class="badge muted">依赖组件</span>' : "";
    const stateClass = !s.installed ? "" : s.running ? "good" : s.active_state === "failed" ? "bad" : "warn";
    const enabledText = s.enabled ? "已启用" : "未启用";
    const enabledClass = s.enabled ? "good" : "";
    const sourceText = s.source === "system" ? "系统已有" : s.source === "server" ? "服务端管理" : "–";
    const helpers = (s.helpers || []).length ? `<span>依赖 <b>${esc(s.helpers.join(", "))}</b></span>` : "";
    const proc = s.process
      ? `<span>进程 <b>${esc(s.process)}${(s.pids || []).length ? " · PID " + esc(s.pids.join(", ")) : ""}</b></span>`
      : "";
    const version = s.version ? `<span>版本 <b>${esc(s.version)}</b></span>` : "";
    let actions;
    if (!s.installed) {
      actions = '<button class="btn primary" data-act="install">安装</button>';
    } else {
      const toggle = s.running
        ? '<button class="btn warn" data-act="disable">停用</button>'
        : `<button class="btn good" data-act="enable"${s.unit ? "" : ' disabled title="缺少 systemd 服务单元，无法启动"'}>启用</button>`;
      actions = s.source === "system" ? toggle : `${toggle}
        <button class="btn" data-act="config">配置</button>
        <button class="btn danger" data-act="uninstall">卸载</button>`;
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
        <span>运行状态<b class="${stateClass}">${statusText(s)}</b></span>
        <span>开机启用<b class="${enabledClass}">${enabledText}</b></span>
        <span>服务单元<b title="${esc(s.unit || "")}">${esc(s.unit || "–")}</b></span>
        <span>来源<b>${sourceText}</b></span>
      </div>
      <div class="component-actions">${actions}</div>
      <div class="component-meta">${version}${proc}${helpers}${s.occupies_dac ? "<span>占用 DAC</span>" : ""}</div>`;
    card.querySelectorAll("button[data-act]").forEach((b) => {
      if (blocked) {
        b.disabled = true;
        b.title = mutationBlocked() ? "当前策略不允许组件操作" : "组件操作进行中";
      }
      b.addEventListener("click", () => onAction(s, b.dataset.act));
    });
    wrap.appendChild(card);
  });
}

function renderDAC(holders) {
  const list = $("dac-list");
  if (!holders || !holders.length) {
    list.innerHTML = '<div class="empty-state">当前没有进程占用 DAC。</div>';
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

function updateAudioCurrent() {
  const p = lastPlayback || {};
  const preferred = p.device || "default";
  const active = p.alsa_device || preferred;
  let text = active === "default" ? "默认 (default)" : deviceLabel(active);
  if (p.alsa_device && preferred !== "default" && preferred !== active) text += ` · 下次 ${preferred}`;
  $("audio-current").textContent = "当前输出：" + text;
}

function renderPlaybackDevices(p, blocked) {
  const sel = $("np-device");
  const cur = p.device || "default";
  const sig = JSON.stringify(npDevices.map((d) => [d.hw, d.name]));
  if (sig !== npDevSig) {
    npDevSig = sig;
    sel.innerHTML = '<option value="default">默认 (default)</option>' +
      npDevices.map((d) => `<option value="${esc(d.hw)}">${esc(d.name)} · ${esc(d.hw)}</option>`).join("");
  }
  if (cur !== "default" && !Array.from(sel.options).some((o) => o.value === cur)) {
    const o = document.createElement("option");
    o.value = cur;
    o.textContent = cur;
    sel.appendChild(o);
  }
  if (document.activeElement !== sel) sel.value = cur;
  sel.disabled = blocked;
  updateAudioCurrent();
}

function renderDevices(report) {
  report = report || {};
  npDevices = report.devices || [];
  const blocked = playbackBlocked();
  const preferred = (lastPlayback && lastPlayback.device) || "default";
  if (!npDevices.length) {
    $("dev-list").innerHTML = report.available === false
      ? `<div class="empty-state error">ALSA 探测失败：${esc(report.error || "设备目录不可用")}</div>`
      : '<div class="empty-state">未检测到 ALSA 播放设备。</div>';
  } else {
    $("dev-list").innerHTML = npDevices.map((d) => {
      const current = d.hw === preferred;
      return `<div class="device-item${current ? " current" : ""}">
        <div><div class="device-name">${esc(d.name)}</div><div class="device-hw">${esc(d.hw)}</div></div>
        <button class="btn" data-output="${esc(d.hw)}"${blocked || current ? " disabled" : ""}>${current ? "当前输出" : "设为输出"}</button>
      </div>`;
    }).join("");
    $("dev-list").querySelectorAll("button[data-output]").forEach((b) => {
      b.addEventListener("click", () => npPost("device", { device: b.dataset.output }, "输出设备已设置（下次播放生效）"));
    });
  }
  renderPlaybackDevices(lastPlayback || {}, blocked);
}

const COMPAT_LABELS = { pass: "通过", warn: "警告", fail: "不通过" };
function renderCompatibility(report) {
  const checks = (report && report.checks) || [];
  const status = (report && report.status) || "warn";
  const counts = { pass: 0, warn: 0, fail: 0 };
  checks.forEach((c) => { counts[c.status] = (counts[c.status] || 0) + 1; });
  const flavor = report && report.flavor === "audio" ? "音频包" : "管理包";
  const when = report && report.checked_at ? new Date(report.checked_at * 1000).toLocaleString() : "尚未检测";
  $("compat-summary").textContent = `${flavor} · 通过 ${counts.pass} · 警告 ${counts.warn} · 不通过 ${counts.fail} · ${when}`;
  $("compat-status").textContent = COMPAT_LABELS[status] || status;
  $("compat-status").className = "compat-status pill " + (status === "pass" ? "ok" : status === "fail" ? "bad" : "warn");
  $("compat-checks").innerHTML = checks.length ? checks.map((c) => `
    <div class="compat-check ${esc(c.status)}">
      <div class="compat-check-head"><b>${esc(c.name)}</b><span class="compat-flag">${esc(COMPAT_LABELS[c.status] || c.status)}</span></div>
      <div class="compat-values">
        ${c.current ? `<span>当前 <b>${esc(c.current)}</b></span>` : ""}
        ${c.expected ? `<span>要求 <b>${esc(c.expected)}</b></span>` : ""}
      </div>
      ${c.detail ? `<div class="compat-detail">${esc(c.detail)}</div>` : ""}
    </div>`).join("") : '<div class="empty-state">暂无兼容性检测结果。</div>';
}

async function refreshCompatibility() {
  const btn = $("btn-compat-refresh");
  btn.disabled = true;
  $("compat-summary").textContent = "正在重新检测…";
  try {
    renderCompatibility(await api("local/api/compatibility/refresh", "POST"));
    toast("兼容性检测完成", "ok");
  } catch (e) {
    $("compat-summary").textContent = e.message;
    toast(e.message, "err");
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
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
  } finally { $("modal-ok").disabled = false; }
});

function fieldsHTML(svc, withVersion) {
  let html = "";
  if (withVersion) {
    const entry = catalog.find((c) => c.app_id === svc.app_id);
    const versions = (entry && entry.versions) || [];
    const opts = versions.length
      ? versions.map((v) => `<option value="${esc(v)}">${esc(v)}</option>`).join("")
      : '<option value="">最新可用</option>';
    html += `<div class="field"><label>版本</label><select id="f-version">${opts}</select>
      <div class="help">由服务端应用仓库提供</div></div>`;
  }
  (svc.config_fields || []).forEach((f) => {
    const val = (svc.config && svc.config[f.key]) || f.default || "";
    html += `<div class="field"><label>${esc(f.label)}</label>
      <input id="f-${esc(f.key)}" value="${esc(val)}" placeholder="${esc(f.placeholder || "")}">
      ${f.help ? `<div class="help">${esc(f.help)}</div>` : ""}</div>`;
  });
  return html || '<div class="help">该组件无需额外配置。</div>';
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
    const arch = (lastIdentity && lastIdentity.arch) || "本机架构";
    const sub = installed
      ? `已安装 · ${svc.version || "系统自带"} · ${svc.running ? "运行中" : "已停用"} · ${nv} 个可下发版本（${arch}）`
      : `${nv} 个可用版本（${arch}）`;
    const action = installed && svc.source === "system"
      ? '<span class="badge sys">系统已有</span>'
      : `<button class="btn ${installed ? "" : "primary"}" data-pick="${esc(c.app_id)}" data-mode="${installed ? "config" : "install"}">${installed ? "配置" : "安装"}</button>`;
    return `<div class="pick-row"><div><b>${esc(c.name)}</b><div class="sub">${esc(sub)}</div></div>${action}</div>`;
  }).join("");
  openModal("添加 / 配置组件", rows || '<div class="hint">服务端暂无适用于本机架构的可下发制品。</div>', null);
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
      openModal("安装 " + svc.name, fieldsHTML(svc, true), async () => {
        const verEl = $("f-version");
        const version = verEl ? verEl.value : "";
        await api(`local/api/services/${svc.app_id}/install`, "POST", { version, config: collectConfig(svc) });
        gateBlockMsg = "";
        toast(svc.name + " 安装完成", "ok");
        loadStatus();
      });
    } else if (act === "config") {
      openModal("配置 " + svc.name, fieldsHTML(svc, false), async () => {
        await api(`local/api/services/${svc.app_id}/config`, "POST", { config: collectConfig(svc) });
        gateBlockMsg = "";
        toast("配置已应用", "ok");
        loadStatus();
      });
    } else if (act === "uninstall") {
      if (!confirm(`确认卸载 ${svc.name}？`)) return;
      componentActionBusy = true;
      renderServices(services);
      await api(`local/api/services/${svc.app_id}/uninstall`, "POST");
      gateBlockMsg = "";
      toast(svc.name + " 已卸载", "ok");
    } else {
      componentActionBusy = true;
      renderServices(services);
      await api(`local/api/services/${svc.app_id}/${act}`, "POST");
      gateBlockMsg = "";
      toast(svc.name + (act === "enable" ? " 已启用" : " 已停用"), "ok");
    }
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
  } finally {
    if (componentActionBusy) {
      componentActionBusy = false;
      loadStatus();
    }
  }
}

async function power(action) {
  const label = action === "reboot" ? "重启" : "关机";
  if (!confirm(`确认${label}本终端？正在进行的播放会中断。`)) return;
  try {
    await api("local/api/power", "POST", { action });
    gateBlockMsg = "";
    toast(label + "指令已发送", "ok");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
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
    summary.textContent = "操作失败：" + (res.log || "未知错误").split("\n")[0];
  } else {
    const when = data.last_check ? new Date(data.last_check * 1000).toLocaleString() : "";
    summary.innerHTML = `可升级 <b>${pkgs.length}</b> 个软件包` +
      (data.reboot_required ? ' · <b class="warn-text">需要重启</b>' : "") +
      (when ? ` · ${esc(when)}` : "");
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
  $("os-summary").textContent = "正在检查更新…";
  try {
    const res = await api("local/api/os/check", "POST");
    gateBlockMsg = "";
    renderOSResult(res);
    toast(res.status === "ok" ? "检查完成" : "检查失败", res.status === "ok" ? "ok" : "err");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    $("os-summary").textContent = e.message;
    toast(e.message, "err");
  } finally {
    btn.disabled = false;
    if (lastIdentity) applyGates(lastIdentity);
    loadStatus();
  }
}

async function osUpgrade() {
  const checked = Array.from(document.querySelectorAll("#os-packages input[data-pkg]:checked"))
    .map((el) => el.dataset.pkg);
  const scope = checked.length ? `选中的 ${checked.length} 个软件包` : "全部可升级软件包";
  if (!confirm(`确认升级${scope}？升级期间请勿断电。`)) return;
  const btn = $("btn-os-upgrade");
  btn.disabled = true;
  $("os-summary").textContent = "正在升级…";
  try {
    const res = await api("local/api/os/upgrade", "POST", { packages: checked });
    gateBlockMsg = "";
    renderOSResult(res);
    toast(res.status === "ok" ? "升级完成" : "升级失败", res.status === "ok" ? "ok" : "err");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    $("os-summary").textContent = e.message;
    toast(e.message, "err");
  } finally {
    btn.disabled = false;
    if (lastIdentity) applyGates(lastIdentity);
    loadStatus();
  }
}
$("btn-os-check").addEventListener("click", osCheck);
$("btn-os-upgrade").addEventListener("click", osUpgrade);

const NET_LABELS = { dns: "DNS 解析", tcp: "TCP 连接", mdns: "mDNS 发现", ssdp: "SSDP 发现", multicast: "组播加入" };
async function netdiag() {
  const btn = $("btn-netdiag");
  btn.disabled = true;
  $("net-results").innerHTML = '<div class="hint">正在诊断…</div>';
  try {
    const res = await api("local/api/netdiag", "POST");
    gateBlockMsg = "";
    const results = (res.data && res.data.results) || [];
    $("net-results").innerHTML = results.map((p) =>
      `<div class="net-item ${p.ok ? "ok" : "bad"}">` +
      `<span class="net-name">${esc(NET_LABELS[p.name] || p.name)}</span>` +
      `<span class="net-detail">${esc(p.detail)}</span>` +
      `<span class="net-ms">${p.ms}ms</span>` +
      `<span class="net-flag">${p.ok ? "正常" : "失败"}</span></div>`
    ).join("") || '<div class="hint">无诊断结果。</div>';
    toast("诊断完成", "ok");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    $("net-results").innerHTML = `<div class="hint">${esc(e.message)}</div>`;
    toast(e.message, "err");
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
    case "playing": return "播放中";
    case "paused": return "已暂停";
    case "ready": return "就绪";
    case "stopped": return "已停止";
    case "authenticated": return "已连接";
    case "error": return "异常";
    default: return "空闲";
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

function queueThumb(track) {
  const thumb = document.createElement("span");
  thumb.className = "np-queue-cover";
  thumb.textContent = "♫";
  const src = coverURL(lastIdentity && lastIdentity.server_url, track.cover_hash, 96);
  if (src) {
    const image = document.createElement("img");
    image.alt = "";
    image.loading = "lazy";
    image.referrerPolicy = "no-referrer";
    image.onerror = () => image.remove();
    image.src = src;
    thumb.appendChild(image);
  }
  return thumb;
}

function renderPlayback(p) {
  lastPlayback = p;
  const blocked = playbackBlocked();
  $("np-panel").classList.toggle("playing", !!p.playing);

  const conn = $("np-conn");
  conn.textContent = p.connected ? "ZAT 已连接" : "ZAT 未连接";
  conn.className = "pill " + (p.connected ? "ok" : "bad");

  const st = $("np-state");
  st.textContent = npStateLabel(p.state);
  st.className = "np-state " + (p.playing ? "on" : p.state === "paused" ? "pause" : p.state === "error" ? "error" : "");

  $("np-title").textContent = p.title || (p.connected ? "等待播放" : "未连接");
  $("np-artist").textContent = p.artist || "";
  $("np-album").textContent = p.album || "";
  const fmt = [];
  if (p.codec) fmt.push(String(p.codec).toUpperCase());
  if (p.rate) fmt.push((p.rate / 1000).toFixed(1).replace(/\.0$/, "") + " kHz");
  if (p.channels) fmt.push(p.channels === 2 ? "立体声" : p.channels + " 声道");
  $("np-format").textContent = fmt.join(" · ");

  const rate = p.rate || 44100;
  const posMS = p.pts ? (p.pts / rate) * 1000 : 0;
  const durMS = p.duration_ms || 0;
  const seek = $("np-seek");
  if (!npSeeking) {
    seek.max = durMS > 0 ? Math.round(durMS) : Math.max(Math.round(posMS), 1);
    seek.value = Math.min(Math.round(posMS), Number(seek.max));
  }
  seek.disabled = blocked || npActionBusy || !p.connected || durMS <= 0;
  $("np-pos").textContent = fmtTime(posMS);
  $("np-dur").textContent = durMS > 0 ? fmtTime(durMS) : "--:--";

  $("np-buffer").style.width = Math.max(0, Math.min(100, (p.buffer_ms || 0) / 5)) + "%";
  $("np-buffer-ms").textContent = (p.buffer_ms || 0) + " ms";

  const volVal = p.volume == null ? 100 : p.volume;
  const vol = $("np-volume");
  if (!npVoluming) vol.value = volVal;
  vol.disabled = blocked || npActionBusy;
  $("np-volume-val").textContent = volVal + "%";

  const active = p.state === "playing" || p.state === "paused";
  const paused = p.state === "paused";
  const pauseBtn = $("np-pause");
  $("np-pause-icon").innerHTML = paused
    ? '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5l11 7-11 7z"/></svg>'
    : '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14M16 5v14"/></svg>';
  pauseBtn.setAttribute("aria-label", paused ? "继续" : "暂停");
  pauseBtn.title = paused ? "继续" : "暂停";
  pauseBtn.disabled = blocked || npActionBusy || !p.connected || !active;
  $("np-stop").disabled = blocked || npActionBusy || !p.connected || !(active || p.state === "ready");

  renderPlaybackDevices(p, blocked || npActionBusy);
  renderQueue();
  renderArtwork();
}

function renderQueue() {
  const q = lastQueue;
  const tracks = q && Array.isArray(q.tracks) ? q.tracks : [];
  const pos = Math.max(0, Math.min(Number(q && q.position) || 0, Math.max(0, tracks.length - 1)));
  const blocked = playbackBlocked();
  const conn = !!(lastPlayback && lastPlayback.connected);
  const mode = (q && q.mode) || "sequence";
  const wraps = mode === "loop_all" || mode === "shuffle";
  $("np-queue").textContent = tracks.length ? `第 ${pos + 1} / ${tracks.length} 首 · ${queueModeLabel(mode)}` : queueModeLabel(mode);
  renderSleep(lastSleep);
  const prev = $("np-prev"), next = $("np-next");
  prev.disabled = blocked || npActionBusy || !conn || tracks.length === 0 || (!wraps && pos <= 0);
  next.disabled = blocked || npActionBusy || !conn || tracks.length === 0 || (!wraps && pos >= tracks.length - 1);
  prev.title = tracks.length && (pos > 0 || wraps) ? tracks[(pos - 1 + tracks.length) % tracks.length].title || "" : "上一首";
  next.title = tracks.length && (pos < tracks.length - 1 || wraps) ? tracks[(pos + 1) % tracks.length].title || "" : "下一首";

  const signature = JSON.stringify([
    q && q.updated_at, pos, q && q.mode, lastIdentity && lastIdentity.server_url,
    !!(blocked || npActionBusy || !conn),
    tracks.map((t) => [t.track_id, t.title, t.artist, t.album, t.duration_ms, t.cover_hash, t.decodable, t.missing]),
  ]);
  if (signature === npQueueSig) return;
  npQueueSig = signature;
  const list = $("np-queue-list");
  list.replaceChildren();
  if (!tracks.length) {
    list.innerHTML = '<div class="empty-state">播放队列为空。</div>';
    return;
  }
  tracks.forEach((track, index) => {
    const row = document.createElement("div");
    row.className = "np-queue-item" + (index === pos ? " current" : "") + (track.missing ? " missing" : "");
    row.setAttribute("role", "listitem");
    row.title = track.missing ? "曲目已丢失" : !track.decodable && track.decodable !== undefined ? "终端不可解码" : "";
    row.appendChild(queueThumb(track));
    const info = document.createElement("div");
    info.style.minWidth = "0";
    const title = document.createElement("div");
    title.className = "np-queue-title";
    title.textContent = track.title || track.track_id || `第 ${index + 1} 首`;
    const artist = document.createElement("div");
    artist.className = "np-queue-artist";
    artist.textContent = [track.artist, track.album].filter(Boolean).join(" · ") || (track.missing ? "曲目已丢失" : "");
    info.append(title, artist);
    row.appendChild(info);
    const duration = document.createElement("span");
    duration.className = "np-queue-duration";
    duration.textContent = index === pos ? "当前" : track.duration_ms ? fmtTime(track.duration_ms) : "–";
    row.appendChild(duration);
    // T15: jump, the verb the Android console already had. Queue position stays
    // server-owned; the button just asks the server to start this entry.
    const jump = document.createElement("button");
    jump.className = "btn np-queue-jump";
    jump.type = "button";
    jump.textContent = t("jump");
    jump.title = t("jumpTitle");
    jump.disabled = blocked || npActionBusy || !conn || (track.missing ? true : false);
    jump.addEventListener("click", async () => {
      if (await npPost("jump", { index }, t("jumped"))) loadQueue();
    });
    row.appendChild(jump);
    list.appendChild(row);
  });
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

// P2-4: the recent-play history lives server-side like the queue. The local
// /playback/history route proxies it through the agent's server client; a
// failed fetch renders an explicit failure line instead of an empty list.
function relPlayTime(unixSec) {
  const delta = Math.max(0, Math.floor(Date.now() / 1000) - (Number(unixSec) || 0));
  if (delta < 60) return t("historyJustNow");
  if (delta < 3600) return t("historyMinAgo", { mins: Math.floor(delta / 60) });
  if (delta < 86400) return t("historyHourAgo", { hours: Math.floor(delta / 3600) });
  return t("historyDayAgo", { days: Math.floor(delta / 86400) });
}

function renderHistory() {
  const label = $("np-history-title");
  if (label) label.textContent = t("historyLabel");
  const hint = $("np-history-hint");
  if (hint) hint.textContent = t("historyHint");
  const list = $("np-history-list");
  if (!list) return;
  if (historyError) {
    list.innerHTML = '<div class="empty-state">' + esc(t("historyFailed", { error: historyError })) + "</div>";
    npHistorySig = "";
    return;
  }
  const items = Array.isArray(lastHistory) ? lastHistory.slice(0, 5) : [];
  const signature = JSON.stringify([
    Math.floor(Date.now() / 60000),
    items.map((h) => [h.id, h.title, h.artist, h.started_at]),
  ]);
  if (signature === npHistorySig) return;
  npHistorySig = signature;
  list.replaceChildren();
  if (!items.length) {
    list.innerHTML = '<div class="empty-state">' + esc(t("historyEmpty")) + "</div>";
    return;
  }
  items.forEach((h) => {
    const row = document.createElement("div");
    row.className = "np-queue-item np-history-item";
    row.setAttribute("role", "listitem");
    const info = document.createElement("div");
    info.style.minWidth = "0";
    const title = document.createElement("div");
    title.className = "np-queue-title";
    title.textContent = h.title || h.track_id || "";
    const artist = document.createElement("div");
    artist.className = "np-queue-artist";
    artist.textContent = h.artist || "";
    info.append(title, artist);
    row.appendChild(info);
    const when = document.createElement("span");
    when.className = "np-queue-duration np-history-time";
    when.textContent = relPlayTime(h.started_at);
    row.appendChild(when);
    list.appendChild(row);
  });
}

async function loadHistory() {
  if (historyLoading) return;
  historyLoading = true;
  try {
    lastHistory = await api("local/api/playback/history?limit=5");
    historyError = "";
  } catch (e) {
    historyError = e && e.message ? e.message : String(e);
  } finally { historyLoading = false; }
  renderHistory();
}

function renderSleep(s) {
  lastSleep = s || {};
  const blocked = playbackBlocked();
  const label = $("np-sleep-label");
  if (label) label.textContent = t("sleepLabel");
  const set = $("np-sleep-set");
  const cancel = $("np-sleep-cancel");
  const sel = $("np-sleep-min");
  if (set) set.textContent = t("sleepSet");
  if (cancel) cancel.textContent = t("sleepCancel");
  if (sel) sel.disabled = blocked;
  if (set) set.disabled = blocked;
  const stopAt = Number(lastSleep.stop_at) || 0;
  if (cancel) cancel.hidden = !stopAt;
  if (cancel) cancel.disabled = blocked;
  const el = $("np-sleep-state");
  if (el) {
    if (stopAt) {
      const mins = Math.max(1, Math.ceil((stopAt * 1000 - Date.now()) / 60000));
      const when = new Date(stopAt * 1000).toTimeString().slice(0, 5);
      const src = lastSleep.source === "local" ? t("sleepLocal") : t("sleepServer");
      el.textContent = `${t("sleepLeft", { mins })} · ${t("sleepAt", { time: when })} (${src})`;
      el.classList.toggle("warn-text", lastSleep.source === "local");
    } else {
      el.textContent = t("sleepOff");
      el.classList.remove("warn-text");
    }
  }
  const hint = $("np-sleep-hint");
  if (hint) hint.textContent = t("sleepHint");
}

async function loadSleep() {
  if (sleepLoading) return;
  sleepLoading = true;
  try { renderSleep(await api("local/api/playback/sleep")); }
  catch (e) { renderSleep(lastSleep); }
  finally { sleepLoading = false; }
}

async function sleepPost(body, okMsg) {
  try {
    await api("local/api/playback/sleep", "POST", body);
    gateBlockMsg = "";
    if (okMsg) toast(okMsg, "ok");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
  }
  loadSleep();
}

async function loadPlayback() {
  if (playbackLoading) return;
  playbackLoading = true;
  try { renderPlayback(await api("local/api/playback")); }
  catch (e) { /* Keep the last good playback state during transient failures. */ }
  finally { playbackLoading = false; }
}

async function npPost(path, body, okMsg) {
  npActionBusy = true;
  renderPlayback(lastPlayback || {});
  try {
    const r = await api("local/api/playback/" + path, "POST", body);
    gateBlockMsg = "";
    if (okMsg) toast(okMsg, "ok");
    await loadPlayback();
    if (path === "device") loadStatus();
    return r;
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
    await loadPlayback();
    return null;
  } finally {
    npActionBusy = false;
    renderPlayback(lastPlayback || {});
  }
}

$("np-pause").addEventListener("click", async () => {
  const r = await npPost("pause");
  if (r) toast(r.paused ? "已暂停" : "继续播放", "ok");
});
$("np-stop").addEventListener("click", () => npPost("stop", undefined, "已停止"));
$("np-prev").addEventListener("click", async () => { await npPost("prev", undefined, "已切换上一首"); loadQueue(); });
$("np-next").addEventListener("click", async () => { await npPost("next", undefined, "已切换下一首"); loadQueue(); });
$("np-sleep-set").addEventListener("click", () => {
  const mins = parseInt($("np-sleep-min").value, 10) || 30;
  sleepPost({ minutes: mins }, t("sleepArmed", { mins }));
});
$("np-sleep-cancel").addEventListener("click", async () => {
  try {
    await api("local/api/playback/sleep", "DELETE");
    gateBlockMsg = "";
    toast(t("sleepCancelled"), "ok");
  } catch (e) {
    if (e.status === 403) { gateBlockMsg = e.message; renderBanner(); }
    toast(e.message, "err");
  }
  loadSleep();
});

const npSeek = $("np-seek");
npSeek.addEventListener("input", () => {
  npSeeking = true;
  $("np-pos").textContent = fmtTime(parseInt(npSeek.value, 10));
});
npSeek.addEventListener("change", () => {
  npSeeking = false;
  const rate = (lastPlayback && lastPlayback.rate) || 44100;
  npPost("seek", { pts: Math.round((parseInt(npSeek.value, 10) / 1000) * rate) });
});

const npVol = $("np-volume");
npVol.addEventListener("input", () => {
  npVoluming = true;
  $("np-volume-val").textContent = npVol.value + "%";
});
npVol.addEventListener("change", () => {
  npVoluming = false;
  npPost("volume", { volume: parseInt(npVol.value, 10) });
});

$("np-device").addEventListener("change", (ev) => {
  npPost("device", { device: ev.target.value }, "输出设备已设置（下次播放生效）");
});

async function loadSecret() {
  try {
    const r = await api("local/api/secret");
    nodeSecret = r.secret || "";
  } catch (e) {
    nodeSecret = "";
  }
}

loadSecret();
loadStatus();
loadPlayback();
loadQueue();
renderHistory();
loadHistory();
renderSleep({});
loadSleep();
setInterval(loadStatus, 3000);
setInterval(loadPlayback, 1000);
setInterval(loadQueue, 3000);
setInterval(loadHistory, 15000);
setInterval(loadSleep, 5000);
