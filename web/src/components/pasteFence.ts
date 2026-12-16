// 大段纯文本粘贴围栏（纯逻辑，不碰 DOM/React）：阈值与围栏长度是文本决策，
// 抽到编辑器之外才能用 bun test 锁定行数/字符数边界与围栏退化规则。
// 6 行以下仍放普通段落：短文本手工排版（加粗/链接/斜杠）比代码框更自然；
// 800 字符以下单段仍可读：再短就围栏只会把一句话关进灰盒里徒增噪音。
export const PASTE_FENCE_MIN_LINES = 6;
export const PASTE_FENCE_MIN_CHARS = 800;

// 剪贴板文本来源不一（CRLF/CR/LF 混杂）：先统一换行再算行数/字符数/围栏，
// 免得 \r 在编辑器 text 节点里留成不可见字符、或让行数多算一截。
export function normalizePasteText(text: string): string {
  return text.replace(/\r\n?/g, "\n");
}

// 大段文本才值得落代码块：行数或字符数任一达阈值即围栏。
// 纯空白一律不围栏（空白没有可读内容，围栏只会生成空灰盒）；
// 尾随换行不算一行（剪贴板常带尾换行，算上会把 5 行文本误判成 6 行）。
export function shouldFencePaste(text: string): boolean {
  const normalized = normalizePasteText(text);
  if (normalized.trim() === "") return false;
  // 剪贴板常带尾随换行，它不算内容：行数与字符数都按去尾换行后的文本判，
  // 否则「5 行 + 尾换行」「799 字符 + 尾换行」会被行数/字符数分支各误判一次。
  const body = normalized.replace(/\n+$/, "");
  if (body.length >= PASTE_FENCE_MIN_CHARS) return true;
  return body.split("\n").length >= PASTE_FENCE_MIN_LINES;
}

// 围栏必须比内容里行首的反引号游程更长，否则内容中一行 ``` 会提前闭合外层围栏、
// 后半段裸奔成正文。行首按 trimStart 计：CommonMark 允许围栏行带 ≤3 空格缩进，
// 且历史侧 BlockPieces 的 backtickRun 也是 trim 后判——两边口径必须一致，否则
// 序列化给出 4 反引号、渲染侧仍按 3 个闭合，围栏照样碎。
export function fenceFor(text: string): string {
  const normalized = normalizePasteText(text);
  let maxRun = 0;
  for (const line of normalized.split("\n")) {
    const match = /^`+/.exec(line.trimStart());
    if (match) maxRun = Math.max(maxRun, match[0].length);
  }
  return "`".repeat(Math.max(3, maxRun + 1));
}

// 代码块 → 提交 markdown：围栏按内容退化（见 fenceFor），结尾换行先归一，
// 免得原文尾部的空行在围栏里多出一截空白行。空内容保留围栏骨架
// （```\n\n```）以便该纯函数形态可预测，判空由上层 blockToPromptText 负责。
export function codeBlockToMarkdown(text: string, language?: string | null): string {
  const normalized = normalizePasteText(text).replace(/\n+$/, "");
  const fence = fenceFor(normalized);
  return `${fence}${language ?? ""}\n${normalized}\n${fence}`;
}
