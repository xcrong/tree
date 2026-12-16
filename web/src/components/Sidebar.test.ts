import { describe, expect, test } from "bun:test";
import { archivedForcedKey, archivedOpenAfterForcedChange } from "./Sidebar";

// 已归档分区开合：选中归档项/搜索命中归档时自动展开（新强制键到达才顶开），
// 但同一强制态下用户点标题手动折叠必须生效、不被再次顶开（曾恒顶开、点了没反应）。
describe("archivedForcedKey", () => {
  test("无强制信号回 null，选中归档项按 id 成键，搜索命中优先成 search 键", () => {
    expect(archivedForcedKey(false, false, null)).toBeNull();
    expect(archivedForcedKey(false, false, "th_a")).toBe("sel:th_a");
    expect(archivedForcedKey(true, true, null)).toBe("search");
    expect(archivedForcedKey(true, true, "th_a")).toBe("search");
    expect(archivedForcedKey(true, false, "th_a")).toBe("sel:th_a");
  });
});

describe("archivedOpenAfterForcedChange", () => {
  // 复刻 Sidebar 渲染期状态机：forcedKey 变化才调本函数，header 点击直接翻转 open。
  test("选中归档项自动展开，手动折叠后同一强制态不再顶开；强制态离开再回来重新展开", () => {
    let open = false;
    let prev: string | null = null;
    const render = (forced: string | null) => {
      if (prev !== forced) {
        open = archivedOpenAfterForcedChange(prev, forced, open);
        prev = forced;
      }
      return open;
    };
    const toggle = () => {
      open = !open;
      return open;
    };

    expect(render("sel:th_a")).toBe(true); // 点选/恢复到归档项：自动展开
    expect(toggle()).toBe(false); // 点「已归档」标题折叠
    expect(render("sel:th_a")).toBe(false); // 同一选中态重渲不被顶开（原 bug）
    expect(render(null)).toBe(false); // 切到活跃项：强制解除，保持折叠
    expect(render("sel:th_a")).toBe(true); // 再次选中同一归档项：重新展开
    expect(toggle()).toBe(false);
    expect(render("sel:th_b")).toBe(true); // 换选另一归档项：新强制键顶开
  });

  test("搜索命中归档同口径：新搜索会话顶开，折叠后同会话不顶开", () => {
    let open = false;
    let prev: string | null = null;
    const render = (forced: string | null) => {
      if (prev !== forced) {
        open = archivedOpenAfterForcedChange(prev, forced, open);
        prev = forced;
      }
      return open;
    };
    expect(render("search")).toBe(true);
    open = !open;
    expect(render("search")).toBe(false);
    expect(render(null)).toBe(false);
    expect(render("search")).toBe(true);
  });

  test("无强制信号时不改开合，用户手动开合说了算", () => {
    expect(archivedOpenAfterForcedChange(null, null, true)).toBe(true);
    expect(archivedOpenAfterForcedChange("sel:th_a", null, false)).toBe(false);
    expect(archivedOpenAfterForcedChange(null, null, false)).toBe(false);
  });
});
