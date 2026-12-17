import { memo, useState, type ComponentPropsWithoutRef, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import rehypeKatex from "rehype-katex";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import "katex/dist/katex.min.css";
import { copyText } from "../utils/clipboard";
import { ZoomableImage } from "./ImageLightbox";
import remarkDisplayMath from "./remarkDisplayMath";

// markdown 渲染共用件：块流历史与流式尾块共用同一套链接口径与代码块复制按钮，
// 免得历史与流式各写一遍 components 后漂移。
// - a：外链一律新标签（noreferrer），避免点模型给出的链接把应用本身导航走；
//      站内附件类相对链接同样新开（无副作用，回退行为可接受）。
// - pre：包一层可复制的代码块：从子节点（code 元素文本）抽原文供复制，按钮只在块上 hover/focus 时显形。
//        抽文本走递归收集字符串子节点，不用 DOM 查询（流式重渲染时节点还没落稳）。

// react-markdown 注入的 hast node 不往下传（落到 DOM 上会报错），解构剔除。
type PreProps = Omit<ComponentPropsWithoutRef<"pre">, "node"> & { node?: unknown };

function collectText(node: ReactNode): string {
  if (node === null || node === undefined || typeof node === "boolean") return "";
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(collectText).join("");
  if (typeof node === "object" && "props" in (node as { props?: unknown })) {
    return collectText((node as { props?: { children?: ReactNode } }).props?.children);
  }
  return "";
}

function CodeBlock({ children, node: _node, ...rest }: PreProps) {
  const [copied, setCopied] = useState(false);
  const text = collectText(children).replace(/\n$/, "");
  return (
    <div className="code-block-wrap">
      <pre {...rest} tabIndex={0} role="region" aria-label="代码块">{children}</pre>
      <button
        type="button"
        className="code-copy-btn"
        aria-label={copied ? "已复制" : "复制代码"}
        title={copied ? "已复制" : "复制代码"}
        disabled={!text}
        onClick={() => {
          void copyText(text).then((ok) => {
            if (ok) {
              setCopied(true);
              window.setTimeout(() => setCopied(false), 1800);
            }
          });
        }}
      >
        {copied ? "已复制" : "复制"}
      </button>
    </div>
  );
}

type ImgProps = Omit<ComponentPropsWithoutRef<"img">, "node"> & { node?: unknown };

function MdImage({ node: _node, src, alt, title, ...rest }: ImgProps) {
  if (typeof src !== "string" || src === "") return null;
  return <ZoomableImage src={src} alt={alt ?? ""} title={title ?? undefined} {...rest} />;
}

// ReactMarkdown components 覆写：链接新标签；pre 走带复制按钮的代码块；img 点击放大查看原图。
export const markdownComponents: Components = {
  a(props) {
    const { node: _node, ...rest } = props;
    return <a {...rest} target="_blank" rel="noreferrer" />;
  },
  pre: CodeBlock,
  img: MdImage,
};

// 模块级常量而非内联数组：内联每次渲染新建引用，会击穿下游按引用比较的缓存。
const REMARK_PLUGINS = [remarkGfm, remarkMath, remarkDisplayMath];
// 数学公式：remark-math 认 `$…$`（行内）与 `$$…$$`（行间），rehype-katex 换成 KaTeX 排版；
// 单行 `$$…$$` 由 remarkDisplayMath 提成行间块（见该文件头）。
// 语法不合法时 rehype-katex 自己兜成带原文的 katex-error 节点，不抛错、不会白屏：
// 流式半截公式（`$\frac{1}{`）会短暂露红字原文，闭合后即转正排。
const REHYPE_PLUGINS = [rehypeKatex];

// 逐块按 source 值冻结：历史块即使随 messages 引用变化重渲染，source 未变即整棵跳过 remark 管线；
// 流式尾块 source 每帧在变，memo 不挡更新、只统一走这一入口。
export const MemoMarkdown = memo(
  function MemoMarkdown({ source }: { source: string }) {
    return (
      <ReactMarkdown
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={REHYPE_PLUGINS}
        components={markdownComponents}
      >
        {source}
      </ReactMarkdown>
    );
  },
  (prev, next) => prev.source === next.source,
);
