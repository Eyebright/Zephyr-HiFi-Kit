"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
function deferred() { let resolve, reject; const promise = new Promise((r, j) => { resolve = r; reject = j; }); return { promise, resolve, reject }; }
// A release the server has already read: the chain card is a pure state read, so the
// harness hands it the report instead of a feed. Tests overwrite h.chain when the shape
// of a link is the thing under test.
function chainReport() {
  return {
    mode: "enforce", strict: true, trust_root: "0123456789abcdef0123456789abcdef",
    upstream: { status: "ok", detail: "SHA256SUMS 已随发布签名", feed_url: "https://github.example/releases/latest", checked_at: 20, current: "0.57", latest: "0.58", available: true, manifest_signed: true },
    cache: { status: "warn", detail: "缓存的 SHA256SUMS 签名缺失", version: "0.58", packages: 2, manifest_signed: false, verified: false },
    fleet: { status: "ok", detail: "1 台待升级，分发包齐备", target: "0.58", total: 3, unavailable: 1, converged: 1, outdated: 1, unserved: 0, offline: 0 }
  };
}
function harness() {
  const elements = new Map();
  const element = () => ({ innerHTML: "", textContent: "", dataset: {}, contains: () => false, classList: { toggle() {}, add() {}, remove() {} }, setAttribute() {}, querySelectorAll: () => [] });
  for (const id of ["terminal-center", "tc-access", "tc-errors", "tc-discovery", "tc-network", "tc-workspace", "nd-chips", "nd-bulk", "nd-table", "tc-seats", "tc-task-filters", "tc-task-list", "tc-task-pages", "drawer-root", "modal-root"]) elements.set("#" + id, element());
  const h = { elements, calls: [], nodes: [], jobs: [], rollouts: [], commands: {}, apps: {}, devices: {}, statuses: {}, power: {}, system: {}, chain: chainReport(), agents: [], history: {}, historyReads: [], network: { dlna: true, airplay: false, devices: [], candidates: [] }, authenticated: false, actions: [], playerRefreshes: 0, sessionEvents: [], listeners: {} };
  const on = (type, fn) => { (h.listeners[type] = h.listeners[type] || []).push(fn); };
  const context = {
    console, URL, URLSearchParams, AbortController, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    document: { hidden: false, activeElement: null, addEventListener: on, getElementById: () => null, querySelector: s => elements.get(s) || null, querySelectorAll: () => [] },
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    settingsAdmin: () => h.authenticated,
    experienceSessionChanged: (...args) => { if (typeof context.terminalCenterSessionChanged === "function") context.terminalCenterSessionChanged(); return h.sessionEvents.push(args); },
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (h.override) { const value = await h.override(method, route, body); if (value !== undefined) return value; }
      if (method === "POST" && route === "/dlna/search") return h.network;
      if (method === "POST" && /^\/(dlna|airplay)\/devices\/[^/]+\/ignore$/.test(route)) return { ignored: true };
      if (method === "DELETE" && /^\/(dlna|airplay)\/devices\//.test(route)) return { removed: true };
      if (method === "POST" && /^\/nodes\/[^/]+\/devices\/[^/]+\/activate$/.test(route)) return { ok: true };
      if (method === "POST" && route === "/update/check") return { state: "idle" };
      assert.equal(method, "GET");
      if (route === "/nodes") return h.nodes;
      if (route === "/discovery/agents") return h.agents;
      if (route === "/devices/network") return h.network;
      if (route === "/jobs") return h.jobs;
      if (route === "/rollouts") return h.rollouts;
      if (route === "/license") return { effective_seats: 3, builtin_seats: 3 };
      if (route === "/settings/session") return { authenticated: h.authenticated };
      if (route === "/update/fleet") return { nodes: [] };
      if (route === "/update/chain") return h.chain;
      const [pathname, query = ""] = route.split("?");
      const match = pathname.match(/^\/nodes\/([^/]+)(?:\/(.+))?$/);
      if (match) {
        const id = decodeURIComponent(match[1]);
        if (!match[2]) return h.nodes.find(n => n.node_id === id);
        if (match[2] === "commands") return h.commands[id] || [];
        if (match[2] === "apps") return h.apps[id] || [];
        if (match[2] === "devices") return { devices: h.devices[id] || [] };
        if (match[2] === "local/api/status") return h.statuses[id];
        if (match[2] === "power") return { actions: h.power[id] || [] };
        if (match[2] === "system") return h.system[id];
        if (match[2] === "metrics/history") { h.historyReads.push({ id, query }); return h.history[id] || []; }
        if (match[2] === "play") return { connected: false, device_key: new URLSearchParams(query).get("device_key") };
      }
      throw new Error("Unexpected route: " + route);
    },
    __toast: (...args) => h.actions.push(args),
    __drawer: (title, sub, body, foot, opts) => { h.drawer = { title, body, foot, opts }; context.hDrawer = h.drawer; },
    __player: id => h.actions.push(["player", id]),
    __refreshPlayer: () => { h.playerRefreshes++; },
    __view: view => h.actions.push(["view", view])
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "app.js"]) vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context);
  vm.runInContext(fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8"), context);
  vm.runInContext(`req = (method, route, opts) => __api(method, route, opts?.body ? JSON.parse(opts.body) : undefined); toast = __toast; S.view = 'devices'; openDrawer = (title, sub, body, foot, opts) => { drawerCtx = opts.ctx; __drawer(title, sub, body, foot, opts); }; setDrawerBody = html => __drawer('', '', html, '', {}); setDrawerTitle = (title, sub) => { if (hDrawer) { hDrawer.title = title; hDrawer.sub = sub; } }; setDrawerFoot = foot => { if (hDrawer) hDrawer.foot = foot; }; openPlayer = __player; refreshPlayerBar = async () => { __refreshPlayer(); };`, context);
  h.run = source => vm.runInContext(source, context);
  h.context = context;
  h.node = (id, status = "offline") => ({ node_id: id, alias: "终端 " + id, status, arch: "arm64", distro: "debian", playing: false, authorized: true });
  return h;
}

const discoveryAgent = (id = "found/a") => ({ id, machine_id: "machine-1", ip: "192.168.1.23", port: 8090, protocol: "http", arch: "arm64", version: "0.90", fingerprint: "abcdef0123456789abcdef0123456789", discovered_at: 10, expires_at: 20 });
async function discoveryHarness() {
  const h = harness(); h.authenticated = true; h.agents = [discoveryAgent()];
  await h.run("refreshTerminalCenter()");
  return h;
}

test("a subsequent inventory refresh keeps discovery results visible without a loading flash", async () => {
  const h = await discoveryHarness(), result = deferred(), started = deferred();
  const before = h.elements.get("#tc-discovery").innerHTML;
  h.override = (_, route) => {
    if (route === "/discovery/agents") { started.resolve(); return result.promise; }
  };
  const work = h.run("refreshTerminalCenter()");
  await started.promise;
  assert.equal(h.run("TC.discovery.loading"), false);
  assert.equal(h.run("TC.network.loading"), false);
  assert.equal(h.elements.get("#tc-discovery").innerHTML, before);
  result.resolve(h.agents); await work;
  assert.doesNotMatch(h.elements.get("#tc-discovery").innerHTML, /正在查找/);
});

test("heartbeat timestamps and telemetry do not replace the device table", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.devices.a = [{hw:"hw:0,0", reported_name:"HDA Intel PCH · ALC3253 Analog", enabled:true, present:true, online:true}];
  await h.run("refreshTerminalCenter()");
  h.run("TC.expanded.add('a'); paintNodeTable()");
  const table = h.elements.get("#nd-table");
  let html = table.innerHTML, writes = 0;
  Object.defineProperty(table, "innerHTML", { get: () => html, set: value => { html = value; writes++; } });
  h.nodes[0].last_seen = 12345; h.nodes[0].cpu = 70; h.nodes[0].mem_mb = 123; h.nodes[0].temp_c = 40;
  await h.run("refreshTerminalCenter()");
  assert.equal(writes, 0);
  assert.match(html, /HDA Intel PCH · ALC3253 Analog/);
  assert.match(html, /tc-dev-key">hw:0,0<\/td>/);
  assert.doesNotMatch(html, /a::hw:0,0/);
  h.devices.a[0].name = "书房 DAC";
  await h.run("refreshTerminalCenter()");
  assert.equal(writes, 1);
  assert.match(html, /书房 DAC/);
  assert.doesNotMatch(html, /HDA Intel PCH · ALC3253 Analog/);
  assert.equal(h.run("playbackDeviceKey({node_id:'a',hw:'hw:0,0'})"), "a::hw:0,0");
});

// A card stand-in whose switches read the live DOM: every query re-parses the painted HTML,
// and an assignment by the "operator" shadows it until the next paint replaces the rows.
function switchCard() {
  const el = { dataset: {}, contains: () => false, classList: { toggle() {}, add() {}, remove() {} }, setAttribute() {}, textContent: "", writes: 0, _html: "", user: new Map() };
  el.querySelectorAll = selector => selector === '[data-change="tc-dev-act"]' ? tcParsedSwitches(el) : [];
  el.querySelector = selector => el.querySelectorAll(selector)[0] || null;
  Object.defineProperty(el, "innerHTML", {
    get: () => el._html,
    set: value => { el._html = String(value); el.writes++; el.user.clear(); }
  });
  return el;
}
function tcParsedSwitches(el) {
  return (el._html.match(/<input[^>]*data-change="tc-dev-act"[^>]*>/g) || []).map(tag => {
    const id = (tag.match(/data-id="([^"]*)"/) || [])[1] || "", hw = (tag.match(/data-hw="([^"]*)"/) || [])[1] || "";
    const key = id + " " + hw;
    return { dataset: { id, hw }, get checked() { return el.user.has(key) ? el.user.get(key) : / checked/.test(tag); }, set checked(v) { el.user.set(key, !!v); } };
  });
}

test("heartbeat ticks re-paint neither the discovery nor the network card", async () => {
  const h = harness(); h.authenticated = true; h.nodes = [h.node("a", "online")];
  h.agents = [discoveryAgent()];
  h.network = { dlna: true, airplay: false, stream_addr: "http://192.168.1.5", devices: [
    { id: "spk-1", kind: "airplay", node_id: "a", hw: "airplay:1", name: "书房音箱", address: "192.168.1.9", online: true, enabled: false, registered: true }
  ], candidates: [] };
  await h.run("refreshTerminalCenter()");
  const discovery = h.elements.get("#tc-discovery"), network = h.elements.get("#tc-network");
  const counted = new Map();
  for (const el of [discovery, network]) {
    let html = el.innerHTML, writes = 0;
    Object.defineProperty(el, "innerHTML", { get: () => html, set: value => { html = value; writes++; } });
    counted.set(el, () => writes);
  }
  h.nodes[0].last_seen = 99999; h.nodes[0].cpu = 66; h.nodes[0].mem_mb = 900; h.nodes[0].temp_c = 55;
  await h.run("refreshTerminalCenter()");
  assert.equal(counted.get(discovery)(), 0, "the discovery card survives the heartbeat refresh");
  assert.equal(counted.get(network)(), 0, "the network card survives the heartbeat refresh");
  h.network.devices[0].name = "客厅音箱";
  await h.run("refreshTerminalCenter()");
  assert.ok(counted.get(network)() > 0, "a renamed speaker does repaint the network card");
});

test("a hand-flipped network switch survives an unrelated repaint and yields to its own answer", async () => {
  const h = harness(); h.authenticated = true; h.nodes = [h.node("a", "online")];
  h.network = { dlna: true, airplay: false, devices: [
    { id: "spk-1", kind: "airplay", node_id: "a", hw: "airplay:1", name: "书房音箱", address: "192.168.1.9", online: true, enabled: false, registered: true }
  ], candidates: [] };
  const card = switchCard();
  h.elements.set("#tc-network", card);
  await h.run("refreshTerminalCenter()");
  const painted = card.writes;
  assert.ok(painted > 0, "the admin read paints the card once");
  const spk = card.querySelectorAll('[data-change="tc-dev-act"]')[0];
  assert.equal(spk.checked, false, "the painted row starts switched off");
  spk.checked = true; // the operator clicks; the activate write is still in flight
  await h.run("refreshTerminalCenter()");
  assert.equal(card.writes, painted, "an unchanged read must not replace the card at all");
  assert.equal(card.querySelectorAll('[data-change="tc-dev-act"]')[0].checked, true, "the poll that changed nothing keeps the hand on the switch");
  h.network.devices[0].name = "客厅音箱";
  await h.run("refreshTerminalCenter()");
  assert.ok(card.writes > painted, "a real change repaints the card");
  assert.match(card.innerHTML, /客厅音箱/);
  assert.equal(card.querySelectorAll('[data-change="tc-dev-act"]')[0].checked, true, "the repaint keeps the unconfirmed switch value");
  h.network.devices[0].enabled = true; // the write landed
  await h.run("refreshTerminalCenter()");
  assert.equal(card.querySelectorAll('[data-change="tc-dev-act"]')[0].checked, true);
  h.network.devices[0].enabled = false; h.network.devices[0].name = "书房音箱";
  await h.run("refreshTerminalCenter()");
  assert.equal(card.querySelectorAll('[data-change="tc-dev-act"]')[0].checked, false, "a server-side flip paints the truth once no hand opposes it");
});

test("the task table keeps its rows across a poll that changed nothing", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.jobs = [{ id: "job-1", kind: "deploy", status: "running", created_at: 100, node_ids: ["a"] }];
  h.run("TC.tab='tasks'; S.nodes=[{node_id:'a',alias:'终端 a',status:'online'}]; TC.loading=false");
  await h.run("refreshTerminalTaskRecords()");
  const list = h.elements.get("#tc-task-list");
  let html = list.innerHTML, writes = 0;
  Object.defineProperty(list, "innerHTML", { get: () => html, set: value => { html = value; writes++; } });
  await h.run("refreshTerminalTaskRecords()");
  assert.equal(writes, 0, "an identical task poll leaves the table (and the caret) alone");
  h.jobs[0].status = "done";
  await h.run("refreshTerminalTaskRecords()");
  assert.equal(writes, 1, "a finished job repaints the row");
});

test("task polling never reloads the device inventory", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  await h.run("refreshTerminalCenter()");
  h.run("TC.tab='tasks'"); h.calls.length = 0;
  await h.run("refreshTerminalTaskRecords()");
  assert.deepEqual(h.calls.map(c => c.route), ["/jobs", "/rollouts", "/update/fleet", "/nodes/a/commands"]);
});

test("discovery is queried only after an authenticated session and keeps the manual wizard", async () => {
  const h = harness(), session = deferred(), started = deferred(), list = deferred();
  h.agents = [discoveryAgent()]; h.authenticated = true;
  h.override = (_, route) => {
    if (route === "/settings/session") return session.promise;
    if (route === "/discovery/agents") { started.resolve(); return list.promise; }
  };
  const work = h.run("refreshTerminalCenter()");
  assert.equal(h.calls.some(c => c.route === "/discovery/agents"), false);
  session.resolve({ authenticated: true }); await started.promise;
  assert.match(h.elements.get("#tc-discovery").innerHTML, /正在查找未添加终端/);
  list.resolve(h.agents); await work;
  const html = h.elements.get("#tc-discovery").innerHTML;
  for (const text of ["发现 1 台未添加终端", "192.168.1.23", "arm64", "0.90", "abcdef012345"]) assert.ok(html.includes(text));
  assert.ok(html.includes(`title="${h.agents[0].fingerprint}"`));
  assert.equal((html.match(/<button /g) || []).length, 2);
  assert.match(html, />添加<\/button>/); assert.match(html, />忽略<\/button>/);
  assert.match(h.run("shellNodes()"), /data-act="wz-open"/);
  assert.equal(h.run("S.nodes.length"), 0);
  h.run("setTerminalTab('tasks')"); assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
  h.run("setTerminalTab('nodes')"); assert.match(h.elements.get("#tc-discovery").innerHTML, /192\.168\.1\.23/);
});

test("nonadmins never query discovery and an empty admin list adds no banner", async () => {
  const h = harness(); h.agents = [discoveryAgent()];
  await h.run("refreshTerminalCenter()");
  await h.run("ACT['tc-discovery-claim']({id:'found/a'})");
  assert.equal(h.calls.some(c => c.route.startsWith("/discovery/agents")), false);
  assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
  h.authenticated = true; h.agents = [];
  await h.run("refreshTerminalCenter()");
  assert.equal(h.calls.filter(c => c.route === "/discovery/agents").length, 1);
  assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
});

test("claim and ignore send empty bodies to encoded IDs, lock both buttons, and never imply online", async t => {
  for (const action of ["claim", "ignore"]) await t.test(action, async () => {
    const h = await discoveryHarness(), post = deferred(), started = deferred();
    h.override = (method, route) => {
      if (method === "POST") {
        assert.equal(route, `/discovery/agents/found%2Fa/${action}`);
        started.resolve(); return post.promise;
      }
    };
    const work = h.run(`ACT['tc-discovery-${action}']({id:'found/a'})`);
    assert.equal((h.elements.get("#tc-discovery").innerHTML.match(/ disabled>/g) || []).length, 2);
    await h.run("ACT['tc-discovery-claim']({id:'found/a'}); ACT['tc-discovery-ignore']({id:'found/a'})");
    await started.promise;
    assert.equal(h.calls.filter(c => c.method === "POST").length, 1);
    assert.deepEqual(JSON.parse(JSON.stringify(h.calls.find(c => c.method === "POST").body)), {});
    h.agents = [];
    const node = h.node("claimed", "offline");
    if (action === "claim") h.nodes = [node];
    post.resolve(action === "claim" ? node : { ok: true }); await work;
    assert.equal(h.run("TC.discovery.items.length"), 0);
    assert.equal(h.run("TC.discovery.pending.size"), 0);
    assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
    assert.deepEqual(h.actions, [[action === "claim" ? "已添加，等待首次心跳" : "已忽略 24 小时", "ok"]]);
    assert.equal(h.run("S.nodes.some(n => n.status === 'online')"), false);
    if (action === "claim") assert.equal(h.run("S.nodes[0].status"), "offline");
    await h.run(`ACT['tc-discovery-${action}']({id:'found/a'})`);
    assert.equal(h.calls.filter(c => c.method === "POST").length, 1);
  });
});

test("discovery escapes every server field, attributes and operation errors", async () => {
  const h = harness(), bad = '\"><img src=x onerror=alert(1)>&';
  h.authenticated = true;
  h.agents = [{ ...discoveryAgent(), id: bad, ip: bad, arch: bad, version: bad, fingerprint: bad }];
  await h.run("refreshTerminalCenter()");
  let html = h.elements.get("#tc-discovery").innerHTML;
  assert.doesNotMatch(html, /<img|<script|title=""><|data-id=""></);
  assert.ok(html.includes('&quot;&gt;&lt;img src=x onerror=alert(1)&gt;&amp;'));
  h.override = (method, route) => {
    if (method === "POST") { assert.equal(route, `/discovery/agents/${encodeURIComponent(bad)}/ignore`); throw new Error(bad); }
  };
  await h.run(`ACT['tc-discovery-ignore']({id:${JSON.stringify(bad)}})`);
  html = h.elements.get("#tc-discovery").innerHTML;
  assert.doesNotMatch(html, /<img/); assert.match(html, /操作失败，可重试/);
  assert.equal(h.run("TC.discovery.pending.size"), 0);
});

test("list failures are distinct from empty, remain retryable and do not affect manual addition", async () => {
  const h = harness(); h.authenticated = true;
  h.override = (_, route) => { if (route === "/discovery/agents") throw new Error('<script>offline</script>'); };
  await h.run("refreshTerminalCenter()");
  assert.match(h.elements.get("#tc-discovery").innerHTML, /未添加终端读取失败/);
  assert.match(h.elements.get("#tc-discovery").innerHTML, /&lt;script&gt;/);
  assert.doesNotMatch(h.elements.get("#tc-discovery").innerHTML, /<script>/);
  assert.match(h.elements.get("#tc-discovery").innerHTML, /data-act="tc-discovery-refresh"/);
  assert.match(h.run("tcWorkspace()"), /data-act="wz-open"/);
  h.override = null; h.agents = [discoveryAgent()];
  await h.run("ACT['tc-discovery-refresh']()");
  assert.match(h.elements.get("#tc-discovery").innerHTML, /发现 1 台/);
  h.override = (_, route) => route === "/discovery/agents" ? {} : undefined;
  await h.run("refreshTerminalCenter()");
  assert.match(h.elements.get("#tc-discovery").innerHTML, /发现列表响应不完整/);
  assert.equal(h.run("TC.discovery.items.length"), 1);
});

test("the device list mounts the remote controller card and the tasks tab does not", () => {
  const h = harness();
  const nodes = h.run("TC.tab='nodes'; tcWorkspace()");
  assert.match(nodes, /id="remote-auth-host"/, "遥控设备列表 mounts under the device list");
  assert.ok(nodes.includes(h.run("tcT('tcAuthHostMissing')")), "a console without the play-access module says so instead of leaving a silent gap");
  assert.doesNotMatch(h.run("TC.tab='tasks'; tcWorkspace()"), /remote-auth-host/, "one host, on the list that uses it");
});

test("failed claim and ignore unlock and retain the target for an explicit retry", async t => {
  for (const action of ["claim", "ignore"]) await t.test(action, async () => {
    const h = await discoveryHarness(); let fail = true;
    h.override = method => {
      if (method !== "POST") return;
      if (fail) throw new Error("try again");
      h.agents = []; return action === "claim" ? h.node("added") : { ok: true };
    };
    await h.run(`ACT['tc-discovery-${action}']({id:'found/a'})`);
    assert.equal(h.run("TC.discovery.items.length"), 1);
    assert.equal(h.run("TC.discovery.pending.size"), 0);
    assert.match(h.elements.get("#tc-discovery").innerHTML, /try again/);
    assert.doesNotMatch(h.elements.get("#tc-discovery").innerHTML, / disabled/);
    assert.deepEqual(h.actions, []);
    fail = false; await h.run(`ACT['tc-discovery-${action}']({id:'found/a'})`);
    assert.equal(h.run("TC.discovery.items.length"), 0);
    assert.equal(h.calls.filter(c => c.method === "POST").length, 2);
  });
});

test("a refresh snapshot cannot resurrect an agent claimed or ignored during that request", async t => {
  for (const action of ["claim", "ignore"]) await t.test(action, async () => {
    const h = await discoveryHarness(), list = deferred(), started = deferred(), posted = deferred();
    const old = [discoveryAgent(), discoveryAgent("other")]; let first = true;
    h.override = (method, route) => {
      if (route === "/discovery/agents" && first) { first = false; started.resolve(); return list.promise; }
      if (method === "POST") { h.agents = [old[1]]; posted.resolve(); return action === "claim" ? h.node("added") : { ok: true }; }
    };
    const refresh = h.run("refreshTerminalCenter()"); await started.promise;
    const work = h.run(`ACT['tc-discovery-${action}']({id:'found/a'})`); await posted.promise;
    list.resolve(old); await refresh; await work;
    assert.equal(h.run("TC.discovery.items.some(a => a.id === 'found/a')"), false);
    assert.equal(h.run("TC.discovery.items[0].id"), "other");
    assert.doesNotMatch(h.elements.get("#tc-discovery").innerHTML, /data-id="found\/a"/);
  });
});

test("only the newest discovery refresh may update the list or its error", async () => {
  const h = await discoveryHarness(), old = deferred(), latest = deferred(); let count = 0;
  h.override = (_, route) => route === "/discovery/agents" ? (++count === 1 ? old.promise : latest.promise) : undefined;
  const first = h.run("refreshTerminalDiscovery()"), second = h.run("refreshTerminalDiscovery()");
  latest.resolve([discoveryAgent("latest")]); await second;
  old.reject(new Error("stale failure")); await first;
  assert.equal(h.run("TC.discovery.items[0].id"), "latest");
  assert.equal(h.run("TC.discovery.error"), ""); assert.equal(h.run("TC.discovery.loading"), false);
});

test("session failure immediately erases discovery even when the nodes request is pending or fails", async () => {
  const h = await discoveryHarness(), nodes = deferred(), failed = deferred();
  h.override = (_, route) => {
    if (route === "/nodes") return nodes.promise;
    if (route === "/settings/session") { failed.resolve(); throw new Error("no session"); }
  };
  const before = h.calls.filter(c => c.route === "/discovery/agents").length;
  const work = h.run("refreshTerminalCenter()"); await failed.promise;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.run("TC.admin"), false); assert.equal(h.run("TC.discovery.items.length"), 0);
  assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
  nodes.reject(new Error("no nodes")); await work;
  assert.equal(h.calls.filter(c => c.route === "/discovery/agents").length, before);
  assert.match(h.elements.get("#tc-errors").innerHTML, /管理员会话状态暂不可用/);
});

test("logout and navigation clear pending discovery and discard late list and action results", async t => {
  for (const boundary of ["logout", "navigation"]) for (const request of ["list", "action", "session"]) await t.test(`${boundary}: ${request}`, async () => {
    const h = await discoveryHarness(), pending = deferred(), started = deferred();
    h.override = (method, route) => {
      if ((request === "list" && route === "/discovery/agents") || (request === "action" && method === "POST") || (request === "session" && route === "/settings/session")) { started.resolve(); return pending.promise; }
    };
    const work = h.run(request === "list" ? "refreshTerminalCenter()" : "ACT['tc-discovery-claim']({id:'found/a'})");
    await started.promise;
    if (boundary === "logout") {
      h.authenticated = false; h.run("experienceSessionChanged(true)");
      assert.deepEqual(h.sessionEvents, [[true]]);
    } else h.run("cleanupTerminalCenter(); S.view='library'");
    assert.equal(h.run("TC.admin"), false); assert.equal(h.run("TC.discovery.items.length"), 0);
    assert.equal(h.run("TC.discovery.pending.size"), 0); assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
    pending.resolve(request === "list" ? h.agents : request === "session" ? { authenticated: true } : h.node("added")); await work;
    assert.equal(h.run("TC.admin"), false); assert.equal(h.run("TC.discovery.items.length"), 0);
    assert.equal(h.elements.get("#tc-discovery").innerHTML, ""); assert.deepEqual(h.actions, []);
    if (request === "session") assert.equal(h.calls.some(c => c.method === "POST"), false);
  });
});

test("a lost or unverifiable admin session clears old discovery and prevents writes", async t => {
  for (const mode of ["nonadmin", "failed"]) await t.test(mode, async () => {
    const h = await discoveryHarness(); h.authenticated = false;
    if (mode === "failed") h.override = (_, route) => { if (route === "/settings/session") throw new Error("session offline"); };
    await h.run("ACT['tc-discovery-claim']({id:'found/a'})");
    assert.equal(h.calls.some(c => c.method === "POST"), false);
    assert.equal(h.run("TC.discovery.items.length"), 0); assert.equal(h.run("TC.discovery.pending.size"), 0);
    assert.equal(h.run("TC.admin"), false); assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
  });
});

test("a prior epoch cannot overwrite discovery in a newly mounted terminal center", async () => {
  const h = await discoveryHarness(), pending = deferred(), started = deferred(); let first = true;
  h.override = (_, route) => {
    if (route === "/discovery/agents" && first) { first = false; started.resolve(); return pending.promise; }
  };
  const work = h.run("refreshTerminalCenter()"); await started.promise;
  h.run("cleanupTerminalCenter()");
  h.elements.set("#terminal-center", { innerHTML: "" });
  h.agents = [discoveryAgent("new-center")]; await h.run("refreshTerminalCenter()");
  pending.resolve([discoveryAgent("old-center")]); await work;
  assert.equal(h.run("TC.discovery.items[0].id"), "new-center");
  assert.doesNotMatch(h.elements.get("#tc-discovery").innerHTML, /old-center/);
  assert.equal(h.run("TC.busy"), null);
});

test("unauthorized discovery reads and writes clear the sensitive list", async t => {
  for (const status of [401, 403]) for (const request of ["list", "action"]) await t.test(`${status}: ${request}`, async () => {
    const h = await discoveryHarness();
    h.override = (method, route) => {
      if ((request === "list" && route === "/discovery/agents") || (request === "action" && method === "POST")) throw Object.assign(new Error("denied"), { status });
    };
    await h.run(request === "list" ? "refreshTerminalCenter()" : "ACT['tc-discovery-ignore']({id:'found/a'})");
    assert.equal(h.run("TC.admin"), false); assert.equal(h.run("TC.discovery.items.length"), 0);
    assert.equal(h.elements.get("#tc-discovery").innerHTML, "");
  });
});

test("discovery copy is complete in Simplified Chinese, Traditional Chinese and English", async () => {
  let messages;
  vm.runInNewContext(fs.readFileSync(path.join(assets, "i18n-features.js"), "utf8"), { I18n: { register: (_, entries) => { messages = entries; } } });
  const keys = Object.keys(messages).filter(key => key.startsWith("tcDiscovery"));
  assert.ok(keys.length >= 12);
  for (const key of keys) { assert.equal(messages[key].length, 3); assert.ok(messages[key].every(text => typeof text === "string" && text.length)); }
  const h = await discoveryHarness(), before = h.calls.length;
  for (const [locale, title, add, fingerprint, arch] of [
    ["zh-CN", "发现 1 台未添加终端", "添加", "指纹", "架构"],
    ["zh-TW", "發現 1 臺未新增終端", "新增", "指紋", "架構"],
    ["en", "Unadded terminals discovered: 1", "Add", "Fingerprint", "Architecture"]
  ]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)}); paintTerminalCenter()`);
    const html = h.elements.get("#tc-discovery").innerHTML;
    for (const text of [title, fingerprint, arch, `>${add}</button>`]) assert.ok(html.includes(text));
    assert.doesNotMatch(html, /features\./);
  }
  assert.equal(h.calls.length, before);
});

test("task filter paints respect focus by default but force translated labels without changing filters", () => {
  const h = harness(), filters = h.elements.get("#tc-task-filters"), focused = { value: "removed" };
  h.context.document.activeElement = focused;
  filters.contains = el => el === focused;
  filters.innerHTML = "focused draft";
  h.run(`S.nodes=[{node_id:'a',alias:'Alias <kept>'}]; S.search='keep search'; S.sel.add('a');
    TC.taskNode='removed'; TC.taskType='agent'; TC.taskState='pending'; TC.page=3;`);
  const before = h.run("JSON.stringify([S,TC])");
  for (const [locale, nodeLabel, typeLabel, stateLabel] of [
    ["en", "Terminal", "Type", "Status"], ["zh-TW", "終端", "類型", "狀態"], ["zh-CN", "终端", "类型", "状态"]
  ]) {
    const html = filters.innerHTML;
    h.run(`I18n.setPreference(${JSON.stringify(locale)}); paintTerminalFilters(); paintTerminalFilters(false)`);
    assert.equal(filters.innerHTML, html, "ordinary refresh must not replace focused filters");
    h.run("paintTerminalFilters(true)");
    for (const label of [nodeLabel, typeLabel, stateLabel]) assert.ok(filters.innerHTML.includes(`<span>${label}</span>`));
    assert.ok(filters.innerHTML.includes(h.run("tcT('tcTaskFilter',{field:tcT('status')})")));
    assert.ok(filters.innerHTML.includes(h.run("tcT('tcPersistentNote')")));
    assert.match(filters.innerHTML, /<option value="removed" selected>removed<\/option>/);
    assert.match(filters.innerHTML, /<option value="agent" selected>/);
    assert.match(filters.innerHTML, /<option value="pending" selected>/);
    assert.match(filters.innerHTML, /Alias &lt;kept&gt;/);
    assert.equal((filters.innerHTML.match(/ selected>/g) || []).length, 3);
    assert.equal(h.run("JSON.stringify([S,TC])"), before);
    assert.equal(h.run("S.sel.has('a')"), true);
    assert.equal(h.context.document.activeElement, focused);
    assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
  }
  h.context.document.activeElement = null; filters.innerHTML = "unfocused stale labels";
  h.run("paintTerminalFilters()");
  assert.match(filters.innerHTML, /任务状态/);
  h.elements.delete("#tc-task-filters");
  assert.doesNotThrow(() => h.run("paintTerminalFilters(); paintTerminalFilters(true)"));
});

test("terminal language changes retain the workspace and repaint cached tabs without requests or action replay", async t => {
  for (const tab of ["nodes", "tasks"]) await t.test(tab, () => {
    const h = harness(), root = h.elements.get("#terminal-center"), workspace = h.elements.get("#tc-workspace");
    h.run(`TC.tab=${JSON.stringify(tab)}; TC.loading=false; TC.epoch=9; TC.busy={pending:true};
      TC.taskNode='a'; TC.taskType='agent'; TC.taskState='pending'; TC.page=2;
      TC.detail={node_id:'a'}; TC.detailTab='services'; TC.errors=[{key:'tcSessionUnavailable'}];
      S.nodes=[{node_id:'a',alias:'Keep alias',status:'offline',authorized:true}];
      S.sel.add('a'); S.search='Keep'; S.nodeFilter='offline'; S.nodeSort={key:'alias',dir:-1};
      S.play={node_id:'a',position:42}; S.nodeQueue.a=[{id:'queued'}];
      TC.commands=Array.from({length:31},(_,i)=>({id:'c'+i,node_id:'a',type:'agent-upgrade',status:'pending',created_at:i+1}));
      window.filterPaints=[]; const filtersForLanguageTest=paintTerminalFilters;
      paintTerminalFilters=(force)=>{ filterPaints.push(force); return filtersForLanguageTest(force); };`);
    const parts = new Map();
    const part = (selector, innerHTML) => ({ innerHTML, replaceWith(next) { assert.ok(next); parts.set(selector, part(selector, next.innerHTML)); } });
    for (const selector of [".page-head", ".tc-tabs"]) parts.set(selector, part(selector, "old labels"));
    const add = { innerHTML: "old add label" };
    root.querySelector = selector => selector === "[data-act='wz-open']" ? tab === "nodes" ? add : null : parts.get(selector) || null;
    // Only extract the two replaceable shell fragments, not a simulated browser DOM.
    h.context.document.createElement = tag => {
      assert.equal(tag, "div");
      return { innerHTML: "", querySelector(selector) {
        const html = selector === ".page-head" ? this.innerHTML.match(/<div class="page-head">([\s\S]*?)<nav class="tc-tabs"/)[1]
          : this.innerHTML.match(/<nav class="tc-tabs"[\s\S]*?<\/nav>/)[0];
        return { innerHTML: html };
      } };
    };
    for (const node of [root, workspace]) Object.defineProperty(node, "innerHTML", { get: () => "retained workspace", set() { assert.fail("translation must not replace terminal roots"); } });
    if (tab === "nodes") h.elements.delete("#tc-task-filters");
    else {
      const focused = { value: "a" }; h.context.document.activeElement = focused;
      h.elements.get("#tc-task-filters").contains = el => el === focused;
    }
    const state = h.run("JSON.stringify([S,TC])"), busy = h.run("TC.busy"), commands = h.run("TC.commands");
    for (const [locale, addLabel, taskLabel] of [
      ["en", "Add terminal", "Task history"],
      ["zh-TW", "新增終端", "工作紀錄"],
      ["zh-CN", "添加终端", "任务记录"]
    ]) {
      h.run(`filterPaints.length=0; I18n.setPreference(${JSON.stringify(locale)}); terminalCenterLanguageChanged()`);
      assert.doesNotMatch(parts.get(".page-head").innerHTML, /<h1>/);
      assert.ok(parts.get(".page-head").innerHTML.includes("data-act=\"tc-advanced\""));
      assert.ok(parts.get(".tc-tabs").innerHTML.includes(taskLabel));
      assert.ok(parts.get(".tc-tabs").innerHTML.includes(`data-tab="${tab}" aria-pressed="true"`));
      assert.equal(h.elements.get("#terminal-center"), root); assert.equal(h.elements.get("#tc-workspace"), workspace);
      assert.deepEqual(Array.from(h.run("filterPaints")), tab === "tasks" ? [true, undefined] : [true]);
      if (tab === "nodes") {
        assert.ok(add.innerHTML.includes(addLabel));
        assert.match(h.elements.get("#nd-table").innerHTML, /Keep alias/);
        assert.match(h.elements.get("#nd-chips").innerHTML, /data-f="offline" aria-pressed="true"/);
      } else {
        assert.ok(h.elements.get("#tc-task-filters").innerHTML.includes(h.run("tcT('tcAllNodes')")), "forced paint updates even focused filters");
        assert.ok(h.elements.get("#tc-task-list").innerHTML.includes(h.run("tcT('tcAwaitingReport')")));
        assert.equal((h.elements.get("#tc-task-list").innerHTML.match(/data-act="tc-task-open"/g) || []).length, 6);
      }
      assert.ok(h.elements.get("#tc-access").innerHTML.includes(h.run("tcT('tcReadOnly')")));
      assert.ok(h.elements.get("#tc-errors").innerHTML.includes(h.run("tcT('tcSessionUnavailable')")));
      assert.equal(h.run("JSON.stringify([S,TC])"), state);
      assert.equal(h.run("TC.busy"), busy); assert.equal(h.run("TC.commands"), commands);
      assert.equal(h.run("S.sel.has('a')"), true);
      assert.deepEqual(h.calls, []); assert.deepEqual(h.actions, []);
    }
    h.elements.delete("#terminal-center"); h.context.document.createElement = () => assert.fail("missing root must be a no-op");
    assert.doesNotThrow(() => h.run("terminalCenterLanguageChanged()"));
  });
});

test("the workspace subscribes to locale changes itself, now that it is not hosted by settings", () => {
  const h = harness();
  const subscribed = (h.listeners["language-changed"] || []).filter(fn => String(fn).includes("terminalCenterLanguageChanged"));
  assert.equal(subscribed.length, 1, "terminal-center must register exactly one locale listener");
  h.run("marks=[]; terminalCenterLanguageChanged = () => marks.push('repaint');");
  subscribed[0]();
  assert.deepEqual(Array.from(h.run("marks")), ["repaint"]);
  h.run("marks.length = 0; S.view = 'overview';");
  subscribed[0]();
  assert.deepEqual(Array.from(h.run("marks")), [], "a locale change must not repaint a hidden workspace");
  assert.deepEqual(h.calls, []);
});

/* ---------- 软件包与源, now a 播放设备 sub-page ---------- */
test("the package page ships its own shell, async hosts and admin-gated controls", () => {
  const h = harness();
  h.run("TC.admin=false");
  const guest = h.run("shellPackages()");
  for (const id of ["packages-page", "packages-error", "packages-access", "cat-apps", "cat-boms", "bom-report"]) assert.ok(guest.includes(`id="${id}"`), id);
  assert.match(guest, /data-act="refresh-view"/);
  assert.doesNotMatch(guest, /data-act="apt-sources"/, "a read-only visitor gets no source entry at all");
  assert.equal((guest.match(/<section class="card/g) || []).length, 2, "the standalone source card is gone; only the library and the BOM card remain");
  assert.doesNotMatch(guest, /id="packages-chain"/, "the chain report is admin-tier, so a visitor gets no half-populated card");
  assert.match(guest, /<details class="settings-advanced[^>]*">\s*<summary>/, "the advanced block keeps the summary the locale repaint targets");
  for (const act of ["app-create", "bom-new", "bom-import"]) assert.doesNotMatch(guest, new RegExp(`data-act="${act}"`), act + " must stay hidden from a read-only visitor");
  assert.doesNotMatch(guest, /settings-block-packages|settings-anchors|data-anchor=/, "the moved module carries no settings chrome");
  assert.equal(h.run("shellFor('packages') === shellPackages()"), true);
  h.run("TC.admin=true");
  const admin = h.run("shellPackages()");
  for (const act of ["app-create", "apt-sources", "bom-new", "bom-import"]) assert.match(admin, new RegExp(`data-act="${act}"`), act);
  assert.match(admin, /data-act="apt-sources"[\s\S]*?data-act="app-create"/, "sources is a sibling button beside 添加组件, not a nested section");
  assert.match(admin, /id="packages-chain"/, "an admin shell carries the update chain card");
  assert.equal((admin.match(/<section class="card/g) || []).length, 3, "the chain card is the only card an admin session adds");
});

test("opening the package page reads the session and the catalog only", async () => {
  const h = harness();
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  h.elements.set("#packages-access", { innerHTML: "old note" });
  h.elements.set("#packages-error", { innerHTML: "old banner" });
  h.run("S.view='packages'; TC.epoch=4; S.nodes=[{node_id:'a',alias:'Keep me'}]; S.apps=[]; S.boms=[];");
  await h.run("refreshPackages()");
  assert.deepEqual(h.calls.map(c => c.route), ["/settings/session", "/apps", "/boms", "/boms?status=published"]);
  assert.equal(h.run("TC.admin"), false);
  assert.equal(h.run("S.nodes.length"), 1, "the inventory must not pull the terminal table behind it");
  assert.equal(h.run("S.nodes[0].alias"), "Keep me");
  assert.match(h.elements.get("#packages-access").innerHTML, /data-act="tc-login"/);
  assert.equal(h.elements.get("#packages-error").innerHTML, "");
  h.calls.length = 0;
  h.authenticated = true;
  await h.run("refreshPackages()");
  assert.equal(h.run("TC.admin"), true);
  assert.equal(h.elements.get("#packages-access").innerHTML, "");
  h.calls.length = 0;
  await h.run("refreshFor('packages')");
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 1, "refreshFor routes to the package page");
});

test("a package read that lands after the view left paints nothing", async () => {
  const h = harness();
  h.elements.set("#packages-access", { innerHTML: "" });
  const session = deferred();
  h.override = (_, route) => route === "/settings/session" ? session.promise : undefined;
  h.run("S.view='packages'");
  const work = h.run("refreshPackages()");
  h.run("S.view='overview'");
  session.resolve({ authenticated: true });
  await work;
  assert.deepEqual(h.calls.map(c => c.route), ["/settings/session"], "leaving the page stops the catalog reads");
  assert.equal(h.elements.get("#packages-access").innerHTML, "");
});

test("a failed package read offers a reload instead of a silently empty page", async () => {
  const h = harness();
  h.elements.set("#packages-access", { innerHTML: "" });
  h.elements.set("#packages-error", { innerHTML: "" });
  h.run("S.view='packages'");
  h.override = (_, route) => { if (route === "/apps") throw new Error("网络中断"); };
  await h.run("refreshPackages()");
  const banner = h.elements.get("#packages-error").innerHTML;
  assert.match(banner, /网络中断/);
  assert.match(banner, /data-act="refresh-view"/);
});

/* ---------- 更新链路卡 ---------- */
test("the chain card reads once and judges each link on its own", async () => {
  const h = harness();
  h.authenticated = true;
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]; S.search=''");
  await h.run("refreshPackages()");
  assert.equal(h.calls.filter(c => c.route === "/update/chain").length, 1, "one read covers all three links");
  const painted = chain.innerHTML;
  for (const part of ["上游发布源", "内网缓存", "终端分布", "SHA256SUMS 已随发布签名", "缓存的 SHA256SUMS 签名缺失", "1 台待升级", 'data-status="ok"', 'data-status="warn"']) {
    assert.ok(painted.includes(part), part);
  }
  // A signed upstream above an unsigned cache is two facts, not one status: the card keeps a
  // badge and a detail line per link so the operator can tell which one to fix.
  assert.equal((painted.match(/class="badge/g) || []).length, 3, "one status per link");
  assert.ok(painted.includes("已签名") && painted.includes("未签名"), "each link states its own manifest signature");
  assert.match(painted, /未核验/, "dev mode never claims a verification it did not run");
  assert.equal(h.run("TC.chain.loading"), false);
});

test("a chain read that fails stays on its own card and leaves the catalog usable", async () => {
  const h = harness();
  h.authenticated = true;
  h.override = (_, route) => {
    if (route === "/apps" || route.startsWith("/boms")) return [];
    if (route === "/update/chain") throw new Error("服务重启中");
    return undefined;
  };
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]; S.search=''");
  await h.run("refreshPackages()");
  assert.match(chain.innerHTML, /服务重启中/);
  assert.match(chain.innerHTML, /data-act="refresh-view"/, "the failed card offers its own retry");
  assert.equal(h.elements.get("#packages-error").innerHTML, "", "a broken chain read is not a broken catalog");
  assert.equal(h.run("TC.chain.data"), null, "a failed read keeps no half report");
  assert.equal(h.run("TC.chain.loading"), false);
});

test("a chain read that answers nothing says so instead of painting healthy links", async () => {
  const h = harness();
  h.authenticated = true;
  h.chain = null;
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]");
  await h.run("refreshPackages()");
  assert.match(chain.innerHTML, /服务端没有返回链路状态/);
  assert.doesNotMatch(chain.innerHTML, /data-status="ok"/, "an empty report must not render a green link");
});

test("a chain read that lands after the page left keeps its paint to itself", async () => {
  const h = harness();
  h.authenticated = true;
  const read = deferred();
  let started;
  const gate = new Promise(r => { started = r; });
  h.override = async (_, route) => {
    if (route === "/apps" || route.startsWith("/boms")) return [];
    if (route === "/update/chain") { started(); return read.promise; }
    return undefined;
  };
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]");
  const work = h.run("refreshPackages()");
  await gate;
  h.run("S.view='overview'");
  read.resolve(chainReport());
  await work;
  assert.doesNotMatch(chain.innerHTML, /上游发布源/, "a report nobody is looking at must not land on a stale card");
  assert.match(chain.innerHTML, /正在读取更新链路/, "the card keeps its last paint instead of being swapped behind the view change");
  assert.equal(h.run("TC.chain.loading"), false, "a finished read must not leave the card spinning for the next visit");
});

test("the chain card re-reads the feed without touching anything else", async () => {
  const h = harness();
  h.authenticated = true;
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]");
  await h.run("refreshPackages()");
  h.calls.length = 0;
  await h.run("ACT['tc-chain-check']()");
  // One feed read plus one chain read: applying the release, which would restart the
  // server and can disturb a live stream, stays on the settings update card.
  assert.deepEqual(h.calls.map(c => c.method + " " + c.route), ["POST /update/check", "GET /update/chain"]);
  assert.doesNotMatch(h.calls.map(c => c.route).join(" "), /update\/apply/, "the card never applies a server update");
  assert.match(chain.innerHTML, /上游发布源/);
  h.calls.length = 0;
  h.run("TC.admin=false");
  await h.run("ACT['tc-chain-check']()");
  assert.deepEqual(h.calls, [], "a read-only visitor cannot drive the feed read");
});

test("the chain repaints from its last read when the locale changes", async () => {
  const h = harness();
  h.authenticated = true;
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  for (const id of ["#packages-access", "#packages-error"]) h.elements.set(id, { innerHTML: "" });
  const chain = { innerHTML: "" };
  h.elements.set("#packages-chain-body", chain);
  h.elements.set("#packages-page", { querySelector: () => null });
  h.run("S.view='packages'; TC.admin=true; S.apps=[]; S.boms=[]; S.search=''");
  await h.run("refreshPackages()");
  assert.match(chain.innerHTML, /上游发布源/);
  h.context.document.createElement = () => ({ innerHTML: "", querySelector: () => null });
  for (const [locale, upstream, cache, warn] of [["en", "Upstream feed", "Local cache", "Needs attention"], ["zh-TW", "上游發布源", "內網快取", "需留意"]]) {
    h.calls.length = 0;
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    h.run("packagesLanguageChanged()");
    assert.match(chain.innerHTML, new RegExp(upstream));
    assert.match(chain.innerHTML, new RegExp(cache));
    assert.match(chain.innerHTML, new RegExp(warn), "the warn link keeps its own word in every locale");
    assert.deepEqual(h.calls, [], "a locale change must not replay the chain read");
  }
});

test("the package page repaints its chrome per locale without replaying catalog reads", () => {
  const h = harness();
  h.elements.set("#packages-access", { innerHTML: "" });
  h.elements.set("#packages-error", { innerHTML: "" });
  const parts = new Map();
  const part = key => { const node = { innerHTML: "old " + key, replaceWith(next) { assert.ok(next.innerHTML, key + " replacement must not be empty"); node.innerHTML = next.innerHTML; } }; parts.set(key, node); return node; };
  for (const key of [".page-head", "details.settings-advanced summary", "head:cat-apps", "head:cat-boms"]) part(key);
  const root = { querySelector: selector => parts.get(selector) || null };
  h.elements.set("#packages-page", root);
  for (const cid of ["cat-apps", "cat-boms"]) h.elements.set("#" + cid, { innerHTML: "", parentElement: { querySelector: () => parts.get("head:" + cid) } });
  const appsHost = h.elements.get("#cat-apps"), bomsHost = h.elements.get("#cat-boms");
  let fresh = "";
  h.context.document.createElement = () => ({
    set innerHTML(html) { fresh = html; },
    get innerHTML() { return fresh; },
    querySelector(selector) {
      const slice = re => { const m = fresh.match(re); return m ? { innerHTML: m[1] } : null; };
      if (selector === ".page-head") return slice(/<div class="page-head">([\s\S]*?)<div id="packages-error"/);
      if (selector === "details.settings-advanced summary") return slice(/<summary>([\s\S]*?)<\/summary>/);
      const host = selector.match(/^#([\w-]+)$/);
      if (host) return { parentElement: { querySelector: () => slice(new RegExp(`<div class="sec-head">([\\s\\S]*?)<\\/div>\\s*<div id="${host[1]}"`)) } };
      return null;
    }
  });
  h.run("S.view='packages'; TC.admin=false; S.apps=[]; S.boms=[]; S.search=''");
  const state = h.run("JSON.stringify([S,TC])");
  // Translated chrome is HTML-escaped on the way out, so match the escaped form.
  const rx = text => new RegExp(text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/&/g, "&amp;"));
  for (const [locale, title, advanced, apps, boms, appEmpty, bomEmpty, note] of [
    ["en", "Packages & sources", "deployment templates", "Component library", "Desired-state BOMs", "The library is empty", "No BOMs yet", "read-only"],
    ["zh-TW", "軟體套件與來源", "部署範本", "組件庫", "BOM 期望態", "組件庫為空", "暫無 BOM", "唯讀瀏覽"],
    ["zh-CN", "软件包与源", "部署模板", "组件库", "BOM 期望态", "组件库为空", "暂无 BOM", "只读浏览"]
  ]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    h.calls.length = 0;
    h.run("packagesLanguageChanged()");
    assert.match(parts.get(".page-head").innerHTML, rx(title));
    assert.match(parts.get("details.settings-advanced summary").innerHTML, rx(advanced), "the collapsed advanced block repaints too");
    assert.match(parts.get("head:cat-apps").innerHTML, rx(apps));
    assert.match(parts.get("head:cat-boms").innerHTML, rx(boms));
    assert.match(h.elements.get("#packages-access").innerHTML, rx(note));
    assert.match(appsHost.innerHTML, rx(appEmpty), "cached applications repaint from state");
    assert.match(h.elements.get("#cat-boms").innerHTML, rx(bomEmpty));
    assert.doesNotMatch(appsHost.innerHTML, /data-act="app-create"/, "a read-only locale repaint must not add write controls");
    assert.equal(h.elements.get("#cat-apps"), appsHost, "the cached application host keeps its identity");
    assert.equal(h.elements.get("#cat-boms"), bomsHost, "the cached BOM host keeps its identity");
    assert.equal(h.run("JSON.stringify([S,TC])"), state);
    assert.deepEqual(h.calls, [], "a locale change must not replay the catalog reads");
  }
  h.elements.delete("#packages-page");
  h.context.document.createElement = () => assert.fail("a missing page must be a no-op");
  assert.doesNotThrow(() => h.run("packagesLanguageChanged()"));
});

test("the retired catalog route and the devices chip both land on the package sub-page", () => {
  const h = harness();
  h.override = (_, route) => route === "/settings/session" ? { authenticated: false } : route === "/apps" || route.startsWith("/boms") ? [] : undefined;
  const view = { innerHTML: "", dataset: {}, classList: { add() {}, remove() {} } };
  h.elements.set("#view", view);
  h.run("S.view='overview'; ACT['tc-packages']()");
  assert.equal(h.run("S.view"), "packages");
  assert.equal(view.dataset.view, "packages");
  assert.match(view.innerHTML, /id="packages-page"/);
  h.run("setView('catalog')");
  assert.equal(h.run("S.view"), "packages", "the retired catalog route must not fall through to the overview");
});

test("the source modal renders every write control only for an admin session", async () => {
  const h = harness();
  const body = { innerHTML: "", scrollTop: 0 }, foot = { innerHTML: "" };
  h.elements.set(".modal-body", body);
  h.elements.set(".modal-foot", foot);
  const sources = [{ id: "s1", name: "Debian 官方", url: "https://deb.debian.org/debian/", components: "main", distros: ["bookworm"], key_url: "" }];
  h.override = (_, route) => route === "/apt-sources" ? sources : undefined;
  h.run("TC.admin=false");
  await h.run("openAptSources()");
  assert.match(body.innerHTML, /Debian 官方/);
  assert.doesNotMatch(body.innerHTML, /data-act="apt-src-del"/, "a visitor must not see a delete control");
  assert.doesNotMatch(body.innerHTML, /id="apt-src-url"/, "the add form is not rendered at all");
  assert.doesNotMatch(foot.innerHTML, /data-act="apt-src-add"/);
  h.run("TC.admin=true");
  await h.run("openAptSources()");
  assert.match(body.innerHTML, /data-act="apt-src-del"/);
  assert.match(body.innerHTML, /id="apt-src-url"/);
  assert.match(foot.innerHTML, /data-act="apt-src-add"/);
  assert.ok(body.innerHTML.includes(h.run("appH('m543')")));
  assert.deepEqual(h.calls.map(c => c.method + " " + c.route), ["GET /apt-sources", "GET /apt-sources"]);
  h.calls.length = 0;
  h.run("TC.admin=false");
  assert.equal(await h.run("ACT['apt-src-add']()"), undefined, "a handler cannot be driven past a locked session");
  assert.equal(await h.run("ACT['apt-src-del']({id:'s1'})"), undefined);
  assert.deepEqual(h.calls, []);
});

test("adding a component borrows the source codenames and registers the apt version", async () => {
  const h = harness();
  const body = { innerHTML: "", scrollTop: 0 };
  h.elements.set(".modal-body", body);
  h.elements.set(".modal-foot", { innerHTML: "" });
  const modal = h.elements.get("#modal-root");
  const fields = { "ap-id": "qbzd", "ap-name": "QBZD", "ap-pkg": "shairport-sync", "ap-cat": "renderer", "ap-origin": "distro", "ap-channel": "stable", "ap-up": "", "ap-lic": "", "ap-role": "", "ap-archs": "", "ap-notes": "" };
  for (const [id, value] of Object.entries(fields)) h.elements.set("#" + id, { value, innerHTML: "" });
  h.context.document.getElementById = id => h.elements.get("#" + id) || null;
  h.override = (method, route) => {
    if (route === "/apt-sources") return [{ id: "s1", name: "Raspberry Pi OS", url: "http://archive.raspberrypi.org/debian/", components: "main", distros: ["Bookworm", "trixie"], key_url: "" }];
    if (route.startsWith("/apps/qbzd")) return { app_id: "qbzd", name: "QBZD", origin: "distro" };
    if (method === "GET" && (route === "/apps" || route.startsWith("/boms"))) return [];
    if (method === "POST") return { app_id: "qbzd" };
  };
  h.run("TC.admin=true; S.aptSources=undefined; S.apps=[]; S.boms=[]");
  h.run("openCreateApp()");
  assert.match(modal.innerHTML, /APT 包名/, "the form carries the optional apt package field");
  assert.match(modal.innerHTML, /id="ap-src-note"/, "the form shows which codenames the new version takes");
  assert.match(h.run("aptDistroNote()"), /Debian 官方代号/, "an unread source list falls back to the Debian codenames");
  await h.run("preloadAptSources()");
  assert.equal(h.run("S.aptSources.length"), 1);
  assert.match(h.run("aptDistroNote()"), /bookworm · trixie/, "codenames come from the configured sources");
  h.calls.length = 0;
  await h.run("ACT['app-create-submit']()");
  const posts = h.calls.filter(c => c.method === "POST");
  assert.deepEqual(posts.map(c => c.route), ["/apps", "/apps/qbzd/versions"]);
  assert.deepEqual(JSON.parse(JSON.stringify(posts[1].body)), {
    version: "apt", arch: "all", format: "apt", apt_package: "shairport-sync",
    distro_support: ["bookworm", "trixie"], signed: true
  });
  assert.ok(h.actions.some(a => String(a[0]).includes("shairport-sync") && a[1] === "ok"), "the registration is confirmed to the operator");
});

test("the component modal trades its write controls for badges in a read-only session", () => {
  const h = harness();
  h.elements.set(".modal-body", { innerHTML: "", scrollTop: 0 });
  h.elements.set(".modal", {});
  h.run("TC.admin=false; APPV.id='qbzd'; APPV.app={app_id:'qbzd',name:'QBZD',category:'renderer',origin:'distro'}; APPV.versions=[{version:'apt',arch:'all',format:'apt',signed:true,lifecycle:'available',sha256:'abcd1234ef56',size:1024}]");
  const guest = h.run("appModalBody()");
  for (const act of ["ver-lc", "ver-ban", "ver-del", "app-origin", "app-upload", "app-import-local"]) {
    assert.doesNotMatch(guest, new RegExp(act), act + " must not be offered to a visitor");
  }
  assert.match(guest, /class="badge/, "the lifecycle and origin still read as badges");
  h.run("TC.admin=true");
  const admin = h.run("appModalBody()");
  for (const act of ['data-change="ver-lc"', 'data-act="ver-ban"', 'data-act="ver-del"', 'data-change="app-origin"']) {
    assert.ok(admin.includes(act), act + " must be editable by an admin");
  }
  assert.match(admin, new RegExp(h.run("appH('m399')")), "the action column is only headed when it exists");
});

test("deleting a version confirms first and only then calls the admin route", async () => {
  const h = harness();
  h.elements.set(".modal-body", { innerHTML: "", scrollTop: 0 });
  h.elements.set(".modal", {});
  h.override = (method, route) => {
    if (method === "DELETE") return { deleted: true };
    if (route === "/apps" || route.startsWith("/boms")) return [];
  };
  const seed = "APPV.id='qbzd'; APPV.app={app_id:'qbzd'}; APPV.versions=[{version:'apt',arch:'all'},{version:'2.0',arch:'arm64'}]";
  h.run("TC.admin=false; " + seed);
  h.calls.length = 0;
  await h.run("ACT['ver-del']({id:'qbzd',ver:'apt',arch:'all'})");
  assert.deepEqual(h.calls, [], "a visitor cannot delete even by driving the handler directly");
  h.run("TC.admin=true; " + seed);
  h.run("window.dialogs = []; confirmDlg=async opts => { window.dialogs.push(opts); return false; };");
  await h.run("ACT['ver-del']({id:'qbzd',ver:'apt',arch:'all'})");
  assert.deepEqual(h.calls, [], "a cancelled confirmation sends nothing");
  assert.equal(h.run("window.dialogs.length"), 1);
  assert.match(h.run("window.dialogs[0].title"), /apt/, "the confirmation names the version it removes");
  h.run("confirmDlg=async()=>true");
  await h.run("ACT['ver-del']({id:'qbzd',ver:'apt',arch:'all'})");
  assert.deepEqual(h.calls.filter(c => c.method === "DELETE").map(c => c.route), ["/apps/qbzd/versions/apt/all"]);
  assert.equal(h.run("JSON.stringify(APPV.versions.map(v => v.version))"), '["2.0"]', "the table drops the removed row without a reload");
  assert.ok(h.actions.some(a => a[1] === "ok" && /apt/.test(String(a[0]))));
});

test("BOM rows and history entries delete only after an administrator confirmation", async () => {
  const h = harness();
  h.elements.set(".modal-body", { innerHTML: "", scrollTop: 0 });
  h.elements.set(".modal", {});
  h.elements.set("#cat-boms", { innerHTML: "" });
  h.override = (method, route) => {
    if (method === "DELETE") return { deleted: true };
    if (route === "/apps" || route === "/boms" || route === "/boms?status=published") return [];
    if (route === "/settings/session") return { authenticated: true };
  };
  const one = [{ bom_id: "living", version: 3, status: "published", apps: [{ app_id: "mpd" }], updated_at: 1 }];
  const hist = [{ bom_id: "living", version: 3, status: "published", apps: [] }, { bom_id: "living", version: 2, status: "draft", apps: [] }];
  h.run(`S.search=''; S.boms=${JSON.stringify(one)}; BOMH.id='living'; BOMH.versions=${JSON.stringify(hist)}`);
  h.run("TC.admin=false; paintBoms()");
  assert.doesNotMatch(h.elements.get("#cat-boms").innerHTML, /bom-delete/, "a visitor is not offered a delete");
  h.run("TC.admin=true; paintBoms()");
  assert.match(h.elements.get("#cat-boms").innerHTML, /data-act="bom-delete" data-id="living"/);
  const history = h.run("bomHistoryHtml()");
  for (const ver of [3, 2]) assert.ok(history.includes(`data-act="bom-ver-delete" data-id="living" data-ver="${ver}"`), "v" + ver);

  h.run("TC.admin=false");
  h.calls.length = 0;
  await h.run("ACT['bom-delete']({id:'living'})");
  await h.run("ACT['bom-ver-delete']({id:'living',ver:'2'})");
  assert.deepEqual(h.calls, [], "a visitor cannot delete even by driving the handlers directly");

  h.run("TC.admin=true; window.dialogs=[]; confirmDlg=async o => { window.dialogs.push(o); return false; }");
  await h.run("ACT['bom-delete']({id:'living'})");
  assert.deepEqual(h.calls, [], "a cancelled confirmation sends nothing");
  assert.equal(h.run("window.dialogs.length"), 1);
  assert.equal(h.run("window.dialogs[0].danger"), true, "removing a template reads as destructive");
  assert.match(h.run("window.dialogs[0].message"), /living/, "the confirmation names the template it removes");
  h.run("confirmDlg=async()=>true");
  await h.run("ACT['bom-delete']({id:'living'})");
  assert.deepEqual(h.calls.filter(c => c.method === "DELETE").map(c => c.route), ["/boms/living"]);
  assert.ok(h.actions.some(a => a[1] === "ok" && /living/.test(String(a[0]))), "the operator is told the template is gone");

  h.calls.length = 0;
  await h.run("ACT['bom-ver-delete']({id:'living',ver:'2'})");
  assert.deepEqual(h.calls.filter(c => c.method === "DELETE").map(c => c.route), ["/boms/living/versions/2"]);
  assert.equal(h.run("JSON.stringify(BOMH.versions.map(v => v.version))"), "[3]", "the history drops the row without a reload");
  assert.match(h.elements.get(".modal-body").innerHTML, /data-ver="3"/);
  assert.doesNotMatch(h.elements.get(".modal-body").innerHTML, /data-ver="2"/, "the removed version is gone from the open modal");
});

test("the package shell grows its write controls once the session turns out to be admin", async () => {
  const h = harness();
  const view = { innerHTML: "", dataset: { view: "packages" } };
  h.elements.set("#view", view);
  h.elements.set("#packages-access", { innerHTML: "" });
  h.elements.set("#packages-error", { innerHTML: "" });
  h.override = (_, route) => route === "/apps" || route.startsWith("/boms") ? [] : route === "/settings/session" ? { authenticated: h.auth } : undefined;
  h.auth = false;
  h.run("S.view='packages'; TC.admin=false");
  await h.run("refreshPackages()");
  assert.match(h.elements.get("#packages-access").innerHTML, /data-act="tc-login"/);
  assert.doesNotMatch(view.innerHTML, /data-act="app-create"/);
  h.auth = true;
  h.calls.length = 0;
  view.innerHTML = h.run("shellPackages()");
  h.run("S.view='packages'; TC.admin=false");
  await h.run("refreshPackages()");
  assert.match(view.innerHTML, /data-act="app-create"/, "the shell renders before the session read and must grow afterwards");
  assert.match(view.innerHTML, /data-act="bom-new"/);
  assert.equal(h.elements.get("#packages-access").innerHTML, "");
  // An admin read carries one extra hop: the chain card fills before the catalog so the
  // link state survives even when the library request fails.
  assert.deepEqual(h.calls.map(c => c.route), ["/settings/session", "/update/chain", "/apps", "/boms", "/boms?status=published"]);
  view.dataset.view = "devices";
  h.auth = false;
  const painted = view.innerHTML;
  await h.run("refreshPackages()");
  assert.equal(view.innerHTML, painted, "a stale admin flip must not overwrite another view");
});

test("audio devices live on the devices page, with no standalone terminal nav or old deployment selectors", () => {
  const h = harness();
  assert.equal(h.run("NAV.some(x => x.id === 'nodes')"), false);
  assert.equal(h.run("NAV.some(x => x.id === 'deliver')"), false);
  const shell = h.run("shellNodes()");
  assert.doesNotMatch(shell, /<h1>音频设备<\/h1>|管理播放终端与每台设备/);
  assert.match(shell, /data-act="tc-advanced"/);
  assert.match(shell, /音频设备工作区/);
  assert.doesNotMatch(shell, /dl-bom|dl-nodes|nd-stats/);
  assert.equal(h.run("'jobSel' in S || 'aptCmds' in S"), false);
});

test("local server node is visible but excluded from selection, seats and remote management", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端本机音频", status: "online", arch: "amd64", playing: false, authorized: true, local: true };
  const remote = h.node("a", "online");
  h.nodes = [local, remote];
  h.devices.local = [
    { hw: "hw:0,0", name: "扬声器 (Synaptics HD Audio)", reported_name: "扬声器 (Synaptics HD Audio)", enabled: true, present: true, online: true, dsd_mode: "pcm", local: true },
    { hw: "hw:1,0", name: "", reported_name: "USB DAC", enabled: false, present: false, online: true, dsd_mode: "pcm", local: true },
  ];
  h.run("S.sel.add('local'); TC.admin=true; TC.loading=false");
  await h.run("refreshTerminalCenter()");
  assert.equal(h.run("S.sel.has('local')"), false);
  assert.ok(!h.calls.some(c => c.route === "/nodes/local/apps" || c.route === "/nodes/local/commands" || c.route === "/nodes/local/local/api/status"));
  assert.ok(h.calls.some(c => c.route === "/nodes/local/devices"));
  h.run("CHG['node-sel-all']({checked:true})");
  assert.equal(h.run("S.sel.has('local')"), false);
  assert.equal(h.run("S.sel.has('a')"), true);
  assert.doesNotMatch(h.elements.get("#tc-seats").textContent, /2 \/ 3/);
  h.run("TC.expanded.add('local'); TC.admin=true; paintNodeTable()");
  const html = h.elements.get("#nd-table").innerHTML;
  assert.match(html, /服务端本机播放/);
  assert.match(html, /tc-dev-key">hw:0,0<\/td>/);
  assert.ok(html.includes("扬声器 (Synaptics HD Audio)"));
  assert.doesNotMatch(html, /local::default/);
  assert.doesNotMatch(html, /data-change="node-sel" data-id="local"/);
  assert.doesNotMatch(html, /data-act="tc-install" data-id="local"/);
  assert.doesNotMatch(html, /data-act="node-delete" data-id="local"/);
  // Enumeration gives the server's own outputs the same controls a terminal's DACs have,
  // minus the DSD route: the local sink only ever decodes DSD to PCM.
  assert.equal((html.match(/data-change="tc-dev-act" data-id="local"/g) || []).length, 2);
  assert.equal((html.match(/data-act="tc-dev-rename" data-id="local"/g) || []).length, 2);
  assert.doesNotMatch(html, /tc-dev-dsd" data-change="tc-dev-dsd" data-id="local"/);
});

test("local server node drawer only reads devices and playback without remote controls", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端本机音频", status: "online", arch: "amd64", authorized: true, local: true };
  h.nodes = [local];
  h.devices.local = [{ hw: "hw:0,0", name: "扬声器 (Synaptics HD Audio)", reported_name: "扬声器 (Synaptics HD Audio)", enabled: true, present: true, online: true, dsd_mode: "pcm", local: true }];
  h.run("TC.admin=true");
  await h.run("openNodeDrawer('local')");
  assert.ok(h.calls.some(c => c.route === "/nodes/local/devices"));
  assert.ok(h.calls.some(c => c.route === "/nodes/local/play?device_key=local%3A%3Ahw%3A0%2C0"));
  assert.ok(!h.calls.some(c => c.route === "/nodes/local/apps" || c.route === "/nodes/local/local/api/status"));
  assert.equal(h.drawer.foot, "");
  assert.match(h.drawer.body, /服务端本机播放/);
  assert.match(h.drawer.body, /tc-dev-key">hw:0,0<\/td>/);
  assert.match(h.drawer.body, /data-change="tc-dev-act" data-id="local"/);
  assert.doesNotMatch(h.drawer.body, /tc-dev-dsd" data-change="tc-dev-dsd" data-id="local"/);
  assert.doesNotMatch(h.drawer.body, /local::default/);
  assert.doesNotMatch(h.drawer.body, /data-act="tc-detail-tab"|data-act="tc-install"|data-act="node-auth"|data-act="node-reboot"|data-act="node-shutdown"|data-act="node-suspend"/);
});

// The host has no agent to ask, so its 系统信息 card is one more admin read the drawer
// makes. Two contracts matter here: the card shows what the machine actually said, and it
// stays silent about what it did not. A zero load, uptime or temperature is "未检测到",
// never "0.00" — an unknown rendered as an idle machine is how a console lies.
test("the host drawer reads the admin system endpoint and renders what it can say", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端本机音频", status: "online", arch: "amd64", authorized: true, local: true, cpu: 8.5, mem_mb: 8000, temp_c: 55.123, agent_cpu: 1.2, agent_mem_mb: 24 };
  h.nodes = [local];
  h.devices.local = [{ hw: "hw:0,0", name: "扬声器 (Synaptics HD Audio)", reported_name: "扬声器 (Synaptics HD Audio)", enabled: true, present: true, online: true, dsd_mode: "pcm", local: true }];
  h.system.local = {
    node_id: "local", source: "live", collected_at: 1766000000, hostname: "zephyr-hifi", arch: "amd64",
    distro: "Debian GNU/Linux 12 (bookworm)", distro_id: "debian", kernel: "6.1.0-32-amd64", cores: 4,
    cpu_percent: 8.5, mem_total_mb: 16000, mem_used_mb: 8000, mem_percent: 50, load: [0.52, 0.47, 0.41],
    uptime_sec: 86400, temp_c: 55.123, process: { cpu_percent: 1.2, mem_mb: 24 },
    disks: [{ path: "/var/lib/hifihub-server", kind: "data", total_bytes: 107374182400, used_bytes: 53687091200, free_bytes: 53687091200, percent: 50 }],
    server_version: "1.09", agent_version: "1.09"
  };
  h.run("TC.admin=true");
  await h.run("openNodeDrawer('local')");
  assert.ok(h.calls.some(c => c.route === "/nodes/local/system"), "the card is worth one admin read per drawer");
  assert.match(h.drawer.body, /系统信息/);
  assert.match(h.drawer.body, /zephyr-hifi/);
  assert.match(h.drawer.body, /6\.1\.0-32-amd64/);
  assert.match(h.drawer.body, /Debian GNU\/Linux 12/);
  assert.match(h.drawer.body, /0\.52 · 0\.47 · 0\.41/);
  assert.match(h.drawer.body, /1 天 00:00:00/);
  assert.match(h.drawer.body, /实时读取/);
  assert.match(h.drawer.body, /\/var\/lib\/hifihub-server/);
  // The server process's own share is captioned as the server, not as an agent the host
  // does not run.
  assert.match(h.drawer.body, /服务端进程/);
  assert.doesNotMatch(h.drawer.body, /agent 自身/);

  // A platform without /proc says nothing about load, uptime or temperature; the card
  // must show 未检测到 and skip the volume table rather than print zeros.
  h.system.local = { node_id: "local", source: "live", collected_at: 1766000000, cores: 0, load: [0, 0, 0], uptime_sec: 0, temp_c: 0, mem_total_mb: 0, mem_used_mb: 0, mem_percent: 0, disks: [] };
  await h.run("openNodeDrawer('local')");
  assert.match(h.drawer.body, /未检测到/);
  assert.doesNotMatch(h.drawer.body, /0\.00 · 0\.00 · 0\.00/);
  assert.doesNotMatch(h.drawer.body, /存储卷/);

  // A visitor never asks: the endpoint is administrator-only, so the request would only
  // fail, and the card is simply absent.
  const guest = harness();
  guest.nodes = [local];
  await guest.run("openNodeDrawer('local')");
  assert.ok(!guest.calls.some(c => c.route === "/nodes/local/system"), "a visitor does not probe an admin endpoint");
  // The card's own rows, not the word 系统信息: the host note mentions the card by name and
  // is shown to everyone.
  assert.doesNotMatch(guest.drawer.body, /实时读取|最近心跳|未检测到/);
});

// The host maintenance block reports a stored check and offers the command, nothing more.
// Two failure modes are worth pinning: rendering "0 可升级" before anyone has run os-check
// (an unasked question shown as an answered one), and turning the suggestion into a button
// the server would execute against its own running system.
test("the host drawer offers the stored package check and the copyable upgrade command", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端本机音频", status: "online", arch: "amd64", authorized: true, local: true };
  h.nodes = [local];
  h.system.local = {
    node_id: "local", source: "live", collected_at: 1766000000, hostname: "zephyr-hifi", cores: 4,
    packages: { checked_at: 1765990000, upgradable: 3, reboot_required: true, upgrade_command: "sudo apt-get update && sudo apt full-upgrade" }
  };
  h.run("TC.admin=true");
  await h.run("openNodeDrawer('local')");
  assert.match(h.drawer.body, /维护/);
  assert.match(h.drawer.body, /可升级软件包/);
  assert.match(h.drawer.body, /需要重启/);
  assert.match(h.drawer.body, /sudo apt-get update &amp;&amp; sudo apt full-upgrade/);
  // The verbs that exist for the host: two read-only drawers, no agent log and no
  // server-run upgrade.
  assert.match(h.drawer.body, /data-act="node-os" data-id="local"/);
  assert.match(h.drawer.body, /data-act="node-net" data-id="local"/);
  assert.doesNotMatch(h.drawer.body, /data-act="node-logs"/);
  assert.doesNotMatch(h.drawer.body, /data-act="os-upgrade"/);
  assert.match(h.drawer.body, /不代执行系统变更/);

  // Copy hands over exactly what the payload carried, so the console cannot suggest a
  // command the server never named.
  h.run(`copyText = async t => { window.copied = t; return true; }; toast = () => {};`);
  await h.run("ACT['tc-copy-apt']({id:'local'})");
  assert.equal(h.run("window.copied"), "sudo apt-get update && sudo apt full-upgrade");

  // No check yet: the block says so instead of showing a count the machine never gave.
  h.system.local = { node_id: "local", source: "live", collected_at: 1766000000, cores: 4 };
  await h.run("openNodeDrawer('local')");
  assert.match(h.drawer.body, /尚未检查/);
  assert.doesNotMatch(h.drawer.body, /sudo apt/);
  assert.doesNotMatch(h.drawer.body, /data-act="tc-copy-apt"/);

  // A guest sees neither the counts nor the command.
  const guest = harness();
  guest.nodes = [local];
  guest.system.local = h.system.local;
  await guest.run("openNodeDrawer('local')");
  assert.doesNotMatch(guest.drawer.body, /维护|可升级软件包/);
});

// The shared package drawer must not offer a verb the server refuses on its own machine.
// Selecting packages is meaningless there, so the host loses both the checkboxes and the
// upgrade button, and gains the command line to copy.
test("the host package drawer hands over the command instead of an upgrade verb", () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端主机", status: "online", arch: "amd64", authorized: true, local: true };
  h.run(`S.nodes=[${JSON.stringify(local)},${JSON.stringify(h.node("a", "online"))}];
    S.nodeSystem={local:{packages:{checked_at:1765990000, upgradable:2, reboot_required:false, upgrade_command:"sudo apt-get update && sudo apt full-upgrade"}}};
    OSC.id="local"; OSC.state={last_check:1765990000, packages:[{name:"curl",current:"7.88.1-1",candidate:"7.88.1-2"}]}; OSC.sel=new Set(); OSC.busy=false;`);
  const foot = h.run("osFoot()");
  assert.match(foot, /data-act="tc-copy-apt" data-id="local"/);
  assert.match(foot, /data-act="os-check"/);
  assert.doesNotMatch(foot, /data-act="os-upgrade"/);
  const body = h.run("osBody()");
  assert.match(body, /curl/);
  assert.doesNotMatch(body, /data-change="os-pkg/);

  // A terminal keeps the verb it has an agent for.
  h.run(`OSC.id="a"; OSC.sel=new Set(["curl"]);`);
  assert.match(h.run("osFoot()"), /data-act="os-upgrade"/);
  assert.match(h.run("osBody()"), /data-change="os-pkg-all"/);
});

// The verbs come from the live endpoint, never from the node kind: an offline machine, an
// agent that predates HOST_ACTION and a host whose logind policy refuses all answer an
// empty list, and each of them must get no button rather than one that fails on click.
test("power buttons follow the verbs a node advertises, for the host and terminals alike", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端主机", status: "online", arch: "amd64", authorized: true, local: true };
  h.nodes = [local, h.node("a", "online")];
  h.power.local = ["reboot", "suspend"];
  h.power.a = ["shutdown"];
  h.run(`TC.admin=true; S.nodes=[${JSON.stringify(local)},${JSON.stringify(h.node("a", "online"))}];`);
  await h.run("openNodeDrawer('local')");
  assert.match(h.drawer.body, /data-act="node-reboot" data-id="local"/);
  assert.match(h.drawer.body, /data-act="node-suspend" data-id="local"/);
  assert.doesNotMatch(h.drawer.body, /data-act="node-shutdown"/);
  await h.run("openNodeDrawer('a')");
  const maintenance = h.run("TC.detailTab='maintenance'; nodeDrawerBody(S.nodes.find(n => n.node_id === 'a'), [])");
  assert.match(maintenance, /data-act="node-shutdown" data-id="a"/);
  assert.doesNotMatch(maintenance, /data-act="node-reboot"|data-act="node-suspend"/);
  h.run("S.nodePower.a = []");
  assert.equal(h.run("tcPowerButtons(S.nodes.find(n => n.node_id === 'a'))"), "");
});

test("a power action confirms twice, posts to the node endpoint and forgets the verbs", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端主机", status: "online", arch: "amd64", authorized: true, local: true };
  h.nodes = [local]; h.power.local = ["reboot"]; h.authenticated = true;
  h.run(`S.nodes=[${JSON.stringify(local)}]; S.nodePower={local:["reboot"]}; window.dialogs=[]; confirmDlg=async o => { window.dialogs.push(o); return false; };`);
  await h.run("ACT['node-reboot']({id:'local'})");
  assert.equal(h.calls.some(c => c.method !== "GET"), false, "a cancelled power action must not write");
  const [dialog] = JSON.parse(h.run("JSON.stringify(window.dialogs)"));
  assert.match(dialog.message, /服务端主机/);

  h.run("confirmDlg=async()=>true; window.dialogs=[];");
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/nodes/local/power") { h.posted = body; return { ok: true }; }
    return undefined;
  };
  await h.run("ACT['node-reboot']({id:'local'})");
  assert.deepEqual(JSON.parse(JSON.stringify(h.posted)), { action: "reboot" });
  assert.equal(h.run("JSON.stringify(S.nodePower)"), "{}", "the machine is going away, so its verbs are dropped");
  assert.ok(h.actions.some(a => a[1] === "ok"));
});

// The home page is where a session lands, so it is the worst place for a reboot
// button: one stray scroll from the now-playing strip and the server is offline. The
// verbs still drive the node drawer and the terminal tables, where the machine being
// acted on is named on screen; the overview neither draws a power control nor asks
// for the capability list it would have filled it.
test("the home page carries no power entry", async () => {
  const h = harness();
  const local = { node_id: "local", alias: "服务端主机", status: "online", arch: "amd64", authorized: true, local: true };
  h.authenticated = true;
  h.nodes = [local]; h.power.local = ["reboot", "shutdown"];
  h.run(`S.nodes=[${JSON.stringify(local)}]; S.nodePower={local:['reboot','shutdown']}; S.view="overview";`);
  assert.doesNotMatch(h.run("shellOverview()"), /ov-power|node-reboot|node-shutdown|node-suspend/,
    "the overview shell must not hold a power card");
  await h.run("paintOverview()");
  assert.equal(h.calls.some(c => /\/power$/.test(c.route)), false, "painting the overview must not read power verbs");

  const src = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  const batch = src.slice(src.indexOf("async function refreshOverview"), src.indexOf("async function refreshListening"));
  assert.doesNotMatch(batch, /\/power/, "the overview refresh stopped fetching the host's power verbs");
  assert.match(batch, /osupdates/, "the system strip keeps its own read");
  assert.equal(/paintHostPowerCard/.test(src) || /paintHostPowerCard/.test(fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8")), false,
    "the renderer left with the card");
});

test("persisted commands survive a fresh UI context and do not need online terminals", async () => {
  for (let i = 0; i < 2; i++) {
    const h = harness(); h.nodes = [h.node("a")];
    h.commands.a = [{ id: "c1", node_id: "a", type: "apt-install", status: "done", result_status: "ok", created_at: 10, params: { packages: ["mpd"] } }];
    await h.run("refreshTerminalCenter()");
    assert.equal(h.run("terminalTaskRecords().length"), 1);
    assert.equal(h.run("terminalTaskRecords()[0].group"), "done");
    assert.ok(h.calls.some(c => c.route === "/nodes/a/commands"));
    assert.ok(h.calls.every(c => c.method === "GET"));
    assert.ok(!h.calls.some(c => c.route.endsWith("/local/api/status")));
  }
});

test("the advanced modal offers no rollout entry while history keeps rollout records", async () => {
  const h = harness(); h.authenticated = true;
  await h.run("openTerminalAdvanced()");
  const modal = h.elements.get("#modal-root").innerHTML;
  assert.ok(modal.includes('data-act="tc-packages"'), "the packages button stays reachable from advanced maintenance");
  assert.doesNotMatch(modal, /data-act="ro-|灰度发布|rollout/i, "no staged-rollout controls in the advanced modal");
  assert.ok(!h.calls.some(c => c.route === "/rollouts" || c.route.startsWith("/boms")), "the modal does not read tables it cannot act on");
  h.run("S.jobs = []; S.rollouts = [{id:'r', name:'灰度', status:'running', created_at:2, rings:[{nodes:['a'], jobs:['j']}]}]; TC.commands = [];");
  assert.ok(JSON.parse(h.run("JSON.stringify(terminalTaskRecords())")).some(r => r.kind === "rollout"), "past rollout batches stay in task history");
});

test("task normalization retains distinct backend types, unknown results and raw states", () => {  const h = harness();
  h.run(`S.jobs = [{id:'j', node_id:'a', bom_id:'audio', state:'waiting_idle', phases:[], created_at:1}];
    S.rollouts = [{id:'r', name:'灰度', status:'running', created_at:2, rings:[{nodes:['a'], jobs:['j']}]}];
    TC.commands = [{id:'c', node_id:'a', type:'agent-upgrade', status:'done', created_at:3}, {id:'p', node_id:'a', type:'apt-source', status:'pending', created_at:4}];`);
  const records = JSON.parse(h.run("JSON.stringify(terminalTaskRecords())"));
  assert.deepEqual(records.map(r => r.kind), ["command", "command", "rollout", "job"]);
  assert.equal(records[0].label, "待回报");
  assert.equal(records[1].group, "attention");
  assert.equal(records[1].label, "结果未知");
  assert.equal(records[3].group, "waiting");
  assert.equal(records[3].state, "waiting_idle");
  assert.doesNotMatch(records[3].title, /undefined/);
});

test("terminal, type, status and search task filters combine", () => {
  const h = harness();
  h.run(`S.nodes = [{node_id:'a',alias:'客厅'}, {node_id:'b',alias:'书房'}]; TC.commands = [
    {id:'a1',node_id:'a',type:'apt-install',status:'done',result_status:'err',created_at:1,params:{packages:['mpd']}},
    {id:'b1',node_id:'b',type:'apt-install',status:'done',result_status:'ok',created_at:2},
    {id:'a2',node_id:'a',type:'agent-upgrade',status:'pending',created_at:3}];
    TC.taskNode='a'; TC.taskType='apt'; TC.taskState='failed'; S.search='客厅';`);
  assert.equal(h.run("filteredTerminalTasks()[0].id"), "a1");
  h.run("S.search='no match'");
  assert.equal(h.run("filteredTerminalTasks().length"), 0);
});

test("selection remains explicit across filters and hidden selections are disclosed", () => {
  const h = harness();
  h.run(`S.nodes = [{node_id:'a', alias:'A', status:'online'}, {node_id:'b', alias:'B', status:'offline'}]; S.sel.add('b'); ACT['nd-filter']({f:'online'});`);
  assert.match(h.elements.get("#nd-bulk").innerHTML, /1 台不在当前筛选中/);
  h.run("CHG['node-sel-all']({checked:true})");
  assert.equal(h.run("S.sel.size"), 2);
  h.run("CHG['node-sel-all']({checked:false})");
  assert.equal(h.run("S.sel.has('b') && !S.sel.has('a')"), true);
});

test("the 全部 chip counts the terminals the working list actually shows", () => {
  const h = harness();
  h.run(`S.nodes = [{node_id:'a', alias:'A', status:'online'}, {node_id:'b', alias:'B', status:'online', playing:true}, {node_id:'c', alias:'C', status:'offline'}];`);
  assert.equal(h.run("listNodes().length"), 2);
  h.run("paintNodeChips()");
  const chips = h.elements.get("#nd-chips").innerHTML;
  for (const [filter, count] of [["all", 2], ["online", 2], ["offline", 1], ["playing", 1]]) {
    assert.match(chips, new RegExp('data-f="' + filter + '"[^>]*>[^<]*<span class="cnt">' + count + "</span>"));
  }
});

test("the local server node stays first regardless of rename or sort direction", () => {
  const h = harness();
  h.run(`TC.loading = false; S.nodes = [
    {node_id:'local', alias:'zz 服务端本机音频', status:'online', local:true},
    {node_id:'b', alias:'A 终端', status:'online'},
    {node_id:'a', alias:'M 终端', status:'online'},
    {node_id:'c', alias:'Z 终端', status:'online'}
  ];`);
  const order = () => h.run("listNodes().map(n => n.node_id).join(',')");
  assert.equal(order(), "local,b,a,c");
  h.run("ACT['nd-sort']({ key: 'alias' })");
  assert.equal(order(), "local,c,a,b", "descending order moves only the remote terminals");
  const html = h.elements.get("#nd-table").innerHTML;
  assert.ok(html.indexOf('data-act="node-open" data-id="local"') < html.indexOf('data-act="node-open" data-id="c"'), "the table paints the local node first");
  h.run("S.nodes.find(n => n.local).alias = 'a 服务端本机音频'");
  assert.equal(order(), "local,c,a,b", "renaming the local node keeps it pinned on top");
  h.run("ACT['nd-sort']({ key: 'alias' })");
  assert.equal(order(), "local,b,a,c", "ascending order leaves the local node on top");
  h.run("S.nodeSort = { key: 'node_id', dir: -1 }");
  assert.equal(order(), "local,c,b,a", "every sort key and direction treats the local node as fixed");
});

test("the 全部 view keeps the local server node even when it reports offline", () => {
  const h = harness();
  h.run(`S.nodes = [
    {node_id:'a', alias:'A', status:'online'},
    {node_id:'local', alias:'服务端本机音频', status:'offline', local:true},
    {node_id:'b', alias:'B', status:'offline'}
  ]; S.nodeFilter = 'all';`);
  assert.equal(h.run("listNodes().map(n => n.node_id).join(',')"), "local,a");
  h.run("paintNodeChips()");
  const chips = h.elements.get("#nd-chips").innerHTML;
  for (const [filter, count] of [["all", 2], ["online", 1], ["offline", 2], ["playing", 0]]) {
    assert.match(chips, new RegExp('data-f="' + filter + '"[^>]*>[^<]*<span class="cnt">' + count + "</span>"));
  }
  h.run("ACT['nd-filter']({ f: 'offline' })");
  assert.equal(h.run("listNodes().map(n => n.node_id).join(',')"), "local,b", "an explicit offline filter still lists the local node");
  h.run("ACT['nd-filter']({ f: 'online' })");
  assert.equal(h.run("listNodes().map(n => n.node_id).join(',')"), "a", "an online filter still applies the status rule to the local node");
});

test("refresh prunes removed selections without selecting newly discovered terminals", async () => {
  const h = harness(); h.nodes = [h.node("a"), h.node("b")];
  h.run("S.sel.add('a'); S.sel.add('deleted')");
  await h.run("refreshTerminalCenter()");
  assert.equal(h.run("S.sel.size"), 1);
  assert.equal(h.run("S.sel.has('a')"), true);
});

test("audio devices load even after a settings section change before refresh starts", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.run("SETTINGS={section:'folders'}; S.view='devices'");
  await h.run("refreshTerminalCenter()");
  assert.equal(h.run("S.nodes[0].node_id"), "a");
  assert.equal(h.run("TC.loading"), false);
  assert.match(h.elements.get("#nd-table").innerHTML, /终端 a/);
});

test("late center response survives a settings section change mid-flight", async () => {
  const h = harness(), pending = deferred();
  h.nodes = [h.node("a", "online")];
  h.run("SETTINGS={section:'authorization'}; S.view='devices'");
  h.override = (_, route) => route === "/nodes" ? pending.promise : undefined;
  const work = h.run("refreshTerminalCenter()");
  h.run("SETTINGS.section='folders'");
  pending.resolve(h.nodes); await work;
  assert.equal(h.run("S.nodes[0].node_id"), "a");
  assert.equal(h.run("TC.loading"), false);
  assert.match(h.elements.get("#nd-table").innerHTML, /终端 a/);
});

test("late center response cannot overwrite a different view or a new center instance", async () => {
  const h = harness(), pending = deferred();
  h.nodes = [h.node("a")];
  h.override = (_, route) => route === "/nodes" ? pending.promise : undefined;
  const work = h.run("refreshTerminalCenter()");
  h.run("cleanupTerminalCenter(); S.view='library'; S.nodes=[{node_id:'keep'}]");
  pending.resolve(h.nodes); await work;
  assert.equal(h.run("S.nodes[0].node_id"), "keep");
  assert.equal(h.run("TC.busy"), null);
});

test("partial command read failures retain prior records and surface staleness", async () => {
  const h = harness(); h.nodes = [h.node("a")];
  h.run("TC.commands=[{id:'old',node_id:'a',type:'netdiag',status:'pending',created_at:1}]");
  h.override = (_, route) => { if (route === "/nodes/a/commands") throw new Error("temporarily offline"); };
  await h.run("refreshTerminalCenter()");
  assert.equal(h.run("TC.commands[0].id"), "old");
  assert.match(h.elements.get("#tc-errors").innerHTML, /命令记录刷新失败/);
});

test("unavailable service status is unknown, never uninstalled or current enabled state", () => {
  const h = harness();
  h.run("TC.detailTab='services'; S.nodeSvc.a=null; S.nodeApps.a=[]");
  const html = h.run("nodeDrawerBody({node_id:'a',status:'offline'}, [])");
  assert.match(html, /安装状态未知/);
  assert.doesNotMatch(html, /当前未检测到已装音频服务/);
  const summary = h.run("tcServiceSummary({node_id:'a',status:'offline'})");
  assert.match(summary, /安装状态未知/);
});

test("services drawer shows only installed services and separates source and running state", () => {
  const h = harness();
  h.run(`TC.detailTab='services'; S.nodeSvc.a=[{name:'系统 MPD',installed:true,running:false,source:'system'},{name:'ZAT',installed:true,running:true,source:'server'},{name:'未安装项目',installed:false}];`);
  const html = h.run("nodeDrawerBody({node_id:'a',status:'online'}, [])");
  assert.match(html, /系统已有/); assert.match(html, /服务端下发/); assert.match(html, /未运行/);
  assert.doesNotMatch(html, /未安装项目/);
});

test("maintenance drawer no longer offers raw ALSA or DAC pickers", () => {
  const h = harness();
  h.run(`TC.detailTab='maintenance'; S.nodePlay.a={connected:true, devices:["hw:2,0"], device_info:[{hw:"hw:2,0", name:"Headphones"}], pref_device:"hw:2,0"}`);
  const html = h.run("nodeDrawerBody({node_id:'a',status:'online',dac_device:'hw:2,0'}, [])");
  assert.doesNotMatch(html, /node-play-dev|cfg-dac/);
  assert.match(html, /播放设备的激活与命名/);
});

test("terminal rows render playback devices as a headerless table with activate and naming", () => {
  const h = harness();
  h.run(`TC.admin=true; S.nodeDevs.a=[{hw:"hw:3,0",name:"客厅 DAC",reported_name:"AUDIO",enabled:true,present:true,online:true},{hw:"hw:2,0",name:"",reported_name:"Headphones",enabled:false,present:false,online:false}]`);
  const collapsed = h.run("nodeRow({node_id:'a',alias:'moode',status:'online'})");
  assert.doesNotMatch(collapsed, /tc-dev-row/);
  assert.match(collapsed, /data-act="tc-dev-expand" data-id="a" aria-expanded="false"/);
  h.run("TC.expanded.add('a')");
  const html = h.run("nodeRow({node_id:'a',alias:'moode',status:'online'})");
  assert.match(html, /tc-dev-row/);
  assert.match(html, /<table class="tbl tc-device-table"><tbody>/);
  assert.doesNotMatch(html, /<thead>/);
  assert.doesNotMatch(html, /data-act="tc-device-player"/);
  assert.equal((html.match(/<tr class="tc-device-row/g) || []).length, 2);
  assert.match(html, /客厅 DAC/);
  assert.match(html, /data-change="tc-dev-act" data-id="a" data-hw="hw:3,0" checked/);
  assert.match(html, /tc-dev-key">hw:3,0<\/td>/);
  assert.match(html, /tc-dev-key">hw:2,0<\/td>/);
  assert.match(html, /Headphones/);
  assert.match(html, /未上报/);
  assert.match(html, /data-act="tc-dev-rename" data-id="a" data-hw="hw:2,0"/);
  assert.match(html, /自定义名称/);
  assert.match(html, /data-act="node-delete" data-id="a"/);
  h.run("TC.devEdit={id:'a',hw:'hw:2,0',value:'x'}");
  const editing = h.run("nodeRow({node_id:'a',alias:'moode',status:'online'})");
  assert.match(editing, /tc-dev-input/);
  assert.match(editing, /data-id="a" data-hw="hw:2,0"/);
  assert.match(editing, /data-act="tc-dev-rename-save"/);
});

// The address the terminal was last heard from and the moment it was heard are two
// different facts, so the row has to show both.
test("terminal rows pair the live IP with its report time", () => {
  const h = harness();
  h.run("TC.admin=true");
  const moved = h.run(`nodeRow({node_id:'a',alias:'moode',status:'online',ip:'192.168.1.66',last_seen:Math.floor(Date.now()/1000)-12})`);
  assert.match(moved, /<div class="sub mono">192\.168\.1\.66<\/div>/);
  assert.match(moved, /最近心跳 · \d+秒/);
  const waiting = h.run("nodeRow({node_id:'a',alias:'moode',status:'offline',last_seen:0})");
  assert.match(waiting, /IP 未上报/);
  assert.match(waiting, /最近心跳 · 未上报/);
  const local = h.run("nodeRow({node_id:'local',alias:'本机',status:'online',local:true,last_seen:0})");
  assert.match(local, /<div class="sub mono">127\.0\.0\.1<\/div>/);
  assert.doesNotMatch(local, /最近心跳/);
});

test("device rename draft survives periodic table repaint with focus and caret", () => {
  const h = harness(), table = h.elements.get("#nd-table");
  h.run(`TC.admin=true; TC.loading=false; S.nodes=[{node_id:'a',alias:'moode',status:'online',authorized:true}];
    S.nodeDevs.a=[{hw:'hw:1,0',name:'旧名称',reported_name:'AUDIO',enabled:true,present:true,online:true}];
    TC.devEdit={id:'a',hw:'hw:1,0',value:''}; TC.expanded.add('a');`);
  const active = {
    classList: { contains: cls => cls === "tc-dev-input" },
    dataset: { id: "a", hw: "hw:1,0" }, value: "新名称", selectionStart: 2, selectionEnd: 2, selectionDirection: "none"
  };
  h.context.document.activeElement = active;
  const restored = {
    dataset: { id: "a", hw: "hw:1,0" }, value: "",
    focus(opts) { h.focus = opts; },
    setSelectionRange(start, end, direction) { h.selection = [start, end, direction]; }
  };
  table.querySelectorAll = selector => selector === ".tc-dev-input" ? [restored] : [];
  h.run("paintNodeTable()");
  assert.equal(h.run("TC.devEdit.value"), "新名称");
  assert.equal(restored.value, "新名称");
  assert.equal(h.focus.preventScroll, true);
  assert.deepEqual(Array.from(h.selection), [2, 2, "none"]);
  assert.match(table.innerHTML, /新名称/);
});

test("typing in the device rename input updates the draft before repaint", () => {
  const h = harness();
  h.run("TC.devEdit={id:'a',hw:'hw:1,0',value:''}");
  h.run("onInput({target:{classList:{contains:cls=>cls==='tc-dev-input'},value:'实时草稿'}})");
  assert.equal(h.run("TC.devEdit.value"), "实时草稿");
});

test("terminal detail reads each playable device summary but never a duplicate queue", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.devices.a = [
    { hw: "hw:1,0", name: "Living DAC", enabled: true, present: true, online: true },
    { hw: "hw:2,0", name: "Headphones", enabled: true, present: true, online: true },
    { hw: "hw:3,0", name: "Absent DAC", enabled: true, present: false, online: true }
  ];
  await h.run("openNodeDrawer('a')");
  const reads = h.calls.filter(c => c.route.startsWith("/nodes/a/play?"));
  assert.deepEqual(reads.map(c => new URLSearchParams(c.route.split("?")[1]).get("device_key")), ["a::hw:1,0", "a::hw:2,0"]);
  assert.ok(h.calls.every(c => !c.route.endsWith("/queue")));
  const html = h.run("nodeDrawerBody(TC.detail, [])");
  assert.match(html, /tc-dev-key">hw:1,0<\/td>/); assert.match(html, /tc-dev-key">hw:2,0<\/td>/); assert.match(html, /tc-dev-key">hw:3,0<\/td>/);
  assert.doesNotMatch(html, /队列|node-q-prev/);
});

test("late terminal detail response does not reopen or overwrite another drawer", async () => {
  const h = harness(), pending = deferred(); h.nodes = [h.node("a")];
  h.override = (_, route) => route === "/nodes/a" ? pending.promise : undefined;
  const work = h.run("openNodeDrawer('a')");
  h.run("drawerCtx={kind:'different'}"); const before = h.drawer;
  pending.resolve(h.nodes[0]); await work;
  assert.equal(h.drawer, before);
});

test("the 7-day trend is read once per drawer, only for an administrator", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.history.a = [
    { ts: 100, cpu: 50, mem_mb: 800, temp_c: 60 },
    { ts: 200, cpu: 25, mem_mb: 400, temp_c: 40 }
  ];
  await h.run("openNodeDrawer('a')");
  assert.equal(h.historyReads.length, 0, "a read-only visitor never calls the admin-only endpoint");
  assert.match(h.drawer.body, new RegExp(h.run("tcT('tcTrendLogin')").replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  h.run("TC.admin=true"); h.calls.length = 0; h.historyReads.length = 0;
  await h.run("openNodeDrawer('a')");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.historyReads, [{ id: "a", query: "limit=2016" }], "opening the drawer reads the ring exactly once");
  // The drawer body is repainted from the answer.
  assert.match(h.drawer.body, /tc-spark/);
  const html = h.run("tcHistorySection({node_id:'a'})");
  // Coordinates are pure JS: the first sample sits at x=0 and the max at the top of the band.
  assert.equal((html.match(/<polyline points="0\.0,2\.0 100\.0,26\.0"\/>/g) || []).length, 3, "all three metrics normalize to the same band");
  assert.equal((html.match(/<svg class="tc-spark tc-spark-(?:temp|cpu|mem)"/g) || []).length, 3);
  // The headline number is the newest sample, the sparkline carries the 7-day shape.
  assert.match(html, /40\.0 °C/); assert.match(html, /25\.0 %/); assert.match(html, /400 MB/);
  assert.match(html, /2 个采样点/);
  assert.equal(h.run("tcHistorySection({node_id:'local',local:true})"), "");
  // Repainting the drawer (the 4s poll does this) must not re-read the ring.
  h.run("nodeDrawerBody(TC.detail, [])");
  assert.equal(h.historyReads.length, 1, "the trend is read per open, not per repaint");
});

test("the trend block distinguishes an empty ring from a failed read", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")]; h.authenticated = true; h.run("TC.admin=true");
  await h.run("openNodeDrawer('a')");
  await new Promise(resolve => setImmediate(resolve));
  assert.match(h.run("tcHistorySection({node_id:'a'})"), /class="empty sm"/);
  assert.ok(h.run("tcHistorySection({node_id:'a'})").includes(h.run("tcT('tcTrendEmpty')")));
  assert.doesNotMatch(h.run("tcHistorySection({node_id:'a'})"), /polyline/);
  // F11: a failed read says so and offers the retry, it never collapses into the empty state.
  h.run("TC.history={id:'a',loading:false,error:'boom 500',samples:null}");
  const failed = h.run("tcHistorySection({node_id:'a'})");
  assert.match(failed, /banner err/);
  assert.ok(failed.includes(h.run("tcT('tcTrendFailed', { message: 'boom 500' })")));
  assert.match(failed, /data-act="tc-history-retry" data-id="a"/);
  // While the read is in flight the block is a loading line, not a stale or empty chart.
  h.run("TC.history={id:'a',loading:true,error:'',samples:null}");
  assert.match(h.run("tcHistorySection({node_id:'a'})"), new RegExp(h.run("tcT('tcTrendLoading')").replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  assert.doesNotMatch(h.run("tcHistorySection({node_id:'a'})"), /polyline/);
  // A different terminal's samples must never leak into this drawer.
  h.run("TC.history={id:'b',loading:false,error:'',samples:[{ts:1,cpu:1,mem_mb:1,temp_c:1}]}");
  assert.match(h.run("tcHistorySection({node_id:'a'})"), /正在读取历史采样/);
});

test("opening a device player closes terminal detail and passes the explicit device key", () => {
  const h = harness(), root = h.elements.get("#drawer-root");
  root.innerHTML = "terminal detail"; root.firstElementChild = {};
  h.run(`PB.devices=[{node_id:'explicit',device_key:'explicit::hw:3,0',hw:'hw:3,0',name:'Living DAC',enabled:true,present:true,online:true}];
    setView=__view; S.search='keep filter'; S.sel.add('selected'); drawerCtx={kind:'node',id:'explicit'}; drawerOnClose=()=>__toast('drawer-closed');
    tcOpenTerminalPlayer('explicit','explicit::hw:3,0')`);
  assert.equal(h.run("S.view"), "devices");
  assert.equal(h.run("S.search"), "keep filter"); assert.equal(h.run("S.sel.has('selected')"), true);
  assert.equal(h.run("drawerCtx"), null); assert.equal(root.innerHTML, "");
  assert.deepEqual(h.actions, [["drawer-closed"], ["player", "explicit::hw:3,0"]]);
});

test("terminal device player rejects another terminal's key and unavailable devices", async () => {
  const h = harness();
  h.run(`PB.devices=[{node_id:'a',device_key:'a::hw:1,0',hw:'hw:1,0',enabled:true,present:true,online:true}];`);
  await h.run("tcOpenTerminalPlayer('b','a::hw:1,0')");
  await h.run("tcOpenTerminalPlayer('a','a::hw:9,0')");
  assert.equal(h.actions.some(a => a[0] === "player"), false);
  assert.equal(h.playerRefreshes, 1);
});

test("management actions recheck authentication and never issue writes when logged out", async () => {
  const h = harness();
  await h.run("ACT['node-auth']({id:'a'})");
  assert.ok(h.calls.every(c => c.method === "GET"));
  assert.match(h.actions[0][0], /登录管理员/);
});

test("terminal deletion rechecks admin, confirms the endpoint and honors cancellation", async () => {
  const h = harness();
  h.run(`S.nodes=[{node_id:'a',alias:'客厅终端',status:'online',authorized:true}];
    window.confirmCalls=[]; window.deleteCalls=[];
    confirmDlg=async opts => { window.confirmCalls.push(opts); return false; };
    deleteNodes=async ids => { window.deleteCalls.push(ids); };`);
  await h.run("ACT['node-delete']({id:'a'})");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(window.confirmCalls)")), []);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(window.deleteCalls)")), []);
  assert.ok(h.calls.every(c => c.method === "GET"));
  assert.match(h.actions[0][0], /管理员/);

  h.authenticated = true;
  await h.run("ACT['node-delete']({id:'a'})");
  const confirmations = JSON.parse(h.run("JSON.stringify(window.confirmCalls)"));
  assert.equal(confirmations.length, 1);
  assert.equal(confirmations[0].title, "删除终端");
  assert.equal(confirmations[0].okText, "删除终端");
  assert.match(confirmations[0].message, /客厅终端/);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(window.deleteCalls)")), []);
  assert.ok(h.calls.every(c => c.method === "GET"));

  h.run("confirmDlg=async()=>true");
  await h.run("ACT['node-delete']({id:'a'})");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(window.deleteCalls)")), [["a"]]);
});

test("terminal deletion uses DELETE and provides the existing restore undo", async () => {
  const h = harness(), node = h.node("a"); h.nodes = [node]; h.authenticated = true;
  h.run(`S.nodes=[${JSON.stringify(node)}]; confirmDlg=async()=>true; refreshCurrent=async()=>{};`);
  h.override = (method, route, body) => {
    if (method === "DELETE" && route === "/nodes/a") { h.nodes = []; return { ok: true, node }; }
    if (method === "POST" && route === "/nodes/restore") { h.nodes = [body.node]; return { ok: true }; }
    return undefined;
  };
  await h.run("ACT['node-delete']({id:'a'})");
  assert.ok(h.calls.some(c => c.method === "DELETE" && c.route === "/nodes/a"));
  const notice = h.actions.find(a => a[1] === "ok" && a[2]?.undo);
  assert.ok(notice, "successful deletion must expose undo");
  await notice[2].undo();
  const restore = h.calls.find(c => c.method === "POST" && c.route === "/nodes/restore");
  assert.deepEqual(JSON.parse(JSON.stringify(restore.body)), { node });
  assert.equal(h.nodes.length, 1);
  assert.equal(h.nodes[0].node_id, "a");
});

test("terminal deletion reports a playing endpoint rejection without undo", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")]; h.authenticated = true;
  h.run("S.nodes=[{node_id:'a',alias:'客厅终端',status:'online',authorized:true}]; confirmDlg=async()=>true; refreshCurrent=async()=>{};");
  h.override = (method, route) => {
    if (method === "DELETE" && route === "/nodes/a") throw new Error("终端正在播放");
    return undefined;
  };
  await h.run("ACT['node-delete']({id:'a'})");
  assert.ok(h.calls.some(c => c.method === "DELETE" && c.route === "/nodes/a"));
  assert.ok(h.actions.some(a => a[1] === "err" && a[0].includes("终端正在播放")));
  assert.equal(h.actions.some(a => a[2]?.undo), false);
});

test("maintenance changes stop after logout or detaching the original control", async () => {
  for (const change of ["upd-policy"]) {
    const h = harness();
    await h.run(`CHG['${change}']({isConnected:true}, {id:'a'})`);
    assert.ok(h.calls.every(c => c.method === "GET"));
    h.authenticated = true;
    await h.run(`CHG['${change}']({isConnected:false}, {id:'a'})`);
    assert.ok(h.calls.every(c => c.method === "GET"));
  }
});

test("maintenance changes stop after navigation during the session check", async () => {
  const h = harness(), pending = deferred();
  h.override = (_, route) => route === "/settings/session" ? pending.promise : undefined;
  const work = h.run("CHG['upd-policy']({isConnected:true}, {})");
  h.run("cleanupTerminalCenter(); S.view='library'");
  pending.resolve({authenticated:true}); await work;
  assert.ok(h.calls.every(c => c.method === "GET"));
});

test("task detail escapes terminal logs and preserves real pending semantics", () => {
  const h = harness();
  h.run(`TC.commands=[{id:'c',node_id:'a',type:'apt-install',status:'pending',created_at:1,log:'<script>alert(1)</script>',params:{packages:['mpd']}}]`);
  const html = h.run("terminalTaskBody(terminalTaskRecords()[0])");
  assert.match(html, /&lt;script&gt;/); assert.doesNotMatch(html, /<script>/);
  assert.match(html, /不能据此判断终端是否正在执行/);
});

test("pagination shows all matching stored task records without dropping older ones", () => {
  const h = harness();
  h.run("TC.loading=false; TC.commands=Array.from({length:31},(_,i)=>({id:'c'+i,node_id:'a',type:'netdiag',status:'pending',created_at:i})); paintTerminalTasks()");
  assert.equal((h.elements.get("#tc-task-list").innerHTML.match(/data-act="tc-task-open"/g) || []).length, 25);
  h.run("TC.page=2; paintTerminalTasks()");
  assert.equal((h.elements.get("#tc-task-list").innerHTML.match(/data-act="tc-task-open"/g) || []).length, 6);
  assert.match(h.elements.get("#tc-task-pages").innerHTML, /31 条记录/);
});

test("node table surfaces target version, build flavor and direct upgrade", () => {
  const h = harness();
  h.run(`S.nodes = [
    { node_id:'a', alias:'Pi', status:'online', arch:'arm64', distro:'debian', playing:false, authorized:true, agent_version:'0.4.3', build_flavor:'audio' },
    { node_id:'b', alias:'Idle', status:'online', arch:'amd64', distro:'debian', playing:false, authorized:true, agent_version:'0.58', build_flavor:'management' },
    { node_id:'c', alias:'Playing', status:'online', arch:'arm64', distro:'debian', playing:true, play_protect:true, authorized:true, agent_version:'0.4.3', build_flavor:'audio' }
  ];
  S.upd.fleet = { target:'0.58', nodes:[
    { node_id:'a', current:'0.4.3', target:'0.58', state:'pending' },
    { node_id:'b', current:'0.58', target:'0.58', state:'converged' },
    { node_id:'c', current:'0.4.3', target:'0.58', state:'waiting_idle' }
  ] };
  TC.admin = true; TC.loading = false; paintNodeTable();`);
  const html = h.elements.get("#nd-table").innerHTML;
  assert.match(html, /0\.4\.3/);
  assert.match(html, /→ 0\.58/);
  assert.match(html, /音频版（ALSA 播放）/);
  assert.match(html, /管理版（不含 ALSA 播放）/);
  assert.match(html, /data-act="node-upgrade" data-id="a"/);
  assert.match(html, /data-act="node-upgrade" data-id="c" disabled/);
  h.run("I18n.setPreference('en'); paintNodeTable();");
  const en = h.elements.get("#nd-table").innerHTML;
  assert.match(en, /Audio build \(ALSA playback\)/);
  assert.match(en, /Upgrade Agent/);
  assert.match(en, /0\.4\.3/);
});

test("device activation and naming use the registry endpoints", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.devices.a = [{ hw: "hw:1,0", name: "", reported_name: "AUDIO", enabled: false, present: true, online: true }];
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/nodes/a/devices/hw%3A1%2C0/activate") return { enabled: body.enabled };
    if (method === "PATCH" && route === "/nodes/a/devices/hw%3A1%2C0") return body;
  };
  await h.run("CHG['tc-dev-act']({checked:true},{id:'a',hw:'hw:1,0'})");
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.find(c => c.method === "POST").body)), { enabled: true });
  const input = { value: "  Living DAC  " };
  const control = { closest: () => ({ querySelector: () => input }) };
  h.context.control = control;
  await h.run("ACT['tc-dev-rename-save']({id:'a',hw:'hw:1,0'}, control)");
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.find(c => c.method === "PATCH").body)), { name: "Living DAC" });
});

/* ---------- 网络播放设备（DLNA / AirPlay） ---------- */
// Rows of the merged /devices/network list. A registered output carries node_id and hw because the
// switch has to address a device row; a candidate carries only its stable id, because there is no
// row behind it to activate.
const networkDeviceRow = (over = {}) => ({
  kind: "dlna", node_id: "dlna-a1b2c3d4", hw: "upnp", device_key: "dlna-a1b2c3d4::upnp",
  id: "uuid:living-room-renderer", name: "客厅功放", address: "192.168.0.31", online: true,
  enabled: false, registered: true, max_rate: 96000, formats: ["wav"], added_at: 10, last_seen: 20, ...over
});
const networkCandidate = (over = {}) => ({
  kind: "dlna", node_id: "dlna-a1b2c3d4", hw: "upnp", device_key: "dlna-a1b2c3d4::upnp",
  id: "uuid:living-room-renderer", name: "客厅功放", address: "192.168.0.31", online: true,
  enabled: false, registered: false, reason: "no_playback_control", max_rate: 192000,
  formats: ["audio/L16;rate=44100", "audio/L16;rate=48000"], gapless: true, added_at: 10, last_seen: 20, ...over
});
async function networkHarness(devices, candidates, over = {}) {
  const h = harness();
  h.authenticated = true;
  h.network = {
    dlna: true, airplay: false,
    devices: devices === undefined ? [] : devices,
    candidates: candidates === undefined ? [networkCandidate()] : candidates, ...over
  };
  await h.run("refreshTerminalCenter()");
  return h;
}

test("network outputs are read only for an admin, and only where a discovery loop runs", async () => {
  const h = harness();
  h.network = { dlna: true, airplay: false, devices: [], candidates: [networkCandidate()] };
  await h.run("refreshTerminalCenter()");
  assert.equal(h.calls.some(c => c.route === "/devices/network"), false, "a guest never reads the output list");
  assert.equal(h.elements.get("#tc-network").innerHTML, "", "and sees no card");
  h.authenticated = true;
  await h.run("refreshTerminalCenter()");
  assert.ok(h.calls.some(c => c.method === "GET" && c.route === "/devices/network"), "an admin read goes out once the session is known");
  const html = h.elements.get("#tc-network").innerHTML;
  assert.match(html, /客厅功放/);
  assert.match(html, /class="badge info">DLNA</, "the row says which protocol it speaks");
  assert.match(html, /data-act="tc-network-ignore"/);
  assert.match(html, /<span class="mono">192\.168\.0\.31<\/span>/, "the address is what identifies the row");
  assert.match(html, /未同时提供播放与音量控制/, "an undrivable device is told about rather than offered a dead switch");
  assert.doesNotMatch(html, /data-change="tc-dev-act"/, "a candidate gets no switch");
  assert.doesNotMatch(html, /approve/, "the second approval path is gone: one switch decides what may be pushed to");
  h.network = { dlna: false, airplay: false, devices: [], candidates: [] };
  h.calls.length = 0;
  await h.run("refreshTerminalCenter()");
  assert.equal(h.elements.get("#tc-network").innerHTML, "", "a server deployed without discovery shows no dead card");
});

test("a registered output carries the same switch as a sound card, plus its kind and its state", async () => {
  const h = await networkHarness([
    networkDeviceRow(),
    networkDeviceRow({
      kind: "airplay", node_id: "airplay-1", hw: "airplay", device_key: "airplay-1::airplay",
      id: "airplay:001122334455", name: "书房音箱", address: "192.168.0.42", online: false,
      enabled: true, max_rate: 44100, formats: ["alac"]
    })
  ], []);
  const html = h.elements.get("#tc-network").innerHTML;
  assert.match(html, /class="badge info">DLNA</);
  assert.match(html, /class="badge info">AirPlay</, "two speakers can share a name; the kind is what tells them apart");
  assert.match(html, /96,000 Hz/, "the advertised ceiling is what the row reports");
  assert.match(html, /class="badge ok">在线/);
  assert.match(html, /class="badge err">离线/, "an offline row stays listed, switched on, and marked offline");
  assert.equal((html.match(/data-change="tc-dev-act"/g) || []).length, 2, "every registered row is switchable here");
  assert.match(html, /data-change="tc-dev-act" data-id="dlna-a1b2c3d4" data-hw="upnp"/, "and it addresses the device row, not a listing");
  assert.equal((html.match(/ checked/g) || []).length, 1, "only the device somebody switched on renders as enabled");
  assert.match(html, /data-act="tc-network-forget"/);
});

test("switching a network output goes through the device activate API and repaints from the answer", async () => {
  const h = await networkHarness([networkDeviceRow()], []);
  h.network = { dlna: true, airplay: false, devices: [networkDeviceRow({ enabled: true })], candidates: [] };
  h.calls.length = 0;
  await h.run("CHG['tc-dev-act']({checked:true},{id:'dlna-a1b2c3d4',hw:'upnp'})");
  const write = h.calls.find(c => c.method === "POST");
  assert.equal(write.route, "/nodes/dlna-a1b2c3d4/devices/upnp/activate", "the same call an ALSA card's switch makes");
  assert.equal(write.body.enabled, true, "sending the switch state, not an approval of a listing");
  assert.ok(h.calls.some(c => c.method === "GET" && c.route === "/devices/network"), "and the card reloads rather than trusting the click");
  assert.match(h.elements.get("#tc-network").innerHTML, /data-id="dlna-a1b2c3d4" data-hw="upnp" checked/);
});

test("ignoring dismisses the candidate without touching the rest of the workspace", async () => {
  const h = await networkHarness();
  h.calls.length = 0;
  await h.run("ACT['tc-network-ignore']({id:'uuid:living-room-renderer',kind:'dlna'})");
  assert.deepEqual(h.calls.filter(c => c.route !== "/settings/session").map(c => c.method + " " + c.route), ["POST /dlna/devices/" + encodeURIComponent("uuid:living-room-renderer") + "/ignore"], "one write per click, addressed by the stable id");
  assert.equal(h.run("TC.network.candidates.length"), 0);
  assert.equal(h.calls.some(c => c.method === "GET" && c.route === "/nodes"), false, "dismissing a device reloads nothing else");
});

test("an AirPlay row is written through the AirPlay routes", async () => {
  const h = await networkHarness([], [networkCandidate({
    kind: "airplay", node_id: "airplay-1", hw: "airplay", device_key: "airplay-1::airplay",
    id: "airplay:001122334455", name: "厨房喇叭", reason: ""
  })]);
  assert.match(h.elements.get("#tc-network").innerHTML, /class="badge info">AirPlay</);
  h.calls.length = 0;
  await h.run("ACT['tc-network-ignore']({id:'airplay:001122334455',kind:'airplay'})");
  assert.deepEqual(h.calls.filter(c => c.route !== "/settings/session").map(c => c.method + " " + c.route), ["POST /airplay/devices/" + encodeURIComponent("airplay:001122334455") + "/ignore"]);
  h.network = { dlna: true, airplay: true, devices: [networkDeviceRow({ kind: "airplay", node_id: "airplay-2", hw: "airplay", device_key: "airplay-2::airplay", id: "airplay:001122334466", name: "厨房喇叭", enabled: true })], candidates: [] };
  await h.run("refreshTerminalCenter()");
  h.run("confirmDlg=async()=>true");
  h.calls.length = 0;
  // A speaker shares its node row with every other output of the host, so removal is addressed by the
  // stable AirPlay id even when the click arrives through the row's node_id: the kind picks the route
  // and the address, not whichever column the button happened to carry.
  await h.run("ACT['tc-network-forget']({id:'airplay:001122334466'})");
  assert.deepEqual(h.calls.filter(c => c.method === "DELETE").map(c => c.route), ["/airplay/devices/" + encodeURIComponent("airplay:001122334466")], "removal follows the row's kind, not the id the click carried");
});

test("pairing and passcode controls sit only on the speakers that require them", async () => {
  const h = await networkHarness([
    networkDeviceRow({ kind: "airplay", node_id: "a1", hw: "airplay", device_key: "a1::airplay", id: "airplay:sr11", name: "客厅SR11" }),
    networkDeviceRow({ kind: "airplay", node_id: "a2", hw: "airplay", device_key: "a2::airplay", id: "airplay:pod", name: "阳台HomePod", airplay2: true }),
    networkDeviceRow({ kind: "airplay", node_id: "a3", hw: "airplay", device_key: "a3::airplay", id: "airplay:tv", name: "书房AppleTV", secured: true })
  ], []);
  const rows = {};
  for (const seg of h.elements.get("#tc-network").innerHTML.split('<div class="tc-discovery-row">').slice(1)) {
    if (seg.includes("客厅SR11")) rows.plain = seg;
    else if (seg.includes("阳台HomePod")) rows.ap2 = seg;
    else if (seg.includes("书房AppleTV")) rows.pw = seg;
  }
  assert.doesNotMatch(rows.plain, /data-act="tc-airplay-pair"|data-act="tc-airplay-password"|需要密码/, "a plain legacy speaker has no pairing to make and no passcode to type, so its row offers neither control nor warning");
  assert.match(rows.ap2, /data-act="tc-airplay-pair"/, "an AirPlay 2 speaker keeps its HomeKit pairing");
  assert.match(rows.pw, /data-act="tc-airplay-password"/, "a pw=1 receiver keeps its passcode box and its warning badge");
});

test("removing a network output confirms first, names the device, then reloads the workspace", async () => {
  const h = await networkHarness([networkDeviceRow()], []);
  h.run("window.dialogs=[]; confirmDlg=async o => { window.dialogs.push(o); return false; };");
  h.calls.length = 0;
  await h.run("ACT['tc-network-forget']({id:'dlna-a1b2c3d4'})");
  assert.deepEqual(h.calls, [], "a cancelled confirmation sends nothing");
  assert.equal(h.run("window.dialogs[0].message.includes('客厅功放')"), true, "the confirmation names the device it removes");
  h.run("confirmDlg=async()=>true");
  h.network = { dlna: true, airplay: false, devices: [], candidates: [] };
  await h.run("ACT['tc-network-forget']({id:'dlna-a1b2c3d4'})");
  assert.deepEqual(h.calls.filter(c => c.method === "DELETE").map(c => c.route), ["/dlna/devices/dlna-a1b2c3d4"]);
  assert.equal(h.run("TC.network.devices.length"), 0);
  assert.ok(h.calls.some(c => c.method === "GET" && c.route === "/nodes"), "and the terminal list reloads to drop it");
});

test("a failed network action stays on the row instead of dropping the device", async () => {
  const h = await networkHarness();
  h.override = (method, route) => {
    if (method === "POST" && route.endsWith("/ignore")) { const e = new Error("DLNA 设备发现未启用"); e.status = 503; throw e; }
  };
  h.calls.length = 0;
  await h.run("ACT['tc-network-ignore']({id:'uuid:living-room-renderer',kind:'dlna'})");
  assert.equal(h.run("TC.network.candidates.length"), 1, "a device that could not be dismissed is still a device that was found");
  const html = h.elements.get("#tc-network").innerHTML;
  assert.match(html, /tc-discovery-error/);
  assert.match(html, /DLNA 设备发现未启用/);
  assert.match(html, /data-act="tc-network-ignore"/, "and it can be retried");
});

test("the manual search waits for the server round and repaints from the merged list", async () => {
  const h = await networkHarness([], []);
  const gate = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/dlna/search") return gate.promise; };
  h.calls.length = 0;
  const work = h.run("searchTerminalNetwork()");
  assert.match(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-search" disabled/, "the button cannot be pressed twice while the search runs");
  h.network = { dlna: true, airplay: false, devices: [networkDeviceRow()], candidates: [] };
  gate.resolve({ ok: true });
  await work;
  assert.deepEqual(h.calls.filter(c => c.route !== "/settings/session").map(c => c.method + " " + c.route), ["POST /dlna/search", "GET /devices/network"], "the merged list is reread rather than guessed from one transport's reply");
  assert.equal(h.run("TC.network.devices.length"), 1);
  assert.doesNotMatch(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-search" disabled/);
  h.network = { dlna: false, airplay: true, devices: [networkDeviceRow({ kind: "airplay", node_id: "airplay-1", hw: "airplay", enabled: true })], candidates: [] };
  await h.run("refreshTerminalCenter()");
  // One button for one card: a speaker switched on thirty seconds ago should answer the operator now
  // rather than at the next scheduled browse pass, so an AirPlay-only server keeps the button and the
  // press becomes an /airplay/search round.
  assert.match(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-search"/, "the AirPlay pass is what the button asks for when DLNA is off");
  const airplayGate = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/airplay/search") return airplayGate.promise; };
  h.calls.length = 0;
  const airplayWork = h.run("searchTerminalNetwork()");
  assert.match(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-search" disabled/, "the same single-press rule covers the AirPlay round");
  airplayGate.resolve({ ok: true });
  await airplayWork;
  assert.deepEqual(h.calls.filter(c => c.route !== "/settings/session").map(c => c.method + " " + c.route), ["POST /airplay/search", "GET /devices/network"], "a server without DLNA still rereads the merged list instead of guessing");
});

test("the card names the address devices pull audio from", async () => {
  const h = await networkHarness([networkDeviceRow()], [], { stream_addr: "192.168.0.10:7900" });
  assert.match(h.elements.get("#tc-network").innerHTML, /192\.168\.0\.10:7900/, "a firewall rule is easier to write from a stated port");
});

test("losing the admin session clears the network card as it clears terminal discovery", async () => {
  const h = await networkHarness([networkDeviceRow()], [networkCandidate({ reason: "" })]);
  assert.match(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-forget"/);
  h.run("tcClearDiscovery()");
  assert.equal(h.elements.get("#tc-network").innerHTML, "");
  assert.equal(h.run("TC.network.devices.length"), 0);
});

test("map mode leaves the network card to the list view, like the controller card", async () => {
  const h = await networkHarness([networkDeviceRow()], []);
  assert.match(h.elements.get("#tc-network").innerHTML, /data-act="tc-network-forget"/);
  h.run("tpActive=()=>true; paintTerminalNetwork();");
  assert.equal(h.elements.get("#tc-network").innerHTML, "", "the map paints its own surfaces, not this list");
});

test("the device table badges a network output by transport", () => {
  const h = harness();
  h.run(`TC.admin=true; S.nodeDevs.a=[{hw:"hw:3,0",name:"客厅 DAC",reported_name:"AUDIO",enabled:true,present:true,online:true,transport:"alsa"},{hw:"upnp",name:"",reported_name:"客厅功放",enabled:true,present:true,online:true,transport:"dlna"},{hw:"airplay",name:"",reported_name:"厨房喇叭",enabled:false,present:true,online:true,transport:"airplay"}]`);
  h.run("TC.expanded.add('a')");
  const html = h.run("nodeRow({node_id:'a',alias:'moode',status:'online'})");
  assert.equal((html.match(/class="badge info">DLNA</g) || []).length, 1);
  assert.equal((html.match(/class="badge info">AirPlay</g) || []).length, 1);
  assert.doesNotMatch(html, /class="badge info">ALSA</, "a sound card is the default and needs no badge");
  assert.match(html, /data-change="tc-dev-act" data-id="a" data-hw="upnp" checked/);
  assert.doesNotMatch(html, /data-change="tc-dev-act" data-id="a" data-hw="airplay" checked/, "the badge follows the enabled column, not the transport");
});

/* ---------- V9/T22: agent-logs remote log fetching ---------- */

test("the maintenance drawer offers agent-logs and both acts stay registered", () => {
  const h = harness();
  h.run("TC.detailTab='maintenance'");
  const html = h.run("nodeDrawerBody({node_id:'a',status:'online'}, [])");
  assert.match(html, /data-act="node-logs" data-id="a"/);
  assert.match(html, />取日志<\/button>/);
  assert.equal(h.run("typeof ACT['node-logs']"), "function");
  assert.equal(h.run("typeof ACT['tc-logs-refresh']"), "function");
});

test("the logs drawer posts agent-logs and renders the journal tail with the redaction note", async () => {
  const h = harness(); h.authenticated = true;
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/nodes/a/commands") {
      assert.equal(body.type, "agent-logs");
      return { id: "cmd-9" };
    }
  };
  await h.run("ACT['node-logs']({id:'a'})");
  assert.equal(h.run("LOGC.busy"), true);
  assert.equal(h.run("LOGC.cmdId"), "cmd-9");
  assert.match(h.drawer.body, /正在获取终端日志/);
  h.commands.a = [{ id: "cmd-9", node_id: "a", type: "agent-logs", status: "done", result_status: "ok", created_at: 10, log: "$ journalctl -u hifihub-agent -n 500 --no-pager\ntoken=*** accepted" }];
  await h.run("logsPollCmd()");
  assert.equal(h.run("LOGC.busy"), false);
  assert.match(h.drawer.body, /日志已获取/);
  assert.match(h.drawer.body, /token=\*\*\* accepted/);
  assert.match(h.drawer.body, /密钥与令牌片段已打码/);
  assert.match(h.drawer.foot, /data-act="tc-logs-refresh"/);
  assert.deepEqual(h.actions.at(-1), ["日志已获取", "ok"]);
});

test("an agent that predates agent-logs gets the unsupported note instead of the raw refusal", async () => {
  const h = harness(); h.authenticated = true;
  h.override = (method, route) => {
    if (method === "POST" && route === "/nodes/a/commands") return { id: "cmd-8" };
  };
  await h.run("ACT['node-logs']({id:'a'})");
  h.commands.a = [{ id: "cmd-8", node_id: "a", type: "agent-logs", status: "done", result_status: "err", created_at: 10, log: 'unknown command type "agent-logs"' }];
  await h.run("logsPollCmd()");
  assert.equal(h.run("LOGC.unsupported"), true);
  assert.match(h.drawer.body, /不支持远程取日志/);
  assert.doesNotMatch(h.drawer.body, /unknown command type/);
});

test("readSession answers overlapping callers from one request and re-reads after it settles", async () => {
  const h = harness(), gate = deferred();
  h.override = (_, route) => route === "/settings/session" ? gate.promise : undefined;
  const pair = h.run("Promise.all([readSession(), tcRefreshAdmin().then(() => TC.admin)])");
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 1, "the second caller joins the in-flight read");
  gate.resolve({ authenticated: true });
  assert.equal(JSON.stringify(await pair), '[{"authenticated":true},true]');
  h.override = null; h.authenticated = false;
  assert.equal(await h.run("tcRefreshAdmin()"), false, "the settled read is dropped, so the next refresh asks the server again");
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 2);
});

test("invalidateSessionRead keeps an in-flight pre-flip answer out of the next refresh", async () => {
  const h = harness(), gate = deferred();
  h.override = (_, route) => route === "/settings/session" ? gate.promise : undefined;
  const stale = h.run("readSession()");
  h.run("invalidateSessionRead()");
  gate.resolve({ authenticated: true });
  assert.deepEqual(await stale, { authenticated: true }, "the original caller still gets its own answer");
  h.override = null; h.authenticated = false;
  assert.deepEqual(await h.run("readSession()"), { authenticated: false }, "and the next reader refetches instead of reusing the dropped one");
});

test("a logout broadcast flips the terminal-center copy and the shared reader agrees", async () => {
  const h = harness(); h.authenticated = true; h.nodes = [h.node("a", "online")];
  await h.run("refreshTerminalCenter()");
  assert.equal(h.run("TC.admin"), true);
  h.authenticated = false; h.sessionEvents.length = 0;
  h.run("experienceSessionChanged(true)");
  assert.deepEqual(h.sessionEvents, [[true]], "the broadcast still reaches its original body");
  assert.equal(h.run("TC.admin"), false, "the terminal-center copy follows the session without waiting for a read");
  assert.equal(await h.run("tcRefreshAdmin()"), false);
  assert.equal(h.calls.filter(c => c.route === "/settings/session").length, 2, "the re-read goes through the shared session reader");
});

test("readLicense answers overlapping consumers from one request and refetches after a flip", async () => {
  const h = harness(), gate = deferred();
  h.override = (_, route) => route === "/license" ? gate.promise : undefined;
  const pair = h.run("Promise.all([readLicense(), readLicense()])");
  assert.equal(h.calls.filter(c => c.route === "/license").length, 1);
  gate.resolve({ status: "activated" });
  assert.equal(JSON.stringify(await pair), '[{"status":"activated"},{"status":"activated"}]');
  const gate2 = deferred();
  h.override = (_, route) => route === "/license" ? gate2.promise : undefined;
  const inflight = h.run("readLicense()");
  h.run("invalidateLicenseRead()"); // what a license activation does before it re-reads
  gate2.resolve({ status: "expired" });
  await inflight;
  h.override = null;
  await h.run("readLicense()");
  assert.equal(h.calls.filter(c => c.route === "/license").length, 3, "the invalidated in-flight read is never handed on");
});

test("the seat line is a read-only summary with a jump to settings and no license actions", async () => {
  const h = harness(); h.authenticated = true; h.nodes = [h.node("a", "online")];
  h.override = (_, route) => route === "/license" ? { status: "activated", effective_seats: 5, builtin_seats: 3, expires_at: 1893456000 } : undefined;
  await h.run("refreshTerminalCenter()");
  const seats = h.elements.get("#tc-seats").textContent;
  assert.match(seats, /授权 1 \/ 5 台/, "the summary keeps counting authorized remote terminals");
  assert.match(seats, /到期/, "and shows the expiry the license carries");
  assert.doesNotMatch(seats, /ZEP|studio@/, "no license key or account leaks into the workspace");
  const shell = h.run("tcWorkspace()");
  assert.match(shell, /data-act="tc-license-settings"/, "management lives behind one jump");
  for (const act of ["lic-open", "lic-receipt", "lic-submit", "key-import"]) {
    assert.doesNotMatch(shell, new RegExp(`data-act="${act}"`), act + " stays on the settings authorization section");
  }
  const jumps = [];
  h.context.openSettings = section => { jumps.push(section); };
  await h.run("ACT['tc-license-settings']()");
  assert.deepEqual(jumps, ["authorization"], "the jump lands on the license card");
});

test("a guest keeps seeing only the unread license notice beside the settings jump", async () => {
  const h = harness(); h.nodes = [h.node("a", "online")];
  h.override = (_, route) => { if (route === "/license") throw new Error("403"); };
  await h.run("refreshTerminalCenter()");
  assert.equal(h.elements.get("#tc-seats").textContent, "授权状态未读取", "the guest line is what it was before the convergence");
  assert.match(h.run("tcWorkspace()"), /data-act="tc-license-settings"/, "the jump is navigation, not a management action");
});
