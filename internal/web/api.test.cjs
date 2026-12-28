"use strict";

// 阶段 C (方案 §4.3) contract tests for core/api — the console's single request
// layer. Everything runs against the shipped module in a vm sandbox: no browser,
// no server. The drift gate proves the play-grant hard ban cannot fall behind
// internal/api/api.go: if a new adminScope route appears on the Go side, the
// suite goes red here instead of at runtime.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const assets = path.join(__dirname, "assets");

function loadApi(hooks = {}) {
  const h = { calls: [], conn: [], context: null, fetchImpl: null };
  const context = vm.createContext({
    console, setTimeout, clearTimeout, AbortController, Promise, JSON, Object, Map, Set, Error, TypeError, String,
    fetch: (...args) => { h.calls.push(args); return (h.fetchImpl || hooks.fetch || (() => { throw new Error("no fetch"); }))(); }
  });
  const src = fs.readFileSync(path.join(assets, "api.js"), "utf8");
  vm.runInContext(src, context, { filename: "api.js" });
  context.__hooks = hooks;
  context.ApiCore.configure({
    base: "/api/v1",
    onConn: v => h.conn.push(v),
    t: key => "T:" + key,
    message: (data, raw) => raw
  });
  h.context = context;
  h.A = context.ApiCore;
  return h;
}

const ok = (data, headers = {}) => ({
  ok: true, status: 200,
  headers: { get: k => headers[k] || null },
  text: async () => JSON.stringify(data)
});
const err = (status, body) => ({
  ok: false, status,
  headers: { get: () => null },
  text: async () => JSON.stringify(body)
});

/* ---------- pipeline guards ---------- */

test("api.js ships verbatim through the core step and loads before app.js", () => {
  const source = fs.readFileSync(path.join(__dirname, "..", "..", "frontend", "packages", "core", "api.js"), "utf8");
  const served = fs.readFileSync(path.join(assets, "api.js"), "utf8");
  assert.equal(served, source, "the served api.js is the byte-identical core copy");
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(index.indexOf('src="/api.js"') < index.indexOf('src="/app.js"'), "api.js loads before app.js");
  assert.ok(index.indexOf('src="/api.js"') > index.indexOf('src="/realtime.js"'), "the core load order is realtime, api, app");
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /ApiCore\.configure\(/, "app.js injects its hooks into the core layer");
  assert.match(app, /^let req = ApiCore\.req;/m, "app.js binds req to the core implementation (still stub-rebindable)");
  assert.doesNotMatch(app, /const SHARED_READS = /, "the V12 single-flight block moved to sharedReads()");
  assert.match(app, /ApiCore\.sharedReads\(/, "app.js builds its shared readers from the core factory");
});

/* ---------- drift gate against the Go route table ---------- */

function goRegistrations(kind) {
  const src = fs.readFileSync(path.join(__dirname, "..", "..", "internal", "api", "api.go"), "utf8");
  const re = new RegExp('a\\.' + kind + '\\("(?:(GET|POST|PUT|PATCH|DELETE) )?([^"]+)"', "g");
  const out = [];
  let m;
  while ((m = re.exec(src))) {
    out.push([(m[1] || "*") + " " + m[2].replace(/^\/api\/v1/, "")]);
  }
  return out.map(([s]) => s);
}

test("the admin endpoint table mirrors internal/api/api.go exactly", () => {
  const h = loadApi();
  const go = goRegistrations("adminScope").sort();
  const mine = [...h.A.endpoints].sort();
  const missing = go.filter(s => !mine.includes(s));
  const stale = mine.filter(s => !go.includes(s));
  assert.deepEqual(missing, [], "every a.adminScope registration must be in ApiCore.endpoints");
  assert.deepEqual(stale, [], "ApiCore.endpoints must not list routes the server no longer gates as admin");
  assert.ok(go.length >= 140, "sanity: the Go table is not accidentally empty (" + go.length + ")");
});

test("no playScope or public route is caught by the ban", () => {
  const h = loadApi();
  for (const kind of ["playScope", "public"]) {
    for (const spec of goRegistrations(kind)) {
      const at = spec.indexOf(" ");
      const method = spec.slice(0, at).trim();
      const probe = spec.slice(at + 1)
        .replace("{rest...}", "a/b")
        .replace(/\{[^}]+\}/g, "x-1");
      for (const m of method === "*" ? ["GET", "POST", "PUT", "PATCH", "DELETE"] : [method]) {
        assert.equal(h.A.blocks(m, probe), false, kind + " route " + spec + " must stay reachable");
      }
    }
  }
});

/* ---------- play-tier hard ban ---------- */

test("a play grant is refused before the network on every admin endpoint", async () => {
  const h = loadApi({ fetch: () => Promise.resolve(ok({})) });
  h.A.setTier("play");
  const probes = [
    ["GET", "/keys"], ["POST", "/play/grants/approve"], ["PATCH", "/settings/profile"],
    ["POST", "/jobs"], ["DELETE", "/history"], ["GET", "/audit"],
    ["GET", "/nodes/a-1"], ["PUT", "/nodes/a-1/devices/hw-0/dsp"],
    ["GET", "/nodes/a-1/console/login"], ["GET", "/nodes/a-1/local/api/whatever/deep"],
    ["GET", "/boms"], ["POST", "/mounts"], ["GET", "/update/fleet"], ["POST", "/volumes/u-1/mount"]
  ];
  for (const [method, route] of probes) {
    await assert.rejects(h.A.req(method, route), e => e.code === "play_grant_admin_blocked", method + " " + route);
  }
  assert.equal(h.calls.length, 0, "the ban fires before fetch, not after the 401");
});

test("play-tier routes and non-play tiers pass the gate untouched", async () => {
  const h = loadApi({ fetch: () => Promise.resolve(ok({})) });
  h.A.setTier("play");
  const allowed = [
    ["GET", "/apps"], ["GET", "/apps/x-1"], // the admin PATCH is covered above; reads stay play
    ["GET", "/dsp/presets"], ["POST", "/history/hide"], ["GET", "/history"],
    ["GET", "/keys/trust-root.asc"], ["GET", "/boms/x-1"],
    ["GET", "/settings/session"], ["POST", "/settings/login"],
    ["GET", "/nodes"], ["POST", "/nodes/a-1/play"], ["PUT", "/nodes/a-1/sleep"],
    ["GET", "/library/browse?mode=folder"], ["GET", "/tracks/x-1/lyrics"]
  ];
  for (const [method, route] of allowed) await h.A.req(method, route);
  assert.equal(h.calls.length, allowed.length);
  // The ban only arms for "play": admin and unknown never block.
  for (const tier of ["admin", "unknown"]) {
    h.A.setTier(tier);
    await h.A.req("GET", "/audit");
  }
  assert.equal(h.calls.length, allowed.length + 2, "the ban never arms outside the play tier");
});

test("setTier is a closed set and tier flips drop revalidation entries", async () => {
  const h = loadApi();
  assert.throws(() => h.A.setTier("superuser"), TypeError);
  h.A.setTier("play");
  h.A.cache.set("/library/browse", { etag: 'W/"x"', data: {} });
  h.A.setTier("admin");
  assert.equal(h.A.cache.size, 0, "an admin session must not ride a play-tier cache");
});

/* ---------- Origin/Sec-Fetch/JSON contract (403/415 propagation) ---------- */

test("mutation requests always carry application/json and never forge origin headers", async () => {
  const h = loadApi({ fetch: () => Promise.resolve(ok({})) });
  await h.A.api("POST", "/nodes/a-1/play", { track: "t1" });
  const [, init] = h.calls[0];
  assert.equal(init.headers["Content-Type"], "application/json");
  assert.equal(init.body, JSON.stringify({ track: "t1" }));
  for (const forbidden of ["Origin", "Sec-Fetch-Site", "sec-fetch-site", "origin"]) {
    assert.equal(init.headers[forbidden], undefined, forbidden + " is browser-managed; the layer must not set it");
  }
  await h.A.api("POST", "/history/hide");
  assert.equal(h.calls[1][1].body, "{}", "an omitted body still sends a JSON document (the server 415s anything else)");
});

test("the server's 403 same-origin and 415 json refusals surface with their codes", async () => {
  const cases = [
    [403, { code: "settings_same_origin_required", error: { code: "settings_same_origin_required", message: "需要同源请求" } }, "settings_same_origin_required"],
    [403, { code: "settings_cross_site_denied" }, "settings_cross_site_denied"],
    [415, { code: "settings_json_required", error: { code: "settings_json_required", message: "需要 application/json" } }, "settings_json_required"],
    [401, { code: "settings_login_required" }, "settings_login_required"],
    [401, { code: "play_pairing_required" }, "play_pairing_required"]
  ];
  for (const [status, body, code] of cases) {
    const h = loadApi({ fetch: () => Promise.resolve(err(status, body)) });
    await assert.rejects(h.A.req("POST", "/playlists/1", {}), e => {
      assert.equal(e.status, status);
      assert.equal(e.code, code);
      assert.equal(typeof e.rawMessage, "string");
      return true;
    });
  }
});

/* ---------- 304 reuse ---------- */

test("a revalidated GET costs no body and hands back the parsed payload", async () => {
  let asked = 0;
  const payload = { tracks: [1, 2, 3] };
  function revalidate() {
    asked++;
    if (asked === 1) return Promise.resolve(ok(payload, { ETag: 'W/"gen-7"' }));
    return Promise.resolve({ ok: false, status: 304, headers: { get: () => null }, text: async () => "" });
  }
  const h = loadApi({ fetch: revalidate });
  const first = await h.A.req("GET", "/library/new-albums?limit=12");
  assert.deepEqual(first, payload);
  const second = await h.A.req("GET", "/library/new-albums?limit=12");
  assert.equal(second, first, "304 returns the identical cached object, zero parse, zero body");
  const secondInit = h.calls[1][1];
  assert.equal(secondInit.headers["If-None-Match"], 'W/"gen-7"', "the follow-up is a conditional GET");
});

test("responses without an ETag never enter the revalidation cache", async () => {
  const h = loadApi({ fetch: () => Promise.resolve(ok({ play: true })) });
  await h.A.req("GET", "/settings/session");
  assert.equal(h.A.cache.size, 0);
});

/* ---------- single-flight readers ---------- */

test("sharedReads joins overlapping callers, clears on settle, and honours invalidate", async () => {
  const h = loadApi();
  let calls = 0, release;
  const gate = new Promise(resolve => { release = resolve; });
  const reader = h.A.sharedReads(() => { calls++; return gate.then(() => ({ n: calls })); });
  const a = reader.read("session", "/settings/session");
  const b = reader.read("session", "/settings/session");
  assert.equal(calls, 1, "the second caller joins the in-flight read on the same tick");
  assert.equal(a, b);
  release();
  assert.deepEqual(await a, { n: 1 });
  const c = reader.read("session", "/settings/session");
  assert.equal(calls, 2, "a settled read is dropped, so the next reader asks again");
  const inflight = reader.read("license", "/license");
  reader.invalidate("license");
  const after = reader.read("license", "/license");
  assert.notEqual(inflight, after, "invalidate discards an in-flight pre-flip read");
});

test("network refusals keep the old error shape and report through the connection hooks", async () => {
  const h = loadApi({ fetch: () => Promise.reject(Object.assign(new Error("boom"), { code: "preexisting", data: { d: 1 } })) });
  await assert.rejects(h.A.req("GET", "/tracks"), e => {
    assert.equal(e.message, "T:m058");
    assert.equal(e.code, "preexisting", "the old req copied e.code through untouched");
    assert.equal(e.rawMessage, "boom");
    assert.deepEqual(e.data, { d: 1 });
    return true;
  });
  assert.deepEqual(h.conn, [false], "the down beat fires once; the up beat belongs to a later response");
});
