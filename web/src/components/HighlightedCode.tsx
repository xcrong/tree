import { useEffect, useState, type ComponentPropsWithoutRef } from "react";
import { CODE_PLAIN_COLOR, highlightCode, languageOfClass, type HighlightLine } from "./codeHighlight";

type CodeProps = Omit<ComponentPropsWithoutRef<"code">, "node"> & { node?: unknown };

// 一行 token 的渲染：正文色 token（空白、未命中角色的标识符）不包 span、直接出文本，
// 于是它继承所在容器自己的颜色——围栏块是正文色，diff 的增删行是增删色。
// 围栏块 / diff 行 / 工具代码正文三处高亮面共用这一处，span 口径不各写一份。
export function HighlightedTokens({ tokens }: { tokens: HighlightLine }) {
  return (
    <>
      {tokens.map((token, i) =>
        token.color === undefined || token.color === CODE_PLAIN_COLOR ? (
          token.text
        ) : (
          <span key={i} style={{ color: token.color }}>
            {token.text}
          </span>
        ),
      )}
    </>
  );
}

// 围栏代码块高亮：Shiki 引擎与语法异步加载（首次用到某语言才拉对应 chunk），加载完成前保持纯文本，
// 之后整体换成按行着色的 span。children 原样透传给未着色分支——上层 CodeBlockBody 靠它抽复制文本。
export function HighlightedCode({ text, children, ...rest }: CodeProps & { text: string }) {
  const lines = useHighlightedLines(text, languageOfClass(rest.className));
  if (lines === undefined) return <code {...rest}>{children}</code>;
  return (
    <code {...rest}>
      {lines.map((line, i) => (
        <span key={i}>
          <HighlightedTokens tokens={line} />
          {i === lines.length - 1 ? null : "\n"}
        </span>
      ))}
    </code>
  );
}

type Colored = { readonly code: string; readonly language: string; readonly lines: readonly HighlightLine[] };

// 着色 hook：任何代码面（围栏块 / diff 两侧 / 工具代码正文）都经它拿按行 token。
// 语言为 undefined 或 code 为空不着色；加载/着色失败保持 undefined，调用方回落纯文本。
export function useHighlightedLines(code: string, language: string | undefined): readonly HighlightLine[] | undefined {
  const [colored, setColored] = useState<Colored>();
  useEffect(() => {
    if (language === undefined || code === "") return;
    let live = true;
    highlightCode(code, language).then(
      (lines) => {
        // 着色期间代码又长了（流式尾块每帧刷新）：旧结果按 code/language 比对自然作废。
        if (live && lines !== null) setColored({ code, language, lines });
      },
      () => {
        // 加载或着色失败保持纯文本；loadShiki 已清掉失败缓存的 promise，下次用到再试。
      },
    );
    return () => {
      live = false;
    };
  }, [code, language]);
  return colored !== undefined && colored.code === code && colored.language === language ? colored.lines : undefined;
}
