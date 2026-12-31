"use strict";
/* 阶段 D2b-2 (方案 §6): admin kernel — the settings-surface primitives that boot
   legitimately needs: the copy translator, the session probe (tier owner), the auth
   form plumbing, and the shared stores. The settings console itself (settings.js)
   now ships in the lazy admin bundle and must never redeclare anything here. */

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
/* 阶段 D2b-2b (方案 §6): the admin remainder of the settings dictionary streams in
   with the lazy bundle as i18n-settings-admin.js. The merge is trilingual, so a
   later language switch needs no refetch; the reverse index is rebuilt lazily on
   the next translation call. Boot never sees these keys, and falls back to the
   raw source text exactly like an unmapped phrase already does. */
function settingsMergeAdminEntries(entries) {
  Object.assign(SETTINGS_I18N_ENTRIES, entries);
  settingsTranslationIndex = null;
  I18n.register("settings", Object.fromEntries(Object.entries(entries).map(([source, translations]) => [source, [source, ...translations]])));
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
  versions: null, versionsError: "",
  scrub: null, scrubError: "", scrubPicked: new Set(),
  dupReview: null, dupRows: [], dupPicked: new Set(), dupSeq: 0, dupGroups: [], dupDone: [], dupUndo: [], dupPageGids: [], dupPagePending: 1, dupPageDone: 1, dupTab: "pending",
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
function openSettings(section = "profile") {
  SETTINGS.section = SETTINGS_SECTIONS.some(x => x[0] === section) ? section : "profile";
  SETTINGS.pendingJump = SETTINGS.section;
  if (typeof experienceOpenSettings === "function") experienceOpenSettings();
  setView("settings");
  if (typeof renderSidebarNav === "function") renderSidebarNav();
  if (SETTINGS.section !== "profile") {
    const jump = () => { if (SETTINGS.pendingJump === section && typeof settingsAnchorsJump === "function") settingsAnchorsJump(section); };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(jump); else jump();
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
    // 阶段 C (方案 §4.3): the request layer's tier gate follows the probe — an
    // issued or verified admin session may reach adminScope endpoints, a bare
    // play grant must not even try; anything inconclusive stays "unknown",
    // which never blocks (the server's own gates decide).
    ApiCore.setTier(session.authenticated === true ? "admin" : session.play === true ? "play" : "unknown");
    if (wasAuthenticated !== settingsAdmin()) settingsInvalidateMetadata();
  } catch (e) {
    if (seq !== SETTINGS.sessionSeq) return;
    SETTINGS.session = null;
    ApiCore.setTier("unknown");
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
  if (typeof refreshSettings === "function") await refreshSettings();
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

/* Boot-rendered affordances must work before the console bundle lands: the onboarding
   welcome card carries 补充管理员姓名 (data-act="settings-open") and the session footer
   renders 锁定管理员, so these two ACT entries plus the settings-form submit router are
   kernel-owned. The console registers the rest of its ACT/CHG block when it loads. */
Object.assign(ACT, {
  "settings-open": ds => openSettings(ds.section || "profile"),
  "settings-logout": () => settingsLogout(),
});
document.addEventListener("submit", event => {
  const form = event.target.closest("[data-settings-form]");
  if (!form || !form.dataset.settingsForm.startsWith("settings-")) return;
  // Console-owned forms (mount editors, DAV wizards, dup picks) only exist once
  // settings.js is loaded; its own dispatcher routes those. This router stays quiet
  // unless the kernel already registers the action.
  const action = ACT[form.dataset.settingsForm];
  if (!action) return;
  event.preventDefault();
  Promise.resolve().then(() => action(form.dataset)).catch(e => settingsFailure(e, "settings-section-error"));
});
