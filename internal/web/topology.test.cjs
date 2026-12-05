"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");

const css = fs.readFileSync(path.join(assets, "topology.css"), "utf8");
const script = fs.readFileSync(path.join(assets, "topology.js"), "utf8");
// Only the reads the workspace already performs; the topology must not widen the surface.
const KNOWN = /^GET (\/nodes|\/nodes\/[^/]+|\/nodes\/[^/]+\/(apps|commands|devices|local\/api\/status|play)|\/jobs|\/rollouts|\/license|\/settings\/session|\/update\/fleet|\/discovery\/agents|\/health)(\?\S*)?$/;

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

function harness() {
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
  const h = { elements, parts, root, calls: [], timers: [], nodes: [], jobs: [], rollouts: [], commands: {}, apps: {}, devices: {}, statuses: {}, agents: [], authenticated: false, actions: [], listeners: {}, reduceMotion: false, selects: [], players: [] };
  const on = (type, fn) => { (h.listeners[type] = h.listeners[type] || []).push(fn); };
  const context = {
    console, URL, URLSearchParams, AbortController, setTimeout: fn => { h.timers.push(fn); return 1; }, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    document: { hidden: false, activeElement: null, addEventListener: on, getElementById: () => null, querySelector: sel => elements.get(sel) || null, querySelectorAll: () => [] },
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    matchMedia: query => ({ matches: String(query).includes("reduced-motion") ? h.reduceMotion : false }),
    settingsAdmin: () => h.authenticated,
    experienceSessionChanged: () => {},
    __api: async (method, route, body) => {
      h.calls.push({ method, route, body });
      assert.equal(method, "GET");
      if (route === "/nodes") return h.nodes;
      if (route === "/discovery/agents") return h.agents;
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
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-errors.js", "app.js", "controller.js"]) vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context);
  vm.runInContext(fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8"), context);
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

test("the devices page mounts the topology above the two halves it replaces", async () => {
  const h = harness();
  const shell = h.run("shellFor('devices')");
  assert.match(shell, /class="tp-root" data-tp-mode=/, "the map renders first");
  assert.ok(shell.indexOf("tp-root") < shell.indexOf("controller-devices"), "the map precedes the chooser so the sibling selector can hide it");
  assert.ok(shell.indexOf("controller-devices") < shell.indexOf('id="terminal-center"'), "the workspace stays mounted as the list view");
  assert.match(css, /\.tp-root\[data-tp-mode="map"\] ~ \.controller-devices \{ display: none; \}/);
  assert.match(css, /\.tp-root\[data-tp-mode="map"\] ~ #terminal-center \{ display: none; \}/);
  assert.match(css, /\.tp-root\[data-tp-mode="list"\] \{ display: none; \}/, "list mode hands the page back to the existing halves");
  assert.deepEqual(h.routes(), [], "mounting the shell must not read anything");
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
  assert.match(live, /data-state="playing" data-live="yes"/, "a streaming server output is both playing and current");
  assert.match(live, /data-act="play-stop" data-id="local::default"/, "a live server output is stoppable from the map");
  h.run("S.nodes[0].playing = false");
  const idle = h.run("tpServerMarkup()");
  assert.doesNotMatch(idle, /play-stop/, "an idle output has nothing to disconnect");
  assert.match(idle, /data-state="online"/, "pointing at an output is not the same as streaming through it");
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

test("discovered terminals await approval inside the map, reusing the workspace actions", async () => {
  const h = harness();
  h.authenticated = true;
  h.agents = [{ id: "found-1", ip: "10.0.0.55", arch: "arm64", version: "0.89", fingerprint: "aabb" }];
  await h.load();
  const html = h.run("tpMapMarkup()");
  assert.match(html, /class="tp-pending"/);
  assert.match(html, /data-act="tc-discovery-claim"/);
  assert.match(html, /data-act="tc-discovery-ignore"/);
  assert.match(html, /10\.0\.0\.55/);
  h.authenticated = false;
  h.agents = [];
  await h.run("refreshTerminalCenter()");
  assert.doesNotMatch(h.run("tpMapMarkup()"), /tp-pending/, "read-only sessions have nothing to approve");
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

test("the module is wired into the shell and the offline cache", () => {
  const html = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(html.includes('<link rel="stylesheet" href="/topology.css">'));
  assert.ok(html.indexOf('/terminal-center.js"') < html.indexOf('/topology.js"'), "topology loads after its host workspace");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  assert.ok(sw.includes('"/topology.js"') && sw.includes('"/topology.css"'), "both assets are precached");
  assert.match(script, /^"use strict";/m);
});
