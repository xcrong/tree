import { describe, expect, test } from "bun:test";
import type { Branch, Thread } from "../types";
import { acceptSnapshot, applyResidentLimit, canApplyAppendPatch, displayOrder, landThreadFull, mergePagedSnapshot, mergeResidentSummary, neighborAfterArchive, neighborAfterDelete, partitionArchived, prependThreadPage, replaceThread, stripThread, upsertThread } from "./threads";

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

function branch(id: string): Branch {
  return { id, title: id, archived: false, threadIds: [], activeThreadCount: 0, workspaces: [] };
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

describe("neighborAfterArchive", () => {
  test("归档当前 SubThread 的父 Thread 时，焦点落到活跃邻位而不是归档项", () => {
    const branches = [branch("br_1")];
    const parent = thread("th_parent");
    const child = thread("th_child", { parentThreadId: "th_parent" });
    const next = thread("th_next");
    expect(neighborAfterArchive(branches, [parent, child, next], "th_parent", "th_child")).toBe("th_next");
  });

  test("归档未选中的 Thread 不改变焦点", () => {
    const branches = [branch("br_1")];
    expect(neighborAfterArchive(branches, [thread("th_1"), thread("th_2")], "th_2", "th_1")).toBeNull();
  });

  test("归档唯一选中 Thread 时清空焦点", () => {
    const branches = [branch("br_1")];
    expect(neighborAfterArchive(branches, [thread("th_1")], "th_1", "th_1")).toBe("");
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

// 最小复现：重启/重连后补拉的全量快照可能比本地旧（事件先到、快照后到），
// 旧快照盖上来就是把新落的消息回退。rev 守卫是唯一的挡板：新的放行、旧的不盖。
describe("rev 守卫", () => {
  test("收到更新的快照才覆盖，旧快照被拦", () => {
    const local = thread("th_1", { rev: 5, status: "running" });
    const stale = thread("th_1", { rev: 4, status: "succeeded" });
    const fresh = thread("th_1", { rev: 6, status: "succeeded" });
    expect(acceptSnapshot(local, stale)).toBe(false);
    expect(upsertThread([local], stale)[0]).toBe(local);
    expect(replaceThread([local], stale)[0]).toBe(local);
    expect(upsertThread([local], fresh)[0].status).toBe("succeeded");
    expect(replaceThread([local], fresh)[0].rev).toBe(6);
  });

  test("本地尚无该 Thread（首次加载，无 rev 可比）直接放行", () => {
    const fresh = thread("th_1", { rev: 1, status: "succeeded" });
    expect(acceptSnapshot(undefined, fresh)).toBe(true);
    expect(upsertThread([], fresh)[0].rev).toBe(1);
  });

  test("同 rev 快照不丢（幂等重拉）", () => {
    const local = thread("th_1", { rev: 7, status: "running" });
    const same = thread("th_1", { rev: 7, status: "succeeded" });
    expect(replaceThread([local], same)[0].status).toBe("succeeded");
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

describe("canApplyAppendPatch", () => {
  test("载荷正好是本地之后的尾部：可贴", () => {
    // 本地 4 条，载荷带 [assistant, toolresult] 2 条，服务端落盘后 6 条。
    expect(canApplyAppendPatch(4, 2, 6)).toBe(true);
    expect(canApplyAppendPatch(4, 1, 5)).toBe(true);
  });

  test("本地比服务端少（跑中 steer 补落、续跑上一轮 assistant 不进事件流）：不可贴", () => {
    // 服务端 6 条里有一条本地没有的 steer，只贴 2 条会让本地 6 条但位置错。
    expect(canApplyAppendPatch(3, 2, 6)).toBe(false);
  });

  test("本地多一条（工具执行期间落过全量快照，assistant 已被带过）：不可贴", () => {
    // 快照已带 assistant（本地 5 条），载荷又带了 [assistant, toolresult] → 会重复。
    expect(canApplyAppendPatch(5, 2, 6)).toBe(false);
  });

  test("缺 total 时不贴（宁可拉全量）", () => {
    expect(canApplyAppendPatch(4, 2, undefined)).toBe(false);
  });

  test("非驻留（无 messages）不受约束", () => {
    expect(canApplyAppendPatch(undefined, 2, 6)).toBe(true);
    expect(canApplyAppendPatch(undefined, 2, undefined)).toBe(true);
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


describe("pendingAsk 驻留合并/剥离", () => {
  const ask = {
    id: "ask_1",
    toolCallId: "call_ask_1",
    question: "走哪条路？",
    options: [{ label: "A 路" }, { label: "B 路" }],
  };

  test("摘要 needsUser 仍真时保留本地 pendingAsk 明细（卡片不丢可答态）", () => {
    const local = fullThread("th_1", { needsUser: true, pendingAsk: ask });
    const summary = thread("th_1", { messages: undefined, needsUser: true });
    const merged = mergeResidentSummary(local, summary);
    expect(merged.pendingAsk).toEqual(ask);
    expect(merged.needsUser).toBe(true);
    expect(merged.messages).toEqual(local.messages);
  });

  test("摘要不再带 needsUser（已答/作废）时 pendingAsk 不复活", () => {
    const local = fullThread("th_1", { needsUser: true, pendingAsk: ask });
    const summary = thread("th_1", { messages: undefined });
    const merged = mergeResidentSummary(local, summary);
    expect(merged.pendingAsk).toBeUndefined();
    expect(merged.needsUser).toBeUndefined();
  });

  test("stripThread 剥 pendingAsk 明细但保留 needsUser 摘要字段", () => {
    const full = fullThread("th_1", { needsUser: true, pendingAsk: ask });
    const stripped = stripThread(full);
    expect(stripped.pendingAsk).toBeUndefined();
    expect(stripped.needsUser).toBe(true);
  });
});

describe("消息分页窗口合并", () => {
  const msg = (text: string) => ({ Role: "user" as const, Blocks: [{ Kind: "text" as const, Text: text, ToolID: "", Name: "", Args: "", IsErr: false }] });
  const msgs = (n: number, from = 0) => Array.from({ length: n }, (_, i) => msg(`m${from + i}`));

  test("尾部窗口快照落地保留已懒加载的更早前缀", () => {
    const local = thread("th_1", { messages: msgs(10, 5), messagesFrom: 5, rev: 1 });
    const fresh = thread("th_1", { messages: msgs(6, 10), messagesFrom: 10, rev: 2, messageCount: 16 });
    const merged = mergePagedSnapshot(local, fresh);
    expect(merged.messagesFrom).toBe(5);
    expect(merged.messages).toHaveLength(11);
    expect(merged.messages?.[0].Blocks[0].Text).toBe("m5");
    expect(merged.messages?.[10].Blocks[0].Text).toBe("m15");
  });

  test("landThreadFull 分页快照不打回尾部窗口", () => {
    const local = thread("th_1", { messages: msgs(10, 0), rev: 1 });
    const fresh = thread("th_1", { messages: msgs(6, 10), messagesFrom: 10, rev: 2, messageCount: 16 });
    const next = landThreadFull([local], fresh, { keep: new Set(["th_1"]) });
    expect(next[0].messagesFrom).toBeUndefined();
    expect(next[0].messages).toHaveLength(16);
  });

  test("prependThreadPage 拼回更早一页并前移窗口", () => {
    const local = thread("th_1", { messages: msgs(5, 10), messagesFrom: 10, rev: 3, messageCount: 15 });
    const page = thread("th_1", { messages: msgs(5, 5), messagesFrom: 5, rev: 3, messageCount: 15 });
    const next = prependThreadPage([local], page);
    expect(next[0].messagesFrom).toBe(5);
    expect(next[0].messages).toHaveLength(10);
    expect(next[0].messages?.[0].Blocks[0].Text).toBe("m5");
    // 已到首或页不更早时原样返回
    const head = thread("th_1", { messages: msgs(15, 0), rev: 3 });
    const same = [head];
    expect(prependThreadPage(same, page)).toBe(same);
  });
});
