// 设置页：左导航 + 右内容，只有已实现的页面才出现在这里。
// 通用（主题三态，入口自底栏搬来）/ 供应商（增删改/拉模型）/ 子线程默认（只配 SubThread 工种默认，主模型走底栏）/ MCP（只读）/ 软件更新。

import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import {
  createProvider,
  deleteProvider,
  fetchProviderModels,
  getDefaults,
  listProviders,
  previewProviderModels,
  setDefaults,
  toErrorMessage,
  updateProvider,
} from "../api/client";
import { log } from "../log";
import type {
  DefaultsInfo,
  ModelProfileDTO,
  ProviderInfo,
  ProviderModelsResult,
  ThreadKind,
} from "../types";
import { applyTheme, loadTheme, saveTheme, type ThemeMode } from "../utils/theme";
import { stableStringify } from "../utils/stableStringify";
import { Icon, type IconName } from "./icons";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import DefaultsSection from "./settings/DefaultsSection";
import UpdateSection from "./settings/UpdateSection";
import McpSection from "./settings/McpSection";
import {
  EMPTY_FORM,
  boolPtrToTri,
  detailVision,
  parseThinkingText,
  planUpstreamSync,
  refreshExistingVision,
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
      vision: pr.vision === true,
    })),
  };
}

const THEME_OPTIONS: { value: ThemeMode; label: string; icon: IconName }[] = [
  { value: "light", label: "浅色", icon: "sun" },
  { value: "dark", label: "深色", icon: "moon" },
  { value: "system", label: "跟随系统", icon: "monitor" },
];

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
  onSwitchModel: (providerId: string, model: string) => Promise<boolean | string>;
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

  // 写盘走 utils/theme.saveTheme（appStorage 底座统一记日志），组件不直连 localStorage。
  const handleThemeChange = (mode: ThemeMode) => {
    setTheme(mode);
    applyTheme(mode);
    saveTheme(mode);
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // 原生下拉展开/输入法组合中不劫持 Esc（window keydown 直达会误关弹窗）。
      const t = e.target as HTMLElement | null;
      if (e.isComposing || e.keyCode === 229 || (t && (t.tagName === "SELECT" || t.tagName === "TEXTAREA"))) return;
      // Dialog 捕获阶段已先处理本拍 Esc（defaultPrevented 为其标记）：它调的
      // onRequestClose 已走守卫/表单脏确认——确认行本拍刚上膛则到此为止不重复关；
      // 确认行在按 Esc 之前已在时，Esc 语义是落「继续」侧取消确认，故在此补取消。
      if (e.defaultPrevented) {
        if (discardFor) cancelDiscard();
        return;
      }
      // 无 Dialog 处理时（兜底）：放弃确认行已在时 Esc 落「继续」侧取消确认，不直接丢弃修改。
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

  // 卡片点模型与底栏右下角同口径：只走 App 的 switchMainModel
  // （PUT /threads/{id}/provider 改 Thread 显式 + POST /current 同步运行时快照）。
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
    // 逐卡校验：ID 非空去重；数字非法报错不提交。vision 由发现详情自动判定，
    // 表单不提供手写入口；无发现详情时保留配置往返带来的现值。
    const seen = new Set<string>();
    const dtos: ModelProfileDTO[] = [];
    const discovered = formPreview?.source === "upstream"
      ? formPreview.details ?? []
      : editingId !== null && modelsMap[editingId]?.source === "upstream"
        ? modelsMap[editingId]?.details ?? []
        : [];
    const detailOf = new Map(discovered.map((d) => [d.model, d]));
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
      const d = detailOf.get(pid);
      if (d ? detailVision(d) : pf.vision) dto.vision = true;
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
      // 拉取成功后立即刷新已有档案的 vision：只更新已配置模型的视觉能力，
      // 不把未选上游模型静默写入，也不改其他手调档案字段。
      if (r.source === "upstream" && (p.modelProfiles ?? []).length > 0) {
        const refreshedProfiles = refreshExistingVision(p.modelProfiles ?? [], r.details ?? []);
        const visionChanged = refreshedProfiles.some(
          (next, i) => next.vision !== (p.modelProfiles ?? [])[i]?.vision,
        );
        if (visionChanged) {
          try {
            await updateProvider(p.id, { baseUrl: "", modelProfiles: refreshedProfiles });
            await refreshProviders();
          } catch (e) {
            log.warn("settings.models_vision_write_failed", "自动记录模型视觉能力失败 id=" + p.id, e);
            setModelsError((m) => ({ ...m, [p.id]: `模型列表已拉取，但视觉能力自动记录失败：${toErrorMessage(e)}` }));
          }
        }
      }
      // 整包（含 details）按 providerId 索引存；默认勾选=上游全量（覆盖语义：
      // 勾选即保留，上游已无的本地档案不在列表里→写入时被删）。每次拉取重算勾选。
      setModelsMap((m) => ({ ...m, [p.id]: r }));
      setPickSel((prev) => ({ ...prev, [p.id]: r.source === "upstream" ? [...r.models] : [] }));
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

  // 用上游覆盖本地档案：上游为权威，勾选外的（含上游已删的）一律删掉；
  // 留下的行原样保留（手调上限/档位不被发现值覆盖），新增行按发现详情建。
  const handleSyncModels = async (p: ProviderInfo) => {
    const fetched = modelsMap[p.id];
    if (!fetched || fetched.source !== "upstream") {
      setModelsError((m0) => ({ ...m0, [p.id]: "上游没拉到模型列表，不能覆盖本地档案" }));
      return;
    }
    if (fetched.models.length === 0) {
      setModelsError((m0) => ({ ...m0, [p.id]: "上游返回空模型列表，不能覆盖本地档案（否则档案会被清空）" }));
      return;
    }
    const plan = planUpstreamSync(
      p.modelProfiles ?? [],
      fetched.models,
      pickSel[p.id] ?? [],
      fetched.details ?? [],
      p.kind ?? "",
    );
    if (plan.profiles.length === 0) {
      setModelsError((m0) => ({ ...m0, [p.id]: "至少勾选 1 个模型（供应商至少要留 1 个档案）" }));
      return;
    }
    if (plan.needKind.length > 0) {
      setModelsError((m0) => ({
        ...m0,
        [p.id]: `这些模型端点不明须先设供应商默认或编辑手选端点：${plan.needKind.slice(0, 5).join("、")}${plan.needKind.length > 5 ? "…" : ""}`,
      }));
      return;
    }
    setModelBusy((b) => ({ ...b, [p.id]: true }));
    try {
      // kind 不传=保持原供应商默认（显式空串会清除默认，勿在此写 ""）。
      await updateProvider(p.id, {
        baseUrl: "",
        modelProfiles: plan.profiles,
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

  // 通用页的 LLM 判定续跑开关：单开关即点即存（走同一 PUT defaults 落盘，无需保存钮）；
  // 失败回滚勾选态并显错误，避免界面与盘上不一致。
  const handleLLMJudgeToggle = async (next: boolean) => {
    if (!defaults) return;
    if (!online) {
      setDefaultsError("后端不可达");
      return;
    }
    const prev = defaults;
    setDefaultsSaving(true);
    setDefaultsError("");
    setDefaultsState({ ...defaults, llmJudgeContinue: next });
    try {
      const saved = await setDefaults({ ...defaults, llmJudgeContinue: next });
      setDefaultsState(saved);
      setDefaultsBaseline(cloneDefaults(saved));
      setDefaultsDirty(false);
    } catch (e) {
      log.warn("settings.llm_judge_toggle_failed", "切换 LLM 判定续跑失败", e);
      setDefaultsState(prev);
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
            <button className="btn is-ghost set-delta-footbtn" onClick={requestCloseSettings}>关闭</button>
          </div>
        </aside>
        <div className="set-delta-main">
          {!online && <div className="set-error">后端不可达</div>}
          {discardFor === "settings" && (
            <div className="set-row set-dirty-confirm" role="alertdialog" aria-label="放弃修改确认">
              <span>放弃修改？</span>
              <button type="button" className="btn is-danger" onClick={confirmDiscard}>
                放弃
              </button>
              <button type="button" className="btn is-ghost" autoFocus onClick={cancelDiscard}>
                继续
              </button>
            </div>
          )}
          {activeTab === "providers" && (
            <section className="set-section" aria-label="供应商列表">
              <div className="set-section-head">
                <h3 className="set-h">供应商</h3>
                {!formOpen && (
                  <button className="btn is-primary" onClick={openCreate}>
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
                    <button className="btn is-primary" onClick={openCreate}>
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
                      onSyncModels={(pp) => void handleSyncModels(pp)}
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
                  {THEME_OPTIONS.map(({ value, label, icon }) => (
                    <button
                      key={value}
                      type="button"
                      role="radio"
                      aria-checked={theme === value}
                      className={`set-theme-card${theme === value ? " is-active" : ""}`}
                      onClick={() => handleThemeChange(value)}
                      title={`${label}（${value === "system" ? "跟随系统外观" : value === "light" ? "锁浅色" : "锁深色"}）`}
                    >
                      <Icon name={icon} size={20} strokeWidth={1.8} />
                      <span>{label}</span>
                    </button>
                  ))}
                </div>
                <p className="set-note">跟随系统时随系统外观切换，无需 JS 监听。</p>
              </div>
              <div className="set-general-block">
                <h3 className="set-h">续跑</h3>
                <label className={`set-toggle-row${!online || !defaults || defaultsSaving ? " is-disabled" : ""}`}>
                  <input
                    type="checkbox"
                    checked={!!defaults?.llmJudgeContinue}
                    disabled={!online || !defaults || defaultsSaving}
                    onChange={(e) => void handleLLMJudgeToggle(e.target.checked)}
                    aria-label="LLM 判定未完工续跑"
                  />
                  <span className="set-toggle-text">
                    <span className="set-toggle-title">LLM 判定未完工续跑（实验性）</span>
                    <span className="set-note">
                      默认关闭。关闭时只按确定性信号续跑（冒号结尾、输出截断、空正文、未知工具提示）；打开后模型零工具调用收尾时还会额外用本 turn
                      同款模型判断是否烂尾并自动续跑，每轮多一次模型调用，仅在需要时手动打开。
                    </span>
                  </span>
                </label>
                {defaultsError !== "" && <div className="set-error">{defaultsError}</div>}
              </div>
            </section>
          )}
        </div>
      </div>
    </div>
  );
}
