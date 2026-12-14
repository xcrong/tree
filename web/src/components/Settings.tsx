// 设置页：Delta 式垂直标签。左导航 + 右内容。
// Tab：LLM Providers（供应商增删改/拉模型）+ SubThreads（只配 SubThread 工种默认，主模型走底栏）。
// General 通用区只放主题三态（入口自底栏搬来，持久化/防闪口径不变）；其余 Appearance 等仅占位，保持布局像 Delta，不过度实现。

import { useCallback, useEffect, useState, type ReactElement } from "react";
import {
  createProvider,
  deleteProvider,
  fetchProviderModels,
  getDefaults,
  listProviders,
  setDefaults,
  toErrorMessage,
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
import { THEME_KEY, applyTheme, loadTheme, type ThemeMode } from "./StatusBar";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import DefaultsSection from "./settings/DefaultsSection";
import UpdateSection from "./settings/UpdateSection";
import McpSection from "./settings/McpSection";
import {
  EMPTY_FORM,
  boolPtrToTri,
  parseThinkingText,
  splitKeySource,
  thinkingToText,
  triToBoolPtr,
  type FormState,
  type KeyTab,
} from "./settings/providerUtils";

type SettingsTab =
  | "general"
  | "appearance"
  | "sidebar"
  | "pane"
  | "keymap"
  | "thread"
  | "providers"
  | "subthreads"
  | "skills"
  | "mcp"
  | "update";

const NAV_TOP: { id: SettingsTab; label: string }[] = [
  { id: "general", label: "General" },
  { id: "appearance", label: "Appearance" },
  { id: "sidebar", label: "Sidebar" },
  { id: "pane", label: "Pane" },
  { id: "keymap", label: "Keymap" },
];

const NAV_AGENTS: { id: SettingsTab; label: string }[] = [
  { id: "thread", label: "Thread" },
  { id: "providers", label: "LLM Providers" },
  { id: "subthreads", label: "SubThreads" },
  { id: "skills", label: "Skills" },
  { id: "mcp", label: "MCP" },
];

// 系统区：软件更新（在线更新 / 回滚，不走 Agents 组）。
const NAV_SYS: { id: SettingsTab; label: string }[] = [{ id: "update", label: "软件更新" }];

function formFromProvider(p: ProviderInfo): FormState {
  const ks = splitKeySource(p.keySource);
  return {
    id: p.id,
    kind: p.kind || "chat",
    baseUrl: p.baseUrl || "",
    apiKey: "",
    apiKeyEnv: ks.env,
    apiKeyFile: ks.file,
    profiles: (p.modelProfiles ?? []).map((pr) => ({
      id: pr.id,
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

function detailToDTO(d: ModelDetailDTO): ModelProfileDTO {
  const out: ModelProfileDTO = { id: d.model };
  if (d.contextTokens) out.contextTokens = d.contextTokens;
  if (d.maxOutputTokens) out.maxOutputTokens = d.maxOutputTokens;
  if (d.reasoningLevels && d.reasoningLevels.length > 0) out.thinkingOptions = [...d.reasoningLevels];
  return out;
}

export default function Settings({
  online,
  providers,
  onProvidersChange,
  onClose,
}: {
  online: boolean;
  providers: ProviderInfo[];
  onProvidersChange: (ps: ProviderInfo[]) => void;
  onClose: () => void;
}) {
  const [activeTab, setActiveTab] = useState<SettingsTab>("subthreads");
  const [query, setQuery] = useState("");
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

  const [defaults, setDefaultsState] = useState<DefaultsInfo | null>(null);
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
    setForm({ ...EMPTY_FORM, profiles: [] });
    setKeyTab("secret");
    setFormError("");
    setFormOpen(true);
  };

  const openEdit = (p: ProviderInfo) => {
    setEditingId(p.id);
    const ks = splitKeySource(p.keySource);
    setForm({ ...formFromProvider(p), apiKeyEnv: ks.env, apiKeyFile: ks.file });
    setKeyTab(ks.tab);
    setFormError("");
    setFormOpen(true);
  };

  const closeForm = () => {
    setFormOpen(false);
    setEditingId(null);
    setForm({ ...EMPTY_FORM, profiles: [] });
    setFormError("");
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
      setFormError("至少 1 个模型档案（点 Add Model 新增）");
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
      if (pf.contextTokens.trim() !== "") {
        const n = Number(pf.contextTokens.trim());
        if (!Number.isInteger(n) || n < 0) {
          setFormError(`档案 ${pid} Maximum Tokens 非法：${pf.contextTokens}`);
          return;
        }
        if (n > 0) dto.contextTokens = n;
      }
      if (pf.maxOutputTokens.trim() !== "") {
        const n = Number(pf.maxOutputTokens.trim());
        if (!Number.isInteger(n) || n < 0) {
          setFormError(`档案 ${pid} Maximum Output Tokens 非法：${pf.maxOutputTokens}`);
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
      // 整包（含 details）按 providerId 索引存，编辑表单与卡片发现展示共用。
      setModelsMap((m) => ({ ...m, [p.id]: r }));
      setPickSel((prev) =>
        prev[p.id] === undefined ? { ...prev, [p.id]: [...r.models] } : prev,
      );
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
      for (const m of sel) {
        if (profiles.some((x) => x.id === m)) continue;
        const d = details.find((x) => x.model === m);
        profiles.push(d ? detailToDTO(d) : { id: m });
      }
      await updateProvider(p.id, {
        kind: "",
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

  const q = query.trim().toLowerCase();
  const filterNav = (items: { id: SettingsTab; label: string }[]) =>
    q === "" ? items : items.filter((x) => x.label.toLowerCase().includes(q));
  const topNav = filterNav(NAV_TOP);
  const agentNav = filterNav(NAV_AGENTS);
  const sysNav = filterNav(NAV_SYS);

  return (
    <div className="set-wrap">
      <div className="set-delta-layout">
        <aside className="set-delta-side" aria-label="设置导航">
          <div className="set-delta-search">
            <input
              className="set-input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search settings..."
              aria-label="搜索设置"
            />
          </div>
          <nav className="set-delta-nav">
            {topNav.map((x) => (
              <button
                key={x.id}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => setActiveTab(x.id)}
              >
                {x.label}
              </button>
            ))}
            {agentNav.length > 0 && <div className="set-delta-group">Agents</div>}
            {agentNav.map((x) => (
              <button
                key={x.id}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => setActiveTab(x.id)}
              >
                {x.label}
              </button>
            ))}
            {sysNav.length > 0 && <div className="set-delta-group">System</div>}
            {sysNav.map((x) => (
              <button
                key={x.id}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => setActiveTab(x.id)}
              >
                {x.label}
              </button>
            ))}
          </nav>
          <div className="set-delta-foot">
            <button className="btn-ghost set-delta-footbtn" onClick={onClose}>关闭</button>
          </div>
        </aside>
        <div className="set-delta-main">
          {!online && <div className="set-error">后端不可达</div>}
          {activeTab === "providers" && (
            <section className="set-section" aria-label="供应商列表">
              <div className="set-section-head">
                <h3 className="set-h">LLM Providers</h3>
                {!formOpen && (
                  <button className="btn-primary" onClick={openCreate}>
                    新建供应商
                  </button>
                )}
              </div>
              {listError !== "" && <div className="set-error">{listError}</div>}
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
                  {providers.map((p, i) => (
                    <ProviderCard
                      key={p.id}
                      p={p}
                      index={i}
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
                  editingSecretNote={editingSecretNote}
                  onSubmit={() => void handleSubmit()}
                  onClose={closeForm}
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
          {activeTab !== "providers" && activeTab !== "subthreads" && activeTab !== "update" && activeTab !== "mcp" && activeTab !== "general" && (
            <div>
              <h2 className="set-title">{[...NAV_TOP, ...NAV_AGENTS, ...NAV_SYS].find((x) => x.id === activeTab)?.label ?? activeTab}</h2>
              <p className="set-note">暂未实现，先用 LLM Providers / SubThreads。</p>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
