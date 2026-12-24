import { useCallback, useRef, useState, type RefObject } from "react";
import {
  createBranch,
  createThread,
  deleteBranch,
  forkThread,
  pickNativeDir,
  toErrorMessage,
  newIdempotencyKey,
} from "../api/client";
import { landThreadFull } from "../api/threads";
import { useManualBranch } from "../components/AppChrome";
import { log } from "../log";
import { t } from "../i18n";
import type { Branch, Thread } from "../types";
import { activateTab, type ThreadTabs } from "../utils/mainView";
import { forgetScroll } from "./useScrollMemory";
import { forgetTerminalStatus } from "../utils/threadStatus";
import { showToast } from "../utils/toast";
import { focusAfterDeleteBranch } from "../utils/focusFallback";

// Branch/Thread 新建、分叉与 Branch 删除：落点统一（展开 Branch、landThreadFull、切选中），
// 删除走函数式更新与代次失效，焦点按展示序回落。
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
  setBackendText,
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
  setBackendText: React.Dispatch<React.SetStateAction<string>>;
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
  // 新建 Branch 等待态：点“新建 Branch”即弹系统框，true 时禁用入口防重入；取消静默收场。
  const [branchPicking, setBranchPicking] = useState(false);
  // 手动回落建 Branch（状态与提交在 AppChrome.useManualBranch）：原生框失败时由此展开表单，pick 处理沿用同组 setter。
  const manualBranch = useManualBranch(adoptCreatedBranch, () => setBackendText(t("connected（/api）")));
  const { open: manualBranchOpen, setOpen: setManualBranchOpen, path: manualBranchPath, setPath: setManualBranchPath, error: manualBranchError, setError: setManualBranchError, submitting: manualBranchSubmitting, submitPath: handleCreateBranchManual, submitTemp: handleCreateTempBranch, cancel: handleCancelManualBranch } = manualBranch;

  // 新建 Branch：直接拉系统框，选定即建 Branch（标题后端取目录名），成功追加并展开；
  // 取消静默收场。原生框本身失败（无桌面/缺 zenity 等后端回 501）时原位展开手动路径回落；
  // 已选定路径后的建 Branch 失败仍走底栏 backend 展示。返回新建 Branch，无新建返回 null。
  const handlePickAndCreateBranch = useCallback(async (): Promise<Branch | null> => {
    if (!online || branchPicking) return null;
    setBranchPicking(true);
    setBackendText(t("等待系统选择…"));
    // pick 阶段标记：原生框抛错（含后端 501）时仍为 true，走手动回落；选定路径后建 Branch 的失败不走回落。
    let pickFailed = true;
    try {
      const picked = await pickNativeDir();
      pickFailed = false;
      if (picked.cancelled || typeof picked.path !== "string" || picked.path === "") {
        setBackendText(t("connected（/api）"));
        return null;
      }
      const nb = await createBranch({ path: picked.path });
      adoptCreatedBranch(nb);
      setBackendText(t("connected（/api）"));
      return nb;
    } catch (e) {
      if (pickFailed) {
        log.warn("app.pick_native_dir_failed", "原生目录选择失败，展开手动路径输入", e);
        setManualBranchError("");
        setManualBranchOpen(true);
        setBackendText(t("connected（/api）"));
        return null;
      }
      log.warn("app.create_branch_failed", "新建 Branch 失败", e);
      const msg = t("新建 Branch 失败：{msg}", { msg: toErrorMessage(e) });
      setBackendText(msg);
      showToast(msg, "error");
      return null;
    } finally {
      setBranchPicking(false);
    }
  }, [online, branchPicking, adoptCreatedBranch, setManualBranchError, setManualBranchOpen, setBackendText]);

  // 新建 Thread：绑定由后端按设置层默认模型解析（[defaults.master]，空回落全局当前选择）；
  // 底栏改模型只影响当时所在 Thread，不随新 Thread 继承。
  // 空标题后端回退占位，首轮成功后自动改写。工作区不再前端绑定，后端从 Branch 快照派生。
  // 无 Branch（空库）时先引导新建 Branch，不自动建 Branch。
  const handleCreate = useCallback(async (branchId?: string): Promise<boolean> => {
    if (!online) return false;
    let bid = branchId ?? activeBranch?.id ?? branches[0]?.id ?? "";
    if (!bid) {
      const nb = await handlePickAndCreateBranch();
      if (!nb) return false;
      bid = nb.id;
    }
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
      if (window.matchMedia("(max-width: 768px)").matches) {
        setSidebarOpen(false);
        setPendingFocusThreadId(nt.id);
      }
      setBackendText(t("connected（/api）"));
      return true;
    } catch (e) {
      log.warn("app.create_thread_failed", "新建 Thread 失败 branch=" + bid, e);
      const msg = t("新建 Thread 失败：{msg}", { msg: toErrorMessage(e) });
      setBackendText(msg);
      showToast(msg, "error");
      return false;
    }
  }, [
    online,
    activeBranch,
    branches,
    handlePickAndCreateBranch,
    touchRecent,
    residentKeepIds,
    setPendingFocusThreadId,
    setBackendText,
    setOpenBranchIds,
    loadedRef,
    setSelectedThreadId,
    setBranches,
    setThreads,
    setSidebarOpen,
  ]);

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
      setBackendText(t("connected（/api）"));
    } catch (e) {
      log.warn("app.fork_thread_failed", `从消息分叉失败 thread=${sourceId} index=${messageIndex}`, e);
      showToast(t("分叉失败：{msg}", { msg: toErrorMessage(e) }), "error");
    } finally {
      forkInFlightRef.current = false;
    }
  }, [touchRecent, residentKeepIds, setPendingFocusThreadId, setBackendText, loadedRef, setOpenBranchIds, setSelectedThreadId, setBranches, setTabsByThread, setThreads]);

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
        setBackendText(msg);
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
      for (const did of drop) forgetTerminalStatus(did);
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
      setBackendText(t("connected（/api）"));
    },
    [openBranchIds, removeThreadTabs, bumpBranchLoadGen, recentRef, setBackendText, branchesRef, setOpenBranchIds, loadedRef, setSelectedThreadId, setBranches, threadsRef, setThreads],
  );

  const handleSidebarCreateThread = useCallback((bid: string) => { void handleCreate(bid); }, [handleCreate]);
  const handleSidebarCreateBranch = useCallback(() => { void handlePickAndCreateBranch(); }, [handlePickAndCreateBranch]);
  const handleSidebarDeleteBranch = useCallback((id: string) => { void handleDeleteBranch(id); }, [handleDeleteBranch]);

  return {
    branchPicking,
    manualBranchOpen,
    manualBranchPath,
    setManualBranchPath,
    manualBranchError,
    manualBranchSubmitting,
    handleCreateBranchManual,
    handleCreateTempBranch,
    handleCancelManualBranch,
    handleCreate,
    handlePickAndCreateBranch,
    handleFork,
    handleDeleteBranch,
    handleSidebarCreateThread,
    handleSidebarCreateBranch,
    handleSidebarDeleteBranch,
  };
}
