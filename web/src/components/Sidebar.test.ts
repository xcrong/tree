import { describe, expect, test } from "bun:test";
import { clampSidebarWidth } from "./Sidebar";

// 侧栏宽度夹紧：默认 260、上下限 180–480；未存过（0/NaN/Infinity）回默认而不是下限。
describe("clampSidebarWidth", () => {
  test("非有限值与未存过回默认 260（不是下限 180）", () => {
    expect(clampSidebarWidth(0)).toBe(260);
    expect(clampSidebarWidth(-10)).toBe(260);
    expect(clampSidebarWidth(Number.NaN)).toBe(260);
    expect(clampSidebarWidth(Number.POSITIVE_INFINITY)).toBe(260);
  });

  test("区间内取整保留，越界收到 180–480", () => {
    expect(clampSidebarWidth(260)).toBe(260);
    expect(clampSidebarWidth(321.4)).toBe(321);
    expect(clampSidebarWidth(179)).toBe(180);
    expect(clampSidebarWidth(481)).toBe(480);
    expect(clampSidebarWidth(10000)).toBe(480);
  });
});
