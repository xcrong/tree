// 思考强度共享档位与模型发现选项（底栏 / 供应商表单 / SubThreads 共用）。
// 真源是后端 domain.ValidEfforts，经 GET /api/config/defaults 的 validEfforts 下发后由 setValidEfforts 注入。
// 下面的 FALLBACK_LEVELS 仅作首屏/后端未下发时的离线占位，不再是前后端同步义务：
// 后端增删档位时前端自动跟随，无需改这里。
// 档位一律显式、无「自动」空档：选项即模型档案声明档位（缺失回落后端下发档位表），
// 存量空值/档案外值按首项（档案默认档）解析展示，与后端 resolveEffort 同口径。
// off 与 none 皆表「关闭」同义词：白名单只保留首个关语义；on 为二进制档，仅由档案/发现档位引入。
import { useSyncExternalStore } from "react";
import { getLocale } from "./i18n";
import type { ProviderInfo } from "./types";

const FALLBACK_LEVELS: readonly string[] = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];

export interface ThinkingOption {
  value: string;
  label: string;
}

export const THINKING_LEVELS: string[] = [];

const listeners = new Set<() => void>();
// 供 useSyncExternalStore 的稳定快照：仅在后端下发变化时换引用，React 据此重渲并使下游 useMemo 失效。
let levelsSnapshot: readonly string[] = [];

// 由后端下发列表构建档位表：归一+去重保序；
// off/none 按首个保留（关语义互斥）；空串（旧「自动」语义）与 on 二进制档不进通用手选列表。
export function setValidEfforts(levels?: readonly string[]): void {
  const source = Array.isArray(levels) && levels.length > 0 ? levels : FALLBACK_LEVELS;
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (raw: string) => {
    const v = raw.trim().toLowerCase();
    if (v === "") return;
    if ((v === "off" || v === "none") && (seen.has("off") || seen.has("none"))) return;
    if (!seen.has(v)) {
      seen.add(v);
      out.push(v);
    }
  };
  for (const item of source) {
    if (typeof item !== "string") continue;
    if (item.trim().toLowerCase() === "on") continue;
    push(item);
  }
  THINKING_LEVELS.splice(0, THINKING_LEVELS.length, ...out);
  levelsSnapshot = out;
  for (const fn of listeners) fn();
}

// 订阅后端档位表刷新（StatusBar/表单消费点调用，保证下发到达后重渲）；
// 返回当前生效的档位数组快照。
export function useValidEfforts(): readonly string[] {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => { listeners.delete(cb); };
    },
    () => levelsSnapshot,
  );
}

export function thinkingLabel(value: string): string {
  if (value === "off" || value === "none") return getLocale() === "en" ? "Off" : "关闭";
  return value;
}

setValidEfforts();

type ModelDetails = Array<{ model: string; reasoning: boolean; reasoningLevels?: string[] }> | undefined;

// 档位选项去重归一骨架：归一（trim+小写）后保序入表，off/none 关语义互斥只留首个，空项跳过。
function buildThinkingOptions(values: readonly string[]): ThinkingOption[] {
  const seen = new Set<string>();
  const out: ThinkingOption[] = [];
  const push = (raw: string) => {
    const v = raw.trim().toLowerCase();
    if (v === "") return;
    if ((v === "off" || v === "none") && (seen.has("off") || seen.has("none"))) return;
    if (!seen.has(v)) {
      seen.add(v);
      out.push({ value: v, label: thinkingLabel(v) });
    }
  };
  for (const value of values) push(value);
  return out;
}

// thinkingOptionsForModel：档案优先，其次发现档位，最后后端下发档位表；全部显式档位，不前置「自动」。
// 优先级：profileOptions 非空时原样（归一/去重保序，不强制 off）；
// 档案缺失/空档位时回落 details 推理档位（关语义取发现首个，无则补 off）；
// 无发现数据回落后端下发档位表。
export function thinkingOptionsForModel(
  details: ModelDetails,
  model: string,
  profileOptions?: string[],
  fallbackLevels: readonly string[] = THINKING_LEVELS,
): ThinkingOption[] {
  const prof = (profileOptions ?? []).filter((s) => typeof s === "string" && s.trim() !== "");
  if (prof.length > 0) return buildThinkingOptions(prof);
  const hit = (details ?? []).find((d) => d.model === model);
  const levels = hit?.reasoningLevels ?? [];
  if (!hit || levels.length === 0) return buildThinkingOptions(fallbackLevels);
  // 关语义互斥：发现档位中首个出现的关语义（off/none 大小写归一后判定）为关其余丢弃；
  // 无关语义时默认补 off；随后逐项归一并入。
  let closed = "";
  for (const lv of levels) {
    const v = typeof lv === "string" ? lv.trim().toLowerCase() : "";
    if ((v === "off" || v === "none") && !closed) closed = v;
  }
  return buildThinkingOptions([closed || "off", ...levels]);
}

// 存量思考强度 → 显式展示档位：命中选项即原值，否则回退首项（档案默认档，后端 resolveEffort 同口径）；
// 选项为空回 ""（无可选档位）。选什么显示什么，不合成隐式兜底项。
export function resolveThinkingEffort(options: readonly ThinkingOption[], stored: string): string {
  const want = stored.trim().toLowerCase();
  if (want !== "" && options.some((o) => o.value === want)) return want;
  return options[0]?.value ?? "";
}

// 循环切下一档（Shift+Tab 快捷键）：以显式展示档位为起点顺移一格，末端回到首项；
// 选项 <=1 时无可切，回 null 让调用方放行该按键。
export function cycleThinkingEffort(options: readonly ThinkingOption[], stored: string): string | null {
  if (options.length <= 1) return null;
  const cur = resolveThinkingEffort(options, stored);
  const idx = options.findIndex((o) => o.value === cur);
  return options[(idx + 1) % options.length]!.value;
}

// provider/model → 显式档位选项（底栏 / 默认模型 / 模型派生共用唯一口径）：
// 取该供应商该模型档案 ThinkingOptions，缺失/空档位回落后端下发档位表。
export function modelThinkingOptions(
  providers: readonly ProviderInfo[] | undefined,
  providerId: string,
  model: string,
  fallbackLevels: readonly string[] = THINKING_LEVELS,
): ThinkingOption[] {
  const provider = (providers ?? []).find((p) => p.id === providerId);
  const prof = profileThinkingOptions(provider?.modelProfiles, model);
  return thinkingOptionsForModel(undefined, model, prof, fallbackLevels);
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
