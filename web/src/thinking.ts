// 思考强度共享档位与模型发现选项（底栏 / 供应商表单 / SubThreads 共用）。
// 真源是后端 domain.ValidEfforts，经 GET /api/config/defaults 的 validEfforts 下发后由 setValidEfforts 注入。
// 下面的 FALLBACK_LEVELS 仅作首屏/后端未下发时的离线占位，不再是前后端同步义务：
// 后端增删档位时前端自动跟随，无需改这里。
// off 与 none 皆表「关闭」同义词：白名单只保留首个关语义；on 为二进制档，仅由档案/发现档位引入。
import { useSyncExternalStore } from "react";

const FALLBACK_LEVELS: readonly string[] = ["", "off", "minimal", "low", "medium", "high", "xhigh", "max"];

export interface ThinkingOption {
  value: string;
  label: string;
}

// 导出数组保持原引用：下发到达时原地刷新，既有消费点无需换 API 即可读到真源。
export const THINKING_LEVELS: string[] = [];
export const THINKING_OPTIONS: ThinkingOption[] = [];

const listeners = new Set<() => void>();
// 供 useSyncExternalStore 的稳定快照：仅在后端下发变化时换引用，React 据此重渲并使下游 useMemo 失效。
let levelsSnapshot: readonly string[] = [];

// 由后端下发列表构建档位表：归一+去重保序，始终前置 "" 自动，
// off/none 按首个保留（关语义互斥），on 二进制档不进通用手选列表。
export function setValidEfforts(levels?: readonly string[]): void {
  const source = Array.isArray(levels) && levels.length > 0 ? levels : FALLBACK_LEVELS;
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (raw: string) => {
    const v = raw.trim().toLowerCase();
    if ((v === "off" || v === "none") && (seen.has("off") || seen.has("none"))) return;
    if (!seen.has(v)) {
      seen.add(v);
      out.push(v);
    }
  };
  push("");
  for (const item of source) {
    if (typeof item !== "string") continue;
    if (item.trim().toLowerCase() === "on") continue;
    push(item);
  }
  THINKING_LEVELS.splice(0, THINKING_LEVELS.length, ...out);
  THINKING_OPTIONS.splice(
    0,
    THINKING_OPTIONS.length,
    ...out.map((value) => ({ value, label: thinkingLabel(value) })),
  );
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
  if (value === "") return "自动";
  if (value === "off" || value === "none") return "关闭";
  return value;
}

setValidEfforts();

type ModelDetails = Array<{ model: string; reasoning: boolean; reasoningLevels?: string[] }> | undefined;

// thinkingOptionsForModel：档案优先，其次发现档位，最后后端下发档位表。
// 优先级：profileOptions（档案 ThinkingOptions[0] 为默认第一项即默认；off/none 皆表关闭按首个保留、大小写归一；
//   二进制思考填 on）非空时用档案原样（仅前置 ""自动去重保序不强制 off）；
// 档案缺失/空档位时回落 details 推理档位（前置 ""自动 + off/none 按发现选用其一去重保序）；
// 无发现数据回落后端下发档位表。
export function thinkingOptionsForModel(
  details: ModelDetails,
  model: string,
  profileOptions?: string[],
  fallbackLevels: readonly string[] = THINKING_LEVELS,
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
  if (!hit || levels.length === 0) return fallbackLevels.map((value) => ({ value, label: thinkingLabel(value) }));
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

