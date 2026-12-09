import { useState } from "react";
import { BlockNoteView } from "@blocknote/mantine";
import { useCreateBlockNote } from "@blocknote/react";
import "@blocknote/mantine/style.css";

// 末尾输入块：可编辑 BlockNote，Cmd/Ctrl+Enter 发送。
// 发送后父组件把内容以只读形式追加进块流，本块清空（长出新空块）。
// 输入块放在滚动区之外（App 布局保证），先不做流内嵌套。

function flattenText(doc: unknown): string {
  // editor.document 是 Block[]；只做保守的字符串提取，避免绑定某一版 BN 内部 API。
  try {
    const blocks = doc as Array<{ content?: unknown }>;
    return blocks
      .map((b) => {
        const c = b.content;
        if (typeof c === "string") return c;
        if (Array.isArray(c))
          return c
            .map((n) => (typeof n === "string" ? n : (n as { text?: string }).text ?? ""))
            .join("");
        return "";
      })
      .join("\n")
      .trim();
  } catch {
    return "";
  }
}

export default function Composer({
  disabled,
  sending,
  onSend,
}: {
  disabled: boolean;
  sending: boolean;
  onSend: (text: string) => void;
}) {
  // key 自增实现"发送后长出新空块"（旧编辑器卸载，新空编辑器挂载）。
  const [nonce, setNonce] = useState(0);
  return (
    <ComposerInner
      key={nonce}
      disabled={disabled}
      sending={sending}
      onSend={(t) => {
        onSend(t);
        setNonce((n) => n + 1);
      }}
    />
  );
}

function ComposerInner({
  disabled,
  sending,
  onSend,
}: {
  disabled: boolean;
  sending: boolean;
  onSend: (text: string) => void;
}) {
  const editor = useCreateBlockNote({
    initialContent: [{ type: "paragraph", content: "" }],
  });

  const send = () => {
    const text = flattenText(editor.document);
    if (!text || disabled || sending) return;
    onSend(text);
  };

  return (
    <div className="composer">
      <div
        className="composer-editor"
        onKeyDown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
            e.preventDefault();
            send();
          }
        }}
      >
        <BlockNoteView editor={editor} editable={!disabled} theme="light" />
      </div>
      <div className="composer-bar">
        <span className="hint">⌘/Ctrl + Enter 发送</span>
        <button className="send" disabled={disabled || sending} onClick={send}>
          {sending ? "发送中…" : "发送"}
        </button>
      </div>
    </div>
  );
}
