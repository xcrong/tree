import { useMemo } from "react";
import type { BgJob, Thread, WakeQueueItem } from "../types";

// 底栏「在途」徽标入参（由选中 Thread 的摘要计数与全量明细组成；省略=未知/0）。
export interface InflightData {
  /** WakeQueue 条数（后端为 0 时省略）。 */
  waking?: number;
  /** status=="running" 的后台 exec 条数（后端为 0 时省略）。 */
  bgRunning?: number;
  /** 全量快照下发的唤醒队列明细（FIFO；非驻留/旧快照可能缺失）。 */
  wakeQueue?: WakeQueueItem[];
  /** 全量快照下发的后台命令明细（非驻留/旧快照可能缺失）。 */
  bgJobs?: BgJob[];
}

// 按字段依赖缓存：live delta 每帧重渲 App 时不重建对象，避免击穿 StatusBar 的 memo。
export function useInflight(selected?: Thread): InflightData {
  const waking = selected?.wakeQueueCount;
  const bgRunning = selected?.runningBgJobs;
  const wakeQueue = selected?.wakeQueue;
  const bgJobs = selected?.bgJobs;
  return useMemo<InflightData>(
    () => ({ waking, bgRunning, wakeQueue, bgJobs }),
    [waking, bgRunning, wakeQueue, bgJobs],
  );
}
