#!/usr/bin/env node
// 生成社交预览 SVG + PNG（1280×640，墨绿黑 #0e1310 底，苔绿/中性色板，不用树蓝）。
// 左侧 oak-brand + 像素 tree 字标 + 英文 descriptor 行；PNG 直接像素绘制，不依赖光栅化库。
// 唯一网格与色源为 ./brand-grid.mjs，PNG 编码器复用 ./gen-icons.mjs。
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { Canvas } from "./gen-icons.mjs";
import { PALETTE, mergeCells, oakCells, wordmarkCells } from "./brand-grid.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const OUT = join(ROOT, "web", "public", "brand");
const W = 1280, H = 640;

const DESCRIPTOR = "self-hosted, browser-based coding agent harness";
const TAGLINE = "World is a Tree.";

// 5×7 像素字库：仅含社交预览用到的 ASCII 字符，粗体可读即可。
const FONT = {
  " ": [".....", ".....", ".....", ".....", ".....", ".....", "....."],
  a: [".....", ".###.", "....#", ".####", "#...#", "#...#", ".####"],
  b: ["#....", "#....", "####.", "#...#", "#...#", "#...#", "####."],
  c: [".....", ".####", "#....", "#....", "#....", "#....", ".####"],
  d: ["....#", "....#", ".####", "#...#", "#...#", "#...#", ".####"],
  e: [".....", ".###.", "#...#", "#####", "#....", "#....", ".###."],
  f: ["..###", ".#...", ".#...", "####.", ".#...", ".#...", ".#..."],
  g: [".....", ".####", "#...#", "#...#", ".####", "....#", ".###."],
  h: ["#....", "#....", "####.", "#...#", "#...#", "#...#", "#...#"],
  i: ["..#..", ".....", ".##..", "..#..", "..#..", "..#..", ".###."],
  k: ["#....", "#....", "#..#.", "#.#..", "##...", "#.#..", "#..#."],
  l: [".##..", "..#..", "..#..", "..#..", "..#..", "..#..", ".###."],
  n: [".....", "####.", "#...#", "#...#", "#...#", "#...#", "#...#"],
  o: [".....", ".###.", "#...#", "#...#", "#...#", "#...#", ".###."],
  p: [".....", "####.", "#...#", "#...#", "####.", "#....", "#...."],
  r: [".....", "#.##.", "##..#", "#....", "#....", "#....", "#...."],
  s: [".....", ".####", "#....", ".###.", "....#", "####.", "....."],
  t: ["..#..", "..#..", "#####", "..#..", "..#..", "..#..", "..###"],
  u: [".....", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."],
  w: [".....", "#...#", "#...#", "#...#", "#.#.#", "#.#.#", ".#.#."],
  y: [".....", "#...#", "#...#", ".####", "....#", "#...#", ".###."],
  B: ["####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."],
  S: [".####", "#....", "#....", ".###.", "....#", "....#", "####."],
  T: ["#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."],
  W: ["#...#", "#...#", "#...#", "#...#", "#.#.#", "#.#.#", ".#.#."],
  "-": [".....", ".....", ".....", "#####", ".....", ".....", "....."],
  ",": [".....", ".....", ".....", ".....", "..##.", "..##.", "..#.."],
  ".": [".....", ".....", ".....", ".....", ".....", ".##..", ".##.."],
};

function textCells(text, ox, oy, scale, fill) {
  const out = [];
  for (let i = 0; i < text.length; i++) {
    const glyph = FONT[text[i]];
    if (!glyph) throw new Error(`社交预览字库缺字符：${text[i]}`);
    const gx = ox + i * 6 * scale;
    for (let y = 0; y < 7; y++) {
      for (let x = 0; x < 5; x++) {
        if (glyph[y][x] !== "#") continue;
        out.push({ x: gx + x * scale, y: oy + y * scale, w: scale, h: scale, fill });
      }
    }
  }
  return out;
}

function buildCells() {
  const cells = [
    { x: 0, y: 0, w: W, h: H, fill: PALETTE.ink },
    { x: 32, y: 32, w: W - 64, h: 1, fill: PALETTE.border },
    { x: 32, y: H - 33, w: W - 64, h: 1, fill: PALETTE.border },
    { x: 32, y: 32, w: 1, h: H - 64, fill: PALETTE.border },
    { x: W - 33, y: 32, w: 1, h: H - 64, fill: PALETTE.border },
  ];
  const scale = 14;
  const symbol = oakCells(PALETTE.dark).map((c) => ({
    x: 96 + c.x * scale, y: 80 + c.y * scale, w: scale, h: scale, fill: c.fill,
  }));
  const wordmark = wordmarkCells(PALETTE.dark.wordmark, 96, 336, scale);
  cells.push(...symbol, ...wordmark);
  cells.push({ x: 96, y: 456, w: 64, h: 4, fill: PALETTE.light.crown.M });
  cells.push(...textCells(DESCRIPTOR, 96, 488, 3, PALETTE.textSec));
  cells.push(...textCells(TAGLINE, 96, 540, 2, PALETTE.textDim));
  return cells;
}

function svg(cells) {
  const groups = new Map();
  for (const c of mergeCells(cells)) {
    if (!groups.has(c.fill)) groups.set(c.fill, []);
    groups.get(c.fill).push(`<rect x="${c.x}" y="${c.y}" width="${c.w}" height="${c.h}"/>`);
  }
  const body = [...groups]
    .map(([fill, rects]) => `  <g fill="${fill}">${rects.join("")}</g>`)
    .join("\n");
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" shape-rendering="crispEdges">\n${body}\n</svg>\n`;
}

function main() {
  mkdirSync(OUT, { recursive: true });
  const cells = buildCells();
  const canvas = new Canvas(W, H);
  for (const c of cells) canvas.fillRect(c.x, c.y, c.w, c.h, c.fill);
  writeFileSync(join(OUT, "social-preview.svg"), svg(cells), "utf8");
  writeFileSync(join(OUT, "social-preview.png"), canvas.png());
}

main();
