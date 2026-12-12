import { useState, type ComponentPropsWithoutRef, type ReactNode } from "react";
import type { Components } from "react-markdown";
import { copyText } from "../utils/clipboard";

// markdown 渲染共用件：块流历史与流式尾块共用同一套链接口径与代码块复制按钮，
// 免得 5 处 ReactMarkdown 各写一遍 components 后漂移。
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
      <pre {...rest}>{children}</pre>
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

// ReactMarkdown components 覆写：链接新标签；pre 走带复制按钮的代码块。
export const markdownComponents: Components = {
  a(props) {
    const { node: _node, ...rest } = props;
    return <a {...rest} target="_blank" rel="noreferrer" />;
  },
  pre: CodeBlock,
};
