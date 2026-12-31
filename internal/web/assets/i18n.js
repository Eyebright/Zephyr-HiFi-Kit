"use strict";

const I18n = (() => {
  const locales = ["zh-CN", "zh-TW", "en"];
  const preferences = ["server", "browser", ...locales];
  const catalog = new Map();
  // 阶段 D2a (§6 单语 i18n ≤50KB): catalogue entries arrive in two shapes. The
  // transitional trilingual files register arrays [zh-CN, zh-TW, en]; the
  // per-language chunks /i18n/<locale>.js register locale maps. The boot script
  // in index.html loads exactly one chunk synchronously; switching into a locale
  // whose chunk is not on disk yet pulls it on demand (notify re-applies onload).
  const loadedLocales = new Set();
  const storageKey = "zephyr-ui-language";
  const validLocale = value => (locales.includes(value) ? value : "");
  let preference = "server", defaultLocale = "zh-CN";
  try {
    const saved = globalThis.localStorage?.getItem(storageKey);
    if (preferences.includes(saved)) preference = saved;
    const initial = validLocale(globalThis.__zephyrInitialLocale);
    const documentLocale = validLocale(globalThis.document?.documentElement?.lang);
    defaultLocale = initial || documentLocale || "zh-CN";
  } catch {}
  if (globalThis.document?.documentElement) globalThis.document.documentElement.lang = currentLocale();

  function browserLocale() {
    const languages = globalThis.navigator?.languages || [globalThis.navigator?.language];
    for (const language of languages) {
      const tag = String(language || "").toLowerCase();
      if (/^en(?:-|$)/.test(tag)) return "en";
      if (/^zh(?:-|$)/.test(tag)) return /(?:^|-)(?:hant|tw|hk|mo)(?:-|$)/.test(tag) ? "zh-TW" : "zh-CN";
    }
    return defaultLocale;
  }
  function currentLocale() {
    return preference === "server" ? defaultLocale : preference === "browser" ? browserLocale() : preference;
  }
  function register(namespace, entries) {
    for (const [key, messages] of Object.entries(entries)) {
      catalog.set(namespace + "." + key, messages);
    }
  }
  function registerLocale(locale, namespace, entries) {
    loadedLocales.add(locale);
    for (const [key, text] of Object.entries(entries)) {
      const full = namespace + "." + key;
      const current = catalog.get(full);
      // A trilingual array already covers every locale; never downgrade it.
      if (Array.isArray(current)) continue;
      catalog.set(full, { ...(current || {}), [locale]: text });
    }
  }
  function templateFor(key) {
    const messages = catalog.get(key);
    if (!messages) return key;
    if (Array.isArray(messages)) return messages[locales.indexOf(currentLocale())] || messages[0] || key;
    return messages[currentLocale()] || Object.values(messages)[0] || key;
  }
  function t(key, params = {}) {
    return templateFor(key).replace(/\{(\w+)\}/g, (token, name) => Object.prototype.hasOwnProperty.call(params, name) ? String(params[name] ?? "") : token);
  }
  function apply(root = globalThis.document) {
    const doc = globalThis.document;
    if (doc?.documentElement) doc.documentElement.lang = currentLocale();
    if (!root?.querySelectorAll) return;
    for (const el of root.querySelectorAll("[data-i18n]")) el.textContent = t(el.getAttribute("data-i18n"));
    for (const attr of ["title", "placeholder", "aria-label", "aria-description", "content"]) {
      for (const el of root.querySelectorAll("[data-i18n-" + attr + "]")) el.setAttribute(attr, t(el.getAttribute("data-i18n-" + attr)));
    }
  }
  function ensureLocale(locale) {
    // The boot chunk covers the first locale; anything else streams in on the
    // first real use. vm harnesses stub createElement with inert fakes, so probe
    // the whole injection path before claiming the locale as loaded.
    if (loadedLocales.has(locale)) return;
    const doc = globalThis.document;
    if (!doc?.createElement || !doc.head?.appendChild) return;
    const script = doc.createElement("script");
    if (!script || typeof script.addEventListener !== "function") return;
    loadedLocales.add(locale); // add first: duplicate calls must not double-inject
    script.src = "/i18n/" + locale + ".js";
    const previous = currentLocale();
    script.addEventListener("load", () => notify(previous));
    doc.head.appendChild(script);
  }
  function notify(previousLocale) {
    ensureLocale(currentLocale());
    apply();
    if (typeof globalThis.CustomEvent === "function") globalThis.document?.dispatchEvent?.(new CustomEvent("language-changed", {
      detail: { locale: currentLocale(), previousLocale, preference, defaultLocale }
    }));
  }
  function setPreference(value) {
    if (!preferences.includes(value)) throw new RangeError("Unsupported language preference");
    const previousLocale = currentLocale(), changed = preference !== value;
    preference = value;
    let saved = true;
    try {
      if (!globalThis.localStorage) saved = false;
      else globalThis.localStorage.setItem(storageKey, value);
    } catch { saved = false; }
    if (changed) notify(previousLocale);
    return saved;
  }
  function setDefault(value) {
    if (!locales.includes(value)) throw new RangeError("Unsupported default language");
    if (value === defaultLocale) return;
    const previousLocale = currentLocale();
    defaultLocale = value;
    notify(previousLocale);
  }
  const CJK = /[\u3400-\u9fff]/;
  const SIMPLIFIED = /[时这为说会对发实现见动务单选择电话开关线网体数据记录设项应该从与进还过将无个么吗让给获输错视频专备间两图导内补环门问题长条头显标签认证语读写听声乐书车东马鱼龙华国爱广学觉义礼万亿币银钱价买卖费资产业术农铁钢红绿蓝复种历压边变处传断队难点热启码软构层删闭仅临优状态总览确检测试验锁凭载远连续]/;
  const LETTER = /[A-Za-z\u00C0-\u024F]/;
  function safeDiagnostic(text) {
    const value = String(text ?? "");
    if (currentLocale() === "zh-CN" || !CJK.test(value)) return value;
    if (currentLocale() === "zh-TW") return SIMPLIFIED.test(value) ? "" : value;
    return LETTER.test(value) ? value : "";
  }
  function message(data, fallback = "") {
    const key = data?.message_code || (data?.code ? "errors." + data.code : "");
    const raw = typeof data?.error === "string" ? data.error : typeof data?.message === "string" ? data.message : fallback;
    const known = catalog.has(key), summary = known ? t(key, data.message_params || {}) : t("core.requestFailed");
    const generic = /(?:^errors\.(?:bad_request|internal_error|bad_gateway|service_unavailable|conflict|artifact_rejected|command_invalid|local_source_invalid|update_policy_invalid)$|_failed$)/.test(key);
    const diagnostic = safeDiagnostic(data?.detail || ((!known || generic) ? raw : ""));
    return diagnostic && diagnostic !== summary ? summary + "\n" + t("core.diagnostic", { detail: diagnostic }) : summary;
  }
  function detail(value, fallbackKey, params = {}) {
    if (value && typeof value === "object") {
      const key = value.detail_code || value.reason_code || value.message_code;
      if (catalog.has(key)) return t(key, value.detail_params || value.reason_params || value.message_params || {});
      value = value.detail || value.reason || value.message || "";
    }
    if (fallbackKey && catalog.has(fallbackKey)) {
      const summary = t(fallbackKey, params);
      return value ? summary + " · " + t("core.diagnostic", { detail: value }) : summary;
    }
    return String(value ?? "");
  }
  function date(value, options = { dateStyle: "medium", timeStyle: "medium" }) {
    const d = value instanceof Date ? value : new Date(value);
    return Number.isNaN(d.getTime()) ? "—" : new Intl.DateTimeFormat(currentLocale(), options).format(d);
  }
  register("core", {
    title: ["Zephyr HiFi Kit · 运维控制台", "Zephyr HiFi Kit · 管理控制台", "Zephyr HiFi Kit · Management Console"],
    description: ["Zephyr HiFi Kit（和风HiFi音乐播放套件）运维控制台 — 主页、音乐库、终端中心、设置与操作日志", "Zephyr HiFi Kit（和風HiFi音樂播放套件）管理控制台 — 首頁、音樂庫、終端中心、設定與操作記錄", "Zephyr HiFi Kit management console — Home, Library, Terminals, Settings and Activity"],
    brand: ["和风HiFi音乐播放套件", "和風HiFi音樂播放套件", "Your music, everywhere"],
    closeNavigation: ["关闭导航", "關閉導覽", "Close navigation"],
    navigation: ["主导航", "主導覽", "Main navigation"],
    openNavigation: ["打开主导航", "開啟主導覽", "Open navigation"],
    searchPlaceholder: ["全局搜索…（按 / 或 Ctrl+K）", "全域搜尋…（按 / 或 Ctrl+K）", "Global search… (press / or Ctrl+K)"],
    search: ["全局搜索", "全域搜尋", "Global search"],
    connection: ["服务器连接状态", "伺服器連線狀態", "Server connection"],
    contactMail: ["联系邮箱", "聯絡電郵", "Contact email"],
    settings: ["设置", "設置", "Settings"],
    alerts: ["消息中心", "訊息中心", "Messages"],
    operationLog: ["操作日志", "操作記錄", "Activity"],
    requestFailed: ["请求失败", "請求失敗", "Request failed"],
    diagnostic: ["原始诊断：{detail}", "原始診斷：{detail}", "Original diagnostic: {detail}"],
    mobilePlayNav: ["手机播放导航", "手機播放導覽", "Mobile playback navigation"],
    theme: ["外观主题", "外觀主題", "Appearance theme"],
    themeAuto: ["跟随系统", "跟隨系統", "Follow system"],
    themeLight: ["浅色主题", "淺色主題", "Light theme"],
    themeDark: ["深色主题", "深色主題", "Dark theme"]
  });
  return {
    register, registerLocale, t, apply, setPreference, setDefault, message, detail, date,
    localeReady: locale => loadedLocales.has(locale),
    get locale() { return currentLocale(); },
    get preference() { return preference; },
    get defaultLocale() { return defaultLocale; },
    has: key => catalog.has(key),
    number: (value, options) => new Intl.NumberFormat(currentLocale(), options).format(value),
    relative: (value, unit) => new Intl.RelativeTimeFormat(currentLocale(), { numeric: "auto" }).format(value, unit)
  };
})();

if (typeof document !== "undefined") {
  // Scripts sit at the end of <body>, so the marked markup is already parsed;
  // applying now avoids a first paint in the shell's static language.
  try { if (document.readyState !== "loading" || document.querySelector("[data-i18n], [data-i18n-title], [data-i18n-placeholder], [data-i18n-aria-label], [data-i18n-aria-description], [data-i18n-content]")) I18n.apply(); } catch {}
  document.addEventListener("DOMContentLoaded", () => I18n.apply());
  document.addEventListener("language-changed", () => {
    if (typeof appLanguageChanged === "function") appLanguageChanged();
    if (typeof experienceLanguageChanged === "function") experienceLanguageChanged();
  });
}
