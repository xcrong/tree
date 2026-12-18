import type { Branch, Thread } from "../types";
import { listBranchThreads } from "../api/client";

// 同 id 合并：已存在用新快照替换，不存在才追加。
// 新建 Thread 竞态下 SSE 先到与 POST 后到可能各追加一次，裸追加会同 id 进两条（见 threads.test.ts）。
export function upsertThread(list: Thread[], t: Thread): Thread[] {
  return list.some((x) => x.id === t.id) ? list.map((x) => (x.id === t.id ? t : x)) : [...list, t];
}

// replaceThread 已存在则整快照替换，不存在则丢弃（返回原引用以便 React 跳过重渲）。
// 与 upsertThread 的区别：补拉/切换类回写只认已在列表中的 Thread，幽灵 id 不入列。
export function replaceThread(list: Thread[], t: Thread): Thread[] {
  return list.some((x) => x.id === t.id) ? list.map((x) => (x.id === t.id ? t : x)) : list;
}

// 重连对账合并：fresh 是后端真值摘要（仅来自本轮已核对的 Branch），gone 是确认已删的 Thread 集。
// 本地驻留（messages!==undefined）的保留本地全量消息与草稿，只把真值摘要字段盖上来（滚动位置与
// 输入草稿都不动）；非驻留直接吃真值摘要（历史待选中时再拉）。
// gone 集内的本地条目丢弃；未参与本轮对账的（摘要拉取失败/未展开的 Branch）原样保留。
export function reconcileThreads(
  cur: Thread[],
  fresh: Thread[],
  gone: ReadonlySet<string>,
): Thread[] {
  const curById = new Map(cur.map((t) => [t.id, t]));
  const placed = new Set<string>();
  const out: Thread[] = [];
  for (const t of fresh) {
    placed.add(t.id);
    const local = curById.get(t.id);
    out.push(
      local && local.messages !== undefined
        ? { ...t, messages: local.messages, ...(local.draft !== undefined ? { draft: local.draft } : {}) }
        : t,
    );
  }
  for (const t of cur) {
    if (placed.has(t.id) || gone.has(t.id)) continue;
    out.push(t);
  }
  return out;
}

// 剥离全量为摘要态：删 messages（变 undefined 以区分空 Thread []）与 draft（防过期草稿复活）。
// 已是摘要态原样返回，保引用供 React memo / applyResidentLimit 判无变化。
export function stripThread(t: Thread): Thread {
  if (t.messages === undefined) return t;
  return { ...t, messages: undefined, draft: undefined };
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

// Branch 下加载：走摘要列表接口（主+子摘要，无 messages），长期只存摘要；
// 函数名沿用以减少 App 改动面，语义已变（只拉摘要，不再 fan-out 全量）。
// 空 Branch短路省一发请求；失败向上抛由调用方处理（启动走离线空态、展开走静默）。
export async function loadBranchFullThreads(branch: Branch | undefined): Promise<Thread[]> {
  if (!branch || branch.threadIds.length === 0) return [];
  return listBranchThreads(branch.id);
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
