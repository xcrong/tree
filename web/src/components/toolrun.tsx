import { useState } from "react";
import { createReactBlockSpec } from "@blocknote/react";

// toolrun：一次工具调用回合（Delta 式 `Ran N commands ›`）。
// assistant 消息里的 toolcall + 紧随其后的 tool 消息按 ToolID 配对，
// 整回合压成一个块：默认折叠只露一行，点开展开暗色 terminal。
// props 必须是 JSON 可序列化（BlockNote 要求）：items 走 JSON 字符串。

export interface ToolItem {
  name: string;
  args: string;
  output: string;
  isErr: boolean;
}

function parseItems(raw: string): ToolItem[] {
  try {
    const v: unknown = JSON.parse(raw);
    if (!Array.isArray(v)) return [];
    return v.filter(
      (x): x is ToolItem =>
        typeof x === "object" &&
        x !== null &&
        typeof (x as ToolItem).name === "string" &&
        typeof (x as ToolItem).output === "string",
    );
  } catch {
    return [];
  }
}

export const ToolRunBlock = createReactBlockSpec(
  {
    type: "toolrun",
    propSchema: {
      summary: { default: "" },
      items: { default: "[]" },
    },
    content: "none",
  },
  {
    render: ({ block, contentRef }) => {
      const [open, setOpen] = useState(false);
      const items = parseItems(block.props.items);
      const failed = items.some((it) => it.isErr);
      return (
        <div ref={contentRef} className={`toolrun${failed ? " failed" : ""}`}>
          <button
            className="toolrun-head"
            onClick={() => setOpen((o) => !o)}
            title={open ? "折叠工具输出" : "展开工具输出"}
          >
            <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
            <span className={`dot status-${failed ? "failed" : "succeeded"}`} />
            <span className="toolrun-summary">{block.props.summary || "tools"}</span>
            <span className="toolrun-count">{items.length}</span>
          </button>
          {open && (
            <div className="toolrun-body">
              {items.map((it, i) => (
                <div key={i} className={`terminal${it.isErr ? " err" : ""}`}>
                  <div className="terminal-cmd" title={it.args}>
                    <span className="prompt">$</span>
                    <span className="cmd-name">{it.name}</span>
                    {it.args && <code className="cmd-args">{it.args}</code>}
                  </div>
                  <pre className="terminal-out">{it.output || "(empty)"}</pre>
                </div>
              ))}
            </div>
          )}
        </div>
      );
    },
  },
);

// toolRunBlock 拼一个 toolrun 待插块（配对逻辑在 BlockStream，只做装配）。
export function toolRunBlock(summary: string, items: ToolItem[]) {
  return {
    type: "toolrun",
    props: { summary, items: JSON.stringify(items) },
  } as const;
}
