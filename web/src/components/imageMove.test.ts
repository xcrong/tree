import { describe, expect, test } from "bun:test";
import { Schema, type Node } from "@tiptap/pm/model";
import { EditorState, NodeSelection, TextSelection, type Selection } from "@tiptap/pm/state";
import { moveSelectedImage, planImageBlockMove } from "./imageMove";

// 与 TailImage 的 schema 形状对齐：段落 + inline:false 块级 image（零 marks），
// 只建测换位所需的最小节点集。
const schema = new Schema({
  nodes: {
    doc: { content: "block+" },
    paragraph: { content: "inline*", group: "block" },
    text: { group: "inline" },
    hardBreak: { inline: true, group: "inline" },
    image: {
      inline: false,
      group: "block",
      atom: true,
      attrs: {
        src: { default: null },
        alt: { default: null },
        attId: { default: null },
        pid: { default: null },
        uploading: { default: false },
        error: { default: null },
      },
    },
  },
});

function para(text: string) {
  return { type: "paragraph", content: text ? [{ type: "text", text }] : [] };
}

function img(pid: number) {
  return {
    type: "image",
    attrs: { src: `blob:${pid}`, alt: `图${pid}`, attId: `att_${pid}`, pid, uploading: false, error: null },
  };
}

function makeDoc(content: unknown[]): Node {
  return schema.nodeFromJSON({ type: "doc", content });
}

// tr.selection 的静态类型是基类 Selection：守卫成 NodeSelection 后取 pid，
// 非图片节点选择回 null（顺带验选区确实落在图片上）。
function selectedImagePid(sel: Selection): number | null {
  if (!(sel instanceof NodeSelection)) return null;
  return sel.node.type.name === "image" ? (sel.node.attrs.pid as number | null) : null;
}

// 第 index 个顶层块的起始位置（与 NodeSelection.from / plan.imagePos 同口径）。
function blockPos(doc: Node, index: number): number {
  let pos = 0;
  for (let i = 0; i < index; i++) pos += doc.child(i).nodeSize;
  return pos;
}

function selectImage(doc: Node, index: number): EditorState {
  return EditorState.create({ doc, selection: NodeSelection.create(doc, blockPos(doc, index)) });
}

describe("图片块键盘换位", () => {
  test("首块 ↑：no-op（无事务），规划为 null", () => {
    const doc = makeDoc([img(1), para("下面")]);
    const state = selectImage(doc, 0);
    expect(planImageBlockMove(doc, blockPos(doc, 0), "up")).toBeNull();
    const res = moveSelectedImage(state, "up");
    expect(res).not.toBeNull();
    expect(res?.tr).toBeNull();
  });

  test("末块 ↓：no-op（无事务），规划为 null", () => {
    const doc = makeDoc([para("上面"), img(1)]);
    const state = selectImage(doc, 1);
    expect(planImageBlockMove(doc, blockPos(doc, 1), "down")).toBeNull();
    const res = moveSelectedImage(state, "down");
    expect(res).not.toBeNull();
    expect(res?.tr).toBeNull();
  });

  test("与上方段落换：文本整体下移、图片 attrs 全保留、选区仍落图片、尺寸不变", () => {
    const doc = makeDoc([para("上面的字"), img(7)]);
    const state = selectImage(doc, 1);
    const beforeSize = doc.content.size;
    const tr = moveSelectedImage(state, "up")?.tr;
    expect(tr).not.toBeNull();
    if (!tr) return;
    // 纯换位：顺序翻了，内容与尺寸都不变。
    expect(tr.doc.child(0).type.name).toBe("image");
    expect(tr.doc.child(1).type.name).toBe("paragraph");
    expect(tr.doc.child(1).textContent).toBe("上面的字");
    expect(tr.doc.content.size).toBe(beforeSize);
    // 图片 attrs 逐项保留（原节点对象搬运，不过序列化）。
    expect(tr.doc.child(0).attrs).toEqual({
      src: "blob:7",
      alt: "图7",
      attId: "att_7",
      pid: 7,
      uploading: false,
      error: null,
    });
    // 选区落回被移动的图片：位置 = 0（区间起点）。
    expect(tr.selection).toBeInstanceOf(NodeSelection);
    expect(tr.selection.from).toBe(0);
    expect(selectedImagePid(tr.selection)).toBe(7);
    // 单事务单步：一按一步 undo。
    expect(tr.steps.length).toBe(1);
  });

  test("与下方段落换：图片下移，选区位置按下方段落尺寸换算", () => {
    const doc = makeDoc([img(7), para("下面的字")]);
    const state = selectImage(doc, 0);
    const beforeSize = doc.content.size;
    const tr = moveSelectedImage(state, "down")?.tr;
    expect(tr).not.toBeNull();
    if (!tr) return;
    expect(tr.doc.child(0).type.name).toBe("paragraph");
    expect(tr.doc.child(0).textContent).toBe("下面的字");
    expect(tr.doc.child(1).type.name).toBe("image");
    expect(tr.doc.content.size).toBe(beforeSize);
    // 图片新起点 = 下方段落节点尺寸（不是硬编码常量）。
    const expectedPos = tr.doc.child(0).nodeSize;
    expect(tr.selection.from).toBe(expectedPos);
    expect(tr.doc.nodeAt(tr.selection.from)?.type.name).toBe("image");
    expect(tr.doc.nodeAt(tr.selection.from)?.attrs.pid).toBe(7);
    expect(tr.selection.to).toBe(expectedPos + tr.doc.child(1).nodeSize);
    expect(tr.steps.length).toBe(1);
  });

  test("与另一张图片相邻互换：两张图的 attrs 各自完整、选区落在被移动那张", () => {
    const doc = makeDoc([img(1), img(438)]);
    const ref = makeDoc([img(1), img(438)]);
    const beforeSize = doc.content.size;

    // 第一张 ↓：与第二张换，选区跟到新位置（第二张原尺寸=1 → imagePos=1）。
    const downState = selectImage(doc, 0);
    const downTr = moveSelectedImage(downState, "down")?.tr;
    expect(downTr).not.toBeNull();
    if (!downTr) return;
    expect(downTr.doc.child(0).attrs.pid).toBe(438);
    expect(downTr.doc.child(1).attrs.pid).toBe(1);
    expect(downTr.doc.content.size).toBe(beforeSize);
    expect(downTr.selection.from).toBe(downTr.doc.child(0).nodeSize);
    expect(selectedImagePid(downTr.selection)).toBe(1);
    expect(downTr.doc.child(0).attrs).toEqual(ref.child(1).attrs);
    expect(downTr.doc.child(1).attrs).toEqual(ref.child(0).attrs);
    expect(downTr.doc.child(0).attrs.attId).toBe("att_438");
    expect(downTr.doc.child(1).attrs.src).toBe("blob:1");

    // 第二张 ↑：与第一张换（438 上移成首块），选区回到区间起点 0。
    const upState = selectImage(ref, 1);
    const upTr = moveSelectedImage(upState, "up")?.tr;
    expect(upTr).not.toBeNull();
    if (!upTr) return;
    expect(upTr.doc.child(0).attrs.pid).toBe(438);
    expect(upTr.doc.child(1).attrs.pid).toBe(1);
    expect(upTr.doc.content.size).toBe(beforeSize);
    expect(upTr.selection.from).toBe(0);
    expect(selectedImagePid(upTr.selection)).toBe(438);
  });

  test("非图片选区 / 光标在段落里：不接管（返回 null），文档不变", () => {
    const doc = makeDoc([para("文字"), img(1)]);
    const cursor = EditorState.create({ doc, selection: TextSelection.create(doc, 1) });
    expect(moveSelectedImage(cursor, "up")).toBeNull();
    expect(moveSelectedImage(cursor, "down")).toBeNull();
    // 段落自身被 NodeSelection 选中也不接管（只认图片）。
    const paraState = EditorState.create({ doc, selection: NodeSelection.create(doc, 0) });
    expect(moveSelectedImage(paraState, "up")).toBeNull();
    expect(cursor.doc.child(0).type.name).toBe("paragraph");
  });

  test("只有一张图且是唯一块：↑↓ 双方向都 no-op", () => {
    const doc = makeDoc([img(1)]);
    const state = selectImage(doc, 0);
    expect(moveSelectedImage(state, "up")?.tr).toBeNull();
    expect(moveSelectedImage(state, "down")?.tr).toBeNull();
  });
});
