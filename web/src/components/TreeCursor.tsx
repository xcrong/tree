// 流式进行中的像素小树光标：名字即隐喻（Tree 里跑的就是一颗正在长大的树）。
// 手搓像素风：全直角矩形、无斜边无圆角，树冠苔绿、树干次级文本色（语义 token）。
// 真生长（非整棵缩放）：地面常留，树干先冒头，树冠自下而上逐层叠出，
// 长满稍作停留后清空重长；默认全显，动效关掉时即静态整树。
// TreeGrove 是一整行小树林：只用在空等位（一个字未出时），棵数以一整行为上限，
// 逐棵冒头；正文流式光标保持单棵，指准落点。
import type { CSSProperties } from "react";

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
      <svg
        viewBox="0 0 12 13"
        width="18"
        height="20"
        aria-hidden="true"
        shapeRendering="crispEdges"
      >
        <g className="canopy">
          <rect className="px-l1" x="5" y="0" width="2" height="2" />
          <rect className="px-l2" x="4" y="2" width="4" height="2" />
          <rect className="px-l3" x="3" y="4" width="6" height="2" />
          <rect className="px-l4" x="2" y="6" width="8" height="2" />
          <rect className="px-l5" x="1" y="8" width="10" height="2" />
        </g>
        <g className="trunk">
          <rect className="px-stem" x="5" y="10" width="2" height="2" />
          <rect className="px-ground" x="4" y="12" width="4" height="1" />
        </g>
      </svg>
    </span>
  );
}

export function TreeGrove() {
  const GROVE_TREES = 36; // 一整行上限：860 流宽 / (18 树 + 6 间隙)，窄屏靠 overflow 截断、永不换行
  const GROVE_STAGGER = 0.2; // 逐棵冒头间隔（秒），长满后转为行内波浪重长
  return (
    <span className="tree-grove" role="img" aria-label="生成中">
      {Array.from({ length: GROVE_TREES }, (_, i) => (
        <TreeCursor key={i} decorative delay={`${(i * GROVE_STAGGER).toFixed(2)}s`} />
      ))}
    </span>
  );
}
