import { t } from "../../i18n";
import type { ModelDetailDTO, ModelProfileDTO, ProviderModelsResult, ThreadKind } from "../../types";

// 工种默认只配 SubThread 三工种；super 是单例总管，模型走底栏 per-thread 绑定，不进默认模型页。
export const KINDS: Array<Exclude<ThreadKind, "super">> = ["worker", "explorer", "reviewer"];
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
  else if (d.reasoning) bits.push(t("可思考·档位未知"));
  if (d.contextTokens) bits.push(`ctx ${d.contextTokens}`);
  if (d.maxOutputTokens) bits.push(`out ${d.maxOutputTokens}`);
  const mods = (d.inputModalities ?? []).filter((m) => m !== "text");
  if (mods.length > 0) {
    const label = mods
      .map((m) => (m === "image" ? t("图") : m === "video" ? t("视频") : m === "audio" ? t("音频") : m.toUpperCase()))
      .join("/");
    bits.push(t("输入 {label}", { label }));
  }
  if (d.toolCall === false) bits.push(t("无工具"));
  if (d.free) bits.push(t("免费"));
  return bits.join(" · ");
}

// 三态开关：""=自动（未知，后端省略）/ "on"=开 / "off"=关。
export type TriState = "" | "on" | "off";

interface ModelProfileForm {
  id: string;
  // 端点格式：空=跟随供应商默认 kind；否则该模型专用（chat|responses|anthropic）。
  kind: string;
  contextTokens: string;
  maxOutputTokens: string;
  // 逗号分隔原文，第一项=该档案默认档位；含 off 才可关闭，二进制思考填 on。
  thinkingOptions: string;
  parallelToolCalls: TriState;
  systemPromptUpdates: TriState;
  // 视觉三态：""=未声明（默认支持）/ "on"=支持 / "off"=不支持。
  vision: TriState;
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
  vision: "",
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
  if (!ks || ks === "none") return { ...fallback, secretNote: t("当前未配置 key") };
  if (ks.startsWith("api_key_env:")) {
    return { ...fallback, tab: "env", env: ks.slice("api_key_env:".length) };
  }
  if (ks.startsWith("api_key_file:")) {
    return { ...fallback, tab: "file", file: ks.slice("api_key_file:".length) };
  }
  if (ks === "api_key") {
    return { ...fallback, secretNote: t("当前已配置密文 key，不回显；留空即保持") };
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

// detailVision 只读后端发现详情下发的 vision 三态（同源 providers.VisionFromModalities）；
// undefined=上游未说明，前端不按 inputModalities 复算。
export function detailVision(d?: ModelDetailDTO): boolean | undefined {
  return d?.vision;
}

// 发现详情 -> 档案 DTO（覆盖写入新增行用）。fallbackKind=供应商默认 kind：
// 多端点/无端点模型回跟随默认，避免逐模型必填被拦；默认空时须由提交校验指明。
export function detailToDTO(d: ModelDetailDTO, fallbackKind = ""): ModelProfileDTO {
  const out: ModelProfileDTO = { id: d.model };
  const kind = kindFromEndpoints(d.nativeEndpoints, fallbackKind);
  if (kind) out.kind = kind;
  if (d.contextTokens) out.contextTokens = d.contextTokens;
  if (d.maxOutputTokens) out.maxOutputTokens = d.maxOutputTokens;
  if (d.reasoningLevels && d.reasoningLevels.length > 0) out.thinkingOptions = [...d.reasoningLevels];
  if (d.vision !== undefined) out.vision = d.vision;
  return out;
}

interface UpstreamSyncPlan {
  // 写入的档案：上游勾选行按上游顺序，随后追加默认保留的上游未返回行。
  profiles: ModelProfileDTO[];
  added: string[];
  kept: string[];
  // 本地有、上游已无的全部 ID（含保留与显式移除）。
  gone: string[];
  // 上游仍未勾选的既有档案：按 dropped 语义移除。
  dropped: string[];
  removedGone: string[];
  goneKept: string[];
  // 新增行缺端点格式且供应商默认 kind 为空：写不进去，须先设默认或手选。
  needKind: string[];
}

// planUpstreamSync 按勾选生成写入档案：已配置行（含手调上限/档位/vision）原样保留；
// 新增行按发现详情建；上游未返回的本地档案默认保留，只在 removed 中显式勾选才移除。
export function planUpstreamSync(
  existing: ModelProfileDTO[],
  upstreamModels: string[],
  picked: string[],
  details: ModelDetailDTO[],
  fallbackKind = "",
  removed: string[] = [],
): UpstreamSyncPlan {
  const byId = new Map(existing.map((p) => [p.id, p]));
  const upstream = new Set(upstreamModels);
  const pick = new Set(picked);
  const remove = new Set(removed);
  const detailOf = new Map(details.map((d) => [d.model, d]));
  const profiles: ModelProfileDTO[] = [];
  const added: string[] = [];
  const kept: string[] = [];
  const needKind: string[] = [];
  const seen = new Set<string>();
  for (const m of upstreamModels) {
    if (!pick.has(m) || seen.has(m)) continue;
    seen.add(m);
    const existingRow = byId.get(m);
    if (existingRow) {
      profiles.push(existingRow);
      kept.push(m);
      continue;
    }
    const d = detailOf.get(m);
    const dto = d ? detailToDTO(d, fallbackKind) : { id: m };
    // 无发现详情时档案跟随供应商默认 kind：默认非空即可写，空才拦。
    if (!dto.kind && fallbackKind === "") needKind.push(m);
    profiles.push(dto);
    added.push(m);
  }
  const dropped = existing.filter((p) => upstream.has(p.id) && !pick.has(p.id)).map((p) => p.id);
  const gone = existing.filter((p) => !upstream.has(p.id)).map((p) => p.id);
  const removedGone = gone.filter((id) => remove.has(id));
  const goneKept = gone.filter((id) => !remove.has(id));
  for (const id of goneKept) profiles.push(byId.get(id)!);
  return { profiles, added, kept, gone, dropped, removedGone, goneKept, needKind };
}

// 合并勾选：首次拉取全选，后续只保留仍在本次上游列表中的项（含用户清空的全不选）。
export function mergePickSelection(prev: string[] | undefined, upstream: string[]): string[] {
  if (prev === undefined) return [...new Set(upstream)];
  const keep = new Set(prev);
  return [...new Set(upstream)].filter((m) => keep.has(m));
}

// 表单预览结论：把 source/error/空列表统一成 UI 文案，避免上游失败或空列表被当成「都已添加」。
export function previewOutcome(r: ProviderModelsResult): { ok: boolean; error: string; note: string } {
  if (r.source === "upstream") {
    if (r.models.length > 0) return { ok: true, error: "", note: t("上游 {n} 个模型", { n: r.models.length }) };
    return {
      ok: false,
      error: "",
      note: t("上游返回了空列表，无法判断可用模型（检查地址/权限或上游不支持 /models）"),
    };
  }
  return {
    ok: false,
    error: r.error || t("拉取失败，请检查地址与密钥"),
    note: t("上游拉取失败，未获取到可用模型列表"),
  };
}

// keySource 脱敏展示：只回显来源，不暴露后端原始串。
export function humanKeySource(ks?: string): string {
  if (!ks || ks === "none") return t("未配置 key");
  if (ks === "api_key") return t("已配置密文 key");
  if (ks.startsWith("api_key_env:")) return t("环境变量 {name}", { name: ks.slice("api_key_env:".length) });
  if (ks.startsWith("api_key_file:")) return t("密钥文件 {path}", { path: ks.slice("api_key_file:".length) });
  return ks;
}

// ---- 手动编辑即时校验（与后端 Validate 同口径，另加格式层人话提示） ----
// 提交与字段旁红字共用这一份，避免「表单说没事、后端才报错」。

export type FormField = "id" | "baseUrl" | "key" | "profiles" | "profileId" | "profileKind" | "contextTokens" | "maxOutputTokens";

export interface FormIssue {
  field: FormField;
  /** profiles 相关问题定位到档案下标；其余为 -1。 */
  profileIdx: number;
  message: string;
}

/** token 数手填解析：纯数字、千分位逗号/下划线、128k / 1m 后缀（k=1000、m=1000000）。
 *  空串回 undefined（用默认）；非法回 null。 */
export function parseTokenCount(raw: string): number | undefined | null {
  const s = raw.trim().replace(/[,_]/g, "");
  if (s === "") return undefined;
  const m = /^(\d+(?:\.\d+)?)([km])?$/i.exec(s);
  if (!m) return null;
  const mult = m[2]?.toLowerCase() === "k" ? 1000 : m[2]?.toLowerCase() === "m" ? 1000000 : 1;
  const n = Number(m[1]) * mult;
  if (!Number.isInteger(n) || n <= 0) return null;
  return n;
}

export function validateProviderForm(
  form: FormState,
  keyTab: KeyTab,
  opts: { isEditing: boolean; existingIds?: string[] },
): { errors: FormIssue[]; warnings: FormIssue[] } {
  const errors: FormIssue[] = [];
  const warnings: FormIssue[] = [];
  const err = (field: FormField, message: string, profileIdx = -1) => errors.push({ field, profileIdx, message });
  const warn = (field: FormField, message: string, profileIdx = -1) => warnings.push({ field, profileIdx, message });

  const id = form.id.trim();
  if (!opts.isEditing) {
    if (id === "") err("id", t("名称 id 必填，如 my-openai"));
    else if (/[\s/?#]/.test(id)) err("id", t("名称 id 不要带空格或 / ? #，它会进接口路径"));
    else if ((opts.existingIds ?? []).includes(id)) err("id", t("已有同名供应商「{id}」，换个名称或去编辑它", { id }));
  }

  const baseUrl = form.baseUrl.trim();
  if (baseUrl === "") err("baseUrl", t("接口地址必填，如 https://api.example.com/v1"));
  else {
    let url: URL | null = null;
    try {
      url = new URL(baseUrl);
    } catch {
      url = null;
    }
    if (!url || (url.protocol !== "http:" && url.protocol !== "https:") || url.hostname === "") {
      err("baseUrl", t("接口地址要以 http:// 或 https:// 开头，如 https://api.example.com/v1"));
    } else if (/\/(chat\/completions|responses|messages)$/.test(url.pathname)) {
      warn("baseUrl", t("地址已带协议端点后缀，通常填到 /v1 即可，后端会自动拼端点"));
    }
  }

  const keyValues: Record<KeyTab, string> = {
    secret: form.apiKey.trim(),
    env: form.apiKeyEnv.trim(),
    file: form.apiKeyFile.trim(),
  };
  const filledTabs = (Object.keys(keyValues) as KeyTab[]).filter((k) => keyValues[k] !== "");
  if (keyValues[keyTab] === "" && filledTabs.length > 0) {
    // 填了别的 tab 又切走：保存只带当前 tab，不拦就会静默丢 key。
    err("key", t("密钥填在另一个页签里，保存只带当前页签——切回去，或在这里填"));
  } else if (!opts.isEditing && filledTabs.length === 0) {
    err("key", t("密钥三选一必填：密文、环境变量名或文件路径"));
  }
  if (keyTab === "env" && keyValues.env !== "" && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(keyValues.env)) {
    err("key", t("环境变量名只能是字母、数字和下划线，且不能以数字开头"));
  }
  if (keyTab === "secret" && /^bearer\s/i.test(keyValues.secret)) {
    warn("key", t("密钥带了 Bearer 前缀，通常只填 key 本身"));
  }

  if (form.profiles.length === 0) {
    err("profiles", t("至少 1 个模型档案：拉取模型列表添加，或点「+ 添加模型」手填"));
  }
  const seen = new Set<string>();
  form.profiles.forEach((pf, i) => {
    const pid = pf.id.trim();
    if (pid === "") err("profileId", t("档案 {n} 的模型 ID 必填", { n: i + 1 }), i);
    else if (seen.has(pid)) err("profileId", t("模型 ID 重复：{id}", { id: pid }), i);
    seen.add(pid);
    if (!form.kind && !pf.kind) {
      err("profileKind", t("未选端点格式：给供应商选默认，或给这个模型选"), i);
    }
    const ctx = parseTokenCount(pf.contextTokens);
    const out = parseTokenCount(pf.maxOutputTokens);
    if (ctx === null) err("contextTokens", t("上下文上限填正整数，可写 128k / 1m，空=默认 300000"), i);
    if (out === null) err("maxOutputTokens", t("单次输出上限填正整数，可写 32k，空=默认 32000"), i);
    if (typeof ctx === "number" && typeof out === "number" && out > ctx) {
      warn("maxOutputTokens", t("单次输出上限比上下文上限还大，确认没填反"), i);
    }
  });
  return { errors, warnings };
}
