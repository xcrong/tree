import { useEffect, useRef, type MouseEvent } from "react";
import { EditorContent, useEditor } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";

// 尾部输入块：消息流的最后一个块，不是 composer。
// 它只是流里一个可编辑的空段落：无边框/底色/按钮栏，与历史同排版拼成一页；
// 发送只走 Cmd/Ctrl+Enter（AGENTS.md §5），发送后清空并回焦。
export default function TailInput({
  threadId,
  sending,
  onSend,
}: {
  threadId: string;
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

  // 切 Thread 清空输入（对标旧 BlockNote input.replaceBlocks 重置）。
  const lastThread = useRef(threadId);
  useEffect(() => {
    if (lastThread.current !== threadId) {
      lastThread.current = threadId;
      try {
        editor?.commands.clearContent();
      } catch {
        // 清空失败不影响历史展示
      }
    }
  }, [threadId, editor]);

  // 尾块空白点击聚焦：复用同一 editor 实例，不重建；
  // 落在 ProseMirror 内容区内的点击交由编辑器自身定位，
  // 只有点到块内空白（尾块撑满后的剩余区域）才把光标放到末尾。
  const handleWrapClick = (e: MouseEvent<HTMLDivElement>) => {
    if (!editor) return;
    const t = e.target as HTMLElement | null;
    if (t && typeof t.closest === "function" && t.closest(".ProseMirror")) return;
    editor.commands.focus("end");
  };

  return (
    <div className="tail-input" onClick={handleWrapClick}>
      <EditorContent editor={editor} />
    </div>
  );
}
