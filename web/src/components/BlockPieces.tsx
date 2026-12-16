import { useEffect, useRef, useState, type ReactNode } from "react";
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
// 围栏认 ``` 起头行（语言标注可选），闭合按 CommonMark 口径：整行只有反引号且个数 ≥ 开启围栏。
// 闭合必须比长短——若只认「正好 3 个」，内容里一行 ``` 会把 ```` 围栏提前闭合，后半段裸奔成正文。
export type UserPart = { t: "text"; text: string } | { t: "code"; text: string };

function backtickRun(line: string): number {
  const trimmed = line.trim();
  const run = /^`+/.exec(trimmed)?.[0].length ?? 0;
  return run === trimmed.length ? run : 0;
}

export function splitUserParts(text: string): UserPart[] {
  const lines = text.split("\n");
  const parts: UserPart[] = [];
  let buf: string[] = [];
  let code: string[] | null = null;
  let fenceLen = 0;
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
    fenceLen = 0;
  };
  for (const line of lines) {
    if (code) {
      if (backtickRun(line) >= fenceLen) flushCode();
      else code.push(line);
      continue;
    }
    const head = line.trimStart();
    if (head.startsWith("```")) {
      flushText();
      code = [];
      fenceLen = /^`+/.exec(head)?.[0].length ?? 3;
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

// 长发言折叠高度：4 行 × --tree-font-md(14px) × 1.7 行高 = 95.2px，与 --tree-user-clamp 同一个数。
const USER_CLAMP_PX = 96;
// 预量提前量：进入视口前这么远就先把折叠判定算好，滚动时看不到"展开态闪一下再收起"。
const PRIME_MARGIN = "1200px 0px";

// user 文本块：代码围栏用 .user-code 直出，其余段落是普通正文段落。
// 着色已上移到外层 .user-turn 色带，段内不再自带引用符，避免色带里再套一层竖线。
// 超长发言折成 4 行 + 底部渐隐，按钮展开全文。
export function UserTextBlock({ text }: { text: string }) {
  const parts = splitUserParts(text);
  const ref = useRef<HTMLDivElement>(null);
  const [tall, setTall] = useState(false);
  const [open, setOpen] = useState(false);

  // 量高必须门控：.seg 是 content-visibility:auto，挂载期逐个读 scrollHeight 会强制渲染离屏段，
  // 把长 Thread 的挂载成本从"几屏"抬成"全篇"；故先在 .scroll 外扩 1200px 内预量，量过即断开观察。
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    let ro: ResizeObserver | null = null;
    // 折叠态下 scrollHeight 仍是全文高度（overflow:hidden 不缩内容），量高不受折叠态影响。
    const check = () => setTall(el.scrollHeight > USER_CLAMP_PX + 1);
    const io = new IntersectionObserver(
      (entries) => {
        if (!entries.some((e) => e.isIntersecting)) return;
        io.disconnect();
        check();
        // 改窗 / 收侧栏 / 关右面板都会改行数，宽度变了要重判。
        ro = new ResizeObserver(check);
        ro.observe(el);
      },
      { root: el.closest(".scroll"), rootMargin: PRIME_MARGIN },
    );
    io.observe(el);
    return () => {
      io.disconnect();
      ro?.disconnect();
    };
  }, [text]);

  return (
    <div className="user-text-wrap">
      {/* 折叠是 CSS 常态（.user-text 恒带 max-height），不靠 JS 判高：判定要等 IO 异步回来，
          首帧会先按全文撑高再塌回去，发送/切 Thread 时整条流会跳一下。 */}
      <div className={`user-text${open ? " is-open" : ""}`} ref={ref}>
        {parts.map((p, i) =>
          p.t === "code" ? (
            <pre className="user-code" key={i} tabIndex={open || !tall ? 0 : -1} role="region" aria-label="代码块">
              {p.text}
            </pre>
          ) : (
            <div className="user-para" key={i}>
              {p.text}
            </div>
          ),
        )}
      </div>
      {/* 折起态按钮浮在渐隐带上（绝对定位）：按钮晚一帧出现也只是淡入，不占高度、不推版。
          展开态按钮回到流里跟在末尾（此时"收起"是用户主动点的，让位排布可接受）。 */}
      {tall && (
        <button
          type="button"
          className={`user-turn-toggle${open ? "" : " is-float"}`}
          aria-expanded={open}
          title={open ? "收起这条发言" : "展开这条发言的全文"}
          onClick={() => setOpen((o) => !o)}
        >
          {open ? "收起" : "展开全文"}
        </button>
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
        <pre className="reasoning-body" tabIndex={0} role="region" aria-label="推理过程">{s.text}</pre>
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
