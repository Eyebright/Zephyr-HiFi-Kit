"use strict";

// Increment for every bundled shell release to keep each snapshot immutable.
const CACHE_PREFIX = "zephyr-controller-shell-";
const CACHE_VERSION = "v1322556686";
const CACHE_NAME = CACHE_PREFIX + CACHE_VERSION;
const SHELL = "/index.html";
const STATIC_PATHS = Object.freeze([
  SHELL,
  "/style.css", "/library-browser.css", "/settings.css", "/experience.css",
  "/favorites.css", "/terminal-center.css", "/topology.css", "/play-access.css", "/controller.css",
  // 阶段 D2a: only the locale chunk the shell actually loads ships trilingual-free;
  // all three chunks are precached because the server default can change offline.
  "/i18n.js", "/i18n/zh-CN.js", "/i18n/zh-TW.js", "/i18n/en.js", "/i18n-settings.js", "/qrcode.js",
  "/realtime.js", "/api.js", "/theme.js", "/app.js", "/dist/islands.js", "/dist/islands.css", "/dist/island-player.js", "/dist/island-favorites.js", "/dist/island-library.js", "/settings-kernel.js", "/settings.js", "/i18n-settings-admin.js", "/admin-views.js", "/experience.js",
  "/terminal-center.js", "/topology.js", "/terminal-install.js", "/terminal-ops.js", "/play-access.js",
  // 阶段 D3：/controller.js 随手机底栏迁入 /dist/islands.js 岛包；阶段 D2c：/library-browser.js
  // 随曲库浏览屏、/favorites.js 随收藏屏引擎迁入同一个岛包（后者的岛无自有壳，只带引擎）；
  // 子轮二再带走 /spectrum.js —— 播放器背景板的画布引擎改由 shells/web/islands.js 侧挂
  // 携带（主干的 SpectrumFx.init 已惰性成 plyFxHostBind()，不再要求引擎在 classic 链里先到位）。
  // 四者都不再单独预缓存，离线壳只抓岛包本身；/favorites.css 仍是独立样式资产，照旧预缓存。
  // 阶段 island-player 切块先行件：播放器控制台引擎退出岛包同步面，单独成 /dist/island-player.js
  // （islands.js 求值即动态导入）；离线壳要连它一起装，否则断网开屏必挂。favorites 推广轮同理，
  // 收藏引擎单独成 /dist/island-favorites.js。library 推广轮再带走曲库引擎与壳（/dist/
  // island-library.js，boot 不上屏、首次进曲库视图才抓）——四座岛都要在预缓存里，
  // 断网时按需路径才走得通。
  "/pwa.js", "/manifest.webmanifest",
  "/favicon.svg", "/favicon.ico", "/apple-touch-icon.png", "/pwa-icon-192.png", "/pwa-icon-512.png"
]);
// Endpoint selection is never cached; the default shell tolerates its offline failure.
const STATIC_SET = new Set(STATIC_PATHS);

function staticURL(path) {
  return new URL(path, self.location.origin).href;
}

// The install snapshot must bypass the HTTP cache so it captures the current
// release; runtime network-first reads use the default mode and let the
// per-asset Cache-Control (max-age=300 + ETag) do the work.
function anonymousRequest(path, cacheMode = "no-cache") {
  return new Request(staticURL(path), {
    credentials: "omit", mode: "same-origin", cache: cacheMode, redirect: "error"
  });
}

function expectedType(path, type) {
  if (path === SHELL) return type === "text/html";
  if (path.endsWith(".js")) return ["text/javascript", "application/javascript"].includes(type);
  if (path.endsWith(".css")) return type === "text/css";
  if (path.endsWith(".png")) return type === "image/png";
  if (path.endsWith(".svg")) return type === "image/svg+xml";
  if (path.endsWith(".ico")) return ["image/x-icon", "image/vnd.microsoft.icon"].includes(type);
  return path.endsWith(".webmanifest") && ["application/manifest+json", "application/json"].includes(type);
}

function validResponse(path, response) {
  const type = (response.headers.get("Content-Type") || "").split(";", 1)[0].trim().toLowerCase();
  const policy = response.headers.get("Cache-Control") || "";
  const vary = response.headers.get("Vary") || "";
  return response.status === 200 && !response.redirected &&
    ["basic", "default"].includes(response.type) &&
    (!response.url || response.url === staticURL(path)) &&
    !/(?:^|,)\s*(?:no-store|private)\b/i.test(policy) &&
    !/(?:^|,)\s*(?:\*|cookie|authorization)\s*(?:,|$)/i.test(vary) &&
    expectedType(path, type);
}

async function complete(cache) {
  for (const path of STATIC_PATHS) {
    const response = await cache.match(staticURL(path));
    if (!response || !validResponse(path, response)) return false;
  }
  return true;
}

async function installShell() {
  // A repeated install of the same release must not damage its active snapshot.
  if (await caches.has(CACHE_NAME)) {
    if (await complete(await caches.open(CACHE_NAME))) return;
    await caches.delete(CACHE_NAME); // Incomplete, never-activated installation.
  }
  // Reject SPA fallback HTML for missing assets before writing any cache entry.
  const responses = await Promise.all(STATIC_PATHS.map(async path => {
    const response = await fetch(anonymousRequest(path));
    if (!validResponse(path, response)) throw new Error("Invalid shell asset: " + path);
    return response;
  }));
  try {
    const cache = await caches.open(CACHE_NAME);
    // Sequential writes ensure rollback cannot race an in-flight cache write.
    for (let i = 0; i < STATIC_PATHS.length; i++) {
      await cache.put(staticURL(STATIC_PATHS[i]), responses[i]);
    }
  } catch (error) {
    await caches.delete(CACHE_NAME);
    throw error;
  }
  // Deliberately no skipWaiting: an existing page must finish with its old worker.
}

self.addEventListener("install", event => event.waitUntil(installShell()));
self.addEventListener("activate", event => event.waitUntil((async () => {
  const cache = await caches.open(CACHE_NAME);
  if (!await complete(cache)) throw new Error("Incomplete controller shell");
  const names = await caches.keys();
  await Promise.all(names.filter(name => name.startsWith(CACHE_PREFIX) && name !== CACHE_NAME)
    .map(name => caches.delete(name)));
  // No clients.claim(): do not take over an already loaded, uncontrolled page.
})()));

function shellPath(request) {
  if (request.method !== "GET" || request.headers.has("Authorization") || request.headers.has("Range")) return null;
  const url = new URL(request.url);
  // Browser navigations use credentials:include; only anonymous allowlisted responses are served.
  if (url.origin !== self.location.origin || url.username || url.password) return null;
  if (request.mode === "navigate") {
    // P2-2 视图路由让根导航带上 ?view=/?tab=（pair 深链同走壳，boot 自读 location.search）。
    // 查询键白名单只放行这几个：?token= 之类的陌生查询仍旧不拦截——壳与查询无关，
    // 缓存条目永远是裸壳，离线重载拿到的仍是同一份 promises 里的字节。
    if (request.destination !== "document" || !["/", SHELL].includes(url.pathname)) return null;
    const viewKeys = ["view", "tab", "pair"];
    const keys = url.search ? url.search.slice(1).split("&").map(kv => kv.split("=")[0]) : [];
    return keys.every(k => viewKeys.includes(k)) ? SHELL : null;
  }
  if (url.search) return null; // 带查询的静态请求一律走网络，不冒充无参缓存条目
  if (!STATIC_SET.has(url.pathname) || url.pathname === SHELL) return null;
  if (!["script", "style", "image", "manifest"].includes(request.destination)) return null;
  return url.pathname;
}

// Client-only pins prevent mixed releases; lost pins fail closed until an offline reload.
const offlinePages = new Set();

async function cachedAsset(path) {
  if (!await caches.has(CACHE_NAME)) return Response.error();
  const response = await (await caches.open(CACHE_NAME)).match(staticURL(path));
  return response && validResponse(path, response) ? response : Response.error();
}

async function networkFirst(path, event) {
  offlinePages.delete(event.resultingClientId);
  try {
    // The shell is the release pointer: the network must answer first, and
    // only a failure pins this client onto the snapshot.
    return await fetch(anonymousRequest(path, "default"));
  } catch {
    const response = await cachedAsset(SHELL);
    if (response.status === 200 && event.resultingClientId) {
      offlinePages.add(event.resultingClientId);
      // Bound transient pins without retaining data across worker restarts.
      if (offlinePages.size > 256) offlinePages.delete(offlinePages.values().next().value);
    }
    return response;
  }
}

// Static assets are stale-while-revalidate: the snapshot answers the current
// load instantly and the network quietly refreshes the cache for the next
// one. Runtime reads defer to the HTTP cache (max-age + ETag), so the refresh
// is a cheap 304 inside each asset's freshness window.
async function revalidate(path) {
  try {
    const response = await fetch(anonymousRequest(path, "default"));
    if (!validResponse(path, response)) return;
    const cache = await caches.open(CACHE_NAME);
    await cache.put(staticURL(path), response);
  } catch {
    // An offline refresh leaves the snapshot intact; the next load retries.
  }
}

async function staleWhileRevalidate(path, event) {
  // A pinned offline client never starts refreshes: a mid-session reconnect
  // must not swap scripts underneath the page it is running.
  if (offlinePages.has(event.clientId)) return cachedAsset(path);
  // Read the snapshot before the refresh starts so a fast network response
  // can never race its cache write into this page's own load.
  const cached = await cachedAsset(path);
  const refresh = revalidate(path);
  event.waitUntil(refresh);
  if (cached.status === 200) return cached;
  // No usable snapshot (evicted entry): wait out the single in-flight refresh.
  await refresh;
  return await cachedAsset(path);
}

self.addEventListener("fetch", event => {
  const path = shellPath(event.request);
  if (!path) return;
  event.respondWith(path === SHELL ? networkFirst(path, event) : staleWhileRevalidate(path, event));
});

self.addEventListener("message", event => {
  if (event.data?.type !== "ZEPHYR_CONTROLLER_SHELL_STATUS" || !event.source?.id) return;
  // A cached fallback can be offline even when navigator.onLine remains true.
  event.source.postMessage({ type: "ZEPHYR_CONTROLLER_SHELL_STATUS", offline: offlinePages.has(event.source.id) });
});
