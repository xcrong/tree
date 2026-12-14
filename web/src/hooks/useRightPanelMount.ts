import { useEffect, useState } from "react";

/**
 * 宽屏视口闸（≥1500px）：窄屏时面板被 CSS 隐藏但若仍挂载，它的 attach 会抢主槽写权，
 * 故 App 把 wideScreen 与进 showRightPanel——目标态关闭走延迟卸载断开 WS（CSS 隐藏规则保留兜底）。
 */
export function useWideScreen() {
  const [wideScreen, setWideScreen] = useState(() => window.matchMedia("(min-width: 1500px)").matches);
  useEffect(() => {
    const mq = window.matchMedia("(min-width: 1500px)");
    const update = () => setWideScreen(mq.matches);
    mq.addEventListener("change", update);
    window.addEventListener("resize", update);
    return () => {
      mq.removeEventListener("change", update);
      window.removeEventListener("resize", update);
    };
  }, []);
  return wideScreen;
}

/**
 * 右侧终端面板实际挂载态（含关闭动画期保留的那个 Thread）：
 * 目标态开时 tid 跟当前选中，关时保留原 tid 等列宽过渡（210ms）走完再卸载，
 * 内容与列宽同步消失、断开 WS。渲染期对齐目标态是 React 推荐的派生状态模式，免 effect 里同步 setState。
 */
export function useRightPanelMount(showRightPanel: boolean, selectedThreadId: string) {
  const [panelMount, setPanelMount] = useState<{ tid: string } | null>(null);
  if (showRightPanel && panelMount?.tid !== selectedThreadId) {
    setPanelMount({ tid: selectedThreadId });
  }
  useEffect(() => {
    if (showRightPanel || !panelMount) return;
    const t = window.setTimeout(() => setPanelMount(null), 210);
    return () => window.clearTimeout(t);
  }, [showRightPanel, panelMount]);
  return panelMount;
}
