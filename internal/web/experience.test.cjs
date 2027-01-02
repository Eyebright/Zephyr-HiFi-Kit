"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const deferred = () => { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; };

// Small DOM mock: no browser, real network, production service or credentials.
function harness(saved, { storage = new Map(), storageFailures = {} } = {}) {
  const elements = new Map(), listeners = new Map();
  const h = { calls: [], events: [], actions: [], mounts: [], nodes: [], license: { effective_seats: 3 }, mobile: false,
    storage, storageFailures, storageCalls: [], defaultLanguage: "zh-CN",
    profile: saved ? { ...saved } : { display_name: "", onboarding_step: 1, onboarding_complete: false, legacy: false },
    session: { configured: false, authenticated: false, secure_context: true, can_setup: true } };
  const localStorage = {};
  for (const method of ["getItem", "setItem", "removeItem"]) localStorage[method] = (key, value) => {
    h.storageCalls.push({ method, key, ...(method === "setItem" ? { value: String(value) } : {}) });
    if (h.storageFailures[method]) throw new Error("mock localStorage " + method + " unavailable");
    if (method === "getItem") return h.storage.get(key) ?? null;
    if (method === "setItem") h.storage.set(key, String(value));
    else if (method === "removeItem") h.storage.delete(key);
  };
  class Element {
    constructor(tag = "div", attrs = {}, parent = null) {
      this.tagName = tag; this.attrs = attrs; this.parent = parent; this.children = []; this.dataset = {}; this.value = attrs.value || "";
      this.disabled = "disabled" in attrs; this.hidden = "hidden" in attrs; this.inert = false; this.textContent = "";
      for (const [key, value] of Object.entries(attrs)) if (key.startsWith("data-")) this.dataset[key.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = value;
      const classes = new Set((attrs.class || "").split(" "));
      this.classList = { add: c => classes.add(c), remove: c => classes.delete(c), contains: c => classes.has(c), toggle(c, on) { on ??= !classes.has(c); if (on) classes.add(c); else classes.delete(c); } };
      if (attrs.id) elements.set("#" + attrs.id, this);
    }
    set innerHTML(html) {
      for (const child of this.children) if (child.attrs.id && elements.get("#" + child.attrs.id) === child) elements.delete("#" + child.attrs.id);
      this.children = []; this.html = html;
      for (const match of html.matchAll(/<([a-z][\w-]*)\b([^>]*)>/gi)) {
        const attrs = {};
        for (const attr of match[2].matchAll(/([\w-]+)(?:="([^"]*)"|='([^']*)')?/g)) attrs[attr[1]] = attr[2] ?? attr[3] ?? "";
        this.children.push(new Element(match[1], attrs, this));
      }
    }
    get innerHTML() { return this.html || ""; }
    setAttribute(k, v) { this.attrs[k] = String(v); }
    getAttribute(k) { return this.attrs[k] ?? null; }
    removeAttribute(k) { delete this.attrs[k]; }
    hasAttribute(k) { return k in this.attrs; }
    contains(el) { return el === this || el?.parent === this; }
    focus() { document.activeElement = this; }
    scrollIntoView() {}
    matches(s) {
      if (s === "[hidden]") return this.hidden;
      if (s.startsWith("#")) return this.attrs.id === s.slice(1);
      const attr = s.match(/^\[([^=\]]+)(?:=['"]?([^'"\]]+)['"]?)?\]$/);
      if (attr) return this.hasAttribute(attr[1]) && (!attr[2] || this.attrs[attr[1]] === attr[2]);
      if (s === "button:not(:disabled)") return this.tagName === "button" && !this.disabled;
      if (s === "a[href]") return this.tagName === "a" && this.hasAttribute("href");
      return s === this.tagName;
    }
    closest(s) { return s.split(/,\s*/).some(x => this.matches(x)) ? this : this.parent?.closest(s) || null; }
    querySelectorAll(s) { return this.children.filter(el => s.split(/,\s*/).some(x => el.matches(x))); }
    querySelector(s) { return this.querySelectorAll(s)[0] || null; }
  }
  const document = {
    hidden: false, activeElement: null,
    getElementById: id => elements.get("#" + id) || null,
    addEventListener(name, fn) { if (!listeners.has(name)) listeners.set(name, []); listeners.get(name).push(fn); },
    dispatchEvent(event) { h.events.push(event); (listeners.get(event.type) || []).forEach(fn => fn(event)); },
    querySelector(s) {
      if (elements.has(s)) return elements.get(s);
      const match = s.match(/^(#[\w-]+) (.+)$/); if (match) return elements.get(match[1])?.querySelector(match[2]) || null;
      return null;
    },
    querySelectorAll(s) { return [...new Set([...elements.values()].flatMap(el => [el, ...el.children]))].filter(el => s.split(/,\s*/).some(x => el.matches(x))); }
  };
  document.body = new Element("body");
  for (const id of ["nav", "sidebar", "mobile-nav-toggle", "mobile-nav-close", "nav-backdrop", "onboarding-root", "view", "modal-root", "drawer-root"]) new Element("div", { id });
  const header = new Element("header");
  header.innerHTML = fs.readFileSync(path.join(assets, "index.html"), "utf8").match(/<header class="topbar">([\s\S]*?)<\/header>/)[1];
  elements.get("#xp-settings-label").textContent = "设置";
  const main = new Element(); elements.set("#app > .main", main);
  const context = {
    console, URL, URLSearchParams, AbortController, document, localStorage,
    CustomEvent: class { constructor(type, opts) { this.type = type; this.detail = opts.detail; } },
    MutationObserver: class { observe() {} disconnect() {} },
    location: { origin: "http://localhost", protocol: "http:", host: "localhost" }, navigator: {},
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    matchMedia: () => ({ get matches() { return h.mobile; }, addEventListener(_, fn) { h.resize = fn; } }),
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body: body ? JSON.parse(JSON.stringify(body)) : undefined });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      if (method === "GET") {
        if (route === "/settings/profile") return { ...h.profile };
        if (route === "/settings/language") return { default_language: h.defaultLanguage };
        if (route === "/settings/session") return { ...h.session };
        if (route === "/mounts") return h.mounts;
        if (route === "/nodes") return h.nodes;
        if (route === "/license") return h.license;
        if (route.startsWith("/library/browse?")) return { items: [], total: 0 };
      }
      if (method === "POST" && route === "/settings/setup") {
        assert.ok(body.display_name); assert.ok(body.password.length >= 12);
        h.session.configured = h.session.authenticated = true;
        h.profile = { ...h.profile, display_name: body.display_name, onboarding_step: 2 };
        return { ...h.session };
      }
      if (method === "POST" && route === "/settings/login") { h.session.authenticated = true; return { ...h.session }; }
      if (method === "POST" && route === "/settings/logout") { h.session.authenticated = false; return {}; }
      if (method === "PATCH" && route === "/settings/language") { assert.ok(h.session.authenticated); h.defaultLanguage = body.default_language; return { default_language: h.defaultLanguage }; }
      if (method === "PATCH" && route === "/settings/profile") { assert.ok(h.session.authenticated); h.profile.display_name = body.display_name; return { ...h.profile }; }
      if (method === "PATCH" && route === "/settings/onboarding") { assert.ok(h.session.authenticated); h.profile.onboarding_step = body.step; h.profile.onboarding_complete = body.complete; return { ...h.profile }; }
      throw new Error("Unexpected mock route: " + method + " " + route);
    },
    __toast: (...args) => h.actions.push(["toast", ...args]),
    __view: view => {
      h.actions.push(["view", view]);
      vm.runInContext(`S.view=${JSON.stringify(view)}; renderSidebarNav();`, context);
      const html = view === "settings" ? vm.runInContext("shellSettings()", context) : "";
      elements.get("#view").innerHTML = html;
    },
    __wizard: () => h.actions.push(["wizard"])
  };
  context.window = context; vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "control-player.js", "settings-kernel.js", "i18n-settings-admin.js", "admin-views.js", "settings.js", "experience.js", "terminal-ops.js"]) vm.runInContext(assetSource(file), context, { filename: file }); // 阶段 D2c 子轮一：改走 assetSource——control-player.js 是岛源码，映射见 vm-assets.cjs
  // 阶段 D3：手机底栏的 controllerT/controllerNav 桥接随 controller.js 一起迁进
  // zephyr-controller-nav 岛，vm 里跑不了 Svelte 组件 —— 这里按岛发布的同一份契约打桩：
  // 侧栏设备组只用到 devices 这一条文案，字典随岛迁移后主干仍只按 typeof 探测取用。
  // 「主干见桥才渲染设备组」与「重绘经桥」两条守卫留在下面断言里，屏幕级行为由
  // e2e/nav.spec.js 钉。
  vm.runInContext('I18n.register("controller", { devices: ["播放设备", "播放裝置", "Devices"] }); globalThis.controllerT = key => I18n.t("controller." + key); globalThis.controllerNav = () => { globalThis.__controllerNavPaints = (globalThis.__controllerNavPaints || 0) + 1; };', context);
  vm.runInContext("req=(method, route, opts)=>__api(method, route, opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast; setView=__view; openWizard=__wizard; if(!NAV.some(n=>n.id==='settings')) NAV.push({id:'settings',name:'设置',icon:'settings'}); renderSidebarNav();", context);
  h.run = code => vm.runInContext(code, context); h.elements = elements; h.listeners = listeners; h.document = document;
  h.input = (id, value) => { const el = elements.get("#" + id) || new Element("input", { id }); el.value = value; return el; };
  h.admin = () => { h.session.configured = h.session.authenticated = true; };
  h.state = () => JSON.parse(h.run("JSON.stringify(XP.profile)"));
  return h;
}
const profile = step => ({ display_name: "测试管理员", onboarding_step: step, onboarding_complete: false, legacy: false });
const dismissedKey = "zephyr-onboarding-dismissed";
const onboarding = h => h.elements.get("#onboarding-root");
const onboardingButton = (h, action) => onboarding(h).children.find(el => el.dataset.act === action);
const writes = h => h.calls.filter(c => c.method !== "GET");
// 阶段 D2c：曲库屏幕壳住在 LibraryBrowser.svelte 里，假 DOM 跑不了编译后的 Svelte
// 组件。下面这份字符串是组件模板的等价物（.card.lb-browser 与三个区域 id 一字不
// 差），铺进宿主等价于 connectedCallback → mount()。屏幕级 DOM 契约（岛确实铺出这些
// 区域）由 e2e/library.spec.js 钉住，这里只让本文件的经典脚本断言继续跑得动。
const LIBRARY_ISLAND_SHELL = `<section class="card lb-browser"><div id="lb-header"></div><div id="lb-body"></div><div id="lb-pages"></div></section>`;
function mountLibraryIsland(h) {
  const host = h.elements.get("#lb-island");
  assert.ok(host, "shellLibraryBrowser() must hand back the zephyr-library-browser host");
  assert.equal(host.tagName, "zephyr-library-browser");
  host.innerHTML = LIBRARY_ISLAND_SHELL;
}
function assertDismissed(h) {
  assert.equal(h.run("XP.dismissed"), true);
  assert.equal(h.run("XP.active"), false);
  assert.equal(onboarding(h).hidden, true);
  assert.equal(onboarding(h).innerHTML, "");
}
function assertThreeSteps(html, done = false) {
  const progress = html.match(/<ol class="xp-progress"[^>]*>([\s\S]*?)<\/ol>/);
  assert.ok(progress, "three-step progress must remain visible");
  assert.equal((progress[1].match(/<li\b/g) || []).length, 3);
  for (const [i, label] of ["管理员与安全", "添加音乐源", "连接播放终端"].entries()) assert.ok(progress[1].includes(`<span>${i + 1}</span>${label}`));
  assert.doesNotMatch(html, /<span>4<\/span>|第\s*4\s*步|4\.\s*完成/);
  if (done) {
    assert.equal((progress[1].match(/class="done"/g) || []).length, 3);
    assert.doesNotMatch(progress[1], /aria-current="step"/);
  }
}

test("navigation and page headings use home and operation log labels without changing routes", () => {
  const h = harness();
  assert.equal(h.run("NAV.find(n => n.id === 'overview').name"), "主页");
  assert.equal(h.run("NAV.some(n => n.id === 'audit')"), false);
  assert.match(h.run("shellOverview()"), /id="ov-greeting">主页<\/h1>/);
  assert.match(h.run("shellAudit()"), /操作日志/);
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /听歌首页|审计/);
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /data-view="audit"/);
});

test("settings left the sidebar for a direct topbar entry and still renders every section on a single page", () => {
  const h = harness();
  assert.equal(h.run("SETTINGS_SECTIONS[0][0]"), "profile");
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /data-act="settings-open"/);
  const markup = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.match(markup, /<button type="button" class="xp-settings-btn" id="xp-settings" data-act="settings-open" data-section="profile" title="设置" data-i18n-title="core\.settings"/);
  assert.equal(h.elements.get("#xp-settings").tagName, "button", "the topbar settings entry is a plain button, not a dropdown");
  h.run("openSettings('folders')");
  const after = h.elements.get("#nav").innerHTML;
  assert.equal(h.run("S.view"), "settings");
  assert.doesNotMatch(after, /nav-item active" data-act="settings-open"/, "the sidebar never lights a settings entry");
  assert.doesNotMatch(after, /sidebar-settings/);
  const shell = h.run("shellSettings()");
  assert.match(shell, /settings-anchors/);
  for (const id of ["profile", "folders", "packages", "maintenance", "about"]) assert.ok(shell.includes("settings-block-" + id), id);
  assert.equal(h.run("SETTINGS_SECTIONS.at(-1)[0]"), "about");
  assert.doesNotMatch(shell, /settings-block-authorization/, "the merged licensing section leaves no anchor behind");
  assert.doesNotMatch(after, /data-section="(?:accounts|protocols)"|音乐服务账号|协议说明/);
  h.run("openSettings('about')");
  assert.equal(h.run("SETTINGS.section"), "about");
  assert.match(h.run("shellSettings()"), /Zephyr HiFi Kit/);
});

test("播放设备 is a pinned secondary menu where 设置 used to be and every other nav entry keeps its place", () => {
  const h = harness();
  const order = h.elements.get("#nav").children.filter(el => el.classList.contains("nav-item"))
    .map(el => `${el.dataset.act}:${el.dataset.view || el.dataset.tab || ""}`);
  assert.deepEqual(order, ["nav:overview", "xp-library-toggle:", "xp-lib-tab:favorites", "xp-playlists-toggle:", "xp-devices-toggle:"]);
  assert.equal(h.run("NAV.some(n => n.id === 'devices')"), false);
  const html = h.elements.get("#nav").innerHTML;
  assert.match(html, /class="nav-bottom"><div class="xp-settings-group"><button type="button" class="nav-item xp-settings-toggle" data-act="xp-devices-toggle" aria-expanded="true"/);
  assert.match(html, /id="sidebar-devices" class="xp-settings-children">[\s\S]*data-act="xp-devices-tab" data-tab="map"[\s\S]*data-act="xp-devices-tab" data-tab="list"/, "the group ships map and list and never renders empty");
  // 双线修复钉样式源：.nav-bottom 已画一条头线，被它包住的设备组必须就地撤掉自己的线与间距。
  const navCss = fs.readFileSync(path.join(assets, "experience.css"), "utf8");
  assert.match(navCss, /\.nav-bottom \.xp-settings-group \{ margin-top: 0; padding-top: 0; border-top: 0; \}/, "the pinned device group drops its own separator so the sidebar shows one line");
  // 阶段 D3：侧栏每次重绘都要经桥把手机底栏一起刷一遍（岛挂在 nav 里，主干不感知它）。
  assert.ok(h.run("__controllerNavPaints") > 0, "renderSidebarNav repaints the phone nav through the bridge");
  assert.doesNotMatch(html, /settings-open/);
  h.mobile = true; h.run("experienceInit(); toggleExperienceNav(true)");
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /data-act="settings-open"/, "the mobile drawer keeps no dead settings entry");
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /data-act="xp-devices-tab" data-tab="packages"/, "the drawer mirrors the group: 软件包与源 is a settings section now");
  h.run("ACT.nav({ view: 'devices' })");
  assert.equal(h.run("S.view"), "devices");
  assert.match(h.elements.get("#nav").innerHTML, /class="nav-item xp-settings-toggle active" data-act="xp-devices-toggle"/);
  assert.match(h.elements.get("#nav").innerHTML, /data-act="xp-devices-tab" data-tab="map"[^>]*aria-current="page"/);
});

test("the devices sub-entries route between the map and the list, with no package tab", () => {
  const h = harness();
  h.run("ACT.nav({ view: 'devices' })");
  const nav = h.elements.get("#nav").innerHTML;
  assert.doesNotMatch(nav, /data-act="xp-devices-tab" data-tab="packages"/, "软件包与源 moved into settings");
  h.run("tpSetMode = mode => { TOPO = { mode }; }");
  // 阶段 D2b: sub-tab routing only runs live once the lazy terminal bundle is up;
  // the TOPO stub above is what the real topology.js would have installed.
  h.run("terminalBundleReady = () => true;");
  h.run("ACT['xp-devices-tab']({ tab: 'list' })");
  assert.equal(h.run("S.view"), "devices");
  assert.equal(h.run("devicesSubTab()"), "list");
  assert.match(h.elements.get("#nav").innerHTML, /data-act="xp-devices-tab" data-tab="list"[^>]*aria-current="page"/);
  h.run("ACT['xp-devices-tab']({ tab: 'map' })");
  assert.equal(h.run("devicesSubTab()"), "map");
  assert.match(h.elements.get("#nav").innerHTML, /data-act="xp-devices-tab" data-tab="map"[^>]*aria-current="page"/);
});

test("collapsing the devices group hides its sub-entries and opening it navigates to the map", () => {
  const h = harness();
  assert.equal(h.run("XP.devicesOpen"), true, "the group follows the sidebar convention: open by default, remembered only for the session");
  h.run("ACT['xp-devices-toggle']()");
  assert.match(h.elements.get("#nav").innerHTML, /id="sidebar-devices" class="xp-settings-children" hidden/);
  assert.equal(h.run("XP.devicesOpen"), false);
  h.run("ACT['xp-devices-toggle']()");
  assert.equal(h.run("S.view"), "devices", "expanding the group from elsewhere lands on the topology");
  assert.doesNotMatch(h.elements.get("#nav").innerHTML, /id="sidebar-devices" class="xp-settings-children" hidden/);
});

test("mobile drawer toggles aria, inert state, overlay and Escape without changing ordinary nav", () => {
  const h = harness(); h.mobile = true; h.run("experienceInit(); toggleExperienceNav(true)");
  assert.equal(h.elements.get("#mobile-nav-toggle").attrs["aria-expanded"], "true");
  assert.equal(h.elements.get("#nav-backdrop").hidden, false);
  assert.equal(h.elements.get("#app > .main").inert, true);
  let prevented = 0; const event = { key: "Escape", preventDefault() { prevented++; }, stopImmediatePropagation() {} };
  h.listeners.get("keydown").at(-1)(event);
  assert.equal(prevented, 1); assert.equal(h.run("XP.mobileOpen"), false);
  assert.equal(h.elements.get("#mobile-nav-toggle").attrs["aria-expanded"], "false");
  assert.equal(h.elements.get("#sidebar").inert, true);
  h.mobile = false; h.resize(); assert.equal(h.elements.get("#sidebar").inert, false);
  assert.match(h.elements.get("#nav").innerHTML, /data-act="nav"/);
});

test("initial setup validates name, minimum password and confirmation; persists step 2", async () => {
  const h = harness(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  for (const values of [["", "test-password-only", "test-password-only"], ["测试", "short", "short"], ["测试", "test-password-only", "different"]]) {
    h.input("onboarding-name", values[0]); h.input("onboarding-password", values[1]); h.input("onboarding-password-confirm", values[2]);
    assert.equal(await h.run("ACT['xp-auth']()"), false);
  }
  assert.ok(h.calls.every(c => c.method === "GET"));
  h.input("onboarding-name", "测试管理员"); h.input("onboarding-password", "test-password-only"); h.input("onboarding-password-confirm", "test-password-only");
  assert.equal(await h.run("ACT['xp-auth']()"), true);
  assert.equal(h.state().onboarding_step, 2); assert.equal(h.run("S.view"), "settings"); assert.equal(h.run("SETTINGS.section"), "folders");
  assert.equal(h.run("XP.profile.display_name"), "测试管理员");
  const request = h.calls.find(c => c.route === "/settings/setup");
  assert.deepEqual(request.body, { display_name: "测试管理员", password: "test-password-only" });
  assert.equal(h.run("SETTINGS.authBusy"), false);
});

test("settings auth also includes setup name/confirmation but legacy login only sends password", async () => {
  const h = harness(); h.run("openSettings('profile')"); await h.run("settingsRefreshSession()");
  assert.match(h.elements.get("#settings-admin").innerHTML, /settings-name/);
  assert.match(h.elements.get("#settings-admin").innerHTML, /settings-password-confirm/);
  h.session.configured = true; h.profile = { ...profile(3), legacy: true, onboarding_complete: true };
  await h.run("settingsRefreshSession()");
  assert.doesNotMatch(h.elements.get("#settings-admin").innerHTML, /settings-name|settings-password-confirm/);
  h.input("settings-password", "test-password-only"); await h.run("settingsAuthenticate()");
  assert.deepEqual(h.calls.find(c => c.route === "/settings/login").body, { password: "test-password-only" });
  assert.ok(!h.calls.some(c => c.route === "/settings/setup"));
});

test("the lock entry rides in the profile card once the administrator is unlocked", () => {
  const h = harness(); h.run("openSettings('profile')");
  const locked = h.run("experienceProfileContent()");
  assert.match(locked, /id="settings-session-footer"/, "the footer slot is always part of the name card");
  assert.doesNotMatch(locked, /data-act="settings-logout"/, "a locked visit has nothing to lock and keeps the form in the admin card");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  const unlocked = h.run("experienceProfileContent()");
  assert.match(unlocked, /data-act="settings-logout"/);
  assert.match(unlocked, /会话已认证/);
  assert.match(unlocked, /HIFIHUB_LAN_ADMIN=0/, "the auto-unlock explanation follows the button");
  // S5: that explanation now rides a details fold behind a one-line summary.
  assert.match(unlocked, /<details class="settings-advanced settings-session-note">/, "the long note is collapsible");
  assert.match(h.run("shellSettings()"), /<section id="settings-admin"/, "the admin card stays in the skeleton so a lock can bring it back");
});

test("insecure HTTP and an unusable credential store never submit credentials", async () => {
  // can_setup is a storage verdict, not an address verdict: cleartext has no secure
  // context, and an unreadable credential store closes the entry until the server is fixed.
  for (const session of [{ secure_context: false, can_setup: false }, { secure_context: true, can_setup: false }]) {
    const h = harness(); Object.assign(h.session, session); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
    assert.doesNotMatch(h.elements.get("#onboarding-root").innerHTML, /id="onboarding-password"/);
    h.input("onboarding-name", "测试"); h.input("onboarding-password", "test-password-only"); h.input("onboarding-password-confirm", "test-password-only");
    assert.equal(await h.run("ACT['xp-auth']()"), false);
    assert.ok(h.calls.every(c => c.method === "GET"));
  }
});

test("a remote browser sees and submits the first-setup form", async () => {
  const h = harness(); Object.assign(h.session, { secure_context: true, can_setup: true, local: false });
  await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  const root = h.elements.get("#onboarding-root").innerHTML;
  assert.match(root, /id="onboarding-password"/, "being remote no longer hides the create-admin form");
  assert.doesNotMatch(root, /服务端本机|无法创建管理员/);
  h.input("onboarding-name", "客厅"); h.input("onboarding-password", "test-password-only"); h.input("onboarding-password-confirm", "test-password-only");
  assert.equal(await h.run("ACT['xp-auth']()"), true);
  const setup = h.calls.find(c => c.route === "/settings/setup");
  assert.equal(setup.method, "POST");
  assert.deepEqual(setup.body, { display_name: "客厅", password: "test-password-only" });
  const card = harness(); Object.assign(card.session, { secure_context: true, can_setup: true, local: false });
  card.run("openSettings('profile')"); await card.run("settingsRefreshSession()");
  assert.match(card.elements.get("#settings-admin").innerHTML, /id="settings-password"/);
  assert.doesNotMatch(card.elements.get("#settings-admin").innerHTML, /服务端本机|无法创建管理员/);
});

test("a device that cannot authenticate never sees the configuration wizard", async () => {
  // No TLS means the console never offers to submit admin credentials; a phone behind a
  // play grant, or a bare LAN browser, must get the console or the pairing gate and
  // never a dead "欢迎使用" form.
  for (const [label, patch, visible] of [
    ["paired phone", { secure_context: false, local: false, play: true }, false],
    ["unpaired LAN browser", { secure_context: false, local: false, play: false }, false],
    ["server host", { secure_context: true }, true]
  ]) {
    const h = harness(profile(2)); Object.assign(h.session, { configured: true }, patch);
    await h.run("bootstrapExperience()");
    const root = h.elements.get("#onboarding-root");
    assert.equal(root.hidden, !visible, label);
    assert.equal(root.innerHTML === "", !visible, label);
    assert.equal(h.calls.some(c => c.route === "/settings/profile"), visible, label);
    if (visible) assert.match(root.innerHTML, /继续配置/);
  }
  const host = harness(profile(2)); host.admin(); await host.run("bootstrapExperience()");
  assert.equal(host.elements.get("#onboarding-root").hidden, false, "the administrator keeps the wizard");
});

test("refresh offers resume to saved step and step 2 embeds actual folders shell and actions", async () => {
  const h = harness(profile(2)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("SETTINGS.section"), "folders");
  const html = h.elements.get("#view").innerHTML;
  assert.match(html, /settings-local-add/); assert.match(html, /settings-nas-add/); assert.match(html, /settings-sources/);
  assert.equal(await h.run("experiencePersistStep(3)"), true);
  assert.equal(h.profile.onboarding_step, 3); assert.equal(h.run("S.view"), "devices");
  const restored = harness(h.profile); restored.admin(); await restored.run("bootstrapExperience()");
  assert.equal(restored.run("XP.stage"), "welcome");
  assert.match(restored.elements.get("#onboarding-root").innerHTML, /继续配置/);
  assert.ok(!restored.actions.some(a => a[0] === "view"));
  await restored.run("ACT['xp-resume']()");
  assert.equal(restored.run("S.view"), "devices");
  restored.run("ACT['xp-add-node']()"); assert.ok(restored.actions.some(a => a[0] === "wizard"));
  assert.ok(!restored.calls.some(c => c.method !== "GET"));
  restored.run("ACT['xp-authorization']()"); assert.equal(restored.run("SETTINGS.section"), "about", "the retired section entry now lands inside 关于我们");
  await restored.run("ACT['xp-resume']()"); assert.equal(restored.run("S.view"), "devices");
});

test("configured incomplete instance logs in and resumes without forced password setup", async () => {
  const h = harness(profile(3)); h.session.configured = true; await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("experienceStep()"), 1);
  assert.match(h.elements.get("#onboarding-root").innerHTML, /已有管理员密码/);
  h.input("onboarding-password", "test-password-only"); await h.run("ACT['xp-auth']()");
  assert.equal(h.run("experienceStep()"), 3); assert.equal(h.run("S.view"), "devices");
  assert.ok(!h.calls.some(c => c.route === "/settings/setup"));
});

test("legacy complete instance prompts for name but never forces setup or onboarding", async () => {
  const h = harness({ ...profile(3), display_name: "", legacy: true, onboarding_complete: true }); h.session.configured = true;
  await h.run("bootstrapExperience()");
  assert.match(h.elements.get("#onboarding-root").innerHTML, /补充一个称呼/);
  assert.equal(h.run("XP.active"), false);
  assert.ok(!h.actions.some(a => a[0] === "view"));
  assert.ok(h.calls.every(c => c.method === "GET"));
});

test("the topbar settings button opens the settings page while locked, with the profile flow inside", async () => {
  for (const display_name of ["", "   ", "测试称呼"]) {
    const h = harness({ ...profile(1), display_name });
    assert.equal(h.elements.get("#xp-settings-label").textContent, "设置", "the entry reads 设置 instead of showing an account name");
    await h.run("bootstrapExperience()");
    assert.equal(h.run("XP.profile.display_name"), display_name);
    assert.equal(h.run("settingsAdmin()"), false);
    h.run("ACT['settings-open']({section:'profile'})");
    assert.equal(h.run("S.view"), "settings");
    assert.equal(h.run("SETTINGS.section"), "profile");
    assert.equal(h.run("XP.settingsOpen"), true);
    assert.equal(h.elements.get("#xp-settings").attrs["data-section"], "profile", "the button lands on the profile section where unlock and 称呼 live");
  }
});

test("profile refresh updates the stored name without duplicating unchanged profile events", async () => {
  const h = harness(profile(3)); await h.run("bootstrapExperience()");
  h.profile.display_name = "刷新称呼";
  await h.run("refreshExperienceProfile()");
  assert.equal(h.run("XP.profile.display_name"), "刷新称呼");
  assert.equal(h.events.filter(e => e.type === "profile-updated").at(-1).detail.display_name, "刷新称呼");
  const count = h.events.filter(e => e.type === "profile-updated").length;
  await h.run("refreshExperienceProfile()");
  assert.equal(h.events.filter(e => e.type === "profile-updated").length, count);
});

test("failed or unconfirmed name saves leave the stored name unchanged", async () => {
  for (const failure of ["write", "read", "unconfirmed"]) {
    const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
    h.input("settings-display-name", "未确认称呼");
    h.override = (method, route) => {
      if (route !== "/settings/profile") return;
      if ((failure === "write" && method === "PATCH") || (failure === "read" && method === "GET")) throw new Error("test failure");
      if (failure === "unconfirmed" && method === "GET") return profile(3);
    };
    assert.equal(await h.run("experienceSaveName('settings-display-name')"), false);
    assert.equal(h.run("XP.profile.display_name"), "测试管理员");
  }
});

test("a late profile refresh cannot overwrite the newly saved name", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  const pending = deferred();
  h.override = (method, route) => method === "GET" && route === "/settings/profile" ? pending.promise : undefined;
  const refresh = h.run("refreshExperienceProfile()");
  h.override = null; h.input("settings-display-name", "新称呼");
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), true);
  pending.resolve(profile(3)); await refresh;
  assert.equal(h.run("XP.profile.display_name"), "新称呼");
});

test("name save is authenticated, emits profile-updated and preserves progress", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  h.input("settings-display-name", " 新称呼 ");
  assert.equal(h.run("XP.profile.display_name"), "测试管理员");
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), true);
  assert.equal(h.run("XP.profile.display_name"), "新称呼");
  assert.equal(h.state().display_name, "新称呼"); assert.equal(h.state().onboarding_step, 3);
  assert.equal(h.events.filter(e => e.type === "profile-updated").at(-1).detail.display_name, "新称呼");
  h.input("settings-display-name", " "); assert.equal(await h.run("experienceSaveName('settings-display-name')"), false);
  await h.run("settingsLogout()"); h.input("settings-display-name", "拒绝保存");
  const count = h.calls.filter(c => c.method === "PATCH").length;
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), false);
  await h.run("experiencePersistStep(4)");
  assert.equal(h.calls.filter(c => c.method === "PATCH").length, count);
});

test("progress write failure and unconfirmed response cannot skip or complete", async () => {
  const h = harness(profile(2)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  h.override = (method, route) => { if (method === "PATCH" && route === "/settings/onboarding") throw new Error("test write failed"); };
  assert.equal(await h.run("experiencePersistStep(3)"), false);
  assert.equal(h.state().onboarding_step, 2); assert.equal(h.run("XP.busy"), null);
  h.override = (method, route) => method === "PATCH" && route === "/settings/onboarding" ? {} : undefined;
  assert.equal(await h.run("experiencePersistStep(3)"), false);
  assert.equal(h.state().onboarding_step, 2);
  assert.equal(await h.run("experiencePersistStep(3, true)"), false);
  assert.equal(h.state().onboarding_complete, false);
});

test("all created-admin progress changes require auth and nonempty name", async () => {
  const h = harness(profile(2)); h.session.configured = true; await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(await h.run("experiencePersistStep(3)"), false);
  h.admin(); await h.run("settingsRefreshSession()"); h.run("XP.profile.display_name=' '");
  assert.equal(await h.run("experiencePersistStep(3)"), false);
  assert.ok(h.calls.every(c => c.method === "GET"));
});

test("summary is real and non-blocking, and finish persists before home", async () => {
  const h = harness(profile(3)); h.admin(); h.mounts = [{ kind: "local", status: "mounted" }, { kind: "smb", status: "unmounted" }]; h.nodes = [{ status: "offline", authorized: false }];
  h.override = (_, route) => { if (route === "/nodes") throw new Error("test offline"); };
  await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("XP.summary"), null);
  const review = h.elements.get("#onboarding-root").children.find(el => el.dataset.act === "xp-review");
  assert.equal(review.disabled, false);
  h.override = null; await h.run("experienceRefreshSummary()");
  assert.match(h.run("experienceSummaryContent()"), /2 个 · 本地 1 \/ NAS 1/);
  assert.match(h.run("experienceSummaryContent()"), /1 台 · 在线 0 \/ 已授权 0/);
  assert.equal(h.run("ACT['xp-review']()"), true);
  assert.equal(await h.run("ACT['xp-finish']()"), true);
  assert.equal(h.profile.onboarding_complete, true); assert.equal(h.run("S.view"), "overview");
  assert.equal(h.elements.get("#onboarding-root").hidden, true);
});

test("finish completes at step 3 without waiting for a readable summary", async () => {
  const h = harness(profile(3)); h.admin();
  h.override = (_, route) => { if (route === "/nodes") throw new Error("test offline"); };
  await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("XP.summary"), null);
  assert.equal(h.run("ACT['xp-review']()"), true);
  assert.equal(h.elements.get("#onboarding-root").children.find(el => el.dataset.act === "xp-finish").disabled, false);
  assert.equal(await h.run("ACT['xp-finish']()"), true);
  assert.equal(h.profile.onboarding_step, 3); assert.equal(h.profile.onboarding_complete, true);
  assert.equal(h.run("S.view"), "overview");
});

test("the completion card hands the operator the connect-info block", async () => {
  const h = harness(profile(3)); h.admin();
  await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("ACT['xp-review']()"), true);
  const html = onboarding(h).innerHTML;
  assert.match(html, /怎么连接/);
  assert.match(html, /http:\/\/localhost/, "the address the operator is on is listed before any read");
  assert.match(html, /data-act="connect-refresh"/);
  assert.equal(h.calls.some(c => c.route === "/api/v1/settings/tls"), false, "rendering the card must not fetch");
});

test("logout invalidates in-flight progress without falsely completing or navigating", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  const pending = deferred(); h.override = (method, route) => method === "PATCH" && route === "/settings/onboarding" ? pending.promise : undefined;
  const work = h.run("experiencePersistStep(3)");
  assert.equal(h.run("!!XP.busy"), true);
  await h.run("settingsLogout()");
  pending.resolve({}); assert.equal(await work, false);
  assert.equal(h.state().onboarding_step, 3); assert.equal(h.run("experienceStep()"), 1); assert.equal(h.run("XP.busy"), null);
});

test("logout failure keeps local controls locked, never claims server logout", async () => {
  const h = harness(profile(2)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  h.override = (_, route) => { if (route === "/settings/logout") throw new Error("test disconnect"); };
  await h.run("settingsLogout()");
  assert.equal(h.run("settingsAdmin()"), false); assert.equal(h.run("SETTINGS.authBusy"), false);
  assert.match(h.run("SETTINGS.sessionError"), /无法确认服务端会话已退出/);
  assert.ok(!h.actions.some(a => a[1] === "管理员已锁定"));
});

test("late bootstrap and mutation responses do not steal a newer route", async () => {
  const h = harness(profile(2)); h.admin(); const pending = deferred();
  h.override = (_, route) => route === "/settings/profile" ? pending.promise : undefined;
  const boot = h.run("bootstrapExperience()"); h.run("setView('audit')"); pending.resolve(profile(2)); await boot;
  assert.equal(h.run("S.view"), "audit");
  h.override = null; await h.run("ACT['xp-resume']()");
  const save = deferred(); h.override = (method, route) => method === "PATCH" && route === "/settings/onboarding" ? save.promise : undefined;
  const work = h.run("experiencePersistStep(3)"); h.run("setView('library')"); h.profile.onboarding_step = 3; save.resolve({}); await work;
  assert.equal(h.run("S.view"), "library"); assert.equal(h.state().onboarding_step, 3);
});

test("concurrent next clicks serialize, disable controls and release after failure", async () => {
  const h = harness(profile(2)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); const pending = deferred();
  h.override = (method, route) => method === "PATCH" && route === "/settings/onboarding" ? pending.promise : undefined;
  const work = h.run("experiencePersistStep(3)");
  assert.equal(await h.run("experiencePersistStep(3)"), false);
  assert.equal(h.calls.filter(c => c.method === "PATCH").length, 1);
  const next = h.elements.get("#onboarding-root").children.find(el => el.dataset.act === "xp-step" && el.dataset.step === "3");
  assert.equal(next.disabled, true);
  pending.reject(new Error("test failure")); await work;
  assert.equal(h.run("XP.busy"), null); assert.equal(next.disabled, false);
});

test("bootstrap read failure exposes retry without creating an admin or completing", async () => {
  const h = harness(); h.override = (_, route) => { if (route === "/settings/profile") throw new Error("test unavailable"); };
  await h.run("bootstrapExperience()");
  assert.equal(h.run("XP.profile"), null); assert.equal(h.run("XP.loading"), false);
  assert.match(h.elements.get("#onboarding-root").innerHTML, /重新检查引导状态/);
  assert.ok(h.calls.every(c => c.method === "GET"));
});

test("collapsing playlists preserves typed onboarding fields and keyboard focus", async () => {
  const h = harness(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  const name = h.input("onboarding-name", "尚未提交的姓名");
  const toggle = h.elements.get("#nav").children.find(el => el.dataset.act === "xp-playlists-toggle");
  toggle.focus(); h.run("ACT['xp-playlists-toggle']()");
  assert.equal(h.elements.get("#onboarding-name"), name);
  assert.equal(name.value, "尚未提交的姓名");
  assert.equal(h.document.activeElement.dataset.act, "xp-playlists-toggle");
});

test("selecting the current ordinary mobile route still closes the drawer", () => {
  const h = harness(); h.mobile = true; h.run("experienceInit(); toggleExperienceNav(true)");
  const current = h.elements.get("#nav").children.find(el => el.dataset.act === "nav");
  h.listeners.get("click").at(-1)({ target: current });
  assert.equal(h.run("XP.mobileOpen"), false);
  assert.equal(h.elements.get("#app > .main").inert, false);
});

test("late pre-logout session response cannot unlock controls again", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  const pending = deferred();
  h.override = (_, route) => route === "/settings/session" ? pending.promise : undefined;
  const refresh = h.run("settingsRefreshSession()");
  h.override = null; await h.run("settingsLogout()");
  pending.resolve({ configured: true, authenticated: true, secure_context: true, can_setup: false }); await refresh;
  assert.equal(h.run("settingsAdmin()"), false); assert.equal(h.run("experienceStep()"), 1);
});

test("names follow the backend 40 Unicode character limit and render as escaped text", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  h.input("settings-display-name", "界".repeat(41));
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), false);
  h.input("settings-display-name", "invalid\u0000name");
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), false);
  const name = '<img src=x onerror="bad">';
  h.input("settings-display-name", name);
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), true);
  assert.doesNotMatch(h.run("experienceProfileContent()"), /<img/);
  assert.match(h.run("experienceProfileContent()"), /&lt;img/);
  assert.equal(h.run("XP.profile.display_name"), name);
  const longName = "𠮷".repeat(40);
  h.input("settings-display-name", longName);
  assert.equal(await h.run("experienceSaveName('settings-display-name')"), true);
  assert.equal(h.run("XP.profile.display_name"), longName);
});

test("invalid complete-at-step-two profile is rejected instead of hiding onboarding", async () => {
  const h = harness({ ...profile(2), onboarding_complete: true }); h.admin();
  await h.run("bootstrapExperience()");
  assert.equal(h.run("XP.profile"), null);
  assert.match(h.elements.get("#onboarding-root").innerHTML, /不一致/);
});

test("first bootstrap shows only welcome and starts the password form on explicit resume", async () => {
  const h = harness();
  assert.equal(h.run("XP.stage"), "welcome");
  await h.run("bootstrapExperience()");
  const html = onboarding(h).innerHTML;
  assert.equal(onboarding(h).hidden, false);
  assert.match(html, /欢迎使用 Zephyr HiFi Kit/);
  assert.match(html, /只需简单3步完成配置就可开始体验/);
  assert.match(html, /开始配置/);
  assert.match(html, /跳过，我自己配置/);
  assert.doesNotMatch(html, /<form\b|<input\b|xp-auth|xp-review|xp-finish|继续配置/);
  assertThreeSteps(html);
  assert.ok(!h.actions.some(a => a[0] === "view"));
  assert.deepEqual(h.calls.map(c => [c.method, c.route]).sort(), [["GET", "/settings/language"], ["GET", "/settings/profile"], ["GET", "/settings/session"]]);
  assert.deepEqual(h.storageCalls.filter(c => c.key === dismissedKey), [{ method: "getItem", key: dismissedKey }]);
  await h.run("ACT['xp-resume']()");
  assert.equal(h.run("XP.stage"), "steps");
  assert.equal(h.run("experienceStep()"), 1);
  assert.match(onboarding(h).innerHTML, /1\. 管理员与安全/);
  assert.match(onboarding(h).innerHTML, /data-experience-form="xp-auth"/);
  assert.ok(h.elements.has("#onboarding-name"));
  assert.ok(h.elements.has("#onboarding-password"));
  assert.ok(h.elements.has("#onboarding-password-confirm"));
  assert.equal(writes(h).length, 0);
});

test("saved progress remains on welcome without route or summary fetch until resume", async t => {
  for (const step of [2, 3]) await t.test(`saved step ${step}`, async () => {
    const h = harness(profile(step)); h.admin(); h.run("setView('audit')");
    h.actions.length = 0;
    await h.run("bootstrapExperience()");
    assert.equal(h.run("XP.stage"), "welcome");
    assert.equal(h.run("S.view"), "audit");
    assert.match(onboarding(h).innerHTML, new RegExp(`已保存到第 ${step} 步`));
    assert.match(onboarding(h).innerHTML, /继续配置不会清除已有设置/);
    assert.doesNotMatch(onboarding(h).innerHTML, /<form\b|<input\b|xp-review|xp-finish/);
    assert.ok(!h.calls.some(c => ["/mounts", "/nodes", "/license"].includes(c.route)));
    assert.ok(!h.actions.some(a => a[0] === "view"));
    await h.run("ACT['xp-resume']()");
    assert.equal(h.run("XP.stage"), "steps");
    assert.equal(h.run("experienceStep()"), step);
    assert.equal(h.run("S.view"), step === 3 ? "devices" : "settings");
    if (step === 2) assert.equal(h.run("SETTINGS.section"), "folders");
    assert.deepEqual(h.state(), profile(step));
    assert.equal(writes(h).length, 0);
  });
});

test("skip at welcome, every step and completion is local only, survives refresh and resumes progress", async t => {
  const cases = [
    { label: "fresh welcome", step: 1, stage: "welcome", authenticated: false },
    { label: "saved welcome", step: 3, stage: "welcome", authenticated: true },
    { label: "first setup", step: 1, stage: "steps", authenticated: false },
    { label: "locked saved progress", step: 3, stage: "steps", authenticated: false },
    { label: "identity", step: 1, stage: "steps", authenticated: true },
    { label: "sources", step: 2, stage: "steps", authenticated: true },
    { label: "terminals", step: 3, stage: "steps", authenticated: true },
    { label: "completion", step: 3, stage: "complete", authenticated: true }
  ];
  for (const { label, step, stage, authenticated } of cases) await t.test(label, async () => {
    const storage = new Map([["unrelated-preference", "preserve"]]);
    const h = harness(step === 1 && !authenticated ? undefined : profile(step), { storage });
    if (authenticated) h.admin(); else h.session.configured = step > 1;
    await h.run("bootstrapExperience()");
    if (stage !== "welcome") await h.run("ACT['xp-resume']()");
    if (stage === "complete") assert.equal(h.run("ACT['xp-review']()"), true);
    const saved = h.state(), server = { ...h.profile }, session = h.run("JSON.stringify(SETTINGS.session)");
    const serverSession = { ...h.session }, events = h.events.length, callCount = h.calls.length;
    const storageStart = h.storageCalls.length;
    assert.equal(onboardingButton(h, "xp-skip").disabled, false);
    assert.equal(h.run("ACT['xp-skip']()"), true);
    assertDismissed(h);
    assert.equal(h.run("S.view"), "overview");
    assert.equal(h.run("XP.stage"), "welcome");
    assert.deepEqual(h.state(), saved);
    assert.deepEqual(h.profile, server);
    assert.equal(h.run("JSON.stringify(SETTINGS.session)"), session);
    assert.deepEqual(h.session, serverSession);
    assert.equal(h.run("settingsAdmin()"), authenticated);
    assert.equal(h.calls.length, callCount, "skip must not send any server request");
    assert.equal(h.events.length, events, "skip must not announce a changed profile");
    assert.deepEqual(h.storageCalls.slice(storageStart), [{ method: "setItem", key: dismissedKey, value: "1" }]);
    assert.equal(storage.get("unrelated-preference"), "preserve");
    assert.equal(writes(h).length, 0);

    const restored = harness(h.profile, { storage }); Object.assign(restored.session, h.session);
    await restored.run("bootstrapExperience()");
    assertDismissed(restored);
    assert.deepEqual(restored.state(), saved);
    assert.ok(!restored.actions.some(a => a[0] === "view"));
    assert.deepEqual(restored.storageCalls.filter(c => c.key === dismissedKey), [{ method: "getItem", key: dismissedKey }]);
    restored.run("ACT['settings-open']({section:'profile'})");
    assert.match(restored.elements.get("#view").innerHTML, /继续使用引导/);
    await restored.run("ACT['xp-resume']()");
    assert.equal(restored.run("XP.dismissed"), false);
    assert.equal(restored.run("XP.active"), true);
    assert.equal(restored.run("XP.stage"), "steps");
    assert.equal(onboarding(restored).hidden, false);
    assert.equal(restored.run("experienceStep()"), authenticated ? step : 1);
    assert.deepEqual(restored.state(), saved);
    assert.equal(restored.run("settingsAdmin()"), authenticated);
    assert.equal(storage.has(dismissedKey), false);
    assert.equal(storage.get("unrelated-preference"), "preserve");
    // 同页另有只读偏好的卡片，这条要盯的是"续做把忽略标记清掉了"，按写序数不看读。
    assert.deepEqual(restored.storageCalls.filter(c => c.method !== "getItem").at(-1), { method: "removeItem", key: dismissedKey });
    assert.equal(writes(restored).length, 0);
  });
});

test("only the exact dismissed preference is recognized and init reads it once", async t => {
  for (const value of [null, "0", "true", "1"]) await t.test(String(value), async () => {
    const storage = new Map(value === null ? [] : [[dismissedKey, value]]);
    const h = harness(profile(2), { storage }); h.admin();
    await h.run("bootstrapExperience()"); await h.run("bootstrapExperience()"); h.run("experienceInit()");
    assert.equal(h.run("XP.dismissed"), value === "1");
    assert.equal(onboarding(h).hidden, value === "1");
    assert.equal(h.storageCalls.filter(c => c.method === "getItem" && c.key === dismissedKey).length, 1);
    assert.equal(writes(h).length, 0);
  });
});

test("manual settings setup or login after skip never reopens onboarding", async t => {
  for (const setup of [true, false]) await t.test(setup ? "setup" : "login", async () => {
    const h = harness(setup ? undefined : profile(3)); h.session.configured = !setup;
    await h.run("bootstrapExperience()");
    assert.equal(h.run("ACT['xp-skip']()"), true);
    h.run("ACT['settings-open']({section:'profile'})"); await h.run("settingsRefreshSession()");
    if (setup) { h.input("settings-name", "手动设置称呼"); h.input("settings-password-confirm", "test-password-only"); }
    h.input("settings-password", "test-password-only");
    const actionStart = h.actions.length;
    assert.equal(await h.run("settingsAuthenticate()"), true);
    assertDismissed(h);
    assert.equal(h.run("S.view"), "settings");
    assert.equal(h.run("SETTINGS.section"), "profile");
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "view"));
    assert.equal(h.state().onboarding_complete, false);
    assert.equal(h.state().onboarding_step, setup ? 2 : 3);
    assert.equal(h.storage.get(dismissedKey), "1");
    assert.deepEqual(writes(h).map(c => [c.method, c.route]), [["POST", setup ? "/settings/setup" : "/settings/login"]]);
    await h.run("ACT['xp-resume']()");
    assert.equal(h.run("experienceStep()"), setup ? 2 : 3);
    assert.equal(h.storage.has(dismissedKey), false);
  });
});

test("skip refuses while a progress write, authentication or bootstrap is busy", async t => {
  for (const operation of ["progress", "authentication", "bootstrap"]) await t.test(operation, async () => {
    const h = harness(profile(2));
    if (operation !== "authentication") h.admin(); else h.session.configured = true;
    await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
    const pending = deferred();
    const route = operation === "progress" ? "/settings/onboarding" : operation === "authentication" ? "/settings/login" : "/settings/profile";
    h.override = (_, requestRoute) => requestRoute === route ? pending.promise : undefined;
    if (operation === "authentication") h.input("onboarding-password", "test-password-only");
    const work = h.run(operation === "progress" ? "ACT['xp-step']({step:'3'})" : operation === "authentication" ? "ACT['xp-auth']()" : "bootstrapExperience()");
    assert.equal(h.run("!!XP.busy || SETTINGS.authBusy || XP.loading"), true);
    const saved = h.state(), session = h.run("JSON.stringify(SETTINGS.session)"), count = h.calls.length, storageCount = h.storageCalls.length, view = h.run("S.view");
    if (operation !== "bootstrap") assert.equal(onboardingButton(h, "xp-skip").disabled, true);
    assert.equal(h.run("ACT['xp-skip']()"), false);
    assert.deepEqual(h.state(), saved);
    assert.equal(h.run("JSON.stringify(SETTINGS.session)"), session);
    assert.equal(h.run("S.view"), view);
    assert.equal(h.run("XP.dismissed"), false);
    assert.equal(h.run("XP.active"), true);
    assert.equal(h.storageCalls.length, storageCount);
    assert.equal(h.calls.length, count);
    h.override = null; pending.reject(new Error("test pending operation failed")); await work;
    assert.equal(h.run("!!XP.busy || SETTINGS.authBusy || XP.loading"), false);
    assert.equal(h.run("ACT['xp-skip']()"), true);
    assertDismissed(h);
  });
});

test("late summary success, summary error and profile refresh cannot undo skip", async t => {
  for (const operation of ["summary-success", "summary-error", "profile"]) await t.test(operation, async () => {
    const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
    const pending = deferred();
    h.override = (_, route) => route === (operation === "profile" ? "/settings/profile" : "/nodes") ? pending.promise : undefined;
    const work = h.run(operation === "profile" ? "refreshExperienceProfile()" : "ACT['xp-summary-refresh']()");
    assert.equal(h.run("ACT['xp-skip']()"), true);
    const actionCount = h.actions.length, eventCount = h.events.length;
    if (operation === "summary-error") pending.reject(new Error("late summary failure"));
    else pending.resolve(operation === "profile" ? { ...profile(3), display_name: "过期资料" } : [{ status: "online", authorized: true }]);
    await work;
    assertDismissed(h);
    assert.equal(h.run("XP.summary"), null);
    assert.equal(h.run("XP.error"), "");
    assert.deepEqual(h.state(), profile(3));
    assert.equal(h.run("XP.profile.display_name"), "测试管理员");
    assert.equal(h.actions.length, actionCount);
    assert.equal(h.events.length, eventCount);
    assert.equal(h.run("S.view"), "overview");
    h.override = null;
    await h.run("refreshExperienceProfile()"); await h.run("bootstrapExperience()");
    const count = h.calls.length; await h.run("ACT['xp-summary-refresh']()");
    assert.equal(h.calls.length, count);
    assertDismissed(h);
    assert.equal(writes(h).length, 0);
  });
});

test("localStorage write failures keep skip and resume effective for this visit and warn", async t => {
  for (const method of ["setItem", "removeItem"]) await t.test(method, async () => {
    const storage = new Map(method === "removeItem" ? [[dismissedKey, "1"]] : []);
    const h = harness(profile(2), { storage, storageFailures: { [method]: true } }); h.admin();
    await h.run("bootstrapExperience()");
    if (method === "setItem") {
      await h.run("ACT['xp-resume']()");
      assert.equal(h.run("ACT['xp-skip']()"), true);
      assertDismissed(h);
      assert.equal(storage.has(dismissedKey), false);
      await h.run("bootstrapExperience()"); await h.run("experienceAuthenticated(false)");
      assertDismissed(h);
      assert.equal(h.run("S.view"), "overview");
    } else {
      assertDismissed(h);
      await h.run("ACT['xp-resume']()");
      assert.equal(h.run("XP.dismissed"), false);
      assert.equal(h.run("XP.active"), true);
      assert.equal(h.run("XP.stage"), "steps");
      assert.equal(h.run("experienceStep()"), 2);
      assert.equal(onboarding(h).hidden, false);
      assert.equal(storage.get(dismissedKey), "1");
    }
    assert.ok(h.actions.some(a => a[0] === "toast" && a[2] === "warn" && /浏览器.*记住.*本次操作仍有效/.test(a[1])));
    assert.deepEqual(h.state(), profile(2));
    assert.equal(writes(h).length, 0);
  });
});

test("localStorage read failure degrades to welcome, permits skipping and explains unavailable preferences", async () => {
  const h = harness(profile(2), { storage: new Map([[dismissedKey, "1"]]), storageFailures: { getItem: true } }); h.admin();
  await h.run("bootstrapExperience()");
  const initialWarnings = h.actions.filter(a => a[0] === "toast" && a[2] === "warn");
  assert.equal(h.run("XP.stage"), "welcome");
  assert.equal(h.run("XP.loading"), false);
  assert.match(onboarding(h).innerHTML, /继续配置/);
  assert.equal(h.run("ACT['xp-skip']()"), true);
  assertDismissed(h);
  await h.run("bootstrapExperience()"); assertDismissed(h);
  assert.deepEqual(h.state(), profile(2));
  assert.equal(writes(h).length, 0);
  assert.ok(initialWarnings.some(a => /浏览器.*(?:读取|记住)|(?:读取|记住).*引导/.test(a[1])), "failed preference reads must warn instead of silently forgetting the saved dismissal");
});

test("unavailable localStorage reads and writes still keep this visit dismissed", async () => {
  const h = harness(profile(3), { storageFailures: { getItem: true, setItem: true, removeItem: true } }); h.admin();
  await h.run("bootstrapExperience()");
  assert.equal(h.run("ACT['xp-skip']()"), true);
  await h.run("refreshExperienceProfile()"); await h.run("experienceAuthenticated(false)"); await h.run("bootstrapExperience()");
  assertDismissed(h);
  assert.ok(h.actions.some(a => a[0] === "toast" && a[2] === "warn" && /记住.*本次操作仍有效/.test(a[1])));
  await h.run("ACT['xp-resume']()");
  assert.equal(h.run("XP.dismissed"), false);
  assert.equal(h.run("experienceStep()"), 3);
  assert.deepEqual(h.state(), profile(3));
  assert.equal(writes(h).length, 0);
});

test("review is presentation only with exactly three done progress items and completion copy", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.match(onboarding(h).innerHTML, /3\. 连接播放终端/);
  assert.equal(onboardingButton(h, "xp-review").disabled, false);
  assert.equal(onboardingButton(h, "xp-finish"), undefined);
  const count = h.calls.length, events = h.events.length, saved = h.state();
  assert.equal(h.run("ACT['xp-review']()"), true);
  assert.equal(h.run("XP.stage"), "complete");
  assert.equal(h.calls.length, count);
  assert.equal(h.events.length, events);
  assert.deepEqual(h.state(), saved);
  assert.deepEqual(h.profile, saved);
  assert.equal(h.run("S.view"), "devices");
  const html = onboarding(h).innerHTML;
  assertThreeSteps(html, true);
  assert.match(html, /如沐和风，音乐随您而行！/);
  assert.match(html, /配置引导已走完，随时可以在设置中继续调整。/);
  assert.match(html, /开始聆听/);
  assert.match(html, /点击开始聆听后结束引导并进入主页，不会自动播放音乐。/);
  assert.doesNotMatch(html, /<form\b|<input\b|data-act="xp-review"|data-act="xp-step"/);
  assert.equal(onboardingButton(h, "xp-finish").disabled, false);
  assert.equal(h.run("ACT['xp-review']()"), false);
  assert.equal(h.calls.length, count);
  assert.equal(writes(h).length, 0);
  await h.run("ACT['xp-resume']()");
  assert.equal(h.run("XP.stage"), "steps");
  assert.equal(h.run("experienceStep()"), 3);
  assert.ok(onboardingButton(h, "xp-review"));
  assert.equal(onboardingButton(h, "xp-finish"), undefined);
  assert.deepEqual(h.state(), saved);
  assert.equal(writes(h).length, 0);
});

test("review requires unlocked active step 3 and finish requires the complete presentation", async t => {
  const cases = [
    { label: "welcome", step: 3, prepare: "" },
    { label: "step 1", step: 1, prepare: "await ACT['xp-resume']()" },
    { label: "step 2", step: 2, prepare: "await ACT['xp-resume']()" },
    { label: "dismissed", step: 3, prepare: "await ACT['xp-resume'](); ACT['xp-skip']()" },
    { label: "locked", step: 3, prepare: "await ACT['xp-resume'](); SETTINGS.session.authenticated=false; experienceSessionChanged()" },
    { label: "mutation busy", step: 3, prepare: "await ACT['xp-resume'](); XP.busy={}" },
    { label: "auth busy", step: 3, prepare: "await ACT['xp-resume'](); SETTINGS.authBusy=true" }
  ];
  for (const { label, step, prepare } of cases) await t.test(label, async () => {
    const h = harness(profile(step)); h.admin(); await h.run("bootstrapExperience()");
    await h.run(`(async () => { ${prepare} })()`);
    const count = h.calls.length, saved = h.state(), stage = h.run("XP.stage");
    assert.equal(h.run("ACT['xp-review']()"), false);
    assert.equal(await h.run("ACT['xp-finish']()"), false);
    assert.equal(h.run("XP.stage"), stage);
    assert.deepEqual(h.state(), saved);
    assert.equal(h.calls.length, count);
    assert.equal(writes(h).length, 0);
  });
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  const count = h.calls.length;
  assert.equal(await h.run("ACT['xp-finish']()"), false, "step 3 is not itself a completion confirmation");
  assert.equal(h.calls.length, count);
  assert.equal(h.run("XP.stage"), "steps");
});

test("finish waits for PATCH and confirmed profile read, serializes clicks and only then navigates home", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()");
  assert.equal(h.run("ACT['xp-review']()"), true);
  const patch = deferred(), read = deferred(), readStarted = deferred();
  h.override = (method, route) => {
    if (method === "PATCH" && route === "/settings/onboarding") return patch.promise;
    if (method === "GET" && route === "/settings/profile") { readStarted.resolve(); return read.promise; }
  };
  const callStart = h.calls.length, actionStart = h.actions.length;
  const finish = h.run("ACT['xp-finish']()");
  assert.equal(h.run("!!XP.busy"), true);
  assert.equal(onboardingButton(h, "xp-finish").disabled, true);
  assert.equal(onboardingButton(h, "xp-resume").disabled, true);
  assert.equal(onboardingButton(h, "xp-skip").disabled, true);
  assert.equal(await h.run("ACT['xp-finish']()"), false);
  assert.equal(h.run("ACT['xp-skip']()"), false);
  assert.equal(await h.run("ACT['xp-resume']()"), false);
  assert.equal(writes(h).length, 1);
  assert.deepEqual(writes(h)[0], { method: "PATCH", route: "/settings/onboarding", body: { step: 3, complete: true } });
  assert.equal(h.run("S.view"), "devices");
  assert.equal(h.state().onboarding_complete, false);
  patch.resolve({}); await readStarted.promise;
  assert.equal(h.run("XP.stage"), "complete");
  assert.equal(h.state().onboarding_complete, false);
  assert.equal(onboarding(h).hidden, false);
  assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "view"));
  assert.equal(await h.run("ACT['xp-finish']()"), false);
  h.profile.onboarding_complete = true; read.resolve({ ...h.profile });
  assert.equal(await finish, true);
  assert.equal(h.run("XP.busy"), null);
  assert.equal(h.state().onboarding_complete, true);
  assert.equal(h.run("S.view"), "overview");
  assert.equal(onboarding(h).hidden, true);
  assert.deepEqual(h.calls.slice(callStart).map(c => [c.method, c.route]), [["PATCH", "/settings/onboarding"], ["GET", "/settings/profile"]]);
  assert.deepEqual(h.actions.slice(actionStart).filter(a => a[0] === "view"), [["view", "overview"]]);
  const count = h.calls.length;
  assert.equal(await h.run("ACT['xp-finish']()"), false);
  assert.equal(h.calls.length, count);
  assert.equal(h.storage.has(dismissedKey), false, "completion is server progress, not a local dismissal");
});

test("finish failures and unconfirmed reads retain completion card and saved client progress", async t => {
  for (const failure of ["write", "read", "unconfirmed", "wrong-step"]) await t.test(failure, async () => {
    const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); h.run("ACT['xp-review']()");
    const actionStart = h.actions.length;
    h.override = (method, route) => {
      if (failure === "write" && method === "PATCH" && route === "/settings/onboarding") throw new Error("test completion write failure");
      if (method === "GET" && route === "/settings/profile") {
        if (failure === "read") throw new Error("test completion read failure");
        if (failure === "unconfirmed") return profile(3);
        if (failure === "wrong-step") return profile(2);
      }
    };
    assert.equal(await h.run("ACT['xp-finish']()"), false);
    assert.equal(h.run("XP.busy"), null);
    assert.equal(h.run("XP.stage"), "complete");
    assert.equal(h.run("XP.active"), true);
    assert.deepEqual(h.state(), profile(3));
    assert.equal(h.run("S.view"), "devices");
    assert.equal(onboarding(h).hidden, false);
    assert.match(onboarding(h).innerHTML, /如沐和风，音乐随您而行！/);
    assert.match(h.elements.get("#onboarding-error").innerHTML, /test completion|未确认进度保存/);
    assert.equal(onboardingButton(h, "xp-finish").disabled, false);
    assert.equal(writes(h).length, 1);
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "view" || (a[0] === "toast" && a[2] === "ok")));
    h.override = null;
    assert.equal(await h.run("ACT['xp-finish']()"), true, "completion may be retried after failure");
    assert.equal(h.run("S.view"), "overview");
  });
});

test("refreshing an unsubmitted completion card preserves server step 3 and returns through welcome", async () => {
  const storage = new Map(), h = harness(profile(3), { storage }); h.admin();
  await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); h.run("ACT['xp-review']()");
  assert.deepEqual(h.profile, profile(3));
  assert.equal(writes(h).length, 0);
  const restored = harness(h.profile, { storage }); restored.admin(); await restored.run("bootstrapExperience()");
  assert.equal(restored.run("XP.stage"), "welcome");
  assert.match(onboarding(restored).innerHTML, /已保存到第 3 步/);
  assert.doesNotMatch(onboarding(restored).innerHTML, /如沐和风|xp-finish/);
  assert.ok(!restored.actions.some(a => a[0] === "view"));
  assert.equal(await restored.run("ACT['xp-finish']()"), false);
  await restored.run("ACT['xp-resume']()");
  assert.equal(restored.run("XP.stage"), "steps");
  assert.equal(restored.run("experienceStep()"), 3);
  assert.equal(onboardingButton(restored, "xp-finish"), undefined);
  assert.ok(onboardingButton(restored, "xp-review"));
  assert.equal(writes(restored).length, 0);
});

test("locking or losing authentication exits completion to step 1 and blocks finish", async t => {
  for (const reason of ["logout", "session-expired", "session-unavailable", "401"]) await t.test(reason, async () => {
    const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); h.run("ACT['xp-review']()");
    if (reason === "logout") await h.run("settingsLogout()");
    if (reason === "session-expired") { h.session.authenticated = false; await h.run("settingsRefreshSession()"); }
    if (reason === "session-unavailable") {
      h.override = (_, route) => { if (route === "/settings/session") throw new Error("test unavailable session"); };
      await h.run("settingsRefreshSession()");
    }
    if (reason === "401") {
      h.override = (method, route) => { if (method === "PATCH" && route === "/settings/onboarding") throw Object.assign(new Error("test expired session"), { status: 401 }); };
      assert.equal(await h.run("ACT['xp-finish']()"), false);
      assert.match(h.run("XP.error"), /管理员会话已失效/);
    }
    assert.equal(h.run("settingsAdmin()"), false);
    assert.equal(h.run("XP.stage"), "steps");
    assert.equal(h.run("experienceStep()"), 1);
    assert.match(onboarding(h).innerHTML, /1\. 管理员与安全/);
    assert.equal(onboardingButton(h, "xp-finish"), undefined);
    assert.deepEqual(h.state(), profile(3));
    const count = h.calls.length;
    assert.equal(await h.run("ACT['xp-finish']()"), false);
    assert.equal(h.run("ACT['xp-review']()"), false);
    assert.equal(h.calls.length, count);
    assert.equal(h.run("S.view"), "devices");
  });
});

test("logout invalidates a pending completion response without falsely completing or navigating", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); h.run("ACT['xp-review']()");
  const pending = deferred();
  h.override = (method, route) => method === "PATCH" && route === "/settings/onboarding" ? pending.promise : undefined;
  const work = h.run("ACT['xp-finish']()");
  await h.run("settingsLogout()");
  assert.equal(h.run("XP.stage"), "steps");
  assert.equal(h.run("experienceStep()"), 1);
  const count = h.calls.length;
  pending.resolve({ ...profile(3), onboarding_complete: true });
  assert.equal(await work, false);
  assert.equal(h.calls.length, count, "invalidated completion must not perform its readback");
  assert.equal(h.run("XP.busy"), null);
  assert.deepEqual(h.state(), profile(3));
  assert.equal(h.run("S.view"), "devices");
  assert.equal(onboardingButton(h, "xp-finish"), undefined);
  assert.ok(!h.actions.some(a => a[0] === "toast" && /设置完成/.test(a[1])));
});

test("completion summary excludes archived sources and explicitly describes missing or unusable resources", async t => {
  const cases = [
    { label: "empty", mounts: [], nodes: [], sources: "0 个 · 本地 0 / NAS 0", terminals: "0 台 · 在线 0 / 已授权 0", warnings: ["音乐源待添加", "播放终端待连接"] },
    { label: "archived only", mounts: [{ kind: "local", status: "archived" }, { kind: "smb", status: "archived" }], nodes: [], sources: "0 个 · 本地 0 / NAS 0", warnings: ["音乐源待添加", "播放终端待连接"] },
    { label: "archived mixed with live sources", mounts: [{ kind: "local", status: "archived" }, { kind: "smb", status: "archived" }, { kind: "local", status: "mounted" }, { kind: "smb", status: "unmounted" }], nodes: [{ status: "online", authorized: true }], sources: "2 个 · 本地 1 / NAS 1", available: "1 个 · 扫描中 0", warnings: [] },
    { label: "unconnected and scanning sources", mounts: [{ kind: "local", status: "scanning" }, { kind: "smb", status: "unmounted" }], nodes: [{ status: "online", authorized: true }], sources: "2 个 · 本地 1 / NAS 1", available: "0 个 · 扫描中 1", warnings: ["音乐源待连接"] },
    { label: "authorized but offline", mounts: [{ kind: "local", status: "mounted" }], nodes: [{ status: "offline", authorized: true }], terminals: "1 台 · 在线 0 / 已授权 1", warnings: ["暂无在线且已授权的播放终端"] },
    { label: "online but unauthorized", mounts: [{ kind: "local", status: "mounted" }], nodes: [{ status: "online", authorized: false }], terminals: "1 台 · 在线 1 / 已授权 0", warnings: ["暂无在线且已授权的播放终端"] },
    { label: "online and authorized counts belong to different nodes", mounts: [{ kind: "local", status: "mounted" }], nodes: [{ status: "online", authorized: false }, { status: "offline", authorized: true }], terminals: "2 台 · 在线 1 / 已授权 1", warnings: ["暂无在线且已授权的播放终端"] },
    { label: "ready source and terminal", mounts: [{ kind: "local", status: "mounted" }], nodes: [{ status: "online", authorized: true }], sources: "1 个 · 本地 1 / NAS 0", terminals: "1 台 · 在线 1 / 已授权 1", warnings: [] }
  ];
  const allWarnings = ["音乐源待添加", "音乐源待连接", "播放终端待连接", "暂无在线且已授权的播放终端"];
  for (const example of cases) await t.test(example.label, async () => {
    const h = harness(profile(3)); h.admin(); h.mounts = example.mounts; h.nodes = example.nodes;
    await h.run("bootstrapExperience()"); await h.run("ACT['xp-resume']()"); h.run("ACT['xp-review']()");
    const html = h.run("experienceSummaryContent()");
    // The flat DOM mock does not retain nested innerHTML; verify the card's rendered markup too.
    assert.ok(onboarding(h).innerHTML.includes(html));
    if (example.sources) assert.ok(html.includes(`<dt>音乐源</dt><dd>${example.sources}</dd>`));
    if (example.available) assert.ok(html.includes(`<dt>可用音乐源</dt><dd>${example.available}</dd>`));
    if (example.terminals) assert.ok(html.includes(`<dt>播放终端</dt><dd>${example.terminals}</dd>`));
    for (const warning of allWarnings) assert.equal(html.includes(warning), example.warnings.includes(warning), warning);
    if (example.warnings.length) assert.match(html, /结束引导后可从音乐文件夹或播放设备继续配置/);
    assert.doesNotMatch(html, /全部就绪|所有.*已配置|自动播放|自动安装/);
    assert.equal(onboardingButton(h, "xp-finish").disabled, false, "missing resources must remain non-blocking");
    assert.equal(writes(h).length, 0);
  });
});

const languageKey = "zephyr-ui-language";
async function languageHarness({ authenticated = false, ...options } = {}) {
  const h = harness(undefined, options);
  h.session.configured = true;
  if (authenticated) h.admin();
  await h.run("settingsRefreshSession()");
  await h.run("experienceRefreshLanguage()");
  // Mount the standalone card, without the full settings page's browser DOM replacement.
  h.elements.get("#view").innerHTML = h.run("experienceLanguageCard()");
  h.run("experienceLanguageFeedback()");
  return h;
}
function languageDraft(h, locale) {
  h.input("server-default-language", locale);
  h.run("CHG['xp-default-language']($('#server-default-language'))");
}
function assertLanguageLock(h, busy, authenticated = true) {
  assert.equal(h.run("XP.languageBusy"), busy);
  assert.equal(h.run("SETTINGS.busy.has('language')"), busy);
  const html = h.run("experienceLanguageCard()");
  for (const [selector, disabled] of [
    ['id="server-default-language"', busy || !authenticated],
    ['data-act="xp-language-save"', busy || !authenticated],
    ['data-act="xp-language-refresh"', busy],
    ['id="ui-language-preference"', false]
  ]) {
    const tag = html.match(new RegExp(`<(?:select|button)\\b[^>]*${selector}[^>]*>`));
    assert.ok(tag, selector + " must be rendered");
    assert.equal(/\sdisabled(?:\s|>)/.test(tag[0]), disabled, selector);
  }
}

test("public language preferences switch all three locales and browser/server modes without server writes", async () => {
  const h = await languageHarness();
  h.run("navigator.languages=['zh-HK', 'en-US']");
  const calls = h.calls.length, storageStart = h.storageCalls.length;
  const choices = [["en", "en", "Home"], ["zh-TW", "zh-TW", "主頁"], ["zh-CN", "zh-CN", "主页"], ["browser", "zh-TW", "主頁"], ["server", "zh-CN", "主页"]];
  for (const [preference, locale, home] of choices) {
    h.input("ui-language-preference", preference);
    h.run("CHG['xp-language-preference']($('#ui-language-preference'))");
    assert.equal(h.run("I18n.preference"), preference);
    assert.equal(h.run("I18n.locale"), locale);
    assert.equal(h.elements.get("#ui-language-preference").value, preference);
    assert.equal(h.run("NAV.find(n => n.id === 'overview').name"), home);
    assert.ok(h.elements.get("#nav").innerHTML.includes(`<span>${home}</span>`));
    assert.equal(h.storage.get(languageKey), preference);
    assert.equal(h.run("XP.preferenceNoticeKind"), "info");
    assert.equal(h.run("settingsAdmin()"), false);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN");
    assert.equal(h.defaultLanguage, "zh-CN");
    assert.equal(h.calls.length, calls, "preference changes must not trigger any request");
  }
  assert.deepEqual(h.storageCalls.slice(storageStart), choices.map(([value]) => ({ method: "setItem", key: languageKey, value })));
  assert.equal(h.events.filter(e => e.type === "language-changed").length, choices.length);
  assertLanguageLock(h, false, false);
  h.input("server-default-language", "en");
  assert.equal(await h.run("ACT['xp-language-save']()"), false);
  assert.equal(h.calls.length, calls);
  assert.equal(writes(h).length, 0);
});

test("failed localStorage setItem still applies each language preference for this visit and warns", async t => {
  for (const locale of ["zh-CN", "zh-TW", "en"]) await t.test(locale, async () => {
    const previous = locale === "en" ? "zh-TW" : "en";
    const storage = new Map([[languageKey, previous], ["unrelated-preference", "preserve"]]);
    const h = await languageHarness({ storage, storageFailures: { setItem: true } });
    const calls = h.calls.length, storageStart = h.storageCalls.length, actionStart = h.actions.length;
    h.input("ui-language-preference", locale);
    assert.doesNotThrow(() => h.run("CHG['xp-language-preference']($('#ui-language-preference'))"));
    assert.equal(h.run("I18n.preference"), locale);
    assert.equal(h.run("I18n.locale"), locale);
    assert.equal(h.elements.get("#ui-language-preference").value, locale);
    assert.equal(h.run("XP.preferenceNoticeKind"), "warn");
    assert.match(h.run("XP.preferenceNotice"), /无法保存语言偏好.*本次切换仍已生效/);
    assert.equal(h.actions.slice(actionStart).filter(a => a[0] === "toast" && a[2] === "warn").length, 1);
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "ok"));
    assert.equal(h.events.filter(e => e.type === "language-changed").at(-1).detail.locale, locale);
    assert.equal(storage.get(languageKey), previous);
    assert.equal(storage.get("unrelated-preference"), "preserve");
    assert.deepEqual(h.storageCalls.slice(storageStart), [{ method: "setItem", key: languageKey, value: locale }]);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN");
    assert.equal(h.defaultLanguage, "zh-CN");
    assert.equal(h.calls.length, calls);
    assert.equal(writes(h).length, 0);
  });
});

const backdropKey = "zephyr-player-backdrop";
// The backdrop card is mounted the way the language card is: as standalone markup, so the
// picker, the preference and the live console can be exercised without the full settings DOM.
async function backdropHarness({ authenticated = false, ...options } = {}) {
  const h = harness(undefined, options);
  h.session.configured = true;
  if (authenticated) h.admin();
  await h.run("settingsRefreshSession()");
  await h.run("experienceRefreshLanguage()");
  h.elements.get("#view").innerHTML = h.run("experienceBackdropCard()");
  h.run("experienceBackdropFeedback()");
  return h;
}
// The mock vm runs in its own realm, so structured reads come back through JSON rather than
// being compared against host arrays, the way the player-bar harness does with h.json.
const backdropJs = (h, code) => JSON.parse(h.run("JSON.stringify(" + code + ")"));
function backdropChoices(h) {
  return h.elements.get("#view").querySelectorAll("[data-act='xp-backdrop-choice']")
    .map(el => ({ style: el.dataset.style, on: el.classList.contains("xp-on"), pressed: el.getAttribute("aria-pressed"), html: el.innerHTML }));
}

test("the console backdrop picker offers exactly the effects the canvas can draw", async () => {
  const h = await backdropHarness();
  const html = h.elements.get("#view").innerHTML;
  assert.match(html, /class="card settings-backdrop-card"/);
  assert.match(html, /<select class="inp" id="player-backdrop-style" data-change="xp-backdrop-style">/);
  const options = [...html.matchAll(/<option value="([\w-]+)"( selected)?>/g)].map(m => [m[1], !!m[2]]);
  assert.deepEqual(options, [["waterfall", true], ["bars", false], ["curve", false]], "the three shipped styles, with the waterfall selected by default");
  assert.equal(h.run("experienceBackdropCard().includes('xp-backdrop-choice')"), true);
  const choices = backdropChoices(h);
  assert.deepEqual(choices.map(c => c.style), backdropJs(h, "PLY_FX_STYLES"), "the pictures and the select come from one list");
  assert.deepEqual(choices.map(c => [c.on, c.pressed]), [[true, "true"], [false, "false"], [false, "false"]], "only the live style reads as pressed");
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-bars"/g) || []).length, 1);
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-curve"/g) || []).length, 1);
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-fall"/g) || []).length, 1);
  for (const style of ["bars", "curve", "fall"]) {
    assert.match(html, new RegExp(`class="xp-fx-swatch xp-fx-swatch-${style}" aria-hidden="true"`), style + " miniature is decoration only");
  }
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-bars"[^>]*>((?:(?!<\/span>).)*)/)[1].match(/<i>/g) || []).length, 12, "the bar miniature draws the row itself");
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-fall"[^>]*>((?:(?!<\/span>).)*)/)[1].match(/<i>/g) || []).length, 3);
  assert.equal((html.match(/class="xp-fx-swatch xp-fx-swatch-curve"[^>]*>((?:(?!<\/span>).)*)/)[1].match(/<svg/g) || []).length, 2, "the curve miniature carries the reflection next to the line");
  assert.doesNotMatch(html, /\sstyle="/, "the picker carries no inline styles");
  assert.match(html, /data-xp-backdrop-feedback role="status" aria-live="polite"/);
  assert.equal(h.run("XP.backdropNotice"), "", "a freshly opened card has nothing to report");
  assert.equal(h.storage.get(backdropKey), undefined, "opening the settings writes no preference");
  assert.equal(writes(h).length, 0);
  // The card is part of the settings page itself, not an orphan export.
  const shell = h.run("shellSettings()");
  assert.ok(shell.includes("settings-backdrop-card"), "the console backdrop rides along on the settings page");
  assert.ok(h.run("experienceProfileContent()").includes("settings-backdrop-card"));
});

test("choosing a console backdrop saves it to this browser and steers the live console without a server call", async () => {
  const h = await backdropHarness();
  const calls = h.calls.length, storageStart = h.storageCalls.length, actionStart = h.actions.length;
  const picks = [["bars", "select"], ["curve", "button"], ["waterfall", "select"]];
  for (const [style, via] of picks) {
    if (via === "select") {
      h.input("player-backdrop-style", style);
      h.run("CHG['xp-backdrop-style']($('#player-backdrop-style'))");
    } else {
      h.run(`ACT["xp-backdrop-choice"]({ style: ${JSON.stringify(style)} })`);
    }
    assert.equal(h.storage.get(backdropKey), style, style + " is remembered for the next load");
    assert.equal(h.run("plyFxStyle()"), style, style + " is the style the canvas reads back");
    assert.equal(h.run("XP.backdropNotice"), "背景效果已应用并保存到此浏览器。");
    assert.equal(h.run("XP.backdropNoticeKind"), "info");
    const choices = backdropChoices(h);
    assert.deepEqual(choices.map(c => [c.on, c.pressed]),
      backdropJs(h, "PLY_FX_STYLES").map(s => [s === style, String(s === style)]), style + " lights exactly one picture and both controls agree");
    assert.equal(h.elements.get("#player-backdrop-style").value, style, "the select follows a switch made through the pictures");
  }
  assert.deepEqual(h.storageCalls.slice(storageStart).filter(c => c.method === "setItem").map(c => [c.method, c.key, c.value]),
    picks.map(([style]) => ["setItem", backdropKey, style]), "one write per choice and nothing else");
  assert.equal(h.actions.slice(actionStart).filter(a => a[0] === "toast" && a[2] === "ok").length, picks.length);
  assert.equal(h.calls.length, calls, "a backdrop is a browser preference; the server is never asked");
  assert.equal(writes(h).length, 0);
  assert.equal(h.events.filter(e => e.type === "language-changed").length, 0, "switching the backdrop does not relayout the UI");
});

test("an unknown backdrop is refused and a browser that cannot store still switches, with the reason said out loud", async () => {
  const h = await backdropHarness();
  h.input("player-backdrop-style", "confetti");
  h.run("CHG['xp-backdrop-style']($('#player-backdrop-style'))");
  assert.equal(h.run("XP.backdropNotice"), "未认识该背景效果，已回到瀑布频谱。");
  assert.equal(h.run("XP.backdropNoticeKind"), "warn");
  assert.equal(h.run("plyFxStyle()"), "waterfall", "a value the canvas cannot draw never becomes the console's style");
  assert.equal(backdropChoices(h).filter(c => c.on).map(c => c.style).join(), "waterfall", "and the picker stays on what is actually showing");
  assert.equal(h.storage.get(backdropKey), "waterfall", "the fallback is what gets stored");
  const feedback = h.document.querySelector("#view [data-xp-backdrop-feedback]");
  assert.match(feedback.innerHTML, /未认识该背景效果/);
  const noticeStart = h.actions.length;
  assert.equal(h.run(`ACT["xp-backdrop-choice"]({})`), true, "a button without a style is handled, not thrown");
  assert.equal(h.actions.slice(noticeStart).filter(a => a[0] === "toast" && a[2] === "warn").length, 1);
  // Storage that throws on write: the effect applies for this visit and says so.
  const storage = new Map([[backdropKey, "bars"], ["unrelated-preference", "preserve"]]);
  const broken = await backdropHarness({ storage, storageFailures: { setItem: true } });
  assert.equal(backdropChoices(broken).filter(c => c.on).map(c => c.style).join(), "bars", "a stored style is shown on load, not reset");
  broken.input("player-backdrop-style", "curve");
  broken.run('PLY.fx = { style: "bars", canvas: null, ctx: null, w: 0, h: 0, strip: null };');
  assert.doesNotThrow(() => broken.run("CHG['xp-backdrop-style']($('#player-backdrop-style'))"));
  assert.equal(broken.run("PLY.fx.style"), "curve", "the switch reaches the console even though it cannot be kept");
  assert.equal(broken.run("plyFxStyle()"), "bars", "and the stored value stays the last one the browser could keep");
  assert.equal(broken.run("XP.backdropNoticeKind"), "warn");
  assert.match(broken.run("XP.backdropNotice"), /无法保存背景效果偏好.*本次切换仍已生效/);
  assert.equal(storage.get(backdropKey), "bars", "the failed write leaves the old value standing");
  assert.equal(storage.get("unrelated-preference"), "preserve", "and never touches another preference");
  assert.deepEqual(broken.storageCalls.filter(c => c.method === "setItem" && c.key === backdropKey).map(c => c.value), ["curve"],
    "the write is attempted once, and its failure is what the notice reports");
  assert.equal(writes(broken).length, 0);
  // Storage that throws on read: the card still renders, on the shipped default.
  const unreadable = await backdropHarness({ storageFailures: { getItem: true } });
  assert.equal(unreadable.run("plyFxStyle()"), "waterfall");
  assert.deepEqual(backdropChoices(unreadable).map(c => c.on), [true, false, false]);
  assert.equal(writes(unreadable).length, 0);
});

test("the console backdrop card speaks all three locales and comes back from storage on a reload", async t => {
  const copy = {
    "zh-CN": ["播放控制台背景", "瀑布频谱", "简约细柱", "镜面柔光曲线", "背景效果已应用并保存到此浏览器。"],
    "zh-TW": ["播放控制台背景", "瀑布頻譜", "簡約細柱", "鏡面柔光曲線", "背景效果已套用並儲存到此瀏覽器。"],
    en: ["Console backdrop", "Waterfall spectrum", "Minimal bars", "Mirrored glow curve", "Backdrop applied and saved in this browser."]
  };
  for (const locale of ["zh-CN", "zh-TW", "en"]) await t.test(locale, async () => {
    const h = await backdropHarness();
    h.input("ui-language-preference", locale);
    h.run("CHG['xp-language-preference']($('#ui-language-preference'))");
    h.run(`ACT["xp-backdrop-choice"]({ style: "bars" })`);
    const html = h.run("experienceBackdropCard()");
    for (const phrase of copy[locale]) assert.ok(html.includes(phrase), locale + " renders " + phrase);
    for (const other of Object.keys(copy).filter(l => l !== locale)) {
      if (locale !== "zh-CN") assert.ok(!html.includes(copy[other][4]), locale + " does not leak " + other + "'s notice");
    }
    assert.equal(h.storage.get(backdropKey), "bars");
    const reloaded = await backdropHarness({ storage: new Map([[backdropKey, "curve"]]) });
    const again = reloaded.run("experienceBackdropCard()");
    assert.match(again, /<option value="curve" selected>/, "a reload picks up where the browser left off");
    assert.deepEqual(backdropChoices(reloaded).map(c => c.on), [false, false, true]);
    assert.equal(reloaded.run("plyFxStyle()"), "curve");
    assert.equal(writes(reloaded).length, 0);
  });
});

const radioKey = "zephyr-radio-pref";
// 电台的两档设定与背景板同侧：卡片按独立标记挂出去，偏好、在途态与重调都能脱离整套设置壳来验。
async function radioHarness({ authenticated = true, ...options } = {}) {
  const h = harness(undefined, options);
  h.session.configured = true;
  if (authenticated) h.admin();
  await h.run("settingsRefreshSession()");
  await h.run("experienceRefreshLanguage()");
  h.elements.get("#view").innerHTML = h.run("experienceRadioCard()");
  h.run("experienceRadioFeedback()");
  return h;
}
function radioSelects(h) {
  return ["radio-narrow-axis", "radio-novelty-dial", "radio-unit-grain", "radio-batch-size"].map(id => {
    const el = h.elements.get("#" + id);
    return { id, value: el.value, disabled: el.disabled, change: el.dataset.change };
  });
}
function radioOptions(h, id) {
  // 假 DOM 只铺一层子节点，<option> 读不到 children，按整张卡的标记原文取。
  const seg = (h.run("experienceRadioCard()").split('<select class="inp" id="' + id)[1] || "").split("</select>")[0];
  return [...seg.matchAll(/<option value="([^"]*)"( selected)?>/g)].map(m => [m[1], !!m[2]]);
}

test("随意听偏好卡在设置页里给出闭集档位，打开它不写任何东西", async () => {
  const h = await radioHarness();
  const html = h.elements.get("#view").innerHTML;
  assert.match(html, /class="card settings-radio-card"/);
  assert.match(html, /<select class="inp" id="radio-narrow-axis" data-change="xp-radio-scope">/);
  assert.match(html, /<select class="inp" id="radio-novelty-dial" data-change="xp-radio-novelty">/);
  assert.match(html, /data-xp-radio-feedback role="status" aria-live="polite"/);
  assert.doesNotMatch(html, /\sstyle="/, "卡片不带内联样式");
  assert.deepEqual(radioOptions(h, "radio-narrow-axis"), JSON.parse(h.run("JSON.stringify(RADIO_SCOPES.map(function (s) { return [s[0], s[0] === 'library']; }))")), "五档轴名与开关用的那份同源");
  assert.deepEqual(radioOptions(h, "radio-novelty-dial"), [["0", false], ["5", true], ["10", false]], "新曲倾向三档，默认落在均衡");
  assert.deepEqual(radioOptions(h, "radio-unit-grain"), [["track", true], ["album", false]], "排曲粒度两档，默认按曲目");
  assert.deepEqual(radioOptions(h, "radio-batch-size"), [["3", false], ["5", true], ["8", false], ["10", false]], "每批条数是闭集，默认五条");
  assert.deepEqual(radioSelects(h).map(s => [s.value, s.disabled]), [["library", false], ["5", false], ["track", false], ["5", false]], "四个控件开局就对上了本机存的值");
  assert.equal(h.run("XP.radioNotice"), "", "刚打开的卡片没话要说");
  assert.equal(h.storage.get(radioKey), undefined, "打开设置不写偏好");
  assert.equal(writes(h).length, 0, "偏好是浏览器侧的东西，服务端不挨问");
  const shell = h.run("shellSettings()");
  assert.ok(shell.includes("settings-radio-card"), "偏好设置页里挂着这张卡");
  assert.ok(h.run("experienceProfileContent()").includes("settings-radio-card"), "它跟背景板同在一块，不是导出的孤张");
});

test("改随意听偏好存到本机，并当场重调每台在随意听的设备", async () => {
  const h = await radioHarness();
  h.run(`(function () {
    PB.devices = [{ node_id: "a", device_key: "a::hw:1", enabled: true, present: true, online: true },
      { node_id: "b", device_key: "b::hw:1", enabled: true, present: true, online: true }];
    S.nodeQueue["a::hw:1"] = { tracks: [], position: 0, radio: { active: true, session: { served: 5, novelty: 5, scope: {}, anchor: { genres: "Jazz" } } } };
    S.nodeQueue["b::hw:1"] = { tracks: [], position: 0, radio: { active: true, session: { served: 2, novelty: 5, scope: {}, anchor: { artist: "藝人" } } } };
    S.nodeQueue["c::hw:1"] = { tracks: [], position: 0 };
  })()`);
  const bodies = [];
  h.override = (method, route, body) => {
    if (!/^\/nodes\/[ab]\/radio\/settings$/.test(route)) return undefined;
    bodies.push({ route, body });
    return { radio: { served: route.includes("/a/") ? 5 : 2, novelty: body.novelty, scope: { genre: "Jazz" } } };
  };
  h.input("radio-novelty-dial", "10");
  await h.run("CHG['xp-radio-novelty']($('#radio-novelty-dial'))");
  assert.equal(h.storage.get(radioKey), "library|10|track|5", "存成一条 axis|novelty|unit|batch");
  assert.deepEqual(JSON.parse(JSON.stringify(bodies.map(b => b.body))), [
    { device_key: "a::hw:1", narrow: "library", novelty: 10, batch: 5 },
    { device_key: "b::hw:1", narrow: "library", novelty: 10, batch: 5 }
  ], "每台在听的都重调，没电台的那台不挨写");
  assert.deepEqual(bodies.map(b => b.route), ["/nodes/a/radio/settings", "/nodes/b/radio/settings"], "一台一条写，按队列顺序排队");
  assert.equal(h.run("XP.radioNotice"), "随意听偏好已保存到此浏览器，正在随意听的设备已一并重调。");
  assert.equal(h.run("XP.radioNoticeKind"), "info");
  assert.match(h.document.querySelector("#view [data-xp-radio-feedback]").innerHTML, /已一并重调/, "回执写进卡片，不靠 toast 一闪而过");
  h.input("radio-narrow-axis", "genre");
  await h.run("CHG['xp-radio-scope']($('#radio-narrow-axis'))");
  assert.equal(h.storage.get(radioKey), "genre|10|track|5", "换轴只改那一段");
  assert.deepEqual(JSON.parse(JSON.stringify(bodies.at(-1).body)), { device_key: "b::hw:1", narrow: "genre", novelty: 10, batch: 5 }, "轴名跟着下去，取值仍由服务端读");
  assert.equal(h.calls.filter(c => /radio\/(start|stop)$/.test(c.route)).length, 0, "重调不是关掉再开：已排计数与理由都得留住");
  assert.equal(radioSelects(h).map(s => s.value).join("|"), "genre|10|track|5", "四个控件都留在新档位上");
});

test("重调在途不让人连点，存不下的偏好照旧生效并说清缘由", async () => {
  const h = await radioHarness();
  h.run(`(function () {
    PB.devices = [{ node_id: "a", device_key: "a::hw:1", enabled: true, present: true, online: true }];
    S.nodeQueue["a::hw:1"] = { tracks: [], position: 0, radio: { active: true, session: { served: 3, novelty: 5, scope: {} } } };
  })()`);
  const held = deferred();
  const seen = [];
  h.override = (method, route, body) => {
    if (route !== "/nodes/a/radio/settings") return undefined;
    seen.push(body);
    return held.promise;
  };
  h.input("radio-narrow-axis", "artist");
  const first = h.run("CHG['xp-radio-scope']($('#radio-narrow-axis'))");
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.run("XP.radioBusy"), true, "在途期间这张卡锁着");
  assert.deepEqual(radioSelects(h).map(s => s.disabled), [true, true, true, true], "四个控件都置灰，免得排出一串写");
  h.input("radio-novelty-dial", "10");
  const again = await h.run("CHG['xp-radio-novelty']($('#radio-novelty-dial'))");
  assert.equal(again, false, "连点第二下直接被拒，不排队");
  assert.equal(seen.length, 1, "只发了一条写");
  held.resolve({ radio: { served: 3, novelty: 5, scope: { artist: "藝人" } } });
  await first;
  assert.equal(h.run("XP.radioBusy"), false, "回执落位就解锁");
  assert.deepEqual(radioSelects(h).map(s => s.disabled), [false, false, false, false]);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(S.nodeQueue['a::hw:1'].radio.session)")), { served: 3, novelty: 5, scope: { artist: "藝人" } }, "服务端退到哪一档界面就摆哪一档");
  const broken = await radioHarness({ storage: new Map([[radioKey, "album|0"]]), storageFailures: { setItem: true } });
  assert.deepEqual(radioOptions(broken, "radio-narrow-axis").filter(o => o[1]), [["album", true]], "读得到就照实显示本机存的档位");
  broken.input("radio-narrow-axis", "source");
  await broken.run("CHG['xp-radio-scope']($('#radio-narrow-axis'))");
  assert.equal(broken.run("XP.radioNotice"), "浏览器无法保存随意听偏好，本次改动仍已生效；关闭页面后可能恢复原设置。");
  assert.equal(broken.run("XP.radioNoticeKind"), "warn", "存不下是警告，不是成功");
  assert.deepEqual(JSON.parse(broken.run("JSON.stringify(radioPref())")), { scope: "source", novelty: 0, unit: "track", batch: 5 }, "这一页往后开的电台仍按刚选的轴走");
  assert.equal(broken.storage.get(radioKey), "album|0", "写失败不动已存的那条");
  const reload = await radioHarness({ storage: new Map([[radioKey, "album|0"]]) });
  assert.deepEqual(radioOptions(reload, "radio-narrow-axis").filter(o => o[1]), [["album", true]], "重开页面回到本机存的档位");
  assert.equal(radioSelects(reload).map(s => s.value).join("|"), "album|0|track|5");
});

test("随意听偏好卡三语都齐，中文原句漏词条就当场看得出来", async t => {
  const copy = {
    "zh-CN": ["随意听偏好", "只影响此浏览器发起的播放", "整个曲库", "只放这个流派", "偏熟", "随意听偏好已保存到此浏览器。"],
    "zh-TW": ["隨意聽偏好", "僅影響此瀏覽器發起的播放", "整個曲庫", "只放這個流派", "偏熟", "隨意聽偏好已儲存到此瀏覽器。"],
    en: ["Radio preferences", "Applies only to playback started from this browser", "Whole library", "Only this genre", "Familiar", "Radio preference saved in this browser."]
  };
  for (const locale of ["zh-CN", "zh-TW", "en"]) await t.test(locale, async () => {
    const h = await radioHarness();
    h.input("ui-language-preference", locale);
    h.run("CHG['xp-language-preference']($('#ui-language-preference'))");
    h.input("radio-novelty-dial", "0");
    await h.run("CHG['xp-radio-novelty']($('#radio-novelty-dial'))");
    const html = h.run("experienceRadioCard()");
    for (const phrase of copy[locale]) assert.ok(html.includes(phrase), locale + " 应出现 " + phrase);
    for (const other of Object.keys(copy).filter(l => l !== locale)) {
      assert.ok(!html.includes(copy[other][5]), locale + " 不串进 " + other + " 的回执");
    }
    assert.equal(writes(h).length, 0, "没有会话时改偏好一条服务端写都不发");
    assert.equal(h.storage.get(radioKey), "library|0|track|5");
  });
});

test("administrator language save waits for PATCH then GET confirmation and serializes both phases", async () => {
  const h = await languageHarness({ authenticated: true });
  languageDraft(h, "zh-TW");
  const patch = deferred(), read = deferred(), readStarted = deferred();
  h.override = (method, route) => {
    if (route !== "/settings/language") return;
    if (method === "PATCH") return patch.promise;
    if (method === "GET") { readStarted.resolve(); return read.promise; }
  };
  const calls = h.calls.length, actionStart = h.actions.length, events = h.events.length, storageStart = h.storageCalls.length;
  const editSeq = h.run("XP.languageEditSeq");
  const save = h.run("ACT['xp-language-save']()");
  for (const phase of ["PATCH", "GET"]) {
    if (phase === "GET") { patch.resolve({ default_language: "zh-TW" }); await readStarted.promise; }
    assertLanguageLock(h, true);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN", phase + " alone cannot apply the default");
    assert.equal(h.run("I18n.locale"), "zh-CN");
    assert.equal(h.run("XP.languageDirty"), true);
    assert.equal(h.run("XP.languageNotice"), "");
    assert.equal(h.events.length, events);
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "ok"));
    const count = h.calls.length;
    assert.equal(await h.run("ACT['xp-language-save']()"), false);
    await h.run("ACT['xp-language-refresh']()");
    h.run("CHG['xp-default-language']({value:'en'})");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    assert.equal(h.run("XP.languageEditSeq"), editSeq);
    assert.equal(h.calls.length, count, "busy save must block duplicate writes and refreshes");
  }
  read.resolve({ default_language: "zh-TW" });
  assert.equal(await save, true);
  assertLanguageLock(h, false);
  assert.equal(h.run("I18n.defaultLocale"), "zh-TW");
  assert.equal(h.run("I18n.locale"), "zh-TW");
  assert.equal(h.run("I18n.preference"), "server");
  assert.equal(h.run("XP.languageDraft"), "zh-TW");
  assert.equal(h.elements.get("#server-default-language").value, "zh-TW");
  assert.equal(h.run("XP.languageDirty"), false);
  assert.equal(h.run("XP.languageLoaded"), true);
  assert.equal(h.run("XP.languageNotice"), "服务端默认语言已保存。");
  assert.equal(h.run("XP.languageNoticeKind"), "info");
  assert.equal(h.actions.slice(actionStart).filter(a => a[0] === "toast" && a[2] === "ok").length, 1);
  assert.equal(h.events.filter(e => e.type === "language-changed").at(-1).detail.defaultLocale, "zh-TW");
  assert.deepEqual(h.calls.slice(calls), [
    { method: "PATCH", route: "/settings/language", body: { default_language: "zh-TW" } },
    { method: "GET", route: "/settings/language", body: undefined }
  ]);
  assert.deepEqual(h.storageCalls.slice(storageStart), [], "server default save must not overwrite browser preference");
});

test("failed or mismatched language saves never announce success or apply an unconfirmed default and can retry", async t => {
  for (const failure of ["write", "read", "mismatch", "invalid-response"]) await t.test(failure, async () => {
    const h = await languageHarness({ authenticated: true });
    languageDraft(h, "zh-TW");
    const calls = h.calls.length, actionStart = h.actions.length, events = h.events.length;
    h.override = (method, route) => {
      if (route !== "/settings/language") return;
      if ((failure === "write" && method === "PATCH") || (failure === "read" && method === "GET")) throw new Error("test language save unavailable");
      if (method === "PATCH") return { default_language: "zh-TW" };
      if (method === "GET") return { default_language: failure === "invalid-response" ? "fr" : "en" };
    };
    assert.equal(await h.run("ACT['xp-language-save']()"), false);
    assertLanguageLock(h, false);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN");
    assert.equal(h.run("I18n.locale"), "zh-CN");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    assert.equal(h.run("XP.languageDirty"), true);
    assert.equal(h.run("XP.languageNoticeKind"), "err");
    assert.ok(h.run("XP.languageNotice").length > 0);
    assert.ok(h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "err"));
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "ok"));
    assert.equal(h.events.length, events);
    assert.deepEqual(h.calls.slice(calls).map(c => [c.method, c.route]), failure === "write" ? [["PATCH", "/settings/language"]] : [["PATCH", "/settings/language"], ["GET", "/settings/language"]]);
    h.override = null;
    assert.equal(await h.run("ACT['xp-language-save']()"), true);
    assert.equal(h.defaultLanguage, "zh-TW");
    assert.equal(h.run("I18n.defaultLocale"), "zh-TW");
    assert.equal(h.run("XP.languageDirty"), false);
    assertLanguageLock(h, false);
  });
});

test("late language refresh successes and errors cannot overwrite a newer refresh or confirmed save", async t => {
  for (const newer of ["refresh", "save"]) for (const outcome of ["success", "error"]) await t.test(`${newer}, stale ${outcome}`, async () => {
    const h = await languageHarness({ authenticated: true });
    const pending = deferred();
    h.override = (method, route) => method === "GET" && route === "/settings/language" ? pending.promise : undefined;
    const old = h.run("ACT['xp-language-refresh']()");
    assert.equal(h.run("XP.languageLoading"), true);
    h.override = null;
    if (newer === "refresh") { h.defaultLanguage = "en"; await h.run("ACT['xp-language-refresh']()"); }
    else { languageDraft(h, "en"); assert.equal(await h.run("ACT['xp-language-save']()"), true); }
    assert.equal(h.run("XP.languageLoading"), false);
    const notice = h.run("XP.languageNotice"), events = h.events.length, actions = h.actions.length, calls = h.calls.length;
    if (outcome === "success") pending.resolve({ default_language: "zh-TW" });
    else pending.reject(new Error("test stale language read failed"));
    await old;
    assert.equal(h.run("I18n.defaultLocale"), "en");
    assert.equal(h.run("I18n.locale"), "en");
    assert.equal(h.run("XP.languageDraft"), "en");
    assert.equal(h.elements.get("#server-default-language").value, "en");
    assert.equal(h.run("XP.languageDirty"), false);
    assert.equal(h.run("XP.languageLoading"), false);
    assert.equal(h.run("XP.languageNotice"), notice);
    assert.equal(h.run("XP.languageNoticeKind"), "info");
    assert.equal(h.events.length, events);
    assert.equal(h.actions.length, actions);
    assert.equal(h.calls.length, calls);
  });
});

test("language refresh preserves dirty drafts edited before or during the read", async t => {
  for (const timing of ["before", "during"]) await t.test(timing, async () => {
    const h = await languageHarness({ authenticated: true });
    const pending = deferred();
    h.override = (method, route) => method === "GET" && route === "/settings/language" ? pending.promise : undefined;
    if (timing === "before") languageDraft(h, "zh-TW");
    const read = h.run("ACT['xp-language-refresh']()");
    if (timing === "during") languageDraft(h, "zh-TW");
    const editSeq = h.run("XP.languageEditSeq");
    assert.equal(h.run("XP.languageDirty"), true);
    pending.resolve({ default_language: "en" }); await read;
    assert.equal(h.run("I18n.defaultLocale"), "en", "public confirmed default may refresh independently of the draft");
    assert.equal(h.run("I18n.locale"), "en");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    assert.equal(h.elements.get("#server-default-language").value, "zh-TW");
    assert.equal(h.run("XP.languageDirty"), true);
    assert.equal(h.run("XP.languageEditSeq"), editSeq);
    assert.equal(h.run("XP.languageLoading"), false);
    assert.equal(writes(h).length, 0);
  });
});

test("language save 401 at either PATCH or confirmation locks the session and prevents further writes", async t => {
  for (const phase of ["PATCH", "GET"]) await t.test(phase, async () => {
    const h = await languageHarness({ authenticated: true });
    languageDraft(h, "zh-TW");
    const epoch = h.run("XP.epoch"), actionStart = h.actions.length, calls = h.calls.length;
    h.override = (method, route) => {
      if (route !== "/settings/language") return;
      if (method === phase) throw Object.assign(new Error("test expired language session"), { status: 401 });
      if (method === "PATCH") return { default_language: "zh-TW" };
    };
    assert.equal(await h.run("ACT['xp-language-save']()"), false);
    assert.equal(h.run("settingsAdmin()"), false);
    assert.equal(h.run("SETTINGS.session.authenticated"), false);
    assert.equal(h.run("XP.authenticated"), false);
    assert.ok(h.run("XP.epoch") > epoch);
    assertLanguageLock(h, false, false);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN");
    assert.equal(h.run("I18n.locale"), "zh-CN");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    assert.equal(h.run("XP.languageDirty"), true);
    assert.equal(h.run("XP.languageNoticeKind"), "err");
    assert.match(h.run("XP.languageNotice"), /管理员会话已失效/);
    assert.ok(h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "err"));
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "ok"));
    assert.deepEqual(h.calls.slice(calls).map(c => [c.method, c.route]), phase === "PATCH" ? [["PATCH", "/settings/language"]] : [["PATCH", "/settings/language"], ["GET", "/settings/language"]]);
    const count = h.calls.length;
    assert.equal(await h.run("ACT['xp-language-save']()"), false);
    h.run("CHG['xp-default-language']({value:'en'})");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    h.input("ui-language-preference", "en");
    h.run("CHG['xp-language-preference']($('#ui-language-preference'))");
    assert.equal(h.run("I18n.locale"), "en", "locking administration must not block local preferences");
    assert.equal(h.calls.length, count);
  });
});

test("session changes during either language save phase discard old results even after reauthentication", async t => {
  for (const phase of ["PATCH", "GET"]) for (const change of ["logout", "expired", "reauthenticate"]) await t.test(`${phase}, ${change}`, async () => {
    const h = await languageHarness({ authenticated: true });
    languageDraft(h, "zh-TW");
    const patch = deferred(), read = deferred(), readStarted = deferred();
    h.override = (method, route) => {
      if (route !== "/settings/language") return;
      if (method === "PATCH") return patch.promise;
      if (method === "GET") { readStarted.resolve(); return read.promise; }
    };
    const epoch = h.run("XP.epoch"), authSeq = h.run("SETTINGS.authSeq");
    const save = h.run("ACT['xp-language-save']()");
    if (phase === "GET") { patch.resolve({ default_language: "zh-TW" }); await readStarted.promise; }
    if (change === "logout") await h.run("settingsLogout()");
    if (change === "expired") { h.session.authenticated = false; await h.run("settingsRefreshSession()"); }
    if (change === "reauthenticate") {
      h.input("settings-password", "test-password-only");
      assert.equal(await h.run("settingsAuthenticate()"), true);
      assert.equal(h.run("XP.epoch"), epoch, "reauthentication must also invalidate via authSeq, without requiring logout");
      assert.ok(h.run("SETTINGS.authSeq") > authSeq);
    }
    const authenticated = change === "reauthenticate";
    assert.equal(h.run("settingsAdmin()"), authenticated);
    assertLanguageLock(h, true, authenticated);
    const count = h.calls.length, actionStart = h.actions.length, events = h.events.length;
    assert.equal(await h.run("ACT['xp-language-save']()"), false);
    if (phase === "PATCH") patch.resolve({ default_language: "zh-TW" });
    else read.resolve({ default_language: "zh-TW" });
    assert.equal(await save, false);
    assert.equal(h.calls.length, count, "invalidated PATCH must not start a confirmation GET");
    assertLanguageLock(h, false, authenticated);
    assert.equal(h.run("I18n.defaultLocale"), "zh-CN");
    assert.equal(h.run("I18n.locale"), "zh-CN");
    assert.equal(h.run("XP.languageDraft"), "zh-TW");
    assert.equal(h.run("XP.languageDirty"), true);
    assert.equal(h.run("XP.languageNoticeKind"), "warn");
    assert.match(h.run("XP.languageNotice"), /会话已变化.*保存结果未确认/);
    assert.ok(!h.actions.slice(actionStart).some(a => a[0] === "toast" && a[2] === "ok"));
    assert.equal(h.events.length, events);
  });
});

test("language changes repaint cached library and audit views without remounting or requesting data", async t => {
  for (const route of ["library", "audit"]) await t.test(route, () => {
    const h = harness();
    h.run(fs.readFileSync(path.join(assets, "i18n-features.js"), "utf8"));
    h.run(assetSource("library-browser.js"));
    h.run(`S.view=${JSON.stringify(route)}; S.search='keep'; S.sel.add('selected');
      S.play={node_id:'playing',position:42}; S.nodeQueue.playing=[{id:'queued'}];
      S.auditFilter='settings.update'; S.audit=[{action:'settings.update',actor:'keep',target:'cached-target',at:1,result:'ok'}];
      LB.request=7; lbFrame().query.page=2; lbFrame().query.q='keep';
      LB.page={page:2,page_size:24,total:25,total_tracks:25,items:[{kind:'album',name:'Cached album',value:'Cached album',artist:'Keep artist',track_count:1}]};`);
    const view = h.elements.get("#view");
    view.innerHTML = h.run(route === "library" ? "shellLibraryBrowser()" : "shellAudit()");
    if (route === "library") mountLibraryIsland(h);
    // The flat mock cannot resolve class selectors; supply just the audit title.
    const title = h.input("language-audit-title", ""); h.elements.set("#view .sec-title", title);
    const originalHTML = view.innerHTML;
    Object.defineProperty(view, "innerHTML", { get: () => originalHTML, set() { assert.fail("language changes must not remount #view"); } });
    const state = h.run("JSON.stringify([S,lbState().frames.map(frame=>frame.query),LB.page,LB.request,LB.busy,LB.error,LB.searchTimer])"), page = h.run("LB.page"), calls = h.calls.length, actions = h.actions.length;
    for (const locale of ["en", "zh-TW", "zh-CN"]) {
      h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
      assert.equal(h.elements.get("#view"), view);
      assert.equal(h.run("JSON.stringify([S,lbState().frames.map(frame=>frame.query),LB.page,LB.request,LB.busy,LB.error,LB.searchTimer])"), state);
      assert.equal(h.run("LB.page"), page);
      assert.equal(h.run("S.sel.has('selected')"), true);
      if (route === "library") {
        assert.ok(h.elements.get("#lb-header").innerHTML.includes(h.run(`lbT("libTab" + S.libTab[0].toUpperCase() + S.libTab.slice(1))`)), "the header names the current view, not the 音乐库 container");
        assert.match(h.elements.get("#lb-body").innerHTML, /Cached album/);
        assert.match(h.elements.get("#lb-pages").innerHTML, /data-offset="0"/);
      } else {
        assert.ok(title.innerHTML.includes(h.run("appT('m068')")));
        assert.match(h.elements.get("#au-chips").innerHTML, /class="chip active" data-act="audit-filter" data-f="settings.update"/);
        assert.match(h.elements.get("#au-table").innerHTML, /cached-target/);
      }
      assert.equal(h.calls.length, calls, "cached language paints must not even issue GETs");
      assert.equal(h.actions.length, actions, "no navigation, playback or action replay");
    }
  });
});

test("experience delegates settings translation inside the existing view/onboarding preservation boundary", () => {
  const h = harness(), view = h.elements.get("#view"), root = onboarding(h);
  h.run(`setView('settings'); SETTINGS.section='about'; S.search='unsaved filter'; S.sel.add('keep');
    window.languagePaints=[];
    const preserveForLanguageTest=experiencePreserveForms;
    experiencePreserveForms=(roots,paint)=>{ window.languageRoots=roots; languagePaints.push('preserve'); preserveForLanguageTest(roots,paint); languagePaints.push('restored'); };
    const settingsForLanguageTest=settingsLanguageChanged;
    settingsLanguageChanged=()=>{ languagePaints.push('settings'); if (SETTINGS.section==='about') terminalCenterLanguageChanged(); };
    function terminalCenterLanguageChanged() { languagePaints.push('terminal'); }
    const onboardingForLanguageTest=experiencePaintOnboarding;
    experiencePaintOnboarding=()=>{ languagePaints.push('onboarding'); onboardingForLanguageTest(); };`);
  h.actions.length = 0;
  Object.defineProperty(view, "innerHTML", { set() { assert.fail("settings translation must retain #view"); } });
  h.run("I18n.setPreference('en')");
  assert.deepEqual(Array.from(h.run("languageRoots")), [view, root]);
  assert.deepEqual(Array.from(h.run("languagePaints")), ["preserve", "settings", "terminal", "onboarding", "restored"]);
  assert.equal(h.run("S.view"), "settings"); assert.equal(h.run("SETTINGS.section"), "about");
  assert.equal(h.run("S.search"), "unsaved filter");
  assert.equal(h.run("S.sel.has('keep')"), true);
  assert.equal(h.elements.get("#sidebar").getAttribute("aria-label"), h.run("settingsT('主导航')"));
  assert.match(h.elements.get("#nav").innerHTML, /Devices/, "the devices group repaints with the sidebar");
  assert.equal(h.elements.get("#xp-settings-label").textContent, "Settings", "the topbar settings entry follows the language");
  assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
});

test("form preservation keeps original controls, files, notices and selection while translating attributes", () => {
  const h = harness(); h.run("I18n.setPreference('en')");
  const root = h.elements.get("#view");
  const control = (id, tag, type, value) => Object.assign(h.input(id, value), { id, tagName: tag, type, readOnly: false });
  const text = control("draft", "INPUT", "text", "unsaved name");
  text.setAttribute("title", "stale title"); text.selectionStart = 2; text.selectionEnd = 8; text.selectionDirection = "backward";
  text.setSelectionRange = (...range) => { text.restoredSelection = range; };
  const select = control("choice", "SELECT", "select-one", "keep");
  const check = control("check", "INPUT", "checkbox", "on"); check.checked = true;
  const file = control("settings-restore-file", "INPUT", "file", "C:\\fakepath\\backup.json");
  const files = [{ name: "backup.json", size: 12, text() { assert.fail("translation must not read the backup"); } }]; file.files = files;
  Object.defineProperty(file, "value", { get: () => "C:\\fakepath\\backup.json", set() { assert.fail("file input value must not be assigned"); } });
  const note = h.input("settings-restore-file-note", "");
  const notice = h.input("pending-error", ""); notice.id = "pending-error"; notice.innerHTML = "existing error";
  const originals = [text, select, check, file]; let controls = originals.slice(), notices = [notice];
  // Only model the replacement/selection surface used by experiencePreserveForms.
  root.contains = el => controls.includes(el);
  root.querySelectorAll = selector => selector === "input, select, textarea" ? controls : selector.includes("[role=") || selector === "[id]" ? notices : [];
  Object.defineProperty(text, "isConnected", { get: () => controls.includes(text) }); text.focus();
  h.document.paintLanguageForms = () => {
    controls = originals.map((old, index) => {
      const next = control("fresh-" + index, old.tagName, old.type, "default"); next.id = old.id;
      next.setAttribute("aria-label", "Translated control"); next.setAttribute("placeholder", "Translated placeholder");
      next.disabled = old === check; next.readOnly = old === text;
      if (old === select) next.innerHTML = '<option value="keep">Keep selection</option>';
      next.replaceWith = el => { controls[index] = el; };
      return next;
    });
    notices = [{ id: notice.id, replaceWith: el => { notices[0] = el; } }];
    h.run("window.scrollY=900");
  };
  h.run("window.scrollX=12; window.scrollY=34; window.scrollTo=(x,y)=>{window.scrollX=x;window.scrollY=y;}; experiencePreserveForms([null,$('#view')],document.paintLanguageForms)");
  assert.deepEqual(controls, originals); assert.equal(notices[0], notice);
  assert.equal(text.value, "unsaved name"); assert.equal(select.value, "keep"); assert.equal(check.checked, true);
  assert.equal(file.files, files); assert.match(note.textContent, /backup.json/);
  assert.equal(text.getAttribute("aria-label"), "Translated control");
  assert.equal(text.getAttribute("placeholder"), "Translated placeholder"); assert.equal(text.hasAttribute("title"), false);
  assert.equal(text.readOnly, true); assert.equal(check.disabled, true);
  assert.match(select.innerHTML, /Keep selection/);
  assert.equal(h.document.activeElement, text); assert.deepEqual(text.restoredSelection, [2, 8, "backward"]);
  assert.equal(h.run("window.scrollX"), 12); assert.equal(h.run("window.scrollY"), 34);
  assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
});

// A structural stub, not an HTML parser: model only child moves and selectors
// needed by settingsLanguageChanged. Real browser DOM identity is tested separately.
function languageTree(selector, children = []) {
  const node = { selector, children: [], dataset: {}, innerHTML: "", textContent: "",
    get childNodes() { return this.children; },
    querySelector(s) { return this.children.find(child => child.selector === s) || this.children.map(child => child.querySelector(s)).find(Boolean) || null; },
    querySelectorAll(s) {
      const out = [];
      const walk = n => { for (const child of n.children) { if (child.selector === s) out.push(child); walk(child); } };
      walk(this); return out;
    },
    setAttribute(name, value) { this[name] = value; },
    replaceWith(next) {
      assert.ok(next, "replacement must exist");
      const parent = this.parentElement;
      if (next.parentElement) next.parentElement.children.splice(next.parentElement.children.indexOf(next), 1);
      parent.children.splice(parent.children.indexOf(this), 1, next); next.parentElement = parent; this.parentElement = null;
    },
    replaceChildren(...next) {
      for (const child of this.children) child.parentElement = null;
      this.children = [];
      for (const child of next) {
        if (child.parentElement) child.parentElement.children.splice(child.parentElement.children.indexOf(child), 1);
        child.parentElement = this; this.children.push(child);
      }
    }
  };
  node.replaceChildren(...children); return node;
}

test("settings translation retains embedded async roots and repaints cached maintenance and about", async t => {
  for (const section of ["profile", "maintenance", "about"]) await t.test(section, async () => {
    const h = harness();
    h.run(`S.view='settings'; SETTINGS.section=${JSON.stringify(section)}; SETTINGS.epoch=11; SETTINGS.refreshSeq=4;
      SETTINGS.session={authenticated:true}; SETTINGS.busy.add('maintenance');
      S.license={status:'none',builtin_seats:3}; S.keys=[]; S.apps=[]; S.boms=[];
      S.upd.server={state:'idle',current:'1.2.3',latest:'1.2.4'};
      SETTINGS.maintenance={counts:{tracks:17,mounts:2,playlists:3,history:4,covers:5,audit:6}};`);
    const fixture = () => {
      const content = section === "profile" ? [languageTree("#settings-profile-content")]
        : section === "maintenance" ? [languageTree("#settings-maintenance-counts")]
          // 关于我们按真实拼装顺序摆六个子节点：介绍、连接、验签说明、许可证网格、横幅、免责声明，
          // 语言切换按 children[3] 保留许可证网格，夹具若错位就会漏掉这条保留路径。
          : [languageTree("product", [languageTree("update", [languageTree("#upd-body", [languageTree("#upd-server")])])]), languageTree("#connect-card", [languageTree("#connect-body")]), languageTree("note"), languageTree("grid", [languageTree("#lic-card"), languageTree("#gpg-card")]), languageTree("banner"), languageTree("disclaimer")];
      return languageTree("#settings-page", [languageTree(".page-head"), languageTree("#settings-admin"), languageTree(".settings-anchors"), languageTree(".settings-section-heading"), languageTree("#settings-content-" + section, content)]);
    };
    const page = fixture(), query = h.document.querySelector, queryAll = h.document.querySelectorAll;
    const strip = selector => selector.startsWith("#settings-page ") ? selector.slice("#settings-page ".length) : null;
    h.document.querySelector = selector => { if (selector === "#settings-page") return page; return page.querySelector(selector.replace(/^#settings-page /, "")) || query(selector); };
    h.document.querySelectorAll = selector => { const inner = strip(selector); if (inner === null) return queryAll(selector); const node = page.querySelector(inner); return node ? [node] : []; };
    const retainedIDs = section === "maintenance" ? [] : section === "about" ? ["#lic-card", "#gpg-card", "#upd-body", "#upd-server"] : [];
    const retained = retainedIDs.map(id => page.querySelector(id));
    const admin = page.querySelector("#settings-admin"), content = page.querySelector("#settings-content-" + section);
    const snapshot = h.run("JSON.stringify([S,SETTINGS.epoch,SETTINGS.refreshSeq,SETTINGS.session,Array.from(SETTINGS.busy),SETTINGS.maintenance])");
    for (const locale of ["en", "zh-TW", "zh-CN"]) {
      const oldHeading = page.querySelector(".page-head"), oldSectionHeading = page.querySelector(".settings-section-heading");
      let next;
      h.document.createElement = tag => { assert.equal(tag, "div"); next = fixture(); return next; };
      h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
      assert.ok(next.innerHTML.includes(h.run("settingsT('刷新状态')")), "real shell is generated in the selected language");
      assert.notEqual(page.querySelector(".page-head"), oldHeading);
      assert.notEqual(page.querySelector(".settings-section-heading"), oldSectionHeading);
      assert.equal(page.querySelector("#settings-content-" + section), content);
      assert.equal(page.querySelector("#settings-admin"), admin);
      assert.equal(admin["aria-label"], h.run("settingsT('管理员解锁')"));
      for (const [index, id] of retainedIDs.entries()) assert.equal(page.querySelector(id), retained[index], id + " must survive a language repaint");
      const painted = section === "maintenance" ? page.querySelector("#settings-maintenance-counts").innerHTML : section === "about" ? page.querySelector("#upd-server").innerHTML : section === "profile" ? page.querySelector("#settings-profile-content").innerHTML : retained[0].innerHTML;
      const label = section === "maintenance" ? h.run("settingsT('音乐源')") : section === "about" ? "1.2.3" : h.run("appT('m375')");
      if (section !== "profile") assert.ok(painted.includes(label), "cached content must be painted, not just the headings");
      if (section === "profile") {
        assert.equal(page.querySelector("#connect-card"), null, "the connect card is not part of the profile section");
        assert.ok(page.querySelector("#settings-profile-content"), "the administrator profile card is rebuilt too");
      }
      if (section === "maintenance") { assert.match(painted, />2</); assert.match(painted, />17</); }
      if (section === "about") {
        assert.ok(page.querySelector("#connect-card"), "the connect card stays in the about section after a language repaint");
        assert.ok(page.querySelector("#connect-body").innerHTML.includes(h.run("settingsT('重新读取接入地址')")), "cached connect content must be painted in the new language");
        assert.match(page.querySelector("#upd-server").innerHTML, /1\.2\.3/);
        assert.ok(page.querySelector("#lic-card").innerHTML.includes(h.run("appT('m430')")), "the merged licensing card repaints from cache inside about");
      }
      assert.equal(h.run("JSON.stringify([S,SETTINGS.epoch,SETTINGS.refreshSeq,SETTINGS.session,Array.from(SETTINGS.busy),SETTINGS.maintenance])"), snapshot);
      assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
    }
    if (!retained.length) return;
    const pending = deferred(), target = retained[0];
    const response = pending.promise.then(value => { target.innerHTML = value; });
    h.run("I18n.setPreference('en')"); pending.resolve("late response"); await response;
    assert.equal(page.querySelector(retainedIDs[0]), target);
    assert.equal(page.querySelector(retainedIDs[0]).innerHTML, "late response");
    assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
  });
});

test("experience stays eager while the terminal workspace moved to the lazy bundle", () => {
  const html = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(html.indexOf('src="/settings-kernel.js"') < html.indexOf('src="/experience.js"'), "阶段 D2b-2: only the settings kernel is eager; the console joins the lazy admin bundle");
  assert.ok(html.indexOf('src="/experience.js"') < html.indexOf('src="/play-access.js"'), "the boot chain keeps experience before the pairing gate");
  assert.ok(!html.includes('src="/terminal-center.js"'), "阶段 D2b: terminal-center loads lazily via LAZY_BUNDLES");
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /const LAZY_BUNDLES = \{[^}]*terminal-center\.js/, "the manifest owns the retired shell entry");
  assert.match(html, /id="onboarding-root"/); assert.match(html, /aria-controls="sidebar" aria-expanded="false"/);
});

test("album groups use the server group artist and keep localized various artists out of identities", () => {
  const h = harness();
  h.run(`S.tracks = [
    { artist: '孙露', album_artist: '', album_group_artist: 'Various Artists', album: 'HIFI试音极品1·完美女声精选', duration_ms: 1 },
    { artist: '陈瑞', album_artist: '', album_group_artist: 'Various Artists', album: 'HIFI试音极品1·完美女声精选', duration_ms: 1 },
    { artist: '群星', album_artist: 'Various Artists', album_group_artist: '', album: 'Legacy Compilation', duration_ms: 1 },
    { artist: '群星', album_artist: 'Various Artists', album_group_artist: '', album: 'Legacy Compilation', duration_ms: 1 },
    { artist: '甲', album_artist: '甲', album_group_artist: '甲', album: '同名专辑', duration_ms: 1 },
    { artist: '乙', album_artist: '乙', album_group_artist: '乙', album: '同名专辑', duration_ms: 1 },
    { artist: '无专辑', album: '', duration_ms: 1 }
  ];`);
  const groups = JSON.parse(h.run("JSON.stringify(albumGroups().filter(g => g.album).map(g => [g.artist, g.album, g.tracks.length]))"));
  assert.deepEqual(groups, [
    ["Various Artists", "HIFI试音极品1·完美女声精选", 2],
    ["Various Artists", "Legacy Compilation", 2],
    ["乙", "同名专辑", 1],
    ["甲", "同名专辑", 1]
  ].sort((a, b) => String(a[0]).localeCompare(String(b[0]), "zh") || String(a[1]).localeCompare(String(b[1]), "zh")));
  assert.equal(h.run("ovLibAlbumCount(S.tracks)"), 4);
  assert.equal(h.run("albumKey(albumGroups().find(g => g.album === 'HIFI试音极品1·完美女声精选'))"), JSON.stringify(["Various Artists", "HIFI试音极品1·完美女声精选"]));
  assert.equal(h.run("artistLabel('Various Artists')"), "群星");
  assert.match(h.run("ovAlbumCard(albumGroups().find(g => g.album === 'HIFI试音极品1·完美女声精选'))"), /data-name="Various Artists"[^>]*>群星<\/button>/);
  h.run("I18n.setPreference('en')");
  assert.equal(h.run("artistLabel('Various Artists')"), "Various Artists");
  assert.equal(h.run("albumKey(albumGroups().find(g => g.album === 'HIFI试音极品1·完美女声精选'))"), JSON.stringify(["Various Artists", "HIFI试音极品1·完美女声精选"]));
});

test("new albums render from the lightweight server feed capped at 45", () => {
  const h = harness();
  h.run(`OV.loaded = true; OV.newAlbumsError = false; OV.newAlbumsUnknown = 1;
    OV.newAlbums = [
      { artist: 'B', album: 'Newest', cover_hash: 'c2', track_count: 1, decodable_count: 1, year: 2020, genre: 'Pop', added_at: 200 },
      { artist: 'C', album: 'Mixed', cover_hash: '', track_count: 2, decodable_count: 1, year: 0, genre: '', added_at: 150 },
      { artist: 'A', album: 'Old', cover_hash: 'c1', track_count: 3, decodable_count: 0, year: 1999, genre: 'Rock; Pop', added_at: 100 }
    ];`);
  const rows = JSON.parse(h.run("JSON.stringify(ovAddedAlbumsFromServer().map(x => [x.g.album, x.added, x.g.tracks.length, x.g.tracks.some(t => t.decodable)]))"));
  // The server list is already newest-first; the adapter keeps that order and
  // rebuilds the group shape ovAlbumCard needs (track count, decodability).
  assert.deepEqual(rows, [["Newest", 200, 1, true], ["Mixed", 150, 2, true], ["Old", 100, 3, false]]);
  const meta = JSON.parse(h.run("(() => { const g = ovAddedAlbumsFromServer()[2].g; return JSON.stringify([albumCoverHash(g), albumGroupMeta(g).year, albumGroupMeta(g).genres]); })()"));
  assert.deepEqual(meta, ["c1", 1999, ["Rock", "Pop"]]);
  assert.equal(h.run("NEW_ALBUM_LIMIT"), 45);
  assert.doesNotMatch(h.run("ovAlbumCard(ovAddedAlbumsFromServer()[0].g, { time: 200 })"), /album-push[^>]*disabled/, "a decodable synthetic group is playable");
  assert.match(h.run("ovAlbumCard(ovAddedAlbumsFromServer()[2].g, { time: 100 })"), /album-push[^>]*disabled/, "an undecodable group stays unplayable");
});
const REACHABLE = "http://192.168.0.16:8080";
function wizardHarness(probe = {}) {
  const h = harness();
  h.override = (method, route) => {
    if (method !== "POST") return;
    if (route === "/nodes/ssh/probe") return { fingerprint: "SHA256:test", hostname: "pi-test", arch: "aarch64", os_release: "Debian GNU/Linux 12", sudo: "passwordless", user: "pi", server_url: REACHABLE, ...probe };
    if (route === "/nodes/token") return { token: "tok-1", expires_at: Math.floor(Date.now() / 1000) + 1800, server_url: REACHABLE };
    if (route === "/nodes/ssh/install") return { job_id: "job-1" };
    if (route === "/nodes/ssh/jobs/job-1") return { job_id: "job-1", state: "running", steps: [] };
  };
  h.post = route => h.calls.filter(c => c.method === "POST" && c.route === route).pop();
  h.sshForm = () => {
    h.run("WZ.alias='书房'; renderWizard()");
    h.input("wz-ssh-host", "192.168.0.123"); h.input("wz-ssh-port", "22"); h.input("wz-ssh-user", "pi");
    h.input("wz-ssh-pass", "credential-under-test-only");
  };
  return h;
}

test("SSH wizard installs from the address the terminal can reach, never the loopback console origin", async () => {
  const h = wizardHarness();
  h.sshForm();
  assert.match(h.run("wzStep1()"), /id="wz-server"[^>]*value="http:\/\/localhost"/, "untouched field still shows the console origin");
  await h.run("wzSshProbe()");
  assert.equal(h.run("WZ.serverURL"), REACHABLE, "probe answer is adopted while untouched");
  assert.equal(h.run("WZ.serverAuto"), true);
  assert.match(h.run("wzStep1()"), new RegExp('id="wz-server"[^>]*value="' + REACHABLE.replace(/\./g, "\.") + '"'));
  await h.run("wzSshInstall()");
  assert.equal(h.post("/nodes/ssh/install").body.server_url, REACHABLE);
  assert.equal(h.run("WZ.step"), 2);
});

test("a finished install names the authorization gate before the terminal joins convergence", async () => {
  const h = wizardHarness();
  h.run(`WZ.nodeId=''; WZ.job={state:'done',steps:[{name:'connect',state:'done'},{name:'download',state:'done'},{name:'install',state:'done'},{name:'verify',state:'done'}],awaiting_authorization:true}`);
  const gated = h.run("sshProgressHtml()");
  assert.match(gated, /banner warn/);
  assert.match(gated, /终端已装好，待授权后才参与收敛/);
  // The node id is not known until the token is redeemed, so the entry falls back to
  // the terminal list that offers the very same authorize act.
  assert.match(gated, /data-act="nav" data-view="nodes"/);
  assert.doesNotMatch(gated, /data-act="wz-auth"/);
  h.run("WZ.nodeId='n-7'");
  assert.match(h.run("sshProgressHtml()"), /data-act="wz-auth" data-id="n-7"/);
  // An authorized (or still running) job gets no extra warning at all.
  h.run("WZ.job={state:'done',steps:[],awaiting_authorization:false}");
  assert.doesNotMatch(h.run("sshProgressHtml()"), /待授权后才参与收敛/);
  h.run("WZ.job={state:'running',steps:[{name:'install',state:'running'}]}");
  assert.doesNotMatch(h.run("sshProgressHtml()"), /banner warn/);
  h.run("WZ.job={state:'done',steps:[],awaiting_authorization:true}; I18n.setPreference('en')");
  assert.match(h.run("sshProgressHtml()"), /installed; it joins convergence only once authorized/);
});

test("a hand-edited server address survives re-probing and wins over the derived suggestion", async () => {
  const h = wizardHarness();
  h.sshForm();
  h.input("wz-server", "http://10.0.0.5:8080");
  await h.run("wzSshProbe()");
  assert.equal(h.run("WZ.serverURL"), "http://10.0.0.5:8080");
  assert.equal(h.run("WZ.serverAuto"), false);
  await h.run("wzSshInstall()");
  assert.equal(h.post("/nodes/ssh/install").body.server_url, "http://10.0.0.5:8080");
  h.run("WZ.sshInfo=null; WZ.step=1; renderWizard()");
  h.input("wz-ssh-host", "192.168.0.123"); h.input("wz-ssh-user", "pi"); h.input("wz-ssh-pass", "credential-under-test-only");
  await h.run("wzSshProbe()");
  assert.equal(h.run("WZ.serverURL"), "http://10.0.0.5:8080", "re-probe must not discard the operator's value");
  h.run("WZ.step=1; renderWizard()");
  assert.equal(h.run("WZ.serverURL"), "http://10.0.0.5:8080", "re-rendering step one must keep the typed address");
  assert.match(h.run("wzStep1()"), /value="http:\/\/10\.0\.0\.5:8080"/);
});

test("the add-terminal wizard is SSH-only: no manual command path remains", () => {
  const h = wizardHarness();
  h.run("openWizard()");
  const step1 = h.run("wzStep1()");
  assert.doesNotMatch(step1, /wz-method|wz-arch|安装方式|手动命令/);
  assert.match(step1, /id="wz-ssh-host"/, "the SSH credential form is the only install path");
  assert.equal(h.run("ACT['wz-next'] === undefined && ACT['wz-method'] === undefined && ACT['wz-copy-cmd'] === undefined && ACT['wz-copy-token'] === undefined"), true);
  assert.equal(h.run("typeof installCmd"), "undefined");
  assert.equal(h.run("typeof ANDROID_APK"), "undefined");
  h.run("WZ.step = 2; WZ.token = 'tok-1'; WZ.job = { state: 'running', steps: [] }");
  const step2 = h.run("wzStep2()");
  assert.match(step2, /id="wz-prog"/);
  assert.doesNotMatch(step2, /cmd-box|token-box|wz-cmd|wz-token/, "step two no longer hands the operator a command or token to copy");
});

test("overlapping session refreshes join one read through the shared reader", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  h.calls.length = 0;
  await h.run("Promise.all([settingsRefreshSession(), settingsRefreshSession()])");
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 1, "the second refresh joins the in-flight read");
  await h.run("settingsRefreshSession()");
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 2, "after it settles the next refresh re-reads the server");
});

test("logout leaves the settings copy, the experience copy and the shared reader on one answer", async () => {
  const h = harness(profile(3)); h.admin(); await h.run("bootstrapExperience()");
  assert.equal(h.run("XP.authenticated"), true);
  await h.run("settingsLogout()");
  assert.equal(h.run("settingsAdmin()"), false);
  assert.equal(h.run("XP.authenticated"), false, "the experience copy flips with the settings copy");
  assert.equal((await h.run("readSession()")).authenticated, false, "and the shared reader reports the same state");
});
