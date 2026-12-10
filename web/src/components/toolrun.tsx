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
// edit 工具输出走内联 diff 分行渲染（@@ hunk / +/-/ctx），解析不出则回退纯文本。
export type EditDiffRow = {
  kind: "head" | "hunk" | "add" | "del" | "ctx" | "plain";
  text: string;
};

export function parseEditDiff(output: string): EditDiffRow[] | null {
  const src = output ?? "";
  if (!src.trim()) return null;
  const lines = src.split("\n");
  if (lines.length > 0 && lines[lines.length - 1] === "") lines.pop();
  let hasDiff = false;
  const rows: EditDiffRow[] = lines.map((line, i) => {
    if (line.startsWith("@@") && line.indexOf("@@", 2) !== -1) {
      hasDiff = true;
      return { kind: "hunk", text: line } as EditDiffRow;
    }
    if (line.startsWith("+ ")) {
      hasDiff = true;
      return { kind: "add", text: line.slice(2) };
    }
    if (line.startsWith("- ")) {
      hasDiff = true;
      return { kind: "del", text: line.slice(2) };
    }
    if (line.startsWith("  ")) {
      return { kind: "ctx", text: line.slice(2) };
    }
    if (i === 0) return { kind: "head", text: line };
    return { kind: "plain", text: line };
  });
  if (!hasDiff) return null;
  return rows;
}

function EditDiffView({ output }: { output: string }) {
  const rows = parseEditDiff(output);
  if (!rows) return <pre className="terminal-out">{output || "(empty)"}</pre>;
  return (
    <div className="diff">
      {rows.map((r, i) => {
        if (r.kind === "hunk") return <div key={i} className="diff-hunk">{r.text || " "}</div>;
        if (r.kind === "add") return <div key={i} className="diff-add">{r.text || " "}</div>;
        if (r.kind === "del") return <div key={i} className="diff-del">{r.text || " "}</div>;
        if (r.kind === "ctx") return <div key={i} className="diff-ctx">{r.text || " "}</div>;
        if (r.kind === "head") return <div key={i} className="diff-head">{r.text || " "}</div>;
        return <div key={i} className="diff-plain">{r.text || " "}</div>;
      })}
    </div>
  );
}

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
          {it.name === "edit" ? (
            <EditDiffView output={it.output} />
          ) : (
            <pre className="terminal-out">{it.output || "(empty)"}</pre>
          )}
        </>
      )}
    </div>
  );
}
