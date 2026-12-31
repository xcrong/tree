import { describe, expect, test } from "bun:test";
import { resolveSettingsInitialTab } from "./Settings";

// 设置页默认 tab：有供应商落「通用」，无供应商落「供应商」，显式 initialTab 恒优先。
describe("resolveSettingsInitialTab", () => {
  test("缺省且已有供应商：落通用", () => {
    expect(resolveSettingsInitialTab(undefined, 1)).toBe("general");
    expect(resolveSettingsInitialTab(undefined, 5)).toBe("general");
  });
  test("缺省且无供应商：落供应商（新用户先配供应商）", () => {
    expect(resolveSettingsInitialTab(undefined, 0)).toBe("providers");
  });
  test("显式 initialTab 不受供应商数量影响", () => {
    expect(resolveSettingsInitialTab("providers", 3)).toBe("providers");
    expect(resolveSettingsInitialTab("update", 0)).toBe("update");
    expect(resolveSettingsInitialTab("general", 0)).toBe("general");
  });
});
