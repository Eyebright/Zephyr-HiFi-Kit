"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
const css = fs.readFileSync(path.join(assets, "style.css"), "utf8");
const inlineBoot = (index.match(/<script>([\s\S]*?)<\/script>/) || [])[1];
const decode = (text) => String(text)
  .replace(/&quot;/g, '"').replace(/&#39;/g, "'")
  .replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");

function makeDOM() {
  let document;
  class Element {
    constructor(tag = "div", attrs = "") {
      this.tagName = tag.toUpperCase();
      this.children = [];
      this.parentElement = null;
      this.dataset = {};
      this.attributes = {};
      this.listeners = {};
      this.value = "";
      this.textContent = "";
      this.hidden = false;
      this.disabled = false;
      this.style = {};
      const classes = new Set();
      Object.defineProperty(this, "className", {
        get: () => [...classes].join(" "),
        set: (value) => {
          classes.clear();
          String(value).split(/\s+/).filter(Boolean).forEach((name) => classes.add(name));
        },
      });
      this.classList = {
        add: (...names) => names.forEach((name) => classes.add(name)),
        remove: (...names) => names.forEach((name) => classes.delete(name)),
        contains: (name) => classes.has(name),
        toggle: (name, force) => {
          const on = force === undefined ? !classes.has(name) : !!force;
          if (on) classes.add(name); else classes.delete(name);
          return on;
        },
      };
      for (const match of attrs.matchAll(/([^\s=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g)) {
        this.setAttribute(match[1], decode(match[2] ?? match[3] ?? match[4] ?? ""));
      }
    }
    setAttribute(name, value) {
      this.attributes[name] = String(value);
      if (name.startsWith("data-")) this.dataset[name.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(value);
      else if (name === "class") { this.className = String(value); this.classList.add(...String(value).split(/\s+/).filter(Boolean)); }
      else if (name === "disabled") this.disabled = true;
      else if (name === "hidden") this.hidden = true;
      else this[name] = String(value);
    }
    getAttribute(name) { return this.attributes[name] ?? null; }
    removeAttribute(name) { delete this.attributes[name]; delete this[name]; }
    addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }
    appendChild(child) { child.parentElement = this; this.children.push(child); return child; }
    append(...children) { children.forEach((child) => this.appendChild(child)); }
    replaceChildren(...children) { this.children.forEach((child) => { child.parentElement = null; }); this.children = []; this.append(...children); }
    get options() { return this.querySelectorAll("option"); }
    get innerHTML() { return this._html || ""; }
    set innerHTML(html) {
      this._html = String(html);
      this.replaceChildren();
      const stack = [this];
      for (const token of this._html.matchAll(/<!--[\s\S]*?-->|<![^>]*>|<\/?([\w-]+)\b([^>]*)>/g)) {
        if (!token[1]) continue;
        const tag = token[1].toLowerCase();
        if (token[0].startsWith("</")) {
          for (let i = stack.length - 1; i > 0; i--) {
            if (stack[i].tagName === tag.toUpperCase()) { stack.length = i; break; }
          }
        } else {
          const child = new Element(tag, token[2]);
          child.parentElement = stack[stack.length - 1];
          child.parentElement.children.push(child);
          if (!["input", "img", "br", "hr", "meta", "link", "source", "area", "wbr"].includes(tag) && !/\/\s*>$/.test(token[0])) stack.push(child);
        }
      }
    }
    matches(selector) {
      if (selector.startsWith("#")) return this.attributes.id === selector.slice(1);
      if (selector.startsWith(".")) return this.classList.contains(selector.slice(1));
      const attr = selector.match(/^(?:[\w-]+)?\[([^=\]]+)(?:=['"]?([^'"\]]+)['"]?)?\]$/);
      if (attr) {
        const tag = selector.match(/^([\w-]+)\[/);
        return (!tag || this.tagName === tag[1].toUpperCase()) && attr[1] in this.attributes &&
          (attr[2] === undefined || this.attributes[attr[1]] === attr[2]);
      }
      return this.tagName.toLowerCase() === selector;
    }
    querySelectorAll(selector) {
      const all = this.children.flatMap((child) => [child, ...child.querySelectorAll("*")]);
      if (selector === "*") return all;
      const parts = selector.split(/\s+(?![^[]*\])/);
      return all.filter((el) => {
        if (!el.matches(parts[parts.length - 1])) return false;
        let ancestor = el.parentElement;
        for (let i = parts.length - 2; i >= 0; i--) {
          while (ancestor && !ancestor.matches(parts[i])) ancestor = ancestor.parentElement;
          if (!ancestor) return false;
          ancestor = ancestor.parentElement;
        }
        return true;
      });
    }
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  }
  document = new Element("document");
  document.documentElement = new Element("html");
  document.title = "";
  document.activeElement = null;
  document.innerHTML = index;
  document.getElementById = (id) => document.querySelector("#" + id);
  document.createElement = (tag) => new Element(tag);
  return document;
}

function harness(nav, preset, search, fetch) {
  const document = makeDOM();
  if (typeof nav === "string") nav = { language: nav };
  const context = {
    console, URL, document,
    navigator: nav || {},
    location: { origin: "http://terminal.local", search: search || "" },
    confirm: () => true,
    fetch: fetch || (() => new Promise(() => {})),
    setTimeout: () => 1,
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
  };
  if (preset) context.__zephyrUiLocale = preset;
  context.window = context;
  vm.createContext(context);
  vm.runInContext(app, context);
  return {
    document,
    context,
    el: (id) => document.getElementById(id),
    run: (source) => vm.runInContext(source, context),
  };
}

// 阶段 D3 测试辅助：kiosk 面装载（?surface=kiosk），可选 fetch 探针。
function kioskHarness(nav, fetch) {
  return harness(nav, "", "?surface=kiosk", fetch);
}

function spyFetch(states = {}) {
  const calls = [];
  const fetch = (path, opt) => {
    calls.push({ path, method: opt.method, body: opt.body, headers: opt.headers || {} });
    const match = Object.keys(states).find((key) => path.endsWith(key));
    return Promise.resolve({
      ok: true, status: 200,
      json: async () => (match ? states[match] : {}),
    });
  };
  return { calls, fetch };
}

async function flush() {
  for (let i = 0; i < 30; i++) await Promise.resolve();
}

function click(el, target) {
  (el.listeners.click || []).forEach((fn) => fn({ target: target || el }));
}

function dispatch(el, type, value) {
  (el.listeners[type] || []).forEach((fn) => fn({ target: { value } }));
}

const baseIdentity = { allow_local: true, playing: false, play_protect: true, server_url: "http://server.local:8080" };
const basePlayback = {
  connected: true, playing: true, state: "playing", track_id: "track-a", title: "Track A",
  artist: "Artist", album: "Album", duration_ms: 180000, codec: "flac", rate: 48000,
  channels: 2, pts: 480000, buffer_ms: 250, volume: 70, device: "hw:1,0", alsa_device: "hw:1,0",
};
const baseQueue = {
  position: 0, updated_at: 1,
  tracks: [
    { track_id: "track-a", title: "Track A", artist: "Artist", album: "Album", duration_ms: 180000, cover_hash: "a".repeat(64), decodable: true },
    { track_id: "track-b", title: "<img src=x onerror=alert(1)>", artist: "Artist B", duration_ms: 200000, decodable: true },
  ],
};

function seed(h) {
  h.run(`lastIdentity = ${JSON.stringify(baseIdentity)}; lastPlayback = ${JSON.stringify(basePlayback)}; lastQueue = ${JSON.stringify(baseQueue)};`);
}

function strings(h) {
  return JSON.parse(h.run("JSON.stringify(UI_STRINGS)"));
}

const SIMPLIFIED_ONLY = new Set(Array.from(
  "时这实为设备显现连线声输暂进选录载数电网络发动开关调节检测试报错误专辑缓冲统资讯体组装启删确认请务员内温盘负运级软诊结败无当应仓该额个机构带适于预过单随环顺异闲读视协终记忆间绪"
));

test("escapes dynamic console text", () => {
  const h = harness();
  assert.equal(h.run(`esc('<img src=x onerror="alert(1)">')`), "&lt;img src=x onerror=&quot;alert(1)&quot;&gt;");
});

test("only accepts HTTP(S) content-addressed cover URLs", () => {
  const h = harness();
  assert.equal(h.run(`coverURL('http://server.local:8080', '${"a".repeat(64)}', 640)`), `http://server.local:8080/api/v1/covers/${"a".repeat(64)}/640`);
  assert.equal(h.run(`coverURL('javascript:alert(1)', '${"a".repeat(64)}', 640)`), "");
  assert.equal(h.run(`coverURL('http://server.local', '../secret', 640)`), "");
});

test("console exposes trilingual copy and detects language like the main console", () => {
  const all = strings(harness());
  const codes = ["zh-CN", "zh-TW", "en"];
  const keySets = codes.map((code) => Object.keys(all[code]).sort());
  assert.deepEqual(keySets[1], keySets[0], "zh-TW keys match zh-CN");
  assert.deepEqual(keySets[2], keySets[0], "en keys match zh-CN");
  for (const code of codes) {
    for (const [key, value] of Object.entries(all[code])) {
      assert.equal(typeof value, "string", `${code}.${key} is a string`);
      assert.ok(value.trim().length > 0, `${code}.${key} is not empty`);
    }
  }
  const placeholders = (code) => Object.fromEntries(Object.entries(all[code]).map(([key, value]) =>
    [key, [...String(value).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()]));
  assert.deepEqual(placeholders("zh-TW"), placeholders("zh-CN"));
  assert.deepEqual(placeholders("en"), placeholders("zh-CN"));

  const twSimplified = [];
  for (const [key, value] of Object.entries(all["zh-TW"])) {
    for (const ch of String(value)) {
      if (SIMPLIFIED_ONLY.has(ch)) twSimplified.push(`${key}:${ch}`);
    }
  }
  assert.deepEqual(twSimplified, [], "zh-TW has no simplified-only characters");
  assert.ok(!/[\u3400-\u9fff\uf900-\ufaff]/.test(Object.values(all.en).join("\n")), "en has no CJK characters");

  assert.equal(harness().run("UI_LANG"), "zh-CN");
  assert.equal(harness("fr-FR").run("UI_LANG"), "zh-CN");
  assert.equal(harness("zh-CN").run("UI_LANG"), "zh-CN");
  assert.equal(harness("zh-SG").run("UI_LANG"), "zh-CN");
  assert.equal(harness("zh-TW").run("UI_LANG"), "zh-TW");
  assert.equal(harness("zh-HK").run("UI_LANG"), "zh-TW");
  assert.equal(harness("zh-Hant").run("UI_LANG"), "zh-TW");
  assert.equal(harness("en").run("UI_LANG"), "en");
  assert.equal(harness("en-GB").run("UI_LANG"), "en");
  assert.equal(harness({ languages: ["fr-FR", "en-US", "zh-CN"] }).run("UI_LANG"), "en");
  assert.equal(harness({ languages: ["zh-Hant-TW", "en-US"] }).run("UI_LANG"), "zh-TW");
  assert.equal(harness({ language: "en-US", languages: ["zh-CN", "en-US"] }).run("UI_LANG"), "zh-CN");
  assert.equal(harness("en", "zh-TW").run("UI_LANG"), "zh-TW", "inline bootstrap preset wins");
  assert.equal(harness("en", "bogus").run("UI_LANG"), "en", "unknown preset falls back to navigator");

  const tw = harness("zh-TW");
  assert.equal(tw.run(`t("stRunning")`), "執行中");
  assert.equal(tw.run(`t("queuePosition", { pos: 1, total: 2, mode: t("modeShuffle") })`), "第 1 / 2 首 · 隨機播放");
  assert.match(tw.run(`t("confirmUpgrade", { scope: "全部可升級軟體套件" })`), /請勿斷電/);
  const en = harness("en");
  assert.equal(en.run(`t("nowPlaying")`), "Now playing");
  assert.equal(en.run(`t("queuePosition", { pos: 1, total: 2, mode: t("modeShuffle") })`), "Track 1 / 2 · Shuffle");
  assert.equal(en.run(`fmtUptime(90061)`), "1d 1h 1m");
  assert.equal(tw.run(`fmtUptime(90061)`), "1天 1時 1分");
});

test("index inline bootstrap sets html lang and locale before app scripts load", () => {
  assert.match(index, /<html lang="zh-CN">/);
  assert.ok(inlineBoot, "index carries the inline locale bootstrap");
  const boot = (nav) => {
    const documentElement = {};
    const window = {};
    vm.runInNewContext(inlineBoot, { navigator: nav, document: { documentElement }, window });
    return { lang: documentElement.lang, locale: window.__zephyrUiLocale };
  };
  assert.deepEqual(boot({ languages: ["zh-Hant-TW", "en-US"] }), { lang: "zh-TW", locale: "zh-TW" });
  assert.deepEqual(boot({ languages: ["fr-FR", "en-US"] }), { lang: "en", locale: "en" });
  assert.deepEqual(boot({ language: "en-GB" }), { lang: "en", locale: "en" });
  assert.deepEqual(boot({ languages: ["zh-SG"] }), { lang: "zh-CN", locale: "zh-CN" });
  assert.deepEqual(boot({ languages: ["zh-HK"] }), { lang: "zh-TW", locale: "zh-TW" });
  assert.deepEqual(boot({}), { lang: "zh-CN", locale: "zh-CN" });
});

test("every static data-i18n marker resolves in all three languages", () => {
  const markers = new Set();
  for (const match of index.matchAll(/data-i18n(?:-(?:title|aria-label|alt|placeholder|aria-description))?="([^"]+)"/g)) {
    markers.add(match[1]);
  }
  assert.ok(markers.size >= 40, "index carries the complete static dictionary surface");
  for (const [nav, code] of [["zh-CN", "zh-CN"], ["zh-TW", "zh-TW"], ["en", "en"]]) {
    const h = harness(nav);
    const dict = strings(h)[code];
    for (const key of markers) assert.ok(key in dict, `${code} dictionary has static key ${key}`);
    for (const el of h.document.querySelectorAll("[data-i18n]")) {
      const key = el.getAttribute("data-i18n");
      assert.equal(el.textContent, dict[key], `${code} text for ${key}`);
    }
    for (const attr of ["title", "placeholder", "aria-label", "aria-description", "alt"]) {
      for (const el of h.document.querySelectorAll("[data-i18n-" + attr + "]")) {
        const key = el.getAttribute("data-i18n-" + attr);
        assert.equal(el.getAttribute(attr), dict[key], `${code} ${attr} for ${key}`);
      }
    }
    assert.equal(h.document.documentElement.lang, code);
    assert.equal(h.document.title, dict.pageTitle);
  }
});

test("playback section is read-only and old interactive controls are gone", () => {
  const panelStart = index.indexOf('id="np-panel"');
  const panelEnd = index.indexOf("</section>", panelStart);
  assert.ok(panelStart > 0 && panelEnd > panelStart);
  const panel = index.slice(panelStart, panelEnd);
  assert.ok(!/<(button|input|select)\b/i.test(panel), "playback panel has no buttons, inputs or selects");
  for (const id of ["np-prev", "np-pause", "np-next", "np-stop", "np-seek", "np-volume", "np-device",
    "np-sleep", "np-sleep-hint", "np-sleep-state", "np-sleep-cancel", "np-history", "np-history-list", "np-queue-list"]) {
    assert.ok(!index.includes(`id="${id}"`), `removed control #${id}`);
  }
  for (const endpoint of ["playback/jump", "playback/sleep", "playback/history", "playback/seek", "playback/device"]) {
    assert.ok(!app.includes(endpoint), `removed endpoint ${endpoint}`);
  }
  const h = harness();
  for (const fn of ["renderSleep", "renderHistory", "npPost"]) {
    assert.equal(h.run(`typeof ${fn}`), "undefined", `${fn} removed`);
  }
  assert.ok(app.includes("local/api/playback"), "read-only playback still loads");
  assert.ok(app.includes("local/api/playback/queue"), "read-only queue telemetry still loads");
});

test("renders read-only playback telemetry", () => {
  const h = harness();
  seed(h);
  h.run("renderPlayback(lastPlayback)");
  assert.equal(h.el("np-title").textContent, "Track A");
  assert.equal(h.el("np-artist").textContent, "Artist");
  assert.equal(h.el("np-album").textContent, "Album");
  assert.equal(h.el("np-format").textContent, "FLAC · 48 kHz · 立体声");
  assert.equal(h.el("np-conn").textContent, "ZAT 已连接");
  assert.match(h.el("np-conn").className, /ok/);
  assert.equal(h.el("np-state").textContent, "播放中");
  assert.match(h.el("np-state").className, /on/);
  assert.ok(h.el("np-panel").classList.contains("playing"));
  assert.equal(h.el("np-pos").textContent, "0:10");
  assert.equal(h.el("np-dur").textContent, "3:00");
  assert.match(h.el("np-progress-fill").style.width, /^5\.55/);
  assert.equal(h.el("np-progress").getAttribute("aria-valuenow"), "6");
  assert.equal(h.el("np-buffer-ms").textContent, "250 ms");
  assert.equal(h.el("np-volume-val").textContent, "70%");
  assert.equal(h.el("np-output-val").textContent, "hw:1,0");
  assert.equal(h.el("audio-current").textContent, "当前输出：hw:1,0");

  h.run("renderPlayback(Object.assign({}, lastPlayback, { playing: false, state: 'paused' }))");
  assert.equal(h.el("np-state").textContent, "已暂停");
  assert.ok(!h.el("np-panel").classList.contains("playing"));
  h.run("renderPlayback({ connected: false, state: 'idle' })");
  assert.equal(h.el("np-conn").textContent, "ZAT 未连接");
  assert.equal(h.el("np-state").textContent, "空闲");
  assert.equal(h.el("np-title").textContent, "未连接");
});

test("renders queue position telemetry without interactive rows", () => {
  const h = harness();
  seed(h);
  h.run("renderQueue()");
  assert.equal(h.el("np-queue").textContent, "第 1 / 2 首 · 顺序播放");
  assert.equal(h.el("np-queue-list"), null);
  h.run(`lastQueue = Object.assign({}, lastQueue, { mode: "shuffle" }); renderQueue();`);
  assert.equal(h.el("np-queue").textContent, "第 1 / 2 首 · 随机播放");
  h.run(`lastQueue = Object.assign({}, lastQueue, { position: 1 }); renderQueue();`);
  assert.equal(h.el("np-queue").textContent, "第 2 / 2 首 · 随机播放");
  const en = harness("en");
  seed(en);
  en.run(`lastQueue = Object.assign({}, lastQueue, { mode: "loop_one", position: 1 }); renderQueue();`);
  assert.equal(en.el("np-queue").textContent, "Track 2 / 2 · Repeat one");
});

test("renders compatibility results and escapes details", () => {
  const h = harness();
  h.run(`renderCompatibility({status:'fail',flavor:'audio',checked_at:1700000000,checks:[
    {id:'os',name:'操作系统',status:'fail',current:'Fedora',expected:'Ubuntu 22.04/24.04',detail:'<script>alert(1)</script>'},
    {id:'arch',name:'架构',status:'pass',current:'armhf',expected:'amd64/arm64/armhf'}]})`);
  assert.equal(h.el("compat-status").textContent, "不通过");
  assert.match(h.el("compat-status").className, /bad/);
  assert.match(h.el("compat-summary").textContent, /音频包/);
  assert.equal(h.el("compat-checks").children.length, 2);
  assert.ok(!h.el("compat-checks").innerHTML.includes("<script>"));
  assert.ok(h.el("compat-checks").innerHTML.includes("&lt;script&gt;"));
  const en = harness("en");
  en.run(`renderCompatibility({status:'fail',flavor:'audio',checks:[{id:'os',name:'OS',status:'fail'}]})`);
  assert.equal(en.el("compat-status").textContent, "Fail");
  assert.match(en.el("compat-summary").textContent, /Audio package/);
});

test("backend gate errors and banners localize in all languages", () => {
  const zh = harness();
  assert.equal(zh.run(`localizeError("未连接到服务端 ZAT")`), "未连接到服务端 ZAT");
  assert.equal(zh.run(`localizeError("boom")`), "boom");
  const tw = harness("zh-TW");
  assert.equal(tw.run(`localizeError("未连接到服务端 ZAT")`), "未連線到伺服器 ZAT");
  assert.equal(tw.run(`localizeError("节点密钥仅对本机回环访问开放。")`), "節點金鑰僅對本機回環存取開放。");
  const en = harness("en");
  assert.equal(en.run(`localizeError("FR-3.10：终端正在播放，请先停止播放再升级")`), "FR-3.10: the terminal is playing; stop playback before upgrading");
  assert.equal(en.run(`localizeError("节点密钥仅对本机回环访问开放。")`), "The node secret is only available on loopback.");
  en.run(`lastIdentity = Object.assign({}, ${JSON.stringify(baseIdentity)}, { allow_local: false }); renderBanner();`);
  assert.equal(en.el("banner").hidden, false);
  assert.match(en.el("banner").textContent, /Local control is disabled/);
  en.run("lastIdentity.allow_local = true; renderBanner()");
  assert.equal(en.el("banner").hidden, true);
});

test("matches artwork to the current track and handles load failure", () => {
  const h = harness();
  seed(h);
  h.run("renderArtwork()");
  const image = h.el("np-cover");
  assert.equal(image.src, `http://server.local:8080/api/v1/covers/${"a".repeat(64)}/640`);
  assert.equal(image.hidden, true);
  image.onload();
  assert.equal(image.hidden, false);
  assert.equal(image.parentElement.classList.contains("has-cover"), true);
  image.onerror();
  assert.equal(image.hidden, true);
  h.run("lastPlayback.track_id = 'track-b'; renderArtwork()");
  assert.equal(image.hidden, true);
  assert.equal(image.getAttribute("src"), null);
});

test("lists all components and limits system-owned services to safe toggles", () => {
  const h = harness();
  h.run(`lastIdentity = ${JSON.stringify(baseIdentity)}; renderServices([
    {app_id:'mpd',name:'MPD',category:'dependency',installed:true,source:'system',running:true,enabled:true,unit:'mpd.service'},
    {app_id:'airplay',name:'<img src=x>',description:'<script>x</script>',installed:true,source:'server',running:false,enabled:false,unit:'shairport-sync.service'}])`);
  assert.equal(h.el("component-list").children.length, 2);
  assert.match(h.el("component-summary").textContent, /2 个已安装 · 1 个运行中 · 2 个组件/);
  const systemActions = h.el("component-list").children[0].querySelectorAll("button[data-act]");
  assert.deepEqual(systemActions.map((button) => button.dataset.act), ["disable"]);
  assert.ok(!h.el("component-list").innerHTML.includes("<img src=x>"));
  assert.ok(!h.el("component-list").innerHTML.includes("<script>x</script>"));
  h.run(`lastIdentity.playing = true; services = [
    {app_id:'mpd',name:'MPD',category:'dependency',installed:true,source:'system',running:true,enabled:true,unit:'mpd.service'}];
    renderIdentity(lastIdentity); renderServices(services)`);
  assert.equal(h.el("btn-add-svc").disabled, true);
  assert.equal(h.el("component-list").querySelector("button[data-act]").disabled, true);
  assert.equal(h.el("component-list").querySelector("button[data-act]").title, "当前策略不允许组件操作");
  const en = harness("en");
  en.run(`lastIdentity = ${JSON.stringify(baseIdentity)}; renderServices([
    {app_id:'mpd',name:'MPD',category:'dependency',installed:true,source:'system',running:true,enabled:true,unit:'mpd.service'}])`);
  assert.match(en.el("component-summary").textContent, /1 installed · 1 running · 1 components/);
});

test("renders ALSA failures and read-only device lists", () => {
  const h = harness();
  seed(h);
  h.run("renderDevices({available:false,devices:[],error:'permission denied'})");
  assert.match(h.el("dev-list").innerHTML, /ALSA 探测失败：permission denied/);
  assert.equal(h.el("dev-list").classList.contains("device-list"), true);
  h.run("renderDevices({available:true,devices:[{card:1,device:0,name:'USB DAC',hw:'hw:1,0'},{card:2,device:0,name:'HDMI',hw:'hw:2,0'}],error:''})");
  assert.equal(h.el("dev-list").children.length, 2);
  assert.equal(h.el("np-device"), null);
  assert.equal(h.el("dev-list").querySelectorAll("button").length, 0);
  assert.match(h.el("dev-list").children[0].className, /current/);
  assert.match(h.el("audio-current").textContent, /USB DAC/);
  h.run("renderPlayback(lastPlayback)");
  assert.equal(h.el("np-output-val").textContent, "USB DAC · hw:1,0");
  const tw = harness("zh-TW");
  tw.run("renderDevices({available:false,devices:[],error:'EACCES'})");
  assert.match(tw.el("dev-list").innerHTML, /ALSA 探測失敗：EACCES/);
});

test("renders localized OS update results and uptime", () => {
  const h = harness();
  h.run(`renderOSResult({status:'ok', data:{last_check:1700000000, reboot_required:true, packages:[
    {name:'hifihub', current:'1.0', candidate:'1.01'}]}})`);
  assert.match(h.el("os-summary").innerHTML, /<b>1<\/b> 个软件包.*需要重启/);
  assert.equal(h.el("os-packages").children.length, 1);
  h.run(`renderOSResult({status:'err', log:'boom\\ndetail'})`);
  assert.equal(h.el("os-summary").textContent, "操作失败：boom");
  h.run(`renderOSResult({status:'err', log:'FR-3.10：终端正在播放，请先停止播放再升级'})`);
  assert.equal(h.el("os-summary").textContent, "操作失败：FR-3.10：终端正在播放，请先停止播放再升级");
  const en = harness("en");
  en.run(`renderOSResult({status:'err', log:'FR-3.10：终端正在播放，请先停止播放再升级'})`);
  assert.match(en.el("os-summary").textContent, /stop playback before upgrading/);
});

// ---------------------------------------------------------------------------
// 阶段 D3：agent 控制台 kiosk 触摸面（?surface=kiosk）
// ---------------------------------------------------------------------------
const KIOSK_MARKER = "/* ===== 阶段 D3：agent 控制台 kiosk 触摸面";

// 拆出（注释与 @media 外壳已剥离的）规则对，便于按选择器/声明精确断言。
// 用深度计数的状态机而非扁平正则：多行规则的收尾 } 必须留在原地才配得对。
function cssRules(text) {
  const src = text.replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [];
  let i = 0;
  let selStart = 0;
  while (i < src.length) {
    if (src[i] !== "{") { i++; continue; }
    const selector = src.slice(selStart, i).trim().replace(/\s+/g, " ");
    let depth = 1;
    let j = i + 1;
    const bodyStart = j;
    while (j < src.length && depth > 0) {
      if (src[j] === "{") depth++;
      else if (src[j] === "}") depth--;
      j++;
    }
    const body = src.slice(bodyStart, j - 1);
    if (selector.startsWith("@")) rules.push(...cssRules(body));
    else rules.push({ selector, declarations: body.replace(/\s+/g, " ").trim() });
    i = selStart = j;
  }
  return rules;
}

function kioskCss() {
  const start = css.indexOf(KIOSK_MARKER);
  assert.ok(start > 0, "style.css carries the kiosk surface section");
  const head = css.slice(0, start);
  assert.ok(!/kiosk/i.test(head), "no kiosk selector leaks into the default-face rules");
  assert.ok(!head.includes("[data-surface"), "default-face rules never key on the surface marker");
  return { head, block: css.slice(start), headRules: cssRules(head), rules: cssRules(css.slice(start)) };
}

function playbackRegion() {
  const start = index.indexOf('id="np-panel"');
  const end = index.indexOf("</section>", start);
  assert.ok(start > 0 && end > start);
  return index.slice(start, end);
}

test("surface probe marks <html> only for ?surface=kiosk", () => {
  const h = harness();
  assert.equal(h.run(`readSurface("?surface=kiosk")`), "kiosk");
  assert.equal(h.run(`readSurface("surface=kiosk")`), "kiosk");
  assert.equal(h.run(`readSurface("?alias=x&surface=kiosk")`), "kiosk");
  assert.equal(h.run(`readSurface("?surface=kiosk&lang=en")`), "kiosk");
  assert.equal(h.run(`readSurface("")`), "");
  assert.equal(h.run(`readSurface(undefined)`), "");
  assert.equal(h.run(`readSurface("?surface=tv")`), "");
  assert.equal(h.run(`readSurface("?surface=kioskx")`), "");
  assert.equal(h.run(`readSurface("?xsurface=kiosk")`), "");
  assert.equal(h.run(`readSurface("?surface=kiosK")`), "", "marker is matched case-sensitively");

  // 默认面（无 search）：不打标记、不放开传输面板。
  assert.equal(h.run("UI_SURFACE"), "");
  assert.equal(h.run("isKiosk()"), false);
  assert.equal(h.document.documentElement.dataset.surface, undefined);
  assert.equal(h.el("transport-panel").hidden, true);

  const k = kioskHarness();
  assert.equal(k.run("UI_SURFACE"), "kiosk");
  assert.equal(k.run("isKiosk()"), true);
  assert.equal(k.document.documentElement.dataset.surface, "kiosk");
  assert.equal(k.el("transport-panel").hidden, false);
  assert.match(k.document.documentElement.lang || "", /^(zh-CN|zh-TW|en)$/, "surface marking keeps lang");
});

test("kiosk surface hides management blocks and enlarges touch targets", () => {
  const { headRules, rules } = kioskCss();
  assert.ok(rules.length >= 25, "the kiosk theme is a real touch surface, not one rule");
  for (const rule of rules) {
    assert.match(rule.selector, /\[data-surface="kiosk"\]/, `kiosk rule stays scoped: ${rule.selector}`);
  }
  const hidden = rules
    .filter((rule) => /display:\s*none/.test(rule.declarations))
    .map((rule) => rule.selector)
    .join(",");
  for (const block of [".components", ".sysinfo", ".topbar .links", ".np-hint", ".modal"]) {
    assert.ok(hidden.includes(block), `kiosk hides ${block}`);
  }
  for (const block of [".components", ".sysinfo", ".modal", ".transport"]) {
    const leak = headRules.filter((rule) => rule.selector.includes(block) && /display:\s*none/.test(rule.declarations));
    assert.deepEqual(leak, [], `default face keeps ${block} reachable`);
  }
  // 触摸目标下限 44×44，主控件更大；字号与间距整体放大。
  const targets = rules.filter((rule) => /\bbutton\b/.test(rule.selector) && /min-height/.test(rule.declarations));
  assert.ok(targets.length, "kiosk sets a minimum interactive target");
  assert.match(targets[0].declarations, /min-width:\s*44px/);
  assert.match(targets[0].declarations, /min-height:\s*44px/);
  const control = rules.find((rule) => /\.np-control$/.test(rule.selector));
  const primary = rules.find((rule) => /\.np-control\.primary$/.test(rule.selector));
  assert.match(control.declarations, /width:\s*76px/);
  assert.match(primary.declarations, /width:\s*104px/);
  const body = rules.find((rule) => /(?:^|\s)body$/.test(rule.selector));
  const base = headRules.find((rule) => rule.selector === "body");
  assert.ok(Number(body.declarations.match(/font-size:\s*(\d+)/)[1]) > Number(base.declarations.match(/font:\s*(\d+)px/)[1]),
    "kiosk raises the base font over the default face");
  const main = rules.find((rule) => /\.main$|(^|\s)main$/.test(rule.selector));
  assert.match(main.declarations, /gap:\s*28px/);
  // 现在播放面板成为主体视觉。
  const art = rules.find((rule) => /\.np-art$/.test(rule.selector));
  assert.match(art.declarations, /min\(340px/);
  const title = rules.find((rule) => /\.np-title$/.test(rule.selector));
  assert.match(title.declarations, /font-size:\s*52px/);
});

test("transport controls drive the real playback routes", async () => {
  const spy = spyFetch({
    "playback/queue": baseQueue,
    "playback": basePlayback,
    "status": { identity: baseIdentity, metrics: {} },
    "secret": { secret: "s3cret" },
  });
  const h = kioskHarness("zh-CN", spy.fetch);
  await flush();
  for (const id of ["tp-prev", "tp-toggle", "tp-next", "tp-stop"]) {
    assert.equal((h.el(id).listeners.click || []).length, 1, `#${id} is wired once on the kiosk face`);
  }
  assert.equal(h.el("tp-volume").listeners.input.length, 1, "slider drag feedback is wired");
  assert.equal(h.el("tp-volume").listeners.change.length, 1, "slider commit is wired");
  assert.equal(h.el("tp-prev").getAttribute("aria-label"), "上一首", "touch targets keep accessible names");
  const countGet = () => spy.calls.filter((c) => c.path === "local/api/playback").length;
  const countQueue = () => spy.calls.filter((c) => c.path === "local/api/playback/queue").length;
  const posted = (route) => spy.calls.filter((c) => c.path === route && c.method === "POST");

  const before = { get: countGet(), queue: countQueue() };
  click(h.el("tp-prev"));
  await flush();
  assert.equal(posted("local/api/playback/prev").length, 1, "上一首 hits /local/api/playback/prev");
  const prev = posted("local/api/playback/prev")[0];
  assert.equal(prev.body, undefined, "next/prev take no JSON body");
  assert.equal(prev.headers["X-Local-UI"], "1", "mutations carry the local-UI CSRF marker");
  assert.equal(prev.headers["X-Node-Secret"], "s3cret", "mutations reuse the loopback node secret");
  assert.ok(countGet() > before.get, "playback state is pumped back after the action");
  assert.ok(countQueue() > before.queue, "queue is pumped back after the action");

  click(h.el("tp-next"));
  click(h.el("tp-stop"));
  await flush();
  assert.equal(posted("local/api/playback/next").length, 1);
  assert.equal(posted("local/api/playback/stop").length, 1);
  assert.equal(posted("local/api/playback/pause").length, 0);
  assert.equal(posted("local/api/playback/play").length, 0);

  // 播放-暂停合一按钮跟随真实状态（basePlayback.playing = true）。
  h.run("renderPlayback(lastPlayback)");
  click(h.el("tp-toggle"));
  await flush();
  assert.equal(posted("local/api/playback/pause").length, 1, "toggle pauses while playing");
  h.run("renderPlayback(Object.assign({}, lastPlayback, { playing: false, state: 'paused' }))");
  click(h.el("tp-toggle"));
  await flush();
  assert.equal(posted("local/api/playback/play").length, 1, "toggle resumes when paused");

  // 音量：拖动只改读数，落手才 POST {"volume":int}。
  const slider = h.el("tp-volume");
  dispatch(slider, "input", "33");
  assert.equal(h.el("tp-volume-val").textContent, "33%");
  assert.equal(posted("local/api/playback/volume").length, 0, "dragging does not spam the API");
  dispatch(slider, "change", "40");
  await flush();
  assert.equal(posted("local/api/playback/volume").length, 1);
  assert.deepEqual(JSON.parse(posted("local/api/playback/volume")[0].body), { volume: 40 });
});

test("rejected transport actions reuse the gate banner and localized toast", async () => {
  const h = kioskHarness("en", (path, opt) => {
    if (opt && opt.method === "POST") {
      return Promise.resolve({
        ok: false, status: 403,
        json: async () => ({ error: "本地控制已禁用（ALLOW_LOCAL=false），请通过服务端控制台操作。" }),
      });
    }
    return Promise.resolve({
      ok: true, status: 200,
      json: async () => (path.endsWith("playback/queue") ? baseQueue : path.endsWith("playback") ? basePlayback : {}),
    });
  });
  await flush();
  click(h.el("tp-stop"));
  await flush();
  assert.equal(h.el("banner").hidden, false);
  assert.match(h.el("banner").textContent, /Local control is disabled/);
  assert.match(h.el("toast").textContent, /Local control is disabled/);
});

test("transport row mirrors playback state and ALLOW_LOCAL only", () => {
  const h = kioskHarness("zh-CN");
  seed(h);
  h.run("renderPlayback(lastPlayback)");
  assert.equal(h.el("tp-toggle").dataset.mode, "pause");
  assert.equal(h.el("tp-toggle").getAttribute("aria-label"), "暂停");
  assert.equal(h.el("tp-volume-val").textContent, "70%");
  assert.equal(h.el("tp-volume").value, "70");
  h.run("renderPlayback(Object.assign({}, lastPlayback, { playing: false, state: 'paused', volume: 0 }))");
  assert.equal(h.el("tp-toggle").dataset.mode, "play");
  assert.equal(h.el("tp-toggle").getAttribute("aria-label"), "播放");
  assert.equal(h.el("tp-volume-val").textContent, "0%");
  // 轮询不得把手指下的滑杆拽回去
  const slider = h.el("tp-volume");
  h.document.activeElement = slider;
  slider.value = "55";
  h.run("renderPlayback(Object.assign({}, lastPlayback, { volume: 20 }))");
  assert.equal(slider.value, "55", "the dragged slider keeps its position");
  assert.equal(h.el("tp-volume-val").textContent, "20%");
  h.document.activeElement = null;
  // 后端 gateBase 对播放控制不看播放保护，前端也只在 ALLOW_LOCAL=false 时锁按钮。
  h.run(`renderIdentity(Object.assign({}, ${JSON.stringify(baseIdentity)}, { playing: true, play_protect: true }))`);
  assert.equal(h.el("tp-next").disabled, false);
  assert.equal(h.el("btn-reboot").disabled, true);
  h.run(`renderIdentity(Object.assign({}, ${JSON.stringify(baseIdentity)}, { allow_local: false }))`);
  assert.equal(h.el("tp-prev").disabled, true);
  assert.equal(h.el("tp-volume").disabled, true);
});

test("kiosk transport copy is complete in all three languages", () => {
  const all = strings(harness());
  const keys = ["transportTitle", "transportHint", "prevTrack", "nextTrack", "playTrack", "pauseTrack", "stopPlayback", "volumeAria"];
  const pinned = {
    "zh-CN": { prevTrack: "上一首", nextTrack: "下一首", playTrack: "播放", pauseTrack: "暂停", stopPlayback: "停止播放" },
    "zh-TW": { prevTrack: "上一首", nextTrack: "下一首", playTrack: "播放", pauseTrack: "暫停", stopPlayback: "停止播放" },
    en: { prevTrack: "Previous track", nextTrack: "Next track", playTrack: "Play", pauseTrack: "Pause", stopPlayback: "Stop playback" },
  };
  for (const key of keys) {
    for (const code of ["zh-CN", "zh-TW", "en"]) {
      assert.ok(String(all[code][key] || "").trim().length, `${code}.${key} is authored`);
    }
    for (const code of Object.keys(pinned)) {
      if (pinned[code][key]) assert.equal(all[code][key], pinned[code][key], `${code}.${key}`);
    }
  }
  assert.equal(harness("zh-TW").run(`t("transportTitle")`), "播放控制");
  assert.equal(harness("en").run(`t("volumeAria")`), "Volume");
  // 新面文案一律走字典：传输区块的中文文本节点必须带 data-i18n 标记。
  const markStart = index.indexOf('id="transport-panel"');
  const markEnd = index.indexOf("</section>", markStart);
  const markup = index.slice(markStart, markEnd);
  let checked = 0;
  for (const m of markup.matchAll(/<([a-z0-9]+)([^>]*)>([^<>]+)(?=<)/gi)) {
    if (!/[\u4e00-\u9fff]/.test(m[3])) continue;
    checked++;
    assert.match(m[2], /data-i18n(-[a-z-]+)?=/, `Chinese text node needs a dictionary marker: ${m[3].trim()}`);
  }
  assert.ok(checked >= 2, "the transport markup is dictionary-driven");
  assert.ok(markup.includes('type="button"'), "transport buttons are explicit type=button");
  for (const id of ["tp-prev", "tp-toggle", "tp-next", "tp-stop", "tp-volume"]) {
    assert.ok(markup.includes(`id="${id}"`), `transport markup has #${id}`);
  }
});

test("default surface keeps the read-only console contract byte-for-byte", () => {
  const h = harness();
  assert.equal(h.run("UI_SURFACE"), "");
  assert.equal(h.document.documentElement.dataset.surface, undefined);
  assert.equal(h.el("transport-panel").hidden, true, "the transport row ships hidden on the management face");
  assert.match(index, /<section class="panel transport" id="transport-panel" hidden>/);
  const region = playbackRegion();
  assert.ok(!/<(button|input|select)\b/i.test(region), "the read-only playback section stays control-free");
  assert.ok(!region.includes("tp-"), "transport ids stay outside the playback section");
  assert.ok(index.indexOf('id="transport-panel"') > index.indexOf("</section>", index.indexOf('id="np-panel"')),
    "transport panel is a sibling below the playback section");
  for (const id of ["components-panel", "sys-panel", "compat-checks", "dev-list", "dac-list", "os-packages", "net-results", "btn-reboot"]) {
    assert.ok(index.includes(`id="${id}"`), `management face keeps #${id}`);
  }
  const { headRules, rules } = kioskCss();
  for (const rule of headRules) assert.ok(!rule.selector.includes("kiosk") && !rule.selector.includes("[data-surface"));
  assert.ok(rules.every((rule) => rule.selector.includes('[data-surface="kiosk"]')));
  // 默认面既没有传输监听，也不会被 applyGates 改写 disabled。
  for (const id of ["tp-prev", "tp-toggle", "tp-next", "tp-stop"]) {
    assert.deepEqual(h.el(id).listeners.click || [], [], `#${id} carries no handler on the default face`);
  }
  assert.deepEqual(h.el("tp-volume").listeners.change || [], [], "no volume handler on the default face");
  h.run(`renderIdentity(Object.assign({}, ${JSON.stringify(baseIdentity)}, { allow_local: false }))`);
  assert.equal(h.el("tp-prev").disabled, false, "the D3 gate never writes to the default face");
  h.run(`lastPlayback = ${JSON.stringify(basePlayback)}; renderPlayback(lastPlayback)`);
  assert.equal(h.el("tp-toggle").getAttribute("aria-label"), "播放", "the read-only face never renders the transport row");
  assert.equal(h.el("tp-volume").value, "100", "the read-only face leaves the volume slider alone");
  // 既有读取路径与轮询完全不变。
  assert.ok(app.includes('api("local/api/playback")'), "read-only playback load path untouched");
  assert.ok(app.includes('api("local/api/playback/queue")'), "read-only queue load path untouched");
  assert.equal(h.run("typeof transport"), "function", "controls exist for the kiosk face only");
});

