import { describe, expect, test } from "bun:test";
import type { Thread } from "../types";
import { upsertThread } from "./threads";

function thread(id: string): Thread {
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
  };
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
