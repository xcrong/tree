#!/usr/bin/env node
// 生成品牌 SVG 资产生成链：oak-brand / wordmark / 横竖 lockup × 浅深单色。
// 唯一网格与色源为 ./brand-grid.mjs；同行相邻同色 rect 合并，crispEdges，viewBox 为原尺寸。
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  APP_ICON,
  LOCKUPS,
  PALETTE,
  mergeCells,
  oakCells,
  wordmarkCells,
} from "./brand-grid.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const OUT = join(ROOT, "web", "public", "brand");

const scaleCells = (cells, ox, oy, s) =>
  cells.map((c) => ({ x: ox + c.x * s, y: oy + c.y * s, w: (c.w ?? 1) * s, h: (c.h ?? 1) * s, fill: c.fill }));

function svg(w, h, cells) {
  const groups = new Map();
  for (const c of mergeCells(cells)) {
    if (!groups.has(c.fill)) groups.set(c.fill, []);
    groups.get(c.fill).push(`<rect x="${c.x}" y="${c.y}" width="${c.w}" height="${c.h}"/>`);
  }
  const body = [...groups]
    .map(([fill, rects]) => `  <g fill="${fill}">${rects.join("")}</g>`)
    .join("\n");
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}" shape-rendering="crispEdges">\n${body}\n</svg>\n`;
}

function lockup(spec, symCells, wmCells) {
  const { w, h, symbol, wordmark } = spec;
  return svg(w, h, [
    ...scaleCells(symCells, symbol.x, symbol.y, symbol.scale),
    ...scaleCells(wmCells, wordmark.x, wordmark.y, wordmark.scale),
  ]);
}

function main() {
  mkdirSync(OUT, { recursive: true });
  const write = (name, content) => writeFileSync(join(OUT, name), content, "utf8");
  const oak = {
    light: oakCells(PALETTE.light),
    dark: oakCells(PALETTE.dark),
    monoLight: oakCells(PALETTE.light, PALETTE.mono.light),
    monoDark: oakCells(PALETTE.dark, PALETTE.mono.dark),
  };
  const wm = {
    light: wordmarkCells(PALETTE.light.wordmark),
    dark: wordmarkCells(PALETTE.dark.wordmark),
    monoLight: wordmarkCells(PALETTE.mono.light),
    monoDark: wordmarkCells(PALETTE.mono.dark),
  };

  write("oak-brand.svg", svg(APP_ICON.size, APP_ICON.size, oak.light));
  write("oak-brand-dark.svg", svg(APP_ICON.size, APP_ICON.size, oak.dark));
  write("oak-brand-mono.svg", svg(APP_ICON.size, APP_ICON.size, oak.monoLight));
  write("oak-brand-mono-dark.svg", svg(APP_ICON.size, APP_ICON.size, oak.monoDark));

  write("wordmark.svg", svg(23, 7, wm.light));
  write("wordmark-dark.svg", svg(23, 7, wm.dark));

  for (const [name, spec] of Object.entries(LOCKUPS)) {
    const prefix = name === "horizontal" ? "logo-horizontal" : "logo-stacked";
    write(`${prefix}.svg`, lockup(spec, oak.light, wm.light));
    write(`${prefix}-dark.svg`, lockup(spec, oak.dark, wm.dark));
    write(`${prefix}-mono.svg`, lockup(spec, oak.monoLight, wm.monoLight));
    write(`${prefix}-mono-dark.svg`, lockup(spec, oak.monoDark, wm.monoDark));
  }
}

main();
