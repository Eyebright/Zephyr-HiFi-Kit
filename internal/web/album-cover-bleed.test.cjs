"use strict";
// Album art has to reach the edges of its frame on both surfaces that show a grid
// of albums: the home overview card and the library album list. Two regressions
// are invisible to markup tests, so the CSS is pinned here instead — art that
// letterboxes (object-fit: contain) shows the placeholder gradient above and
// below a non-square scan, and the album tile's own padding insets the image on
// three sides so it floats inside a frame. The large now-playing art is
// deliberately left letterboxed: cropping it would cut a wide scan in the player.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const assets = path.join(__dirname, "assets");
const style = fs.readFileSync(path.join(assets, "style.css"), "utf8");
const lb = fs.readFileSync(path.join(assets, "library-browser.css"), "utf8");

// rule returns the declaration bodies of every rule whose selector list contains
// the selector exactly, so an assertion cannot be satisfied by a substring of a
// longer selector (".lb-album" inside ".lb-album-cover", say). Comments are
// stripped first: one directly above a rule would otherwise be captured as part
// of its selector. Nested @media blocks work because their inner rules match on
// their own braces.
function rules(css, selector) {
  const found = [];
  const bare = css.replace(/\/\*[\s\S]*?\*\//g, "");
  for (const m of bare.matchAll(/(^|[}\n])\s*([^{}]+)\{([^{}]*)\}/g)) {
    if (m[2].split(",").map(s => s.trim()).includes(selector)) found.push(m[3].replace(/\s+/g, " ").trim());
  }
  return found;
}
const rule = (css, selector) => rules(css, selector)[0] ?? null;
const decl = (body, prop) => {
  const m = new RegExp("(?:^|;)\\s*" + prop + "\\s*:\\s*([^;]*)").exec(body || "");
  return m ? m[1].trim() : null;
};
// mediaBlock lifts the body of the one responsive block so a test can tell a
// mobile override from the desktop rule of the same selector.
function mediaBlock(css, query) {
  const at = css.indexOf("@media" + query);
  assert.ok(at >= 0, `style sheet keeps a ${query} block`);
  let depth = 0;
  for (let i = css.indexOf("{", at); i < css.length; i++) {
    if (css[i] === "{") depth++;
    else if (css[i] === "}" && --depth === 0) return css.slice(css.indexOf("{", at) + 1, i);
  }
  throw new Error("unbalanced media block");
}

test("the home overview art crops to fill its frame", () => {
  const body = rule(style, ".al-cover img.al-img");
  assert.ok(body, "the overview card image keeps its absolute fill rule");
  assert.equal(decl(body, "object-fit"), "cover", "a non-square scan crops instead of letterboxing");
  assert.equal(decl(body, "position"), "absolute");
  assert.equal(decl(body, "inset"), "0", "the image spans the whole frame");
  assert.equal(decl(body, "width"), "100%");
  assert.equal(decl(body, "height"), "100%");
  assert.equal(decl(body, "background"), "none", "no gradient shows through once the art fills the box");
  assert.equal(decl(body, "border-radius"), "inherit", "the crop follows the frame corners");
});

test("the album list art crops while the large player art keeps its letterbox", () => {
  const tile = rule(style, "img.cover.lb-art");
  assert.ok(tile, "the album tile art has its own rule");
  assert.equal(decl(tile, "object-fit"), "cover");
  assert.equal(decl(tile, "background"), "none");
  const big = rule(style, "img.cover.big");
  assert.ok(big, "the now-playing art keeps a rule of its own");
  assert.equal(decl(big, "object-fit"), "contain", "the player console must not crop a wide scan");
  assert.match(decl(big, "background") || "", /radial-gradient/, "its letterbox still sits on the gradient frame");
  assert.ok(!/img\.cover\.lb-art\s*,\s*img\.cover\.big/.test(style),
    "the two sizes no longer share one selector: that pairing is what forced contain onto the grid");
});

test("the album tile bleeds its cover to the card edges", () => {
  const card = rule(lb, ".lb-album");
  assert.equal(decl(card, "padding"), "10px", "the card keeps the padding that insets its text");
  const cover = rule(lb, ".lb-album-cover");
  assert.ok(cover, "the cover wrapper keeps its rule");
  // A 100% width would leave the right-hand padding in place, so the bleed is a
  // widened box shifted left by the padding rather than a symmetric negative margin.
  assert.equal(decl(cover, "width"), "calc(100% + 20px)", "the cover spans the card's inner width");
  assert.equal(decl(cover, "margin"), "-10px 0 0 -10px", "it cancels the card padding on top and left");
  assert.equal(decl(cover, "overflow"), "hidden", "the crop is clipped to the rounded top corners");
  assert.equal(decl(cover, "border-radius"), "11px 11px 0 0", "12px card radius minus its 1px border");
  assert.equal(decl(cover, "aspect-ratio"), "1", "the bleed stays square");
  const art = rule(lb, ".lb-album-open .lb-art");
  assert.equal(decl(art, "object-fit"), "cover");
  assert.equal(decl(art, "border-radius"), "0", "the wrapper rounds the corners, not the image inside it");
});

test("the mobile tile shrinks the bleed together with its padding", () => {
  const block = mediaBlock(lb, "(max-width:640px)");
  assert.equal(decl(rule(block, ".lb-album"), "padding"), "8px");
  const cover = rule(block, ".lb-album-cover");
  assert.ok(cover, "the narrow layout overrides the bleed");
  assert.equal(decl(cover, "width"), "calc(100% + 16px)");
  assert.equal(decl(cover, "margin"), "-8px 0 0 -8px");
});

test("the grids still render the wrappers the bleed rules hang off", () => {
  const browser = fs.readFileSync(path.join(assets, "library-browser.js"), "utf8");
  assert.match(browser, /class="lb-album-cover"/, "the album tile wraps its art in the bleed container");
  assert.match(browser, /coverArt\(name, item\.artist, "lb-art"/, "and fills it with the cropped art class");
  const app = fs.readFileSync(path.join(assets, "app.js"), "utf8");
  assert.match(app, /class="al-cover"/, "the overview card keeps its cover frame");
  assert.match(app, /class="al-img"/, "and its embedded art image");
});

test("the shell cache is bumped for the cover change", () => {
  const sw = fs.readFileSync(path.join(assets, "sw.js"), "utf8");
  const version = /CACHE_VERSION = "v(\d+)"/.exec(sw);
  assert.ok(version, "front-end asset changes must bump the shell cache");
  assert.ok(Number(version[1]) >= 94, "the full-bleed album art ships in v94 or later");
});
