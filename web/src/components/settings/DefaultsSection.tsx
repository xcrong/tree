import { useEffect } from "react";
import type { DefaultsInfo, ProviderInfo, ThreadKind } from "../../types";
import { modelThinkingOptions, resolveThinkingEffort, useValidEfforts } from "../../thinking";
import { buildCombos, comboValue, parseCombo, withComboFallback } from "../../utils/providerCombos";
import { stableStringify } from "../../utils/stableStringify";
import { useT } from "../../i18n";
import { KINDS } from "./providerUtils";
import { ui } from "../primitives";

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
  onDiscard,
  onGoProviders,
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
  /** 还原未保存修改到基线。 */
  onDiscard?: () => void;
  /** 无供应商时跳去供应商页新建。 */
  onGoProviders?: () => void;
  /** 最近加载/保存成功的基线（缺省则不报脏）；与 defaults 不一致即未保存修改。 */
  savedDefaults?: DefaultsInfo | null;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const t = useT();
  const kindMeta: Record<Exclude<ThreadKind, "super">, { title: string; desc: string }> = {
    worker: { title: t("Worker（执行）"), desc: t("改代码") },
    explorer: { title: t("Explorer（调研）"), desc: t("检索与探索") },
    reviewer: { title: t("Reviewer（评审）"), desc: t("审查代码") },
  };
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
      <h2 className="m-0 text-lg">{t("默认模型")}</h2>
      <p className={ui.setNote}>{t("主线程默认只影响新建 Thread；底栏改的是当时所在 Thread 的模型；工种默认留空=跟随父级。")}</p>
      {defaultsError !== "" && <div className={ui.setError} role="alert">{defaultsError}</div>}
      {providers.length === 0 && (
        <div className={ui.setEmpty}>
          {t("还没有供应商，先新建一个并配好模型，这里才能选默认。")}
          {onGoProviders && (
            <button type="button" className={ui.btnPrimary} onClick={onGoProviders}>
              {t("去新建供应商")}
            </button>
          )}
        </div>
      )}
      {!defaults ? (
        <div className={ui.setEmpty}>{t("暂无默认配置")}</div>
      ) : (
        <div>
          {(() => {
            const master = defaults.master ?? {};
            const opts = allOptions(master.provider || "", master.model || "");
            const val = (master.provider || master.model)
              ? comboValue(combos, master.provider || "", master.model || "")
              : "";
            // 档位跟所选主线程模型的档案走，不设「默认档位」空项：空值/档案外值按档案默认档显式展示。
            const effortOptions = modelThinkingOptions(
              providers,
              master.provider || "",
              master.model || "",
              validLevels,
            );
            const effort = resolveThinkingEffort(effortOptions, master.thinkingEffort ?? "");
            return (
              <div className="flex min-w-0 items-center justify-between gap-3 border-t border-line py-3 first-of-type:border-t-0 max-[720px]:flex-col max-[720px]:items-stretch">
                <div className="min-w-0 flex-1">
                  <div className="text-md font-semibold">{t("主线程（Master）")}</div>
                  <div className={ui.setNote}>{t("仅新建 Thread 使用，底栏切换不改此默认")}</div>
                </div>
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <label className="flex min-w-0 flex-[1_1_160px] flex-col gap-1">
                    <span className="text-xs text-dim">{t("供应商 / 模型")}</span>
                  <select
                    className={`${ui.setInput} max-w-[260px]! flex-none max-[720px]:max-w-none!`}
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) return;
                      const { provider, model } = parseCombo(raw);
                      // 换模型后旧思考档位可能不在新档案里：同步落到新模型默认档，所见即所存。
                      const nextEfforts = modelThinkingOptions(providers, provider, model, validLevels);
                      onSetMasterDefault({
                        provider,
                        model,
                        thinkingEffort: resolveThinkingEffort(nextEfforts, master.thinkingEffort ?? ""),
                      });
                    }}
                    title={t("Master 供应商 / 模型")}
                    aria-label={t("Master 供应商 / 模型")}
                  >
                    {val === "" && <option value="" disabled>{opts.length === 0 ? t("暂无可选模型") : t("请选择默认模型")}</option>}
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  </label>
                  <label className="flex min-w-0 flex-[1_1_160px] flex-col gap-1">
                    <span className="text-xs text-dim">{t("思考强度")}</span>
                  <select
                    className={`${ui.setInput} max-w-[260px]! flex-none max-[720px]:max-w-none!`}
                    value={effort}
                    onChange={(e) => onSetMasterDefault({ thinkingEffort: e.target.value })}
                    title={t("Master 思考强度")}
                    aria-label={t("Master 思考强度")}
                  >
                    {effortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                  </label>
                </div>
              </div>
            );
          })()}
          <h3 className={ui.setH}>{t("工种默认")}</h3>
          {KINDS.map((k) => {
            const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
            const opts = allOptions(kd.provider || "", kd.model || "");
            const val = (kd.provider || kd.model) ? comboValue(combos, kd.provider || "", kd.model || "") : "";
            const meta = kindMeta[k];
            const effort = kd.thinkingEffort ?? "";
            // 档位跟所选工种模型的档案走（未选 provider/model 回落后端下发档位表），首项「跟随父级」=继承父 Thread 显式强度。
            const effortOptions = [
              { value: "", label: t("跟随父级") },
              ...modelThinkingOptions(providers, kd.provider || "", kd.model || "", validLevels),
            ];
            const shownEffortOptions = effortOptions.some((o) => o.value === effort)
              ? effortOptions
              : [{ value: effort, label: effort }, ...effortOptions];
            return (
              <div className="flex min-w-0 items-center justify-between gap-3 border-t border-line py-3 first-of-type:border-t-0 max-[720px]:flex-col max-[720px]:items-stretch" key={k}>
                <div className="min-w-0 flex-1">
                  <div className="text-md font-semibold">{meta.title}</div>
                  <div className={ui.setNote}>{meta.desc}</div>
                </div>
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <label className="flex min-w-0 flex-[1_1_160px] flex-col gap-1">
                    <span className="text-xs text-dim">{t("供应商 / 模型")}</span>
                  <select
                    className={`${ui.setInput} max-w-[260px]! flex-none max-[720px]:max-w-none!`}
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) {
                        onSetKindDefault(k, { provider: "", model: "", thinkingEffort: "" });
                        return;
                      }
                      const { provider, model } = parseCombo(raw);
                      const nextEfforts = modelThinkingOptions(providers, provider, model, validLevels);
                      onSetKindDefault(k, {
                        provider,
                        model,
                        thinkingEffort: nextEfforts.some((o) => o.value === effort) ? effort : "",
                      });
                    }}
                    title={t("{kind} 供应商 / 模型", { kind: k })}
                    aria-label={t("{kind} 供应商 / 模型", { kind: k })}
                  >
                    <option value="">{t("跟随父级")}</option>
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  </label>
                  <label className="flex min-w-0 flex-[1_1_160px] flex-col gap-1">
                    <span className="text-xs text-dim">{t("思考强度")}</span>
                  <select
                    className={`${ui.setInput} max-w-[260px]! flex-none max-[720px]:max-w-none!`}
                    value={effort}
                    onChange={(e) => onSetKindDefault(k, { thinkingEffort: e.target.value })}
                    title={t("{kind} 思考强度（空=跟随父级）", { kind: k })}
                    aria-label={t("{kind} 思考强度", { kind: k })}
                  >
                    {shownEffortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                  </label>
                </div>
              </div>
            );
          })}
        </div>
      )}
      <div className={`${ui.setRow} mt-1`}>
        <button className={ui.btnPrimary} disabled={defaultsSaving || !defaults || !isDirty} onClick={onSave}>
          {defaultsSaving ? t("保存中…") : t("保存")}
        </button>
        {isDirty && onDiscard && (
          <button type="button" className={ui.btnGhost} disabled={defaultsSaving} onClick={onDiscard}>
            {t("还原")}
          </button>
        )}
        {isDirty ? (
          <span className="text-xs text-warn-text" role="status">{t("有未保存修改")}</span>
        ) : savedTick ? (
          <span className="text-xs text-ok" role="status">
            {t("已保存")}
          </span>
        ) : defaults ? (
          <span className="text-2xs leading-[1.6] text-dim">{t("无改动")}</span>
        ) : null}
      </div>
    </div>
  );
}
