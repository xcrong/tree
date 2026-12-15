// provider/model 组合选项的唯一实现：底栏（StatusBar）与子线程默认（DefaultsSection）共用同一口径，
// 避免两处 SEP/有效模型/回显兜底逐字双写后悄悄漂移。
import type { ProviderInfo } from "../types";

// 组合项 value 编码分隔符（U+001F，providerId 与 model 均不可能包含该字符）。
export const SEP = "\u001f";

export interface Combo {
  providerId: string;
  // null=默认项（选中后不传 model，守后端配置值）；非空=具体模型。
  // 比较时一律以 (model ?? "") 归一，故与旧 DefaultsSection 的 "" 空标记渲染等价。
  model: string | null;
  label: string;
  value: string;
}

// 有效模型列表：当前模型 model 与 modelProfiles[].id 去重合并，model 置首位，空串过滤。
export function effectiveModels(p: ProviderInfo): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (m?: string) => {
    if (m && !seen.has(m)) {
      seen.add(m);
      out.push(m);
    }
  };
  push(p.model);
  for (const pr of p.modelProfiles ?? []) push(pr.id);
  return out;
}

export function buildComboValue(providerId: string, model?: string | null): string {
  return `${providerId}${SEP}${model ?? ""}`;
}

// DefaultsSection 原 comboLabel 逐字：无 provider 无 model 时为空串（跟随父级占位另行渲染）。
export function comboLabel(providerId: string, model?: string | null): string {
  const m = model ?? "";
  return m ? `${providerId} / ${m}` : providerId ? `${providerId} / （默认）` : "";
}

// 构造一项组合：label 走 buildCombos 原口径（provider 为空也照拼，与两处旧 push 逐字一致），
// model 空归一为 null（StatusBar 原标记）；provider 非空时 label 与 comboLabel 一致。
export function buildCombo(providerId: string, model?: string | null): Combo {
  return {
    providerId,
    model: model || null,
    label: model ? `${providerId} / ${model}` : `${providerId} / （默认）`,
    value: buildComboValue(providerId, model),
  };
}

export function parseCombo(raw: string): { provider: string; model: string } {
  const idx = raw.indexOf(SEP);
  if (idx < 0) return { provider: raw, model: "" };
  return { provider: raw.slice(0, idx), model: raw.slice(idx + SEP.length) };
}

export function findCombo(
  combos: readonly Combo[],
  providerId: string,
  model?: string | null,
): Combo | undefined {
  return combos.find((c) => c.providerId === providerId && (c.model ?? "") === (model ?? ""));
}

// DefaultsSection 原 comboValue 逐字语义（命中优先，未命中且有 provider 时现拼 value，
// 双空返回 ""，仅 model 无 provider 时也返回 ""）。
export function comboValue(combos: readonly Combo[], provider: string, model?: string | null): string {
  if (!provider && !model) return "";
  const hit = findCombo(combos, provider, model);
  if (hit) return hit.value;
  if (provider) return buildComboValue(provider, model);
  return "";
}

// 回显兜底（DefaultsSection 原 allOptions）：返回新数组，provider 非空且不在选项里时补一项保证下拉不丢回显。
export function withComboFallback(
  combos: readonly Combo[],
  providerId: string,
  model?: string | null,
): Combo[] {
  const out = [...combos];
  if (providerId && !findCombo(out, providerId, model)) {
    out.push(buildCombo(providerId, model));
  }
  return out;
}

// 每个供应商 × 其有效模型列表；无模型数据仅一项默认。
// fallback=当前回显组合（StatusBar 原口径）：provider 非空且不在列表里时补一项，model 空归一为 null。
export function buildCombos(
  providers?: readonly ProviderInfo[] | null,
  fallback?: { providerId: string; model?: string | null } | null,
): Combo[] {
  const out: Combo[] = [];
  for (const p of providers ?? []) {
    const eff = effectiveModels(p);
    if (eff.length === 0) {
      out.push(buildCombo(p.id, null));
    } else {
      for (const m of eff) {
        out.push(buildCombo(p.id, m));
      }
    }
  }
  if (fallback?.providerId && !findCombo(out, fallback.providerId, fallback.model)) {
    out.push(buildCombo(fallback.providerId, fallback.model));
  }
  return out;
}
