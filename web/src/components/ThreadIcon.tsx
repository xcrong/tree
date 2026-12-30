// 侧栏行状态位：Thread = 树、SubThread = 苗，树的形态即状态
// （对应「侧栏森林」与「Branch = 地块 / Thread = 树 / SubThread = 苗」）。
// 本组件只做 Status → PixelTree(kind/state/growth) 的死映射，不碰资产本身的着色、掩码与生长节拍；
// 语义（role="img" + aria-label）仍由 Sidebar 的外层 span 给，这里的 SVG 由 PixelTree 恒标 aria-hidden。
import type { Status } from "../types";
import PixelTree, { type TreeKind, type TreeState } from "./PixelTree";
import shellStyles from "./shell.module.css";

interface Shape {
  kind: TreeKind;
  state: TreeState;
  /** 播放生长动画（= 活着）：只有 running 开 */
  growth?: boolean;
  /** 整棵压暗（不引入新色值，压 opacity 即可） */
  opacity?: number;
}

/** 映射表照死：形态即语义，不自行发挥 */
const SHAPES: Record<Status, Shape> = {
  // 活着：小树正在长（唯一带生长节拍的态）
  running: { kind: "sapling", state: "normal", growth: true },
  // 结出果 = 干完了
  succeeded: { kind: "oak", state: "fruit" },
  // 叶全剥只剩枯干 = 失败
  failed: { kind: "oak", state: "bare" },
  // 还没冒头 = 待启动
  pending: { kind: "sprout", state: "normal" },
  // 苗 + 半透 = 中止
  cancelled: { kind: "sprout", state: "normal", opacity: 0.5 },
  // 被重启打断待续跑：与 cancelled 同形半透，启动恢复后转 running
  interrupted: { kind: "sprout", state: "normal", opacity: 0.5 },
  // 用户手动暂停：小树停住生长、压暗但仍立着，继续后回到 running
  paused: { kind: "sapling", state: "normal", opacity: 0.75 },
  // 系统性暂停（更新/重启/优雅退出）：与 interrupted 同形半透，自动或手动续跑
  suspended: { kind: "sprout", state: "normal", opacity: 0.5 },
  // 光秃橡树 + 更暗 = 归档
  archived: { kind: "oak", state: "bare", opacity: 0.4 },
};

/** 每棵树的格高（oak 16 / sapling 11 / sprout 8）；按 kind 挑 scale，让三种树显示高度都落在 14~16px：
 *  oak 16×1.0 = 16px、sapling 11×1.4 ≈ 15.4px、sprout 8×1.8 ≈ 14.4px（宽度均 ≤16px，塞得进 .dot） */
const SCALE: Record<TreeKind, number> = { oak: 1, sapling: 1.4, sprout: 1.8 };

/** 未知状态一律按 pending 同款（苗）兜底，绝不崩 */
function shapeFor(status: Status | string): Shape {
  return (SHAPES as Record<string, Shape | undefined>)[status] ?? SHAPES.pending;
}

interface ThreadIconProps {
  /** Thread 状态（未知值兜底 pending） */
  status: Status | string;
}

/** 行状态树：语义交给外层 span，这里只出图形 */
export function ThreadIcon({ status }: ThreadIconProps) {
  const { kind, state, growth = false, opacity } = shapeFor(status);
  return (
    <span className={shellStyles.threadIcon} style={opacity === undefined ? undefined : { opacity }}>
      <PixelTree kind={kind} state={state} scale={SCALE[kind]} growth={growth} slowGrowth={growth} />
    </span>
  );
}
