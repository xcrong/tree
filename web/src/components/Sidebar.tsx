import { memo, useEffect, useMemo, useRef, useState, type JSX, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent, type PointerEvent as ReactPointerEvent } from "react";
import type { Branch, Thread, ThreadKind } from "../types";
import { GrassBlock } from "./PixelBlock";
import PixelTree from "./PixelTree";
import { ThreadIcon } from "./ThreadIcon";
import { Icon } from "./icons";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { readJson, writeJson } from "../utils/appStorage";

interface Props {
  /** Branch 列表：森林文件树根节点，点切Branch；选中 Branch展开挂 Thread。 */
  branches: Branch[];
  /** 当前 Branch 下 Thread列表（含 SubThread，用 parentThreadId 区分）。 */
  threads: Thread[];
  /** 全量Thread（未做归档过滤），用于按 parentThreadId 链算级联删除的子孙数；缺省回落到 threads。 */
  allThreads?: Thread[];
  selectedBranchId: string;
  selectedThreadId: string;
  onSelectThread: (id: string) => void;
  /** 在指定 Branch 下新建 Thread（Branch 行 hover + / 空 Branch 行内入口）。 */
  onCreateThread: (branchId: string) => void;
  /** 展开的Branch 节点 id 集合（多个 Branch并存，互不干扰）。 */
  openBranchIds: string[];
  /** 展开/收起Branch 节点：纯节点操作，不碰主视图选中；首次展开由 App 懒加载该 Branch。 */
  onToggleBranch: (id: string) => void;
  /** 新建 Branch：直接拉系统框，选定即建 Branch（标题取目录名）。 */
  onCreateBranch: () => void;
  /** 系统框等待态：true 时新建 Branch 入口禁用防重入。 */
  creatingBranch?: boolean;
  /** 侧栏开合（收起只留 48px 图标轨）。 */
  sidebarOpen: boolean;
  onToggleSidebar: () => void;
  /** 展开态品牌行设置入口：收起轨藏品牌行故天然不露；回调与底栏旧齿轮同口径（App 开设置弹窗）。 */
  onOpenSettings: () => void;
  /** 有新版时在品牌行齿轮上打小红点（App 启动空闲 fetchVersion 结果），缺省不显。 */
  hasUpdate?: boolean;
  /** 侧栏当前宽度（展开态 px，App 落盘记忆）；onResize 拖拽/双击重置时回调，App 负责 clamp。 */
  sidebarWidth: number;
  onResizeSidebar: (width: number) => void;
  onDelete: (id: string) => void;
  onDeleteBranch: (id: string) => void;
  onArchive: (id: string, archived: boolean) => void;
  /** 已归档份（App 经 partitionArchived 派生）；活跃 threads 恒不含归档。 */
  archivedThreads: Thread[];
}

const COLLAPSED_KEY = "tree.threads.collapsed";

/** 在途标识的入参：WakeQueue 条数 + running 后台 exec 条数（后端 0 省略，缺省按 0）。 */
export interface InflightCounts {
  wakeQueueCount?: number;
  runningBgJobs?: number;
}

/**
 * 在途呼吸灯的无障碍标题（Thread 行状态图标右上角黄灯；Branch 行不聚合）。
 * 两者皆为 0/缺省回 null（不亮灯）；行内不占文字宽度，完整语义走 title / aria-label。
 */
export function inflightChip(t: InflightCounts): string | null {
  const waking = t.wakeQueueCount ?? 0;
  const bg = t.runningBgJobs ?? 0;
  if (waking <= 0 && bg <= 0) return null;
  const hints: string[] = [];
  if (waking > 0) hints.push(`${waking} 条唤醒回调排队等父空闲`);
  if (bg > 0) hints.push(`${bg} 个后台命令运行中`);
  return `在途：${hints.join("，")}`;
}

/** 侧栏拖拽宽度：默认 260px，上下限 180–480px，App 落盘记忆。 */
export const DEFAULT_SIDEBAR_WIDTH = 260;
export const MIN_SIDEBAR_WIDTH = 180;
export const MAX_SIDEBAR_WIDTH = 480;
/** 已归档分区强制展开键：搜索命中归档优先，其次选中归档项；都没有回 null。键不变=同一强制态，键变化=新信号。 */
export function archivedForcedKey(searching: boolean, hasArchivedHit: boolean, selectedArchivedId: string | null): string | null {
  if (searching && hasArchivedHit) return "search";
  return selectedArchivedId ? `sel:${selectedArchivedId}` : null;
}

/** 强制键变化时的开合：新键到达（非 null）自动展开，键解除保持用户手动态——同一强制态下手动折叠不再被顶开。 */
export function archivedOpenAfterForcedChange(prevForcedKey: string | null, forcedKey: string | null, open: boolean): boolean {
  return prevForcedKey !== forcedKey && forcedKey !== null ? true : open;
}

export function clampSidebarWidth(w: number): number {
  // w<=0 只来自未存过（""→Number=0），回默认宽度而不是下限：从未拖过不该一上来就最窄。
  if (!Number.isFinite(w) || w <= 0) return DEFAULT_SIDEBAR_WIDTH;
  return Math.min(MAX_SIDEBAR_WIDTH, Math.max(MIN_SIDEBAR_WIDTH, Math.round(w)));
}

function label(t: Thread): string {
  const tag = !t.parentThreadId ? "Thread" : "SubThread";
  const kind = t.kind ? ` · ${t.kind}` : "";
  return `${tag}${kind}`;
}

/** 工种徽标降档：1 字符 + 现有 badge 变体分色，完整工种走 title/aria-label（颜色不作唯一信号）。 */
const KIND_BADGE: Record<ThreadKind, { short: string; variant: string }> = {
  worker: { short: "W", variant: "is-warn" },
  explorer: { short: "E", variant: "is-accent" },
  reviewer: { short: "R", variant: "is-danger" },
};

function loadCollapsed(): Set<string> {
  // 走 appStorage 唯一存储底座：缺失/脏形状/无痕统一回空集（全展开）。
  const arr = readJson(
    COLLAPSED_KEY,
    (v) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []),
    [],
  );
  return new Set(arr);
}

/** Branch 行绑定路径：只用于 tooltip 全路径展示，行内不再铺路径。 */
function branchPath(b: Branch): string {
  const p = (b.workspaces ?? [])[0]?.Path ?? "";
  return p !== "" ? p : "临时 Branch";
}

export default memo(function Sidebar({
  branches,
  threads,
  allThreads,
  selectedBranchId,
  selectedThreadId,
  onSelectThread,
  onCreateThread,
  onCreateBranch,
  creatingBranch = false,
  openBranchIds,
  onToggleBranch,
  onDelete,
  onDeleteBranch,
  onArchive,
  archivedThreads,
  onToggleSidebar,
  onOpenSettings,
  hasUpdate = false,
  sidebarOpen,
  sidebarWidth,
  onResizeSidebar,
}: Props) {
  const [collapsed, setCollapsed] = useState<Set<string>>(loadCollapsed);
  // 就地弹窗删除：点垃圾桶在行边浮一确认卡（不撑行高），再点删除才执行。
  // 复用 Settings 的 btn is-danger armed + btn is-ghost 取消，不新起按钮样式。
  // arm 态带快照（选中 + threads/branches/allThreads 引用）：切选中/列表刷新即渲染期派生失效，
  // 不再用 effect 同步清零（set-state-in-effect）；过期快照读出来就是 null。
  // kind 必存：Thread id 与 Branch id 同为随机串，单 id 会串行。
  type ArmedDelete = {
    kind: "thread" | "branch";
    id: string;
    sel: string;
    threads: Thread[];
    branches: Branch[];
    allThreads?: Thread[];
    archived: Thread[];
    confirmTitle: string;
    confirmDesc: string;
    anchorTop: number;
    anchorBottom: number;
    above: boolean;
    open: boolean;
  };
  const [armed, setArmed] = useState<ArmedDelete | null>(null);
  const sidebarRef = useRef<HTMLElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLElement | null>(null);
  const armedValid =
    armed &&
    armed.sel === selectedThreadId &&
    armed.open === sidebarOpen &&
    armed.threads === threads &&
    armed.branches === branches &&
    armed.allThreads === allThreads &&
    armed.archived === archivedThreads
      ? armed
      : null;
  const isConfirming = (kind: "thread" | "branch", id: string): boolean =>
    armedValid !== null && armedValid.kind === kind && armedValid.id === id;
  // 锚点：行相对侧栏的上下边，弹窗贴行下沿（下方不够贴上沿，用 translateY(-100%) 免量弹窗高）。
  const anchorOf = (e: ReactMouseEvent<HTMLElement>): { anchorTop: number; anchorBottom: number; above: boolean } | null => {
    const sidebar = sidebarRef.current;
    const row = (e.currentTarget as HTMLElement).closest(".tree-row");
    if (!sidebar || !row) return null;
    const s = sidebar.getBoundingClientRect();
    const r = row.getBoundingClientRect();
    const spaceBelow = s.bottom - r.bottom;
    const spaceAbove = r.top - s.top;
    const above = spaceBelow < 150 && spaceAbove > spaceBelow;
    return { anchorTop: r.top - s.top, anchorBottom: r.bottom - s.top, above };
  };
  const armThread = (t: Thread, e: ReactMouseEvent<HTMLElement>) => {
    if (isConfirming("thread", t.id)) return;
    const anchor = anchorOf(e);
    if (!anchor) return;
    const c = threadConfirm(t);
    triggerRef.current = e.currentTarget as HTMLElement;
    setArmed({ kind: "thread", id: t.id, sel: selectedThreadId, open: sidebarOpen, threads, branches, allThreads, archived: archivedThreads, confirmTitle: c.title, confirmDesc: c.desc, ...anchor });
  };
  const armBranch = (b: Branch, e: ReactMouseEvent<HTMLElement>) => {
    if (isConfirming("branch", b.id)) return;
    const anchor = anchorOf(e);
    if (!anchor) return;
    const c = branchConfirm(b);
    triggerRef.current = e.currentTarget as HTMLElement;
    setArmed({ kind: "branch", id: b.id, sel: selectedThreadId, open: sidebarOpen, threads, branches, allThreads, archived: archivedThreads, confirmTitle: c.title, confirmDesc: c.desc, ...anchor });
  };
  const disarm = (retarget = false) => {
    setArmed(null);
    if (retarget) triggerRef.current?.focus();
  };
  // 弹窗期：Esc 关（焦点归还垃圾桶；IME 组字豁免走 useEscapeKey 捕获阶段），
  // 弹窗/垃圾桶外点按关，滚轮/resize 关（锚点会漂移）。
  useEscapeKey(armedValid != null, () => disarm(true), { capture: true, preventDefault: true });
  useEffect(() => {
    if (!armedValid) return;
    const onPointer = (e: PointerEvent) => {
      const t = e.target as HTMLElement | null;
      if (t?.closest?.(".delete-popover") || t?.closest?.("[data-delete-btn]")) return;
      disarm();
    };
    const onScrollOrResize = () => disarm();
    document.addEventListener("pointerdown", onPointer, true);
    document.addEventListener("scroll", onScrollOrResize, true);
    window.addEventListener("resize", onScrollOrResize);
    return () => {
      document.removeEventListener("pointerdown", onPointer, true);
      document.removeEventListener("scroll", onScrollOrResize, true);
      window.removeEventListener("resize", onScrollOrResize);
    };
  }, [armedValid]);
  // 归档分区开合仅会话内存；分支组收起同理，空集=全展开。
  const [archivedOpen, setArchivedOpen] = useState(false);
  // 上一渲染的强制展开键：键变化时在渲染期按 archivedOpenAfterForcedChange 顶开（不走 effect 同步）。
  const [prevArchivedForcedKey, setPrevArchivedForcedKey] = useState<string | null>(null);
  const [archivedCollapsedBranches, setArchivedCollapsedBranches] = useState<Set<string>>(new Set());
  // 顶栏搜索：按标题过滤 Branch/Thread，只作用于已加载数据，不触发 fan-out。
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  // 右缘拖拽改宽：pointer capture 锁在把手上，move 按起始偏移算宽，up/cancel 收尾。
  const dragRef = useRef<{ startX: number; startW: number; pointerId: number } | null>(null);
  const handleResizeDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!sidebarOpen || e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    e.currentTarget.classList.add("dragging");
    dragRef.current = { startX: e.clientX, startW: sidebarWidth, pointerId: e.pointerId };
    e.preventDefault();
  };
  const handleResizeMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const s = dragRef.current;
    if (!s || s.pointerId !== e.pointerId) return;
    onResizeSidebar(s.startW + (e.clientX - s.startX));
  };
  const endResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragRef.current?.pointerId === e.pointerId) dragRef.current = null;
    e.currentTarget.classList.remove("dragging");
  };
  // 宽度把手键盘调整：侧栏在左，→ 往右扩宽、← 收窄，与拖拽方向同向（右面板在右侧故反向）；步长同右面板，Shift 加速。
  const handleResizeKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    const step = e.shiftKey ? 50 : 10;
    onResizeSidebar(sidebarWidth + (e.key === "ArrowRight" ? step : -step));
  };

  // 级联语义：按 parentThreadId 链数该 Thread 的全部子孙（含各级 SubThread）。
  const descendantCounts = useMemo(() => {
    const source = allThreads ?? threads;
    const byParent = new Map<string, string[]>();
    for (const t of source) {
      if (!t.parentThreadId) continue;
      const arr = byParent.get(t.parentThreadId) ?? [];
      arr.push(t.id);
      byParent.set(t.parentThreadId, arr);
    }
    const memo = new Map<string, number>();
    const count = (id: string, visiting: Set<string>): number => {
      const hit = memo.get(id);
      if (hit !== undefined) return hit;
      if (visiting.has(id)) return 0; // parent 链成环时切断递归，防爆栈
      visiting.add(id);
      let n = 0;
      for (const kid of byParent.get(id) ?? []) n += 1 + count(kid, visiting);
      visiting.delete(id);
      memo.set(id, n);
      return n;
    };
    for (const t of source) count(t.id, new Set<string>());
    return memo;
  }, [allThreads, threads]);

  // 级联文案：有子孙点名 N 个 SubThread 一并删除，无子孙只提示删磁盘文件（T6：动词中文，名词英文）。
  const deleteTitle = (t: Thread): string => {
    const n = descendantCounts.get(t.id) ?? 0;
    const name = t.title || t.id;
    return n > 0
      ? `删除 Thread“${name}”？其下 ${n} 个 SubThread 将一并删除，相关文件会从磁盘删除。`
      : `删除 Thread“${name}”？该 Thread 的相关文件会从磁盘删除。`;
  };

  // Branch 级联文案：点名Branch 下 N 个 Thread 一并删除（T6 口径：动词中文，名词英文）。
  const deleteBranchTitle = (b: Branch): string => {
    const n = b.threadIds.length;
    const name = b.title || b.id;
    return n > 0
      ? `删除 Branch“${name}”？其下 ${n} 个 Thread 将一并删除，相关文件会从磁盘删除。`
      : `删除 Branch“${name}”？该 Branch 的相关文件会从磁盘删除。`;
  };

  // 弹窗拆分版：标题加粗、后果 warn 色，tooltip 仍用上两 full 串。
  const threadConfirm = (t: Thread): { title: string; desc: string } => {
    const n = descendantCounts.get(t.id) ?? 0;
    const name = t.title || t.id;
    return n > 0
      ? { title: `删除 Thread“${name}”？`, desc: `其下 ${n} 个 SubThread 将一并删除，相关文件会从磁盘删除。` }
      : { title: `删除 Thread“${name}”？`, desc: `该 Thread 的相关文件会从磁盘删除。` };
  };
  const branchConfirm = (b: Branch): { title: string; desc: string } => {
    const n = b.threadIds.length;
    const name = b.title || b.id;
    return n > 0
      ? { title: `删除 Branch“${name}”？`, desc: `其下 ${n} 个 Thread 将一并删除，相关文件会从磁盘删除。` }
      : { title: `删除 Branch“${name}”？`, desc: `该 Branch 的相关文件会从磁盘删除。` };
  };

  const toggle = (id: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      // 有则删、无则加
      if (prev.has(id)) next.delete(id);
      else next.add(id);
      writeJson(COLLAPSED_KEY, [...next]);
      return next;
    });
  };

  // Branch 行计数口径：已归档的顶层 Thread 不再计入（归档只是封存，不该让Branch 的"个"虚高）。
  // 已知归档态只来自已加载数据（allThreads 含归档），未加载 Branch 的 id 无从判断，按存活计。
  // 删除文案仍用 threadIds.length 的全量口径（级联删的是整棵子树，含归档）。
  const archivedIds = useMemo(() => {
    const source = allThreads ?? threads;
    return new Set(source.filter((t) => t.status === "archived").map((t) => t.id));
  }, [allThreads, threads]);
  const activeThreadCount = (b: Branch): number =>
    b.threadIds.reduce((n, id) => n + (archivedIds.has(id) ? 0 : 1), 0);

  // 同Branch 内按 parentThreadId 组 SubThread（跨 Branch无父子，后端保证同 Branch继承）。
  const byBranch = useMemo(() => {
    const m = new Map<string, Thread[]>();
    for (const t of threads) {
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [threads]);

  const archivedByBranch = useMemo(() => {
    const m = new Map<string, Thread[]>();
    for (const t of archivedThreads) {
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [archivedThreads]);

  // 搜索只看已加载数据：Branch 名/路径/Thread 标题命中即留，不触发 fan-out；
  // 有 query 时命中Branch强制展开。
  const q = query.trim().toLowerCase();
  const searching = searchOpen && q !== "";
  const filteredByBranch = useMemo(() => {
    if (!searching) return null;
    const m = new Map<string, Thread[]>();
    for (const t of threads) {
      if (!(t.title || t.id).toLowerCase().includes(q)) continue;
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [threads, searching, q]);
  const filteredArchivedByBranch = useMemo(() => {
    if (!searching) return null;
    const m = new Map<string, Thread[]>();
    for (const t of archivedThreads) {
      if (!(t.title || t.id).toLowerCase().includes(q)) continue;
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [archivedThreads, searching, q]);
  const visibleBranches = searching
    ? branches.filter(
        (b) =>
          (b.title || b.id).toLowerCase().includes(q) ||
          branchPath(b).toLowerCase().includes(q) ||
          (filteredByBranch?.has(b.id) ?? false) ||
          (filteredArchivedByBranch?.has(b.id) ?? false),
      )
    : branches;
  // 强制展开信号：搜索命中归档或选中归档项时成键——新键自动展开，同一键内点标题折叠生效，
  // 不再像旧口径恒顶开（选中归档项时点「已归档」折不掉）。键变化的顶开在渲染期做状态调整。
  const archivedForced = archivedForcedKey(
    searching,
    (filteredArchivedByBranch?.size ?? 0) > 0,
    archivedThreads.some((t) => t.id === selectedThreadId) ? selectedThreadId : null,
  );
  if (prevArchivedForcedKey !== archivedForced) {
    setPrevArchivedForcedKey(archivedForced);
    setArchivedOpen(archivedOpenAfterForcedChange(prevArchivedForcedKey, archivedForced, archivedOpen));
  }
  const effectiveArchivedOpen = archivedOpen;

  // 单Branch 内分组：顶层 Thread 保持原顺序；父→子表新的在上（输入为旧→新，展示时反转）。
  const groupKids = (list: Thread[]) => {
    const byId = new Map(list.map((t) => [t.id, t]));
    const byParent = new Map<string, Thread[]>();
    for (const t of list) {
      if (!t.parentThreadId || !byId.has(t.parentThreadId)) continue;
      const arr = byParent.get(t.parentThreadId) ?? [];
      arr.push(t);
      byParent.set(t.parentThreadId, arr);
    }
    for (const [pid, arr] of byParent) byParent.set(pid, arr.slice().reverse());
    const topLevel = list.filter((t) => !t.parentThreadId || !byId.has(t.parentThreadId));
    return { byParent, topLevel };
  };

  // 分区内取消归档先保证活跃树可见：展开所属 Branch 并摘除自身/祖先折叠，否则行落到收起子树里看不见。
  const handleArchivedRowArchive = (t: Thread, archived: boolean) => {
    if (!archived) {
      if (!openBranchIds.includes(t.branchId)) onToggleBranch(t.branchId);
      const source = allThreads ?? threads;
      const byId = new Map(source.map((x) => [x.id, x]));
      const seen = new Set<string>();
      let cur: Thread | undefined = t;
      const toRemove = new Set<string>();
      while (cur && !seen.has(cur.id)) {
        seen.add(cur.id);
        toRemove.add(cur.id);
        cur = cur.parentThreadId ? byId.get(cur.parentThreadId) : undefined;
      }
      setCollapsed((prev) => {
        if (![...toRemove].some((id) => prev.has(id))) return prev;
        const next = new Set(prev);
        for (const id of toRemove) next.delete(id);
        writeJson(COLLAPSED_KEY, [...next]);
        return next;
      });
    }
    onArchive(t.id, archived);
  };

  const renderNode = (t: Thread, byParent: Map<string, Thread[]>, parentHint?: string, inArchivedPanel?: boolean): JSX.Element => {
    const kids = byParent.get(t.id) ?? [];
    const isCollapsed = collapsed.has(t.id);
    const archived = t.status === "archived";
    const running = t.status === "running";
    // SubThread 禁开子：行内无开子入口，开子只走 agent 的 spawn 工具调用。
    const isSub = !!t.parentThreadId;
    // 直接SubThread 中处于 running 的数量，供行元信息展示。
    const runningKids = kids.filter((k) => k.status === "running").length;
    // 行元信息的完整文案：可见部分压成「N子·K」，这里给 title 与读屏 sr-only 共用。
    const kidsHint = kids.length > 0 ? `${kids.length} 个 SubThread${runningKids > 0 ? `，${runningKids} 个运行中` : ""}` : "";
    const inflightTitle = inflightChip(t);
    const canDelete = !running;
    const canArchive = !running;
    const confirming = isConfirming("thread", t.id);
    return (
      <div key={t.id}>
        <div className={`tree-row${t.id === selectedThreadId ? " active" : ""}${archived ? " is-archived" : ""}${confirming ? " is-confirming" : ""}`}>
          {kids.length > 0 ? (
            <button
              className={`chev${isCollapsed ? "" : " open"}`}
              aria-expanded={!isCollapsed}
              title={isCollapsed ? "展开" : "折叠"}
              onClick={() => toggle(t.id)}
            >
              <Icon name="chevron-right" />
            </button>
          ) : (
            <span className="chev hidden" />
          )}
          <button
            className="tree-node"
            onClick={() => onSelectThread(t.id)}
            title={`${t.title || t.id}\n${label(t)} · ${t.status}${t.providerId ? `\nprovider: ${t.providerId}` : ""}${t.model ? `\nmodel: ${t.model}` : ""}`}
          >
            {/* 在途黄灯叠在状态图标右上角（不占横向行宽，也不被右侧 .node-actions 盖住） */}
            <span className="status-dot-wrap">
              <span className={`dot status-${t.status}`} role="img" aria-label={t.status}>
                <ThreadIcon status={t.status} />
              </span>
              {inflightTitle ? (
                <span className="inflight-dot" role="img" title={inflightTitle} aria-label={inflightTitle} />
              ) : null}
            </span>
            <span className="node-title">{t.title || t.id}</span>
            {parentHint && <span className="child-count">父：{parentHint}</span>}
            {/* 行元信息：SubThread 规模压成「N子·K」（折叠/展开都显示，保证折叠时也看得到子树规模） */}
            {kids.length > 0 && (
              <span className="child-count" title={kidsHint}>
                <span aria-hidden="true">
                  {kids.length}子{runningKids > 0 && <span className="child-running">·{runningKids}</span>}
                </span>
                <span className="sr-only">{kidsHint}</span>
              </span>
            )}
            {/* SubThread 工种徽标：1 字符 + 分色，完整工种在 title/aria-label；顶层 Thread 不显示 */}
            {isSub && (
              <span
                className={`badge is-square ${KIND_BADGE[t.kind].variant}`}
                role="img"
                aria-label={`工种 ${t.kind}`}
                title={`工种：${t.kind}`}
              >
                {KIND_BADGE[t.kind].short}
              </span>
            )}
          </button>
          <span className="node-actions">
            {canDelete ? (
              <button
                className="btn is-icon status-icon-btn danger"
                data-delete-btn
                title={deleteTitle(t)}
                aria-label={`删除 Thread ${t.title || t.id}`}
                aria-expanded={confirming}
                onClick={(e) => armThread(t, e)}
              >
                <Icon name="trash" />
              </button>
            ) : (
              <button
                className="btn is-icon status-icon-btn"
                title={running ? "运行中，稍后重试" : "不可删"}
                aria-label="删除（运行中不可删）"
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            {canArchive ? (
              <button
                className="btn is-icon status-icon-btn"
                title={archived ? "取消归档" : "归档"}
                aria-label={archived ? "取消归档" : "归档"}
                onClick={() => (inArchivedPanel ? handleArchivedRowArchive(t, !archived) : onArchive(t.id, !archived))}
              >
                <Icon name="archive" />
              </button>
            ) : (
              <button
                className="btn is-icon status-icon-btn"
                title="运行中，稍后重试"
                aria-label="归档（运行中不可归档）"
                disabled
              >
                <Icon name="archive" />
              </button>
            )}
          </span>
        </div>
        {kids.length > 0 && !isCollapsed && (
          <div className="tree-children">{kids.map((k) => renderNode(k, byParent, undefined, inArchivedPanel))}</div>
        )}
      </div>
    );
  };

  // Branch 根节点：森林文件树顶层。开合只动本节点，主视图选中不动；
  // 未展开的Branch 无数据（App 懒加载），展开即由 App 拉取；搜索命中时强制展开。
  const renderBranch = (b: Branch): JSX.Element => {
    const isSelected = b.id === selectedBranchId;
    const isOpen = searching || openBranchIds.includes(b.id);
    const list = (searching ? filteredByBranch?.get(b.id) : byBranch.get(b.id)) ?? [];
    const { byParent: branchParents, topLevel: branchTop } = groupKids(list);
    const activeCount = activeThreadCount(b);
    // 已加载 Thread 中有 running 即禁用删除（与 Thread 行同口径）；未加载 Branch以后端 409 为准。
    const runningInBranch = list.some((t) => t.status === "running");
    const canDeleteBranch = !runningInBranch;
    const confirmingBranch = isConfirming("branch", b.id);
    return (
      <div key={b.id}>
        <div className={`tree-row${isSelected ? " active" : ""}${confirmingBranch ? " is-confirming" : ""}`}>
          <button
            className={`chev${isOpen ? " open" : ""}`}
            aria-expanded={isOpen}
            title={isOpen ? "折叠" : "展开"}
            onClick={() => onToggleBranch(b.id)}
          >
            <Icon name="chevron-right" />
          </button>
          <button
            className="tree-node"
            onClick={() => onToggleBranch(b.id)}
            title={`Branch：${b.title || b.id}（${activeCount} 个 Thread）\n${branchPath(b)}`}
          >
            <span className="branch-icon" aria-hidden="true">
              <GrassBlock />
            </span>
            <span className="node-title">{b.title || b.id}</span>
            <span className="child-count">{activeCount} 个</span>
          </button>
          <span className="node-actions">
            {canDeleteBranch ? (
              <button
                className="btn is-icon status-icon-btn danger"
                data-delete-btn
                title={deleteBranchTitle(b)}
                aria-label={`删除 Branch ${b.title || b.id}`}
                aria-expanded={confirmingBranch}
                onClick={(e) => armBranch(b, e)}
              >
                <Icon name="trash" />
              </button>
            ) : (
              <button
                className="btn is-icon status-icon-btn"
                title="Branch 下有运行中的 Thread，稍后重试"
                aria-label="删除 Branch（运行中不可删）"
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            <button
              className="btn is-icon status-icon-btn"
              title="在此 Branch 下新建 Thread"
              aria-label="在此 Branch 下新建 Thread"
              onClick={() => onCreateThread(b.id)}
            >
              <Icon name="plus" />
            </button>
          </span>
        </div>
        {isOpen && (
          <div className="tree-children">
            {branchTop.map((t) => renderNode(t, branchParents))}
            {branchTop.length === 0 && !(searching && filteredArchivedByBranch?.has(b.id)) && (
              <div className="empty">
                空 Branch，
                <button className="link" onClick={() => onCreateThread(b.id)}>
                  新建 Thread
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    );
  };

  // 收起轨红点只看已加载的活跃 threads（与搜索同口径）：任一 running 或在途即亮，无数据则不显。
  const hasRunning = threads.some((t) => t.status === "running");
  const hasInflight = threads.some((t) => (t.wakeQueueCount ?? 0) > 0 || (t.runningBgJobs ?? 0) > 0);

  return (
    <aside className="sidebar" ref={sidebarRef}>
      <div className="sidebar-rail">
        <button
          type="button"
          className="btn is-icon status-icon-btn rail-action rail-logo"
          onClick={onToggleSidebar}
          title="展开侧栏"
          aria-label="展开侧栏"
        >
          <span className="brand-mark" aria-hidden="true">
            {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
            <PixelTree kind="oak" scale={1.5} />
          </span>
        </button>
        <button
          type="button"
          className="btn is-icon status-icon-btn rail-action"
          onClick={() => onCreateThread(selectedBranchId)}
          title="在当前 Branch 下新建 Thread"
          aria-label="在当前 Branch 下新建 Thread"
        >
          <Icon name="plus" />
        </button>
        <span className="status-gear-wrap">
          <button
            type="button"
            className="btn is-icon status-icon-btn rail-action"
            onClick={onOpenSettings}
            title={hasUpdate ? "设置（有新版，去软件更新查看）" : "供应商配置与默认模型"}
            aria-label="设置"
          >
            <Icon name="gear" strokeWidth={2} />
          </button>
          {hasUpdate ? <span className="status-update-dot" aria-hidden="true" /> : null}
        </span>
        {hasRunning || hasInflight ? (
          <span
            className="rail-running-dot"
            role="img"
            title={hasInflight ? "有运行中或在途（排队/后台命令）任务" : "有子任务运行中"}
            aria-label={hasInflight ? "有运行中或在途任务" : "有子任务运行中"}
          />
        ) : null}
      </div>
      <div className="brand-row">
        <span className="brand-mark" aria-hidden="true">
          {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
          <PixelTree kind="oak" scale={1.5} />
        </span>
        <span className="brand-name">tree</span>
        <span className="brand-actions">
          <span className="status-gear-wrap">
            <button
              className="btn is-icon status-icon-btn"
              onClick={onOpenSettings}
              title={hasUpdate ? "设置（有新版，去软件更新查看）" : "供应商配置与默认模型"}
              aria-label="设置"
            >
              <Icon name="gear" strokeWidth={2} />
            </button>
            {hasUpdate ? <span className="status-update-dot" aria-hidden="true" /> : null}
          </span>
          <button
            className="btn is-icon status-icon-btn"
            onClick={() => setSearchOpen((v) => !v)}
            title="搜索 Branch / Thread（只看已加载）"
            aria-label="搜索 Branch 或 Thread"
          >
            <Icon name="search" />
          </button>
          <button
            className="btn is-icon status-icon-btn"
            onClick={onToggleSidebar}
            title="收起侧栏"
            aria-label="收起侧栏"
          >
            <Icon name="panel-left" />
          </button>
        </span>
      </div>
      {searchOpen && (
        <div className="brand-search">
          <input
            className="set-input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape" && !e.nativeEvent.isComposing) {
                setQuery("");
                setSearchOpen(false);
              }
            }}
            placeholder="搜索 Branch / Thread 标题"
            aria-label="搜索 Branch 或 Thread"
            autoFocus
          />
          <div className="search-scope-hint">仅搜索已展开的 Branch，展开全部后更全</div>
        </div>
      )}
      <div className="sidebar-new">
        <button
          className="new-dialog-btn"
          onClick={() => onCreateThread(selectedBranchId)}
          title="在当前 Branch 下新建 Thread"
        >
          <span aria-hidden="true">⊕</span> 新建 Thread
        </button>
        <button className="new-branch-btn" onClick={onCreateBranch} disabled={creatingBranch} title="新建 Branch">
          {creatingBranch ? "等待系统选择…" : "＋ 新建 Branch"}
        </button>
      </div>
      {/* 不是 ARIA tree pattern（无 treeitem/键盘导航语义），仅作分组容器，展开态由各 chevron 按钮的 aria-expanded 承担 */}
      <div className="tree" aria-label="Branch 文件树">
        {visibleBranches.map(renderBranch)}
        {visibleBranches.length === 0 && (
          <div className="empty">
            {searching ? (
              "无匹配结果，换个关键词试试"
            ) : (
              <>
                暂无 Branch，
                <button className="link" onClick={onCreateBranch} disabled={creatingBranch}>
                  新建 Branch
                </button>
              </>
            )}
          </div>
        )}
      </div>
      <section className="archived-panel">
        <div className="archived-panel-head">
          <button
            type="button"
            className="archived-panel-toggle"
            aria-expanded={effectiveArchivedOpen}
            disabled={archivedThreads.length === 0}
            aria-label="已归档"
            onClick={() => setArchivedOpen(!effectiveArchivedOpen)}
          >
            <span className={`chev${effectiveArchivedOpen ? " open" : ""}`} aria-hidden="true">
              <Icon name="chevron-right" />
            </span>
            <span>已归档 ({archivedThreads.length})</span>
          </button>
          {/* threads 现恒为活跃份（App partitionArchived 派生），与归档计数同一行展示。 */}
          <span className="sidebar-foot-count">{threads.length} 个 Thread</span>
        </div>
        {effectiveArchivedOpen && archivedThreads.length > 0 && (
          <div className="archived-panel-body">
            {branches.map((b) => {
              const list = (searching ? filteredArchivedByBranch?.get(b.id) : archivedByBranch.get(b.id)) ?? [];
              if (list.length === 0) return null;
              const groupCollapsed = archivedCollapsedBranches.has(b.id);
              const { byParent: archivedParents, topLevel: archivedTop } = groupKids(list);
              const groupIds = new Set(list.map((t) => t.id));
              const parentHintFor = (t: Thread): string | undefined => {
                if (!t.parentThreadId || groupIds.has(t.parentThreadId)) return undefined;
                const parent = (allThreads ?? threads).find((x) => x.id === t.parentThreadId);
                return parent ? parent.title || parent.id : undefined;
              };
              return (
                <div key={b.id}>
                  <button
                    type="button"
                    className="archived-branch-head"
                    title={branchPath(b)}
                    aria-expanded={!groupCollapsed}
                    onClick={() =>
                      setArchivedCollapsedBranches((prev) => {
                        const next = new Set(prev);
                        if (prev.has(b.id)) next.delete(b.id);
                        else next.add(b.id);
                        return next;
                      })
                    }
                  >
                    <span className="node-title">{b.title || b.id}</span>
                    <span className="child-count">{list.length}</span>
                  </button>
                  {!groupCollapsed && (
                    <div className="tree-children">
                      {archivedTop.map((t) => renderNode(t, archivedParents, parentHintFor(t), true))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>
      {armedValid && (
        <div
          ref={popoverRef}
          className="delete-popover"
          role="alertdialog"
          aria-label={armedValid.confirmTitle}
          style={
            armedValid.above
              ? { top: armedValid.anchorTop - 4, transform: "translateY(-100%)" }
              : { top: armedValid.anchorBottom + 4 }
          }
        >
          <div className="delete-popover-title">{armedValid.confirmTitle}</div>
          <div className="delete-popover-desc">{armedValid.confirmDesc}</div>
          <div className="delete-popover-actions">
            <button type="button" className="btn is-ghost" autoFocus onClick={() => disarm(true)}>
              取消
            </button>
            <button
              type="button"
              className="btn is-danger armed"
              onClick={() => {
                const cur = armedValid;
                disarm();
                if (cur.kind === "thread") onDelete(cur.id);
                else onDeleteBranch(cur.id);
              }}
            >
              {armedValid.kind === "branch" ? "删除 Branch" : "删除"}
            </button>
          </div>
        </div>
      )}
      {sidebarOpen && (
        <div
          className="sidebar-resizer"
          role="separator"
          aria-orientation="vertical"
          aria-label="拖拽调整侧栏宽度，双击恢复默认"
          aria-valuemin={MIN_SIDEBAR_WIDTH}
          aria-valuemax={MAX_SIDEBAR_WIDTH}
          aria-valuenow={sidebarWidth}
          aria-valuetext={`${sidebarWidth}px`}
          tabIndex={0}
          title="拖拽调整宽度（←/→ 每按 10px，Shift 加速），双击恢复默认"
          onPointerDown={handleResizeDown}
          onPointerMove={handleResizeMove}
          onPointerUp={endResize}
          onPointerCancel={endResize}
          onKeyDown={handleResizeKeyDown}
          onDoubleClick={() => onResizeSidebar(DEFAULT_SIDEBAR_WIDTH)}
        />
      )}
    </aside>
  );
})
