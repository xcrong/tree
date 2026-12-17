// 单行 `$$…$$` 的落点修正。
// remark-math 只把「独占一行的 `$$` 围栏」当 flow math；模型（和多数人）却习惯把整条公式
// 连美元写在一行，那种写法落成 inlineMath——与行内 `$…$` 同节点、同值（mdast 不带分隔符信息），
// KaTeX 于是按行内小号排、不居中，分数/求和都缩成文本式。这里在 mdast 上按 position 跨度
// 反推分隔符宽度（`$$x$$` 的源码跨度 = value 长度 + 4，`$x$` 只有 + 2），把双美元的独立段落
// 提升成 flow math 节点，交 mdast-util-math 生成 math-display，KaTeX 即按行间居中排版。
// 挂在 remark 管线上而不是预处理源码：代码围栏里的 `$$` 解析出来是 code 节点，天然不会被误改
//（正则预处理源码做不到这点）。

type Pos = { start: { offset?: number }; end: { offset?: number } };

type MdNode = { type: string; value?: string; children?: MdNode[]; position?: Pos; data?: unknown };

// `$$` 两侧共 4 个字符：value 长度 + 4 才是双美元包围的跨距。
const DOUBLE_DOLLAR_SPAN = 4;

// remark-math 的 flow math 节点自带这段 hast 载荷（mdast-util-math 的 enterMathFlow 产出），
// mdast→hast 只认它：新造的 math 节点必须照样带上，否则按未知节点掉成纯文本。
function flowMathNode(value: string, position: Pos | undefined): MdNode {
  return {
    type: "math",
    value,
    position,
    data: {
      hName: "pre",
      hChildren: [
        {
          type: "element",
          tagName: "code",
          properties: { className: ["language-math", "math-display"] },
          children: [{ type: "text", value }],
        },
      ],
    },
  };
}

// 段落唯一子节点是双美元行内公式时返回其 LaTeX 原文，否则 null。
function blockDisplayMath(para: MdNode): string | null {
  const kids = para.children ?? [];
  if (kids.length !== 1) return null;
  const math = kids[0];
  if (math.type !== "inlineMath" || typeof math.value !== "string") return null;
  const start = math.position?.start.offset;
  const end = math.position?.end.offset;
  if (typeof start !== "number" || typeof end !== "number") return null;
  if (end - start !== math.value.length + DOUBLE_DOLLAR_SPAN) return null;
  return math.value;
}

function hoistDisplayMath(node: MdNode): void {
  const kids = node.children;
  if (!kids) return;
  for (let i = 0; i < kids.length; i++) {
    const child = kids[i];
    if (child.type === "paragraph") {
      const value = blockDisplayMath(child);
      if (value !== null) {
        kids[i] = flowMathNode(value, child.position);
        continue;
      }
    }
    hoistDisplayMath(child);
  }
}

export default function remarkDisplayMath(): (tree: unknown) => void {
  return (tree: unknown): void => {
    hoistDisplayMath(tree as MdNode);
  };
}
