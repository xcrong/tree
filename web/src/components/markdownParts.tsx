import { memo, useContext, useEffect, useRef, useState, createContext, type ComponentPropsWithoutRef, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import rehypeKatex from "rehype-katex";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import { copyText } from "../utils/clipboard";
import { parseWorkspacePath } from "../utils/pathLink";
import { ZoomableImage } from "./ImageLightbox";
import { HighlightedCode } from "./HighlightedCode";
import { useOpenFile, PathChip } from "./openFile";
import remarkDisplayMath from "./remarkDisplayMath";
import { useT } from "../i18n";
import streamStyles from "./stream.module.css";

// CommonMark 要求闭合 `**` 右侧非标点时才算 right-flanking；`**验证：**前端 lint` 里
// 闭合 `**` 左邻全角冒号、右邻汉字，于是整段落落成纯文本。只在 mdast text 节点上
// 补认这一处「标点收尾 + 紧邻正文」的粗体，code / inlineCode / math 是独立节点，天然跳过。
type MdNode = {
  type: string;
  value?: string;
  children?: MdNode[];
  position?: { start: { offset?: number }; end: { offset?: number } };
};

// 捕获组 1 为粗体正文：首字符非空白/星号、末字符为标点，闭合 `**` 后紧跟非空白非标点字符。
const CJK_TIGHT_STRONG = /(?<![\p{L}\p{N}*])\*\*([^\s*\n][^*\n]*?[\p{P}\p{S}])\*\*(?=[^\s\p{P}\p{S}])/gu;

function cjkEmphasisNodes(value: string): MdNode[] | null {
  const parts: MdNode[] = [];
  let cursor = 0;
  for (const match of value.matchAll(CJK_TIGHT_STRONG)) {
    const index = match.index;
    if (index > cursor) parts.push({ type: "text", value: value.slice(cursor, index) });
    parts.push({ type: "strong", children: [{ type: "text", value: match[1] }] });
    cursor = index + match[0].length;
  }
  if (cursor === 0) return null;
  if (cursor < value.length) parts.push({ type: "text", value: value.slice(cursor) });
  return parts;
}

function transformCjkEmphasis(node: MdNode, source: string): void {
  const kids = node.children;
  if (!kids) return;
  for (let i = 0; i < kids.length; i++) {
    const child = kids[i];
    if (child.type === "text" && typeof child.value === "string") {
      const start = child.position?.start.offset;
      const end = child.position?.end.offset;
      // 反斜杠转义/实体引用会让 mdast value 与源码不再逐字对应，交回 CommonMark 原判。
      const raw = typeof start === "number" && typeof end === "number" ? source.slice(start, end) : "";
      if (raw.length === child.value.length && !raw.includes("\\")) {
        const replacement = cjkEmphasisNodes(child.value);
        if (replacement) {
          kids.splice(i, 1, ...replacement);
          i += replacement.length - 1;
          continue;
        }
      }
    }
    transformCjkEmphasis(child, source);
  }
}

function remarkCjkEmphasis(): (tree: unknown, file: unknown) => void {
  return (tree: unknown, file: unknown): void => {
    const source = (file as { value?: unknown })?.value;
    transformCjkEmphasis(tree as MdNode, typeof source === "string" ? source : "");
  };
}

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
  // pre 内的 code 是代码块，不走行内路径 chip；上下文比 className 可靠（无语言标注的围栏块也没有 className）。
  return (
    <InPreContext.Provider value={true}>
      <CodeBlockBody {...rest}>{children}</CodeBlockBody>
    </InPreContext.Provider>
  );
}

const InPreContext = createContext(false);

function CodeBlockBody({ children, ...rest }: Omit<PreProps, "node">) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);
  // 流式块重渲染 / 切 Thread 时组件会卸载，定时器不清会向已卸载组件写状态。
  useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
  }, []);
  const text = collectText(children).replace(/\n$/, "");
  return (
    <div className={streamStyles.codeBlockWrap}>
      <pre {...rest} tabIndex={0} role="region" aria-label={t("代码块")}>{children}</pre>
      <button
        type="button"
        className={`${streamStyles.codeCopyBtn}${copied ? ` ${streamStyles.isOk}` : ""}`}
        aria-label={copied ? t("已复制") : t("复制代码")}
        title={copied ? t("已复制") : t("复制代码")}
        disabled={!text}
        onClick={() => {
          void copyText(text).then((ok) => {
            if (ok) {
              setCopied(true);
              if (timerRef.current !== null) window.clearTimeout(timerRef.current);
              timerRef.current = window.setTimeout(() => {
                timerRef.current = null;
                setCopied(false);
              }, 1800);
            }
          });
        }}
      >
        {copied ? t("已复制") : t("复制")}
      </button>
    </div>
  );
}

type CodeProps = Omit<ComponentPropsWithoutRef<"code">, "node"> & { node?: unknown };

// 行内 code 若是保守规则下的工作区相对路径或允许的绝对路径（可带 :行号）且 Provider 在场，渲染成可点 chip；
// 围栏代码块由 InPreContext 挡掉，改走高亮（HighlightedCode，加载前仍纯文本）。
function MdCode({ node: _node, children, ...rest }: CodeProps) {
  const open = useOpenFile();
  const inPre = useContext(InPreContext);
  const text = collectText(children);
  const link = inPre || open === null ? null : parseWorkspacePath(text);
  if (link && open !== null) {
    const label = link.line === undefined
      ? link.path
      : link.endLine !== undefined
        ? `${link.path}:${link.line}-${link.endLine}`
        : `${link.path}:${link.line}`;
    return <PathChip link={link} label={label} open={open} />;
  }
  if (inPre) return <HighlightedCode text={text} {...rest}>{children}</HighlightedCode>;
  return <code {...rest}>{children}</code>;
}

type ImgProps = Omit<ComponentPropsWithoutRef<"img">, "node"> & { node?: unknown };

function MdImage({ node: _node, src, alt, title, ...rest }: ImgProps) {
  if (typeof src !== "string" || src === "") return null;
  return <ZoomableImage src={src} alt={alt ?? ""} title={title ?? undefined} {...rest} />;
}

// react-markdown components 覆写：链接新标签；pre 走带复制按钮的代码块；img 点击放大查看原图；
// 行内 code 若是工作区路径则成可点 chip。
const markdownComponents: Components = {
  a(props) {
    const { node: _node, ...rest } = props;
    return <a {...rest} target="_blank" rel="noreferrer" />;
  },
  pre: CodeBlock,
  code: MdCode,
  img: MdImage,
};

// 模块级常量而非内联数组：内联每次渲染新建引用，会击穿下游按引用比较的缓存。
const REMARK_PLUGINS = [remarkGfm, remarkMath, remarkDisplayMath, remarkCjkEmphasis];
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
