import { PROVIDER_KINDS, type FormState, type KeyTab } from "./providerUtils";

// 新建/编辑供应商抽屉：纯受控表单，提交/收起由父组件处理。
export default function ProviderForm({
  form,
  setForm,
  keyTab,
  setKeyTab,
  isEditing,
  editingId,
  saving,
  formError,
  drawerModelOptions,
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
  drawerModelOptions: string[];
  editingSecretNote: string;
  onSubmit: () => void;
  onClose: () => void;
}) {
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
