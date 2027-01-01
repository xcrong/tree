import { useCallback, useEffect, useState, type RefObject } from "react";
import {
  fetchVersion,
  getDefaults,
  getHealth,
  getSuperSnapshot,
  listBranchesSnapshot,
  listProviders,
} from "../api/client";
import { loadBranchThreads } from "../api/threads";
import { log } from "../log";
import { setValidEfforts } from "../thinking";
import { t } from "../i18n";
import type { Branch, DefaultsInfo, ProviderInfo, SetBackend, Thread } from "../types";
import { OPEN_BRANCHES_KEY, SEL_THREAD_KEY, readString, readStringList } from "../utils/appStorage";
import { pickEarliestCursor } from "../utils/eventCursor";

// 启动三态（App 主区空态/加载/离线三分的唯一判定源）：loading=尚未完成（含首帧），
// ready=探活与首屏数据已落地（真空库也在此态，空态才可信），failed=启动链抛错进离线。
export type StartupState = "loading" | "ready" | "failed";

// 冷启动加载：探活 → Branch/Provider/默认配置 → 恢复展开态并拉各 Branch 摘要 →
// 记录快照游标（事件订阅起点） → 恢复选中 Thread，全量补拉由 App 的驻留保障 effect 接管。
// 失败精确沿用原口径：health 不通进离线空态、单个 Branch 摘要失败保持未加载态、更新检查失败静默。
// 「先取快照再订阅」很关键：setEventCursor 落地之前 useLiveFeed 不建 SSE（sinceCursor=undefined），
// 游标取的是所有快照里最早那个，所以订阅开始后服务端重放的事件与快照重叠也不会丢更新。
export function useAppStartup({
  setOnline,
  setProviders,
  setDefaults,
  setBackend,
  setBranches,
  setOpenBranchIds,
  setThreads,
  setSelectedThreadId,
  setHasUpdate,
  loadedRef,
  setEventCursor,
}: {
  setOnline: React.Dispatch<React.SetStateAction<boolean>>;
  setProviders: React.Dispatch<React.SetStateAction<ProviderInfo[]>>;
  setDefaults: React.Dispatch<React.SetStateAction<DefaultsInfo | null>>;
  setBackend: SetBackend;
  setBranches: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds: React.Dispatch<React.SetStateAction<string[]>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setHasUpdate: React.Dispatch<React.SetStateAction<boolean>>;
  loadedRef: RefObject<Set<string>>;
  // 事件订阅起点（最早快照的 X-Event-Cursor；缺游标头时为空串）；重试时置 undefined 断开旧订阅。
  setEventCursor: (cursor: string | undefined) => void;
}) {
  const [startupState, setStartupState] = useState<StartupState>("loading");
  // 启动失败后供主区「重试连接」重跑整条初始化链（递增代次触发 effect，旧请求由 cancelled 作废）。
  const [attempt, setAttempt] = useState(0);
  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  // branches 只装 ID：Branch 内Thread 走摘要列表接口拉摘要（含 SubThread），选中项全量由驻留 effect 补拉。
  // 冷启动空库：branches 可为空，后端不再自动建 Branch，首屏即空态引导新建 Branch。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [brSnap, ps, superSnap] = await Promise.all([
          listBranchesSnapshot(),
          listProviders().catch((e): ProviderInfo[] => { log.warn("app.providers_load_failed", "启动供应商列表加载失败，按空列表继续", e); return []; }),
          // Super Tree 无条件拉摘要（不依赖任何 Branch 展开）；失败只降级无置顶入口，不阻断启动。
          getSuperSnapshot().catch((e) => { log.warn("app.super_load_failed", "启动 Super Tree 摘要加载失败，按无入口继续", e); return null; }),
        ]);
        const brs = brSnap.data;
        // 启动快照游标（最早一个）：事件订阅的 since 起点（Super 摘要同为快照，一并计入）。
        const cursors: string[] = [brSnap.cursor, ...(superSnap ? [superSnap.cursor] : [])];
        try {
          const d = await getDefaults();
          if (!cancelled) {
            // 后端 domain.ValidEfforts 真源注入前端档位表（缺省时 thinking.ts 保留首屏占位）。
            setValidEfforts(d.validEfforts);
            setDefaults(d);
          }
        } catch (e) {
          log.warn("app.defaults_load_failed", "启动默认配置加载失败，SubThread 回落父主模型", e);
          // 默认配置拉不到不阻塞启动，SubThread回落走父主模型
        }
        if (cancelled) return;
        setOnline(true);
        setProviders(ps);
        setBackend("idle", t("connected（/api）"));
        setBranches(brs);
        // 多个 Branch并存：恢复上次展开的活跃 Branch（过滤掉已不存在/已归档的——归档 Branch 不在侧栏活跃树），
        // 无记录则回退首个活跃 Branch；各Branch独立拉摘要，互不干扰。
        const activeBrs = brs.filter((b) => !b.archived);
        const storedOpen = readStringList(OPEN_BRANCHES_KEY).filter((id) => activeBrs.some((b) => b.id === id));
        const firstBranch = activeBrs[0];
        const initialOpen = (storedOpen.length > 0 ? storedOpen : [firstBranch?.id ?? ""]).filter(
          (id) => id !== "",
        );
        if (cancelled) return;
        setOpenBranchIds(initialOpen);
        // 单个 Branch摘要拉取失败不拖垮整屏（逐条容错口径）；
        // loadedRef 只记拉成功的Branch，失败 Branch展开时还能重试。
        const summaries = await Promise.all(
          initialOpen.map(async (id) => {
            try {
              const snap = await loadBranchThreads(brs.find((b) => b.id === id));
              loadedRef.current.add(id);
              cursors.push(snap.cursor);
              return snap.threads;
            } catch (e) {
              log.warn("app.branch_summaries_load_failed", "单个 Branch摘要加载失败，保持未加载态 branch=" + id, e);
              return [];
            }
          }),
        );
        if (cancelled) return;
        // Super 摘要并入并集尾部（默认选中仍落首个普通 Thread；无 Branch 时才落 Super 自我介绍）。
        // 按 id 去重兜底：Branch 摘要本不该含它，真含了也只留一份。
        const flat = summaries.flat();
        const full = superSnap
          ? [...flat.filter((t) => t.id !== superSnap.data.id), superSnap.data]
          : flat;
        setThreads(full);
        // 快照已到齐才放行 SSE（先取快照再订阅，且 since 取最早那个游标）。
        setEventCursor(pickEarliestCursor(cursors));
        // 启动空闲查一次更新：失败静默（不打扰），有更新只打小红点。
        fetchVersion()
          .then((v) => {
            if (!cancelled && v.hasUpdate) setHasUpdate(true);
          })
          .catch((e) => log.warn("app.update_check_failed", "启动更新检查失败，不打扰用户", e));
        const storedThread = readString(SEL_THREAD_KEY);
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
          setBackend("offline", t("后端不可达"));
          setStartupState("failed");
        }
      }
    })();
    return () => {
      cancelled = true;
    };
    // 启动只跑一次（或重试代次递增时重跑）：deps 里的 setter 均为 useState 稳定引用、loadedRef 为 ref。
  }, [attempt, loadedRef, setOnline, setProviders, setDefaults, setBackend, setBranches, setOpenBranchIds, setThreads, setSelectedThreadId, setHasUpdate, setStartupState, setEventCursor]);
  const retryStartup = useCallback(() => {
    setStartupState("loading");
    setOnline(false);
    // 重试连接：探活未回，状态回到连接中（live 同时置 false，灯显灰）。
    setBackend("connecting", t("连接中…"));
    setEventCursor(undefined);
    setAttempt((n) => n + 1);
  }, [setBackend, setOnline, setEventCursor]);
  return { startupState, retryStartup };
}
