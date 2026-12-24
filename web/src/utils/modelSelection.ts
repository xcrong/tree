import type { DefaultsInfo, ProviderInfo, StatusInfo, Thread } from "../types";
import { modelThinkingOptions, resolveThinkingEffort } from "../thinking";

// 底栏模型选择直派生（无派生 effect、无乐观双写）：
// Thread 显式优先（无则回落运行时 current）；SubThread 工种值优先，否则父主模型
// （回落父级口径不变），再否则回落 current；思考强度=模型显式档位：选中 DTO 的存量值命中该模型档位则保留，
// 否则落到该模型档案默认首档（与后端 resolveEffort 同口径，无「自动」空档）。
// backend 瞬时文案走独立 backendText 状态，与三字段不再混写。
export function deriveModelSelection(
  selected: Thread | undefined,
  providers: ProviderInfo[],
  defaults: DefaultsInfo | null,
  threads: Thread[],
): Pick<StatusInfo, "provider" | "model" | "thinkingEffort"> {
  const effort = selected?.thinkingEffort ?? "";
  const pick = (providerId: string, model: string): Pick<StatusInfo, "provider" | "model" | "thinkingEffort"> => ({
    provider: providerId,
    model,
    thinkingEffort: resolveThinkingEffort(
      modelThinkingOptions(providers, providerId, model),
      effort,
    ),
  });
  const current = providers.find((p) => p.current) ?? providers[0];
  if (!selected) return current ? pick(current.id, current.model ?? "") : { provider: "", model: "", thinkingEffort: effort };
  if (selected.parentThreadId) {
    const kd = defaults?.kinds?.[selected.kind ?? "worker"];
    if (kd?.provider) return pick(kd.provider, kd.model ?? "");
    const parent = threads.find((x) => x.id === selected.parentThreadId);
    if (parent?.providerId) return pick(parent.providerId, parent.model ?? "");
    return current ? pick(current.id, current.model ?? "") : { provider: "", model: "", thinkingEffort: effort };
  }
  if (selected.providerId) return pick(selected.providerId, selected.model ?? "");
  return current ? pick(current.id, current.model ?? "") : { provider: "", model: "", thinkingEffort: effort };
}
