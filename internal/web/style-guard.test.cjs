"use strict";

// Style hygiene guard: keeps dead selectors, new inline styles and raw color
// literals from creeping back in after the UI cleanup. Baselines are fences,
// not targets; lower them when code is cleaned further.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const dir = path.join(__dirname, "assets");
const cssFiles = fs.readdirSync(dir).filter(f => f.endsWith(".css"));
const css = cssFiles.map(f => fs.readFileSync(path.join(dir, f), "utf8")).join("\n");
const srcFiles = fs.readdirSync(dir).filter(f => /\.(js|html)$/.test(f));
// 阶段 D (方案 §5): island components render their markup from frontend/packages/ui
// and frontend/packages/control, so their class references count too — otherwise a
// migrated button reads as dead CSS. 阶段 D2c 起曲库浏览屏整屏岛化，packages/library
// 也要扫，且连 .js 一起（绘制引擎 browse.js 是岛包的一部分，类名仍拼在它的模板串里）。
// 阶段 D2c 的收藏屏同理：favorites.js 变成 packages/favorites/engine.js，fav-* 与
// is-favorite 这些类名只有岛源里还有引用，不扫它 favorites.css 会整片被判成死样式。
const uiDirs = [
  path.join(__dirname, "..", "..", "frontend", "packages", "ui"),
  path.join(__dirname, "..", "..", "frontend", "packages", "control"),
  path.join(__dirname, "..", "..", "frontend", "packages", "library"),
  path.join(__dirname, "..", "..", "frontend", "packages", "favorites")
];
const islandFiles = uiDirs.flatMap(d => fs.existsSync(d) ? fs.readdirSync(d).filter(f => /\.(svelte|js)$/.test(f)).map(f => path.join(d, f)) : []);
const src = srcFiles.map(f => fs.readFileSync(path.join(dir, f), "utf8"))
  .concat(islandFiles.map(f => fs.readFileSync(f, "utf8"))).join("\n");

// State/utility classes added at runtime by templates (btn variants, badges…).
const allowed = new Set(["thumb", "big", "sm", "xs", "ok", "warn", "err", "info", "gold",
  "active", "sel", "open", "hidden", "block", "primary", "ghost", "danger", "truncate"]);

test("no unreferenced CSS classes", () => {
  // data: URIs inside url() carry http://www.w3.org, whose dots read as class selectors.
  const selectors = css.replace(/url\((?:"[^"]*"|'[^']*'|[^)]*)\)/g, "url()");
  const defined = [...new Set([...selectors.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)].map(m => m[1]))];
  // class="... sev-${x}" style dynamic prefixes
  const dyn = new Set();
  for (const m of src.matchAll(/class="([^"]*\$\{[^"]*)"/g)) {
    for (const tok of m[1].split(/\s+/)) {
      const i = tok.indexOf("${");
      if (i > 0) dyn.add(tok.slice(0, i));
    }
  }
  const referenced = c => new RegExp("(?<![a-zA-Z0-9-])" + c.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "(?![a-zA-Z0-9-])").test(src);
  const dead = defined.filter(c => !referenced(c) && !allowed.has(c) && ![...dyn].some(p => c.startsWith(p)));
  assert.deepEqual(dead, [], "unreferenced CSS classes: " + dead.join(", "));
});

test("inline style attribute budget", () => {
  const count = (fs.readFileSync(path.join(dir, "app.js"), "utf8").match(/style="/g) || []).length;
  assert.ok(count <= 28, `inline style attributes grew to ${count} (budget 28)`);
});

// Colors live in generated tokens: every hex must sit inside the @tokens
// sentinel block of style.css (frontend/packages/tokens/tokens.json is the
// single source); hand-written rules reference var() only. Before A4 the
// budget fence allowed 39 literals in style.css and 3 in favorites.css; the
// regex was also inert (bare 0x08 instead of a word boundary) until
// 2026-12-28. Do not raise the outside-sentinel allowance back.
test("colors use rgb tokens and no new raw literals", () => {
  // Numeric rgba() literals are banned; use rgba(var(--x-rgb), a).
  for (const file of cssFiles) {
    const text = fs.readFileSync(path.join(dir, file), "utf8");
    const rawRgba = (text.match(/rgba\(\s*\d/g) || []).length;
    assert.equal(rawRgba, 0, `${file}: replace raw rgba() with rgb tokens`);
    const outside = text.replace(/\/\* @tokens:start[\s\S]*?\/\* @tokens:end \*\//, "");
    const hex = (outside.match(/#[0-9a-fA-F]{3,8}(?![0-9a-zA-Z_-])/g) || []).length;
    assert.equal(hex, 0, `${file}: ${hex} hex literal(s) outside the @tokens block — add a token instead`);
  }
});
