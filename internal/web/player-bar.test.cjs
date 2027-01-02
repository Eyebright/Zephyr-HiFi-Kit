"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c（方案 §7）：曲库浏览屏引擎随岛迁到 frontend/packages/library，
// 脚本名到文件位置的解析集中在 vm-assets.cjs，harness 这里仍按经典脚本形状整段求值。
const { assetSource } = require("./vm-assets.cjs");
const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
const flush = () => new Promise(resolve => setImmediate(resolve));
const deviceKey = id => id + "::hw:1";
const deviceQuery = key => "?device_key=" + encodeURIComponent(key);
const deviceRoute = (id, action, key = deviceKey(id)) => `/nodes/${encodeURIComponent(id)}/${action}${deviceQuery(key)}`;

// 收窄阶梯抄服务端那份：internal/zatserver/radio.go 的 radioNarrowRungs。界面只发轴名，
// 所以假端点也得按同一阶梯退档，否则用例验的是自己编的答话。
const RADIO_NARROW_RUNGS = {
  genre: ["genre", "artist", "source"], album: ["album", "artist", "source"],
  artist: ["artist", "source"], source: ["source"]
};
const RADIO_NARROW_FIELDS = { genre: "genres", album: "album", artist: "artist", source: "source_id" };
function radioNarrowScope(axis, anchor) {
  const blank = { source_id: "", artist: "", album: "", genre: "" };
  const a = anchor || {};
  for (const rung of RADIO_NARROW_RUNGS[axis] || []) {
    const value = String(a[RADIO_NARROW_FIELDS[rung]] || "").trim();
    if (rung === "genre") {
      const genre = value.split(";").map(s => s.trim()).find(Boolean);
      if (genre) return { ...blank, genre };
    } else if (value) {
      return { ...blank, [RADIO_NARROW_FIELDS[rung]]: value };
    }
  }
  return blank;
}

// Preserve DOM identity to catch stale writes to detached controls.
function makeDOM() {
  let document;
  const decode = text => String(text).replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  class Element {
    constructor(tag = "div", attrs = "") {
      this.tagName = tag.toUpperCase(); this.children = []; this.parentElement = null;
      this.dataset = {}; this.attributes = {}; this.value = ""; this.textContent = "";
      this.disabled = false; this.scrollTop = 0; this.htmlWrites = 0; this.height = 112.2;
      this.style = { setProperty: (name, value) => { this.style[name] = value; } };
      const classes = new Set();
      this.classList = {
        add: (...names) => names.forEach(name => classes.add(name)),
        remove: (...names) => names.forEach(name => classes.delete(name)),
        contains: name => classes.has(name),
        toggle: (name, force) => {
          const on = force === undefined ? !classes.has(name) : !!force;
          if (on) classes.add(name); else classes.delete(name);
          return on;
        }
      };
      for (const match of attrs.matchAll(/([^\s=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g)) {
        this.setAttribute(match[1], decode(match[2] ?? match[3] ?? match[4] ?? ""));
      }
    }
    setAttribute(name, value) {
      this.attributes[name] = String(value);
      if (name.startsWith("data-")) this.dataset[name.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(value);
      else if (name === "class") this.classList.add(...String(value).split(/\s+/));
      else if (name === "disabled") this.disabled = true;
      else this[name] = String(value);
    }
    getAttribute(name) { return this.attributes[name] ?? null; }
    get innerHTML() { return this._html || ""; }
    set innerHTML(html) {
      this._html = String(html); this.htmlWrites++;
      for (const child of this.children) child.parentElement = null;
      this.children = [];
      const stack = [this];
      for (const token of this._html.matchAll(/<!--[\s\S]*?-->|<![^>]*>|<\/?([\w-]+)\b([^>]*)>/g)) {
        if (!token[1]) continue;
        const tag = token[1].toLowerCase();
        if (token[0].startsWith("</")) {
          for (let i = stack.length - 1; i > 0; i--) {
            if (stack[i].tagName === tag.toUpperCase()) { stack.length = i; break; }
          }
        } else {
          const child = new Element(tag, token[2]);
          child.parentElement = stack[stack.length - 1]; child.parentElement.children.push(child);
          if (!["input", "img", "br", "hr", "meta", "link", "source", "area", "wbr"].includes(tag) && !/\/\s*>$/.test(token[0])) stack.push(child);
        }
      }
      for (const select of [this, ...this.querySelectorAll("select")].filter(el => el.tagName === "SELECT")) {
        select.value = (select.children.find(c => "selected" in c.attributes) || select.children[0] || {}).value || "";
      }
    }
    get firstElementChild() { return this.children[0] || null; }
    appendChild(node) { this.insertBefore(node, null); return node; }
    insertBefore(node, ref) {
      if (!node || node === ref) return node;
      if (node.parentElement) node.parentElement.children.splice(node.parentElement.children.indexOf(node), 1);
      const at = ref ? this.children.indexOf(ref) : -1;
      if (at < 0) this.children.push(node); else this.children.splice(at, 0, node);
      node.parentElement = this;
      return node;
    }
    get isConnected() { return this === document || !!this.parentElement?.isConnected; }
    contains(el) { return el === this || this.children.some(c => c.contains(el)); }
    matches(selector) {
      return selector.split(/,\s*/).some(s => {
        if (s.startsWith("#")) return this.id === s.slice(1);
        if (s.startsWith(".")) return this.classList.contains(s.slice(1));
        const attr = s.match(/^\[([^=\]]+)(?:=['"]?([^'"\]]+)['"]?)?\]$/);
        return attr ? attr[1] in this.attributes && (attr[2] === undefined || this.attributes[attr[1]] === attr[2]) : this.tagName.toLowerCase() === s;
      });
    }
    querySelectorAll(selector) {
      const all = this.children.flatMap(c => [c, ...c.querySelectorAll("*")]);
      if (selector === "*") return all;
      const parts = selector.split(/\s+(?![^[]*\])/);
      return all.filter(el => {
        if (!el.matches(parts[parts.length - 1])) return false;
        let ancestor = el.parentElement;
        for (let i = parts.length - 2; i >= 0; i--) {
          while (ancestor && !ancestor.matches(parts[i])) ancestor = ancestor.parentElement;
          if (!ancestor) return false;
          ancestor = ancestor.parentElement;
        }
        return true;
      });
    }
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
    closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector) || null; }
    focus() { document.activeElement = this; }
    blur() { if (document.activeElement === this) document.activeElement = null; }
    getBoundingClientRect() { return { height: this.height }; }
  }
  document = new Element("document"); document.hidden = false; document.activeElement = null;
  document.innerHTML = index; document.documentElement = document.querySelector("html");
  document.getElementById = id => document.querySelector("#" + id);
  const listeners = new Map();
  document.addEventListener = (name, fn) => { if (!listeners.has(name)) listeners.set(name, []); listeners.get(name).push(fn); };
  document.dispatch = (name, event) => { for (const fn of listeners.get(name) || []) fn(event); };
  return document;
}

function harness(t) {
  const h = { calls: [], unexpected: [], actions: [], nodes: [], devices: [], plays: {}, queues: {}, spectra: {}, intervals: new Map(), timeouts: new Map(), sources: [], observers: [], now: 100000 };
  const document = makeDOM(); let timer = 0, deviceRevision = 0;
  const context = {
    console, URL, URLSearchParams, AbortController, document,
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    renderSidebarNav() {}, bootstrapExperience() {},
    setTimeout: (fn, ms = 0) => { const id = ++timer; h.timeouts.set(id, { fn, ms, at: h.now + ms }); return id; },
    clearTimeout: id => h.timeouts.delete(id),
    EventSource: class {
      constructor(url) { this.url = url; this.readyState = 0; this.listeners = new Map(); h.sources.push(this); }
      addEventListener(name, fn) {
        if (!this.listeners.has(name)) this.listeners.set(name, []);
        this.listeners.get(name).push(fn);
      }
      emit(name, event = {}) { for (const fn of this.listeners.get(name) || []) fn(event); }
      open() { this.readyState = 1; this.emit("open"); }
      reconnect() { this.readyState = 0; this.emit("error"); this.open(); }
      close() { this.readyState = 2; }
    },
    setInterval: (fn, ms) => { const id = ++timer; h.intervals.set(id, { fn, ms }); return id; },
    clearInterval: id => h.intervals.delete(id),
    ResizeObserver: class {
      constructor(fn) { this.fn = fn; h.observers.push(this); }
      observe(target) { this.target = target; this.fn([{ target }]); }
    },
    __now: () => h.now,
    __toast: (...args) => h.actions.push(args),
    __request: async (method, route, opts) => {
      const body = opts?.body ? JSON.parse(opts.body) : undefined;
      h.calls.push({ method, route, body });
      if (h.override) { const result = await h.override(method, route, body); if (result !== undefined) return result; }
      const [pathname, query = ""] = route.split("?");
      if (method === "GET") {
        if (pathname === "/nodes") return h.nodes;
        if (pathname === "/playback/devices") return h.devices;
        if (pathname === "/tracks" || pathname === "/playlists") return [];
        if (pathname === "/library/browse") return { category: "tracks", page: 1, page_size: 200, total: 0, items: [] };
        if (pathname.startsWith("/tracks/")) return { id: decodeURIComponent(pathname.slice(8)), cover_hash: "cover-" + pathname.slice(8) };
        if (/^\/playlists\/[^/]+$/.test(pathname)) return { id: decodeURIComponent(pathname.slice(11)), name: "Playlist", items: [] };
        if (pathname === "/listening") return { listen_ms: 3000, track_count: 1, album_count: 1, artist_count: 1, unmeasured_plays: 0, genres: [], artists: [], recent_albums: [] };
        const match = pathname.match(/^\/nodes\/([^/]+)\/(play|queue|spectrum)$/);
        if (match) {
          const id = decodeURIComponent(match[1]), key = new URLSearchParams(query).get("device_key");
          assert.ok(key, "playback reads must carry device_key");
          if (match[2] === "play") return h.plays[key] || { connected: false };
          if (match[2] === "queue") return h.queues[key] || { tracks: [], position: 0 };
          if (h.spectra[key] !== undefined) return h.spectra[key];
          const p = h.plays[key];
          if (!p || !p.connected || !p.track_id) return { node_id: id, device_key: key, active: false, bands: [] };
          return {
            node_id: id, device_key: key, active: true,
            session_id: p.session_id || "session-a", track_id: p.track_id,
            playing: !!p.playing, paused: p.state === "paused", rate: p.rate || 48000, level: 0.6, seq: 1,
            bands: Array.from({ length: 24 }, (_, i) => Number((0.2 + 0.55 * Math.exp(-Math.pow((i - 9) / 6, 2))).toFixed(3)))
          };
        }
        if (pathname.endsWith("/stop")) assert.fail("stop must use POST");
      }
      const write = pathname.match(/^\/nodes\/([^/]+)\/(play|stop|pause|resume|seek|volume|sleep|queue|queue\/(prev|next|mode|jump|enqueue|batch|remove|move)|radio\/(start|draft|commit|block|settings|stop))$/);
      if (write && ["POST", "PUT", "DELETE"].includes(method)) {
        const action = write[2], key = new URLSearchParams(query).get("device_key") || body?.device_key;
        if (["pause", "resume", "stop", "queue/prev", "queue/next", "queue/jump"].includes(action) || (action === "sleep" && method === "DELETE")) assert.ok(key, action + " must carry device_key");
        else assert.ok(body?.device_key, action + " must carry device_key");
        if (action === "queue/jump") assert.equal(body?.device_key, undefined, "queue jump reads its target from the query");
        if (action === "queue/remove" || action === "queue/move") {
          // Emulate the server-side single-item verbs so optimistic panels see
          // the same stored state the real endpoint would answer with.
          const q = h.queues[key] || { tracks: [], position: 0 };
          const tracks = (q.tracks || []).slice();
          const current = tracks[q.position || 0];
          if (action === "queue/remove") {
            tracks.splice(body.index, 1);
            let position = q.position || 0;
            if (body.index < position) position--;
            position = tracks.length ? Math.max(0, Math.min(position, tracks.length - 1)) : 0;
            h.queues[key] = { ...q, tracks, position };
            return { queue: h.queues[key], session_id: "" };
          }
          const [moved] = tracks.splice(body.from, 1);
          tracks.splice(Math.max(0, Math.min(body.to, tracks.length)), 0, moved);
          let position = current !== undefined ? tracks.indexOf(current) : -1;
          if (position < 0) position = q.position || 0;
          h.queues[key] = { ...q, tracks, position };
          return { queue: h.queues[key] };
        }
        if (action === "radio/start") {
          // 网页队列视图的电台态与理由由服务端在同一个响应里带回，终端读到的队列没有这些字段。
          // 补队列与服务端同口径：未播尾部还剩 radioLowWater=2 首以上时开启只挂电台，一首都不塞。
          const q = h.queues[key] || { tracks: [], position: 0 };
          const rows = (q.tracks || []).slice();
          const tail = rows.length - (q.position || 0) - 1;
          const served = tail < 2 ? Math.max(1, 5 - Math.max(tail, 0)) : 0;
          for (let i = 0; i < served; i++) rows.push({ track_id: `radio-${i + 1}`, title: `电台 ${i + 1}` });
          h.queues[key] = { ...q, tracks: rows, radio: { active: true, session: { served }, queue_len: rows.length, tail: rows.length - (q.position || 0) - 1 } };
          return { radio: h.queues[key].radio.session, queue: h.queues[key] };
        }
        if (action === "radio/settings") {
          // 与会端同口径：客户端只交轴名，取值由服务端对着锚点当场读，退到哪一档也是它说了算；
          // 已排计数与队列行一概不动。
          const q = h.queues[key] || {};
          const sess = ((q.radio || {}).session) || {};
          sess.scope = radioNarrowScope(body.narrow, sess.anchor);
          sess.novelty = body.novelty;
          return { radio: sess };
        }
        if (action === "radio/draft") {
          // 预览只选人、一字不动队列，服务端还会把上一批连同已在队里的排掉——假端点按同口径答话。
          // 台开着时预览不压 active：确认是接尾巴，不是关台重开。专辑档答的是一碟一卡。
          const q = h.queues[key] || { tracks: [], position: 0 };
          const prev = (q.radio || {});
          const unit = body.unit === "album" ? "album" : "track";
          const blocked = h.blocked || new Set();
          const queued = new Set((q.tracks || []).map(t => t.track_id));
          if (unit === "album") {
            const seenAlbums = new Set((((prev.draft_albums) || []).map(a => a.artist + "\u0001" + a.album)));
            const albums = [];
            for (let i = 1; albums.length < 5; i++) {
              const albumKey = "歌手" + i + "\u0001碟 " + i;
              if (seenAlbums.has(albumKey)) continue;
              seenAlbums.add(albumKey);
              const trackIDs = [`alb-${i}-1`, `alb-${i}-2`, `alb-${i}-3`].filter(id => !queued.has(id) && !blocked.has(id));
              if (!trackIDs.length) continue;
              albums.push({ artist: "歌手" + i, album: "碟 " + i, cover_hash: "", track_ids: trackIDs, track_count: trackIDs.length, duration_ms: 600000, reason: "artist" });
            }
            h.queues[key] = { ...q, radio: { ...prev, draft: null, draft_unit: "album", draft_albums: albums, queue_len: (q.tracks || []).length } };
            return { draft: null, draft_unit: "album", draft_albums: albums };
          }
          const seen = new Set([].concat([...queued], [...blocked], ((prev.draft) || []).map(t => t.track_id)));
          const rows = [];
          for (let i = 1; rows.length < 5; i++) {
            if (seen.has("draft-" + i)) continue;
            rows.push({ track_id: "draft-" + i, title: "候选 " + i, artist: "歌手", album: "碟 " + i, duration_ms: 200000, reason: "artist" });
          }
          h.queues[key] = { ...q, radio: { ...prev, draft: rows, draft_unit: "track", draft_albums: null, queue_len: (q.tracks || []).length } };
          return { draft: rows, draft_unit: "track", draft_albums: null };
        }
        if (action === "radio/block") {
          // 行级「不再推荐」：服务端把那行从清单剔掉、从同一张脸补满一批，并把 id 记进长效黑名单。
          // 假端点同口径：落 h.blocked，此后的预览与换一批都不会再抬回否决过的曲目。
          const q = h.queues[key] || { tracks: [], position: 0 };
          const prev = (q.radio || {});
          h.blocked = h.blocked || new Set();
          const vetoed = new Set(body.track_ids || []);
          vetoed.forEach(id => h.blocked.add(id));
          const queued = new Set((q.tracks || []).map(t => t.track_id));
          if ((prev.draft_unit || (prev.draft_albums && prev.draft_albums.length && !prev.draft)) === "album") {
            const cards = (((prev.draft_albums)) || []).filter(a => !(a.track_ids || []).some(id => vetoed.has(id)));
            const seenAlbums = new Set(cards.map(a => a.artist + "\u0001" + a.album));
            for (let i = 1; cards.length < 5; i++) {
              const albumKey = "歌手" + i + "\u0001碟 " + i;
              if (seenAlbums.has(albumKey)) continue;
              seenAlbums.add(albumKey);
              const trackIDs = [`alb-${i}-1`, `alb-${i}-2`, `alb-${i}-3`].filter(id => !queued.has(id) && !vetoed.has(id) && !h.blocked.has(id));
              if (!trackIDs.length) continue;
              cards.push({ artist: "歌手" + i, album: "碟 " + i, cover_hash: "", track_ids: trackIDs, track_count: trackIDs.length, duration_ms: 600000, reason: "artist" });
            }
            h.queues[key] = { ...q, radio: { ...prev, draft_unit: "album", draft: null, draft_albums: cards } };
            return { draft: null, draft_unit: "album", draft_albums: cards };
          }
          const rows = (((prev.draft)) || []).filter(t => !vetoed.has(t.track_id));
          const seen = new Set([].concat([...queued], rows.map(t => t.track_id), [...h.blocked]));
          for (let i = 1; rows.length < 5; i++) {
            if (seen.has("draft-" + i)) continue;
            rows.push({ track_id: "draft-" + i, title: "候选 " + i, artist: "歌手", album: "碟 " + i, duration_ms: 200000, reason: "artist" });
          }
          h.queues[key] = { ...q, radio: { ...prev, draft: rows, draft_unit: "track", draft_albums: null } };
          return { draft: rows, draft_unit: "track", draft_albums: null };
        }
        if (action === "radio/commit") {
          // 确认才落地：台没开时开台，台开着时同一份会话只把批接在队尾。专辑批按整碟展开。
          const q = h.queues[key] || { tracks: [], position: 0 };
          const prev = (q.radio || {});
          const draft = (prev.draft) || [];
          const albums = (prev.draft_albums) || [];
          const ids0 = albums.length ? [].concat(...albums.map(a => a.track_ids || [])) : draft.map(t => t.track_id);
          const existing = (q.tracks || []).map(t => t.track_id);
          const ids = ids0.filter(id => !existing.includes(id));
          const rows = (q.tracks || []).concat(ids.map((id, i) => ({ track_id: id, title: albums.length ? "碟曲 " + (i + 1) : (draft[i] || {}).title })));
          const on = !!prev.active;
          const served = (on ? Number(((prev.session || {}).served) || 0) : 0) + ids.length;
          h.queues[key] = { ...q, tracks: rows, radio: { ...prev, active: true, session: { ...((prev.session || {})), served }, draft: null, draft_unit: "", draft_albums: null, queue_len: rows.length, tail: rows.length - (q.position || 0) - 1 } };
          return { radio: h.queues[key].radio.session, queue: h.queues[key] };
        }
        if (action === "queue/batch") {
          // 推送选中走批量入队：整串按顺序接在队尾，电台字段原样留着。
          const q = h.queues[key] || { tracks: [], position: 0 };
          const rows = (q.tracks || []).concat((body.track_ids || []).map((id, i) => ({ track_id: id, title: "推送 " + (i + 1) })));
          h.queues[key] = { ...q, tracks: rows };
          return { queue: h.queues[key], session_id: "" };
        }
        if (action === "radio/stop") {
          const q = h.queues[key];
          if (q) delete q.radio;
          return { stopped: !!q };
        }
        return {};
      }
      if (method === "POST" && /^\/playlists\/[^/]+\/push$/.test(pathname)) return {};
      if (method === "POST" && pathname === "/playback/handoff") return {};
      h.unexpected.push({ method, route });
      throw new Error("Unexpected request: " + method + " " + route);
    }
  };
  context.window = context; vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-features.js", "i18n-settings.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "settings-kernel.js", "i18n-settings-admin.js", "settings.js"]) vm.runInContext(assetSource(file), context);
  vm.runInContext(fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8"), context);
  vm.runInContext(assetSource("library-browser.js"), context);
  // 阶段 D2c 子轮一：播放器控制台屏幕簇引擎（packages/control/player.js，无壳岛）。
  // 本 harness 的 139 个用例直接驱动 openPlayer/onQueue*/plyAdd* 系，簇源码迁入岛包后
  // 按 island 名从 vm-assets 解析真源，老名字断言一字不改。
  vm.runInContext(assetSource("control-player.js"), context);
  vm.runInContext(`req = __request; toast = __toast; Date.now = __now;
    refreshOverview = async () => {}; refreshLibrary = async () => {}; refreshLibraryLive = async () => {};
    refreshSettings = async () => {}; refreshTerminalCenter = async () => {}; refreshAudit = async () => {};
    shellLibrary = () => '<section id="library-test-view"></section>';
    shellSettings = () => '<section id="settings-test-view"></section>';
    shellAudit = () => '<section id="audit-test-view"></section>';
    globalTick = async () => {};`, context);
  h.run = source => vm.runInContext(source, context);
  h.json = source => JSON.parse(h.run(`JSON.stringify(${source})`));
  h.el = id => document.getElementById(id);
  h.document = document;
  h.node = (id, status = "online") => ({ node_id: id, alias: "终端 " + id, status, authorized: true });
  h.device = (id, changes = {}) => ({ node_id: id, device_key: deviceKey(id), hw: "hw:1", name: "设备 " + id, enabled: true, present: true, online: true, ...changes });
  h.play = (changes = {}) => ({ connected: true, playing: true, state: "playing", track_id: "song-a", session_id: "session-a", title: "Live title", artist: "Live artist", album: "Live album", duration_ms: 180000, rate: 48000, pts: 480000, volume: 60, ...changes });
  h.init = async () => {
    if (!h.devices.length) h.devices = h.nodes.filter(n => n.status === "online").map(n => h.device(n.node_id));
    h.run("initPlayerBar()"); await h.run("refreshPlayerBar()");
  };
  h.tick = async (ms = 1000) => {
    h.now += ms; h.intervals.get(h.run("polls.get('playback').timer")).fn(); await flush();
  };
  // Inventory changes are explicit SSE messages, never a side effect of a playback tick.
  h.deviceEvent = (revision = String(++deviceRevision), source = h.sources.at(-1)) => {
    assert.ok(source, "initPlayerBar must start the device event stream");
    source.emit("devices", { lastEventId: String(revision), data: "{}" });
  };
  // Advance only the inventory debounce; unrelated UI timeouts remain inert.
  // This step may leave a deliberately deferred API read in flight for race tests.
  h.advanceDeviceEvents = async (ms = 120) => {
    h.now += ms;
    const id = h.run("DEVICE_EVENTS.timer"), task = h.timeouts.get(id);
    if (task && task.at <= h.now) { h.timeouts.delete(id); task.fn(); }
    await flush();
  };
  h.drainDeviceEvents = async () => {
    await h.advanceDeviceEvents();
    for (let i = 0; i < 20 && h.run("DEVICE_EVENTS.busy"); i++) await flush();
    assert.deepEqual(h.json("[DEVICE_EVENTS.busy, DEVICE_EVENTS.pending, DEVICE_EVENTS.timer]"), [false, false, 0], "device events must drain without a retry timer");
  };
  h.live = async (id = "a") => {
    h.nodes = [h.node(id), h.node("b")]; h.devices = [h.device(id), h.device("b")];
    h.plays[deviceKey(id)] = h.play(); h.plays[deviceKey("b")] = h.play({ title: "Target B", track_id: "song-b", session_id: "session-b" });
    h.queues[deviceKey(id)] = { tracks: ["song-a", "song-b"], position: 0 }; h.queues[deviceKey("b")] = { tracks: ["song-b"], position: 0 };
    await h.init();
  };
  h.posts = () => h.calls.filter(c => c.method === "POST");
  h.count = route => h.calls.filter(c => c.route === route).length;
  h.countPath = route => h.calls.filter(c => c.route.split("?")[0] === route).length;
  h.paths = () => h.calls.map(c => c.route.split("?")[0]);
  t.after(() => assert.deepEqual(h.unexpected, [], "all requests must use the mocked API boundary"));
  return h;
}

// The backdrop is a rolling waterfall, so the fake needs two canvases that can be
// told apart: the element under test (composited once per frame) and the offscreen
// history strip (written once per poll). Each canvas keeps its own op log while
// window.__fx.ops stays the combined log the frame-count assertions read.
//
// The strip is more than a log: it is a small software raster. Both waterfall
// failures that reached a real browser were invisible to an op log — scrolling the
// buffer onto itself with the default source-over composite stacks every column's
// alpha onto its successor until the strip is an opaque smear, and an inverted erase
// gradient deletes the band it was meant to soften. A raster answers both because it
// composites the way canvas does, so the assertions can read the pixels back.
function installFakeFx(h) {
  h.run(`
    window.__fx = { ops: [], rafs: [], cancels: 0, listeners: [], reduced: false, canvases: [] };
    window.devicePixelRatio = 1;
    window.requestAnimationFrame = fn => { window.__fx.rafs.push(fn); return window.__fx.rafs.length; };
    window.cancelAnimationFrame = () => { window.__fx.cancels++; };
    window.matchMedia = query => ({
      matches: window.__fx.reduced === true,
      media: query,
      addEventListener(name, fn) { window.__fx.listeners.push([name, fn]); },
      removeEventListener(name, fn) { window.__fx.listeners = window.__fx.listeners.filter(l => l[1] !== fn); }
    });
    window.getComputedStyle = () => ({ getPropertyValue: name => ({
      "--amber": "#ffaa00", "--cyan": "#00ccdd", "--magenta": "#ee44aa", "--violet": "#8877ee", "--faint": "#667788"
    })[name] || "" });
    window.ResizeObserver = class { constructor(fn) { this.fn = fn; } observe() {} disconnect() {} };
    window.__fxMakeCanvas = (main, raster) => {
      var rec = { ops: [], main: !!main, raster: !!raster, canvas: null, grad: 0 };
      var log = entry => { rec.ops.push(entry); window.__fx.ops.push(entry); };
      var px = { w: 0, h: 0, r: null, g: null, b: null, a: null };
      var state = { fillStyle: "rgba(0,0,0,0)", globalCompositeOperation: "source-over" };
      var alloc = () => {
        var n = Math.max(0, px.w * px.h);
        px.r = new Float64Array(n); px.g = new Float64Array(n); px.b = new Float64Array(n); px.a = new Float64Array(n);
      };
      var parse = css => {
        var m = /rgba?\\(\\s*([\\d.]+)\\s*,\\s*([\\d.]+)\\s*,\\s*([\\d.]+)\\s*(?:,\\s*([\\d.]+)\\s*)?\\)/i.exec(String(css || ""));
        return m ? [Number(m[1]) / 255, Number(m[2]) / 255, Number(m[3]) / 255, m[4] === undefined ? 1 : Number(m[4])] : [0, 0, 0, 0];
      };
      var blend = (i, c, sa) => {
        var da = px.a[i], out = sa + da * (1 - sa);
        if (out <= 0) { px.r[i] = 0; px.g[i] = 0; px.b[i] = 0; px.a[i] = 0; return; }
        px.r[i] = (c[0] * sa + px.r[i] * da * (1 - sa)) / out;
        px.g[i] = (c[1] * sa + px.g[i] * da * (1 - sa)) / out;
        px.b[i] = (c[2] * sa + px.b[i] * da * (1 - sa)) / out;
        px.a[i] = out;
      };
      var paint = (x, y, w, h, mode) => {
        var c = parse(state.fillStyle);
        var x0 = Math.max(0, Math.round(x)), y0 = Math.max(0, Math.round(y));
        var x1 = Math.min(px.w, x0 + Math.round(w)), y1 = Math.min(px.h, y0 + Math.round(h));
        for (var yy = y0; yy < y1; yy++) for (var xx = x0; xx < x1; xx++) {
          var i = yy * px.w + xx;
          if (mode === "clear") { px.r[i] = 0; px.g[i] = 0; px.b[i] = 0; px.a[i] = 0; }
          else if (mode === "copy") { px.r[i] = c[0]; px.g[i] = c[1]; px.b[i] = c[2]; px.a[i] = c[3]; }
          else blend(i, c, c[3]);
        }
      };
      // drawImage of the buffer onto itself: the whole bitmap moves, and only the
      // composite op decides whether the vacated space is left standing (copy) or the
      // shifted copy lands on top of what was already there (source-over).
      var shift = (dx, dy) => {
        if (!px.a) return;
        var src = { r: px.r.slice(), g: px.g.slice(), b: px.b.slice(), a: px.a.slice() };
        var copy = state.globalCompositeOperation === "copy";
        if (copy) {
          px.r = new Float64Array(src.r.length); px.g = new Float64Array(src.r.length);
          px.b = new Float64Array(src.r.length); px.a = new Float64Array(src.r.length);
        }
        for (var y = 0; y < px.h; y++) for (var x = 0; x < px.w; x++) {
          var sx = x - dx, sy = y - dy, i = y * px.w + x;
          if (sx < 0 || sy < 0 || sx >= px.w || sy >= px.h) continue;
          var j = sy * px.w + sx;
          if (copy) { px.r[i] = src.r[j]; px.g[i] = src.g[j]; px.b[i] = src.b[j]; px.a[i] = src.a[j]; }
          else blend(i, [src.r[j], src.g[j], src.b[j]], src.a[j]);
        }
      };
      var cv = {
        isConnected: true,
        get width() { return px.w; },
        set width(v) { px.w = Math.max(0, Number(v) || 0); if (rec.raster) alloc(); },
        get height() { return px.h; },
        set height(v) { px.h = Math.max(0, Number(v) || 0); if (rec.raster) alloc(); },
        getBoundingClientRect: () => ({ width: 640, height: 400 }),
        getContext: () => new Proxy({}, {
          get(target, key) {
            if (key === "createLinearGradient") return (x0, y0, x1, y1) => {
              var id = ++rec.grad; log(["grad", id, x0, y0, x1, y1]);
              return { addColorStop: (at, color) => log(["stop", id, at, color]) };
            };
            // Nine-argument draws are the element compositing the strip; the two
            // offset arguments are what the sub-pixel scroll is measured on. A
            // three-argument draw is the strip scrolling itself one column left.
            if (key === "drawImage") return (...a) => {
              if (a.length >= 9) return log(["drawImage", a[5], a[6], a[7], a[8]]);
              if (rec.raster) shift(Number(a[1]) || 0, Number(a[2]) || 0);
              return log(["drawImage", a[1], a[2], null, null]);
            };
            if (["setTransform", "beginPath", "moveTo", "lineTo", "stroke", "fill",
                 "closePath", "save", "restore", "bezierCurveTo", "quadraticCurveTo", "arcTo"].includes(key)) {
              return (...args) => log([key, ...args]);
            }
            if (key === "fillRect") return (...a) => {
              if (rec.raster) paint(a[0], a[1], a[2], a[3], state.globalCompositeOperation === "copy" ? "copy" : "over");
              return log(["fillRect", ...a]);
            };
            if (key === "clearRect") return (...a) => {
              if (rec.raster) paint(a[0], a[1], a[2], a[3], "clear");
              return log(["clearRect", ...a]);
            };
            return target[key];
          },
          set(target, key, value) {
            if (rec.raster && (key === "fillStyle" || key === "globalCompositeOperation")) state[key] = String(value);
            log(["set", key, String(value)]);
            return true;
          }
        })
      };
      rec.canvas = cv;
      rec.alphaAt = (x, y) => (px.a && x >= 0 && y >= 0 && x < px.w && y < px.h) ? px.a[y * px.w + x] : 0;
      rec.meanAlpha = () => {
        if (!px.a || !px.a.length) return 0;
        var s = 0; for (var i = 0; i < px.a.length; i++) s += px.a[i];
        return s / px.a.length;
      };
      rec.filledColumns = () => {
        if (!px.a) return 0;
        var n = 0;
        for (var x = 0; x < px.w; x++) { for (var y = 0; y < px.h; y++) { if (px.a[y * px.w + x] > 0.01) { n++; break; } } }
        return n;
      };
      // Peak alpha of one column, and of the whole buffer. Both are anti-accumulation
      // reads: a column can only ever be as opaque as the palette entry painted into
      // it, so a value above the brightest lut alpha means the scroll merged copies
      // instead of moving them.
      rec.colAlpha = x => {
        if (!px.a || x < 0 || x >= px.w) return 0;
        var best = 0;
        for (var y = 0; y < px.h; y++) { var a = px.a[y * px.w + x]; if (a > best) best = a; }
        return best;
      };
      rec.maxAlpha = () => {
        if (!px.a) return 0;
        var best = 0;
        for (var x = 0; x < px.w; x++) { var a = rec.colAlpha(x); if (a > best) best = a; }
        return best;
      };
      // Brightest alpha the palette can put on a pixel, straight from the lookup table.
      rec.lutCeiling = () => {
        var lut = (typeof PLY === "object" && PLY.fx && PLY.fx.lut) || [];
        return lut.reduce((best, css) => Math.max(best, parse(css)[3]), 0);
      };
      // The recorded gradient read back as the alpha the mask would apply at a point:
      // the axis-aligned projection onto the gradient line, then stop interpolation.
      rec.maskAlpha = (id, x, y) => {
        var g = null;
        for (var i = 0; i < rec.ops.length; i++) if (rec.ops[i][0] === "grad" && rec.ops[i][1] === id) g = rec.ops[i];
        if (!g) return null;
        var stops = rec.ops.filter(o => o[0] === "stop" && o[1] === id).map(o => [Number(o[2]), parse(o[3])[3]]);
        if (!stops.length) return null;
        var dx = g[4] - g[2], dy = g[5] - g[3], len2 = dx * dx + dy * dy;
        var t = len2 ? ((x - g[2]) * dx + (y - g[3]) * dy) / len2 : 0;
        t = Math.min(1, Math.max(0, t));
        if (t <= stops[0][0]) return stops[0][1];
        for (var s = 0; s < stops.length - 1; s++) {
          if (t <= stops[s + 1][0]) {
            var span = stops[s + 1][0] - stops[s][0];
            var u = span > 0 ? (t - stops[s][0]) / span : 0;
            return stops[s][1] + (stops[s + 1][1] - stops[s][1]) * u;
          }
        }
        return stops[stops.length - 1][1];
      };
      rec.axis = id => {
        for (var i = 0; i < rec.ops.length; i++) if (rec.ops[i][0] === "grad" && rec.ops[i][1] === id) {
          return rec.ops[i][3] === rec.ops[i][5] ? "x" : "y";
        }
        return null;
      };
      window.__fx.canvases.push(rec);
      return cv;
    };
    window.__fxCanvas = () => window.__fxMakeCanvas(true, false);
    window.__fxMain = () => window.__fx.canvases.find(c => c.main) || null;
    window.__fxStripRec = () => window.__fx.canvases.find(c => c.raster) || window.__fx.canvases.find(c => !c.main) || null;
    // The two erase gradients of the current build, named by the axis they run along.
    window.__fxMasks = () => {
      var m = window.__fxMain();
      if (!m) return null;
      var ids = m.ops.filter(o => o[0] === "grad").map(o => o[1]);
      var out = {};
      ids.forEach(id => { out[m.axis(id)] = id; });
      return { x: out.x, y: out.y, alpha: (which, t) => m.maskAlpha(out[which], which === "x" ? 640 * t : 320, which === "y" ? 400 * t : 200) };
    };
    window.__fxStripColumns = () => {
      var s = window.__fxStripRec();
      if (!s) return 0;
      return Math.round(s.ops.filter(o => o[0] === "fillRect").length / Math.max(1, s.canvas.height));
    };
    window.__fxStripScrolls = () => {
      var s = window.__fxStripRec();
      return s ? s.ops.filter(o => o[0] === "drawImage").length : 0;
    };
    // Every scroll must be a move, not a merge: the drawImage that shifts the buffer
    // has to be bracketed by copy on and source-over off.
    window.__fxScrollCopies = () => {
      var s = window.__fxStripRec();
      if (!s) return { scrolls: 0, copies: 0, restores: 0 };
      var scrolls = 0, copies = 0, restores = 0, pending = false;
      for (var i = 0; i < s.ops.length; i++) {
        var o = s.ops[i];
        if (o[0] === "set" && o[1] === "globalCompositeOperation") {
          if (o[2] === "copy") { pending = true; copies++; }
          else if (o[2] === "source-over" && pending) { restores++; pending = false; }
        } else if (o[0] === "drawImage") { scrolls++; }
      }
      return { scrolls: scrolls, copies: copies, restores: restores };
    };
    // The strip is written at its leading column only: history is scrolled, never
    // redrawn. A write anywhere else means a frame is repainting the past.
    window.__fxHeadOnly = () => {
      var s = window.__fxStripRec();
      if (!s) return true;
      return s.ops.every(o => o[0] !== "fillRect" || o[1] === s.canvas.width - 1);
    };
    // The strip's leading column read back as painted colours, top row first.
    window.__fxHead = () => {
      var s = window.__fxStripRec();
      if (!s) return [];
      var last = s.canvas.width - 1, style = "", out = [];
      for (var i = 0; i < s.ops.length; i++) {
        var o = s.ops[i];
        if (o[0] === "set" && o[1] === "fillStyle") style = o[2];
        else if (o[0] === "fillRect" && o[1] === last) out.push([o[2], style]);
      }
      return out.slice(-Math.max(1, s.canvas.height));
    };
    // Hot row of the leading column on the palette scale. Rows run high frequency at
    // the top, so a bass-heavy track peaks near the last row.
    window.__fxHeadPeak = () => {
      var lut = (PLY.fx && PLY.fx.lut) || [], head = window.__fxHead();
      if (!lut.length || head.length < 2) return null;
      var best = -1, row = -1;
      for (var i = 0; i < head.length; i++) {
        var idx = lut.indexOf(head[i][1]);
        if (idx > best) { best = idx; row = i; }
      }
      return best < 0 ? null : { row: row, steps: best + 1, rows: head.length };
    };
    // What the leading column must look like for a band array. This restates the
    // strip's own mapping — row order, gamma, quantisation — so changing any of the
    // three alters the picture on purpose rather than by accident.
    window.__fxExpectColumn = bands => {
      var lut = PLY.fx.lut, rows = PLY.fx.strip ? PLY.fx.strip.canvas.height : 0;
      var gamma = typeof PLY_FX_GAMMA === "number" ? PLY_FX_GAMMA : 1.15, out = [];
      for (var y = 0; y < rows; y++) {
        var f = (rows - 1 - y) / (rows - 1);
        var v = Math.pow(Math.min(1, Math.max(0, plyFxBandAt(bands, f))), gamma);
        out.push(lut[Math.min(lut.length - 1, Math.round(v * (lut.length - 1)))]);
      }
      return out;
    };
    var realCreateElement = document.createElement;
    document.createElement = function (tag) {
      if (String(tag).toLowerCase() === "canvas") return window.__fxMakeCanvas(false, true);
      if (typeof realCreateElement === "function") return realCreateElement.call(document, tag);
      // This fake DOM has no element factory, and app.js guards its own uses. Hand
      // out an inert node so defining createElement cannot change what those
      // guarded paths (scan banner, toasts) leave behind in the tree.
      return {
        tagName: String(tag).toUpperCase(), children: [], style: { setProperty() {} },
        classList: { add() {}, remove() {}, contains: () => false, toggle: () => false },
        dataset: {}, textContent: "", innerHTML: "", hidden: false,
        setAttribute() {}, getAttribute: () => null, appendChild(n) { return n; },
        insertBefore(n) { return n; }, remove() {}, addEventListener() {}, removeEventListener() {},
        focus() {}, blur() {}, querySelector: () => null, querySelectorAll: () => []
      };
    };
  `);
}
function assertDisabled(h) {  for (const id of ["pb-prev", "pb-next", "pb-pause", "pb-seek", "pb-volume"]) assert.equal(h.el(id).disabled, true, id);
  assert.equal(h.run("playerBarConnected()"), false);
}
function beginControl(h, kind, value) {
  const id = kind === "volume" ? "pb-volume" : "pb-seek";
  h.el(id).value = String(value);
  h.run(`onInput({target: $('#${id}')})`);
  return h.run(`CHG['${id}']($('#${id}'))`);
}
// The fake DOM has no layout, so a drag pins the row pitch and drives the pointer
// handlers the way a real press would: down, optional long press, move, release.
async function dragRow(h, rows, { idx = 0, type = "mouse", hold = true, pointer = 3, mid = null } = {}) {
  h.run(`(function () {
    var row = $('#ply-qlist').querySelectorAll('.q-row').filter(function (el) { return el.dataset.idx === "${idx}"; })[0];
    onQueuePointerDown({ pointerId: ${pointer}, pointerType: "${type}", button: 0, clientY: 300, target: row, preventDefault: function () {} });
    QD.pitch = 50; QD.y = 300; QD.anchor = 300;
  })()`);
  if (type !== "mouse" && hold) h.run("queueDragHold()");
  h.run(`onQueuePointerMove({ pointerId: ${pointer}, pointerType: "${type}", clientY: ${300 + rows * 50}, preventDefault: function () {} })`);
  if (mid) await mid();
  h.run(`onQueuePointerUp({ pointerId: ${pointer}, pointerType: "${type}" })`);
  await flush();
}
// The fake DOM cannot match class plus attribute in one selector, so read the
// painted order through the server indexes the rows keep while dragging.
function dragPaint(h) {
  return h.run(`$('#ply-qlist').querySelectorAll('.q-row').map(function (el) { return el.dataset.idx; }).join(",")`);
}
function dragMarked(h, idx) {
  return h.run(`$('#ply-qlist').querySelectorAll('.q-row').filter(function (el) { return el.dataset.idx === "${idx}"; })[0].classList.contains("q-drag")`);
}
function queueIds(h, key = "a::hw:1") { return h.json(`(S.nodeQueue['${key}'].tracks || []).map(function (t) { return t.track_id; })`); }
// Every way the console may rewrite the stored queue: the whole-table PUT for a
// multi-row permutation, and the single-item verbs for one row's move/remove.
function queueWriteCall(c) {
  const path = c.route.split("?")[0];
  return (c.method === "PUT" && path === "/nodes/a/queue") ||
    (c.method === "POST" && /\/nodes\/a\/queue\/(move|remove)$/.test(path));
}

test("language changes preserve live playback controls, pending work and selected metadata", async t => {
  const h = harness(t); await h.live();
  h.run("setView('settings'); playerBarBeginRange($('#pb-seek')); PB.volPending=1");
  const seek = h.el("pb-seek"), bar = h.el("player-bar"), timer = h.run("polls.get('playback').timer");
  seek.value = "45000"; seek.focus();
  const state = h.json("[PB.deviceKey, PB.seq, PB.seekContext, PB.dragging, PB.volPending, S.play['a::hw:1'].track_id, S.play['a::hw:1'].session_id]");
  const calls = h.calls.length;
  for (const locale of ["en", "zh-TW", "zh-CN"]) {
    h.run(`I18n.setPreference('${locale}'); appLanguageChanged()`);
    assert.equal(h.el("player-bar"), bar); assert.equal(h.el("pb-seek"), seek);
    assert.equal(seek.value, "45000"); assert.equal(h.document.activeElement, seek);
    assert.equal(h.run("polls.get('playback').timer"), timer); assert.equal(h.calls.length, calls);
    assert.deepEqual(h.json("[PB.deviceKey, PB.seq, PB.seekContext, PB.dragging, PB.volPending, S.play['a::hw:1'].track_id, S.play['a::hw:1'].session_id]"), state);
    assert.equal(h.el("pb-title").textContent, "Live title");
    assert.equal(h.el("pb-pause").getAttribute("aria-label"), h.run("appT('m183')"));
  }
});

test("asynchronous server language updates translate the already mounted home without navigation", async t => {
  const h = harness(t); await h.live(); h.run("setView('overview')");
  const view = h.el("view"), root = h.el("player-bar");
  const epoch = h.run("OV.epoch"), count = h.calls.length, timer = h.run("polls.get('view:main').timer");
  h.run("I18n.setDefault('en'); appLanguageChanged()");
  assert.equal(h.el("view"), view); assert.equal(h.el("player-bar"), root);
  assert.equal(h.el("ov-greeting").textContent, "Home");
  assert.equal(h.document.querySelector(".ov-scope"), null);
  assert.equal(h.run("OV.epoch"), epoch); assert.equal(h.calls.length, count);
  assert.equal(h.run("polls.get('view:main').timer"), timer);
});

test("index owns a single player root beside view; every view shell excludes it", async t => {
  const h = harness(t), root = h.el("player-bar-root"), view = h.el("view");
  assert.equal(h.document.querySelectorAll("#player-bar-root").length, 1);
  assert.equal(root.parentElement, view.parentElement);
  assert.equal(view.contains(root), false);
  await h.live();
  for (const v of ["overview", "library", "nodes", "audit", "settings"]) {
    const shell = h.run(`shellFor('${v}')`);
    assert.doesNotMatch(shell, /id="(?:player-bar(?:-root)?|pb-[^"]+|ov-player[^"]*)"/);
    h.run(`setView('${v}')`);
    assert.equal(h.document.querySelectorAll("#player-bar").length, 1);
    assert.equal(h.el("player-bar-root"), root);
    assert.equal(root.htmlWrites, 1, "navigation must not remount the dock");
  }
  for (const el of root.querySelectorAll("[id]")) assert.equal(root.querySelectorAll("#" + el.id).length, 1, el.id);
});

test("boot mounts immediately, measures responsive height, and installs one global playback timer", async t => {
  const h = harness(t); h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  h.run("boot()"); await h.run("refreshPlayerBar()");
  assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
  assert.equal(h.count(deviceRoute("a", "play")), 1);
  const timer = h.run("polls.get('playback').timer");
  assert.equal(h.intervals.get(timer).ms, 1000);
  assert.equal(h.run("polls.has('player:poll')"), false);
  assert.equal(h.observers.length, 1);
  assert.equal(h.observers[0].target, h.el("player-bar"));
  assert.equal(h.document.documentElement.style["--player-bar-height"], "113px");
  h.el("player-bar").height = 164.1; h.observers[0].fn([{ target: h.el("player-bar") }]);
  assert.equal(h.document.documentElement.style["--player-bar-height"], "165px");
});

test("boot pointer events capture seek context, preserve it through release, and cancel abandoned drags", async t => {
  const h = harness(t); h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  h.run("boot()"); await h.run("refreshPlayerBar()");
  const seek = h.el("pb-seek"); seek.focus();
  h.document.dispatch("pointerdown", { target: seek });
  assert.equal(h.run("PB.dragging"), true);
  assert.deepEqual(h.json("PB.seekContext"), { deviceKey: "a::hw:1", nodeId: "a", track: "song-a", session: "session-a" });
  h.document.dispatch("pointerup", { target: seek });
  assert.equal(h.run("PB.dragging"), false); assert.equal(h.run("PB.seekContext.session"), "session-a");
  seek.value = "23000"; await h.run("CHG['pb-seek']($('#pb-seek'))");
  assert.deepEqual(h.posts()[0].body, { position_ms: 23000, device_key: "a::hw:1" });
  h.document.dispatch("pointerdown", { target: seek });
  h.document.dispatch("pointercancel", { target: seek });
  assert.equal(h.run("PB.dragging"), false); assert.equal(h.run("PB.seekContext"), null); assert.equal(h.document.activeElement, null);
  h.document.dispatch("pointerdown", { target: seek });
  h.document.dispatch("focusout", { target: seek });
  assert.equal(h.run("PB.dragging"), false); assert.equal(h.run("PB.seekContext"), null);
  assert.equal(h.posts().length, 1, "cancel/focusout must never issue a seek");
});

test("real navigation preserves dock DOM, target, focus, drag context and pending state in every view", async t => {
  const h = harness(t); await h.live();
  const bar = h.el("player-bar"), seek = h.el("pb-seek"), volume = h.el("pb-volume"), term = h.el("pb-term-wrap");
  seek.focus(); seek.value = "45000"; volume.value = "24";
  h.run("playerBarBeginRange($('#pb-seek')); playerBarBeginRange($('#pb-volume')); PB.seekPending=1; PB.volPending=2");
  const state = h.json("PB"), timer = h.run("polls.get('playback').timer");
  for (const v of ["library", "nodes", "audit", "settings", "overview"]) {
    h.run(`setView('${v}')`); await h.tick();
    assert.equal(h.run("S.view"), v === "nodes" ? "devices" : v);
    assert.equal(h.el("player-bar"), bar); assert.equal(h.el("pb-seek"), seek); assert.equal(h.el("pb-term-wrap"), term);
    for (const field of ["deviceKey", "nodeId", "chosen", "seq", "dragging", "volDrag", "seekContext", "seekPending", "volPending"]) assert.deepEqual(h.json(`PB.${field}`), state[field], `${v}: ${field}`);
    assert.equal(h.document.activeElement, seek); assert.equal(seek.value, "45000"); assert.equal(volume.value, "24");
    assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.el("pb-node-label").textContent, "设备 a"); assert.equal(h.run("polls.get('playback').timer"), timer);
  }
});

test("date filter and playback target are independent; listening stats always aggregate all devices", async t => {
  const h = harness(t); await h.live();
  h.run("setView('overview')"); await flush();
  assert.equal(h.el("ov-stat-node"), null);
  const filters = h.document.querySelector(".ov-filters-below");
  assert.equal(h.el("ov-stat-note").parentElement, filters);
  h.run("ACT['ov-days']({days:'30'})"); await flush();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("PB.seq"), 0);
  assert.ok(h.calls.some(c => c.route === "/listening?days=30"));
  const data = h.json("OV.data"), before = h.count("/listening?days=30");
  await h.run("ACT['pb-device-pick']({deviceKey:'b::hw:1'})");
  assert.equal(h.run("OV.days"), 30); assert.deepEqual(h.json("OV.data"), data);
  assert.equal(h.count("/listening?days=30"), before);
  h.run("S.nodes=[{node_id:'stats-list'}]; cleanupOverview()"); await h.run("refreshPlayerBar()");
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.deepEqual(h.json("S.nodes"), [{ node_id: "stats-list" }]);
  assert.deepEqual(h.json("PB.nodes.map(n=>n.node_id)"), ["a", "b"]);
});

test("same-target refresh shares one promise and one-second playback ticks never poll inventory", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  const pending = deferred(); h.override = (method, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const first = h.run("refreshPlayerBar()"), second = h.run("refreshPlayerBar()");
  assert.equal(first, second); assert.equal(h.count(deviceRoute("a", "play")), 1); assert.equal(h.count(deviceRoute("a", "queue")), 1);
  assert.equal(h.count("/nodes"), 0); assert.equal(h.count("/playback/devices"), 0);
  pending.resolve(h.play()); await first; h.override = null;
  for (let i = 0; i < 60; i++) await h.tick();
  assert.equal(h.count("/nodes"), 0); assert.equal(h.count("/playback/devices"), 0);
  assert.equal(h.count(deviceRoute("a", "play")), 61); assert.equal(h.count(deviceRoute("a", "queue")), 61);
  assert.ok(h.calls.every(c => [deviceRoute("a", "play"), deviceRoute("a", "queue")].includes(c.route)));
});

// F3: /nodes is served by the console-wide readNodes() single-flight reader. Two refreshes that
// overlap must join one in-flight GET, and once it settles the slot is cleared so a later read
// issues a fresh request rather than reusing a stale fleet list.
test("two concurrent fleet reads share one /nodes GET and a settled read refetches", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  const pending = deferred();
  h.override = (method, route) => route === "/nodes" ? pending.promise : undefined;
  const first = h.run("readNodes()"), second = h.run("readNodes()");
  assert.equal(first, second, "the second reader joins the in-flight /nodes GET");
  assert.equal(h.count("/nodes"), 1, "only one request leaves the reader");
  pending.resolve([{ node_id: "a" }]);
  assert.deepEqual(JSON.parse(JSON.stringify(await first)), [{ node_id: "a" }]);
  h.override = null;
  // Settled: a new read must hit the network again instead of replaying the resolved promise.
  await h.run("readNodes()");
  assert.equal(h.count("/nodes"), 2, "a settled slot is dropped and the next read refetches");
});

test("device events use one stream and ignore duplicate revisions, empty IDs and reconnects without redraw", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  assert.equal(h.sources.length, 1); assert.equal(h.sources[0].url, "/api/v1/devices/events");
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  const source = h.sources[0]; source.open();
  h.deviceEvent("inventory-1"); await h.drainDeviceEvents();
  const revision = h.run("PB.inventoryRevision"), nodesAt = h.run("PB.nodesAt");
  const menus = [h.el("pb-term-menu"), h.el("ply-term-menu")];
  const writes = menus.map(menu => menu.htmlWrites), buttons = menus.map(menu => menu.firstElementChild);
  const roots = [h.el("player-bar"), h.el("ply-body")], rootWrites = roots.map(root => root.htmlWrites);
  h.calls.length = 0;
  for (let i = 0; i < 3; i++) {
    source.reconnect(); h.run("startDeviceEvents()"); h.deviceEvent("inventory-1");
    source.emit("devices", { data: '{"revision":"not-an-event-id"}' }); h.deviceEvent("");
    await h.drainDeviceEvents();
  }
  assert.equal(h.sources.length, 1); assert.deepEqual(h.calls, []);
  assert.equal(h.run("PB.inventoryRevision"), revision); assert.equal(h.run("PB.nodesAt"), nodesAt);
  assert.deepEqual(menus.map(menu => menu.htmlWrites), writes);
  assert.deepEqual(menus.map(menu => menu.firstElementChild), buttons);
  assert.deepEqual(roots.map(root => root.htmlWrites), rootWrites);
  assert.equal(h.el("player-bar"), roots[0]); assert.equal(h.el("ply-body"), roots[1]);
});

test("a new device revision updates dock and console menus without a playback tick or remount", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const bar = h.el("player-bar"), consoleRoot = h.el("ply-body"), seek = h.el("pb-seek");
  const menus = [h.el("pb-term-menu"), h.el("ply-term-menu")], writes = menus.map(menu => menu.htmlWrites);
  h.calls.length = 0;
  h.nodes = [h.node("a"), h.node("c")];
  h.devices = [h.device("a", { name: "Renamed output" }), h.device("c")];
  h.deviceEvent();
  assert.equal(h.run("PB.nodesAt"), 0); assert.equal(h.calls.length, 0);
  await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.deepEqual(h.json("PB.nodes.map(n => n.node_id)"), ["a", "c"]);
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("PLY.deviceKey"), deviceKey("a"));
  assert.equal(h.el("pb-node-label").textContent, "Renamed output"); assert.equal(h.el("ply-node-label").textContent, "Renamed output");
  for (const [i, menu] of menus.entries()) {
    assert.equal(menu.htmlWrites, writes[i] + 1); assert.match(menu.innerHTML, /c::hw:1/); assert.doesNotMatch(menu.innerHTML, /b::hw:1/);
  }
  assert.equal(h.el("player-bar"), bar); assert.equal(h.el("ply-body"), consoleRoot); assert.equal(h.el("pb-seek"), seek);
  assert.equal(h.run("playerBarConnected()"), true);
});

test("switching or clearing dock and console selections reuses inventory", async t => {
  const h = harness(t); await h.live();
  const nodesAt = h.run("PB.nodesAt"), revision = h.run("PB.inventoryRevision"), timer = h.run("polls.get('playback').timer");
  h.calls.length = 0;
  for (const key of [deviceKey("b"), deviceKey("a"), "", deviceKey("a")]) {
    await h.run(`selectPlayerBar('${key}')`); await h.tick(); assert.equal(h.run("PB.deviceKey"), key);
  }
  await h.run("openPlayer('b::hw:1')");
  await h.run("ACT['ply-device-pick']({deviceKey:'a::hw:1'})");
  await h.run("ACT['pb-device-pick']({deviceKey:'b::hw:1'})");
  for (let i = 0; i < 30; i++) await h.tick();
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("PLY.deviceKey"), deviceKey("b"));
  assert.equal(h.el("pb-title").textContent, "Target B"); assert.equal(h.el("ply-title").innerHTML, "Target B");
  assert.equal(h.count("/nodes"), 0); assert.equal(h.count("/playback/devices"), 0);
  assert.equal(h.run("PB.nodesAt"), nodesAt); assert.equal(h.run("PB.inventoryRevision"), revision);
  assert.equal(h.run("polls.get('playback').timer"), timer);
});

test("the devices page has no four-second inventory poll but retains the one-second playback tick", async t => {
  const h = harness(t); await h.live();
  h.run("var deviceViewRefreshes = 0; refreshTerminalCenter = async () => { deviceViewRefreshes++; }; setView('devices')"); await flush();
  assert.equal(h.run("deviceViewRefreshes"), 1);
  assert.equal(h.run("polls.has('view:main')"), false);
  assert.equal([...h.intervals.values()].some(timer => timer.ms === 4000), false);
  assert.equal(h.intervals.get(h.run("polls.get('playback').timer")).ms, 1000);
  h.calls.length = 0;
  for (let i = 0; i < 60; i++) await h.tick();
  assert.equal(h.run("deviceViewRefreshes"), 1);
  assert.equal(h.count("/nodes"), 0); assert.equal(h.count("/playback/devices"), 0);
  assert.equal(h.count(deviceRoute("a", "play")), 60); assert.equal(h.count(deviceRoute("a", "queue")), 60);
  h.devices = [h.device("a", { name: "Changed on devices page" }), h.device("b")];
  h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.run("deviceViewRefreshes"), 2);
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.equal(h.el("pb-node-label").textContent, "Changed on devices page");
});

test("device event bursts coalesce into one inventory read after the 120ms debounce", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  const revision = h.run("PB.inventoryRevision"), menu = h.el("pb-term-menu"), writes = menu.htmlWrites;
  h.deviceEvent(); const timer = h.run("DEVICE_EVENTS.timer");
  assert.equal(h.timeouts.get(timer).ms, 120);
  await h.advanceDeviceEvents(59);
  h.devices = [h.device("a", { name: "Intermediate name" }), h.device("b")]; h.deviceEvent();
  h.devices = [h.device("a", { name: "Final name" }), h.device("b")]; h.deviceEvent();
  assert.equal(h.run("DEVICE_EVENTS.timer"), timer); assert.equal(h.run("PB.inventoryRevision"), revision + 3);
  await h.advanceDeviceEvents(60);
  assert.equal(h.calls.length, 0); assert.equal(menu.htmlWrites, writes);
  await h.advanceDeviceEvents(1); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.equal(h.el("pb-node-label").textContent, "Final name"); assert.equal(menu.htmlWrites, writes + 1);
  assert.ok(h.run("PB.nodesAt") > 0); assert.equal(h.run("PB.busy"), null);
});

test("pending device changes wait for both playback and terminal work before refreshing the latest inventory", async t => {
  const h = harness(t); await h.live();
  h.run("var deviceViewRefreshes = 0; refreshTerminalCenter = async () => { deviceViewRefreshes++; }; setView('devices')"); await flush();
  const pending = deferred(); let reads = 0;
  h.override = (_, route) => route === deviceRoute("a", "play") && ++reads === 1 ? pending.promise : undefined;
  const playback = h.run("refreshPlayerBar()");
  h.run("var releaseTerminalWork; TC.busy = new Promise(resolve => { releaseTerminalWork = resolve; })");
  h.calls.length = 0; h.deviceEvent(); await h.advanceDeviceEvents();
  assert.equal(h.run("DEVICE_EVENTS.busy"), true); assert.equal(h.calls.length, 0);
  h.devices = [h.device("a", { name: "Latest while busy" }), h.device("b")]; h.deviceEvent();
  pending.resolve(h.play()); await playback; await flush();
  assert.equal(h.count("/nodes"), 0); assert.equal(h.count("/playback/devices"), 0);
  assert.equal(h.run("deviceViewRefreshes"), 1, "terminal refresh must wait for TC.busy too");
  h.run("TC.busy = null; releaseTerminalWork()"); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.ok(h.run("deviceViewRefreshes") > 1);
  assert.equal(h.el("pb-node-label").textContent, "Latest while busy");
  assert.equal(h.run("PB.busy"), null); assert.equal(h.run("TC.busy"), null); assert.ok(h.run("PB.nodesAt") > 0);
});

test("a rejected in-flight terminal refresh does not discard a pending device event", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  h.run("var rejectTerminalWork; TC.busy = new Promise((resolve, reject) => { rejectTerminalWork = reject; })");
  h.deviceEvent(); await h.advanceDeviceEvents();
  h.devices = [h.device("a", { name: "Recovered after failed request" }), h.device("b")];
  h.run("TC.busy = null; rejectTerminalWork(new Error('terminal read failed'))");
  await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.equal(h.el("pb-node-label").textContent, "Recovered after failed request");
});

test("session changes replace the event stream and ignore stale source messages", async t => {
  const h = harness(t); await h.live(); const old = h.sources[0];
  h.run("startDeviceEvents(true)"); assert.equal(old.readyState, 2); assert.equal(h.sources.length, 2);
  h.calls.length = 0; h.deviceEvent("obsolete", old); await h.drainDeviceEvents();
  assert.deepEqual(h.calls, []);
  h.deviceEvent("current"); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
});

for (const startedBy of ["event drain", "playback tick"]) {
  test(`an inventory event arriving during an in-flight ${startedBy} is not lost`, async t => {
    const h = harness(t); await h.live(); h.calls.length = 0;
    const pending = deferred(), oldDevices = h.devices; let reads = 0;
    h.override = (_, route) => route === "/playback/devices" && ++reads === 1 ? pending.promise : undefined;
    h.deviceEvent();
    if (startedBy === "event drain") await h.advanceDeviceEvents();
    else await h.tick();
    assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
    assert.ok(h.run("PB.busy"));
    h.nodes = [h.node("b")]; h.devices = [h.device("b", { name: "Only remaining output" })]; h.deviceEvent();
    const revision = h.run("PB.inventoryRevision");
    pending.resolve(oldDevices); await h.drainDeviceEvents();
    assert.equal(h.count("/nodes"), 2); assert.equal(h.count("/playback/devices"), 2);
    assert.deepEqual(h.json("PB.nodes.map(n => n.node_id)"), ["b"]);
    assert.deepEqual(h.json("PB.registry.map(d => d.device_key)"), [deviceKey("b")]);
    assert.equal(h.run("PB.devices[0].name"), "Only remaining output");
    assert.equal(h.run("PB.inventoryRevision"), revision); assert.ok(h.run("PB.nodesAt") > 0);
    assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assertDisabled(h);
    assert.match(h.el("pb-term").title, /已移除/); assert.equal(h.run("PB.busy"), null);
    for (let i = 0; i < 10; i++) await h.tick();
    assert.equal(h.count("/nodes"), 2); assert.equal(h.count("/playback/devices"), 2);
  });
}

test("a failed event refresh neither retries forever nor leaves the inventory permanently failed", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  h.override = (_, route) => { if (["/nodes", "/playback/devices"].includes(route)) throw new Error("inventory unavailable"); };
  h.deviceEvent("failed-revision"); await h.drainDeviceEvents();
  assertDisabled(h); assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
  assert.equal(h.run("PB.nodesError"), true); assert.equal(h.run("PB.devicesError"), true);
  assert.match(h.el("pb-term").title, /播放设备加载失败/);
  assert.equal(h.run("PB.busy"), null);
  h.sources[0].reconnect(); h.deviceEvent("failed-revision"); await h.drainDeviceEvents();
  for (let i = 0; i < 30; i++) await h.tick();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.equal(h.count(deviceRoute("a", "play")), 0); assertDisabled(h);
  h.override = null; h.devices = [h.device("a", { name: "Recovered output" }), h.device("b")];
  h.run("invalidateDeviceInventory()"); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 2); assert.equal(h.count("/playback/devices"), 2);
  assert.equal(h.run("PB.nodesError"), false); assert.equal(h.run("PB.devicesError"), false);
  assert.equal(h.run("playerBarConnected()"), true); assert.equal(h.el("pb-node-label").textContent, "Recovered output");
  assert.doesNotMatch(h.el("pb-term").title, /播放设备加载失败/);
});

test("hidden tabs receive initial paint but pause subsequent playback ticks and resume on visibility", async t => {
  const h = harness(t); h.document.hidden = true; await h.live();
  assert.equal(h.count(deviceRoute("a", "play")), 1);
  h.calls.length = 0; await h.tick(6000); await h.tick(); assert.equal(h.calls.length, 0);
  h.document.hidden = false; await h.tick();
  assert.deepEqual(h.calls.map(c => c.route), [deviceRoute("a", "play"), deviceRoute("a", "queue")]);
  assert.equal(h.el("pb-title").textContent, "Live title");
});

test("background playback reads selected playback and track metadata, never the whole library or listening statistics", async t => {
  const h = harness(t); await h.live();
  for (const view of ["library", "nodes", "audit", "settings"]) {
    h.run(`setView('${view}')`); await h.tick();
  }
  assert.ok(h.calls.every(c => c.method === "GET" && ["/nodes", "/playback/devices", deviceRoute("a", "play"), deviceRoute("a", "queue"), "/tracks/song-a"].includes(c.route)));
  assert.equal(h.count("/tracks/song-a"), 1);
  assert.match(h.el("pb-cover").innerHTML, /cover-song-a/);
  assert.equal(h.run("S.tracks.length"), 0);
  assert.equal(h.el("pb-title").textContent, "Live title"); assert.equal(h.el("pb-sub").textContent, "Live artist · Live album");
  assert.equal(h.el("pb-total").textContent, "03:00"); assert.equal(h.el("pb-seek").value, "10000");
});

test("late discovery from an old target cannot replace nodes or the explicit new target", async t => {
  const h = harness(t), pending = deferred();
  h.nodes = [h.node("a"), h.node("b")]; h.devices = [h.device("a"), h.device("b")];
  h.plays[deviceKey("a")] = h.play({ title: "Target A" }); h.plays[deviceKey("b")] = h.play({ title: "Target B" });
  await h.init();
  let reads = 0; h.override = (_, route) => route === "/nodes" && ++reads === 1 ? pending.promise : undefined;
  h.deviceEvent(); const old = h.run("refreshPlayerBar()");
  await flush();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
  await h.run("selectPlayerBar('b::hw:1')");
  pending.resolve([h.node("obsolete")]); await old;
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.deepEqual(h.json("PB.nodes.map(n=>n.node_id)"), ["a", "b"]);
  assert.equal(h.el("pb-title").textContent, "Target B"); assert.equal(h.count("/nodes/obsolete/play"), 0);
  await h.drainDeviceEvents();
});

test("late play and queue from a previous target cannot overwrite data or release a newer single-flight", async t => {
  const h = harness(t); await h.live();
  const oldPlay = deferred(), oldQueue = deferred(), newPlay = deferred();
  h.override = (_, route) => ({ [deviceRoute("a", "play")]: oldPlay.promise, [deviceRoute("a", "queue")]: oldQueue.promise, [deviceRoute("b", "play")]: newPlay.promise })[route];
  const old = h.run("refreshPlayerBar()"), current = h.run("selectPlayerBar('b::hw:1')"); await flush();
  const busy = h.run("PB.busy");
  oldPlay.resolve(h.play({ title: "Stale response" })); oldQueue.resolve({ tracks: ["stale"], position: 0 }); await old;
  assert.equal(h.run("PB.busy"), busy); assert.equal(h.run("refreshPlayerBar()"), busy);
  assert.equal(h.run("S.play['a::hw:1'].title"), "Live title"); assert.deepEqual(h.json("S.nodeQueue['a::hw:1'].tracks"), ["song-a", "song-b"]);
  newPlay.resolve(h.plays[deviceKey("b")]); await current;
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.el("pb-title").textContent, "Target B"); assert.equal(h.run("PB.busy"), null);
});

test("initial selection prefers an available device and never silently changes an explicit empty target", async t => {
  const h = harness(t); h.nodes = [h.node("off", "offline"), h.node("a")]; h.plays[deviceKey("a")] = h.play(); await h.init();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.count("/nodes/off/play"), 0);
  await h.run("selectPlayerBar('')"); h.calls.length = 0; await h.tick(6000);
  assert.equal(h.run("PB.deviceKey"), ""); assert.equal(h.run("PB.chosen"), true);
  assert.match(h.el("pb-term").title, /未选择/); assertDisabled(h);
  assert.deepEqual(h.calls, [], "clearing selection and ticking must not reload inventory");
  h.nodes = [h.node("a"), h.node("b")]; h.devices = [h.device("a"), h.device("b")];
  h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.run("PB.deviceKey"), ""); assertDisabled(h);
  assert.deepEqual(h.calls.map(c => c.route), ["/playback/devices", "/nodes"]);
});

test("no available devices stays disabled and discovery can later select the first device", async t => {
  const h = harness(t); await h.init(); assertDisabled(h);
  assert.match(h.el("pb-term").title, /暂无可用播放设备/); assert.equal(h.run("PB.chosen"), false);
  h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("playerBarConnected()"), true);
});

test("focus resumes at the remembered device; a first visit prefers the playing output", async t => {
  // Fresh browser (no stored focus): the row the terminal reports as playing wins over
  // the arbitrary first row of the inventory.
  const h = harness(t);
  h.nodes = [h.node("a"), h.node("b")];
  h.devices = [h.device("a"), h.device("b", { play_state: "playing" })];
  installFxStorage(h);
  await h.init();
  assert.equal(h.run("PB.deviceKey"), deviceKey("b"), "no history yet: the busy output is the default focus");
  assert.equal(h.json("localStorage.getItem(PB_FOCUS_KEY)"), null, "the automatic pick is not remembered as a choice");
  // An explicit pick is stored per browser…
  await h.run("ACT['pb-device-pick']({deviceKey:'a::hw:1'})"); await flush();
  assert.equal(h.json("localStorage.getItem(PB_FOCUS_KEY)"), deviceKey("a"));
  // …and a reload resumes there even though another output is the playing one.
  const g = harness(t);
  g.nodes = [h.node("a"), h.node("b")];
  g.devices = [g.device("a"), g.device("b", { play_state: "playing" })];
  installFxStorage(g, { "zephyr:pb:focus": deviceKey("a") });
  await g.init();
  assert.equal(g.run("PB.deviceKey"), deviceKey("a"), "a remembered choice outranks the auto-pick");
  // A stored focus for a device that vanished falls back to the playing output, not the first row.
  const k = harness(t);
  k.nodes = [h.node("a"), h.node("b")];
  k.devices = [k.device("a"), k.device("b", { play_state: "playing" })];
  installFxStorage(k, { "zephyr:pb:focus": "gone::hw:1" });
  await k.init();
  assert.equal(k.run("PB.deviceKey"), deviceKey("b"), "a stale stored key never dead-ends the picker");
});

test("the device menu sorts active-first and badges the busy output", async t => {
  const h = harness(t);
  h.nodes = [h.node("a"), h.node("b"), h.node("c")];
  h.devices = [h.device("a"), h.device("b", { play_state: "playing" }), h.device("c", { play_state: "paused" })];
  h.plays[deviceKey("b")] = h.play();
  await h.init();
  const menu = h.el("pb-term-menu").innerHTML;
  assert.ok(menu.indexOf("b::hw:1") < menu.indexOf("c::hw:1") && menu.indexOf("c::hw:1") < menu.indexOf("a::hw:1"),
    "playing first, then paused, then idle in server order: " + menu);
  assert.match(menu, /<em class="pop-state live">正在播放<\/em>/);
  assert.match(menu, /<em class="pop-state">已暂停<\/em>/);
  assert.equal((menu.match(/<em /g) || []).length, 2, "idle rows carry no badge");
});

test("a transport key without a target opens the device chooser instead of dead-ending", async t => {
  const h = harness(t); await h.live();
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "paused" }); await h.tick();
  await h.run("selectPlayerBar('')");
  const view = h.run("S.view");
  assert.equal(h.el("player-bar").dataset.needDevice, "1");
  for (const [act, intent] of [["play-pause", "play"], ["queue-next", "next"], ["queue-prev", "prev"]]) {
    h.calls.length = 0;
    h.run(`ACT['${act}']({id:''})`); await flush();
    assert.equal(h.el("pb-term-wrap").open, true, act);
    assert.equal(h.run("PB.pendingTransport.act"), intent, act);
    assert.equal(h.run("S.view"), view, act);
    assert.deepEqual(h.posts().map(c => c.route), [], act);
    h.el("pb-term-wrap").open = false;
  }
});

test("the guided chooser replays the intent once a device is picked, then stops", async t => {
  const h = harness(t); await h.live();
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "paused" }); await h.tick();
  await h.run("selectPlayerBar('')");
  h.run("ACT['play-pause']({id:''})"); await flush(); h.calls.length = 0;
  await h.run("ACT['pb-device-pick']({deviceKey:'a::hw:1'})"); await flush();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("PB.pendingTransport"), null);
  assert.deepEqual(h.posts().map(c => c.route), [deviceRoute("a", "resume")]);
  // A selected target that dropped off mid-gesture replays against the new device.
  h.nodes = [h.node("b"), h.node("a", "offline")];
  h.devices = [h.device("b"), h.device("a", { online: false })]; h.deviceEvent(); await h.drainDeviceEvents();
  h.run("ACT['queue-next']({id:'a::hw:1'})"); await flush();
  assert.equal(h.el("pb-term-wrap").open, true); h.calls.length = 0;
  await h.run("ACT['pb-device-pick']({deviceKey:'b::hw:1'})"); await flush();
  assert.deepEqual(h.posts().map(c => c.route), [deviceRoute("b", "queue/next")]);
  h.run("ACT['play-pause']({id:''})"); await flush();
  h.now += 61000; h.calls.length = 0;
  await h.run("ACT['pb-device-pick']({deviceKey:'a::hw:1'})"); await flush();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("PB.pendingTransport"), null);
  assert.deepEqual(h.posts().map(c => c.route), [], "an aged intent must not start playback");
});

test("with nothing to choose the guided transport lands on the device page", async t => {
  const h = harness(t); await h.init();
  const view = h.run("S.view"); h.calls.length = 0;
  h.run("ACT['play-pause']({id:''})"); await flush();
  assert.equal(h.run("S.view"), "devices"); assert.notEqual(h.run("S.view"), view);
  assert.equal(h.el("pb-term-wrap").open, undefined); assert.equal(h.run("PB.pendingTransport.act"), "play");
});

test("a transport key on an available target never opens the chooser", async t => {
  const h = harness(t); await h.live();
  assert.equal(h.el("player-bar").dataset.needDevice, "0"); h.calls.length = 0;
  await h.run("ACT['play-pause']({id:'a::hw:1'})");
  assert.equal(h.el("pb-term-wrap").open, undefined); assert.equal(h.run("PB.pendingTransport"), null);
  assert.deepEqual(h.posts().map(c => c.route), [deviceRoute("a", "pause")]);
});

test("a bar click without a usable target guides instead of opening an empty console", async t => {
  const h = harness(t); await h.live();
  Object.getPrototypeOf(h.el("player-bar")).addEventListener = function (name, fn) { if (name === "click") this.onClick = fn; };
  await h.run("initPlayerBar()"); await h.run("refreshPlayerBar()");
  h.el("player-bar").onClick({ target: h.el("player-bar").querySelector(".player-bar-transport") }); await flush();
  assert.equal(h.el("pb-term-wrap").open, undefined); assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
  await h.run("selectPlayerBar('')"); h.calls.length = 0;
  h.el("player-bar").onClick({ target: h.el("player-bar").querySelector(".player-bar-transport") }); await flush();
  assert.equal(h.el("pb-term-wrap").open, true); assert.equal(h.run("PB.pendingTransport"), null);
  assert.deepEqual(h.posts().map(c => c.route), []);
});

test("offline terminals expose no devices and never trigger playback reads", async t => {
  const h = harness(t); h.nodes = [h.node("a", "offline"), h.node("b", "offline")]; await h.init();
  assert.equal(h.run("PB.deviceKey"), ""); assertDisabled(h);
  assert.deepEqual(h.calls.map(c => c.route), ["/playback/devices", "/nodes"]);
});

test("offline, removed and reconnected targets retain identity without falling back to another available device", async t => {
  const h = harness(t); await h.live();
  for (const [nodes, devices, status] of [
    [[h.node("a", "offline"), h.node("b")], [h.device("a", { online: false }), h.device("b")], /离线/],
    [[h.node("b")], [h.device("b")], /已移除/],
    [[], [], /已移除/]
  ]) {
    h.nodes = nodes; h.devices = devices; h.calls.length = 0; h.deviceEvent(); await h.drainDeviceEvents();
    assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.match(h.el("pb-term").title, status); assertDisabled(h);
    assert.deepEqual(h.calls.map(c => c.route), ["/playback/devices", "/nodes"]);
  }
  h.nodes = [h.node("b"), h.node("a")]; h.devices = [h.device("b"), h.device("a")]; h.plays[deviceKey("a")] = h.play({ title: "Reconnected" });
  h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.el("pb-title").textContent, "Reconnected"); assert.equal(h.run("playerBarConnected()"), true);
});

test("device discovery failure stays visible without polling retries and recovers on explicit invalidation", async t => {
  const h = harness(t);
  h.override = (_, route) => { if (route === "/playback/devices") throw new Error("unavailable"); };
  await h.init(); assertDisabled(h);
  assert.match(h.el("pb-term").title, /播放设备加载失败/);
  assert.doesNotMatch(h.el("pb-term").title, /暂无可用播放设备/); assert.equal(h.run("PB.chosen"), false);
  assert.equal(h.run("PB.busy"), null);
  for (let i = 0; i < 30; i++) await h.tick();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.match(h.el("pb-term").title, /播放设备加载失败/); assertDisabled(h);
  h.override = null; h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  h.run("invalidateDeviceInventory()"); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 2); assert.equal(h.count("/playback/devices"), 2);
  assert.equal(h.run("PB.devicesError"), false);
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("playerBarConnected()"), true);
  assert.doesNotMatch(h.el("pb-term").title, /播放设备加载失败/);
});

test("node metadata failure leaves playback available and retries only after explicit invalidation", async t => {
  const h = harness(t); await h.live(); h.calls.length = 0;
  h.override = (_, route) => { if (route === "/nodes") throw new Error("metadata failed"); };
  h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.run("playerBarConnected()"), true); assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
  assert.equal(h.run("PB.nodesError"), true); assert.equal(h.count(deviceRoute("a", "play")), 1);
  for (let i = 0; i < 30; i++) await h.tick();
  assert.equal(h.count("/nodes"), 1); assert.equal(h.count("/playback/devices"), 1);
  assert.equal(h.count(deviceRoute("a", "play")), 31);
  h.override = null; h.nodes = [{ ...h.node("a"), alias: "Recovered node" }, h.node("b")];
  h.run("invalidateDeviceInventory()"); await h.drainDeviceEvents();
  assert.equal(h.count("/nodes"), 2); assert.equal(h.count("/playback/devices"), 2);
  assert.equal(h.run("PB.nodesError"), false); assert.equal(h.run("PB.nodes[0].alias"), "Recovered node");
  assert.equal(h.run("playerBarConnected()"), true);
});

test("failed play fetch and a disconnected ZAT cannot leave stale controls enabled or switch targets", async t => {
  const h = harness(t); await h.live();
  h.override = (_, route) => { if (route === deviceRoute("a", "play")) throw new Error("play failed"); };
  await h.tick(); assertDisabled(h); assert.match(h.el("pb-term").title, /播放状态暂不可用/);
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("S.play['a::hw:1'].connected"), false);
  h.override = null; h.plays[deviceKey("a")] = h.play({ connected: false }); await h.tick();
  assertDisabled(h); assert.match(h.el("pb-term").title, /ZAT 未连接/);
  h.plays[deviceKey("a")] = h.play(); await h.tick(); assert.equal(h.run("playerBarConnected()"), true);
});

test("a failed queue fetch clears stale queue controls without hiding valid playback", async t => {
  const h = harness(t); await h.live();
  h.override = (_, route) => { if (route === deviceRoute("a", "queue")) throw new Error("queue failed"); };
  await h.tick();
  assert.equal(h.el("pb-prev").disabled, true); assert.equal(h.el("pb-next").disabled, true);
  assert.equal(h.el("pb-pause").disabled, false); assert.equal(h.run("S.nodeQueue['a::hw:1']"), null);
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.el("pb-title").textContent, "Live title");
  h.override = null; await h.tick(); assert.equal(h.el("pb-next").disabled, false);
});

test("focused or dragged ranges and focused terminal select are not overwritten by live paint", async t => {
  const h = harness(t); await h.live();
  for (const id of ["pb-seek", "pb-volume"]) {
    const el = h.el(id); el.focus(); el.value = "user-input"; const writes = el.htmlWrites;
    h.run("paintPlayerBar()"); assert.equal(el.value, "user-input", id); assert.equal(el.htmlWrites, writes, id); el.blur();
  }
  h.el("pb-seek").value = "31000"; h.run("onInput({target: $('#pb-seek')})");
  h.el("pb-volume").value = "31"; h.run("onInput({target: $('#pb-volume')})");
  await h.tick();
  assert.equal(h.el("pb-seek").value, "31000"); assert.equal(h.el("pb-elapsed").textContent, "00:31");
  assert.equal(h.el("pb-volume").value, "31"); assert.equal(h.el("pb-volume-value").textContent, "31");
  assert.deepEqual(h.json("PB.seekContext"), { deviceKey: "a::hw:1", nodeId: "a", track: "song-a", session: "session-a" });
});

for (const changed of ["track_id", "session_id"]) {
  test(`seek captures ${changed} at drag start and refuses to seek after it changes`, async t => {
    const h = harness(t); await h.live();
    h.run("playerBarBeginRange($('#pb-seek'))");
    h.plays[deviceKey("a")] = h.play({ [changed]: "changed" }); await h.tick();
    h.run("onInput({target: $('#pb-seek')})");
    h.el("pb-seek").value = "50000"; await h.run("CHG['pb-seek']($('#pb-seek'))");
    assert.equal(h.posts().length, 0); assert.equal(h.run("PB.seekPending"), 0);
    assert.equal(h.run("PB.dragging"), false); assert.equal(h.run("PB.seekContext"), null);
    assert.match(h.actions[0][0], /曲目已切换/);
  });
}

test("seek without captured context or with a disabled/disconnected control never writes", async t => {
  const h = harness(t); await h.live();
  await h.run("CHG['pb-seek']($('#pb-seek'))"); assert.equal(h.posts().length, 0);
  h.el("pb-seek").disabled = true; h.run("playerBarBeginRange($('#pb-seek'))");
  assert.equal(h.run("PB.seekContext"), null); await h.run("CHG['pb-seek']($('#pb-seek'))");
  h.plays[deviceKey("a")] = h.play({ connected: false }); await h.tick();
  await beginControl(h, "seek", 45000); await beginControl(h, "volume", 40);
  assert.equal(h.posts().length, 0);
});

test("a seek started before navigation still targets the captured track session after navigation", async t => {
  const h = harness(t); await h.live(); h.el("pb-seek").value = "45000";
  h.run("playerBarBeginRange($('#pb-seek')); setView('library')");
  await h.run("CHG['pb-seek']($('#pb-seek'))");
  assert.deepEqual(h.posts(), [{ method: "POST", route: "/nodes/a/seek", body: { position_ms: 45000, device_key: "a::hw:1" } }]);
  assert.equal(h.run("S.view"), "library"); assert.equal(h.run("PB.seekPending"), 0);
});

for (const [kind, value, field, body] of [
  ["seek", 42000, "seekPending", { position_ms: 42000 }],
  ["volume", 35, "volPending", { volume: 35 }]
]) {
  test(`${kind} routes to the selected terminal and its pending completion survives every view`, async t => {
    const h = harness(t); await h.live("room/a b"); const pending = deferred();
    h.override = (method, route) => method === "POST" && route.endsWith("/" + kind) ? pending.promise : undefined;
    const work = beginControl(h, kind, value);
    assert.equal(h.run(`PB.${field}`), 1);
    assert.deepEqual(h.posts(), [{ method: "POST", route: `/nodes/${encodeURIComponent("room/a b")}/${kind}`, body: { ...body, device_key: deviceKey("room/a b") } }]);
    const el = h.el("pb-" + kind);
    for (const view of ["library", "nodes", "audit", "settings", "overview"]) {
      h.run(`setView('${view}')`); await h.tick();
      assert.equal(h.run(`PB.${field}`), 1); assert.equal(el.value, String(value)); assert.equal(el.isConnected, true);
    }
    pending.resolve({}); await work;
    assert.equal(h.run(`PB.${field}`), 0);
    assert.equal(h.run("PB.deviceKey"), deviceKey("room/a b"));
  });

  test(`late ${kind} completion cannot decrement the new target's pending request or refresh it`, async t => {
    const h = harness(t); await h.live(); const oldRequest = deferred(), newRequest = deferred();
    h.override = (method, route) => method === "POST" ? (route === `/nodes/a/${kind}` ? oldRequest.promise : newRequest.promise) : undefined;
    const oldWork = beginControl(h, kind, value); const oldSeq = h.run("PB.seq");
    await h.run("selectPlayerBar('b::hw:1')");
    assert.equal(h.run("PB.seq"), oldSeq + 1); assert.equal(h.run(`PB.${field}`), 0);
    assert.equal(h.run("PB.seekContext"), null); assert.equal(h.run("PB.dragging || PB.volDrag"), false);
    const newWork = beginControl(h, kind, value); const count = h.calls.length;
    oldRequest.resolve({}); await oldWork;
    assert.equal(h.run(`PB.${field}`), 1); assert.equal(h.calls.length, count);
    assert.equal(h.run("PB.deviceKey"), deviceKey("b"));
    newRequest.resolve({}); await newWork; assert.equal(h.run(`PB.${field}`), 0);
    assert.deepEqual(h.posts().map(c => c.route), [`/nodes/a/${kind}`, `/nodes/b/${kind}`]);
  });

  test(`${kind} request failure reports the error and clears only its own pending state`, async t => {
    const h = harness(t); await h.live();
    h.override = method => { if (method === "POST") throw new Error(kind + " rejected"); };
    await beginControl(h, kind, value);
    assert.equal(h.run(`PB.${field}`), 0);
    assert.ok(h.actions.some(a => a[0] === kind + " rejected" && a[1] === "err"));
    assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("playerBarConnected()"), true);
  });
}

test("selecting the same target shares in-flight refresh without clearing drag or pending state", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.run("playerBarBeginRange($('#pb-seek')); PB.volPending=1");
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const first = h.run("refreshPlayerBar()"), seq = h.run("PB.seq"), context = h.json("PB.seekContext");
  assert.equal(h.run("selectPlayerBar('a::hw:1')"), first);
  assert.equal(h.run("PB.seq"), seq); assert.equal(h.run("PB.dragging"), true); assert.deepEqual(h.json("PB.seekContext"), context);
  assert.equal(h.run("PB.volPending"), 1);
  pending.resolve(h.play()); await first;
});

test("volume clamps to the accepted range without starting a new track", async t => {
  const h = harness(t); await h.live();
  await beginControl(h, "volume", 150); await beginControl(h, "volume", -20);
  assert.deepEqual(h.posts().map(c => [c.route, c.body]), [["/nodes/a/volume", { volume: 100, device_key: deviceKey("a") }], ["/nodes/a/volume", { volume: 0, device_key: deviceKey("a") }]]);
  assert.equal(h.run("S.play['a::hw:1'].track_id"), "song-a");
});

test("transport pause/resume and previous/next actions use the dock's selected terminal in other views", async t => {
  const h = harness(t); await h.live(); h.run("setView('audit')");
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "暂停");
  await h.run("ACT['play-pause']($('#pb-pause').dataset)");
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "paused" }); await h.tick();
  assert.equal(h.el("pb-pause").disabled, false); assert.equal(h.el("pb-pause").getAttribute("aria-label"), "继续播放");
  await h.run("ACT['play-pause']($('#pb-pause').dataset)");
  await h.run("ACT['queue-prev']($('#pb-prev').dataset)"); await h.run("ACT['queue-next']($('#pb-next').dataset)");
  assert.deepEqual(h.posts().map(c => c.route), [deviceRoute("a", "pause"), deviceRoute("a", "resume"), deviceRoute("a", "queue/prev"), deviceRoute("a", "queue/next")]);
  assert.equal(h.run("S.view"), "audit"); assert.equal(h.count("/tracks"), 0);
  h.queues[deviceKey("a")] = { tracks: ["song-a", "song-b"], position: 1 }; await h.tick();
  assert.equal(h.el("pb-prev").disabled, false); assert.equal(h.el("pb-next").disabled, true);
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "idle" }); await h.tick();
  assert.equal(h.el("pb-pause").disabled, false); assert.equal(h.el("pb-seek").disabled, true); assert.equal(h.el("pb-volume").disabled, true);
  await h.run("ACT['play-pause']($('#pb-pause').dataset)");
  assert.deepEqual(h.posts().at(-1), { method: "POST", route: deviceRoute("a", "queue/jump"), body: { index: 1 } });
  h.queues[deviceKey("a")] = { tracks: [], position: 0 }; await h.tick();
  assert.equal(h.el("pb-pause").disabled, true);
  const before = h.posts().length; await h.run("playPause(PB.deviceKey)"); assert.equal(h.posts().length, before);
});

test("batch1 transport writes echo optimistically, lock the row and roll back on failure", async t => {
  const h = harness(t); await h.live();
  const pause = deferred();
  h.override = (method, route) => { if (method === "POST" && route === deviceRoute("a", "pause")) return pause.promise; };
  const work = h.run("playPause(PB.deviceKey)"); await flush();
  assert.equal(h.run("transitOp(PB.deviceKey)"), "pause");
  assert.equal(h.el("pb-pause").disabled, true); assert.equal(h.el("pb-prev").disabled, true); assert.equal(h.el("pb-next").disabled, true);
  assert.equal(h.el("pb-pause").classList.contains("busy"), true);
  // 服务器还没答，图标先行回显暂停态；在途的一秒轮询带着旧的 playing 也不许把它打回。
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "继续播放");
  h.plays[deviceKey("a")] = h.play(); await h.tick();
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "继续播放");
  const postsBefore = h.posts().length;
  await h.run("ACT['queue-next']($('#pb-next').dataset)");
  assert.equal(h.posts().length, postsBefore, "the locked row must swallow re-clicks");
  pause.reject(new Error("pause rejected"));
  await work;
  assert.deepEqual(h.actions.at(-1), ["pause rejected", "err"]);
  assert.equal(h.el("pb-pause").classList.contains("busy"), false);
  assert.equal(h.el("pb-pause").disabled, false);
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "暂停");
  // 下一曲：在途的键挂转环，确认后整排解锁并补拉队列。
  const next = deferred();
  h.override = (method, route) => { if (method === "POST" && route === deviceRoute("a", "queue/next")) return next.promise; };
  const move = h.run("queueMove(PB.deviceKey, 'next')"); await flush();
  assert.equal(h.el("pb-next").classList.contains("busy"), true);
  assert.equal(h.el("pb-pause").disabled, true);
  next.resolve({});
  await move;
  assert.equal(h.el("pb-next").classList.contains("busy"), false);
  assert.ok(h.countPath("/nodes/a/queue") >= 1);
});

test("batch1 queue mode repaints the summary at once and rolls back when the write fails", async t => {
  const h = harness(t); await h.live();
  const mode = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/nodes/a/queue/mode") return mode.promise; };
  const work = h.run("ACT['pb-mode-set']({ mode: 'loop_all' })"); await flush();
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "loop_all");
  assert.equal(h.el("pb-mode").classList.contains("busy"), true);
  assert.equal(h.el("pb-mode-btn").getAttribute("aria-label"), h.run("appT('queueMode') + '：' + appT('queueModeLoopAll')"));
  await h.run("ACT['pb-mode-set']({ mode: 'shuffle' })");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "loop_all", "a second pick is rejected while one write is in flight");
  assert.equal(h.countPath("/nodes/a/queue/mode"), 1);
  mode.reject(new Error("queue locked"));
  await work;
  assert.deepEqual(h.actions.at(-1), ["queue locked", "err"]);
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "sequence");
  assert.equal(h.el("pb-mode").classList.contains("busy"), false);
  assert.equal(h.el("pb-mode-btn").getAttribute("aria-label"), h.run("appT('queueMode') + '：' + appT('queueModeSequence')"));
});

test("batch1 keyboard and console slider writes hold their value until the server confirms", async t => {
  const h = harness(t); await h.live();
  const vol = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/nodes/a/volume") return vol.promise; };
  const work = h.run("hotkeyVolume(10)"); await flush();
  assert.equal(h.el("pb-volume").value, "70");
  assert.equal(h.el("pb-volume").classList.contains("pending"), true);
  assert.equal(h.el("pb-volume-value").textContent, h.run("appN(70)"));
  // 写窗口内轮询带着旧音量也不许回跳。
  h.plays[deviceKey("a")] = h.play({ volume: 60 }); await h.tick();
  assert.equal(h.el("pb-volume").value, "70");
  vol.resolve({}); await work;
  assert.equal(h.el("pb-volume").classList.contains("pending"), false);
  // 控制台侧 seek：PLY.seekPending 挂账后绘制不再用旧 pts 覆盖把手。
  await h.run("openPlayer('a::hw:1')");
  const seek = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/nodes/a/seek") return seek.promise; };
  const slider = h.el("ply-seek"); slider.value = "120000";
  const work2 = h.run("CHG['ply-seek']($('#ply-seek'))"); await flush();
  assert.equal(h.run("PLY.seekPending"), 1);
  assert.equal(slider.classList.contains("pending"), true);
  await h.tick();
  assert.equal(h.el("ply-seek").value, "120000");
  seek.resolve({}); await work2; await h.run("refreshPlayerBar()");
  assert.equal(h.run("PLY.seekPending"), 0);
  assert.equal(slider.classList.contains("pending"), false);
});

test("batch2 mute flips at once, tints the whole button and only refuses when idle", async t => {
  const h = harness(t); await h.live();
  const mute = deferred();
  h.override = (method, route) => { if (method === "POST" && route === "/nodes/a/volume") return mute.promise; };
  const work = h.run("volumeMuteToggle('pb')"); await flush();
  // 在途期间滑杆、琥珀色按下态、转环全部就位，旧音量的轮询不许把它打回。
  assert.equal(h.el("pb-volume").value, "0");
  assert.equal(h.el("pb-vol-btn").classList.contains("muted"), true);
  assert.equal(h.el("pb-vol-btn").getAttribute("aria-pressed"), "true");
  assert.equal(h.el("pb-vol-wrap").classList.contains("busy"), true);
  assert.equal(h.run("PB.mutePrev['a::hw:1']"), 60);
  const posts = h.posts().length;
  await h.run("volumeMuteToggle('pb')");
  assert.equal(h.posts().length, posts, "re-entry while the write is in flight is swallowed");
  h.plays[deviceKey("a")] = h.play({ volume: 60 }); await h.tick();
  assert.equal(h.el("pb-volume").value, "0");
  assert.equal(h.el("pb-vol-btn").classList.contains("muted"), true);
  mute.reject(new Error("volume off"));
  await work;
  assert.ok(h.actions.some(a => a[0] === "volume off" && a[1] === "err"));
  assert.equal(h.el("pb-vol-wrap").classList.contains("busy"), false);
  assert.equal(h.el("pb-volume").value, "60");
  assert.equal(h.el("pb-vol-btn").classList.contains("muted"), false);
  assert.equal(h.el("pb-vol-btn").getAttribute("aria-pressed"), "false");
  // 位完美不再冻结静音：strict MQA 播放时双击照常写音量，本曲改走软件链，滑杆可用。
  h.override = null;
  h.plays[deviceKey("a")] = h.play({ mqa: true }); await h.tick();
  assert.equal(h.el("pb-volume").disabled, false, "a strict play leaves the slider open");
  h.calls.length = 0; h.actions.length = 0;
  await h.run("volumeMuteToggle('pb')");
  assert.ok(h.posts().some(c => c.route === "/nodes/a/volume" && c.body.volume === 0),
    "mute posts through the volume channel even on a strict play");
});

test("fixed/strict sessions read the stored slider position instead of the applied unity", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  // strict 位完美会话：施加读数钉 100，库存行 40——滑杆、标签与信号路径弹层都跟位置走。
  h.plays[key] = h.play({ volume: 100, volume_mode: "strict", hw_volume: true,
    play_devices: [{ node_id: "a", device_key: key, hw: "hw:1", name: "DAC", volume: 40 }] });
  await h.tick();
  assert.equal(h.el("pb-volume").value, "40", "the slider shows the stored lever, not the applied 100");
  assert.equal(h.el("pb-volume-value").textContent, h.run("appN(40)"));
  const tip = h.run('signalPathTip(S.play["' + key + '"], { active: true, mqa: true })');
  assert.ok(/DAC 硬件音量 40%/.test(tip), "the gain-owner step quotes the stored position: " + tip);
  assert.ok(/严格（宁拒勿降）/.test(tip), "the policy step still lists strict");
  // fixed 档同理换杠杆来源：软件链不在，位置仍是库存值。
  h.plays[key] = h.play({ volume: 100, volume_mode: "fixed", volume_fixed: true,
    play_devices: [{ node_id: "a", device_key: key, hw: "hw:1", name: "DAC", volume: 55 }] });
  await h.tick();
  assert.equal(h.el("pb-volume").value, "55");
  // software 档不在位置读数名单：p.volume 就是施加值，回退旧口径。
  h.plays[key] = h.play({ volume: 35, volume_mode: "software",
    play_devices: [{ node_id: "a", device_key: key, hw: "hw:1", name: "DAC", volume: 90 }] });
  await h.tick();
  assert.equal(h.el("pb-volume").value, "35");
  // 空闲会话没有杠杆可读：即便策略是 strict 也不借用库存行。
  h.plays[key] = { connected: true, playing: false, state: "idle", volume: 100, volume_mode: "strict",
    play_devices: [{ node_id: "a", device_key: key, hw: "hw:1", name: "DAC", volume: 40 }] };
  await h.tick();
  assert.equal(h.el("pb-volume").value, "100");
  // 控制台侧播放页同一口径。
  h.plays[key] = h.play({ volume: 100, volume_mode: "strict", hw_volume: true,
    play_devices: [{ node_id: "a", device_key: key, hw: "hw:1", name: "DAC", volume: 40 }] });
  await h.run("openPlayer('a::hw:1')");
  assert.equal(h.el("ply-volume").value, "40", "the console slider follows the same position readout");
});

test("a refused EQ switch rolls the checkbox back instead of lying about the stored config", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  const cfg = { enabled: false, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false, mode: "graphic", peq: [] };
  h.override = (method, route) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      if (method === "GET") return cfg;
      if (method === "PUT") throw new Error("strict refuses EQ while a bit-perfect play is live");
    }
    return undefined;
  };
  h.run("boot()"); await h.run("refreshPlayerBar()");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  // 直接驱动开关处理器：勾选后保存被拒，本地 enabled 必须回滚、错误照常弹出。
  h.run("CHG['ply-eq-enabled']({ checked: true })");
  for (let i = 0; i < 8; i++) await flush();
  assert.ok(h.calls.some(c => c.method === "PUT" && /\/dsp$/.test(c.route)), "the switch posts the new curve");
  assert.equal(h.run("PLY.eq.cfg.enabled"), false, "the refused switch reverts the local config");
  assert.ok(h.actions.some(a => /strict refuses EQ/.test(String(a[0])) && a[1] === "err"), "the refusal text reaches the toast");
  assert.equal(cfg.enabled, false, "the stored config was never touched");
});

test("batch2 the clear button arms visibly then collapses the queue before the reply", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const rows = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: rows(["song-a", "song-b", "song-c", "song-d"]), position: 1 }; await h.tick();
  const put = deferred();
  h.override = (method, route) => { if (method === "PUT" && route === "/nodes/a/queue") return put.promise; };
  h.run("window.__cd = 0; confirmDlg = async () => { window.__cd++; return true; }");
  h.calls.length = 0; h.actions.length = 0;
  h.run("ACT['ply-clear']({ id: '" + key + "' }, $('#ply-clear'))");
  // 第一下只挂判定窗：零流量，但按钮点亮确认色、文案改成「再点一下」。
  assert.equal(h.calls.filter(c => c.method === "PUT").length, 0, "the first click only arms the arbiter");
  assert.equal(h.el("ply-clear").classList.contains("arm"), true);
  assert.ok(String(h.el("ply-clear").innerHTML).includes(h.run("appT('plyClearConfirm')")));
  const second = h.run("ACT['ply-clear']({ id: '" + key + "' }, $('#ply-clear'))"); await flush();
  // 第二下：PUT 还在途，队列与播放态已经乐观塌陷，按钮挂上转环。
  assert.equal(h.run("plyClearArmed('" + key + "')"), false);
  assert.deepEqual(h.json("S.nodeQueue['" + key + "'].tracks"), [], "the collapse lands before the server replies");
  assert.equal(h.el("ply-clear").classList.contains("busy"), true);
  put.resolve({ tracks: [], position: 0 }); await second;
  assert.equal(h.el("ply-clear").classList.contains("busy"), false);
  assert.deepEqual(h.calls.filter(c => c.method === "PUT" || c.route.split("?")[0].endsWith("/stop")).map(c => [c.method, c.route, c.body]), [
    ["PUT", "/nodes/a/queue", { track_ids: [], position: 0, device_key: key }],
    ["POST", deviceRoute("a", "stop"), {}]
  ]);
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyClearDone', { count: '4' })"), "ok"], "the receipt names how many tracks went");
  assert.equal(h.run("window.__cd"), 0, "the arbiter window is the confirmation; no dialog on top of it");
  // 空队列：按钮禁用并给出原因，不再让人点了只收一个警告。
  h.queues[key] = { tracks: [], position: 0 }; await h.tick();
  assert.equal(h.el("ply-clear").disabled, true);
  assert.equal(h.el("ply-clear").title, h.run("appT('plyClearEmptyTip')"));
});

test("batch2 optimistic queue collapses roll back whole when the write is rejected", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("confirmDlg = async () => true");
  const key = deviceKey("a");
  h.queues[key] = { tracks: ["song-a", "song-b", "song-c"].map(id => ({ track_id: id })), position: 0 }; await h.tick();
  h.override = (method, route) => { if (method === "PUT" && route === "/nodes/a/queue") return Promise.reject(new Error("queue busy")); };
  h.actions.length = 0;
  await h.run("queueClearPending('" + key + "')");
  assert.deepEqual(h.json("S.nodeQueue['" + key + "'].tracks.map(t => t.track_id)"), ["song-a", "song-b", "song-c"], "the dropped tail returns on failure");
  assert.deepEqual(h.actions.at(-1), ["queue busy", "err"]);
  const wasPlaying = h.json("S.play['" + key + "'].playing");
  await h.run("queueClear('" + key + "')");
  assert.equal(h.json("S.nodeQueue['" + key + "'].tracks.length"), 3, "the full clear restores the rows too");
  assert.equal(h.json("S.play['" + key + "'].playing"), wasPlaying, "and the play state with them");
  assert.ok(h.el("ply-clear") && !h.el("ply-clear").classList.contains("arm"));
});

test("batch3 the clear-all state wipes at once without a second-guessing dialog", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: ["song-a", "song-b"].map(id => ({ track_id: id })), position: 1 }; await h.tick();
  h.run("window.__asked = 0; confirmDlg = async () => { window.__asked++; return false; }");
  h.calls.length = 0; h.actions.length = 0;
  await h.run("ACT['ply-clear']({ id: '" + key + "' }, null)");
  assert.equal(h.run("window.__asked"), 0, "the one-shot clear never opens a dialog");
  assert.deepEqual(h.calls.filter(c => c.method === "PUT" || c.route.split("?")[0].endsWith("/stop")).map(c => c.route.split("?")[0]),
    ["/nodes/a/queue", "/nodes/a/stop"], "the click clears the table and stops playback at once");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyClearDone', { count: '2' })"), "ok"], "and the receipt still names the count");
});

test("batch3 the equalizer reset warns when nothing is loaded and asks before flattening", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.actions.length = 0;
  await h.run("ACT['ply-eq-reset']({}, null)");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('eqResetNoEq')"), "warn"], "no silent return when the EQ never arrived");
  h.run("PLY.eq = { cfg: { enabled: true, preset: 'custom', preamp: 4, bands: [2,2,2,2,2,2,2,2,2,2], mode: 'basic', peq: [] } }");
  h.run("window.__asked = 0; window.__yes = false; confirmDlg = async () => { window.__asked++; return window.__yes === true; }");
  await h.run("ACT['ply-eq-reset']({}, null)");
  assert.equal(h.run("window.__asked"), 1);
  assert.equal(h.run("PLY.eq.cfg.preamp"), 4, "a refused reset keeps the tuning intact");
  h.run("window.__yes = true");
  await h.run("ACT['ply-eq-reset']({}, null)");
  assert.equal(h.run("PLY.eq.cfg.preset"), "flat");
  assert.equal(h.run("PLY.eq.cfg.preamp"), 0, "the confirmed reset flattens the curve");
});

test("batch4 disclosure buttons announce their open state and stale queue removals say so", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const shell = h.run("playerBarShell()");
  for (const summary of ["pb-mode-btn", "pb-term", "pb-vol-btn", "pb-sleep"]) {
    assert.match(shell, new RegExp('<summary id="' + summary + '"[^>]*aria-expanded="false"'), summary + " starts collapsed for assistive tech");
  }
  const wrap = h.el("pb-vol-wrap"), sum = h.el("pb-vol-btn");
  wrap.open = true;
  h.document.dispatch("toggle", { target: wrap });
  assert.equal(sum.getAttribute("aria-expanded"), "true", "the shared toggle listener mirrors the native open state");
  wrap.open = false;
  h.document.dispatch("toggle", { target: wrap });
  assert.equal(sum.getAttribute("aria-expanded"), "false");
  h.actions.length = 0;
  await h.run("queueRemove('missing::dev', 0)");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('queueGoneToast')"), "warn"], "removing from a queue that never loaded says why");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }], position: 0 }; await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  await h.run("queueRemove('" + key + "', 5)");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('queueRowGoneToast')"), "warn"], "a vanished row refuses out loud");
  assert.equal(h.calls.length, 0, "and it never fires the doomed write");
});

test("batch5 the volume button teaches the mute gesture and the sleep menu drops its status line", async t => {
  const h = harness(t); await h.live(); h.run("boot()"); await h.run("openPlayer('a::hw:1')"); await h.tick();
  h.run("paintPlayerBar()");
  for (const prefix of ["pb", "ply"]) {
    const btn = h.el(prefix + "-vol-btn");
    assert.equal(btn.title, h.run("appT('m163') + ' · ' + appT('volMuteHint')"), prefix + " says double-click to mute before anything is muted");
    assert.equal(btn.getAttribute("aria-label"), h.run("appT('m163') + ' · ' + appT('volMuteHint')"));
  }
  for (const shell of [h.run("playerBarShell()"), h.run("playerShell()")]) {
    assert.doesNotMatch(shell, /pb-sleep-head|(pb|ply)-sleep-remain"/, "the sleep menu carries no status header row");
    assert.doesNotMatch(shell, /未设置定时/, "and no not-set caption either");
    assert.match(shell, /id="(pb|ply)-sleep-label" hidden/, "the summary chip still reserves the countdown slot");
  }
});

test("only the playback console opts into the fullscreen modal shell", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  assert.equal(h.document.querySelector(".modal-backdrop").classList.contains("fullscreen-modal"), true);
  assert.equal(h.document.querySelector(".modal").classList.contains("fullscreen-modal"), true);
  h.run("closeModal(); openModal('Other', '', '', { narrow: true })");
  assert.equal(h.document.querySelector(".modal-backdrop").classList.contains("fullscreen-modal"), false);
  assert.equal(h.document.querySelector(".modal").classList.contains("fullscreen-modal"), false);
  assert.equal(h.document.querySelector(".modal").classList.contains("narrow"), true);
});

test("the console keeps controls in a bottom dock below the now-playing and queue areas", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const root = h.document.querySelector(".ply");
  assert.deepEqual(root.children.filter(el => el.tagName === "DIV").map(el => el.getAttribute("class")), ["ply-main", "ply-dock"]);
  const [main, dock] = root.children.filter(el => el.tagName === "DIV");
  assert.deepEqual(main.children.map(el => el.getAttribute("class")), ["ply-now", "ply-queue-col"]);
  const [now, queue] = main.children;
  assert.equal(now.contains(h.el("ply-cover")), true);
  assert.equal(now.contains(h.el("ply-pp")), false);
  assert.equal(queue.contains(h.el("ply-qlist")), true);
  assert.equal(queue.contains(h.el("ply-add")), true);
  assert.equal(queue.contains(h.el("ply-pp")), false);
  assert.equal(dock.contains(h.el("ply-pp")), true);
  assert.equal(dock.contains(h.el("ply-seek")), true);
  assert.equal(dock.contains(h.el("ply-volume")), true);
  assert.equal(dock.contains(h.el("ply-eq")), true);
  assert.equal(dock.contains(h.el("ply-state")), false, "the dock keeps no playback status text");
  assert.equal(h.el("ply-state"), null);
  assert.equal(h.el("ply-badges").innerHTML.trim(), "",
    "the info line drops the connection, output-rate and playing/paused badges");
});

test("the queue title expands the queue column only while the viewport is narrow", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("window.matchMedia = () => ({ matches: !!window.__wide })");
  h.run("window.__wide = true; plyQueueFullToggle();");
  assert.equal(h.run("PLY.qFull"), false, "the wide two-column layout ignores the title tap");
  h.run("window.__wide = false; plyQueueFullToggle();");
  assert.equal(h.run("PLY.qFull"), true);
  assert.equal(h.el("ply-queue-col").classList.contains("q-full"), true);
  assert.equal(h.el("ply-q-title").getAttribute("aria-expanded"), "true");
  h.run("plyQueueFullToggle();");
  assert.equal(h.el("ply-queue-col").classList.contains("q-full"), false);
  assert.equal(h.el("ply-q-title").getAttribute("aria-expanded"), "false");
  h.run("plyQueueFullToggle();"); await h.run("openPlayer('a::hw:1')");
  assert.equal(h.run("PLY.qFull"), false, "reopening the console resets the expansion");
});

test("the console renders the queue metadata carried by the live status", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = h.play({ codec: "flac", rate: 96000, channels: 2, buffer_ms: 80 });
  h.queues[key] = { tracks: [{
    track_id: "song-a", title: "Live title", artist: "Live artist", album: "Live album",
    album_artist: "Album artist", composer: "Composer", genre: "Jazz;Rock", year: 2024,
    disc_number: 2, track_number: 7, rel_path: "Artist/Album/Live.flac", container: "flac",
    duration_ms: 180000, codec: "flac", rate: 96000, channels: 2, bits: 24, bit_rate: 2304000,
    cover_hash: "cover-song-a", decodable: true
  }], position: 0 };
  await h.tick();
  const tagValues = (html) => (html.match(/<b>([^<]*)<\/b>/g) || []).map(s => s.slice(3, -4));
  assert.deepEqual(tagValues(h.el("ply-tags").innerHTML),
    ["2024", "Jazz", "Rock", "96 kHz / 24 bit / 2 ch", "2", "Album artist", "Composer"],
    "year and genres lead the tag line and the track number is gone");
  assert.match(h.el("ply-tags").innerHTML, /2024/);
  assert.match(h.el("ply-tags").innerHTML, /Jazz/);
  assert.match(h.el("ply-tags").innerHTML, /Rock/);
  assert.match(h.el("ply-tags").innerHTML, /Album artist/);
  assert.match(h.el("ply-tags").innerHTML, /Composer/);
});

test("a sink that cannot measure its level hides the buffer meter", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  // A UPnP renderer swallows the stream and never answers with a water level, so
  // its zero means "unknown". Painting it as a red 0 ms reads as starvation on a
  // device that is playing fine, which is exactly what the console used to do.
  h.plays[key] = h.play({ buffer_known: false, buffer_ms: 0, playing: true });
  await h.tick();
  assert.equal(h.el("ply-buffer").innerHTML.includes('class="meter"'), false,
    "an unmeasurable sink shows no buffer meter at all");
  // A terminal that really reports zero keeps the empty-pipe signal: hiding that
  // would throw away the one number the play gate cares about.
  h.plays[key] = h.play({ buffer_known: true, buffer_ms: 0, underruns: 0 });
  await h.tick();
  assert.match(h.el("ply-buffer").innerHTML, /m-fill red" style="width:0%"/,
    "a measured zero still reports starvation");
});

test("the console surfaces endpoint underruns and the buffer water level", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  // A healthy stream: no badge, and the reported fill reads green on the meter.
  h.plays[key] = h.play({ buffer_ms: 1200 });
  await h.tick();
  assert.equal(h.el("ply-badges").innerHTML.includes(h.run(`esc(appT("plyUnderruns", { n: 1 }))`)), false,
    "zero underruns must not raise a badge");
  assert.match(h.el("ply-buffer").innerHTML, /class="meter"/, "an active session shows the endpoint buffer meter");
  assert.match(h.el("ply-buffer").innerHTML, /m-fill green" style="width:60%"/);
  // Starvation: the warn badge carries the count and the tip; a near-empty buffer reads red.
  h.plays[key] = h.play({ buffer_ms: 100, underruns: 3 });
  await h.tick();
  const badgeText = h.run(`esc(appT("plyUnderruns", { n: 3 }))`);
  assert.equal(h.el("ply-badges").innerHTML.includes(badgeText), true, "the underrun count renders as a badge");
  assert.equal(h.el("ply-badges").innerHTML.includes(h.run(`esc(appT("plyUnderrunTip"))`)), true,
    "the badge explains what the count means");
  assert.equal(h.el("ply-badges").innerHTML.includes(h.run(`esc(appT("plyUnderrunAndroidNote"))`)), false,
    "the shared-mode caveat belongs to Android terminals only");
  assert.match(h.el("ply-buffer").innerHTML, /m-fill red" style="width:5%"/);
  // An Android terminal gets the mixer caveat in the same tooltip.
  h.run("S.nodes=[{node_id:'a',arch:'android'}]");
  await h.tick();
  assert.equal(h.el("ply-badges").innerHTML.includes(h.run(`esc(appT("plyUnderrunAndroidNote"))`)), true,
    "Android counts include the system mixer, and the copy must say so");
  // Stopped or disconnected: no feed is in flight, so the meter clears.
  h.plays[key] = h.play({ playing: false, state: "stopped", buffer_ms: 1200 });
  await h.tick();
  assert.equal(h.el("ply-buffer").innerHTML, "", "an idle session shows no water level");
  h.plays[key] = h.play({ connected: false, buffer_ms: 1200 });
  await h.tick();
  assert.equal(h.el("ply-buffer").innerHTML, "", "a disconnected endpoint shows no water level");
});

test("the buffer meter shows only the terminal buffer and ignores the end-to-end projection", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = h.play({ buffer_ms: 1200, buffered_ms: 400, queue_ms: 120, hw_ms: 200 });
  await h.tick();
  const meter = h.el("ply-buffer");
  assert.match(meter.innerHTML, /终端缓冲/, "the meter keeps the terminal-buffer label");
  assert.doesNotMatch(meter.innerHTML, /端到端|其中队列/, "end-to-end projection copy is not surfaced");
  assert.ok(meter.innerHTML.includes(h.run('appN(1200) + " ms"')), "buffer_ms is the displayed figure");
  assert.match(meter.innerHTML, /m-fill green" style="width:60%"/, "the two-second scale stays tied to buffer_ms");
  // Polls that only move projection fields must not rewrite the meter.
  const writes = meter.htmlWrites;
  h.plays[key] = h.play({ buffer_ms: 1200, buffered_ms: 150, queue_ms: 100, hw_ms: 50 });
  await h.tick();
  assert.equal(meter.htmlWrites, writes, "projection-only changes leave the meter untouched");
  assert.doesNotMatch(meter.innerHTML, /端到端|其中队列/);
  // A starved terminal buffer still reads red near the bottom of the track.
  h.plays[key] = h.play({ buffer_ms: 100 });
  await h.tick();
  assert.match(meter.innerHTML, /m-fill red" style="width:5%"/);
  // An unchanged poll must not remount the meter.
  const stable = meter.htmlWrites;
  await h.tick(); await h.tick();
  assert.equal(meter.htmlWrites, stable, "an identical buffer must not rewrite the block");
});

test("the console mounts a spectrum-driven waterfall backdrop without localized copy", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const cv = h.el("ply-fx");
  assert.ok(cv, "the console shell carries the backdrop canvas");
  assert.equal(cv.tagName, "CANVAS");
  assert.equal(cv.getAttribute("aria-hidden"), "true");
  assert.equal(cv.getAttribute("data-i18n"), null, "the backdrop carries no localized copy");
  assert.equal(h.run("PLY.fx"), null, "a DOM without a 2d context skips the backdrop without error");
});

test("the console backdrop uses the page palette, throttles frames and respects reduced motion", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  installFakeFx(h);
  const state = h.json(`(function () {
    window.__fx.cv = window.__fxCanvas();
    var fx = plyFxStart(window.__fx.cv);
    return {
      active: PLY.fx === fx, motion: fx.motion, rafs: window.__fx.rafs.length,
      ops: window.__fx.ops.length, width: window.__fx.cv.width, height: window.__fx.cv.height
    };
  })()`);
  assert.equal(state.active, true);
  assert.equal(state.motion, true);
  assert.equal(state.width, 640); assert.equal(state.height, 400, "the backing store follows the DPR");
  assert.equal(state.rafs, 1, "animation mode schedules one frame loop");
  assert.ok(state.ops > 10, "the starting frame paints grid and the history band");
  const scale = h.json("(PLY.fx.lut || []).slice()");
  assert.equal(scale.length, 24, "energy is quantised onto a 24 step palette scale");
  assert.equal(scale[0], "rgba(102,119,136,0.060)", "silence is the faint token at almost no alpha");
  assert.equal(scale[23], "rgba(238,68,170,0.900)", "the loudest band is the magenta token, near opaque");
  const rgbOf = css => (css.match(/\d+/g) || []).map(Number);
  const midLow = rgbOf(scale[8]), midHigh = rgbOf(scale[16]);
  assert.ok(midLow[0] > 200 && midLow[2] < 60, "the lower middle of the scale is amber (page tokens, not literals)");
  assert.ok(midHigh[2] > 180 && midHigh[0] < 60, "the upper middle turns cyan on the way to magenta");
  assert.ok(scale.every(c => c.startsWith("rgba(")), "every entry carries its own alpha");
  // The erase masks are the difference between a band and no band: destination-out
  // removes as much of the strip as the mask paints opaque, so the mask has to be
  // opaque only where the band must vanish (the oldest edge, and outside the band)
  // and transparent across the whole interior. An inverted mask erases the band.
  const masks = h.json(`(function () {
    var m = window.__fxMasks();
    if (!m) return null;
    return {
      xEdge: m.alpha("x", 0), xQuarter: m.alpha("x", 0.25), xMid: m.alpha("x", 0.5), xRight: m.alpha("x", 0.99),
      yTop: m.alpha("y", 0), yBandTop: m.alpha("y", 0.2), yMid: m.alpha("y", 0.5),
      yBandBottom: m.alpha("y", 0.85), yBottom: m.alpha("y", 1)
    };
  })()`);
  assert.ok(masks, "the backdrop builds two erase gradients");
  assert.equal(masks.xEdge, 1, "the oldest edge dissolves completely");
  assert.ok(masks.xQuarter < 0.02 && masks.xMid < 0.02 && masks.xRight < 0.02,
    "the rest of the band survives the horizontal mask untouched");
  assert.equal(masks.yTop, 1); assert.equal(masks.yBottom, 1, "the band is feathered outside its rows");
  assert.ok(masks.yBandTop < 0.02 && masks.yMid < 0.02 && masks.yBandBottom < 0.02,
    "and kept whole inside them, where the strip actually lands");
  const strip = h.json(`(function () {
    var s = PLY.fx.strip, rec = window.__fxStripRec();
    return s ? {
      w: s.canvas.width, h: s.canvas.height,
      smoothing: rec.ops.some(o => o[0] === "set" && o[1] === "imageSmoothingEnabled" && o[2] === "false"),
      columns: window.__fxStripColumns(), scrolls: window.__fxStripScrolls()
    } : null;
  })()`);
  assert.ok(strip, "the backdrop keeps an offscreen history buffer");
  assert.equal(strip.w, 180, "one column per 250 ms poll is about 45 s of spectrum");
  assert.equal(strip.h, 96, "the 48 server bands are resampled onto 96 frequency rows");
  assert.equal(strip.smoothing, true, "the buffer stays pixel-exact; the element smooths on the way up");
  assert.equal(strip.columns, 0, "an empty history is not repainted on start");
  assert.equal(strip.scrolls, 0, "and not scrolled either");
  const before = h.run("window.__fx.ops.length");
  h.run("window.__fx.rafs.shift()(1000)");
  const after = h.run("window.__fx.ops.length");
  assert.ok(after > before, "a due frame repaints the backdrop");
  h.run("window.__fx.rafs.shift()(1010)");
  assert.equal(h.run("window.__fx.ops.length"), after, "frames inside the 33 ms budget are skipped");
  h.run("window.__fx.rafs.shift()(1050)");
  assert.ok(h.run("window.__fx.ops.length") > after, "the next due frame repaints");
  assert.equal(h.run("window.__fxStripColumns()"), 0, "frames composite the history, they never write it");

  // Sub-pixel scroll: the strip advances a whole column only per poll, so a frame
  // half a poll after the newest column must be composited shifted by half a column
  // — otherwise the band visibly jumps four times a second.
  const scrolled = h.json(`(function () {
    var fx = PLY.fx, geom = [];
    fx.hasData = true; fx.playing = true; fx.target = plyFxNeutralBands(PLY_FX_BANDS); fx.shown = fx.target.slice();
    plyFxAppendColumn(fx);
    fx.colAt = 1000;
    [1000, 1125, 1400].forEach(ts => {
      window.__fxMain().ops.length = 0;
      plyFxDraw(fx, ts);
      var d = window.__fxMain().ops.filter(o => o[0] === "drawImage");
      geom.push(d.length === 1 ? [d[0][1], d[0][3]] : null);
    });
    return { geom: geom, columns: window.__fxStripColumns() };
  })()`);
  const colW = 640 / 180;
  const [fresh, half, stale] = scrolled.geom;
  assert.ok(fresh && half && stale, "each frame composites the strip exactly once");
  assert.equal(scrolled.columns, 1, "three frames still cost one poll's column");
  assert.ok(Math.abs(fresh[0]) < 1e-6, "the frame at the poll instant sits flush with the edge");
  assert.ok(Math.abs(half[0] + colW / 2) < 1e-6, "half a poll later the band has slid half a column");
  assert.ok(Math.abs(half[1] - (640 + colW / 2)) < 1e-6, "and is widened to cover the gap it opened");
  assert.ok(Math.abs(stale[0] + colW) < 1e-6, "an overdue frame stops at one column of drift");

  // A long run of polls is where both shipped failures showed up in a real browser and
  // neither is visible in an op log: scrolling the buffer onto itself under the default
  // composite stacks every column's alpha onto its successor until the strip is an
  // opaque smear, and re-touching the leading column each frame without resetting it
  // does the same thing within seconds. The raster reads both back as pixels — no
  // column may pass the brightest palette entry, and the history has to spread across
  // the full width instead of parking in one corner of the card.
  const rolling = h.json(`(function () {
    var fx = PLY.fx, rec = window.__fxStripRec();
    var shape = function (peak) {
      return Array.from({ length: PLY_FX_BANDS }, function (_, i) {
        return Number((0.08 + 0.84 * Math.exp(-Math.pow((i - peak) / 3, 2))).toFixed(3));
      });
    };
    for (var p = 0; p < 200; p++) {
      var band = shape(p % 2 ? 8 : 38);
      fx.target = band.slice();
      fx.shown = band.map(function (v) { return v * 0.5; });
      plyFxAppendColumn(fx);
      // The eased values are still short of the measurement, so the frame rewrites the
      // column it has already painted — the accumulation path itself.
      for (var f = 0; f < 3; f++) {
        fx.shown = band.map(function (v) { return v * (0.5 + f * 0.12); });
        plyFxRepaintHead(fx);
      }
    }
    plyFxDraw(fx, 9000);
    return {
      ceiling: rec.lutCeiling(), max: rec.maxAlpha(),
      head: rec.colAlpha(PLY_FX_STRIP_COLS - 1), tail: rec.colAlpha(0),
      filled: rec.filledColumns(), cols: rec.canvas.width, mean: rec.meanAlpha(),
      copies: window.__fxScrollCopies()
    };
  })()`);
  assert.equal(rolling.copies.scrolls, rolling.copies.copies, "every history scroll runs under the copy composite");
  assert.equal(rolling.copies.scrolls, rolling.copies.restores, "and every one restores source-over afterwards");
  assert.ok(rolling.copies.scrolls > 200, "the run moved the buffer rather than writing over it");
  assert.ok(rolling.ceiling < 1, "the palette itself stops short of full opacity");
  assert.ok(rolling.max <= rolling.ceiling + 1e-9,
    `no column accumulates past the entry painted into it (peak ${rolling.max}, ceiling ${rolling.ceiling})`);
  assert.ok(rolling.head > 0.2 && rolling.tail > 0.2, "the newest and the oldest ends of the history both show");
  assert.equal(rolling.filled, rolling.cols, "polls fill the whole width instead of a strip down one edge");
  assert.ok(rolling.mean > 0.05 && rolling.mean < rolling.ceiling, "and the band reads as a picture, not a smear");
  h.run("plyFxStop()");
  assert.equal(h.run("PLY.fx"), null);
  assert.equal(h.run("window.__fx.cancels"), 1, "stopping cancels the pending animation frame");
  assert.equal(h.run("window.__fx.listeners.length"), 0, "stopping detaches the motion listener");
  const still = h.json(`(function () {
    window.__fx.reduced = true;
    window.__fx.rafs.length = 0;
    window.__fx.ops.length = 0;
    var fx = plyFxStart(window.__fxCanvas());
    var state = { motion: fx.motion, rafs: window.__fx.rafs.length, ops: window.__fx.ops.length };
    plyFxStop();
    return state;
  })()`);
  assert.equal(still.motion, false);
  assert.equal(still.rafs, 0, "reduced motion never starts the animation loop");
  assert.ok(still.ops > 10, "reduced motion still paints one static frame");
  assert.equal(h.run("window.__fx.ops.filter(o => o[0] === 'drawImage').length"), 1,
    "that frame is composited once, with no loop behind it");
});

test("the console backdrop follows the live track spectrum and degrades cleanly on pause, stop, close and track change", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  h.run("var __realFxStart = plyFxStart; plyFxStart = function () { return __realFxStart(window.__fxCanvas()); };");
  const key = deviceKey("a");
  // The shape mirrors the server's spectrum payload: 48 log-spaced bands from
  // SpectrumBandCount in internal/zatserver/spectrum.go, one gaussian hot band each.
  const shape = peak => Array.from({ length: 48 }, (_, i) => Number((0.08 + 0.84 * Math.exp(-Math.pow((i - peak) / 2.2, 2))).toFixed(3)));
  const low = shape(6), high = shape(37), mid = shape(22);
  const setPlay = patch => h.run(`S.play[${JSON.stringify(key)}] = ${JSON.stringify(h.play(patch))}`);
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, rate: 48000, level: 0.8, seq: 4, bands: low };
  await h.run("openPlayer('a::hw:1')"); await flush();
  const timer = h.run("polls.get('ply:fx').timer");
  assert.ok(timer, "opening the console starts the spectrum poll");
  assert.equal(h.intervals.get(timer).ms, 250, "the spectrum is polled at 4 Hz, not per frame");
  assert.equal(h.count(deviceRoute("a", "spectrum")), 1, "the poll reads the active device spectrum");
  const read = () => h.json(`(function () {
    var fx = PLY.fx;
    return { hasData: fx.hasData, identity: fx.identity, playing: fx.playing, paused: fx.paused,
      level: fx.level, bandCount: fx.bandCount, target: fx.target, shown: fx.shown,
      neutral: plyFxNeutralBands(PLY_FX_BANDS), head: window.__fxHead().map(e => e[1]).join("|"),
      columns: window.__fxStripColumns(), scrolls: window.__fxStripScrolls(), peak: window.__fxHeadPeak() };
  })()`);
  let state = read();
  assert.equal(state.hasData, true);
  assert.equal(state.identity, "session-a:song-a");
  assert.deepEqual(state.target, low, "the band targets are the server's live spectrum");
  assert.equal(state.bandCount, 48, "the console takes the server's 48 log bands, the count spectrum.go publishes");
  assert.deepEqual(state.shown, low, "a new track snaps to its own shape");
  assert.equal(state.columns, 1, "one poll appends one column and nothing else");
  assert.equal(state.scrolls, 1, "appending scrolls the history one column left");
  assert.equal(h.json("window.__fxScrollCopies().copies"), 1,
    "that scroll moves the buffer under the copy composite and restores source-over");
  assert.equal(state.head, h.json(`window.__fxExpectColumn(${JSON.stringify(low)}).join('|')`),
    "the new column is the measured spectrum mapped onto the frequency axis");
  assert.ok(state.peak && state.peak.row > 48, "a bass-heavy track lights the lower rows of the strip");
  assert.ok(state.peak && state.peak.steps >= 12, "and reaches well up the palette scale");
  const lowRow = state.peak.row;

  // A different track from the server enters the history as its own column.
  h.spectra[key] = { active: true, session_id: "session-b", track_id: "song-b", playing: true, paused: false, rate: 44100, level: 0.7, seq: 1, bands: high };
  await h.run("refreshPlayerSpectrum()");
  state = read();
  assert.equal(state.identity, "session-b:song-b");
  assert.deepEqual(state.shown, high);
  assert.equal(state.columns, 2, "the next poll adds a column instead of repainting the strip");
  assert.equal(state.head, h.json(`window.__fxExpectColumn(${JSON.stringify(high)}).join('|')`),
    "the leading column follows the new track");
  assert.ok(state.peak.row < lowRow - 20, "the higher-frequency track moves the hot band up the axis");
  const highRow = state.peak.row;

  // Same track, next poll: the leading column eases across the frames in between and
  // nothing else in the history moves.
  const writtenAfterTrack = h.run("window.__fxStripColumns()");
  h.spectra[key] = { active: true, session_id: "session-b", track_id: "song-b", playing: true, paused: false, rate: 44100, level: 0.85, seq: 2, bands: mid };
  await h.run("refreshPlayerSpectrum()");
  const eased = h.json(`(function () {
    var fx = PLY.fx, base = fx.lastT, seen = {}, shapes = 0, rows = [];
    seen[window.__fxHead().map(e => e[1]).join("|")] = 1;
    for (var i = 1; i <= 60; i++) {
      plyFxDraw(fx, base + i * 40);
      var head = window.__fxHead().map(e => e[1]).join("|");
      if (!seen[head]) { seen[head] = 1; shapes++; rows.push(window.__fxHeadPeak().row); }
    }
    return { shapes: shapes, rows: rows, head: head, settled: window.__fxExpectColumn(${JSON.stringify(mid)}).join("|"),
      idle: fx.strip.idle, headOnly: window.__fxHeadOnly(), columns: window.__fxStripColumns() };
  })()`);
  assert.ok(eased.shapes >= 3, "the column passes through intermediate shapes instead of jumping");
  assert.equal(eased.head, eased.settled, "and settles on the new sample");
  assert.ok(eased.rows[0] >= highRow && eased.rows[eased.rows.length - 1] > eased.rows[0],
    "the hot band travels down towards the new track's frequency");
  assert.equal(eased.idle, true, "a settled column stops being repainted");
  assert.equal(eased.headOnly, true, "frames re-touch the leading column, never the past");
  assert.ok(eased.columns > writtenAfterTrack, "easing writes stay inside the leading column's budget");

  // Pausing keeps the last analysed shape static and skips further requests.
  const callsBefore = h.count(deviceRoute("a", "spectrum"));
  const writtenBeforePause = h.run("window.__fxStripColumns()");
  setPlay({ playing: false, state: "paused" });
  await h.run("refreshPlayerSpectrum()");
  assert.equal(h.count(deviceRoute("a", "spectrum")), callsBefore, "a paused stream does not request a moving spectrum");
  const paused = h.json(`(function () {
    var fx = PLY.fx, main = window.__fxMain();
    var snap = () => main.ops.map(o => o.join(",")).join(";");
    main.ops.length = 0; plyFxDraw(fx, 5000); var a = snap();
    main.ops.length = 0; plyFxDraw(fx, 5100); var b = snap();
    return { identity: fx.identity, paused: fx.paused, playing: fx.playing,
      same: a === b && a.length > 0, columns: window.__fxStripColumns(),
      head: window.__fxHead().map(e => e[1]).join("|"),
      expect: window.__fxExpectColumn(fx.target).join("|") };
  })()`);
  assert.equal(paused.paused, true);
  assert.equal(paused.playing, false);
  assert.equal(paused.identity, "session-b:song-b");
  assert.equal(paused.same, true, "a paused backdrop holds one static frame");
  assert.equal(paused.columns, writtenBeforePause, "pausing appends no column and rewrites no history");
  assert.equal(paused.head, paused.expect, "pausing preserves the last track shape in the history");

  // Losing the stream (inactive response) returns to the neutral shape.
  const beforeClear = h.json("({ columns: window.__fxStripColumns(), scrolls: window.__fxStripScrolls() })");
  setPlay({});
  h.spectra[key] = { active: false, bands: [] };
  await h.run("refreshPlayerSpectrum()");
  state = read();
  assert.equal(state.hasData, false);
  assert.equal(state.identity, "");
  assert.deepEqual(state.shown, state.neutral, "no spectrum data falls back to the neutral shape");
  assert.equal(state.head, h.run("window.__fxExpectColumn(plyFxNeutralBands(PLY_FX_BANDS)).join('|')"),
    "and the history is washed out instead of frozen on the finished track");
  assert.equal(state.columns - beforeClear.columns, 180, "clearing is the one moment the whole strip is repainted");
  assert.equal(state.scrolls - beforeClear.scrolls, 180, "each column of that refill is a real scroll step");
  assert.equal(h.run("PLY.fx.strip.idle"), true, "a settled strip stops being touched");
  const idleColumns = state.columns;
  h.run("plyFxClearSpectrum(PLY.fx)");
  assert.equal(h.run("window.__fxStripColumns()"), idleColumns, "repeated idle clears paint nothing");

  // Disconnecting the terminal clears live data without another request.
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.8, seq: 2, bands: low };
  await h.run("refreshPlayerSpectrum()");
  assert.equal(h.run("PLY.fx.hasData"), true);
  setPlay({ connected: false, playing: false });
  const beforeDisconnect = h.count(deviceRoute("a", "spectrum"));
  await h.run("refreshPlayerSpectrum()");
  assert.equal(h.count(deviceRoute("a", "spectrum")), beforeDisconnect, "a disconnected terminal is not polled");
  state = read();
  assert.equal(state.hasData, false);
  assert.deepEqual(state.shown, state.neutral, "a disconnected terminal clears to neutral");
  assert.equal(state.head, h.run("window.__fxExpectColumn(plyFxNeutralBands(PLY_FX_BANDS)).join('|')"),
    "and its history is cleared with it");

  const timers = h.intervals.size;
  h.run("plyFxPollStart(); plyFxPollStart()"); await flush();
  assert.equal(h.intervals.size, timers, "restarting the spectrum poll keeps one timer");
  h.run("closeModal()");
  assert.equal(h.run("polls.has('ply:fx')"), false, "closing the console stops the spectrum poll");
});

test("the console backdrop still binds the live spectrum to a single static frame under reduced motion", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  h.run("window.__fx.reduced = true; var __realFxStart = plyFxStart; plyFxStart = function () { return __realFxStart(window.__fxCanvas()); };");
  const key = deviceKey("a");
  const low = Array.from({ length: 48 }, (_, i) => Number((0.1 + 0.7 * Math.exp(-Math.pow((i - 8) / 4, 2))).toFixed(3)));
  const high = Array.from({ length: 48 }, (_, i) => Number((0.1 + 0.7 * Math.exp(-Math.pow((i - 32) / 4, 2))).toFixed(3)));
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.7, seq: 2, bands: low };
  await h.run("openPlayer('a::hw:1')"); await flush();
  let state = h.json("({ motion: PLY.fx.motion, raf: window.__fx.rafs.length, shown: PLY.fx.shown, ops: window.__fx.ops.length })");
  assert.equal(state.motion, false, "reduced motion disables the animation loop");
  assert.equal(state.raf, 0, "reduced motion never starts an animation loop");
  assert.deepEqual(state.shown, low, "the static frame uses the live track spectrum");
  assert.ok(state.ops > 10, "a data update repaints one frame");
  assert.equal(h.run("window.__fxStripColumns()"), 1, "one poll writes one strip column");
  assert.equal(h.run("window.__fxHead().map(e => e[1]).join('|')"),
    h.run("window.__fxExpectColumn(PLY.fx.target).join('|')"),
    "and the static frame shows the live spectrum, not an animated approximation");
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.7, seq: 3, bands: high };
  await h.run("refreshPlayerSpectrum()");
  state = h.json("({ shown: PLY.fx.shown, rafs: window.__fx.rafs.length, columns: window.__fxStripColumns() })");
  assert.deepEqual(state.shown, high, "the next poll updates the static frame without animation");
  assert.equal(state.rafs, 0, "updates do not schedule extra animation frames");
  assert.equal(state.columns, 2, "the history keeps advancing one column per poll without a frame loop");
  h.run("closeModal()");
  assert.equal(h.run("polls.has('ply:fx')"), false);
});

// What a backdrop style actually drew. The counters cover the last painted frame only —
// everything after its opening setTransform — because the styles differ frame by frame. The
// gradient tables are build-time products, so they are read from the whole log instead.
function fxFrames(h) {
  return h.json(`(function () {
    var m = window.__fxMain();
    if (!m) return null;
    var ops = m.ops, start = 0;
    for (var i = 0; i < ops.length; i++) if (ops[i][0] === "setTransform") start = i;
    var out = { fills: 0, strokes: 0, beziers: 0, draws: 0, rects: 0, comps: [], alphas: [], shadows: [], widths: [] };
    for (var j = start; j < ops.length; j++) {
      var o = ops[j];
      if (o[0] === "fill") out.fills++;
      else if (o[0] === "stroke") out.strokes++;
      else if (o[0] === "bezierCurveTo") out.beziers++;
      else if (o[0] === "drawImage") out.draws++;
      else if (o[0] === "fillRect") out.rects++;
      else if (o[0] === "set" && o[1] === "globalCompositeOperation") out.comps.push(o[2]);
      else if (o[0] === "set" && o[1] === "globalAlpha") out.alphas.push(Number(o[2]));
      else if (o[0] === "set" && o[1] === "shadowBlur") out.shadows.push(Number(o[2]));
      else if (o[0] === "set" && o[1] === "lineWidth") out.widths.push(Number(o[2]));
    }
    out.grads = ops.filter(function (o) { return o[0] === "grad"; }).map(function (o) { return o.slice(1); });
    out.stops = ops.filter(function (o) { return o[0] === "stop"; }).map(function (o) { return o.slice(1); });
    return out;
  })()`);
}
// The rectangles of the last painted frame only: everything before the frame's opening
// clearRect belongs to an earlier one.
function fxRects(h) {
  return h.json(`(function () {
    var m = window.__fxMain(), out = [];
    for (var i = m.ops.length - 1; i >= 0; i--) {
      var o = m.ops[i];
      if (o[0] === "clearRect") break;
      if (o[0] === "fillRect") out.unshift(o.slice(1).map(Number));
    }
    return out;
  })()`);
}
// Curve samples of the last frame, newest pass last, each as { x, top, bottom } anchors.
function fxCurve(h) {
  return h.json(`(function () {
    var m = window.__fxMain(), passes = [], cur = [];
    for (var i = m.ops.length - 1; i >= 0; i--) {
      var o = m.ops[i];
      if (o[0] === "clearRect") break;
      // Walking backwards, the samples of a path sit between its own beginPath and the
      // next one, so a beginPath closes the pass accumulated so far rather than opening it.
      if (o[0] === "beginPath") {
        var p = cur.slice().reverse();
        passes.unshift({ count: p.length, segments: p, first: p[0], last: p[p.length - 1] });
        cur = [];
        continue;
      }
      if (o[0] === "bezierCurveTo") cur.push(o.slice(1).map(Number));
    }
    return passes;
  })()`);
}
// A storage stub the player-bar harness does not ship: reads, writes and both failures on
// demand, so the preference path can be exercised exactly like the language one.
function installFxStorage(h, initial = {}, fail = {}) {
  h.run(`(function () {
    var store = new Map(${JSON.stringify(Object.entries(initial))});
    window.__fxStore = store;
    localStorage = {
      getItem: function (key) { if (${JSON.stringify(!!fail.get)}) throw new Error("mock localStorage unavailable"); return store.has(key) ? store.get(key) : null; },
      setItem: function (key, value) { if (${JSON.stringify(!!fail.set)}) throw new Error("mock localStorage unavailable"); store.set(key, String(value)); },
      removeItem: function (key) { store.delete(key); }
    };
  })()`);
  return h.json("Array.from(window.__fxStore.entries())");
}

test("the console backdrop style is a browser preference that switches a live console", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  const key = h.run("PLY_FX_STYLE_KEY");
  const styles = h.json("PLY_FX_STYLES.slice()");
  assert.deepEqual(styles, ["waterfall", "bars", "curve"], "the console offers the waterfall, the thin bars and the mirrored curve");
  const copy = h.json("XP_BACKDROP.map(function (e) { return [e.style, !!e.label, !!e.desc]; })");
  assert.deepEqual(copy.map(c => c[0]), styles, "the settings card describes exactly the styles the canvas can draw");
  assert.ok(copy.every(c => c[1] && c[2]), "every style has a name and a description to translate");
  assert.deepEqual(installFxStorage(h), [], "no stored preference to begin with");
  const opened = h.json("(function () { window.__fx.cv = window.__fxCanvas(); var fx = plyFxStart(window.__fx.cv); return { style: fx.style, strip: !!fx.strip, lut: fx.lut.length }; })()");
  assert.equal(opened.style, "waterfall", "an unset preference keeps the shipped waterfall");
  assert.equal(opened.strip, true); assert.ok(opened.lut > 0);
  const switched = h.json(`(function () {
    var out = plyFxSetStyle("bars");
    var fx = PLY.fx;
    return { out: out, style: fx.style, strip: fx.strip, lut: fx.lut.length, fades: [fx.fadeX, fx.fadeY], grid: fx.grid,
      barFill: !!fx.barFill, bars: fx.bars, curveFill: fx.curveFill, stored: localStorage.getItem(PLY_FX_STYLE_KEY) };
  })()`);
  assert.deepEqual(switched.out, { style: "bars", saved: true });
  assert.equal(switched.stored, "bars", "the choice is stored for the next load");
  assert.equal(switched.style, "bars", "an open console switches on the spot");
  assert.equal(switched.strip, null, "the history buffer is dropped, not left drawing off-screen");
  assert.equal(switched.lut, 0); assert.deepEqual(switched.fades, [null, null]); assert.equal(switched.grid, "");
  assert.equal(switched.barFill, true); assert.ok(switched.bars >= 8, "the bar row is rebuilt for the new width");
  assert.equal(switched.curveFill, null, "and nothing is built for the style that is not showing");
  const back = h.json(`(function () {
    plyFxSetStyle("waterfall");
    var fx = PLY.fx;
    return { style: fx.style, strip: !!fx.strip, lut: fx.lut.length, fades: [!!fx.fadeX, !!fx.fadeY], bars: fx.bars, barFill: fx.barFill };
  })()`);
  assert.equal(back.style, "waterfall", "switching back rebuilds the waterfall");
  assert.equal(back.strip, true, "history starts fresh rather than showing stale columns");
  assert.ok(back.lut > 0 && back.fades[0] && back.fades[1]);
  assert.deepEqual([back.bars, back.barFill], [0, null], "and the bar resources go back the way they came");
  h.run("plyFxStop()");
  installFxStorage(h, { [key]: "curve" });
  const restored = h.json("(function () { window.__fx.cv = window.__fxCanvas(); var fx = plyFxStart(window.__fx.cv); return [fx.style, !!fx.curveFill, !!fx.curveA, fx.strip]; })()");
  assert.deepEqual(restored, ["curve", true, true, null], "a stored curve style starts the console as a curve, with no strip at all");
});

test("a broken or unknown stored backdrop style falls back to the waterfall without breaking the console", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  const key = h.run("PLY_FX_STYLE_KEY");
  installFxStorage(h, { [key]: "confetti" });
  assert.equal(h.run("plyFxStyle()"), "waterfall", "an unknown stored value is not a style");
  const refused = h.json("plyFxSetStyle('confetti')");
  assert.deepEqual(refused, { style: "waterfall", saved: true }, "and asking for one writes the default rather than the nonsense");
  assert.equal(h.json(`window.__fxStore.get(${JSON.stringify(key)})`), "waterfall");
  h.run("delete localStorage");
  assert.equal(h.run("plyFxStyle()"), "waterfall", "no storage at all still answers a drawable style");
  assert.deepEqual(h.json("plyFxSetStyle('bars')"), { style: "bars", saved: false }, "and a switch still applies, it just cannot persist");
  installFxStorage(h, {}, { get: true });
  assert.equal(h.run("plyFxStyle()"), "waterfall", "a throwing read falls back instead of failing open");
  installFxStorage(h, {}, { set: true });
  const started = h.json("(function () { window.__fx.cv = window.__fxCanvas(); var fx = plyFxStart(window.__fx.cv); var out = plyFxSetStyle('curve'); return [out.saved, fx.style, !!fx.curveFill]; })()");
  assert.deepEqual(started, [false, "curve", true], "a throwing write reports itself and still switches the picture");
});

test("the 简约细柱 backdrop paints one thin bar per slot and none of the waterfall machinery", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  h.run("var __realFxStart = plyFxStart; plyFxStart = function () { return __realFxStart(window.__fxCanvas()); };");
  installFxStorage(h, { [h.run("PLY_FX_STYLE_KEY")]: "bars" });
  const key = deviceKey("a");
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.6, seq: 4,
    bands: Array.from({ length: 48 }, (_, i) => Number((0.1 + 0.8 * Math.exp(-Math.pow((i - 34) / 3, 2))).toFixed(3))) };
  await h.run("openPlayer('a::hw:1')"); await flush();
  const started = h.json("(function () { var fx = PLY.fx; return { style: fx.style, strip: fx.strip, bars: fx.bars, w: fx.w }; })()");
  assert.equal(started.style, "bars", "a fresh console takes the stored style");
  assert.equal(started.strip, null, "the bars console never allocates a history buffer");
  assert.equal(started.bars, Math.round(started.w / h.run("PLY_FX_BAR_PITCH")), "one bar slot per pitch across the card");
  await h.run("refreshPlayerSpectrum()");
  const painted = h.json("(function () { var fx = PLY.fx; plyFxDraw(fx, 1000); plyFxDraw(fx, 1040); return { columns: window.__fxStripColumns(), polls: fx.seq }; })()");
  assert.equal(painted.columns, 0, "the poll writes no column into a strip that does not exist");
  const frames = fxFrames(h);
  assert.equal(frames.draws, 0, "no strip is composited");
  assert.ok(frames.comps.indexOf("destination-out") < 0, "the bar row is never masked, so it needs no erase gradient");
  assert.equal(frames.strokes, 0, "no grid and no outline: the bars are a single flat fill each");
  assert.equal(frames.rects, started.bars, "exactly one rectangle per slot, and no second pass over them");
  const rects = fxRects(h);
  assert.equal(rects.length, started.bars, "one rectangle per slot, none skipped");
  const pitch = h.run("PLY.fx.w / PLY.fx.bars"), duty = h.run("PLY_FX_BAR_DUTY");
  const bottoms = rects.map(r => r[1] + r[3]);
  assert.ok(bottoms.every(b => Math.abs(b - bottoms[0]) < 0.01), "the row stands on one baseline");
  assert.ok(rects.every(r => Math.abs(r[2] - Math.max(1, pitch * duty)) < 0.01), "the bars are thin and of one width");
  assert.ok(rects.every(r => r[2] < pitch / 2), "and each leaves more gap than ink, which is what keeps the row quiet");
  const tallest = rects.reduce((best, r, i) => (r[3] > rects[best][3] ? i : best), 0);
  assert.ok(Math.abs(tallest / (rects.length - 1) - 34 / 47) < 0.12, "the tall bar sits at the hot band, not at the card edge");
  assert.ok(rects[tallest][3] > rects[0][3] * 3 && rects[tallest][3] > rects[rects.length - 1][3] * 3, "energy reads as height");
  assert.ok(rects.every(r => r[3] >= h.run("PLY_FX_BAR_MIN")), "every slot keeps a floor so the row never vanishes on silence");
  const span = h.run("PLY.fx.h * PLY_FX_BAR_SPAN");
  assert.ok(rects.every(r => r[3] <= span + 0.01), "and no bar outgrows its allotted band");
  // Colour: one vertical gradient, three stops, faint -> amber -> cyan, and quiet.
  assert.equal(frames.grads.length, 1, "the row shares a single gradient");
  const grad = frames.grads[0];
  assert.equal(grad[1], grad[3], "which runs vertically, so height picks the colour");
  const stops = frames.stops.map(s => ({ at: Number(s[1]), rgb: (s[2].match(/[\d.]+/g) || []).map(Number) }));
  assert.equal(stops.length, 3);
  assert.deepEqual(stops.map(s => s.at), [0, 0.5, 1]);
  assert.deepEqual(stops.map(s => s.rgb.slice(0, 3)), [[0, 204, 221], [255, 170, 0], [102, 119, 136]], "cyan at the top of a full bar, amber through the middle, faint slate at the floor");
  assert.ok(stops.every(s => s.rgb[3] <= 0.45), "and the whole row stays translucent: it is a backdrop, not the queue");
  assert.ok(frames.alphas.every(a => a > 0.6 && a <= 1), "the row breathes with the track level but never goes loud");
});

test("the 镜面柔光曲线 backdrop fills, mirrors and edges one smoothed curve", async t => {
  const h = harness(t); await h.live();
  installFakeFx(h);
  h.run("var __realFxStart = plyFxStart; plyFxStart = function () { return __realFxStart(window.__fxCanvas()); };");
  installFxStorage(h, { [h.run("PLY_FX_STYLE_KEY")]: "curve" });
  const key = deviceKey("a");
  h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.8, seq: 3,
    bands: Array.from({ length: 48 }, (_, i) => Number((0.15 + 0.75 * Math.exp(-Math.pow((i - 12) / 5, 2))).toFixed(3))) };
  await h.run("openPlayer('a::hw:1')"); await flush();
  await h.run("refreshPlayerSpectrum()");
  const built = h.json("(function () { var fx = PLY.fx; plyFxDraw(fx, 1000); return { bars: fx.bars, strip: fx.strip, points: PLY_FX_CURVE_POINTS }; })()");
  assert.equal(built.strip, null); assert.equal(built.bars, 0, "the curve borrows nothing from the other two styles");
  const frames = fxFrames(h);
  assert.equal(frames.draws, 0, "no history is composited");
  assert.ok(frames.comps.indexOf("destination-out") < 0, "and nothing is erased: the shape is drawn, not cut out");
  assert.equal(frames.fills, 2, "one solid body under the line, one translucent mirror");
  assert.equal(frames.strokes, 2, "and two passes on the line itself: the glow, then the thin highlight");
  assert.equal(frames.beziers, (built.points - 1) * 3, "each pass traces the same spline through every sample");
  assert.equal(frames.widths.length, 2);
  assert.ok(frames.widths[1] < frames.widths[0], "the highlight is finer than the glow it sits on");
  assert.ok(frames.widths.every(wd => wd <= 2), "both edges stay thin");
  const lit = frames.shadows.filter(s => s > 0);
  assert.equal(lit.length, 1, "exactly one glow pass per frame");
  assert.ok(frames.shadows.includes(0), "and the shadow is switched back off before the mirror and the next frame");
  assert.ok(frames.alphas.includes(h.run("0.6")), "the mirror is the pass that carries the transparency");
  // Geometry: the body stands on the card's bottom edge, the mirror hangs under the
  // baseline, and the two are the same shape folded about it.
  const passes = fxCurve(h);
  assert.equal(passes.length, 3, "body, mirror, edge");
  const base = h.run("PLY.fx.h * PLY_FX_CURVE_BASE"), span = h.run("PLY.fx.h * PLY_FX_CURVE_SPAN");
  assert.ok(passes[0].first[5] < base && passes[0].last[5] < base, "the curve itself rides above the baseline");
  assert.ok(passes[1].first[5] >= base && passes[1].last[5] >= base, "the reflection is folded below it");
  assert.deepEqual(passes[0].last, passes[2].last, "the highlighted edge is the same curve the body was filled under");
  assert.ok(Math.abs(passes[0].last[4] - h.run("PLY.fx.w")) < 0.01, "the spline spans the card from edge to edge");
  const lo = passes[1].segments.reduce((max, s) => Math.max(max, s[5]), 0);
  assert.ok(lo <= base + span * h.run("PLY_FX_CURVE_MIRROR") + 0.01, "and stays inside the mirror's allotted depth");
  const colours = frames.stops.map(s => (s[2].match(/[\d.]+/g) || []).map(Number));
  const seen = colours.map(c => c.slice(0, 3).join(","));
  assert.ok(seen.some(s => s === "238,68,170"), "magenta heads the palette under the line");
  assert.ok(seen.some(s => s === "0,204,221") && seen.some(s => s === "255,170,0") && seen.some(s => s === "102,119,136"),
    "and it steps through cyan, amber and faint slate, the same four tokens the waterfall uses");
  assert.equal(frames.grads.length, 2, "one gradient for the body, one for the reflection");
  assert.ok(frames.grads.every(g => g[1] === g[3]), "both run vertically");
});

test("every backdrop style holds the frame budget, stops on a hidden page and stays still under reduced motion", async t => {
  for (const style of ["waterfall", "bars", "curve"]) {
    const h = harness(t); await h.live();
    installFakeFx(h);
    h.run("var __realFxStart = plyFxStart; plyFxStart = function () { return __realFxStart(window.__fxCanvas()); };");
    installFxStorage(h, { [h.run("PLY_FX_STYLE_KEY")]: style });
    const key = deviceKey("a");
    h.spectra[key] = { active: true, session_id: "session-a", track_id: "song-a", playing: true, paused: false, level: 0.5, seq: 1,
      bands: Array.from({ length: 48 }, (_, i) => Number((0.2 + 0.6 * Math.exp(-Math.pow((i - 20) / 6, 2))).toFixed(3))) };
    await h.run("openPlayer('a::hw:1')"); await flush();
    assert.equal(h.run("PLY.fx.style"), style, style + " starts from the stored preference");
    const budget = h.json(`(function () {
      var fx = PLY.fx, ts = 20000, painted = window.__fx.ops.length, rafs = window.__fx.rafs.length;
      fx.last = 0; fx.frame(ts);
      var firstFrame = window.__fx.ops.length > painted;
      for (var i = 0; i < 10; i++) { ts += PLY_FX_FRAME_MS + 7; fx.frame(ts); }
      var advanced = window.__fx.ops.length;
      for (var j = 0; j < 6; j++) { ts += 4; fx.frame(ts); }
      return {
        firstFrame: firstFrame,
        due: advanced > painted,
        throttled: window.__fx.ops.length === advanced,
        rearms: window.__fx.rafs.length - rafs,
        calls: 17
      };
    })()`);
    assert.ok(budget.firstFrame, style + " paints a frame as soon as one is due");
    assert.equal(budget.due, true, style + " keeps painting at the frame budget");
    assert.equal(budget.throttled, true, style + " ignores frames that arrive early");
    assert.equal(budget.rearms, budget.calls, style + " re-arms exactly one animation frame per call, never a second loop");
    const hidden = h.json(`(function () {
      var fx = PLY.fx, before = window.__fx.ops.length;
      document.hidden = true; fx.last = 0; fx.frame(60000);
      var whileHidden = window.__fx.ops.length;
      document.hidden = false; fx.last = 0; fx.frame(60000);
      return { stopped: whileHidden === before, resumed: window.__fx.ops.length > whileHidden };
    })()`);
    assert.equal(hidden.stopped, true, style + " draws nothing while the tab is hidden");
    assert.equal(hidden.resumed, true, style + " picks the loop back up when it is shown again");
    h.run("document.hidden = false; plyFxStop(); window.__fx.reduced = true; window.__fx.cv = window.__fxCanvas(); plyFxStart(window.__fx.cv);");
    const idle = h.json("window.__fx.rafs.length");
    h.spectra[key] = { ...h.spectra[key], seq: 2, bands: Array.from({ length: 48 }, (_, i) => Number((0.2 + 0.7 * Math.exp(-Math.pow((i - 40) / 4, 2))).toFixed(3))) };
    await h.run("refreshPlayerSpectrum()");
    const still = h.json(`(function () {
      var fx = PLY.fx;
      return { motion: fx.motion, rafs: window.__fx.rafs.length - ${idle}, style: fx.style, shown: fx.shown, target: fx.target };
    })()`);
    assert.equal(still.motion, false, style + " respects reduced motion");
    assert.equal(still.rafs, 0, style + " schedules no loop under reduced motion");
    assert.deepEqual(still.shown, still.target, style + " shows the live spectrum outright instead of easing toward it");
    const ops = h.run("window.__fx.ops.length");
    h.run("plyFxDraw(PLY.fx, 60000)");
    assert.ok(h.run("window.__fx.ops.length") > ops, style + " still repaints its single static frame on demand");
    h.run("plyFxStop(); document.hidden = false; window.__fx.reduced = false;");
  }
});

test("the three backdrop styles ship together, described in every language, behind a bumped shell cache", () => {
  // 阶段 C (方案 §4.4): the canvas engine moved to core/spectrum.js; these
  // source guards track the engine itself, the picker guards stay on app-side files.
  // 阶段 D2c 子轮二：引擎不再是 assets 下的经典副本，读包源（映射见 vm-assets.cjs）。
  const spectrum = assetSource("spectrum.js");
  const experience = fs.readFileSync(path.join(assets, "experience.js"), "utf8");
  const i18n = fs.readFileSync(path.join(assets, "i18n-settings.js"), "utf8");
  const css = fs.readFileSync(path.join(assets, "settings.css"), "utf8");
  assert.match(spectrum, /const PLY_FX_STYLES = \["waterfall", "bars", "curve"\];/, "one list declares every drawable style");
  assert.match(spectrum, /const PLY_FX_STYLE_DEFAULT = "waterfall";/, "and the waterfall stays the shipped default");
  for (const fn of ["function plyFxDrawBars", "function plyFxCurvePath", "function plyFxDrawCurve", "function plyFxApplyStyle"]) {
    assert.ok(spectrum.includes(fn), fn + " must ship with the picker that offers it");
  }
  assert.match(spectrum, /if \(style === "bars"\) \{ plyFxDrawBars\(fx\); return; \}/);
  assert.match(spectrum, /if \(style === "curve"\) \{ plyFxDrawCurve\(fx\); return; \}/);
  // The waterfall fixes this batch inherits: the strip scrolls as a copy rather than
  // accumulating itself, and the erase masks stay destination-out with a symmetric fade.
  assert.match(spectrum, new RegExp('ctx\\.globalCompositeOperation = "copy";\\s*ctx\\.drawImage\\(strip\\.canvas, -1, 0\\);\\s*ctx\\.globalCompositeOperation = "source-over";'), "the history still scrolls without stacking alpha");
  assert.match(spectrum, /ctx\.globalCompositeOperation = "destination-out";/, "the peak mask still erases instead of painting");
  assert.match(experience, /function experienceBackdropCard\(\)/, "the settings page owns the picker");
  assert.match(experience, /data-change="xp-backdrop-style"/);
  assert.match(experience, /data-act="xp-backdrop-choice"/);
  assert.match(css, /\.settings-backdrop-card/, "the card is styled in the settings sheet, not inline");
  assert.match(css, /\.xp-fx-swatch-bars/, "each option pictures itself");
  const zh = ["瀑布频谱", "简约细柱", "镜面柔光曲线", "播放控制台背景", "背景效果"];
  for (const key of zh) {
    assert.ok(i18n.includes('"' + key + '": ['), key + " carries translations");
    const line = i18n.split("\n").find(l => l.trim().startsWith('"' + key + '": ['));
    assert.match(line.trim(), /^"[^"]+": \["[^"]+", "[^"]+"\],$/, key + " ships a traditional and an english rendering too");
  }
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  const version = /CACHE_VERSION = "v(\d+)"/.exec(sw);
  assert.ok(version, "the shell cache is still a single bumpable constant");
  assert.ok(Number(version[1]) >= 99, "the selectable console backdrop ships in v99 or later");
});

test("the console's now-playing fields jump into the library browse filters", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{
    track_id: "song-a", title: "Live title", artist: "Live artist", album: "Live album",
    album_artist: "Album artist", genre: "Jazz;Rock", year: 2024, duration_ms: 180000
  }], position: 0 };
  await h.tick();
  assert.match(h.el("ply-artist").innerHTML, /data-act="ply-artist-open" data-name="Live artist"/);
  assert.match(h.el("ply-album").innerHTML, /data-act="ply-album-open" data-artist="Album artist" data-album="Live album"/);
  assert.equal(h.run(`[...document.querySelectorAll("#ply-tags [data-act]")].map(el => el.getAttribute("data-act") + ":" + el.getAttribute("data-name")).join(",")`),
    "ply-year-open:2024,ply-genre-open:Jazz,ply-genre-open:Rock");
  h.run(`onClick({target: document.querySelector('#ply-artist [data-act="ply-artist-open"]'), preventDefault(){}})`);
  assert.equal(h.run("S.view"), "library");
  assert.equal(h.run("S.libTab"), "albums");
  assert.equal(h.run("LB.states.albums.frames[1].query.artist"), "Live artist");
  assert.equal(h.run("LB.states.albums.frames[1].query.artist_mode"), "track", "the console shows the track artist");
  assert.equal(h.run("document.getElementById('ply-body')"), null, "opening the library closes the console");
  h.run(`ACT["ply-genre-open"]({ name: "Rock" })`);
  assert.equal(h.run("LB.states.albums.frames.at(-1).query.genre"), "Rock");
  h.run(`ACT["ply-album-open"]({ artist: "Album artist", album: "Live album" })`);
  assert.equal(h.run("LB.states.albums.frames.at(-1).query.category"), "tracks");
  assert.equal(h.run("LB.states.albums.frames.at(-1).query.album"), "Live album");
  h.run(`ACT["ply-year-open"]({ name: "2024" })`);
  assert.equal(h.run("LB.states.albums.frames.at(-1).query.year"), 2024);
  const frames = h.run("LB.states.albums.frames.length");
  h.run(`ACT["ply-year-open"]({ name: "0" })`);
  assert.equal(h.run("LB.states.albums.frames.length"), frames, "an unknown year must not open an empty list");
});

test("the console reports the source sample rate, bit depth and channels", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = h.play({ rate: 48000, channels: 2, source_rate: 96000, source_bits: 24 });
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 180000 }], position: 0 };
  await h.tick();
  assert.match(h.el("ply-tags").innerHTML, /96 kHz \/ 24 bit \/ —/, "the output stream must not masquerade as the source");
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 180000, rate: 44100, bits: 16, channels: 2 }], position: 0 };
  await h.tick();
  assert.match(h.el("ply-tags").innerHTML, /44\.1 kHz \/ 16 bit \/ 2 ch/);
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 180000, rate: 192000 }], position: 0 };
  await h.tick();
  assert.match(h.el("ply-tags").innerHTML, /192 kHz \/ 24 bit \/ —/, "unprobed fields stay visible as placeholders");
});

test("an unchanged console poll leaves the clickable fields and their focus alone", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')"); await h.tick();
  const fields = ["ply-title", "ply-artist", "ply-album", "ply-tags"];
  const writes = () => fields.map(id => h.el(id).htmlWrites);
  const before = writes();
  h.run(`document.querySelector('#ply-artist button').focus()`);
  const focused = h.document.activeElement;
  assert.equal(focused.dataset.act, "ply-artist-open");
  await h.tick();
  assert.deepEqual(writes(), before, "a poll with nothing new must not rewrite the fields");
  assert.equal(h.document.activeElement, focused, "the keyboard focus stays on the same node");
  h.queues[deviceKey("a")] = { tracks: [{ track_id: "song-a", duration_ms: 180000, rate: 96000 }], position: 0 };
  await h.tick();
  assert.ok(writes()[3] > before[3], "a changed field is repainted");
});

test("the console cover survives a queue row without a cover hash", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = { connected: true, playing: true, state: "playing", track_id: "song-a", title: "Live title", artist: "Live artist", album: "Live album", duration_ms: 180000, rate: 48000, pts: 480000, volume: 60, cover_hash: "status-cover" };
  h.run(`S.tracks = []; PB.track = null; PB.trackID = ""`);
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 180000, cover_hash: null }], position: 0 };
  await h.tick();
  assert.match(h.el("ply-cover").innerHTML, /status-cover/, "a null hash on the row must not drop the art");
  h.run(`S.tracks = [{ id: "song-a", cover_hash: "library-cover" }]`);
  await h.tick();
  assert.match(h.el("ply-cover").innerHTML, /library-cover/);
  assert.doesNotMatch(h.el("ply-cover").innerHTML, /status-cover/, "the library row is the closer truth than the status");
  const writes = h.el("ply-cover").htmlWrites;
  await h.tick();
  assert.equal(h.el("ply-cover").htmlWrites, writes, "an unchanged poll leaves the <img> node alone");
});

test("the console falls back to the library row when the live status omits year and genre", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = { connected: true, playing: true, state: "playing", track_id: "song-a", title: "Live title", artist: "Live artist", album: "Live album", duration_ms: 180000, rate: 48000, pts: 480000, volume: 60 };
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 180000 }], position: 0 };
  h.run(`S.tracks = [{ id: "song-a", year: 1999, genre: "Blues" }]`);
  await h.tick();
  assert.match(h.el("ply-tags").innerHTML, /1999/);
  assert.match(h.el("ply-tags").innerHTML, /data-act="ply-genre-open" data-name="Blues"/);
});

test("the fullscreen console rules keep the dock outside the scrolling main area", async t => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const depthAt = index => (css.slice(0, index).match(/\{/g) || []).length - (css.slice(0, index).match(/\}/g) || []).length;
  const fullscreen = css.indexOf(".modal.fullscreen-modal {");
  assert.ok(fullscreen > 0);
  assert.equal(depthAt(fullscreen), 0, "the console owns the viewport at every width");
  assert.equal(depthAt(css.indexOf(".ply-body > .ply {")), 0, "the shell reserves a row for the dock");
  assert.equal(depthAt(css.indexOf(".ply-dock {")), 0, "the dock is never inside the queue viewport");
  assert.doesNotMatch(css, /\.ply-left\b/);
  const split = css.indexOf("@media (min-width: 900px) and (min-height: 620px)");
  assert.ok(split > fullscreen, "two columns belong to wide consoles only");
  assert.ok(css.slice(split).includes("grid-template-columns: minmax(0, 1fr) clamp(360px, 42%, 560px)"), "the queue keeps its own full-height column");
  assert.ok(css.indexOf("\n.ply-queue.fade { -webkit-mask-image: none") > css.indexOf("@media (max-height: 640px)"), "short windows drop the queue fade");
});

test("the console stacks the cover above the track information at every width", async t => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  assert.match(css, /\.ply-now \{[^}]*flex-direction: column[^}]*align-items: center/, "cover and information share one centered column");
  assert.doesNotMatch(css, /\.ply-now \{[^}]*align-items: flex-start/, "no breakpoint puts the information beside the cover");
  const shortAt = css.indexOf("@media (max-height: 640px)");
  const narrowAt = css.indexOf("@media (max-width: 640px)", shortAt);
  const short = css.slice(shortAt, narrowAt);
  const narrow = css.slice(narrowAt);
  assert.ok(css.includes(".ply-now { --ply-cover-size: clamp(300px, min(30vw, 40vh), 420px)"), "the wide cover grew with the stacked layout");
  assert.ok(short.includes("--ply-cover-size: clamp(180px, 26vh, 220px)"), "short windows keep a visible cover without stealing queue rows");
  assert.ok(narrow.includes("--ply-cover-size: clamp(220px, 68vw, 320px)"), "phones get a near-full-width cover above the information");
  assert.match(css, /\.ply-meta \{[^}]*width: min\(100%, 620px\)/, "the information column stays readable beside a large cover");
  assert.match(css, /\.ply-cover \{[^}]*margin-block-start: auto/, "the pair of auto margins centres the block in the tall column");
  assert.match(css, /\.ply-meta \{[^}]*margin-block-end: auto/, "and collapses to the top once the column has to scroll");
});

test("the wide console scrolls the cover column instead of spilling onto the dock", async t => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const split = css.slice(css.indexOf("@media (min-width: 900px) and (min-height: 620px)"));
  assert.match(split, /\.ply-main \{[^}]*overflow: hidden/, "the two-column shell clips instead of painting over the dock");
  assert.match(split, /\.ply-now \{[^}]*overflow-y: auto[^}]*overscroll-behavior: contain/, "a tall cover-plus-information column scrolls on its own");
});

test("the dock keeps its information left of the controls and parks the faults on the selector", async t => {
  const sheet = name => assetSource(name).replace(/\/\*[\s\S]*?\*\//g, "");
  const css = sheet("style.css");
  assert.doesNotMatch(css, /\.player-bar-text \{[^}]*flex: 1 1 auto/, "the column hugs its glyphs again instead of spanning the row");
  assert.doesNotMatch(css, /\.player-bar-title \{[^}]*text-align: center/, "the track name reads left-aligned, as it did before the console work");
  assert.doesNotMatch(css, /\.player-bar-sub \{[^}]*text-align: center/, "and the artist line follows it");
  assert.ok(!css.includes(".player-bar-state") && !sheet("controller.css").includes(".player-bar-state"), "the status row leaves no rule at any breakpoint");
  const h = harness(t); await h.init();
  assert.equal(h.el("pb-state"), null, "the bar renders no status element");
  assert.match(h.el("pb-term").title, /播放设备：.*暂无可用播放设备/, "the row's device faults moved into the selector's tooltip");
});

test("the console puts its title and artist on the cover's axis, not beside the favourite", async t => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  assert.match(css, /\.ply-heading \{[^}]*display: grid[^}]*grid-template-columns: minmax\(0, 1fr\)/, "the heading is one column, so the favourite cannot steal a lane from the text");
  assert.match(css, /\.ply-heading-text \{[^}]*grid-area: 1 \/ 1/, "the title and artist own that whole column and centre on it");
  assert.match(css, /\.ply-fav \{[^}]*grid-area: 1 \/ 1[^}]*justify-self: end/, "the heart keeps its right-edge place as an overlay instead of a sibling box");
  assert.match(css, /\.ply-artist \{[^}]*padding-inline: var\(--ply-fav-clear/, "the one line that cannot wrap gets symmetric clearance, so its centre does not move");
});

test("an idle console plays the current queue entry and an empty queue keeps transport disabled", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "idle" });
  h.queues[deviceKey("a")] = { tracks: ["song-a", "song-b"], position: 1 };
  await h.tick();
  assert.equal(h.el("pb-pause").disabled, false);
  assert.equal(h.el("ply-pp").disabled, false);
  assert.equal(h.el("ply-pp").title, h.run("appT('m868')"));
  assert.equal(h.el("ply-pp").getAttribute("aria-label"), h.run("appT('m868')"));
  h.calls.length = 0;
  await h.run("ACT['play-pause']($('#ply-pp').dataset)");
  assert.deepEqual(h.posts(), [{ method: "POST", route: deviceRoute("a", "queue/jump"), body: { index: 1 } }]);
  h.queues[deviceKey("a")] = { tracks: [], position: 0 }; await h.tick();
  assert.equal(h.el("pb-pause").disabled, true);
  assert.equal(h.el("ply-pp").disabled, true);
  const before = h.posts().length; await h.run("playPause('a::hw:1')"); assert.equal(h.posts().length, before);
});

test("clearing a queue empties it and stops the current playing or paused track", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("confirmDlg = async () => true");
  const key = deviceKey("a");
  const idle = () => h.play({ playing: false, state: "idle", track_id: "", session_id: "", title: "", artist: "", album: "" });
  h.override = (method, route) => {
    if (method === "PUT" && route === "/nodes/a/queue") { h.queues[key] = { tracks: [], position: 0 }; return h.queues[key]; }
    if (method === "POST" && route === deviceRoute("a", "stop")) { h.plays[key] = idle(); return {}; }
  };
  for (const state of ["playing", "paused"]) {
    h.plays[key] = h.play({ playing: state === "playing", state });
    h.queues[key] = { tracks: [{ track_id: "song-a" }], position: 0 }; await h.tick();
    h.calls.length = 0;
    await h.run("queueClear('a::hw:1')");
    assert.deepEqual(h.calls.filter(c => ["PUT", "POST"].includes(c.method)).map(c => [c.method, c.route, c.body]), [
      ["PUT", "/nodes/a/queue", { track_ids: [], position: 0, device_key: key }],
      ["POST", deviceRoute("a", "stop"), {}]
    ]);
    assert.equal(h.el("pb-pause").disabled, true);
    assert.equal(h.el("ply-pp").disabled, true);
  }
  h.plays[key] = idle();
  h.queues[key] = { tracks: [{ track_id: "song-a" }], position: 0 }; await h.tick();
  h.calls.length = 0;
  await h.run("queueClear('a::hw:1')");
  assert.deepEqual(h.calls.filter(c => ["PUT", "POST"].includes(c.method)).map(c => [c.method, c.route, c.body]), [
    ["PUT", "/nodes/a/queue", { track_ids: [], position: 0, device_key: key }],
    ["POST", deviceRoute("a", "stop"), {}]
  ]);
});

test("the clear button keeps the played rows and the cursor, and only its trigger changed", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("confirmDlg = async () => true");
  const key = deviceKey("a");
  const rows = ids => ids.map(id => ({ track_id: id }));
  const shell = h.run("playerShell()");
  // 单击清未播放、双击清全部：触发器是一枚按钮，不再是两选弹层。
  assert.match(shell, /<button class="btn xs ghost" id="ply-clear" data-act="ply-clear"/, "clearing is one button with the double-click arbiter");
  assert.doesNotMatch(shell, /pb-clear|ply-clear-wrap/, "the two-choice popover is gone");
  assert.doesNotMatch(shell, /data-act="queue-clear-all"/, "the verbs are no longer menu items; the arbiter calls them");
  assert.equal(h.run("typeof ACT['ply-clear']"), "function", "the arbiter is wired into the action table");
  assert.equal(h.run("typeof ACT['queue-clear-all']"), "function", "the server-side verbs stay available to it");
  assert.equal(h.run("typeof ACT['queue-clear-pending']"), "function");
  assert.doesNotMatch(shell, /data-act="queue-clear"/, "the old single-shot verb is gone");
  h.override = (method, route, body) => {
    if (method === "PUT" && route === "/nodes/a/queue") {
      h.queues[key] = { tracks: body.track_ids.map(id => ({ track_id: id })), position: body.position };
      return h.queues[key];
    }
  };
  h.queues[key] = { tracks: rows(["song-a", "song-b", "song-c", "song-d"]), position: 1 };
  await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  await h.run("ACT['queue-clear-pending']({ id: '" + key + "' })");
  assert.deepEqual(h.calls.filter(queueWriteCall).map(c => [c.method, c.route, c.body]), [
    ["PUT", "/nodes/a/queue", { track_ids: ["song-a", "song-b"], position: 1, device_key: key }]
  ], "played rows and the current row survive, only the unplayed tail is dropped");
  assert.equal(h.calls.filter(c => c.route.split("?")[0].endsWith("/stop")).length, 0, "the current track keeps playing");
  assert.deepEqual(queueIds(h), ["song-a", "song-b"]);
  assert.equal(h.run("queuePosition(S.nodeQueue['" + key + "'])"), 1, "the cursor still points at the playing row");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyClearPendingDone', { count: '2' })"), "ok"], "the tail drop names how many rows it removed");
  h.calls.length = 0; h.actions.length = 0;
  await h.run("queueClearPending('a::hw:1')");
  assert.equal(h.calls.length, 0, "a cursor already on the last row never rewrites the table");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyClearPendingEmpty')"), "warn"]);
  h.queues[key] = { tracks: [], position: 0 }; await h.tick();
  h.actions.length = 0;
  await h.run("queueClearPending('a::hw:1')");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('m878')"), "warn"], "an empty queue keeps its own wording");
  h.override = (method, route) => {
    if (method === "PUT" && route === "/nodes/a/queue") { h.queues[key] = { tracks: [], position: 0 }; return h.queues[key]; }
    if (method === "POST" && route === deviceRoute("a", "stop")) { h.plays[key] = h.play({ playing: false, state: "idle", track_id: "" }); return {}; }
  };
  h.queues[key] = { tracks: rows(["song-a", "song-b"]), position: 0 }; await h.tick();
  h.calls.length = 0;
  await h.run("ACT['queue-clear-all']({ id: '" + key + "' })");
  assert.deepEqual(h.calls.filter(c => ["PUT", "POST"].includes(c.method)).map(c => [c.method, c.route, c.body]), [
    ["PUT", "/nodes/a/queue", { track_ids: [], position: 0, device_key: key }],
    ["POST", deviceRoute("a", "stop"), {}]
  ], "the first entry keeps the untouched full clear");
});

test("terminal detail opens the selected console in place; closing it keeps the dock and its poll alive", async t => {
  const h = harness(t); await h.live(); h.run("setView('nodes'); openDrawer('Terminal', '', '', '', {ctx:{kind:'node',id:'b'}})");
  const bar = h.el("player-bar"), timer = h.run("polls.get('playback').timer");
  await h.run("tcOpenTerminalPlayer('b','b::hw:1')");
  assert.equal(h.run("S.view"), "devices"); assert.equal(h.run("drawerCtx"), null); assert.equal(h.el("drawer-root").firstElementChild, null);
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("PLY.deviceKey"), deviceKey("b")); assert.ok(h.el("ply-body"));
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("polls.has('player:poll')"), false);
  h.run("closeModal()"); assert.equal(h.el("ply-body"), null); assert.equal(h.run("PLY.deviceKey"), "");
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.el("player-bar"), bar); assert.equal(h.run("polls.get('playback').timer"), timer);
  h.plays[deviceKey("b")] = h.play({ title: "Still playing" }); await h.tick(); assert.equal(h.el("pb-title").textContent, "Still playing");
});

test("console and dock reuse a pending playback read and every subsequent poll", async t => {
  const h = harness(t); await h.live(); h.run("setView('library')"); h.calls.length = 0;
  const pending = deferred(); h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const refresh = h.run("refreshPlayerBar()"), consoleWork = h.run("openPlayer('a::hw:1')");
  assert.equal(h.count(deviceRoute("a", "play")), 1); assert.equal(h.count(deviceRoute("a", "queue")), 1);
  pending.resolve(h.play()); await Promise.all([refresh, consoleWork]); h.override = null;
  assert.equal(h.run("S.view"), "library"); assert.equal(h.run("polls.has('player:poll')"), false);
  h.calls.length = 0; await h.tick();
  assert.deepEqual(h.calls.map(c => c.route), [deviceRoute("a", "play"), deviceRoute("a", "queue")]);
  assert.equal(h.el("pb-title").textContent, "Live title"); assert.equal(h.el("ply-title").innerHTML, "Live title");
});

test("closing a console before playback resolves never reopens it or clears the global target", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const work = h.run("openPlayer('a::hw:1')"); const root = h.el("ply-body"); h.run("closeModal()");
  pending.resolve(h.play()); await work;
  assert.equal(h.el("ply-body"), null); assert.equal(root.isConnected, false); assert.equal(h.run("PLY.deviceKey"), "");
  assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.el("pb-title").textContent, "Live title");
});

test("reopening the same target while loading cannot paint the detached earlier console root", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const first = h.run("openPlayer('a::hw:1')"), firstRoot = h.el("ply-body");
  const second = h.run("openPlayer('a::hw:1')"), secondRoot = h.el("ply-body"); const writes = firstRoot.htmlWrites;
  assert.notEqual(firstRoot, secondRoot); assert.equal(firstRoot.isConnected, false);
  pending.resolve(h.play()); await Promise.all([first, second]);
  assert.equal(h.el("ply-body"), secondRoot); assert.equal(firstRoot.htmlWrites, writes);
  assert.equal(secondRoot.htmlWrites, 1); assert.equal(h.run("PLY.deviceKey"), deviceKey("a"));
  assert.equal(h.run("polls.has('player:poll')"), false);
});

test("late optional console library data cannot repaint a newer same-target modal", async t => {
  const h = harness(t); await h.live(); const pending = deferred(); let reads = 0;
  h.override = (_, route) => route === "/playlists" && ++reads === 1 ? pending.promise : undefined;
  const first = h.run("openPlayer('a::hw:1')"); await flush(); const oldRoot = h.el("ply-body");
  const second = h.run("openPlayer('a::hw:1')"); await second; const currentRoot = h.el("ply-body"), writes = currentRoot.htmlWrites;
  pending.resolve([]); await first;
  assert.equal(h.el("ply-body"), currentRoot); assert.equal(currentRoot.htmlWrites, writes); assert.equal(oldRoot.isConnected, false);
  assert.equal(h.run("PLY.deviceKey"), deviceKey("a"));
});

test("opening the player pulls no track inventory and no browse window until the add panel opens", async t => {
  const h = harness(t); await h.live();
  await h.run("openPlayer('a::hw:1')");
  assert.equal(h.countPath("/tracks"), 0); assert.equal(h.countPath("/library/browse"), 0);
  await h.tick(); await h.tick();
  assert.equal(h.countPath("/tracks"), 0); assert.equal(h.countPath("/library/browse"), 0);
  h.run("plyAddToggle()"); await flush();
  assert.equal(h.countPath("/library/browse"), 1); assert.equal(h.countPath("/tracks"), 0);
  const route = h.calls.filter(c => c.route.startsWith("/library/browse")).at(-1).route;
  assert.match(route, /category=tracks/); assert.match(route, /page=1/); assert.match(route, /page_size=200/);
});

test("the add window pages on demand and the search box queries the browse endpoint debounced", async t => {
  const h = harness(t); await h.live();
  const page = n => ({ category: "tracks", page: n, page_size: 200, total: 450,
    items: Array.from({ length: 200 }, (_, i) => ({ kind: "track", track: { id: "t" + ((n - 1) * 200 + i), title: "Song " + ((n - 1) * 200 + i), artist: "A", album: "B", codec: "FLAC", duration_ms: 1000, decodable: true } })) });
  h.override = (method, route) => route.startsWith("/library/browse") ? page(new URLSearchParams(route.split("?")[1]).get("page")) : undefined;
  await h.run("openPlayer('a::hw:1')");
  h.run("plyAddToggle()"); await flush();
  assert.equal(h.run("PLY.addWin.items.length"), 200);
  assert.equal(h.run("PLY.addWin.total"), 450);
  assert.match(h.el("ply-add-list").innerHTML, /data-act="ply-add-more"/);
  assert.match(h.el("ply-add-cnt").textContent, /还有 250 首可加载/);
  await h.run(`ACT["ply-add-more"]()`);
  assert.equal(h.run("PLY.addWin.items.length"), 400);
  const moreRoute = h.calls.filter(c => c.route.startsWith("/library/browse")).at(-1).route;
  assert.match(moreRoute, /page=2/);
  // The search box debounces into a fresh paged query instead of filtering locally.
  h.run("S.tracks=[{id:'t0',title:'Song 0',decodable:true}]");
  h.run(`onInput({target: Object.assign($('#ply-add-search'), { id: "ply-add-search", value: "jazz" })})`);
  assert.equal(h.run("PLY.addWin.q"), "jazz");
  assert.equal(h.run("PLY.addTimer") > 0, true);
  h.now += 400; const timer = h.run("PLY.addTimer"); h.timeouts.get(timer).fn(); h.timeouts.delete(timer);
  await flush();
  const searchRoute = h.calls.filter(c => c.route.startsWith("/library/browse")).at(-1).route;
  assert.match(searchRoute, /q=jazz/); assert.match(searchRoute, /page=1/);
});

test("console terminal switch synchronizes the global dock without navigating or adding a timer", async t => {
  const h = harness(t); await h.live(); h.run("setView('settings')"); await h.run("openPlayer('a::hw:1')");
  const timer = h.run("polls.get('playback').timer");
  await h.run("ACT['ply-device-pick']({deviceKey:'b::hw:1'})");
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("PLY.deviceKey"), deviceKey("b"));
  assert.equal(h.el("ply-pp").dataset.id, deviceKey("b")); assert.equal(h.el("ply-node-label").textContent, "设备 b");
  assert.equal(h.run("S.view"), "settings"); assert.equal(h.run("polls.get('playback').timer"), timer); assert.equal(h.run("polls.has('player:poll')"), false);
});

test("offline or removed console targets disable live controls but preserve stop for the known session", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  for (const [nodes, devices] of [
    [[h.node("a", "offline"), h.node("b")], [h.device("a", { online: false }), h.device("b")]],
    [[h.node("b")], [h.device("b")]]
  ]) {
    h.nodes = nodes; h.devices = devices; h.deviceEvent(); await h.drainDeviceEvents();
    assert.equal(h.run("S.play['a::hw:1'].connected"), true, "exercise stale cached playback, not a new disconnected response");
    assert.equal(h.run("PB.deviceKey"), deviceKey("a")); assert.equal(h.run("PLY.deviceKey"), deviceKey("a")); assertDisabled(h);
    for (const id of ["ply-prev", "ply-next", "ply-pp", "ply-seek", "ply-volume"]) assert.equal(h.el(id).disabled, true, id);
    assert.equal(h.el("ply-stop").disabled, false, "stop must remain available after unplug or deactivation");
    assert.equal(h.el("ply-term-wrap").dataset.disabled, "0");
    assert.match(h.el("ply-term-menu").innerHTML, /b::hw:1/);
    assert.doesNotMatch(h.el("ply-term-menu").innerHTML, /a::hw:1/);
  }
  h.nodes = [h.node("a"), h.node("b")]; h.devices = [h.device("a"), h.device("b")]; h.deviceEvent(); await h.drainDeviceEvents();
  assert.equal(h.el("ply-pp").disabled, false); assert.equal(h.el("ply-next").disabled, false); assert.equal(h.el("ply-term-wrap").dataset.disabled, "0");
});

test("a status read that finishes after hot-removal preserves the session needed by stop", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')"); const pending = deferred();
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const refresh = h.run("refreshPlayerBar()"); await flush();
  h.nodes = [h.node("a", "offline"), h.node("b")]; h.devices = [h.device("b")]; h.run("PB.devices=[]; PB.registry=[];");
  pending.resolve(null); await refresh;
  assert.equal(h.run("S.play['a::hw:1'].connected"), false);
  assert.equal(h.run("S.play['a::hw:1'].playing"), false);
  assert.equal(h.run("S.play['a::hw:1'].track_id"), "song-a");
  assert.equal(h.run("S.play['a::hw:1'].session_id"), "session-a");
  assertDisabled(h);
  assert.equal(h.el("ply-stop").disabled, false, "stop must survive an in-flight status failure");
});

test("stop posts the stable device key without requiring current activation or presence", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.nodes = [h.node("a", "offline")]; h.devices = []; h.deviceEvent(); await h.drainDeviceEvents();
  h.run("syncPlayUI = async () => {}"); h.calls.length = 0; h.actions.length = 0;
  await h.run("playStop('a::hw:1')");
  assert.deepEqual(h.calls, [{ method: "POST", route: deviceRoute("a", "stop"), body: {} }]);
  assert.equal(h.actions.length, 1);
});

test("late playback for an earlier console target cannot replace a newly opened target", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const oldWork = h.run("openPlayer('a::hw:1')"), oldRoot = h.el("ply-body");
  await h.run("openPlayer('b::hw:1')"); const currentRoot = h.el("ply-body");
  pending.resolve(h.play({ title: "Late A" })); await oldWork;
  assert.equal(h.el("ply-body"), currentRoot); assert.equal(oldRoot.isConnected, false);
  assert.equal(h.run("PLY.deviceKey"), deviceKey("b")); assert.equal(h.run("PB.deviceKey"), deviceKey("b"));
  assert.equal(h.el("ply-title").innerHTML, "Target B"); assert.equal(h.el("pb-title").textContent, "Target B");
  assert.equal(h.el("ply-pp").dataset.id, deviceKey("b")); assert.equal(h.run("polls.has('player:poll')"), false);
});

test("switching the dock while the console is open synchronizes its target and command routing", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  await h.run("ACT['pb-device-pick']({deviceKey:'b::hw:1'})");
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("PLY.deviceKey"), deviceKey("b"));
  assert.equal(h.el("ply-pp").dataset.id, deviceKey("b"));
  assert.equal(h.el("ply-title").innerHTML, "Target B");
  await h.run("ACT['play-pause']($('#ply-pp').dataset)");
  assert.deepEqual(h.posts().map(c => c.route), [deviceRoute("b", "pause")]);
});

test("clearing the global target closes an open console instead of leaving commands bound to the old terminal", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  await h.run("ACT['pb-device-pick']({deviceKey:''})");
  assert.equal(h.run("PB.deviceKey"), ""); assert.equal(h.run("PLY.deviceKey"), "");
  assert.equal(h.el("ply-body"), null); assertDisabled(h);
});

test("current-track metadata uses the library cache or one targeted read per track change", async t => {
  const h = harness(t); h.nodes = [h.node("a")]; h.plays[deviceKey("a")] = h.play();
  h.run("S.tracks=[{id:'song-a',cover_hash:'cached-art'}]"); await h.init();
  assert.equal(h.count("/tracks/song-a"), 0); assert.match(h.el("pb-cover").innerHTML, /cached-art/);
  h.run("S.tracks=[]"); h.plays[deviceKey("a")] = h.play({track_id:"new/song", session_id:"new-session"});
  await h.tick(); await h.tick();
  assert.equal(h.count("/tracks/new%2Fsong"), 1); assert.equal(h.run("PB.track.id"), "new/song");
  assert.equal(h.count("/tracks"), 0); assert.equal(h.run("S.tracks.length"), 0);
});

test("missing current-track metadata leaves live controls available without retrying every tick", async t => {
  const h = harness(t); h.nodes = [h.node("a")]; h.plays[deviceKey("a")] = h.play();
  h.override = (_, route) => { if (route === "/tracks/song-a") throw new Error("track removed"); };
  await h.init(); await h.tick();
  assert.equal(h.count("/tracks/song-a"), 1); assert.equal(h.run("playerBarConnected()"), true);
  assert.equal(h.el("pb-title").textContent, "Live title"); assert.equal(h.el("pb-pause").disabled, false);
  assert.equal(h.run("PB.track"), null);
});

test("late current-track metadata cannot replace a newly selected terminal's cover", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.plays[deviceKey("a")] = h.play({track_id:"slow-track"});
  h.override = (_, route) => route === "/tracks/slow-track" ? pending.promise : undefined;
  const old = h.run("refreshPlayerBar()"); await flush();
  await h.run("selectPlayerBar('b::hw:1')");
  pending.resolve({id:"slow-track",cover_hash:"stale-cover"}); await old;
  assert.equal(h.run("PB.deviceKey"), deviceKey("b")); assert.equal(h.run("PB.trackID"), "song-b");
  assert.match(h.el("pb-cover").innerHTML, /cover-song-b/); assert.doesNotMatch(h.el("pb-cover").innerHTML, /stale-cover/);
});

test("changing view during console loading closes the modal but leaves playback refreshing on that view", async t => {
  const h = harness(t); await h.live(); const pending = deferred();
  h.override = (_, route) => route === deviceRoute("a", "play") ? pending.promise : undefined;
  const work = h.run("openPlayer('a::hw:1')"); h.run("setView('audit')");
  pending.resolve(h.play({ title: "Late but current playback" })); await work;
  assert.equal(h.run("S.view"), "audit"); assert.equal(h.el("ply-body"), null); assert.equal(h.run("PLY.deviceKey"), "");
  assert.equal(h.el("pb-title").textContent, "Late but current playback"); assert.equal(h.run("PB.deviceKey"), deviceKey("a"));
});


test("mode icon menu reflects and updates the per-terminal mode; codec badge only when detected", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")];
  h.plays[deviceKey("a")] = h.play({ mqa: true });
  h.queues[deviceKey("a")] = { tracks: ["song-a"], position: 0, mode: "loop_all" };
  await h.init();

  const badge = h.el("pb-mqa"), wrap = h.el("pb-mode");
  assert.equal(badge.hidden, false);
  assert.match(badge.innerHTML, /MQA/);
  assert.equal(badge.classList.contains("codec-icon"), false, "wrapper must not carry badge styling");
  assert.equal(badge.querySelectorAll(".codec-icon").length, 1, "exactly one framed badge");
  assert.equal(wrap.dataset.disabled, "0");
  assert.match(h.el("pb-mode-btn").getAttribute("aria-label"), /列表循环/);
  assert.equal(wrap.querySelectorAll("[data-mode]").length, 4);
  assert.equal(wrap.querySelector('[data-mode="loop_all"]').classList.contains("active"), true);
  assert.equal(wrap.querySelector('[data-mode="sequence"]').classList.contains("active"), false);

  await h.run("ACT['pb-mode-set']({mode:'shuffle'})");
  const call = h.calls.find(c => c.route === "/nodes/a/queue/mode");
  assert.deepEqual(call.body, { mode: "shuffle", device_key: deviceKey("a") });
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "shuffle");

  h.run("S.play['a::hw:1'] = { ...S.play['a::hw:1'], mqa: false, dop: false, converted: false }; paintPlayerBar()");
  assert.equal(badge.hidden, true, "MQA icon must stay hidden for non-MQA sources");
});

// 设备开了「MQA 软件处理」：徽标仍在但说明降级事实，音量滑杆不再锁死。
test("degraded MQA badge tells the truth and leaves volume adjustable", async t => {
  const h = harness(t);
  await h.live();
  h.plays[deviceKey("a")] = h.play({ mqa: true, mqa_degraded: true });
  await h.tick();
  const badge = h.el("pb-mqa");
  assert.equal(badge.hidden, false);
  assert.match(badge.innerHTML, /MQA/);
  assert.match(badge.title, /软件处理/);
  assert.equal(h.el("pb-volume").disabled, false, "degraded play must leave the volume slider open");
  await h.run("openPlayer('a::hw:1')");
  await h.tick();
  assert.equal(h.el("ply-volume").disabled, false, "the full player keeps its slider open for degraded play");
  assert.match(h.el("ply-badges").innerHTML, /软件处理播放/, "the full player badge tooltip states the degradation");
  assert.doesNotMatch(h.el("ply-badges").innerHTML, /位完美/, "no bit-perfect claim rides on a degraded stream");
  h.plays[deviceKey("a")] = h.play({ mqa: true });
  await h.tick();
  assert.doesNotMatch(badge.title, /软件处理/, "strict badge must not claim degradation");
  assert.equal(h.el("pb-volume").disabled, false, "a strict play no longer freezes the slider; the server degrades on change");
  assert.equal(h.el("ply-volume").disabled, false, "and the full player keeps its slider open too");
  assert.match(h.el("ply-badges").innerHTML, /未确认位完美|位完美直通/);
});

test("plug fallback disclosure surfaces as a player bar badge with device tooltip", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")];
  h.plays[deviceKey("a")] = h.play({ mqa: false, dop: false, converted: false, output_fallback: "plug:hw:0,0" });
  h.queues[deviceKey("a")] = { tracks: ["song-a"], position: 0, mode: "sequence" };
  await h.init();
  const badge = h.el("pb-mqa");
  assert.equal(badge.hidden, false, "the fallback disclosure must show even without mqa/dop/converted");
  assert.match(badge.innerHTML, /回落输出/);
  assert.match(badge.title, /plug:hw:0,0/);
  h.run("S.play['a::hw:1'] = { ...S.play['a::hw:1'], output_fallback: '' }; paintPlayerBar()");
  assert.equal(badge.hidden, true, "the disclosure must end with the session");
});

test("T4 seeking transient badges show while audio catches up and stay hidden when paused", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.plays[key] = h.play({ seeking: true });
  await h.tick();
  assert.match(h.el("ply-badges").innerHTML, /正在跳转/, "a live seek shows the transient badge");
  h.plays[key] = h.play({ seeking: false });
  await h.tick();
  assert.equal(h.el("ply-badges").innerHTML.includes("正在跳转"), false,
    "the badge ends with the first post-seek frame");
  h.plays[key] = h.play({ seeking: true, playing: false, state: "paused" });
  await h.tick();
  assert.equal(h.el("ply-badges").innerHTML.includes("正在跳转"), false,
    "a paused session shows the pause badge, not seeking");
});

test("two devices on one terminal isolate status queue volume mode and sleep", async t => {
  const h = harness(t); h.nodes = [h.node("a")];
  const first = "a::hw:1", second = "a::hw:2";
  h.devices = [h.device("a"), h.device("a", { device_key: second, hw: "hw:2", name: "第二设备" })];
  h.plays[first] = h.play({ title: "First DAC", volume: 31, sleep_stop_at: 111 });
  h.plays[second] = h.play({ title: "Second DAC", track_id: "song-b", session_id: "session-b", volume: 72, sleep_stop_at: 222 });
  h.queues[first] = { tracks: ["song-a", "song-b"], position: 0, mode: "loop_all" };
  h.queues[second] = { tracks: ["song-b"], position: 0, mode: "shuffle" };
  await h.init();
  assert.equal(h.run("PB.deviceKey"), first);
  await h.run(`selectPlayerBar('${second}')`);
  assert.equal(h.el("pb-title").textContent, "Second DAC");
  assert.ok(h.calls.some(c => c.route === deviceRoute("a", "play", first)));
  assert.ok(h.calls.some(c => c.route === deviceRoute("a", "play", second)));
  await beginControl(h, "volume", 44);
  await h.run("ACT['pb-mode-set']({mode:'loop_one'})");
  await h.run(`sleepSet('${second}',30)`);
  await h.run(`sleepCancel('${second}')`);
  await h.run(`queueJump('${first}',1)`);
  assert.deepEqual(h.calls.filter(c => ["POST", "PUT", "DELETE"].includes(c.method)).map(c => [c.method, c.route, c.body]), [
    ["POST", "/nodes/a/volume", { volume: 44, device_key: second }],
    ["POST", "/nodes/a/queue/mode", { mode: "loop_one", device_key: second }],
    ["PUT", "/nodes/a/sleep", { minutes: 30, device_key: second }],
    ["DELETE", deviceRoute("a", "sleep", second), {}],
    ["POST", deviceRoute("a", "queue/jump", first), { index: 1 }]
  ]);
  assert.equal(h.run(`S.play['${first}'].volume`), 31);
  assert.equal(h.run(`S.play['${first}'].sleep_stop_at`), 111);
  assert.equal(h.run(`S.nodeQueue['${first}'].mode`), "loop_all");
});

test("queue jump and playlist add append to the selected device", async t => {
  const h = harness(t); await h.live();
  await h.run("queueJump('a::hw:1',1)");
  assert.deepEqual(h.posts().at(-1), { method: "POST", route: deviceRoute("a", "queue/jump"), body: { index: 1 } });
  h.override = (_, route) => route === "/playlists/pl" ? { id: "pl", name: "Road", items: [{ track_id: "song-a", missing: false }, { track_id: "song-b", missing: false }] } : undefined;
  await h.run("openPlayer('a::hw:1')");
  assert.equal(h.el("ply-load"), null);
  assert.ok(h.el("ply-add-tab-tracks"));
  assert.ok(h.el("ply-add-tab-playlists"));
  await h.run("plyAddPlaylist('pl')");
  assert.deepEqual(h.posts().at(-1), { method: "POST", route: "/nodes/a/queue/batch", body: { track_ids: ["song-a", "song-b"], next: false, device_key: "a::hw:1" } });
});

test("double-clicking a console queue row plays that track without hijacking row buttons", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const rows = h.el("ply-qlist").querySelectorAll(".q-row");
  assert.equal(rows.length, 2);
  assert.equal(rows[1].dataset.connected, "1");

  await h.run(`onQueueDoubleClick({target: $('#ply-qlist').querySelectorAll('.q-row')[1].querySelector('.q-title'), preventDefault(){}})`);
  assert.deepEqual(h.posts().at(-1), { method: "POST", route: deviceRoute("a", "queue/jump"), body: { index: 1 } });

  h.calls.length = 0;
  await h.run(`onQueueDoubleClick({target: $('#ply-qlist').querySelectorAll('.q-row')[1].querySelector('[data-act="queue-remove"]'), preventDefault(){ throw new Error('button double-click must be ignored'); }})`);
  assert.equal(h.posts().length, 0);

  h.run("S.play['a::hw:1'].connected=false; paintPlayerLive()");
  assert.equal(h.run("playerBarConnected()"), false);
  assert.equal(h.el("ply-qlist").querySelectorAll(".q-row")[1].dataset.connected, "0");
  await h.run(`onQueueDoubleClick({target: $('#ply-qlist').querySelectorAll('.q-row')[1].querySelector('.q-title'), preventDefault(){ throw new Error('disconnected row must be ignored'); }})`);
  assert.equal(h.posts().length, 0);
});

test("console labels are shortened in all three languages and the queue footer hint is gone", async t => {
  const h = harness(t); await h.live();
  const labels = {
    "zh-CN": { m864: "控制台", m869: "队列", m870: "曲目", plyHandoff: "迁移", m871: "保存", auditGroupQueue: "队列", auditOpQueueSet: "修改队列", plPageAdd: "曲目" },
    "zh-TW": { m864: "控制檯", m869: "佇列", m870: "曲目", plyHandoff: "遷移", m871: "儲存", auditGroupQueue: "佇列", auditOpQueueSet: "修改佇列", plPageAdd: "曲目" },
    "en": { m864: "Console", m869: "Queue", m870: "Tracks", plyHandoff: "Move", m871: "Save", auditGroupQueue: "Queue", auditOpQueueSet: "Changed queue", plPageAdd: "Tracks" }
  };
  for (const [locale, entries] of Object.entries(labels)) {
    h.run(`I18n.setPreference('${locale}'); appLanguageChanged()`);
    for (const [key, want] of Object.entries(entries)) assert.equal(h.run(`appT('${key}')`), want, locale + " " + key);
    assert.equal(h.run("I18n.t('app.m874')"), "app.m874", locale + " removed hint key has no catalog entry");
    assert.equal(h.run("I18n.t('errors.queue_empty')"), locale === "zh-CN" ? "队列为空。" : locale === "zh-TW" ? "佇列為空。" : "The queue is empty.");
    const copy = h.run("appT('m854')") + h.run("appT('m875')") + h.run("appT('m879')") + h.run("I18n.t('features.tcNetworkForgetMsg',{name:'x'})");
    assert.doesNotMatch(copy, locale === "en" ? /Playback queue|Add tracks/ : locale === "zh-CN" ? /播放队列|添加曲目/ : /播放佇列|新增曲目/, locale + " old wording");
  }
  h.run("I18n.setPreference('zh-CN'); appLanguageChanged()");
  await h.run("openPlayer('a::hw:1')");
  assert.match(h.el("modal-root").innerHTML, /控制台/);
  assert.doesNotMatch(h.el("modal-root").innerHTML, /播放控制台/);
  assert.equal(h.document.querySelector(".ply-now").getAttribute("aria-label"), "控制台");
  assert.equal(h.document.querySelector(".ply-queue-col").getAttribute("aria-label"), "队列");
  assert.match(h.el("ply-body").innerHTML, /<button[^>]*class="sec-title ply-q-toggle"[\s\S]*?队列[\s\S]*?id="ply-qcnt"/);
  assert.match(h.el("ply-add-toggle").innerHTML, /曲目$/);
  assert.match(h.el("ply-handoff-toggle").innerHTML, /迁移$/);
  assert.ok(h.el("ply-save"));
  assert.match(h.el("ply-body").innerHTML, /id="ply-save"[^>]*>[\s\S]*?保存<\/button>/);
  assert.match(h.el("ply-body").innerHTML, /id="ply-clear"[^>]*title="单击清空未播放的曲目，双击清空整个队列"/, "the clear button explains both gestures in Chinese");
  assert.doesNotMatch(h.run("playerShell()"), /m874|队列保存在服务端|f-hint mt8/);
  h.run("closeModal(); I18n.setPreference('en'); appLanguageChanged()");
  await h.run("openPlayer('a::hw:1')");
  assert.match(h.el("modal-root").innerHTML, /Console/);
  assert.doesNotMatch(h.el("modal-root").innerHTML, /Playback console/);
  assert.equal(h.document.querySelector(".ply-now").getAttribute("aria-label"), "Console");
  assert.equal(h.document.querySelector(".ply-queue-col").getAttribute("aria-label"), "Queue");
  assert.match(h.el("ply-add-toggle").innerHTML, /Tracks$/);
  assert.match(h.el("ply-handoff-toggle").innerHTML, / Move$/);
  assert.ok(h.el("ply-save"));
  assert.match(h.el("ply-body").innerHTML, /id="ply-save"[^>]*>[\s\S]*? Save<\/button>/);
  assert.match(h.el("ply-body").innerHTML, /id="ply-clear"[^>]*title="Click to clear unplayed tracks, double-click to clear the queue"/, "and in English");
  h.queues[deviceKey("a")] = { tracks: [], position: 0 };
  await h.tick();
  assert.match(h.el("ply-qlist").innerHTML, /“Tracks”/);
  assert.doesNotMatch(h.el("ply-qlist").innerHTML, /Add tracks/);
});

test("dragging a console queue row rewrites the queue and travels with the playing row", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "song-d" }], position: 1 };
  await h.tick();
  assert.equal(h.el("ply-qlist").querySelectorAll(".q-row").length, 4);
  assert.equal(h.el("ply-qlist").innerHTML.includes("ply-q-up"), false, "the arrow buttons are gone");
  assert.equal(h.el("ply-qlist").innerHTML.includes("ply-q-down"), false, "the arrow buttons are gone");
  const seen = [];
  await dragRow(h, 1, { idx: 2, mid: () => { seen.push(dragPaint(h), dragMarked(h, 2)); } });
  assert.deepEqual(seen, ["0,1,3,2", true], "the rows permute while the pointer travels and the dragged row is marked");
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-d", "song-c"]);
  assert.equal(h.run("S.nodeQueue['a::hw:1'].position"), 1, "the playing row keeps its slot");
  const write = h.calls.filter(c => c.route === "/nodes/a/queue/move").at(-1);
  assert.ok(write, "a single-row drag commits through the queue move verb");
  assert.deepEqual(write.body, { from: 2, to: 3, device_key: key }, "the dragged row names its own move");
  assert.equal(h.run("QD.on"), false);
  h.calls.length = 0;
  await h.run(`onQueuePointerDown({ pointerId: 11, pointerType: "mouse", button: 0, clientY: 300, target: $('#ply-qlist').querySelectorAll('.q-row')[2].querySelector('[data-act="queue-remove"]'), preventDefault(){ throw new Error('row buttons keep their own click'); } })`);
  await h.run(`onQueuePointerMove({ pointerId: 11, pointerType: "mouse", clientY: 400, preventDefault: function () {} }); onQueuePointerUp({ pointerId: 11, pointerType: "mouse" })`);
  assert.equal(h.run("QD.armed"), false, "a press on a row button must not start a drag");
  assert.equal(h.calls.filter(queueWriteCall).length, 0);
  h.calls.length = 0;
  h.run(`(function () {
    var row = $('#ply-qlist').querySelectorAll('.q-row')[2];
    onQueuePointerDown({ pointerId: 13, pointerType: "mouse", button: 0, clientY: 300, target: row, preventDefault: function () {} });
    QD.pitch = 50;
    onQueuePointerMove({ pointerId: 13, pointerType: "mouse", clientY: 400, preventDefault: function () {} });
    onQueuePointerCancel({ pointerId: 13, pointerType: "mouse" });
  })()`);
  assert.deepEqual(dragPaint(h), "0,1,2,3", "a lost pointer paints the stored order again");
  assert.equal(h.calls.filter(queueWriteCall).length, 0, "a cancelled pointer never writes");
});

test("the queue poll cannot flash an older order over a drag", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c", "song-d"]), position: 0 };
  await h.tick();
  const flashed = [];
  await dragRow(h, 2, { idx: 1, mid: () => { h.queues[key] = { tracks: tracks(["song-c", "song-a", "song-b", "song-d"]), position: 0 }; return h.tick().then(() => flashed.push(queueIds(h))); } });
  assert.deepEqual(flashed, [["song-a", "song-b", "song-c", "song-d"]], "the in-flight poll must not overwrite the held queue");
  assert.deepEqual(queueIds(h), ["song-c", "song-b", "song-d", "song-a"], "the stored queue answers the move and settles the panel");
  await h.tick();
  assert.deepEqual(queueIds(h), ["song-c", "song-b", "song-d", "song-a"], "polling stays in charge once the write is settled");
});

test("a touch row needs the long press and shuffle rows drag too", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c"]), position: 0 };
  await h.tick();
  await dragRow(h, 1, { idx: 1, type: "touch", hold: false, pointer: 5 });
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c"], "a scrolling finger must not reorder");
  assert.equal(h.calls.filter(queueWriteCall).length, 0);
  await dragRow(h, 1, { idx: 1, type: "touch", pointer: 6 });
  assert.deepEqual(queueIds(h), ["song-a", "song-c", "song-b"], "the long press starts the same drag");
  h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c"]), position: 0, mode: "shuffle" };
  await h.tick(3000);
  h.calls.length = 0; h.actions.length = 0;
  await dragRow(h, 1, { idx: 1, type: "mouse", pointer: 7 });
  const write = h.calls.filter(queueWriteCall).at(-1);
  assert.ok(write, "shuffle rows drag through the same single-item move verb");
  assert.deepEqual(write.body, { from: 1, to: 2, device_key: key }, "the dragged row names its own move");
  assert.deepEqual(queueIds(h), ["song-a", "song-c", "song-b"], "shuffled rows accept the new order");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "shuffle", "dragging keeps shuffle mode");
  assert.equal(h.actions.filter(a => a[1] === "warn").length, 0, "the drag no longer raises a refusal toast");
});

test("played rows dim without a grip while unplayed rows keep one and shuffled rows name the mode in the DOM", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c", "song-d"]), position: 1 };
  await h.tick();
  const rows = h.el("ply-qlist").querySelectorAll(".q-row");
  assert.equal(rows.length, 4);
  assert.deepEqual(rows.map(row => row.classList.contains("played")), [true, false, false, false], "only rows before the cursor are marked played");
  assert.deepEqual(rows.map(row => row.classList.contains("cur")), [false, true, false, false], "the cursor row keeps its own highlight");
  assert.equal(rows[0].querySelector(".q-grip"), null, "a played row has no drag handle");
  assert.equal(rows[1].querySelector(".q-grip"), null, "the current row has no drag handle");
  for (const row of rows.slice(2)) {
    assert.ok(row.querySelector(".q-grip"), "each unplayed row paints the persistent drag handle");
  }
  for (const row of rows) assert.equal(row.dataset.shuffled, undefined, "rows carry no shuffle lock marker");
  assert.ok(!h.el("ply-qlist").innerHTML.includes(h.run("appT('plyQueueShuffled')")), "no shuffled suffix while sequential");
  h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c", "song-d"]), position: 1, mode: "shuffle" };
  await h.tick(3000);
  const shuffledRows = h.el("ply-qlist").querySelectorAll(".q-row");
  assert.equal(shuffledRows[2].dataset.shuffled, undefined, "shuffle rows no longer carry a lock marker");
  assert.match(h.el("ply-qlist").innerHTML, new RegExp(h.run("appT('plyQueueShuffled')").replace(/[.*+?^${}()|[\]\\]/g, "\\\\$&")), "the sub line names the shuffle mode");
  // The shuffle badge only marks the rows the mode actually randomised: the
  // played row and the current row keep their original order and stay plain.
  const badge = h.run("appT('plyQueueShuffled')");
  const rowHtml = h.el("ply-qlist").innerHTML.split('<div class="q-row').slice(1);
  assert.equal(rowHtml.length, 4, "each queue row starts its own html segment");
  assert.deepEqual(rowHtml.map(html => html.includes(badge)), [false, false, true, true], "only unplayed rows carry the shuffled badge");
  assert.ok(shuffledRows[2].querySelector(".q-grip"), "the shuffled unplayed row keeps its active drag handle");
});

test("played rows stay dim and fixed while drag only reorders the unplayed suffix", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ["song-a", "song-b", "song-c", "song-d", "song-e"].map(id => ({ track_id: id }));
  h.queues[key] = { tracks, position: 2 };
  await h.tick();
  const rows = () => h.el("ply-qlist").querySelectorAll(".q-row");
  const played = () => rows().map(r => r.classList.contains("played"));
  const current = () => rows().map(r => r.classList.contains("cur"));
  assert.deepEqual(played(), [true, true, false, false, false]);
  assert.deepEqual(current(), [false, false, true, false, false]);
  assert.deepEqual(rows().map(r => !!r.querySelector(".q-grip")), [false, false, false, true, true]);
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.match(css, /\.q-row\.played\s*\{[^}]*opacity:\s*\.45\s*;/);
  assert.match(css, /\.ply-queue\.dragging \.q-row\.played:not\(\.q-drag\)\s*\{[^}]*opacity:\s*\.45\s*;/);
  h.calls.length = 0;
  for (const idx of [0, 1, 2]) {
    await dragRow(h, 3, { idx, pointer: 20 + idx });
    assert.equal(h.run("QD.armed"), false, "played and current rows never arm a drag");
  }
  assert.equal(h.calls.filter(queueWriteCall).length, 0, "played and current rows never write an order");
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c", "song-d", "song-e"]);
  let mid = null;
  await dragRow(h, -5, { idx: 4, pointer: 30, mid: () => { mid = dragPaint(h); } });
  assert.equal(mid, "0,1,2,4,3", "the unplayed suffix clamps at the row after the cursor");
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c", "song-e", "song-d"]);
  assert.equal(h.run("S.nodeQueue['a::hw:1'].position"), 2, "the cursor stays on song-c");
  const write = h.calls.filter(c => c.route === "/nodes/a/queue/move").at(-1);
  assert.deepEqual(write.body, { from: 4, to: 3, device_key: key }, "the dragged unplayed row names its own move");
  assert.deepEqual(played(), [true, true, false, false, false]);
  assert.deepEqual(current(), [false, false, true, false, false]);
});

test("the shuffle mode action explains that only the unplayed queue is randomised", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.override = (method, route, body) => method === "POST" && route === "/nodes/a/queue/mode" && body?.mode === "shuffle"
    ? { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 0, mode: "shuffle" }
    : undefined;
  await h.run("ACT['pb-mode-set']({mode:'shuffle'})");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyShuffleLocked')"), "ok"]);
  assert.match(h.run("appT('plyShuffleLocked')"), /拖动/);
  assert.match(h.run("appT('plyShuffleLocked')"), /未播放/, "the toast names the unplayed queue as the shuffled part");
  assert.match(h.run("appT('plyShuffleLocked')"), /原序/, "the toast promises the played rows keep their order");
});

test("switching from shuffle back to sequential paints the restored order", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: tracks(["song-a", "song-c", "song-b"]), position: 2, mode: "shuffle" };
  await h.tick(3000);
  assert.deepEqual(queueIds(h), ["song-a", "song-c", "song-b"], "the console starts on the shuffled order");
  h.override = (method, route, body) => {
    if (method !== "POST" || route !== "/nodes/a/queue/mode" || body?.mode !== "sequence") return undefined;
    h.queues[key] = { tracks: tracks(["song-a", "song-b", "song-c"]), position: 1, mode: "sequence" };
    return h.queues[key];
  };
  h.calls.length = 0; h.actions.length = 0;
  await h.run("ACT['pb-mode-set']({mode:'sequence'})");
  const call = h.calls.find(c => c.route === "/nodes/a/queue/mode");
  assert.deepEqual(call.body, { mode: "sequence", device_key: key });
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c"], "the restored server order repaints the queue");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "sequence");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].position"), 1, "the cursor lands on the current track's original slot");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('queueModeChanged',{mode:appT('queueModeSequence')})"), "ok"]);
});

test("the console queue header has no reshuffle button while shuffle stays in the mode menu", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const tracks = ids => ids.map(id => ({ track_id: id }));
  h.queues[key] = { tracks: tracks(["song-a", "song-b"]), position: 0, mode: "shuffle" };
  await h.tick(3000);
  assert.equal(h.el("ply-reshuffle"), null, "the console no longer renders a reshuffle button");
  assert.doesNotMatch(h.run("playerShell()"), /ply-reshuffle|重新随机|重新隨機|Reshuffle/);
  assert.equal(h.run("typeof ACT['ply-reshuffle']"), "undefined", "the reshuffle action is no longer bound");
  h.override = (method, route, body) => {
    if (method !== "POST" || route !== "/nodes/a/queue/mode" || body?.mode !== "shuffle") return undefined;
    h.queues[key] = { tracks: tracks(["song-b", "song-a"]), position: 0, mode: "shuffle" };
    return h.queues[key];
  };
  h.calls.length = 0; h.actions.length = 0;
  await h.run("ACT['pb-mode-set']({mode:'shuffle'})");
  const call = h.calls.find(c => c.route === "/nodes/a/queue/mode");
  assert.deepEqual(call.body, { mode: "shuffle", device_key: key }, "shuffle mode still switches without a reshuffle flag");
  assert.deepEqual(queueIds(h), ["song-b", "song-a"], "the response queue still repaints the shuffled order");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].mode"), "shuffle");
});

test("the touch arm answers with haptics and the lift, and survives a missing vibrate", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }], position: 0 };
  await h.tick();
  // The harness ships no navigator.vibrate, so every touch arm above already
  // proved the missing-API path; here the present one must buzz once and float
  // the row under the finger before any travel.
  h.run("navigator.vibrate = function (ms) { globalThis.__vibes = (globalThis.__vibes || 0) + 1; globalThis.__vibeMs = ms; }");
  h.run(`(function () {
    var target = $('#ply-qlist').querySelectorAll('.q-row')[1];
    onQueuePointerDown({ pointerId: 71, pointerType: "touch", button: 0, clientY: 300, target: target, preventDefault: function () {} });
    QD.pitch = 50;
    queueDragHold();
  })()`);
  assert.equal(h.run("globalThis.__vibes"), 1, "the long press commits with a single haptic tick");
  assert.equal(h.run("globalThis.__vibeMs"), 12);
  assert.equal(h.run("QD.on"), true, "the long press arms the drag itself");
  const ghost = h.el("ply-qlist").querySelectorAll(".q-row").filter(r => r.dataset.idx === "1")[0];
  assert.equal(ghost.classList.contains("q-drag"), true, "the committed row is the lifted ghost");
  assert.match(ghost.style.transform || "", /translateY\(-12px\)/, "the row floats under the finger without any travel");
  // A vibrate that throws (blocked autoplay-style contexts) must not kill the drag.
  h.run("onQueuePointerUp({ pointerId: 71, pointerType: \"touch\" })"); await flush();
  h.run("navigator.vibrate = function () { throw new Error('vibrate refused'); }");
  h.run(`(function () {
    var target = $('#ply-qlist').querySelectorAll('.q-row')[2];
    onQueuePointerDown({ pointerId: 73, pointerType: "touch", button: 0, clientY: 300, target: target, preventDefault: function () {} });
    QD.pitch = 50;
    queueDragHold();
  })()`);
  assert.equal(h.run("QD.on"), true, "a throwing vibrate never cancels the arm");
  h.run("onQueuePointerUp({ pointerId: 73, pointerType: \"touch\" })");
});

test("a press that never travels keeps the row a double click depends on", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const host = h.el("ply-qlist"), rows = () => host.querySelectorAll(".q-row");
  const row = rows()[1], writes = host.htmlWrites;
  h.run(`(function () {
    var target = $('#ply-qlist').querySelectorAll('.q-row')[1];
    onQueuePointerDown({ pointerId: 41, pointerType: "mouse", button: 0, clientY: 300, target: target, preventDefault: function () {} });
    QD.pitch = 50;
    onQueuePointerMove({ pointerId: 41, pointerType: "mouse", clientY: 302, preventDefault: function () {} });
    onQueuePointerUp({ pointerId: 41, pointerType: "mouse" });
  })()`);
  await flush();
  assert.equal(h.run("QD.armed"), false);
  assert.equal(h.calls.filter(queueWriteCall).length, 0, "a press that never moved never reorders");
  await h.tick();
  assert.equal(host.htmlWrites, writes, "a landing poll leaves the queue rows alone");
  assert.equal(rows()[1], row, "the row keeps the identity the double click needs");
  await h.run(`onQueueDoubleClick({target: $('#ply-qlist').querySelectorAll('.q-row')[1].querySelector('.q-title'), preventDefault(){}})`);
  assert.deepEqual(h.posts().at(-1), { method: "POST", route: deviceRoute("a", "queue/jump"), body: { index: 1 } });
});

test("a drag glides the live rows and hands the committed order to the same nodes", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "song-d" }], position: 1 };
  await h.tick();
  const host = h.el("ply-qlist"), rows = () => host.querySelectorAll(".q-row");
  const lifted = rows()[2], writes = host.htmlWrites;
  h.run(`(function () {
    var target = $('#ply-qlist').querySelectorAll('.q-row').filter(function (el) { return el.dataset.idx === "2"; })[0];
    onQueuePointerDown({ pointerId: 43, pointerType: "mouse", button: 0, clientY: 300, target: target, preventDefault: function () {} });
    QD.pitch = 50; QD.y = 300; QD.anchor = 300;
    onQueuePointerMove({ pointerId: 43, pointerType: "mouse", clientY: 350, preventDefault: function () {} });
  })()`);
  assert.equal(host.htmlWrites, writes, "the neighbours give way by moving, not by a rebuild");
  assert.equal(rows()[3], lifted, "the dragged row keeps its element");
  assert.equal(dragPaint(h), "0,1,3,2", "the painted slots follow the drag");
  assert.equal(dragMarked(h, 2), true, "the lifted row is marked");
  assert.equal(rows()[2].classList.contains("q-drag"), false, "only one row is lifted");
  h.run(`onQueuePointerMove({ pointerId: 43, pointerType: "mouse", clientY: 368, preventDefault: function () {} })`);
  assert.equal(dragPaint(h), "0,1,3,2", "travel shorter than a row does not change the slots");
  assert.equal(rows()[3].style.transform, "translateY(18px) scale(1.02)", "the row follows the leftover pointer travel");
  h.run(`onQueuePointerUp({ pointerId: 43, pointerType: "mouse" })`);
  await flush();
  assert.equal(rows()[3].style.transition, "transform 160ms cubic-bezier(.2,.8,.2,1)", "the released row glides into its slot");
  assert.equal(rows()[3].style.transform, "", "nothing is left pinned to the pointer");
  assert.equal(rows()[3].classList.contains("q-drag"), false, "the row stops being lifted once dropped");
  assert.equal(host.htmlWrites, writes, "the committed order keeps the very same rows");
  assert.equal(dragPaint(h), "0,1,2,3", "the rows carry the indexes they now live at");
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-d", "song-c"]);
  assert.equal(h.run("S.nodeQueue['a::hw:1'].position"), 1, "the cursor stays on song-b");
});

test("a poll landing mid-drag cannot rebuild the rows the pointer is holding", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "song-d" }], position: 0 };
  await h.tick();
  const host = h.el("ply-qlist"), rows = () => host.querySelectorAll(".q-row");
  const lifted = rows()[1];
  const seen = [];
  await dragRow(h, 1, { idx: 1, mid: async () => {
    const writes = host.htmlWrites;
    h.queues[key] = { tracks: [{ track_id: "song-c" }, { track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-d" }], position: 0 };
    await h.tick();
    seen.push([host.htmlWrites === writes, rows()[2] === lifted, dragPaint(h)]);
  } });
  assert.deepEqual(seen, [[true, true, "0,2,1,3"]], "the rows survive the tick untouched");
  assert.deepEqual(queueIds(h), ["song-c", "song-b", "song-a", "song-d"], "the settled panel answers with the stored order the move returned");
});

test("a refused queue write rebounds the rows onto the stored order", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "song-d" }], position: 0 };
  await h.tick();
  const host = h.el("ply-qlist"), rows = () => host.querySelectorAll(".q-row");
  const lifted = rows()[1];
  h.override = (_, route) => { if (route === "/nodes/a/queue/move") throw new Error("queue locked"); };
  await dragRow(h, 2, { idx: 1, pointer: 47 });
  h.override = null;
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c", "song-d"], "the optimistic order is rolled back");
  assert.equal(dragPaint(h), "0,1,2,3", "the rows fly back to the stored indexes");
  assert.equal(rows()[1], lifted, "the rebound row is the same element");
  assert.ok(h.actions.some(a => a[0] === "queue locked" && a[1] === "err"), "the refusal is explained");
  await h.tick(3000);
  assert.equal(dragPaint(h), "0,1,2,3", "polling shows the stored order again");
});

test("console queue heading shows total duration and updates on add remove and clear", async t => {
  const h = harness(t); await h.live();
  h.run("confirmDlg = async () => true");
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a", duration_ms: 720000 }, { track_id: "song-b", duration_ms: 30000 }], position: 0 };
  await h.run("openPlayer('a::hw:1')");
  assert.equal(h.el("ply-qcnt").textContent, "(12:30)");
  h.queues[key].tracks.push({ track_id: "song-c", duration_ms: 10770000 });
  await h.tick();
  assert.equal(h.el("ply-qcnt").textContent, "(03:12:00)");
  assert.match(h.el("ply-qlist").innerHTML, /12:00/);
  assert.match(h.el("ply-qlist").innerHTML, /00:30/);
  assert.match(h.el("ply-qlist").innerHTML, /02:59:30/);
  h.queues[key].tracks.reverse();
  await h.tick();
  assert.equal(h.el("ply-qcnt").textContent, "(03:12:00)");
  h.override = (method, route, body) => {
    if (method === "PUT" && route === "/nodes/a/queue") {
      h.queues[key] = { tracks: body.track_ids.map(id => h.queues[key].tracks.find(t => t.track_id === id)), position: body.position };
      return h.queues[key];
    }
  };
  await h.run("queueRemove('a::hw:1',0)");
  assert.equal(h.el("ply-qcnt").textContent, "(12:30)");
  await h.run("queueClear('a::hw:1')");
  assert.equal(h.el("ply-qcnt").textContent, "(00:00)");
});

test("queue duration counts duplicates, handles missing durations and formats boundaries", async t => {
  const h = harness(t);
  for (const [durations, expected] of [
    [[], "00:00"], [[59999], "01:00"], [[60000], "01:00"],
    [[599000], "09:59"], [[3599999], "01:00:00"], [[3600000], "01:00:00"],
    [[500, 500], "00:01"], [[60000, 60000], "02:00"], [[null, -1000, "bad"], "00:00"]
  ]) assert.equal(h.run(`playerQueueDuration(${JSON.stringify(durations)}.map(duration_ms=>({track_id:'same',duration_ms})))`), expected);
  h.run("I18n.setPreference('en')");
  assert.equal(h.run("playerQueueDuration([{duration_ms:11520000}])"), "03:12:00");
  assert.equal(h.run("playerQueueDuration([{duration_ms:750000}])"), "12:30");
  h.run("I18n.setPreference('zh-TW')");
  assert.equal(h.run("playerQueueDuration([{duration_ms:11520000}])"), "03:12:00");
  assert.equal(h.run("fmtDur(61000)"), "01:01");
  assert.equal(h.run("fmtDur(223200000)"), "62:00:00");
});

test("scrolling a long queued list keeps the total duration heading", async t => {
  const h = harness(t); await h.live();
  h.queues[deviceKey("a")] = { tracks: Array.from({ length: 1000 }, (_, i) => ({ track_id: `song-${i}`, duration_ms: 60000 })), position: 0 };
  await h.run("openPlayer('a::hw:1')");
  const host = h.el("ply-qlist");
  assert.equal(h.el("ply-qcnt").textContent, "(16:40:00)");
  const writes = host.htmlWrites;
  h.run("PLY.qRowH = 40");
  host.clientHeight = 400; host.scrollTop = 20000;
  h.run("paintQueueViewport(document.getElementById('ply-qlist'),'a::hw:1',S.nodeQueue['a::hw:1'],true,false,true)");
  assert.equal(host.htmlWrites, writes, "a scrolled repaint must not rebuild the rows");
  assert.equal(h.el("ply-qcnt").textContent, "(16:40:00)", "a scrolled repaint must not rewrite the heading");
});

test("add tracks toggle reflects panel expansion through repaints and language changes", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const btn = h.el("ply-add-toggle"), panel = h.el("ply-add");
  assert.equal(btn.getAttribute("aria-controls"), "ply-add");
  assert.equal(panel.classList.contains("hidden"), true);
  assert.equal(btn.classList.contains("active"), false);
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.match(btn.innerHTML, /M12 5v14/);

  h.run("ACT['ply-add-toggle']()");
  assert.equal(panel.classList.contains("hidden"), false);
  assert.equal(btn.classList.contains("active"), true);
  assert.equal(btn.getAttribute("aria-expanded"), "true");
  assert.match(btn.innerHTML, /d="M5 12h14"/);
  assert.doesNotMatch(btn.innerHTML, /M12 5v14/);

  await h.tick();
  h.run("I18n.setPreference('en'); appLanguageChanged()");
  assert.equal(panel.classList.contains("hidden"), false);
  assert.equal(btn.classList.contains("active"), true);
  assert.equal(btn.getAttribute("aria-expanded"), "true");
  assert.match(btn.innerHTML, /d="M5 12h14"/);
  assert.doesNotMatch(btn.innerHTML, /M12 5v14/);

  h.run("ACT['ply-add-toggle']()");
  assert.equal(panel.classList.contains("hidden"), true);
  assert.equal(btn.classList.contains("active"), false);
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.match(btn.innerHTML, /M12 5v14/);
  assert.doesNotMatch(btn.innerHTML, /d="M5 12h14"/);
});

test("console handoff lists available targets, confirms replacement and follows the target", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("ACT['ply-handoff-toggle']()");
  assert.equal(h.el("ply-handoff").classList.contains("hidden"), false);
  const choices = h.document.querySelectorAll("[data-act='ply-handoff-pick']");
  assert.equal(choices.length, 1); assert.equal(choices[0].dataset.id, "b::hw:1");
  h.run("I18n.setPreference('en'); appLanguageChanged()");
  assert.match(h.el("ply-handoff-toggle").innerHTML, / Move$/);
  assert.doesNotMatch(h.el("ply-handoff-toggle").innerHTML, /Move to device/);
  assert.match(h.el("ply-handoff").innerHTML, /Move to another playback device/);
  const message = h.run("appT('plyHandoffConfirmMessage',{name:'设备 b'})");
  h.override = (method, route, body) => {
    if (method !== "POST" || route !== "/playback/handoff") return undefined;
    assert.deepEqual(body, { source_device_key: "a::hw:1", target_device_key: "b::hw:1", session_id: "session-a", allow_replace: true });
    h.queues["a::hw:1"] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 0, mode: "shuffle" };
    h.plays["a::hw:1"] = h.play({ connected: true, playing: false, state: "idle", session_id: "", track_id: "", title: "" });
    const queue = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 0, mode: "shuffle" };
    const status = h.play({ session_id: "session-moved", title: "Moved A", volume: 27 });
    h.queues["b::hw:1"] = queue; h.plays["b::hw:1"] = status;
    return { source_device_key: "a::hw:1", target_device_key: "b::hw:1", session_id: status.session_id, queue, status };
  };
  const pending = h.run("ACT['ply-handoff-pick']({id:'b::hw:1'})");
  assert.equal(h.count("/playback/handoff"), 0);
  assert.ok(h.el("confirm-root").innerHTML.includes(message));
  h.run("ACT['confirm-ok']()"); await pending;
  assert.equal(h.count("/playback/handoff"), 1);
  assert.equal(h.run("PB.deviceKey"), "b::hw:1"); assert.equal(h.run("PLY.deviceKey"), "b::hw:1");
  assert.equal(h.el("ply-pp").dataset.id, "b::hw:1"); assert.equal(h.el("ply-title").innerHTML, "Moved A");
  assert.equal(h.el("ply-qcnt").textContent, "(00:00)"); assert.equal(h.run("PLY.handoffOpen"), false);
  assert.deepEqual(h.json("S.nodeQueue['b::hw:1'].tracks.map(function (tr) { return tr.track_id; })"), ["song-a", "song-b"]);
  assert.equal(h.queues["a::hw:1"].tracks.length, 2, "successful handoff must preserve the source queue");
  assert.equal(h.queues["a::hw:1"].mode, "shuffle");
  assert.equal(h.plays["a::hw:1"].session_id, "", "successful handoff must stop the source session");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyHandoffDone',{name:'设备 b'})"), "ok"]);
});

test("handoff cancellation and stale console or target choices never submit", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("ACT['ply-handoff-toggle']()");
  let pending = h.run("ACT['ply-handoff-pick']({id:'b::hw:1'})");
  h.run("ACT['confirm-cancel']()"); await pending;
  assert.equal(h.count("/playback/handoff"), 0);
  pending = h.run("ACT['ply-handoff-pick']({id:'b::hw:1'})");
  h.run("closeModal()"); h.run("ACT['confirm-ok']()"); await pending;
  assert.equal(h.count("/playback/handoff"), 0); assert.equal(h.el("ply-body"), null);
  await h.run("openPlayer('a::hw:1')");
  h.devices = [h.device("a"), h.device("b", { online: false })]; h.deviceEvent(); await h.drainDeviceEvents();
  h.run("ACT['ply-handoff-toggle']()");
  assert.equal(h.document.querySelectorAll("[data-act='ply-handoff-pick']").length, 0);
  await h.run("plyHandoffPick('b::hw:1')");
  assert.equal(h.count("/playback/handoff"), 0);
  await h.run("refreshPlayerBar()");
  h.plays["a::hw:1"] = h.play({ connected: true, playing: false, state: "idle", session_id: "", track_id: "", title: "" });
  h.queues["a::hw:1"] = { tracks: [], position: 0 }; await h.tick();
  assert.equal(h.el("ply-handoff-toggle").disabled, true);
});

test("failed handoff keeps the source selected and reopens the picker after refresh", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("ACT['ply-handoff-toggle']()");
  h.override = (method, route) => { if (method === "POST" && route === "/playback/handoff") throw new Error("handoff failed"); };
  const before = h.count(deviceRoute("a", "play"));
  const pending = h.run("ACT['ply-handoff-pick']({id:'b::hw:1'})");
  h.run("ACT['confirm-ok']()"); await pending;
  assert.equal(h.count("/playback/handoff"), 1);
  assert.equal(h.run("PB.deviceKey"), "a::hw:1"); assert.equal(h.run("PLY.deviceKey"), "a::hw:1");
  assert.equal(h.run("PLY.handoffBusy"), false); assert.equal(h.run("PLY.handoffOpen"), true);
  assert.equal(h.el("ply-handoff-toggle").disabled, false);
  assert.ok(h.count(deviceRoute("a", "play")) > before, "failure must refresh the rolled-back source");
  assert.deepEqual(h.actions.at(-1), ["handoff failed", "err"]);
});

test("idle queue handoff sends an empty session and preserves the queue position", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.plays["a::hw:1"] = h.play({ connected: true, playing: false, state: "idle", session_id: "", track_id: "", title: "", artist: "", album: "" });
  h.queues["a::hw:1"] = { tracks: ["song-a", "song-b"], position: 1, mode: "loop_all" }; await h.tick();
  assert.equal(h.el("ply-handoff-toggle").disabled, false);
  h.run("ACT['ply-handoff-toggle']()");
  h.override = (method, route, body) => {
    if (method !== "POST" || route !== "/playback/handoff") return undefined;
    assert.deepEqual(body, { source_device_key: "a::hw:1", target_device_key: "b::hw:1", session_id: "", allow_replace: true });
    const queue = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 1, mode: "loop_all" };
    const status = h.play({ connected: true, playing: false, state: "idle", session_id: "", track_id: "", title: "", artist: "", album: "" });
    h.queues["a::hw:1"] = { tracks: ["song-a", "song-b"], position: 1, mode: "loop_all" }; h.queues["b::hw:1"] = queue; h.plays["b::hw:1"] = status;
    return { source_device_key: "a::hw:1", target_device_key: "b::hw:1", session_id: "", queue, status };
  };
  const pending = h.run("ACT['ply-handoff-pick']({id:'b::hw:1'})");
  h.run("ACT['confirm-ok']()"); await pending;
  assert.equal(h.run("PLY.deviceKey"), "b::hw:1"); assert.equal(h.run("S.nodeQueue['b::hw:1'].position"), 1);
  assert.equal(h.run("S.nodeQueue['b::hw:1'].mode"), "loop_all");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].tracks.length"), 2, "idle handoff must preserve the source queue");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].position"), 1);
});

test("mute remembers volume separately for each device", async t => {
  const h = harness(t); h.nodes = [h.node("a")];
  const first = "a::hw:1", second = "a::hw:2";
  h.devices = [h.device("a"), h.device("a", { device_key: second, hw: "hw:2", name: "第二设备" })];
  h.plays[first] = h.play({ volume: 64 }); h.plays[second] = h.play({ volume: 27 });
  await h.init();
  await h.run("hotkeyMute()");
  h.plays[first] = h.play({ volume: 0 }); await h.run(`selectPlayerBar('${second}')`);
  h.plays[second] = h.play({ volume: 0 });
  await h.run("hotkeyMute()");
  await h.run("hotkeyMute()");
  assert.deepEqual(h.posts().map(c => [c.route, c.body.volume]), [
    ["/nodes/a/volume", 0],
    ["/nodes/a/volume", 0],
    ["/nodes/a/volume", 27]
  ]);
});

test("double-clicking the volume icon mutes and restores the previous level", async t => {
  const h = harness(t); await h.live(); h.run("boot()"); await h.run("refreshPlayerBar()");
  const key = deviceKey("a");
  h.override = (method, route, body) => {
    if (method === "POST" && route === "/nodes/a/volume") { h.plays[key] = h.play({ volume: body.volume, mqa: !!h.plays[key].mqa }); return {}; }
  };
  h.plays[key] = h.play({ volume: 70 }); await h.tick();
  const muted = () => h.el("pb-vol-ic").innerHTML.includes("10.5 5.5");
  assert.equal(muted(), false, "a live 70% slider shows the plain speaker");
  assert.equal(h.el("pb-vol-btn").title, "音量 · 双击静音", "the resting tooltip teaches the mute gesture");
  h.calls.length = 0;
  h.document.dispatch("dblclick", { target: h.el("pb-vol-btn") });
  await h.tick();
  assert.ok(h.posts().some(c => c.route === "/nodes/a/volume" && c.body.volume === 0 && c.body.device_key === key),
    "the first double-click posts a mute through the volume channel");
  assert.equal(muted(), true, "the icon carries the muted state once the level is zero");
  assert.equal(h.el("pb-vol-btn").classList.contains("muted"), true, "the whole button tints amber while muted");
  assert.equal(h.el("pb-vol-btn").title, "音量 · 双击取消静音", "the tooltip only teaches the unmute gesture, no status caption");
  h.calls.length = 0;
  h.document.dispatch("dblclick", { target: h.el("pb-vol-btn") });
  await h.tick();
  assert.ok(h.posts().some(c => c.route === "/nodes/a/volume" && c.body.volume === 70),
    "the second double-click restores the pre-mute level, not the fallback");
  // 位完美不再冻结静音：strict MQA 播放时双击照常静音，本曲改走软件链。
  h.plays[key] = h.play({ volume: 70, mqa: true }); await h.tick();
  h.calls.length = 0;
  h.document.dispatch("dblclick", { target: h.el("pb-vol-btn") });
  await h.tick();
  assert.ok(h.posts().some(c => c.route === "/nodes/a/volume" && c.body.volume === 0),
    "a strict play mutes like any other, degrading through the server");
});

test("keyboard shortcuts route seek volume mute and queue to the selected device", async t => {
  const h = harness(t); await h.live();
  await h.run("selectPlayerBar('b::hw:1')");
  await h.run("hotkeyVolume(5)");
  await h.run("hotkeyMute()");
  await h.run("hotkeySeek(10)");
  await h.run("hotkeyMove('next')");
  const posts = h.posts();
  assert.ok(posts.some(c => c.route === "/nodes/b/volume" && c.body.volume === 65));
  assert.ok(posts.some(c => c.route === "/nodes/b/volume" && c.body.volume === 0));
  assert.ok(posts.some(c => c.route === "/nodes/b/seek" && c.body.device_key === "b::hw:1"));
  assert.ok(posts.some(c => c.route === deviceRoute("b", "queue/next")));
});

test("full console add reorder remove clear and playlist append keep the device key", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  h.run("confirmDlg = async () => true");
  h.run("S.tracks=[{id:'song-c',title:'C',decodable:true}]; PLY.addSel.add('song-c')");
  await h.run("plyAddGo()");
  h.queues["a::hw:1"] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "song-d" }], position: 0 };
  await h.tick();
  await dragRow(h, 1, { idx: 1, pointer: 9 });
  h.run("QD.until = 0; S.nodeQueue['a::hw:1']={tracks:[{track_id:'song-a'},{track_id:'song-b'}],position:0}");
  await h.run("queueRemove('a::hw:1',1)");
  await h.run("queueClear('a::hw:1')");
  h.override = (_, route) => route === "/playlists/pl" ? { id: "pl", name: "Road", items: [{ track_id: "song-a", missing: false }] } : undefined;
  await h.run("plyAddPlaylist('pl')");
  const writes = h.calls.filter(c => ["POST", "PUT"].includes(c.method) && c.route.startsWith("/nodes/a/"));
  assert.ok(writes.every(c => c.body.device_key === "a::hw:1" || new URLSearchParams(c.route.split("?")[1] || "").get("device_key") === "a::hw:1"));
  assert.ok(writes.some(c => c.route === "/nodes/a/queue/batch" && c.body.track_ids[0] === "song-c" && c.body.next === false));
  assert.ok(writes.some(c => c.route === "/nodes/a/queue/batch" && c.body.track_ids[0] === "song-a" && c.body.next === false));
  assert.ok(writes.some(c => c.route === "/nodes/a/queue/move" && c.body.from === 1 && c.body.to === 2), "the reorder rides the single-item move verb");
  assert.ok(writes.some(c => c.route === "/nodes/a/queue/remove" && c.body.index === 1), "the row delete rides the single-item remove verb");
  assert.ok(writes.some(c => c.route === "/nodes/a/queue" && c.body.track_ids.length === 0));
  assert.ok(writes.some(c => c.route === deviceRoute("a", "stop")));
});

test("library track and album push use only activated online devices", async t => {
  const h = harness(t); await h.live(); h.run("S.view='library'");
  await h.run("openPushPicker({trackIDs:['song-a'],track:{id:'song-a',title:'A',decodable:true}})");
  assert.equal(h.run("TP.sel"), "a::hw:1");
  await h.run("ACT['track-play-go']()");
  assert.ok(h.posts().some(c => c.route === "/nodes/a/play" && c.body.device_key === "a::hw:1"));
  h.calls.length = 0;
  h.override = (_, route) => route.startsWith("/library/select?") ? { track_ids: ["song-a", "song-b"] } : undefined;
  await h.run("lbPick({kind:'album',artist:'Artist',album:'Album',value:'Album'},'play')");
  await h.run("ACT['track-enqueue-go']()");
  assert.ok(h.posts().some(c => c.route === "/nodes/a/queue/batch" && c.body.device_key === "a::hw:1"));
  h.calls.length = 0; h.devices = []; await h.run("refreshPlayerBar()");
  await h.run("openPushPicker({trackIDs:['song-a'],track:{id:'song-a',decodable:true}})");
  await h.run("ACT['track-play-go']()");
  assert.equal(h.posts().length, 0);
  assert.equal(h.el("tp-go").disabled, true);
});

test("push dialog footer drops cancel and keeps every action icon-first", async t => {
  const h = harness(t); await h.live();
  await h.run("openPushPicker({trackIDs:['song-a'],track:{id:'song-a',title:'A',decodable:true}})");
  const foot = h.document.querySelector(".modal-foot");
  assert.ok(foot, "推送播放弹框仍保留底部操作行");
  assert.equal(foot.querySelectorAll("button").filter(b => b.dataset.act === "modal-close").length, 0, "取消按钮去掉后只剩标题栏的 ✕ 关闭");
  for (const [id, key] of [["tp-next", "m810"], ["tp-enq", "m811"], ["tp-go", "m809"]]) {
    const btn = h.el(id);
    assert.equal(btn.closest(".modal-foot"), foot, id + " 留在底部操作行");
    assert.ok(btn.querySelector("svg"), id + " 必须自带图标");
    assert.ok(btn.querySelector(".btn-label"), id + " 的文字要能单独收起");
    assert.equal(btn.getAttribute("title"), h.run(`appH('${key}')`), id + " 只剩图标时靠 title 说明");
  }
});

test("push picker has isolated single-column rows and short device metadata", async t => {
  const h = harness(t); await h.live();
  h.nodes[0].alias = "书房"; h.nodes[0].ip = "192.0.2.10";
  h.devices[0] = h.device("a", { hw: "hw:0,0", device_key: "a::hw:0,0", name: "桌面 DAC" });
  h.devices[1].transport = "dlna";
  await h.run("openPushPicker({trackIDs:['song-a'],label:'Album'})");
  const body = h.el("tp-body"), rows = body.querySelectorAll(".pp-row");
  assert.equal(rows.length, 2);
  assert.match(body.innerHTML, /桌面 DAC/);
  assert.match(body.innerHTML, /书房 · 0,0 · 192\.0\.2\.10/);
  assert.doesNotMatch(body.innerHTML, /class="tp-|ZAT 已连接|替换队列/);
  assert.equal(rows[0].tagName, "BUTTON", "native buttons support Enter and Space");
  assert.equal(rows[0].dataset.id, "a::hw:0,0", "routing keeps the complete key");
  rows[0].focus(); body.parentElement.scrollTop = 120;
  h.run("onClick({target:document.activeElement,preventDefault(){}})");
  assert.equal(h.run("TP.sel"), "a::hw:0,0");
  assert.equal(h.document.activeElement.dataset.id, "a::hw:0,0");
  assert.equal(h.document.activeElement.isConnected, true);
  assert.equal(h.document.activeElement.getAttribute("aria-pressed"), "true");
  assert.equal(body.parentElement.scrollTop, 120);
  assert.ok(h.document.querySelector(".pp-modal"));
  assert.equal(h.document.querySelector(".pp-help").getAttribute("title"), h.run("appT('m820')"));
  for (const [locale, label] of [["en", "UPnP renderer"], ["zh-TW", "UPnP 算繪器"], ["zh-CN", "UPnP 渲染器"]]) {
    h.run(`I18n.setPreference('${locale}'); paintTrackPlay()`);
    assert.ok(body.innerHTML.includes(label));
    assert.ok(!body.innerHTML.includes(h.run("appT('m817')")));
  }
});

test("push picker groups only above twelve devices and preserves collapse and focus", async t => {
  const h = harness(t); await h.live();
  h.devices = Array.from({ length: 12 }, (_, i) => h.device(i < 6 ? "a" : "b", { hw: `hw:${i},0`, device_key: `${i < 6 ? "a" : "b"}::hw:${i},0` }));
  await h.run("openPushPicker({trackIDs:['song-a'],label:'Album'})");
  assert.equal(h.el("tp-body").querySelectorAll(".pp-group").length, 0);
  h.devices.push(h.device("b", { hw: "hw:12,0", device_key: "b::hw:12,0" }));
  await h.run("refreshPushDevices()");
  assert.equal(h.el("tp-body").querySelectorAll(".pp-group").length, 2);
  const group = h.el("tp-body").querySelector(".pp-group-head");
  group.focus();
  h.run("onClick({target:document.activeElement,preventDefault(){}})");
  assert.equal(h.document.activeElement.getAttribute("aria-expanded"), "false");
  assert.equal(h.document.activeElement.dataset.id, "a");
  assert.ok(h.el(h.document.activeElement.getAttribute("aria-controls")).getAttribute("hidden") !== null);
  await h.run("refreshPushDevices()");
  assert.equal(h.document.activeElement.dataset.id, "a");
  assert.equal(h.document.activeElement.getAttribute("aria-expanded"), "false");
  await h.run("ACT['pp-pick']({id:'b::hw:12,0'})");
  assert.equal(h.run("TP.collapsed.has('a')"), true);
  assert.equal(h.run("TP.sel"), "b::hw:12,0");
  await h.run("openPushPicker({trackIDs:['song-b'],label:'Other'})");
  assert.equal(h.run("TP.collapsed.size"), 0, "a new picker starts expanded");
});

test("push picker loads once without timers and its retry is independent of topology", async t => {
  const h = harness(t); await h.live();
  h.run(fs.readFileSync(path.join(assets, "topology.js"), "utf8"));
  h.calls.length = 0;
  const timers = [h.timeouts.size, h.intervals.size];
  h.override = (method, route) => { if (route === "/playback/devices") throw new Error("offline"); };
  await h.run("openPushPicker({trackIDs:['song-a'],label:'Album'})");
  assert.equal(h.el("tp-body").querySelector('[data-act="pp-refresh"]').tagName, "BUTTON");
  assert.equal(h.run("TP.error"), true);
  assert.deepEqual([h.timeouts.size, h.intervals.size], timers);
  assert.equal(h.calls.filter(c => c.route === "/playback/devices").length, 1);
  h.override = null;
  await h.run("ACT['pp-refresh']()");
  assert.equal(h.run("TP.error"), false);
  assert.equal(h.el("tp-body").querySelectorAll(".pp-row").length, 2);
  const count = h.calls.filter(c => c.route === "/playback/devices").length;
  for (let i = 0; i < 3; i++) await h.tick();
  assert.equal(h.calls.filter(c => c.route === "/playback/devices").length, count);
  assert.deepEqual([h.timeouts.size, h.intervals.size], timers);
});

test("push picker CSS cannot collide with topology and keeps footer outside scrolling", () => {
  const css = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.doesNotMatch(css, /\.tp-(?:node|nodes|radio|ninfo|nalias|nmeta|nbadges)\b/);
  assert.match(css, /\.pp-list\s*\{[^}]*flex-direction:\s*column/);
  assert.match(css, /\.pp-row:focus-visible/);
  assert.match(css, /\.pp-list\[hidden\]\s*\{\s*display:\s*none/);
  assert.match(css, /\.pp-modal \.modal-foot\s*\{\s*flex:\s*none/);
  assert.match(css, /\.pp-modal \.modal-body\s*\{\s*min-height:\s*0/);
  assert.match(css, /\.modal\.narrow\s*\{\s*width:\s*540px/);
});

test("adding tracks to a playlist remembers which tracks were picked", async t => {
  const h = harness(t); await h.live(); h.run("S.view='nodes'");
  h.override = (method, route) => {
    if (method === "GET" && route === "/playlists") return [{ id: "pl", name: "Road", count: 1 }];
    if (method === "POST" && route === "/playlists/pl/items") return { ok: true };
    if (method === "POST" && route === "/playlists") return { id: "pl2", name: "Fresh" };
    if (method === "POST" && route === "/playlists/pl2/items") return { ok: true };
    return undefined;
  };
  await h.run("openPlPicker(['song-a','song-b'])");
  assert.match(h.el("pp-body").innerHTML, /Road/, "已有播放列表要列出来");
  h.calls.length = 0;
  await h.run("ACT['pl-pick']({ id: 'pl' })");
  assert.deepEqual((h.calls.find(c => c.route === "/playlists/pl/items") || {}).body, { track_ids: ["song-a", "song-b"] }, "加入的是打开选择器时选中的那些曲目");
  await h.run("openPlPicker(['song-c'])");
  await h.run("ACT['pl-pick-new']()");
  assert.deepEqual(h.json("PLNEW.ids"), ["song-c"], "新建列表要带走同一份选中");
  h.el("pln-name").value = "Fresh";
  await h.run("ACT['pl-new-submit']()");
  assert.deepEqual((h.calls.find(c => c.route === "/playlists/pl2/items") || {}).body, { track_ids: ["song-c"] }, "新建之后立刻写入选中曲目");
});

test("per-device EQ panel loads, edits, saves and bypasses bit-perfect independently", async t => {
  const h = harness(t); await h.live();
  // 曲线写入是管理员接口，测试先给出已解锁会话，只读门禁另有专门的用例。
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  const presets = [
    { id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0] },
    { id: "bass", name_zh: "低音增强", name_en: "Bass", preamp: -3, bands: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0] }
  ];
  const cfgs = {
    a: { enabled: false, preset: "flat", preamp: 0, bands: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0], bypass: false },
    b: { enabled: true, preset: "bass", preamp: -3, bands: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0], bypass: true }
  };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return presets;
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      if (method === "GET") return cfgs[id];
      if (method === "PUT") { cfgs[id] = { ...cfgs[id], ...body }; return { ok: true }; }
    }
    return undefined;
  };
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  assert.ok(h.el("ply-eq").innerHTML.includes("eq-bands"));
  assert.match(h.el("ply-eq").innerHTML, /EQ 调节/);
  assert.doesNotMatch(h.el("ply-eq").innerHTML, /ply-dsd|eq-dsd/);
  assert.equal((h.el("ply-eq").innerHTML.match(/data-change="ply-eq-band"/g) || []).length, 16);
  assert.equal(h.run("PLY.eq.cfg.bands.length"), 16, "legacy ten-band curves are padded");
  assert.deepEqual(h.json("PLY.eq.cfg.bands.slice(10)"), [0, 0, 0, 0, 0, 0]);
  assert.equal(h.run("PLY.eq.cfg.preset"), "flat");
  h.run("CHG['ply-eq-band']({value:'6',dataset:{band:'0'}})");
  assert.equal(h.run("PLY.eq.cfg.bands[0]"), 6);
  assert.equal(h.run("PLY.eq.cfg.preset"), "custom");
  await h.run("savePlayerEQ()");
  assert.equal(cfgs.a.bands[0], 6);
  assert.equal(cfgs.b.bands[0], 6, "device b must keep its own curve");
  assert.equal(cfgs.b.preset, "bass");
  h.run("ACT['ply-eq-pick']({ id: 'bass' })");
  assert.equal(h.run("PLY.eq.cfg.bands.length"), 16, "preset selection always renders sixteen bands");
  assert.deepEqual(h.json("PLY.eq.cfg.bands.slice(10)"), [0, 0, 0, 0, 0, 0], "legacy ten-band curves are padded on apply");
  assert.equal(h.run("PLY.eq.cfg.preset"), "bass");
  assert.equal(h.run("PLY.eq.cfg.mode"), "graphic", "a graphic preset keeps the panel on the fader grid");
  await h.run("openPlayer('b::hw:1')");
  await flush();
  assert.equal(h.run("PLY.eq.cfg.preset"), "bass");
  assert.equal(h.run("PLY.eq.cfg.enabled"), true);
  assert.ok(h.el("ply-eq").innerHTML.includes("位完美"), "bypass banner shown");
  assert.equal(h.el("ply-eq-toggle").disabled, true, "bit-perfect session disables EQ switch");
  assert.match(h.el("ply-eq").innerHTML, /data-change="ply-eq-enabled" checked/);
});

test("the EQ faders are headed by a read-only composite response curve", async t => {
  const h = harness(t); await h.live();
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  const cfg = { enabled: true, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      if (method === "GET") return cfg;
      if (method === "PUT") { Object.assign(cfg, body); return { ok: true }; }
    }
    return undefined;
  };
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");

  // 曲线是服务端滤波链的投影，所以数学口径必须和 internal/dsp/dsp.go 对齐：中心频点正好
  // 落到设定增益、0 dB 直通、中心频点越过奈奎斯特同样直通（peaking() 的 unity 分支）。
  assert.equal(h.run("eqPeakingDb(0, 1000, 48000, 1000)"), 0);
  assert.ok(Math.abs(h.run("eqPeakingDb(6, 1000, 48000, 1000)") - 6) < 0.01, "a peaking band reaches its gain at the centre");
  assert.ok(Math.abs(h.run("eqPeakingDb(-9, 1000, 48000, 1000)") + 9) < 0.01, "and the same downwards");
  assert.equal(h.run("eqPeakingDb(12, 20000, 32000, 20000)"), 0, "a band past Nyquist is bypassed like dsp.go does");
  assert.ok(Math.abs(h.run("eqPeakingDb(6, 1000, 48000, 20)")) < 0.3, "the boost stays local to its band");
  const flat = h.json("eqGraphicCurve(new Array(16).fill(0), 0, 48000)");
  assert.equal(flat.length, 161);
  assert.ok(flat.every(x => Math.abs(x) < 1e-9), "a flat chain draws a flat line");
  assert.ok(h.json("eqGraphicCurve(new Array(16).fill(0), 3, 48000)").every(x => Math.abs(x - 3) < 1e-9), "preamp shifts the whole curve");
  const low = h.json("eqGraphicCurve([6,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0], 0, 48000)");
  const mid = h.json("eqGraphicCurve([0,0,0,0,0,0,5,0,0,0,0,0,0,0,0,0], 0, 48000)");
  const both = h.json("eqGraphicCurve([6,0,0,0,0,0,5,0,0,0,0,0,0,0,0,0], 0, 48000)");
  assert.ok(both.every((x, p) => Math.abs(x - (low[p] + mid[p])) < 1e-9), "series filters add in the dB domain");
  // 形状而非像素：低频抬升必须随频率单调回落，中频凹陷要落在自己的频段里。
  const lowOnly = h.json("eqGraphicCurve([6,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0], 0, 48000)");
  assert.ok(lowOnly[0] > lowOnly[40] && lowOnly[40] > lowOnly[120] && lowOnly[120] > lowOnly[160] - 1e-9,
    "a 25 Hz boost falls away towards the treble");
  const dip = h.json("eqGraphicCurve([0,0,0,0,0,0,0,0,0,-6,0,0,0,0,0,0], 0, 48000)");
  const dipAt = Math.round(Math.log(1600 / 20) / Math.log(1000) * 160);
  assert.ok(dip[dipAt] < dip[70] - 4 && dip[dipAt] < dip[130] - 4, "the 1.6k cut dips between its neighbours");

  // 面板结构：曲线在 16 根杆之上，旋转槽位补齐竖杆。
  const html = h.el("ply-eq").innerHTML;
  assert.match(html, /id="ply-eq-curve"/);
  assert.match(html, /data-act="ply-eq-curve"/);
  assert.ok(html.indexOf("ply-eq-curve") < html.indexOf("eq-bands"), "the curve heads the faders");
  assert.equal((html.match(/eq-band-slot/g) || []).length, 16, "every fader sits in its own rotation slot");
  assert.match(html, /id="ply-eq-curve-peak"/);
  assert.doesNotMatch(html, /class="eq-curve peq"/, "the graphic canvas is not a drag surface");

  // 参量档共用同一块画布：曲线在上，数字表单折进 details，圆点才是主控件。
  h.run("PLY.eq.cfg.mode='peq'; PLY.eq.cfg.peq=[{type:'peaking',freq:1000,gain:3,q:1.2}]; paintPlayerEQ()");
  const peqHtml = h.el("ply-eq").innerHTML;
  assert.match(peqHtml, /class="eq-curve peq"/, "the editable parametric canvas opts into drag gestures");
  assert.ok(peqHtml.indexOf("ply-eq-curve") < peqHtml.indexOf('<details class="peq-form">'), "the curve heads the parametric form");
  assert.match(peqHtml, /id="ply-peq-freq-0"[^>]*data-change="ply-peq-freq"/, "a dragged point needs its row input addressable");
  assert.match(peqHtml, /id="ply-peq-gain-0"[^>]*data-change="ply-peq-gain"/);
  assert.match(peqHtml, /id="ply-peq-q-0"[^>]*data-change="ply-peq-q"/);
  assert.ok(peqHtml.includes(h.run("appT('eqCurveHintPeq')")), "the parametric hint teaches the drag gestures");
  assert.ok(peqHtml.includes(h.run("appT('eqPeqForm')")), "the numeric form stays reachable behind a fold");
  // 只读会话拿到同一张图，但不该把手势与触摸滚动一起接管。
  h.run("SETTINGS.session={configured:true,authenticated:false,secure_context:true,can_setup:false}; paintPlayerEQ()");
  assert.match(h.el("ply-eq").innerHTML, /id="ply-eq-curve"/, "a read-only session still sees the parametric curve");
  assert.doesNotMatch(h.el("ply-eq").innerHTML, /class="eq-curve peq"/, "a read-only canvas keeps page scrolling");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}; PLY.eq.cfg.mode='graphic'; paintPlayerEQ()");

  // 假 DOM 画不出 canvas，但峰值读数走的是同一条采样，可以断言。
  assert.equal(h.el("ply-eq-curve-peak").textContent, h.run("appT('eqCurvePeak', { db: '0.0' })"));
  h.run("CHG['ply-eq-preamp']({value:'3'})");
  assert.equal(h.el("ply-eq-curve-peak").textContent, h.run("appT('eqCurvePeak', { db: '3.0' })"));
  h.run("CHG['ply-eq-preamp']({value:'0'})");

  // 双击杆归零：走的是和拖拽完全相同的提交路径。
  h.run("CHG['ply-eq-band']({value:'6',dataset:{band:'0'}})");
  assert.equal(h.run("PLY.eq.cfg.bands[0]"), 6);
  await h.run("savePlayerEQ()");
  assert.equal(cfg.bands[0], 6);
  assert.equal(h.run("eqBandResetAt(document.querySelector('#ply-eq .eq-band'))"), true, "double-click zeroes the touched band");
  assert.equal(h.run("PLY.eq.cfg.bands[0]"), 0);
  assert.equal(h.el("ply-eq-band-0").textContent, "0.0", "the numeric label follows without a rebuild");
  assert.equal(h.run("document.querySelector('#ply-eq .eq-band input').value"), "0");
  await h.run("savePlayerEQ()");
  assert.equal(cfg.bands[0], 0, "the reset is submitted like any other edit");
  assert.equal(h.run("eqBandResetAt(document.querySelector('#ply-eq .eq-band'))"), false, "an already flat band writes nothing");
  assert.equal(cfg.bands[0], 0);

  // 点曲线跳频段：对数轴端点落到最外侧两根杆，中间取最近的对数距离。
  assert.equal(h.run("eqNearestBand(1000)"), 8);
  assert.equal(h.run("eqNearestBand(300)"), 5, "300 Hz is nearer 250 than 400 on the log axis");
  assert.equal(h.run("eqNearestBand(20)"), 0);
  assert.equal(h.run("eqNearestBand(20000)"), 15);
  h.run("document.getElementById('ply-eq-curve').getBoundingClientRect = () => ({ left: 0, width: 200, height: 128 })");
  assert.equal(h.run("ACT['ply-eq-curve']({}, null, { clientX: 200 })"), 15);
  assert.equal(h.document.activeElement, h.run("document.querySelector('#ply-eq [data-band=\"15\"]')"), "the jump focuses the fader so keys keep working");
  assert.equal(h.run("ACT['ply-eq-curve']({}, null, { clientX: 0 })"), 0);
  assert.equal(cfg.bands[15], 0, "jumping must not touch any gain");
});

// 参量档把画布变成控件：拖点改频率/增益、滚轮与长按改 Q、双击加段、右键删段。
// 这里跑真实的 boot() 事件链而不是直接调函数，因为线上断手势的从来不是算式，而是
// "监听挂在哪、面板重绘会不会把按着的画布换掉"。
test("parametric EQ points drag, resize and rebuild through the real event chain", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")]; h.devices = [h.device("a")]; h.plays[deviceKey("a")] = h.play();
  const cfg = {
    enabled: true, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false,
    mode: "peq", peq: [{ type: "peaking", freq: 1000, gain: 0, q: 1 }]
  };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      if (method === "GET") return cfg;
      if (method === "PUT") { Object.assign(cfg, body); return { ok: true }; }
    }
    return undefined;
  };
  h.run("boot()"); await h.run("refreshPlayerBar()");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  const cv = h.el("ply-eq-curve");
  assert.ok(cv, "the parametric panel ships the shared canvas");
  assert.equal(h.run("eqCurveSpan()"), 24, "the parametric axis spans the server gain limit");
  const rect = { left: 0, top: 0, width: 240, height: 168 };
  // 面板一重建 canvas 就是新节点，命中坐标要重新挂回当前那块画布。
  const grab = () => { const c = h.el("ply-eq-curve"); if (c) c.getBoundingClientRect = () => rect; return c; };
  grab();
  const at = JSON.parse(h.run('JSON.stringify((()=>{const q=eqCurveGeom($("#ply-eq-curve"));return {x1:q.x(1000),y0:q.y(0),x2:q.x(2000),y6:q.y(6),y18:q.y(18)}})())'));
  const panel = h.el("ply-eq");

  // 拖点：落点值取整到 1 Hz 与 0.5 dB，正是数字表单能原样写回的量级。
  const writes = panel.htmlWrites;
  h.document.dispatch("pointerdown", { target: grab(), clientX: at.x1, clientY: at.y0, pointerId: 3, pointerType: "mouse" });
  assert.equal(h.run("EQ_DRAG.on"), true);
  assert.equal(h.run("EQ_DRAG.i"), 0, "the point under the cursor is the one grabbed");
  h.document.dispatch("pointermove", { target: grab(), clientX: at.x2, clientY: at.y6, pointerId: 3 });
  assert.equal(h.run("PLY.eq.cfg.peq[0].freq"), 2000);
  assert.equal(h.run("PLY.eq.cfg.peq[0].gain"), 6);
  assert.equal(h.run("PLY.eq.cfg.preset"), "custom", "a dragged point leaves any preset");
  assert.equal(h.el("ply-peq-freq-0").value, "2000", "the folded form follows the drag without a rebuild");
  assert.equal(h.el("ply-peq-gain-0").value, "6");
  assert.equal(panel.htmlWrites, writes, "rebuilding the panel mid-drag would drop the canvas under the pointer");
  h.document.dispatch("pointerup", { target: grab(), pointerId: 3 });
  assert.equal(h.run("EQ_DRAG.on"), false);
  await h.run("savePlayerEQ()");
  assert.equal(cfg.peq[0].freq, 2000, "the drag reaches the device like a typed value does");

  // 每秒轮询与paintPlayerEQ 在拖拽期间只能重画，不能重建。
  h.document.dispatch("pointerdown", { target: grab(), clientX: at.x2, clientY: at.y6, pointerId: 4, pointerType: "mouse" });
  h.run("paintPlayerEQ()");
  assert.equal(panel.htmlWrites, writes, "a paint during a drag must not replace the canvas");
  h.run("paintPlayerEQ(true)");
  assert.ok(panel.htmlWrites > writes, "structural callers still get their rebuild");
  grab();
  h.document.dispatch("pointerup", { target: grab(), pointerId: 4 });

  // 滚轮改 Q，不动频率与增益，并吃掉页面滚动。
  let prevented = 0;
  h.document.dispatch("wheel", { target: grab(), clientX: at.x2, clientY: at.y6, deltaY: -1, preventDefault: () => prevented++ });
  assert.equal(h.run("PLY.eq.cfg.peq[0].q"), 1.1);
  assert.equal(h.run("PLY.eq.cfg.peq[0].gain"), 6, "the wheel is bandwidth only");
  assert.equal(prevented, 1);
  h.document.dispatch("wheel", { target: grab(), clientX: at.x2, clientY: at.y6, deltaY: 1, preventDefault: () => prevented++ });
  assert.equal(h.run("PLY.eq.cfg.peq[0].q"), 1, "the opposite notch returns it");

  // 触屏没有滚轮：按住不动切进 Q 档，此后上下拖的是带宽。
  h.document.dispatch("pointerdown", { target: grab(), clientX: at.x2, clientY: at.y6, pointerId: 5, pointerType: "touch" });
  const hold = h.run("EQ_DRAG.hold");
  assert.ok(h.timeouts.get(hold), "a held touch arms the bandwidth mode");
  h.now += 500; const task = h.timeouts.get(hold); h.timeouts.delete(hold); task.fn();
  assert.equal(h.run("EQ_DRAG.mode"), "q");
  h.document.dispatch("pointermove", { target: grab(), clientX: at.x2, clientY: at.y18, pointerId: 5, pointerType: "touch" });
  assert.equal(h.run("PLY.eq.cfg.peq[0].freq"), 2000, "bandwidth mode never moves the point sideways");
  assert.ok(h.run("PLY.eq.cfg.peq[0].q") > 1, "dragging up narrows the band");
  h.document.dispatch("pointerup", { target: grab(), pointerId: 5, pointerType: "touch" });

  // 双击加段、右键删段，段数上限走服务端同一个 8。
  const before = h.run("PLY.eq.cfg.peq.length");
  h.document.dispatch("dblclick", { target: grab(), clientX: at.x1, clientY: at.y6 });
  assert.equal(h.run("PLY.eq.cfg.peq.length"), before + 1);
  assert.equal(h.run("PLY.eq.cfg.peq[1].freq"), 1000);
  assert.equal(h.run("PLY.eq.cfg.peq[1].gain"), 6);
  grab();
  h.document.dispatch("contextmenu", { target: grab(), clientX: at.x1, clientY: at.y6, preventDefault: () => prevented++ });
  assert.equal(h.run("PLY.eq.cfg.peq.length"), before, "right-click removes the band it lands on");
  let removed = prevented;
  h.document.dispatch("contextmenu", { target: grab(), clientX: at.x1, clientY: at.y0, preventDefault: () => prevented++ });
  assert.equal(prevented, removed + 1, "the menu is eaten anywhere on the canvas, empty space included");
  assert.equal(h.run("PLY.eq.cfg.peq.length"), before);

  // 8 段是服务端 MaxPEQBands，加满后再双击只提示，不静默吞掉。
  h.run("while (PLY.eq.cfg.peq.length < 8) PLY.eq.cfg.peq.push({type:'peaking',freq:4000,gain:0,q:1})");
  h.document.dispatch("dblclick", { target: grab(), clientX: at.x1, clientY: at.y0 });
  assert.equal(h.run("PLY.eq.cfg.peq.length"), 8);
  assert.deepEqual(h.actions.at(-1), [h.run("appT('eqPeqFull')"), "warn"]);
  grab();

  // 只读会话拿到图，但拿不到手。
  h.run("SETTINGS.session={configured:true,authenticated:false,secure_context:true,can_setup:false}");
  const readonlyLen = h.run("PLY.eq.cfg.peq.length");
  h.document.dispatch("dblclick", { target: grab(), clientX: at.x1, clientY: at.y6 });
  h.document.dispatch("pointerdown", { target: grab(), clientX: at.x1, clientY: at.y6, pointerId: 9, pointerType: "mouse" });
  assert.equal(h.run("EQ_DRAG.on"), false);
  assert.equal(h.run("PLY.eq.cfg.peq.length"), readonlyLen);
});

// 预设卡片把「这条曲线长什么样」放进点击目标本身，A/B 则把「比较两版调法」变成一次点击。
// 两块都靠同一套画布几何，所以这里的断言一半在 DOM，一半直接喂假 ctx 看采样是否对齐。
test("preset cards draw their own curve and A/B keeps two tunings to flip", async t => {
  const h = harness(t); await h.live();
  const presets = [
    { id: "flat", name_zh: "平直", name_en: "Flat", mode: "graphic", preamp: 0, bands: new Array(16).fill(0) },
    { id: "bass", name_zh: "低音增强", name_en: "Bass", mode: "graphic", preamp: -3, bands: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] },
    { id: "p1", name_zh: "书房", name_en: "Study", user: true, mode: "peq", preamp: -1, peq: [
      { type: "peaking", freq: 5, gain: 99, q: 99 },
      { type: "bogus", freq: 120, gain: -4, q: 0.02 },
      { type: "lowshelf", freq: 80, gain: 3, q: 0.7 },
      { type: "peaking", freq: 4000, gain: 2, q: 1.4 }
    ] }
  ];
  const cfgs = { a: { enabled: true, preset: "flat", preamp: 0, bands: new Array(16).fill(0), mode: "graphic", peq: [], bypass: false } };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return presets;
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      if (method === "GET") return cfgs[id];
      if (method === "PUT") { cfgs[id] = { ...cfgs[id], ...body }; return { ok: true }; }
    }
    return undefined;
  };
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  const panel = h.el("ply-eq");

  // 分组与缩略图：参考曲线在上，自存曲线在下，每张卡都带自己的曲线和摘要。
  let html = panel.innerHTML;
  assert.equal((html.match(/class="eq-thumb/g) || []).length, 3, "every preset shows a thumbnail of its own curve");
  assert.equal((html.match(/class="eq-presets"/g) || []).length, 2, "reference curves and saved curves each get a grid");
  assert.ok(html.indexOf(h.run("appT('eqPreset')")) < html.indexOf(h.run("appT('eqPresetSaved')")), "reference curves group above the saved ones");
  assert.match(html, /class="eq-preset-name">书房</);
  assert.match(html, /data-preset="p1" aria-label="[^"]*书房/, "the thumbnail names the curve it draws");
  assert.doesNotMatch(html, /eq-preset-tag/, "a curve that matches a card needs no editing badge");
  assert.equal(panel.querySelector('[data-id="flat"]').getAttribute("aria-pressed"), "true", "the device's current curve is lit");
  assert.equal(panel.querySelector('[data-id="flat"]').parentElement.classList.contains("on"), true);

  // 缩略图与主曲线共用一份几何：顶点数、横轴两端、正负对称都由它决定。
  const trace = h.json(`(()=>{const g=eqGeomBox(200,60,12,4,56),p=[];eqTraceCurve({beginPath(){},moveTo:(x,y)=>p.push([x,y]),lineTo:(x,y)=>p.push([x,y])},[0,6,-6,0],g);return {n:p.length,x0:p[0][0],x3:p[3][0],y0:p[0][1],up:p[1][1],down:p[2][1]}})()`);
  assert.equal(trace.n, 4, "one vertex per sampled point");
  assert.ok(Math.abs(trace.x0) < 1e-6 && Math.abs(trace.x3 - 200) < 1e-6, "the trace runs edge to edge across the plot");
  assert.equal(trace.y0, 30, "0 dB sits on the plot midline");
  assert.ok(Math.abs((trace.up + trace.down) / 2 - trace.y0) < 1e-9, "+6 dB and -6 dB mirror around the midline");
  const thumb = on => h.json(`(()=>{const g=eqGeomBox(120,42,12,4,38),p={v:0,fill:false};eqPaintThumb({classList:{contains:()=>${on}}},{setTransform(){},clearRect(){},beginPath(){},closePath(){},stroke(){},fill(){p.fill=true},fillText(){},arc(){},setLineDash(){},moveTo(){p.v++},lineTo(){p.v++}},g,eqPresetCurve(PLY.eq.presets[1],48000),${on},1);return p})()`);
  assert.deepEqual(thumb(true), { v: 165, fill: true }, "the active card draws the midline, the curve and its fill");
  assert.deepEqual(thumb(false), { v: 163, fill: false }, "an inactive card keeps the outline and drops the body");
  assert.equal(h.json("eqPresetCurve(PLY.eq.presets[0],48000).every(v => Math.abs(v) < 0.05)"), true, "the flat preset is a straight line");
  const bassCurve = h.json("eqPresetCurve(PLY.eq.presets[1],48000)");
  assert.ok(bassCurve[0] > 0 && bassCurve[160] < 0, "bass boost decays to the preamp floor by 20 kHz");

  // 点卡片等于整条链换档：均衡类型、前置增益、滤波器一起套上，越界值按服务端口径收敛。
  h.run("ACT['ply-eq-pick']({ id: 'p1' })");
  assert.equal(h.run("PLY.eq.cfg.mode"), "peq", "a parametric preset switches the filter type, not just the gains");
  assert.deepEqual(h.json("PLY.eq.cfg.peq.map(b => [b.type, b.freq, b.gain, b.q])"), [
    ["peaking", 20, 24, 10], ["peaking", 120, -4, 0.1], ["lowshelf", 80, 3, 0.7], ["peaking", 4000, 2, 1.4]
  ], "applied filters land inside the limits the drag gestures use");
  assert.equal(h.run("PLY.eq.cfg.preamp"), -1);
  assert.equal(h.run("PLY.eq.cfg.bands.length"), 16, "a preset without graphic bands still pads the grid");
  await h.run("savePlayerEQ()");
  assert.equal(cfgs.a.peq.length, 4, "the device receives the same clamped list the card shows");
  assert.equal(panel.querySelector('[data-id="p1"]').getAttribute("aria-pressed"), "true");

  // 认不出的预设标签也要留下曲线，不然高亮会全灭看起来像坏了。
  h.run("ACT['ply-eq-pick']({ id: 'gone' })");
  assert.equal(h.run("PLY.eq.cfg.preset"), "gone", "an unknown label is kept rather than swallowed");
  h.run("ACT['ply-eq-pick']({ id: 'bass' })");
  assert.equal(h.run("PLY.eq.cfg.mode"), "graphic", "a graphic preset brings the fader grid back");
  assert.equal(h.run("PLY.eq.cfg.bands[0]"), 6);

  // 拖一杆就离开预设：高亮迁移不能靠重建面板，重建会连画布一起换掉。
  const writes = panel.htmlWrites;
  h.run("CHG['ply-eq-band']({value:'3',dataset:{band:'2'}})");
  assert.equal(h.run("PLY.eqThumbOn"), "custom");
  assert.equal(panel.htmlWrites, writes, "a fader drag relights the cards instead of rebuilding the panel");
  assert.equal(panel.querySelector('[data-id="bass"]').getAttribute("aria-pressed"), "false");
  const stale = panel.querySelector('[data-id="flat"]');
  stale.setAttribute("aria-pressed", "broken");
  h.run("eqSyncPresetCards()");
  assert.equal(stale.getAttribute("aria-pressed"), "broken", "the relight is gated on an actual highlight change");
  h.run("paintPlayerEQ(true)");
  assert.ok(panel.innerHTML.includes('class="eq-preset-tag mono">') && panel.innerHTML.includes(h.run("appT('eqCustom')")), "an edited curve says it is custom");

  // A/B：第一按只存档位，之后每次切档都精确回到另一档存下的增益。
  assert.equal(h.el("ply-eq-ab").title, h.run("appT('eqABFirst', { slot: 'B' })"), "the first press copies instead of pretending to switch");
  h.run("ACT['ply-eq-ab']()");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('eqABSlot', { slot: 'B' })"), "ok"]);
  assert.equal(h.el("ply-eq-ab-slot").textContent, "B");
  assert.equal(h.el("ply-eq-ab").getAttribute("aria-pressed"), "true");
  assert.equal(h.el("ply-eq-ab").title, h.run("appT('eqABSwitch', { from: 'B', to: 'A' })"));
  assert.equal(h.run("PLY.eq.cfg.bands[2]"), 3, "the first flip cannot lose the curve on screen");
  assert.equal(h.run("eqABReference(eqCurveSource(), PLY.eq.cfg)"), null, "two identical slots draw no reference line");
  h.run("CHG['ply-eq-band']({value:'-6',dataset:{band:'5'}})");
  assert.deepEqual(h.json("(()=>{const r=eqABReference(eqCurveSource(),PLY.eq.cfg);return r&&[r.slot,r.curve.length]})()"), ["A", 161], "the stored slot sits under the live curve");
  h.run("PLY.eq.cfg.mode='peq'; PLY.eq.cfg.peq=[]");
  assert.equal(h.run("eqABReference(eqCurveSource(), PLY.eq.cfg)"), null, "a reference line never crosses between filter types");
  h.run("PLY.eq.cfg.mode='graphic'; PLY.eq.cfg.peq=[]");
  h.run("ACT['ply-eq-ab']()");
  assert.equal(h.run("PLY.eq.cfg.bands[5]"), 0, "flipping back restores the stored slot exactly");
  assert.equal(h.run("PLY.eq.cfg.bands[2]"), 3);
  assert.equal(h.el("ply-eq-ab-slot").textContent, "A");
  assert.equal(h.json("(()=>{const r=eqABReference(eqCurveSource(),PLY.eq.cfg);return r&&r.slot})()"), "B");

  // 只读会话看见卡片，但点不动它们，也切不了档。
  h.calls.length = 0;
  h.run("SETTINGS.session={configured:true,authenticated:false,secure_context:true,can_setup:false}; paintPlayerEQ(true)");
  html = panel.innerHTML;
  assert.match(html, /data-act="ply-eq-pick"/, "a visitor still sees the curve cards");
  assert.match(html, /id="ply-eq-ab"[^>]*disabled/, "the audition button is locked with everything else");
  assert.doesNotMatch(html, /data-act="ply-eq-preset-del"/, "the delete entry disappears with the naming entry");
  h.run("ACT['ply-eq-pick']({ id: 'bass' }); ACT['ply-eq-ab']()");
  assert.equal(h.run("PLY.eq.cfg.preset"), "custom", "a visitor click changes nothing");
  assert.equal(h.run("eqAB().slot"), "a", "and it does not flip the audition slot either");
  assert.equal(h.calls.some(c => c.method === "PUT"), false, "no write leaves the browser");
  h.run("PLY.deviceKey='b::hw:1'");
  assert.deepEqual(h.json("eqAB()"), { device: "b::hw:1", slot: "a", a: null, b: null }, "the slots belong to a device, not to the session");
});

test("EQ buttons light from the device EQ switch instead of the panel state", async t => {
  const h = harness(t);
  const presets = [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
  const cfgs = {
    a: { enabled: false, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false },
    b: { enabled: false, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false }
  };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return presets;
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      if (method === "GET") return cfgs[id];
      if (method === "PUT") { cfgs[id] = { ...cfgs[id], ...body }; return { ok: true }; }
    }
    return undefined;
  };
  h.nodes = [h.node("a"), h.node("b")];
  h.devices = [h.device("a", { dsp_enabled: true }), h.device("b")];
  h.plays[deviceKey("a")] = h.play(); h.plays[deviceKey("b")] = h.play({ track_id: "song-b", session_id: "session-b" });
  h.queues[deviceKey("a")] = { tracks: ["song-a"], position: 0 }; h.queues[deviceKey("b")] = { tracks: ["song-b"], position: 0 };
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.init();

  const lit = id => h.el(id).classList.contains("on");
  assert.equal(lit("pb-eq"), true, "the chosen device has EQ on");
  assert.equal(h.el("pb-eq").getAttribute("aria-pressed"), "true");
  await h.run("selectPlayerBar('b::hw:1')");
  assert.equal(lit("pb-eq"), false, "a device without EQ keeps the dock button dark");
  assert.equal(h.el("pb-eq").disabled, false, "the dock stays clickable so EQ can be switched on");

  h.calls.length = 0;
  await h.run("ACT['pb-eq']()");
  await flush();
  assert.equal(h.run("PLY.eqOpen"), true, "the dock button opens the console");
  assert.equal(h.calls.some(c => c.method === "PUT"), false, "opening EQ must not switch EQ on by itself");
  assert.equal(lit("ply-eq-toggle"), false, "an open panel alone must not light the switch");
  h.run("CHG['ply-eq-enabled']({ checked: true })");
  await flush();
  assert.equal(cfgs.b.enabled, true);
  assert.equal(lit("ply-eq-toggle"), true, "enabling EQ lights the console switch at once");
  assert.equal(lit("pb-eq"), true, "the dock lights without waiting for the next poll");
  await h.run("ACT['ply-eq-toggle']()");
  assert.equal(h.run("PLY.eqOpen"), false, "the panel collapses");
  assert.equal(lit("pb-eq"), true, "a collapsed panel must not claim EQ is off");
  h.run("CHG['ply-eq-enabled']({ checked: false })");
  await flush();
  assert.equal(lit("pb-eq"), false);
  assert.equal(lit("ply-eq-toggle"), false);

  cfgs.a.bypass = true; cfgs.a.enabled = true; h.run("PLY.eq=null; PLY.eqOpen=true");
  await h.run("openPlayer('a::hw:1')");
  await flush();
  assert.equal(lit("pb-eq"), true, "the switch state drives the dock even for a bit-perfect device");
  assert.equal(lit("ply-eq-toggle"), true);
  assert.equal(h.el("ply-eq-toggle").disabled, true, "a bypassed EQ stays uneditable");
});

test("the console EQ panel is read-only until the administrator unlocks", async t => {
  const h = harness(t); await h.live();
  const cfgs = { a: { enabled: false, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false } };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      if (method === "GET") return cfgs[id];
      if (method === "PUT") { cfgs[id] = { ...cfgs[id], ...body }; return { ok: true }; }
    }
    return undefined;
  };
  h.run("SETTINGS.session={configured:true,authenticated:false,secure_context:true,can_setup:false}");
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  const html = h.el("ply-eq").innerHTML;
  assert.match(html, /均衡曲线仅管理员可调整/, "the panel says why it is frozen");
  assert.equal((html.match(/data-change="ply-eq-band"[^>]*disabled/g) || []).length, 16, "every slider is locked");
  assert.match(html, /data-change="ply-eq-enabled"[^>]*disabled/);
  assert.doesNotMatch(html, /ply-eq-preset-save/, "the writer entry does not exist for a visitor");
  h.calls.length = 0;
  h.run("CHG['ply-eq-band']({value:'6',dataset:{band:'0'}})");
  await h.run("savePlayerEQ()");
  await flush();
  assert.equal(h.calls.some(c => c.method === "PUT"), false, "a visitor drag never reaches the admin route");
  assert.equal(cfgs.a.bands[0], 0);
  h.run("SETTINGS.session.authenticated=true; paintPlayerEQ()");
  const unlocked = h.el("ply-eq").innerHTML;
  assert.doesNotMatch(unlocked, /均衡曲线仅管理员可调整/, "unlocking repaints the same panel without a reload");
  assert.match(unlocked, /data-act="ply-eq-preset-save"/);
  assert.equal((unlocked.match(/data-change="ply-eq-band"[^>]*disabled/g) || []).length, 0);
});

test("the console names a saved curve and forgets it again", async t => {
  const h = harness(t); await h.live();
  const preset = { id: "p1", name_zh: "书房", name_en: "Study", user: true, mode: "graphic", preamp: -2, bands: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] };
  const presets = [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }, preset];
  const cfgs = { a: { enabled: true, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false } };
  h.override = (method, route, body) => {
    if (route === "/dsp/presets" && method === "GET") return presets;
    if (route === "/dsp/presets" && method === "POST") { presets.push({ ...preset, id: "p2", name: body.name, user: true }); return { id: "p2", name_zh: body.name, user: true, ...body.config }; }
    if (route === "/dsp/presets/p1" && method === "DELETE") return { deleted: true };
    const m = route.match(/^\/nodes\/([^/]+)\/devices\/([^/]+)\/dsp$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      if (method === "GET") return cfgs[id];
      if (method === "PUT") { cfgs[id] = { ...cfgs[id], ...body }; return { ok: true }; }
    }
    return undefined;
  };
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  const html = h.el("ply-eq").innerHTML;
  assert.match(html, /data-act="ply-eq-preset-del" data-id="p1"/, "a saved curve can be removed");
  assert.match(html, /4 段已调，峰值 6\.0 dB/, "the row states what the curve does");
  assert.equal((html.match(/data-act="ply-eq-preset-del"/g) || []).length, 1, "reference curves are not offered for deletion");
  h.el("ply-eq-preset-name").value = "书房 · 低音";
  h.run("CHG['ply-eq-band']({value:'3',dataset:{band:'4'}})");
  await h.run("ACT['ply-eq-preset-save']()");
  await flush();
  const save = h.calls.find(c => c.method === "POST" && c.route === "/dsp/presets");
  assert.equal(save.body.name, "书房 · 低音");
  assert.equal(save.body.config.bands[4], 3, "the preset keeps the curve on screen");
  assert.equal(cfgs.a.preset, "p2", "naming a curve also points the device at it");
  assert.deepEqual(h.actions.at(-1), ["已保存预设「书房 · 低音」。", "ok"]);
  h.run("confirmDlg=async()=>true; PLY.eq.cfg.preset='p1'");
  await h.run("ACT['ply-eq-preset-del']({ id: 'p1' })");
  await flush();
  assert.ok(h.calls.some(c => c.method === "DELETE" && c.route === "/dsp/presets/p1"));
  assert.equal(h.run("PLY.eq.presets.some(p => p.id === 'p1')"), false);
  assert.equal(h.run("PLY.eq.cfg.preset"), "custom", "the dead label falls back instead of saving a dangling preset");
  assert.deepEqual(h.actions.at(-1), ["预设已删除。", "ok"]);
});

test("a UPnP renderer says the server EQ cannot reach it", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")];
  h.devices = [h.device("a", { transport: "dlna" })];
  h.override = (method, route) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: new Array(16).fill(0) }];
    if (/\/devices\/hw%3A1\/dsp$/.test(route)) return { enabled: false, preset: "flat", preamp: 0, bands: new Array(16).fill(0), bypass: false };
    return undefined;
  };
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  await h.init();
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  assert.equal(h.run("PLY.eq.dlna"), true);
  assert.match(h.el("ply-eq").innerHTML, /UPnP 渲染器/);
});

test("an async play failure toasts once and stays on the idle bar", async t => {
  const h = harness(t);
  h.nodes = [h.node("a")];
  const key = deviceKey("a");
  h.plays[key] = { connected: true, playing: false, state: "stopped", play_error: "终端 SETUP 失败（已拒绝）" };
  await h.init();
  const errToasts = () => h.actions.filter(a => a[1] === "err");
  assert.equal(errToasts().length, 1, "a new play_error toasts once");
  assert.equal(errToasts()[0][0], "播放启动失败：终端 SETUP 失败（已拒绝）");
  assert.equal(h.el("pb-sub").textContent, "上次播放失败：终端 SETUP 失败（已拒绝）");
  assert.equal(h.el("pb-sub").title, "终端 SETUP 失败（已拒绝）", "the untruncated reason stays on the title");
  await h.tick();
  assert.equal(errToasts().length, 1, "the unchanged error must not repeat");
  // The server clears play_error when the next play installs; the bar follows.
  h.plays[key] = { connected: true, playing: false, state: "stopped" };
  await h.tick();
  assert.equal(h.el("pb-sub").textContent, "选择播放设备，从音乐库推送播放");
  assert.equal(h.el("pb-sub").title, "");
  // A playing session owns the line again.
  h.plays[key] = h.play();
  await h.tick();
  assert.equal(h.el("pb-sub").textContent, "Live artist · Live album");
});

test("the clear arbiter converges a double click into exactly one full clear", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const rows = ids => ids.map(id => ({ track_id: id }));
  h.override = (method, route, body) => {
    if (method === "PUT" && route === "/nodes/a/queue") { h.queues[key] = { tracks: rows(body.track_ids), position: body.position }; return h.queues[key]; }
    if (method === "POST" && route === deviceRoute("a", "stop")) { h.plays[key] = h.play({ playing: false, state: "idle", track_id: "" }); return {}; }
  };
  h.queues[key] = { tracks: rows(["s1", "s2", "s3"]), position: 1 }; await h.tick();
  h.calls.length = 0;
  // 第一次点击只武装判定窗，绝不动表：这条是双击语义里最容易被写坏的地方。
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  assert.equal(h.calls.filter(queueWriteCall).length, 0, "the first click never rewrites the queue on the spot");
  assert.equal(h.run("PLY_CLEAR_PENDING"), key, "the first click arms the window for this device only");
  // 窗口内的第二次点击直接落到整表清空，且只写一次。
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  await h.tick();
  assert.deepEqual(h.calls.filter(queueWriteCall).map(c => c.body.track_ids), [[]], "the second click clears the whole table exactly once, without dropping the tail first");
  assert.equal(h.calls.filter(c => c.route.split("?")[0].endsWith("/stop")).length, 1, "the full clear still stops playback");
  assert.equal(h.run("PLY_CLEAR_PENDING"), null, "the window disarms once it has fired");
  // 另一台设备带未播放尾段时不受未散窗口影响：判定窗按 deviceKey 分别持有。
  const bkey = "b::hw:1";
  h.run("S.nodeQueue['" + bkey + "'] = { tracks: [{ track_id: 't1' }, { track_id: 't2' }], position: 0 }");
  h.run("ACT['ply-clear']({ id: '" + bkey + "' })");
  assert.equal(h.run("PLY_CLEAR_PENDING"), bkey, "another device arms its own window");
  // 整表清空后的 a 只剩空队列：一次点击只给空提示，不解 b 的窗；a 恢复尾段后才重新武装。
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  assert.equal(h.run("PLY_CLEAR_PENDING"), bkey, "an empty queue does not steal another device's window");
  h.run("S.nodeQueue['" + key + "'] = { tracks: [{ track_id: 's1' }, { track_id: 's2' }, { track_id: 's3' }], position: 1 }");
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  assert.equal(h.run("PLY_CLEAR_PENDING"), key, "and a device with a fresh tail arms again on its own");
});

test("a queue with no unplayed tail clears the whole table on the first click", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.run("confirmDlg = async () => true");
  const rows = ids => ids.map(id => ({ track_id: id }));
  h.override = (method, route, body) => {
    if (method === "PUT" && route === "/nodes/a/queue") { h.queues[key] = { tracks: rows(body.track_ids), position: body.position }; return h.queues[key]; }
    if (method === "POST" && route === deviceRoute("a", "stop")) { h.plays[key] = h.play({ playing: false, state: "idle", track_id: "" }); return {}; }
  };
  // 光标已停在最后一行：没有未播放尾段可丢，按钮变成「清空全部」，第一下就整表清空。
  h.queues[key] = { tracks: rows(["s1", "s2"]), position: 1 }; await h.tick();
  assert.equal(h.el("ply-clear").innerHTML.includes("清空全部"), true, "the button labels the full clear when no tail is left");
  assert.equal(h.el("ply-clear").classList.contains("danger"), true, "the full-clear state carries the destructive marking");
  assert.equal(h.el("ply-clear").title.includes("含当前曲目"), true, "the tooltip says the current track goes too");
  h.calls.length = 0;
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  await h.tick();
  assert.equal(h.run("PLY_CLEAR_PENDING"), null, "no decision window is armed for the full clear");
  assert.deepEqual(h.calls.filter(queueWriteCall).map(c => c.body.track_ids), [[]], "one click writes the empty table exactly once");
  assert.equal(h.calls.filter(c => c.route.split("?")[0].endsWith("/stop")).length, 1, "the full clear stops playback");
  // 队列空了之后按钮回到普通文案，再点击只剩空队列提示，不写表也不停播。
  await h.tick();
  assert.equal(h.el("ply-clear").innerHTML.includes("清空全部"), false, "an empty queue is not labelled as a full clear");
  assert.equal(h.el("ply-clear").classList.contains("danger"), false, "the destructive marking drops with the tail state");
  h.calls.length = 0;
  h.run("ACT['ply-clear']({ id: '" + key + "' })");
  await h.tick();
  assert.equal(h.calls.filter(queueWriteCall).length, 0, "clearing an empty queue writes nothing");
});

test("two clicks on one queue row jump exactly once, and a blocked jump says why", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.override = (method, route) => {
    if (method === "POST" && route.indexOf("/queue/jump") > -1) return { ok: true };
    return null;
  };
  h.queues[key] = { tracks: [{ track_id: "s1" }, { track_id: "s2" }, { track_id: "s3" }], position: 0 };
  await h.tick();
  // 事件对象是手搭的：队列行由虚拟列表渲染，测试里要钉的是点按计数，不是 DOM 本身。
  const ev = (idx, conn) => "(() => { const row = { dataset: { idx: '" + idx + "', connected: '" + conn + "' }, closest: sel => (sel === '.q-row' ? row : (sel === '#ply-qlist' ? {} : null)) }; return { target: row, preventDefault() {} }; })()";
  h.calls.length = 0; h.actions.length = 0;
  h.run("onQueueRowTap(" + ev(2, "1") + ")");
  assert.equal(h.calls.length, 0, "the first tap of a double-click must not jump on the spot");
  h.run("onQueueRowTap(" + ev(2, "1") + ")");
  await h.tick();
  const jumps = h.calls.filter(c => c.method === "POST" && c.route.indexOf("/queue/jump") > -1);
  assert.equal(jumps.length, 1, "two taps on the same row jump exactly once");
  assert.equal(JSON.parse(JSON.stringify(jumps[0].body || {})).index, 2, "and they jump to the clicked row");
  h.calls.length = 0; h.actions.length = 0;
  // 另一行的点按不继承上一个点按的计数，否则连点两行会跳错曲目。
  h.run("onQueueRowTap(" + ev(1, "1") + ")");
  h.run("onQueueRowTap(" + ev(2, "1") + ")");
  await h.tick();
  assert.equal(h.calls.filter(c => c.route.indexOf("/queue/jump") > -1).length, 0, "taps on two different rows never combine into a jump");
  h.calls.length = 0; h.actions.length = 0;
  // 被守卫挡下时不再静默：告诉用户是设备没连上，而不是让按钮看起来坏了。
  h.run("onQueueRowTap(" + ev(2, "0") + ")");
  h.run("onQueueRowTap(" + ev(2, "0") + ")");
  await h.tick();
  assert.equal(h.calls.filter(c => c.route.indexOf("/queue/jump") > -1).length, 0, "a disconnected queue never jumps");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('plyQueueTapDisconnected')"), "warn"], "and the reason surfaces as a toast");
});

test("touch dragging an EQ fader repaints live and the sheet folds back", async t => {
  const h = harness(t); await h.live();
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true,can_setup:false}");
  const cfg = { enabled: true, preset: "flat", preamp: 0, bands: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0], bypass: false };
  h.override = (method, route) => {
    if (route === "/dsp/presets") return [{ id: "flat", name_zh: "平直", name_en: "Flat", preamp: 0, bands: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0] }];
    if (/^\/nodes\/[^/]+\/devices\/[^/]+\/dsp$/.test(route)) return method === "GET" ? cfg : { ok: true };
    return undefined;
  };
  await h.run("openPlayer('a::hw:1')");
  h.run("PLY.eqOpen=true");
  await h.run("loadPlayerEQ()");
  assert.match(h.el("ply-eq").innerHTML, /data-act="ply-eq-close"/, "the mobile sheet carries its own close button");
  const eqCss = fs.readFileSync(path.join(assets, "style.css"), "utf8");
  assert.match(eqCss, /\.ply-eq-close\s*\{\s*display:\s*inline-flex/, "the close button shows on the desktop popover too");
  assert.doesNotMatch(eqCss, /\.ply-eq-close\s*\{\s*display:\s*none/, "an expanded EQ panel must never hide its close button");
  h.run('onInput({ target: { value: "5.5", dataset: { change: "ply-eq-band", band: "3" } } })');
  assert.equal(h.run("PLY.eq.cfg.bands[3]"), 5.5, "input updates the curve while the finger is still down");
  assert.equal(h.el("ply-eq-band-3").textContent, "5.5", "the gain label follows without waiting for change");
  assert.equal(h.run("PLY.eq.cfg.preset"), "custom");
  h.run('onInput({ target: { value: "-2", dataset: { change: "ply-eq-preamp" } } })');
  assert.equal(h.run("PLY.eq.cfg.preamp"), -2);
  assert.equal(h.el("ply-eq-preamp-val").textContent, "-2.0");
  h.run('CHG["ply-eq-band"]({ value: "5.5", dataset: { band: "3" } })');
  assert.equal(h.calls.filter(c => c.method === "PUT" && /\/dsp$/.test(c.route)).length, 0, "the save waits for the debounce, not every tick of the drag");
  h.run("ACT['ply-eq-close']()");
  assert.equal(h.run("PLY.eqOpen"), false, "the close button folds the sheet back");
  assert.ok(h.el("ply-eq").classList.contains("hidden"));
  assert.equal(h.el("ply-eq").innerHTML, "");
});

test("global search v2 fetches one ranked bundle with skeletons, counts, covers and see-all exits", async t => {
  const h = harness(t); await h.live();
  h.override = (method, route) => {
    if (method !== "GET" || !route.startsWith("/library/search")) return undefined;
    return {
      query: "road", limit: 8,
      albums: { total: 2, items: [{ name: "Abbey Road", artist: "The Beatles", album: "Abbey Road", year: 1969, track_count: 17, cover_hash: "h1" }] },
      artists: { total: 1, items: [{ name: "The Beatles", track_count: 40 }] },
      tracks: { total: 1, items: [{ cover_hash: "h2", track: { id: "t1", title: "Come Together", album: "Abbey Road", artist: "The Beatles" } }] },
    };
  };
  h.run("S.playlists = [{ id: 'p1', name: 'Road Trip', count: 12 }]");
  h.run("openAlbumPage = (artist, album) => { window.__album = [artist, album]; }");
  const inflight = h.run("gsQuery('road')");
  assert.match(h.el("gs-pop").innerHTML, /gs-skel/, "the panel paints skeleton rows while the bundle is in flight");
  await inflight;
  await flush();
  assert.equal(h.run("!!gsPanel()"), true, "the panel opens once the bundle arrives");
  assert.deepEqual(h.json("GS.items.map(i => i.act)"), ["album", "artist", "track", "playlist"], "hits group by source in order");
  const html = h.el("gs-pop").innerHTML;
  assert.match(html, /专辑 · 2/, "group titles carry the server-side hit total");
  assert.match(html, /\/covers\/h1\/96/, "album rows ride their cover thumbnail through the existing cover channel");
  assert.doesNotMatch(html, /\/covers\/[^/"']\/(?!96\/|256\/|384\/|640\/)\d+/, "every search row must ask a size the cover route serves, else the img breaks");
  assert.match(html, /<b>/, "the matched term is highlighted in the row name");
  assert.match(html, /data-act="gs-seeall" data-cat="albums"/, "an overflowing album group offers the see-all exit");
  assert.doesNotMatch(html, /data-cat="artists"/, "a group that fits on the page stays without an exit");
  assert.equal(h.paths().filter(p => p === "/library/search").length, 1, "one request answers all three library groups");
  assert.match(html, /data-act="gs-pick" data-idx="2"/, "every row carries its flat pick index");
  // 输入法候选态的 Enter 归 IME：不能把首行当成已选。
  h.run("onKey({ key: 'Enter', isComposing: true, target: { id: 'global-search' }, preventDefault() {} })");
  assert.equal(h.run("GS.active"), -1, "an Enter still held by the IME must not pick rows");
  // 键盘：↓ 三次指到曲目行，Enter 直接在当前输出目标起播。
  h.run("onKey({ key: 'ArrowDown', target: { id: 'global-search' }, preventDefault() {} })");
  h.run("onKey({ key: 'ArrowDown', target: { id: 'global-search' }, preventDefault() {} })");
  h.run("onKey({ key: 'ArrowDown', target: { id: 'global-search' }, preventDefault() {} })");
  assert.equal(h.run("GS.active"), 2, "the highlight walks down the flat list");
  h.calls.length = 0; h.actions.length = 0;
  await h.run("onKey({ key: 'Enter', target: { id: 'global-search' }, preventDefault() {} })");
  await flush();
  const play = h.calls.find(c => c.method === "POST" && c.route === "/nodes/a/play");
  assert.ok(play && play.body.track_id === "t1" && play.body.device_key === "a::hw:1", "Enter pushes the track to the live device");
  assert.equal(h.actions.at(-1)?.[0], h.run("appT('gsPlaying', { title: 'Come Together' })"), "the push is announced once");
  assert.equal(h.run("GS.active"), -1, "picking closes the panel and resets the highlight");
  // 专辑行 Enter 走 openAlbumPage，而不是起播。
  await h.run("gsQuery('road')");
  await h.run("onKey({ key: 'Enter', target: { id: 'global-search' }, preventDefault() {} })");
  await flush();
  assert.deepEqual(h.json("window.__album || null"), ["The Beatles", "Abbey Road"], "without a highlight Enter runs the first row");
  // Esc 收起。
  await h.run("gsQuery('road')");
  h.run("onKey({ key: 'Escape', target: { id: 'global-search' }, preventDefault() {} })");
  assert.equal(h.run("!!gsPanel()"), false, "Escape folds the panel back");
  // 输入框走 250ms 防抖：触发前不发检索，触发后只有一个 bundle 请求。
  h.run("onInput({ target: { id: 'global-search', value: 'road again' } })");
  const before = h.paths().filter(p => p === "/library/search").length;
  const due = [...h.timeouts.entries()].find(([, task]) => task.ms === 250);
  assert.ok(due, "typing schedules exactly one debounced query");
  h.timeouts.delete(due[0]); h.now = due[1].at; due[1].fn(); await flush();
  assert.equal(h.paths().filter(p => p === "/library/search").length, before + 1, "the debounce fires one bundle request, not three browse calls");
  assert.equal(h.run("!!gsPanel()"), true, "and the panel reopens with fresh hits");
  // 全空的命中集留一块空态面板，而不是把框改成没反应。
  h.override = (method, route) => (method === "GET" && route.startsWith("/library/search")
    ? { albums: { total: 0, items: [] }, artists: { total: 0, items: [] }, tracks: { total: 0, items: [] } } : undefined);
  h.run("S.playlists = []");
  await h.run("gsQuery('zzz-none')");
  assert.match(h.el("gs-pop").innerHTML, /gs-empty/, "no hits renders the empty-state line");
  assert.equal(h.json("GS.items.length"), 0);
});

test("global search picks route to their pages, see-all keeps the term and navigation clears the box", async t => {
  const h = harness(t); await h.live();
  h.override = (method, route) => (method === "GET" && route.startsWith("/library/search") ? (route.includes("q=road") ? {
    query: "road", limit: 8,
    albums: { total: 9, items: [{ name: "Road to Nowhere", artist: "Talking Heads", album: "Road to Nowhere" }] },
    artists: { total: 0, items: [] }, tracks: { total: 0, items: [] },
  } : { albums: { total: 0, items: [] }, artists: { total: 0, items: [] }, tracks: { total: 0, items: [] } }) : undefined);
  h.run("S.playlists = []");
  h.run("openPlaylistPage = id => { window.__pl = id; }");
  h.run("openArtistAlbums = name => { window.__ar = name; }");
  h.run("openLibraryTab = tab => { window.__tab = tab; }");
  await h.run("gsQuery('终端')");
  assert.deepEqual(h.json("GS.items.map(i => i.act)"), ["device", "device"], "terminals come from the live node list");
  // 播放清单行直达清单页。
  h.run("S.playlists = [{ id: 'p1', name: 'Terminal Mix', count: 3 }]");
  await h.run("gsQuery('terminal')");
  assert.ok(h.json("GS.items.some(i => i.act === 'playlist')"), "playlists match case-insensitively");
  await h.run("gsPick(GS.items.findIndex(i => i.act === 'playlist'))");
  await flush();
  assert.equal(h.json("window.__pl || null"), "p1", "the playlist row opens its page");
  // 「查看全部」进曲库分类：词跟着进框，S.search 同步。
  await h.run("gsQuery('road')");
  await h.run("gsSeeAll('albums')");
  await flush();
  assert.equal(h.json("window.__tab || null"), "albums", "see-all lands on the albums grid");
  assert.equal(h.el("global-search").value, "road", "and the term travels with it");
  assert.equal(h.run("S.search"), "road");
  // 设备行把词回填进顶栏，设备视图的本地过滤照常接手。
  await h.run("gsQuery('终端')");
  await h.run("gsPick(GS.items.findIndex(i => i.act === 'device'))");
  await flush();
  assert.equal(h.run("S.view"), "devices", "the device row jumps to the terminals view");
  assert.equal(h.el("global-search").value, "终端", "and keeps the term in the box for the view filter");
  assert.equal(h.run("S.search"), "终端");
  // setView 收尾：面板收起、搜索串与输入框一并清空。
  await h.run("gsQuery('终端')");
  assert.equal(h.run("!!gsPanel()"), true);
  h.run("setView('overview')");
  assert.equal(h.run("!!gsPanel()"), false, "navigating away folds the panel");
  assert.equal(h.el("global-search").value, "", "the box resets with the view");
  assert.equal(h.run("S.search"), "");
});

test("global search remembers recent terms, defers IME composition and answers Ctrl+K", async t => {
  const h = harness(t); await h.live();
  // The composition and focus listeners install on document inside boot().
  h.run("boot()");
  h.run("globalThis.localStorage = { m: new Map(), getItem(k) { return this.m.has(k) ? this.m.get(k) : null; }, setItem(k, v) { this.m.set(k, String(v)); }, removeItem(k) { this.m.delete(k); } }");
  h.override = (method, route) => (method === "GET" && route.startsWith("/library/search") ? {
    query: "abbey", limit: 8,
    albums: { total: 1, items: [{ name: "Abbey Road", artist: "The Beatles", album: "Abbey Road" }] },
    artists: { total: 0, items: [] }, tracks: { total: 0, items: [] },
  } : undefined);
  h.run("S.playlists = []");
  // 空框无历史：不铺面板。
  await h.run("gsQuery('')");
  assert.equal(h.run("!!gsPanel()"), false, "no history means an empty box keeps the panel folded");
  h.run("gsHistoryPush('abbey'); gsHistoryPush('beatles'); gsHistoryPush('abbey')");
  assert.equal(h.json("JSON.parse(localStorage.getItem(GS_HISTORY_KEY)).length"), 2, "the newest term replaces its duplicate");
  await h.run("gsQuery('')");
  assert.match(h.el("gs-pop").innerHTML, /最近搜索/, "an empty box echoes recent terms");
  assert.match(h.el("gs-pop").innerHTML, /清空历史/, "and offers to wipe them");
  // 历史行点击：回填输入框并真实检索。
  await h.run("gsPick(0)");
  await flush();
  assert.equal(h.el("global-search").value, "abbey", "the first history row is the newest term");
  assert.ok(h.paths().some(p => p === "/library/search"), "history rows run a real search");
  h.run("for (let i = 0; i < 10; i++) gsHistoryPush('t' + i);");
  assert.equal(h.json("JSON.parse(localStorage.getItem(GS_HISTORY_KEY)).length"), 8, "history caps at eight terms");
  assert.equal(h.json("JSON.parse(localStorage.getItem(GS_HISTORY_KEY))[0]"), "t9", "newest first");
  // 输入法：合成期间不排查询，落词后补一次。
  const sched = () => [...h.timeouts.entries()].filter(([, task]) => task.ms === 250).length;
  h.document.dispatch("compositionstart", {});
  assert.equal(h.run("GS.composing"), true, "composition start mutes the debouncer");
  const n0 = sched();
  h.run("gsSchedule('wei')");
  assert.equal(sched(), n0, "no debounce timer while the IME holds the term");
  h.document.dispatch("compositionend", { target: { id: "global-search", value: "威" } });
  assert.equal(h.run("GS.composing"), false);
  assert.equal(sched(), n0 + 1, "the committed word schedules the deferred query");
  // Ctrl+K：聚焦输入框，空框带回历史面板。
  h.run("gsClose()");
  h.run("window.__box = document.querySelector('#global-search')");
  h.el("global-search").value = "";
  h.run("onKey({ key: 'k', ctrlKey: true, target: { closest: () => null }, preventDefault() {} })");
  assert.equal(h.run("document.activeElement === window.__box"), true, "Ctrl+K focuses the search box");
  assert.match(h.el("gs-pop").innerHTML, /最近搜索/, "and an empty box opens straight into the history");
  h.run("gsHistoryClear()");
  assert.equal(h.run("localStorage.getItem(GS_HISTORY_KEY) === null"), true, "clear-history drops the stored list");
  assert.equal(h.run("!!gsPanel()"), false, "and folds the panel back");
});

/* ---- 随意听（服务端补队列）：开关落在队列操作条与主页页签，播放条上不出现 ---- */
test("the radio switch lights off the queue poll alone and marks a stalled filler", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  assert.ok(!h.el("pb-radio-toggle"), "播放条不带电台控件：开与关落在队列操作条与主页页签，实况也不上播放条");
  await h.run("openPlayer('a::hw:1')");
  assert.ok(h.el("ply-radio-toggle"), "队列头挂着这颗开关");
  assert.equal(h.el("ply-radio-toggle").disabled, false, "a connected output enables it");
  assert.equal(h.el("ply-radio-toggle").classList.contains("active"), false, "the filler starts off");
  assert.equal(h.el("ply-radio-toggle").title, h.run("appT('radioOffTip')"));
  h.queues[key] = { tracks: ["song-a", "song-b"], position: 0, radio: { active: true, session: { served: 12 }, queue_len: 2, tail: 2 } };
  await h.tick();
  assert.equal(h.el("ply-radio-toggle").classList.contains("active"), true, "the radio block carried by the queue poll lights the switch");
  assert.equal(h.el("ply-radio-toggle").getAttribute("aria-pressed"), "true");
  assert.equal(h.el("ply-radio-toggle").title, h.run("appT('radioOnTip')"));
  h.queues[key] = { tracks: ["song-a"], position: 0, radio: { active: true, session: { served: 12, last_error: "候选池已空" } } };
  await h.tick();
  assert.equal(h.el("ply-radio-toggle").classList.contains("stale"), true, "a filler that cannot top up shows it on the switch");
  assert.equal(h.el("ply-radio-toggle").title, h.run("appT('radioStalledTip')"), "and the tooltip stays ours, not the server sentence");
  assert.ok(!h.el("pb-sub").textContent.includes("候选池"), "the raw error text never reaches the bar");
});

test("pressing the radio switch anchors the session on the playing track", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 0 };
  await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  const call = h.calls.find(c => c.route === "/nodes/a/radio/start");
  assert.ok(call, "the write goes to the radio start verb");
  assert.deepEqual(call.body, { device_key: key, track_id: "song-a", narrow: "library", novelty: 5, batch: 5 }, "在播那首当种子，偏好跟着一起下去，第一批就按存的轴选");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].radio.active"), true, "the response queue view owns the lit state");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('radioStartedToast', { count: 4 })"), "ok"], "跑道只剩一首，回执按补入的条数说");
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "radio-1", "radio-2", "radio-3", "radio-4"], "电台曲目接在未播尾部之后");
});

test("开启时跑道还长就一首不塞，回执改说播完后续排", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: ["song-a", "song-b", "song-c", "song-d"].map(id => ({ track_id: id })), position: 0 };
  await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  assert.deepEqual(queueIds(h), ["song-a", "song-b", "song-c", "song-d"], "未播的还有三首，电台不抢先塞行");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].radio.active"), true, "电台照样挂上，等队列见底再续排");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('radioStartedArmedToast')"), "ok"], "回执说的是播完后续排，而不是排入 0 首");
});

test("the radio starts unanchored while the bar is idle", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.plays[key] = { connected: true, playing: false, state: "idle", track_id: "" };
  await h.tick();
  h.calls.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  assert.deepEqual(h.calls.find(c => c.route === "/nodes/a/radio/start").body, { device_key: key, track_id: "", narrow: "library", novelty: 5, batch: 5 }, "no anchor means the pool picks its own opener");
});

test("a second press stops the filler and leaves the queued rows alone", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }], position: 0, radio: { active: true, session: { served: 2 } } };
  await h.run("openPlayer('a::hw:1')");
  await h.tick();
  assert.equal(h.el("ply-radio-toggle").classList.contains("active"), true);
  h.calls.length = 0; h.actions.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  assert.deepEqual(h.paths().filter(p => p.endsWith("/radio/stop")), ["/nodes/a/radio/stop"]);
  assert.equal(h.calls.filter(c => c.method === "POST" && c.route.split("?")[0] === "/nodes/a/queue").length, 0, "stopping the radio never rewrites the queue");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].radio"), undefined, "the lit state clears once the stop is confirmed");
  assert.deepEqual(queueIds(h), ["song-a", "song-b"], "what the radio already served stays queued");
  assert.deepEqual(h.actions.at(-1), [h.run("appT('radioStoppedToast')"), "ok"]);
});

test("a refused radio start rolls the optimistic light back", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  await h.run("openPlayer('a::hw:1')");
  let seen = null;
  h.override = (method, route) => {
    if (route !== "/nodes/a/radio/start") return undefined;
    seen = [h.el("ply-radio-toggle").classList.contains("active"), h.el("ply-radio-toggle").disabled];
    throw new Error("库里没有可随意听的曲目");
  };
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  h.override = null;
  assert.deepEqual(seen, [true, true], "the switch lights and locks before the answer arrives");
  assert.equal(h.el("ply-radio-toggle").classList.contains("active"), false, "a refused start falls back to off");
  assert.equal(h.run("S.nodeQueue['a::hw:1'].radio"), undefined, "and nothing of the guess survives on the queue");
  assert.deepEqual(h.actions.at(-1), ["库里没有可随意听的曲目", "err"], "the server reason is what gets toasted");
});

test("the radio switch ignores a second press while its write is in flight", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  const pending = deferred();
  h.override = (method, route) => route === "/nodes/a/radio/start" ? pending.promise : undefined;
  const first = h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  await flush();
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  pending.resolve({ radio: { served: 2 }, queue: { tracks: ["song-a", "song-b"], position: 0, radio: { active: true } } });
  await first;
  assert.equal(h.count("/nodes/a/radio/start"), 1, "one in-flight write per device");
});

test("queue rows name why the radio served them and drop tokens the console does not know", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const rows = id => ({ track_id: id, artist: "歌手", album: "专辑", duration_ms: 61000 });
  h.queues[key] = {
    tracks: [{ ...rows("song-a"), reason: "genre|fav" }, { ...rows("song-b"), reason: "loose|mystery" }, rows("song-c")],
    position: 0, radio: { active: true, session: { served: 3 } }
  };
  await h.tick();
  const html = h.el("ply-qlist").innerHTML.split('<div class="q-row').slice(1);
  assert.equal(html.length, 3, "one segment per row");
  assert.ok(html[0].includes(h.run("appT('radioWhyGenre')")) && html[0].includes(h.run("appT('radioWhyFav')")), "both credits of the row reach the sub line");
  assert.ok(html[1].includes(h.run("appT('radioWhyLoose')")), "a known token still translates beside an unknown one");
  assert.ok(!html[1].includes("mystery"), "an unrecognised token never reaches the screen");
  assert.ok(!html[2].includes("q-reason"), "a row without a reason paints exactly as before");
});

test("电台行带一枚归因徽标，理由全称不靠 hover 才拿得到", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = {
    tracks: [{ track_id: "song-a", reason: "genre|unheard" }, { track_id: "song-b" }],
    position: 0, radio: { active: true, session: { served: 2 } }
  };
  await h.tick();
  const rows = h.el("ply-qlist").innerHTML.split('<div class="q-row').slice(1);
  assert.match(rows[0], /class="q-reason"><svg/, "标了理由的行前面挂着电台徽标，一眼看得出是电台续排的");
  assert.ok(!rows[1].includes("q-reason"), "没有理由的行一个字节都不多");
});

// §14.5 B 档：旁证只许报出处、不许报流派，而且这一面走过流派范围要界面自己说出来。
test("旁证理由报出处不报流派，放宽那一面在队列里留一句", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  h.queues[key] = {
    tracks: [{ track_id: "song-a", artist: "藝人", reason: "hint_artist|genre" }, { track_id: "song-b", reason: "hint_near" }],
    position: 0,
    radio: { active: true, session: { served: 2, hints: true, scope: { genre: "Jazz" }, anchor: { genres: "Jazz" } } }
  };
  await h.tick();
  const rows = h.el("ply-qlist").innerHTML.split('<div class="q-row').slice(1);
  assert.ok(rows[0].includes(h.run("appT('radioWhyHintArtist')")), "同藝人旁证有自己的说法");
  assert.ok(rows[1].includes(h.run("appT('radioWhyHintNear')")), "同碟旁证有自己的说法");
  assert.ok(!rows[1].includes(h.run("appT('radioWhyGenre')")), "只有旁证的行不蹭流派说法");
  assert.equal(h.el("ply-radio-note").textContent, h.run("appT('radioHintsTip')"), "会话标了 hints 就把这句排在队列上方，不靠 hover");
  h.queues[key].radio.session.hints = false;
  await h.tick();
  assert.equal(h.el("ply-radio-note").textContent, "", "A 档没放宽就不凭空提示");
  assert.equal(h.el("ply-radio-note").dataset.shown, "0", "没话说时这一行根本不占位");
});

test("电台面板从队列操作条退了，实况只留一句", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  assert.equal(h.el("ply-radio-cfg"), null, "队列头不再有那颗偏好面板键，两档设定搬到设置里");
  assert.ok(!h.el("ply-body").innerHTML.includes("data-scope"), "档位键形整批从播放页消失，不留半套");
  assert.ok(h.el("ply-radio-note"), "改挂的是队列上方一句实况");
  assert.equal(h.el("ply-radio-note").dataset.shown, "0", "电台没开时这一行不出场");
  assert.equal(h.el("ply-radio-note").textContent, "", "没有会话就不编一句话");
  h.queues[key] = {
    tracks: [{ track_id: "song-a", reason: "genre|unheard" }, { track_id: "song-b" }],
    position: 0,
    radio: {
      active: true, tail: 1,
      session: { served: 7, novelty: 5, scope: { artist: "歌手" }, anchor: { artist: "歌手", album: "专辑", genres: "Electronic;Ambient", source_id: "srv" } }
    }
  };
  await h.tick();
  assert.equal(h.el("ply-radio-note").dataset.shown, "0", "电台开着也没什么可播的：读数与当前曲理由不再上屏");
  assert.equal(h.el("ply-radio-note").classList.contains("ply-radio-stall"), false, "没见底就不上警示色");
});

test("停顿只在候选见底那种情形指路去设置，另两种不劝", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const key = deviceKey("a");
  const note = () => h.el("ply-radio-note");
  const stalled = (scope, stall) => ({
    tracks: [{ track_id: "song-a" }], position: 0,
    radio: {
      active: true,
      session: {
        served: 9, novelty: 5, last_error: "候选池已空", stall, scope,
        anchor: { artist: "歌手", album: "专辑", genres: "Electronic;Ambient", source_id: "srv" }
      }
    }
  });
  h.queues[key] = stalled({ artist: "歌手" }, "pool"); await h.tick();
  assert.equal(note().textContent, h.run("appT('radioStalledNarrowTip')"), "见底且收窄着：这句指路的话落在队列里");
  assert.equal(note().dataset.shown, "1");
  assert.equal(note().classList.contains("ply-radio-stall"), true, "见底那句是警示色，不是灰字");
  h.queues[key] = stalled({ artist: "歌手" }, "queue"); await h.tick();
  assert.equal(note().textContent, "", "队列装满时劝人放宽范围是错的");
  h.queues[key] = stalled({ artist: "歌手" }, "read"); await h.tick();
  assert.equal(note().textContent, "", "读取失败也不是范围的问题");
  h.queues[key] = stalled({}, "pool"); await h.tick();
  assert.equal(note().textContent, "", "已经在整个曲库上，无处可宽就不指路");
  assert.equal(note().classList.contains("ply-radio-stall"), false, "不指路时警示色也一并撤掉");
});

// 批二：随意听、最近听过、常听收进主页同一张卡的同一排页签。面板只管排曲——开关、读数砖与
// 「打开队列」都不在这面上，开台就是推送本身，停台与看队列归队列操作条。

test("主页把随意听并进最近听过那排页签，四项同处一张卡", async t => {
  const h = harness(t); await h.live();
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${deviceKey('a')}|track"); paintOvRecent()`);
  const html = () => h.el("ov-recent").innerHTML;
  const tabs = () => (html().match(/data-act="ov-recent-tab" data-tab="[^"]+"/g) || []).map(s => s.split('"').at(-2));
  assert.deepEqual(tabs(), ["recent", "top", "added", "radio"], "随意听与刚听过、常听、新添加的专辑排在同一行");
  assert.match(html(), /aria-selected="true" data-act="ov-recent-tab" data-tab="radio"/, "这一面是选中的那页");
  assert.ok(h.el("ov-radio"), "面板就地铺开");
  assert.ok(!html().includes("ov-album-row"), "电台面不铺专辑砖，不跟另外三面抢地方");
  assert.ok(!html().includes('data-act="ov-resume"') && !html().includes('data-act="ov-history-open"'), "继续上次与单曲历史属于刚听过那一面");
  h.run('OV.recentTab = "recent"; HIST.open = true; paintOvRecent()');
  assert.ok(html().includes('data-act="ov-hist-back"'), "单曲历史展开时这张卡整块让给列表");
  h.run('ACT["ov-recent-tab"]({ tab: "radio" })');
  assert.equal(h.run("HIST.open"), false, "点页签先退出下钻，否则高亮换了内容还是历史列表");
  assert.ok(h.el("ov-radio"), "退回来之后电台面板当场在场");
});

test("主页电台面只管排曲，开关、读数砖与打开队列都不在这面上", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${key}|track"); paintOvRecent()`);
  assert.ok(!h.el("ov-radio-toggle"), "一批都没排过，这面不给一键开台");
  assert.ok(!h.el("ov-radio-stats"), "读数砖已撤，跑道那数归队列自己说");
  assert.ok(h.el("ov-recent").innerHTML.includes('data-act="ov-radio-draft"'), "开局只递一枚「先排一批」");
  assert.ok(h.el("ov-recent").innerHTML.includes(h.run("appT('ovRadioAppend')")), "跑道还在时先说清电台排在哪儿");
  h.queues[key] = {
    tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }, { track_id: "radio-1" }],
    position: 1,
    radio: { active: true, queue_len: 4, tail: 2, session: { served: 6, novelty: 5, scope: { artist: "歌手" } } }
  };
  await h.tick();
  // 假 DOM 不把子节点写入回灌父串：壳的 markup 就是这面重描后的样子。
  const panel = () => h.el("ov-radio").innerHTML || h.el("ov-recent").innerHTML;
  assert.ok(!panel().includes("ov-radio-stats") && !panel().includes("ov-radio-toggle") && !panel().includes('data-act="ov-radio-queue"'),
    "台开着也不给这三样——停台与看队列都在队列操作条");
  assert.equal(h.el("ov-radio-note").dataset.shown, "0", "开着又没见底时无话可播，这一行不占位");
});

// 主页这面把开台拆成两步：先排一批给你看，看清了才确认。用例钉的是这三步各自的边界——预览一字
// 不动队列、换一批换的是整批人、确认才开台并当场再排下一批，以及写失败时那批候选不能被默默吞掉。
test("主页先排一批只出清单不动队列，确认后才开台续排", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }], position: 0 };
  h.plays[key] = h.play({ track_id: "song-a" });
  await h.tick();
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${key}|track"); paintOvRecent()`);
  const before = h.run(`JSON.stringify(S.nodeQueue["${key}"].tracks.map(t => t.track_id))`);
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-draft']({ id: '${key}' }, null)`);
  const draft = h.calls.find(c => c.route === "/nodes/a/radio/draft");
  assert.ok(draft && draft.method === "POST", "先排一批写的是 radio/draft");
  assert.equal(h.count("/nodes/a/radio/start"), 0, "主页这面没有一键开台，预览更不该开台");
  assert.deepEqual(draft.body, { device_key: key, track_id: "song-a", narrow: "library", novelty: 5, unit: "track", batch: 5 }, "锚点用正在放的那首，偏好、粒度与批数随预览一起下去");
  assert.equal(h.run(`S.nodeQueue["${key}"].tracks.map(t => t.track_id)` + ".join(',')"), JSON.parse(before).join(","), "预览一字不动队列");
  // 面板重描是写在 #ov-radio 这块壳上的，父卡的 markup 不会跟着变——断言取得是这面自己的 HTML。
  const draftHtml = () => h.el("ov-radio").innerHTML;
  assert.equal(draftHtml().includes('data-act="ov-radio-reshuffle"'), true, "清单顶上给换一批");
  assert.equal(draftHtml().includes('data-act="ov-radio-commit"'), true, "清单顶上给就播这些");
  assert.ok(!h.el("ov-radio-toggle"), "预览态不给开台键，清单看仔细再推");
  assert.ok(!h.el("ov-radio-stats"), "读数砖已撤，地方留给清单");
  // 假 DOM 不把子节点的写入回灌进父串：首描的行落在壳的 markup 上，改写后的行落在清单节点上。
  const listed = () => h.el("ov-radio-draft").innerHTML || draftHtml();
  const rowCount = () => (listed().match(/ov-radio-drow/g) || []).length;
  assert.equal(rowCount(), 5, "一批五首，跟服务端那批同数");
  assert.ok(listed().includes("候选 1") && listed().includes("歌手"), "行上读得到曲名与藝人");
  assert.ok(listed().includes('class="q-reason"'), "预览就把为什么排这首一起说了");
  assert.equal((listed().match(/data-change="ov-radio-sel"/g) || []).length, 5, "每行一枚勾选框，供部分推送圈人");
  assert.equal((listed().match(/data-act="ov-radio-block"/g) || []).length, 5, "行尾一枚「不再推荐」");
  assert.equal(h.el("ov-radio-push-sel").disabled, true, "没勾就不给推");
  h.run(`CHG['ov-radio-sel']({ checked: true }, { key: 'draft-1' }); CHG['ov-radio-sel']({ checked: true }, { key: 'draft-3' })`);
  assert.equal(h.el("ov-radio-push-sel").disabled, false, "勾上就能推");
  assert.match(h.el("ov-radio-push-sel").innerHTML, /2/, "键上带着选中的数");
  h.run(`CHG['ov-radio-sel']({ checked: false }, { key: 'draft-1' }); CHG['ov-radio-sel']({ checked: false }, { key: 'draft-3' })`);
  assert.equal(h.el("ov-radio-note").textContent, h.run(`appT('ovRadioDraftNote', { count: 5 })`), "那句实况讲清这批还只是预览");
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-reshuffle']({ id: '${key}' }, null)`);
  assert.equal(h.count("/nodes/a/radio/draft"), 1, "换一批走的是同一颗 verb");
  const again = h.run(`S.nodeQueue["${key}"].radio.draft.map(t => t.track_id).join(',')`);
  assert.equal(again, "draft-6,draft-7,draft-8,draft-9,draft-10", "换的是整批新人，服务端把上一批连同队里的排掉了");
  assert.equal(rowCount(), 5, "换一批之后仍是五首");
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-commit']({ id: '${key}' }, null)`);
  const commit = h.calls.find(c => c.route === "/nodes/a/radio/commit");
  assert.ok(commit && commit.method === "POST" && commit.body.device_key === key, "就播这些写 radio/commit");
  assert.equal(h.run(`S.nodeQueue["${key}"].tracks.map(t => t.track_id).join(',')`), "song-a,song-b,song-c," + again, "确认的那批按原顺序落在队尾");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.active`), true, "确认之后电台就开着，尾巴由服务端续排");
  assert.equal(h.count("/nodes/a/radio/draft"), 1, "确认落地当场再排一批，这面不空窗");
  assert.ok(h.el("ov-radio-draft"), "推完清单不清场，顶上换的是下一批");
  assert.ok(listed().includes("候选 1"), "刚确认的那批已进队列，新批从不曾预览的排起");
  assert.ok(!h.el("ov-radio-stats") && !h.el("ov-radio-toggle"), "开台之后这面也不长出读数砖与开关");
  assert.ok(h.actions.some(a => a[1] === "ok"), "确认当场说一句排入了几首");
  assert.equal(h.run("PLY.deviceKey"), key, "推送成功当场掀开队列，不用再回主页点打开");
  // 行级「不再推荐」：拉黑当场从同一张脸补回一首，黑名单对换一批同样生效。
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-block']({ id: '${key}', key: 'draft-3' }, null)`);
  const veto = h.calls.find(c => c.route === "/nodes/a/radio/block");
  assert.ok(veto && veto.method === "POST" && veto.body.device_key === key && veto.body.track_ids.join(",") === "draft-3", "否决写 radio/block，id 就是行上那枚");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.draft.map(t => t.track_id).join(',')`), "draft-1,draft-2,draft-4,draft-5,draft-11", "否决的那行从清单里剔掉，同一张脸补一首新的在尾");
  assert.equal(rowCount(), 5, "否决之后仍是五首");
  assert.ok(!listed().includes("候选 3"), "被否决的曲目不留在这面上");
  await h.run(`ACT['ov-radio-reshuffle']({ id: '${key}' }, null)`);
  assert.ok(!h.json(`S.nodeQueue["${key}"].radio.draft.map(t => t.track_id).join(',').includes("draft-3")`), "换回来的批也不会抬回被否决的曲目");
});

// 开箱即排：页签一落定就代排一批，闸门每台每档只放一次。专辑档换的是整碟卡，勾选一张碟推的是
// 整碟曲目，且只落队尾——电台开关与播放态一个字都不碰。
test("猜你喜欢开箱自动排一批，切专辑档换整碟，勾选只落队尾不开台", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }], position: 0 };
  h.plays[key] = h.play({ track_id: "song-a" });
  await h.tick();
  h.calls.length = 0;
  h.run('setView("overview"); OV.recentTab = "radio"; paintOvRecent()');
  await h.tick();
  assert.equal(h.count("/nodes/a/radio/draft"), 1, "开箱没有草稿就自动代排一批，不空着一面等人按");
  // 假 DOM 不把子节点写入回灌父串，也不把父串落到子节点：清单两头取一层。
  const listed = () => h.el("ov-radio-draft").innerHTML || h.el("ov-radio").innerHTML;
  assert.equal((listed().match(/ov-radio-drow/g) || []).length, 5, "曲目档一批五首");
  await h.tick();
  assert.equal(h.count("/nodes/a/radio/draft"), 1, "同一台同一档只代排一次，写没写都不循环重试");
  // 粒度钮已收进设置的随意听偏好：换档走 radioPrefSet，板上那批旧形态由 radioRedraftPreviews 当场重排。
  h.run("radioPrefSet({ unit: 'album' })");
  await h.run("radioRedraftPreviews()");
  assert.ok(h.calls.some(c => c.route === "/nodes/a/radio/draft" && c.body.unit === "album"), "设置里切专辑档当场按新粒度重排板上草稿");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.draft_unit`), "album");
  assert.equal((listed().match(/ov-radio-alb/g) || []).length, 5, "专辑档一批五张碟");
  assert.equal((listed().match(/data-change="ov-radio-sel"/g) || []).length, 5, "碟卡上也带勾选框");
  assert.ok(listed().includes("碟 1") && listed().includes("歌手1"), "碟名與藝人读得到");
  h.run(`CHG['ov-radio-sel']({ checked: true }, { key: "歌手1\\u0001碟 1" })`);
  assert.equal(h.el("ov-radio-push-sel").disabled, false, "勾上一张就能推");
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-push-sel']({ id: '${key}' }, null)`);
  const batch = h.calls.find(c => c.route === "/nodes/a/queue/batch");
  assert.ok(batch && batch.body.next === false, "推送选中走批量入队且不插播");
  assert.deepEqual(batch.body.track_ids, ["alb-1-1", "alb-1-2", "alb-1-3"], "勾一张碟推的是整碟");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.active`), undefined, "推送选中不开台");
  assert.equal(h.el("ov-radio-push-sel").disabled, true, "推完即清勾");
  assert.equal(h.run(`S.nodeQueue["${key}"].tracks.map(t => t.track_id).join(',')`),
    "song-a,song-b,song-c,alb-1-1,alb-1-2,alb-1-3", "批量入队回执与轮询同形，直接落缓存");
  assert.equal(h.run("PLY.deviceKey"), key, "推送选中成功也当场掀开队列");
  assert.ok(h.calls.some(c => c.route === "/nodes/a/radio/draft"), "推完选中当场换一批，旧清单不留着让人重挑");
  assert.equal((listed().match(/ov-radio-alb/g) || []).length, 5, "专辑档推完仍是五张碟");
  assert.ok(listed().includes("碟 6") && !listed().includes("碟 2"), "整批换新：上一批连同推走的那张都不再露面");
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-commit']({ id: '${key}' }, null)`);
  assert.equal(h.run(`S.nodeQueue["${key}"].tracks.length`), 21, "确认后清单已换下一批：再推的是新五张碟十五首，三首原队加推走的三首都在先");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.session.served`), 15, "新批与刚推走的错得干干净净，整碟开台十五首全算已排入");
  assert.ok(h.el("ov-radio-draft"), "确认后清单让位给下一批，这面不空窗");
  // 专辑档的行级否决是整碟口径：送出去的 id 是那张卡的整副曲目，卡片被剔掉、同档补回一张新的。
  const albName = h.run(`S.nodeQueue["${key}"].radio.draft_albums[0].album`);
  const artistName = h.run(`S.nodeQueue["${key}"].radio.draft_albums[0].artist`);
  const vetoIDs = h.run(`S.nodeQueue["${key}"].radio.draft_albums[0].track_ids.join(',')`);
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-block']({ id: '${key}', key: '${artistName}\\u0001${albName}' }, null)`);
  const albVeto = h.calls.find(c => c.route === "/nodes/a/radio/block");
  assert.ok(albVeto && albVeto.body.track_ids.join(",") === vetoIDs, "碟卡否决走的是整碟的 id 集");
  assert.equal(h.json(`S.nodeQueue["${key}"].radio.draft_albums.length`), 5, "否决之后仍是五张碟");
  assert.ok(h.json(`!S.nodeQueue["${key}"].radio.draft_albums.some(a => a.album === '${albName}')`), "被否决的那张碟从板上下去了");
  assert.ok(h.json(`S.nodeQueue["${key}"].radio.draft_albums.every(a => !a.track_ids.some(id => '${vetoIDs}'.split(',').includes(id)))`), "被否决唱片的曲目不再出现在任何卡里");
});

// 台开着不挡预览：面板继续给可换可推的清单，全部推送落到队尾只加计数，绝不再开第二台。
test("台开着时预览照旧可换，全部推送落队尾不开二台", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = {
    tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }], position: 0,
    radio: { active: true, session: { served: 6, novelty: 5, scope: { artist: "歌手" } }, queue_len: 3, tail: 2 }
  };
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${key}|track"); paintOvRecent()`);
  await h.tick();
  assert.ok(!h.el("ov-radio-toggle") && !h.el("ov-radio-stats"), "台开着这面也不长出开关与读数砖");
  h.calls.length = 0;
  await h.run(`ACT['ov-radio-draft']({ id: '${key}' }, null)`);
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.active`), true, "预览不把开着的台说成关了");
  assert.ok(h.el("ov-radio-draft"), "开着台也先排一批看清单");
  assert.ok(!h.el("ov-radio-stats"), "读数砖不在清单顶上");
  await h.run(`ACT['ov-radio-commit']({ id: '${key}' }, null)`);
  assert.equal(h.json(`S.nodeQueue["${key}"].tracks.map(t => t.track_id).join(',')`),
    "song-a,song-b,song-c,draft-1,draft-2,draft-3,draft-4,draft-5", "确认的一批接在队尾");
  assert.equal(h.run(`S.nodeQueue["${key}"].radio.session.served`), 11, "尾推只加数，会话是原来那台");
  assert.equal(h.count("/nodes/a/radio/start"), 0, "尾推不碰开台 verb");
  assert.ok(h.actions.some(a => a[1] === "ok" && a[0] === h.run("appT('ovRadioPushedToast', { count: 5 })")),
    "弹语说的是排进队尾，不是电台开始");
  assert.equal(h.count("/nodes/a/radio/draft"), 2, "推送落地当场再排一批，这面不空窗");
  assert.ok(h.el("ov-radio-draft"), "清单整批换成新的，开关与读数仍不留");
  assert.equal(h.json(`((((S.nodeQueue["${key}"].radio) || {}).draft) || []).map(t => t.track_id).join(',')`),
    "draft-6,draft-7,draft-8,draft-9,draft-10", "刚入队那五首与新批彻底错开");
  assert.equal(h.run("PLY.deviceKey"), key, "尾推成功也直接进队列核对尾巴");
});

test("预览写失败当场滚回，不许留下一张空清单", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.queues[key] = { tracks: [{ track_id: "song-a" }, { track_id: "song-b" }, { track_id: "song-c" }], position: 0 };
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${key}|track"); paintOvRecent()`);
  h.override = (_, route) => { if (route === "/nodes/a/radio/draft") throw new Error("电台暂时排不出曲子"); };
  await h.run(`ACT['ov-radio-draft']({ id: '${key}' }, null)`);
  h.override = null;
  assert.ok(h.actions.some(a => a[1] === "err" && a[0] === "电台暂时排不出曲子"), "服务端原话当场说出口");
  assert.ok(!h.el("ov-radio-draft"), "没排成就没有清单");
  assert.ok(h.el("ov-recent").innerHTML.includes('data-act="ov-radio-draft"'), "顶上仍是那枚先排一批，可以再按");
  assert.equal(h.run("PB.radioBusy"), null, "写失败也要把电台这把锁还回去");
});

test("队列空着与没有可用输出时，主页面板说的是接下来会发生什么", async t => {
  const h = harness(t); await h.live();
  const key = deviceKey("a");
  h.run(`setView("overview"); OV.recentTab = "radio"; RADIOUI.tried.add("${key}|track"); paintOvRecent()`);
  h.queues[key] = { tracks: [], position: 0 };
  await h.tick();
  assert.equal(h.el("ov-radio-note").textContent, h.run("appT('ovRadioColdStart')"), "空队列时不许诺排在最后那首之后，改说当场起播");
  assert.equal(h.el("ov-radio-note").dataset.shown, "1", "这一句是开之前该知道的，不能等按下去才说");
  h.run("availablePlaybackDevice = () => null");
  await h.tick();
  assert.equal(h.el("ov-radio-toggle"), null, "输出认不出了就整块退成提示，不留一颗按不动的键");
  assert.equal(h.el("ov-radio-stats"), null, "退成提示时读数砖也不在场");
  assert.ok(h.el("ov-radio").innerHTML.includes(h.run("appT('radioNeedDevice')")), "提示说的是先选输出，不是电台坏了");
});

test("随意听偏好存本机一条轴名、档位、粒度与批数，认不得的值当没设过", async t => {
  const h = harness(t); await h.live();
  const key = h.run("RADIO_PREF_KEY");
  assert.deepEqual(h.json("radioPref()"), { scope: "library", novelty: 5, unit: "track", batch: 5 }, "没设过就是整个曲库、中档新曲倾向、按曲目五条一批");
  installFxStorage(h, { [key]: "album|10" });
  assert.deepEqual(h.json("radioPref()"), { scope: "album", novelty: 10, unit: "track", batch: 5 }, "老记录前两档原样读回，粒度落默认");
  installFxStorage(h, { [key]: "album|10", "zephyr-radio-unit": "album" });
  assert.deepEqual(h.json("radioPref()"), { scope: "album", novelty: 10, unit: "album", batch: 5 }, "旧粒度键的值一次性搬进偏好，不用重设");
  installFxStorage(h, { [key]: "genre|0|album|8" });
  assert.deepEqual(h.json("radioPref()"), { scope: "genre", novelty: 0, unit: "album", batch: 8 }, "四段齐全就四档都照存读");
  installFxStorage(h, { [key]: "genre|0|mood|7" });
  assert.deepEqual(h.json("radioPref()"), { scope: "genre", novelty: 0, unit: "track", batch: 5 }, "轴名、粒度与批数都是闭集，认不得的段不算设过");
  installFxStorage(h, { [key]: "mood|7" });
  assert.deepEqual(h.json("radioPref()"), { scope: "library", novelty: 5, unit: "track", batch: 5 }, "整条坏记录退回默认");
  installFxStorage(h, { [key]: "album|" });
  assert.deepEqual(h.json("radioPref()"), { scope: "album", novelty: 5, unit: "track", batch: 5 }, "半截的值只丢那一档，不牵连另一档");
  const written = h.json(`(function () {
    var first = radioPrefSet({ scope: 'genre', novelty: 10 });
    var junk = radioPrefSet({ scope: 'mood', novelty: 3, unit: 'single', batch: 99 });
    return { first: first, junk: junk, stored: localStorage.getItem(RADIO_PREF_KEY) };
  })()`);
  assert.deepEqual(written.first, { pref: { scope: "genre", novelty: 10, unit: "track", batch: 5 }, saved: true });
  assert.equal(written.stored, "genre|10|track|5", "写成一条 axis|novelty|unit|batch");
  assert.deepEqual(written.junk, { pref: { scope: "genre", novelty: 10, unit: "track", batch: 5 }, saved: true }, "认不得的补丁不覆盖已存的那档");
});

test("存不下的偏好留在页内备份，本页再开电台仍按新轴", async t => {
  const h = harness(t); await h.live();
  installFxStorage(h, {}, { set: true });
  assert.deepEqual(h.json("radioPrefSet({ scope: 'artist' })"), { pref: { scope: "artist", novelty: 5, unit: "track", batch: 5 }, saved: false }, "写失败要说实话：没存下");
  assert.deepEqual(h.json("radioPref()"), { scope: "artist", novelty: 5, unit: "track", batch: 5 }, "但页内留了备份，这一趟照样算数");
  const key = deviceKey("a");
  h.calls.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  assert.equal(h.calls.find(c => c.route === "/nodes/a/radio/start").body.narrow, "artist", "开启用的是页内那份值，不是退回默认档");
  const g = harness(t); await g.live();
  assert.deepEqual(g.json("radioPref()"), { scope: "library", novelty: 5, unit: "track", batch: 5 }, "另开一页读不到就是没设过，不拿别人的值糊上去");
});

test("开启随意听把本机存的轴与新曲倾向一起下发", async t => {
  const h = harness(t); await h.live();
  installFxStorage(h, { [h.run("RADIO_PREF_KEY")]: "genre|0" });
  const key = deviceKey("a");
  h.calls.length = 0;
  await h.run(`ACT['ply-radio-toggle']({ id: '${key}' }, null)`);
  const call = h.calls.find(c => c.route === "/nodes/a/radio/start");
  assert.equal(call.body.narrow, "genre", "第一批就按存的轴选，不是先宽着排几首再改口");
  assert.equal(call.body.novelty, 0, "新曲倾向同批下去");
  assert.ok(!("genre" in call.body) && !("artist" in call.body), "客户端不猜取值，只交轴名");
});

test("设备不在清单上时照会话自带的节点重调，不把新偏好悄悄留给下一次开启", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const a = deviceKey("a");
  const q = { tracks: [{ track_id: "song-a" }], position: 0,
    radio: { active: true, session: { served: 2, novelty: 5, scope: {}, node_id: "b",
      anchor: { album: "专辑", genres: "Electronic", source_id: "srv-a" } } } };
  h.queues[a] = q;
  // 终端休眠、或设备清单还没刷完：这台在 PB.devices 上认不出来，可会话仍在服务端跑着。
  h.run(`(function () {
    S.nodeQueue[${JSON.stringify(a)}] = ${JSON.stringify(q)};
    PB.devices = [];
  })()`);
  h.calls.length = 0;
  const touched = await h.run("radioRetuneActive({ scope: 'album', novelty: 5 })");
  assert.equal(touched, 1, "认不出设备也要重调——会话挂在服务端，node_id 就写在会话里");
  const call = h.calls.find(c => c.route.endsWith("/radio/settings"));
  assert.equal(call.route.split("?")[0], "/nodes/b/radio/settings", "走会话自带的那个节点，不是清单里凑来的");
  assert.deepEqual(call.body, { device_key: a, narrow: "album", novelty: 5 }, "照旧只交轴名与档位");
  assert.deepEqual(h.json(`S.nodeQueue[${JSON.stringify(a)}].radio.session.scope`), { source_id: "", artist: "", album: "专辑", genre: "" }, "服务端答的是哪一档就摆哪一档");
});

test("改偏好当场重调每台在听的设备，服务端退到哪一档界面就显示哪一档", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const a = deviceKey("a"), b = deviceKey("b");
  const seed = (served, anchor) => ({ tracks: [{ track_id: "song-a" }], position: 0, radio: { active: true, session: { served, novelty: 5, scope: {}, anchor } } });
  const qa = seed(6, { album: "专辑", genres: "Electronic;Ambient", source_id: "srv-a" });
  const qb = seed(3, { album: "专辑", source_id: "srv-b" });
  h.queues[a] = qa; h.queues[b] = qb;
  h.run(`(function () {
    // 轮询只回填焦点那台；另一台的电台态按实况推送的形状直接入表。
    S.nodeQueue[${JSON.stringify(b)}] = ${JSON.stringify(qb)};
    S.nodeQueue["c::hw:1"] = { tracks: [{ track_id: "song-c" }], position: 0 };
  })()`);
  await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  const touched = await h.run("radioRetuneActive({ scope: 'genre', novelty: 10 })");
  assert.equal(touched, 2, "只有真在跑的会话要重调，没电台的那台不挨写");
  const writes = h.calls.filter(c => c.route.endsWith("/radio/settings"));
  assert.deepEqual(writes.map(c => c.route.split("?")[0]), ["/nodes/a/radio/settings", "/nodes/b/radio/settings"], "一台一台排队改，不并发抢写");
  assert.deepEqual(writes.map(c => c.body), [
    { device_key: a, narrow: "genre", novelty: 10 },
    { device_key: b, narrow: "genre", novelty: 10 }
  ], "只交轴名与档位，取值由服务端对着各台自己的种子曲读");
  assert.deepEqual(h.json(`S.nodeQueue[${JSON.stringify(a)}].radio.session.scope`), { source_id: "", artist: "", album: "", genre: "Electronic" }, "有流派就落在流派上");
  assert.deepEqual(h.json(`S.nodeQueue[${JSON.stringify(b)}].radio.session.scope`), { source_id: "srv-b", artist: "", album: "", genre: "" }, "种子曲没流派就退到音乐源，界面照实显示服务端退的那档");
  assert.equal(h.calls.filter(c => c.route.endsWith("/radio/stop")).length, 0, "重调不关会话，已排计数与理由都得留着");
  assert.equal(h.count("/nodes/a/radio/start"), 0, "也不是关掉再开一遍");
  assert.deepEqual(h.json(`[S.nodeQueue[${JSON.stringify(a)}].radio.session.served, S.nodeQueue[${JSON.stringify(b)}].radio.session.served]`), [6, 3], "已排计数不因改偏好清零");
  assert.equal(h.run("PB.radioBusy"), null, "改完了把键放回可点");
});

test("重调在途只压这一台，失败当场滚回并把服务端原话说清", async t => {
  const h = harness(t); await h.live(); await h.run("openPlayer('a::hw:1')");
  const a = deviceKey("a"), b = deviceKey("b");
  const qa = { tracks: [{ track_id: "song-a" }], position: 0, radio: { active: true, session: { served: 4, novelty: 5, scope: {}, anchor: { album: "专辑", genres: "Electronic", source_id: "srv-a" } } } };
  const qb = JSON.parse(JSON.stringify(qa));
  qb.radio.session.anchor.source_id = "srv-b";
  h.queues[a] = qa;
  h.run(`S.nodeQueue[${JSON.stringify(b)}] = ${JSON.stringify(qb)}`);
  await h.tick();
  h.calls.length = 0; h.actions.length = 0;
  const pending = deferred();
  h.override = (method, route) => route === "/nodes/a/radio/settings" ? pending.promise : undefined;
  const run = h.run("radioRetuneActive({ scope: 'album', novelty: 0 })");
  await flush();
  assert.equal(h.count("/nodes/b/radio/settings"), 0, "第一台没回话前不动第二台");
  assert.equal(h.run("PB.radioBusy"), a, "在途那台把键压住，免得连点排出一串写");
  assert.deepEqual(h.json(`S.nodeQueue[${JSON.stringify(a)}].radio.session.scope`), {}, "范围服务端还没答，界面不猜");
  assert.equal(h.json(`S.nodeQueue[${JSON.stringify(a)}].radio.session.novelty`), 0, "新曲倾向是回显量，乐观落位");
  assert.equal(h.json(`S.nodeQueue[${JSON.stringify(b)}].radio.session.novelty`), 5, "另一台还排着队，此刻一动不动");
  pending.resolve({ radio: { served: 4, novelty: 0, scope: { source_id: "", artist: "", album: "专辑", genre: "" }, anchor: qa.radio.session.anchor } });
  h.override = (method, route) => {
    if (route !== "/nodes/b/radio/settings") return undefined;
    throw new Error("没有正在运行的电台会话");
  };
  const touched = await run;
  h.override = null;
  assert.equal(touched, 2, "两台都试过了");
  assert.equal(h.json(`S.nodeQueue[${JSON.stringify(a)}].radio.session.scope.album`), "专辑", "改成的那台不受牵连");
  assert.equal(h.json(`S.nodeQueue[${JSON.stringify(b)}].radio.session.novelty`), 5, "被拒的那台把旋钮滚回原位");
  assert.deepEqual(h.json(`S.nodeQueue[${JSON.stringify(b)}].radio.session.scope`), {}, "滚回是不猜：范围回到服务端上一次答的那份");
  assert.deepEqual(h.actions.at(-1), ["没有正在运行的电台会话", "err"], "服务端那句中文原文就是提示");
  assert.equal(h.count("/nodes/b/radio/settings"), 1, "失败也不重试刷屏");
});

test("pause settles from the POST echo under the overlay and re-reads fresh after the stale poll", async t => {
  const h = harness(t); await h.live();
  const playRoute = deviceRoute("a", "play");
  const pause = deferred(), firstPlay = deferred();
  let playReads = 0;
  h.override = (method, route) => {
    if (method === "POST" && route === deviceRoute("a", "pause")) return pause.promise;
    if (method === "GET" && route === playRoute) { playReads++; return playReads === 1 ? firstPlay.promise : h.play({ playing: false, state: "paused" }); }
    return undefined;
  };
  const stale = h.run("refreshPlayerBar()"); await flush();
  assert.equal(playReads, 1, "the pre-write poll read is on the wire");
  const work = h.run("playPause(PB.deviceKey)"); await flush();
  assert.equal(h.run("transitOp(PB.deviceKey)"), "pause");
  h.plays[deviceKey("a")] = h.play({ playing: false, state: "paused" });
  pause.resolve({ ok: true, state: "paused" }); await flush();
  assert.equal(h.run("S.play[PB.deviceKey].state"), "paused", "the POST echo lands in place before the readback");
  assert.equal(playReads, 1, "the fresh read waits for the on-the-wire one");
  firstPlay.resolve(h.play()); await stale;
  assert.equal(playReads, 2, "a new read opens once the stale one lands");
  await work;
  assert.equal(h.run("transitOp(PB.deviceKey)"), "");
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "继续播放");
});

test("a POST echo without a state answer falls back to the expected state", async t => {
  const h = harness(t); await h.live();
  const playRoute = deviceRoute("a", "play");
  const gate = deferred();
  let reads = 0;
  h.override = (method, route) => {
    if (method === "POST") return Promise.resolve({ ok: true });
    if (method === "GET" && route === playRoute && ++reads === 1) return gate.promise;
    return undefined;
  };
  const work = h.run("playPause(PB.deviceKey)");
  await flush(); await flush();
  assert.equal(h.run("S.play[PB.deviceKey].state"), "paused", "the expected-state fallback lands before the readback");
  assert.equal(h.el("pb-pause").getAttribute("aria-label"), "继续播放");
  gate.resolve(h.play({ playing: false, state: "paused" }));
  await work;
});

test("a live trunk relaxes the status beat and a playback hint earns its own read", async t => {
  const h = harness(t); await h.live();
  const playRoute = deviceRoute("a", "play");
  const source = h.sources.at(-1);
  assert.ok(source, "the trunk dialed through Realtime");
  const beat = () => h.intervals.get(h.run("polls.get('playback').timer")).ms;
  const reads = () => h.count(playRoute);
  const settle = async () => { for (let i = 0; i < 4; i++) await flush(); };
  assert.equal(beat(), 1000, "a dialing trunk keeps the 1s status beat");
  const base = reads();
  source.emit("playback", { data: "{}" });
  await settle();
  assert.ok(reads() > base, "the hint re-reads instead of waiting out the beat");
  assert.equal(beat(), 1000, "connecting is not live: the fallback beat stays armed");
  source.open();
  assert.equal(beat(), 4000, "the live trunk relaxes the beat to the 4s safety net");
  const mid = reads();
  source.emit("playback", { data: "{}" });
  await settle();
  assert.ok(reads() > mid, "hints keep landing on the slow beat");
  source.emit("error");
  assert.equal(beat(), 1000, "a broken link restores the fast beat for the fallback poll");
});

test("a hint that lands mid-read is caught by the runner, not swallowed", async t => {
  const h = harness(t); await h.live();
  const playRoute = deviceRoute("a", "play");
  const gate = deferred();
  let reads = 0;
  h.override = (method, route) => {
    if (method === "GET" && route === playRoute && ++reads === 1) return gate.promise;
    return undefined;
  };
  const source = h.sources.at(-1);
  const settle = async () => { for (let i = 0; i < 6; i++) await flush(); };
  source.emit("playback", {});
  await settle();
  assert.equal(reads, 1, "the first hint opened a read that is now on the wire");
  source.emit("playback", {});
  await settle();
  assert.equal(reads, 1, "the second hint queues behind the flight, it does not fork a reader");
  gate.resolve(h.play());
  await settle();
  assert.equal(reads, 2, "the queued hint earns exactly one follow-up read once the wire lands");
  await h.run("PB.hintRun || Promise.resolve()");
  assert.equal(reads, 2, "the runner goes quiet when no hint follows");
});
