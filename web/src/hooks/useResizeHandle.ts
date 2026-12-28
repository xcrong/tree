import { useRef, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent } from "react";
import shellStyles from "../components/shell.module.css";

// 左右宽度把手共用的方向语义：把手在元素右缘则右拖加宽，在左缘则左拖加宽。
type ResizeEdge = "left" | "right";

const STEP_PX = 10;
const FAST_STEP_PX = 50;

function signOf(edge: ResizeEdge): 1 | -1 {
  return edge === "right" ? 1 : -1;
}

export function resizeDragWidth(edge: ResizeEdge, startWidth: number, startX: number, clientX: number): number {
  return startWidth + signOf(edge) * (clientX - startX);
}

// 非左右方向键返回 null，交调用方决定是否 preventDefault。
export function resizeKeyWidth(edge: ResizeEdge, width: number, key: string, shiftKey: boolean): number | null {
  if (key !== "ArrowLeft" && key !== "ArrowRight") return null;
  const step = shiftKey ? FAST_STEP_PX : STEP_PX;
  return width + signOf(edge) * (key === "ArrowRight" ? step : -step);
}

interface UseResizeHandleOptions {
  edge: ResizeEdge;
  /** 当前宽度 getter：键盘步进时用最新宽度，不依赖组件重渲染闭包。 */
  getWidth: () => number;
  onResize: (width: number) => void;
  /** 禁用时忽略按下与键盘调整（如侧栏收起态）。 */
  enabled?: boolean;
}

export function useResizeHandle({ edge, getWidth, onResize, enabled = true }: UseResizeHandleOptions) {
  const dragRef = useRef<{ startX: number; startW: number; pointerId: number } | null>(null);

  const handleResizeDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!enabled || e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    e.currentTarget.classList.add(shellStyles.dragging);
    dragRef.current = { startX: e.clientX, startW: getWidth(), pointerId: e.pointerId };
    e.preventDefault();
  };
  const handleResizeMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const s = dragRef.current;
    if (!s || s.pointerId !== e.pointerId) return;
    onResize(resizeDragWidth(edge, s.startW, s.startX, e.clientX));
  };
  const endResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragRef.current?.pointerId === e.pointerId) dragRef.current = null;
    e.currentTarget.classList.remove(shellStyles.dragging);
  };
  const handleResizeKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!enabled) return;
    const next = resizeKeyWidth(edge, getWidth(), e.key, e.shiftKey);
    if (next === null) return;
    e.preventDefault();
    onResize(next);
  };

  return { handleResizeDown, handleResizeMove, endResize, handleResizeKeyDown };
}
