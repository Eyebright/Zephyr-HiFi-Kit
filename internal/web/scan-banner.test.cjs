"use strict";
// The global scan banner: incremental scans (manual or scheduled) run in server
// goroutines and every page must be able to see them. One shared-manager poll of
// the play-tier /library/scans summary feeds a sticky banner with per-source
// phase copy, counters and a progress bar; total_estimate=0 falls back to the
// indeterminate animation, failures stay readable, and idle hides the node.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");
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
  document.createElement = tag => new Element(tag);
  return document;
}

function harness() {
  const h = { calls: [], scans: [], scansFail: false, timeouts: new Map(), intervals: new Map() };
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
    EventSource: class { constructor() { this.readyState = 0; } addEventListener() {} close() { this.readyState = 2; } },
    __toast: () => {},
    __request: async (method, route) => {
      h.calls.push({ method, route });
      const pathname = route.split("?")[0];
      if (method === "GET") {
        if (pathname === "/library/scans") {
          if (h.scansFail) throw new Error("network unreachable");
          return { scans: h.scans };
        }
        if (pathname === "/health") return { version: "0.99", signature_mode: "off", play_gate: false };
        if (pathname === "/alerts") return [];
      }
      return {};
    }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-settings.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js"]) {
    vm.runInContext(assetSource(file), context, { filename: file });
  }
  vm.runInContext(`req = __request; toast = __toast;`, context);
  h.run = source => vm.runInContext(source, context);
  h.el = id => document.getElementById(id);
  h.banner = () => h.el("scan-banner");
  h.scan = fields => ({
    source_id: "src-1", name: "NAS 甲", phase: "walking", walked: 120, total_estimate: 900,
    added: 3, updated: 1, covers_filled: 0, deferred: 0, started_at: 1700000000, ...fields
  });
  h.tick = async scans => { if (scans) h.scans = scans; await h.run("scanBannerTick()"); await flush(); };
  return h;
}

test("a running scan raises a compact banner line with name, phase and percent", async () => {
  const h = harness();
  assert.equal(h.banner(), null, "an idle console ships no banner node");
  await h.tick([h.scan()]);
  const banner = h.banner();
  assert.ok(banner, "the banner element is created on first paint");
  assert.equal(banner.hidden, false);
  assert.equal(banner.getAttribute("role"), "status");
  assert.equal(banner.getAttribute("aria-live"), "polite");
  assert.match(banner.innerHTML, /正在扫描：NAS 甲/);
  assert.match(banner.innerHTML, /遍历目录中/);
  assert.match(banner.innerHTML, /13%/);
  // The counters live behind the line: present but collapsed until clicked.
  assert.match(banner.innerHTML, /已处理 120 \/ 约 900/);
  assert.match(banner.innerHTML, /新增 3 · 更新 1/);
  const detail = banner.querySelector(".scan-banner-detail");
  assert.equal(detail.hidden, true, "the detail row ships collapsed");
  const line = banner.querySelector(".scan-banner-line");
  assert.equal(line.getAttribute("aria-expanded"), "false");
  const fills = banner.querySelectorAll(".scan-banner-fill");
  assert.equal(fills.length, 1);
  assert.equal(fills[0].style.width, "13%", "120/900 rounds to a 13% hairline");
  assert.ok(!fills[0].classList.contains("indet"));
  assert.deepEqual(h.calls.map(c => c.route), ["/library/scans"]);
});

test("clicking the line expands the counters in place and collapses them again", async () => {
  const h = harness();
  await h.tick([h.scan()]);
  h.run('ACT["scan-banner-toggle"]({ id: "src-1" })');
  const banner = h.banner();
  assert.equal(banner.querySelector(".scan-banner-detail").hidden, false);
  assert.equal(banner.querySelector(".scan-banner-line").getAttribute("aria-expanded"), "true");
  // Repaints from the poll keep the open choice until it is toggled back.
  await h.tick();
  assert.equal(h.banner().querySelector(".scan-banner-detail").hidden, false);
  h.run('ACT["scan-banner-toggle"]({ id: "src-1" })');
  assert.equal(h.banner().querySelector(".scan-banner-detail").hidden, true);
  // And an idle round resets the open set for the next scan.
  h.run('ACT["scan-banner-toggle"]({ id: "src-1" })');
  await h.tick([]);
  await h.tick([h.scan()]);
  assert.equal(h.banner().querySelector(".scan-banner-detail").hidden, true, "a fresh scan starts collapsed");
});

test("an idle poll hides the banner and clears its content", async () => {
  const h = harness();
  await h.tick([h.scan()]);
  assert.equal(h.banner().hidden, false);
  await h.tick([]);
  assert.equal(h.banner().hidden, true);
  assert.equal(h.banner().innerHTML, "");
  // Repainting must not stack a second banner node.
  await h.tick([h.scan()]);
  assert.equal(h.run(`document.querySelectorAll("#scan-banner").length`), 1);
});

test("total_estimate=0 falls back to the indeterminate hairline", async () => {
  const h = harness();
  await h.tick([h.scan({ phase: "starting", walked: 7, total_estimate: 0 })]);
  const fill = h.banner().querySelector(".scan-banner-fill");
  assert.ok(fill.classList.contains("indet"), "an unknown total animates instead of faking 0%");
  assert.match(h.banner().innerHTML, /扫描准备中/);
  assert.ok(!/已处理/.test(h.banner().innerHTML), "no walked/total copy without an estimate");
  assert.ok(!/scan-banner-pct/.test(h.banner().innerHTML), "no percent chip without an estimate");
});

test("concurrent sources are listed one row each under a count title", async () => {
  const h = harness();
  await h.tick([
    h.scan({ source_id: "a", name: "本地目录" }),
    h.scan({ source_id: "b", name: "网盘乙", phase: "writing", walked: 500, total_estimate: 500 })
  ]);
  assert.match(h.banner().innerHTML, /正在扫描 2 个音乐源/);
  assert.match(h.banner().innerHTML, /本地目录/);
  assert.match(h.banner().innerHTML, /网盘乙/);
  assert.match(h.banner().innerHTML, /写入索引中/);
  const rows = h.banner().querySelectorAll(".scan-banner-src");
  assert.equal(rows.length, 2);
  const fills = h.banner().querySelectorAll(".scan-banner-fill");
  assert.deepEqual(fills.map(f => f.style.width), ["13%", "100%"]);
});

test("a failed scan shows the error copy expanded and the line locked", async () => {
  const h = harness();
  await h.tick([h.scan({ phase: "error", walked: 42, error: "connection reset by peer" })]);
  const row = h.banner().querySelector(".scan-banner-src");
  assert.ok(row.classList.contains("err"));
  assert.match(h.banner().innerHTML, /扫描失败/);
  assert.match(h.banner().innerHTML, /connection reset by peer/);
  assert.equal(row.querySelector(".scan-banner-detail").hidden, false, "failures never hide behind a click");
  assert.equal(row.querySelector(".scan-banner-line").disabled, true);
});

test("a failing poll keeps the banner untouched: the connection banner owns outages", async () => {
  const h = harness();
  await h.tick([h.scan()]);
  h.scansFail = true;
  await h.tick();
  assert.equal(h.banner().hidden, false, "a flaky tick must not blank a live banner");
  assert.match(h.banner().innerHTML, /遍历目录中/);
});

test("the poll registers once under the shared manager and never stacks timers", async () => {
  const h = harness();
  h.run("startScanBanner()");
  const first = h.run(`polls.get("scans").timer`);
  assert.ok(first, "the scans poll lives in the shared poll manager");
  assert.equal(h.intervals.get(first).ms, 5000);
  assert.equal(h.calls.length, 0, "registration alone fetches nothing");
  h.run("startScanBanner()");
  const second = h.run(`polls.get("scans").timer`);
  assert.equal(h.run(`polls.size`), 1);
  assert.equal(h.intervals.size, 1, "re-registering stops the previous interval first");
  assert.notEqual(second, undefined);
  // Firing the registered tick feeds the banner through the same path.
  h.scans = [h.scan()];
  h.intervals.get(second).fn();
  await flush(); await flush();
  assert.equal(h.banner().hidden, false);
});

test("the banner styles ship with the sticky chrome, the indeterminate animation and a topbar-safe layer", () => {
  const style = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.match(style, /#scan-banner \{ position: sticky; top: 60px; z-index: 25;/);
  assert.match(style, /#scan-banner\[hidden\] \{ display: none; \}/);
  assert.match(style, /body\.conn-down #scan-banner \{ top: 97px; \}/);
  assert.match(style, /\.scan-banner-fill\.indet \{ width: 35%; animation: scan-banner-indet/);
  assert.match(style, /@keyframes scan-banner-indet/);
  // The search popover lives inside .topbar's stacking context (z-index 30):
  // both sticky banners must stay below it or a scan would cover the dropdown.
  assert.match(style, /\.topbar \{ position: sticky; top: 0; z-index: 30;/);
  assert.match(style, /#conn-banner \{ position: sticky; top: 60px; z-index: 26;/);
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  // Pin a floor past the v91 baseline rather than an exact literal: the banner
  // and the unplayed-shuffle copy ship in one release and both raise the same
  // constant, so a hard-coded number would break on every later front-end bump.
  const version = /CACHE_VERSION = "v(\d+)"/.exec(sw);
  assert.ok(version, "front-end asset changes must bump the shell cache");
  assert.ok(Number(version[1]) >= 92, "front-end asset changes must bump the shell cache");
});
