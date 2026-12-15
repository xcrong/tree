// 设置页：左导航 + 右内容，只有已实现的页面才出现在这里。
// 通用（主题三态，入口自底栏搬来）/ 供应商（增删改/拉模型）/ 子线程默认（只配 SubThread 工种默认，主模型走底栏）/ MCP（只读）/ 软件更新。

import { useCallback, useEffect, useRef, useState, type ReactElement, type RefObject } from "react";
import {
  createProvider,
  deleteProvider,
  fetchProviderModels,
  getDefaults,
  listProviders,
  previewProviderModels,
  setDefaults,
  toErrorMessage,
  switchProvider,
  updateProvider,
} from "../api/client";
import { log } from "../log";
import type {
  DefaultsInfo,
  ModelDetailDTO,
  ModelProfileDTO,
  ProviderInfo,
  ProviderModelsResult,
  ThreadKind,
} from "../types";
import { THEME_KEY, applyTheme, loadTheme, type ThemeMode } from "../utils/theme";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import DefaultsSection from "./settings/DefaultsSection";
import UpdateSection from "./settings/UpdateSection";
import McpSection from "./settings/McpSection";
import {
  EMPTY_FORM,
  boolPtrToTri,
  kindFromEndpoints,
  parseThinkingText,
  splitKeySource,
  thinkingToText,
  triToBoolPtr,
  type FormState,
  type KeyTab,
} from "./settings/providerUtils";

export type SettingsTab = "general" | "providers" | "subthreads" | "mcp" | "update";

/** App 遮罩点击守卫契约：无脏返回 true（App 照常卸载、Settings 不自关）；
 *  有脏弹行内放弃确认并返回 false（App 不卸载），确认放弃后走原关闭路径自关。 */
export interface SettingsCloseGuard {
  requestClose: () => boolean;
}

const NAV_TOP: { id: SettingsTab; label: string }[] = [{ id: "general", label: "通用" }];

const NAV_AGENTS: { id: SettingsTab; label: string }[] = [
  { id: "providers", label: "供应商" },
  { id: "subthreads", label: "子线程默认" },
  { id: "mcp", label: "MCP" },
];

// 系统区：软件更新（在线更新 / 回滚，不走 Agents 组）。
const NAV_SYS: { id: SettingsTab; label: string }[] = [{ id: "update", label: "软件更新" }];

function formFromProvider(p: ProviderInfo): FormState {
  const ks = splitKeySource(p.keySource);
  return {
    id: p.id,
    kind: p.kind ?? "",
    baseUrl: p.baseUrl || "",
    apiKey: "",
    apiKeyEnv: ks.env,
    apiKeyFile: ks.file,
    profiles: (p.modelProfiles ?? []).map((pr) => ({
      id: pr.id,
      kind: pr.kind ?? "",
      contextTokens: pr.contextTokens ? String(pr.contextTokens) : "",
      maxOutputTokens: pr.maxOutputTokens ? String(pr.maxOutputTokens) : "",
      thinkingOptions: thinkingToText(pr.thinkingOptions),
      parallelToolCalls: boolPtrToTri(pr.parallelToolCalls),
      systemPromptUpdates: boolPtrToTri(pr.systemPromptUpdates),
    })),
  };
}

function ThemeSunIcon() {
  return (
    <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
    </svg>
  );
}

function ThemeMoonIcon() {
  return (
    <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
    </svg>
  );
}

function ThemeSystemIcon() {
  return (
    <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
      <rect x="2.5" y="4" width="19" height="13" rx="2" />
      <path d="M8 21h8M12 17v4" />
    </svg>
  );
}

const THEME_OPTIONS: { value: ThemeMode; label: string; Icon: () => ReactElement }[] = [
  { value: "light", label: "浅色", Icon: ThemeSunIcon },
  { value: "dark", label: "深色", Icon: ThemeMoonIcon },
  { value: "system", label: "跟随系统", Icon: ThemeSystemIcon },
];

// fallbackKind=供应商默认 kind：多端点/无端点模型回跟随默认，避免逐模型必填被拦；
// 供应商默认空时这类模型仍须手选 kind由提交校验指明。
function detailToDTO(d: ModelDetailDTO, fallbackKind = ""): ModelProfileDTO {
  const out: ModelProfileDTO = { id: d.model };
  const kind = kindFromEndpoints(d.nativeEndpoints, fallbackKind);
  if (kind) out.kind = kind;
  if (d.contextTokens) out.contextTokens = d.contextTokens;
  if (d.maxOutputTokens) out.maxOutputTokens = d.maxOutputTokens;
  if (d.reasoningLevels && d.reasoningLevels.length > 0) out.thinkingOptions = [...d.reasoningLevels];
  return out;
}

function stableStringify(value: unknown): string {
  if (value === null || typeof value !== "object") return JSON.stringify(value) ?? "";
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(",")}]`;
  const entries = Object.entries(value as Record<string, unknown>)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([k, v]) => `${JSON.stringify(k)}:${stableStringify(v)}`);
  return `{${entries.join(",")}}`;
}

function cloneDefaults(d: DefaultsInfo | null): DefaultsInfo | null {
  return d === null ? null : (JSON.parse(JSON.stringify(d)) as DefaultsInfo);
}

export default function Settings({
  online,
  providers,
  onProvidersChange,
  currentSelection,
  switchDisabledReason,
  onSwitchModel,
  onClose,
  closeGuardRef,
  initialTab,
}: {
  online: boolean;
  providers: ProviderInfo[];
  onProvidersChange: (ps: ProviderInfo[]) => void;
  /** 底栏当前派生选择（与右下角下拉同口径）：决定卡片模型的「使用中」高亮与同项禁点。 */
  currentSelection?: { provider: string; model: string };
  /** 子线程选中等不可切换原因：非空时模型标签全禁点并提示。 */
  switchDisabledReason?: string;
  /** 与底栏右下角相同的切换链（App 的 switchMainModel）：切快照+改当前 Thread 显式。
   *  返回 true=成功、string=失败时后端原文（弹窗内直显）、false=无原文失败。 */
  onSwitchModel?: (providerId: string, model: string) => Promise<boolean | string>;
  onClose: () => void;
  /** App 遮罩点击守卫注册点（可选）：挂载注册 requestClose、卸载清 null；
   *  与内部「关闭」钮/Esc 共用同一守卫函数（有脏拦截、无脏放行不自关）。 */
  closeGuardRef?: RefObject<SettingsCloseGuard | null>;
  /** 打开时的初始 tab（缺省 providers）。 */
  initialTab?: SettingsTab;
}) {
  const [activeTab, setActiveTab] = useState<SettingsTab>(initialTab ?? "providers");
  const [formOpen, setFormOpen] = useState(false);
  const [formError, setFormError] = useState("");
  const [listError, setListError] = useState("");
  const [saving, setSaving] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [form, setForm] = useState<FormState>(EMPTY_FORM);
  const [keyTab, setKeyTab] = useState<KeyTab>("secret");
  const [deleteArmed, setDeleteArmed] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [modelsMap, setModelsMap] = useState<Record<string, ProviderModelsResult>>({});
  const [modelsLoading, setModelsLoading] = useState<Record<string, boolean>>({});
  const [modelsError, setModelsError] = useState<Record<string, string>>({});
  const [pickSel, setPickSel] = useState<Record<string, string[]>>({});
  const [modelBusy, setModelBusy] = useState<Record<string, boolean>>({});
  // 切换中键：任一模型切换飞行时整组标签禁点防连点（finally 按键匹配清零防互相覆盖）。
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  // 编辑弹窗内的预览拉取（用表单未保存值直拉上游）。
  const [formPreview, setFormPreview] = useState<ProviderModelsResult | undefined>(undefined);
  const [formPreviewLoading, setFormPreviewLoading] = useState(false);
  const [formPreviewError, setFormPreviewError] = useState("");
  // 切模型失败行：弹窗盖住底栏，错误原文直显在 providers 区（不指向底栏）。
  const [switchError, setSwitchError] = useState("");
  // 表单脏基线：打开表单那刻的 form+keyTab 快照，当前值与之不一致即未保存修改。
  const formBaselineRef = useRef<{ form: FormState; keyTab: KeyTab } | null>(null);
  const formDirty =
    formOpen &&
    formBaselineRef.current !== null &&
    (stableStringify(form) !== stableStringify(formBaselineRef.current.form) ||
      keyTab !== formBaselineRef.current.keyTab);
  // 放弃确认汇合点：form=表单关闭/切tab（弹窗内行）、settings=子线程默认脏时切tab/关设置（主区行）。
  const [discardFor, setDiscardFor] = useState<"form" | "settings" | null>(null);
  const [pendingTab, setPendingTab] = useState<SettingsTab | null>(null);

  const [defaults, setDefaultsState] = useState<DefaultsInfo | null>(null);
  // 子线程默认脏基线：最近加载/保存成功的服务端值；DefaultsSection 据此 onDirtyChange 上报。
  const [defaultsBaseline, setDefaultsBaseline] = useState<DefaultsInfo | null>(null);
  const [defaultsDirty, setDefaultsDirty] = useState(false);
  const [defaultsError, setDefaultsError] = useState("");
  const [defaultsSaving, setDefaultsSaving] = useState(false);
  const [savedTick, setSavedTick] = useState(false);
  // 主题三态：打开弹窗读当前值，切换即 applyTheme 写 dataset + 落盘（与旧底栏同口径）。
  const [theme, setTheme] = useState<ThemeMode>(() => loadTheme());

  const handleThemeChange = (mode: ThemeMode) => {
    setTheme(mode);
    applyTheme(mode);
    try {
      localStorage.setItem(THEME_KEY, mode);
    } catch (e) {
      log.warn("theme.persist_failed", "主题持久化失败，不影响本次切换", e);
    }
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // 原生下拉展开/输入法组合中不劫持 Esc（window keydown 直达会误关弹窗）。
      const t = e.target as HTMLElement | null;
      if (e.isComposing || (t && (t.tagName === "SELECT" || t.tagName === "TEXTAREA"))) return;
      // 放弃确认行已在时 Esc 落「继续」侧取消确认，不直接丢弃修改。
      if (discardFor) {
        cancelDiscard();
      } else if (formOpen) {
        requestCloseForm();
      } else {
        requestCloseSettings();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [formOpen, onClose, discardFor, formDirty, defaultsDirty]);

  useEffect(() => {
    if (!savedTick) return;
    const t = window.setTimeout(() => setSavedTick(false), 1800);
    return () => window.clearTimeout(t);
  }, [savedTick]);

  const refreshProviders = useCallback(async () => {
    try {
      const ps = await listProviders();
      onProvidersChange(ps);
      setListError("");
    } catch (e) {
      log.warn("settings.providers_load_failed", "供应商列表加载失败", e);
      setListError(toErrorMessage(e));
    }
  }, [onProvidersChange]);

  const loadDefaults = useCallback(async () => {
    if (!online) {
      setDefaultsError("后端不可达");
      return;
    }
    try {
      const d = await getDefaults();
      setDefaultsState(d);
      setDefaultsBaseline(cloneDefaults(d));
      setDefaultsDirty(false);
      setDefaultsError("");
    } catch (e) {
      log.warn("settings.defaults_load_failed", "默认配置加载失败", e);
      setDefaultsError(toErrorMessage(e));
    }
  }, [online]);

  useEffect(() => {
    if (!online) {
      setListError("后端不可达");
      setDefaultsError("后端不可达");
      return;
    }
    void refreshProviders();
    void loadDefaults();
  }, [online, refreshProviders, loadDefaults]);

  const openCreate = () => {
    setEditingId(null);
    const nextForm: FormState = { ...EMPTY_FORM, profiles: [] };
    setForm(nextForm);
    setKeyTab("secret");
    formBaselineRef.current = {
      form: JSON.parse(JSON.stringify(nextForm)) as FormState,
      keyTab: "secret",
    };
    setDiscardFor(null);
    setPendingTab(null);
    setFormError("");
    setFormPreview(undefined);
    setFormPreviewError("");
    setFormOpen(true);
  };

  const openEdit = (p: ProviderInfo) => {
    setEditingId(p.id);
    const ks = splitKeySource(p.keySource);
    const nextForm: FormState = { ...formFromProvider(p), apiKeyEnv: ks.env, apiKeyFile: ks.file };
    setForm(nextForm);
    setKeyTab(ks.tab);
    formBaselineRef.current = {
      form: JSON.parse(JSON.stringify(nextForm)) as FormState,
      keyTab: ks.tab,
    };
    setDiscardFor(null);
    setPendingTab(null);
    setFormError("");
    setFormPreview(undefined);
    setFormPreviewError("");
    setFormOpen(true);
  };

  const closeForm = () => {
    setFormOpen(false);
    setEditingId(null);
    setForm({ ...EMPTY_FORM, profiles: [] });
    formBaselineRef.current = null;
    setDiscardFor(null);
    setPendingTab(null);
    setFormError("");
    setFormPreview(undefined);
    setFormPreviewError("");
  };

  const requestCloseForm = () => {
    if (formDirty) {
      setDiscardFor("form");
      return;
    }
    closeForm();
  };

  // 关设置守卫（内部「关闭」钮/Esc 与 App 遮罩经 closeGuardRef 共用同一函数）：
  // 有脏弹行内放弃确认并返回 false；无脏返回 true 且不自关——由调用方决定卸载
  // （内部路径调 onClose，遮罩路径走 App 的 onClose）。
  const guardedRequestCloseSettings = useCallback((): boolean => {
    if (formOpen && formDirty) {
      setDiscardFor("form");
      return false;
    }
    if (defaultsDirty) {
      setDiscardFor("settings");
      return false;
    }
    return true;
  }, [formOpen, formDirty, defaultsDirty]);

  const requestCloseSettings = () => {
    if (guardedRequestCloseSettings()) onClose();
  };

  // 向 App 暴露遮罩守卫：守卫闭包随脏状态刷新后重注册，卸载清回 null 防遮罩点到已卸载实例。
  useEffect(() => {
    if (!closeGuardRef) return;
    closeGuardRef.current = { requestClose: guardedRequestCloseSettings };
    return () => {
      closeGuardRef.current = null;
    };
  }, [closeGuardRef, guardedRequestCloseSettings]);

  const cancelDiscard = () => {
    setDiscardFor(null);
    setPendingTab(null);
  };

  const confirmDiscard = () => {
    const tab = pendingTab;
    const kind = discardFor;
    if (kind === "form") {
      closeForm();
    } else if (kind === "settings") {
      setDefaultsState(cloneDefaults(defaultsBaseline));
      setDefaultsDirty(false);
    }
    setDiscardFor(null);
    setPendingTab(null);
    if (tab) {
      setActiveTab(tab);
    } else if (kind === "settings") {
      onClose();
    }
  };

  const requestTabChange = (tab: SettingsTab) => {
    if (tab === activeTab) return;
    if (formOpen && formDirty) {
      setPendingTab(tab);
      setDiscardFor("form");
      return;
    }
    if (activeTab === "subthreads" && defaultsDirty) {
      setPendingTab(tab);
      setDiscardFor("settings");
      return;
    }
    setActiveTab(tab);
  };

  // 弹窗内拉取：用表单当前连接值直拉上游（新建不用先保存；编辑中改了地址/key 也先拉到再决定存不存）。
  const handlePreviewFetch = async () => {
    if (form.baseUrl.trim() === "") {
      setFormPreviewError("先填接口地址");
      return;
    }
    setFormPreviewLoading(true);
    setFormPreviewError("");
    try {
      const keyPayload =
        keyTab === "secret"
          ? form.apiKey !== ""
            ? { apiKey: form.apiKey }
            : {}
          : keyTab === "env"
            ? form.apiKeyEnv.trim() !== ""
              ? { apiKeyEnv: form.apiKeyEnv.trim() }
              : {}
            : form.apiKeyFile.trim() !== ""
              ? { apiKeyFile: form.apiKeyFile.trim() }
              : {};
      const r = await previewProviderModels({
        id: form.id.trim(),
        kind: form.kind,
        baseUrl: form.baseUrl.trim(),
        ...keyPayload,
      });
      setFormPreview(r);
      if (r.source === "configured" && r.models.length === 0) {
        setFormPreviewError(r.error || "拉取失败，请检查地址与密钥");
      }
    } catch (e) {
      log.warn("settings.preview_models_failed", "预览拉取模型失败", e);
      setFormPreviewError(toErrorMessage(e));
    } finally {
      setFormPreviewLoading(false);
    }
  };

  // 卡片点模型与底栏右下角下拉同口径：走 App 的 switchMainModel
  // （POST /current 切快照 + PUT /threads/{id}/provider 改当前 Thread 显式）。
  // 无注入回调时回落旧的仅切快照路径（独立使用 Settings 时）。
  const handleSwitchModel = async (p: ProviderInfo, model: string) => {
    if (currentSelection && currentSelection.provider === p.id && currentSelection.model === model) return;
    if (switchDisabledReason) {
      setSwitchError(switchDisabledReason);
      return;
    }
    if (!online) {
      setSwitchError("后端不可达");
      return;
    }
    const key = `${p.id}\u001f${model}`;
    if (onSwitchModel) {
      setSwitchingKey((prev) => prev ?? key);
      try {
        const result = await onSwitchModel(p.id, model);
        if (result === true) {
          setSwitchError("");
          setListError("");
        } else if (typeof result === "string" && result !== "") {
          // 回调透传的后端原文在弹窗内直显（不再指向被遮住的主界面底栏）。
          setSwitchError(result);
        } else {
          setSwitchError(`切换模型失败：${p.id} / ${model}`);
        }
      } catch (e) {
        log.warn("settings.switch_model_failed", "切换模型失败 id=" + p.id + " model=" + model, e);
        setSwitchError(toErrorMessage(e));
      } finally {
        setSwitchingKey((prev) => (prev === key ? null : prev));
      }
      return;
    }
    try {
      await switchProvider(p.id, model);
      await refreshProviders();
      setSwitchError("");
    } catch (e) {
      log.warn("settings.switch_model_failed", "切换模型失败 id=" + p.id + " model=" + model, e);
      setSwitchError(toErrorMessage(e));
    }
  };

  const handleSubmit = async () => {
    if (!online) {
      setFormError("后端不可达");
      return;
    }
    if (editingId === null && form.id.trim() === "") {
      setFormError("id 为空");
      return;
    }
    if (form.profiles.length === 0) {
      setFormError("至少 1 个模型档案（点「添加模型」新增）");
      return;
    }
    // 逐卡校验：ID 非空去重；数字非法报错不提交。
    const seen = new Set<string>();
    const dtos: ModelProfileDTO[] = [];
    for (let i = 0; i < form.profiles.length; i++) {
      const pf = form.profiles[i];
      const pid = pf.id.trim();
      if (pid === "") {
        setFormError(`档案 ${i + 1} ID 为空`);
        return;
      }
      if (seen.has(pid)) {
        setFormError(`档案 ID 重复：${pid}`);
        return;
      }
      seen.add(pid);
      const dto: ModelProfileDTO = { id: pid };
      if (pf.kind) dto.kind = pf.kind;
      if (!form.kind && !pf.kind) {
        setFormError(`模型 ${pid} 未选端点格式：供应商默认端点格式为空时每个模型必须选（或给供应商选默认）`);
        return;
      }
      if (pf.contextTokens.trim() !== "") {
        const n = Number(pf.contextTokens.trim());
        if (!Number.isInteger(n) || n < 0) {
          setFormError(`模型 ${pid} 的上下文上限非法：${pf.contextTokens}`);
          return;
        }
        if (n > 0) dto.contextTokens = n;
      }
      if (pf.maxOutputTokens.trim() !== "") {
        const n = Number(pf.maxOutputTokens.trim());
        if (!Number.isInteger(n) || n < 0) {
          setFormError(`模型 ${pid} 的单次输出上限非法：${pf.maxOutputTokens}`);
          return;
        }
        if (n > 0) dto.maxOutputTokens = n;
      }
      const opts = parseThinkingText(pf.thinkingOptions);
      if (opts.length > 0) dto.thinkingOptions = opts;
      const ptc = triToBoolPtr(pf.parallelToolCalls);
      if (ptc !== undefined) dto.parallelToolCalls = ptc;
      const spu = triToBoolPtr(pf.systemPromptUpdates);
      if (spu !== undefined) dto.systemPromptUpdates = spu;
      dtos.push(dto);
    }
    setSaving(true);
    setFormError("");
    try {
      const keyPayload =
        keyTab === "secret"
          ? form.apiKey !== ""
            ? { apiKey: form.apiKey }
            : {}
          : keyTab === "env"
            ? form.apiKeyEnv.trim() !== ""
              ? { apiKeyEnv: form.apiKeyEnv.trim() }
              : {}
            : form.apiKeyFile.trim() !== ""
              ? { apiKeyFile: form.apiKeyFile.trim() }
              : {};
      if (editingId === null) {
        await createProvider({
          id: form.id.trim(),
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          modelProfiles: dtos,
          ...keyPayload,
        });
      } else {
        await updateProvider(editingId, {
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          modelProfiles: dtos,
          ...keyPayload,
        });
      }
      await refreshProviders();
      closeForm();
    } catch (e) {
      log.warn("settings.provider_save_failed", "供应商保存失败 id=" + (editingId ?? form.id.trim()), e);
      setFormError(toErrorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (p: ProviderInfo) => {
    if (deleteArmed !== p.id) {
      setDeleteArmed(p.id);
      return;
    }
    setDeletingId(p.id);
    try {
      await deleteProvider(p.id);
      setDeleteArmed(null);
      await refreshProviders();
      if (editingId === p.id) closeForm();
    } catch (e) {
      log.warn("settings.provider_delete_failed", "供应商删除失败 id=" + p.id, e);
      setListError(toErrorMessage(e));
      setDeleteArmed(null);
    } finally {
      setDeletingId(null);
    }
  };

  const handleFetchModels = async (p: ProviderInfo) => {
    setModelsLoading((m) => ({ ...m, [p.id]: true }));
    setModelsError((m) => ({ ...m, [p.id]: "" }));
    try {
      const r = await fetchProviderModels(p.id);
      // 整包（含 details）按 providerId 索引存；默认勾选只含未配置模型（卡片只列未配置的）。
      setModelsMap((m) => ({ ...m, [p.id]: r }));
      setPickSel((prev) => {
        if (prev[p.id] !== undefined) return prev;
        const configured = new Set((p.modelProfiles ?? []).map((pr) => pr.id));
        return { ...prev, [p.id]: r.models.filter((m) => !configured.has(m)) };
      });
    } catch (e) {
      log.warn("settings.models_fetch_failed", "拉取模型列表失败 id=" + p.id, e);
      setModelsError((m) => ({ ...m, [p.id]: toErrorMessage(e) }));
    } finally {
      setModelsLoading((m) => ({ ...m, [p.id]: false }));
    }
  };

  const togglePick = (id: string, m: string) => {
    setPickSel((prev) => {
      const cur = prev[id] ?? [];
      return { ...prev, [id]: cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m] };
    });
  };

  // 快捷：将勾选模型的发现详情写入档案（已存在行不覆盖；缺发现行则只建最小 ID 行）。
  const handleWriteModels = async (p: ProviderInfo) => {
    const sel = pickSel[p.id] ?? [];
    if (sel.length === 0) {
      setModelsError((m0) => ({ ...m0, [p.id]: "先勾选要写入档案的模型" }));
      return;
    }
    setModelBusy((b) => ({ ...b, [p.id]: true }));
    try {
      const details = modelsMap[p.id]?.details ?? [];
      const profiles: ModelProfileDTO[] = [...(p.modelProfiles ?? [])];
      const needKind: string[] = [];
      for (const m of sel) {
        if (profiles.some((x) => x.id === m)) continue;
        const d = details.find((x) => x.model === m);
        profiles.push(d ? detailToDTO(d, p.kind ?? "") : { id: m });
        if (d && (d.nativeEndpoints ?? []).length !== 0) {
          const kinds = new Set(
            (d.nativeEndpoints ?? []).map((ep) =>
              ep.endsWith("/chat/completions") ? "chat" : ep.endsWith("/responses") ? "responses" : ep.endsWith("/messages") ? "anthropic" : "",
            ),
          );
          kinds.delete("");
          if (kinds.size !== 1 && !(p.kind ?? "")) needKind.push(m);
        } else if (d && !(p.kind ?? "")) needKind.push(m);
      }
      if (needKind.length > 0) {
        setModelsError((m0) => ({ ...m0, [p.id]: `这些模型端点不明须先设供应商默认或编辑手选端点：${needKind.slice(0, 5).join("、")}${needKind.length > 5 ? "…" : ""}` }));
        return;
      }
      // kind 不传=保持原供应商默认（显式空串会清除默认，勿在此写 ""）。
      await updateProvider(p.id, {
        baseUrl: "",
        modelProfiles: profiles,
      });
      await refreshProviders();
      setModelsError((m0) => ({ ...m0, [p.id]: "" }));
    } catch (e) {
      log.warn("settings.models_write_failed", "写入模型档案失败 id=" + p.id, e);
      setModelsError((m0) => ({ ...m0, [p.id]: toErrorMessage(e) }));
    } finally {
      setModelBusy((b) => ({ ...b, [p.id]: false }));
    }
  };

  const handleSaveDefaults = async () => {
    if (!defaults) return;
    if (!online) {
      setDefaultsError("后端不可达");
      return;
    }
    setDefaultsSaving(true);
    setDefaultsError("");
    try {
      const saved = await setDefaults(defaults);
      setDefaultsState(saved);
      setDefaultsBaseline(cloneDefaults(saved));
      setDefaultsDirty(false);
      setSavedTick(true);
    } catch (e) {
      log.warn("settings.defaults_save_failed", "默认配置保存失败", e);
      setDefaultsError(toErrorMessage(e));
    } finally {
      setDefaultsSaving(false);
    }
  };

  const setKindDefault = (kind: ThreadKind, patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return { ...base, kinds: { ...base.kinds, [kind]: { ...prev, ...patch } } };
    });

  const editingSecretNote = (() => {
    const editingProvider = editingId !== null ? providers.find((p) => p.id === editingId) : undefined;
    return splitKeySource(editingProvider?.keySource).secretNote;
  })();
  const isEditing = editingId !== null;

  const topNav = NAV_TOP;
  const agentNav = NAV_AGENTS;
  const sysNav = NAV_SYS;

  return (
    <div className="set-wrap">
      <div className="set-delta-layout">
        <aside className="set-delta-side" aria-label="设置导航">
          <nav className="set-delta-nav">
            {topNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
            {agentNav.length > 0 && <div className="set-delta-group">智能体</div>}
            {agentNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
            {sysNav.length > 0 && <div className="set-delta-group">系统</div>}
            {sysNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
          </nav>
          <div className="set-delta-foot">
            <button className="btn-ghost set-delta-footbtn" onClick={requestCloseSettings}>关闭</button>
          </div>
        </aside>
        <div className="set-delta-main">
          {!online && <div className="set-error">后端不可达</div>}
          {discardFor === "settings" && (
            <div className="set-row set-dirty-confirm" role="alertdialog" aria-label="放弃修改确认">
              <span>放弃修改？</span>
              <button type="button" className="btn-danger" onClick={confirmDiscard}>
                放弃
              </button>
              <button type="button" className="btn-ghost" autoFocus onClick={cancelDiscard}>
                继续
              </button>
            </div>
          )}
          {activeTab === "providers" && (
            <section className="set-section" aria-label="供应商列表">
              <div className="set-section-head">
                <h3 className="set-h">供应商</h3>
                {!formOpen && (
                  <button className="btn-primary" onClick={openCreate}>
                    新建供应商
                  </button>
                )}
              </div>
              {listError !== "" && <div className="set-error">{listError}</div>}
              {switchError !== "" && (
                <div className="set-error" role="alert">
                  {switchError}
                </div>
              )}
              {providers.length === 0 ? (
                <div className="set-empty">
                  还没有供应商，新建一个开始
                  {!formOpen && (
                    <button className="btn-primary" onClick={openCreate}>
                      新建供应商
                    </button>
                  )}
                </div>
              ) : (
                <div className="set-list">
                  {providers.map((p) => (
                    <ProviderCard
                      key={p.id}
                      p={p}
                      fetched={modelsMap[p.id]}
                      loading={!!modelsLoading[p.id]}
                      merr={modelsError[p.id] || ""}
                      busy={!!modelBusy[p.id]}
                      sel={pickSel[p.id] ?? []}
                      armed={deleteArmed === p.id}
                      deletingId={deletingId}
                      onEdit={openEdit}
                      onFetchModels={(pp) => void handleFetchModels(pp)}
                      onDelete={(pp) => void handleDelete(pp)}
                      onArmCancel={() => setDeleteArmed(null)}
                      onTogglePick={togglePick}
                      onWriteModels={(pp) => void handleWriteModels(pp)}
                      onSwitchModel={(pp, m) => void handleSwitchModel(pp, m)}
                      currentSelection={currentSelection}
                      switchDisabledReason={switchDisabledReason}
                      switchingKey={switchingKey}
                    />
                  ))}
                </div>
              )}
              {formOpen && (
                <ProviderForm
                  form={form}
                  setForm={setForm}
                  keyTab={keyTab}
                  setKeyTab={setKeyTab}
                  isEditing={isEditing}
                  editingId={editingId}
                  saving={saving}
                  formError={formError}
                  fetchedDetails={editingId !== null ? modelsMap[editingId]?.details : undefined}
                  preview={formPreview}
                  previewLoading={formPreviewLoading}
                  previewError={formPreviewError}
                  onFetchPreview={() => void handlePreviewFetch()}
                  editingSecretNote={editingSecretNote}
                  onSubmit={() => void handleSubmit()}
                  onClose={requestCloseForm}
                  closeConfirm={discardFor === "form"}
                  onConfirmClose={confirmDiscard}
                  onCancelCloseConfirm={cancelDiscard}
                />
              )}
            </section>
          )}
          {activeTab === "subthreads" && (
            <DefaultsSection
              defaults={defaults}
              defaultsError={defaultsError}
              defaultsSaving={defaultsSaving}
              savedTick={savedTick}
              providers={providers}
              onSetKindDefault={setKindDefault}
              onSave={() => void handleSaveDefaults()}
              savedDefaults={defaultsBaseline}
              onDirtyChange={setDefaultsDirty}
            />
          )}
          {activeTab === "update" && <UpdateSection online={online} />}
          {activeTab === "mcp" && <McpSection online={online} />}
          {activeTab === "general" && (
            <section className="set-section" aria-label="通用">
              <div className="set-theme-block">
                <h3 className="set-h">主题</h3>
                <div className="set-theme-cards" role="radiogroup" aria-label="主题">
                  {THEME_OPTIONS.map(({ value, label, Icon }) => (
                    <button
                      key={value}
                      type="button"
                      role="radio"
                      aria-checked={theme === value}
                      className={`set-theme-card${theme === value ? " is-active" : ""}`}
                      onClick={() => handleThemeChange(value)}
                      title={`${label}（${value === "system" ? "跟随系统外观" : value === "light" ? "锁浅色" : "锁深色"}）`}
                    >
                      <Icon />
                      <span>{label}</span>
                    </button>
                  ))}
                </div>
                <p className="set-note">跟随系统时随系统外观切换，无需 JS 监听。</p>
              </div>
            </section>
          )}
        </div>
      </div>
    </div>
  );
}
