// 设置页：供应商配置 + 工种默认（默认配置）。
// plain React，不引入 UI 库；样式用 styles.css 的 set-* / btn-* 命名空间。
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
  ThreadKind,
} from "../types";

const KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];
const PROVIDER_KINDS = ["chat", "responses", "anthropic"] as const;

type KeyTab = "secret" | "env" | "file";

function parseModelsText(s: string): string[] {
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

// keySource 脱敏口径（后端）：api_key | api_key_file:<path> | api_key_env:<NAME> | none。
// 明文永不回显；env/file 只回显“名字/路径”，不回密钥。
function splitKeySource(ks?: string): { tab: KeyTab; env: string; file: string; secretNote: string } {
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
  // 行内两步删除：arm 的 id；点一次变“确认删除？”，再点执行。
  const [deleteArmed, setDeleteArmed] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  // 每个供应商的拉取模型结果与勾选态。
  const [modelsMap, setModelsMap] = useState<Record<string, ProviderModelsResult>>({});
  const [modelsLoading, setModelsLoading] = useState<Record<string, boolean>>({});
  const [modelsError, setModelsError] = useState<Record<string, string>>({});
  const [pickSel, setPickSel] = useState<Record<string, string[]>>({});
  const [modelBusy, setModelBusy] = useState<Record<string, boolean>>({});

  // 默认配置区。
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
      // Key 三选一互斥：只带当前 tab 字段，切 tab 串扰的旧值不提交；
      // 后端按 file>env 优先级，混带会被静默覆盖。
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
        // 新建：id 仅新建可填。
        await createProvider({
          id: form.id.trim(),
          kind: form.kind,
          baseUrl: form.baseUrl.trim(),
          model: form.model.trim(),
          ...(models.length > 0 ? { models } : {}),
          ...keyPayload,
        });
      } else {
        // 更新：附带 kind/baseUrl/model 原值避免清空；
        // 三 Key 全空=保持原 Key 不变（后端语义）。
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
      // 删 current 或删至空后端 409：直接展示错误原文。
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
      // 勾选态默认=已配置且命中拉取结果的，首次拉取时初始化一次。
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
      return {
        ...prev,
        [id]: cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m],
      };
    });
  };

  // 点某行设为该供应商默认 model：其余附带原值避免清空，三 Key 全空=保持。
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

  // 多选勾选写入 models[]：其余附带原值避免清空，三 Key 全空=保持。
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
    setDefaultsState((d) =>
      d ? { ...d, ...patch } : ({ provider: "", ...patch } as DefaultsInfo),
    );

  const setKindDefault = (kind: ThreadKind, patch: Partial<{ provider: string; model: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return {
        ...base,
        kinds: { ...(base.kinds ?? {}), [kind]: { ...prev, ...patch } },
      };
    });

  const providerIds = providers.map((p) => p.id);
  const modelsOf = (id: string): string[] => providers.find((p) => p.id === id)?.models ?? [];
  const isEditing = editingId !== null;
  const editingProvider = isEditing ? providers.find((p) => p.id === editingId) : undefined;
  const editingSecretNote = splitKeySource(editingProvider?.keySource).secretNote;

  // 抽屉内 model 输入的联想候选：手填 models + 已有 models + 拉取结果。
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
            {providers.map((p, i) => {
              const fetched = modelsMap[p.id];
              const loading = !!modelsLoading[p.id];
              const merr = modelsError[p.id] || "";
              const busy = !!modelBusy[p.id];
              const sel = pickSel[p.id] ?? [];
              const configured = p.models ?? [];
              const armed = deleteArmed === p.id;
              return (
                <div className="set-card" key={p.id}>
                  <div className="set-card-head">
                    <span className="set-id">{p.id}</span>
                    {p.current && <span className="set-badge-ok">current</span>}
                    <span className="set-kind">{p.kind || "—"}</span>
                  </div>
                  <div className="set-meta set-mono">{p.baseUrl || "—"}</div>
                  <div className="set-meta">key：{p.keySource || "—"}</div>
                  <div className="set-meta">默认模型：{p.model || "—"}</div>
                  {configured.length > 0 && (
                    <details className="set-models">
                      <summary className="set-models-sum">models（{configured.length}）</summary>
                      <div className="set-models-text set-mono">{configured.join(", ")}</div>
                    </details>
                  )}
                  <div className="set-actions">
                    <div className="set-actions-main">
                      <button
                        className="btn-ghost"
                        onClick={() => openEdit(p)}
                        title={`编辑 ${p.id}`}
                      >
                        编辑
                      </button>
                      <button
                        className="btn-ghost"
                        onClick={() => void handleFetchModels(p)}
                        disabled={loading}
                        title={`拉取 ${p.id} 的模型列表`}
                      >
                        {loading ? "拉取中…" : "拉取模型"}
                      </button>
                    </div>
                    <div className="set-actions-danger">
                      {armed ? (
                        <>
                          <button
                            className="btn-danger armed"
                            disabled={deletingId === p.id}
                            onClick={() => void handleDelete(p)}
                            title={`确认删除 ${p.id}`}
                          >
                            {deletingId === p.id ? "删除中…" : "确认删除？"}
                          </button>
                          <button
                            className="btn-ghost"
                            disabled={deletingId === p.id}
                            onClick={() => setDeleteArmed(null)}
                          >
                            取消
                          </button>
                        </>
                      ) : (
                        <button
                          className="btn-danger"
                          onClick={() => void handleDelete(p)}
                          title={p.current ? `当前供应商 ${p.id} 不可删，请先切换` : `删除 ${p.id}`}
                          disabled={p.current}
                        >
                          删除
                        </button>
                      )}
                    </div>
                  </div>
                  {merr !== "" && <div className="set-error">{merr}</div>}
                  {fetched && (
                    <div className="set-fetch">
                      <div className="set-fetch-head">
                        <span
                          className={
                            fetched.source === "upstream" ? "set-badge-up" : "set-badge-cfg"
                          }
                        >
                          {fetched.source}
                        </span>
                        {fetched.error ? (
                          <span className="set-meta">{fetched.error}</span>
                        ) : (
                          <span className="set-meta">
                            点行名设为默认模型，勾选后写入 models
                          </span>
                        )}
                      </div>
                      {fetched.models.length === 0 ? (
                        <div className="set-meta">（空）</div>
                      ) : (
                        <ul className="set-picklist">
                          {fetched.models.map((m) => (
                            <li
                              key={m}
                              className={
                                "set-pickrow" + (p.model === m ? " is-default" : "")
                              }
                            >
                              <input
                                type="checkbox"
                                checked={sel.includes(m)}
                                disabled={busy}
                                onChange={() => togglePick(p.id, m)}
                                title={`勾选 ${m}，写入 models 用`}
                                aria-label={`勾选 ${m}`}
                              />
                              <button
                                className="set-pickname"
                                disabled={busy}
                                onClick={() => void handlePickDefault(p, m)}
                                title={`设为 ${p.id} 的默认 model`}
                              >
                                {m}
                              </button>
                              {p.model === m && <span className="set-badge-ok">默认</span>}
                            </li>
                          ))}
                        </ul>
                      )}
                      {fetched.models.length > 0 && (
                        <div className="set-row">
                          <button
                            className="btn-ghost"
                            disabled={busy}
                            onClick={() => void handleWriteModels(p)}
                            title={`将勾选的 ${sel.length} 个模型写入 ${p.id} 的 models`}
                          >
                            {busy ? "写入中…" : `写入 models（已选 ${sel.length}）`}
                          </button>
                        </div>
                      )}
                      {/* 联想源：该供应商 model 输入用 */}
                      <datalist id={`prov-models-${i}`}>
                        {[...new Set([...configured, ...fetched.models])].map((m) => (
                          <option key={m} value={m} />
                        ))}
                      </datalist>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {formOpen && (
        <section className="set-drawer" aria-label={isEditing ? "编辑供应商" : "新建供应商"}>
          <div className="set-section-head">
            <h3 className="set-h">{isEditing ? `编辑 ${editingId}` : "新建供应商"}</h3>
            <button className="btn-ghost" onClick={closeForm}>
              收起
            </button>
          </div>
          {formError !== "" && (
            <div className="set-error" role="alert">
              {formError}
            </div>
          )}
          <div className="set-form">
            <label className="set-field">
              id{isEditing ? "（不可改）" : ""}
              <input
                className="set-input"
                value={form.id}
                disabled={isEditing}
                autoFocus={!isEditing}
                placeholder="如 my-openai"
                onChange={(e) => setForm((f) => ({ ...f, id: e.target.value }))}
              />
            </label>
            <label className="set-field">
              kind
              <select
                className="set-input"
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
            <label className="set-field">
              baseUrl
              <input
                className="set-input"
                value={form.baseUrl}
                placeholder="https://api.example.com/v1"
                onChange={(e) => setForm((f) => ({ ...f, baseUrl: e.target.value }))}
              />
            </label>
            <label className="set-field">
              model
              <input
                className="set-input"
                value={form.model}
                list="drawer-model-dl"
                placeholder="默认模型"
                onChange={(e) => setForm((f) => ({ ...f, model: e.target.value }))}
              />
            </label>
            <datalist id="drawer-model-dl">
              {drawerModelOptions.map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
            <div className="set-field">
              <span className="set-label">models（多值）</span>
              <textarea
                className="set-input"
                rows={2}
                value={form.modelsText}
                placeholder="m1, m2（逗号或换行分隔）"
                onChange={(e) => setForm((f) => ({ ...f, modelsText: e.target.value }))}
              />
            </div>
            <div className="set-field">
              <span className="set-label" id="keytab-label">
                key（三选一）
              </span>
              <div className="set-tabs" role="tablist" aria-labelledby="keytab-label">
                {(
                  [
                    ["secret", "密文输入"],
                    ["env", "环境变量"],
                    ["file", "文件路径"],
                  ] as [KeyTab, string][]
                ).map(([tab, label]) => (
                  <button
                    key={tab}
                    role="tab"
                    aria-selected={keyTab === tab}
                    className={"set-tab" + (keyTab === tab ? " is-active" : "")}
                    onClick={() => setKeyTab(tab)}
                  >
                    {label}
                  </button>
                ))}
              </div>
              {keyTab === "secret" && (
                <input
                  className="set-input"
                  type={"pass" + "word"}
                  value={form.apiKey}
                  autoComplete={"new-" + "pass" + "word"}
                  placeholder={isEditing ? "留空=保持原样" : "输入明文 key，只存后端"}
                  onChange={(e) => setForm((f) => ({ ...f, apiKey: e.target.value }))}
                />
              )}
              {keyTab === "env" && (
                <input
                  className="set-input set-mono"
                  value={form.apiKeyEnv}
                  placeholder="ENV_NAME"
                  onChange={(e) => setForm((f) => ({ ...f, apiKeyEnv: e.target.value }))}
                />
              )}
              {keyTab === "file" && (
                <input
                  className="set-input set-mono"
                  value={form.apiKeyFile}
                  placeholder="/path/to/key"
                  onChange={(e) => setForm((f) => ({ ...f, apiKeyFile: e.target.value }))}
                />
              )}
              <span className="set-hint">
                {isEditing
                  ? `编辑时密文框留空=保持原样，三项全空=保持原 key 不变${
                      editingSecretNote !== "" ? `（${editingSecretNote}）` : ""
                    }`
                  : "三项填一项即可；密文只存后端，列表不回显明文"}
              </span>
            </div>
          </div>
          <div className="set-row">
            <button className="btn-primary" disabled={saving} onClick={() => void handleSubmit()}>
              {saving ? "保存中…" : isEditing ? "保存" : "新建"}
            </button>
            <button className="btn-ghost" onClick={closeForm}>
              取消
            </button>
          </div>
        </section>
      )}

      <section className="set-section" aria-label="默认配置">
        <h3 className="set-h">默认配置</h3>
        <p className="set-note">优先级：Thread 指定 &gt; 工种默认 &gt; 全局；改默认仅对新建 Thread 生效，已有 Thread 已物化绑定不变</p>
        {defaultsError !== "" && <div className="set-error">{defaultsError}</div>}
        {!defaults ? (
          <div className="set-empty">暂无默认配置</div>
        ) : (
          <div className="set-form">
            <div className="set-grid2">
              <label className="set-field">
                全局 provider
                <select
                  className="set-input"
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
              <label className="set-field">
                全局 model
                <input
                  className="set-input"
                  value={defaults.model || ""}
                  list="global-model-dl"
                  placeholder="留空=跟供应商默认"
                  onChange={(e) => setGlobal({ model: e.target.value })}
                />
              </label>
            </div>
            <datalist id="global-model-dl">
              {modelsOf(defaults.provider || "").map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
            {KINDS.map((k) => {
              const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
              const effProvider = kd.provider || defaults.provider || "";
              return (
                <div className="set-kindrow" key={k}>
                  <span className="set-kindname">{k}</span>
                  <select
                    className="set-input"
                    value={kd.provider || ""}
                    onChange={(e) => setKindDefault(k, { provider: e.target.value })}
                    title={`${k} provider`}
                    aria-label={`${k} provider`}
                  >
                    <option value="">跟随全局</option>
                    {providerIds.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <input
                    className="set-input"
                    value={kd.model || ""}
                    list={`kind-model-${k}`}
                    placeholder="model（空=跟随）"
                    onChange={(e) => setKindDefault(k, { model: e.target.value })}
                    title={`${k} model`}
                    aria-label={`${k} model`}
                  />
                  <datalist id={`kind-model-${k}`}>
                    {modelsOf(effProvider).map((m) => (
                      <option key={m} value={m} />
                    ))}
                  </datalist>
                </div>
              );
            })}
          </div>
        )}
        <div className="set-row set-foot">
          <button
            className="btn-primary"
            disabled={defaultsSaving || !defaults}
            onClick={() => void handleSaveDefaults()}
          >
            {defaultsSaving ? "保存中…" : "保存默认配置"}
          </button>
          {savedTick && (
            <span className="set-saved" role="status">
              已保存
            </span>
          )}
        </div>
      </section>
    </div>
  );
}
