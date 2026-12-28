import { beforeEach, describe, expect, test } from "bun:test";
import {
  clearSegHeightCaches,
  hasSegHeight,
  recordSegHeight,
  segPlaceholderHeight,
  SEG_ESTIMATE_PX,
} from "./useSegWindow";

// 复现：段窗口化拿「别段的高度」给未访段估占位（曾用均值、后改中位数），一次新样本落账
// 就让全部未访段占位整体跳千余 px（实测总高 5869 → 17569），流式期 .scroll 又关了
// scroll anchoring，视口直接落进空白占位盒、自动跟随也随之松手（截图里两轮相隔一屏空白）。
// 故占位只认实测：未实测的段不卸载（见 isMounted），卸载态占位恒等于它挂上时的高。
describe("段占位只认实测高，不做跨段估值", () => {
  beforeEach(() => clearSegHeightCaches());

  test("recordSegHeight：首次落账返回 true（据此补一次重渲染让它可卸载），改高返回 false", () => {
    expect(recordSegHeight("T1", "a", 320)).toBe(true);
    expect(recordSegHeight("T1", "a", 320)).toBe(false);
    expect(recordSegHeight("T1", "a", 420)).toBe(false);
    expect(recordSegHeight("T1", "b", 360)).toBe(true);
  });

  test("hasSegHeight：只有落过实测高的段才算已测", () => {
    expect(hasSegHeight("T2", "x")).toBe(false);
    expect(recordSegHeight("T2", "x", 100)).toBe(true);
    expect(hasSegHeight("T2", "x")).toBe(true);
  });

  test("占位恒等于该段实测高，不被别的巨型段带偏；没实测才落 240px 兜底", () => {
    recordSegHeight("T3", "giant", 6000);
    recordSegHeight("T3", "s", 240);
    expect(segPlaceholderHeight("T3", "s")).toBe(240);
    // 重测（真挂上复测）后占位跟着改，与挂载高始终一致。
    recordSegHeight("T3", "s", 520);
    expect(segPlaceholderHeight("T3", "s")).toBe(520);
    // 另一个未测段不会因为同线程有个 6000px 巨型段就被带偏。
    expect(segPlaceholderHeight("T3", "unmeasured")).toBe(SEG_ESTIMATE_PX);
  });

  test("清缓存（改宽度）后回到未测态：全部段须重测，期间一律不卸载", () => {
    recordSegHeight("T4", "k", 700);
    expect(hasSegHeight("T4", "k")).toBe(true);
    clearSegHeightCaches();
    expect(hasSegHeight("T4", "k")).toBe(false);
  });
});
