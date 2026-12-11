import { describe, expect, test } from "bun:test";
import { isLiveDuplicateOfHistory } from "./BlockStream";
import type { Thread } from "../types";

const baseThread = (text: string): Thread =>
  ({
    id: "th_1",
    branchId: "b_1",
    kind: "worker",
    title: "t",
    status: "succeeded",
    children: [],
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

const live = (p: Partial<Record<"text" | "thinking" | "summary" | "tool" | "compact", string>>) => ({
  text: "",
  thinking: "",
  summary: "",
  tool: "",
  compact: "",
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
});
