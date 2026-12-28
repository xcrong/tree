// 像素方块资产族：GrassBlock 草方块（Branch 图标）＋ StatusBlock 状态方块（底栏）。
// 造型为 grassBlock()（12×9、seed 5/9）与状态方块七态：
// 顶面 2 行草 + 侧面土三档噪点；状态只画纯色 rect（禁 rgba／裸 hex，形状即语义）。
// 写法对齐 PixelTree.tsx：确定性 hash、色一律走 --tree-px-*／--tree-status-*、模块级预计算、
// shapeRendering="crispEdges"、aria-hidden（语义交给外层 span 的 role/aria-label）。
import type { Status } from "../types";
import streamStyles from "./stream.module.css";

/** 确定性伪随机（同 PixelTree.tsx 的 Math.imul 版本，保证每次渲染同一块） */
function hash(x: number, y: number, seed: number): number {
  let n = Math.imul(x, 73856093) ^ Math.imul(y, 19349663) ^ Math.imul(seed, 83492791);
  n ^= n >>> 13;
  n = Math.imul(n, 1274126177);
  n ^= n >>> 16;
  return (n >>> 0) / 4294967295;
}

interface PxRect {
  x: number;
  y: number;
  w: number;
  h: number;
  fill: string;
}

interface Block {
  w: number;
  h: number;
  rects: PxRect[];
  /** 呼吸动画（running 专用，走 .pixel-block .pulse） */
  pulse?: boolean;
  /** 整块透明度（archived 压暗） */
  opacity?: number;
}

/** 一格 rect 的简写（状态方块形状全靠它拼） */
const box = (x: number, y: number, w: number, h: number, fill: string): PxRect => ({ x, y, w, h, fill });

/* ---- 草方块 12×9 ---- */

const GRASS_W = 12;
const GRASS_H = 9;

function buildGrass(): Block {
  const rects: PxRect[] = [];
  for (let y = 0; y < GRASS_H; y++) {
    for (let x = 0; x < GRASS_W; x++) {
      let fill: string;
      if (y < 2) {
        // 顶面 2 行草：三档噪点（暗／中／亮）读起来像草皮
        const gh = hash(x, y, 5);
        fill =
          gh < 0.25 ? "var(--tree-px-grass-lo)" : gh > 0.75 ? "var(--tree-px-grass-hi)" : "var(--tree-px-grass)";
      } else {
        // 侧面土：三档噪点（暗 / 中 / 亮）伪造土层颗粒
        const h = hash(x, y, 9);
        fill =
          h < 0.22
            ? "var(--tree-px-dirt-lo)"
            : h > 0.82
              ? "var(--tree-px-dirt-hi)"
              : "var(--tree-px-dirt)";
      }
      rects.push(box(x, y, 1, 1, fill));
    }
  }
  return { w: GRASS_W, h: GRASS_H, rects };
}

const GRASS = buildGrass();

/* ---- 状态方块 8×8（形状即语义，只用纯色 rect） ---- */

const DIM = "var(--tree-text-dim)";

/** pending／cancelled 共用：4×4 空心框 */
const HOLLOW_4: PxRect[] = [
  box(2, 2, 4, 1, DIM),
  box(2, 5, 4, 1, DIM),
  box(2, 3, 1, 2, DIM),
  box(5, 3, 1, 2, DIM),
];

const STATUS: Record<Status, Block> = {
  // running：整块实心 + 呼吸
  running: { w: 8, h: 8, rects: [box(0, 0, 8, 8, "var(--tree-accent)")], pulse: true },
  // succeeded：实心比 running 小一圈 = 完成
  succeeded: { w: 8, h: 8, rects: [box(1, 1, 6, 6, "var(--tree-status-ok)")] },
  // failed：实心 + 中心挖空
  failed: {
    w: 8,
    h: 8,
    rects: [
      box(0, 0, 8, 8, "var(--tree-status-danger)"),
      box(3, 3, 2, 2, "var(--tree-status-danger-bg)"),
    ],
  },
  pending: { w: 8, h: 8, rects: HOLLOW_4 },
  // cancelled：形状同 pending，语义靠外层 aria-label 区分
  cancelled: { w: 8, h: 8, rects: HOLLOW_4 },
  // interrupted：被重启打断待续跑，同 cancelled 空心框，恢复完成即变 running→终态
  interrupted: { w: 8, h: 8, rects: HOLLOW_4 },
  // paused：双竖条（用户手动暂停，非终态可续跑）
  paused: {
    w: 8,
    h: 8,
    rects: [box(2, 2, 1, 4, "var(--tree-status-paused)"), box(5, 2, 1, 4, "var(--tree-status-paused)")],
  },
  // suspended：单横条（系统性暂停，更新/重启/优雅退出后自动续跑）
  suspended: { w: 8, h: 8, rects: [box(2, 3, 4, 2, "var(--tree-status-suspended)")] },
  // archived：空心框整块压暗
  archived: {
    w: 8,
    h: 8,
    rects: [box(0, 0, 8, 1, DIM), box(0, 7, 8, 1, DIM), box(0, 1, 1, 6, DIM), box(7, 1, 1, 6, DIM)],
    opacity: 0.4,
  },
};

/** 未知状态一律按 pending 画，绝不崩 */
function shapeFor(status: string): Block {
  return (STATUS as Record<string, Block | undefined>)[status] ?? STATUS.pending;
}

/** 尺寸取两位小数，避免 12×1.2 在 DOM 上炸出 14.399999999999999 */
const size = (n: number, scale: number): number => Math.round(n * scale * 100) / 100;

function render(built: Block, scale: number) {
  const { w, h, rects, pulse, opacity } = built;
  return (
    <svg
      className={streamStyles.pixelBlock}
      viewBox={`0 0 ${w} ${h}`}
      width={size(w, scale)}
      height={size(h, scale)}
      shapeRendering="crispEdges"
      aria-hidden="true"
      focusable="false"
    >
      <g className={pulse ? streamStyles.pulse : undefined} opacity={opacity}>
        {rects.map((r, i) => (
          <rect key={i} x={r.x} y={r.y} width={r.w} height={r.h} fill={r.fill} />
        ))}
      </g>
    </svg>
  );
}

interface GrassBlockProps {
  /** 每格放大倍数（12×9 → 默认 14.4×10.8） */
  scale?: number;
}

/** 草方块地块：Branch 行图标（外层 span 负责语义） */
export function GrassBlock({ scale = 1.2 }: GrassBlockProps) {
  return render(GRASS, scale);
}

interface StatusBlockProps {
  /** Thread 状态（七态；未知值兜底 pending） */
  status: Status | string;
  /** 每格放大倍数（8×8 → 默认 12×12） */
  scale?: number;
}

/** 状态方块：色与形状即语义，语义文案仍由外层 span 的 aria-label 给 */
export function StatusBlock({ status, scale = 1.5 }: StatusBlockProps) {
  return render(shapeFor(status), scale);
}
