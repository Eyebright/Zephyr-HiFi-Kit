"use strict";

// Marketing-site guard: the landing page is Traditional Chinese, the three language
// pages cross-reference each other, and the per-language background-music placeholders
// are the files the pages actually load. Everything here is static analysis of docs/.
const test = require("node:test");
const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const vm = require("node:vm");
const fs = require("node:fs");
const path = require("node:path");

const docs = path.join(__dirname, "..", "..", "docs");
const read = f => fs.readFileSync(path.join(docs, f), "utf8");
const PAGES = { "index.html": "zh-Hant", "zh.html": "zh-CN", "en.html": "en" };
const URLS = { "index.html": "https://zephyr.hk/", "zh.html": "https://zephyr.hk/zh.html", "en.html": "https://zephyr.hk/en.html" };
const ALTERNATES = [
  ["zh-Hant", "https://zephyr.hk/"],
  ["zh-CN", "https://zephyr.hk/zh.html"],
  ["en", "https://zephyr.hk/en.html"],
  ["x-default", "https://zephyr.hk/"]
].map(([code, href]) => '<link rel="alternate" hreflang="' + code + '" href="' + href + '">').join("\n");

// Simplified-only glyphs. 后/里/为 are context-dependent in principle, but this page's
// copy is prose where Traditional uses 後/裡/為, so they stay fenced as a regression tripwire.
const MUST_NOT_APPEAR = ["风", "乐", "设", "时", "术", "显", "图", "数", "据", "库", "认", "复", "队", "储",
  "网", "络", "务", "门", "闭", "长", "间", "问", "题", "实", "让", "说", "语", "请", "关", "飞", "马",
  "高", "从", "个", "么", "儿", "几", "为", "后", "里", "签"];

test("the landing page is the Traditional Chinese one", () => {
  const html = read("index.html");
  assert.match(html, /^<html lang="zh-Hant">/m, "index.html must announce zh-Hant");
  assert.equal(html.indexOf('<link rel="canonical" href="https://zephyr.hk/">') > 0, true, "index.html is the canonical root");
  assert.match(html, /<meta property="og:locale" content="zh_TW">/);
  assert.match(html, /"inLanguage": "zh-Hant"/);
  const en = read("en.html");
  assert.match(en, /^<html lang="en">/m, "English lives on en.html now");
  assert.equal(fs.existsSync(path.join(docs, "bgm.js")), false, "the standalone bgm script merged into app.js");
});

test("the zh-Hant page carries no simplified-only glyph", () => {
  const html = read("index.html");
  const hits = MUST_NOT_APPEAR.filter(ch => html.includes(ch));
  assert.deepEqual(hits, [], "simplified residue in index.html: " + hits.join(""));
});

test("every language page declares the same alternate set", () => {
  for (const [file, lang] of Object.entries(PAGES)) {
    const html = read(file);
    assert.match(html, new RegExp('^<html lang="' + lang + '">', "m"), file + " lang attribute");
    assert.ok(html.includes(ALTERNATES), file + " must list all four hreflang alternates");
    assert.ok(html.includes('<link rel="canonical" href="' + URLS[file] + '">'), file + " canonical");
    assert.ok(html.includes('<meta property="og:url" content="' + URLS[file] + '">'), file + " og:url");
  }
  const map = { "zh-Hant": "zh_TW", "zh-CN": "zh_CN", "en": "en_US" };
  for (const [file, lang] of Object.entries(PAGES)) {
    assert.match(read(file), new RegExp('<meta property="og:locale" content="' + map[lang] + '">'), file + " og:locale");
  }
});

test("the language switch offers exactly the other two languages", () => {
  const other = f => Object.keys(PAGES).filter(x => x !== f);
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    const chips = [...html.matchAll(/<a class="lang-switch" href="([^"]+)" hreflang="([^"]+)" lang="\2"/g)]
      .map(m => [m[1], m[2]]);
    const header = chips.slice(0, 2), footer = chips.slice(2, 4);
    assert.equal(chips.length, 4, file + " needs two chips in the header and two in the footer");
    for (const set of [header, footer]) {
      assert.deepEqual(set.map(x => x[0]).sort(), other(file).sort(), file + " switch targets");
      for (const [href, code] of set) {
        assert.equal(PAGES[href], code, file + " chip hreflang for " + href);
      }
    }
    assert.equal(html.includes('href="index.html" hreflang="en"'), false, file + " must not still call index.html English");
  }
});

test("the 404 page and the sitemap cover all three languages", () => {
  const nf = read("404.html");
  for (const href of ["/", "/zh.html", "/en.html"]) {
    assert.ok(nf.includes('href="' + href + '"'), "404 links " + href);
  }
  assert.ok(nf.includes(ALTERNATES), "404 carries the hreflang set");
  const sm = read("sitemap.xml");
  for (const url of Object.values(URLS)) assert.ok(sm.includes("<loc>" + url + "</loc>"), "sitemap lists " + url);
  assert.equal((sm.match(/<url>/g) || []).length, 3, "sitemap has exactly three pages");
});

test("background music is configured per page language and the files are the configured ones", () => {
  const box = { window: {} };
  vm.createContext(box);
  vm.runInContext(read(path.join("bgm", "config.js")), box);
  const cfg = box.window.ZEPHYR_BGM;
  assert.ok(cfg && cfg.tracks, "bgm/config.js must publish window.ZEPHYR_BGM");
  assert.equal(typeof cfg.volume, "number");
  assert.match(cfg.storageKey, /^[\w-]+$/);
  const tracks = cfg.tracks;
  assert.deepEqual(Object.keys(tracks).sort(), ["en", "zh-CN", "zh-Hant"], "one track per site language");
  for (const [code, t] of Object.entries(tracks)) {
    assert.ok(t.file && t.title && t.placeholderFor && t.sha256_16 && t.bytes, code + " track is fully described");
    assert.deepEqual(Object.keys(PAGES).map(f => PAGES[f]).sort(), Object.keys(tracks).sort(),
      "track keys must mirror the page languages");
    const abs = path.join(docs, ...t.file.split("/"));
    assert.equal(fs.existsSync(abs), true, code + " references an existing file: " + t.file);
    const buf = fs.readFileSync(abs);
    assert.equal(buf.length, t.bytes, code + " byte size drifted from the config");
    assert.equal(crypto.createHash("sha256").update(buf).digest("hex").slice(0, 16), t.sha256_16, code + " audio digest drifted");
    assert.equal(buf.slice(0, 3).toString("latin1"), "ID3", code + " is not a tagged mp3");
  }
  // The licence note the attribution relies on must exist and name the source.
  const lic = read(path.join("bgm", "LICENSE.md"));
  assert.match(lic, /Kevin MacLeod/);
  assert.match(lic, /CC-BY-4\.0|Creative Commons/);
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.match(html, /<script src="bgm\/config\.js"><\/script>\n<script src="app\.js"><\/script>/,
      file + " loads the track table before the app");
    assert.equal((html.match(/id="bgm"/g) || []).length, 1, file + " has one music toggle");
    assert.equal((html.match(/data-bgm-credit/g) || []).length, 1, file + " has one attribution slot");
    assert.ok(html.includes('href="bgm/LICENSE.md"'), file + " links the licence note");
  }
});

test("site copy resolves through the three-way translator", () => {
  const js = read("app.js");
  assert.equal(/\bvar ZH\b/.test(js), false, "the two-way language flag is gone");
  assert.match(js, /function T\(en, cn, tw\)/);
  assert.match(js, /zh-Hant/, "app.js recognises the Traditional landing page");
  const unpaired = [];
  for (const m of js.matchAll(/T\(\s*"((?:[^"\\]|\\.)*)"\s*,\s*"((?:[^"\\]|\\.)*)"\s*\)/g)) {
    if (MUST_NOT_APPEAR.some(ch => m[2].includes(ch))) unpaired.push(m[2].slice(0, 28));
  }
  assert.deepEqual(unpaired, [], "T() calls whose Chinese copy needs a Traditional form: " + unpaired.join(" | "));
  // One audio path only: the track is routed through the page graph, never a second element owner.
  assert.match(js, /createMediaElementSource/);
  assert.equal((js.match(/new Audio\(/g) || []).length, 1, "exactly one audio element for the site");
});
