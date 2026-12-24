#!/usr/bin/env node
// 品牌视觉真源：唯一像素网格与色表数据源（纯 Node stdlib，零依赖）。
// 色值全部来自 web/src/styles/tokens.css（--tree-px-* / --tree-bg-* / --tree-text-*）
// 与 BRAND.md §5；改网格或配色只改本文件，再重跑 gen-* 生成器。
// 几何口径：左上受光（H 亮 → M 中 → L 暗），形状左右对称、色阶不镜像。

export const GRID_SIZE = 16;
export const TRUNK_TOP = 12;

// 16×16 oak-brand：H/M/L 在冠部为叶亮/中/暗，在树干区为木亮/中/暗；W 为木中。
export const OAK_BRAND = [
  "......HHLL......",
  ".....HHHHHL.....",
  "....HHHHHMML....",
  "...HHHHHMMMML...",
  "..HHHHHMMMMMML..",
  "..LHHHMMMMMMML..",
  "..LHHMMMMMMMML..",
  "..LHMMMMMMMMML..",
  "...LMMMMMMMML...",
  "...LMMMMMMMML...",
  "....LMMMMMML....",
  ".....LMMMML.....",
  ".....HWWWWL.....",
  "......HWWL......",
  "......HWWL......",
  "......HWWL......",
];

// 23×7 小写 tree 字标：4 个 5 列字形 + 3 列间隔（每对相邻字形间 1 列空白）。
export const GLYPH_PITCH = 6;
export const GLYPHS = {
  t: ["..#..", "..#..", "#####", "..#..", "..#..", "..#..", "..###"],
  r: [".....", ".###.", "#...#", "#....", "#....", "#....", "#...."],
  e: [".....", ".###.", "#...#", "#####", "#....", "#....", ".###."],
};
export const WORDMARK = Array.from({ length: 7 }, (_, y) =>
  [GLYPHS.t[y], GLYPHS.r[y], GLYPHS.e[y], GLYPHS.e[y]].join("."),
);

// 浅 / 深 / 单色色表；字标色取 --tree-text-primary。
export const PALETTE = {
  light: {
    crown: { H: "#7aa87f", M: "#4c7a57", L: "#35563d" },
    trunk: { H: "#8a6d4a", W: "#6b5238", L: "#4a3a28" },
    // 字标用木三档（字形内左亮右暗，与树干 H/W/L 同光影，不是单一平色）：
    // 取比树干更亮一挡的木棕——三档对纸 #fafafa / 墨 #0e1310 都 ≥ 3:1，任意底可读：
    // H #ab875d 纸 3.2 墨 5.6、W #97754b 纸 4.1 墨 4.4、L #7d5f3f 纸 5.6 墨 3.2。
    wordmark: { H: "#ab875d", W: "#97754b", L: "#7d5f3f" },
  },
  dark: {
    crown: { H: "#a3cca9", M: "#82b28d", L: "#5f8a6a" },
    trunk: { H: "#b08b5f", W: "#8a6b46", L: "#5f4a31" },
    wordmark: "#e6ebe6",
  },
  mono: {
    light: "#1a1a1a",
    dark: "#e6ebe6",
  },
  ink: "#0e1310",     // --tree-bg-base（深色）
  paper: "#fafafa",   // --tree-bg-base（浅色）
  panel: "#151b17",   // --tree-bg-panel（深色）
  border: "#2b352e",  // --tree-border（深色）
  textDim: "#a8b3a8", // --tree-text-dim（深色）
  textSec: "#b7c1b7", // --tree-text-secondary（深色）
};

// 方形 App Icon：16×16 画布，圆角 2 grid（四角透明），深墨底 + 深色系 oak 裁剪。
export const APP_ICON = {
  size: 16,
  radius: 2,
  cropX: 2,
  cropY: 1,
  cropW: 12,
  cropH: 14,
  bg: "#0e1310",
  leafHi: "#a3cca9",
  leafMid: "#82b28d",
  leafLo: "#5f8a6a",
  woodHi: "#b08b5f",
  woodMid: "#8a6b46",
};

export const LOCKUPS = {
  horizontal: {
    w: 102, h: 48,
    symbol: { x: 8, y: 8, scale: 2 },
    wordmark: { x: 48, y: 17, scale: 2 },
  },
  stacked: {
    w: 62, h: 70,
    symbol: { x: 15, y: 8, scale: 2 },
    wordmark: { x: 8, y: 48, scale: 2 },
  },
};

/** 16×16 网格的实色单元：{ x, y, fill }；mono 非空时用单色。 */
export function oakCells(palette, mono = null) {
  const out = [];
  for (let y = 0; y < OAK_BRAND.length; y++) {
    const row = OAK_BRAND[y];
    const band = y < TRUNK_TOP ? palette.crown : palette.trunk;
    for (let x = 0; x < row.length; x++) {
      const ch = row[x];
      if (ch === ".") continue;
      if (!band[ch]) throw new Error(`oak-brand 未知字符 ${ch} @ (${x},${y})`);
      out.push({ x, y, fill: mono ?? band[ch] });
    }
  }
  return out;
}

/** 23×7 字标的实色单元。fill 传色串 → 整字标单色（dark/mono）；
 *  传 {H,W,L} → 字形内列光影：col0=H（受光）、col1-3=W（木身）、col4=L（背光），与树干同向。 */
export function wordmarkCells(fill, ox = 0, oy = 0, scale = 1) {
  const out = [];
  for (let y = 0; y < WORDMARK.length; y++) {
    for (let x = 0; x < WORDMARK[y].length; x++) {
      if (WORDMARK[y][x] !== "#") continue;
      const col = x % GLYPH_PITCH;
      const c = typeof fill === "string" ? fill : col === 0 ? fill.H : col === 4 ? fill.L : fill.W;
      out.push({ x: ox + x * scale, y: oy + y * scale, w: scale, h: scale, fill: c });
    }
  }
  return out;
}

/** 按 (y,fill,x) 排序后合并同行相邻同色单元 → { x, y, w, h, fill }。 */
export function mergeCells(cells) {
  const sorted = [...cells].sort((a, b) => a.y - b.y || (a.fill < b.fill ? -1 : a.fill > b.fill ? 1 : 0) || a.x - b.x);
  const out = [];
  for (const c of sorted) {
    const w = c.w ?? 1;
    const h = c.h ?? 1;
    const last = out[out.length - 1];
    if (last && last.y === c.y && last.h === h && last.fill === c.fill && last.x + last.w === c.x) {
      last.w += w;
    } else {
      out.push({ x: c.x, y: c.y, w, h, fill: c.fill });
    }
  }
  return out;
}

/** 方形 App Icon 的 16×16 RGBA 网格（Uint8Array，RGBA8，四角透明）。 */
export function appIconRGBA() {
  const { size, radius, cropX, cropY, cropW, cropH, bg, leafHi, leafMid, leafLo, woodHi, woodMid } = APP_ICON;
  const buf = new Uint8Array(size * size * 4);
  const put = (x, y, hex, a = 255) => {
    const i = (y * size + x) * 4;
    buf[i] = parseInt(hex.slice(1, 3), 16);
    buf[i + 1] = parseInt(hex.slice(3, 5), 16);
    buf[i + 2] = parseInt(hex.slice(5, 7), 16);
    buf[i + 3] = a;
  };
  const cornerCut = (x, y) => {
    const dx = Math.min(x, size - 1 - x);
    const dy = Math.min(y, size - 1 - y);
    // radius=2 阶梯圆角：每角 3 格透明（dx+dy < radius）
    return dx + dy < radius;
  };
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (!cornerCut(x, y)) put(x, y, bg);
    }
  }
  const crown = { H: leafHi, M: leafMid, L: leafLo };
  const trunk = { H: woodHi, W: woodMid, L: woodMid };
  for (let y = 0; y < cropH; y++) {
    const sy = cropY + y;
    const chMap = sy < TRUNK_TOP ? crown : trunk;
    for (let x = 0; x < cropW; x++) {
      const ch = OAK_BRAND[sy][cropX + x];
      if (ch === ".") continue;
      const px = cropX + x;
      const py = cropY + y;
      if (cornerCut(px, py)) continue;
      put(px, py, chMap[ch]);
    }
  }
  return { size, buf };
}

/** 启动时校验网格：行宽、字符、左右形状对称、跨度连续、字标字形可读。 */
export function validateGrid() {
  const err = (msg) => { throw new Error(`brand-grid 校验失败：${msg}`); };
  if (OAK_BRAND.length !== GRID_SIZE) err(`oak-brand 行数 ${OAK_BRAND.length} ≠ ${GRID_SIZE}`);
  for (let y = 0; y < OAK_BRAND.length; y++) {
    const row = OAK_BRAND[y];
    if (row.length !== GRID_SIZE) err(`oak-brand y${y} 宽 ${row.length} ≠ ${GRID_SIZE}`);
    const shape = row.replace(/[HMLW]/g, "#");
    if (shape !== [...shape].reverse().join("")) err(`oak-brand y${y} 形状不对称：${shape}`);
    const band = y < TRUNK_TOP ? PALETTE.light.crown : PALETTE.light.trunk;
    let min = -1, max = -1;
    for (let x = 0; x < GRID_SIZE; x++) {
      const ch = row[x];
      if (ch === ".") continue;
      if (!band[ch]) err(`oak-brand y${y} x${x} 字符 ${ch} 不属于该区色带`);
      if (min < 0) min = x;
      max = x;
    }
    if (min < 0) err(`oak-brand y${y} 全空`);
    for (let x = min; x <= max; x++) if (row[x] === ".") err(`oak-brand y${y} 实心跨度有空洞`);
    if (y >= TRUNK_TOP && max - min + 1 > 6) err(`oak-brand y${y} 树干过宽`);
  }
  if (WORDMARK.length !== 7) err(`wordmark 行数 ${WORDMARK.length} ≠ 7`);
  for (let y = 0; y < WORDMARK.length; y++) {
    if (WORDMARK[y].length !== 23) err(`wordmark y${y} 宽 ${WORDMARK[y].length} ≠ 23`);
    if (/[^.#]/.test(WORDMARK[y])) err(`wordmark y${y} 含非法字符`);
  }
  for (let g = 0; g < 4; g++) {
    let ink = 0;
    for (let y = 0; y < 7; y++) {
      const glyph = WORDMARK[y].slice(g * 6, g * 6 + 5);
      if (glyph.length !== 5) err(`wordmark 字形 ${g} y${y} 截取失败`);
      ink += (glyph.match(/#/g) || []).length;
    }
    if (ink < 8) err(`wordmark 字形 ${g} 像素过少（${ink}），可读性不足`);
    if (g < 3) {
      for (let y = 0; y < 7; y++) if (WORDMARK[y][g * 6 + 5] !== ".") err(`wordmark 字形 ${g} 间隔列不空`);
    }
  }
  for (const [name, p] of Object.entries(PALETTE)) {
    if (name === "mono") {
      for (const [k, v] of Object.entries(p)) if (!/^#[0-9a-f]{6}$/.test(v)) err(`PALETTE.mono.${k} 非法色值 ${v}`);
    } else if (name !== "light" && name !== "dark") {
      if (!/^#[0-9a-f]{6}$/.test(p)) err(`PALETTE.${name} 非法色值 ${p}`);
    } else {
      for (const band of ["crown", "trunk"]) {
        for (const [k, v] of Object.entries(p[band])) if (!/^#[0-9a-f]{6}$/.test(v)) err(`PALETTE.${name}.${band}.${k} 非法色值 ${v}`);
      }
      const hex = /^#[0-9a-f]{6}$/;
      const wm = p.wordmark;
      if (typeof wm === "string") {
        if (!hex.test(wm)) err(`PALETTE.${name}.wordmark 非法色值`);
      } else {
        for (const k of ["H", "W", "L"]) if (!hex.test(wm?.[k] ?? "")) err(`PALETTE.${name}.wordmark.${k} 非法色值`);
      }
    }
  }
  const { radius, cropX, cropY, cropW, cropH, size } = APP_ICON;
  if (cropX < 0 || cropY < 0 || cropX + cropW > GRID_SIZE || cropY + cropH > GRID_SIZE) err("APP_ICON 裁剪越界");
  if (radius < 0 || radius * 2 > size) err("APP_ICON 圆角非法");
}

validateGrid();
