import { describe, expect, test } from "bun:test";
import { splitUserParts } from "./BlockPieces";

describe("splitUserParts 围栏配对", () => {
  // 回归：闭合曾硬编码成「正好 3 个反引号」，粘贴含 ``` 行的代码时（序列化按内容退化
  // 成 4 个反引号）会被内容里那行提前闭合，整段碎成 代码/正文/代码 三段。
  test("```` 围栏内的 ``` 行不提前闭合", () => {
    expect(splitUserParts("````\nline1\n```\nline3\n````")).toEqual([{ t: "code", text: "line1\n```\nline3" }]);
  });

  test("``` 围栏照常闭合，语言标注不被当成内容", () => {
    expect(splitUserParts("```js\nconst a = 1;\n```")).toEqual([{ t: "code", text: "const a = 1;" }]);
  });

  test("围栏前后的文本各自成段", () => {
    expect(splitUserParts("前言\n```\nx\n```\n后记")).toEqual([
      { t: "text", text: "前言" },
      { t: "code", text: "x" },
      { t: "text", text: "后记" },
    ]);
  });

  test("未闭合围栏整段按代码（含那条短于开启围栏的闭合尝试）", () => {
    expect(splitUserParts("````\na\n```")).toEqual([{ t: "code", text: "a\n```" }]);
    expect(splitUserParts("```\nabc")).toEqual([{ t: "code", text: "abc" }]);
  });

  test("行内反引号不是围栏", () => {
    expect(splitUserParts("a ``` b")).toEqual([{ t: "text", text: "a ``` b" }]);
  });

  test("空围栏被丢弃，纯文本按空行分片", () => {
    expect(splitUserParts("```\n\n```")).toEqual([]);
    expect(splitUserParts("a\n\nb")).toEqual([
      { t: "text", text: "a" },
      { t: "text", text: "b" },
    ]);
  });
});
