import type { Doc, DocNode } from "./tailDrafts";
import { parseUserInline, splitUserParts, type InlineNode } from "./userParts";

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

const isWSNode = (n: DocNode): boolean =>
  n.type === "text" && typeof n.text === "string" && n.text.trim() === "";

// inlineText 对普通 mark 会把首尾空白提到定界符外、链接仍包在最外层；
// 故只有带普通 marks 的文本节点才能承接链接标签内的首尾空白，code 段不能（其空白不提取）。
const isWhitespaceCarrier = (n: DocNode): boolean =>
  n.type === "text" &&
  typeof n.text === "string" &&
  n.text.trim() !== "" &&
  !(Array.isArray(n.marks) && n.marks.some((m) => (m as { type?: unknown })?.type === "code"));

function foldLinkWhitespace(kids: DocNode[]): DocNode[] {
  let list = kids;
  const first = list.findIndex(isWhitespaceCarrier);
  if (first > 0 && list.slice(0, first).every(isWSNode)) {
    const lead = list.slice(0, first).map((n) => n.text ?? "").join("");
    list = list.slice(first);
    list[0] = { ...list[0], text: lead + (list[0].text ?? "") };
  }
  let last = -1;
  for (let i = list.length - 1; i >= 0; i--) {
    if (isWhitespaceCarrier(list[i])) {
      last = i;
      break;
    }
  }
  if (last >= 0 && last < list.length - 1 && list.slice(last + 1).every(isWSNode)) {
    const trail = list.slice(last + 1).map((n) => n.text ?? "").join("");
    const next = list.slice(0, last);
    next.push({ ...list[last], text: (list[last].text ?? "") + trail });
    list = next;
  }
  return list;
}

// PM 的 text 节点不能带 \n：把解析出的行内树铺平成带 marks 的 text 节点，再把换行拆成 hardBreak。
function flattenInline(nodes: InlineNode[], marks: unknown[]): DocNode[] {
  const out: DocNode[] = [];
  for (const node of nodes) {
    if (node.t === "text") {
      out.push(marks.length ? { type: "text", text: node.text, marks } : { type: "text", text: node.text });
      continue;
    }
    if (node.t === "code") {
      out.push({ type: "text", text: node.text, marks: [...marks, { type: "code" }] });
      continue;
    }
    const mark =
      node.t === "strong"
        ? { type: "bold" }
        : node.t === "em"
          ? { type: "italic" }
          : node.t === "strike"
            ? { type: "strike" }
            : { type: "link", attrs: { href: node.href } };
    const kids = flattenInline(node.children, [...marks, mark]);
    out.push(...(node.t === "link" ? foldLinkWhitespace(kids) : kids));
  }
  return out;
}

function inlineNodesToDoc(nodes: InlineNode[]): DocNode[] {
  const out: DocNode[] = [];
  for (const n of flattenInline(nodes, [])) {
    if (n.type === "text" && typeof n.text === "string" && n.text.includes("\n")) {
      n.text.split("\n").forEach((line, i) => {
        if (i > 0) out.push({ type: "hardBreak" });
        if (line !== "") out.push({ ...n, text: line });
      });
    } else out.push(n);
  }
  return out;
}

// 历史文本还原成编辑器文档：围栏代码块回 codeBlock 节点，文本回段落，
// 段内行内标记按 parseUserInline 还原成 marks（与渲染/提交逐字同口径），单换行用 hardBreak。
// 空文本回单个空段落。tailDrafts 的 textParagraph 未导出且草稿链路冻结，故段内拼装在此就地实现。
export function textToDoc(text: string): Doc {
  const content: DocNode[] = [];
  for (const part of splitUserParts(text)) {
    if (part.t === "code") {
      content.push({ type: "codeBlock", content: [{ type: "text", text: part.text }] });
    } else {
      content.push({ type: "paragraph", content: inlineNodesToDoc(parseUserInline(part.text)) });
    }
  }
  if (content.length === 0) content.push({ type: "paragraph" });
  return { type: "doc", content };
}

// 模块单例：BlockStream 给 TailInput 挂了 key={tailKey(thread.id)}，切 Thread 必重挂，
// 实例级 ref 会随重装卸掉、按 thread 分的 Map 就永远只有一条记录。跟草稿一样走进程级单例。
export const inputHistory = new InputHistory();
