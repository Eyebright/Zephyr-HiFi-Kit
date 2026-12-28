// tokens step: renders frontend/packages/tokens/tokens.json into the
// @tokens sentinel block of internal/web/assets/style.css.
//
// Rendering rules (byte-stable):
//   - one source line -> one output line, two-space indent
//   - token entries joined with "; "-free single space, each rendered
//     `name: value;` (console) or `name:value;` (compact, site)
//   - comment/raw entries rendered verbatim after the indent
//   - dark block under the stored root selector
//   - site additionally re-emits the SAME lightLines inside a
//     @media (prefers-color-scheme: light) :root:not([data-theme]) block so
//     no-JS crawlers get light too; keeping one light source in JSON kills
//     the two-copy drift the hand-written fallback used to invite.
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { replaceBetween, TOKENS_START_RE, TOKENS_END } from "./lib/sentinel.mjs";

function renderBlock(selector, lines, compact) {
  const body = lines.map(line => {
    const parts = line.map(entry => {
      if (entry.comment) return entry.comment;
      if (entry.raw !== undefined) return entry.raw;
      return compact ? `${entry.token}:${entry.value};` : `${entry.token}: ${entry.value};`;
    });
    return "  " + parts.join(" ");
  }).join("\n");
  return `${compact ? selector + "{\n" : selector + " {\n"}${body}\n}`;
}

function renderConsole(target) {
  const blocks = [renderBlock(target.selectors.root, target.lines, false)];
  if (target.lightLines) blocks.push(renderBlock('[data-theme="light"]', target.lightLines, false));
  return blocks.join("\n");
}

function renderSite(target) {
  const blocks = [renderBlock(target.selectors.root, target.lines, true)];
  if (target.lightLines) {
    blocks.push(renderBlock('[data-theme="light"]', target.lightLines, true));
    const mediaInner = renderBlock(':root:not([data-theme])', target.lightLines, true)
      .split("\n").map(l => "  " + l).join("\n");
    blocks.push(`/* no-JS fallback: same generated light values, single source in tokens.json */\n@media (prefers-color-scheme: light){\n${mediaInner}\n}`);
  }
  return blocks.join("\n");
}

const RENDERERS = { console: renderConsole, site: renderSite };

export function runTokensStep(root) {
  const src = JSON.parse(readFileSync(path.join(root, "frontend/packages/tokens/tokens.json"), "utf8"));
  const out = [];
  for (const [name, target] of Object.entries(src.targets)) {
    const renderer = RENDERERS[name];
    if (!renderer) throw new Error("unknown tokens target " + name);
    const abs = path.join(root, target.file);
    const text = readFileSync(abs, "utf8");
    if (!text.split("\n").some(l => TOKENS_START_RE.test(l))) {
      throw new Error(`tokens[${name}]: file ${target.file} has no @tokens:start sentinel — refusing to write`);
    }
    const rendered = renderer(target);
    const next = replaceBetween(text, text.split("\n").find(l => TOKENS_START_RE.test(l)), TOKENS_END, rendered);
    if (next !== text) {
      writeFileSync(abs, next);
      console.log(`[tokens] ${name}: rewrote sentinel block (${target.file})`);
    } else {
      console.log(`[tokens] ${name}: already current (${target.file})`);
    }
    out.push(target.file);
  }
  return out;
}
