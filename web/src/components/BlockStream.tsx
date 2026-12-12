import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Message, Thread } from "../types";
import { attachmentUrl, type PromptBlock } from "../api/client";
import { ToolItemView, ToolRunView } from "./toolrun";
import MessageNav, { type NavItem } from "./MessageNav";
import { groupBody, groupTitle, planSeg, type GroupSeqItem } from "./segPlan";
import { BOTTOM_GAP } from "../hooks/useScrollMemory";
import { shouldShowLive } from "../utils/visible";
import { blockSig, dedupeKey, liveKey, segKey, tailKey } from "../utils/streamKeys";
import { TreeGrove } from "./TreeCursor";
import { ThreadIcon } from "./ThreadIcon";
import TailInput from "./TailInput";
import LiveMarkdown from "./LiveMarkdown";
import { MemoMarkdown } from "./markdownParts";
import { EMPTY_LIVE_BUF, type LiveBuf } from "../hooks/liveBuf";

// 中央单文档（Notion 形）：纯 React 只读渲染 + 尾部 TipTap 输入。
// 历史是 React（react-markdown + 纯组件），流式尾块是 LiveMarkdown（同样 markdown，rAF 节流后只重渲染尾块），输入是单 TipTap 实例。
// 块规则与旧版一致：标题 h1 = title；user 原话 -> 引用块；assistant 正文 -> markdown 排版；
// reasoning -> 折叠思考块；toolcall+toolresult 按 ToolID 配对、按原顺序穿插各一张 toolrun 折叠块
//（Delta 式 `$ name ›`）；spawn 调用在调用位置内联 SubThread 卡（点卡跳 Thread）；done 在 user 消息位置内联一行。
// 流式期 LiveMarkdown 渲染累积串（半截围栏预览补齐），completed 后全量 React 重渲染接管。

// done one-line hint: extract "Sub-session {id} ({name}) completed/failed" (or the legacy
// Chinese "子会话 {id}（{name}）已完成/已失败") from the full wake text; fall back to a
// 60-char truncation when nothing matches.
function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const m = text.match(/子会话\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*已(完成|失败)/);
  if (m) return { label: `子会话 ${m[1]}（${m[2]}）已${m[3]}`, ok: m[3] === "完成", id: m[1] };
  const me = text.match(/Sub-session\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*(completed|failed)/i);
  if (me) {
    const done = me[3].toLowerCase() === "completed";
    return { label: `Sub-session ${me[1]} (${me[2]}) ${done ? "completed" : "failed"}`, ok: done, id: me[1] };
  }
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : first;
  const ok = /已失败|failed/i.test(text) ? false : /已完成|completed/i.test(text) ? true : null;
  return { label, ok, id: "" };
}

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
function formatMsgTime(at: string | undefined): string {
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

// user 文本块：代码围栏用 .user-code 直出，其余段落仍是引用块；整体包一层便于时间章对齐。
function UserTextBlock({ text }: { text: string }) {
  const parts = splitUserParts(text);
  return (
    <div className="user-text">
      {parts.map((p, i) =>
        p.t === "code" ? (
          <pre className="user-code" key={i}>
            {p.text}
          </pre>
        ) : (
          <blockquote className="user-quote" key={i}>
            {p.text}
          </blockquote>
        ),
      )}
    </div>
  );
}

// 按 user 切段：每段 = 一条 user + 其后非 user，直到下一条 user。
// userIdx 只定位消息内容；段 key/锚点 id 走 segKey(msgs, seg) 的内容签名，
// 压缩改写头部平移下标后仍互相对齐（见 utils/streamKeys）。
// 压缩块（user 单块独占的 compact 消息）不切段：它恒在流首，是历史的一部分，
// 由段内 plan 按序收成压缩卡片；切段只认真正的用户发言。
function isCompactOnly(m: Message): boolean {
  const bs = m.Blocks ?? [];
  return m.Role === "user" && bs.length > 0 && bs.every((b) => b.Kind === "compact");
}
function splitSegs(msgs: Message[]): { userIdx: number | null; start: number; end: number }[] {
  const segs: { userIdx: number | null; start: number; end: number }[] = [];
  if (msgs.length > 0) {
    const firstIsUser = msgs[0].Role === "user" && !isCompactOnly(msgs[0]);
    let segStart = 0;
    let segUser: number | null = firstIsUser ? 0 : null;
    for (let k = 1; k <= msgs.length; k++) {
      if (k === msgs.length || (msgs[k].Role === "user" && !isCompactOnly(msgs[k]))) {
        segs.push({ userIdx: segUser, start: segStart, end: k });
        if (k < msgs.length) {
          segStart = k;
          segUser = k;
        }
      }
    }
  }
  return segs;
}

// runes 截断：中文按字数，不断代理对，超长加 …。
function truncateRunes(s: string, n: number): string {
  const runes = [...s];
  return runes.length > n ? `${runes.slice(0, n).join("")}…` : s;
}

// opencode 式折叠组：连续的思考+工具（无正文隔断）收成一行 “N tools, M thoughts”，默认收起。
// 组内严格保序：按到达顺序穿插渲染，工具逐条平铺（无内层折叠），单工具组展开即看输出。

function RunGroupView({ seq }: { seq: GroupSeqItem[] }) {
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

// 压缩落档案：恒在流首的特殊块。header 常显（模式+条数+时间），
// 摘要正文默认收起、点开展示 markdown；snapshot 无摘要，只展示归档路径。
function CompactHistoryCard({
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

// 历史流：memo 冻住，已完成的消息 delta 期不再重解析。
// 父（BlockStream）每次 live 更新都会重渲染，但此处 props（thread 引用）不变即整棵跳过，
// 只有 tool_finished/completed 带来的全量刷新才会真正重跑 ReactMarkdown。
const ThreadHistory = memo(function ThreadHistory({
  thread,
  childrenById,
  onOpenThread,
}: {
  thread: Thread;
  childrenById: Map<string, Thread>;
  onOpenThread: (id: string) => void;
}) {
  const msgs = thread.messages ?? [];
  // dispatch 来源只取父 Thread（parentThreadId）；Branch 筐只装 ID，不下发指令。
  const dispatchSrc = thread.parentThreadId || "—";

  // 按 user 切段：每段 = 一条 user + 其后非 user，直到下一条 user。
  const segs = splitSegs(msgs);

  return (
    <>
      {segs.map((seg) => {
        const restStart = seg.start + (seg.userIdx !== null ? 1 : 0);
        const plan = planSeg(msgs, restStart, seg.end);
        // 段首时间章：取该段 user 消息的落盘时间（旧盘无章则整段不显，不编时间）。
        const segAt = seg.userIdx !== null ? msgs[seg.userIdx]?.At : undefined;
        const segTime = formatMsgTime(segAt);

        const sk = segKey(msgs, seg);
        // 段首块位置 key 同样怕下标平移串位：先按内容签名算表，同签名块以块内次序消歧再进 map 取用。
        const userBlocks = seg.userIdx !== null ? (msgs[seg.userIdx].Blocks ?? []) : [];
        const userBlockSeen = new Map<string, number>();
        const userBlockKeys = userBlocks.map((b) => dedupeKey(blockSig(b), userBlockSeen));
        return (
          <section className="seg" key={sk} id={seg.userIdx !== null ? `seg-${sk}` : undefined}>
            {segTime && (
              <div className="seg-time">
                <time dateTime={segAt}>{segTime}</time>
              </div>
            )}
            {/* 段首 user：dispatch/正文照常，done 内联在消息位置；压缩块走压缩卡片。 */}
            {seg.userIdx !== null &&
              (msgs[seg.userIdx].Blocks ?? []).map((b, bi) => {
                if (b.Kind === "compact") {
                  return (
                    <CompactHistoryCard
                      key={userBlockKeys[bi]}
                      mode={b.Compact?.mode ?? "auto"}
                      before={b.Compact?.before}
                      after={b.Compact?.after}
                      at={b.Compact?.at}
                      snapshotPath={b.Compact?.snapshotPath}
                      text={b.Text ?? ""}
                    />
                  );
                }
                if (b.Kind === "dispatch") {
                  if (!b.Text.trim()) return null;
                  return (
                    <div className="card dispatch-card" key={userBlockKeys[bi]}>
                      <div className="card-title">来自父 Thread 指令（{dispatchSrc}）</div>
                      <div className="subthread-text">{b.Text.trim()}</div>
                    </div>
                  );
                }
                if ((b.Kind as string) === "done") {
                  const parsed = parseDoneLabel(b.Text ?? "");
                  const targetId = (b.Name || parsed.id || "").trim();
                  if (!parsed.label.trim() && !targetId) return null;
                  const ok = parsed.ok === true ? true : parsed.ok === false ? false : null;
                  return (
                    <button
                      className="card done-line"
                      key={userBlockKeys[bi]}
                      title={parsed.label}
                      onClick={() => {
                        if (targetId) onOpenThread(targetId);
                      }}
                    >
                      <span
                        className={`dot ${ok === true ? "status-succeeded" : ok === false ? "status-failed" : "status-pending"}`}
                      />
                      <span className="done-text">{parsed.label}</span>
                      {ok === false ? (
                        <span className="done-state failed">已失败</span>
                      ) : ok === true ? (
                        <span className="done-state ok">已完成</span>
                      ) : (
                        <span className="done-state unknown">状态未知</span>
                      )}
                      <span className="subthread-chev">›</span>
                    </button>
                  );
                }
                if (b.Kind !== "text" || !b.Text.trim()) {
                  // 图片附件引用：Name=attID（老盘）/ ImageID（新键归一），src 回读附件二进制。
                  if (b.Kind === "image") {
                    const attId = (b.ImageID || b.Name || "").trim();
                    if (!attId) return null;
                    const src = (b.ImageURL || "").trim() || attachmentUrl(thread.id, attId);
                    const alt = (b.Text || attId).trim() || attId;
                    return (
                      <div className="user-images" key={userBlockKeys[bi]}>
                        <img className="user-thumb" src={src} alt={alt} loading="lazy" />
                      </div>
                    );
                  }
                  return null;
                }
                return (
                  <div key={userBlockKeys[bi]}>
                    <UserTextBlock text={b.Text} />
                  </div>
                );
              })}

            {/* 段内正文：渲染计划由 planSeg 按正文隔断分组（正文/分组/spawn/孤儿/压缩），spawn 卡保持调用处内联。 */}
            {plan.map((item) => {
              if (item.t === "compact") {
                return (
                  <CompactHistoryCard
                    key={item.key}
                    mode={item.mode}
                    before={item.before}
                    after={item.after}
                    at={item.at}
                    snapshotPath={item.snapshotPath}
                    text={item.text}
                  />
                );
              }
              if (item.t === "text") {
                return (
                  <div className="md-body" key={item.key}>
                    <MemoMarkdown source={item.text} />
                  </div>
                );
              }
              if (item.t === "group") {
                const gkey = `g-${item.key.replace(/[^a-zA-Z0-9_-]/g, "")}`;
                if (item.seq.length === 1 && item.seq[0].t === "thought") {
                  // 单条思考免套娃，保持原单卡。
                  const t = item.seq[0] as { t: "thought"; text: string; key: string };
                  return (
                    <div key={gkey}>
                      <details className="reasoning-block">
                        <summary className="reasoning-head">思考</summary>
                        <pre className="reasoning-body">{t.text}</pre>
                      </details>
                    </div>
                  );
                }
                return <RunGroupView key={gkey} seq={[...item.seq]} />;
              }
              if (item.t === "spawn") {
                if (item.subthreadId) {
                  const child = childrenById.get(item.subthreadId);
                  return (
                    <button
                      className="card subthread"
                      key={item.key}
                      onClick={() => onOpenThread(item.subthreadId)}
                      title={item.subthreadId}
                    >
                      <span
                        className={`dot status-${child?.status ?? "pending"}`}
                        role="img"
                        aria-label={child?.status ?? "pending"}
                      >
                        <ThreadIcon status={child?.status ?? "pending"} />
                      </span>
                      <span className="subthread-text">
                        SubThread created: <b>{child?.title ?? item.title ?? ""}</b>
                        {child?.kind && <span className="subthread-kind"> ({child.kind})</span>}
                      </span>
                      {child?.status === "failed" || child?.status === "cancelled" ? (
                        <span className="done-state failed">已失败</span>
                      ) : child?.status === "succeeded" ? (
                        <span className="done-state ok">已完成</span>
                      ) : null}
                      <span className="subthread-chev">›</span>
                    </button>
                  );
                }
                // spawn 结果无法解析时回退为普通单调用卡，保持不丢信息。
                return (
                  <ToolRunView
                    key={item.key}
                    summary={`$ ${item.name}`}
                    items={[{ name: item.name, args: item.args, output: item.resultText ?? "(no result)", isErr: item.resultIsErr }]}
                  />
                );
              }
              return (
                <div key={item.key}>
                  {item.texts.map((txt, bi) => (
                    <pre className="orphan-code" key={bi}>
                      {txt || "(empty)"}
                    </pre>
                  ))}
                </div>
              );
            })}
          </section>
        );
      })}
    </>
  );
},
// delta 期历史零重解析：只认 messages 引用 / 父 ID / 状态 / 子卡 Map / 回调，
// 其余字段变了也跳过（ThreadHistory 只吃这几样）。
// 实时摘要已改为 LiveMarkdown 直出，不再拼进 messages，故 thread 引用只在全量刷新时变。
(a, b) =>
  a.thread.messages === b.thread.messages &&
  a.thread.id === b.thread.id &&
  a.thread.parentThreadId === b.thread.parentThreadId &&
  a.thread.status === b.thread.status &&
  a.childrenById === b.childrenById &&
  a.onOpenThread === b.onOpenThread,
);

// 历史去重（终态幽灵最后一道防线，不动 visible.ts 口径）：
// 全量回来后历史已含落盘正文，若 live 各可见字段都被末尾 assistant 收录即视为重复，
// 调用方此时不挂 LiveMarkdown，防“历史一条 + Live 又一条”双影与树林/格言残留。
// - compact 是压缩进度独立块、从不落盘：有可见内容即非重复，直接返回 false。
// - 只看最后一条有块的 assistant 消息：流中 history 滞后时 live 更长，不会被误判重复。
// - 空 live（全空白）返回 false，交由 shouldShowLive 决定挂不挂，此处不抢口径。
// 历史侧四字段聚合按 messages 数组引用缓存（WeakMap）：running 期每帧重渲染不必重跑 filter+join，
// 键只认 messages 数组本身、不认 thread 对象（thread 每次状态/全量更新都会换新引用，认它缓存必碎）。
// 缓存正确性依赖全仓 messages 不可变约定（append 展开新数组、全量替换），与 ThreadHistory memo 的
// messages 引用比较同假设；若将来有人原地 mutate messages 数组，此缓存与 ThreadHistory memo 会一起
// 失效——那是既有约定的固有风险，不是本缓存新增。live 侧不入缓存，逐字现算、逐项 includes，口径不变。
type HistAggregates = {
  none: boolean;
  text: string;
  thinking: string;
  summary: string;
  tool: string;
};
const histAggCache = new WeakMap<Message[], HistAggregates>();

function historyAggregates(msgs: Message[]): HistAggregates {
  const hit = histAggCache.get(msgs);
  if (hit) return hit;
  const norm = (s: string): string => s.trim();
  let last: Message | null = null;
  for (let i = msgs.length - 1; i >= 0; i--) {
    const m = msgs[i];
    if (m.Role === "assistant" && (m.Blocks ?? []).length > 0) {
      last = m;
      break;
    }
  }
  let agg: HistAggregates;
  if (!last) {
    agg = { none: true, text: "", thinking: "", summary: "", tool: "" };
  } else {
    const blocks = last.Blocks ?? [];
    agg = {
      none: false,
      text: norm(blocks.filter((b) => b.Kind === "text").map((b) => b.Text ?? "").join("\n\n")),
      thinking: norm(blocks.filter((b) => b.Kind === "reasoning").map((b) => b.Text ?? "").join("\n")),
      summary: norm(
        blocks.filter((b) => b.Kind === "reasoning_summary").map((b) => b.Text ?? "").join("\n"),
      ),
      tool: norm(
        blocks
          .filter((b) => b.Kind === "toolcall")
          .map((b) => [b.Name ?? "", b.Args ?? ""].filter(Boolean).join(" "))
          .join("\n"),
      ),
    };
  }
  histAggCache.set(msgs, agg);
  return agg;
}

export function isLiveDuplicateOfHistory(thread: Thread | undefined, live: LiveBuf): boolean {
  if (!thread) return false;
  const norm = (s: string): string => s.trim();
  const lvText = norm(live.text ?? "");
  const lvThinking = norm(live.thinking ?? "");
  const lvSummary = norm(live.summary ?? "");
  const lvTool = norm(live.tool ?? "");
  if (norm(live.compact ?? "") !== "") return false;
  if (!lvText && !lvThinking && !lvSummary && !lvTool) return false;
  const agg = historyAggregates(thread.messages ?? []);
  if (agg.none) return false;
  const histText = agg.text;
  const histThinking = agg.thinking;
  const histSummary = agg.summary;
  const histTool = agg.tool;
  const pairs: Array<[string, string]> = [
    [lvText, histText],
    [lvThinking, histThinking],
    [lvSummary, histSummary],
    [lvTool, histTool],
  ];
  for (const [lv, hi] of pairs) {
    if (!lv) continue;
    if (!hi) return false;
    if (!hi.includes(lv)) return false;
  }
  return true;
}

export default function BlockStream({
  thread,
  childSubThreads,
  switching = false,
  onOpenThread,
  onSend,
  sending,
  live = EMPTY_LIVE_BUF,
  autoFocusThread = false,
  onAutoFocused,
}: {
  thread: Thread | undefined;
  childSubThreads: Thread[];
  /** 切入本会话的补拉在途（App handleSelectThread）：底部放加载动画，拉到即收。 */
  switching?: boolean;
  onOpenThread: (id: string) => void;
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
  sending: boolean;
  live?: LiveBuf;
  /** 移动端侧栏新建后聚焦输入：true 时 TailInput 挂载即 focus，聚焦完回调消费。 */
  autoFocusThread?: boolean;
  onAutoFocused?: () => void;
}) {
  // 子会话 Map 按签名 memo：childSubThreads 数组每次 filter 都是新引用，按签名冻住，
  // 否则 ThreadHistory 的 memo 会被新 Map 击穿，delta 期历史照样全量重解析。
  // 签名每渲染算一遍（子会话数小，成本低于 JSON.stringify 旧写法），Map 只依赖签名。
  const childSig = childSubThreads.map((c) => `${c.id}:${c.status}:${c.title}`).join("|");
  const childrenById = useMemo(
    () => new Map(childSubThreads.map((c) => [c.id, c] as const)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [childSig],
  );

  const wrapRef = useRef<HTMLDivElement | null>(null);
  const prevCountRef = useRef(0);

  // 右侧目录：每 user 段一条，label 取该段 user 首个 text 块首行 trim 截 20 字，空回退“图片消息”。
  const navItems = useMemo<NavItem[]>(() => {
    const msgs = thread?.messages ?? [];
    const out: NavItem[] = [];
    for (const s of splitSegs(msgs)) {
      if (s.userIdx === null) continue;
      const blocks = msgs[s.userIdx]?.Blocks ?? [];
      const firstText = blocks.find((b) => b.Kind === "text" && b.Text.trim());
      const full = (firstText?.Text ?? "").split("\n")[0]?.trim() ?? "";
      out.push({
        id: `seg-${segKey(msgs, s)}`,
        label: full ? truncateRunes(full, 20) : "图片消息",
        title: full || "图片消息",
      });
    }
    return out;
    // 只依赖 messages 引用：标题/状态/用量变化不再重建目录，
    // 且切 thread 时 messages 本就换引用，不必再列 thread.id（exhaustive-deps）。
  }, [thread?.messages]);

  // activeId 带 thread 快照：切 Thread 渲染期派生回首段，不用 effect 同步清零
  //（set-state-in-effect）；滚动回调写的 active 是当前 thread 的。首屏位置仍交
  // useScrollMemory 恢复，这里不抢滚。
  const [activeSnap, setActiveSnap] = useState<{ tid: string; id: string | null }>({ tid: "", id: null });
  const activeId = activeSnap.tid === (thread?.id ?? "") ? activeSnap.id : (navItems[0]?.id ?? null);

  // 切 Thread 时把计数基线对齐到新目录（ref 写在 effect 里，不触发渲染）。
  useEffect(() => {
    prevCountRef.current = navItems.length;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [thread?.id]);

  // 新 user 段进来（items 变长）且用户贴底时自动跟到新段，否则不抢滚。
  useEffect(() => {
    if (navItems.length > prevCountRef.current) {
      const scroller = wrapRef.current?.closest(".scroll");
      const gap = scroller ? scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight : 0;
      if (gap <= BOTTOM_GAP) {
        const last = navItems[navItems.length - 1];
        document.getElementById(last.id)?.scrollIntoView({ block: "start" });
      }
    }
    prevCountRef.current = navItems.length;
  }, [navItems]);

  // active 跟随滚动：观察各 seg 在 .scroll 顶部带的可见性，取最接近顶部者。
  useEffect(() => {
    if (navItems.length === 0) return;
    const scroller = wrapRef.current?.closest(".scroll") ?? null;
    const visible = new Map<string, number>();
    const apply = () => {
      let best: string | null = null;
      let bestTop = Infinity;
      for (const [id, top] of visible) {
        if (top < bestTop) {
          bestTop = top;
          best = id;
        }
      }
      if (best !== null) setActiveSnap({ tid: thread?.id ?? "", id: best });
    };
    const ob = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const id = (e.target as HTMLElement).id;
          if (e.isIntersecting) visible.set(id, e.boundingClientRect.top);
          else visible.delete(id);
        }
        apply();
      },
      { root: scroller, rootMargin: "0px 0px -70% 0px", threshold: 0 },
    );
    for (const it of navItems) {
      const el = document.getElementById(it.id);
      if (el) ob.observe(el);
    }
    return () => ob.disconnect();
  }, [thread?.id, navItems]);

  const handleJump = useCallback(
    (id: string) => {
      setActiveSnap({ tid: thread?.id ?? "", id });
      document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
    },
    [thread?.id],
  );

  if (!thread) return <div className="stream-empty">左侧选择一个 Thread 查看块流</div>;

  // 流式尾块挂载门控收敛到 utils/visible.shouldShowLive（唯一口径）：
  // running 恒挂；非 running 只有可见增量才挂（状态滞后兜底），纯空白不挂，
  // 防闲置会话靠 "\n" 残留常驻幽灵小树林。
  // 终态幽灵第二道门：门控通过后若 live 已被历史末尾 assistant 收录（全量先回、live 晚清的竞态窗），
  // 同样不挂 LiveMarkdown，防双影 + 树林/格言残留。
  const gatedLive = shouldShowLive(thread?.status, live);
  const showLive = gatedLive && !isLiveDuplicateOfHistory(thread, live);

  // 切会话补拉指示：底部小树林（与流式期同款动画）。目标会话 running 且流式尾块在场时
  // 底部已有树林，不再叠第二份；非 running / 无尾块时才补这一份，拉到全量即收。
  const showSwitching = switching && !showLive;

  return (
    <div className="stream-with-nav" ref={wrapRef}>
      <div className="stream doc">
        <h1 className="stream-title">{thread.title || thread.id}</h1>
        <ThreadHistory thread={thread} childrenById={childrenById} onOpenThread={onOpenThread} />
        {showLive && (
          <LiveMarkdown key={liveKey(thread.id)} live={live} />
        )}
        {showSwitching && (
          <div className="switch-loading" role="status" aria-label="加载中">
            <TreeGrove />
            <span className="switch-loading-text">加载中…</span>
          </div>
        )}
        {/* Branch 筐无 loop 不显示输入；此处 thread 恒为非筐（Thread/SubThread），故恒显示。 */}
        {/* 后端草稿兜底刷新/重启：key 跟 thread 走，切 Thread 重挂装内存或后端草稿。 */}
        <TailInput key={tailKey(thread.id)} threadId={thread.id} sending={sending} onSend={onSend} initialDraft={thread.draft} autoFocus={autoFocusThread} onAutoFocused={onAutoFocused} />
      </div>
      <MessageNav items={navItems} activeId={activeId} onJump={handleJump} />
    </div>
  );
}
