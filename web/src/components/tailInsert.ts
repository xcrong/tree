// 外部文本（选区引用 / 终端选中）进尾输入草稿的统一通道：
// 已挂载的 TailInput 注册一个插入口走编辑器事务（onUpdate 自己持久化）；
// 未挂载（终端 Tab 下 BlockStream 已卸载、或已不在 Thread 视图）才回落 store + 落盘。
// 两路互斥、同一份文本只进其中一路：编辑器那路若再写一份 store 副本，
// 重挂载装回时就可能与编辑器里已经 dispatch 的同一份文本叠成两份——只进一路才只出现一次。
import { log } from "../log";
import { persistThreadDraft, tailDrafts } from "./tailDrafts";

export type TailInsertFn = (text: string) => boolean;

const registry = new Map<string, TailInsertFn>();

// 注册已挂载编辑器的插入口（同 thread 同时最多一个，后注册的覆盖先注册的）；
// 返回退订函数：身份不符（已被后来的注册覆盖）的退订不误删现行注册。
export function registerTailInsert(threadId: string, fn: TailInsertFn): () => void {
  if (!threadId) return () => {};
  registry.set(threadId, fn);
  return () => {
    if (registry.get(threadId) === fn) registry.delete(threadId);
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
