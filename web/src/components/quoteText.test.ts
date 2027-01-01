import { describe, expect, test } from "bun:test";
import { commentExcerptDisplay, QUOTE_MAX_CHARS, QUOTE_MAX_LINES, quoteExcerpt } from "./quoteText";

// 摘录是纯文本：逐行原样（不加 `>` 前缀，前缀化在 Go QuotePromptText 做）。
describe("quoteExcerpt 基础格式", () => {
  test("单行原样保留", () => {
    expect(quoteExcerpt("引用这一句")).toBe("引用这一句");
  });

  test("多行保留换行结构（含空行）", () => {
    expect(quoteExcerpt("第一行\n第二行\n\n第四行")).toBe("第一行\n第二行\n\n第四行");
  });

  test("行内缩进保留", () => {
    expect(quoteExcerpt("a\n   \n  缩进")).toBe("a\n   \n  缩进");
  });

  test("\\r\\n 与单独 \\r 都归一成 \\n", () => {
    expect(quoteExcerpt("a\r\nb\rc\n")).toBe("a\nb\nc");
  });

  test("去首尾空白（首行缩进与尾随空行一并去掉）", () => {
    expect(quoteExcerpt(" \n  开头 \n中间\n结尾  \n\n")).toBe("开头 \n中间\n结尾");
  });

  test("空 / 纯空白输入回空串", () => {
    expect(quoteExcerpt("")).toBe("");
    expect(quoteExcerpt("  \n\t \r\n ")).toBe("");
  });

  test("上限常量具名导出", () => {
    expect(QUOTE_MAX_LINES).toBe(40);
    expect(QUOTE_MAX_CHARS).toBe(2000);
  });
});

describe("quoteExcerpt 截断", () => {
  test("超行数：头尾各半保留（各 20 行）、中间一行省略提示", () => {
    const raw = Array.from({ length: 100 }, (_, i) => `第${i + 1}行`).join("\n");
    const lines = quoteExcerpt(raw).split("\n");
    // 40 行源行上限 + 1 行省略行（与 prepareTerminalText 的 100+1+100 同口径）
    expect(lines).toHaveLength(41);
    expect(lines[0]).toBe("第1行");
    expect(lines[19]).toBe("第20行");
    expect(lines[20]).toBe("…（中间 60 行已省略）");
    expect(lines[21]).toBe("第81行");
    expect(lines[40]).toBe("第100行");
  });

  test("恰好上限行数不截断", () => {
    const raw = Array.from({ length: QUOTE_MAX_LINES }, (_, i) => `l${i + 1}`).join("\n");
    const out = quoteExcerpt(raw);
    expect(out.split("\n")).toHaveLength(QUOTE_MAX_LINES);
    expect(out).not.toContain("已省略");
  });

  test("超字符：单行截断到上限内并留省略标记", () => {
    const out = quoteExcerpt("a".repeat(5000));
    expect(out.length).toBeLessThanOrEqual(QUOTE_MAX_CHARS);
    expect(out.startsWith("aaaa")).toBe(true);
    expect(out.endsWith("\n…（引用过长，已截断）")).toBe(true);
  });

  test("超字符：多行截断后无未加内容的空行残留", () => {
    const raw = Array.from({ length: 30 }, (_, i) => `第${i + 1}行`.repeat(20)).join("\n");
    const out = quoteExcerpt(raw);
    expect(out.length).toBeLessThanOrEqual(QUOTE_MAX_CHARS);
    expect(out).toContain("已截断");
  });

  test("行数与字符同时超限：最终不超字符上限", () => {
    const raw = Array.from({ length: 100 }, (_, i) => `第${i + 1}行`.repeat(20)).join("\n");
    const out = quoteExcerpt(raw);
    expect(out.length).toBeLessThanOrEqual(QUOTE_MAX_CHARS);
  });

  test("截断点落在 emoji 高代理上时不劈开代理对", () => {
    const suffix = "\n…（引用过长，已截断）";
    // 令截断边界恰好切到某 emoji 的高代理上：保留部分以孤悬高代理结尾。
    const cutBudget = QUOTE_MAX_CHARS - suffix.length; // excerpt 中保留的码元数
    const lead = cutBudget - 1; // 去掉 emoji 高代理占的 1 码元
    const out = quoteExcerpt("a".repeat(lead) + "😀".repeat(10));
    expect(out.length).toBeLessThanOrEqual(QUOTE_MAX_CHARS);
    // 无孤悬代理对（高代理后不是低代理或结尾）
    expect(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])/.test(out)).toBe(false);
    expect(out).toContain("已截断");
  });
});

describe("commentExcerptDisplay 卡片引用片段", () => {
  test("去首标点、压空白", () => {
    expect(commentExcerptDisplay("，跑完它会核对 Release 产物")).toBe("跑完它会核对 Release 产物");
    expect(commentExcerptDisplay("第一行\n  第二行")).toBe("第一行 第二行");
  });
  test("超长截断带省略号、不硬切无标记", () => {
    const out = commentExcerptDisplay("字".repeat(100));
    expect(out.endsWith("…")).toBe(true);
    expect(Array.from(out)).toHaveLength(61);
  });
});
