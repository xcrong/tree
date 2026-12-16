import type { Doc, DocNode } from "./tailDrafts";
import { splitUserParts } from "./userParts";

// 尾输入框已发送文本的历史（纯内存、按 thread 隔离，与草稿同口径）：
// 进程内 Map，不落盘、不跨 Thread，刷新即空。
export class InputHistory {
  private cap: number;
  private byThread = new Map<string, string[]>();

  constructor(cap = 30) {
    this.cap = cap;
  }

  push(threadId: string, text: string): void {
    if (text.trim() === "") return;
    const list = this.byThread.get(threadId) ?? [];
    // 连发同一句不重复入栈，免得翻来翻去都是同一条。
    if (list[list.length - 1] === text) return;
    list.push(text);
    while (list.length > this.cap) list.shift();
    this.byThread.set(threadId, list);
  }

  // 时间升序，末位最新；回拷贝防调用方改到内部数组绕过 cap/去重口径。
  list(threadId: string): readonly string[] {
    return this.byThread.get(threadId)?.slice() ?? [];
  }

  clear(threadId: string): void {
    this.byThread.delete(threadId);
  }
}

// 历史文本还原成编辑器文档：围栏代码块回 codeBlock 节点，文本回段落，
// 段内单换行用 hardBreak（PM 的 text 节点不能带 \n）。空文本回单个空段落。
// tailDrafts 的 textParagraph 未导出且草稿链路冻结，故段内拼装在此就地实现，口径与之对齐。
export function textToDoc(text: string): Doc {
  const content: DocNode[] = [];
  for (const part of splitUserParts(text)) {
    if (part.t === "code") {
      content.push({ type: "codeBlock", content: [{ type: "text", text: part.text }] });
    } else {
      const inline: DocNode[] = [];
      part.text.split("\n").forEach((line, i) => {
        if (i > 0) inline.push({ type: "hardBreak" });
        if (line !== "") inline.push({ type: "text", text: line });
      });
      content.push({ type: "paragraph", content: inline });
    }
  }
  if (content.length === 0) content.push({ type: "paragraph" });
  return { type: "doc", content };
}

// 模块单例：BlockStream 给 TailInput 挂了 key={tailKey(thread.id)}，切 Thread 必重挂，
// 实例级 ref 会随重装卸掉、按 thread 分的 Map 就永远只有一条记录。跟草稿一样走进程级单例。
export const inputHistory = new InputHistory();
