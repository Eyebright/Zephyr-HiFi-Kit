"use strict";
// V4 (P0-6+F11): the global disconnect channel. Poll ticks and the SSE stream feed one
// strike counter; only CONN_DOWN_AFTER consecutive failures raise the sticky banner, any
// success resets it, and recovery flashes the restored state before clearing. The queue
// add panel must distinguish an empty library from a failed library read with a retry.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
// 阶段 D2c 子轮一：加轨面板/播放屏簇迁入岛包后，openPlayer/plyAddToggle/plyAddTab 的
// 真源在 frontend/packages/control/player.js，经 vm-assets 统一解析（与 favorites 轮同法）。
const { assetSource } = require("./vm-assets.cjs");
const assets = path.join(__dirname, "assets");
const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
const flush = () => new Promise(resolve => setImmediate(resolve));

// Preserve DOM identity so stale writes to detached controls stay visible.
function makeDOM() {
  let document;
  const decode = text => String(text).replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  class Element {
    constructor(tag = "div", attrs = "") {
      this.tagName = tag.toUpperCase(); this.children = []; this.parentElement = null;
      this.dataset = {}; this.attributes = {}; this.value = ""; this.textContent = "";
      this.disabled = false; this.hidden = false; this.scrollTop = 0; this.height = 112.2;
      this.style = { setProperty: (name, value) => { this.style[name] = value; } };
      const classes = new Set();
      this.classList = {
        add: (...names) => names.forEach(name => classes.add(name)),
        remove: (...names) => names.forEach(name => classes.delete(name)),
        contains: name => classes.has(name),
        toggle: (name, force) => {
          const on = force === undefined ? !classes.has(name) : !!force;
          if (on) classes.add(name); else classes.delete(name);
          return on;
        }
      };
      for (const match of attrs.matchAll(/([^\s=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g)) {
        this.setAttribute(match[1], decode(match[2] ?? match[3] ?? match[4] ?? ""));
      }
    }
    setAttribute(name, value) {
      this.attributes[name] = String(value);
      if (name.startsWith("data-")) this.dataset[name.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(value);
      else if (name === "class") this.classList.add(...String(value).split(/\s+/));
      else if (name === "disabled") this.disabled = true;
      else if (name === "hidden") this.hidden = value !== "false";
      else this[name] = String(value);
    }
    getAttribute(name) { return this.attributes[name] ?? null; }
    get innerHTML() { return this._html || ""; }
    set innerHTML(html) {
      this._html = String(html);
      for (const child of this.children) child.parentElement = null;
      this.children = [];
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
          child.parentElement = stack[stack.length - 1]; child.parentElement.children.push(child);
          if (!["input", "img", "br", "hr", "meta", "link", "source", "area", "wbr"].includes(tag) && !/\/\s*>$/.test(token[0])) stack.push(child);
        }
      }
    }
    get firstElementChild() { return this.children[0] || null; }
    appendChild(node) { return this.insertBefore(node, null); }
    insertBefore(node, ref) {
      if (!node || node === ref) return node;
      if (node.parentElement) node.parentElement.children.splice(node.parentElement.children.indexOf(node), 1);
      const at = ref ? this.children.indexOf(ref) : -1;
      if (at < 0) this.children.push(node); else this.children.splice(at, 0, node);
      node.parentElement = this;
      return node;
    }
    contains(el) { return el === this || this.children.some(c => c.contains(el)); }
    matches(selector) {
      return selector.split(/,\s*/).some(s => {
        if (s.startsWith("#")) return this.id === s.slice(1);
        if (s.startsWith(".")) return this.classList.contains(s.slice(1));
        const attr = s.match(/^\[([^=\]]+)(?:=['"]?([^'"\]]+)['"]?)?\]$/);
        return attr ? attr[1] in this.attributes && (attr[2] === undefined || this.attributes[attr[1]] === attr[2]) : this.tagName.toLowerCase() === s;
      });
    }
    querySelectorAll(selector) {
      const all = this.children.flatMap(c => [c, ...c.querySelectorAll("*")]);
      if (selector === "*") return all;
      const parts = selector.split(/\s+(?![^[]*\])/);
      return all.filter(el => {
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
    closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector) || null; }
    focus() { document.activeElement = this; }
    blur() { if (document.activeElement === this) document.activeElement = null; }
    getBoundingClientRect() { return { height: this.height }; }
  }
  document = new Element("document"); document.hidden = false; document.activeElement = null;
  document.innerHTML = index; document.documentElement = document.querySelector("html");
  document.getElementById = id => document.querySelector("#" + id);
  document.addEventListener = () => {};
  return document;
}

function harness() {
  const h = { calls: [], timeouts: new Map(), intervals: new Map(), sources: [], down: false, failAdds: false, httpError: false, tracks: [], playlists: [] };
  let timer = 0;
  const document = makeDOM();
  document.body = document.querySelector("body");
  const context = {
    console, URL, URLSearchParams, AbortController, document,
    navigator: { languages: ["zh-CN"] }, location: { protocol: "http:", host: "localhost" },
    localStorage: { getItem: () => null, setItem() {} },
    renderSidebarNav() {}, bootstrapExperience() {},
    setTimeout: (fn, ms = 0) => { const id = ++timer; h.timeouts.set(id, { fn, ms }); return id; },
    clearTimeout: id => { h.timeouts.delete(id); },
    setInterval: (fn, ms) => { const id = ++timer; h.intervals.set(id, { fn, ms }); return id; },
    clearInterval: id => { h.intervals.delete(id); },
    EventSource: class {
      constructor(url) { this.url = url; this.readyState = 0; this.listeners = new Map(); h.sources.push(this); }
      addEventListener(name, fn) { if (!this.listeners.has(name)) this.listeners.set(name, []); this.listeners.get(name).push(fn); }
      emit(name, event = {}) { for (const fn of this.listeners.get(name) || []) fn(event); }
      close() { this.readyState = 2; }
    },
    __toast: () => {},
    __request: async (method, route) => {
      h.calls.push({ method, route });
      const pathname = route.split("?")[0];
      if (h.down || (h.failAdds && (pathname === "/tracks" || pathname === "/library/browse" || pathname === "/playlists"))) throw new Error("network unreachable");
      if (h.httpError) { const err = new Error("bad gateway"); err.status = 502; throw err; }
      if (method === "GET") {
        if (pathname === "/health") return { version: "0.99", signature_mode: "off", play_gate: false };
        if (pathname === "/alerts") return [];
        if (pathname === "/tracks") return h.tracks;
        if (pathname === "/library/browse") return { category: "tracks", page: 1, page_size: 200, total: h.tracks.length, items: h.tracks.map(t => ({ kind: "track", track: t })) };
        if (pathname === "/playlists") return h.playlists;
      }
      return {};
    }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-settings.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js"]) {
    vm.runInContext(assetSource(file), context, { filename: file });
  }
  // 播放器控制台屏幕簇（无壳岛），随 app.js 之后求值——与浏览器里 islands.js 先于
  // DOMContentLoaded 的时序一致；下方桩对 paintPlayerLive 的整体再赋值仍旧生效。
  vm.runInContext(assetSource("control-player.js"), context, { filename: "control-player.js" });
  vm.runInContext(`req = __request; toast = __toast;
    selectPlayerBar = async () => {}; paintPlayerLive = () => {}; loadPlayerEQ = async () => {};
    paintConnBanner();`, context);
  h.run = source => vm.runInContext(source, context);
  h.el = id => document.getElementById(id);
  h.body = document.body;
  h.banner = () => h.el("conn-banner");
  h.fireTimers = async (maxMs) => {
    for (const [id, task] of [...h.timeouts]) if (task.ms <= maxMs) { h.timeouts.delete(id); task.fn(); }
    await flush();
  };
  return h;
}

test("the banner needs CONN_DOWN_AFTER consecutive poll failures inside the 10s window", async () => {
  const h = harness();
  const threshold = h.run("CONN_DOWN_AFTER");
  assert.equal(threshold, 2);
  assert.ok(threshold * 4000 <= 10000, "at the 4s global tick the banner must land within 10s");
  h.down = true;
  await h.run("globalTick()");
  assert.equal(h.banner().hidden, true, "one strike is a blip, not a disconnect");
  assert.equal(h.banner().textContent, "");
  await h.run("globalTick()");
  assert.equal(h.banner().hidden, false);
  assert.equal(h.banner().textContent, "与服务端失去连接，正在重试…");
  assert.ok(h.banner().classList.contains("down"));
  assert.ok(h.body.classList.contains("conn-down"), "the body class drives the conn-text and controller-offline hand-off");
  assert.equal(h.run("appConnOK"), false);
});

test("a success between failures resets the strike counter", async () => {
  const h = harness();
  h.down = true;
  await h.run("globalTick()");
  h.down = false;
  await h.run("globalTick()");
  h.down = true;
  await h.run("globalTick()");
  assert.equal(h.banner().hidden, true);
  assert.equal(h.run("CONN.fails"), 1);
});

test("an answered HTTP error is not a disconnect", async () => {
  const h = harness();
  h.httpError = true;
  await h.run("globalTick()");
  await h.run("globalTick()");
  assert.equal(h.banner().hidden, true);
  assert.equal(h.run("CONN.fails"), 0);
});

test("recovery flashes the restored state and then clears the banner", async () => {
  const h = harness();
  h.down = true;
  await h.run("globalTick()"); await h.run("globalTick()");
  assert.equal(h.banner().hidden, false);
  h.down = false;
  await h.run("globalTick()");
  assert.equal(h.banner().hidden, false);
  assert.equal(h.banner().textContent, "已恢复");
  assert.ok(h.banner().classList.contains("ok"));
  assert.ok(!h.banner().classList.contains("down"));
  assert.ok(!h.body.classList.contains("conn-down"));
  assert.equal(h.run("appConnOK"), true);
  await h.fireTimers(2000);
  assert.equal(h.banner().hidden, true);
  assert.equal(h.banner().textContent, "");
});

test("SSE drops redial on the capped backoff and the degraded trunk feeds the same banner", async () => {
  const h = harness();
  h.run("startDeviceEvents()");
  const first = h.sources.at(-1);
  first.emit("error");
  assert.equal(h.banner().hidden, true, "a single drop is a transient backoff reconnect");
  // B semantics: the retired socket is muted at once; recovery only comes
  // from the fresh stream the backoff timer dials, never from the dead one.
  first.emit("open");
  assert.equal(h.sources.length, 1, "redial waits for the backoff timer");
  await h.fireTimers(1000);
  const second = h.sources.at(-1);
  assert.notEqual(second, first, "backoff redials a fresh stream");
  second.emit("error");
  await h.fireTimers(2000);
  const third = h.sources.at(-1);
  third.emit("error"); // attempt 3 reaches DEGRADED_AFTER — first sustained miss
  assert.equal(h.banner().hidden, true, "one sustained failure is still below the threshold");
  await h.fireTimers(4000);
  const fourth = h.sources.at(-1);
  fourth.emit("error"); // second sustained miss → banner through the shared channel
  assert.equal(h.banner().hidden, false);
  assert.equal(h.banner().textContent, "与服务端失去连接，正在重试…");
  await h.fireTimers(8000);
  const fifth = h.sources.at(-1);
  fifth.emit("open"); // recovery arrives on the next redial, never on a dead socket
  assert.equal(h.banner().textContent, "已恢复");
  assert.ok(h.banner().classList.contains("ok"));
  await h.fireTimers(2000);
  assert.equal(h.banner().hidden, true);
});

test("a replaced event source no longer feeds the channel", async () => {
  const h = harness();
  h.run("startDeviceEvents()");
  const stale = h.sources[0];
  h.run("startDeviceEvents(true)");
  assert.equal(h.sources.length, 2);
  stale.emit("error"); stale.emit("error");
  assert.equal(h.banner().hidden, true);
});

test("the add panel shows a retry card when the library read fails", async () => {
  const h = harness();
  h.failAdds = true;
  await h.run("openPlayer('a::hw:1')");
  // Opening the player no longer pulls the track window; only the playlists
  // tab loads eagerly and the browse window loads on panel open.
  assert.equal(h.run("[S.tracksError, S.playlistsError]").join(","), "false,true");
  assert.equal(h.calls.filter(c => c.route.split("?")[0] === "/library/browse").length, 0);
  h.run("plyAddToggle()");
  await flush(); await flush();
  assert.match(h.el("ply-add-list").innerHTML, /曲目加载失败，请重试/);
  assert.match(h.el("ply-add-list").innerHTML, /data-act="ply-add-retry" data-tab="tracks"/);
  h.run(`plyAddTab("playlists")`);
  assert.match(h.el("ply-add-playlists").innerHTML, /播放列表加载失败，请重试/);
  assert.match(h.el("ply-add-playlists").innerHTML, /data-act="ply-add-retry" data-tab="playlists"/);
  h.failAdds = false;
  h.tracks = [{ id: "t1", title: "Song One", decodable: true }];
  h.playlists = [{ id: "p1", name: "List One", count: 1 }];
  await h.run(`ACT["ply-add-retry"]({ tab: "playlists" })`);
  assert.equal(h.run("S.playlistsError"), false);
  assert.match(h.el("ply-add-playlists").innerHTML, /List One/);
  await h.run(`ACT["ply-add-retry"]({ tab: "tracks" })`);
  assert.equal(h.run("PLY.addWin.error"), false);
  assert.match(h.el("ply-add-list").innerHTML, /Song One/);
  assert.ok(!/ply-add-retry/.test(h.el("ply-add-list").innerHTML));
});

test("an empty library keeps the plain empty state without a retry card", async () => {
  const h = harness();
  await h.run("openPlayer('a::hw:1')");
  assert.equal(h.run("[S.tracksError, S.playlistsError]").join(","), "false,false");
  h.run("plyAddToggle()");
  await flush(); await flush();
  assert.match(h.el("ply-add-list").innerHTML, /没有匹配的可解码曲目/);
  assert.ok(!/ply-add-retry/.test(h.el("ply-add-list").innerHTML));
  h.run(`plyAddTab("playlists")`);
  assert.match(h.el("ply-add-playlists").innerHTML, /暂无播放列表/);
  assert.ok(!/ply-add-retry/.test(h.el("ply-add-playlists").innerHTML));
});

test("the banner element and the CSS hand-off rules are wired", () => {
  assert.match(index, /<div id="conn-banner" role="status" hidden><\/div>\s*<div id="controller-offline"/);
  const style = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.match(style, /#conn-banner \{ position: sticky;/);
  assert.match(style, /#conn-banner\.down \{/);
  assert.match(style, /#conn-banner\.ok \{/);
  // P0-6 的旧形是"窄屏顶栏藏掉 #conn-text，断线时再逼回来"——状态牌已整块搬进侧栏左下角，
  // 抽屉里那份要永远读得全，所以窄屏既不许藏文案也不许藏签名那截，断线仍由上面的横幅播报。
  const experience = fs.readFileSync(path.join(assets, "experience.css"), "utf8");
  assert.match(index, /<div class="side-foot">\s*<div id="conn" class="conn ok"/, "the status chip lives in the sidebar footer");
  assert.doesNotMatch(/<header class="topbar">[\s\S]*?<\/header>/.exec(index)[0], /id="conn"/, "the topbar no longer carries it");
  assert.doesNotMatch(style, /#conn(-text|-security)?\s*\{[^}]*display:\s*none/, "no viewport may hide the moved status");
  assert.doesNotMatch(experience, /#conn(-text|-security)?\s*\{[^}]*display:\s*none/, "no viewport may hide the moved status");
  assert.match(experience, /#sidebar \.side-foot \{[^}]*position: sticky; bottom: 0;/, "the drawer pins the foot: its nav scrolls, so a status chip at the end of the content would sit below the fold");
  assert.match(experience, /#sidebar \.side-foot \.conn \{ flex-wrap: wrap;/, "the drawer wraps the long signature line instead of clipping it");
  // The offline shell notice yields to the global banner so both never stack.
  const controller = fs.readFileSync(path.join(assets, "controller.css"), "utf8");
  assert.match(controller, /body\.conn-down #controller-offline \{ display: none; \}/);
});
