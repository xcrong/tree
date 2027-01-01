import type { Branch, Thread } from "../types";
import { listBranchThreadsSnapshot } from "../api/client";
import { asRecord } from "../utils/asRecord";

// 快照 rev 守卫（唯一口径）：新快照的 rev 不小于本地 rev 才允许覆盖。
// 本地尚无该 Thread（首次加载）时无 rev 可比，直接放行。
export function acceptSnapshot(local: Thread | undefined, fresh: Thread): boolean {
  const cur = local?.rev;
  if (typeof cur !== "number") return true;
  return fresh.rev >= cur;
}

// assistant_appended / tool_finished 增量载荷能否直接贴到本地消息尾部（patch 判定的第二道条件，第一道是事件 rev）。
// 仅 rev 对得上不够：消息流里有经独立 inflight_changed 落盘、但不进这两类事件的追加
// （排队 steer 的 drain 落盘、续跑迭代里的上一轮 assistant），它们不推进事件的 baseRev；
// 反向地，工具执行期间落过全量快照会把同一条 assistant/toolresult 先带进本地。
// 两种都会把补丁贴错位置，所以要求「载荷恰好是本地之后的尾部」：
//   本地条数 + 载荷条数 == total（服务端落盘后总条数）。
// 非驻留（localCount 为 undefined，只有摘要、无 messages）不贴消息，不受这条约束。
export function canApplyAppendPatch(localCount: number | undefined, incoming: number, total: number | undefined): boolean {
  if (localCount === undefined) return true;
  if (typeof total !== "number") return false;
  return localCount + incoming === total;
}

// 同 id 合并：已存在用新快照替换（受 rev 守卫约束，过旧快照被拦下），不存在才追加。
// 新建 Thread 竞态下 SSE 先到与 POST 后到可能各追加一次，裸追加会同 id 进两条（见 threads.test.ts）。
export function upsertThread(list: Thread[], t: Thread): Thread[] {
  const cur = list.find((x) => x.id === t.id);
  if (!cur) return [...list, t];
  if (!acceptSnapshot(cur, t)) return list;
  return list.map((x) => (x.id === t.id ? t : x));
}

// replaceThread 已存在则整快照替换（同样受 rev 守卫），不存在则丢弃（返回原引用以便 React 跳过重渲）。
// 与 upsertThread 的区别：补拉/切换类回写只认已在列表中的 Thread，幽灵 id 不入列。
export function replaceThread(list: Thread[], t: Thread): Thread[] {
  const cur = list.find((x) => x.id === t.id);
  if (!cur) return list;
  if (!acceptSnapshot(cur, t)) return list;
  return list.map((x) => (x.id === t.id ? t : x));
}

// 驻留全量吸收摘要：摘要字段取真值，全量专有字段（messages/draft/wakeQueue/bgJobs/pendingSteer）一律保留，
// 防 resync 用 {...summary, messages, draft} 展开时把在途明细数组抹掉。
// pendingAsk 是例外：它只在摘要 needsUser 仍为真时保留——问题已答/作废后摘要不再带 needsUser，
// 无条件保留会把已答卡片复活成可答态；needsUser 为真但本地无明细时卡片走等待态，靠全量快照补齐。
// rev 描述本地这份 messages 的版本：默认保留 local.rev，服务端回滚时才由调用方传入降回的 rev。
export function mergeResidentSummary(local: Thread, summary: Thread, rev = local.rev): Thread {
  return {
    ...summary,
    messages: local.messages,
    ...(local.messagesFrom !== undefined ? { messagesFrom: local.messagesFrom } : {}),
    ...(local.draft !== undefined ? { draft: local.draft } : {}),
    ...(local.wakeQueue !== undefined ? { wakeQueue: local.wakeQueue } : {}),
    ...(local.bgJobs !== undefined ? { bgJobs: local.bgJobs } : {}),
    ...(local.pendingSteer !== undefined ? { pendingSteer: local.pendingSteer } : {}),
    ...(summary.needsUser && local.pendingAsk !== undefined ? { pendingAsk: local.pendingAsk } : {}),
    rev,
  };
}

// 驻留全量的在途明细是否与摘要计数一致：
// - 明细数组 undefined（摘要态/旧快照）：只按「计数>0 缺明细」判（计数为 0 时本来就无明细可缺）；
// - 明细数组已定义（驻留全量形态）：直接比长度，上下限两个方向都覆盖——计数大于明细条数同样缺
//   （父 Thread 连收两个 SubThread 回调、已留终态 bgJobs 条目后再起一条后台命令、连续入队第二条
//   steer），否则徽标计数与面板行数对不上（徽标 2 只列 1 行）；明细有在途项而计数为 0 也是过期明细。
// 矛盾时都需补一次全量，避免 InflightBadge 恒走「明细待快照」或排队 steer 气泡缺明细。
export function inflightDetailsMissing(t: Thread): boolean {
  // bgJobs 明细里含终态条目，只有 running 的才算在途，与 runningBgJobs 计数同口径。
  const runningJobs = (t.bgJobs ?? []).filter((j) => j.status === "running").length;
  const wakeBad =
    t.wakeQueue === undefined ? (t.wakeQueueCount ?? 0) > 0 : t.wakeQueue.length !== (t.wakeQueueCount ?? 0);
  const jobsBad =
    t.bgJobs === undefined ? (t.runningBgJobs ?? 0) > 0 : runningJobs !== (t.runningBgJobs ?? 0);
  const steerBad =
    t.pendingSteer === undefined
      ? (t.pendingSteerCount ?? 0) > 0
      : t.pendingSteer.length !== (t.pendingSteerCount ?? 0);
  return wakeBad || jobsBad || steerBad;
}

// thread.inflight_changed 载荷 → 本地计数补丁（三键小写，与 dto 同规：后端为 0 时省略键）。
// 至少一个键是合法非负数字才认：三键全缺（空载荷/键名错）时若仍写只含 rev 的补丁，rev 会推进到
// 新版本但计数永久丢失（后续同 rev 的补丁全被判 applied），必须回退全量快照。
// 任一键非法（非数字/负数/NaN）整条不认，不猜。返回 null = 不认，由调用方回退全量。
export function inflightCountPatch(
  payload: unknown,
): Pick<Thread, "wakeQueueCount" | "runningBgJobs" | "pendingSteerCount"> | null {
  const raw = asRecord(payload);
  const out: Pick<Thread, "wakeQueueCount" | "runningBgJobs" | "pendingSteerCount"> = {};
  let any = false;
  for (const key of ["wakeQueueCount", "runningBgJobs", "pendingSteerCount"] as const) {
    const v = raw[key];
    if (v === undefined) continue;
    if (typeof v !== "number" || !Number.isFinite(v) || v < 0) return null;
    out[key] = v;
    any = true;
  }
  return any ? out : null;
}

// 剥离全量为摘要态：删 messages（变 undefined 以区分空 Thread []）、draft、pendingSteer 与
// pendingAsk 明细（防过期内容复活；needsUser 是摘要字段保留，侧栏徽标/收件箱分级继续读它）。
// 已是摘要态原样返回，保引用供 React memo / applyResidentLimit 判无变化。
export function stripThread(t: Thread): Thread {
  if (t.messages === undefined) return t;
  return { ...t, messages: undefined, messagesFrom: undefined, draft: undefined, pendingSteer: undefined, pendingAsk: undefined };
}

// 驻留上限：keep 集外的条目剥离为摘要态；集内原样。
// 无任何条目被剥时返回原数组引用，保 React memo 不触发无谓重渲。
export function applyResidentLimit(list: Thread[], keepIds: ReadonlySet<string> | readonly string[]): Thread[] {
  const keep = keepIds instanceof Set ? keepIds : new Set(keepIds);
  let changed = false;
  const next = list.map((t) => {
    if (keep.has(t.id) || t.messages === undefined) return t;
    changed = true;
    return stripThread(t);
  });
  return changed ? next : list;
}

// 全量快照落地的唯一入口（SSE 补拉、选中补拉、归档/压缩/发送回写、新建共用）：
// - rev 守卫：acceptSnapshot，旧快照不覆盖新版本（prev 引用不变则 React 跳过重渲）；
// - 驻留判定只认 keep（App 的 residentKeepIds：LRU 最近 N ∪ 选中）：集内保留全量 messages，
//   集外剥离成摘要态（stripThread），并顺手按 LRU 把集外驻留条目一并剥离（applyResidentLimit）；
// - upsert=true 仅给 SSE 首见/新建路径（列表里没有则追加）；补拉/回写默认只更新已在列条目，
//   防异步响应落地时把已删 Thread 复活成幽灵。
// 分页快照落地合并：新快照只带尾部窗口（messagesFrom>0）时，若本地已懒加载到更早
// （本地偏移更小），保留本地前缀拼回完整窗口，不让一次补拉把已加载历史打回尾部。
// 消息流 append-only，前缀下标稳定；本地前缀不够长（对不齐）则整份采用新窗口。
export function mergePagedSnapshot(local: Thread | undefined, fresh: Thread): Thread {
  const freshFrom = fresh.messagesFrom ?? 0;
  if (!local?.messages || !fresh.messages || freshFrom === 0) return fresh;
  const localFrom = local.messagesFrom ?? 0;
  if (localFrom >= freshFrom) return fresh;
  const keep = freshFrom - localFrom;
  if (keep > local.messages.length) return fresh;
  return {
    ...fresh,
    messages: [...local.messages.slice(0, keep), ...fresh.messages],
    ...(localFrom > 0 ? { messagesFrom: localFrom } : { messagesFrom: undefined }),
  };
}

// 懒加载更早一页拼回窗口头：page 窗口应恰好接在本地窗口之前（重叠部分裁掉）；
// rev 保持本地（尾部版本未变），messageCount 取页回包真值。
export function prependThreadPage(prev: Thread[], page: Thread): Thread[] {
  const cur = prev.find((x) => x.id === page.id);
  if (!cur?.messages || !page.messages) return prev;
  const localFrom = cur.messagesFrom ?? 0;
  const pageFrom = page.messagesFrom ?? 0;
  if (localFrom === 0 || pageFrom >= localFrom) return prev;
  const take = Math.min(page.messages.length, localFrom - pageFrom);
  if (take <= 0) return prev;
  const merged: Thread = {
    ...cur,
    messages: [...page.messages.slice(0, take), ...cur.messages],
    ...(pageFrom > 0 ? { messagesFrom: pageFrom } : { messagesFrom: undefined }),
    ...(page.messageCount !== undefined ? { messageCount: page.messageCount } : {}),
  };
  return prev.map((x) => (x.id === page.id ? merged : x));
}

export function landThreadFull(
  prev: Thread[],
  rawFull: Thread,
  opts: { keep: ReadonlySet<string>; upsert?: boolean },
): Thread[] {
  // 快照 status 原样落地：归档前状态已由后端落盘并在取消归档时还原，前端不再本地记忆覆盖。
  const full = mergePagedSnapshot(prev.find((x) => x.id === rawFull.id), rawFull);
  const next = opts.keep.has(full.id) ? full : stripThread(full);
  const cur = prev.find((x) => x.id === full.id);
  if (!cur) return opts.upsert ? applyResidentLimit([...prev, next], opts.keep) : prev;
  if (!acceptSnapshot(cur, next)) return prev;
  return applyResidentLimit(
    prev.map((x) => (x.id === full.id ? next : x)),
    opts.keep,
  );
}

// Branch 摘要快照落地：该 Branch 的旧条目录以本次拉取为真值（服务端已删的靠它排除），
// 但本地 rev 更新的条目保留——拉取在途时 SSE 可能已把该 Thread 推到新版本。
export function landBranchSummaries(prev: Thread[], branchId: string, summaries: Thread[]): Thread[] {
  const localById = new Map(prev.filter((t) => t.branchId === branchId).map((t) => [t.id, t]));
  const merged = summaries.map((s) => {
    const cur = localById.get(s.id);
    return cur && !acceptSnapshot(cur, s) ? cur : s;
  });
  return [...prev.filter((t) => t.branchId !== branchId), ...merged];
}

// Branch 下加载：走摘要列表接口（主+子摘要，无 messages），长期只存摘要。
// 空 Branch短路省一发请求；失败向上抛由调用方处理（启动走离线空态、展开走静默）。
// cursor 是该快照的事件游标（启动链用它定 SSE 起点；空串=缺游标头，不可续传）。
interface BranchThreadsSnapshot {
  threads: Thread[];
  cursor: string;
}

export async function loadBranchThreads(branch: Branch | undefined): Promise<BranchThreadsSnapshot> {
  if (!branch || branch.threadIds.length === 0) return { threads: [], cursor: "" };
  const snap = await listBranchThreadsSnapshot(branch.id);
  return { threads: snap.data, cursor: snap.cursor };
}

// 归档分区：按 status 分组保持原序。活跃面恒吃 active 份、归档分区吃 archived 份，
// 靠数据派生隔离而非渲染过滤，活跃面构造上永不含归档。
export function partitionArchived(list: Thread[]): { active: Thread[]; archived: Thread[] } {
  const active: Thread[] = [];
  const archived: Thread[] = [];
  for (const t of list) {
    if (t.status === "archived") archived.push(t);
    else active.push(t);
  }
  return { active, archived };
}

// 展示顺序：Branch 序 → Branch 内顶层（数组序）→ 递归 DFS 其子（新的在上，与 Sidebar 渲染一致），
// 孙层及更深同样跟随；归档项无条件过滤（活跃面只吃 active 份）。
// 删除后找“紧挨着上面”以此为准，不按 threads 数组裸序（跨 Branch追加会乱序）。
export function displayOrder(branches: Branch[], threads: Thread[]): Thread[] {
  const vis = threads.filter((t) => t.status !== "archived");
  const byId = new Map(vis.map((t) => [t.id, t]));
  const kids = new Map<string, Thread[]>();
  for (const t of vis) {
    if (t.parentThreadId && byId.has(t.parentThreadId)) {
      const arr = kids.get(t.parentThreadId) ?? [];
      arr.push(t);
      kids.set(t.parentThreadId, arr);
    }
  }
  const out: Thread[] = [];
  const visited = new Set<string>();
  const visit = (t: Thread) => {
    if (visited.has(t.id)) return;
    visited.add(t.id);
    out.push(t);
    for (const k of [...(kids.get(t.id) ?? [])].reverse()) visit(k);
  };
  for (const b of branches) {
    for (const t of vis) {
      if (t.branchId !== b.id) continue;
      if (t.parentThreadId && byId.has(t.parentThreadId)) continue;
      visit(t);
    }
  }
  return out;
}

// 删除后焦点：展示序里紧挨着上面的存活项，无上面则取下面，都没有返回 ""。
export function neighborAfterDelete(order: Thread[], drop: Set<string>, deletedId: string): string {
  const idx = order.findIndex((t) => t.id === deletedId);
  if (idx < 0) return "";
  for (let i = idx - 1; i >= 0; i--) {
    if (!drop.has(order[i].id)) return order[i].id;
  }
  for (let i = idx + 1; i < order.length; i++) {
    if (!drop.has(order[i].id)) return order[i].id;
  }
  return "";
}

// 归档后的焦点：只有选中项落在本次归档影响的子树内才返回新焦点；未选中时返回 null。
// 先按活跃展示序找紧挨着上面的 Thread（无上面再取下面），避免选中态落回已归档分区。
export function neighborAfterArchive(
  branches: Branch[],
  threads: Thread[],
  archivedId: string,
  selectedId: string,
): string | null {
  const target = threads.find((t) => t.id === archivedId);
  if (!target) return null;
  const drop = target.parentThreadId ? new Set([archivedId]) : collectSubtreeIds(threads, archivedId);
  if (!drop.has(selectedId)) return null;
  // 以归档发生前的树形位置找邻位：受影响项即使已被另一端先标成 archived，
  // 也要临时按活跃项参与排序，否则 displayOrder 会找不到当前焦点。
  const orderBeforeArchive = threads.map((t) => (drop.has(t.id) ? { ...t, status: "pending" as const } : t));
  return neighborAfterDelete(displayOrder(branches, orderBeforeArchive), drop, selectedId);
}

// 本地级联摘除：删 Thread 时其子孙 SubThread 一并摘除（后端同样级联删并逐条发 thread.deleted，SSE 只是兜底）。
export function collectSubtreeIds(all: Thread[], rootId: string): Set<string> {
  const drop = new Set<string>([rootId]);
  let grown = true;
  while (grown) {
    grown = false;
    for (const t of all) {
      if (t.parentThreadId && drop.has(t.parentThreadId) && !drop.has(t.id)) {
        drop.add(t.id);
        grown = true;
      }
    }
  }
  return drop;
}
