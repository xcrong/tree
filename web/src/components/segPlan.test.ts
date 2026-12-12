import { describe, expect, test } from "bun:test";
import type { Block, Message } from "../types";
import { groupBody, groupTitle, planSeg, type GroupSeqItem, type SegPlanItem } from "./segPlan";

function blk(p: Partial<Block>): Block {
  return { Kind: "text", Text: "", ToolID: "", Name: "", Args: "", IsErr: false, ...p };
}
const assistant = (blocks: Block[]): Message => ({ Role: "assistant", Blocks: blocks });
const toolMsg = (id: string, text: string): Message => ({
  Role: "tool",
  Blocks: [blk({ Kind: "toolresult", ToolID: id, Text: text })],
});
const text = (t: string) => blk({ Kind: "text", Text: t });
const call = (id: string, name: string) => blk({ Kind: "toolcall", ToolID: id, Name: name, Args: "{}" });
const kinds = (items: SegPlanItem[]) => items.map((i) => i.t);

describe("planSeg", () => {
  test("正文+一批工具、再正文+一批工具：text/group 交替，首组含 2 个 tool", () => {
    const msgs: Message[] = [
      assistant([text("A"), call("c1", "read"), call("c2", "grep")]),
      toolMsg("c1", "out1"),
      toolMsg("c2", "out2"),
      assistant([text("B"), call("c3", "edit")]),
      toolMsg("c3", "out3"),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["text", "group", "text", "group"]);
    const g0 = items[1];
    if (g0.t !== "group") throw new Error("expected group");
    expect(g0.seq.map((s) => (s.t === "tool" ? s.item.name : s.t))).toEqual(["read", "grep"]);
  });

  // 分组口径：折叠组按正文隔断。两段正文之间跨多条 assistant 消息的工具合为一组
  //（如截图 1+3+4+3 应显示为一个 11 tools 组），不按轮切碎。
  test("正文之间跨消息的纯工具轮合为同一 group", () => {
    const msgs: Message[] = [
      assistant([text("A"), call("c1", "t1")]),
      toolMsg("c1", "o1"),
      assistant([call("c2", "t2"), call("c3", "t3")]),
      toolMsg("c2", "o2"),
      toolMsg("c3", "o3"),
      assistant([text("B")]),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["text", "group", "text"]);
    const g = items[1];
    if (g.t !== "group") throw new Error("expected group");
    expect(g.seq.map((s) => (s.t === "tool" ? s.item.name : s.t))).toEqual(["t1", "t2", "t3"]);
  });

  test("reasoning+tool 同条消息：一个 group，seq 顺序 [thought, tool]", () => {
    const msgs: Message[] = [
      assistant([blk({ Kind: "reasoning", Text: "thinking…" }), call("c1", "read")]),
      toolMsg("c1", "out"),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["group"]);
    const g = items[0];
    if (g.t !== "group") throw new Error("expected group");
    expect(g.seq.map((s) => s.t)).toEqual(["thought", "tool"]);
  });

  test("spawn 触发 flush：此前 tool 组在 spawn item 之前", () => {
    const msgs: Message[] = [
      assistant([call("c1", "read")]),
      toolMsg("c1", "out"),
      assistant([call("c2", "spawn")]),
      toolMsg("c2", JSON.stringify({ subthreadId: "th_9", title: "kid" })),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["group", "spawn"]);
    const sp = items[1];
    if (sp.t !== "spawn") throw new Error("expected spawn");
    expect(sp.subthreadId).toBe("th_9");
    expect(sp.title).toBe("kid");
  });

  test("头部平移后同一 text 块 key 不变（压缩删头部消息后下标整体前移）", () => {
    const orig: Message[] = [
      assistant([text("被压缩删除的旧正文")]),
      assistant([text("保留正文"), call("c9", "read")]),
      toolMsg("c9", "out"),
    ];
    const shifted: Message[] = orig.slice(1);
    const keyOf = (items: SegPlanItem[], t: string) => items.find((i) => i.t === t)?.key;
    expect(keyOf(planSeg(shifted, 0, shifted.length), "text")).toBe(keyOf(planSeg(orig, 1, orig.length), "text"));
    expect(keyOf(planSeg(shifted, 0, shifted.length), "group")).toBe(keyOf(planSeg(orig, 1, orig.length), "group"));
  });

  test("孤儿 toolresult → orphan item", () => {
    const msgs: Message[] = [assistant([text("A")]), toolMsg("nope", "oops")];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["text", "orphan"]);
    const o = items[1];
    if (o.t !== "orphan") throw new Error("expected orphan");
    expect(o.texts).toEqual(["oops"]);
  });
});

// 折叠组标题与展开体是渲染唯一口径（RunGroupView 直接调用）：锁住标题格式与平铺结构，
// 防回退到内层 $ names 折叠或按轮切组。
const toolSeq = (key: string, name: string): GroupSeqItem => ({
  t: "tool",
  key,
  item: { name, args: "{}", output: "out", isErr: false },
});
const thoughtSeq = (key: string, text = "想…"): GroupSeqItem => ({ t: "thought", key, text });

describe("groupTitle", () => {
  test("纯工具：N tools（单数 tool）", () => {
    expect(groupTitle([toolSeq("0-0", "read")])).toBe("1 tool");
    expect(groupTitle(Array.from({ length: 11 }, (_, i) => toolSeq(`${i}-0`, "grep")))).toBe("11 tools");
  });

  test("工具+思考：N tools, M thoughts", () => {
    const seq = [thoughtSeq("0-0"), toolSeq("0-1", "read"), toolSeq("0-2", "grep"), thoughtSeq("0-3")];
    expect(groupTitle(seq)).toBe("2 tools, 2 thoughts");
  });

  test("纯思考与空回退 run", () => {
    expect(groupTitle([thoughtSeq("0-0")])).toBe("1 thought");
    expect(groupTitle([])).toBe("run");
  });
});

describe("groupBody", () => {
  test("逐条平铺保序：thought/tool 穿插，工具行无内层分组", () => {
    const seq = [toolSeq("0-0", "read"), thoughtSeq("0-1"), toolSeq("0-2", "grep")];
    const body = groupBody(seq);
    expect(body.map((b) => b.t)).toEqual(["tool", "thought", "tool"]);
    expect(body.map((b) => b.key)).toEqual(["0-0", "0-1", "0-2"]);
  });

  test("多工具：defaultOpen 全 false；单工具：defaultOpen true", () => {
    const many = groupBody([toolSeq("0-0", "a"), toolSeq("0-1", "b")]);
    expect(many.every((b) => b.t === "tool" && b.defaultOpen === false)).toBe(true);
    const single = groupBody([toolSeq("0-0", "a")]);
    expect(single[0].t === "tool" && single[0].defaultOpen).toBe(true);
  });

  // 截图场景：两段正文之间 1+3+4+3 个工具（跨四条 assistant 消息）→ 一组 11 tools、展开体 11 行平铺。
  test("截图 1+3+4+3：合为 11 tools 一组，展开体 11 行", () => {
    const batch = (prefix: string, n: number): Block[] =>
      Array.from({ length: n }, (_, i) => call(`${prefix}${i}`, "read"));
    const msgs: Message[] = [
      assistant([text("A")]),
      assistant(batch("a", 1)),
      assistant(batch("b", 3)),
      assistant(batch("c", 4)),
      assistant(batch("d", 3)),
      assistant([text("B")]),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["text", "group", "text"]);
    const g = items[1];
    if (g.t !== "group") throw new Error("expected group");
    expect(groupTitle(g.seq)).toBe("11 tools");
    const body = groupBody(g.seq);
    expect(body).toHaveLength(11);
    expect(body.every((b) => b.t === "tool")).toBe(true);
  });
});
