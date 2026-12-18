// 全仓唯一的 usage 归一入口：client 全量、SSE 增量、StatusBar 展示共用同一口径。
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
