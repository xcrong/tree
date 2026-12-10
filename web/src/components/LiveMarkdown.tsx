import { memo, useEffect, useRef } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import TreeCursor, { TreeGrove } from "./TreeCursor";
import GroveMotto from "./GroveMotto";

// 流式 markdown 预览补齐：只补渲染用串，不动原始累积串。
// remark 本来就容错半截 * / link，唯一会吞布局的是未闭合围栏，奇数个 ``` 就临时闭合一个。
export function normalizePartialMarkdown(raw: string): string {
  if (!raw) return raw;
  const n = (raw.match(/```/g) ?? []).length;
  if (n % 2 === 1) return `${raw}\n\`\`\`\n`;
  return raw;
}

// 流式尾块：thinking 纯文本 + 正文 markdown + tool 纯文本 + 光标。
// memo 按 string 浅比，已完成的历史不受它连带重解析（父重渲染时 props 不变即跳过）。
const LiveMarkdown = memo(function LiveMarkdown({
  text,
  thinking,
  tool,
}: {
  text: string;
  thinking: string;
  tool: string;
}) {
  const ref = useRef<HTMLDivElement>(null);

  // 贴底才跟随：用户上翻看历史时不抢滚动。
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const id = requestAnimationFrame(() => {
      const scroller = el.closest(".scroll");
      if (scroller) {
        const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
        if (gap > 160) return;
        el.scrollIntoView({ block: "end" });
      } else {
        el.scrollIntoView({ block: "end" });
      }
    });
    return () => cancelAnimationFrame(id);
  }, [text, thinking, tool]);

  return (
    <div className="live-plain" ref={ref}>
      {thinking !== "" && <pre className="live-thinking">{thinking}</pre>}
      {text !== "" && (
        <div className="md-body live-md">
          <ReactMarkdown remarkPlugins={[remarkGfm]}>{normalizePartialMarkdown(text)}</ReactMarkdown>
          <TreeCursor />
        </div>
      )}
      {text === "" && thinking === "" && (
        <div className="grove-waiting">
          <TreeGrove />
          <GroveMotto />
        </div>
      )}
      {tool !== "" && <pre className="live-tool">{tool}</pre>}
    </div>
  );
});

export default LiveMarkdown;
