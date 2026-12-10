import type { ThreadKind } from "../../types";

export const KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];
export const PROVIDER_KINDS = ["chat", "responses", "anthropic"] as const;

export type KeyTab = "secret" | "env" | "file";

// 三态开关：""=自动（未知，后端省略）/ "on"=开 / "off"=关。
export type TriState = "" | "on" | "off";

export interface ModelProfileForm {
  id: string;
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
  defaultModel: string;
  profiles: ModelProfileForm[];
}

export const EMPTY_PROFILE: ModelProfileForm = {
  id: "",
  contextTokens: "",
  maxOutputTokens: "",
  thinkingOptions: "",
  parallelToolCalls: "",
  systemPromptUpdates: "",
};

export const EMPTY_FORM: FormState = {
  id: "",
  kind: "chat",
  baseUrl: "",
  apiKey: "",
  apiKeyEnv: "",
  apiKeyFile: "",
  defaultModel: "",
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

// 表单逗号原文 -> 档案档位数组（split(",") trim 去空，去重保序）。
export function parseThinkingText(s: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const x of s
    .split(",")
    .map((x) => x.trim())
    .filter((x) => x !== "")) {
    if (!seen.has(x)) {
      seen.add(x);
      out.push(x);
    }
  }
  return out;
}
