import { describe, expect, test } from "bun:test";
import { ApiError } from "../api/client";
import { TailDraftStore, createSequencedSaver, hasBlocks, isThreadGoneError, paragraphWithoutMarks, stripDocMarks, toPersistableDoc, type Doc, type DocNode } from "./tailDrafts";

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

describe("marks 剥离（旧含 marks 草稿/富文本粘贴残留）", () => {
  const markedPara: DocNode = {
    type: "paragraph",
    content: [
      { type: "text", text: "**保留**", marks: [{ type: "bold" }] },
      { type: "hardBreak" },
      { type: "text", text: "第二行", marks: [{ type: "italic" }, { type: "link", attrs: { href: "https://x" } }] },
    ],
  };

  test("paragraphWithoutMarks：text/hardBreak 不变、marks 去除、不改原节点", () => {
    const out = paragraphWithoutMarks(markedPara);
    expect(out.type).toBe("paragraph");
    expect(out.content?.[0]?.text).toBe("**保留**");
    expect(out.content?.[1]?.type).toBe("hardBreak");
    expect(out.content?.[2]?.text).toBe("第二行");
    for (const c of out.content ?? []) expect(c.marks).toBeUndefined();
    // 原对象不被改动
    expect(markedPara.content?.[0]?.marks).toEqual([{ type: "bold" }]);
  });

  test("stripDocMarks：段落去 marks、图片原样、返回新 doc/新 content 数组", () => {
    const image: DocNode = { type: "image", attrs: { pid: 1, attId: "att_1", src: "https://x/a.png" } };
    const doc: Doc = { type: "doc", content: [markedPara, image] };
    const out = stripDocMarks(doc);
    expect(out).not.toBe(doc);
    expect(out.content).not.toBe(doc.content);
    expect(out.content?.[0]?.content?.[0]?.text).toBe("**保留**");
    expect(out.content?.[0]?.content?.[0]?.marks).toBeUndefined();
    expect(out.content?.[0]?.content?.[2]?.marks).toBeUndefined();
    expect(out.content?.[1]).toEqual(image);
  });

  test("toPersistableDoc：含 marks 段落输出无 marks", () => {
    const doc: Doc = { type: "doc", content: [markedPara] };
    const out = toPersistableDoc(doc);
    expect(out).not.toBeNull();
    expect(out?.content?.[0]?.content?.[0]?.text).toBe("**保留**");
    expect(out?.content?.[0]?.content?.[1]?.type).toBe("hardBreak");
    for (const c of out?.content?.[0]?.content ?? []) expect(c.marks).toBeUndefined();
  });
});

describe("isThreadGoneError", () => {
  test("404/不存在判线程已删", () => {
    expect(isThreadGoneError(new Error("Thread th_93 不存在"))).toBe(true);
    expect(isThreadGoneError(new Error("PUT /api/threads/th_93/draft -> 404"))).toBe(true);
    expect(isThreadGoneError(new Error("后端不可达：fetch failed"))).toBe(false);
    expect(isThreadGoneError(new ApiError("whatever", 404))).toBe(true);
    expect(isThreadGoneError(new ApiError("boom", 500))).toBe(false);
    expect(isThreadGoneError(null)).toBe(false);
  });
});
