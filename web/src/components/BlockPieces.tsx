import { useState, type ReactNode } from "react";
import { ToolItemView } from "./toolrun";
import { groupBody, groupTitle, type GroupSeqItem } from "./segPlan";
import { MemoMarkdown } from "./markdownParts";

function splitParas(text: string): string[] {
  return text
    .split(/\n{2,}/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// user 文本分片：围栏代码块单独直出，其余仍按段走引用块（保持纯文本口径，不渲染 markdown）。
// 围栏认 ``` 起头行（语言标注可选），闭合为下一行单独的 ```；未闭合围栏整段按代码。
type UserPart = { t: "text"; text: string } | { t: "code"; text: string };
function splitUserParts(text: string): UserPart[] {
  const lines = text.split("\n");
  const parts: UserPart[] = [];
  let buf: string[] = [];
  let code: string[] | null = null;
  const flushText = () => {
    const t = buf.join("\n");
    buf = [];
    for (const p of splitParas(t)) parts.push({ t: "text", text: p });
  };
  const flushCode = () => {
    if (code) {
      const t = code.join("\n");
      if (t.trim()) parts.push({ t: "code", text: t });
    }
    code = null;
  };
  for (const line of lines) {
    const isFence = line.trimStart().startsWith("```");
    if (code) {
      if (isFence && line.trim() === "```") flushCode();
      else code.push(line);
      continue;
    }
    if (isFence) {
      flushText();
      code = [];
      continue;
    }
    buf.push(line);
  }
  if (code) flushCode();
  else flushText();
  return parts;
}

// 消息时间章：RFC3339 → 本地时 HH:mm，跨天带日期（MM-DD HH:mm）；非法/缺失回空串不渲染。
export function formatMsgTime(at: string | undefined): string {
  if (!at) return "";
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  const now = new Date();
  const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  if (sameDay) return `${hh}:${mm}`;
  const mo = String(d.getMonth() + 1).padStart(2, "0");
  const da = String(d.getDate()).padStart(2, "0");
  return `${mo}-${da} ${hh}:${mm}`;
}

// user 文本块：代码围栏用 .user-code 直出，其余段落是普通正文段落。
// 着色已上移到外层 .user-turn 色带，段内不再自带引用符，避免色带里再套一层竖线。
export function UserTextBlock({ text }: { text: string }) {
  const parts = splitUserParts(text);
  return (
    <div className="user-text">
      {parts.map((p, i) =>
        p.t === "code" ? (
          <pre className="user-code" key={i}>
            {p.text}
          </pre>
        ) : (
          <div className="user-para" key={i}>
            {p.text}
          </div>
        ),
      )}
    </div>
  );
}

// opencode 式折叠组：连续的思考+工具（无正文隔断）收成一行 “N tools, M thoughts”，默认收起。
// 组内严格保序：按到达顺序穿插渲染，工具逐条平铺（无内层折叠），单工具组展开即看输出。

export function RunGroupView({ seq }: { seq: GroupSeqItem[] }) {
  const [open, setOpen] = useState(false);
  const summary = groupTitle(seq);
  // 组内有失败工具时整行标红（与 ToolRunView failed 口径一致），不展开也能看出本组有错。
  const failed = seq.some((s) => s.t === "tool" && s.item.isErr);
  // 组内按原顺序渲染：思考即原单卡，工具逐条平铺（组展开即见各行，点行看输出）。
  const body: ReactNode[] = groupBody(seq).map((s) =>
    s.t === "thought" ? (
      <details className="reasoning-block" key={s.key}>
        <summary className="reasoning-head">思考</summary>
        <pre className="reasoning-body">{s.text}</pre>
      </details>
    ) : (
      <ToolItemView key={s.key} it={s.item} defaultOpen={s.defaultOpen} />
    ),
  );
  return (
    <div className={`toolrun${failed ? " failed" : ""}`}>
      <button className="toolrun-head" aria-expanded={open} onClick={() => setOpen((o) => !o)} title={open ? "折叠" : "展开"}>
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <span className="toolrun-summary">{summary}</span>
      </button>
      {open && <div className="toolrun-body">{body}</div>}
    </div>
  );
}

// 压缩落档案：插在压缩切分点的特殊块。header 常显（模式+条数+时间），
// 摘要正文默认收起、点开展示 markdown；snapshot 无摘要，只展示归档路径。
export function CompactHistoryCard({
  mode,
  before,
  after,
  at,
  snapshotPath,
  text,
}: {
  mode: "auto" | "soft" | "snapshot";
  before?: number;
  after?: number;
  at?: string;
  snapshotPath?: string;
  text: string;
}) {
  const [open, setOpen] = useState(false);
  const modeLabel = mode === "snapshot" ? "手动快照" : mode === "soft" ? "手动摘要" : "自动";
  const count = before !== undefined && after !== undefined ? ` · ${before}→${after} 条` : "";
  let time = "";
  if (at) {
    const d = new Date(at);
    if (!Number.isNaN(d.getTime())) time = ` · ${d.toLocaleString()}`;
  }
  const hasSummary = text.trim() !== "";
  return (
    <div className="compact-history">
      <button
        className="compact-history-head"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={snapshotPath ?? (hasSummary ? text.slice(0, 200) : "上下文压缩")}
      >
        <span className="compact-history-dot" />
        <span className="compact-history-summary">
          上下文压缩 · {modeLabel}
          {count}
          {time}
        </span>
        <span className="compact-history-chev">{open ? "⌄" : "›"}</span>
      </button>
      {open && (
        <div className="compact-history-body">
          {mode === "snapshot" ? (
            <div className="compact-history-snapshot">
              原始 {before ?? "前序"} 条消息已归档，快照无摘要、模型只保留尾部继续对话
              {snapshotPath ? (
                <>
                  ：<span className="compact-history-path">{snapshotPath}</span>
                </>
              ) : (
                "。"
              )}
            </div>
          ) : hasSummary ? (
            <div className="md-body">
              <MemoMarkdown source={text} />
            </div>
          ) : (
            <div className="compact-history-snapshot">(空摘要)</div>
          )}
        </div>
      )}
    </div>
  );
}
