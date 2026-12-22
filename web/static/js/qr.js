// A small QR encoder: byte mode, error correction M, versions 1-10 (up to 213 bytes), best of the eight masks.
import { svg } from './dom.js';

// Per version: error-correction codewords per block, then [block count, data codewords per block] groups.
const BLOCKS = [
  null,
  [10, [1, 16]], [16, [1, 28]], [26, [1, 44]], [18, [2, 32]], [24, [2, 43]],
  [16, [4, 27]], [18, [4, 31]], [22, [2, 38], [2, 39]], [22, [3, 36], [2, 37]], [26, [4, 43], [1, 44]],
];
const ALIGN = [null, [], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]];

const dataCodewords = (v) => BLOCKS[v].slice(1).reduce((n, [c, d]) => n + c * d, 0);

/* ---------- Reed-Solomon over GF(256) ---------- */

const EXP = new Uint8Array(512);
const LOG = new Uint8Array(256);
for (let i = 0, x = 1; i < 255; i++) {
  EXP[i] = x;
  LOG[x] = i;
  x <<= 1;
  if (x & 0x100) x ^= 0x11d;
}
for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];

function generator(n) {
  let g = [1];
  for (let i = 0; i < n; i++) {
    const next = new Array(g.length + 1).fill(0);
    g.forEach((c, j) => {
      next[j] ^= c;
      next[j + 1] ^= c ? EXP[LOG[c] + i] : 0;
    });
    g = next;
  }
  return g;
}

function remainder(data, n) {
  const g = generator(n);
  const r = new Array(n).fill(0);
  for (const b of data) {
    const f = b ^ r.shift();
    r.push(0);
    if (f) for (let i = 0; i < n; i++) r[i] ^= EXP[LOG[g[i + 1]] + LOG[f]];
  }
  return r;
}

/* ---------- the data stream ---------- */

function codewords(bytes, v) {
  const bits = [];
  const put = (value, len) => { for (let i = len - 1; i >= 0; i--) bits.push((value >> i) & 1); };
  put(0b0100, 4);
  put(bytes.length, v < 10 ? 8 : 16);
  for (const b of bytes) put(b, 8);
  const total = dataCodewords(v) * 8;
  put(0, Math.min(4, total - bits.length));
  while (bits.length % 8) bits.push(0);
  const data = [];
  for (let i = 0; i < bits.length; i += 8) data.push(parseInt(bits.slice(i, i + 8).join(''), 2));
  for (let pad = 0xec; data.length < total / 8; pad ^= 0xec ^ 0x11) data.push(pad);

  const [ec, ...groups] = BLOCKS[v];
  const blocks = [];
  let at = 0;
  for (const [count, size] of groups) {
    for (let i = 0; i < count; i++, at += size) blocks.push(data.slice(at, at + size));
  }
  const checks = blocks.map((b) => remainder(b, ec));
  const out = [];
  for (let i = 0; i < Math.max(...blocks.map((b) => b.length)); i++) blocks.forEach((b) => { if (i < b.length) out.push(b[i]); });
  for (let i = 0; i < ec; i++) checks.forEach((c) => out.push(c[i]));
  return out;
}

/* ---------- the matrix ---------- */

function bch(value, poly, bitsLen) {
  let r = value << bitsLen;
  const top = (n) => 31 - Math.clz32(n);
  while (r && top(r) >= top(poly)) r ^= poly << (top(r) - top(poly));
  return (value << bitsLen) | r;
}

const MASKS = [
  (r, c) => (r + c) % 2 === 0,
  (r) => r % 2 === 0,
  (r, c) => c % 3 === 0,
  (r, c) => (r + c) % 3 === 0,
  (r, c) => (((r / 2) | 0) + ((c / 3) | 0)) % 2 === 0,
  (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
  (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
  (r, c) => ((((r + c) % 2) + ((r * c) % 3)) % 2) === 0,
];

function build(v, stream, mask) {
  const n = 17 + 4 * v;
  const m = Array.from({ length: n }, () => new Array(n).fill(false));
  const fixed = Array.from({ length: n }, () => new Array(n).fill(false));
  const set = (r, c, dark) => { m[r][c] = dark; fixed[r][c] = true; };

  const finder = (r0, c0) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const r = r0 + dr, c = c0 + dc;
        if (r < 0 || c < 0 || r >= n || c >= n) continue;
        const edge = dr === -1 || dr === 7 || dc === -1 || dc === 7;
        const dark = !edge && (dr === 0 || dr === 6 || dc === 0 || dc === 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
        set(r, c, dark);
      }
    }
  };
  finder(0, 0); finder(0, n - 7); finder(n - 7, 0);
  for (let i = 8; i < n - 8; i++) { set(6, i, i % 2 === 0); set(i, 6, i % 2 === 0); }
  const pos = ALIGN[v];
  for (const r0 of pos) {
    for (const c0 of pos) {
      if ((r0 === 6 && (c0 === 6 || c0 === n - 7)) || (c0 === 6 && r0 === n - 7)) continue;
      for (let dr = -2; dr <= 2; dr++) for (let dc = -2; dc <= 2; dc++) set(r0 + dr, c0 + dc, Math.max(Math.abs(dr), Math.abs(dc)) !== 1);
    }
  }
  set(n - 8, 8, true);

  // Format bits: level M is 00; the mask follows.
  const fmt = bch((0b00 << 3) | mask, 0b10100110111, 10) ^ 0x5412;
  for (let i = 0; i < 15; i++) {
    const dark = ((fmt >> i) & 1) === 1;
    const [r1, c1] = i < 6 ? [i, 8] : i < 8 ? [i + 1, 8] : i === 8 ? [8, 7] : [8, 14 - i];
    set(r1, c1, dark);
    set(i < 8 ? 8 : n - 15 + i, i < 8 ? n - 1 - i : 8, dark);
  }
  if (v >= 7) {
    const info = bch(v, 0b1111100100101, 12);
    for (let i = 0; i < 18; i++) {
      const dark = ((info >> i) & 1) === 1;
      const a = (i / 3) | 0, b = (i % 3) + n - 11;
      set(a, b, dark);
      set(b, a, dark);
    }
  }

  // Place the data zig-zag from the bottom right, two columns at a time.
  let bit = 0;
  for (let right = n - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right = 5;
    for (let i = 0; i < n; i++) {
      const r = up ? n - 1 - i : i;
      for (const c of [right, right - 1]) {
        if (fixed[r][c]) continue;
        const dark = bit < stream.length * 8 && ((stream[bit >> 3] >> (7 - (bit & 7))) & 1) === 1;
        bit++;
        m[r][c] = dark !== MASKS[mask](r, c);
      }
    }
  }
  return m;
}

function penalty(m) {
  const n = m.length;
  let p = 0;
  const runs = (get) => {
    for (let i = 0; i < n; i++) {
      let run = 1;
      for (let j = 1; j <= n; j++) {
        if (j < n && get(i, j) === get(i, j - 1)) run++;
        else { if (run >= 5) p += run - 2; run = 1; }
      }
    }
  };
  runs((r, c) => m[r][c]);
  runs((c, r) => m[r][c]);
  for (let r = 0; r < n - 1; r++) {
    for (let c = 0; c < n - 1; c++) if (m[r][c] === m[r][c + 1] && m[r][c] === m[r + 1][c] && m[r][c] === m[r + 1][c + 1]) p += 3;
  }
  const pat = [true, false, true, true, true, false, true, false, false, false, false];
  const at = (get, i, j, rev) => pat.every((x, k) => get(i, j + k) === (rev ? pat[10 - k] : x));
  for (let i = 0; i < n; i++) {
    for (let j = 0; j + 11 <= n; j++) {
      for (const rev of [false, true]) {
        if (at((a, b) => m[a][b], i, j, rev)) p += 40;
        if (at((a, b) => m[b][a], i, j, rev)) p += 40;
      }
    }
  }
  const dark = m.flat().filter(Boolean).length;
  return p + 10 * Math.floor(Math.abs((dark * 100) / (n * n) - 50) / 5);
}

// Returns the module matrix (true is dark) for text, or throws when it will not fit.
export function encode(text) {
  const bytes = Array.from(new TextEncoder().encode(String(text)));
  let v = 1;
  while (v <= 10 && bytes.length + (v < 10 ? 2 : 3) > dataCodewords(v)) v++;
  if (v > 10) throw new Error('Too long for a QR code');
  const stream = codewords(bytes, v);
  let best = null, bestScore = Infinity;
  for (let mask = 0; mask < 8; mask++) {
    const m = build(v, stream, mask);
    const s = penalty(m);
    if (s < bestScore) { best = m; bestScore = s; }
  }
  return best;
}

// An SVG of the code with the four-module quiet zone; one path keeps it light.
export function qrSvg(text, label) {
  const m = encode(text);
  const n = m.length, q = 4;
  let d = '';
  m.forEach((row, r) => row.forEach((dark, c) => { if (dark) d += `M${c + q} ${r + q}h1v1h-1z`; }));
  return svg('svg', { class: 'qr', viewBox: `0 0 ${n + 2 * q} ${n + 2 * q}`, role: 'img', 'aria-label': label || 'QR code', 'shape-rendering': 'crispEdges', width: '176', height: '176' },
    svg('rect', { width: n + 2 * q, height: n + 2 * q, fill: '#fff' }),
    svg('path', { d, fill: '#000' }));
}
