// 像素树资产族：sprout 苗 / sapling 小树 / oak 橡树，另有 fruit 挂果、bare 光秃。
// 造型与着色：2D 里伪造体素体积靠
// 左上受光 + 抖动噪点 + 轮廓压暗 + 树干竖纹，而不是加色。
// 色一律走 --tree-px-*（本组件禁裸 hex）；几何与色在模块级预计算，组件只拼 SVG。
import type { CSSProperties } from "react";
import streamStyles from "./stream.module.css";

export type TreeKind = "sprout" | "sapling" | "oak";
export type TreeState = "normal" | "fruit" | "bare";

interface MaskDef {
  rows: string[];
  /** 树干首行（含）：此行及以下按木色，其上按叶色（每个 kind 各自不同，勿用统一偏移） */
  trunkTop: number;
  /** 抖动种子：同 kind 恒定，保证每次渲染是同一棵树 */
  seed: number;
  /** 挂果像素（仅 fruit 用） */
  fruit: Array<[number, number]>;
}

const MASKS: Record<TreeKind, MaskDef> = {
  // 苗 8×8：冠 1-5 行，干 6-7 行
  sprout: {
    trunkTop: 6,
    seed: 11,
    fruit: [
      [2, 2],
      [5, 3],
      [3, 5],
    ],
    rows: [
      "........",
      "...##...",
      "..####..",
      ".#####..",
      "..####..",
      "...##...",
      "....#...",
      "....#...",
    ],
  },
  // 小树 10×11：冠 0-7 行，干 8-10 行
  sapling: {
    trunkTop: 8,
    seed: 22,
    fruit: [
      [2, 3],
      [6, 4],
      [4, 6],
    ],
    rows: [
      "...###....",
      "..#####...",
      ".#######..",
      ".###.###..",
      "#########.",
      ".###.###..",
      ".#######..",
      "..#####...",
      "....#.....",
      "....#.....",
      "....#.....",
    ],
  },
  // 橡树 16×16：冠 0-11 行，干 12-15 行
  oak: {
    trunkTop: 12,
    seed: 33,
    fruit: [
      [5, 4],
      [10, 6],
      [7, 9],
    ],
    rows: [
      ".......##.......",
      "......####......",
      ".....######.....",
      "....########....",
      "....########....",
      "...##########...",
      "...##########...",
      "...##########...",
      "....########....",
      "....########....",
      ".....######.....",
      "......####......",
      ".......##.......",
      ".......##.......",
      ".......##.......",
      ".......##.......",
    ],
  },
};

/** 确定性伪随机（Math.imul 保证 32 位乘法、跨引擎一致） */
function hash(x: number, y: number, seed: number): number {
  let n = Math.imul(x, 73856093) ^ Math.imul(y, 19349663) ^ Math.imul(seed, 83492791);
  n ^= n >>> 13;
  n = Math.imul(n, 1274126177);
  n ^= n >>> 16;
  return (n >>> 0) / 4294967295;
}

interface Px {
  x: number;
  y: number;
  /** 边长（格）：挂果点 2 格，16px 下才扫视可辨；其余 1 格 */
  size?: number;
  fill: string;
  /** 生长阶段：px-stem（树干）／px-b0..4（树冠，自下而上） */
  phase: string;
}

interface Built {
  w: number;
  h: number;
  px: Px[];
}

const cache = new Map<string, Built>();

function build(kind: TreeKind, state: TreeState, seed: number): Built {
  const key = `${kind}:${state}:${seed}`;
  const hit = cache.get(key);
  if (hit) return hit;

  const { rows, trunkTop, fruit } = MASKS[kind];
  const h = rows.length;
  const w = rows[0].length;
  const solid = (x: number, y: number): boolean => {
    const row = rows[y];
    return row !== undefined && row[x] === "#";
  };

  // 树干每行的最左/最右列：左亮右暗，伪造圆柱受光
  const span = new Map<number, { min: number; max: number }>();
  for (let y = trunkTop; y < h; y++) {
    let min = -1;
    let max = -1;
    for (let x = 0; x < w; x++) {
      if (!solid(x, y)) continue;
      if (min < 0) min = x;
      max = x;
    }
    if (min >= 0) span.set(y, { min, max });
  }

  const leafFill = (x: number, y: number): string => {
    const r = hash(x, y, seed);
    const lit = (1 - x / w) * 0.45 + (1 - y / trunkTop) * 0.35;
    // 轮廓：四邻敞口处大概率压暗，让树形在 16px 下也读得出来
    const edge =
      !solid(x - 1, y) || !solid(x + 1, y) || !solid(x, y - 1) || !solid(x, y + 1);
    if (edge && r < 0.75) return "var(--tree-px-leaf-lo)";
    if (r < 0.18 + lit * 0.1) return "var(--tree-px-leaf-lo)";
    if (r > 0.86 - lit * 0.22) return "var(--tree-px-leaf-hi)";
    return "var(--tree-px-leaf)";
  };

  const woodFill = (x: number, y: number): string => {
    const s = span.get(y);
    if (s === undefined || s.min === s.max) return "var(--tree-px-wood)";
    if (x === s.min) return "var(--tree-px-wood-hi)";
    if (x === s.max) return "var(--tree-px-wood-lo)";
    return "var(--tree-px-wood)";
  };

  // 冠按高度分 5 带：b0 最贴地（最早出现），b4 最顶（最后出现）；
  // 显式列表而非模板拼键，让 check-css 能逐键对账 module 导出。
  const bands = [streamStyles.pxB0, streamStyles.pxB1, streamStyles.pxB2, streamStyles.pxB3, streamStyles.pxB4];
  const phase = (y: number): string => {
    if (y >= trunkTop) return streamStyles.pxStem;
    const rel = trunkTop <= 1 ? 0 : y / (trunkTop - 1);
    const band = Math.max(0, 4 - Math.floor(rel * 5));
    return bands[Math.min(4, band)];
  };

  const px: Px[] = [];
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      if (!solid(x, y)) continue;
      const isTrunk = y >= trunkTop;
      // bare：叶子全剥，只留冠底两行残枝，视觉上是「树没了」
      if (state === "bare" && !isTrunk && y < trunkTop - 2) continue;
      px.push({
        x,
        y,
        fill: isTrunk || state === "bare" ? woodFill(x, y) : leafFill(x, y),
        phase: phase(y),
      });
    }
  }
  // 挂果：冠上点 warn 像素，一眼区分 succeeded
  if (state === "fruit") {
    for (const [x, y] of fruit) px.push({ x, y, size: 2, fill: "var(--tree-status-warn)", phase: phase(y) });
  }

  const built: Built = { w, h, px };
  cache.set(key, built);
  return built;
}

interface PixelTreeProps {
  kind?: TreeKind;
  state?: TreeState;
  /** 每格放大倍数（0.5 步进在 DPR2 下最干净） */
  scale?: number;
  /** 播放生长动画（只给流式/加载态用；静态展示请关） */
  growth?: boolean;
  /** 生长降频（侧栏行状态树用：运行中不该是侧栏最抢眼的东西，节拍放慢一倍） */
  slowGrowth?: boolean;
  /** 抖动种子：同 kind 多棵并排时换种子才长得不一样（缺省用 kind 自带种子） */
  seed?: number;
}

export default function PixelTree({
  kind = "sapling",
  state = "normal",
  scale = 1,
  growth = false,
  slowGrowth = false,
  seed,
}: PixelTreeProps) {
  const { w, h, px } = build(kind, state, seed ?? MASKS[kind].seed);
  return (
    <svg
      className={streamStyles.pixelTree}
      viewBox={`0 0 ${w} ${h}`}
      width={w * scale}
      height={h * scale}
      shapeRendering="crispEdges"
      style={slowGrowth ? ({ "--tree-grow": "9.6s steps(1) infinite backwards" } as CSSProperties) : undefined}
      aria-hidden="true"
      focusable="false"
    >
      {px.map((p, i) => (
        <rect
          key={i}
          x={p.x}
          y={p.y}
          width={p.size ?? 1}
          height={p.size ?? 1}
          fill={p.fill}
          className={growth ? p.phase : undefined}
        />
      ))}
    </svg>
  );
}
