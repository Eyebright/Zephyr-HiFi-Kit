"use strict";
/* 阶段 D2c (方案 §6): 终端运维簇从 app.js 迁入，随 terminal 懒包
   （LAZY_BUNDLES.terminal）在首次进入 播放设备 时注入，排在
   terminal-install.js 之后——安装向导与节点抽屉都复用它的内核原语。经典脚本
   共享全局契约见方案文档：本文件只声明 app.js 里已彻底删除的符号，
   对主干 helpers（api / appT / tile / CMD_ZH / tcManage / deleteNodes / S /
   poll 等）的引用在调用时才解析。例外留在主干：deleteNodes
   （terminal-center.js 与配置抽屉共用）、tile 与 CMD_ZH、OS 状态所需的
   fmtUp / statusBadge。 */

async function bulkAuth(revoke) {
  const ids = Array.from(S.sel); if (!ids.length) return;
  // 席位与播放都是真金白银：批量写授权前先把台数说清楚，撤销按危险档处理。
  const okc = await confirmDlg({
    title: appT(revoke ? "bulkRevokeTitle" : "bulkAuthTitle"),
    message: appT(revoke ? "bulkRevokeConfirm" : "bulkAuthConfirm", { count: appN(ids.length) }),
    okText: appT(revoke ? "m060" : "m200"), danger: revoke
  });
  if (!okc) return;
  let ok = 0, fail = 0;
  for (const id of ids) { try { await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`); ok++; } catch (e) { fail++; } }
  toast(appT("m202", { value: revoke ? appT("m060") : appT("m200"), count: ok, value2: fail ? appT("m201", { count: fail }) : "" }), fail ? "warn" : "ok");
  S.sel.clear(); await refreshCurrent();
}
async function bulkDelete() {
  const ids = Array.from(S.sel); if (!ids.length) return;
  const okc = await confirmDlg({ title: appT("m203"), message: appT("m204", { count: appN(ids.length) }), okText: appT("m205") });
  if (!okc) return;
  await deleteNodes(ids);
}
/* ================= ADD-NODE WIZARD ================= */
const WZ = { step: 1, alias: "", group: "", ttl: 1800, note: "", token: "", expiresAt: 0, nodeId: "", node: null,
  sshForm: { host: "", port: "22", user: "", auth: "password" }, sshInfo: null, sshCred: null, jobId: "", job: null, serverURL: "", serverAuto: false, adv: false };
// The console origin is usually loopback, which a terminal cannot reach, so the
// server-derived address wins once known and the operator can still override it.
function serverBase() { return (WZ.serverURL || SERVER_BASE || location.origin).replace(/\/+$/, ""); }
// A hand-edited value is authoritative; an adopted one is refreshed by each probe.
function syncServerURL() {
  const v = (val("wz-server") || "").trim();
  if (!v || v === (SERVER_BASE || location.origin) || v === WZ.serverURL) return;
  WZ.serverURL = v; WZ.serverAuto = false;
}
function adoptServerURL(r) {
  if ((!WZ.serverURL || WZ.serverAuto) && r && r.server_url) { WZ.serverURL = r.server_url; WZ.serverAuto = true; }
}
function openWizard() {
  Object.assign(WZ, { step: 1, alias: "", group: "", ttl: 1800, note: "", token: "", expiresAt: 0, nodeId: "", node: null,
    sshForm: { host: "", port: "22", user: "", auth: "password" }, sshInfo: null, sshCred: null, jobId: "", job: null, serverURL: "", serverAuto: false, adv: false });
  renderWizard();
  prefetchServerURL();
}
// location.origin is usually loopback and a terminal cannot reach it, so ask the
// server which address its own LAN interfaces answer on and pre-fill the field.
async function prefetchServerURL() {
  try {
    const r = await api("GET", "/nodes/install-info");
    adoptServerURL(r);
    const el = $("#wz-server");
    if (el && WZ.serverURL && document.activeElement !== el) el.value = WZ.serverURL;
  } catch (e) { /* origin fallback stays, later probe/token calls correct it */ }
}
function wzStepsHtml() {
  const labels = [appT("m210"), appT("m211"), appT("m033")];
  return `<div class="wz-steps">` + labels.map((s, i) => {
    const n = i + 1, cls = WZ.step === n ? "active" : WZ.step > n ? "done" : "";
    return `<div class="wz-step ${cls}"><span class="w-dot">${WZ.step > n ? icon("check", 12) : n}</span><span class="w-lbl">${esc(s)}</span></div>` + (n < 3 ? `<div class="wz-line"></div>` : "");
  }).join("") + `</div>`;
}
function renderWizard() {
  let body = "", foot = "";
  if (WZ.step === 1) {
    body = wzStepsHtml() + wzStep1();
    const probed = !!WZ.sshInfo;
    const primary = probed
      ? `<button class="btn primary" data-act="wz-ssh-install">${icon("shield", 14)} ${appH("m916")}</button>`
      : `<button class="btn primary" data-act="wz-ssh-probe">${icon("server", 14)} ${appH("m907")}</button>`;
    const back = probed ? `<button class="btn ghost" data-act="wz-ssh-reset">${appH("m917")}</button>` : "";
    foot = `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button>${back}<div class="spacer"></div>${primary}`;
  } else if (WZ.step === 2) {
    body = wzStepsHtml() + wzStep2();
    foot = `<button class="btn ghost" data-act="wz-back">${icon("chevL", 14)} ${appH("m213")}</button><button class="btn ghost" data-act="modal-close">${appH("m063")}</button>`;
  } else {
    body = wzStepsHtml() + wzStep3();
    foot = `<button class="btn primary" data-act="modal-close">${appH("m033")}</button>`;
  }
  openModal(`${icon("plus", 18)} ${appH("m214")}`, body, foot, { narrow: true, onClose: () => { stopPoll("wz:token"); stopPoll("wz:cd"); stopPoll("wz:job"); } });
}
function wzStep1() {
  const opt = (v, l, cur) => `<option value="${v}" ${v === cur ? "selected" : ""}>${esc(l)}</option>`;
  // The terminal reports its own architecture and distribution once it registers, and
  // group/notes stay editable in the device card, so only the name is asked for here.
  let h = `<div id="wz-err"></div>
    <div class="field"><label>${appH("m219")}</label><input id="wz-alias" class="inp" placeholder="${appH("m220")}" value="${esc(WZ.alias)}" maxlength="60"><div class="f-hint">${appH("m995")}</div></div>`;
  if (WZ.sshInfo) {
    const i = WZ.sshInfo, f = WZ.sshForm;
    h += `<div class="token-box col">
      <div><b>${esc(i.hostname || f.host)}</b> · ${esc(f.user)}@${esc(f.host)}:${esc(f.port)}</div>
      <div class="mono u-break12">${appH("m909")}: ${esc(i.fingerprint)}</div>
      <div class="ssh-meta">
        <span>${appH("m912")}: ${esc(i.arch || "—")}</span><span>${appH("m911")}: ${esc(i.os_release || "—")}</span>
        <span>${appH("m913")}: ${esc(appT(i.sudo === "root" ? "m1002" : i.sudo === "passwordless" ? "m914" : i.sudo === "none" ? "m1003" : "m915"))}</span>
        ${i.has_agent ? `<span class="badge ok">hifihub-agent</span>` : ""}
      </div>
      <div class="f-hint">${appH("m931")}</div>
    </div>`;
  } else {
    const f = WZ.sshForm, key = f.auth === "key";
    h += `<div class="f-row">
      <div class="field"><label>${appH("m900")}</label><input id="wz-ssh-host" class="inp" placeholder="192.168.0.123" value="${esc(f.host)}" maxlength="253"></div>
      <div class="field w-port"><label>${appH("m930")}</label><input id="wz-ssh-port" class="inp" value="${esc(f.port)}" inputmode="numeric" maxlength="5"></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m901")}</label><input id="wz-ssh-user" class="inp" placeholder="pi" value="${esc(f.user)}" maxlength="64" autocomplete="username"></div>
      <div class="field"><label>${appH("m902")}</label><select id="wz-ssh-auth" class="inp" data-change="wz-ssh-auth">${opt("password", appT("m903"), f.auth)}${opt("key", appT("m904"), f.auth)}</select></div>
    </div>
    ${key
      ? `<div class="field"><label>${appH("m904")}</label><textarea id="wz-ssh-key" class="inp mono-note" rows="5" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"></textarea>
         <input id="wz-ssh-passphrase" class="inp mt8" placeholder="${appH("m905")}" autocomplete="off"></div>`
      : `<div class="field"><label>${appH("m903")}</label><input id="wz-ssh-pass" class="inp" type="password" autocomplete="current-password" placeholder="${appH("m903")}"></div>`}
    <div class="f-hint">${appH("m906")}</div>`;
  }
  // Collapsed by default: the fields still read back from the DOM, so hiding them
  // costs nothing unless the operator has an unusual network or schedule.
  h += `<details class="settings-advanced" id="wz-adv"${WZ.adv ? " open" : ""}><summary>${appH("m994")}</summary>
    <div class="f-row">
      <div class="field"><label>${appH("m221")}</label><input id="wz-group" class="inp" placeholder="${appH("m222")}" value="${esc(WZ.group)}" maxlength="40"></div>
      <div class="field"><label>${appH("m226")}</label><input id="wz-note" class="inp" placeholder="${appH("m227")}" value="${esc(WZ.note)}" maxlength="120"></div>
    </div>
    <div class="field"><label>${appH("m225")}</label><select id="wz-ttl" class="inp">${opt("600", appT("m215"), String(WZ.ttl))}${opt("1800", appT("m216"), String(WZ.ttl))}${opt("3600", appT("m217"), String(WZ.ttl))}${opt("86400", appT("m218"), String(WZ.ttl))}</select></div>
    <div class="field"><label>${appH("m971")}</label><input id="wz-server" class="inp" placeholder="http://192.168.0.16:8080" value="${esc(WZ.serverURL || SERVER_BASE || location.origin)}" maxlength="200" autocomplete="off"><div class="f-hint">${appH("m972")}</div></div>
  </details>`;
  return h;
}

function wzStep2() {
  const failed = WZ.job && WZ.job.state === "failed";
  return `<div class="field"><label>${appH("m235")}</label>
      <div class="f-hint">${appH("m237")} <span class="wz-count" id="wz-cd">--:--</span> ${appH("m238")}</div>
    </div>
    <div id="wz-prog">${sshProgressHtml()}</div>` + (failed ? "" : `<div class="waiting"><span class="w-pulse"></span><div class="u-flex1x"><div class="w-txt">${appH("m239")}</div><div class="w-sub">${appH("m240")}</div></div><span class="spin"></span></div>`);
}
const SSH_STAGE_LABEL = { connect: "m920", download: "m921", install: "m922", verify: "m923" };
// The install job finishes before the registration token is redeemed, so the node id may
// still be unknown here. Either way the entry is the flow the wizard already has: the
// authorize action for a known terminal, otherwise the terminal list that offers it.
function wzAuthEntry() {
  return WZ.nodeId
    ? `<button class="btn sm" data-act="wz-auth" data-id="${esc(WZ.nodeId)}">${appH("m242")}</button>`
    : `<button class="btn sm" data-act="nav" data-view="nodes">${appH("m1030")}</button>`;
}
function sshProgressHtml() {
  const names = ["connect", "download", "install", "verify"];
  const job = WZ.job;
  const steps = (job && job.steps && job.steps.length) ? job.steps : names.map(n => ({ name: n, state: "pending" }));
  let h = `<div class="ssh-steps">` + steps.map(s => {
    const mark = s.state === "done" ? icon("check", 13) : s.state === "running" ? `<span class="spin"></span>` : s.state === "failed" ? icon("alert", 13) : `<span class="sdot"></span>`;
    const color = s.state === "done" ? "var(--green)" : s.state === "failed" ? "var(--red)" : s.state === "running" ? "var(--gold)" : "var(--muted)";
    return `<div class="ssh-step" style="color:${color}"><span class="ssh-step-mark">${mark}</span><span class="ssh-step-label">${esc(appT(SSH_STAGE_LABEL[s.name] || s.name))}</span>${s.detail ? `<span class="mono ssh-step-detail">${esc(s.detail)}</span>` : ""}</div>`;
  }).join("") + `</div>`;
  if (job && job.state === "done") {
    h += `<div class="banner ok">${icon("check", 15)}<span>${appH("m927")}</span></div>`;
    // A finished install only proves the agent is on the machine. Until the operator
    // approves it, the terminal holds no seat, so it is excluded from update convergence
    // and from playback — say so here rather than let the fleet table look stuck.
    if (job.awaiting_authorization) h += `<div class="banner warn">${icon("shield", 15)}<div class="u-flex1x"><span>${appH("m1029")}</span>${wzAuthEntry()}</div></div>`;
  }
  if (job && job.state === "failed") {
    h += `<div class="banner warn">${icon("alert", 15)}<div class="u-flex1x"><b>${appH("m924")}</b><div class="mono ssh-step-error">${esc(job.error || "")}</div></div></div>
      <button class="btn sm block mt8" data-act="wz-ssh-retry">${icon("refresh", 14)} ${appH("m925")}</button>`;
  }
  return h;
}
function wzStep3() {
  const n = WZ.node || { node_id: WZ.nodeId, alias: WZ.alias };
  return `<div class="banner ok">${icon("check", 16)}<div><b>${esc(n.alias || shortId(n.node_id))}</b> ${appH("m241")}</div></div>
    <div class="tiles c2">
      <button class="tile" style="--tc:var(--green)" data-act="wz-auth" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("shield", 16)}</span><span class="t-name">${appH("m242")}</span><span class="t-sub">${appH("m243")}</span></button>
      <button class="tile" style="--tc:var(--amber)" data-act="wz-config" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("sliders", 16)}</span><span class="t-name">${appH("m244")}</span><span class="t-sub">${appH("m245")}</span></button>
      <button class="tile" style="--tc:var(--cyan)" data-act="wz-console" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("terminal", 16)}</span><span class="t-name">${appH("m246")}</span><span class="t-sub">${appH("m247")}</span></button>
      <button class="tile" style="--tc:var(--violet)" data-act="wz-detail" data-id="${esc(n.node_id)}"><span class="t-ic">${icon("eye", 16)}</span><span class="t-name">${appH("m248")}</span><span class="t-sub">${appH("m249")}</span></button>
    </div>`;
}
function startWzPolls() {
  poll("wz:cd", tickWzCountdown, 1000, true);
  poll("wz:token", wzCheckToken, 2000);
  if (WZ.jobId) poll("wz:job", wzCheckJob, 1500, true);
}
function tickWzCountdown() {
  const el = $("#wz-cd"); if (!el) return;
  const left = Math.max(0, WZ.expiresAt - Math.floor(Date.now() / 1000));
  el.textContent = `${p2(Math.floor(left / 60))}:${p2(left % 60)}`;
  el.classList.toggle("expired", left <= 0);
  if (left <= 0) {
    stopPoll("wz:token"); stopPoll("wz:cd");
    const w = $(".waiting");
    if (w) w.innerHTML = `${icon("clock", 18)}<div class="u-flex1x"><div class="w-txt txt-warn">${appH("m252")}</div><div class="w-sub">${appH("m253")}</div></div><button class="btn sm primary" data-act="wz-reissue">${appH("m254")}</button>`;
  }
}
async function wzReissue() {
  try {
    const r = await api("POST", "/nodes/token", { ttl_seconds: WZ.ttl });
    WZ.token = r.token; WZ.expiresAt = ts(r.expires_at) || (Math.floor(Date.now() / 1000) + WZ.ttl);
    renderWizard(); startWzPolls();
  } catch (e) { toast(e.message, "err"); }
}
// Collapsed <details> children stay in the DOM, so every step-1 value can be read
// back before a re-render; without this an install-method or credential-type switch
// would silently discard what the operator already typed.
function wzSync() {
  const adv = $("#wz-adv"); if (adv) WZ.adv = adv.open;
  WZ.alias = val("wz-alias").trim(); WZ.group = val("wz-group").trim(); WZ.note = val("wz-note").trim();
  const ttl = Number(val("wz-ttl")); if (ttl) WZ.ttl = ttl;
  syncServerURL();
}
function wzSshCreds() {
  const f = WZ.sshForm, key = f.auth === "key";
  const cred = key
    ? { key: val("wz-ssh-key"), passphrase: val("wz-ssh-passphrase") }
    : { password: val("wz-ssh-pass") };
  f.host = val("wz-ssh-host").trim(); f.port = val("wz-ssh-port").trim(); f.user = val("wz-ssh-user").trim();
  return cred;
}
async function wzSshProbe() {
  wzSync();
  const errEl = $("#wz-err");
  const fail = m => { if (errEl) errEl.innerHTML = `<div class="f-err mb12">${esc(m)}</div>`; };
  if (!WZ.alias) return fail(appT("m250"));
  if (S.nodes.some(n => (n.alias || "").trim().toLowerCase() === WZ.alias.toLowerCase())) return fail(appT("m251"));
  const cred = wzSshCreds(), f = WZ.sshForm;
  if (!f.host) return fail(appT("m900"));
  if (!f.user) return fail(appT("m901"));
  if (!cred.password && !cred.key) return fail(appT("m903"));
  const btn = $('[data-act="wz-ssh-probe"]');
  if (btn) { btn.disabled = true; btn.innerHTML = `${icon("refresh", 14)} ${appH("m908")}`; }
  try {
    const r = await api("POST", "/nodes/ssh/probe", { host: f.host, port: Number(f.port) || 22, user: f.user,
      password: cred.password || "", private_key: cred.key || "", passphrase: cred.passphrase || "" });
    WZ.sshInfo = r; WZ.sshCred = cred; adoptServerURL(r); renderWizard();
  } catch (e) {
    if (btn) { btn.disabled = false; btn.innerHTML = `${icon("server", 14)} ${appH("m907")}`; }
    fail(e.message);
  }
}
async function wzSshInstall() {
  const c = WZ.sshCred || {}, f = WZ.sshForm;
  if (!WZ.sshInfo || (!c.password && !c.key)) { WZ.sshInfo = null; renderWizard(); return; }
  wzSync();
  try {
    const tok = await api("POST", "/nodes/token", { ttl_seconds: WZ.ttl });
    adoptServerURL(tok);
    WZ.token = tok.token; WZ.expiresAt = ts(tok.expires_at) || (Math.floor(Date.now() / 1000) + WZ.ttl);
    const job = await api("POST", "/nodes/ssh/install", { host: f.host, port: Number(f.port) || 22, user: f.user,
      password: c.password || "", private_key: c.key || "", passphrase: c.passphrase || "",
      fingerprint: WZ.sshInfo.fingerprint, server_url: serverBase(), token: WZ.token });
    WZ.jobId = job.job_id; WZ.job = null; WZ.sshCred = null;
    WZ.step = 2; renderWizard(); startWzPolls();
  } catch (e) { toast(e.message, "err"); }
}
async function wzCheckJob() {
  if (!WZ.jobId) return;
  let r; try { r = await api("GET", `/nodes/ssh/jobs/${enc(WZ.jobId)}`); } catch (e) { return; }
  WZ.job = r;
  const el = $("#wz-prog"); if (el) el.innerHTML = sshProgressHtml();
  if (r.state !== "running") stopPoll("wz:job");
}
function wzSshRetry() {
  stopPoll("wz:job"); stopPoll("wz:token"); stopPoll("wz:cd");
  WZ.jobId = ""; WZ.job = null; WZ.sshInfo = null; WZ.sshCred = null; WZ.step = 1;
  renderWizard();
}
async function wzCheckToken() {
  if (!WZ.token) return;
  let r; try { r = await api("GET", `/nodes/token/${enc(WZ.token)}`); } catch (e) { return; }
  if (r && r.used) {
    stopPoll("wz:token"); stopPoll("wz:cd"); stopPoll("wz:job");
    WZ.nodeId = r.node_id || WZ.nodeId;
    try { await api("PATCH", `/nodes/${enc(WZ.nodeId)}`, { alias: WZ.alias, group: WZ.group, note: WZ.note }); } catch (e) { /* alias best-effort */ }
    try { WZ.node = await api("GET", `/nodes/${enc(WZ.nodeId)}`); } catch (e) { WZ.node = { node_id: WZ.nodeId, alias: WZ.alias }; }
    WZ.step = 3; renderWizard();
    toast(appT("m255", { name: WZ.alias || shortId(WZ.nodeId) }), "ok");
    refreshCurrent();
  }
}

/* ================= OS UPDATES ================= */
const OSC = { id: "", state: null, sel: new Set(), busy: false, cmdId: "", cmdType: "", tries: 0, log: "", err: "", result: "" };
async function openOsDrawer(id) {
  OSC.id = id; OSC.state = null; OSC.sel = new Set(); OSC.busy = false;
  OSC.cmdId = ""; OSC.cmdType = ""; OSC.tries = 0; OSC.log = ""; OSC.err = ""; OSC.result = "";
  openDrawer(appH("m268"), esc(id), empty("refresh", appT("m269"), "", true), "", { ctx: { kind: "os", id }, back: { act: "node-open", id } });
  try { OSC.state = await api("GET", `/nodes/${enc(id)}/osupdates`); }
  catch (e) { OSC.err = e.message; }
  // The copyable upgrade command rides on the system read, which the host drawer may
  // already have loaded. Without it the footer states the limit instead of guessing.
  if (isHostNode(id) && !S.nodeSystem[id]) {
    try { S.nodeSystem[id] = await api("GET", `/nodes/${enc(id)}/system`); }
    catch (e) { /* 无管理员权限时只少一个复制入口 */ }
  }
  if (drawerCtx && drawerCtx.kind === "os" && drawerCtx.id === id) repaintOs();
}
function osGuard() { return drawerCtx && drawerCtx.kind === "os" && drawerCtx.id === OSC.id; }
function repaintOs() { if (!osGuard()) return; setDrawerBody(osBody()); setDrawerFoot(osFoot()); }
function osBody() {
  const st = OSC.state || {}; const pkgs = st.packages || [];
  let h = "";
  if (OSC.err) h += `<div class="banner err">${icon("alert", 15)}<span>${esc(OSC.err)}</span></div>`;
  if (st.reboot_required) h += `<div class="banner warn">${icon("power", 15)}<span>${appH("m270")}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m271"), st.last_check ? fmtTime(st.last_check) + ` <span class="txt-faint">${ago(st.last_check)}</span>` : appH("m272")) +
    kvRow(appT("m273"), `<span class="mono">${esc(typeof (pkgs.length) === "number" ? appN(pkgs.length) : (pkgs.length))}</span>`) + `</div>`;
  if (OSC.busy) h += `<div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${appH("m275", { value: CMD_ZH[OSC.cmdType] || appT("m274") })}</div><div class="w-sub">${appH("m276")}</div></div><span class="spin">${icon("refresh", 16)}</span></div>`;
  if (!OSC.busy && OSC.result) {
    h += `<div class="banner ${OSC.result === "ok" ? "ok" : "err"}">${icon(OSC.result === "ok" ? "check" : "alert", 15)}<span>${appH("commandResult", { command: CMD_ZH[OSC.cmdType] || appT("m274"), result: appT(OSC.result === "ok" ? "m021" : "m277") })}</span></div>`;
    if (OSC.log) h += `<div class="log-box mb12">${esc(OSC.log)}</div>`;
  }
  h += `<div class="d-sec"><span class="lbl">${appH("m278")}</span>`;
  if (!pkgs.length) h += empty("check", st.last_check ? appT("m279") : appT("m280"), "", true);
  else {
    const allSel = pkgs.every(p => OSC.sel.has(p.name));
    // The host has no upgrade verb to select packages for, so its list carries no
    // checkboxes: a control with nothing to feed is worse than a shorter table.
    const host = isHostNode(OSC.id);
    const headCheck = host ? "" : `<th class="th-check"><label class="check"><input type="checkbox" data-change="os-pkg-all" ${allSel ? "checked" : ""} ${OSC.busy ? "disabled" : ""}><span class="box"></span></label></th>`;
    const rowCheck = p => host ? "" : `<td><label class="check"><input type="checkbox" data-change="os-pkg" data-name="${esc(p.name)}" ${OSC.sel.has(p.name) ? "checked" : ""} ${OSC.busy ? "disabled" : ""}><span class="box"></span></label></td>`;
    h += `<div class="tbl-wrap"><table class="tbl min0"><thead><tr>${headCheck}<th>${appH("m281")}</th><th>${appH("m282")}</th><th>${appH("m283")}</th></tr></thead><tbody>` +
      pkgs.map(p => `<tr>${rowCheck(p)}<td class="cell-mono">${esc(p.name)}</td><td class="cell-mono sub">${esc(p.current || "—")}</td><td class="cell-mono txt-ok">${esc(p.candidate || "—")}</td></tr>`).join("") +
      `</tbody></table></div>`;
  }
  h += `</div>`;
  return h;
}
function osFoot() {
  const n = OSC.sel.size;
  const check = `<button class="btn ghost" data-act="os-check" ${OSC.busy ? "disabled" : ""}>${icon("refresh", 15)} ${appH("m256")}</button><div class="spacer"></div>`;
  // On the server's own machine the upgrade is the operator's: the footer hands over the
  // command instead of a verb the server will refuse.
  if (isHostNode(OSC.id)) {
    const cmd = ((S.nodeSystem[OSC.id] || {}).packages || {}).upgrade_command || "";
    return cmd
      ? check + `<button class="btn primary" data-act="tc-copy-apt" data-id="${esc(OSC.id)}">${icon("copy", 15)} ${appH("osHostCopyCmd")}</button>`
      : check + `<div class="hint">${appH("osHostNoUpgrade")}</div>`;
  }
  return check + `<button class="btn primary" data-act="os-upgrade" ${OSC.busy || !n ? "disabled" : ""}>${icon("arrowUp", 15)} ${appH("m284", { count: n })}</button>`;
}
function isHostNode(id) { return (Array.isArray(S.nodes) ? S.nodes : []).some(n => n.node_id === id && n.local); }
async function runOsCommand(type) {
  if (OSC.busy) return;
  const packages = type === "os-upgrade" ? Array.from(OSC.sel) : [];
  if (type === "os-upgrade" && !packages.length) { toast(appT("m285"), "warn"); return; }
  if (type === "os-upgrade") {
    const ok = await confirmDlg({ title: appT("m286"), message: appT("m287", { id: OSC.id, count: appN(packages.length) }), okText: appT("m288"), danger: false });
    if (!ok) return;
  }
  OSC.busy = true; OSC.cmdType = type; OSC.result = ""; OSC.log = ""; OSC.err = ""; OSC.tries = 0; OSC.cmdId = "";
  repaintOs();
  try {
    const c = await api("POST", `/nodes/${enc(OSC.id)}/commands`, { type, params: { packages } });
    OSC.cmdId = (c && c.id) || "";
    poll("os:cmd", osPollCmd, 1500);
  } catch (e) {
    OSC.busy = false;
    OSC.err = e.status === 409 ? appT("m289") : e.message;
    repaintOs(); toast(OSC.err, "err");
  }
}
async function osPollCmd() {
  if (!osGuard() || !OSC.busy) { stopPoll("os:cmd"); return; }
  OSC.tries++;
  try {
    const cs = await api("GET", `/nodes/${enc(OSC.id)}/commands`);
    const list = Array.isArray(cs) ? cs : [];
    const c = list.find(x => x.id === OSC.cmdId) ||
      list.filter(x => x.type === OSC.cmdType).sort((a, b) => ts(b.created_at) - ts(a.created_at))[0];
    const st = cmdStatus(c);
    if (st === "ok" || st === "err") {
      stopPoll("os:cmd");
      OSC.busy = false; OSC.result = st;
      let log = (c && c.log) || "";
      if (!log && c && c.data) { try { log = JSON.stringify(typeof c.data === "string" ? JSON.parse(c.data) : c.data, null, 2); } catch (e) { log = String(c.data); } }
      OSC.log = log;
      if (st === "ok" && OSC.cmdType === "os-upgrade") OSC.sel.clear();
      try { OSC.state = await api("GET", `/nodes/${enc(OSC.id)}/osupdates`); OSC.err = ""; } catch (e) { /* 保留旧状态 */ }
      // A finished host check changes the copyable command's context too, so the block
      // beside it refreshes rather than staying on the pre-check answer.
      if (isHostNode(OSC.id)) { try { S.nodeSystem[OSC.id] = await api("GET", `/nodes/${enc(OSC.id)}/system`); } catch (e) { /* 保留旧值 */ } }
      repaintOs();
      toast(appT("commandResult", { command: CMD_ZH[OSC.cmdType] || appT("m274"), result: appT(st === "ok" ? "m033" : "m034") }), st === "ok" ? "ok" : "err");
      refreshCurrent();
    } else if (OSC.tries > 160) {
      stopPoll("os:cmd"); OSC.busy = false;
      OSC.err = appT("m290"); repaintOs();
    }
  } catch (e) { /* 瞬时错误，继续轮询 */ }
}

/* ================= NETDIAG ================= */
const NETC = { id: "", state: null, busy: false, cmdId: "", tries: 0, err: "" };
async function openNetDrawer(id) {
  NETC.id = id; NETC.state = null; NETC.busy = false; NETC.cmdId = ""; NETC.tries = 0; NETC.err = "";
  openDrawer(appH("m258"), esc(id), empty("wifi", appT("m291"), "", true), "", { ctx: { kind: "net", id }, back: { act: "node-open", id } });
  try { NETC.state = await api("GET", `/nodes/${enc(id)}/netdiag`); }
  catch (e) { NETC.err = e.message; }
  if (drawerCtx && drawerCtx.kind === "net" && drawerCtx.id === id) repaintNet();
}
function netGuard() { return drawerCtx && drawerCtx.kind === "net" && drawerCtx.id === NETC.id; }
function repaintNet() { if (!netGuard()) return; setDrawerBody(netBody()); setDrawerFoot(netFoot()); }
function netBody() {
  const st = NETC.state || {}; const rs = st.results || [];
  let h = "";
  if (NETC.err) h += `<div class="banner err">${icon("alert", 15)}<span>${esc(NETC.err)}</span></div>`;
  h += `<div class="kv mb12">` +
    kvRow(appT("m292"), st.at ? fmtTime(st.at) + ` <span class="txt-faint">${ago(st.at)}</span>` : appH("m293")) +
    kvRow(appT("m294"), `<span class="mono">${esc(typeof (rs.length) === "number" ? appN(rs.length) : (rs.length))}</span>`) + `</div>`;
  if (NETC.busy) h += `<div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${appH("m295")}</div><div class="w-sub">${appH("m296")}</div></div><span class="spin">${icon("refresh", 16)}</span></div>`;
  h += `<div class="d-sec"><span class="lbl">${appH("m297")}</span>`;
  if (!rs.length) h += empty("wifi", appT("m298"), "", true);
  else {
    h += `<div class="tbl-wrap"><table class="tbl min0"><thead><tr><th>${appH("m294")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th><th>${appH("m301")}</th></tr></thead><tbody>` +
      rs.map(r => `<tr><td>${esc(r.name || "—")}</td><td>${r.ok ? badge(appT("m302"), "ok") : badge(appT("m034"), "err")}</td><td class="cell-mono">${r.ms != null ? r.ms + " ms" : "—"}</td><td class="sub">${esc(r.detail || "—")}</td></tr>`).join("") +
      `</tbody></table></div>`;
  }
  h += `</div>`;
  return h;
}
function netFoot() {
  return `<div class="hint">${appH("m303")}</div><div class="spacer"></div>` +
    `<button class="btn cyan" data-act="net-run" ${NETC.busy ? "disabled" : ""}>${icon("activity", 15)} ${appH("m304")}</button>`;
}
async function runNetdiag() {
  if (NETC.busy) return;
  NETC.busy = true; NETC.err = ""; NETC.tries = 0; NETC.cmdId = "";
  repaintNet();
  try {
    const c = await api("POST", `/nodes/${enc(NETC.id)}/commands`, { type: "netdiag", params: {} });
    NETC.cmdId = (c && c.id) || "";
    poll("net:cmd", netPollCmd, 1500);
  } catch (e) { NETC.busy = false; NETC.err = e.message; repaintNet(); toast(e.message, "err"); }
}
async function netPollCmd() {
  if (!netGuard() || !NETC.busy) { stopPoll("net:cmd"); return; }
  NETC.tries++;
  try {
    const cs = await api("GET", `/nodes/${enc(NETC.id)}/commands`);
    const list = Array.isArray(cs) ? cs : [];
    const c = list.find(x => x.id === NETC.cmdId) ||
      list.filter(x => x.type === "netdiag").sort((a, b) => ts(b.created_at) - ts(a.created_at))[0];
    const st = cmdStatus(c);
    if (st === "ok" || st === "err") {
      stopPoll("net:cmd"); NETC.busy = false;
      try {
        NETC.state = await api("GET", `/nodes/${enc(NETC.id)}/netdiag`);
        NETC.err = st === "err" ? ((c && c.log) || appT("m305")) : "";
      } catch (e) { NETC.err = e.message; }
      repaintNet();
      toast(st === "ok" ? appT("m306") : appT("m307"), st === "ok" ? "ok" : "err");
    } else if (NETC.tries > 160) {
      stopPoll("net:cmd"); NETC.busy = false; NETC.err = appT("m308"); repaintNet();
    }
  } catch (e) { /* 瞬时错误，继续轮询 */ }
}

/* ================= CONSOLE ================= */
function openConsole(id) {
  const url = esc(`${API_BASE}/nodes/${enc(id)}/console/`);
  openModal(appH("m309", { id: shortId(id) }),
    `<div class="banner info mb12">${icon("terminal", 15)}<span>${appH("m310")}</span></div>` +
    `<iframe class="console-frame" src="${url}" title="${appH("m311")}" sandbox="allow-scripts allow-same-origin allow-forms"></iframe>`,
    `<a class="btn ghost" href="${url}" target="_blank" rel="noopener">${icon("external", 15)} ${appH("m312")}</a><div class="spacer"></div>` +
    `<button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
}

/* ================= NODE CONFIG ================= */
const CFG = { id: "", node: null, boms: [], license: null, apps: [], nodes: [], offline: 45, busy: false };
async function openConfig(id) {
  Object.assign(CFG, { id, node: null, boms: [], license: null, apps: [], nodes: [], offline: 45, busy: false });
  openModal(`${icon("sliders", 18)} ${appH("m313", { id: shortId(id) })}`, empty("refresh", appT("m314"), "", true), "");
  let n;
  try { n = await api("GET", `/nodes/${enc(id)}`); } catch (e) { closeModal(); toast(e.message, "err"); return; }
  CFG.node = n; CFG.offline = clamp(Number(n.offline_after) || 45, 15, 86400);
  const [boms, lic, apps, nodes] = await Promise.all([
    api("GET", "/boms?status=published").catch(() => []),
    readLicense().catch(() => null),
    api("GET", `/nodes/${enc(id)}/apps`).catch(() => []),
    readNodes().catch(() => [])
  ]);
  CFG.boms = Array.isArray(boms) ? boms : [];
  CFG.license = lic;
  CFG.apps = Array.isArray(apps) ? apps : (apps && apps.apps) || [];
  CFG.nodes = Array.isArray(nodes) ? nodes : [];
  if (!$(".modal") || CFG.id !== id) return;
  setModalBody(cfgBody()); setModalFoot(cfgFoot());
  paintCfgDrift(); paintCfgSeat();
}
function cfgBody() {
  const n = CFG.node;
  const pub = CFG.boms.filter(b => b.status === "published");
  const cur = n.bom_id ? `${n.bom_id}@${n.bom_version || 0}` : "";
  const bomOpts = [`<option value="" ${!cur ? "selected" : ""}>${appH("m315")}</option>`]
    .concat(pub.map(b => { const v = `${b.bom_id}@${b.version}`; return `<option value="${esc(v)}" ${v === cur ? "selected" : ""}>${esc(v)} · ${esc(b.role || appT("m316"))}</option>`; }));
  if (cur && !pub.some(b => `${b.bom_id}@${b.version}` === cur)) bomOpts.push(`<option value="${esc(cur)}" selected>${appH("m317", { value: cur })}</option>`);
  return `
  <div class="m-sec"><span class="lbl">${appH("m318")}</span>
    <div class="f-row">
      <div class="field"><label>${appH("m219")}</label><input id="cfg-alias" class="inp" maxlength="60" value="${esc(n.alias || "")}"></div>
      <div class="field"><label>${appH("m221")}</label><input id="cfg-group" class="inp" maxlength="40" value="${esc(n.group || "")}"></div>
    </div>
    <div class="field"><label>${appH("m226")}</label><input id="cfg-note" class="inp" maxlength="200" value="${esc(n.note || "")}"></div>
    <div class="field"><label>${appH("m319")}</label>
      <div class="stepper">
        <button class="step-btn" data-act="cfg-off" data-d="-15">−15</button>
        <span class="inp stepper-val" id="cfg-off-val">${esc(typeof (CFG.offline) === "number" ? appN(CFG.offline) : (CFG.offline))}s</span>
        <button class="step-btn" data-act="cfg-off" data-d="15">+15</button>
      </div>
      <div class="f-hint">${appH("m320")}</div>
    </div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m321")}</span>
    <div class="field"><select id="cfg-bom" class="inp" data-change="cfg-bom">${bomOpts.join("")}</select></div>
    <div id="cfg-drift"></div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m328")}</span>
    <div class="f-row mb12">
      <label class="switch"><input type="checkbox" id="cfg-pp" ${n.play_protect ? "checked" : ""}><span class="track"></span><span class="sw-lbl">${appH("m329")}</span></label>
      <label class="switch"><input type="checkbox" id="cfg-aos" ${n.auto_os_update ? "checked" : ""}><span class="track"></span><span class="sw-lbl">${appH("m330")}</span></label>
    </div>
    <div class="field"><label>${appH("m331")}</label><input id="cfg-win" class="inp mono" placeholder="${appH("m332")}" value="${esc(n.os_window || "")}"><div class="f-hint">${appH("m333")}</div></div>
  </div>
  <div class="m-sec"><span class="lbl">${appH("m334")}</span><div id="cfg-seat"></div></div>
  <div class="m-sec"><span class="lbl lbl-danger">${appH("m335")}</span>
    <div class="banner err">${icon("alert", 15)}<span>${appH("m336")}</span></div>
    <button class="btn danger" data-act="cfg-delete" data-id="${esc(n.node_id)}">${icon("trash", 15)} ${appH("m337")}</button>
  </div>`;
}
function cfgFoot() {
  return `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div>` +
    `<button class="btn primary" data-act="cfg-save" ${CFG.busy ? "disabled" : ""}>${icon("check", 15)} ${appH("m338")}</button>`;
}
function paintCfgDrift() {
  const el = $("#cfg-drift"); if (!el) return;
  const sel = val("cfg-bom");
  if (!sel) { el.innerHTML = `<div class="f-hint">${appH("m339")}</div>`; return; }
  const at = sel.lastIndexOf("@");
  const bid = sel.slice(0, at), bver = Number(sel.slice(at + 1)) || 0;
  const bom = CFG.boms.find(b => b.bom_id === bid && b.version === bver);
  const n = CFG.node;
  let h = "";
  if (n.bom_id === bid && (n.bom_version || 0) === bver) h += `<div class="banner ok">${icon("check", 15)}<span>${appH("m340")}</span></div>`;
  else if (n.bom_id) h += `<div class="banner warn">${icon("alert", 15)}<span>${appH("m341")} <span class="mono">${esc(n.bom_id)}@${n.bom_version || 0}</span> ${appH("m342")} <span class="mono">${esc(sel)}</span>${appH("m343")}</span></div>`;
  else h += `<div class="banner info">${icon("info", 15)}<span>${appH("m344")} <span class="mono">${esc(sel)}</span>${appH("m345")}</span></div>`;
  if (bom) {
    const want = new Map((bom.apps || []).map(a => [a.app_id, a.version || ""]));
    const have = new Map(CFG.apps.map(a => [a.app_id || a.id, a.version || ""]));
    const missing = [], mismatch = [], extra = [];
    for (const [id, v] of want) {
      if (!have.has(id)) missing.push(id + (v ? "@" + v : ""));
      else if (v && have.get(id) !== v) mismatch.push(`${id} ${have.get(id)} → ${v}`);
    }
    for (const [id] of have) if (!want.has(id)) extra.push(id);
    if (!missing.length && !mismatch.length && !extra.length) h += `<div class="f-hint txt-ok">${appH("m346")}</div>`;
    else {
      h += `<div class="f-hint">${appH("m347")}</div><div class="kv mt8">`;
      if (missing.length) h += kvRow(appT("m348"), missing.map(x => `<span class="mono txt-warn">${esc(x)}</span>`).join("、"));
      if (mismatch.length) h += kvRow(appT("m349"), mismatch.map(x => `<span class="mono txt-warn">${esc(x)}</span>`).join("、"));
      if (extra.length) h += kvRow(appT("m350"), extra.map(x => `<span class="mono txt-info">${esc(x)}</span>`).join("、"));
      h += `</div>`;
    }
  }
  el.innerHTML = h;
}
function paintCfgSeat() {
  const el = $("#cfg-seat"); if (!el) return;
  const n = CFG.node, lic = CFG.license;
  const used = CFG.nodes.filter(x => x.authorized).length;
  const builtin = Number(lic && lic.builtin_seats) || 3;
  const seats = Number(lic && lic.effective_seats) || builtin;
  const licensed = lic && lic.status === "activated";
  let h = "";
  if (!lic || lic.status === "none") h += `<div class="banner info">${icon("shield", 15)}<span>${appH("m353", { count: builtin })}</span><button class="btn violet xs" data-act="goto-keys">${appH("m354")}</button></div>`;
  else if (lic.status === "expired") h += `<div class="banner warn">${icon("alert", 15)}<span>${appH("m355", { count: builtin })}</span><button class="btn violet xs" data-act="goto-keys">${appH("m356")}</button></div>`;
  const pct = clamp(used / seats * 100, 0, 100);
  h += `<div class="seats"><div class="s-top"><span>${appH("m358")}${licensed ? "" : appH("m357")}</span><span class="mono">${esc(typeof (used) === "number" ? appN(used) : (used))} / ${esc(typeof (seats) === "number" ? appN(seats) : (seats))}</span></div><div class="seat-bar"><div class="seat-fill ${used > seats ? "over" : ""}" style="width:${pct}%"></div></div></div>`;
  if (used >= seats && !n.authorized) h += `<div class="f-hint txt-warn">${appH("m360")}${licensed ? "" : appH("m359")}。</div>`;
  h += `<div class="btn-row mt8">` +
    (n.authorized
      ? `${authBadge(n)}<button class="btn ghost sm" data-act="cfg-revoke" data-id="${esc(n.node_id)}">${icon("lock", 14)} ${appH("m361")}</button>`
      : `${authBadge(n)}<button class="btn primary sm" data-act="cfg-auth" data-id="${esc(n.node_id)}">${icon("unlock", 14)} ${appH("m362")}</button>`) +
    `</div>`;
  el.innerHTML = h;
}
function cfgOffStep(d) {
  CFG.offline = clamp(CFG.offline + d, 15, 86400);
  const el = $("#cfg-off-val"); if (el) el.textContent = appN(CFG.offline) + "s";
}
async function cfgAuth(revoke) {
  const id = CFG.id;
  try {
    await api("POST", `/nodes/${enc(id)}/${revoke ? "revoke" : "authorize"}`);
    CFG.node.authorized = !revoke;
    if (!revoke) CFG.node.authorized_at = Math.floor(Date.now() / 1000);
    paintCfgSeat(); toast(revoke ? appT("m363") : appT("m364"), "ok");
    refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
}
async function cfgSave() {
  if (CFG.busy) return;
  const alias = val("cfg-alias").trim();
  if (!alias) { toast(appT("m365"), "warn"); const el = $("#cfg-alias"); if (el) el.focus(); return; }
  const sel = val("cfg-bom");
  let bom_id = "", bom_version = 0;
  if (sel) { const at = sel.lastIndexOf("@"); bom_id = sel.slice(0, at); bom_version = Number(sel.slice(at + 1)) || 0; }
  const body = {
    alias, group: val("cfg-group").trim(), note: val("cfg-note").trim(),
    offline_after: CFG.offline, bom_id, bom_version,
    play_protect: checked("cfg-pp"), auto_os_update: checked("cfg-aos"), os_window: val("cfg-win").trim()
  };
  CFG.busy = true; setModalFoot(cfgFoot());
  try {
    await api("PATCH", `/nodes/${enc(CFG.id)}`, body);
    toast(appT("m366"), "ok");
    const id = CFG.id;
    closeModal();
    if (drawerCtx && drawerCtx.kind === "node" && drawerCtx.id === id) openNodeDrawer(id);
    await refreshCurrent();
  } catch (e) { toast(e.message, "err"); }
  finally { CFG.busy = false; if ($(".modal")) setModalFoot(cfgFoot()); }
}
async function cfgDelete() {
  const n = CFG.node; if (!n) return;
  const ok = await confirmDlg({ title: appT("m367"), message: appT("m368", { name: n.alias || n.node_id }), okText: appT("m205") });
  if (!ok) return;
  await deleteNodes([n.node_id]);
}
