import { describe, expect, test } from "bun:test";
import { liveKey, tailKey } from "./streamKeys";

// 回归：BlockStream 曾两子共用 key={thread.id}，选中谁 console 就刷谁的 duplicate key（th_111/th_112）。
describe("streamKeys", () => {
  test("同会话两子 key 互异（修前都是 thread.id，Set 去重即露馅）", () => {
    for (const id of ["th_111", "th_112"]) {
      expect(liveKey(id)).not.toBe(tailKey(id));
    }
  });

  test("切会话两者都变（保留原来 key 跟 thread 走的重挂语义）", () => {
    expect(liveKey("th_111")).not.toBe(liveKey("th_112"));
    expect(tailKey("th_111")).not.toBe(tailKey("th_112"));
  });
});
