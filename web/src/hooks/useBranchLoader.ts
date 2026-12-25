import { useCallback, useRef, type RefObject } from "react";
import { listBranches } from "../api/client";
import { loadBranchThreads, landBranchSummaries } from "../api/threads";
import type { Branch, Thread } from "../types";
import { log } from "../log";

// Branch 摘要加载与在途请求代次管理：删除/收起时递增代次，令在途响应回到时失效（防幽灵 Thread 行）。
export function useBranchLoader({
  openBranchIds,
  setBranches,
  setOpenBranchIds,
  setThreads,
  branchesRef,
  openBranchIdsRef,
}: {
  openBranchIds: string[];
  setBranches: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds: React.Dispatch<React.SetStateAction<string[]>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  branchesRef: RefObject<Branch[]>;
  openBranchIdsRef: RefObject<string[]>;
}) {
  // 已拉过摘要的Branch（区分"空 Branch"与"未加载"，避免重复拉摘要）。
  const loadedRef = useRef<Set<string>>(new Set());
  // 每 Branch 展开请求代次：删除/收起时递增，令在途响应回到时失效（防幽灵 Thread 行）。
  const branchLoadGenRef = useRef(new Map<string, number>());
  const bumpBranchLoadGen = useCallback((id: string) => {
    branchLoadGenRef.current.set(id, (branchLoadGenRef.current.get(id) ?? 0) + 1);
  }, []);

  // 首次展开才拉摘要：复核代次/分支存在/展开态再并入并集；失败不标 loaded 以便重试。
  const loadBranchOnce = useCallback(async (id: string): Promise<boolean> => {
    if (loadedRef.current.has(id)) return true;
    const target = branchesRef.current.find((b) => b.id === id);
    const gen = (branchLoadGenRef.current.get(id) ?? 0) + 1;
    branchLoadGenRef.current.set(id, gen);
    let summaries: Thread[];
    try {
      summaries = (await loadBranchThreads(target)).threads;
    } catch (e) {
      if (branchLoadGenRef.current.get(id) !== gen) return false;
      log.warn("app.expand_branch_failed", `展开 Branch 拉摘要失败 branch=${id}`, e);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return false;
    }
    if (
      branchLoadGenRef.current.get(id) !== gen ||
      !branchesRef.current.some((b) => b.id === id) ||
      !openBranchIdsRef.current.includes(id)
    ) return false;
    loadedRef.current.add(id);
    setThreads((prev) => landBranchSummaries(prev, id, summaries));
    return true;
  }, [branchesRef, openBranchIdsRef, setOpenBranchIds, setThreads]);

  // Branch 节点开合：纯节点操作，不碰主视图选中；首次展开懒加载该 Branch摘要并入并集。
  const handleToggleBranch = useCallback(async (id: string) => {
    const isOpen = openBranchIds.includes(id);
    if (isOpen) {
      bumpBranchLoadGen(id);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    setOpenBranchIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    await loadBranchOnce(id);
  }, [openBranchIds, bumpBranchLoadGen, setOpenBranchIds, loadBranchOnce]);

  // 按 id 直达某 Branch 下 Thread（收件箱跳转）：保证 Branch 展开且摘要已载入并集，
  // 否则 useAppHashSync 的「选中不在并集即降级空态」会把刚设的选中清掉。
  // 回 true=该 Branch 摘要已进并集（可安全选中）；false=拉取/落地失败（调用方不得选中）。
  const ensureBranchLoaded = useCallback(async (id: string): Promise<boolean> => {
    setOpenBranchIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    return loadBranchOnce(id);
  }, [setOpenBranchIds, loadBranchOnce]);

  // 刷 Branch 元数据真值（threadIds + activeThreadCount）：归档/取消归档与删除后后端已落盘，
  // 重拉一次即收敛，避免本地按事件增量推计数在多端/级联下漂移。
  const refreshBranches = useCallback(() => {
    listBranches()
      .then((brs) => setBranches(brs))
      .catch((e) => log.warn("app.branches_refresh_failed", "刷新 Branch 列表失败，保留本地状态", e));
  }, [setBranches]);

  // 新建 Branch 成功落点（原生框与手动回落共用）：追加进列表、展开、标记已加载。
  const adoptCreatedBranch = useCallback((nb: Branch) => {
    setBranches((prev) => [...prev, nb]);
    setOpenBranchIds((prev) => (prev.includes(nb.id) ? prev : [...prev, nb.id]));
    loadedRef.current.add(nb.id);
  }, [setOpenBranchIds, setBranches]);

  const handleSidebarToggleBranch = useCallback((id: string) => { void handleToggleBranch(id); }, [handleToggleBranch]);

  return { loadedRef, bumpBranchLoadGen, handleToggleBranch, ensureBranchLoaded, refreshBranches, adoptCreatedBranch, handleSidebarToggleBranch };
}
