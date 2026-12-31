// 设置页供应商区：供应商 CRUD、表单、模型发现/预览与上游档案同步。
// 从 Settings.tsx 机械搬出， useState/effect 与请求链保持原行为；
// 放弃确认与切 tab 的协调留在 Settings 组合层，通过 onClearDiscard 通知。
import { useCallback, useEffect, useRef, useState } from "react";
import {
  createProvider,
  deleteProvider,
  fetchProviderModels,
  listProviders,
  previewProviderModels,
  toErrorMessage,
  updateProvider,
} from "../api/client";
import {
  EMPTY_FORM,
  boolPtrToTri,
  mergePickSelection,
  parseThinkingText,
  planUpstreamSync,
  previewOutcome,
  parseTokenCount,
  splitKeySource,
  thinkingToText,
  validateProviderForm,
  triToBoolPtr,
  type FormState,
  type KeyTab,
} from "../components/settings/providerUtils";
import { getLocale, t } from "../i18n";
import { log } from "../log";
import type { ModelProfileDTO, ProviderInfo, ProviderModelsResult } from "../types";
import { stableStringify } from "../utils/stableStringify";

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
      vision: boolPtrToTri(pr.vision),
    })),
  };
}

// 预览与保存共用：只展开当前 keyTab 对应的非空凭证，其余两种键不带进请求体。
function keyPayloadOf(form: FormState, keyTab: KeyTab): { apiKey?: string; apiKeyEnv?: string; apiKeyFile?: string } {
  if (keyTab === "secret") return form.apiKey.trim() !== "" ? { apiKey: form.apiKey.trim() } : {};
  if (keyTab === "env") return form.apiKeyEnv.trim() !== "" ? { apiKeyEnv: form.apiKeyEnv.trim() } : {};
  return form.apiKeyFile.trim() !== "" ? { apiKeyFile: form.apiKeyFile.trim() } : {};
}

export function useProvidersSettings({
  online,
  existingProviderIds = [],
  onProvidersChange,
  currentSelection,
  switchDisabledReason,
  onSwitchModel,
  onClearDiscard,
  onRequestDiscardForm,
}: {
  online: boolean;
  /** 已有供应商 id（新建重名即时校验用）。 */
  existingProviderIds?: string[];
  onProvidersChange: (ps: ProviderInfo[]) => void;
  currentSelection?: { provider: string; model: string };
  switchDisabledReason?: string;
  onSwitchModel: (providerId: string, model: string) => Promise<boolean | string>;
  onClearDiscard: () => void;
  onRequestDiscardForm: () => void;
}) {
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
  const [modelsStale, setModelsStale] = useState<Record<string, boolean>>({});
  const [pickSel, setPickSel] = useState<Record<string, string[]>>({});
  const [removedSel, setRemovedSel] = useState<Record<string, string[]>>({});
  const [modelBusy, setModelBusy] = useState<Record<string, boolean>>({});
  // 每次拉取递增序号，只接受最新一次响应；连接快照用于失效旧结果。
  const fetchSeqRef = useRef<Record<string, number>>({});
  const fetchSnapRef = useRef<Record<string, string>>({});
  const previewSeqRef = useRef(0);
  // 切换中键：任一模型切换飞行时整组标签禁点防连点（finally 按键匹配清零防互相覆盖）。
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  // 编辑弹窗内的预览拉取（用表单未保存值直拉上游）。
  const [formPreview, setFormPreview] = useState<ProviderModelsResult | undefined>(undefined);
  const [formPreviewLoading, setFormPreviewLoading] = useState(false);
  const [formPreviewError, setFormPreviewError] = useState("");
  // 切模型失败行：弹窗盖住底栏，错误原文直显在 providers 区（不指向底栏）。
  const [switchError, setSwitchError] = useState("");
  // 保存/删除/同步成功的一行反馈（表单关闭后列表区显示，几秒后自清）。
  const [savedNotice, setSavedNotice] = useState("");
  useEffect(() => {
    if (savedNotice === "") return;
    const timer = window.setTimeout(() => setSavedNotice(""), 4000);
    return () => window.clearTimeout(timer);
  }, [savedNotice]);
  // 表单脏基线：打开表单那刻的 form+keyTab 快照，当前值与之不一致即未保存修改。
  const formBaselineRef = useRef<{ form: FormState; keyTab: KeyTab } | null>(null);
  const formDirty =
    formOpen &&
    formBaselineRef.current !== null &&
    (stableStringify(form) !== stableStringify(formBaselineRef.current.form) ||
      keyTab !== formBaselineRef.current.keyTab);

  const clearFetchResult = useCallback((id: string) => {
    fetchSeqRef.current[id] = (fetchSeqRef.current[id] ?? 0) + 1;
    delete fetchSnapRef.current[id];
    const drop = <T,>(m: Record<string, T>) => {
      if (!(id in m)) return m;
      const next = { ...m };
      delete next[id];
      return next;
    };
    setModelsMap(drop);
    setPickSel(drop);
    setModelsError(drop);
    setModelsStale(drop);
    setRemovedSel(drop);
    setModelsLoading(drop);
    setModelBusy(drop);
  }, []);

  const refreshProviders = useCallback(async () => {
    try {
      const ps = await listProviders();
      onProvidersChange(ps);
      // 连接变更或供应商已删：旧拉取结果不能用来写入。
      for (const id of Object.keys(fetchSnapRef.current)) {
        const p = ps.find((x) => x.id === id);
        if (!p || `${p.baseUrl ?? ""}|${p.kind ?? ""}` !== fetchSnapRef.current[id]) clearFetchResult(id);
      }
      setListError("");
    } catch (e) {
      log.warn("settings.providers_load_failed", "供应商列表加载失败", e);
      setListError(toErrorMessage(e));
    }
  }, [onProvidersChange, clearFetchResult]);

  useEffect(() => {
    if (!online) {
      setListError(t("后端不可达"));
      return;
    }
    void refreshProviders();
  }, [online, refreshProviders]);

  const openCreate = () => {
    setEditingId(null);
    const nextForm: FormState = { ...EMPTY_FORM, profiles: [] };
    setForm(nextForm);
    setKeyTab("secret");
    formBaselineRef.current = {
      form: JSON.parse(JSON.stringify(nextForm)) as FormState,
      keyTab: "secret",
    };
    onClearDiscard();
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
    onClearDiscard();
    setFormError("");
    setFormPreview(undefined);
    setFormPreviewError("");
    setFormOpen(true);
  };

  // 复制供应商：档案/连接全带，密文 key 不回显故不带（env/file 来源可带），名称自动避重。
  const openDuplicate = (p: ProviderInfo) => {
    const base = formFromProvider(p);
    let nid = `${p.id}-copy`;
    for (let n = 2; existingProviderIds.includes(nid); n++) nid = `${p.id}-copy-${n}`;
    const ks = splitKeySource(p.keySource);
    const nextForm: FormState = { ...base, id: nid };
    setEditingId(null);
    setForm(nextForm);
    setKeyTab(ks.tab);
    formBaselineRef.current = { form: JSON.parse(JSON.stringify(nextForm)) as FormState, keyTab: ks.tab };
    onClearDiscard();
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
    onClearDiscard();
    setFormError("");
    setFormPreview(undefined);
    setFormPreviewError("");
  };

  const requestCloseForm = () => {
    if (formDirty) {
      onRequestDiscardForm();
      return;
    }
    closeForm();
  };

  // 供 Settings 组合层在确认放弃表单修改时调用。
  const discardForm = () => closeForm();

  const handlePreviewFetch = async () => {
    if (form.baseUrl.trim() === "") {
      setFormPreview(undefined);
      setFormPreviewError(t("先填接口地址"));
      return;
    }
    const seq = ++previewSeqRef.current;
    setFormPreviewLoading(true);
    setFormPreviewError("");
    try {
      const keyPayload = keyPayloadOf(form, keyTab);
      const r = await previewProviderModels({
        id: form.id.trim(),
        kind: form.kind,
        baseUrl: form.baseUrl.trim(),
        ...keyPayload,
      });
      if (seq !== previewSeqRef.current) return;
      if (r.source === "upstream") {
        setFormPreview(r);
        setFormPreviewError("");
      } else {
        setFormPreview(undefined);
        setFormPreviewError(previewOutcome(r).error);
      }
    } catch (e) {
      if (seq !== previewSeqRef.current) return;
      log.warn("settings.preview_models_failed", "预览拉取模型失败", e);
      setFormPreview(undefined);
      setFormPreviewError(toErrorMessage(e));
    } finally {
      if (seq === previewSeqRef.current) setFormPreviewLoading(false);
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
      setSwitchError(t("后端不可达"));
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
        setSwitchError(t("切换模型失败：{id} / {model}", { id: p.id, model }));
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
      setFormError(t("后端不可达"));
      return;
    }
    const { errors } = validateProviderForm(form, keyTab, {
      isEditing: editingId !== null,
      existingIds: existingProviderIds,
    });
    if (errors.length > 0) {
      setFormError(errors[0].message);
      return;
    }
    // 逐卡校验：ID 非空去重；数字非法报错不提交；vision 为表单手调三态。
    const seen = new Set<string>();
    const dtos: ModelProfileDTO[] = [];
    for (let i = 0; i < form.profiles.length; i++) {
      const pf = form.profiles[i];
      const pid = pf.id.trim();
      if (pid === "") {
        setFormError(t("档案 {n} ID 为空", { n: i + 1 }));
        return;
      }
      if (seen.has(pid)) {
        setFormError(t("档案 ID 重复：{id}", { id: pid }));
        return;
      }
      seen.add(pid);
      const dto: ModelProfileDTO = { id: pid };
      if (pf.kind) dto.kind = pf.kind;
      if (!form.kind && !pf.kind) {
        setFormError(t("模型 {model} 未选端点格式：供应商默认端点格式为空时每个模型必须选（或给供应商选默认）", { model: pid }));
        return;
      }
      const ctx = parseTokenCount(pf.contextTokens);
      if (typeof ctx === "number") dto.contextTokens = ctx;
      const out = parseTokenCount(pf.maxOutputTokens);
      if (typeof out === "number") dto.maxOutputTokens = out;
      const opts = parseThinkingText(pf.thinkingOptions);
      if (opts.length > 0) dto.thinkingOptions = opts;
      const ptc = triToBoolPtr(pf.parallelToolCalls);
      if (ptc !== undefined) dto.parallelToolCalls = ptc;
      const spu = triToBoolPtr(pf.systemPromptUpdates);
      if (spu !== undefined) dto.systemPromptUpdates = spu;
      const v = triToBoolPtr(pf.vision);
      if (v !== undefined) dto.vision = v;
      dtos.push(dto);
    }
    setSaving(true);
    setFormError("");
    try {
      const keyPayload = keyPayloadOf(form, keyTab);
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
      const savedId = editingId ?? form.id.trim();
      await refreshProviders();
      clearFetchResult(savedId);
      closeForm();
      setSavedNotice(t("已保存供应商 {id}", { id: savedId }));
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
      setSavedNotice(t("已删除供应商 {id}", { id: p.id }));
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

  // 拉取只读发现，不写配置；失败保留旧列表但标 stale，禁止据此写入。
  const handleFetchModels = async (p: ProviderInfo) => {
    const seq = (fetchSeqRef.current[p.id] ?? 0) + 1;
    fetchSeqRef.current[p.id] = seq;
    fetchSnapRef.current[p.id] = `${p.baseUrl ?? ""}|${p.kind ?? ""}`;
    setModelsLoading((m) => ({ ...m, [p.id]: true }));
    setModelsError((m) => ({ ...m, [p.id]: "" }));
    try {
      const r = await fetchProviderModels(p.id);
      if (seq !== fetchSeqRef.current[p.id]) return;
      if (r.source !== "upstream") {
        setModelsError((m) => ({ ...m, [p.id]: previewOutcome(r).error }));
        setModelsStale((m) => ({ ...m, [p.id]: true }));
        return;
      }
      setModelsMap((m) => ({ ...m, [p.id]: r }));
      setPickSel((prev) => ({ ...prev, [p.id]: mergePickSelection(prev[p.id], r.models) }));
      setRemovedSel((prev) => ({ ...prev, [p.id]: [] }));
      setModelsStale((m) => ({ ...m, [p.id]: false }));
      setModelsError((m) => ({ ...m, [p.id]: "" }));
    } catch (e) {
      if (seq !== fetchSeqRef.current[p.id]) return;
      log.warn("settings.models_fetch_failed", "拉取模型列表失败 id=" + p.id, e);
      setModelsError((m) => ({ ...m, [p.id]: toErrorMessage(e) }));
      setModelsStale((m) => ({ ...m, [p.id]: true }));
    } finally {
      if (seq === fetchSeqRef.current[p.id]) setModelsLoading((m) => ({ ...m, [p.id]: false }));
    }
  };

  const togglePick = (id: string, m: string) => {
    setPickSel((prev) => {
      const cur = prev[id] ?? [];
      return { ...prev, [id]: cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m] };
    });
  };

  // 全选/全不选只影响传入的上游子集（搜索筛选结果），保持完整上游顺序。
  const setPickSelection = (id: string, models: string[], select: boolean) => {
    setPickSel((prev) => {
      const keep = new Set(prev[id] ?? []);
      for (const m of models) {
        if (select) keep.add(m);
        else keep.delete(m);
      }
      const order = modelsMap[id]?.models ?? models;
      return { ...prev, [id]: order.filter((m) => keep.has(m)) };
    });
  };

  // 上游未返回的本地档案：勾选=确认移除，默认不勾即保留。
  const toggleRemoved = (id: string, m: string) => {
    setRemovedSel((prev) => {
      const cur = prev[id] ?? [];
      return { ...prev, [id]: cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m] };
    });
  };

  // 仅在用户显式确认后写入：上游勾选行增删，上游未返回行默认保留、removed 中的才删。
  const handleSyncModels = async (p: ProviderInfo, removed: string[] = []) => {
    const fetched = modelsMap[p.id];
    if (modelsStale[p.id]) {
      setModelsError((m0) => ({ ...m0, [p.id]: t("本次拉取失败，下面是上次结果，不能应用变更") }));
      return;
    }
    if (!fetched || fetched.source !== "upstream") {
      setModelsError((m0) => ({ ...m0, [p.id]: t("上游没拉到模型列表，不能应用变更") }));
      return;
    }
    if (fetched.models.length === 0) {
      setModelsError((m0) => ({ ...m0, [p.id]: t("上游返回空列表，无法判断可用模型，不能应用变更") }));
      return;
    }
    const plan = planUpstreamSync(
      p.modelProfiles ?? [],
      fetched.models,
      pickSel[p.id] ?? [],
      fetched.details ?? [],
      p.kind ?? "",
      removed,
    );
    if (plan.profiles.length === 0) {
      setModelsError((m0) => ({ ...m0, [p.id]: t("至少勾选 1 个模型（供应商至少要留 1 个档案）") }));
      return;
    }
    if (plan.needKind.length > 0) {
      setModelsError((m0) => ({
        ...m0,
        [p.id]: t("这些模型端点不明须先设供应商默认或编辑手选端点：{models}{more}", {
          // 分隔符跟 locale 走：英文里拼中文顿号会成中英混排。
          models: plan.needKind.slice(0, 5).join(getLocale() === "zh" ? "、" : ", "),
          more: plan.needKind.length > 5 ? "…" : "",
        }),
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
      clearFetchResult(p.id);
      setSavedNotice(t("已更新 {id} 的模型档案", { id: p.id }));
    } catch (e) {
      log.warn("settings.models_write_failed", "写入模型档案失败 id=" + p.id, e);
      setModelsError((m0) => ({ ...m0, [p.id]: toErrorMessage(e) }));
    } finally {
      setModelBusy((b) => ({ ...b, [p.id]: false }));
    }
  };

  return {
    listError,
    switchError,
    savedNotice,
    formOpen,
    formError,
    saving,
    editingId,
    form,
    setForm,
    keyTab,
    setKeyTab,
    formDirty,
    deleteArmed,
    setDeleteArmed,
    deletingId,
    modelsMap,
    modelsLoading,
    modelsError,
    modelsStale,
    modelBusy,
    pickSel,
    removedSel,
    switchingKey,
    formPreview,
    formPreviewLoading,
    formPreviewError,
    openCreate,
    openEdit,
    openDuplicate,
    closeForm,
    requestCloseForm,
    discardForm,
    handlePreviewFetch,
    handleSwitchModel,
    handleSubmit,
    handleDelete,
    handleFetchModels,
    togglePick,
    setPickSelection,
    toggleRemoved,
    handleSyncModels,
  };
}
