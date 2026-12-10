// 思考强度共享档位与模型发现选项（底栏 / 供应商表单 / Subagents 共用）。
import type { ModelDetailDTO } from "./types";

export const THINKING_LEVELS = ["", "off", "low", "medium", "high", "xhigh", "max"] as const;

export interface ThinkingOption {
  value: string;
  label: string;
}

export function thinkingLabel(value: string): string {
  if (value === "") return "自动";
  if (value === "off") return "关闭";
  return value;
}

export const THINKING_OPTIONS: ThinkingOption[] = THINKING_LEVELS.map((value) => ({
  value,
  label: thinkingLabel(value),
}));

type ModelDetails = Array<{ model: string; reasoning: boolean; reasoningLevels?: string[] }> | undefined;

// thinkingOptionsForModel：档案优先，其次发现档位，最后内置表。
// 优先级：profileOptions（档案 ThinkingOptions[0] 为默认，第一项即默认；含 off 才可关闭，
//   二进制思考填 on）非空时用档案原样（仅前置 ""自动，去重保序，不强制 off）；
// 档案缺失/空档位时回落 details 推理档位（前置 ""自动 + off关闭，去重保序）；
// 无发现数据回落内置表。
export function thinkingOptionsForModel(
  details: ModelDetails,
  model: string,
  profileOptions?: string[],
): ThinkingOption[] {
  const prof = (profileOptions ?? []).filter((s) => typeof s === "string" && s.trim() !== "");
  if (prof.length > 0) {
    const seen = new Set<string>();
    const out: ThinkingOption[] = [];
    const push = (value: string) => {
      if (!seen.has(value)) {
        seen.add(value);
        out.push({ value, label: thinkingLabel(value) });
      }
    };
    push("");
    for (const lv of prof) push(lv);
    return out;
  }
  const hit = (details ?? []).find((d) => d.model === model);
  const levels = hit?.reasoningLevels ?? [];
  if (!hit || levels.length === 0) return [...THINKING_OPTIONS];
  const seen = new Set<string>();
  const out: ThinkingOption[] = [];
  const push = (value: string) => {
    if (!seen.has(value)) {
      seen.add(value);
      out.push({ value, label: thinkingLabel(value) });
    }
  };
  push("");
  push("off");
  for (const lv of levels) {
    if (typeof lv === "string" && lv.trim() !== "") push(lv);
  }
  return out;
}

// 从供应商档案取某模型的 ThinkingOptions（精确匹配 id，找不到回 undefined）。
export function profileThinkingOptions(
  profiles: Array<{ id: string; thinkingOptions?: string[] }> | undefined,
  model: string,
): string[] | undefined {
  const hit = (profiles ?? []).find((p) => p.id === model);
  if (!hit || !hit.thinkingOptions || hit.thinkingOptions.length === 0) return undefined;
  return hit.thinkingOptions;
}

// ModelDetailDTO 兼容取档位（details 行可能是 ModelDetailDTO 或旧精简行）。
export function detailLevels(d: ModelDetailDTO | { reasoningLevels?: string[] } | undefined): string[] {
  return d?.reasoningLevels ?? [];
}
