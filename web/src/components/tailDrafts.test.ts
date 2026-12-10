import { describe, expect, test } from "bun:test";
import { TailDraftStore, hasBlocks, type Doc } from "./tailDrafts";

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
