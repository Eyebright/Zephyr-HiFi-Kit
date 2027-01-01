/* core/realtime — the console's single SSE trunk.
 *
 * Source of truth: frontend/packages/core/realtime.js. The served copy
 * internal/web/assets/realtime.js is byte-identical, produced by
 * frontend/tools/steps-core.mjs (no bundler, no transforms, plain global).
 *
 * Server contract (internal/api/devices.go): one stream, three event names —
 *   "devices"  device inventory revision bumped; carries an id (Last-Event-ID)
 *   "playback" transport state / session / queue / volume moved; a transient,
 *              id-less hint — the console just re-reads its own slice
 *   "access"   token scope changed; the server ends the stream right after
 * plus a 20s keepalive tick. Events carry no payload by design, so every
 * subscriber just re-reads its own slice — dispatch stays idempotent.
 *
 * Responsibilities (阶段 B, 方案 §4.1):
 *   1. Exactly one EventSource for the whole console (start is idempotent).
 *   2. visibilitychange: hidden closes the stream, visible reopens it.
 *   3. Reconnect with 1→2→4→8→16→30s capped backoff; after DEGRADED_AFTER
 *      consecutive failures the status goes "degraded" so watch()ed polls
 *      fall back to their old fixed cadence (频率沿用现值).
 *   4. Scoped topic subscriptions: on(topic, scope, fn) / offScope(prefix) —
 *      view and drawer code unsubscribes by the same key it uses for stopPoll.
 *   5. watch(): the poll↔event bridge. While the trunk is live the interval
 *      is silent and events drive fn; any non-live status re-arms the
 *      interval so the UI degrades to polling automatically.
 */
(function (global) {
  "use strict";

  var BACKOFF_BASE_MS = 1000;   // 1→2→4→8→16→30s
  var BACKOFF_CAP_MS = 30000;
  var DEGRADED_AFTER = 3;       // consecutive failed attempts before consumers fall back

  var R = {
    url: "",
    status: "off",              // off | connecting | live | degraded
    source: null,
    attempt: 0,
    paused: false,              // tab hidden
    timer: 0,
    seq: 0                      // generation guard, same discipline as the DEVICE_EVENTS handlers
  };

  var topics = Object.create(null);   // topic -> array of {scope, fn, id}
  var statusHooks = [];

  function setStatus(next) {
    if (R.status === next) return false;
    R.status = next;
    notify();
    return true;
  }

  function notify() {
    for (var i = 0; i < statusHooks.length; i++) {
      try { statusHooks[i](R.status); } catch (e) { /* a hook failure never kills the trunk */ }
    }
  }

  function clearTimer() {
    if (R.timer) { clearTimeout(R.timer); R.timer = 0; }
  }

  function dispatch(topic, event) {
    var list = topics[topic];
    if (!list) return;
    for (var i = 0; i < list.length; i++) {
      // The snapshot may have shrunk mid-loop (a handler unsubscribing).
      var sub = list[i];
      if (!sub) continue;
      try { sub.fn(event); } catch (e) { /* handler errors are non-fatal */ }
    }
  }

  function scheduleRetry() {
    R.attempt++;
    // Once degraded, every further failed attempt re-announces: consumers
    // counting misses (the connection banner) need sustained-failure beats,
    // not just the first transition.
    if (!setStatus(R.attempt >= DEGRADED_AFTER ? "degraded" : "connecting") && R.status === "degraded") notify();
    clearTimer();
    var delay = Math.min(BACKOFF_BASE_MS * Math.pow(2, R.attempt - 1), BACKOFF_CAP_MS);
    R.timer = setTimeout(function () { R.timer = 0; open(); }, delay);
  }

  function open() {
    if (typeof EventSource !== "function" || !R.url || R.paused) return;
    if (R.source) return;
    var gen = ++R.seq;
    var source = new EventSource(R.url, { withCredentials: true });
    R.source = source;
    // All handlers check BOTH the generation and the live socket identity:
    // a close()/restart() must instantly mute the retired EventSource object,
    // mirroring the old per-source guards in app.js (stale sources never
    // feed the channel, even in stubs that keep emitting after close).
    source.addEventListener("open", function () {
      if (gen !== R.seq || R.source !== source) return;
      R.attempt = 0;
      setStatus("live");
    });
    source.addEventListener("error", function () {
      if (gen !== R.seq || R.source !== source) return;
      source.close();
      R.source = null;
      scheduleRetry();
    });
    source.addEventListener("devices", function (event) {
      if (gen !== R.seq || R.source !== source) return;
      dispatch("devices", event);
    });
    // Transport hint: no id, no payload. Consumers coalesce their own reads,
    // so a burst of bumps converges to one re-read per flight.
    source.addEventListener("playback", function (event) {
      if (gen !== R.seq || R.source !== source) return;
      dispatch("playback", event);
    });
    // After "access" the server ends the stream; notify first, then the
    // consumer that refreshes the session calls restart() explicitly. Until
    // then the error path keeps a modest retry cadence, never a hot loop.
    source.addEventListener("access", function (event) {
      if (gen !== R.seq || R.source !== source) return;
      dispatch("access", event);
    });
  }

  function start(url) {
    if (url) R.url = url;
    if (!R.url || R.paused) return;
    // Idempotent: an existing socket (open or still dialing) is left alone.
    if (R.source || R.timer) return;
    R.attempt = 0;
    open();
  }

  function stop() {
    clearTimer();
    R.seq++;                 // invalidate any in-flight socket's handlers
    if (R.source) { R.source.close(); R.source = null; }
    R.attempt = 0;
    setStatus("off");
  }

  function restart(url) {
    if (url) R.url = url;
    stop();
    start();
  }

  function on(topic, scope, fn) {
    var list = topics[topic] || (topics[topic] = []);
    var sub = { scope: scope, fn: fn };
    list.push(sub);
    return function unsub() {
      var at = list.indexOf(sub);
      if (at >= 0) list.splice(at, 1);
    };
  }

  function offScope(prefix) {
    for (var topic in topics) {
      var list = topics[topic];
      for (var i = list.length - 1; i >= 0; i--) {
        if (String(list[i].scope).indexOf(prefix) === 0) list.splice(i, 1);
      }
    }
  }

  function onStatus(fn) {
    statusHooks.push(fn);
    return function unsub() {
      var at = statusHooks.indexOf(fn);
      if (at >= 0) statusHooks.splice(at, 1);
    };
  }

  // Inspection for leak guards in tests: live subscription count, optionally
  // narrowed to one topic. Zero after teardown is the phase-B invariant.
  function listenerCount(topic) {
    var n = 0;
    for (var t in topics) {
      if (topic && t !== topic) continue;
      n += topics[t].length;
    }
    return n;
  }

  /* watch — the bridge the poll registry in app.js delegates to for
   * event-linked keys. Mirrors poll()'s contract: ticks are skipped while
   * the tab is hidden; the caller keeps ownership of the immediate first
   * tick. Returns { stop }. */
  function watch(key, fn, ms, topic) {
    var timer = 0;
    var alive = true;
    function tick() {
      if (!alive || global.document && global.document.hidden) return;
      try { var p = fn(); if (p && p.catch) p.catch(function () {}); } catch (e) { /* non-fatal */ }
    }
    function arm() { if (!timer) timer = setInterval(tick, ms); }
    function disarm() { if (timer) { clearInterval(timer); timer = 0; } }
    var unsubEvent = on(topic, key, tick);
    var unsubStatus = onStatus(function (status) {
      if (!alive) return;
      // 方案 §4.1 "断连超过阈值才回落": the brief connecting window stays
      // event-quiet; only degraded/off restores the fixed cadence.
      if (status === "live") disarm();
      else if (status === "off" || status === "degraded") arm();
    });
    if (R.status !== "live" && R.status !== "connecting") arm();
    return {
      stop: function () {
        alive = false;
        disarm();
        unsubEvent();
        unsubStatus();
      }
    };
  }

  function wireVisibility() {
    if (typeof document === "undefined" || !document.addEventListener) return;
    document.addEventListener("visibilitychange", function () {
      var hidden = !!document.hidden;
      if (hidden === R.paused) return;
      R.paused = hidden;
      if (hidden) {
        // Close without touching the logical state a later reopen should
        // resume from: "off" here means "not connected right now".
        clearTimer();
        R.seq++;
        if (R.source) { R.source.close(); R.source = null; }
        setStatus("off");
      } else if (R.url) {
        R.attempt = 0;
        open();
      }
    });
  }
  wireVisibility();

  global.Realtime = R;
  R.start = start;
  R.restart = restart;
  R.stop = stop;
  R.on = on;
  R.offScope = offScope;
  R.onStatus = onStatus;
  R.watch = watch;
  R.listenerCount = listenerCount;
})(typeof globalThis !== "undefined" ? globalThis : this);
