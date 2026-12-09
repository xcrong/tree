import type { Branch } from "../types";

interface Props {
  branches: Branch[];
  selectedId: string;
  onSelect: (id: string) => void;
  mockMode: boolean;
}

function label(b: Branch): string {
  const tag = b.depth === 0 ? "筐" : b.depth === 1 ? "会话" : "子会话";
  const kind = b.kind ? ` · ${b.kind}` : "";
  return `${tag}${kind}`;
}

export default function Sidebar({ branches, selectedId, onSelect, mockMode }: Props) {
  const roots = branches.filter((b) => b.depth === 0);
  const byParent = new Map<string, Branch[]>();
  for (const b of branches) {
    if (!b.parentId) continue;
    const arr = byParent.get(b.parentId) ?? [];
    arr.push(b);
    byParent.set(b.parentId, arr);
  }

  const renderBranch = (b: Branch): JSX.Element => (
    <div key={b.id}>
      <button
        className={`tree-node${b.id === selectedId ? " active" : ""}`}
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
      {(byParent.get(b.id) ?? []).map(renderBranch)}
    </div>
  );

  // depth0 不在 children 索引里、也没有 parentId 的分支也兜底展示
  const orphans = branches.filter(
    (b) => b.depth !== 0 && !branches.some((p) => p.id === b.parentId),
  );

  return (
    <aside className="sidebar">
      <div className="sidebar-head">
        <span className="sidebar-title">Branches</span>
        {mockMode && <span className="mock-badge">mock</span>}
      </div>
      <div className="tree">
        {roots.map(renderBranch)}
        {orphans.map(renderBranch)}
        {branches.length === 0 && <div className="empty">暂无分支</div>}
      </div>
      <div className="sidebar-foot">MaxDepth=2 · Depth2 不可再 fork</div>
    </aside>
  );
}
