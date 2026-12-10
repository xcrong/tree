import { createContext, useCallback, useContext, useEffect, useMemo, useRef, type MouseEvent } from "react";
import {
  EditorContent,
  NodeViewWrapper,
  ReactNodeViewRenderer,
  useEditor,
  type NodeViewProps,
} from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import { EditorState } from "@tiptap/pm/state";
import Image from "@tiptap/extension-image";
import { attachmentUrl, uploadAttachment, type PromptBlock } from "../api/client";
import { paragraphText, tailDrafts, type Doc } from "./tailDrafts";

// 尾部输入块：真多块文档（Notion 式），消息流的最后一个可编辑块。
// 段落与图片节点混排：图片是块节点（inline:false），粘贴/拖拽只拦图片文件
// （文本走默认），在光标处插入图片节点，后台上传成功后按 pid 原位换 remoteUrl。
// 光标原生导航（含块间 Gapcursor，StarterKit 自带）；图片是块可 Backspace/× 删除；
// 上传中（任一 image 节点 uploading=true）禁发，直接 return 等传完；
// 提交按 editor.getJSON().content 原序组 blocks（空段落丢弃，失败未重试的图跳过）。
// 切 Thread 不清输入：当前文档按 threadId 存草稿（tailDrafts），切回原位装回来（含图片块本地态）；
// 本地 objectURL 只在发送成功、节点被删、或该 thread 草稿被丢弃时释放。
// 切走后才回来的上传回调改不到编辑器节点，转为补写该 thread 的草稿 JSON。

let pidSeq = 0;

function isImageFile(f: File | null | undefined): f is File {
  return !!f && typeof f.type === "string" && f.type.startsWith("image/");
}

function collectImageFiles(dt: DataTransfer | null | undefined): File[] {
  if (!dt) return [];
  const out: File[] = [];
  if (dt.files && dt.files.length > 0) {
    for (const f of Array.from(dt.files)) {
      if (isImageFile(f)) out.push(f);
    }
  }
  return out;
}

// NodeView 重试入口：单编辑器实例，Context 透传（NodeView 在 EditorContent 树内）。
const TailImageCtx = createContext<{ retry: (pid: number) => void } | null>(null);

function TailImageView(props: NodeViewProps) {
  const ctx = useContext(TailImageCtx);
  const { node, deleteNode } = props;
  const src = (node.attrs.src as string | null) ?? "";
  const alt = (node.attrs.alt as string | null) ?? "";
  const uploading = !!node.attrs.uploading;
  const error = (node.attrs.error as string | null) ?? null;
  const pid = node.attrs.pid as number | null;
  return (
    <NodeViewWrapper className={error ? "tail-image-block tail-image-block-error" : "tail-image-block"}>
      <img src={src} alt={alt || "粘贴图片"} className="tail-image-img" draggable={false} />
      {uploading && <span className="tail-image-mask">上传中…</span>}
      {error && (
        <span className="tail-image-actions">
          <button
            className="btn-ghost"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              if (typeof pid === "number") ctx?.retry(pid);
            }}
            title={error}
          >
            重试
          </button>
          <button className="btn-ghost" onMouseDown={(e) => e.preventDefault()} onClick={() => deleteNode()}>
            删除
          </button>
        </span>
      )}
      {!uploading && !error && (
        <button
          className="tail-image-remove"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => deleteNode()}
          title="删除"
        >
          ×
        </button>
      )}
    </NodeViewWrapper>
  );
}

// 段落-only + 图片块：StarterKit 保持段落-only 禁用配置，Image 扩展自定义属性，inline:false 块级。
const TailImage = Image.extend({
  addAttributes() {
    return {
      ...(this.parent?.() ?? {}),
      attId: { default: null },
      pid: { default: null },
      uploading: { default: false },
      error: { default: null },
    };
  },
  addNodeView() {
    return ReactNodeViewRenderer(TailImageView);
  },
}).configure({ inline: false });

type Ed = ReturnType<typeof useEditor>;

// 换文档：整份 editor state 重建（新 doc + 原插件表），顺带把 undo 历史清零。
// 直接 setContent 会把换文档压进 history，之后 Cmd+Z 能跨 Thread 回滚出别人的草稿，
// 再把串台内容存成另一个 Thread 的草稿。失败回退 setContent/clearContent，宁可留历史也别丢草稿。
function swapDoc(ed: Ed, draft: Doc | undefined): void {
  try {
    const doc = draft ? ed.schema.nodeFromJSON(draft) : ed.schema.topNodeType.createAndFill();
    if (!doc) throw new Error("empty doc");
    ed.view.updateState(EditorState.create({ doc, plugins: ed.state.plugins }));
  } catch {
    if (draft) ed.commands.setContent(draft, { emitUpdate: false });
    else ed.commands.clearContent();
  }
}

export default function TailInput({
  threadId,
  sending,
  onSend,
}: {
  threadId: string;
  sending: boolean;
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
}) {
  const sendingRef = useRef(sending);
  sendingRef.current = sending;
  const onSendRef = useRef(onSend);
  onSendRef.current = onSend;
  const threadRef = useRef(threadId);
  threadRef.current = threadId;

  // 图片本地上传资源（原文件供重试 + 预览 URL）按 pid 存全局 tailDrafts（带所属 thread），
  // 切 Thread 不释放，草稿才能连图片一起装回来。
  const editorRef = useRef<ReturnType<typeof useEditor>>(null);

  // 按 pid 改图片节点属性：该 thread 仍是当前文档就改编辑器节点，否则补写它的草稿 JSON
  //（切走后上传才回来）。两处都找不到（节点已删/草稿已丢）返回 false。
  const applyAttrs = useCallback((tid: string, pid: number, attrs: Record<string, unknown>): boolean => {
    if (tid === threadRef.current) {
      const ed = editorRef.current;
      if (ed) {
        let found = false;
        ed.state.doc.descendants((node, pos) => {
          if (found) return false;
          if (node.type.name === "image" && node.attrs.pid === pid) {
            ed.view.dispatch(ed.state.tr.setNodeMarkup(pos, undefined, { ...node.attrs, ...attrs }));
            found = true;
            return false;
          }
          return true;
        });
        if (found) return true;
      }
    }
    return tailDrafts.patch(tid, pid, attrs);
  }, []);

  const uploadOne = useCallback(
    async (pid: number) => {
      const res = tailDrafts.getRes(pid);
      if (!res) return;
      const tid = res.threadId;
      applyAttrs(tid, pid, { uploading: true, error: null });
      try {
        const up = await uploadAttachment(tid, res.file);
        const remote = up.url || attachmentUrl(tid, up.attId);
        applyAttrs(tid, pid, { src: remote, attId: up.attId, uploading: false, error: null });
        // 节点 src 已换远端：本地预览不再需要，不论节点/草稿还在不在都释放。
        tailDrafts.dropRes(pid);
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e ?? "上传失败");
        applyAttrs(tid, pid, { uploading: false, error: msg });
        // 失败保留资源，重试入口还在。
      }
    },
    [applyAttrs],
  );

  const retryValue = useMemo(() => ({ retry: (pid: number) => void uploadOne(pid) }), [uploadOne]);

  const addFiles = useCallback(
    (files: File[]) => {
      const ed = editorRef.current;
      if (!ed || files.length === 0 || sendingRef.current) return;
      for (const file of files) {
        pidSeq += 1;
        const pid = pidSeq;
        const url = URL.createObjectURL(file);
        tailDrafts.addRes(pid, threadRef.current, file, url);
        ed.chain()
          .focus()
          .insertContent({ type: "image", attrs: { src: url, pid, uploading: true, attId: null, error: null } })
          .run();
        void uploadOne(pid);
      }
    },
    [uploadOne],
  );

  const submitRef = useRef(() => {});

  submitRef.current = async () => {
    const ed = editorRef.current;
    if (!ed || sendingRef.current) return;
    const raw = ed.getJSON() as unknown as Doc;
    const content = Array.isArray(raw.content) ? raw.content : [];
    const blocks: PromptBlock[] = [];
    for (const n of content) {
      if (n.type === "paragraph") {
        const text = paragraphText(n);
        if (text) blocks.push({ kind: "text", text });
      } else if (n.type === "image") {
        const a = n.attrs ?? {};
        // 任一 image 节点 uploading=true 即禁发，直接 return（等传完再按）。
        if (a.uploading) return;
        if (typeof a.attId === "string" && a.attId) blocks.push({ kind: "image", imageId: a.attId });
        // 无 attId 的（失败未重试）跳过，不拦整单。
      }
    }
    if (blocks.length === 0) return;
    // 成功才清稿：失败（steer/prompt 抛错）留字在编辑器，底栏 backend 已有文案。
    let ok = false;
    try {
      ok = await onSendRef.current(blocks);
    } catch {
      ok = false;
    }
    if (!ok) return;
    // 成功清空文档 + 丢掉该 thread 草稿与其本地图片资源。
    tailDrafts.drop(threadRef.current);
    ed.commands.clearContent();
    ed.commands.focus();
  };

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        // 输入位只收纯文本段落+图片块：标题/引用/代码/表格全禁，
        // 历史渲染走 react-markdown，不走编辑器 schema。
        heading: false,
        blockquote: false,
        codeBlock: false,
        horizontalRule: false,
        listItem: false,
        bulletList: false,
        orderedList: false,
      }),
      TailImage,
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
      // 图片粘贴：有图即吞掉（return true，不进 ProseMirror），在光标处插图片节点；
      // 纯文本返回 false 走默认。
      handlePaste: (_view, event) => {
        const cd = event.clipboardData;
        if (!cd) return false;
        const imgs: File[] = [];
        if (cd.files && cd.files.length > 0) {
          for (const f of Array.from(cd.files)) {
            if (isImageFile(f)) imgs.push(f);
          }
        } else if (cd.items) {
          for (const item of Array.from(cd.items)) {
            if (item.kind === "file" && item.type.startsWith("image/")) {
              const f = item.getAsFile();
              if (isImageFile(f)) imgs.push(f);
            }
          }
        }
        if (imgs.length === 0) return false;
        // sending 期禁用粘贴：吞掉但不收图。
        if (sendingRef.current) return true;
        event.preventDefault();
        addFiles(imgs);
        return true;
      },
      // 图片拖拽：同粘贴口径，有图吞掉落光标处。
      handleDrop: (_view, event) => {
        const files = collectImageFiles(event.dataTransfer);
        if (files.length === 0) return false;
        if (sendingRef.current) return true;
        event.preventDefault();
        addFiles(files);
        return true;
      },
    },
  });

  useEffect(() => {
    editorRef.current = editor;
  }, [editor]);

  // 删除块的 GC：Backspace/×/clearContent 使节点离文档后，释放其 objectURL 与 File。
  useEffect(() => {
    if (!editor) return;
    const onUpdate = () => {
      const live = new Set<number>();
      editor.state.doc.descendants((node) => {
        if (node.type.name === "image" && typeof node.attrs.pid === "number") live.add(node.attrs.pid as number);
      });
      tailDrafts.gc(threadRef.current, live);
    };
    editor.on("update", onUpdate);
    return () => {
      editor.off("update", onUpdate);
    };
  }, [editor]);

  // 切 Thread 不清输入：先把当前文档按 threadId 存草稿，再把目标 Thread 的草稿装回来。
  // 记 (thread, editor) 对：编辑器实例换了（dev 重挂载重建）也要重装草稿，否则内容看着丢。
  const last = useRef<{ thread: string | null; editor: Ed | null }>({ thread: null, editor: null });
  useEffect(() => {
    if (!editor) return;
    const prev = last.current;
    if (prev.thread === threadId && prev.editor === editor) return;
    // 同一实例换 Thread 才需要存档；实例换了说明旧编辑器已销毁，草稿由卸载存档兜住。
    if (prev.editor === editor && prev.thread !== null) {
      tailDrafts.save(prev.thread, editor.getJSON() as unknown as Doc);
    }
    last.current = { thread: threadId, editor };
    swapDoc(editor, tailDrafts.load(threadId));
  }, [threadId, editor]);

  // 卸载前存草稿（切到空态再回来仍接得上）；本地图片 URL 不释放，草稿可能再装回来。
  useEffect(() => {
    return () => {
      const ed = editorRef.current;
      const tid = last.current.thread;
      if (!ed || !tid || ed.isDestroyed) return;
      try {
        tailDrafts.save(tid, ed.getJSON() as unknown as Doc);
      } catch {
        // 编辑器已销毁则放弃存档
      }
    };
  }, []);

  // 尾块空白点击聚焦：ProseMirror 内容区内的点击交由编辑器自身定位，
  // 只有点到块内空白（尾块撑满后的剩余区域）才把光标放到末尾。
  const handleWrapClick = (e: MouseEvent<HTMLDivElement>) => {
    if (!editor) return;
    const t = e.target as HTMLElement | null;
    if (t && typeof t.closest === "function" && t.closest(".ProseMirror")) return;
    editor.commands.focus("end");
  };

  return (
    <TailImageCtx.Provider value={retryValue}>
      <div className="tail-input" onClick={handleWrapClick}>
        <EditorContent editor={editor} />
      </div>
    </TailImageCtx.Provider>
  );
}
