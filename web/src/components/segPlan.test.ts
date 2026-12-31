import { describe, expect, test } from "bun:test";
import type { Block, Message } from "../types";
import { groupBody, groupTitle, parseAskArgs, parseAskResult, parseSpawnResult, planSeg, type GroupSeqItem, type SegPlanItem } from "./segPlan";
import { splitSegs } from "../utils/segSplit";

function blk(p: Partial<Block>): Block {
  return { Kind: "text", Text: "", ToolID: "", Name: "", Args: "", IsErr: false, ...p };
}
const assistant = (blocks: Block[]): Message => ({ Role: "assistant", Blocks: blocks });
const text = (t: string) => blk({ Kind: "text", Text: t });
const toolMsg = (id: string, text: string, isErr = false): Message => ({
  Role: "tool",
  Blocks: [blk({ Kind: "toolresult", ToolID: id, Text: text, IsErr: isErr })],
});
const userMsg = (t: string): Message => ({ Role: "user", Blocks: [text(t)] });
const neverItem = (): never => { throw new Error("expected tool seq"); };
const toolItemsOf = (items: SegPlanItem[]) =>
  items.flatMap((i) => (i.t === "group" ? i.seq.filter((s) => s.t === "tool").map((s) => (s.t === "tool" ? s.item : neverItem())) : []));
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

  test("未配对 toolresult → 直接跳过，不伪造 $ tool 卡片", () => {
    const msgs: Message[] = [assistant([text("A")]), toolMsg("nope", "oops", true)];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["text"]);
    expect(toolItemsOf(items)).toEqual([]);
  });

  test("空名 toolcall → 跳过不伪造卡片，其配对结果也不展示", () => {
    const msgs: Message[] = [
      assistant([blk({ Kind: "toolcall", ToolID: "c1", Name: "", Args: "{}" }), call("c2", "read")]),
      toolMsg("c1", "bad", true),
      toolMsg("c2", "ok"),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    const tools = toolItemsOf(items);
    expect(tools).toHaveLength(1);
    expect(tools[0].name).toBe("read");
    expect(tools[0].output).toBe("ok");
  });

  test("steer 三明治跨段：段1 配对超时失败结果且 key 稳定，段2 无 tool 项", () => {
    const msgs: Message[] = [
      assistant([call("c1", "exec")]),
      userMsg("steer"),
      toolMsg("c1", "...[Execution timed out]", true),
    ];
    const segs = splitSegs(msgs);
    expect(segs).toHaveLength(2);
    const seg1 = segs[0];
    const seg2 = segs[1];
    const plan1 = planSeg(msgs, seg1.start + (seg1.userIdx !== null ? 1 : 0), seg1.end);
    const items1 = toolItemsOf(plan1);
    expect(items1).toHaveLength(1);
    expect(items1[0].output).toBe("...[Execution timed out]");
    expect(items1[0].isErr).toBe(true);
    expect(items1[0].pending).toBe(false);
    // 结果未到达时同一 call 的 key 必须与到达后一致（结果到达只回填内容，不换身份）。
    const before: Message[] = [msgs[0], msgs[1]];
    const planBefore = planSeg(before, 0, 1);
    const gBefore = planBefore.find((i) => i.t === "group");
    const gAfter = plan1.find((i) => i.t === "group");
    if (!gBefore || gBefore.t !== "group" || !gAfter || gAfter.t !== "group") throw new Error("expected groups");
    expect(gAfter.seq[0].key).toBe(gBefore.seq[0].key);
    expect(toolItemsOf(planBefore)[0].pending).toBe(true);
    // 段2 只剩已配对结果，不再成孤儿。
    const plan2 = planSeg(msgs, seg2.start + (seg2.userIdx !== null ? 1 : 0), seg2.end);
    expect(toolItemsOf(plan2)).toEqual([]);
    expect(plan2).toEqual([]);
    // 失败条在组内必须默认展开。
    const body = groupBody(gAfter.seq);
    expect(body[0].t === "tool" && body[0].defaultOpen).toBe(true);
    expect(groupTitle(gAfter.seq)).toBe("1 exec, 1 failed");
  });

  test("跨段 spawn：段1 spawn item 正确解析 subthreadId", () => {
    const msgs: Message[] = [
      assistant([call("c2", "spawn")]),
      userMsg("steer"),
      toolMsg("c2", JSON.stringify({ subthreadId: "th_9", title: "kid" })),
    ];
    const segs = splitSegs(msgs);
    const seg1 = segs[0];
    const plan1 = planSeg(msgs, seg1.start + (seg1.userIdx !== null ? 1 : 0), seg1.end);
    expect(kinds(plan1)).toEqual(["spawn"]);
    const sp = plan1[0];
    if (sp.t !== "spawn") throw new Error("expected spawn");
    expect(sp.subthreadId).toBe("th_9");
    expect(sp.title).toBe("kid");
    expect(sp.resultText).toBe(JSON.stringify({ subthreadId: "th_9", title: "kid" }));
  });

  test("pending：无结果 call→pending:true 且 groupTitle 无 failed 后缀", () => {
    const msgs: Message[] = [assistant([call("c1", "read")])];
    const items = planSeg(msgs, 0, msgs.length);
    const tools = toolItemsOf(items);
    expect(tools).toHaveLength(1);
    expect(tools[0].pending).toBe(true);
    expect(tools[0].output).toBe("(no result)");
    const g = items.find((i) => i.t === "group");
    if (!g || g.t !== "group") throw new Error("expected group");
    expect(groupTitle(g.seq)).toBe("1 read");
  });

  test("空 ToolID 守卫：两条空 ID call 与空 ID 结果跨段互不配对", () => {
    const msgs: Message[] = [
      assistant([call("", "read"), call("", "grep")]),
      userMsg("steer"),
      toolMsg("", "empty-out"),
    ];
    const segs = splitSegs(msgs);
    const seg1 = segs[0];
    const seg2 = segs[1];
    const plan1 = planSeg(msgs, seg1.start + (seg1.userIdx !== null ? 1 : 0), seg1.end);
    const tools1 = toolItemsOf(plan1);
    expect(tools1).toHaveLength(2);
    expect(tools1.every((it) => it.output === "(no result)" && it.pending === true && it.isErr === false)).toBe(true);
    const plan2 = planSeg(msgs, seg2.start + (seg2.userIdx !== null ? 1 : 0), seg2.end);
    expect(toolItemsOf(plan2)).toEqual([]);
    expect(plan2).toEqual([]);
  });
});

// spawn 失败回纯文本错误（同 Thread 并发上限/缺参/归档禁开子），pending 时结果为空——
// 都是预期无配对（SegView 回退普通卡展示原文），不得按“成功 JSON 损坏”告警刷 console。
describe("parseSpawnResult", () => {
  const captureWarn = (fn: () => void): unknown[][] => {
    const orig = console.warn;
    const seen: unknown[][] = [];
    console.warn = (...args: unknown[]) => {
      seen.push(args);
    };
    try {
      fn();
    } finally {
      console.warn = orig;
    }
    return seen;
  };

  test("pending 空结果与限流错误文本：无配对且不告警", () => {
    for (const text of ["", "Same-Thread running limit reached (4), retry later"]) {
      let got: ReturnType<typeof parseSpawnResult> | undefined;
      const seen = captureWarn(() => {
        got = parseSpawnResult(text);
      });
      expect(got).toEqual({ subthreadId: "", title: "" });
      expect(seen).toEqual([]);
    }
  });

  test("像成功载荷却截断的 JSON：仍告警（真损坏要可见）", () => {
    let got: ReturnType<typeof parseSpawnResult> | undefined;
    const seen = captureWarn(() => {
      got = parseSpawnResult('{"subthreadId":"th_1",');
    });
    expect(got).toEqual({ subthreadId: "", title: "" });
    // 只数本事件告警：bun 环境无 window 时 log 转发失败另有一条无关提示。
    expect(seen.filter((a) => String(a[0]).includes("segplan.spawn_result_parse_failed"))).toHaveLength(1);
  });

  test("planSeg：spawn 被限流拒绝 → spawn 项保留错误原文且不告警", () => {
    const err = "Same-Thread running limit reached (4), retry later";
    const msgs: Message[] = [assistant([call("c2", "spawn")]), toolMsg("c2", err, true)];
    let items: SegPlanItem[] = [];
    const seen = captureWarn(() => {
      items = planSeg(msgs, 0, msgs.length);
    });
    expect(seen).toEqual([]);
    const sp = items[0];
    if (sp.t !== "spawn") throw new Error("expected spawn");
    expect(sp.subthreadId).toBe("");
    expect(sp.resultText).toBe(err);
    expect(sp.resultIsErr).toBe(true);
  });
});

// 折叠组标题与展开体是渲染唯一口径（RunGroupView 直接调用）：锁住标题格式与平铺结构，
// 防回退到内层 $ names 折叠或按轮切组。
const toolSeq = (key: string, name: string, isErr = false): GroupSeqItem => ({
  t: "tool",
  key,
  item: { name, args: "{}", output: "out", isErr },
});
const thoughtSeq = (key: string, text = "想…"): GroupSeqItem => ({ t: "thought", key, text });

describe("groupTitle", () => {
  test("按工具名分桶：单数裸名、复数加 s、多得排前", () => {
    expect(groupTitle([toolSeq("0-0", "read")])).toBe("1 read");
    expect(groupTitle(Array.from({ length: 11 }, (_, i) => toolSeq(`${i}-0`, "grep")))).toBe("11 greps");
    const seq = [toolSeq("0-0", "read"), toolSeq("0-1", "exec"), toolSeq("0-2", "exec"), toolSeq("0-3", "codemode")];
    expect(groupTitle(seq)).toBe("2 execs, 1 read, 1 codemode");
  });

  test("所有 mcp_* 并成一个 mcps 桶（不分服务器/远端工具名）", () => {
    const seq = [
      toolSeq("0-0", "mcp_exa_web_search_exa"),
      toolSeq("0-1", "mcp_fs_read_file"),
      toolSeq("0-2", "mcp_exa_web_fetch_exa"),
      toolSeq("0-3", "read"),
    ];
    expect(groupTitle(seq)).toBe("3 mcps, 1 read");
  });

  test("工具+思考：分桶计数后接 M thoughts", () => {
    const seq = [thoughtSeq("0-0"), toolSeq("0-1", "read"), toolSeq("0-2", "grep"), thoughtSeq("0-3")];
    expect(groupTitle(seq)).toBe("1 read, 1 grep, 2 thoughts");
  });

  test("失败计数：纯失败组与工具+思考混合组末尾追加 N failed", () => {
    expect(groupTitle([toolSeq("0-0", "read", true)])).toBe("1 read, 1 failed");
    const mixed = [thoughtSeq("0-0"), toolSeq("0-1", "read", true), toolSeq("0-2", "grep")];
    expect(groupTitle(mixed)).toBe("1 read, 1 grep, 1 thought, 1 failed");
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

  test("按条展开：[ok,err,ok] → [false,true,false]", () => {
    const body = groupBody([toolSeq("0-0", "a"), toolSeq("0-1", "b", true), toolSeq("0-2", "c")]);
    expect(body.map((b) => (b.t === "tool" ? b.defaultOpen : null))).toEqual([false, true, false]);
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
    expect(groupTitle(g.seq)).toBe("11 reads");
    const body = groupBody(g.seq);
    expect(body).toHaveLength(11);
    expect(body.every((b) => b.t === "tool")).toBe(true);
  });
});

describe("groupTitle description", () => {
  test("单工具组标题用 description，多工具组仍计数", () => {
    const one: GroupSeqItem[] = [
      { t: "tool", key: "k1", item: { name: "exec", args: JSON.stringify({ description: "跑测试，期望全绿", cmd: "go test" }), output: "", isErr: false } },
    ];
    expect(groupTitle(one)).toBe("跑测试，期望全绿");
    const legacy: GroupSeqItem[] = [
      { t: "tool", key: "k1", item: { name: "exec", args: JSON.stringify({ cmd: "go test" }), output: "", isErr: false } },
    ];
    expect(groupTitle(legacy)).toBe("1 exec");
    const many: GroupSeqItem[] = [...one, { t: "tool", key: "k2", item: { name: "read", args: "{}", output: "", isErr: false } }];
    expect(groupTitle(many)).toBe("1 exec, 1 read");
  });
});

describe("ask_user 问题卡计划", () => {
  const askCall = (id: string) =>
    blk({
      Kind: "toolcall",
      ToolID: id,
      Name: "ask_user",
      Args: JSON.stringify({
        description: "问用户走哪条路",
        question: "走哪条路？",
        options: [{ label: "A 路", description: "快" }, { label: "B 路" }],
        allowFreeText: true,
      }),
    });

  test("ask_user 独占计划项并 flush 折叠组，无结果时 resultText 为 null（挂起态）", () => {
    const msgs: Message[] = [assistant([call("c1", "read"), askCall("call_ask_1")]), toolMsg("c1", "out")];
    const items = planSeg(msgs, 0, msgs.length);
    expect(kinds(items)).toEqual(["group", "ask"]);
    const ask = items[1];
    if (ask.t !== "ask") throw new Error("expected ask");
    expect(ask.callId).toBe("call_ask_1");
    expect(ask.question).toBe("走哪条路？");
    expect(ask.options).toEqual([{ label: "A 路", description: "快" }, { label: "B 路" }]);
    expect(ask.allowFreeText).toBe(true);
    expect(ask.resultText).toBeNull();
  });

  test("已答结果跨段配对进卡片（steer 把 call/result 切段也不丢）", () => {
    const msgs: Message[] = [
      assistant([askCall("call_ask_1")]),
      userMsg("别问了"),
      toolMsg("call_ask_1", JSON.stringify({ void: true, note: "void" })),
    ];
    const items = planSeg(msgs, 0, msgs.length);
    const ask = items.find((i) => i.t === "ask");
    if (!ask || ask.t !== "ask") throw new Error("expected ask");
    expect(parseAskResult(ask.resultText ?? "")).toEqual({ kind: "void" });
  });

  test("parseAskArgs 脏 JSON 回空，不编造问题", () => {
    expect(parseAskArgs("{半截")).toEqual({ question: "", options: [], allowFreeText: false });
    expect(parseAskArgs(JSON.stringify({ question: "q", options: [{ label: "" }, { label: "好" }] }))).toEqual({
      question: "q",
      options: [{ label: "好" }],
      allowFreeText: false,
    });
  });

  test("parseAskResult 三态与不可解析", () => {
    expect(parseAskResult(JSON.stringify({ answer: "B 路", optionIndex: 1 }))).toEqual({
      kind: "picked",
      answer: "B 路",
      optionIndex: 1,
    });
    expect(parseAskResult(JSON.stringify({ answer: "走 C 路", freeText: true }))).toEqual({
      kind: "freeText",
      answer: "走 C 路",
    });
    expect(parseAskResult("校验失败的纯文本")).toBeNull();
    expect(parseAskResult("{坏")).toBeNull();
  });
});
