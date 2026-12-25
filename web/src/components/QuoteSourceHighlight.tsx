import { useLayoutEffect } from "react";
import type { Message, QuoteAnchor } from "../types";
import { applyQuoteHighlights, clearQuoteSourceHighlights } from "./quoteAnchor";

// 历史侧引用源文高亮（持久化高亮的渲染端）：扫全量消息里引用块的定位锚，
// 渲染落地后重算 CSS Custom Highlight（全量重建，消息变了/切 Thread 都不会留残影）。
// 单独成组件是为了把「收集锚 + 只吃 messages 引用」与 BlockStream 的滚动/live 逻辑解耦：
// 父每次 live delta 都重渲染，这里 messages 引用未变即不重算。
// revision 跟段窗口的挂载集合走：段内容卸载/重挂后 DOM 里的源文块变了，必须重算高亮。
export default function QuoteSourceHighlight({ messages, revision }: { messages: Message[]; revision: number }) {
  useLayoutEffect(() => {
    const anchors: QuoteAnchor[] = [];
    for (const m of messages) {
      for (const b of m.Blocks ?? []) {
        const a = b.Quote?.anchor;
        if (a?.lead) anchors.push(a);
      }
    }
    applyQuoteHighlights(document, anchors);
    // 只清源文高亮：即时高亮（pending）归 SelectionQuote 管，这里连它一起删会把
    // 「面板开着时新消息落地」的蓝色即时高亮擦掉且不再补回。
    return () => clearQuoteSourceHighlights();
  }, [messages, revision]);
  return null;
}
