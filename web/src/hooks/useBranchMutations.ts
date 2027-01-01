import { useCallback, useRef, useState, type RefObject } from "react";
import {
  archiveBranch,
  createBranch,
  createThread,
  deleteBranch,
  forkThread,
  toErrorMessage,
  newIdempotencyKey,
} from "../api/client";
import { landThreadFull } from "../api/threads";
import { log } from "../log";
import { t } from "../i18n";
import type { Branch, SetBackend, Thread } from "../types";
import { activateTab, type ThreadTabs } from "../utils/mainView";
import { forgetScroll } from "./useScrollMemory";
import { showToast } from "../utils/toast";
import { focusAfterDeleteBranch } from "../utils/focusFallback";

// Branch/Thread 新建、分叉与 Branch 删除：落点统一（展开 Branch、landThreadFull、切选中），
// 删除走函数式更新与代次失效，焦点按展示序回落。
// 新建 Branch 以 FolderBrowser（远端目录浏览）为主路径；原生系统框仅在弹窗里作备选按钮。
export function useBranchMutations({
  online,
  branches,
  activeBranch,
  loadedRef,
  adoptCreatedBranch,
  bumpBranchLoadGen,
  removeThreadTabs,
  recentRef,
  branchesRef,
  threadsRef,
  openBranchIds,
  refreshBranches,
  setBackend,
  setBranches,
  setThreads,
  setOpenBranchIds,
  setSelectedThreadId,
  setTabsByThread,
  setPendingFocusThreadId,
  setSidebarOpen,
  touchRecent,
  residentKeepIds,
}: {
  online: boolean;
  branches: Branch[];
  activeBranch?: Branch;
  loadedRef: RefObject<Set<string>>;
  adoptCreatedBranch: (nb: Branch) => void;
  bumpBranchLoadGen: (id: string) => void;
  removeThreadTabs: (drop: Set<string>) => void;
  recentRef: RefObject<string[]>;
  branchesRef: RefObject<Branch[]>;
  threadsRef: RefObject<Thread[]>;
  openBranchIds: string[];
  refreshBranches: () => void;
  setBackend: SetBackend;
  setBranches: React.Dispatch<React.SetStateAction<Branch[]>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setOpenBranchIds: React.Dispatch<React.SetStateAction<string[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setTabsByThread: React.Dispatch<React.SetStateAction<Record<string, ThreadTabs>>>;
  setPendingFocusThreadId: React.Dispatch<React.SetStateAction<string | null>>;
  setSidebarOpen: React.Dispatch<React.SetStateAction<boolean>>;
  touchRecent: (id: string) => void;
  residentKeepIds: () => Set<string>;
}) {
  // 文件夹浏览器开合与建 Branch 在途态（取消/关闭静默收场，不弹原生框也不回落手打表单）。
  const [folderBrowserOpen, setFolderBrowserOpen] = useState(false);
  const [branchCreating, setBranchCreating] = useState(false);
  // 空库「新建 Thread」触发的后续意图：建完 Branch 后继续自动建 Thread（保留原 handleCreate 语义）。
  const pendingThreadRef = useRef(false);

  // 新建 Thread：绑定由后端按设置层默认模型解析（[defaults.master]，空回落全局当前选择）；
  // 底栏改模型只影响当时所在 Thread，不随新 Thread 继承。
  // 空标题后端回退占位，首轮成功后自动改写。工作区不再前端绑定，后端从 Branch 快照派生。
  const createThreadForBranch = useCallback(async (bid: string): Promise<boolean> => {
    try {
      const nt = await createThread(bid, {});
      setBranches((prev) => prev.map((b) =>
        b.id === bid && !b.threadIds.includes(nt.id)
          ? { ...b, threadIds: [...b.threadIds, nt.id], activeThreadCount: b.activeThreadCount + 1 }
          : b));
      // 多个 Branch 并集：建 Branch展开（防收起看不见），新 Thread 直接并入，主视图切过去。
      setOpenBranchIds((prev) => (prev.includes(bid) ? prev : [...prev, bid]));
      loadedRef.current.add(bid);
      touchRecent(nt.id);
      setThreads((prev) => landThreadFull(prev, nt, { keep: residentKeepIds(), upsert: true }));
      setSelectedThreadId(nt.id);
      // 手机抽屉里新建即回主区并聚焦输入（桌面侧栏常驻，不关不抢焦点）。
      if (window.matchMedia("(max-width: 720px)").matches) {
        setSidebarOpen(false);
        setPendingFocusThreadId(nt.id);
      }
      setBackend("idle", t("connected（/api）"));
      return true;
    } catch (e) {
      log.warn("app.create_thread_failed", "新建 Thread 失败 branch=" + bid, e);
      const msg = t("新建 Thread 失败：{msg}", { msg: toErrorMessage(e) });
      setBackend("failed", msg);
      showToast(msg, "error");
      return false;
    }
  }, [
    touchRecent,
    residentKeepIds,
    setPendingFocusThreadId,
    setBackend,
    setOpenBranchIds,
    loadedRef,
    setSelectedThreadId,
    setBranches,
    setThreads,
    setSidebarOpen,
  ]);

  // 目录选完后的统一落点：采纳 Branch、关浏览器；若来自空库「新建 Thread」，紧接着建 Thread。
  const finishCreatedBranch = useCallback(async (nb: Branch) => {
    adoptCreatedBranch(nb);
    setFolderBrowserOpen(false);
    setBackend("idle", t("connected（/api）"));
    if (pendingThreadRef.current) {
      pendingThreadRef.current = false;
      await createThreadForBranch(nb.id);
    }
  }, [adoptCreatedBranch, setBackend, createThreadForBranch]);

  const createBranchFrom = useCallback(async (req: { path?: string }): Promise<Branch | null> => {
    if (branchCreating) return null;
    setBranchCreating(true);
    try {
      const nb = await createBranch(req);
      await finishCreatedBranch(nb);
      return nb;
    } catch (e) {
      log.warn("app.create_branch_failed", "新建 Branch 失败", e);
      const msg = t("新建 Branch 失败：{msg}", { msg: toErrorMessage(e) });
      setBackend("failed", msg);
      showToast(msg, "error");
      return null;
    } finally {
      setBranchCreating(false);
    }
  }, [branchCreating, finishCreatedBranch, setBackend]);

  const handleFolderSelect = useCallback((p: string) => { void createBranchFrom({ path: p }); }, [createBranchFrom]);
  const handleTempBranch = useCallback(() => { void createBranchFrom({}); }, [createBranchFrom]);

  const handleCloseFolderBrowser = useCallback(() => {
    pendingThreadRef.current = false;
    setFolderBrowserOpen(false);
  }, []);

  // 无 Branch（空库）时先引导新建 Branch；pending intent 让建完 Branch 后继续自动建 Thread。
  const handleCreate = useCallback(async (branchId?: string): Promise<boolean> => {
    if (!online) return false;
    const bid = branchId ?? activeBranch?.id ?? branches[0]?.id ?? "";
    if (!bid) {
      pendingThreadRef.current = true;
      setFolderBrowserOpen(true);
      return false;
    }
    return createThreadForBranch(bid);
  }, [online, activeBranch, branches, createThreadForBranch]);

  // Fork 是写操作：同一按钮快速连点只允许一个请求在途，避免创建多个重复 Thread。
  const forkInFlightRef = useRef(false);

  // 从某条用户消息分叉：后端新建主 Thread 并继承前缀；复用新建的落点逻辑
  //（Branch 关联展开、landThreadFull、切选中），另切回 thread Tab 并聚焦输入框，不自动发送。
  const handleFork = useCallback(async (sourceId: string, messageIndex: number) => {
    if (forkInFlightRef.current) return;
    forkInFlightRef.current = true;
    try {
      const nt = await forkThread(sourceId, messageIndex, newIdempotencyKey());
      setBranches((prev) => prev.map((b) =>
        b.id === nt.branchId && !b.threadIds.includes(nt.id)
          ? { ...b, threadIds: [...b.threadIds, nt.id], activeThreadCount: b.activeThreadCount + 1 }
          : b));
      setOpenBranchIds((prev) => (prev.includes(nt.branchId) ? prev : [...prev, nt.branchId]));
      loadedRef.current.add(nt.branchId);
      touchRecent(nt.id);
      setThreads((prev) => landThreadFull(prev, nt, { keep: residentKeepIds(), upsert: true }));
      setSelectedThreadId(nt.id);
      setTabsByThread((prev) => activateTab(prev, nt.id, "thread"));
      setPendingFocusThreadId(nt.id);
      setBackend("idle", t("connected（/api）"));
    } catch (e) {
      log.warn("app.fork_thread_failed", `从消息分叉失败 thread=${sourceId} index=${messageIndex}`, e);
      showToast(t("分叉失败：{msg}", { msg: toErrorMessage(e) }), "error");
    } finally {
      forkInFlightRef.current = false;
    }
  }, [touchRecent, residentKeepIds, setPendingFocusThreadId, setBackend, loadedRef, setOpenBranchIds, setSelectedThreadId, setBranches, setTabsByThread, setThreads]);

  // 删 Branch 已过 Sidebar 就地弹窗两步确认，此处直接执行；
  // 级联语义：DELETE Branch 删 Branch 下整棵子树，本地同步摘 Branch + 摘其下 Thread，SSE branch.deleted 兜底跨端。
  // 同 handleDelete：await 期间 SSE 可能已并发摘除/新增，回写全走函数式更新，
  // 子树集与展示序按最新快照算，不用点击时的 branches/threads 闭包整表回写。
  const handleDeleteBranch = useCallback(
    async (branchId: string) => {
      if (!branchesRef.current.some((b) => b.id === branchId)) return;
      try {
        await deleteBranch(branchId);
      } catch (e) {
        log.warn("app.delete_branch_failed", "删除 Branch 失败 branch=" + branchId, e);
        const msg = t("删除 Branch 失败：{msg}", { msg: toErrorMessage(e) });
        setBackend("failed", msg);
        showToast(msg, "error");
        return;
      }
      // 递增该 Branch 的加载代次：在途展开响应回到时一看代次就不落地。
      bumpBranchLoadGen(branchId);
      const drop = new Set(
        threadsRef.current.filter((t) => t.branchId === branchId).map((t) => t.id),
      );
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      removeThreadTabs(drop);
      setBranches((prev) => prev.filter((b) => b.id !== branchId));
      setThreads((prev) => prev.filter((t) => t.branchId !== branchId));
      setOpenBranchIds((prev) => prev.filter((id) => id !== branchId));
      loadedRef.current.delete(branchId);
      const nextBranches = branchesRef.current.filter((b) => b.id !== branchId);
      const nextThreads = threadsRef.current.filter((t) => t.branchId !== branchId);
      setSelectedThreadId((prev) =>
        focusAfterDeleteBranch(nextBranches, openBranchIds, nextThreads, branchId, prev, threadsRef.current),
      );
      setBackend("idle", t("connected（/api）"));
    },
    [openBranchIds, removeThreadTabs, bumpBranchLoadGen, recentRef, setBackend, branchesRef, setOpenBranchIds, loadedRef, setSelectedThreadId, setBranches, threadsRef, setThreads],
  );

  // 归档/取消归档 Branch：归档级联归档其下整棵子树（本地只翻 Branch 自身、收展开态并回落焦点，
  // 各 Thread 的 archived 状态由 SSE thread.archived 逐条收敛）；取消归档只恢复 Branch（threads 保持归档），
  // 之后展开该 Branch 会按 loadedRef 已清重新拉服务端真值摘要。两条路都以 refreshBranches 收敛计数。
  const handleArchiveBranch = useCallback(
    async (branchId: string, archived: boolean) => {
      if (!branchesRef.current.some((b) => b.id === branchId)) return;
      try {
        await archiveBranch(branchId, archived);
      } catch (e) {
        log.warn("app.archive_branch_failed", `${archived ? "归档" : "取消归档"} Branch 失败 branch=${branchId}`, e);
        const msg = archived
          ? t("归档 Branch 失败：{msg}", { msg: toErrorMessage(e) })
          : t("取消归档 Branch 失败：{msg}", { msg: toErrorMessage(e) });
        setBackend("failed", msg);
        showToast(msg, "error");
        return;
      }
      setBranches((prev) => prev.map((b) => (b.id === branchId ? { ...b, archived } : b)));
      if (archived) {
        bumpBranchLoadGen(branchId);
        loadedRef.current.delete(branchId);
        setOpenBranchIds((prev) => prev.filter((id) => id !== branchId));
        // 焦点在归档 Branch 内时按展示序回落（先摘展开态再算可见序，与删 Branch 同口径）。
        const restOpen = openBranchIds.filter((id) => id !== branchId);
        setSelectedThreadId((prev) =>
          focusAfterDeleteBranch(branchesRef.current, restOpen, threadsRef.current, branchId, prev, threadsRef.current),
        );
      }
      refreshBranches();
      setBackend("idle", t("connected（/api）"));
    },
    [bumpBranchLoadGen, loadedRef, openBranchIds, refreshBranches, branchesRef, setBackend, setBranches, setOpenBranchIds, setSelectedThreadId, threadsRef],
  );

  const handleSidebarCreateThread = useCallback((bid: string) => { void handleCreate(bid); }, [handleCreate]);
  const handleSidebarDeleteBranch = useCallback((id: string) => { void handleDeleteBranch(id); }, [handleDeleteBranch]);
  const handleSidebarArchiveBranch = useCallback((id: string, archived: boolean) => { void handleArchiveBranch(id, archived); }, [handleArchiveBranch]);
  const handleSidebarCreateBranch = useCallback(() => {
    pendingThreadRef.current = false;
    setFolderBrowserOpen(true);
  }, []);

  return {
    folderBrowserOpen,
    branchCreating,
    handleCloseFolderBrowser,
    handleFolderSelect,
    handleTempBranch,
    handleCreate,
    handleFork,
    handleDeleteBranch,
    handleArchiveBranch,
    handleSidebarCreateThread,
    handleSidebarCreateBranch,
    handleSidebarDeleteBranch,
    handleSidebarArchiveBranch,
  };
}
