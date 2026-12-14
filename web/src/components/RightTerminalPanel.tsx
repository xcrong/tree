import { Fragment, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent } from "react";
import TerminalView from "./TerminalView";

// 右侧终端面板（宽屏 opt-in，默认关）：主槽与主区终端是同一个常驻 PTY（多一个 attach），
// 分屏槽位 2/3 是独立 shell；Diff 在面板宽度下不可读，留主区 Tab；面板出现/开关的布局 CSS 在 styles.css（<1500px 不出现）。
export const DEFAULT_RIGHT_PANEL_WIDTH = 440;
export const MIN_RIGHT_PANEL_WIDTH = 320;
export const MAX_RIGHT_PANEL_WIDTH = 640;

const PANE_SLOTS = ["main", "2", "3"] as const;
const MIN_PANE_WEIGHT = 0.15;

export function clampRightPanelWidth(w: number): number {
  // w<=0 只来自未存过（""→Number=0，用户拖拽拖不出 0），回默认宽而不是下限 320。
  if (!Number.isFinite(w) || w <= 0) return DEFAULT_RIGHT_PANEL_WIDTH;
  return Math.min(MAX_RIGHT_PANEL_WIDTH, Math.max(MIN_RIGHT_PANEL_WIDTH, Math.round(w)));
}

// 归一化权重：总和 1、每格至少 MIN_PANE_WEIGHT；未触保底的窗格按原权重等比分配剩余量，
// 触保底的固定在下限后不再参与缩放，避免小窗格被等比缩放压到不可用。
function normalizeWeights(weights: number[]): number[] {
  if (weights.length === 0) return [];
  if (weights.length === 1) return [1];
  const vals = weights.map((w) => (Number.isFinite(w) && w > 0 ? w : 1));
  const out = vals.map(() => MIN_PANE_WEIGHT);
  const fixed = vals.map(() => false);
  for (let iter = 0; iter <= vals.length; iter++) {
    const fixedCount = fixed.filter(Boolean).length;
    const remaining = 1 - fixedCount * MIN_PANE_WEIGHT;
    const unfixedSum = vals.reduce((a, w, i) => a + (fixed[i] ? 0 : w), 0);
    let clamped = false;
    for (let i = 0; i < vals.length; i++) {
      if (fixed[i]) continue;
      const v = unfixedSum > 0 ? (remaining * vals[i]) / unfixedSum : remaining / (vals.length - fixedCount);
      out[i] = v;
      if (v < MIN_PANE_WEIGHT) {
        fixed[i] = true;
        out[i] = MIN_PANE_WEIGHT;
        clamped = true;
      }
    }
    if (!clamped) break;
  }
  return out;
}

/** 分屏钮图标：上下两窗格（终端提示符在上半格），描边 1.5 与行内图标同口径，16px 方格。 */
function TerminalSplitIcon() {
  return (
    <svg
      viewBox="0 0 16 16"
      width="16"
      height="16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="1.5" y="1.5" width="13" height="13" rx="2" />
      <line x1="1.5" y1="8" x2="14.5" y2="8" />
      <path d="M5 4.3 L6.8 6 L5 7.7" />
    </svg>
  );
}

export default function RightTerminalPanel({
  threadId,
  width,
  panelOpen = true,
  onResize,
  onClose,
  onInsertToThread,
  onSendToThread,
}: {
  threadId: string;
  width: number;
  // 目标开合态：关闭动画期（210ms 内仍挂载）为 false，根元素 inert 禁键盘/读屏激活面板内按钮。
  panelOpen?: boolean;
  onResize: (w: number) => void;
  onClose: () => void;
  onInsertToThread?: (text: string) => void;
  onSendToThread?: (text: string) => void;
}) {
  // 窗格按 slot 保活（key=slot）：关中间窗格时其余 TerminalView 不重连；切 Thread 由 App 的 key 重置整面板。
  // slots 与 weights 同属一个 state 并全走函数式更新：快速连点 add/remove 时各更新按最新前态串行计算，不会错位。
  const [paneState, setPaneState] = useState<{ slots: string[]; weights: number[] }>({
    slots: ["main"],
    weights: [1],
  });
  const panes = paneState.slots;
  const weights = paneState.weights;
  const panesRef = useRef<HTMLDivElement | null>(null);

  const addPane = () => {
    setPaneState((prev) => {
      const next = PANE_SLOTS.find((s) => !prev.slots.includes(s));
      if (!next) return prev;
      // 新窗格拿等份 1/(n+1)，旧窗格按原比例分享其余份额（首次分屏即对半，此后保留已拖出的相对比例）。
      const n = prev.weights.length;
      return {
        slots: [...prev.slots, next],
        weights: normalizeWeights([...prev.weights.map((w) => (w * n) / (n + 1)), 1 / (n + 1)]),
      };
    });
  };

  const removePane = (slot: string) => {
    if (!panes.includes(slot)) return;
    if (panes.length === 1) {
      onClose();
      return;
    }
    setPaneState((prev) => {
      const idx = prev.slots.indexOf(slot);
      if (idx < 0 || prev.slots.length <= 1) return prev;
      return {
        slots: prev.slots.filter((s) => s !== slot),
        weights: normalizeWeights(prev.weights.filter((_, i) => i !== idx)),
      };
    });
    // exit 时焦点在写 exit 的那格 xterm 里，格子卸载会把焦点丢到 body：下一帧（状态提交后）
    // 落到第一个存活窗格的 xterm 而非编辑器——用户刚在终端里输 exit 继续用终端的心智不变，
    // 跳编辑器会把光标甩到草稿末尾打断终端操作流。
    requestAnimationFrame(() => {
      const host = panesRef.current;
      host
        ?.querySelector<HTMLElement>(".right-panel-pane .xterm-helper-textarea, .right-panel-pane textarea")
        ?.focus();
    });
  };

  // 左缘拖拽改宽：往左拖变宽（pointer capture 锁在把手上），与 Sidebar 右缘把手同构。
  const dragRef = useRef<{ startX: number; startW: number; pointerId: number } | null>(null);
  const handleResizeDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    e.currentTarget.classList.add("dragging");
    dragRef.current = { startX: e.clientX, startW: width, pointerId: e.pointerId };
    e.preventDefault();
  };
  const handleResizeMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const s = dragRef.current;
    if (!s || s.pointerId !== e.pointerId) return;
    onResize(s.startW + (s.startX - e.clientX));
  };
  const endResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragRef.current?.pointerId === e.pointerId) dragRef.current = null;
    e.currentTarget.classList.remove("dragging");
  };
  // 宽度把手键盘调整：← 往左扩宽、→ 收窄，与拖拽方向同向；Shift 加速到 50px。
  const handleResizeKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    const step = e.shiftKey ? 50 : 10;
    onResize(width + (e.key === "ArrowLeft" ? step : -step));
  };

  // 上下窗格分隔条拖拽：第 i 条只在相邻两格间转移权重（总和不变、每格保底），pointer capture 与左右把手同构。
  const splitDragRef = useRef<{
    index: number;
    startY: number;
    startWeights: number[];
    height: number;
    pointerId: number;
  } | null>(null);
  const handleSplitDown = (index: number) => (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    const height = panesRef.current?.getBoundingClientRect().height ?? 0;
    if (!height) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    e.currentTarget.classList.add("dragging");
    splitDragRef.current = { index, startY: e.clientY, startWeights: [...weights], height, pointerId: e.pointerId };
    // 免得拖拽被终端选区/焦点抢走（终端在分隔条下层）。
    e.preventDefault();
  };
  const handleSplitMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const s = splitDragRef.current;
    if (!s || s.pointerId !== e.pointerId) return;
    const pairSum = (s.startWeights[s.index] ?? MIN_PANE_WEIGHT) + (s.startWeights[s.index + 1] ?? MIN_PANE_WEIGHT);
    const nextTop = Math.min(
      pairSum - MIN_PANE_WEIGHT,
      Math.max(MIN_PANE_WEIGHT, (s.startWeights[s.index] ?? MIN_PANE_WEIGHT) + (e.clientY - s.startY) / s.height),
    );
    setPaneState((prev) => ({
      slots: prev.slots,
      weights: s.startWeights.map((w, i) => (i === s.index ? nextTop : i === s.index + 1 ? pairSum - nextTop : w)),
    }));
  };
  const endSplit = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (splitDragRef.current?.pointerId === e.pointerId) splitDragRef.current = null;
    e.currentTarget.classList.remove("dragging");
  };
  // 窗格分隔条键盘调整：在相邻两格间转移权重（与拖拽同一保底口径），↓ 把上格推高、↑ 推低；Shift 加速。
  const handleSplitKeyDown = (index: number) => (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    const delta = (e.shiftKey ? 0.15 : 0.05) * (e.key === "ArrowDown" ? 1 : -1);
    setPaneState((prev) => {
      const top = prev.weights[index] ?? MIN_PANE_WEIGHT;
      const pairSum = top + (prev.weights[index + 1] ?? MIN_PANE_WEIGHT);
      const nextTop = Math.min(pairSum - MIN_PANE_WEIGHT, Math.max(MIN_PANE_WEIGHT, top + delta));
      if (nextTop === top) return prev;
      return {
        slots: prev.slots,
        weights: prev.weights.map((w, i) => (i === index ? nextTop : i === index + 1 ? pairSum - nextTop : w)),
      };
    });
  };

  return (
    <aside className="right-panel" aria-label="右侧终端面板" inert={!panelOpen}>
      <div
        className="right-panel-resizer"
        role="separator"
        aria-orientation="vertical"
        aria-label="调整面板宽度"
        aria-valuemin={MIN_RIGHT_PANEL_WIDTH}
        aria-valuemax={MAX_RIGHT_PANEL_WIDTH}
        aria-valuenow={width}
        tabIndex={0}
        title="拖拽调整面板宽度（←/→ 每按 10px，Shift 加速），双击恢复默认宽度 440"
        onPointerDown={handleResizeDown}
        onPointerMove={handleResizeMove}
        onPointerUp={endResize}
        onPointerCancel={endResize}
        onKeyDown={handleResizeKeyDown}
        onDoubleClick={() => onResize(DEFAULT_RIGHT_PANEL_WIDTH)}
      />
      <div className="right-panel-head">
        <span className="right-panel-title">终端</span>
        <button
          type="button"
          className="right-panel-split"
          onClick={addPane}
          disabled={panes.length >= PANE_SLOTS.length}
          title="在下方新增一个终端窗格（最多 3 个）"
          aria-label="在下方新增一个终端窗格（最多 3 个）"
        >
          <TerminalSplitIcon />
        </button>
        <button
          type="button"
          className="right-panel-close"
          onClick={onClose}
          title="关闭右侧终端面板"
          aria-label="关闭右侧终端面板"
        >
          ×
        </button>
      </div>
      <div className="right-panel-body">
        <div className="right-panel-panes" ref={panesRef}>
          {panes.map((slot, i) => (
            <Fragment key={slot}>
              {i > 0 && (
                <div
                  className="right-panel-pane-separator"
                  role="separator"
                  aria-orientation="horizontal"
                  aria-label="调整窗格高度"
                  tabIndex={0}
                  title="拖拽调整窗格高度（↑/↓ 每按转移 0.05 权重，Shift 加速）"
                  onPointerDown={handleSplitDown(i - 1)}
                  onPointerMove={handleSplitMove}
                  onPointerUp={endSplit}
                  onPointerCancel={endSplit}
                  onKeyDown={handleSplitKeyDown(i - 1)}
                />
              )}
              <div className="right-panel-pane" style={{ flexGrow: weights[i] ?? 1 }}>
                {/* 窗格间只一条分隔线、不设窗格头关闭钮：关窗格就是在该终端里 exit（正常退出回调走 removePane） */}
                {/* autoFocus=false：同屏时焦点归编辑器，面板只量尺寸不抢焦点；右键菜单与主区终端一致 */}
                <TerminalView
                  threadId={threadId}
                  active
                  slot={slot === "main" ? undefined : slot}
                  autoFocus={false}
                  onExited={() => removePane(slot)}
                  onInsertToThread={onInsertToThread}
                  onSendToThread={onSendToThread}
                />
              </div>
            </Fragment>
          ))}
        </div>
      </div>
    </aside>
  );
}
