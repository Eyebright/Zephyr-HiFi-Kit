"use strict";

let settingsTranslationIndex;
const settingsRenderedMessages = new Map();
function settingsTranslations() {
  if (!settingsTranslationIndex && typeof SETTINGS_I18N_ENTRIES !== "undefined") {
    const reverse = new Map();
    for (const [source, translations] of Object.entries(SETTINGS_I18N_ENTRIES)) {
      for (const text of [source, ...translations]) reverse.set(text, source);
    }
    const sources = Object.keys(SETTINGS_I18N_ENTRIES).filter(key => !key.includes("{")).sort((a, b) => b.length - a.length);
    settingsTranslationIndex = { reverse, pattern: new RegExp(sources.map(key => key.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|"), "g") };
  }
  return settingsTranslationIndex;
}
function settingsT(text, values) {
  const rendered = values === undefined ? settingsRenderedMessages.get(text) : null;
  const source = rendered?.source || settingsTranslations()?.reverse.get(text) || text;
  values = values || rendered?.values || {};
  const result = typeof I18n !== "undefined" && settingsTranslations()?.reverse.has(source)
    ? I18n.t("settings." + source, values)
    : String(source).replace(/\{(\w+)\}/g, (match, key) => Object.prototype.hasOwnProperty.call(values, key) ? String(values[key]) : match);
  if (Object.keys(values).length && settingsTranslations()?.reverse.has(source)) {
    if (settingsRenderedMessages.size >= 200) settingsRenderedMessages.delete(settingsRenderedMessages.keys().next().value);
    settingsRenderedMessages.set(result, { source, values });
  }
  return result;
}
// Interpolation values are data, not translation sources.
function settingsHTML(parts, ...values) {
  const index = settingsTranslations();
  return parts.reduce((html, part, i) => html + (index ? part.replace(index.pattern, source => esc(settingsT(source))) : part) + (i < values.length ? values[i] : ""), "");
}
function settingsToast(message, kind) { toast(settingsT(message), kind); }
function settingsBadge(label, kind) { return badge(settingsT(label), kind); }
function settingsNumber(value, options) { return typeof I18n !== "undefined" ? I18n.number(value, options) : Number(value).toLocaleString(); }
function settingsDate(value, options) { return typeof I18n !== "undefined" ? I18n.date(value, options) : new Date(value).toLocaleString(); }
function settingsTranslatedList(items, columns) {
  return items.map(item => {
    for (const column of columns) {
      const source = item[column];
      Object.defineProperty(item, column, { get: () => settingsT(source), enumerable: true });
    }
    return item;
  });
}

const SETTINGS = {
  section: "profile", session: null, sessionError: "", authBusy: false,
  epoch: 0, refreshSeq: 0, sessionSeq: 0, authSeq: 0, busy: new Set(), mounts: [], counts: new Map(),
  autoscan: null, autoscanError: "",
  maintenance: null, metadataPreview: null, metadataSeq: 0, albumRegroupPreview: null, albumRegroupSeq: 0, observer: null, pendingJump: ""
};
const SETTINGS_SECTIONS = settingsTranslatedList([
  ["profile", "管理员与偏好", "user"],
  ["folders", "音乐文件夹", "folder"],
  ["authorization", "授权信息", "shield"],
  ["maintenance", "备份与维护", "database"],
  ["about", "关于我们", "info"]
], [1]);
const SETTINGS_LEGACY_MANAGE = new Set([
  "lic-open", "lic-submit", "key-import", "key-import-submit", "key-trust", "node-auth", "node-revoke", "goto-add-node",
  "app-create", "app-create-submit", "app-upload", "app-import-local", "app-import-local-submit", "up-submit", "ver-ban",
  "bom-new", "bom-edit", "bom-import", "bom-import-submit", "bom-publish", "bom-rollback", "bom-save-ed", "bom-publish-ed",
  "bom-validate", "bom-validate-ed", "apt-src-add", "apt-src-del",
  "upd-check", "upd-apply", "upd-auto",
  "node-config", "node-os", "node-net", "node-console", "node-reboot", "node-shutdown", "cfg-save", "cfg-delete", "cfg-auth", "cfg-revoke",
  "play-stop", "play-pause", "queue-prev", "queue-next", "queue-jump", "queue-remove", "queue-clear", "track-enqueue-go"
]);

function settingsAdmin() { return SETTINGS.session?.authenticated === true; }
// Settings renders every section on one page; any section guard only requires
// the page to be mounted.
function settingsHere() { return S.view === "settings" && !!$("#settings-page"); }
function settingsNote(text, kind = "info") { return settingsHTML`<div class="settings-note ${esc(kind)}">${icon(kind === "err" || kind === "warn" ? "alert" : "info", 16)}<span data-settings-message="${esc(encodeURIComponent(text))}">${esc(settingsT(text))}</span></div>`; }
function settingsError(id, message) { const el = $("#" + id); if (el) el.innerHTML = message ? settingsNote(message, "err") : ""; }
// domId only exists where a script has to reach one specific button again, such as
// the per-source scan row; every other button is found by its data-act/data-id pair.
function settingsButton(action, label, opts = {}) {
  return settingsHTML`<button type="button" class="btn ${opts.className || "ghost sm"}"${opts.domId ? settingsHTML` id="${esc(opts.domId)}"` : ""} data-act="${esc(action)}"${opts.id ? settingsHTML` data-id="${esc(opts.id)}"` : ""}${opts.legacy ? settingsHTML` data-legacy="${esc(opts.legacy)}"` : ""}${opts.kind ? settingsHTML` data-kind="${esc(opts.kind)}"` : ""}${opts.admin ? " data-settings-admin" : ""}${opts.task ? settingsHTML` data-settings-task="${esc(opts.task)}"` : ""}${opts.blocked ? ' data-settings-blocked="true"' : ""}${opts.blocked || (opts.admin && !settingsAdmin()) || SETTINGS.busy.has(opts.task) ? " disabled" : ""}>${opts.icon ? icon(opts.icon, 14) : ""}${esc(settingsT(label))}</button>`;
}
function settingsRequireAdmin() {
  if (settingsAdmin()) return true;
  settingsToast("请先在设置页解锁管理员；只读浏览不受影响。", "warn");
  $("#settings-password")?.focus();
  return false;
}
function settingsLegacyManage(el) {
  return SETTINGS_LEGACY_MANAGE.has(el.dataset.act) || SETTINGS_LEGACY_MANAGE.has(el.dataset.change) || ["ver-lc", "tc-dev-act"].includes(el.dataset.change);
}
function settingsApplyAccess() {
  if (!settingsHere()) return;
  const roots = [$("#settings-page"), $("#modal-root"), $("#drawer-root")].filter(Boolean);
  for (const root of roots) {
    root.querySelectorAll("[data-settings-admin]").forEach(el => {
      const disabled = !settingsAdmin() || el.dataset.settingsBlocked === "true" || SETTINGS.busy.has(el.dataset.settingsTask);
      if (el.disabled !== disabled) el.disabled = disabled;
      const title = !settingsAdmin() ? settingsT("请先解锁管理员") : "";
      if (el.title !== title) el.title = title;
    });
    root.querySelectorAll("button[data-act], select[data-change], input[data-change='upd-auto']").forEach(el => {
      if (!settingsLegacyManage(el)) return;
      if (!settingsAdmin() && !el.disabled) {
        el.dataset.settingsLocked = "true";
        el.disabled = true;
        el.setAttribute("aria-description", settingsT("请先解锁管理员"));
      } else if (settingsAdmin() && el.dataset.settingsLocked === "true") {
        delete el.dataset.settingsLocked;
        el.disabled = false;
        el.removeAttribute("aria-description");
      }
    });
  }
}
function settingsObserve() {
  if (!SETTINGS.observer) SETTINGS.observer = new MutationObserver(settingsApplyAccess);
  SETTINGS.observer.disconnect();
  [$("#settings-page"), $("#modal-root"), $("#drawer-root")].filter(Boolean).forEach(el => SETTINGS.observer.observe(el, { childList: true, subtree: true }));
  settingsApplyAccess();
}
function shellSettings(languageOnly = false) {
  if (!languageOnly) { SETTINGS.epoch++; settingsInvalidateMetadata(false); }
  const section = SETTINGS_SECTIONS.find(x => x[0] === SETTINGS.section) || SETTINGS_SECTIONS[0];
  SETTINGS.section = section[0];
  const anchors = `<nav class="settings-anchors" aria-label="${esc(settingsT("设置分区"))}">${SETTINGS_SECTIONS.map(([id, name]) => `<button class="chip ${id === section[0] ? "active" : ""}" data-act="settings-anchor" data-anchor="${esc(id)}" aria-pressed="${id === section[0]}">${esc(name)}</button>`).join("")}</nav>`;
  const block = ([id, name, ic]) => settingsHTML`<section class="settings-block" id="settings-block-${id}"><header class="settings-section-heading"><h2>${icon(ic, 20)}${esc(name)}</h2></header><div id="settings-content-${id}">${settingsSectionShell(id)}</div></section>`;
  const blocks = SETTINGS_SECTIONS.map(([id, name, ic]) => block([id, name, ic])).join("");
  return settingsHTML`<div id="settings-page" class="settings-page">
    <header class="page-head"><div><span class="settings-eyebrow">Zephyr HiFi Kit / 设置</span><h1>设置</h1></div><div class="ph-actions">${settingsButton("settings-refresh", "刷新状态", { icon: "refresh" })}</div></header>
    <div class="settings-layout"><div class="settings-main"><section id="settings-admin" class="card settings-admin" aria-label="管理员解锁">${settingsNote("正在检查管理员会话…")}</section>
      ${anchors}
      <div id="settings-section-error" role="status" aria-live="polite"></div>
      ${blocks}
    </div></div></div>`;
}
function openSettings(section = "profile") {
  SETTINGS.section = SETTINGS_SECTIONS.some(x => x[0] === section) ? section : "profile";
  SETTINGS.pendingJump = SETTINGS.section;
  if (typeof experienceOpenSettings === "function") experienceOpenSettings();
  setView("settings");
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  if (SETTINGS.section !== "profile") {
    const jump = () => { if (SETTINGS.pendingJump === section) settingsAnchorsJump(section); };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(jump); else jump();
  }
}
function settingsAnchorsJump(id, smooth = true) {
  if (!SETTINGS_SECTIONS.some(x => x[0] === id)) return;
  SETTINGS.section = id;
  document.querySelectorAll("#settings-page .settings-anchors .chip").forEach(chip => {
    const active = chip.dataset.anchor === id;
    chip.classList.toggle("active", active);
    chip.setAttribute("aria-pressed", String(active));
  });
  const el = $("#settings-block-" + id);
  if (el && el.scrollIntoView) el.scrollIntoView({ behavior: smooth ? "smooth" : "auto", block: "start" });
}
// Scroll-spy keeps the anchor bar in sync while the single settings page scrolls.
let settingsSpyBound = false;
function settingsInitSpy() {
  if (settingsSpyBound) return;
  if (typeof window === "undefined" || typeof window.addEventListener !== "function") return;
  settingsSpyBound = true;
  let queued = false;
  window.addEventListener("scroll", () => {
    if (!settingsHere() || queued) return;
    queued = true;
    const run = () => { queued = false; settingsSyncSpy(); };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(run); else setTimeout(run, 16);
  }, { passive: true });
}
function settingsSyncSpy() {
  if (!settingsHere()) return;
  const blocks = SETTINGS_SECTIONS.map(([id]) => [id, $("#settings-block-" + id)]).filter(([, el]) => el && el.getBoundingClientRect);
  if (!blocks.length) return;
  let current = blocks[0][0];
  for (const [id, el] of blocks) {
    if (el.getBoundingClientRect().top <= 170) current = id;
  }
  if (current === SETTINGS.section) return;
  SETTINGS.section = current;
  document.querySelectorAll("#settings-page .settings-anchors .chip").forEach(chip => {
    const active = chip.dataset.anchor === current;
    chip.classList.toggle("active", active);
    chip.setAttribute("aria-pressed", String(active));
  });
}
function settingsSectionShell(id = SETTINGS.section) {
  switch (id) {
    case "profile": return typeof experienceProfileShell === "function" ? experienceProfileShell() : settingsNote("管理员资料界面尚未加载，请刷新页面。", "warn");
    // Play authorization lives inside the authorization block, but behind its own
    // host element: its five-second refresh must never rewrite the license cards.
    case "authorization": return settingsNote("公钥仅用于验签；签发私钥不生成、上传或导出。") + shellKeys() + settingsHTML`<div id="play-auth-host">${typeof playAuthShell === "function" ? playAuthShell() : settingsNote("播放授权界面尚未加载，请刷新页面。", "warn")}</div>`;
    case "maintenance": return settingsMaintenanceShell();
    case "about": return settingsAboutShell();
    default: return settingsFoldersShell();
  }
}
function settingsValidDisplayName(name) { return !!name && Array.from(name).length <= 40 && !/[\u0000-\u001f\u007f-\u009f]/.test(name); }
function settingsAuthFields(setup, prefix = "settings") {
  const disabled = SETTINGS.authBusy ? " disabled" : "";
  return settingsHTML`${setup ? settingsHTML`<label class="field" for="${prefix}-name"><span>管理员姓名 / 称呼</span><input class="inp" id="${prefix}-name" name="display_name" autocomplete="name" maxlength="80" required${disabled}></label>` : ""}<label class="field" for="${prefix}-password"><span>${esc(settingsT(setup ? "设置管理员密码（至少 12 字符）" : "管理员密码"))}</span><input class="inp" id="${prefix}-password" name="password" type="password" autocomplete="${setup ? "new-password" : "current-password"}"${setup ? ' minlength="12"' : ""} required${disabled}></label>${setup ? settingsHTML`<label class="field" for="${prefix}-password-confirm"><span>确认管理员密码</span><input class="inp" id="${prefix}-password-confirm" name="password_confirm" type="password" autocomplete="new-password" minlength="12" required${disabled}></label>` : ""}`;
}
function settingsPaintSession() {
  const el = $("#settings-admin"); if (!el) return;
  const session = SETTINGS.session, signature = JSON.stringify([session, SETTINGS.sessionError, SETTINGS.authBusy, typeof I18n !== "undefined" ? I18n.locale : "zh-CN"]);
  if (el.dataset.signature === signature) return;
  el.dataset.signature = signature;
  if (!session) {
    el.innerHTML = settingsHTML`<h3>${icon("lock", 17)} 管理员解锁</h3>${settingsNote(SETTINGS.sessionError || "正在检查管理员会话…", SETTINGS.sessionError ? "err" : "info")}${settingsButton("settings-session-refresh", "重新检查")}`;
    return;
  }
  if (session.authenticated) {
    el.innerHTML = settingsHTML`<div class="settings-card-head"><h3>${icon("unlock", 17)} 管理员已解锁</h3>${settingsBadge("会话已认证", "ok")}</div><p>离开共享电脑前请锁定。</p>${settingsNote("在服务端本机通过 localhost 打开控制台会自动解锁管理员，不会要求输入密码；其他设备需要管理员密码，或只在设置页授予播放配对。", "info")}${settingsButton("settings-logout", SETTINGS.authBusy ? "正在锁定…" : "锁定管理员", { blocked: SETTINGS.authBusy, icon: "lock" })}`;
    return;
  }
  const setup = !session.configured, canSubmit = session.secure_context && (!setup || session.can_setup);
  el.innerHTML = settingsHTML`<div class="settings-card-head"><h3>${icon("lock", 17)} 管理员解锁</h3>${settingsBadge("只读浏览", "warn")}</div>
    <p>${esc(settingsT(setup ? "首次必须在服务端本机 localhost 设置管理员密码，至少 12 个字符。远程访问不能完成首次设置。" : "输入管理员密码以解锁管理操作。"))}</p>
    ${!session.secure_context ? settingsNote("远程明文 HTTP 不能登录。请使用 HTTPS，或在服务端本机通过 localhost 访问。", "warn") : setup && !session.can_setup ? settingsNote("尚未设置密码，请先在服务端 localhost 完成首次设置。", "warn") : ""}
    ${canSubmit ? settingsHTML`<form data-settings-form="settings-auth-submit" class="settings-auth-form${setup ? " settings-setup-form" : ""}">${settingsAuthFields(setup)}${settingsButton("settings-auth-submit", SETTINGS.authBusy ? "正在验证…" : setup ? "设置并验证会话" : "解锁管理员", { className: "primary", blocked: SETTINGS.authBusy })}</form>` : ""}
    <div id="settings-auth-error" role="status" aria-live="polite"></div>`;
}
async function settingsRefreshSession(duringAuth = false) {
  if (SETTINGS.authBusy && !duringAuth) return SETTINGS.session;
  const seq = ++SETTINGS.sessionSeq;
  const wasAuthenticated = settingsAdmin();
  try {
    const session = await api("GET", "/settings/session");
    if (seq !== SETTINGS.sessionSeq) return;
    if (!session || !["configured", "authenticated", "can_setup", "secure_context"].every(k => typeof session[k] === "boolean")) throw new Error("管理员会话响应不完整");
    SETTINGS.session = session; SETTINGS.sessionError = "";
    if (wasAuthenticated !== settingsAdmin()) settingsInvalidateMetadata();
  } catch (e) {
    if (seq !== SETTINGS.sessionSeq) return;
    SETTINGS.session = null;
    settingsInvalidateMetadata();
    SETTINGS.sessionError = e.status === 404 ? "管理员接口尚不可用，请确认服务端已更新。" : "无法确认管理员会话，请检查连接后重试。";
  }
  if (settingsHere()) { settingsPaintSession(); settingsApplyAccess(); }
  // The playback gate depends on the fresh play/local flags, so it is evaluated
  // here rather than at each call site.
  if (typeof pairEvaluate === "function") pairEvaluate();
  if (typeof experienceSessionChanged === "function") experienceSessionChanged();
  return SETTINGS.session;
}
async function settingsAuthenticate(options = {}) {
  if (SETTINGS.authBusy) return false;
  const prefix = options.prefix === "onboarding" ? "onboarding" : "settings";
  const session = SETTINGS.session, input = $("#" + prefix + "-password");
  if (!input || !session || !session.secure_context || (!session.configured && !session.can_setup)) return false;
  const setup = !session.configured, name = $("#" + prefix + "-name")?.value.trim() || "";
  let password = input.value, confirmation = $("#" + prefix + "-password-confirm")?.value || "";
  input.value = "";
  const confirmInput = $("#" + prefix + "-password-confirm"); if (confirmInput) confirmInput.value = "";
  const fail = message => { settingsError(prefix + "-auth-error", message); settingsToast(message, "err"); };
  if (!password || (setup && (!settingsValidDisplayName(name) || Array.from(password).length < 12 || password !== confirmation))) {
    password = confirmation = ""; fail("首次设置需填写 1–40 字符姓名、至少 12 字符密码并保持两次密码一致；登录需填写密码。"); return false;
  }
  confirmation = "";
  const seq = ++SETTINGS.authSeq, epoch = SETTINGS.epoch, view = S.view;
  if (typeof experienceAuthenticationStarted === "function") experienceAuthenticationStarted();
  SETTINGS.sessionSeq++; // Invalidate any pre-login session read.
  settingsInvalidateMetadata();
  SETTINGS.authBusy = true; settingsPaintSession();
  if (typeof experienceApplyAccess === "function") experienceApplyAccess();
  let failure = "", authenticated = false;
  try {
    await api("POST", setup ? "/settings/setup" : "/settings/login", setup ? { display_name: name, password } : { password });
    password = "";
    await settingsRefreshSession(true);
    if (seq !== SETTINGS.authSeq) return false;
    authenticated = settingsAdmin();
    if (!authenticated) failure = "请求已完成，但未确认已认证会话。请检查浏览器 Cookie 设置，重新登录后继续。";
    if (authenticated && typeof experienceAuthenticated === "function") await experienceAuthenticated(setup, epoch === SETTINGS.epoch && view === S.view);
  } catch (e) {
    failure = e.status === 401 ? "密码不正确或会话未获授权。" : e.status === 403 ? "当前访问不允许登录或首次设置，请使用 HTTPS / 服务端 localhost。" : e.status === 429 ? "尝试次数过多，请稍后再试。" : "管理员验证或资料读取失败，请重新检查状态后继续。";
    if (seq === SETTINGS.authSeq) await settingsRefreshSession(true);
  } finally {
    password = "";
    if (seq === SETTINGS.authSeq) {
      SETTINGS.authBusy = false; settingsPaintSession(); settingsApplyAccess();
      if (typeof experienceApplyAccess === "function") experienceApplyAccess();
    }
  }
  if (seq !== SETTINGS.authSeq) return false;
  if (failure) { fail(failure); return false; }
  settingsToast("管理员会话已解锁", "ok");
  await refreshSettings();
  return authenticated;
}
async function settingsLogout() {
  if (SETTINGS.authBusy) return;
  SETTINGS.authSeq++; SETTINGS.sessionSeq++;
  settingsInvalidateMetadata();
  SETTINGS.authBusy = true;
  SETTINGS.session = SETTINGS.session ? { ...SETTINGS.session, authenticated: false } : null;
  settingsPaintMetadataOrganization();
  if (typeof experienceSessionChanged === "function") experienceSessionChanged(true);
  settingsPaintSession(); settingsApplyAccess();
  try {
    await api("POST", "/settings/logout", {});
    await settingsRefreshSession(true);
    if (SETTINGS.session && !settingsAdmin()) settingsToast("管理员已锁定", "ok");
    else throw new Error("会话未退出");
  } catch (e) {
    SETTINGS.sessionSeq++; SETTINGS.session = null;
    SETTINGS.sessionError = "锁定失败，无法确认服务端会话已退出，请重新检查并重试锁定。";
    settingsToast(SETTINGS.sessionError, "err");
  } finally {
    SETTINGS.authBusy = false; settingsPaintSession(); settingsApplyAccess(); settingsPaintAutoScan();
    if (typeof experienceSessionChanged === "function") experienceSessionChanged();
  }
}
async function settingsFailure(e, target) {
  if (e.status === 401) {
    SETTINGS.session = null;
    settingsInvalidateMetadata();
    await settingsRefreshSession();
  }
  const message = e.status === 401 ? "管理员会话已失效，请重新解锁后重试。" : e.message || "操作失败，请重试。";
  settingsError(target, message); settingsToast(message, "err");
}
async function refreshSettings() {
  if (!settingsHere()) return;
  settingsObserve();
  settingsInitSpy();
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.refreshSeq;
  const current = () => settingsHere() && epoch === SETTINGS.epoch && seq === SETTINGS.refreshSeq;
  await settingsRefreshSession();
  if (!current()) return;
  settingsError("settings-section-error", "");
  // Register before awaiting so a late response cannot restart a stopped view poll.
  poll("view:server-update", () => { if (settingsHere()) return refreshUpdateLive(); }, 4000);
  poll("view:playback", () => { if (settingsHere() && SETTINGS.section === "authorization" && $("#play-auth-host") && typeof refreshPlayGrants === "function" && !playAuthBusy()) return refreshPlayGrants(); }, 5000);
  const loaders = [
    () => typeof refreshExperienceProfile === "function" ? refreshExperienceProfile(current) : null,
    () => refreshKeys(),
    () => settingsRefreshFolders(current),
    () => settingsRefreshAutoScan(current),
    () => settingsRefreshMaintenance(current),
    () => $("#settings-content-about") ? refreshUpdate() : null,
    () => typeof refreshPlayGrants === "function" ? refreshPlayGrants(current) : null
  ];
  const results = await Promise.allSettled(loaders.map(async run => run()));
  if (!current()) return;
  const failed = results.find(r => r.status === "rejected");
  if (failed) await settingsFailure(failed.reason, "settings-section-error");
  if (current()) {
    settingsApplyAccess();
    if (SETTINGS.pendingJump) {
      const section = SETTINGS.pendingJump;
      SETTINGS.pendingJump = "";
      settingsAnchorsJump(section, false);
    }
  }
}

function settingsFoldersShell() {
  return settingsHTML`<section class="card"><h3>${icon("plus", 16)} 添加音乐源</h3><p>请输入服务端上的绝对目录。</p>
    <form data-settings-form="settings-local-add" class="settings-source-add"><fieldset data-settings-admin data-settings-task="local" ${settingsAdmin() ? "" : "disabled"}><label class="field" for="settings-local-path"><span>服务端绝对目录</span><input id="settings-local-path" class="inp mono" placeholder="例如 /srv/music 或 D:\\Music" required></label>${settingsButton("settings-local-add", "添加本地目录", { icon: "plus", admin: true, task: "local", className: "primary" })}</fieldset></form>
    <div class="settings-card-foot">${settingsButton("settings-nas-add", "添加 NAS 共享", { icon: "folder", admin: true })}</div><div id="settings-folder-error" role="status" aria-live="polite"></div></section>
    <section class="card"><div class="settings-card-head"><h3>已配置音乐源</h3><span id="settings-source-count" class="settings-small">正在读取…</span></div><div id="settings-sources">${settingsNote("正在读取音乐源…")}</div><div id="settings-count-note"></div><p class="settings-small">同一地址会复用索引；跨服务端请使用音乐 JSON 备份。</p></section>
    <section class="card"><h3>${icon("refresh", 16)} 自动增量扫描</h3><p>这里是自动增量扫描的总闸与默认值：未单独设置的源按此间隔补扫增量，单个源可在上方「已配置音乐源」卡片里改为不自动扫描或按自己的间隔扫描。总闸关闭时任何源都不会自动扫描，手动更新扫描始终可用。</p><div id="settings-autoscan-body">${settingsNote("正在读取自动增量扫描设置…")}</div><div id="settings-autoscan-error" role="status" aria-live="polite"></div></section>
    <section id="settings-folder-editor" class="card hidden" aria-label="编辑音乐源"></section>`;
}
function settingsMountKind(m) { return m.kind === "local" ? "local" : "smb"; }
function settingsMountLabel(m) { return settingsMountKind(m) === "local" ? m.target : settingsHTML`${m.host}/${m.share}`; }
async function settingsRefreshFolders(current) {
  const [mounts, browse] = await Promise.allSettled([
    api("GET", "/mounts"), api("GET", "/library/browse?category=folders&page_size=96")
  ]);
  if (!current()) return;
  if (mounts.status === "rejected") throw mounts.reason;
  if (!Array.isArray(mounts.value)) throw new Error("音乐源响应格式不正确");
  SETTINGS.mounts = mounts.value; S.mounts = mounts.value;
  SETTINGS.counts = new Map();
  if (browse.status === "fulfilled" && Array.isArray(browse.value?.items)) {
    const items = browse.value.items.slice();
    let partial = false;
    const pages = Math.ceil((Number(browse.value.total) || SETTINGS.mounts.length) / 96);
    for (let page = 2; page <= pages; page++) {
      try {
        const more = await api("GET", `/library/browse?category=folders&page_size=96&page=${page}`);
        if (!current()) return;
        if (Array.isArray(more?.items)) items.push(...more.items); else partial = true;
      } catch (e) { partial = true; }
    }
    if (!current()) return;
    for (const item of items) {
      if (item.kind === "source" && item.mount_id && typeof item.track_count === "number" && Number.isFinite(item.track_count) && item.track_count >= 0) SETTINGS.counts.set(item.mount_id, item.track_count);
    }
    const note = $("#settings-count-note"); if (note) note.innerHTML = partial ? settingsNote("部分源计数读取失败，以 — 标记；可刷新重试，不影响源管理。", "warn") : "";
  } else {
    const el = $("#settings-count-note"); if (el) el.innerHTML = settingsNote("目录曲目计数暂不可用，源管理仍可使用；不会退回全量曲目请求。", "warn");
  }
  settingsPaintSources();
}
function settingsPaintSources() {
  const el = $("#settings-sources"); if (!el) return;
  const archivedCount = SETTINGS.mounts.filter(m => m.status === "archived").length;
  const count = $("#settings-source-count"); if (count) count.textContent = settingsT("{configured} 个已配置 · {archived} 个保留索引", { configured: settingsNumber(SETTINGS.mounts.length - archivedCount), archived: settingsNumber(archivedCount) });
  if (!SETTINGS.mounts.length) { el.innerHTML = settingsNote("还没有音乐源。先添加本地目录或 NAS 共享，然后更新扫描。"); return; }
  el.innerHTML = settingsHTML`<div class="settings-source-list">${SETTINGS.mounts.map(m => {
    const local = settingsMountKind(m) === "local", mounted = m.status === "mounted", archived = m.status === "archived";
    const task = "mount:" + m.id, scanning = m.status === "scanning" || SETTINGS.scanWatch === m.id, busy = SETTINGS.busy.has(task) || scanning;
    const options = { id: m.id, admin: true, task, blocked: scanning };
    const status = scanning ? "扫描中" : archived ? "已移除 · 索引保留" : mounted ? local ? "可用" : "已挂载" : m.status === "unmounted" ? local ? "已停用" : "未挂载" : m.status === "error" ? "连接异常" : m.status || "未知";
    const scan = m.scan_result || {};
    const lastScan = Number.isFinite(m.last_scan) && m.last_scan > 0 ? settingsDate(m.last_scan * 1000, { dateStyle: "medium", timeStyle: "medium" }) : settingsT("尚无记录");
    return settingsHTML`<article class="settings-source"><div class="settings-source-top">${icon(local ? "folder" : "server", 20)}<div class="settings-source-title"><strong>${esc(local ? m.share || settingsMountLabel(m) : settingsMountLabel(m))}</strong><span class="mono">${esc(m.target || "—")}</span></div>${settingsBadge(local ? "本地目录" : "NAS / SMB", local ? "info" : "violet")}</div>
      <div class="settings-source-meta">${settingsBadge(busy ? "操作进行中" : status, busy ? "info" : mounted ? "ok" : "warn")}<span>${esc(SETTINGS.counts.has(m.id) ? settingsT("{count} 首已索引", { count: settingsNumber(SETTINGS.counts.get(m.id)) }) : settingsT("曲目数 —"))}</span>${local ? "" : settingsHTML`<span>SMB ${esc(m.version || "3.0")} · ${esc(settingsT(m.writable ? "可写" : "只读"))}</span>`}</div>
      <p class="settings-small">${esc(settingsT("上次成功扫描：{date}", { date: lastScan }))}${esc(m.last_scan > 0 ? settingsT(" · 新增 {added} / 更新 {updated} / 未变 {unchanged} / 缺失 {removed}", { added: settingsNumber(scan.added ?? 0), updated: settingsNumber(scan.updated ?? 0), unchanged: settingsNumber(scan.unchanged ?? 0), removed: settingsNumber(scan.removed ?? 0) }) : settingsT(" · 旧索引仍保留，首次更新会补齐文件指纹"))}</p>
      ${archived ? settingsHTML`<p class="settings-small">重新添加同一地址或连接即可复用索引；NAS 凭据已移除，需要认证时请先编辑源。</p>` : ""}
      ${m.detail ? settingsHTML`<p class="settings-source-detail">${esc(m.detail)}</p>` : ""}
      ${settingsAdmin() ? settingsMountScanRow(m) : ""}
      <div class="settings-source-actions">${settingsButton("settings-mount-action", scanning ? "扫描中…" : "更新扫描", { ...options, icon: "refresh", legacy: "lib-scan", blocked: scanning || !mounted })}
        ${settingsButton("settings-mount-action", "全量重扫…", { ...options, legacy: "lib-scan-full", blocked: scanning || !mounted })}
        ${settingsButton("settings-mount-action", archived ? "重新连接" : mounted ? local ? "停用目录" : "卸载共享" : local ? "启用目录" : "挂载共享", { ...options, legacy: mounted ? "lib-unmount" : "lib-mount" })}
        ${settingsButton("settings-mount-test", "连接检测", { ...options, blocked: scanning || (!local && !mounted) })}${settingsButton("settings-mount-edit", "编辑源", { ...options, icon: "edit" })}
        <span class="settings-source-danger">${archived ? "" : settingsButton("settings-mount-action", "移除并保留索引…", { ...options, legacy: "lib-archive" })}${settingsButton("settings-mount-action", "彻底删除索引…", { ...options, legacy: "lib-delete", className: "danger sm" })}</span></div><div id="scan-prog-${esc(m.id)}" class="settings-scan-prog" role="status"></div><div class="settings-test-result" data-settings-test-result="${esc(m.id)}" role="status"></div></article>`;
  }).join("")}</div>`;
  if (SETTINGS.scanWatch && SETTINGS.scanProgress) settingsPaintScanProg(SETTINGS.scanWatch, SETTINGS.scanProgress);
  settingsApplyAccess();
}
// settingsPaintScanProg renders the live scan bar/counters into a source row.
function settingsPaintScanProg(id, p) {
  const el = $("#scan-prog-" + id); if (!el) return;
  if (!p || (!p.running && p.phase !== "error")) { el.innerHTML = ""; return; }
  const pct = p.total_estimate > 0 ? Math.min(100, Math.round((p.walked / p.total_estimate) * 100)) : 0;
  const phase = { starting: "扫描准备中", walking: "遍历目录中", writing: "写入索引中", error: "扫描失败" }[p.phase] || p.phase;
  el.innerHTML = settingsHTML`<div class="scan-bar${p.total_estimate > 0 ? "" : " indet"}"><span style="width:${pct}%"></span></div>
    <p class="settings-small">${esc(settingsT(phase))} · ${esc(settingsT("已处理 {walked} / 约 {total}", { walked: settingsNumber(p.walked), total: settingsNumber(p.total_estimate) }))} · ${esc(settingsT("新增 {a} · 更新 {b} · 封面回填 {c}", { a: settingsNumber(p.added), b: settingsNumber(p.updated), c: settingsNumber(p.covers_filled) }))}${p.phase === "error" ? " · " + esc(p.error || "") : ""}</p>`;
}
// The automatic incremental scan is stored per field, so the card can show which
// layer last decided a value: a saved console setting or the server's startup
// configuration. The bounds mirror library.MinAutoScanMinutes/MaxAutoScanMinutes.
const AUTO_SCAN_MIN = 1, AUTO_SCAN_MAX = 43200;
// A source carries two own columns: the switch (-1 follows the global card, 0 never
// auto-scans, 1 asks for the schedule) and the interval (0 = the global one). They are
// edited as one row because the scheduler reads them as a pair, and a source taken out
// of the schedule keeps its interval so re-enabling it restores the old rhythm.
const AUTO_SCAN_MODES = [[-1, "跟随全局"], [0, "不自动扫描"], [1, "自动扫描"]];
const AUTO_SCAN_TOASTS = {
  "-1": "该音乐源已恢复跟随全局扫描设置。",
  "0": "该音乐源已退出自动扫描，手动更新扫描不受影响。",
  "1": "该音乐源会按自己的间隔自动扫描，仍受全局总闸约束。"
};
function settingsScanStored(m) {
  const mode = AUTO_SCAN_MODES.some(([value]) => value === m.auto_scan) ? m.auto_scan : -1;
  const minutes = Number.isFinite(m.scan_interval_min) && m.scan_interval_min > 0 ? m.scan_interval_min : 0;
  return { mode, minutes };
}
function settingsMountScanRow(m) {
  const stored = settingsScanStored(m), id = m.id;
  return settingsHTML`<form class="settings-source-scan" data-settings-form="settings-mount-scan-save" data-id="${esc(id)}"><fieldset data-settings-admin data-settings-task="scan:${esc(id)}">
    <label class="field" for="settings-scan-${esc(id)}-mode"><span>自动增量扫描</span><select class="inp" id="settings-scan-${esc(id)}-mode" data-id="${esc(id)}" data-change="settings-mount-scan">${AUTO_SCAN_MODES.map(([value, label]) => settingsHTML`<option value="${value}"${value === stored.mode ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select></label>
    <label class="field" for="settings-scan-${esc(id)}-interval"><span>间隔（分钟）</span><input class="inp" id="settings-scan-${esc(id)}-interval" data-id="${esc(id)}" data-change="settings-mount-scan" type="number" min="${AUTO_SCAN_MIN}" max="${AUTO_SCAN_MAX}" step="1" value="${stored.minutes || ""}" placeholder="留空跟随全局"></label>
    ${settingsButton("settings-mount-scan-save", "保存扫描设置", { id, domId: "settings-scan-" + id + "-save", admin: true, task: "scan:" + id, blocked: true })}</fieldset></form>
  <div id="settings-scan-error-${esc(id)}" role="status"></div>`;
}
function settingsScanRead(id) {
  const mode = Number($("#settings-scan-" + id + "-mode")?.value);
  const raw = String($("#settings-scan-" + id + "-interval")?.value ?? "").trim();
  const minutes = raw === "" ? 0 : Number(raw);
  return {
    mode, minutes,
    modeValid: AUTO_SCAN_MODES.some(([value]) => value === mode),
    intervalValid: raw === "" || (Number.isInteger(minutes) && minutes >= AUTO_SCAN_MIN && minutes <= AUTO_SCAN_MAX)
  };
}
// The row writes only through its own button, so the button is the guard: it stays
// blocked while the interval is out of range or nothing was changed. The interval is
// greyed rather than cleared for a source that never auto-scans, because clearing it
// would store 0 and quietly reset a rhythm the operator set.
function settingsScanSync(id) {
  const m = SETTINGS.mounts.find(x => x.id === id); if (!m) return;
  const read = settingsScanRead(id), stored = settingsScanStored(m);
  const interval = $("#settings-scan-" + id + "-interval"), save = $("#settings-scan-" + id + "-save");
  if (interval) interval.disabled = read.modeValid && read.mode === 0;
  if (!save) return;
  const blocked = !read.modeValid || !read.intervalValid || SETTINGS.busy.has("scan:" + id) ||
    (read.mode === stored.mode && read.minutes === stored.minutes);
  if (blocked) save.dataset.settingsBlocked = "true"; else delete save.dataset.settingsBlocked;
  save.disabled = blocked || !settingsAdmin();
}
// PATCH replaces the whole editable record, so the row echoes the source's identity
// back unchanged — a blank password keeps the stored credential, which never travels
// to the browser — and states both scan columns explicitly. Leaving them out means
// "keep what is stored", which cannot express "follow the global card again".
function settingsScanBody(m, read) {
  const base = settingsMountKind(m) === "local"
    ? { kind: "local", path: m.target, share: m.share || "", text_encoding: m.text_encoding || "auto" }
    : { kind: "smb", host: m.host, share: m.share, username: m.username || "", password: "", domain: m.domain || "", version: m.version || "3.0", text_encoding: m.text_encoding || "auto", writable: !!m.writable };
  return Object.assign(base, { auto_scan: read.mode, scan_interval_min: read.minutes });
}
async function settingsSaveMountScan(id) {
  const m = SETTINGS.mounts.find(x => x.id === id), task = "scan:" + id, errorId = "settings-scan-error-" + id;
  if (!m || SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;
  const read = settingsScanRead(id);
  if (!read.modeValid) { settingsError(errorId, "请选择自动扫描方式。"); return; }
  if (!read.intervalValid) {
    settingsError(errorId, settingsT("扫描间隔须为 {min} 至 {max} 分钟的整数，或留空跟随全局间隔。", { min: settingsNumber(AUTO_SCAN_MIN), max: settingsNumber(AUTO_SCAN_MAX) }));
    $("#settings-scan-" + id + "-interval")?.focus?.();
    return;
  }
  settingsError(errorId, "");
  SETTINGS.busy.add(task); settingsApplyAccess();
  try {
    const next = await api("PATCH", `/mounts/${enc(id)}`, settingsScanBody(m, read));
    if (!next || next.id !== id) throw new Error("自动扫描设置未返回确认，请刷新后重试。");
    SETTINGS.mounts = SETTINGS.mounts.map(x => x.id === id ? next : x); S.mounts = SETTINGS.mounts;
    settingsToast(AUTO_SCAN_TOASTS[String(read.mode)], "ok");
    settingsPaintSources();
  } catch (e) { await settingsFailure(e, errorId); }
  finally { SETTINGS.busy.delete(task); settingsApplyAccess(); }
}
function settingsAutoScanState(s) {
  if (!s || typeof s.enabled !== "boolean" || !Number.isFinite(Number(s.interval_minutes))) return null;
  return { enabled: s.enabled, interval_minutes: Math.trunc(Number(s.interval_minutes)), source: s.source === "settings" ? "settings" : "config" };
}
function settingsPaintAutoScan() {
  const el = $("#settings-autoscan-body"); if (!el) return;
  if (!settingsAdmin()) { SETTINGS.autoscan = null; el.innerHTML = settingsNote("解锁管理员后可查看并调整自动增量扫描。"); return; }
  if (SETTINGS.autoscanError) { el.innerHTML = settingsNote(SETTINGS.autoscanError, "err"); return; }
  const s = SETTINGS.autoscan;
  if (!s) { el.innerHTML = settingsNote("正在读取自动增量扫描设置…"); return; }
  const origin = s.source === "settings" ? "当前数值来自设置页保存。" : "当前数值来自服务端启动配置，修改后以设置页为准。";
  el.innerHTML = settingsHTML`<form data-settings-form="settings-autoscan-save"><fieldset data-settings-admin data-settings-task="autoscan">
    <label class="switch mb12"><input type="checkbox" id="settings-autoscan-enabled"${s.enabled ? " checked" : ""}><span class="track"></span><span class="sw-lbl">启用自动增量扫描</span></label>
    <div class="settings-form-grid"><label class="field" for="settings-autoscan-interval"><span>扫描间隔（分钟）</span><input id="settings-autoscan-interval" class="inp" type="number" min="${AUTO_SCAN_MIN}" max="${AUTO_SCAN_MAX}" step="1" value="${esc(String(s.interval_minutes))}"></label></div>
    <div class="f-hint">${esc(settingsT(origin))} ${esc(settingsT("可设 1 至 43200 分钟。保存后立即生效，无需重启服务端；关闭时正在进行的定时扫描也会停止。"))} ${esc(settingsT("单个音乐源若设置了自有间隔，以该源为准。"))}</div>
    <div class="settings-card-foot">${settingsButton("settings-autoscan-save", "保存扫描设置", { admin: true, task: "autoscan", className: "primary", icon: "check" })}${s.source === "settings" ? settingsButton("settings-autoscan-reset", "恢复启动配置", { admin: true, task: "autoscan" }) : ""}</div>
  </fieldset></form>`;
  settingsApplyAccess();
}
async function settingsRefreshAutoScan(current) {
  if (!settingsAdmin()) { SETTINGS.autoscan = null; SETTINGS.autoscanError = ""; settingsPaintAutoScan(); return; }
  try {
    const s = settingsAutoScanState(await api("GET", "/settings/autoscan"));
    if (!current()) return;
    if (!s) throw new Error("unexpected autoscan payload");
    SETTINGS.autoscan = s; SETTINGS.autoscanError = "";
  } catch (e) {
    if (!current()) return;
    SETTINGS.autoscan = null;
    SETTINGS.autoscanError = e.status === 401 ? "管理员会话已失效，请重新解锁后查看自动扫描设置。" : "无法读取自动增量扫描设置，音乐目录仍按上次生效的配置扫描，请稍后重试。";
  }
  settingsPaintAutoScan();
}
async function settingsSaveAutoScan() {
  const current = SETTINGS.autoscan;
  if (!current || SETTINGS.busy.has("autoscan") || !settingsRequireAdmin()) return;
  const enabled = $("#settings-autoscan-enabled"), minutes = $("#settings-autoscan-interval");
  const interval = Number(minutes?.value);
  if (!Number.isInteger(interval) || interval < AUTO_SCAN_MIN || interval > AUTO_SCAN_MAX) {
    settingsError("settings-autoscan-error", settingsT("扫描间隔须为 {min} 至 {max} 分钟的整数。", { min: settingsNumber(AUTO_SCAN_MIN), max: settingsNumber(AUTO_SCAN_MAX) }));
    minutes?.focus();
    return;
  }
  settingsError("settings-autoscan-error", "");
  SETTINGS.busy.add("autoscan"); settingsApplyAccess();
  try {
    const next = settingsAutoScanState(await api("PATCH", "/settings/autoscan", { enabled: Boolean(enabled?.checked), interval_minutes: interval }));
    if (!next) throw new Error("unexpected autoscan response");
    SETTINGS.autoscan = next;
    settingsToast(next.enabled ? "自动增量扫描设置已保存，调度立即按新间隔计时。" : "自动增量扫描已关闭，正在进行的定时扫描也会停止。", "ok");
  } catch (e) { await settingsFailure(e, "settings-autoscan-error"); }
  finally { SETTINGS.busy.delete("autoscan"); settingsPaintAutoScan(); }
}
async function settingsResetAutoScan() {
  if (!SETTINGS.autoscan || SETTINGS.busy.has("autoscan") || !settingsRequireAdmin()) return;
  settingsError("settings-autoscan-error", "");
  SETTINGS.busy.add("autoscan"); settingsApplyAccess();
  try {
    const next = settingsAutoScanState(await api("PATCH", "/settings/autoscan", { reset: true }));
    if (!next) throw new Error("unexpected autoscan response");
    SETTINGS.autoscan = next;
    settingsToast("已恢复服务端启动配置的扫描设置。", "ok");
  } catch (e) { await settingsFailure(e, "settings-autoscan-error"); }
  finally { SETTINGS.busy.delete("autoscan"); settingsPaintAutoScan(); }
}
function settingsAbsolutePath(path) { return /^(?:\/(?!\/)|[a-z]:[\\/]|\\\\[^\\]+\\[^\\]+)/i.test(path); }
async function settingsLocalAdd() {
  const input = $("#settings-local-path");
  if (!input || SETTINGS.busy.has("local") || !settingsRequireAdmin()) return;
  const path = input.value.trim();
  if (!settingsAbsolutePath(path)) { settingsError("settings-folder-error", "请输入服务端绝对目录，如 /srv/music 或 D:\\Music；不要填写浏览器本机的相对路径。"); return; }
  SETTINGS.busy.add("local"); settingsApplyAccess(); settingsError("settings-folder-error", "");
  try {
    const result = await api("POST", "/mounts", { kind: "local", path });
    input.value = ""; settingsToast(result?.reused ? "已复用同源索引；启用后只需更新扫描，无需重新建立曲库。" : "本地音乐源已添加，请先启用目录再更新扫描。", "ok"); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-folder-error"); }
  finally { SETTINGS.busy.delete("local"); settingsApplyAccess(); }
}
async function settingsMountAction(ds) {
  if (!["lib-scan", "lib-scan-full", "lib-mount", "lib-unmount", "lib-archive", "lib-delete"].includes(ds.legacy) || !settingsRequireAdmin()) return;
  const task = "mount:" + ds.id;
  if (SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task); settingsPaintSources();
  try { await ACT[ds.legacy]({ id: ds.id }); }
  finally { SETTINGS.busy.delete(task); if (settingsHere("folders")) await refreshSettings(); }
}
async function settingsMountTest(id) {
  const task = "mount:" + id;
  if (SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;
  SETTINGS.busy.add(task); settingsApplyAccess();
  try {
    const result = await api("POST", `/mounts/${enc(id)}/test`, {});
    if (result?.id !== id) throw new Error("连接检测未返回成功确认，请刷新后重试。");
    const target = Array.from(document.querySelectorAll("[data-settings-test-result]")).find(el => el.dataset.settingsTestResult === id);
    const message = "目录可读取；未更改挂载或扫描状态。";
    if (target) target.innerHTML = settingsNote(message);
    settingsToast("连接检测请求已完成", "ok");
  } catch (e) { await settingsFailure(e, "settings-folder-error"); }
  finally { SETTINGS.busy.delete(task); settingsApplyAccess(); }
}
function settingsEditMount(id, languageOnly = false) {
  if (!languageOnly && (!settingsRequireAdmin() || SETTINGS.busy.has("mount:" + id))) return;
  const mount = SETTINGS.mounts.find(m => m.id === id), el = $("#settings-folder-editor");
  if (!mount || !el) return;
  const local = settingsMountKind(mount) === "local";
  const field = (name, label, value = "", type = "text") => settingsHTML`<label class="field" for="settings-edit-${name}"><span>${esc(settingsT(label))}</span><input id="settings-edit-${name}" class="inp" type="${type}"${type === "password" ? ' autocomplete="new-password"' : settingsHTML` value="${esc(value)}"`}></label>`;
  const encoding = mount.text_encoding || "auto";
  const encodingField = settingsHTML`<label class="field" for="settings-edit-encoding"><span>${esc(settingsT("标签/文件名编码"))}</span><select class="inp" id="settings-edit-encoding">${[["auto", "自动（推荐）"], ["utf-8", "UTF-8"], ["gbk", "简体中文（GBK）"], ["big5", "繁体中文（Big5）"], ["shift_jis", "日文（Shift-JIS）"], ["windows-1251", "俄文（Windows-1251）"]].map(([v, label]) => settingsHTML`<option value="${v}"${v === encoding ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("编码变更后请执行全量重扫以更新已索引的元数据。"))}</div></label>`;
  el.classList.remove("hidden");
  el.innerHTML = settingsHTML`<div class="settings-card-head"><h3>${esc(settingsT("编辑{source}", { source: settingsT(local ? "本地目录" : " NAS 共享") }))}</h3>${settingsButton("settings-mount-edit-cancel", "关闭")}</div><p>更换位置请添加新源并重扫；修改 NAS 凭据前请先卸载。密码留空保留。</p><form data-settings-form="settings-mount-save" data-id="${esc(id)}"><fieldset data-settings-admin data-settings-task="edit:${esc(id)}"><div class="settings-form-grid">${local ? field("path", "服务端绝对目录（位置不可修改）", mount.target) + field("label", "音乐源名称", mount.share) : field("host", "主机", mount.host) + field("share", "共享名", mount.share) + field("username", "用户名（空为 guest）", mount.username) + field("password", "密码（留空保留）", "", "password") + field("domain", "域", mount.domain) + settingsHTML`<label class="field" for="settings-edit-version"><span>SMB 版本</span><select class="inp" id="settings-edit-version">${["3.0", "3.1.1", "2.1", "2.0", "1.0"].map(v => settingsHTML`<option${v === (mount.version || "3.0") ? " selected" : ""}>${v}</option>`).join("")}</select></label>`}${encodingField}</div>${local ? "" : settingsHTML`<label class="settings-checkbox"><input id="settings-edit-writable" type="checkbox" ${mount.writable ? "checked" : ""}>允许写入共享（曲库仅读取；默认只读）</label>`}<div id="settings-edit-error" role="status"></div>${settingsButton("settings-mount-save", "保存音乐源", { id, admin: true, task: "edit:" + id, className: "primary", icon: "check" })}</fieldset></form>`;
  for (const id of ["settings-edit-path", "settings-edit-host", "settings-edit-share"]) { const input = $("#" + id); if (input) input.readOnly = true; }
  settingsApplyAccess();
  if (!languageOnly) { el.scrollIntoView({ behavior: "smooth", block: "nearest" }); $(local ? "#settings-edit-label" : "#settings-edit-username")?.focus(); }
}
async function settingsSaveMount(id) {
  const mount = SETTINGS.mounts.find(m => m.id === id), task = "edit:" + id;
  if (!mount || SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;
  const local = settingsMountKind(mount) === "local", read = key => $("#settings-edit-" + key)?.value || "";
  const encoding = read("encoding");
  const body = local ? { kind: "local", path: read("path").trim(), share: read("label").trim(), text_encoding: encoding } : { kind: "smb", host: read("host").trim(), share: read("share").trim(), username: read("username").trim(), password: read("password"), domain: read("domain").trim(), version: read("version"), text_encoding: encoding, writable: !!$("#settings-edit-writable")?.checked };
  const password = $("#settings-edit-password"); if (password) password.value = "";
  if ((local && !settingsAbsolutePath(body.path)) || (!local && (!body.host || !body.share || /[/\\\s]/.test(body.host + body.share)))) {
    if (!local) body.password = "";
    settingsError("settings-edit-error", local ? "请输入服务端绝对目录。" : "请填写主机及单段共享名，不能包含斜杠或空格。"); return;
  }
  SETTINGS.busy.add(task); settingsApplyAccess(); settingsError("settings-edit-error", "");
  try {
    await api("PATCH", `/mounts/${enc(id)}`, body);
    settingsToast("音乐源配置已保存。", "ok");
    settingsCloseEditor(); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-edit-error"); }
  finally { if (!local) body.password = ""; SETTINGS.busy.delete(task); settingsApplyAccess(); }
}
function settingsCloseEditor() {
  const el = $("#settings-folder-editor"); if (el) { el.innerHTML = ""; el.classList.add("hidden"); }
}

function settingsAboutShell() {
  const components = [
    ["QPlay", "当前尚未提供 QPlay 组件，不包含腾讯官方实现。"],
    ["MPD", "Music Player Daemon 开源项目，可从项目公开发布或 Linux APT 软件源获取。"],
    ["AirPlay", "shairport-sync / nqptp 开源项目，AirPlay 1 / AirPlay 2 接收端（RAOP），可从项目公开发布或支持的软件源获取。"],
    ["UPnP / OpenHome", "upmpdcli、MPD 开源项目，可从项目公开发布或 Linux APT 软件源获取。"],
    ["UPnP/DLNA 渲染", "gmrender-resurrect 开源项目，支持到 24/192 hi-res；bookworm 无现成包，需自备预编译包或源码构建。"],
    ["Roon Bridge", "Roon Labs 厂商组件，RAAT 端点；公开获取渠道为厂商官方发布，非开源，受厂商许可约束；经签名本地包导入安装。"],
    ["HQPlayer NAA", "Signalyst networkaudiod 厂商组件，公开获取渠道为厂商官方发布；非开源，受厂商许可约束。"],
    ["Spotify Connect", "librespot 开源项目，可由 moode 软件源或自备构建获取；运行后可被 Spotify App 发现。"],
    ["LMS / Squeezebox", "Squeezelite 开源项目，可从 Linux APT 软件源获取。"],
    ["多房间同步", "Snapcast（snapclient）开源项目，可从 Linux APT 软件源获取；与 snapserver 时间同步。"],
    ["Qobuz Connect", "qbzd 厂商组件，bit-perfect 端点；公开获取渠道为厂商官方发布，非开源，受厂商许可约束；经签名本地包导入安装。"],
    ["ZAT", "Zephyr HiFi Kit 自有音频传输实现，随本项目源代码公开，采用 AGPL-3.0 许可。"]
  ];
  return settingsHTML`<section class="card"><h3>${icon("music", 17)} Zephyr HiFi Kit</h3><p>和风HiFi音乐播放套件</p>
      <p>${esc(settingsT("只为{name} 如沐和风，让音乐随心而动！", { name: settingsGreetName() }))}</p>
      <p><a href="https://www.zephyr.hk" target="_blank" rel="noopener noreferrer">官方网站</a> · <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit" target="_blank" rel="noopener noreferrer">源代码仓库</a></p>
      <div class="settings-about-update" id="upd-body" data-update-scope="server" role="region" aria-label="${esc(settingsT("服务端自升级"))}"><div id="upd-server"></div></div></section>
    <section class="card" aria-labelledby="settings-component-title"><h3 id="settings-component-title">${icon("speaker", 17)} 组件来源与获取渠道</h3><dl class="settings-component-list">${components.map(([name, source]) => settingsHTML`<div><dt>${esc(settingsT(name))}</dt><dd>${esc(settingsT(source))}</dd></div>`).join("")}</dl></section>
    <section class="card" aria-labelledby="settings-plugin-title"><h3 id="settings-plugin-title">${icon("box", 17)} 智能体插件（MCP）</h3><p>${esc(settingsT("hifihub-player 把本服务端封装为 MCP 服务，供外部智能体检索曲库并控制播放，共 21 个工具：终端与播放设备、队列与播放模式、音量、跳转、每设备均衡与曲库检索。"))}</p><p>${esc(settingsT("插件版本独立于服务端版本号；安装包与服务端同版本发布。"))}</p><dl class="settings-component-list">${[["Windows amd64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-windows-amd64.zip"], ["Linux amd64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-linux-amd64.zip"], ["Linux arm64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-linux-arm64.zip"]].map(([platform, asset]) => settingsHTML`<div><dt>${esc(platform)}</dt><dd class="mono">${esc(asset)}</dd></div>`).join("")}</dl><p>${esc(settingsT("解压后把 hifihub-player 目录放入智能体的插件目录即可；包内 .mcp.json 已按平台指向对应可执行文件，并附 SHA256SUMS 供自校验。"))}</p><p>${esc(settingsT("默认连接本机 http://127.0.0.1:8080 并自动取得管理会话；远程部署需自行设置 HIFIHUB_BASE_URL 与 HIFIHUB_SESSION_COOKIE。"))}</p><p class="settings-small">${esc(settingsT("若当前版本的下载页尚无该资产，可用 sh scripts/build-plugin.sh 从源码构建。"))}</p><p><a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/releases/latest" target="_blank" rel="noopener noreferrer">${esc(settingsT("下载与校验和"))}</a> · <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/tree/main/plugins/hifihub-player" target="_blank" rel="noopener noreferrer">${esc(settingsT("插件说明与源码"))}</a></p></section>
    <section class="card settings-disclaimer" aria-labelledby="settings-disclaimer-title"><h3 id="settings-disclaimer-title">${icon("info", 17)} 免责声明</h3><ul class="settings-disclaimer-list">
      <li><strong>许可与归属：</strong>本项目采用 <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/blob/main/LICENSE" target="_blank" rel="noopener noreferrer">GNU AGPL-3.0 许可</a>，允许商业使用，通过网络提供服务时须同时提供对应源码，复制或分发时须保留版权声明及许可声明。第三方组件遵循各自许可，项目、产品名、协议名及商标归各自权利人所有。</li>
      <li><strong>非官方关联：</strong>名称引用仅用于说明来源与兼容性，不表示获得 Apple、腾讯、Signalyst 或其他权利人的官方授权、认证、背书或合作。</li>
      <li><strong>支持边界：</strong>列出来源不表示任何服务已安装或正在运行，也不保证所有协议能力可用；实际支持取决于组件版本、构建、设备与配置。</li>
      <li><strong>无担保与责任限制：</strong>在适用法律允许的范围内，软件按“原样”提供，不作任何明示或默示保证；作者及版权持有人不承担因使用软件产生的索赔、损害或其他责任。</li>
      <li><strong>合法使用：</strong>公开可获取不等于开源或可自由再分发；请遵守组件许可及适用法律，仅使用合法授权的音源与服务，并自行妥善备份数据。</li>
    </ul><p class="settings-small">Copyright (c) 2026 Zephyr HiFi Kit contributors</p></section>`;
}
// The about card greets the administrator by the name they chose on the profile
// step; the server version is reported by the self-update block in the same card.
function settingsGreetName() {
  const name = typeof XP !== "undefined" ? XP.profile?.display_name?.trim() : "";
  return name || settingsT("你");
}

function settingsMaintenanceShell() {
  return settingsHTML`<section class="card"><h3>音乐数据概况</h3><div id="settings-maintenance-counts" class="settings-count-grid">${settingsNote("解锁管理员后读取维护统计。")}</div></section>
    <section class="card"><h3>${icon("edit", 17)} ${settingsT("音乐分类整理")}</h3><p>${settingsT("只补齐曲库标签，不修改音频，不联网识别。")}</p><div class="settings-maintenance-row"><div><strong>${settingsT("未分类曲目整理")}</strong><p>${settingsT("预览专辑分组与未识别曲目；确认后回填。")}</p></div><span class="acts">${settingsButton("metadata-preview", "只读预览", { admin: true, task: "maintenance", icon: "eye" })}${settingsHTML`<button id="metadata-apply" type="button" class="btn danger sm" data-act="metadata-apply" data-settings-admin data-settings-task="maintenance" disabled>${settingsT("按预览整理…")}</button>`}</span></div><div id="metadata-organization-note" class="settings-small" role="status" aria-live="polite">${settingsT("先预览，确认后才会修改曲库。")}</div></section>
    <section class="card"><h3>${icon("edit", 17)} ${settingsT("专辑重新分组")}</h3><p>${settingsT("按每张专辑的艺术家合并合辑卡片，只更新曲库分组，不修改音频或原始标签。")}</p><div class="settings-maintenance-row"><div><strong>${settingsT("合辑专辑分组回填")}</strong><p>${settingsT("先预览卡片数量变化；确认后回填，并同步收藏。")}</p></div><span class="acts">${settingsButton("album-regroup-preview", "预览重新分组", { admin: true, task: "maintenance", icon: "eye" })}<button id="album-regroup-apply" type="button" class="btn danger sm" data-act="album-regroup-apply" data-settings-admin data-settings-task="maintenance" data-settings-blocked="true" disabled>${settingsT("重新分组专辑…")}</button></span></div><div id="album-regroup-note" class="settings-small" role="status" aria-live="polite">${settingsT("先预览，确认后才会修改曲库。")}</div></section>
    <section class="card"><h3>${icon("edit", 17)} 标签编码修复</h3><div class="settings-maintenance-row"><div><strong>乱码标签回填</strong><p>仅修改损坏字段，原音频与曲目 ID 不变。</p></div><span class="acts">${settingsButton("text-repair-preview", "预览乱码修复", { icon: "eye" })}${settingsButton("text-repair-apply", "修复乱码标签…", { admin: true, task: "maintenance", className: "danger sm" })}</span></div><div id="text-repair-note" class="settings-small" role="status"></div></section>
    <div id="settings-maintenance-error" role="status" aria-live="polite"></div>
    <section class="card"><h3>${icon("download", 17)} 音乐数据备份</h3><p>包含音乐源配置、曲库、封面记录、播放列表与播放历史；不含凭据、终端身份、许可证、私钥或原音频。</p><p class="settings-small">封面文件不在 JSON 中；整机迁移请同时备份 artwork 目录。</p><p class="settings-small">备份可能包含目录与收听记录，请妥善保管。</p>${settingsButton("settings-backup", "下载音乐 JSON 备份", { admin: true, task: "maintenance", icon: "download", className: "primary" })}</section>
    <section class="card settings-danger-zone"><h3>${icon("upload", 17)} 从备份恢复</h3><p>恢复会覆盖当前音乐数据。请先备份，并停止播放、卸载所有 SMB 共享。不会恢复凭据、封面文件或原音频；恢复后请检查目录并重扫。</p><fieldset data-settings-admin data-settings-task="maintenance" ${settingsAdmin() ? "" : "disabled"}><label class="field" for="settings-restore-file"><span>选择音乐 JSON 备份（最大 64 MiB）</span><input id="settings-restore-file" class="inp" type="file" accept=".json,application/json" data-change="settings-restore-file"></label><p id="settings-restore-file-note" class="settings-small" role="status">只在你选择文件并点击恢复后读取内容。</p>${settingsButton("settings-restore", "恢复并覆盖音乐数据…", { admin: true, task: "maintenance", className: "danger" })}</fieldset></section>
    <section class="card settings-danger-zone"><h3>清理音乐数据</h3><div class="settings-maintenance-row"><div><strong>孤立封面</strong><p>删除无引用封面，不删除原音频。</p></div>${settingsButton("settings-cleanup", "清理孤立封面…", { admin: true, task: "maintenance", kind: "orphan-covers" })}</div><div class="settings-maintenance-row"><div><strong>曲库索引</strong><p>清空索引后需重扫；原音频、播放历史与播放列表不变。</p></div>${settingsButton("settings-cleanup", "清空曲库索引…", { admin: true, task: "maintenance", kind: "catalog", className: "danger sm" })}</div></section>
    <section class="card settings-danger-zone"><h3>${icon("audit", 17)} 操作日志清理</h3><p>仅删除此日期之前的数据库操作日志，不影响进程日志。</p><fieldset data-settings-admin data-settings-task="maintenance" ${settingsAdmin() ? "" : "disabled"}><label class="field settings-date-field" for="settings-audit-before"><span>保留此日期及之后的操作日志</span><input id="settings-audit-before" class="inp" type="date" required></label>${settingsButton("settings-cleanup", "按日期清理操作日志…", { admin: true, task: "maintenance", kind: "audit", className: "danger sm" })}</fieldset></section>`;
}
async function settingsRefreshMaintenance(current) {
  if (!settingsAdmin()) {
    SETTINGS.maintenance = null; settingsInvalidateMetadata(false);
    const el = $("#settings-maintenance-counts"); if (el) el.innerHTML = settingsNote("维护统计、备份、恢复与清理均需管理员解锁。");
    settingsPaintMetadataOrganization(); settingsPaintAlbumRegroup();
    return;
  }
  // Paint the last known stats instantly; the fresh fetch replaces them in
  // the background so the overview never waits on the network or the DB.
  if (typeof sessionStorage !== "undefined") {
    try {
      const cached = sessionStorage.getItem("zephyr-maintenance-stats");
      if (cached) { SETTINGS.maintenance = JSON.parse(cached); settingsPaintMaintenance(); }
    } catch {}
  }
  const result = await api("GET", "/settings/maintenance");
  if (!current()) return;
  SETTINGS.maintenance = result;
  if (typeof sessionStorage !== "undefined") {
    try { sessionStorage.setItem("zephyr-maintenance-stats", JSON.stringify(result)); } catch {}
  }
  settingsPaintMaintenance();
}
function settingsPaintMaintenance() {
  const result = SETTINGS.maintenance;
  if (!result || !settingsAdmin()) {
    const el = $("#settings-maintenance-counts"); if (el) el.innerHTML = settingsNote("维护统计、备份、恢复与清理均需管理员解锁。");
    return;
  }
  const counts = result?.counts || result, el = $("#settings-maintenance-counts"); if (!el) return;
  const mb = n => (Number(n) / 1048576).toFixed(1) + " MB";
  const tiles = [["mounts", "音乐源"], ["history", "历史记录"], ["covers", "封面"], ["audit", "操作日志"], ["covers_bytes", "封面占用", mb], ["covers_orphan", "孤立封面"], ["covers_missing", "封面文件缺失"], ["lyrics", "歌词缓存"], ["lyrics_bytes", "歌词占用", mb], ["lyrics_synced", "同步歌词"]];
  el.innerHTML = tiles.map(([key, label, fmt]) => settingsHTML`<div class="settings-count"><span>${esc(settingsT(label))}</span><strong>${typeof counts?.[key] === "number" && Number.isFinite(counts[key]) && counts[key] >= 0 ? esc(fmt ? fmt(counts[key]) : settingsNumber(counts[key])) : "—"}</strong></div>`).join("");
}
async function settingsEnsureIdle() {
  const nodes = await api("GET", "/nodes");
  if (!Array.isArray(nodes)) throw new Error("无法检查终端播放状态，请稍后重试。");
  if (nodes.some(n => n.playing)) throw new Error("有终端正在播放，已取消操作。请停止播放后重试；服务端会再次校验。");
}
async function settingsBackup() {
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const response = await fetch(API_BASE + "/settings/backup", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" });
    if (!response.ok) { const error = new Error(settingsT("备份失败（HTTP {status}），未生成下载文件。", { status: response.status })); error.status = response.status; throw error; }
    if (!/application\/(?:json|octet-stream)/i.test(response.headers.get("Content-Type") || "")) throw new Error("备份响应不是音乐 JSON 文件，已取消下载。");
    const blob = await response.blob();
    if (!blob.size) throw new Error("服务端返回了空备份，已取消下载。");
    const url = URL.createObjectURL(blob), link = document.createElement("a");
    link.href = url; link.download = `zephyr-music-${new Date().toISOString().slice(0, 10)}.json`;
    document.body.appendChild(link); link.click(); link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 60000);
    settingsToast("音乐备份已生成并交给浏览器下载。", "ok"); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-maintenance-error"); }
  finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}
function settingsRestoreFileChanged(input) {
  const file = input.files?.[0], note = $("#settings-restore-file-note");
  if (note) note.textContent = !file ? settingsT("只在你选择文件并点击恢复后读取内容。") : file.size > 64 * 1024 * 1024 ? settingsT("文件超过 64 MiB，请选择更小的音乐 JSON 备份。") : settingsT("{name} · {size}；尚未读取内容。", { name: file.name, size: fmtBytes(file.size) });
}
async function settingsRestore() {
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  const input = $("#settings-restore-file"), file = input?.files?.[0];
  if (!file || !file.size || file.size > 64 * 1024 * 1024) { settingsError("settings-maintenance-error", "请选择非空音乐 JSON 备份，文件最大 64 MiB。"); return; }
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  let backup;
  try {
    try { backup = JSON.parse(await file.text()); } catch (e) { throw new Error("无法读取或解析 JSON 备份，请检查文件；当前数据未更改。"); }
    if (!backup || typeof backup !== "object" || Array.isArray(backup)) throw new Error("备份必须是音乐 JSON 对象；版本与字段由服务端进一步校验。");
    const confirmed = await confirmDlg({ title: settingsT("覆盖音乐数据？"), message: settingsT("将用 {name} 覆盖当前音乐源配置、曲库、封面记录、播放列表和历史。凭据、封面图片与原音频不在备份内。请确认已备份当前音乐数据，且所有终端已停止播放。", { name: file.name }), okText: settingsT("恢复并覆盖") });
    if (!confirmed || !input.isConnected || !settingsRequireAdmin()) return;
    await settingsEnsureIdle();
    const result = await api("POST", "/settings/restore", { confirm: "RESTORE", backup });
    if (result?.restored !== true) throw new Error("服务端未返回恢复成功确认，请刷新状态核实后再决定是否重试。");
    input.value = ""; settingsRestoreFileChanged(input);
    settingsToast("音乐数据已恢复，请检查源路径与 NAS 凭据。", "ok"); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-maintenance-error"); }
  finally { backup = null; SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}
function settingsInvalidateMetadata(repaint = true) {
  SETTINGS.metadataSeq++;
  SETTINGS.metadataPreview = null;
  SETTINGS.albumRegroupSeq++;
  SETTINGS.albumRegroupPreview = null;
  if (repaint && settingsHere()) { settingsPaintMetadataOrganization(); settingsPaintAlbumRegroup(); }
}
function settingsPaintMetadataOrganization() {
  const note = $("#metadata-organization-note"), apply = $("#metadata-apply"), preview = SETTINGS.metadataPreview;
  if (!note || !apply) return;
  const ready = !!preview && typeof preview.preview_token === "string" && !!preview.preview_token && Number.isFinite(preview.count) && preview.count > 0;
  if (ready) apply.dataset.settingsBlocked = "false"; else apply.dataset.settingsBlocked = "true";
  settingsApplyAccess();
  if (!preview) { note.innerHTML = settingsNote("先预览，确认后才会修改曲库。"); return; }
  if (!Number.isFinite(preview.count) || preview.count < 0) { note.innerHTML = settingsNote("分类预览结果无效，请重新预览。", "err"); return; }
  const blocks = [];
  if (!preview.count) {
    blocks.push(settingsNote("没有需要整理的音乐分类。"));
  } else {
    const kind = preview.unavailable > 0 ? "warn" : "info";
    blocks.push(settingsNote(settingsT("待整理 {count} 首；预计形成 {albums} 个专辑分组，其中 {unidentified} 首仍标记为未识别。", { count: settingsNumber(preview.count), albums: settingsNumber(preview.estimated_albums || 0), unidentified: settingsNumber(preview.unidentified || 0) }), kind));
    const formats = Object.entries(preview.formats || {}).sort((a, b) => b[1] - a[1]).slice(0, 8).map(([name, count]) => `${name} ${settingsNumber(count)}`).join("、");
    if (formats) blocks.push(settingsHTML`<p class="settings-small">${esc(settingsT("格式分布：{formats}", { formats }))}</p>`);
    const kept = (preview.favorite_risks || []).filter(x => x.action === "keep").length;
    if (kept) blocks.push(settingsNote(settingsT("{count} 个收藏专辑因目标不唯一而保留原收藏记录。", { count: settingsNumber(kept) }), "warn"));
    if (preview.unavailable > 0) blocks.push(settingsNote(settingsT("{count} 首音乐源不可用，将保持原分类不变；确认整理时会明确跳过这些曲目。", { count: settingsNumber(preview.unavailable) }), "warn"));
    if (preview.tag_errors > 0) blocks.push(settingsNote(settingsT("{count} 首标签解析异常；仍按可读取标签与目录规则预览。", { count: settingsNumber(preview.tag_errors) }), "warn"));
    const samples = (preview.samples || []).slice(0, 8);
    if (samples.length) blocks.push(settingsHTML`<ul class="settings-small">${samples.map(s => settingsHTML`<li>${esc(s.rel_path)} → ${esc(s.new_artist || "—")} / ${esc(s.new_album || "—")}</li>`).join("")}</ul>`);
  }
  note.innerHTML = blocks.join("");
}
async function settingsMetadataPreview() {
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.metadataSeq;
  SETTINGS.metadataPreview = null; settingsPaintMetadataOrganization();
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const preview = await api("GET", "/settings/maintenance/metadata-preview");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (!preview || typeof preview.preview_token !== "string" || !preview.preview_token || !Number.isFinite(preview.count) || preview.count < 0) throw new Error("分类预览结果无效，请重新预览。");
    SETTINGS.metadataPreview = preview;
    settingsPaintMetadataOrganization();
    settingsToast(settingsT("分类预览完成：{count} 首", { count: settingsNumber(preview.count) }), "ok");
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    settingsInvalidateMetadata(); await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}
async function settingsMetadataApply() {
  const preview = SETTINGS.metadataPreview;
  if (!preview?.count || typeof preview.preview_token !== "string" || !preview.preview_token) { settingsError("settings-maintenance-error", "请先运行只读预览。"); return; }
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = SETTINGS.metadataSeq;
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const skipped = preview.unavailable > 0 ? settingsNumber(preview.unavailable) : "0";
    const message = settingsT("将只补齐 {count} 首曲目的缺失标签，预计形成 {albums} 个专辑分组。有效标签与原音频不变；不唯一的收藏专辑会保留原记录。", { count: settingsNumber(preview.count), albums: settingsNumber(preview.estimated_albums || 0) }) + (preview.unavailable > 0 ? " " + settingsT("{count} 首音乐源不可用，将保持原分类不变；确认整理时会明确跳过这些曲目。", { count: skipped }) : "");
    const ok = await confirmDlg({ title: settingsT("确认整理音乐分类"), message, okText: preview.unavailable > 0 ? settingsT("开始整理并跳过 {count} 首", { count: skipped }) : settingsT("开始整理") });
    if (!ok) { settingsPaintMetadataOrganization(); return; }
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq || !settingsRequireAdmin()) return;
    await settingsEnsureIdle();
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq || !settingsRequireAdmin()) return;
    const result = await api("POST", "/settings/maintenance/metadata-organize", { confirm: "ORGANIZE", preview_token: preview.preview_token, skip_unavailable: preview.unavailable > 0 });
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (!Number.isFinite(result?.updated) || result.updated < 0 || !Number.isFinite(result?.skipped) || result.skipped < 0) throw new Error("服务端未返回整理结果，请刷新状态核实后重试。");
    SETTINGS.metadataSeq++; SETTINGS.metadataPreview = null; settingsPaintMetadataOrganization();
    settingsToast(settingsT("已整理 {count} 首；跳过 {skipped} 首不可用曲目；{kept} 个收藏专辑因目标不唯一而保留。", { count: settingsNumber(result.updated), skipped: settingsNumber(result.skipped), kept: settingsNumber(result.favorite_kept || 0) }), "ok");
    await refreshSettings();
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (e.code === "metadata_preview_mismatch" || e.code === "metadata_source_unavailable") settingsInvalidateMetadata();
    await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}
function settingsAlbumRegroupValid(preview) {
  return !!preview && ["updated", "albums_before", "albums_after", "favorite_migrated", "favorite_merged"].every(key => Number.isFinite(preview[key]) && preview[key] >= 0);
}
function settingsPaintAlbumRegroup() {
  const note = $("#album-regroup-note"), apply = $("#album-regroup-apply"), preview = SETTINGS.albumRegroupPreview;
  if (!note || !apply) return;
  const ready = settingsAlbumRegroupValid(preview) && preview.updated > 0;
  apply.dataset.settingsBlocked = ready ? "false" : "true";
  settingsApplyAccess();
  if (!preview) { note.innerHTML = settingsNote("先预览，确认后才会修改曲库。"); return; }
  if (!settingsAlbumRegroupValid(preview)) { note.innerHTML = settingsNote("重新分组预览结果无效，请重新预览。", "err"); return; }
  if (!preview.updated) { note.innerHTML = settingsNote("没有需要重新分组的专辑。"); return; }
  note.innerHTML = settingsNote(settingsT("将更新 {updated} 首曲目的专辑分组；卡片由 {before} 张合并为 {after} 张，收藏迁移 {migrated} 项、合并 {merged} 项。", {
    updated: settingsNumber(preview.updated), before: settingsNumber(preview.albums_before), after: settingsNumber(preview.albums_after),
    migrated: settingsNumber(preview.favorite_migrated), merged: settingsNumber(preview.favorite_merged)
  }));
}
async function settingsAlbumRegroupPreview() {
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.albumRegroupSeq;
  SETTINGS.albumRegroupPreview = null; settingsPaintAlbumRegroup();
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const preview = await api("GET", "/settings/maintenance/album-regroup-preview");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq) return;
    if (!settingsAlbumRegroupValid(preview)) throw new Error("重新分组预览结果无效，请重新预览。");
    SETTINGS.albumRegroupPreview = preview;
    settingsPaintAlbumRegroup();
    settingsToast(settingsT("重新分组预览完成：{before} → {after} 张专辑卡片", { before: settingsNumber(preview.albums_before), after: settingsNumber(preview.albums_after) }), "ok");
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq) return;
    SETTINGS.albumRegroupPreview = null; settingsPaintAlbumRegroup(); await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}
async function settingsAlbumRegroupApply() {
  const preview = SETTINGS.albumRegroupPreview;
  if (!settingsAlbumRegroupValid(preview) || !preview.updated) { settingsError("settings-maintenance-error", "请先运行只读预览。"); return; }
  if (SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = SETTINGS.albumRegroupSeq;
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const message = settingsT("将更新 {updated} 首曲目的专辑分组，卡片由 {before} 张合并为 {after} 张；收藏迁移 {migrated} 项、合并 {merged} 项。原始音频与原始标签不变。", {
      updated: settingsNumber(preview.updated), before: settingsNumber(preview.albums_before), after: settingsNumber(preview.albums_after),
      migrated: settingsNumber(preview.favorite_migrated), merged: settingsNumber(preview.favorite_merged)
    });
    const ok = await confirmDlg({ title: settingsT("确认重新分组专辑"), message, okText: settingsT("开始重新分组") });
    if (!ok) { settingsPaintAlbumRegroup(); return; }
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq || !settingsRequireAdmin()) return;
    await settingsEnsureIdle();
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq || !settingsRequireAdmin()) return;
    const result = await api("POST", "/settings/maintenance/album-regroup", { confirm: "REGROUP" });
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq) return;
    if (!result || !["updated", "albums", "favorite_migrated", "favorite_merged"].every(key => Number.isFinite(result[key]) && result[key] >= 0)) throw new Error("服务端未返回重新分组结果，请刷新状态核实后重试。");
    SETTINGS.albumRegroupSeq++; SETTINGS.albumRegroupPreview = null; settingsPaintAlbumRegroup();
    settingsToast(settingsT("已重新分组 {updated} 首曲目，形成 {albums} 张专辑卡片；收藏迁移 {migrated} 项、合并 {merged} 项。", {
      updated: settingsNumber(result.updated), albums: settingsNumber(result.albums), migrated: settingsNumber(result.favorite_migrated), merged: settingsNumber(result.favorite_merged)
    }), "ok");
    await refreshSettings();
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.albumRegroupSeq) return;
    await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}

async function settingsTextRepairPreview() {
  const note = $("#text-repair-note");
  if (note) note.innerHTML = settingsNote("正在预览…");
  try {
    const p = await api("GET", "/settings/maintenance/text-preview");
    if (!note) return;
    if (!p || !p.count) { note.innerHTML = settingsNote("没有需要修复的乱码标签。"); return; }
    const samples = (p.samples || []).slice(0, 3).map(s => settingsT("{path} → {title}", { path: s.rel_path, title: s.new_title || s.new_artist || s.new_album })).join("；");
    note.innerHTML = settingsNote(settingsT("发现 {count} 首需要修复；示例：{samples}", { count: settingsNumber(p.count), samples }));
  } catch (e) {
    if (note) note.innerHTML = settingsNote(e.message, "err");
  }
}
async function settingsTextRepairApply() {
  if (!settingsRequireAdmin()) return;
  const note = $("#text-repair-note");
  try {
    const p = await api("GET", "/settings/maintenance/text-preview");
    if (!p || !p.count) { if (note) note.innerHTML = settingsNote("没有需要修复的乱码标签。"); return; }
    const ok = await confirmDlg({ title: settingsT("标签编码修复"), message: settingsT("将修复 {count} 首曲目的标题/艺术家/专辑，使用文件名与目录回退值。原始音频不变。", { count: settingsNumber(p.count) }), okText: settingsT("开始修复") });
    if (!ok) { if (note) note.innerHTML = settingsNote("未执行修复。", "warn"); return; }
    const r = await api("POST", "/settings/maintenance/text-repair");
    settingsToast(settingsT("已修复 {count} 首", { count: settingsNumber(r?.updated || 0) }), "ok");
    if (note) note.innerHTML = "";
    await refreshSettings();
  } catch (e) {
    if (note) note.innerHTML = settingsNote(e.message, "err");
  }
}

async function settingsCleanup(kind) {
  if (!["orphan-covers", "catalog", "audit"].includes(kind) || SETTINGS.busy.has("maintenance") || !settingsRequireAdmin()) return;
  let before = 0, date = "";
  if (kind === "audit") {
    date = $("#settings-audit-before")?.value || "";
    before = Math.floor(new Date(date + "T00:00:00").getTime() / 1000);
    const now = new Date(), today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() / 1000;
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !Number.isFinite(before) || before <= 0 || before >= today) { settingsError("settings-maintenance-error", "请选择早于今天的有效操作日志截止日期。"); return; }
  }
  const messages = {
    "orphan-covers": ["清理孤立封面？", "只删除不再被引用的封面记录与图片文件，不删除原音频。"],
    catalog: ["清空曲库索引？", "将清空曲库索引，不删除原音频、播放历史或播放列表。列表中的曲目可能暂时缺失，需重新扫描音乐源。播放中拒绝执行。"],
    audit: ["清理操作日志？", settingsT("将删除 {date} 00:00（浏览器本地时区）之前的数据库操作日志，无法撤销。不清理进程文件日志。", { date })]
  };
  const epoch = SETTINGS.epoch;
  SETTINGS.busy.add("maintenance"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    if (!await confirmDlg({ title: settingsT(messages[kind][0]), message: settingsT(messages[kind][1]), okText: settingsT("确认清理") })) return;
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch || !settingsRequireAdmin()) return;
    if (kind === "catalog") await settingsEnsureIdle();
    const result = await api("POST", "/settings/cleanup", { kind, before, confirm: "CLEAN" });
    if (result?.kind !== kind || typeof result.deleted !== "number" || result.deleted < 0) throw new Error("服务端未返回清理结果，请刷新状态核实后重试。");
    settingsToast(settingsT("清理已完成：删除 {count} 条记录", { count: settingsNumber(result.deleted) }), "ok"); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-maintenance-error"); }
  finally { SETTINGS.busy.delete("maintenance"); settingsApplyAccess(); }
}

// Preserve embedded controls and use cached state without replaying requests.
function settingsLanguageChanged() {
  if (!settingsHere()) return;
  const next = document.createElement("div"); next.innerHTML = shellSettings(true);
  const swap = (selector) => {
    const olds = Array.from(document.querySelectorAll("#settings-page " + selector));
    const fresh = Array.from(next.querySelectorAll(selector));
    olds.forEach((old, i) => { if (fresh[i]) old.replaceWith(fresh[i]); });
  };
  [".page-head", ".settings-section-heading", ".settings-anchors"].forEach(swap);
  const admin = $("#settings-admin");
  if (admin) { admin.setAttribute("aria-label", settingsT("管理员解锁")); delete admin.dataset.signature; settingsPaintSession(); }
  for (const [id] of SETTINGS_SECTIONS) {
    const old = $("#settings-content-" + id), fresh = next.querySelector("#settings-content-" + id);
    if (!old || !fresh) continue;
    if (id === "authorization") {
      // Retain embedded roots so pending responses can still update them.
      const o = old.children[0], f = fresh.children[0];
      if (o && f) o.replaceWith(f);
      paintLicense(); paintKeys();
    } else if (id === "maintenance") {
      old.replaceChildren(...fresh.childNodes);
      settingsPaintMaintenance(); settingsPaintMetadataOrganization();
    } else if (id === "folders") {
      const editor = $("#settings-folder-editor [data-settings-form='settings-mount-save']")?.dataset.id;
      const countNote = $("#settings-count-note");
      old.replaceChildren(...fresh.childNodes);
      settingsPaintSources();
      settingsPaintAutoScan();
      if (editor) settingsEditMount(editor, true);
      if (countNote) $("#settings-count-note")?.replaceWith(countNote);
    } else if (id === "about") {
      const update = $("#upd-body");
      old.replaceChildren(...fresh.childNodes);
      if (update) {
        $("#upd-body")?.replaceWith(update);
        update.setAttribute("aria-label", settingsT("服务端自升级"));
      }
      paintUpdateServer();
    } else {
      old.replaceChildren(...fresh.childNodes);
    }
  }
  settingsObserve();
}

Object.assign(ACT, {
  "settings-open": ds => openSettings(ds.section || "profile"),
  "settings-anchor": ds => { SETTINGS.pendingJump = ""; settingsAnchorsJump(ds.anchor || "profile"); },
  "settings-refresh": () => refreshSettings(),
  "settings-session-refresh": () => settingsRefreshSession(),
  "settings-auth-submit": () => settingsAuthenticate(),
  "settings-logout": () => settingsLogout(),
  "settings-local-add": () => settingsLocalAdd(),
  "settings-nas-add": () => { if (settingsRequireAdmin()) openMountAdd(); },
  "settings-mount-action": ds => settingsMountAction(ds),
  "settings-mount-test": ds => settingsMountTest(ds.id),
  "settings-mount-edit": ds => settingsEditMount(ds.id),
  "settings-mount-edit-cancel": () => settingsCloseEditor(),
  "settings-mount-save": ds => settingsSaveMount(ds.id),
  "settings-mount-scan-save": ds => settingsSaveMountScan(ds.id),
  "settings-autoscan-save": () => settingsSaveAutoScan(),
  "settings-autoscan-reset": () => settingsResetAutoScan(),
  "settings-backup": () => settingsBackup(),
  "settings-restore": () => settingsRestore(),
  "settings-cleanup": ds => settingsCleanup(ds.kind),
  "metadata-preview": () => settingsMetadataPreview(),
  "metadata-apply": () => settingsMetadataApply(),
  "album-regroup-preview": () => settingsAlbumRegroupPreview(),
  "album-regroup-apply": () => settingsAlbumRegroupApply(),
  "text-repair-preview": () => settingsTextRepairPreview(),
  "text-repair-apply": () => settingsTextRepairApply()
});
Object.assign(CHG, {
  "settings-restore-file": el => settingsRestoreFileChanged(el),
  "settings-mount-scan": el => settingsScanSync(el.dataset.id)
});
function settingsCaptureAccess(event) {
  if (!settingsHere() || settingsAdmin()) return;
  const el = event.target.closest("[data-act], [data-change]");
  if (!el || !el.closest("#settings-page, #modal-root, #drawer-root")) return;
  if (!settingsLegacyManage(el) && !el.closest("[data-settings-admin]")) return;
  event.preventDefault(); event.stopImmediatePropagation();
  settingsRequireAdmin(); settingsApplyAccess();
}
document.addEventListener("click", settingsCaptureAccess, true);
document.addEventListener("change", settingsCaptureAccess, true);
document.addEventListener("submit", event => {
  const form = event.target.closest("[data-settings-form]");
  if (!form || !form.dataset.settingsForm.startsWith("settings-")) return;
  event.preventDefault();
  const action = ACT[form.dataset.settingsForm];
  if (action) Promise.resolve().then(() => action(form.dataset)).catch(e => settingsFailure(e, "settings-section-error"));
});
