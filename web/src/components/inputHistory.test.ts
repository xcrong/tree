import { describe, expect, test } from "bun:test";
import { InputHistory, textToDoc } from "./inputHistory";

const MAIN_CASE = "[webxtract.taekim.dev](http://webxtract.taekim.dev) 看看这个是否适合作为一个文本提取程序？";

describe("InputHistory", () => {
  test("cap 截断：超上限从最旧丢，默认上限 30", () => {
    const h = new InputHistory(3);
    h.push("t1", "a");
    h.push("t1", "b");
    h.push("t1", "c");
    h.push("t1", "d");
    expect(h.list("t1")).toEqual(["b", "c", "d"]);

    const def = new InputHistory();
    for (let i = 0; i < 31; i++) def.push("t1", `m${i}`);
    expect(def.list("t1").length).toBe(30);
    expect(def.list("t1")[0]).toBe("m1");
    expect(def.list("t1")[29]).toBe("m30");
  });

  test("连续重复不入栈，非连续重复照常入栈", () => {
    const h = new InputHistory();
    h.push("t1", "同一句");
    h.push("t1", "同一句");
    h.push("t1", "同一句");
    expect(h.list("t1")).toEqual(["同一句"]);
    h.push("t1", "另一句");
    h.push("t1", "同一句");
    expect(h.list("t1")).toEqual(["同一句", "另一句", "同一句"]);
  });

  test("不同 thread 隔离，未知 thread 回空列表", () => {
    const h = new InputHistory();
    h.push("t1", "甲");
    h.push("t2", "乙");
    expect(h.list("t1")).toEqual(["甲"]);
    expect(h.list("t2")).toEqual(["乙"]);
    expect(h.list("不存在")).toEqual([]);
    // 跨 thread 的同句不算连续重复。
    h.push("t2", "甲");
    expect(h.list("t2")).toEqual(["乙", "甲"]);
  });

  test("空串/纯空白不入栈", () => {
    const h = new InputHistory();
    h.push("t1", "");
    h.push("t1", "   ");
    h.push("t1", "\n\t \n");
    expect(h.list("t1")).toEqual([]);
  });

  test("list 按时间升序，末位最新", () => {
    const h = new InputHistory();
    h.push("t1", "第一");
    h.push("t1", "第二");
    h.push("t1", "第三");
    expect(h.list("t1")).toEqual(["第一", "第二", "第三"]);
  });

  test("clear 只清指定 thread，清不存在的 thread 不报错", () => {
    const h = new InputHistory();
    h.push("t1", "甲");
    h.push("t2", "乙");
    h.clear("t1");
    expect(h.list("t1")).toEqual([]);
    expect(h.list("t2")).toEqual(["乙"]);
    h.clear("不存在");
    expect(h.list("t2")).toEqual(["乙"]);
  });
});

describe("textToDoc", () => {
  test("纯文本单段", () => {
    expect(textToDoc("hello")).toEqual({
      type: "doc",
      content: [{ type: "paragraph", content: [{ type: "text", text: "hello" }] }],
    });
  });

  test("多行 → hardBreak 交替，无 text 节点带换行", () => {
    expect(textToDoc("a\nb\nc")).toEqual({
      type: "doc",
      content: [
        {
          type: "paragraph",
          content: [
            { type: "text", text: "a" },
            { type: "hardBreak" },
            { type: "text", text: "b" },
            { type: "hardBreak" },
            { type: "text", text: "c" },
          ],
        },
      ],
    });
  });

  test("含围栏代码 → codeBlock 夹在段落之间", () => {
    expect(textToDoc("前言\n```\nx\n```\n后记")).toEqual({
      type: "doc",
      content: [
        { type: "paragraph", content: [{ type: "text", text: "前言" }] },
        { type: "codeBlock", content: [{ type: "text", text: "x" }] },
        { type: "paragraph", content: [{ type: "text", text: "后记" }] },
      ],
    });
  });

  test("空串 → 单空段落", () => {
    expect(textToDoc("")).toEqual({ type: "doc", content: [{ type: "paragraph" }] });
  });

  test("含 ``` 行的 4 反引号围栏还原成单个 codeBlock", () => {
    expect(textToDoc("````\nline1\n```\nline3\n````")).toEqual({
      type: "doc",
      content: [{ type: "codeBlock", content: [{ type: "text", text: "line1\n```\nline3" }] }],
    });
  });

  test("行内标记还原成 paragraph 的 marks（含 link attrs.href）", () => {
    expect(textToDoc(MAIN_CASE)).toEqual({
      type: "doc",
      content: [
        {
          type: "paragraph",
          content: [
            { type: "text", text: "webxtract.taekim.dev", marks: [{ type: "link", attrs: { href: "http://webxtract.taekim.dev" } }] },
            { type: "text", text: " 看看这个是否适合作为一个文本提取程序？" },
          ],
        },
      ],
    });
    expect(textToDoc("**粗** *斜* ~~删~~ `x`").content?.[0].content).toEqual([
      { type: "text", text: "粗", marks: [{ type: "bold" }] },
      { type: "text", text: " " },
      { type: "text", text: "斜", marks: [{ type: "italic" }] },
      { type: "text", text: " " },
      { type: "text", text: "删", marks: [{ type: "strike" }] },
      { type: "text", text: " " },
      { type: "text", text: "x", marks: [{ type: "code" }] },
    ]);
  });
});
