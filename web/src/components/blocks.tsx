// 中央单文档之外的导航/顶置块（AGENTS.md §5 + task 契约）。
// 正文流由 BlockStream 在单个 BlockNote editor 内拼装（标题/引用/排版/代码块），
// 不再按消息切卡；这里只留：
//   subagent        -> 独立导航卡（由父组件按 children 关系注入，挂文档下方）
//   文件 / Diff      -> 流顶置块（FileDiffBar，live 下暂无数据源先隐藏）

export function SubagentCard({
  branchId,
  goal,
  status,
  onOpen,
}: {
  branchId: string;
  goal: string;
  status: string;
  onOpen: (id: string) => void;
}) {
  return (
    <div className="card subagent">
      <div className="card-title">Subagent · {branchId}</div>
      <div className="subagent-goal">{goal}</div>
      <div className="subagent-foot">
        <span className={`dot status-${status}`} />
        <span>{status}</span>
        <button className="link" onClick={() => onOpen(branchId)}>
          跳转 →
        </button>
      </div>
    </div>
  );
}

export function FileDiffBar({ files, diffStat }: { files: { path: string; lines: string }[]; diffStat: string }) {
  return (
    <div className="top-pinned">
      <div className="card files">
        <div className="card-title">文件 · {files.length}</div>
        {files.map((f) => (
          <div key={f.path} className="file-row">
            <code>{f.path}</code>
            <span className="file-lines">{f.lines}</span>
          </div>
        ))}
      </div>
      <div className="card diff">
        <div className="card-title">Diff</div>
        <div className="diff-stat">{diffStat}</div>
      </div>
    </div>
  );
}
