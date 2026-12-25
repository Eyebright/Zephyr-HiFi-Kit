"use strict";

// Viewport geometry guard: renders each language page at 320/360/390/414/1440 px
// in headless Edge (offscreen iframe harness served over localhost) and asserts
// the invariants the 2026-12 mobile breakage proved we needed:
//   1. no page-level horizontal overflow (scrollWidth <= viewport width)
//   2. no unclipped element bleeding past the right edge (bg-layer / pre / code /
//      scrollers with overflow-x excluded)
//   3. the burger stays fully inside the viewport whenever it is visible
//   4. the hero fits a phone first screen (budget below) at <= 414 px
//   5. no <pre> forces horizontal scrolling at mobile widths
// This complements site-landing.test.cjs (structure) with geometry. It runs the
// docs/ tree as checked in, and is deliberately strict: new failure == new overflow.

const test = require("node:test");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const http = require("node:http");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const docs = path.join(__dirname, "..", "..", "docs");
const WIDTHS = [320, 360, 390, 414, 1440];
const HERO_BUDGET_MOBILE = 1000; // px, full hero section height at <= 414 vw
const EDGE_CANDIDATES = [
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
  "C:/Program Files/Microsoft/Edge/Application/msedge.exe"
];
const MIME = { ".html": "text/html; charset=utf-8", ".css": "text/css", ".js": "text/javascript", ".jpg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".xml": "application/xml" };

const HARNESS = `<!doctype html><html><head><meta charset="utf-8"><style>body{margin:0}iframe{border:0;display:block}</style></head>
<body><div id="out">pending</div><script>
var q = new URLSearchParams(location.search), W = +q.get("w"), P = q.get("p");
var f = document.createElement("iframe");
f.style.width = W + "px"; f.style.height = "900px"; f.src = "/" + P;
document.body.appendChild(f);
function clip(e) { var n = e.parentElement; while (n && n.tagName !== "IFRAME") { var ox = getComputedStyle(n).overflowX; if (ox !== "visible") return true; n = n.parentElement; } return false; }
f.onload = function () {
  setTimeout(function () {
    try {
      var d = f.contentDocument, win = f.contentWindow, r = {};
      var vw = win.innerWidth;
      r.vw = vw;
      r.docScrollW = d.documentElement.scrollWidth;
      var burger = d.getElementById("burger");
      r.burger = burger && getComputedStyle(burger).display !== "none" ? (function (b) { var g = b.getBoundingClientRect(); return { l: Math.round(g.left), rt: Math.round(g.right), in: g.left >= 0 && g.right <= vw + 0.5 }; })(burger) : null;
      var hero = d.getElementById("top");
      r.heroH = Math.round(hero.getBoundingClientRect().height);
      var overs = [];
      d.querySelectorAll("body *").forEach(function (e) {
        if (e.closest(".bg-layer, pre, code, noscript, script, style")) return;
        if (clip(e)) return;
        var g = e.getBoundingClientRect();
        if (g.width === 0 && g.height === 0) return;
        if (g.right > vw + 1.5 || g.left < -1.5) overs.push(e.tagName + "." + String(e.className).slice(0, 28) + " [" + Math.round(g.left) + "," + Math.round(g.right) + "]");
      });
      r.overs = overs.slice(0, 8); r.oversN = overs.length;
      var preBad = [];
      d.querySelectorAll("pre").forEach(function (p) { if (p.scrollWidth > p.clientWidth + 1) preBad.push((p.closest(".hero-cmd") || {}).id || p.textContent.slice(0, 18)); });
      r.preBad = preBad;
      document.getElementById("out").innerHTML = "<!--RES-->" + JSON.stringify(r) + "<!--/RES-->";
    } catch (err) { document.getElementById("out").innerHTML = "<!--RES-->" + JSON.stringify({ err: String(err) }) + "<!--/RES-->"; }
  }, 400);
};
</script></body></html>`;

const edge = EDGE_CANDIDATES.find(p => fs.existsSync(p));

function serve() {
  const srv = http.createServer((req, res) => {
    const u = decodeURIComponent(req.url.split("?")[0]);
    if (u === "/__harness.html") return res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" }).end(HARNESS);
    const file = path.join(docs, u === "/" ? "index.html" : u);
    if (!file.startsWith(docs) || !fs.existsSync(file)) return res.writeHead(404).end("nf");
    res.writeHead(200, { "Content-Type": MIME[path.extname(file)] || "application/octet-stream" });
    fs.createReadStream(file).pipe(res);
  });
  return new Promise(ok => srv.listen(0, "127.0.0.1", () => ok(srv)));
}

function measure(srv, page, w, tmp) {
  return new Promise((resolve, reject) => {
    const url = `http://127.0.0.1:${srv.address().port}/__harness.html?p=${page}&w=${w}`;
    const args = ["--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
      `--user-data-dir=${path.join(tmp, "edge-" + Math.random().toString(36).slice(2))}`,
      "--hide-scrollbars", "--window-size=" + (w + 60) + ",960", "--virtual-time-budget=9000", "--dump-dom", url];
    const proc = spawn(edge, args, { windowsHide: true });
    let out = "";
    proc.stdout.on("data", c => { out += c; });
    proc.stderr.on("data", () => {});
    const killer = setTimeout(() => { proc.kill(); reject(new Error("edge timeout " + page + "@" + w)); }, 60000);
    proc.on("close", () => {
      clearTimeout(killer);
      const m = out.match(/<!--RES-->(\{.*?\})<!--\/RES-->/s);
      if (!m) return reject(new Error("no result for " + page + "@" + w + " (dom len " + out.length + ")"));
      resolve(JSON.parse(m[1]));
    });
  });
}

test("viewport geometry holds at 320/360/390/414/1440 for all three pages", { timeout: 420000 }, async t => {
  if (!edge) { t.skip("no Edge binary — cannot measure"); return; }
  const srv = await serve();
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "zvp-"));
  const table = [];
  try {
    for (const page of ["index.html", "zh.html", "en.html"]) {
      for (const w of WIDTHS) {
        const r = await measure(srv, page, w, tmp);
        if (r.err) throw new Error(page + "@" + w + " harness error: " + r.err);
        assert.equal(r.vw, w, page + "@" + w + " harness width");
        assert.ok(r.docScrollW <= w, page + "@" + w + " page overflow: scrollW " + r.docScrollW);
        assert.equal(r.oversN, 0, page + "@" + w + " stray bleed: " + r.overs.join(" | "));
        if (r.burger) assert.ok(r.burger.in, page + "@" + w + " burger offscreen: " + JSON.stringify(r.burger));
        if (w <= 414) {
          assert.ok(r.heroH <= HERO_BUDGET_MOBILE, page + "@" + w + " hero budget: " + r.heroH + "px");
          assert.equal(r.preBad.length, 0, page + "@" + w + " pre hscroll: " + r.preBad.join(","));
        }
        table.push(page.replace(".html", "") + "@" + w + " hero=" + r.heroH + (r.burger ? " burger=" + r.burger.l + ".." + r.burger.rt : " burger=hidden") + " scrollW=" + r.docScrollW);
      }
    }
  } finally {
    srv.close();
    fs.rmSync(tmp, { recursive: true, force: true, maxRetries: 3 });
  }
  console.log("\nviewport readings:\n  " + table.join("\n  "));
});
