import type { ProviderModelsResult } from "../../types";
import { thinkingOptionsForModel } from "../../thinking";
import {
  EMPTY_PROFILE,
  PROVIDER_KINDS,
  type FormState,
  type KeyTab,
  type TriState,
} from "./providerUtils";

// 新建/编辑供应商：纯受控表单，提交/收起由父组件处理。
// 供应商头（id/kind/baseUrl/key 三选一）+ 默认模型（下拉，选项=profiles 的 id，允许空）
// + 逐模型档案卡片 + Add Model；fetchedDetails 用于“填充”（采用发现值/添加缺失行）。
export default function ProviderForm({
  form,
  setForm,
  keyTab,
  setKeyTab,
  isEditing,
  editingId,
  saving,
  formError,
  fetchedDetails,
  editingSecretNote,
  onSubmit,
  onClose,
}: {
  form: FormState;
  setForm: React.Dispatch<React.SetStateAction<FormState>>;
  keyTab: KeyTab;
  setKeyTab: (t: KeyTab) => void;
  isEditing: boolean;
  editingId: string | null;
  saving: boolean;
  formError: string;
  fetchedDetails?: ProviderModelsResult["details"];
  editingSecretNote: string;
  onSubmit: () => void;
  onClose: () => void;
}) {
  const patchProfile = (idx: number, patch: Partial<FormState["profiles"][number]>) =>
    setForm((f) => ({
      ...f,
      profiles: f.profiles.map((p, i) => (i === idx ? { ...p, ...patch } : p)),
    }));

  const removeProfile = (idx: number) =>
    setForm((f) => ({ ...f, profiles: f.profiles.filter((_, i) => i !== idx) }));

  const addProfile = (seed?: Partial<FormState["profiles"][number]>) =>
    setForm((f) => ({ ...f, profiles: [...f.profiles, { ...EMPTY_PROFILE, ...seed }] }));

  const profileIds = form.profiles.map((p) => p.id.trim()).filter((x) => x !== "");
  // 拉取发现中不在档案里的行（补齐用）。
  const missingDetails = (fetchedDetails ?? []).filter(
    (d) => d.model.trim() !== "" && !profileIds.includes(d.model.trim()),
  );

  const applyDetailToProfile = (idx: number, model: string) => {
    const d = (fetchedDetails ?? []).find((x) => x.model === model);
    if (!d) return;
    patchProfile(idx, {
      contextTokens: d.contextTokens ? String(d.contextTokens) : "",
      maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
      thinkingOptions: (d.reasoningLevels ?? []).join(", "),
    });
  };

  return (
    <section className="set-drawer" aria-label={isEditing ? "编辑供应商" : "新建供应商"}>
      <div className="set-section-head">
        <h3 className="set-h">{isEditing ? `编辑 ${editingId}` : "新建供应商"}</h3>
        <button className="btn-ghost" onClick={onClose}>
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
          默认模型（须为下方档案 id，允许空=未设）
          <select
            className="set-input"
            value={form.defaultModel}
            onChange={(e) => setForm((f) => ({ ...f, defaultModel: e.target.value }))}
          >
            <option value="">（空=未设）</option>
            {profileIds.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </label>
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

        <div className="set-field">
          <span className="set-label">模型档案（每模型一张卡）</span>
          {form.profiles.length === 0 && <span className="set-hint">暂无档案，点下方 Add Model 手填（新建至少 1 个）</span>}
          {form.profiles.map((pf, idx) => {
            const baseOpts = thinkingOptionsForModel(fetchedDetails, pf.id.trim(), undefined);
            const hasDetail = (fetchedDetails ?? []).some((d) => d.model === pf.id.trim());
            return (
              <div className="set-card set-profile-card" key={idx}>
                <div className="set-card-head">
                  <span className="set-kind">档案 {idx + 1}</span>
                  <button className="btn-danger" onClick={() => removeProfile(idx)} title={`删除档案 ${pf.id || idx + 1}`}>
                    Remove Model
                  </button>
                </div>
                <label className="set-field">
                  ID
                  <input
                    className="set-input set-mono"
                    value={pf.id}
                    placeholder="如 gpt-4o"
                    onChange={(e) => patchProfile(idx, { id: e.target.value })}
                  />
                </label>
                <div className="set-grid2">
                  <label className="set-field">
                    Maximum Tokens
                    <input
                      className="set-input"
                      value={pf.contextTokens}
                      inputMode="numeric"
                      placeholder="如 200000（空=未知）"
                      onChange={(e) => patchProfile(idx, { contextTokens: e.target.value })}
                    />
                  </label>
                  <label className="set-field">
                    Maximum Output Tokens
                    <input
                      className="set-input"
                      value={pf.maxOutputTokens}
                      inputMode="numeric"
                      placeholder="如 32000（空=未知）"
                      onChange={(e) => patchProfile(idx, { maxOutputTokens: e.target.value })}
                    />
                  </label>
                </div>
                <label className="set-field">
                  Thinking Options
                  <input
                    className="set-input set-mono"
                    value={pf.thinkingOptions}
                    placeholder="low, medium, high"
                    onChange={(e) => patchProfile(idx, { thinkingOptions: e.target.value })}
                  />
                  <span className="set-hint">
                    逗号分隔，第一项为默认；含 off 才可关闭；二进制思考填 on。发现档位：
                    {(baseOpts.some((o) => o.value !== "" && o.value !== "off") ? baseOpts.filter((o) => o.value !== "" && o.value !== "off").map((o) => o.value).join(", ") : "—")}
                  </span>
                </label>
                <div className="set-grid2">
                  <label className="set-field">
                    Parallel Tool Calls
                    <select
                      className="set-input"
                      value={pf.parallelToolCalls}
                      onChange={(e) => patchProfile(idx, { parallelToolCalls: e.target.value as TriState })}
                    >
                      <option value="">自动</option>
                      <option value="on">开</option>
                      <option value="off">关</option>
                    </select>
                  </label>
                  <label className="set-field">
                    System Prompt Updates
                    <select
                      className="set-input"
                      value={pf.systemPromptUpdates}
                      onChange={(e) => patchProfile(idx, { systemPromptUpdates: e.target.value as TriState })}
                    >
                      <option value="">自动</option>
                      <option value="on">开</option>
                      <option value="off">关</option>
                    </select>
                  </label>
                </div>
                {hasDetail && (
                  <div className="set-row">
                    <button className="btn-ghost" onClick={() => applyDetailToProfile(idx, pf.id.trim())} title="用拉取发现值覆盖本卡数字与档位">
                      采用发现值
                    </button>
                  </div>
                )}
              </div>
            );
          })}
          <div className="set-row">
            <button className="btn-ghost" onClick={() => addProfile()} title="手动新增一张模型档案卡">
              Add Model
            </button>
          </div>
        </div>

        {(fetchedDetails ?? []).length > 0 && (
          <div className="set-field">
            <span className="set-label">拉取发现（点行追加为档案，已在档案的不重复）</span>
            {missingDetails.length === 0 ? (
              <span className="set-hint">发现模型均已在档案中</span>
            ) : (
              <div className="set-row">
                {missingDetails.map((d) => (
                  <button
                    key={d.model}
                    className="btn-ghost"
                    title={`添加 ${d.model} 为档案`}
                    onClick={() =>
                      addProfile({
                        id: d.model,
                        contextTokens: d.contextTokens ? String(d.contextTokens) : "",
                        maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
                        thinkingOptions: (d.reasoningLevels ?? []).join(", "),
                      })
                    }
                  >
                    + {d.model}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
      <div className="set-row">
        <button className="btn-primary" disabled={saving} onClick={onSubmit}>
          {saving ? "保存中…" : isEditing ? "保存" : "新建"}
        </button>
        <button className="btn-ghost" onClick={onClose}>
          取消
        </button>
      </div>
    </section>
  );
}
