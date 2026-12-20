import type { ThreadUsage } from "../types";

// 全仓唯一的 usage 归一/构造/累加入口：client 全量、SSE 增量、StatusBar 展示共用同一口径。
// 后端只写两种键名：
// - Thread DTO 的 usageDTO 显式小驼峰：inputTokens/outputTokens/cachedTokens/lastTps；
// - SSE task_updated 的 Usage（Go struct 无 json tag）：InputTokens/OutputTokens/CachedTokens。
export interface NormalizedUsage {
  input?: number;
  output?: number;
  cached?: number;
  /** 上轮生成速度 TPS；来自 Thread DTO 的 lastTps 字段，缺失即 undefined（未知不编数）。 */
  tps?: number;
}

function asNum(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

export function normalizeUsage(raw: unknown): NormalizedUsage {
  if (typeof raw !== "object" || raw === null) return {};
  const u = raw as Record<string, unknown>;
  return {
    input: asNum(u.inputTokens ?? u.InputTokens),
    output: asNum(u.outputTokens ?? u.OutputTokens),
    cached: asNum(u.cachedTokens ?? u.CachedTokens),
    tps: asNum(u.lastTps),
  };
}

// 归一值 → Thread.usage 存储形态（小驼峰）；全未知返回 undefined（不编 0）。
export function toThreadUsage(u: NormalizedUsage): ThreadUsage | undefined {
  const out: ThreadUsage = {};
  if (u.input != null) out.inputTokens = u.input;
  if (u.output != null) out.outputTokens = u.output;
  if (u.cached != null) out.cachedTokens = u.cached;
  if (u.tps != null) out.lastTps = u.tps;
  return out.inputTokens != null || out.outputTokens != null || out.cachedTokens != null || out.lastTps != null
    ? out
    : undefined;
}

// 全量构造点（Thread DTO 边界）：任意形态 raw → Thread.usage，缺失/全空返回 undefined。
export function usageFromRaw(raw: unknown): ThreadUsage | undefined {
  return toThreadUsage(normalizeUsage(raw));
}

// SSE usage 增量累加：已有 + 增量（任一侧有值即建账）；lastTps 不经 SSE 下发，
// 缺省沿用原值（不能因整对象重建被清零），增量带 lastTps 时才覆盖。
export function addUsage(prevRaw: unknown, deltaRaw: unknown): ThreadUsage | undefined {
  const prev = normalizeUsage(prevRaw);
  const delta = normalizeUsage(deltaRaw);
  const sum = (a?: number, b?: number): number | undefined =>
    a != null || b != null ? (a ?? 0) + (b ?? 0) : undefined;
  return toThreadUsage({
    input: sum(prev.input, delta.input),
    output: sum(prev.output, delta.output),
    cached: sum(prev.cached, delta.cached),
    tps: delta.tps ?? prev.tps,
  });
}
