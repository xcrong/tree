import { memo, useEffect, useMemo, useState } from "react";
import type { Branch } from "../types";

interface Props {
  branches: Branch[];
  /** 全量分支（未做归档过滤），用于按 parentId 链算级联删除的子孙数；缺省回落到 branches。 */
  allBranches?: Branch[];
  selectedId: string;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDelete: (id: string) => void;
  onArchive: (id: string, archived: boolean) => void;
  onSpawn: (parentId: string) => void;
  showArchived: boolean;
  onToggleArchived: () => void;
  archivedCount: number;
}

const COLLAPSED_KEY = "tree.sidebar.collapsed";

function label(b: Branch): string {
  const tag = b.depth === 0 ? "筐" : b.depth === 1 ? "会话" : "子会话";
  const kind = b.kind ? ` · ${b.kind}` : "";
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
  allBranches,
  selectedId,
  onSelect,
  onCreate,
  onDelete,
  onArchive,
  onSpawn,
  showArchived,
  onToggleArchived,
  archivedCount,
}: Props) {
  const [collapsed, setCollapsed] = useState<Set<string>>(loadCollapsed);
  // 行内两步删除：arm 的分支 id；点一次“删”变“确认删除？”，再点执行。
  // 复用 Settings 的 btn-danger armed + btn-ghost 取消，不新起样式。
  const [armedId, setArmedId] = useState<string | null>(null);

  // 切选中项 / 列表刷新（SSE/删后）时自动解除 arm 态，不残留。
  useEffect(() => {
    setArmedId(null);
  }, [selectedId, branches]);

  // 级联语义：按 parentId 链数该分支的全部子孙（含各级）。
  const descendantCounts = useMemo(() => {
    const source = allBranches ?? branches;
    const byParent = new Map<string, string[]>();
    for (const b of source) {
      if (!b.parentId) continue;
      const arr = byParent.get(b.parentId) ?? [];
      arr.push(b.id);
      byParent.set(b.parentId, arr);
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
    for (const b of source) count(b.id);
    return memo;
  }, [allBranches, branches]);

  // 级联文案：有子孙点名 N 个一并删除，无子孙只提示清磁盘文件。
  const deleteTitle = (b: Branch): string => {
    const n = descendantCounts.get(b.id) ?? 0;
    const name = b.goal || b.id;
    return n > 0
      ? `删除会话“${name}”？其下 ${n} 个子分支将一并删除，磁盘文件清掉。`
      : `删除会话“${name}”？磁盘文件清掉。`;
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

  const byId = new Map(branches.map((b) => [b.id, b]));
  const byParent = new Map<string, Branch[]>();
  for (const b of branches) {
    if (!b.parentId || !byId.has(b.parentId)) continue;
    const arr = byParent.get(b.parentId) ?? [];
    arr.push(b);
    byParent.set(b.parentId, arr);
  }
  // 顶层：没有父（筐/孤儿会话），保持原顺序。
  const topLevel = branches.filter((b) => !b.parentId || !byId.has(b.parentId));

  const renderNode = (b: Branch): JSX.Element => {
    const kids = byParent.get(b.id) ?? [];
    const isCollapsed = collapsed.has(b.id);
    const archived = b.status === "archived";
    const running = b.status === "running";
    const canDelete = b.depth !== 0 && !running;
    const canArchive = b.depth !== 0;
    const canSpawn = b.depth !== 0 && b.depth < 2 && !archived;
    return (
      <div className="tree-item" key={b.id}>
        <div className={`tree-row${b.id === selectedId ? " active" : ""}${archived ? " is-archived" : ""}`}>
          {kids.length > 0 ? (
            <button
              className={`chev${isCollapsed ? "" : " open"}`}
              aria-expanded={!isCollapsed}
              title={isCollapsed ? "展开" : "折叠"}
              onClick={() => toggle(b.id)}
            >
              ›
            </button>
          ) : (
            <span className="chev hidden" />
          )}
          <button
            className="tree-node"
            onClick={() => onSelect(b.id)}
            title={`${b.goal || b.id}\n${label(b)} · ${b.status}${b.providerId ? `\nprovider: ${b.providerId}` : ""}${b.model ? `\nmodel: ${b.model}` : ""}`}
          >
            <span className={`dot status-${b.status}`} />
            <span className="node-goal">{b.goal || b.id}</span>
          </button>
          <span className="node-actions">
            {canSpawn && (
              <button className="icon-btn" title="新建子会话" onClick={() => onSpawn(b.id)}>
                +
              </button>
            )}
            {canArchive && (
              <button
                className="icon-btn"
                title={archived ? "取消归档" : "归档"}
                onClick={() => onArchive(b.id, !archived)}
              >
                {archived ? "↩" : "档"}
              </button>
            )}
            {canDelete ? (
              armedId === b.id ? (
                <>
                  <button
                    className="btn-danger armed"
                    title={deleteTitle(b)}
                    autoFocus
                    onClick={() => {
                      setArmedId(null);
                      onDelete(b.id);
                    }}
                  >
                    确认删除？
                  </button>
                  <button
                    className="btn-ghost"
                    title="取消"
                    onClick={() => setArmedId(null)}
                  >
                    取消
                  </button>
                </>
              ) : (
                <button
                  className="icon-btn danger"
                  title={deleteTitle(b)}
                  onClick={() => setArmedId(b.id)}
                >
                  删
                </button>
              )
            ) : (
              b.depth !== 0 && (
                <button
                  className="icon-btn"
                  title={running ? "运行中，稍后重试" : "Depth0 根筐不可删"}
                  disabled
                >
                  删
                </button>
              )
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
        <span className="sidebar-title">Branches</span>
        <button className="new-btn" onClick={onCreate} title="新建会话">
          + 新建
        </button>
      </div>
      <div className="sidebar-sub">
        <button className="link" onClick={onToggleArchived}>
          {showArchived ? "隐藏已归档" : `显示已归档${archivedCount > 0 ? ` (${archivedCount})` : ""}`}
        </button>
      </div>
      <div className="tree">
        {topLevel.map(renderNode)}
        {branches.length === 0 && <div className="empty">暂无分支</div>}
      </div>
    </aside>
  );
})
