import { describe, expect, test } from "bun:test";
import { railVisibleIds } from "./railLayout";

describe("railVisibleIds 边注栏可见口径", () => {
  const items = [
    { id: "open-anchored", status: "open" as const, anchored: true },
    { id: "open-offpage", status: "open" as const, anchored: false },
    { id: "resolved-anchored", status: "resolved" as const, anchored: true },
    { id: "resolved-offpage", status: "resolved" as const, anchored: false },
  ];
  test("只显未解决且锚在当前 DOM 的", () => {
    expect([...railVisibleIds(items, null)]).toEqual(["open-anchored"]);
  });
  test("active 已解决单卡显形（可重新打开），锚不在 DOM 仍不显", () => {
    expect([...railVisibleIds(items, "resolved-anchored")].sort()).toEqual(["open-anchored", "resolved-anchored"]);
    expect([...railVisibleIds(items, "resolved-offpage")]).toEqual(["open-anchored"]);
  });
});
