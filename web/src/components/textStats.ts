// 尾输入字数 / token 估算（纯逻辑：不碰 DOM/React/编辑器）：口径、阈值与文案都收在这里，
// 组件只负责把文档文本喂进来、把格式化结果画出去，边界靠 textStats.test.ts 锁住。
import { t } from "../i18n";

// 提示线（软提醒，不是硬限制）：后端 prompt 本就没有长度上限，这里只标"到这个量级该留意了"。
// 取 4000：按本模块口径约等于 4000 个汉字或 16000 个英文字符，即一篇长文 / 一大段日志的量级——
// 再往上首字延迟与单轮成本开始明显有感；日常一两句话离它很远，不会误报。
export const TOKEN_WARN = 4000;

// 窄字符（拉丁字母/数字/半角符号）折算密度：通行经验是 ~4 字符 ≈ 1 token。
const NARROW_CHARS_PER_TOKEN = 4;

// 宽字符 = 中日韩文字与全角标点。这些脚本在 BPE 词表里几乎一字一 token（生僻字甚至更多），
// 按 1 token/字 计：宁可略高估（提示早到）也不低估（该提醒时沉默）。
// 已知低估：emoji 落不进宽区、按窄字符 4 个算 1 token，实际 tokenizer 远高于此——估算不追这条路。
// 只圈实务上会打到的区段，不引任何分词库——这是估算，不是真 tokenizer。
const WIDE_CHAR =
  /[\u3000-\u303f\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uac00-\ud7af\uf900-\ufaff\uff00-\uff60\u{20000}-\u{2fa1f}]/u;

// 可见字符（按 code point 拆，空白一律剔除）：
// - Array.from 而不是 String.length：emoji/生僻字这类代理对算 1 个，不被当成 2；
// - 空白含换行/制表/全角空格（\s 覆盖）：字数只答"打了多少字"，
//   段落空行与缩进这类排版空白不该把数字顶上去。
function visibleChars(text: string): string[] {
  return Array.from(text).filter((ch) => !/\s/.test(ch));
}

// 字数：可见字符数，中文一字计 1，标点也计（与"打了多少字"的直觉同口径）。
export function countChars(text: string): number {
  return visibleChars(text).length;
}

// token 估算（启发式，明确不是真实分词）：
//   宽字符（中日韩/全角）每字 1 token + 其余可见字符每 4 字符 1 token（不足 4 个也进位）
// 依据：GPT/Claude 系 tokenizer 对中文大致 1 token ≈ 1–1.5 字、英文约 4 字符/token，
// 两路分别取整后相加即上面公式。
// 空白不计：英文空格本来就被 BPE 并进词里，4 字符/token 的经验值已隐含吸收它。
export function estimateTokens(text: string): number {
  const chars = visibleChars(text);
  let wide = 0;
  for (const ch of chars) {
    if (WIDE_CHAR.test(ch)) wide += 1;
  }
  return wide + Math.ceil((chars.length - wide) / NARROW_CHARS_PER_TOKEN);
}

// 超提示线：等于阈值仍算正常（阈值是"开始有感"的刻度，不是警戒线），超过才转色提示。
export function isOverWarn(tokens: number): boolean {
  return tokens > TOKEN_WARN;
}

// 展示文案「N 字 · 约 M tokens」：文案里的"约"就是估算声明——
// 数字出自上面的启发式，不承诺与真实计费 / 上下文口径一致。
export function formatStats(chars: number, tokens: number): string {
  return t("{chars} 字 · 约 {tokens} tokens", { chars, tokens });
}
