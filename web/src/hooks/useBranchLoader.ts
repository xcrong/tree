import { useCallback, useRef, type RefObject } from "react";
import { listBranches } from "../api/client";
import { loadBranchThreads, landBranchSummaries } from "../api/threads";
import type { Branch, Thread } from "../types";
import { log } from "../log";

// Branch 摘要加载与在途请求代次管理：删除/收起时递增代次，令在途响应回到时失效（防幽灵 Thread 行）。
export function useBranchLoader({
  branches,
  openBranchIds,
  setBranches,
  setOpenBranchIds,
  setThreads,
  branchesRef,
  openBranchIdsRef,
}: {
  branches: Branch[];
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

  // Branch 节点开合：纯节点操作，不碰主视图选中；首次展开懒加载该 Branch摘要并入并集。
  const handleToggleBranch = useCallback(async (id: string) => {
    const isOpen = openBranchIds.includes(id);
    if (isOpen) {
      bumpBranchLoadGen(id);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    setOpenBranchIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    if (loadedRef.current.has(id)) return;
    const target = branches.find((b) => b.id === id);
    const gen = (branchLoadGenRef.current.get(id) ?? 0) + 1;
    branchLoadGenRef.current.set(id, gen);
    // loadBranchThreads 走摘要接口，返回空即该 Branch暂无 Thread；拉取失败回滚展开态以便重试。
    let summaries: Thread[];
    try {
      summaries = (await loadBranchThreads(target)).threads;
    } catch (e) {
      if (branchLoadGenRef.current.get(id) !== gen) return;
      log.warn("app.expand_branch_failed", `展开 Branch 拉摘要失败 branch=${id}`, e);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    // 在途期间该 Branch 可能已被本地/SSE 删除或收起：复核代次、分支存在与展开态再落地。
    if (
      branchLoadGenRef.current.get(id) !== gen ||
      !branchesRef.current.some((b) => b.id === id) ||
      !openBranchIdsRef.current.includes(id)
    ) return;
    loadedRef.current.add(id);
    setThreads((prev) => landBranchSummaries(prev, id, summaries));
  }, [branches, openBranchIds, bumpBranchLoadGen, openBranchIdsRef, setOpenBranchIds, setThreads, branchesRef]);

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

  return { loadedRef, bumpBranchLoadGen, handleToggleBranch, refreshBranches, adoptCreatedBranch, handleSidebarToggleBranch };
}
