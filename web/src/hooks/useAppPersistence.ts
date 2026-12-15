import { useEffect } from "react";
import { log } from "../log";
import {
  OPEN_BRANCHES_KEY,
  RIGHT_PANEL_WIDTH_KEY,
  SEL_THREAD_KEY,
  SIDEBAR_KEY,
  SIDEBAR_WIDTH_KEY,
} from "../utils/appStorage";
import { TABS_BY_THREAD_KEY, type ThreadTabs } from "../utils/mainView";

// App 布局/选中偏好的落盘：展开态、侧栏开合与宽度、右侧面板宽度、主视图 Tab 与
// 选中 Thread 切变即写 localStorage，刷新恢复（启动时做存在性过滤，见 useAppStartup）。
export function useAppPersistence({
  openBranchIds,
  sidebarOpen,
  sidebarWidth,
  rightPanelWidth,
  tabsByThread,
  selectedThreadId,
}: {
  openBranchIds: string[];
  sidebarOpen: boolean;
  sidebarWidth: number;
  rightPanelWidth: number;
  tabsByThread: Record<string, ThreadTabs>;
  selectedThreadId: string;
}) {
  // 展开态持久化：切开合即写 localStorage，刷新恢复（启动时做存在性过滤）。
  useEffect(() => {
    try {
      localStorage.setItem(OPEN_BRANCHES_KEY, JSON.stringify(openBranchIds));
    } catch (e) {
      log.warn("storage.write_failed", "展开态持久化失败，不影响本次展开 key=" + OPEN_BRANCHES_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [openBranchIds]);
  useEffect(() => {
    // 手机抽屉的开关不落盘，避免覆盖桌面侧栏偏好。
    if (window.matchMedia("(max-width: 768px)").matches) return;
    try {
      localStorage.setItem(SIDEBAR_KEY, sidebarOpen ? "1" : "0");
    } catch (e) {
      log.warn("storage.write_failed", "侧栏开合持久化失败，不影响本次切换 key=" + SIDEBAR_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarOpen]);
  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_WIDTH_KEY, String(sidebarWidth));
    } catch (e) {
      log.warn("storage.write_failed", "侧栏宽度持久化失败，不影响本次拖拽 key=" + SIDEBAR_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(RIGHT_PANEL_WIDTH_KEY, String(rightPanelWidth));
    } catch (e) {
      log.warn("storage.write_failed", "右侧终端面板宽度持久化失败，不影响本次拖拽 key=" + RIGHT_PANEL_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [rightPanelWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(TABS_BY_THREAD_KEY, JSON.stringify(tabsByThread));
      // 旧版本的单值模型已失效：留着只会让回退版本读到错结构的记忆，顺手清掉。
      localStorage.removeItem("tree.mainViewByThread");
      localStorage.removeItem("tree.mainView");
      // 面板开合已并入 tabsByThread 按 Thread 存，旧全局单值键顺手清掉。
      localStorage.removeItem("tree.rightPanelOpen");
    } catch (e) {
      log.warn("storage.write_failed", "主视图 Tab 持久化/旧键清理失败，不影响本次切换 key=" + TABS_BY_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [tabsByThread]);
  useEffect(() => {
    try {
      if (selectedThreadId) localStorage.setItem(SEL_THREAD_KEY, selectedThreadId);
    } catch (e) {
      log.warn("storage.write_failed", "选中 Thread 持久化失败，不影响本次选中 key=" + SEL_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [selectedThreadId]);
}
