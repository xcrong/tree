// 轮询快照归属判定：只有快照记录的就是当前选中 Thread 时才可展示/可操作。
// 同一 Thread 的旧值可以沿用（5s 轮询间隙防底栏闪烁）；tid 不匹配一律视为无数据，
// 避免把 A 的分支、+/- 行数、上下文占比挂到 B 上，也避免推拉确认文案指向 A 而动作
// 实际打在 B 的工作区。
export function snapshotForThread<T>(
  snap: { tid: string; v: T | null },
  threadId: string,
): T | null {
  return snap.tid === threadId ? snap.v : null;
}
