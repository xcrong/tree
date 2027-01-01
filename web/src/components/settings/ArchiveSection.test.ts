import { describe, expect, test } from "bun:test";
import type { Branch, Thread } from "../../types";
import { groupArchivedThreads } from "./archiveGroups";

function thread(over: Partial<Thread> & { id: string; branchId: string }): Thread {
  return {
    kind: "worker",
    title: "",
    status: "archived",
    children: [],
    rev: 0,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...over,
  };
}

function branch(id: string, title: string): Branch {
  return { id, title, threadIds: [], activeThreadCount: 0, workspaces: [] };
}

// 归档管理分组：顺序跟 branches 走（不是按输入 thread 顺序），未知 Branch 走兜底组不丢数据。
describe("groupArchivedThreads", () => {
  const branches = [branch("b1", "Alpha"), branch("b2", "Beta"), branch("b3", "Gamma")];
  const archived = [
    thread({ id: "t1", branchId: "b2", title: "beta one" }),
    thread({ id: "t2", branchId: "b1", title: "alpha one" }),
    thread({ id: "t3", branchId: "b2", title: "beta two" }),
  ];

  test("分组保持 branches 顺序，组内保持归档输入顺序，空 Branch 不入列", () => {
    const groups = groupArchivedThreads(branches, archived, "");
    expect(groups.map((g) => g.label)).toEqual(["Alpha", "Beta"]);
    expect(groups[0].threads.map((t) => t.id)).toEqual(["t2"]);
    expect(groups[1].threads.map((t) => t.id)).toEqual(["t1", "t3"]);
    expect(groups[0].branch?.id).toBe("b1");
  });

  test("branchId 不在 branches 里的归档 Thread 进兜底组（标签取 branchId），不静默消失", () => {
    const extra = [
      ...archived,
      thread({ id: "t4", branchId: "b_gone", title: "orphan" }),
      thread({ id: "t5", branchId: "", title: "no branch" }),
    ];
    const groups = groupArchivedThreads(branches, extra, "");
    expect(groups.map((g) => g.label)).toEqual(["Alpha", "Beta", "b_gone", "临时 Branch"]);
    const gone = groups.find((g) => g.key === "b_gone");
    expect(gone?.branch).toBeUndefined();
    expect(gone?.threads.map((t) => t.id)).toEqual(["t4"]);
    expect(groups.find((g) => g.key === "")?.threads.map((t) => t.id)).toEqual(["t5"]);
  });

  test("搜索按 Thread 标题/id 与 Branch 标题过滤（大小写不敏感）", () => {
    // Branch 标题命中：整组保留
    const byBranch = groupArchivedThreads(branches, archived, "ALPHA");
    expect(byBranch.map((g) => g.label)).toEqual(["Alpha"]);
    expect(byBranch[0].threads.map((t) => t.id)).toEqual(["t2"]);
    // Thread 标题命中：只留命中的行
    const byTitle = groupArchivedThreads(branches, archived, "two");
    expect(byTitle.map((g) => g.label)).toEqual(["Beta"]);
    expect(byTitle[0].threads.map((t) => t.id)).toEqual(["t3"]);
    // id 命中
    const byId = groupArchivedThreads(branches, archived, "T1");
    expect(byId.map((g) => g.label)).toEqual(["Beta"]);
    expect(byId[0].threads.map((t) => t.id)).toEqual(["t1"]);
    // 无命中 → 空组列表
    expect(groupArchivedThreads(branches, archived, "nope")).toEqual([]);
  });

  test("没有归档 Thread 时返回空列表", () => {
    expect(groupArchivedThreads(branches, [], "")).toEqual([]);
  });
});
