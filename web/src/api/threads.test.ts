import { describe, expect, test } from "bun:test";
import type { Branch, Thread } from "../types";
import { applyResidentLimit, displayOrder, neighborAfterDelete, partitionArchived, reconcileThreads, stripThread, upsertThread } from "./threads";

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
  test("按Branch 序排，子跟在父后面", () => {
    const branches = [branch("br_1"), branch("br_2")];
    const parent = thread("th_1", { branchId: "br_1", children: ["th_3"] });
    const kid = thread("th_3", { branchId: "br_1", parentThreadId: "th_1" });
    const other = thread("th_2", { branchId: "br_2" });
    // 数组序打乱，展示序应按Branch排、子随父
    expect(displayOrder(branches, [other, kid, parent]).map((t) => t.id)).toEqual([
      "th_1",
      "th_3",
      "th_2",
    ]);
  });

  test("归档项无条件过滤", () => {
    const branches = [branch("br_1")];
    const list = [thread("th_1"), thread("th_2", { status: "archived" })];
    expect(displayOrder(branches, list).map((t) => t.id)).toEqual(["th_1"]);
  });

  test("多个 SubThread 新的在上", () => {
    const branches = [branch("br_1")];
    const parent = thread("th_1", { branchId: "br_1" });
    const oldKid = thread("th_3", { branchId: "br_1", parentThreadId: "th_1" });
    const newKid = thread("th_4", { branchId: "br_1", parentThreadId: "th_1" });
    // 输入为旧→新（后端 Children append 序），展示应为新→旧
    expect(displayOrder(branches, [parent, oldKid, newKid]).map((t) => t.id)).toEqual([
      "th_1",
      "th_4",
      "th_3",
    ]);
  });

  test("父→子→孙三级 DFS，孙在序内", () => {
    const branches = [branch("br_1")];
    const parent = thread("th_1", { branchId: "br_1" });
    const kid = thread("th_2", { branchId: "br_1", parentThreadId: "th_1" });
    const grandkid = thread("th_3", { branchId: "br_1", parentThreadId: "th_2" });
    expect(displayOrder(branches, [grandkid, kid, parent]).map((t) => t.id)).toEqual([
      "th_1",
      "th_2",
      "th_3",
    ]);
  });
});

describe("partitionArchived", () => {
  test("按 status 拆活跃/归档，保持原序", () => {
    const list = [
      thread("th_1"),
      thread("th_2", { status: "archived" }),
      thread("th_3"),
      thread("th_4", { status: "archived" }),
    ];
    const { active, archived } = partitionArchived(list);
    expect(active.map((t) => t.id)).toEqual(["th_1", "th_3"]);
    expect(archived.map((t) => t.id)).toEqual(["th_2", "th_4"]);
  });

  test("归档父+活跃子按各自 status 拆到两份", () => {
    const parent = thread("th_1", { status: "archived" });
    const kid = thread("th_2", { parentThreadId: "th_1" });
    const { active, archived } = partitionArchived([parent, kid]);
    expect(active.map((t) => t.id)).toEqual(["th_2"]);
    expect(archived.map((t) => t.id)).toEqual(["th_1"]);
  });

  test("空列表回两空数组", () => {
    expect(partitionArchived([])).toEqual({ active: [], archived: [] });
  });
});

function fullThread(id: string, opts?: Partial<Thread>): Thread {
  return thread(id, {
    messages: [
      {
        Role: "user",
        Blocks: [{ Kind: "text", Text: "hi", ToolID: "", Name: "", Args: "", IsErr: false }],
      },
    ],
    draft: { type: "doc", content: [{ type: "paragraph" }] },
    ...opts,
  });
}

describe("stripThread", () => {
  test("剥离 messages 与 draft，其余字段保留且不改原对象", () => {
    const full = fullThread("th_1", { title: "标题" });
    const stripped = stripThread(full);
    expect(stripped.messages).toBeUndefined();
    expect(stripped.draft).toBeUndefined();
    expect(stripped.id).toBe("th_1");
    expect(stripped.title).toBe("标题");
    expect(full.messages).toHaveLength(1);
    expect(full.draft).toBeDefined();
  });

  test("摘要态原样返回同一引用", () => {
    const summary = thread("th_2", { messages: undefined });
    expect(stripThread(summary)).toBe(summary);
  });
});

describe("applyResidentLimit", () => {
  test("keep 外剥离，keep 内与摘要条目保引用", () => {
    const kept = fullThread("th_1");
    const evicted = fullThread("th_2");
    const summary = thread("th_3", { messages: undefined });
    const list = [kept, evicted, summary];
    const next = applyResidentLimit(list, new Set(["th_1"]));
    expect(next).not.toBe(list);
    expect(next[0]).toBe(kept);
    expect(next[1].messages).toBeUndefined();
    expect(next[2]).toBe(summary);
  });

  test("无条目被剥时返回原数组引用", () => {
    const list = [fullThread("th_1"), thread("th_2", { messages: undefined })];
    expect(applyResidentLimit(list, ["th_1"])).toBe(list);
  });
});

// 最小复现：SSE 断线重连后的对账。后端断线期丢的终态事件不会补发，
// 对账拉回真值摘要后发现 status 早已不是 running；但本地驻留的全量消息与草稿不能因此被洗掉
// （洗掉就是正在看的 Thread 历史清空、滚动位置重置、输入被清）。
describe("reconcileThreads", () => {
  test("驻留保本地 messages 与 draft，只同步真值摘要字段", () => {
    const local = fullThread("th_1", { status: "running", messageCount: 1 });
    const fresh = thread("th_1", { messages: undefined, status: "succeeded", messageCount: 7 });
    const next = reconcileThreads([local], [fresh], new Set());
    expect(next).toHaveLength(1);
    expect(next[0].status).toBe("succeeded");
    expect(next[0].messageCount).toBe(7);
    expect(next[0].messages).toBe(local.messages);
    expect(next[0].draft).toEqual(local.draft);
  });

  test("非驻留直接换成真值摘要，不带本地旧字段", () => {
    const local = thread("th_2", { messages: undefined, status: "running" });
    const fresh = thread("th_2", { messages: undefined, status: "failed" });
    const next = reconcileThreads([local], [fresh], new Set());
    expect(next[0]).toBe(fresh);
    expect(next[0].status).toBe("failed");
  });

  test("gone 集丢弃、未参与对账的本地条目（摘要拉取失败）保留", () => {
    const kept = fullThread("th_3");
    const next = reconcileThreads(
      [fullThread("th_1"), fullThread("th_2"), kept],
      [thread("th_1", { messages: undefined })],
      new Set(["th_2"]),
    );
    expect(next.map((t) => t.id)).toEqual(["th_1", "th_3"]);
    expect(next[1]).toBe(kept);
  });

  test("真值新增的 Thread 入列，本地其余条目（未参与对账/不在 gone）保留", () => {
    const local = fullThread("th_1");
    const fresh = thread("th_9", { messages: undefined });
    const next = reconcileThreads([local], [fresh], new Set());
    expect(next.map((t) => t.id)).toEqual(["th_9", "th_1"]);
    expect(next[1]).toBe(local);
  });
});
