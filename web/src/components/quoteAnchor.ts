import type { QuoteAnchor } from "../types";
import streamStyles from "./stream.module.css";

// 引用锚的采集与定位（纯 DOM 逻辑，无 React）：
// - 采集：选区 Range + 源块容器 → {seg, block, lead, tail, prefix, suffix}；文本全部在采集端去除空白后存，
//   因为选区 toString() 与容器 textContent 的换行/缩进口径本就不同（跨块选区尤甚），去空白后两边才可比。
// - 定位：历史渲染后按锚找源文 → Range（供 CSS Custom Highlight 用）；找不到返回 null 由调用方放弃高亮
//   （引用卡片照常显示，高亮只是增益）。
// 不存 DOM 偏移：markdown/KaTeX 渲染器换版、代码块复制按钮等都会让文本偏移整体漂移，文本内容不会。

// 长选区首尾各取的原文片段上限（去空白后）。
const ANCHOR_EDGE_MAX = 120;
// 选区短于该长度时 lead 存全文、tail 留空（高亮终点=lead 尾），避免首尾片段重叠难对位。
const ANCHOR_SHORT_MAX = ANCHOR_EDGE_MAX * 2;
// 选区前后上下文上限（消歧同块内多次同文命中）。
const ANCHOR_CTX_MAX = 32;

// 可引用容器（助手正文 / 用户发言）：与 SelectionQuote 的可选范围同一份口径。
export const QUOTE_HOST_SELECTOR = `.${streamStyles.mdBody}, .${streamStyles.userText}`;
// 容器里不属于正文的文本：按钮文字、KaTeX 的 MathML 副本（aria 用，视觉上不显示但 textContent 有）。
const SKIP_TEXT_SELECTOR = "button, .katex-mathml";
const SAFE_KEY = /^[A-Za-z0-9_-]+$/;

/** 采集选区锚：host 为选区所在的正文容器（.md-body / .user-text），无有效选区回 undefined。 */
export function captureQuoteAnchor(range: Range, host: Element): QuoteAnchor | undefined {
  const segEl = host.closest(`.${streamStyles.seg}`);
  const seg = segEl?.id?.startsWith("seg-") ? segEl.id.slice("seg-".length) : "";
  const block = host.getAttribute("data-block") ?? "";
  // 采集与定位必须走同一套「去空白 + 跳过按钮/MathML」的归一化文本，否则选区跨代码块时
  // 选区串里带着复制按钮的「复制」二字，而定位侧的 haystack 没有它，直接对不上（高亮丢失）。
  const { norm, segs } = buildNormMap(host);
  if (norm === "") return undefined;
  let selected = "";
  let firstIdx = -1;
  let lastEnd = -1;
  for (const s of segs) {
    const slice = nodeSliceInRange(range, s.node);
    if (!slice) continue;
    const piece = s.node.data.slice(slice.from, slice.to).replace(/\s+/g, "");
    if (piece === "") continue;
    const start = s.start + s.node.data.slice(0, slice.from).replace(/\s+/g, "").length;
    if (firstIdx < 0) firstIdx = start;
    lastEnd = start + piece.length;
    selected += piece;
  }
  if (firstIdx < 0 || selected === "") return undefined;
  const prefix = norm.slice(Math.max(0, firstIdx - ANCHOR_CTX_MAX), firstIdx);
  const suffix = norm.slice(lastEnd, lastEnd + ANCHOR_CTX_MAX);
  const long = selected.length > ANCHOR_SHORT_MAX;
  return {
    ...(SAFE_KEY.test(seg) ? { seg } : {}),
    ...(SAFE_KEY.test(block) ? { block } : {}),
    lead: long ? selected.slice(0, ANCHOR_EDGE_MAX) : selected,
    ...(long ? { tail: selected.slice(-ANCHOR_EDGE_MAX) } : {}),
    ...(prefix ? { prefix } : {}),
    ...(suffix ? { suffix } : {}),
  };
}

// 文本节点落在选区内的那一半开区间 [from,to)（不在选区内回 null）。
// 边界求解依赖 comparePoint 的单调三态（DOM 规范：-1 选区前 / 0 选区内**含起止边界** / 1 选区后），
// 导出成纯函数是为了能用模拟 cmp 锁定边界语义（DOM 里没法构造出所有组合）。
export function sliceInRange(len: number, cmp: (offset: number) => number): { from: number; to: number } | null {
  const startCmp = cmp(0);
  if (startCmp > 0) return null; // 整节点在选区之后
  const endCmp = cmp(len);
  if (endCmp < 0) return null; // 整节点在选区之前
  // 起点：第一个不为 -1 的偏移（选区起点落在本节点内部时）。
  let from = 0;
  if (startCmp < 0) {
    let lo = 0;
    let hi = len;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (cmp(mid) < 0) lo = mid + 1;
      else hi = mid;
    }
    from = lo;
  }
  // 终点：第一个返回 1 的偏移是 end+1 —— 选区终点边界本身仍返回 0，
  // 所以排他终边 = 该偏移 - 1（不减就会把选区外后一个字也吞进来）。
  let to = len;
  if (endCmp > 0) {
    let lo = 0;
    let hi = len;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (cmp(mid) > 0) hi = mid;
      else lo = mid + 1;
    }
    to = lo - 1;
  }
  return to > from ? { from, to } : null;
}

function nodeSliceInRange(range: Range, node: Text): { from: number; to: number } | null {
  return sliceInRange(node.data.length, (off) => range.comparePoint(node, off));
}

// 归一化文本的分段索引：每段记一个 Text 节点在归一化文本里的起点与长度（不在每字符上挂对象，
// 长消息的映射表保持 O(文本节点数)）。
type NormSeg = { node: Text; start: number; len: number };

function buildNormMap(host: Element): { norm: string; segs: NormSeg[] } {
  const segs: NormSeg[] = [];
  let norm = "";
  const walker = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const t = n as Text;
    if (t.parentElement?.closest(SKIP_TEXT_SELECTOR)) continue;
    const stripped = t.data.replace(/\s+/g, "");
    if (stripped === "") continue;
    segs.push({ node: t, start: norm.length, len: stripped.length });
    norm += stripped;
  }
  return { norm, segs };
}

// 归一化下标 → DOM（Text 节点 + 原文偏移）；跨节点时节点原文里要按同样规则跳空白。
function normPosToDom(segs: NormSeg[], idx: number): { node: Text; offset: number } | null {
  let lo = 0;
  let hi = segs.length - 1;
  let hit = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const s = segs[mid];
    if (idx < s.start) hi = mid - 1;
    else if (idx >= s.start + s.len) lo = mid + 1;
    else {
      hit = mid;
      break;
    }
  }
  if (hit < 0) return null;
  const s = segs[hit];
  const data = s.node.data;
  let seen = -1;
  for (let i = 0; i < data.length; i++) {
    if (/\s/.test(data[i])) continue;
    seen++;
    if (seen === idx - s.start) return { node: s.node, offset: i };
  }
  return null;
}

// 同块内同文多次命中：按「候选起点前是否贴 prefix、候选终点后是否接 suffix」打分择优，
// 分数相同时取最早命中。终点候选对长选区（带 tail）要把 lead 之后的每个 tail 命中都列出来，
// 由 suffix 决定取哪个 —— 只取第一个会把区内重复内容的引文截短。
function pickSpan(norm: string, anchor: QuoteAnchor): { start: number; end: number } | null {
  const lead = anchor.lead ?? "";
  if (lead === "") return null;
  const tail = anchor.tail ?? "";
  const prefix = anchor.prefix ?? "";
  const suffix = anchor.suffix ?? "";
  const before = (i: number) => (prefix !== "" && norm.slice(Math.max(0, i - prefix.length), i).endsWith(prefix) ? 2 : 0);
  const after = (i: number) => (suffix !== "" && norm.slice(i, i + suffix.length).startsWith(suffix) ? 2 : 0);
  let best: { start: number; end: number } | null = null;
  let bestScore = -1;
  for (let i = norm.indexOf(lead), n = 0; i >= 0 && n < 32; i = norm.indexOf(lead, i + 1), n++) {
    const ends: number[] = [];
    if (tail !== "") {
      for (let j = norm.indexOf(tail, i + lead.length), m = 0; j >= 0 && m < 8; j = norm.indexOf(tail, j + 1), m++) {
        ends.push(j + tail.length);
      }
    }
    // 长选区的 tail 在本候选后一个都没命中（内容被改写/截断）：降级成只亮 lead，扣 1 分让有 tail 的候选占先。
    const degraded = tail !== "" && ends.length === 0;
    if (ends.length === 0) ends.push(i + lead.length);
    for (const end of ends) {
      const score = before(i) + after(end) - (degraded ? 1 : 0);
      if (score > bestScore) {
        bestScore = score;
        best = { start: i, end };
      }
    }
  }
  return best;
}

// 在单个正文容器内定位锚 → Range（未命中回 null）。
function resolveQuoteRange(host: Element, anchor: QuoteAnchor): Range | null {
  const { norm, segs } = buildNormMap(host);
  if (norm === "") return null;
  const span = pickSpan(norm, anchor);
  if (!span) return null;
  const a = normPosToDom(segs, span.start);
  const b = normPosToDom(segs, span.end - 1);
  if (!a || !b) return null;
  const r = document.createRange();
  r.setStart(a.node, a.offset);
  r.setEnd(b.node, b.offset + 1);
  return r;
}

// 在整篇历史里定位锚：先按 block 精确定位源块，未命中回退段内全部正文容器（块 key 未命中或容器切分不同时兜底）。
export function resolveAnchorRange(root: ParentNode, anchor: QuoteAnchor): Range | null {
  const seg = anchor.seg ?? "";
  let scope: ParentNode = root;
  if (seg !== "") {
    // 带 seg 就必须在本段内命中：段已被压缩/删除时不跨段瞎猜（会亮到别人的原话上）。
    const segEl = SAFE_KEY.test(seg) ? root.querySelector(`#seg-${seg}`) : null;
    if (!segEl) return null;
    scope = segEl;
  }
  // seg 为空（源段没有 #seg- id）时 scope 就是整篇历史：靠 block/prefix/suffix 消歧，能亮则亮。
  const hosts: Element[] = [];
  const block = anchor.block ?? "";
  if (SAFE_KEY.test(block)) {
    const hit = scope.querySelector(`[data-block="${block}"]`);
    if (hit) hosts.push(hit);
  }
  for (const el of Array.from(scope.querySelectorAll(QUOTE_HOST_SELECTOR))) {
    if (!hosts.includes(el)) hosts.push(el);
  }
  for (const h of hosts) {
    const r = resolveQuoteRange(h, anchor);
    if (r) return r;
  }
  return null;
}

// CSS Custom Highlight API：不动 React 管理的 DOM（surroundContents 包裹会被 reconciliation 打回）。
// 不支持的浏览器降级为不高亮，卡片展示不受影响。
const SRC_HIGHLIGHT = "tree-quote-src";
const PENDING_HIGHLIGHT = "tree-quote-pending";
const COMMENT_SRC_HIGHLIGHT = "tree-comment-src";
const COMMENT_ACTIVE_HIGHLIGHT = "tree-comment-active";
const COMMENT_RESOLVED_HIGHLIGHT = "tree-comment-resolved";

export type RevealResult = "ok" | "pending" | "missing";

function supportsCssHighlights(): boolean {
  return typeof CSS !== "undefined" && "highlights" in CSS && typeof Highlight !== "undefined";
}

/**
 * 历史侧引用 label 点击回源：把锚当场定位成 Range 并把源文滚到视口中央（Word 式「点标记回源」）。
 * 定位不到（段被压缩/文本被改写/块未挂载）回 false，调用方退化为原地展开引文兜底。
 */
export function revealQuoteSource(anchor: QuoteAnchor | undefined): boolean {
  if (!anchor?.lead) return false;
  const range = resolveAnchorRange(document, anchor);
  if (!range) return false;
  scrollRangeIntoView(range);
  return true;
}

function scrollRangeIntoView(range: Range): void {
  const node = range.startContainer;
  const el = node.nodeType === Node.ELEMENT_NODE ? (node as Element) : node.parentElement;
  el?.scrollIntoView({ block: "center", behavior: "smooth" });
}

/**
 * 边注卡片点回源：锚已挂载即精确定位并滚入视口返回 "ok"；
 * 源段被窗口化卸载时先滚 #seg-<seg> 壳进视口触发挂载，返回 "pending"（调用方在 win.revision 变化后重试）；
 * 段不存在或已挂载但对不上原文返回 "missing"。
 */
export function revealCommentSource(anchor: QuoteAnchor | undefined): RevealResult {
  if (!anchor?.lead) return "missing";
  const range = resolveAnchorRange(document, anchor);
  if (range) {
    scrollRangeIntoView(range);
    return "ok";
  }
  const seg = anchor.seg ?? "";
  if (seg && SAFE_KEY.test(seg)) {
    const segEl = document.getElementById(`seg-${seg}`);
    if (segEl) {
      if (segEl.getAttribute("data-seg-mounted") !== "1") {
        segEl.scrollIntoView({ block: "center", behavior: "smooth" });
        return "pending";
      }
      return "missing";
    }
  }
  return "missing";
}

/** 重算历史侧全部引用源文高亮（每次 messages 变化/切 Thread 调一次，全量重建避免残留）。 */
export function applyQuoteHighlights(root: ParentNode, anchors: QuoteAnchor[]): void {
  if (!supportsCssHighlights()) return;
  const ranges: Range[] = [];
  for (const a of anchors) {
    const r = resolveAnchorRange(root, a);
    if (r) ranges.push(r);
  }
  if (ranges.length === 0) {
    CSS.highlights.delete(SRC_HIGHLIGHT);
    return;
  }
  CSS.highlights.set(SRC_HIGHLIGHT, new Highlight(...ranges));
}

// 只清历史侧源文高亮：即时高亮（PENDING）的生命周期归 SelectionQuote 独占，
// 这里连它一起删会让「面板开着时新消息落地」把蓝色即时高亮擦掉且不再补回。
export function clearQuoteSourceHighlights(): void {
  if (!supportsCssHighlights()) return;
  CSS.highlights.delete(SRC_HIGHLIGHT);
}

/** 评论面板打开期间的即时高亮（选区还在时立刻可见）；传 null 清掉。 */
export function setPendingQuoteHighlight(range: Range | null): void {
  if (!supportsCssHighlights()) return;
  if (!range) {
    CSS.highlights.delete(PENDING_HIGHLIGHT);
    return;
  }
  CSS.highlights.set(PENDING_HIGHLIGHT, new Highlight(range));
}

/**
 * 边注评论源文高亮：active（正在看）/ open（未解决）/ resolved（已解决）三档；
 * resolved 仍保留一档弱标记——点已解决只降级不消失，否则源文上再也看不出曾被评论过。
 */
export type CommentHighlightState = "open" | "active" | "resolved";

export function setCommentHighlights(
  entries: readonly { anchor: QuoteAnchor; state: CommentHighlightState }[],
): void {
  if (!supportsCssHighlights()) return;
  const buckets: Record<CommentHighlightState, Range[]> = { open: [], active: [], resolved: [] };
  for (const e of entries) {
    if (!e.anchor.lead) continue;
    const r = resolveAnchorRange(document, e.anchor);
    if (r) buckets[e.state].push(r);
  }
  const put = (name: string, ranges: Range[]) => {
    if (ranges.length > 0) CSS.highlights.set(name, new Highlight(...ranges));
    else CSS.highlights.delete(name);
  };
  put(COMMENT_SRC_HIGHLIGHT, buckets.open);
  put(COMMENT_ACTIVE_HIGHLIGHT, buckets.active);
  put(COMMENT_RESOLVED_HIGHLIGHT, buckets.resolved);
}

export function clearCommentHighlights(): void {
  if (!supportsCssHighlights()) return;
  CSS.highlights.delete(COMMENT_SRC_HIGHLIGHT);
  CSS.highlights.delete(COMMENT_ACTIVE_HIGHLIGHT);
  CSS.highlights.delete(COMMENT_RESOLVED_HIGHLIGHT);
}
