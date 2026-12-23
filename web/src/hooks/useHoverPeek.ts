import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { useEscapeKey } from "./useEscapeKey";

// 底栏就地预展面板（ContextTree / InflightBadge）共用的开合状态机：
// hover 300ms 预展 + 移出 200ms 延时收 + click 钉住 + 聚焦即展 +
// Esc / 面板外 mousedown 关闭；触发按钮与面板挂在同一个 wrapRef 安全岛内。
// 计时器清理只碰 ref、收起只用稳定 setter，回调恒稳，避免消费组件每帧换引用。
const ENTER_DELAY_MS = 300;
const LEAVE_DELAY_MS = 200;

export function useHoverPeek(): {
  wrapRef: RefObject<HTMLSpanElement | null>;
  open: boolean;
  pinned: boolean;
  onEnter: () => void;
  onLeave: () => void;
  onTogglePin: () => void;
  onFocus: () => void;
} {
  const wrapRef = useRef<HTMLSpanElement | null>(null);
  const enterTimer = useRef<number | undefined>(undefined);
  const leaveTimer = useRef<number | undefined>(undefined);
  const [pinned, setPinned] = useState(false);
  const [preview, setPreview] = useState(false);
  const open = pinned || preview;

  const clearEnter = useCallback(() => {
    if (enterTimer.current !== undefined) window.clearTimeout(enterTimer.current);
    enterTimer.current = undefined;
  }, []);
  const clearLeave = useCallback(() => {
    if (leaveTimer.current !== undefined) window.clearTimeout(leaveTimer.current);
    leaveTimer.current = undefined;
  }, []);
  const close = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned(false);
    setPreview(false);
  }, [clearEnter, clearLeave]);

  // 面板打开时 Esc 收起（IME 组字豁免走 useEscapeKey）；树/徽标+面板是同一 ref 容器，点面板内不算“外面”。
  useEscapeKey(open, close);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (wrapRef.current && e.target instanceof Node && !wrapRef.current.contains(e.target)) close();
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open, close]);
  useEffect(() => () => { clearEnter(); clearLeave(); }, [clearEnter, clearLeave]);

  // hover 300ms 预展；移出 200ms 延时收（钉住态由 pinned 保住），给按钮→面板之间留移动余量。
  const onEnter = useCallback(() => {
    clearLeave();
    if (!pinned && enterTimer.current === undefined) {
      enterTimer.current = window.setTimeout(() => { enterTimer.current = undefined; setPreview(true); }, ENTER_DELAY_MS);
    }
  }, [clearLeave, pinned]);
  const onLeave = useCallback(() => {
    clearEnter();
    if (leaveTimer.current === undefined) {
      leaveTimer.current = window.setTimeout(() => { leaveTimer.current = undefined; setPreview(false); }, LEAVE_DELAY_MS);
    }
  }, [clearEnter]);
  const onTogglePin = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned((v) => !v);
    setPreview(false);
  }, [clearEnter, clearLeave]);
  const onFocus = useCallback(() => {
    clearLeave();
    setPreview(true);
  }, [clearLeave]);

  return { wrapRef, open, pinned, onEnter, onLeave, onTogglePin, onFocus };
}
