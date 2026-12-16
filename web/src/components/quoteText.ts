// 选区原文 -> GFM blockquote 引用文本（纯函数，尾输入里整段进一个段落）：
// 发送时 paragraphText 原样带出 `> ...` 行，历史侧 MemoMarkdown 天然渲染成引用块。
// 上限取法：引用是给追问划锚点，40 行/2000 字是一条追问能消费的上下文量级；
// 终端文本走 200 行/12000 字围栏是因为日志本身就是要保真的证据，两者用途不同故不共用上限。
// 行数上限数原文本行（头尾各半、中间省略一行，与 prepareTerminalText 的 100+1+100 同口径，
// 省略行额外占一行）；字符上限卡最终引用串，截断后连省略行一起不超限。
export const QUOTE_MAX_LINES = 40;
export const QUOTE_MAX_CHARS = 2000;

export function quoteText(raw: string): string {
  const normalized = raw.replace(/\r\n?/g, "\n").trim();
  if (normalized === "") return "";
  let lines = normalized.split("\n");
  if (lines.length > QUOTE_MAX_LINES) {
    const half = Math.floor(QUOTE_MAX_LINES / 2);
    const omitted = lines.length - half * 2;
    lines = [...lines.slice(0, half), `…（中间 ${omitted} 行已省略）`, ...lines.slice(-half)];
  }
  // 空行（纯空白行同理）只留 `>`：引用内保留换行结构，且每行都以 `>` 开头、截断后仍是合法 blockquote。
  let quoted = lines.map((l) => (l.trim() === "" ? ">" : `> ${l}`)).join("\n");
  if (quoted.length > QUOTE_MAX_CHARS) {
    const suffix = "\n> …（引用过长，已截断）";
    let cut = quoted.slice(0, Math.max(0, QUOTE_MAX_CHARS - suffix.length));
    // 截断点不能劈开代理对（emoji 等四字节字符），孤悬高代理直接丢掉那一码元。
    while (cut.length > 0) {
      const c = cut.charCodeAt(cut.length - 1);
      if (c >= 0xd800 && c <= 0xdbff) cut = cut.slice(0, -1);
      else break;
    }
    // trimEnd 掉截断点恰好落在的行尾空 \n/空格，免得后缀前冒出一行没 `>` 前缀的空行。
    quoted = cut.trimEnd() + suffix;
  }
  return quoted;
}
