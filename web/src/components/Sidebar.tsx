import { memo, useEffect, useMemo, useState, type JSX } from "react";
import type { Branch, Thread } from "../types";

interface Props {
  /** 项目筐列表（只装 Thread ID），三级展示顶层，点切筐。 */
  branches: Branch[];
  /** 当前筐下会话列表（含 SubThread，用 parentThreadId 区分）。 */
  threads: Thread[];
  /** 全量会话（未做归档过滤），用于按 parentThreadId 链算级联删除的子孙数；缺省回落到 threads。 */
  allThreads?: Thread[];
  selectedBranchId: string;
  selectedThreadId: string;
  onSelectBranch: (id: string) => void;
  onSelectThread: (id: string) => void;
  onCreate: () => void;
  onDelete: (id: string) => void;
  onArchive: (id: string, archived: boolean) => void;
  onSpawn: (threadId: string) => void;
  showArchived: boolean;
  onToggleArchived: () => void;
  archivedCount: number;
}

const COLLAPSED_KEY = "tree.threads.collapsed";

function label(t: Thread): string {
  const tag = !t.parentThreadId ? "Thread" : "SubThread";
  const kind = t.kind ? ` · ${t.kind}` : "";
  return `${tag}${kind}`;
}

function loadCollapsed(): Set<string> {
  try {
    const raw = localStorage.getItem(COLLAPSED_KEY);
    const arr: unknown = raw ? JSON.parse(raw) : [];
    return new Set(Array.isArray(arr) ? arr.filter((x): x is string => typeof x === "string") : []);
  } catch {
    return new Set();
  }
}

export default memo(function Sidebar({
  branches,
  threads,
  allThreads,
  selectedBranchId,
  selectedThreadId,
  onSelectBranch,
  onSelectThread,
  onCreate,
  onDelete,
  onArchive,
  onSpawn,
  showArchived,
  onToggleArchived,
  archivedCount,
}: Props) {
  const [collapsed, setCollapsed] = useState<Set<string>>(loadCollapsed);
  // 行内两步删除：arm 的 Thread id；点一次“删”变“确认删除？”，再点执行。
  // 复用 Settings 的 btn-danger armed + btn-ghost 取消，不新起样式。
  const [armedId, setArmedId] = useState<string | null>(null);

  // 切选中项 / 列表刷新（SSE/删后）时自动解除 arm 态，不残留。
  useEffect(() => {
    setArmedId(null);
  }, [selectedThreadId, threads]);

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
    const count = (id: string): number => {
      const hit = memo.get(id);
      if (hit !== undefined) return hit;
      let n = 0;
      for (const kid of byParent.get(id) ?? []) n += 1 + count(kid);
      memo.set(id, n);
      return n;
    };
    for (const t of source) count(t.id);
    return memo;
  }, [allThreads, threads]);

  // 级联文案：有子孙点名 N 个 SubThread 一并删除，无子孙只提示清磁盘文件（T6：动词中文，名词英文）。
  const deleteTitle = (t: Thread): string => {
    const n = descendantCounts.get(t.id) ?? 0;
    const name = t.title || t.id;
    return n > 0
      ? `删除 Thread“${name}”？其下 ${n} 个 SubThread 将一并删除，磁盘文件清掉。`
      : `删除 Thread“${name}”？磁盘文件清掉。`;
  };

  const toggle = (id: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      try {
        localStorage.setItem(COLLAPSED_KEY, JSON.stringify([...next]));
      } catch {
        // 持久化失败不影响折叠本身
      }
      return next;
    });
  };

  const byId = new Map(threads.map((t) => [t.id, t]));
  const byParent = new Map<string, Thread[]>();
  for (const t of threads) {
    if (!t.parentThreadId || !byId.has(t.parentThreadId)) continue;
    const arr = byParent.get(t.parentThreadId) ?? [];
    arr.push(t);
    byParent.set(t.parentThreadId, arr);
  }
  // 顶层 Thread：没有父（顶层会话），保持原顺序。
  const topLevel = threads.filter((t) => !t.parentThreadId || !byId.has(t.parentThreadId));

  const renderNode = (t: Thread): JSX.Element => {
    const kids = byParent.get(t.id) ?? [];
    const isCollapsed = collapsed.has(t.id);
    const archived = t.status === "archived";
    const running = t.status === "running";
    // Thread 顶层可开子，SubThread 禁开子（SubThread 无 spawn 入口）。
    const isSub = !!t.parentThreadId;
    // 直接子会话中处于 running 的数量，供行元信息展示。
    const runningKids = kids.filter((k) => k.status === "running").length;
    const canDelete = !running;
    const canArchive = true;
    const canSpawn = !isSub && !archived;
    return (
      <div className="tree-item" key={t.id}>
        <div className={`tree-row${t.id === selectedThreadId ? " active" : ""}${archived ? " is-archived" : ""}`}>
          {kids.length > 0 ? (
            <button
              className={`chev${isCollapsed ? "" : " open"}`}
              aria-expanded={!isCollapsed}
              title={isCollapsed ? "展开" : "折叠"}
              onClick={() => toggle(t.id)}
            >
              ›
            </button>
          ) : (
            <span className="chev hidden" />
          )}
          <button
            className="tree-node"
            onClick={() => onSelectThread(t.id)}
            title={`${t.title || t.id}\n${label(t)} · ${t.status}${t.providerId ? `\nprovider: ${t.providerId}` : ""}${t.model ? `\nmodel: ${t.model}` : ""}`}
          >
            <span className={`dot status-${t.status}`} role="img" aria-label={t.status} />
            <span className="node-title">{t.title || t.id}</span>
            {/* 行元信息：子会话聚合（折叠/展开都显示，保证折叠时也看得到子树规模） */}
            {kids.length > 0 && (
              <span className="child-count">
                {kids.length} 子{runningKids > 0 ? ` · ${runningKids} 运行中` : ""}
              </span>
            )}
            {/* SubThread 工种徽标：worker / scout / reviewer；顶层 Thread 不显示 */}
            {isSub && <span className="kind-badge">{t.kind}</span>}
          </button>
          <span className="node-actions">
            {canSpawn && armedId !== t.id && (
              <button
                className="icon-btn"
                title="新建 SubThread"
                aria-label="新建 SubThread"
                onClick={() => onSpawn(t.id)}
              >
                +
              </button>
            )}
            {canArchive && armedId !== t.id && (
              <button
                className="icon-btn"
                title={archived ? "取消归档" : "归档"}
                aria-label={archived ? "取消归档" : "归档"}
                onClick={() => onArchive(t.id, !archived)}
              >
                {archived ? "↩" : "归档"}
              </button>
            )}
            {canDelete ? (
              armedId === t.id ? (
                <>
                  <button
                    className="btn-danger armed"
                    title={deleteTitle(t)}
                    aria-label="确认删除"
                    autoFocus
                    onClick={() => {
                      setArmedId(null);
                      onDelete(t.id);
                    }}
                  >
                    确认删除？
                  </button>
                  <button
                    className="btn-ghost"
                    title="取消"
                    aria-label="取消"
                    onClick={() => setArmedId(null)}
                  >
                    取消
                  </button>
                </>
              ) : (
                <button
                  className="icon-btn danger"
                  title={deleteTitle(t)}
                  aria-label="删除"
                  onClick={() => setArmedId(t.id)}
                >
                  删
                </button>
              )
            ) : (
              <button
                className="icon-btn"
                title={running ? "运行中，稍后重试" : "不可删"}
                aria-label="删除（运行中不可删）"
                disabled
              >
                删
              </button>
            )}
          </span>
        </div>
        {kids.length > 0 && !isCollapsed && (
          <div className="tree-children">{kids.map(renderNode)}</div>
        )}
      </div>
    );
  };

  return (
    <aside className="sidebar">
      <div className="sidebar-head">
        <span className="sidebar-title">Threads</span>
        <button className="new-btn" onClick={onCreate} title="新建 Thread">
          + 新建
        </button>
      </div>
      {branches.length > 0 && (
        <div className="sidebar-sub" aria-label="Branch 筐切换">
          {branches.map((b) => (
            <button
              key={b.id}
              className={"link" + (b.id === selectedBranchId ? " active" : "")}
              title={`Branch 筐：${b.title || b.id}（${b.threadIds.length} 个 Thread）`}
              onClick={() => onSelectBranch(b.id)}
              style={b.id === selectedBranchId ? { fontWeight: 700 } : undefined}
            >
              {b.title || b.id}
            </button>
          ))}
        </div>
      )}
      <div className="tree">
        {topLevel.map(renderNode)}
        {threads.length === 0 && <div className="empty">暂无 Thread</div>}
      </div>
      <div className="sidebar-foot">
        <button className="link" onClick={onToggleArchived}>
          {showArchived ? "隐藏已归档" : `已归档${archivedCount > 0 ? ` (${archivedCount})` : ""}`}
        </button>
        <span className="sidebar-foot-count">{threads.length} 个会话</span>
      </div>
    </aside>
  );
})
