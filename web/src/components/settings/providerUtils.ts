import type { ThreadKind } from "../../types";

export const KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];
export const PROVIDER_KINDS = ["chat", "responses", "anthropic"] as const;

export type KeyTab = "secret" | "env" | "file";

export function parseModelsText(s: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const x of s
    .split(",")
    .flatMap((part) => part.split("\n"))
    .map((x) => x.trim())) {
    if (x !== "" && !seen.has(x)) {
      seen.add(x);
      out.push(x);
    }
  }
  return out;
}

export function modelsToText(models?: string[]): string {
  return (models ?? []).join(", ");
}

export interface FormState {
  id: string;
  kind: string;
  baseUrl: string;
  model: string;
  modelsText: string;
  apiKey: string;
  apiKeyEnv: string;
  apiKeyFile: string;
}

export const EMPTY_FORM: FormState = {
  id: "",
  kind: "chat",
  baseUrl: "",
  model: "",
  modelsText: "",
  apiKey: "",
  apiKeyEnv: "",
  apiKeyFile: "",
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
