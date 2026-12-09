import { useState } from "react";
import type { Block, Message } from "../types";

// 块类型映射（AGENTS.md §5 + task 契约）：
//   text            -> markdown（BlockNote 只读）
//   reasoning       -> 折叠
//   toolcall/toolresult -> Tool Activity 组
//   subagent        -> 独立卡（由父组件按 children 关系注入）
//   文件 / Diff      -> 流顶置块（FileDiffBar，不在正文流里）

export function ReasoningFold({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="card reasoning">
      <button className="fold-head" onClick={() => setOpen((v) => !v)}>
        <span className="fold-arrow">{open ? "▾" : "▸"}</span>
        <span>思考过程（reasoning）</span>
      </button>
      {open && <pre className="fold-body">{text}</pre>}
    </div>
  );
}

export function ToolActivity({ calls, results }: { calls: Block[]; results: Block[] }) {
  const resultById = new Map(results.map((r) => [r.ToolID, r]));
  return (
    <div className="card tool">
      <div className="card-title">Tool Activity · {calls.length} 次调用</div>
      {calls.map((c) => {
        const r = resultById.get(c.ToolID);
        return (
          <div key={c.ToolID} className="tool-row">
            <div className="tool-head">
              <code className="tool-name">{c.Name || "tool"}</code>
              <span className="tool-id">{c.ToolID}</span>
              {r?.IsErr && <span className="err-badge">error</span>}
            </div>
            {c.Args && <pre className="tool-args">{c.Args}</pre>}
            {r && <pre className={`tool-result${r.IsErr ? " err" : ""}`}>{r.Text}</pre>}
          </div>
        );
      })}
      {/* 有 result 但无对应 call（孤儿 result）也展示，避免丢信息 */}
      {results
        .filter((r) => !calls.some((c) => c.ToolID === r.ToolID))
        .map((r) => (
          <div key={r.ToolID} className="tool-row">
            <div className="tool-head">
              <code className="tool-name">{r.Name || "result"}</code>
              <span className="tool-id">{r.ToolID}</span>
            </div>
            <pre className={`tool-result${r.IsErr ? " err" : ""}`}>{r.Text}</pre>
          </div>
        ))}
    </div>
  );
}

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

// 把后端 Message[] 转成展示 spans：
// 相邻 toolcall + 紧随的 tool role toolresult 合并为一个 Tool Activity 组。
export type Span =
  | { view: "user"; text: string }
  | { view: "assistant"; text: string }
  | { view: "reasoning"; text: string }
  | { view: "tool"; calls: Block[]; results: Block[] };

export function toSpans(messages: Message[]): Span[] {
  const spans: Span[] = [];
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    const blocks = Array.isArray(m?.Blocks) ? m.Blocks : [];
    if (m.Role === "user") {
      const text = blocks.filter((b) => b.Kind === "text").map((b) => b.Text).join("\n");
      if (text) spans.push({ view: "user", text });
      continue;
    }
    if (m.Role === "tool") {
      const results = blocks.filter((b) => b.Kind === "toolresult");
      const last = spans[spans.length - 1];
      if (last?.view === "tool") last.results.push(...results);
      else spans.push({ view: "tool", calls: [], results: [...results] });
      continue;
    }
    // assistant
    for (const b of blocks) {
      if (b.Kind === "reasoning") spans.push({ view: "reasoning", text: b.Text });
      else if (b.Kind === "text") spans.push({ view: "assistant", text: b.Text });
      else if (b.Kind === "toolcall") {
        const last = spans[spans.length - 1];
        if (last?.view === "tool") last.calls.push(b);
        else spans.push({ view: "tool", calls: [b], results: [] });
      }
    }
  }
  return spans;
}
