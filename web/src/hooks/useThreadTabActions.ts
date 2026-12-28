import { useCallback, type Dispatch, type SetStateAction } from "react";
import { activateTab, addTerminal, closeTab, openDiff, openFiles, type TabId, type ThreadTabs } from "../utils/mainView";

// Thread 的 Tab 操作收口：选中为空时直接忽略，保证切空态时点 Tab 不写脏记忆。
// Diff 单例语义（已存在只聚焦）由 openDiff 内部保证，这里只透出调用点。
export function useThreadTabActions(
  selectedThreadId: string,
  setTabsByThread: Dispatch<SetStateAction<Record<string, ThreadTabs>>>,
) {
  const handleActivateTab = useCallback(
    (id: TabId) => {
      if (!selectedThreadId) return;
      setTabsByThread((prev) => activateTab(prev, selectedThreadId, id));
    },
    [selectedThreadId, setTabsByThread],
  );
  // 底栏 git 状态点进来：改动单例，已存在只聚焦；× 关掉后可再点重建。
  const handleOpenDiff = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => openDiff(prev, selectedThreadId));
  }, [selectedThreadId, setTabsByThread]);
  const handleOpenFiles = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => openFiles(prev, selectedThreadId));
  }, [selectedThreadId, setTabsByThread]);
  const handleAddTerminal = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => addTerminal(prev, selectedThreadId));
  }, [selectedThreadId, setTabsByThread]);
  const handleCloseTab = useCallback(
    (id: TabId) => {
      if (!selectedThreadId) return;
      setTabsByThread((prev) => closeTab(prev, selectedThreadId, id));
    },
    [selectedThreadId, setTabsByThread],
  );
  return { handleActivateTab, handleOpenDiff, handleOpenFiles, handleAddTerminal, handleCloseTab };
}
