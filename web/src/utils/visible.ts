// 可见内容判定：LiveMarkdown 各块只看“可见字符”决定是否渲染，整行树林恒定在场、不随之切换。
// 模型常先吐前导空白（换行/空格）才出正文，裸 !== "" 会把 "\n" 当正文渲染——
// 正文区肉眼还是空的。树林在 LiveMarkdown 挂载期间恒显示，不受此判定去留。
export function hasVisibleContent(s: string): boolean {
  return s.trim() !== "";
}

// 流式尾块挂载门控（唯一口径）：running 恒挂（空等位也转树林）；
// 非 running 时只有增量里还有可见字符才挂（状态滞后窗口兜底），纯空白/空一律不挂，
// 防闲置Thread 靠 "\n" 残留常驻一条小树林（切 master↔worker 多一条即此类幽灵）。
// 调用方切到非 running Thread 时应顺手清掉该 tid 的 liveMap（见 App handleSelectThread），
// 此处是最后一道门：即使 liveMap 残留，纯空白也不挂载。
export function shouldShowLive(
  status: string | undefined,
  live: {
    text: string;
    thinking: string;
    summary: string;
    tool: string;
    compact: string;
    toolName?: string;
    reasoning?: Array<{ text: string; kind?: string }>;
  },
): boolean {
  if (status === "running") return true;
  return (
    hasVisibleContent(live.text) ||
    hasVisibleContent(live.thinking) ||
    hasVisibleContent(live.summary) ||
    hasVisibleContent(live.tool) ||
    hasVisibleContent(live.toolName ?? "") ||
    hasVisibleContent(live.compact) ||
    (live.reasoning ?? []).some((r) => hasVisibleContent(r.text))
  );
}
