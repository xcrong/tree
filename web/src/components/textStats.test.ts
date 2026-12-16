import { describe, expect, test } from "bun:test";
import { TOKEN_WARN, countChars, estimateTokens, formatStats, isOverWarn } from "./textStats";

describe("countChars 字数口径", () => {
  test("空串 / 纯空白（换行、制表、全角空格）都算 0 字", () => {
    expect(countChars("")).toBe(0);
    expect(countChars("  \n\t\r\n\u3000")).toBe(0);
  });

  test("中文一字计 1，标点也计", () => {
    expect(countChars("你好，世界")).toBe(5);
  });

  test("英文按可见字符计，空白不算", () => {
    expect(countChars("hello world")).toBe(10);
  });

  test("中英混排两边都按字符累加", () => {
    expect(countChars("abc你好 xyz")).toBe(8);
  });

  test("emoji/代理对按 code point 算 1，不被 String.length 当成 2", () => {
    expect("😀".length).toBe(2);
    expect(countChars("😀")).toBe(1);
    expect(countChars("😀😀")).toBe(2);
  });
});

describe("estimateTokens 启发式估算", () => {
  test("空串 / 纯空白回 0", () => {
    expect(estimateTokens("")).toBe(0);
    expect(estimateTokens(" \n\t\u3000 ")).toBe(0);
  });

  test("纯中文：一字 1 token，全角标点同样按宽字符计", () => {
    expect(estimateTokens("你好世界")).toBe(4);
    expect(estimateTokens("你好，世界！")).toBe(6);
  });

  test("纯英文：4 字符 1 token，不足进位", () => {
    expect(estimateTokens("abcd")).toBe(1);
    expect(estimateTokens("abcde")).toBe(2);
    // 10 个可见字符 ÷ 4 进到 3
    expect(estimateTokens("hello world")).toBe(3);
  });

  test("中英混排：宽窄两路各自取整后相加", () => {
    // 3 个英文字符进位成 1 + 2 个汉字 = 3
    expect(estimateTokens("abc你好")).toBe(3);
    // 8 个英文字符 = 2 + 2 个汉字 = 4
    expect(estimateTokens("abcdefgh你好")).toBe(4);
  });

  test("emoji 走窄字符路：代理对算 1 个字符而非 2", () => {
    expect(estimateTokens("😀")).toBe(1);
    expect(estimateTokens("😀😀😀😀")).toBe(1);
    expect(estimateTokens("😀😀😀😀😀")).toBe(2);
  });

  test("换行/制表不进估算", () => {
    expect(estimateTokens("a\nb\tc")).toBe(1);
  });
});

describe("阈值与文案", () => {
  test("边界：正好阈值不算超，多 1 token 才超", () => {
    expect(TOKEN_WARN).toBe(4000);
    expect(isOverWarn(TOKEN_WARN)).toBe(false);
    expect(isOverWarn(TOKEN_WARN + 1)).toBe(true);
  });

  test("真实文本口径压线：4000 字=4000 token 不超，再加一字越线", () => {
    const atLine = "汉".repeat(TOKEN_WARN);
    expect(estimateTokens(atLine)).toBe(TOKEN_WARN);
    expect(isOverWarn(estimateTokens(atLine))).toBe(false);
    expect(isOverWarn(estimateTokens(atLine + "汉"))).toBe(true);
  });

  test("formatStats 输出「N 字 · 约 M tokens」", () => {
    expect(formatStats(0, 0)).toBe("0 字 · 约 0 tokens");
    expect(formatStats(12, 5)).toBe("12 字 · 约 5 tokens");
    expect(formatStats(countChars("你好世界"), estimateTokens("你好世界"))).toBe("4 字 · 约 4 tokens");
  });
});
