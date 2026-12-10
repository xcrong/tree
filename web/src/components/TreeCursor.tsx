// 流式进行中的小树：PixelTree 的 loading 封装（sapling 2× = 20×22）。
// 真生长（非整棵缩放）：地面常留，树干先冒头，树冠自下而上逐层叠出，
// 长满稍作停留后清空重长；动效关掉时即静态整树。
// TreeGrove 是一整行小树林：只用在空等位（一个字未出时），棵数以整行为上限，
// 逐棵冒头；正文流式光标保持单棵，指准落点。混排见 GROVE_ROUND。
import type { CSSProperties } from "react";
import type { TreeKind } from "./PixelTree";
import PixelTree from "./PixelTree";

export default function TreeCursor({
  decorative = false,
  delay,
}: {
  decorative?: boolean;
  delay?: string;
}) {
  return (
    <span
      className="tree-cursor"
      role={decorative ? undefined : "img"}
      aria-label={decorative ? undefined : "生成中"}
      aria-hidden={decorative || undefined}
      style={delay ? ({ "--tree-delay": delay } as CSSProperties) : undefined}
    >
      <PixelTree kind="sapling" scale={2} growth />
    </span>
  );
}

interface GroveTree {
  kind: TreeKind;
  scale: number;
  /** 抖动种子：同一 kind 在整行里出现多次时靠它岔开形态，避免「复制粘贴」 */
  seed: number;
}

// 空态一轮 12 棵：苗 : 小树 : 橡树 = 5 : 4 : 3，穿插开不扎堆。
// scale 按各自格数挑，落点高度都在 16~22px：
//   oak 16×16 格 × ~1.2 ≈ 19px（冠最宽，体积感最强，不缩到只剩一团）
//   sapling 10×11 格 × ~2.0 ≈ 22px（最高，主干清楚）
//   sprout 8×8 格 × ~2.1 ≈ 17px（最小，不撑得比橡树还高）
const GROVE_ROUND: readonly GroveTree[] = [
  { kind: "oak", scale: 1.2, seed: 33 },
  { kind: "sprout", scale: 2.2, seed: 11 },
  { kind: "sapling", scale: 1.9, seed: 22 },
  { kind: "sprout", scale: 2.0, seed: 55 },
  { kind: "oak", scale: 1.1, seed: 66 },
  { kind: "sapling", scale: 1.8, seed: 44 },
  { kind: "sprout", scale: 2.1, seed: 99 },
  { kind: "sapling", scale: 2.0, seed: 88 },
  { kind: "sprout", scale: 2.2, seed: 77 },
  { kind: "oak", scale: 1.15, seed: 12 },
  { kind: "sprout", scale: 2.0, seed: 34 },
  { kind: "sapling", scale: 2.0, seed: 21 },
];

export function TreeGrove() {
  // 33 = 一整行上限：混排后单棵均宽约 18px，33 棵 + 32 个 6px 间隙 ≈ 786px，
  // 仍装得下 860 流宽，窄屏靠 overflow 截断、永不换行。
  const GROVE_TREES = 33;
  const GROVE_STAGGER = 0.2; // 逐棵冒头间隔（秒），长满后转为行内波浪重长
  return (
    <span className="tree-grove" role="img" aria-label="生成中">
      {Array.from({ length: GROVE_TREES }, (_, i) => {
        const tree = GROVE_ROUND[i % GROVE_ROUND.length];
        return (
          <span
            key={i}
            className="tree-cursor"
            aria-hidden
            style={{ "--tree-delay": `${(i * GROVE_STAGGER).toFixed(2)}s` } as CSSProperties}
          >
            <PixelTree kind={tree.kind} growth scale={tree.scale} seed={tree.seed} />
          </span>
        );
      })}
    </span>
  );
}
