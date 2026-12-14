import type { ModelDetailDTO, ThreadKind } from "../../types";

export const KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];
export const PROVIDER_KINDS = ["chat", "responses", "anthropic"] as const;

export type KeyTab = "secret" | "env" | "file";

// 端点路径 → kind；多个端点同一 kind 时返回该 kind多 kind/无端点时回 fallback（供应商默认 kind），
// fallback 为空则回 ""（跟随供应商默认）；用在逐模型 kind 预填（添加/采用发现值/卡片批量加入）。
export function kindFromEndpoints(endpoints?: string[], fallbackKind = ""): string {
  const kinds = new Set<string>();
  for (const ep of endpoints ?? []) {
    if (ep.endsWith("/chat/completions")) kinds.add("chat");
    else if (ep.endsWith("/responses")) kinds.add("responses");
    else if (ep.endsWith("/messages")) kinds.add("anthropic");
  }
  if (kinds.size === 1) return [...kinds][0];
  return fallbackKind;
}

export const KIND_LABELS: Record<string, string> = {
  chat: "Chat Completions",
  responses: "Responses",
  anthropic: "Anthropic Messages",
};

// 发现详情紧凑元信息（供应商卡片/编辑弹窗共用）：档位·ctx·out·非文本模态·无工具·免费。
export function detailMeta(d: ModelDetailDTO): string {
  const bits: string[] = [];
  if (d.reasoningLevels && d.reasoningLevels.length > 0) bits.push(d.reasoningLevels.join("/"));
  else if (d.reasoning) bits.push("可思考·档位未知");
  if (d.contextTokens) bits.push(`ctx ${d.contextTokens}`);
  if (d.maxOutputTokens) bits.push(`out ${d.maxOutputTokens}`);
  const mods = (d.inputModalities ?? []).filter((m) => m !== "text");
  if (mods.length > 0) {
    const label = mods
      .map((m) => (m === "image" ? "图" : m === "video" ? "视频" : m === "audio" ? "音频" : m.toUpperCase()))
      .join("/");
    bits.push(`输入 ${label}`);
  }
  if (d.toolCall === false) bits.push("无工具");
  if (d.free) bits.push("免费");
  return bits.join(" · ");
}

// 三态开关：""=自动（未知，后端省略）/ "on"=开 / "off"=关。
export type TriState = "" | "on" | "off";

export interface ModelProfileForm {
  id: string;
  // 端点格式：空=跟随供应商默认 kind；否则该模型专用（chat|responses|anthropic）。
  kind: string;
  contextTokens: string;
  maxOutputTokens: string;
  // 逗号分隔原文，第一项=该档案默认档位；含 off 才可关闭，二进制思考填 on。
  thinkingOptions: string;
  parallelToolCalls: TriState;
  systemPromptUpdates: TriState;
}

export interface FormState {
  id: string;
  kind: string;
  baseUrl: string;
  apiKey: string;
  apiKeyEnv: string;
  apiKeyFile: string;
  profiles: ModelProfileForm[];
}

export const EMPTY_PROFILE: ModelProfileForm = {
  id: "",
  kind: "",
  contextTokens: "",
  maxOutputTokens: "",
  thinkingOptions: "",
  parallelToolCalls: "",
  systemPromptUpdates: "",
};

export const EMPTY_FORM: FormState = {
  id: "",
  kind: "",
  baseUrl: "",
  apiKey: "",
  apiKeyEnv: "",
  apiKeyFile: "",
  profiles: [],
};

// keySource 脱敏口径（后端）：api_key | api_key_file:<path> | api_key_env:<NAME> | none。
// 明文永不回显；env/file 只回显“名字/路径”，不回密钥。
export function splitKeySource(ks?: string): { tab: KeyTab; env: string; file: string; secretNote: string } {
  const fallback = { tab: "secret" as KeyTab, env: "", file: "", secretNote: "" };
  if (!ks || ks === "none") return { ...fallback, secretNote: "当前未配置 key" };
  if (ks.startsWith("api_key_env:")) {
    return { ...fallback, tab: "env", env: ks.slice("api_key_env:".length) };
  }
  if (ks.startsWith("api_key_file:")) {
    return { ...fallback, tab: "file", file: ks.slice("api_key_file:".length) };
  }
  if (ks === "api_key") {
    return { ...fallback, secretNote: "当前已配置密文 key，不回显；留空即保持" };
  }
  return fallback;
}

// *bool -> 三态（nil/缺失=自动）。
export function boolPtrToTri(v?: boolean): TriState {
  if (v === true) return "on";
  if (v === false) return "off";
  return "";
}

// 三态 -> *bool（自动=undefined，后端省略）。
export function triToBoolPtr(t: TriState): boolean | undefined {
  if (t === "on") return true;
  if (t === "off") return false;
  return undefined;
}

// 档案档位数组 -> 表单逗号原文。
export function thinkingToText(opts?: string[]): string {
  return (opts ?? []).join(", ");
}

// 表单逗号原文 -> 档案档位数组（split(",") trim+小写归一（与后端 NormalizeEffort 同口径）、
// 去空、off/none 皆表关闭按首个保留、去重保序；chips 选中判定大小写敏感故归一）。
export function parseThinkingText(s: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of s.split(",")) {
    const x = raw.trim().toLowerCase();
    if (x === "") continue;
    if ((x === "off" || x === "none") && (seen.has("off") || seen.has("none"))) continue;
    if (!seen.has(x)) {
      seen.add(x);
      out.push(x);
    }
  }
  return out;
}
