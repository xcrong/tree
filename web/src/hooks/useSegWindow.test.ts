import { beforeEach, describe, expect, test } from "bun:test";
import {
  clearSegHeightCaches,
  estimateHeight,
  recordSegHeight,
  segPlaceholderHeight,
  SEG_ESTIMATE_PX,
} from "./useSegWindow";

// 复现：跑中的长 turn 段（几千 px）混进高度样本后，未访段的占位被均值拉爆到远超真高，
// 挂上（高度骤减）把它顶出 1200px 退出带 → 卸载（占位弹回巨型）→ 落回 600px 进入带 → 再挂上……
// 挂载/卸载无限翻面，整页上下疯抖。故占位估值必须抗单点异常（中位数），
// 且有实测的段占位恒等于它挂上时的高（卸载不改变布局，翻面链断掉）。
describe("未访段占位不被单个巨型段拉爆", () => {
  beforeEach(() => clearSegHeightCaches());

  test("混进一个巨型段，估算仍贴常规段（中位数，不是均值）", () => {
    recordSegHeight("T1", "a", 320);
    recordSegHeight("T1", "b", 360);
    recordSegHeight("T1", "giant", 6000);
    // 均值会算成 2227px：与常规段差 ~1900px，远超 600px 迟滞带，挂载/卸载就会来回翻。
    expect(estimateHeight("T1")).toBe(360);
  });

  test("挂过的段占位就是它挂上时的高，不再被估值左右", () => {
    recordSegHeight("T1", "giant", 6000);
    recordSegHeight("T1", "s", 240);
    expect(segPlaceholderHeight("T1", "s")).toBe(240);
    // 重测（真进过视口渲染出真高）后占位跟着改，与挂载高始终一致。
    recordSegHeight("T1", "s", 520);
    expect(segPlaceholderHeight("T1", "s")).toBe(520);
  });

  test("没有样本时回落到 240px 常量", () => {
    expect(estimateHeight("T2")).toBe(SEG_ESTIMATE_PX);
    expect(segPlaceholderHeight("T2", "x")).toBe(SEG_ESTIMATE_PX);
  });
});
