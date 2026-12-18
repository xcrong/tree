import { describe, expect, test } from "bun:test";
import { isLiveDuplicateOfHistory } from "./BlockStream";
import type { Thread } from "../types";
import { EMPTY_LIVE_BUF, type LiveBuf } from "../hooks/liveBuf";

const baseThread = (text: string): Thread =>
  ({
    id: "th_1",
    branchId: "b_1",
    kind: "worker",
    title: "t",
    status: "succeeded",
    children: [],
    rev: 0,
    messages: [
      { Role: "user", Blocks: [{ Kind: "text", Text: "hi", ToolID: "", Name: "", Args: "", IsErr: false }] },
      {
        Role: "assistant",
        Blocks: [{ Kind: "text", Text: text, ToolID: "", Name: "", Args: "", IsErr: false }],
      },
    ],
    summary: "",
    workspaces: [],
    thinkingEffort: "",
  }) as Thread;

const live = (p: Partial<LiveBuf>): LiveBuf => ({
  ...EMPTY_LIVE_BUF,
  ...p,
});

// 终态竞态窗：全量已回（历史有正文）、live 晚清，内容相同即判重，不挂 LiveMarkdown 防双影。
describe("isLiveDuplicateOfHistory", () => {
  test("live 正文被历史末尾 assistant 收录即重复", () => {
    const th = baseThread("hello world");
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello world" }))).toBe(true);
    expect(isLiveDuplicateOfHistory(th, live({ text: "  hello world\n" }))).toBe(true);
  });

  test("live 更长（还在流）或 compact 在场即非重复，不误杀", () => {
    const th = baseThread("hello");
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello world, still streaming" }))).toBe(false);
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello", compact: "压…" }))).toBe(false);
  });

  test("同 messages 引用先后不同 live 不串：缓存只冻历史侧，不冻 live 侧", () => {
    const th = baseThread("hello world");
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello world" }))).toBe(true);
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello world, still streaming" }))).toBe(false);
    expect(isLiveDuplicateOfHistory(th, live({ text: "hello" }))).toBe(true);
  });

  test("已结束思考块落进历史即判重；同块后面又流新思考则不判重", () => {
    const th = baseThread("");
    th.messages![1].Blocks = [
      { Kind: "reasoning", Text: "思考全文", ToolID: "", Name: "", Args: "", IsErr: false },
    ];
    expect(
      isLiveDuplicateOfHistory(th, live({ reasoning: [{ kind: "reasoning", text: "思考全文" }] })),
    ).toBe(true);
    expect(
      isLiveDuplicateOfHistory(
        th,
        live({ reasoning: [{ kind: "reasoning", text: "思考全文" }], thinking: "新想法" }),
      ),
    ).toBe(false);
  });

  test("新 messages 数组同内容结果一致：换引用只是未命中重算，不变口径", () => {
    const a = baseThread("hello world");
    const b = baseThread("hello world");
    expect(b.messages).not.toBe(a.messages);
    expect(isLiveDuplicateOfHistory(a, live({ text: "hello world" }))).toBe(true);
    expect(isLiveDuplicateOfHistory(b, live({ text: "hello world" }))).toBe(true);
    expect(isLiveDuplicateOfHistory(b, live({ text: "beyond history" }))).toBe(false);
  });
});
