import { describe, expect, test } from "bun:test";
import type { Branch, Thread } from "../types";
import { armedTargetAlive } from "./useDeleteConfirmPopover";

const th = (p: Partial<Thread>): Thread => ({
  id: "t",
  branchId: "b",
  kind: "worker",
  title: "",
  status: "succeeded",
  children: [],
  rev: 0,
  summary: "",
  workspaces: [],
  thinkingEffort: "",
  ...p,
});

const br = (p: Partial<Branch>): Branch => ({
  id: "b",
  title: "",
  archived: false,
  threadIds: [],
  activeThreadCount: 0,
  workspaces: [],
  ...p,
});

describe("armedTargetAlive", () => {
  test("thread stays armed across list array replacement", () => {
    const a = [th({ id: "t1" })];
    const b = [th({ id: "t1" })];
    expect(armedTargetAlive("thread", "t1", { threads: b, allThreads: a })).toBe(true);
  });

  test("thread disappears when removed", () => {
    expect(armedTargetAlive("thread", "gone", { threads: [th({ id: "t1" })] })).toBe(false);
  });

  test("thread becomes running invalidates confirm", () => {
    expect(armedTargetAlive("thread", "t1", { threads: [th({ id: "t1", status: "running" })] })).toBe(false);
  });

  test("branch stays armed across array replacement", () => {
    expect(
      armedTargetAlive("branch", "b1", { branches: [br({ id: "b1" })], allThreads: [th({ branchId: "b1" })] }),
    ).toBe(true);
  });

  test("branch invalidates when missing or has running thread", () => {
    expect(armedTargetAlive("branch", "gone", { branches: [br({ id: "b1" })] })).toBe(false);
    expect(
      armedTargetAlive("branch", "b1", {
        branches: [br({ id: "b1" })],
        allThreads: [th({ branchId: "b1", status: "running" })],
      }),
    ).toBe(false);
  });
});
