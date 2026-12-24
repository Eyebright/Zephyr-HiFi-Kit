"use strict";

/* Playback access tier: the pairing gate an un-granted device sees, and the
   administrator's grants panel. A play grant is playback-only by construction;
   nothing here can reach a management endpoint. */
const PAIR = {
  mode: "idle", code: "", codeDraft: "", expiresAt: 0, busy: false, note: "", seq: 0,
  view: null, loadError: "", refreshSeq: 0, rename: "", renameValue: "", tls: null, tlsTried: false,
  zat: null, zatTried: false, gateOpen: false, returnFocus: null, inertRoots: [],
  addOpen: false, authAt: 0, paintPending: false, deepDone: false
};
const PAIR_AUTH_MS = 5000;

function pairRoot() { return $("#pair-gate-root"); }
// Only an explicit "play: false, local: false" from a current server may raise
// the gate; an older server omits both fields and must not lock anyone out.
function pairNeeded() {
  const s = SETTINGS.session;
  return !!s && s.authenticated !== true && s.play === false && s.local === false;
}
function pairRemainingText() {
  const left = PAIR.expiresAt ? PAIR.expiresAt - Math.floor(Date.now() / 1000) : 0;
  if (left <= 0) return settingsT("配对码已失效，请重新申请。");
  return settingsT("{min} 分 {sec} 秒后失效", { min: Math.floor(left / 60), sec: String(left % 60).padStart(2, "0") });
}
// The QR next to the code carries the same console URL the operator is on, with
// the pairing code as a query parameter, so a second device lands on the right
// server without typing an address (Wave 1 P0-2).
function pairDeepHref(code) {
  const origin = location.origin || ((location.protocol || "") + "//" + (location.host || ""));
  return origin + "/?pair=" + code;
}
// The parameter is consumed once per page load and scrubbed immediately, so a
// back navigation or a shared screenshot cannot replay the pairing intent.
function pairDeepCode() {
  if (PAIR.deepDone) return "";
  PAIR.deepDone = true;
  let code = "";
  try { code = (new URLSearchParams(location.search || "")).get("pair") || ""; } catch (e) { return ""; }
  if (!/^\d{6}$/.test(code)) return "";
  try {
    if (typeof history !== "undefined" && typeof history.replaceState === "function") {
      const u = new URL(location.href || (location.host || ""));
      u.searchParams.delete("pair");
      history.replaceState(null, "", u.pathname + (u.search || "") + (u.hash || ""));
    }
  } catch (e) { /* a platform that refuses the scrub keeps the code usable */ }
  return code;
}
function pairMarkup() {
  const pending = PAIR.mode === "pending";
  // An address too long for the encoder returns no markup, and the frame goes with
  // it instead of leaving an empty square in the middle of the gate.
  const qr = pending && PAIR.code && typeof qrSVG === "function" ? qrSVG(pairDeepHref(PAIR.code), { margin: 2 }) : "";
  return settingsHTML`<div class="pair-gate" role="dialog" aria-modal="true" aria-label="${esc(settingsT("播放授权"))}" tabindex="-1">
    <div class="pair-card">
      <div class="pair-mark">${icon("wifi", 24)}</div>
      <h2>${esc(settingsT("这台设备还没有播放授权"))}</h2>
      <p>${esc(settingsT("点击申请配对，然后在任意已登录管理员的控制台里输入下方配对码批准一次。批准后可长期控制播放，无需管理员密码。"))}</p>
      ${pending && PAIR.code ? settingsHTML`<div class="pair-code mono" role="group" aria-label="${esc(settingsT("配对码"))}" dir="ltr">${esc(PAIR.code)}</div>` : ""}
      ${qr ? settingsHTML`<div class="pair-qr qr-frame" role="img" aria-label="${esc(settingsT("用手机浏览器扫码即可继续配对。"))}">${qr}</div>` : ""}
      ${pending ? settingsHTML`<div role="status" aria-live="polite">${settingsNote("配对请求已提交，正在等待管理员批准。", "info")}</div>` : ""}
      ${pending && PAIR.expiresAt ? settingsHTML`<div class="pair-count" data-pair-count>${esc(pairRemainingText())}</div>` : ""}
      ${PAIR.note ? settingsHTML`<div role="status" aria-live="polite">${settingsNote(PAIR.note, "warn")}</div>` : ""}
      <div class="pair-actions">${pending ? settingsButton("pair-cancel", "取消申请") : settingsButton("pair-request", PAIR.busy ? "正在申请…" : "申请配对", { className: "primary", blocked: PAIR.busy })}${settingsButton("pair-recheck", "重新检查授权")}</div>
    </div>
  </div>`;
}
function pairPaint() {
  const root = pairRoot();
  if (!root) return;
  const active = pairNeeded(), opening = active && !PAIR.gateOpen;
  if (opening) {
    // Close the mobile menu so its keyboard trap cannot compete with the gate.
    if (typeof toggleExperienceNav === "function") toggleExperienceNav(false);
    PAIR.returnFocus = document.activeElement;
    // Gate the ancestor, not the sidebar/main whose inert state belongs to navigation.
    PAIR.inertRoots = ["#app", "#drawer-root", "#modal-root", "#confirm-root"].map(s => $(s)).filter(Boolean).map(el => [el, el.inert]);
    for (const [el] of PAIR.inertRoots) el.inert = true;
    root.onkeydown = event => {
      // Inert blocks background focus, but document-level playback hotkeys still bubble.
      event.stopPropagation();
      if (event.key !== "Tab") return;
      const buttons = root.querySelectorAll("button:not(:disabled)");
      const first = buttons[0], last = buttons[buttons.length - 1];
      if (event.shiftKey && (document.activeElement === first || document.activeElement === root.querySelector(".pair-gate"))) {
        event.preventDefault(); last?.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault(); first?.focus();
      }
    };
  }
  const focused = document.activeElement, hadFocus = root.contains(focused);
  const action = hadFocus ? focused.dataset.act || focused.dataset.pairFocus : "";
  const markup = active ? pairMarkup() : "", repainted = root.innerHTML !== markup;
  if (repainted) root.innerHTML = markup;
  if (active && (opening || (repainted && hadFocus))) {
    let target = action ? root.querySelector(`[data-act="${action}"]`) : null;
    if (!target && (action === "pair-request" || action === "pair-cancel")) target = root.querySelector('[data-act="pair-request"], [data-act="pair-cancel"]');
    if (!target || target.disabled) {
      target = root.querySelector(".pair-gate");
      // A disabled requesting button uses the dialog as a temporary focus anchor.
      if (action) target.dataset.pairFocus = action;
    }
    target?.focus({ preventScroll: !opening && !target.dataset.act });
  } else if (!active && PAIR.gateOpen) {
    for (const [el, inert] of PAIR.inertRoots) el.inert = inert;
    const target = PAIR.returnFocus;
    if (target?.isConnected && !target.disabled && !target.closest("[inert], [hidden]") && target.getClientRects().length) target.focus({ preventScroll: true });
    PAIR.returnFocus = null; PAIR.inertRoots = []; root.onkeydown = null;
  }
  PAIR.gateOpen = active;
  if (!document.body) return;
  document.body.classList.toggle("pair-gated", active);
  // The bell counts management alerts, so it belongs to the administrator tier; a play
  // session gets the console without an icon that can only ever show a denial.
  const s = SETTINGS.session;
  document.body.classList.toggle("play-tier", !!s && s.authenticated !== true);
}
function pairWatch() { poll("pair:gate", pairTick, 2000); }
function pairEvaluate() {
  // A console opened from a pairing QR consumes its code once (Wave 1 P0-2): a
  // device that still needs a grant files the request without another click,
  // while an administrator gets the approval box pre-filled instead.
  const deep = pairDeepCode();
  if (deep) {
    if (pairNeeded()) { pairRequest(); return; }
    if (settingsAdmin()) {
      PAIR.codeDraft = deep; PAIR.addOpen = true;
      paintPlayAuth();
      settingsToast("扫码带来的配对码已填入批准框。", "info");
    }
  }
  if (!pairNeeded()) {
    if (PAIR.mode !== "idle") stopPoll("pair:gate");
    PAIR.mode = "idle"; PAIR.code = ""; PAIR.expiresAt = 0; PAIR.note = "";
    pairPaint();
    return;
  }
  PAIR.mode = PAIR.code ? "pending" : "idle";
  pairPaint();
  if (PAIR.mode === "pending") { pairWatch(); return; }
  // A reload loses the code but not the pairing cookie, so ask the server once
  // whether a request is still in flight or was approved while we were away.
  return pairResume();
}
async function pairResume() {
  const seq = PAIR.seq;
  let r = null;
  try { r = await api("GET", "/play/pair"); } catch (e) { return; }
  if (seq !== PAIR.seq || !pairNeeded()) return;
  const state = r && r.state;
  if (state === "granted") { await pairGranted(true); return; }
  if (state !== "pending") return;
  PAIR.code = ""; PAIR.expiresAt = Number(r.expires_at) || 0; PAIR.mode = "pending";
  pairPaint(); pairWatch();
}
// A 401 from any play-scoped endpoint is the authoritative signal that this
// device has no grant, so the gate replaces the error card.
function pairRequire() {
  stopPrefix("view:");
  const v = $("#view");
  if (v) v.innerHTML = `<div class="card">${empty("wifi", settingsT("正在等待播放授权…"))}</div>`;
  PAIR.mode = PAIR.code ? "pending" : "idle";
  pairPaint();
  if (PAIR.mode === "pending") pairWatch();
}
// A cached session can still claim a grant that was just revoked, so the server
// gets one chance to correct it before the ordinary error card is rendered.
async function pairDenied(renderCard) {
  if (pairNeeded()) { pairRequire(); return; }
  await settingsRefreshSession();
  if (pairNeeded()) { pairRequire(); return; }
  renderCard();
}
async function pairRequest() {
  if (PAIR.busy) return;
  PAIR.busy = true; PAIR.note = ""; pairPaint();
  const seq = ++PAIR.seq;
  try {
    const r = await api("POST", "/play/pair", {});
    const code = String(r && r.code || "");
    if (!/^\d{6}$/.test(code)) throw new Error(settingsT("服务端未返回配对码，请稍后重试。"));
    if (seq !== PAIR.seq) return;
    PAIR.code = code; PAIR.expiresAt = Number(r.expires_at) || 0; PAIR.mode = "pending";
    pairPaint(); pairWatch();
  } catch (e) {
    if (seq !== PAIR.seq) return;
    PAIR.mode = "idle"; PAIR.code = ""; PAIR.expiresAt = 0;
    PAIR.note = e.message || "无法创建配对请求，请稍后重试。";
  } finally {
    PAIR.busy = false; pairPaint();
  }
}
async function pairCancel() {
  PAIR.seq++;
  stopPoll("pair:gate");
  try { await api("POST", "/play/pair/cancel", {}); } catch (e) { /* local state is cleared either way */ }
  PAIR.mode = "idle"; PAIR.code = ""; PAIR.expiresAt = 0; PAIR.note = "";
  pairPaint();
}
async function pairTick() {
  if (PAIR.mode !== "pending") return;
  let r = null;
  try { r = await api("GET", "/play/pair"); } catch (e) { return; }
  if (PAIR.mode !== "pending") return;
  const state = r && r.state;
  if (state === "granted") { await pairGranted(false); return; }
  if (state === "pending") {
    if (r.expires_at) PAIR.expiresAt = Number(r.expires_at);
    const cell = $("[data-pair-count]");
    if (cell) cell.textContent = pairRemainingText(); else pairPaint();
    return;
  }
  stopPoll("pair:gate");
  PAIR.mode = "idle"; PAIR.code = ""; PAIR.expiresAt = 0;
  PAIR.note = "配对请求已失效，请重新申请。";
  pairPaint();
}
async function pairGranted(silent) {
  stopPoll("pair:gate"); PAIR.seq++;
  PAIR.mode = "granted"; PAIR.code = ""; PAIR.expiresAt = 0; PAIR.note = "";
  await settingsRefreshSession();
  pairPaint();
  if (!silent) settingsToast("已获授权，可以开始播放", "ok");
  setView(S.view || "overview");
}
async function pairRecheck() {
  await settingsRefreshSession();
  if (pairNeeded()) { settingsToast("尚未获得播放授权，请先申请配对。", "warn"); return; }
  await pairGranted(true);
}

/* ---------- administrator grants panel ---------- */
function playAuthPending() {
  const list = PAIR.view && PAIR.view.pending || [];
  if (!list.length) return settingsNote("当前没有等待批准的配对请求。", "info");
  return settingsHTML`<h4 class="play-auth-title">${esc(settingsT("等待批准"))}</h4><div class="play-auth-list">${list.map(p => settingsHTML`<div class="play-auth-row"><div class="play-auth-main"><strong>${esc(p.label || settingsT("未命名设备"))}</strong><span class="mono">${esc(p.ip || "—")}</span></div><div class="play-auth-meta">${esc(playAuthExpiry(p))}</div><div class="play-auth-acts">${settingsButton("play-pair-deny", "拒绝配对", { className: "ghost xs", admin: true, id: p.id, task: "pair:" + p.id, icon: "x" })}</div></div>`).join("")}</div>`;
}
function playAuthExpiry(p) {
  const left = Number(p.expires_at) - Math.floor(Date.now() / 1000);
  return left > 0 ? settingsT("剩余 {min} 分钟", { min: Math.max(1, Math.round(left / 60)) }) : settingsT("即将失效");
}
function playAuthUsed(g) {
  const ts = Number(g.last_used_at || g.created_at) * 1000;
  if (!ts) return settingsT("尚未使用");
  return settingsT("最近使用 {time}", { time: settingsDate(ts, { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" }) });
}
function playAuthApprove() {
  return settingsHTML`<form data-settings-form="settings-play-approve" class="play-auth-form">
    <label class="field" for="play-pair-code"><span>${esc(settingsT("设备上显示的 6 位配对码"))}</span><input class="inp mono" id="play-pair-code" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" autocomplete="off" value="${esc(PAIR.codeDraft)}"${SETTINGS.busy.has("approve") ? " disabled" : ""}></label>
    ${settingsButton("settings-play-approve", SETTINGS.busy.has("approve") ? "正在批准…" : "批准配对", { className: "primary", admin: true, task: "approve" })}
  </form>`;
}
function playAuthGrants() {
  const list = PAIR.view && PAIR.view.grants || [];
  if (!list.length) return settingsNote("还没有已授权的设备。", "info");
  return settingsHTML`<h4 class="play-auth-title">${esc(settingsT("已授权设备"))}</h4><div class="play-auth-list">${list.map(g => g.id === PAIR.rename ? settingsHTML`<div class="play-auth-row"><div class="play-auth-main play-auth-edit"><input class="inp sm play-auth-input" value="${esc(PAIR.renameValue)}" maxlength="120" aria-label="${esc(settingsT("设备名称"))}">${settingsButton("play-grant-rename-save", "保存名称", { className: "primary xs", id: g.id })}${settingsButton("play-grant-rename-cancel", "取消修改", { className: "ghost xs" })}</div></div>` : settingsHTML`<div class="play-auth-row"><div class="play-auth-main"><strong>${esc(g.label || settingsT("未命名设备"))}</strong><span class="mono">${esc(g.ip || "—")}</span></div><div class="play-auth-meta">${esc(playAuthUsed(g))}</div><div class="play-auth-acts">${settingsButton("play-grant-rename", "重命名", { className: "ghost xs", admin: true, id: g.id, icon: "edit" })}${settingsButton("play-grant-revoke", "撤销授权", { className: "ghost xs", admin: true, id: g.id, task: "grant:" + g.id, icon: "trash" })}</div></div>`).join("")}</div>`;
}
/* The three switches that decide what a LAN request may do. They are live settings, not
   boot-time environment: the server keeps them in the database and the guards re-read them
   on every request, so the row offers the two states instead of reporting what the process
   happened to start with. Only an administrator may move them, and every PATCH is audited. */
const ACCESS_ROWS = [
  {
    field: "play_pairing", label: "播放配对",
    states: [
      { label: "需要配对", hint: "只有批准过的设备能控制播放、队列与音量。" },
      { label: "免配对", hint: "局域网内的设备无需配对即可控制播放。" },
    ],
  },
  {
    field: "admin_http", label: "明文管理",
    states: [
      { label: "HTTP 可用", hint: "管理操作的密码和会话在局域网内以明文传输，公网地址不受影响。" },
      { label: "仅 HTTPS", hint: "管理操作需要 HTTPS 或服务端本机连接。" },
    ],
  },
  {
    field: "redirect", body: "redirect_https", label: "强制跳转",
    states: [
      { label: "跳转 HTTPS", hint: "打开 HTTP 地址会跳到 HTTPS，手机需先信任服务端证书。" },
      { label: "直接访问", hint: "浏览器可直接使用 HTTP，HTTPS 端口照常可用。" },
    ],
  },
];
function playAccessFlags() {
  const t = PAIR.tls;
  if (!t) return "";
  const row = (spec) => {
    const body = spec.body || spec.field;
    const on = t[spec.field] === true;
    const task = "access:" + body;
    const state = (i) => settingsButton("play-access-set", spec.states[i].label, {
      className: (i === 0) === on ? "primary xs" : "ghost xs",
      kind: body + "=" + (i === 0 ? "1" : "0"), task, admin: true,
    });
    return settingsHTML`<div class="play-auth-row"><div class="play-auth-main"><strong>${esc(settingsT(spec.label))}</strong><span class="play-auth-meta">${esc(settingsT(spec.states[on ? 0 : 1].hint))}</span></div><div class="play-auth-acts" role="group" aria-label="${esc(settingsT(spec.label))}">${state(0)}${state(1)}</div></div>`;
  };
  return settingsHTML`<h4 class="play-auth-title">${esc(settingsT("服务端访问方式"))}</h4><div class="play-auth-list">${ACCESS_ROWS.map(row).join("")}</div>`;
}
async function playAccessSet(spec) {
  const split = String(spec || "").split("=");
  const body = split[0], next = split[1] === "1";
  // Only a field the card itself rendered may be sent, so a tampered data-kind cannot
  // turn this handler into a writer for whatever the PATCH endpoint understands.
  const current = ACCESS_ROWS.find(r => (r.body || r.field) === body);
  if (!current) return;
  await playRun("access:" + body, async () => {
    const r = await api("PATCH", "/settings/access", { [body]: next });
    if (!r) return;
    // The card paints from the once-fetched /settings/tls snapshot, which now has to carry
    // what the PATCH just confirmed; otherwise the row repaints from the pre-change state.
    PAIR.tls = Object.assign({}, PAIR.tls, {
      play_pairing: r.play_pairing, admin_http: r.admin_http, redirect: r.redirect_https,
    });
    settingsToast(settingsT("已更新服务端访问方式。"), "ok");
  });
}
/* The audio path between the source and a terminal is decided by its own policy, so a
   console that reaches HTTPS can still be pushing PCM in the clear. These are boot-time
   values plus what each HELLO actually arrived as, which is why the block reports instead
   of offering a switch. */
function playTransportFlags() {
  const z = PAIR.zat;
  if (!z) return "";
  const policy = {
    require: ["强制加密", "终端必须完成 TLS 握手才能播放，握手失败不会回落到明文。", "ok"],
    auto: ["机会性加密", "终端先尝试 TLS，握手失败或超过 2 秒则以明文继续播放。", "info"],
    off: ["不加密", "音频以明文传输，终端不会尝试握手。", "warn"],
  }[z.policy] || ["未启用", "本机没有可报告的 ZAT 音频源。", "muted"];
  const row = (label, meta, hint, state, tone) => settingsHTML`<div class="play-auth-row"><div class="play-auth-main"><strong>${esc(settingsT(label))}</strong><span class="play-auth-meta">${meta}${hint ? ` · ${esc(settingsT(hint))}` : ""}</span></div>${settingsBadge(state, tone)}</div>`;
  const t = z.node_transit || {};
  const counts = settingsT("已加密 {tls} · 明文 {plain} · 不支持 {legacy} · 未连接 {fresh}", {
    tls: settingsNumber(t.tls || 0), plain: settingsNumber(t.plain || 0),
    legacy: settingsNumber(t.unsupported || 0), fresh: settingsNumber(t.unknown || 0),
  });
  const covered = (t.tls || 0) + (t.plain || 0);
  return settingsHTML`<h4 class="play-auth-title">${esc(settingsT("音频传输加密"))}</h4><div class="play-auth-list">
    ${row("音频流策略", esc(String(z.addr || "")), "", policy[0], policy[2])}
    ${row("证书指纹（SPKI）", `<span class="mono">${esc(z.spki || settingsT("尚未生成证书"))}</span>`, "终端首次连接时记下这段指纹，之后的密钥不同即拒绝。", z.spki ? "可钉扎" : "无密钥", z.spki ? "ok" : "muted")}
    ${row("终端连接分布", esc(counts), "未连接包含从未上报或更早版本的终端。", covered ? "已统计" : "等待连接", covered ? "info" : "muted")}
  </div>
  <div class="play-auth-meta">${esc(settingsT("{count} 台终端纳入统计。", { count: settingsNumber(z.node_total || 0) }))}</div>`;
}
function playAuthAdd() {
  if (!PAIR.addOpen) return "";
  return settingsHTML`<h4 class="play-auth-title">${esc(settingsT("添加遥控授权"))}</h4>
    ${settingsNote("在手机或平板上打开控制台并点「申请配对」，再把它显示的 6 位配对码填在这里。", "info")}${playAuthApprove()}`;
}
function playAuthShell() {
  const view = PAIR.view;
  return settingsHTML`<section class="card" id="remote-auth-card">
    <div class="sec-head"><div class="sec-title">${icon("wifi", 17)} ${esc(settingsT("遥控设备列表"))}</div><div class="spacer"></div>${view ? badge(settingsT("{count} 台已授权", { count: settingsNumber(view.grants.length) }), "info") : settingsBadge("正在读取…", "warn")}${settingsButton("play-auth-add", PAIR.addOpen ? "收起添加" : "添加遥控授权", { admin: true, icon: PAIR.addOpen ? "" : "plus" })}${settingsButton("play-auth-refresh", "刷新", { icon: "refresh" })}</div>
    ${settingsNote("已授权设备可在局域网内控制播放、队列与音量，不能进入设置、操作日志、组件库或终端管理。")}
    ${view ? settingsHTML`<div class="play-auth-meta">${esc(settingsT("授权有效期 {days} 天，到期后需重新配对。", { days: settingsNumber(view.ttlDays) }))}</div>` : ""}
    ${PAIR.loadError ? settingsNote(PAIR.loadError, "err") : ""}
    ${view && !view.available ? settingsNote("播放授权存储不可用，请先完成服务端初始设置。", "err") : ""}
    ${settingsAdmin() ? settingsHTML`${playAuthPending()}${playAuthAdd()}${playAuthGrants()}` : settingsNote("解锁管理员后才能批准配对与管理已授权设备。", "warn")}
    ${playAccessFlags()}
    ${playTransportFlags()}
    <div id="remote-auth-status" role="status" aria-live="polite"></div>
  </section>`;
}
// The remote controller list lives on the devices page, in its list half; the map keeps its own
// controller layer, so the card must not read or repaint while that half is showing.
function playAuthHere() {
  return S.view === "devices" && !(typeof tpActive === "function" && tpActive()) && !!$("#remote-auth-host");
}
function playAuthBusy() {
  if (PAIR.rename || SETTINGS.busy.size) return true;
  const a = document.activeElement;
  return !!(a && a.closest && a.closest("#remote-auth-card"));
}
function paintPlayAuth() {
  const host = $("#remote-auth-host");
  if (!host || !playAuthHere()) return;
  // The refresh rewrites the card, so carry the half-typed code over
  // instead of discarding it under the operator's hands.
  const live = $("#play-pair-code");
  if (live) PAIR.codeDraft = live.value;
  PAIR.paintPending = false;
  const html = playAuthShell();
  if (host.innerHTML !== html) host.innerHTML = html;
  settingsObserve();
}
function refreshPlayAuth(force, preserveFocus = false) {
  if (!playAuthHere()) return;
  // Only the background tick has to step around the caret: a click on the card's own refresh
  // means the operator is focused inside it and still wants the numbers to move.
  if (!force && (Date.now() - PAIR.authAt < PAIR_AUTH_MS || playAuthBusy())) return;
  PAIR.authAt = Date.now();
  return refreshPlayGrants(() => true, preserveFocus);
}
document.addEventListener("focusout", () => {
  if (!PAIR.paintPending) return;
  setTimeout(() => { if (PAIR.paintPending && !playAuthBusy()) paintPlayAuth(); }, 0);
});
async function refreshPlayGrants(current = () => true, preserveFocus = false) {
  if (!settingsAdmin()) { PAIR.view = null; PAIR.loadError = ""; PAIR.tls = null; PAIR.tlsTried = false; PAIR.zat = null; PAIR.zatTried = false; paintPlayAuth(); return; }
  const seq = ++PAIR.refreshSeq;
  try {
    const r = await api("GET", "/play/grants");
    if (!current() || seq !== PAIR.refreshSeq) return;
    PAIR.view = { available: !!(r && r.available), grants: r && Array.isArray(r.grants) ? r.grants : [], pending: r && Array.isArray(r.pending) ? r.pending : [], ttlDays: r && Number(r.ttl_days) || 0 };
    PAIR.loadError = "";
  } catch (e) {
    if (!current() || seq !== PAIR.refreshSeq) return;
    PAIR.view = null;
    PAIR.loadError = e.status === 403 ? "当前连接不允许管理操作，请改用 HTTPS 地址打开控制台。" : (e.message || "无法读取播放授权。");
  }
  // The access switches only move when this card PATCHes them, so one read per unlock is
  // enough; a change to PAIR.tls comes from the response, not from polling.
  if (!PAIR.tlsTried) {
    PAIR.tlsTried = true;
    try {
      const t = await api("GET", "/settings/tls");
      if (current()) PAIR.tls = t;
    } catch (e) {
      PAIR.tls = null;
    }
  }
  // The transport tally does move while the page is open, but only when a terminal
  // reconnects, so it follows the same once-per-unlock read as the policy itself.
  if (!PAIR.zatTried) {
    PAIR.zatTried = true;
    try {
      const z = await api("GET", "/settings/zat");
      if (current()) PAIR.zat = z;
    } catch (e) {
      PAIR.zat = null;
    }
  }
  if (current()) {
    if (preserveFocus && playAuthBusy()) PAIR.paintPending = true;
    else paintPlayAuth();
  }
}
async function playRun(task, run) {
  if (SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task); settingsApplyAccess();
  let failure = "";
  try { await run(); } catch (e) { failure = e.message || "操作失败，请重试。"; }
  finally { SETTINGS.busy.delete(task); settingsApplyAccess(); await refreshPlayGrants(); }
  // The refresh repaints the card, so the reason has to be written afterwards or
  // the operator only ever sees the panel snap back with no explanation.
  if (failure) settingsError("remote-auth-status", failure);
}
async function playApproveCode() {
  const input = $("#play-pair-code"), code = (input && input.value || "").trim();
  if (!/^\d{6}$/.test(code)) { settingsError("remote-auth-status", "配对码须为 6 位数字。"); return; }
  await playRun("approve", async () => {
    await api("POST", "/play/grants/approve", { code });
    PAIR.codeDraft = "";
    const live = $("#play-pair-code");
    if (live) live.value = "";
    settingsToast("已批准该设备的播放授权。", "ok");
  });
}
async function playDenyPairing(id) {
  if (!id) return;
  await playRun("pair:" + id, () => api("POST", "/play/grants/deny", { id }));
}
async function playGrantRenameSave(id) {
  const input = $("#remote-auth-host") && $(".play-auth-input");
  const label = (input && input.value || "").trim();
  if (!label) { settingsError("remote-auth-status", "名称不能为空。"); return; }
  PAIR.rename = ""; PAIR.renameValue = "";
  await playRun("grant:" + id, () => api("PATCH", "/play/grants/" + encodeURIComponent(id), { label }));
}
async function playRevokeGrant(id) {
  if (!id) return;
  const ok = await confirmDlg({ title: settingsT("撤销该设备的播放授权？"), message: settingsT("该设备需要重新申请配对才能继续控制播放。"), okText: settingsT("撤销授权") });
  if (!ok) return;
  await playRun("grant:" + id, () => api("DELETE", "/play/grants/" + encodeURIComponent(id), {}));
}

Object.assign(ACT, {
  "pair-request": () => pairRequest(),
  "pair-cancel": () => pairCancel(),
  "pair-recheck": () => pairRecheck(),
  "settings-play-approve": () => playApproveCode(),
  "play-auth-add": () => { PAIR.addOpen = !PAIR.addOpen; paintPlayAuth(); },
  "play-auth-refresh": () => refreshPlayAuth(true),
  "play-pair-deny": ds => playDenyPairing(ds.id),
  "play-grant-rename": ds => { const g = ((PAIR.view && PAIR.view.grants) || []).find(x => x.id === ds.id); PAIR.rename = ds.id; PAIR.renameValue = g && g.label || ""; paintPlayAuth(); $("#remote-auth-host .play-auth-input")?.focus(); },
  "play-grant-rename-save": ds => playGrantRenameSave(ds.id),
  "play-grant-rename-cancel": () => { PAIR.rename = ""; PAIR.renameValue = ""; paintPlayAuth(); },
  "play-grant-revoke": ds => playRevokeGrant(ds.id),
  "play-access-set": ds => playAccessSet(ds.kind)
});
