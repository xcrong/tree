import { useCallback, useRef, useState } from "react";
import { clampSidebarWidth } from "../components/Sidebar";
import { clampRightPanelWidth } from "../components/AppChrome";
import { SIDEBAR_KEY, SIDEBAR_WIDTH_KEY, RIGHT_PANEL_WIDTH_KEY, readString } from "../utils/appStorage";
import { setThreadPanelOpen, type ThreadTabs } from "../utils/mainView";
import { isSuperThread } from "../utils/superThread";
import { usePanelFocus } from "./usePanelFocus";
import { useRightPanelMount, useWideScreen } from "./useRightPanelMount";
import { useScrollMemory } from "./useScrollMemory";
import type { Thread } from "../types";

// 布局/resize 与滚动记忆接线：侧栏开合/宽度、右面板目标态与实际挂载、面板焦点归位、Thread 滚动位置。
export function useAppLayout({
  selectedThreadId,
  tabsByThread,
  rightPanelOpen,
  activeTab,
  branchesCount,
  threads,
  setTabsByThread,
}: {
  selectedThreadId: string;
  tabsByThread: Record<string, ThreadTabs>;
  rightPanelOpen: boolean;
  activeTab: string;
  branchesCount: number;
  threads: Thread[];
  setTabsByThread: React.Dispatch<React.SetStateAction<Record<string, ThreadTabs>>>;
}) {
  const [sidebarOpen, setSidebarOpen] = useState(() => {
    // 手机上侧栏是抽屉：默认关并唤出，不沿用桌面展开偏好（回桌面再恢复）。
    if (window.matchMedia("(max-width: 720px)").matches) return false;
    return readString(SIDEBAR_KEY) !== "0";
  });
  // 侧栏展开宽度：拖拽改宽即写，收起态不参与 grid（collapsed 恒 48px）。
  const [sidebarWidth, setSidebarWidth] = useState(() => clampSidebarWidth(Number(readString(SIDEBAR_WIDTH_KEY))));
  // 右侧终端面板开合按 Thread 存（tabs.panelOpen，与终端 Tab 同一隔离口径）；宽度是看屏习惯，全局落盘。
  const [rightPanelWidth, setRightPanelWidth] = useState(() => clampRightPanelWidth(Number(readString(RIGHT_PANEL_WIDTH_KEY))));
  // 移动端侧栏新建后的输入聚焦：只记刚建出的 thread id，TailInput 聚焦一次即消费清掉；
  // 桌面端不设值，保持原行为；切 Thread回看旧 thread 不会再抢焦点。
  const [pendingFocusThreadId, setPendingFocusThreadId] = useState<string | null>(null);
  const wideScreen = useWideScreen();
  // 面板目标态（列宽用）；实际挂载由 useRightPanelMount 延迟卸载管。
  // 右面板就是终端面板（按 threadId）：Super 线程无 Branch 也可用，故除了 branchesCount 还给 super 放行。
  const superSelected = isSuperThread(threads.find((t) => t.id === selectedThreadId));
  const showRightPanel = rightPanelOpen && wideScreen && selectedThreadId !== "" && (branchesCount > 0 || superSelected);
  const panelMount = useRightPanelMount(showRightPanel, selectedThreadId);
  const { restoreFocusAfterPanelClose } = usePanelFocus({
    selectedThreadId,
    tabsByThread,
    setPendingFocusThreadId,
  });

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const scrollRevision = selectedThreadId
    ? `${threads.find((t) => t.id === selectedThreadId)?.messages?.length ?? -1}:${threads.find((t) => t.id === selectedThreadId)?.status ?? ""}`
    : "none";
  useScrollMemory(scrollRef, selectedThreadId, activeTab === "thread", scrollRevision);

  const handleSidebarToggle = useCallback(() => setSidebarOpen((v) => !v), []);
  const handleSidebarResize = useCallback((w: number) => { setSidebarWidth(clampSidebarWidth(w)); }, []);
  const handleToggleRightPanel = useCallback(() => {
    if (!selectedThreadId) return;
    const willOpen = !rightPanelOpen;
    setTabsByThread((prev) => setThreadPanelOpen(prev, selectedThreadId, willOpen));
    if (!willOpen) restoreFocusAfterPanelClose();
  }, [selectedThreadId, rightPanelOpen, restoreFocusAfterPanelClose, setTabsByThread]);
  const handleCloseRightPanel = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => setThreadPanelOpen(prev, selectedThreadId, false));
    restoreFocusAfterPanelClose();
  }, [selectedThreadId, restoreFocusAfterPanelClose, setTabsByThread]);
  const handleRightPanelResize = useCallback((w: number) => { setRightPanelWidth(clampRightPanelWidth(w)); }, []);
  // 新建聚焦消费：TailInput 聚焦一次即清，免得切走再回来又抢焦点。
  const handleFocusConsumed = useCallback(() => setPendingFocusThreadId(null), []);

  return {
    sidebarOpen,
    setSidebarOpen,
    sidebarWidth,
    rightPanelWidth,
    pendingFocusThreadId,
    setPendingFocusThreadId,
    showRightPanel,
    panelMount,
    scrollRef,
    handleSidebarToggle,
    handleSidebarResize,
    handleToggleRightPanel,
    handleCloseRightPanel,
    handleRightPanelResize,
    handleFocusConsumed,
  };
}
