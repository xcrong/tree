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

// 工具 args 展示口径（头部摘要 + 展开全量）：原始 args 一律是 JSON，截断贴出来难读，
// 展开再整贴又与 output 重复（edit 的 diff、read 的路径）。故按工具取主键做人话摘要，
// 展开全量只在「头部未显全、且 output 里没有」时补原文（如 exec 长命令、edit/write 失败）。
export function parseToolArgs(args: string): Record<string, unknown> | null {
  try {
    const v: unknown = JSON.parse(args || "");
    if (v && typeof v === "object" && !Array.isArray(v)) return v as Record<string, unknown>;
  } catch {
    // 流式半截 args：解析不出，调用方回退原始截断文本。
  }
  return null;
}

const collapseWs = (s: string) => s.replace(/\s+/g, " ").trim();
const strField = (a: Record<string, unknown>, k: string) => {
  const v = a[k];
  return typeof v === "string" ? v.trim() : "";
};
const numField = (a: Record<string, unknown>, k: string) => {
  const v = a[k];
  return typeof v === "number" && Number.isFinite(v) ? String(v) : "";
};
const rawPreviewOf = (args: string) => collapseWs(args || "").slice(0, 80);

// 头部摘要：主键直显，在场次要字段缀在后面（read 的 offset/limit、grep 的 path/limit、exec 的 cwd）。
export function toolHeaderPreview(it: ToolItem): string {
  const a = parseToolArgs(it.args);
  if (!a) {
    if (it.name === "edit") {
      const first = (it.output || "").split("\n")[0]?.trim() ?? "";
      if (first.startsWith("edit ")) {
        const rest = first.slice(5).trim();
        const cut = rest.lastIndexOf(" (");
        return cut > 0 ? rest.slice(0, cut) : rest;
      }
    }
    return rawPreviewOf(it.args);
  }
  switch (it.name) {
    case "read": {
      const parts = [strField(a, "path")];
      const off = numField(a, "offset");
      if (off) parts.push(`offset=${off}`);
      const lim = numField(a, "limit");
      if (lim) parts.push(`limit=${lim}`);
      return parts.filter(Boolean).join(" ");
    }
    case "list":
    case "write":
    case "edit":
      return strField(a, "path");
    case "grep": {
      const parts = [strField(a, "pattern")];
      const p = strField(a, "path");
      if (p) parts.push(`in ${p}`);
      const lim = numField(a, "limit");
      if (lim) parts.push(`limit=${lim}`);
      return parts.filter(Boolean).join(" ");
    }
    case "exec": {
      const cmd = collapseWs(strField(a, "cmd")).slice(0, 80);
      const cwd = strField(a, "cwd");
      return cwd ? `${cmd} (in ${cwd})` : cmd;
    }
    case "spawn": {
      const title = strField(a, "title");
      if (title) {
        const kind = strField(a, "kind");
        return kind ? `${title} (${kind})` : title;
      }
      return collapseWs(strField(a, "task"));
    }
    default:
      return rawPreviewOf(it.args);
  }
}

// 展开后在 output 之上补的全量文本（`.cmd-args-full` 内容），null=不补：头部已显全、
// 或 output 已含该信息时不再重复贴 args。
export function toolFullArgsText(it: ToolItem): string | null {
  const a = parseToolArgs(it.args);
  const raw = it.args || "";
  if (!a) {
    if (it.name === "edit") return parseEditDiff(it.output) ? null : raw || null;
    return collapseWs(raw).length >= 80 ? raw : null;
  }
  switch (it.name) {
    case "read":
    case "list":
    case "grep": {
      // 头部已含全部在场字段；仅主键超长被头部截断时补原文主键。
      const primary = it.name === "grep" ? strField(a, "pattern") : strField(a, "path");
      return primary.length > 80 ? primary : null;
    }
    case "edit":
      return parseEditDiff(it.output) ? null : raw || null;
    case "write":
      // 成功时正文直接渲染 content（见 writeContent）；失败只有报错，贴全 args 便于排查。
      return it.isErr ? raw || null : null;
    case "exec": {
      const cmd = strField(a, "cmd");
      return cmd && (collapseWs(cmd).length > 80 || cmd.includes("\n")) ? cmd : null;
    }
    case "spawn": {
      const task = strField(a, "task");
      if (!task) return null;
      return strField(a, "title") || collapseWs(task).length > 80 || task.includes("\n") ? task : null;
    }
    default:
      return collapseWs(raw).length >= 80 ? raw : null;
  }
}

// write 成功正文：output 只有绝对路径（头部路径已够），正文改渲染 args.content 原文，
// 不把多行内容塞进转义 JSON；失败仍走 output 报错 + 全 args（toolFullArgsText）。
export function writeContent(it: ToolItem): string | null {
  if (it.name !== "write" || it.isErr) return null;
  const a = parseToolArgs(it.args);
  if (!a || typeof a.content !== "string") return null;
  return a.content;
}

export function ToolItemView({ it, defaultOpen }: { it: ToolItem; defaultOpen: boolean }) {
  const [open, setOpen] = useState(defaultOpen);
  const argPreview = toolHeaderPreview(it);
  const fullArgsText = toolFullArgsText(it);
  const content = writeContent(it);
  return (
    <div className={`terminal${it.isErr ? " err" : ""}`}>
      <button
        className="terminal-cmd terminal-toggle"
        onClick={() => setOpen((o) => !o)}
        title={open ? "折叠该条输出" : "展开该条输出"}
      >
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <span className="prompt">$</span>
        <span className="cmd-name">{it.name}</span>
        {argPreview && <code className="cmd-args">{argPreview}</code>}
      </button>
      {open && (
        <>
          {fullArgsText && (
            <div className="terminal-cmd">
              <code className="cmd-args cmd-args-full">{fullArgsText}</code>
            </div>
          )}
          {it.name === "edit" ? (
            <EditDiffView output={it.output} />
          ) : content !== null ? (
            <pre className="terminal-out">{content || "(empty)"}</pre>
          ) : (
            <pre className="terminal-out">{it.output || "(empty)"}</pre>
          )}
        </>
      )}
    </div>
  );
}
