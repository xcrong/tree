import { createContext, useCallback, useContext, useEffect, useMemo, useRef, type MouseEvent } from "react";
import {
  EditorContent,
  NodeViewWrapper,
  ReactNodeViewRenderer,
  useEditor,
  type NodeViewProps,
} from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import Image from "@tiptap/extension-image";
import { attachmentUrl, uploadAttachment, type PromptBlock } from "../api/client";

// 尾部输入块：真多块文档（Notion 式），消息流的最后一个可编辑块。
// 段落与图片节点混排：图片是块节点（inline:false），粘贴/拖拽只拦图片文件
// （文本走默认），在光标处插入图片节点，后台上传成功后按 pid 原位换 remoteUrl。
// 光标原生导航（含块间 Gapcursor，StarterKit 自带）；图片是块可 Backspace/× 删除；
// 上传中（任一 image 节点 uploading=true）禁发，直接 return 等传完；
// 提交按 editor.getJSON().content 原序组 blocks（空段落丢弃，失败未重试的图跳过）。
// 切 Thread/发送成功清空文档并释放 objectURL；删除节点后回来的上传回调 no-op。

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

interface DocJSONNode {
  type?: string;
  text?: string;
  attrs?: Record<string, unknown>;
  content?: DocJSONNode[];
}

// 段落取文：text 直拼，hardBreak 还原换行，整体 trim（空段落提交时丢弃）。
function paragraphText(node: DocJSONNode): string {
  const inline = Array.isArray(node.content) ? node.content : [];
  let s = "";
  for (const c of inline) {
    if (c.type === "hardBreak") s += "\n";
    else if (typeof c.text === "string") s += c.text;
  }
  return s.trim();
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

export default function TailInput({
  threadId,
  sending,
  onSend,
}: {
  threadId: string;
  sending: boolean;
  onSend: (blocks: PromptBlock[]) => void;
}) {
  const sendingRef = useRef(sending);
  sendingRef.current = sending;
  const onSendRef = useRef(onSend);
  onSendRef.current = onSend;
  const threadRef = useRef(threadId);
  threadRef.current = threadId;

  // pid -> 原文件（供重试）/本地预览 URL（供释放）；远程 src 不进 map，GC 不误清。
  const filesRef = useRef(new Map<number, File>());
  const urlsRef = useRef(new Map<number, string>());
  const editorRef = useRef<ReturnType<typeof useEditor>>(null);

  // 按 pid 找仍在文档中的图片节点并改属性；节点已删返回 false（调用方 no-op）。
  const updateByPid = useCallback((pid: number, attrs: Record<string, unknown>): boolean => {
    const ed = editorRef.current;
    if (!ed) return false;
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
    return found;
  }, []);

  const dropPid = useCallback((pid: number) => {
    const u = urlsRef.current.get(pid);
    if (u !== undefined) {
      try {
        URL.revokeObjectURL(u);
      } catch {
        // 忽略重复释放
      }
      urlsRef.current.delete(pid);
    }
    filesRef.current.delete(pid);
  }, []);

  const uploadOne = useCallback(
    async (pid: number) => {
      const file = filesRef.current.get(pid);
      if (!file) return;
      updateByPid(pid, { uploading: true, error: null });
      try {
        const tid = threadRef.current;
        const res = await uploadAttachment(tid, file);
        const remote = res.url || attachmentUrl(tid, res.attId);
        const ok = updateByPid(pid, { src: remote, attId: res.attId, uploading: false, error: null });
        // 节点已删（上传中被 Backspace/× 删掉）：no-op，只清本地 URL/File 防漏。
        if (!ok) dropPid(pid);
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e ?? "上传失败");
        updateByPid(pid, { uploading: false, error: msg });
      }
    },
    [updateByPid, dropPid],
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
        filesRef.current.set(pid, file);
        urlsRef.current.set(pid, url);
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

  submitRef.current = () => {
    const ed = editorRef.current;
    if (!ed || sendingRef.current) return;
    const raw = ed.getJSON() as unknown as { content?: DocJSONNode[] };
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
    onSendRef.current(blocks);
    // 成功清空文档 + 释放全部本地预览 URL。
    for (const u of urlsRef.current.values()) {
      try {
        URL.revokeObjectURL(u);
      } catch {
        // 忽略重复释放
      }
    }
    urlsRef.current.clear();
    filesRef.current.clear();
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
        if (node.type.name === "image" && typeof node.attrs.pid === "number") live.add(node.attrs.pid);
      });
      for (const [pid] of Array.from(urlsRef.current.entries())) {
        if (!live.has(pid)) dropPid(pid);
      }
    };
    editor.on("update", onUpdate);
    return () => {
      editor.off("update", onUpdate);
    };
  }, [editor, dropPid]);

  // 切 Thread 清空输入（含本地预览 URL 释放）。
  const lastThread = useRef(threadId);
  useEffect(() => {
    if (lastThread.current !== threadId) {
      lastThread.current = threadId;
      for (const u of urlsRef.current.values()) {
        try {
          URL.revokeObjectURL(u);
        } catch {
          // 忽略重复释放
        }
      }
      urlsRef.current.clear();
      filesRef.current.clear();
      try {
        editor?.commands.clearContent();
      } catch {
        // 清空失败不影响历史展示
      }
    }
  }, [threadId, editor]);

  // 卸载释放残留 objectURL。
  useEffect(() => {
    const files = filesRef.current;
    const urls = urlsRef.current;
    return () => {
      for (const u of urls.values()) {
        try {
          URL.revokeObjectURL(u);
        } catch {
          // 忽略重复释放
        }
      }
      urls.clear();
      files.clear();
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
