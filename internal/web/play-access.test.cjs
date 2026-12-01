"use strict";

// Playback access tier guard: the pairing gate is raised only by an explicit
// server denial, and the grants panel never lets an un-authenticated visitor
// reach a management endpoint. Isolated DOM/fetch doubles — no browser, no server.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
const response = data => ({ ok: true, status: 200, json: async () => data, text: async () => JSON.stringify(data) });
const errorResponse = (status, body) => ({ ok: false, status, json: async () => body, text: async () => JSON.stringify(body) });
const now = () => Math.floor(Date.now() / 1000);

const visitor = { configured: true, authenticated: false, can_setup: false, secure_context: true, local: false, play: false };
const playDevice = { configured: true, authenticated: false, can_setup: false, secure_context: true, local: false, play: true };
const localHost = { configured: true, authenticated: true, can_setup: false, secure_context: true, local: true, play: true };
const legacy = { configured: true, authenticated: false, can_setup: false, secure_context: true };
const toggled = (h, name) => h.gated.filter(entry => entry[0] === name).at(-1);

function harness() {
  const elements = new Map();
  const h = { elements, calls: [], gated: [] };
  const get = selector => {
    if (!elements.has(selector)) {
      elements.set(selector, {
        textContent: "", innerHTML: "", dataset: {}, style: {}, value: "",
        closest: () => null, focus() {}, querySelector: () => null, querySelectorAll: () => [],
        setAttribute() {}, removeAttribute() {}
      });
    }
    return elements.get(selector);
  };
  const context = {
    console, URL, URLSearchParams, AbortController,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    MutationObserver: class { observe() {} disconnect() {} },
    document: {
      hidden: false, addEventListener() {}, querySelector: s => elements.get(s) || null, querySelectorAll: () => [],
      body: { classList: { toggle: (name, on) => h.gated.push([name, on]) } }
    },
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    fetch: async (route, opts = {}) => {
      h.calls.push({ method: opts.method || "GET", route });
      if (h.fetchHandler) return h.fetchHandler(route, opts);
      throw new Error("Unexpected mock request: " + route);
    }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-errors.js", "app.js", "settings.js", "play-access.js"]) {
    vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context, { filename: file });
  }
  h.run = code => vm.runInContext(code, context);
  h.run("toast=()=>{};setView=()=>{};confirmDlg=async()=>false");
  h.el = get;
  // Mount the shells the gate and the error card paint into before any assertion.
  ["#pair-gate-root", "#view", "#modal-root", "#drawer-root", "#confirm-root", "#toast-root"].forEach(get);
  h.html = selector => get(selector).innerHTML;
  h.session = session => h.run(`SETTINGS.session=${JSON.stringify(session)}`);
  h.openPlayback = () => {
    h.run('S.view="settings"');
    get("#settings-page");
    get("#play-auth-host").innerHTML = h.run("playAuthShell()");
    get("#play-auth-status");
  };
  return h;
}

test("the pairing gate opens only on an explicit server denial", () => {
  const h = harness();
  for (const [label, session] of [["legacy server", legacy], ["play grant", playDevice], ["localhost", localHost], ["no session", null]]) {
    h.session(session);
    h.run("pairPaint()");
    assert.equal(h.html("#pair-gate-root"), "", label + " must not be locked out");
  }
  assert.deepEqual(toggled(h, "play-tier"), ["play-tier", false], "the localhost administrator keeps the alert bell");
  h.session(legacy); h.run("pairPaint()");
  assert.deepEqual(toggled(h, "play-tier"), ["play-tier", true], "a server without tier fields still hides the bell from a visitor");
  h.session(visitor);
  h.run("pairPaint()");
  const gate = h.html("#pair-gate-root");
  assert.match(gate, /class="pair-gate"/);
  assert.match(gate, /data-act="pair-request"/);
  assert.doesNotMatch(gate, /data-act="pair-cancel"/, "an idle gate offers a request, not a cancel");
  assert.deepEqual(toggled(h, "pair-gated"), ["pair-gated", true]);
  assert.deepEqual(toggled(h, "play-tier"), ["play-tier", true], "a visitor gets no alert bell");
});

test("a pairing request paints the code and the approval closes the gate", async () => {
  const h = harness();
  h.session(visitor);
  let state = "pending";
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/play/pair" && method === "POST") return response({ code: "123456", expires_at: now() + 600, approved: false });
    if (route === "/api/v1/play/pair") return response({ state, expires_at: now() + 600 });
    if (route === "/api/v1/settings/session") return response({ ...visitor, play: state === "granted" });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run('ACT["pair-request"]()');
  const pending = h.html("#pair-gate-root");
  assert.match(pending, /1 2 3 4 5 6/, "the code is spaced for reading aloud");
  assert.match(pending, /data-pair-count/);
  assert.match(pending, /data-act="pair-cancel"/);
  state = "none";
  await h.run("pairTick()");
  assert.match(h.html("#pair-gate-root"), /配对请求已失效/, "a stale request is reported instead of polling forever");
  state = "granted";
  h.run("PAIR.code='123456';PAIR.mode='pending';pairPaint()");
  await h.run("pairTick()");
  assert.equal(h.html("#pair-gate-root"), "", "the gate closes once the session reports a play grant");
  assert.deepEqual(toggled(h, "pair-gated"), ["pair-gated", false]);
  assert.ok(h.calls.some(c => c.route === "/api/v1/settings/session"), "the session is re-read before the gate drops");
});

test("a refused play request opens the gate, or falls back after re-checking", async () => {
  const h = harness();
  h.session(visitor);
  h.run('viewError({code:"play_pairing_required"})');
  assert.match(h.html("#pair-gate-root"), /class="pair-gate"/, "viewError dispatches to the gate without waiting");
  assert.match(h.html("#view"), /正在等待播放授权…/);
  assert.equal(h.calls.length, 0, "a session that already denies playback needs no extra request");

  // A cached play grant that the server no longer honours must not strand the user.
  h.session(playDevice);
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/session") return response({ ...playDevice, play: false });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run('pairDenied(viewErrorCard)');
  assert.match(h.html("#pair-gate-root"), /class="pair-gate"/, "the refreshed denial raises the gate");

  h.el("#pair-gate-root").innerHTML = "";
  h.session(playDevice);
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/session") return response(playDevice);
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run('pairDenied(viewErrorCard)');
  assert.equal(h.html("#pair-gate-root"), "", "a device the server still grants keeps ordinary error handling");
  assert.match(h.html("#view"), /data-act="refresh-view"/);
});

test("a reload resumes the pairing it cannot show any more", async () => {
  // The pairing cookie survives, the typed code does not, so the gate has to ask
  // the server instead of offering a second request that needs a second approval.
  const h = harness();
  h.session(visitor);
  let state = "granted";
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/play/pair" && method === "POST") throw new Error("no new pairing may be requested");
    if (route === "/api/v1/play/pair") return response({ state, expires_at: now() + 600 });
    if (route === "/api/v1/settings/session") return response({ ...visitor, play: state === "granted" });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("pairEvaluate()");
  assert.equal(h.html("#pair-gate-root"), "", "an approval granted while the page was away closes the gate");
  assert.equal(h.calls.filter(c => c.method === "POST").length, 0, "resuming never spends a second pairing slot");

  const still = harness();
  still.session(visitor);
  still.fetchHandler = route => (route === "/api/v1/play/pair" ? response({ state: "pending", expires_at: now() + 540 }) : response(visitor));
  await still.run("pairEvaluate()");
  const gate = still.html("#pair-gate-root");
  assert.match(gate, /已提交的配对请求正在等待服务端本机批准。/);
  assert.match(gate, /data-pair-count/);
  assert.match(gate, /data-act="pair-cancel"/, "an in-flight request offers cancel, not a duplicate request");
  assert.doesNotMatch(gate, /pair-code/, "the code is not echoed to a device that no longer holds it");
  assert.equal(still.run("PAIR.mode"), "pending", "the countdown keeps polling for the approval");
});

test("the grants panel keeps a half-typed pairing code across refreshes", async () => {
  const h = harness();
  h.session(localHost);
  h.openPlayback();
  h.fetchHandler = route => (route === "/api/v1/play/grants"
    ? response({ available: true, ttl_days: 180, grants: [], pending: [{ id: "p1", ip: "192.168.0.44", created_at: now(), expires_at: now() + 540 }] })
    : response({}));
  h.el("#play-pair-code").value = "305935";
  await h.run("refreshPlayGrants()");
  assert.match(h.html("#play-auth-host"), /value="305935"/, "the five-second refresh must not discard the code being typed");

  await h.run("playApproveCode()");
  assert.deepEqual(h.calls.filter(c => c.route.endsWith("/grants/approve")), [{ method: "POST", route: "/api/v1/play/grants/approve" }]);
  assert.equal(h.run("PAIR.codeDraft"), "", "a spent code is not offered again after approval");
});

test("a failed grant operation stays on screen after the panel repaints", async () => {
  const h = harness();
  h.session(localHost);
  h.openPlayback();
  const deny = errorResponse(404, { code: "play_pair_not_found", error: { code: "play_pair_not_found", message: "no pairing request matches that code" } });
  h.fetchHandler = route => {
    if (route === "/api/v1/play/grants") return response({ available: true, ttl_days: 180, grants: [], pending: [] });
    if (route.endsWith("/grants/approve")) return deny;
    return response({});
  };
  h.el("#play-pair-code").value = "000000";
  await h.run("playApproveCode()");
  assert.match(h.html("#play-auth-status"), /没有等待批准的配对请求/, "the localized reason survives the repaint that follows it");
});

test("the grants panel is administrator-only and escapes device labels", async () => {
  const h = harness();
  h.session({ ...visitor, play: true });
  h.openPlayback();
  await h.run("refreshPlayGrants()");
  assert.equal(h.calls.length, 0, "a visitor must not reach the grants endpoint");
  assert.match(h.html("#play-auth-host"), /解锁管理员后才能批准配对/);

  h.session(localHost);
  const rows = {
    available: true, ttl_days: 180,
    grants: [{ id: "g1", label: "<script>bad</script>", ip: "192.168.0.31", created_at: now() - 60, last_used_at: now() - 60 }],
    pending: [{ id: "p1", ip: "192.168.0.44", label: "手机", created_at: now(), expires_at: now() + 540 }]
  };
  h.fetchHandler = route => (route === "/api/v1/play/grants" ? response(rows) : response({ ok: true }));
  await h.run("refreshPlayGrants()");
  const panel = h.html("#play-auth-host");
  assert.match(panel, /&lt;script&gt;bad&lt;\/script&gt;/);
  assert.doesNotMatch(panel, /<script>bad/);
  assert.equal((panel.match(/data-settings-admin/g) || []).length, 4, "approve, reject, rename and revoke are admin-gated");

  h.el("#play-pair-code").value = "12ab56";
  await h.run("playApproveCode()");
  assert.equal(h.calls.filter(c => c.route.endsWith("/grants/approve")).length, 0, "a non-numeric code is rejected locally");
  assert.match(h.html("#play-auth-status"), /配对码须为 6 位数字。/);
  h.el("#play-pair-code").value = "123456";
  await h.run("playApproveCode()");
  assert.deepEqual(h.calls.filter(c => c.route.endsWith("/grants/approve")), [{ method: "POST", route: "/api/v1/play/grants/approve" }]);

  await h.run("playRevokeGrant('g1')");
  assert.equal(h.calls.filter(c => c.route.endsWith("/grants/g1")).length, 0, "revocation needs confirmation");
  h.run("confirmDlg=async()=>true");
  await h.run("playRevokeGrant('g1')");
  assert.deepEqual(h.calls.filter(c => c.route.endsWith("/grants/g1")), [{ method: "DELETE", route: "/api/v1/play/grants/g1" }]);
});

test("a remote admin denial is explained instead of surfacing the raw diagnostic", async () => {
  const h = harness();
  h.session(localHost);
  h.openPlayback();
  h.fetchHandler = route => route === "/api/v1/play/grants"
    ? errorResponse(403, { code: "admin_local_only", error: { code: "admin_local_only", message: "admin actions require the server host" } })
    : response({});
  await h.run("refreshPlayGrants()");
  assert.match(h.html("#play-auth-host"), /管理操作仅可在服务端本机执行。/);
  assert.doesNotMatch(h.html("#play-auth-host"), /require the server host/);
});

test("the playback access strings are authored in every catalog locale", () => {
  const h = harness();
  h.openPlayback();
  // The auto-translate index is built once from the first locale's keys, so each
  // locale gets its own harness.
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    const t = locale === "zh-CN" ? h : harness();
    t.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    t.session(localHost);
    t.run('PAIR.view={available:true,ttlDays:180,grants:[{id:"g1",label:"Tablet",ip:"192.168.0.31",created_at:1700000000,last_used_at:1700000600}],pending:[{id:"p1",label:"Phone",ip:"192.168.0.44",created_at:1700000000,expires_at:Math.floor(Date.now()/1000)+540}]}');
    t.openPlayback();
    t.run("paintPlayAuth()");
    t.session(visitor);
    t.run("PAIR.code='123456';PAIR.expiresAt=Math.floor(Date.now()/1000)+600;PAIR.mode='pending';pairPaint()");
    const html = t.html("#play-auth-host") + t.html("#pair-gate-root");
    assert.doesNotMatch(html, /settings\.\w+|undefined|NaN/, locale);
    if (locale === "en") assert.doesNotMatch(html, /[\u3400-\u9fff]/, locale + " still shows untranslated text");
    if (locale === "zh-TW") assert.match(html, /裝置|授權/, locale);
  }
});

test("play authorization rides inside the authorization block", () => {
  const h = harness();
  assert.doesNotMatch(h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))"), /"playback"/);
  h.session(localHost);
  h.run('S.view="settings"');
  const shell = h.run("settingsSectionShell('authorization')");
  assert.match(shell, /id="play-auth-host"/);
  assert.match(shell, /id="play-auth-card"/);
  assert.match(shell, /id="lic-card"/, "the license card stays above the grants card");
  assert.ok(shell.indexOf('id="lic-card"') < shell.indexOf('id="play-auth-host"'), "play authorization renders after the license cards");
});

test("the settings page states that localhost unlocks without a password", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="settings"');
  h.el("#settings-admin");
  h.run("settingsPaintSession()");
  assert.match(h.html("#settings-admin"), /在服务端本机通过 localhost 打开控制台会自动解锁管理员/);
});
