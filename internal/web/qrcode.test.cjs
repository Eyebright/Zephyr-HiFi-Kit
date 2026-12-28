"use strict";

/* QR encoder guard (Wave 1 P0-2). The vendored encoder in assets/qrcode.js has no
   runtime dependency, so nothing else in the stack can tell us a code stopped
   scanning. Everything below re-derives the ISO/IEC 18004 geometry from the spec
   tables instead of the encoder's own helpers: the reserved-module map, the zigzag
   walk, the byte-mode header and the Reed-Solomon syndromes are written a second
   time here, so a wrong pad run, a broken interleave or a finder ring the timing
   pattern chewed through all fail loudly instead of printing an unscannable card. */
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");

// version -> {size, dataCodewords, blocks, ecPerBlock, alignCenter, byteCapacity}
const SPEC = {
  1: { size: 21, data: 16, blocks: 1, ec: 10, align: 0, bytes: 14 },
  2: { size: 25, data: 28, blocks: 1, ec: 16, align: 18, bytes: 26 },
  3: { size: 29, data: 44, blocks: 2, ec: 13, align: 22, bytes: 42 },
  4: { size: 33, data: 64, blocks: 4, ec: 9, align: 26, bytes: 62 }
};
// EC level M is 00 and mask 0 is 000, so the uncrossed format data is 0b00000 and
// the XOR mask leaves this published constant.
const FORMAT_BITS = 0x5412;

function load() {
  const context = {};
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(assets, "qrcode.js"), "utf8"), context, { filename: "qrcode.js" });
  return { context, run: code => vm.runInContext(code, context) };
}

const qr = load();
const matrix = text => JSON.parse(qr.run(
  `(() => { const m = qrMatrix(${JSON.stringify(String(text))}); return JSON.stringify(m && { size: m.size, modules: m.modules }); })()`
));
const versionOf = size => Object.keys(SPEC).find(ver => SPEC[ver].size === size);

/* ---------- independent geometry ---------- */
function reservedMap(ver) {
  const size = SPEC[ver].size;
  const map = Array.from({ length: size }, () => new Array(size).fill(false));
  const mark = (r0, c0, r1, c1) => {
    for (let r = r0; r <= r1; r++) for (let c = c0; c <= c1; c++)
      if (r >= 0 && c >= 0 && r < size && c < size) map[r][c] = true;
  };
  mark(0, 0, 8, 8);                    // top-left finder, separator and both format arms
  mark(0, size - 8, 8, size - 1);      // top-right finder, separator and format strip
  mark(size - 8, 0, size - 1, 8);      // bottom-left finder, separator and format strip
  for (let i = 0; i < size; i++) { map[6][i] = true; map[i][6] = true; }
  // The three centres that would sit under a finder are skipped, exactly as the spec says.
  if (SPEC[ver].align) mark(SPEC[ver].align - 2, SPEC[ver].align - 2, SPEC[ver].align + 2, SPEC[ver].align + 2);
  return map;
}

// Walk the data region in the standard order and undo mask 0 on the way out.
function readDataBits(ver, modules) {
  const size = SPEC[ver].size, reserved = reservedMap(ver), out = [];
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < size; vert++) {
      const upward = ((right + 1) & 2) === 0;
      for (let j = 0; j < 2; j++) {
        const col = right - j, row = upward ? size - 1 - vert : vert;
        if (reserved[row][col]) continue;
        out.push(modules[row][col] ^ ((row + col) % 2 === 0 ? 1 : 0));
      }
    }
  }
  return out;
}

function deInterleave(ver, codewords) {
  const { data, blocks, ec } = SPEC[ver];
  const per = data / blocks;
  const dataBlocks = Array.from({ length: blocks }, () => []);
  const ecBlocks = Array.from({ length: blocks }, () => []);
  const stream = codewords.slice(0, data), rest = codewords.slice(data);
  for (let i = 0; i < per; i++) for (let b = 0; b < blocks; b++) dataBlocks[b].push(stream.shift());
  for (let i = 0; i < ec; i++) for (let b = 0; b < blocks; b++) ecBlocks[b].push(rest.shift());
  assert.deepEqual(stream, [], `version ${ver} data codewords must split evenly`);
  assert.deepEqual(rest, [], `version ${ver} parity codewords must split evenly`);
  return { dataBlocks, ecBlocks };
}

/* ---------- a second, independent GF(256) for the syndrome check ---------- */
const EXP = new Uint8Array(512), LOG = new Uint8Array(256);
for (let i = 0, x = 1; i < 255; i++) { EXP[i] = x; LOG[x] = i; x <<= 1; if (x & 0x100) x ^= 0x11d; }
for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];
const mul = (a, b) => (a && b ? EXP[LOG[a] + LOG[b]] : 0);
// A valid Reed-Solomon codeword evaluates to zero at alpha^0 .. alpha^(ec-1).
function syndromes(block, ec) {
  const out = [];
  for (let i = 0; i < ec; i++) {
    let value = 0;
    for (const symbol of block) value = mul(value, EXP[i]) ^ symbol;
    out.push(value);
  }
  return out;
}

function decodePayload(ver, m) {
  const bits = readDataBits(ver, m.modules);
  const total = SPEC[ver].data + SPEC[ver].blocks * SPEC[ver].ec;
  assert.ok(bits.length >= total * 8, `version ${ver} reserves ${total} codewords of space`);
  const codewords = [];
  for (let i = 0; i < total * 8; i += 8) {
    let value = 0;
    for (let j = 0; j < 8; j++) value = (value << 1) | bits[i + j];
    codewords.push(value);
  }
  const { dataBlocks, ecBlocks } = deInterleave(ver, codewords);
  for (let b = 0; b < dataBlocks.length; b++)
    assert.deepEqual(syndromes(dataBlocks[b].concat(ecBlocks[b]), SPEC[ver].ec), new Array(SPEC[ver].ec).fill(0),
      `version ${ver} block ${b} is not a valid Reed-Solomon codeword`);
  const flat = [];
  for (const block of dataBlocks) for (const byte of block) for (let i = 7; i >= 0; i--) flat.push((byte >>> i) & 1);
  const take = n => { let value = 0; for (let i = 0; i < n; i++) value = (value << 1) | flat.shift(); return value; };
  assert.equal(take(4), 4, "the mode indicator must be byte mode");
  const length = take(8); // versions 1..9 carry an 8-bit byte-mode character count
  const bytes = [];
  for (let i = 0; i < length; i++) bytes.push(take(8));
  return Buffer.from(bytes).toString("utf8");
}

function assertFinder(modules, size, row, col) {
  const inGrid = (r, c) => r >= 0 && c >= 0 && r < size && c < size;
  for (let dy = 0; dy < 7; dy++) for (let dx = 0; dx < 7; dx++) {
    const dist = Math.max(Math.abs(dy - 3), Math.abs(dx - 3));
    assert.equal(modules[row + dy][col + dx], dist === 2 ? 0 : 1,
      `finder ring ${dist} at ${row + dy},${col + dx}`);
  }
  // The one-module separator band hugging the inner sides of each finder is always light.
  for (let i = -1; i < 8; i++) {
    for (const [r, c] of [[row + 7, col + i], [row - 1, col + i], [row + i, col + 7], [row + i, col - 1]]) {
      if (inGrid(r, c)) assert.equal(modules[r][c], 0, `separator at ${r},${c}`);
    }
  }
}

function assertGeometry(ver) {
  const { size, modules } = matrix("z".repeat(SPEC[ver].bytes));
  assert.equal(size, SPEC[ver].size);
  assert.equal(modules.length, size);
  assert.ok(modules.every(row => row.length === size), "every row has to be a square");
  assertFinder(modules, size, 0, 0);
  assertFinder(modules, size, 0, size - 7);
  assertFinder(modules, size, size - 7, 0);
  // Timing runs between the finders and alternates from a dark module at index 0.
  for (let i = 8; i <= size - 9; i++) {
    assert.equal(modules[6][i], i % 2 === 0 ? 1 : 0, `row 6 column ${i}`);
    assert.equal(modules[i][6], i % 2 === 0 ? 1 : 0, `row ${i} column 6`);
  }
  // Format information, read back out of both copies.
  const primary = [];
  for (let i = 0; i <= 5; i++) primary[i] = modules[i][8];
  primary[6] = modules[7][8]; primary[7] = modules[8][8]; primary[8] = modules[8][7];
  for (let i = 9; i < 15; i++) primary[i] = modules[8][14 - i];
  // Bit 0 of the format string is the module closest to the finder, so the
  // accumulation has to run from the highest index down.
  const join = bits => bits.reduceRight((value, bit) => (value << 1) | bit, 0);
  assert.equal(join(primary), FORMAT_BITS, `version ${ver} format bits`);
  const mirror = [];
  for (let i = 0; i < 8; i++) mirror[i] = modules[8][size - 1 - i];
  for (let i = 8; i < 15; i++) mirror[i] = modules[size - 15 + i][8];
  assert.equal(join(mirror), FORMAT_BITS, `version ${ver} mirrored format bits`);
  assert.equal(modules[size - 8][8], 1, "the always-dark module must be set");
  if (SPEC[ver].align) {
    const c = SPEC[ver].align;
    for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++)
      assert.equal(modules[c + dy][c + dx], Math.max(Math.abs(dy), Math.abs(dx)) === 1 ? 0 : 1,
        `alignment at ${c},${c} offset ${dy},${dx}`);
  }
  return modules;
}

for (const ver of [1, 2, 3, 4]) {
  test(`version ${ver} keeps the function patterns intact`, () => assertGeometry(ver));
  test(`version ${ver} round-trips a full byte-mode payload`, () => {
    assert.equal(decodePayload(ver, matrix("z".repeat(SPEC[ver].bytes))), "z".repeat(SPEC[ver].bytes));
  });
}

test("the Reed-Solomon layer matches the published version 1-M example", () => {
  // The worked example for "Hello, world!" carries the generator polynomial's
  // decimal coefficients and its ten parity bytes, so both halves are pinned.
  assert.deepEqual(qr.run("JSON.stringify(qrDivisor(10))"),
    JSON.stringify([216, 194, 159, 111, 199, 94, 95, 113, 157, 193]));
  const data = [32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17];
  assert.deepEqual(qr.run(`JSON.stringify(qrRemainder(${JSON.stringify(data)}, qrDivisor(10)))`),
    JSON.stringify([196, 35, 39, 119, 235, 215, 231, 226, 93, 23]));
});

test("every payload decodes back out of the matrix it produced", () => {
  for (const text of [
    "", "1", "123456", "http://localhost:7801/", "https://hifihub.local:8443/?pair=123456",
    "https://音乐房.local:8443/?pair=123456", "z".repeat(15), "z".repeat(26), "z".repeat(27),
    "z".repeat(42), "z".repeat(43), "z".repeat(62)
  ]) {
    const m = matrix(text);
    assert.ok(m, text.length + " bytes must fit");
    const ver = versionOf(m.size);
    assert.ok(ver, "size " + m.size + " is not a supported version");
    assert.equal(decodePayload(ver, m), text, JSON.stringify(text));
  }
});

test("version selection follows the UTF-8 byte length, not the character count", () => {
  for (const [text, size] of [
    ["a".repeat(14), 21], ["a".repeat(15), 25], ["a".repeat(27), 29], ["a".repeat(43), 33],
    ["一".repeat(7), 25], ["一".repeat(14), 29], ["🙂".repeat(10), 29]
  ]) assert.equal(matrix(text).size, size, JSON.stringify(text));
});

test("anything beyond version 4 byte capacity yields no code", () => {
  assert.equal(matrix("z".repeat(63)), null);
  assert.equal(matrix("z".repeat(200)), null);
  assert.equal(qr.run(`qrSVG(${JSON.stringify("z".repeat(63))})`), "");
});

/* ---------- the SVG surface ---------- */
test("qrSVG renders exactly the dark modules plus the requested quiet zone", () => {
  const text = "https://hifihub.local:8443/?pair=123456";
  const { size, modules } = matrix(text);
  const svg = qr.run(`qrSVG(${JSON.stringify(text)})`);
  assert.match(svg, /^<svg class="qr-svg" viewBox="-2 -2 /, "the default quiet zone is two modules");
  assert.ok(svg.includes(`viewBox="-2 -2 ${size + 4} ${size + 4}"`), "the viewBox grows with the quiet zone");
  assert.match(svg, /shape-rendering="crispEdges"/);
  assert.match(svg, /aria-hidden="true" focusable="false"/);
  assert.match(svg, /fill="currentColor"/, "the code has to inherit the card palette");
  const dark = modules.flat().filter(v => v === 1).length;
  const cells = [...svg.matchAll(/M(\d+) (\d+)h1v1h-1z/g)];
  assert.equal(cells.length, dark, "one path cell per dark module");
  for (const cell of cells) assert.equal(modules[+cell[2]][+cell[1]], 1, `path cell ${cell[2]},${cell[1]} is not dark`);
  for (const [margin, view] of [[0, `viewBox="0 0 ${size} ${size}"`], [4, `viewBox="-4 -4 ${size + 8} ${size + 8}"`],
    [-1, `viewBox="0 0 ${size} ${size}"`], [undefined, `viewBox="-2 -2 ${size + 4} ${size + 4}"`]]) {
    assert.ok(qr.run(`qrSVG(${JSON.stringify(text)}, { margin: ${margin} })`).includes(view), `margin ${margin}`);
  }
});

test("encoding is deterministic and stays out of the console namespace", () => {
  const text = "https://192.168.1.20:8443/?pair=481920";
  const svg = qr.run(`qrSVG(${JSON.stringify(text)})`);
  assert.equal(qr.run(`qrSVG(${JSON.stringify(text)})`), svg, "the fixed mask must not drift between paints");
  assert.equal(load().run(`qrSVG(${JSON.stringify(text)})`), svg, "a fresh context encodes the same code");
  // The script surface is pinned: adding a top-level name means checking it
  // cannot shadow anything the console already owns. The scan assumes the encoder's
  // one-declarator-per-line style, which its header comment calls out.
  const names = [...fs.readFileSync(path.join(assets, "qrcode.js"), "utf8")
    .matchAll(/^(?:const|let|var|function)\s+([A-Za-z_$][\w$]*)/gm)].map(m => m[1]);
  assert.deepEqual([...names].sort(), ["QR_ALIGN", "QR_BYTES", "QR_EXP", "QR_LOG", "qrDivisor",
    "qrMatrix", "qrMul", "qrRemainder", "qrSVG", "qrUTF8"]);
  const others = fs.readdirSync(assets).filter(f => /\.(js|html)$/.test(f) && f !== "qrcode.js");
  for (const file of others) {
    const text = fs.readFileSync(path.join(assets, file), "utf8");
    for (const name of names)
      assert.equal(new RegExp("^(?:const|let|var|function)\\s+" + name + "\\b", "m").test(text), false,
        name + " collides with a declaration in " + file);
  }
});

/* ---------- the two shipped call sites ---------- */
test("both call sites survive a missing encoder and an oversized payload", () => {
  const gate = fs.readFileSync(path.join(assets, "play-access.js"), "utf8");
  const settings = fs.readFileSync(path.join(assets, "settings.js"), "utf8");
  for (const [name, source] of [["play-access.js", gate], ["settings.js", settings]]) {
    assert.match(source, /typeof qrSVG === "function"/, name + " must guard a missing encoder");
    assert.match(source, /qrSVG\(/, name + " must draw a code");
  }
  assert.match(gate, /\?pair=/, "the gate encodes a deep link, not the bare code");
  const html = fs.readFileSync(path.join(assets, "index.html"), "utf8");
  assert.match(html, /<script src="\/qrcode\.js"><\/script>/);
  assert.ok(html.indexOf('src="/qrcode.js"') < html.indexOf('src="/play-access.js"'), "the encoder loads before its consumer");
  assert.ok(html.indexOf('src="/qrcode.js"') < html.indexOf('src="/settings-kernel.js"'), "阶段 D2b-2: the encoder loads before the eager kernel, hence before the lazy console too");
});
