import { useState } from "react";

// toolrun：一次工具调用回合（Delta 式 `Ran N commands ›`）。
// 纯 React 组件，不再依赖 BlockNote 的 createReactBlockSpec。
// assistant 消息里的 toolcall + 紧随其后的 tool 消息按 ToolID 配对后传入。

export interface ToolItem {
  name: string;
  args: string;
  output: string;
  isErr: boolean;
}

export function ToolRunView({ summary, items }: { summary: string; items: ToolItem[] }) {
  const [open, setOpen] = useState(false);
  const failed = items.some((it) => it.isErr);
  return (
    <div className={`toolrun${failed ? " failed" : ""}`}>
      <button
        className="toolrun-head"
        onClick={() => setOpen((o) => !o)}
        title={open ? "折叠工具输出" : "展开工具输出"}
      >
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <span className={`dot status-${failed ? "failed" : "succeeded"}`} />
        <span className="toolrun-summary">{summary || "tools"}</span>
        <span className="toolrun-count">{items.length}</span>
      </button>
      {open && (
        <div className="toolrun-body">
          {items.map((it, i) => (
            <ToolItemView key={i} it={it} defaultOpen={items.length === 1} />
          ))}
        </div>
      )}
    </div>
  );
}

// 组内单条：目录式二级折叠，默认收起（单条组直接展开看输出）。
function ToolItemView({ it, defaultOpen }: { it: ToolItem; defaultOpen: boolean }) {
  const [open, setOpen] = useState(defaultOpen);
  const argPreview = (it.args || "").replace(/\s+/g, " ").trim().slice(0, 80);
  return (
    <div className={`terminal${it.isErr ? " err" : ""}`}>
      <button
        className="terminal-cmd terminal-toggle"
        onClick={() => setOpen((o) => !o)}
        title={open ? "折叠该条输出" : "展开该条输出"}
      >
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <span className={`dot status-${it.isErr ? "failed" : "succeeded"}`} />
        <span className="prompt">$</span>
        <span className="cmd-name">{it.name}</span>
        {argPreview && <code className="cmd-args">{argPreview}</code>}
      </button>
      {open && (
        <>
          {it.args && argPreview.length >= 80 && (
            <div className="terminal-cmd" title={it.args}>
              <code className="cmd-args cmd-args-full">{it.args}</code>
            </div>
          )}
          <pre className="terminal-out">{it.output || "(empty)"}</pre>
        </>
      )}
    </div>
  );
}
