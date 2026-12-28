"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
// 阶段 D2c 子轮一：invalidateDeviceInventory 主干守卫会调用岛里的 invalidateTrackWindows，
// 拓扑 harness 因此在 app.js 之后装载播放器屏幕簇引擎真源（vm-assets 统一解析路径）。
const { assetSource } = require("./vm-assets.cjs");
const assets = path.join(__dirname, "assets");

const css = fs.readFileSync(path.join(assets, "topology.css"), "utf8");
const script = fs.readFileSync(path.join(assets, "topology.js"), "utf8");
// Only the reads the workspace already performs, plus the approved aggregate; the topology must
// not widen the surface.
const KNOWN = /^GET (\/nodes|\/nodes\/[^/]+|\/nodes\/[^/]+\/(apps|commands|devices|local\/api\/status|play)|\/topology|\/jobs|\/rollouts|\/license|\/settings\/session|\/update\/fleet|\/discovery\/agents|\/play\/grants|\/devices\/network|\/health)(\?\S*)?$/;
// The map reuses the workspace's own writes: the discovery handles and granting revocation.
const WRITES = /^(POST \/discovery\/agents\/[^/]+\/(claim|ignore)|DELETE \/play\/grants\/[^/]+)$/;

function element(extra = {}) {
  const el = {
    innerHTML: "", textContent: "", attrs: {}, dataset: {}, isConnected: true, kids: new Map(), all: {},
    classList: { toggle() {}, add() {}, remove() {} },
    contains: () => false,
    setAttribute(key, value) { el.attrs[key] = value; },
    querySelector(sel) { if (!el.kids.has(sel)) el.kids.set(sel, element()); return el.kids.get(sel); },
    querySelectorAll(sel) { return el.all[sel] || []; },
    getBoundingClientRect: () => el.rect || { left: 0, top: 0, width: 640, height: 480 },
    ...extra
  };
  return el;
}

function harness(opts = {}) {
  const elements = new Map();
  for (const id of ["terminal-center", "tc-access", "tc-errors", "tc-discovery", "tc-workspace", "nd-chips", "nd-bulk", "nd-table", "tc-seats", "tc-task-filters", "tc-task-list", "tc-task-pages", "drawer-root", "modal-root"]) {
    elements.set("#" + id, element());
  }
  const root = element();
  elements.set("#view .tp-root", root);
  elements.set("#view", element({ querySelector: sel => (sel === ".tp-root" ? root : null) }));
  const parts = { bar: root.querySelector(".tp-bar"), map: root.querySelector(".tp-map"), detail: root.querySelector(".tp-detail"), tray: root.querySelector(".tp-offline"), stage: root.querySelector(".tp-stage") };
  elements.set("#view .tp-root .tp-offline", parts.tray);
  parts.svg = parts.stage.querySelector(".tp-links");
  parts.server = parts.stage.querySelector(".tp-server");
  parts.server.rect = { left: 0, top: 0, width: 600, height: 52 };
  const h = { elements, parts, root, calls: [], timers: [], nodes: [], jobs: [], rollouts: [], commands: {}, apps: {}, devices: {}, statuses: {}, agents: [], authenticated: false, actions: [], listeners: {}, reduceMotion: false, selects: [], players: [], grants: [], grantsStatus: 0, topologyStatus: 0, links: {}, net: [], writes: [], storage: {} };
  const on = (type, fn) => { (h.listeners[type] = h.listeners[type] || []).push(fn); };
  const context = {
    console, URL, URLSearchParams, AbortController, setTimeout: fn => { h.timers.push(fn); return 1; }, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    localStorage: { getItem: key => (key in h.storage ? h.storage[key] : null), setItem: (key, value) => { h.storage[key] = String(value); } },
    document: { hidden: false, activeElement: null, addEventListener: on, getElementById: () => null, querySelector: sel => elements.get(sel) || null, querySelectorAll: () => [] },
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    matchMedia: query => ({ matches: String(query).includes("reduced-motion") ? h.reduceMotion : false }),
    settingsAdmin: () => h.authenticated,
    experienceSessionChanged: () => {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      if (method !== "GET") {
        assert.match(method + " " + route, WRITES, "the topology must not widen the write surface");
        h.writes.push({ method, route, body });
        if (method === "DELETE") h.grants = h.grants.filter(g => ("/play/grants/" + g.id) !== route);
        return { ok: true };
      }
      if (route === "/nodes") return h.nodes.map(n => Object.assign({}, n));
      if (route === "/topology") {
        if (h.topologyStatus) { const error = new Error("topology " + h.topologyStatus); error.status = h.topologyStatus; throw error; }
        return { nodes: h.nodes.map(n => Object.assign({}, n, { devices: n.node_id in h.devices ? h.devices[n.node_id] : null, link: h.links[n.node_id] || { connected: false, playing: false } })) };
      }
      if (route === "/play/grants") {
        if (h.grantsStatus) { const error = new Error("grants " + h.grantsStatus); error.status = h.grantsStatus; throw error; }
        return { available: true, grants: h.grants.map(g => Object.assign({}, g)), pending: [], ttl_days: 30 };
      }
      if (route === "/discovery/agents") return h.agents;
      if (route === "/devices/network") return { dlna: true, airplay: true, devices: h.net.map(r => Object.assign({}, r)), candidates: [], stream_addr: "" };
      if (route === "/jobs") return h.jobs;
      if (route === "/rollouts") return h.rollouts;
      if (route === "/license") return { effective_seats: 3, builtin_seats: 3 };
      if (route === "/settings/session") return { authenticated: h.authenticated };
      if (route === "/update/fleet") return { nodes: [] };
      const [pathname, query = ""] = route.split("?");
      const match = pathname.match(/^\/nodes\/([^/]+)(?:\/(.+))?$/);
      if (match) {
        const id = decodeURIComponent(match[1]);
        if (!match[2]) return h.nodes.find(n => n.node_id === id);
        if (match[2] === "commands") return h.commands[id] || [];
        if (match[2] === "apps") return h.apps[id] || [];
        if (match[2] === "devices") return { devices: h.devices[id] || [] };
        if (match[2] === "local/api/status") return h.statuses[id];
        if (match[2] === "play") return { connected: true, device_key: new URLSearchParams(query).get("device_key") };
      }
      throw new Error("Unexpected route: " + route);
    },
    __toast: (...args) => h.actions.push(["toast", ...args]),
    __push: (bucket, value) => h[bucket].push(value)
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js"]) vm.runInContext(assetSource(file), context);
  vm.runInContext(assetSource("control-player.js"), context, { filename: "control-player.js" });
  vm.runInContext(fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8"), context);
  // Preferences are read while the module initialises, so a "returning user" harness has to seed
  // storage before topology.js runs.
  Object.assign(h.storage, opts.storage || {});
  vm.runInContext(fs.readFileSync(path.join(assets, "topology.js"), "utf8"), context);
  vm.runInContext(`req = (method, route, opts) => __api(method, route, opts && opts.body ? JSON.parse(opts.body) : undefined);
    toast = __toast; S.view = 'devices';
    selectPlayerBar = key => {
      const value = String(key || ''), cut = value.indexOf('::'), node = value.slice(0, cut), hw = value.slice(cut + 2);
      __push('selects', value); PB.deviceKey = value; PB.nodeId = node;
      if (!PB.devices.some(d => playbackDeviceKey(d) === value)) PB.devices.push({ node_id: node, hw, device_key: value, name: value, enabled: true, present: true, online: true });
    };
    openPlayer = key => __push('players', key);
    refreshPlayerBar = async () => {}; renderSidebarNav = () => {};`, context);
  h.run = source => vm.runInContext(source, context);
  h.context = context;
  h.routes = () => h.calls.map(c => c.method + " " + c.route);
  h.fix = () => {
    h.grants = []; h.links = {}; h.grantsStatus = 0; h.topologyStatus = 0; h.net = [];
    const dev = (node, hw, over) => Object.assign({ node_id: node, hw, name: node + "-" + hw, enabled: true, present: true, online: true }, over);
    h.nodes = [
      { node_id: "local", alias: "", local: true, status: "online", authorized: true, arch: "x86_64" },
      { node_id: "n1", alias: "客厅", status: "online", playing: true, authorized: true, ip: "10.0.0.11", group: "楼下", last_seen: 9, zat_tls_mode: "tls" },
      { node_id: "n2", alias: "书房", status: "online", playing: false, authorized: false, last_seen: 8, zat_tls_mode: "plain" },
      { node_id: "n3", alias: "阁楼", status: "offline", playing: false, authorized: true, last_seen: 2 }
    ];
    h.devices = {
      local: [dev("local", "default")],
      n1: [dev("n1", "dac"), dev("n1", "hdmi", { enabled: false, present: false, online: false })],
      n2: [dev("n2", "usb")],
      n3: [dev("n3", "old")]
    };
    h.run(`PB.deviceKey = 'n1::dac'; PB.loaded = true; PB.nodeId = 'n1';
      PB.devices = [
        { node_id: 'n1', hw: 'dac', device_key: 'n1::dac', name: 'n1-dac', enabled: true, present: true, online: true },
        { node_id: 'local', hw: 'default', device_key: 'local::default', name: '本机', enabled: true, present: true, online: true }
      ];`);
  };
  h.load = async () => { h.fix(); await h.run("refreshTerminalCenter()"); };
  return h;
}

test("the devices page is one topology block plus the list workspace, never a second device picker", async () => {
  const h = harness();
  const shell = h.run("shellFor('devices')");
  assert.match(shell, /class="tp-root" data-tp-mode=/, "the map renders first");
  assert.ok(shell.indexOf("tp-root") < shell.indexOf('id="terminal-center"'), "the workspace stays mounted as the list view");
  assert.equal(shell.indexOf("controller-devices"), -1, "the duplicated phone chooser is gone from the shell");
  assert.equal((shell.match(/data-node-id=/g) || []).length, 0, "the shell itself lists no devices; paint does");
  assert.match(css, /\.tp-root\[data-tp-mode="map"\] ~ #terminal-center \{ display: none; \}/, "the map replaces the list");
  assert.match(css, /\.tp-root\[data-tp-mode="list"\] \.tp-stage, \.tp-root\[data-tp-mode="list"\] \.tp-offline \{ display: none; \}/, "list mode hides the map, not the header");
  assert.equal(css.includes('.tp-root[data-tp-mode="list"] {'), false, "the whole block is never hidden, or list mode has no way back");
  assert.deepEqual(h.routes(), [], "mounting the shell must not read anything");
});

test("the 拓扑/列表 switch stays in the header in both modes and remembers the choice", async () => {
  const h = harness();
  await h.load();
  const bar = () => h.root.querySelector(".tp-bar").innerHTML;
  assert.match(bar(), /data-act="tp-mode" data-mode="list"/);
  assert.match(bar(), /data-act="tp-mode" data-mode="map"[^>]*aria-pressed="true"/);
  h.run("ACT['tp-mode']({ mode: 'list' })");
  assert.match(bar(), /data-act="tp-mode" data-mode="map"[^>]*aria-pressed="false"/, "the map button is still there to switch back");
  assert.match(bar(), /data-act="tp-mode" data-mode="list"[^>]*aria-pressed="true"/);
  assert.match(bar(), /播放设备/, "list mode titles the page after the devices, not the map");
  assert.equal(h.storage["zephyr-topology-mode"], "list", "the choice survives a reload");
  const fresh = harness({ storage: { "zephyr-topology-mode": "list" } });
  assert.equal(fresh.run("TOPO.mode"), "list", "a returning user lands where they left off");
  assert.match(fresh.run("shellFor('devices')"), /data-tp-mode="list"/);
  assert.match(fresh.run("shellFor('devices')"), /data-act="tp-mode" data-mode="map"/);
});

test("the map draws server, online terminals and their mounted outputs", async () => {
  const h = harness();
  await h.load();
  const html = h.run("tpMapMarkup()");
  assert.match(html, /class="tp-server" data-server="yes"/);
  assert.equal((html.match(/class="tp-node"/g) || []).length, 2, "offline terminals are collected outside the map");
  assert.doesNotMatch(html, /阁楼/);
  assert.match(html, /data-node-id="n1"/);
  assert.match(html, /data-key="n1::dac"/, "each output carries the key it is addressed by");
  assert.match(html, /data-node-id="n2"/);
  assert.match(css, /\.tp-node-devs::before/, "outputs hang off their terminal as mounted points");
});

test("the server card can disconnect the output it is streaming through", async () => {
  const h = harness();
  await h.load();
  h.run("PB.deviceKey = 'local::default'; PB.nodeId = 'local'; S.nodes[0].playing = true");
  const live = h.run("tpServerMarkup()");
  assert.match(live, /data-state="playing"[^>]*data-live="yes"/, "a streaming server output is both playing and current");
  assert.match(live, /data-act="play-stop" data-id="local::default"/, "a live server output is stoppable from the map");
  h.run("S.nodes[0].playing = false");
  const idle = h.run("tpServerMarkup()");
  assert.doesNotMatch(idle, /play-stop/, "an idle output has nothing to disconnect");
  assert.match(idle, /data-state="online"/, "pointing at an output is not the same as streaming through it");
});

test("the host card opens in the detail pane like any terminal", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.links = { local: { connected: true, playing: false, power: ["reboot", "suspend"] } };
  await h.run("refreshTopology()");
  assert.match(h.run("tpServerMarkup()"), /data-act="tp-select" data-id="local"/, "the server card is selectable");
  assert.equal(h.run("TOPO.selected"), "", "the map still opens collapsed");
  await h.run("ACT['tp-select']({ id: 'local' })");
  assert.equal(h.run("TOPO.selected"), "local");
  assert.match(h.run("tpServerMarkup()"), /data-selected="yes"/, "the selected host card is highlighted");
  const detail = h.run("tpDetailMarkup()");
  assert.match(detail, /data-act="node-reboot" data-id="local"/);
  assert.match(detail, /data-act="node-suspend" data-id="local"/);
  assert.doesNotMatch(detail, /data-act="node-shutdown"/, "an unadvertised verb gets no button");
  assert.doesNotMatch(detail, /data-act="node-auth"|data-act="node-delete"|data-act="tc-install"/, "agent-only chrome stays off the host");
  assert.equal(h.routes().some(r => /\/power$/.test(r)), false, "the aggregate already carried the verbs");

  h.links = { local: { connected: false, playing: false } };
  await h.run("refreshTopology()");
  assert.doesNotMatch(h.run("tpDetailMarkup()"), /data-act="node-reboot"/, "an offline host loses its buttons with its link");
});

test("node and output state is encoded on the card itself", async () => {
  const h = harness();
  await h.load();
  const html = h.run("tpMapMarkup()");
  assert.match(html, /data-node-id="n1" data-state="playing"/);
  assert.match(html, /data-node-id="n2" data-state="online" data-auth="no"/);
  assert.match(html, /data-node-id="n1"[^>]*data-live="yes"/, "the terminal holding the current output is the live one");
  assert.match(html, /data-device-key="n1::dac" data-state="current"/);
  assert.match(html, /class="tp-dev-key">dac</, "a terminal card labels an output by its hardware part, not by the whole address");
  assert.match(html, /data-device-key="n1::hdmi" data-state="absent"/);
});

test("offline terminals collapse into a tray that reveals them on demand", async () => {
  const h = harness();
  await h.load();
  const closed = h.run("tpOfflineMarkup()");
  assert.match(closed, /1 台终端离线/);
  assert.match(closed, /data-act="tp-offline" aria-expanded="false"/);
  assert.doesNotMatch(closed, /阁楼/, "a collapsed tray hides the chips");
  const open = h.run("TOPO.offline = true; tpOfflineMarkup()");
  assert.match(open, /class="tp-offchip" data-act="tp-select" data-id="n3"/);
  assert.match(open, /阁楼/);
  assert.match(open, /aria-expanded="true"/);
});

test("the host card folds its outputs into a list that opens on demand and survives reloads", async () => {
  const h = harness();
  await h.load();
  const closed = h.run("tpServerMarkup()");
  assert.match(closed, /data-act="tp-server-devs" aria-expanded="false">展开输出</, "the folded card offers to open the list");
  assert.match(closed, /1 个输出/);
  assert.doesNotMatch(closed, /data-device-key="local::default"/, "a folded card hides the output rows");
  assert.doesNotMatch(closed, /class="tp-dev tp-chip"/, "the chip row is gone");
  h.run("ACT['tp-server-devs']()");
  assert.equal(h.run("TOPO.serverOpen"), true);
  assert.equal(h.storage["zephyr-topology-server-outputs"], "1", "the choice survives a reload");
  assert.match(h.parts.map.innerHTML, /<div class="tp-node-devs"><span class="lbl">输出设备<\/span><div class="tp-dev" data-device-key="local::default"/, "the opened list reuses the terminal output rows");
  assert.match(h.parts.map.innerHTML, /data-act="tp-server-devs" aria-expanded="true">收起输出</);
  h.run("ACT['tp-server-devs']()");
  assert.equal(h.storage["zephyr-topology-server-outputs"], "0");
  assert.doesNotMatch(h.parts.map.innerHTML, /data-device-key="local::default"/);
  const fresh = harness({ storage: { "zephyr-topology-server-outputs": "1" } });
  assert.equal(fresh.run("TOPO.serverOpen"), true, "a returning user keeps the fold they left");
});

test("toggling the host output fold re-measures the links against the new card height", async () => {
  const h = harness();
  await h.load();
  const card = element({ dataset: { state: "ready", link: "local" }, rect: { left: 40, top: 220, width: 120, height: 60 } });
  h.parts.stage.all[".tp-node[data-link]"] = [card];
  h.parts.svg.dataset.markup = "stale";
  h.parts.svg.innerHTML = "";
  h.run("ACT['tp-server-devs']()");
  assert.match(h.parts.svg.innerHTML, /class="tp-link tp-flow" d="M 300 52 C 300 136 100 136 100 220"/, "opening the output list redraws the links right away");
  h.parts.svg.innerHTML = "";
  h.parts.svg.dataset.markup = "stale";
  h.run("ACT['tp-server-devs']()");
  assert.match(h.parts.svg.innerHTML, /class="tp-link tp-flow" d="M 300 52 C 300 136 100 136 100 220"/, "closing the output list redraws them too");
});

test("a live host output stays reachable while the rest of the fold stays closed", async () => {
  const h = harness();
  await h.load();
  h.run("S.nodeDevs.local.push({ node_id: 'local', hw: 'hw:0,3', name: 'HDMI 输出', enabled: true, present: true, online: true })");
  h.run("PB.deviceKey = 'local::default'; PB.nodeId = 'local'; S.nodes[0].playing = true");
  const live = h.run("tpServerMarkup()");
  assert.match(live, /data-device-key="local::default"/, "the output carrying the sound must stay stoppable");
  assert.doesNotMatch(live, /data-device-key="local::hw:0,3"/, "the idle drivers stay folded even while the host plays");
  assert.match(live, /data-act="tp-server-devs" aria-expanded="false">展开输出</, "a live card keeps its fold control");
  h.run("ACT['tp-server-devs']()");
  assert.match(h.parts.map.innerHTML, /data-device-key="local::hw:0,3"/, "opening the fold lists every host output");
  assert.match(h.parts.map.innerHTML, /data-act="tp-server-devs" aria-expanded="true">收起输出</);
});

test("the host row is named in the page language instead of the alias stored on it", async () => {
  const h = harness();
  await h.load();
  assert.match(h.run("tpServerMarkup()"), /<span>本机音频<\/span>/, "the untouched host row reads 本机音频");
  h.run("S.nodes[0].alias = '服务端本机音频'");
  assert.match(h.run("tpServerMarkup()"), /<span>本机音频<\/span>/, "a row written under the older default is not re-labelled in Chinese only");
  h.run("I18n.setPreference('zh-TW')");
  assert.match(h.run("tpServerMarkup()"), /<span>本機音訊<\/span>/);
  h.run("I18n.setPreference('en')");
  assert.match(h.run("tpServerMarkup()"), /<span>Local audio<\/span>/, "and in English");
  assert.match(h.run("TOPO.selected = 'local'; tpDetailMarkup()"), /<h2>[\s\S]*?Local audio/, "the detail head follows the same wording");
  h.run("S.nodes[0].alias = '录音室'");
  assert.match(h.run("tpServerMarkup()"), /<span>录音室<\/span>/, "a name the operator typed wins over the default label");
  assert.match(h.run("TOPO.selected = 'local'; tpDetailMarkup()"), /<h2>[\s\S]*?录音室/);
});

test("discovered terminals await approval inside the map, reusing the workspace actions", async () => {
  const h = harness();
  h.authenticated = true;
  h.agents = [{ id: "found-1", ip: "10.0.0.55", arch: "arm64", version: "0.89", fingerprint: "aabb" }];
  await h.load();
  const html = h.run("tpMapMarkup()");
  assert.match(html, /class="tp-pending"/);
  assert.match(html, /data-tp-kind="pending"/, "pending terminals are cards outside the ring");
  assert.match(html, /待确认 · 1/);
  assert.match(html, /aabb/, "the fingerprint prefix distinguishes two cards with the same address");
  assert.doesNotMatch(html, /tp-pending-row/, "the list form is gone");
  assert.match(html, /data-act="tc-discovery-claim"/);
  assert.match(html, /data-act="tc-discovery-ignore"/);
  assert.match(html, /10\.0\.0\.55/);
  h.authenticated = false;
  h.agents = [];
  await h.run("refreshTerminalCenter()");
  assert.doesNotMatch(h.run("tpMapMarkup()"), /tp-pending/, "read-only sessions have nothing to approve");
});

test("the aggregate carries the map in one request", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.calls.length = 0;
  await h.run("refreshTopology()");
  assert.ok(h.routes().includes("GET /topology"), "one read for the fleet");
  assert.deepEqual(h.routes().filter(r => r === "GET /nodes" || /\/devices$/.test(r)), [], "the aggregate replaces the fleet list and every per-node output read");
  assert.equal(h.run("Object.keys(S.nodeDevs).sort().join(',')"), "local,n1,n2,n3");
  assert.equal(h.run("S.nodes.map(n => n.node_id).join(',')"), "local,n1,n2,n3");
  assert.equal(h.run("S.nodes.some(n => 'devices' in n || 'link' in n)"), false, "the aggregate's extra keys stay out of the node rows");
  assert.equal(h.run("tpDeviceState(S.nodes[1], { hw: 'dac', enabled: true, present: true, online: true }, 'n1::dac')"), "current", "the player bar still wins over the link row");
  h.links = { local: { connected: true, playing: false, power: ["reboot", "suspend"] } };
  await h.run("refreshTopology()");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(S.nodePower)")), { local: ["reboot", "suspend"] }, "the link row carries the verbs, so the map needs no extra read");
  h.links = { n1: { connected: true, playing: true, device_key: "n1::hdmi", state: "playing" } };
  h.run("S.nodePlay = {}; PB.deviceKey = ''");
  await h.run("refreshTopology()");
  assert.equal(h.run("tpDeviceState(S.nodes[1], { hw: 'hdmi', enabled: true, present: true, online: true }, 'n1::hdmi')"), "live", "the link row says which output carries the sound");
  assert.equal(h.run("tpDeviceState(S.nodes[1], { hw: 'dac', enabled: true, present: true, online: true }, 'n1::dac')"), "ready");
});

test("an aggregate the session cannot read falls back to the per-node path", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.topologyStatus = 403;
  h.calls.length = 0;
  await h.run("refreshTopology()");
  assert.ok(h.routes().includes("GET /nodes"), "a paired session keeps the map from the endpoints it can use");
  assert.ok(h.routes().includes("GET /nodes/n1/devices"));
  assert.equal(h.run("TOPO.fail"), "", "a tier difference is not an error to show");
  h.topologyStatus = 500;
  h.calls.length = 0;
  await h.run("refreshTopology()");
  assert.match(h.run("TOPO.fail"), /topology 500/);
  assert.match(h.run("tpMapMarkup()"), /class="tp-fail"/, "a real failure is named, never silent");
});

test("discovery, grants and network outputs ride the repaint cycle on a fifteen second clock", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.agents = [{ id: "found-1", ip: "10.0.0.55" }];
  h.grants = [{ id: "g1", label: "手机", ip: "10.0.0.31", created_at: 1 }];
  const count = route => h.routes().filter(r => r === route).length;
  await h.run("refreshTopology()");
  assert.equal(count("GET /discovery/agents"), 1, "every slow layer loads on the first round");
  assert.equal(count("GET /play/grants"), 1);
  assert.equal(count("GET /devices/network"), 1);
  await h.run("refreshTopology()");
  assert.equal(count("GET /discovery/agents"), 1, "a four second repaint is not a four second discovery poll");
  assert.equal(count("GET /play/grants"), 1);
  assert.equal(count("GET /devices/network"), 1);
  await h.run("ACT['tp-refresh']()");
  assert.equal(count("GET /discovery/agents"), 2, "an explicit refresh forces every clock");
  assert.equal(count("GET /play/grants"), 2);
  assert.equal(count("GET /devices/network"), 2);
  h.calls.length = 0;
  h.authenticated = false;
  await h.run("TOPO.discoveryAt = 0; TOPO.controllerAt = 0; TOPO.networkAt = 0; refreshTopology()");
  assert.deepEqual(h.routes().filter(r => r === "GET /discovery/agents" || r === "GET /play/grants" || r === "GET /devices/network"), [], "read-only sessions request no slow layer");
});

test("authorized controllers are cards with a detail and a revoke, never a link", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.grants = [{ id: "g1", label: "客厅手机", ip: "10.0.0.31", created_at: 1, last_used_at: 0 }];
  await h.run("refreshTopology()");
  const html = h.run("tpMapMarkup()");
  assert.match(html, /data-tp-kind="controller"/);
  assert.match(html, /客厅手机/);
  assert.match(html, /data-act="tp-ctrl" data-id="g1"/);
  assert.doesNotMatch(html, /data-grant-id="g1"[^>]*data-link/, "a controller is not wired into the audio chain");
  await h.run("ACT['tp-ctrl']({ id: 'g1' })");
  const detail = h.run("tpDetailMarkup()");
  assert.match(detail, /data-act="tp-grant-revoke" data-id="g1"/);
  assert.match(detail, /10\.0\.0\.31/);
  assert.match(detail, /尚未使用/);
  h.calls.length = 0;
  await h.run("ACT['tp-grant-revoke']({ id: 'g1' })");
  assert.deepEqual(h.routes(), ["GET /settings/session", "DELETE /play/grants/g1", "GET /play/grants"], "revoking refreshes the grant layer only");
  assert.match(JSON.stringify(h.actions), /已撤销该控制器的播放授权/);
  assert.doesNotMatch(h.run("tpMapMarkup()"), /tp-cards/, "the revoked controller leaves the map");
});

test("online network outputs join the map exactly once and leave when they go offline", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  // The speaker is a host device row today; the network layer must take over its single showing.
  h.devices.local.push({ node_id: "local", hw: "airplay:aa:bb:cc", name: "客厅音箱", enabled: true, present: true, online: true });
  const row = over => Object.assign({ registered: true, enabled: true, online: true }, over);
  h.net = [
    row({ kind: "dlna", node_id: "dlna-1", hw: "render", id: "uuid:1", name: "书房渲染器", address: "10.0.0.77", device_key: "dlna-1::render" }),
    row({ kind: "airplay", node_id: "local", hw: "airplay:aa:bb:cc", id: "ap1", name: "客厅音箱", address: "10.0.0.88", device_key: "local::airplay:aa:bb:cc", enabled: false }),
    row({ kind: "dlna", node_id: "dlna-2", hw: "render", id: "uuid:2", name: "离线渲染器", address: "10.0.0.99", device_key: "dlna-2::render", online: false })
  ];
  await h.run("refreshTopology()");
  const html = h.run("tpMapMarkup()");
  assert.match(html, /网络播放设备 · 2/, "the layer counts the online rows only");
  assert.match(html, /data-tp-kind="netdev" data-net-kind="dlna" data-device-key="dlna-1::render" data-enabled="yes"/);
  assert.match(html, /data-device-key="local::airplay:aa:bb:cc" data-enabled="no"/);
  assert.match(html, /未启用/, "a registered-but-disabled output says so instead of offering itself");
  assert.doesNotMatch(html, /离线渲染器/, "a renderer that stopped answering never reaches the map");
  const picks = [...html.matchAll(/data-act="pb-device-pick" data-device-key="([^"]+)"/g)].map(m => m[1]);
  assert.ok(picks.includes("dlna-1::render"), "the enabled online renderer offers itself as an output");
  assert.deepEqual(picks.filter(k => k.startsWith("local::airplay")), [], "a registered-but-disabled output does not");
  await h.run("TOPO.serverOpen = true");
  const server = h.run("tpServerMarkup()");
  assert.doesNotMatch(server, /airplay:aa:bb:cc/, "the speaker shown by the network layer is not repeated under the host");
  assert.match(server, /1 个输出/, "the host's own output count keeps the local card and drops the speaker");
  h.net[0].online = false;
  await h.run("tpLoadNetwork(true)");
  assert.doesNotMatch(h.run("tpMapMarkup()"), /书房渲染器/, "the forced read the device-events channel triggers removes the card");
  h.calls.length = 0;
  await h.run("refreshTopology()");
  assert.deepEqual(h.routes().filter(r => r === "GET /devices/network"), [], "the throttled clock does not re-read between events");
});

test("a refused grants layer is dropped whole, including its selection", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.grants = [{ id: "g1", label: "客厅手机", ip: "10.0.0.31" }];
  await h.run("refreshTopology()");
  assert.match(h.run("tpMapMarkup()"), /data-tp-kind="controller"/);
  await h.run("ACT['tp-ctrl']({ id: 'g1' })");
  h.grantsStatus = 403;
  await h.run("TOPO.controllerAt = 0; tpLoadControllers(true)");
  assert.equal(h.run("TOPO.controllerBlocked"), true);
  assert.equal(h.run("TOPO.controller"), "");
  assert.doesNotMatch(h.run("tpMapMarkup()"), /data-tp-kind="controller"/, "403 removes the layer, not just its cards");
  assert.match(h.run("tpDetailMarkup()"), /选择一个终端/);
  h.calls.length = 0;
  await h.run("refreshTopology()");
  assert.deepEqual(h.routes().filter(r => r === "GET /play/grants"), [], "a blocked layer is not retried every round");
});

test("idle links are opt-in, static and remembered", async () => {
  const h = harness();
  await h.load();
  const card = element({ rect: { left: 0, top: 90, width: 280, height: 180 }, dataset: { state: "online" } });
  const ready = element({ rect: { left: 40, top: 200, width: 180, height: 26 } });
  h.parts.stage.all = { ".tp-node[data-link]": [card], '.tp-node .tp-dev[data-state="ready"]': [ready] };
  h.run("tpDrawLinks(tpRoot())");
  assert.equal((h.parts.svg.innerHTML.match(/<path/g) || []).length, 1, "off by default, a ready output draws nothing");
  h.run("ACT['tp-idle']()");
  assert.equal(h.root.dataset.tpIdle, "yes");
  assert.equal(h.storage["zephyr-topology-idle-links"], "1", "the choice outlives the page");
  h.run("tpDrawLinks(tpRoot())");
  const paths = h.parts.svg.innerHTML;
  assert.equal((paths.match(/<path/g) || []).length, 2);
  assert.match(paths, /class="tp-link tp-link-idle" d=/, "one static hairline, no flow animation");
  assert.match(h.run("TOPO.idle = true; shellTopology()"), /data-tp-idle="yes"/, "the shell starts from the stored preference");
  h.run("ACT['tp-idle']()");
  assert.equal(h.root.dataset.tpIdle, "no");
  assert.equal(h.storage["zephyr-topology-idle-links"], "0");
});

test("a write to a pending card refreshes only what it changed", async () => {
  const h = harness();
  h.authenticated = true;
  h.fix();
  h.nodes = [{ node_id: "local", alias: "", local: true, status: "online", authorized: true }];
  h.devices = { local: [] };
  h.agents = [{ id: "found-1", ip: "10.0.0.55" }, { id: "found-2", ip: "10.0.0.56" }];
  await h.run("refreshTopology()");
  const started = h.run("tpMapMarkup()");
  assert.match(started, /尚无终端/, "an empty fleet says so");
  assert.match(started, /10\.0\.0\.55/, "and still offers the terminals it found");
  h.calls.length = 0;
  await h.run("ACT['tc-discovery-ignore']({ id: 'found-1' })");
  assert.deepEqual(h.routes(), ["GET /settings/session", "POST /discovery/agents/found-1/ignore"], "ignoring is one write and no re-read");
  const left = h.run("tpMapMarkup()");
  assert.doesNotMatch(left, /10\.0\.0\.55/, "the card leaves the map without waiting for the next round");
  assert.match(left, /10\.0\.0\.56/);
  assert.match(left, /待确认 · 1/);
  h.calls.length = 0;
  await h.run("ACT['tc-discovery-claim']({ id: 'found-2' })");
  assert.ok(h.routes().includes("POST /discovery/agents/found-2/claim"));
  assert.equal(h.routes().filter(r => r === "GET /topology").length, 1, "a claim re-reads the map once, through the aggregate");
  assert.deepEqual(h.routes().filter(r => /\/devices$/.test(r)), [], "the write does not fall back to per-node reads");
});

test("empty and filtered maps both point at adding a terminal", async () => {
  const h = harness();
  h.nodes = [{ node_id: "local", alias: "", local: true, status: "online", authorized: true }];
  h.devices = { local: [] };
  await h.run("refreshTerminalCenter()");
  const html = h.run("tpMapMarkup()");
  assert.match(html, /class="tp-empty"/);
  assert.match(html, /尚无终端/);
  assert.match(html, /data-act="wz-open"/);
  const filtered = h.run(`S.nodes.push({ node_id: 'n9', alias: '车库', status: 'offline', authorized: true }); S.search = '不存在'; tpMapMarkup()`);
  assert.match(filtered, /没有匹配的终端/);
});

test("the detail panel reuses the drawer body and offers the same actions", async () => {
  const h = harness();
  await h.load();
  h.run("TOPO.selected = 'n1'");
  const html = h.run("tpDetailMarkup()");
  assert.match(html, /class="tp-detail-head"/);
  assert.match(html, /data-act="node-open"/);
  assert.match(html, /data-act="tp-cast"/);
  assert.match(html, /data-act="play-stop" data-id="n1::dac"/, "a playing output can be disconnected from the map");
  assert.match(html, /客厅/, "the node's own fields come from the existing drawer body");
  assert.match(css, /\.tp-detail \.tc-tabs \{ display: none; \}/, "the panel shows the overview slice only");
  assert.match(h.run("TOPO.selected = ''; tpDetailMarkup()"), /class="tp-empty"/);
});

test("quick actions stay on the endpoints the workspace already uses", async () => {
  const h = harness();
  await h.load();
  h.calls.length = 0;
  await h.run("ACT['tp-select']({ id: 'n1' })");
  await h.run("ACT['tp-refresh']()");
  await h.run("ACT['tp-offline']()");
  await h.run("ACT['tp-mode']({ mode: 'list' })");
  await h.run("ACT['tp-mode']({ mode: 'map' })");
  for (const route of h.routes()) assert.match(route, KNOWN, "the topology must not widen the API surface");
  assert.deepEqual(h.selects, [], "painting alone never re-selects an output");
});

test("casting from the map picks the output then opens its player", async () => {
  const h = harness();
  await h.load();
  await h.run("ACT['tp-cast']({ id: 'n1' })");
  assert.deepEqual(h.selects, [], "the current output needs no second selection");
  assert.deepEqual(h.players, ["n1::dac"]);
  await h.run("ACT['tp-cast']({ id: 'n2' })");
  assert.deepEqual(h.selects, ["n2::usb"], "a terminal that is not the current output is selected first");
  assert.deepEqual(h.players, ["n1::dac", "n2::usb"]);
  await h.run("ACT['tp-cast']({ id: 'n3' })");
  assert.match(JSON.stringify(h.actions), /无输出设备/);
});

test("toggling the view mode repaints the map and leaves the workspace mounted", async () => {
  const h = harness();
  await h.load();
  h.parts.map.innerHTML = "";
  h.parts.map.dataset.markup = "";
  h.run("ACT['tp-mode']({ mode: 'list' })");
  assert.equal(h.root.dataset.tpMode, "list");
  assert.equal(h.parts.map.innerHTML, "", "list mode does not repaint a hidden map");
  h.run("ACT['tp-mode']({ mode: 'map' })");
  assert.equal(h.root.dataset.tpMode, "map");
  assert.match(h.parts.map.innerHTML, /class="tp-server"/);
  assert.ok(h.elements.get("#terminal-center"), "the workspace element is never unmounted");
});

test("the list view keeps playback devices folded until a row is opened by hand", async () => {
  const h = harness();
  await h.load();
  assert.deepEqual(Array.from(h.run("TC.expanded")), [], "the map never needs the row strips");
  h.run("ACT['tp-mode']({ mode: 'list' })");
  assert.deepEqual(Array.from(h.run("TC.expanded")), [], "entering the list does not unfold every row");
  const folded = h.run("S.nodes.map(n => nodeRow(n)).join('')");
  assert.doesNotMatch(folded, /aria-expanded="true"/, "every playback device table starts folded");
  assert.doesNotMatch(folded, /tc-dev-row/);
  assert.match(folded, /data-act="tc-dev-expand" data-id="n1" aria-expanded="false"/);
  await h.run("ACT['tc-dev-expand']({ id: 'n1' })");
  assert.equal(h.run("TC.expanded.has('n1')"), true);
  assert.equal(h.run("TC.expanded.size"), 1, "opening one row leaves the other rows folded");
  const opened = h.run("nodeRow(S.nodes.find(n => n.node_id === 'n1'))");
  assert.match(opened, /aria-expanded="true"/);
  assert.match(opened, /tc-dev-row/);
  await h.run("refreshDevicesView()");
  assert.equal(h.run("TC.expanded.has('n1')"), true, "a poll leaves the manually opened row open");
  assert.equal(h.run("TC.expanded.size"), 1, "a poll does not reopen rows the user left folded");
  await h.run("ACT['tc-dev-expand']({ id: 'n1' })");
  await h.run("refreshDevicesView()");
  assert.equal(h.run("TC.expanded.has('n1')"), false, "collapsing a row by hand is not undone by the next poll");
  assert.deepEqual(Array.from(h.run("TC.expanded")), [], "no row is reopened by a poll");
  h.run("ACT['tp-mode']({ mode: 'map' })");
  h.run("ACT['tp-mode']({ mode: 'list' })");
  assert.deepEqual(Array.from(h.run("TC.expanded")), [], "entering the list again stays folded");
});

test("a narrow screen gets the tree: terminals fold open and an output opens the bottom sheet", async () => {
  const h = harness();
  await h.load();
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /data-open="yes"/, "a wide screen always shows the outputs");
  h.run('window.matchMedia = q => ({ matches: String(q).includes("720px") });');
  const folded = h.run("tpNodeMarkup(S.nodes[1])");
  assert.match(folded, /data-open="no"/);
  assert.match(folded, /aria-expanded="false"/, "the fold is announced to screen readers");
  assert.match(folded, /class="tp-node-fold"/);
  assert.equal(h.root.dataset.tpSheet, "no", "nothing is open until the user taps an output");
  await h.run("ACT['tp-select']({ id: 'n1' })");
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /data-open="yes"/, "the first tap on a terminal is its fold");
  await h.run("ACT['tp-select']({ id: 'n1', key: 'n1::dac' })");
  assert.equal(h.root.dataset.tpSheet, "yes");
  assert.match(h.run("tpDetailMarkup()"), /data-act="tp-close"/, "the sheet carries its own dismiss control");
  await h.run("ACT['tp-close']()");
  assert.equal(h.root.dataset.tpSheet, "no");
  assert.equal(h.run("TOPO.device"), "");
  assert.equal(h.run("TOPO.selected"), "", "the dismiss restores the whole expanded state, not only the sheet");
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /data-open="yes"/, "the output list does not fold away under the sheet");
});

test("every way out of the expanded detail restores the pane, the sheet and the highlight", async () => {
  const h = harness();
  await h.load();
  h.run("TOPO.mode = 'map'; paintTopology()");
  const tap = (matched) => (h.listeners.click || []).forEach(fn => fn({ target: { closest: sel => (matched.includes(sel) ? {} : null) } }));

  // The reported bug: opening a terminal filled the panel from TOPO.selected, while the X cleared
  // only TOPO.device, so nothing on a wide screen could empty it again.
  await h.run("ACT['tp-select']({ id: 'n1' })");
  assert.equal(h.run("TOPO.selected"), "n1");
  assert.doesNotMatch(h.run("tpDetailMarkup()"), /class="tp-empty"/, "the node detail is expanded");
  await h.run("ACT['tp-close']()");
  assert.equal(h.run("TOPO.selected"), "", "the X releases the pane's own state");
  assert.equal(h.run("TOPO.device"), "");
  assert.equal(h.run("TOPO.controller"), "");
  assert.equal(h.root.dataset.tpSheet, "no");
  assert.match(h.run("tpDetailMarkup()"), /class="tp-empty"/, "and the panel is empty again");
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /data-selected="no"/, "the node stops being highlighted");
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /aria-pressed="false"/, "announced to screen readers too");

  // Opening an output and tapping the same output again closes it.
  await h.run("ACT['tp-select']({ id: 'n1', key: 'n1::dac' })");
  assert.equal(h.root.dataset.tpSheet, "yes");
  await h.run("ACT['tp-select']({ id: 'n1', key: 'n1::dac' })");
  assert.equal(h.run("TOPO.device"), "", "a second tap on the same output is the way back down");
  assert.equal(h.root.dataset.tpSheet, "no");
  assert.match(h.run("tpDetailMarkup()"), /class="tp-empty"/);

  // A tap on the node title still toggles, and a tap on the grant layer closes over the node.
  await h.run("ACT['tp-select']({ id: 'n1' }); ACT['tp-select']({ id: 'n1' })");
  assert.equal(h.run("TOPO.selected"), "");
  h.run("TOPO.controller = 'g1'");
  await h.run("ACT['tp-select']({ id: 'n1' })");
  assert.equal(h.run("TOPO.controller"), "", "the expanded state cannot belong to two things at once");

  // Escape reaches the map because it is part of the page, not a layer.
  await h.run("ACT['tp-select']({ id: 'n1' })");
  h.run("onKey({ key: 'Escape' })");
  assert.equal(h.run("TOPO.selected"), "", "Escape closes the expanded detail");
  assert.match(h.run("tpDetailMarkup()"), /class="tp-empty"/);
  h.run("onKey({ key: 'Escape' })");
  assert.equal(h.run("tpExpanded()"), false, "an already closed map swallows nothing");

  // Tapping empty canvas closes; a tap that already hit a control is left to that control.
  await h.run("ACT['tp-select']({ id: 'n1' })");
  tap([".tp-map"]);
  assert.equal(h.run("TOPO.selected"), "", "empty canvas is a way out");
  await h.run("ACT['tp-select']({ id: 'n1' })");
  tap([".tp-map", "[data-act]"]);
  assert.equal(h.run("TOPO.selected"), "n1", "one click is handled once");
  assert.equal(h.run("TOPO.selected"), "n1", "the panel is still open from the previous step");
  tap([".tp-map", ".tp-detail"]);
  assert.equal(h.run("TOPO.selected"), "n1", "a tap inside the open panel keeps it open");
});

test("terminal and output labels are escaped and management stays out of a non-admin session", async () => {
  const h = harness();
  h.authenticated = false;
  await h.load();
  h.run(`S.nodes[1].alias = '<img src=x onerror=alert(1)>';
    S.nodes[1].group = '<script>bad()</script>';
    S.nodeDevs.n1[0].name = '<b>bold</b> DAC';
    TC.discovery.items = [{ id: 'd1', ip: '<img src=x onerror=alert(1)>', fingerprint: 'aa' }];`);
  const html = h.run("tpMapMarkup()");
  assert.doesNotMatch(html, /<img src=x/, "a hostile alias never becomes markup");
  assert.doesNotMatch(html, /<script>bad/, "a hostile group label never becomes markup");
  assert.ok(html.includes("&lt;img src=x onerror=alert(1)&gt;"), "the label is still shown, as text");
  assert.ok(html.includes("&lt;b&gt;bold&lt;/b&gt; DAC"), "output names go through the same escape");
  assert.doesNotMatch(html, /data-act="tc-discovery-claim"|data-act="tc-discovery-ignore"/, "a phone session sees no claiming buttons");
  assert.equal(h.routes().filter(r => r.startsWith("POST") || r.startsWith("DELETE")).length, 0);
});

test("the audio chain is one bezier per visible terminal, animated only when motion is allowed", async () => {
  const h = harness();
  await h.load();
  const card = (state, rect, live) => element({ rect, dataset: Object.assign({ state }, live ? { live: "yes" } : {}) });
  h.parts.stage.all = { ".tp-node[data-link]": [card("playing", { left: 0, top: 90, width: 280, height: 180 }, true), card("online", { left: 320, top: 90, width: 280, height: 180 })] };
  h.run("tpDrawLinks(tpRoot())");
  const paths = h.parts.svg.innerHTML;
  assert.equal((paths.match(/<path/g) || []).length, 2);
  assert.match(paths, /class="tp-link tp-link-live tp-flow"/);
  assert.match(paths, /C /, "links are cubic curves, not straight strokes");
  assert.equal(h.parts.svg.attrs.viewBox, "0 0 640 480");
  h.reduceMotion = true;
  h.run("tpDrawLinks(tpRoot())");
  assert.doesNotMatch(h.parts.svg.innerHTML, /tp-flow/, "reduced motion keeps the colour but drops the flow animation");
  h.reduceMotion = false;
  h.parts.stage.rect = { left: 0, top: 0, width: 0, height: 0 };
  h.run("tpDrawLinks(tpRoot())");
  assert.equal(h.parts.svg.innerHTML, "", "a collapsed stage draws nothing");
});

test("a poll that only ticks the heartbeat reuses the cards and patches the counter in place", async () => {
  const h = harness();
  await h.load();
  assert.match(h.run("tpNodeMarkup(S.nodes[1])"), /class="tp-ago" data-ago="\d+"/, "the counter is a slot, not markup text");
  const first = h.parts.map.innerHTML;
  assert.ok(first.length);
  h.parts.map.innerHTML = "sentinel";
  await h.run("paintTopology()");
  assert.equal(h.parts.map.innerHTML, "sentinel", "the 4 s cycle must not rebuild cards whose state is unchanged");
  const ago = String(Math.floor(Date.now() / 1000) - 20);
  const cell = element({ dataset: { ago } });
  const blank = element({ dataset: { ago: "" } });
  h.root.all = { "[data-ago]": [cell, blank] };
  h.run("paintTopology()");
  assert.equal(cell.textContent, h.run("tcAgo(" + ago + ")"));
  assert.equal(blank.textContent, "", "an unreported terminal is left with the fallback already in its markup");
});

test("a poll that changes nothing does not restart the link animation", async () => {
  const h = harness();
  await h.load();
  const card = (state, rect) => element({ rect, dataset: { state } });
  h.parts.stage.all = { ".tp-node[data-link]": [card("online", { left: 320, top: 90, width: 280, height: 180 })] };
  h.run("tpDrawLinks(tpRoot())");
  assert.equal((h.parts.svg.innerHTML.match(/<path/g) || []).length, 1);
  h.parts.svg.innerHTML = "sentinel";
  h.run("tpDrawLinks(tpRoot())");
  assert.equal(h.parts.svg.innerHTML, "sentinel", "identical geometry is never re-assigned, so the dash phase survives the 4 s cycle");
  h.parts.stage.all = { ".tp-node[data-link]": [card("online", { left: 120, top: 90, width: 280, height: 180 })] };
  h.run("tpDrawLinks(tpRoot())");
  assert.match(h.parts.svg.innerHTML, /<path/, "moved cards are reconnected");
});

test("the device list drives the controller card and the map does not", async () => {
  const h = harness();
  await h.load();
  // play-access.js is not part of this harness, so the card is stubbed at its own entry point:
  // what matters here is which clock asks it to read.
  h.run("authCalls=[]; refreshPlayAuth=force=>{authCalls.push(force);return null}");
  h.run("TOPO.mode='list'");
  await h.run("refreshDevicesView()");
  assert.equal(h.run("JSON.stringify(authCalls)"), "[false]", "the device poll asks once on the card's own clock");
  h.run("authCalls=[]");
  await h.run("ACT['tp-refresh']()");
  assert.ok(h.run("authCalls").includes(true), "the bar's refresh steps outside that throttle");
  h.run("authCalls=[]; tpSetMode('map')");
  await h.run("refreshDevicesView()");
  assert.equal(h.run("authCalls.length"), 0, "the map keeps its own controller layer");
  h.run("authCalls=[]");
  h.run("ACT['tp-mode']({ mode: 'list' })");
  assert.equal(h.run("JSON.stringify(authCalls)"), "[true]", "entering the list reads the grants at once");
});

test("painting the topology is scoped to the devices view and to map mode", async () => {
  const h = harness();
  await h.load();
  h.parts.map.dataset.markup = "sentinel";
  h.run("S.view = 'overview'; paintTopology(); S.view = 'devices'");
  assert.equal(h.parts.map.dataset.markup, "sentinel", "a hidden page is not repainted");
  h.run("TOPO.mode = 'list'; paintTopology(); TOPO.mode = 'map'");
  assert.equal(h.parts.map.dataset.markup, "sentinel", "list mode leaves the map markup alone");
});

test("the map repaints its own chrome when the language changes", () => {
  const h = harness();
  const subscribed = (h.listeners["language-changed"] || []).filter(fn => String(fn).includes("paintTopology"));
  assert.equal(subscribed.length, 1, "topology registers exactly one locale listener");
  h.parts.bar.innerHTML = "";
  subscribed[0]();
  assert.match(h.parts.bar.innerHTML, /设备拓扑/);
  h.run("I18n.setPreference('en')");
  subscribed[0]();
  assert.match(h.parts.bar.innerHTML, /Device topology/);
  h.run("I18n.setPreference('zh-CN'); S.view = 'overview'");
  h.parts.bar.innerHTML = "";
  subscribed[0]();
  assert.equal(h.parts.bar.innerHTML, "", "a locale change must not repaint a hidden page");
  h.run("S.view = 'devices'");
});

test("selecting a terminal reads its output states once without new polling", async () => {
  const h = harness();
  await h.load();
  h.calls.length = 0;
  await h.run("ACT['tp-select']({ id: 'n1' })");
  assert.deepEqual(h.routes().filter(r => r.includes("/play?")), ["GET /nodes/n1/play?device_key=n1%3A%3Adac"], "only playable outputs are queried, addressed exactly as the drawer does");
  h.calls.length = 0;
  h.run("paintTopology(); paintTopology()");
  assert.deepEqual(h.routes().filter(r => r.includes("/play?")), [], "repainting must not re-read the same states");
});

test("the stylesheet adds no literal colours and stays on shared variables", () => {
  assert.equal((css.match(/#[0-9a-fA-F]{3,8}\b/g) || []).length, 0);
  assert.ok((css.match(/rgba?\(/g) || []).length > 0);
  assert.doesNotMatch(css, /rgba?\(\s*#/, "translucent layers use the variable rgb forms");
  assert.match(css, /@media \(prefers-reduced-motion: reduce\)/);
  assert.match(css, /@media \(max-width: 720px\)/, "narrow screens keep the chooser until the touch layout lands");
});

test("the module ships in the lazy terminal bundle and stays precached", () => {
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  const manifest = app.match(/const LAZY_BUNDLES = \{[\s\S]*?\};/);
  assert.ok(manifest, "app.js must own the lazy bundle manifest");
  assert.ok(manifest[0].includes('"/topology.css"') && manifest[0].includes('"/topology.js"'));
  assert.ok(manifest[0].indexOf('"/terminal-center.js"') < manifest[0].indexOf('"/topology.js"'), "topology loads after its host workspace");
  assert.ok(manifest[0].indexOf('"/topology.css"') < manifest[0].indexOf('"/topology.js"'), "the stylesheet lands before its script");
  const html = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(!html.includes('href="/topology.css"') && !html.includes('src="/topology.js"'), "阶段 D2b: the shell no longer references topology synchronously");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.ok(sw.includes('"/topology.js"') && sw.includes('"/topology.css"'), "both assets stay precached for the offline lazy load");
  assert.match(script, /^"use strict";/m);
});
