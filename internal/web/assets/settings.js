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
  discoveries: null, ignoredOpen: false,
  maintenance: null, metadataPreview: null, metadataSeq: 0, albumRegroupPreview: null, albumRegroupSeq: 0, observer: null, pendingJump: "", eq: null, mcpConfig: "",
  dupReview: null, dupRows: [], dupPicked: new Set(), dupSeq: 0, dupGroups: [], dupDone: [], dupPageGids: [], dupPagePending: 1, dupPageDone: 1, dupTab: "pending",
  loaded: new Set(), aptSources: null
};
// The connect-info card paints from one /settings/tls read: https_addr carries the
// console port and sans carries every name and IP the certificate already answers
// for, so no server-side route is needed to list the reachable addresses.
const CONNECT = { tls: null, busy: false, error: "", accessError: "" };
// 授权信息排在最后：许可证与公钥是装机时才看的内容，日常运维到「关于我们」为止。
const SETTINGS_SECTIONS = settingsTranslatedList([
  ["profile", "管理员与偏好", "user"],
  ["folders", "音乐文件夹", "folder"],
  ["packages", "组件与软件包", "box"],
  ["maintenance", "备份与维护", "database"],
  ["about", "关于我们", "info"],
  ["authorization", "授权信息", "shield"]
], [1]);
const SETTINGS_LEGACY_MANAGE = new Set([
  "lic-open", "lic-submit", "key-import", "key-import-submit", "key-trust", "node-auth", "node-revoke", "goto-add-node",
  "app-create", "app-create-submit", "app-upload", "app-import-local", "app-import-local-submit", "up-submit", "ver-ban",
  "bom-new", "bom-edit", "bom-import", "bom-import-submit", "bom-publish", "bom-rollback", "bom-save-ed", "bom-publish-ed",
  "bom-validate", "bom-validate-ed", "apt-src-add", "apt-src-del",
  "upd-check", "upd-apply", "upd-auto",
  "node-config", "node-os", "node-net", "node-console", "node-reboot", "node-shutdown", "node-suspend", "cfg-save", "cfg-delete", "cfg-auth", "cfg-revoke",
  "play-stop", "play-pause", "queue-prev", "queue-next", "queue-jump", "queue-remove", "queue-clear-all", "queue-clear-pending", "track-enqueue-go"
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
  const busy = opts.task && SETTINGS.busy.has(opts.task);
  const text = opts.busyLabel
    ? settingsHTML`<span data-settings-btn-text data-idle="${esc(settingsT(label))}" data-busy="${esc(settingsT(opts.busyLabel))}">${esc(settingsT(busy ? opts.busyLabel : label))}</span>`
    : esc(settingsT(label));
  return settingsHTML`<button type="button" class="btn ${opts.className || "ghost sm"}"${opts.domId ? settingsHTML` id="${esc(opts.domId)}"` : ""} data-act="${esc(action)}"${opts.id ? settingsHTML` data-id="${esc(opts.id)}"` : ""}${opts.path ? settingsHTML` data-path="${esc(opts.path)}"` : ""}${opts.legacy ? settingsHTML` data-legacy="${esc(opts.legacy)}"` : ""}${opts.kind ? settingsHTML` data-kind="${esc(opts.kind)}"` : ""}${opts.admin ? " data-settings-admin" : ""}${opts.task ? settingsHTML` data-settings-task="${esc(opts.task)}"` : ""}${opts.blocked ? ' data-settings-blocked="true"' : ""}${opts.blocked || (opts.admin && !settingsAdmin()) || SETTINGS.busy.has(opts.task) ? " disabled" : ""}>${opts.icon ? icon(opts.icon, 14) : ""}${text}</button>`;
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
    root.querySelectorAll("button[data-settings-task]:not([data-settings-admin])").forEach(el => {
      const disabled = el.dataset.settingsBlocked === "true" || SETTINGS.busy.has(el.dataset.settingsTask);
      if (el.disabled !== disabled) el.disabled = disabled;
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
    root.querySelectorAll("[data-settings-btn-text]").forEach(span => {
      const button = span.closest ? span.closest("[data-settings-task]") : null;
      const task = button?.dataset.settingsTask;
      const busy = task && SETTINGS.busy.has(task);
      const text = settingsT(busy ? span.dataset.busy : span.dataset.idle);
      if (span.textContent !== text) span.textContent = text;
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
  if (!languageOnly) {
    SETTINGS.epoch++;
    // A rebuilt page has to read its blocks again, and the old observer is watching nodes
    // that are no longer in the document.
    settingsForgetBlocks();
    settingsInvalidateMetadata(false);
  }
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
  // The chip click is the operator asking for that block now, so its data starts with the
  // scroll instead of waiting for the observer to catch up.
  void settingsLoadSection(id);
  if (typeof settingsSyncCoverFillPoll === "function") settingsSyncCoverFillPoll();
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
  if (typeof settingsSyncCoverFillPoll === "function") settingsSyncCoverFillPoll();
  document.querySelectorAll("#settings-page .settings-anchors .chip").forEach(chip => {
    const active = chip.dataset.anchor === current;
    chip.classList.toggle("active", active);
    chip.setAttribute("aria-pressed", String(active));
  });
}
function settingsSectionShell(id = SETTINGS.section) {
  switch (id) {
    case "profile": return typeof experienceProfileShell === "function" ? experienceProfileShell() : settingsNote("管理员资料界面尚未加载，请刷新页面。", "warn");
    // 授权信息只保留签发与验签材料；手机与平板接入卡已移到「关于我们」顶部。
    case "authorization": return settingsNote("公钥仅用于验签；签发私钥不生成、上传或导出。") + shellKeys();
    case "packages": return settingsComponentsShell();
    case "maintenance": return settingsMaintenanceShell();
    // 怎么连接卡排在「关于我们」的产品介绍之后（见 settingsAboutIntroShell 注释）。
    case "about": return settingsAboutIntroShell() + settingsConnectShell() + settingsAboutDisclaimerShell();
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
    el.hidden = false;
    // 没有独立的「重新检查」按钮：页面顶部的「刷新状态」第一步就是复查会话。
    el.innerHTML = settingsHTML`<h3>${icon("lock", 17)} 管理员解锁</h3>${settingsNote(SETTINGS.sessionError || "正在检查管理员会话…", SETTINGS.sessionError ? "err" : "info")}`;
    settingsPaintSessionFooter();
    return;
  }
  if (session.authenticated) {
    // 已解锁时这一整块不再占位：管理员状态与锁定入口都搬到了称呼卡底部。节点留在原处
    // 只设 hidden，语言重绘与 `$("#settings-password")` 一类的定位不用关心卡片是否存在。
    el.hidden = true; el.innerHTML = "";
    settingsPaintSessionFooter();
    return;
  }
  const setup = !session.configured, canSubmit = session.secure_context && (!setup || session.can_setup);
  el.hidden = false;
  el.innerHTML = settingsHTML`<div class="settings-card-head"><h3>${icon("lock", 17)} 管理员解锁</h3>${settingsBadge("只读浏览", "warn")}</div>
    <p>${esc(settingsT(setup ? "首次设置为服务端创建唯一的管理员：填写称呼与至少 12 个字符的密码，在任何能打开本页的设备上都能完成；创建后该入口立即关闭。" : "输入管理员密码以解锁管理操作。"))}</p>
    ${!session.secure_context ? settingsNote("远程明文 HTTP 不能登录。请使用 HTTPS，或在服务端本机通过 localhost 访问。", "warn") : setup && !session.can_setup ? settingsNote("服务端暂时无法创建管理员：凭据存储或数据目录不可用，请在服务端检查后重试。", "warn") : ""}
    ${canSubmit ? settingsHTML`<form data-settings-form="settings-auth-submit" class="settings-auth-form${setup ? " settings-setup-form" : ""}">${settingsAuthFields(setup)}${settingsButton("settings-auth-submit", SETTINGS.authBusy ? "正在验证…" : setup ? "设置并验证会话" : "解锁管理员", { className: "primary", blocked: SETTINGS.authBusy })}</form>` : ""}
    <div id="settings-auth-error" role="status" aria-live="polite"></div>`;
  settingsPaintSessionFooter();
}
// 解锁之后，管理员状态与「锁定管理员」入口跟在称呼卡底部：设置页只保留一个会话入口，
// 未解锁时这里什么都不渲染，解锁表单仍在上方的管理员卡里。
function settingsSessionFooterInner() {
  if (!settingsAdmin()) return "";
  // S5: the card shows one conclusion line; the full mechanics (connection-address
  // judgement, X-Forwarded-For, HIFIHUB_LAN_ADMIN=0) stay verbatim inside the fold.
  return settingsHTML`<div class="settings-card-head"><h4>${icon("unlock", 16)} 管理员已解锁</h4>${settingsBadge("会话已认证", "ok")}</div><p>离开共享电脑前请锁定。</p><details class="settings-advanced settings-session-note"><summary>${esc(settingsT("本机与同一内网自动解锁管理员；外网仍需密码。"))}</summary>${settingsNote("从服务端本机或同一内网打开控制台会自动解锁管理员，不会要求输入密码；内网以外的访问仍需管理员密码。来源按实际连接地址判断，只有本机或内网代理转发的请求才采信 X-Forwarded-For；设 HIFIHUB_LAN_ADMIN=0 可让所有设备都要密码。", "info")}</details>${settingsButton("settings-logout", SETTINGS.authBusy ? "正在锁定…" : "锁定管理员", { blocked: SETTINGS.authBusy, icon: "lock" })}`;
}
function settingsSessionFooter() { return settingsHTML`<div id="settings-session-footer" class="settings-session-foot">${settingsSessionFooterInner()}</div>`; }
function settingsPaintSessionFooter() {
  const box = $("#settings-session-footer"); if (!box) return;
  const html = settingsSessionFooterInner();
  if (box.innerHTML !== html) box.innerHTML = html;
}
async function settingsRefreshSession(duringAuth = false) {
  if (SETTINGS.authBusy && !duringAuth) return SETTINGS.session;
  const seq = ++SETTINGS.sessionSeq;
  const wasAuthenticated = settingsAdmin();
  try {
    const session = await readSession();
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
  // Drop the shared reads too, so an in-flight pre-login answer cannot be handed to a caller
  // that starts after the login settled. The license is admin-scoped, so it goes as well.
  invalidateSessionRead(); invalidateLicenseRead();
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
    failure = e.status === 401 ? "密码不正确或会话未获授权。" : e.status === 403 ? "当前访问不允许登录或首次设置，请改用 HTTPS 地址打开控制台。" : e.status === 429 ? "尝试次数过多，请稍后再试。" : e.status === 409 ? "管理员已存在，请改用密码登录。" : "管理员验证或资料读取失败，请重新检查状态后继续。";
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
  // The lock starts now, before the logout POST: a session read issued while the page still
  // believed the operator was an admin must not answer a refresh issued after this point.
  invalidateSessionRead(); invalidateLicenseRead();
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
    invalidateSessionRead(); invalidateLicenseRead();
    SETTINGS.sessionError = "锁定失败，无法确认服务端会话已退出，请重新检查并重试锁定。";
    settingsToast(SETTINGS.sessionError, "err");
  } finally {
    SETTINGS.authBusy = false; settingsPaintSession(); settingsApplyAccess();
    if (typeof experienceSessionChanged === "function") experienceSessionChanged();
  }
}
async function settingsFailure(e, target, fallback) {
  if (e.status === 401) {
    SETTINGS.session = null;
    settingsInvalidateMetadata();
    // A read issued before the 401 may still claim the session is valid; it cannot answer the
    // refresh that follows.
    invalidateSessionRead(); invalidateLicenseRead();
    await settingsRefreshSession();
  }
  const message = e.status === 401 ? "管理员会话已失效，请重新解锁后重试。" : e.message || fallback || "操作失败，请重试。";
  settingsError(target, message); settingsToast(message, "err");
}
// Each block of the single settings page owns the readers that fill it. The profile block
// is what the operator sees first; the music-source block, the maintenance card and the
// update card used to all fire on open, and the source alone cost seconds of whole-library
// aggregation. Data now arrives with the block it paints.
// 授权信息只在管理员会话下读取：许可证密钥、座位数与验签公钥都是管理员才需要看的内容，
// 锁定状态下卡片保留原位，只换成一句说明，避免「未激活」之类的误读。
function settingsPaintKeysLocked() {
  const note = settingsNote("解锁管理员后查看许可证与验签公钥。", "info");
  const lic = $("#lic-card");
  if (lic) lic.innerHTML = settingsHTML`<h3>${icon("shield", 17)} 许可证</h3>${note}`;
  const gpg = $("#gpg-card");
  if (gpg) gpg.innerHTML = settingsHTML`<h3>${icon("key", 17)} 验签公钥</h3>${note}`;
}
/* 怎么连接卡：把证书 SAN 与 HTTPS 监听口拼成浏览器可直接抄走的地址。多网卡时按
   可达性排序（当前主机名 → .local 名 → 私有网段 IP），卡片只展示最靠前的两条
   局域网地址；未读取时先给出当前访问地址，避免引导完成页出现空白卡。 */
function connectPort(t) {
  const addr = String((t && t.https_addr) || "");
  const i = addr.lastIndexOf(":");
  return i > 0 ? addr.slice(i + 1) : "";
}
function connectURL(host, port) {
  const wrapped = host.includes(":") ? "[" + host + "]" : host;
  return port && port !== "443" ? "https://" + wrapped + ":" + port : "https://" + wrapped;
}
function connectTargets() {
  const t = CONNECT.tls;
  const here = location.hostname || "";
  const isIP = v => /^\d+(\.\d+){3}$/.test(v) || v.includes(":");
  if (!t) {
    // 没有读取结果时至少给出当前正在使用的访问地址，引导完成页不会拿到空卡。
    const origin = location.origin || ((location.protocol || "") + "//" + (location.host || ""));
    return { localName: "", urls: origin && origin !== "null" ? [origin] : [] };
  }
  const port = connectPort(t);
  const sans = Array.isArray(t.sans) ? t.sans : [];
  const names = sans.filter(v => !isIP(v));
  const localName = names.find(v => v.endsWith(".local")) || "";
  const private4 = v => /^10\./.test(v) || /^192\.168\./.test(v) || /^172\.(1[6-9]|2[0-9]|3[01])\./.test(v);
  const ips = sans.filter(isIP)
    // link-local 只在没有别的地址时才是兜底，排在最后。
    .sort((a, b) => (private4(b) ? 1 : 0) - (private4(a) ? 1 : 0) || /^169\.254\./.test(a) - /^169\.254\./.test(b) || a.localeCompare(b, undefined, { numeric: true }));
  const urls = [];
  const push = u => { if (u && !urls.includes(u)) urls.push(u); };
  // 当前正在使用的访问地址天然可达，排在第一；其余局域网地址最多再取两条。
  if (here) push(connectURL(here, port));
  if (localName) push(connectURL(localName, port));
  ips.slice(0, 2).forEach(v => push(connectURL(v, port)));
  return { localName, urls: urls.slice(0, 3) };
}
/* 服务端访问方式：决定一个局域网请求能做什么的三个开关。它们是运行期设置而不是启动时的
   环境量——值存在库里，守卫每个请求都重读，所以这里给的是两个可对调的状态，而不是复述进程
   启动时恰好是什么。状态取自「怎么连接」卡已经读到的 /settings/tls 快照，不再另发一次读取。 */
const SETTINGS_ACCESS_ROWS = [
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
function settingsAccessFlags() {
  const t = CONNECT.tls;
  if (!t) return "";
  const row = (spec) => {
    const body = spec.body || spec.field;
    const on = t[spec.field] === true;
    const task = "access:" + body;
    const state = (i) => settingsButton("settings-access-set", spec.states[i].label, {
      className: (i === 0) === on ? "primary xs" : "ghost xs",
      kind: body + "=" + (i === 0 ? "1" : "0"), task, admin: true,
    });
    return settingsHTML`<div class="settings-access-row"><div class="settings-access-main"><strong>${esc(settingsT(spec.label))}</strong><span class="settings-access-meta">${esc(settingsT(spec.states[on ? 0 : 1].hint))}</span></div><div class="settings-access-acts" role="group" aria-label="${esc(settingsT(spec.label))}">${state(0)}${state(1)}</div></div>`;
  };
  return settingsHTML`<h4 class="settings-access-title">${esc(settingsT("服务端访问方式"))}</h4><div class="settings-access-list">${SETTINGS_ACCESS_ROWS.map(row).join("")}</div>${CONNECT.accessError ? settingsNote(CONNECT.accessError, "err") : ""}`;
}
async function settingsAccessSet(spec) {
  const split = String(spec || "").split("=");
  const body = split[0], next = split[1] === "1";
  // 只有这张卡自己渲染过的字段才允许下发，被改写的 data-kind 不能把这里变成 PATCH 端点的通用写入器。
  if (!SETTINGS_ACCESS_ROWS.some(r => (r.body || r.field) === body)) return;
  const task = "access:" + body;
  if (SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task);
  CONNECT.accessError = "";
  settingsPaintConnect();
  try {
    const r = await api("PATCH", "/settings/access", { [body]: next });
    if (!r) return;
    // 开关从 CONNECT.tls 取状态，PATCH 确认的结果必须写回去，否则这一行会画回改动前的样子。
    CONNECT.tls = Object.assign({}, CONNECT.tls, {
      play_pairing: r.play_pairing, admin_http: r.admin_http, redirect: r.redirect_https,
    });
    settingsToast("已更新服务端访问方式。", "ok");
  } catch (e) {
    // 被拒时不动快照：这一行继续报服务端改之前的状态。
    CONNECT.accessError = e.message || settingsT("操作失败，请稍后重试。");
  } finally {
    SETTINGS.busy.delete(task);
    settingsPaintConnect();
  }
}
function settingsConnectBody() {
  if (!settingsAdmin()) return settingsNote("解锁管理员后查看服务端接入地址。", "info");
  const { localName, urls } = connectTargets();
  const parts = [];
  if (urls.length) {
    parts.push(settingsHTML`<div class="connect-list">${urls.map(u => settingsHTML`<div class="connect-row"><span class="mono txt-faint">${esc(u)}</span>${settingsButton("connect-copy", "复制", { kind: u, icon: "copy" })}</div>`).join("")}</div>`);
    // 第一条地址同时给一张二维码：手机不必抄主机名和端口，扫一下就落在同一台服务端上。
    // 编码器对超出容量的地址返回空串，那时整块二维码不出现，地址行照常。
    const qr = typeof qrSVG === "function" ? qrSVG(urls[0], { margin: 2 }) : "";
    if (qr) parts.push(settingsHTML`<div class="connect-qr qr-frame" role="img" aria-label="${esc(settingsT("用手机浏览器扫码打开控制台。"))}">${qr}</div>`);
  } else {
    parts.push(settingsNote(CONNECT.busy ? "正在读取接入地址…" : "尚未读取到服务端 HTTPS 地址。", "info"));
  }
  // 读取失败时保留上面已有的行，只在卡内追加一句可重试的错误。
  if (CONNECT.error && !CONNECT.busy) parts.push(settingsNote(CONNECT.error, "err"));
  if (localName) parts.push(settingsNote("手机在同一局域网内时优先直接访问 .local 地址，无需记录 IP。", "info"));
  parts.push(settingsButton("connect-refresh", CONNECT.busy ? "正在读取…" : "重新读取接入地址", { icon: "refresh", blocked: CONNECT.busy }));
  parts.push(settingsAccessFlags());
  return parts.join("");
}
function settingsConnectShell() {
  // One card answers "how do I connect": devices reaching the console first,
  // agents reaching the MCP endpoint second — same page, same address base.
  return settingsHTML`<section class="card" id="connect-card" aria-labelledby="connect-card-title"><h3 id="connect-card-title">${icon("globe", 17)} ${settingsT("怎么连接")}</h3><div id="connect-body">${settingsConnectBody()}</div><div class="settings-connect-mcp">${settingsMcpCard()}</div></section>`;
}
function settingsPaintConnect() {
  const el = $("#connect-body");
  if (el) el.innerHTML = settingsConnectBody();
  settingsApplyAccess();
}
// Reads once per request and repaints the card body; failures stay contained here so a
// locked or half-loaded console never turns this read into a page-level error banner.
async function settingsRefreshConnect(current) {
  if (CONNECT.busy) return;
  CONNECT.busy = true;
  settingsPaintConnect();
  try {
    const t = await api("GET", "/settings/tls");
    if (current && !current()) return;
    CONNECT.tls = t || null;
    CONNECT.error = "";
    // 一次新的读取已经把服务端现状取回来，之前那次被拒的说明就不再挂着。
    CONNECT.accessError = "";
  } catch (e) {
    if (current && !current()) return;
    // 会话过期交给统一的会话复查处理，这里只留一句可重试的提示。
    CONNECT.error = e && e.status === 401 ? "" : String((e && e.message) || "无法读取服务端接入地址。");
  } finally {
    CONNECT.busy = false;
    settingsPaintConnect();
  }
}
const SETTINGS_SECTION_LOADERS = {
  profile: [
    current => typeof refreshExperienceProfile === "function" ? refreshExperienceProfile(current) : null
  ],
  folders: [
    current => settingsRefreshFolders(current),
    () => settingsRefreshAllowedRoots(),
    // The duplicate-folder list comes from a table the scans fill, not from a walk, so it is
    // cheap enough to read with the rest of the card. Locked out it stays a note: the route is
    // settings-admin only and a 401 would paint an error where there is nothing wrong.
    () => settingsAdmin() ? settingsDupRead() : (SETTINGS.dupReview = null, settingsPaintDupDirs())
  ],
  authorization: [
    () => settingsAdmin() ? refreshKeys() : settingsPaintKeysLocked()
  ],
  packages: [
    () => refreshCatalog(),
    () => settingsRefreshAptSources()
  ],
  maintenance: [current => settingsRefreshMaintenance(current)],
  about: [
    current => settingsAdmin() ? settingsRefreshConnect(current) : null,
    () => $("#settings-content-about") ? settingsMcpTokensRefresh() : null,
    current => {
      if (!$("#settings-content-about")) return null;
      // The four-second status tick only matters while the card that shows it exists, so it
      // starts with the block instead of with the page. A pass that was already superseded
      // must not restart a stopped poll, so it is registered only while this one is live.
      if (!current || current()) poll("view:server-update", () => { if (settingsHere()) return refreshUpdateLive(); }, 4000);
      return refreshUpdate();
    }
  ]
};
// A lazy load has no refresh sequence to belong to: it carries its own epoch so a rebuild of
// the page discards a response that lands after the shell was replaced.
function settingsSectionGuard() {
  const epoch = SETTINGS.epoch;
  return () => settingsHere() && epoch === SETTINGS.epoch;
}
// settingsLoadSection runs one block's readers once and remembers the block, so scrolling
// back or clicking the anchor again does not repeat the work. Failures come back as settled
// results rather than throwing: a card that cannot read must not stop the rest of the page.
function settingsLoadSection(id, force, current) {
  const loaders = SETTINGS_SECTION_LOADERS[id];
  if (!loaders || (!force && SETTINGS.loaded.has(id))) return Promise.resolve([]);
  SETTINGS.loaded.add(id);
  const guard = current || settingsSectionGuard();
  return Promise.allSettled(loaders.map(async run => run(guard))).then(results => {
    // An aborted pass painted nothing; forget the block so the next pass tries again.
    if (!guard()) SETTINGS.loaded.delete(id);
    return results;
  });
}
let settingsBlockWatcher = null;
// settingsForgetBlocks drops both the record of which blocks were read and the observer
// watching them: the elements it was handed may already be gone, and the next pass over the
// page has to read them again.
function settingsForgetBlocks() {
  SETTINGS.loaded.clear();
  if (settingsBlockWatcher) { settingsBlockWatcher.disconnect(); settingsBlockWatcher = null; }
}
// Watching the blocks is what keeps the request list honest: an off-screen card asks for
// nothing. Where the platform has no observer, the caller loads everything instead.
function settingsWatchBlocks() {
  if (typeof IntersectionObserver !== "function") return false;
  if (settingsBlockWatcher) settingsBlockWatcher.disconnect();
  settingsBlockWatcher = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue;
      const id = String(entry.target.id || "").replace("settings-block-", "");
      settingsBlockWatcher.unobserve(entry.target);
      void settingsLoadSection(id);
    }
  }, { rootMargin: "400px 0px" });
  for (const [id] of SETTINGS_SECTIONS) {
    const el = $("#settings-block-" + id);
    if (el && !SETTINGS.loaded.has(id)) settingsBlockWatcher.observe(el);
  }
  return true;
}
async function refreshSettings() {
  if (!settingsHere()) return;
  settingsObserve();
  settingsInitSpy();
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.refreshSeq;
  const current = () => settingsHere() && epoch === SETTINGS.epoch && seq === SETTINGS.refreshSeq;
  await settingsRefreshSession();
  if (!current()) return;
  // The catalog cards gate their write buttons on TC.admin (tcManage); keep that
  // flag honest for operators who reach 组件与软件包 without the terminal center.
  if (typeof TC !== "undefined") TC.admin = settingsAdmin();
  settingsError("settings-section-error", "");
  // The top of the page, wherever the operator asked to land, and anything this page has
  // already shown are refreshed; the rest waits for the observer.
  const seen = new Set(["profile", SETTINGS.section, SETTINGS.pendingJump, ...SETTINGS.loaded]);
  if (!settingsWatchBlocks()) for (const [id] of SETTINGS_SECTIONS) seen.add(id);
  const groups = await Promise.all([...seen].map(id => settingsLoadSection(id, true, current)));
  const results = groups.flat();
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
  return settingsHTML`<section class="card"><h3>${icon("plus", 16)} ${settingsT("添加音乐源")}</h3><p>${settingsT("请输入服务端上的绝对目录。")}</p>
    <form data-settings-form="settings-local-add" class="settings-source-add"><fieldset data-settings-admin data-settings-task="local" ${settingsAdmin() ? "" : "disabled"}><label class="field" for="settings-local-path"><span>${settingsT("服务端绝对目录")}</span><input id="settings-local-path" class="inp mono" placeholder="${settingsT("例如 /srv/music 或 D:\\Music")}" required></label>${settingsButton("settings-local-add", settingsT("添加本地目录"), { icon: "plus", admin: true, task: "local", className: "primary" })}</fieldset></form>
    <div class="settings-card-foot"><span class="btn-row">${settingsButton("settings-nas-add", settingsT("添加 NAS 共享"), { icon: "folder", admin: true })}${settingsButton("settings-webdav-add", settingsT("添加 WebDAV 网盘"), { icon: "globe", admin: true })}${settingsButton("settings-baidu-add", settingsT("添加百度网盘"), { icon: "cloud", admin: true })}</span></div><div id="settings-folder-error" role="status" aria-live="polite"></div></section>
    <section id="settings-discoveries" class="card hidden" aria-label="${settingsT("发现的 U 盘")}"><div class="settings-card-head"><h3>${icon("box", 16)} ${settingsT("发现的 U 盘")}</h3><span id="settings-discoveries-count" class="settings-small"></span></div><div id="settings-discoveries-body"></div></section>
    <section id="settings-allowed-roots" class="card"><div class="settings-card-head"><h3>${icon("shield", 16)} ${settingsT("本地目录白名单")}</h3><span id="settings-roots-status" class="settings-small"></span></div><p class="settings-small">${settingsT("限定添加本地音乐源时可浏览的顶层目录。留空则不限制。")}</p><div id="settings-roots-list"></div><form data-settings-form="settings-roots-save" class="settings-source-add"><fieldset data-settings-admin ${settingsAdmin() ? "" : "disabled"}><label class="field" for="settings-roots-input"><span>${settingsT("白名单路径（每行一个绝对路径）")}</span><textarea id="settings-roots-input" class="inp mono" rows="3" placeholder="/srv/music&#10;/mnt/nas/music"></textarea></label><div id="settings-roots-error" role="status" aria-live="polite"></div>${settingsButton("settings-roots-save", settingsT("保存白名单"), { icon: "check", admin: true, className: "primary" })}</fieldset></form></section>
    <section class="card"><div class="settings-card-head"><h3>${settingsT("已配置音乐源")}</h3><span id="settings-source-count" class="settings-small">${settingsT("正在读取…")}</span></div><div id="settings-sources">${settingsNote("正在读取音乐源…")}</div><div id="settings-count-note"></div><p class="settings-small">${settingsT("同一地址会复用索引；跨服务端请使用音乐 JSON 备份。")}</p></section>
    <section id="settings-dup-dirs" class="card"><div class="settings-card-head"><h3>${icon("layers", 16)} ${settingsT("重复目录复核")}</h3><span id="settings-dup-count" class="settings-small"></span></div><p class="settings-small">${settingsT("同一张专辑既在 NAS 上、又被打进网盘归档时，曲库里会出现两份甚至四份同样的曲目。扫描后这里列出这些目录，由你确认忽略哪一个：忽略只是把目录写进该音乐源的「忽略目录」并在下次扫描时清理索引行，网盘与 NAS 上的文件不会被改动、删除或移动。")}</p><div id="settings-dup-error" role="status" aria-live="polite"></div><div id="settings-dup-dirs-list">${settingsNote("正在读取重复目录清单…")}</div></section>
    <section id="settings-folder-editor" class="card hidden" aria-label="${settingsT("编辑音乐源")}"></section>`;
}
// Three source kinds share one card: a server-local folder, an SMB/NAS share and a
// remote WebDAV drive. Anything that is not explicitly one of the first two stays SMB,
// because older rows carry no kind column at all.
// --- USB volume discovery (confirm before mounting) ---
// A freshly plugged USB volume only files a pending card here; nothing mounts
// or scans until the operator clicks. Ignoring remembers the volume UUID so
// replugs stay silent, and the ignored list stays reachable via 恢复.
function settingsVolumeSize(bytes) {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return settingsT("容量未知");
  const gib = 1024 * 1024 * 1024, mib = 1024 * 1024;
  if (n >= gib) return settingsT("{size} GB", { size: settingsNumber(Math.round(n / gib)) });
  return settingsT("{size} MB", { size: settingsNumber(Math.round(n / mib)) });
}
function settingsDiscoveryName(d) { return d.label || d.mount_point || d.uuid; }
function settingsPaintDiscoveries() {
  const card = $("#settings-discoveries"); if (!card) return;
  const body = $("#settings-discoveries-body"); if (!body) return;
  const ds = SETTINGS.discoveries;
  if (!ds || (!ds.pending.length && !ds.ignored.length)) { card.classList.add("hidden"); return; }
  card.classList.remove("hidden");
  const count = $("#settings-discoveries-count");
  if (count) count.textContent = ds.pending.length ? settingsT("{count} 个待确认", { count: settingsNumber(ds.pending.length) }) : settingsT("全部已处理");
  const rows = ds.pending.map(d => {
    const task = "volume:" + d.uuid, busy = SETTINGS.busy.has(task);
    return settingsHTML`<article class="settings-source"><div class="settings-source-top">${icon("box", 20)}<div class="settings-source-title"><strong>${esc(settingsDiscoveryName(d))}</strong><span class="mono">${esc(d.mount_point || "—")}</span></div>${settingsBadge(d.fs_type || "USB", "blue")}</div>
      <div class="settings-source-meta">${settingsBadge(busy ? "处理中…" : d.online ? "在位" : "已拔出", busy ? "info" : d.online ? "ok" : "warn")}<span>${esc(settingsVolumeSize(d.total_bytes))}</span>${d.label ? settingsHTML`<span class="mono">${esc(d.uuid)}</span>` : ""}</div>
      <div class="settings-source-actions">${settingsButton("settings-volume-mount", "挂载为音乐源", { id: d.uuid, admin: true, task, icon: "plus", className: "primary sm", blocked: !d.online || busy })}${settingsButton("settings-volume-ignore", "忽略", { id: d.uuid, admin: true, task, blocked: busy })}</div></article>`;
  }).join("");
  let ignoredBlock = "";
  if (ds.ignored.length) {
    const open = SETTINGS.ignoredOpen;
    ignoredBlock = settingsHTML`<div class="settings-ignored-volumes">
      ${settingsButton("settings-volume-toggle-ignored", open ? settingsT("收起已忽略的 U 盘") : settingsT("{count} 个 U 盘已忽略", { count: settingsNumber(ds.ignored.length) }), {})}
      ${open ? settingsHTML`<ul class="settings-roots-list">${ds.ignored.map(d => settingsHTML`<li><span>${esc(settingsDiscoveryName(d))} · ${esc(settingsVolumeSize(d.total_bytes))}</span><span class="btn-row">${settingsButton("settings-volume-unignore", "恢复提示", { id: d.uuid, admin: true, task: "volume:" + d.uuid, icon: "undo" })}</span></li>`).join("")}</ul>` : ""}</div>`;
  }
  body.innerHTML = (rows ? settingsHTML`<div class="settings-source-list">${rows}</div>` : "") + settingsHTML`${settingsNote("确认后才会挂载并扫描；忽略记住卷 UUID，下次插入不再提示。", "info")}` + ignoredBlock;
  settingsApplyAccess();
}
async function settingsVolumeAction(uuid, action, okMessage) {
  if (!settingsRequireAdmin()) return;
  const task = "volume:" + uuid;
  if (SETTINGS.busy.has(task)) return;
  try {
    SETTINGS.busy.add(task);
    settingsPaintDiscoveries();
    await api("POST", `/volumes/${encodeURIComponent(uuid)}/${action}`, null);
    if (action === "unignore") SETTINGS.ignoredOpen = true;
    if (okMessage) settingsToast(okMessage, "ok");
    if (action === "mount") await refreshSettings(); else settingsRefreshFolders(() => true);
  } catch (e) {
    settingsToast(e.message || settingsT("操作失败，请稍后重试。"), "err");
  } finally {
    SETTINGS.busy.delete(task);
    settingsPaintDiscoveries();
  }
}
function settingsMountKind(m) { return m.kind === "local" ? "local" : m.kind === "webdav" ? "webdav" : m.kind === "baidu" ? "baidu" : "smb"; }
function settingsDavHost(url) {
  const raw = String(url || "");
  try { return new URL(raw).host || raw; } catch (e) { return raw; }
}
function settingsMountLabel(m) {
  const kind = settingsMountKind(m);
  if (kind === "local") return m.target;
  if (kind === "webdav") return settingsDavHost(m.base_url) + (settingsDavNormPath(m.remote_path) || "/");
  if (kind === "baidu") return (m.host || settingsT("百度网盘")) + ":" + (settingsDavNormPath(m.remote_path) || "/");
  return settingsHTML`${m.host}/${m.share}`;
}
// A WebDAV source carries an operator-chosen label in the same column SMB uses for the
// share name, so the card shows both: the label the operator gave it and the remote
// address the index actually points at.
function settingsMountTitle(m) {
  const kind = settingsMountKind(m), label = settingsMountLabel(m);
  if (kind === "local") return m.share || label;
  if (kind === "webdav") return m.share ? m.share + " · " + label : label;
  if (kind === "baidu") return m.share ? m.share + " · " + label : label;
  return label;
}
const DAV_TLS_LABELS = { verify: "校验系统证书", pin: "钉扎证书指纹", insecure: "不校验证书（危险）" };
function settingsDavTls(mode) { return settingsT(DAV_TLS_LABELS[mode] || DAV_TLS_LABELS.verify); }
// Remote paths are server-controlled text: they only ever travel as a "/"-rooted path, so
// a listing that tries to walk out of the mounted tree is dropped instead of echoed back.
function settingsDavNormPath(value) {
  const raw = String(value ?? "").trim();
  if (!raw || raw === "." || raw === "/") return "/";
  const withRoot = raw.startsWith("/") ? raw : "/" + raw;
  if (withRoot.split("/").includes("..")) return null;
  return withRoot.length > 1 ? withRoot.replace(/\/+$/, "") : "/";
}
// The card needs one number per source, so it reads the materialized per-source rows out
// of /library/stats instead of the folders browse. That endpoint grouped the whole catalog
// to answer it: 2.5 s of the single SQLite connection for a card that shows a dozen rows,
// and every page beyond the first had to be fetched one after another.
async function settingsRefreshFolders(current) {
  const [mounts, stats, discoveries] = await Promise.allSettled([
    api("GET", "/mounts"), api("GET", "/library/stats"), api("GET", "/volumes/discoveries")
  ]);
  if (!current()) return;
  // A discovery-list failure must not block source management; the card just
  // stays hidden until the next refresh.
  if (discoveries.status === "fulfilled" && Array.isArray(discoveries.value?.pending)) {
    SETTINGS.discoveries = { pending: discoveries.value.pending, ignored: Array.isArray(discoveries.value.ignored) ? discoveries.value.ignored : [] };
  } else if (SETTINGS.discoveries === null) {
    SETTINGS.discoveries = { pending: [], ignored: [] };
  }
  settingsPaintDiscoveries();
  if (mounts.status === "rejected") throw mounts.reason;
  if (!Array.isArray(mounts.value)) throw new Error("音乐源响应格式不正确");
  SETTINGS.mounts = mounts.value; S.mounts = mounts.value;
  SETTINGS.counts = new Map();
  const note = $("#settings-count-note");
  const counts = stats.status === "fulfilled" && stats.value && typeof stats.value === "object" ? stats.value : null;
  if (!counts) {
    if (note) note.innerHTML = settingsNote("目录曲目计数暂不可用，源管理仍可使用；不会退回全量曲目请求。", "warn");
    settingsPaintSources();
    return;
  }
  // A source with no row is a source that has never been counted, not a source with no
  // music, so it is left out of the map and the card marks it with — like before.
  for (const m of SETTINGS.mounts) {
    const count = Number(counts["source_tracks:" + m.id]);
    if (Number.isFinite(count) && count >= 0) SETTINGS.counts.set(m.id, count);
  }
  if (note) note.innerHTML = "";
  settingsPaintSources();
}
// settingsRefreshAllowedRoots loads the persisted whitelist and paints it into the
// folders card. A missing row means the environment variable is the only source, so
// the card shows the current roots but marks them as env-only.
async function settingsRefreshAllowedRoots() {
  const el = $("#settings-roots-list"); if (!el) return;
  const status = $("#settings-roots-status");
  try {
    const data = await api("GET", "/settings/allowed-roots");
    if (!data || !Array.isArray(data.roots)) throw new Error(settingsT("白名单响应格式不正确"));
    SETTINGS.allowedRoots = data.roots;
    settingsPaintAllowedRoots(data.roots, data.stored, data.env_only);
    if (status) status.textContent = data.env_only ? settingsT("仅环境变量") : data.stored ? settingsT("已保存") : "";
  } catch (e) {
    el.innerHTML = settingsNote(settingsT("白名单读取失败：") + esc(e.message), "warn");
  }
}
function settingsPaintAllowedRoots(roots, stored, envOnly) {
  const el = $("#settings-roots-list"); if (!el) return;
  const input = $("#settings-roots-input");
  if (input) input.value = roots.join("\n");
  if (!roots.length) {
    el.innerHTML = settingsNote(envOnly ? settingsT("环境变量未设置，任何绝对目录均可添加。") : settingsT("白名单为空，任何绝对目录均可添加。"), stored || envOnly ? "info" : "");
    return;
  }
  el.innerHTML = settingsHTML`<ul class="settings-roots-list">${roots.map(r => settingsHTML`<li class="mono">${esc(r)}</li>`).join("")}</ul>`;
}
// settingsSaveAllowedRoots persists the whitelist from the textarea. Empty input
// clears the row so the environment variable takes over again.
async function settingsSaveAllowedRoots() {
  const input = $("#settings-roots-input"); if (!input) return;
  const errEl = $("#settings-roots-error");
  const roots = input.value.split("\n").map(s => s.trim()).filter(Boolean);
  try {
    SETTINGS.busy.add("settings-roots-save");
    const data = await api("PATCH", "/settings/allowed-roots", { roots });
    if (errEl) errEl.innerHTML = "";
    settingsPaintAllowedRoots(data.roots, data.stored, data.env_only);
    const status = $("#settings-roots-status");
    if (status) status.textContent = data.stored ? settingsT("已保存") : "";
  } catch (e) {
    if (errEl) errEl.innerHTML = settingsNote(settingsT("保存失败：") + esc(e.message), "error");
  } finally {
    SETTINGS.busy.delete("settings-roots-save");
  }
}
function settingsPaintSources() {
  const el = $("#settings-sources"); if (!el) return;
  const archivedCount = SETTINGS.mounts.filter(m => m.status === "archived").length;
  const count = $("#settings-source-count"); if (count) count.textContent = settingsT("{configured} 个已配置 · {archived} 个保留索引", { configured: settingsNumber(SETTINGS.mounts.length - archivedCount), archived: settingsNumber(archivedCount) });
  if (!SETTINGS.mounts.length) { el.innerHTML = settingsNote("还没有音乐源。先添加本地目录、NAS 共享或 WebDAV 网盘，然后更新扫描。"); return; }
  // 每行只露 更新扫描 / 编辑源 / 更多…，其余操作收在“更多…”菜单里，删除类操作保留各自的确认框。
  el.innerHTML = settingsHTML`<div class="settings-source-list">${SETTINGS.mounts.map(m => {
    const kind = settingsMountKind(m), local = kind === "local", dav = kind === "webdav", baidu = kind === "baidu";
    const mounted = m.status === "mounted", archived = m.status === "archived";
    const task = "mount:" + m.id, scanning = m.status === "scanning" || SETTINGS.scanWatch === m.id, busy = SETTINGS.busy.has(task) || scanning;
    const options = { id: m.id, admin: true, task, blocked: scanning };
    // 网盘与 WebDAV 源不经内核挂载，取流走客户端：写「已挂载」会让人以为磁盘探针
    // 能巡检它，而 /proc/mounts 里根本没有对应条目（IP 漂移或重启后尤其误导）。
    const clientRead = baidu || dav;
    const status = scanning ? "扫描中" : archived ? "已移除 · 索引保留" : mounted ? local ? "可用" : clientRead ? "已连接（客户端读取）" : "已挂载" : m.status === "unmounted" ? local ? "已停用" : clientRead ? "未连接" : "未挂载" : m.status === "error" ? "连接异常" : m.status || "未知";
    const scan = m.scan_result || {};
    const lastScan = Number.isFinite(m.last_scan) && m.last_scan > 0 ? settingsDate(m.last_scan * 1000, { dateStyle: "medium", timeStyle: "medium" }) : settingsT("尚无记录");
    return settingsHTML`<article class="settings-source"><div class="settings-source-top">${icon(local ? "folder" : dav ? "globe" : baidu ? "cloud" : "server", 20)}<div class="settings-source-title"><strong>${esc(settingsMountTitle(m))}</strong><span class="mono">${esc(m.target || "—")}</span></div>${settingsBadge(local ? "本地目录" : dav ? "WebDAV 网盘" : baidu ? "百度网盘" : "NAS / SMB", local ? "info" : dav ? "blue" : baidu ? "blue" : "violet")}</div>
      <div class="settings-source-meta">${settingsBadge(busy ? "操作进行中" : status, busy ? "info" : mounted ? "ok" : "warn")}<span>${esc(SETTINGS.counts.has(m.id) ? settingsT("{count} 首已索引", { count: settingsNumber(SETTINGS.counts.get(m.id)) }) : settingsT("曲目数 —"))}</span>${dav ? settingsHTML`<span>${esc(settingsT("TLS 校验：{mode}", { mode: settingsDavTls(m.tls_mode) }))} · ${esc(settingsT(m.has_credential ? "凭据已保存" : "未保存凭据"))}</span>` : baidu ? settingsHTML`<span>${esc(settingsT(m.has_credential ? "授权令牌已保存" : "未授权"))}</span>` : local ? "" : settingsHTML`<span>SMB ${esc(m.version || "3.0")} · ${esc(settingsT(m.writable ? "可写" : "只读"))}</span>`}</div>
      <p class="settings-small">${esc(settingsT("上次成功扫描：{date}", { date: lastScan }))}${esc(m.last_scan > 0 ? settingsT(" · 新增 {added} / 更新 {updated} / 未变 {unchanged} / 缺失 {removed}", { added: settingsNumber(scan.added ?? 0), updated: settingsNumber(scan.updated ?? 0), unchanged: settingsNumber(scan.unchanged ?? 0), removed: settingsNumber(scan.removed ?? 0) }) : settingsT(" · 旧索引仍保留，首次更新会补齐文件指纹"))}${esc(Number(scan.ignored) > 0 ? settingsT(" · 排除 {ignored}", { ignored: settingsNumber(scan.ignored) }) : "")}</p>
      ${archived ? settingsHTML`<p class="settings-small">${esc(settingsT(dav ? "重新添加同一地址即可复用索引；WebDAV 凭据已移除，需要认证时请先编辑源。" : baidu ? "重新添加同一目录即可复用索引；百度网盘授权已移除，需要时请先重新授权。" : "重新添加同一地址或连接即可复用索引；NAS 凭据已移除，需要认证时请先编辑源。"))}</p>` : ""}
      ${m.detail ? settingsHTML`<p class="settings-source-detail">${esc(m.detail)}</p>` : ""}
      ${settingsAdmin() ? settingsMountScanRow(m) : ""}
      <div class="settings-source-actions">${settingsButton("settings-mount-action", scanning ? "扫描中…" : "更新扫描", { ...options, icon: "refresh", legacy: "lib-scan", blocked: scanning || !mounted })}
        ${settingsButton("settings-mount-edit", "编辑源", { ...options, icon: "edit" })}
        <details class="settings-source-more"><summary>${esc(settingsT("更多…"))}</summary><div class="settings-source-more-list">${settingsButton("settings-mount-action", "重新读取全部文件…", { ...options, legacy: "lib-scan-full", blocked: scanning || !mounted })}
        ${settingsButton("settings-mount-action", archived ? "重新连接" : mounted ? local ? "停用目录" : "卸载共享" : local ? "启用目录" : "挂载共享", { ...options, legacy: mounted ? "lib-unmount" : "lib-mount" })}
        ${baidu && !archived ? settingsButton("settings-mount-reauth", "重新授权", { ...options }) : ""}${settingsButton("settings-mount-test", "连接检测", { ...options, blocked: scanning || (!local && !dav && !baidu && !mounted) })}${archived ? "" : settingsHTML`<span class="settings-source-danger">${settingsButton("settings-mount-action", "移除并保留索引…", { ...options, legacy: "lib-archive", className: "danger sm" })}${settingsButton("settings-mount-action", "删除该源及其索引…", { ...options, legacy: "lib-delete", className: "danger sm" })}</span>`}</div></details></div><div id="scan-prog-${esc(m.id)}" class="settings-scan-prog" role="status"></div><div class="settings-test-result" data-settings-test-result="${esc(m.id)}" role="status"></div></article>`;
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
// Automatic incremental scanning is configured per music source: this row is the only
// entry point. The bounds mirror library.MinAutoScanMinutes/MaxAutoScanMinutes; the
// startup configuration still supplies the default interval (two hours, matching
// library.defaultAutoScanInterval and HIFIHUB_AUTO_SCAN_INTERVAL) and a server-wide kill
// switch, but the page has no global control any more.
const AUTO_SCAN_MIN = 1, AUTO_SCAN_MAX = 43200, AUTO_SCAN_DEFAULT_MINUTES = 120;
const AUTO_SCAN_TOASTS = {
  off: "该音乐源已退出自动扫描，手动更新扫描不受影响。",
  on: "该音乐源已启用自动扫描，会按这里的间隔补扫增量。"
};
// The exclusion list takes effect on a walk, not on a save, so the confirmation says when
// and what it does — including that it leaves the files and the taste records alone, which
// is the first thing anyone asks about a setting that removes index rows.
const IGNORE_DIRS_TOAST = "忽略目录已保存：下次更新扫描时清理这些目录的索引行，盘上文件与收藏、播放记录不受影响。";
// A source stores auto_scan 0 (off) or 1 (on); the legacy -1 and any value the console
// could not have written both read as on, which is what the old "follow the global
// card" row meant. scan_interval_min 0 stands for the startup default, shown here as
// 30 minutes so the field is never blank.
function settingsScanStored(m) {
  const minutes = Number(m.scan_interval_min);
  return {
    enabled: Number(m.auto_scan) !== 0,
    minutes: Number.isInteger(minutes) && minutes >= AUTO_SCAN_MIN && minutes <= AUTO_SCAN_MAX ? minutes : AUTO_SCAN_DEFAULT_MINUTES,
    ignore: settingsIgnoreLines(m.ignore_dirs).join("\n")
  };
}
// settingsIgnoreLines splits an exclusion list the way the server reads it: one directory
// per line, blank and whitespace-only lines dropped, and repeated names folded to the first
// spelling. Line endings from a textarea are normalized here so a Windows browser does not
// look like it changed the setting, and the fold keeps the save button from waking on an
// entry that was already there.
function settingsIgnoreLines(text) {
  const seen = new Set();
  const out = [];
  for (const line of String(text == null ? "" : text).split(/\r?\n/)) {
    const entry = line.trim();
    const key = entry.toLowerCase();
    if (!entry || seen.has(key)) continue;
    seen.add(key);
    out.push(entry);
  }
  return out;
}
function settingsMountScanRow(m) {
  const stored = settingsScanStored(m), id = m.id;
  return settingsHTML`<form class="settings-source-scan" data-settings-form="settings-mount-scan-save" data-id="${esc(id)}"><fieldset data-settings-admin data-settings-task="scan:${esc(id)}">
    <label class="switch"><input type="checkbox" id="settings-scan-${esc(id)}-enabled" data-id="${esc(id)}" data-change="settings-mount-scan"${stored.enabled ? " checked" : ""}><span class="track"></span><span class="sw-lbl">自动扫描</span></label>
    <label class="field${stored.enabled ? "" : " hidden"}" id="settings-scan-${esc(id)}-interval-field" for="settings-scan-${esc(id)}-interval"><span>间隔（分钟）</span><input class="inp" id="settings-scan-${esc(id)}-interval" data-id="${esc(id)}" data-change="settings-mount-scan" type="number" min="${AUTO_SCAN_MIN}" max="${AUTO_SCAN_MAX}" step="1" value="${esc(String(stored.minutes))}"${stored.enabled ? "" : " disabled"}"></label>
    <label class="field settings-scan-ignore" id="settings-scan-${esc(id)}-ignore-field" for="settings-scan-${esc(id)}-ignore"><span>忽略目录（每行一个）</span><textarea class="inp" id="settings-scan-${esc(id)}-ignore" data-id="${esc(id)}" data-change="settings-mount-scan" rows="2" spellcheck="false" placeholder="Sample">${esc(stored.ignore)}</textarea></label>
    ${settingsButton("settings-mount-scan-save", "保存扫描设置", { id, domId: "settings-scan-" + id + "-save", admin: true, task: "scan:" + id, blocked: true })}
    <div class="f-hint">${esc(settingsT("路径相对于该音乐源的根目录；只填文件夹名则在任意层级生效。被忽略的目录不建立索引，已有索引行会在下次更新扫描时清理，盘上文件与收藏、播放记录不受影响。"))}</div>
    <div class="f-hint">${esc(settingsT("关闭后该源只在手动更新扫描时补索引；间隔可设 {min} 至 {max} 分钟，默认为 {default} 分钟。", { min: settingsNumber(AUTO_SCAN_MIN), max: settingsNumber(AUTO_SCAN_MAX), default: settingsNumber(AUTO_SCAN_DEFAULT_MINUTES) }))}</div>
  </fieldset></form>
  <div id="settings-scan-error-${esc(id)}" role="status"></div>`;
}
function settingsScanRead(id) {
  const enabled = Boolean($("#settings-scan-" + id + "-enabled")?.checked);
  const minutes = Number(String($("#settings-scan-" + id + "-interval")?.value ?? "").trim());
  return {
    enabled, minutes,
    // Normalized the way the server normalizes it, so a save is judged against what would
    // actually be written rather than against the keystrokes.
    ignore: settingsIgnoreLines($("#settings-scan-" + id + "-ignore")?.value).join("\n"),
    // A source that is switched off has no visible interval, so the hidden field's
    // leftover number must not decide whether the row can be saved.
    intervalValid: !enabled || (Number.isInteger(minutes) && minutes >= AUTO_SCAN_MIN && minutes <= AUTO_SCAN_MAX)
  };
}
// The row writes only through its own button, so the button is the guard: it stays
// blocked while the interval is out of range or nothing was changed. Switching a source
// off hides the interval instead of clearing it, so re-enabling restores the rhythm the
// operator had set.
function settingsScanSync(id) {
  const m = SETTINGS.mounts.find(x => x.id === id); if (!m) return;
  const read = settingsScanRead(id), stored = settingsScanStored(m);
  const field = $("#settings-scan-" + id + "-interval-field"), interval = $("#settings-scan-" + id + "-interval"), save = $("#settings-scan-" + id + "-save");
  if (field) field.classList.toggle("hidden", !read.enabled);
  if (interval) interval.disabled = !read.enabled;
  if (!save) return;
  const unchanged = read.enabled === stored.enabled && read.ignore === stored.ignore && (!read.enabled || read.minutes === stored.minutes);
  const blocked = !read.intervalValid || SETTINGS.busy.has("scan:" + id) || unchanged;
  if (blocked) save.dataset.settingsBlocked = "true"; else delete save.dataset.settingsBlocked;
  save.disabled = blocked || !settingsAdmin();
}
// PATCH replaces the whole editable record, so the row echoes the source's identity
// back unchanged — a blank password keeps the stored credential, which never travels
// to the browser — and states the two scan columns and the exclusion list explicitly.
// They are pointers on the server: leaving them out means "keep what is stored", which
// cannot express a change to the interval the row still shows or a list being emptied.
function settingsScanBody(m, read) {
  const kind = settingsMountKind(m);
  const base = kind === "local"
    ? { kind: "local", path: m.target, share: m.share || "", text_encoding: m.text_encoding || "auto" }
    // cert_pin and password go out empty unless the row carried them: the server reads a
    // blank credential as "keep what is stored", the same rule the password column uses.
    : kind === "webdav"
      ? { kind: "webdav", base_url: m.base_url, remote_path: m.remote_path || "/", username: m.username || "", password: "", tls_mode: m.tls_mode || "verify", cert_pin: m.cert_pin || "", text_encoding: m.text_encoding || "auto", share: m.share || "" }
      : kind === "baidu"
        ? { kind: "baidu", host: m.host, remote_path: m.remote_path || "/", password: "", text_encoding: m.text_encoding || "auto", share: m.share || "" }
        : { kind: "smb", host: m.host, share: m.share, username: m.username || "", password: "", domain: m.domain || "", version: m.version || "3.0", text_encoding: m.text_encoding || "auto", writable: !!m.writable };
  const stored = settingsScanStored(m);
  return Object.assign(base, { auto_scan: read.enabled ? 1 : 0, scan_interval_min: read.enabled ? read.minutes : stored.minutes, ignore_dirs: read.ignore });
}
async function settingsSaveMountScan(id) {
  const m = SETTINGS.mounts.find(x => x.id === id), task = "scan:" + id, errorId = "settings-scan-error-" + id;
  if (!m || SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;
  const read = settingsScanRead(id);
  const stored = settingsScanStored(m);
  if (!read.intervalValid) {
    settingsError(errorId, settingsT("扫描间隔须为 {min} 至 {max} 分钟的整数。", { min: settingsNumber(AUTO_SCAN_MIN), max: settingsNumber(AUTO_SCAN_MAX) }));
    $("#settings-scan-" + id + "-interval")?.focus?.();
    return;
  }
  settingsError(errorId, "");
  SETTINGS.busy.add(task); settingsApplyAccess();
  try {
    const next = await api("PATCH", `/mounts/${enc(id)}`, settingsScanBody(m, read));
    if (!next || next.id !== id) throw new Error("自动扫描设置未返回确认，请刷新后重试。");
    SETTINGS.mounts = SETTINGS.mounts.map(x => x.id === id ? next : x); S.mounts = SETTINGS.mounts;
    // One sentence per save, because a toast is translated as a whole phrase. When the
    // exclusion list changed the row is about to re-index, so that is what gets said; a
    // save that only moved the schedule keeps the sentence it always kept.
    settingsToast(read.ignore !== stored.ignore ? IGNORE_DIRS_TOAST : (read.enabled ? AUTO_SCAN_TOASTS.on : AUTO_SCAN_TOASTS.off), "ok");
    settingsPaintSources();
  } catch (e) { await settingsFailure(e, errorId); }
  finally { SETTINGS.busy.delete(task); settingsApplyAccess(); }
}
// --- 重复目录复核 ---
// The same recordings reach the index twice when an album sits on the NAS and again inside a
// netdisk archive, or when one 分卷 is mirrored into another volume of the very same netdisk.
// tracks.dup_of cannot see either case — it only compares files inside one folder of one source —
// so an album card simply lists the same track set two, three or four times. The server collects
// those folders after any scan that moved rows (internal/library/dupdirs.go) and this panel is
// the review. The only thing it can do is append the chosen folders to that source's 忽略目录
// field: files on the netdisk and on the NAS are never touched, and the album view clears up on
// the next incremental scan of that source.
const IGNORE_MAX_ENTRIES = 200, IGNORE_MAX_ENTRY_BYTES = 300, IGNORE_MAX_BYTES = 8000;
function settingsDupKey(member) { return member.source_id + "\u0000" + String(member.dir).toLowerCase(); }
// The exclusion column is capped by its stored byte length, not by how many characters a folder
// name looks like: a Chinese name costs three bytes per character, so an estimate built on
// .length would let a write through that the server then refuses.
function settingsUtf8Length(text) {
  const raw = String(text == null ? "" : text);
  if (typeof TextEncoder !== "undefined") return new TextEncoder().encode(raw).length;
  let bytes = 0;
  for (const ch of raw) {
    const code = ch.codePointAt(0);
    bytes += code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4;
  }
  return bytes;
}
function settingsDupSource(id) { return SETTINGS.mounts.find(m => m.id === id) || null; }
function settingsDupSelected() {
  return (SETTINGS.dupRows || []).filter(m => SETTINGS.dupPicked.has(settingsDupKey(m))).map(m => ({ source_id: m.source_id, dir: m.dir }));
}
// A fresh read pre-selects every copy that is not the one the server suggests keeping, which is
// the local-priority rule from internal/library/dupdirs.go: the NAS or the server's own disk
// stays indexed and the netdisk mirror is what gets offered for exclusion. Partial duplicates
// are listed but never pre-selected by the server, so they arrive unchecked here too.
function settingsDupDefaultPicked(review) {
  const picked = new Set();
  for (const group of (review && Array.isArray(review.groups)) ? review.groups : []) {
    for (const member of (group && Array.isArray(group.members)) ? group.members : []) {
      if (member.status === "pending" && !member.keep) picked.add(settingsDupKey(member));
    }
  }
  return picked;
}
function settingsApplyDupReview(review) {
  const ok = !!review && typeof review.preview_token === "string" && !!review.preview_token && Array.isArray(review.groups);
  SETTINGS.dupReview = ok ? review : null;
  SETTINGS.dupRows = [];
  if (ok) SETTINGS.dupPicked = settingsDupDefaultPicked(review);
  settingsPaintDupDirs();
  return ok;
}
// settingsDupPressure estimates what each touched source's exclusion list becomes. It is a
// warning only: the server's own normalizer folds case-duplicate entries and is what refuses an
// oversized list, so a guess must never block the write on its own.
function settingsDupPressure(items) {
  const rows = new Map();
  for (const member of items) {
    const source = settingsDupSource(member.source_id);
    if (!source) continue;
    let row = rows.get(member.source_id);
    if (!row) {
      const lines = settingsIgnoreLines(source.ignore_dirs);
      row = { title: settingsMountTitle(source), entries: lines.length, bytes: lines.reduce((n, line) => n + settingsUtf8Length(line) + 1, 0), over: 0 };
      rows.set(member.source_id, row);
    }
    row.entries += 1;
    row.bytes += settingsUtf8Length(member.dir) + 1;
    if (settingsUtf8Length(member.dir) > IGNORE_MAX_ENTRY_BYTES) row.over += 1;
  }
  return rows;
}
function settingsDupPressureNote(items) {
  const notes = [];
  for (const row of settingsDupPressure(items).values()) {
    if (row.entries > IGNORE_MAX_ENTRIES) notes.push(settingsT("「{source}」的忽略目录会超过 {max} 条上限，请先精简或改填上层目录。", { source: row.title, max: settingsNumber(IGNORE_MAX_ENTRIES) }));
    else if (row.bytes > IGNORE_MAX_BYTES) notes.push(settingsT("「{source}」的忽略目录会超过 {max} 字节上限，请先精简或改填上层目录。", { source: row.title, max: settingsNumber(IGNORE_MAX_BYTES) }));
    if (row.over) notes.push(settingsT("「{source}」有 {count} 个目录的路径长过单条上限，可能被拒绝。", { source: row.title, count: settingsNumber(row.over) }));
  }
  return notes.join(" ");
}
function settingsDupKindBadge(source) {
  if (!source) return settingsBadge("已移除的源", "warn");
  const kind = settingsMountKind(source);
  return settingsBadge(kind === "local" ? "本地目录" : kind === "webdav" ? "WebDAV 网盘" : kind === "baidu" ? "百度网盘" : "NAS / SMB", kind === "local" ? "info" : kind === "smb" ? "violet" : "blue");
}
function settingsDupCount() {
  const el = $("#settings-dup-count"); if (!el) return;
  const review = SETTINGS.dupReview;
  if (!review) { el.textContent = settingsAdmin() ? settingsT("正在读取…") : ""; return; }
  el.textContent = settingsT("{groups} 组重复 · 已选 {picked} 个目录", { groups: settingsNumber(review.group_total || 0), picked: settingsNumber(settingsDupSelected().length) });
}
// The two write buttons follow the tick state: with nothing checked there is nothing to confirm,
// and a request already in flight must not accept a second one. settingsApplyAccess turns the
// flag into the disabled attribute, so this only ever sets the intent.
function settingsDupSyncButtons() {
  const blocked = !settingsDupSelected().length || SETTINGS.busy.has("dup-apply");
  const root = $("#settings-dup-dirs-list");
  if (!root) return;
  for (const act of ["settings-dup-exclude", "settings-dup-dismiss"]) {
    for (const el of root.querySelectorAll('[data-act="' + act + '"]')) {
      if (blocked) el.dataset.settingsBlocked = "true"; else delete el.dataset.settingsBlocked;
    }
  }
  settingsApplyAccess();
}
// The dismissed folders this page can see. Undo is sent as an explicit list because that is the
// same contract the exclusion uses — a bare "undo everything" would mark rows the operator never
// looked at — so a list longer than this page undoes one page at a time and stays visible until
// it is empty.
function settingsDupDismissedMembers() {
  const out = [];
  for (const group of (SETTINGS.dupReview && Array.isArray(SETTINGS.dupReview.groups)) ? SETTINGS.dupReview.groups : []) {
    for (const member of (group && Array.isArray(group.members)) ? group.members : []) {
      if (member.status === "dismissed") out.push({ source_id: member.source_id, dir: member.dir });
    }
  }
  return out;
}
const SETTINGS_DUP_PAGE_SIZE = 20;
function settingsDupPager(zone, page, pages) {
  if (pages < 2) return "";
  const btn = (dir, glyph, disabled) => `<button type="button" class="btn ghost xs" data-act="settings-dup-page" data-zone="${zone}" data-dir="${dir}"${disabled ? " disabled" : ""} aria-label="${esc(settingsT(dir === "prev" ? "上一页" : "下一页"))}">${glyph}</button>`;
  return settingsHTML`<div class="settings-dup-pager">${btn("prev", "‹", page <= 1)}<span class="settings-small">${esc(settingsT("第 {page} / {pages} 页", { page: settingsNumber(page), pages: settingsNumber(pages) }))}</span>${btn("next", "›", page >= pages)}</div>`;
}
// Page-wide shortcut: apply the suggestion (ignore every redundant copy) to every unreviewed
// group on the page being looked at, so a big backlog drains twenty groups at a time.
function settingsDupApplyPage() {
  const seen = new Set();
  const items = [];
  for (const gid of SETTINGS.dupPageGids || []) {
    for (const it of settingsDupGroupRedundant(gid)) {
      const k = it.source_id + "||" + it.dir;
      if (!seen.has(k)) { seen.add(k); items.push(it); }
    }
  }
  if (!items.length) { settingsToast("本页没有可按建议处理的目录。", "warn"); return; }
  return settingsDupExclude(items);
}
function settingsPaintDupDirs() {
  const el = $("#settings-dup-dirs-list"); if (!el) return;
  const review = SETTINGS.dupReview;
  if (!review) {
    el.innerHTML = settingsNote(settingsAdmin() ? "正在读取重复目录清单…" : "解锁管理员后读取重复目录清单。");
    SETTINGS.dupRows = []; SETTINGS.dupGroups = []; SETTINGS.dupDone = []; SETTINGS.dupPageGids = [];
    SETTINGS.dupPagePending = 1; SETTINGS.dupPageDone = 1;
    settingsDupCount(); settingsApplyAccess();
    return;
  }
  const rows = [];
  const blocks = [];
  const pendingEntries = [];
  const doneEntries = [];
  const groups = Array.isArray(review.groups) ? review.groups : [];
  SETTINGS.dupGroups = []; SETTINGS.dupDone = []; SETTINGS.dupPageGids = [];
  for (const group of groups) {
    const members = Array.isArray(group.members) ? group.members : [];
    if (members.length < 2) continue;
    const title = group.album ? (group.artist ? group.artist + " — " + group.album : group.album) : members[0].dir;
    const groupKeys = [];
    let openRedundant = 0;
    const lines = members.map(member => {
      const selectable = member.status === "pending";
      if (selectable) { rows.push(member); groupKeys.push(settingsDupKey(member)); if (!member.keep) openRedundant += 1; }
      const source = settingsDupSource(member.source_id);
      const checked = selectable && SETTINGS.dupPicked.has(settingsDupKey(member));
      const state = member.keep ? settingsBadge("建议保留", "ok") : member.status === "excluded" ? settingsBadge("已忽略", "warn") : member.status === "dismissed" ? settingsBadge("已标记不重复", "") : "";
      return settingsHTML`<li class="settings-dup-member"><label class="settings-dup-pick"><input type="checkbox" id="settings-dup-${rows.length - 1}" data-change="settings-dup-pick" data-idx="${rows.length - 1}"${selectable ? "" : " disabled"}${checked ? " checked" : ""}><span></span></label><div class="settings-dup-body"><div class="settings-source-meta">${settingsDupKindBadge(source)}<strong>${esc(source ? settingsMountTitle(source) : member.source_id)}</strong>${state}</div><div class="settings-dup-path mono">${esc(member.dir)}</div><div class="settings-small">${esc(settingsT("{files} 首 · {size} · 与保留副本重合 {pct}%", { files: settingsNumber(member.files), size: settingsVolumeSize(member.bytes), pct: settingsNumber(member.overlap) }))}</div></div></li>`;
    }).join("");
    // The suggested-keep row stays pending on the server forever (keep is a flag, not a status),
    // so folding tracks only the redundant copies: once every non-keep row is handled the group
    // is done and the keep row rides along inside the collapsed block.
    const pending = openRedundant > 0;
    let groupBtn = "";
    if (pending) {
      const gid = pendingEntries.length;
      SETTINGS.dupGroups.push(groupKeys);
      groupBtn = settingsButton("settings-dup-group", "本组全选", { admin: true, className: "ghost xs", id: String(gid) })
        + settingsButton("settings-dup-gexclude", "忽略本组冗余", { admin: true, className: "danger xs", id: String(gid), task: "dup-apply" })
        + settingsButton("settings-dup-gdismiss", "本组标记不重复", { admin: true, className: "ghost xs", id: String(gid), task: "dup-apply" });
    } else {
      const dismissedItems = [], excludedItems = [];
      for (const m of members) {
        if (m.status === "dismissed") dismissedItems.push({ source_id: m.source_id, dir: m.dir });
        else if (m.status === "excluded") excludedItems.push({ source_id: m.source_id, dir: m.dir });
      }
      if (dismissedItems.length) groupBtn = settingsButton("settings-dup-gundo", "撤销标记", { admin: true, className: "ghost xs", id: String(doneEntries.length), task: "dup-apply" });
      SETTINGS.dupDone.push({ dismissed: dismissedItems, excluded: excludedItems });
    }
    const block = settingsHTML`<article class="settings-dup-group"><div class="settings-dup-head"><strong>${esc(title)}</strong><span class="btn-row">${settingsBadge(group.verdict === "full" ? "完全重复" : "部分重复", group.verdict === "full" ? "warn" : "info")}${settingsBadge(settingsT("可清理 {files} 首 · {size}", { files: settingsNumber(group.drop_files || 0), size: settingsVolumeSize(group.drop_bytes || 0) }), "info")}${groupBtn}</span></div><ul class="settings-dup-members">${lines}</ul></article>`;
    if (pending) pendingEntries.push({ block }); else doneEntries.push({ block });
  }
  SETTINGS.dupRows = rows;
  // Two zones, each paginated at a fixed page size: unreviewed groups stay on top because that is
  // where the operator's attention belongs, reviewed ones keep a per-group undo instead of a fold.
  const dupPageSlice = (key, entries) => {
    const pages = Math.max(1, Math.ceil(entries.length / SETTINGS_DUP_PAGE_SIZE));
    const page = Math.min(Math.max(1, Number(SETTINGS[key]) || 1), pages);
    SETTINGS[key] = page;
    const start = (page - 1) * SETTINGS_DUP_PAGE_SIZE;
    return { page, pages, start, items: entries.slice(start, start + SETTINGS_DUP_PAGE_SIZE) };
  };
  const tab = SETTINGS.dupTab === "done" ? "done" : "pending";
  const tabBtn = (zone, count) => `<button type="button" role="tab" aria-selected="${tab === zone ? "true" : "false"}" class="dup-tab${tab === zone ? " on" : ""}" data-act="settings-dup-tab" data-zone="${zone}">${esc(settingsT(zone === "pending" ? "未复核 {count} 组" : "已复核 {count} 组", { count: settingsNumber(count) }))}</button>`;
  blocks.push(settingsHTML`<div class="settings-dup-tabs" role="tablist">${tabBtn("pending", pendingEntries.length)}${tabBtn("done", doneEntries.length)}</div>`);
  if (review.truncated) blocks.push(settingsNote(settingsT("清单按可清理的体积排序，这里只显示前 {count} 组。", { count: settingsNumber(review.group_limit || groups.length) }), "warn"));
  const active = tab === "done" ? doneEntries : pendingEntries;
  const view = dupPageSlice(tab === "done" ? "dupPageDone" : "dupPagePending", active);
  SETTINGS.dupPageGids = tab === "pending" ? view.items.map((_, i) => String(view.start + i)) : [];
  if (tab === "pending") {
    if (!active.length) blocks.push(settingsNote(doneEntries.length ? "没有未复核的组：全部都已处理完毕。切到「已复核」可以查看或撤销。" : "没有发现重复索引的目录：每份曲目目前只从一个位置进入索引。"));
    else blocks.push(settingsHTML`<div class="settings-dup-batch"><div><strong>${esc(settingsT("批量处理本页"))}</strong><p class="settings-small">${esc(settingsT("一次把本页 {count} 组的冗余副本全部忽略、保留建议副本；也可以逐组操作，或勾选后用底部按钮只处理勾选项。", { count: settingsNumber(view.items.length) }))}</p></div>${settingsButton("settings-dup-pageapply", settingsT("按建议忽略本页 {count} 组冗余", { count: settingsNumber(view.items.length) }), { admin: true, className: "danger sm", task: "dup-apply" })}</div>`);
  } else if (!active.length) blocks.push(settingsNote("还没有已复核的组：处理完成后会自动归到这里。"));
  else blocks.push(settingsNote(settingsT("加入忽略清单的副本请到对应音乐源的「忽略目录」里恢复；标记为不重复的可以在下面各组右侧一键撤销。")));
  blocks.push(...view.items.map(e => e.block));
  blocks.push(settingsDupPager(tab, view.page, view.pages));
  const picked = settingsDupSelected();
  const pressure = settingsDupPressureNote(picked);
  if (pressure) blocks.push(settingsNote(pressure, "warn"));
  const generated = Number(review.generated_at) > 0 ? settingsDate(Number(review.generated_at) * 1000, { dateStyle: "medium", timeStyle: "short" }) : "";
  const footer = [
    settingsButton("settings-dup-read", "重新读取", { icon: "refresh", admin: true, task: "dup-read", busyLabel: "正在读取…" }),
    settingsButton("settings-dup-all", "全选待确认", { admin: true, className: "ghost sm" }),
    settingsButton("settings-dup-none", "清空勾选", { admin: true, className: "ghost sm" }),
    settingsButton("settings-dup-exclude", "忽略所选目录…", { admin: true, task: "dup-apply", className: "danger sm", blocked: true }),
    settingsButton("settings-dup-dismiss", "所选标记为不重复", { admin: true, task: "dup-apply", blocked: true })
  ];
  const dismissed = settingsDupDismissedMembers();
  if (dismissed.length) footer.push(settingsButton("settings-dup-restore", settingsT("恢复 {count} 个已标记目录", { count: settingsNumber(dismissed.length) }), { admin: true, task: "dup-apply" }));
  blocks.push(settingsHTML`<div class="settings-dup-actions"><span class="btn-row">${footer.join("")}</span>${generated ? settingsHTML`<p class="settings-small">${esc(settingsT("清单来自 {time} 的索引重建。", { time: generated }))}</p>` : ""}</div>`);
  el.innerHTML = blocks.join("");
  settingsDupCount(); settingsDupSyncButtons(); settingsApplyAccess();
}
async function settingsDupRead() {
  if (SETTINGS.busy.has("dup-read") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.dupSeq;
  SETTINGS.busy.add("dup-read"); settingsApplyAccess(); settingsError("settings-dup-error", "");
  try {
    const review = await api("GET", "/settings/maintenance/dup-dirs");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    if (!settingsApplyDupReview(review)) throw new Error("重复目录清单响应格式不正确");
    settingsToast(review.group_total ? settingsT("{count} 组重复目录待确认。", { count: settingsNumber(review.group_total) }) : settingsT("没有发现重复索引的目录。"), "ok");
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    SETTINGS.dupReview = null; settingsPaintDupDirs();
    await settingsFailure(e, "settings-dup-error");
  } finally { SETTINGS.busy.delete("dup-read"); settingsApplyAccess(); }
}
function settingsDupToggle(idx) {
  const member = (SETTINGS.dupRows || [])[Number(idx)];
  if (!member) return;
  const key = settingsDupKey(member);
  if ($("#settings-dup-" + idx)?.checked) SETTINGS.dupPicked.add(key); else SETTINGS.dupPicked.delete(key);
  settingsDupCount(); settingsDupSyncButtons();
}
function settingsDupPickAll(on) {
  for (const member of SETTINGS.dupRows || []) {
    const key = settingsDupKey(member);
    if (on) SETTINGS.dupPicked.add(key); else SETTINGS.dupPicked.delete(key);
  }
  settingsPaintDupDirs();
}
function settingsDupGroupToggle(gid) {
  const keys = (SETTINGS.dupGroups || [])[Number(gid)];
  if (!keys || !keys.length) return;
  const on = !keys.every(key => SETTINGS.dupPicked.has(key));
  for (const key of keys) { if (on) SETTINGS.dupPicked.add(key); else SETTINGS.dupPicked.delete(key); }
  settingsPaintDupDirs();
}
// Items a per-group action button operates on: every pending non-keep member of that group,
// independent of the global tick state, so a group can be handled with one tap on a phone.
function settingsDupGroupRedundant(gid) {
  const keys = (SETTINGS.dupGroups || [])[Number(gid)];
  if (!keys || !keys.length) return [];
  return (SETTINGS.dupRows || [])
    .filter(m => !m.keep && keys.includes(settingsDupKey(m)))
    .map(m => ({ source_id: m.source_id, dir: m.dir }));
}
// After the server accepts a write the touched rows are terminal; painting that locally first
// folds the group right away instead of waiting for the read-back round trip.
function settingsDupMarkHandled(items, status) {
  for (const group of (SETTINGS.dupReview && Array.isArray(SETTINGS.dupReview.groups)) ? SETTINGS.dupReview.groups : []) {
    for (const member of (group && Array.isArray(group.members)) ? group.members : []) {
      if (items.some(it => it.source_id === member.source_id && String(it.dir) === String(member.dir))) member.status = status;
    }
  }
  for (const member of SETTINGS.dupRows || []) {
    if (items.some(it => it.source_id === member.source_id && String(it.dir) === String(member.dir))) SETTINGS.dupPicked.delete(settingsDupKey(member));
  }
}
async function settingsDupExclude(preset) {
  const review = SETTINGS.dupReview;
  if (!settingsRequireAdmin() || SETTINGS.busy.has("dup-apply")) return;
  if (!review || !review.preview_token) { settingsError("settings-dup-error", "请先重新读取清单。"); return; }
  const items = Array.isArray(preset) && preset.length ? preset : settingsDupSelected();
  if (!items.length) { settingsToast("请先勾选要忽略的目录。", "warn"); return; }
  const pressure = settingsDupPressureNote(items);
  const ok = await confirmDlg({
    title: settingsT("忽略这 {count} 个目录？", { count: settingsNumber(items.length) }),
    message: settingsT("只把它们追加到对应音乐源的「忽略目录」，下次更新扫描时清理这些目录的索引行；网盘和 NAS 上的文件、收藏与播放记录都不受影响。撤销请到该源的忽略目录里删除这些行。") + (pressure ? " " + pressure : ""),
    okText: settingsT("确认忽略并更新扫描"),
    danger: true
  });
  if (!ok) return;
  const epoch = SETTINGS.epoch, seq = SETTINGS.dupSeq;
  SETTINGS.busy.add("dup-apply"); settingsApplyAccess(); settingsError("settings-dup-error", "");
  try {
    const result = await api("POST", "/settings/maintenance/dup-dirs/exclude", { confirm: "EXCLUDE", preview_token: review.preview_token, items });
    if (!result || !Number.isFinite(result.excluded) || !Array.isArray(result.sources)) throw new Error("服务端未返回排除结果，请先刷新清单核实。");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    settingsToast(settingsT("已把 {count} 个目录加入忽略清单。", { count: settingsNumber(result.excluded) }), "ok");
    settingsDupMarkHandled(items, "excluded"); settingsPaintDupDirs();
    // The list takes effect on a walk, so the sources that changed are scanned now. A source that
    // is offline or already being scanned is not a failure — its next scheduled pass applies the
    // exclusion, which is what 忽略目录 has always meant.
    let started = 0;
    for (const row of result.sources) {
      try { await api("POST", `/mounts/${enc(row.source_id)}/scan`, {}); started++; } catch (e) { /* left to the scheduled pass */ }
    }
    await refreshSettings();
    if (!settingsHere() || epoch !== SETTINGS.epoch) return;
    if (started) settingsToast(settingsT("正在更新 {count} 个音乐源的扫描，完成后这些目录即从曲库消失。", { count: settingsNumber(started) }), "ok");
    else if (result.sources.length) settingsToast(settingsT("忽略目录已写入；对应音乐源暂时无法扫描，下次自动扫描会应用。"), "warn");
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    // A refused write changed nothing, but the list it was judged against may have moved; read it
    // back so the panel shows the folders the next confirmation will be about.
    if (e.code === "dup_dirs_stale" || e.code === "dup_dirs_selection_invalid" || e.code === "ignore_dirs_invalid") await settingsDupRead();
    await settingsFailure(e, "settings-dup-error");
  } finally { SETTINGS.busy.delete("dup-apply"); settingsApplyAccess(); }
}
async function settingsDupDismiss(undo, preset) {
  const review = SETTINGS.dupReview;
  if (!settingsRequireAdmin() || SETTINGS.busy.has("dup-apply")) return;
  if (!review || !review.preview_token) { settingsError("settings-dup-error", "请先重新读取清单。"); return; }
  const items = Array.isArray(preset) && preset.length ? preset : (undo ? settingsDupDismissedMembers() : settingsDupSelected());
  if (!items.length) { settingsToast(undo ? "没有已标记的目录。" : "请先勾选要标记的目录。", "warn"); return; }
  if (!undo) {
    const ok = await confirmDlg({
      title: settingsT("把这些目录当作不同的版本保留？"),
      message: settingsT("它们会继续留在曲库里，只是不再出现在这份清单中；下次扫描重建清单后仍可恢复提示。"),
      okText: settingsT("确认保留"),
      danger: false
    });
    if (!ok) return;
  }
  const epoch = SETTINGS.epoch, seq = SETTINGS.dupSeq;
  SETTINGS.busy.add("dup-apply"); settingsApplyAccess(); settingsError("settings-dup-error", "");
  try {
    const result = await api("POST", "/settings/maintenance/dup-dirs/dismiss", { confirm: "DISMISS", preview_token: review.preview_token, undo: !!undo, items });
    if (!result || !Number.isFinite(result.changed)) throw new Error("服务端未返回处理结果，请刷新清单核实。");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    settingsToast(result.undo ? settingsT("已恢复 {count} 个目录的提示。", { count: settingsNumber(result.changed) }) : settingsT("已把 {count} 个目录标记为不重复。", { count: settingsNumber(result.changed) }), "ok");
    settingsDupMarkHandled(items, undo ? "pending" : "dismissed"); settingsPaintDupDirs();
    await settingsDupRead();
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.dupSeq) return;
    if (e.code === "dup_dirs_stale" || e.code === "dup_dirs_selection_invalid") await settingsDupRead();
    await settingsFailure(e, "settings-dup-error");
  } finally { SETTINGS.busy.delete("dup-apply"); settingsApplyAccess(); }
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
  const kind = settingsMountKind(mount), local = kind === "local", dav = kind === "webdav", baidu = kind === "baidu";
  const field = (name, label, value = "", type = "text") => settingsHTML`<label class="field" for="settings-edit-${name}"><span>${esc(settingsT(label))}</span><input id="settings-edit-${name}" class="inp" type="${type}"${type === "password" ? ' autocomplete="new-password"' : settingsHTML` value="${esc(value)}"`}></label>`;
  const encoding = mount.text_encoding || "auto";
  const encodingField = settingsHTML`<label class="field" for="settings-edit-encoding"><span>${esc(settingsT("标签/文件名编码"))}</span><select class="inp" id="settings-edit-encoding">${DAV_ENCODINGS.map(([v, label]) => settingsHTML`<option value="${v}"${v === encoding ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("编码变更后请重新读取全部文件，以更新已索引的标签。"))}</div></label>`;
  const tlsField = settingsHTML`<label class="field" for="settings-edit-tls"><span>${esc(settingsT("TLS 模式"))}</span><select class="inp" id="settings-edit-tls">${DAV_TLS_MODES.map(([v, label]) => settingsHTML`<option value="${v}"${v === (mount.tls_mode || "verify") ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("自签证书的服务端请改用钉扎指纹；“不校验”会接受任意证书，只在排障时短暂使用。"))}</div></label>`;
  const identity = local
    ? field("path", "服务端绝对目录", mount.target) + field("label", "音乐源名称", mount.share)
    : dav
      ? field("url", "网盘地址（不可修改）", mount.base_url) + field("remote", "远端目录（不可修改）", mount.remote_path) + field("label", "音乐源名称", mount.share) + field("username", "用户名（空为匿名）", mount.username) + field("password", "密码（留空保留）", "", "password") + tlsField + field("pin", "证书指纹（留空保留）", "")
      : baidu
        ? field("host", "百度账号（不可修改）", mount.host) + field("remote", "远端目录（不可修改）", mount.remote_path) + field("label", "音乐源名称", mount.share)
        : (mount.external ? field("path", "本机挂载点（系统挂载）", mount.target) : "") + field("host", "主机", mount.host) + field("share", "共享名", mount.share) + field("username", "用户名（空为 guest）", mount.username) + field("password", "密码（留空保留）", "", "password") + field("domain", "域", mount.domain) + settingsHTML`<label class="field" for="settings-edit-version"><span>SMB 版本</span><select class="inp" id="settings-edit-version">${["3.0", "3.1.1", "2.1", "2.0", "1.0"].map(v => settingsHTML`<option${v === (mount.version || "3.0") ? " selected" : ""}>${v}</option>`).join("")}</select></label>`;
  el.classList.remove("hidden");
  el.innerHTML = settingsHTML`<div class="settings-card-head"><h3>${esc(settingsT("编辑{source}", { source: settingsT(local ? "本地目录" : dav ? " WebDAV 网盘" : baidu ? " 百度网盘" : " NAS 共享") }))}</h3>${settingsButton("settings-mount-edit-cancel", "关闭")}</div><p>${local ? esc(settingsT("可就地修正绝对目录；换到新位置后请重新挂载并扫描，指向同一批文件时曲目记录保留。")) : dav ? esc(settingsT("更换地址或目录请添加新源并重扫；修改 WebDAV 凭据前请先卸载。密码留空保留。")) : baidu ? esc(settingsT("更换目录请添加新源并重扫；百度网盘授权过期时请先重新授权。")) : mount.external ? esc(settingsT("该源沿用系统挂载点：挂载与卸载由 fstab/systemd 管理，这里仅可修正挂载目录；更换共享请添加新源。")) : "更换位置请添加新源并重扫；修改 NAS 凭据前请先卸载。密码留空保留。"}</p><form data-settings-form="settings-mount-save" data-id="${esc(id)}"><fieldset data-settings-admin data-settings-task="edit:${esc(id)}"><div class="settings-form-grid">${identity}${encodingField}</div>${local || dav || baidu ? "" : settingsHTML`<label class="settings-checkbox"><input id="settings-edit-writable" type="checkbox" ${mount.writable ? "checked" : ""}>允许写入共享（曲库仅读取；默认只读）</label>`}<div id="settings-edit-error" role="status"></div>${settingsButton("settings-mount-save", "保存音乐源", { id, admin: true, task: "edit:" + id, className: "primary", icon: "check" })}</fieldset></form>`;
  for (const id of ["settings-edit-host", "settings-edit-share", "settings-edit-url", "settings-edit-remote"]) { const input = $("#" + id); if (input) input.readOnly = true; }
  settingsApplyAccess();
  if (!languageOnly) { el.scrollIntoView({ behavior: "smooth", block: "nearest" }); $(local || mount.external ? "#settings-edit-path" : "#settings-edit-username")?.focus(); }
}
async function settingsSaveMount(id) {
  const mount = SETTINGS.mounts.find(m => m.id === id), task = "edit:" + id;
  if (!mount || SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;
  const kind = settingsMountKind(mount), local = kind === "local", dav = kind === "webdav", baidu = kind === "baidu", read = key => $("#settings-edit-" + key)?.value || "";
  const encoding = read("encoding");
  const body = local
    ? { kind: "local", path: read("path").trim(), share: read("label").trim(), text_encoding: encoding }
    : dav
      ? { kind: "webdav", base_url: read("url").trim(), remote_path: read("remote").trim(), share: read("label").trim(), username: read("username").trim(), password: read("password"), tls_mode: read("tls") || "verify", cert_pin: read("pin").trim(), text_encoding: encoding }
      : baidu
        ? { kind: "baidu", host: read("host").trim(), remote_path: read("remote").trim(), share: read("label").trim(), password: "", text_encoding: encoding }
        : { kind: "smb", host: read("host").trim(), share: read("share").trim(), username: read("username").trim(), password: read("password"), domain: read("domain").trim(), version: read("version"), text_encoding: encoding, writable: !!$("#settings-edit-writable")?.checked };
  const password = $("#settings-edit-password"); if (password) password.value = "";
  // A system-mounted SMB row edits its local mount point like a local folder;
  // every other SMB row keeps the mount target managed by the backend.
  const extSMB = kind === "smb" && mount.external;
  if (extSMB) body.path = read("path").trim();
  if (((local || extSMB) && !settingsAbsolutePath(body.path)) || (dav && (!settingsDavValidUrl(body.base_url) || !settingsDavNormPath(body.remote_path)))) {
    if (!local && !extSMB) body.password = "";
    settingsError("settings-edit-error", dav ? "请填写以 http(s):// 开头的网盘地址与远端目录。" : (local || extSMB) ? "请输入服务端绝对目录。" : "请填写主机及单段共享名，不能包含斜杠或空格。"); return;
  }
  if (!local && !dav && !baidu && (!body.host || !body.share || /[/\\\s]/.test(body.host + body.share))) {
    body.password = "";
    settingsError("settings-edit-error", "请填写主机及单段共享名，不能包含斜杠或空格。"); return;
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

/* ---------- add a WebDAV drive ---------- */
// One modal, three steps: connect (probe the server and read its root listing), browse
// (single-level directories) and save. The modal is opened once and every step swap goes
// through setModalBody/setModalFoot, so a response that arrives after the operator closed
// or replaced it is dropped: each request captures SETTINGS_DAV.seq (bumped on open and on
// close) plus app.js's modalSeq, the same double guard the two-stage import uses.
// The credential only ever lives in this object and in the POST bodies built from it; the
// server never returns a password, so nothing can read it back out of a source row.
const DAV_TLS_MODES = [["verify", "校验系统证书"], ["pin", "钉扎证书指纹"], ["insecure", "不校验证书（危险）"]];
const DAV_STEPS = ["连接", "浏览目录", "保存为音乐源"];
const DAV_ENCODINGS = [["auto", "自动（推荐）"], ["utf-8", "UTF-8"], ["gbk", "简体中文（GBK）"], ["big5", "繁体中文（Big5）"], ["shift_jis", "日文（Shift-JIS）"], ["windows-1251", "俄文（Windows-1251）"]];
// Provider presets spare the operator from typing an address their own provider documents.
// They are templates, never modes: no field is locked or hidden, the credential is always
// typed by the operator, the TLS policy is never changed on their behalf, and "自定义" keeps
// the hand-written form exactly as it was before presets existed. Placeholder text inside a
// template is an ASCII word (USERNAME) rather than <angle brackets> so the value stays a URL
// the backend validator accepts as soon as the word is replaced.
const DAV_PRESET_CUSTOM = "custom";
const DAV_PROVIDERS = [DAV_PRESET_CUSTOM, "jianguoyun", "nextcloud", "synology"];
const DAV_PRESETS = {
  custom: { name: "自定义" },
  jianguoyun: {
    name: "坚果云", url: "https://dav.jianguoyun.com/dav", root: "/", pathPlaceholder: "/Music",
    urlHint: "坚果云的 WebDAV 地址固定为 https://dav.jianguoyun.com/dav，一般不需要改动。",
    pathHint: "填网盘里的音乐文件夹，例如 /Music；想索引整个网盘就保留 /。",
    userPlaceholder: "坚果云账号（邮箱）",
    authHint: "密码请用网页版「账户信息 → 安全选项 → 添加应用」生成的应用密码，登录密码会被拒绝。",
    help: "应用密码只在创建时显示一次，请当场复制；服务端只读取目录与音频，不会改写网盘内容。"
  },
  nextcloud: {
    name: "Nextcloud", url: "https://cloud.example.com/remote.php/dav/files/USERNAME", root: "/", pathPlaceholder: "/Music",
    urlHint: "把域名换成你的站点、把 USERNAME 换成登录名；完整地址可在网页端「设置 → WebDAV」看到。",
    pathHint: "地址已指向该用户的数据根目录，根目录填 /；音乐放在子文件夹时填其路径，例如 /Music。",
    userPlaceholder: "Nextcloud 用户名",
    authHint: "站点启用双因子认证时，请在「个人设置 → 安全 → 设备密码」生成专用密码后代替登录密码。",
    help: "反代后的 Nextcloud 常见端口与路径差异较大，地址或路径不对时可直接改成任意值。"
  },
  synology: {
    name: "群晖（Synology WebDAV Server）", url: "https://192.168.0.10:5006", root: "/Music", pathPlaceholder: "/Music",
    urlHint: "把 IP 换成 DSM 的地址；WebDAV Server 默认 HTTPS 5006、HTTP 5005，端口需在套件里启用。",
    pathHint: "填 DSM 共享文件夹的名字，例如 /Music；列表只会显示该账号有权限的文件夹。",
    userPlaceholder: "DSM 账号",
    authHint: "用 DSM 账号密码；建议在 DSM 里把该账号对这些共享文件夹的权限设为只读。",
    help: "DSM 默认是自签证书，系统证书校验不通过时请在高级里改用证书指纹，而不是关闭校验。"
  }
};
// Custom is the absence of a template: an empty address and a "/" start.
const DAV_CUSTOM_COPY = {
  url: "", root: "/", urlPlaceholder: "https://dav.example.com/dav", pathPlaceholder: "/music", userPlaceholder: "",
  urlHint: "整段粘贴服务商给出的地址；账号与密码写在下面，不要塞进地址里。",
  pathHint: "根目录填 /；部分服务需要子路径，例如 /remote.php/dav/files/账号。",
  authHint: "", help: ""
};
const SETTINGS_DAV = {
  seq: 0, step: 1, provider: DAV_PRESET_CUSTOM, url: "", root: "/", user: "", pass: "", tls: "verify", pin: "",
  tested: false, dav: [], range: "unknown", dir: "/", parent: "", entries: [], truncated: false,
  selected: "", name: "", encoding: "auto"
};
function settingsDavReset() {
  Object.assign(SETTINGS_DAV, {
    step: 1, provider: DAV_PRESET_CUSTOM, url: "", root: "/", user: "", pass: "", tls: "verify", pin: "", tested: false,
    dav: [], range: "unknown", dir: "/", parent: "", entries: [], truncated: false, selected: "", name: "", encoding: "auto"
  });
}
// An unknown id reads as custom so a stale value can never render a half-filled template.
function settingsDavTemplate(id) { return DAV_PRESETS[id] && DAV_PRESETS[id].url ? DAV_PRESETS[id] : DAV_CUSTOM_COPY; }
function settingsDavPreset(id) { return DAV_PRESETS[id] && DAV_PRESETS[id].url ? DAV_PRESETS[id] : null; }
function settingsDavCopy(id) {
  const preset = settingsDavPreset(id);
  // Every preset ships a whole documented endpoint as its address template, so the address
  // placeholder is that template rather than an unrelated example.
  return preset ? Object.assign({}, DAV_CUSTOM_COPY, preset, { urlPlaceholder: preset.url }) : DAV_CUSTOM_COPY;
}
function settingsDavValidUrl(url) {
  const raw = String(url || "").trim();
  if (!/^https?:\/\/[^\s/?#]+/i.test(raw) || /[\s"']/i.test(raw)) return false;
  try {
    const parsed = new URL(raw);
    return /^https?:$/.test(parsed.protocol) && !!parsed.host && !parsed.username && !parsed.password && !parsed.search && !parsed.hash;
  } catch (e) { return false; }
}
function settingsDavTime(value) {
  if (value === null || value === undefined || value === "") return "—";
  const numeric = Number(value);
  const stamp = Number.isFinite(numeric) ? numeric * 1000 : Date.parse(String(value));
  return Number.isFinite(stamp) && stamp > 0 ? settingsDate(stamp, { dateStyle: "medium", timeStyle: "short" }) : String(value);
}
// The remote server names the folders; those names are untrusted text and every one of
// them is escaped at the point it enters the markup.
function settingsDavLeaf(path) { return String(path || "").split("/").filter(Boolean).pop() || ""; }
// Listing paths from the server are relative to the mounted folder the operator typed in
// step 1; the mount contract wants a folder relative to the server, so the two halves are
// joined before saving and the review step shows the joined path, never just the selection.
function settingsDavJoin(root, sub) {
  const base = settingsDavNormPath(root), rel = settingsDavNormPath(sub);
  if (!base || !rel) return null;
  return settingsDavNormPath((base === "/" ? "" : base) + (rel === "/" ? "" : rel));
}
// range_status is three-state: only an explicit "unsupported" earns the warning banner. An
// "unknown" probe (a folder with no testable file) must not push the operator away from a
// drive that streams fine.
function settingsDavRangeLabel(status) { return status === "supported" ? "支持分段读取" : status === "unsupported" ? "不支持分段读取" : "分段读取能力未探测"; }
function settingsDavBody() {
  return SETTINGS_DAV.step === 2 ? settingsDavBrowseBody() : SETTINGS_DAV.step === 3 ? settingsDavReviewBody() : settingsDavConnectBody();
}
function settingsDavPaint() { setModalBody(settingsDavBody()); setModalFoot(settingsDavFoot()); }
function settingsDavRequest() {
  return {
    kind: "webdav", base_url: SETTINGS_DAV.url, remote_path: SETTINGS_DAV.root,
    username: SETTINGS_DAV.user, password: SETTINGS_DAV.pass,
    tls_mode: SETTINGS_DAV.tls || "verify", cert_pin: SETTINGS_DAV.pin || ""
  };
}
function settingsDavSteps() {
  return `<div class="wz-steps">` + DAV_STEPS.map((label, index) => {
    const n = index + 1, cls = SETTINGS_DAV.step === n ? "active" : SETTINGS_DAV.step > n ? "done" : "";
    return `<div class="wz-step ${cls}"><span class="w-dot">${SETTINGS_DAV.step > n ? icon("check", 12) : n}</span><span class="w-lbl">${esc(settingsT(label))}</span></div>` + (n < DAV_STEPS.length ? `<div class="wz-line"></div>` : "");
  }).join("") + `</div>`;
}
function settingsDavConnectBody() {
  const state = SETTINGS_DAV, copy = settingsDavCopy(state.provider);
  return settingsHTML`<div id="dav-err" role="status" aria-live="polite"></div>${settingsDavSteps()}
    <div class="field"><label for="dav-provider">${esc(settingsT("服务商预设"))}</label><select id="dav-provider" class="inp" data-change="settings-dav-provider">${DAV_PROVIDERS.map(id => settingsHTML`<option value="${id}"${id === (state.provider || DAV_PRESET_CUSTOM) ? " selected" : ""}>${esc(settingsT(DAV_PRESETS[id].name))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("预设只带出地址模板与填写提示，不会锁定任何字段；账号、密码或令牌仍由你填写。"))}</div></div>
    <div class="f-row"><div class="field"><label for="dav-url">${esc(settingsT("网盘地址（WebDAV URL）"))}</label><input id="dav-url" class="inp mono" maxlength="500" autocomplete="off" spellcheck="false" placeholder="${esc(copy.urlPlaceholder)}" value="${esc(state.url)}"><div class="f-hint">${esc(settingsT(copy.urlHint))}</div></div>
      <div class="field"><label for="dav-path">${esc(settingsT("起始路径"))}</label><input id="dav-path" class="inp mono" maxlength="500" autocomplete="off" spellcheck="false" placeholder="${esc(copy.pathPlaceholder)}" value="${esc(state.root)}"><div class="f-hint">${esc(settingsT(copy.pathHint))}</div></div></div>
    <div class="f-row"><div class="field"><label for="dav-user">${esc(settingsT("用户名（空为匿名）"))}</label><input id="dav-user" class="inp mono" maxlength="200" autocomplete="username" value="${esc(state.user)}"${copy.userPlaceholder ? ` placeholder="${esc(settingsT(copy.userPlaceholder))}"` : ""}></div>
      <div class="field"><label for="dav-pass">${esc(settingsT("密码"))}</label><input id="dav-pass" class="inp mono" type="password" maxlength="512" autocomplete="new-password" value="${esc(state.pass)}"><div class="f-hint">${esc(settingsT("密码只留在本次会话的表单里，仅随连接与保存请求发给服务端。"))}</div>${copy.authHint ? `<div class="f-hint">${esc(settingsT(copy.authHint))}</div>` : ""}</div></div>
    <details class="settings-advanced"><summary>${esc(settingsT("高级：TLS 校验与证书指纹"))}</summary>
      <div class="field mt8"><label for="dav-tls">${esc(settingsT("TLS 模式"))}</label><select id="dav-tls" class="inp">${DAV_TLS_MODES.map(([value, label]) => settingsHTML`<option value="${value}"${value === state.tls ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("自签证书的服务端请改用钉扎指纹；“不校验”会接受任意证书，只在排障时短暂使用。"))}</div></div>
      <div class="field"><label for="dav-pin">${esc(settingsT("证书指纹（SPKI base64）"))}</label><input id="dav-pin" class="inp mono" maxlength="120" autocomplete="off" spellcheck="false" value="${esc(state.pin)}"><div class="f-hint">${esc(settingsT("仅在钉扎证书指纹时填写；服务器换证后需要重新填写。"))}</div></div>
    </details>${copy.help ? `<div class="banner info mt8">${icon("info", 15)}<span>${esc(settingsT(copy.help))}</span></div>` : ""}${state.tested ? settingsHTML`<div class="banner info mt8">${icon("check", 15)}<span>${esc(settingsT("连接成功 · DAV {classes} · {range}", { classes: state.dav.length ? state.dav.join(", ") : "—", range: settingsT(settingsDavRangeLabel(state.range)) }))}</span></div>` : ""}${state.tested && state.range === "unsupported" ? settingsHTML`<div class="banner warn mt8">${icon("alert", 15)}<span>${esc(settingsT("该服务器不支持分段读取，扫描与播放可能不稳定；建议改用 SMB 或本地目录。"))}</span></div>` : ""}${state.tested && state.range === "unknown" ? settingsHTML`<div class="banner info mt8">${icon("info", 15)}<span>${esc(settingsT("服务端未能探测该网盘是否支持分段读取，这不代表网盘不可用。"))}</span></div>` : ""}`;
}
// One hint line for both cloud pickers: total (and folder count when the list
// was cut), so a truncated listing never reads as "this folder has nothing".
function settingsBrowseHint(state) {
  const total = settingsT("共 {total} 项", { total: settingsNumber(state.entries.length) });
  if (!state.truncated) return esc(total);
  const dirs = state.entries.filter(e => e.is_dir === true).length;
  return `${esc(total)} · ${esc(settingsT("服务器返回的条目过多，文件夹已优先排在最前，列表已截断至前 {total} 项（含 {dirs} 个文件夹）。", { total: settingsNumber(state.entries.length), dirs: settingsNumber(dirs) }))}`;
}
function settingsDavBrowseBody() {
  const state = SETTINGS_DAV;
  const rows = state.entries.length ? state.entries.map(entry => {
    const dir = entry.is_dir === true;
    // Entry paths arrive mount-relative without a leading slash; everything the wizard
    // stores is normalised, so the "already selected" comparison runs on normalised text.
    const chosen = dir && settingsDavNormPath(entry.path) === state.selected;
    return settingsHTML`<tr><td>${dir ? icon("folder", 15) : icon("music", 15)} ${esc(entry.name || settingsDavLeaf(entry.path) || "—")}</td><td class="mono">${dir ? "" : esc(fmtBytes(entry.size))}</td><td class="mono">${esc(settingsDavTime(entry.mtime))}</td><td class="acts">${dir ? settingsButton("settings-dav-enter", "进入", { icon: "chevR", path: entry.path, admin: true, task: "dav:browse" }) + settingsButton("settings-dav-pick", chosen ? "已选中" : "选中此文件夹", { path: entry.path, admin: true, task: "dav:browse" }) : ""}</td></tr>`;
  }).join("") : settingsHTML`<tr><td colspan="4">${esc(settingsT("这个目录里没有条目。"))}</td></tr>`;
  return settingsHTML`<div id="dav-err" role="status" aria-live="polite"></div>${settingsDavSteps()}
    ${settingsDavBreadcrumb()}
    <div class="f-hint">${settingsBrowseHint(state)}</div>
    <div class="tbl-wrap mt8"><table class="tbl"><thead><tr><th>${esc(settingsT("名称"))}</th><th>${esc(settingsT("大小"))}</th><th>${esc(settingsT("修改时间"))}</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>${state.selected ? settingsHTML`<div class="banner info mt8">${icon("folder", 15)}<span>${esc(settingsT("已选择：{path}", { path: settingsDavJoin(state.root, state.selected) || state.selected }))}</span></div>` : ""}`;
}
// settingsDavBreadcrumb builds a clickable path trail from the root to the current
// directory. Each segment navigates to that level; the last segment is the current
// directory and stays plain text so the operator sees where they are.
function settingsDavBreadcrumb() {
  const state = SETTINGS_DAV;
  const parts = String(state.dir || "/").split("/").filter(Boolean);
  const crumbs = [{ label: settingsDavLeaf(state.root) || "/", path: "/" }];
  let accum = "";
  for (const p of parts) {
    accum += (accum ? "/" : "") + p;
    crumbs.push({ label: p, path: accum });
  }
  // A single-segment root with no sub-path gets no breadcrumb trail; the "上一级" button
  // and the path text above the table are enough.
  if (crumbs.length <= 1) {
    return settingsHTML`<div class="settings-card-head"><div><span class="lbl">${esc(settingsT("远端目录"))}</span><div class="mono txt-faint">${esc(settingsDavJoin(state.root, state.dir) || state.dir)}</div></div>
      <span class="btn-row">${settingsButton("settings-dav-up", "上一级", { icon: "chevL", admin: true, task: "dav:browse", blocked: !state.parent })}${settingsButton("settings-dav-refresh", "刷新", { icon: "refresh", admin: true, task: "dav:browse" })}</span></div>`;
  }
  const last = crumbs.length - 1;
  const trail = crumbs.map((c, i) => {
    if (i === last) return settingsHTML`<span class="dav-crumb-current">${esc(c.label)}</span>`;
    return settingsButton("settings-dav-enter", c.label, { icon: "", path: c.path, admin: true, task: "dav:browse", className: "dav-crumb-link" });
  });
  return settingsHTML`<div class="dav-breadcrumb"><span class="lbl">${esc(settingsT("远端目录"))}</span><nav class="dav-crumb-trail" aria-label="${esc(settingsT("目录导航"))}">${trail.reduce((acc, el, i) => i > 0 ? acc + settingsHTML`<span class="dav-crumb-sep">/</span>` + el : acc + el, "")}</nav>
    <span class="btn-row">${settingsButton("settings-dav-up", "上一级", { icon: "chevL", admin: true, task: "dav:browse", blocked: !state.parent })}${settingsButton("settings-dav-refresh", "刷新", { icon: "refresh", admin: true, task: "dav:browse" })}</span></div>`;
}
function settingsDavReviewBody() {
  const state = SETTINGS_DAV;
  const joined = settingsDavJoin(state.root, state.selected) || state.selected;
  return settingsHTML`<div id="dav-err" role="status" aria-live="polite"></div>${settingsDavSteps()}
    <div class="field"><label for="dav-name">${esc(settingsT("音乐源名称"))}</label><input id="dav-name" class="inp" maxlength="60" value="${esc(state.name || settingsDavLeaf(state.selected))}"><div class="f-hint">${esc(settingsT("名称显示在音乐源列表里，之后还可以在编辑源时改。"))}</div></div>
    <div class="field"><label for="dav-encoding">${esc(settingsT("标签/文件名编码"))}</label><select id="dav-encoding" class="inp">${DAV_ENCODINGS.map(([value, label]) => settingsHTML`<option value="${value}"${value === state.encoding ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select><div class="f-hint">${esc(settingsT("编码变更后请重新读取全部文件，以更新已索引的标签。"))}</div></div>
    <div class="m-sec"><span class="lbl">${esc(settingsT("网盘地址"))}</span><div class="mono">${esc(state.url)}</div></div>
    <div class="m-sec"><span class="lbl">${esc(settingsT("远端目录"))}</span><div class="mono">${esc(joined)}</div></div>
    <div class="m-sec"><span class="lbl">${esc(settingsT("TLS 模式"))}</span><div>${esc(settingsDavTls(state.tls))}</div></div>
    <div class="banner info">${icon("lock", 15)}<span>${esc(settingsT("保存后服务端不会再返回密码；列表里的凭据状态只表示本机是否存有凭据。"))}</span></div>`;
}
function settingsDavFoot() {
  const state = SETTINGS_DAV, cancel = settingsButton("settings-dav-cancel", "取消", { className: "ghost" }), spacer = `<div class="spacer"></div>`;
  if (state.step === 1) {
    return settingsHTML`${cancel}${spacer}${settingsButton("settings-dav-test", SETTINGS.busy.has("dav:test") ? "正在测试连接…" : "测试连接", { admin: true, task: "dav:test" })}${settingsButton("settings-dav-next", "下一步 · 浏览目录", { admin: true, className: "primary", task: "dav:test", blocked: !state.tested })}`;
  }
  if (state.step === 2) {
    return settingsHTML`${settingsButton("settings-dav-prev", "上一步", { className: "ghost" })}${spacer}${settingsButton("settings-dav-next", "下一步 · 确认保存", { admin: true, className: "primary", task: "dav:browse", blocked: !state.selected })}`;
  }
  return settingsHTML`${settingsButton("settings-dav-prev", "上一步", { className: "ghost" })}${spacer}${settingsButton("settings-dav-save", SETTINGS.busy.has("dav:save") ? "正在保存…" : "保存到音乐源", { admin: true, className: "primary", icon: "check", task: "dav:save" })}`;
}
// Fields are read back into the wizard state before their markup is replaced, so going
// between steps never loses what the operator typed.
function settingsDavCollect() {
  if (SETTINGS_DAV.step === 1) {
    Object.assign(SETTINGS_DAV, {
      url: String($("#dav-url")?.value || SETTINGS_DAV.url).trim(),
      root: String($("#dav-path")?.value || SETTINGS_DAV.root).trim() || "/",
      user: String($("#dav-user")?.value || "").trim(),
      pass: String($("#dav-pass")?.value || ""),
      tls: $("#dav-tls")?.value || SETTINGS_DAV.tls,
      pin: String($("#dav-pin")?.value || "").trim()
    });
  } else if (SETTINGS_DAV.step === 3) {
    Object.assign(SETTINGS_DAV, {
      name: String($("#dav-name")?.value || "").trim() || settingsDavLeaf(SETTINGS_DAV.selected),
      encoding: $("#dav-encoding")?.value || "auto"
    });
  }
}
// Choosing a provider moves templates, never the operator's own work: a field is overwritten
// only when it is empty or still holds the previously selected preset's value, so hand-typed
// text survives any switch and going back to 自定义 drops only an untouched template. The
// TLS policy, the credential and every other field are left alone, and a changed address
// invalidates a connection test that described some other server.
function settingsDavProvider(next) {
  if (!settingsRequireAdmin() || SETTINGS_DAV.step !== 1) return;
  if (!Object.prototype.hasOwnProperty.call(DAV_PRESETS, next) || next === SETTINGS_DAV.provider) return;
  settingsDavCollect();
  const from = settingsDavTemplate(SETTINGS_DAV.provider), to = settingsDavTemplate(next);
  const url = SETTINGS_DAV.url, root = SETTINGS_DAV.root;
  SETTINGS_DAV.provider = next;
  SETTINGS_DAV.url = !url || url === from.url ? to.url : url;
  SETTINGS_DAV.root = !root || root === from.root ? to.root : root;
  if (SETTINGS_DAV.url !== url || SETTINGS_DAV.root !== root) {
    Object.assign(SETTINGS_DAV, { tested: false, dav: [], range: "unknown" });
  }
  settingsDavPaint();
}
function settingsDavOpen() {
  if (!settingsRequireAdmin()) return;
  settingsDavReset();
  SETTINGS_DAV.seq += 1;
  openModal(settingsHTML`${icon("globe", 18)} 添加 WebDAV 网盘`, settingsDavBody(), settingsDavFoot(), {
    onClose: () => { SETTINGS_DAV.seq += 1; SETTINGS_DAV.pass = ""; SETTINGS_DAV.tested = false; }
  });
}
function settingsDavStep(next) {
  if (!settingsRequireAdmin() || next < 1 || next > 3 || next === SETTINGS_DAV.step) return;
  settingsDavCollect();
  if (next === 2 && !SETTINGS_DAV.tested) return;
  if (next === 3 && !SETTINGS_DAV.selected) return;
  SETTINGS_DAV.step = next;
  settingsDavPaint();
}
async function settingsDavTest() {
  if (SETTINGS.busy.has("dav:test") || !settingsRequireAdmin()) return;
  settingsDavCollect();
  const root = settingsDavNormPath(SETTINGS_DAV.root);
  if (!settingsDavValidUrl(SETTINGS_DAV.url)) { settingsError("dav-err", "请填写以 http:// 或 https:// 开头、不含账号密码的网盘地址。"); return; }
  if (!root) { settingsError("dav-err", "起始路径不能包含上级目录（..）。"); return; }
  SETTINGS_DAV.root = root; SETTINGS_DAV.tested = false;
  const seq = SETTINGS_DAV.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_DAV.seq && modal === modalSeq;
  let result = null, failure = null;
  SETTINGS.busy.add("dav:test"); setModalFoot(settingsDavFoot());
  try { result = await api("POST", "/mounts/remote/test", settingsDavRequest()); } catch (e) { failure = e; }
  SETTINGS.busy.delete("dav:test");
  if (!live()) return;
  if (failure) { await settingsFailure(failure, "dav-err"); setModalFoot(settingsDavFoot()); return; }
  if (!result || result.ok !== true || !Array.isArray(result.entries)) {
    settingsError("dav-err", "连接测试没有返回目录列表，请检查地址与起始路径后重试。");
    setModalFoot(settingsDavFoot()); return;
  }
  Object.assign(SETTINGS_DAV, {
    tested: true,
    range: result.range_status === "supported" || result.range_status === "unsupported" ? result.range_status : "unknown",
    dav: (Array.isArray(result.dav) ? result.dav : []).map(String),
    // The answer echoes the normalised mount folder (root) and the listed folder (path,
    // mount-relative, "" for the mount itself); the wizard tracks the listing in
    // mount-relative coordinates and joins root back on save.
    root: settingsDavNormPath(result.root) || SETTINGS_DAV.root,
    dir: settingsDavNormPath(result.path),
    parent: "", entries: result.entries, truncated: result.truncated === true, selected: ""
  });
  SETTINGS_DAV.step = 2;
  settingsDavPaint();
  settingsToast("网盘已连接，请选择要索引的文件夹。", "ok");
}
async function settingsDavBrowse(dir) {
  if (SETTINGS.busy.has("dav:browse") || !settingsRequireAdmin()) return;
  // The server reports an empty parent at the mounted root: that is the signal that the
  // wizard cannot go any higher, so an empty request is never turned into "/".
  if (dir === null || dir === undefined || String(dir).trim() === "") return;
  const path = settingsDavNormPath(dir);
  if (!path) return;
  const seq = SETTINGS_DAV.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_DAV.seq && modal === modalSeq;
  let listing = null, failure = null;
  SETTINGS.busy.add("dav:browse"); settingsDavPaint();
  try { listing = await api("POST", "/mounts/remote/browse", Object.assign(settingsDavRequest(), { dir: path })); } catch (e) { failure = e; }
  SETTINGS.busy.delete("dav:browse");
  if (!live()) return;
  settingsDavPaint();
  if (failure) { await settingsFailure(failure, "dav-err"); return; }
  if (!listing || !Array.isArray(listing.entries)) { settingsError("dav-err", "目录列表读取失败，请重试或换一个子目录。"); return; }
  const parent = listing.parent === null || listing.parent === undefined || String(listing.parent).trim() === "" ? "" : settingsDavNormPath(listing.parent);
  Object.assign(SETTINGS_DAV, {
    dir: settingsDavNormPath(listing.path) || path,
    parent: parent === null ? "" : parent,
    entries: listing.entries, truncated: listing.truncated === true
  });
  settingsDavPaint();
}
function settingsDavPick(path) {
  if (!settingsRequireAdmin()) return;
  const chosen = settingsDavNormPath(path);
  if (!chosen || chosen === "/") { settingsError("dav-err", "请在列表里选择一个子文件夹；想索引挂载目录本身，请在第 1 步把它填为起始路径。"); return; }
  SETTINGS_DAV.selected = chosen;
  SETTINGS_DAV.name = settingsDavLeaf(chosen);
  settingsError("dav-err", "");
  settingsDavPaint();
}
async function settingsDavSave() {
  if (SETTINGS.busy.has("dav:save") || !settingsRequireAdmin()) return;
  settingsDavCollect();
  const chosen = settingsDavNormPath(SETTINGS_DAV.selected);
  // selected is mount-relative; the created source must carry the mounted folder plus the
  // picked subfolder, otherwise the starting path typed in step 1 would be dropped.
  const remote = settingsDavJoin(SETTINGS_DAV.root, chosen);
  if (!remote || remote === "/") { settingsError("dav-err", "请先在第 2 步选择一个包含音乐的目录。"); return; }
  SETTINGS_DAV.selected = chosen;
  const seq = SETTINGS_DAV.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_DAV.seq && modal === modalSeq;
  const body = Object.assign(settingsDavRequest(), {
    remote_path: remote, text_encoding: SETTINGS_DAV.encoding || "auto",
    share: SETTINGS_DAV.name, auto_scan: 1, scan_interval_min: 0
  });
  let created = null, failure = null;
  SETTINGS.busy.add("dav:save"); setModalFoot(settingsDavFoot());
  try { created = await api("POST", "/mounts", body); } catch (e) { failure = e; }
  SETTINGS.busy.delete("dav:save");
  if (!live()) return;
  if (failure) { await settingsFailure(failure, "dav-err"); setModalFoot(settingsDavFoot()); return; }
  settingsToast(created?.reused ? "同一网盘目录已经添加过，已复用现有音乐源与索引。" : "WebDAV 音乐源已添加，请先挂载再更新扫描。", "ok");
  closeModal();
  await refreshSettings();
}

/* ---------- add a Baidu Netdisk source ---------- */
// The Baidu wizard is simpler than WebDAV: there is no URL, TLS or password to type.
// Step 1 opens a popup for the user to log in to Baidu; step 2 browses directories;
// step 3 saves the source. The OAuth token JSON is the credential and is sealed before
// storage, exactly like a WebDAV password.
const BAIDU_STEPS = ["授权", "浏览目录", "保存为音乐源"];
const BAIDU_ENCODINGS = [["auto", "自动（推荐）"], ["utf-8", "UTF-8"], ["gbk", "简体中文（GBK）"]];
const SETTINGS_BAUDU = {
  seq: 0, step: 1, account: "", access_token: "", refresh_token: "", expires_at: 0,
  dir: "", parent: "", entries: [], truncated: false, selected: "", name: "", encoding: "auto", reauthId: ""
};
function settingsBaiduReset() {
  Object.assign(SETTINGS_BAUDU, {
    step: 1, account: "", access_token: "", refresh_token: "", expires_at: 0,
    dir: "", parent: "", entries: [], truncated: false, selected: "", name: "", encoding: "auto", reauthId: ""
  });
}
function settingsBaiduBody() {
  return SETTINGS_BAUDU.step === 2 ? settingsBaiduBrowseBody() : SETTINGS_BAUDU.step === 3 ? settingsBaiduReviewBody() : settingsBaiduAuthBody();
}
function settingsBaiduPaint() { setModalBody(settingsBaiduBody()); setModalFoot(settingsBaiduFoot()); }
function settingsBaiduSteps() {
  return `<div class="wz-steps">` + BAIDU_STEPS.map((label, index) => {
    const n = index + 1, cls = SETTINGS_BAUDU.step === n ? "active" : SETTINGS_BAUDU.step > n ? "done" : "";
    return `<div class="wz-step ${cls}"><span class="w-dot">${SETTINGS_BAUDU.step > n ? icon("check", 12) : n}</span><span class="w-lbl">${esc(settingsT(label))}</span></div>` + (n < BAIDU_STEPS.length ? `<div class="wz-line"></div>` : "");
  }).join("") + `</div>`;
}
function settingsBaiduAuthBody() {
  const state = SETTINGS_BAUDU;
  const authorized = !!state.access_token, reauth = !!state.reauthId;
  return settingsHTML`<div id="baidu-err" role="status" aria-live="polite"></div>${reauth ? "" : settingsBaiduSteps()}
    <div class="banner info">${icon("cloud", 15)}<span>${esc(settingsT(reauth ? "将为现有百度网盘音乐源更新授权令牌并重新挂载，原有目录、索引与扫描设置保持不变。" : "百度网盘通过 OAuth 授权访问，服务端不会存储你的百度登录密码。"))}</span></div>
    <div class="field mt8"><label>${esc(settingsT("百度账号"))}</label><div class="mono">${authorized ? esc(state.account || "已授权") : esc(settingsT("尚未授权"))}</div></div>
    ${authorized ? settingsHTML`<div class="banner info mt8">${icon("check", 15)}<span>${esc(settingsT(reauth ? "授权成功，正在更新音乐源授权…" : "授权成功，请点击下一步浏览网盘目录。"))}</span></div>` : ""}`;
}
function settingsBaiduBrowseBody() {
  const state = SETTINGS_BAUDU;
  const rows = state.entries.length ? state.entries.map(entry => {
    const dir = entry.is_dir === true;
    const chosen = dir && settingsDavNormPath(entry.path) === state.selected;
    return settingsHTML`<tr><td>${dir ? icon("folder", 15) : icon("music", 15)} ${esc(entry.name || settingsDavLeaf(entry.path) || "—")}</td><td class="mono">${dir ? "" : esc(fmtBytes(entry.size))}</td><td class="mono">${esc(settingsDavTime(entry.mtime))}</td><td class="acts">${dir ? settingsButton("settings-baidu-enter", "进入", { icon: "chevR", path: entry.path, admin: true, task: "baidu:browse" }) + settingsButton("settings-baidu-pick", chosen ? "已选中" : "选中此文件夹", { path: entry.path, admin: true, task: "baidu:browse" }) : ""}</td></tr>`;
  }).join("") : settingsHTML`<tr><td colspan="4">${esc(settingsT("这个目录里没有条目。"))}</td></tr>`;
  return settingsHTML`<div id="baidu-err" role="status" aria-live="polite"></div>${settingsBaiduSteps()}
    <div class="settings-card-head"><div><span class="lbl">${esc(settingsT("网盘目录"))}</span><div class="mono txt-faint">${esc(state.dir || "/")}</div></div>
      <span class="btn-row">${settingsButton("settings-baidu-up", "上一级", { icon: "chevL", admin: true, task: "baidu:browse", blocked: !state.parent })}${settingsButton("settings-baidu-refresh", "刷新", { icon: "refresh", admin: true, task: "baidu:browse" })}</span></div>
    <div class="f-hint">${settingsBrowseHint(state)}</div>
    <div class="tbl-wrap mt8"><table class="tbl"><thead><tr><th>${esc(settingsT("名称"))}</th><th>${esc(settingsT("大小"))}</th><th>${esc(settingsT("修改时间"))}</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>${state.selected ? settingsHTML`<div class="banner info mt8">${icon("folder", 15)}<span>${esc(settingsT("已选择：{path}", { path: state.selected || "/" }))}</span></div>` : ""}`;
}
function settingsBaiduReviewBody() {
  const state = SETTINGS_BAUDU;
  return settingsHTML`<div id="baidu-err" role="status" aria-live="polite"></div>${settingsBaiduSteps()}
    <div class="field"><label for="baidu-name">${esc(settingsT("音乐源名称"))}</label><input id="baidu-name" class="inp" maxlength="60" value="${esc(state.name || settingsDavLeaf(state.selected) || settingsT("百度网盘"))}"><div class="f-hint">${esc(settingsT("名称显示在音乐源列表里，之后还可以在编辑源时改。"))}</div></div>
    <div class="field"><label for="baidu-encoding">${esc(settingsT("标签/文件名编码"))}</label><select id="baidu-encoding" class="inp">${BAIDU_ENCODINGS.map(([value, label]) => settingsHTML`<option value="${value}"${value === state.encoding ? " selected" : ""}>${esc(settingsT(label))}</option>`).join("")}</select></div>
    <div class="m-sec"><span class="lbl">${esc(settingsT("百度账号"))}</span><div class="mono">${esc(state.account || "—")}</div></div>
    <div class="m-sec"><span class="lbl">${esc(settingsT("远端目录"))}</span><div class="mono">${esc(state.selected || "/")}</div></div>
    <div class="banner info">${icon("lock", 15)}<span>${esc(settingsT("保存后授权令牌会加密存储；百度网盘的访问权限取决于授权时同意的范围。"))}</span></div>`;
}
function settingsBaiduFoot() {
  const state = SETTINGS_BAUDU, cancel = settingsButton("settings-baidu-cancel", "取消", { className: "ghost" }), spacer = `<div class="spacer"></div>`;
  if (state.step === 1) {
    if (state.reauthId) {
      const busy = SETTINGS.busy.has("baidu:auth") || SETTINGS.busy.has("baidu:save");
      return settingsHTML`${cancel}${spacer}${settingsButton("settings-baidu-auth", SETTINGS.busy.has("baidu:auth") ? "正在授权…" : "授权登录百度", { admin: true, task: "baidu:auth", className: state.access_token ? "" : "primary" })}${settingsButton("settings-baidu-reauth-save", SETTINGS.busy.has("baidu:save") ? "正在更新…" : "更新授权并重新挂载", { admin: true, task: "baidu:save", className: "primary", icon: "check", blocked: !state.access_token || busy })}`;
    }
    return settingsHTML`${cancel}${spacer}${settingsButton("settings-baidu-auth", SETTINGS.busy.has("baidu:auth") ? "正在授权…" : "授权登录百度", { admin: true, task: "baidu:auth", className: "primary" })}${settingsButton("settings-baidu-next", "下一步 · 浏览目录", { admin: true, className: "primary", task: "baidu:next", blocked: !state.access_token })}`;
  }
  if (state.step === 2) {
    return settingsHTML`${settingsButton("settings-baidu-prev", "上一步", { className: "ghost" })}${spacer}${settingsButton("settings-baidu-next", "下一步 · 确认保存", { admin: true, className: "primary", task: "baidu:next", blocked: !state.selected })}`;
  }
  return settingsHTML`${settingsButton("settings-baidu-prev", "上一步", { className: "ghost" })}${spacer}${settingsButton("settings-baidu-save", SETTINGS.busy.has("baidu:save") ? "正在保存…" : "保存到音乐源", { admin: true, className: "primary", icon: "check", task: "baidu:save" })}`;
}
function settingsBaiduOpen() {
  if (!settingsRequireAdmin()) return;
  settingsBaiduReset();
  SETTINGS_BAUDU.seq += 1;
  openModal(settingsHTML`${icon("cloud", 18)} ${esc(settingsT("添加百度网盘"))}`, settingsBaiduBody(), settingsBaiduFoot(), {
    onClose: () => { SETTINGS_BAUDU.seq += 1; }
  });
}
function settingsBaiduOpenReauth(id) {
  if (!settingsRequireAdmin()) return;
  const mount = SETTINGS.mounts.find(m => m.id === id);
  if (!mount || settingsMountKind(mount) !== "baidu") return;
  settingsBaiduReset();
  SETTINGS_BAUDU.seq += 1;
  Object.assign(SETTINGS_BAUDU, {
    reauthId: id,
    account: mount.host || "",
    selected: settingsDavNormPath(mount.remote_path || "/") || "/",
    name: mount.share || "",
    encoding: mount.text_encoding || "auto"
  });
  openModal(settingsHTML`${icon("cloud", 18)} ${esc(settingsT("重新授权百度网盘"))}`, settingsBaiduBody(), settingsBaiduFoot(), {
    onClose: () => { SETTINGS_BAUDU.seq += 1; }
  });
}
function settingsBaiduStep(next) {
  if (!settingsRequireAdmin() || next < 1 || next > 3 || next === SETTINGS_BAUDU.step) return;
  if (next === 2 && !SETTINGS_BAUDU.access_token) return;
  if (next === 3 && !SETTINGS_BAUDU.selected) return;
  // Collect review-step fields before leaving step 3.
  if (SETTINGS_BAUDU.step === 3) {
    Object.assign(SETTINGS_BAUDU, {
      name: String($("#baidu-name")?.value || "").trim() || settingsDavLeaf(SETTINGS_BAUDU.selected) || settingsT("百度网盘"),
      encoding: $("#baidu-encoding")?.value || "auto"
    });
  }
  SETTINGS_BAUDU.step = next;
  settingsBaiduPaint();
  // Auto-load root listing when entering step 2.
  if (next === 2 && !SETTINGS_BAUDU.entries.length) {
    settingsBaiduBrowse("");
  }
}
async function settingsBaiduAuth() {
  if (SETTINGS.busy.has("baidu:auth") || !settingsRequireAdmin()) return;
  const seq = SETTINGS_BAUDU.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_BAUDU.seq && modal === modalSeq;
  SETTINGS.busy.add("baidu:auth"); setModalFoot(settingsBaiduFoot());
  let authResult = null, failure = null;
  try { authResult = await api("POST", "/mounts/baidu/auth", {}); } catch (e) { failure = e; }
  SETTINGS.busy.delete("baidu:auth");
  if (!live()) return;
  if (failure) { await settingsFailure(failure, "baidu-err"); setModalFoot(settingsBaiduFoot()); return; }
  if (!authResult || !authResult.auth_url) {
    settingsError("baidu-err", "未能获取授权链接，请重试。");
    setModalFoot(settingsBaiduFoot()); return;
  }
  // Open the authorization URL in a popup. Baidu redirects it to our local callback
  // listener (http://zephyr.local:18931/callback), which is a different origin than the
  // console (https://zephyr.local): reading popup.location.href throws there, and the
  // callback page closes itself before a same-origin read could ever win the race. A
  // blocked popup has no location at all. Polling is therefore only a lucky fast path -
  // the listener captures the redirect on its own, so the code read here is an
  // optimisation and never a precondition for finishing the authorization.
  const popup = window.open(authResult.auth_url, "baidu_auth", "width=600,height=700,scrollbars=yes");
  const code = await new Promise((resolve) => {
    // F9 exemption: this probe deliberately has no document.hidden guard. While the user
    // works inside the OAuth popup the console tab is always hidden, so gating on
    // visibility would stop the authorization-code detection exactly when it must run.
    const check = setInterval(() => {
      if (!popup || popup.closed) { clearInterval(check); resolve(""); return; }
      try {
        const url = new URL(popup.location.href);
        if (url.searchParams.get("code")) {
          const code = url.searchParams.get("code");
          popup.close();
          clearInterval(check);
          resolve(code);
        }
      } catch (e) { /* cross-origin, keep waiting */ }
    }, 500);
    // Stop polling after 2 minutes. An empty code is the normal outcome, not a failure.
    setTimeout(() => { clearInterval(check); resolve(""); }, 120000);
  });
  // Exchange the code for tokens whatever the popup yielded, and even when no popup opened:
  // the request handler uses the code its own listener captured whenever the body sends none.
  // The exchange outruns the console's default 30 s read only because the server holds the
  // request for baiduAuthTimeout (2 min) while it waits for that redirect, so this one call
  // carries a budget past it; otherwise the generic 请求超时 fires first and the listener
  // address named below never reaches the operator.
  SETTINGS.busy.add("baidu:auth"); setModalFoot(settingsBaiduFoot());
  let tokenResult = null;
  try { tokenResult = await api("POST", "/mounts/baidu/token", { code: code || "", redirect_uri: authResult.redirect_uri || "" }, { timeout: 130000 }); } catch (e) { failure = e; }
  SETTINGS.busy.delete("baidu:auth");
  if (!live()) return;
  if (failure) {
    // A timeout means the server never saw the redirect, so the blocker is this device
    // reaching the listener rather than the login itself. Name the address instead of the
    // old vague "授权未完成", which sent people back to the same dead end.
    if (failure.code === "oauth_callback_timeout") {
      let callback = "zephyr.local:18931";
      try { callback = new URL(authResult.redirect_uri).host || callback; } catch (e) { /* keep the documented default */ }
      settingsError("baidu-err", settingsT("未收到百度网盘的授权回调，请确认这台设备能打开 {host} 后重试。", { host: callback }));
      setModalFoot(settingsBaiduFoot()); return;
    }
    await settingsFailure(failure, "baidu-err"); setModalFoot(settingsBaiduFoot()); return;
  }
  if (!tokenResult || !tokenResult.ok || !tokenResult.access_token) {
    settingsError("baidu-err", "授权令牌交换失败，请重试。");
    setModalFoot(settingsBaiduFoot()); return;
  }
  Object.assign(SETTINGS_BAUDU, {
    account: tokenResult.account || SETTINGS_BAUDU.account || settingsT("百度网盘用户"),
    access_token: tokenResult.access_token,
    refresh_token: tokenResult.refresh_token || "",
    expires_at: Number(tokenResult.expires_at) > 0 ? Number(tokenResult.expires_at) : 0
  });
  settingsBaiduPaint();
  if (SETTINGS_BAUDU.reauthId) { await settingsBaiduReauthSave(); return; }
  settingsToast("百度网盘授权成功，请选择要索引的文件夹。", "ok");
}
async function settingsBaiduBrowse(dir) {
  if (SETTINGS.busy.has("baidu:browse") || !settingsRequireAdmin()) return;
  const path = dir != null ? settingsDavNormPath(dir) : "";
  const seq = SETTINGS_BAUDU.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_BAUDU.seq && modal === modalSeq;
  let listing = null, failure = null;
  SETTINGS.busy.add("baidu:browse"); settingsBaiduPaint();
  try {
    listing = await api("POST", "/mounts/baidu/browse", {
      access_token: SETTINGS_BAUDU.access_token,
      refresh_token: SETTINGS_BAUDU.refresh_token,
      expires_at: Number(SETTINGS_BAUDU.expires_at) || 0,
      dir: path
    });
  } catch (e) { failure = e; }
  SETTINGS.busy.delete("baidu:browse");
  if (!live()) return;
  if (listing && listing.access_token) {
    Object.assign(SETTINGS_BAUDU, {
      access_token: listing.access_token,
      refresh_token: listing.refresh_token || SETTINGS_BAUDU.refresh_token,
      expires_at: Number(listing.expires_at) > 0 ? Number(listing.expires_at) : 0
    });
  }
  settingsBaiduPaint();
  if (failure) { await settingsFailure(failure, "baidu-err"); return; }
  if (!listing || !Array.isArray(listing.entries)) { settingsError("baidu-err", "目录列表读取失败，请重试或换一个子目录。"); return; }
  const parent = listing.parent === null || listing.parent === undefined || String(listing.parent).trim() === "" ? "" : settingsDavNormPath(listing.parent);
  Object.assign(SETTINGS_BAUDU, {
    dir: settingsDavNormPath(listing.path) || path,
    parent: parent === null ? "" : parent,
    entries: listing.entries, truncated: listing.truncated === true
  });
  settingsBaiduPaint();
}
function settingsBaiduPick(path) {
  if (!settingsRequireAdmin()) return;
  const chosen = settingsDavNormPath(path);
  if (!chosen) { settingsError("baidu-err", "请在列表里选择一个文件夹。"); return; }
  SETTINGS_BAUDU.selected = chosen;
  SETTINGS_BAUDU.name = settingsDavLeaf(chosen) || settingsT("百度网盘");
  settingsError("baidu-err", "");
  settingsBaiduPaint();
}
async function settingsBaiduSave() {
  if (SETTINGS.busy.has("baidu:save") || !settingsRequireAdmin()) return;
  // Collect review-step fields.
  Object.assign(SETTINGS_BAUDU, {
    name: String($("#baidu-name")?.value || "").trim() || settingsDavLeaf(SETTINGS_BAUDU.selected) || settingsT("百度网盘"),
    encoding: $("#baidu-encoding")?.value || "auto"
  });
  const chosen = SETTINGS_BAUDU.selected;
  if (!chosen) { settingsError("baidu-err", "请先在第 2 步选择一个包含音乐的目录。"); return; }
  const seq = SETTINGS_BAUDU.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_BAUDU.seq && modal === modalSeq;
  // The credential is the OAuth token JSON, sealed by the server.
  const token = { access_token: SETTINGS_BAUDU.access_token, refresh_token: SETTINGS_BAUDU.refresh_token };
  if (Number(SETTINGS_BAUDU.expires_at) > 0) token.expires_at = Number(SETTINGS_BAUDU.expires_at);
  const tokenJSON = JSON.stringify(token);
  const body = {
    kind: "baidu", host: SETTINGS_BAUDU.account, remote_path: chosen,
    password: tokenJSON, share: SETTINGS_BAUDU.name,
    text_encoding: SETTINGS_BAUDU.encoding || "auto",
    auto_scan: 1, scan_interval_min: 0
  };
  let created = null, failure = null;
  SETTINGS.busy.add("baidu:save"); setModalFoot(settingsBaiduFoot());
  try { created = await api("POST", "/mounts", body); } catch (e) { failure = e; }
  SETTINGS.busy.delete("baidu:save");
  if (!live()) return;
  if (failure) { await settingsFailure(failure, "baidu-err"); setModalFoot(settingsBaiduFoot()); return; }
  settingsToast(created?.reused ? "同一百度网盘目录已经添加过，已复用现有音乐源与索引。" : "百度网盘音乐源已添加，请先挂载再更新扫描。", "ok");
  closeModal();
  await refreshSettings();
}
async function settingsBaiduReauthSave() {
  const state = SETTINGS_BAUDU;
  if (SETTINGS.busy.has("baidu:save") || !settingsRequireAdmin()) return;
  const id = state.reauthId;
  const mount = SETTINGS.mounts.find(m => m.id === id);
  if (!mount || !state.access_token) {
    settingsError("baidu-err", "授权尚未完成，请先登录百度账号。");
    settingsBaiduPaint();
    return;
  }
  const seq = state.seq, modal = modalSeq;
  const live = () => seq === SETTINGS_BAUDU.seq && modal === modalSeq;
  const token = { access_token: state.access_token, refresh_token: state.refresh_token };
  if (Number(state.expires_at) > 0) token.expires_at = Number(state.expires_at);
  const tokenJSON = JSON.stringify(token);
  // The folder identity is fixed for an existing source; only the credential changes.
  const body = {
    kind: "baidu", host: mount.host, remote_path: mount.remote_path || "/",
    share: mount.share || "", password: tokenJSON,
    text_encoding: mount.text_encoding || "auto"
  };
  let updated = null, mounted = null, failure = null;
  SETTINGS.busy.add("baidu:save"); settingsBaiduPaint();
  try {
    updated = await api("PATCH", `/mounts/${enc(id)}`, body);
    if (!updated || updated.id !== id) throw new Error("更新授权未返回确认，请刷新后重试。");
    mounted = await api("POST", `/mounts/${enc(id)}/mount`, {});
  } catch (e) { failure = e; }
  SETTINGS.busy.delete("baidu:save");
  if (!live()) return;
  if (failure) { await settingsFailure(failure, "baidu-err"); settingsBaiduPaint(); return; }
  if (!mounted || mounted.id !== id) {
    settingsError("baidu-err", "更新授权后未收到挂载结果，请刷新后重试。");
    settingsBaiduPaint(); return;
  }
  if (mounted.status === "mounted") {
    settingsToast("百度网盘授权已更新，音乐源已重新挂载。", "ok");
    closeModal();
    await refreshSettings();
    return;
  }
  settingsError("baidu-err", settingsT("授权已保存，但重新挂载失败：{detail}", { detail: mounted.detail || settingsT("请检查网络后重试。") }));
  settingsBaiduPaint();
}

// 组件与软件包: the manageable inventory — component library, BOM templates and
// the APT source registry — lives here. The old static 组件来源与获取渠道 prose
// table was dropped: each component's origin now shows on its own catalog card,
// and the sources that terminals actually pull from are listed below it.
// shellCatalog gates its write buttons on tcManage(), which refreshSettings
// keeps honest against the settings session.
function settingsComponentsShell() {
  const hint = settingsAdmin() ? "" : settingsHTML`<section class="card"><p class="settings-small">${settingsT("只读浏览软件包与安装源；上传、编辑与下发需先解锁管理员。")}</p></section>`;
  return hint + shellCatalog() + settingsAptSourcesCard();
}
function settingsAptSourcesCard() {
  return `<section class="card settings-apt-host">${settingsAptSourcesBody()}</section>`;
}
function settingsAptSourcesBody() {
  const list = SETTINGS.aptSources;
  const rows = Array.isArray(list) && list.length ? list.map(src => settingsHTML`<div class="settings-apt-row"><strong>${esc(src.name || "")}</strong><span class="mono txt-faint">${esc(src.url || "")}</span><span class="settings-small">${esc((src.components || "main").toString())}${Array.isArray(src.distros) && src.distros.length ? " · " + esc(src.distros.join(" ")) : ""}</span></div>`).join("")
    : list === null || list === undefined ? settingsHTML`<p class="settings-small">${settingsT("正在读取安装源…")}</p>`
    : settingsHTML`<p class="settings-small">${settingsT("尚未登记第三方 APT 源；发行版自带的软件包无需额外源。")}</p>`;
  const manage = settingsAdmin() ? settingsButton("apt-sources", settingsT("管理安装源"), { icon: "globe", className: "ghost sm" }) : "";
  return `<h3>${icon("globe", 17)} ${settingsT("安装源（APT）")}</h3>${rows}<div class="settings-card-foot">${manage}</div>`;
}
async function settingsRefreshAptSources() {
  if (!settingsAdmin()) { SETTINGS.aptSources = []; settingsPaintAptSources(); return; }
  try {
    const res = await api("GET", "/apt-sources");
    SETTINGS.aptSources = Array.isArray(res) ? res : (Array.isArray(res?.sources) ? res.sources : []);
  } catch (e) {
    SETTINGS.aptSources = Array.isArray(SETTINGS.aptSources) ? SETTINGS.aptSources : [];
  }
  settingsPaintAptSources();
}
function settingsPaintAptSources() {
  const host = document.querySelector("#settings-block-packages .settings-apt-host");
  if (host) host.innerHTML = settingsAptSourcesBody();
}
// The MCP card is an operations sheet, not marketing copy: the server itself
// speaks Streamable HTTP at /api/v1/mcp, so the primary path is a URL plus a
// revocable tier token minted right here; the stdio plugin stays as the
// loopback/offline fallback. Configs are generated against the address this
// console is actually served from.
const SETTINGS_MCP = { tokens: null, error: "", busy: false };
const SETTINGS_MCP_TOOLS = [
  ["发现", "list_nodes · list_playback_devices · list_devices"],
  ["播放控制", "play_track · pause · resume · stop · seek · set_volume · select_device"],
  ["队列", "queue_get · queue_set · queue_enqueue · queue_next · queue_prev · queue_jump · queue_mode"],
  ["检索", "search_library（albums / tracks / artists / genres / years）· player_status"],
  ["均衡", "eq_get · eq_set"],
];
function settingsMcpCard() {
  const origin = (typeof location !== "undefined" && location.origin && location.origin !== "null") ? location.origin : "http://127.0.0.1:8080";
  SETTINGS.mcpHttpUrl = origin + "/api/v1/mcp";
  SETTINGS.mcpConfigHttp = JSON.stringify({
    mcpServers: {
      "hifihub-player": { type: "http", url: SETTINGS.mcpHttpUrl, headers: { Authorization: "Bearer <TOKEN>" } }
    }
  }, null, 2);
  SETTINGS.mcpConfig = JSON.stringify({
    mcpServers: {
      "hifihub-player": {
        command: "C:/hifihub-player/bin/hifihub-mcp.exe",
        env: { HIFIHUB_BASE_URL: origin }
      }
    }
  }, null, 2);
  const steps = [
    "从下方链接下载对应平台的安装包并解压（SHA256SUMS 可校验完整性）。",
    "把解压出的 hifihub-player 目录放到智能体可读的位置；Qoder 直接放入插件目录，包内 .mcp.json 已按平台指向可执行文件。",
    "其他 MCP 客户端按下例把 command 指向包内 bin/hifihub-mcp，重启客户端后即可看到 21 个播放工具。"
  ];
  return settingsHTML`<div class="settings-mcp-block"><h4 id="settings-plugin-title">${icon("box", 16)} ${settingsT("智能体接入（MCP）")}</h4>
    <p>${settingsT("服务端自带 Streamable HTTP 的 MCP 端点（/api/v1/mcp），智能体凭令牌直连即可检索曲库与控制播放，无需安装任何组件；标准输出（stdio）插件作为同机回环的备用通道保留。")}</p>
    <h4>${settingsT("直连（推荐）")}</h4>
    <div class="settings-mcp-config"><div class="settings-mcp-config-head"><span class="settings-small">${settingsT("客户端配置示例（把 <TOKEN> 换成下方生成的令牌）")}</span>${settingsButton("settings-mcp-copy-http", "复制配置", { icon: "copy", className: "ghost xs" })}</div><pre class="mono">${esc(SETTINGS.mcpConfigHttp)}</pre></div>
    <div class="settings-mcp-tokens" id="settings-mcp-tokens">${settingsMcpTokensBody()}</div>
    <h4>${settingsT("备用：stdio 插件")}</h4>
    <ol class="settings-mcp-steps">${steps.map(s => settingsHTML`<li>${settingsT(s)}</li>`).join("")}</ol>
    <div class="settings-mcp-config"><div class="settings-mcp-config-head"><span class="settings-small">${settingsT("客户端配置示例（路径按实际位置修改）")}</span>${settingsButton("settings-mcp-copy", "复制配置", { icon: "copy", className: "ghost xs" })}</div><pre class="mono">${esc(SETTINGS.mcpConfig)}</pre></div>
    <h4>${settingsT("认证")}</h4>
    <p>${settingsT("直连令牌分两档：只读档仅暴露查询类工具（节点、状态、队列查询、检索、EQ 读取）；播放控制档包含全部 21 个工具。令牌可随时吊销，明文只在创建时显示一次。stdio 插件与服务端同机时走 127.0.0.1 回环自动取得会话，跨机部署设置 HIFIHUB_BASE_URL 与 HIFIHUB_SESSION_COOKIE；任何方式都切勿把管理员密码写入配置。")}</p>
    <h4>${settingsT("最小调用链")}</h4>
    <p class="mono settings-small">list_playback_devices → play_track → player_status</p>
    <details><summary>${settingsT("21 个工具一览")}</summary><dl class="settings-component-list">${SETTINGS_MCP_TOOLS.map(([group, tools]) => settingsHTML`<div><dt>${settingsT(group)}</dt><dd class="mono">${esc(tools)}</dd></div>`).join("")}</dl><p class="settings-small">${settingsT("每台设备独立。")}</p></details>
    <h4>${settingsT("安装包")}</h4>
    <dl class="settings-component-list">${[["Windows amd64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-windows-amd64.zip"], ["Linux amd64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-linux-amd64.zip"], ["Linux arm64", "Zephyr-HiFi-Kit-mcp-plugin-<server-version>-linux-arm64.zip"]].map(([platform, asset]) => settingsHTML`<div><dt>${esc(platform)}</dt><dd class="mono">${esc(asset)}</dd></div>`).join("")}</dl>
    <p class="settings-small">${settingsT("若当前版本的下载页尚无该资产，可用 sh scripts/build-plugin.sh 从源码构建。")}</p>
    <p><a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/releases/latest" target="_blank" rel="noopener noreferrer">${settingsT("下载与校验和")}</a> · <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/tree/main/plugins/hifihub-player" target="_blank" rel="noopener noreferrer">${settingsT("插件说明与源码")}</a></p></div>`;
}
function settingsMcpTokensBody() {
  if (!settingsAdmin()) return settingsHTML`<p class="settings-small">${settingsT("解锁管理员后可生成与管理智能体令牌。")}</p>`;
  if (SETTINGS_MCP.tokens === null) return settingsHTML`<div id="settings-mcp-tokens-list">${settingsNote("正在读取令牌…")}</div>${settingsMcpActions("")}`;
  const rows = SETTINGS_MCP.tokens.length ? SETTINGS_MCP.tokens.map(t => settingsHTML`<div class="settings-mcp-token-row"><span class="mono">${esc(t.label || settingsT("未命名"))}</span><span>${esc(settingsT(t.scope === "read" ? "只读" : "播放控制"))}</span><span class="settings-small">${esc(settingsDate(t.created_at * 1000, { dateStyle: "medium" }))}</span><span class="settings-small">${t.last_used ? settingsT("最近使用 {time}", { time: settingsDate(t.last_used * 1000, { dateStyle: "short", timeStyle: "short" }) }) : settingsT("从未使用")}</span>${settingsButton("settings-mcp-token-del", settingsT("吊销"), { className: "ghost xs", id: t.id, admin: true })}</div>`).join("") : settingsHTML`<p class="settings-small">${settingsT("尚无令牌。")}</p>`;
  return settingsHTML`<div class="settings-mcp-token-head"><h4>${settingsT("直连令牌")}</h4></div>${settingsMcpActions("")}<div id="settings-mcp-tokens-list">${rows}</div>`;
}
function settingsMcpActions() {
  return settingsHTML`<span class="btn-row">${settingsButton("settings-mcp-token-new", settingsT("生成只读令牌"), { icon: "plus", admin: true, task: "mcp-token" })}${settingsButton("settings-mcp-token-new-ctrl", settingsT("生成播放控制令牌"), { icon: "plus", admin: true, task: "mcp-token" })}</span>`;
}
async function settingsMcpTokensRefresh() {
  if (!settingsAdmin()) return;
  try {
    SETTINGS_MCP.tokens = await api("GET", "/settings/agent-tokens");
    SETTINGS_MCP.error = "";
  } catch (e) {
    SETTINGS_MCP.tokens = SETTINGS_MCP.tokens || [];
    SETTINGS_MCP.error = e.message || String(e);
  }
  settingsMcpPaintTokens();
}
function settingsMcpPaintTokens() {
  const el = $("#settings-mcp-tokens");
  if (el) el.innerHTML = settingsMcpTokensBody();
  settingsApplyAccess();
}
async function settingsMcpTokenCreate(scope) {
  if (!settingsRequireAdmin() || SETTINGS_MCP.busy) return;
  SETTINGS_MCP.busy = true;
  settingsMcpPaintTokens();
  try {
    const res = await api("POST", "/settings/agent-tokens", { label: "", scope });
    SETTINGS_MCP.secret = res.secret;
    await settingsMcpTokensRefresh();
    settingsShowMcpSecret(res.secret, scope);
    settingsToast("令牌已生成，明文只显示这一次，请立即复制保存。", "ok");
  } catch (e) {
    settingsToast(e.message || String(e), "err");
  } finally {
    SETTINGS_MCP.busy = false;
    settingsMcpPaintTokens();
  }
}
function settingsShowMcpSecret(secret, scope) {
  openModal(settingsHTML`${icon("key", 18)} ${settingsT("新令牌")}${settingsT("（")}${settingsT(scope === "read" ? "只读" : "播放控制")}${settingsT("）")}`,
    settingsHTML`<p class="settings-small">${settingsT("把下面的 Bearer 令牌填入智能体 MCP 配置的 Authorization 头；关闭本窗口后无法再次查看。")}</p><div class="token-box"><span class="tok mono" id="mcp-secret">${esc(secret)}</span>${settingsButton("settings-mcp-secret-copy", settingsT("复制"), { icon: "copy", className: "ghost sm" })}</div>`,
    settingsButton("modal-close", settingsT("我已保存"), { className: "primary" }), { onClose: () => { SETTINGS_MCP.secret = ""; } });
}
async function settingsMcpSecretCopy() {
  const text = SETTINGS_MCP.secret || "";
  if (!text) return;
  try {
    if (typeof navigator !== "undefined" && navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(text);
    settingsToast("令牌已复制到剪贴板。", "ok");
  } catch (e) { settingsToast("复制失败，请手动选中复制。", "err"); }
}
async function settingsMcpTokenDelete(id) {
  if (!settingsRequireAdmin()) return;
  if (!await confirmDlg({ title: settingsT("吊销令牌"), message: settingsT("使用该令牌的智能体将立即失去访问，且无法恢复。"), okText: settingsT("吊销"), danger: true })) return;
  try {
    await api("DELETE", "/settings/agent-tokens/" + encodeURIComponent(id));
    settingsToast("令牌已吊销。", "ok");
    await settingsMcpTokensRefresh();
  } catch (e) { settingsToast(e.message || String(e), "err"); }
}
async function settingsMcpCopy(target) {
  const text = target === "http" ? SETTINGS.mcpConfigHttp : SETTINGS.mcpConfig;
  try {
    if (typeof navigator !== "undefined" && navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
    } else {
      const ta = document.createElement("textarea");
      ta.value = text; ta.setAttribute("aria-hidden", "true");
      document.body.appendChild(ta); ta.select(); document.execCommand("copy"); ta.remove();
    }
    settingsToast("配置已复制到剪贴板。", "ok");
  } catch (e) { settingsToast("复制失败，请手动选中复制。", "err"); }
}
function settingsAboutShell() {
  return settingsAboutIntroShell() + settingsAboutDisclaimerShell();
}
/* 「怎么连接」插在产品介绍之后、免责声明之前：产品介绍回答“这是什么”，
   怎么连接回答“手机平板怎么用上它”，声明类材料垫底。两段各自成卡片，
   引导流程仍单独复用连接卡（experience.js），互不影响。 */
function settingsAboutIntroShell() {
  return settingsHTML`<section class="card"><h3>${icon("music", 17)} Zephyr HiFi Kit</h3><p>和风HiFi音乐播放套件</p>
      <p>${esc(settingsT("只为{name} 如沐和风，让音乐随心而动！", { name: settingsGreetName() }))}</p>
      <p><a href="https://www.zephyr.hk" target="_blank" rel="noopener noreferrer">官方网站</a> · <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit" target="_blank" rel="noopener noreferrer">源代码仓库</a></p>
      <div class="settings-about-update" id="upd-body" data-update-scope="server" role="region" aria-label="${esc(settingsT("服务端自升级"))}"><div id="upd-server"></div></div></section>`;
}
function settingsAboutDisclaimerShell() {
  return settingsHTML`    <section class="card settings-disclaimer" aria-labelledby="settings-disclaimer-title"><h3 id="settings-disclaimer-title">${icon("info", 17)} 免责声明</h3><details class="settings-advanced settings-disclaimer-fold"><summary>${esc(settingsT("许可、关联、支持边界、担保与合法使用共 5 条声明"))}</summary><ul class="settings-disclaimer-list">
      <li><strong>许可与归属：</strong>本项目采用 <a href="https://github.com/Eyebright/Zephyr-HiFi-Kit/blob/main/LICENSE" target="_blank" rel="noopener noreferrer">GNU AGPL-3.0 许可</a>，允许商业使用，通过网络提供服务时须同时提供对应源码，复制或分发时须保留版权声明及许可声明。第三方组件遵循各自许可，项目、产品名、协议名及商标归各自权利人所有。</li>
      <li><strong>非官方关联：</strong>名称引用仅用于说明来源与兼容性，不表示获得 Apple、腾讯、Signalyst 或其他权利人的官方授权、认证、背书或合作。</li>
      <li><strong>支持边界：</strong>列出来源不表示任何服务已安装或正在运行，也不保证所有协议能力可用；实际支持取决于组件版本、构建、设备与配置。</li>
      <li><strong>无担保与责任限制：</strong>在适用法律允许的范围内，软件按“原样”提供，不作任何明示或默示保证；作者及版权持有人不承担因使用软件产生的索赔、损害或其他责任。</li>
      <li><strong>合法使用：</strong>公开可获取不等于开源或可自由再分发；请遵守组件许可及适用法律，仅使用合法授权的音源与服务，并自行妥善备份数据。</li>
    </ul></details><p class="settings-small">Copyright (c) 2026 Zephyr HiFi Kit contributors</p></section>`;
}
// The about card greets the administrator by the name they chose on the profile
// step; the server version is reported by the self-update block in the same card.
function settingsGreetName() {
  const name = typeof XP !== "undefined" ? XP.profile?.display_name?.trim() : "";
  return name || settingsT("你");
}

function settingsMaintenanceShell() {
  return settingsHTML`<section class="card"><h3>音乐数据概况</h3><div id="settings-maintenance-counts" class="settings-count-grid">${settingsNote("解锁管理员后读取维护统计。")}</div></section>
    <section class="card"><h3>${icon("grid", 17)} ${settingsT("封面管理")}</h3><p>${settingsT("封面记录与图片都存在服务端；这里读用量、补全封面并清理，原音频不受影响。")}</p><div id="settings-covers-body">${settingsNote("解锁管理员后读取封面统计。")}</div><div id="settings-cover-fill-body">${settingsNote("解锁管理员后读取封面补全状态。")}</div><div id="settings-cover-fill-error" role="status" aria-live="polite"></div></section>
    <section class="card"><h3>${icon("listView", 17)} ${settingsT("歌词管理")}</h3><p>${settingsT("歌词按曲目缓存在服务端；终端播放时按需在线拉取，这里只读统计与清理。")}</p><div id="settings-lyrics-body">${settingsNote("解锁管理员后读取歌词统计。")}</div><div id="settings-lyrics-error" role="status" aria-live="polite"></div></section>
    <section class="card"><h3>${icon("edit", 17)} ${settingsT("曲库信息修复")}</h3><p>两种修复都只改写曲库记录，不动原音频；先预览，确认后才写曲库。</p><div class="settings-maintenance-row"><div><strong>${settingsT("补齐缺失标签")}</strong><p>${settingsT("读取每个候选文件的标签，按标签与目录规则填空，并重新合并这些曲目的专辑卡片。")}</p></div><span class="acts">${settingsButton("metadata-preview", "只读预览", { admin: true, task: "metadata-preview", icon: "eye", busyLabel: "正在预览…" })}${settingsButton("metadata-apply", "按预览补齐…", { domId: "metadata-apply", admin: true, task: "metadata-apply", className: "danger sm", busyLabel: "正在补齐…", blocked: true })}</span></div><div id="metadata-organization-note" class="settings-small" role="status" aria-live="polite"></div><div class="settings-maintenance-row"><div><strong>${settingsT("修复乱码标签")}</strong><p>${settingsT("只依据文件名和上级目录改写损坏字段；不读音频、不改曲目 ID。")}</p></div><span class="acts">${settingsButton("text-repair-preview", "预览乱码修复", { icon: "eye", task: "text-repair-preview", busyLabel: "正在预览…" })}${settingsButton("text-repair-apply", "修复乱码标签…", { admin: true, task: "text-repair-apply", className: "danger sm", busyLabel: "正在修复…" })}</span></div><div id="text-repair-note" class="settings-small" role="status"></div></section>
    <div id="settings-maintenance-error" role="status" aria-live="polite"></div>
    <section class="card"><h3>${icon("download", 17)} 音乐数据备份</h3><p>含：音乐源配置（不含凭据）、曲库、封面记录、播放列表与播放历史。</p><p class="settings-small">不含：凭据、终端身份、许可证、私钥、原音频与封面图片文件；整机迁移请同时备份 artwork 目录。</p>${settingsButton("settings-backup", "下载音乐 JSON 备份", { admin: true, task: "settings-backup", icon: "download", className: "primary", busyLabel: "正在备份…" })}</section>
    <section class="card settings-danger-zone"><h3>${icon("upload", 17)} 从备份恢复</h3><details class="settings-advanced settings-restore-note"><summary>${esc(settingsT("会用备份覆盖当前曲库；恢复前请先读注意事项。"))}</summary><p>会用备份覆盖当前曲库。先下载现有备份，并停止播放、卸载全部 SMB 共享。恢复后需重新填写目录凭据并重新扫描；封面图片与原音频不在备份内。</p></details><fieldset data-settings-admin data-settings-task="settings-restore" ${settingsAdmin() ? "" : "disabled"}><label class="field" for="settings-restore-file"><span>选择音乐 JSON 备份（最大 64 MiB）</span><input id="settings-restore-file" class="inp" type="file" accept=".json,application/json" data-change="settings-restore-file"></label><p id="settings-restore-file-note" class="settings-small" role="status">只在你选择文件并点击恢复后读取内容。</p>${settingsButton("settings-restore", "恢复并覆盖音乐数据…", { admin: true, task: "settings-restore", className: "danger", busyLabel: "正在恢复…" })}</fieldset></section>
    <section class="card settings-danger-zone"><h3>${icon("audit", 17)} 数据清理</h3><p>只删服务端保存的记录与缓存，不改原音频；播放中拒绝执行。</p><div class="settings-maintenance-row"><div><strong>${settingsT("全部曲目索引")}</strong><p>${settingsT("删除所有音乐源的曲目索引；清空后每个源都要重新扫描才能恢复浏览与播放，播放历史与播放列表保留。")}</p></div>${settingsButton("settings-cleanup", "清空全部曲目索引…", { admin: true, task: "cleanup-catalog", kind: "catalog", className: "danger sm", busyLabel: "正在清空…" })}</div><div class="settings-maintenance-row"><div><strong>${settingsT("操作日志")}</strong><p>${settingsT("只删数据库里的操作日志，不含进程日志文件。")}</p></div><fieldset data-settings-admin data-settings-task="cleanup-audit" ${settingsAdmin() ? "" : "disabled"}><label class="field settings-date-field" for="settings-audit-before"><span>保留此日期及之后的操作日志</span><input id="settings-audit-before" class="inp" type="date" required></label>${settingsButton("settings-cleanup", "按日期清理操作日志…", { admin: true, task: "cleanup-audit", kind: "audit", className: "danger sm", busyLabel: "正在清理…" })}</fieldset></div></section>
    <section class="card settings-danger-zone"><h3>${icon("clock", 17)} 播放记录清理</h3><p>${settingsT("清空只是把全部播放记录从展示中隐藏：口味统计、听歌时长与播放列表都不受影响，之后还能照常记录新的播放。")}</p><p>${settingsT("想逐条管理，请到首页「最近听过 → 单曲历史」里隐藏单条记录。")}</p>${settingsButton("settings-history-clear", "清空播放记录展示…", { admin: true, task: "history-clear", className: "danger", busyLabel: "正在清空…" })}</section>`;
}
async function settingsRefreshMaintenance(current) {
  if (!settingsAdmin()) {
    SETTINGS.maintenance = null; settingsInvalidateMetadata(false);
    const el = $("#settings-maintenance-counts"); if (el) el.innerHTML = settingsNote("维护统计、备份、恢复与清理均需管理员解锁。");
    settingsPaintMetadataOrganization();
    settingsSyncCoverFillPoll();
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
  settingsSyncCoverFillPoll();
}
const settingsMegabytes = n => (Number(n) / 1048576).toFixed(1) + " MB";
function settingsCountNumber(value) { return typeof value === "number" && Number.isFinite(value) && value >= 0; }
function settingsPaintMaintenance() {
  const result = SETTINGS.maintenance;
  if (!result || !settingsAdmin()) {
    const el = $("#settings-maintenance-counts"); if (el) el.innerHTML = settingsNote("维护统计、备份、恢复与清理均需管理员解锁。");
    return;
  }
  const counts = result?.counts || result, el = $("#settings-maintenance-counts"); if (!el) return;
  // 概况只回答曲库有多大；封面与歌词的附属数据各自成卡，读一张卡不必再扫一眼另一张。
  const tiles = [["tracks", "曲目"], ["albums", "专辑"], ["playlists", "播放列表"], ["mounts", "音乐源"], ["history", "历史记录"], ["audit", "操作日志"]];
  el.innerHTML = tiles.map(([key, label]) => settingsHTML`<div class="settings-count"><span>${esc(settingsT(label))}</span><strong>${settingsCountNumber(counts?.[key]) ? esc(settingsNumber(counts[key])) : "—"}</strong></div>`).join("");
  settingsPaintCovers();
  settingsPaintCoverFill();
  settingsPaintLyrics();
}
function settingsPaintCovers() {
  const el = $("#settings-covers-body"); if (!el) return;
  const result = SETTINGS.maintenance;
  if (!result || !settingsAdmin()) { el.innerHTML = settingsNote("解锁管理员后读取封面统计。"); return; }
  const counts = result?.counts || result;
  const tiles = [["covers", "封面记录"], ["cover_files", "封面文件"], ["covers_bytes", "封面占用", settingsMegabytes], ["covers_orphan", "孤立封面"], ["covers_missing", "封面文件缺失"]];
  const grid = tiles.map(([key, label, fmt]) => settingsHTML`<div class="settings-count"><span>${esc(settingsT(label))}</span><strong>${settingsCountNumber(counts?.[key]) ? esc(fmt ? fmt(counts[key]) : settingsNumber(counts[key])) : "—"}</strong></div>`).join("");
  el.innerHTML = settingsHTML`<div class="settings-count-grid">${grid}</div>
    <div class="settings-maintenance-row"><div><strong>${settingsT("孤立封面")}</strong><p>${settingsT("删除已无引用的封面记录与图片文件。")}</p></div>${settingsButton("settings-cleanup", "清理孤立封面…", { admin: true, task: "cleanup-orphan-covers", kind: "orphan-covers", busyLabel: "正在清理…" })}</div>`;
}
function settingsPaintLyrics() {
  const el = $("#settings-lyrics-body"); if (!el) return;
  const result = SETTINGS.maintenance;
  if (!result || !settingsAdmin()) { el.innerHTML = settingsNote("解锁管理员后读取歌词统计。"); return; }
  const counts = result?.counts || result;
  const tiles = [["lyrics", "歌词缓存"], ["lyrics_bytes", "歌词占用", settingsMegabytes], ["lyrics_synced", "同步歌词"]];
  // 歌词来源拆分是 0.97 服务端才有的字段；旧服务端不返回时这一行干脆不出现。
  const sources = [["lyrics_embedded", "内嵌歌词"], ["lyrics_sidecar", "侧车歌词"], ["lyrics_online", "在线歌词"], ["lyrics_none", "无歌词"], ["lyrics_pending", "待补歌词"]].filter(([key]) => settingsCountNumber(counts?.[key]));
  const tracks = Number(counts?.tracks), have = Number(counts?.lyrics);
  const coverage = settingsCountNumber(counts?.lyrics) && tracks > 0 ? settingsNumber(Math.round(have / tracks * 100)) + "%" : "—";
  const grid = [...tiles, ...sources].map(([key, label, fmt]) => settingsHTML`<div class="settings-count"><span>${esc(settingsT(label))}</span><strong>${settingsCountNumber(counts?.[key]) ? esc(fmt ? fmt(counts[key]) : settingsNumber(counts[key])) : "—"}</strong></div>`).join("") +
    settingsHTML`<div class="settings-count"><span>${esc(settingsT("歌词覆盖"))}</span><strong>${esc(coverage)}</strong></div>`;
  const online = result.lyrics_online_enabled === true;
  const notes = [online ? settingsT("在线抓取已开启") : settingsT("在线抓取已关闭")];
  if (!online && settingsCountNumber(counts?.lyrics_pending) && counts.lyrics_pending > 0) notes.push(settingsT("有待补歌词，但在线抓取已关闭；开启后播放时才会补上。"));
  el.innerHTML = settingsHTML`<div class="settings-count-grid">${grid}</div>
    <p class="settings-small">${esc(notes.join(" · "))}</p>
    ${have === 0 ? settingsNote("曲库还没有歌词缓存。扫描带词文件或在终端播放后这里才会出现记录。") : ""}
    <div class="settings-maintenance-row"><div><strong>${settingsT("清理在线歌词")}</strong><p>${settingsT("删除在线抓到的歌词，以及它留下的未命中与待补记录；下次播放重新查找。内嵌与同名侧车歌词不受影响。")}</p></div><span class="acts">${settingsButton("settings-lyrics-clear", "清理在线歌词…", { admin: true, task: SETTINGS_LYRICS_TASKS.online, kind: "online", busyLabel: "正在清理…" })}</span></div>
    <div class="settings-maintenance-row"><div><strong>${settingsT("清空全部歌词缓存")}</strong><p>${settingsT("删除全部歌词缓存行；内嵌与 .lrc 文件本身不动，重扫或播放后重建。")}</p></div><span class="acts">${settingsButton("settings-lyrics-clear", "清空全部歌词缓存…", { admin: true, task: SETTINGS_LYRICS_TASKS.all, kind: "all", className: "danger sm", busyLabel: "正在清空…" })}</span></div>`;
}
// --- 歌词缓存清理 ---
// A lyric row is a cache: deleting one costs a re-read or a request to the provider on the next
// listen, and nothing else. The card therefore previews first and shows the exact row count in the
// confirmation, so an operator clears the online answers without emptying the local reads by accident.
const SETTINGS_LYRICS_TASKS = { online: "lyrics-clear-online", all: "lyrics-clear-all" };
async function settingsLyricsClear(scope) {
  const wanted = scope === "all" ? "all" : "online";
  const task = SETTINGS_LYRICS_TASKS[wanted];
  if (!settingsRequireAdmin() || SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task); settingsApplyAccess(); settingsPaintLyrics();
  settingsError("settings-lyrics-error", "");
  try {
    const preview = await api("GET", "/settings/maintenance/lyrics-preview?scope=" + wanted);
    if (!preview || typeof preview.rows !== "number" || preview.rows < 0 || typeof preview.bytes !== "number") throw new Error("服务端未返回歌词预览，请刷新后重试。");
    if (preview.rows === 0) {
      settingsToast(settingsT(wanted === "all" ? "歌词缓存已经是空的。" : "没有在线抓取的歌词可清理。"), "warn");
      return;
    }
    const confirmed = await confirmDlg({
      title: settingsT(wanted === "all" ? "清空全部歌词缓存？" : "清理在线歌词？"),
      message: settingsT("即将删除 {rows} 条歌词缓存（约 {size}）。原音频与歌词文件不受影响，播放时会重新建立缓存。", { rows: settingsNumber(preview.rows), size: settingsMegabytes(preview.bytes) }),
      okText: settingsT(wanted === "all" ? "确认清空" : "确认清理"),
      danger: true
    });
    if (!confirmed) return;
    const result = await api("POST", "/settings/maintenance/lyrics/clear", { scope: wanted, confirm: "RESET" });
    if (!result || result.applied !== true || typeof result.deleted !== "number") throw new Error("服务端未返回清理结果，请刷新后核实。");
    settingsToast(settingsT("已清理 {rows} 条歌词缓存。", { rows: settingsNumber(result.deleted) }), "ok");
    await settingsRefreshMaintenance(() => true);
  } catch (e) {
    await settingsFailure(e, "settings-lyrics-error", settingsT("歌词缓存清理失败，请刷新状态核实。"));
  } finally {
    SETTINGS.busy.delete(task); settingsApplyAccess(); settingsPaintLyrics();
  }
}
// --- 封面补全 ---
// The cover worker runs on its own pace; this card just reads the queue and hands the operator two
// buttons: one to re-queue every album still missing a picture, and one to roll back the ones the
// server fetched online. The preview endpoint is the gate before the rollback, so an operator sees
// what will be cleared before confirming.
const SETTINGS_COVER_FILL_RUN_TASK = "cover-fill-run";
const SETTINGS_COVER_FILL_RESET_TASK = "cover-fill-reset";
const SETTINGS_COVER_FILL_POLL = "view:cover-fill";
const SETTINGS_COVER_FILL_POLL_MS = 2500;
function settingsCoverFillPolling() {
  if (!settingsHere() || SETTINGS.section !== "maintenance" || !settingsAdmin()) return false;
  const cf = SETTINGS.maintenance?.cover_fill;
  if (!cf) return false;
  return Number(cf.queued) > 0 || Number(cf.running) > 0 || cf.pass?.running === true;
}
function settingsSyncCoverFillPoll() {
  if (typeof poll !== "function" || typeof stopPoll !== "function" || typeof polls === "undefined") return;
  if (!settingsCoverFillPolling()) { stopPoll(SETTINGS_COVER_FILL_POLL); return; }
  if (polls.has(SETTINGS_COVER_FILL_POLL)) return;
  poll(SETTINGS_COVER_FILL_POLL, () => {
    if (!settingsCoverFillPolling()) { stopPoll(SETTINGS_COVER_FILL_POLL); return null; }
    return settingsRefreshMaintenance(() => settingsHere() && SETTINGS.section === "maintenance");
  }, SETTINGS_COVER_FILL_POLL_MS);
}
function settingsPaintCoverFill() {
  const el = $("#settings-cover-fill-body"); if (!el) return;
  const result = SETTINGS.maintenance;
  if (!result || !settingsAdmin()) { el.innerHTML = settingsNote("解锁管理员后读取封面补全状态。"); return; }
  const cf = result.cover_fill;
  if (!cf) { el.innerHTML = settingsNote("服务端未返回封面补全统计，请刷新后重试。"); return; }
  // One cumulative bar answers the only question the operator asks: how many albums needed art and
  // how many the server has already borrowed. Total is what is still bare plus what is filled; the
  // pass and queue states only decide whether the card announces a live run (the poll in
  // settingsSyncCoverFillPoll keeps those numbers moving while anything is in flight).
  const count = v => Number.isFinite(Number(v)) && Number(v) >= 0 ? Math.floor(Number(v)) : 0;
  const missing = count(cf.albums_missing), done = count(cf.online_covers);
  const total = missing + done;
  const active = cf.pass?.running === true || count(cf.queued) > 0 || count(cf.running) > 0;
  const pct = total > 0 ? Math.round(done / total * 100) : 100;
  const line = [];
  if (active) line.push(settingsT("补全进行中…"));
  else if (total === 0) line.push(settingsT("曲库没有缺封面的专辑。"));
  else if (missing === 0) line.push(settingsT("补全完成"));
  if (total > 0) line.push(settingsT("已补全 {done} / 共 {total} 张", { done: settingsNumber(done), total: settingsNumber(total) }));
  el.innerHTML = settingsHTML`<h4>${settingsT("封面在线补全")}</h4>
    <div class="settings-cover-fill-progress">
      <div class="scan-bar${active && total === 0 ? " indet" : ""}" role="progressbar" aria-label="${esc(settingsT("封面补全进度"))}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${active && total === 0 ? 0 : pct}"${active && total === 0 ? settingsHTML` aria-valuetext="${esc(settingsT("补全进行中…"))}"` : ""}><span style="width:${active && total === 0 ? 0 : pct}%"></span></div>
      <p class="settings-small">${esc(line.join(" · "))}</p>
    </div>
    <div class="settings-maintenance-row"><div><strong>${settingsT("立即补全封面")}</strong><p>${settingsT("把缺封面的专辑加入后台补全队列，按节奏联网查找；不覆盖已有封面。")}</p></div><span class="acts">${settingsButton("settings-cover-fill-run", "立即补全封面", { admin: true, task: SETTINGS_COVER_FILL_RUN_TASK, icon: "refresh", busyLabel: "正在入队…" })}</span></div>
    <div class="settings-maintenance-row"><div><strong>${settingsT("回滚在线封面")}</strong><p>${settingsT("只删在线补全的封面，保留专辑自带与已审阅的。")}</p></div><span class="acts">${settingsButton("settings-cover-fill-reset", "回滚在线封面…", { admin: true, task: SETTINGS_COVER_FILL_RESET_TASK, className: "danger sm", busyLabel: "正在回滚…" })}</span></div>`;
}
async function settingsCoverFillRun() {
  const task = SETTINGS_COVER_FILL_RUN_TASK;
  if (!settingsRequireAdmin() || SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task); settingsApplyAccess(); settingsPaintCoverFill();
  settingsError("settings-cover-fill-error", "");
  try {
    const result = await api("POST", "/settings/maintenance/cover-fill");
    if (!result || typeof result.enqueued !== "number" || result.enqueued < 0) throw new Error("服务端未返回入队数，请刷新后重试。");
    SETTINGS.maintenance = { ...SETTINGS.maintenance, cover_fill: result.status };
    settingsPaintCoverFill();
    settingsToast(settingsT("已入队 {count} 张专辑。", { count: settingsNumber(result.enqueued) }), "ok");
  } catch (e) {
    await settingsFailure(e, "settings-cover-fill-error", settingsT("封面补全未能入队，曲库未被修改。"));
  } finally {
    SETTINGS.busy.delete(task); settingsApplyAccess(); settingsPaintCoverFill(); settingsSyncCoverFillPoll();
  }
}
async function settingsCoverFillReset() {
  const task = SETTINGS_COVER_FILL_RESET_TASK;
  if (!settingsRequireAdmin() || SETTINGS.busy.has(task)) return;
  SETTINGS.busy.add(task); settingsApplyAccess(); settingsPaintCoverFill();
  settingsError("settings-cover-fill-error", "");
  try {
    const preview = await api("GET", "/settings/maintenance/cover-fill-preview");
    if (!preview || typeof preview.albums !== "number" || typeof preview.images !== "number") throw new Error("读取封面回滚预览失败，请刷新后重试。");
    if (preview.albums === 0 && preview.images === 0) {
      settingsToast(settingsT("没有可回滚的在线封面。"), "warn");
      return;
    }
    const confirmed = await confirmDlg({
      title: settingsT("回滚在线封面？"),
      message: settingsT("即将清除 {albums} 张专辑的 {images} 张在线封面；{kept} 张专辑自带或已审阅的封面不受影响。", { albums: settingsNumber(preview.albums), images: settingsNumber(preview.images), kept: settingsNumber(preview.kept) }),
      okText: settingsT("确认回滚"),
      danger: true
    });
    if (!confirmed) return;
    const result = await api("POST", "/settings/maintenance/cover-fill/reset", { confirm: "RESET" });
    if (!result || typeof result.albums !== "number" || typeof result.images !== "number") throw new Error("服务端未返回回滚结果，请刷新后重试。");
    settingsToast(settingsT("已清除 {albums} 张专辑的 {images} 张在线封面。", { albums: settingsNumber(result.albums), images: settingsNumber(result.images) }), "ok");
    await settingsRefreshMaintenance(() => true);
  } catch (e) {
    await settingsFailure(e, "settings-cover-fill-error", settingsT("封面回滚失败，请刷新状态核实。"));
  } finally {
    SETTINGS.busy.delete(task); settingsApplyAccess(); settingsPaintCoverFill(); settingsSyncCoverFillPoll();
  }
}
// F3: the seats summary and the idle guard both ride the console-wide readNodes() reader in
// app.js, so a repaint, a session flip and the pre-action check share one in-flight /nodes GET.
async function settingsEnsureIdle() {
  const nodes = await readNodes();
  if (!Array.isArray(nodes)) throw new Error("无法检查终端播放状态，请稍后重试。");
  if (nodes.some(n => n.playing)) throw new Error("有终端正在播放，已取消操作。请停止播放后重试；服务端会再次校验。");
}
async function settingsBackup() {
  if (SETTINGS.busy.has("settings-backup") || !settingsRequireAdmin()) return;
  SETTINGS.busy.add("settings-backup"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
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
  finally { SETTINGS.busy.delete("settings-backup"); settingsApplyAccess(); }
}
function settingsRestoreFileChanged(input) {
  const file = input.files?.[0], note = $("#settings-restore-file-note");
  if (note) note.textContent = !file ? settingsT("只在你选择文件并点击恢复后读取内容。") : file.size > 64 * 1024 * 1024 ? settingsT("文件超过 64 MiB，请选择更小的音乐 JSON 备份。") : settingsT("{name} · {size}；尚未读取内容。", { name: file.name, size: fmtBytes(file.size) });
}
async function settingsRestore() {
  if (SETTINGS.busy.has("settings-restore") || !settingsRequireAdmin()) return;
  const input = $("#settings-restore-file"), file = input?.files?.[0];
  if (!file || !file.size || file.size > 64 * 1024 * 1024) { settingsError("settings-maintenance-error", "请选择非空音乐 JSON 备份，文件最大 64 MiB。"); return; }
  SETTINGS.busy.add("settings-restore"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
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
  finally { backup = null; SETTINGS.busy.delete("settings-restore"); settingsApplyAccess(); }
}
function settingsInvalidateMetadata(repaint = true) {
  SETTINGS.metadataSeq++;
  SETTINGS.metadataPreview = null;
  // Every call site means "what this page holds is no longer trustworthy" (the session
  // flipped, a destructive action wiped the catalog, the server rejected a token), and a
  // locked page reads different rows than an unlocked one. Forgetting which blocks already
  // have data is what makes the next pass fill them again instead of leaving a skeleton.
  // Album regrouping has no card of its own any more: the re-scan, the tag fill and the
  // damaged-tag repair each regroup the rows they touch, so there is no preview token here
  // to invalidate.
  settingsForgetBlocks();
  if (repaint && settingsHere()) settingsPaintMetadataOrganization();
}
function settingsPaintMetadataOrganization() {
  const note = $("#metadata-organization-note"), apply = $("#metadata-apply"), preview = SETTINGS.metadataPreview;
  if (!note || !apply) return;
  const ready = !!preview && typeof preview.preview_token === "string" && !!preview.preview_token && Number.isFinite(preview.count) && preview.count > 0;
  if (ready) apply.dataset.settingsBlocked = "false"; else apply.dataset.settingsBlocked = "true";
  settingsApplyAccess();
  if (!preview) { note.innerHTML = ""; return; }
  if (!Number.isFinite(preview.count) || preview.count < 0) { note.innerHTML = settingsNote("补齐预览结果无效，请重新预览。", "err"); return; }
  const blocks = [];
  if (!preview.count) {
    blocks.push(settingsNote("没有缺失标签需要补齐。"));
  } else {
    const kind = preview.unavailable > 0 ? "warn" : "info";
    blocks.push(settingsNote(settingsT("待补齐 {count} 首；预计形成 {albums} 个专辑分组，其中 {unidentified} 首没有可依据的标签。", { count: settingsNumber(preview.count), albums: settingsNumber(preview.estimated_albums || 0), unidentified: settingsNumber(preview.unidentified || 0) }), kind));
    const formats = Object.entries(preview.formats || {}).sort((a, b) => b[1] - a[1]).slice(0, 8).map(([name, count]) => `${name} ${settingsNumber(count)}`).join("、");
    if (formats) blocks.push(settingsHTML`<p class="settings-small">${esc(settingsT("格式分布：{formats}", { formats }))}</p>`);
    const kept = (preview.favorite_risks || []).filter(x => x.action === "keep").length;
    if (kept) blocks.push(settingsNote(settingsT("{count} 个收藏专辑因目标不唯一而保留原收藏记录。", { count: settingsNumber(kept) }), "warn"));
    if (preview.unavailable > 0) blocks.push(settingsNote(settingsT("{count} 首音乐源不可用，会保持原样；确认补齐时会明确跳过这些曲目。", { count: settingsNumber(preview.unavailable) }), "warn"));
    if (preview.tag_errors > 0) blocks.push(settingsNote(settingsT("{count} 首标签解析异常；仍按可读取标签与目录规则预览。", { count: settingsNumber(preview.tag_errors) }), "warn"));
    const samples = (preview.samples || []).slice(0, 8);
    if (samples.length) blocks.push(settingsHTML`<ul class="settings-small">${samples.map(s => settingsHTML`<li>${esc(s.rel_path)} → ${esc(s.new_artist || "—")} / ${esc(s.new_album || "—")}</li>`).join("")}</ul>`);
  }
  note.innerHTML = blocks.join("");
}
async function settingsMetadataPreview() {
  if (SETTINGS.busy.has("metadata-preview") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = ++SETTINGS.metadataSeq;
  SETTINGS.metadataPreview = null; settingsPaintMetadataOrganization();
  SETTINGS.busy.add("metadata-preview"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const preview = await api("GET", "/settings/maintenance/metadata-preview");
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (!preview || typeof preview.preview_token !== "string" || !preview.preview_token || !Number.isFinite(preview.count) || preview.count < 0) throw new Error("补齐预览结果无效，请重新预览。");
    SETTINGS.metadataPreview = preview;
    settingsPaintMetadataOrganization();
    settingsToast(settingsT("补齐预览完成：{count} 首", { count: settingsNumber(preview.count) }), "ok");
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    settingsInvalidateMetadata(); await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("metadata-preview"); settingsApplyAccess(); }
}
async function settingsMetadataApply() {
  const preview = SETTINGS.metadataPreview;
  if (!preview?.count || typeof preview.preview_token !== "string" || !preview.preview_token) { settingsError("settings-maintenance-error", "请先运行只读预览。"); return; }
  if (SETTINGS.busy.has("metadata-apply") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch, seq = SETTINGS.metadataSeq;
  SETTINGS.busy.add("metadata-apply"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const skipped = preview.unavailable > 0 ? settingsNumber(preview.unavailable) : "0";
    const message = settingsT("将只补齐 {count} 首曲目的缺失标签，预计形成 {albums} 个专辑分组。有效标签与原音频不变；不唯一的收藏专辑会保留原记录。", { count: settingsNumber(preview.count), albums: settingsNumber(preview.estimated_albums || 0) }) + (preview.unavailable > 0 ? " " + settingsT("{count} 首音乐源不可用，会保持原样；确认补齐时会明确跳过这些曲目。", { count: skipped }) : "");
    const ok = await confirmDlg({ title: settingsT("补齐缺失标签？"), message, okText: preview.unavailable > 0 ? settingsT("开始补齐并跳过 {count} 首", { count: skipped }) : settingsT("开始补齐"), danger: true });
    if (!ok) { settingsPaintMetadataOrganization(); return; }
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq || !settingsRequireAdmin()) return;
    await settingsEnsureIdle();
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq || !settingsRequireAdmin()) return;
    const result = await api("POST", "/settings/maintenance/metadata-organize", { confirm: "ORGANIZE", preview_token: preview.preview_token, skip_unavailable: preview.unavailable > 0 });
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (!Number.isFinite(result?.updated) || result.updated < 0 || !Number.isFinite(result?.skipped) || result.skipped < 0) throw new Error("服务端未返回补齐结果，请刷新状态核实后重试。");
    SETTINGS.metadataSeq++; SETTINGS.metadataPreview = null; settingsPaintMetadataOrganization();
    settingsToast(settingsT("已补齐 {count} 首；跳过 {skipped} 首不可用曲目；{kept} 个收藏专辑因目标不唯一而保留。", { count: settingsNumber(result.updated), skipped: settingsNumber(result.skipped), kept: settingsNumber(result.favorite_kept || 0) }), "ok");
    await refreshSettings();
  } catch (e) {
    if (!settingsHere() || epoch !== SETTINGS.epoch || seq !== SETTINGS.metadataSeq) return;
    if (e.code === "metadata_preview_mismatch" || e.code === "metadata_source_unavailable") settingsInvalidateMetadata();
    await settingsFailure(e, "settings-maintenance-error");
  } finally { SETTINGS.busy.delete("metadata-apply"); settingsApplyAccess(); }
}

async function settingsTextRepairPreview() {
  if (SETTINGS.busy.has("text-repair-preview") || !settingsRequireAdmin()) return;
  const note = $("#text-repair-note");
  if (note) note.innerHTML = settingsNote("正在预览…");
  SETTINGS.busy.add("text-repair-preview"); settingsApplyAccess();
  try {
    const p = await api("GET", "/settings/maintenance/text-preview");
    if (!note) return;
    if (!p || !p.count) { note.innerHTML = settingsNote("没有需要修复的乱码标签。"); return; }
    const samples = (p.samples || []).slice(0, 3).map(s => settingsT("{path} → {title}", { path: s.rel_path, title: s.new_title || s.new_artist || s.new_album })).join("；");
    note.innerHTML = settingsNote(settingsT("发现 {count} 首需要修复；示例：{samples}", { count: settingsNumber(p.count), samples }));
  } catch (e) {
    if (note) note.innerHTML = settingsNote(e.message, "err");
  } finally {
    SETTINGS.busy.delete("text-repair-preview"); settingsApplyAccess();
  }
}
// The repair writes rows and rebuilds the artist/track keys, so it follows the same contract as the
// other maintenance writes: preview first, then a REPAIR token, then an idle library. Older cached
// pages post without the token and get 400 text_repair_confirmation_required.
async function settingsTextRepairApply() {
  if (SETTINGS.busy.has("text-repair-apply") || !settingsRequireAdmin()) return;
  const note = $("#text-repair-note"), epoch = SETTINGS.epoch;
  SETTINGS.busy.add("text-repair-apply"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    const p = await api("GET", "/settings/maintenance/text-preview");
    if (!p || !Number.isFinite(p.count) || p.count < 0) { if (note) note.innerHTML = settingsNote("乱码预览结果无效，请重新预览。", "err"); return; }
    if (!p.count) { if (note) note.innerHTML = settingsNote("没有需要修复的乱码标签。"); return; }
    const ok = await confirmDlg({
      title: settingsT("修复乱码标签？"),
      message: settingsT("将按文件名与上级目录改写 {count} 首曲目的标题、艺术家与专辑，并重新合并这些曲目的专辑卡片。只改损坏字段，不读取音频文件，曲目 ID 不变。", { count: settingsNumber(p.count) }),
      okText: settingsT("开始修复"),
      danger: true
    });
    if (!ok) return;
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch || !settingsRequireAdmin()) return;
    await settingsEnsureIdle();
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch) return;
    const r = await api("POST", "/settings/maintenance/text-repair", { confirm: "REPAIR" });
    if (!Number.isFinite(r?.updated) || r.updated < 0) throw new Error("服务端未返回修复结果，请刷新状态核实后重试。");
    if (note) note.innerHTML = "";
    settingsToast(settingsT("已修复 {count} 首", { count: settingsNumber(r.updated) }), "ok");
    await refreshSettings();
  } catch (e) {
    await settingsFailure(e, "settings-maintenance-error", settingsT("标签修复失败，请刷新状态核实。"));
  } finally {
    SETTINGS.busy.delete("text-repair-apply"); settingsApplyAccess();
  }
}

// The catalog confirmation repeats the number the overview tile just showed, so the operator is not
// asked to trust a cleanup whose size is a surprise. Without stats the sentence simply omits it.
function settingsCatalogSizeNote() {
  const counts = SETTINGS.maintenance?.counts || SETTINGS.maintenance;
  const n = Number(counts?.tracks);
  return Number.isFinite(n) && n >= 0 ? settingsT("（当前 {count} 首）", { count: settingsNumber(n) }) : "";
}

async function settingsCleanup(kind) {
  if (!["orphan-covers", "catalog", "audit"].includes(kind) || !settingsRequireAdmin()) return;
  const task = "cleanup-" + kind;
  if (SETTINGS.busy.has(task)) return;
  let before = 0, date = "";
  if (kind === "audit") {
    date = $("#settings-audit-before")?.value || "";
    before = Math.floor(new Date(date + "T00:00:00").getTime() / 1000);
    const now = new Date(), today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() / 1000;
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !Number.isFinite(before) || before <= 0 || before >= today) { settingsError("settings-maintenance-error", "请选择早于今天的有效操作日志截止日期。"); return; }
  }
  const epoch = SETTINGS.epoch;
  SETTINGS.busy.add(task); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    // Orphan artwork is the one cleanup whose size nobody can read off the tile: the row count is
    // already on screen, but the bytes only make sense next to the files the DELETE unlinks.
    let orphan = null;
    if (kind === "orphan-covers") {
      orphan = await api("GET", "/settings/maintenance/orphan-covers-preview");
      if (!orphan || !Number.isFinite(orphan.rows) || orphan.rows < 0 || !Number.isFinite(orphan.bytes)) throw new Error("服务端未返回孤立封面预览，请刷新后重试。");
      if (orphan.rows === 0) { settingsToast(settingsT("没有孤立封面需要清理。"), "warn"); return; }
    }
    const messages = {
      "orphan-covers": [settingsT("清理孤立封面？"), settingsT("将删除 {rows} 条封面记录与对应图片文件（约 {size}）。原音频与仍被引用的封面不变。", { rows: settingsNumber(orphan.rows), size: settingsMegabytes(orphan.bytes) })],
      catalog: [settingsT("清空全部曲目索引？"), settingsT("将删除所有音乐源的曲目索引{count}。原音频、播放历史与播放列表保留；重新扫描之前，列表中的曲目显示缺失。", { count: settingsCatalogSizeNote() })],
      audit: [settingsT("清理操作日志？"), settingsT("将删除 {date} 00:00（浏览器本地时区）之前的数据库操作日志，无法撤销。不清理进程文件日志。", { date })]
    };
    if (!await confirmDlg({ title: messages[kind][0], message: messages[kind][1], okText: settingsT("确认清理"), danger: true })) return;
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch || !settingsRequireAdmin()) return;
    // Both library-wide cleanups are refused while a node plays; the server checks again.
    if (kind === "catalog" || kind === "orphan-covers") await settingsEnsureIdle();
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch || !settingsRequireAdmin()) return;
    const result = await api("POST", "/settings/cleanup", { kind, before, confirm: "CLEAN" });
    if (result?.kind !== kind || typeof result.deleted !== "number" || result.deleted < 0) throw new Error("服务端未返回清理结果，请刷新状态核实后重试。");
    settingsToast(settingsT("清理已完成：删除 {count} 条记录", { count: settingsNumber(result.deleted) }), "ok"); await refreshSettings();
  } catch (e) { await settingsFailure(e, "settings-maintenance-error"); }
  finally { SETTINGS.busy.delete(task); settingsApplyAccess(); }
}

// The play-history clear is the one maintenance verb that never deletes: it
// hides every row so the taste statistics and listen durations survive, which is
// exactly the promise printed on the card. Admin-gated and re-checked after the
// confirmation, like every other write in this section.
async function settingsHistoryClear() {
  if (SETTINGS.busy.has("history-clear") || !settingsRequireAdmin()) return;
  const epoch = SETTINGS.epoch;
  SETTINGS.busy.add("history-clear"); settingsApplyAccess(); settingsError("settings-maintenance-error", "");
  try {
    if (!await confirmDlg({ title: settingsT("清空播放记录？"), message: settingsT("将把全部播放记录从首页与各列表的展示中隐藏；口味统计与听歌时长照常累计，新的播放还会继续记录。"), okText: settingsT("确认清空"), danger: true })) return;
    if (!settingsHere("maintenance") || epoch !== SETTINGS.epoch || !settingsRequireAdmin()) return;
    const r = await api("DELETE", "/history");
    if (!r || r.ok !== true || typeof r.hidden !== "number") throw new Error(settingsT("服务端未返回清空结果，请刷新后核实。"));
    settingsToast(settingsT("已隐藏 {count} 条播放记录", { count: settingsNumber(r.hidden) }), "ok");
  } catch (e) { await settingsFailure(e, "settings-maintenance-error"); }
  finally { SETTINGS.busy.delete("history-clear"); settingsApplyAccess(); }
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
    if (id === "profile") {
      old.replaceChildren(...fresh.childNodes);
      if (typeof experienceApplyAccess === "function") experienceApplyAccess();
    } else if (id === "authorization") {
      // 保留许可证与验签公钥卡片节点，等待中的响应仍能画到当前页面上。
      const grid = old.children[1], freshGrid = fresh.children[1];
      if (grid && freshGrid) freshGrid.replaceWith(grid);
      old.replaceChildren(...Array.from(fresh.children));
      if (settingsAdmin()) { paintLicense(); paintKeys(); } else settingsPaintKeysLocked();
    } else if (id === "maintenance") {
      old.replaceChildren(...fresh.childNodes);
      settingsPaintMaintenance(); settingsPaintMetadataOrganization(); settingsSyncCoverFillPoll();
    } else if (id === "folders") {
      const editor = $("#settings-folder-editor [data-settings-form='settings-mount-save']")?.dataset.id;
      const countNote = $("#settings-count-note");
      old.replaceChildren(...fresh.childNodes);
      settingsPaintSources();
      if (editor) settingsEditMount(editor, true);
      if (countNote) $("#settings-count-note")?.replaceWith(countNote);
    } else if (id === "about") {
      const update = $("#upd-body");
      old.replaceChildren(...fresh.childNodes);
      if (update) {
        $("#upd-body")?.replaceWith(update);
        update.setAttribute("aria-label", settingsT("服务端自升级"));
      }
      // 重绘只换文案：接入地址卡用缓存状态重画，不重新发请求。
      if ($("#connect-card")) settingsPaintConnect();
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
  "settings-mcp-copy": () => settingsMcpCopy(),
  "settings-mcp-copy-http": () => settingsMcpCopy("http"),
  "settings-mcp-token-new": () => settingsMcpTokenCreate("read"),
  "settings-mcp-token-new-ctrl": () => settingsMcpTokenCreate("control"),
  "settings-mcp-token-del": ds => settingsMcpTokenDelete(ds.id),
  "settings-mcp-secret-copy": () => settingsMcpSecretCopy(),
  "settings-auth-submit": () => settingsAuthenticate(),
  "settings-logout": () => settingsLogout(),
  "settings-local-add": () => settingsLocalAdd(),
  "settings-roots-save": () => settingsSaveAllowedRoots(),
  "settings-nas-add": () => { if (settingsRequireAdmin()) openMountAdd(); },
  "settings-webdav-add": () => settingsDavOpen(),
  "settings-dav-test": () => settingsDavTest(),
  "settings-dav-next": () => settingsDavStep(SETTINGS_DAV.step + 1),
  "settings-dav-prev": () => settingsDavStep(SETTINGS_DAV.step - 1),
  "settings-dav-up": () => settingsDavBrowse(SETTINGS_DAV.parent),
  "settings-dav-refresh": () => settingsDavBrowse(SETTINGS_DAV.dir),
  "settings-dav-enter": ds => settingsDavBrowse(ds.path),
  "settings-dav-pick": ds => settingsDavPick(ds.path),
  "settings-dav-save": () => settingsDavSave(),
  "settings-dav-cancel": () => closeModal(),
  "settings-baidu-add": () => settingsBaiduOpen(),
  "settings-baidu-auth": () => settingsBaiduAuth(),
  "settings-baidu-next": () => settingsBaiduStep(SETTINGS_BAUDU.step + 1),
  "settings-baidu-prev": () => settingsBaiduStep(SETTINGS_BAUDU.step - 1),
  "settings-baidu-up": () => settingsBaiduBrowse(SETTINGS_BAUDU.parent),
  "settings-baidu-refresh": () => settingsBaiduBrowse(SETTINGS_BAUDU.dir),
  "settings-baidu-enter": ds => settingsBaiduBrowse(ds.path),
  "settings-baidu-pick": ds => settingsBaiduPick(ds.path),
  "settings-baidu-save": () => settingsBaiduSave(),
  "settings-baidu-reauth-save": () => settingsBaiduReauthSave(),
  "settings-baidu-cancel": () => closeModal(),
  "settings-mount-action": ds => settingsMountAction(ds),
  "settings-mount-reauth": ds => settingsBaiduOpenReauth(ds.id),
  "settings-volume-mount": ds => settingsVolumeAction(ds.id, "mount", "U 盘已挂载并添加为音乐源，正在扫描。"),
  "settings-volume-ignore": ds => settingsVolumeAction(ds.id, "ignore", "已忽略该 U 盘，再次插入不会提示。"),
  "settings-volume-unignore": ds => settingsVolumeAction(ds.id, "unignore", "已恢复该 U 盘的确认提示。"),
  "settings-volume-toggle-ignored": () => { SETTINGS.ignoredOpen = !SETTINGS.ignoredOpen; settingsPaintDiscoveries(); },
  "settings-mount-test": ds => settingsMountTest(ds.id),
  "settings-mount-edit": ds => settingsEditMount(ds.id),
  "settings-mount-edit-cancel": () => settingsCloseEditor(),
  "settings-mount-save": ds => settingsSaveMount(ds.id),
  "settings-mount-scan-save": ds => settingsSaveMountScan(ds.id),
  "settings-dup-read": () => settingsDupRead(),
  "settings-dup-exclude": () => settingsDupExclude(),
  "settings-dup-dismiss": () => settingsDupDismiss(false),
  "settings-dup-restore": () => settingsDupDismiss(true),
  "settings-dup-all": () => settingsDupPickAll(true),
  "settings-dup-none": () => settingsDupPickAll(false),
  "settings-dup-group": ds => settingsDupGroupToggle(ds.id),
  "settings-dup-gexclude": ds => settingsDupExclude(settingsDupGroupRedundant(ds.id)),
  "settings-dup-gdismiss": ds => settingsDupDismiss(false, settingsDupGroupRedundant(ds.id)),
  "settings-dup-tab": ds => { SETTINGS.dupTab = ds.zone === "done" ? "done" : "pending"; settingsPaintDupDirs(); },
  "settings-dup-page": ds => {
    const key = ds.zone === "done" ? "dupPageDone" : "dupPagePending";
    SETTINGS[key] = Math.max(1, (Number(SETTINGS[key]) || 1) + (ds.dir === "next" ? 1 : -1));
    settingsPaintDupDirs();
  },
  "settings-dup-pageapply": () => settingsDupApplyPage(),
  "settings-dup-gundo": ds => {
    const entry = (SETTINGS.dupDone || [])[Number(ds.id)];
    if (entry && entry.dismissed.length) settingsDupDismiss(true, entry.dismissed);
  },
  "settings-backup": () => settingsBackup(),
  "settings-restore": () => settingsRestore(),
  "settings-cleanup": ds => settingsCleanup(ds.kind),
  "settings-history-clear": () => settingsHistoryClear(),
  "settings-cover-fill-run": () => settingsCoverFillRun(),
  "settings-cover-fill-reset": () => settingsCoverFillReset(),
  "settings-lyrics-clear": ds => settingsLyricsClear(ds.kind),
  "metadata-preview": () => settingsMetadataPreview(),
  "metadata-apply": () => settingsMetadataApply(),
  "text-repair-preview": () => settingsTextRepairPreview(),
  "text-repair-apply": () => settingsTextRepairApply(),
  "connect-copy": async ds => {
    const text = ds.kind || "";
    if (!text) return;
    settingsToast(await copyText(text) ? "已复制接入地址。" : "复制失败，请手动选中地址。", "ok");
  },
  "connect-refresh": () => settingsRefreshConnect(),
  "settings-access-set": ds => settingsAccessSet(ds.kind),
});
Object.assign(CHG, {
  "settings-restore-file": el => settingsRestoreFileChanged(el),
  "settings-mount-scan": el => settingsScanSync(el.dataset.id),
  "settings-dup-pick": el => settingsDupToggle(el.dataset.idx),
  "settings-dav-provider": el => settingsDavProvider(el.value),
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
