/* core/theme — the three-state appearance preference engine (方案 阶段 D,
 * packages/ui 的宿主无关内核).
 *
 * Source of truth: frontend/packages/core/theme.js. steps-core.mjs publishes
 * this file byte-identically to internal/web/assets/theme.js as a plain
 * classic script: the old console (app.js) and the new Svelte islands both
 * drive the *same* engine through the ThemeCore global — one cycle order,
 * one storage key, one colour map, so the two mount points can never drift.
 *
 * Everything here is pure and injectable: callers pass the storage, the
 * matchMedia result and the elements, so the same module runs in a browser,
 * a kiosk shell, an Android app shell and a node vm harness with zero DOM
 * assumptions. It must also stay free of platform branches (guarded by
 * frontend/test/branches.test.cjs).
 *
 * Contract carried over verbatim from app.js (A4):
 *   zephyr-theme stores "auto" | "light" | "dark"; unknown/absent reads back
 *   as "auto"; the cycle order is auto → light → dark → auto; "auto" follows
 *   the system palette and nothing else does; meta theme-color is #f6f4ef in
 *   light and #080a0e in dark; the change event carries
 *   { preference, effective, reason }.
 */
(function (global) {
  "use strict";

  var THEME_KEY = "zephyr-theme";
  var THEME_MODES = ["auto", "light", "dark"];
  var META_COLORS = { light: "#f6f4ef", dark: "#080a0e" };
  var LIGHT_QUERY = "(prefers-color-scheme: light)";

  // storage may be missing (node vm, private mode) — a read then means "auto"
  // and a write reports failure without throwing.
  function readPreference(storage) {
    try {
      var saved = storage && typeof storage.getItem === "function" ? storage.getItem(THEME_KEY) : null;
      return THEME_MODES.indexOf(saved) >= 0 ? saved : "auto";
    } catch (e) { return "auto"; }
  }
  function writePreference(storage, next) {
    try {
      if (storage && typeof storage.setItem === "function") storage.setItem(THEME_KEY, next);
      return true;
    } catch (e) { return false; }
  }
  function nextPreference(pref) {
    var at = THEME_MODES.indexOf(pref);
    return THEME_MODES[((at < 0 ? 0 : at) + 1) % THEME_MODES.length];
  }
  // mq is a matchMedia(LIGHT_QUERY) result; absent media support is dark,
  // matching the <head> bootstrap's fallback.
  function systemMode(mq) {
    try { return mq && mq.matches ? "light" : "dark"; } catch (e) { return "dark"; }
  }
  function resolve(preference, system) {
    return preference === "auto" ? system : preference;
  }
  function metaColor(effective) {
    return META_COLORS[effective] || META_COLORS.dark;
  }
  // The core dictionary names the state: core.theme + Auto/Light/Dark.
  function labelKey(preference) {
    return "core.theme" + (preference === "auto" ? "Auto" : preference === "light" ? "Light" : "Dark");
  }
  // Paints the resolved pair onto the given surfaces; returns the announced
  // detail so the caller can dispatch its own event (app.js keeps the canvas
  // repaint listeners, islands reuse the same shape).
  function applyTo(rootEl, metaEl, preference, system) {
    var effective = resolve(preference, system);
    if (rootEl && typeof rootEl.setAttribute === "function") {
      rootEl.setAttribute("data-theme", effective);
      rootEl.setAttribute("data-theme-pref", preference);
    }
    if (metaEl && typeof metaEl.setAttribute === "function") metaEl.setAttribute("content", metaColor(effective));
    return { preference: preference, effective: effective };
  }

  global.ThemeCore = {
    THEME_KEY: THEME_KEY,
    THEME_MODES: THEME_MODES,
    LIGHT_QUERY: LIGHT_QUERY,
    readPreference: readPreference,
    writePreference: writePreference,
    nextPreference: nextPreference,
    systemMode: systemMode,
    resolve: resolve,
    metaColor: metaColor,
    labelKey: labelKey,
    applyTo: applyTo
  };
})(typeof globalThis !== "undefined" ? globalThis : this);
