import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { blockToPromptText } from "./tailDrafts";
import { textToDoc } from "./inputHistory";
import { UserTextBlock } from "./BlockPieces";
import { parseUserInline, splitUserParts, type InlineNode } from "./userParts";

const MAIN_CASE = "[webxtract.taekim.dev](http://webxtract.taekim.dev) 看看这个是否适合作为一个文本提取程序？";

// 把节点树压成纯文本，便于断言「没有残留字面定界符」与树形结构并存。
function flatten(nodes: InlineNode[]): string {
  return nodes
    .map((n) => (n.t === "text" || n.t === "code" ? n.text : flatten(n.children)))
    .join("");
}

describe("parseUserInline 行内语法", () => {
  // 回归主案：提交侧把粘贴链接序列化成 [label](href)，历史侧此前当纯文本直出。
  test("回归主案：主色带链接解析成 link + 后续文本，无字面 [ / ](", () => {
    const nodes = parseUserInline(MAIN_CASE);
    expect(nodes).toEqual([
      { t: "link", href: "http://webxtract.taekim.dev", children: [{ t: "text", text: "webxtract.taekim.dev" }] },
      { t: "text", text: " 看看这个是否适合作为一个文本提取程序？" },
    ]);
    expect(flatten(nodes)).toBe("webxtract.taekim.dev 看看这个是否适合作为一个文本提取程序？");
    expect(nodes.some((n) => n.t === "text" && n.text.includes("["))).toBe(false);
  });

  test("bold / italic / strike / code 单标记", () => {
    expect(parseUserInline("**粗**")).toEqual([{ t: "strong", children: [{ t: "text", text: "粗" }] }]);
    expect(parseUserInline("*斜*")).toEqual([{ t: "em", children: [{ t: "text", text: "斜" }] }]);
    expect(parseUserInline("~~删~~")).toEqual([{ t: "strike", children: [{ t: "text", text: "删" }] }]);
    expect(parseUserInline("`code`")).toEqual([{ t: "code", text: "code" }]);
    // inlineText 对含反引号的代码文本用双反引号 + 两端空格，解析时剥掉配对空格还原原文。
    expect(parseUserInline("`` a`b ``")).toEqual([{ t: "code", text: "a`b" }]);
    expect(parseUserInline("`` `x` ``")).toEqual([{ t: "code", text: "`x`" }]);
    expect(parseUserInline("` b`")).toEqual([{ t: "code", text: " b" }]);
    expect(parseUserInline("`b `")).toEqual([{ t: "code", text: "b " }]);
  });

  test("嵌套：strong+em、link 内含 marks、strike 包 strong+em", () => {
    expect(parseUserInline("***x***")).toEqual([
      { t: "em", children: [{ t: "strong", children: [{ t: "text", text: "x" }] }] },
    ]);
    expect(parseUserInline("[**b**](u)")).toEqual([
      { t: "link", href: "u", children: [{ t: "strong", children: [{ t: "text", text: "b" }] }] },
    ]);
    expect(parseUserInline("[~~***全***~~](https://x)")).toEqual([
      {
        t: "link",
        href: "https://x",
        children: [
          { t: "strike", children: [{ t: "em", children: [{ t: "strong", children: [{ t: "text", text: "全" }] }] }] },
        ],
      },
    ]);
    expect(parseUserInline("[`x`](https://x)")).toEqual([
      { t: "link", href: "https://x", children: [{ t: "code", text: "x" }] },
    ]);
  });

  test("href 支持一层配对括号且不含空白", () => {
    expect(parseUserInline("[wiki](https://en.wikipedia.org/wiki/Foo_(bar))")).toEqual([
      {
        t: "link",
        href: "https://en.wikipedia.org/wiki/Foo_(bar)",
        children: [{ t: "text", text: "wiki" }],
      },
    ]);
    expect(parseUserInline("[x](https://a.com/b c)")).toEqual([{ t: "text", text: "[x](https://a.com/b c)" }]);
  });

  test("字面保留：未配对定界符、夹字星号、块级 markdown 一律不成结构", () => {
    for (const s of ["未配对 *", "**未闭合", "a*b*c", "2*3*4", "# 标题", "- 列表", "> 引用", "---"]) {
      expect(parseUserInline(s)).toEqual([{ t: "text", text: s }]);
    }
  });

  test("危险 scheme 不当链接，整段退化为纯文本", () => {
    for (const s of ["[click](javascript:alert(1))", "[click](data:text/html,x)", "[click](javascript&#58;alert(1))"]) {
      const nodes = parseUserInline(s);
      expect(nodes).toEqual([{ t: "text", text: s }]);
    }
  });

  test("空白提到定界符外的序列化形态可还原", () => {
    expect(parseUserInline("a **b** c")).toEqual([
      { t: "text", text: "a " },
      { t: "strong", children: [{ t: "text", text: "b" }] },
      { t: "text", text: " c" },
    ]);
    expect(parseUserInline(" [**b**](https://x)")).toEqual([
      { t: "text", text: " " },
      { t: "link", href: "https://x", children: [{ t: "strong", children: [{ t: "text", text: "b" }] }] },
    ]);
  });

  test("相邻同定界符游程：删除线跨粗体词 / 粗体跨斜体词不吐字面定界符", () => {
    // inlineText 给每段文字各自包定界符，mark 范围跨过另一种 mark 时两段定界符紧挨：
    // strike 覆盖含粗体词的整句 → ~~请把~~ + ~~**旧接口**~~ + ~~删掉~~；整游程吞闭合会吃掉后一段的开定界符。
    expect(parseUserInline("~~请把~~~~**旧接口**~~~~删掉~~")).toEqual([
      { t: "strike", children: [{ t: "text", text: "请把" }] },
      { t: "strike", children: [{ t: "strong", children: [{ t: "text", text: "旧接口" }] }] },
      { t: "strike", children: [{ t: "text", text: "删掉" }] },
    ]);
    // bold 覆盖含斜体词的整句 → **a** + ***b*** + **c** 拼成 **a*****b*****c**
    expect(parseUserInline("**a*****b*****c**")).toEqual([
      { t: "strong", children: [{ t: "text", text: "a" }] },
      { t: "em", children: [{ t: "strong", children: [{ t: "text", text: "b" }] }] },
      { t: "strong", children: [{ t: "text", text: "c" }] },
    ]);
    // 相邻两段同 mark（两段粗体并列）
    expect(parseUserInline("**a****b**")).toEqual([
      { t: "strong", children: [{ t: "text", text: "a" }] },
      { t: "strong", children: [{ t: "text", text: "b" }] },
    ]);
  });
});

describe("textToDoc ↔ blockToPromptText 往返", () => {
  const samples = [
    MAIN_CASE,
    "**粗** *斜* ~~删~~ `code`",
    "`` a`b `` 和 `` `x` ``",
    "[~~***全***~~](https://x)",
    "[`x`](https://x) 和 [**b**](https://x)",
    "[ **b**](https://x) 和 [**b** ](https://x)",
    "~~请把~~~~**旧接口**~~~~删掉~~",
    "**a*****b*****c**",
    "**a****b**",
    "a **b** c  [[未闭合]",
    "a*b*c 2*3*4 # 标题 - 列表 > 引用",
    "[click](javascript:alert(1))",
    "第一行\n第二行",
  ];
  for (const s of samples) {
    test(`逐字一致：${s.slice(0, 36)}`, () => {
      const doc = textToDoc(s);
      expect(doc.content?.length).toBe(1);
      expect(blockToPromptText(doc.content![0])).toBe(s);
    });
  }
});

describe("UserTextBlock 渲染", () => {
  const render = (text: string): string => renderToStaticMarkup(React.createElement(UserTextBlock, { text }));

  // SSR 不跑 useEffect，故无需 DOM stub；此案锁定「发送后色带露出 markdown 原文」的回归。
  test("回归主案：输出安全外链，不露字面 [label](", () => {
    const html = render(MAIN_CASE);
    expect(html).toContain('<a href="http://webxtract.taekim.dev" target="_blank" rel="noreferrer">webxtract.taekim.dev</a>');
    expect(html).not.toContain("[webxtract.taekim.dev]");
    expect(html).toContain('class="user-para"');
  });

  test("行内 marks 走语义标签，围栏仍走 .user-code", () => {
    const html = render("**粗** *斜* ~~删~~ `x`\n\n```\ncode\n```");
    expect(html).toContain("<strong>粗</strong>");
    expect(html).toContain("<em>斜</em>");
    expect(html).toContain("<del>删</del>");
    expect(html).toContain("<code>x</code>");
    expect(html).toContain('class="user-code"');
    expect(html).not.toContain("**粗**");
  });

  test("块级 markdown 与危险 scheme 保持字面文本", () => {
    const html = render("# 标题\n\n- 列表\n\n[click](javascript:alert(1))");
    expect(html).not.toContain("<h1>");
    expect(html).not.toContain("<ul>");
    expect(html).not.toContain("<a ");
    expect(html).toContain("# 标题");
    expect(html).toContain("[click](javascript:alert(1))");
  });
});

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
