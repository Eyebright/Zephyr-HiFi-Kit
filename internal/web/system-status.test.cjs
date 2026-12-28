"use strict";
// 系统状态 reads its numbers from GET /metrics/server, and the disk rows are the newest of
// them. These tests pin that the data volume leads both the collapsed strip and the expanded
// detail, that usage drives the colour thresholds, and that a payload without any disk entry
// still paints the card instead of dropping the row.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");
const GB = 1073741824;

function disk(pathName, kind, used, total) {
  const free = total - used;
  return { path: pathName, kind, total_bytes: total, used_bytes: used, free_bytes: free, percent: Math.round(used / total * 100) };
}

function harness() {
  const elements = new Map();
  const element = extra => Object.assign({ innerHTML: "", textContent: "", value: "", dataset: {}, attrs: {}, classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, setAttribute(key, value) { this.attrs[key] = value; }, getAttribute(key) { return this.attrs[key] ?? null; }, querySelector: () => null, querySelectorAll: () => [] }, extra);
  for (const id of ["view", "ov-sys", "nav", "global-search", "modal-root"]) elements.set("#" + id, element());
  const context = {
    console, URL, URLSearchParams, AbortController, Date, Math, JSON, Number, Object, Array, String, Boolean, Set, Map, Promise, Intl, RegExp, Error,
    navigator: { languages: ["zh-CN"] }, location: { protocol: "http:", host: "localhost" },
    localStorage: { getItem: () => null, setItem() {} },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    getComputedStyle: () => ({}),
    renderSidebarNav() {}, bootstrapExperience() {},
    document: {
      hidden: false, activeElement: null, body: { contains: () => true, classList: { toggle() {} } },
      getElementById: id => elements.get("#" + id) || null,
      querySelector: selector => elements.get(selector) || null,
      querySelectorAll: () => [],
      addEventListener() {}, createDocumentFragment: () => element(), createElement: () => element()
    },
    __api: async () => ({}),
    __toast: () => {}
  };
  context.window = context;
  vm.createContext(context);
  for (const name of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js"]) {
    vm.runInContext(assetSource(name), context, { filename: name });
  }
  vm.runInContext("req=(method,route,opts)=>__api(method,route,opts?.body ? JSON.parse(opts.body) : undefined); toast=__toast;", context);
  const h = {
    elements,
    run: source => vm.runInContext(source, context),
    html: () => elements.get("#ov-sys").innerHTML
  };
  // One metrics payload per paint, exactly the shape GET /metrics/server returns.
  h.paint = (disks, locale = "zh-CN") => {
    h.run(`I18n.setPreference('${locale}'); S.metrics = { version: "0.93", cpu_percent: 3.5, mem_mb: 42, goroutines: 12, db_bytes: ${8 * GB}, uptime_s: 3600, signature_mode: "enforce", play_gate: true${disks === undefined ? "" : `, disks: ${JSON.stringify(disks)}`}}; S.sysOpen = true; paintSysStrip();`);
    return h.html();
  };
  return h;
}

test("the strip leads with the data volume and keeps the music mount for the detail", () => {
  const h = harness();
  const html = h.paint([disk("/srv/hifihub/data", "data", 4.2 * GB, 6.9 * GB), disk("/mnt/zephyr/music", "music", 1 * GB, 4 * GB)]);
  const strip = html.slice(0, html.indexOf("sys-detail") === -1 ? html.indexOf("<div class=\"divider\">") : html.length);
  assert.match(strip, /磁盘/);
  assert.match(strip, /4\.2 \/ 6\.9 G · 61 %/);
  assert.ok(!/数据目录/.test(strip), "the collapsed strip stays a one-line summary");
  assert.match(html, /数据目录 data/);
  assert.match(html, /音乐库 music/);
  assert.match(html, /1\.0 \/ 4\.0 G · 25 %/);
});

test("usage picks the meter colour and the strip warning from the thresholds", () => {
  const h = harness();
  const calm = h.paint([disk("/srv/hifihub/data", "data", 61 * GB, 100 * GB)]);
  assert.match(calm, /m-fill green"/);
  assert.ok(!/txt-gold"><[^<]*G/.test(calm), "a healthy volume is not flagged in the strip");
  const tight = h.paint([disk("/srv/hifihub/data", "data", 86 * GB, 100 * GB)]);
  assert.match(tight, /sys-item">[^]*?<b class="mono txt-gold"/);
  assert.match(tight, /m-fill " style="width:86%"/);
  const full = h.paint([disk("/srv/hifihub/data", "data", 96 * GB, 100 * GB)]);
  assert.match(full, /m-fill red"/);
});

test("a metrics payload without disks still paints the card", () => {
  const h = harness();
  const html = h.paint(undefined);
  assert.match(html, /系统状态/);
  assert.match(html, /磁盘 <b class="mono ">—<\/b>/);
  assert.ok(!/数据目录|音乐库/.test(html), "no empty meter for a missing volume");
  const empty = h.paint([]);
  assert.match(empty, /磁盘 <b class="mono ">—<\/b>/);
});

test("only the three leading filesystems are listed", () => {
  const h = harness();
  const rows = [disk("/srv/data", "data", 1 * GB, 4 * GB)];
  for (const name of ["music", "nas", "extra"]) rows.push(disk("/mnt/zephyr/" + name, "music", 2 * GB, 4 * GB));
  const html = h.paint(rows);
  assert.equal(html.split("m-track").length - 1, 4, "one CPU meter plus three disk meters");
  assert.ok(!/extra/.test(html), "the fourth volume is left out rather than crowding the card");
});

test("disk copy follows the interface language", () => {
  const h = harness();
  const html = h.paint([disk("/srv/hifihub/data", "data", 4 * GB, 8 * GB), disk("/mnt/zephyr/music", "music", 1 * GB, 4 * GB)], "en");
  assert.match(html, /Disk/);
  assert.match(html, /Data folder/);
  assert.match(html, /Music library/);
});
