import { useEffect, useRef } from "react";

// Esc 关闭小原语（确认卡/浮层面板共用）：只在 Esc 上触发，IME 组字期豁免
// （isComposing / keyCode 229 时 Esc 是取消候选的原生语义，不是关浮层）。
// capture=true 走捕获阶段（先于内层输入拦截）；preventDefault/stopPropagation 按调用方原行为开关。
export function useEscapeKey(
  enabled: boolean,
  onEscape: () => void,
  opts?: { capture?: boolean; preventDefault?: boolean; stopPropagation?: boolean },
): void {
  const cbRef = useRef(onEscape);
  useEffect(() => {
    cbRef.current = onEscape;
  }, [onEscape]);
  const capture = opts?.capture === true;
  const preventDefault = opts?.preventDefault === true;
  const stopPropagation = opts?.stopPropagation === true;
  useEffect(() => {
    if (!enabled) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (e.isComposing || e.keyCode === 229) return;
      if (preventDefault) e.preventDefault();
      if (stopPropagation) e.stopPropagation();
      cbRef.current();
    };
    document.addEventListener("keydown", onKey, capture);
    return () => document.removeEventListener("keydown", onKey, capture);
  }, [enabled, capture, preventDefault, stopPropagation]);
}
