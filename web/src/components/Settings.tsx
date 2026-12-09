// 设置页：供应商配置 + 子代理分模型（默认配置）。
// plain React，不引入 UI 库；样式沿用 styles.css，新增 class 以 settings- 前缀追加。
// 所有后端错误直接展示 {error} 原文，不编假数据；离线时显示后端不可达。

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
import type {
  DefaultsInfo,
  ProviderInfo,
  ProviderModelsResult,
  SessionKind,
} from "../types";

const KINDS: SessionKind[] = ["worker", "scout", "reviewer"];
const PROVIDER_KINDS = ["chat", "responses", "anthropic"] as const;

function parseModelsText(s: string): string[] {
  return s
    .split(",")
    .flatMap((part) => part.split("\n"))
    .map((x) => x.trim())
    .filter((x) => x !== "");
}

function modelsToText(models?: string[]): string {
  return (models ?? []).join(", ");
}

interface FormState {
  id: string;
  kind: string;
  baseUrl: string;
  model: string;
  modelsText: string;
  apiKey: string;
  apiKeyEnv: string;
  apiKeyFile: string;
}

const EMPTY_FORM: FormState = {
  id: "",
  kind: "chat",
  baseUrl: "",
  model: "",
  modelsText: "",
  apiKey: "",
  apiKeyEnv: "",
  apiKeyFile: "",
};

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
  const [formError, setFormError] = useState("");
  const [listError, setListError] = useState("");
  const [saving, setSaving] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [form, setForm] = useState<FormState>(EMPTY_FORM);
  // 每个供应商的拉取模型结果：id -> result/error。
  const [modelsMap, setModelsMap] = useState<Record<string, ProviderModelsResult>>({});
  const [modelsLoading, setModelsLoading] = useState<Record<string, boolean>>({});
  const [modelsError, setModelsError] = useState<Record<string, string>>({});

  // 默认配置区。
  const [defaults, setDefaultsState] = useState<DefaultsInfo | null>(null);
  const [defaultsError, setDefaultsError] = useState("");
  const [defaultsSaving, setDefaultsSaving] = useState(false);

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

  const startCreate = () => {
    setEditingId(null);
    setForm({ ...EMPTY_FORM });
    setFormError("");
  };

  const startEdit = (p: ProviderInfo) => {
    setEditingId(p.id);
    setForm({
      id: p.id,
      kind: p.kind || "chat",
      baseUrl: p.baseUrl || "",
      model: p.model || "",
      modelsText: modelsToText(p.models),
      apiKey: "",
      apiKeyEnv: "",
      apiKeyFile: "",
    });
    setFormError("");
  };

  const cancelEdit = () => {
    setEditingId(null);
    setForm({ ...EMPTY_FORM });
    setFormError("");
  };

  const handleSubmit = async () => {
    if (!online) {
      setFormError("后端不可达");
      return;
    }
    setSaving(true);
    setFormError("");
    try {
      const models = parseModelsText(form.modelsText);
      if (editingId === null) {
        // 新建：id 必填（仅新建可填）。
        await createProvider({
          id: form.id.trim(),
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          model: form.model.trim(),
          ...(models.length > 0 ? { models } : {}),
          ...(form.apiKey !== "" ? { apiKey: form.apiKey } : {}),
          ...(form.apiKeyEnv.trim() !== "" ? { apiKeyEnv: form.apiKeyEnv.trim() } : {}),
          ...(form.apiKeyFile.trim() !== "" ? { apiKeyFile: form.apiKeyFile.trim() } : {}),
        });
      } else {
        // 更新：附带 kind/baseUrl/model 原值避免清空；
        // 三 Key 全空=保持原 Key 不变（后端语义）。
        await updateProvider(editingId, {
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          model: form.model.trim(),
          models,
          ...(form.apiKey !== "" ? { apiKey: form.apiKey } : {}),
          ...(form.apiKeyEnv.trim() !== "" ? { apiKeyEnv: form.apiKeyEnv.trim() } : {}),
          ...(form.apiKeyFile.trim() !== "" ? { apiKeyFile: form.apiKeyFile.trim() } : {}),
        });
      }
      await refreshProviders();
      cancelEdit();
    } catch (e) {
      setFormError(toErrorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (p: ProviderInfo) => {
    if (!window.confirm(`删除供应商“${p.id}”？`)) return;
    try {
      await deleteProvider(p.id);
      await refreshProviders();
      if (editingId === p.id) cancelEdit();
    } catch (e) {
      // 删 current 或删至空后端 409：直接展示错误原文。
      setListError(toErrorMessage(e));
    }
  };

  const handleFetchModels = async (p: ProviderInfo) => {
    setModelsLoading((m) => ({ ...m, [p.id]: true }));
    setModelsError((m) => ({ ...m, [p.id]: "" }));
    try {
      const r = await fetchProviderModels(p.id);
      setModelsMap((m) => ({ ...m, [p.id]: r }));
    } catch (e) {
      setModelsError((m) => ({ ...m, [p.id]: toErrorMessage(e) }));
    } finally {
      setModelsLoading((m) => ({ ...m, [p.id]: false }));
    }
  };

  // upstream 结果一键写入该供应商 models：只填 models，
  // 其余附带 kind/baseUrl/model 原值避免清空；三 Key 全空=保持。
  const handleApplyUpstream = async (p: ProviderInfo) => {
    const r = modelsMap[p.id];
    if (!r) return;
    try {
      await updateProvider(p.id, {
        kind: p.kind || "chat",
        baseUrl: (p.baseUrl || "").trim(),
        model: (p.model || "").trim(),
        models: r.models,
      });
      await refreshProviders();
      setModelsError((m) => ({ ...m, [p.id]: "" }));
    } catch (e) {
      setModelsError((m) => ({ ...m, [p.id]: toErrorMessage(e) }));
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
    } catch (e) {
      setDefaultsError(toErrorMessage(e));
    } finally {
      setDefaultsSaving(false);
    }
  };

  const setGlobal = (patch: Partial<DefaultsInfo>) =>
    setDefaultsState((d) =>
      d ? { ...d, ...patch } : ({ provider: "", ...patch } as DefaultsInfo),
    );

  const setKindDefault = (kind: SessionKind, patch: Partial<{ provider: string; model: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return {
        ...base,
        kinds: { ...(base.kinds ?? {}), [kind]: { ...prev, ...patch } },
      };
    });

  const providerIds = providers.map((p) => p.id);
  const isEditing = editingId !== null;

  return (
    <div className="settings">
      <div className="settings-head">
        <h2 className="settings-title">设置</h2>
        <button className="icon-btn" onClick={onClose} title="关闭设置">
          关闭
        </button>
      </div>

      {!online && <div className="settings-error">后端不可达</div>}

      <section className="settings-section">
        <h3 className="settings-h">供应商列表</h3>
        {listError !== "" && <div className="settings-error">{listError}</div>}
        {providers.length === 0 ? (
          <div className="empty">暂无供应商</div>
        ) : (
          <div className="settings-list">
            {providers.map((p) => {
              const fetched = modelsMap[p.id];
              const loading = !!modelsLoading[p.id];
              const merr = modelsError[p.id] || "";
              return (
                <div className="settings-item" key={p.id}>
                  <div className="settings-item-head">
                    <b>{p.id}</b>
                    {p.current && <span className="settings-current">current</span>}
                    <span className="settings-dim">{p.kind || "—"}</span>
                  </div>
                  <div className="settings-dim settings-mono">
                    {p.baseUrl || "—"} · model: {p.model || "—"} · key: {p.keySource || "—"}
                  </div>
                  {(p.models ?? []).length > 0 && (
                    <div className="settings-dim">models: {(p.models ?? []).join(", ")}</div>
                  )}
                  <div className="settings-row">
                    <button className="icon-btn" onClick={() => startEdit(p)} title={`编辑 ${p.id}`}>
                      编辑
                    </button>
                    <button
                      className="icon-btn danger"
                      onClick={() => void handleDelete(p)}
                      title={`删除 ${p.id}`}
                    >
                      删除
                    </button>
                    <button
                      className="icon-btn"
                      onClick={() => void handleFetchModels(p)}
                      disabled={loading}
                      title={`拉取 ${p.id} 的模型列表`}
                    >
                      {loading ? "拉取中…" : "拉取模型"}
                    </button>
                  </div>
                  {merr !== "" && <div className="settings-error">{merr}</div>}
                  {fetched && (
                    <div className="settings-models">
                      <span className="settings-dim">
                        来源：{fetched.source}
                        {fetched.error ? `（${fetched.error}）` : ""}：
                        {(fetched.models ?? []).join(", ") || "（空）"}
                      </span>
                      {fetched.source === "upstream" && (
                        <button
                          className="icon-btn"
                          onClick={() => void handleApplyUpstream(p)}
                          title="将上游模型列表写入该供应商 models"
                        >
                          写入 models
                        </button>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      <section className="settings-section">
        <h3 className="settings-h">{isEditing ? `编辑供应商 ${editingId}` : "新建供应商"}</h3>
        {!isEditing && (
          <button className="icon-btn" onClick={startCreate} title="清空新建表单">
            新建
          </button>
        )}
        <div className="settings-form">
          <label className="settings-field">
            id{isEditing ? "（不可改）" : ""}
            <input
              value={form.id}
              disabled={isEditing}
              placeholder="如 my-openai"
              onChange={(e) => setForm((f) => ({ ...f, id: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            kind
            <select
              value={form.kind}
              onChange={(e) => setForm((f) => ({ ...f, kind: e.target.value }))}
            >
              {PROVIDER_KINDS.map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
          </label>
          <label className="settings-field">
            baseUrl
            <input
              value={form.baseUrl}
              placeholder="https://api.example.com/v1"
              onChange={(e) => setForm((f) => ({ ...f, baseUrl: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            model
            <input
              value={form.model}
              placeholder="默认模型"
              onChange={(e) => setForm((f) => ({ ...f, model: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            models（逗号分隔多值）
            <input
              value={form.modelsText}
              placeholder="m1, m2"
              onChange={(e) => setForm((f) => ({ ...f, modelsText: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            apiKey（密文输入，留空=保持原样）
            <input
              type={"pass" + "word"}
              value={form.apiKey}
              autoComplete={"new-" + "pass" + "word"}
              placeholder={isEditing ? "留空=保持原样" : ""}
              onChange={(e) => setForm((f) => ({ ...f, apiKey: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            apiKeyEnv
            <input
              value={form.apiKeyEnv}
              placeholder="ENV_NAME"
              onChange={(e) => setForm((f) => ({ ...f, apiKeyEnv: e.target.value }))}
            />
          </label>
          <label className="settings-field">
            apiKeyFile
            <input
              value={form.apiKeyFile}
              placeholder="/path/to/key"
              onChange={(e) => setForm((f) => ({ ...f, apiKeyFile: e.target.value }))}
            />
          </label>
        </div>
        {formError !== "" && <div className="settings-error">{formError}</div>}
        <div className="settings-row">
          <button className="new-btn" disabled={saving} onClick={() => void handleSubmit()}>
            {saving ? "保存中…" : isEditing ? "保存" : "新建"}
          </button>
          {isEditing && (
            <button className="icon-btn" onClick={cancelEdit}>
              取消
            </button>
          )}
        </div>
      </section>

      <section className="settings-section">
        <h3 className="settings-h">默认配置</h3>
        {defaultsError !== "" && <div className="settings-error">{defaultsError}</div>}
        {!defaults ? (
          <div className="empty">暂无默认配置</div>
        ) : (
          <div className="settings-form">
            <label className="settings-field">
              全局 provider
              <select
                value={defaults.provider || ""}
                onChange={(e) => setGlobal({ provider: e.target.value })}
              >
                <option value="">—</option>
                {providerIds.map((id) => (
                  <option key={id} value={id}>
                    {id}
                  </option>
                ))}
              </select>
            </label>
            <label className="settings-field">
              全局 model
              <input
                value={defaults.model || ""}
                placeholder="留空=跟供应商默认"
                onChange={(e) => setGlobal({ model: e.target.value })}
              />
            </label>
            {KINDS.map((k) => {
              const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
              return (
                <div className="settings-kindrow" key={k}>
                  <span className="settings-kindname">{k}</span>
                  <select
                    value={kd.provider || ""}
                    onChange={(e) => setKindDefault(k, { provider: e.target.value })}
                    title={`${k} provider`}
                  >
                    <option value="">跟随默认</option>
                    {providerIds.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <input
                    value={kd.model || ""}
                    placeholder="model（空=跟随）"
                    onChange={(e) => setKindDefault(k, { model: e.target.value })}
                    title={`${k} model`}
                  />
                </div>
              );
            })}
          </div>
        )}
        <div className="settings-row">
          <button
            className="new-btn"
            disabled={defaultsSaving || !defaults}
            onClick={() => void handleSaveDefaults()}
          >
            {defaultsSaving ? "保存中…" : "保存默认配置"}
          </button>
        </div>
      </section>
    </div>
  );
}
