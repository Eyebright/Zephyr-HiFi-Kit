"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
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

function harness(nav, preset) {
  const document = makeDOM();
  if (typeof nav === "string") nav = { language: nav };
  const context = {
    console, URL, document,
    navigator: nav || {},
    location: { origin: "http://terminal.local" },
    confirm: () => true,
    fetch: () => new Promise(() => {}),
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
    el: (id) => document.getElementById(id),
    run: (source) => vm.runInContext(source, context),
  };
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
