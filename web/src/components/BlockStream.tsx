import { useMemo } from "react";
import { BlockNoteView } from "@blocknote/mantine";
import { useCreateBlockNote } from "@blocknote/react";
import "@blocknote/mantine/style.css";
import type { Branch } from "../types";
import { ReasoningFold, SubagentCard, ToolActivity, toSpans } from "./blocks";

// 中央单块流：全宽左对齐、去气泡（样式见 styles.css .stream）。
// text -> BlockNote 只读渲染；reasoning -> 折叠；toolcall/toolresult -> 组；
// subagent（children 分支）-> 独立卡。

function Markdown({ text }: { text: string }) {
  const editor = useCreateBlockNote({
    initialContent: [
      {
        type: "paragraph",
        content: text || "（空）",
      },
    ],
  });
  return (
    <div className="md">
      <BlockNoteView editor={editor} editable={false} theme="light" />
    </div>
  );
}

export default function BlockStream({
  branch,
  childrenBranches,
  onOpenBranch,
}: {
  branch: Branch | undefined;
  childrenBranches: Branch[];
  onOpenBranch: (id: string) => void;
}) {
  const spans = useMemo(() => toSpans(branch?.messages ?? []), [branch]);

  if (!branch) return <div className="stream-empty">左侧选择一个分支查看块流</div>;

  return (
    <div className="stream">
      {branch.depth === 0 && (
        <div className="card status-card">
          根筐只调度，不跑 LLM。选择下方子会话查看对话，或新建会话。
        </div>
      )}
      {spans.map((s, i) => {
        if (s.view === "user")
          return (
            <div key={i} className="span span-user">
              <div className="role-tag">user</div>
              <Markdown text={s.text} />
            </div>
          );
        if (s.view === "assistant")
          return (
            <div key={i} className="span span-assistant">
              <Markdown text={s.text} />
            </div>
          );
        if (s.view === "reasoning") return <ReasoningFold key={i} text={s.text} />;
        return <ToolActivity key={i} calls={s.calls} results={s.results} />;
      })}
      {childrenBranches.map((c) => (
        <SubagentCard
          key={c.id}
          branchId={c.id}
          goal={c.goal}
          status={c.status}
          onOpen={onOpenBranch}
        />
      ))}
      {spans.length === 0 && childrenBranches.length === 0 && branch.depth !== 0 && (
        <div className="stream-empty">暂无消息，在下方输入块开始对话（Cmd+Enter 发送）</div>
      )}
    </div>
  );
}
