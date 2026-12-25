import type { PromptQuote } from "../api/client";

// 引用块（尾输入里的「引用前文 + 评论」特殊块）的形态转换（纯函数，不碰 React/TipTap）：
// TipTap 节点 attrs 平铺成 9 个字符串（草稿 JSON 直接存、装回校验简单），
// 提交时转成 PromptBlock{kind:"quote"}，模型侧文本由后端 QuotePromptText 生成（此处只给判空/召回用）。

export const QUOTE_NODE = "quote";

interface QuoteNodeAttrs extends Record<string, unknown> {
  text: string;
  comment: string;
  seg: string;
  block: string;
  lead: string;
  tail: string;
  prefix: string;
  suffix: string;
  commentId: string;
}

const str = (v: unknown): string => (typeof v === "string" ? v : "");

/** PromptQuote → 节点 attrs（插入编辑器时用）。 */
export function quoteNodeAttrs(q: PromptQuote): QuoteNodeAttrs {
  const a = q.anchor ?? {};
  return {
    text: q.text,
    comment: q.comment,
    seg: str(a.seg),
    block: str(a.block),
    lead: str(a.lead),
    tail: str(a.tail),
    prefix: str(a.prefix),
    suffix: str(a.suffix),
    commentId: str(q.commentId),
  };
}

/** 节点 attrs → PromptQuote（提交/序列化用）；引文或评论为空回 null（脏块不发出去）。 */
export function quoteAttrsToPrompt(attrs: Record<string, unknown> | undefined): PromptQuote | null {
  const text = str(attrs?.text).trim();
  const comment = str(attrs?.comment).trim();
  if (text === "" || comment === "") return null;
  const anchor = {
    ...(str(attrs?.seg) ? { seg: str(attrs?.seg) } : {}),
    ...(str(attrs?.block) ? { block: str(attrs?.block) } : {}),
    ...(str(attrs?.lead) ? { lead: str(attrs?.lead) } : {}),
    ...(str(attrs?.tail) ? { tail: str(attrs?.tail) } : {}),
    ...(str(attrs?.prefix) ? { prefix: str(attrs?.prefix) } : {}),
    ...(str(attrs?.suffix) ? { suffix: str(attrs?.suffix) } : {}),
  };
  return {
    text,
    comment,
    ...(str(attrs?.commentId) ? { commentId: str(attrs?.commentId) } : {}),
    ...(Object.keys(anchor).length > 0 ? { anchor } : {}),
  };
}

/**
 * 引用块的纯文本形态（判空/回落用）：与后端 domain.QuotePromptText 同口径——
 * 引文逐行 `> ` 前缀（空行留 `>`），空行后接评论。仅用于「块是否为空」与文本回落，
 * 真正发给模型的文本由后端生成，两边不必逐字一致（截断口径也不同）。
 */
export function quotePromptText(q: PromptQuote): string {
  const lines = q.text.replace(/\r\n?/g, "\n").split("\n");
  const quoted = lines.map((l) => (l.trim() === "" ? ">" : `> ${l}`)).join("\n");
  return `${quoted}\n\n${q.comment}`;
}

/** 草稿装回时的节点 attrs 规整：只留字符串字段，引文/评论为空的块丢弃（返回 null）。 */
export function sanitizeQuoteAttrs(attrs: unknown): QuoteNodeAttrs | null {
  if (typeof attrs !== "object" || attrs === null) return null;
  const r = attrs as Record<string, unknown>;
  const prompt = quoteAttrsToPrompt(r);
  if (!prompt) return null;
  return quoteNodeAttrs(prompt);
}
