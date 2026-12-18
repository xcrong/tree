import { describe, expect, test } from "bun:test";
import type { Thread } from "../types";
import { removeThreadSubtree } from "./threadDelete";

function thread(id: string, opts?: Partial<Thread>): Thread {
  return {
    id,
    branchId: "br_1",
    kind: "worker",
    title: "NewThread",
    status: "pending",
    children: [],
    messages: [],
    rev: 0,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...opts,
  };
}

// 删除竞态回归：DELETE 是磁盘级联删除，await 期间 SSE 可能已并发写入新 Thread。
// 回写若用点击时的 threads 闭包快照整表替换，就会把并发新增回滚掉（刷新才恢复）。
describe("removeThreadSubtree", () => {
  test("删除期间并发新增的无关 Thread 不被回滚", () => {
    const before = [thread("root"), thread("child", { parentThreadId: "root" })];
    // DELETE 在途，SSE thread.created 已把新 Thread 写进当前 state。
    const during = [...before, thread("new")];
    const { drop, next } = removeThreadSubtree(during, "root");
    expect([...drop].sort()).toEqual(["child", "root"]);
    expect(next.map((t) => t.id)).toEqual(["new"]);
  });

  test("子树已被 SSE 逐条摘掉时仍摘根且不动其余条目", () => {
    const { drop, next } = removeThreadSubtree([thread("other")], "root");
    expect([...drop]).toEqual(["root"]);
    expect(next.map((t) => t.id)).toEqual(["other"]);
  });
});
