import type { DefaultsInfo, ThreadKind } from "../../types";
import { KINDS } from "./providerUtils";

// 默认配置区：全局 provider/model + 三工种行。纯受控，保存由父组件处理。
export default function DefaultsSection({
  defaults,
  defaultsError,
  defaultsSaving,
  savedTick,
  providerIds,
  modelsOf,
  onSetGlobal,
  onSetKindDefault,
  onSave,
}: {
  defaults: DefaultsInfo | null;
  defaultsError: string;
  defaultsSaving: boolean;
  savedTick: boolean;
  providerIds: string[];
  modelsOf: (id: string) => string[];
  onSetGlobal: (patch: Partial<DefaultsInfo>) => void;
  onSetKindDefault: (kind: ThreadKind, patch: Partial<{ provider: string; model: string }>) => void;
  onSave: () => void;
}) {
  return (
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
                onChange={(e) => onSetGlobal({ provider: e.target.value })}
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
                onChange={(e) => onSetGlobal({ model: e.target.value })}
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
                  onChange={(e) => onSetKindDefault(k, { provider: e.target.value })}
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
                  onChange={(e) => onSetKindDefault(k, { model: e.target.value })}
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
        <button className="btn-primary" disabled={defaultsSaving || !defaults} onClick={onSave}>
          {defaultsSaving ? "保存中…" : "保存默认配置"}
        </button>
        {savedTick && (
          <span className="set-saved" role="status">
            已保存
          </span>
        )}
      </div>
    </section>
  );
}
