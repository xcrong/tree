import { describe, expect, test } from "bun:test";
import { splitUserParts } from "./BlockPieces";
import {
  PASTE_FENCE_MIN_CHARS,
  PASTE_FENCE_MIN_LINES,
  codeBlockToMarkdown,
  fenceFor,
  shouldFencePaste,
} from "./pasteFence";

const lines = (n: number, sep = "\n") => Array.from({ length: n }, (_, i) => `第${i + 1}行`).join(sep);

describe("shouldFencePaste 阈值", () => {
  test("阈值常量钉死：6 行 / 800 字符", () => {
    expect(PASTE_FENCE_MIN_LINES).toBe(6);
    expect(PASTE_FENCE_MIN_CHARS).toBe(800);
  });

  test("5 行不围栏、6 行围栏", () => {
    expect(shouldFencePaste(lines(5))).toBe(false);
    expect(shouldFencePaste(lines(6))).toBe(true);
  });

  test("799 字符单行不围栏、800 字符单行围栏", () => {
    expect(shouldFencePaste("x".repeat(799))).toBe(false);
    expect(shouldFencePaste("x".repeat(800))).toBe(true);
  });

  test("空串与纯空白不围栏（哪怕字符数/行数达阈值）", () => {
    expect(shouldFencePaste("")).toBe(false);
    expect(shouldFencePaste("   \n\t  ")).toBe(false);
    expect(shouldFencePaste(" ".repeat(900))).toBe(false);
    expect(shouldFencePaste("\n".repeat(10))).toBe(false);
  });

  // 剪贴板文本常带尾换行：5 行正文 + 尾换行仍是 5 行，不该被空尾段推过阈值。
  test("尾随换行不算一行", () => {
    expect(shouldFencePaste(lines(5) + "\n")).toBe(false);
    expect(shouldFencePaste(lines(6) + "\n")).toBe(true);
  });

  // 字符数分支同理：尾换行不是内容，799 字符 + 尾换行不该越线。
  test("尾随换行不计入字符数", () => {
    expect(shouldFencePaste("x".repeat(799) + "\n")).toBe(false);
    expect(shouldFencePaste("x".repeat(799) + "\r\n")).toBe(false);
    expect(shouldFencePaste("x".repeat(800) + "\n")).toBe(true);
  });

  test("CRLF/CR 统一换行后计数", () => {
    expect(shouldFencePaste(lines(5, "\r\n"))).toBe(false);
    expect(shouldFencePaste(lines(6, "\r\n"))).toBe(true);
    expect(shouldFencePaste(lines(6, "\r"))).toBe(true);
  });
});

describe("fenceFor 围栏退化", () => {
  test("普通文本 3 个反引号", () => {
    expect(fenceFor("hello\nworld")).toBe("```");
    expect(fenceFor("")).toBe("```");
  });

  test("内容含一行三反引号时退化到 4 个", () => {
    expect(fenceFor("before\n```\nafter")).toBe("````");
  });

  test("内容行首五个反引号时退化到 6 个", () => {
    expect(fenceFor("`````js\ncode")).toBe("``````");
  });

  // 只有行首游程会构成围栏行；行内反引号不影响外层围栏长度。
  test("行内反引号不退化围栏", () => {
    expect(fenceFor("a ``` b ````` c")).toBe("```");
  });

  test("CRLF 文本同样按行首游程退化", () => {
    expect(fenceFor("a\r\n```\r\nb")).toBe("````");
  });

  // 渲染侧（BlockPieces.backtickRun）按 trim 后判围栏行，CommonMark 也允许围栏带 ≤3 空格缩进：
  // 序列化若只认列 0，缩进围栏行会被渲染侧当成闭合围栏，围栏照样提前结束。
  test("行首带空格的围栏行同样参与退化", () => {
    expect(fenceFor("a\n  ```\nb")).toBe("````");
    expect(fenceFor("a\n `````\nb")).toBe("``````");
  });

  test("缩进围栏的内容经序列化后被历史侧切成单个代码块（往返一致）", () => {
    const md = codeBlockToMarkdown("a\n  ```\nb");
    expect(splitUserParts(md)).toEqual([{ t: "code", text: "a\n  ```\nb" }]);
  });
});

describe("codeBlockToMarkdown", () => {
  test("常规两行", () => {
    expect(codeBlockToMarkdown("a\nb")).toBe("```\na\nb\n```");
  });

  test("带 language 才拼语言后缀，null/undefined 不拼", () => {
    expect(codeBlockToMarkdown("x = 1", "js")).toBe("```js\nx = 1\n```");
    expect(codeBlockToMarkdown("x = 1", null)).toBe("```\nx = 1\n```");
    expect(codeBlockToMarkdown("x = 1")).toBe("```\nx = 1\n```");
  });

  test("结尾多余换行归一，不多出空行", () => {
    expect(codeBlockToMarkdown("a\n\n\n")).toBe("```\na\n```");
  });

  test("空内容钉死为围栏骨架", () => {
    expect(codeBlockToMarkdown("")).toBe("```\n\n```");
  });

  test("内容自带三反引号行时外层用四反引号，未提前闭合", () => {
    expect(codeBlockToMarkdown("```\ncode\n```")).toBe("````\n```\ncode\n```\n````");
  });

  test("CRLF 归一成 LF 后再拼围栏", () => {
    expect(codeBlockToMarkdown("a\r\nb\r\n")).toBe("```\na\nb\n```");
  });
});
