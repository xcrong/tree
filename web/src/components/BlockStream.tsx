import { useEffect, useMemo, useRef } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import type { Thread, ViewSpan } from "../types";
import { ToolRunView, type ToolItem } from "./toolrun";
import TailInput from "./TailInput";

// 中央单文档（Notion 形）：纯 React 只读渲染 + 尾部 TipTap 输入。
// 不再用 BlockNote：历史是 React（react-markdown + 纯组件），输入是单 TipTap 实例。
// 块规则与旧版一致：标题 h1 = title；user 原话 -> 引用块；assistant 正文 -> markdown 排版；
// reasoning -> 折叠思考块；toolcall+toolresult 按 ToolID 配对、按原顺序穿插各一张 toolrun 折叠块
//（Delta 式 `$ name ›`）；孤儿 tool 结果回退代码块；
// spawn 调用在调用位置插内联 SubThread 卡（点卡跳 Thread）；done 在 user 消息位置内联一行。
// 流式期 live-plain 裸渲染，completed 后全量 React 重渲染（无 replaceBlocks，无 memo 越狱）。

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
    return { subthreadId: typeof sid === "string" ? sid : String(sid ?? ""), title: typeof title === "string" ? title : String(title ?? "") };
  } catch {
    return { subthreadId: "", title: "" };
  }
}

export default function BlockStream({
  thread,
  childSubThreads,
  onOpenThread,
  onSend,
  sending,
  liveText = "",
  liveThinking = "",
  liveTool = "",
}: {
  thread: Thread | undefined;
  childSubThreads: Thread[];
  onOpenThread: (id: string) => void;
  onSend: (text: string) => void;
  sending: boolean;
  liveText?: string;
  liveThinking?: string;
  liveTool?: string;
}) {
  const childrenById = useMemo(() => new Map(childSubThreads.map((c) => [c.id, c])), [childSubThreads]);

  // 流式增量跟随滚动：rAF 节流，避免每 delta 一次强制 layout 堵主线程。
  const liveRef = useRef<HTMLDivElement>(null);
  const rafRef = useRef(0);
  useEffect(() => {
    cancelAnimationFrame(rafRef.current);
    rafRef.current = requestAnimationFrame(() => {
      liveRef.current?.scrollIntoView({ block: "end" });
    });
    return () => cancelAnimationFrame(rafRef.current);
  }, [liveText, liveThinking, liveTool]);

  if (!thread) return <div className="stream-empty">左侧选择一个 Thread 查看块流</div>;

  const msgs = thread.messages ?? [];
  // dispatch 来源只取父 Thread（parentThreadId）；Branch 筐只装 ID，不下发指令。
  const dispatchSrc = thread.parentThreadId || "—";

  // 按 user 切段：每段 = 一条 user + 其后非 user，直到下一条 user。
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

  const running = thread.status === "running";
  const showLive = running || liveText !== "" || liveThinking !== "" || liveTool !== "";

  return (
    <div className="stream doc">
      <h1 className="stream-title">{thread.title || thread.id}</h1>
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
          <section className="seg" key={si}>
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
                if (b.Kind !== "text" || !b.Text.trim()) return null;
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

            {/* 段内正文：assistant 正文 markdown，toolcall 在调用处穿插一张 toolrun 卡，spawn 卡保持调用处内联，tool 结果跳过（已在调用处并入）。 */}
            {Array.from({ length: seg.end - restStart }, (_, o) => restStart + o).map((k) => {
              const m = msgs[k];
              if (m.Role === "assistant") {
                return (
                  <div key={k}>
                    {(m.Blocks ?? []).map((b, bi) => {
                      // 加密块后端已过滤、前端无此类型；兜底跳过，永不上屏。
                      if ((b.Kind as string) === "reasoning_encrypted") return null;
                      if (b.Kind === "reasoning") {
                        if (!b.Text.trim()) return null;
                        return (
                          <details className="reasoning-block" key={bi}>
                            <summary className="reasoning-head">思考过程</summary>
                            <pre className="reasoning-body">{b.Text}</pre>
                          </details>
                        );
                      }
                      if (b.Kind === "reasoning_summary") {
                        if (!b.Text.trim()) return null;
                        return (
                          <details className="reasoning-block reasoning-summary-block" key={bi}>
                            <summary className="reasoning-head reasoning-summary-head">
                              思考摘要 <span className="reasoning-summary-tag">摘要</span>
                            </summary>
                            <pre className="reasoning-body reasoning-summary-body">{b.Text}</pre>
                          </details>
                        );
                      }
                      if (b.Kind === "text") {
                        if (!b.Text.trim()) return null;
                        return (
                          <div className="md-body" key={bi}>
                            <ReactMarkdown remarkPlugins={[remarkGfm]}>{b.Text}</ReactMarkdown>
                          </div>
                        );
                      }
                      if (b.Kind === "toolcall") {
                        if ((b.Name || "").trim() === "spawn") {
                          const r = results.get(b.ToolID);
                          const info = parseSpawnResult(r?.text ?? "");
                          if (info.subthreadId) {
                            const child = childrenById.get(info.subthreadId);
                            // 经 ViewSpan.subthread 消费（R4a 类型）：展示层只取 threadId/title/status。
                            const span: Extract<ViewSpan, { view: "subthread" }> = {
                              view: "subthread",
                              threadId: info.subthreadId,
                              title: child?.title ?? info.title ?? "",
                              status: (child?.status ?? "pending") as Extract<ViewSpan, { view: "subthread" }>["status"],
                            };
                            return (
                              <button
                                className="card subthread"
                                key={bi}
                                onClick={() => onOpenThread(span.threadId)}
                                title={span.threadId}
                              >
                                <span className={`dot status-${span.status}`} />
                                <span className="subthread-text">
                                  SubThread created: <b>{span.title}</b>
                                  {child?.kind && <span className="subthread-kind"> ({child.kind})</span>}
                                </span>
                                <span className="subthread-chev">›</span>
                              </button>
                            );
                          }
                        }
                        // 非 spawn（或 spawn 结果无法解析时回退）：在调用点穿插一张单调用 toolrun 卡。
                        const name = (b.Name || "tool").trim();
                        const r = results.get(b.ToolID);
                        const item: ToolItem = {
                          name,
                          args: b.Args,
                          output: r ? r.text : "(no result)",
                          isErr: r ? r.isErr : false,
                        };
                        return <ToolRunView key={bi} summary={`$ ${name}`} items={[item]} />;
                      }
                      return null;
                    })}
                  </div>
                );
              }
              if (m.Role === "tool") {
                // 已配对结果已在调用点并入 toolrun，不再展开；孤儿回退代码块。
                const orphans = (m.Blocks ?? []).filter((b) => b.Kind === "toolresult" && !callIds.has(b.ToolID));
                if (orphans.length === 0) return null;
                return (
                  <div key={k}>
                    {orphans.map((b, bi) => (
                      <pre className="orphan-code" key={bi}>
                        {b.Text || "(empty)"}
                      </pre>
                    ))}
                  </div>
                );
              }
              return null;
            })}
          </section>
        );
      })}

      {showLive && (
        <div className="live-plain" ref={liveRef}>
          {liveThinking !== "" && <pre className="live-thinking">{liveThinking}</pre>}
          <div className="live-text">
            {liveText}
            <span className="cursor">▍</span>
          </div>
          {liveTool !== "" && <pre className="live-tool">{liveTool}</pre>}
        </div>
      )}
      {/* Branch 筐无 loop 不显示输入；此处 thread 恒为非筐（Thread/SubThread），故恒显示。 */}
      <TailInput threadId={thread.id} sending={sending} onSend={onSend} />
    </div>
  );
}
