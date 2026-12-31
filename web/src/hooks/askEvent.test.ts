import { describe, expect, test } from "bun:test";
import { askChangedPatch } from "./askEvent";

describe("askChangedPatch", () => {
  const ask = {
    id: "ask_1",
    toolCallId: "call_ask_1",
    question: "走哪条路？",
    options: [{ label: "A 路" }, { label: "B 路" }],
  };

  test("新问题挂起：认载荷并归一 pendingAsk", () => {
    expect(askChangedPatch({ pendingAsk: ask })).toEqual({ pendingAsk: ask });
  });

  test("回答/作废/中断：pendingAsk 为 null 时清除待答态", () => {
    expect(askChangedPatch({ pendingAsk: null })).toEqual({ pendingAsk: undefined });
  });

  test("缺键或半截问题不认，回退全量快照", () => {
    expect(askChangedPatch({})).toBeNull();
    expect(askChangedPatch(null)).toBeNull();
    expect(askChangedPatch({ pendingAsk: { ...ask, options: [{ label: "只有一个" }] } })).toBeNull();
  });
});
