import type { Branch } from "../types";

interface Props {
  branches: Branch[];
  selectedId: string;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDelete: (id: string) => void;
  onArchive: (id: string, archived: boolean) => void;
  onFork: (parentId: string) => void;
  showArchived: boolean;
  onToggleArchived: () => void;
  archivedCount: number;
}

function label(b: Branch): string {
  const tag = b.depth === 0 ? "筐" : b.depth === 1 ? "会话" : "子会话";
  const kind = b.kind ? ` · ${b.kind}` : "";
  return `${tag}${kind}`;
}

export default function Sidebar({
  branches,
  selectedId,
  onSelect,
  onCreate,
  onDelete,
  onArchive,
  onFork,
  showArchived,
  onToggleArchived,
  archivedCount,
}: Props) {
  const roots = branches.filter((b) => b.depth === 0);
  const byParent = new Map<string, Branch[]>();
  for (const b of branches) {
    if (!b.parentId) continue;
    const arr = byParent.get(b.parentId) ?? [];
    arr.push(b);
    byParent.set(b.parentId, arr);
  }

  const renderBranch = (b: Branch): JSX.Element => {
    const archived = b.status === "archived";
    const running = b.status === "running";
    const canDelete = b.depth !== 0 && !running;
    const canArchive = b.depth !== 0;
    const canFork = b.depth !== 0 && b.depth < 2 && !archived;
    return (
      <div key={b.id}>
        <div className={`tree-row${b.id === selectedId ? " active" : ""}${archived ? " is-archived" : ""}`}>
          <button
            className="tree-node"
            data-depth={b.depth}
            onClick={() => onSelect(b.id)}
            title={b.goal}
          >
            <span className={`dot status-${b.status}`} />
            <span className="node-main">
              <span className="node-goal">{b.goal || b.id}</span>
              <span className="node-meta">
                {label(b)} · {b.status}
              </span>
            </span>
          </button>
          <span className="node-actions">
            {canFork && (
              <button
                className="icon-btn"
                title="新建子会话"
                onClick={() => onFork(b.id)}
              >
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
              <button
                className="icon-btn danger"
                title="删除会话（子分支保留）"
                onClick={() => onDelete(b.id)}
              >
                删
              </button>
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
        {(byParent.get(b.id) ?? []).map(renderBranch)}
      </div>
    );
  };

  // depth0 不在 children 索引里、也没有 parentId 的分支也兜底展示
  const orphans = branches.filter(
    (b) => b.depth !== 0 && !branches.some((p) => p.id === b.parentId),
  );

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
        {roots.map(renderBranch)}
        {orphans.map(renderBranch)}
        {branches.length === 0 && <div className="empty">暂无分支</div>}
      </div>
    </aside>
  );
}
