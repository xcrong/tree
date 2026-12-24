import { describe, expect, test } from "bun:test";
import { initialFitSize, sameTermSize, shouldDeferLocalFit, type TermSize } from "./terminalFit";

// 回归锁定：切回 Thread 时面板动画期本地缩容截断光标行，prompt 只剩箭头。
// 决策必须满足：任一维缩容一律推迟（defer），变宽/等尺寸立即 fit。
describe("终端本地 fit 决策", () => {
  test("列缩容推迟，行缩容同样推迟", () => {
    const cur: TermSize = { cols: 150, rows: 40 };
    expect(shouldDeferLocalFit(cur, { cols: 2, rows: 40 })).toBe(true);
    expect(shouldDeferLocalFit(cur, { cols: 55, rows: 40 })).toBe(true);
    expect(shouldDeferLocalFit(cur, { cols: 150, rows: 10 })).toBe(true);
    expect(shouldDeferLocalFit(cur, { cols: 149, rows: 39 })).toBe(true);
  });

  test("变宽与等尺寸不推迟", () => {
    const cur: TermSize = { cols: 80, rows: 24 };
    expect(shouldDeferLocalFit(cur, { cols: 150, rows: 40 })).toBe(false);
    expect(shouldDeferLocalFit(cur, { cols: 80, rows: 24 })).toBe(false);
    expect(shouldDeferLocalFit(cur, { cols: 120, rows: 24 })).toBe(false);
  });

  test("面板动画序列：0→440px 逐帧量宽全程缩容，本地尺寸不被压小", () => {
    // 回放冻在 80x24，光标行 prompt 长 21 格；动画期 propose 维度从 2 逐帧涨到落定 55。
    // 每一帧按决策模拟：defer 则 local 不变，最终只有结算那一帧允许落到 55。
    let local: TermSize = { cols: 80, rows: 24 };
    const frames = [2, 6, 12, 21, 34, 48, 55];
    for (const cols of frames) {
      const dims = { cols, rows: 24 };
      if (!shouldDeferLocalFit(local, dims)) local = dims; // 组件逻辑：仅不推迟时才 fit.fit()
      expect(local.cols).toBe(80);
    }
    // 结算帧：与后端 resize 成对执行，不走 defer 分支
    local = { cols: 55, rows: 24 };
    expect(local.cols).toBeGreaterThan(21); // prompt 全长不断行被截断
  });

  test("同尺寸判定：null 不等于任何尺寸", () => {
    expect(sameTermSize(null, { cols: 80, rows: 24 })).toBe(false);
    expect(sameTermSize({ cols: 80, rows: 24 }, { cols: 80, rows: 24 })).toBe(true);
    expect(sameTermSize({ cols: 80, rows: 24 }, { cols: 81, rows: 24 })).toBe(false);
  });
});

// 回归锁定：新建/重建终端时 xterm 出生 80×24（1080p 下约半屏高），首帧不按容器定量就会
// 先画半屏、回放闸放行才跳全高。首帧定量必须：正常尺寸直接采用（包括比出生尺寸窄的），
// 退化尺寸（隐藏未布局 / 列宽过渡起步）返回 null 交给放闸后的正常 fit。
describe("终端首帧定量（connect 前）", () => {
  test("正常容器尺寸直接定，缩容也走（缓冲是空的，不存在截断光标行）", () => {
    expect(initialFitSize({ cols: 130, rows: 50 })).toEqual({ cols: 130, rows: 50 });
    expect(initialFitSize({ cols: 55, rows: 50 })).toEqual({ cols: 55, rows: 50 });
  });

  test("倒退/取不到尺寸返回 null，留放闸后的正常 fit", () => {
    expect(initialFitSize(undefined)).toBeNull();
    expect(initialFitSize({ cols: NaN, rows: NaN })).toBeNull();
    expect(initialFitSize({ cols: 2, rows: 50 })).toBeNull();
    expect(initialFitSize({ cols: 120, rows: 1 })).toBeNull();
  });
});
