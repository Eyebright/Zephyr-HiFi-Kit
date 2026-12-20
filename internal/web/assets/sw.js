"use strict";

// Increment for every bundled shell release to keep each snapshot immutable.
const CACHE_PREFIX = "zephyr-controller-shell-";
const CACHE_VERSION = "v66";
const CACHE_NAME = CACHE_PREFIX + CACHE_VERSION;
const SHELL = "/index.html";
const STATIC_PATHS = Object.freeze([
  SHELL,
  "/style.css", "/library-browser.css", "/settings.css", "/experience.css",
  "/favorites.css", "/terminal-center.css", "/topology.css", "/play-access.css", "/controller.css",
  "/i18n.js", "/i18n-app.js", "/i18n-settings.js", "/i18n-features.js", "/i18n-errors.js", "/qrcode.js",
  "/app.js", "/library-browser.js", "/settings.js", "/experience.js", "/favorites.js",
  "/voice-search.js", "/terminal-center.js", "/topology.js", "/terminal-install.js", "/play-access.js",
  "/controller.js", "/pwa.js", "/manifest.webmanifest",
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
  if (url.origin !== self.location.origin || url.search || url.username || url.password) return null;
  if (request.mode === "navigate") {
    return request.destination === "document" && ["/", SHELL].includes(url.pathname) ? SHELL : null;
  }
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
  if (path === SHELL) offlinePages.delete(event.resultingClientId);
  if (path !== SHELL && offlinePages.has(event.clientId)) return cachedAsset(path);
  try {
    // Runtime responses never overwrite the snapshot; the HTTP cache answers
    // within each asset's freshness window and revalidates cheaply via 304.
    return await fetch(anonymousRequest(path, "default"));
  } catch {
    if (path !== SHELL) return Response.error();
    const response = await cachedAsset(SHELL);
    if (response.status === 200 && event.resultingClientId) {
      offlinePages.add(event.resultingClientId);
      // Bound transient pins without retaining data across worker restarts.
      if (offlinePages.size > 256) offlinePages.delete(offlinePages.values().next().value);
    }
    return response;
  }
}

self.addEventListener("fetch", event => {
  const path = shellPath(event.request);
  if (path) event.respondWith(networkFirst(path, event));
});

self.addEventListener("message", event => {
  if (event.data?.type !== "ZEPHYR_CONTROLLER_SHELL_STATUS" || !event.source?.id) return;
  // A cached fallback can be offline even when navigator.onLine remains true.
  event.source.postMessage({ type: "ZEPHYR_CONTROLLER_SHELL_STATUS", offline: offlinePages.has(event.source.id) });
});
