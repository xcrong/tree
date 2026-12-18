import { describe, expect, test } from "bun:test";
import { sliceInRange } from "./quoteAnchor";

// 按 DOM 规范模拟 Range.comparePoint 的单调三态（-1 选区前 / 0 选区内含起止边界 / 1 选区后）：
// sel 为 null 表示选区与本节点无交叠（整段在前或后），range 在节点内时为 [start,end)。
function cmpInNode(len: number, start: number, end: number) {
  return (off: number) => (off < start ? -1 : off > end ? 1 : 0);
}

// 回归锁定（th_496 #1 / th_497 #1）：旧实现把「comparePoint === 0」当单调谓词二分，
// 起点落在节点内部时 -1 区间被当成「边界在前」→ to 塌到 0 → 节点整段跳过（面板不弹）；
// 终点又恒多取选区外 1 个字符。
describe("sliceInRange comparePoint 三态边界", () => {
  test("选区完全落在单节点中部：精确返回 [start,end)", () => {
    expect(sliceInRange(20, cmpInNode(20, 12, 15))).toEqual({ from: 12, to: 15 });
    expect(sliceInRange(300, cmpInNode(300, 100, 120))).toEqual({ from: 100, to: 120 });
    expect(sliceInRange(20, cmpInNode(20, 2, 4))).toEqual({ from: 2, to: 4 });
  });

  test("选区起点贴节点头 / 终点贴节点尾", () => {
    expect(sliceInRange(20, cmpInNode(20, 0, 5))).toEqual({ from: 0, to: 5 });
    expect(sliceInRange(20, cmpInNode(20, 15, 20))).toEqual({ from: 15, to: 20 });
    expect(sliceInRange(20, cmpInNode(20, 0, 20))).toEqual({ from: 0, to: 20 });
  });

  test("整节点在选区前 / 后 → null", () => {
    expect(sliceInRange(10, () => -1)).toBeNull();
    expect(sliceInRange(10, () => 1)).toBeNull();
  });

  test("选区只贴到节点端点（不含任何字符）→ null，不吞相邻字符", () => {
    // endOffset=0：只有 offset 0 返回 0，其余为 1
    expect(sliceInRange(10, (off) => (off === 0 ? 0 : 1))).toBeNull();
    // startOffset=len：末端边界上，无可取字符
    expect(sliceInRange(10, (off) => (off === 10 ? 0 : -1))).toBeNull();
  });

  test("长节点上任一选区结果长度恒等于 end-start（旧实现恒 +1）", () => {
    for (let start = 0; start < 12; start++) {
      for (let end = start + 1; end <= 12; end++) {
        expect(sliceInRange(12, cmpInNode(12, start, end))).toEqual({ from: start, to: end });
      }
    }
  });
});
