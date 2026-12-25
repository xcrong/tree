// 边注栏纯几何计算：按锚 Y 排序、最小间距下推防卡片重叠，以及引线三次贝塞尔路径。
// 与 DOM/React 解耦，便于直接验证边界行为。

/** 侧栏左缘（.stream max-width 860 + 16 间距），CSS 同值。 */
export const RAIL_LEFT = 876;
/** 侧栏宽度，CSS 同值。 */
export const RAIL_WIDTH = 280;
/** 给右侧 fixed msg-nav 预留的宽度（常态细条 28 + 右缘 10）。 */
export const MSG_NAV_RESERVE = 38;
/** wrap 宽低于此值隐藏边注栏，绝不压住正文或 msg-nav。 */
export const RAIL_MIN_WRAP_WIDTH = RAIL_LEFT + RAIL_WIDTH + MSG_NAV_RESERVE;
/** 相邻卡片最小间距。 */
export const RAIL_MIN_GAP = 8;

export interface RailItem {
  id: string;
  /** 锚首行中心相对 wrap 顶部的 Y（内容坐标，与滚动无关）；null=锚未定位，排到末尾。 */
  anchorY: number | null;
}

/**
 * 按 anchorY 升序排卡片，逐张下推保证 y >= 上一张底部 + gap；
 * 无锚（anchorY=null）排在最后顺次堆叠。返回 id → 卡片 top。
 */
export function resolveRailPositions(
  items: readonly RailItem[],
  heights: ReadonlyMap<string, number>,
  gap = RAIL_MIN_GAP,
): Map<string, number> {
  const order = items
    .map((it, index) => ({ ...it, index }))
    .sort((a, b) => {
      const ay = a.anchorY ?? Number.POSITIVE_INFINITY;
      const by = b.anchorY ?? Number.POSITIVE_INFINITY;
      if (ay !== by) return ay - by;
      return a.index - b.index;
    });
  const out = new Map<string, number>();
  // cursor 已含上一张卡底部后的 gap，故下一张最小 top 直接取 cursor。
  let cursor = 0;
  for (const it of order) {
    const desired = it.anchorY === null ? cursor : Math.max(0, it.anchorY);
    const y = Math.max(desired, cursor);
    out.set(it.id, y);
    cursor = y + Math.max(0, heights.get(it.id) ?? 0) + gap;
  }
  return out;
}

/** 两点间三次贝塞尔引线路径（水平切线，契合 Word 式边注连线）。 */
export function leaderLinePath(x1: number, y1: number, x2: number, y2: number): string {
  const bend = Math.max(24, Math.abs(x2 - x1) * 0.45);
  return `M ${x1.toFixed(1)} ${y1.toFixed(1)} C ${(x1 + bend).toFixed(1)} ${y1.toFixed(1)}, ${(x2 - bend).toFixed(1)} ${y2.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
}
