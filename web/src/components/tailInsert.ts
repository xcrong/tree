// 外部内容（选区引用块 / 文本引用 / 终端选中）进尾输入草稿的统一通道：
// 已挂载的 TailInput 注册插入口走编辑器事务（onUpdate 自己持久化）；
// 未挂载（终端 Tab 下 BlockStream 已卸载、或已不在 Thread 视图）才回落 store + 落盘。
// 两路互斥、同一份内容只进其中一路：编辑器那路若再写一份 store 副本，
// 重挂载装回时就可能与编辑器里已经 dispatch 的同一份内容叠成两份——只进一路才只出现一次。
import type { PromptQuote } from "../api/client";
import { log } from "../log";
import { persistThreadDraft, tailDrafts } from "./tailDrafts";

export type TailInsertFn = (text: string) => boolean;
/** 引用块插入口：payload 带引文/评论/定位锚（结构见 api/client.ts PromptQuote）。 */
export type TailInsertQuoteFn = (quote: PromptQuote) => boolean;

const registry = new Map<string, TailInsertFn>();
const quoteRegistry = new Map<string, TailInsertQuoteFn>();

// 注册已挂载编辑器的插入口（同 thread 同时最多一个，后注册的覆盖先注册的）；
// 返回退订函数：身份不符（已被后来的注册覆盖）的退订不误删现行注册。
export function registerTailInsert(threadId: string, fn: TailInsertFn): () => void {
  if (!threadId) return () => {};
  registry.set(threadId, fn);
  return () => {
    if (registry.get(threadId) === fn) registry.delete(threadId);
  };
}

export function registerTailQuoteInsert(threadId: string, fn: TailInsertQuoteFn): () => void {
  if (!threadId) return () => {};
  quoteRegistry.set(threadId, fn);
  return () => {
    if (quoteRegistry.get(threadId) === fn) quoteRegistry.delete(threadId);
  };
}

export function insertIntoThread(threadId: string, text: string): void {
  if (!threadId || text === "") return;
  const fn = registry.get(threadId);
  if (fn) {
    try {
      // 编辑器已 dispatch 事务即算成功：草稿由 onUpdate 的既有节流/内存保存兜底，这里不写 store。
      if (fn(text)) return;
    } catch (e) {
      log.warn("input.external_insert_handler_failed", "已挂载编辑器插入失败，回落草稿存储 thread=" + threadId, e);
    }
  }
  const doc = tailDrafts.appendText(threadId, text);
  void persistThreadDraft(threadId, doc);
}

// 引用块进草稿：已挂载走编辑器事务（光标落到块后），未挂载回落 store 追加节点再落盘。
export function insertQuoteIntoThread(threadId: string, quote: PromptQuote): void {
  if (!threadId) return;
  const fn = quoteRegistry.get(threadId);
  if (fn) {
    try {
      if (fn(quote)) return;
    } catch (e) {
      log.warn("input.external_insert_quote_failed", "已挂载编辑器插入引用块失败，回落草稿存储 thread=" + threadId, e);
    }
  }
  const doc = tailDrafts.appendQuote(threadId, quote);
  void persistThreadDraft(threadId, doc);
}
