import { describe, expect, test } from "bun:test";
import type { Branch, Thread } from "../types";
import { displayOrder, neighborAfterDelete, upsertThread } from "./threads";

function thread(id: string, opts?: Partial<Thread>): Thread {
  return {
    id,
    branchId: "br_1",
    kind: "worker",
    title: "NewThread",
    status: "pending",
    children: [],
    messages: [],
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...opts,
  };
}

function branch(id: string): Branch {
  return { id, title: id, threadIds: [], workspaces: [] };
}

// 最小复现：点“新建 Thread”后 POST 回包前 SSE thread.created 先到并已追加，
// POST 回包再追加同 id 时不得重复（刷新即恢复正常，说明服务端只有一条，
// 多出来的是客户端裸追加的幻影）。
describe("upsertThread", () => {
  test("SSE 先到 + POST 后到同 id：只替换不重复", () => {
    const sseFirst = thread("th_2");
    const postLater = thread("th_2");
    let list: Thread[] = [thread("th_1")];
    list = upsertThread(list, sseFirst);
    list = upsertThread(list, postLater);
    expect(list.filter((t) => t.id === "th_2")).toHaveLength(1);
    expect(list).toHaveLength(2);
  });

  test("新 id 正常追加", () => {
    const list = upsertThread([thread("th_1")], thread("th_2"));
    expect(list).toHaveLength(2);
    expect(list[1].id).toBe("th_2");
  });

  test("已存在 id 用新快照替换", () => {
    const list = upsertThread([thread("th_1")], { ...thread("th_1"), status: "running" });
    expect(list).toHaveLength(1);
    expect(list[0].status).toBe("running");
  });
});

// 最小复现：删最后一个 Thread，焦点应落到紧挨着上面的存活项，而不是第一个。
// 现状 handleDelete 取 vis[0]，删哪个都跳首个。
describe("neighborAfterDelete", () => {
  test("删末尾选中上面紧挨的", () => {
    const order = [thread("th_1"), thread("th_2"), thread("th_3")];
    expect(neighborAfterDelete(order, new Set(["th_3"]), "th_3")).toBe("th_2");
  });

  test("删首个选中下面的", () => {
    const order = [thread("th_1"), thread("th_2")];
    expect(neighborAfterDelete(order, new Set(["th_1"]), "th_1")).toBe("th_2");
  });

  test("删中间选中上面的", () => {
    const order = [thread("th_1"), thread("th_2"), thread("th_3")];
    expect(neighborAfterDelete(order, new Set(["th_2"]), "th_2")).toBe("th_1");
  });

  test("级联删跳过一并删除的子", () => {
    const order = [thread("th_1"), thread("th_2"), thread("th_3")];
    expect(neighborAfterDelete(order, new Set(["th_2", "th_3"]), "th_2")).toBe("th_1");
  });

  test("删光返回空", () => {
    const order = [thread("th_1")];
    expect(neighborAfterDelete(order, new Set(["th_1"]), "th_1")).toBe("");
  });
});

describe("displayOrder", () => {
  test("按筐序排，子跟在父后面", () => {
    const branches = [branch("br_1"), branch("br_2")];
    const parent = thread("th_1", { branchId: "br_1", children: ["th_3"] });
    const kid = thread("th_3", { branchId: "br_1", parentThreadId: "th_1" });
    const other = thread("th_2", { branchId: "br_2" });
    // 数组序打乱，展示序应按筐排、子随父
    expect(displayOrder(branches, [other, kid, parent], true).map((t) => t.id)).toEqual([
      "th_1",
      "th_3",
      "th_2",
    ]);
  });

  test("不看归档时过滤归档项", () => {
    const branches = [branch("br_1")];
    const list = [thread("th_1"), thread("th_2", { status: "archived" })];
    expect(displayOrder(branches, list, false).map((t) => t.id)).toEqual(["th_1"]);
  });

  test("多子会话新的在上", () => {
    const branches = [branch("br_1")];
    const parent = thread("th_1", { branchId: "br_1" });
    const oldKid = thread("th_3", { branchId: "br_1", parentThreadId: "th_1" });
    const newKid = thread("th_4", { branchId: "br_1", parentThreadId: "th_1" });
    // 输入为旧→新（后端 Children append 序），展示应为新→旧
    expect(displayOrder(branches, [parent, oldKid, newKid], true).map((t) => t.id)).toEqual([
      "th_1",
      "th_4",
      "th_3",
    ]);
  });
});
