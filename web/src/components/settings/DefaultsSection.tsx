import { useEffect } from "react";
import type { DefaultsInfo, ProviderInfo, ThreadKind } from "../../types";
import { THINKING_OPTIONS } from "../../thinking";
import { buildCombos, comboValue, parseCombo, withComboFallback } from "../../utils/providerCombos";
import { KINDS } from "./providerUtils";

const KIND_META: Record<ThreadKind, { title: string; desc: string }> = {
  worker: { title: "Worker（执行）", desc: "改代码" },
  scout: { title: "Scout（调研）", desc: "检索与探索" },
  reviewer: { title: "Reviewer（评审）", desc: "审查代码" },
};

function stableStringify(value: unknown): string {
  if (value === null || typeof value !== "object") return JSON.stringify(value) ?? "";
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(",")}]`;
  const entries = Object.entries(value as Record<string, unknown>)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([k, v]) => `${JSON.stringify(k)}:${stableStringify(v)}`);
  return `{${entries.join(",")}}`;
}

// 子线程默认页：只配 SubThread 工种默认，主模型走底栏。
// 空=跟随父级（继承父 Thread 显式绑定，父空则跟底栏快照）。
export default function DefaultsSection({
  defaults,
  defaultsError,
  defaultsSaving,
  savedTick,
  providers,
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
  const combos = buildCombos(providers);
  const allOptions = (provider: string, model: string) => withComboFallback(combos, provider, model);
  return (
    <div>
      <h2 className="set-title">子线程默认</h2>
      <p className="set-note">主模型走底栏切换；这里只配 SubThread 工种默认。留空=跟随父级。</p>
      {defaultsError !== "" && <div className="set-error">{defaultsError}</div>}
      {!defaults ? (
        <div className="set-empty">暂无默认配置</div>
      ) : (
        <div>
          <h3 className="set-h">工种默认</h3>
          {KINDS.map((k) => {
            const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
            const opts = allOptions(kd.provider || "", kd.model || "");
            const val = (kd.provider || kd.model) ? comboValue(combos, kd.provider || "", kd.model || "") : "";
            const meta = KIND_META[k];
            const effort = kd.thinkingEffort ?? "";
            const effortOptions = THINKING_OPTIONS.map((o) => (o.value === "" ? { ...o, label: "跟随父级" } : o));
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
