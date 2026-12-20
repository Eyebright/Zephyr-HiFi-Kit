"use strict";
/* qrcode.js — vendored, public-domain QR encoder (byte mode, EC level M,
   versions 1..4, fixed mask 0). Written for this project from the algorithm in
   ISO/IEC 18004 so the pairing gate and the connect-info card can print
   scannable codes with zero runtime dependencies. Longer payloads return ""
   and the caller hides the image; only console URLs flow through here. */

const QR_BYTES = {
  // version -> [byte-mode capacity, data codewords, blocks, EC codewords per block]
  1: [14, 16, 1, 10],
  2: [26, 28, 1, 16],
  3: [42, 44, 2, 13],
  4: [62, 64, 4, 9]
};
const QR_ALIGN = { 2: [6, 18], 3: [6, 22], 4: [6, 26] };

function qrUTF8(str) {
  const out = [];
  for (const ch of String(str)) {
    const cp = ch.codePointAt(0);
    if (cp < 0x80) out.push(cp);
    else if (cp < 0x800) out.push(0xc0 | (cp >> 6), 0x80 | (cp & 63));
    else if (cp < 0x10000) out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 63), 0x80 | (cp & 63));
    else out.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 63), 0x80 | ((cp >> 6) & 63), 0x80 | (cp & 63));
  }
  return out;
}

// GF(256) log/exp tables with the QR field polynomial x^8+x^4+x^3+x^2+1.
// One declarator per line: the surface scan in qrcode.test.cjs reads these names.
const QR_EXP = new Array(512);
const QR_LOG = new Array(256);
(function qrInitField() {
  let x = 1;
  for (let i = 0; i < 255; i++) { QR_EXP[i] = x; QR_LOG[x] = i; x <<= 1; if (x & 0x100) x ^= 0x11d; }
  for (let i = 255; i < 512; i++) QR_EXP[i] = QR_EXP[i - 255];
})();
function qrMul(a, b) { return a && b ? QR_EXP[QR_LOG[a] + QR_LOG[b]] : 0; }

function qrDivisor(degree) {
  const r = new Array(degree).fill(0);
  r[degree - 1] = 1;
  let root = 1;
  for (let i = 0; i < degree; i++) {
    for (let j = 0; j < degree; j++) {
      r[j] = qrMul(r[j], root);
      if (j + 1 < degree) r[j] ^= r[j + 1];
    }
    root = qrMul(root, 2);
  }
  return r;
}
function qrRemainder(data, divisor) {
  const rem = new Array(divisor.length).fill(0);
  for (const b of data) {
    const factor = rem[0] ^ b;
    rem.shift(); rem.push(0);
    for (let i = 0; i < rem.length; i++) rem[i] ^= qrMul(divisor[i], factor);
  }
  return rem;
}

// Returns {size, modules[y][x] (0|1)} or null when the payload is too long.
function qrMatrix(text) {
  const data = qrUTF8(text);
  let ver = 0;
  for (let v = 1; v <= 4; v++) if (data.length <= QR_BYTES[v][0]) { ver = v; break; }
  if (!ver) return null;
  const [, totalData, blocks, ecLen] = QR_BYTES[ver];
  const bits = [];
  const push = (val, len) => { for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1); };
  push(4, 4); push(data.length, 8);
  data.forEach(b => push(b, 8));
  push(0, Math.min(4, totalData * 8 - bits.length));
  while (bits.length % 8) bits.push(0);
  const codewords = [];
  for (let i = 0; i < bits.length; i += 8) codewords.push(bits.slice(i, i + 8).reduce((a, b) => (a << 1) | b, 0));
  // Pad codewords alternate 0xEC, 0x11 from the first pad slot — not from whatever
  // the data length happens to be, or an odd payload would start the run with 0x11.
  let pad = 0;
  while (codewords.length < totalData) { pad++; codewords.push(pad % 2 ? 0xec : 0x11); }
  const per = totalData / blocks, divisor = qrDivisor(ecLen);
  const dataBlocks = [], ecBlocks = [];
  for (let b = 0; b < blocks; b++) {
    const chunk = codewords.slice(b * per, (b + 1) * per);
    dataBlocks.push(chunk); ecBlocks.push(qrRemainder(chunk, divisor));
  }
  const all = [];
  for (let i = 0; i < per; i++) for (const blk of dataBlocks) all.push(blk[i]);
  for (let i = 0; i < ecLen; i++) for (const blk of ecBlocks) all.push(blk[i]);

  const size = ver * 4 + 17;
  const mod = Array.from({ length: size }, () => new Array(size).fill(0));
  const fn = Array.from({ length: size }, () => new Array(size).fill(false));
  const setFn = (x, y, dark) => {
    if (x >= 0 && y >= 0 && x < size && y < size) { mod[y][x] = dark ? 1 : 0; fn[y][x] = true; }
  };
  const finder = (cx, cy) => {
    for (let dy = -4; dy <= 4; dy++) for (let dx = -4; dx <= 4; dx++) {
      const dist = Math.max(Math.abs(dx), Math.abs(dy));
      setFn(cx + dx, cy + dy, dist !== 2 && dist !== 4);
    }
  };
  // Timing before finders: the full-length row/column crosses every finder ring at
  // (6,1), (1,6) and their mirrors, and the alternating value there disagrees with
  // the outer dark ring. Drawing the finders last lets them win those cells.
  for (let i = 0; i < size; i++) { setFn(6, i, i % 2 === 0); setFn(i, 6, i % 2 === 0); }
  finder(3, 3); finder(size - 4, 3); finder(3, size - 4);
  if (ver >= 2) for (const cy of QR_ALIGN[ver]) for (const cx of QR_ALIGN[ver]) {
    if ((cx === 6 && cy === 6) || (cx === 6 && cy === size - 7) || (cx === size - 7 && cy === 6)) continue;
    for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++) setFn(cx + dx, cy + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1);
  }
  // Format info: EC level M is 00, fixed mask 0 -> data bits 0b00000, then BCH(15,5) and the 0x5412 mask.
  const fdata = 0;
  let frem = fdata;
  for (let i = 0; i < 10; i++) frem = (frem << 1) ^ ((frem >>> 9) * 0x537);
  const fbits = ((fdata << 10) | frem) ^ 0x5412;
  const bit = (val, i) => ((val >>> i) & 1) === 1;
  for (let i = 0; i <= 5; i++) setFn(8, i, bit(fbits, i));
  setFn(8, 7, bit(fbits, 6));
  setFn(8, 8, bit(fbits, 7));
  setFn(7, 8, bit(fbits, 8));
  for (let i = 9; i < 15; i++) setFn(14 - i, 8, bit(fbits, i));
  for (let i = 0; i < 8; i++) setFn(size - 1 - i, 8, bit(fbits, i));
  for (let i = 8; i < 15; i++) setFn(8, size - 15 + i, bit(fbits, i));
  setFn(8, size - 8, true);

  const totalBits = all.length * 8;
  let idx = 0;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < size; vert++) for (let j = 0; j < 2; j++) {
      const x = right - j, upward = ((right + 1) & 2) === 0, y = upward ? size - 1 - vert : vert;
      if (!fn[y][x] && idx < totalBits) { mod[y][x] = bit(all[idx >>> 3], 7 - (idx & 7)) ? 1 : 0; idx++; }
    }
  }
  // Mask 0 applies to the data area only: (row + col) % 2 == 0 inverts.
  for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) if (!fn[y][x] && (y + x) % 2 === 0) mod[y][x] ^= 1;
  return { size, modules: mod };
}

// SVG string for embedding; fill="currentColor" keeps it on the card palette.
function qrSVG(text, opts) {
  const m = qrMatrix(text);
  if (!m) return "";
  const q = opts && typeof opts.margin === "number" ? Math.max(0, opts.margin) : 2;
  const n = m.size;
  let d = "";
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (m.modules[y][x]) d += "M" + x + " " + y + "h1v1h-1z";
  return '<svg class="qr-svg" viewBox="' + (-q) + " " + (-q) + " " + (n + q * 2) + " " + (n + q * 2) + '" shape-rendering="crispEdges" aria-hidden="true" focusable="false"><path d="' + d + '" fill="currentColor"/></svg>';
}
