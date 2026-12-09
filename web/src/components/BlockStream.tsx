import { memo, useEffect, useMemo, useRef } from "react";
import { BlockNoteView } from "@blocknote/mantine";
import { createReactBlockSpec, useCreateBlockNote } from "@blocknote/react";
import { BlockNoteSchema, defaultBlockSpecs } from "@blocknote/core";
import "@blocknote/mantine/style.css";
import type { Branch } from "../types";
import { ToolRunBlock, toolRunBlock, type ToolItem } from "./toolrun";

// live 每 delta 都触发 App 重渲染：历史 editor 是巨型文档，整树 diff 会堵住主线程
// 导致“字到了但画不出来”。editor 实例引用全程稳定，用 memo 直接跳过重排，
// 历史重建走 effect 内 history.replaceBlocks（命令式不受 memo 影响）。
const MemoBlockNoteView = memo(
  BlockNoteView as (props: { editor: any; editable?: boolean; theme?: string }) => JSX.Element,
);

// 中央单文档（Notion 形）：历史只读 editor + 尾部输入 editor，无缝拼成一页。
// 整页观感是一个编辑器，但只有最后一个 block 可编辑：历史实例 editable=false
//（BlockNote 没有按块锁定Historic switch，只能实例级），输入实例独立成段，
// 既改不动历史，SSE 刷新重建历史时也不会丢输入中的光标。
// 标题 h1 = Goal；user 原话 -> 引用块；assistant 正文 -> markdown 解析成排版块；
// reasoning -> 代码块；tool 合并段内只留一个 toolrun 折叠块
//（Delta 式 `Ran N commands ›`，点开展开暗色 terminal；结果原样保留不截断）。
// 孤儿 tool 消息（无 toolcall 配对）回退代码块。
// spawn 调用另在调用位置插一张内联子分支卡（点卡跳分支）；
// done 同样在 user 消息位置内联一行（点跳子分支），编辑器后不再另挂统一区域。
// tryParseMarkdownToBlocks 是异步的：effect 里拼完整档再 replaceBlocks.

// done 一行提示：从 wake 全文抽“子任务 {id}（{name}）已完成/已失败”，抽不到回退截断 60 字。
function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const m = text.match(/子任务\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*已(完成|失败)/);
  if (m) return { label: `子任务 ${m[1]}（${m[2]}）已${m[3]}`, ok: m[3] === "完成", id: m[1] };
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

function plainText(block: { content?: unknown }): string {
  const c = (block as { content?: unknown }).content;
  if (!Array.isArray(c)) return "";
  return c
    .map((n) => {
      if (typeof n === "string") return n;
      if (n === null || typeof n !== "object") return "";
      const item = n as { type?: string; text?: string; content?: { text?: string }[] };
      if (item.type === "text") return item.text ?? "";
      if (item.type === "link") return (item.content ?? []).map((x) => x.text ?? "").join("");
      return "";
    })
    .join("");
}

// spawn 配对结果 JSON：{branchID,depth,goal,taskId}，大小写兼容取 branchID/goal。
function parseSpawnResult(text: string): { branchID: string; goal: string } {
  try {
    const v: unknown = JSON.parse(text);
    if (typeof v !== "object" || v === null) return { branchID: "", goal: "" };
    const r = v as Record<string, unknown>;
    const branchID = r.branchID ?? r.branchId ?? r.id ?? "";
    const goal = r.goal ?? "";
    return { branchID: typeof branchID === "string" ? branchID : String(branchID ?? ""), goal: typeof goal === "string" ? goal : String(goal ?? "") };
  } catch {
    return { branchID: "", goal: "" };
  }
}

function subagentBlock(props: { branchId: string; goal: string; kind: string; status: string }) {
  return { type: "subagent", props } as const;
}

function doneInlineBlock(props: { targetId: string; label: string; ok: string }) {
  return { type: "doneline", props } as const;
}

export default function BlockStream({
  branch,
  childrenBranches,
  onOpenBranch,
  onSend,
  sending,
  liveText = "",
  liveThinking = "",
  liveTool = "",
}: {
  branch: Branch | undefined;
  childrenBranches: Branch[];
  onOpenBranch: (id: string) => void;
  onSend: (text: string) => void;
  sending: boolean;
  liveText?: string;
  liveThinking?: string;
  liveTool?: string;
}) {
  // 内联卡 spec 在此闭包 onOpenBranch：整卡可点跳分支。
  const schema = useMemo(() => {
    const subagentSpec = createReactBlockSpec(
      {
        type: "subagent",
        propSchema: {
          branchId: { default: "" },
          goal: { default: "" },
          kind: { default: "" },
          status: { default: "" },
        },
        content: "none",
      },
      {
        render: ({ block, contentRef }) => (
          <div ref={contentRef}>
            <button
              className="card subagent"
              onClick={() => onOpenBranch(block.props.branchId)}
              title={block.props.branchId}
            >
              <span className={`dot status-${block.props.status || "pending"}`} />
              <span className="subagent-text">
                Subagent created: <b>{block.props.goal || block.props.branchId}</b>
                {block.props.kind && <span className="subagent-kind"> ({block.props.kind})</span>}
              </span>
              <span className="subagent-chev">›</span>
            </button>
          </div>
        ),
      },
    );
    const donelineSpec = createReactBlockSpec(
      {
        type: "doneline",
        propSchema: {
          targetId: { default: "" },
          label: { default: "" },
          ok: { default: "" },
        },
        content: "none",
      },
      {
        render: ({ block, contentRef }) => {
          const ok = block.props.ok === "true" ? true : block.props.ok === "false" ? false : null;
          return (
            <div ref={contentRef}>
              <button
                className="card done-line"
                title={block.props.label}
                onClick={() => {
                  if (block.props.targetId) onOpenBranch(block.props.targetId);
                }}
              >
                <span
                  className={`dot ${ok === true ? "status-succeeded" : ok === false ? "status-failed" : "status-pending"}`}
                />
                <span className="done-text">{block.props.label}</span>
                <span className="subagent-chev">›</span>
              </button>
            </div>
          );
        },
      },
    );
    return BlockNoteSchema.create({
      blockSpecs: { ...defaultBlockSpecs, toolrun: ToolRunBlock, subagent: subagentSpec, doneline: donelineSpec },
    });
  }, [onOpenBranch]);

  const history = useCreateBlockNote({ schema });
  const input = useCreateBlockNote({
    initialContent: [{ type: "paragraph", content: "" }],
  });
  const builtRef = useRef<string>("");
  const sendingRef = useRef(sending);
  sendingRef.current = sending;

  // children 签名进重建 key：圆点/goal 变了才重拼，否则复用。
  const childrenSig = useMemo(
    () => childrenBranches.map((c) => `${c.id}:${c.status}:${c.goal}`).join("|"),
    [childrenBranches],
  );
  const childrenById = useMemo(() => new Map(childrenBranches.map((c) => [c.id, c])), [childrenBranches]);

  // 历史重建：只读实例无光标问题；内容没变跳过。
  // 块位置规则：以 user 消息切段，段内工具全并进一个 toolrun 落在段内第一次工具活动处。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      if (!branch) return;
      const msgs = branch.messages ?? [];
      const key = branch.id + JSON.stringify(msgs) + "|" + childrenSig;
      if (key === builtRef.current) return;
      const dispatchSrc = branch.parentId || "—";
      const out: Parameters<typeof history.replaceBlocks>[1] = [
        { type: "heading", props: { level: 1 as const }, content: branch.goal || branch.id },
      ];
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
      for (const seg of segs) {
        const segOut: Parameters<typeof history.replaceBlocks>[1] = [];
        // 段首 user：dispatch/正文照常，done 内联在消息位置。
        if (seg.userIdx !== null) {
          const um = msgs[seg.userIdx];
          for (const b of um.Blocks ?? []) {
            if (b.Kind === "dispatch") {
              if (!b.Text.trim()) continue;
              segOut.push({
                type: "paragraph",
                content: `📌 来自父会话指令（${dispatchSrc}）：${b.Text.trim()}`,
              });
              continue;
            }
            if ((b.Kind as string) === "done") {
              const parsed = parseDoneLabel(b.Text ?? "");
              const targetId = (b.Name || parsed.id || "").trim();
              if (!parsed.label.trim() && !targetId) continue;
              segOut.push(
                doneInlineBlock({
                  targetId,
                  label: parsed.label,
                  ok: parsed.ok === true ? "true" : parsed.ok === false ? "false" : "",
                }),
              );
              continue;
            }
            if (b.Kind !== "text" || !b.Text.trim()) continue;
            for (const p of splitParas(b.Text)) segOut.push({ type: "quote", content: p });
          }
        }
        // 先扫段内调用与结果：配对供 toolrun 合并与 spawn 卡回填。
        const restStart = seg.start + (seg.userIdx !== null ? 1 : 0);
        const calls: { id: string; name: string; args: string }[] = [];
        const results = new Map<string, { text: string; isErr: boolean }>();
        for (let k = restStart; k < seg.end; k++) {
          const m = msgs[k];
          if (m.Role === "assistant") {
            for (const b of m.Blocks ?? []) {
              if (b.Kind === "toolcall") calls.push({ id: b.ToolID, name: (b.Name || "tool").trim(), args: b.Args });
            }
          } else if (m.Role === "tool") {
            for (const b of m.Blocks ?? []) {
              if (b.Kind === "toolresult" && !results.has(b.ToolID)) {
                results.set(b.ToolID, { text: b.Text, isErr: b.IsErr });
              }
            }
          }
        }
        const callIds = new Set(calls.map((c) => c.id));
        const items: ToolItem[] = calls.map((c) => {
          const r = results.get(c.id);
          return { name: c.name, args: c.args, output: r ? r.text : "(no result)", isErr: r ? r.isErr : false };
        });
        // 再按序渲染正文：assistant 正文照常，spawn 卡在调用处内联， tool 结果跳过（已并入）。
        let firstToolIdx: number | null = null;
        for (let k = restStart; k < seg.end; k++) {
          const m = msgs[k];
          if (m.Role === "assistant") {
            for (const b of m.Blocks ?? []) {
              if (b.Kind === "reasoning") {
                if (b.Text.trim()) {
                  segOut.push({ type: "codeBlock", props: { language: "text" }, content: b.Text });
                }
              } else if (b.Kind === "text") {
                if (!b.Text.trim()) continue;
                try {
                  const parsed = await history.tryParseMarkdownToBlocks(b.Text);
                  if (parsed.length > 0) segOut.push(...parsed);
                  else {
                    for (const p of splitParas(b.Text)) segOut.push({ type: "paragraph", content: p });
                  }
                } catch {
                  for (const p of splitParas(b.Text)) segOut.push({ type: "paragraph", content: p });
                }
              } else if (b.Kind === "toolcall") {
                if (firstToolIdx === null) firstToolIdx = segOut.length;
                if ((b.Name || "").trim() === "spawn") {
                  const r = results.get(b.ToolID);
                  const info = parseSpawnResult(r?.text ?? "");
                  if (info.branchID) {
                    const child = childrenById.get(info.branchID);
                    segOut.push(
                      subagentBlock({
                        branchId: info.branchID,
                        goal: child?.goal ?? info.goal ?? "",
                        kind: ((child?.kind ?? "worker") as string) || "worker",
                        status: ((child?.status ?? "pending") as string) || "pending",
                      }),
                    );
                  }
                }
              }
            }
          } else if (m.Role === "tool") {
            // 已配对结果并入 toolrun 不再展开；孤儿回退代码块。
            for (const b of m.Blocks ?? []) {
              if (b.Kind !== "toolresult") continue;
              if (callIds.has(b.ToolID)) continue;
              segOut.push({
                type: "codeBlock",
                props: { language: "text" },
                content: b.Text || "(empty)",
              });
            }
          }
        }
        if (items.length > 0) {
          const summary = items.length === 1 ? `$ ${items[0].name}` : `Ran ${items.length} commands`;
          const idx = firstToolIdx ?? segOut.length;
          segOut.splice(idx, 0, toolRunBlock(summary, items));
        }
        out.push(...segOut);
      }
      if (!cancelled) {
        history.replaceBlocks(history.document, out);
        builtRef.current = key;
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [history, branch, childrenBranches, childrenById, childrenSig]);

  const branchId = branch?.id;
  useEffect(() => {
    try {
      input.replaceBlocks(input.document, [{ type: "paragraph", content: "" }]);
    } catch {
      // 输入实例重置失败不影响历史展示
    }
  }, [input, branchId]);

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

  const submitInput = () => {
    if (!branch || branch.depth === 0 || sendingRef.current) return;
    let text = "";
    try {
      text = plainText(input.getTextCursorPosition().block).trim();
    } catch {
      return;
    }
    if (!text) return;
    onSend(text);
    try {
      input.replaceBlocks(input.document, [{ type: "paragraph", content: "" }]);
      input.focus();
      const last = input.document[input.document.length - 1];
      if (last) input.setTextCursorPosition(last, "end");
    } catch {
      // 清空失败不影响已发送
    }
  };

  const onInputKeyDown = (e: React.KeyboardEvent) => {
    if (!(e.metaKey || e.ctrlKey) || e.key !== "Enter") return;
    e.preventDefault();
    submitInput();
  };

  if (!branch) return <div className="stream-empty">左侧选择一个分支查看块流</div>;

  const running = branch.status === "running";
  const showLive = running || liveText !== "" || liveThinking !== "" || liveTool !== "";

  return (
    <div className="stream doc">
      <MemoBlockNoteView editor={history} editable={false} theme="light" />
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
      {branch.depth !== 0 && (
        <div className="tail-input" onKeyDown={onInputKeyDown}>
          <MemoBlockNoteView editor={input} editable={true} theme="light" />
        </div>
      )}
    </div>
  );
}
