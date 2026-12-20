"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "..", "androidcore", "assets", "console.js"), "utf8");

function section(start, end) {
  const from = source.indexOf(start);
  const to = source.indexOf(end, from);
  assert.notEqual(from, -1, start);
  assert.notEqual(to, -1, end);
  return source.slice(from, to);
}

const functions = [
  section("function currentQueueTrack", "function renderArtwork"),
  section("async function api", "function toast"),
  section("async function loadState", "async function loadQueue"),
  section("async function loadQueue", "async function control"),
].join("\n");

function harness(fetch) {
  const timers = new Map();
  const renders = [];
  let timerID = 0;
  const model = {
    identity: {}, playback: {}, queue: null, queueError: "", stateError: "",
    stateBusy: false, queueBusy: false, lyricsTrackID: "", lyrics: null,
    lyricsSignature: "", lyricsError: "", lyricIndex: -1,
    paneManual: false, paneAutoPending: true,
  };
  const context = {
    AbortController,
    document: { hidden: true },
    model,
    fetch,
    setTimeout(fn) { const id = ++timerID; timers.set(id, fn); return id; },
    clearTimeout(id) { timers.delete(id); },
    renderPlayback() { renders.push("playback"); },
    renderQueue() { renders.push("queue"); },
    renderConnection() { renders.push("connection"); },
    renderLyrics() { renders.push("lyrics"); },
    autoSelectPane() { renders.push("pane"); },
    loadLyrics() { renders.push("loadLyrics"); },
  };
  vm.createContext(context);
  vm.runInContext(functions, context);
  return { context, model, timers, renders };
}

const state = {
  identity: { alias: "DMP-A6", server_reachable: true },
  playback: { connected: true, state: "playing", track_id: "", title: "Track" },
  metrics: {},
};

test("state polling updates while the WebView document is hidden", async () => {
  let requests = 0;
  const h = harness(async (url) => {
    requests++;
    assert.equal(url, "/api/state");
    return { ok: true, json: async () => state };
  });
  h.model.stateError = "previous failure";
  await h.context.loadState();
  assert.equal(requests, 1);
  assert.equal(h.model.stateError, "");
  assert.equal(h.model.identity.alias, "DMP-A6");
  assert.equal(h.model.playback.connected, true);
  assert.equal(h.model.stateBusy, false);
  assert.deepEqual(h.renders, ["playback", "queue"]);
});

test("queue polling updates while the WebView document is hidden", async () => {
  let requests = 0;
  const h = harness(async (url) => {
    requests++;
    assert.equal(url, "/api/queue");
    return { ok: true, json: async () => ({ tracks: [{ track_id: "track-a" }], position: 0 }) };
  });
  await h.context.loadQueue();
  assert.equal(requests, 1);
  assert.equal(h.model.queue.tracks.length, 1);
  assert.equal(h.model.queueBusy, false);
  assert.deepEqual(h.renders, ["playback", "queue"]);
});

test("a hung state request times out and releases the polling guard", async () => {
  const h = harness((url, options) => new Promise((resolve, reject) => {
    assert.equal(url, "/api/state");
    options.signal.addEventListener("abort", () => {
      const error = new Error("aborted");
      error.name = "AbortError";
      reject(error);
    });
  }));
  const pending = h.context.loadState();
  assert.equal(h.model.stateBusy, true);
  assert.equal(h.timers.size, 1);
  for (const timeout of h.timers.values()) timeout();
  await pending;
  assert.equal(h.model.stateError, "本地接口请求超时");
  assert.equal(h.model.stateBusy, false);
  assert.deepEqual(h.renders, ["connection"]);
});

test("connected playback falls back to matching queue metadata", () => {
  const context = {
    model: {
      playback: { connected: true, track_id: "track-a" },
      queue: {
        tracks: [{
          track_id: "track-a", title: "Queue Title", artist: "Queue Artist",
          album: "Queue Album", duration_ms: 180000, codec: "flac",
          rate: 96000, channels: 2, bits: 24, bit_rate: 2304000
        }],
        position: 0
      }
    }
  };
  vm.createContext(context);
  vm.runInContext(section("function currentQueueTrack", "function renderArtwork"), context);
  assert.equal(JSON.stringify(context.currentTrackInfo()), JSON.stringify({
    id: "track-a", title: "Queue Title", artist: "Queue Artist",
    album: "Queue Album", duration: 180000, codec: "flac",
    rate: 96000, channels: 2, bits: 24, bit_rate: 2304000
  }));
});

test("queue metadata cannot override a different active track", () => {
  const context = {
    model: {
      playback: { connected: true, track_id: "track-b" },
      queue: { tracks: [{ track_id: "track-a", title: "Old Queue" }], position: 0 }
    }
  };
  vm.createContext(context);
  vm.runInContext(section("function currentQueueTrack", "function renderArtwork"), context);
  assert.equal(JSON.stringify(context.currentTrackInfo()), JSON.stringify({
    id: "track-b", title: "", artist: "", album: "", duration: 0, codec: "",
    rate: 0, channels: 0, bits: 0, bit_rate: 0
  }));
});

test("active source metadata overrides queue and actual output rate", () => {
  const context = {
    model: {
      playback: {
        connected: true, track_id: "track-a", rate: 768000, channels: 2,
        source_rate: 192000, source_bits: 24, bit_rate: 6144000
      },
      queue: { tracks: [{ track_id: "track-a", rate: 44100, bits: 16, bit_rate: 1411200 }], position: 0 }
    }
  };
  vm.createContext(context);
  vm.runInContext(section("function currentQueueTrack", "function renderArtwork"), context);
  const current = context.currentTrackInfo();
  assert.equal(current.rate, 192000);
  assert.equal(current.bits, 24);
  assert.equal(current.bit_rate, 6144000);
});

test("missing source rate uses queue metadata instead of output rate", () => {
  const context = {
    model: {
      playback: { connected: true, track_id: "track-a", rate: 768000 },
      queue: { tracks: [{ track_id: "track-a", rate: 96000, channels: 2, bits: 24, bit_rate: 2304000 }], position: 0 }
    }
  };
  vm.createContext(context);
  vm.runInContext(section("function currentQueueTrack", "function renderArtwork"), context);
  const current = context.currentTrackInfo();
  assert.equal(current.rate, 96000);
  assert.equal(current.channels, 2);
  assert.equal(current.bits, 24);
  assert.equal(current.bit_rate, 2304000);
});

test("audio formatting separates source and output specifications", () => {
  const context = {};
  vm.createContext(context);
  vm.runInContext(section("function formatAudioRate", "function renderArtwork"), context);
  assert.equal(context.dsdRateLabel(2822400), "DSD64");
  assert.equal(context.dsdRateLabel(5644800), "DSD128");
  assert.equal(context.formatSourceSpec({ codec: "FLAC", rate: 96000, bits: 24, bit_rate: 2304000 }),
    "FLAC  ·  96.0 kHz  ·  24 bit  ·  2304 kbps");
  assert.equal(context.formatSourceSpec({ codec: "dsd", rate: 2822400, bits: 1, bit_rate: 5644800 }),
    "DSD  ·  DSD64  ·  5645 kbps");
  assert.equal(context.formatOutputSpec({ rate: 768000, channels: 2, dop: true }),
    "实际输出  ·  768.0 kHz  ·  2 ch  ·  DoP");
});

function renderPlaybackHarness(playback) {
  const nodes = new Map();
  const badges = [];
  const context = {
    model: { playback, queue: null, identity: {}, controlBusy: false, volumeBusy: false, seeking: false },
    $(id) {
      if (!nodes.has(id)) nodes.set(id, {
        textContent: "", disabled: false, max: "", value: "", title: "", className: "",
        classList: { add() {} }, setAttribute() {}, replaceChildren() {}
      });
      return nodes.get(id);
    },
    syncLyricClock() {}, updateLyricHighlight() {}, scheduleLyrics() {}, renderConnection() {},
    playbackLabel(state) { return state; }, formatTime() { return ""; }, renderArtwork() {},
    addBadge(_node, label) { badges.push(label); }
  };
  vm.createContext(context);
  vm.runInContext(
    section("function currentQueueTrack", "function renderArtwork") + "\n" +
      section("function renderPlayback", "function makeQueueThumb"),
    context
  );
  context.renderPlayback();
  return { nodes, badges };
}

test("playback renders DSD64 source and DoP output without an SRC badge", () => {
  const { nodes, badges } = renderPlaybackHarness({
    connected: true, state: "playing", track_id: "t", title: "DSD", codec: "dsd",
    source_rate: 2822400, source_bits: 1, bit_rate: 5644800,
    rate: 176400, channels: 2, dop: true, dsd_rate: 2822400, bit_perfect: true
  });
  assert.equal(nodes.get("format").textContent,
    "DSD  ·  DSD64  ·  5645 kbps\n实际输出  ·  176.4 kHz  ·  2 ch  ·  DoP");
  assert.ok(badges.includes("DoP · DSD64"));
  assert.ok(!badges.includes("SRC"));
});

test("playback marks agent-side resampling as SRC", () => {
  const { badges } = renderPlaybackHarness({
    connected: true, state: "playing", track_id: "t", title: "FLAC", codec: "flac",
    source_rate: 44100, source_bits: 16, bit_rate: 1411200,
    rate: 768000, channels: 2, dop: false, bit_perfect: false
  });
  assert.ok(badges.includes("SRC"));
});

// --- P2-4: the now-playing panel's recent-history strip ---

function fakeNode() {
  return {
    children: [], textContent: "", hidden: false, className: "",
    classList: { toggle() {}, add() {}, remove() {} },
    appendChild(node) { this.children.push(node); return node; },
    append(...nodes) { nodes.forEach((node) => this.appendChild(node)); },
    replaceChildren() { this.children = []; },
    querySelectorAll() { return this.children.flatMap((node) => [node, ...node.querySelectorAll()]); },
  };
}

function historyHarness(fetch) {
  const nodes = new Map();
  const context = {
    model: { history: null, historyError: "", historyBusy: false, historySignature: "" },
    fetch,
    AbortController,
    JSON, Math, Date,
    setTimeout: () => 1,
    clearTimeout() {},
    document: { hidden: true, createElement: () => fakeNode() },
    $(id) {
      if (!nodes.has(id)) nodes.set(id, fakeNode());
      return nodes.get(id);
    },
  };
  vm.createContext(context);
  vm.runInContext(
    section("const CONSOLE_LANG", "function formatTime") + "\n" +
      section("function historyTimeLabel", '$("play-pause").addEventListener') + "\n" +
      section("async function api", "function toast"),
    context
  );
  return { context, nodes };
}

test("android history vocabulary covers zh-CN, zh-TW and en identically", () => {
  const zh = historyHarness(async () => ({ ok: true, json: async () => [] }));
  const keys = (lang) => vm.runInContext(
    `JSON.stringify(Object.keys(STRINGS[${JSON.stringify(lang)}]))`, zh.context);
  assert.equal(keys("zh-TW"), keys("zh-CN"));
  assert.equal(keys("en"), keys("zh-CN"));
  const marks = (lang) => vm.runInContext(
    `JSON.stringify(Object.values(STRINGS[${JSON.stringify(lang)}]).map((s) => String(s).match(/\\{[a-zA-Z]+\\}/g) || []))`,
    zh.context);
  assert.equal(marks("zh-TW"), marks("zh-CN"));
  assert.equal(marks("en"), marks("zh-CN"));
  const wanted = ["historyLabel", "historyHint", "historyEmpty", "historyFailed", "historyJustNow", "historyMinAgo", "historyHourAgo", "historyDayAgo"];
  for (const key of wanted) assert.ok(keys("zh-CN").includes(key), key + " missing");
});

test("android history renders rows, empty state and failure state without swallowing", async () => {
  const now = Math.floor(Date.now() / 1000);
  const h = historyHarness(async (url) => {
    assert.equal(url, "/api/history");
    return { ok: true, json: async () => [
      { id: 3, track_id: "t3", title: "月光", artist: "Beethoven", started_at: now - 30 },
      { id: 2, track_id: "t2", title: "G弦", artist: "Bach", started_at: now - 7200 },
    ] };
  });
  await h.context.loadHistory();
  assert.equal(h.context.model.historyError, "");
  assert.equal(h.context.model.historyBusy, false);
  assert.equal(h.nodes.get("history-title").textContent, "最近播放");
  assert.equal(h.nodes.get("history-list").children.length, 2);
  assert.equal(h.nodes.get("history-list").children[0].querySelectorAll()[1].textContent, "刚刚");
  assert.equal(h.nodes.get("history-list").children[1].querySelectorAll()[1].textContent, "2 小时前");
  assert.equal(h.nodes.get("history-state").hidden, true);
  assert.equal(h.context.historyTimeLabel(now - 30), "刚刚");
  assert.equal(h.context.historyTimeLabel(now - 86400 * 3), "3 天前");

  // A failed read is its own visible line, never a disguised empty list.
  const failed = historyHarness(async () => { throw new Error("服务端不可达"); });
  await failed.context.loadHistory();
  assert.equal(failed.context.model.historyError, "服务端不可达");
  assert.match(failed.nodes.get("history-state").textContent, /获取播放历史失败：服务端不可达/);
  assert.equal(failed.nodes.get("history-state").hidden, false);

  // A successful empty read says "no history", not "failed".
  const empty = historyHarness(async () => ({ ok: true, json: async () => [] }));
  await empty.context.loadHistory();
  assert.match(empty.nodes.get("history-state").textContent, /暂无播放历史/);
});

function queueHarness(queue) {
  const nodes = new Map();
  const footer = { textContent: "" };
  const makeNode = () => ({
    children: [], textContent: "", hidden: false, disabled: false, className: "",
    appendChild(node) { this.children.push(node); return node; },
    append(...list) { list.forEach((node) => this.appendChild(node)); },
    replaceChildren() { this.children = []; },
    setAttribute(name, value) { this[name] = value; },
    addEventListener() {},
    querySelectorAll() { return this.children.flatMap((node) => [node, ...node.querySelectorAll()]); },
  });
  const context = {
    model: { identity: {}, playback: { connected: true }, controlBusy: false, queue, queueError: "", queueSignature: "", lastPosition: 0 },
    document: {
      hidden: true,
      createElement: makeNode,
      createElementNS: makeNode,
      querySelector: () => footer,
    },
    $: (id) => nodes.get(id) || nodes.set(id, makeNode()).get(id),
    coverURL: () => "",
    formatTime: (ms) => String(ms),
  };
  vm.createContext(context);
  vm.runInContext(
    section("function queueModeLabel", "async function api") + "\n" +
      section("function makeQueueThumb", "async function loadState"),
    context
  );
  return { context, nodes, footer };
}

test("android queue rows carry a shuffle marker in shuffle mode", () => {
  const h = queueHarness({
    mode: "shuffle", position: 0,
    tracks: [
      { track_id: "a", title: "A", artist: "Artist", album: "Album", duration_ms: 1000 },
      { track_id: "b", title: "B", artist: "Artist B", duration_ms: 2000 },
    ],
  });
  h.context.renderQueue();
  const rows = h.nodes.get("queue-list").children;
  assert.equal(rows.length, 2);
  assert.match(rows[0].className, /shuffled/);
  assert.match(rows[1].className, /shuffled/);
  assert.match(rows[0].children[2].children[1].textContent, /随机播放中/);
  assert.match(h.footer.textContent, /随机播放/);

  h.context.model.queue = {
    mode: "sequence", position: 0,
    tracks: [{ track_id: "a", title: "A", artist: "Artist", album: "Album", duration_ms: 1000 }],
  };
  h.context.model.queueSignature = "";
  h.context.renderQueue();
  const sequential = h.nodes.get("queue-list").children[0];
  assert.doesNotMatch(sequential.className, /shuffled/);
  assert.equal(sequential.children[2].children[1].textContent, "Artist · Album");
  assert.match(h.footer.textContent, /顺序播放/);
});
