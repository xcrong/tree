import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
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

// 流式正文分段冻结用的切点：只切在「围栏外 + 空行 + 下一行不是缩进续行」处。
// head 因此能独立成块（围栏已闭合、不会切进列表项续行），tail 从头独立解析也不会被错认续行。
// 返回 [稳定前缀, 流式尾段]；无可切点时前缀为空、整串仍走每帧重解析。
// 围栏按 CommonMark 口径跟踪（字符+长度+闭合无 info）：简单 toggle 会把
// fenced content 里的 ```js 行误认成闭合围栏，在围栏内切开导致 tail 被吞进代码块。
export function splitStableMarkdown(raw: string): [string, string] {
  if (!raw) return ["", ""];
  let fenceChar = "";
  let fenceLen = 0;
  let cut = 0;
  let prevBlankOutside = false;
  let pos = 0;
  // indexOf 逐行扫描（不 split 建数组）：每帧仍是对原文的线性扫描，只是不做 markdown 解析——
  // 重解析只降在 tail（最后一个块），head 走 StableMarkdown 值比较冻结。
  while (pos <= raw.length) {
    const nl = raw.indexOf("\n", pos);
    const lineEnd = nl === -1 ? raw.length : nl;
    const nextPos = nl === -1 ? raw.length + 1 : nl + 1;
    // 本行行首 ≤3 空格/Tab 后是连续的 ` 或 ~？
    let i = pos;
    let indent = 0;
    while (i < lineEnd && (raw[i] === " " || raw[i] === "\t") && indent < 4) {
      i++;
      indent++;
    }
    let fenceRun = 0;
    const ch = i < lineEnd ? raw[i] : "";
    if (indent <= 3 && (ch === "`" || ch === "~")) {
      let j = i;
      while (j < lineEnd && raw[j] === ch) {
        j++;
        fenceRun++;
      }
      if (fenceRun >= 3) {
        const rest = raw.slice(j, lineEnd);
        if (!fenceChar) {
          // 开围栏：反引号围栏的 info 不能含反引号（含则只是行内代码起头，不是围栏）。
          if (!(ch === "`" && rest.includes("`"))) {
            fenceChar = ch;
            fenceLen = fenceRun;
          }
        } else if (ch === fenceChar && fenceRun >= fenceLen && rest.trim() === "") {
          // 闭合围栏：同字符、长度不小于开围栏、且无 info（带 info 的是 fenced content 本身）。
          fenceChar = "";
          fenceLen = 0;
        }
      }
    }
    const isBlank = raw.slice(pos, lineEnd).trim() === "";
    // 切点落在「上一行是围栏外空行」之后的行首：本行若是 ≥2 空白缩进的续行则跳过本切点。
    if (prevBlankOutside && pos > 0) {
      let k = pos;
      let ws = 0;
      while (k < lineEnd && (raw[k] === " " || raw[k] === "\t")) {
        k++;
        ws++;
      }
      if (!(ws >= 2 && k < lineEnd)) cut = pos;
    }
    prevBlankOutside = isBlank && !fenceChar;
    if (nl === -1) break;
    pos = nextPos;
  }
  if (cut <= 0) return ["", raw];
  return [raw.slice(0, cut), raw.slice(cut)];
}

// 冻住的前缀：source 值不变（字符串按值比）就整棵跳过，不重解析。
// markdown 重解析只降在 tail（最后一个块）；找切点的线性扫描仍是 O(n)，但远便宜于解析。
const StableMarkdown = memo(function StableMarkdown({ source }: { source: string }) {
  return <ReactMarkdown remarkPlugins={[remarkGfm]}>{source}</ReactMarkdown>;
});

// 流式尾块：thinking 纯文本 + 正文 markdown + tool 纯文本 + 光标。
// memo 按 string 浅比，已完成的历史不受它连带重解析（父重渲染时 props 不变即跳过）。
const LiveMarkdown = memo(function LiveMarkdown({
  text,
  summary,
  thinking,
  tool,
}: {
  text: string;
  summary: string;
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
  // 用 useLayoutEffect 而非 useEffect+rAF：DOM 变更后、paint 前同帧修 scrollTop，
  // 否则内容先画出来、滚动晚一帧补，肉眼看就是每帧"顶一下再回弹"。
  // 直接顶 scroller 到底，不用 scrollIntoView（后者受 scroll-margin-bottom:40vh 影响会抖）。
  useLayoutEffect(() => {
    if (holdRef.current) return;
    const el = ref.current;
    if (!el) return;
    const scroller = el.closest(".scroll");
    if (!scroller) {
      el.scrollIntoView({ block: "end" });
      return;
    }
    const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    if (gap > 160) return;
    scroller.scrollTop = scroller.scrollHeight;
  }, [text, thinking, summary, tool]);

  // 空位按可见字符判：前导空白（换行/空格）先到时仍算空等位，
  // 小树林不提前换成单棵光标（见 utils/visible）。
  const hasText = hasVisibleContent(text);
  const hasThinking = hasVisibleContent(thinking);
  const hasSummary = hasVisibleContent(summary);
  const hasTool = hasVisibleContent(tool);
  // 正文按块边界切两段：前缀冻住（memo 值比较命中即零重解析），只有尾段每帧走 markdown。
  const [head, tail] = useMemo(() => splitStableMarkdown(text), [text]);

  // 等首字的小树林（一行林 + 格言）：首字一到不立刻卸载——约 50px 高度一帧塌掉是明显的"咯噔"。
  // 先淡出、同帧把高度过渡收到 0，过渡跑完（320ms）再卸载，林下方内容随收缩平滑上移。
  const anyOut = hasText || hasThinking || hasSummary;
  const [showGrove, setShowGrove] = useState(() => !anyOut);
  useEffect(() => {
    if (!anyOut) {
      setShowGrove(true);
      return;
    }
    const id = setTimeout(() => setShowGrove(false), 320);
    return () => clearTimeout(id);
  }, [anyOut]);

  return (
    <div className="live-plain" ref={ref}>
      {/* 摘要与 completed 后历史同形态（单条思考折叠卡）：同类名渲染使原子交接无高度跳变。
          responses 摘要在 turn 末尾才一次性到达、随即被全量历史接管，展开 pre 只会先撑高再塌下。 */}
      {hasSummary && (
        <details className="live-summary reasoning-block">
          <summary className="reasoning-head">思考</summary>
          <pre className="reasoning-body">{summary}</pre>
        </details>
      )}
      {hasThinking && <pre className="live-thinking">{thinking}</pre>}
      {hasText && (
        <div className="md-body live-md">
          {head !== "" && <StableMarkdown source={head} />}
          <ReactMarkdown remarkPlugins={[remarkGfm]}>{normalizePartialMarkdown(tail)}</ReactMarkdown>
          <TreeCursor />
        </div>
      )}
      {showGrove && (
        <div className={`grove-waiting${anyOut ? " leaving" : ""}`}>
          <TreeGrove />
          <GroveMotto />
        </div>
      )}
      {hasTool && <pre className="live-tool">{tool}</pre>}
    </div>
  );
});

export default LiveMarkdown;
