// 选区原文 -> 引用摘录（纯文本，尾输入卡片展示 + 落盘 QuoteInfo.text）：
// 发送时摘录与评论一起进 quote 块，模型侧由后端 QuotePromptText 逐行加 `> ` 前缀
// （历史侧引用卡片直接展示摘录原文，不再靠 markdown 解析）。
// 上限取法：引用是给追问划锚点，40 行/2000 字是一条追问能消费的上下文量级；
// 终端文本走 200 行/12000 字围栏是因为日志本身就是要保真的证据，两者用途不同故不共用上限。
// 行数上限数原文本行（头尾各半、中间省略一行，与 prepareTerminalText 的 100+1+100 同口径，
// 省略行额外占一行）；字符上限卡最终摘录串，截断后连省略行一起不超限。
import { t } from "../i18n";

export const QUOTE_MAX_LINES = 40;
export const QUOTE_MAX_CHARS = 2000;

export function quoteExcerpt(raw: string): string {
  const normalized = raw.replace(/\r\n?/g, "\n").trim();
  if (normalized === "") return "";
  let lines = normalized.split("\n");
  if (lines.length > QUOTE_MAX_LINES) {
    const half = Math.floor(QUOTE_MAX_LINES / 2);
    const omitted = lines.length - half * 2;
    lines = [...lines.slice(0, half), t("…（中间 {omitted} 行已省略）", { omitted }), ...lines.slice(-half)];
  }
  let excerpt = lines.join("\n");
  if (excerpt.length > QUOTE_MAX_CHARS) {
    const suffix = "\n" + t("…（引用过长，已截断）");
    let cut = excerpt.slice(0, Math.max(0, QUOTE_MAX_CHARS - suffix.length));
    // 截断点不能劈开代理对（emoji 等四字节字符），孤悬高代理直接丢掉那一码元。
    while (cut.length > 0) {
      const c = cut.charCodeAt(cut.length - 1);
      if (c >= 0xd800 && c <= 0xdbff) cut = cut.slice(0, -1);
      else break;
    }
    // trimEnd 掉截断点恰好落在的行尾空 \n/空格，免得后缀前冒出一行空白。
    excerpt = cut.trimEnd() + suffix;
  }
  return excerpt;
}

// label chip 的单行摘要上限（按码点计，避免劈开代理对；渲染宽度另有 CSS ellipsis 兜底）。
export const QUOTE_SNIPPET_MAX_CHARS = 120;

/** 引文单行摘要（引用 label chip 用）：取首个非空行，超长按码点截断加省略号。 */
export function quoteSnippet(text: string): string {
  const line = text.split(/\r?\n/).find((l) => l.trim() !== "") ?? "";
  const chars = Array.from(line.trim());
  if (chars.length <= QUOTE_SNIPPET_MAX_CHARS) return chars.join("");
  return chars.slice(0, QUOTE_SNIPPET_MAX_CHARS).join("") + "…";
}

/** 批注卡片引用片段展示：选区原文常以标点开头、含换行，卡片里压成单段并去首标点；
 *  超长按码点截断加省略号（不靠 CSS clamp 硬切词中，如「Rele」无省略号）。 */
export const COMMENT_EXCERPT_MAX_CHARS = 60;
export function commentExcerptDisplay(excerpt: string): string {
  const flat = excerpt.replace(/\s+/g, " ").trim().replace(/^[，。；：、,.!?！？;:\s]+/, "");
  const chars = Array.from(flat);
  if (chars.length <= COMMENT_EXCERPT_MAX_CHARS) return flat;
  return chars.slice(0, COMMENT_EXCERPT_MAX_CHARS).join("").trimEnd() + "…";
}
