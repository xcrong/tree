import type { DefaultsInfo, ProviderInfo, StatusInfo, Thread } from "../types";

// 底栏模型选择直派生（无派生 effect、无乐观双写）：
// Thread 显式优先（无则回落运行时 current）；SubThread 工种值优先，否则父主模型
// （回落父级口径不变），再否则回落 current；思考强度取选中 DTO。
// backend 瞬时文案走独立 backendText 状态，与三字段不再混写。
export function deriveModelSelection(
  selected: Thread | undefined,
  providers: ProviderInfo[],
  defaults: DefaultsInfo | null,
  threads: Thread[],
): Pick<StatusInfo, "provider" | "model" | "thinkingEffort"> {
  const effort = selected?.thinkingEffort ?? "";
  const current = providers.find((p) => p.current) ?? providers[0];
  const currentSel = current
    ? { provider: current.id, model: current.model ?? "", thinkingEffort: effort }
    : { provider: "", model: "", thinkingEffort: effort };
  if (!selected) return currentSel;
  if (selected.parentThreadId) {
    const kd = defaults?.kinds?.[selected.kind ?? "worker"];
    if (kd?.provider) return { provider: kd.provider, model: kd.model ?? "", thinkingEffort: effort };
    const parent = threads.find((x) => x.id === selected.parentThreadId);
    if (parent?.providerId) return { provider: parent.providerId, model: parent.model ?? "", thinkingEffort: effort };
    return currentSel;
  }
  if (selected.providerId) {
    return { provider: selected.providerId, model: selected.model ?? "", thinkingEffort: effort };
  }
  return currentSel;
}
