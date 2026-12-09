import { useEffect, useRef } from "react";
import { BlockNoteView } from "@blocknote/mantine";
import { useCreateBlockNote } from "@blocknote/react";
import { BlockNoteSchema, defaultBlockSpecs } from "@blocknote/core";
import "@blocknote/mantine/style.css";
import type { Branch } from "../types";
import { SubagentCard } from "./blocks";
import { ToolRunBlock, toolRunBlock, type ToolItem } from "./toolrun";

// 中央单文档（Notion 形）：历史只读 editor + 尾部输入 editor，无缝拼成一页。
// 整页观感是一个编辑器，但只有最后一个 block 可编辑：历史实例 editable=false
//（BlockNote 没有按块锁定Historic switch，只能实例级），输入实例独立成段，
// 既改不动历史，SSE 刷新重建历史时也不会丢输入中的光标。
// 标题 h1 = Goal；user 原话 -> 引用块；assistant 正文 -> markdown 解析成排版块；
// reasoning -> 代码块；toolcall + 紧随 tool 结果 -> toolrun 折叠块
//（Delta 式 `Ran N commands ›`，点开展开暗色 terminal；结果原样保留不截断）。
// 孤儿 tool 消息（无 toolcall 配对）回退代码块。
// 子会话导航卡挂文档下方（导航 chrome，不进正文流）。
// tryParseMarkdownToBlocks 是异步的：effect 里拼完整档再 replaceBlocks.

// threadSchema：默认块 + toolrun 自定义块（历史实例专用，输入实例保持默认）。
const threadSchema = BlockNoteSchema.create({
  blockSpecs: { ...defaultBlockSpecs, toolrun: ToolRunBlock },
});

function splitParas(text: string): string[] {
  return text
    .split(/\n{2,}/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// done 一行提示：从 wake 全文抽“子任务 {id}（{name}）已完成/已失败”，抽不到回退截断 60 字。
function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const m = text.match(/子任务\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*已(完成|失败)/);
  if (m) return { label: `子任务 ${m[1]}（${m[2]}）已${m[3]}`, ok: m[3] === "完成", id: m[1] };
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : first;
  const ok = /已失败/.test(text) ? false : /已完成/.test(text) ? true : null;
  return { label, ok, id: "" };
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
  const history = useCreateBlockNote({ schema: threadSchema });
  const input = useCreateBlockNote({
    initialContent: [{ type: "paragraph", content: "" }],
  });
  const builtRef = useRef<string>("");
  const sendingRef = useRef(sending);
  sendingRef.current = sending;

  // 历史重建：只读实例无光标问题；内容没变跳过。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      if (!branch) return;
      const key = branch.id + JSON.stringify(branch.messages ?? []);
      if (key === builtRef.current) return;
      const dispatchSrc = branch.parentId || "—";
      const out: Parameters<typeof history.replaceBlocks>[1] = [
        { type: "heading", props: { level: 1 as const }, content: branch.goal || branch.id },
      ];
      const msgs = branch.messages ?? [];
      let i = 0;
      while (i < msgs.length) {
        const m = msgs[i];
        if (m.Role === "user") {
          for (const b of m.Blocks ?? []) {
            if (b.Kind === "dispatch") {
              if (!b.Text.trim()) continue;
              out.push({
                type: "paragraph",
                content: `📌 来自父会话指令（${dispatchSrc}）：${b.Text.trim()}`,
              });
              continue;
            }
            // done=子终态回父的一行完成提示：BlockNote 文档内不展开，全文只供 provider 消费，
            // 展示层另起一行可点按钮（见下 doneLines），此处跳过防巨型引用块。
            if ((b.Kind as string) === "done") continue;
            if (b.Kind !== "text" || !b.Text.trim()) continue;
            for (const p of splitParas(b.Text)) out.push({ type: "quote", content: p });
          }
          i++;
          continue;
        }
        if (m.Role === "tool") {
          // 孤儿 tool 消息（前面没有 toolcall 配对）：回退代码块原样展示。
          for (const b of m.Blocks ?? []) {
            if (b.Kind !== "toolresult") continue;
            out.push({
              type: "codeBlock",
              props: { language: "text" },
              content: b.Text || "(empty)",
            });
          }
          i++;
          continue;
        }
        // assistant：正文/reasoning 照常进文档，toolcall 攒起来与后续 tool 配对。
        const calls: { id: string; name: string; args: string }[] = [];
        for (const b of m.Blocks ?? []) {
          if (b.Kind === "reasoning") {
            if (b.Text.trim()) {
              out.push({ type: "codeBlock", props: { language: "text" }, content: b.Text });
            }
          } else if (b.Kind === "text") {
            if (!b.Text.trim()) continue;
            try {
              const parsed = await history.tryParseMarkdownToBlocks(b.Text);
              if (parsed.length > 0) out.push(...parsed);
              else {
                for (const p of splitParas(b.Text)) out.push({ type: "paragraph", content: p });
              }
            } catch {
              for (const p of splitParas(b.Text)) out.push({ type: "paragraph", content: p });
            }
          } else if (b.Kind === "toolcall") {
            calls.push({ id: b.ToolID, name: (b.Name || "tool").trim(), args: b.Args });
          }
        }
        if (calls.length > 0) {
          // 向后吞紧随的 tool 消息，按 ToolID 配对成一回合。
          const results = new Map<string, { text: string; isErr: boolean }>();
          let j = i + 1;
          while (j < msgs.length && msgs[j].Role === "tool") {
            for (const b of msgs[j].Blocks ?? []) {
              if (b.Kind === "toolresult" && !results.has(b.ToolID)) {
                results.set(b.ToolID, { text: b.Text, isErr: b.IsErr });
              }
            }
            j++;
          }
          const items: ToolItem[] = calls.map((c) => {
            const r = results.get(c.id);
            return {
              name: c.name,
              args: c.args,
              output: r ? r.text : "(no result)",
              isErr: r ? r.isErr : false,
            };
          });
          const summary =
            items.length === 1 ? `$ ${items[0].name}` : `Ran ${items.length} commands`;
          out.push(toolRunBlock(summary, items));
          i = j;
          continue;
        }
        i++;
      }
      if (!cancelled) {
        history.replaceBlocks(history.document, out);
        builtRef.current = key;
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [history, branch]);

  const branchId = branch?.id;
  useEffect(() => {
    try {
      input.replaceBlocks(input.document, [{ type: "paragraph", content: "" }]);
    } catch {
      // 输入实例重置失败不影响历史展示
    }
  }, [input, branchId]);

  // 流式增量跟随滚动：有新 delta 时把 live 块滚进视口（历史区不动）。
  const liveRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    liveRef.current?.scrollIntoView({ block: "end" });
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
  const showLive =
    running || liveText !== "" || liveThinking !== "" || liveTool !== "";

  // done 行：user 区子终态回父提示，一行可点跳子分支（展示只取首行，全文仍在消息内供 provider 用）。
  const doneLines = (() => {
    const list: { key: string; label: string; ok: boolean | null; targetId: string; full: string }[] = [];
    (branch.messages ?? []).forEach((m, mi) => {
      if (m.Role !== "user") return;
      (m.Blocks ?? []).forEach((b, bi) => {
        if ((b.Kind as string) !== "done") return;
        const parsed = parseDoneLabel(b.Text ?? "");
        const targetId = (b.Name || parsed.id || "").trim();
        list.push({ key: `${mi}-${bi}-${targetId}`, label: parsed.label, ok: parsed.ok, targetId, full: b.Text ?? "" });
      });
    });
    return list;
  })();

  return (
    <div className="stream doc">
      <BlockNoteView editor={history} editable={false} theme="light" />
      {doneLines.map((d) => (
        <button
          key={d.key}
          className="card done-line"
          title={d.full}
          onClick={() => {
            if (d.targetId) onOpenBranch(d.targetId);
          }}
        >
          <span className={`dot ${d.ok === true ? "status-succeeded" : d.ok === false ? "status-failed" : "status-pending"}`} />
          <span className="done-text">{d.label}</span>
          <span className="subagent-chev">›</span>
        </button>
      ))}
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
      {childrenBranches.map((c) => (
        <SubagentCard
          key={c.id}
          branchId={c.id}
          goal={c.goal}
          kind={c.kind}
          status={c.status}
          onOpen={onOpenBranch}
        />
      ))}
      {branch.depth !== 0 && (
        <div className="tail-input" onKeyDown={onInputKeyDown}>
          <BlockNoteView editor={input} editable={true} theme="light" />
        </div>
      )}
    </div>
  );
}
