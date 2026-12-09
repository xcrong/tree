// 设置页：供应商配置 + 工种默认（默认配置）。
// 瘦身后只留状态与后端调用，展示拆到 settings/ 下：
// ProviderCard（单卡）/ ProviderForm（新建编辑抽屉）/ DefaultsSection（默认配置区）/ providerUtils（纯函数）。
// plain React，不引入 UI 库；样式用 styles.css 的 set-* / btn-* 命名空间。

import { useCallback, useEffect, useState } from "react";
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

  const setGlobal = (patch: Partial<DefaultsInfo>) =>
    setDefaultsState((d) => (d ? { ...d, ...patch } : ({ provider: "", ...patch } as DefaultsInfo)));

  const setKindDefault = (kind: ThreadKind, patch: Partial<{ provider: string; model: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return { ...base, kinds: { ...(base.kinds ?? {}), [kind]: { ...prev, ...patch } } };
    });

  const providerIds = providers.map((p) => p.id);
  const modelsOf = (id: string): string[] => providers.find((p) => p.id === id)?.models ?? [];
  const isEditing = editingId !== null;
  const editingProvider = isEditing ? providers.find((p) => p.id === editingId) : undefined;
  const editingSecretNote = splitKeySource(editingProvider?.keySource).secretNote;

  const drawerModelOptions = (() => {
    const set = new Set<string>();
    for (const m of parseModelsText(form.modelsText)) set.add(m);
    if (editingProvider) {
      for (const m of editingProvider.models ?? []) set.add(m);
      for (const m of modelsMap[editingProvider.id]?.models ?? []) set.add(m);
    }
    return [...set].filter((m) => m !== "");
  })();

  return (
    <div className="set-wrap">
      <div className="set-head">
        <h2 className="set-title">设置</h2>
        <button className="btn-ghost" onClick={onClose}>
          关闭
        </button>
      </div>

      {!online && <div className="set-error">后端不可达</div>}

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
      </section>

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

      <DefaultsSection
        defaults={defaults}
        defaultsError={defaultsError}
        defaultsSaving={defaultsSaving}
        savedTick={savedTick}
        providerIds={providerIds}
        modelsOf={modelsOf}
        onSetGlobal={setGlobal}
        onSetKindDefault={setKindDefault}
        onSave={() => void handleSaveDefaults()}
      />
    </div>
  );
}
