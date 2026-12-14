// 思考强度共享档位与模型发现选项（底栏 / 供应商表单 / SubThreads 共用）。
// 后端 ValidEffort 白名单含 minimal/none（网关常用：minimal 最低档、none 为关，如 hy4-flash 首档即 none）：
// 前端内置表须同步包含，否则无档案模型选不到 minimal、网关 none 会和 off 并存重复。
// off 与 none 皆表「关闭」同义词：内置表只保留 off（默认关语义），none 仅由发现档位按需注入。
export const THINKING_LEVELS = ["", "off", "minimal", "low", "medium", "high", "xhigh", "max"] as const;

export interface ThinkingOption {
  value: string;
  label: string;
}

export function thinkingLabel(value: string): string {
  if (value === "") return "自动";
  if (value === "off" || value === "none") return "关闭";
  return value;
}

export const THINKING_OPTIONS: ThinkingOption[] = THINKING_LEVELS.map((value) => ({
  value,
  label: thinkingLabel(value),
}));

type ModelDetails = Array<{ model: string; reasoning: boolean; reasoningLevels?: string[] }> | undefined;

// thinkingOptionsForModel：档案优先，其次发现档位，最后内置表。
// 优先级：profileOptions（档案 ThinkingOptions[0] 为默认第一项即默认；off/none 皆表关闭按首个保留、大小写归一；
//   二进制思考填 on）非空时用档案原样（仅前置 ""自动去重保序不强制 off）；
// 档案缺失/空档位时回落 details 推理档位（前置 ""自动 + off/none 按发现选用其一去重保序）；
// 无发现数据回落内置表（内置表只有 off）。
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
      const v = value.trim().toLowerCase();
      if ((v === "off" || v === "none") && (seen.has("off") || seen.has("none"))) return;
      if (!seen.has(v)) {
        seen.add(v);
        out.push({ value: v, label: thinkingLabel(v) });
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
    const v = value.trim().toLowerCase();
    if ((v === "off" || v === "none") && (seen.has("off") || seen.has("none"))) return;
    if (!seen.has(v)) {
      seen.add(v);
      out.push({ value: v, label: thinkingLabel(v) });
    }
  };
  push("");
  // 关语义互斥：发现档位中首个出现的关语义（off/none 大小写归一后判定）为关其余丢弃；
  // 无关语义时默认补 off；随后逐项归一并入（push 内同样互斥大小写变体）。
  let closed = "";
  for (const lv of levels) {
    const v = typeof lv === "string" ? lv.trim().toLowerCase() : "";
    if ((v === "off" || v === "none") && !closed) closed = v;
  }
  push(closed || "off");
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

