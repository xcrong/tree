import { describe, expect, test } from "bun:test";
import { toContextInfo } from "./dto";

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
