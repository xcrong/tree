import { describe, expect, test } from "bun:test";
import { normalizePartialMarkdown, splitStableMarkdown } from "./LiveMarkdown";

// 流式正文分段冻结的切点：只切在围栏外空行、且下一行不是缩进续行处。
// 以下围栏用例锁 CommonMark 口径——简单 toggle 曾把 ```js 行误认成闭合围栏，
// 在围栏内切开，tail 被吞进代码块（streaming 期整段错乱，completed 才恢复）。
describe("splitStableMarkdown", () => {
  test("空串与无可切空行：整串作 tail", () => {
    expect(splitStableMarkdown("")).toEqual(["", ""]);
    expect(splitStableMarkdown("只有一段\n没有空行")).toEqual(["", "只有一段\n没有空行"]);
  });

  test("普通段落：切在最后一个围栏外空行之后", () => {
    const raw = "第一段。\n\n第二段还在流式\n";
    expect(splitStableMarkdown(raw)).toEqual(["第一段。\n\n", "第二段还在流式\n"]);
  });

  test("围栏内的空行不切：代码块保持完整", () => {
    const raw = "```python\nx = 1\n\ny = 2\n```\n\n正文继续";
    expect(splitStableMarkdown(raw)).toEqual(["```python\nx = 1\n\ny = 2\n```\n\n", "正文继续"]);
  });

  test("带 info 的围栏行不是闭合围栏（不切进 fenced content）", () => {
    const raw = "```\ntext\n```js\n\nmore\n```\n\nTAIL";
    expect(splitStableMarkdown(raw)).toEqual(["```\ntext\n```js\n\nmore\n```\n\n", "TAIL"]);
  });

  test("四反引号外围栏内嵌三反引号块：内层围栏行不闭合外层", () => {
    const raw = "````md\n```js\ncode\n\nmore code\n```\n````\n\nTAIL";
    expect(splitStableMarkdown(raw)).toEqual(["````md\n```js\ncode\n\nmore code\n```\n````\n\n", "TAIL"]);
  });

  test("闭合围栏短于开围栏不闭合", () => {
    const raw = "````\n```\ncode\n\nmore\n````\n\nTAIL";
    expect(splitStableMarkdown(raw)).toEqual(["````\n```\ncode\n\nmore\n````\n\n", "TAIL"]);
  });

  test("波浪围栏内出现反引号围栏行不切开", () => {
    const raw = "~~~\n```\ncode\n\nmore\n~~~\n\nTAIL";
    expect(splitStableMarkdown(raw)).toEqual(["~~~\n```\ncode\n\nmore\n~~~\n\n", "TAIL"]);
  });

  test("未闭合围栏：切点停在围栏开始前的空行", () => {
    const raw = "段落。\n\n```code\n\n还没写完";
    expect(splitStableMarkdown(raw)).toEqual(["段落。\n\n", "```code\n\n还没写完"]);
  });

  test("缩进续行不断：列表项第二段不被切开", () => {
    const raw = "- 第一项\n\n  缩进的续行段落";
    expect(splitStableMarkdown(raw)).toEqual(["", raw]);
  });

  test("反引号 info 含反引号不是围栏：其后空行可切", () => {
    const raw = "```a`b 是行内代码\n\n后续段落";
    expect(splitStableMarkdown(raw)).toEqual(["```a`b 是行内代码\n\n", "后续段落"]);
  });
});

describe("normalizePartialMarkdown", () => {
  test("奇数围栏补闭合，偶数原样", () => {
    expect(normalizePartialMarkdown("```py\nx")).toBe("```py\nx\n```\n");
    expect(normalizePartialMarkdown("```py\nx\n```")).toBe("```py\nx\n```");
    expect(normalizePartialMarkdown("纯文本")).toBe("纯文本");
    expect(normalizePartialMarkdown("")).toBe("");
  });
});
