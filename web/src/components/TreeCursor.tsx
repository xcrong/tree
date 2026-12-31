// 工作期间恒显示整行树林：PixelTree 的 loading 封装，LiveMarkdown 挂载期间
// （running 或有 live 缓冲）正文/thinking/tool 到达都不切换、不卸载。
// TreeGrove 是一整行小树林，棵数以整行为上限，逐棵冒头，混排见 GROVE_ROUND。
// 真生长（非整棵缩放）：地面常留，树干先冒头，树冠自下而上逐层叠出，
// 长满稍作停留后清空重长；动效关掉时即静态整树。
import type { CSSProperties } from "react";
import { useT } from "../i18n";
import type { TreeKind } from "./PixelTree";
import PixelTree from "./PixelTree";
import streamStyles from "./stream.module.css";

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

export function TreeGrove({ label, static: isStatic = false }: { label?: string; static?: boolean } = {}) {
  const t = useT();
  // 33 = 一整行上限：混排后单棵均宽约 18px，33 棵 + 32 个 6px 间隙 ≈ 786px，
  // 仍装得下 860 流宽，窄屏靠 overflow 截断、永不换行。
  const GROVE_TREES = 33;
  const GROVE_STAGGER = 0.2; // 逐棵冒头间隔（秒），长满后转为行内波浪重长
  // static=纯装饰树排（如 Super Tree 树冠横幅）：关生长动画，aria 不带「生成中」语义，label 由调用方给。
  return (
    <span className={streamStyles.treeGrove} role="img" aria-label={label ?? t("生成中")}>
      {Array.from({ length: GROVE_TREES }, (_, i) => {
        const tree = GROVE_ROUND[i % GROVE_ROUND.length];
        return (
          <span
            key={i}
            className={streamStyles.treeCursor}
            aria-hidden
            style={isStatic ? undefined : ({ "--tree-delay": `${(i * GROVE_STAGGER).toFixed(2)}s` } as CSSProperties)}
          >
            <PixelTree kind={tree.kind} growth={!isStatic} scale={tree.scale} seed={tree.seed} />
          </span>
        );
      })}
    </span>
  );
}
