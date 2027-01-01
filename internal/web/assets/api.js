/* core/api — the console's single request layer.
 *
 * Source of truth: frontend/packages/core/api.js. The served copy
 * internal/web/assets/api.js is byte-identical, produced by
 * frontend/tools/steps-core.mjs (no bundler, no transforms, plain global).
 *
 * Contracts this module owns (阶段 C, 方案 §4.3 — copied from the Go source,
 * not invented): internal/api/play_access.go and settings_admin.go gate every
 * tier the same way before a handler ever runs —
 *   Origin + Sec-Fetch-Site must say same-origin, or the answer is
 *     403 settings_same_origin_required / settings_cross_origin_denied /
 *     settings_cross_site_denied (mutation with no Origin counts as foreign);
 *   every tier's mutations must carry application/json, or the answer is
 *     415 settings_json_required (the play tier has no multipart exception);
 *   an admin-tier-only route reached with nothing but a play grant is
 *     401 settings_login_required.
 * Those headers are browser-managed (fetch forbids scripts from setting
 * Origin/Sec-Fetch-*), so this layer's job is to never disturb them, to always
 * send JSON for mutations (api()), and to make the third case unreachable from
 * the play tier outright: ADMIN_ENDPOINTS below mirrors every a.adminScope
 * registration in internal/api/api.go, and req() refuses — before touching
 * the network — any admin endpoint while the console knows it is only a play
 * grant. api.test.cjs diffs the table against the Go source, so a new admin
 * route cannot hide from this list.
 *
 * Reuse (方案 §4.3 "请求/缓存/304 复用"): the server answers library reads
 * with `Cache-Control: private, max-age=10` plus a weak ETag
 * (internal/api/response_cache.go), so req() remembers each GET's ETag and
 * revalidates with If-None-Match; a 304 costs no body and returns the parsed
 * payload from this layer's small LRU. sharedReads() is the V12 single-flight
 * reader: overlapping callers join one in-flight GET, the slot clears on
 * settle, and rejections pass through untouched.
 */
(function (global) {
  "use strict";

  var H = {
    base: "",                  // e.g. "/api/v1" — set by configure()
    onConn: null,              // setConn(bool): feeds the connection banner
    t: null,                   // appT(key, vars): localised error titles
    message: null              // I18n.message(data, raw): localised server errors
  };

  var A = {
    tier: "unknown",           // unknown | admin | play — setTier() from the session probe
    cond: new Map(),           // path -> { etag, data } for conditional GETs (304 reuse)
    MAX_COND: 64
  };

  function configure(hooks) {
    if (hooks.base !== undefined) H.base = hooks.base;
    if (hooks.onConn !== undefined) H.onConn = hooks.onConn;
    if (hooks.t !== undefined) H.t = hooks.t;
    if (hooks.message !== undefined) H.message = hooks.message;
  }

  /* Tier semantics (阶段 C3, JS deviation from the plan's "类型层固化"):
   * plain scripts have no type layer, so the tier is a three-state string set
   * from the /settings/session probe — the only fields the console trusts are
   * the two booleans, and any other value keeps "unknown" (no blocking, the
   * conservative default). setTier asserts its input like a type would. */
  function setTier(next) {
    if (next !== "unknown" && next !== "admin" && next !== "play") {
      throw new TypeError("ApiCore.setTier: unknown tier " + String(next));
    }
    A.tier = next;
    if (next !== "play") A.cond.clear();  // boundaries changed; forget stale revalidations
  }

  /* Verbatim mirror of the a.adminScope registrations in internal/api/api.go
   * (paths relative to /api/v1; "*" = any method; {x} = one segment;
   * {rest...} = any tail). api.test.cjs diffs this table against the Go source
   * on every run. */
  var ADMIN_ENDPOINTS = (
    "GET /settings/maintenance\n" +
    "GET /settings/maintenance/versions\n" +
    "GET /settings/maintenance/scrub-preview\n" +
    "POST /settings/maintenance/scrub\n" +
    "GET /settings/maintenance/text-preview\n" +
    "POST /settings/maintenance/text-repair\n" +
    "GET /settings/maintenance/orphan-covers-preview\n" +
    "GET /settings/maintenance/metadata-preview\n" +
    "POST /settings/maintenance/metadata-organize\n" +
    "GET /settings/maintenance/dup-dirs\n" +
    "POST /settings/maintenance/dup-dirs/exclude\n" +
    "POST /settings/maintenance/dup-dirs/dismiss\n" +
    "PATCH /settings/profile\n" +
    "PATCH /settings/onboarding\n" +
    "POST /settings/backup\n" +
    "POST /settings/restore\n" +
    "POST /settings/cleanup\n" +
    "POST /settings/password\n" +
    "GET /settings/tls\n" +
    "GET /settings/zat\n" +
    "GET /settings/agent-tokens\n" +
    "POST /settings/agent-tokens\n" +
    "DELETE /settings/agent-tokens/{id}\n" +
    "GET /play/grants\n" +
    "POST /play/grants/approve\n" +
    "POST /play/grants/deny\n" +
    "DELETE /play/grants/{id}\n" +
    "PATCH /play/grants/{id}\n" +
    "POST /apps\n" +
    "PATCH /apps/{id}\n" +
    "POST /apps/{id}/versions\n" +
    "POST /apps/{id}/versions/import-local\n" +
    "POST /apps/{id}/versions/import-upload\n" +
    "POST /apps/{id}/versions/import-upload/commit\n" +
    "POST /apps/{id}/versions/{ver}/{arch}/ban\n" +
    "POST /apps/{id}/versions/{ver}/{arch}/lifecycle\n" +
    "DELETE /apps/{id}/versions/{ver}/{arch}\n" +
    "GET /apt-sources\n" +
    "POST /apt-sources\n" +
    "DELETE /apt-sources/{id}\n" +
    "GET /boms\n" +
    "POST /boms\n" +
    "POST /boms/import\n" +
    "DELETE /boms/{id}\n" +
    "GET /boms/{id}/versions\n" +
    "GET /boms/{id}/versions/{ver}\n" +
    "DELETE /boms/{id}/versions/{ver}\n" +
    "GET /boms/{id}/versions/{ver}/export\n" +
    "POST /boms/{id}/versions/{ver}/validate\n" +
    "POST /boms/{id}/versions/{ver}/publish\n" +
    "POST /boms/{id}/rollback\n" +
    "GET /discovery/agents\n" +
    "POST /discovery/agents/{id}/claim\n" +
    "POST /discovery/agents/{id}/ignore\n" +
    "GET /dlna/devices\n" +
    "POST /dlna/search\n" +
    "POST /dlna/devices/{udn}/approve\n" +
    "POST /dlna/devices/{udn}/ignore\n" +
    "DELETE /dlna/devices/{id}\n" +
    "GET /airplay/devices\n" +
    "POST /airplay/search\n" +
    "POST /airplay/devices/{id}/ignore\n" +
    "DELETE /airplay/devices/{id}\n" +
    "GET /airplay/devices/{id}/pair\n" +
    "POST /airplay/devices/{id}/pair\n" +
    "POST /airplay/devices/{id}/pair/pin\n" +
    "POST /airplay/devices/{id}/pair/cancel\n" +
    "POST /airplay/devices/{id}/password\n" +
    "POST /airplay/devices/{id}/compat\n" +
    "DELETE /airplay/devices/{id}/credential\n" +
    "POST /nodes/token\n" +
    "GET /nodes/token/{token}\n" +
    "GET /nodes/install-info\n" +
    "POST /nodes/ssh/probe\n" +
    "POST /nodes/ssh/install\n" +
    "GET /nodes/ssh/jobs/{id}\n" +
    "POST /nodes/restore\n" +
    "GET /nodes/{id}\n" +
    "DELETE /nodes/{id}\n" +
    "PATCH /nodes/{id}\n" +
    "GET /nodes/{id}/metrics/history\n" +
    "POST /nodes/{id}/authorize\n" +
    "POST /nodes/{id}/revoke\n" +
    "POST /nodes/{id}/commands\n" +
    "POST /nodes/{id}/upgrade\n" +
    "POST /nodes/{id}/power\n" +
    "POST /nodes/{id}/server-endpoint\n" +
    "POST /nodes/{id}/apt-sources/apply\n" +
    "PATCH /nodes/{id}/devices/{hw}\n" +
    "POST /nodes/{id}/devices/{hw}/activate\n" +
    "PUT /nodes/{id}/devices/{hw}/dsp\n" +
    "PATCH /nodes/{id}/devices/{hw}/dsd\n" +
    "PATCH /nodes/{id}/devices/{hw}/volume-mode\n" +
    "* /nodes/{id}/console/{rest...}\n" +
    "* /nodes/{id}/local/api/{rest...}\n" +
    "POST /dsp/presets\n" +
    "DELETE /dsp/presets/{id}\n" +
    "POST /jobs\n" +
    "GET /license\n" +
    "GET /license/receipt\n" +
    "POST /license/activate\n" +
    "GET /audit\n" +
    "GET /audit/export\n" +
    "GET /alerts\n" +
    "POST /alerts/scan\n" +
    "POST /alerts/ack-all\n" +
    "POST /alerts/{id}/ack\n" +
    "POST /alerts/{id}/resolve\n" +
    "GET /keys\n" +
    "POST /keys/import\n" +
    "POST /keys/{id}/trust-root\n" +
    "GET /rollouts\n" +
    "POST /rollouts\n" +
    "GET /rollouts/{id}\n" +
    "DELETE /rollouts/{id}\n" +
    "POST /rollouts/{id}/advance\n" +
    "GET /update/status\n" +
    "POST /update/check\n" +
    "POST /update/apply\n" +
    "POST /update/auto\n" +
    "POST /update/follow\n" +
    "POST /update/follow/freeze\n" +
    "POST /update/follow/retry\n" +
    "GET /update/fleet\n" +
    "POST /update/fleet/policy\n" +
    "POST /update/fleet/converge\n" +
    "POST /update/fleet/{id}/retry\n" +
    "GET /topology\n" +
    "GET /mounts\n" +
    "POST /mounts\n" +
    "GET /mounts/{id}\n" +
    "DELETE /mounts/{id}\n" +
    "PATCH /mounts/{id}\n" +
    "POST /mounts/{id}/test\n" +
    "POST /mounts/remote/test\n" +
    "POST /mounts/remote/browse\n" +
    "GET /mounts/{id}/browse\n" +
    "POST /mounts/baidu/auth\n" +
    "POST /mounts/baidu/token\n" +
    "POST /mounts/baidu/browse\n" +
    "POST /mounts/local/browse\n" +
    "POST /mounts/{id}/mount\n" +
    "POST /mounts/{id}/unmount\n" +
    "POST /mounts/{id}/scan\n" +
    "GET /mounts/{id}/scan/progress\n" +
    "POST /mounts/{id}/archive\n" +
    "GET /volumes/discoveries\n" +
    "POST /volumes/{uuid}/mount\n" +
    "POST /volumes/{uuid}/ignore\n" +
    "POST /volumes/{uuid}/unignore\n" +
    "DELETE /history"
  ).split("\n");

  function segments(path) {
    return path.split("?")[0].split("#")[0].split("/").filter(Boolean);
  }

  function match(spec, method, path) {
    var at = spec.indexOf(" ");
    var want = spec.slice(0, at), route = spec.slice(at + 1);
    if (want !== "*" && want !== method) return false;
    var sp = segments(route), got = segments(path);
    for (var i = 0; i < sp.length; i++) {
      var seg = sp[i];
      if (seg === "{rest...}") return true;
      if (got.length <= i) return false;
      if (seg.charAt(0) === "{") continue;
      if (seg !== got[i]) return false;
    }
    return sp.length === got.length;
  }

  function blocks(method, path) {
    for (var i = 0; i < ADMIN_ENDPOINTS.length; i++) {
      if (match(ADMIN_ENDPOINTS[i], method, path)) return true;
    }
    return false;
  }

  function condPut(path, entry) {
    if (A.cond.has(path)) A.cond.delete(path);
    A.cond.set(path, entry);
    while (A.cond.size > A.MAX_COND) A.cond.delete(A.cond.keys().next().value);
  }

  function fail(message) {
    var err = new Error(message);
    return err;
  }

  // The req() body moved out of app.js verbatim (same timeout, abort, banner
  // and error-shape semantics), gaining only the two gates described above.
  async function req(method, path, opt) {
    if (A.tier === "play" && blocks(method, path)) {
      var blocked = fail("play grant must not call admin endpoint " + method + " " + path);
      blocked.code = "play_grant_admin_blocked";
      blocked.rawMessage = blocked.message;
      throw blocked;
    }
    var o = opt || {};
    var headers = o.headers;
    var cached = method === "GET" ? A.cond.get(path) : null;
    if (cached && cached.etag) {
      headers = Object.assign({}, headers || {}, { "If-None-Match": cached.etag });
    }
    var timeout = o.timeout === undefined ? 30000 : o.timeout;
    var ctrl = timeout > 0 && typeof AbortController !== "undefined" ? new AbortController() : null;
    var timer = ctrl ? setTimeout(function () { ctrl.abort(); }, timeout) : null;
    var r;
    try {
      r = await fetch(H.base + path, Object.assign({ method: method }, o,
        headers !== o.headers ? { headers: headers } : {},
        ctrl ? { signal: ctrl.signal } : {}));
    } catch (e) {
      if (ctrl && ctrl.signal.aborted) {
        var to = fail(H.t ? H.t("requestTimeout") : "request timeout");
        to.code = "request_timeout"; to.rawMessage = "timeout";
        throw to;
      }
      if (H.onConn) H.onConn(false);
      var net = fail(H.t ? H.t("m058") : (e && e.message) || "network error");
      net.data = e.data; net.code = e.code; net.rawMessage = e && e.message;
      throw net;
    } finally { if (timer) clearTimeout(timer); }
    if (H.onConn) H.onConn(true);
    // A revalidation answer carries no body: hand back the parsed payload.
    if (r.status === 304 && cached) return cached.data;
    var text = await r.text();
    var data = null;
    if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
    if (!r.ok) {
      var msg = data && (data.error || data.message);
      if (msg && typeof msg === "object") msg = msg.message || JSON.stringify(msg);
      var rawMessage = (typeof msg === "string" && msg) ? msg : (text ? text.slice(0, 160) : "HTTP " + r.status);
      var err = fail(H.message ? H.message(data, rawMessage) : rawMessage);
      err.status = r.status; err.data = data;
      err.code = data && (data.code || (data.error && data.error.code));
      err.rawMessage = rawMessage;
      throw err;
    }
    var etag = r.headers && typeof r.headers.get === "function" ? r.headers.get("ETag") : "";
    if (method === "GET" && etag) condPut(path, { etag: etag, data: data });
    return data;
  }

  function api(method, path, body, opt) {
    return req(method, path, Object.assign(
      method === "GET" || method === "HEAD" ? {} : { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body === undefined ? {} : body) },
      opt || {}));
  }

  function apiForm(path, fd, opt) {
    return req("POST", path, Object.assign({ body: fd }, opt || {}));
  }

  /* V12 single-flight readers, moved from app.js verbatim: overlapping
   * callers join one in-flight read, the slot drops the moment it settles so
   * the next read sees the server's newest answer, and rejections pass
   * through so every call site keeps its own conservative fallback. An
   * authentication flip calls invalidate() first, discarding an in-flight
   * pre-flip read instead of handing it to a post-flip caller. */
  function sharedReads(fetchRead) {
    var slots = Object.create(null);
    return {
      read: function (kind, path) {
        if (slots[kind]) return slots[kind];
        // Synchronous kickoff, like the old inline api("GET", path) call: a
        // test that fires two overlapping readers sees one request on the
        // very same tick.
        var read = fetchRead(path).then(function (value) {
          if (slots[kind] === read) slots[kind] = null;
          return value;
        }, function (error) {
          if (slots[kind] === read) slots[kind] = null;
          throw error;
        });
        slots[kind] = read;
        return read;
      },
      invalidate: function (kind) { slots[kind] = null; },
      _slots: slots
    };
  }

  global.ApiCore = {
    configure: configure,
    setTier: setTier,
    blocks: blocks,
    endpoints: ADMIN_ENDPOINTS,
    req: req,
    api: api,
    apiForm: apiForm,
    sharedReads: sharedReads,
    cache: A.cond
  };
})(typeof globalThis !== "undefined" ? globalThis : this);
