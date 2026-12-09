// 设置页：Delta 式垂直标签。左导航 + 右内容。
// Tab：LLM Providers（供应商增删改/拉模型）+ Subagents（只配子会话工种默认，主模型走底栏）。
// 其余 General/Appearance 等仅占位，保持布局像 Delta，不过度实现。

import { useCallback, useEffect, useMemo, useState } from "react";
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
import type { DefaultsInfo, ProviderInfo, ProviderModelsResult, ThreadKind } from "../types";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import DefaultsSection from "./settings/DefaultsSection";
import {
  EMPTY_FORM,
  parseModelsText,
  modelsToText,
  splitKeySource,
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
  | "subagents"
  | "skills"
  | "mcp";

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
  { id: "subagents", label: "Subagents" },
  { id: "skills", label: "Skills" },
  { id: "mcp", label: "MCP" },
];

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
  const [activeTab, setActiveTab] = useState<SettingsTab>("subagents");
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
    setForm({ ...EMPTY_FORM });
    setKeyTab("secret");
    setFormError("");
    setFormOpen(true);
  };

  const openEdit = (p: ProviderInfo) => {
    setEditingId(p.id);
    const ks = splitKeySource(p.keySource);
    setForm({
      id: p.id,
      kind: p.kind || "chat",
      baseUrl: p.baseUrl || "",
      model: p.model || "",
      modelsText: modelsToText(p.models),
      apiKey: "",
      apiKeyEnv: ks.env,
      apiKeyFile: ks.file,
    });
    setKeyTab(ks.tab);
    setFormError("");
    setFormOpen(true);
  };

  const closeForm = () => {
    setFormOpen(false);
    setEditingId(null);
    setForm({ ...EMPTY_FORM });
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
    setSaving(true);
    setFormError("");
    try {
      const models = parseModelsText(form.modelsText);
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
          model: form.model.trim(),
          ...(models.length > 0 ? { models } : {}),
          ...keyPayload,
        });
      } else {
        await updateProvider(editingId, {
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          model: form.model.trim(),
          models,
          ...keyPayload,
        });
      }
      await refreshProviders();
      closeForm();
    } catch (e) {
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
      setModelsMap((m) => ({ ...m, [p.id]: r }));
      setPickSel((prev) =>
        prev[p.id] === undefined
          ? { ...prev, [p.id]: (p.models ?? []).filter((m) => r.models.includes(m)) }
          : prev,
      );
    } catch (e) {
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

  const handlePickDefault = async (p: ProviderInfo, m: string) => {
    setModelBusy((b) => ({ ...b, [p.id]: true }));
    try {
      await updateProvider(p.id, {
        kind: p.kind || "chat",
        baseUrl: (p.baseUrl || "").trim(),
        model: m,
        ...(p.models ? { models: p.models } : {}),
      });
      await refreshProviders();
      setModelsError((m0) => ({ ...m0, [p.id]: "" }));
    } catch (e) {
      setModelsError((m0) => ({ ...m0, [p.id]: toErrorMessage(e) }));
    } finally {
      setModelBusy((b) => ({ ...b, [p.id]: false }));
    }
  };

  const handleWriteModels = async (p: ProviderInfo) => {
    const sel = pickSel[p.id] ?? [];
    setModelBusy((b) => ({ ...b, [p.id]: true }));
    try {
      await updateProvider(p.id, {
        kind: p.kind || "chat",
        baseUrl: (p.baseUrl || "").trim(),
        model: (p.model || "").trim(),
        models: sel,
      });
      await refreshProviders();
      setModelsError((m0) => ({ ...m0, [p.id]: "" }));
    } catch (e) {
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
      setDefaultsError(toErrorMessage(e));
    } finally {
      setDefaultsSaving(false);
    }
  };

  const setKindDefault = (kind: ThreadKind, patch: Partial<{ provider: string; model: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return { ...base, kinds: { ...(base.kinds ?? {}), [kind]: { ...prev, ...patch } } };
    });

  const drawerModelOptions = (() => {
    const set = new Set<string>();
    for (const m of parseModelsText(form.modelsText)) set.add(m);
    const editingProvider = editingId !== null ? providers.find((p) => p.id === editingId) : undefined;
    if (editingProvider) {
      for (const m of editingProvider.models ?? []) set.add(m);
      for (const m of modelsMap[editingProvider.id]?.models ?? []) set.add(m);
    }
    return [...set].filter((m) => m !== "");
  })();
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

  return (
    <div className="set-wrap set-delta">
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
                      onPickDefault={(pp, m) => void handlePickDefault(pp, m)}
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
                  drawerModelOptions={drawerModelOptions}
                  editingSecretNote={editingSecretNote}
                  onSubmit={() => void handleSubmit()}
                  onClose={closeForm}
                />
              )}
            </section>
          )}
          {activeTab === "subagents" && (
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
          {activeTab !== "providers" && activeTab !== "subagents" && (
            <div>
              <h2 className="set-title">{[...NAV_TOP, ...NAV_AGENTS].find((x) => x.id === activeTab)?.label ?? activeTab}</h2>
              <p className="set-note">暂未实现，先用 LLM Providers / Subagents。</p>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
