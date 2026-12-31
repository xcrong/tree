import { describe, expect, test } from "bun:test";
import { toContextInfo, toPendingAsk, toThread } from "./dto";

// 最小复现：后端 GET /api/threads/{id}/context 的 domain.ContextUsage 有 messages/model/providerId
// 真值（CONTRACT 与 ContextInfo 也已承诺），toContextInfo 曾只解析四字段，即使后端补上也会被前端丢掉。
describe("toContextInfo", () => {
  test("解析 messages/model/providerId", () => {
    const got = toContextInfo({
      used: 1200,
      limit: 200000,
      limitSource: "default",
      threshold: 150000,
      messages: 7,
      model: "m-1",
      providerId: "p-1",
    });
    expect(got).toEqual({
      used: 1200,
      limit: 200000,
      limitSource: "default",
      threshold: 150000,
      messages: 7,
      model: "m-1",
      providerId: "p-1",
    });
  });

  test("缺失/脏值省略，不编假值", () => {
    const got = toContextInfo({ used: 0, limitSource: "unknown", messages: "7", model: "", providerId: 1 });
    expect("messages" in got).toBe(false);
    expect("model" in got).toBe(false);
    expect("providerId" in got).toBe(false);
    expect(got.limitSource).toBe("unknown");
    expect(got.used).toBe(0);
  });
});

describe("toPendingAsk / toThread ask_user 字段", () => {
  const rawAsk = {
    id: "ask_1",
    toolCallId: "call_ask_1",
    question: "走哪条路？",
    options: [{ label: "A 路", description: "快" }, { label: "B 路" }],
    allowFreeText: true,
    createdAt: "2026-12-31T19:00:00+08:00",
  };

  test("合法待答问题原样归一（刷新恢复卡片的数据源）", () => {
    expect(toPendingAsk(rawAsk)).toEqual(rawAsk);
  });

  test("脏数据整条按无处理：缺 id/选项数越界/空 label", () => {
    expect(toPendingAsk(null)).toBeUndefined();
    expect(toPendingAsk({ ...rawAsk, id: "" })).toBeUndefined();
    expect(toPendingAsk({ ...rawAsk, options: [{ label: "只有一个" }] })).toBeUndefined();
    expect(toPendingAsk({ ...rawAsk, options: [{ label: "A" }, { label: "" }] })).toBeUndefined();
  });

  test("全量 DTO 带 needsUser+pendingAsk；摘要只有 needsUser；无待答时两字段省略", () => {
    const base = { id: "th_1", branchId: "br_1", kind: "worker", title: "t", status: "running", children: [], rev: 3 };
    const full = toThread({ ...base, messages: [], needsUser: true, pendingAsk: rawAsk });
    expect(full?.needsUser).toBe(true);
    expect(full?.pendingAsk?.id).toBe("ask_1");
    const summary = toThread({ ...base, needsUser: true });
    expect(summary?.needsUser).toBe(true);
    expect(summary?.pendingAsk).toBeUndefined();
    const none = toThread({ ...base, messages: [] });
    expect(none && "needsUser" in none).toBe(false);
    expect(none && "pendingAsk" in none).toBe(false);
  });
});
