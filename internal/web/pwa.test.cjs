"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
const source = name => fs.readFileSync(path.join(assets, name), "utf8");
const origin = "https://controller.test";
const HINT_KEY = "zephyr.pwa.installHint";
const tick = () => new Promise(resolve => setImmediate(resolve));

function eventTarget(extra = {}) {
  const handlers = new Map();
  return Object.assign({
    addEventListener(type, handler) {
      if (!handlers.has(type)) handlers.set(type, []);
      handlers.get(type).push(handler);
    },
    dispatch(type, event = {}) { return Promise.all((handlers.get(type) || []).map(handler => handler(event))); }
  }, extra);
}

function workerHarness() {
  const store = new Map(), fetched = [], deleted = [];
  let fetcher = request => assetResponse(new URL(request.url).pathname), failPut = "";
  const caches = {
    has: async name => store.has(name),
    keys: async () => [...store.keys()],
    delete: async name => { deleted.push(name); return store.delete(name); },
    async open(name) {
      if (!store.has(name)) {
        const values = new Map();
        store.set(name, {
          values,
          async match(url) { return values.get(String(url))?.clone(); },
          async put(url, response) {
            if (String(url).endsWith(failPut) && failPut) throw new Error("storage quota");
            values.set(String(url), response.clone());
          }
        });
      }
      return store.get(name);
    }
  };
  const self = eventTarget({
    location: { origin },
    skipWaiting() { assert.fail("must not force a new worker onto old pages"); },
    clients: { claim() { assert.fail("must not claim already loaded pages"); } }
  });
  const context = vm.createContext({
    self, caches, URL, Request, Response, Set,
    fetch: async request => { fetched.push(request); return fetcher(request); }
  });
  vm.runInContext(source("sw.js"), context);
  const evaluate = code => vm.runInContext(code, context);
  return {
    caches, store, fetched, deleted, self,
    paths: Array.from(evaluate("STATIC_PATHS")),
    name: evaluate("CACHE_NAME"), prefix: evaluate("CACHE_PREFIX"),
    set fetch(fn) { fetcher = fn; },
    set failPut(value) { failPut = value; },
    async lifecycle(type) {
      let work;
      await self.dispatch(type, { waitUntil(promise) { work = promise; } });
      return work;
    },
    async request(url, options = {}, clientId = "page") {
      let intercepted = false, response;
      const pending = [];
      await self.dispatch("fetch", {
        clientId, resultingClientId: clientId,
        request: {
          url: new URL(url, origin).href, method: "GET", mode: "same-origin",
          destination: "script", credentials: "same-origin", headers: new Headers(), ...options
        },
        waitUntil(promise) { pending.push(promise); },
        respondWith(promise) { intercepted = true; response = promise; }
      });
      return { intercepted, response: await response, settled: Promise.all(pending) };
    }
  };
}

function assetResponse(url, body = "cached:" + url, overrides = {}) {
  const ext = path.extname(url);
  const type = {
    ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".png": "image/png",
    ".svg": "image/svg+xml", ".ico": "image/vnd.microsoft.icon", ".webmanifest": "application/manifest+json"
  }[ext];
  return new Response(body, { headers: { "Content-Type": type, "Cache-Control": "no-cache" }, ...overrides });
}

const navigation = { mode: "navigate", destination: "document" };

test("manifest provides root-scoped standalone installation with real branded PNG sizes", () => {
  const manifest = JSON.parse(source("manifest.webmanifest"));
  assert.equal(manifest.id, "/");
  assert.equal(manifest.start_url, "/");
  assert.equal(manifest.scope, "/");
  assert.equal(manifest.display, "standalone");
  assert.match(manifest.description, /offline playback is not supported/i);
  assert.deepEqual(manifest.icons.map(icon => icon.sizes).sort(), ["192x192", "512x512"]);
  for (const icon of manifest.icons) {
    const bytes = fs.readFileSync(path.join(assets, icon.src));
    assert.equal(bytes.subarray(0, 8).toString("hex"), "89504e470d0a1a0a");
    assert.equal(`${bytes.readUInt32BE(16)}x${bytes.readUInt32BE(20)}`, icon.sizes);
    assert.equal(icon.type, "image/png");
    assert.equal(icon.purpose, "any maskable");
  }
});

test("finite precache covers index assets and controller additions, never server config", () => {
  const h = workerHarness();
  const indexPaths = [...source("index.html").matchAll(/(?:src|href)="(\/[^"?#]+\.(?:js|css|png|svg|ico|webmanifest))"/g)]
    .map(match => match[1]);
  for (const asset of indexPaths) assert.ok(h.paths.includes(asset), asset);
  for (const asset of ["/controller.css", "/pwa.js", "/manifest.webmanifest"]) assert.ok(h.paths.includes(asset), asset);
  // 阶段 D3：手机底栏随 controller.js 迁入 /dist/islands.js 岛包。清单里必须同时
  // 落下这条资产，否则离线壳会为一个不再出屏的文件去抓取，整套装入直接判失败。
  // 阶段 D2c：曲库浏览屏同理——library-browser.js 现在是岛包里的 browse.js。
  assert.equal(h.paths.includes("/controller.js"), false, "/controller.js leaves the precache with the island migration");
  assert.equal(h.paths.includes("/library-browser.js"), false, "/library-browser.js leaves the precache with the library island migration");
  assert.ok(h.paths.includes("/library-browser.css"), "the library stylesheet stays a classic asset");
  // 阶段 D2c：收藏屏引擎同理——favorites.js 现在是岛包里的 packages/favorites/engine.js；
  // 样式表不受屏岛化影响，favorites.css 仍旧是 index.html 直接引的经典资产。
  assert.equal(h.paths.includes("/favorites.js"), false, "/favorites.js leaves the precache with the favorites island migration");
  assert.ok(h.paths.includes("/favorites.css"), "the favorites stylesheet stays a classic asset");
  // 阶段 D2c 子轮二：频谱画布引擎（packages/core/spectrum.js）也搬进 /dist/islands.js，
  // /spectrum.js 不再是出屏资产；预缓存里留个抓不到的条目会让整套装入直接失败。
  assert.equal(h.paths.includes("/spectrum.js"), false, "/spectrum.js leaves the precache with the spectrum engine migration");
  // 反向的一半：岛包必须真的带上曲库引擎。Rollup 按可达性裁剪模块，browse.js 是靠
  // 自身顶层的 Object.assign(ACT/CHG/globalThis, …) 才留在包里的；漏发布、被摇掉或
  // 岛没注册，症状都是离线壳照常装完、音乐库一片空白。这里钉住壳标签、宿主 id 句柄
  // 与几个只有引擎里才有的 ACT 键，让构建退化在测试里红，而不是在浏览器里。
  // 阶段 island-library 切块推广轮二：引擎与壳退出 islands.js，改由 /dist/island-library.js
  // 携带（islands.js 只登记 islandLibraryReady()，首次进曲库视图才抓），探针随之换载体；
  // 反向钉与预缓存钉同 player/favorites 口径。
  const bundle = source("dist/islands.js");
  const libraryBundle = source("dist/island-library.js");
  for (const needle of ["zephyr-library-browser", "lb-island", '"lb-open"', '"lb-album-select"', '"lb-artist-mode"']) {
    assert.ok(libraryBundle.includes(needle), `the island-library bundle must carry the library engine (${needle})`);
  }
  assert.equal(bundle.includes('"lb-album-select"'), false, "the islands bundle must no longer ship the library engine — the split would be cosmetic otherwise");
  assert.ok(h.paths.includes("/dist/island-library.js"), "the library island must be precached; the lazy kick needs it offline too");
  // 收藏屏这一半更要钉住：它的岛没有自己的 Custom Element，宿主容器（#ov-favorites 与
  // 「我喜欢的」页签区域）由主干 app.js 铺出。island-favorites 切块推广后引擎单独成
  // /dist/island-favorites.js（islands.js 求值即动态导入），探针随之换载体。宿主 id 与
  // 批量条/预览区/专辑墙的 ACT 键只存在于引擎里，拿它们当探针最稳；反向钉同样关键——
  // 引擎若还赖在 islands.js 里，切块就只是文件名游戏，boot 同步面一点没瘦。
  const favoritesBundle = source("dist/island-favorites.js");
  for (const needle of ['fav-list', '"favorite-preview-kind"', '"favorite-bulk-enqueue"', '"favorite-album-open"']) {
    assert.ok(favoritesBundle.includes(needle), `the island-favorites bundle must carry the favorites engine (${needle})`);
  }
  assert.equal(bundle.includes('"favorite-preview-kind"'), false, "the islands bundle must no longer ship the favorites engine");
  assert.ok(h.paths.includes("/dist/island-favorites.js"), "the favorites island must be precached; it rides no script tag");
  // 阶段 D2c 子轮一：播放器控制台屏幕簇同样是「无壳岛 + 纯副作用 import」——#ov-player
  // 骨架仍由主干铺出，开屏/睡眠/队列拖排/加轨/交接逻辑全在 packages/control/player.js。
  // 这些 ACT 键与函数名只存在于岛源里，主干一旦被误当成仍自带该簇，探针就会红。
  // 阶段 island-player 切块先行件：引擎退出 /dist/islands.js 的 boot 同步面，改由第二产物
  // /dist/island-player.js 携带（islands.js 求值即动态导入）。探针随之换载体——放错包，
  // 离线开屏就是一次 404 后彻底白屏。
  const playerBundle = source("dist/island-player.js");
  for (const needle of ['"ply-q-fullscreen"', '"sleep-set"', '"ply-save"', "plyAddLoad"]) {
    assert.ok(playerBundle.includes(needle), `the island-player bundle must carry the player console engine (${needle})`);
  }
  assert.equal(bundle.includes('"ply-q-fullscreen"'), false, "the islands bundle must no longer ship the player engine — the split would be cosmetic otherwise");
  assert.ok(h.paths.includes("/dist/island-player.js"), "the split island must be precached; it ships on no script tag, so the index scan cannot pull it in");
  // 阶段 D2c 子轮二：频谱画布引擎是「无壳引擎伴侣」——没有 Custom Element，全靠
  // islands.js 的侧挂 import 保持可达，再由岛体调 globalThis.plyFxHostBind?.() 让主干
  // app.js 把 PLY_FX_* 别名与唯一实例接上。前两根探针证明引擎本体在包里，第三根证明
  // 握手调用点没被摇树或改名磨掉；少了任何一根，离线壳都能装完而播放器背景板一片空白。
  for (const needle of ["zephyr-player-backdrop", "plyFxApplySpectrum", "plyFxHostBind"]) {
    assert.ok(bundle.includes(needle), `the islands bundle must carry the spectrum engine (${needle})`);
  }
  assert.equal(new Set(h.paths).size, h.paths.length);
  // F2: ZEPHYR_CONFIG is inlined into the shell, so there is no external
  // /server-config.js left to precache — an offline cold start cannot miss it.
  assert.equal(indexPaths.includes("/server-config.js"), false);
  assert.equal(h.paths.includes("/server-config.js"), false);
  assert.match(source("index.html"), /<script>"use strict";[\s\S]*?globalThis\.ZEPHYR_CONFIG = \{ serverBase: "" \};<\/script>/);
  assert.equal(h.paths.includes("/sw.js"), false);
  // Dynamic surfaces only: /api/... reads, media/cover/stream/token URLs and
  // query-carried config. "api" must stay anchored to a path segment, or the
  // static core script /api.js (阶段 C) trips it.
  assert.equal(h.paths.some(url => /\/api\/|media|cover|stream|token|\?/.test(url)), false);
});

test("install validates and caches a complete anonymous revalidated shell", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  assert.equal(h.fetched.length, h.paths.length);
  const cache = await h.caches.open(h.name);
  assert.equal(cache.values.size, h.paths.length);
  for (const request of h.fetched) {
    assert.ok(h.paths.includes(new URL(request.url).pathname));
    assert.equal(request.credentials, "omit");
    assert.equal(request.cache, "no-cache");
    assert.equal(request.redirect, "error");
    assert.equal(request.mode, "same-origin");
    assert.deepEqual([...request.headers], []);
  }
  const calls = h.fetched.length;
  await h.lifecycle("install");
  assert.equal(h.fetched.length, calls, "repeated installation must leave the active release intact");
});

test("missing assets returned as 200 SPA HTML abort installation without touching old caches", async () => {
  // 阶段 D3：被投毒的探针资产从 /controller.js 换成 /pwa.js（前者已随岛包下线）——
  // 这组断言只要求它是清单里的任意一项。
  for (const invalid of [
    new Response("SPA fallback", { headers: { "Content-Type": "text/html" } }),
    new Response("missing", { status: 404 }),
    new Response("private", { headers: { "Content-Type": "text/javascript", "Cache-Control": "private" } }),
    new Response("secret", { headers: { "Content-Type": "text/javascript", "Cache-Control": "no-store" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "Cookie" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "Authorization" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "*" } }),
    Object.defineProperty(assetResponse("/pwa.js"), "redirected", { value: true }),
    Object.defineProperty(assetResponse("/pwa.js"), "url", { value: "https://external.test/pwa.js" }),
    Object.defineProperty(assetResponse("/pwa.js"), "type", { value: "opaque" })
  ]) {
    const h = workerHarness();
    const old = h.prefix + "v0";
    await h.caches.open(old);
    await h.caches.open("unrelated-app");
    h.fetch = request => new URL(request.url).pathname === "/pwa.js" ? invalid : assetResponse(new URL(request.url).pathname);
    await assert.rejects(h.lifecycle("install"), /Invalid shell asset/);
    assert.equal(await h.caches.has(h.name), false);
    assert.equal(await h.caches.has(old), true);
    assert.equal(await h.caches.has("unrelated-app"), true);
  }
});

test("network and quota installation failures roll back without removing an older working shell", async () => {
  for (const failure of ["network", "quota"]) {
    const h = workerHarness(), old = h.prefix + "v0";
    await h.caches.open(old);
    if (failure === "network") h.fetch = () => { throw new Error("offline"); };
    else h.failPut = "/pwa.js";
    await assert.rejects(h.lifecycle("install"), /offline|quota/);
    assert.equal(await h.caches.has(h.name), false);
    assert.equal(await h.caches.has(old), true);
  }
});

test("activation cleans only owned snapshots, and only after a complete installation", async () => {
  const h = workerHarness(), old = h.prefix + "v0";
  await h.caches.open(old);
  await h.caches.open("another-app-shell-v1");
  await assert.rejects(h.lifecycle("activate"), /Incomplete/);
  assert.equal(await h.caches.has(old), true);
  await h.lifecycle("install");
  await h.lifecycle("activate");
  assert.equal(await h.caches.has(old), false);
  assert.equal(await h.caches.has(h.name), true);
  assert.equal(await h.caches.has("another-app-shell-v1"), true);
});

test("shell stays network-first while assets serve the snapshot and refresh in the background", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  h.fetch = request => assetResponse(new URL(request.url).pathname, "fresh release");
  for (const [url, options] of [["/", navigation], ["/index.html", navigation]]) {
    const result = await h.request(url, options);
    assert.equal(result.intercepted, true);
    assert.equal(await result.response.text(), "fresh release");
    // Runtime reads defer to the HTTP cache (max-age + ETag); only the
    // install snapshot forces revalidation.
    assert.equal(h.fetched.at(-1).cache, "default");
  }
  const asset = await h.request("/app.js", {});
  assert.equal(await asset.response.text(), "cached:/app.js", "stale-while-revalidate answers from the snapshot");
  assert.equal(h.fetched.at(-1).cache, "default");
  await asset.settled;
  const cache = await h.caches.open(h.name);
  assert.equal(await (await cache.match(origin + "/index.html")).text(), "cached:/index.html",
    "an asset refresh never rewrites the shell pointer");
  assert.equal(await (await cache.match(origin + "/app.js")).text(), "fresh release");
  assert.equal(await (await h.request("/app.js", {})).response.text(), "fresh release", "the next load converges");
  h.fetch = () => { throw new Error("offline"); };
  assert.equal(await (await h.request("/", navigation)).response.text(), "cached:/index.html");
  assert.equal(await (await h.request("/app.js", { headers: new Headers() })).response.text(), "fresh release");
});

test("an offline page stays on one snapshot; ordinary pages ride the snapshot through an outage", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  await h.request("/", navigation, "online-page");
  h.fetch = () => { throw new Error("intermittent outage"); };
  // Stale-while-revalidate: a snapshot asset answers even while the network
  // flaps, so one failed file no longer breaks an online page's scripts.
  assert.equal(await (await h.request("/app.js", {}, "online-page")).response.text(), "cached:/app.js");
  assert.equal(await (await h.request("/app.js", {}, "unknown-page")).response.text(), "cached:/app.js");
  assert.equal(await (await h.request("/", navigation, "offline-page")).response.text(), "cached:/index.html");
  h.fetch = request => assetResponse(new URL(request.url).pathname, "new incompatible release");
  const requests = h.fetched.length;
  assert.equal(await (await h.request("/app.js", {}, "offline-page")).response.text(), "cached:/app.js");
  assert.equal(await (await h.request("/style.css", { destination: "style" }, "offline-page")).response.text(), "cached:/style.css");
  assert.equal(h.fetched.length, requests, "offline shell must not switch releases on reconnect");
  // An ordinary page keeps working on the snapshot and converges after its
  // background refresh lands.
  const online = await h.request("/app.js", {}, "online-page");
  assert.equal(await online.response.text(), "cached:/app.js");
  await online.settled;
  assert.equal(await (await h.request("/app.js", {}, "online-page")).response.text(), "new incompatible release");
});

test("HTTP errors remain visible; an absent offline cache does not fabricate success", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  h.fetch = () => new Response("server unavailable", { status: 503 });
  assert.equal((await h.request("/", navigation)).response.status, 503);
  h.fetch = () => { throw new Error("offline"); };
  await h.caches.delete(h.name);
  assert.equal((await h.request("/", navigation)).response.type, "error");
});

test("browser navigation credentials never reach anonymous shell fetches or cache entries", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  for (const [url, options] of [["/", navigation], ["/app.js", {}], ["/style.css", { destination: "style" }]]) {
    const result = await h.request(url, { ...options, credentials: "include", headers: new Headers({ Cookie: "session=private" }) });
    assert.equal(result.intercepted, true);
    assert.equal(h.fetched.at(-1).credentials, "omit");
    assert.equal(h.fetched.at(-1).headers.has("Cookie"), false);
  }
  h.fetch = () => { throw new Error("offline"); };
  assert.equal(await (await h.request("/", { ...navigation, credentials: "include" })).response.text(), "cached:/index.html");
  assert.equal(await (await h.request("/app.js", { credentials: "include" })).response.text(), "cached:/app.js");
});

test("worker never intercepts data, endpoint config, arbitrary URLs, authenticated fetches or mutations", async () => {
  const h = workerHarness();
  const exclusions = [
    ["/api", navigation], ["/api/status", navigation], ["/api/tracks"], ["/media/song.mp3"],
    ["/cover/1"], ["/covers/1.png", { destination: "image" }], ["/stream/1", { destination: "audio" }],
    ["/audio.flac", { destination: "audio" }], ["/video.mp4", { destination: "video" }],
    ["/artwork.jpg", { destination: "image" }], ["/unknown", navigation], ["/missing.js"],
    ["/server-config.js"], ["/server-config.js", navigation], ["/sw.js"],
    ["https://external.test/app.js"], ["https://user:secret@controller.test/app.js"],
    ["/app.js?token=secret"], ["/?token=secret", navigation], ["/app.js?version=1"],
    ["/app.js", { method: "POST" }], ["/app.js", { method: "PUT" }], ["/app.js", { method: "DELETE" }],
    ["/app.js", { method: "PATCH" }], ["/app.js", { method: "HEAD" }],
    ["/app.js", { credentials: "include", destination: "" }], ["/app.js", { headers: new Headers({ Authorization: "test" }) }],
    ["/app.js", { headers: new Headers({ Range: "bytes=0-100" }) }],
    ["/app.js", { destination: "" }], ["/app.js", navigation], ["/index.html", {}]
  ];
  for (const [url, options] of exclusions) assert.equal((await h.request(url, options)).intercepted, false, url);
  assert.equal(h.fetched.length, 0);
  assert.equal(h.store.size, 0);
  // P2-2 反向对照：视图查询（view/tab/pair）的根导航必须仍能拿壳——离线重载的还原入口。
  assert.equal((await h.request("/?view=library&tab=artists", navigation)).intercepted, true, "view-query navigation keeps the offline shell");
  assert.equal((await h.request("/?pair=123456", navigation)).intercepted, true, "pair deep links keep the offline shell");
});

class Element {
  constructor(tag) { this.tagName = tag; this.children = []; this.attributes = {}; this.textContent = ""; this.hidden = false; this.disabled = false; this.events = eventTarget(); }
  addEventListener(...args) { this.events.addEventListener(...args); }
  setAttribute(name, value) { this.attributes[name] = value; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  click() { return this.disabled ? Promise.resolve() : this.events.dispatch("click"); }
  find(className) {
    if ((this.className || "").split(" ").includes(className)) return this;
    return this.children.map(node => node.find(className)).find(Boolean);
  }
}

function runtimeHarness({ secure = true, protocol = "https:", serviceWorker = true, online = true,
  standalone = false, rejectRegister = false, loading = false, roots = true, locale = "en", userAgent = "",
  storage = true, seen = false } = {}) {
  let reloads = 0, updates = 0;
  const registers = [], catalog = new Map(), store = new Map(seen ? [[HINT_KEY, "seen"]] : []);
  const installing = eventTarget({ state: "installing" });
  const registration = eventTarget({ installing, waiting: null, update: async () => { updates++; } });
  const hint = new Element("div"), offline = new Element("div");
  const displayMode = eventTarget({ matches: standalone });
  const window = eventTarget({ isSecureContext: secure,
    location: { protocol, reload() { reloads++; } }, matchMedia: () => displayMode
  });
  const document = eventTarget({
    readyState: loading ? "loading" : "complete", visibilityState: "visible", documentElement: { lang: locale },
    createElement: tag => new Element(tag),
    getElementById: id => !roots ? null : id === "controller-install-hint" ? hint : id === "controller-offline" ? offline : null
  });
  const navigator = { onLine: online, language: locale, standalone, userAgent };
  if (serviceWorker) navigator.serviceWorker = eventTarget({
    controller: { postMessage() {} },
    async register(url, options) {
      registers.push({ url, options });
      if (rejectRegister) throw new Error("denied");
      return registration;
    }
  });
  const i18n = {
    register(namespace, entries) {
      for (const [key, variants] of Object.entries(entries)) catalog.set(namespace + "." + key, variants);
    },
    t(key) { return catalog.get(key)?.[["zh-CN", "zh-TW", "en"].indexOf(locale)] || key; }
  };
  const context = vm.createContext({ window, document, navigator, I18n: i18n, Date,
    fetch() { assert.fail("PWA runtime must never access an API"); }
  });
  // Only the install-hint dismissal may be remembered; the runtime must not touch any other key.
  if (storage) Object.defineProperty(context, "localStorage", { get() {
    return {
      getItem: key => { assert.equal(key, HINT_KEY, "unexpected storage key"); return store.has(key) ? store.get(key) : null; },
      setItem: (key, value) => { assert.equal(key, HINT_KEY, "unexpected storage key"); store.set(key, value); }
    };
  } });
  else Object.defineProperty(context, "localStorage", { get() { throw new Error("blocked"); } });
  vm.runInContext(source("pwa.js"), context);
  return {
    hint, offline, window, document, navigator, registers, registration, installing, displayMode, catalog, store,
    get reloads() { return reloads; }, get updates() { return updates; },
    control: className => hint.find("controller-pwa-hint-" + className),
    setLocale: async next => { locale = next; await document.dispatch("language-changed"); }
  };
}

test("secure HTTPS and secure localhost register with fresh worker checks; ordinary HTTP does not", async () => {
  for (const options of [{}, { secure: true, protocol: "http:" }]) {
    const h = runtimeHarness(options);
    await tick();
    assert.equal(h.registers.length, 1);
    assert.equal(h.registers[0].url, "/sw.js");
    assert.equal(h.registers[0].options.scope, "/");
    assert.equal(h.registers[0].options.updateViaCache, "none");
  }
  for (const options of [{ secure: false, protocol: "http:" }, { secure: true, protocol: "file:" }, { serviceWorker: false }]) {
    const h = runtimeHarness(options);
    await tick();
    assert.equal(h.registers.length, 0, JSON.stringify(options));
  }
});

test("the hint states one install path line and never blocks online use", async () => {
  for (const [options, line] of [
    [{ secure: false, protocol: "http:" }, /Browser menu → Add to Home Screen/],
    [{}, /Browser menu → Add to Home Screen/]
  ]) {
    const h = runtimeHarness(options);
    await tick();
    assert.equal(h.hint.hidden, false);
    assert.deepEqual(h.hint.children.map(node => node.className), ["controller-pwa-hint-text", "controller-pwa-hint-close"]);
    assert.match(h.control("text").textContent, line);
    assert.equal(h.control("action"), undefined, "the browser path is stated, not pushed as a button");
  }
});

test("registration or worker install failure shows recovery without breaking online controls", async () => {
  const h = runtimeHarness({ rejectRegister: true });
  await tick();
  assert.match(h.control("action").textContent, /Offline unavailable.*reload to retry/);
  assert.equal(h.hint.hidden, false);
  assert.equal(h.control("close"), undefined, "a live failure is not something to dismiss away");
  await h.control("action").click();
  assert.equal(h.reloads, 1);
  const other = runtimeHarness();
  await tick();
  other.installing.state = "redundant";
  await other.installing.dispatch("statechange");
  assert.match(other.control("action").textContent, /Offline unavailable/);
});

test("install prompts need a click, are single-use, and retire the hint", async () => {
  for (const failure of ["prompt", "choice"]) {
    const h = runtimeHarness();
    let calls = 0, prevented = 0;
    await h.window.dispatch("beforeinstallprompt", {
      preventDefault() { prevented++; },
      async prompt() { calls++; if (failure === "prompt") throw new Error("blocked"); },
      get userChoice() { return Promise.reject(new Error("denied")); }
    });
    assert.equal(prevented, 1);
    assert.equal(calls, 0);
    assert.equal(h.hint.hidden, false, "the native entry is offered while the hint is still fresh");
    await h.control("action").click();
    assert.equal(calls, 1);
    assert.equal(h.hint.hidden, true, "a used prompt does not keep nagging the operator");
    assert.equal(h.store.get(HINT_KEY), "seen");
    await h.window.dispatch("online");
    assert.equal(calls, 1, "browser install events are single-use even on failure");
  }
});

test("the install path follows the platform and each locale keeps one line", async () => {
  const cases = [
    ["Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15", /Share → Add to Home Screen/, /分享 → 添加到主屏幕/, /分享 → 加入主畫面/],
    ["Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/120 Mobile Safari/537.36", /⋮ → Install app/, /⋮ → 安装应用/, /⋮ → 安裝應用程式/],
    ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/120 Safari/537.36", /Browser menu → Add to Home Screen/, /浏览器菜单 → 添加到主屏幕/, /瀏覽器選單 → 加入主畫面/]
  ];
  for (const [userAgent, en, cn, tw] of cases) {
    const h = runtimeHarness({ userAgent });
    await tick();
    assert.match(h.control("text").textContent, en, userAgent);
    assert.doesNotMatch(h.control("text").textContent, /[。；]/, "one line, no stacked explanations");
    await h.setLocale("zh-CN");
    assert.match(h.control("text").textContent, cn);
    await h.setLocale("zh-TW");
    assert.match(h.control("text").textContent, tw);
    await h.setLocale("en");
    assert.equal(h.store.size, 0, "reading the hint never writes storage");
  }
});

test("dismissing the hint is remembered, and Esc closes it too", async () => {
  const h = runtimeHarness();
  await tick();
  await h.control("close").click();
  assert.equal(h.hint.hidden, true);
  assert.equal(h.store.get(HINT_KEY), "seen");
  await h.window.dispatch("online");
  await h.document.dispatch("language-changed");
  assert.equal(h.hint.hidden, true, "the dismissed hint never comes back in this profile");

  const keyed = runtimeHarness({ seen: true });
  await tick();
  assert.equal(keyed.hint.hidden, true, "a returning visitor is not shown the hint again");

  const escape = runtimeHarness();
  await tick();
  await escape.document.dispatch("keydown", { key: "Escape" });
  assert.equal(escape.hint.hidden, true);
  assert.equal(escape.store.get(HINT_KEY), "seen");
  await escape.document.dispatch("keydown", { key: "Enter" });
  assert.equal(escape.hint.hidden, true, "only Escape dismisses");

  const blocked = runtimeHarness({ storage: false });
  await tick();
  assert.equal(blocked.hint.hidden, false, "storage failures must not hide the path");
  await blocked.control("close").click();
  assert.equal(blocked.hint.hidden, true, "a session still ends when closed without storage");
});

test("the shell head carries every marker a home-screen install reads, with no sidebar block", () => {
  const head = source("index.html");
  for (const marker of [
    '<link rel="manifest" href="/manifest.webmanifest">',
    '<meta name="mobile-web-app-capable" content="yes">',
    '<meta name="apple-mobile-web-app-capable" content="yes">',
    '<meta name="apple-mobile-web-app-title" content="Zephyr">',
    '<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent">',
    '<link rel="apple-touch-icon" href="/apple-touch-icon.png">',
    '<div id="controller-install-hint" class="controller-pwa-hint" role="status" hidden></div>'
  ]) assert.ok(head.includes(marker), marker);
  assert.ok(!head.includes("controller-install-root"), "the install note no longer occupies the sidebar");
});

test("dismissed and accepted prompts do not claim installation until the appinstalled event", async () => {
  for (const outcome of ["accepted", "dismissed"]) {
    const h = runtimeHarness();
    await h.window.dispatch("beforeinstallprompt", {
      preventDefault() {}, prompt: async () => {}, userChoice: Promise.resolve({ outcome })
    });
    assert.equal(h.hint.children.length, 2);
    await h.control("action").click();
    assert.equal(h.hint.hidden, true, "the app is not installed until the browser says so");
    assert.equal(h.registers.length, 1);
    await h.window.dispatch("appinstalled");
    assert.equal(h.hint.hidden, true);
  }
});

test("a standalone window shows no install hint while no update is pending", async () => {
  const h = runtimeHarness({ standalone: true });
  await tick();
  assert.equal(h.hint.hidden, true);
  assert.equal(h.hint.children.length, 0);
  assert.equal(h.registers.length, 1, "the offline shell is still maintained when installed");

  h.navigator.standalone = false;
  await h.displayMode.dispatch("change", { matches: false });
  assert.equal(h.hint.hidden, false);
  assert.match(h.control("text").textContent, /Browser menu → Add to Home Screen/);
  assert.equal(h.store.get(HINT_KEY), undefined, "leaving app mode does not rewrite the dismissal");

  await h.displayMode.dispatch("change", { matches: true });
  assert.equal(h.hint.hidden, true);
  assert.equal(h.hint.children.length, 0);
});

test("installed windows keep the offline server notice while dropping the install hint", async () => {
  const h = runtimeHarness({ standalone: true, online: false });
  await tick();
  assert.equal(h.hint.children.length, 0);
  assert.equal(h.offline.hidden, false);
  assert.match(h.offline.children[0].textContent, /Offline unavailable.*connect to a server/);
  await h.offline.children[1].click();
  assert.equal(h.reloads, 1, "the offline notice keeps its own reconnect action");
});

test("an installed window keeps only the pending update notice", async () => {
  const h = runtimeHarness({ standalone: true });
  await tick();
  h.registration.waiting = { postMessage() { assert.fail("no skipWaiting message"); } };
  await h.installing.dispatch("statechange");
  assert.equal(h.hint.hidden, false);
  assert.match(h.control("text").textContent, /Update ready.*close and reopen/);
  assert.deepEqual(h.hint.children.map(node => node.className), ["controller-pwa-hint-text"]);

  const restored = runtimeHarness({ standalone: true });
  await tick();
  restored.registration.waiting = null;
  restored.navigator.standalone = false;
  await restored.displayMode.dispatch("change", { matches: false });
  assert.deepEqual(restored.hint.children.map(node => node.className),
    ["controller-pwa-hint-text", "controller-pwa-hint-close"]);
  await restored.displayMode.dispatch("change", { matches: true });
  assert.equal(restored.hint.children.length, 0, "app mode keeps nothing but the update notice");
});

test("an installed window does not show the reload hint of a failed worker", async () => {
  const h = runtimeHarness({ standalone: true, rejectRegister: true });
  await tick();
  assert.equal(h.hint.hidden, true);
  assert.equal(h.hint.children.length, 0);
});

test("offline notice states the server requirement in one line in all three locales", async () => {
  const h = runtimeHarness({ online: false });
  await tick();
  const expected = [/离线不可用，需连接服务器/, /離線不可用，需連線至伺服器/, /Offline unavailable — connect to a server/];
  for (const [index, locale] of ["zh-CN", "zh-TW", "en"].entries()) {
    await h.setLocale(locale);
    assert.equal(h.offline.hidden, false);
    assert.match(h.offline.children[0].textContent, expected[index]);
    assert.doesNotMatch(h.offline.children[0].textContent, /[。；]/, "one sentence only");
  }
  await h.offline.children[1].click();
  assert.equal(h.reloads, 1);
  h.navigator.onLine = true;
  await h.window.dispatch("online");
  await tick();
  assert.equal(h.offline.hidden, true);
  assert.equal(h.updates, 1);
});

test("cached shell is reported as offline even when browser networking remains available", async () => {
  const worker = workerHarness();
  await worker.lifecycle("install");
  worker.fetch = () => { throw new Error("server down"); };
  await worker.request("/", navigation, "fallback-page");
  const responses = [];
  for (const id of ["fallback-page", "online-page"]) {
    await worker.self.dispatch("message", {
      data: { type: "ZEPHYR_CONTROLLER_SHELL_STATUS" }, source: { id, postMessage: message => responses.push(message) }
    });
  }
  assert.equal(responses[0].offline, true);
  assert.equal(responses[1].offline, false);
  const h = runtimeHarness({ online: true });
  await tick();
  const message = { source: h.navigator.serviceWorker.controller, data: responses[0] };
  await h.navigator.serviceWorker.dispatch("message", { ...message, source: {} });
  assert.equal(h.offline.hidden, true, "ignore messages from unrelated workers");
  await h.navigator.serviceWorker.dispatch("message", message);
  assert.equal(h.offline.hidden, false);
  assert.match(h.offline.children[0].textContent, /Offline unavailable.*connect to a server/);
  await h.window.dispatch("online");
  assert.equal(h.offline.hidden, false, "cached page remains pinned until reload");
});

test("waiting updates request closing all windows, never skipWaiting or automatic reload", async () => {
  const h = runtimeHarness();
  await tick();
  await h.control("close").click();
  h.registration.waiting = { postMessage() { assert.fail("no skipWaiting message"); } };
  h.installing.state = "installed";
  await h.installing.dispatch("statechange");
  assert.equal(h.hint.hidden, false, "an update notice is shown even after the install hint was closed");
  assert.match(h.control("text").textContent, /Update ready.*close and reopen/);
  assert.equal(h.reloads, 0);
});

test("runtime mounts after DOM ready, tolerates missing roots and provides complete i18n catalogs", async () => {
  const h = runtimeHarness({ loading: true });
  assert.equal(h.hint.children.length, 0);
  await h.document.dispatch("DOMContentLoaded");
  await tick();
  assert.ok(h.hint.children.length > 0);
  await h.document.dispatch("DOMContentLoaded");
  assert.equal(h.registers.length, 1);
  const absent = runtimeHarness({ roots: false });
  await tick();
  await absent.window.dispatch("offline");
  assert.equal(absent.registers.length, 1);
  for (const [key, variants] of h.catalog) {
    assert.ok(key.startsWith("pwa."));
    assert.equal(variants.length, 3);
    assert.ok(variants.every(value => typeof value === "string" && value.trim()));
  }
});
