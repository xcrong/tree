import { createContext, useContext, useState } from "react";
import { Extension, type Content, type Editor } from "@tiptap/core";
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from "@tiptap/react";
import { EditorState, Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import Image from "@tiptap/extension-image";
import { attachmentUrl } from "../api/client";
import { log } from "../log";
import { hasBlocks, sanitizeCodeBlockMarks, sanitizeParagraphMarks, type Doc, type DocNode } from "./tailDrafts";
import { ImageLightbox } from "./ImageLightbox";
import { Icon } from "./icons";

// TailInput 的编辑器扩展件：行内 ghost、图片块节点视图与草稿装回纯函数。
// 与宿主组件同属尾部输入块，只是宿主还背着草稿节流/发送/斜杠面板状态，故单独成文件。

// 图片 pid 本地序号：草稿装回（sanitizeLoadedDraft）与粘贴新图（TailInput.addFiles）共用同一序列，防重撞。
let pidSeq = 0;
export function nextTailPid(): number {
  pidSeq += 1;
  return pidSeq;
}

// 行内 ghost：ProseMirror widget 贴光标渲染首项剩余后缀 + 说明缩写。
// 只写 meta（不改文档）→ 不触发 onUpdate；decorations 每次按 selection.head 重算，
// 光标移动时自动跟随。contentEditable=false + CSS pointer-events:none 保证不抢焦点、不进文档。
type SlashGhost = { suffix: string; desc: string };
export const slashGhostKey = new PluginKey<SlashGhost | null>("slashInlineGhost");

export const SlashInlineGhost = Extension.create({
  name: "slashInlineGhost",
  addProseMirrorPlugins() {
    return [
      new Plugin<SlashGhost | null>({
        key: slashGhostKey,
        state: {
          init: () => null,
          apply(tr, value) {
            const meta = tr.getMeta(slashGhostKey);
            return meta === undefined ? value : (meta as SlashGhost | null);
          },
        },
        props: {
          decorations(state) {
            const ghost = slashGhostKey.getState(state);
            if (!ghost || (ghost.suffix === "" && ghost.desc === "")) return DecorationSet.empty;
            const dom = document.createElement("span");
            dom.className = "slash-inline-ghost";
            dom.setAttribute("aria-hidden", "true");
            dom.contentEditable = "false";
            if (ghost.suffix) {
              const suffix = document.createElement("span");
              suffix.className = "slash-inline-ghost-suffix";
              suffix.textContent = ghost.suffix;
              dom.appendChild(suffix);
            }
            if (ghost.desc) {
              const desc = document.createElement("span");
              desc.className = "slash-inline-ghost-desc";
              desc.textContent = ghost.desc;
              dom.appendChild(desc);
            }
            const key = `slash-ghost:${ghost.suffix}\u0000${ghost.desc}`;
            return DecorationSet.create(state.doc, [
              Decoration.widget(state.selection.head, dom, { side: 1, key }),
            ]);
          },
        },
      }),
    ];
  },
});

function isImageFile(f: File | null | undefined): f is File {
  return !!f && typeof f.type === "string" && f.type.startsWith("image/");
}

export function collectImageFiles(dt: DataTransfer | null | undefined): File[] {
  if (!dt) return [];
  const out: File[] = [];
  if (dt.files && dt.files.length > 0) {
    for (const f of Array.from(dt.files)) {
      if (isImageFile(f)) out.push(f);
    }
  } else if (dt.items) {
    // files 为空时走 items 兜底（部分截图粘贴只在 items 里）
    for (const item of Array.from(dt.items)) {
      if (item.kind === "file" && item.type.startsWith("image/")) {
        const f = item.getAsFile();
        if (isImageFile(f)) out.push(f);
      }
    }
  }
  return out;
}

// NodeView 重试入口：单编辑器实例，Context 透传（NodeView 在 EditorContent 树内）。
export const TailImageCtx = createContext<{ retry: (pid: number) => void } | null>(null);

function TailImageView(props: NodeViewProps) {
  const ctx = useContext(TailImageCtx);
  const { node, deleteNode } = props;
  const src = (node.attrs.src as string | null) ?? "";
  const alt = (node.attrs.alt as string | null) ?? "";
  const uploading = !!node.attrs.uploading;
  const error = (node.attrs.error as string | null) ?? null;
  const pid = node.attrs.pid as number | null;
  const [previewOpen, setPreviewOpen] = useState(false);
  return (
    <NodeViewWrapper className={error ? "tail-image-block tail-image-block-error" : "tail-image-block"}>
      <img src={src} alt={alt || "粘贴图片"} draggable={false} />
      {/* 单击图片是编辑器选中语义，放大只走显式按钮，不抢选中/删除流。 */}
      {previewOpen && src && <ImageLightbox src={src} alt={alt || "粘贴图片"} onClose={() => setPreviewOpen(false)} />}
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
      {!uploading && !error && src && (
        <>
          <button
            className="tail-image-remove tail-image-zoom"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => setPreviewOpen(true)}
            title="放大查看"
            aria-label="放大查看图片"
          >
            <Icon name="expand" size={11} strokeWidth={1.8} />
          </button>
          <button
            className="tail-image-remove"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => deleteNode()}
            title="移除图片"
            aria-label="移除图片"
          >
            <Icon name="close" size={11} />
          </button>
        </>
      )}
    </NodeViewWrapper>
  );
}

// 段落-only + 图片块：StarterKit 保持段落-only 禁用配置，Image 扩展自定义属性，inline:false 块级。
export const TailImage = Image.extend({
  addAttributes() {
    return {
      ...this.parent?.(),
      attId: { default: null },
      pid: { default: null },
      uploading: { default: false },
      error: { default: null },
    };
  },
  addInputRules() {
    return [];
  },
  addNodeView() {
    return ReactNodeViewRenderer(TailImageView);
  },
}).configure({ inline: false });

export type TailEditor = Editor;

// 换文档：整份 editor state 重建（新 doc + 原插件表），顺带把 undo 历史清零。
// 直接 setContent 会把换文档压进 history，之后 Cmd+Z 能跨 Thread 回滚出别人的草稿，
// 再把串台内容存成另一个 Thread 的草稿。失败回退 setContent/clearContent，宁可留历史也别丢草稿。
export function swapDoc(ed: TailEditor, draft: Doc | undefined): void {
  try {
    const doc = draft ? ed.schema.nodeFromJSON(draft) : ed.schema.topNodeType.createAndFill();
    if (!doc) throw new Error("empty doc");
    ed.view.updateState(EditorState.create({ doc, plugins: ed.state.plugins }));
  } catch (e) {
    log.warn("input.swap_doc_failed", "编辑器文档重建失败，回退 setContent", e);
    if (draft) ed.commands.setContent(draft as unknown as Content, { emitUpdate: false });
    else ed.commands.clearContent();
  }
}

// 后端草稿装回编辑器：只认对象形 Doc；图片按 attId 重建远端 src（blob 丢弃），pid 重排防重撞。
// 文本段只留合法 marks：旧无 marks 草稿原样通过，未知/非法 mark 丢弃，免得装回时 schema 不认整档失败；
// 代码块只留纯文本（见 sanitizeCodeBlockMarks）；无实质内容回 undefined（=空文档）。
export function sanitizeLoadedDraft(raw: unknown, threadId: string): Doc | undefined {
  if (typeof raw !== "object" || raw === null) return undefined;
  const content = (raw as Doc).content;
  if (!Array.isArray(content)) return undefined;
  const kept: DocNode[] = [];
  for (const n of content as DocNode[]) {
    if (n?.type === "paragraph") {
      kept.push(sanitizeParagraphMarks(n));
    } else if (n?.type === "codeBlock") {
      kept.push(sanitizeCodeBlockMarks(n));
    } else if (n?.type === "image") {
      const attrs = (n.attrs ?? {}) as Record<string, unknown>;
      const attId = attrs.attId;
      if (typeof attId === "string" && attId !== "") {
        kept.push({
          ...n,
          attrs: {
            ...attrs,
            src: attachmentUrl(threadId, attId),
            pid: nextTailPid(),
            uploading: false,
            error: null,
          },
        });
      }
    }
  }
  const out: Doc = { type: "doc", content: kept };
  return hasBlocks(out) ? out : undefined;
}
