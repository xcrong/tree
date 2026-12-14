// 全仓唯一的 usage 归一入口：client 全量、SSE 增量、StatusBar 展示共用同一口径。
// 大小兼容 inputTokens/InputTokens/input_tokens 与多协议缓存键
// (cachedTokens/CachedTokens/cached_tokens/cache_read_input_tokens，
//  以及 responses/chat 的 *_details.cached_tokens)。
export interface NormalizedUsage {
  input?: number;
  output?: number;
  cached?: number;
  /** 上轮生成速度 TPS；后端 lastTps，旧盘/旧串缺失即 undefined（未知不编数）。 */
  tps?: number;
}

function asNum(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

export function normalizeUsage(raw: unknown): NormalizedUsage {
  if (typeof raw !== "object" || raw === null) return {};
  const u = raw as Record<string, unknown>;
  const details = (u.input_tokens_details ?? u.InputTokensDetails ?? u.prompt_tokens_details ?? u.PromptTokensDetails) as
    | Record<string, unknown>
    | undefined;
  return {
    input: asNum(u.inputTokens ?? u.InputTokens ?? u.input_tokens),
    output: asNum(u.outputTokens ?? u.OutputTokens ?? u.output_tokens),
    cached:
      asNum(u.cachedTokens ?? u.CachedTokens ?? u.cached_tokens ?? u.cache_read_input_tokens) ??
      (details ? asNum(details.cached_tokens ?? details.CachedTokens) : undefined),
    tps: asNum(u.lastTps ?? u.LastTPS ?? u.last_tps),
  };
}
