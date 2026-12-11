// BlockStream .stream.doc 同父级下 LiveMarkdown 与 TailInput 的 key 必须互异、且都随 thread 走。
// 修前两子共用 key={thread.id}，选中哪个 Thread，console 就刷哪个 th_* 的 duplicate key
//（本次 th_111/th_112）；都不随 thread 走则切会话不重挂、残留旧 live/草稿。
export function liveKey(threadId: string): string {
  return `live:${threadId}`;
}

export function tailKey(threadId: string): string {
  return `tail:${threadId}`;
}
