// 终端本地 fit 的尺寸决策（纯函数，供 TerminalView 与回归测试共用）。
// 本地缩容会直接截断光标行 cell：xterm 的 reflow 跳过光标行，且 BufferLine.resize
// 截断的 cell 不可恢复（变宽后 prompt 只剩箭头）。因此任一维缩容都必须推迟到结算
// 时刻与后端 resize 成对执行，借那次 SIGWINCH 重绘修复；变宽/等尺寸的 reflow 只
// 重排不丢 cell，可以立即 fit（拖拽/动画期间画面照常跟随）。

export type TermSize = { cols: number; rows: number };

export function shouldDeferLocalFit(current: TermSize, dims: TermSize): boolean {
  return dims.cols < current.cols || dims.rows < current.rows;
}

export function sameTermSize(a: TermSize | null, b: TermSize): boolean {
  return a !== null && a.cols === b.cols && a.rows === b.rows;
}

// 首帧（connect 前）能否按容器直接定量。此时缓冲是空的，缩容不截断任何 cell
// （见上，光标行还没内容），所以不走 shouldDeferLocalFit；只挡「容器还没布局好」的
// 退化尺寸——终端 Tab 隐藏（display:none）时 propose 出 NaN，右栏列宽过渡起步时只有 2 列。
const INITIAL_MIN_COLS = 20;
const INITIAL_MIN_ROWS = 5;

export function initialFitSize(dims: TermSize | null | undefined): TermSize | null {
  if (!dims || !Number.isFinite(dims.cols) || !Number.isFinite(dims.rows)) return null;
  if (dims.cols < INITIAL_MIN_COLS || dims.rows < INITIAL_MIN_ROWS) return null;
  return dims;
}
