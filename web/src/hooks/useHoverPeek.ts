import { useCallback, useEffect, useRef, useState, type RefObject } from "react";

// 底栏就地预展面板（ContextTree / InflightBadge）共用的开合状态机：
// hover 300ms 预展 + 移出 200ms 延时收 + click 钉住 + 聚焦即展 +
// Esc / 面板外 mousedown 关闭；触发按钮与面板挂在同一个 wrapRef 安全岛内。
// 计时器清理只碰 ref、收起只用稳定 setter，回调恒稳，避免消费组件每帧换引用。
const ENTER_DELAY_MS = 300;
const LEAVE_DELAY_MS = 200;

type PeekEscEvent = Pick<KeyboardEvent, "key" | "isComposing" | "keyCode" | "stopImmediatePropagation">;
type PeekEscTarget<E> = {
  addEventListener(type: "keydown", fn: (e: E) => void): void;
  removeEventListener(type: "keydown", fn: (e: E) => void): void;
};

// 多枚浮层共享一份「最近打开」栈：Esc 只由栈顶实例处理，并用 stopImmediatePropagation
// 掐断同 target 兄弟监听（stopPropagation 拦不住同 document 上的兄弟监听）。
// IME 组字豁免沿用 useEscapeKey 口径：isComposing / keyCode 229 时 Esc 归输入法取消候选。
function createPeekEscStack<E extends PeekEscEvent>(target: PeekEscTarget<E>) {
  const stack: (() => void)[] = [];
  return function attach(close: () => void): () => void {
    stack.push(close);
    const onKey = (e: E) => {
      if (e.key !== "Escape") return;
      if (e.isComposing || e.keyCode === 229) return;
      if (stack[stack.length - 1] !== close) return;
      e.stopImmediatePropagation();
      close();
    };
    target.addEventListener("keydown", onKey);
    return () => {
      target.removeEventListener("keydown", onKey);
      const idx = stack.indexOf(close);
      if (idx >= 0) stack.splice(idx, 1);
    };
  };
}

let attachPeekEsc: ReturnType<typeof createPeekEscStack<KeyboardEvent>> | undefined;
let peekEscDoc: Document | undefined;
function getPeekEscAttach() {
  // document 换实例（测试隔离 / 文档替换）时重建独立栈，避免沿用旧 target 的监听。
  if (!attachPeekEsc || peekEscDoc !== document) {
    peekEscDoc = document;
    attachPeekEsc = createPeekEscStack<KeyboardEvent>(document);
  }
  return attachPeekEsc;
}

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

  // 面板打开时入栈并挂 Esc 监听，关闭/卸载即出栈；树/徽标+面板是同一 ref 容器，点面板内不算“外面”。
  useEffect(() => {
    if (!open) return;
    return getPeekEscAttach()(close);
  }, [open, close]);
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
