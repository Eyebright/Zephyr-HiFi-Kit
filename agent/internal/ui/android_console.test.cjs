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
