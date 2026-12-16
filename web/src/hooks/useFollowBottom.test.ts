import { describe, expect, test } from "bun:test";
import { BOTTOM_GAP, FOLLOW_GAP, RESUME_GAP, nextFollowing, shouldShowBackToBottom } from "./useFollowBottom";

// 跟随状态机口径：迟滞双阈值——上滚立即松手，距底 80 内才恢复，中间带保持原状。
describe("nextFollowing", () => {
  test("初值语义：默认跟随，远离底部的 gap 只保持不变、不自行关跟随", () => {
    expect(nextFollowing(true, { type: "gap", gap: 500 })).toBe(true);
  });

  test("scrollUp / wheelUp 都置 false（已松手保持）", () => {
    expect(nextFollowing(true, { type: "scrollUp" })).toBe(false);
    expect(nextFollowing(false, { type: "scrollUp" })).toBe(false);
    expect(nextFollowing(true, { type: "wheelUp" })).toBe(false);
    expect(nextFollowing(false, { type: "wheelUp" })).toBe(false);
  });

  test("gap<=80（边界含 80）置 true", () => {
    expect(nextFollowing(false, { type: "gap", gap: 0 })).toBe(true);
    expect(nextFollowing(false, { type: "gap", gap: RESUME_GAP })).toBe(true);
    expect(nextFollowing(true, { type: "gap", gap: RESUME_GAP })).toBe(true);
  });

  test("80<gap<=160 迟滞带保持 prev（两态各验）", () => {
    expect(nextFollowing(true, { type: "gap", gap: RESUME_GAP + 1 })).toBe(true);
    expect(nextFollowing(true, { type: "gap", gap: FOLLOW_GAP })).toBe(true);
    expect(nextFollowing(false, { type: "gap", gap: RESUME_GAP + 1 })).toBe(false);
    expect(nextFollowing(false, { type: "gap", gap: FOLLOW_GAP })).toBe(false);
  });

  test("gap>160 保持 prev", () => {
    expect(nextFollowing(true, { type: "gap", gap: FOLLOW_GAP + 1 })).toBe(true);
    expect(nextFollowing(false, { type: "gap", gap: FOLLOW_GAP + 1 })).toBe(false);
  });
});

describe("shouldShowBackToBottom", () => {
  test("边界：gap 正好 FOLLOW_GAP 不显示，超出 1px 即显示", () => {
    expect(shouldShowBackToBottom(FOLLOW_GAP)).toBe(false);
    expect(shouldShowBackToBottom(FOLLOW_GAP + 1)).toBe(true);
    expect(shouldShowBackToBottom(0)).toBe(false);
    expect(shouldShowBackToBottom(-12)).toBe(false);
  });
});

describe("阈值常量", () => {
  test("FOLLOW_GAP/BOTTOM_GAP=160、RESUME_GAP=80，恢复与跟随共用同一定义点", () => {
    expect(FOLLOW_GAP).toBe(160);
    expect(BOTTOM_GAP).toBe(FOLLOW_GAP);
    expect(RESUME_GAP).toBe(80);
  });
});
