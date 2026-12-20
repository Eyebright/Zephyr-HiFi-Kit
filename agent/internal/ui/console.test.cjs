"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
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
  document.activeElement = null;
  document.innerHTML = index;
  document.getElementById = (id) => document.querySelector("#" + id);
  document.createElement = (tag) => new Element(tag);
  return document;
}

function harness(lang) {
  const document = makeDOM();
  const context = {
    console, URL, document,
    navigator: lang ? { language: lang } : {},
    location: { origin: "http://terminal.local" },
    confirm: () => true,
    fetch: () => new Promise(() => {}),
    setTimeout: () => 1,
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
  };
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
});

test("renders the real queue with per-row jump controls (T15)", () => {
  const h = harness();
  seed(h);
  h.run("renderQueue()");
  assert.equal(h.el("np-queue").textContent, "第 1 / 2 首 · 顺序播放");
  assert.equal(h.el("np-queue-list").children.length, 2);
  assert.match(h.el("np-queue-list").children[0].className, /current/);
  assert.equal(h.el("np-prev").disabled, true);
  assert.equal(h.el("np-next").disabled, false);
  const jumps = h.el("np-queue-list").querySelectorAll(".np-queue-jump");
  assert.equal(jumps.length, 2);
  assert.equal(jumps[0].disabled, false);
  assert.equal(jumps[0].textContent, "播放");
  assert.equal(jumps[0].title, "从该曲目开始播放");
  assert.ok(!h.el("np-queue-list").children[1].innerHTML.includes("<img src=x"));
});

test("the console names the playback mode and wraps prev/next in shuffle", () => {
  const h = harness();
  seed(h);
  h.run(`lastQueue = Object.assign({}, lastQueue, { mode: "shuffle" });`);
  h.run("renderQueue()");
  assert.equal(h.el("np-queue").textContent, "第 1 / 2 首 · 随机播放");
  assert.equal(h.el("np-prev").disabled, false, "shuffle prev wraps from the first entry");
  assert.equal(h.el("np-next").disabled, false);
  assert.equal(h.el("np-prev").title, "<img src=x onerror=alert(1)>");
  h.run("lastQueue = Object.assign({}, lastQueue, { position: 1 }); renderQueue()");
  assert.equal(h.el("np-next").disabled, false, "shuffle next wraps from the last entry");
  assert.equal(h.el("np-next").title, "Track A");
  h.run("lastQueue = Object.assign({}, lastQueue, { mode: 'sequence' }); renderQueue()");
  assert.equal(h.el("np-next").disabled, true, "sequential still stops at the last entry");
});

test("jump posts the row index to the local API", async () => {
  const h = harness();
  seed(h);
  h.run("renderQueue()");
  const calls = h.run(`
    __calls = [];
    fetch = (p, opt) => { __calls.push(p + ":" + ((opt && opt.method) || "GET"));
      return Promise.resolve({ ok: true, json: async () => ({ ok: true, playing: false, connected: true, state: "playing" }) }); };
    npPost("jump", { index: 1 }, "已跳转");
  `);
  await calls;
  assert.ok(h.run(`__calls.some((c) => c === "local/api/playback/jump:POST")`), h.run("__calls.join(',')"));
  // While the action is busy the rows re-render with jump disabled.
  h.run("npActionBusy = true; renderQueue()");
  assert.equal(h.el("np-queue-list").querySelectorAll(".np-queue-jump")[0].disabled, true);
});

test("sleep timer UI overrides the server wording and counts down (T15)", () => {
  const h = harness();
  seed(h);
  h.run("renderQueue()");
  assert.match(h.el("np-sleep-hint").textContent, /本地设置即覆盖服务端/);
  h.run("renderSleep({stop_at: 0})");
  assert.equal(h.el("np-sleep-cancel").hidden, true);
  assert.equal(h.el("np-sleep-state").textContent, "未设置睡眠定时");
  const soon = Math.floor(Date.now() / 1000) + 600;
  h.run(`renderSleep({stop_at: ${soon}, source: "local"})`);
  assert.equal(h.el("np-sleep-cancel").hidden, false);
  assert.match(h.el("np-sleep-state").textContent, /剩 \d+ 分钟/);
  assert.match(h.el("np-sleep-state").textContent, /本地/);
  h.run(`renderSleep({stop_at: ${soon}, server_stop_at: ${soon}, source: "server"})`);
  assert.match(h.el("np-sleep-state").textContent, /服务端/);
});

test("sleep and jump vocabulary covers zh-CN, zh-TW and en", () => {
  const zh = harness();
  const keys = zh.run(`Object.keys(UI_STRINGS["zh-CN"]).sort().join(",")`);
  assert.ok(keys.includes("sleepHint"));
  assert.ok(keys.includes("jump"));
  assert.equal(zh.run(`Object.keys(UI_STRINGS["zh-TW"]).sort().join(",")`), keys);
  assert.equal(zh.run(`Object.keys(UI_STRINGS.en).sort().join(",")`), keys);
  const tw = harness("zh-TW");
  assert.equal(tw.run(`t("sleepSet")`), "設定");
  assert.match(tw.run(`t("sleepHint")`), /本機設定即覆蓋伺服器/);
  const en = harness("en");
  assert.equal(en.run(`t("sleepSet")`), "Set");
  assert.match(en.run(`t("sleepHint")`), /overrides the server/i);
  // Unknown navigator languages fall back to zh-CN like the rest of the console.
  const fallback = harness("fr-FR");
  assert.equal(fallback.run(`UI_LANG`), "zh-CN");
});

test("history panel renders recent plays with relative time and explicit states (P2-4)", () => {
  const h = harness();
  seed(h);
  const now = Math.floor(Date.now() / 1000);
  h.run(`lastHistory = [
    { id: 3, track_id: "t3", title: "月光", artist: "Beethoven", started_at: ${now - 30} },
    { id: 2, track_id: "t2", title: "<img src=x onerror=alert(1)>", artist: "Bach", started_at: ${now - 3600} },
  ]; historyError = ""; renderHistory();`);
  assert.equal(h.el("np-history-title").textContent, "最近播放");
  assert.equal(h.el("np-history-hint").textContent, "最近 5 条播放记录");
  const rows = h.el("np-history-list").children;
  assert.equal(rows.length, 2);
  assert.equal(rows[0].querySelector(".np-queue-title").textContent, "月光");
  assert.equal(rows[0].querySelector(".np-history-time").textContent, "刚刚");
  assert.equal(rows[1].querySelector(".np-history-time").textContent, "1 小时前");
  // Dynamic text is rendered through textContent paths, never raw HTML.
  assert.ok(!h.el("np-history-list").innerHTML.includes("<img src=x"));
  assert.ok(!rows[1].innerHTML.includes("<img src=x"));
  // Only the newest five entries ever reach the panel.
  h.run(`lastHistory = Array.from({ length: 8 }, (_, i) => ({ id: i, title: "t" + i, started_at: ${now} })); renderHistory();`);
  assert.equal(h.el("np-history-list").children.length, 5);
  // Empty state says so explicitly.
  h.run('lastHistory = []; renderHistory();');
  assert.match(h.el("np-history-list").innerHTML, /暂无播放历史/);
  // A failed read is its own state, not a disguised empty list.
  h.run('historyError = "server unreachable"; renderHistory();');
  assert.match(h.el("np-history-list").innerHTML, /获取播放历史失败/);
  assert.match(h.el("np-history-list").innerHTML, /server unreachable/);
});

test("history vocabulary is complete and placeholder-consistent across languages", () => {
  const zh = harness();
  const keys = zh.run(`Object.keys(UI_STRINGS["zh-CN"]).sort().join(",")`);
  for (const key of ["historyLabel", "historyHint", "historyEmpty", "historyFailed", "historyJustNow", "historyMinAgo", "historyHourAgo", "historyDayAgo"]) {
    assert.ok(keys.includes(key), key + " missing from zh-CN");
  }
  const placeholders = (lang) => zh.run(`JSON.stringify(Object.fromEntries(Object.entries(UI_STRINGS[${JSON.stringify(lang)}]).map(([k, v]) => [k, String(v).match(/\\{[a-zA-Z]+\\}/g) || []])))`);
  assert.equal(placeholders("zh-TW"), placeholders("zh-CN"));
  assert.equal(placeholders("en"), placeholders("zh-CN"));
  const tw = harness("zh-TW");
  assert.match(tw.run(`t("historyFailed", { error: "boom" })`), /取得播放歷史失敗/);
  assert.match(tw.run(`t("historyFailed", { error: "boom" })`), /boom/);
  assert.match(tw.run(`t("historyMinAgo", { mins: 5 })`), /^5 分鐘前$/);
  const en = harness("en");
  assert.equal(en.run(`t("historyLabel")`), "Recently played");
  assert.match(en.run(`t("historyFailed", { error: "boom" })`), /Failed to load play history: boom/);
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

test("keeps SVG playback controls and playback available during play protection", () => {
  const h = harness();
  seed(h);
  h.run("lastIdentity.playing = true; renderPlayback(lastPlayback)");
  assert.equal(h.el("np-pause").disabled, false);
  assert.equal(h.el("np-stop").disabled, false);
  assert.equal(h.el("np-pause").getAttribute("aria-label"), "暂停");
  assert.ok(h.el("np-pause-icon").querySelector("path"));
  h.run("lastPlayback.state = 'paused'; lastPlayback.playing = false; renderPlayback(lastPlayback)");
  assert.equal(h.el("np-pause").getAttribute("aria-label"), "继续");
  h.run("lastIdentity.allow_local = false; renderPlayback(lastPlayback)");
  assert.equal(h.el("np-pause").disabled, true);
  assert.equal(h.el("np-device").disabled, true);
});

test("shows playback action busy state", () => {
  const h = harness();
  seed(h);
  h.run("npActionBusy = true; renderPlayback(lastPlayback)");
  for (const id of ["np-pause", "np-stop", "np-prev", "np-next", "np-seek", "np-volume", "np-device"]) {
    assert.equal(h.el(id).disabled, true, id);
  }
});

test("lists all components and limits system-owned services to safe toggles", () => {
  const h = harness();
  h.run(`lastIdentity = ${JSON.stringify(baseIdentity)}; renderServices([
    {app_id:'mpd',name:'MPD',category:'dependency',installed:true,source:'system',running:true,enabled:true,unit:'mpd.service'},
    {app_id:'airplay',name:'<img src=x>',description:'<script>x</script>',installed:true,source:'server',running:false,enabled:false,unit:'shairport-sync.service'}])`);
  assert.equal(h.el("component-list").children.length, 2);
  assert.match(h.el("component-summary").textContent, /2 个组件/);
  const systemActions = h.el("component-list").children[0].querySelectorAll("button[data-act]");
  assert.deepEqual(systemActions.map((button) => button.dataset.act), ["disable"]);
  assert.ok(!h.el("component-list").innerHTML.includes("<img src=x>"));
  assert.ok(!h.el("component-list").innerHTML.includes("<script>x</script>"));
  h.run(`lastIdentity.playing = true; services = [
    {app_id:'mpd',name:'MPD',category:'dependency',installed:true,source:'system',running:true,enabled:true,unit:'mpd.service'}];
    renderIdentity(lastIdentity); renderServices(services)`);
  assert.equal(h.el("btn-add-svc").disabled, true);
  assert.equal(h.el("component-list").querySelector("button[data-act]").disabled, true);
});

test("renders ALSA failures and allows local output selection", () => {
  const h = harness();
  seed(h);
  h.run("renderDevices({available:false,devices:[],error:'permission denied'})");
  assert.match(h.el("dev-list").innerHTML, /permission denied/);
  assert.match(h.el("dev-list").className, /device-list/);
  h.run("renderDevices({available:true,devices:[{card:1,device:0,name:'USB DAC',hw:'hw:1,0'},{card:2,device:0,name:'HDMI',hw:'hw:2,0'}],error:''})");
  assert.equal(h.el("dev-list").children.length, 2);
  assert.equal(h.el("np-device").options.length, 3);
  assert.equal(h.el("np-device").value, "hw:1,0");
  assert.match(h.el("audio-current").textContent, /USB DAC/);
  assert.equal(h.el("dev-list").querySelectorAll("button[data-output]")[1].disabled, false);
});
