import { describe, expect, test } from "bun:test";
import { snapshotForThread } from "./gitContextSnap";

// 跨 Thread 串台回归：A 的 git/context 快照在切到 B 后不得继续展示，
// 否则底栏分支、+/- 行数、容量占比乃至推拉确认文案都是 A 的，动作却打在 B 的工作区。
describe("snapshotForThread", () => {
  test("同一 Thread 沿用旧值（轮询间隙防闪烁）", () => {
    expect(snapshotForThread({ tid: "th_a", v: { branch: "main" } }, "th_a")).toEqual({
      branch: "main",
    });
  });

  test("tid 不匹配视为无数据，不沿用", () => {
    expect(snapshotForThread({ tid: "th_a", v: { branch: "main" } }, "th_b")).toBeNull();
  });

  test("同 tid 的空值保持空", () => {
    expect(snapshotForThread({ tid: "th_a", v: null }, "th_a")).toBeNull();
  });
});
