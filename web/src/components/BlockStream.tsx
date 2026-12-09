import { useEffect, useRef } from "react";
import { BlockNoteView } from "@blocknote/mantine";
import { useCreateBlockNote } from "@blocknote/react";
import type { PartialBlock } from "@blocknote/core";
import "@blocknote/mantine/style.css";
import type { Branch } from "../types";
import { SubagentCard } from "./blocks";

// 中央单文档（Notion 形）：历史只读 editor + 尾部输入 editor，无缝拼成一页。
// 整页观感是一个编辑器，但只有最后一个 block 可编辑：历史实例 editable=false
//（BlockNote 没有按块锁定Historic switch，只能实例级），输入实例独立成段，
// 既改不动历史，SSE 刷新重建历史时也不会丢输入中的光标。
// 标题 h1 = Goal；user 原话 -> 引用块；assistant 正文 -> markdown 解析成排版块；
// reasoning/toolcall/toolresult -> 代码块（tool 结果原样保留不截断）。
// 子会话导航卡挂文档下方（导航 chrome，不进正文流）。
// tryParseMarkdownToBlocks 是异步的：effect 里拼完整档再 replaceBlocks.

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

function isEmptyBranch(b: Branch): boolean {
  for (const m of b.messages ?? []) {
    for (const blk of m.Blocks ?? []) {
      if ((blk.Text ?? "").trim() !== "") return false;
    }
  }
  return true;
}

export default function BlockStream({
  branch,
  childrenBranches,
  onOpenBranch,
  onSend,
  sending,
}: {
  branch: Branch | undefined;
  childrenBranches: Branch[];
  onOpenBranch: (id: string) => void;
  onSend: (text: string) => void;
  sending: boolean;
}) {
  const history = useCreateBlockNote();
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
      const out: PartialBlock[] = [
        { type: "heading", props: { level: 1 as const }, content: branch.goal || branch.id },
      ];
      for (const m of branch.messages ?? []) {
        if (m.Role === "user") {
          for (const b of m.Blocks ?? []) {
            if (b.Kind !== "text" || !b.Text.trim()) continue;
            for (const p of splitParas(b.Text)) out.push({ type: "quote", content: p });
          }
          continue;
        }
        if (m.Role === "tool") {
          for (const b of m.Blocks ?? []) {
            if (b.Kind !== "toolresult") continue;
            out.push({
              type: "codeBlock",
              props: { language: "text" },
              content: b.Text || "(empty)",
            });
          }
          continue;
        }
        // assistant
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
            const head = `$ ${(b.Name || "tool").trim()}`;
            out.push({
              type: "codeBlock",
              props: { language: "json" },
              content: b.Args ? `${head}\n${b.Args}` : head,
            });
          }
        }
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

  // 切分支清空输入位（未发送的草稿不带过去）。
  const branchId = branch?.id;
  useEffect(() => {
    try {
      input.replaceBlocks(input.document, [{ type: "paragraph", content: "" }]);
    } catch {
      // 输入实例重置失败不影响历史展示
    }
  }, [input, branchId]);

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

  return (
    <div className="stream doc">
      <BlockNoteView editor={history} editable={false} theme="light" />
      {childrenBranches.map((c) => (
        <SubagentCard
          key={c.id}
          branchId={c.id}
          goal={c.goal}
          status={c.status}
          onOpen={onOpenBranch}
        />
      ))}
      {isEmptyBranch(branch) && childrenBranches.length === 0 && branch.depth !== 0 && (
        <div className="stream-empty">在下方输入指令（Cmd+Enter 发送）</div>
      )}
      {branch.depth !== 0 && (
        <div className="tail-input" onKeyDown={onInputKeyDown}>
          <BlockNoteView editor={input} editable={true} theme="light" />
        </div>
      )}
    </div>
  );
}
