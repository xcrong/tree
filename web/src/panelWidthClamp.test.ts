import { describe, expect, test } from "bun:test";
import { clampRightPanelWidth } from "./components/RightTerminalPanel";
import { clampSidebarWidth } from "./components/Sidebar";

// w<=0 只来自未存过宽度（""→Number=0）：回默认宽而不是下限，用户拖拽也拖不出 0。
describe("面板/侧栏宽度 clamp 默认值", () => {
  test("右侧面板：0/负数/NaN 回默认 440，界内钳制到 320–640", () => {
    expect(clampRightPanelWidth(0)).toBe(440);
    expect(clampRightPanelWidth(-1)).toBe(440);
    expect(clampRightPanelWidth(Number.NaN)).toBe(440);
    expect(clampRightPanelWidth(100)).toBe(320);
    expect(clampRightPanelWidth(10000)).toBe(640);
    expect(clampRightPanelWidth(440.4)).toBe(440);
  });

  test("侧栏：0/负数/NaN 回默认 260，界内钳制到 180–480", () => {
    expect(clampSidebarWidth(0)).toBe(260);
    expect(clampSidebarWidth(-1)).toBe(260);
    expect(clampSidebarWidth(Number.NaN)).toBe(260);
    expect(clampSidebarWidth(100)).toBe(180);
    expect(clampSidebarWidth(10000)).toBe(480);
    expect(clampSidebarWidth(260.6)).toBe(261);
  });
});
