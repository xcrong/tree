import { memo, useEffect, useRef } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import TreeCursor, { TreeGrove } from "./TreeCursor";
import GroveMotto from "./GroveMotto";
import { hasVisibleContent } from "../utils/visible";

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
  // 用户上翻即松手：之前只看 gap<=160 就跟随，用户在底下想翻到第一章，
  // 滚轮刚滚起一点（gap 比如 50）下一帧 delta 又给拽回到底，根本翻不上去。
  // 这里加 hold：只要检测到用户往上滚就停跟，直到用户自己回到距底 80 内才恢复。
  const holdRef = useRef(false);
  const lastTopRef = useRef<number | null>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const scroller = el.closest(".scroll") as HTMLElement | null;
    if (!scroller) return;
    lastTopRef.current = scroller.scrollTop;
    const onScroll = () => {
      const top = scroller.scrollTop;
      const last = lastTopRef.current;
      lastTopRef.current = top;
      if (last === null) return;
      if (top < last - 5) {
        holdRef.current = true;
        return;
      }
      const gap = scroller.scrollHeight - top - scroller.clientHeight;
      if (gap <= 80) holdRef.current = false;
    };
    const onWheel = (e: WheelEvent) => {
      if (e.deltaY < 0) holdRef.current = true;
    };
    scroller.addEventListener("scroll", onScroll, { passive: true });
    scroller.addEventListener("wheel", onWheel, { passive: true });
    return () => {
      scroller.removeEventListener("scroll", onScroll);
      scroller.removeEventListener("wheel", onWheel);
    };
  }, []);

  // 贴底才跟随：用户上翻看历史时不抢滚动（hold 由上面的 scroll/wheel 接管）。
  // 直接顶 scroller 到底，不用 scrollIntoView（后者受 scroll-margin-bottom:40vh 影响会抖）。
  useEffect(() => {
    if (holdRef.current) return;
    const el = ref.current;
    if (!el) return;
    const id = requestAnimationFrame(() => {
      if (holdRef.current) return;
      const scroller = el.closest(".scroll");
      if (scroller) {
        const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
        if (gap > 160) return;
        scroller.scrollTop = scroller.scrollHeight;
      } else {
        el.scrollIntoView({ block: "end" });
      }
    });
    return () => cancelAnimationFrame(id);
  }, [text, thinking, tool]);

  // 空位按可见字符判：前导空白（换行/空格）先到时仍算空等位，
  // 小树林不提前换成单棵光标（见 utils/visible）。
  const hasText = hasVisibleContent(text);
  const hasThinking = hasVisibleContent(thinking);
  const hasTool = hasVisibleContent(tool);

  return (
    <div className="live-plain" ref={ref}>
      {hasThinking && <pre className="live-thinking">{thinking}</pre>}
      {hasText && (
        <div className="md-body live-md">
          <ReactMarkdown remarkPlugins={[remarkGfm]}>{normalizePartialMarkdown(text)}</ReactMarkdown>
          <TreeCursor />
        </div>
      )}
      {!hasText && !hasThinking && (
        <div className="grove-waiting">
          <TreeGrove />
          <GroveMotto />
        </div>
      )}
      {hasTool && <pre className="live-tool">{tool}</pre>}
    </div>
  );
});

export default LiveMarkdown;
