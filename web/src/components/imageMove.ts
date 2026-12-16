// 图片块键盘换位（⌘⌥↑↓ / Ctrl+Alt+↑↓）的纯逻辑：位置换算与单事务构造，宿主只管接线。
// 换位按「一对相邻顶层块整段重排」做：直接拿原 Node 对象拼回，图片 attrs（pid/attId/src/
// uploading/error 等）与段落文本/marks 都不过序列化，天然一个不丢；两块尺寸和不变，
// doc.content.size 因此不变。
import type { Node } from "@tiptap/pm/model";
import { NodeSelection, type EditorState, type Transaction } from "@tiptap/pm/state";

export type ImageMoveDirection = "up" | "down";

export type ImageBlockMovePlan = {
  /** 被交换的两顶层块区间 [from, to)，覆盖「图片 + 相邻块」 */
  from: number;
  to: number;
  /** 交换后写入 [from, to) 的两节点（原节点对象，attrs 原样） */
  blocks: readonly [Node, Node];
  /** 交换后图片块在文档里的起始位置（NodeSelection 落点） */
  imagePos: number;
};

// 纯换位规划：pos 必须是顶层图片块的起点（NodeSelection.from 口径），否则 null。
// 已是首块按 up / 末块按 down 时也回 null（调用方按无声 no-op 处理）。
export function planImageBlockMove(doc: Node, pos: number, dir: ImageMoveDirection): ImageBlockMovePlan | null {
  // 按顶层子节点的起始偏移找下标：顺带保证 pos 恰是块边界，不是块内位置。
  let index = -1;
  doc.forEach((_child, offset, i) => {
    if (offset === pos) index = i;
  });
  if (index < 0) return null;
  const image = doc.child(index);
  if (image.type.name !== "image") return null;
  if (dir === "up") {
    if (index === 0) return null;
    const prev = doc.child(index - 1);
    const from = pos - prev.nodeSize;
    const to = pos + image.nodeSize;
    // 交换后顺序 [image, prev]：image 落到区间起点，prev 顺延到 image 之后。
    return { from, to, blocks: [image, prev], imagePos: from };
  }
  if (index + 1 >= doc.childCount) return null;
  const next = doc.child(index + 1);
  const to = pos + image.nodeSize + next.nodeSize;
  // 交换后顺序 [next, image]：image 起点右移 next 的尺寸。
  return { from: pos, to, blocks: [next, image], imagePos: pos + next.nodeSize };
}

// 触发口径：只认显式选中的图片 NodeSelection，空光标不抢。
// 点图片本体即 NodeSelection（GapCursor 是另一种互斥选区，不算），显式选中语义无歧义；
// 光标停在段落里时 ⌘⌥↑↓ 属于「文本位置」语义，若按邻近段落自动抓图，句尾改字误触就会
// 把图搬走，且光标上下都有图时方向还有歧义（算上还是算下），故不认空光标。
// 返回 null = 选区不是图片（调用方放行）；{ tr: null } = 图片已在首/末块（no-op，吃键不放给浏览器）；
// { tr } = 单个 replace 步换位（一按一步 undo），选区仍落回该图片。
export function moveSelectedImage(state: EditorState, dir: ImageMoveDirection): { tr: Transaction | null } | null {
  const sel = state.selection;
  if (!(sel instanceof NodeSelection) || sel.node.type.name !== "image") return null;
  // 防御性：图片是 inline:false 块节点，生产 schema 里只可能出现在顶层（仅有 doc 能装 block）。
  if (sel.$from.depth !== 0) return { tr: null };
  const plan = planImageBlockMove(state.doc, sel.from, dir);
  if (!plan) return { tr: null };
  const tr = state.tr.replaceWith(plan.from, plan.to, plan.blocks);
  tr.setSelection(NodeSelection.create(tr.doc, plan.imagePos));
  return { tr };
}
