import { useEffect, useRef } from "react";
import { EditorContent, useEditor } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";

// 尾部输入块：消息流的最后一个块，不是 composer。
// 它只是流里一个可编辑的空段落：无边框/底色/按钮栏，与历史同排版拼成一页；
// 发送只走 Cmd/Ctrl+Enter（AGENTS.md §5），发送后清空并回焦。
export default function TailInput({
  branchId,
  sending,
  onSend,
}: {
  branchId: string;
  sending: boolean;
  onSend: (text: string) => void;
}) {
  const sendingRef = useRef(sending);
  sendingRef.current = sending;
  const onSendRef = useRef(onSend);
  onSendRef.current = onSend;

  const submitRef = useRef(() => {});

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        // 输入位只收纯文本段落：标题/引用/代码/表格全禁，
        // 历史渲染走 react-markdown，不走编辑器 schema。
        heading: false,
        blockquote: false,
        codeBlock: false,
        horizontalRule: false,
        listItem: false,
        bulletList: false,
        orderedList: false,
      }),
    ],
    content: "",
    editorProps: {
      attributes: { class: "tail-editor", "aria-label": "给 agent 的输入" },
      handleKeyDown: (_view, event) => {
        if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
          event.preventDefault();
          submitRef.current();
          return true;
        }
        return false;
      },
    },
  });

  submitRef.current = () => {
    if (!editor || sendingRef.current) return;
    const text = editor.getText().trim();
    if (!text) return;
    onSendRef.current(text);
    editor.commands.clearContent();
    editor.commands.focus();
  };

  // 切分支清空输入（对标旧 BlockNote input.replaceBlocks 重置）。
  const lastBranch = useRef(branchId);
  useEffect(() => {
    if (lastBranch.current !== branchId) {
      lastBranch.current = branchId;
      try {
        editor?.commands.clearContent();
      } catch {
        // 清空失败不影响历史展示
      }
    }
  }, [branchId, editor]);

  return (
    <div className="tail-input">
      <EditorContent editor={editor} />
    </div>
  );
}
