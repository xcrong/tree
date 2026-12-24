import { useEffect } from "react";
import type { DefaultsInfo, ProviderInfo, ThreadKind } from "../../types";
import { modelThinkingOptions, useValidEfforts } from "../../thinking";
import { buildCombos, comboValue, parseCombo, withComboFallback } from "../../utils/providerCombos";
import { stableStringify } from "../../utils/stableStringify";
import { KINDS } from "./providerUtils";

const KIND_META: Record<ThreadKind, { title: string; desc: string }> = {
  worker: { title: "Worker（执行）", desc: "改代码" },
  explorer: { title: "Explorer（调研）", desc: "检索与探索" },
  reviewer: { title: "Reviewer（评审）", desc: "审查代码" },
};

// 默认模型页：配主线程默认（仅影响新建 Thread）与 SubThread 工种默认。
// 工种默认留空=跟随父级（继承父 Thread 显式绑定，父空则跟创建时的主线程默认）。
export default function DefaultsSection({
  defaults,
  defaultsError,
  defaultsSaving,
  savedTick,
  providers,
  onSetMasterDefault,
  onSetKindDefault,
  onSave,
  savedDefaults,
  onDirtyChange,
}: {
  defaults: DefaultsInfo | null;
  defaultsError: string;
  defaultsSaving: boolean;
  savedTick: boolean;
  providers: ProviderInfo[];
  onSetMasterDefault: (patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) => void;
  onSetKindDefault: (kind: ThreadKind, patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) => void;
  onSave: () => void;
  /** 最近加载/保存成功的基线（缺省则不报脏）；与 defaults 不一致即未保存修改。 */
  savedDefaults?: DefaultsInfo | null;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const isDirty =
    savedDefaults !== undefined && stableStringify(defaults) !== stableStringify(savedDefaults);
  useEffect(() => {
    onDirtyChange?.(isDirty);
  }, [isDirty, onDirtyChange]);
  const validLevels = useValidEfforts();
  const combos = buildCombos(providers);
  const allOptions = (provider: string, model: string) => withComboFallback(combos, provider, model);
  return (
    <div>
      <h2 className="set-title">默认模型</h2>
      <p className="set-note">主线程默认只影响新建 Thread；底栏改的是当时所在 Thread 的模型；工种默认留空=跟随父级。</p>
      {defaultsError !== "" && <div className="set-error">{defaultsError}</div>}
      {!defaults ? (
        <div className="set-empty">暂无默认配置</div>
      ) : (
        <div>
          {(() => {
            const master = defaults.master ?? {};
            const opts = allOptions(master.provider || "", master.model || "");
            const val = (master.provider || master.model)
              ? comboValue(combos, master.provider || "", master.model || "")
              : "";
            const effort = master.thinkingEffort ?? "";
            // 档位跟所选主线程模型的档案走，首项「默认档位」=不指定（落档案默认档）。
            const effortOptions = [
              { value: "", label: "默认档位" },
              ...modelThinkingOptions(providers, master.provider || "", master.model || "", validLevels),
            ];
            const shownEffortOptions = effortOptions.some((o) => o.value === effort)
              ? effortOptions
              : [{ value: effort, label: effort }, ...effortOptions];
            return (
              <div className="set-profile-row">
                <div className="set-profile-meta">
                  <div className="set-profile-title">主线程（Master）</div>
                  <div className="set-note">仅新建 Thread 使用，底栏切换不改此默认</div>
                </div>
                <div className="set-profile-selects">
                  <select
                    className="set-input set-profile-select"
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) return;
                      const { provider, model } = parseCombo(raw);
                      onSetMasterDefault({ provider, model });
                    }}
                    title="master provider/model"
                    aria-label="master provider/model"
                  >
                    {opts.length === 0 && <option value="" disabled>暂无可选模型</option>}
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  <select
                    className="set-input set-profile-select set-profile-thinking"
                    value={effort}
                    onChange={(e) => onSetMasterDefault({ thinkingEffort: e.target.value })}
                    title="master 思考强度（空=默认档位）"
                    aria-label="master 思考强度"
                  >
                    {shownEffortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            );
          })()}
          <h3 className="set-h">工种默认</h3>
          {KINDS.map((k) => {
            const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
            const opts = allOptions(kd.provider || "", kd.model || "");
            const val = (kd.provider || kd.model) ? comboValue(combos, kd.provider || "", kd.model || "") : "";
            const meta = KIND_META[k];
            const effort = kd.thinkingEffort ?? "";
            // 档位跟所选工种模型的档案走（未选 provider/model 回落后端下发档位表），首项「跟随父级」=继承父 Thread 显式强度。
            const effortOptions = [
              { value: "", label: "跟随父级" },
              ...modelThinkingOptions(providers, kd.provider || "", kd.model || "", validLevels),
            ];
            const shownEffortOptions = effortOptions.some((o) => o.value === effort)
              ? effortOptions
              : [{ value: effort, label: effort }, ...effortOptions];
            return (
              <div className="set-profile-row" key={k}>
                <div className="set-profile-meta">
                  <div className="set-profile-title">{meta.title}</div>
                  <div className="set-note">{meta.desc}</div>
                </div>
                <div className="set-profile-selects">
                  <select
                    className="set-input set-profile-select"
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) {
                        onSetKindDefault(k, { provider: "", model: "" });
                        return;
                      }
                      const { provider, model } = parseCombo(raw);
                      onSetKindDefault(k, { provider, model });
                    }}
                    title={`${k} provider/model`}
                    aria-label={`${k} provider/model`}
                  >
                    <option value="">跟随父级</option>
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  <select
                    className="set-input set-profile-select set-profile-thinking"
                    value={effort}
                    onChange={(e) => onSetKindDefault(k, { thinkingEffort: e.target.value })}
                    title={`${k} 思考强度（空=跟随父级）`}
                    aria-label={`${k} 思考强度`}
                  >
                    {shownEffortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            );
          })}
        </div>
      )}
      <div className="set-row set-foot">
        <button className="btn-primary" disabled={defaultsSaving || !defaults} onClick={onSave}>
          {defaultsSaving ? "保存中…" : "保存"}
        </button>
        {savedTick && (
          <span className="set-saved" role="status">
            已保存
          </span>
        )}
      </div>
    </div>
  );
}
