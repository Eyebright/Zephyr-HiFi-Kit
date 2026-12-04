"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
const source = name => fs.readFileSync(path.join(assets, name), "utf8");
const origin = "https://controller.test";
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
      await self.dispatch("fetch", {
        clientId, resultingClientId: clientId,
        request: {
          url: new URL(url, origin).href, method: "GET", mode: "same-origin",
          destination: "script", credentials: "same-origin", headers: new Headers(), ...options
        },
        respondWith(promise) { intercepted = true; response = promise; }
      });
      return { intercepted, response: await response };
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
    assert.equal(icon.purpose, "any");
  }
});

test("finite precache covers index assets and controller additions, never server config", () => {
  const h = workerHarness();
  const indexPaths = [...source("index.html").matchAll(/(?:src|href)="(\/[^"?#]+\.(?:js|css|png|svg|ico|webmanifest))"/g)]
    .map(match => match[1]);
  for (const asset of indexPaths.filter(url => url !== "/server-config.js")) assert.ok(h.paths.includes(asset), asset);
  for (const asset of ["/controller.js", "/controller.css", "/pwa.js", "/manifest.webmanifest"]) assert.ok(h.paths.includes(asset), asset);
  assert.equal(new Set(h.paths).size, h.paths.length);
  assert.equal(h.paths.includes("/server-config.js"), false);
  assert.equal(h.paths.includes("/sw.js"), false);
  assert.equal(h.paths.some(url => /api|media|cover|stream|token|\?/.test(url)), false);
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
  for (const invalid of [
    new Response("SPA fallback", { headers: { "Content-Type": "text/html" } }),
    new Response("missing", { status: 404 }),
    new Response("private", { headers: { "Content-Type": "text/javascript", "Cache-Control": "private" } }),
    new Response("secret", { headers: { "Content-Type": "text/javascript", "Cache-Control": "no-store" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "Cookie" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "Authorization" } }),
    new Response("vary", { headers: { "Content-Type": "text/javascript", "Vary": "*" } }),
    Object.defineProperty(assetResponse("/controller.js"), "redirected", { value: true }),
    Object.defineProperty(assetResponse("/controller.js"), "url", { value: "https://external.test/controller.js" }),
    Object.defineProperty(assetResponse("/controller.js"), "type", { value: "opaque" })
  ]) {
    const h = workerHarness();
    const old = h.prefix + "v0";
    await h.caches.open(old);
    await h.caches.open("unrelated-app");
    h.fetch = request => new URL(request.url).pathname === "/controller.js" ? invalid : assetResponse(new URL(request.url).pathname);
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
    else h.failPut = "/controller.js";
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

test("network-first navigation and static assets revalidate without partially replacing the snapshot", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  h.fetch = request => assetResponse(new URL(request.url).pathname, "fresh release");
  for (const [url, options] of [["/", navigation], ["/index.html", navigation], ["/app.js", {}]]) {
    const result = await h.request(url, options);
    assert.equal(result.intercepted, true);
    assert.equal(await result.response.text(), "fresh release");
    assert.equal(h.fetched.at(-1).cache, "no-cache");
  }
  const cache = await h.caches.open(h.name);
  assert.equal(await (await cache.match(origin + "/index.html")).text(), "cached:/index.html");
  assert.equal(await (await cache.match(origin + "/app.js")).text(), "cached:/app.js");
  h.fetch = () => { throw new Error("offline"); };
  assert.equal(await (await h.request("/", navigation)).response.text(), "cached:/index.html");
  assert.equal(await (await h.request("/app.js")).response.text(), "cached:/app.js");
});

test("an offline page stays on one snapshot; online or unknown clients never mix in old scripts", async () => {
  const h = workerHarness();
  await h.lifecycle("install");
  await h.request("/", navigation, "online-page");
  h.fetch = () => { throw new Error("intermittent outage"); };
  assert.equal((await h.request("/app.js", {}, "online-page")).response.type, "error");
  assert.equal((await h.request("/app.js", {}, "unknown-page")).response.type, "error");
  assert.equal(await (await h.request("/", navigation, "offline-page")).response.text(), "cached:/index.html");
  h.fetch = request => assetResponse(new URL(request.url).pathname, "new incompatible release");
  const requests = h.fetched.length;
  assert.equal(await (await h.request("/app.js", {}, "offline-page")).response.text(), "cached:/app.js");
  assert.equal(await (await h.request("/style.css", { destination: "style" }, "offline-page")).response.text(), "cached:/style.css");
  assert.equal(h.fetched.length, requests, "offline shell must not switch releases on reconnect");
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
  standalone = false, rejectRegister = false, loading = false, roots = true, locale = "en" } = {}) {
  let reloads = 0, updates = 0;
  const registers = [], catalog = new Map();
  const installing = eventTarget({ state: "installing" });
  const registration = eventTarget({ installing, waiting: null, update: async () => { updates++; } });
  const root = new Element("div"), offline = new Element("div");
  const displayMode = eventTarget({ matches: standalone });
  const window = eventTarget({ isSecureContext: secure,
    location: { protocol, reload() { reloads++; } }, matchMedia: () => displayMode
  });
  const document = eventTarget({
    readyState: loading ? "loading" : "complete", visibilityState: "visible", documentElement: { lang: locale },
    createElement: tag => new Element(tag),
    getElementById: id => !roots ? null : id === "controller-install-root" ? root : id === "controller-offline" ? offline : null
  });
  const navigator = { onLine: online, language: locale, standalone };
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
  Object.defineProperty(context, "localStorage", { get() { assert.fail("PWA runtime must not read credentials/storage"); } });
  vm.runInContext(source("pwa.js"), context);
  return {
    root, offline, window, document, navigator, registers, registration, installing, displayMode, catalog,
    get reloads() { return reloads; }, get updates() { return updates; },
    control: className => root.find("controller-pwa-" + className),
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
    assert.equal(h.registers.length, 0);
    assert.equal(h.control("install").disabled, true);
    await h.control("reload").click();
    assert.equal(h.reloads, 1, "online browser use remains available");
  }
});

test("registration or worker install failure shows recovery without breaking online controls", async () => {
  const h = runtimeHarness({ rejectRegister: true });
  await tick();
  assert.match(h.control("update").textContent, /Could not prepare.*reload to retry/);
  assert.equal(h.control("update").hidden, false);
  await h.control("reload").click();
  assert.equal(h.reloads, 1);
  const other = runtimeHarness();
  await tick();
  other.installing.state = "redundant";
  await other.installing.dispatch("statechange");
  assert.match(other.control("update").textContent, /Could not prepare/);
});

test("install prompts require a click, are single-use, and rejection restores usable controls", async () => {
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
    await h.control("install").click();
    assert.equal(calls, 1);
    assert.equal(h.control("install").disabled, false);
    assert.match(h.control("status").textContent, /Could not open the install prompt/);
    await h.control("install").click();
    assert.equal(calls, 1);
    assert.match(h.control("status").textContent, /browser menu or Share menu/);
  }
});

test("dismissed and accepted prompts do not claim installation until the appinstalled event", async () => {
  for (const outcome of ["accepted", "dismissed"]) {
    const h = runtimeHarness();
    await h.window.dispatch("beforeinstallprompt", {
      preventDefault() {}, prompt: async () => {}, userChoice: Promise.resolve({ outcome })
    });
    await h.control("install").click();
    assert.match(h.control("status").textContent, outcome === "accepted" ? /Installation requested/ : /Installation dismissed/);
    assert.equal(h.root.hidden, false);
    assert.equal(h.root.children.length, 4, "a browser tab keeps the whole block while installing");
    await h.window.dispatch("appinstalled");
    assert.equal(h.root.hidden, true);
    assert.equal(h.root.children.length, 0, "an installed window drops the whole block");
  }
});

test("an installed window renders no PWA block while no update is pending", async () => {
  const h = runtimeHarness({ standalone: true });
  await tick();
  assert.equal(h.root.hidden, true);
  assert.equal(h.root.children.length, 0);
  for (const name of ["install", "reload", "connection", "status", "update"]) assert.equal(h.control(name), undefined, name);
  assert.equal(h.registers.length, 1, "the offline shell is still maintained when installed");

  h.navigator.standalone = false;
  await h.displayMode.dispatch("change", { matches: false });
  assert.equal(h.root.hidden, false);
  assert.match(h.control("connection").textContent, /Network available.*requires a server/);
  assert.match(h.control("status").textContent, /browser menu or Share menu/);
  await h.control("reload").click();
  assert.equal(h.reloads, 1);

  await h.displayMode.dispatch("change", { matches: true });
  assert.equal(h.root.hidden, true);
  assert.equal(h.root.children.length, 0);
});

test("installed windows keep the offline server notice while dropping the install block", async () => {
  const h = runtimeHarness({ standalone: true, online: false });
  await tick();
  assert.equal(h.root.children.length, 0);
  assert.equal(h.offline.hidden, false);
  assert.match(h.offline.children[0].textContent, /Connect to your Zephyr server.*offline playback is not supported/);
  await h.offline.children[1].click();
  assert.equal(h.reloads, 1, "the offline notice keeps its own reconnect action");
});

test("an installed window keeps the pending update notice and drops the rest of the block", async () => {
  const h = runtimeHarness({ standalone: true });
  await tick();
  h.registration.waiting = { postMessage() { assert.fail("no skipWaiting message"); } };
  await h.installing.dispatch("statechange");
  assert.equal(h.root.hidden, false);
  assert.deepEqual(h.root.children, [h.control("update")]);
  assert.match(h.control("update").textContent, /Close all controller tabs and app windows/);
  for (const name of ["install", "reload", "connection", "status"]) assert.equal(h.control(name), undefined, name);

  const restored = runtimeHarness({ standalone: true });
  await tick();
  restored.registration.waiting = {};
  restored.navigator.standalone = false;
  await restored.displayMode.dispatch("change", { matches: false });
  assert.deepEqual(restored.root.children.map(node => node.className),
    ["controller-pwa-connection", "controller-pwa-actions", "controller-pwa-status", "controller-pwa-update"]);
  await restored.displayMode.dispatch("change", { matches: true });
  assert.equal(restored.root.children.length, 1, "app mode keeps only the update notice");
});

test("an installed window does not show the reload hint of a failed worker", async () => {
  const h = runtimeHarness({ standalone: true, rejectRegister: true });
  await tick();
  assert.equal(h.root.hidden, true);
  assert.equal(h.root.children.length, 0);
});

test("offline notice explicitly requires a server and denies offline playback in all three locales", async () => {
  const h = runtimeHarness({ online: false });
  await tick();
  const expected = [/连接到 Zephyr 服务器.*不支持离线播放/, /連線至 Zephyr 伺服器.*不支援離線播放/, /Connect to your Zephyr server.*offline playback is not supported/];
  for (const [index, locale] of ["zh-CN", "zh-TW", "en"].entries()) {
    await h.setLocale(locale);
    assert.equal(h.offline.hidden, false);
    assert.match(h.offline.children[0].textContent, expected[index]);
    assert.match(h.control("connection").textContent, expected[index]);
  }
  await h.offline.children[1].click();
  assert.equal(h.reloads, 1);
  h.navigator.onLine = true;
  await h.window.dispatch("online");
  await tick();
  assert.equal(h.offline.hidden, true);
  assert.match(h.control("connection").textContent, /Network available.*requires a server/);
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
  assert.match(h.offline.children[0].textContent, /Connect to your Zephyr server.*offline playback is not supported/);
  await h.window.dispatch("online");
  assert.equal(h.offline.hidden, false, "cached page remains pinned until reload");
});

test("waiting updates request closing all windows, never skipWaiting or automatic reload", async () => {
  const h = runtimeHarness();
  await tick();
  h.registration.waiting = { postMessage() { assert.fail("no skipWaiting message"); } };
  h.installing.state = "installed";
  await h.installing.dispatch("statechange");
  assert.match(h.control("update").textContent, /Close all controller tabs and app windows/);
  assert.equal(h.reloads, 0);
});

test("runtime mounts after DOM ready, tolerates missing roots and provides complete i18n catalogs", async () => {
  const h = runtimeHarness({ loading: true });
  assert.equal(h.root.children.length, 0);
  await h.document.dispatch("DOMContentLoaded");
  await tick();
  assert.ok(h.root.children.length > 0);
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
