// 边注栏纯几何计算：按锚 Y 排序、最小间距下推防卡片重叠，以及引线三次贝塞尔路径。
// 与 DOM/React 解耦，便于直接验证边界行为。

/** 侧栏左缘（.stream max-width 860 + 16 间距），CSS 同值。 */
export const RAIL_LEFT = 876;
/** 侧栏宽度，CSS 同值。 */
export const RAIL_WIDTH = 280;
/** 给右侧 fixed msg-nav 预留的宽度（常态细条 28 + 右缘 10）。 */
export const MSG_NAV_RESERVE = 38;
/** 相邻卡片最小间距。 */
export const RAIL_MIN_GAP = 8;
/** 浮卡距 wrap 左右缘的最小留白。 */
export const FLOAT_EDGE_GAP = 8;

/**
 * 侧栏可显示的最小 wrap 宽：msg-nav 真在显形（>1100px 视口）才预留 38px，
 * 它被 CSS 隐藏时不虚留；不足此宽降级为锚点浮卡，绝不压住正文或 msg-nav。
 */
export function railMinWrapWidth(msgNavVisible: boolean): number {
  return RAIL_LEFT + RAIL_WIDTH + (msgNavVisible ? MSG_NAV_RESERVE : 0);
}

export interface FloatAnchor {
  /** 锚首行右缘（wrap 内容坐标）。 */
  right: number;
  /** 锚首行底缘（wrap 内容坐标）。 */
  bottom: number;
}

export interface FloatPos {
  top: number;
  left: number;
  width: number;
}

/**
 * 窄屏浮卡几何：贴在锚首行下方，右缘对齐锚右缘，水平夹在 wrap 内；
 * 卡宽不超过侧栏宽，wrap 更窄时缩到留白内。
 */
export function floatCardPosition(anchor: FloatAnchor, wrapWidth: number): FloatPos {
  const width = Math.max(0, Math.min(RAIL_WIDTH, wrapWidth - FLOAT_EDGE_GAP * 2));
  const maxLeft = Math.max(FLOAT_EDGE_GAP, wrapWidth - width - FLOAT_EDGE_GAP);
  return {
    top: anchor.bottom + FLOAT_EDGE_GAP,
    left: Math.min(Math.max(anchor.right - width, FLOAT_EDGE_GAP), maxLeft),
    width,
  };
}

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

export interface RailVisibilityItem {
  id: string;
  status: "open" | "resolved";
  /** 锚点在当前 DOM/分页内真定位到（range 或 seg 壳）；lastKnown 缓存不算。 */
  anchored: boolean;
}

/**
 * 边注栏可见口径（与批注抽屉「只未解决」一致）：
 * - 只显未解决卡片；已解决不占栏（源文弱高亮仍在，点高亮设 active 后单卡显形可重新打开）；
 * - 锚不在当前分页/DOM 的不显：旧实现把无锚卡片顺次堆叠进当前视口，
 *   长会话里几小时前的批注会冒到眼前（抽屉负责全局清单，点击逐页懒加载定位）；
 * - active 例外：正在看的卡片（哪怕已解决）只要锚在 DOM 就显。
 */
export function railVisibleIds(
  items: readonly RailVisibilityItem[],
  activeId: string | null,
): Set<string> {
  const out = new Set<string>();
  for (const it of items) {
    if (!it.anchored) continue;
    if (it.status === "open" || it.id === activeId) out.add(it.id);
  }
  return out;
}
