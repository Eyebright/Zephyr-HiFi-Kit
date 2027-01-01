"use strict";

// Marketing-site guard: the landing page is Simplified Chinese, the three language
// pages cross-reference each other, and the per-language background music is a synthesised
// piano score with no audio payload anywhere in the tree. Everything here is static analysis of docs/.
const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const path = require("node:path");

const docs = path.join(__dirname, "..", "..", "docs");
const read = f => fs.readFileSync(path.join(docs, f), "utf8");
const PAGES = { "index.html": "zh-CN", "zh-Hant.html": "zh-Hant", "en.html": "en" };
const URLS = { "index.html": "https://zephyr.hk/", "zh-Hant.html": "https://zephyr.hk/zh-Hant.html", "en.html": "https://zephyr.hk/en.html" };
const ALTERNATES = [
  ["zh-Hant", "https://zephyr.hk/zh-Hant.html"],
  ["zh-CN", "https://zephyr.hk/"],
  ["en", "https://zephyr.hk/en.html"],
  ["x-default", "https://zephyr.hk/"]
].map(([code, href]) => '<link rel="alternate" hreflang="' + code + '" href="' + href + '">').join("\n");

// Simplified-only glyphs. 后/里/为 are context-dependent in principle, but this page's
// copy is prose where Traditional uses 後/裡/為, so they stay fenced as a regression tripwire.
const MUST_NOT_APPEAR = ["风", "乐", "设", "时", "术", "显", "图", "数", "据", "库", "认", "复", "队", "储",
  "网", "络", "务", "门", "闭", "长", "间", "问", "题", "实", "让", "说", "语", "请", "关", "飞", "马",
  "高", "从", "个", "么", "儿", "几", "为", "后", "里", "签"];

test("the landing page is the Simplified Chinese one", () => {
  const html = read("index.html");
  assert.match(html, /^<html lang="zh-CN">/m, "index.html must announce zh-CN");
  assert.equal(html.indexOf('<link rel="canonical" href="https://zephyr.hk/">') > 0, true, "index.html is the canonical root");
  assert.match(html, /<meta property="og:locale" content="zh_CN">/);
  assert.match(html, /"inLanguage": "zh-CN"/);
  const en = read("en.html");
  assert.match(en, /^<html lang="en">/m, "English lives on en.html now");
  assert.equal(fs.existsSync(path.join(docs, "bgm.js")), false, "the standalone bgm script merged into app.js");
});

test("the zh-Hant page carries no simplified-only glyph", () => {
  const html = read("zh-Hant.html");
  const hits = MUST_NOT_APPEAR.filter(ch => html.includes(ch));
  assert.deepEqual(hits, [], "simplified residue in zh-Hant.html: " + hits.join(""));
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
  for (const href of ["/", "/zh-Hant.html", "/en.html"]) {
    assert.ok(nf.includes('href="' + href + '"'), "404 links " + href);
  }
  assert.ok(nf.includes(ALTERNATES), "404 carries the hreflang set");
  const sm = read("sitemap.xml");
  for (const url of Object.values(URLS)) assert.ok(sm.includes("<loc>" + url + "</loc>"), "sitemap lists " + url);
  assert.equal((sm.match(/<url>/g) || []).length, 3, "sitemap has exactly three pages");
  // The legacy zh.html URL stays alive as a redirect stub so old bookmarks land on the simplified root.
  const stub = read("zh.html");
  assert.ok(stub.includes('http-equiv="refresh" content="0; url=./"'), "legacy zh.html redirects to the simplified landing");
  assert.ok(stub.includes('<link rel="canonical" href="https://zephyr.hk/">'), "stub canonical points at the root");
});

test("background music is one synthesised piano track per page language, with no audio files", () => {
  const box = { window: {} };
  vm.createContext(box);
  vm.runInContext(read(path.join("bgm", "config.js")), box);
  const cfg = box.window.ZEPHYR_BGM;
  assert.ok(cfg && cfg.tracks, "bgm/config.js must publish window.ZEPHYR_BGM");
  assert.equal(cfg.engine, "piano-synth", "the site renders its music instead of shipping it");
  assert.equal(typeof cfg.volume, "number");
  assert.ok(cfg.volume > 0 && cfg.volume <= 1, "the piano bus needs a sane volume");
  assert.match(cfg.storageKey, /^[\w-]+$/);
  // The G-major ambient bed was the reason the switch felt broken; it is gone, and so is its knob.
  assert.equal("ambience" in cfg, false, "no mix level for a bed that no longer exists");
  assert.deepEqual(Object.keys(cfg).sort(), ["arp", "engine", "storageKey", "tracks", "volume"],
    "the score config exposes nothing but the piano");
  assert.deepEqual(Object.keys(cfg.tracks).sort(), ["en", "zh-CN", "zh-Hant"], "one track per site language");
  assert.deepEqual(Object.keys(PAGES).map(f => PAGES[f]).sort(), Object.keys(cfg.tracks).sort(),
    "track keys must mirror the page languages");
  for (const [code, t] of Object.entries(cfg.tracks)) {
    assert.ok(t.title && t.title.trim() === t.title && t.title.length > 1, code + " needs a title");
    assert.ok(t.bpm >= 50 && t.bpm <= 80, code + " must stay in the quiet-piano tempo band");
    assert.ok(t.root >= 45 && t.root <= 72, code + " root must sit in the piano's low-mid register");
    const mode = Array.from(t.mode, Number); // the config runs in a vm realm; compare plain numbers
    assert.deepEqual(mode, [...mode].sort((a, b) => a - b), code + " mode must ascend");
    assert.equal(new Set(mode).size, 7, code + " mode needs seven distinct degrees");
    assert.ok(mode[0] === 0 && mode[6] <= 11, code + " mode must start on the root and stay inside the octave");
    assert.equal(t.chords.length * 4, t.loopBeats, code + " loop has to land on the bar line");
    assert.ok(t.chords.length >= 4, code + " needs a progression, not a vamp");
    for (const chord of t.chords) {
      assert.equal(chord.length, 3, code + " chords are triads");
      for (const d of chord) assert.ok(Number.isInteger(d) && d >= 0 && d <= 13, code + " chord degree out of range: " + d);
    }
    assert.ok(t.melody.length >= 8, code + " melody is empty");
    for (const note of t.melody) {
      assert.equal(note.length, 3, code + " melody notes are [degree, beat, beats]");
      const [deg, beat, dur] = note;
      assert.ok(Number.isInteger(deg) && deg >= 0 && deg <= 13, code + " melody degree out of range: " + deg);
      assert.ok(beat >= 0 && beat < t.loopBeats, code + " melody starts outside the loop: " + beat);
      assert.ok(dur >= 0.5 && dur <= 8 && beat + dur <= t.loopBeats, code + " melody note overruns the loop at " + beat);
    }
    assert.ok(new Set(t.melody.map(n => n[1])).size >= 6, code + " melody needs notes spread across the form");
  }
  const scores = Object.values(cfg.tracks).map(t => JSON.stringify([t.mode, t.chords, t.melody, t.bpm]));
  assert.equal(new Set(scores).size, scores.length, "the three languages must not be the same piece");
  assert.deepEqual(Object.values(cfg.tracks).map(t => t.title).filter((v, i, a) => a.indexOf(v) !== i), [],
    "track titles must be unique");
  assert.notDeepEqual(Array.from(cfg.tracks["zh-Hant"].mode, Number), Array.from(cfg.tracks["zh-CN"].mode, Number),
    "the pieces differ in mode as well as score");

  // Nothing to download: no audio payloads anywhere under docs/.
  const media = [];
  (function walk(dir) {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      if (entry.name === "marketing" || entry.name === "node_modules") continue;
      const abs = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(abs);
      else if (/\.(mp3|m4a|aac|ogg|oga|opus|wav|flac)$/i.test(entry.name)) media.push(path.relative(docs, abs));
    }
  })(docs);
  assert.deepEqual(media.sort(), [], "the site must not carry audio files: " + media.join(" "));

  // The note the switch points at must exist and describe the synthesis, not a licence to someone else.
  const lic = read(path.join("bgm", "LICENSE.md"));
  assert.match(lic, /合成/, "bgm/LICENSE.md explains the synth");
  assert.equal(/Kevin MacLeod|incompetech|CC-BY|占位/.test(lic), false, "no third-party recording attribution left behind");
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.match(html, /<script src="bgm\/config\.js"><\/script>\n<script src="app\.js\?v=[^"]+"><\/script>/,
      file + " loads the score table before the cache-versioned app");
    assert.equal((html.match(/id="bgm"/g) || []).length, 1, file + " has one music toggle");
    assert.equal(html.includes('id="snd"'), false, file + " has no separate sound master switch");
    assert.equal((html.match(/data-bgm-credit/g) || []).length, 1, file + " has one attribution slot");
    assert.ok(html.includes('href="bgm/LICENSE.md"'), file + " links the licence note");
    assert.equal(/incompetech|Kevin MacLeod/.test(html), false, file + " must not still credit a recording");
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
  // One audio path only: the piano is the sole background source, so the switch has nothing to leak.
  assert.match(js, /this\.bgmGain\.connect\(this\.analyser\);/, "the music switch owns the analyser feed");
  assert.match(js, /dry\.connect\(this\.bgmGain\);/, "the piano bus is the only source feeding the music switch");
  assert.equal(/AMBIENCE|this\.bed|\blfo\b/.test(js), false, "the ambient bed, its filter and its modulators are gone");
  // Building the graph must not start anything: the bed used to open five oscillators plus five LFOs
  // here and keep them running for the whole visit, audible through nothing but a master switch
  // that has since been removed as well.
  const initBody = (js.match(/init: function \(\) \{[\s\S]*?\n    \},/) || [""])[0];
  assert.ok(initBody.length > 200, "the audio graph still gets built in init()");
  assert.equal(/createOscillator|createBufferSource|\.start\(/.test(initBody), false, "init() leaves no source running");
  assert.equal(/\.start\(\s*\)/.test(js), false, "every oscillator is scheduled with a start time and stopped again");
  assert.match(js, /if \(bgmOn && running\) this\.startLoop\(\); else this\.stopLoop\(\);/,
    "the scheduler has exactly one arming rule, so no path can leave sound behind");
  assert.equal(/#snd|snd-txt|paintSnd|setOn\b|this\.on\b/.test(js), false,
    "the sound master switch was removed, not left hidden behind a disabled state");
  assert.equal(js.includes("playFile"), false, "the old file-playback path is gone");
  // The scheduler used to re-anchor a floating start time whenever the timer ran late, which
  // stalled the piece after one bar. It now walks a monotonic per-bar timeline.
  assert.match(js, /this\.loopNext \+= barDur;/, "the loop advances one bar per step");
  assert.equal(js.includes("loopAt"), false, "no re-anchorable timeline origin left in the loop");
  // Re-arming used to rewind the counter, so the bars still queued in the lookahead played against
  // a fresh pass at the same instant. Switching back on now continues the grid that is already live.
  assert.equal(js.includes("this.loopBar = 0"), false, "arming must not rewind the bar grid");
  assert.match(js, /if \(!this\.loopNext \|\| this\.loopNext < this\.ctx\.currentTime\) this\.loopNext =/,
    "arming keeps a queue that is already ahead of the clock");
  assert.match(js, /bar % \(bars \|\| 1\)\) \* 4/, "the melody re-reads the loop on every repeat");
  assert.equal((js.match(/new Audio\(/g) || []).length, 0, "the site must not create an audio element");
  assert.equal(js.includes("createMediaElementSource"), false, "no media element owner anywhere");
  assert.equal(/500 Miles|Hedy West|Reawakening|There is Romance|Clear Air/.test(js), false,
    "no transcribed or placeholder recording is named by the site script");
});

test("P1 copy governance: zh-CN vocabulary fence, first-mention glosses, share blurbs", () => {
  const tw = read("zh-Hant.html"), cn = read("index.html");
  // The Simplified Chinese page must stay on mainland vocabulary end to end.
  for (const w of ["喇叭", "裝置", "佇列", "取樣", "位元完美", "位完美", "每台装置"]) {
    assert.equal(cn.includes(w), false, "index.html must not carry " + w);
  }
  assert.ok(cn.includes("比特完美"), "index.html standardises on 比特完美");
  // And the Traditional page must not pick up the Simplified coinages.
  for (const w of ["音箱", "队列", "采样率", "比特完美", "主屏幕", "每台装置", "设备直接"]) {
    assert.equal(tw.includes(w), false, "zh-Hant.html must not carry " + w);
  }
  assert.ok(tw.includes("位元完美") && tw.includes("主螢幕"), "zh-Hant.html keeps 位元完美 / 主螢幕");
  // First visible mention of each acronym carries a plain-language gloss, per page language.
  const GLOSSES = {
    "zh-Hant.html": ["DoP（", "MQA（", "AAudio（", "SRC（", "mDNS（", "ZAT 協議（", "DAC（"],
    "index.html": ["DoP（", "MQA（", "AAudio（", "SRC（", "mDNS（", "ZAT 协议（", "DAC（"],
    "en.html": ["DoP (", "MQA (", "AAudio (", "SRC (", "mDNS (", "ZAT protocol (", "DAC ("]
  };
  for (const [file, glosses] of Object.entries(GLOSSES)) {
    const html = read(file);
    for (const g of glosses) assert.ok(html.includes(g), file + " is missing the gloss for " + g);
  }
  // Decision-point highlights and the deep-dive fold exist on every page.
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.ok((html.match(/class="hl"/g) || []).length >= 2, file + " highlights the buying reasons");
    assert.equal((html.match(/<details class="dev">/g) || []).length, 1, file + " folds the FAQ deep-dive once");
    assert.ok(html.includes("拷走一个文件") || html.includes("拷走一個檔案") || html.includes("copying one file"),
      file + " sells the single-file library in plain words");
  }
  // Three share presets per page, all on the current release, none disparaging competitors.
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.equal((html.match(/share-code/g) || []).length, 3, file + " has exactly three share presets");
    assert.equal((html.match(/data-copy-text/g) || []).length, 3, file + " routes share copies through the text toast");
    const grid = html.split('class="share-grid"')[1] || "";
    assert.equal((grid.match(/<pre>/g) || []).length, 3, file + " share grid holds exactly three blurbs");
    const share = [...grid.matchAll(/<pre>([^]*?)<\/pre>/g)].map(m => m[1]).join("\n");
    assert.ok(share.includes("v1.26"), file + " share copy names the live version");
    assert.equal(/v1\.16|更好|吊裝|秒殺|碾壓|far better|crush/.test(share), false,
      file + " share copy stays factual about competitors and versions");
  }
});

// Phase A5: light/dark theming ships on the marketing pages, not just the console.
test("every language page boots the theme before stylesheets", () => {
  for (const f of Object.keys(PAGES)) {
    const html = read(f);
    const boot = html.indexOf('data-theme-pref');
    assert.ok(boot > 0, f + ": theme bootstrap script missing");
    assert.ok(boot < html.indexOf('<script src="app.js'), f + ": bootstrap must precede app.js");
    const style = html.indexOf('<link rel="stylesheet"');
    assert.ok(style > 0 && boot < style, f + ": bootstrap must run before stylesheets");
    assert.match(html, /localStorage\.getItem\("zephyr-theme"\)/, f + ": must read the shared storage key");
  }
});

test("theme-color metas come in a dark/light pair on every page", () => {
  for (const f of Object.keys(PAGES)) {
    const html = read(f);
    assert.match(html, /<meta name="theme-color" media="\(prefers-color-scheme: dark\)" content="#07090d">/, f);
    assert.match(html, /<meta name="theme-color" media="\(prefers-color-scheme: light\)" content="#f6f4ef">/, f);
    assert.equal(html.match(/name="theme-color"/g).length, 2, f + ": exactly the paired theme-color metas");
  }
});

test("every page carries the theme toggle chip", () => {
  for (const f of Object.keys(PAGES)) {
    const html = read(f);
    assert.ok(html.includes('id="theme-toggle"'), f + ": toggle button missing");
    for (const ic of ["theme-ic-auto", "theme-ic-light", "theme-ic-dark"]) {
      assert.ok(html.includes(ic), f + ": missing icon " + ic);
    }
  }
});

test("site stylesheet keeps the sentinel with generated light blocks", () => {
  const css = read("style.css");
  assert.ok(css.includes("/* @tokens:start"), "sentinel start missing");
  assert.ok(css.includes("/* @tokens:end */"), "sentinel end missing");
  assert.match(css, /^\[data-theme="light"\]\{$/m, "generated light block missing");
  assert.match(css, /@media \(prefers-color-scheme: light\)\{/, "no-JS light fallback missing");
  assert.match(css, /:root:not\(\[data-theme\]\)\{/, "fallback must stay opt-out once JS sets data-theme");
  assert.match(css, /color-scheme:dark;/, "dark color-scheme line missing");
});

test("no baked colors survive in site CSS outside the sentinel", () => {
  const css = read("style.css");
  const outside = css.slice(css.indexOf("/* @tokens:end */"));
  assert.equal((outside.match(/#[0-9a-fA-F]{3,8}\b/g) || []).length, 0, "hex literal outside @tokens block");
  assert.equal((outside.match(/rgba?\(\s*\d/g) || []).length, 0, "raw rgb(a) literal outside @tokens block");
});

test("site canvas and hue picker are theme-aware", () => {
  const js = read("app.js");
  assert.ok(js.includes("fleetPalette"), "fleet palette snapshot missing");
  assert.ok(!/setProperty\("--amber"/.test(js), "inline --amber writes would pin the hue across themes");
  assert.ok(js.includes('"--amber-user"') && js.includes('"--amber-user-ink"'), "hue picker must write both -user layers");
  assert.ok(js.includes("removeProperty"), "reset must clear the -user properties");
  assert.ok(js.includes('localStorage.getItem(THEME_KEY)') || js.includes("themePref"), "theme preference must persist via zephyr-theme");
});

// The download center pins the live release: hero positioning, an independent section
// carrying the real byte sizes and SHA256SUMS values, plus scenario and comparison blocks.
const V126_ASSETS = {
  "Zephyr-HiFi-Kit-server-1.26.tar.gz": [80796314, "2aa68a8863b5bc0ad66379b94cbdf7ccb63fff2cd012ee5a9ea880a2dda7118b"],
  "Zephyr-HiFi-Kit-server-1.26-audio-amd64.tar.gz": [58738250, "56a3a653a4d2eb396c6b16133d39ae0b0d3a51412660e67fd6cdadedd5a09034"],
  "Zephyr-HiFi-Kit-server-1.26-audio-arm64.tar.gz": [53898689, "cbe4540a1db681bdd727ef5e739784c000b404472404d7ccf5521aad2d9d45cc"],
  "Zephyr-HiFi-Kit-server-1.26-windows-amd64-setup.exe": [39313305, "540fd1c60c5e7baf092810f9f928f43d51a89ab04800c58b4cb9bd94055ec2aa"],
  "Zephyr-HiFi-Kit-server-1.26-windows-amd64.zip": [44357827, "778c8c8e66dc67890b98e684b08f8bc87bddf30f2236b17006e8fd083a6e443c"],
  "Zephyr-HiFi-Kit-terminal-1.26-linux-amd64.deb": [4971100, "ec0e1c7a93e9efda85feeea2080eee110135433482962510ff20c9d07cbf4e02"],
  "Zephyr-HiFi-Kit-terminal-1.26-linux-arm64.deb": [4496552, "c28269624eace0e41e836e04c622f716ef9b3696d58884de7d7e3ec1c6ac6523"],
  "Zephyr-HiFi-Kit-terminal-1.26-linux-armhf.deb": [4729850, "451da2903f57457d8f780373423a41e845a80f74e922b3ad08a6b1e0f6c53d74"],
  "Zephyr-HiFi-Kit-terminal-1.26-audio-amd64.tar.gz": [18215897, "78c6235e2de9a3578495c58455e2433ee8ea9a24b4102afec3188b9ab276be6a"],
  "Zephyr-HiFi-Kit-terminal-1.26-audio-arm64.tar.gz": [16521709, "6a2bca9a290068ff30fc224fa2b5f182ce2d5a84ebf1e9185777ff5c567ed0fe"],
  "Zephyr-HiFi-Kit-terminal-1.26-audio-armhf.tar.gz": [9502613, "b1d1d539ac46cb1fb44e5f969c9c6cb69ebbe89d05e10675fd58c5d354ca4e71"],
  "Zephyr-HiFi-Kit-server-1.26-docker-amd64.tar.gz": [225272920, "93555f97227600f788d61e5335621541fe84e0e7e79b78ac64f79a7b2171f7f8"],
  "Zephyr-HiFi-Kit-server-1.26-docker-arm64.tar.gz": [204440614, "837dd2de1a7ef6863f500e1ad3968105042fa0d324006b2691fe5d892c8cff73"]
};

test("download center lists real v1.26 asset sizes and copyable checksums", () => {
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.ok(html.includes('id="download"'), file + " has a download center section");
    assert.equal((html.match(/data-sha="/g) || []).length, 13, file + " lists thirteen checksummed assets");
    assert.equal((html.match(/class="dl-size"/g) || []).length, 13, file + " shows a size for every checksummed asset");
    assert.ok(html.includes("ghcr.io/eyebright/zephyr-hifi-kit-server:1.26"), file + " keeps the NAS pull command");
    assert.equal((html.match(/data-copy-text/g) || []).length, 3, file + " checksum buttons must not inflate the share toast count");
    for (const [name, [bytes, sha]] of Object.entries(V126_ASSETS)) {
      const at = html.indexOf("<b>" + name + "</b>");
      assert.ok(at > 0, file + " is missing asset " + name);
      const row = html.slice(at, at + 700);
      assert.ok(row.includes('data-sha="' + sha + '"'), file + ": " + name + " checksum must match SHA256SUMS");
      assert.ok(row.includes((bytes / 1048576).toFixed(1) + " MB"), file + ": " + name + " size must match the release bytes");
    }
  }
});

test("scenarios and comparison stay factual and non-disparaging", () => {
  const DISCLAIM = { "index.html": "不构成优劣评判", "zh-Hant.html": "不構成優劣評判", "en.html": "not a ranking" };
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    const plans = (html.split('id="plans"')[1] || "").split("</section>")[0];
    const cmp = (html.split('id="compare"')[1] || "").split("</section>")[0];
    assert.ok(plans.includes("plan-grid") && cmp.includes("cmp-t"), file + " carries both new sections");
    assert.equal((plans.match(/class="plan-card/g) || []).length, 4, file + " carries four scenario plans");
    assert.ok(cmp.includes(DISCLAIM[file]), file + " comparison disclaims ranking");
    for (const rival of ["moOde", "Volumio", "Roon", "Jellyfin"]) assert.ok(cmp.includes(rival), file + " names " + rival);
    for (const chunk of [plans, cmp]) {
      assert.equal(/秒杀|秒殺|碾压|碾壓|吊打|更好|far better|crush/i.test(chunk), false,
        file + " new sections must stay non-disparaging");
    }
  }
});

test("hero leads with the 30-second self-check and a quick-install path", () => {
  const HERO_LINE = { "index.html": "一个曲库，", "zh-Hant.html": "一個曲庫，", "en.html": "One library." };
  for (const file of Object.keys(PAGES)) {
    const html = read(file);
    assert.ok(html.includes(HERO_LINE[file]), file + " keeps the original hero slogan in the H1");
    assert.equal(html.includes("h1-brand"), false, file + " has no H1 brand prefix");
    const cta = (html.split('class="hero-cta')[1] || "").split("</div>")[0];
    assert.ok(cta.includes('href="#check"'), file + " primary CTA lands on the 30-second self-check");
    assert.equal(cta.includes("#demo-play"), false, file + " hero must not promise an online demo the site does not run");
    assert.ok(cta.includes('href="#download"'), file + " secondary CTA leads to the download center");
    assert.ok(html.includes('<details class="fold rv" id="demo-play">'), file + " demo fold stays deep-linkable inside the real-interface section");
    assert.ok(html.includes('data-spy="download"'), file + " nav spies the download center");
    assert.equal(html.includes('data-spy="install"'), false, file + " stale install spy is gone");
  }
  const js = read("app.js");
  assert.ok(js.includes('getElementById("demo-play")'), "app.js auto-opens the demo fold");
  assert.ok(js.includes('$$(".dl-sha")'), "app.js binds the checksum copy buttons");
});
