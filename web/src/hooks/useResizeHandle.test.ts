import { describe, expect, test } from "bun:test";
import { resizeDragWidth, resizeKeyWidth } from "./useResizeHandle";

// 右缘把手（Sidebar）右拖加宽、左缘把手（RightTerminalPanel）左拖加宽，两者严格镜像。
describe("resizeDragWidth", () => {
  test("右缘：右拖 +dx、左拖 -dx", () => {
    expect(resizeDragWidth("right", 260, 100, 140)).toBe(300);
    expect(resizeDragWidth("right", 260, 100, 70)).toBe(230);
  });

  test("左缘：左拖 +dx、右拖 -dx", () => {
    expect(resizeDragWidth("left", 440, 100, 60)).toBe(480);
    expect(resizeDragWidth("left", 440, 100, 130)).toBe(410);
  });
});

describe("resizeKeyWidth", () => {
  test("右缘：→ 加宽、← 收窄，步长 10 / Shift 50", () => {
    expect(resizeKeyWidth("right", 260, "ArrowRight", false)).toBe(270);
    expect(resizeKeyWidth("right", 260, "ArrowLeft", false)).toBe(250);
    expect(resizeKeyWidth("right", 260, "ArrowRight", true)).toBe(310);
    expect(resizeKeyWidth("right", 260, "ArrowLeft", true)).toBe(210);
  });

  test("左缘：← 加宽、→ 收窄，步长 10 / Shift 50", () => {
    expect(resizeKeyWidth("left", 440, "ArrowLeft", false)).toBe(450);
    expect(resizeKeyWidth("left", 440, "ArrowRight", false)).toBe(430);
    expect(resizeKeyWidth("left", 440, "ArrowLeft", true)).toBe(490);
    expect(resizeKeyWidth("left", 440, "ArrowRight", true)).toBe(390);
  });

  test("非方向键返回 null", () => {
    expect(resizeKeyWidth("right", 260, "Enter", false)).toBeNull();
    expect(resizeKeyWidth("left", 440, "ArrowUp", true)).toBeNull();
  });
});
