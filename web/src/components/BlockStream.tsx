import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import type { Message, Thread } from "../types";
import { attachmentUrl, type PromptBlock } from "../api/client";
import { ToolRunView, type ToolItem } from "./toolrun";
import MessageNav, { type NavItem } from "./MessageNav";
import { BOTTOM_GAP } from "../hooks/useScrollMemory";
import TailInput from "./TailInput";
import LiveMarkdown from "./LiveMarkdown";

// 中央单文档（Notion 形）：纯 React 只读渲染 + 尾部 TipTap 输入。
// 历史是 React（react-markdown + 纯组件），流式尾块是 LiveMarkdown（同样 markdown，rAF 节流后只重渲染尾块），输入是单 TipTap 实例。
// 块规则与旧版一致：标题 h1 = title；user 原话 -> 引用块；assistant 正文 -> markdown 排版；
// reasoning -> 折叠思考块；toolcall+toolresult 按 ToolID 配对、按原顺序穿插各一张 toolrun 折叠块
//（Delta 式 `$ name ›`）；spawn 调用在调用位置内联 SubThread 卡（点卡跳 Thread）；done 在 user 消息位置内联一行。
// 流式期 LiveMarkdown 渲染累积串（半截围栏预览补齐），completed 后全量 React 重渲染接管。

// done 一行提示：从 wake 全文抽“子会话 {id}（{name}）已完成/已失败”，抽不到回退截断 60 字。
// 后端 wake 主语为“子会话”（T6 名词英文场景下展示 label 统一用子会话；此处不做历史兼容）。
function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const m = text.match(/子会话\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*已(完成|失败)/);
  if (m) return { label: `子会话 ${m[1]}（${m[2]}）已${m[3]}`, ok: m[3] === "完成", id: m[1] };
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.join("").slice(0, 60) + "…" : first;
  const ok = /已失败/.test(text) ? false : /已完成/.test(text) ? true : null;
  return { label, ok, id: "" };
}

function splitParas(text: string): string[] {
  return text
    .split(/\n{2,}/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// spawn 配对结果 JSON：{subthreadId,title,taskId}，只认新后端键，不做历史兼容。
function parseSpawnResult(text: string): { subthreadId: string; title: string } {
  try {
    const v: unknown = JSON.parse(text);
    if (typeof v !== "object" || v === null) return { subthreadId: "", title: "" };
    const r = v as Record<string, unknown>;
    const sid = r.subthreadId ?? r.subthreadID ?? r.id ?? "";
    const title = r.title ?? "";
    return { subthreadId: typeof sid === "string" ? sid : String(sid ?? ""), title: typeof title === "string" ? String(title ?? "") : String(title ?? "") };
  } catch {
    return { subthreadId: "", title: "" };
  }
}

// 按 user 切段：每段 = 一条 user + 其后非 user，直到下一条 user。
// userIdx 为 msgs 下标，稳定，可做右侧目录锚点 id（seg-{userIdx}）。
function splitSegs(msgs: Message[]): { userIdx: number | null; start: number; end: number }[] {
  const segs: { userIdx: number | null; start: number; end: number }[] = [];
  if (msgs.length > 0) {
    let segStart = 0;
    let segUser: number | null = msgs[0].Role === "user" ? 0 : null;
    for (let k = 1; k <= msgs.length; k++) {
      if (k === msgs.length || msgs[k].Role === "user") {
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
// 组内严格保序：按到达顺序穿插渲染，相邻工具仍合并为一张 ToolRunView。
type GroupSeqItem =
  | { t: "thought"; text: string; key: string }
  | { t: "tool"; item: ToolItem; key: string };

function RunGroupView({ seq }: { seq: GroupSeqItem[] }) {
  const [open, setOpen] = useState(false);
  const thoughts = seq.filter((s) => s.t === "thought").length;
  const tools = seq.filter((s) => s.t === "tool").length;
  const parts: string[] = [];
  if (tools > 0) parts.push(`${tools} tool${tools > 1 ? "s" : ""}`);
  if (thoughts > 0) parts.push(`${thoughts} thought${thoughts > 1 ? "s" : ""}`);
  const summary = parts.join(", ") || "run";
  // 组内按原顺序渲染：思考即原单卡，相邻工具合并一张卡。
  const body: ReactNode[] = [];
  let batch: ToolItem[] = [];
  let batchKey = "";
  const flushBatch = () => {
    if (batch.length === 0) return;
    const s = batch.length === 1 ? `$ ${batch[0].name}` : `$ ${batch.map((i) => i.name).join(" · ")}`;
    body.push(<ToolRunView key={`b-${batchKey}`} summary={s} items={[...batch]} />);
    batch = [];
    batchKey = "";
  };
  for (const s of seq) {
    if (s.t === "thought") {
      flushBatch();
      body.push(
        <details className="reasoning-block" key={s.key}>
          <summary className="reasoning-head">思考</summary>
          <pre className="reasoning-body">{s.text}</pre>
        </details>,
      );
    } else {
      if (batch.length === 0) batchKey = s.key;
      batch.push(s.item);
    }
  }
  flushBatch();
  return (
    <div className="toolrun">
      <button className="toolrun-head" onClick={() => setOpen((o) => !o)} title={open ? "折叠" : "展开"}>
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <span className="toolrun-summary">{summary}</span>
      </button>
      {open && <div className="toolrun-body">{body}</div>}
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
      {segs.map((seg, si) => {
        // 先扫段内结果：按 ToolID 配对供 toolrun 回填与 spawn 卡回填（只读展示层分组，不动数据）。
        const restStart = seg.start + (seg.userIdx !== null ? 1 : 0);
        const results = new Map<string, { text: string; isErr: boolean }>();
        const callIds = new Set<string>();
        for (let k = restStart; k < seg.end; k++) {
          const m = msgs[k];
          if (m.Role === "assistant") {
            for (const b of m.Blocks ?? []) {
              if (b.Kind === "toolcall") callIds.add(b.ToolID);
            }
          } else if (m.Role === "tool") {
            for (const b of m.Blocks ?? []) {
              if (b.Kind === "toolresult" && !results.has(b.ToolID)) {
                results.set(b.ToolID, { text: b.Text, isErr: b.IsErr });
              }
            }
          }
        }

        return (
          <section className="seg" key={si} id={seg.userIdx !== null ? `seg-${seg.userIdx}` : undefined}>
            {/* 段首 user：dispatch/正文照常，done 内联在消息位置。 */}
            {seg.userIdx !== null &&
              (msgs[seg.userIdx].Blocks ?? []).map((b, bi) => {
                if (b.Kind === "dispatch") {
                  if (!b.Text.trim()) return null;
                  return (
                    <div className="card dispatch-card" key={bi}>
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
                      key={bi}
                      title={parsed.label}
                      onClick={() => {
                        if (targetId) onOpenThread(targetId);
                      }}
                    >
                      <span
                        className={`dot ${ok === true ? "status-succeeded" : ok === false ? "status-failed" : "status-pending"}`}
                      />
                      <span className="done-text">{parsed.label}</span>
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
                      <div className="user-images" key={bi}>
                        <img className="user-thumb" src={src} alt={alt} loading="lazy" />
                      </div>
                    );
                  }
                  return null;
                }
                return (
                  <div key={bi}>
                    {splitParas(b.Text).map((p, pi) => (
                      <blockquote className="user-quote" key={pi}>
                        {p}
                      </blockquote>
                    ))}
                  </div>
                );
              })}

            {/* 段内正文：assistant 正文 markdown；连续工具调用合并为一张 toolrun 卡（仿 opencode 折叠），spawn 卡保持调用处内联，tool 结果跳过（已在调用点并入）。 */}
            {(() => {
              const nodes: ReactNode[] = [];
              let pendingSeq: GroupSeqItem[] = [];
              // 连续思考+工具收成一个 opencode 式折叠组，遇到正文/spawn/孤儿/段尾才 flush。
              // pendingSeq 按到达顺序攒，flush 与展开均保序，相邻工具才合并。
              const flushGroup = () => {
                if (pendingSeq.length === 0) return;
                const thoughtCount = pendingSeq.filter((s) => s.t === "thought").length;
                const toolItems = pendingSeq.filter((s) => s.t === "tool").map((s) => (s as { t: "tool"; item: ToolItem }).item);
                const gkey = `g-${nodes.length}-${pendingSeq[0].key.replace(/[^a-zA-Z0-9_-]/g, "")}`;
                if (thoughtCount === 0) {
                  const summary =
                    toolItems.length === 1 ? `$ ${toolItems[0].name}` : `$ ${toolItems.map((i) => i.name).join(" · ")}`;
                  nodes.push(<ToolRunView key={gkey} summary={summary} items={toolItems} />);
                } else if (pendingSeq.length === 1 && pendingSeq[0].t === "thought") {
                  // 单条思考免套娃，保持原单卡。
                  const t = pendingSeq[0] as { t: "thought"; text: string; key: string };
                  nodes.push(
                    <div key={gkey}>
                      <details className="reasoning-block">
                        <summary className="reasoning-head">思考</summary>
                        <pre className="reasoning-body">{t.text}</pre>
                      </details>
                    </div>,
                  );
                } else {
                  nodes.push(<RunGroupView key={gkey} seq={[...pendingSeq]} />);
                }
                pendingSeq = [];
              };
              for (let k = restStart; k < seg.end; k++) {
                const m = msgs[k];
                if (m.Role === "assistant") {
                  for (let bi = 0; bi < (m.Blocks ?? []).length; bi++) {
                    const b = m.Blocks[bi];
                    if ((b.Kind as string) === "reasoning_encrypted") continue;
                    if (b.Kind === "reasoning" || b.Kind === "reasoning_summary") {
                      if (!b.Text.trim()) continue;
                      pendingSeq.push({ t: "thought", text: b.Text, key: `${k}-${bi}` });
                      continue;
                    }
                    if (b.Kind === "text") {
                      if (!b.Text.trim()) continue;
                      flushGroup();
                      nodes.push(
                        <div className="md-body" key={`t-${k}-${bi}`}>
                          <ReactMarkdown remarkPlugins={[remarkGfm]}>{b.Text}</ReactMarkdown>
                        </div>,
                      );
                      continue;
                    }
                    if (b.Kind === "toolcall") {
                      if ((b.Name || "").trim() === "spawn") {
                        const r = results.get(b.ToolID);
                        const info = parseSpawnResult(r?.text ?? "");
                        flushGroup();
                        if (info.subthreadId) {
                          const child = childrenById.get(info.subthreadId);
                          nodes.push(
                            <button
                              className="card subthread"
                              key={`sp-${k}-${bi}`}
                              onClick={() => onOpenThread(info.subthreadId)}
                              title={info.subthreadId}
                            >
                              <span className={`dot status-${child?.status ?? "pending"}`} />
                              <span className="subthread-text">
                                SubThread created: <b>{child?.title ?? info.title ?? ""}</b>
                                {child?.kind && <span className="subthread-kind"> ({child.kind})</span>}
                              </span>
                              <span className="subthread-chev">›</span>
                            </button>,
                          );
                        } else {
                          // spawn 结果无法解析时回退为普通单调用卡，保持不丢信息。
                          const name = (b.Name || "tool").trim();
                          nodes.push(
                            <ToolRunView
                              key={`spfb-${k}-${bi}`}
                              summary={`$ ${name}`}
                              items={[{ name, args: b.Args, output: r ? r.text : "(no result)", isErr: r ? r.isErr : false }]}
                            />,
                          );
                        }
                        continue;
                      }
                      // 非 spawn：按到达顺序攒，遇到正文/spawn/段尾再整组合并为折叠组。
                      {
                        const name = (b.Name || "tool").trim();
                        const r = results.get(b.ToolID);
                        pendingSeq.push({
                          t: "tool",
                          key: `${k}-${bi}`,
                          item: { name, args: b.Args, output: r ? r.text : "(no result)", isErr: r ? r.isErr : false },
                        });
                      }
                      continue;
                    }
                  }
                } else if (m.Role === "tool") {
                  // 已配对结果已在调用点并入 toolrun，不再展开；孤儿回退代码块（先 flush 待合并组保序）。
                  const orphans = (m.Blocks ?? []).filter((b) => b.Kind === "toolresult" && !callIds.has(b.ToolID));
                  if (orphans.length === 0) continue;
                  flushGroup();
                  nodes.push(
                    <div key={`o-${k}`}>
                      {orphans.map((b, bi) => (
                        <pre className="orphan-code" key={bi}>
                          {b.Text || "(empty)"}
                        </pre>
                      ))}
                    </div>,
                  );
                }
              }
              flushGroup();
              return <>{nodes}</>;
            })()}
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

export default function BlockStream({
  thread,
  childSubThreads,
  onOpenThread,
  onSend,
  sending,
  liveText = "",
  liveThinking = "",
  liveSummary = "",
  liveTool = "",
}: {
  thread: Thread | undefined;
  childSubThreads: Thread[];
  onOpenThread: (id: string) => void;
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
  sending: boolean;
  liveText?: string;
  liveThinking?: string;
  liveSummary?: string;
  liveTool?: string;
}) {
  // 子会话 Map 按签名 memo：childSubThreads 数组每次 filter 都是新引用，按签名冻住，
  // 否则 ThreadHistory 的 memo 会被新 Map 击穿，delta 期历史照样全量重解析。
  const childSig = useMemo(
    () => childSubThreads.map((c) => `${c.id}:${c.status}:${c.title}`).join("|"),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [childSubThreads.length, JSON.stringify(childSubThreads.map((c) => [c.id, c.status, c.title]))],
  );
  const childrenById = useMemo(() => {
    void childSig;
    return new Map(childSubThreads.map((c) => [c.id, c] as const));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [childSig]);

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
        id: `seg-${s.userIdx}`,
        label: full ? truncateRunes(full, 20) : "图片消息",
        title: full || "图片消息",
      });
    }
    return out;
    // 依赖收到 messages 引用：标题/状态/用量变化不再重建目录（导航项只由 user 段决定）。
  }, [thread?.id, thread?.messages]);

  const [activeId, setActiveId] = useState<string | null>(null);

  // 切 Thread 重置目录状态（首屏位置交由 useScrollMemory 恢复，这里不抢滚）。
  useEffect(() => {
    prevCountRef.current = navItems.length;
    setActiveId(navItems[0]?.id ?? null);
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
      if (best !== null) setActiveId(best);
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

  const handleJump = useCallback((id: string) => {
    setActiveId(id);
    document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
  }, []);

  if (!thread) return <div className="stream-empty">左侧选择一个 Thread 查看块流</div>;

  const running = thread.status === "running";
  const showLive = running || liveText !== "" || liveThinking !== "" || liveSummary !== "" || liveTool !== "";

  return (
    <div className="stream-with-nav" ref={wrapRef}>
      <div className="stream doc">
        <h1 className="stream-title">{thread.title || thread.id}</h1>
        <ThreadHistory thread={thread} childrenById={childrenById} onOpenThread={onOpenThread} />
        {showLive && (
          <LiveMarkdown
            key={thread.id}
            text={liveText}
            summary={liveSummary}
            thinking={liveThinking}
            tool={liveTool}
          />
        )}
        {/* Branch 筐无 loop 不显示输入；此处 thread 恒为非筐（Thread/SubThread），故恒显示。 */}
        <TailInput threadId={thread.id} sending={sending} onSend={onSend} />
      </div>
      <MessageNav items={navItems} activeId={activeId} onJump={handleJump} />
    </div>
  );
}
