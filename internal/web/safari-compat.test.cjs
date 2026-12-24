"use strict";
// Safari is the only engine this console ships without a build step: the assets are
// classic scripts and hand-written CSS, so a feature that WebKit lacks fails at load
// rather than being transpiled away. Three classes of failure are pinned here because
// each one is invisible to the Chromium-only test and e2e projects.
//
//   1. Object.hasOwn is Safari 16+; the copy helper sits inside t(), so on an older
//      WebKit every translated string throws and the console never renders.
//   2. backdrop-filter only became unprefixed in Safari 18; without the -webkit-
//      twin the sidebar, topbar, modals and the player bar lose their blur, which is
//      the one visual layer the shell reads as "panel over content".
//   3. A dynamic-viewport unit the engine does not know makes the whole declaration
//      invalid, so height:100dvh with no vh twin falls back to auto and the fullscreen
//      playback modal and the mobile drawer collapse.
//
// The player bar check is the reported bug: its desktop grid is four columns whose
// floors cannot shrink (200px + 300px + the non-shrinkable aux cluster + the heart)
// while the box is pinned at left: calc(250px + 26px) / right: 26px. Measured against
// the live console the minimum content box is 960px, so below ~1262px of CSS viewport
// the tracks spill right and body{overflow-x:hidden} eats the heart — the exact band a
// macOS Safari window, a landscape tablet or any desktop page zoom above 100% produces.
// The stacked layout is the fix; it has to start where the desktop grid stops fitting.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const assets = path.join(__dirname, "assets");

const jsFiles = () => fs.readdirSync(assets).filter(f => f.endsWith(".js"));
const cssFiles = () => fs.readdirSync(assets).filter(f => f.endsWith(".css"));
// Comments are stripped first: a note above a rule would otherwise be captured as
// part of its selector, and @media blocks match on their own inner braces.
const sheet = name => fs.readFileSync(path.join(assets, name), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
const blocks = css => [...css.matchAll(/\{([^{}]*)\}/g)].map(m => m[1]);

test("console scripts stay below the Safari 16 feature line", () => {
  for (const file of jsFiles()) {
    const src = fs.readFileSync(path.join(assets, file), "utf8");
    // hasOwn (Safari 16+): one throw inside i18n.js t() takes down every string.
    assert.doesNotMatch(src, /Object\.hasOwn\s*\(/, file + " uses Object.hasOwn; call hasOwnProperty off the prototype instead");
    // structuredClone and Array.prototype.at are 15.4+ and would fail the same way.
    assert.doesNotMatch(src, /structuredClone\s*\(/, file + " uses structuredClone, which older WebKit lacks");
  }
  // The ES5-safe form has to be the one actually in place, not merely the absence of
  // the newer call — an empty match list would pass both directions by accident.
  const i18n = fs.readFileSync(path.join(assets, "i18n.js"), "utf8");
  assert.match(i18n, /Object\.prototype\.hasOwnProperty\.call\(params, name\)/, "i18n.js must guard interpolated keys without hasOwn");
});

test("every blur layer carries its -webkit- twin", () => {
  for (const file of cssFiles()) {
    const css = sheet(file);
    for (const body of blocks(css)) {
      const plain = [...body.matchAll(/(?:^|[;\s])backdrop-filter:\s*([^;]+)/g)].map(m => m[1].trim());
      const webkit = new Set([...body.matchAll(/-webkit-backdrop-filter:\s*([^;]+)/g)].map(m => m[1].trim()));
      for (const value of plain) {
        // Turning the blur off needs no prefix: an unprefixed `none` is understood by
        // every engine that reads the property at all.
        if (value === "none") continue;
        assert.ok(webkit.has(value), file + ": backdrop-filter: " + value + " has no -webkit-backdrop-filter twin");
      }
    }
  }
  // Both twins must exist where the shell is most visible, or this test could be
  // satisfied by a single file that happens to use the property.
  const style = sheet("style.css");
  assert.ok((style.match(/-webkit-backdrop-filter:/g) || []).length >= 6, "the shell blur layers must be prefixed");
});

test("dynamic viewport units keep a vh fallback", () => {
  for (const file of cssFiles()) {
    const css = sheet(file);
    for (const body of blocks(css)) {
      for (const match of body.matchAll(/(?:^|[;\s])([-\w]+):\s*([^;]*\d+dvh[^;]*)/g)) {
        const [, prop, value] = match;
        const fallback = value.replace(/\d+dvh/g, m => m.slice(0, -3) + "vh");
        const declared = new RegExp("(?:^|[;\\s])" + prop + ":\\s*" + fallback.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\s*(?:;|$)").test(body + ";");
        assert.ok(declared, file + ": " + prop + ": " + value.trim() + " needs the same " + prop + " with vh before it");
      }
    }
  }
  assert.ok(sheet("style.css").includes("height: 100vh; height: 100dvh"), "the fullscreen playback modal keeps its vh twin");
});

test("the EQ faders do not depend on writing-mode for their axis", () => {
  // WebKit and Blink disagree on what `writing-mode: vertical-lr` plus
  // `direction: rtl` means for a range input, so the same stylesheet can put +12 dB
  // at the top on one engine and at the bottom on the other. A rotated horizontal
  // fader has one geometry: -90deg always sends the maximum to the top.
  const style = sheet("style.css");
  const fader = style.match(/\.eq-band-slot input\[type="range"\]\s*\{([^}]*)\}/);
  assert.ok(fader, "the fader rule must live inside its rotation slot");
  assert.match(fader[1], /transform:\s*translate\(-50%, -50%\) rotate\(-90deg\)/, "the axis is fixed by geometry, not by writing mode");
  assert.doesNotMatch(fader[1], /writing-mode/, "writing-mode leaves the axis to the engine");
  assert.doesNotMatch(style, /\.eq-band input\[type="range"\]\s*\{[^}]*writing-mode/, "no fallback rule may reintroduce the ambiguous axis");
  // The slot has to be square enough to receive the rotated box, or the fader is clipped.
  const slot = style.match(/\.eq-band-slot\s*\{([^}]*)\}/);
  assert.ok(slot, "the slot rule must exist");
  const box = [...slot[1].matchAll(/(?:^|[;\s])(width|height):\s*(\d+)px/g)].map(m => [m[1], Number(m[2])]);
  const length = Number(fader[1].match(/width:\s*(\d+)px/)[1]);
  assert.ok(box.some(([k, v]) => k === "height" && v >= length), "the slot must be at least as tall as the fader is long");
});

test("the player bar stacks before its desktop grid stops fitting", () => {
  const css = sheet("style.css");
  const desktop = css.match(/(^|[}\n])\.player-bar\s*\{([^}]*)\}/);
  assert.ok(desktop, "the base player bar rule must exist");
  assert.match(desktop[2], /grid-template-columns:\s*minmax\(200px, 1fr\) minmax\(300px, 1\.6fr\) auto auto/, "the desktop grid is four columns");
  assert.match(desktop[2], /left:\s*calc\(var\(--sidebar-w\) \+ 26px\); right: 26px/, "the bar is pinned beside the fixed sidebar");

  // The stacked layout must start no lower than the measured desktop floor. 960px of
  // content box + 250px sidebar + 26px + 26px is 1262px; 1300px leaves the label and
  // language growth that the measurement did not cover.
  const narrow = [...css.matchAll(/@media \(max-width: (\d+)px\)\s*\{([\s\S]*?)\n\}/g)];
  const stacked = narrow.find(m => /\.player-bar\s*\{[^}]*grid-template-columns:\s*minmax\(0, 1fr\) auto/.test(m[2]));
  assert.ok(stacked, "the two-column player bar layout must exist in a width media query");
  assert.ok(Number(stacked[1]) >= 1300, "the player bar must stack from at least 1300px, not " + stacked[1] + "px");
  assert.ok(Number(stacked[1]) <= 1360, "stacking above 1360px would drop the desktop grid on a normal 13\" laptop");
  assert.match(stacked[2], /grid-template-areas:\s*"meta fav" "transport transport" "aux aux"/, "the heart moves onto the meta row so the aux cluster never shares a clipped column");
  assert.match(stacked[2], /\.pb-fav\s*\{[^}]*grid-area:\s*fav/, "the favourite block is placed by area, not by column count");
  assert.match(stacked[2], /\.pb-left\s*\{[^}]*grid-area:\s*meta/, "the track summary keeps min-width:0 so it shrinks instead of pushing");

  // Phones stay on the compact stack; the fix must not have moved that breakpoint.
  const phone = narrow.find(m => m[1] === "640" && /\.player-bar\s*\{/.test(m[2]));
  assert.ok(phone, "the compact phone bar must survive");
  assert.match(phone[2], /\.player-bar\s*\{[^}]*padding:\s*10px/, "the phone bar keeps its 10px padding");
  assert.ok(css.indexOf(phone[0]) > css.indexOf(stacked[0]), "the phone rules must win over the stacked rules");
});
