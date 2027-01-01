"use strict";

// 阶段 B gate for core/realtime (方案 §4.1): the single SSE trunk module and
// its poll↔event bridge. The module is loaded in a vm sandbox with fake
// timers, a fake EventSource and a fake document, exactly mirroring the
// browser surface it uses. Tests pin: one socket per start, scoped topic
// dispatch with no leaks, capped 1→30s backoff with sustained-degraded
// re-announce, visibility close/reopen, and the watch() fallback policy —
// plus the measured request-drop numbers the phase asks for.

const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const path = require("node:path");

const assets = path.join(__dirname, "assets");
const moduleSource = fs.readFileSync(path.join(assets, "realtime.js"), "utf8");

function setup() {
  const h = { sources: [], timeouts: new Map(), intervals: new Map(), now: 0, seq: 0, statuses: [] };
  class FakeEventSource {
    constructor(url, opts) {
      this.url = url; this.opts = opts; this.readyState = 0;
      this.listeners = new Map();
      FakeEventSource.instances.push(this);
      h.sources.push(this);
    }
    addEventListener(name, fn) {
      if (!this.listeners.has(name)) this.listeners.set(name, []);
      this.listeners.get(name).push(fn);
    }
    emit(name, event = {}) { for (const fn of this.listeners.get(name) || []) fn(event); }
    open() { this.readyState = 1; this.emit("open"); }
    close() { this.readyState = 2; }
  }
  FakeEventSource.instances = [];
  FakeEventSource.prototype.ERROR = 2;
  const document = {
    hidden: false,
    listeners: new Map(),
    addEventListener(name, fn) {
      if (!this.listeners.has(name)) this.listeners.set(name, []);
      this.listeners.get(name).push(fn);
    },
    dispatch(name) { for (const fn of this.listeners.get(name) || []) fn(); }
  };
  const context = {
    EventSource: FakeEventSource,
    document,
    setInterval: (fn, ms) => { const id = ++h.seq; h.intervals.set(id, { fn, ms, next: h.now + ms }); return id; },
    clearInterval: id => h.intervals.delete(id),
    setTimeout: (fn, ms) => { const id = ++h.seq; h.timeouts.set(id, { fn, at: h.now + ms }); return id; },
    clearTimeout: id => h.timeouts.delete(id)
  };
  context.globalThis = context;
  vm.createContext(context);
  vm.runInContext(moduleSource, context, { filename: "realtime.js" });
  h.R = context.Realtime;
  h.doc = document;
  // Virtual clock: run every timer whose deadline falls inside the window.
  h.advance = ms => {
    const target = h.now + ms;
    for (let guard = 0; guard < 10000; guard++) {
      let due = null, dueId = 0;
      for (const [id, t] of h.timeouts) if (t.at <= target && (!due || t.at < due.at)) { due = t; dueId = id; }
      let dueI = null, dueII = 0;
      for (const [id, it] of h.intervals) if (it.next <= target && (!dueI || it.next < dueI.next)) { dueI = it; dueII = id; }
      if (dueI && (!due || dueI.next < due.at)) {
        h.now = dueI.next; dueI.next += dueI.ms; dueI.fn();
        continue;
      }
      if (!due) break;
      h.now = due.at; h.timeouts.delete(dueId); due.fn();
    }
    h.now = target;
  };
  h.retryDelays = () => [...h.timeouts.values()].map(t => t.at - h.now);
  return h;
}

test("start is idempotent and restart redials exactly one new socket", () => {
  const h = setup();
  h.R.start("/api/v1/devices/events");
  h.R.start("/api/v1/devices/events");
  assert.equal(h.sources.length, 1);
  assert.equal(h.sources[0].url, "/api/v1/devices/events");
  assert.equal(h.sources[0].opts.withCredentials, true);
  h.R.restart();
  assert.equal(h.sources.length, 2);
  assert.equal(h.sources[0].readyState, 2, "restart closes the retired socket");
  assert.equal(h.R.status, "off", "dialing a fresh socket does not fake a live state");
});

test("dispatch is scoped: offScope detaches exactly the view's listeners", () => {
  const h = setup();
  let a = 0, b = 0;
  h.R.on("devices", "view:tasks", () => a++);
  h.R.on("devices", "node:poll", () => b++);
  h.R.start("/x");
  h.sources[0].emit("devices", { lastEventId: "r1" });
  assert.deepEqual([a, b], [1, 1]);
  h.R.offScope("view:");
  h.sources[0].emit("devices", { lastEventId: "r2" });
  assert.deepEqual([a, b], [1, 2], "the unsubscribed scope is silent, the rest keeps flowing");
});

test("a retired socket never feeds the trunk, even after restart", () => {
  const h = setup();
  let a = 0;
  h.R.on("devices", "s", () => a++);
  h.R.start("/x");
  const stale = h.sources[0];
  h.R.restart();
  stale.emit("devices", { lastEventId: "ghost" });
  stale.emit("open");
  stale.emit("error");
  assert.equal(a, 0, "stale source messages are ignored");
  assert.equal(h.sources.length, 2, "the stale error did not schedule a second redial");
  assert.equal(h.timeouts.size, 0);
});

test("backoff climbs 1→2→4→8→16→30s, caps, and only announces degraded from the third miss on", () => {
  const h = setup();
  h.R.onStatus(s => h.statuses.push(s));
  h.R.start("/x");
  const s1 = h.sources[0];
  s1.open();
  assert.deepEqual(h.statuses, ["live"]);
  const delays = [];
  for (let i = 0; i < 6; i++) {
    const src = h.sources[h.sources.length - 1];
    src.emit("error");
    assert.equal(h.timeouts.size, 1, "each failed socket schedules exactly one redial");
    delays.push(...h.retryDelays());
    h.advance(Math.max(...h.retryDelays()));
  }
  assert.deepEqual(delays, [1000, 2000, 4000, 8000, 16000, 30000]);
  // Only transitions announce; "connecting" is announced once, then every
  // sustained failed attempt re-announces "degraded" for miss-counting.
  assert.deepEqual(h.statuses, ["live", "connecting", "degraded", "degraded", "degraded", "degraded"]);
});

test("visibility hides the stream and reveals it again", () => {
  const h = setup();
  h.R.start("/x");
  h.sources[0].open();
  assert.equal(h.R.status, "live");
  h.doc.hidden = true;
  h.doc.dispatch("visibilitychange");
  assert.equal(h.sources[0].readyState, 2, "hidden closes the socket");
  assert.equal(h.R.status, "off");
  h.doc.hidden = false;
  h.doc.dispatch("visibilitychange");
  assert.equal(h.sources.length, 2, "visible redials");
  h.sources[1].open();
  assert.equal(h.R.status, "live");
});

test("watch goes event-quiet while live, stays quiet through brief redials, and falls back when degraded", () => {
  const h = setup();
  let ticks = 0, events = 0;
  const w = h.R.watch("node:poll", () => { ticks++; }, 4000, "devices");
  assert.equal(h.intervals.size, 1, "armed while the trunk is not live yet");
  h.R.start("/x");
  h.sources[0].open();
  assert.equal(h.intervals.size, 0, "live silences the interval");
  // Sustained outage crossing the threshold restores the old cadence…
  h.sources[0].emit("error");
  assert.equal(h.intervals.size, 0, "the brief connecting window does not re-arm polling");
  h.advance(1000); h.sources[1].emit("error");
  h.advance(2000); h.sources[2].emit("error"); // third miss → degraded
  assert.equal(h.intervals.size, 1, "degraded falls back to polling");
  ticks = 0;
  h.advance(20000);
  assert.equal(ticks, 5, "fallback keeps the 4s cadence (20s window = 5 ticks)");
  // Recovery: live again, events drive instead.
  h.sources[h.sources.length - 1].open();
  assert.equal(h.intervals.size, 0);
  events = 0; ticks = 0;
  h.R.on("devices", "extra", () => events++);
  const src = h.sources[h.sources.length - 1];
  for (let i = 0; i < 3; i++) src.emit("devices", { lastEventId: "r" + i });
  assert.equal(events, 3);
  h.advance(30000);
  // The watched fn is event-driven while live: 3 ticks (one per devices
  // event) and zero idle interval fires across the 30s window.
  assert.equal(ticks, 3, "live polling comes from events only");
  w.stop();
  src.emit("devices", { lastEventId: "after-stop" });
  assert.equal(events, 4, "an untouched scope keeps flowing after a sibling stops");
  assert.equal(ticks, 3, "stop detached the watched fn (event subscription and status hook)");
  src.emit("error");
  assert.equal(h.intervals.size, 0, "stop leaves no timer behind");
});

test("measured: a live trunk cuts a linked 4s poll to one call per event (60s window)", () => {
  const h = setup();
  let calls = 0;
  const w = h.R.watch("node:poll", () => { calls++; }, 4000, "devices");
  h.R.start("/x");
  h.sources[0].open();
  const src = h.sources[0];
  for (let i = 0; i < 3; i++) src.emit("devices", { lastEventId: "rev" + i });
  h.advance(60000);
  const live = calls;
  // Same 60s with a dead trunk (degraded immediately): fixed 4s cadence.
  src.emit("error");
  h.advance(1000); h.sources[1].emit("error");
  h.advance(2000); h.sources[2].emit("error"); // degraded
  calls = 0;
  h.advance(60000);
  const degraded = calls;
  w.stop();
  assert.equal(live, 3, "live window: exactly one refresh per device event, zero idle polls");
  assert.equal(degraded, 15, "degraded window: 60s / 4s = 15 fallback polls");
});

test("the access topic hands the socket to the consumer before the server ends it", () => {
  const h = setup();
  let seen = 0;
  h.R.on("access", "trunk:access", () => { seen++; h.R.stop(); });
  h.R.start("/x");
  h.sources[0].emit("access", {});
  assert.equal(seen, 1);
  assert.equal(h.R.status, "off");
  assert.equal(h.timeouts.size, 0, "stop() cancels the pending redial, no hot loop");
});

test("the playback topic hands transient transport hints to its subscribers", () => {
  const h = setup();
  let seen = 0;
  const off = h.R.on("playback", "trunk:playback", () => { seen++; });
  h.R.start("/x");
  h.sources[0].emit("playback", { data: "{}" });
  assert.equal(seen, 1, "hint dispatched to the topic");
  assert.equal(h.R.listenerCount("devices"), 0, "playback is its own topic");
  h.R.restart("/x");
  h.sources[0].emit("playback", {});
  assert.equal(seen, 1, "a retired socket never feeds the trunk");
  h.sources[1].emit("playback", {});
  assert.equal(seen, 2, "the live socket keeps dispatching");
  off();
  h.sources[1].emit("playback", {});
  assert.equal(seen, 2, "unsubscribe detaches the hint consumer");
});

test("pipeline and wiring guards: one trunk in production, module shipped as-is", () => {
  const source = fs.readFileSync(path.join(__dirname, "..", "..", "frontend", "packages", "core", "realtime.js"), "utf8");
  assert.equal(moduleSource, source, "the served realtime.js is the byte-identical core copy");
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.doesNotMatch(app, /new EventSource\(/, "app.js must not dial its own socket — Realtime owns the single trunk");
  assert.match(app, /Realtime\.(start|restart)\(/, "app.js drives the trunk through Realtime");
  assert.match(app, /function poll\(key, fn, ms, immediate = false, opts\)/, "poll accepts the event-link options");
  const tc = fs.readFileSync(path.join(assets, "terminal-center.js"), "utf8");
  assert.match(tc, /poll\("node:poll", refresh, 4000, false, \{ event: "devices" \}\)/, "the node drawer is event-linked");
  const index = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.ok(index.indexOf('src="/realtime.js"') < index.indexOf('src="/app.js"'), "realtime.js loads before app.js");
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  // 阶段 D2c 子轮二：/spectrum.js 从同步链与预缓存清单里一起摘除（引擎改随 /dist/islands.js
  // 携带，双向钉在 spectrum.test.cjs），底座剩下的三件套仍旧按加载顺序相邻预缓存。
  assert.match(sw, /"\/realtime\.js", "\/api\.js", "\/theme\.js", "\/app\.js"/, "the shell precaches the core trunk modules in load order");
});
