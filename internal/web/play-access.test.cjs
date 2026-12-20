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

function harness({ qr = false, search = "" } = {}) {
  const elements = new Map();
  const h = { elements, calls: [], gated: [], focuses: [], storageWrites: [], logs: 0, scrubbed: [] };
  const element = () => ({
    textContent: "", innerHTML: "", dataset: {}, style: {}, value: "", inert: false, disabled: false, isConnected: true,
    contains(node) { for (; node; node = node.parentElement) if (node === this) return true; return false; },
    closest(selector) {
      for (let node = this; node; node = node.parentElement) {
        if ((selector.includes("[inert]") && node.inert) || (selector.includes("[hidden]") && node.hidden)) return node;
      }
      return null;
    },
    getClientRects() { return this.hidden ? [] : [{}]; },
    focus() {
      if (!this.isConnected || this.disabled || this.closest("[inert], [hidden]")) return;
      context.document.activeElement = this; h.focuses.push(this);
    },
    querySelector: () => null, querySelectorAll: () => [], setAttribute() {}, removeAttribute() {}
  });
  const get = selector => {
    if (!elements.has(selector)) elements.set(selector, element());
    return elements.get(selector);
  };
  // A browser address the deep-link reader can parse, scrub and re-read.
  const location = {
    protocol: "http:", host: "localhost", search,
    get href() { return this.protocol + "//" + this.host + (this.search || ""); }
  };
  h.location = location;
  const context = {
    console: Object.fromEntries(["log", "info", "warn", "error", "debug"].map(name => [name, () => { h.logs++; }])),
    localStorage: { getItem: () => null, setItem: key => h.storageWrites.push(key), removeItem() {} },
    URL, URLSearchParams, AbortController,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    MutationObserver: class { observe() {} disconnect() {} },
    document: {
      hidden: false, addEventListener() {}, querySelector: s => elements.get(s) || null, querySelectorAll: () => [],
      body: { classList: { toggle: (name, on) => h.gated.push([name, on]) } }
    },
    navigator: {}, location,
    history: { replaceState(state, title, url) { h.scrubbed.push(url); location.search = new URL(url, location.href).search; } },
    fetch: async (route, opts = {}) => {
      h.calls.push({ method: opts.method || "GET", route });
      if (h.fetchHandler) return h.fetchHandler(route, opts);
      throw new Error("Unexpected mock request: " + route);
    }
  };
  context.window = context;
  vm.createContext(context);
  // index.html loads the encoder ahead of every consumer. The default harness leaves it
  // out, so the gate is also proven to work without one.
  const files = ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-errors.js", "app.js", "settings.js", "play-access.js"];
  if (qr) files.splice(files.indexOf("app.js"), 0, "qrcode.js");
  for (const file of files) {
    vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context, { filename: file });
  }
  h.run = code => vm.runInContext(code, context);
  h.run("toast=()=>{};setView=()=>{};confirmDlg=async()=>false");
  h.el = get;
  // Mount the shells the gate and the error card paint into before any assertion.
  ["#app", "#pair-gate-root", "#view", "#modal-root", "#drawer-root", "#confirm-root", "#toast-root"].forEach(get);
  get("#sidebar").parentElement = get("#app");
  get("#app > .main").parentElement = get("#app");
  get("#view").parentElement = get("#app > .main");
  const root = get("#pair-gate-root");
  let markup = "", children = [];
  Object.defineProperty(root, "innerHTML", {
    get: () => markup,
    set(value) {
      for (const child of children) {
        if (context.document.activeElement === child) context.document.activeElement = context.document.body;
        child.isConnected = false; child.parentElement = null;
      }
      markup = value; children = [];
      if (!value) return;
      const dialog = element(); dialog.parentElement = root; children.push(dialog);
      for (const match of value.matchAll(/<button\b([^>]+)>/g)) {
        const button = element();
        button.dataset.act = /data-act="([^"]+)"/.exec(match[1])?.[1];
        button.disabled = /\sdisabled\b/.test(match[1]);
        button.parentElement = dialog; children.push(button);
      }
    }
  });
  root.querySelectorAll = selector => selector === "button:not(:disabled)" ? children.filter(el => el.dataset.act && !el.disabled) : [];
  root.querySelector = selector => selector === ".pair-gate" ? children[0] : children.find(el => el.dataset.act && selector.includes(`data-act="${el.dataset.act}"`));
  h.active = () => context.document.activeElement;
  h.focus = action => root.querySelector(`[data-act="${action}"]`).focus();
  h.tab = shiftKey => {
    let prevented = false;
    root.onkeydown({ key: "Tab", shiftKey, stopPropagation() {}, preventDefault() { prevented = true; } });
    return prevented;
  };
  h.html = selector => get(selector).innerHTML;
  h.session = session => h.run(`SETTINGS.session=${JSON.stringify(session)}`);
  // 遥控设备列表 lives on the devices page, in the list half; the map keeps its own layer.
  h.openPlayback = () => {
    h.run('S.view="devices"');
    get("#remote-auth-host").innerHTML = h.run("playAuthShell()");
    get("#remote-auth-status");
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
  assert.match(pending, /class="pair-code mono"[^>]*dir="ltr">\d{6}<\/div>/, "all six digits stay in reading order without literal spaces");
  assert.match(pending, /role="status" aria-live="polite">[\s\S]*正在等待管理员批准/);
  assert.equal(h.storageWrites.length, 0, "pairing codes stay in memory, not localStorage");
  assert.equal(h.logs, 0, "pairing must not log codes or responses");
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
  assert.match(gate, /role="status" aria-live="polite">[\s\S]*配对请求已提交，正在等待管理员批准。/);
  assert.match(gate, /data-pair-count/);
  assert.match(gate, /data-act="pair-cancel"/, "an in-flight request offers cancel, not a duplicate request");
  assert.doesNotMatch(gate, /pair-code/, "the code is not echoed to a device that no longer holds it");
  assert.equal(still.run("PAIR.mode"), "pending", "the countdown keeps polling for the approval");
});

test("pending polls retain the code without repainting or refocusing the gate", async () => {
  const h = harness(); h.session(visitor);
  h.run("PAIR.mode='pending';PAIR.code='012345';PAIR.expiresAt=Math.floor(Date.now()/1000)+600;pairPaint()");
  h.focus("pair-recheck");
  const focused = h.active(), count = h.focuses.length;
  h.el("[data-pair-count]");
  h.fetchHandler = () => response({ state: "pending", expires_at: now() + 580 });
  await h.run("pairTick()");
  assert.match(h.html("#pair-gate-root"), />0\d{5}<\/div>/, "a leading zero remains visible after a code-free poll");
  assert.equal(h.active(), focused);
  assert.equal(h.focuses.length, count);
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/play/pair" }]);
  assert.equal(h.storageWrites.length, 0);
  assert.equal(h.logs, 0);
});

for (const state of ["denied", "expired", "none"]) {
  test(`a ${state} pairing clears its code and offers another request`, async () => {
    const h = harness(); h.session(visitor);
    h.run("PAIR.mode='pending';PAIR.code='012345';PAIR.expiresAt=Math.floor(Date.now()/1000)-1;pairPaint()");
    assert.match(h.html("#pair-gate-root"), /配对码已失效/);
    h.focus("pair-cancel");
    h.fetchHandler = () => response({ state });
    await h.run("pairTick()");
    const gate = h.html("#pair-gate-root");
    assert.match(gate, /role="status" aria-live="polite">[\s\S]*配对请求已失效/);
    assert.match(gate, /data-act="pair-request"/);
    assert.match(gate, /data-act="pair-recheck"/);
    assert.doesNotMatch(gate, /pair-code|pair-cancel|data-pair-count/);
    assert.equal(h.run("PAIR.code.length"), 0);
    assert.equal(h.active().dataset.act, "pair-request");
  });
}

test("recheck preserves pending requests with and without a remembered code", async () => {
  for (const resumed of [false, true]) {
    const h = harness(); h.session(visitor);
    h.run(`PAIR.mode='pending';PAIR.code=${resumed ? "''" : "'012345'"};PAIR.expiresAt=Math.floor(Date.now()/1000)+600;pairPaint()`);
    let granted = false;
    h.fetchHandler = route => {
      if (route === "/api/v1/settings/session") return response(granted ? playDevice : visitor);
      if (route === "/api/v1/play/pair") return response({ state: "pending", expires_at: now() + 600 });
      throw new Error("Unexpected mock request: " + route);
    };
    h.focus("pair-recheck");
    await h.run('ACT["pair-recheck"]()');
    await new Promise(setImmediate); // Session refresh starts the code-free resume asynchronously.
    assert.match(h.html("#pair-gate-root"), /正在等待管理员批准/);
    assert.equal(h.html("#pair-gate-root").includes("pair-code"), !resumed);
    assert.equal(h.active().dataset.act, "pair-recheck");
    assert.equal(h.calls.filter(c => c.method === "POST").length, 0);
    granted = true;
    await h.run('ACT["pair-recheck"]()');
    assert.equal(h.html("#pair-gate-root"), "");
    assert.equal(h.el("#app").inert, false);
  }
});

test("gate focus follows request/cancel, survives repaints, and restores on close", async () => {
  const h = harness(); h.session(visitor);
  const previous = h.el("#before-gate"); previous.parentElement = h.el("#app"); previous.focus();
  h.el("#modal-root").inert = true;
  h.run("pairPaint()");
  assert.equal(h.active(), h.el("#pair-gate-root").querySelector(".pair-gate"));
  for (const id of ["#app", "#drawer-root", "#modal-root", "#confirm-root"]) assert.equal(h.el(id).inert, true);
  const count = h.focuses.length;
  h.run("pairPaint()");
  assert.equal(h.focuses.length, count, "an unchanged paint must not refocus");
  assert.equal(h.tab(true), true);
  assert.equal(h.active().dataset.act, "pair-recheck");
  assert.equal(h.tab(false), true);
  assert.equal(h.active().dataset.act, "pair-request");
  let finish;
  h.fetchHandler = route => route.endsWith("/cancel") ? response({ ok: true }) : new Promise(resolve => { finish = resolve; });
  const request = h.run('ACT["pair-request"]()');
  assert.equal(h.active().dataset.pairFocus, "pair-request", "a busy disabled button keeps a focus anchor");
  finish(response({ code: "012345", expires_at: now() + 600 }));
  await request;
  assert.equal(h.active().dataset.act, "pair-cancel");
  h.focus("pair-recheck");
  h.run("PAIR.note='尚未获得播放授权，请先申请配对。';pairPaint()");
  assert.equal(h.active().dataset.act, "pair-recheck");
  h.focus("pair-cancel");
  await h.run('ACT["pair-cancel"]()');
  assert.equal(h.active().dataset.act, "pair-request");
  assert.doesNotMatch(h.html("#pair-gate-root"), /pair-code|data-pair-count/);
  h.session(playDevice); h.run("pairEvaluate()");
  assert.equal(h.active(), previous);
  assert.equal(h.el("#app").inert, false);
  assert.equal(h.el("#drawer-root").inert, false);
  assert.equal(h.el("#modal-root").inert, true, "pre-existing inert state is preserved");
  assert.equal(h.el("#confirm-root").inert, false);
  assert.equal(h.storageWrites.length, 0);
  assert.equal(h.logs, 0);
});

test("closing the gate does not restore focus to detached, hidden, disabled or inert controls", () => {
  for (const state of ["detached", "hidden", "disabled", "inert"]) {
    const h = harness(); h.session(visitor);
    const previous = h.el("#before-gate"); previous.parentElement = h.el("#sidebar"); previous.focus();
    h.run("pairPaint()");
    if (state === "detached") previous.isConnected = false;
    if (state === "hidden") previous.hidden = true;
    if (state === "disabled") previous.disabled = true;
    if (state === "inert") h.el("#sidebar").inert = true;
    const count = h.focuses.length;
    h.session(playDevice); h.run("pairPaint()");
    assert.equal(h.focuses.length, count, state);
  }
});

test("gate isolation leaves mobile sidebar inert ownership with navigation", () => {
  const h = harness(); h.session(visitor);
  h.run(fs.readFileSync(path.join(assets, "experience.js"), "utf8"));
  const sidebar = h.el("#sidebar"), toggle = h.el("#mobile-nav-toggle"), close = h.el("#mobile-nav-close");
  toggle.parentElement = h.el("#app > .main"); close.parentElement = sidebar;
  h.run("XP.media={matches:true};toggleExperienceNav(true)");
  assert.equal(h.active(), close);
  h.run("pairPaint()");
  assert.equal(h.run("XP.mobileOpen"), false, "the sidebar keyboard trap is closed before opening the gate");
  assert.equal(sidebar.inert, true);
  assert.equal(h.el("#app > .main").inert, false);
  assert.equal(h.el("#app").inert, true);
  h.run("toggleExperienceNav(false)");
  assert.equal(h.el("#app").inert, true, "navigation cannot remove ancestor isolation");
  h.session(playDevice); h.run("pairPaint()");
  assert.equal(sidebar.inert, true, "a closed mobile sidebar remains inert after pairing");
  assert.equal(h.active(), toggle);
  h.session(visitor); h.run("pairPaint();XP.media.matches=false;toggleExperienceNav(false)");
  h.session(playDevice); h.run("pairPaint()");
  assert.equal(sidebar.inert, false, "a resize during pairing must not restore stale sidebar state");
});

test("the grants panel keeps a half-typed pairing code across refreshes", async () => {
  const h = harness();
  h.session(localHost);
  h.openPlayback();
  h.run("PAIR.addOpen=true;paintPlayAuth()");
  h.fetchHandler = route => (route === "/api/v1/play/grants"
    ? response({ available: true, ttl_days: 180, grants: [], pending: [{ id: "p1", ip: "192.168.0.44", created_at: now(), expires_at: now() + 540 }] })
    : response({}));
  assert.match(h.html("#remote-auth-host"), /id="play-pair-code"/, "the add entry opens the pairing form");
  h.el("#play-pair-code").value = "305935";
  await h.run("refreshPlayGrants()");
  assert.match(h.html("#remote-auth-host"), /value="305935"/, "a refresh while the form is open must not discard the code being typed");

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
  assert.match(h.html("#remote-auth-status"), /没有等待批准的配对请求/, "the localized reason survives the repaint that follows it");
});

test("the grants panel is administrator-only and escapes device labels", async () => {
  const h = harness();
  h.session({ ...visitor, play: true });
  h.openPlayback();
  await h.run("refreshPlayGrants()");
  assert.equal(h.calls.length, 0, "a visitor must not reach the grants endpoint");
  assert.match(h.html("#remote-auth-host"), /解锁管理员后才能批准配对/);

  h.session(localHost);
  const rows = {
    available: true, ttl_days: 180,
    grants: [{ id: "g1", label: "<script>bad</script>", ip: "192.168.0.31", created_at: now() - 60, last_used_at: now() - 60 }],
    pending: [{ id: "p1", ip: "192.168.0.44", label: "手机", created_at: now(), expires_at: now() + 540 }]
  };
  h.fetchHandler = route => (route === "/api/v1/play/grants" ? response(rows) : response({ ok: true }));
  await h.run("refreshPlayGrants()");
  const panel = h.html("#remote-auth-host");
  assert.match(panel, /&lt;script&gt;bad&lt;\/script&gt;/);
  assert.doesNotMatch(panel, /<script>bad/);
  assert.equal((panel.match(/data-settings-admin/g) || []).length, 10, "approve, reject, rename, revoke plus the six access states are admin-gated");

  h.el("#play-pair-code").value = "12ab56";
  await h.run("playApproveCode()");
  assert.equal(h.calls.filter(c => c.route.endsWith("/grants/approve")).length, 0, "a non-numeric code is rejected locally");
  assert.match(h.html("#remote-auth-status"), /配对码须为 6 位数字。/);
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
    ? errorResponse(403, { code: "settings_secure_context_required", error: { code: "settings_secure_context_required", message: "admin actions require a secure context" } })
    : response({});
  await h.run("refreshPlayGrants()");
  assert.match(h.html("#remote-auth-host"), /当前连接不允许管理操作，请改用 HTTPS 地址打开控制台。/);
  assert.doesNotMatch(h.html("#remote-auth-host"), /require a secure context/);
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
    // Both states of every access switch have to be authored, not only the live one.
    t.run('PAIR.tls={play_pairing:true,admin_http:false,redirect:true};PAIR.tlsTried=true;paintPlayAuth()');
    const onStates = t.html("#remote-auth-host");
    t.run('PAIR.tls={play_pairing:false,admin_http:true,redirect:false};paintPlayAuth()');
    t.session(visitor);
    t.run("PAIR.code='123456';PAIR.expiresAt=Math.floor(Date.now()/1000)+600;PAIR.mode='pending';pairPaint()");
    const html = t.html("#remote-auth-host") + onStates + t.html("#pair-gate-root");
    assert.doesNotMatch(html, /settings\.\w+|undefined|NaN/, locale);
    if (locale === "en") assert.doesNotMatch(html, /[\u3400-\u9fff]/, locale + " still shows untranslated text");
    if (locale === "zh-TW") assert.match(html, /裝置|授權/, locale);
  }
});

test("the remote controller list left the settings block for the device list", () => {
  const h = harness();
  assert.doesNotMatch(h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))"), /"playback"/);
  h.session(localHost);
  h.run('S.view="settings"');
  const shell = h.run("settingsSectionShell('authorization')");
  assert.doesNotMatch(shell, /play-auth-host|remote-auth-host|play-auth-card|remote-auth-card/, "no second entry survives in settings");
  assert.match(shell, /id="lic-card"/, "the license cards keep the block to themselves");
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.run("PAIR.view={available:true,ttlDays:180,grants:[],pending:[]};PAIR.addOpen=false;paintPlayAuth()");
  const card = h.html("#remote-auth-host");
  assert.match(card, /id="remote-auth-card"/);
  assert.match(card, /data-act="play-auth-add"/, "the add entry rides with the list");
  assert.match(card, /data-act="play-auth-refresh"/);
  assert.doesNotMatch(card, /play-pair-code/, "the pairing form stays folded until it is asked for");
  h.run('ACT["play-auth-add"]()');
  assert.match(h.html("#remote-auth-host"), /id="play-pair-code"/, "adding opens the pairing form in place");
  assert.match(h.html("#remote-auth-host"), /data-act="play-auth-add"/);
  h.run('ACT["play-auth-add"]()');
  assert.equal(h.run("PAIR.addOpen"), false, "the same button folds the form away again");
  assert.doesNotMatch(h.html("#remote-auth-host"), /play-pair-code/);
});

test("the card reads grants only while the device list is on screen", async () => {
  const h = harness();
  h.session(localHost);
  h.el("#remote-auth-host");
  h.fetchHandler = route => (route === "/api/v1/play/grants" ? response({ available: true, ttl_days: 180, grants: [], pending: [] }) : response({}));
  h.run('S.view="settings"');
  await h.run("refreshPlayAuth(true)");
  assert.equal(h.calls.length, 0, "a view that does not show the card must not read it");
  h.run('S.view="devices"');
  await h.run("refreshPlayAuth(true)");
  assert.deepEqual(h.calls.filter(c => c.route === "/api/v1/play/grants"), [{ method: "GET", route: "/api/v1/play/grants" }]);
  const before = h.calls.length;
  await h.run("refreshPlayAuth(false)");
  assert.equal(h.calls.length, before, "the four-second device poll reuses the card's own clock");
  await h.run("refreshPlayAuth(true)");
  assert.equal(h.calls.filter(c => c.route === "/api/v1/play/grants").length, 2, "a manual refresh steps outside that clock");
});

test("inventory events update grant data without replacing a focused pairing draft", async () => {
  const h = harness(); h.session(localHost); h.openPlayback();
  const draft = h.el("#play-pair-code"); draft.value = "123";
  draft.closest = selector => selector === "#remote-auth-card" ? h.el("#remote-auth-host") : null;
  draft.focus();
  const before = h.html("#remote-auth-host");
  h.fetchHandler = route => route === "/api/v1/play/grants"
    ? response({ available: true, ttl_days: 180, grants: [{ id: "new", label: "New remote" }], pending: [] }) : response({});
  await h.run("refreshPlayAuth(true, true)");
  assert.equal(h.run("PAIR.view.grants[0].label"), "New remote");
  assert.equal(h.run("PAIR.paintPending"), true);
  assert.equal(h.html("#remote-auth-host"), before); assert.equal(h.active(), draft); assert.equal(draft.value, "123");
  h.el("#outside").focus(); h.run("paintPlayAuth()");
  assert.equal(h.run("PAIR.paintPending"), false); assert.equal(h.run("PAIR.codeDraft"), "123");
  assert.match(h.html("#remote-auth-host"), /New remote/);
});

test("the settings page states that the local network unlocks without a password", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="settings"');
  h.el("#settings-admin");
  h.el("#settings-session-footer");
  h.run("settingsPaintSession()");
  assert.match(h.html("#settings-session-footer"), /从服务端本机或同一内网打开控制台会自动解锁管理员/);
  assert.match(h.html("#settings-session-footer"), /HIFIHUB_LAN_ADMIN=0/, "the note names the switch that puts the password back");
  // S5: the full mechanics stay verbatim, folded behind a one-line conclusion.
  assert.match(h.html("#settings-session-footer"), /<details class="settings-advanced settings-session-note"><summary>本机与同一内网自动解锁管理员；外网仍需密码。<\/summary>/);
  assert.match(h.html("#settings-session-footer"), /data-act="settings-logout"/, "the lock entry rides with the session note");
  assert.equal(h.el("#settings-admin").hidden, true, "an unlocked session keeps the admin card hidden rather than removing it");
  assert.equal(h.html("#settings-admin"), "");
  h.session(visitor);
  h.run("settingsPaintSession()");
  assert.match(h.html("#settings-admin"), /id="settings-password"/, "a locked session brings the unlock form back");
  assert.equal(h.el("#settings-admin").hidden, false);
  assert.equal(h.html("#settings-session-footer"), "");
});

test("the pairing form and the request rows keep one button column", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.run('PAIR.view={available:true,ttlDays:180,grants:[{id:"g1",label:"Tablet",ip:"192.168.0.31",created_at:1700000000,last_used_at:1700000600}],pending:[{id:"p1",label:"Phone",ip:"192.168.0.44",created_at:1700000000,expires_at:Math.floor(Date.now()/1000)+540}]};PAIR.addOpen=true;paintPlayAuth()');
  const card = h.html("#remote-auth-host");
  assert.match(card, /id="play-pair-code"/, "the open add panel carries the pairing form");
  assert.match(card, /class="play-auth-acts"><button[^>]*data-act="play-pair-deny"/, "a pending row parks its button in the list's action column");
  assert.match(card, /class="play-auth-acts"><button[^>]*data-act="play-grant-rename"/, "the grants row uses the same column");
  const css = fs.readFileSync(path.join(assets, "play-access.css"), "utf8");
  assert.match(css, /\.play-auth-form \{[^}]*align-items: flex-end/, "the button rides the input's bottom edge");
  assert.match(css, /\.play-auth-form \{[^}]*flex-wrap: wrap/, "a longer label in another locale takes the button onto its own line instead of crushing the code box");
  assert.match(css, /\.play-auth-form \.field \{[^}]*margin-bottom: 0/, "the stacked field margin must not drop the button below the input");
});

test("row actions line up in one rail and the card keeps its block gap", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.run('PAIR.view={available:true,ttlDays:180,grants:[{id:"g1",label:"Tablet",ip:"192.168.0.31",created_at:1700000000,last_used_at:1700000600},{id:"g2",label:"Phone",ip:"192.168.0.32",created_at:1700000000}],pending:[{id:"p1",label:"Laptop",ip:"192.168.0.44",created_at:1700000000,expires_at:Math.floor(Date.now()/1000)+540}]};paintPlayAuth()');
  const card = h.html("#remote-auth-host");
  assert.equal((card.match(/class="play-auth-acts"/g) || []).length, 3, "every row carries its actions in the rail, none in the name column");
  const css = fs.readFileSync(path.join(assets, "play-access.css"), "utf8");
  assert.match(css, /\.play-auth-acts \{[^}]*display: grid/, "the rail is a grid so cells match across rows");
  assert.match(css, /\.play-auth-acts \{[^}]*grid-template-columns: repeat\(2, 7\.5rem\)/, "fixed cells: a longer label cannot widen a row out of line");
  assert.match(css, /\.play-auth-acts \{[^}]*justify-content: end/, "the rail rides the right edge of the row");
  assert.match(css, /\.play-auth-acts > \.btn:last-child \{[^}]*grid-column: 2/, "a one-action row keeps its button in the right cell");
  assert.match(css, /\.play-auth-acts > \.btn \{[^}]*white-space: normal/, "long labels wrap inside the cell instead of overflowing it");
  assert.match(css, /@media \(max-width: 640px\)[\s\S]*?\.play-auth-acts \{[^}]*grid-column: 1 \/ -1[\s\S]*?repeat\(auto-fit, minmax\(7rem, 1fr\)\)/, "on a narrow row the rail takes the full width and lets the buttons stack");
  // The card gap has to survive the workspace wrapper: #remote-auth-host mounts inside
  // #tc-workspace, so the gap rule lives in terminal-center.css and targets non-empty
  // children of the workspace rather than a fixed sibling selector.
  const tc = fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8");
  assert.match(tc, /<div id="tc-workspace">\$\{tcWorkspace\(\)\}<\/div>/, "the workspace wraps the node card and the controller host");
  const tcCss = fs.readFileSync(path.join(assets, "terminal-center.css"), "utf8");
  assert.match(tcCss, /#tc-workspace > :not\(:empty\) \{[^}]*margin-top: 16px/, "the workspace owns the 16px gap for non-empty children");
  assert.doesNotMatch(css, /#terminal-center > .card \+ #remote-auth-host/, "no child combinator: the host is not a child of the shell");
});

// The three access rows used to report a boot-time environment; they now move the running
// gates, so each one has to offer both states and patch the one it was clicked on.
test("the access rows are switches, not badges", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.run('PAIR.tls={play_pairing:false,admin_http:true,redirect:false};PAIR.tlsTried=true;paintPlayAuth()');
  const card = h.html("#remote-auth-host");
  assert.equal((card.match(/data-act="play-access-set"/g) || []).length, 6, "three rows, two states each");
  for (const kind of ["play_pairing=1", "play_pairing=0", "admin_http=1", "admin_http=0", "redirect_https=1", "redirect_https=0"]) {
    assert.match(card, new RegExp(`data-kind="${kind}"`), `the rail offers ${kind}`);
    assert.match(card, new RegExp(`data-kind="${kind}"[^>]*data-settings-admin`), `${kind} is administrator-gated`);
  }
  // The state the server reported is the filled button, so the row reads without a legend.
  assert.match(card, /class="btn primary xs"[^>]*data-kind="admin_http=1"/, "cleartext management is the live state");
  assert.match(card, /class="btn ghost xs"[^>]*data-kind="admin_http=0"/);
  assert.match(card, /class="btn primary xs"[^>]*data-kind="play_pairing=0"/, "pairing off is the live state");
  assert.match(card, /class="btn primary xs"[^>]*data-kind="redirect_https=0"/, "direct access is the live state");
  assert.doesNotMatch(card.slice(card.indexOf("服务端访问方式"), card.indexOf("服务端访问方式") + 4000), /play-auth-list"><div class="play-auth-row"><div class="play-auth-main"><strong>播放配对<\/strong>.*settings-badge/, "no badge survives in a switch row");
  // The switches share the grants rail's two fixed cells, so the three rows line up the way
  // the device list above them does instead of shrinking to each label.
  assert.equal((card.match(/class="play-auth-acts" role="group"[^>]*><button[^>]*data-act="play-access-set"/g) || []).length, 3, "each switch rides the same action column");
  const css = fs.readFileSync(path.join(assets, "play-access.css"), "utf8");
  assert.match(css, /\.play-auth-acts \{[^}]*grid-template-columns: repeat\(2, 7\.5rem\)/, "the switch keeps the two-cell rail that lines the rows up");
});

test("an access switch patches the one field and keeps the row honest", async () => {
  const h = harness();
  h.session(localHost);
  h.openPlayback();
  const writes = [];
  let tlsReads = 0;
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/settings/tls") { tlsReads++; return response({ play_pairing: false, admin_http: true, redirect: false }); }
    if (route === "/api/v1/settings/access" && method === "PATCH") {
      writes.push(JSON.parse(opts.body));
      const body = writes.at(-1);
      return response({
        play_pairing: !!body.play_pairing, admin_http: body.admin_http !== false,
        redirect_https: !!body.redirect_https, https_enabled: false, stored: true,
      });
    }
    return response({ available: true, ttl_days: 180, grants: [], pending: [] });
  };
  await h.run("refreshPlayGrants()");
  assert.equal(tlsReads, 1, "the card reads the running state once per unlock");
  await h.run("playAccessSet('play_pairing=1')");
  assert.equal(writes.length, 1, "one click is one write");
  assert.deepEqual(writes[0], { play_pairing: true }, "only the clicked switch is sent");
  // The repaint reads PAIR.tls, so the response has to land there or the row snaps back.
  assert.equal(h.run("PAIR.tls.play_pairing"), true);
  assert.equal(tlsReads, 1, "the repaint comes from the response, not a second GET");
  await h.run("playAccessSet('redirect_https=1')");
  assert.deepEqual(writes.at(-1), { redirect_https: true }, "the row sends the API field, not its own key");
  assert.equal(h.run("PAIR.tls.redirect"), true, "the response key is folded back into the tls snapshot");
  await h.run("playAccessSet('https_enabled=1')");
  await h.run("playAccessSet('')");
  assert.equal(writes.length, 2, "only a field the card rendered may be written");
  // A refusal leaves the state alone: the row keeps reporting what the server said before.
  h.fetchHandler = route => route === "/api/v1/settings/access"
    ? errorResponse(409, { code: "settings_access_redirect_unavailable", error: { code: "settings_access_redirect_unavailable", message: "no https listener" } })
    : response({ available: true, ttl_days: 180, grants: [], pending: [] });
  const before = h.run("JSON.stringify(PAIR.tls)");
  await h.run("playAccessSet('admin_http=0')");
  assert.equal(h.run("JSON.stringify(PAIR.tls)"), before, "a refused change does not repaint as if it landed");
  assert.match(h.html("#remote-auth-status"), /本机未监听 HTTPS/);
});

test("the audio transport rows stay read-only", () => {
  const h = harness();
  h.session(localHost);
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.run('PAIR.tls={play_pairing:true,admin_http:false,redirect:true};PAIR.zat={policy:"auto",addr:"0.0.0.0:7800",spki:"abc",node_total:3,node_transit:{tls:2,plain:1}};PAIR.zatTried=true;paintPlayAuth()');
  const card = h.html("#remote-auth-host");
  const transport = card.slice(card.indexOf("音频传输加密"));
  assert.ok(transport.length > 20, "the transport block still reports");
  assert.doesNotMatch(transport, /play-access-set/, "no switch belongs to the audio path");
  assert.match(transport, /settings-badge|class="badge/, "the transport rows keep their badges");
  assert.match(card.slice(card.indexOf("服务端访问方式"), card.indexOf("音频传输加密")), /跳转 HTTPS/, "the redirect row shows its live state");
});

/* ---------- Wave 1 P0-2: the pairing QR and the deep link it carries ---------- */
const pendingPair = (route, opts = {}) => {
  const method = opts.method || "GET";
  if (route === "/api/v1/play/pair" && method === "POST") return response({ code: "123456", expires_at: now() + 600 });
  if (route === "/api/v1/play/pair") return response({ state: "pending", expires_at: now() + 600 });
  if (route === "/api/v1/settings/session") return response(visitor);
  throw new Error("Unexpected mock request: " + route);
};

test("the gate draws a scannable code beside the digits", () => {
  const h = harness({ qr: true });
  h.session(visitor);
  h.run("PAIR.code='123456';PAIR.mode='pending';PAIR.expiresAt=Math.floor(Date.now()/1000)+600;pairPaint()");
  const gate = h.html("#pair-gate-root");
  assert.match(gate, /class="pair-code mono"[^>]*dir="ltr">123456</, "the digits stay typeable");
  const frame = /<div class="pair-qr qr-frame" role="img" aria-label="([^"]*)">([\s\S]*?)<\/div>/.exec(gate);
  assert.ok(frame, "the code rides a labelled frame");
  assert.ok(frame[1].length > 4, "the frame says what it is for");
  assert.match(frame[2], /^<svg class="qr-svg" viewBox="(-2 -2 (\d+) \2)" shape-rendering="crispEdges"/);
  // http://localhost/?pair=123456 is 29 bytes: version 3 plus two quiet modules per side.
  assert.equal(/viewBox="-2 -2 (\d+)/.exec(frame[2])[1], "33");
  assert.equal(frame[2].includes("currentColor"), true, "the plate flips the code to dark-on-light");
  h.run("pairPaint()");
  assert.equal(h.html("#pair-gate-root"), gate, "an unchanged paint keeps the same code");
});

test("the gate still pairs without an encoder or with an address too long to encode", () => {
  const bare = harness();
  bare.session(visitor);
  bare.run("PAIR.code='123456';PAIR.mode='pending';pairPaint()");
  assert.match(bare.html("#pair-gate-root"), /class="pair-code mono"/, "the digits stay without the encoder");
  assert.doesNotMatch(bare.html("#pair-gate-root"), /pair-qr/, "no frame is painted when qrSVG is missing");

  const h = harness({ qr: true });
  h.session(visitor);
  h.run('location.host = "living-room-music-server-0123456789.lab.example.com";');
  h.run("PAIR.code='123456';PAIR.mode='pending';pairPaint()");
  assert.equal(h.run('qrSVG(pairDeepHref("123456"))'), "", "the deep link is past version 4 capacity");
  assert.doesNotMatch(h.html("#pair-gate-root"), /pair-qr/, "an unscannable code is hidden, not left as an empty plate");
  assert.match(h.html("#pair-gate-root"), /data-act="pair-cancel"/, "the gate keeps working");
});

test("a console opened from a pairing QR files the request once and scrubs the code", async () => {
  const h = harness({ qr: true, search: "?pair=123456" });
  h.session(visitor);
  h.fetchHandler = pendingPair;
  await h.run("pairEvaluate()");
  await new Promise(setImmediate);
  assert.deepEqual(h.calls.filter(c => c.method === "POST"), [{ method: "POST", route: "/api/v1/play/pair" }],
    "the scan replaces the first click");
  assert.deepEqual(h.scrubbed, ["/"], "the address bar loses the code straight away");
  assert.equal(h.location.search, "", "and stays clean for a back navigation or a shared screenshot");
  assert.match(h.html("#pair-gate-root"), /class="pair-qr qr-frame"/, "the scanned device gets its own code to show");
  await h.run("pairEvaluate()");
  await new Promise(setImmediate);
  assert.equal(h.calls.filter(c => c.method === "POST").length, 1, "the same load never spends the code twice");
  assert.equal(h.scrubbed.length, 1, "and never scrubs the address twice");
  assert.equal(h.storageWrites.length, 0, "the scanned code stays in memory");
  assert.equal(h.logs, 0, "nothing about the code is logged");
});

for (const search of ["", "?pair=12ab56", "?pair=1234567", "?pair=", "?deep=123456"]) {
  test(`a pair parameter that is not six digits (${search || "absent"}) is left alone`, async () => {
    const h = harness({ qr: true, search });
    h.session(visitor);
    h.fetchHandler = (route, opts = {}) => {
      const method = opts.method || "GET";
      if (route === "/api/v1/play/pair" && method === "POST") throw new Error("a bad code may not request a pairing");
      if (route === "/api/v1/play/pair") return response({ state: "none" });
      if (route === "/api/v1/settings/session") return response(visitor);
      throw new Error("Unexpected mock request: " + route);
    };
    await h.run("pairEvaluate()");
    await new Promise(setImmediate);
    assert.deepEqual(h.scrubbed, [], search + " must not rewrite the address");
    assert.equal(h.run("PAIR.deepDone"), true, "each load still spends exactly one read");
    assert.equal(h.calls.filter(c => c.method === "POST").length, 0);
  });
}

test("an administrator scanning the code gets the approval box pre-filled", async () => {
  const h = harness({ qr: true, search: "?pair=654321" });
  h.session(localHost);
  h.run('S.view="devices"');
  h.el("#remote-auth-host");
  h.fetchHandler = route => route === "/api/v1/play/grants"
    ? response({ available: true, ttl_days: 180, grants: [], pending: [{ id: "p1", ip: "192.168.0.44", expires_at: now() + 540 }] })
    : response({});
  await h.run("pairEvaluate()");
  assert.equal(h.run("PAIR.codeDraft"), "654321", "the code lands in the draft the form renders from");
  assert.equal(h.run("PAIR.addOpen"), true, "and the add panel opens itself");
  assert.match(h.html("#remote-auth-host"), /id="play-pair-code"[\s\S]*?value="654321"/);
  assert.deepEqual(h.scrubbed, ["/"], "the administrator address bar is scrubbed too");
  assert.equal(h.calls.filter(c => c.route === "/api/v1/play/pair").length, 0, "an admin does not pair with itself");
  assert.equal(h.storageWrites.length, 0);
  // Approving from there is the ordinary path, with the scanned code as the input value.
  h.el("#play-pair-code").value = "654321";
  h.el("#play-pair-code").closest = () => null;
  await h.run("playApproveCode()");
  assert.deepEqual(h.calls.filter(c => c.route.endsWith("/grants/approve")), [{ method: "POST", route: "/api/v1/play/grants/approve" }]);
});

test("the QR frame is styled as a light plate in every locale", () => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.match(css, /\.qr-frame \{[^}]*background: var\(--text\)[^}]*\}/, "the plate is light for the camera");
  assert.match(css, /\.qr-frame \{[^}]*color: var\(--bg\)/, "and the modules it inherits are dark");
  assert.match(css, /\.qr-frame \.qr-svg \{[^}]*height: auto/, "the code keeps its square aspect");
  const gate = fs.readFileSync(path.join(assets, "play-access.css"), "utf8");
  assert.match(gate, /\.pair-qr \{[^}]*align-self: center/, "the gate centres the plate");
  assert.match(gate, /\.pair-qr \.qr-svg \{[^}]*width: min\(/, "and caps it on a phone");
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    const h = harness({ qr: true });
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    h.session(visitor);
    h.run("PAIR.code='123456';PAIR.mode='pending';pairPaint()");
    const label = /class="pair-qr qr-frame" role="img" aria-label="([^"]*)"/.exec(h.html("#pair-gate-root"));
    assert.ok(label, locale);
    if (locale === "en") assert.match(label[1], /scan/i, locale + " labels the frame in English");
    if (locale === "zh-TW") assert.match(label[1], /掃/, locale);
  }
});
