import type { Branch, SetBackend, Thread } from "../types";
import { getSuper, listBranches } from "../api/client";
import { acceptSnapshot, collectSubtreeIds, inflightDetailsMissing, loadBranchThreads, mergeResidentSummary } from "../api/threads";
import { log } from "../log";
import { connectedBackendText } from "../utils/backendStatus";
import { isSuperThread } from "../utils/superThread";
import type { LiveBuf } from "./liveBuf";

// liveResync：useLiveFeed 的 resync 快照对账本体（单文件行数红线按职责拆出，行为与原内联版一致）。
// 触发与防重入（scheduleResync）仍在 useLiveFeed；这里只做一轮对账，
// 所需的 effect 闭包状态经 deps 注入（cancelled/branchGen 是 let 变量，故传读/写回调而非值）。
export interface LiveResyncDeps {
  // 旧连接残留的 rAF 增量先落地，后续按真值统一清理。
  flushPending: () => void;
  // resync 起点递增 branchGen：在途的旧 Branch 刷新不得盖掉更新的权威快照。
  bumpBranchGen: () => void;
  // 取消订阅（下线/重订）后，在途的 resync 请求不再落地。
  isCancelled: () => boolean;
  // 已确认活跃的顶层新 Thread（tid -> branchId）乐观兜底集，与 useLiveFeed 共用同一 Map。
  knownCreated: Map<string, string>;
  threadsRef: { current: Thread[] };
  applyKnownCreated: (brs: Branch[]) => Branch[];
  setBranches?: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds?: React.Dispatch<React.SetStateAction<string[]>>;
  // 已拉过摘要的 Branch 集（App 持有）：resync 只重拉已展开的 Branch，未展开的不惊动。
  loadedRef: { current: Set<string> };
  onThreadGone?: (drop: Set<string>) => void;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setLiveMap: React.Dispatch<React.SetStateAction<Record<string, LiveBuf>>>;
  // 驻留 Thread 补全量（useLiveFeed.refreshOne，rev 守卫落地）。
  refreshOne: (id: string) => void;
  setBackend: SetBackend;
}

// resync：重拉「当前可见快照」自愈（Branch 列表 + 已展开 Branch 的摘要 + 驻留 Thread 的全量）。
// 为何需要：断线/后端重启/多端操作期间的事件没送达（或游标已被回放窗口淘汰），
// 而本 hook 的状态迁移只靠事件驱动，于是一个 turn 如果在空窗里收尾，status 就永远停在
// running（底栏停止钮常驻、shouldShowLive 恒真、消息缺后半段）。
// 触发时机只有三个（不再有「重连启发式」）：收到 `event: resync` 帧、seq 缺号、epoch 变了。
// 不加轮询定时器：续传本身就是后端协议的能力，这里只把丢事件造成的不一致补回来。
export async function runResyncOnce(deps: LiveResyncDeps): Promise<void> {
  const { flushPending, bumpBranchGen, isCancelled, knownCreated, threadsRef, applyKnownCreated,
    setBranches, setOpenBranchIds, loadedRef, onThreadGone, setSelectedThreadId, setThreads,
    setLiveMap, refreshOne, setBackend } = deps;
  // 旧连接残留的 rAF 增量先落地，后续按真值统一清理（否则清理后迟到又被加回来）。
  flushPending();
  bumpBranchGen();
  let brs: Branch[];
  try {
    brs = await listBranches();
  } catch (e) {
    log.warn("feed.resync_branches_failed", "resync 拉 Branch 列表失败，保留本地状态等下次 resync", e);
    return;
  }
  if (isCancelled()) return;
  // 空窗期被删的已知新 Thread：从乐观兜底集摘掉，免得 resync 后再把它挂回 Branch。
  for (const tid of knownCreated.keys()) {
    if (!threadsRef.current.some((t) => t.id === tid)) knownCreated.delete(tid);
  }
  const liveBranchIds = new Set(brs.map((b) => b.id));
  setBranches?.(applyKnownCreated(brs));
  setOpenBranchIds?.((prev) => prev.filter((id) => liveBranchIds.has(id)));
  // 已删的 Branch：展开记忆一并清，与 branch.deleted 同口径，也防它日后被展开时被 loadedRef 短路。
  for (const id of loadedRef.current) if (!liveBranchIds.has(id)) loadedRef.current.delete(id);
  // 只重拉「已展开加载过摘要」的 Branch；未展开的保持未加载（展开时自会拉）。
  const loaded = brs.filter((b) => loadedRef.current.has(b.id));
  // Super Tree 不归属 Branch（branchId=""），Branch 摘要对账覆盖不到它：与 Branch 摘要并行拉取并入真值集，
  // 否则下方「branchId 不在存活 Branch 集」会把它误判成已删 Branch 的遗孤摘掉。拉取失败保留本地份。
  const [fetched, superFresh] = await Promise.all([
    Promise.all(
      loaded.map(async (b) => {
        try {
          return { id: b.id, list: (await loadBranchThreads(b)).threads };
        } catch (e) {
          log.warn("feed.resync_branch_failed", `resync 拉摘要失败，该 Branch 保持本地状态 branch=${b.id}`, e);
          return { id: b.id, list: null };
        }
      }),
    ),
    getSuper().catch((e) => {
      log.warn("feed.resync_super_failed", "resync 拉 Super Tree 摘要失败，保留本地状态等下次 resync", e);
      return null;
    }),
  ]);
  if (isCancelled()) return;
  const reconciled = new Set(fetched.filter((r) => r.list !== null).map((r) => r.id));
  // 摘要 status 原样落地：归档前状态由后端落盘并在取消归档时还原，前端不再本地记忆覆盖。
  const fresh = [
    ...fetched.flatMap((r) => r.list ?? []).filter((t) => t.id !== superFresh?.id),
    ...(superFresh ? [superFresh] : []),
  ];
  const freshById = new Map(fresh.map((t) => [t.id, t]));
  const prev = threadsRef.current;
  // 空窗期被删的 Thread（含整棵子树、含被删 Branch 下的）：与 thread.deleted 同口径摘除。
  const roots = new Set<string>();
  for (const t of prev) {
    // Super 的 branchId="" 恒不在存活 Branch 集里，靠 kind 豁免（其真值已并入 fresh 对账）。
    if (isSuperThread(t)) continue;
    if (!liveBranchIds.has(t.branchId)) roots.add(t.id);
    else if (reconciled.has(t.branchId) && !freshById.has(t.id)) roots.add(t.id);
  }
  const gone = new Set<string>();
  for (const id of roots) for (const did of collectSubtreeIds(prev, id)) gone.add(did);
  if (gone.size > 0) {
    onThreadGone?.(gone);
    setSelectedThreadId((cur) => (cur !== "" && gone.has(cur) ? "" : cur));
  }
  // 真值摘要逐条落地（全部受 rev 守卫约束）：
  // - 本地没有（空窗期新建）：直接入列；
  // - 非驻留：新摘要 rev 不小于本地就整条盖（摘要态本就没有历史要保）；
  // - 驻留：本地全量消息与草稿保留，只同步摘要字段（状态不卡 running），
  //   但 rev 仍记本地那个（rev 描述的是本地这份 messages 的版本，不能冒充新版本）；
  //   本地缺的消息由下面的驻留补拉收敛。
  // 例外：服务端 rev 反而更小（meta.json 回滚）——resync 是权威对账，
  // 此时本地 rev 不可信，按服务端把 rev 降回去，否则 rev 守卫会把这个 Thread 永久冻在旧状态上。
  const residents = prev.filter((t) => t.messages !== undefined && !gone.has(t.id));
  setThreads((cur) => {
    let out = cur.filter((t) => !gone.has(t.id));
    for (const f of fresh) {
      const local = out.find((t) => t.id === f.id);
      if (!local) {
        out = [...out, f];
        continue;
      }
      const regressed = f.rev < local.rev;
      if (!regressed && !acceptSnapshot(local, f)) continue;
      if (local.messages === undefined) {
        out = out.map((t) => (t.id === f.id ? f : t));
        continue;
      }
      out = out.map((t) =>
        t.id === f.id
          ? mergeResidentSummary(local, f, regressed ? f.rev : local.rev)
          : t,
      );
    }
    return out;
  });
  // live 增量按真值清理：已非 running 的（空窗期已收尾）增量属于上轮 turn，
  // 留着会常驻走马灯/小树林；已删的一并摘掉。仍在 running 的保留（流续上就是同一段正文）。
  setLiveMap((cur) => {
    let changed = false;
    const next = { ...cur };
    for (const tid of Object.keys(cur)) {
      const t = freshById.get(tid);
      if (gone.has(tid) || (t && t.status !== "running")) {
        delete next[tid];
        changed = true;
      }
    }
    return changed ? next : cur;
  });
  // 驻留 Thread 的历史与在途明细可能缺空窗期的后半段：真值 rev 与本地不同、
  // 或在途明细缺失/与摘要计数不符，就补一次全量；明细完整且同 rev 的不动，
  // 不重置滚动、不碰正在看的正文，也不会每次 resync 重复拉取。
  for (const t of residents) {
    const f = freshById.get(t.id);
    const merged = f ? mergeResidentSummary(t, f, f.rev < t.rev ? f.rev : t.rev) : t;
    const needFull = !f || f.rev !== t.rev || inflightDetailsMissing(merged);
    if (needFull) refreshOne(t.id);
  }
  // 底栏瞬时文案也可能停在 running…/tool: x：真值里（含未参与对账的本地条目）无人 running 就复位。
  const anyRunning =
    fresh.some((t) => t.status === "running") ||
    prev.some((t) => t.status === "running" && !gone.has(t.id) && !freshById.has(t.id));
  if (!anyRunning) setBackend("idle", connectedBackendText());
}
