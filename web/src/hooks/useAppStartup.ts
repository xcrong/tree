import { useEffect, useState, type RefObject } from "react";
import {
  fetchVersion,
  getDefaults,
  getHealth,
  listBranches,
  listProviders,
} from "../api/client";
import { loadBranchFullThreads } from "../api/threads";
import { log } from "../log";
import type { Branch, DefaultsInfo, ProviderInfo, Thread } from "../types";
import { OFFLINE_BACKEND, OPEN_BRANCHES_KEY, SEL_THREAD_KEY, loadStored, loadStoredList } from "../utils/appStorage";

// 启动三态（App 主区空态/加载/离线三分的唯一判定源）：loading=尚未完成（含首帧），
// ready=探活与首屏数据已落地（真空库也在此态，空态才可信），failed=启动链抛错进离线。
export type StartupState = "loading" | "ready" | "failed";

// 冷启动加载：探活 → Branch/Provider/默认配置 → 恢复展开态并拉各 Branch 摘要 →
// 恢复选中 Thread，全量补拉由 App 的驻留保障 effect 接管。失败精确沿用原口径：
// health 不通进离线空态、单个 Branch 摘要失败保持未加载态、更新检查失败静默。
export function useAppStartup({
  setOnline,
  setProviders,
  setDefaults,
  setBackendText,
  setBranches,
  setOpenBranchIds,
  setThreads,
  setSelectedThreadId,
  setHasUpdate,
  loadedRef,
}: {
  setOnline: React.Dispatch<React.SetStateAction<boolean>>;
  setProviders: React.Dispatch<React.SetStateAction<ProviderInfo[]>>;
  setDefaults: React.Dispatch<React.SetStateAction<DefaultsInfo | null>>;
  setBackendText: React.Dispatch<React.SetStateAction<string>>;
  setBranches: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds: React.Dispatch<React.SetStateAction<string[]>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setHasUpdate: React.Dispatch<React.SetStateAction<boolean>>;
  loadedRef: RefObject<Set<string>>;
}) {
  const [startupState, setStartupState] = useState<StartupState>("loading");
  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  // branches 只装 ID：Branch 内Thread 走摘要列表接口拉摘要（含 SubThread），选中项全量由驻留 effect 补拉。
  // 冷启动空库：branches 可为空，后端不再自动建 Branch，首屏即空态引导新建 Branch。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [brs, ps] = await Promise.all([
          listBranches(),
          listProviders().catch((e): ProviderInfo[] => { log.warn("app.providers_load_failed", "启动供应商列表加载失败，按空列表继续", e); return []; }),
        ]);
        try {
          const d = await getDefaults();
          if (!cancelled) setDefaults(d);
        } catch (e) {
          log.warn("app.defaults_load_failed", "启动默认配置加载失败，SubThread 回落父主模型", e);
          // 默认配置拉不到不阻塞启动，SubThread回落走父主模型
        }
        if (cancelled) return;
        setOnline(true);
        setProviders(ps);
        setBackendText("connected（/api）");
        setBranches(brs);
        // 多个 Branch并存：恢复上次展开的Branch（过滤掉已不存在的），无记录则回退上次选中/首个 Branch；
        // 各Branch独立拉摘要，互不干扰。SEL_BRANCH_KEY 只做一次性迁移。
        const storedOpen = loadStoredList(OPEN_BRANCHES_KEY).filter((id) => brs.some((b) => b.id === id));
        const storedBranch = loadStored("tree.selectedBranchId");
        const firstBranch = brs[0];
        const initialOpen =
          storedOpen.length > 0
            ? storedOpen
            : [
                storedBranch && brs.some((b) => b.id === storedBranch)
                  ? storedBranch
                  : (firstBranch?.id ?? ""),
              ].filter((id) => id !== "");
        try {
          localStorage.removeItem("tree.selectedBranchId");
        } catch (e) {
          log.warn("storage.remove_failed", "旧选中 Branch键清理失败 key=tree.selectedBranchId", e);
          // 忽略无痕/禁用存储
        }
        if (cancelled) return;
        setOpenBranchIds(initialOpen);
        // 单个 Branch摘要拉取失败不拖垮整屏（保持旧 fan-out 的逐条容错口径）；
        // loadedRef 只记拉成功的Branch，失败 Branch展开时还能重试。
        const summaries = await Promise.all(
          initialOpen.map(async (id) => {
            try {
              const s = await loadBranchFullThreads(brs.find((b) => b.id === id));
              loadedRef.current.add(id);
              return s;
            } catch (e) {
              log.warn("app.branch_summaries_load_failed", "单个 Branch摘要加载失败，保持未加载态 branch=" + id, e);
              return [];
            }
          }),
        );
        if (cancelled) return;
        const full = summaries.flat();
        setThreads(full);
        // 启动空闲查一次更新：失败静默（不打扰），有更新只打小红点。
        fetchVersion()
          .then((v) => {
            if (!cancelled && v.hasUpdate) setHasUpdate(true);
          })
          .catch((e) => log.warn("app.update_check_failed", "启动更新检查失败，不打扰用户", e));
        const storedThread = loadStored(SEL_THREAD_KEY);
        if (storedThread && full.some((t) => t.id === storedThread)) {
          setSelectedThreadId(storedThread);
        } else {
          const visible = full.filter((t) => t.status !== "archived");
          setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
        }
        if (!cancelled) setStartupState("ready");
      } catch (e) {
        log.error("app.startup_failed", "启动初始化失败，进入离线空态", e);
        if (!cancelled) {
          setOnline(false);
          setBackendText(OFFLINE_BACKEND);
          setStartupState("failed");
        }
      }
    })();
    return () => {
      cancelled = true;
    };
    // 启动只跑一次：deps 里的 setter 均为 useState 稳定引用、loadedRef 为 ref，身份恒定不会重跑。
  }, [loadedRef, setOnline, setProviders, setDefaults, setBackendText, setBranches, setOpenBranchIds, setThreads, setSelectedThreadId, setHasUpdate, setStartupState]);
  return { startupState };
}
