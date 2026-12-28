import { useCallback, useEffect, useRef } from "react";
import { t } from "../i18n";
import { resolveThreadTabs, type ThreadTabs } from "../utils/mainView";
import shellStyles from "../components/shell.module.css";
import streamStyles from "../components/stream.module.css";

// 右侧面板开关钮回焦：焦点落 body/面板关闭后把焦点送回开关钮（两处共用）。
function focusPanelToggle(): void {
  document.querySelector<HTMLElement>(`[aria-label="${t("右侧终端面板开关")}"]`)?.focus();
}

// 面板焦点接管：切 Thread 时「人还在面板 xterm 里」的识别 + 关面板后的焦点归位。
// 原本内联在 App 的两段 effect 与 restoreFocusAfterPanelClose 收敛到这里，口径不变：
// - focusin 镜像当前焦点是否在面板内，指针按下 capture 另记按下那刻的归属（鼠标点侧栏
//   切 Thread 时按钮会先抢焦点，只看提交后的 activeElement 会漏掉这一路）；
// - 切 Thread 提交后焦点已落 body（或按下时就在面板里）且非移动端时，Thread Tab 在场
//   借 pendingFocus 由 TailInput 聚焦末尾自清，否则下一帧回面板开关钮。
export function usePanelFocus({
  selectedThreadId,
  tabsByThread,
  setPendingFocusThreadId,
}: {
  selectedThreadId: string;
  tabsByThread: Record<string, ThreadTabs>;
  setPendingFocusThreadId: React.Dispatch<React.SetStateAction<string | null>>;
}) {
  // 焦点是否在右侧面板内（focusin 镜像）：切 Thread 提交后旧格已卸载、焦点落 body 时靠它认出「人还在终端里」。
  const panelFocusRef = useRef(false);
  // 指针按下那刻的焦点归属（capture 先于按钮聚焦）：鼠标点侧栏切 Thread 时按钮会先抢焦点，
  // 只看提交后的 activeElement 会漏掉「刚还在面板 xterm 里」这一路。
  const panelPointerRef = useRef<{ inPanel: boolean; at: number }>({ inPanel: false, at: 0 });
  const prevSelectedRef = useRef(selectedThreadId);
  // 下一帧回焦的 raf 句柄：卸载时取消，避免对已卸载组件置位/聚焦。
  const rafRef = useRef(0);
  const scheduleFrame = useCallback((fn: () => void) => {
    if (rafRef.current) cancelAnimationFrame(rafRef.current);
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = 0;
      fn();
    });
  }, []);
  // 面板焦点镜像：focusin 持续记「焦点是否在面板内」，指针按下 capture 另记按下那刻的归属（见 panelPointerRef）。
  useEffect(() => {
    const onFocusIn = (e: FocusEvent) => {
      panelFocusRef.current = e.target instanceof HTMLElement && e.target.closest(`.${shellStyles.rightPanel}`) !== null;
    };
    const onPointerDown = () => {
      const ae = document.activeElement;
      panelPointerRef.current = {
        inPanel: ae instanceof HTMLElement && ae.closest(`.${shellStyles.rightPanel}`) !== null,
        at: Date.now(),
      };
    };
    document.addEventListener("focusin", onFocusIn);
    document.addEventListener("pointerdown", onPointerDown, true);
    return () => {
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("pointerdown", onPointerDown, true);
      if (rafRef.current) cancelAnimationFrame(rafRef.current);
    };
  }, []);
  // 切 Thread 时人还在面板 xterm 里：新 Thread 视图提交后把焦点送进编辑器（借 pendingFocus 入口，
  // TailInput 聚焦末尾即自清；移动端原逻辑只认新建流且面板在移动端不存在，故桌面限定、不动自动清）。
  useEffect(() => {
    const prev = prevSelectedRef.current;
    prevSelectedRef.current = selectedThreadId;
    if (prev === selectedThreadId || !selectedThreadId) return;
    const ptr = panelPointerRef.current;
    const fromPointer = ptr.inPanel && Date.now() - ptr.at < 2000;
    panelPointerRef.current = { inPanel: false, at: 0 };
    const focusLost = !document.activeElement || document.activeElement === document.body;
    const wasInPanel = fromPointer || (panelFocusRef.current && focusLost);
    panelFocusRef.current = false;
    if (!wasInPanel) return;
    if (window.matchMedia("(max-width: 768px)").matches) return;
    if (resolveThreadTabs(tabsByThread, selectedThreadId).active === "thread") {
      // 下一帧再置位：等新 Thread 视图先提交挂载，TailInput 消费时编辑器必在场，聚焦不落空。
      scheduleFrame(() => setPendingFocusThreadId(selectedThreadId));
    } else if (focusLost) {
      // 非 Thread Tab 无编辑器可去：焦点已落 body 时回面板开关钮，焦点在别处（侧栏按钮）则不抢。
      scheduleFrame(focusPanelToggle);
    }
  }, [selectedThreadId, tabsByThread, setPendingFocusThreadId, scheduleFrame]);

  // 关面板焦点归位（× / 最后窗格 exit / 开关钮关闭共用）：焦点在面板内、开关钮上或已落 body 时才接管，
  // 免得程序化关闭抢走别处正在用的焦点；Thread Tab 在场时借 pendingFocus 由 TailInput 聚焦末尾自清，
  // 否则下一帧（提交后）回面板开关钮，避免 inert/卸载把焦点留在正在消失的节点上。
  const restoreFocusAfterPanelClose = useCallback(() => {
    const ae = document.activeElement;
    const inPanel = ae instanceof HTMLElement && ae.closest(`.${shellStyles.rightPanel}`) !== null;
    const onToggle = ae instanceof HTMLElement && ae.closest(`[aria-label="${t("右侧终端面板开关")}"]`) !== null;
    if (!inPanel && !onToggle && ae && ae !== document.body) return;
    if (selectedThreadId && document.querySelector(`.${shellStyles.main} .${streamStyles.tailEditor}`)) {
      setPendingFocusThreadId(selectedThreadId);
      return;
    }
    scheduleFrame(focusPanelToggle);
  }, [selectedThreadId, setPendingFocusThreadId, scheduleFrame]);

  return { restoreFocusAfterPanelClose };
}
