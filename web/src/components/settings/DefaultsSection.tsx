import type { DefaultsInfo, ProviderInfo, ThreadKind } from "../../types";
import { THINKING_OPTIONS } from "../../thinking";
import { KINDS } from "./providerUtils";

// 组合 value 编码与底栏一致（U+001F，provider/model 均不可能包含）。
const SEP = "\u001f";

// 有效模型列表与底栏同口径：当前模型置首 + modelProfiles[] id 去重合并，空串过滤。
function effectiveModels(p: ProviderInfo): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (m?: string) => {
    if (m && !seen.has(m)) {
      seen.add(m);
      out.push(m);
    }
  };
  push(p.model);
  for (const pr of p.modelProfiles ?? []) push(pr.id);
  return out;
}

interface Combo {
  providerId: string;
  model: string;
  label: string;
  value: string;
}

function buildCombos(providers: ProviderInfo[]): Combo[] {
  const combos: Combo[] = [];
  for (const p of providers) {
    const eff = effectiveModels(p);
    if (eff.length === 0) {
      combos.push({
        providerId: p.id,
        model: "",
        label: `${p.id} / （默认）`,
        value: `${p.id}${SEP}`,
      });
    } else {
      for (const m of eff) {
        combos.push({
          providerId: p.id,
          model: m,
          label: `${p.id} / ${m}`,
          value: `${p.id}${SEP}${m}`,
        });
      }
    }
  }
  return combos;
}

function parseCombo(raw: string): { provider: string; model: string } {
  const idx = raw.indexOf(SEP);
  if (idx < 0) return { provider: raw, model: "" };
  return { provider: raw.slice(0, idx), model: raw.slice(idx + SEP.length) };
}

const KIND_META: Record<ThreadKind, { title: string; desc: string }> = {
  worker: { title: "Worker", desc: "Code changes" },
  scout: { title: "Scout", desc: "Research and exploration" },
  reviewer: { title: "Reviewer", desc: "Code review" },
};

// SubThreads 页：只配 SubThread 工种默认，主模型走底栏。
// 空=Same as Parent（继承父 Thread 显式绑定，父空则跟底栏快照）。
export default function DefaultsSection({
  defaults,
  defaultsError,
  defaultsSaving,
  savedTick,
  providers,
  onSetKindDefault,
  onSave,
}: {
  defaults: DefaultsInfo | null;
  defaultsError: string;
  defaultsSaving: boolean;
  savedTick: boolean;
  providers: ProviderInfo[];
  onSetKindDefault: (kind: ThreadKind, patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) => void;
  onSave: () => void;
}) {
  const combos = buildCombos(providers);
  const comboValue = (provider: string, model: string): string => {
    if (!provider && !model) return "";
    const hit = combos.find((c) => c.providerId === provider && c.model === (model ?? ""));
    if (hit) return hit.value;
    if (provider) return `${provider}${SEP}${model ?? ""}`;
    return "";
  };
  const comboLabel = (provider: string, model: string): string =>
    model ? `${provider} / ${model}` : provider ? `${provider} / （默认）` : "";
  const allOptions = (provider: string, model: string): Combo[] => {
    const out = [...combos];
    if (provider && !out.some((c) => c.providerId === provider && c.model === (model ?? ""))) {
      out.push({
        providerId: provider,
        model: model ?? "",
        label: comboLabel(provider, model ?? ""),
        value: `${provider}${SEP}${model ?? ""}`,
      });
    }
    return out;
  };
  return (
    <div>
      <h2 className="set-title">SubThreads</h2>
      <p className="set-note">主模型走底栏切换；这里只配 SubThread 工种默认。空=Same as Parent（继承父 Thread）。</p>
      {defaultsError !== "" && <div className="set-error">{defaultsError}</div>}
      {!defaults ? (
        <div className="set-empty">暂无默认配置</div>
      ) : (
        <div>
          <h3 className="set-h">Profiles</h3>
          {KINDS.map((k) => {
            const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
            const opts = allOptions(kd.provider || "", kd.model || "");
            const val = (kd.provider || kd.model) ? comboValue(kd.provider || "", kd.model || "") : "";
            const meta = KIND_META[k];
            const effort = kd.thinkingEffort ?? "";
            const effortOptions = THINKING_OPTIONS.map((o) => (o.value === "" ? { ...o, label: "Same as Parent" } : o));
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
                    <option value="">Same as Parent</option>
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
                    title={`${k} 思考强度（空=Same as Parent）`}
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
          {defaultsSaving ? "保存中…" : "保存 SubThreads"}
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
