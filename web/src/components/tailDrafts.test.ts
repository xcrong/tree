import { describe, expect, test } from "bun:test";
import { ApiError } from "../api/client";
import { TailDraftStore, appendTextNodes, blockToPromptText, codeBlockText, createSequencedSaver, hasBlocks, isThreadGoneError, paragraphText, sanitizeCodeBlockMarks, sanitizeDocMarks, sanitizeParagraphMarks, toPersistableDoc, type Doc, type DocNode } from "./tailDrafts";
import { sanitizeLoadedDraft } from "./tailInputParts";

function textDoc(text: string): Doc {
  return { type: "doc", content: [{ type: "paragraph", content: [{ type: "text", text }] }] };
}

function docText(d: Doc | undefined): string {
  const n = d?.content?.[0]?.content?.[0];
  return typeof n?.text === "string" ? n.text : "";
}

describe("TailDraftStore", () => {
  // 回归：切走 Thread 再切回，输入不能丢（旧实现切 Thread 直接 clearContent）。
  test("切走再切回：草稿按 threadId 各自留存", () => {
    const s = new TailDraftStore();
    s.save("th_1", textDoc("写一半的话"));
    s.save("th_2", textDoc("另一条"));
    expect(docText(s.load("th_1"))).toBe("写一半的话");
    expect(docText(s.load("th_2"))).toBe("另一条");
  });

  test("没草稿的 Thread 切进去是空；空文档不占草稿", () => {
    const s = new TailDraftStore();
    expect(s.load("th_9")).toBeUndefined();
    s.save("th_1", textDoc("有内容"));
    s.save("th_1", textDoc(""));
    expect(s.load("th_1")).toBeUndefined();
  });

  test("图片随草稿留存：切走后上传回来改的是该 thread 的草稿节点", () => {
    const s = new TailDraftStore();
    const doc: Doc = {
      type: "doc",
      content: [
        { type: "image", attrs: { pid: 7, src: "blob:local", uploading: true, attId: null, error: null } },
      ],
    };
    s.save("th_1", doc);
    s.addRes(7, "th_1", new File(["x"], "a.png", { type: "image/png" }), "blob:local");
    expect(s.getRes(7)?.threadId).toBe("th_1");
    // 切到 th_2 后上传才回来 → 只补写草稿 JSON。
    expect(s.patch("th_1", 7, { src: "https://x/a.png", attId: "att_1", uploading: false })).toBe(true);
    const node = s.load("th_1")?.content?.[0];
    expect(node?.attrs?.src).toBe("https://x/a.png");
    expect(node?.attrs?.uploading).toBe(false);
    s.dropRes(7);
    expect(s.getRes(7)).toBeUndefined();
  });

  test("drop(thread) 只释放自己的资源，别的 thread 的资源不动", () => {
    const s = new TailDraftStore();
    s.addRes(1, "th_1", new File(["a"], "a.png"), "blob:a");
    s.addRes(2, "th_2", new File(["b"], "b.png"), "blob:b");
    s.drop("th_1");
    expect(s.getRes(1)).toBeUndefined();
    expect(s.getRes(2)?.threadId).toBe("th_2");
  });

  test("gc 只回收本 thread 下已不在文档里的图片资源", () => {
    const s = new TailDraftStore();
    s.addRes(1, "th_1", new File(["a"], "a.png"), "blob:a");
    s.addRes(2, "th_1", new File(["b"], "b.png"), "blob:b");
    s.gc("th_1", new Set([2]));
    expect(s.getRes(1)).toBeUndefined();
    expect(s.getRes(2)?.threadId).toBe("th_1");
  });

  test("hasBlocks：空段落不算内容，图片算", () => {
    expect(hasBlocks(textDoc(""))).toBe(false);
    expect(hasBlocks(textDoc("x"))).toBe(true);
    expect(hasBlocks({ type: "doc", content: [{ type: "image", attrs: { pid: 1 } }] })).toBe(true);
    expect(hasBlocks({ type: "doc" })).toBe(false);
  });
});

describe("createSequencedSaver", () => {
  // 回归：Cmd+Enter 成功后的清空 PUT 必须排在节流文本 PUT 之后落盘，
  // 否则文本后到复活，下次切回来草稿残留。
  test("慢文本先调、快清空后调：落盘顺序仍是文本→清空", async () => {
    const order: string[] = [];
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const save = createSequencedSaver<string>(async (v) => {
      if (v === "文本") await gate;
      order.push(v);
    });
    const p1 = save("文本");
    const p2 = save("清空");
    release();
    await Promise.all([p1, p2]);
    expect(order).toEqual(["文本", "清空"]);
  });

  test("中间失败不卡死后续", async () => {
    const order: string[] = [];
    const save = createSequencedSaver<string>(async (v) => {
      order.push(v);
      if (v === "坏") throw new Error("no");
    });
    await save("坏").catch(() => {});
    await save("好");
    expect(order).toEqual(["坏", "好"]);
  });
});

describe("paragraphText markdown 序列化", () => {
  const para = (...content: DocNode[]): DocNode => ({ type: "paragraph", content });
  const t = (text: string, marks?: unknown): DocNode =>
    marks === undefined ? { type: "text", text } : { type: "text", text, marks };
  const link = (href: string) => ({ type: "link", attrs: { href } });

  test("纯文本原样、hardBreak 还原换行、去尾留头", () => {
    expect(paragraphText(para(t("第一行"), { type: "hardBreak" }, t("第二行")))).toBe("第一行\n第二行");
    expect(paragraphText(para(t("  开头保留，尾随去掉  ")))).toBe("  开头保留，尾随去掉");
    expect(paragraphText(para(t("a"), { type: "hardBreak" }, t("b   ")))).toBe("a\nb");
    // 不做 markdown 转义：字面星号原样透传给模型/历史渲染。
    expect(paragraphText(para(t("**字面**")))).toBe("**字面**");
  });

  test("单 mark 五种各一例", () => {
    expect(paragraphText(para(t("粗", [{ type: "bold" }])))).toBe("**粗**");
    expect(paragraphText(para(t("斜", [{ type: "italic" }])))).toBe("*斜*");
    expect(paragraphText(para(t("删", [{ type: "strike" }])))).toBe("~~删~~");
    expect(paragraphText(para(t("code", [{ type: "code" }])))).toBe("`code`");
    expect(paragraphText(para(t("链接", [link("https://example.com")])))).toBe("[链接](https://example.com)");
  });

  test("嵌套按固定顺序：斜体在内、加粗次之、删线再外、链接最外", () => {
    expect(paragraphText(para(t("混合", [{ type: "bold" }, { type: "italic" }])))).toBe("***混合***");
    expect(paragraphText(para(t("混合", [{ type: "strike" }, { type: "bold" }, { type: "italic" }])))).toBe("~~***混合***~~");
    expect(paragraphText(para(t("链接", [{ type: "bold" }, link("https://example.com")])))).toBe(
      "[**链接**](https://example.com)",
    );
    expect(
      paragraphText(para(t("全", [{ type: "italic" }, { type: "strike" }, { type: "bold" }, link("https://x")]))),
    ).toBe("[~~***全***~~](https://x)");
  });

  test("code 独占：忽略 bold/italic/strike，链接仍在外层", () => {
    expect(paragraphText(para(t("x", [{ type: "code" }, { type: "bold" }, { type: "italic" }, { type: "strike" }])))).toBe(
      "`x`",
    );
    expect(paragraphText(para(t("x", [{ type: "code" }, { type: "bold" }, link("https://x")])))).toBe("[`x`](https://x)");
  });

  test("行内代码含反引号：双反引号+两端空格", () => {
    expect(paragraphText(para(t("a`b", [{ type: "code" }])))).toBe("`` a`b ``");
    expect(paragraphText(para(t("`x`", [{ type: "code" }])))).toBe("`` `x` ``");
  });

  test("无合法 href 的 link 不包裹；空段落回空串（hasBlocks 依赖）", () => {
    expect(paragraphText(para(t("x", [{ type: "link" }])))).toBe("x");
    expect(paragraphText(para(t("x", [{ type: "link", attrs: { href: "" } }])))).toBe("x");
    expect(paragraphText(para())).toBe("");
    expect(paragraphText({ type: "paragraph" })).toBe("");
    expect(hasBlocks({ type: "doc", content: [para()] })).toBe(false);
    expect(hasBlocks({ type: "doc", content: [para(t("粗", [{ type: "bold" }]))] })).toBe(true);
  });

  // PM 里「选中含空白的范围再加粗」会产出首尾带空格的 text 节点；`** b**` 在 CommonMark 里
  // 不是强调（定界符后不能紧跟空白），不提空白就会把星号字面渲染进历史。
  test("首尾空白提到定界符外", () => {
    expect(paragraphText(para(t("a"), t(" b", [{ type: "bold" }]), t(" c")))).toBe("a **b** c");
    expect(paragraphText(para(t("a"), t("b ", [{ type: "bold" }]), t("c")))).toBe("a**b** c");
    expect(paragraphText(para(t(" b", [{ type: "italic" }])))).toBe(" *b*");
    expect(paragraphText(para(t("a"), t(" b ", [{ type: "strike" }]), t("c")))).toBe("a ~~b~~ c");
    expect(paragraphText(para(t(" b", [{ type: "bold" }, { type: "italic" }])))).toBe(" ***b***");
    // 链接仍在最外层：首尾空白留在括号内、定界符外。
    expect(paragraphText(para(t(" b", [{ type: "bold" }, link("https://x")])))).toBe("[ **b**](https://x)");
  });

  test("全空白带 mark 一律不包裹，hasBlocks 仍判空", () => {
    expect(paragraphText(para(t("  ", [{ type: "bold" }])))).toBe("");
    expect(paragraphText(para(t("  ", [{ type: "code" }])))).toBe("");
    expect(paragraphText(para(t("  ", [link("https://x")])))).toBe("");
    expect(hasBlocks({ type: "doc", content: [para(t("  ", [{ type: "bold" }]))] })).toBe(false);
    expect(hasBlocks({ type: "doc", content: [para({ type: "hardBreak" })] })).toBe(false);
  });

  test("行内代码单侧空白原样保留（代码段空白合法，不提）", () => {
    expect(paragraphText(para(t(" b", [{ type: "code" }])))).toBe("` b`");
    expect(paragraphText(para(t("b ", [{ type: "code" }])))).toBe("`b `");
  });
});

describe("草稿规整 sanitize*Marks（只留合法 marks）", () => {
  const firstMarks: unknown[] = [
    { type: "bold" },
    { type: "unknownMark" },
    "坏条目",
    null,
    { noType: true },
    { type: "link", attrs: { href: "https://x" } },
  ];
  const markedPara: DocNode = {
    type: "paragraph",
    content: [
      { type: "text", text: "保留", marks: firstMarks },
      { type: "hardBreak" },
      { type: "text", text: "第二行", marks: [{ type: "link" }] },
    ],
  };

  test("sanitizeParagraphMarks：合法 mark 保留、未知/非法丢弃、无 href 的 link 丢弃、不改原节点", () => {
    const out = sanitizeParagraphMarks(markedPara);
    expect(out.type).toBe("paragraph");
    expect(out.content?.[0]?.text).toBe("保留");
    expect(out.content?.[0]?.marks).toEqual([{ type: "bold" }, { type: "link", attrs: { href: "https://x" } }]);
    expect(out.content?.[1]?.type).toBe("hardBreak");
    expect(out.content?.[1]?.marks).toBeUndefined();
    expect(out.content?.[2]?.marks).toBeUndefined();
    // 原对象不被改动
    expect(markedPara.content?.[0]?.marks).toBe(firstMarks);
  });

  test("无 marks 草稿原样通过（深等），无 content 数组原样返回", () => {
    const legacy: DocNode = {
      type: "paragraph",
      content: [{ type: "text", text: "plain" }, { type: "hardBreak" }, { type: "text", text: "第二行" }],
    };
    expect(sanitizeParagraphMarks(legacy).content).toEqual(legacy.content);
    const bare: DocNode = { type: "paragraph" };
    expect(sanitizeParagraphMarks(bare)).toBe(bare);
  });

  test("sanitizeDocMarks：段落规整、图片原样、返回新 doc/新 content 数组", () => {
    const image: DocNode = { type: "image", attrs: { pid: 1, attId: "att_1", src: "https://x/a.png" } };
    const doc: Doc = { type: "doc", content: [markedPara, image] };
    const out = sanitizeDocMarks(doc);
    expect(out).not.toBe(doc);
    expect(out.content).not.toBe(doc.content);
    expect(out.content?.[0]?.content?.[0]?.marks).toEqual([
      { type: "bold" },
      { type: "link", attrs: { href: "https://x" } },
    ]);
    expect(out.content?.[1]).toBe(image);
  });

  test("toPersistableDoc：合法 marks 落盘保留、未知 mark 与未上传图丢弃", () => {
    const doc: Doc = {
      type: "doc",
      content: [
        markedPara,
        { type: "image", attrs: { pid: 2, attId: null, src: "blob:local", uploading: true, error: null } },
      ],
    };
    const out = toPersistableDoc(doc);
    expect(out).not.toBeNull();
    expect(out?.content).toHaveLength(1);
    expect(out?.content?.[0]?.content?.[0]?.marks).toEqual([
      { type: "bold" },
      { type: "link", attrs: { href: "https://x" } },
    ]);
    expect(out?.content?.[0]?.content?.[1]?.type).toBe("hardBreak");
  });
});

describe("codeBlock 序列化与草稿链路", () => {
  const codeBlock = (content: DocNode[], attrs?: Record<string, unknown>): DocNode =>
    attrs === undefined ? { type: "codeBlock", content } : { type: "codeBlock", attrs, content };
  const t = (text: string, marks?: unknown): DocNode =>
    marks === undefined ? { type: "text", text } : { type: "text", text, marks };

  test("codeBlockText / blockToPromptText：多 text 子节点拼原文后走围栏", () => {
    const node = codeBlock([t("第一行\n"), t("第二行")]);
    expect(codeBlockText(node)).toBe("```\n第一行\n第二行\n```");
    expect(blockToPromptText(node)).toBe("```\n第一行\n第二行\n```");
  });

  test("带 language 的代码块围栏带语言后缀，内容自带三反引号行时外层退化", () => {
    expect(blockToPromptText(codeBlock([t("x = 1")], { language: "js" }))).toBe("```js\nx = 1\n```");
    expect(blockToPromptText(codeBlock([t("```\ncode\n```")]))).toBe("````\n```\ncode\n```\n````");
  });

  test("blockToPromptText：段落不变，图片等非文本块回空串", () => {
    expect(blockToPromptText({ type: "paragraph", content: [t("正文")] })).toBe("正文");
    expect(blockToPromptText({ type: "image", attrs: { attId: "att_1" } })).toBe("");
    expect(blockToPromptText({ type: "unknown" })).toBe("");
  });

  test("hasBlocks：空/纯空白代码块不算内容，非空代码块算", () => {
    expect(hasBlocks({ type: "doc", content: [codeBlock([])] })).toBe(false);
    expect(hasBlocks({ type: "doc", content: [codeBlock([t("   ")])] })).toBe(false);
    expect(codeBlockText(codeBlock([]))).toBe("");
    expect(hasBlocks({ type: "doc", content: [codeBlock([t("日志一行")])] })).toBe(true);
  });

  test("toPersistableDoc：保留代码块且 content 只留纯 text（带 mark 降级保内容）", () => {
    const doc: Doc = {
      type: "doc",
      content: [
        codeBlock([t("带标记", [{ type: "bold" }]), t("第二行")], { language: "log" }),
        codeBlock([t("  ")]),
      ],
    };
    const out = toPersistableDoc(doc);
    expect(out).not.toBeNull();
    expect(out?.content).toHaveLength(1);
    expect(out?.content?.[0]?.type).toBe("codeBlock");
    expect(out?.content?.[0]?.attrs).toEqual({ language: "log" });
    expect(out?.content?.[0]?.content).toEqual([{ type: "text", text: "带标记第二行" }]);
  });

  test("sanitizeCodeBlockMarks：image 子节点丢弃、hardBreak 降回换行、脏 language 丢弃", () => {
    const dirty: DocNode = {
      type: "codeBlock",
      attrs: { language: 42 },
      content: [
        t("a", [{ type: "bold" }]),
        { type: "image", attrs: { src: "blob:x" } },
        { type: "hardBreak" },
        t("b"),
      ],
    };
    expect(sanitizeCodeBlockMarks(dirty)).toEqual({
      type: "codeBlock",
      content: [{ type: "text", text: "a\nb" }],
    });
    // 原节点不被改动
    expect(dirty.content?.[0]?.marks).toEqual([{ type: "bold" }]);
  });

  test("sanitizeDocMarks 认代码块，图片仍原样", () => {
    const image: DocNode = { type: "image", attrs: { pid: 1, attId: "att_1" } };
    const doc: Doc = { type: "doc", content: [codeBlock([t("x", [{ type: "code" }])]), image] };
    const out = sanitizeDocMarks(doc);
    expect(out.content?.[0]).toEqual({ type: "codeBlock", content: [{ type: "text", text: "x" }] });
    expect(out.content?.[1]).toBe(image);
  });

  test("sanitizeLoadedDraft 装回代码块：合法 language 保留、非法子节点清理；纯空代码块无实质内容回 undefined", () => {
    const raw = {
      type: "doc",
      content: [
        codeBlock(
          [t("第一行\n", [{ type: "bold" }]), { type: "image", attrs: { src: "blob:x" } }, t("第二行")],
          { language: "text" },
        ),
      ],
    };
    const out = sanitizeLoadedDraft(raw, "th_1");
    expect(out?.content).toHaveLength(1);
    expect(out?.content?.[0]?.type).toBe("codeBlock");
    expect(out?.content?.[0]?.attrs).toEqual({ language: "text" });
    expect(out?.content?.[0]?.content).toEqual([{ type: "text", text: "第一行\n第二行" }]);
    expect(sanitizeLoadedDraft({ type: "doc", content: [codeBlock([t("  ")])] }, "th_1")).toBeUndefined();
  });
});

describe("appendTextNodes 分隔规则（与 appendText 旧行为逐字一致，回归）", () => {
  const para = (...content: DocNode[]): DocNode => ({ type: "paragraph", content });
  const t = (text: string): DocNode => ({ type: "text", text });
  const textsOf = (d: Doc): string[] => (d.content ?? []).map((n) => blockToPromptText(n));

  test("无草稿：只追加一个段落，多行经 hardBreak 成一段", () => {
    expect(appendTextNodes(undefined, "甲\n乙")).toEqual({
      type: "doc",
      content: [para(t("甲"), { type: "hardBreak" }, t("乙"))],
    });
    // prev 存在但无 content 数组同口径
    expect(appendTextNodes({ type: "doc" }, "甲")).toEqual({ type: "doc", content: [para(t("甲"))] });
  });

  test("已有实质段落：空段分隔 + 新段；与 store.appendText 结果逐字一致", () => {
    const prev = textDoc("已有");
    const expected: Doc = { type: "doc", content: [para(t("已有")), para(), para(t("追加"))] };
    expect(appendTextNodes(prev, "追加")).toEqual(expected);
    const s = new TailDraftStore();
    s.save("th_1", prev);
    expect(s.appendText("th_1", "追加")).toEqual(expected);
    expect(appendTextNodes(prev, "追加")).toEqual(s.load("th_1"));
  });

  test("末尾已是代码块：空段分隔 + 新段，可序列化文本逐块对上", () => {
    const prev: Doc = {
      type: "doc",
      content: [para(t("前")), { type: "codeBlock", content: [t("log 一行")] }],
    };
    const out = appendTextNodes(prev, "引用");
    expect(out.content?.map((n) => n.type)).toEqual(["paragraph", "codeBlock", "paragraph", "paragraph"]);
    expect(textsOf(out)).toEqual(["前", "```\nlog 一行\n```", "", "引用"]);
    const s = new TailDraftStore();
    s.save("th_1", prev);
    expect(s.appendText("th_1", "引用")).toEqual(out);
  });

  test("无实质内容（只有空段）：不塞分隔段，沿用其 content 只追加一段", () => {
    const prev: Doc = { type: "doc", content: [para()] };
    expect(appendTextNodes(prev, "新")).toEqual({ type: "doc", content: [para(), para(t("新"))] });
    // store 层更进一步：空草稿在 save 时即被删，load 回 undefined，appendText 只剩新段一段
    // ——这正是已挂载编辑器对空档传 undefined 给 appendTextNodes 的依据，两口径在此对齐。
    const s = new TailDraftStore();
    s.save("th_1", prev);
    expect(s.load("th_1")).toBeUndefined();
    expect(s.appendText("th_1", "新")).toEqual(appendTextNodes(undefined, "新"));
  });

  test("不改传入的 prev（新数组、原 content 长度不变）", () => {
    const prev = textDoc("已有");
    const out = appendTextNodes(prev, "追加");
    expect(out.content).not.toBe(prev.content);
    expect(prev.content).toHaveLength(1);
    expect(textsOf(prev)).toEqual(["已有"]);
  });
});

describe("isThreadGoneError", () => {
  test("只看 ApiError.status===404", () => {
    expect(isThreadGoneError(new Error("Thread th_93 不存在"))).toBe(false);
    expect(isThreadGoneError(new Error("PUT /api/threads/th_93/draft -> 404"))).toBe(false);
    expect(isThreadGoneError(new Error("后端不可达：fetch failed"))).toBe(false);
    expect(isThreadGoneError(new ApiError("whatever", 404))).toBe(true);
    expect(isThreadGoneError(new ApiError("boom", 500))).toBe(false);
    expect(isThreadGoneError(null)).toBe(false);
  });
});
