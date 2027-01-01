#!/usr/bin/env node
// README 示意渲染图生成器：不拍真实界面截图，按双主题色板用代码画出工作台示意图。
// 输出 docs/screenshots/ui-{light,dark}.png（2880×1920，逻辑 1440×960 的 2× 超采样）。
// 色源唯一：web/src/styles/tokens.css 的 --tree-*（浅 :root / 深 html[data-theme="dark"]）
// 与 ./brand-grid.mjs 的品牌像素字标；像素树／草方块造型照 PixelTree.tsx / PixelBlock.tsx。
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { encodePNG } from "./gen-icons.mjs";
import { PALETTE, wordmarkCells } from "./brand-grid.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const OUT = join(ROOT, "docs", "screenshots");

const LW = 1440; // logical width
const LH = 960; // logical height
const K = 2; // supersample factor

/* ------------------------------------------------------------------ tokens */

function parseVars(block) {
  const out = {};
  for (const m of block.matchAll(/(--tree-[\w-]+)\s*:\s*([^;]+);/g)) out[m[1]] = m[2].trim();
  return out;
}

function resolveVars(map) {
  const out = { ...map };
  for (const k of Object.keys(out)) {
    let v = out[k];
    for (let i = 0; i < 4 && v.startsWith("var("); i++) {
      const name = v.slice(4, v.indexOf(")")).trim();
      if (out[name] === undefined) break;
      v = out[name];
    }
    out[k] = v;
  }
  return out;
}

function loadTokens() {
  const css = readFileSync(join(ROOT, "web", "src", "styles", "tokens.css"), "utf8");
  const root = parseVars(css.match(/:root\s*\{([\s\S]*?)\n\}/)[1]);
  const dark = { ...root, ...parseVars(css.match(/html\[data-theme="dark"\]\s*\{([\s\S]*?)\n\}/)[1]) };
  return { light: resolveVars(root), dark: resolveVars(dark) };
}

const TOKENS = loadTokens();
const color = (t, name) => {
  const v = t[name];
  if (!v || !/^#[0-9a-fA-F]{3,8}$/.test(v)) throw new Error(`token ${name} 不是 hex: ${v}`);
  return v;
};

/* ------------------------------------------------------------------ canvas */

function parseHex(hex) {
  const h = hex.slice(1);
  if (h.length === 3) return [parseInt(h[0] + h[0], 16), parseInt(h[1] + h[1], 16), parseInt(h[2] + h[2], 16)];
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)];
}

class Bitmap {
  constructor(w, h) {
    this.w = w;
    this.h = h;
    this.buf = Buffer.alloc(w * h * 4);
    this.hexCache = new Map();
  }

  rgb(hex) {
    let v = this.hexCache.get(hex);
    if (!v) {
      v = parseHex(hex);
      this.hexCache.set(hex, v);
    }
    return v;
  }

  // source-over 合成一个设备像素
  blend(x, y, hex, a) {
    if (x < 0 || y < 0 || x >= this.w || y >= this.h || a <= 0) return;
    const [r, g, b] = this.rgb(hex);
    const i = (y * this.w + x) * 4;
    const da = this.buf[i + 3] / 255;
    const oa = a + da * (1 - a);
    if (oa <= 0) return;
    this.buf[i] = Math.round((r * a + this.buf[i] * da * (1 - a)) / oa);
    this.buf[i + 1] = Math.round((g * a + this.buf[i + 1] * da * (1 - a)) / oa);
    this.buf[i + 2] = Math.round((b * a + this.buf[i + 2] * da * (1 - a)) / oa);
    this.buf[i + 3] = Math.round(oa * 255);
  }

  // 逻辑坐标 → 设备像素；所有坐标函数都过这里
  rect(lx, ly, lw, lh, hex, alpha = 1) {
    const x0 = Math.round(lx * K), y0 = Math.round(ly * K);
    const x1 = Math.round((lx + lw) * K), y1 = Math.round((ly + lh) * K);
    for (let y = y0; y < y1; y++) for (let x = x0; x < x1; x++) this.blend(x, y, hex, alpha);
  }

  // 圆角矩形：SDF 覆盖率抗锯齿（像素中心采样）
  round(lx, ly, lw, lh, lr, { fill = null, stroke = null, sw = 1 } = {}) {
    const bx = lx * K, by = ly * K, bw = lw * K, bh = lh * K, r = Math.min(lr * K, bw / 2, bh / 2);
    const t = sw * K;
    const x0 = Math.floor(bx - 1), y0 = Math.floor(by - 1);
    const x1 = Math.ceil(bx + bw + 1), y1 = Math.ceil(by + bh + 1);
    const cx = bx + bw / 2, cy = by + bh / 2;
    const hx = bw / 2 - r, hy = bh / 2 - r;
    const clamp01 = (v) => (v < 0 ? 0 : v > 1 ? 1 : v);
    for (let y = y0; y < y1; y++) {
      const py = y + 0.5 - cy;
      const qy = Math.abs(py) - hy;
      for (let x = x0; x < x1; x++) {
        const px = x + 0.5 - cx;
        const qx = Math.abs(px) - hx;
        const d = Math.hypot(Math.max(qx, 0), Math.max(qy, 0)) + Math.min(Math.max(qx, qy), 0) - r;
        const cov = clamp01(0.5 - d);
        if (cov <= 0) continue;
        if (fill) this.blend(x, y, fill, cov);
        if (stroke) {
          const ring = clamp01(0.5 - Math.max(d + t, -d));
          if (ring > 0) this.blend(x, y, stroke, ring);
        }
      }
    }
  }

  png() {
    return encodePNG(this.w, this.h, this.buf);
  }
}

/* -------------------------------------------------------------------- font */

// 5×7 点阵字库：只收本图用到字符（缺字直接抛错）。
const FONT = {
  " ": [".....", ".....", ".....", ".....", ".....", ".....", "....."],
  A: [".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"],
  B: ["####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."],
  C: [".####", "#....", "#....", "#....", "#....", "#....", ".####"],
  D: ["####.", "#...#", "#...#", "#...#", "#...#", "#...#", "####."],
  E: ["#####", "#....", "#....", "####.", "#....", "#....", "#####"],
  F: ["#####", "#....", "#....", "####.", "#....", "#....", "#...."],
  G: [".####", "#....", "#....", "#.###", "#...#", "#...#", ".####"],
  H: ["#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"],
  I: [".###.", "..#..", "..#..", "..#..", "..#..", "..#..", ".###."],
  J: ["..###", "...#.", "...#.", "...#.", "...#.", "#..#.", ".##.."],
  K: ["#...#", "#..#.", "#.#..", "##...", "#.#..", "#..#.", "#...#"],
  L: ["#....", "#....", "#....", "#....", "#....", "#....", "#####"],
  M: ["#...#", "##.##", "#.#.#", "#.#.#", "#...#", "#...#", "#...#"],
  N: ["#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#", "#...#"],
  O: [".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."],
  P: ["####.", "#...#", "#...#", "####.", "#....", "#....", "#...."],
  Q: [".###.", "#...#", "#...#", "#...#", "#.#.#", "#..#.", ".##.#"],
  R: ["####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"],
  S: [".####", "#....", "#....", ".###.", "....#", "....#", "####."],
  T: ["#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."],
  U: ["#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."],
  V: ["#...#", "#...#", "#...#", "#...#", "#...#", ".#.#.", "..#.."],
  W: ["#...#", "#...#", "#...#", "#.#.#", "#.#.#", "##.##", "#...#"],
  X: ["#...#", "#...#", ".#.#.", "..#..", ".#.#.", "#...#", "#...#"],
  Y: ["#...#", "#...#", ".#.#.", "..#..", "..#..", "..#..", "..#.."],
  Z: ["#####", "....#", "...#.", "..#..", ".#...", "#....", "#####"],
  a: [".....", ".....", ".###.", "....#", ".####", "#...#", ".####"],
  b: ["#....", "#....", "####.", "#...#", "#...#", "#...#", "####."],
  c: [".....", ".....", ".####", "#....", "#....", "#....", ".####"],
  d: ["....#", "....#", ".####", "#...#", "#...#", "#...#", ".####"],
  e: [".....", ".....", ".###.", "#...#", "#####", "#....", ".###."],
  f: ["..###", ".#...", ".#...", "####.", ".#...", ".#...", ".#..."],
  g: [".....", ".####", "#...#", "#...#", "#...#", ".####", "....#"],
  h: ["#....", "#....", "####.", "#...#", "#...#", "#...#", "#...#"],
  i: ["..#..", ".....", "..#..", "..#..", "..#..", "..#..", "..#.."],
  j: ["..#..", ".....", "..#..", "..#..", "..#..", "#.#..", ".#..."],
  k: ["#....", "#....", "#..#.", "#.#..", "##...", "#.#..", "#..#."],
  l: [".#...", ".#...", ".#...", ".#...", ".#...", ".#...", "..#.."],
  m: [".....", ".....", "##.#.", "#.#.#", "#.#.#", "#.#.#", "#.#.#"],
  n: [".....", ".....", "####.", "#...#", "#...#", "#...#", "#...#"],
  o: [".....", ".....", ".###.", "#...#", "#...#", "#...#", ".###."],
  p: ["#....", "#....", "####.", "#...#", "#...#", "####.", "#...."],
  q: ["....#", "....#", ".####", "#...#", "#...#", ".####", "....#"],
  r: [".....", ".....", "#.##.", "##..#", "#....", "#....", "#...."],
  s: [".....", ".....", ".####", "#....", ".###.", "....#", "####."],
  t: [".#...", ".#...", "####.", ".#...", ".#...", ".#..#", "..##."],
  u: [".....", ".....", "#...#", "#...#", "#...#", "#...#", ".###."],
  v: [".....", ".....", "#...#", "#...#", "#...#", ".#.#.", "..#.."],
  w: [".....", ".....", "#...#", "#...#", "#.#.#", "#.#.#", ".#.#."],
  x: [".....", ".....", "#...#", ".#.#.", "..#..", ".#.#.", "#...#"],
  y: [".....", "#...#", "#...#", "#...#", ".####", "....#", ".###."],
  z: [".....", ".....", "#####", "...#.", "..#..", ".#...", "#####"],
  0: [".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."],
  1: ["..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."],
  2: [".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"],
  3: ["####.", "....#", "....#", ".###.", "....#", "....#", "####."],
  4: ["...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."],
  5: ["#####", "#....", "####.", "....#", "....#", "#...#", ".###."],
  6: ["..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."],
  7: ["#####", "....#", "...#.", "..#..", "..#..", "..#..", "..#.."],
  8: [".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."],
  9: [".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."],
  ".": [".....", ".....", ".....", ".....", ".....", ".##..", ".##.."],
  ",": [".....", ".....", ".....", ".....", ".##..", ".##..", "..#.."],
  ":": [".....", ".##..", ".##..", ".....", ".##..", ".##..", "....."],
  ";": [".....", ".##..", ".##..", ".....", ".##..", ".##..", "..#.."],
  "/": ["....#", "....#", "...#.", "..#..", ".#...", "#....", "#...."],
  "\\": ["#....", "#....", ".#...", "..#..", "...#.", "....#", "....#"],
  "-": [".....", ".....", ".....", "#####", ".....", ".....", "....."],
  _: [".....", ".....", ".....", ".....", ".....", ".....", "#####"],
  "+": [".....", "..#..", "..#..", "#####", "..#..", "..#..", "....."],
  "=": [".....", ".....", "#####", ".....", "#####", ".....", "....."],
  "(": ["...#.", "..#..", ".#...", ".#...", ".#...", "..#..", "...#."],
  ")": [".#...", "..#..", "...#.", "...#.", "...#.", "..#..", ".#..."],
  "[": [".###.", ".#...", ".#...", ".#...", ".#...", ".#...", ".###."],
  "]": [".###.", "...#.", "...#.", "...#.", "...#.", "...#.", ".###."],
  "{": ["...#.", "..#..", ".#...", "#....", ".#...", "..#..", "...#."],
  "}": [".#...", "..#..", "...#.", "....#", "...#.", "..#..", ".#..."],
  "!": ["..#..", "..#..", "..#..", "..#..", "..#..", ".....", "..#.."],
  "?": [".###.", "#...#", "....#", "...#.", "..#..", ".....", "..#.."],
  "<": ["...#.", "..#..", ".#...", "#....", ".#...", "..#..", "...#."],
  ">": [".#...", "..#..", "...#.", "....#", "...#.", "..#..", ".#..."],
  "|": ["..#..", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."],
  "#": [".#.#.", ".#.#.", "#####", ".#.#.", "#####", ".#.#.", ".#.#."],
  "*": [".....", "#.#.#", ".###.", "#####", ".###.", "#.#.#", "....."],
  "'": ["..#..", "..#..", "..#..", ".....", ".....", ".....", "....."],
  '"': [".#.#.", ".#.#.", ".....", ".....", ".....", ".....", "....."],
  "%": ["##...", "##..#", "...#.", "..#..", ".#...", "#..##", "...##"],
  "$": ["..#..", ".####", "#.#..", ".###.", "..#.#", "####.", "..#.."],
  "&": [".##..", "#..#.", "#.#..", ".#...", "#.#.#", "#..#.", ".##.#"],
  "@": [".###.", "#...#", "#.###", "#.#.#", "#.###", "#....", ".###."],
  "^": ["..#..", ".#.#.", "#...#", ".....", ".....", ".....", "....."],
  "·": [".....", ".....", ".....", "..#..", ".....", ".....", "....."],
  "•": [".....", ".....", ".###.", ".###.", ".###.", ".....", "....."],
  "▸": [".#...", "..#..", "...#.", "....#", "...#.", "..#..", ".#..."],
  "›": [".....", ".#...", "..#..", "...#.", "..#..", ".#...", "....."],
  "↑": ["..#..", ".###.", "#.#.#", "..#..", "..#..", "..#..", "..#.."],
  "↓": ["..#..", "..#..", "..#..", "..#..", "#.#.#", ".###.", "..#.."],
  "—": [".....", ".....", ".....", "#####", ".....", ".....", "....."],
  "√": ["....#", "...#.", "#.#..", ".#...", ".....", ".....", "....."],
};

const FONT_H = 7;
const glyph = (ch) => {
  const g = FONT[ch];
  if (!g) throw new Error(`点阵字库缺字符: ${JSON.stringify(ch)}`);
  return g;
};

// 文字宽度（逻辑 px）：末字不带 1 格字距
function textW(str, scale) {
  return (str.length * 6 - 1) * scale;
}

function drawText(bmp, str, x, y, scale, hex, alpha = 1) {
  let cursor = x;
  for (const ch of str) {
    const g = glyph(ch);
    for (let ry = 0; ry < FONT_H; ry++) {
      for (let rx = 0; rx < 5; rx++) {
        if (g[ry][rx] !== "#") continue;
        bmp.rect(cursor + rx * scale, y + ry * scale, scale, scale, hex, alpha);
      }
    }
    cursor += 6 * scale;
  }
  return cursor;
}

function drawTextRight(bmp, str, right, y, scale, hex, alpha = 1) {
  const w = textW(str, scale);
  drawText(bmp, str, right - w, y, scale, hex, alpha);
  return right - w;
}

function drawTextCenter(bmp, str, cx, y, scale, hex, alpha = 1) {
  drawText(bmp, str, cx - textW(str, scale) / 2, y, scale, hex, alpha);
}

function assertFits(str, x, maxRight, scale) {
  const w = textW(str, scale);
  if (x + w > maxRight) throw new Error(`文字溢出: ${JSON.stringify(str)} ${x}+${w} > ${maxRight}`);
}

/* ------------------------------------------------------------- pixel assets */

// PixelTree.tsx / PixelBlock.tsx 的造型移植：hash 抖动、左上受光、轮廓压暗、挂果/光秃。
function hash(x, y, seed) {
  let n = Math.imul(x, 73856093) ^ Math.imul(y, 19349663) ^ Math.imul(seed, 83492791);
  n ^= n >>> 13;
  n = Math.imul(n, 1274126177);
  n ^= n >>> 16;
  return (n >>> 0) / 4294967295;
}

const TREE_MASKS = {
  sprout: {
    trunkTop: 6, seed: 11, fruit: [[2, 2], [5, 3], [3, 5]],
    rows: ["........", "...##...", "..####..", ".#####..", "..####..", "...##...", "....#...", "....#..."],
  },
  sapling: {
    trunkTop: 8, seed: 22, fruit: [[2, 3], [6, 4], [4, 6]],
    rows: [
      "...###....", "..#####...", ".#######..", ".###.###..", "#########.",
      ".###.###..", ".#######..", "..#####...", "....#.....", "....#.....", "....#.....",
    ],
  },
  oak: {
    trunkTop: 12, seed: 33, fruit: [[5, 4], [10, 6], [7, 9]],
    rows: [
      ".......##.......", "......####......", ".....######.....", "....########....",
      "....########....", "...##########...", "...##########...", "...##########...",
      "....########....", "....########....", ".....######.....", "......####......",
      ".......##.......", ".......##.......", ".......##.......", ".......##.......",
    ],
  },
};

function treeCells(kind, state, t) {
  const { rows, trunkTop, fruit, seed } = TREE_MASKS[kind];
  const h = rows.length;
  const w = rows[0].length;
  const solid = (x, y) => rows[y] !== undefined && rows[y][x] === "#";
  const span = new Map();
  for (let y = trunkTop; y < h; y++) {
    let min = -1, max = -1;
    for (let x = 0; x < w; x++) {
      if (!solid(x, y)) continue;
      if (min < 0) min = x;
      max = x;
    }
    if (min >= 0) span.set(y, { min, max });
  }
  const leafFill = (x, y) => {
    const r = hash(x, y, seed);
    const lit = (1 - x / w) * 0.45 + (1 - y / trunkTop) * 0.35;
    const edge = !solid(x - 1, y) || !solid(x + 1, y) || !solid(x, y - 1) || !solid(x, y + 1);
    if (edge && r < 0.75) return t["--tree-px-leaf-lo"];
    if (r < 0.18 + lit * 0.1) return t["--tree-px-leaf-lo"];
    if (r > 0.86 - lit * 0.22) return t["--tree-px-leaf-hi"];
    return t["--tree-px-leaf"];
  };
  const woodFill = (x, y) => {
    const s = span.get(y);
    if (!s || s.min === s.max) return t["--tree-px-wood"];
    if (x === s.min) return t["--tree-px-wood-hi"];
    if (x === s.max) return t["--tree-px-wood-lo"];
    return t["--tree-px-wood"];
  };
  const px = [];
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      if (!solid(x, y)) continue;
      const isTrunk = y >= trunkTop;
      if (state === "bare" && !isTrunk && y < trunkTop - 2) continue;
      px.push({ x, y, fill: isTrunk || state === "bare" ? woodFill(x, y) : leafFill(x, y) });
    }
  }
  if (state === "fruit") for (const [x, y] of fruit) px.push({ x, y, fill: t["--tree-status-warn"] });
  return { w, h, px };
}

function drawTree(bmp, kind, state, ox, oy, scale, t) {
  const { px } = treeCells(kind, state, t);
  for (const p of px) bmp.rect(ox + p.x * scale, oy + p.y * scale, scale, scale, p.fill);
}

function grassCells(t) {
  const rects = [];
  for (let y = 0; y < 9; y++) {
    for (let x = 0; x < 12; x++) {
      let fill;
      if (y < 2) {
        const gh = hash(x, y, 5);
        fill = gh < 0.25 ? t["--tree-px-grass-lo"] : gh > 0.75 ? t["--tree-px-grass-hi"] : t["--tree-px-grass"];
      } else {
        const h = hash(x, y, 9);
        fill = h < 0.22 ? t["--tree-px-dirt-lo"] : h > 0.82 ? t["--tree-px-dirt-hi"] : t["--tree-px-dirt"];
      }
      rects.push({ x, y, fill });
    }
  }
  return rects;
}

function drawGrass(bmp, ox, oy, scale, t) {
  for (const p of grassCells(t)) bmp.rect(ox + p.x * scale, oy + p.y * scale, scale, scale, p.fill);
}

/* ------------------------------------------------------------------- layout */

const SIDEBAR_W = 260;
const TABBAR_H = 34;
const STATUSBAR_H = 36;

function drawTheme(themeName) {
  const raw = TOKENS[themeName];
  const t = raw;
  const c = (name) => color(t, name);
  const bmp = new Bitmap(LW * K, LH * K);
  bmp.rect(0, 0, LW, LH, c("--tree-bg-base"));

  const bodyH = LH - STATUSBAR_H;
  const streamX = 420;
  const streamW = 860;
  const streamR = streamX + streamW;

  /* ---------------- sidebar ---------------- */
  bmp.rect(0, 0, SIDEBAR_W, bodyH, c("--tree-bg-panel"));
  bmp.rect(SIDEBAR_W - 1, 0, 1, bodyH, c("--tree-border"));

  // brand row: oak + wordmark
  drawTree(bmp, "oak", "fruit", 14, 12, 2, t);
  const wm = wordmarkCells(themeName === "dark" ? PALETTE.dark.wordmark : PALETTE.light.wordmark, 0, 0, 1);
  for (const cell of wm) {
    bmp.rect(56 + cell.x * 2, 21 + cell.y * 2, 2, 2, cell.fill);
  }
  // collapse icon (three lines) at right
  for (let i = 0; i < 3; i++) bmp.round(228, 22 + i * 5, 14, 2, 1, { fill: c("--tree-text-dim") });

  // new buttons: ghost Branch on top, primary Thread below (2026-12-31 swap)
  bmp.round(12, 62, 236, 30, 6, { fill: null, stroke: c("--tree-border"), sw: 1 });
  drawTextCenter(bmp, "+ NEW BRANCH", 12 + 118, 70, 2, c("--tree-text-dim"));
  bmp.round(12, 100, 236, 34, 6, { fill: c("--tree-accent") });
  drawTextCenter(bmp, "+ NEW THREAD", 12 + 118, 109, 2, c("--tree-bg-panel"));

  const rowBranch = (y, label, count) => {
    drawGrass(bmp, 12, y + 7, 2, t);
    drawText(bmp, label, 44, y + 9, 2, c("--tree-text-primary"));
    drawTextRight(bmp, String(count), 246, y + 9, 2, c("--tree-text-dim"));
  };
  const rowThread = (y, label, kind, state, active) => {
    if (active) bmp.round(8, y, 244, 32, 6, { fill: c("--tree-bg-active"), stroke: c("--tree-accent-soft-border") });
    const scale = 1;
    const off = kind === "oak" ? 8 : kind === "sapling" ? 11 : 12;
    drawTree(bmp, kind, state, 26, y + off, scale, t);
    drawText(bmp, label, 50, y + 9, 2, active ? c("--tree-text-primary") : c("--tree-text-secondary"));
  };
  const rowSub = (y, label, kindLetter, kind, state) => {
    drawTree(bmp, "oak", state, 50, y + 6, 1, t);
    const end = drawText(bmp, label, 72, y + 7, 2, c("--tree-text-secondary"));
    bmp.round(end + 6, y + 5, 16, 18, 4, { fill: c("--tree-badge-bg") });
    drawTextCenter(bmp, kindLetter, end + 6 + 8, y + 7, 2, c("--tree-text-dim"));
  };

  // branch ledger
  rowBranch(142, "ledger", 2);
  bmp.rect(25, 178, 1, 148, c("--tree-border"));
  rowThread(174, "Silent refresh", "oak", "fruit", true);
  bmp.rect(51, 210, 1, 76, c("--tree-border"));
  rowSub(206, "Auth audit", "E", "explorer", "fruit");
  rowSub(234, "Ticket impl", "W", "worker", "fruit");
  rowSub(262, "Review diff", "R", "reviewer", "fruit");
  rowThread(296, "Pagination", "sapling", "normal", false);
  rowBranch(334, "docs-site", 1);
  rowThread(366, "Quickstart", "oak", "fruit", false);

  // sidebar dock: inbox chip + Super Tree entry (archived moved to Settings)
  bmp.rect(12, bodyH - 118, 236, 1, c("--tree-border"));
  bmp.round(12, bodyH - 108, 236, 30, 6, { fill: c("--tree-accent-soft-bg"), stroke: c("--tree-accent-soft-border") });
  drawText(bmp, "Inbox", 24, bodyH - 100, 2, c("--tree-accent"));
  bmp.round(216, bodyH - 102, 20, 18, 4, { fill: c("--tree-accent") });
  drawTextCenter(bmp, "2", 226, bodyH - 100, 2, c("--tree-bg-panel"));
  bmp.round(8, bodyH - 70, 244, 58, 8, { fill: c("--tree-accent-soft-bg"), stroke: c("--tree-accent-soft-border") });
  bmp.rect(8, bodyH - 14, 244, 2, c("--tree-px-grass"));
  drawTree(bmp, "oak", "fruit", 18, bodyH - 62, 3, t);
  drawText(bmp, "Super Tree", 76, bodyH - 60, 2, c("--tree-text-primary"));
  drawText(bmp, "manages all branches", 76, bodyH - 38, 1, c("--tree-text-dim"));

  /* ---------------- main: tab bar ---------------- */
  bmp.rect(SIDEBAR_W, 0, LW - SIDEBAR_W, TABBAR_H, c("--tree-bg-panel"));
  bmp.rect(SIDEBAR_W, TABBAR_H - 1, LW - SIDEBAR_W, 1, c("--tree-border"));

  drawText(bmp, "Thread", 284, 10, 2, c("--tree-text-primary"));
  bmp.rect(284, TABBAR_H - 2, textW("Thread", 2), 2, c("--tree-accent"));
  const gitX = drawText(bmp, "Git", 366, 10, 2, c("--tree-text-dim"));
  drawText(bmp, "+2", gitX + 2, 10, 2, c("--tree-status-ok"));
  drawText(bmp, "-1", gitX + 2 + textW("+2", 2) + 8, 10, 2, c("--tree-status-danger"));
  drawText(bmp, "Files", 470, 10, 2, c("--tree-text-dim"));
  drawText(bmp, "Terminal", 546, 10, 2, c("--tree-text-dim"));
  drawText(bmp, "+", 642, 10, 2, c("--tree-text-dim"));
  // right actions: panel toggle + fullscreen glyph boxes
  bmp.round(1388, 8, 18, 18, 4, { fill: null, stroke: c("--tree-border"), sw: 1 });
  bmp.rect(1395, 12, 1, 10, c("--tree-text-dim"));
  bmp.round(1414, 8, 18, 18, 4, { fill: null, stroke: c("--tree-border"), sw: 1 });
  bmp.rect(1418, 12, 4, 1, c("--tree-text-dim"));
  bmp.rect(1418, 12, 1, 4, c("--tree-text-dim"));
  bmp.rect(1427, 20, 4, 1, c("--tree-text-dim"));
  bmp.rect(1430, 20, 1, 4, c("--tree-text-dim"));

  /* ---------------- main: stream ---------------- */
  // h1 title
  const title = "Silent token refresh on expiry";
  assertFits(title, streamX, streamR, 4);
  drawText(bmp, title, streamX, 56, 4, c("--tree-text-primary"));
  // comments entry (unresolved count) at title row right
  bmp.round(streamR - 148, 52, 148, 26, 6, { fill: null, stroke: c("--tree-border"), sw: 1 });
  drawTextCenter(bmp, "Comments 2", streamR - 74, 58, 2, c("--tree-text-dim"));

  // user band
  bmp.round(streamX, 98, streamW, 62, 8, { fill: c("--tree-user-bg"), stroke: c("--tree-user-border") });
  const userLines = [
    "Token expiry kicks users back to login and drops",
    "their drafts. Make refresh silent, add a regression test.",
  ];
  userLines.forEach((l, i) => {
    assertFits(l, streamX + 16, streamR - 12, 2);
    drawText(bmp, l, streamX + 16, 110 + i * 18, 2, c("--tree-text-primary"));
  });

  // assistant text
  const aLines = [
    "Expiry lives in middleware.go:25 - a bare 401 with no",
    "refresh path. Spawning an explorer while I prepare the change.",
  ];
  aLines.forEach((l, i) => {
    assertFits(l, streamX, streamR, 2);
    drawText(bmp, l, streamX, 176 + i * 18, 2, c("--tree-text-primary"));
  });

  // toolrun card
  bmp.round(streamX, 220, 760, 124, 8, { fill: c("--tree-bg-panel"), stroke: c("--tree-border") });
  drawText(bmp, "▸", streamX + 12, 228, 2, c("--tree-text-dim"));
  drawText(bmp, "grep  ErrExpired|SessionTTL  in internal/auth", streamX + 30, 228, 2, c("--tree-text-dim"));
  bmp.round(streamX + 760 - 36, 226, 24, 18, 5, { fill: c("--tree-badge-bg") });
  drawTextCenter(bmp, "4", streamX + 760 - 36 + 12, 228, 2, c("--tree-text-dim"));
  bmp.round(streamX + 12, 252, 736, 80, 6, { fill: c("--tree-term-bg"), stroke: c("--tree-term-border") });
  const termLines = [
    [["$ ", c("--tree-term-prompt")], ["grep ", c("--tree-term-cmd")], ["-n ErrExpired internal/auth", c("--tree-term-dim")]],
    [["middleware.go:16  ErrExpired = errors.New(\"expired\")", c("--tree-term-fg")]],
    [["middleware.go:25  if time.Since(s.IssuedAt) > SessionTTL", c("--tree-term-fg")]],
    [["middleware.go:27    http.Error(w, ErrExpired, 401)", c("--tree-term-fg")]],
  ];
  termLines.forEach((segs, i) => {
    let x = streamX + 24;
    const y = 260 + i * 16;
    for (const [s, colr] of segs) {
      x = drawText(bmp, s, x, y, 2, colr);
      if (x > streamX + 12 + 736 - 8) throw new Error("terminal 行溢出");
    }
  });

  // reasoning card
  bmp.round(streamX, 356, 420, 30, 8, { fill: c("--tree-bg-panel"), stroke: c("--tree-border") });
  drawText(bmp, "▸ Thought · 142 chars", streamX + 14, 364, 2, c("--tree-text-dim"));

  // spawn card
  bmp.round(streamX, 398, 620, 32, 8, { fill: c("--tree-bg-panel"), stroke: c("--tree-border") });
  bmp.round(streamX + 16, 410, 8, 8, 4, { fill: c("--tree-status-ok") });
  const spawnEnd = drawText(bmp, "SubThread created: Auth audit (explorer)", streamX + 34, 407, 2, c("--tree-text-primary"));
  bmp.round(spawnEnd + 10, 405, 46, 18, 6, { fill: c("--tree-status-ok-bg") });
  drawTextCenter(bmp, "done", spawnEnd + 10 + 23, 407, 2, c("--tree-status-ok"));
  drawText(bmp, "›", spawnEnd + 68, 407, 2, c("--tree-text-dim"));

  // done card
  bmp.round(streamX, 442, 620, 32, 8, { fill: c("--tree-bg-panel"), stroke: c("--tree-border") });
  bmp.round(streamX + 16, 454, 8, 8, 4, { fill: c("--tree-status-ok") });
  const doneEnd = drawText(bmp, "th_102 (Auth audit) completed", streamX + 34, 451, 2, c("--tree-text-primary"));
  bmp.round(doneEnd + 10, 449, 46, 18, 6, { fill: c("--tree-status-ok-bg") });
  drawTextCenter(bmp, "done", doneEnd + 10 + 23, 451, 2, c("--tree-status-ok"));
  const btnX = doneEnd + 70;
  bmp.round(btnX, 448, 150, 20, 4, { fill: null, stroke: c("--tree-accent-soft-border"), sw: 1 });
  drawText(bmp, "view report", btnX + 8, 453, 2, c("--tree-accent"));

  // h2 + bullets
  drawText(bmp, "Changes", streamX, 494, 3, c("--tree-text-primary"));
  const bullets = [
    "middleware.go - expiry returns 200 and signs a ticket",
    "ticket.go - single-use ticket, locked per user",
    "middleware_test.go - TestExpiredTokenRefreshesSilently",
  ];
  bullets.forEach((l, i) => {
    const y = 532 + i * 26;
    drawText(bmp, "•", streamX, y, 2, c("--tree-text-dim"));
    assertFits(l, streamX + 18, streamR, 2);
    drawText(bmp, l, streamX + 18, y, 2, c("--tree-text-primary"));
  });

  // table
  const tblX = streamX, tblY = 614, tblW = 800, rowH = 28;
  bmp.round(tblX, tblY, tblW, rowH * 3, 6, { fill: c("--tree-bg-panel"), stroke: c("--tree-border") });
  bmp.rect(tblX + 1, tblY + rowH, tblW - 2, 1, c("--tree-border"));
  bmp.rect(tblX + 1, tblY + rowH * 2, tblW - 2, 1, c("--tree-border"));
  const cols = [tblX, tblX + 200, tblX + 470];
  bmp.rect(cols[1], tblY + 1, 1, rowH * 3 - 2, c("--tree-border"));
  bmp.rect(cols[2], tblY + 1, 1, rowH * 3 - 2, c("--tree-border"));
  const cells = [
    ["case", "before", "after"],
    ["token valid", "200", "200"],
    ["token expired", "401", "200 + ticket"],
  ];
  cells.forEach((row, ri) => {
    row.forEach((s, ci) => {
      const colr =
        ri === 0
          ? c("--tree-text-secondary")
          : ci === 1 && s === "401"
            ? c("--tree-status-danger")
            : ci === 2 && s.startsWith("200 +")
              ? c("--tree-status-ok")
              : c("--tree-text-primary");
      assertFits(s, cols[ci] + 12, ci === 2 ? tblX + tblW - 8 : cols[ci + 1] - 8, 2);
      drawText(bmp, s, cols[ci] + 12, tblY + ri * rowH + 7, 2, colr);
    });
  });

  // code block
  const codeX = streamX, codeY = 710, codeW = 700, codeH = 98;
  bmp.round(codeX, codeY, codeW, codeH, 6, { fill: c("--tree-code-block-bg"), stroke: c("--tree-border") });
  const codeLines = [
    [["if errors.Is(err, ErrExpired) {", c("--tree-text-primary")]],
    [["    w.Header().Set(\"X-Refresh-Ticket\", SignTicket(s))", c("--tree-text-secondary")]],
    [["    next.ServeHTTP(w, r.WithContext(ctx))", c("--tree-text-secondary")]],
    [["    return", c("--tree-text-secondary")]],
    [["}", c("--tree-text-primary")]],
  ];
  codeLines.forEach((segs, i) => {
    let x = codeX + 12;
    const y = codeY + 10 + i * 16;
    for (const [s, colr] of segs) x = drawText(bmp, s, x, y, 2, colr);
    if (x > codeX + codeW - 8) throw new Error("code 行溢出");
  });

  // 尾输入：桌面端只有纯编辑器（TailSendButton 仅在 hover:none 设备挂 DOM），无发送钮。
  // 占位文案对齐 i18n en 的 "描述任务，{key} 发送，输入 / 看命令"（像素字库缺 ⌘/↵，用 Ctrl+Enter）。
  const placeholder = "Describe the task, Ctrl+Enter to send, type / for commands";
  assertFits(placeholder, streamX, streamR, 2);
  drawText(bmp, placeholder, streamX, 830, 2, c("--tree-text-dim"));

  // msg-nav rail ticks (right of stream)
  const tickX = streamX + streamW + 44;
  const tickY = [120, 190, 258, 320, 384];
  tickY.forEach((y, i) => {
    const w = i === 0 ? 26 : 16;
    bmp.round(tickX, y, w, 4, 2, { fill: i === 0 ? c("--tree-accent") : c("--tree-border") });
  });

  /* ---------------- status bar ---------------- */
  bmp.rect(0, bodyH, LW, STATUSBAR_H, c("--tree-bg-panel"));
  bmp.rect(0, bodyH, LW, 1, c("--tree-border"));

  // left: status block + path + usage
  bmp.round(14, bodyH + 14, 8, 8, 2, { fill: c("--tree-status-ok") });
  drawText(bmp, "/code/ledger", 30, bodyH + 11, 2, c("--tree-text-secondary"));
  drawText(bmp, "↑ 54.2k   ↓ 9.1k   Hit 141k", 210, bodyH + 11, 2, c("--tree-text-dim"));

  // right cluster: model combo + capacity tree + pct + theme + gear
  bmp.round(1030, bodyH + 7, 256, 22, 6, { fill: null, stroke: c("--tree-border"), sw: 1 });
  assertFits("anthropic / sonnet", 1042, 1286 - 8, 2);
  drawText(bmp, "anthropic / sonnet", 1042, bodyH + 11, 2, c("--tree-text-primary"));
  drawTree(bmp, "oak", "fruit", 1308, bodyH + 10, 1, t);
  drawText(bmp, "31%", 1330, bodyH + 11, 2, c("--tree-text-dim"));
  // theme (sun) icon
  bmp.round(1376, bodyH + 14, 6, 6, 3, { fill: c("--tree-text-dim") });
  for (const [dx, dy] of [[-4, 0], [10, 0], [0, -4], [0, 10]]) {
    bmp.round(1379 + dx, bodyH + 17 + dy, 3, 1, 0, { fill: c("--tree-text-dim") });
  }
  // gear icon (ring + spokes)
  bmp.round(1404, bodyH + 10, 14, 14, 3, { fill: null, stroke: c("--tree-text-dim"), sw: 2 });
  bmp.round(1408, bodyH + 14, 6, 6, 3, { fill: c("--tree-text-dim") });

  return bmp;
}

function main() {
  mkdirSync(OUT, { recursive: true });
  for (const theme of ["light", "dark"]) {
    const bmp = drawTheme(theme);
    writeFileSync(join(OUT, `ui-${theme}.png`), bmp.png());
  }
  console.log(`wrote ${join("docs", "screenshots", "ui-{light,dark}.png")} (${LW * K}x${LH * K})`);
}

main();
