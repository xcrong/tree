// 中央单文档之外的顶置块（AGENTS.md §5 + task 契约）。
// 正文流由 BlockStream 在单个 BlockNote editor 内拼装（标题/引用/排版/代码块/内联卡），
// 不再按消息切卡；这里只留：
//   文件 / Diff      -> 流顶置块（FileDiffBar，live 下暂无数据源先隐藏）
// 子分支卡与 done 行已内联进正文流（BlockStream 内自定义块），不再挂文档下方。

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
